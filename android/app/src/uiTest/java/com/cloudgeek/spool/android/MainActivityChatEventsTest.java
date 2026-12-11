package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.os.Looper;
import android.text.Spannable;
import android.text.Spanned;
import android.view.View;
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
import org.robolectric.util.ReflectionHelpers;

/** Real Activity navigation/render/lifecycle, replacing only the gomobile transport. */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivityChatEventsTest {
    private JSONObject chat(String id, int version) throws Exception {
        return new JSONObject().put("id", id).put("title", "Chat " + version).put("project_id", "project-one").put("backend", "codex")
                .put("model", "model-one").put("reasoning_effort", "medium").put("permission_mode", "ask").put("can_control", true)
                .put("status", "completed").put("updated_at", version)
                .put("turns", new JSONArray("[{id:'turn-one',status:'completed',backend:'codex',part_start:0,input_end:1,part_end:1}]"))
                .put("transcript", new JSONObject("{parts:[{role:'user',kind:'text',text:'Hello'}]}"));
    }
    private String envelope(int status, JSONObject data) {
        return NativeChatState.put(NativeChatState.put(new JSONObject(), "status", status), "body", data.toString()).toString();
    }
    private void open(MainActivityGoalTest.Harness h, String id) {
        ReflectionHelpers.callInstanceMethod(h.activity, "openChat", ReflectionHelpers.ClassParameter.from(String.class, id));
    }
    private void idle() { Shadows.shadowOf(Looper.getMainLooper()).idle(); }
    private void event(String kind, JSONObject value) { MainActivityGoalTest.ShadowClient.chatListener.onEvent(kind, value.toString()); idle(); }
    private void error(int status) throws Exception { event("transport_error", new JSONObject().put("status", status)); }
    private void retry() { Shadows.shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(3000)); }
    private void run(MainActivityGoalTest.Harness h, int index) { h.io.jobs.remove(index).run(); idle(); }
    private void permissions(MainActivityGoalTest.Harness h) throws Exception { permissions(h, "ask"); }
    private void permissions(MainActivityGoalTest.Harness h, String mode) throws Exception {
        MainActivityGoalTest.ShadowClient.response = envelope(200, new JSONObject().put("current", mode)
                .put("modes", new JSONArray().put(new JSONObject().put("id", mode).put("available", true))));
        while (!h.io.jobs.isEmpty()) run(h, 0);
    }
    private JSONObject emptyChat(String id, int version) throws Exception {
        return chat(id, version).put("turns", new JSONArray()).put("transcript", new JSONObject().put("parts", new JSONArray()));
    }
    private long reads(String path) { return MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).equals(path)).count(); }

    @Test public void healthyNavigationOpensSseImmediatelyAndItsFirstSnapshotInitializesTheActualUi() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            open(h, "chat-two");
            assertEquals(List.of(List.of("chat-two", "en")), MainActivityGoalTest.ShadowClient.chatSubscriptions);
            assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            assertNull(h.get("chat")); assertFalse(h.composer().input.isEnabled());
            event("snapshot", chat("chat-two", 20));
            assertEquals("chat-two", h.<JSONObject>get("chat").getString("id")); assertTrue(h.composer().input.isEnabled());
            assertEquals("model-one", h.<String>get("model")); assertEquals("medium", h.<String>get("effort")); assertEquals("ask", h.<String>get("permission"));
            assertEquals("Chat 20", h.<android.widget.TextView>get("heading").getText().toString());
            permissions(h); assertEquals(0, reads("/api/chats/chat-two"));
            h.call("startChat"); h.call("render"); assertEquals(1, MainActivityGoalTest.ShadowClient.chatSubscriptions.size());
        }
    }

    @Test public void failedInitializationMakesOneFallbackAndKeepsMissingOrForbiddenChatSelectedWithAnInlineError() throws Exception {
        for (int status : new int[] {403, 404, 503}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            open(h, "chat-two"); error(status); error(status);
            assertEquals(1, h.io.jobs.size());
            MainActivityGoalTest.ShadowClient.response = envelope(status, new JSONObject().put("error", "Cannot load selected chat")); run(h, 0);
            assertEquals("chat-two", h.<String>get("chatID")); assertNull(h.get("chat")); assertNotNull(h.get("user"));
            assertEquals("Cannot load selected chat", h.<String>get("goalError")); assertNotNull(h.composer().commands.error);
            assertEquals(1, reads("/api/chats/chat-two")); assertFalse(h.composer().input.isEnabled());
            View visibleError = h.composer().commands.error;
            retry(); error(0); run(h, 0);
            assertSame(visibleError, h.composer().commands.error);
            android.view.ViewGroup errorRow = (android.view.ViewGroup) h.composer().commands.error.getParent();
            View dismiss = errorRow.getChildAt(1);
            assertEquals("Dismiss", dismiss.getContentDescription()); assertTrue(dismiss.performClick());
            assertEquals("", h.<String>get("goalError")); assertNull(h.composer().commands.error);
            h.call("updateComposer"); h.call("render");
            assertNull(h.composer().commands.error);
            retry(); error(0); run(h, 0);
            assertEquals("Cannot load selected chat", h.<String>get("goalError")); assertNotNull(h.composer().commands.error);
            ((android.view.ViewGroup) h.composer().commands.error.getParent()).getChildAt(1).performClick();
            retry(); error(0);
            MainActivityGoalTest.ShadowClient.response = envelope(status, new JSONObject().put("error", "A different failure")); run(h, 0);
            assertEquals("A different failure", h.<String>get("goalError")); assertNotNull(h.composer().commands.error);
            ((android.view.ViewGroup) h.composer().commands.error.getParent()).getChildAt(1).performClick();
            retry(); error(0); MainActivityGoalTest.ShadowClient.response = envelope(200, chat("chat-two", 20)); run(h, 0);
            assertEquals("chat-two", h.<JSONObject>get("chat").getString("id")); assertTrue(h.composer().input.isEnabled());
            assertNull(h.composer().commands.error); assertEquals(5, reads("/api/chats/chat-two"));
        }
    }

    @Test public void aReconnectedSseSnapshotCancelsAQueuedFallbackBeforeItTouchesTransport() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            open(h, "chat-two"); error(0); retry();
            assertEquals(2, MainActivityGoalTest.ShadowClient.chatSubscriptions.size());
            event("snapshot", chat("chat-two", 30)); run(h, 0);
            assertEquals(0, reads("/api/chats/chat-two")); assertEquals(30, h.<JSONObject>get("chat").getInt("updated_at"));
            permissions(h); assertEquals(0, reads("/api/chats/chat-two"));
        }
    }

    @Test public void aNewSseSnapshotBeatsInFlightFallbackDataAndEvenALateAuthenticationFailure() throws Exception {
        for (int status : new int[] {200, 401, 404}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            open(h, "chat-two"); error(0); retry();
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try {
                    MainActivityGoalTest.ShadowClient.chatListener.onEvent("snapshot", chat("chat-two", 30).toString());
                    return envelope(status, status == 200 ? chat("chat-two", 10) : new JSONObject().put("error", "Stale error"));
                } catch (Exception failure) { throw new AssertionError(failure); }
            };
            run(h, 0);
            assertEquals("chat-two", h.<String>get("chatID")); assertNotNull(h.get("user"));
            assertEquals(30, h.<JSONObject>get("chat").getInt("updated_at")); assertEquals("", h.<String>get("goalError"));
            assertTrue(h.composer().input.isEnabled());
        }
    }

    @Test public void navigationRevokesOldCallbacksAndQueuedReadsEvenAfterReturningToTheSameChatId() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            open(h, "chat-two"); spoolnet.EventListener old = MainActivityGoalTest.ShadowClient.chatListener; error(0);
            open(h, "chat-three"); open(h, "chat-two");
            old.onEvent("snapshot", chat("chat-two", 50).toString()); old.onEvent("transport_error", "{status:401}");
            run(h, 0); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty()); assertNull(h.get("chat"));
            event("snapshot", chat("chat-two", 20)); assertEquals(20, h.<JSONObject>get("chat").getInt("updated_at"));
            assertEquals(3, MainActivityGoalTest.ShadowClient.chatSubscriptions.size());
        }
    }

    @Test public void initializedStreamFailureOnlyChecksAuthenticationAndDoesNotFetchHistoryAgain() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            // 联邦账号不轮询远程调用，让测试队列只包含聊天流认证探测。
            h.<JSONObject>get("user").put("source_server_id", "fixture-home");
            open(h, "chat-two"); event("snapshot", chat("chat-two", 20)); permissions(h);
            for (int status : new int[] {0, 403, 404}) {
                error(status); assertEquals(1, h.io.jobs.size());
                MainActivityGoalTest.ShadowClient.response = envelope(200, new JSONObject().put("id", "alice")); run(h, 0);
                assertEquals("chat-two", h.<String>get("chatID")); assertEquals(20, h.<JSONObject>get("chat").getInt("updated_at"));
                retry(); event("snapshot", chat("chat-two", 20));
            }
            assertEquals(3, reads("/api/me")); assertEquals(0, reads("/api/chats/chat-two"));
            error(401); MainActivityGoalTest.ShadowClient.response = envelope(401, new JSONObject().put("error", "Expired")); run(h, 0);
            assertNull(h.get("user")); assertNull(h.get("chat")); assertNull(h.get("composerView"));
        }
    }

    @Test public void initializationAuthenticationFailureExpiresButARevokedQueuedFailureCannot() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            open(h, "chat-two"); error(401);
            MainActivityGoalTest.ShadowClient.response = envelope(401, new JSONObject().put("error", "Expired")); run(h, 0);
            assertNull(h.get("user")); assertNull(h.get("chat"));
        }
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            open(h, "chat-two"); error(401); open(h, "chat-three");
            MainActivityGoalTest.ShadowClient.response = envelope(401, new JSONObject().put("error", "Expired")); run(h, 0);
            assertNotNull(h.get("user")); assertEquals("chat-three", h.<String>get("chatID")); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }

    @Test public void unchangedSnapshotsRetainTranscriptViewsAndTheNativeComposingEditor() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            h.call("startChat"); event("snapshot", chat("chat-one", 20));
            NativeUi.Composer editor = h.composer(); assertTrue(editor.input.requestFocus()); editor.input.setText("Next draft"); editor.input.setSelection(4);
            Spannable text = editor.input.getText(); Object composition = new Object(); text.setSpan(composition, 0, 4, Spanned.SPAN_COMPOSING | Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
            android.widget.LinearLayout history = h.get("historyContent"); View row = history.getChildAt(0);
            event("snapshot", chat("chat-one", 20)); event("snapshot", chat("chat-one", 10));
            assertSame(row, history.getChildAt(0)); assertSame(editor, h.composer()); assertSame(text, editor.input.getText());
            assertEquals(4, editor.input.getSelectionStart()); assertEquals(0, text.getSpanStart(composition)); assertEquals(4, text.getSpanEnd(composition));
            assertTrue(editor.input.hasFocus()); assertEquals("Next draft", editor.input.getText().toString()); assertEquals(20, h.<JSONObject>get("chat").getInt("updated_at"));
            assertEquals(0, reads("/api/chats/chat-one"));
        }
    }

    @Test public void sessionAndForegroundRebindingRejectOldFramesAndCancelTheirQueuedFallback() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            open(h, "chat-two"); spoolnet.EventListener old = MainActivityGoalTest.ShadowClient.chatListener; error(0);
            h.set("authEpoch", h.<Integer>get("authEpoch") + 1); h.call("render");
            assertEquals(List.of("chat-two", "en"), MainActivityGoalTest.ShadowClient.chatSubscriptions.get(1));
            old.onEvent("snapshot", chat("chat-two", 40).toString()); run(h, 0);
            assertNull(h.get("chat")); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            error(0); spoolnet.EventListener japanese = MainActivityGoalTest.ShadowClient.chatListener;
            h.controller.pause().stop(); run(h, 0); japanese.onEvent("snapshot", chat("chat-two", 30).toString()); idle();
            assertNull(h.get("chat")); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            h.controller.start().resume(); assertEquals(3, MainActivityGoalTest.ShadowClient.chatSubscriptions.size());
            event("snapshot", chat("chat-two", 20)); assertEquals(20, h.<JSONObject>get("chat").getInt("updated_at"));
        }
    }

    @Test public void liveMetadataUpdatesTheSidebarAndRevokesControlsWithoutErasingTranscriptOrTheDraft() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.set("chats", new JSONArray().put(chat("chat-one", 10)).put(chat("chat-two", 10)));
            h.call("startChat"); event("snapshot", chat("chat-one", 20)); h.call("openSidebar");
            h.composer().input.setText("Preserved draft"); Object document = h.composer().input.getText();
            event("metadata", new JSONObject().put("id", "chat-one").put("updated_at", 30).put("title", "Renamed live")
                    .put("can_control", false).put("participants", new JSONArray("[{id:'alice'}]")));
            JSONObject current = h.get("chat");
            assertEquals("Renamed live", h.<android.widget.TextView>get("heading").getText().toString());
            assertEquals("Hello", current.getJSONObject("transcript").getJSONArray("parts").getJSONObject(0).getString("text"));
            assertFalse(current.getBoolean("can_control")); assertFalse(h.composer().input.isEnabled()); assertFalse(h.composer().send.isEnabled());
            assertSame(document, h.composer().input.getText()); assertEquals("Preserved draft", h.composer().input.getText().toString());
            assertEquals("Renamed live", h.<JSONArray>get("chats").getJSONObject(0).getString("title"));
            assertEquals("Chat 10", h.<JSONArray>get("chats").getJSONObject(1).getString("title"));
            NativeSidebar sidebar = h.get("sidebar");
            assertTrue(sidebar.chatRows.stream().anyMatch(row -> row.open.getContentDescription().toString().contains("Renamed live")));
            assertEquals(0, reads("/api/chats/chat-one"));
        }
    }

    @Test public void emptyChatControlMetadataUpdatesActualComposerAndTheNextMessageRequest() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            open(h, "chat-two"); event("snapshot", emptyChat("chat-two", 20)); permissions(h);
            h.composer().input.setText("Preserved draft"); Object document = h.composer().input.getText();
            event("metadata", new JSONObject().put("id", "chat-two").put("updated_at", 21).put("backend", "codex")
                    .put("model", "new-model").put("reasoning_effort", "high").put("permission_mode", "plan"));
            assertEquals("new-model", h.<String>get("model")); assertEquals("high", h.<String>get("effort"));
            assertTrue(h.composer().model.getContentDescription().toString().contains("new-model"));
            assertSame(document, h.composer().input.getText()); assertEquals("Preserved draft", h.composer().input.getText().toString());
            assertEquals(0, h.<JSONObject>get("chat").getJSONArray("turns").length());
            assertEquals(0, h.<JSONObject>get("chat").getJSONObject("transcript").getJSONArray("parts").length());
            permissions(h, "plan"); assertEquals("plan", h.<String>get("permission"));
            event("metadata", new JSONObject().put("id", "chat-two").put("updated_at", 22).put("model", "").put("reasoning_effort", ""));
            assertEquals("", h.<String>get("model")); assertEquals("", h.<String>get("effort"));
            assertTrue(h.composer().model.getContentDescription().toString().contains("CLI default"));
            h.send("Next task");
            MainActivityGoalTest.ShadowClient.response = envelope(200, emptyChat("chat-two", 23).put("model", "").put("reasoning_effort", "").put("permission_mode", "plan"));
            while (!h.io.jobs.isEmpty()) run(h, 0);
            List<String> sent = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).equals("/api/chats/chat-two/messages")).findFirst().orElseThrow();
            JSONObject payload = new JSONObject(sent.get(2));
            assertEquals("codex", payload.getString("backend")); assertEquals("", payload.getString("model"));
            assertEquals("", payload.getString("reasoning_effort")); assertEquals("plan", payload.getString("permission_mode"));
            assertEquals("Next task", payload.getString("message"));
        }
    }

    @Test public void unrelatedMetadataReconnectAndCatalogRefreshDoNotOverwriteAnUnsentSelection() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            open(h, "chat-two"); JSONObject snapshot = emptyChat("chat-two", 20);
            event("snapshot", snapshot); permissions(h);
            h.set("model", "unsent-model"); h.set("effort", "low"); h.call("updateComposer");
            event("metadata", new JSONObject().put("id", "chat-two").put("updated_at", 21).put("title", "Renamed")
                    .put("backend", "codex").put("model", "model-one").put("reasoning_effort", "medium").put("permission_mode", "ask"));
            assertEquals("unsent-model", h.<String>get("model")); assertEquals("low", h.<String>get("effort"));
            event("snapshot", emptyChat("chat-two", 21));
            assertEquals("unsent-model", h.<String>get("model")); assertEquals("low", h.<String>get("effort"));
            h.<JSONArray>get("agents").getJSONObject(0).getJSONObject("catalog").put("defaultModel", "refreshed-default").put("defaultEffort", "high");
            h.call("adoptModel"); assertEquals("unsent-model", h.<String>get("model")); assertEquals("low", h.<String>get("effort"));
            event("metadata", new JSONObject().put("id", "chat-two").put("updated_at", 22).put("model", "new-model"));
            assertEquals("new-model", h.<String>get("model")); assertEquals("low", h.<String>get("effort"));
            event("metadata", new JSONObject().put("id", "chat-two").put("updated_at", 21).put("model", "stale").put("reasoning_effort", ""));
            assertEquals("new-model", h.<String>get("model")); assertEquals("low", h.<String>get("effort"));
            h.set("backend", "claude"); h.set("model", "unsent-claude"); h.set("effort", "high");
            event("metadata", new JSONObject().put("id", "chat-two").put("updated_at", 23).put("model", "new-codex").put("reasoning_effort", ""));
            assertEquals("claude", h.<String>get("backend")); assertEquals("unsent-claude", h.<String>get("model")); assertEquals("high", h.<String>get("effort"));
        }
    }

    @Test public void remoteBackendSwitchFollowsThePreviousAgentButPreservesAnExplicitLocalAgentChoice() throws Exception {
        for (String kind : new String[] {"metadata", "snapshot"}) for (boolean localChoice : new boolean[] {false, true})
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                h.<JSONArray>get("agents").put(new JSONObject().put("backend", "claude").put("enabled", true).put("installed", true)
                        .put("catalog", new JSONObject().put("defaultModel", "catalog-claude").put("defaultEffort", "high")));
                open(h, "chat-two"); event("snapshot", emptyChat("chat-two", 20).put("status", "ready")); permissions(h);
                h.set("model", "unsent-model"); h.set("effort", "low");
                if (localChoice) { h.set("backend", "claude"); h.set("model", "local-claude"); h.set("effort", "high"); }
                h.call("updateComposer"); h.composer().input.setText("Preserved draft"); Object document = h.composer().input.getText();
                JSONObject changed = kind.equals("snapshot") ? emptyChat("chat-two", 21) : new JSONObject().put("id", "chat-two").put("updated_at", 21);
                changed.put("backend", "claude").put("model", "remote-claude").put("reasoning_effort", "").put("permission_mode", "acceptEdits");
                event(kind, changed);
                String expectedModel = localChoice ? "local-claude" : "remote-claude", expectedEffort = localChoice ? "high" : "";
                assertEquals("claude", h.<String>get("backend")); assertEquals(expectedModel, h.<String>get("model"));
                assertEquals(expectedEffort, h.<String>get("effort")); assertSame(document, h.composer().input.getText());
                assertTrue(h.composer().model.getContentDescription().toString().contains(expectedModel));
                permissions(h, "acceptEdits");
                assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().anyMatch(call -> call.get(1).startsWith("/api/permissions?") && call.get(1).contains("backend=claude")));
                h.send("Next task");
                MainActivityGoalTest.ShadowClient.response = envelope(200, emptyChat("chat-two", 22).put("backend", "claude")
                        .put("model", expectedModel).put("reasoning_effort", expectedEffort).put("permission_mode", "acceptEdits"));
                while (!h.io.jobs.isEmpty()) run(h, 0);
                List<String> sent = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).equals("/api/chats/chat-two/messages")).findFirst().orElseThrow();
                JSONObject payload = new JSONObject(sent.get(2));
                assertEquals("claude", payload.getString("backend")); assertEquals(expectedModel, payload.getString("model"));
                assertEquals(expectedEffort, payload.getString("reasoning_effort")); assertEquals("acceptEdits", payload.getString("permission_mode"));
            }
    }

    @Test public void initialExplicitDefaultsAndPermissionDiscoveryRemainAuthoritative() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.<JSONArray>get("agents").getJSONObject(0).getJSONObject("catalog").put("defaultModel", "catalog-default").put("defaultEffort", "high");
            open(h, "chat-two"); event("snapshot", emptyChat("chat-two", 20).put("model", "").put("reasoning_effort", ""));
            assertEquals("", h.<String>get("model")); assertEquals("", h.<String>get("effort"));
            permissions(h);
            event("metadata", new JSONObject().put("id", "chat-two").put("updated_at", 21).put("permission_mode", "plan"));
            permissions(h, "ask"); assertEquals("plan", h.<JSONObject>get("chat").getString("permission_mode"));
            assertEquals("ask", h.<String>get("permission"));
            event("metadata", new JSONObject().put("id", "chat-two").put("updated_at", 22).put("permission_mode", ""));
            permissions(h, "ask"); assertEquals("", h.<JSONObject>get("chat").getString("permission_mode"));
            assertEquals("ask", h.<String>get("permission"));
        }
    }

    @Test public void meetingNotesStayReadOnlyWhileSseIndependentlyGrantsAndRevokesStop() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.call("startChat");
            JSONObject notes = chat("chat-one", 20).put("project_plugin", "meetings").put("status", "running");
            notes.getJSONArray("turns").getJSONObject(0).put("status", "running");
            event("snapshot", notes); // Legacy servers claimed can_control=true for notes.
            assertFalse(h.composer().input.isEnabled());
            assertFalse(h.composer().send.isEnabled());

            JSONObject capability = new JSONObject().put("id", "chat-one").put("updated_at", 20)
                    .put("can_control", false).put("can_edit", false).put("can_stop", true);
            h.composer().input.setText("This draft must not mask Stop");
            event("metadata", capability);
            assertFalse(h.composer().input.isEnabled());
            assertFalse(h.composer().add.isEnabled());
            assertEquals("Stop response", h.composer().send.getContentDescription());
            assertTrue(h.composer().send.isEnabled());

            event("metadata", capability.put("can_stop", false));
            assertFalse(h.composer().send.isEnabled());
            assertEquals(0, reads("/api/chats/chat-one/stop"));

            event("metadata", capability.put("can_stop", true));
            h.composer().send.performClick();
            JSONObject stopped = new JSONObject(notes.toString()).put("status", "stopped").put("updated_at", 21)
                    .put("can_control", false).put("can_edit", false).put("can_stop", true);
            stopped.getJSONArray("turns").getJSONObject(0).put("status", "stopped");
            MainActivityGoalTest.ShadowClient.response = envelope(200, stopped);
            while (!h.io.jobs.isEmpty()) run(h, 0);
            assertEquals(1, reads("/api/chats/chat-one/stop"));
            assertEquals(0, reads("/api/chats/chat-one/messages"));
            assertEquals("stopped", h.<JSONObject>get("chat").getString("status"));
            assertFalse(h.composer().input.isEnabled());
            assertFalse(h.composer().send.isEnabled());
        }
    }

    @Test public void recordingNotificationWaitsForAuthenticatedProjectNavigation() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.set("serverProfiles", new ServerProfiles(new ConnectionPlan("https://fixture.example.com", "", ConnectionMode.DIRECT)));
            h.set("workspaceCached", false); h.set("workspaceUserID", ""); h.set("projects", new JSONArray());
            NativeMeetingCapture capture = h.get("meetingCapture");
            var scope = new NativeMeetingSpool.Scope("legacy", "https://fixture.example.com", "alice", "project-one");
            MainActivityGoalTest.ShadowClient shadow = org.robolectric.shadow.api.Shadow.extract(h.<spoolnet.Client>get("client"));
            shadow.meetingOrigin = scope.origin();
            var take = new NativeMeetingCapture.Take(scope, "Review", "Project", "en");
            ReflectionHelpers.setField(capture, "active", take);
            try {
                h.set("meetingReturnToken", take.token);
                h.call("openNotificationMeeting");
                assertEquals(take.token, h.<String>get("meetingReturnToken"));
                assertNull(h.get("projectPluginWindow"));
                var snapshot = new JSONObject().put("projects", new JSONArray().put(new JSONObject()
                        .put("id", scope.project()).put("name", "Project").put("can_create", true)))
                        .put("chats", new JSONArray());
                ReflectionHelpers.callInstanceMethod(h.activity, "acceptNavigation", ReflectionHelpers.ClassParameter.from(JSONObject.class, snapshot));
                idle();
                assertEquals("", h.<String>get("meetingReturnToken"));
                assertEquals(scope, h.<NativeMeetingWindow>get("projectPluginWindow").scope());
            } finally { ReflectionHelpers.setField(capture, "active", null); }
        }
    }

    @Test public void malformedAndForeignSnapshotsCannotInitializeOrUnlockTheSelectedChat() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            open(h, "chat-two");
            MainActivityGoalTest.ShadowClient.chatListener.onEvent("snapshot", "not-json");
            event("snapshot", chat("chat-three", 30));
            assertNull(h.get("chat")); assertFalse(h.composer().input.isEnabled()); assertTrue(h.io.jobs.isEmpty());
            error(0); MainActivityGoalTest.ShadowClient.response = envelope(200, chat("chat-three", 30)); run(h, 0);
            assertNull(h.get("chat")); assertEquals("chat-two", h.<String>get("chatID")); assertNotNull(h.get("user"));
            assertEquals("Unexpected chat in initialization response", h.<String>get("goalError"));
            retry(); event("snapshot", chat("chat-two", 20));
            assertEquals("chat-two", h.<JSONObject>get("chat").getString("id")); assertTrue(h.composer().input.isEnabled());
        }
    }
}
