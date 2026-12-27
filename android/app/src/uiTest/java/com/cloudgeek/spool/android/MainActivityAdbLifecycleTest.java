package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.net.ConnectivityManager;
import android.os.Looper;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.Implementation;
import org.robolectric.annotation.Implements;
import org.robolectric.annotation.LooperMode;
import org.robolectric.util.ReflectionHelpers;
import spoolnet.ADBStream;
import spoolnet.Client;
import spoolnet.EventListener;

/** Activity lifecycle with the production ADB controller and a simulated Relay transport. */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = 35, shadows = {MainActivityAdbLifecycleTest.ShadowClient.class,
        MainActivityAdbLifecycleTest.ShadowAdbStream.class, MainActivityGoalTest.ShadowSeq.class,
        MainActivityConnectionTest.ShadowSpoolnet.class, MainActivityWorkspaceEventsTest.ShadowStream.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivityAdbLifecycleTest {
    @Implements(value = Client.class, isInAndroidSdk = false)
    public static class ShadowClient extends MainActivityGoalTest.ShadowClient {
        EventListener adb, pairing;
        ADBStream stream;
        String adbAuth, pairingCode, pairingAuth, pairingInvitation;
        long pairingPort;
        boolean onlineOnShare = true;
        int attaches, networkChanges;
        @Implementation protected ADBStream shareADB(String csrf, String device, long port, EventListener listener) {
            attaches++; adb = listener; adbAuth = csrf; stream = new ADBStream();
            adb.onEvent("ready", "{\"serial\":\"127.0.0.1:41000\"}");
            if (onlineOnShare) adb.onEvent("state", "{\"state\":\"online\"}");
            return stream;
        }
        @Implementation protected ADBStream pairADB(String csrf, String code, long port, EventListener listener) {
            pairingAuth = csrf; pairingCode = code; pairingPort = port; pairing = listener;
            return new ADBStream();
        }
        @Implementation protected ADBStream pairADBInvitation(String csrf, String id, long port, EventListener listener) {
            pairingAuth = csrf; pairingInvitation = id; pairingPort = port; pairing = listener;
            return new ADBStream();
        }
        @Override @Implementation protected void networkChanged() {
            networkChanges++;
            // The real Relay dialer retires active sockets on a network change.
            if (adb != null) adb.onEvent("closed", "{\"code\":\"network\"}");
        }
    }

    @Implements(value = ADBStream.class, isInAndroidSdk = false)
    public static class ShadowAdbStream {
        boolean closed;
        @Implementation protected static void __staticInitializer__() {}
        @Implementation protected void __constructor__() {}
        @Implementation protected void close() { closed = true; }
    }

    private ShadowClient start(MainActivityGoalTest.Harness h) {
        MainActivityConnectionTest.connectionQueue(h);
        return startSelected(h);
    }

    private ShadowClient startSelected(MainActivityGoalTest.Harness h) {
        return startSelected(h, true);
    }

    private ShadowClient startSelected(MainActivityGoalTest.Harness h, boolean online) {
        ShadowClient transport = org.robolectric.shadow.api.Shadow.extract(h.<Client>get("client"));
        transport.onlineOnShare = online;
        Shadows.shadowOf(h.activity).grantPermissions(android.Manifest.permission.POST_NOTIFICATIONS);
        h.set("adbAvailability", ""); h.set("chatID", ""); h.set("chat", null);
        ReflectionHelpers.callInstanceMethod(h.activity, "startAdbShare", ReflectionHelpers.ClassParameter.from(int.class, 44000));
        Shadows.shadowOf(Looper.getMainLooper()).idle();
        assertEquals(online ? AdbShare.Phase.ONLINE : AdbShare.Phase.CONNECTING, h.<AdbShare>get("adbShare").phase);
        return transport;
    }

    @Test public void openingTheAppClearsOnlyOrphanedAdbNotifications() throws Exception {
        android.content.Context context = org.robolectric.RuntimeEnvironment.getApplication();
        android.app.NotificationManager manager = context.getSystemService(android.app.NotificationManager.class);
        manager.createNotificationChannel(new android.app.NotificationChannel("adb-share", "ADB bridge", android.app.NotificationManager.IMPORTANCE_LOW));
        manager.createNotificationChannel(new android.app.NotificationChannel("adb-pairing", "ADB pairing", android.app.NotificationManager.IMPORTANCE_HIGH));
        manager.createNotificationChannel(new android.app.NotificationChannel("other", "Other", android.app.NotificationManager.IMPORTANCE_LOW));
        manager.notify(42, new android.app.Notification.Builder(context, "adb-share").setSmallIcon(R.drawable.web_icon_smartphone).setOngoing(true).build());
        manager.notify(43, new android.app.Notification.Builder(context, "adb-pairing").setSmallIcon(R.drawable.web_icon_smartphone).setOngoing(true).build());
        manager.notify(900, new android.app.Notification.Builder(context, "other").setSmallIcon(R.drawable.web_icon_smartphone).setContentTitle("Keep this").build());
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            java.util.List<android.app.Notification> notices = Shadows.shadowOf(manager).getAllNotifications();
            assertEquals(1, notices.size());
            assertEquals("Keep this", notices.get(0).extras.getString(android.app.Notification.EXTRA_TITLE));
        } finally { manager.cancel(42); manager.cancel(43); manager.cancel(900); }
    }

    @Test public void notificationPairsAndResumesSharingWhileTheActivityStaysInTheBackground() throws Exception {
        for (AdbShare.Phase phase : java.util.List.of(AdbShare.Phase.CONNECTING, AdbShare.Phase.UNAUTHORIZED,
                AdbShare.Phase.WAITING, AdbShare.Phase.UNPAIRED)) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            MainActivityConnectionTest.connectionQueue(h);
            ShadowClient transport = startSelected(h, false);
            org.robolectric.android.controller.ServiceController<AdbShareService> service =
                    org.robolectric.Robolectric.buildService(AdbShareService.class).create();
            try {
                android.app.Application app = org.robolectric.RuntimeEnvironment.getApplication();
                service.get().onStartCommand(Shadows.shadowOf(app).getNextStartedService(), 0, 1);
                if (phase == AdbShare.Phase.UNPAIRED) transport.adb.onEvent("closed", "{code:'unpaired'}");
                else if (phase == AdbShare.Phase.WAITING) transport.adb.onEvent("closed", "{code:'network'}");
                else if (phase == AdbShare.Phase.UNAUTHORIZED) transport.adb.onEvent("state", "{state:'unauthorized'}");
                Shadows.shadowOf(Looper.getMainLooper()).idle();
                AdbShare share = h.get("adbShare");
                assertEquals(phase, share.phase);
                h.controller.pause().stop();
                android.app.Notification notification = Shadows.shadowOf(app.getSystemService(android.app.NotificationManager.class))
                        .getAllNotifications().get(0);
                assertNull(notification.contentIntent);
                android.app.Notification.Action reply = notification.actions[0];
                android.content.Intent result = new android.content.Intent();
                android.os.Bundle values = new android.os.Bundle();
                values.putCharSequence(reply.getRemoteInputs()[0].getResultKey(), "012345");
                android.app.RemoteInput.addResultsToIntent(reply.getRemoteInputs(), result, values);
                reply.actionIntent.send(app, 0, result);
                service.get().onStartCommand(Shadows.shadowOf(app).getNextStartedService(), 0, 2);
                assertEquals(AdbShare.Phase.PAIRING, share.phase);
                org.robolectric.shadows.ShadowNsdManager nsd = Shadows.shadowOf(app.getSystemService(android.net.nsd.NsdManager.class));
                android.net.nsd.NsdServiceInfo advertised = new android.net.nsd.NsdServiceInfo();
                advertised.setServiceName("this-phone"); advertised.setServiceType(AdbDiscovery.PAIRING);
                advertised.setHost(java.net.InetAddress.getByName("127.0.0.1")); advertised.setPort(44001);
                java.util.List<android.net.nsd.NsdManager.DiscoveryListener> scanners = nsd.getDiscoveryListeners(AdbDiscovery.PAIRING);
                scanners.get(scanners.size() - 1).onServiceFound(advertised);
                Shadows.shadowOf(Looper.getMainLooper()).idle();
                java.util.List<android.net.nsd.NsdManager.ResolveListener> resolvers = nsd.getResolveListeners(advertised);
                resolvers.get(resolvers.size() - 1).onServiceResolved(advertised);
                Shadows.shadowOf(Looper.getMainLooper()).idle();
                assertEquals("Pairing code from " + phase, "012345", transport.pairingCode);
                assertEquals("test-csrf", transport.pairingAuth);
                assertEquals(44001, transport.pairingPort);
                transport.onlineOnShare = true;
                transport.pairing.onEvent("paired", "{}");
                Shadows.shadowOf(Looper.getMainLooper()).idle();
                assertEquals(AdbShare.Phase.ONLINE, share.phase);
                assertEquals(2, transport.attaches);
                assertFalse(h.<Boolean>get("foreground"));
                assertNull(Shadows.shadowOf(app).getNextStartedActivity());
            } finally { service.destroy(); }
        }
    }

    @Test public void qrPairingUsesTheMatchingServiceWhileTheActivityIsStopped() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            MainActivityConnectionTest.connectionQueue(h);
            java.util.function.Function<java.util.List<String>, String> fallback = MainActivityGoalTest.ShadowClient.responder;
            MainActivityGoalTest.ShadowClient.responder = call -> {
                if (call.get(1).equals("/api/adb/pairings")) return "{status:200,body:'{id:\"qr-ticket\",service:\"spool-qr-test\",remaining_ms:30000}'}";
                return fallback.apply(call);
            };
            ShadowClient transport = startSelected(h, false);
            h.io.run();
            AdbShare share = h.get("adbShare");
            assertTrue(share.qrPending);
            java.util.List<String> creation = MainActivityGoalTest.ShadowClient.calls.stream()
                    .filter(call -> call.get(1).equals("/api/adb/pairings")).findFirst().orElseThrow();
            assertEquals("test-csrf", creation.get(3));
            org.json.JSONObject body = new org.json.JSONObject(creation.get(2));
            assertTrue(body.getString("device").startsWith("android-"));
            assertTrue(body.getLong("sequence") > 0);
            h.controller.pause().stop();
            android.app.Application app = org.robolectric.RuntimeEnvironment.getApplication();
            org.robolectric.shadows.ShadowNsdManager nsd = Shadows.shadowOf(app.getSystemService(android.net.nsd.NsdManager.class));
            java.util.List<android.net.nsd.NsdManager.DiscoveryListener> scanners = nsd.getDiscoveryListeners(AdbDiscovery.PAIRING);
            android.net.nsd.NsdManager.DiscoveryListener scanner = scanners.get(scanners.size() - 1);
            android.net.nsd.NsdServiceInfo advertised = new android.net.nsd.NsdServiceInfo();
            advertised.setServiceName("another-qr"); advertised.setServiceType(AdbDiscovery.PAIRING);
            advertised.setHost(java.net.InetAddress.getByName("127.0.0.1")); advertised.setPort(44001);
            scanner.onServiceFound(advertised); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertNull(nsd.getResolveListeners(advertised));
            advertised.setServiceName("spool-qr-test");
            scanner.onServiceFound(advertised); Shadows.shadowOf(Looper.getMainLooper()).idle();
            java.util.List<android.net.nsd.NsdManager.ResolveListener> resolvers = nsd.getResolveListeners(advertised);
            resolvers.get(resolvers.size() - 1).onServiceResolved(advertised);
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertNull(transport.pairingCode);
            assertEquals("qr-ticket", transport.pairingInvitation);
            assertEquals("test-csrf", transport.pairingAuth);
            assertEquals(44001, transport.pairingPort);
            assertFalse(share.qrPending);
            assertTrue(h.io.jobs.isEmpty());
            assertFalse(MainActivityGoalTest.ShadowClient.calls.stream().anyMatch(call -> call.get(1).equals("/api/adb/pairings/qr-ticket")));
            transport.onlineOnShare = true; transport.pairing.onEvent("paired", "{}");
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals(AdbShare.Phase.ONLINE, share.phase); assertFalse(h.<Boolean>get("foreground"));
            assertNull(Shadows.shadowOf(app).getNextStartedActivity());
        }
    }

    @Test public void stoppingBeforeTheCreateJobRunsSkipsTheOldRequest() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            MainActivityConnectionTest.connectionQueue(h);
            startSelected(h, false);
            assertEquals(1, h.io.jobs.size());
            h.call("stopAdbShare");
            h.io.run();
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).equals("/api/adb/pairings")));
            assertFalse(h.<AdbShare>get("adbShare").qrPending);
        }
    }

    @Test public void twoServersKeepTheirTunnelsAcrossTabSwitchesAndStopIndependently() throws Exception {
        try (MainActivityServerTabsTest.Fixture f = new MainActivityServerTabsTest.Fixture(true)) {
            ShadowClient home = startSelected(f.h);
            AdbShare homeShare = f.h.get("adbShare");
            ShadowAdbStream homeStream = org.robolectric.shadow.api.Shadow.extract(home.stream);
            f.select(f.office.id);
            assertEquals(AdbShare.Phase.ONLINE, homeShare.phase);
            assertFalse(homeStream.closed);
            ShadowClient office = startSelected(f.h);
            AdbShare officeShare = f.h.get("adbShare");
            ShadowAdbStream officeStream = org.robolectric.shadow.api.Shadow.extract(office.stream);
            assertNotSame(homeShare, officeShare);
            for (int i = 0; i < 3; i++) {
                f.select(f.home); assertSame(homeShare, f.h.get("adbShare"));
                f.select(f.office.id); assertSame(officeShare, f.h.get("adbShare"));
                assertEquals(AdbShare.Phase.ONLINE, homeShare.phase);
                assertEquals(AdbShare.Phase.ONLINE, officeShare.phase);
                assertFalse(homeStream.closed); assertFalse(officeStream.closed);
                assertEquals(1, home.attaches); assertEquals(1, office.attaches);
            }
            f.h.call("stopAdbShare");
            assertTrue(officeStream.closed); assertFalse(homeStream.closed);
            assertEquals(AdbShare.Phase.IDLE, officeShare.phase);
            assertEquals(AdbShare.Phase.ONLINE, homeShare.phase);
        }
    }

    @Test public void anInactiveServersRetryUsesItsOwnClientAndLogin() throws Exception {
        try (MainActivityServerTabsTest.Fixture f = new MainActivityServerTabsTest.Fixture(true)) {
            ShadowClient home = startSelected(f.h);
            AdbShare homeShare = f.h.get("adbShare");
            f.responses(200, null, "office-user", "office-csrf");
            f.select(f.office.id);
            // The background profile already has its own verified session; give the selected
            // account a distinct token to catch accidental use by the home retry.
            f.h.set("user", new org.json.JSONObject().put("id", "office-user"));
            f.h.set("csrf", "office-csrf");
            java.util.function.Function<java.util.List<String>, String> responder = MainActivityGoalTest.ShadowClient.responder;
            MainActivityGoalTest.ShadowClient.responder = call -> call.get(1).equals("/api/adb")
                    ? "{status:200,body:'{available:true}'}" : responder.apply(call);
            ShadowClient office = startSelected(f.h);
            AdbShare officeShare = f.h.get("adbShare");
            home.adb.onEvent("closed", "{\"code\":\"network\"}");
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals(AdbShare.Phase.WAITING, homeShare.phase);
            assertEquals(AdbShare.Phase.ONLINE, officeShare.phase);
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(2, java.util.concurrent.TimeUnit.SECONDS);
            f.drain();
            assertEquals(2, home.attaches); assertEquals("shared-csrf", home.adbAuth);
            assertEquals(1, office.attaches); assertEquals("office-csrf", office.adbAuth);
            assertEquals(AdbShare.Phase.ONLINE, homeShare.phase);
            assertSame(officeShare, f.h.get("adbShare"));
        }
    }

    @Test public void pendingProbesFinishAndSharesReconnectAfterTheAppStops() throws Exception {
        for (boolean selected : new boolean[] {true, false}) {
            try (MainActivityServerTabsTest.Fixture f = new MainActivityServerTabsTest.Fixture(true)) {
                ShadowClient home = startSelected(f.h);
                AdbShare share = f.h.get("adbShare");
                if (selected) f.checkDirectRoute();
                else { f.select(f.office.id); f.h.call("refreshServerConnections"); }
                Object runtime = f.h.<java.util.Map<String, ?>>get("serverRuntimes").get(f.home);
                assertTrue(ReflectionHelpers.<Boolean>getField(runtime, "selecting"));
                f.h.controller.pause().stop(); f.drainConnections();
                allowAdb();
                home.adb.onEvent("closed", "{code:'network'}");
                Shadows.shadowOf(Looper.getMainLooper()).idleFor(2, java.util.concurrent.TimeUnit.SECONDS);
                f.drain();
                assertEquals(AdbShare.Phase.ONLINE, share.phase);
                assertEquals(2, home.attaches);
                assertEquals("shared-csrf", home.adbAuth);
                assertFalse(f.h.<Boolean>get("foreground"));
            }
        }
    }

    @Test public void anInactiveRouteReplacementFinishesWhileTheAppIsStopped() throws Exception {
        try (MainActivityServerTabsTest.Fixture f = new MainActivityServerTabsTest.Fixture(true)) {
            homeRoutes(f);
            ShadowClient home = startSelected(f.h);
            AdbShare share = f.h.get("adbShare");
            f.select(f.office.id);
            home.healthResponse = "{state:'Offline',https:'Failed',problem:'network'}";
            f.h.call("refreshServerConnections");
            // The worker has closed the old route and posted the new one, but the main
            // thread has not received either callback when Android stops the Activity.
            f.connections.jobs.remove(0).run();
            f.h.controller.pause().stop();
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            Object runtime = f.h.<java.util.Map<String, ?>>get("serverRuntimes").get(f.home);
            ConnectionRouter.Candidate<Client> route = ReflectionHelpers.getField(runtime, "candidate");
            assertNotNull(route); assertEquals(ConnectionMode.TAILSCALE, route.endpoint.mode);
            ShadowClient replacement = org.robolectric.shadow.api.Shadow.extract(route.client);
            allowAdb();
            home.adb.onEvent("closed", "{code:'network'}");
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(2, java.util.concurrent.TimeUnit.SECONDS);
            f.drain();
            assertEquals(AdbShare.Phase.ONLINE, share.phase);
            assertEquals(1, home.attaches); assertEquals(1, replacement.attaches);
            assertEquals("shared-csrf", replacement.adbAuth);
        }
    }

    @Test public void aShareWithNoRemainingRouteCanRecoverWithoutReopeningTheApp() throws Exception {
        try (MainActivityServerTabsTest.Fixture f = new MainActivityServerTabsTest.Fixture(true)) {
            homeRoutes(f);
            ShadowClient home = startSelected(f.h);
            AdbShare share = f.h.get("adbShare");
            f.select(f.office.id);
            home.healthResponse = "{state:'Offline',https:'Failed',problem:'network'}";
            MainActivityConnectionTest.ShadowSpoolnet.tailnetHealth = home.healthResponse;
            MainActivityConnectionTest.ShadowSpoolnet.failDirect = true;
            f.h.call("refreshServerConnections"); f.drainConnections();
            Object runtime = f.h.<java.util.Map<String, ?>>get("serverRuntimes").get(f.home);
            assertNull(ReflectionHelpers.getField(runtime, "candidate"));
            f.h.controller.pause().stop();
            MainActivityConnectionTest.ShadowSpoolnet.failDirect = false;
            MainActivityConnectionTest.ShadowSpoolnet.tailnetHealth = null;
            allowAdb();
            home.adb.onEvent("closed", "{code:'network'}");
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(2, java.util.concurrent.TimeUnit.SECONDS);
            f.drainConnections();
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(3, java.util.concurrent.TimeUnit.SECONDS);
            f.drain();
            assertEquals(AdbShare.Phase.ONLINE, share.phase);
            assertFalse(f.h.<Boolean>get("foreground"));
        } finally { MainActivityConnectionTest.ShadowSpoolnet.failDirect = false; }
    }

    @Test public void aProbeThatConfirmsExpiryAfterTheAppStopsEndsOnlyItsOwnShare() throws Exception {
        try (MainActivityServerTabsTest.Fixture f = new MainActivityServerTabsTest.Fixture(true)) {
            ShadowClient home = startSelected(f.h);
            AdbShare homeShare = f.h.get("adbShare");
            f.select(f.office.id);
            ShadowClient office = startSelected(f.h);
            AdbShare officeShare = f.h.get("adbShare");
            f.responses(401);
            f.h.call("refreshServerConnections");
            f.h.controller.pause().stop(); f.drainConnections();
            assertEquals(AdbShare.Phase.IDLE, homeShare.phase);
            assertTrue(((ShadowAdbStream) org.robolectric.shadow.api.Shadow.extract(home.stream)).closed);
            assertEquals(AdbShare.Phase.ONLINE, officeShare.phase);
            assertFalse(((ShadowAdbStream) org.robolectric.shadow.api.Shadow.extract(office.stream)).closed);
        }
    }

    @Test public void savingChangedAddressesOnATabSwitchEndsOnlyThatServersShare() throws Exception {
        for (ConnectionMode mode : ConnectionMode.values()) {
            try (MainActivityServerTabsTest.Fixture f = new MainActivityServerTabsTest.Fixture(true)) {
                ShadowClient home = startSelected(f.h);
                AdbShare homeShare = f.h.get("adbShare");
                f.select(f.office.id);
                ShadowClient office = startSelected(f.h);
                AdbShare officeShare = f.h.get("adbShare");
                f.select(f.home); f.h.call("openSettings");
                String address = mode == ConnectionMode.RELAY ? RelayPairingTest.code("https://replacement.example.com")
                        : "https://replacement.example.com";
                f.h.<NativeConnectionSettings>get("connectionSettings").input(mode).setText(address);
                f.h.call("closeSettings"); f.select(f.office.id);
                ServerProfiles.Server saved = f.servers.entries.stream().filter(server -> server.id.equals(f.home)).findFirst().orElseThrow();
                assertEquals(address, saved.plan.origin(mode));
                assertEquals(mode.name(), AdbShare.Phase.IDLE, homeShare.phase);
                assertTrue(((ShadowAdbStream) org.robolectric.shadow.api.Shadow.extract(home.stream)).closed);
                assertSame(officeShare, f.h.get("adbShare"));
                assertEquals(AdbShare.Phase.ONLINE, officeShare.phase);
                assertFalse(((ShadowAdbStream) org.robolectric.shadow.api.Shadow.extract(office.stream)).closed);
            }
        }
    }

    private static void allowAdb() {
        java.util.function.Function<java.util.List<String>, String> responder = MainActivityGoalTest.ShadowClient.responder;
        MainActivityGoalTest.ShadowClient.responder = call -> call.get(1).equals("/api/adb")
                ? "{status:200,body:'{available:true}'}" : responder.apply(call);
    }

    private static void homeRoutes(MainActivityServerTabsTest.Fixture f) {
        ServerProfiles.Server home = f.servers.active();
        home.plan = new ConnectionPlan(home.plan.direct, "https://home.example.ts.net", ConnectionMode.DIRECT, true);
        f.h.set("connectionPlan", home.plan); f.h.set("connectionDraft", home.plan);
    }

    @Test public void disablingOrExpiringAnInactiveServerOnlyStopsItsOwnShare() throws Exception {
        for (boolean disable : new boolean[] {true, false}) {
            try (MainActivityServerTabsTest.Fixture f = new MainActivityServerTabsTest.Fixture(true)) {
                ShadowClient home = startSelected(f.h);
                AdbShare homeShare = f.h.get("adbShare");
                f.select(f.office.id);
                ShadowClient office = startSelected(f.h);
                AdbShare officeShare = f.h.get("adbShare");
                if (disable) f.enable(f.home, false);
                else f.push(f.homeClient, "auth_expired", "{}");
                assertEquals(AdbShare.Phase.IDLE, homeShare.phase);
                assertTrue(((ShadowAdbStream) org.robolectric.shadow.api.Shadow.extract(home.stream)).closed);
                assertEquals(AdbShare.Phase.ONLINE, officeShare.phase);
                assertFalse(((ShadowAdbStream) org.robolectric.shadow.api.Shadow.extract(office.stream)).closed);
            }
        }
    }

    @Test public void disconnectingDeletingOrClearingTheSelectedLoginKeepsTheOtherServerShared() throws Exception {
        for (String action : new String[] {"disconnect", "deleteServer", "clearWorkspace"}) {
            try (MainActivityServerTabsTest.Fixture f = new MainActivityServerTabsTest.Fixture(true)) {
                ShadowClient home = startSelected(f.h);
                AdbShare homeShare = f.h.get("adbShare");
                f.select(f.office.id);
                ShadowClient office = startSelected(f.h);
                AdbShare officeShare = f.h.get("adbShare");
                f.h.call(action);
                assertEquals(action, AdbShare.Phase.IDLE, officeShare.phase);
                assertTrue(((ShadowAdbStream) org.robolectric.shadow.api.Shadow.extract(office.stream)).closed);
                assertEquals(action, AdbShare.Phase.ONLINE, homeShare.phase);
                assertFalse(((ShadowAdbStream) org.robolectric.shadow.api.Shadow.extract(home.stream)).closed);
            }
        }
    }

    @Test public void returningFromAnotherAppKeepsTheSameOnlineAdbTunnel() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            ShadowClient transport = start(h);
            AdbShare share = h.get("adbShare");
            ShadowAdbStream stream = org.robolectric.shadow.api.Shadow.extract(transport.stream);
            for (int i = 0; i < 3; i++) {
                h.controller.pause().stop();
                assertEquals(AdbShare.Phase.ONLINE, share.phase);
                h.controller.start().resume(); h.activity.onWindowFocusChanged(true);
                MainActivityConnectionTest.drain(h.get("connectionWorker"));
                assertEquals(AdbShare.Phase.ONLINE, share.phase);
                assertEquals("127.0.0.1:41000", share.serial);
                assertFalse(stream.closed);
                assertEquals(1, transport.attaches);
                assertEquals(0, transport.networkChanges);
            }
            h.call("stopAdbShare");
            assertTrue(stream.closed);
            assertEquals(AdbShare.Phase.IDLE, share.phase);
        }
    }

    @Test public void destroyingTheActivityClosesItsTunnelAndLateEventsCannotReconnectIt() throws Exception {
        ShadowClient transport;
        AdbShare share;
        ShadowAdbStream stream;
        // 执行正式 Activity 的销毁路径，不以仅进入后台的 stop 代替。
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            transport = start(h);
            share = h.get("adbShare");
            stream = org.robolectric.shadow.api.Shadow.extract(transport.stream);
            assertEquals(AdbShare.Phase.ONLINE, share.phase);
            assertFalse(stream.closed);
        }
        assertTrue(stream.closed);
        assertEquals(AdbShare.Phase.IDLE, share.phase);
        assertEquals("", share.serial);
        transport.adb.onEvent("closed", "{code:'network'}");
        transport.adb.onEvent("state", "{state:'online'}");
        Shadows.shadowOf(Looper.getMainLooper()).idleFor(35, java.util.concurrent.TimeUnit.SECONDS);
        assertEquals(AdbShare.Phase.IDLE, share.phase);
        assertEquals(1, transport.attaches);
    }

    @Test public void anActualNetworkChangeStillRetiresTheTunnelAndWaitsToReconnect() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            ShadowClient transport = start(h);
            ShadowAdbStream stream = org.robolectric.shadow.api.Shadow.extract(transport.stream);
            h.controller.pause().stop();
            h.<ConnectivityManager.NetworkCallback>get("networkCallback").onLost(null);
            MainActivityConnectionTest.drain(h.get("connectionWorker"));
            assertEquals(1, transport.networkChanges);
            assertTrue(stream.closed);
            assertEquals(AdbShare.Phase.WAITING, h.<AdbShare>get("adbShare").phase);
        }
    }
}
