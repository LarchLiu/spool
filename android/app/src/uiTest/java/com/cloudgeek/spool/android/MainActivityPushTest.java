package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.app.NotificationManager;
import android.content.Intent;
import android.os.Build;
import android.os.Looper;
import java.time.Duration;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;
import org.robolectric.util.ReflectionHelpers;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivityPushTest {
    private void enable(MainActivityGoalTest.Harness h) {
        NativePush.prefs(h.activity).edit().putBoolean("enabled", true).commit();
        if (Build.VERSION.SDK_INT >= 33) Shadows.shadowOf(RuntimeEnvironment.getApplication()).grantPermissions(android.Manifest.permission.POST_NOTIFICATIONS);
    }
    private JSONObject notice(MainActivityGoalTest.Harness h, String server, String account) throws Exception {
        enable(h);
        JSONObject route = NativePush.route(h.activity, server, account, "Test server", "https://fixture.invalid");
        JSONObject note = new JSONObject().put("id", "event-push-test").put("user", account).put("chat", "chat-two")
                .put("peer", "").put("kind", "completed").put("title", "Task completed").put("body", "Open Spool").put("sent_at", System.currentTimeMillis());
        assertTrue(NativePush.receive(h.activity, new NativePushTest().encrypt(route, note)));
        return new JSONObject(note.toString()).put("server", server).put("route", route.getString("route"));
    }
    private void click(MainActivityGoalTest.Harness h, JSONObject note) {
        Intent intent = new Intent().setAction(NativePush.OPEN).putExtra("notice", NativePush.tag(note));
        ReflectionHelpers.callInstanceMethod(h.activity, "onNewIntent", ReflectionHelpers.ClassParameter.from(Intent.class, intent));
    }
    private void navigation(MainActivityGoalTest.Harness h, boolean includeTarget) throws Exception {
        JSONArray projects = new JSONArray().put(new JSONObject().put("id", "project-one").put("name", "First"))
                .put(new JSONObject().put("id", "project-two").put("name", "Second"));
        JSONArray chats = new JSONArray().put(h.chat("chat-one").put("project_id", "project-one").put("updated_at", 2));
        if (includeTarget) chats.put(h.chat("chat-two").put("project_id", "project-two").put("updated_at", 1));
        ReflectionHelpers.callInstanceMethod(h.activity, "acceptNavigation", ReflectionHelpers.ClassParameter.from(JSONObject.class,
                new JSONObject().put("projects", projects).put("chats", chats)));
    }
    private void event(MainActivityGoalTest.Harness h, String kind, JSONObject note) {
        ReflectionHelpers.callInstanceMethod(h.activity, "applyWorkspaceEvent", ReflectionHelpers.ClassParameter.from(String.class, kind),
                ReflectionHelpers.ClassParameter.from(Object.class, note), ReflectionHelpers.ClassParameter.from(int.class, h.<Integer>get("workspaceEpoch")));
    }
    @Test public void clickOpensTheOwnedConversationAndClearsItsNotification() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            try {
                navigation(h, true);
                ReflectionHelpers.callInstanceMethod(h.activity, "openPeople", ReflectionHelpers.ClassParameter.from(String.class, "user-bob"));
                assertNotNull(h.get("peoplePanel"));
                String server = h.<ServerProfiles>get("serverProfiles").selected;
                MainActivityGoalTest.ShadowClient.responder = call -> readTarget(h, call, false);
                JSONObject note = notice(h, server, "alice");
                click(h, note);
                h.io.run();
                assertEquals("chat-two", h.<String>get("chatID"));
                assertEquals("project-two", h.<String>get("projectID"));
                assertNull(h.get("peoplePanel"));
                assertEquals("", h.<NativePeopleModel>get("inbox").active);
                assertNull(h.get("pushReturn"));
                assertEquals(0, h.activity.getSystemService(NotificationManager.class).getActiveNotifications().length);
            } finally { NativePush.prefs(h.activity).edit().clear().commit(); }
        }
    }
    @Test public void clickSwitchesToItsServerAndWaitsForTheMatchingLogin() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            ServerProfiles profiles = h.get("serverProfiles");
            ServerProfiles.Server other = profiles.add("Other server");
            try {
                JSONObject note = notice(h, other.id, "other-user");
                click(h, note);
                assertEquals(other.id, profiles.selected);
                assertNotNull("The target remains pending until its login is restored", h.get("pushReturn"));
                h.set("user", new JSONObject().put("id", "other-user"));
                h.set("client", new spoolnet.Client("unused", "https://fixture.invalid"));
                h.set("routeLoginRequired", false); h.set("restoringSession", false);
                MainActivityGoalTest.ShadowClient.responder = call -> readTarget(h, call, true);
                h.call("openPushReturn");
                assertNotNull("Login alone cannot authorize a chat", h.get("pushReturn"));
                navigation(h, false);
                Shadows.shadowOf(Looper.getMainLooper()).idle();
                drain(h.io);
                assertEquals("chat-two", h.<String>get("chatID"));
                assertEquals("project-two", h.<String>get("projectID"));
                assertNull(h.get("pushReturn"));
            } finally { NativePush.prefs(h.activity).edit().clear().commit(); }
        }
    }
    private String readTarget(MainActivityGoalTest.Harness h, java.util.List<String> call, boolean hidden) {
        try {
            if (!call.get(1).equals("/api/chats/chat-two")) return result(200);
            assertEquals("GET", call.get(0));
            JSONObject chat = h.chat("chat-two").put("project_id", "project-two");
            if (hidden) chat.put("origin_kind", "agent_delegation").put("can_edit", false);
            return result(200, chat);
        } catch (Exception error) { throw new AssertionError(error); }
    }
    @Test public void hiddenDelegationOpensOnlyAfterTheChatReadAuthorizesIt() throws Exception {
        for (int status : new int[] {200, 403, 404}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            try {
                String server = h.<ServerProfiles>get("serverProfiles").selected;
                MainActivityGoalTest.ShadowClient.responder = call -> status == 200 ? readTarget(h, call, true) : result(status);
                click(h, notice(h, server, "alice"));
                assertNotNull(h.get("pushReturn"));
                navigation(h, status == 403);
                Shadows.shadowOf(Looper.getMainLooper()).idle();
                h.call("openPushReturn");
                assertEquals("chat-one", h.<String>get("chatID"));
                assertNull(MainActivityGoalTest.ShadowClient.chatListener);
                h.io.run();
                assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).equals("/api/chats/chat-two")).count());
                assertEquals(status == 200 ? "chat-two" : "chat-one", h.<String>get("chatID"));
                if (status == 200) {
                    assertEquals("project-two", h.<String>get("projectID"));
                    assertEquals(1, h.<JSONArray>get("chats").length());
                }
                assertNull(h.get("pushReturn"));
            } finally { NativePush.prefs(h.activity).edit().clear().commit(); }
        }
    }
    @Test public void anInFlightChatReadCannotOpenAfterItsNotificationRouteIsRevoked() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            try {
                String server = h.<ServerProfiles>get("serverProfiles").selected;
                navigation(h, false);
                MainActivityGoalTest.ShadowClient.responder = call -> {
                    String response = readTarget(h, call, true);
                    NativePush.prefs(h.activity).edit().clear().commit();
                    return response;
                };
                click(h, notice(h, server, "alice"));
                h.io.run();
                assertEquals("chat-one", h.<String>get("chatID"));
                assertNull(h.get("pushReturn"));
            } finally { NativePush.prefs(h.activity).edit().clear().commit(); }
        }
    }
    @Test public void trustedStartupKeepsTheRouteUntilTheSourceIsConfirmedRevoked() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            try {
                ServerProfiles profiles = h.get("serverProfiles");
                ServerProfiles.Server source = profiles.active(), trusted = profiles.add("Trusted server");
                trusted.federationSource = source.id;
                trusted.federationTarget = "trusted-target";
                trusted.federationAccount = NativeFederation.accountKey("alice", "test-csrf");
                JSONObject note = notice(h, trusted.id, "trusted-user");
                h.call("renderNavigation");
                click(h, note);
                assertEquals(source.id, profiles.selected);
                assertNotNull(h.get("pushReturn"));
                assertTrue(NativePush.currentRoute(h.activity, trusted.id, note.getString("route")));
                source.enabled = false;
                h.call("renderNavigation");
                Shadows.shadowOf(Looper.getMainLooper()).idle();
                assertFalse(NativePush.currentRoute(h.activity, trusted.id, note.getString("route")));
                assertTrue(NativePush.revoking(h.activity, note.getString("route")));
                assertNull(h.get("pushReturn"));
            } finally { NativePush.prefs(h.activity).edit().clear().commit(); }
        }
    }
    @Test public void aCoveredTaskRemainsUnreadAndClosingTheOverlayUpdatesPushVisibility() throws Exception {
        for (boolean people : new boolean[] {false, true}) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                try {
                    enable(h);
                    String server = h.<ServerProfiles>get("serverProfiles").selected;
                    JSONObject route = NativePush.route(h.activity, server, "alice", "Home", "https://fixture.invalid");
                    h.controller.windowFocusChanged(true);
                    assertTrue(h.activity.hasWindowFocus());
                    if (people) ReflectionHelpers.callInstanceMethod(h.activity, "openPeople", ReflectionHelpers.ClassParameter.from(String.class, "user-bob"));
                    else h.call("openSidebar");
                    NativePushTest payload = new NativePushTest();
                    JSONObject task = payload.note("event-covered", "completed", "alice").put("chat", "chat-one");
                    event(h, "session_notification", task);
                    NativeSessionNotifications states = h.get("sessionNotifications");
                    assertEquals("completed", states.kind("chat-one"));
                    assertTrue(NativePush.receive(h.activity, payload.encrypt(route, task)));
                    h.call(people ? "closePeople" : "closeDrawer");
                    assertEquals("", states.kind("chat-one"));
                    JSONObject visible = payload.note("event-visible", "completed", "alice").put("chat", "chat-one");
                    assertFalse(NativePush.receive(h.activity, payload.encrypt(route, visible)));
                    if (people) {
                        JSONObject dm = payload.note("event-message", "direct_message", "alice").put("chat", "").put("peer", "user-bob");
                        assertTrue(NativePush.receive(h.activity, payload.encrypt(route, dm)));
                    }
                } finally { NativePush.prefs(h.activity).edit().clear().commit(); }
            }
        }
    }
    private String result(int status) { return result(status, new JSONObject()); }
    private String result(int status, JSONObject body) {
        try { return new JSONObject().put("status", status).put("body", body.toString()).toString(); }
        catch (Exception error) { throw new AssertionError(error); }
    }
    private JSONObject config(String project, String sender, String key) {
        try { return new JSONObject().put("project_id", project).put("sender_id", sender)
                .put("application_id", "1:" + sender + ":android:abcd1234").put("api_key", key); }
        catch (Exception error) { throw new AssertionError(error); }
    }
    private JSONObject body(java.util.List<String> call) {
        try { return new JSONObject(call.get(2)); }
        catch (Exception error) { throw new AssertionError(error); }
    }
    private static final class FakeTokens implements NativePush.TokenProvider {
        final java.util.List<NativePush.FirebaseConfig> requests = new java.util.ArrayList<>();
        final java.util.List<NativePush.FirebaseConfig> deletes = new java.util.ArrayList<>();
        com.google.android.gms.tasks.Task<String> pending;
        @Override public com.google.android.gms.tasks.Task<String> get(android.content.Context context, NativePush.FirebaseConfig config) {
            requests.add(config);
            if (pending != null) return pending;
            return com.google.android.gms.tasks.Tasks.forResult(token(config.projectID(), config.apiKey(), deletes.contains(config)));
        }
        @Override public com.google.android.gms.tasks.Task<Void> delete(android.content.Context context, NativePush.FirebaseConfig config) {
            deletes.add(config);
            return com.google.android.gms.tasks.Tasks.forResult(null);
        }
    }
    private static String token(String project, String apiKey, boolean renewed) { return project + ":" + apiKey + (renewed ? ":renewed" : ""); }
    private void drain(MainActivityGoalTest.Queue worker) {
        int budget = 20;
        while (!worker.jobs.isEmpty()) {
            assertTrue("Push tasks must settle", --budget > 0);
            worker.jobs.remove(0).run();
            Shadows.shadowOf(Looper.getMainLooper()).idle();
        }
    }
    private ServerProfiles.Server addLogin(MainActivityGoalTest.Harness h, MainActivityGoalTest.ShadowClient[] shadow) throws Exception {
        ServerProfiles.Server server = h.<ServerProfiles>get("serverProfiles").add("Work");
        server.plan = new ConnectionPlan("https://work.invalid", "", ConnectionMode.DIRECT, true);
        spoolnet.Client other = new spoolnet.Client("unused", "https://work.invalid");
        shadow[0] = org.robolectric.shadow.api.Shadow.extract(other);
        Object runtime = ReflectionHelpers.callConstructor(Class.forName(MainActivity.class.getName() + "$ServerRuntime"));
        ConnectionRouter.Session session = new ConnectionRouter.Session("work-user", "{csrf:'work-csrf'}");
        ConnectionRecovery.Snapshot healthy = new ConnectionRecovery.Snapshot("Running", "Verified", "", "", "");
        ReflectionHelpers.setField(runtime, "candidate", new ConnectionRouter.Candidate<>(server.plan.ordered(null).get(0), other, healthy, session));
        shadow[0].responseAge = 0;
        h.<java.util.Map<String, Object>>get("serverRuntimes").put(server.id, runtime);
        // The test inserts an already authenticated background login without a router.
        ReflectionHelpers.setField(runtime, "router", new ConnectionRouter<>(Runnable::run, Runnable::run, new ConnectionRouter.Backend<spoolnet.Client>() {
            public spoolnet.Client open(ConnectionPlan.Endpoint endpoint) { throw new AssertionError("Unexpected fixture connection"); }
            public ConnectionRecovery.Snapshot health(spoolnet.Client client) { return null; }
            public ConnectionRouter.Session session(spoolnet.Client client) { return session; }
            public String login(spoolnet.Client client) { return ""; }
            public void close(spoolnet.Client client) {}
        }));
        return server;
    }
    private MainActivityGoalTest.Queue pushQueue(MainActivityGoalTest.Harness h) {
        MainActivityGoalTest.Queue queue = new MainActivityGoalTest.Queue();
        h.set("pushWorker", queue);
        return queue;
    }
    @Test public void optedOutRouteRetriesAfterFailureAndAfterActivityRecreation() throws Exception {
        String route, persisted;
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            enable(h);
            route = NativePush.route(h.activity, "legacy", "alice", "Home", "https://fixture.invalid").getString("route");
            MainActivityGoalTest.Queue worker = pushQueue(h);
            MainActivityGoalTest.ShadowClient.responder = call -> result(503);
            NativePush.prefs(h.activity).edit().putBoolean("enabled", false).commit();
            h.call("syncPushSubscriptions"); worker.run();
            assertTrue(NativePush.revoking(h.activity, route));
            assertFalse(NativePush.currentRoute(h.activity, "legacy", route));
            h.call("syncPushSubscriptions");
            assertTrue(worker.jobs.isEmpty());
            persisted = NativePush.prefs(h.activity).getString("revoke:" + route, "");
            assertFalse(persisted.isEmpty());
            NativePush.prefs(h.activity).edit().clear().commit();
        }
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            try {
                // Reload the persisted app state after constructing the isolated fixture.
                NativePush.prefs(h.activity).edit().putString("revoke:" + route, persisted).commit();
                MainActivityGoalTest.Queue worker = pushQueue(h);
                // Recovery follows the authenticated server/account, not the profile UUID.
                ServerProfiles profiles = h.get("serverProfiles");
                profiles.selected = profiles.add("Re-added server").id;
                MainActivityGoalTest.ShadowClient.responder = call -> {
                    assertEquals("/api/push/android/unsubscribe", call.get(1));
                    return result(404);
                };
                h.call("syncPushSubscriptions"); worker.run();
                assertFalse(NativePush.revoking(h.activity, route));
            } finally { NativePush.prefs(h.activity).edit().clear().commit(); }
        }
    }
    @Test public void sameRegistrationIsRevalidatedAndFailuresAreRetried() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            try {
                enable(h);
                FakeTokens tokens = new FakeTokens(); h.set("pushTokens", new NativePush.Tokens(tokens));
                MainActivityGoalTest.Queue worker = pushQueue(h);
                JSONObject project = config("project-home", "100", "homeKey");
                MainActivityGoalTest.ShadowClient.responder = call -> result(200, call.get(1).endsWith("/config") ? project : new JSONObject());
                h.call("syncPushSubscriptions"); drain(worker);
                assertTrue(ReflectionHelpers.<String>callInstanceMethod(h.activity, "pushSettingsStatus").contains(h.activity.getString(R.string.push_ready)));
                h.call("syncPushSubscriptions");
                assertTrue(worker.jobs.isEmpty());
                // Shift Android's monotonic test clock without executing unrelated timers.
                org.robolectric.shadows.ShadowSystemClock.advanceBy(Duration.ofMinutes(15));
                MainActivityGoalTest.ShadowClient.responder = call -> call.get(1).endsWith("/config") ? result(200, project) : result(503);
                h.call("syncPushSubscriptions"); drain(worker);
                assertTrue(ReflectionHelpers.<String>callInstanceMethod(h.activity, "pushSettingsStatus").contains(h.activity.getString(R.string.push_unavailable)));
                assertEquals(2, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).equals("/api/push/android/subscribe")).count());
                assertEquals(2, tokens.requests.size());
                assertTrue(tokens.deletes.isEmpty());
            } finally { NativePush.prefs(h.activity).edit().clear().commit(); }
        }
    }
    @Test public void independentRelayProjectsCanRecoverAndChangeWithoutCrossingTokens() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            try {
                enable(h);
                NativePush.prefs(h.activity).edit().putString("token", "legacy-global-token").commit();
                FakeTokens tokens = new FakeTokens(); h.set("pushTokens", new NativePush.Tokens(tokens));
                MainActivityGoalTest.Queue worker = pushQueue(h);
                MainActivityGoalTest.ShadowClient[] shadows = new MainActivityGoalTest.ShadowClient[1];
                ServerProfiles.Server work = addLogin(h, shadows);
                java.util.List<JSONObject> homeSubscriptions = new java.util.ArrayList<>(), workSubscriptions = new java.util.ArrayList<>();
                JSONObject[] homeConfig = {config("project-home", "100", "homeKey")};
                MainActivityGoalTest.ShadowClient.responder = call -> {
                    assertEquals("test-csrf", call.get(3));
                    if (call.get(1).endsWith("/config")) {
                        assertEquals(h.activity.getPackageName(), body(call).optString("package"));
                        return result(200, homeConfig[0]);
                    }
                    assertEquals("/api/push/android/subscribe", call.get(1));
                    homeSubscriptions.add(body(call));
                    return result(200);
                };
                shadows[0].responses = call -> { assertEquals("/api/push/android/config", call.get(1)); return result(503); };
                h.call("syncPushSubscriptions"); drain(worker);
                assertEquals(1, tokens.requests.size());
                assertEquals("project-home", homeSubscriptions.get(0).optString("project_id"));
                assertEquals(token("project-home", "homeKey", false), homeSubscriptions.get(0).optString("token"));
                assertTrue(ReflectionHelpers.<String>callInstanceMethod(h.activity, "pushSettingsStatus").contains("Work: " + h.activity.getString(R.string.push_unavailable)));

                int[] workStatus = {200};
                shadows[0].responses = call -> {
                    assertEquals("work-csrf", call.get(3));
                    if (call.get(1).endsWith("/config")) return result(200, config("project-work", "200", "workKey"));
                    assertEquals("/api/push/android/subscribe", call.get(1));
                    workSubscriptions.add(body(call));
                    return result(workStatus[0]);
                };
                org.robolectric.shadows.ShadowSystemClock.advanceBy(Duration.ofMinutes(1));
                h.call("syncPushSubscriptions"); drain(worker);
                assertEquals(1, homeSubscriptions.size());
                assertEquals(1, workSubscriptions.size());
                assertEquals("project-work", workSubscriptions.get(0).optString("project_id"));
                assertEquals(token("project-work", "workKey", false), workSubscriptions.get(0).optString("token"));

                String homeRoute = homeSubscriptions.get(0).getString("route");
                JSONObject oldHome = NativePush.object(NativePush.prefs(h.activity).getString("route:" + homeRoute, ""));
                NativePushTest payload = new NativePushTest();
                var oldMessage = payload.encrypt(oldHome, payload.note("event-old-project", "completed", "alice"));
                homeConfig[0] = config("project-next", "300", "nextKey");
                workStatus[0] = 410;
                org.robolectric.shadows.ShadowSystemClock.advanceBy(Duration.ofMinutes(15));
                h.call("syncPushSubscriptions"); drain(worker);
                assertEquals(homeRoute, homeSubscriptions.get(1).getString("route"));
                assertNotEquals(homeSubscriptions.get(0).getString("key"), homeSubscriptions.get(1).getString("key"));
                assertEquals("project-next", homeSubscriptions.get(1).getString("project_id"));
                assertEquals(token("project-next", "nextKey", false), homeSubscriptions.get(1).getString("token"));
                assertFalse(NativePush.receive(h.activity, oldMessage));
                assertEquals(java.util.List.of("project-work"), tokens.deletes.stream().map(NativePush.FirebaseConfig::projectID).toList());
                assertEquals(workSubscriptions.get(0).getString("route"), workSubscriptions.get(1).getString("route"));
                assertEquals(workSubscriptions.get(0).getString("key"), workSubscriptions.get(1).getString("key"));
                assertTrue(NativePush.currentRoute(h.activity, work.id, workSubscriptions.get(1).getString("route")));

                org.robolectric.shadows.ShadowSystemClock.advanceBy(Duration.ofMinutes(1));
                workStatus[0] = 409; // A project mismatch is not an expired token.
                h.call("syncPushSubscriptions"); drain(worker);
                assertEquals(token("project-work", "workKey", true), workSubscriptions.get(2).getString("token"));
                assertEquals(1, tokens.deletes.size());
                assertEquals(2, homeSubscriptions.size());
            } finally { NativePush.prefs(h.activity).edit().clear().commit(); }
        }
    }
    @Test public void optInAndPermissionGateTokensAndLateCallbacksCannotResubscribe() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            try {
                FakeTokens tokens = new FakeTokens(); h.set("pushTokens", new NativePush.Tokens(tokens));
                MainActivityGoalTest.Queue worker = pushQueue(h);
                Shadows.shadowOf(h.activity.getSystemService(NotificationManager.class)).setNotificationsEnabled(false);
                h.call("syncPushSubscriptions"); assertTrue(worker.jobs.isEmpty());
                enable(h);
                h.call("syncPushSubscriptions"); assertTrue(worker.jobs.isEmpty());
                assertTrue(tokens.requests.isEmpty());
                Shadows.shadowOf(h.activity.getSystemService(NotificationManager.class)).setNotificationsEnabled(true);
                var pending = new com.google.android.gms.tasks.TaskCompletionSource<String>();
                tokens.pending = pending.getTask();
                MainActivityGoalTest.ShadowClient.responder = call -> {
                    if (call.get(1).endsWith("/config")) return result(200, config("project-home", "100", "homeKey"));
                    assertEquals("/api/push/android/unsubscribe", call.get(1));
                    return result(200);
                };
                h.call("syncPushSubscriptions"); drain(worker);
                assertEquals(1, tokens.requests.size());
                NativePush.prefs(h.activity).edit().putBoolean("enabled", false).commit();
                h.call("syncPushSubscriptions"); drain(worker);
                pending.setResult("late-token"); Shadows.shadowOf(Looper.getMainLooper()).idle();
                assertTrue(worker.jobs.isEmpty());
                assertTrue(tokens.deletes.isEmpty());
            } finally { NativePush.prefs(h.activity).edit().clear().commit(); }
        }
    }
    @Test public void logoutRevokesTheStoredRouteAndOldClick() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            try {
                String server = h.<ServerProfiles>get("serverProfiles").selected;
                JSONObject note = notice(h, server, "alice");
                h.call("forgetAccount");
                click(h, note);
                assertNull(h.get("pushReturn"));
                assertEquals("chat-one", h.<String>get("chatID"));
                assertTrue(NativePush.prefs(h.activity).getString("server:" + server, "").isEmpty());
            } finally { NativePush.prefs(h.activity).edit().clear().commit(); }
        }
    }
}
