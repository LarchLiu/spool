import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  VOICE_SAMPLE_RATE,
  VoiceRecorder,
  voiceSampleLimit,
  computeWaveformPeaks,
  encodePCM16WAV,
  formatVoiceDuration,
  resampleTo16k,
} from "../.test-build/voice-recorder.js";
import { VoiceMessageBubble } from "../.test-build/components/web/src/voice-message.js";
import {
  ComposerVoiceBar,
  ComposerInputModeButton,
} from "../.test-build/components/web/src/voice-composer.js";
import { QueuedMessages } from "../.test-build/components/web/src/queued-messages.js";
import { ASRSettings } from "../.test-build/components/web/src/asr-settings.js";
import {
  settingsCommandScope,
  settingsPageDataEqual,
} from "../.test-build/settings-snapshot.js";

const t = (text) => text;

test("resampleTo16k converts 16kHz input and downsamples 48kHz input", () => {
  const same = new Float32Array([0.1, -0.2, 0.3, -0.4]);
  const out = resampleTo16k(same, VOICE_SAMPLE_RATE);
  assert.ok(out instanceof Int16Array);
  assert.equal(out.length, 4);
  assert.ok(out[0] > 3000 && out[0] < 3500);
  assert.ok(out[1] < -6000 && out[1] > -7000);

  const input48k = new Float32Array(48000);
  for (let i = 0; i < input48k.length; i++) {
    input48k[i] = Math.sin((2 * Math.PI * 440 * i) / 48000) * 0.5;
  }
  const down = resampleTo16k(input48k, 48000);
  assert.equal(down.length, 16000);
});

test("encodePCM16WAV writes a valid 16kHz mono 16-bit PCM RIFF header and samples", () => {
  const samples = new Int16Array([0, 16384, -16384, 32767, -32768]);
  const bytes = encodePCM16WAV(samples, VOICE_SAMPLE_RATE);
  assert.ok(bytes instanceof Uint8Array);
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  const ascii = (offset, len) =>
    String.fromCharCode(...bytes.subarray(offset, offset + len));

  assert.equal(ascii(0, 4), "RIFF");
  assert.equal(ascii(8, 4), "WAVE");
  assert.equal(ascii(12, 4), "fmt ");
  assert.equal(view.getUint16(20, true), 1); // PCM
  assert.equal(view.getUint16(22, true), 1); // mono
  assert.equal(view.getUint32(24, true), 16000);
  assert.equal(view.getUint16(34, true), 16); // 16-bit
  assert.equal(ascii(36, 4), "data");
  assert.equal(view.getUint32(40, true), samples.length * 2);
  assert.equal(bytes.byteLength, 44 + samples.length * 2);
  assert.equal(view.getInt16(44, true), 0);
  assert.equal(view.getInt16(46, true), 16384);
  assert.equal(view.getInt16(48, true), -16384);
  assert.equal(view.getInt16(50, true), 32767);
  assert.equal(view.getInt16(52, true), -32768);
});

function fakeMicrophone(test, { sampleRate = 44100, suspended = false } = {}) {
  const mic = { asks: 0, stopped: 0, contexts: 0, closed: 0, processor: null };
  Object.defineProperty(navigator.mediaDevices ?? navigator, navigator.mediaDevices ? "getUserMedia" : "mediaDevices", {
    configurable: true,
    value: navigator.mediaDevices ? getUserMedia : { getUserMedia },
  });
  function getUserMedia() {
    mic.asks++;
    return new Promise(resolve => {
      mic.grant = () => resolve({ getTracks: () => [{ stop: () => mic.stopped++ }] });
    });
  }
  const previousContext = globalThis.AudioContext;
  globalThis.AudioContext = class {
    state = suspended ? "suspended" : "running";
    destination = {};
    sampleRate = sampleRate;
    constructor() { mic.contexts++; }
    resume() { return new Promise(resolve => { mic.resume = resolve; }); }
    createMediaStreamSource() { return { connect() {}, disconnect() {} }; }
    createScriptProcessor() { return mic.processor = { connect() {}, disconnect() {}, onaudioprocess: null }; }
    createGain() { return { gain: {}, connect() {}, disconnect() {} }; }
    async close() { this.state = "closed"; mic.closed++; }
  };
  test.after(() => {
    if (originalMediaDevices) {
      if (originalGetUserMedia) Object.defineProperty(originalMediaDevices, "getUserMedia", originalGetUserMedia);
      else delete originalMediaDevices.getUserMedia;
    } else delete navigator.mediaDevices;
    if (previousContext) globalThis.AudioContext = previousContext;
    else delete globalThis.AudioContext;
  });
  return mic;
}

const originalMediaDevices = navigator.mediaDevices;
const originalGetUserMedia = originalMediaDevices && Object.getOwnPropertyDescriptor(originalMediaDevices, "getUserMedia");

test("cancelling pending microphone permission stops a late stream without creating an audio context", async t => {
  const mic = fakeMicrophone(t);
  const recorder = new VoiceRecorder();
  const starting = recorder.start();
  assert.equal(await recorder.start(), false);
  assert.equal(mic.asks, 1);
  recorder.cancel();
  mic.grant();
  assert.equal(await starting, false);
  assert.equal(mic.stopped, 1);
  assert.equal(mic.contexts, 0);
});

test("cancelling during audio context resume cleans up before resume settles", async t => {
  const mic = fakeMicrophone(t, { suspended: true });
  const recorder = new VoiceRecorder();
  const starting = recorder.start();
  mic.grant();
  await Promise.resolve();
  assert.equal(mic.contexts, 1);
  recorder.cancel();
  assert.equal(mic.stopped, 1);
  assert.equal(mic.closed, 1);
  assert.equal(await starting, false);
  mic.resume();
  assert.equal(mic.processor, null);
});

test("the WAV contains exactly the sample budget with oversized input and no timer", async t => {
  const mic = fakeMicrophone(t);
  assert.equal(voiceSampleLimit(900_000), 1_920_000);
  for (const [maxDurationMs, maxBytes, samples] of [
    [120_000, 4 * 1024 * 1024, 1_920_000],
    [120_000, 44 + 16_001 * 2 + 1, 16_001],
  ]) {
    const recorder = new VoiceRecorder(voiceSampleLimit(maxDurationMs, maxBytes));
    let capped = 0;
    const starting = recorder.start(undefined, () => capped++);
    mic.grant();
    assert.equal(await starting, true);
    const block = new Float32Array(4096).fill(0.125);
    for (let i = 0; i < Math.ceil(samples * 44100 / 16000 / block.length) + 4; i++) {
      mic.processor.onaudioprocess({ inputBuffer: { getChannelData: () => block } });
    }
    assert.equal(capped, 1);
    const voice = recorder.stop();
    try {
      assert.equal(voice.durationMs, Math.floor(samples / 16));
      assert.equal(voice.blob.size, 44 + samples * 2);
      const view = new DataView(await voice.blob.arrayBuffer());
      assert.equal(view.getUint32(40, true), samples * 2);
      assert.equal(view.getInt16(view.byteLength - 2, true), 4096);
    } finally {
      URL.revokeObjectURL(voice.objectURL);
    }
  }
  assert.equal(mic.stopped, 2);
  assert.equal(mic.closed, 2);
});

test("computeWaveformPeaks produces normalized bar heights", () => {
  const samples = new Int16Array(1600);
  for (let i = 0; i < samples.length; i++) {
    samples[i] = i < 800 ? 3000 : 26000;
  }
  const peaks = computeWaveformPeaks(samples, 20);
  assert.equal(peaks.length, 20);
  assert.ok(peaks.every((p) => p >= 8 && p <= 100));
  assert.ok(peaks[15] > peaks[2]);
});

test("formatVoiceDuration formats mm:ss cleanly", () => {
  assert.equal(formatVoiceDuration(0), "0:00");
  assert.equal(formatVoiceDuration(4900), "0:05");
  assert.equal(formatVoiceDuration(65000), "1:05");
  assert.equal(formatVoiceDuration(120000), "2:00");
  assert.equal(formatVoiceDuration(5000, formatVoiceDuration(754000).length), "00:05");
  assert.equal(formatVoiceDuration(61000, 5), "01:01");
  assert.equal(formatVoiceDuration(754000, 4), "12:34");
});

test("VoiceMessageBubble renders player controls, waveform bars, duration, and transcript toggle", () => {
  const html = renderToStaticMarkup(
    createElement(VoiceMessageBubble, {
      voice: {
        id: "v1",
        url: "/api/chats/c1/voice/v1",
        media_type: "audio/wav",
        size: 32044,
        duration_ms: 4200,
        waveform: [20, 45, 80, 60, 30],
      },
      text: "Check the failing test",
      t,
    }),
  );
  assert.match(html, /aria-label="Play voice message"/);
  assert.match(html, /role="slider"/);
  assert.equal((html.match(/class="voice-bar"/g) || []).length, 5);
  assert.match(html, />0:04</);
  assert.match(html, /aria-label="Show transcript"/);
  assert.doesNotMatch(html, /Check the failing test/);

  const transcribingHtml = renderToStaticMarkup(
    createElement(VoiceMessageBubble, {
      voice: {
        id: "pending-voice-1",
        url: "blob:local",
        media_type: "audio/wav",
        size: 16044,
        duration_ms: 1500,
        waveform: [30, 50],
      },
      text: "",
      transcribing: true,
      t,
    }),
  );
  assert.match(transcribingHtml, /Transcribing…/);
});

test("input mode toggle and recording bar name their actions accessibly", () => {
  const toggle = (voice) => renderToStaticMarkup(createElement(ComposerInputModeButton, { voice, onClick: () => {}, t }));
  assert.match(toggle(false), /aria-label="Switch to voice input"/);
  assert.match(toggle(true), /aria-label="Switch to text input"/);

  const bar = renderToStaticMarkup(
    createElement(ComposerVoiceBar, {
      elapsedMs: 12000,
      maxDurationMs: 120000,
      levels: [20, 40, 60, 80],
      onCancel: () => {},
      t,
    }),
  );
  assert.match(bar, /aria-label="Cancel voice recording"/);
  assert.doesNotMatch(bar, /aria-label="Send voice message"/);
  assert.match(bar, /0:12 \/ 2:00/);
  assert.equal((bar.match(/class="voice-rec-level"/g) || []).length, 4);
});

test("QueuedMessages displays voice duration badge for queued voice messages", () => {
  const html = renderToStaticMarkup(
    createElement(QueuedMessages, {
      messages: [
        {
          id: "q1",
          message: "Run tests",
          created_at: 1,
          voice: {
            id: "v1",
            url: "/api/chats/c1/voice/v1",
            media_type: "audio/wav",
            size: 16044,
            duration_ms: 3000,
            waveform: [25, 50],
          },
        },
      ],
      running: true,
      busy: false,
      t,
      onSteer: () => {},
      onDelete: () => {},
      onEdit: () => {},
      onEditVoice: async () => {},
      onMove: () => {},
    }),
  );
  assert.match(html, /class="queued-message-voice"/);
  assert.match(html, />0:03</);
  assert.match(html, /Run tests/);
});

function renderASRSettings(resourceState) {
  return renderToStaticMarkup(
    createElement(ASRSettings, {
      data: {
        settings: { asr_enabled: true },
        status: {
          ASR: { installed: true, installing: false, ...resourceState },
        },
      },
      run: async () => {},
      t: (text, values) => text.replace(/\{(\w+)\}/g, (match, key) => values?.[key] ?? match),
    }),
  );
}

test("ASRSettings offers meeting transcription repair only for an incomplete install", () => {
  const missing = { meeting_transcription_installed: false };
  const repair = /<button[^>]*>Repair meeting transcription resources</;
  const ready = renderASRSettings(missing);
  assert.match(ready, /role="status">Ready</);
  assert.match(ready, repair);
  assert.doesNotMatch(ready, /<button[^>]*disabled[^>]*>Repair meeting transcription resources</);
  for (const state of [{}, { meeting_transcription_installed: true }, { ...missing, installed: false }]) {
    assert.doesNotMatch(renderASRSettings(state), repair);
  }
  for (const busy of [{ installing: true }, { dialogue_installing: true }]) {
    assert.match(renderASRSettings({ ...missing, ...busy }), /<button[^>]*disabled[^>]*>Repair meeting transcription resources</);
  }
  for (const state of [{ running: true }, { storage_unavailable: true }]) {
    assert.match(renderASRSettings({ ...missing, ...state }), /<button type="button">Repair meeting transcription resources</);
  }
  for (const installed of [true, false]) {
    const offline = renderASRSettings({ ...missing, installed, dialogue_online_install_available: false });
    assert.match(offline, /spool-server --data-dir .* asr install --require-meeting-transcription --binary-dir .* --model-dir /);
    assert.match(offline, /silero_vad\.onnx/);
    assert.match(offline, /sherpa-onnx-vad-with-offline-asr/);
    assert.doesNotMatch(offline, repair);
    assert.doesNotMatch(offline, /<button[^>]*>Install speech recognition</);
  }
});

test("ASRSettings shows dialogue installation state independently of voice input", () => {
  const installing = renderASRSettings({
    dialogue_installing: true,
    dialogue_install_step: "Downloading speaker embedding model",
  });
  assert.match(installing, /role="status">Ready</);
  assert.match(
    installing,
    /role="status">Downloading speaker embedding model</,
  );
  assert.match(
    installing,
    /<button[^>]*disabled[^>]*>Install dialogue resources</,
  );
  assert.doesNotMatch(
    installing,
    /<button[^>]*disabled[^>]*aria-label="Enable voice input"/,
  );

  const failed = renderASRSettings({ dialogue_error: "Speaker model download failed" });
  assert.match(failed, /role="status">Ready</);
  assert.match(failed, /role="status">Not installed</);
  assert.match(failed, /role="alert"[^>]*>.*Speaker model download failed/);
  assert.match(
    failed,
    /<button type="button">Retry dialogue resource installation</,
  );

  for (const resourceState of [
    { dialogue_installed: true },
    { dialogue_installed: true, dialogue_long_installed: true },
  ]) {
    const ready = renderASRSettings(resourceState);
    assert.equal(ready.match(/role="status">Ready</g)?.length, 2);
    assert.doesNotMatch(
      ready,
      /Install dialogue resources|Retry dialogue resource installation|Update dialogue resources/,
    );
  }
  const shortOnly = renderASRSettings({
    dialogue_installed: true,
    dialogue_long_installed: false,
    dialogue_online_install_available: true,
  });
  assert.match(shortOnly, /<button type="button">Update dialogue resources</);
  for (const resourceState of [
    { dialogue_installed: false },
    { dialogue_installed: true, dialogue_long_installed: false },
    { dialogue_error: "Speaker model download failed" },
  ]) {
    const offline = renderASRSettings({ ...resourceState, dialogue_online_install_available: false });
    assert.match(offline, /spool-server asr install-dialogue --binary-dir … --model-dir …/);
    assert.doesNotMatch(offline, /<button[^>]*>(Install|Update) dialogue resources|<button[^>]*>Retry dialogue resource installation/);
  }
  const offlineReady = renderASRSettings({
    dialogue_installed: true,
    dialogue_long_installed: true,
    dialogue_online_install_available: false,
  });
  assert.doesNotMatch(offlineReady, /spool-server asr install-dialogue/);
});

test("ASRSettings renders install, uninstall, toggle, and upstream license links", () => {
  const baseData = {
    settings: { asr_enabled: false },
    status: {
      ASR: {
        installed: false,
        installing: false,
        running: false,
        directory: "/tmp/asr",
        runtime: "sherpa-onnx",
        runtime_version: "2.0.3",
        model: "SenseVoiceSmall INT8",
      },
    },
  };
  const notInstalled = renderToStaticMarkup(
    createElement(ASRSettings, { data: baseData, run: async () => {}, t }),
  );
  assert.match(notInstalled, /Install speech recognition/);
  assert.match(notInstalled, /sherpa-onnx 2\.0\.3/);
  assert.match(notInstalled, /SenseVoiceSmall INT8/);
  assert.match(
    notInstalled,
    /FunASR Model Open Source License Agreement v1\.1/,
  );
  assert.match(notInstalled, /https:\/\/github\.com\/k2-fsa\/sherpa-onnx/);

  const ready = renderToStaticMarkup(
    createElement(ASRSettings, {
      data: {
        settings: { asr_enabled: true },
        status: {
          ASR: { ...baseData.status.ASR, installed: true },
        },
      },
      run: async () => {},
      t,
    }),
  );
  assert.match(ready, /Uninstall/);
  assert.match(ready, />Ready</);
  assert.match(ready, /Install dialogue resources/);
  assert.doesNotMatch(notInstalled, /Install dialogue resources/);

  const unavailable = renderToStaticMarkup(
    createElement(ASRSettings, {
      data: {
        settings: { asr_enabled: true },
        status: {
          ASR: {
            ...baseData.status.ASR,
            installed: true,
            storage_unavailable: true,
            error: "Voice storage is unavailable",
          },
        },
      },
      run: async () => {},
      t,
    }),
  );
  assert.match(unavailable, /role="status">Unavailable</);
  assert.match(unavailable, /Voice storage is unavailable/);

  assert.equal(settingsCommandScope({ kind: "install-asr" }), "Service");
  assert.equal(
    settingsCommandScope({ kind: "install-asr-dialogue" }),
    "Service",
  );
  assert.equal(settingsCommandScope({ kind: "uninstall-asr" }), "Service");
  assert.equal(
    settingsCommandScope({ kind: "set-asr", enabled: true }),
    "Service",
  );
  assert.equal(
    settingsPageDataEqual(
      "Service",
      { settings: {}, users: [], status: { ASR: { installed: false } } },
      { settings: {}, users: [], status: { ASR: { installed: true } } },
    ),
    false,
  );
});
