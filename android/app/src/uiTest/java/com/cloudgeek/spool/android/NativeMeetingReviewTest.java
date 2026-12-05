package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.app.AlertDialog;
import android.media.MediaPlayer;
import android.os.Looper;
import android.view.View;
import android.view.ViewGroup;
import android.widget.SeekBar;
import android.widget.TextView;
import java.io.File;
import java.io.IOException;
import java.nio.file.Files;
import java.time.Duration;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.List;
import java.util.function.Predicate;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RobolectricTestRunner;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.shadows.ShadowAlertDialog;
import org.robolectric.shadows.ShadowMediaPlayer;
import org.robolectric.util.ReflectionHelpers;

@RunWith(RobolectricTestRunner.class)
@Config(sdk = 35)
public class NativeMeetingReviewTest {
    private final NativeMeetingSpool.Scope scope = new NativeMeetingSpool.Scope("profile", "https://spool.example", "account", "project");

    @Test public void archiveDistinguishesAnUnsupportedServerFromRevokedProjectAccess() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            var ui = new NativeUi(controller.get(), false, "en");
            var worker = new ArrayDeque<Runnable>();
            var api = new NativeMeetingApi() {
                boolean visible = true, supported, missingOnce;
                int probeStatus;
                Runnable checking = () -> {};
                @Override public void close() {}
                @Override public void verify() {}
                @Override public Boolean meetingsSupported() { return supported ? true : null; }
                @Override public boolean projectVisible() throws Exception {
                    idle(0); checking.run();
                    if (probeStatus != 0) throw new NativeMeetingNetwork.Failure(probeStatus, "Project probe failed");
                    return visible;
                }
                @Override public JSONObject request(String id, String action, JSONObject body) throws Exception {
                    assertEquals("", id);
                    assertEquals("read", action);
                    if (!supported || !visible || missingOnce) {
                        missingOnce = false;
                        throw new NativeMeetingNetwork.Failure(404, "Not found");
                    }
                    return new JSONObject().put("can_record", true).put("meetings", new JSONArray()
                            .put(new JSONObject().put("id", "meeting-1").put("title", "Cached archive row")));
                }
            };
            var window = new NativeMeetingWindow(ui, scope, NativeMeetingCapture.get(controller.get()), "Project",
                    this::login, worker::add, (title, failed) -> fail("Unexpected capture start"), id -> {}, "", (auth, project) -> api);
            window.show();
            try {
                View root = window.getWindow().getDecorView();
                drain(worker);
                assertTrue(window.isShowing());
                assertNotNull(find(root, text(ui.t("meetings.serverUnavailable"))));
                assertFalse(find(root, description(ui.t("meetings.record"))).isEnabled());
                assertNull(find(root, text(ui.t("meetings.empty"))));

                api.supported = true;
                assertNull(find(root, description(ui.t("Refresh"))));
                assertTrue(find(root, text(ui.t("Retry"))).performClick());
                drain(worker);
                assertNull(find(root, text(ui.t("meetings.serverUnavailable"))));
                assertNotNull(find(root, text("Cached archive row")));
                View record = find(root, description(ui.t("meetings.record")));
                assertTrue(record.isEnabled());
                record.performClick();
                AlertDialog prompt = ShadowAlertDialog.getLatestAlertDialog();
                assertTrue(prompt.isShowing());

                api.checking = () -> {
                    assertNull(find(root, text("Cached archive row")));
                    assertFalse(record.isEnabled());
                    assertFalse(prompt.isShowing());
                    prompt.getButton(AlertDialog.BUTTON_POSITIVE).performClick();
                    idle(0);
                };
                api.missingOnce = true;
                api.probeStatus = 503;
                idle(4_000); drain(worker);
                assertTrue(window.isShowing());
                assertNotNull(find(root, text(ui.t("meetings.connectionLost"))));
                assertNull(find(root, text(ui.t("meetings.serverUnavailable"))));

                api.probeStatus = 0;
                api.missingOnce = true;
                assertTrue(find(root, text(ui.t("Retry"))).performClick()); drain(worker);
                assertNotNull(find(root, text("Cached archive row")));
                assertTrue(record.isEnabled());
                assertNull(find(root, text(ui.t("meetings.serverUnavailable"))));

                api.visible = false;
                idle(4_000); drain(worker);
                assertFalse(window.isShowing());
            } finally { if (window.isShowing()) window.dismiss(); }
        }
    }

    @Test public void notificationDistinguishesMissingMeetingFromMissingArchiveAndExpiredLogin() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            var worker = new ArrayDeque<Runnable>();
            var ui = new NativeUi(controller.get(), false, "en");
            var api = new NativeMeetingApi() {
                boolean archive = true, expired;
                @Override public void close() {}
                @Override public void verify() {}
                @Override public boolean projectVisible() throws Exception {
                    if (expired) throw new NativeMeetingNetwork.Failure(401, "Expired");
                    return true;
                }
                @Override public JSONObject request(String id, String action, JSONObject body) throws Exception {
                    if (id.isEmpty() && archive) return new JSONObject().put("meetings", new JSONArray());
                    throw new NativeMeetingNetwork.Failure(404, "Meeting not found");
                }
            };
            var window = new NativeMeetingWindow(ui, scope, NativeMeetingCapture.get(controller.get()), "Project",
                    this::login, worker::add, (title, failed) -> fail("Unexpected capture start"), id -> {}, "meeting-1", (auth, project) -> api);
            window.show();
            try {
                View root = window.getWindow().getDecorView();
                drain(worker);
                assertNotNull(find(root, text("Meeting not found")));
                assertNull(find(root, text(ui.t("meetings.serverUnavailable"))));
                api.archive = false;
                assertTrue(find(root, text(ui.t("Retry"))).performClick()); drain(worker);
                assertTrue(window.isShowing());
                assertNotNull(find(root, text(ui.t("meetings.serverUnavailable"))));
                api.expired = true;
                assertTrue(find(root, text(ui.t("Retry"))).performClick()); drain(worker);
                assertFalse(window.isShowing());
            } finally { if (window.isShowing()) window.dismiss(); }
        }
    }

    @Test @Config(qualifiers = "w360dp-h800dp-mdpi")
    @org.robolectric.annotation.GraphicsMode(org.robolectric.annotation.GraphicsMode.Mode.NATIVE)
    public void compactEmptyMeetingsShowsOverviewBeforeOpeningArchive() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            var ui = new NativeUi(controller.get(), false, "en");
            var worker = new ArrayDeque<Runnable>();
            var starts = new ArrayList<String>();
            var window = new NativeMeetingWindow(ui, scope, NativeMeetingCapture.get(controller.get()), "Example",
                    this::login, worker::add, (title, failed) -> starts.add(title), id -> {}, "",
                    (auth, project) -> new NativeMeetingApi() {
                        @Override public void close() {}
                        @Override public void verify() {}
                        @Override public JSONObject request(String id, String action, JSONObject body) throws Exception {
                            assertEquals("", id);
                            assertEquals("read", action);
                            return new JSONObject().put("can_record", true).put("meetings", new JSONArray());
                        }
                    });
            window.show();
            try {
                View root = window.getWindow().getDecorView();
                View toolbar = find(root, v -> v instanceof NativeProjectPluginToolbar);
                View record = find(toolbar, description(ui.t("meetings.record")));
                assertFalse(record.isEnabled());
                assertNotNull(find(root, text(ui.t("Loading…"))));
                assertNull(find(root, text(ui.t("meetings.empty"))));
                assertNull(findArchive(root));
                drain(worker);
                root.measure(View.MeasureSpec.makeMeasureSpec(360, View.MeasureSpec.EXACTLY),
                        View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
                root.layout(0, 0, 360, 800);
                ProjectPluginScreenshots.capture(root, "meetings-360");
                assertNull(findArchive(root));
                View empty = find(root, text(ui.t("meetings.empty")));
                assertTrue(empty.isShown());
                assertEquals(((View) empty.getParent()).getWidth(), empty.getLeft() + empty.getRight(), 1);
                assertTrue(record.isEnabled());

                assertTrue(find(toolbar, description(ui.t("meetings.archive"))).performClick());
                NativeDrawer drawer = findArchive(root);
                assertNotNull(find(drawer, text(ui.t("meetings.empty"))));
                assertNull(find(drawer, description(ui.t("meetings.record"))));
                assertNull(find(drawer, description(ui.t("Refresh"))));
                assertTrue(find(drawer, description(ui.t("Close sidebar"))).performClick());
                idle(250);
                assertNull(findArchive(root));
                assertSame(empty, find(root, text(ui.t("meetings.empty"))));

                assertTrue(record.performClick());
                AlertDialog prompt = ShadowAlertDialog.getLatestAlertDialog();
                prompt.getButton(AlertDialog.BUTTON_POSITIVE).performClick(); idle(0);
                assertEquals(List.of(ui.t("meetings.meeting")), starts);
            } finally { window.dismiss(); }
        }
    }

    @Test @Config(qualifiers = "w360dp-h800dp-mdpi")
    public void compactToolbarShowsProjectAndOpensArchiveAndRecordPrompt() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            var activity = controller.get();
            var ui = new NativeUi(activity, false, "en");
            List<String> starts = new ArrayList<>(), reads = new ArrayList<>();
            var meeting = new JSONObject().put("id", "meeting-1").put("title", "Review").put("status", "complete");
            var window = new NativeMeetingWindow(ui, scope, NativeMeetingCapture.get(activity), "Example Project",
                    this::login, Runnable::run, (title, failed) -> starts.add(title), id -> {}, "meeting-1",
                    (auth, project) -> new NativeMeetingApi() {
                        @Override public void close() {}
                        @Override public void verify() {}
                        @Override public JSONObject request(String id, String action, JSONObject body) throws Exception {
                            assertEquals("read", action);
                            reads.add(id);
                            return id.isEmpty() ? new JSONObject().put("can_record", true).put("meetings", new JSONArray().put(meeting)) : meeting;
                        }
                    });
            window.show();
            try {
                idle(0);
                View root = window.getWindow().getDecorView();
                View toolbar = find(root, view -> view instanceof NativeProjectPluginToolbar);
                toolbar.measure(View.MeasureSpec.makeMeasureSpec(360, View.MeasureSpec.EXACTLY),
                        View.MeasureSpec.makeMeasureSpec(56, View.MeasureSpec.EXACTLY));
                toolbar.layout(0, 0, 360, 56);
                assertTrue(find(toolbar, text("Example Project")).isShown());
                assertFalse(find(toolbar, text("Meetings")).isShown());
                View originalDetail = find(root, text("Review"));
                assertNotNull(originalDetail);
                View archive = find(toolbar, description("Meeting archive"));
                assertTrue(archive.performClick()); idle(0);
                NativeDrawer drawer = findArchive(root);
                assertNotNull(find(drawer, text("Meeting archive")));
                assertNull(find(drawer, description("Back")));
                assertNull(find(toolbar, description("Back")));
                assertNull(find(drawer, description("Record")));
                assertNull(find(drawer, description("Refresh")));
                root.measure(View.MeasureSpec.makeMeasureSpec(360, View.MeasureSpec.EXACTLY),
                        View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
                root.layout(0, 0, 360, 800);
                int[] toolbarAt = new int[2], drawerAt = new int[2];
                toolbar.getLocationInWindow(toolbarAt);
                drawer.getLocationInWindow(drawerAt);
                assertTrue("The archive must not cover the main toolbar", drawerAt[1] >= toolbarAt[1] + toolbar.getHeight());
                assertNull(find(toolbar, description("Refresh")));
                int requests = reads.size();
                idle(4_000);
                assertEquals(List.of(""), reads.subList(requests, reads.size()));
                View record = find(toolbar, description("Record"));
                assertTrue(record.isShown());
                assertEquals("Record", ((TextView) record).getText().toString());
                assertNotNull(((TextView) record).getCompoundDrawablesRelative()[0]);
                assertTrue(find(toolbar, description("Close")).getRight() <= toolbar.getWidth());
                assertTrue(record.isEnabled());
                assertTrue(record.performClick());
                AlertDialog prompt = ShadowAlertDialog.getLatestAlertDialog();
                prompt.getButton(AlertDialog.BUTTON_POSITIVE).performClick(); idle(0);
                assertEquals(List.of("Meeting"), starts);
                assertTrue(find(drawer, description("Close sidebar")).performClick()); idle(250);
                assertNull(findArchive(root));
                assertTrue(window.isShowing());
                assertSame(originalDetail, find(root, text("Review")));
                assertTrue(archive.performClick()); idle(0);
                window.onBackPressed(); idle(250);
                assertNull(findArchive(root));
                assertTrue(window.isShowing());
                assertTrue(find(toolbar, description("Close")).performClick());
                assertFalse(window.isShowing());
            } finally { window.dismiss(); }
        }
    }

    @Test public void transcriptSpeakerLabelsAreReadOnlyEvenForTheOwner() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeMeetingWindow window = window(controller.get(), true);
            try {
                View root = window.getWindow().getDecorView();
                View label = find(root, text("Unassigned speaker"));
                assertNotNull(label);
                assertFalse(label.isClickable());
                assertNull(find(root, description("Change speaker at 00:01: Unassigned speaker")));
            } finally { window.dismiss(); }
        }
    }

    @Test public void suggestedDraftUsesBoardPermissionInsteadOfMeetingOwnership() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            for (boolean canEdit : new boolean[]{false, true}) {
                NativeMeetingWindow window = window(controller.get(), !canEdit);
                try {
                    ReflectionHelpers.<JSONObject>getField(window, "detail").put("notes_chat_id", "notes-1");
                    JSONObject notes = new JSONObject().put("notes_chat_id", "notes-1").put("can_edit", canEdit).put("status", "completed")
                            .put("task_suggestions", new JSONArray().put(new JSONObject().put("title", "Check the release")));
                    ReflectionHelpers.setField(window, "notes", notes);
                    View root = window.getWindow().getDecorView();
                    View tab = find(root, text("Suggested tasks"));
                    assertNotNull(tab);
                    assertTrue(tab.performClick());
                    assertNotNull(find(root, text("Check the release")));
                    assertEquals(canEdit, find(root, text("Review Kanban draft")) != null);
                } finally {
                    window.dismiss();
                }
            }
        }
    }

    @Test public void savedDraftMarksOnlyItsSuggestionAndBlocksDuplicateSubmission() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            ArrayDeque<Runnable> worker = new ArrayDeque<>();
            List<String> titles = new ArrayList<>();
            NativeMeetingWindow window = new NativeMeetingWindow(new NativeUi(controller.get(), false, "en"), scope,
                    NativeMeetingCapture.get(controller.get()), "Project", this::login, worker::add,
                    (title, failed) -> fail("Unexpected capture start"), id -> {}, "meeting-1", (auth, project) -> new NativeMeetingApi() {
                @Override public void close() {}
                @Override public void verify() {}
                @Override public JSONObject request(String id, String action, JSONObject body) throws Exception {
                    return switch (action) {
                        case "read" -> new JSONObject().put("status", "complete").put("notes_chat_id", "notes-1");
                        case "review" -> new JSONObject().put("notes_chat_id", "notes-1").put("can_edit", true).put("status", "completed")
                                .put("task_suggestions", new JSONArray().put(new JSONObject().put("title", "Check release"))
                                        .put(new JSONObject().put("title", "Update checklist")));
                        case "draft" -> {
                            assertEquals("meeting-1", id);
                            assertEquals("notes-1", body.getString("notes_chat_id"));
                            assertEquals(0, body.getInt("suggestion_index"));
                            titles.add(body.getString("title"));
                            if (titles.size() == 1) throw new NativeMeetingNetwork.Failure(503, "Try again");
                            yield new JSONObject().put("id", "task-1");
                        }
                        default -> throw new AssertionError(action);
                    };
                }
            });
            window.show();
            try {
                View root = window.getWindow().getDecorView();
                drain(worker);
                find(root, text("Suggested tasks")).performClick();
                drain(worker);
                for (int attempt = 0; attempt < 2; attempt++) {
                    View review = find(root, text("Review Kanban draft"));
                    assertNotNull(review);
                    assertTrue(review.isEnabled());
                    review.performClick();
                    AlertDialog editor = ShadowAlertDialog.getLatestAlertDialog();
                    View confirm = editor.getButton(AlertDialog.BUTTON_POSITIVE);
                    confirm.performClick();
                    confirm.performClick();
                    idle(0);
                    assertEquals(1, worker.size());
                    assertNull(find(root, text("Saved")));
                    assertFalse(find(root, text("Review Kanban draft")).isEnabled());
                    drain(worker);
                    assertEquals(attempt + 1, titles.size());
                }
                assertEquals(List.of("Check release", "Check release"), titles);
                idle(4_100);
                drain(worker);
                View saved = find(root, text("Saved"));
                assertNotNull(saved);
                View next = find(root, text("Review Kanban draft"));
                assertNotNull(next);
                next.performClick();
                AlertDialog editor = ShadowAlertDialog.getLatestAlertDialog();
                assertNotNull(find(editor.getWindow().getDecorView(), text("Update checklist")));
            } finally { window.dismiss(); }
        }
    }

    @Test public void pausedSeekStaysPausedWithinAndAcrossChunksUntilPlay() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            var ui = new NativeUi(controller.get(), false, "en");
            ArrayDeque<Runnable> worker = new ArrayDeque<>();
            List<Long> downloads = new ArrayList<>();
            NativeMeetingWindow window = new NativeMeetingWindow(ui, scope, NativeMeetingCapture.get(controller.get()), "Project",
                    this::login, worker::add, (title, failed) -> fail("Unexpected capture start"), id -> {}, "meeting-1",
                    (auth, project) -> new NativeMeetingApi() {
                        @Override public void close() {}
                        @Override public void verify() {}
                        @Override public JSONObject request(String id, String action, JSONObject body) throws Exception {
                            return new JSONObject().put("status", "complete").put("duration_ms", 6_000)
                                    .put("chunks", new JSONArray()
                                            .put(new JSONObject().put("seq", 1).put("offset_ms", 0).put("duration_ms", 3_000))
                                            .put(new JSONObject().put("seq", 2).put("offset_ms", 3_000).put("duration_ms", 3_000)))
                                    .put("segments", new JSONArray().put(segment(1_000, "First chunk"))
                                            .put(segment(4_000, "Second chunk")));
                        }
                        @Override public void audio(String id, long seq, File path) throws Exception {
                            downloads.add(seq);
                            Files.write(path.toPath(), NativeMeetingSpool.wav(new short[48_000], 48_000));
                        }
                    });
            ShadowMediaPlayer.setMediaInfoProvider(source -> new ShadowMediaPlayer.MediaInfo(3_000, 100));
            window.show();
            try {
                drain(worker);
                View root = window.getWindow().getDecorView();
                find(root, text(ui.t("meetings.play"))).performClick();
                drain(worker);
                idle(150);
                find(root, text(ui.t("meetings.pausePlayback"))).performClick();
                var player = (MediaPlayer) ReflectionHelpers.getField(window, "player");
                var seek = (SeekBar) find(root, view -> view instanceof SeekBar);
                seek.performAccessibilityAction(android.view.accessibility.AccessibilityNodeInfo.ACTION_SCROLL_FORWARD, null);
                idle(300);
                assertFalse(player.isPlaying());
                assertTrue(player.getCurrentPosition() > 0);
                assertEquals(List.of(1L), downloads);

                find(root, text("00:04")).performClick();
                assertNotNull(find(root, text(ui.t("meetings.play"))));
                assertEquals(4_000, seek.getProgress());
                drain(worker);
                idle(300);
                player = ReflectionHelpers.getField(window, "player");
                assertFalse(player.isPlaying());
                assertEquals(1_000, player.getCurrentPosition());
                assertEquals(4_000, seek.getProgress());
                find(root, text(ui.t("meetings.play"))).performClick();
                assertTrue(player.isPlaying());
                assertEquals(List.of(1L, 2L), downloads);

                click(root, "00:01");
                drain(worker); idle(300);
                player = ReflectionHelpers.getField(window, "player");
                assertTrue(player.isPlaying());
                assertEquals(List.of(1L, 2L, 1L), downloads);
            } finally {
                window.dismiss();
                ShadowMediaPlayer.resetStaticState();
            }
        }
    }

    @Test public void playbackSkipsOnlyAudioEndpointGoneAndKeepsTheWarningVisible() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            var worker = new ArrayDeque<Runnable>();
            var api = new PlaybackApi();
            var window = playbackWindow(controller.get(), worker, api);
            View root = window.getWindow().getDecorView();
            String warning = "Part of the recording is missing or damaged and cannot be played.";
            ShadowMediaPlayer.setMediaInfoProvider(source -> new ShadowMediaPlayer.MediaInfo(3_000, 100));
            try {
                drain(worker);
                for (int status : new int[]{404, 401, 403, 503, -1}) {
                    api.firstStatus = status;
                    api.downloads.clear();
                    click(root, "Play recording");
                    drain(worker);
                    assertEquals(List.of(1L), api.downloads);
                    assertNotNull(find(root, text("Could not play this audio.")));
                    assertNull(find(root, view -> view.getVisibility() == View.VISIBLE && text(warning).test(view)));
                }
                api.profileStatus = 410;
                api.downloads.clear();
                click(root, "Play recording");
                drain(worker);
                assertTrue(api.downloads.isEmpty());
                assertNotNull(find(root, text("Could not play this audio.")));
                assertNull(find(root, view -> view.getVisibility() == View.VISIBLE && text(warning).test(view)));
                api.profileStatus = 0;

                api.firstStatus = 410;
                click(root, "Play recording");
                drain(worker); idle(150);
                assertEquals(List.of(1L, 2L, 3L), api.downloads);
                assertEquals(9_000, ((SeekBar) find(root, view -> view instanceof SeekBar)).getProgress());
                assertNotNull(find(root, view -> view.getVisibility() == View.VISIBLE && text(warning).test(view)));
                assertNull(find(root, text("Could not play this audio.")));
                assertTrue(ReflectionHelpers.<MediaPlayer>getField(window, "player").isPlaying());
            } finally {
                window.dismiss();
                ShadowMediaPlayer.resetStaticState();
            }
        }
    }

    @Test public void pendingGoneRespectsPauseAndCannotOverrideANewerSeek() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            var worker = new ArrayDeque<Runnable>();
            var api = new PlaybackApi();
            api.firstStatus = 410;
            var window = playbackWindow(controller.get(), worker, api);
            View root = window.getWindow().getDecorView();
            String warning = "Part of the recording is missing or damaged and cannot be played.";
            ShadowMediaPlayer.setMediaInfoProvider(source -> new ShadowMediaPlayer.MediaInfo(3_000, 100));
            try {
                drain(worker);
                click(root, "Play recording");
                click(root, "00:10");
                drain(worker); idle(150);
                assertEquals(List.of(1L, 3L), api.downloads);
                assertNull(find(root, view -> view.getVisibility() == View.VISIBLE && text(warning).test(view)));
                assertTrue(ReflectionHelpers.<MediaPlayer>getField(window, "player").isPlaying());

                click(root, "00:01");
                click(root, "Pause playback");
                drain(worker);
                assertEquals(List.of(1L, 3L, 1L), api.downloads);
                assertNotNull(find(root, text("Play recording")));
                assertNotNull(find(root, view -> view.getVisibility() == View.VISIBLE && text(warning).test(view)));
            } finally {
                window.dismiss();
                ShadowMediaPlayer.resetStaticState();
            }
        }
    }

    private NativeMeetingWindow playbackWindow(Activity activity, ArrayDeque<Runnable> worker, PlaybackApi api) {
        var window = new NativeMeetingWindow(new NativeUi(activity, false, "en"), scope, NativeMeetingCapture.get(activity),
                "Project", this::login, worker::add, (title, failed) -> fail("Unexpected capture start"), id -> {},
                "meeting-1", (auth, project) -> api);
        window.show();
        return window;
    }

    private static final class PlaybackApi implements NativeMeetingApi {
        final List<Long> downloads = new ArrayList<>();
        int firstStatus, profileStatus;
        @Override public void close() {}
        @Override public void verify() throws Exception {
            if (profileStatus != 0) throw new NativeMeetingNetwork.Failure(profileStatus, "Profile error");
        }
        @Override public JSONObject request(String id, String action, JSONObject body) throws Exception {
            return new JSONObject().put("status", "complete").put("duration_ms", 12_000)
                    .put("chunks", new JSONArray()
                            .put(new JSONObject().put("seq", 1).put("offset_ms", 0).put("duration_ms", 3_000))
                            .put(new JSONObject().put("seq", 2).put("offset_ms", 2_999).put("duration_ms", 3_000))
                            .put(new JSONObject().put("seq", 3).put("offset_ms", 9_000).put("duration_ms", 3_000)))
                    .put("segments", new JSONArray().put(segment(1_000, "First chunk"))
                            .put(segment(10_000, "Third chunk")));
        }
        @Override public void audio(String id, long seq, File path) throws Exception {
            downloads.add(seq);
            if (seq == 1 && firstStatus == -1) throw new IOException("Offline");
            int status = seq == 1 ? firstStatus : seq == 2 ? 410 : 0;
            if (status != 0) throw new NativeMeetingNetwork.Failure(status, "Download error");
            Files.write(path.toPath(), NativeMeetingSpool.wav(new short[48_000], 48_000));
        }
    }

    private NativeMeetingNetwork.Login login() {
        return new NativeMeetingNetwork.Login(scope.server(), scope.origin(), scope.account(), null, "token", "en");
    }
    private static void idle(long millis) {
        Shadows.shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(millis));
    }
    private static void drain(ArrayDeque<Runnable> worker) {
        while (!worker.isEmpty()) { worker.remove().run(); idle(0); }
    }

    @Test public void notesDenialRevokesCachedNotesAndAnOpenDraft() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            var api = new ReviewApi();
            NativeMeetingWindow window = window(controller.get(), api);
            try {
                View root = window.getWindow().getDecorView();
                click(root, "Notes"); idle(0);
                assertNotNull(find(root, text("Private notes")));
                View staleLink = find(root, text("Open notes chat"));
                assertNotNull(staleLink);
                click(root, "Suggested tasks"); idle(0);
                click(root, "Review Kanban draft");
                AlertDialog draft = ShadowAlertDialog.getLatestAlertDialog();
                api.reviewStatus = 403;
                idle(4_001);
                assertFalse(draft.isShowing());
                assertNotNull(find(root, text("Notes access denied")));
                assertNull(find(root, text("Check the release")));
                assertNull(find(root, text("Review Kanban draft")));
                assertNull(find(root, text("Open notes chat")));
                staleLink.performClick();
                assertTrue(window.isShowing());
                assertEquals(0, api.posts);

                api.reviewStatus = 0;
                click(root, "Notes"); idle(0);
                assertNotNull(find(root, text("Private notes")));
                api.reviewStatus = 404;
                idle(4_001);
                assertNull(find(root, text("Private notes")));
                assertNull(find(root, text("Open notes chat")));
                api.detailChat = "";
                idle(4_001);
                assertNull(find(root, text("Private notes")));
                assertNull(find(root, text("Open notes chat")));
            } finally { window.dismiss(); }
        }
    }

    @Test public void savingOneSuggestionIsSingleFlightAndScopedToItsNotes() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            var api = new ReviewApi(); api.twoSuggestions = true;
            NativeMeetingWindow window = window(controller.get(), api);
            try {
                View root = window.getWindow().getDecorView();
                click(root, "Suggested tasks"); idle(0);
                click(root, "Review Kanban draft");
                View save = ShadowAlertDialog.getLatestAlertDialog().getButton(AlertDialog.BUTTON_POSITIVE);
                save.performClick(); save.performClick(); idle(0);
                assertEquals(1, api.posts);
                assertNotNull(find(root, text("Saved")));
                assertNotNull(find(root, text("Review Kanban draft")));
                idle(4_001);
                assertNotNull(find(root, text("Saved")));
                api.detailChat = "notes-2";
                idle(4_001);
                assertNull(find(root, text("Saved")));
                click(root, "Review Kanban draft");
                ShadowAlertDialog.getLatestAlertDialog().getButton(AlertDialog.BUTTON_POSITIVE).performClick(); idle(0);
                assertEquals(2, api.posts);
            } finally { window.dismiss(); }
            NativeMeetingWindow reopened = window(controller.get(), api);
            try {
                View root = reopened.getWindow().getDecorView();
                click(root, "Suggested tasks"); idle(0);
                assertNotNull(find(root, text("Saved")));
                assertNotNull(find(root, text("Review Kanban draft")));
                assertEquals(2, api.posts);
            } finally { reopened.dismiss(); }
        }
    }

    @Test public void paginatedDetailPublishesHeadThenRetriesOnlyTheFailedStream() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            var api = new ReviewApi(); api.paginated = api.failPage = true;
            NativeMeetingWindow window = window(controller.get(), api);
            try {
                View root = window.getWindow().getDecorView();
                assertNotNull(find(root, text("A transcript")));
                assertNull(find(root, text("A later segment")));
                assertNotNull(find(root, view -> view instanceof SeekBar));
                api.pageTitle = "Fresh metadata despite the failure";
                idle(4_001);
                assertNotNull(find(root, text(api.pageTitle)));
                assertNotNull(find(root, text("A transcript")));
                assertEquals(9_000, ((SeekBar) find(root, view -> view instanceof SeekBar)).getMax());
                api.failPage = false;
                idle(4_001);
                assertNotNull(find(root, text("A later segment")));
                assertNull(find(root, text("Far segment 50")));
                click(root, "Next page");
                assertNotNull(find(root, text("Far segment 50")));
                assertNull(find(root, text("A transcript")));
                click(root, "Previous page");
                idle(4_001);
                assertNotNull(find(root, text("Edited old segment")));
                assertEquals(List.of("chunks:1", "segments:1000.2000.segment-1000", "metadata:2", "segments:1000.2000.segment-1000",
                        "metadata:3", "segments:1000.2000.segment-1000", "delta:3:61"), api.pages);
            } finally { window.dismiss(); }
        }
    }

    private NativeMeetingWindow window(Activity activity, ReviewApi api) {
        var auth = new NativeMeetingNetwork.Login(scope.server(), scope.origin(), scope.account(), null, "csrf", "en");
        NativeUi ui = new NativeUi(activity, false, "en");
        NativeMeetingWindow window = new NativeMeetingWindow(ui, scope, NativeMeetingCapture.get(activity), "Project", () -> auth, Runnable::run,
                (title, failed) -> fail("Unexpected capture start"), id -> fail("Unexpected chat navigation"), "meeting-1", (login, scope) -> api.open());
        window.show(); idle(0);
        return window;
    }

    private static final class ReviewApi {
        String detailChat = "notes-1", pageTitle = "A transcript";
        int reviewStatus, posts;
        boolean twoSuggestions, paginated, failPage;
        final java.util.Set<String> savedChats = new java.util.HashSet<>();
        final List<String> pages = new ArrayList<>();

        NativeMeetingApi open() {
            return new NativeMeetingApi() {
                @Override public void close() {}
                @Override public void verify() {}
                @Override public JSONObject request(String id, String action, JSONObject body) throws Exception {
                    return ReviewApi.this.request(id, action, body);
                }
            };
        }

        JSONObject request(String id, String action, JSONObject body) throws Exception {
            assertEquals("meeting-1", id);
            if (action.equals("read")) {
                JSONObject detail = new JSONObject().put("id", id).put("title", paginated ? pageTitle : "Review").put("status", "complete");
                if (!detailChat.isEmpty()) detail.put("notes_chat_id", detailChat);
                if (!paginated) return detail.put("segments", new JSONArray().put(segment(1000, pageTitle)));
                if (body != null && body.optBoolean("metadata")) {
                    long since = body.getLong("chunk_since");
                    assertFalse(body.has("segment_since"));
                    pages.add("metadata:" + since);
                    return detail.put("chunk_revision", 3).put("segment_revision", 61)
                            .put("chunks", since == 2 ? new JSONArray().put(chunk(3, 6000)) : new JSONArray());
                }
                if (body != null) {
                    pages.add("delta:" + body.getLong("chunk_since") + ":" + body.getLong("segment_since"));
                    return detail.put("chunk_revision", 3).put("segment_revision", 62)
                            .put("segments", new JSONArray().put(segment(1000, "Edited old segment")));
                }
                return detail.put("chunk_revision", 2).put("segment_revision", 61)
                        .put("chunks", new JSONArray().put(chunk(1, 0))).put("next_chunk_seq", 1)
                        .put("segments", new JSONArray().put(segment(1000, "A transcript")))
                        .put("next_segment_cursor", "1000.2000.segment-1000");
            }
            if (action.equals("review")) {
                if (reviewStatus != 0) throw new NativeMeetingNetwork.Failure(reviewStatus, "Notes access denied");
                JSONArray suggestions = new JSONArray().put(new JSONObject().put("title", "Check the release"));
                if (twoSuggestions) suggestions.put("Review the release notes");
                return new JSONObject().put("notes_chat_id", detailChat).put("status", "completed").put("notes", "Private notes")
                        .put("can_edit", true).put("task_suggestions", suggestions)
                        .put("saved_drafts", savedChats.contains(detailChat) ? new JSONObject().put("0", "draft-1") : new JSONObject());
            }
            if (action.equals("draft")) {
                posts++;
                assertEquals(detailChat, body.getString("notes_chat_id"));
                assertEquals(0, body.getInt("suggestion_index"));
                assertEquals("Check the release", body.getString("title"));
                savedChats.add(detailChat);
                return new JSONObject().put("id", "draft-1");
            }
            pages.add(action + ":" + body.getString("after"));
            return switch (action) {
                case "chunks" -> new JSONObject().put("chunks", new JSONArray().put(chunk(2, 3000)));
                case "segments" -> {
                    if (failPage) throw new java.io.IOException("Page failed");
                    JSONArray tail = new JSONArray().put(segment(4000, "A later segment"));
                    for (int i = 2; i <= 60; i++) tail.put(segment(4_000 + i, "Far segment " + i));
                    yield new JSONObject().put("segments", tail);
                }
                default -> throw new AssertionError("Unexpected request: " + action);
            };
        }
    }

    private static JSONObject segment(int start, String text) throws Exception {
        return new JSONObject().put("id", "segment-" + start).put("start_ms", start).put("end_ms", start + 1000).put("text", text);
    }
    private static JSONObject chunk(int seq, int start) throws Exception {
        return new JSONObject().put("seq", seq).put("offset_ms", start).put("duration_ms", 3000);
    }

    private static void click(View root, String label) {
        View button = find(root, text(label));
        assertNotNull(label, button);
        assertTrue(label, button.performClick());
    }

    private NativeMeetingWindow window(Activity activity, boolean manage) throws Exception {
        NativeUi ui = new NativeUi(activity, false, "en");
        NativeMeetingWindow window = new NativeMeetingWindow(ui, scope, NativeMeetingCapture.get(activity), "Project", this::login, Runnable::run,
                (title, failed) -> fail("Unexpected capture start"), id -> {}, "meeting-1", (auth, project) -> {
                    throw new java.io.IOException("No network in render-only test");
                });
        JSONObject detail = new JSONObject().put("id", "meeting-1").put("title", "Review").put("status", "complete")
                .put("duration_ms", 3000).put("can_manage", manage).put("speakers", new JSONObject())
                .put("segments", new JSONArray().put(new JSONObject().put("id", "segment-1").put("start_ms", 1000)
                        .put("end_ms", 2000).put("text", "A transcript")));
        ReflectionHelpers.setField(window, "detail", detail);
        window.show();
        return window;
    }

    private static Predicate<View> text(String label) {
        return view -> view instanceof TextView text && label.contentEquals(text.getText());
    }

    private static NativeDrawer findArchive(View root) {
        return (NativeDrawer) find(root, view -> view instanceof NativeDrawer);
    }

    private static Predicate<View> description(String label) {
        return view -> view.getContentDescription() != null && label.contentEquals(view.getContentDescription());
    }

    private static View find(View view, Predicate<View> predicate) {
        if (predicate.test(view)) return view;
        if (view instanceof ViewGroup group) for (int i = 0; i < group.getChildCount(); i++) {
            View match = find(group.getChildAt(i), predicate);
            if (match != null) return match;
        }
        return null;
    }
}
