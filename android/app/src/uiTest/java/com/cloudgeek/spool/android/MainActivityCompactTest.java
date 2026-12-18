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

/** Exercises operation acceptance, Stop and authoritative history through actual Activity callbacks. */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivityCompactTest {
    private static final String ID = "12345678-1234-4234-8234-123456789abc";
    private JSONObject catalog() throws Exception {
        return new JSONObject().put("backend", "deepseek-harness").put("modes", new JSONArray()).put("commandSource", "native")
                .put("commands", new JSONArray().put(new JSONObject().put("name", "compact").put("kind", "control")
                        .put("scope", "native").put("builtin", true).put("displayName", "Compact context")
                        .put("description", "Compact older conversation history").put("argumentPolicy", "none").put("executionMode", "operation")));
    }
    private JSONObject seed(MainActivityGoalTest.Harness h) throws Exception {
        JSONObject capabilities = new JSONObject().put("commands", true).put("native_skills", true).put("config", true);
        JSONObject chat = h.<JSONObject>get("chat").put("project_id", "project-one").put("backend", "deepseek-harness")
                .put("can_edit", true).put("can_stop", true).put("origin_kind", "user").put("updated_at", 1)
                .put("command_operation", JSONObject.NULL).put("command_results", new JSONArray())
                .put("agent_state", new JSONObject().put("status", "ready").put("connected", true)
                        .put("capabilities", capabilities).put("config_options", new JSONArray()))
                .put("transcript", new JSONObject().put("source", "deepseek-native").put("parts", new JSONArray()))
                .put("native_history", new JSONObject().put("source_id", "native").put("status", "available").put("version", "one"));
        h.set("backend", "deepseek-harness"); h.set("agents", new JSONArray().put(new JSONObject().put("backend", "deepseek-harness")
                .put("enabled", true).put("installed", true).put("capabilities", capabilities)));
        h.set("permissionCatalog", catalog()); h.set("chats", new JSONArray().put(NativeChatState.copy(chat)));
        h.call("render"); Shadows.shadowOf(Looper.getMainLooper()).idle(); return chat;
    }
    private JSONObject operation(String status) throws Exception {
        return new JSONObject().put("id", ID).put("command", "/compact").put("status", status).put("started_at", 1000);
    }
    private JSONObject terminal(JSONObject chat, String status, String confidence) throws Exception {
        return NativeChatState.copy(chat).put("updated_at", 10).put("command_operation", JSONObject.NULL)
                .put("turns", new JSONArray()).put("transcript", new JSONObject().put("source", "deepseek-native").put("parts", new JSONArray()))
                .put("history", new JSONObject().put("has_more", false))
                .put("native_history", new JSONObject().put("source_id", "native").put("status", "available").put("version", "compacted"))
                .put("command_results", new JSONArray().put(new JSONObject().put("id", ID).put("command", "/compact")
                        .put("status", status).put("history_status", confidence).put("message", "")));
    }
    private String response(int status, JSONObject body) {
        try { return new JSONObject().put("status", status).put("body", body.toString()).toString(); }
        catch (Exception error) { throw new AssertionError(error); }
    }
    private Set<String> keys(JSONObject body) {
        java.util.HashSet<String> keys = new java.util.HashSet<>(); body.keys().forEachRemaining(keys::add); return keys;
    }
    private void complete(MainActivityGoalTest.Harness h) {
        Shadows.shadowOf(Looper.getMainLooper()).idle();
        while (!h.io.jobs.isEmpty()) { h.io.jobs.remove(0).run(); Shadows.shadowOf(Looper.getMainLooper()).idle(); }
    }
    private void receive(MainActivityGoalTest.Harness h, String kind, JSONObject value) {
        ReflectionHelpers.callInstanceMethod(h.activity, "receiveChatEvent", ReflectionHelpers.ClassParameter.from(String.class, kind), ReflectionHelpers.ClassParameter.from(JSONObject.class, value));
    }

    @Test public void acceptedHasExactOperationBodyNoTurnAndStopUsesOnlyOperationId() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject initial = seed(h);
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return response(call.get(1).endsWith("/commands") ? 202 : 200, call.get(1).endsWith("/commands")
                        ? new JSONObject().put("message", "Compacting context…").put("operation", operation("running"))
                        : call.get(1).endsWith("/stop") ? NativeChatState.copy(initial).put("command_operation", operation("cancelling")) : catalog()); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            h.send("/compact"); complete(h);
            List<String> command = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/commands")).findFirst().orElseThrow();
            JSONObject body = new JSONObject(command.get(2)); assertEquals(Set.of("command", "execution_mode"), keys(body));
            assertEquals("/compact", body.getString("command")); assertEquals("operation", body.getString("execution_mode"));
            assertEquals(ID, h.<JSONObject>get("chat").getJSONObject("command_operation").getString("id"));
            assertEquals(0, h.<JSONObject>get("chat").getJSONArray("turns").length());
            assertNull(NativeChatState.runningTurn(h.get("chat"))); assertNull(h.get("pendingSend"));
            assertEquals("", h.composer().input.getText().toString());
            assertEquals("Compacting context…", h.composer().commands.notice.text.getText().toString());
            assertFalse(h.<View>get("modelButton").isEnabled());
            h.composer().input.setText("/compact"); h.call("updateComposer");
            assertFalse(ReflectionHelpers.callInstanceMethod(h.activity, "canPrepareDSHCommands"));
            h.call("prepareDSHCommands"); assertTrue(h.io.jobs.isEmpty());
            h.call("sendOrStop"); complete(h);
            List<String> stop = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/stop")).findFirst().orElseThrow();
            JSONObject stopBody = new JSONObject(stop.get(2)); assertEquals(Set.of("operation_id"), keys(stopBody)); assertEquals(ID, stopBody.getString("operation_id"));
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/commands")).count());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/agent") || call.get(1).endsWith("/messages")));
            assertNull(h.get("pendingSend")); assertNull(NativeChatState.runningTurn(h.get("chat")));
            assertFalse(h.<View>get("send").isEnabled());
        }
    }

    @Test public void renamedGoalUsesNativeOperationAndStopWithoutLocalFallback() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject initial = seed(h);
            JSONObject goalCatalog = catalog();
            JSONObject definition = goalCatalog.getJSONArray("commands").getJSONObject(0)
                    .put("name", "native-goal").put("displayName", "Goal").put("argumentPolicy", "goal_control")
                    .put("argumentHint", "[clear|pause]").put("description", "Set or view the goal for a long-running task");
            h.set("permissionCatalog", goalCatalog); h.call("updateComposer");
            JSONObject active = operation("running").put("kind", "goal").put("command", "/native-goal pause");
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return response(call.get(1).endsWith("/commands") ? 202 : 200, call.get(1).endsWith("/commands")
                        ? new JSONObject().put("message", "Accepted").put("operation", active)
                        : call.get(1).endsWith("/stop") ? NativeChatState.copy(initial).put("command_operation",
                                NativeChatState.copy(active).put("status", "cancelling")) : goalCatalog); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            h.send("/native-goal pause"); complete(h);
            assertEquals("", h.composer().input.getText().toString());
            assertEquals("Running goal control…", h.composer().commands.notice.text.getText().toString());
            assertNull(NativeChatState.runningTurn(h.get("chat")));
            List<String> command = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/commands")).findFirst().orElseThrow();
            JSONObject body = new JSONObject(command.get(2));
            assertEquals(Set.of("command", "execution_mode"), keys(body));
            assertEquals("/native-goal pause", body.getString("command"));
            assertEquals("operation", body.getString("execution_mode"));
            h.call("sendOrStop"); complete(h);
            List<String> stop = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/stop")).findFirst().orElseThrow();
            JSONObject stopBody = new JSONObject(stop.get(2));
            assertEquals(Set.of("operation_id"), keys(stopBody)); assertEquals(ID, stopBody.getString("operation_id"));
            JSONObject completed = terminal(initial, "completed", "confirmed");
            completed.getJSONArray("command_results").getJSONObject(0).put("kind", "goal")
                    .put("command", active.getString("command")).put("message", "Goal control completed.");
            receive(h, "snapshot", completed);
            assertTrue(h.<NativeCommandNotice>get("commandResultsView").text.getText().toString().contains("Goal control completed."));
            assertFalse(NativeChatState.hasCommandOperation(h.get("chat")));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/goal") || call.get(1).endsWith("/messages")));
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/commands")).count());
        }
    }

    @Test public void allTerminalSnapshotsAtomicallyReplacePagesAndShowHistoryConfidence() throws Exception {
        for (String status : List.of("completed", "failed", "stopped", "unknown")) for (String confidence : List.of("confirmed", "unverified"))
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                JSONObject chat = seed(h).put("command_operation", operation("running"))
                        .put("turns", new JSONArray("[{id:'old',status:'completed',part_start:0,input_end:1,part_end:1}]"))
                        .put("transcript", new JSONObject().put("source", "deepseek-native").put("parts", new JSONArray().put(new JSONObject().put("text", "Old page"))))
                        .put("history", new JSONObject().put("has_more", true).put("before", "old-page"));
                JSONObject terminal = terminal(chat, status, confidence); receive(h, "snapshot", terminal);
                assertTrue(h.<JSONObject>get("chat").isNull("command_operation"));
                assertEquals(0, h.<JSONObject>get("chat").getJSONArray("turns").length());
                assertEquals(0, h.<JSONObject>get("chat").getJSONObject("transcript").getJSONArray("parts").length());
                assertFalse(h.<JSONObject>get("chat").getJSONObject("history").getBoolean("has_more"));
                assertEquals("compacted", h.<JSONObject>get("chat").getJSONObject("native_history").getString("version"));
                NativeCommandNotice notice = h.get("commandResultsView");
                assertTrue(notice.text.getText().toString().contains(NativeChatState.commandOperationStatusKey(terminal.getJSONArray("command_results").getJSONObject(0))));
                assertEquals(confidence.equals("unverified"), notice.text.getText().toString().contains("Compacted history could not be confirmed."));
                assertFalse(NativeChatState.hasCommandOperation(h.get("chat"))); assertNull(h.get("pendingSend"));
            }
    }

    @Test public void late202CannotOverrideTerminalAndUnknownReceiptOnlyRecoversThroughReads() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject chat = seed(h);
            MainActivityGoalTest.ShadowClient.response = response(202, new JSONObject().put("message", "Compacting context…").put("operation", operation("preparing")));
            h.send("/compact"); h.io.jobs.remove(0).run();
            receive(h, "snapshot", terminal(chat, "completed", "confirmed")); complete(h);
            assertTrue(h.<JSONObject>get("chat").isNull("command_operation"));
            assertEquals("compacted", h.<JSONObject>get("chat").getJSONObject("native_history").getString("version"));
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/commands")).count());
        }
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject chat = seed(h); MainActivityGoalTest.ShadowClient.response = response(503, new JSONObject().put("error", "Receipt lost"));
            h.send("/compact"); complete(h);
            assertTrue(h.<String>get("goalError").contains("may have started")); assertEquals("/compact", h.composer().input.getText().toString());
            assertFalse(h.<View>get("send").isEnabled()); h.call("sendOrStop"); h.call("prepareDSHCommands"); complete(h);
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/commands")).count());
            MainActivityGoalTest.ShadowClient.response = response(200, NativeChatState.copy(chat).put("updated_at", 2).put("command_operation", operation("running")));
            assertFalse(h.refreshIO.jobs.isEmpty());
            while (!h.refreshIO.jobs.isEmpty()) { h.refreshIO.jobs.remove(0).run(); Shadows.shadowOf(Looper.getMainLooper()).idle(); }
            assertTrue(NativeChatState.hasCommandOperation(h.get("chat"))); assertNull(NativeChatState.runningTurn(h.get("chat")));
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/commands")).count());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().anyMatch(call -> call.get(0).equals("GET") && call.get(1).equals("/api/chats/chat-one")));
        }
    }

    @Test public void compactAcceptanceMatchesTrimmedCommandsAndCannotCrossSelection() throws Exception {
        for (String text : List.of(" /compact  ", "　/compact　", "/compact\n"))
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                seed(h); MainActivityGoalTest.ShadowClient.response = response(202, new JSONObject().put("message", "Accepted").put("operation", operation("preparing")));
                h.send(text); complete(h);
                assertEquals(ID, h.<JSONObject>get("chat").getJSONObject("command_operation").getString("id"));
                assertEquals("", h.<String>get("goalError")); assertEquals("", h.composer().input.getText().toString());
            }
        for (String change : List.of("backend", "selection", "chat"))
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                JSONObject initial = seed(h); MainActivityGoalTest.ShadowClient.response = response(202,
                        new JSONObject().put("message", "Late acceptance").put("operation", operation("running")));
                h.send("/compact"); h.io.jobs.remove(0).run();
                if (change.equals("backend")) h.set("backend", "codex");
                else if (change.equals("selection")) h.set("selectionEpoch", h.<Integer>get("selectionEpoch") + 1);
                else { h.set("chatID", "chat-two"); h.set("chat", NativeChatState.copy(initial).put("id", "chat-two")); }
                h.composer().input.setText("New draft"); complete(h);
                assertFalse(NativeChatState.hasCommandOperation(h.get("chat"))); assertEquals("New draft", h.composer().input.getText().toString());
            }
    }

    @Test public void inFlightSnapshotCannotReleaseLostReceiptFenceAndMalformedAcceptanceIsNotATurn() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject chat = seed(h); MainActivityGoalTest.ShadowClient.response = response(503, new JSONObject().put("error", "Receipt lost"));
            h.send("/compact"); receive(h, "snapshot", NativeChatState.copy(chat).put("updated_at", 2)); complete(h);
            assertFalse(h.<View>get("send").isEnabled()); assertTrue(h.<String>get("goalError").contains("may have started"));
            receive(h, "snapshot", NativeChatState.copy(chat).put("updated_at", 3));
            assertTrue(h.<String>get("goalError").contains("may have started")); assertTrue(h.<View>get("send").isEnabled());
            assertEquals("/compact", h.composer().input.getText().toString());
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/commands")).count());
        }
        for (String invalid : List.of("no-operation", "bad-id", "terminal-operation", "wrong-command"))
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                seed(h); JSONObject reply = new JSONObject().put("message", "Accepted"), op = operation("running");
                if (invalid.equals("bad-id")) op.put("id", "not-a-uuid");
                else if (invalid.equals("terminal-operation")) op.put("status", "completed");
                else if (invalid.equals("wrong-command")) op.put("command", "/plan");
                if (!invalid.equals("no-operation")) reply.put("operation", op);
                MainActivityGoalTest.ShadowClient.response = response(202, reply); h.send("/compact"); complete(h);
                assertNull(NativeChatState.commandOperation(h.get("chat"))); assertNull(h.get("pendingSend"));
                assertEquals(0, h.<JSONObject>get("chat").getJSONArray("turns").length()); assertFalse(h.<View>get("send").isEnabled());
                assertEquals("/compact", h.composer().input.getText().toString());
                assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/commands")).count());
            }
    }

    @Test public void operationStopOwnsVisibleButtonWithoutDiscardingVoiceCaptureState() throws Exception {
        for (boolean recording : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject chat = seed(h).put("command_operation", operation("running"));
            h.set("voiceMode", true); h.set("voiceRecording", recording);
            h.composer().input.setText("Keep the voice draft context"); h.call("updateComposer");
            View stop = h.get("send"); assertEquals(View.VISIBLE, stop.getVisibility()); assertTrue(stop.isEnabled());
            assertEquals("Stop response", stop.getContentDescription().toString());
            assertTrue(h.<Boolean>get("voiceMode")); assertEquals(recording, h.<Boolean>get("voiceRecording"));
            MainActivityGoalTest.ShadowClient.response = response(200, NativeChatState.copy(chat).put("command_operation", operation("cancelling")));
            assertTrue(stop.performClick()); complete(h);
            List<String> request = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(0).equals("POST")).findFirst().orElseThrow();
            assertEquals("/api/chats/chat-one/stop", request.get(1));
            JSONObject body = new JSONObject(request.get(2)); assertEquals(Set.of("operation_id"), keys(body)); assertEquals(ID, body.getString("operation_id"));
            assertTrue(h.<Boolean>get("voiceMode")); assertEquals(recording, h.<Boolean>get("voiceRecording"));
            assertEquals("Keep the voice draft context", h.composer().input.getText().toString());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(0).equals("UPLOAD") || call.get(1).endsWith("/messages") || call.get(1).endsWith("/commands")));
        }
    }

    @Test public void metadataRestoresOperationWithoutPrepareAndDefersVersionUntilSnapshot() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject chat = seed(h);
            receive(h, "metadata", NativeChatState.copy(chat).put("updated_at", 2).put("command_operation", operation("preparing")));
            h.composer().input.requestFocus(); h.composer().input.setText("/"); h.call("updateComposer"); complete(h);
            assertTrue(NativeChatState.hasCommandOperation(h.get("chat"))); assertNull(NativeChatState.runningTurn(h.get("chat")));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(0).equals("POST")));
            JSONObject terminal = terminal(chat, "unknown", "unverified"); receive(h, "metadata", terminal);
            assertEquals("one", h.<JSONObject>get("chat").getJSONObject("native_history").getString("version"));
            MainActivityGoalTest.ShadowClient.response = response(200, terminal); h.refreshIO.run();
            assertEquals("compacted", h.<JSONObject>get("chat").getJSONObject("native_history").getString("version"));
            assertTrue(h.<JSONObject>get("chat").isNull("command_operation"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(0).equals("POST")));
        }
    }

    @Test public void producerCanRenameOrDisableOperationWithoutHidingCompactSkills() throws Exception {
        for (String mode : List.of("renamed", "disabled", "alias")) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject chat = seed(h), value = catalog();
            JSONArray commands = new JSONArray();
            if (!mode.equals("disabled")) commands.put(NativeChatState.copy(value.getJSONArray("commands").getJSONObject(0)).put("name", "shrink"));
            JSONObject skill = new JSONObject().put("name", mode.equals("alias") ? "inspect" : "compact")
                    .put("kind", "skill").put("scope", "native").put("description", "A native skill");
            if (mode.equals("alias")) skill.put("aliases", new JSONArray().put("compact"));
            value.put("commands", commands.put(skill));
            h.call("invalidatePermissions"); h.call("ensurePermissions");
            MainActivityGoalTest.ShadowClient.response = response(200, value); h.io.run();
            assertFalse(h.<Boolean>get("permissionFailed"));
            JSONArray available = ReflectionHelpers.callInstanceMethod(h.activity, "agentCommands");
            NativeSlashCommand selected = NativeSlashCommand.find(NativeSlashCommand.catalog(available, true), "compact");
            assertNotNull(selected); assertTrue(selected.skill()); assertFalse(selected.operation());
            if (!mode.equals("disabled")) assertTrue(NativeSlashCommand.find(NativeSlashCommand.catalog(available, true), "shrink").operation());
            MainActivityGoalTest.ShadowClient.response = response(200, chat);
            h.send("/compact skill arguments"); complete(h);
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().anyMatch(call -> call.get(1).endsWith("/messages")));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/commands") || call.get(1).endsWith("/agent")));
        }
    }

    @Test public void unknownSubmissionCannotBeAcknowledgedByAnotherClientsSameCommand() throws Exception {
        for (String event : List.of("operation", "results")) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject initial = NativeChatState.copy(seed(h));
            MainActivityGoalTest.ShadowClient.responder = call -> call.get(1).endsWith("/commands")
                    ? response(503, NativeChatState.put(new JSONObject(), "error", "Receipt lost")) : response(200, uncheckedCatalog());
            h.send("/compact");
            JSONObject foreign = NativeChatState.copy(initial).put("updated_at", 2);
            JSONObject other = operation("running").put("id", "22345678-1234-4234-8234-123456789abc");
            if (event.equals("operation")) foreign.put("command_operation", other);
            else foreign.put("command_results", new JSONArray().put(new JSONObject().put("id", other.getString("id"))
                    .put("command", "/compact").put("status", "completed").put("history_status", "confirmed").put("message", "")));
            receive(h, "snapshot", foreign); complete(h);
            assertEquals("/compact", h.composer().input.getText().toString());
            assertTrue(h.<String>get("goalError").contains("may have started"));
            assertFalse(h.<Set<String>>get("uncertainCompactRequests").isEmpty());
            receive(h, "metadata", NativeChatState.copy(initial).put("updated_at", 3));
            assertFalse(h.<Set<String>>get("uncertainCompactRequests").isEmpty());
            receive(h, "snapshot", NativeChatState.copy(initial).put("updated_at", 4));
            assertTrue(h.<Set<String>>get("uncertainCompactRequests").isEmpty());
            assertEquals("/compact", h.composer().input.getText().toString());
            assertTrue(h.<String>get("goalError").contains("may have started"));
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/commands")).count());
        }
    }

    private JSONObject uncheckedCatalog() {
        try { return catalog(); } catch (Exception error) { throw new AssertionError(error); }
    }

    @Test public void http408RetainsUnknownFenceWhileDefinitiveRejectionsDoNot() throws Exception {
        for (int status : new int[] {408, 503, 400, 409}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h); MainActivityGoalTest.ShadowClient.response = response(status, new JSONObject().put("error", "Request rejected"));
            h.send("/compact"); complete(h);
            boolean unknown = status == 408 || status == 503;
            assertEquals(unknown, !h.<Set<String>>get("uncertainCompactRequests").isEmpty());
            assertEquals(unknown, h.<String>get("goalError").contains("may have started"));
            assertEquals("/compact", h.composer().input.getText().toString());
            assertEquals(!unknown, h.<View>get("send").isEnabled());
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/commands")).count());
        }
    }

    @Test public void onlyExplicitIdleFullSnapshotsReleaseUnknownFenceWithoutClearingDraft() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject initial = NativeChatState.copy(seed(h)); MainActivityGoalTest.ShadowClient.response = response(408, new JSONObject().put("error", "Timed out"));
            h.send("/compact"); complete(h);
            JSONObject missing = NativeChatState.copy(initial).put("updated_at", 2); missing.remove("command_operation");
            receive(h, "snapshot", missing);
            assertFalse(h.<Set<String>>get("uncertainCompactRequests").isEmpty());
            JSONObject running = NativeChatState.copy(initial).put("updated_at", 3).put("status", "running")
                    .put("turns", new JSONArray().put(new JSONObject().put("id", "remote-turn").put("status", "running")));
            receive(h, "snapshot", running);
            assertFalse(h.<Set<String>>get("uncertainCompactRequests").isEmpty());
            JSONObject idle = NativeChatState.copy(initial).put("updated_at", 4)
                    .put("turns", new JSONArray().put(new JSONObject().put("id", "remote-turn").put("status", "completed")));
            MainActivityGoalTest.ShadowClient.response = response(200, catalog());
            receive(h, "snapshot", idle); complete(h);
            assertTrue(h.<Set<String>>get("uncertainCompactRequests").isEmpty());
            assertEquals("/compact", h.composer().input.getText().toString());
            assertTrue(h.<String>get("goalError").contains("may have started"));
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/commands")).count());
        }
    }

    @Test public void successorHistorySnapshotsEndWaitingAndFailedReadbacksRetryWithoutPosts() throws Exception {
        for (boolean sourceChanged : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject initial = NativeChatState.copy(seed(h)); h.composer().input.setText("Keep this draft");
            JSONObject announced = NativeChatState.copy(initial).put("updated_at", 2);
            announced.getJSONObject("native_history").put(sourceChanged ? "source_id" : "version", "announced");
            receive(h, "metadata", announced);
            assertFalse(h.<java.util.Map<?, ?>>get("pendingCompactHistorySnapshots").isEmpty());
            receive(h, "snapshot", initial);
            assertFalse(h.<java.util.Map<?, ?>>get("pendingCompactHistorySnapshots").isEmpty());
            h.<NativeChatRefresh<JSONObject>>get("chatRefresh").stop(); h.refreshIO.jobs.clear(); h.call("updateChatRefresh");
            MainActivityGoalTest.ShadowClient.response = response(503, new JSONObject().put("error", "History read failed")); h.refreshIO.run();
            assertFalse(h.<java.util.Map<?, ?>>get("pendingCompactHistorySnapshots").isEmpty());
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(1));
            assertFalse(h.refreshIO.jobs.isEmpty());
            JSONObject successor = NativeChatState.copy(initial).put("updated_at", 3);
            successor.getJSONObject("native_history").put(sourceChanged ? "source_id" : "version", "successor");
            MainActivityGoalTest.ShadowClient.response = response(200, successor);
            while (!h.refreshIO.jobs.isEmpty()) { h.refreshIO.jobs.remove(0).run(); Shadows.shadowOf(Looper.getMainLooper()).idle(); }
            assertTrue(h.<java.util.Map<?, ?>>get("pendingCompactHistorySnapshots").isEmpty());
            assertEquals("successor", h.<JSONObject>get("chat").getJSONObject("native_history").getString(sourceChanged ? "source_id" : "version"));
            assertEquals("Keep this draft", h.composer().input.getText().toString());
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(2)); assertTrue(h.refreshIO.jobs.isEmpty());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call -> call.get(0).equals("GET")));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).equals("/api/chats/chat-one")).count() >= 2);
        }
    }

    @Test public void everyOperationTerminalInvalidatesCatalogAndReloadsOnlyReadOnlyCommands() throws Exception {
        for (String status : List.of("completed", "failed", "stopped", "unknown")) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject initial = NativeChatState.copy(seed(h)); h.<JSONObject>get("chat").put("command_operation", operation("running"));
            JSONObject freshCatalog = catalog(); freshCatalog.getJSONArray("commands").getJSONObject(0).put("name", "shrink");
            MainActivityGoalTest.ShadowClient.response = response(200, freshCatalog);
            JSONObject done = terminal(initial, status, "confirmed");
            receive(h, status.equals("completed") || status.equals("stopped") ? "snapshot" : "metadata", done);
            assertTrue(h.<Boolean>get("permissionLoading")); assertNull(h.get("permissionCatalog")); complete(h);
            assertEquals("shrink", h.<JSONObject>get("permissionCatalog").getJSONArray("commands").getJSONObject(0).getString("name"));
            long reads = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).startsWith("/api/permissions?")).count();
            assertEquals(1, reads);
            receive(h, "snapshot", done.put("updated_at", 11)); complete(h);
            assertEquals(reads, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).startsWith("/api/permissions?")).count());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call -> call.get(0).equals("GET")));
        }
    }

    @Test public void terminalNoticesLocalizeFixedServerMessagesOnceAndPreserveNativeDetails() throws Exception {
        for (String language : List.of("en", "zh-CN", "ja")) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h); h.set("language", language); h.call("render");
            NativeUi ui = h.get("ui");
            for (String status : List.of("completed", "failed", "stopped", "unknown")) for (String confidence : List.of("confirmed", "unverified")) {
                JSONObject result = terminal(h.get("chat"), status, confidence).getJSONArray("command_results").getJSONObject(0);
                String fixed = status.equals("failed") ? "Context compaction failed; the native history may have changed."
                        : status.equals("unknown") ? "Context compaction result is unknown; the native history may have changed."
                        : NativeChatState.commandOperationStatusKey(result);
                result.put("message", fixed + "\nNative detail remains unchanged");
                h.<JSONObject>get("chat").put("command_results", new JSONArray().put(result)); h.call("updateComposer");
                String expected = "/compact\n" + ui.t(NativeChatState.commandOperationStatusKey(result))
                        + (confidence.equals("unverified") ? "\n" + ui.t("Compacted history could not be confirmed. Reload this chat to check its native history.") : "")
                        + "\nNative detail remains unchanged";
                NativeCommandNotice notice = h.get("commandResultsView"); assertEquals(expected, notice.text.getText().toString());
                assertEquals(fixed + "\nNative detail remains unchanged", result.getString("message"));
            }
        }
    }

    @Test public void argumentsAndUnknownCatalogModesFailClosedBeforeAnyPost() throws Exception {
        for (String command : List.of("/compact text", "/compact\ntext", "/compact　text"))
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                seed(h); h.send(command); assertEquals("This command does not accept arguments.", h.<String>get("goalError"));
                assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            }
        for (String mode : List.of("short", "immediate", "", "unknown"))
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                seed(h); JSONObject bad = catalog(); bad.getJSONArray("commands").getJSONObject(0).put("executionMode", mode);
                h.set("permissionCatalog", bad); h.send("/compact");
                assertEquals("This command's execution mode is unsupported.", h.<String>get("goalError"));
                assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
                h.call("invalidatePermissions"); h.call("ensurePermissions"); MainActivityGoalTest.ShadowClient.response = response(200, bad); h.io.run();
                assertTrue(h.<Boolean>get("permissionFailed")); assertNull(h.get("permissionCatalog"));
            }
    }
}
