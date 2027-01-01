package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.app.NotificationManager;
import android.content.Context;
import android.content.Intent;
import android.os.Build;
import android.util.Base64;
import java.nio.charset.StandardCharsets;
import java.util.Map;
import javax.crypto.Cipher;
import javax.crypto.spec.GCMParameterSpec;
import javax.crypto.spec.SecretKeySpec;
import org.json.JSONObject;
import org.junit.After;
import org.junit.Before;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
public class NativePushTest {
    private final Context context = RuntimeEnvironment.getApplication();
    private static final int B64 = Base64.URL_SAFE | Base64.NO_PADDING | Base64.NO_WRAP;
    @Before public void setup() {
        NativePush.prefs(context).edit().clear().putBoolean("enabled", true).commit();
        NativePush.listener = null; NativePush.view(NativePush.Viewed.NONE);
        context.getSystemService(NotificationManager.class).cancelAll();
        Shadows.shadowOf(context.getSystemService(NotificationManager.class)).setNotificationsEnabled(true);
        if (Build.VERSION.SDK_INT >= 33) Shadows.shadowOf(RuntimeEnvironment.getApplication()).grantPermissions(android.Manifest.permission.POST_NOTIFICATIONS);
    }
    @After public void cleanup() {
        NativePush.listener = null; NativePush.view(NativePush.Viewed.NONE);
        NativePush.prefs(context).edit().clear().commit(); context.getSystemService(NotificationManager.class).cancelAll();
    }
    JSONObject note(String id, String kind, String user) throws Exception {
        return new JSONObject().put("id", id).put("user", user).put("chat", "chat-12345678").put("peer", "")
                .put("kind", kind).put("title", "Task result").put("body", "Open Spool").put("sent_at", System.currentTimeMillis());
    }
    Map<String, String> encrypt(JSONObject route, JSONObject note) throws Exception {
        byte[] iv = new byte[12]; new java.security.SecureRandom().nextBytes(iv);
        Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
        cipher.init(Cipher.ENCRYPT_MODE, new SecretKeySpec(Base64.decode(route.getString("key"), B64), "AES"), new GCMParameterSpec(128, iv));
        cipher.updateAAD(route.getString("route").getBytes(StandardCharsets.UTF_8));
        byte[] encrypted = cipher.doFinal(note.toString().getBytes(StandardCharsets.UTF_8)), all = new byte[12 + encrypted.length];
        System.arraycopy(iv, 0, all, 0, 12); System.arraycopy(encrypted, 0, all, 12, encrypted.length);
        return Map.of("route", route.getString("route"), "payload", Base64.encodeToString(all, B64));
    }
    @Test public void namedProjectTokenRevalidationReplacesOnlyTheRotatedRegistration() {
        var first = new NativePush.FirebaseConfig("1:100:android:abcd1234", "oneKey", "project-one", "100");
        var second = new NativePush.FirebaseConfig("1:200:android:abcd1234", "twoKey", "project-two", "200");
        Map<NativePush.FirebaseConfig, String> latest = new java.util.HashMap<>(Map.of(first, "first-token", second, "second-token"));
        var deletes = new java.util.ArrayList<NativePush.FirebaseConfig>();
        var tokens = new NativePush.Tokens(new NativePush.TokenProvider() {
            public com.google.android.gms.tasks.Task<String> get(Context context, NativePush.FirebaseConfig config) {
                return com.google.android.gms.tasks.Tasks.forResult(latest.get(config));
            }
            public com.google.android.gms.tasks.Task<Void> delete(Context context, NativePush.FirebaseConfig config) {
                deletes.add(config); return com.google.android.gms.tasks.Tasks.forResult(null);
            }
        });
        var oldFirst = tokens.get(context, first).getResult();
        var other = tokens.get(context, second).getResult();
        assertSame(oldFirst, tokens.get(context, first).getResult());
        latest.put(first, "rotated-first-token");
        var replacement = tokens.get(context, first).getResult();
        assertEquals("rotated-first-token", replacement.token());
        assertFalse(tokens.current(oldFirst)); assertTrue(tokens.current(replacement)); assertTrue(tokens.current(other));
        assertSame(other, tokens.get(context, second).getResult());
        tokens.renew(context, oldFirst);
        assertTrue("A stale token response must not delete a replacement or another project's token", deletes.isEmpty());
        assertTrue(com.google.firebase.FirebaseApp.getApps(context).isEmpty());
    }

    @Test public void persistedDataMessagesReachTheServiceWithNoFirebaseApp() throws Exception {
        assertTrue(com.google.firebase.FirebaseApp.getApps(context).isEmpty());
        JSONObject first = NativePush.route(context, "server-a", "user-alice", "Home", "https://home.example");
        JSONObject second = NativePush.route(context, "server-b", "user-bobbb", "Work", "https://work.example");
        var legacy = encrypt(first, note("event-legacy", "completed", "user-alice"));
        first = NativePush.bindProject(context, "server-a", first.getString("route"), "project-one", "");
        second = NativePush.bindProject(context, "server-b", second.getString("route"), "project-two", "");
        assertFalse(NativePush.receive(context, legacy));
        var controller = org.robolectric.Robolectric.buildService(SpoolMessagingService.class).create();
        try {
            controller.get().onMessageReceived(new com.google.firebase.messaging.RemoteMessage.Builder("device-token-one")
                    .setData(encrypt(first, note("event-cold-one", "completed", "user-alice"))).build());
            controller.get().onMessageReceived(new com.google.firebase.messaging.RemoteMessage.Builder("device-token-two")
                    .setData(encrypt(second, note("event-cold-two", "failed", "user-bobbb"))).build());
            assertEquals(2, context.getSystemService(NotificationManager.class).getActiveNotifications().length);
            assertTrue(com.google.firebase.FirebaseApp.getApps(context).isEmpty());
        } finally { controller.destroy(); }
    }
    private Intent pushIntent(JSONObject note) {
        return new Intent().setAction(NativePush.OPEN).putExtra("notice", NativePush.tag(note))
                .setData(android.net.Uri.parse("spool-push:" + note.optString("route") + ":" + note.optString("id")));
    }
    @Test public void muteRejectsValidEventsAndClicksEvenBeforeRouteCleanup() throws Exception {
        JSONObject route = NativePush.route(context, "server-a", "user-alice", "Home", "https://home.example");
        JSONObject delivered = note("event-first", "completed", "user-alice");
        assertTrue(NativePush.receive(context, encrypt(route, delivered)));
        JSONObject saved = NativePush.pending(context, "server-a").get(0);
        assertTrue(NativePush.currentNotice(context, saved));
        Intent click = pushIntent(saved);
        assertNotNull(NativePush.target(context, click));
        Map<String, String> next = encrypt(route, note("event-later", "completed", "user-alice").put("sent_at", delivered.getLong("sent_at") + 1));

        // Leave the route and notice valid to isolate the mute guard from removal.
        NativePush.prefs(context).edit().putBoolean("muted:server-a", true).commit();
        assertTrue(NativePush.currentRoute(context, "server-a", route.getString("route")));
        assertEquals(1, NativePush.pending(context, "server-a").size());
        assertFalse(NativePush.currentNotice(context, saved));
        assertNull(NativePush.target(context, click));
        assertFalse(NativePush.receive(context, next));
        NativePush.prefs(context).edit().remove("muted:server-a").commit();
        assertTrue(NativePush.receive(context, next));
        assertNull("Old clicks must not open newer events with the same tag", NativePush.target(context, click));
    }
    @Test public void failedMuteWriteRestoresTheLiveRouteAndNotification() throws Exception {
        JSONObject route = NativePush.route(context, "server-a", "user-alice", "Home", "https://home.example");
        assertTrue(NativePush.receive(context, encrypt(route, note("event-live", "completed", "user-alice"))));
        JSONObject saved = NativePush.pending(context, "server-a").get(0);
        android.content.SharedPreferences prefs = NativePush.prefs(context);
        java.util.Map<String, ?> before = prefs.getAll();
        java.util.concurrent.atomic.AtomicBoolean failNext = new java.util.concurrent.atomic.AtomicBoolean(true);
        Class<android.content.SharedPreferences> type = android.content.SharedPreferences.class;
        Class<android.content.SharedPreferences.Editor> editorType = android.content.SharedPreferences.Editor.class;
        android.content.SharedPreferences failing = type.cast(java.lang.reflect.Proxy.newProxyInstance(type.getClassLoader(),
                new Class<?>[]{type}, (proxy, method, args) -> {
                    if (!method.getName().equals("edit")) return method.invoke(prefs, args);
                    var editor = prefs.edit();
                    return java.lang.reflect.Proxy.newProxyInstance(editorType.getClassLoader(), new Class<?>[]{editorType}, (wrapped, operation, values) -> {
                        Object result = operation.invoke(editor, values);
                        if (operation.getName().equals("commit") && failNext.getAndSet(false)) return false;
                        return result == editor ? wrapped : result;
                    });
                }));
        assertFalse(NativePush.setServerEnabled(context, failing, "server-a", false));
        assertEquals(before, prefs.getAll());
        assertTrue(NativePush.currentNotice(context, saved));
        assertEquals(1, context.getSystemService(NotificationManager.class).getActiveNotifications().length);
        assertTrue(NativePush.setServerEnabled(context, "server-a", false));
        assertTrue(NativePush.revoking(context, route.getString("route")));
        assertFalse(NativePush.currentNotice(context, saved));
        assertEquals(0, context.getSystemService(NotificationManager.class).getActiveNotifications().length);
    }
    @Test public void routesTwoServersAndUsesThreeChannels() throws Exception {
        JSONObject a = NativePush.route(context, "server-a", "user-alice", "Home", "https://home.example"), b = NativePush.route(context, "server-b", "user-bobbb", "Work", "https://work.example");
        assertTrue(NativePush.receive(context, encrypt(a, note("event-success", "completed", "user-alice"))));
        assertTrue(NativePush.receive(context, encrypt(b, note("event-failure", "failed", "user-bobbb"))));
        NotificationManager manager = context.getSystemService(NotificationManager.class);
        assertEquals(2, manager.getActiveNotifications().length);
        for (android.service.notification.StatusBarNotification shown : manager.getActiveNotifications()) assertEquals(NativePush.RESULTS, shown.getNotification().getChannelId());
        assertTrue(NativePush.receive(context, encrypt(a, note("event-approval", "approval", "user-alice").put("sent_at", System.currentTimeMillis() + 1))));
        JSONObject message = note("event-message", "direct_message", "user-bobbb").put("chat", "").put("peer", "user-charlie");
        assertTrue(NativePush.receive(context, encrypt(b, message)));
        assertEquals(3, manager.getActiveNotifications().length);
        assertNotNull(manager.getNotificationChannel(NativePush.APPROVALS)); assertNotNull(manager.getNotificationChannel(NativePush.MESSAGES));
        JSONObject target = NativePush.target(context, pushIntent(new JSONObject(message.toString())
                .put("server", "server-b").put("route", b.getString("route")))).note();
        assertEquals("server-b", target.getString("server")); assertEquals("user-charlie", target.getString("peer"));
    }
    @Test public void workRecoveryUsesNeutralInformationNotApprovalOrSuccessAndKeepsTheExactChatTarget() throws Exception {
        JSONObject route = NativePush.route(context, "server-a", "user-alice", "Home", "https://home.example");
        NotificationManager manager = context.getSystemService(NotificationManager.class);
        final String[] received = {""}; NativePush.listener = (server, value) -> received[0] = value.optString("kind");
        long at = System.currentTimeMillis();
        for (String language : new String[] {"en", "zh-CN", "ja"}) {
            String title = NativeText.translate("Spool - Work auto-recovery updated: {name}", language, "name", "Existing work");
            String body = NativeText.translate("Work auto-recovery has new information. Open Spool to review the work and continue manually if needed.", language);
            assertTrue(title.startsWith(NativeText.translate("Spool - Work auto-recovery updated", language)));
            assertTrue(title.contains("Existing work"));
            JSONObject update = note("event-auto-" + language, "work_recovery", "user-alice").put("title", title).put("body", body).put("sent_at", ++at);
            var encrypted = encrypt(route, update);
            assertTrue(NativePush.receive(context, encrypted));
            assertFalse("The same update is not replayed", NativePush.receive(context, encrypted));
            assertEquals("work_recovery", received[0]);
            android.app.Notification shown = manager.getActiveNotifications()[0].getNotification();
            assertEquals(NativePush.RESULTS, shown.getChannelId());
            assertEquals(R.drawable.web_icon_info, shown.getSmallIcon().getResId());
            assertEquals(new WebPalette(false).muted, shown.color);
            assertEquals(title, shown.extras.getString(android.app.Notification.EXTRA_TITLE));
            assertEquals("Home · " + body, shown.extras.getString(android.app.Notification.EXTRA_TEXT));
            JSONObject saved = NativePush.pending(context, "server-a").get(0);
            assertEquals("chat-12345678", NativePush.target(context, pushIntent(saved)).note().getString("chat"));
            NativePush.clear(context, "server-a", "chat-12345678", "");
        }
        assertFalse(NativePush.receive(context, encrypt(route, note("event-auto-foreign", "work_recovery", "user-bobbb").put("sent_at", ++at))));
    }

    @Test public void deduplicatesAndSuppressesOnlyTheViewedServerAndConversation() throws Exception {
        JSONObject a = NativePush.route(context, "server-a", "user-alice", "Home", "https://home.example"), b = NativePush.route(context, "server-b", "user-alice", "Work", "https://work.example");
        NativePush.view(new NativePush.Viewed("server-a", "user-alice", "chat-12345678", ""));
        Map<String,String> event = encrypt(a, note("event-viewed", "completed", "user-alice"));
        assertFalse(NativePush.receive(context, event));
        NativePush.view(NativePush.Viewed.NONE); assertFalse("Blur must not replay a viewed event", NativePush.receive(context, event));
        Map<String,String> other = encrypt(b, note("event-other", "failed", "user-alice"));
        assertTrue(NativePush.receive(context, other)); assertFalse(NativePush.receive(context, other));
        NativePush.clear(context, "server-b", "chat-12345678", ""); assertFalse(NativePush.receive(context, other));
        assertEquals(0, context.getSystemService(NotificationManager.class).getActiveNotifications().length);
    }
    @Test public void rejectsTamperingOldAccountsExpiryAndOlderStates() throws Exception {
        JSONObject a = NativePush.route(context, "server-a", "user-alice", "Home", "https://home.example");
        assertFalse(NativePush.receive(context, encrypt(a, note("event-foreign", "completed", "user-bobbb"))));
        assertFalse(NativePush.receive(context, encrypt(a, note("event-expired", "completed", "user-alice").put("sent_at", System.currentTimeMillis() - 301000))));
        Map<String,String> valid = encrypt(a, note("event-tamper", "completed", "user-alice"));
        byte[] bytes = Base64.decode(valid.get("payload"), B64); bytes[20] ^= 1;
        assertFalse(NativePush.receive(context, Map.of("route", valid.get("route"), "payload", Base64.encodeToString(bytes, B64))));
        assertTrue(NativePush.receive(context, encrypt(a, note("event-newer", "approval", "user-alice"))));
        assertFalse(NativePush.receive(context, encrypt(a, note("event-older", "completed", "user-alice").put("sent_at", System.currentTimeMillis() - 10000))));
        NativePush.revoke(context, "server-a"); assertFalse(NativePush.receive(context, valid));
        NativePush.route(context, "server-a", "user-bobbb", "Home", "https://home.example"); assertFalse(NativePush.receive(context, valid));
    }
    @Test public void decryptsSharedWireFixtureAndBindsTheRoute() throws Exception {
        JSONObject fixture;
        try (java.io.InputStream input = new java.io.FileInputStream(new java.io.File("src/test/resources/push-notification.json"))) {
            fixture = new JSONObject(new String(input.readAllBytes(), StandardCharsets.UTF_8));
        }
        JSONObject plain = NativePush.decode(fixture.getString("route"), fixture.getString("key"), fixture.getString("payload"));
        assertEquals(fixture.getJSONObject("note").getString("title"), plain.getString("title"));
        try { NativePush.decode("wrong-route", fixture.getString("key"), fixture.getString("payload")); fail("Route substitution accepted"); }
        catch (javax.crypto.AEADBadTagException expected) {}
    }
    @Test public void deniedSystemPermissionKeepsStatusAndOptOutRejectsFurtherEvents() throws Exception {
        JSONObject route = NativePush.route(context, "server-a", "user-alice", "Home", "https://home.example");
        NotificationManager manager = context.getSystemService(NotificationManager.class);
        Shadows.shadowOf(manager).setNotificationsEnabled(false);
        final int[] delivered = {0}; NativePush.listener = (server, value) -> delivered[0]++;
        assertFalse(NativePush.receive(context, encrypt(route, note("event-denied", "completed", "user-alice"))));
        assertEquals(1, delivered[0]); assertEquals(1, NativePush.pending(context, "server-a").size());
        assertEquals(0, manager.getActiveNotifications().length);
        NativePush.prefs(context).edit().putBoolean("enabled", false).commit();
        assertFalse(NativePush.receive(context, encrypt(route, note("event-optout", "failed", "user-alice"))));
        assertEquals(1, delivered[0]);
    }
    @Test public void reenableKeepsPendingCleanupAndUsesAFreshRoute() throws Exception {
        JSONObject route = NativePush.route(context, "server-a", "user-alice", "Home", "https://home.example");
        String id = route.getString("route");
        Map<String, String> old = encrypt(route, note("event-old", "completed", "user-alice"));
        NativePush.revoke(context, "server-a");
        assertTrue(NativePush.revoking(context, id));
        assertFalse(NativePush.receive(context, old));
        JSONObject changed = NativePush.route(context, "server-a", "user-bobbb", "Home", "https://home.example");
        assertNotEquals(id, changed.getString("route"));
        assertTrue(NativePush.revoking(context, id));
        JSONObject reenabled = NativePush.route(context, "server-a", "user-alice", "Home", "https://home.example");
        assertNotEquals(id, reenabled.getString("route"));
        assertNotEquals(route.getString("key"), reenabled.getString("key"));
        assertTrue(NativePush.revoking(context, id));
        assertFalse(NativePush.receive(context, old));
        assertTrue(NativePush.receive(context, encrypt(reenabled, note("event-current", "completed", "user-alice"))));
    }
    @Test public void newerWorkspaceEventCancelsOnlyStalePlatformNotification() throws Exception {
        JSONObject a = NativePush.route(context, "server-a", "user-alice", "Home", "https://home.example");
        JSONObject b = NativePush.route(context, "server-b", "user-alice", "Work", "https://work.example");
        JSONObject old = note("event-old", "approval", "user-alice");
        assertTrue(NativePush.receive(context, encrypt(a, old)));
        assertTrue(NativePush.receive(context, encrypt(b, old)));
        NativePush.observed(context, "server-a", old); // The same WS event is not a replacement.
        assertEquals(1, NativePush.pending(context, "server-a").size());
        JSONObject newer = note("event-new", "completed", "user-alice").put("sent_at", old.getLong("sent_at") + 1);
        NativePush.observed(context, "server-a", newer);
        assertTrue(NativePush.pending(context, "server-a").isEmpty());
        assertEquals(1, context.getSystemService(NotificationManager.class).getActiveNotifications().length);
        assertTrue(NativePush.receive(context, encrypt(a, newer)));
        assertEquals("completed", NativePush.pending(context, "server-a").get(0).getString("kind"));
    }
    @Test public void latePushCannotReplaceANewerWorkspaceEvent() throws Exception {
        JSONObject route = NativePush.route(context, "server-a", "user-alice", "Home", "https://home.example");
        JSONObject latest = note("event-workspace", "approval", "user-alice");
        NativePush.observed(context, "server-a", latest);
        JSONObject delayed = note("event-delayed", "completed", "user-alice").put("sent_at", latest.getLong("sent_at") - 1000);
        assertFalse(NativePush.receive(context, encrypt(route, delayed)));
        NativeSessionNotifications states = new NativeSessionNotifications();
        assertTrue(states.receive(latest, "user-alice", ""));
        assertFalse(states.receive(delayed, "user-alice", ""));
        assertEquals("approval", states.kind("chat-12345678"));
    }
}
