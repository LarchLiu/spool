package com.cloudgeek.spool.android;

import android.content.Context;
import android.net.nsd.NsdManager;
import android.net.nsd.NsdServiceInfo;
import android.os.Handler;
import android.os.Looper;
import java.net.InetAddress;
import java.net.NetworkInterface;
import java.util.ArrayDeque;
import java.util.function.BooleanSupplier;
import java.util.function.Consumer;
import java.util.function.IntConsumer;

/** 仅接受属于本机的无线调试服务。本地端口始终通过环回地址访问。 */
final class AdbDiscovery {
    static final String CONNECT = "_adb-tls-connect._tcp", PAIRING = "_adb-tls-pairing._tcp";
    private static final long PATIENCE = 3000;
    private final Resolver resolver;
    private NsdManager.DiscoveryListener discovery;
    private IntConsumer waiting;
    private int epoch;
    private final Runnable timeout = () -> finish(0);

    AdbDiscovery(Resolver resolver) { this.resolver = resolver; }

    /** 兼容 Android 11：同一 NSD 客户端一次只能解析一个服务。所有查找共用此队列。 */
    static final class Resolver {
        private static final long BUSY_RETRY = 200;
        private final NsdManager manager;
        private final Handler main = new Handler(Looper.getMainLooper());
        private final ArrayDeque<Query> queue = new ArrayDeque<>();
        private Query inFlight;

        private static final class Query {
            final NsdServiceInfo service;
            final BooleanSupplier current;
            final Consumer<NsdServiceInfo> completed;
            Query(NsdServiceInfo service, BooleanSupplier current, Consumer<NsdServiceInfo> completed) {
                this.service = service; this.current = current; this.completed = completed;
            }
        }

        Resolver(Context context) { manager = context.getSystemService(NsdManager.class); }

        private void submit(Query query) {
            if (!query.current.getAsBoolean()) return;
            queue.add(query);
            next();
        }

        private void next() {
            while (inFlight == null && !queue.isEmpty()) {
                Query query = queue.remove();
                if (!query.current.getAsBoolean()) continue;
                inFlight = query;
                try {
                    manager.resolveService(query.service, new NsdManager.ResolveListener() {
                        public void onResolveFailed(NsdServiceInfo service, int error) {
                            main.post(() -> complete(query, null, error == NsdManager.FAILURE_ALREADY_ACTIVE));
                        }
                        public void onServiceResolved(NsdServiceInfo service) {
                            main.post(() -> complete(query, service, false));
                        }
                    });
                } catch (RuntimeException error) {
                    inFlight = null;
                    query.completed.accept(null);
                }
            }
        }

        private void complete(Query query, NsdServiceInfo resolved, boolean busy) {
            if (inFlight != query) return;
            inFlight = null;
            if (query.current.getAsBoolean()) {
                if (busy) main.postDelayed(() -> submit(query), BUSY_RETRY);
                else query.completed.accept(resolved);
            }
            next();
        }

        private void discardStale() { queue.removeIf(query -> !query.current.getAsBoolean()); }
    }

    /** 返回一个端口；未发现时返回 0。新的查找替换当前查找。 */
    void find(String type, IntConsumer found) {
        find(type, "", PATIENCE, found);
    }

    /** Android 扫描二维码后才会发布这个特定的服务实例。 */
    void find(String type, String serviceName, long patience, IntConsumer found) {
        finish(0);
        if (resolver.manager == null) { found.accept(0); return; }
        waiting = found;
        final int generation = epoch;
        discovery = new NsdManager.DiscoveryListener() {
            int pending;
            public void onDiscoveryStarted(String serviceType) {}
            public void onDiscoveryStopped(String serviceType) {}
            public void onStartDiscoveryFailed(String serviceType, int error) { resolver.main.post(() -> { if (generation == epoch) finish(0); }); }
            public void onStopDiscoveryFailed(String serviceType, int error) {}
            public void onServiceLost(NsdServiceInfo service) {}
            public void onServiceFound(NsdServiceInfo service) { resolver.main.post(() -> {
                if (generation != epoch || pending >= 16) return;
                if (!serviceName.isEmpty() && !serviceName.equals(service.getServiceName())) return;
                pending++;
                resolver.submit(new Resolver.Query(service, () -> generation == epoch, resolved -> {
                    pending--;
                    if (resolved == null) return;
                    int port = resolved.getPort();
                    if (port > 0 && port <= 65535 && own(resolved.getHost())) finish(port);
                }));
            }); }
        };
        try {
            resolver.manager.discoverServices(type, NsdManager.PROTOCOL_DNS_SD, discovery);
            resolver.main.postDelayed(timeout, patience);
        } catch (RuntimeException error) { finish(0); }
    }

    private static boolean own(InetAddress host) {
        try { return host != null && (host.isLoopbackAddress() || NetworkInterface.getByInetAddress(host) != null); }
        catch (Exception error) { return false; }
    }

    private void finish(int port) {
        resolver.main.removeCallbacks(timeout); ++epoch;
        resolver.discardStale();
        NsdManager.DiscoveryListener current = discovery; discovery = null;
        if (current != null) try { resolver.manager.stopServiceDiscovery(current); } catch (RuntimeException ignored) {}
        IntConsumer found = waiting; waiting = null;
        if (found != null) found.accept(port);
    }

    void close() { waiting = null; finish(0); }
}
