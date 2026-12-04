package com.cloudgeek.spool.android;

import java.util.function.Consumer;
import java.util.function.IntConsumer;

/** 在主线程维护一个短期二维码邀请，不依赖当前显示的服务器。 */
final class AdbQrPairing {
    private static final long WINDOW = 30000;
    static final class Ticket {
        final String id, service;
        final long remainingMillis;
        Ticket(String id, String service, long remainingMillis) {
            this.id = id; this.service = service; this.remainingMillis = remainingMillis;
        }
    }
    interface Host {
        Runnable create(Consumer<Ticket> result);
        void dismiss(Ticket ticket);
        void discover(String service, long timeout, IntConsumer found);
        void cancelDiscovery();
        void later(Runnable task, long millis);
        void cancel(Runnable task);
        long now();
        void pair(Ticket ticket, int port);
        default void waiting(boolean value) {}
    }
    private final Host host;
    private final Runnable timeout = this::stop;
    private Ticket ticket;
    private Runnable cancelCreate;
    private int epoch;
    AdbQrPairing(Host host) { this.host = host; }

    void start() {
        stop();
        int token = epoch;
        long deadline = host.now() + WINDOW;
        host.waiting(true);
        if (token != epoch) return;
        host.later(timeout, WINDOW);
        Runnable cancel = host.create(created -> {
            if (token != epoch) { if (created != null) host.dismiss(created); return; }
            if (created == null) { stop(); return; }
            ticket = created;
            long remaining = Math.min(created.remainingMillis, deadline - host.now());
            if (remaining <= 0) { stop(); return; }
            long expires = host.now() + remaining;
            host.cancel(timeout);
            host.later(timeout, remaining);
            host.discover(created.service, remaining, port -> {
                if (token != epoch) return;
                if (port <= 0 || host.now() >= expires) { stop(); return; }
                // 只有服务器验证并消费邀请后才移除二维码；不能先调用撤销接口。
                ticket = null;
                stop();
                host.pair(created, port);
            });
        });
        if (token == epoch) cancelCreate = cancel;
        else cancel.run();
    }

    void stop() {
        ++epoch;
        host.cancel(timeout);
        Runnable cancel = cancelCreate; cancelCreate = null;
        if (cancel != null) cancel.run();
        host.cancelDiscovery();
        Ticket old = ticket; ticket = null;
        if (old != null) host.dismiss(old);
        host.waiting(false);
    }
}
