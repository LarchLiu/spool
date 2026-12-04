package com.cloudgeek.spool.android;

import android.app.Activity;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.widget.TextView;
import androidx.core.app.RemoteInput;
import java.io.File;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.util.UUID;
import org.json.JSONException;
import org.json.JSONObject;

/** Posts the production notification without starting sharing, a service, or a network connection. */
public final class NativeAdbNotificationProbeActivity extends Activity {
    private static final int ID = 100;
    private static final String REPORT = "adb-notification.json", TOKEN = "probe-token";

    private TextView page;

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        page = new TextView(this);
        page.setPadding(32, 64, 32, 32);
        page.setTextSize(20);
        setContentView(page);
        handle(getIntent());
    }

    @Override public void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        setIntent(intent);
        handle(intent);
    }

    private void handle(Intent intent) {
        JSONObject report = read(this);
        String token = intent.getStringExtra(TOKEN);
        if (token == null && report.has("token")) {
            put(report, "bodyOpens", report.optInt("bodyOpens") + 1);
            write(this, report, report.optString("status"));
        } else if ("online".equals(intent.getStringExtra("probe-phase"))) {
            if (report.optString("token").equals(token) && "received".equals(report.optString("status"))) {
                post(this, report, AdbShare.Phase.ONLINE);
                write(this, report, "online");
            }
        } else {
            if (token == null) token = UUID.randomUUID().toString().replace("-", "").substring(0, 16);
            if (!token.matches("[0-9a-f]{16}")) return;
            report = new JSONObject();
            put(report, "token", token);
            put(report, "notificationsEnabled", AdbShareService.canNotify(this));
            post(this, report, AdbShare.Phase.UNPAIRED);
            write(this, report, "shown");
        }
        updatePage();
    }

    @Override public void onWindowFocusChanged(boolean hasFocus) {
        super.onWindowFocusChanged(hasFocus);
        if (hasFocus) updatePage();
    }

    private void updatePage() {
        JSONObject report = read(this);
        String text = "临时通知输入测试：下拉通知栏，点击「输入配对码」并输入测试码 012345。\n此测试不启动共享，也不连接 Wi-Fi 或服务器。";
        if (report.has("matches")) text += report.optBoolean("matches")
                ? "\n\n已收到测试码，六位数字全部匹配。" : "\n\n已收到输入，但与预期的测试码不匹配。";
        page.setText(text);
    }

    private static void post(Context context, JSONObject report, AdbShare.Phase phase) {
        AdbShare share = new AdbShare(null, () -> {});
        share.phase = phase;
        share.serial = "probe";
        AdbShareService.createChannel(context, "zh-CN");
        String token = report.optString("token");
        Uri identity = Uri.fromParts("probe", token, null);
        PendingIntent stop = PendingIntent.getBroadcast(context, 0,
                new Intent(context, Reply.class).setAction("stop").setData(identity), PendingIntent.FLAG_IMMUTABLE);
        PendingIntent pair = PendingIntent.getBroadcast(context, 0,
                new Intent(context, Reply.class).setAction("pair").setData(identity), Build.VERSION.SDK_INT >= 31 ? PendingIntent.FLAG_MUTABLE : 0);
        context.getSystemService(NotificationManager.class).notify(ID,
                AdbShareService.notification(context, share, "通知输入测试 " + token, "zh-CN", pair, stop));
    }

    private static JSONObject read(Context context) {
        try { return new JSONObject(new String(Files.readAllBytes(new File(context.getFilesDir(), REPORT).toPath()), StandardCharsets.UTF_8)); }
        catch (Exception error) { return new JSONObject(); }
    }

    private static void put(JSONObject report, String key, Object value) {
        try { report.put(key, value); }
        catch (JSONException error) { throw new IllegalStateException(error); }
    }

    private static void write(Context context, JSONObject report, String status) {
        try {
            put(report, "status", status);
            Files.write(new File(context.getFilesDir(), REPORT).toPath(), report.toString().getBytes(StandardCharsets.UTF_8));
        } catch (Exception error) { throw new IllegalStateException(error); }
    }

    public static final class Reply extends BroadcastReceiver {
        @Override public void onReceive(Context context, Intent intent) {
            JSONObject report = read(context);
            if (intent.getData() == null || !report.optString("token").equals(intent.getData().getSchemeSpecificPart())) return;
            if ("stop".equals(intent.getAction())) {
                context.getSystemService(NotificationManager.class).cancel(ID);
                write(context, report, "stopped");
                return;
            }
            if (!"pair".equals(intent.getAction()) || !"shown".equals(report.optString("status"))) return;
            Bundle values = RemoteInput.getResultsFromIntent(intent);
            CharSequence code = values == null ? null : values.getCharSequence("code");
            if (code == null) return;
            put(report, "received", 1);
            put(report, "length", code.length());
            put(report, "matches", "012345".contentEquals(code));
            // Use the same production UI as a real in-progress pairing; never echo the input.
            post(context, report, AdbShare.Phase.PAIRING);
            write(context, report, "received");
        }
    }
}
