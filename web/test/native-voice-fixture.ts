import { VoiceRecorder } from "../src/voice-recorder";

// Served by the Linux system-WebView test. Only the device is synthetic; this
// exercises the production recorder, Web Audio processing and WAV encoding.
Object.assign(window, {
  async captureVoice() {
    const recorder = new VoiceRecorder(16_000);
    const original = navigator.mediaDevices.getUserMedia.bind(
      navigator.mediaDevices,
    );
    let tracks: MediaStreamTrack[] = [];
    navigator.mediaDevices.getUserMedia = async (...args) => {
      const stream = await original(...args);
      tracks = stream.getTracks();
      return stream;
    };
    let timer: ReturnType<typeof setTimeout>;
    try {
      await new Promise<void>(async (resolve, reject) => {
        timer = setTimeout(
          () => reject(new Error("No microphone samples received")),
          8_000,
        );
        try {
          if (!(await recorder.start(undefined, resolve)))
            reject(new Error("Recorder did not start"));
        } catch (error) {
          reject(error);
        }
      });
      const recorded = recorder.stop();
      try {
        const data = new DataView(await recorded.blob.arrayBuffer());
        return {
          duration_ms: recorded.durationMs,
          bytes: data.byteLength,
          sample_rate: data.getUint32(24, true),
          channels: data.getUint16(22, true),
          wav: String.fromCharCode(...new Uint8Array(data.buffer, 0, 4)),
          signal: recorded.waveform.some((peak) => peak > 0),
          stopped:
            tracks.length > 0 &&
            tracks.every((track) => track.readyState === "ended"),
        };
      } finally {
        URL.revokeObjectURL(recorded.objectURL);
      }
    } finally {
      clearTimeout(timer!);
      recorder.cancel();
      navigator.mediaDevices.getUserMedia = original;
    }
  },
});
