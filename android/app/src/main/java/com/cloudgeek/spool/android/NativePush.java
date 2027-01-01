package com.cloudgeek.spool.android;

import android.Manifest;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.PackageManager;
import android.os.Build;
import android.util.Base64;
import androidx.core.app.NotificationCompat;
import com.google.android.gms.tasks.Task;
import com.google.android.gms.tasks.Tasks;
import com.google.firebase.FirebaseApp;
import com.google.firebase.FirebaseOptions;
import com.google.firebase.messaging.FirebaseMessaging;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.security.SecureRandom;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.Map;
import java.util.UUID;
import javax.crypto.Cipher;
import javax.crypto.spec.GCMParameterSpec;
import javax.crypto.spec.SecretKeySpec;
import org.json.JSONArray;
import org.json.JSONObject;

/** Per-install push state. Each server/account has a separate authenticated route. */
final class NativePush {
    static final String OPEN = "com.cloudgeek.spool.android.OPEN_PUSH";
    static final String RESULTS = "spool-task-results", APPROVALS = "spool-approvals", MESSAGES = "spool-messages";
    static final int PERMISSION = 7105;
    private static final int B64 = Base64.URL_SAFE | Base64.NO_WRAP | Base64.NO_PADDING;
    interface Listener { void event(String server, JSONObject value); }
    static volatile Listener listener;
    record FirebaseConfig(String applicationID, String apiKey, String projectID, String senderID) {
        static FirebaseConfig parse(Object value) throws org.json.JSONException {
            if (!(value instanceof JSONObject config)) throw new org.json.JSONException("Invalid Firebase options");
            String app = field(config, "application_id"), key = field(config, "api_key");
            String project = field(config, "project_id"), sender = field(config, "sender_id");
            if (!sender.matches("[0-9]{1,20}") || !app.matches("1:" + sender + ":android:[a-fA-F0-9]{1,128}")
                    || !project.matches("[a-z][a-z0-9-]{4,62}") || !key.matches("[a-zA-Z0-9_-]{1,256}"))
                throw new org.json.JSONException("Invalid Firebase options");
            return new FirebaseConfig(app, key, project, sender);
        }
        private static String field(JSONObject config, String name) throws org.json.JSONException {
            if (config.opt(name) instanceof String value) return value;
            throw new org.json.JSONException("Invalid Firebase options");
        }
        String scope() {
            try {
                byte[] bytes = (applicationID + "\n" + apiKey + "\n" + projectID + "\n" + senderID).getBytes(StandardCharsets.UTF_8);
                return "spool-push-" + Base64.encodeToString(MessageDigest.getInstance("SHA-256").digest(bytes), B64);
            } catch (NoSuchAlgorithmException impossible) { throw new AssertionError(impossible); }
        }
    }
    record Registration(FirebaseConfig config, String token) {}
    interface TokenProvider {
        Task<String> get(Context context, FirebaseConfig config);
        Task<Void> delete(Context context, FirebaseConfig config);
    }
    static final Tokens tokens = new Tokens(new TokenProvider() {
        @Override public Task<String> get(Context context, FirebaseConfig config) { return messaging(context, config).getToken(); }
        @Override public Task<Void> delete(Context context, FirebaseConfig config) { return messaging(context, config).deleteToken(); }
    });
    // The SDK owns persisted tokens. This process state only coordinates concurrent
    // callbacks and ensures a stale 410 can't delete a replacement registration.
    static final class Tokens {
        private static final long RENEW_INTERVAL = 15 * 60_000;
        private final TokenProvider provider;
        private final Map<FirebaseConfig, TokenState> scopes = new HashMap<>();
        private static final class TokenState {
            long renewAfter;
            Registration current;
            Task<String> fetching;
            Task<Void> deleting;
        }
        Tokens(TokenProvider provider) { this.provider = provider; }
        synchronized Task<Registration> get(Context context, FirebaseConfig config) {
            if (!enabled(context) || !permitted(context)) return Tasks.forException(new IllegalStateException("Notifications disabled"));
            if (!scopes.containsKey(config) && scopes.size() >= MAX_FIREBASE_APPS)
                return Tasks.forException(new IllegalStateException("Too many Firebase configurations in this process"));
            TokenState state = scopes.computeIfAbsent(config, ignored -> new TokenState());
            if (state.deleting != null) {
                // A failed delete must not prevent a future explicit revalidation.
                return state.deleting.continueWithTask(Runnable::run, ignored -> get(context, config));
            }
            Task<String> fetch = state.fetching;
            if (fetch == null) {
                fetch = provider.get(context, config);
                state.fetching = fetch;
                fetch.addOnCompleteListener(Runnable::run, task -> {
                    synchronized (this) {
                        state.fetching = null;
                        if (task.isSuccessful() && task.getResult() != null && !task.getResult().isEmpty()) {
                            String token = task.getResult();
                            if (state.current == null || !token.equals(state.current.token())) state.current = new Registration(config, token);
                        }
                    }
                });
            }
            return fetch.onSuccessTask(Runnable::run, token -> registration(state, token));
        }
        private synchronized Task<Registration> registration(TokenState state, String token) {
            return state.current != null && state.current.token().equals(token) ? Tasks.forResult(state.current)
                    : Tasks.forException(new IllegalStateException("No current notification token"));
        }
        synchronized boolean current(Registration registration) {
            TokenState state = scopes.get(registration.config());
            return state != null && state.current == registration;
        }
        synchronized void renew(Context context, Registration expired) {
            if (!enabled(context) || !permitted(context) || !current(expired)) return;
            TokenState state = scopes.get(expired.config());
            long now = android.os.SystemClock.elapsedRealtime();
            if (state.deleting != null || now < state.renewAfter) return;
            if (state.fetching != null) {
                // Recheck after a concurrent fetch in case it already supplied
                // a replacement token for this config.
                state.fetching.addOnCompleteListener(Runnable::run, ignored -> renew(context, expired));
                return;
            }
            state.renewAfter = now + RENEW_INTERVAL;
            state.current = null;
            try {
                state.deleting = provider.delete(context, expired.config());
                state.deleting.addOnCompleteListener(Runnable::run, deletion -> {
                    synchronized (this) { state.deleting = null; }
                });
            } catch (RuntimeException ignored) { /* The next revalidation can retry. */ }
        }
    }
    // FirebaseMessaging 25.0.1 registers an Application lifecycle callback per
    // instance; FirebaseApp.delete() does not dispose it. Bound this process's
    // instances without deleting SDK tokens for projects that may still be used.
    private static final int MAX_FIREBASE_APPS = 32;
    private static synchronized FirebaseMessaging messaging(Context context, FirebaseConfig config) {
        FirebaseApp app;
        String name = config.scope();
        try { app = FirebaseApp.getInstance(name); }
        catch (IllegalStateException missing) {
            if (FirebaseApp.getApps(context).size() >= MAX_FIREBASE_APPS) throw new IllegalStateException("Too many Firebase configurations in this process");
            // An older Spool could enable Firebase auto-init for the whole APK.
            // In 25.0.1 that preference overrides the manifest for named apps too.
            SharedPreferences sdk = context.getSharedPreferences("com.google.firebase.messaging", Context.MODE_PRIVATE);
            if (sdk.contains("auto_init")) sdk.edit().remove("auto_init").apply();
            app = FirebaseApp.initializeApp(context, new FirebaseOptions.Builder().setApplicationId(config.applicationID())
                    .setApiKey(config.apiKey()).setProjectId(config.projectID()).setGcmSenderId(config.senderID()).build(), name);
        }
        // The SDK's app-specific lookup is package private; this public component
        // lookup is the same implementation and never needs a default FirebaseApp.
        FirebaseMessaging messaging = app.get(FirebaseMessaging.class);
        if (messaging == null) throw new IllegalStateException("Firebase Messaging unavailable");
        return messaging;
    }
    record Viewed(String server, String account, String chat, String peer) {
        static final Viewed NONE = new Viewed("", "", "", "");
    }
    record Revocation(String route, String account, String origin, String identity, String stamp) {
        boolean matches(String account, String origin, String identity) {
            // A same-ingress login may predate identity discovery. The request
            // still carries the saved ID and cannot succeed on a different server.
            return this.account.equals(account) && (sameServer(this.origin, this.identity, origin, identity)
                    || identity.isEmpty() && !this.origin.isEmpty() && this.origin.equals(origin));
        }
    }
    record Target(JSONObject note, String key) {}
    private static boolean sameServer(String savedOrigin, String savedIdentity, String origin, String identity) {
        return savedIdentity.isEmpty() ? !savedOrigin.isEmpty() && savedOrigin.equals(origin) : savedIdentity.equals(identity);
    }
    private static volatile Viewed viewed = Viewed.NONE;
    // Requests from successive activities must not reorder an old subscribe after a revoke.
    static final java.util.concurrent.ExecutorService requests = java.util.concurrent.Executors.newSingleThreadExecutor();

    static SharedPreferences prefs(Context context) { return context.getSharedPreferences("push", Context.MODE_PRIVATE); }
    static boolean enabled(Context context) { return prefs(context).getBoolean("enabled", false); }
    static boolean serverEnabled(Context context, String server) { return !prefs(context).getBoolean("muted:" + server, false); }
    static boolean setServerEnabled(Context context, String server, boolean enabled) {
        return setServerEnabled(context, prefs(context), server, enabled);
    }
    // 通知静音依赖落盘结果；失败须在投递锁释放前同步回滚路由与通知状态。
    @android.annotation.SuppressLint("ApplySharedPref")
    static synchronized boolean setServerEnabled(Context context, SharedPreferences prefs, String server, boolean enabled) {
        String muted = "muted:" + server;
        Map<String, ?> before = prefs.getAll();
        SharedPreferences.Editor edit = prefs.edit();
        if (enabled) edit.remove(muted); else edit.putBoolean(muted, true);
        ArrayList<String> notices = enabled ? new ArrayList<>() : stageRevoke(prefs, edit, server);
        if (edit.commit()) {
            cancelNotices(context, notices);
            return true;
        }
        // commit(false) can still publish the edit to in-process readers. Restore
        // the affected keys before releasing the lock shared with FCM delivery.
        ArrayList<String> keys = new ArrayList<>(notices);
        keys.add(muted);
        if (!enabled) {
            String route = (String) before.get("server:" + server);
            if (route != null && !route.isEmpty()) java.util.Collections.addAll(keys, "server:" + server,
                    "route:" + route, "seen:" + route, "latest:" + route, "revoke:" + route);
        }
        SharedPreferences.Editor rollback = prefs.edit();
        for (String key : keys) {
            Object value = before.get(key);
            if (value == null) rollback.remove(key);
            else if (value instanceof Boolean flag) rollback.putBoolean(key, flag);
            else if (value instanceof String text) rollback.putString(key, text);
        }
        rollback.commit();
        return false;
    }
    static String text(Context context, String language, int id) {
        if (language.isEmpty() || language.equals("system")) return context.getString(id);
        android.content.res.Configuration config = new android.content.res.Configuration(context.getResources().getConfiguration());
        // 通知文案来自完整随包语言资源；Gradle 已关闭语言拆分，不需 Play Core 下载。
        //noinspection AppBundleLocaleChanges
        config.setLocale(java.util.Locale.forLanguageTag(language));
        return context.createConfigurationContext(config).getString(id);
    }
    static void view(Viewed current) { viewed = current; }
    static void channels(Context context) {
        NotificationManager manager = context.getSystemService(NotificationManager.class);
        String language = prefs(context).getString("language", "system");
        manager.createNotificationChannel(new NotificationChannel(RESULTS, text(context, language, R.string.push_results), NotificationManager.IMPORTANCE_DEFAULT));
        manager.createNotificationChannel(new NotificationChannel(APPROVALS, text(context, language, R.string.push_approvals), NotificationManager.IMPORTANCE_HIGH));
        manager.createNotificationChannel(new NotificationChannel(MESSAGES, text(context, language, R.string.push_messages), NotificationManager.IMPORTANCE_HIGH));
    }
    static java.util.Set<String> blockedChannels(Context context) {
        NotificationManager manager = context.getSystemService(NotificationManager.class);
        java.util.Set<String> blocked = new java.util.HashSet<>();
        for (String id : java.util.List.of(RESULTS, APPROVALS, MESSAGES)) {
            NotificationChannel channel = manager.getNotificationChannel(id);
            if (channel == null) continue;
            if (channel.getImportance() == NotificationManager.IMPORTANCE_NONE) blocked.add(id);
            else if (Build.VERSION.SDK_INT >= 28 && channel.getGroup() != null) {
                android.app.NotificationChannelGroup group = manager.getNotificationChannelGroup(channel.getGroup());
                if (group != null && group.isBlocked()) blocked.add(id);
            }
        }
        return blocked;
    }
    static boolean permitted(Context context) {
        return context.getSystemService(NotificationManager.class).areNotificationsEnabled()
                && (Build.VERSION.SDK_INT < 33 || context.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED);
    }
    static JSONObject route(Context context, String server, String account, String name, String origin) {
        return route(context, server, account, name, origin, "");
    }
    static synchronized JSONObject route(Context context, String server, String account, String name, String origin, String identity) {
        SharedPreferences prefs = prefs(context);
        String id = prefs.getString("server:" + server, "");
        JSONObject route = object(prefs.getString("route:" + id, "{}"));
        String known = route.optString("identity"), savedOrigin = route.optString("origin");
        // A cached login may predate Relay setup. Keep the known binding on its
        // original ingress and require the authenticated config before subscribing.
        boolean same = sameServer(savedOrigin, known, origin, identity) || !known.isEmpty() && identity.isEmpty() && savedOrigin.equals(origin);
        if (!account.equals(route.optString("account")) || !same) {
            revoke(context, server);
            // Keep remote cleanup independent of whether the replacement ever registers.
            id = UUID.randomUUID().toString();
            byte[] secret = new byte[32]; new SecureRandom().nextBytes(secret);
            route = new JSONObject();
            NativeChatState.put(route, "key", Base64.encodeToString(secret, B64));
            NativeChatState.put(route, "origin", origin);
        }
        NativeChatState.put(route, "route", id); NativeChatState.put(route, "server", server);
        NativeChatState.put(route, "account", account); NativeChatState.put(route, "name", name);
        if (!identity.isEmpty()) NativeChatState.put(route, "identity", identity);
        // Persist the route before any subscribe request can reach the server.
        if (!route.toString().equals(prefs.getString("route:" + id, ""))) {
            SharedPreferences.Editor edit = prefs.edit().putString("server:" + server, id).putString("route:" + id, route.toString());
            if (!edit.commit()) return null;
        }
        return route;
    }
    // 退出时须同步丢弃本地密钥并保存远端撤销任务，不能把安全边界延后到异步写入。
    @android.annotation.SuppressLint("ApplySharedPref")
    static synchronized void revoke(Context context, String server) {
        SharedPreferences prefs = prefs(context);
        SharedPreferences.Editor edit = prefs.edit();
        ArrayList<String> notices = stageRevoke(prefs, edit, server);
        // Discard the local key and persist remote cleanup in the same transaction.
        edit.commit();
        cancelNotices(context, notices);
    }
    private static ArrayList<String> stageRevoke(SharedPreferences prefs, SharedPreferences.Editor edit, String server) {
        String id = prefs.getString("server:" + server, "");
        if (!id.isEmpty()) {
            JSONObject route = object(prefs.getString("route:" + id, "{}"));
            edit.remove("server:" + server).remove("route:" + id).remove("seen:" + id).remove("latest:" + id);
            String account = route.optString("account");
            if (!account.isEmpty()) {
                JSONObject pending = new JSONObject();
                NativeChatState.put(pending, "account", account);
                NativeChatState.put(pending, "origin", route.optString("origin"));
                NativeChatState.put(pending, "identity", route.optString("identity"));
                NativeChatState.put(pending, "stamp", UUID.randomUUID().toString());
                edit.putString("revoke:" + id, pending.toString());
            }
        }
        ArrayList<String> notices = new ArrayList<>();
        for (Map.Entry<String, ?> entry : prefs.getAll().entrySet()) {
            if (entry.getKey().startsWith("notice:") && entry.getValue() instanceof String value
                    && server.equals(object(value).optString("server"))) {
                edit.remove(entry.getKey()); notices.add(entry.getKey());
            }
        }
        return notices;
    }
    private static void cancelNotices(Context context, ArrayList<String> notices) {
        NotificationManager manager = context.getSystemService(NotificationManager.class);
        for (String notice : notices) manager.cancel(notice, 1);
    }
    static ArrayList<Revocation> revocations(Context context) {
        ArrayList<Revocation> pending = new ArrayList<>();
        for (Map.Entry<String, ?> entry : prefs(context).getAll().entrySet()) {
            if (!entry.getKey().startsWith("revoke:") || !(entry.getValue() instanceof String value)) continue;
            JSONObject route = object(value);
            pending.add(new Revocation(entry.getKey().substring("revoke:".length()), route.optString("account"),
                    route.optString("origin"), route.optString("identity"), value));
        }
        return pending;
    }
    static boolean revoking(Context context, String route) { return prefs(context).contains("revoke:" + route); }
    static synchronized boolean revoking(Context context, Revocation pending) {
        return pending.stamp.equals(prefs(context).getString("revoke:" + pending.route, null));
    }
    // 只同步移除已确认的这一代撤销记录，避免退出后尚有异步落盘影响重启恢复。
    @android.annotation.SuppressLint("ApplySharedPref")
    static synchronized void revoked(Context context, Revocation pending) {
        if (revoking(context, pending)) prefs(context).edit().remove("revoke:" + pending.route).commit();
    }
    static synchronized JSONObject bindProject(Context context, String server, String id, String project, String identity) {
        if (!currentRoute(context, server, id)) return null;
        SharedPreferences prefs = prefs(context);
        JSONObject route = object(prefs.getString("route:" + id, "{}"));
        String known = route.optString("identity");
        if (!known.isEmpty() && !known.equals(identity)) return null;
        boolean rotate = !route.optString("project_id").equals(project);
        if (!rotate && (identity.isEmpty() || identity.equals(known))) return route;
        SharedPreferences.Editor edit = prefs.edit();
        if (rotate) {
            // Reject notifications in flight from the preceding Firebase project.
            clear(context, server, "", "");
            byte[] secret = new byte[32]; new SecureRandom().nextBytes(secret);
            NativeChatState.put(route, "key", Base64.encodeToString(secret, B64));
            NativeChatState.put(route, "project_id", project);
            edit.remove("seen:" + id).remove("latest:" + id);
        }
        if (!identity.isEmpty()) NativeChatState.put(route, "identity", identity);
        return edit.putString("route:" + id, route.toString()).commit() ? route : null;
    }
    static synchronized boolean currentSubscription(Context context, String server, String route, String key, String project) {
        if (!enabled(context) || !serverEnabled(context, server) || !permitted(context) || !currentRoute(context, server, route)) return false;
        JSONObject stored = object(prefs(context).getString("route:" + route, "{}"));
        return key.equals(stored.optString("key")) && project.equals(stored.optString("project_id"));
    }
    static boolean currentRoute(Context context, String server, String route) {
        return !route.isEmpty() && route.equals(prefs(context).getString("server:" + server, ""));
    }
    static synchronized boolean currentNotice(Context context, JSONObject note) {
        String route = note.optString("route"), event = note.optString("id"), server = note.optString("server");
        if (!enabled(context) || !serverEnabled(context, server) || !currentRoute(context, server, route) || event.isEmpty()) return false;
        JSONObject current = object(prefs(context).getString(tag(note), "{}"));
        return route.equals(current.optString("route")) && event.equals(current.optString("id"));
    }
    private static String routeKey(Context context, String route) {
        return object(prefs(context).getString("route:" + route, "{}")).optString("key");
    }
    static synchronized boolean currentTarget(Context context, Target target) {
        return currentNotice(context, target.note) && target.key.equals(routeKey(context, target.note.optString("route")));
    }
    static synchronized void clear(Context context, String server, String chat, String peer) {
        SharedPreferences prefs = prefs(context);
        SharedPreferences.Editor edit = prefs.edit();
        NotificationManager manager = context.getSystemService(NotificationManager.class);
        for (Map.Entry<String, ?> entry : prefs.getAll().entrySet()) if (entry.getKey().startsWith("notice:") && entry.getValue() instanceof String) {
            JSONObject note = object((String) entry.getValue());
            if (server.equals(note.optString("server")) && (chat.isEmpty() && peer.isEmpty()
                    || !chat.isEmpty() && chat.equals(note.optString("chat")) || !peer.isEmpty() && peer.equals(note.optString("peer")))) {
                manager.cancel(entry.getKey(), 1); edit.remove(entry.getKey());
                // Treat a viewed event as handled even if its FCM copy arrives later.
                remember(edit, prefs, note.optString("route"), note.optString("id"));
            }
        }
        edit.apply();
    }
    static JSONObject object(String value) { try { return new JSONObject(value); } catch (Exception ignored) { return new JSONObject(); } }
    static String tag(JSONObject note) { return tag(note.optString("server"), note.optString("user"), note.optString("chat"), note.optString("peer")); }
    private static String tag(String server, String account, String chat, String peer) {
        return "notice:" + server + ":" + account + ":" + chat + ":" + peer;
    }
    private static void remember(SharedPreferences.Editor edit, SharedPreferences prefs, String route, String id) {
        if (id.isEmpty()) return;
        JSONArray seen;
        try { seen = new JSONArray(prefs.getString("seen:" + route, "[]")); } catch (Exception ignored) { seen = new JSONArray(); }
        JSONArray next = new JSONArray();
        for (int i = Math.max(0, seen.length() - 127); i < seen.length(); i++) if (!id.equals(seen.optString(i))) next.put(seen.optString(i));
        next.put(id); edit.putString("seen:" + route, next.toString());
    }
    static synchronized void handled(Context context, String server, String id) {
        SharedPreferences prefs = prefs(context); String route = prefs.getString("server:" + server, "");
        if (route.isEmpty()) return;
        SharedPreferences.Editor edit = prefs.edit(); remember(edit, prefs, route, id); edit.apply();
    }
    static synchronized void observed(Context context, String server, JSONObject note) {
        String chat = note.optString("chat");
        long at = note.optLong("sent_at");
        if (at <= 0 || !validID(chat) || !NativeSessionNotifications.validKind(note.optString("kind"))) return;
        SharedPreferences prefs = prefs(context);
        String route = prefs.getString("server:" + server, "");
        JSONObject registration = object(prefs.getString("route:" + route, "{}"));
        String account = note.optString("user");
        if (route.isEmpty() || !registration.optString("account").equals(account)) return;
        JSONObject latest = object(prefs.getString("latest:" + route, "{}"));
        if (latest.optLong(chat) >= at) return;
        NativeChatState.put(latest, chat, at);
        if (latest.length() > 128) {
            String oldest = ""; long oldestAt = Long.MAX_VALUE;
            java.util.Iterator<String> ids = latest.keys();
            while (ids.hasNext()) {
                String id = ids.next();
                if (latest.optLong(id) < oldestAt) { oldest = id; oldestAt = latest.optLong(id); }
            }
            latest.remove(oldest);
        }
        SharedPreferences.Editor edit = prefs.edit().putString("latest:" + route, latest.toString());
        String tag = tag(server, account, chat, "");
        JSONObject pending = object(prefs.getString(tag, "{}"));
        if (route.equals(pending.optString("route")) && pending.optLong("sent_at") < at) {
            // The previous notification no longer describes the session. A push
            // for this newer event can still post its own localized notification.
            edit.remove(tag);
            context.getSystemService(NotificationManager.class).cancel(tag, 1);
        }
        edit.apply();
    }
    static JSONObject decode(String route, String secret, String payload) throws Exception {
        byte[] bytes = Base64.decode(payload, B64), key = Base64.decode(secret, B64);
        if (bytes.length < 28 || bytes.length > 3000 || key.length != 32) throw new IllegalArgumentException("Invalid push payload");
        Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
        cipher.init(Cipher.DECRYPT_MODE, new SecretKeySpec(key, "AES"), new GCMParameterSpec(128, bytes, 0, 12));
        cipher.updateAAD(route.getBytes(StandardCharsets.UTF_8));
        return new JSONObject(new String(cipher.doFinal(bytes, 12, bytes.length - 12), StandardCharsets.UTF_8));
    }
    private static boolean validID(String value) { return value.matches("[a-zA-Z0-9_][a-zA-Z0-9_-]{7,127}"); }
    static synchronized boolean receive(Context context, Map<String, String> data) {
        if (!enabled(context)) return false;
        SharedPreferences prefs = prefs(context);
        String id = data.getOrDefault("route", "");
        JSONObject route = object(prefs.getString("route:" + id, "{}"));
        String server = route.optString("server");
        if (server.isEmpty() || !serverEnabled(context, server) || !id.equals(prefs.getString("server:" + server, ""))) return false;
        try {
            JSONObject note = decode(id, route.getString("key"), data.getOrDefault("payload", ""));
            String event = note.optString("id"), kind = note.optString("kind");
            long age = System.currentTimeMillis() - note.optLong("sent_at");
            boolean message = kind.equals("direct_message") || kind.equals("group_message");
            if (age > 300000 || age < -30000 || !validID(event) || !route.optString("account").equals(note.optString("user"))
                    || (!message && (!NativeSessionNotifications.validKind(kind) || !validID(note.optString("chat"))))
                    || message && !validID(note.optString("peer"))) return false;
            JSONArray seen = new JSONArray(prefs.getString("seen:" + id, "[]"));
            for (int i = 0; i < seen.length(); i++) if (event.equals(seen.optString(i))) return false;
            if (!message && object(prefs.getString("latest:" + id, "{}")).optLong(note.optString("chat")) > note.optLong("sent_at")) return false;
            observed(context, server, note);
            SharedPreferences.Editor edit = prefs.edit(); remember(edit, prefs, id, event);
            note.put("server", server).put("route", id);
            Viewed current = viewed;
            boolean reading = current.server.equals(server) && current.account.equals(note.optString("user"))
                    && (message ? current.peer.equals(note.optString("peer")) : current.chat.equals(note.optString("chat")));
            if (reading) { edit.apply(); return false; }
            String tag = tag(note);
            if (object(prefs.getString(tag, "{}")).optLong("sent_at") > note.optLong("sent_at")) { edit.apply(); return false; }
            ArrayList<String> notices = new ArrayList<>();
            for (String stored : prefs.getAll().keySet()) if (stored.startsWith("notice:")) notices.add(stored);
            notices.sort(java.util.Comparator.comparingLong(stored -> object(prefs.getString(stored, "{}")).optLong("sent_at")));
            while (notices.size() >= 128 && !notices.contains(tag)) {
                String oldest = notices.remove(0); edit.remove(oldest); context.getSystemService(NotificationManager.class).cancel(oldest, 1);
            }
            edit.putString(tag, note.toString()).apply();
            Listener callback = listener;
            if (callback != null) callback.event(server, note);
            if (!permitted(context)) return false;
            channels(context);
            Intent open = new Intent(context, MainActivity.class).setAction(OPEN).setData(android.net.Uri.parse("spool-push:" + id + ":" + event))
                    .putExtra("notice", tag).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_CLEAR_TOP);
            PendingIntent pending = PendingIntent.getActivity(context, 0, open, PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);
            String channel = message ? MESSAGES : kind.equals("approval") ? APPROVALS : RESULTS;
            int icon = message ? R.drawable.web_icon_message : kind.equals("work_recovery") ? R.drawable.web_icon_info
                    : kind.equals("approval") ? R.drawable.web_icon_shield_question
                    : kind.equals("failed") ? R.drawable.web_icon_circle_x : R.drawable.web_icon_circle_check;
            NotificationCompat.Builder builder = new NotificationCompat.Builder(context, channel).setSmallIcon(icon)
                    .setContentTitle(note.optString("title")).setContentText(route.optString("name") + " · " + note.optString("body"))
                    .setSubText(route.optString("name")).setAutoCancel(true).setOnlyAlertOnce(false).setContentIntent(pending)
                    .setVisibility(NotificationCompat.VISIBILITY_PRIVATE).setGroup("spool:" + server);
            if (!message) {
                WebPalette colors = new WebPalette(false);
                builder.setColor(kind.equals("work_recovery") ? colors.muted : kind.equals("approval") ? colors.notificationApproval : kind.equals("failed") ? colors.notificationFailed : colors.notificationCompleted);
            }
            if (message) {
                String name = note.optString("sender", "");
                if (name.isEmpty()) name = note.optString("title");
                androidx.core.app.Person sender = new androidx.core.app.Person.Builder().setName(name).build();
                builder.setCategory(NotificationCompat.CATEGORY_MESSAGE).setStyle(new NotificationCompat.MessagingStyle(
                        new androidx.core.app.Person.Builder().setName("Spool").build())
                        .setConversationTitle(note.optString("title")).setGroupConversation(kind.equals("group_message"))
                        .addMessage(note.optString("body"), note.optLong("sent_at"), sender));
            }
            context.getSystemService(NotificationManager.class).notify(tag, 1, builder.build());
            return true;
        } catch (Exception ignored) { return false; }
    }
    static synchronized Target target(Context context, Intent intent) {
        if (intent == null || !OPEN.equals(intent.getAction())) return null;
        String tag = intent.getStringExtra("notice");
        if (tag == null || !tag.startsWith("notice:")) return null;
        JSONObject note = object(prefs(context).getString(tag, "{}"));
        String route = note.optString("route");
        if (!("spool-push:" + route + ":" + note.optString("id")).equals(intent.getDataString())
                || !currentNotice(context, note)) return null;
        String key = routeKey(context, route);
        return key.isEmpty() ? null : new Target(note, key);
    }
    static ArrayList<JSONObject> pending(Context context, String server) {
        ArrayList<JSONObject> notes = new ArrayList<>();
        for (Map.Entry<String, ?> entry : prefs(context).getAll().entrySet()) if (entry.getKey().startsWith("notice:") && entry.getValue() instanceof String) {
            JSONObject note = object((String) entry.getValue()); if (server.equals(note.optString("server"))) notes.add(note);
        }
        return notes;
    }
}
