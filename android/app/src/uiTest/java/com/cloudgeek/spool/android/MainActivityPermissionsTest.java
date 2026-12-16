package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import java.io.IOException;
import java.time.Duration;
import java.util.List;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;
import org.robolectric.util.ReflectionHelpers;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivityPermissionsTest {
    private static JSONObject catalog(String selected, boolean autoAvailable) throws Exception {
        return new JSONObject().put("default", selected).put("current", selected).put("modes", new JSONArray()
                .put(new JSONObject().put("id", "ask").put("available", true))
                .put(new JSONObject().put("id", "auto").put("available", autoAvailable)));
    }

    private static String response(int status, JSONObject body) throws Exception {
        return new JSONObject().put("status", status).put("body", body.toString()).toString();
    }

    private static void openCurrentChat(MainActivityGoalTest.Harness h) {
        ReflectionHelpers.callInstanceMethod(h.activity, "openChat",
                ReflectionHelpers.ClassParameter.from(String.class, h.<String>get("chatID")));
    }

    private static void acceptAgents(MainActivityGoalTest.Harness h) {
        ReflectionHelpers.callInstanceMethod(h.activity, "acceptAgents",
                ReflectionHelpers.ClassParameter.from(JSONArray.class, h.<JSONArray>get("agents")));
    }

    private static void snapshot(MainActivityGoalTest.Harness h, JSONObject chat) {
        ReflectionHelpers.callInstanceMethod(h.activity, "reconcileChatUpdate",
                ReflectionHelpers.ClassParameter.from(String.class, "snapshot"),
                ReflectionHelpers.ClassParameter.from(JSONObject.class, chat),
                ReflectionHelpers.ClassParameter.from(boolean.class, true));
    }

    @Test public void reopeningCachedChatPreparesPermissionsWithoutOpeningTheMenu() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.call("invalidatePermissions");
            h.composer().input.setText("Next message");
            assertTrue(h.composer().input.isEnabled());
            assertFalse(h.composer().send.isEnabled());
            openCurrentChat(h);
            assertEquals(1, h.io.jobs.size());
            openCurrentChat(h); acceptAgents(h); snapshot(h, h.get("chat"));
            assertEquals("同一目标的重复更新不应重发在途请求", 1, h.io.jobs.size());
            MainActivityGoalTest.ShadowClient.response = response(200, catalog("ask", true));
            h.io.run();
            assertEquals("GET", MainActivityGoalTest.ShadowClient.calls.get(0).get(0));
            assertEquals("/api/permissions?project_id=project-one&backend=codex&chat_id=chat-one",
                    MainActivityGoalTest.ShadowClient.calls.get(0).get(1));
            assertTrue(h.composer().send.isEnabled());
            h.call("choosePermission"); openCurrentChat(h); acceptAgents(h);
            assertTrue(h.io.jobs.isEmpty());
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
        }
    }

    @Test public void cachedUnchangedSnapshotAlsoPreparesMissingPermissions() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.call("invalidatePermissions");
            JSONObject cached = h.get("chat");
            snapshot(h, cached);
            assertSame(cached, h.get("chat"));
            assertEquals(1, h.io.jobs.size());
            MainActivityGoalTest.ShadowClient.response = response(200, catalog("ask", true));
            h.io.run();
            h.composer().input.setText("Send after cached snapshot");
            assertTrue(h.composer().send.isEnabled());
        }
    }

    @Test public void navigationThatArrivesAfterTheSnapshotPreparesPermissions() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.call("invalidatePermissions"); h.set("chat", null); h.set("projects", new JSONArray());
            JSONObject chat = new JSONObject("{id:'chat-one',project_id:'project-one',backend:'codex',model:'model-one',"
                    + "permission_mode:'ask',can_control:true,status:'completed',turns:[]}");
            snapshot(h, chat);
            assertTrue(h.io.jobs.isEmpty());
            assertFalse(h.composer().input.isEnabled());
            JSONObject navigation = new JSONObject("{projects:[{id:'project-one',name:'Project',can_create:true}],chats:[]}");
            navigation.getJSONArray("chats").put(chat);
            ReflectionHelpers.callInstanceMethod(h.activity, "acceptNavigation",
                    ReflectionHelpers.ClassParameter.from(JSONObject.class, navigation));
            assertEquals(1, h.io.jobs.size());
            acceptAgents(h);
            assertEquals(1, h.io.jobs.size());
            MainActivityGoalTest.ShadowClient.response = response(200, catalog("ask", true)); h.io.run();
            assertEquals("model-one", h.<String>get("model"));
            h.composer().input.setText("Navigation is ready");
            assertTrue(h.composer().send.isEnabled());
        }
    }

    @Test public void lateAgentCatalogUpdatesModelDisplayAndEnablesSending() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.call("invalidatePermissions"); h.set("agents", new JSONArray()); h.set("model", "model-one");
            h.composer().input.setText("Wait for the model catalog");
            openCurrentChat(h);
            assertTrue("Agent 目录到达前不应读取权限", h.io.jobs.isEmpty());
            assertTrue(MainActivityGoalTest.ShadowClient.reads.isEmpty());
            assertFalse(h.composer().send.isEnabled());
            JSONArray agents = new JSONArray("[{backend:'codex',enabled:true,installed:true,"
                    + "catalog:{models:[{model:'model-one',displayName:'Model One'}]}}]");
            ReflectionHelpers.callInstanceMethod(h.activity, "acceptAgents",
                    ReflectionHelpers.ClassParameter.from(JSONArray.class, agents));
            assertFalse(h.composer().send.isEnabled());
            MainActivityGoalTest.ShadowClient.response = response(200, catalog("ask", true)); h.io.run();
            assertTrue(h.composer().send.isEnabled());
            assertTrue(h.composer().model.getContentDescription().toString().contains("Model One"));
            assertEquals("model-one", h.<String>get("model"));
            assertTrue(h.io.jobs.isEmpty());
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
        }
    }

    @Test public void restoringChatBackendWithoutCreateRefreshesPermissionsAndCancelsDriftedRead() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.<JSONObject>get("chat").put("backend", "codex").put("model", "saved-model").put("reasoning_effort", "high");
            h.<JSONArray>get("projects").getJSONObject(0).put("can_create", false);
            h.<JSONArray>get("agents").put(new JSONObject("{backend:'acp:test',enabled:true,installed:true,capabilities:{library_mcp:true}}"));
            h.set("backend", "acp:test"); h.set("permission", "wrong"); h.call("invalidatePermissions"); h.call("ensurePermissions");
            spoolnet.ReadRequest stale = MainActivityGoalTest.ShadowClient.reads.get(0);
            boolean applied = ReflectionHelpers.callInstanceMethod(h.activity, "applyModelSelection",
                    ReflectionHelpers.ClassParameter.from(NativeModelSelection.class, new NativeModelSelection("codex", "ignored", "")),
                    ReflectionHelpers.ClassParameter.from(JSONObject.class, null), ReflectionHelpers.ClassParameter.from(JSONObject.class, null));
            assertTrue(applied); assertEquals("codex", h.<String>get("backend")); assertEquals("saved-model", h.<String>get("model"));
            assertEquals("high", h.<String>get("effort")); assertTrue(MainActivityGoalTest.ShadowClient.canceledReads.contains(stale));
            assertNull(h.get("permissionCatalog")); assertEquals("", h.<String>get("permission"));
            h.io.jobs.remove(0).run(); org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            MainActivityGoalTest.ShadowClient.response = response(200, catalog("ask", true)); h.io.run();
            assertEquals("/api/permissions?project_id=project-one&backend=codex&chat_id=chat-one", MainActivityGoalTest.ShadowClient.calls.get(0).get(1));
            assertEquals("ask", h.<String>get("permission")); assertNull(h.<NativeAgentConfigController>get("agentConfig").directory);
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(0).equals("POST")));
        }
    }

    @Test public void permissionWorkerNeverReadsMutableChatState() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject guarded = new JSONObject(h.<JSONObject>get("chat").toString()) {
                @Override public String optString(String key) {
                    if (key.equals("id")) assertSame("会话作用域只能在主线程读取",
                            android.os.Looper.getMainLooper(), android.os.Looper.myLooper());
                    return super.optString(key);
                }
            };
            h.set("chat", guarded); h.call("invalidatePermissions"); openCurrentChat(h);
            MainActivityGoalTest.ShadowClient.response = response(200, catalog("ask", true));
            Runnable read = h.io.jobs.remove(0);
            java.util.concurrent.atomic.AtomicReference<Throwable> failure = new java.util.concurrent.atomic.AtomicReference<>();
            Thread worker = new Thread(() -> {
                try { read.run(); } catch (Throwable error) { failure.set(error); }
            });
            worker.start(); worker.join(5000);
            assertFalse(worker.isAlive()); assertNull(failure.get());
            org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            h.composer().input.setText("Thread-safe discovery");
            assertTrue(h.composer().send.isEnabled());
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
        }
    }

    @Test public void unavailableAgentsWaitAndRecoveryClearsTheFailedCatalog() throws Exception {
        for (boolean existing : new boolean[] {false, true}) for (String field : new String[] {"enabled", "installed"})
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(existing)) {
                h.call("invalidatePermissions"); h.<JSONArray>get("agents").getJSONObject(0).put(field, false);
                h.composer().input.setText("Wait for the agent"); h.call("ensurePermissions"); h.call("loadPermissions");
                assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.reads.isEmpty());
                assertFalse(h.composer().send.isEnabled());
                // 模拟旧请求留下的失败状态，恢复可用时必须重置。
                h.set("permissionFailed", true);
                JSONArray ready = new JSONArray("[{backend:'codex',enabled:true,installed:true}]");
                ReflectionHelpers.callInstanceMethod(h.activity, "acceptAgents",
                        ReflectionHelpers.ClassParameter.from(JSONArray.class, ready));
                assertFalse(h.<Boolean>get("permissionFailed"));
                assertTrue(h.<Boolean>get("permissionLoading"));
                MainActivityGoalTest.ShadowClient.response = response(200, catalog("ask", true)); h.io.run();
                assertTrue(h.composer().send.isEnabled());
                acceptAgents(h); assertTrue(h.io.jobs.isEmpty());
            }
    }

    @Test public void agentDisableAndEnableRecoverAfterAConflictResponse() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.call("invalidatePermissions"); openCurrentChat(h);
            MainActivityGoalTest.ShadowClient.response = response(409, new JSONObject().put("error", "Agent disabled")); h.io.run();
            assertTrue(h.<Boolean>get("permissionFailed"));
            ReflectionHelpers.callInstanceMethod(h.activity, "acceptAgents", ReflectionHelpers.ClassParameter.from(JSONArray.class,
                    new JSONArray("[{backend:'codex',enabled:false,installed:true}]")));
            assertTrue(h.io.jobs.isEmpty());
            ReflectionHelpers.callInstanceMethod(h.activity, "acceptAgents", ReflectionHelpers.ClassParameter.from(JSONArray.class,
                    new JSONArray("[{backend:'codex',enabled:true,installed:true}]")));
            MainActivityGoalTest.ShadowClient.response = response(200, catalog("ask", true)); h.io.run();
            h.composer().input.setText("Agent recovered"); assertTrue(h.composer().send.isEnabled());
            assertEquals(2, MainActivityGoalTest.ShadowClient.calls.size());
        }
    }

    @Test public void malformedSuccessfulJsonChecksConnectionAndUsesTheBoundedRetryBudget() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.<JSONObject>get("user").put("source_server_id", "fixture-home");
            ConnectionRecovery recovery = h.get("recovery");
            ReflectionHelpers.setField(recovery, "active", true);
            ReflectionHelpers.setField(recovery, "checkRequested", false);
            h.call("invalidatePermissions"); openCurrentChat(h);
            MainActivityGoalTest.ShadowClient.response = new JSONObject().put("status", 200).put("body", "{\"modes\":").toString();
            h.io.run();
            assertTrue("解析错误也必须检查连接", ReflectionHelpers.<Boolean>getField(recovery, "checkRequested"));
            assertTrue(h.<Boolean>get("permissionFailed"));
            advance(1000); h.io.run(); advance(3000); h.io.run(); advance(10000);
            assertEquals(3, MainActivityGoalTest.ShadowClient.reads.size());
            assertTrue(h.io.jobs.isEmpty()); assertNull(h.get("permissionCatalog"));
            h.call("choosePermission");
            h.<NativePermissionMenu>get("permissionMenu").findViewWithTag("retry").performClick();
            MainActivityGoalTest.ShadowClient.response = response(200, catalog("ask", true)); h.io.run();
            assertFalse(h.<Boolean>get("permissionFailed"));
            h.composer().input.setText("Retry succeeded"); assertTrue(h.composer().send.isEnabled());
        }
    }

    @Test public void invalidCatalogsExposeRetryInsteadOfCachingAnEmptySuccess() throws Exception {
        String[] bodies = {"null", "[]", "{}", "{current:'ask',modes:[]}", "{current:'ask',modes:[null]}",
                "{current:'ask',modes:[{id:'ask',available:'true'}]}", "{current:'missing',modes:[{id:'ask',available:true}]}"};
        for (String body : bodies) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.<JSONObject>get("user").put("source_server_id", "fixture-home");
            h.call("invalidatePermissions"); h.call("choosePermission");
            MainActivityGoalTest.ShadowClient.response = new JSONObject().put("status", 200).put("body", body).toString(); h.io.run();
            assertTrue(body, h.<Boolean>get("permissionFailed")); assertNull(h.get("permissionCatalog"));
            h.composer().input.setText("Do not send invalid permissions"); assertFalse(h.composer().send.isEnabled());
            NativePermissionMenu menu = h.get("permissionMenu");
            assertNotNull(menu.findViewWithTag("failed")); assertNotNull(menu.findViewWithTag("retry"));
            menu.findViewWithTag("retry").performClick();
            MainActivityGoalTest.ShadowClient.response = response(200, catalog("ask", true)); h.io.run();
            assertTrue(h.composer().send.isEnabled());
            advance(5000); assertTrue(h.io.jobs.isEmpty());
            assertEquals(2, MainActivityGoalTest.ShadowClient.reads.size());
        }
    }

    @Test public void liveSessionModeChangesRediscoverAndRespectProjectDefaults() throws Exception {
        for (boolean streamed : new boolean[] {false, true}) for (boolean projectDefault : new boolean[] {false, true})
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                JSONObject previous = h.get("chat"); previous.put("permission_mode", "ask").put("updated_at", 1);
                h.call("invalidatePermissions"); openCurrentChat(h);
                MainActivityGoalTest.ShadowClient.response = response(200, catalog("ask", true)); h.io.run();
                h.composer().input.setText("Preserved draft"); assertTrue(h.composer().send.isEnabled());
                JSONObject next = new JSONObject(previous.toString()).put("permission_mode", "auto").put("updated_at", 2);
                ReflectionHelpers.callInstanceMethod(h.activity, "reconcileChatUpdate",
                        ReflectionHelpers.ClassParameter.from(String.class, streamed ? "turn" : "snapshot"),
                        ReflectionHelpers.ClassParameter.from(JSONObject.class, streamed
                                ? next.put("turn", new JSONObject().put("id", "turn-one").put("status", "completed")) : next),
                        ReflectionHelpers.ClassParameter.from(boolean.class, streamed));
                assertEquals(1, h.io.jobs.size()); assertNull(h.get("permissionCatalog"));
                assertEquals("ask", h.<String>get("permission")); assertFalse(h.composer().send.isEnabled());
                String effective = projectDefault ? "ask" : "auto";
                MainActivityGoalTest.ShadowClient.response = response(200, catalog(effective, true)); h.io.run();
                assertEquals(effective, h.<String>get("permission")); assertTrue(h.composer().send.isEnabled());
                assertEquals("Preserved draft", h.composer().input.getText().toString());
                snapshot(h, h.get("chat")); assertTrue(h.io.jobs.isEmpty());
                assertEquals(2, MainActivityGoalTest.ShadowClient.reads.size());
            }
    }

    @Test public void liveModeChangeCancelsAndRejectsThePreviousPermissionReply() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject previous = h.get("chat"); previous.put("permission_mode", "ask").put("updated_at", 1);
            h.call("invalidatePermissions"); openCurrentChat(h);
            spoolnet.ReadRequest old = MainActivityGoalTest.ShadowClient.reads.get(0);
            MainActivityGoalTest.ShadowClient.response = response(200, catalog("ask", true));
            h.io.jobs.remove(0).run();
            snapshot(h, new JSONObject(previous.toString()).put("permission_mode", "auto").put("updated_at", 2));
            org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            assertTrue(MainActivityGoalTest.ShadowClient.canceledReads.contains(old));
            assertNull(h.get("permissionCatalog")); assertTrue(h.<Boolean>get("permissionLoading"));
            MainActivityGoalTest.ShadowClient.response = response(200, catalog("auto", true)); h.io.run();
            assertEquals("auto", h.<String>get("permission"));
            assertTrue(ReflectionHelpers.<Boolean>callInstanceMethod(h.activity, "permissionReady"));
            assertEquals(2, MainActivityGoalTest.ShadowClient.calls.size());
        }
    }

    @Test public void defaultOnlyCatalogUsesTheServerChoiceRatherThanThePreviousMode() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.call("invalidatePermissions"); openCurrentChat(h);
            JSONObject fallback = catalog("auto", true); fallback.remove("current");
            MainActivityGoalTest.ShadowClient.response = response(200, fallback); h.io.run();
            assertEquals("auto", h.<String>get("permission"));
            assertTrue(ReflectionHelpers.<Boolean>callInstanceMethod(h.activity, "permissionReady"));
        }
    }

    @Test public void sessionModeChangesForAnotherBackendDoNotResetTheSelectedCatalog() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.set("backend", "claude");
            h.set("agents", new JSONArray("[{backend:'claude',enabled:true,installed:true}]"));
            JSONObject previous = h.get("chat"); previous.put("permission_mode", "ask").put("updated_at", 1);
            h.call("invalidatePermissions"); openCurrentChat(h);
            MainActivityGoalTest.ShadowClient.response = response(200, catalog("auto", true)); h.io.run();
            snapshot(h, new JSONObject(previous.toString()).put("permission_mode", "auto").put("updated_at", 2));
            assertTrue(h.io.jobs.isEmpty()); assertEquals("auto", h.<String>get("permission"));
            assertEquals(1, MainActivityGoalTest.ShadowClient.reads.size());
        }
    }

    private static void advance(long millis) {
        org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idleFor(Duration.ofMillis(millis));
    }

    @Test public void transientFailuresRetryWithWebBackoffAndNeverSubmitTheDraft() throws Exception {
        for (boolean networkFailure : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.<JSONObject>get("user").put("source_server_id", "fixture-home");
            h.call("invalidatePermissions"); h.composer().input.setText("Do not replay this draft"); openCurrentChat(h);
            MainActivityGoalTest.ShadowClient.response = response(503, new JSONObject().put("error", "Temporary failure"));
            if (networkFailure) MainActivityGoalTest.ShadowClient.readFailure = new IOException("Offline");
            h.io.run();
            assertTrue(h.<Boolean>get("permissionFailed"));
            assertFalse(h.composer().send.isEnabled());
            assertEquals(1, MainActivityGoalTest.ShadowClient.reads.size());
            acceptAgents(h); openCurrentChat(h);
            assertTrue(h.io.jobs.isEmpty());
            advance(1000); h.io.run();
            assertEquals(2, MainActivityGoalTest.ShadowClient.reads.size());
            advance(1000); assertTrue(h.io.jobs.isEmpty());
            advance(2000);
            MainActivityGoalTest.ShadowClient.readFailure = null;
            MainActivityGoalTest.ShadowClient.response = response(200, catalog("ask", true)); h.io.run();
            assertEquals(3, MainActivityGoalTest.ShadowClient.reads.size());
            assertTrue(h.composer().send.isEnabled());
            assertEquals("Do not replay this draft", h.composer().input.getText().toString());
            advance(5000); assertTrue(h.io.jobs.isEmpty());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call -> call.get(0).equals("GET")));
        }
    }

    @Test public void retryBudgetStopsAfterThreeReadsAndClientErrorsDoNotRetry() throws Exception {
        for (int status : new int[] {403, 404, 429, 503}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.<JSONObject>get("user").put("source_server_id", "fixture-home");
            h.call("invalidatePermissions"); openCurrentChat(h);
            MainActivityGoalTest.ShadowClient.response = response(status, new JSONObject().put("error", "Failed")); h.io.run();
            if (status == 503) {
                advance(1000); h.io.run(); advance(3000); h.io.run();
            }
            advance(10000);
            assertTrue(h.io.jobs.isEmpty());
            assertEquals(status == 503 ? 3 : 1, MainActivityGoalTest.ShadowClient.reads.size());
            assertTrue(h.<Boolean>get("permissionFailed"));
            MainActivityGoalTest.ShadowClient.response = response(200, catalog("ask", true));
            h.call("loadPermissions"); h.io.run();
            assertFalse(h.<Boolean>get("permissionFailed"));
            h.composer().input.setText("Manually retried");
            assertTrue(h.composer().send.isEnabled());
        }
    }

    @Test public void timeoutIncludesQueuedWorkAndCancelsItBeforeTheRetry() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.<JSONObject>get("user").put("source_server_id", "fixture-home");
            h.call("invalidatePermissions"); openCurrentChat(h);
            spoolnet.ReadRequest old = MainActivityGoalTest.ShadowClient.reads.get(0);
            advance(25000);
            assertTrue(MainActivityGoalTest.ShadowClient.canceledReads.contains(old));
            assertFalse(h.<Boolean>get("permissionLoading"));
            assertTrue(h.<Boolean>get("permissionFailed"));
            h.io.run();
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            advance(1000);
            MainActivityGoalTest.ShadowClient.response = response(200, catalog("ask", true)); h.io.run();
            h.composer().input.setText("After timeout");
            assertTrue(h.composer().send.isEnabled());
            assertEquals(2, MainActivityGoalTest.ShadowClient.reads.size());
        }
    }

    @Test public void replyThatArrivesAfterTimeoutCannotOverrideTheSuccessfulRetry() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.<JSONObject>get("user").put("source_server_id", "fixture-home");
            h.call("invalidatePermissions"); openCurrentChat(h);
            MainActivityGoalTest.ShadowClient.responder = call -> {
                advance(25000);
                try { return response(200, catalog("auto", true)); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            h.io.run();
            assertNull(h.get("permissionCatalog"));
            assertTrue(h.<Boolean>get("permissionFailed"));
            advance(1000);
            MainActivityGoalTest.ShadowClient.responder = null;
            MainActivityGoalTest.ShadowClient.response = response(200, catalog("ask", true)); h.io.run();
            assertEquals("ask", h.<String>get("permission"));
            assertTrue(ReflectionHelpers.<Boolean>callInstanceMethod(h.activity, "permissionReady"));
        }
    }

    @Test public void switchingBackendOrStoppingCancelsScheduledRetries() throws Exception {
        for (boolean stopping : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.<JSONObject>get("user").put("source_server_id", "fixture-home");
            h.call("invalidatePermissions"); openCurrentChat(h);
            MainActivityGoalTest.ShadowClient.response = response(503, new JSONObject().put("error", "Failed")); h.io.run();
            if (stopping) h.controller.pause().stop();
            else {
                h.<JSONArray>get("agents").put(new JSONObject("{backend:'claude',enabled:true,installed:true}"));
                h.set("backend", "claude"); h.call("invalidatePermissions"); openCurrentChat(h);
            }
            advance(5000);
            assertEquals(stopping ? 1 : 2, MainActivityGoalTest.ShadowClient.reads.size());
            if (stopping) assertTrue(h.io.jobs.isEmpty());
            else {
                assertEquals(1, h.io.jobs.size());
                MainActivityGoalTest.ShadowClient.response = response(200, catalog("ask", true)); h.io.run();
                assertTrue(MainActivityGoalTest.ShadowClient.calls.get(1).get(1).contains("backend=claude"));
            }
        }
    }

    @Test public void stoppingCancelsTheInFlightReadAndInvalidatesItsQueuedWork() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.call("invalidatePermissions"); openCurrentChat(h);
            spoolnet.ReadRequest old = MainActivityGoalTest.ShadowClient.reads.get(0);
            h.controller.pause().stop();
            assertTrue(MainActivityGoalTest.ShadowClient.canceledReads.contains(old));
            h.io.run(); advance(30000);
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            assertTrue(h.io.jobs.isEmpty());
            assertFalse(h.<Boolean>get("permissionLoading"));
        }
    }

    @Test public void failedPermissionSaveIsNeverAutomaticallyReplayed() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.<JSONObject>get("user").put("source_server_id", "fixture-home");
            h.set("permissionCatalog", catalog("ask", true)); h.call("choosePermission");
            h.<NativePermissionMenu>get("permissionMenu").findViewWithTag("option:auto").performClick();
            MainActivityGoalTest.ShadowClient.response = response(503, new JSONObject().put("error", "Failed")); h.io.run();
            advance(5000);
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
            assertEquals("POST", MainActivityGoalTest.ShadowClient.calls.get(0).get(0));
            assertTrue(MainActivityGoalTest.ShadowClient.reads.isEmpty());
            assertTrue(h.io.jobs.isEmpty());
            assertEquals("ask", h.<String>get("permission"));
        }
    }

    @Test public void unavailableAndFailedCatalogsDoNotTriggerAutomaticRequestLoops() throws Exception {
        for (int status : new int[] {200, 500}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.call("invalidatePermissions"); openCurrentChat(h);
            assertEquals(1, h.io.jobs.size());
            MainActivityGoalTest.ShadowClient.response = response(status,
                    status == 200 ? catalog("auto", false) : new JSONObject().put("error", "Unavailable"));
            h.io.run();
            for (int i = 0; i < 3; i++) { openCurrentChat(h); acceptAgents(h); snapshot(h, h.get("chat")); }
            assertTrue(h.io.jobs.isEmpty());
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
            h.composer().input.setText("Do not bypass permissions");
            assertFalse(h.composer().send.isEnabled());
        }
    }

    @Test public void changedConnectionOrLoginCancelsTheReadEvenForTheSameChat() throws Exception {
        for (String epoch : new String[] {"generation", "authEpoch"}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.call("invalidatePermissions"); openCurrentChat(h);
            spoolnet.ReadRequest old = MainActivityGoalTest.ShadowClient.reads.get(0);
            h.set(epoch, h.<Integer>get(epoch) + 1); h.call("ensurePermissions");
            assertTrue(MainActivityGoalTest.ShadowClient.canceledReads.contains(old));
            assertEquals(2, h.io.jobs.size());
            h.io.jobs.remove(0).run();
            org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            MainActivityGoalTest.ShadowClient.response = response(200, catalog("ask", true)); h.io.run();
            h.composer().input.setText("Same chat, new session");
            assertTrue(h.composer().send.isEnabled());
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
        }
    }

    @Test public void latePermissionReplyCannotOverrideTheNextBackend() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.call("invalidatePermissions"); openCurrentChat(h);
            assertEquals(1, h.io.jobs.size());
            MainActivityGoalTest.ShadowClient.response = response(200, catalog("auto", true));
            h.io.jobs.remove(0).run();
            h.<JSONArray>get("agents").put(new JSONObject("{backend:'claude',enabled:true,installed:true}"));
            h.set("backend", "claude"); h.call("invalidatePermissions"); openCurrentChat(h);
            org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            assertNull(h.get("permissionCatalog"));
            assertTrue(h.<Boolean>get("permissionLoading"));
            MainActivityGoalTest.ShadowClient.response = response(200, catalog("ask", true)); h.io.run();
            assertEquals("ask", h.<String>get("permission"));
            assertEquals("/api/permissions?project_id=project-one&backend=claude&chat_id=chat-one",
                    MainActivityGoalTest.ShadowClient.calls.get(1).get(1));
            assertEquals(2, MainActivityGoalTest.ShadowClient.calls.size());
        }
    }

    @Test public void menuChoiceSavesProjectPreferenceBeforeAnyMessage() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.set("permissionCatalog", catalog("ask", true));
            h.call("choosePermission");
            NativePermissionMenu menu = h.get("permissionMenu");
            assertTrue(menu.findViewWithTag("option:auto").performClick());
            assertEquals("ask", h.<String>get("permission"));
            assertTrue(h.<Boolean>get("permissionLoading"));
            assertFalse(ReflectionHelpers.<Boolean>callInstanceMethod(h.activity, "permissionReady"));
            MainActivityGoalTest.ShadowClient.response = response(200, catalog("auto", true));
            h.io.run();
            List<String> call = MainActivityGoalTest.ShadowClient.calls.get(0);
            assertEquals("POST", call.get(0));
            assertEquals("/api/permissions?project_id=project-one&backend=codex&chat_id=chat-one", call.get(1));
            assertEquals("auto", new JSONObject(call.get(2)).getString("mode"));
            assertEquals("test-csrf", call.get(3));
            assertEquals("auto", h.<String>get("permission"));
            assertFalse(h.<Boolean>get("permissionLoading"));
            assertTrue(ReflectionHelpers.<Boolean>callInstanceMethod(h.activity, "permissionReady"));
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());

            // Existing turn metadata must not override the project's latest choice.
            h.set("permission", "ask");
            h.call("loadPermissions"); h.io.run();
            assertEquals("auto", h.<String>get("permission"));
            // The same read works for a new chat without a chat_id.
            h.set("chatID", ""); h.set("chat", null); h.set("permission", "");
            h.call("loadPermissions"); h.io.run();
            assertEquals("auto", h.<String>get("permission"));
            assertEquals("/api/permissions?project_id=project-one&backend=codex", MainActivityGoalTest.ShadowClient.calls.get(2).get(1));
        }
    }

    @Test public void rejectedSaveKeepsPreviousChoiceAndUnavailablePreferenceBlocksSending() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.set("permissionCatalog", catalog("ask", true));
            h.call("choosePermission");
            NativePermissionMenu menu = h.get("permissionMenu");
            menu.findViewWithTag("option:auto").performClick();
            MainActivityGoalTest.ShadowClient.response = response(500, new JSONObject().put("error", "Could not save preferences"));
            h.io.run();
            assertEquals("ask", h.<String>get("permission"));
            assertFalse(h.<Boolean>get("permissionLoading"));
            assertTrue(ReflectionHelpers.<Boolean>callInstanceMethod(h.activity, "permissionReady"));

            MainActivityGoalTest.ShadowClient.response = response(200, catalog("auto", false));
            h.call("loadPermissions"); h.io.run();
            assertEquals("auto", h.<String>get("permission"));
            assertFalse(ReflectionHelpers.<Boolean>callInstanceMethod(h.activity, "permissionReady"));
            h.composer().input.setText("Do not send unavailable mode");
            assertFalse(h.composer().send.isEnabled());
            assertEquals(2, MainActivityGoalTest.ShadowClient.calls.size());
        }
    }

    @Test public void navigatingDuringSaveRefreshesTheNextChatAfterCommit() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.set("permissionCatalog", catalog("ask", true));
            h.call("choosePermission");
            NativePermissionMenu menu = h.get("permissionMenu");
            menu.findViewWithTag("option:auto").performClick();
            Runnable saving = h.io.jobs.remove(0);
            h.set("chatID", ""); h.set("chat", null); h.set("permission", "");
            h.set("selectionEpoch", h.<Integer>get("selectionEpoch") + 1);
            h.call("invalidatePermissions");
            h.call("loadPermissions");
            MainActivityGoalTest.ShadowClient.response = response(200, catalog("ask", true));
            h.io.run();
            assertEquals("ask", h.<String>get("permission"));
            assertFalse(ReflectionHelpers.<Boolean>callInstanceMethod(h.activity, "permissionReady"));
            MainActivityGoalTest.ShadowClient.response = response(200, catalog("auto", true));
            saving.run();
            org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            h.io.run();
            assertEquals("auto", h.<String>get("permission"));
            assertTrue(ReflectionHelpers.<Boolean>callInstanceMethod(h.activity, "permissionReady"));
        }
    }
}
