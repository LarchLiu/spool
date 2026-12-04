package com.cloudgeek.spool.android;

import android.annotation.SuppressLint;
import android.content.Context;
import android.media.AudioFormat;
import android.media.AudioRecord;
import android.media.MediaRecorder;
import android.os.Handler;
import android.os.Looper;

import org.json.JSONArray;

import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.util.Arrays;
import java.util.Locale;
import java.util.UUID;

/** Records 16 kHz mono 16-bit PCM WAV voice clips matching Web and server ASR contracts. */
final class NativeVoiceRecorder {
    static final int SAMPLE_RATE = 16000;
    static final int MAX_DURATION_MS = 120_000;
    static final int MAX_BYTES = 4 * 1024 * 1024;
    static final int MIN_DURATION_MS = 250;
    static final int WAVEFORM_BARS = 40;
    private static final int MAX_SAMPLES = (SAMPLE_RATE * MAX_DURATION_MS) / 1000;

    static int sampleLimit(int maxDurationMs, int maxBytes) {
        int durationMs = maxDurationMs > 0 ? Math.min(maxDurationMs, MAX_DURATION_MS) : MAX_DURATION_MS;
        long byDuration = (long) durationMs * SAMPLE_RATE / 1000L;
        long byBytes = maxBytes > 44 ? (long) (maxBytes - 44) / 2L : MAX_SAMPLES;
        return (int) Math.max(1L, Math.min(MAX_SAMPLES, Math.min(byDuration, byBytes)));
    }

    static int durationLimitMs(int maxDurationMs, int maxBytes) {
        return (int) ((long) sampleLimit(maxDurationMs, maxBytes) * 1000L / SAMPLE_RATE);
    }

    static File[] staleTempFiles(File cacheDir) {
        if (cacheDir == null || !cacheDir.isDirectory()) return new File[0];
        File[] files = cacheDir.listFiles((dir, name) -> name.startsWith("rec-") && name.endsWith(".wav"));
        return files == null ? new File[0] : files;
    }

    static void deleteTempFiles(File[] files) {
        if (files == null) return;
        for (File file : files) {
            if (file != null && file.isFile()) file.delete();
        }
    }

    interface LevelListener {
        void onLevel(int level);
    }

    static final class RecordedVoice {
        final byte[] wavBytes;
        final int durationMs;
        final int[] waveform;
        final File localFile;

        RecordedVoice(byte[] wavBytes, int durationMs, int[] waveform, File localFile) {
            this.wavBytes = wavBytes;
            this.durationMs = durationMs;
            this.waveform = waveform;
            this.localFile = localFile;
        }

        void deleteLocalFile() {
            if (localFile != null) localFile.delete();
        }
    }

    enum Failure { START, READ }
    interface CompletionListener {
        // A cancelled take delivers neither a clip nor an error, after releasing the microphone.
        void onComplete(RecordedVoice clip, Failure error);
    }
    interface Input extends AutoCloseable {
        int read(short[] chunk);
        @Override void close();
    }
    interface InputFactory { Input open() throws IOException; }

    private enum Request { RECORD, FINISH, CANCEL }
    private final Handler main = new Handler(Looper.getMainLooper());
    private final int maxSamples;
    private volatile Request request = Request.RECORD;
    private boolean started;

    NativeVoiceRecorder() {
        this(MAX_SAMPLES);
    }

    NativeVoiceRecorder(int maxSamples) {
        this.maxSamples = Math.max(1, Math.min(MAX_SAMPLES, maxSamples));
    }

    @SuppressLint("MissingPermission")
    void start(Context context, LevelListener levels, CompletionListener completion) {
        start(new File(context.getCacheDir(), "voice"), NativeVoiceRecorder::openMicrophone, levels, completion);
    }

    // The UI thread only signals this single-use worker; it never joins or touches AudioRecord.
    void start(File cacheDir, InputFactory factory, LevelListener levels, CompletionListener completion) {
        if (started) throw new IllegalStateException("Recorder already started");
        started = true;
        new Thread(() -> capture(cacheDir, factory, levels, completion), "spool-voice-record").start();
    }

    @SuppressLint("MissingPermission")
    private static Input openMicrophone() throws IOException {
        int minBuffer = AudioRecord.getMinBufferSize(
                SAMPLE_RATE, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT);
        if (minBuffer <= 0) throw new IOException("Unsupported microphone format");
        AudioRecord audio = new AudioRecord(MediaRecorder.AudioSource.MIC, SAMPLE_RATE,
                AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT,
                Math.max(minBuffer * 2, SAMPLE_RATE / 5 * 2));
        Input input = new Input() {
            @Override public int read(short[] chunk) {
                return audio.read(chunk, 0, chunk.length, AudioRecord.READ_NON_BLOCKING);
            }
            @Override public void close() {
                try { audio.stop(); } catch (RuntimeException ignored) {}
                try { audio.release(); } catch (RuntimeException ignored) {}
            }
        };
        boolean ready = false;
        try {
            if (audio.getState() != AudioRecord.STATE_INITIALIZED) throw new IOException("Microphone not initialized");
            audio.startRecording();
            if (audio.getRecordingState() != AudioRecord.RECORDSTATE_RECORDING) throw new IOException("Microphone not recording");
            ready = true;
            return input;
        } finally {
            if (!ready) input.close();
        }
    }

    private void capture(File cacheDir, InputFactory factory, LevelListener levels, CompletionListener completion) {
        short[] samples = new short[SAMPLE_RATE * 8];
        int count = 0;
        Failure failure = null;
        if (request == Request.RECORD) {
            boolean opened = false;
            try (Input input = factory.open()) {
                opened = true;
                short[] chunk = new short[1600];
                while (request == Request.RECORD && count < maxSamples) {
                    int read = input.read(chunk);
                    if (read < 0) throw new IOException("Microphone read failed: " + read);
                    if (read == 0) {
                        // Nonblocking reads let this same worker close the microphone on stop.
                        java.util.concurrent.locks.LockSupport.parkNanos(10_000_000L);
                        continue;
                    }
                    int take = Math.min(read, maxSamples - count);
                    if (count + take > samples.length) {
                        samples = Arrays.copyOf(samples, Math.min(maxSamples, Math.max(samples.length * 2, count + take)));
                    }
                    System.arraycopy(chunk, 0, samples, count, take);
                    count += take;
                    if (levels != null && request == Request.RECORD) {
                        double sum = 0;
                        for (int i = 0; i < take; i++) {
                            double v = chunk[i] / 32768.0;
                            sum += v * v;
                        }
                        double rms = Math.sqrt(sum / take);
                        int level = Math.max(12, liveWaveformLevel(rms));
                        main.post(() -> { if (request == Request.RECORD) levels.onLevel(level); });
                    }
                }
            } catch (IOException | RuntimeException error) {
                failure = opened ? Failure.READ : Failure.START;
            }
        }
        RecordedVoice result = null;
        if (request != Request.CANCEL && failure == null) {
            short[] captured = Arrays.copyOf(samples, count);
            int durationMs = (int) Math.round(count * 1000.0 / SAMPLE_RATE);
            byte[] wav = encodePCM16WAV(captured, SAMPLE_RATE);
            result = new RecordedVoice(wav, durationMs, computeWaveformPeaks(captured, WAVEFORM_BARS), writeTempFile(cacheDir, wav));
        }
        RecordedVoice clip = result;
        Failure error = failure;
        main.post(() -> {
            if (request == Request.CANCEL) {
                if (clip != null) clip.deleteLocalFile();
                completion.onComplete(null, null);
            } else completion.onComplete(clip, error);
        });
    }

    void finish() { if (request == Request.RECORD) request = Request.FINISH; }

    void cancel() { request = Request.CANCEL; }

    private static File writeTempFile(File cacheDir, byte[] wav) {
        if (cacheDir == null || wav.length <= 44) return null;
        File file = new File(cacheDir, "rec-" + UUID.randomUUID() + ".wav");
        try {
            if (!cacheDir.exists()) cacheDir.mkdirs();
            try (FileOutputStream out = new FileOutputStream(file)) {
                out.write(wav);
            }
            return file;
        } catch (IOException ignored) {
            file.delete();
            return null;
        }
    }

    /** Encodes mono 16-bit PCM samples into a canonical 44-byte header RIFF/WAVE payload. */
    static byte[] encodePCM16WAV(short[] samples, int sampleRate) {
        int length = samples == null ? 0 : samples.length;
        int dataBytes = length * 2;
        ByteBuffer buf = ByteBuffer.allocate(44 + dataBytes).order(ByteOrder.LITTLE_ENDIAN);
        buf.put((byte) 'R').put((byte) 'I').put((byte) 'F').put((byte) 'F');
        buf.putInt(36 + dataBytes);
        buf.put((byte) 'W').put((byte) 'A').put((byte) 'V').put((byte) 'E');
        buf.put((byte) 'f').put((byte) 'm').put((byte) 't').put((byte) ' ');
        buf.putInt(16);
        buf.putShort((short) 1); // PCM
        buf.putShort((short) 1); // mono
        buf.putInt(sampleRate);
        buf.putInt(sampleRate * 2);
        buf.putShort((short) 2);
        buf.putShort((short) 16);
        buf.put((byte) 'd').put((byte) 'a').put((byte) 't').put((byte) 'a');
        buf.putInt(dataBytes);
        for (int i = 0; i < length; i++) {
            buf.putShort(samples[i]);
        }
        return buf.array();
    }

    // 聊天和会议的实时波形使用同一显示曲线；各界面决定静音柱的最小高度。
    static int liveWaveformLevel(double rms) {
        return Math.min(100, (int) Math.round(Math.pow(rms, 0.55) * 140));
    }

    /** Computes normalized 10..100 RMS waveform peaks matching Web and server normalization. */
    static int[] computeWaveformPeaks(short[] samples, int bars) {
        if (bars <= 0) bars = WAVEFORM_BARS;
        int[] out = new int[bars];
        if (samples == null || samples.length == 0) {
            Arrays.fill(out, 12);
            return out;
        }
        double[] raw = new double[bars];
        double max = 0;
        for (int b = 0; b < bars; b++) {
            int start = (int) ((long) b * samples.length / bars);
            int end = (int) ((long) (b + 1) * samples.length / bars);
            if (end <= start) end = Math.min(samples.length, start + 1);
            double sum = 0;
            for (int i = start; i < end; i++) {
                double v = samples[i] / 32768.0;
                sum += v * v;
            }
            double rms = Math.sqrt(sum / Math.max(1, end - start));
            raw[b] = rms;
            if (rms > max) max = rms;
        }
        double scale = max > 0.01 ? max : 0.01;
        for (int b = 0; b < bars; b++) {
            double norm = Math.pow(Math.min(1.0, raw[b] / scale), 0.7);
            out[b] = Math.max(10, Math.min(100, (int) Math.round(10 + norm * 90)));
        }
        return out;
    }

    static String formatDuration(int durationMs) {
        int totalSeconds = Math.max(0, (int) Math.round(durationMs / 1000.0));
        int minutes = totalSeconds / 60;
        int seconds = totalSeconds % 60;
        return String.format(Locale.ROOT, "%d:%02d", minutes, seconds);
    }

    static String formatDuration(int durationMs, int minLength) {
        String duration = formatDuration(durationMs);
        StringBuilder padded = new StringBuilder();
        for (int i = duration.length(); i < minLength; i++) padded.append('0');
        return padded.append(duration).toString();
    }

    static JSONArray waveformArray(int[] waveform) {
        JSONArray array = new JSONArray();
        if (waveform != null) {
            for (int v : waveform) array.put(v);
        }
        return array;
    }

    static int[] parseWaveform(JSONArray array) {
        if (array == null || array.length() == 0) {
            int[] fallback = new int[28];
            Arrays.fill(fallback, 24);
            return fallback;
        }
        int[] out = new int[array.length()];
        for (int i = 0; i < array.length(); i++) {
            out[i] = Math.max(10, Math.min(100, array.optInt(i, 24)));
        }
        return out;
    }
}
