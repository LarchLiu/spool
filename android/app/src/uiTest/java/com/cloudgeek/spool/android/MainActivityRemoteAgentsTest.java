package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.os.Looper;
import android.view.KeyEvent;
import android.view.View;
import android.view.ViewGroup;
import android.widget.TextView;
import java.util.ArrayList;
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

/** Real native composer and API boundary; no real account, server or model is used. */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivityRemoteAgentsTest {
    private static JSONObject json(Object... pairs) { return NativeRemoteAgents.json(pairs); }
    private static String envelope(int status, Object value) { return json("status", status, "body", value.toString()).toString(); }
    private static JSONArray targets() { return new JSONArray().put(json("id", "server-b", "name", "Trusted B")); }
    private static final class Fixture {
        boolean trusted = true, failDelegate, projectWritable = true, bothAgents, historyOnly, revokeLocal, callsUnavailable;
        JSONObject task, localTask, localReceipt, remoteReceipt;
        String remoteMessage = "";
        final List<JSONObject> requests = new ArrayList<>();
        String respond(List<String> call) {
            try {
                if (call.get(1).equals("/api/chats")) return envelope(200, chat("created-chat"));
                if (call.get(1).equals("/api/chats/local-child/workspace")) {
                    JSONObject worktree = json("path", "/work/review", "kind", "worktree", "branch", "review", "available", true);
                    JSONObject main = json("path", "/work/project", "kind", "main", "available", true);
                    return envelope(200, new JSONObject(worktree.toString()).put("workspaces", new JSONArray().put(worktree).put(main)));
                }
                if (call.get(1).startsWith("/api/chats/local-child/git?")) return envelope(200,
                        json("repository", true, "branch", "review", "writable", false, "commits", new JSONArray(), "files", new JSONArray()
                                .put(json("path", "child-report.md", "status", " M", "additions", 1, "deletions", 0, "staged", false))));
                if (call.get(1).startsWith("/api/chats/local-child/files?")) return envelope(200,
                        json("path", ".", "entries", new JSONArray().put(json("name", "child-report.md", "path", "child-report.md", "kind", "file"))));
                if (call.get(1).endsWith("/messages")) return envelope(202, chat("chat-one"));
                if (call.get(1).startsWith("/api/permissions")) return envelope(200, json("modes", new JSONArray().put(json("id", "ask", "available", true))));
                if (!call.get(1).equals("/api/federation/agents")) return envelope(200, new JSONArray());
                JSONObject input = new JSONObject(call.get(2)); requests.add(input);
                boolean local = input.optString("server").equals("local");
                JSONObject selectedTask = local ? localTask : task;
                switch (input.optString("operation")) {
                    case "servers": return envelope(200, trusted ? targets() : new JSONArray());
                    case "projects": return envelope(200, new JSONArray().put(json("id", "read-only", "name", "Read project", "can_create", false))
                            .put(json("id", "project-b", "name", "Build project", "can_create", projectWritable, "summary", json("text", "Remote purpose"))));
                    case "agents":
                        JSONArray agents = new JSONArray().put(json("backend", "codex", "enabled", true, "installed", true,
                            "summary", json("text", "Remote agent guidance"), "catalog", json("defaultModel", "remote-model", "models", new JSONArray().put(json("model", "remote-model",
                                    "displayName", "Remote Model", "summary", json("text", "Remote model guidance"), "defaultReasoningEffort", "low",
                                    "supportedReasoningEfforts", new JSONArray().put(json("reasoningEffort", "low")).put(json("reasoningEffort", "high")))))));
                        if (bothAgents) {
                            agents.getJSONObject(0).getJSONObject("catalog").getJSONArray("models").put(json("model", "other-remote-model", "displayName", "Other Remote Model"));
                            agents.put(json("backend", "claude", "enabled", true, "installed", true, "catalog", json("defaultModel", "claude-remote-model",
                                    "models", new JSONArray().put(json("model", "claude-remote-model", "displayName", "Claude Remote Model")))));
                        }
                        return envelope(200, agents);
                    case "delegate":
                        if (failDelegate) { failDelegate = false; return envelope(502, json("error", "Temporary remote failure")); }
                        remoteMessage = input.optString("message");
                        task = json("task_id", "remote-task-" + input.optString("request_id"), "request_id", input.optString("request_id"), "conversation_id", "remote-conversation", "turn_id", "remote-turn",
                                "project_id", "project-b", "project_name", "Build project", "agent", input.optString("agent"), "model", input.optString("model"),
                                "reasoning_effort", input.optString("reasoning_effort"), "status", "awaiting_approval", "progress", "Working remotely",
                                "text", "Unfinished text must not enter context", "pending_approval", json("id", "remote-approval", "title", "Remote approval",
                                        "fields", new JSONArray().put(json("name", "confirm", "label", "Confirm remote action", "type", "boolean"))));
                        return envelope(200, task);
                    case "calls":
                        if (callsUnavailable) return envelope(503, json("error", "Call list unavailable"));
                        JSONArray calls = new JSONArray();
                        if (localTask != null && !revokeLocal) calls.put(json("server", "local", "task", localReceipt == null ? localTask : localReceipt));
                        if (task != null) calls.put(json("server", "server-b", "server_name", "Original PC", "history_only", historyOnly,
                                "request_id", task.optString("request_id"), "message", remoteMessage, "task", remoteReceipt == null ? task : remoteReceipt));
                        return envelope(200, calls);
                    case "task": return envelope(200, selectedTask);
                    case "approve":
                        assertEquals(local ? "local-turn" : "remote-turn", input.getJSONObject("approval").getString("turn_id"));
                        assertTrue(input.getJSONObject("approval").getJSONObject("content").getBoolean("confirm"));
                        selectedTask.put("status", "completed").put("text", local ? "**Completed local answer**" : "**Completed remote answer**");
                        selectedTask.remove("pending_approval"); selectedTask.remove("progress");
                        return envelope(200, json("ok", true));
                    case "cancel": selectedTask.put("status", "stopped"); selectedTask.remove("pending_approval"); return envelope(200, selectedTask);
                    case "history":
                        if (local) assertEquals("local-child", input.optString("conversation_id"));
                        return envelope(200, json("turns", new JSONArray().put(json("messages", new JSONArray().put(json("role", "assistant", "text",
                                local ? "Local child transcript" : input.optString("before").isEmpty() ? "Latest remote history" : "Earlier remote history")))),
                                "next", !local && input.optString("before").isEmpty() ? "older" : ""));
                    default: throw new AssertionError(input);
                }
            } catch (org.json.JSONException error) { throw new AssertionError(error); }
        }
        static JSONObject chat(String id) { return json("id", id, "project_id", "project-one", "backend", "codex", "can_control", true, "status", "completed", "turns", new JSONArray()); }
    }
    private void prepare(MainActivityGoalTest.Harness h, Fixture fixture) {
        MainActivityGoalTest.ShadowClient.responder = fixture::respond;
        h.set("federationTargets", fixture.trusted ? targets() : new JSONArray()); h.call("updateComposer");
        NativeMarkwonHistoryTest.layout(h.get("root"));
        h.composer().input.requestFocus(); idle();
    }
    private static void idle() { Shadows.shadowOf(Looper.getMainLooper()).idle(); }
    private void drain(MainActivityGoalTest.Harness h) {
        int remaining = 12;
        while (!h.io.jobs.isEmpty()) { assertTrue("Bounded API work", --remaining > 0); h.io.jobs.remove(0).run(); idle(); }
    }
    private void open(MainActivityGoalTest.Harness h, String draft) {
        h.composer().input.requestFocus(); h.composer().input.setText(draft); idle();
        assertTrue("Native suggestion popup is visible for " + draft, h.composer().commands.menu.isShowing());
    }
    private NativeSlashCommandMenu row(MainActivityGoalTest.Harness h, String title) {
        for (NativeSlashCommandMenu row : h.composer().commands.options) if (row.title.getText().toString().equals(title)) return row;
        throw new AssertionError("Missing row " + title);
    }
    private void key(MainActivityGoalTest.Harness h, int code) {
        h.composer().input.dispatchKeyEvent(new KeyEvent(KeyEvent.ACTION_DOWN, code));
        h.composer().input.dispatchKeyEvent(new KeyEvent(KeyEvent.ACTION_UP, code)); idle();
    }
    private void chooseProject(MainActivityGoalTest.Harness h, String project) {
        open(h, "Analyze @Trust"); h.io.run();
        row(h, "Trusted B").performClick(); h.io.run();
        row(h, project).performClick(); h.io.run();
        assertEquals("Analyze", h.composer().input.getText().toString());
    }
    private View button(View view, String name) {
        if (view instanceof TextView && ((TextView) view).getText().toString().equals(name) && view.isClickable()) return view;
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) {
            View result = button(((ViewGroup) view).getChildAt(i), name); if (result != null) return result;
        }
        return null;
    }
    private View description(View view, String name) {
        if (name.contentEquals(view.getContentDescription() == null ? "" : view.getContentDescription())) return view;
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) {
            View result = description(((ViewGroup) view).getChildAt(i), name); if (result != null) return result;
        }
        return null;
    }
    private NativeDialog dialog(MainActivityGoalTest.Harness h) { return ReflectionHelpers.getField(h.get("remoteAgents"), "dialog"); }

    @Test public void mentionSelectsAuthorizedProjectPreservesTextAndDelegatesWithoutLocalAgent() throws Exception {
        for (boolean existing : new boolean[] {true, false}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(existing)) {
            Fixture fixture = new Fixture(); prepare(h, fixture);
            open(h, "Analyze @Trust"); h.io.run();
            screenshot(h, "mention-servers");
            assertTrue(h.composer().input.hasFocus());
            row(h, "Trusted B").performClick(); h.io.run();
            screenshot(h, "mention-projects");
            key(h, KeyEvent.KEYCODE_DPAD_LEFT); row(h, "Trusted B").performClick(); h.io.run();
            assertTrue(row(h, "Read project").detail.getText().toString().contains("Read-only"));
            assertFalse(row(h, "Read project").isEnabled());
            row(h, "Read project").performClick(); key(h, KeyEvent.KEYCODE_ENTER); key(h, KeyEvent.KEYCODE_TAB);
            assertEquals("Analyze @", h.composer().input.getText().toString());
            assertNull(description(h.composer(), "Remove remote target"));
            assertTrue(h.composer().commands.menu.isShowing());
            assertTrue(h.io.jobs.isEmpty());
            assertTrue(fixture.requests.stream().noneMatch(input -> input.optString("operation").equals("agents")));
            row(h, "Build project").performClick(); h.io.run();
            assertEquals("Analyze", h.composer().input.getText().toString()); assertTrue(h.composer().send.isEnabled());
            h.composer().model.performClick();
            NativePopover popup = ((NativeUi) h.get("ui")).activePopover;
            assertNotNull(allText(popup.content), description(popup.content, "Remote Model"));
            popup.dismiss();
            fixture.failDelegate = true; h.send("Inspect remote project"); drain(h);
            assertEquals("Inspect remote project", h.composer().input.getText().toString());
            h.call("sendOrStop"); h.io.run();
            List<JSONObject> sent = fixture.requests.stream().filter(input -> input.optString("operation").equals("delegate")).toList();
            assertEquals(2, sent.size()); assertEquals(sent.get(0).getString("request_id"), sent.get(1).getString("request_id"));
            JSONObject input = sent.get(1);
            assertEquals(existing ? "chat-one" : "created-chat", input.getString("origin_chat"));
            assertEquals("server-b", input.getString("server")); assertEquals("project-b", input.getString("project"));
            assertEquals("Inspect remote project", input.getString("message")); assertEquals("remote-model", input.getString("model"));
            assertEquals("low", input.getString("reasoning_effort")); assertFalse(input.has("mcp_servers"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/messages")));
            assertEquals("", h.composer().input.getText().toString());
            ((NativeRemoteAgents) h.get("remoteAgents")).reset();
            assertFalse(((NativeRemoteAgents) h.get("remoteAgents")).targeted());
        }
    }

    @Test public void readOnlyProjectCannotResumeAnExistingRemoteConversation() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); fixture.projectWritable = false;
            fixture.task = json("task_id", "mcp-task", "project_id", "project-b", "project_name", "Build project",
                    "conversation_id", "mcp-conversation", "agent", "codex", "status", "completed", "text", "MCP final answer");
            prepare(h, fixture);
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(1500)); drain(h);
            h.composer().input.setText("Keep this draft");
            button(h.composer(), "Agent calls · 1 · Completed").performClick();
            button(dialog(h).body, "@Trusted B/Build project · Completed").performClick();
            button(dialog(h).body, "Continue conversation").performClick(); h.io.run();
            assertFalse(((NativeRemoteAgents) h.get("remoteAgents")).targeted());
            assertEquals("Keep this draft", h.composer().input.getText().toString());
            assertTrue(h.io.jobs.isEmpty());
            assertTrue(fixture.requests.stream().noneMatch(input -> input.optString("operation").equals("agents") || input.optString("operation").equals("delegate")));
            assertNotNull(button(dialog(h).body, "Remote history"));
            fixture.projectWritable = true;
            button(dialog(h).body, "Continue conversation").performClick(); h.io.run(); h.io.run();
            assertTrue(((NativeRemoteAgents) h.get("remoteAgents")).ready());
            assertEquals("Keep this draft", h.composer().input.getText().toString());
        }
    }

    @Test public void remoteResultsApprovalsHistoryAndContinuationUseTheNativeTaskPanel() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); prepare(h, fixture); chooseProject(h, "Build project");
            h.send("Work remotely"); h.io.run();
            View calls = button(h.composer(), "Agent calls · 1 · Approval required"); assertNotNull(calls); calls.performClick();
            button(dialog(h).body, "@Trusted B/Build project · Approval required").performClick();
            assertNull(button(dialog(h).body, "Use result as context"));
            assertNotNull(button(dialog(h).body, "Remote history"));
            android.widget.CompoundButton confirm = checkbox(dialog(h).body); assertNotNull(confirm); confirm.setChecked(true);
            fixture.remoteReceipt = new JSONObject(fixture.task.toString()).put("status", "running").put("updated_at", 1);
            fixture.remoteReceipt.remove("pending_approval");
            fixture.task.put("updated_at", 1000).put("progress", "New live progress");
            tick(); h.io.run();
            assertSame("Receipt polling must not replace the human's approval form", confirm, checkbox(dialog(h).body));
            h.io.run();
            assertTrue(allText(dialog(h).body).contains("New live progress"));
            assertSame("New progress must not replace the human's approval form", confirm, checkbox(dialog(h).body));
            assertTrue(confirm.isChecked());
            fixture.remoteReceipt = null;
            View allow = button(dialog(h).body, "Allow once"); assertNotNull(allow); allow.performClick(); h.io.run(); h.io.run();
            assertNotNull(button(dialog(h).body, "Use result as context"));
            button(dialog(h).body, "Remote history").performClick(); h.io.run();
            assertTrue(allText(dialog(h).body).contains("Latest remote history"));
            button(dialog(h).body, "Load older messages").performClick(); h.io.run();
            assertTrue(allText(dialog(h).body).contains("Earlier remote history")); dialog(h).dismiss();
            button(h.composer(), "Agent calls · 1 · Completed").performClick();
            button(dialog(h).body, "@Trusted B/Build project · Completed").performClick();
            button(dialog(h).body, "Use result as context").performClick();
            JSONObject context = new JSONObject(h.composer().input.getText().toString());
            assertEquals("**Completed remote answer**", context.getString("reference_output"));
            assertFalse(context.toString().contains("Working remotely")); assertFalse(((NativeRemoteAgents) h.get("remoteAgents")).targeted());
            button(h.composer(), "Agent calls · 1 · Completed").performClick();
            button(dialog(h).body, "@Trusted B/Build project · Completed").performClick();
            button(dialog(h).body, "Continue conversation").performClick(); h.io.run(); h.io.run();
            h.send("Follow up"); h.io.run();
            assertEquals("remote-conversation", fixture.requests.stream().filter(input -> input.optString("operation").equals("delegate")).reduce((first, last) -> last).orElseThrow().getString("conversation_id"));
            button(h.composer(), "Agent calls · 2 · Approval required").performClick();
            button(dialog(h).body, "@Trusted B/Build project · Approval required").performClick();
            button(dialog(h).body, "Stop response").performClick(); h.io.run();
            assertNull(button(dialog(h).body, "Use result as context"));
        }
    }

    @Test public void continuingRemoteConversationKeepsItsAgentUntilStartingANewConversation() throws Exception {
        for (boolean resume : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); fixture.bothAgents = true;
            if (resume) fixture.task = json("task_id", "remote-task", "project_id", "project-b", "project_name", "Build project",
                    "conversation_id", "remote-conversation", "agent", "codex", "model", "remote-model", "status", "completed", "text", "Prior result");
            prepare(h, fixture);
            if (resume) {
                Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(1500)); drain(h);
                button(h.composer(), "Agent calls · 1 · Completed").performClick();
                button(dialog(h).body, "@Trusted B/Build project · Completed").performClick();
                button(dialog(h).body, "Continue conversation").performClick(); h.io.run(); h.io.run();
            } else {
                chooseProject(h, "Build project");
                h.composer().model.performClick();
                NativePopover allAgents = ((NativeUi) h.get("ui")).activePopover;
                assertNotNull(description(allAgents.content, "Claude Remote Model")); allAgents.dismiss();
                h.send("Initial remote task"); h.io.run();
            }
            h.composer().model.performClick();
            NativePopover menu = ((NativeUi) h.get("ui")).activePopover;
            assertNull("A continued Codex conversation cannot select Claude", description(menu.content, "Claude Remote Model"));
            View model = description(menu.content, "Other Remote Model");
            assertNotNull("Models within the conversation's Agent stay available", model); model.performClick(); menu.dismiss();
            h.send("Continue with another model"); h.io.run();
            JSONObject continued = fixture.requests.stream().filter(input -> input.optString("operation").equals("delegate")).reduce((first, last) -> last).orElseThrow();
            assertEquals("remote-conversation", continued.getString("conversation_id"));
            assertEquals("codex", continued.getString("agent")); assertEquals("other-remote-model", continued.getString("model"));
            View fresh = button(h.composer(), "New remote conversation"); assertNotNull(fresh); fresh.performClick();
            h.composer().model.performClick(); menu = ((NativeUi) h.get("ui")).activePopover;
            View claude = description(menu.content, "Claude Remote Model"); assertNotNull(claude); claude.performClick(); menu.dismiss();
            h.send("New task for Claude"); h.io.run();
            JSONObject created = fixture.requests.stream().filter(input -> input.optString("operation").equals("delegate")).reduce((first, last) -> last).orElseThrow();
            assertEquals("", created.getString("conversation_id")); assertEquals("claude", created.getString("agent"));
        }
    }

    @Test public void lateProjectRepliesCannotRestoreTargetsAfterNavigation() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); prepare(h, fixture); open(h, "@Trust"); h.io.run();
            row(h, "Trusted B").performClick(); assertEquals(1, h.io.jobs.size());
            Runnable delayed = h.io.jobs.remove(0);
            ReflectionHelpers.callInstanceMethod(h.activity, "newChat", ReflectionHelpers.ClassParameter.from(String.class, "project-one"));
            delayed.run(); idle();
            assertFalse(((NativeRemoteAgents) h.get("remoteAgents")).targeted());
            assertEquals("", h.composer().input.getText().toString()); assertFalse(h.composer().commands.menu.isShowing());
        }
    }

    @Test public void sendSelectsTheOpenMentionAndRoutesSlashCommandsToTheRemoteAgent() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); prepare(h, fixture); open(h, "@Trust"); h.io.run();
            h.call("sendOrStop"); h.io.run();
            key(h, KeyEvent.KEYCODE_DPAD_DOWN); h.call("sendOrStop"); h.io.run();
            assertTrue(((NativeRemoteAgents) h.get("remoteAgents")).targeted());
            h.composer().input.setText("/review remote changes"); idle();
            assertFalse(h.composer().commands.menu.isShowing()); h.call("sendOrStop"); h.io.run();
            assertEquals("/review remote changes", fixture.requests.stream().filter(input -> input.optString("operation").equals("delegate")).findFirst().orElseThrow().getString("message"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/messages") || call.get(1).endsWith("/commands")));
        }
    }

    @Test public void mentionMatchingNoServerIsSentAsTextWithoutAnMcpField() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); prepare(h, fixture);
            h.composer().input.setText("Ask @nobody"); idle(); h.io.run();
            assertFalse("A mention that matches no server opens no list", h.composer().commands.menu.isShowing());
            h.call("sendOrStop"); h.io.run();
            List<String> request = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/messages")).findFirst().orElseThrow();
            JSONObject input = new JSONObject(request.get(2));
            assertEquals("Ask @nobody", input.getString("message"));
            // Servers that predate MCP selection reject the unknown field.
            assertFalse(input.has("mcp_servers"));
        }
    }

    @Test public void composerOmitsManualMcpSelectionAndMetadataWithOrWithoutLegacyCatalog() throws Exception {
        for (boolean legacyCatalog : new boolean[] {true, false}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); prepare(h, fixture);
            if (legacyCatalog) h.<JSONObject>get("permissionCatalog").put("commands", new JSONArray()
                    .put(json("name", "mcp", "kind", "control", "aliases", new JSONArray().put("mcp-tools")))
                    .put(json("name", "MCP", "kind", "prompt"))
                    .put(json("name", "plan", "kind", "control")));
            h.call("updateComposer");
            open(h, "/");
            assertNotNull(row(h, "Plan mode"));
            assertTrue(h.composer().commands.options.stream().noneMatch(item ->
                    item.title.getText().toString().replaceFirst("^/", "").equalsIgnoreCase("mcp")));
            for (String command : new String[] {"/mcp", "/MCP", "/mcp-tools"}) {
                h.send(command);
                assertFalse(h.composer().commands.clientMenuShowing());
                assertEquals("No matching agent commands", h.<String>get("goalError"));
                assertTrue(h.io.jobs.isEmpty());
            }
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            assertNull(description(h.composer(), "Remove remote agent MCP"));

            String message = "Explain the old /mcp command";
            h.send(message); drain(h);
            List<String> sent = MainActivityGoalTest.ShadowClient.calls.stream()
                    .filter(call -> call.get(1).endsWith("/messages")).findFirst().orElseThrow();
            JSONObject input = new JSONObject(sent.get(2));
            assertEquals(message, input.getString("message"));
            assertFalse(input.has("mcp_servers"));

            h.set("chat", Fixture.chat("chat-one")); h.call("renderChat");
            Object draft = ReflectionHelpers.callInstanceMethod(h.activity, "draft");
            Class<?> type = Class.forName("com.cloudgeek.spool.android.MainActivity$Attachment");
            Object file = ReflectionHelpers.callConstructor(type, ReflectionHelpers.ClassParameter.from(String.class, "note.txt"),
                    ReflectionHelpers.ClassParameter.from(String.class, "text/plain"), ReflectionHelpers.ClassParameter.from(byte[].class, new byte[] {65}));
            List<Object> files = ReflectionHelpers.getField(draft, "files"); files.add(file);
            h.send("Local attachment task"); drain(h);
            List<String> upload = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(0).equals("UPLOAD")).findFirst().orElseThrow();
            JSONObject fields = new JSONObject(upload.get(2)).getJSONObject("fields");
            assertEquals("Local attachment task", fields.getString("message"));
            assertFalse(fields.has("mcp_servers"));

            h.set("chat", Fixture.chat("chat-one")); h.call("renderChat");
            chooseProject(h, "Build project");
            assertNotNull(description(h.composer(), "Remove remote target"));
        }
    }

    @Test public void serverCreatedCallsAppearWithoutSelectingARemoteTargetAndPauseInBackground() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); fixture.task = json("task_id", "mcp-task", "project_id", "project-b", "project_name", "Build project",
                    "conversation_id", "mcp-conversation", "agent", "codex", "status", "completed", "text", "MCP final answer");
            prepare(h, fixture);
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(1500)); drain(h);
            assertNotNull(button(h.composer(), "Agent calls · 1 · Completed"));
            assertFalse(((NativeRemoteAgents) h.get("remoteAgents")).targeted());
            h.set("foreground", false); h.call("updateComposer");
            int count = fixture.requests.size();
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(3)); drain(h);
            assertEquals(count, fixture.requests.size());
        }
    }

    @Test public void localAndFederatedReportsShareControlsButOnlyLocalOpensTheChildChat() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture();
            fixture.localTask = json("task_id", "shared-task", "conversation_id", "local-child", "turn_id", "local-turn",
                    "project_id", "project-one", "project_name", "Project", "agent", "codex", "status", "awaiting_approval",
                    "progress", "Local progress", "truncated", true,
                    "pending_approval", json("id", "local-approval", "title", "Local approval", "fields", new JSONArray()
                            .put(json("name", "confirm", "label", "Confirm local action", "type", "boolean"))));
            fixture.task = json("task_id", "shared-task", "project_id", "project-b", "project_name", "Build project",
                    "conversation_id", "remote-conversation", "agent", "codex", "status", "completed", "text", "Remote final answer");
            h.set("projects", new JSONArray().put(json("id", "project-one", "name", "Project", "can_create", true, "can_upload", true)));
            prepare(h, fixture);
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(1500)); drain(h);
            h.composer().input.setText("@local"); idle(); drain(h);
            assertFalse(h.composer().commands.clientMenuShowing());
            button(h.composer(), "Agent calls · 2 · Approval required").performClick();
            assertNotNull(button(dialog(h).body, "@Trusted B/Build project · Completed"));
            button(dialog(h).body, "Local / Project · Approval required").performClick();
            assertTrue(allText(dialog(h).body).contains("Local progress"));
            assertNotNull(button(dialog(h).body, "Open child chat"));
            assertNotNull(button(dialog(h).body, "Stop response"));
            assertNull(button(dialog(h).body, "Continue conversation"));
            android.widget.CompoundButton confirm = checkbox(dialog(h).body);
            confirm.setChecked(true);
            fixture.localReceipt = new JSONObject(fixture.localTask.toString()).put("status", "running");
            fixture.localReceipt.remove("pending_approval");
            try {
                JSONObject latest = new JSONObject(fixture.localTask.toString());
                fixture.localTask.put("status", "running"); fixture.localTask.remove("pending_approval");
                tick(); h.io.run();
                assertSame(confirm, checkbox(dialog(h).body));
                assertTrue(confirm.isChecked());
                h.io.run();
                assertNull(checkbox(dialog(h).body));
                fixture.localTask = latest;
                latest.getJSONObject("pending_approval").put("id", "replacement-approval").put("title", "Replacement approval");
                tick(); drain(h);
                assertTrue(allText(dialog(h).body).contains("Replacement approval"));
                assertNotSame(confirm, checkbox(dialog(h).body));
                assertFalse(checkbox(dialog(h).body).isChecked());
            } finally { fixture.localReceipt = null; }
            checkbox(dialog(h).body).setChecked(true);
            button(dialog(h).body, "Allow once").performClick(); drain(h);
            assertTrue(allText(dialog(h).body).contains("Completed local answer"));
            assertNull(button(dialog(h).body, "Continue conversation"));
            button(dialog(h).body, "Conversation history").performClick(); drain(h);
            assertTrue(allText(dialog(h).body).contains("Local child transcript"));
            dialog(h).dismiss();
            fixture.localTask.put("status", "running").put("turn_id", "local-stop-turn");
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(1500)); drain(h);
            button(h.composer(), "Agent calls · 2 · Running").performClick();
            button(dialog(h).body, "Local / Project · Running").performClick();
            button(dialog(h).body, "Stop response").performClick(); drain(h);
            assertNotNull(button(h.composer(), "Agent calls · 2 · Stopped"));
            assertTrue(fixture.requests.stream().noneMatch(input -> List.of("delegate", "projects", "agents").contains(input.optString("operation"))));
            for (String operation : List.of("task", "approve", "history", "cancel")) assertTrue(operation,
                    fixture.requests.stream().anyMatch(input -> input.optString("operation").equals(operation) && input.optString("server").equals("local")));
            button(dialog(h).body, "Open child chat").performClick(); drain(h);
            assertEquals("local-child", h.<String>get("chatID"));
            assertTrue(MainActivityGoalTest.ShadowClient.chatSubscriptions.stream().anyMatch(entry -> entry.get(0).equals("local-child")));
            JSONObject child = Fixture.chat("local-child")
                    .put("title", "Delegated child chat").put("origin_kind", "agent_delegation").put("can_edit", false).put("can_stop", true);
            MainActivityGoalTest.ShadowClient.chatListener.onEvent("snapshot", child.toString());
            MainActivityGoalTest.ShadowClient.chatListener.onEvent("metadata", json("id", "local-child", "title", "Renamed child").toString());
            idle();
            assertEquals("local-child", h.<JSONObject>get("chat").optString("id"));
            assertFalse(h.composer().input.isEnabled());
            View files = h.<NativeUi.Header>get("workspaceHeader").filesButton;
            assertEquals(View.VISIBLE, files.getVisibility());
            files.performClick(); drain(h);
            NativeFileBrowser browser = h.get("fileBrowser");
            assertFalse(browser.canUpload.getAsBoolean());
            assertTrue(allText(browser).contains("child-report.md"));
            assertEquals(View.VISIBLE, browser.panelTabs.getVisibility());
            assertEquals(View.VISIBLE, browser.header.workspaceToggle.getVisibility());
            browser.header.workspaceToggle.performClick();
            assertTrue(browser.header.workspaceMenu.isShowing());
            browser.header.workspaceMenu.content.getChildAt(1).performClick(); drain(h);
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().anyMatch(entry -> entry.get(1).startsWith("/api/chats/local-child/files?")
                    && "/work/project".equals(android.net.Uri.parse(entry.get(1)).getQueryParameter("workspace"))));
            browser.selectPanel(true); drain(h);
            assertEquals(View.VISIBLE, browser.gitPanel.getVisibility());
            assertEquals(View.GONE, browser.split.getVisibility());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().anyMatch(entry -> entry.get(1).startsWith("/api/chats/local-child/git")));
            View stage = description(browser.gitPanel, "Stage all");
            assertNotNull(stage);
            assertFalse(stage.isEnabled());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().anyMatch(entry -> entry.get(1).startsWith("/api/chats/local-child/files?")));
        }
    }

    @Test public void successfulRevocationDropsTheOpenDetailAndRejectsLateTaskAndHistory() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture();
            fixture.localTask = json("task_id", "local-task", "conversation_id", "local-child", "project_id", "project-one",
                    "project_name", "Project", "agent", "codex", "status", "running", "progress", "Visible before revocation");
            fixture.task = json("task_id", "remote-task", "conversation_id", "remote-conversation", "project_id", "project-b",
                    "project_name", "Build project", "agent", "codex", "status", "completed");
            prepare(h, fixture);
            tick(); h.io.run();
            assertEquals(1, h.io.jobs.size());
            Runnable lateTask = h.io.jobs.remove(0);
            button(h.composer(), "Agent calls · 2 · Running").performClick();
            button(dialog(h).body, "Local / Project · Running").performClick();
            assertTrue(allText(dialog(h).body).contains("Visible before revocation"));
            fixture.callsUnavailable = true;
            tick(); h.io.run();
            assertTrue(allText(dialog(h).body).contains("Visible before revocation"));
            button(dialog(h).body, "Conversation history").performClick();
            assertEquals(1, h.io.jobs.size());
            Runnable lateHistory = h.io.jobs.remove(0);
            fixture.callsUnavailable = false; fixture.revokeLocal = true;
            tick(); h.io.run();
            assertNotNull(button(h.composer(), "Agent calls · 1 · Completed"));
            assertNotNull(button(dialog(h).body, "@Trusted B/Build project · Completed"));
            assertFalse(allText(dialog(h).body).contains("Local / Project"));
            fixture.localTask.put("progress", "Late revoked task progress");
            lateTask.run(); lateHistory.run(); idle();
            assertFalse(allText(dialog(h).body).contains("Late revoked task progress"));
            assertFalse(allText(dialog(h).body).contains("Local child transcript"));
            int before = fixture.requests.size();
            tick(); drain(h);
            assertFalse(fixture.requests.subList(before, fixture.requests.size()).stream().anyMatch(input ->
                    input.optString("operation").equals("task") && input.optString("server").equals("local")));
            fixture.task = null;
            tick(); drain(h);
            assertNull(dialog(h));
            assertNull(button(h.composer(), "Agent calls · 1 · Completed"));
        }
    }

    private static void tick() { Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(1500)); }

    @Test public void historicalCallsRemainVisibleWithoutTrustAndOfferNoRemoteControls() throws Exception {
        for (String status : new String[] {"completed", "awaiting_approval"}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); fixture.trusted = false; fixture.historyOnly = true;
            fixture.task = json("task_id", "historical-task", "project_id", "project-b", "project_name", "Build project", "conversation_id", "original-conversation",
                    "agent", "codex", "status", status, "text", status.equals("completed") ? "**Historical final answer**" : "",
                    "pending_approval", json("id", "obsolete-approval", "title", "Obsolete approval"));
            prepare(h, fixture);
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(1500)); drain(h);
            String label = status.equals("completed") ? "Completed" : "Approval required";
            View entry = button(h.composer(), "Agent calls · 1 · " + label); assertNotNull(entry); entry.performClick();
            button(dialog(h).body, "@Original PC/Build project · " + label).performClick();
            assertNull(button(dialog(h).body, "Continue conversation")); assertNull(button(dialog(h).body, "Remote history"));
            assertNull(button(dialog(h).body, "Stop response")); assertNull(button(dialog(h).body, "Allow once"));
            assertEquals(status.equals("completed"), button(dialog(h).body, "Use result as context") != null);
            assertTrue(fixture.requests.stream().noneMatch(input -> input.optString("operation").equals("task")));
        }
    }

    private void screenshot(MainActivityGoalTest.Harness h, String name) throws Exception {
        if (android.os.Build.VERSION.SDK_INT != 35) return;
        View root = h.get("root"); NativeMarkwonHistoryTest.layout(root); idle();
        android.graphics.Bitmap image = android.graphics.Bitmap.createBitmap(360, 800, android.graphics.Bitmap.Config.ARGB_8888);
        android.graphics.Canvas canvas = new android.graphics.Canvas(image); root.draw(canvas);
        NativePopupFrame frame = ReflectionHelpers.getField(h.composer().commands.menu, "frame");
        assertTrue(frame.window.width() <= 360);
        frame.measure(View.MeasureSpec.makeMeasureSpec(frame.window.width(), View.MeasureSpec.EXACTLY),
                View.MeasureSpec.makeMeasureSpec(frame.window.height(), View.MeasureSpec.EXACTLY));
        frame.layout(0, 0, frame.window.width(), frame.window.height());
        canvas.save(); canvas.translate(frame.window.left, frame.window.top); frame.draw(canvas); canvas.restore();
        java.io.File directory = new java.io.File(System.getProperty("spool.ui.artifacts"), "remote-agents");
        assertTrue(directory.isDirectory() || directory.mkdirs());
        try (java.io.FileOutputStream output = new java.io.FileOutputStream(new java.io.File(directory, name + ".png"))) {
            assertTrue(image.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, output));
        } finally { image.recycle(); }
    }

    private android.widget.CompoundButton checkbox(View view) {
        if (view instanceof android.widget.CompoundButton) return (android.widget.CompoundButton) view;
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) {
            android.widget.CompoundButton item = checkbox(((ViewGroup) view).getChildAt(i)); if (item != null) return item;
        }
        return null;
    }
    private String allText(View view) {
        StringBuilder text = new StringBuilder(view instanceof TextView ? ((TextView) view).getText() : "");
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) text.append(allText(((ViewGroup) view).getChildAt(i)));
        return text.toString();
    }
}
