package com.cloudgeek.spool.android;

import android.content.Context;
import android.net.ConnectivityManager;
import android.os.Build;
import spoolnet.Client;
import spoolnet.Spoolnet;

/** 设备租约可跨界面存活，工厂只保存应用级依赖与不可变的服务器配置。 */
final class NativeServerConnectionFactory implements ServerConnections.Factory<Client> {
    private final String directory, sessionDirectory, direct, tailscale, relay, origin, lanAddresses;
    private final ConnectionMode mode;
    private final boolean federationRelay;
    private final ConnectivityManager connectivity;

    NativeServerConnectionFactory(Context context, ServerProfiles.Server server,
                                  ConnectionPlan.Endpoint endpoint, String lanAddresses) {
        Context app = context.getApplicationContext();
        directory = server.directory(app.getNoBackupFilesDir(), endpoint.mode);
        sessionDirectory = server.sessionDirectory(app.getNoBackupFilesDir());
        direct = server.plan.direct; tailscale = server.plan.tailscale; relay = server.plan.relay;
        origin = endpoint.origin; mode = endpoint.mode; federationRelay = server.federationRelay;
        this.lanAddresses = lanAddresses;
        connectivity = app.getSystemService(ConnectivityManager.class);
    }

    String key() { return directory + "\0" + origin; }

    @Override public Client device() throws Exception {
        if (mode == ConnectionMode.DIRECT) return Spoolnet.newDirectClient(directory, origin);
        if (mode == ConnectionMode.RELAY) {
            Client client = federationRelay ? Spoolnet.newFederationRelayClient(directory, origin)
                    : Spoolnet.newRelayClient(directory, origin);
            if (!lanAddresses.isEmpty()) client.setLANAddresses(lanAddresses);
            return client;
        }
        Spoolnet.updateInterfaces(NetworkSnapshot.read(connectivity));
        return Spoolnet.newClientForDevice(directory, origin, Build.MODEL);
    }

    @Override public Client session(Client device) throws Exception {
        return device.newSessionClient(sessionDirectory, direct, tailscale, relay);
    }

    @Override public void close(Client client) {
        try { client.close(); } catch (Exception ignored) {}
    }
}
