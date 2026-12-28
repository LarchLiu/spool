package com.cloudgeek.spool.android;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.content.pm.ServiceInfo;
import android.net.ConnectivityManager;
import android.net.LinkProperties;
import android.net.Network;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;
import android.widget.RemoteViews;
import androidx.core.app.NotificationCompat;
import androidx.core.app.RemoteInput;
import androidx.core.app.ServiceCompat;
import androidx.core.content.ContextCompat;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.Map;

/** 前台服务持有各服务器的独立 ADB 运行时和通知；界面重建只更换订阅，不关闭隧道。 */
public final class AdbShareService extends Service {
    interface Controls {
        void stop();
        void pair(String code);
        void foregroundUnavailable();
        void notificationUnavailable();
    }
    static final String CHANNEL = "adb-share";
    private static final String LEGACY_PAIRING_CHANNEL = "adb-pairing", SESSION = "adb-share-session", START = "start", STOP = "stop", PAIR = "pair", CODE = "code";
    private static int nextID = 41;
    private static final long NOTIFICATION_CHECK_MS = 5000;

    // 仅在应用主线程访问；生产 Controls 来自独立运行时，不包含 Activity 或 View。
    private static final Map<Controls, Session> sessions = new LinkedHashMap<>();
    private static final Map<String, AdbShareRuntime> runtimes = new LinkedHashMap<>();
    private static final ArrayList<java.lang.ref.WeakReference<Subscription>> subscriptions = new ArrayList<>();
    private static AdbDiscovery.Resolver resolver;
    private static AdbShareService running;
    private ConnectivityManager connectivity;
    private Network network;
    private LinkProperties properties;
    private boolean networkRegistered;
    private final ConnectivityManager.NetworkCallback networkChanges = new ConnectivityManager.NetworkCallback() {
        @Override public void onAvailable(Network available) {
            if (available.equals(network)) return;
            network = available;
            properties = connectivity.getLinkProperties(available);
            publishNetworkChange();
        }
        @Override public void onLost(Network lost) {
            if (!lost.equals(network)) return;
            network = null; properties = null;
            publishNetworkChange();
        }
        @Override public void onLinkPropertiesChanged(Network changed, LinkProperties value) {
            if (!changed.equals(network) || value.equals(properties)) return;
            properties = value;
            publishNetworkChange();
        }
    };

    interface RuntimeFactory {
        AdbShareRuntime create(Context app, AdbShareRuntime.Login login, AdbShareRuntime.Lease lease,
                               AdbDiscovery.Resolver resolver, AdbShareRuntime.Routes routes);
    }
    static final RuntimeFactory DEFAULT_FACTORY = (app, login, lease, resolver, routes) -> new AdbShareRuntime(app, login, lease,
            resolver, java.util.concurrent.Executors.newSingleThreadExecutor(), java.util.concurrent.Executors.newSingleThreadExecutor(), routes);
    static RuntimeFactory runtimeFactory = DEFAULT_FACTORY;

    static AdbShareRuntime find(String serverID) { return runtimes.get(serverID); }

    /** 只在主线程查询；共享设备的界面客户端不能再次分发服务已接管的网络变化。 */
    static boolean ownsTransport(ServerConnections<spoolnet.Client> connections, spoolnet.Client client) {
        if (client == null) return false;
        for (AdbShareRuntime runtime : runtimes.values())
            if (runtime.share.active() && runtime.ownsTransport(connections, client)) return true;
        return false;
    }

    /** 复用同一次登录的在途会话，重复进入页面或配置重建不能重新建立隧道。 */
    static AdbShareRuntime begin(Context context, AdbShareRuntime.Login login, AdbShareRuntime.Lease lease, int port) {
        return begin(context, login, lease, port, null, false);
    }

    static AdbShareRuntime begin(Context context, AdbShareRuntime.Login login, AdbShareRuntime.Lease lease, int port,
                                 AdbShareRuntime.Routes routes, boolean notificationUnavailable) {
        AdbShareRuntime current = runtimes.get(login.serverID);
        if (current != null && current.share.active() && current.login.same(login)) {
            lease.close();
            if (routes != null) routes.close();
            if (notificationUnavailable) current.notificationUnavailable();
            return current;
        }
        if (current != null) current.stop();
        if (resolver == null) resolver = new AdbDiscovery.Resolver(context.getApplicationContext());
        AdbShareRuntime runtime = runtimeFactory.create(context.getApplicationContext(), login, lease, resolver, routes);
        runtimes.put(login.serverID, runtime);
        if (notificationUnavailable) runtime.notificationUnavailable();
        else runtime.start(port);
        return runtime;
    }

    /** 删除、禁用、退出或明确撤权走此路径；不依赖当前可见的服务器。 */
    static void revoke(String serverID) { revoke(serverID, ""); }

    static void revoke(String serverID, String account) {
        AdbShareRuntime runtime = runtimes.get(serverID);
        if (runtime == null || !account.isEmpty() && !account.equals(runtime.login.account)) return;
        runtimes.remove(serverID);
        runtime.stop();
        changed(serverID);
    }

    static void stopAll() {
        for (String serverID : new ArrayList<>(runtimes.keySet())) revoke(serverID);
    }

    static final class Subscription implements AutoCloseable {
        private java.util.function.Consumer<String> listener;
        private Subscription(java.util.function.Consumer<String> listener) { this.listener = listener; }
        @Override public void close() {
            subscriptions.removeIf(reference -> reference.get() == null || reference.get() == this);
            listener = null;
        }
    }

    static Subscription subscribe(java.util.function.Consumer<String> listener) {
        Subscription subscription = new Subscription(listener);
        // 订阅由界面持有；服务不通过回调强引用 Activity 或 View。
        subscriptions.add(new java.lang.ref.WeakReference<>(subscription));
        return subscription;
    }

    static void changed(String serverID) {
        subscriptions.removeIf(reference -> reference.get() == null);
        for (java.lang.ref.WeakReference<Subscription> reference : new ArrayList<>(subscriptions)) {
            Subscription subscription = reference.get();
            if (subscription == null) continue;
            java.util.function.Consumer<String> listener = subscription.listener;
            if (listener != null) {
                // 界面的渲染异常不能中断后台共享或阻止其他界面收到状态。
                try { listener.accept(serverID); } catch (RuntimeException ignored) {}
            }
        }
    }

    private void publishNetworkChange() {
        ArrayList<AdbShareRuntime.Lease> notified = new ArrayList<>();
        for (AdbShareRuntime runtime : new ArrayList<>(runtimes.values())) runtime.networkChanged(notified);
    }
    private Session foreground;
    private final Handler main = new Handler(Looper.getMainLooper());
    private final Runnable notificationCheck = this::checkNotification;
    private final BroadcastReceiver notificationChanges = new BroadcastReceiver() {
        @Override public void onReceive(Context context, Intent intent) {
            if (Build.VERSION.SDK_INT < 28) return;
            if (NotificationManager.ACTION_NOTIFICATION_CHANNEL_BLOCK_STATE_CHANGED.equals(intent.getAction())) {
                String channel = intent.getStringExtra(NotificationManager.EXTRA_NOTIFICATION_CHANNEL_ID);
                if (!CHANNEL.equals(channel)) return;
            }
            checkNotification();
        }
    };

    private static final class Session {
        final Controls owner;
        final int id = nextID++;
        final android.net.Uri identity = android.net.Uri.fromParts(CHANNEL, java.util.UUID.randomUUID().toString(), null);
        Notification notice;
        AdbShare share;
        AdbShareService service;
        Session(Controls owner) { this.owner = owner; }
        Intent command(Context context, String action) {
            return new Intent(context, AdbShareService.class).setAction(action).setData(identity);
        }
    }

    static boolean canNotify(Context context) {
        NotificationManager manager = context.getSystemService(NotificationManager.class);
        return manager.areNotificationsEnabled() && channelEnabled(manager, CHANNEL);
    }

    private static boolean channelEnabled(NotificationManager manager, String id) {
        NotificationChannel channel = manager.getNotificationChannel(id);
        return channel == null || channel.getImportance() != NotificationManager.IMPORTANCE_NONE;
    }

    /** Ordinary share notifications can outlive a killed process, unlike its foreground notice. */
    static void clearOrphanedNotifications(Context context) {
        NotificationManager manager = context.getSystemService(NotificationManager.class);
        for (android.service.notification.StatusBarNotification posted : manager.getActiveNotifications()) {
            Notification notice = posted.getNotification();
            if (!CHANNEL.equals(notice.getChannelId()) && !LEGACY_PAIRING_CHANNEL.equals(notice.getChannelId())) continue;
            String identity = notice.extras == null ? null : notice.extras.getString(SESSION);
            boolean owned = false;
            for (Session session : sessions.values()) {
                if (posted.getTag() == null && posted.getId() == session.id && session.identity.toString().equals(identity)) {
                    owned = true; break;
                }
            }
            if (!owned) manager.cancel(posted.getTag(), posted.getId());
        }
    }

    /** Shows where the share stands, starting the service from the visible Activity for a new share. */
    static boolean show(Context context, Controls owner, AdbShare share, String server, String locale) {
        Context app = context.getApplicationContext();
        boolean starting = !sessions.containsKey(owner);
        Session session = starting ? new Session(owner) : sessions.get(owner);
        try {
            NotificationManager manager = app.getSystemService(NotificationManager.class);
            session.share = share;
            session.notice = notification(app, session, share, server, locale);
            if (!starting) {
                if (running != null) manager.notify(session.id, session.notice);
                return true;
            }
            createChannel(app, locale);
            session.service = running;
            sessions.put(owner, session);
            if (running != null) {
                manager.notify(session.id, session.notice);
                return true;
            }
            // Called from the visible Activity after checking notification permission. A stop
            // before onStartCommand does not leave a foreground-start deadline.
            if (app.startService(session.command(app, START)) != null) return true;
        } catch (RuntimeException ignored) {
            // The caller closes the share if Android does not let this service run.
        }
        return false;
    }

    static void end(Context context, Controls owner) {
        Session ended = sessions.remove(owner);
        if (ended == null) return;
        AdbShareService service = running;
        if (sessions.isEmpty()) {
            running = null;
            if (service != null) {
                service.foreground = null;
                ServiceCompat.stopForeground(service, ServiceCompat.STOP_FOREGROUND_REMOVE);
            }
            context.stopService(new Intent(context, AdbShareService.class));
        } else if (service != null && service.foreground == ended) {
            service.promote(sessions.values().iterator().next());
        }
        context.getSystemService(NotificationManager.class).cancel(ended.id);
    }

    private static PendingIntent command(Context context, Session session, String action, boolean mutable) {
        int flags = mutable ? (Build.VERSION.SDK_INT >= 31 ? PendingIntent.FLAG_MUTABLE : 0) : PendingIntent.FLAG_IMMUTABLE;
        return PendingIntent.getService(context, 0, session.command(context, action), flags);
    }

    static void createChannel(Context context, String locale) {
        NotificationManager manager = context.getSystemService(NotificationManager.class);
        NotificationChannel channel = new NotificationChannel(CHANNEL, NativeText.translate("ADB bridge", locale), NotificationManager.IMPORTANCE_LOW);
        channel.setShowBadge(false);
        manager.createNotificationChannel(channel);
    }

    private static Notification notification(Context context, Session session, AdbShare share, String server, String locale) {
        Notification notice = notification(context, share, server, locale,
                command(context, session, PAIR, true), command(context, session, STOP, false));
        notice.extras.putString(SESSION, session.identity.toString());
        return notice;
    }

    /** Shared with the network-free device probe so it exercises the actual notification UI. */
    static Notification notification(Context context, AdbShare share, String server, String locale, PendingIntent pair, PendingIntent stop) {
        boolean pairing = share.canPair();
        String text = NativeAdbSettings.status(share, locale);
        NotificationCompat.Builder builder = new NotificationCompat.Builder(context, CHANNEL)
                .setSmallIcon(R.drawable.web_icon_smartphone)
                .setContentTitle(NativeText.translate("Sharing this phone", locale) + " · " + server)
                .setContentText(text)
                .setStyle(new NotificationCompat.BigTextStyle().bigText(text))
                .setOngoing(true).setOnlyAlertOnce(true).setShowWhen(false)
                .setCategory(NotificationCompat.CATEGORY_SERVICE)
                .setForegroundServiceBehavior(NotificationCompat.FOREGROUND_SERVICE_IMMEDIATE);
        // Opening Spool can close the system's Wireless debugging dialog and invalidate the code.
        if (!pairing && share.phase != AdbShare.Phase.PAIRING) {
            builder.setContentIntent(PendingIntent.getActivity(context, 0,
                    new Intent(context, MainActivity.class).addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP), PendingIntent.FLAG_IMMUTABLE));
        }
        if (pairing) {
            String label = NativeText.translate("Enter pairing code", locale);
            builder.addAction(new NotificationCompat.Action.Builder(R.drawable.web_icon_keyboard, label, pair)
                    .addRemoteInput(new RemoteInput.Builder(CODE).setLabel(NativeText.translate("Pairing code", locale))
                            .setAllowFreeFormInput(true).build())
                    .setSemanticAction(NotificationCompat.Action.SEMANTIC_ACTION_REPLY)
                    .setShowsUserInterface(false)
                    .setAllowGeneratedReplies(false).build());
            // 小米的普通通知可能把回复当成普通按钮。只换展开视图，保留收起的卡片和渠道。
            if ("xiaomi".equalsIgnoreCase(Build.MANUFACTURER)) {
                RemoteViews expanded = new RemoteViews(context.getPackageName(), R.layout.adb_notification_pairing);
                expanded.setTextViewText(R.id.adb_pairing_hint, text);
                builder.setStyle(new NotificationCompat.DecoratedCustomViewStyle()).setCustomBigContentView(expanded);
            }
        }
        // Android can let the user dismiss even an ongoing notification.
        builder.addAction(0, NativeText.translate("Stop sharing", locale), stop).setDeleteIntent(stop);
        return builder.build();
    }

    @Override public void onCreate() {
        super.onCreate();
        // 尚未收到启动命令的会话也归本实例；之后的新启动不能被旧实例销毁。
        for (Session session : sessions.values()) if (session.service == null) session.service = this;
        clearOrphanedNotifications(this);
        connectivity = getApplicationContext().getSystemService(ConnectivityManager.class);
        if (connectivity != null) {
            network = connectivity.getActiveNetwork();
            properties = network == null ? null : connectivity.getLinkProperties(network);
            try {
                connectivity.registerDefaultNetworkCallback(networkChanges, main);
                networkRegistered = true;
            } catch (RuntimeException error) { endAll(false); }
        }
        if (Build.VERSION.SDK_INT >= 28) {
            IntentFilter filter = new IntentFilter(NotificationManager.ACTION_APP_BLOCK_STATE_CHANGED);
            filter.addAction(NotificationManager.ACTION_NOTIFICATION_CHANNEL_BLOCK_STATE_CHANGED);
            // The system sends these to the affected app; don't accept other apps' broadcasts.
            ContextCompat.registerReceiver(this, notificationChanges, filter, ContextCompat.RECEIVER_NOT_EXPORTED);
        }
        // Android 8 没有渠道阻止广播，仍由 checkNotification 定时检查通知可用性。
    }

    private void checkNotification() {
        main.removeCallbacks(notificationCheck);
        if (running != this || foreground == null) return;
        if (!canNotify(this)) endAll(true);
        // Also catch permission changes on Android versions/devices that omit a broadcast.
        else {
            NotificationManager manager = getSystemService(NotificationManager.class);
            for (Session session : new ArrayList<>(sessions.values())) {
                if (!channelEnabled(manager, session.notice.getChannelId())) session.owner.notificationUnavailable();
            }
            if (running == this && foreground != null) main.postDelayed(notificationCheck, NOTIFICATION_CHECK_MS);
        }
    }

    @Override public int onStartCommand(Intent intent, int flags, int startId) {
        if (sessions.isEmpty()) {
            clearOrphanedNotifications(this);
            stopSelfResult(startId);
            return START_NOT_STICKY;
        }
        // A delayed start or notification action is only valid for its own share.
        Session session = null;
        if (intent != null) for (Session candidate : sessions.values())
            if (candidate.identity.equals(intent.getData())) { session = candidate; break; }
        if (session == null) {
            clearOrphanedNotifications(this);
            return START_NOT_STICKY;
        }
        String action = intent.getAction();
        if (START.equals(action)) {
            session.service = this;
            running = this;
            if (!canNotify(this)) {
                endAll(true);
                return START_NOT_STICKY;
            }
            if (foreground == null) promote(session);
            else getSystemService(NotificationManager.class).notify(session.id, session.notice);
            checkNotification();
        } else if (STOP.equals(action)) session.owner.stop();
        else if (PAIR.equals(action) && session.share.canPair()) {
            Bundle reply = RemoteInput.getResultsFromIntent(intent);
            CharSequence code = reply == null ? null : reply.getCharSequence(CODE);
            // The code is handed over and never stored or logged.
            if (code != null) session.owner.pair(code.toString());
        }
        return START_NOT_STICKY;
    }

    private void promote(Session session) {
        try {
            ServiceCompat.startForeground(this, session.id, session.notice,
                    Build.VERSION.SDK_INT >= 34 ? ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE : 0);
            foreground = session;
        } catch (RuntimeException ignored) {
            endAll(false);
        }
    }

    private void endAll(boolean notificationUnavailable) {
        ArrayList<Session> ended = new ArrayList<>();
        for (Session session : new ArrayList<>(sessions.values())) {
            if (session.service != this) continue;
            ended.add(session);
            sessions.remove(session.owner);
        }
        if (running == this) running = null;
        foreground = null;
        main.removeCallbacks(notificationCheck);
        ServiceCompat.stopForeground(this, ServiceCompat.STOP_FOREGROUND_REMOVE);
        stopSelf();
        for (Session session : ended) {
            getSystemService(NotificationManager.class).cancel(session.id);
            if (notificationUnavailable) session.owner.notificationUnavailable();
            else session.owner.foregroundUnavailable();
        }
    }

    @Override public void onDestroy() {
        if (Build.VERSION.SDK_INT >= 28) unregisterReceiver(notificationChanges);
        if (networkRegistered) connectivity.unregisterNetworkCallback(networkChanges);
        networkRegistered = false;
        main.removeCallbacks(notificationCheck);
        // 启动命令尚未送达时销毁服务也必须终止已登记的传输。
        endAll(false);
        if (runtimes.values().stream().noneMatch(runtime -> runtime.share.active())) resolver = null;
        super.onDestroy();
    }

    @Override public void onTaskRemoved(Intent rootIntent) {
        // 划掉任务属于明确退出，不依赖某个 Activity 是否先收到销毁回调。
        stopAll();
        stopSelf();
        super.onTaskRemoved(rootIntent);
    }

    @Override public IBinder onBind(Intent intent) { return null; }
}
