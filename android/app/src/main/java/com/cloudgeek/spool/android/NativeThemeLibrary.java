package com.cloudgeek.spool.android;

import android.content.Context;
import android.content.SharedPreferences;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.UUID;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

/** 主题库独立于外观偏好；只有成功读取才能确认某个稳定 ID 缺失。 */
final class NativeThemeLibrary {
    static final String NAMESPACE = "theme_library_v1";
    static final long MAXIMUM_REVISION = 9_007_199_254_740_991L;
    enum State { SAVED, FAILED, READ_ONLY }
    interface Storage { String read(); boolean save(String value); }
    static final class Record {
        final String id;
        final NativeThemeFile.Theme theme;
        final long revision;
        Record(String id, NativeThemeFile.Theme theme, long revision) { this.id = id; this.theme = theme; this.revision = revision; }
    }
    static final class Snapshot {
        final List<Record> themes;
        final State state;
        final boolean available;
        Snapshot(List<Record> themes, State state, boolean available) {
            this.themes = Collections.unmodifiableList(new ArrayList<>(themes)); this.state = state; this.available = available;
        }
        Record find(String id) { for (Record record : themes) if (record.id.equals(id)) return record; return null; }
        boolean missing(String id) { return available && !id.isEmpty() && find(id) == null; }
    }
    static final class Failure extends IllegalStateException {
        final String key;
        Failure(String key) { super(key); this.key = key; }
    }
    private static NativeThemeLibrary shared;
    private final Storage storage;
    private final List<Consumer<Snapshot>> listeners = new ArrayList<>();
    private Snapshot snapshot = new Snapshot(List.of(), State.FAILED, false);
    private String successfulRaw, failedRaw, failedBaseline;
    private boolean writing;
    static NativeThemeLibrary get(Context context) {
        NativeAppearancePreferences.requireMain();
        if (shared == null) {
            SharedPreferences prefs = context.getApplicationContext().getSharedPreferences(NAMESPACE, Context.MODE_PRIVATE);
            shared = new NativeThemeLibrary(new Storage() {
                public String read() { return prefs.getString("library", null); }
                // 库操作依赖同步落盘结果；失败回滚必须先恢复原文，再保留失败草稿。
                @android.annotation.SuppressLint("ApplySharedPref")
                public boolean save(String value) {
                    String before = prefs.getString("library", null);
                    try { if (prefs.edit().putString("library", value).commit()) return true; }
                    catch (RuntimeException ignored) { /* 提交失败也可能改变内存值，恢复最后的原文。 */ }
                    try { if (before == null) prefs.edit().remove("library").commit(); else prefs.edit().putString("library", before).commit(); }
                    catch (RuntimeException ignored) { /* 入口仍保留最近成功快照。 */ }
                    return false;
                }
            });
            prefs.registerOnSharedPreferenceChangeListener((ignored, key) -> {
                if (!"library".equals(key) || shared.writing) return;
                if (android.os.Looper.myLooper() == android.os.Looper.getMainLooper()) shared.refresh();
                else new android.os.Handler(android.os.Looper.getMainLooper()).post(() -> shared.refresh());
            });
        }
        return shared;
    }
    NativeThemeLibrary(Storage storage) { this.storage = storage; refresh(); }
    Snapshot snapshot() { NativeAppearancePreferences.requireMain(); return snapshot; }
    NativeAppearancePreferences.Subscription subscribe(Consumer<Snapshot> listener) {
        NativeAppearancePreferences.requireMain(); listeners.add(listener); return () -> listeners.remove(listener);
    }
    Snapshot refresh() {
        NativeAppearancePreferences.requireMain();
        if (writing) return snapshot;
        try {
            String raw = storage.read();
            if (failedRaw != null && (java.util.Objects.equals(raw, failedRaw) || java.util.Objects.equals(raw, failedBaseline))) {
                publish(snapshot.themes, State.FAILED); return snapshot;
            }
            List<Record> records = new ArrayList<>();
            if (raw != null) {
                JSONObject root = new JSONObject(raw);
                if (!(root.opt("version") instanceof Number) || root.getDouble("version") != 1) {
                    publish(snapshot.themes, State.READ_ONLY); return snapshot;
                }
                if (root.length() != 2 || !root.has("themes")) throw new JSONException("Invalid library");
                JSONArray themes = root.getJSONArray("themes");
                java.util.Set<String> ids = new java.util.HashSet<>();
                for (int index = 0; index < themes.length(); index++) {
                    JSONObject item = themes.getJSONObject(index);
                    String id = item.getString("id");
                    Object revision = item.get("revision");
                    if (item.length() != 3 || !id.matches("[A-Za-z0-9_-]{1,128}") || !ids.add(id)
                            || !(revision instanceof Number) || item.getDouble("revision") != item.getLong("revision")
                            || item.getLong("revision") < 1 || item.getLong("revision") > MAXIMUM_REVISION)
                        throw new JSONException("Invalid record");
                    JSONObject theme = item.getJSONObject("theme");
                    if (!(theme.opt("version") instanceof Number) || theme.optDouble("version") != 1) {
                        publish(snapshot.themes, State.READ_ONLY); return snapshot;
                    }
                    records.add(new Record(id, NativeThemeFile.parse(theme.toString()), item.getLong("revision")));
                }
            }
            successfulRaw = raw; failedRaw = null; failedBaseline = null; publish(records, State.SAVED);
        } catch (RuntimeException | JSONException failure) { publish(snapshot.themes, State.FAILED); }
        return snapshot;
    }
    Record create(NativeThemeFile.Theme theme) {
        writable();
        Record record = new Record(UUID.randomUUID().toString(), NativeThemeFile.parse(json(theme).toString()), 1);
        List<Record> next = new ArrayList<>(snapshot.themes); next.add(record); save(next); return record;
    }
    Record rename(String id, String name, long expectedRevision) {
        Record old = expected(id, expectedRevision);
        if (old.revision >= MAXIMUM_REVISION) throw new Failure("Theme library is read-only or unavailable.");
        JSONObject file = json(old.theme); put(file, "name", name);
        Record next = new Record(id, NativeThemeFile.parse(file.toString()), old.revision + 1);
        List<Record> records = new ArrayList<>(snapshot.themes); records.set(records.indexOf(old), next); save(records); return next;
    }
    Record duplicate(String id, long expectedRevision) { return create(expected(id, expectedRevision).theme); }
    void remove(String id, long expectedRevision) {
        Record record = expected(id, expectedRevision); List<Record> records = new ArrayList<>(snapshot.themes); records.remove(record); save(records);
    }
    Record expected(String id, long revision) {
        writable(); Record record = snapshot.find(id);
        if (record == null || record.revision != revision) throw new Failure("A theme changed in another window. Reload the library before trying again.");
        return record;
    }
    private void writable() {
        if (snapshot.state == State.FAILED && failedRaw != null) retry();
        refresh();
        if (snapshot.state == State.READ_ONLY) throw new Failure("Theme library is read-only or unavailable.");
        if (snapshot.state != State.SAVED) throw new Failure("Theme library is read-only or unavailable.");
    }
    private void save(List<Record> records) {
        JSONObject root = new JSONObject(); put(root, "version", 1); JSONArray themes = new JSONArray();
        for (Record record : records) {
            JSONObject item = new JSONObject(); put(item, "id", record.id); put(item, "theme", json(record.theme)); put(item, "revision", record.revision); themes.put(item);
        }
        put(root, "themes", themes); String raw = root.toString(); boolean success;
        writing = true;
        try { success = storage.save(raw); } catch (RuntimeException failure) { success = false; } finally { writing = false; }
        if (!success) {
            failedRaw = raw; failedBaseline = successfulRaw; publish(snapshot.themes, State.FAILED);
            throw new Failure("The theme library could not be saved. Your draft is kept. Try again.");
        }
        successfulRaw = raw; failedRaw = null; failedBaseline = null; publish(records, State.SAVED);
    }
    /** 重试必须重新读取权威数据，不把上次失败的写入误判为成功。 */
    Snapshot retry() {
        if (failedRaw != null) {
            try { if (java.util.Objects.equals(storage.read(), failedRaw)) return snapshot; }
            catch (RuntimeException failure) { return snapshot; }
        }
        failedRaw = null; failedBaseline = null; return refresh();
    }
    private void publish(List<Record> themes, State state) {
        String before = signature(snapshot.themes), after = signature(themes);
        if (snapshot.state == state && before.equals(after)) return;
        // 暂时故障沿用最近成功的成员集合；未来版本则撤销可确认性，避免误判删除。
        boolean available = state == State.SAVED || state == State.FAILED && snapshot.available;
        Snapshot next = new Snapshot(themes, state, available); snapshot = next;
        for (Consumer<Snapshot> listener : new ArrayList<>(listeners)) { if (snapshot != next) break; listener.accept(next); }
    }
    private static String signature(List<Record> records) {
        StringBuilder result = new StringBuilder();
        for (Record record : records) result.append(record.id).append(':').append(record.revision).append(':').append(json(record.theme));
        return result.toString();
    }
    static JSONObject colors(NativeThemeFile.Theme theme) {
        JSONObject colors = new JSONObject(); put(colors, "base", theme.base);
        if (theme.light != null) put(colors, "light", new JSONObject(theme.light));
        if (theme.dark != null) put(colors, "dark", new JSONObject(theme.dark));
        return colors;
    }
    static JSONObject json(NativeThemeFile.Theme theme) {
        JSONObject file = colors(theme); put(file, "version", 1); put(file, "name", theme.name); return file;
    }
    static void put(JSONObject object, String key, Object value) {
        try { object.put(key, value); } catch (JSONException invalid) { throw new IllegalArgumentException(invalid); }
    }
}
