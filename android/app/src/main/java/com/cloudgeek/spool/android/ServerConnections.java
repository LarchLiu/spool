package com.cloudgeek.spool.android;

import java.util.HashMap;
import java.util.IdentityHashMap;
import java.util.Map;

/** Device leases outlive login views; independent device lanes can acquire/release concurrently. */
final class ServerConnections<T> {
    interface Factory<T> {
        T device() throws Exception;
        T session(T device) throws Exception;
        void close(T client);
    }
    private static final class Device<T> {
        final T client;
        final Factory<T> factory;
        int leases;
        Device(T client, Factory<T> factory) { this.client = client; this.factory = factory; }
    }
    private static final class Lane<T> {
        final String key;
        int users; // 由 ServerConnections 锁保护：待处理操作和已打开的会话。
        Device<T> device; // 设备状态和 I/O 由此 lane 自己的锁保护。
        Lane(String key) { this.key = key; }
    }
    private final Map<String, Lane<T>> lanes = new HashMap<>();
    private static final class Session<T> {
        final Lane<T> lane;
        final java.util.function.Consumer<T> standaloneClose;
        int references = 1;
        Session(Lane<T> lane) { this.lane = lane; standaloneClose = null; }
        Session(java.util.function.Consumer<T> close) { lane = null; standaloneClose = close; }
    }
    private final Map<T, Session<T>> sessions = new IdentityHashMap<>();

    private synchronized Lane<T> reserveLane(String key) {
        Lane<T> lane = lanes.computeIfAbsent(key, Lane::new);
        ++lane.users;
        return lane;
    }

    private synchronized void releaseLane(Lane<T> lane) {
        if (--lane.users == 0) lanes.remove(lane.key);
    }

    T open(String key, Factory<T> factory) throws Exception {
        Lane<T> lane = reserveLane(key);
        boolean leased = false;
        try {
            synchronized (lane) {
                if (lane.device == null) lane.device = new Device<>(factory.device(), factory);
                Device<T> device = lane.device;
                try {
                    T session = factory.session(device.client);
                    ++device.leases;
                    synchronized (this) { sessions.put(session, new Session<>(lane)); }
                    leased = true;
                    return session;
                } finally {
                    closeUnusedDevice(lane);
                }
            }
        } finally {
            if (!leased) releaseLane(lane);
        }
    }

    /** 兼容未经过路由器建立的客户端；调用者原有所有权仍计作一份租约。 */
    synchronized void adopt(T client, java.util.function.Consumer<T> close) {
        sessions.computeIfAbsent(client, ignored -> new Session<>(close));
    }

    synchronized boolean owns(T client) { return sessions.containsKey(client); }

    /** 两个登录视图可能共享同一设备传输；未登记或已释放的客户端不参与网络分发。 */
    synchronized boolean sameDevice(T first, T second) {
        Session<T> a = sessions.get(first), b = sessions.get(second);
        return a != null && b != null && (first == second || a.lane != null && a.lane == b.lane);
    }

    synchronized boolean retain(T client) {
        Session<T> session = sessions.get(client);
        if (session == null) return false;
        ++session.references;
        return true;
    }

    void close(T client) {
        Lane<T> lane;
        java.util.function.Consumer<T> standaloneClose;
        synchronized (this) {
            Session<T> session = sessions.get(client);
            if (session == null || --session.references > 0) return;
            sessions.remove(client);
            lane = session.lane;
            standaloneClose = session.standaloneClose;
        }
        if (standaloneClose != null) { standaloneClose.accept(client); return; }
        try {
            synchronized (lane) {
                Device<T> device = lane.device;
                try {
                    device.factory.close(client);
                } finally {
                    --device.leases;
                    closeUnusedDevice(lane);
                }
            }
        } finally {
            releaseLane(lane);
        }
    }

    private void closeUnusedDevice(Lane<T> lane) {
        Device<T> device = lane.device;
        if (device.leases == 0) {
            lane.device = null;
            device.factory.close(device.client);
        }
    }
}
