package com.cloudgeek.spool.android;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.os.Build;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.Set;
import java.util.TimeZone;

/** 可见的时间戳视图共用一个主线程广播接收器，无需轮询日历变化。 */
final class NativeCalendarClock {
    interface Label { void refresh(long now, TimeZone zone); }

    private static final Set<Label> labels = new LinkedHashSet<>();
    private static Context application;
    private static final BroadcastReceiver changes = new BroadcastReceiver() {
        @Override public void onReceive(Context context, Intent intent) {
            long now = System.currentTimeMillis();
            TimeZone zone = TimeZone.getDefault();
            for (Label label : new ArrayList<>(labels)) if (labels.contains(label)) label.refresh(now, zone);
        }
    };

    private NativeCalendarClock() {}

    static void watch(Context context, Label label, boolean visible) {
        if (visible) {
            if (labels.contains(label)) return;
            if (labels.isEmpty()) {
                IntentFilter filter = new IntentFilter(Intent.ACTION_DATE_CHANGED);
                filter.addAction(Intent.ACTION_TIME_CHANGED);
                filter.addAction(Intent.ACTION_TIMEZONE_CHANGED);
                application = context.getApplicationContext();
                // 这些受保护的广播由系统进程发送。旧版 API 不支持导出标志，
                // 也无需应用自定义接收权限。
                if (Build.VERSION.SDK_INT >= 33) application.registerReceiver(changes, filter, Context.RECEIVER_NOT_EXPORTED);
                else application.registerReceiver(changes, filter);
            }
            labels.add(label);
            label.refresh(System.currentTimeMillis(), TimeZone.getDefault());
        } else if (labels.remove(label) && labels.isEmpty()) {
            application.unregisterReceiver(changes);
            application = null;
        }
    }
}
