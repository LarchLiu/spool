package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.os.Looper;
import android.view.View;
import android.view.ViewGroup;
import java.util.ArrayList;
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

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivityDSHOperationsTest {
    private JSONObject seed(MainActivityGoalTest.Harness h, boolean local, boolean archive) throws Exception {
        JSONObject capabilities = new JSONObject().put("fork", true).put("rename", true).put("history_bind", true);
        if (archive) capabilities.put("archive", true);
        JSONObject chat = h.<JSONObject>get("chat").put("project_id", "project-one").put("backend", "deepseek-harness")
                .put("title", "DSH conversation").put("can_edit", true).put("can_delete", true).put("local_session", local)
                .put("origin_kind", local ? "local" : "user").put("agent_state", new JSONObject().put("status", local ? "native_history" : "ready").put("connected", !local).put("capabilities", capabilities))
                .put("native_history", new JSONObject().put("source_id", "native").put("version", "revision").put("status", "available"));
        JSONObject metadata = NativeChatState.copy(chat); metadata.remove("agent_state");
        h.set("backend", "deepseek-harness"); h.set("chats", new JSONArray().put(metadata));
        h.set("agents", new JSONArray().put(new JSONObject().put("backend", "deepseek-harness").put("enabled", true).put("installed", true).put("capabilities", capabilities)));
        h.call("render"); Shadows.shadowOf(Looper.getMainLooper()).idle(); return chat;
    }
    private List<View> labeled(View root, String label) {
        List<View> matches = new ArrayList<>();
        if (label.contentEquals(root.getContentDescription() == null ? "" : root.getContentDescription())) matches.add(root);
        if (root instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) matches.addAll(labeled(((ViewGroup) root).getChildAt(i), label));
        return matches;
    }
    private String envelope(int status, Object body) throws Exception { return new JSONObject().put("status", status).put("body", body.toString()).toString(); }
    private Set<String> keys(JSONObject body) { java.util.HashSet<String> result = new java.util.HashSet<>(); body.keys().forEachRemaining(result::add); return result; }
    private JSONObject navigation(MainActivityGoalTest.Harness h, JSONArray chats) throws Exception {
        JSONArray metadata = new JSONArray();
        for (int i = 0; i < chats.length(); i++) {
            JSONObject value = NativeChatState.copy(chats.getJSONObject(i)); value.remove("agent_state"); metadata.put(value);
        }
        return new JSONObject().put("projects", h.<JSONArray>get("projects")).put("chats", metadata).put("sidebar", new JSONObject());
    }
    private NativeSidebar sidebar(MainActivityGoalTest.Harness h) {
        NativeSidebar sidebar = ReflectionHelpers.callInstanceMethod(h.activity, "createSidebar");
        ReflectionHelpers.callInstanceMethod(h.activity, "bindSidebar", ReflectionHelpers.ClassParameter.from(NativeSidebar.class, sidebar));
        return sidebar;
    }
    private NativeChatMenu sidebarMenu(MainActivityGoalTest.Harness h, JSONObject target) {
        ReflectionHelpers.callInstanceMethod(h.activity, "openChatOptions", ReflectionHelpers.ClassParameter.from(JSONObject.class, target),
                ReflectionHelpers.ClassParameter.from(View.class, h.<NativeUi.Header>get("workspaceHeader").titleAction), ReflectionHelpers.ClassParameter.from(boolean.class, false));
        return h.get("chatMenu");
    }
    private boolean optionsEnabled(MainActivityGoalTest.Harness h) { return h.<NativeUi.Header>get("workspaceHeader").titleAction.isEnabled(); }

    @Test public void capabilitiesGateDSHWithoutChangingNativeOrACPLocalSemantics() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject chat = seed(h, false, true), turn = new JSONObject().put("id", "reply").put("status", "completed").put("fork_mode", "reply");
            assertFalse(NativeAgentPresentation.nativeAgent("deepseek-harness")); assertFalse(NativeAgentPresentation.isACP("deepseek-harness"));
            assertTrue(NativeChatOperations.canFork(chat, true)); assertTrue(NativeChatOperations.canArchive(chat, null));
            assertEquals(Set.of("backend"), keys(NativeChatOperations.chatForkRequest(chat)));
            assertEquals(Set.of("backend", "turn_id"), keys(NativeChatOperations.forkRequest(chat, turn)));
            assertFalse(NativeChatState.canDelete(chat));
            chat.put("archived", true); assertFalse(NativeChatOperations.canFork(chat, true)); assertFalse(NativeChatState.canEdit(chat)); assertEquals("", NativeChatOperations.forkMode(chat, turn));
            chat.put("archived", false).put("local_session", true); assertFalse(NativeChatState.canEdit(chat)); assertFalse(NativeChatOperations.canFork(chat, true)); assertFalse(NativeChatOperations.canRename(chat)); assertFalse(NativeChatOperations.canArchive(chat, null));
            assertTrue(NativeChatOperations.canImport(chat, null));
            assertEquals("", NativeChatState.nativeHistoryStatusKey(chat.optJSONObject("native_history")));
            assertFalse(NativeChatState.nativeHistoryNoticeText(h.get("ui"), chat).contains("unavailable"));
            assertEquals(Set.of("project_id", "source_id", "source_version"), keys(NativeChatOperations.bindRequest(chat, "project-one")));
            chat.put("backend", "acp:antigravity"); assertEquals("reply", NativeChatOperations.forkMode(chat, turn));
            chat.put("backend", "codex").put("local_session", false).remove("agent_state"); assertTrue(NativeChatOperations.canArchive(chat, null));
        }
    }
    @Test public void wholeForkUsesMenuAndDoesNotRetryPartialNativeFailure() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject chat = seed(h, false, true);
            h.<NativeUi.Header>get("workspaceHeader").titleAction.performClick(); NativeChatMenu menu = h.get("chatMenu");
            View fork = labeled(menu.popup.content, "Fork conversation").get(0); fork.performClick(); assertFalse(optionsEnabled(h));
            MainActivityGoalTest.ShadowClient.response = envelope(502, new JSONObject().put("error", "Native fork created; import it from Local history").put("code", "dsh_fork_partial").put("recovery_id", "opaque")); h.io.run();
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size()); assertEquals("chat-one", h.<String>get("chatID")); assertTrue(optionsEnabled(h));
            List<String> request = MainActivityGoalTest.ShadowClient.calls.get(0); assertEquals("/api/chats/chat-one/fork", request.get(1)); assertEquals(Set.of("backend"), keys(new JSONObject(request.get(2))));
            h.<NativeUi.Header>get("workspaceHeader").titleAction.performClick(); menu = h.get("chatMenu"); labeled(menu.popup.content, "Fork conversation").get(0).performClick();
            JSONObject forked = NativeChatState.copy(chat).put("id", "forked").put("title", "Forked conversation");
            MainActivityGoalTest.ShadowClient.response = envelope(200, forked); h.io.run(); assertEquals("forked", h.<String>get("chatID"));
            assertEquals(2, MainActivityGoalTest.ShadowClient.calls.size());
        }
    }
    @Test public void localHistoryExplicitImportOpensCanonicalWithoutSending() throws Exception {
        for (boolean markwon : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, markwon)) {
            JSONObject chat = seed(h, true, true);
            assertFalse(h.composer().input.isEnabled()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            h.<NativeUi.Header>get("workspaceHeader").titleAction.performClick(); NativeChatMenu menu = h.get("chatMenu");
            for (String action : List.of("Rename", "Fork conversation", "Archive", "Delete", "Prepare agent")) assertTrue(labeled(menu.popup.content, action).isEmpty());
            menu.dismiss(); View bind = labeled(h.get("root"), "Import chat").get(0); assertTrue(bind.performClick());
            MainActivityGoalTest.ShadowClient.response = envelope(409, new JSONObject().put("error", "Native source changed")); h.io.run();
            assertEquals("chat-one", h.<String>get("chatID")); assertFalse(h.composer().input.isEnabled()); assertTrue(h.<String>get("goalError").contains("Native source changed"));
            labeled(h.get("root"), "Import chat").get(0).performClick();
            JSONObject canonical = NativeChatState.copy(chat).put("id", "canonical").put("local_session", false).put("origin_kind", "user");
            MainActivityGoalTest.ShadowClient.response = envelope(200, new JSONObject().put("chat", canonical).put("binding", new JSONObject().put("status", "complete").put("skipped_steps", 0))); h.io.run();
            assertEquals("canonical", h.<String>get("chatID")); assertTrue(h.composer().input.isEnabled());
            for (List<String> request : MainActivityGoalTest.ShadowClient.calls) {
                assertEquals("/api/chats/native-bind", request.get(1)); JSONObject body = new JSONObject(request.get(2));
                assertEquals(Set.of("project_id", "source_id", "source_version"), keys(body)); assertEquals("chat-one", body.getString("source_id")); assertEquals("revision", body.getString("source_version"));
            }
        }
    }
    @Test public void archiveAndRestoreUseNavigationAndEmptyBodiesWithAccessibleProjectEntry() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject chat = seed(h, false, true);
            h.<NativeUi.Header>get("workspaceHeader").titleAction.performClick(); NativeChatMenu menu = h.get("chatMenu");
            assertTrue(labeled(menu.popup.content, "Delete").isEmpty()); labeled(menu.popup.content, "Archive").get(0).performClick();
            MainActivityGoalTest.ShadowClient.response = envelope(200, navigation(h, new JSONArray())); h.io.run();
            assertEquals("", h.<String>get("chatID")); assertNull(h.get("chat")); assertEquals(0, new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(0).get(2)).length());
            JSONObject project = h.<JSONArray>get("projects").getJSONObject(0);
            NativeSidebar sidebar = ReflectionHelpers.callInstanceMethod(h.activity, "createSidebar");
            ReflectionHelpers.callInstanceMethod(h.activity, "bindSidebar", ReflectionHelpers.ClassParameter.from(NativeSidebar.class, sidebar));
            View entry = labeled(sidebar, "Archived chats: " + project.optString("name")).get(0); assertTrue(entry.performClick());
            JSONObject archived = NativeChatState.copy(chat).put("archived", true).put("can_control", true);
            JSONObject readOnly = NativeChatState.copy(archived).put("id", "readonly").put("title", "Read-only archived").put("can_control", false);
            MainActivityGoalTest.ShadowClient.response = envelope(200, new JSONArray().put(archived).put(readOnly)); h.io.run();
            NativeArchivedChatsDialog dialog = h.get("archivedChatsDialog");
            View denied = labeled(dialog.body, "Restore chat: Read-only archived").get(0); assertFalse(denied.isEnabled());
            denied.performClick(); assertTrue(h.io.jobs.isEmpty());
            View restore = labeled(dialog.body, "Restore chat: DSH conversation").get(0); restore.performClick();
            JSONObject restored = NativeChatState.copy(chat).put("archived", false);
            MainActivityGoalTest.ShadowClient.response = envelope(200, navigation(h, new JSONArray().put(restored))); h.io.run();
            List<String> request = MainActivityGoalTest.ShadowClient.calls.get(2); assertEquals("/api/chats/chat-one/unarchive", request.get(1)); assertEquals(0, new JSONObject(request.get(2)).length());
            assertEquals(1, h.<JSONArray>get("chats").length());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).equals("/api/chats/chat-one") || call.get(1).endsWith("/messages")));
        }
    }
    @Test public void navigationMenusUseBackendCapabilitiesAndRenameRechecksThem() throws Exception {
        for (String backend : List.of("deepseek-harness", "acp:antigravity")) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, false, true);
            JSONObject agent = h.<JSONArray>get("agents").getJSONObject(0).put("backend", backend);
            JSONObject target = NativeChatState.copy(h.<JSONArray>get("chats").getJSONObject(0)).put("id", "sidebar-chat").put("backend", backend);
            h.<JSONArray>get("chats").put(target); assertFalse(target.has("agent_state"));
            assertFalse(NativeChatOperations.canFork(target, true)); assertFalse(NativeChatOperations.canRename(target));
            assertTrue(NativeChatOperations.canFork(target, agent, true)); assertTrue(NativeChatOperations.canRename(target, agent));
            assertFalse(NativeChatOperations.canFork(target, agent, false));
            for (String restriction : List.of("archived", "local_session", "automation_chat")) {
                target.put(restriction, true);
                if (!backend.equals("acp:antigravity") || !restriction.equals("local_session")) assertFalse(NativeChatOperations.canFork(target, agent, true));
                assertFalse(NativeChatOperations.canRename(target, agent)); target.remove(restriction);
            }
            target.put("can_edit", false); assertFalse(NativeChatOperations.canFork(target, agent, true)); assertFalse(NativeChatOperations.canRename(target, agent)); target.put("can_edit", true);
            target.put("project_plugin", "plugin"); assertFalse(NativeChatOperations.canFork(target, agent, true)); assertFalse(NativeChatOperations.canRename(target, agent)); target.remove("project_plugin");
            NativeChatMenu menu = sidebarMenu(h, target);
            assertEquals(1, labeled(menu.popup.content, "Fork conversation").size()); labeled(menu.popup.content, "Rename").get(0).performClick();
            menu.dialog.name.setText("Confirmed sidebar title"); agent.getJSONObject("capabilities").put("rename", false); menu.dialog.submit.performClick();
            assertTrue(h.io.jobs.isEmpty()); assertTrue(menu.dialog.isShowing()); assertTrue(menu.dialog.submit.isEnabled());
            agent.getJSONObject("capabilities").put("rename", true); menu.dialog.submit.performClick(); assertFalse(optionsEnabled(h));
            MainActivityGoalTest.ShadowClient.response = envelope(409, new JSONObject().put("error", "Rename rejected")); h.io.run();
            assertTrue(optionsEnabled(h)); assertTrue(menu.dialog.submit.isEnabled());
            menu.dialog.submit.performClick(); MainActivityGoalTest.ShadowClient.response = envelope(200, NativeChatState.copy(target).put("title", "Confirmed sidebar title")); h.io.run();
            assertTrue(optionsEnabled(h)); assertEquals("chat-one", h.<String>get("chatID"));
            assertEquals("Confirmed sidebar title", h.<JSONArray>get("chats").getJSONObject(1).getString("title"));
            assertEquals("/api/chats/sidebar-chat/rename", MainActivityGoalTest.ShadowClient.calls.get(0).get(1));
            menu = sidebarMenu(h, target); View fork = labeled(menu.popup.content, "Fork conversation").get(0);
            agent.getJSONObject("capabilities").put("fork", false); fork.performClick(); assertTrue(h.io.jobs.isEmpty());
            assertTrue(labeled(sidebarMenu(h, target).popup.content, "Fork conversation").isEmpty());
        }
    }
    @Test public void sidebarForkDoesNotOverrideASelectionChangedDuringTheRequest() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, false, true);
            JSONObject target = NativeChatState.copy(h.<JSONArray>get("chats").getJSONObject(0)).put("id", "sidebar-chat"); h.<JSONArray>get("chats").put(target);
            labeled(sidebarMenu(h, target).popup.content, "Fork conversation").get(0).performClick(); assertFalse(optionsEnabled(h));
            ReflectionHelpers.callInstanceMethod(h.activity, "newChat", ReflectionHelpers.ClassParameter.from(String.class, "project-one"));
            h.composer().input.setText("Keep new selection draft");
            MainActivityGoalTest.ShadowClient.response = envelope(200, NativeChatState.copy(target).put("id", "forked")); h.io.run();
            assertEquals("", h.<String>get("chatID")); assertEquals("Keep new selection draft", h.composer().input.getText().toString());
            assertEquals("", h.<String>get("chatActionPending")); assertEquals("forked", h.<JSONArray>get("chats").getJSONObject(0).getString("id"));
        }
    }
    @Test public void disappearingSidebarForkTargetClearsPendingAndRestoresOptions() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, false, true);
            JSONObject target = NativeChatState.copy(h.<JSONArray>get("chats").getJSONObject(0)).put("id", "sidebar-chat"); h.<JSONArray>get("chats").put(target);
            h.composer().input.setText("Keep selected chat draft");
            labeled(sidebarMenu(h, target).popup.content, "Fork conversation").get(0).performClick(); assertFalse(optionsEnabled(h));
            h.set("chats", new JSONArray().put(h.<JSONArray>get("chats").getJSONObject(0)));
            MainActivityGoalTest.ShadowClient.response = envelope(200, NativeChatState.copy(target).put("id", "forked")); h.io.run();
            assertEquals("chat-one", h.<String>get("chatID")); assertEquals("", h.<String>get("chatActionPending")); assertTrue(optionsEnabled(h));
            assertFalse(h.<NativeMessageFooter.ForkState>get("forkState").disabled());
            assertEquals("Keep selected chat draft", h.composer().input.getText().toString()); assertEquals(1, h.<JSONArray>get("chats").length());
        }
    }
    @Test public void disabledOrUninstalledAgentsHideAndRejectArchiveEntry() throws Exception {
        for (String unavailable : List.of("enabled", "installed")) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, false, true); JSONObject project = h.<JSONArray>get("projects").getJSONObject(0);
            NativeSidebar before = sidebar(h); View stale = labeled(before, "Archived chats: Project").get(0);
            h.<JSONArray>get("agents").getJSONObject(0).put(unavailable, false);
            assertTrue(labeled(sidebar(h), "Archived chats: Project").isEmpty()); stale.performClick();
            ReflectionHelpers.callInstanceMethod(h.activity, "openArchivedChats", ReflectionHelpers.ClassParameter.from(JSONObject.class, project));
            assertNull(h.get("archivedChatsDialog")); assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }
    @Test public void nonDSHArchiveCapabilityDoesNotExposeOrOpenArchivedChats() throws Exception {
        for (String backend : List.of("codex", "claude", "acp:antigravity")) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, false, true); JSONObject project = h.<JSONArray>get("projects").getJSONObject(0);
            h.<JSONArray>get("agents").getJSONObject(0).put("backend", backend);
            assertTrue(labeled(sidebar(h), "Archived chats: Project").isEmpty());
            ReflectionHelpers.callInstanceMethod(h.activity, "openArchivedChats", ReflectionHelpers.ClassParameter.from(JSONObject.class, project));
            assertNull(h.get("archivedChatsDialog")); assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }
    @Test public void oldDSHDoesNotExposeArchiveEntryOrRequests() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, false, false); h.<NativeUi.Header>get("workspaceHeader").titleAction.performClick(); NativeChatMenu menu = h.get("chatMenu");
            assertTrue(labeled(menu.popup.content, "Archive").isEmpty()); menu.dismiss();
            NativeSidebar sidebar = ReflectionHelpers.callInstanceMethod(h.activity, "createSidebar");
            ReflectionHelpers.callInstanceMethod(h.activity, "bindSidebar", ReflectionHelpers.ClassParameter.from(NativeSidebar.class, sidebar));
            assertTrue(labeled(sidebar, "Archived chats: Project").isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }
}
