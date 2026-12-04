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

    @Test public void ownerCanCreateTheFirstSpeaker() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeMeetingWindow window = window(controller.get(), true);
            try {
                View control = find(window.getWindow().getDecorView(), view -> {
                    CharSequence label = view.getContentDescription();
                    return label != null && label.toString().contains("00:01");
                });
                assertNotNull(control);
                assertTrue(control.performClick());
                AlertDialog chooser = ShadowAlertDialog.getLatestAlertDialog();
                assertEquals(2, chooser.getListView().getAdapter().getCount());
                assertEquals("New speaker…", chooser.getListView().getAdapter().getItem(1));
                chooser.getListView().performItemClick(null, 1, 1);
                AlertDialog editor = ShadowAlertDialog.getLatestAlertDialog();
                assertNotSame(chooser, editor);
                assertTrue(editor.isShowing());
                assertNotNull(editor.getButton(AlertDialog.BUTTON_POSITIVE));
            } finally {
                window.dismiss();
            }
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
                            assertEquals("", id);
                            assertEquals("draft", body.getString("status"));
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
        }
    }

    @Test public void paginatedDetailIsPublishedOnlyAfterEveryPageSucceeds() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            var api = new ReviewApi(); api.paginated = true;
            NativeMeetingWindow window = window(controller.get(), api);
            try {
                View root = window.getWindow().getDecorView();
                assertNotNull(find(root, text("A transcript")));
                assertNotNull(find(root, text("A later segment")));
                assertEquals(List.of("chunks:1", "segments:next.segment"), api.pages);
                int priorDuration = ((SeekBar) find(root, view -> view instanceof SeekBar)).getMax();
                api.pageTitle = "Partial transcript"; api.failPage = true;
                idle(4_001);
                assertNotNull(find(root, text("A transcript")));
                assertNull(find(root, text("Partial transcript")));
                assertEquals(priorDuration, ((SeekBar) find(root, view -> view instanceof SeekBar)).getMax());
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
            assertEquals(action.equals("draft") ? "" : "meeting-1", id);
            if (action.equals("read")) {
                JSONObject detail = new JSONObject().put("id", id).put("title", "Review").put("status", "complete")
                        .put("segments", new JSONArray().put(segment(1000, pageTitle)));
                if (!detailChat.isEmpty()) detail.put("notes_chat_id", detailChat);
                if (paginated) detail.put("chunks", new JSONArray().put(chunk(1, 0))).put("next_chunk_seq", 1)
                        .put("next_segment_cursor", "next.segment");
                return detail;
            }
            if (action.equals("review")) {
                if (reviewStatus != 0) throw new NativeMeetingNetwork.Failure(reviewStatus, "Notes access denied");
                JSONArray suggestions = new JSONArray().put(new JSONObject().put("title", "Check the release"));
                if (twoSuggestions) suggestions.put("Review the release notes");
                return new JSONObject().put("notes_chat_id", detailChat).put("status", "completed").put("notes", "Private notes")
                        .put("can_edit", true).put("task_suggestions", suggestions);
            }
            if (action.equals("draft")) {
                posts++;
                assertEquals("Check the release", body.getString("title"));
                return new JSONObject();
            }
            pages.add(action + ":" + body.getString("after"));
            return switch (action) {
                case "chunks" -> new JSONObject().put("chunks", new JSONArray().put(chunk(2, 3000)));
                case "segments" -> {
                    if (failPage) throw new java.io.IOException("Page failed");
                    yield new JSONObject().put("segments", new JSONArray().put(segment(4000, "A later segment")));
                }
                default -> throw new AssertionError("Unexpected request: " + action);
            };
        }
    }

    private static JSONObject segment(int start, String text) throws Exception {
        return new JSONObject().put("start_ms", start).put("end_ms", start + 1000).put("text", text);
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
        NativeMeetingWindow window = new NativeMeetingWindow(ui, scope, NativeMeetingCapture.get(activity), "Project", () -> null, Runnable::run,
                (title, failed) -> fail("Unexpected capture start"), id -> {}, "meeting-1");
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

    private static View find(View view, Predicate<View> predicate) {
        if (predicate.test(view)) return view;
        if (view instanceof ViewGroup group) for (int i = 0; i < group.getChildCount(); i++) {
            View match = find(group.getChildAt(i), predicate);
            if (match != null) return match;
        }
        return null;
    }
}
