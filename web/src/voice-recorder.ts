export const VOICE_SAMPLE_RATE = 16000;
export const VOICE_DEFAULT_BARS = 40;
export const VOICE_MAX_DURATION_MS = 120_000;
export const VOICE_MIN_DURATION_MS = 250;

export type RecordedVoice = {
  blob: Blob;
  durationMs: number;
  waveform: number[];
  objectURL: string;
};

/** Resamples mono Float32 PCM samples from sourceSampleRate to 16 kHz Int16 PCM. */
export function resampleTo16k(
  samples: Float32Array,
  sourceSampleRate: number,
  targetSampleRate = VOICE_SAMPLE_RATE,
): Int16Array {
  if (!samples.length || sourceSampleRate <= 0) return new Int16Array(0);
  if (sourceSampleRate === targetSampleRate) {
    const out = new Int16Array(samples.length);
    for (let i = 0; i < samples.length; i++) {
      const clamped = Math.max(-1, Math.min(1, samples[i]));
      out[i] = clamped < 0 ? Math.round(clamped * 32768) : Math.round(clamped * 32767);
    }
    return out;
  }
  const ratio = sourceSampleRate / targetSampleRate;
  const outLength = Math.max(1, Math.floor(samples.length / ratio));
  const out = new Int16Array(outLength);
  for (let i = 0; i < outLength; i++) {
    const pos = i * ratio;
    const idx = Math.floor(pos);
    const frac = pos - idx;
    const s0 = samples[idx] ?? 0;
    const s1 = samples[Math.min(idx + 1, samples.length - 1)] ?? s0;
    const interpolated = s0 + (s1 - s0) * frac;
    const clamped = Math.max(-1, Math.min(1, interpolated));
    out[i] = clamped < 0 ? Math.round(clamped * 32768) : Math.round(clamped * 32767);
  }
  return out;
}

/** Encodes mono 16-bit PCM samples as a canonical RIFF/WAVE file. */
export function encodePCM16WAV(
  samples: Int16Array,
  sampleRate = VOICE_SAMPLE_RATE,
): Uint8Array {
  const dataBytes = samples.length * 2;
  const buffer = new ArrayBuffer(44 + dataBytes);
  const view = new DataView(buffer);
  const writeString = (offset: number, value: string) => {
    for (let i = 0; i < value.length; i++) {
      view.setUint8(offset + i, value.charCodeAt(i));
    }
  };
  writeString(0, "RIFF");
  view.setUint32(4, 36 + dataBytes, true);
  writeString(8, "WAVE");
  writeString(12, "fmt ");
  view.setUint32(16, 16, true); // PCM fmt chunk size
  view.setUint16(20, 1, true); // AudioFormat = PCM
  view.setUint16(22, 1, true); // NumChannels = 1 (mono)
  view.setUint32(24, sampleRate, true);
  view.setUint32(28, sampleRate * 2, true); // ByteRate
  view.setUint16(32, 2, true); // BlockAlign
  view.setUint16(34, 16, true); // BitsPerSample
  writeString(36, "data");
  view.setUint32(40, dataBytes, true);
  for (let i = 0; i < samples.length; i++) {
    view.setInt16(44 + i * 2, samples[i], true);
  }
  return new Uint8Array(buffer);
}

/** Computes normalized 0..100 RMS waveform peaks matching server normalization. */
export function computeWaveformPeaks(
  samples: Int16Array,
  bars = VOICE_DEFAULT_BARS,
): number[] {
  const count = Math.max(8, Math.min(64, bars));
  const peaks = new Array<number>(count).fill(0);
  if (!samples.length) return peaks;
  const raw = new Float64Array(count);
  let maxRMS = 0;
  for (let i = 0; i < count; i++) {
    const start = Math.floor((i * samples.length) / count);
    let end = Math.floor(((i + 1) * samples.length) / count);
    if (end <= start) end = Math.min(start + 1, samples.length);
    let sumSq = 0;
    for (let j = start; j < end; j++) {
      const normalized = samples[j] / 32768;
      sumSq += normalized * normalized;
    }
    const rms = Math.sqrt(sumSq / Math.max(1, end - start));
    raw[i] = rms;
    if (rms > maxRMS) maxRMS = rms;
  }
  if (maxRMS <= 0) return peaks;
  for (let i = 0; i < count; i++) {
    const scaled = Math.pow(raw[i] / maxRMS, 0.7) * 100;
    peaks[i] = Math.max(0, Math.min(100, Math.round(scaled)));
  }
  return peaks;
}

export function formatVoiceDuration(durationMs: number, minLength = 0): string {
  const totalSeconds = Math.max(0, Math.round(durationMs / 1000));
  const minutes = Math.floor(totalSeconds / 60);
  const seconds = totalSeconds % 60;
  return `${minutes}:${String(seconds).padStart(2, "0")}`.padStart(minLength, "0");
}

export function canRecordVoice(): boolean {
  return (
    typeof navigator !== "undefined" &&
    !!navigator.mediaDevices &&
    typeof navigator.mediaDevices.getUserMedia === "function" &&
    typeof AudioContext !== "undefined"
  );
}

export function voiceSampleLimit(maxDurationMs = VOICE_MAX_DURATION_MS, maxBytes = Infinity): number {
  return Math.max(0, Math.min(
    Math.floor(Math.min(maxDurationMs, VOICE_MAX_DURATION_MS) * VOICE_SAMPLE_RATE / 1000),
    Math.floor((maxBytes - 44) / 2),
  ));
}

export class VoiceRecorder {
  private stream: MediaStream | null = null;
  private context: AudioContext | null = null;
  private source: MediaStreamAudioSourceNode | null = null;
  private processor: ScriptProcessorNode | null = null;
  private sink: GainNode | null = null;
  private chunks: Float32Array[] = [];
  private totalSamples = 0;
  private sampleRate = VOICE_SAMPLE_RATE;
  private finishResuming: (() => void) | null = null;
  private state: "idle" | "starting" | "active" | "closed" = "idle";

  constructor(private readonly maxSamples = voiceSampleLimit()) {}

  async start(onLevel?: (level: number) => void, onLimit?: () => void): Promise<boolean> {
    if (this.state !== "idle") return false;
    if (!canRecordVoice()) {
      throw new Error("Microphone recording is not supported in this browser");
    }
    this.state = "starting";
    try {
      const stream = await navigator.mediaDevices.getUserMedia({
        audio: {
          channelCount: 1,
          echoCancellation: true,
          noiseSuppression: true,
          autoGainControl: true,
        },
      });
      if (!this.isStarting()) {
        stream.getTracks().forEach((track) => track.stop());
        return false;
      }
      this.stream = stream;
      const context = this.context = new AudioContext({ sampleRate: VOICE_SAMPLE_RATE });
      if (context.state === "suspended") {
        // Some WebKit versions leave resume pending after close. Release the
        // start lock once cancellation owns and closes the acquired context.
        await Promise.race([new Promise<void>(resolve => { this.finishResuming = resolve; }), context.resume()]);
        this.finishResuming = null;
        if (!this.isStarting()) return false;
      }
      const source = this.source = context.createMediaStreamSource(stream);
      const processor = this.processor = context.createScriptProcessor(4096, 1, 1);
      const sink = this.sink = context.createGain();
      sink.gain.value = 0;

      this.sampleRate = context.sampleRate || VOICE_SAMPLE_RATE;
      // A fractional source frame may be needed to produce the final 16 kHz sample.
      const sourceLimit = Math.ceil(this.maxSamples * this.sampleRate / VOICE_SAMPLE_RATE);
      processor.onaudioprocess = (event) => {
        if (this.state !== "active" || this.totalSamples >= sourceLimit) return;
        const input = event.inputBuffer.getChannelData(0);
        const copy = input.slice(0, sourceLimit - this.totalSamples);
        this.chunks.push(copy);
        this.totalSamples += copy.length;
        if (onLevel) {
          let sumSq = 0;
          for (let i = 0; i < copy.length; i++) {
            sumSq += copy[i] * copy[i];
          }
          const rms = Math.sqrt(sumSq / Math.max(1, copy.length));
          const level = Math.max(6, Math.min(100, Math.round(Math.pow(Math.min(1, rms * 4.5), 0.7) * 100)));
          onLevel(level);
        }
        if (this.totalSamples === sourceLimit) onLimit?.();
      };

      source.connect(processor);
      processor.connect(sink);
      sink.connect(context.destination);
      this.state = "active";
      return true;
    } catch (error) {
      if (!this.isStarting()) return false;
      this.cancel();
      throw error;
    }
  }

  private isStarting(): boolean {
    return this.state === "starting";
  }

  stop(): RecordedVoice {
    const merged = new Float32Array(this.totalSamples);
    let offset = 0;
    for (const chunk of this.chunks) {
      merged.set(chunk, offset);
      offset += chunk.length;
    }
    const sampleRate = this.sampleRate;
    this.cancel();

    const pcm16 = resampleTo16k(merged, sampleRate, VOICE_SAMPLE_RATE).subarray(0, this.maxSamples);
    const durationMs = Math.floor(pcm16.length * 1000 / VOICE_SAMPLE_RATE);
    const wavBytes = encodePCM16WAV(pcm16, VOICE_SAMPLE_RATE);
    const waveform = computeWaveformPeaks(pcm16, VOICE_DEFAULT_BARS);
    const blob = new Blob([wavBytes as BlobPart], { type: "audio/wav" });
    const objectURL = URL.createObjectURL(blob);
    return { blob, durationMs, waveform, objectURL };
  }

  cancel(): void {
    this.state = "closed";
    this.cleanup();
    this.finishResuming?.();
    this.finishResuming = null;
  }

  private cleanup(): void {
    try {
      this.processor?.disconnect();
    } catch {}
    try {
      this.source?.disconnect();
    } catch {}
    try {
      this.sink?.disconnect();
    } catch {}
    if (this.processor) this.processor.onaudioprocess = null;
    this.stream?.getTracks().forEach((track) => track.stop());
    const ctx = this.context;
    this.processor = null;
    this.source = null;
    this.sink = null;
    this.stream = null;
    this.context = null;
    this.chunks = [];
    this.totalSamples = 0;
    if (ctx && ctx.state !== "closed") {
      void ctx.close().catch(() => {});
    }
  }
}
