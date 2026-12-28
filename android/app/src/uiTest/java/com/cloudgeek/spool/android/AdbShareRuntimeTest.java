package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Application;
import android.app.Notification;
import android.app.NotificationManager;
import android.content.Context;
import android.content.Intent;
import android.net.nsd.NsdManager;
import android.net.nsd.NsdServiceInfo;
import android.os.Looper;
import java.net.InetAddress;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.AbstractExecutorService;
import java.util.concurrent.TimeUnit;
import org.json.JSONObject;
import org.junit.After;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.Implementation;
import org.robolectric.annotation.Implements;
import org.robolectric.annotation.LooperMode;
import org.robolectric.android.controller.ServiceController;
import org.robolectric.util.ReflectionHelpers;
import spoolnet.ADBStream;
import spoolnet.Client;
import spoolnet.EventListener;

/** 合成客户端、私有执行队列与 NSD 夹具；不连接设备、真实服务器或真实偏好。 */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = 35, shadows = {AdbShareRuntimeTest.ShadowClient.class, AdbShareRuntimeTest.ShadowStream.class})
@LooperMode(LooperMode.Mode.PAUSED)
public class AdbShareRuntimeTest {
    @Implements(value = Client.class, isInAndroidSdk = false)
    public static class ShadowClient {
        final List<ADBStream> streams = new ArrayList<>();
        final List<EventListener> events = new ArrayList<>();
        final List<String> devices = new ArrayList<>();
        int networkChanges;
        @Implementation protected static void __staticInitializer__() {}
        @Implementation protected void __constructor__(String data, String origin) {}
        @Implementation protected ADBStream shareADB(String csrf, String device, long port, EventListener listener) {
            assertEquals("csrf", csrf);
            assertTrue(port > 0);
            ADBStream stream = new ADBStream();
            streams.add(stream); events.add(listener); devices.add(device);
            return stream;
        }
        @Implementation protected ADBStream pairADB(String csrf, String code, long port, EventListener listener) {
            assertEquals("012345", code);
            return shareADB(csrf, "pair", port, listener);
        }
        @Implementation protected ADBStream pairADBInvitation(String csrf, String id, long port, EventListener listener) {
            return shareADB(csrf, id, port, listener);
        }
        @Implementation protected void networkChanged() { networkChanges++; }
        void event(String kind, String data) { events.get(events.size() - 1).onEvent(kind, data); idle(); }
        void online() { event("ready", "{serial:'127.0.0.1:41000'}"); event("state", "{state:'online'}"); }
    }

    @Implements(value = ADBStream.class, isInAndroidSdk = false)
    public static class ShadowStream {
        int closes;
        final java.util.concurrent.CompletableFuture<String> command = new java.util.concurrent.CompletableFuture<>();
        @Implementation protected static void __staticInitializer__() {}
        @Implementation protected void __constructor__() {}
        @Implementation protected void close() {
            closes++;
            command.completeExceptionally(new IllegalStateException("合成命令所在隧道已关闭"));
        }
    }

    private static final class Queue extends AbstractExecutorService {
        final ArrayDeque<Runnable> tasks = new ArrayDeque<>();
        boolean shutdown;
        @Override public void execute(Runnable task) {
            if (shutdown) throw new java.util.concurrent.RejectedExecutionException();
            tasks.add(task);
        }
        @Override public void shutdown() { shutdown = true; }
        @Override public List<Runnable> shutdownNow() { shutdown(); return new ArrayList<>(tasks); }
        @Override public boolean isShutdown() { return shutdown; }
        @Override public boolean isTerminated() { return shutdown && tasks.isEmpty(); }
        @Override public boolean awaitTermination(long timeout, TimeUnit unit) { return isTerminated(); }
        void drain() { while (!tasks.isEmpty()) tasks.remove().run(); }
    }

    private static final class Lease implements AdbShareRuntime.Lease {
        final Client client = new Client("unused", "https://fixture.invalid");
        final ShadowClient wire = org.robolectric.shadow.api.Shadow.extract(client);
        final List<String> calls = new ArrayList<>();
        String account = "alice", csrf = "csrf", reason = "";
        int status, releases;
        Object transport = new Object();
        @Override public boolean sameTransport(AdbShareRuntime.Lease other) {
            return other instanceof Lease lease && transport == lease.transport;
        }
        Runnable create = () -> {};
        boolean ticket;
        @Override public Client client() { return client; }
        @Override public Object request(String path, JSONObject body, String auth, String locale) throws Exception {
            assertEquals("csrf", auth);
            assertEquals("en", locale);
            calls.add(path);
            if (status != 0) throw new MainActivity.ApiFailure(status, "合成拒绝");
            if (path.equals("/me")) return new JSONObject().put("user", new JSONObject().put("id", account)).put("csrf", csrf);
            if (path.equals("/adb")) return new JSONObject().put("available", reason.isEmpty()).put("reason", reason);
            if (path.equals("/adb/pairings")) {
                assertNotNull(body);
                assertEquals("android-0123456789abcdef", body.getString("device"));
                assertTrue(body.getLong("sequence") > 0);
                create.run();
                return ticket ? new JSONObject().put("id", "ticket").put("service", "spool-ticket").put("remaining_ms", 30000) : null;
            }
            assertEquals("/adb/pairings/ticket", path);
            assertNotNull(body);
            return new JSONObject();
        }
        @Override public void close() { releases++; calls.add("release"); }
    }

    private final List<Fixture> fixtures = new ArrayList<>();
    private ServiceController<AdbShareService> controller;

    private final class Fixture {
        final Application app = RuntimeEnvironment.getApplication();
        final Lease lease = new Lease();
        final Queue io = new Queue(), closer = new Queue();
        final AdbShareRuntime.Login login;
        final AdbShareRuntime runtime;
        Fixture(String server) {
            login = new AdbShareRuntime.Login(server, "alice", "csrf", server, "en", "android-0123456789abcdef");
            runtime = new AdbShareRuntime(app, login, lease, new AdbDiscovery.Resolver(app), io, closer);
            Map<String, AdbShareRuntime> runtimes = ReflectionHelpers.getStaticField(AdbShareService.class, "runtimes");
            runtimes.put(server, runtime);
            fixtures.add(this);
        }
        void start(int port) { runtime.start(port); }
        void settle() {
            for (int i = 0; i < 4; i++) { io.drain(); idle(); closer.drain(); idle(); }
        }
        ShadowStream stream(int index) { return org.robolectric.shadow.api.Shadow.extract(lease.wire.streams.get(index)); }
        void foreground() {
            if (controller == null) controller = Robolectric.buildService(AdbShareService.class).create();
            Intent start = Shadows.shadowOf(app).getNextStartedService();
            assertNotNull(start);
            controller.get().onStartCommand(start, 0, 1);
        }
    }

    @After public void cleanup() {
        AdbShareService.stopAll();
        for (Fixture fixture : fixtures) { fixture.runtime.stop(); fixture.settle(); }
        if (controller != null) controller.destroy();
        for (Fixture fixture : fixtures) fixture.settle();
    }

    @Test public void replacingTheUiSubscriptionKeepsTheExactStreamAndItsInFlightWork() {
        Fixture f = new Fixture("home");
        List<String> oldUi = new ArrayList<>(), newUi = new ArrayList<>();
        AdbShareService.Subscription subscription = AdbShareService.subscribe(oldUi::add);
        try {
            f.start(44000); f.lease.wire.online(); f.settle(); f.foreground();
            ADBStream stream = f.lease.wire.streams.get(0);
            java.util.concurrent.CompletableFuture<String> command = f.stream(0).command;
            assertFalse(command.isDone());
            int oldUpdates = oldUi.size();
            subscription.close();
            try (AdbShareService.Subscription next = AdbShareService.subscribe(newUi::add)) {
                Lease redundant = new Lease();
                assertSame(f.runtime, AdbShareService.begin(f.app, f.login, redundant, 44000));
                assertEquals(1, redundant.releases);
                assertSame(f.runtime, AdbShareService.find("home"));
                f.lease.wire.event("ready", "{serial:'127.0.0.1:41001'}");
                assertEquals(oldUpdates, oldUi.size());
                assertFalse(newUi.isEmpty());
                assertSame(stream, f.lease.wire.streams.get(0));
                assertEquals(1, f.lease.wire.streams.size());
                assertEquals(0, f.stream(0).closes);
                assertEquals(0, f.lease.releases);
                assertEquals(AdbShare.Phase.ONLINE, f.runtime.share.phase);
                assertFalse(command.isDone());
                command.complete("命令结果");
                assertEquals("命令结果", command.join());
            }
        } finally { subscription.close(); }
    }

    @Test public void uiDetachmentDoesNotCancelPortDiscoveryOrTheLateLocalResolution() throws Exception {
        Fixture f = new Fixture("home");
        AdbShareService.Subscription subscription = AdbShareService.subscribe(server -> {});
        f.start(0); subscription.close();
        org.robolectric.shadows.ShadowNsdManager nsd = Shadows.shadowOf(f.app.getSystemService(NsdManager.class));
        NsdManager.DiscoveryListener discovery = nsd.getDiscoveryListeners(AdbDiscovery.CONNECT).get(0);
        NsdServiceInfo local = new NsdServiceInfo();
        local.setServiceName("phone"); local.setServiceType(AdbDiscovery.CONNECT);
        local.setHost(InetAddress.getByName("127.0.0.1")); local.setPort(44000);
        discovery.onServiceFound(local); idle();
        nsd.getResolveListeners(local).get(0).onServiceResolved(local); idle();
        f.lease.wire.online();
        assertEquals(AdbShare.Phase.ONLINE, f.runtime.share.phase);
        assertEquals(1, f.lease.wire.streams.size());
        assertEquals(0, f.stream(0).closes);
    }

    @Test public void stoppingTheRuntimeClosesTheStreamBeforeReleasingItsClientLease() {
        Fixture f = new Fixture("home");
        f.start(44000); f.lease.wire.online(); f.settle();
        EventListener late = f.lease.wire.events.get(0);
        f.runtime.stop();
        assertEquals(AdbShare.Phase.IDLE, f.runtime.share.phase);
        assertEquals(0, f.lease.releases);
        f.closer.drain();
        assertEquals(1, f.stream(0).closes);
        assertEquals(1, f.lease.releases);
        late.onEvent("closed", "{code:'network'}"); late.onEvent("state", "{state:'online'}");
        idle(); f.settle();
        assertEquals(AdbShare.Phase.IDLE, f.runtime.share.phase);
        assertEquals(1, f.lease.wire.streams.size());
        assertTrue(f.io.isShutdown()); assertTrue(f.closer.isShutdown());
    }

    @Test public void aQrCreationThatCompletesAfterStopIsRevokedBeforeTheLeaseIsReleased() {
        Fixture f = new Fixture("home");
        f.lease.ticket = true;
        f.lease.create = f.runtime::stop;
        f.start(44000);
        f.io.drain();
        assertEquals(AdbShare.Phase.IDLE, f.runtime.share.phase);
        assertEquals(0, f.lease.releases);
        idle();
        assertEquals(0, f.lease.releases);
        f.settle();
        assertEquals(List.of("/adb/pairings", "/adb/pairings/ticket", "release"), f.lease.calls);
        assertEquals(1, f.lease.releases);
        assertEquals(1, f.stream(0).closes);
        assertEquals(1, f.lease.wire.streams.size());
        assertFalse(f.runtime.share.qrPending);
    }

    @Test public void serverAndAccountRevocationCannotCloseAnotherServersStream() {
        Fixture home = new Fixture("home"), office = new Fixture("office");
        home.start(44000); office.start(44001);
        home.lease.wire.online(); office.lease.wire.online(); home.settle(); office.settle();
        AdbShareService.revoke("home", "bob");
        assertEquals(AdbShare.Phase.ONLINE, home.runtime.share.phase);
        AdbShareService.revoke("home", "alice"); home.settle(); office.settle();
        assertNull(AdbShareService.find("home"));
        assertEquals(1, home.stream(0).closes); assertEquals(1, home.lease.releases);
        assertEquals(0, office.stream(0).closes); assertEquals(0, office.lease.releases);
        assertEquals(AdbShare.Phase.ONLINE, office.runtime.share.phase);
    }

    @Test public void heartbeatsEndSharingForExplicitPermissionOrLoginChangesWithoutReconnecting() {
        for (String rejected : List.of("401", "403", "account", "csrf", "disabled")) {
            Fixture f = new Fixture(rejected);
            f.start(44000); f.lease.wire.online(); f.settle();
            if (rejected.equals("account")) f.lease.account = "bob";
            else if (rejected.equals("csrf")) f.lease.csrf = "replacement";
            else if (rejected.equals("disabled")) f.lease.reason = "disabled";
            else f.lease.status = Integer.parseInt(rejected);
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(5, TimeUnit.SECONDS); f.settle();
            assertEquals(rejected, AdbShare.Phase.FAILED, f.runtime.share.phase);
            assertEquals(1, f.stream(0).closes); assertEquals(1, f.lease.releases);
            assertSame(f.runtime, AdbShareService.find(rejected));
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(35, TimeUnit.SECONDS); f.settle();
            assertEquals(1, f.lease.wire.streams.size());
        }
    }

    @Test public void anUnansweredHeartbeatKeepsTheSameOnlineStream() {
        Fixture f = new Fixture("home");
        f.start(44000); f.lease.wire.online(); f.settle();
        f.lease.status = 503;
        Shadows.shadowOf(Looper.getMainLooper()).idleFor(5, TimeUnit.SECONDS); f.settle();
        assertEquals(AdbShare.Phase.ONLINE, f.runtime.share.phase);
        assertEquals(1, f.lease.wire.streams.size());
        assertEquals(0, f.stream(0).closes); assertEquals(0, f.lease.releases);
    }

    @Test public void realTransportLossChecksTheCapturedLoginBeforeRetryingOnTheSameClient() {
        Fixture f = new Fixture("home");
        f.start(44000); f.lease.wire.online(); f.settle();
        f.lease.wire.event("closed", "{code:'network'}"); f.settle();
        assertEquals(AdbShare.Phase.WAITING, f.runtime.share.phase);
        Shadows.shadowOf(Looper.getMainLooper()).idleFor(2, TimeUnit.SECONDS); f.settle();
        assertTrue(f.lease.calls.contains("/me")); assertTrue(f.lease.calls.contains("/adb"));
        assertEquals(2, f.lease.wire.streams.size());
        assertEquals(1, f.stream(0).closes); assertEquals(0, f.stream(1).closes);
        assertEquals(0, f.lease.releases);
    }

    @Test public void stoppedAvailabilityCallbacksCannotReopenTheStream() {
        Fixture f = new Fixture("home");
        f.start(44000); f.lease.wire.online(); f.settle();
        f.lease.wire.event("closed", "{code:'network'}"); f.settle();
        Shadows.shadowOf(Looper.getMainLooper()).idleFor(2, TimeUnit.SECONDS);
        assertFalse(f.io.tasks.isEmpty());
        f.runtime.stop(); f.settle();
        assertEquals(AdbShare.Phase.IDLE, f.runtime.share.phase);
        assertEquals(1, f.lease.wire.streams.size());
        assertEquals(1, f.lease.releases);
    }

    @Test public void serviceDestructionClosesEveryRuntimeAndIgnoresLateEvents() {
        Fixture home = new Fixture("home"), office = new Fixture("office");
        home.start(44000); home.lease.wire.online(); home.settle(); home.foreground();
        office.start(44001); office.lease.wire.online(); office.settle();
        controller.destroy(); controller = null; home.settle(); office.settle();
        assertEquals(AdbShare.Phase.FAILED, home.runtime.share.phase);
        assertEquals(AdbShare.Phase.FAILED, office.runtime.share.phase);
        assertEquals("foreground_unavailable", home.runtime.share.code);
        assertEquals(1, home.stream(0).closes); assertEquals(1, office.stream(0).closes);
        assertEquals(1, home.lease.releases); assertEquals(1, office.lease.releases);
        home.lease.wire.event("state", "{state:'online'}"); office.lease.wire.event("closed", "{code:'network'}");
        assertEquals(AdbShare.Phase.FAILED, home.runtime.share.phase);
        assertEquals(1, office.lease.wire.streams.size());
    }

    @Test public void serviceNetworkChangesReachTheSameClientWithoutAnyUiSubscriber() {
        Fixture f = new Fixture("home");
        AdbShareService.Subscription subscription = AdbShareService.subscribe(server -> {});
        f.start(44000); f.lease.wire.online(); f.settle(); f.foreground();
        subscription.close();
        ReflectionHelpers.callInstanceMethod(controller.get(), "publishNetworkChange");
        f.settle();
        assertEquals(1, f.lease.wire.networkChanges);
        assertEquals(1, f.lease.wire.streams.size());
        assertEquals(0, f.stream(0).closes);
        assertEquals(0, f.lease.releases);
    }

    @Test public void revokingNotificationsClosesAllRuntimeStreamsAndLeases() {
        Fixture home = new Fixture("home"), office = new Fixture("office");
        home.start(44000); home.lease.wire.online(); home.settle(); home.foreground();
        office.start(44001); office.lease.wire.online(); office.settle();
        Shadows.shadowOf(home.app.getSystemService(NotificationManager.class)).setNotificationsEnabled(false);
        Shadows.shadowOf(Looper.getMainLooper()).idleFor(5, TimeUnit.SECONDS);
        home.settle(); office.settle();
        assertEquals("notification_unavailable", home.runtime.share.code);
        assertEquals("notification_unavailable", office.runtime.share.code);
        assertEquals(1, home.stream(0).closes); assertEquals(1, office.stream(0).closes);
        assertEquals(1, home.lease.releases); assertEquals(1, office.lease.releases);
    }

    @Test public void notificationStopOnlyClosesItsOwnRuntimeAndPromotesTheOtherServer() {
        Fixture home = new Fixture("home"), office = new Fixture("office");
        home.start(44000); home.lease.wire.online(); home.settle(); home.foreground();
        office.start(44001); office.lease.wire.online(); office.settle();
        NotificationManager manager = home.app.getSystemService(NotificationManager.class);
        Notification first = Shadows.shadowOf(manager).getAllNotifications().stream()
                .filter(notice -> notice.extras.getString(Notification.EXTRA_TITLE).endsWith("home")).findFirst().orElseThrow();
        Intent stop = Shadows.shadowOf(first.deleteIntent).getSavedIntent();
        controller.get().onStartCommand(stop, 0, 2); home.settle(); office.settle();
        assertEquals(1, home.stream(0).closes); assertEquals(0, office.stream(0).closes);
        assertEquals(AdbShare.Phase.ONLINE, office.runtime.share.phase);
        assertEquals(1, Shadows.shadowOf(manager).getAllNotifications().size());
        assertTrue(Shadows.shadowOf(controller.get()).getLastForegroundNotification().extras.getString(Notification.EXTRA_TITLE).endsWith("office"));
        controller.get().onStartCommand(stop, 0, 3); home.settle(); office.settle();
        assertEquals(1, home.stream(0).closes); assertEquals(0, office.stream(0).closes);
    }

    @Test public void anOfferedRouteOnlyReplacesTheClientAfterActualTransportLoss() {
        Fixture f = new Fixture("home");
        f.start(44000); f.lease.wire.online(); f.settle();
        Lease replacement = new Lease();
        f.runtime.offer(replacement); f.settle();
        assertTrue(f.runtime.uses(replacement.client));
        assertEquals(0, f.stream(0).closes);
        assertEquals(1, f.lease.wire.streams.size());
        assertTrue(replacement.wire.streams.isEmpty());
        f.lease.wire.event("closed", "{code:'network'}"); f.settle();
        Shadows.shadowOf(Looper.getMainLooper()).idleFor(2, TimeUnit.SECONDS); f.settle();
        assertEquals(1, replacement.wire.streams.size());
        assertEquals(1, f.lease.releases);
        assertEquals(0, replacement.releases);
        replacement.wire.online();
        assertEquals(AdbShare.Phase.ONLINE, f.runtime.share.phase);
        f.runtime.stop(); f.settle();
        assertEquals(1, replacement.releases);
    }

    @Test public void stoppingReleasesTheUnusedStandbyAndRejectsLateRouteOffers() {
        Fixture f = new Fixture("home");
        f.start(44000); f.lease.wire.online(); f.settle();
        Lease standby = new Lease(), late = new Lease();
        f.runtime.offer(standby);
        f.runtime.stop(); f.settle();
        assertEquals(1, f.lease.releases); assertEquals(1, standby.releases);
        f.runtime.offer(late); f.settle();
        assertEquals(1, late.releases);
        assertTrue(standby.wire.streams.isEmpty()); assertTrue(late.wire.streams.isEmpty());
        assertEquals(AdbShare.Phase.IDLE, f.runtime.share.phase);
    }

    @Test public void networkChangesAlsoReachADistinctStandbyTransport() {
        Fixture f = new Fixture("home");
        f.start(44000); f.lease.wire.online(); f.settle();
        Lease standby = new Lease();
        f.runtime.offer(standby);
        f.runtime.networkChanged(); f.settle();
        assertEquals(1, f.lease.wire.networkChanges);
        assertEquals(1, standby.wire.networkChanges);
        assertTrue(standby.wire.streams.isEmpty());
    }

    @Test public void oneServiceNetworkEventOnlyResetsASharedDeviceOnce() {
        Fixture home = new Fixture("home"), office = new Fixture("office");
        office.lease.transport = home.lease.transport;
        home.start(44000); office.start(44001);
        home.lease.wire.online(); office.lease.wire.online(); home.settle(); office.settle();
        home.foreground();
        ReflectionHelpers.callInstanceMethod(controller.get(), "publishNetworkChange");
        home.settle(); office.settle();
        assertEquals(1, home.lease.wire.networkChanges + office.lease.wire.networkChanges);
    }

    @Test public void destroyingAStoppedServiceDoesNotEndANewPendingStart() {
        Fixture home = new Fixture("home");
        home.start(44000); home.lease.wire.online(); home.settle(); home.foreground();
        home.runtime.stop(); home.settle();
        Fixture office = new Fixture("office");
        office.start(44001); office.lease.wire.online(); office.settle();
        controller.destroy(); controller = null;
        office.settle();
        assertEquals(AdbShare.Phase.ONLINE, office.runtime.share.phase);
        assertEquals(0, office.stream(0).closes); assertEquals(0, office.lease.releases);
        office.foreground();
        assertEquals(AdbShare.Phase.ONLINE, office.runtime.share.phase);
    }

    @Test public void notificationDenialKeepsTheFailureButNeverOpensATransport() {
        Fixture f = new Fixture("home");
        Shadows.shadowOf(f.app.getSystemService(NotificationManager.class)).setNotificationsEnabled(false);
        f.start(44000); f.settle();
        assertSame(f.runtime, AdbShareService.find("home"));
        assertEquals(AdbShare.Phase.FAILED, f.runtime.share.phase);
        assertEquals("notification_unavailable", f.runtime.share.code);
        assertTrue(f.lease.wire.streams.isEmpty());
        assertEquals(1, f.lease.releases);
    }

    private static void idle() { Shadows.shadowOf(Looper.getMainLooper()).idle(); }
}
