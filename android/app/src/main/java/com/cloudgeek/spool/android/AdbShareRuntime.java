package com.cloudgeek.spool.android;

import android.content.Context;
import android.os.Handler;
import android.os.Looper;
import android.os.SystemClock;
import java.io.IOException;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.Map;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.function.Consumer;
import org.json.JSONObject;
import spoolnet.ADBStream;
import spoolnet.Client;

/** 每服务器的 ADB 运行时；仅使用应用上下文，不持有界面或 Activity 的执行器。 */
final class AdbShareRuntime implements AdbShareService.Controls {
    /** 租用现有已登录客户端及其网络资源；释放不能关闭其他使用者的份额。 */
    interface Lease extends AutoCloseable {
        Client client();
        Object request(String path, JSONObject body, String csrf, String locale) throws Exception;
        default void networkChanged() { client().networkChanged(); }
        default boolean sameTransport(Lease other) { return client() == other.client(); }
        @Override void close();
    }

    /** 同一次登录的不可变快照；配置重建不得更新凭据或替换原有隧道。 */
    static final class Login {
        final String serverID, account, csrf, serverName, locale, deviceKey;
        Login(String serverID, String account, String csrf, String serverName, String locale, String deviceKey) {
            this.serverID = serverID; this.account = account; this.csrf = csrf;
            this.serverName = serverName; this.locale = locale; this.deviceKey = deviceKey;
        }
        boolean same(Login other) {
            return serverID.equals(other.serverID) && account.equals(other.account) && csrf.equals(other.csrf);
        }
    }

    /** 后台恢复复用生产连接工厂与路由器，只保存启动时的不可变配置。 */
    static final class Routes {
        private final Context app;
        private final ServerConnections<Client> connections;
        private final java.util.List<ConnectionPlan.Endpoint> endpoints;
        private final Map<ConnectionPlan.Endpoint, NativeServerConnectionFactory> factories = new HashMap<>();
        private final String locale;
        private ConnectionRouter<Client> router;
        Routes(Context context, ServerConnections<Client> connections, ServerProfiles.Server server,
               ConnectionMode preferred, String locale) {
            app = context.getApplicationContext(); this.connections = connections; this.locale = locale;
            endpoints = java.util.List.copyOf(server.plan.autoSwitch ? server.plan.ordered(preferred) : server.plan.candidates(preferred));
            for (ConnectionPlan.Endpoint endpoint : endpoints)
                factories.put(endpoint, new NativeServerConnectionFactory(app, server, endpoint, ""));
        }
        void attach(java.util.concurrent.Executor worker, Consumer<Runnable> dispatch) {
            router = new ConnectionRouter<>(worker, dispatch, new ConnectionRouter.Backend<Client>() {
                public Client open(ConnectionPlan.Endpoint endpoint) throws Exception {
                    NativeServerConnectionFactory factory = factories.get(endpoint);
                    return connections.open(factory.key(), factory);
                }
                public ConnectionRecovery.Snapshot health(Client client) throws Exception {
                    JSONObject value = new JSONObject(client.health());
                    return new ConnectionRecovery.Snapshot(value.optString("state", "Unknown"), value.optString("https", "Not checked"),
                            value.optString("problem"), value.optString("authURL"), value.optString("message"));
                }
                public ConnectionRouter.Session session(Client client) throws Exception {
                    try {
                        JSONObject value = (JSONObject) NativeClientRequest.request(client, "/me", null, "", locale);
                        JSONObject user = value.optJSONObject("user");
                        if (user == null || user.optString("id").isEmpty()) throw new IOException("无效的登录响应");
                        return new ConnectionRouter.Session(user.optString("id"), value.toString());
                    } catch (MainActivity.ApiFailure error) { if (error.status == 401 || error.status == 403) return null; throw error; }
                }
                public String login(Client client) throws Exception { throw new IOException("后台 ADB 不发起新的登录"); }
                public void close(Client client) { connections.close(client); }
            });
        }
        void recover(String account, Consumer<Lease> result) {
            router.select(endpoints, account, true, false, new ConnectionRouter.Listener<Client>() {
                public void sampled(ConnectionPlan.Endpoint endpoint, ConnectionRecovery.Snapshot health, boolean signedIn) {}
                public void selected(ConnectionRouter.Candidate<Client> candidate) {
                    try { result.accept(NativeClientLease.acquire(app, connections, candidate.client)); }
                    catch (Exception error) { result.accept(null); }
                }
                public void unavailable() { result.accept(null); }
            });
        }
        void close() { if (router != null) router.stop(); }
    }

    private static final long ACCESS_CHECK_MS = 5000;
    final Login login;
    final AdbShare share;
    final AdbQrPairing qr;
    private final Context app;
    private Held current, standby;
    private final Routes routes;
    private final AdbDiscovery discovery, qrDiscovery;
    private final Handler main = new Handler(Looper.getMainLooper());
    private final ExecutorService io, closer;
    private final AtomicInteger pending = new AtomicInteger();
    private final AtomicBoolean released = new AtomicBoolean();
    private final Map<String, QrDismissal> qrDismissals = new HashMap<>();
    private final Runnable accessCheck = this::checkAccess;
    private boolean checkingAccess, accessScheduled;
    private volatile boolean disposed, closingResources;

    AdbShareRuntime(Context context, Login login, Lease lease, AdbDiscovery.Resolver resolver) {
        this(context, login, lease, resolver, Executors.newSingleThreadExecutor(), Executors.newSingleThreadExecutor());
    }

    /** 测试可注入私有执行队列，生产始终由会话独立持有并清理。 */
    AdbShareRuntime(Context context, Login login, Lease lease, AdbDiscovery.Resolver resolver,
                    ExecutorService io, ExecutorService closer) {
        this(context, login, lease, resolver, io, closer, null);
    }

    AdbShareRuntime(Context context, Login login, Lease lease, AdbDiscovery.Resolver resolver,
                    ExecutorService io, ExecutorService closer, Routes routes) {
        app = context.getApplicationContext();
        this.login = login; this.io = io; this.closer = closer; this.routes = routes;
        current = hold(lease);
        if (routes != null) routes.attach(task -> execute(io, task), main::post);
        discovery = new AdbDiscovery(resolver); qrDiscovery = new AdbDiscovery(resolver);
        share = new AdbShare(new AdbShare.Host() {
            public void port(boolean pairing, java.util.function.IntConsumer found) {
                discovery.find(pairing ? AdbDiscovery.PAIRING : AdbDiscovery.CONNECT, found);
            }
            public void cancelDiscovery() { discovery.close(); }
            public AdbShare.Link share(int port, AdbShare.Events events) throws Exception { return open(null, null, port, events); }
            public AdbShare.Link pair(String code, int port, AdbShare.Events events) throws Exception { return open(code, null, port, events); }
            public AdbShare.Link pairInvitation(String id, int port, AdbShare.Events events) throws Exception { return open(null, id, port, events); }
            public void availability(Consumer<String> result) { resumeAccess(result); }
            public void later(Runnable task, long millis) { main.postDelayed(task, millis); }
            public void cancel(Runnable task) { main.removeCallbacks(task); }
            public long now() { return SystemClock.elapsedRealtime(); }
            public double random() { return Math.random(); }
        }, this::changed);
        qr = new AdbQrPairing(new AdbQrPairing.Host() {
            public Runnable create(Consumer<AdbQrPairing.Ticket> result) { return createQr(result); }
            public void dismiss(AdbQrPairing.Ticket ticket) { dismissQr(ticket.id); }
            public void discover(String service, long timeout, java.util.function.IntConsumer found) {
                qrDiscovery.find(AdbDiscovery.PAIRING, service, timeout, found);
            }
            public void cancelDiscovery() { qrDiscovery.close(); }
            public void later(Runnable task, long millis) { main.postDelayed(task, millis); }
            public void cancel(Runnable task) { main.removeCallbacks(task); }
            public long now() { return SystemClock.elapsedRealtime(); }
            public void pair(AdbQrPairing.Ticket ticket, int port) {
                if (disposed || !share.pairInvitation(ticket.id, port)) dismissQr(ticket.id);
            }
            public void waiting(boolean value) { share.qrPending(value); }
        });
    }

    private static final class Held {
        final Lease lease;
        final AtomicInteger users = new AtomicInteger();
        final AtomicBoolean released = new AtomicBoolean();
        volatile boolean retired;
        Held(Lease lease) { this.lease = lease; }
    }

    private Held hold(Lease lease) { return new Held(lease); }
    boolean uses(Client client) {
        return current.lease.client() == client || standby != null && standby.lease.client() == client;
    }
    boolean ownsTransport(ServerConnections<Client> connections, Client client) {
        return !disposed && (connections.sameDevice(current.lease.client(), client)
                || standby != null && connections.sameDevice(standby.lease.client(), client));
    }
    void offer(Lease lease) {
        if (disposed || uses(lease.client())) { execute(closer, lease::close); return; }
        if (standby != null) retire(standby);
        standby = hold(lease);
    }
    private void adoptStandby() {
        if (standby == null) return;
        Held old = current; current = standby; standby = null; retire(old);
    }
    private void retire(Held held) { held.retired = true; releaseHeld(held); }
    private void releaseHeld(Held held) {
        if (held.retired && held.users.get() == 0 && held.released.compareAndSet(false, true))
            execute(closer, held.lease::close);
    }
    private void heldFinished(Held held) { held.users.decrementAndGet(); releaseHeld(held); }

    private final class QrDismissal {
        final Held held;
        final String id;
        boolean done;
        QrDismissal(Held held, String id) { this.held = held; this.id = id; held.users.incrementAndGet(); }
        void consume() { if (!done) { done = true; heldFinished(held); } }
        void dismiss() {
            if (done) return;
            executeHeld(io, held, () -> {
                try { held.lease.request("/adb/pairings/" + id, new JSONObject(), login.csrf, login.locale); }
                catch (Exception ignored) {}
            });
            consume();
        }
    }

    void start(int port) {
        if (disposed || share.active()) return;
        share.start(port);
        if (!disposed && share.canPair()) qr.start();
    }

    private AdbShare.Link open(String code, String invitation, int port, AdbShare.Events events) throws Exception {
        Held held = current;
        if (disposed || held.lease.client() == null) throw new IOException("ADB 会话已结束");
        spoolnet.EventListener listener = (kind, data) -> {
            String value = "", text = "";
            try {
                JSONObject fields = new JSONObject(data);
                value = fields.optString(kind.equals("ready") ? "serial" : kind.equals("state") ? "state" : "code");
                text = fields.optString("message");
            } catch (Exception ignored) {}
            final String first = value, second = text;
            main.post(() -> {
                if (disposed) return;
                if (invitation != null) {
                    if (kind.equals("paired")) {
                        QrDismissal consumed = qrDismissals.remove(invitation);
                        if (consumed != null) consumed.consume();
                    }
                    else if (kind.equals("closed")) dismissQr(invitation);
                }
                events.event(kind, first, second);
            });
        };
        Client client = held.lease.client();
        held.users.incrementAndGet();
        final ADBStream stream;
        try {
            stream = invitation != null ? client.pairADBInvitation(login.csrf, invitation, port, listener)
                    : code != null ? client.pairADB(login.csrf, code, port, listener)
                    : client.shareADB(login.csrf, login.deviceKey, port, listener);
        } catch (Exception error) { heldFinished(held); throw error; }
        AtomicBoolean closed = new AtomicBoolean();
        return () -> {
            if (!closed.compareAndSet(false, true)) return;
            if (invitation != null) dismissQr(invitation);
            executeHeld(closer, held, () -> { try { stream.close(); } finally { heldFinished(held); } });
        };
    }

    private Runnable createQr(Consumer<AdbQrPairing.Ticket> result) {
        AtomicBoolean cancelled = new AtomicBoolean();
        JSONObject body;
        try {
            // 沿用 Activity 的偏好文件，序列在应用主线程分配，不读取或复制其他登录资料。
            android.content.SharedPreferences prefs = app.getSharedPreferences("MainActivity", Context.MODE_PRIVATE);
            long sequence = prefs.getLong("adbPairingSequence", 0) + 1;
            prefs.edit().putLong("adbPairingSequence", sequence).apply();
            body = new JSONObject().put("device", login.deviceKey).put("name", android.os.Build.MODEL).put("sequence", sequence);
        } catch (Exception error) { result.accept(null); return () -> {}; }
        Held held = current;
        dispatchHeld(held, () -> {
            if (cancelled.get() || disposed) return null;
            JSONObject value = (JSONObject) held.lease.request("/adb/pairings", body, login.csrf, login.locale);
            return new AdbQrPairing.Ticket(value.getString("id"), value.getString("service"), value.getLong("remaining_ms"));
        }, ticket -> {
            if (ticket != null) qrDismissals.put(ticket.id, new QrDismissal(held, ticket.id));
            // 已取消的创建仍交给二维码控制器撤销；完成回调前始终保留客户端租约。
            result.accept(ticket);
        });
        return () -> cancelled.set(true);
    }

    private void dismissQr(String id) {
        QrDismissal dismiss = qrDismissals.remove(id);
        if (dismiss != null) dismiss.dismiss();
    }

    private void readAccess(Consumer<String> result) {
        if (disposed) { result.accept(null); return; }
        Held held = current;
        dispatchHeld(held, () -> {
            try {
                JSONObject session = (JSONObject) held.lease.request("/me", null, login.csrf, login.locale);
                JSONObject account = session.optJSONObject("user");
                if (account == null || !login.account.equals(account.optString("id"))
                        || !login.csrf.equals(session.optString("csrf"))) return "auth_expired";
                JSONObject value = (JSONObject) held.lease.request("/adb", null, login.csrf, login.locale);
                return value.optBoolean("available") ? "" : value.optString("reason", "unavailable");
            } catch (MainActivity.ApiFailure error) {
                if (error.status == 401 || error.status == 403) return "not_authorized";
                throw error;
            }
        }, reason -> { if (!disposed) result.accept(reason); });
    }

    /** 只有真实断流后的重试才接管备用或重新选择线路；心跳绝不替换健康隧道。 */
    private void resumeAccess(Consumer<String> result) {
        if (disposed) return;
        if (standby != null) { adoptStandby(); readAccess(result); return; }
        if (routes == null) { readAccess(result); return; }
        Held held = current;
        dispatchHeld(held, () -> {
            JSONObject health = new JSONObject(held.lease.client().health());
            return new ConnectionRecovery.Snapshot(health.optString("state"), health.optString("https"),
                    health.optString("problem"), health.optString("authURL"), health.optString("message")).healthy();
        }, healthy -> {
            if (disposed || share.phase != AdbShare.Phase.WAITING) return;
            if (standby != null) { adoptStandby(); readAccess(result); }
            else if (Boolean.TRUE.equals(healthy)) readAccess(result);
            else routes.recover(login.account, recovered -> {
                if (recovered == null) { if (!disposed) result.accept(null); return; }
                if (disposed || share.phase != AdbShare.Phase.WAITING) { execute(closer, recovered::close); return; }
                offer(recovered); adoptStandby(); readAccess(result);
            });
        });
    }

    private void checkAccess() {
        accessScheduled = false;
        if (disposed || !share.active()) return;
        if (checkingAccess) { scheduleAccess(); return; }
        checkingAccess = true;
        readAccess(reason -> {
            checkingAccess = false;
            // 无响应不等同撤权；传输自身处理真实断网，心跳不得人为替换健康隧道。
            if (reason != null && !reason.isEmpty()) share.accessUnavailable(reason);
            if (!disposed) scheduleAccess();
        });
    }

    private void scheduleAccess() {
        if (accessScheduled || disposed) return;
        accessScheduled = true;
        main.postDelayed(accessCheck, ACCESS_CHECK_MS);
    }

    void networkChanged() { networkChanged(new ArrayList<>()); }

    /** 主线程按设备去重；备用路线也由服务负责，不能遗漏或重复重置共享运输。 */
    void networkChanged(java.util.List<Lease> notified) {
        if (disposed) return;
        notifyNetwork(current, notified);
        if (standby != null) notifyNetwork(standby, notified);
    }

    private void notifyNetwork(Held held, java.util.List<Lease> notified) {
        for (Lease lease : notified) if (held.lease.sameTransport(lease)) return;
        notified.add(held.lease);
        executeHeld(io, held, held.lease::networkChanged);
    }

    private void changed() {
        if (qr != null && !share.canPair()) qr.stop();
        if (!disposed && share.active()) {
            if (!AdbShareService.canNotify(app)) share.notificationUnavailable();
            else if (!AdbShareService.show(app, this, share, login.serverName, login.locale)) share.foregroundUnavailable();
            if (!disposed) scheduleAccess();
        } else {
            closeResources();
            AdbShareService.end(app, this);
        }
        AdbShareService.changed(login.serverID);
    }

    private void closeResources() {
        if (disposed) return;
        closingResources = true;
        disposed = true;
        main.removeCallbacks(accessCheck); accessScheduled = false;
        if (qr != null) qr.stop();
        discovery.close(); qrDiscovery.close();
        for (String id : new ArrayList<>(qrDismissals.keySet())) dismissQr(id);
        if (routes != null) routes.close();
        retire(current);
        if (standby != null) { retire(standby); standby = null; }
        closingResources = false;
        releaseWhenDrained();
    }

    @Override public void stop() {
        share.stop();
        closeResources();
        AdbShareService.end(app, this);
    }
    void pair(String code, int port) { if (!disposed) share.pair(code, port); }
    @Override public void pair(String code) { pair(code, 0); }
    @Override public void foregroundUnavailable() { share.foregroundUnavailable(); closeResources(); }
    @Override public void notificationUnavailable() { share.notificationUnavailable(); closeResources(); }

    private interface Operation<T> { T run() throws Exception; }

    /** 完成回调也属于在途操作，迟到的邀请先撤销，再释放网络租约。 */
    private <T> void dispatchHeld(Held held, Operation<T> operation, Consumer<T> completed) {
        held.users.incrementAndGet();
        pending.incrementAndGet();
        try {
            io.execute(() -> {
                T answer = null;
                try { answer = operation.run(); } catch (Exception ignored) {}
                final T value = answer;
                main.post(() -> {
                    try { completed.accept(value); }
                    finally { heldFinished(held); finished(); }
                });
            });
        } catch (java.util.concurrent.RejectedExecutionException error) {
            try { completed.accept(null); } finally { heldFinished(held); finished(); }
        }
    }

    private void executeHeld(ExecutorService executor, Held held, Runnable task) {
        held.users.incrementAndGet();
        execute(executor, () -> { try { task.run(); } finally { heldFinished(held); } });
    }

    private void execute(ExecutorService executor, Runnable task) {
        pending.incrementAndGet();
        Runnable owned = () -> { try { task.run(); } finally { finished(); } };
        try { executor.execute(owned); }
        catch (java.util.concurrent.RejectedExecutionException error) { owned.run(); }
    }

    private void finished() {
        pending.decrementAndGet();
        releaseWhenDrained();
    }

    private void releaseWhenDrained() {
        if (!disposed || closingResources || pending.get() != 0 || !released.compareAndSet(false, true)) return;
        io.shutdown();
        closer.shutdown();
    }
}
