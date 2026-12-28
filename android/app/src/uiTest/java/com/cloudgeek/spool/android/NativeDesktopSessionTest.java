package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.os.Looper;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.LooperMode;

/** 验证窗口交接的协议状态与租约，不依赖真实账号、服务器或视频硬件。 */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeDesktopSessionTest {
    private static final String TOKEN = "x".repeat(43);
    private static void idle() { Shadows.shadowOf(Looper.getMainLooper()).idle(); }
    private static final class Window implements NativeDesktopConnection.Events {
        final List<String> messages = new ArrayList<>(), errors = new ArrayList<>();
        int video;
        public void message(byte[] data, boolean binary) {
            if (binary) video++; else messages.add(new String(data, StandardCharsets.UTF_8));
        }
        public void failed(String reason) { errors.add(reason); }
    }
    private static final class Fixture implements NativeDesktopConnection.Transport, AutoCloseable {
        final MainActivityGoalTest.Queue worker = new MainActivityGoalTest.Queue();
        final List<String> events = new ArrayList<>();
        final NativeDesktopSession session = new NativeDesktopSession(this, worker, () -> events.add("lease-close"));
        NativeDesktopConnection.Listener listener;
        Runnable duringConnect = () -> {}, duringOpen = () -> {};
        int connects, wires, wireCloses;
        boolean available = true, failWireClose;
        public JSONObject request(String path, boolean post) throws Exception {
            events.add(path);
            if (path.equals("/desktop/connect")) {
                connects++; duringConnect.run(); return new JSONObject().put("token", TOKEN);
            }
            return new JSONObject().put("available", available);
        }
        public NativeDesktopConnection.Wire open(String token, NativeDesktopConnection.Listener listener) {
            assertEquals(TOKEN, token); wires++; this.listener = listener; duringOpen.run();
            return new NativeDesktopConnection.Wire() {
                public void send(String command) { events.add(command); }
                public void close() { wireCloses++; events.add("wire-close"); if (failWireClose) throw new IllegalStateException("模拟关闭失败"); }
            };
        }
        void drain() {
            while (!worker.jobs.isEmpty()) { worker.jobs.remove(0).run(); idle(); }
            idle();
        }
        void start(Window window) { session.attach(window); session.connection.start(); drain(); }
        void text(String json) { listener.message(json.getBytes(StandardCharsets.UTF_8), false); idle(); }
        public void close() { session.close(); drain(); assertTrue(worker.isTerminated()); }
    }

    @Test public void configurationHandoffKeepsOneTokenAndWireAndReplaysOnlyTheLatestLayout() {
        try (Fixture f = new Fixture()) {
            Window first = new Window(), next = new Window(); f.start(first);
            f.text("{t:'hello',w:100,h:100}");
            f.session.detach(first);
            assertTrue(f.events.contains("v,0")); assertFalse(f.session.closed());
            f.text("{t:'hello',w:200,h:100}"); f.text("{t:'clip',d:'private'}");
            f.listener.message(new byte[]{1, 2, 3}, true);
            f.text("{t:'ping',s:7}");
            assertTrue(f.events.contains("po,7")); assertEquals(1, first.messages.size()); assertEquals(0, first.video);
            f.session.attach(next); f.session.connection.start(); f.drain();
            assertEquals(List.of("{t:'hello',w:200,h:100}"), next.messages);
            assertEquals(1, f.connects); assertEquals(1, f.wires); assertEquals(0, f.wireCloses);
            f.session.detach(first);
            f.text("{t:'clip',d:'new'}"); assertEquals(2, next.messages.size());
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(Duration.ofSeconds(16)); f.drain();
            assertFalse("已接管的窗口不能被旧窗口超时关闭", f.session.closed());
        }
    }

    @Test public void anUnclaimedConfigurationHandoffExpiresAndReleasesTheLeaseAfterDisconnect() {
        try (Fixture f = new Fixture()) {
            Window window = new Window(); f.start(window); f.session.detach(window);
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(Duration.ofSeconds(14)); f.drain();
            assertFalse(f.session.closed());
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(Duration.ofSeconds(1)); f.drain();
            assertTrue(f.session.closed()); assertEquals(1, f.wireCloses);
            assertTrue(f.events.indexOf("/desktop/disconnect?token=" + TOKEN) < f.events.indexOf("lease-close"));
            assertEquals(1, f.events.stream().filter("lease-close"::equals).count());
        }
    }

    @Test public void detachedServerRevocationClosesWithoutCreatingAnotherSession() {
        try (Fixture f = new Fixture()) {
            Window first = new Window(), next = new Window(); f.start(first); f.session.detach(first);
            f.text("{t:'close'}"); f.drain(); assertTrue(f.session.closed());
            f.session.attach(next); idle(); f.session.connection.start(); f.drain();
            assertEquals(List.of("Desktop connection ended"), next.errors);
            assertEquals(1, f.connects); assertEquals(1, f.wireCloses);
        }
    }

    @Test public void aLateConnectTokenIsRevokedBeforeTheLastClientLeaseIsReleased() {
        try (Fixture f = new Fixture()) {
            f.duringConnect = f.session::close; f.start(new Window());
            assertTrue(f.session.closed()); assertEquals(0, f.wires);
            assertTrue(f.events.indexOf("/desktop/disconnect?token=" + TOKEN) < f.events.indexOf("lease-close"));
        }
    }

    @Test public void aLateWireClosesExactlyOnceBeforeTheLeaseIsReleased() {
        try (Fixture f = new Fixture()) {
            f.duringOpen = f.session::close; f.start(new Window());
            assertTrue(f.session.closed()); assertEquals(1, f.wireCloses);
            assertTrue(f.events.indexOf("wire-close") < f.events.indexOf("lease-close"));
            assertTrue(f.events.indexOf("/desktop/disconnect?token=" + TOKEN) < f.events.indexOf("lease-close"));
        }
    }

    @Test public void detachedAvailabilityChecksRemainActiveAndExplicitCloseStopsAllFutureWork() {
        try (Fixture f = new Fixture()) {
            Window window = new Window(); f.start(window); f.session.detach(window); f.available = false;
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(Duration.ofSeconds(5)); f.drain();
            assertTrue(f.session.closed()); assertEquals(1, f.wireCloses); assertTrue(window.errors.isEmpty());
            int count = f.events.size(); f.session.close(); f.session.connection.send("k,65,1");
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(Duration.ofSeconds(30)); f.drain();
            assertEquals(count, f.events.size());
        }
    }

    @Test public void localCloseFailureStillRevokesTheTokenAndReleasesTheLease() {
        try (Fixture f = new Fixture()) {
            f.start(new Window()); f.failWireClose = true; f.session.close(); f.drain();
            assertTrue(f.session.closed()); assertEquals(1, f.wireCloses);
            assertTrue(f.events.indexOf("/desktop/disconnect?token=" + TOKEN) < f.events.indexOf("lease-close"));
            assertTrue(f.worker.isTerminated());
        }
    }

    @Test public void aTransportFailureStillReleasesTheLeaseWhenLocalWireCloseThrows() {
        try (Fixture f = new Fixture()) {
            Window window = new Window(); f.start(window); f.failWireClose = true;
            f.listener.ended(); idle(); f.drain();
            assertTrue(f.session.closed()); assertEquals(1, f.wireCloses);
            assertEquals(List.of("Desktop connection ended"), window.errors);
            assertTrue(f.events.indexOf("/desktop/disconnect?token=" + TOKEN) < f.events.indexOf("lease-close"));
        }
    }

    @Test public void aConcurrentHelloCannotOvertakeTheLayoutReplayedDuringAttach() throws Exception {
        try (Fixture f = new Fixture()) {
            Window first = new Window(); f.start(first);
            String old = "{t:'hello',w:100,h:100}", latest = "{t:'hello',w:200,h:100}";
            f.text(old); f.session.detach(first);
            List<String> received = new java.util.concurrent.CopyOnWriteArrayList<>();
            var entered = new java.util.concurrent.CountDownLatch(1);
            var delivered = new java.util.concurrent.CountDownLatch(1);
            Thread update = new Thread(() -> {
                entered.countDown();
                f.listener.message(latest.getBytes(StandardCharsets.UTF_8), false);
            });
            try {
                f.session.attach(new NativeDesktopConnection.Events() {
                    public void message(byte[] data, boolean binary) {
                        String value = new String(data, StandardCharsets.UTF_8);
                        if (value.equals(old)) {
                            update.start();
                            try {
                                assertTrue(entered.await(2, java.util.concurrent.TimeUnit.SECONDS));
                                delivered.await(200, java.util.concurrent.TimeUnit.MILLISECONDS);
                            } catch (InterruptedException error) { throw new AssertionError(error); }
                        }
                        received.add(value);
                        if (value.equals(latest)) delivered.countDown();
                    }
                    public void failed(String reason) { fail(reason); }
                });
            } finally { update.join(2000); }
            assertFalse(update.isAlive());
            assertEquals(List.of(old, latest), received);
        }
    }

    @Test public void invalidLayoutTerminatesBeforeReplayOrDecoderAllocation() {
        try (Fixture f = new Fixture()) {
            Window window = new Window(); f.start(window); f.text("{t:'hello',w:0,h:100}"); f.drain();
            assertTrue(f.session.closed()); assertTrue(window.messages.isEmpty());
            assertEquals(List.of("Could not decode desktop video"), window.errors);
        }
    }
}
