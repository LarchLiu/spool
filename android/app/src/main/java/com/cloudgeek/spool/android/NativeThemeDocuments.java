package com.cloudgeek.spool.android;

import android.app.Activity;
import android.content.Intent;
import android.database.Cursor;
import android.net.Uri;
import android.os.Handler;
import android.os.Looper;
import android.provider.OpenableColumns;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.nio.ByteBuffer;
import java.nio.charset.CodingErrorAction;
import java.nio.charset.StandardCharsets;
import java.util.Map;
import java.util.WeakHashMap;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.function.Consumer;

/** 系统文档提供器是唯一导入导出入口；不请求存储路径或持久 URI 授权。 */
final class NativeThemeDocuments implements AutoCloseable {
    static final int OPEN = 49381, CREATE = 49382, MAXIMUM_BYTES = 65_536;
    private static final Map<Activity, NativeThemeDocuments> owners = new WeakHashMap<>();
    // 不复用进程内已发出的选择器请求码，旧 Activity 的迟到结果也不能匹配新请求。
    private static int nextRequest = OPEN;
    private static synchronized int requestCode() {
        if (nextRequest > 0xFFFF) throw new IllegalStateException("Theme document request codes exhausted");
        return nextRequest++;
    }
    private final java.lang.ref.WeakReference<Activity> activityOwner;
    private final Handler main = new Handler(Looper.getMainLooper());
    private final ExecutorService io = Executors.newSingleThreadExecutor();
    private Consumer<NativeThemeFile.Theme> imported;
    private Consumer<String> notice;
    private byte[] export;
    private int generation, pendingRequest, pendingKind;
    private Object client;
    private java.io.Closeable stream;
    private NativeThemeDocuments(Activity activity) { activityOwner = new java.lang.ref.WeakReference<>(activity); }
    static NativeThemeDocuments get(Activity activity) { return owners.computeIfAbsent(activity, NativeThemeDocuments::new); }
    static boolean result(Activity activity, int request, int result, Intent data) {
        if (request < OPEN || request > 0xFFFF) return false;
        NativeThemeDocuments owner = owners.get(activity); if (owner != null) owner.result(request, result, data); return true;
    }
    static void close(Activity activity) { NativeThemeDocuments owner = owners.remove(activity); if (owner != null) owner.close(); }
    void open(Object client, Consumer<NativeThemeFile.Theme> imported, Consumer<String> notice) {
        Activity activity = activityOwner.get(); if (activity == null) return;
        cancel(this.client); this.client = client; this.imported = imported; this.notice = notice; pendingKind = OPEN;
        try {
            pendingRequest = requestCode();
            activity.startActivityForResult(new Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE)
                    .setType("application/json").putExtra(Intent.EXTRA_MIME_TYPES, new String[] {"application/json", "text/json", "text/plain"}), pendingRequest);
        } catch (RuntimeException failure) { emit("The theme file is invalid or larger than 64 KiB."); }
    }
    void export(Object client, NativeThemeFile.Theme theme, Consumer<String> notice) {
        Activity activity = activityOwner.get(); if (activity == null) return;
        cancel(this.client); this.client = client; this.notice = notice; pendingKind = CREATE;
        export = NativeThemeLibrary.json(theme).toString().getBytes(StandardCharsets.UTF_8);
        String filename = theme.name.replaceAll("[^\\p{L}\\p{N} _-]", "_") + ".json";
        try {
            pendingRequest = requestCode();
            activity.startActivityForResult(new Intent(Intent.ACTION_CREATE_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE)
                    .setType("application/json").putExtra(Intent.EXTRA_TITLE, filename), pendingRequest);
        } catch (RuntimeException failure) { emit("The theme file could not be exported. Try again."); }
    }
    private void result(int request, int result, Intent data) {
        Activity activity = activityOwner.get(); if (activity == null) return;
        if (client == null || request != pendingRequest) return;
        int kind = pendingKind; pendingRequest = 0;
        if (result != Activity.RESULT_OK) { cancel(client); return; }
        if (data == null || data.getData() == null || !"content".equals(data.getData().getScheme())) {
            emit(kind == OPEN ? "The theme file is invalid or larger than 64 KiB." : "The theme file could not be exported. Try again."); return;
        }
        int token = generation; Uri uri = data.getData(); byte[] bytes = export;
        io.execute(() -> {
            if (!current(token)) return;
            try {
                if (kind == OPEN) {
                    try (Cursor cursor = activity.getContentResolver().query(uri, new String[] {OpenableColumns.SIZE}, null, null, null)) {
                        if (cursor != null && cursor.moveToFirst() && !cursor.isNull(0) && cursor.getLong(0) > MAXIMUM_BYTES) throw new IOException("Oversize");
                    }
                    if (!current(token)) return;
                    NativeThemeFile.Theme theme;
                    try (InputStream input = activity.getContentResolver().openInputStream(uri)) {
                        if (input == null) throw new IOException("No input");
                        if (!own(token, input)) return;
                        theme = read(input);
                    } finally { release(); }
                    main.post(() -> { if (token == generation && imported != null) imported.accept(theme); });
                } else {
                    if (bytes == null || bytes.length > MAXIMUM_BYTES) throw new IOException("No export");
                    if (!current(token)) return;
                    try (OutputStream output = activity.getContentResolver().openOutputStream(uri, "wt")) {
                        if (output == null) throw new IOException("No output");
                        if (!own(token, output)) return;
                        output.write(bytes); output.flush();
                    } finally { release(); }
                    main.post(() -> { if (token == generation) emit("Theme exported."); });
                }
            } catch (Exception failure) {
                main.post(() -> { if (token == generation) emit(kind == OPEN ? "The theme file is invalid or larger than 64 KiB." : "The theme file could not be exported. Try again."); });
            }
        });
    }
    /** 每次读取最多探测余量加一字节；提供器未报长度或谎报长度仍受同一边界限制。 */
    static NativeThemeFile.Theme read(InputStream input) throws IOException {
        ByteArrayOutputStream bytes = new ByteArrayOutputStream(); byte[] buffer = new byte[4096];
        while (true) {
            int count = input.read(buffer, 0, Math.min(buffer.length, MAXIMUM_BYTES + 1 - bytes.size()));
            if (count < 0) break;
            if (count == 0) { int value = input.read(); if (value < 0) break; bytes.write(value); }
            else bytes.write(buffer, 0, count);
            if (bytes.size() > MAXIMUM_BYTES) throw new IOException("Oversize");
        }
        try {
            String text = StandardCharsets.UTF_8.newDecoder().onMalformedInput(CodingErrorAction.REPORT)
                    .onUnmappableCharacter(CodingErrorAction.REPORT).decode(ByteBuffer.wrap(bytes.toByteArray())).toString();
            // 与 Web TextDecoder 默认行为一致，只移除 UTF-8 开头的编码标记。
            return NativeThemeFile.parse(text.startsWith("\uFEFF") ? text.substring(1) : text);
        } catch (IllegalArgumentException invalid) { throw new IOException("Invalid theme", invalid); }
    }
    private synchronized boolean current(int token) { return token == generation; }
    private synchronized boolean own(int token, java.io.Closeable value) throws IOException {
        if (token != generation) { value.close(); return false; } stream = value; return true;
    }
    private synchronized void release() { stream = null; }
    private void emit(String key) { if (notice != null) notice.accept(key); }
    synchronized void cancel(Object client) {
        if (client != this.client) return;
        generation++; pendingRequest = 0; pendingKind = 0; imported = null; notice = null; export = null; this.client = null;
        if (stream != null) { try { stream.close(); } catch (IOException ignored) { /* 自有流取消不影响其他文档请求。 */ } stream = null; }
    }
    @Override public void close() { cancel(client); io.shutdownNow(); }
}
