package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.os.Looper;
import android.view.View;
import android.widget.TextView;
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
public class MainActivityDSHCommandsTest {
    private JSONObject catalog() throws Exception {
        return new JSONObject("{backend:'deepseek-harness',modes:[],commandSource:'native',commands:[{name:'plan',kind:'control',scope:'native',description:'Toggle native plan mode',builtin:true,argumentHint:'[off]'},{name:'inspect-project',displayName:'Inspect project',kind:'skill',scope:'native',description:'Inspect project health',builtin:false}]}");
    }
    private JSONObject seed(MainActivityGoalTest.Harness h, boolean prepared) throws Exception {
        JSONObject caps = new JSONObject().put("commands", true).put("native_skills", true).put("media", true).put("config", true);
        JSONObject chat = h.<JSONObject>get("chat").put("project_id", "project-one").put("backend", "deepseek-harness")
                .put("can_edit", true).put("origin_kind", "user").put("model", "dynamic-model").put("reasoning_effort", "dynamic-effort")
                .put("permission_mode", "dynamic-permission").put("agent_state", new JSONObject().put("status", prepared ? "ready" : "not_prepared")
                        .put("connected", prepared).put("capabilities", caps).put("config_options", dynamicConfig()));
        if (prepared) chat.put("native_history", new JSONObject().put("source_id", "native").put("status", "available").put("version", "one"));
        h.set("backend", "deepseek-harness"); h.set("agents", new JSONArray().put(new JSONObject().put("backend", "deepseek-harness")
                .put("enabled", true).put("installed", true).put("capabilities", caps).put("catalog", new JSONObject().put("commands", catalog().getJSONArray("commands")))));
        h.set("chats", new JSONArray().put(NativeChatState.copy(chat))); h.set("permissionCatalog", prepared ? catalog() : catalog().put("commands", new JSONArray()));
        h.set("model", "dynamic-model"); h.set("effort", "dynamic-effort"); h.set("permission", "dynamic-permission");
        h.call("render"); Shadows.shadowOf(Looper.getMainLooper()).idle(); return chat;
    }
    private JSONArray dynamicConfig() throws Exception {
        return new JSONArray("[{id:'model',category:'model',type:'select',current_value:'dynamic-model',options:[{value:'dynamic-model',name:'Selected DSH model'}]},{id:'effort',category:'thought_level',type:'select',current_value:'dynamic-effort',options:[{value:'dynamic-effort',name:'Deliberate thinking'}]},{id:'mode',category:'permission',type:'select',current_value:'dynamic-permission',options:[{value:'dynamic-permission',name:'Custom preset'}]}]");
    }
    private void assertDynamicConfigUnchanged(MainActivityGoalTest.Harness h, JSONObject chat) throws Exception {
        // 动态配置来自真实 schema；兼容字段不能重新变成发送选项。
        assertEquals("", h.<String>get("model")); assertEquals("", h.<String>get("effort")); assertEquals("", h.<String>get("permission"));
        assertEquals(dynamicConfig().toString(), chat.getJSONObject("agent_state").getJSONArray("config_options").toString());
        assertEquals("Selected DSH model · Deliberate thinking", h.<NativeUi.ChoiceButton>get("modelButton").label.getText().toString());
        assertEquals("Custom preset", h.<NativeUi.ChoiceButton>get("permissionButton").label.getText().toString());
        assertEquals("dynamic-model", chat.getString("model")); assertEquals("dynamic-effort", chat.getString("reasoning_effort")); assertEquals("dynamic-permission", chat.getString("permission_mode"));
    }
    private String response(int status, JSONObject body) {
        try { return new JSONObject().put("status", status).put("body", body.toString()).toString(); }
        catch (Exception error) { throw new AssertionError(error); }
    }
    private Set<String> keys(JSONObject body) { java.util.HashSet<String> keys = new java.util.HashSet<>(); body.keys().forEachRemaining(keys::add); return keys; }
    private void complete(MainActivityGoalTest.Harness h) {
        Shadows.shadowOf(Looper.getMainLooper()).idle();
        while (!h.io.jobs.isEmpty()) { h.io.jobs.remove(0).run(); Shadows.shadowOf(Looper.getMainLooper()).idle(); }
    }
    private void directory(MainActivityGoalTest.Harness h) { h.call("invalidatePermissions"); h.call("ensurePermissions"); }
    private List<NativeSlashCommandMenu> options(MainActivityGoalTest.Harness h) {
        return h.composer().commands.options.stream().filter(row -> !row.title.getText().toString().equals("Wiki")).toList();
    }
    private void receive(MainActivityGoalTest.Harness h, String kind, JSONObject value) {
        ReflectionHelpers.callInstanceMethod(h.activity, "receiveChatEvent", ReflectionHelpers.ClassParameter.from(String.class, kind), ReflectionHelpers.ClassParameter.from(JSONObject.class, value));
    }

    private JSONObject permissionCatalog() throws Exception {
        JSONObject value = catalog();
        value.getJSONArray("commands").put(new JSONObject().put("name", "permission").put("kind", "control")
                .put("scope", "native").put("builtin", true).put("argumentPolicy", "optional_token")
                .put("description", "Switch the permission preset (sandbox mode + approval policy)"));
        return value;
    }
    private JSONObject permissionSnapshot(JSONObject source, int revision, String preset, String label) throws Exception {
        JSONArray config = dynamicConfig();
        config.getJSONObject(2).put("current_value", preset).put("options", new JSONArray().put(
                new JSONObject().put("value", preset).put("name", label)));
        return NativeChatState.copy(source).put("updated_at", revision).put("permission_mode", preset)
                .put("agent_state", NativeChatState.copy(source.getJSONObject("agent_state")).put("config_options", config));
    }

    @Test public void menuUsesNativeSkillsGroupingAndNeverOpensLibrary() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, true); h.composer().input.requestFocus(); h.composer().input.setText("/"); h.call("updateComposer");
            assertTrue(h.composer().commands.menu.isShowing()); assertEquals(2, options(h).size());
            assertEquals("Plan mode", options(h).get(0).title.getText().toString());
            NativeSlashCommandMenu skill = options(h).get(1); assertEquals("Inspect project", skill.title.getText().toString());
            assertEquals("Inspect project health", skill.detail.getText().toString()); assertEquals("Native", skill.source.getText().toString());
            assertTrue(skill.getContentDescription().toString().contains("/inspect-project"));
            boolean group = false;
            for (int i = 0; i < h.composer().commands.menu.content.getChildCount(); i++) {
                View view = h.composer().commands.menu.content.getChildAt(i);
                if (view instanceof TextView && "Skills".contentEquals(((TextView) view).getText())) group = true;
            }
            assertTrue(group); assertNull(h.composer().commands.libraryStatus); assertFalse(h.composer().commands.libraryMenuShowing());
            skill.performClick(); assertEquals("/inspect-project ", h.composer().input.getText().toString());
            assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }

    @Test public void reservedNativeSkillsDoNotStealSpoolOrPlanCommands() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, true); JSONArray commands = new JSONArray().put(catalog().getJSONArray("commands").getJSONObject(0));
            for (String name : List.of("wiki", "mcp", "mcps", "goal", "plan")) {
                commands.put(new JSONObject().put("name", name).put("kind", "skill").put("scope", "native").put("description", "Reserved Skill"));
                commands.put(new JSONObject().put("name", "inspect-" + name).put("kind", "skill").put("scope", "native").put("description", "Reserved alias").put("aliases", new JSONArray().put(name)));
            }
            h.set("permissionCatalog", catalog().put("commands", commands)); h.call("updateComposer");
            JSONArray available = ReflectionHelpers.callInstanceMethod(h.activity, "nativeAgentCommands"); assertEquals(1, available.length()); assertEquals("control", available.getJSONObject(0).getString("kind"));
            h.composer().input.setText("/goal"); h.call("updateComposer"); assertEquals(View.GONE, h.composer().commands.hint.getVisibility());
            assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }

    @Test public void catalogGetIsNativeReadOnlyAndDoesNotOverwriteDynamicPermission() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject chat = seed(h, true); directory(h); MainActivityGoalTest.ShadowClient.response = response(200, catalog()); h.io.run();
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size()); List<String> call = MainActivityGoalTest.ShadowClient.calls.get(0);
            assertEquals("GET", call.get(0)); assertEquals("/api/permissions?project_id=project-one&backend=deepseek-harness&chat_id=chat-one", call.get(1));
            assertEquals("", call.get(2)); assertFalse(h.<Boolean>get("permissionFailed")); assertDynamicConfigUnchanged(h, chat);
            h.call("ensurePermissions"); h.call("updateComposer"); assertTrue(h.io.jobs.isEmpty());
        }
    }

    @Test public void returningToBusyChatDefersDirectoryOnOlderServersUntilIdleAndKeepsConfirmedPermissions() throws Exception {
        for (boolean cached : new boolean[] {false, true}) for (String busy : List.of("status", "turn", "queue", "approval", "operation"))
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                JSONObject chat = seed(h, true);
                if (busy.equals("status")) chat.put("status", "running");
                if (busy.equals("turn")) chat.put("turns", new JSONArray().put(new JSONObject().put("id", "turn").put("status", "running")));
                if (busy.equals("queue")) chat.put("queued_messages", new JSONArray().put(new JSONObject().put("id", "queued")));
                if (busy.equals("approval")) chat.getJSONObject("agent_state").put("pending_approval", new JSONObject().put("id", "approval"));
                if (busy.equals("operation")) chat.put("command_operation", new JSONObject().put("id", "11111111-1111-4111-8111-111111111111")
                        .put("command", "/goal").put("status", "running").put("started_at", 1));
                JSONObject cachedCatalog = h.get("permissionCatalog");
                if (cached) h.call("ensurePermissions"); else directory(h);
                assertTrue(busy, h.io.jobs.isEmpty()); assertFalse(h.<Boolean>get("permissionLoading"));
                assertFalse(h.<Boolean>get("permissionFailed")); assertDynamicConfigUnchanged(h, chat);
                if (cached) assertSame(cachedCatalog, h.get("permissionCatalog"));
                JSONObject idle = NativeChatState.copy(chat).put("updated_at", chat.optDouble("updated_at", 0) + 1)
                        .put("status", "ready").put("turns", new JSONArray()).put("queued_messages", new JSONArray());
                if (busy.equals("turn")) idle.put("turns", new JSONArray().put(new JSONObject().put("id", "turn").put("status", "completed")));
                idle.put("command_operation", JSONObject.NULL); idle.getJSONObject("agent_state").remove("pending_approval");
                receive(h, "snapshot", idle);
                MainActivityGoalTest.ShadowClient.response = response(200, catalog()); complete(h);
                List<List<String>> reads = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).startsWith("/api/permissions?")).toList();
                assertEquals(busy + " cached=" + cached, 1, reads.size()); assertEquals("GET", reads.get(0).get(0));
                assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/agent")
                        || call.get(1).endsWith("/messages") || call.get(1).endsWith("/commands")));
                assertFalse(h.<Boolean>get("permissionFailed")); assertDynamicConfigUnchanged(h, chat);
            }
    }

    @Test public void busyChatReadsDirectoryWhenServerSupportsConcurrentCatalogs() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject chat = seed(h, true);
            chat.put("status", "running").getJSONObject("agent_state").getJSONObject("capabilities").put("command_catalog_while_busy", true);
            directory(h);
            assertTrue(h.<Boolean>get("permissionLoading"));
            MainActivityGoalTest.ShadowClient.response = response(200, catalog()); complete(h);
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
            assertEquals("GET", MainActivityGoalTest.ShadowClient.calls.get(0).get(0));
            assertFalse(h.<Boolean>get("permissionFailed")); assertDynamicConfigUnchanged(h, chat);
        }
    }

    @Test public void staleBusyChatDoesNotBlockNewDraftDirectoryReadAndSuspendRefreshesComposer() throws Exception {
        // Stale busy chat object must not pause a new draft's Library directory read.
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject busy = seed(h, true).put("status", "running");
            h.set("agents", new JSONArray().put(new JSONObject()
                    .put("backend", "deepseek-harness").put("enabled", true).put("installed", true)
                    .put("capabilities", new JSONObject().put("config", true).put("config_catalog", true).put("commands", true).put("native_skills", true).put("library_mcp", true))));
            h.set("chat", busy);
            h.set("chatID", "");
            h.set("permissionCatalog", null);
            assertTrue(ReflectionHelpers.callInstanceMethod(h.activity, "canReadPermissions"));
        }

        // Suspending an in-flight read when a busy snapshot arrives clears the loading state and refreshes the slash menu.
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject chat = seed(h, true);
            directory(h);
            h.composer().input.requestFocus(); h.composer().input.setText("/"); h.composer().input.setSelection(1);
            assertTrue(h.<Boolean>get("permissionLoading"));
            JSONObject running = NativeChatState.copy(chat).put("updated_at", chat.optDouble("updated_at", 0) + 1).put("status", "running");
            receive(h, "snapshot", running);
            assertFalse(h.<Boolean>get("permissionLoading"));
            assertFalse(h.<Boolean>get("permissionFailed"));
        }
    }

    @Test public void localQueueDeleteToIdleTriggersDeferredReadAndConcurrentQueueEmptySkipsRedundantRead() throws Exception {
        // Older server: deleting the last queued message via local queueAction triggers the deferred directory read.
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject chat = seed(h, true);
            chat.put("queued_messages", new JSONArray().put(new JSONObject().put("id", "queued-1").put("message", "later")));
            directory(h);
            assertTrue(h.io.jobs.isEmpty());
            JSONObject idle = NativeChatState.copy(chat).put("updated_at", chat.optDouble("updated_at", 0) + 1)
                    .put("queued_messages", new JSONArray());
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try {
                    if (call.get(1).endsWith("/queue")) return response(200, idle);
                    if (call.get(1).startsWith("/api/permissions?")) return response(200, catalog());
                    return response(404, new JSONObject().put("error", "unexpected"));
                } catch (Exception error) { throw new AssertionError(error); }
            };
            ReflectionHelpers.callInstanceMethod(h.activity, "queueAction",
                    ReflectionHelpers.ClassParameter.from(String.class, "queued-1"),
                    ReflectionHelpers.ClassParameter.from(String.class, "delete"),
                    ReflectionHelpers.ClassParameter.from(String.class, ""));
            complete(h);
            List<List<String>> reads = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).startsWith("/api/permissions?")).toList();
            assertEquals(1, reads.size());
            assertNotNull(h.get("permissionCatalog"));
        }

        // Concurrent server: draining a queue without a completed turn keeps the cached catalog without an extra GET.
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject chat = seed(h, true);
            chat.getJSONObject("agent_state").getJSONObject("capabilities").put("command_catalog_while_busy", true);
            chat.put("queued_messages", new JSONArray().put(new JSONObject().put("id", "queued-1").put("message", "later")));
            JSONObject cachedCatalog = h.get("permissionCatalog");
            JSONObject idle = NativeChatState.copy(chat).put("updated_at", chat.optDouble("updated_at", 0) + 1)
                    .put("queued_messages", new JSONArray());
            receive(h, "snapshot", idle);
            assertTrue(h.io.jobs.isEmpty());
            assertSame(cachedCatalog, h.get("permissionCatalog"));
        }

        // Older server: refreshing from busy -> idle keeps the previous catalog while loading to avoid flicker.
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject chat = seed(h, true).put("status", "running");
            JSONObject cachedCatalog = h.get("permissionCatalog");
            JSONObject idle = NativeChatState.copy(chat).put("updated_at", chat.optDouble("updated_at", 0) + 1).put("status", "ready");
            receive(h, "snapshot", idle);
            assertTrue(h.<Boolean>get("permissionLoading"));
            assertSame(cachedCatalog, h.get("permissionCatalog"));
            MainActivityGoalTest.ShadowClient.response = response(200, catalog()); complete(h);
            assertFalse(h.<Boolean>get("permissionLoading"));
            assertNotNull(h.get("permissionCatalog"));
        }
    }

    @Test public void catalogFailureRetryReloadsOnlyGetAndDoesNotReplayPreparation() throws Exception {
        for (boolean prepareFirst : new boolean[] {false, true}) for (int status : new int[] {403, 503})
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                JSONObject source = seed(h, !prepareFirst), prepared = preparedChat(source);
                MainActivityGoalTest.ShadowClient.responder = call -> {
                    try { return call.get(1).startsWith("/api/permissions?")
                            ? response(status, new JSONObject().put("error", "Catalog unavailable"))
                            : response(200, call.get(1).endsWith("/agent") ? prepared.getJSONObject("agent_state") : prepared); }
                    catch (Exception error) { throw new AssertionError(error); }
                };
                if (!prepareFirst) directory(h);
                h.composer().input.requestFocus(); h.composer().input.setText("/"); h.composer().input.setSelection(0, 1);
                h.call("updateComposer"); complete(h);
                assertTrue(h.<Boolean>get("permissionFailed")); assertNotNull(h.composer().commands.prepareRow);
                assertTrue(h.composer().commands.prepareRow.isEnabled()); assertTrue(options(h).isEmpty());
                assertEquals(prepareFirst ? 1 : 0, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/agent")).count());
                int failedCalls = MainActivityGoalTest.ShadowClient.calls.size();
                MainActivityGoalTest.ShadowClient.responder = call -> {
                    try { return response(200, catalog()); }
                    catch (Exception error) { throw new AssertionError(error); }
                };
                h.composer().commands.prepareRow.performClick();
                assertTrue(h.<Boolean>get("permissionLoading")); assertNull(h.composer().commands.prepareRow);
                assertEquals(1, h.io.jobs.size()); complete(h);
                assertFalse(h.<Boolean>get("permissionFailed")); assertNull(h.composer().commands.prepareRow);
                assertEquals(2, options(h).size()); assertEquals(failedCalls + 1, MainActivityGoalTest.ShadowClient.calls.size());
                List<String> retried = MainActivityGoalTest.ShadowClient.calls.get(failedCalls);
                assertEquals("GET", retried.get(0)); assertTrue(retried.get(1).startsWith("/api/permissions?"));
                assertEquals("/", h.composer().input.getText().toString()); assertEquals(0, h.composer().input.getSelectionStart());
                assertEquals(1, h.composer().input.getSelectionEnd()); assertTrue(h.composer().input.hasFocus());
                Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(5)); complete(h);
                assertEquals(2, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).startsWith("/api/permissions?")).count());
                assertEquals(prepareFirst ? 1 : 0, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/agent")).count());
                assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/messages") || call.get(1).endsWith("/commands")));
            }
    }

    @Test public void transientNativeLeaseBusyAutomaticallyRecoversOnlyTheDirectoryGet() throws Exception {
        for (boolean succeeds : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.<JSONObject>get("user").put("source_server_id", "fixture-home");
            seed(h, true); directory(h);
            MainActivityGoalTest.ShadowClient.response = response(409, new JSONObject().put("error", "Native session busy").put("code", "dsh_session_busy"));
            h.io.run(); assertTrue(h.<Boolean>get("permissionFailed")); assertNotNull(h.get("permissionRetry"));
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(1)); h.io.run();
            assertEquals(2, MainActivityGoalTest.ShadowClient.reads.size());
            if (succeeds) MainActivityGoalTest.ShadowClient.response = response(200, catalog());
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(3)); h.io.run();
            assertEquals(3, MainActivityGoalTest.ShadowClient.reads.size());
            assertEquals(!succeeds, h.<Boolean>get("permissionFailed"));
            assertEquals(succeeds, h.get("permissionCatalog") != null);
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(10));
            assertTrue(h.io.jobs.isEmpty()); assertNull(h.get("permissionRetry"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call -> call.get(0).equals("GET") && call.get(1).startsWith("/api/permissions?")));
        }
    }

    private MainActivityGoalTest.Queue watchHealthChecks(MainActivityGoalTest.Harness h) {
        MainActivityGoalTest.Queue checks = new MainActivityGoalTest.Queue();
        android.os.Handler main = new android.os.Handler(Looper.getMainLooper());
        ConnectionRecovery recovery = new ConnectionRecovery(checks, new ConnectionRecovery.Scheduler() {
            public void post(Runnable task) { main.post(task); }
            public void postDelayed(Runnable task, long millis) { main.postDelayed(task, millis); }
            public void remove(Runnable task) { main.removeCallbacks(task); }
            public long now() { return android.os.SystemClock.uptimeMillis(); }
        });
        h.<ConnectionRecovery>get("recovery").stop(); h.set("recovery", recovery);
        recovery.setActive(true);
        recovery.start(new ConnectionRecovery.Source() {
            public boolean online() { return true; }
            public ConnectionRecovery.Snapshot check() { return new ConnectionRecovery.Snapshot("Running", "Verified", "", "", ""); }
            public void refreshNetwork() { fail("目录错误不能触发网络恢复"); }
            public void reconnect() { fail("目录错误不能触发重新连接"); }
            public void login() { fail("目录错误不能触发登录"); }
        }, (value, available) -> {});
        checks.run();
        return checks;
    }

    @Test public void malformedJsonAndDeterministicDirectoryErrorsKeepExplicitRetryWithoutHealthChecks() throws Exception {
        for (String scenario : List.of("malformed-json", "invalid-catalog", "invalid-502", "invalid-503", "source-409", "source-503"))
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                h.<JSONObject>get("user").put("source_server_id", "fixture-home");
                seed(h, true);
                MainActivityGoalTest.Queue health = watchHealthChecks(h);
                directory(h);
                if (scenario.equals("malformed-json"))
                    MainActivityGoalTest.ShadowClient.response = new JSONObject().put("status", 200).put("body", "{\"commands\":[").toString();
                else if (scenario.equals("invalid-catalog")) MainActivityGoalTest.ShadowClient.response = response(200, catalog().put("commandSource", "library"));
                else MainActivityGoalTest.ShadowClient.response = response(Integer.parseInt(scenario.substring(scenario.indexOf('-') + 1)),
                        new JSONObject().put("error", "Directory rejected").put("code", scenario.startsWith("invalid") ? "invalid_permission_catalog" : "dsh_source_rejected"));
                h.io.run();
                h.composer().input.requestFocus(); h.composer().input.setText("/"); h.call("updateComposer");
                assertTrue(scenario, h.<Boolean>get("permissionFailed")); assertFalse(scenario, h.<Boolean>get("permissionLoading"));
                assertNull(scenario, h.get("permissionCatalog")); assertNull(scenario, h.get("permissionRetry"));
                assertNotNull(scenario, h.composer().commands.prepareRow); assertTrue(scenario, h.composer().commands.prepareRow.isEnabled());
                assertTrue(scenario, health.jobs.isEmpty());
                Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(10));
                assertTrue(scenario, h.io.jobs.isEmpty()); assertTrue(scenario, health.jobs.isEmpty());
                assertEquals(scenario, 1, MainActivityGoalTest.ShadowClient.calls.size());

                // 显式 Retry 仅重读目录；不准备、不执行命令，也不丢失输入。
                MainActivityGoalTest.ShadowClient.response = response(200, catalog());
                h.composer().commands.prepareRow.performClick(); h.io.run();
                assertFalse(scenario, h.<Boolean>get("permissionFailed")); assertNotNull(scenario, h.get("permissionCatalog"));
                assertNull(scenario, h.composer().commands.prepareRow); assertEquals(scenario, 2, options(h).size());
                assertEquals(scenario, 2, MainActivityGoalTest.ShadowClient.calls.size());
                assertTrue(scenario, MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call -> call.get(0).equals("GET") && call.get(1).startsWith("/api/permissions?") && call.get(2).isEmpty()));
                assertTrue(scenario, health.jobs.isEmpty()); assertEquals(scenario, "/", h.composer().input.getText().toString());
            }
    }

    @Test public void nonBusyConflictsAndInvalidNativeCatalogsNeverAutomaticallyRetry() throws Exception {
        for (String scenario : List.of("conflict", "other-code", "invalid-catalog")) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.<JSONObject>get("user").put("source_server_id", "fixture-home");
            seed(h, true); directory(h);
            JSONObject body = scenario.equals("invalid-catalog") ? catalog().put("commandSource", "library")
                    : new JSONObject().put("error", "Unavailable").put("code", scenario.equals("other-code") ? "dsh_source_changed" : "");
            MainActivityGoalTest.ShadowClient.response = response(scenario.equals("invalid-catalog") ? 200 : 409, body); h.io.run();
            assertTrue(h.<Boolean>get("permissionFailed")); assertNull(h.get("permissionCatalog")); assertNull(h.get("permissionRetry"));
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(10));
            assertTrue(h.io.jobs.isEmpty()); assertEquals(1, MainActivityGoalTest.ShadowClient.reads.size());
        }
    }

    @Test public void busyRetryCannotCrossChatAccountOrStoppedActivityBoundaries() throws Exception {
        for (String boundary : List.of("chat", "account", "stop")) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.<JSONObject>get("user").put("source_server_id", "fixture-home");
            seed(h, true); directory(h);
            MainActivityGoalTest.ShadowClient.response = response(409, new JSONObject().put("error", "Busy").put("code", "dsh_session_busy")); h.io.run();
            if (boundary.equals("chat")) { h.set("chatID", "chat-two"); h.set("chat", h.chat("chat-two").put("backend", "deepseek-harness")); }
            else if (boundary.equals("account")) h.set("authEpoch", h.<Integer>get("authEpoch") + 1);
            else h.controller.pause().stop();
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(5));
            assertTrue(boundary, h.io.jobs.isEmpty()); assertNull(boundary, h.get("permissionCatalog"));
            assertEquals(boundary, 1, MainActivityGoalTest.ShadowClient.reads.size());
        }
    }

    @Test public void draftLibraryCommandsReportLoadingAndFailureWithoutCreatingAChat() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            JSONObject caps = new JSONObject().put("commands", true).put("native_skills", true)
                    .put("library_mcp", true).put("library_skills", true);
            h.set("backend", "deepseek-harness");
            h.set("agents", new JSONArray().put(new JSONObject().put("backend", "deepseek-harness")
                    .put("enabled", true).put("installed", true).put("capabilities", caps)));
            h.set("permissionCatalog", null); h.call("render");
            directory(h);
            assertTrue(h.<Boolean>get("permissionLoading"));
            h.send("/library:audit-1");
            assertEquals("Loading agent commands…", h.<String>get("goalError"));
            MainActivityGoalTest.ShadowClient.response = response(503, new JSONObject().put("error", "Catalog unavailable"));
            h.io.run(); h.send("/library:audit-1");
            assertEquals("Could not load agent commands. Please retry.", h.<String>get("goalError"));
            assertEquals("", h.<String>get("chatID"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call ->
                    call.get(0).equals("GET") && call.get(1).startsWith("/api/permissions?") && !call.get(1).contains("chat_id=")));
        }
    }

    private JSONObject libraryCatalog() throws Exception {
        JSONObject value = catalog().put("library", new JSONObject().put("version", 1)
                .put("default_mcp_ids", new JSONArray().put("http-1")).put("selected_mcp_ids", new JSONArray().put("http-1"))
                .put("mcps", new JSONArray().put(new JSONObject().put("id", "http-1").put("kind", "mcp")
                        .put("name", "Docs HTTP").put("enabled", true).put("transport", "http"))));
        value.getJSONArray("commands").put(new JSONObject().put("name", "library:audit-1").put("displayName", "Audit")
                .put("kind", "skill").put("scope", "library").put("description", "Audit project"));
        return value;
    }
    private void libraryCapabilities(JSONObject capabilities, boolean enabled) throws Exception {
        for (String name : List.of("library_mcp", "library_stdio", "library_sse", "library_skills")) capabilities.put(name, enabled);
    }

    @Test public void nativePreparationCapturesLibrarySelectionBeforeInvalidationAndKeepsOldServerBodies() throws Exception {
        for (String scenario : List.of("inherited", "empty", "selected", "old-server", "unsupported"))
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                JSONObject source = seed(h, false); newDraft(h);
                libraryCapabilities(source.getJSONObject("agent_state").getJSONObject("capabilities"), !scenario.equals("unsupported"));
                h.set("permissionCatalog", scenario.equals("old-server") ? catalog() : libraryCatalog());
                Object origin = ReflectionHelpers.callInstanceMethod(h.activity, "draft");
                JSONObject selection = scenario.equals("inherited") ? null : NativeLibraryMcps.selection(
                        scenario.equals("empty") ? new JSONArray() : new JSONArray().put("http-1"));
                ReflectionHelpers.setField(origin, "libraryMcpSelection", selection);
                JSONObject created = NativeChatState.copy(source).put("id", "created-chat"), prepared = preparedChat(created);
                MainActivityGoalTest.ShadowClient.responder = call -> {
                    try { return response(200, call.get(1).equals("/api/chats") ? created : call.get(1).endsWith("/agent")
                            ? prepared.getJSONObject("agent_state") : call.get(1).startsWith("/api/permissions?") ? libraryCatalog() : prepared); }
                    catch (Exception error) { throw new AssertionError(error); }
                };
                h.composer().input.requestFocus(); h.composer().input.setText("/plan"); h.call("updateComposer"); complete(h);
                assertEquals(scenario, "created-chat", h.<String>get("chatID"));
                List<String> create = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).equals("/api/chats")).findFirst().orElseThrow();
                JSONObject body = new JSONObject(create.get(2));
                boolean used = scenario.equals("empty") || scenario.equals("selected");
                assertEquals(scenario, used ? Set.of("project_id", "backend", "library_mcp_ids") : Set.of("project_id", "backend"), keys(body));
                if (used) assertEquals(scenario, selection.getJSONArray("ids").toString(), body.getJSONArray("library_mcp_ids").toString());
                assertSame(origin, ReflectionHelpers.callInstanceMethod(h.activity, "draft"));
                assertSame(selection, ReflectionHelpers.getField(origin, "libraryMcpSelection"));
                assertEquals("/plan", h.composer().input.getText().toString());
                assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).equals("/api/chats")).count());
                assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/agent")).count());
                assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/messages") || call.get(1).endsWith("/commands")));
            }
    }

    @Test public void libraryOnlyDraftBrowsingNeverPreparesButNativePrefixesStillPrepare() throws Exception {
        for (boolean existing : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject source = seed(h, false); if (!existing) newDraft(h);
            libraryCapabilities(source.getJSONObject("agent_state").getJSONObject("capabilities"), true);
            h.set("permissionCatalog", libraryCatalog()); h.call("updateComposer"); h.composer().input.requestFocus();
            String originalChat = h.get("chatID");
            for (String text : List.of("/library:audit-1", "/LiBrArY:audit-1", "/library:", "/mcps", "/MCPS")) {
                h.composer().input.setText(text); h.call("updateComposer"); complete(h);
                assertEquals(text, originalChat, h.<String>get("chatID"));
                assertEquals(text, text, h.composer().input.getText().toString());
                assertTrue(text, MainActivityGoalTest.ShadowClient.calls.isEmpty());
                assertTrue(text, h.io.jobs.isEmpty());
            }
            h.call("sendOrStop"); complete(h);
            assertTrue(h.composer().commands.libraryMenuShowing()); assertEquals("/", h.composer().input.getText().toString());
            h.call("updateComposer"); complete(h);
            assertEquals(originalChat, h.<String>get("chatID")); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            h.composer().commands.menu.dismiss(); h.composer().input.setText("Ordinary draft"); h.call("updateComposer");
            assertNotNull(h.composer().commands.libraryStatus);
            h.composer().commands.libraryStatus.getChildAt(0).performClick();
            assertTrue(h.composer().commands.libraryMenuShowing());
            h.composer().input.setText("/"); h.call("updateComposer"); complete(h);
            assertEquals(originalChat, h.<String>get("chatID")); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            h.composer().commands.menu.dismiss();
            JSONObject created = NativeChatState.copy(source).put("id", existing ? "chat-one" : "created-chat"), prepared = preparedChat(created);
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return response(200, call.get(1).equals("/api/chats") ? created : call.get(1).endsWith("/agent")
                        ? prepared.getJSONObject("agent_state") : call.get(1).startsWith("/api/permissions?") ? libraryCatalog() : prepared); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            h.composer().input.setText("/plan"); h.call("updateComposer"); complete(h);
            assertEquals(existing ? "chat-one" : "created-chat", h.<String>get("chatID"));
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/agent") && call.get(0).equals("POST")).count());
            assertEquals(existing ? 0 : 1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).equals("/api/chats")).count());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/messages") || call.get(1).endsWith("/commands")));
        }
    }

    @Test public void preparedIdleBridgeChangesRefreshNegotiatedStateAndLibraryMenuWithoutPreparing() throws Exception {
        for (boolean enabled : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject source = seed(h, true).put("updated_at", 1);
            libraryCapabilities(source.getJSONObject("agent_state").getJSONObject("capabilities"), !enabled);
            h.set("agentsInitialized", true); h.set("permissionCatalog", libraryCatalog());
            h.composer().input.requestFocus(); h.composer().input.setText("/library:audit-1"); h.call("updateComposer");
            assertEquals(!enabled, options(h).stream().anyMatch(row -> "Audit".contentEquals(row.title.getText())));
            JSONObject agent = NativeChatState.copy(h.<JSONArray>get("agents").getJSONObject(0));
            libraryCapabilities(agent.getJSONObject("capabilities"), enabled);
            JSONObject fresh = NativeChatState.copy(source).put("updated_at", 2);
            libraryCapabilities(fresh.getJSONObject("agent_state").getJSONObject("capabilities"), enabled);
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return response(200, call.get(1).equals("/api/chats/chat-one") ? fresh : libraryCatalog()); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            ReflectionHelpers.callInstanceMethod(h.activity, "acceptAgents", ReflectionHelpers.ClassParameter.from(JSONArray.class, new JSONArray().put(agent)));
            // Agent 声明本身不能覆盖 ready 会话的已协商状态。
            assertEquals(!enabled, h.<JSONObject>get("chat").getJSONObject("agent_state").getJSONObject("capabilities").getBoolean("library_skills"));
            complete(h);
            assertEquals("chat-one", h.<String>get("chatID"));
            assertEquals("ready", h.<JSONObject>get("chat").getJSONObject("agent_state").getString("status"));
            assertEquals(enabled, options(h).stream().anyMatch(row -> "Audit".contentEquals(row.title.getText())));
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).equals("/api/chats/chat-one")).count());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().anyMatch(call -> call.get(1).startsWith("/api/permissions?")));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.toString(), MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call -> call.get(0).equals("GET")));
            h.composer().input.setText("/mcps"); h.call("updateComposer"); complete(h);
            assertEquals(enabled, options(h).stream().anyMatch(row -> "MCPs".contentEquals(row.title.getText())));
            int requests = MainActivityGoalTest.ShadowClient.calls.size();
            ReflectionHelpers.callInstanceMethod(h.activity, "acceptAgents", ReflectionHelpers.ClassParameter.from(JSONArray.class, new JSONArray().put(NativeChatState.copy(agent))));
            receive(h, "snapshot", fresh); h.call("updateComposer"); complete(h);
            assertEquals(requests, MainActivityGoalTest.ShadowClient.calls.size());
        }
    }

    @Test public void oldServerLocalArchiveAndNonCanonicalChatsDoNotReadOrUseAgentCatalogFallback() throws Exception {
        for (String kind : List.of("old", "local", "archive", "plugin", "automation", "delegated", "read-only", "non-dsh"))
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                JSONObject chat = seed(h, false);
                chat.getJSONObject("agent_state").getJSONObject("capabilities").put("library_mcp", true).put("library_skills", true);
                h.<JSONArray>get("agents").getJSONObject(0).getJSONObject("capabilities").put("library_mcp", true).put("library_skills", true);
                if (kind.equals("old")) {
                    chat.getJSONObject("agent_state").put("capabilities", new JSONObject());
                    h.<JSONArray>get("agents").getJSONObject(0).put("capabilities", new JSONObject());
                } else if (kind.equals("local")) chat.put("local_session", true).put("origin_kind", "local");
                else if (kind.equals("archive")) chat.put("archived", true);
                else if (kind.equals("plugin")) chat.put("project_plugin", "meetings");
                else if (kind.equals("automation")) chat.put("automation_chat", true);
                else if (kind.equals("delegated")) chat.put("origin_kind", "agent_delegation");
                else if (kind.equals("non-dsh")) chat.put("backend", "codex");
                else chat.put("can_control", false).put("can_edit", false);
                directory(h); h.composer().input.requestFocus(); h.composer().input.setText("/"); h.call("updateComposer");
                assertNull(kind, h.composer().commands.prepareRow); assertTrue(kind, h.io.jobs.isEmpty()); assertTrue(kind, MainActivityGoalTest.ShadowClient.calls.isEmpty());
                JSONArray commands = ReflectionHelpers.callInstanceMethod(h.activity, "nativeAgentCommands"); assertEquals(kind, 0, commands.length());
            }
    }

    @Test public void readyChatWithUnreadyCommandsDiscoversOnceAndOffersRetryWithoutLooping() throws Exception {
        for (Object ready : new Object[] {null, true, false}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject source = seed(h, true), prepared = preparedChat(source);
            JSONObject permissions = catalog().put("commands", new JSONArray()); if (ready != null) permissions.put("commands_ready", ready);
            h.set("permissionCatalog", permissions);
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return response(200, call.get(1).endsWith("/agent") ? prepared.getJSONObject("agent_state")
                        : call.get(1).startsWith("/api/permissions?") ? permissions : prepared); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            h.composer().input.requestFocus(); h.composer().input.setText("/"); h.call("updateComposer"); complete(h);
            if (!Boolean.FALSE.equals(ready)) {
                assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty()); assertNull(h.composer().commands.prepareRow);
                assertTrue(options(h).isEmpty());
                assertEquals(1, h.composer().commands.options.size());
                assertEquals("Wiki", h.composer().commands.options.get(0).title.getText().toString());
                assertTrue(h.composer().commands.options.get(0).isEnabled());
                assertEquals("No matching agent commands", ((TextView) h.composer().commands.menu.content.getChildAt(0)).getText().toString());
                continue;
            }
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/agent")).count());
            assertNotNull(h.composer().commands.prepareRow); assertTrue(h.io.jobs.isEmpty());
            h.call("updateComposer"); complete(h);
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/agent")).count());
            permissions.put("commands_ready", true).put("commands", catalog().getJSONArray("commands"));
            h.composer().commands.prepareRow.performClick(); complete(h);
            assertEquals(2, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/agent")).count());
            assertNull(h.composer().commands.prepareRow); assertEquals(2, options(h).size());
            assertTrue(options(h).get(0).detail.getText().toString().contains("/plan"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/messages") || call.get(1).endsWith("/commands")));
        }
    }

    @Test public void sameSourceDisconnectAfterSuccessfulPreparationAutomaticallyPreparesOnceWithoutLooping() throws Exception {
        for (boolean connected : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject source = seed(h, false), prepared = preparedChat(source).put("updated_at", 1);
            JSONObject slowCatalog = catalog().put("commands", new JSONArray()).put("commands_ready", false);
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return response(200, call.get(1).endsWith("/agent") ? prepared.getJSONObject("agent_state")
                        : call.get(1).startsWith("/api/permissions?") ? slowCatalog : prepared); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            h.composer().input.requestFocus(); h.composer().input.setText("/"); h.call("updateComposer"); complete(h);
            assertNull(h.get("dshPreparation")); assertNotNull(h.composer().commands.prepareRow);
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/agent")).count());
            h.call("updateComposer"); complete(h);
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/agent")).count());
            JSONObject disconnected = NativeChatState.copy(h.get("chat")).put("updated_at", 2);
            disconnected.getJSONObject("agent_state").put("connected", connected).put("status", connected ? "stopped" : "ready");
            String sourceID = h.<JSONObject>get("chat").getJSONObject("native_history").getString("source_id");
            receive(h, "snapshot", disconnected);
            assertEquals(sourceID, h.<JSONObject>get("chat").getJSONObject("native_history").getString("source_id"));
            complete(h);
            assertEquals(2, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/agent") && call.get(0).equals("POST")).count());
            assertNull(h.get("dshPreparation")); assertTrue(h.<JSONObject>get("chat").getJSONObject("agent_state").getBoolean("connected"));
            assertEquals("ready", h.<JSONObject>get("chat").getJSONObject("agent_state").getString("status"));
            for (int i = 0; i < 3; i++) { h.call("updateComposer"); complete(h); }
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(5)); complete(h);
            assertNotNull(h.composer().commands.prepareRow);
            assertEquals(2, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/agent")).count());
            assertEquals(2, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).equals("/api/chats/chat-one")).count());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/messages") || call.get(1).endsWith("/commands")));
        }
    }

    @Test public void unpreparedMenuAutomaticallyPreparesAndLoadsWithoutRunningCommands() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject original = seed(h, false); directory(h);
            MainActivityGoalTest.ShadowClient.response = response(200, catalog().put("commands", new JSONArray())); h.io.run();
            h.composer().input.requestFocus(); h.composer().input.setText("/"); h.call("updateComposer");
            assertTrue(options(h).isEmpty()); assertNull(h.composer().commands.prepareRow);
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size()); assertTrue(h.io.jobs.isEmpty());
            JSONObject prepared = preparedChat(original);
            MainActivityGoalTest.ShadowClient.calls.clear();
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return response(200, call.get(1).endsWith("/agent") ? prepared.getJSONObject("agent_state")
                        : call.get(1).startsWith("/api/permissions?") ? catalog() : prepared); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertFalse(h.<Boolean>get("busy")); assertTrue(h.composer().input.isEnabled());
            assertFalse(h.<View>get("modelButton").isEnabled()); assertFalse(h.<View>get("send").isEnabled());
            assertEquals(1, h.io.jobs.size()); complete(h);
            assertEquals("POST", MainActivityGoalTest.ShadowClient.calls.get(0).get(0));
            assertEquals("/api/chats/chat-one/agent", MainActivityGoalTest.ShadowClient.calls.get(0).get(1));
            assertEquals(0, new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(0).get(2)).length());
            assertEquals("/api/chats/chat-one", MainActivityGoalTest.ShadowClient.calls.get(1).get(1));
            assertEquals("GET", MainActivityGoalTest.ShadowClient.calls.get(1).get(0));
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/agent") && call.get(0).equals("POST")).count());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).equals("/api/chats") || call.get(1).endsWith("/messages") || call.get(1).endsWith("/commands")));
            assertEquals("/", h.composer().input.getText().toString()); assertNull(h.composer().commands.prepareRow);
            assertEquals(2, options(h).size());
        }
    }

    private JSONObject preparedChat(JSONObject source) throws Exception {
        JSONObject result = NativeChatState.copy(source).put("turns", new JSONArray()).put("transcript", new JSONObject().put("parts", new JSONArray()));
        result.put("native_history", new JSONObject().put("source_id", "native").put("status", "available").put("version", "one"));
        result.put("agent_state", NativeChatState.copy(source.getJSONObject("agent_state")).put("status", "ready").put("connected", true));
        return result;
    }

    private void newDraft(MainActivityGoalTest.Harness h) {
        h.set("chatID", ""); h.set("chat", null); h.call("invalidatePermissions"); h.call("render");
        Shadows.shadowOf(Looper.getMainLooper()).idle();
    }

    @Test public void newDraftAutomaticPreparationPreservesDocumentAttachmentsCursorAndNeverPrompts() throws Exception {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                JSONObject source = seed(h, false); newDraft(h);
                JSONObject created = NativeChatState.copy(source).put("id", "created-chat"), prepared = preparedChat(created);
                Object origin = ReflectionHelpers.callInstanceMethod(h.activity, "draft");
                Class<?> type = Class.forName(MainActivity.class.getName() + "$Attachment");
                java.lang.reflect.Constructor<?> constructor = type.getDeclaredConstructor(String.class, String.class, byte[].class); constructor.setAccessible(true);
                List<Object> files = ReflectionHelpers.getField(origin, "files"); Object attachment = constructor.newInstance("note.txt", "text/plain", new byte[] {65}); files.add(attachment);
                h.composer().input.requestFocus(); h.composer().input.setText("/ Keep the original draft"); h.composer().input.setSelection(7, 12); h.call("updateComposer");
                assertNull(h.composer().commands.prepareRow); assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
                MainActivityGoalTest.ShadowClient.responder = call -> {
                    try { return response(200, call.get(1).equals("/api/chats") ? created : call.get(1).endsWith("/agent") ? prepared.getJSONObject("agent_state")
                            : call.get(1).startsWith("/api/permissions?") ? catalog() : prepared); }
                    catch (Exception error) { throw new AssertionError(error); }
                };
                assertTrue(h.io.jobs.isEmpty()); complete(h);
                assertEquals("created-chat", h.<String>get("chatID"));
                assertSame(origin, ReflectionHelpers.callInstanceMethod(h.activity, "draft")); assertSame(attachment, files.get(0));
                assertEquals("/ Keep the original draft", h.composer().input.getText().toString());
                assertEquals(7, h.composer().input.getSelectionStart()); assertEquals(12, h.composer().input.getSelectionEnd()); assertTrue(h.composer().input.hasFocus());
                assertEquals(List.of("/api/chats", "/api/chats/created-chat/agent", "/api/chats/created-chat"), MainActivityGoalTest.ShadowClient.calls.subList(0, 3).stream().map(call -> call.get(1)).toList());
                assertEquals(Set.of("project_id", "backend"), keys(new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(0).get(2))));
                assertFalse(new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(1).get(2)).has("config_options"));
                assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/messages") || call.get(1).endsWith("/commands")));
            }
    }

    @Test public void preparedIdentityFailureRetriesOnlyGetAndReusesCreatedChat() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject source = seed(h, false); newDraft(h);
            JSONObject created = NativeChatState.copy(source).put("id", "created-chat"), prepared = preparedChat(created);
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return call.get(1).equals("/api/chats") ? response(200, created) : call.get(1).endsWith("/agent") ? response(200, prepared.getJSONObject("agent_state"))
                        : response(502, new JSONObject().put("error", "Identity unavailable")); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            h.composer().input.requestFocus(); h.composer().input.setText("/"); h.call("updateComposer"); Shadows.shadowOf(Looper.getMainLooper()).idle(); complete(h);
            assertEquals("created-chat", h.<String>get("chatID")); assertNotNull(h.composer().commands.prepareRow); assertTrue(h.<String>get("goalError").contains("Identity unavailable"));
            assertEquals(3, MainActivityGoalTest.ShadowClient.calls.size());
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return response(200, call.get(1).startsWith("/api/permissions?") ? catalog() : prepared); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            h.composer().commands.prepareRow.performClick(); complete(h);
            assertEquals("/api/chats/created-chat", MainActivityGoalTest.ShadowClient.calls.get(3).get(1));
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).equals("/api/chats")).count());
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/agent")).count());
        }
    }

    @Test public void identityFailureRestoresSubscriptionAndHistoryWithoutDiscoveringOrPreparingAgain() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            JSONObject source = seed(h, false).put("transcript", new JSONObject().put("parts", new JSONArray()))
                    .put("history", new JSONObject().put("before", "earlier").put("has_more", true));
            MainActivityGoalTest.Queue historyReads = new MainActivityGoalTest.Queue();
            h.call("stopHistory"); h.set("historyLoader", null); h.set("workspaceWorker", historyReads);
            h.call("renderChat"); h.call("startChat");
            spoolnet.EventListener previous = MainActivityGoalTest.ShadowClient.chatListener;
            assertEquals(1, MainActivityGoalTest.ShadowClient.chatSubscriptions.size());
            JSONObject prepared = preparedChat(source).put("cwd", "/first/cwd").put("worktree_path", "/first/worktree");
            JSONObject earlier = NativeChatState.copy(source).put("history", new JSONObject().put("has_more", false));
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return call.get(1).endsWith("/agent") ? response(200, prepared.getJSONObject("agent_state"))
                        : call.get(1).contains("/history?") ? response(200, earlier)
                        : response(503, new JSONObject().put("error", "Identity unavailable")); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            h.composer().input.requestFocus(); h.composer().input.setText("/"); h.call("updateComposer"); complete(h);
            Object operation = h.get("dshPreparation"); assertNotNull(operation);
            assertTrue(ReflectionHelpers.getField(operation, "prepared")); assertFalse(ReflectionHelpers.getField(operation, "pending"));
            assertEquals(2, MainActivityGoalTest.ShadowClient.chatSubscriptions.size());
            assertNotSame(previous, MainActivityGoalTest.ShadowClient.chatListener);
            assertTrue(h.<String>get("goalError").contains("Identity unavailable"));
            assertEquals(2, MainActivityGoalTest.ShadowClient.calls.size());
            // 普通历史分页恢复，不需要身份 GET 成功，也不会释放命令/配置目录围栏。
            View root = h.get("root");
            root.measure(View.MeasureSpec.makeMeasureSpec(360, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
            root.layout(0, 0, 360, 800); root.getViewTreeObserver().dispatchOnPreDraw();
            android.graphics.Bitmap bitmap = android.graphics.Bitmap.createBitmap(360, 800, android.graphics.Bitmap.Config.ARGB_8888);
            try { root.getViewTreeObserver().dispatchOnDraw(); root.draw(new android.graphics.Canvas(bitmap)); }
            finally { bitmap.recycle(); }
            Shadows.shadowOf(Looper.getMainLooper()).idle(); historyReads.run();
            assertEquals("/api/chats/chat-one/history?before=earlier", MainActivityGoalTest.ShadowClient.calls.get(2).get(1));
            prepared.put("history", new JSONObject().put("has_more", false));
            JSONObject observed = NativeChatState.copy(prepared).put("updated_at", 2);
            observed.getJSONObject("agent_state").put("connected", false);
            MainActivityGoalTest.ShadowClient.chatListener.onEvent("snapshot", observed.toString());
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            fillIdentity(h, "workspace", "/first/workspace");
            h.call("ensurePermissions"); h.call("ensureAgentConfigDirectory"); h.call("updateComposer"); complete(h);
            assertSame(operation, h.get("dshPreparation")); assertNotNull(h.composer().commands.prepareRow);
            assertEquals("native", h.<JSONObject>get("chat").getJSONObject("native_history").getString("source_id"));
            assertEquals(3, MainActivityGoalTest.ShadowClient.calls.size()); assertNull(h.get("permissionCatalog"));
            assertFalse(ReflectionHelpers.callInstanceMethod(h.activity, "canReadPermissions"));
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return response(200, call.get(1).startsWith("/api/permissions?") ? catalog() : prepared); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            h.composer().commands.prepareRow.performClick(); complete(h);
            assertEquals(List.of("GET", "/api/chats/chat-one"), MainActivityGoalTest.ShadowClient.calls.get(3).subList(0, 2));
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/agent")).count());
            assertNull(h.get("dshPreparation")); assertEquals(2, options(h).size());
        }
    }

    private void fillIdentity(MainActivityGoalTest.Harness h, String field, String value) throws Exception {
        if (field.equals("workspace")) {
            NativeFileModel files = h.get("fileState");
            if (files == null || !files.project.equals(h.<String>get("projectID")) || !files.chat.equals(h.<String>get("chatID"))) {
                files = new NativeFileModel(h.get("projectID"), h.get("chatID")); h.set("fileState", files);
            }
            files.receiveWorkspace(new JSONObject().put("path", value));
        } else if (field.equals("source")) h.<JSONObject>get("chat").put("native_history", new JSONObject().put("source_id", value));
        else h.<JSONObject>get("chat").put(field, value);
    }

    @Test public void firstManagedChatIdentityCompletionSurvivesQueuedAndLatePreparationPhases() throws Exception {
        for (String phase : List.of("prepare-queued", "prepare-response", "identity-queued", "identity-response"))
            for (String field : List.of("cwd", "worktree_path", "workspace", "source"))
                try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                    JSONObject source = seed(h, false), prepared = preparedChat(source);
                    String value = field.equals("source") ? "native" : "/first/" + field;
                    if (field.equals("cwd") || field.equals("worktree_path")) prepared.put(field, value);
                    MainActivityGoalTest.ShadowClient.responder = call -> {
                        try { return response(200, call.get(1).endsWith("/agent") ? prepared.getJSONObject("agent_state")
                                : call.get(1).startsWith("/api/permissions?") ? catalog() : prepared); }
                        catch (Exception error) { throw new AssertionError(error); }
                    };
                    h.composer().input.requestFocus(); h.composer().input.setText("/"); h.call("updateComposer");
                    Shadows.shadowOf(Looper.getMainLooper()).idle();
                    if (!phase.equals("prepare-queued")) h.io.jobs.remove(0).run();
                    if (phase.startsWith("identity")) {
                        Shadows.shadowOf(Looper.getMainLooper()).idle();
                        if (phase.equals("identity-response")) h.io.jobs.remove(0).run();
                    }
                    fillIdentity(h, field, value); complete(h);
                    assertEquals(phase + ":" + field, 1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/agent")).count());
                    assertNull(h.get("dshPreparation")); assertEquals(2, options(h).size());
                    h.call("updateComposer"); complete(h);
                    assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/agent")).count());
                }
    }

    @Test public void completedIdentityFieldsCannotChangeOrReturnToEmptyBeforeIo() throws Exception {
        for (String field : List.of("cwd", "worktree_path", "workspace", "source")) for (String changed : List.of("", "/replacement"))
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                seed(h, false); h.composer().input.requestFocus(); h.composer().input.setText("/"); h.call("updateComposer");
                Shadows.shadowOf(Looper.getMainLooper()).idle();
                fillIdentity(h, field, "/first"); h.call("updateComposer");
                assertNotNull(h.get("dshPreparation"));
                fillIdentity(h, field, changed); h.io.jobs.remove(0).run();
                Shadows.shadowOf(Looper.getMainLooper()).idle(); h.call("updateComposer");
                assertTrue(field + ":" + changed, MainActivityGoalTest.ShadowClient.calls.isEmpty());
                assertNull(h.get("dshPreparation"));
            }
    }

    @Test public void revokedIdentityReadCannotRegainOwnershipBeforeMainThreadCancellation() throws Exception {
        for (String field : List.of("cwd", "worktree_path", "workspace", "source"))
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                JSONObject source = seed(h, false); fillIdentity(h, field, "/confirmed");
                h.<JSONObject>get("permissionCatalog").put("commands_ready", false);
                h.composer().input.requestFocus(); h.composer().input.setText("/"); h.call("prepareDSHCommands");
                JSONObject prepared = preparedChat(source);
                MainActivityGoalTest.ShadowClient.response = response(200, prepared.getJSONObject("agent_state"));
                h.io.jobs.remove(0).run(); Shadows.shadowOf(Looper.getMainLooper()).idle();
                assertNotNull(h.get("dshPreparation")); assertEquals(1, h.io.jobs.size());
                fillIdentity(h, field, ""); h.io.jobs.remove(0).run();
                // IO 已见到已确认身份撤销；在取消回调前恢复旧值也不能复活原操作。
                fillIdentity(h, field, "/confirmed"); Shadows.shadowOf(Looper.getMainLooper()).idle(); h.call("updateComposer");
                assertNull(field, h.get("dshPreparation")); assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
            }
    }

    @Test public void preparationAttemptAndFailureMarkersFollowOnlyFirstIdentityCompletion() throws Exception {
        for (boolean succeeds : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject source = seed(h, false), prepared = preparedChat(source);
            JSONObject empty = catalog().put("commands", new JSONArray()).put("commands_ready", false);
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return call.get(1).endsWith("/agent") ? response(succeeds ? 200 : 503, succeeds ? prepared.getJSONObject("agent_state") : new JSONObject().put("error", "Prepare unavailable"))
                        : response(200, call.get(1).startsWith("/api/permissions?") ? empty : prepared); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            h.composer().input.requestFocus(); h.composer().input.setText("/"); h.call("updateComposer"); complete(h);
            int calls = MainActivityGoalTest.ShadowClient.calls.size();
            fillIdentity(h, "workspace", "/first/workspace"); h.call("updateComposer"); complete(h);
            assertNull(h.get("dshPreparation")); assertNotNull(h.composer().commands.prepareRow);
            assertEquals(calls, MainActivityGoalTest.ShadowClient.calls.size());
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/agent")).count());
        }
    }

    @Test public void prepareFailureAfterCreationRetriesAgentWithoutCreatingAnotherChat() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject source = seed(h, false); newDraft(h);
            JSONObject created = NativeChatState.copy(source).put("id", "created-chat"), prepared = preparedChat(created);
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return call.get(1).equals("/api/chats") ? response(200, created) : call.get(1).endsWith("/agent")
                        ? response(409, new JSONObject().put("error", "Prepare failed")) : response(200, call.get(1).startsWith("/api/permissions?") ? catalog().put("commands", new JSONArray()) : created.put("transcript", new JSONObject().put("parts", new JSONArray()))); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            h.composer().input.requestFocus(); h.composer().input.setText("/"); h.call("updateComposer"); Shadows.shadowOf(Looper.getMainLooper()).idle(); complete(h);
            assertEquals("created-chat", h.<String>get("chatID")); assertEquals("/", h.composer().input.getText().toString());
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return response(200, call.get(1).endsWith("/agent") ? prepared.getJSONObject("agent_state") : call.get(1).startsWith("/api/permissions?") ? catalog() : prepared); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            h.composer().commands.prepareRow.performClick(); complete(h);
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).equals("/api/chats")).count());
            assertEquals(2, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/agent")).count());
        }
    }

    @Test public void queuedPreparationIsCancelledBeforeWritingAfterScopeOrPermissionChange() throws Exception {
        for (boolean existing : new boolean[] {false, true}) for (String change : List.of("selection", "backend", "permission"))
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                JSONObject source = seed(h, false); if (!existing) newDraft(h);
                h.composer().input.requestFocus(); h.composer().input.setText("/"); h.call("updateComposer"); Shadows.shadowOf(Looper.getMainLooper()).idle();
                assertEquals(1, h.io.jobs.size());
                if (change.equals("selection")) h.set("selectionEpoch", h.<Integer>get("selectionEpoch") + 1);
                else if (change.equals("backend")) h.set("backend", "codex");
                else if (existing) source.put("can_control", false);
                else h.<JSONArray>get("projects").getJSONObject(0).put("can_create", false);
                h.io.jobs.remove(0).run(); Shadows.shadowOf(Looper.getMainLooper()).idle(); h.call("updateComposer");
                assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty()); assertNull(h.get("dshPreparation"));
                assertEquals("/", h.composer().input.getText().toString());
            }
    }

    @Test public void cancelledIdentityReadClearsPendingAndRestoredPermissionRetriesOnlyGet() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject source = seed(h, false), prepared = preparedChat(source);
            MainActivityGoalTest.ShadowClient.response = response(200, prepared.getJSONObject("agent_state"));
            h.composer().input.requestFocus(); h.composer().input.setText("/"); h.call("updateComposer"); Shadows.shadowOf(Looper.getMainLooper()).idle();
            h.io.jobs.remove(0).run(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals(1, h.io.jobs.size()); source.put("can_control", false);
            h.io.jobs.remove(0).run();
            // IO 阶段已取消，权限在主线程处理取消之前恢复也不能留下永久 pending。
            source.put("can_control", true); Shadows.shadowOf(Looper.getMainLooper()).idle(); h.call("updateComposer");
            assertFalse(h.<Boolean>get("busy")); assertNotNull(h.composer().commands.prepareRow); assertTrue(h.composer().commands.prepareRow.isEnabled());
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return response(200, call.get(1).startsWith("/api/permissions?") ? catalog() : prepared); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            h.composer().commands.prepareRow.performClick(); complete(h);
            assertEquals("/api/chats/chat-one", MainActivityGoalTest.ShadowClient.calls.get(1).get(1));
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/agent")).count());
            assertEquals("/", h.composer().input.getText().toString());
        }
    }

    @Test public void latePreparationDoesNotCrossNavigationBackendProjectOrPermissions() throws Exception {
        for (String change : List.of("selection", "backend", "project", "permissions", "auth", "generation", "client", "cwd",
                "server", "user", "chat", "draft", "agent-version", "profile", "config-revision", "project-path", "directory-revision"))
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                JSONObject source = seed(h, false).put("cwd", "/confirmed"), prepared = preparedChat(source);
                h.composer().input.requestFocus(); h.composer().input.setText("/"); h.call("updateComposer"); Shadows.shadowOf(Looper.getMainLooper()).idle();
                MainActivityGoalTest.ShadowClient.response = response(200, prepared.getJSONObject("agent_state"));
                h.io.jobs.remove(0).run();
                if (change.equals("selection")) h.set("selectionEpoch", h.<Integer>get("selectionEpoch") + 1);
                else if (change.equals("backend")) h.set("backend", "codex");
                else if (change.equals("project")) h.set("projectID", "other-project");
                else if (change.equals("permissions")) source.put("can_control", false);
                else if (change.equals("auth")) h.set("authEpoch", h.<Integer>get("authEpoch") + 1);
                else if (change.equals("generation")) h.set("generation", h.<Integer>get("generation") + 1);
                else if (change.equals("client")) h.set("client", new spoolnet.Client("unused", "https://other.invalid"));
                else if (change.equals("server")) h.<ServerProfiles>get("serverProfiles").selected = "other-server";
                else if (change.equals("user")) h.<JSONObject>get("user").put("id", "other-user");
                else if (change.equals("chat")) h.set("chatID", "other-chat");
                else if (change.equals("draft")) h.<java.util.Map<String, ?>>get("drafts").remove("chat-one");
                else if (change.equals("agent-version")) h.<JSONArray>get("agents").getJSONObject(0).put("version", "first-version");
                else if (change.equals("profile")) h.<JSONArray>get("agents").getJSONObject(0).put("profile_id", "first-profile");
                else if (change.equals("config-revision")) h.<JSONArray>get("agents").getJSONObject(0).put("config_revision", "first-config");
                else if (change.equals("project-path")) h.<JSONArray>get("projects").getJSONObject(0).put("path", "/first/project");
                else if (change.equals("directory-revision")) h.<JSONArray>get("projects").getJSONObject(0).put("directory_revision", "first-directory");
                else source.put("cwd", "/different");
                Shadows.shadowOf(Looper.getMainLooper()).idle(); h.call("updateComposer");
                assertEquals(change, 1, MainActivityGoalTest.ShadowClient.calls.size());
                assertEquals(change, "not_prepared", source.getJSONObject("agent_state").getString("status"));
                assertNull(change, h.get("dshPreparation")); assertEquals("/", h.composer().input.getText().toString());
            }
    }

    @Test public void renamedPlanningAndPlanAliasBeatPluginTokensWithoutOpeningOtherProducers() throws Exception {
        for (String token : List.of("planning", "plan", "wiki", "mcp", "goal"))
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                JSONObject chat = seed(h, true);
                JSONObject control = new JSONObject().put("name", token.equals("plan") ? "planning" : token).put("kind", "control").put("scope", "native").put("builtin", true)
                        .put("description", "Native planning").put("aliases", token.equals("plan") ? new JSONArray().put("plan") : new JSONArray());
                JSONArray commands = new JSONArray().put(control).put(new JSONObject().put("name", "plan").put("kind", "skill").put("scope", "native").put("pluginId", "plugin").put("description", "Shadowed plugin"))
                        .put(new JSONObject().put("name", "other").put("kind", "control").put("scope", "plugin").put("builtin", true).put("description", "Not native"));
                h.set("permissionCatalog", catalog().put("commands", commands)); h.call("updateComposer");
                MainActivityGoalTest.ShadowClient.responder = call -> {
                    try { return response(200, call.get(1).endsWith("/commands") ? new JSONObject().put("message", "Planning changed")
                            : call.get(1).equals("/api/chats/chat-one") ? chat : catalog().put("commands", commands)); }
                    catch (Exception error) { throw new AssertionError(error); }
                };
                h.send("/" + token + " off"); complete(h);
                if (token.equals("wiki")) {
                    assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
                    assertEquals("Choose a Wiki action", h.<String>get("goalError"));
                    assertEquals("/wiki off", h.composer().input.getText().toString());
                    continue;
                }
                List<String> call = MainActivityGoalTest.ShadowClient.calls.get(0);
                assertEquals("/api/chats/chat-one/commands", call.get(1)); assertEquals("/" + token + " off", new JSONObject(call.get(2)).getString("command"));
                assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(value -> value.get(1).endsWith("/messages")));
            }
    }

    @Test public void planOffAndPlanUseCommandOnlyBodiesAndKeepDynamicConfig() throws Exception {
        for (String command : List.of("/plan", "/plan off")) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject chat = seed(h, true);
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return response(200, call.get(1).endsWith("/commands") ? new JSONObject().put("message", "Native plan changed").put("command_id", "native-result")
                        : call.get(1).equals("/api/chats/chat-one") ? chat : catalog()); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            h.send(command); complete(h);
            List<List<String>> writes = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(0).equals("POST")).toList();
            assertEquals(1, writes.size()); assertEquals("/api/chats/chat-one/commands", writes.get(0).get(1));
            JSONObject body = new JSONObject(writes.get(0).get(2)); assertEquals(Set.of("command"), keys(body)); assertEquals(command, body.getString("command"));
            assertDynamicConfigUnchanged(h, chat);
            assertEquals("Native plan changed", h.<String>get("goalNotice")); assertEquals("", h.composer().input.getText().toString());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/agent") || call.get(1).endsWith("/messages")));
        }
    }

    @Test public void queuedOrPendingApprovalChatsDoNotSubmitPlanControl() throws Exception {
        for (boolean queued : new boolean[] {true, false}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject chat = seed(h, true);
            if (queued) chat.put("queued_messages", new JSONArray().put(new JSONObject().put("id", "queued").put("message", "next")));
            else chat.getJSONObject("agent_state").put("pending_approval", new JSONObject().put("id", "approval"));
            h.send("/plan off"); assertEquals("Wait for the running response before using agent commands", h.<String>get("goalError"));
            assertEquals("/plan off", h.composer().input.getText().toString()); assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }

    @Test public void invalidPlanUnknownSlashAndAttachmentsNeverFallThroughToMessages() throws Exception {
        for (String command : List.of("/plan on", "/plan write a plan", "/plan off extra", "/goal", "/review", "/unknown", "/plan off\nextra"))
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                seed(h, true); h.send(command); assertFalse(h.<String>get("goalError").isEmpty());
                assertEquals(command, h.composer().input.getText().toString()); assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            }
        for (String command : List.of("/plan", "/plan off", "/inspect-project")) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, true); Object draft = ReflectionHelpers.callInstanceMethod(h.activity, "draft");
            Class<?> type = Class.forName(MainActivity.class.getName() + "$Attachment");
            java.lang.reflect.Constructor<?> constructor = type.getDeclaredConstructor(String.class, String.class, byte[].class); constructor.setAccessible(true);
            List<Object> files = ReflectionHelpers.getField(draft, "files"); files.add(constructor.newInstance("note.txt", "text/plain", new byte[] {65}));
            h.send(command); assertEquals("Agent commands do not accept attachments", h.<String>get("goalError"));
            assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }

    @Test public void skillUsesOriginalMessagesBodyAndRunningSlashIsNotQueued() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject chat = seed(h, true); String message = "/inspect-project 原始手势\n保留正文";
            MainActivityGoalTest.ShadowClient.response = response(409, new JSONObject().put("error", "Fixture message inspected"));
            h.send(message); complete(h);
            List<String> call = MainActivityGoalTest.ShadowClient.calls.get(0); assertEquals("/api/chats/chat-one/messages", call.get(1));
            JSONObject body = new JSONObject(call.get(2)); assertEquals(message, body.getString("message")); assertEquals("deepseek-harness", body.getString("backend"));
            for (String key : List.of("model", "reasoning_effort", "permission_mode", "config_options", "command", "library_mcp_ids")) assertFalse(key, body.has(key));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(value -> value.get(1).endsWith("/commands")));
            chat.put("status", "running").put("turns", new JSONArray("[{id:'running',status:'running',part_start:0,part_end:0}]"));
            MainActivityGoalTest.ShadowClient.calls.clear(); h.composer().input.setText(message); h.call("updateComposer"); h.composer().commands.queue.run();
            assertEquals("Wait for the running response before using agent commands", h.<String>get("goalError"));
            assertEquals(message, h.composer().input.getText().toString()); assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }

    @Test public void lateCatalogResponsesCannotCrossChatOrNativeIdentityScopes() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject original = seed(h, true); directory(h); MainActivityGoalTest.ShadowClient.response = response(200, catalog()); h.io.jobs.remove(0).run();
            JSONObject next = NativeChatState.copy(original).put("id", "chat-two").put("native_history", new JSONObject().put("source_id", "native-two").put("status", "available"));
            h.set("chatID", "chat-two"); h.set("chat", next); h.set("selectionEpoch", h.<Integer>get("selectionEpoch") + 1); h.call("ensurePermissions");
            Shadows.shadowOf(Looper.getMainLooper()).idle(); assertNull(h.get("permissionCatalog"));
            MainActivityGoalTest.ShadowClient.response = response(200, catalog().put("commands", new JSONArray())); h.io.run();
            assertEquals(0, h.<JSONObject>get("permissionCatalog").getJSONArray("commands").length());
            assertEquals(2, MainActivityGoalTest.ShadowClient.calls.size()); assertTrue(MainActivityGoalTest.ShadowClient.calls.get(1).get(1).endsWith("chat_id=chat-two"));
        }
    }

    @Test public void completedTurnsRefreshOnceAndUncertainControlResultsNeverRetry() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject chat = seed(h, true); chat.put("status", "running").put("turns", new JSONArray("[{id:'turn',status:'running',part_start:0,part_end:0}]"));
            JSONObject completed = NativeChatState.copy(chat).put("status", "completed").put("updated_at", 1).put("turns", new JSONArray("[{id:'turn',status:'completed',part_start:0,part_end:0}]"));
            receive(h, "snapshot", completed); MainActivityGoalTest.ShadowClient.response = response(200, catalog()); complete(h);
            int count = MainActivityGoalTest.ShadowClient.calls.size(); receive(h, "snapshot", completed); h.call("updateComposer"); assertTrue(h.io.jobs.isEmpty()); assertEquals(count, MainActivityGoalTest.ShadowClient.calls.size());
        }
        for (int status : new int[] {200, 502}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, true); MainActivityGoalTest.ShadowClient.response = response(status, new JSONObject().put(status == 200 ? "command_id" : "error", "Native result unknown"));
            h.send("/plan"); complete(h);
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/commands")).count());
            assertFalse(h.<String>get("goalError").isEmpty()); assertEquals("/plan", h.composer().input.getText().toString());
            assertDynamicConfigUnchanged(h, h.get("chat"));
        }
    }

    @Test public void completePresetKeysPostOnceWithoutRewritingAndRefreshWithoutSSE() throws Exception {
        for (String preset : List.of("read only", "read\tonly", "read only preset suffix", "权限预设".repeat(40)))
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                JSONObject original = seed(h, true).put("updated_at", 1), controls = permissionCatalog();
                JSONObject fresh = permissionSnapshot(original, 2, preset, "Selected preset");
                h.set("permissionCatalog", controls); h.call("updateComposer");
                MainActivityGoalTest.ShadowClient.responder = call -> {
                    try { return response(200, call.get(1).endsWith("/commands")
                            ? new JSONObject().put("message", "Permission preset switched.").put("agent_state", original.getJSONObject("agent_state"))
                            : call.get(1).equals("/api/chats/chat-one") ? fresh : controls); }
                    catch (Exception error) { throw new AssertionError(error); }
                };
                String command = "/permission\t" + preset;
                h.send(command); complete(h);
                List<List<String>> writes = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(0).equals("POST")).toList();
                assertEquals(preset, 1, writes.size());
                assertEquals("/api/chats/chat-one/commands", writes.get(0).get(1));
                JSONObject body = new JSONObject(writes.get(0).get(2));
                assertEquals(Set.of("command"), keys(body)); assertEquals(command, body.getString("command"));
                assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(0).equals("GET") && call.get(1).equals("/api/chats/chat-one")).count());
                assertEquals("Selected preset", h.<NativeUi.ChoiceButton>get("permissionButton").label.getText().toString());
                assertEquals(preset, h.<JSONObject>get("chat").getString("permission_mode"));
                assertEquals(2, h.<JSONObject>get("chat").getInt("updated_at"));
                assertEquals("Permission preset switched.", h.<String>get("goalNotice"));
                assertEquals("", h.<String>get("goalError")); assertEquals("", h.composer().input.getText().toString());
                assertNull(MainActivityGoalTest.ShadowClient.chatListener);
            }
    }

    @Test public void newerSSEStateSurvivesLateUnversionedCommandAndOlderSnapshot() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject original = seed(h, true).put("updated_at", 1), controls = permissionCatalog();
            JSONObject older = permissionSnapshot(original, 2, "read only", "Read only");
            JSONObject newer = permissionSnapshot(original, 3, "workspace write", "Workspace write");
            h.set("permissionCatalog", controls); h.call("updateComposer");
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return response(200, call.get(1).endsWith("/commands")
                        ? new JSONObject().put("message", "Permission preset switched.").put("agent_state", older.getJSONObject("agent_state"))
                        : call.get(1).equals("/api/chats/chat-one") ? older : controls); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            h.send("/permission read only"); h.io.jobs.remove(0).run();
            // POST 的主线程回调仍在排队，先注入更高版本的 SSE。
            receive(h, "snapshot", newer); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals("Permission preset switched.", h.<String>get("goalNotice"));
            assertEquals("Workspace write", h.<NativeUi.ChoiceButton>get("permissionButton").label.getText().toString());
            assertEquals(3, h.<JSONObject>get("chat").getInt("updated_at"));
            complete(h);
            assertEquals("Workspace write", h.<NativeUi.ChoiceButton>get("permissionButton").label.getText().toString());
            assertEquals("workspace write", h.<JSONObject>get("chat").getString("permission_mode"));
            assertEquals(3, h.<JSONObject>get("chat").getInt("updated_at"));
            assertEquals(3, h.<JSONArray>get("chats").getJSONObject(0).getInt("updated_at"));
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(0).equals("POST")).count());
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(0).equals("GET") && call.get(1).equals("/api/chats/chat-one")).count());
            assertEquals("", h.<String>get("goalError"));
        }
    }

    @Test public void failedOrWrongChatSnapshotKeepsSuccessfulCommandAndNeverRetries() throws Exception {
        for (boolean failed : new boolean[] {true, false}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject original = seed(h, true).put("updated_at", 1), controls = permissionCatalog();
            JSONObject wrongChat = permissionSnapshot(original, 2, "read only", "Read only").put("id", "chat-two");
            h.set("permissionCatalog", controls); h.call("updateComposer");
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try {
                    if (call.get(1).endsWith("/commands")) return response(200, new JSONObject().put("message", "Permission preset switched.")
                            .put("agent_state", wrongChat.getJSONObject("agent_state")));
                    if (call.get(1).equals("/api/chats/chat-one")) return failed ? response(503, new JSONObject().put("error", "Refresh unavailable")) : response(200, wrongChat);
                    return response(200, controls);
                } catch (Exception error) { throw new AssertionError(error); }
            };
            h.send("/permission read only"); complete(h); h.call("updateComposer"); complete(h);
            assertEquals("Permission preset switched.", h.<String>get("goalNotice"));
            assertEquals("", h.<String>get("goalError")); assertFalse(h.<Boolean>get("busy"));
            assertEquals("", h.composer().input.getText().toString());
            assertEquals("chat-one", h.<JSONObject>get("chat").getString("id"));
            assertEquals(1, h.<JSONObject>get("chat").getInt("updated_at"));
            assertEquals("Custom preset", h.<NativeUi.ChoiceButton>get("permissionButton").label.getText().toString());
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(0).equals("POST")).count());
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(0).equals("GET") && call.get(1).equals("/api/chats/chat-one")).count());
        }
    }

    @Test public void lateCommandAndSnapshotResponsesStayWithinChatBackendAndSelection() throws Exception {
        for (String phase : List.of("command-response", "snapshot-response"))
            for (String change : List.of("chat", "backend", "auth", "selection"))
                try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                    JSONObject original = seed(h, true).put("updated_at", 1), controls = permissionCatalog();
                    JSONObject fresh = permissionSnapshot(original, 2, "read only", "Read only");
                    h.set("permissionCatalog", controls); h.call("updateComposer");
                    MainActivityGoalTest.ShadowClient.responder = call -> {
                        try { return response(200, call.get(1).endsWith("/commands")
                                ? new JSONObject().put("message", "Late command notice").put("agent_state", fresh.getJSONObject("agent_state"))
                                : call.get(1).equals("/api/chats/chat-one") ? fresh : controls); }
                        catch (Exception error) { throw new AssertionError(error); }
                    };
                    h.send("/permission read only"); h.io.jobs.remove(0).run();
                    if (phase.equals("snapshot-response")) {
                        Shadows.shadowOf(Looper.getMainLooper()).idle(); h.io.jobs.remove(0).run();
                        assertEquals(List.of("GET", "/api/chats/chat-one"), MainActivityGoalTest.ShadowClient.calls.get(1).subList(0, 2));
                    }
                    JSONObject selected = original;
                    if (change.equals("chat")) {
                        selected = permissionSnapshot(original, 10, "other", "Other chat").put("id", "chat-two");
                        h.set("chatID", "chat-two"); h.set("chat", selected);
                        h.set("selectionEpoch", h.<Integer>get("selectionEpoch") + 1);
                    } else if (change.equals("backend")) h.set("backend", "codex");
                    else if (change.equals("auth")) h.set("authEpoch", h.<Integer>get("authEpoch") + 1);
                    else h.set("selectionEpoch", h.<Integer>get("selectionEpoch") + 1);
                    h.composer().input.setText("Current selection draft"); h.set("goalNotice", "Current selection notice"); h.set("goalError", "");
                    complete(h);
                    String context = phase + "/" + change;
                    assertEquals(context, selected.toString(), h.<JSONObject>get("chat").toString());
                    assertEquals(context, "Current selection notice", h.<String>get("goalNotice"));
                    assertEquals(context, "Current selection draft", h.composer().input.getText().toString());
                    assertEquals(context, "", h.<String>get("goalError"));
                    assertEquals(context, 1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(0).equals("POST")).count());
                    assertEquals(context, phase.equals("snapshot-response") ? 1 : 0,
                            MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(0).equals("GET") && call.get(1).equals("/api/chats/chat-one")).count());
                }
    }

    @Test public void permissionAndFeedbackControlsRenderOwnLabelsEnforcePoliciesAndRefreshSnapshot() throws Exception {
        JSONObject expandedCatalog = new JSONObject(
                "{backend:'deepseek-harness',modes:[],commandSource:'native',commands:["
                        + "{name:'plan',kind:'control',scope:'native',description:'Toggle native plan mode',builtin:true,argumentHint:'[off]',argumentPolicy:'optional_off'},"
                        + "{name:'permission',kind:'control',scope:'native',description:'Switch the permission preset (sandbox mode + approval policy)',builtin:true,argumentHint:'[preset]',argumentPolicy:'optional_token'},"
                        + "{name:'feedback',kind:'control',scope:'native',description:'Record feedback about this session',builtin:true,argumentHint:'<text>',argumentPolicy:'required_text'},"
                        + "{name:'inspect-project',displayName:'Inspect project',kind:'skill',scope:'native',description:'Inspect project health',builtin:false}"
                        + "]}");
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject chat = seed(h, true);
            h.set("permissionCatalog", expandedCatalog);
            h.composer().input.requestFocus(); h.composer().input.setText("/"); h.call("updateComposer");
            assertEquals(4, options(h).size());
            java.util.Map<String, NativeSlashCommandMenu> byTitle = new java.util.HashMap<>();
            for (NativeSlashCommandMenu row : options(h)) byTitle.put(row.title.getText().toString(), row);
            assertTrue(byTitle.containsKey("Plan mode"));
            assertTrue(byTitle.containsKey("Permission preset"));
            assertTrue(byTitle.containsKey("Feedback"));
            assertTrue(byTitle.containsKey("Inspect project"));
            assertEquals("/permission [preset] · View or switch the permission preset (sandbox mode + approval policy)",
                    byTitle.get("Permission preset").detail.getText().toString());
            assertEquals("/feedback <text> · Record feedback about this session",
                    byTitle.get("Feedback").detail.getText().toString());
            assertFalse(byTitle.get("Permission preset").detail.getText().toString().contains("Turn plan mode on"));
            assertFalse(byTitle.get("Feedback").detail.getText().toString().contains("Turn plan mode on"));

            // 无效的命令边界在联网前拒绝；预设内部空白不是参数分隔符。
            for (String bad : List.of("/permission\nread-only", "/permission\rread-only", "/permission read\r\nonly", "/permission read-only")) {
                h.send(bad);
                assertEquals(bad, "This command accepts at most one argument.", h.<String>get("goalError"));
                assertTrue(h.io.jobs.isEmpty());
                assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            }
            for (String bad : List.of("/feedback", "/feedback   ", "/feedback note")) {
                h.send(bad);
                assertEquals(bad, "This command requires an argument.", h.<String>get("goalError"));
                assertTrue(h.io.jobs.isEmpty());
                assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            }

            // 没有 SSE 时只从后续 GET 快照刷新权限按钮，不应用命令返回的无版本状态。
            JSONArray updatedOptions = new JSONArray(
                    "[{id:'model',category:'model',type:'select',current_value:'dynamic-model',options:[{value:'dynamic-model',name:'Selected DSH model'}]},"
                            + "{id:'effort',category:'thought_level',type:'select',current_value:'dynamic-effort',options:[{value:'dynamic-effort',name:'Deliberate thinking'}]},"
                            + "{id:'permission',category:'permission',type:'select',current_value:'read-only',options:[{value:'read-only',name:'Read only'},{value:'workspace-write',name:'Workspace write'}]}]");
            JSONObject updatedState = NativeChatState.copy(chat.getJSONObject("agent_state")).put("config_options", updatedOptions);
            JSONObject refreshed = NativeChatState.copy(chat).put("updated_at", 2).put("agent_state", updatedState);
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try {
                    return response(200, call.get(1).endsWith("/commands")
                            ? new JSONObject().put("message", "Permission preset switched to read-only.").put("command_id", "cmd-perm").put("agent_state", updatedState)
                            : call.get(1).equals("/api/chats/chat-one") ? refreshed : expandedCatalog);
                } catch (Exception error) { throw new AssertionError(error); }
            };
            h.send("/permission read-only"); h.io.jobs.remove(0).run(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertFalse(h.<Boolean>get("busy")); assertEquals("", h.composer().input.getText().toString());
            assertEquals("Permission preset switched to read-only.", h.<String>get("goalNotice"));
            assertEquals("Custom preset", h.<NativeUi.ChoiceButton>get("permissionButton").label.getText().toString());
            assertEquals(dynamicConfig().toString(), h.<JSONObject>get("chat").getJSONObject("agent_state").getJSONArray("config_options").toString());
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
            complete(h);
            List<List<String>> writes = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(0).equals("POST")).toList();
            assertEquals(1, writes.size());
            assertEquals("/api/chats/chat-one/commands", writes.get(0).get(1));
            JSONObject body = new JSONObject(writes.get(0).get(2));
            assertEquals(Set.of("command"), keys(body));
            assertEquals("/permission read-only", body.getString("command"));
            assertEquals("Permission preset switched to read-only.", h.<String>get("goalNotice"));
            assertEquals("Read only", h.<NativeUi.ChoiceButton>get("permissionButton").label.getText().toString());
            assertEquals(2, h.<JSONObject>get("chat").getInt("updated_at"));
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(0).equals("GET") && call.get(1).equals("/api/chats/chat-one")).count());
            assertEquals("", h.<String>get("permission"));

            // /feedback with multiline text uses /commands without rewriting dynamic config.
            MainActivityGoalTest.ShadowClient.calls.clear();
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try {
                    return response(200, call.get(1).endsWith("/commands")
                            ? new JSONObject().put("message", "Feedback recorded.").put("command_id", "cmd-fb")
                            : call.get(1).equals("/api/chats/chat-one") ? refreshed : expandedCatalog);
                } catch (Exception error) { throw new AssertionError(error); }
            };
            h.send("/feedback line one\nline two"); complete(h);
            List<List<String>> feedbackWrites = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(0).equals("POST")).toList();
            assertEquals(1, feedbackWrites.size());
            assertEquals("/feedback line one\nline two", new JSONObject(feedbackWrites.get(0).get(2)).getString("command"));
            assertEquals("Feedback recorded.", h.<String>get("goalNotice"));
        }

        // Unknown argumentPolicy in catalog fails closed.
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, true); directory(h);
            JSONObject badCatalog = new JSONObject(
                    "{backend:'deepseek-harness',modes:[],commandSource:'native',commands:[{name:'permission',kind:'control',scope:'native',description:'Bad',builtin:true,argumentPolicy:'arbitrary_exec'}]}");
            MainActivityGoalTest.ShadowClient.response = response(200, badCatalog);
            h.io.run(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertTrue(h.<Boolean>get("permissionFailed"));
            assertNull(h.get("permissionCatalog"));
        }
    }

    @Test public void planWorkRoutesControlsVsMessagesAndSupportsAttachments() throws Exception {
        JSONObject planCatalog = new JSONObject(
                "{backend:'deepseek-harness',modes:[],commandSource:'native',commands:["
                        + "{name:'plan',aliases:['计划'],kind:'control',scope:'native',description:'Toggle native plan mode',builtin:true,argumentHint:'[off|<message>]',argumentPolicy:'plan'},"
                        + "{name:'inspect-project',displayName:'Inspect project',kind:'skill',scope:'native',description:'Inspect project health',builtin:false}"
                        + "]}");

        // Menu displays Plan mode title and [off|<message>] hint across en, zh-CN, and ja locales.
        String[][] localizedPlan = {
                {"en", "Plan mode", "/plan [off|<message>] · Turn plan mode on", "Use the native DSH command endpoint for plan mode controls"},
                {"zh-CN", "计划模式", "/plan [off|<消息>] · 开启计划模式", "请通过 DSH 原生命令入口操作计划模式"},
                {"ja", "プランモード", "/plan [off|<メッセージ>] · プランモードを有効にする", "DSH のネイティブコマンドからプランモードを操作してください"},
        };
        for (String[] localeCase : localizedPlan) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                seed(h, true);
                h.set("language", localeCase[0]);
                h.set("ui", new NativeUi(h.activity, false, localeCase[0]));
                h.set("permissionCatalog", planCatalog);
                h.call("render"); Shadows.shadowOf(Looper.getMainLooper()).idle();
                h.composer().input.requestFocus(); h.composer().input.setText("/"); h.call("updateComposer");
                NativeSlashCommandMenu planRow = options(h).stream().filter(row -> row.title.getText().toString().equals(localeCase[1])).findFirst().orElseThrow();
                assertEquals(localeCase[0], localeCase[2], planRow.detail.getText().toString());
                assertEquals(localeCase[0], localeCase[3], NativeText.translate("Use the native DSH command endpoint for plan mode controls", localeCase[0]));
            }
        }

        // Non-horizontal whitespace before off is rejected locally to match backend dshValidateControlArgs.
        for (String badOff : List.of("/plan 　off", "/plan \u000boff", "/plan \u000coff", "/plan\noff")) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                seed(h, true);
                h.set("permissionCatalog", planCatalog);
                h.send(badOff);
                assertEquals(badOff, "Invalid native control command", h.<String>get("goalError"));
                assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            }
        }

        // Non-builtin plan control fails closed in validateNativeControl and never accepts attachments.
        NativeSlashCommand nonBuiltinPlan = NativeSlashCommand.catalog(new JSONArray().put(
                new JSONObject("{name:'plan',kind:'control',scope:'native',builtin:false,argumentPolicy:'plan'}")), true).get(0);
        NativeSlashCommand.Input parsedPlan = NativeSlashCommand.parse("/plan test");
        assertEquals("No matching agent commands", nonBuiltinPlan.validateNativeControl("/plan test", parsedPlan, true));
        assertFalse(nonBuiltinPlan.runsAsMessage("/plan test", parsedPlan, true));

        // /plan and /plan off without attachments route to /commands.
        for (String control : List.of("/plan", "/plan off", "/计划 off")) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                seed(h, true);
                h.set("permissionCatalog", planCatalog);
                MainActivityGoalTest.ShadowClient.response = response(200, new JSONObject().put("message", "Plan toggled.").put("command_id", "cmd-plan"));
                h.send(control); complete(h);
                List<List<String>> writes = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(0).equals("POST")).toList();
                assertEquals(control, 1, writes.size());
                assertEquals(control, "/api/chats/chat-one/commands", writes.get(0).get(1));
                assertEquals(control, control, new JSONObject(writes.get(0).get(2)).getString("command"));
            }
        }

        // /plan <message> and multiline /plan route to /messages.
        for (String prompt : List.of("/plan design rollout", "/plan\nline 1\nline 2", "/计划 设计方案")) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                seed(h, true);
                h.set("permissionCatalog", planCatalog);
                MainActivityGoalTest.ShadowClient.response = response(409, new JSONObject().put("error", "Fixture message inspected"));
                h.send(prompt); complete(h);
                List<String> call = MainActivityGoalTest.ShadowClient.calls.get(0);
                assertEquals(prompt, "/api/chats/chat-one/messages", call.get(1));
                assertEquals(prompt, prompt, new JSONObject(call.get(2)).getString("message"));
                assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(v -> v.get(1).endsWith("/commands")));
            }
        }

        // Attachments: /plan off rejects with native error; skill rejects with generic error; /plan and /plan <msg> route to /messages.
        Class<?> attType = Class.forName(MainActivity.class.getName() + "$Attachment");
        java.lang.reflect.Constructor<?> attCtor = attType.getDeclaredConstructor(String.class, String.class, byte[].class);
        attCtor.setAccessible(true);

        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, true); h.set("permissionCatalog", planCatalog);
            Object draft = ReflectionHelpers.callInstanceMethod(h.activity, "draft");
            ReflectionHelpers.<List<Object>>getField(draft, "files").add(attCtor.newInstance("note.txt", "text/plain", new byte[] {65}));
            h.send("/plan off");
            assertEquals("Attachments cannot accompany /plan off.", h.<String>get("goalError"));
            assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }

        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, true); h.set("permissionCatalog", planCatalog);
            Object draft = ReflectionHelpers.callInstanceMethod(h.activity, "draft");
            ReflectionHelpers.<List<Object>>getField(draft, "files").add(attCtor.newInstance("note.txt", "text/plain", new byte[] {65}));
            h.send("/inspect-project");
            assertEquals("Agent commands do not accept attachments", h.<String>get("goalError"));
            assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }

        for (String attachedPlan : List.of("/plan", "/plan inspect note")) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                seed(h, true); h.set("permissionCatalog", planCatalog);
                Object draft = ReflectionHelpers.callInstanceMethod(h.activity, "draft");
                ReflectionHelpers.<List<Object>>getField(draft, "files").add(attCtor.newInstance("note.txt", "text/plain", new byte[] {65}));
                MainActivityGoalTest.ShadowClient.response = response(409, new JSONObject().put("error", "Fixture message inspected"));
                h.send(attachedPlan);
                assertEquals(attachedPlan, "", h.<String>get("goalError"));
                complete(h);
                assertFalse(attachedPlan, MainActivityGoalTest.ShadowClient.calls.isEmpty());
                List<String> uploadCall = MainActivityGoalTest.ShadowClient.calls.get(0);
                assertEquals(attachedPlan, "/api/chats/chat-one/messages", uploadCall.get(1));
                JSONObject uploadBody = new JSONObject(uploadCall.get(2));
                assertEquals(attachedPlan, attachedPlan, uploadBody.getJSONObject("fields").getString("message"));
                assertEquals(attachedPlan, "note.txt", uploadBody.getJSONArray("files").getJSONObject(0).getString("name"));
                assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(v -> v.get(1).endsWith("/commands")));
            }
        }

        // Unprepared DSH chat with attachments prompts to prepare rather than rejecting attachments.
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, false);
            Object draft = ReflectionHelpers.callInstanceMethod(h.activity, "draft");
            ReflectionHelpers.<List<Object>>getField(draft, "files").add(attCtor.newInstance("note.txt", "text/plain", new byte[] {65}));
            h.send("/plan inspect note");
            assertEquals("Prepare this chat's Agent before using native commands.", h.<String>get("goalError"));
            assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }
}
