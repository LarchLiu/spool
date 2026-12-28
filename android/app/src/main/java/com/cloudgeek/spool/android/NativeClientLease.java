package com.cloudgeek.spool.android;

import android.content.Context;
import android.net.ConnectivityManager;
import java.io.IOException;
import java.util.concurrent.atomic.AtomicBoolean;
import org.json.JSONObject;
import spoolnet.Client;
import spoolnet.Spoolnet;

/** 一份独立于 Activity 的已登录客户端租约，不创建新连接或复制登录状态。 */
final class NativeClientLease implements AdbShareRuntime.Lease {
    private final ServerConnections<Client> connections;
    private final Client client;
    private final ConnectivityManager connectivity;
    private final AtomicBoolean closed = new AtomicBoolean();

    private NativeClientLease(Context context, ServerConnections<Client> connections, Client client) {
        this.connections = connections; this.client = client;
        connectivity = context.getApplicationContext().getSystemService(ConnectivityManager.class);
    }

    static NativeClientLease acquire(Context context, ServerConnections<Client> connections, Client client) throws IOException {
        if (client == null || !connections.retain(client)) throw new IOException("Connection is no longer available");
        return new NativeClientLease(context, connections, client);
    }

    /** 旧的非路由入口也使用同一租约表，不能让它的 Activity 直接关闭已借出的客户端。 */
    static NativeClientLease acquireStandalone(Context context, ServerConnections<Client> connections, Client client) throws IOException {
        if (client == null) throw new IOException("Connection is no longer available");
        synchronized (connections) {
            connections.adopt(client, NativeClientLease::closeNative);
            return acquire(context, connections, client);
        }
    }

    static void releaseOwner(ServerConnections<Client> connections, Client client) {
        if (connections.owns(client)) connections.close(client);
        else closeNative(client);
    }

    private static void closeNative(Client client) {
        try { client.close(); } catch (Exception ignored) {}
    }

    @Override public Client client() { return client; }
    @Override public Object request(String path, JSONObject body, String csrf, String locale) throws Exception {
        if (closed.get()) throw new IOException("Connection lease is closed");
        return NativeClientRequest.request(client, path, body, csrf, locale);
    }
    @Override public boolean sameTransport(AdbShareRuntime.Lease other) {
        return other instanceof NativeClientLease lease && connections == lease.connections
                && connections.sameDevice(client, lease.client);
    }
    @Override public void networkChanged() {
        if (closed.get()) return;
        try { Spoolnet.updateInterfaces(NetworkSnapshot.read(connectivity)); }
        catch (Exception ignored) {} // 接口快照失败仍通知已有传输处理真实网络变化。
        client.networkChanged();
    }
    @Override public void close() {
        if (closed.compareAndSet(false, true)) connections.close(client);
    }
}
