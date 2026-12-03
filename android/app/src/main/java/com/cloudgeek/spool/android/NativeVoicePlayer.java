package com.cloudgeek.spool.android;

import android.media.AudioAttributes;
import android.media.MediaDataSource;
import android.media.MediaPlayer;
import android.os.Handler;
import android.os.Looper;

import java.io.File;
import java.util.concurrent.Executor;
import java.util.concurrent.RejectedExecutionException;

/** 播放服务端录音时重新鉴权，下载的内容只保留在播放器内存中。 */
final class NativeVoicePlayer {
    interface Loader {
        byte[] load(String path) throws Exception;
    }

    interface Listener {
        void onState(boolean playing, float progress, int currentMs, boolean error);
    }

    private final Executor worker;
    private final Loader loader;
    private final Handler main = new Handler(Looper.getMainLooper());
    private MediaPlayer player;
    private WavSource source;
    private String activeKey = "";
    private Listener activeListener;
    private int activeDurationMs, resumePositionMs;
    private int pendingSeekMs = -1;
    private boolean loading;
    private int generation;
    private final Runnable tick = new Runnable() {
        @Override public void run() {
            main.removeCallbacks(this);
            MediaPlayer mp = player;
            if (mp == null || activeListener == null) return;
            try {
                if (mp.isPlaying()) {
                    int pos = pendingSeekMs >= 0 ? pendingSeekMs : Math.max(0, mp.getCurrentPosition());
                    int total = Math.max(1, mp.getDuration() > 0 ? mp.getDuration() : activeDurationMs);
                    activeListener.onState(true, Math.max(0f, Math.min(1f, pos / (float) total)), pos, false);
                    main.postDelayed(this, 100);
                }
            } catch (IllegalStateException ignored) {}
        }
    };

    NativeVoicePlayer(Executor worker, Loader loader) {
        this.worker = worker;
        this.loader = loader;
    }

    boolean isPlaying(String key) {
        return key != null && key.equals(activeKey) && (loading || player != null && safeIsPlaying(player));
    }

    boolean isActive(String key) {
        return key != null && key.equals(activeKey);
    }

    void bindListener(String key, Listener listener) {
        if (key != null && key.equals(activeKey)) {
            activeListener = listener;
            if (listener == null) return;
            MediaPlayer mp = player;
            if (mp != null && safeIsPlaying(mp)) {
                tick.run();
            } else {
                int total = Math.max(1, activeDurationMs);
                float ratio = Math.max(0f, Math.min(1f, resumePositionMs / (float) total));
                listener.onState(loading, ratio, resumePositionMs, false);
            }
        }
    }

    void unbindListener(String key, Listener listener) {
        if (key != null && key.equals(activeKey) && activeListener == listener) {
            activeListener = null;
        }
    }

    void toggle(String key, String url, File localFile, int durationMs, Listener listener) {
        if (key == null || key.isEmpty()) return;
        if (key.equals(activeKey)) {
            if (loading) {
                stopAll();
                return;
            }
            if (player != null && safeIsPlaying(player)) {
                resumePositionMs = pendingSeekMs >= 0 ? pendingSeekMs : safePosition(player);
                int total = Math.max(1, safeDuration(player, activeDurationMs));
                ++generation;
                releasePlayback();
                if (listener != null) listener.onState(false, resumePositionMs / (float) total, resumePositionMs, false);
                return;
            }
            releasePlayback();
        } else {
            stopAll();
        }
        activeKey = key;
        activeListener = listener;
        activeDurationMs = Math.max(1, durationMs);
        final int token = ++generation;
        if (localFile != null && localFile.isFile()) {
            start(token, localFile, null);
            return;
        }
        if (url == null || url.isEmpty() || loader == null) {
            notifyError(token);
            return;
        }
        loading = true;
        if (listener != null) {
            float ratio = Math.max(0f, Math.min(1f, resumePositionMs / (float) activeDurationMs));
            listener.onState(true, ratio, resumePositionMs, false);
        }
        try {
            worker.execute(() -> {
                try {
                    byte[] bytes = loader.load(url);
                    if (bytes == null || bytes.length == 0) throw new IllegalStateException("empty voice payload");
                    main.post(() -> start(token, null, bytes));
                } catch (Exception error) {
                    main.post(() -> notifyError(token));
                }
            });
        } catch (RejectedExecutionException error) {
            notifyError(token);
        }
    }

    void seek(String key, float ratio) {
        seek(key, activeDurationMs, ratio, activeListener);
    }

    void seek(String key, int durationMs, float ratio, Listener listener) {
        if (key == null || key.isEmpty()) return;
        float clamped = Math.max(0f, Math.min(1f, ratio));
        if (!key.equals(activeKey)) {
            stopAll();
            activeKey = key;
            activeListener = listener;
            activeDurationMs = Math.max(1, durationMs);
            resumePositionMs = Math.round(clamped * activeDurationMs);
            if (listener != null) listener.onState(false, clamped, resumePositionMs, false);
            return;
        }
        if (listener != null) activeListener = listener;
        if (durationMs > 0 && player == null) activeDurationMs = durationMs;
        if (player == null) {
            resumePositionMs = Math.round(clamped * Math.max(1, activeDurationMs));
            if (activeListener != null) activeListener.onState(loading, clamped, resumePositionMs, false);
            return;
        }
        try {
            int total = Math.max(1, safeDuration(player, activeDurationMs));
            int target = Math.round(clamped * total);
            resumePositionMs = target;
            pendingSeekMs = target;
            player.seekTo(target);
            if (activeListener != null) {
                activeListener.onState(safeIsPlaying(player), clamped, target, false);
            }
        } catch (Exception ignored) {}
    }

    void stop(String key) {
        if (key.equals(activeKey)) stopAll();
    }

    void stopAll() {
        reset(false);
    }

    private void reset(boolean error) {
        ++generation;
        Listener previous = activeListener;
        activeKey = "";
        activeListener = null;
        resumePositionMs = 0;
        releasePlayback();
        if (previous != null) previous.onState(false, 0f, 0, error);
    }

    private void releasePlayback() {
        loading = false;
        pendingSeekMs = -1;
        main.removeCallbacks(tick);
        MediaPlayer mp = player;
        player = null;
        if (mp != null) {
            try { mp.release(); } catch (Exception ignored) {}
        }
        WavSource input = source;
        source = null;
        if (input != null) input.close();
    }

    private void start(int token, File file, byte[] bytes) {
        if (token != generation) return;
        releasePlayback();
        try {
            MediaPlayer mp = player = new MediaPlayer();
            mp.setAudioAttributes(new AudioAttributes.Builder()
                    .setUsage(AudioAttributes.USAGE_MEDIA)
                    .setContentType(AudioAttributes.CONTENT_TYPE_SPEECH)
                    .build());
            if (file == null) {
                source = new WavSource(bytes);
                mp.setDataSource(source);
            } else {
                mp.setDataSource(file.getAbsolutePath());
            }
            mp.setOnCompletionListener(done -> {
                if (token == generation) stopAll();
            });
            mp.setOnErrorListener((ignored, what, extra) -> {
                notifyError(token);
                return true;
            });
            mp.setOnSeekCompleteListener(done -> {
                if (token == generation && player == done) {
                    pendingSeekMs = -1;
                    if (activeListener != null && safeIsPlaying(done)) tick.run();
                }
            });
            mp.prepare();
            if (resumePositionMs > 0) {
                int total = Math.max(1, safeDuration(mp, activeDurationMs));
                int target = Math.min(resumePositionMs, total);
                pendingSeekMs = target;
                mp.seekTo(target);
            }
            mp.start();
            tick.run();
        } catch (Exception error) {
            notifyError(token);
        }
    }

    private void notifyError(int token) {
        if (token == generation) reset(true);
    }

    private static final class WavSource extends MediaDataSource {
        private byte[] bytes;

        WavSource(byte[] bytes) { this.bytes = bytes; }

        @Override public synchronized long getSize() { return bytes == null ? 0 : bytes.length; }

        @Override public synchronized int readAt(long position, byte[] buffer, int offset, int size) {
            if (size == 0) return 0;
            if (bytes == null || position < 0 || position >= bytes.length) return -1;
            int count = Math.min(size, bytes.length - (int) position);
            System.arraycopy(bytes, (int) position, buffer, offset, count);
            return count;
        }

        @Override public synchronized void close() { bytes = null; }
    }

    private static boolean safeIsPlaying(MediaPlayer mp) {
        try { return mp.isPlaying(); } catch (Exception ignored) { return false; }
    }

    private static int safePosition(MediaPlayer mp) {
        try { return Math.max(0, mp.getCurrentPosition()); } catch (Exception ignored) { return 0; }
    }

    private static int safeDuration(MediaPlayer mp, int fallback) {
        try { int d = mp.getDuration(); return d > 0 ? d : fallback; } catch (Exception ignored) { return fallback; }
    }
}
