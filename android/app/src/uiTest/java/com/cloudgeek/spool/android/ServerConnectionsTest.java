package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;
import org.junit.Test;

public class ServerConnectionsTest {
    @Test public void independentLoginsLeaseOneDeviceUntilTheLastSessionCloses() throws Exception {
        ServerConnections<Object> connections = new ServerConnections<>();
        List<Object> opened = new ArrayList<>(), closed = new ArrayList<>();
        ServerConnections.Factory<Object> factory = new ServerConnections.Factory<>() {
            public Object device() { Object value = new Object(); opened.add(value); return value; }
            public Object session(Object device) { assertSame(opened.get(0), device); return new Object(); }
            public void close(Object client) { closed.add(client); }
        };
        Object ordinary = connections.open("device/https", factory), a = connections.open("device/https", factory), d = connections.open("device/https", factory);
        assertEquals(1, opened.size()); assertNotSame(ordinary, a); assertNotSame(a, d);
        connections.close(a); connections.close(a);
        assertEquals(List.of(a), closed);
        connections.close(ordinary); assertEquals(List.of(a, ordinary), closed);
        connections.close(d); assertEquals(List.of(a, ordinary, d, opened.get(0)), closed);
    }

    @Test public void recordingLeaseOutlivesItsActivityButDoesNotLeakTheDevice() throws Exception {
        ServerConnections<Object> connections = new ServerConnections<>();
        List<Object> closed = new ArrayList<>(); Object device = new Object();
        Object client = connections.open("device", new ServerConnections.Factory<>() {
            public Object device() { return device; }
            public Object session(Object client) { return new Object(); }
            public void close(Object client) { closed.add(client); }
        });
        assertTrue(connections.retain(client));
        connections.close(client);
        assertTrue(closed.isEmpty());
        connections.close(client);
        assertEquals(List.of(client, device), closed);
        assertFalse(connections.retain(client));
    }

    @Test public void retainingARecordingSessionNeverWaitsForOtherTransportIO() throws Exception {
        ServerConnections<Object> connections = new ServerConnections<>();
        CountDownLatch opening = new CountDownLatch(1), resumeOpen = new CountDownLatch(1);
        CountDownLatch closing = new CountDownLatch(1), resumeClose = new CountDownLatch(1);
        ServerConnections.Factory<Object> plain = new ServerConnections.Factory<>() {
            public Object device() { return new Object(); }
            public Object session(Object client) { return new Object(); }
            public void close(Object client) {}
        };
        Object live = connections.open("live", plain);
        var workers = Executors.newFixedThreadPool(3);
        try {
            var slow = workers.submit(() -> connections.open("slow", new ServerConnections.Factory<>() {
                public Object device() throws Exception { opening.countDown(); assertTrue(resumeOpen.await(10, TimeUnit.SECONDS)); return new Object(); }
                public Object session(Object client) { return new Object(); }
                public void close(Object client) {
                    closing.countDown();
                    try { assertTrue(resumeClose.await(10, TimeUnit.SECONDS)); }
                    catch (InterruptedException error) { throw new AssertionError(error); }
                }
            }));
            assertTrue(opening.await(5, TimeUnit.SECONDS));
            assertTrue(workers.submit(() -> connections.retain(live)).get(5, TimeUnit.SECONDS));
            resumeOpen.countDown();
            Object slowClient = slow.get(5, TimeUnit.SECONDS);
            var close = workers.submit(() -> connections.close(slowClient));
            assertTrue(closing.await(5, TimeUnit.SECONDS));
            assertTrue(workers.submit(() -> connections.retain(live)).get(5, TimeUnit.SECONDS));
            Object independent = workers.submit(() -> connections.open("third", plain)).get(5, TimeUnit.SECONDS);
            connections.close(independent);
            resumeClose.countDown(); close.get(5, TimeUnit.SECONDS);
        } finally {
            resumeOpen.countDown(); resumeClose.countDown(); workers.shutdownNow();
            connections.close(live); connections.close(live); connections.close(live);
        }
    }

    @Test public void standaloneClientKeepsTheSameConnectionUntilItsLastOwnerReleasesIt() {
        ServerConnections<Object> connections = new ServerConnections<>();
        Object client = new Object(); List<Object> closed = new ArrayList<>();
        connections.adopt(client, closed::add);
        assertTrue(connections.retain(client));
        connections.close(client);
        assertTrue(closed.isEmpty()); assertTrue(connections.owns(client));
        connections.close(client); connections.close(client);
        assertEquals(List.of(client), closed);
        assertFalse(connections.retain(client)); assertFalse(connections.owns(client));
    }

    @Test public void adoptingAnExistingRouteNeverReplacesItsDeviceOwnership() throws Exception {
        ServerConnections<Object> connections = new ServerConnections<>();
        Object device = new Object(); List<Object> closed = new ArrayList<>();
        Object client = connections.open("device", new ServerConnections.Factory<>() {
            public Object device() { return device; }
            public Object session(Object client) { return new Object(); }
            public void close(Object client) { closed.add(client); }
        });
        connections.adopt(client, ignored -> fail("不能替换已注册路由的设备释放器"));
        assertTrue(connections.retain(client));
        connections.close(client); assertTrue(closed.isEmpty());
        connections.close(client); assertEquals(List.of(client, device), closed);
    }

    @Test public void onlyLiveLoginViewsOfTheSameDeviceShareNetworkOwnership() throws Exception {
        ServerConnections<Object> connections = new ServerConnections<>();
        ServerConnections.Factory<Object> factory = new ServerConnections.Factory<>() {
            public Object device() { return new Object(); }
            public Object session(Object client) { return new Object(); }
            public void close(Object client) {}
        };
        Object first = connections.open("shared", factory), second = connections.open("shared", factory);
        Object other = connections.open("other", factory), standalone = new Object();
        connections.adopt(standalone, ignored -> {});
        try {
            assertTrue(connections.sameDevice(first, second)); assertTrue(connections.sameDevice(second, first));
            assertTrue(connections.sameDevice(first, first)); assertTrue(connections.sameDevice(standalone, standalone));
            assertFalse(connections.sameDevice(first, other)); assertFalse(connections.sameDevice(first, standalone));
            assertFalse(connections.sameDevice(null, first)); assertFalse(connections.sameDevice(null, null));
            connections.close(first); assertFalse(connections.sameDevice(first, second));
            assertTrue(connections.sameDevice(second, second));
        } finally { connections.close(first); connections.close(second); connections.close(other); connections.close(standalone); }
    }

    @Test public void failedSessionReleasesOnlyAnOtherwiseUnusedDevice() throws Exception {
        ServerConnections<Object> connections = new ServerConnections<>();
        List<Object> closed = new ArrayList<>(); Object device = new Object();
        ServerConnections.Factory<Object> broken = new ServerConnections.Factory<>() {
            public Object device() { return device; }
            public Object session(Object client) throws Exception { throw new java.io.IOException("invalid session directory"); }
            public void close(Object client) { closed.add(client); }
        };
        assertThrows(java.io.IOException.class, () -> connections.open("device", broken));
        assertEquals(List.of(device), closed);
    }
}
