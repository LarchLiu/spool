package com.cloudgeek.spool.android;

import static org.junit.Assert.assertArrayEquals;
import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertTrue;
import static org.robolectric.Shadows.shadowOf;

import android.media.MediaDataSource;
import android.media.MediaPlayer;
import android.os.Looper;
import java.io.IOException;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.List;
import org.junit.Before;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RobolectricTestRunner;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.Implementation;
import org.robolectric.annotation.Implements;
import org.robolectric.shadows.ShadowMediaPlayer;
import org.robolectric.shadows.util.DataSource;

@RunWith(RobolectricTestRunner.class)
@Config(sdk = 35, shadows = NativeVoicePlayerTest.MemoryPlayer.class)
public class NativeVoicePlayerTest {
    private static final String URL = "/api/chats/8dcf413ec5072a27955501f63041ea42/voice?id=9fbaf7f249980d39a59074ec1bfbdee0";
    private final ArrayDeque<Runnable> worker = new ArrayDeque<>();
    private final List<String> loads = new ArrayList<>();
    private final byte[] wave = NativeVoiceRecorder.encodePCM16WAV(new short[8000], 16000);
    private final Playback state = new Playback();
    private boolean authorized;
    private NativeVoicePlayer player;

    @Implements(MediaPlayer.class)
    public static class MemoryPlayer extends ShadowMediaPlayer {
        static MediaDataSource source;
        static int lastSeekMs;

        @Override @Implementation
        protected void setDataSource(MediaDataSource data) throws IOException {
            source = data;
            addMediaInfo(DataSource.toDataSource(data), new MediaInfo(500, 0));
            super.setDataSource(data);
        }

        @Override @Implementation
        protected void seekTo(int msec) {
            lastSeekMs = msec;
            super.seekTo(msec);
        }
    }

    private static final class Playback implements NativeVoicePlayer.Listener {
        boolean playing, error;
        float progress;
        int currentMs;

        @Override public void onState(boolean playing, float progress, int currentMs, boolean error) {
            this.playing = playing;
            this.progress = progress;
            this.currentMs = currentMs;
            this.error = error;
        }
    }

    @Before public void setup() {
        MemoryPlayer.source = null;
        MemoryPlayer.lastSeekMs = -1;
        authorized = true;
        player = new NativeVoicePlayer(worker::add, url -> {
            loads.add(url);
            if (!authorized) throw new IOException("录音访问已撤销");
            return wave;
        });
    }

    @Test public void remoteResumeChecksAuthorizationAndReleasesMemoryOnPause() throws Exception {
        player.toggle("clip", URL, null, 500, state);
        runWorker();
        assertTrue(state.playing);
        assertEquals(List.of(URL), loads);
        MediaDataSource source = MemoryPlayer.source;
        assertEquals(wave.length, source.getSize());
        byte[] header = new byte[4];
        assertEquals(4, source.readAt(0, header, 0, header.length));
        assertArrayEquals(new byte[]{'R', 'I', 'F', 'F'}, header);

        player.toggle("clip", URL, null, 500, state);
        assertFalse(state.playing);
        assertEquals(0, source.getSize());
        authorized = false;
        player.toggle("clip", URL, null, 500, state);
        runWorker();
        assertEquals(List.of(URL, URL), loads);
        assertTrue(state.error);
        assertFalse(state.playing);
    }

    @Test public void stoppedPlaybackCannotStartFromALateDownload() {
        player.toggle("clip", URL, null, 500, state);
        assertTrue(state.playing);
        player.stopAll();
        runWorker();
        assertFalse(state.playing);
        assertFalse(state.error);
        assertEquals(null, MemoryPlayer.source);
    }

    @Test public void seekWorksBeforeStartAndWhilePaused() {
        player.seek("clip", 500, 0.5f, state);
        assertFalse(state.playing);
        assertEquals(0.5f, state.progress, 0.01f);
        assertEquals(250, state.currentMs);

        player.toggle("clip", URL, null, 500, state);
        runWorker();
        assertTrue(state.playing);
        assertEquals(250, MemoryPlayer.lastSeekMs);
        assertEquals(250, state.currentMs);

        player.toggle("clip", URL, null, 500, state);
        assertFalse(state.playing);
        player.seek("clip", 500, 0.8f, state);
        assertFalse(state.playing);
        assertEquals(400, state.currentMs);
        assertEquals(0.8f, state.progress, 0.01f);

        player.toggle("clip", URL, null, 500, state);
        runWorker();
        assertTrue(state.playing);
        assertEquals(400, MemoryPlayer.lastSeekMs);
        assertEquals(400, state.currentMs);
    }

    private void runWorker() {
        worker.remove().run();
        shadowOf(Looper.getMainLooper()).idle();
    }
}
