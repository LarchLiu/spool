package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.os.Looper;
import android.text.Spannable;
import android.text.Spanned;
import android.view.View;
import android.view.ViewGroup;
import android.widget.TextView;
import java.time.Duration;
import java.util.List;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;
import org.robolectric.shadows.ShadowToast;
import org.robolectric.util.ReflectionHelpers;

/** Actual Activity timer/REST/SSE reconciliation; only the gomobile read boundary is replaced. */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivityRefreshTest {
    private final long startedAt = System.currentTimeMillis() - 5000;
    private String envelope(int status, JSONObject value) {
        return NativeChatState.put(NativeChatState.put(new JSONObject(), "status", status), "body", value.toString()).toString();
    }
    private JSONObject chat(String status, int timestamp) throws Exception {
        JSONArray parts = new JSONArray().put(new JSONObject().put("role", "user").put("kind", "text").put("text", "Hello"));
        if (!status.equals("running")) parts.put(new JSONObject().put("role", "assistant").put("kind", "text").put("text", "Finished reply"));
        JSONObject turn = new JSONObject().put("id", "server-turn").put("user_id", "alice").put("backend", "codex")
                .put("status", status).put("started_at", startedAt).put("finished_at", status.equals("running") ? 0 : startedAt + 5000)
                .put("part_start", 0).put("input_end", 1).put("part_end", parts.length());
        return new JSONObject().put("id", "chat-one").put("title", "Hello").put("project_id", "project-one").put("backend", "codex")
                .put("can_control", true).put("updated_at", timestamp).put("status", status)
                .put("turns", new JSONArray().put(turn)).put("transcript", new JSONObject().put("parts", parts));
    }
    private void start(MainActivityGoalTest.Harness h) throws Exception {
        JSONObject running = chat("running", 20);
        h.set("chat", running); h.set("chats", new JSONArray().put(NativeChatState.copy(running)).put(new JSONObject().put("id", "other-chat")));
        assertTrue(h.refreshIO.jobs.isEmpty());
        h.call("renderChat");
        assertEquals("Rendering a running chat must enqueue its first poll immediately", 1, h.refreshIO.jobs.size());
        Shadows.shadowOf(Looper.getMainLooper()).idle();
        // 原生首次布局可能推进 Robolectric 时钟，等布局完成再建立测试的轮询节奏。
        h.<NativeChatRefresh<JSONObject>>get("chatRefresh").stop();
        h.refreshIO.jobs.clear(); h.call("updateChatRefresh");
        assertEquals(1, h.refreshIO.jobs.size());
    }
    private String kind(MainActivityGoalTest.Harness h) { return ReflectionHelpers.getField(h.composer().send, "kind"); }
    private void tick() { Shadows.shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(1000)); }

    private void capture(MainActivityGoalTest.Harness h, String name) throws Exception {
        View root = h.get("root");
        root.measure(View.MeasureSpec.makeMeasureSpec(360, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
        root.layout(0, 0, 360, 800);
        android.graphics.Bitmap image = android.graphics.Bitmap.createBitmap(360, 800, android.graphics.Bitmap.Config.ARGB_8888);
        root.draw(new android.graphics.Canvas(image));
        try (java.io.FileOutputStream output = new java.io.FileOutputStream(new java.io.File(System.getProperty("spool.ui.artifacts"), name + ".png"))) {
            assertTrue(image.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, output));
        } finally { image.recycle(); }
    }

    @Test public void missedTerminalSseIsRecoveredByTheImmediateGetAndUpdatesTheSidebarWithoutReplacingTheEditor() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            start(h); h.call("openSidebar");
            assertEquals("stop", kind(h));
            NativeUi.Composer editor = h.composer(); editor.input.setText("Next draft"); assertTrue(editor.input.requestFocus());
            Spannable document = editor.input.getText(); Object composition = new Object();
            document.setSpan(composition, 0, 4, Spanned.SPAN_COMPOSING | Spanned.SPAN_EXCLUSIVE_EXCLUSIVE); editor.input.setSelection(4);
            assertEquals("send", kind(h)); // A writable running chat can queue a nonempty draft.
            MainActivityGoalTest.ShadowClient.response = envelope(200, chat("completed", 30)); h.refreshIO.run();
            assertEquals("completed", h.<JSONObject>get("chat").getString("status")); assertEquals("send", kind(h));
            assertEquals("completed", h.<JSONArray>get("chats").getJSONObject(0).getString("status"));
            assertEquals("other-chat", h.<JSONArray>get("chats").getJSONObject(1).getString("id"));
            NativeSidebar sidebar = h.get("sidebar");
            for (NativeChatLink row : sidebar.chatRows) if (row.open.getTag().toString().endsWith(":chat-one")) assertNull(row.spinner);
            assertSame(editor, h.composer()); assertSame(document, editor.input.getText());
            assertEquals("Next draft", editor.input.getText().toString()); assertEquals(4, editor.input.getSelectionStart());
            assertEquals(0, document.getSpanStart(composition)); assertEquals(4, document.getSpanEnd(composition)); assertTrue(editor.input.hasFocus());
            List<String> call = MainActivityGoalTest.ShadowClient.calls.get(0);
            assertEquals(List.of("GET", "/api/chats/chat-one", "", "test-csrf", "en"), call);
            tick(); tick(); assertTrue(h.refreshIO.jobs.isEmpty()); assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
        }
    }

    private void acceptNavigation(MainActivityGoalTest.Harness h, String id, String status, int revision) throws Exception {
        JSONObject summary = new JSONObject().put("id", id).put("project_id", "project-one").put("title", "Hello")
                .put("backend", "codex").put("can_control", true).put("status", status).put("updated_at", revision);
        JSONObject navigation = new JSONObject().put("projects", h.<JSONArray>get("projects")).put("chats", new JSONArray().put(summary));
        ReflectionHelpers.callInstanceMethod(h.activity, "acceptNavigation", ReflectionHelpers.ClassParameter.from(JSONObject.class, navigation));
    }

    @Test public void aNewerRunningNavigationSummaryRecoversAMissedStartForTheSelectedChat() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject idle = chat("completed", 20);
            h.set("chat", idle); h.call("renderChat"); h.call("startChat");
            NativeUi.Composer editor = h.composer(); editor.input.setText("Keep my draft");
            acceptNavigation(h, "other-chat", "running", 30);
            acceptNavigation(h, "chat-one", "running", 20);
            assertTrue("Other chats and equal revisions must not start fallback polling", h.refreshIO.jobs.isEmpty());

            acceptNavigation(h, "chat-one", "running", 30);
            assertEquals(1, h.refreshIO.jobs.size());
            assertSame("A summary is not a transcript snapshot", idle, h.get("chat"));
            assertEquals("completed", idle.getString("status"));
            JSONObject older = chat("completed", 19);
            older.put("turn", older.getJSONArray("turns").getJSONObject(0));
            MainActivityGoalTest.ShadowClient.chatListener.onEvent("turn", older.toString());
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals(30, h.<JSONArray>get("chats").getJSONObject(0).getLong("updated_at"));

            JSONObject running = chat("running", 30);
            running.getJSONArray("turns").getJSONObject(0).put("id", "new-remote-turn");
            MainActivityGoalTest.ShadowClient.response = envelope(200, running);
            runPendingPolls(h);
            assertEquals("new-remote-turn", NativeChatState.runningTurn(h.get("chat")).getString("id"));
            assertEquals(List.of("GET", "/api/chats/chat-one", "", "test-csrf", "en"), MainActivityGoalTest.ShadowClient.calls.get(0));
            assertSame(editor, h.composer()); assertEquals("Keep my draft", editor.input.getText().toString());
        }
    }

    @Test public void aRunningSummaryCanInitializeTheSelectedChatBeforeItsFirstSseSnapshot() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.set("chat", null); h.call("renderChat"); h.call("startChat");
            assertFalse(h.composer().input.isEnabled());
            assertTrue(h.refreshIO.jobs.isEmpty());
            acceptNavigation(h, "chat-one", "running", 30);
            assertEquals(1, h.refreshIO.jobs.size());
            JSONObject running = chat("running", 30).put("permission_mode", "ask");
            MainActivityGoalTest.ShadowClient.response = envelope(200, running);
            runPendingPolls(h);
            assertEquals("running", h.<JSONObject>get("chat").getString("status"));
            assertTrue(h.composer().input.isEnabled());
            assertEquals("ask", h.<String>get("permission"));

            MainActivityGoalTest.ShadowClient.chatListener.onEvent("snapshot", chat("completed", 20).toString());
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals(30, h.<JSONObject>get("chat").getLong("updated_at"));
            assertEquals("stop", kind(h));
        }
    }

    private void connectStream(MainActivityGoalTest.Harness h) throws Exception {
        h.call("startChat");
        MainActivityGoalTest.ShadowClient.chatListener.onEvent("snapshot", chat("running", 20).toString());
        Shadows.shadowOf(Looper.getMainLooper()).idle();
    }

    private TextView findText(View view, String text) {
        if (view instanceof TextView && text.contentEquals(((TextView) view).getText())) return (TextView) view;
        if (view instanceof ViewGroup group) for (int i = 0; i < group.getChildCount(); i++) {
            TextView match = findText(group.getChildAt(i), text);
            if (match != null) return match;
        }
        return null;
    }

    @Test public void silentSseDoesNotDelayApprovalAndProgressForTheSameRunningTurn() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            start(h); connectStream(h);
            MainActivityGoalTest.ShadowClient.response = envelope(200, chat("running", 20));
            runPendingPolls(h);

            View history = h.get("historyContent");
            String title = "Review the proposed change", progress = "The draft is ready for review";
            assertNull(findText(history, title));
            assertNull(findText(history, progress));
            String runningID = NativeChatState.runningTurn(h.get("chat")).getString("id");

            JSONObject next = chat("running", 25);
            JSONArray parts = next.getJSONObject("transcript").getJSONArray("parts");
            parts.put(new JSONObject().put("role", "assistant").put("kind", "text").put("phase", "commentary").put("text", progress));
            next.getJSONArray("turns").getJSONObject(0).put("part_end", parts.length())
                    .put("pending_approval", new JSONObject().put("id", "approval-one").put("title", title));
            MainActivityGoalTest.ShadowClient.response = envelope(200, next);

            int before = MainActivityGoalTest.ShadowClient.calls.size();
            tick(); runPendingPolls(h);
            assertEquals(List.of("GET", "/api/chats/chat-one", "", "test-csrf", "en"), MainActivityGoalTest.ShadowClient.calls.get(before));
            assertEquals(runningID, NativeChatState.runningTurn(h.get("chat")).getString("id"));
            assertNotNull(findText(history, title));
            assertNotNull(findText(history, progress));
        }
    }

    @Test public void unchangedAndOlderSnapshotsKeepTranscriptViewsScrollAndNativeSelection() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            start(h); android.widget.LinearLayout history = h.get("historyContent"); View row = history.getChildAt(0);
            assertEquals("stop", kind(h));
            JSONObject before = h.get("chat"); NativeUi.Composer editor = h.composer(); editor.input.setText("Next draft"); editor.input.setSelection(2);
            MainActivityGoalTest.ShadowClient.response = envelope(200, chat("running", 20)); h.refreshIO.run();
            assertSame(before, h.get("chat")); assertSame(row, history.getChildAt(0)); assertEquals(2, editor.input.getSelectionStart());
            tick(); assertEquals(1, h.refreshIO.jobs.size());
            MainActivityGoalTest.ShadowClient.response = envelope(200, chat("running", 10)); h.refreshIO.run();
            assertSame(before, h.get("chat")); assertSame(row, history.getChildAt(0)); assertEquals("send", kind(h));
            assertEquals(20, h.<JSONObject>get("chat").getLong("updated_at")); assertEquals("Next draft", editor.input.getText().toString());
            editor.input.setText(""); assertEquals("stop", kind(h));
            h.call("renderChat"); h.call("startChat"); assertTrue(h.refreshIO.jobs.isEmpty());
        }
    }

    @Test public void aTerminalSseRevokesAnAlreadyReadPollResultBeforeItCanReviveTheTurn() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            start(h); h.call("startChat");
            MainActivityGoalTest.ShadowClient.response = envelope(200, chat("running", 20));
            MainActivityGoalTest.ShadowClient.chatListener.onEvent("snapshot", chat("stopped", 40).toString());
            h.refreshIO.jobs.remove(0).run(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals("stopped", h.<JSONObject>get("chat").getString("status"));
            assertEquals(40, h.<JSONObject>get("chat").getLong("updated_at")); assertEquals("send", kind(h));
            tick(); assertTrue(h.refreshIO.jobs.isEmpty());
        }
    }

    @Test public void navigationAndLogoutRevokeQueuedAndInFlightRefreshesBeforeTheyTouchAnotherChat() throws Exception {
        for (boolean alreadyRead : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            start(h); MainActivityGoalTest.ShadowClient.response = envelope(200, chat("completed", 30));
            Runnable request = h.refreshIO.jobs.remove(0); if (alreadyRead) request.run();
            ReflectionHelpers.callInstanceMethod(h.activity, "openChat", ReflectionHelpers.ClassParameter.from(String.class, "other-chat"));
            if (!alreadyRead) request.run(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals("other-chat", h.<String>get("chatID")); assertNull(h.get("chat")); assertFalse(h.composer().input.isEnabled());
            assertEquals(alreadyRead ? 1 : 0, MainActivityGoalTest.ShadowClient.calls.size());
            tick(); assertTrue(h.refreshIO.jobs.isEmpty());
        }
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            start(h); h.call("clearWorkspace"); h.refreshIO.run(); tick();
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty()); assertNull(h.get("user")); assertNull(h.get("chat"));
        }
    }

    @Test public void backgroundStopsRefreshAndForegroundRestartsImmediatelyForTheSameRunningChat() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            start(h); connectStream(h);
            spoolnet.EventListener previousStream = MainActivityGoalTest.ShadowClient.chatListener;
            h.controller.pause().stop(); runPendingPolls(h); tick(); tick();
            assertTrue(h.refreshIO.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            h.controller.start().resume(); assertFalse(h.refreshIO.jobs.isEmpty());
            previousStream.onEvent("snapshot", chat("completed", 99).toString());
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals("running", h.<JSONObject>get("chat").getString("status"));
            MainActivityGoalTest.ShadowClient.response = envelope(200, chat("completed", 30)); runPendingPolls(h);
            assertEquals("completed", h.<JSONObject>get("chat").getString("status")); assertEquals("send", kind(h));
        }
    }

    @Test public void offlineAndMalformedResponsesStaySilentButAuthExpiryRevokesTheSession() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            start(h); h.set("goalError", "Existing inline error"); int toasts = ShadowToast.shownToastCount();
            for (String response : new String[] {envelope(503, new JSONObject().put("error", "Offline")), "malformed",
                    envelope(200, chat("completed", 30).put("id", "wrong-chat"))}) {
                MainActivityGoalTest.ShadowClient.response = response; h.refreshIO.run();
                assertEquals("Existing inline error", h.<String>get("goalError")); assertEquals(toasts, ShadowToast.shownToastCount());
                assertEquals("running", h.<JSONObject>get("chat").getString("status")); tick();
            }
            MainActivityGoalTest.ShadowClient.response = envelope(401, new JSONObject().put("error", "Expired")); h.refreshIO.run();
            assertNull(h.get("user")); assertNull(h.get("chat")); assertNull(h.get("composerView"));
            tick(); assertTrue(h.refreshIO.jobs.isEmpty()); assertEquals(toasts, ShadowToast.shownToastCount());
        }
    }

    @Test public void truncatedSuccessfulResponsesRetainChatAndDraftUntilTheNextValidPoll() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject running = chat("running", 20);
            h.set("chat", running); h.set("chats", new JSONArray().put(NativeChatState.copy(running)));
            h.call("renderChat"); Shadows.shadowOf(Looper.getMainLooper()).idle();
            JSONObject previous = h.get("chat"); View root = h.get("root");
            NativeUi.Composer editor = h.composer(); editor.input.setText("Keep my unsent draft");
            for (String body : new String[] {"{\"id\":\"chat-one\",\"turns\":[", "", "{\"transcript\":{"}) {
                MainActivityGoalTest.ShadowClient.response = new JSONObject().put("status", 200).put("body", body).toString();
                runPendingPolls(h);
                assertSame(previous, h.get("chat")); assertSame(root, h.get("root"));
                assertSame(editor, h.composer()); assertEquals("Keep my unsent draft", editor.input.getText().toString());
                assertNotNull(h.get("user")); tick();
            }
            MainActivityGoalTest.ShadowClient.response = envelope(200, chat("completed", 30)); runPendingPolls(h);
            assertEquals("completed", h.<JSONObject>get("chat").getString("status"));
            assertSame(editor, h.composer()); assertEquals("Keep my unsent draft", editor.input.getText().toString());
        }
    }

    private void runPendingPolls(MainActivityGoalTest.Harness h) {
        assertFalse("A running chat must keep polling after a failed response", h.refreshIO.jobs.isEmpty());
        List<Runnable> pending = new java.util.ArrayList<>(h.refreshIO.jobs); h.refreshIO.jobs.clear();
        for (Runnable request : pending) request.run();
        Shadows.shadowOf(Looper.getMainLooper()).idle();
    }

    @Test public void sessionRebindingSkipsQueuedOldReadsAndAnyRunningTurnEnablesRefresh() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            start(h); h.set("authEpoch", h.<Integer>get("authEpoch") + 1); h.set("csrf", "new-csrf"); h.call("render");
            assertEquals(2, h.refreshIO.jobs.size()); h.refreshIO.jobs.remove(0).run();
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            MainActivityGoalTest.ShadowClient.response = envelope(200, chat("completed", 30)); h.refreshIO.run();
            assertEquals("new-csrf", MainActivityGoalTest.ShadowClient.calls.get(0).get(3));
            JSONObject earlier = chat("completed", 40); earlier.getJSONArray("turns").put(0,
                    chat("running", 20).getJSONArray("turns").getJSONObject(0));
            earlier.getJSONArray("turns").put(new JSONObject().put("id", "last-completed").put("status", "completed").put("part_start", 2).put("input_end", 2).put("part_end", 2));
            h.set("chat", earlier); h.call("renderChat"); assertEquals(1, h.refreshIO.jobs.size());
            assertNull(NativeChatState.runningTurn(earlier)); assertTrue(NativeChatState.hasRunningTurn(earlier));
        }
    }

    @Test public void aStopAcknowledgedAfterNavigationUpdatesOnlyItsOwnSidebarConversation() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            start(h);
            int queued = h.io.jobs.size();
            h.call("sendOrStop");
            assertEquals(queued + 1, h.io.jobs.size());
            Runnable stopRequest = h.io.jobs.remove(queued);
            ReflectionHelpers.callInstanceMethod(h.activity, "openChat", ReflectionHelpers.ClassParameter.from(String.class, "other-chat"));
            MainActivityGoalTest.ShadowClient.response = envelope(200, chat("stopped", 30));
            stopRequest.run(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().anyMatch(call -> call.get(1).equals("/api/chats/chat-one/stop")));
            assertEquals("other-chat", h.<String>get("chatID")); assertNull(h.get("chat"));
            assertEquals("stopped", h.<JSONArray>get("chats").getJSONObject(0).getString("status"));
            assertEquals("other-chat", h.<JSONArray>get("chats").getJSONObject(1).getString("id"));
            assertTrue(h.<java.util.Set<?>>get("stoppingTurns").isEmpty());
        }
    }

    @Test public void productionBeforeAndAfterTerminalRefreshFramesRemainInspectableInBothThemes() throws Exception {
        for (boolean dark : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.set("theme", dark ? "dark" : "light"); h.call("render"); start(h);
            h.composer().input.setText("Next draft"); String prefix = "native-refresh-" + (dark ? "dark" : "light");
            if (android.os.Build.VERSION.SDK_INT == 35) capture(h, prefix + "-running");
            MainActivityGoalTest.ShadowClient.response = envelope(200, chat("completed", 30)); h.refreshIO.run();
            if (android.os.Build.VERSION.SDK_INT == 35) capture(h, prefix + "-completed");
            assertEquals("Next draft", h.composer().input.getText().toString()); assertEquals("send", kind(h));
        }
    }
}
