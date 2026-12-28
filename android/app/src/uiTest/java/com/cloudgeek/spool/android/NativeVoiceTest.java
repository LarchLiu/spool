package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.os.Looper;
import android.view.MotionEvent;
import android.view.View;
import android.widget.TextView;
import java.io.File;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.nio.charset.StandardCharsets;
import java.util.Collections;
import java.util.List;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.function.BooleanSupplier;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {35})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
public class NativeVoiceTest {

    @Test
    public void encodePCM16WAVProducesValid16kMonoHeaderAndSamples() {
        short[] samples = new short[1600]; // 100 ms at 16 kHz
        for (int i = 0; i < samples.length; i++) {
            samples[i] = (short) (Math.sin(2.0 * Math.PI * 440.0 * i / 16000.0) * 16000);
        }
        byte[] wav = NativeVoiceRecorder.encodePCM16WAV(samples, NativeVoiceRecorder.SAMPLE_RATE);
        assertEquals(44 + samples.length * 2, wav.length);
        assertEquals("RIFF", new String(wav, 0, 4, StandardCharsets.US_ASCII));
        assertEquals("WAVE", new String(wav, 8, 4, StandardCharsets.US_ASCII));
        assertEquals("fmt ", new String(wav, 12, 4, StandardCharsets.US_ASCII));
        assertEquals("data", new String(wav, 36, 4, StandardCharsets.US_ASCII));
        ByteBuffer buf = ByteBuffer.wrap(wav).order(ByteOrder.LITTLE_ENDIAN);
        assertEquals(1, buf.getShort(20)); // PCM
        assertEquals(1, buf.getShort(22)); // mono
        assertEquals(16000, buf.getInt(24)); // sample rate
        assertEquals(16, buf.getShort(34)); // bits per sample
        assertEquals(samples.length * 2, buf.getInt(40)); // data size

        int[] peaks = NativeVoiceRecorder.computeWaveformPeaks(samples, 32);
        assertEquals(32, peaks.length);
        for (int peak : peaks) {
            assertTrue("peak in range 0..100", peak >= 0 && peak <= 100);
            assertTrue("sine wave should produce audible peak", peak > 20);
        }
        JSONArray array = NativeVoiceRecorder.waveformArray(peaks);
        assertArrayEquals(peaks, NativeVoiceRecorder.parseWaveform(array));
        assertEquals("0:00", NativeVoiceRecorder.formatDuration(0));
        assertEquals("0:05", NativeVoiceRecorder.formatDuration(5000));
        assertEquals("1:05", NativeVoiceRecorder.formatDuration(65000));
        assertEquals(1_920_000, NativeVoiceRecorder.sampleLimit(120_000, 4 * 1024 * 1024));
        assertEquals(16_001, NativeVoiceRecorder.sampleLimit(120_000, 44 + 16_001 * 2 + 1));
        assertEquals(1_000, NativeVoiceRecorder.durationLimitMs(120_000, 44 + 16_001 * 2 + 1));
    }

    @Test
    public void staleTempFilesDeletesOnlyVoiceRecorderWavs() throws Exception {
        File dir = java.nio.file.Files.createTempDirectory("android-voice-clean-").toFile();
        File stale = new File(dir, "rec-old.wav");
        File keep = new File(dir, "other.txt");
        try {
            java.nio.file.Files.write(stale.toPath(), new byte[] {1, 2, 3});
            java.nio.file.Files.write(keep.toPath(), new byte[] {4, 5});
            File[] found = NativeVoiceRecorder.staleTempFiles(dir);
            assertEquals(1, found.length);
            assertEquals(stale, found[0]);
            NativeVoiceRecorder.deleteTempFiles(found);
            assertFalse(stale.exists());
            assertTrue(keep.exists());
        } finally {
            keep.delete();
            stale.delete();
            dir.delete();
        }
    }

    @Test
    public void finishAndCancelReturnWhileAReadIsBlockedAndReleaseBeforeCompletion() throws Exception {
        for (boolean cancel : new boolean[] {false, true}) {
            File dir = java.nio.file.Files.createTempDirectory("android-voice-").toFile();
            NativeVoiceRecorder recorder = new NativeVoiceRecorder();
            CountDownLatch entered = new CountDownLatch(1), unblock = new CountDownLatch(1);
            AtomicInteger closed = new AtomicInteger(), completed = new AtomicInteger();
            NativeVoiceRecorder.RecordedVoice[] result = {null};
            try {
                recorder.start(dir, () -> new NativeVoiceRecorder.Input() {
                    @Override public int read(short[] chunk) {
                        entered.countDown();
                        try {
                            if (!unblock.await(10, TimeUnit.SECONDS)) throw new IllegalStateException("Read not unblocked");
                        } catch (InterruptedException error) { throw new AssertionError(error); }
                        return chunk.length;
                    }
                    @Override public void close() { closed.incrementAndGet(); }
                }, null, (clip, error) -> {
                    assertSame(Looper.getMainLooper(), Looper.myLooper());
                    assertEquals(1, closed.get());
                    assertNull(error);
                    result[0] = clip;
                    completed.incrementAndGet();
                });
                assertTrue(entered.await(5, TimeUnit.SECONDS));
                // A delayed read must neither block the UI callback nor race with close().
                long start = System.nanoTime();
                recorder.finish();
                if (cancel) recorder.cancel();
                assertTrue("Stop waited for the read", System.nanoTime() - start < TimeUnit.SECONDS.toNanos(1));
                assertEquals(0, closed.get());
                unblock.countDown();
                await(() -> completed.get() != 0);
                assertEquals(1, completed.get());
                if (cancel) {
                    assertNull(result[0]);
                    assertArrayEquals(new String[0], dir.list());
                } else {
                    assertEquals(100, result[0].durationMs);
                    assertTrue(result[0].localFile.isFile());
                }
            } finally {
                recorder.cancel(); unblock.countDown();
                if (result[0] != null) result[0].deleteLocalFile();
                java.nio.file.Files.deleteIfExists(dir.toPath());
            }
        }
    }

    @Test
    public void cancellationBeforeMainDeliveryDeletesAnAlreadyWrittenWav() throws Exception {
        File dir = java.nio.file.Files.createTempDirectory("android-voice-").toFile();
        NativeVoiceRecorder recorder = new NativeVoiceRecorder();
        CountDownLatch sampled = new CountDownLatch(1);
        AtomicInteger completed = new AtomicInteger();
        try {
            recorder.start(dir, () -> new NativeVoiceRecorder.Input() {
                @Override public int read(short[] chunk) {
                    sampled.countDown();
                    return chunk.length;
                }
                @Override public void close() {}
            }, null, (clip, error) -> {
                completed.incrementAndGet();
                assertNull(clip);
                assertNull(error);
            });
            assertTrue(sampled.await(5, TimeUnit.SECONDS));
            recorder.finish();
            // Observe the file without draining the main looper, which would transfer ownership.
            await(() -> dir.list().length == 1, () -> {});
            recorder.cancel();
            await(() -> completed.get() != 0);
            assertEquals(1, completed.get());
            assertArrayEquals(new String[0], dir.list());
        } finally {
            recorder.cancel();
            for (File file : dir.listFiles()) java.nio.file.Files.deleteIfExists(file.toPath());
            java.nio.file.Files.deleteIfExists(dir.toPath());
        }
    }

    static void await(BooleanSupplier condition) throws InterruptedException {
        await(condition, () -> org.robolectric.Shadows.shadowOf(Looper.getMainLooper()).idle());
    }

    private static void await(BooleanSupplier condition, Runnable pump) throws InterruptedException {
        long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(5);
        while (!condition.getAsBoolean() && System.nanoTime() < deadline) {
            pump.run();
            if (!condition.getAsBoolean()) Thread.sleep(5);
        }
        assertTrue("Timed out waiting for audio worker", condition.getAsBoolean());
    }

    @Test
    public void voicePathValidationAcceptsOnlyCanonicalVoiceUrls() {
        String chat = "8dcf413ec5072a27955501f63041ea42", voice = "9fbaf7f249980d39a59074ec1bfbdee0";
        String path = "/api/chats/" + chat + "/voice";
        String canonical = path + "?id=" + voice;
        assertTrue(NativeFileData.voicePath(canonical));
        assertTrue(NativeFileData.allowedPath(canonical));
        for (String invalid : List.of(path + "/" + voice, path, path + "?id=..", canonical + "&id=" + voice,
                canonical + "&extra=1", canonical + "#fragment", canonical + "/a", path + "?id=%39" + voice.substring(1),
                "https://example.invalid" + canonical, "/api/chats/../voice?id=" + voice)) {
            assertFalse(invalid, NativeFileData.allowedPath(invalid));
        }
    }

    @Test
    public void voiceBubbleDisplaysDurationStatusAndTogglesTranscript() throws Exception {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            NativeVoiceBubble bubble = new NativeVoiceBubble(ui);
            JSONObject voice = new JSONObject()
                    .put("id", "v1")
                    .put("url", "/api/chats/c1/voice/v1")
                    .put("duration_ms", 12500)
                    .put("waveform", new JSONArray(new int[] {10, 40, 80, 60, 20}));

            bubble.bind(voice, "", true, null, null);
            assertEquals("0:13", bubble.durationView.getText().toString());
            assertEquals(View.VISIBLE, bubble.statusView.getVisibility());
            assertEquals(ui.t("Transcribing…"), bubble.statusView.getText().toString());
            assertEquals(View.GONE, bubble.transcriptToggle.getVisibility());
            assertEquals(View.GONE, bubble.transcriptView.getVisibility());

            bubble.bind(voice, "Check the failing Go tests", false, null, null);
            assertEquals(View.GONE, bubble.statusView.getVisibility());
            assertEquals(View.VISIBLE, bubble.transcriptToggle.getVisibility());
            assertEquals(View.GONE, bubble.transcriptView.getVisibility());

            bubble.transcriptToggle.performClick();
            assertEquals(View.VISIBLE, bubble.transcriptView.getVisibility());
            assertEquals("Check the failing Go tests", bubble.transcriptView.getText().toString());

            bubble.transcriptToggle.performClick();
            assertEquals(View.GONE, bubble.transcriptView.getVisibility());
        }
    }

    @Test @Config(sdk = {26, 35})
    public void playbackControlsAreFilledAndTimesKeepTheWaveformWidthStable() throws Exception {
        RuntimeEnvironment.setQualifiers("mdpi");
        for (boolean dark : new boolean[] {false, true}) for (int width : new int[] {320, 360, 412}) {
            try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
                NativeUi ui = new NativeUi(controller.get(), dark, "en");
                NativeVoiceBubble bubble = new NativeVoiceBubble(ui);
                java.util.ArrayDeque<Runnable> downloads = new java.util.ArrayDeque<>();
                NativeVoicePlayer player = new NativeVoicePlayer(downloads::add, url -> new byte[0]);
                JSONObject voice = new JSONObject().put("id", "clip").put("url", "/voice-fixture").put("duration_ms", 754000);
                controller.get().setContentView(bubble);
                bubble.bind(voice, "Transcript", false, player, null);
                layoutVoice(bubble, width);
                int waveWidth = bubble.waveform.getWidth(), timerWidth = bubble.durationView.getWidth();
                assertEquals("12:34", bubble.durationView.getText().toString());
                assertEquals(ui.dp(32), bubble.playButton.getWidth());
                assertEquals(ui.dp(15), bubble.playButton.getChildAt(0).getWidth());
                assertEquals(ui.dp(1), bubble.playButton.getChildAt(0).getTranslationX(), .01f);
                assertVoiceControlPixels(bubble, ui, false);
                voiceSnapshot(bubble, width, dark, "idle");

                player.seek("clip", 754000, 5f / 754, null);
                assertEquals("Seeking while paused still shows the total", "12:34", bubble.durationView.getText().toString());
                bubble.playButton.performClick();
                assertEquals("00:05", bubble.durationView.getText().toString());
                assertEquals("Pause voice message", bubble.playButton.getContentDescription());
                assertEquals(0, bubble.playButton.getChildAt(0).getTranslationX(), .01f);
                layoutVoice(bubble, width);
                assertEquals(timerWidth, bubble.durationView.getWidth());
                assertEquals(waveWidth, bubble.waveform.getWidth());
                assertVoiceControlPixels(bubble, ui, true);
                voiceSnapshot(bubble, width, dark, "playing");

                player.seek("clip", 754000, 61f / 754, null);
                assertEquals("01:01", bubble.durationView.getText().toString());
                layoutVoice(bubble, width);
                assertEquals(timerWidth, bubble.durationView.getWidth());
                assertEquals(waveWidth, bubble.waveform.getWidth());
                player.stopAll();
                assertEquals("12:34", bubble.durationView.getText().toString());

                NativeVoiceBar preview = new NativeVoiceBar(ui, () -> {}, () -> {});
                preview.bind(false, false, new NativeVoiceRecorder.RecordedVoice(new byte[0], 754000, new int[] {20, 80}, null));
                preview.playback(true, 5f / 754);
                assertEquals("00:05", preview.timerView.getText().toString());
                preview.playback(false, 5f / 754);
                assertEquals("12:34", preview.timerView.getText().toString());
            }
        }
    }

    private void layoutVoice(View view, int width) {
        view.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY),
                View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
        view.layout(0, 0, view.getMeasuredWidth(), view.getMeasuredHeight());
    }

    private void assertVoiceControlPixels(NativeVoiceBubble bubble, NativeUi ui, boolean playing) {
        Bitmap image = Bitmap.createBitmap(ui.dp(32), ui.dp(32), Bitmap.Config.ARGB_8888);
        try {
            bubble.playButton.draw(new Canvas(image));
            assertEquals("Circle matches Web's text color", ui.text, image.getPixel(ui.dp(3), ui.dp(16)));
            assertEquals("Glyph interiors are filled with Web's surface color", ui.surface, image.getPixel(ui.dp(13), ui.dp(16)));
            assertEquals("Pause bars keep their central gap", playing ? ui.text : ui.surface, image.getPixel(ui.dp(15), ui.dp(16)));
        } finally { image.recycle(); }
    }

    private void voiceSnapshot(NativeVoiceBubble bubble, int width, boolean dark, String state) throws Exception {
        File folder = new File(System.getProperty("spool.ui.artifacts"), "voice-player");
        java.nio.file.Files.createDirectories(folder.toPath());
        Bitmap image = Bitmap.createBitmap(bubble.getWidth(), bubble.getHeight(), Bitmap.Config.ARGB_8888);
        try {
            bubble.draw(new Canvas(image));
            String name = "native-api" + android.os.Build.VERSION.SDK_INT + "-" + width + (dark ? "-dark-" : "-light-") + state + ".png";
            try (java.io.FileOutputStream output = new java.io.FileOutputStream(new File(folder, name))) {
                assertTrue(image.compress(Bitmap.CompressFormat.PNG, 100, output));
            }
        } finally { image.recycle(); }
    }

    @Test
    public void userRowRendersVoiceWithOptionalAttachmentsAndNoDuplicateTextBubble() throws Exception {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            JSONObject voice = new JSONObject()
                    .put("id", "v2")
                    .put("url", "/api/chats/c1/voice/v2")
                    .put("duration_ms", 4200)
                    .put("waveform", new JSONArray(new int[] {20, 50, 70, 30}));
            JSONArray parts = NativeChatState.input("", new JSONArray(), voice);
            assertTrue(NativeUserRow.hasContent("", new JSONArray(), parts, 0, parts.length()));
            assertNotNull(NativeUserRow.voice(parts, 0, parts.length()));

            NativeUserRow row = new NativeUserRow(ui, null, "", 1000L, null, url -> {});
            List<NativeAttachmentCards.Item> files = Collections.singletonList(
                    new NativeAttachmentCards.Item("img-1", "screenshot.png", "image/png", "1 KB", "", null, null));
            row.bind(null, "Explain this screenshot", 1000L, files, voice, false, null, null);

            assertNotNull(row.attachments);
            assertNotNull(row.voiceBubble);
            assertEquals(View.VISIBLE, row.voiceBubble.getVisibility());
            assertEquals("0:04", row.voiceBubble.durationView.getText().toString());
            assertEquals(View.GONE, row.message.bubble.getVisibility());
        }
    }

    @Test
    public void queuedMessagesRenderVoiceBadgeAndFallbackText() throws Exception {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            NativeQueuedMessages queue = new NativeQueuedMessages(ui, id -> {}, id -> {}, id -> {}, (a, b) -> {});
            JSONArray items = new JSONArray().put(new JSONObject()
                    .put("id", "q1")
                    .put("message", "")
                    .put("voice", new JSONObject().put("id", "v3").put("duration_ms", 7000))
                    .put("created_at", 1000L));
            queue.bind(items, true, false);
            assertEquals(View.VISIBLE, queue.getVisibility());
            StringBuilder texts = new StringBuilder();
            collectTexts(queue, texts);
            assertTrue("duration badge rendered: " + texts, texts.toString().contains("0:07"));
            assertTrue("voice fallback text rendered: " + texts, texts.toString().contains(ui.t("Voice message")));
        }
    }

    @Test
    public void composerVoiceGestureConsumesReleaseAndCancellationOnTheSharedSendButton() {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            AtomicInteger toggles = new AtomicInteger(), starts = new AtomicInteger(), finishes = new AtomicInteger();
            AtomicInteger cancels = new AtomicInteger(), sends = new AtomicInteger();
            NativeUi.Composer composer = ui.new Composer("Message Codex", () -> {}, () -> {}, () -> {},
                    sends::incrementAndGet, toggles::incrementAndGet, starts::incrementAndGet,
                    finishes::incrementAndGet, cancels::incrementAndGet, () -> {});
            NativeUi.IconButton send = composer.send;
            composer.input.setText("Companion draft");
            assertEquals(View.GONE, composer.voice.getVisibility());

            composer.bindVoice(true, true, false, null);
            controller.get().setContentView(composer);
            composer.measure(View.MeasureSpec.makeMeasureSpec(ui.dp(360), View.MeasureSpec.EXACTLY),
                    View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
            composer.layout(0, 0, composer.getMeasuredWidth(), composer.getMeasuredHeight());
            assertTrue(composer.voice.getRight() <= composer.add.getLeft());
            assertEquals("Switch to text input", composer.voice.getContentDescription());
            composer.voice.performClick();
            assertEquals(1, toggles.get());
            assertEquals(View.GONE, composer.input.getVisibility());

            touch(send, MotionEvent.ACTION_DOWN);
            assertEquals(1, starts.get());
            composer.bindVoice(true, true, true, null);
            composer.voiceBar.reset(120_000);
            composer.voiceBar.updateElapsed(3000);
            assertEquals("0:03 / 2:00", composer.voiceBar.timerView.getText().toString());
            touch(send, MotionEvent.ACTION_CANCEL);
            assertEquals(1, cancels.get());
            assertEquals(0, finishes.get());

            composer.bindVoice(true, true, false, null);
            touch(send, MotionEvent.ACTION_DOWN);
            NativeVoiceRecorder.RecordedVoice clip = new NativeVoiceRecorder.RecordedVoice(new byte[0], 3000, new int[] {25, 75}, null);
            // The timer can cap the take and turn the shared button into Send before this finger is lifted.
            composer.bindVoice(true, true, false, clip);
            touch(send, MotionEvent.ACTION_UP);
            assertEquals(1, finishes.get());
            assertEquals(0, sends.get());

            composer.bindVoice(true, false, false, clip);
            assertEquals("Switch to voice input", composer.voice.getContentDescription());
            assertEquals("Companion draft", composer.input.getText().toString());
            assertEquals(View.VISIBLE, composer.input.getVisibility());
            assertEquals(View.VISIBLE, composer.voiceBar.getVisibility());
            assertEquals("0:03", composer.voiceBar.timerView.getText().toString());
            assertSame(composer.bottom, send.getParent());
            assertSame(send, composer.send);
            composer.voiceBar.cancelButton.performClick();
            assertEquals(2, cancels.get());
            send.performClick();
            assertEquals(1, sends.get());
        }
    }

    @Test public void accessibilityClicksStartAndFinishVoiceRecordingWithoutSending() {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            AtomicInteger starts = new AtomicInteger(), finishes = new AtomicInteger(), sends = new AtomicInteger();
            NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {},
                    sends::incrementAndGet, () -> {}, starts::incrementAndGet, finishes::incrementAndGet, () -> {}, () -> {});
            controller.get().setContentView(composer);
            composer.bindVoice(true, true, false, null); composer.bindVoiceHoldAction();
            assertEquals("android.widget.Button", composer.voiceBar.createAccessibilityNodeInfo().getClassName());
            assertTrue(composer.voiceBar.performAccessibilityAction(android.view.accessibility.AccessibilityNodeInfo.ACTION_CLICK, null));
            assertEquals(1, starts.get()); assertEquals(0, finishes.get());
            composer.bindVoice(true, true, true, null); composer.bindVoiceHoldAction();
            assertTrue(composer.voiceBar.performAccessibilityAction(android.view.accessibility.AccessibilityNodeInfo.ACTION_CLICK, null));
            assertEquals(1, starts.get()); assertEquals(1, finishes.get()); assertEquals(0, sends.get());
            NativeVoiceRecorder.RecordedVoice clip = new NativeVoiceRecorder.RecordedVoice(new byte[0], 3000, new int[] {25}, null);
            composer.bindVoice(true, true, false, clip); composer.bindVoiceHoldAction();
            assertFalse(composer.voiceBar.isClickable()); assertEquals(0, sends.get());
        }
    }

    @Test
    public void fullVoiceInputKeepsTheTextHeightAndHandlesHoldWithoutSending() {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            AtomicInteger starts = new AtomicInteger(), finishes = new AtomicInteger(), cancels = new AtomicInteger(), sends = new AtomicInteger();
            NativeUi.Composer composer = ui.new Composer("Message Codex", () -> {}, () -> {}, () -> {},
                    sends::incrementAndGet, () -> {}, starts::incrementAndGet, finishes::incrementAndGet, cancels::incrementAndGet, () -> {});
            controller.get().setContentView(composer);
            NativeVoiceBar area = composer.voiceBar;
            for (int width : new int[] {360, 1024}) {
                composer.bindVoice(true, false, false, null);
                measureComposer(composer, ui.dp(width));
                int textHeight = composer.input.getHeight(), boxHeight = composer.box.getHeight();

                composer.bindVoice(true, true, false, null);
                composer.bindVoiceHoldAction();
                measureComposer(composer, ui.dp(width));
                assertEquals(textHeight, area.getHeight());
                assertEquals(boxHeight, composer.box.getHeight());
                assertEquals("Hold to record", area.getContentDescription());
                int before = starts.get();
                touch(area, MotionEvent.ACTION_DOWN);
                assertEquals(before + 1, starts.get());

                composer.bindVoice(true, true, true, null);
                composer.bindVoiceHoldAction();
                measureComposer(composer, ui.dp(width));
                assertEquals(boxHeight, composer.box.getHeight());
                int finished = finishes.get();
                touch(area, MotionEvent.ACTION_UP);
                assertEquals(finished + 1, finishes.get());
                NativeVoiceRecorder.RecordedVoice clip = new NativeVoiceRecorder.RecordedVoice(new byte[0], 3000, new int[] {25, 75}, null);
                composer.bindVoice(true, true, false, clip);
                composer.bindVoiceHoldAction();
                measureComposer(composer, ui.dp(width));
                assertEquals(boxHeight, composer.box.getHeight());
                assertFalse(area.isClickable());
                assertEquals(0, sends.get());

                composer.bindVoice(true, true, false, null);
                composer.bindVoiceHoldAction();
                touch(area, MotionEvent.ACTION_DOWN);
                int canceled = cancels.get();
                touch(area, MotionEvent.ACTION_CANCEL);
                assertEquals(canceled + 1, cancels.get());
                assertEquals(finished + 1, finishes.get());
            }
        }
    }

    private static void measureComposer(NativeUi.Composer composer, int width) {
        composer.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY),
                View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
        composer.layout(0, 0, composer.getMeasuredWidth(), composer.getMeasuredHeight());
    }

    static void touch(View view, int action) {
        MotionEvent event = MotionEvent.obtain(0, 0, action, view.getWidth() / 2f, view.getHeight() / 2f, 0);
        try { assertTrue(view.dispatchTouchEvent(event)); } finally { event.recycle(); }
    }

    private static void collectTexts(View view, StringBuilder out) {
        if (view instanceof TextView) {
            CharSequence text = ((TextView) view).getText();
            if (text != null) out.append(text).append('\n');
        }
        if (view instanceof android.view.ViewGroup) {
            android.view.ViewGroup group = (android.view.ViewGroup) view;
            for (int i = 0; i < group.getChildCount(); i++) {
                collectTexts(group.getChildAt(i), out);
            }
        }
    }
}
