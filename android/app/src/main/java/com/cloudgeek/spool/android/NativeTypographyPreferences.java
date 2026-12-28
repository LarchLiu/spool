package com.cloudgeek.spool.android;

import android.content.Context;
import android.content.SharedPreferences;
import android.os.Handler;
import android.os.Looper;
import java.util.ArrayList;
import java.util.List;
import java.util.function.Consumer;

/** 应用本地、主线程内的排版偏好权威入口，不依赖服务器或账号偏好。 */
final class NativeTypographyPreferences {
    static final String KEY = "text_size";
    // Activity.getPreferences() 使用同一文件；新增字段须独立于主题和语言。
    static final String LOCAL_PREFERENCES = "MainActivity";
    enum Update { SAVED, UNCHANGED, INVALID, SAVE_FAILED }
    static final class Snapshot {
        final String textSize;
        final long sequence;
        Snapshot(String textSize, long sequence) { this.textSize = textSize; this.sequence = sequence; }
    }
    interface Storage {
        String read();
        boolean save(String value);
    }
    interface Subscription extends AutoCloseable { @Override void close(); }

    private static NativeTypographyPreferences shared;
    private final Storage storage;
    private final SharedPreferences preferences;
    private final List<Consumer<Snapshot>> listeners = new ArrayList<>();
    private Snapshot snapshot;
    private boolean writing, readFailed;
    private String failedValue;
    private final Handler main = new Handler(Looper.getMainLooper());
    // SharedPreferences 仅弱引用监听器，权威入口必须持有其强引用。
    private final SharedPreferences.OnSharedPreferenceChangeListener changed = (prefs, key) -> {
        if (key != null && !KEY.equals(key)) return;
        if (Looper.myLooper() == Looper.getMainLooper()) { if (!writing) { failedValue = null; refresh(); } }
        else main.post(() -> { if (!writing) { failedValue = null; refresh(); } });
    };

    static NativeTypographyPreferences get(Context context) {
        requireMain();
        SharedPreferences prefs = context.getApplicationContext().getSharedPreferences(LOCAL_PREFERENCES, Context.MODE_PRIVATE);
        if (shared == null || shared.preferences != prefs) shared = new NativeTypographyPreferences(prefs);
        return shared;
    }

    NativeTypographyPreferences(Storage storage) {
        this(storage, null);
    }

    NativeTypographyPreferences(SharedPreferences prefs) {
        this(new Storage() {
            public String read() {
                try { return prefs.getString(KEY, null); }
                catch (ClassCastException corrupt) { return null; }
            }
            // 字号选择只发布已确认的持久化结果；同步回滚保留最后成功的值。
            @android.annotation.SuppressLint("ApplySharedPref")
            public boolean save(String value) {
                Object old = prefs.getAll().get(KEY);
                try {
                    if (prefs.edit().putString(KEY, value).commit()) return true;
                } catch (RuntimeException failed) {
                    // commit() 可能先修改内存映射，再报告磁盘写入失败。
                }
                // 同时恢复内存中最后可读的值，避免刷新时发布失败的写入。
                try {
                    SharedPreferences.Editor rollback = prefs.edit();
                    if (old instanceof String) rollback.putString(KEY, (String) old); else rollback.remove(KEY);
                    rollback.commit();
                } catch (RuntimeException ignored) { /* 权威入口仍保留最后成功的快照。 */ }
                return false;
            }
        }, prefs);
        prefs.registerOnSharedPreferenceChangeListener(changed);
    }

    private NativeTypographyPreferences(Storage storage, SharedPreferences prefs) {
        requireMain();
        this.storage = storage;
        preferences = prefs;
        snapshot = new Snapshot(readMode(), 0);
    }

    Snapshot snapshot() { requireMain(); return snapshot; }

    Subscription subscribe(Consumer<Snapshot> listener) {
        requireMain();
        listeners.add(listener);
        return () -> { requireMain(); listeners.remove(listener); };
    }

    /** 恢复前台或重新挂载时复读，外部变化绝不再次写回。 */
    Snapshot refresh() {
        requireMain();
        if (!writing) publish(readMode());
        return snapshot;
    }

    Update update(String value) {
        requireMain();
        if (value == null || !value.equals(NativeTypography.parseTextSize(value))) return Update.INVALID;
        refresh();
        // 读取失败时仅保留显示快照，不能据此确认持久化值已是目标值。
        if (!readFailed && snapshot.textSize.equals(value)) return Update.UNCHANGED;
        boolean saved;
        writing = true;
        try { saved = storage.save(value); }
        catch (RuntimeException failed) { saved = false; }
        finally { writing = false; }
        if (!saved) { failedValue = value; return Update.SAVE_FAILED; }
        failedValue = null;
        publish(value);
        return Update.SAVED;
    }

    Update restoreDefault() { return update(NativeTypography.DEFAULT_TEXT_SIZE); }

    private String readMode() {
        try {
            String value = storage.read();
            readFailed = false;
            if (failedValue != null && failedValue.equals(value)) {
                // 失败写入残留不是已确认的权威值；同值恢复仍须真正保存。
                readFailed = true;
                return snapshot.textSize;
            }
            failedValue = null;
            return NativeTypography.parseTextSize(value);
        }
        catch (RuntimeException unavailable) {
            readFailed = true;
            return snapshot == null ? NativeTypography.DEFAULT_TEXT_SIZE : snapshot.textSize;
        }
    }

    private void publish(String value) {
        if (snapshot.textSize.equals(value)) return;
        Snapshot next = new Snapshot(value, snapshot.sequence + 1);
        snapshot = next;
        for (Consumer<Snapshot> listener : new ArrayList<>(listeners)) {
            // 重入的选择可能已经发布了更新的快照。
            if (snapshot != next) break;
            listener.accept(next);
        }
    }

    private static void requireMain() {
        if (Looper.myLooper() != Looper.getMainLooper()) throw new IllegalStateException("Typography preferences require the main thread");
    }
}
