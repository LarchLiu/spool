package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.os.Looper;
import android.view.View;
import java.util.List;
import java.util.Set;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;
import org.robolectric.util.ReflectionHelpers;

/** Real ACP management menu/dialog flows with only the gomobile transport replaced. */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivityACPChatOperationsTest {
    private JSONObject seed(MainActivityGoalTest.Harness h) throws Exception {
        JSONObject chat = h.get("chat");
        chat.put("project_id", "project-one").put("title", "Original ACP title").put("backend", "acp:antigravity")
                .put("can_edit", true).put("updated_at", 100)
                .put("agent_state", new JSONObject().put("capabilities", new JSONObject().put("fork", true).put("rename", true)));
        h.set("backend", "acp:antigravity"); h.set("chats", new JSONArray().put(NativeChatState.copy(chat)));
        h.call("render"); return chat;
    }
    private NativeChatMenu menu(MainActivityGoalTest.Harness h) {
        Shadows.shadowOf(Looper.getMainLooper()).idle();
        assertTrue(h.<NativeUi.Header>get("workspaceHeader").titleAction.performClick());
        return h.get("chatMenu");
    }
    private View option(MainActivityGoalTest.Harness h, NativeChatMenu menu, String key) {
        String label = h.<NativeUi>get("ui").t(key);
        for (int i = 0; i < menu.popup.content.getChildCount(); i++) {
            View child = menu.popup.content.getChildAt(i);
            if (label.contentEquals(child.getContentDescription() == null ? "" : child.getContentDescription())) return child;
        }
        return null;
    }
    private NativeACPChatOperations open(MainActivityGoalTest.Harness h, String key) {
        View action = option(h, menu(h), key); assertNotNull(action); assertTrue(action.isEnabled()); action.performClick();
        NativeACPChatOperations dialog = h.get("acpChatOperation"); assertNotNull(dialog); assertTrue(dialog.isShowing()); return dialog;
    }
    private String envelope(int status, JSONObject body) throws Exception {
        return new JSONObject().put("status", status).put("body", body.toString()).toString();
    }
    private android.graphics.Bitmap glyph(android.graphics.drawable.Drawable drawable) {
        android.graphics.Bitmap bitmap = android.graphics.Bitmap.createBitmap(32, 32, android.graphics.Bitmap.Config.ARGB_8888);
        android.graphics.Rect bounds = new android.graphics.Rect(drawable.getBounds());
        drawable.setBounds(0, 0, 32, 32); drawable.draw(new android.graphics.Canvas(bitmap)); drawable.setBounds(bounds);
        return bitmap;
    }
    private Set<String> keys(JSONObject object) {
        java.util.HashSet<String> keys = new java.util.HashSet<>(); object.keys().forEachRemaining(keys::add); return keys;
    }

    @Test public void acpCapabilitiesChatGrantAndProjectCreateGateActions() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject chat = seed(h);
            NativeChatMenu menu = menu(h);
            assertNotNull(option(h, menu, "Fork conversation")); assertNotNull(option(h, menu, "Rename"));
            menu.dismiss(); chat.getJSONObject("agent_state").getJSONObject("capabilities").put("fork", false).put("rename", false);
            menu = menu(h); assertNull(option(h, menu, "Fork conversation")); assertNull(option(h, menu, "Rename"));
            menu.dismiss(); chat.getJSONObject("agent_state").getJSONObject("capabilities").put("fork", true);
            h.<JSONArray>get("projects").getJSONObject(0).put("can_create", false);
            menu = menu(h); assertNull(option(h, menu, "Fork conversation"));
            menu.dismiss(); h.<JSONArray>get("projects").getJSONObject(0).put("can_create", true); chat.put("can_edit", false);
            menu = menu(h); assertNull(option(h, menu, "Fork conversation"));
            menu.dismiss(); chat.put("can_edit", true).put("backend", "codex");
            menu = menu(h); assertNull(option(h, menu, "Fork conversation"));
            assertTrue(h.io.jobs.isEmpty());
        }
    }

    @Test public void localSessionsHideUnsupportedRenameAndForkButKeepOtherAuthorizedActions() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject chat = seed(h);
            h.set("agents", new JSONArray("[{backend:'acp:antigravity',enabled:true,installed:true,capabilities:{}}]"));
            chat.put("can_delete", true);
            NativeChatMenu opened = menu(h);
            View oldFork = option(h, opened, "Fork conversation"), oldRename = option(h, opened, "Rename");
            chat.put("local_session", true);
            oldFork.performClick(); assertNull(h.get("acpChatOperation"));
            oldRename.performClick(); opened.dialog.name.setText("Must not send"); opened.dialog.submit.performClick();
            assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            opened.dismiss();
            NativeChatMenu local = menu(h);
            assertNull(option(h, local, "Rename")); assertNull(option(h, local, "Fork conversation"));
            assertNotNull(option(h, local, "Pin chat"));
            assertNotNull(option(h, local, "Prepare agent")); assertNotNull(option(h, local, "Clear saved agent settings"));
            assertNotNull(option(h, local, "Delete"));
            assertFalse(NativeACPChatOperations.canFork(chat, true));
            local.dismiss(); chat.put("local_session", false);
            for (String blocker : List.of("origin_kind", "automation_chat", "project_plugin")) {
                chat.put(blocker, blocker.equals("automation_chat") ? true : blocker.equals("origin_kind") ? "local" : "wiki");
                NativeChatMenu blocked = menu(h);
                for (String action : List.of("Rename", "Fork conversation")) assertNull(blocker, option(h, blocked, action));
                assertNotNull(option(h, blocked, "Pin chat")); assertNotNull(option(h, blocked, "Delete"));
                blocked.dismiss(); chat.remove(blocker);
            }
            assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }

    @Test public void runningTurnsQueuesAndBusyDisableAdvancedActionsAndRecheckOnClick() throws Exception {
        for (String blocker : List.of("status", "turn", "queue", "busy")) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject chat = seed(h); NativeChatMenu menu = menu(h);
            if (blocker.equals("status")) chat.put("status", "running");
            if (blocker.equals("turn")) chat.put("turns", new JSONArray().put(new JSONObject().put("id", "running").put("status", "running")));
            if (blocker.equals("queue")) chat.put("queued_messages", new JSONArray().put(new JSONObject().put("id", "queued")));
            if (blocker.equals("busy")) h.set("busy", true);
            option(h, menu, "Fork conversation").performClick(); assertNull(h.get("acpChatOperation")); assertTrue(h.io.jobs.isEmpty());
            menu = menu(h);
            View action = option(h, menu, "Fork conversation"); assertNotNull(action); assertFalse(action.isEnabled());
        }
    }

    @Test public void forkExplicitlyConfirmsAndPostsOnlyTheSameBackendThenOpensCompleteIndependentChat() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject original = seed(h); original.put("model", "do-not-send").put("reasoning_effort", "do-not-send");
            NativeChatMenu titleMenu = menu(h); NativeUi ui = h.get("ui");
            android.widget.ImageView icon = (android.widget.ImageView) ((android.view.ViewGroup) option(h, titleMenu, "Fork conversation")).getChildAt(0);
            NativeMessageFooter footer = new NativeMessageFooter(ui, false, "Agent", "Answer", 0); footer.fork(() -> {}, false);
            NativeUi.IconButton nativeFork = ReflectionHelpers.getField(footer, "fork");
            android.graphics.Bitmap titleGlyph = glyph(icon.getDrawable()), nativeGlyph = glyph(nativeFork.getDrawable());
            assertTrue("Complete-session fork uses the native reply's Split glyph", titleGlyph.sameAs(nativeGlyph));
            titleGlyph.recycle(); nativeGlyph.recycle(); titleMenu.dismiss();
            NativeACPChatOperations dialog = open(h, "Fork conversation"); assertTrue(dialog.cancel.hasFocus()); assertTrue(h.io.jobs.isEmpty());
            dialog.cancel.performClick(); assertTrue(h.io.jobs.isEmpty());
            dialog = open(h, "Fork conversation"); dialog.submit.performClick(); dialog.submit.performClick();
            assertFalse(dialog.cancel.isEnabled()); assertEquals(1, h.io.jobs.size());
            JSONObject fork = NativeChatState.copy(original).put("id", "fork-chat").put("title", "Independent ACP chat");
            MainActivityGoalTest.ShadowClient.response = envelope(200, fork); h.io.run();
            List<String> request = MainActivityGoalTest.ShadowClient.calls.get(0);
            assertEquals(List.of("POST", "/api/chats/chat-one/fork"), request.subList(0, 2));
            JSONObject body = new JSONObject(request.get(2)); assertEquals(Set.of("backend"), keys(body)); assertEquals("acp:antigravity", body.getString("backend"));
            assertEquals("test-csrf", request.get(3)); assertEquals("en", request.get(4));
            assertEquals("fork-chat", h.<String>get("chatID")); assertEquals("Independent ACP chat", h.<JSONObject>get("chat").getString("title"));
            assertEquals(2, h.<JSONArray>get("chats").length()); assertFalse(dialog.isShowing());
        }
    }

    @Test public void chatServerAndAccountChangesFenceQueuedMutationsAndPostedReplies() throws Exception {
        for (String change : List.of("chat", "server", "account")) for (boolean sent : new boolean[] {false, true})
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                seed(h); NativeACPChatOperations dialog = open(h, "Fork conversation");
                int requests = MainActivityGoalTest.ShadowClient.calls.size(); dialog.submit.performClick(); Runnable worker = h.io.jobs.remove(0);
                MainActivityGoalTest.ShadowClient.response = envelope(200, NativeChatState.copy(h.get("chat")).put("id", "fork-chat").put("title", "Must not adopt"));
                if (sent) worker.run();
                if (change.equals("chat")) h.set("selectionEpoch", h.<Integer>get("selectionEpoch") + 1);
                if (change.equals("server")) { h.set("generation", h.<Integer>get("generation") + 1); h.<ServerProfiles>get("serverProfiles").selected = "another-server"; }
                if (change.equals("account")) { h.set("authEpoch", h.<Integer>get("authEpoch") + 1); h.set("user", new JSONObject().put("id", "bob")); }
                JSONObject other = h.chat("other-chat").put("project_id", "project-one").put("title", "Other conversation");
                h.set("chatID", "other-chat"); h.set("chat", other); h.composer().input.setText("Keep new selection draft");
                if (!sent) worker.run(); Shadows.shadowOf(Looper.getMainLooper()).idle();
                assertEquals(requests + (sent ? 1 : 0), MainActivityGoalTest.ShadowClient.calls.size());
                assertEquals("other-chat", h.<String>get("chatID")); assertSame(other, h.get("chat")); assertEquals("Keep new selection draft", h.composer().input.getText().toString());
                assertEquals(1, h.<JSONArray>get("chats").length()); dialog.dismiss();
            }
    }

    @Test public void acpNeverUsesTheLegacyTurnSpecificForkAndRenameWaitsForSdkAuthority() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject chat = seed(h), turn = new JSONObject().put("id", "turn-one").put("native_turn_id", "native-one").put("status", "completed");
            assertFalse(ReflectionHelpers.callInstanceMethod(h.activity, "canForkTurn", ReflectionHelpers.ClassParameter.from(JSONObject.class, chat), ReflectionHelpers.ClassParameter.from(JSONObject.class, turn)));
            ReflectionHelpers.callInstanceMethod(h.activity, "forkFromTurn", ReflectionHelpers.ClassParameter.from(JSONObject.class, chat), ReflectionHelpers.ClassParameter.from(JSONObject.class, turn)); assertTrue(h.io.jobs.isEmpty());
            NativeChatMenu menu = menu(h); option(h, menu, "Rename").performClick(); menu.dialog.name.setText("Proposed title"); menu.dialog.submit.performClick();
            assertEquals("Original ACP title", chat.getString("title"));
            MainActivityGoalTest.ShadowClient.response = envelope(409, new JSONObject().put("error", "Agent rejected rename")); h.io.run();
            assertEquals("Original ACP title", h.<JSONObject>get("chat").getString("title")); assertTrue(menu.dialog.isShowing());
            menu.dialog.submit.performClick(); MainActivityGoalTest.ShadowClient.response = envelope(200, NativeChatState.copy(chat).put("title", "SDK confirmed title")); h.io.run();
            JSONObject body = new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(1).get(2)); assertEquals(Set.of("title"), keys(body));
            assertEquals("/api/chats/chat-one/rename", MainActivityGoalTest.ShadowClient.calls.get(1).get(1));
            assertEquals("SDK confirmed title", h.<JSONObject>get("chat").getString("title")); assertFalse(menu.dialog.isShowing());
        }
    }

    @Test @Config(sdk = 35) public void narrowForkDialogKeepsAccessibleActionsInsideBoundedShell() throws Exception {
        for (String language : List.of("en", "zh-CN", "ja"))
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                org.robolectric.RuntimeEnvironment.setQualifiers("w320dp-h640dp-mdpi"); h.set("language", language); seed(h);
                NativeACPChatOperations dialog = open(h, "Fork conversation");
                View modal = dialog.modal;
                modal.measure(View.MeasureSpec.makeMeasureSpec(320, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(600, View.MeasureSpec.AT_MOST));
                modal.layout(0, 0, modal.getMeasuredWidth(), modal.getMeasuredHeight());
                for (android.widget.Button button : new android.widget.Button[] {dialog.cancel, dialog.submit}) {
                    assertTrue(button.isShown()); assertTrue(button.getHeight() >= 48); assertTrue(button.getWidth() >= 80);
                    android.graphics.Rect bounds = new android.graphics.Rect(); button.getDrawingRect(bounds); dialog.modal.offsetDescendantRectToMyCoords(button, bounds);
                    assertTrue(bounds.left >= 0 && bounds.right <= modal.getWidth()); assertTrue(bounds.top >= 0 && bounds.bottom <= modal.getHeight());
                    for (int line = 0; line < button.getLayout().getLineCount(); line++) assertEquals(0, button.getLayout().getEllipsisCount(line));
                }
                dialog.cancel.performClick();
            }
    }
}
