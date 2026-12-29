package com.cloudgeek.spool.android;

import android.content.Context;
import android.content.SharedPreferences;
import android.os.Handler;
import android.os.Looper;
import java.util.ArrayList;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.function.Consumer;
import org.json.JSONException;
import org.json.JSONObject;

/** 应用私有的分组权威入口；只持久化选择与覆盖，不写字号、主题或派生结果。 */
final class NativeAppearancePreferences {
    static final String NAMESPACE = "appearance_v1";
    static final List<String> GROUPS = List.of("palette", "reading", "code", "layout", "accessibility");
    static final List<String> STYLES = List.of("spool", "paper", "mist", "forest", "graphite");
    private static final List<String> COLORS = List.of("accent", "background", "sidebar", "elevated", "input", "text", "muted", "border");
    enum Update { SAVED, UNCHANGED, INVALID, SAVE_FAILED, READ_ONLY, CONFLICT }
    enum State { READY, CORRUPT, UNAVAILABLE, SAVE_FAILED, READ_ONLY }
    interface Storage { String read(String group); boolean save(String group, String value); }
    interface Subscription extends AutoCloseable { @Override void close(); }

    static final class Snapshot {
        private final Map<String, String> groups;
        private final Map<String, State> states;
        private final Map<String, Long> sequences;
        final Set<String> badFields;
        final long sequence;
        Snapshot(Map<String, String> groups, Map<String, State> states, Map<String, Long> sequences,
                 Set<String> badFields, long sequence) {
            this.groups = Collections.unmodifiableMap(new LinkedHashMap<>(groups));
            this.states = Collections.unmodifiableMap(new LinkedHashMap<>(states));
            this.sequences = Collections.unmodifiableMap(new LinkedHashMap<>(sequences));
            this.badFields = Collections.unmodifiableSet(new LinkedHashSet<>(badFields)); this.sequence = sequence;
        }
        JSONObject group(String group) { requireGroup(group); return object(groups.get(group)); }
        String value(String group, String field) { return group(group).optString(field); }
        State state(String group) { requireGroup(group); return states.get(group); }
        long groupSequence(String group) { requireGroup(group); return sequences.get(group); }
        JSONObject json() {
            JSONObject result = new JSONObject(); put(result, "version", 1);
            for (String group : GROUPS) put(result, group, group(group));
            return result;
        }
    }

    private static NativeAppearancePreferences shared;
    private final Storage storage;
    private final SharedPreferences preferences;
    private final List<Consumer<Snapshot>> listeners = new ArrayList<>();
    private final Map<String, String> failedValues = new LinkedHashMap<>();
    private final Map<String, String> failedBaselines = new LinkedHashMap<>();
    private final Handler main = new Handler(Looper.getMainLooper());
    private Snapshot snapshot;
    private boolean writing;
    private boolean systemMoreContrast;
    void systemMoreContrast(boolean more) { requireMain(); systemMoreContrast = more; }

    /** 库选择只经权威记录验证后一次提交；普通 patch 仍禁止同时注入颜色与 ID。 */
    Update applySavedTheme(NativeThemeLibrary library, String id, long expectedRevision) {
        requireMain(); refresh();
        if (snapshot.state("palette") == State.READ_ONLY) return Update.READ_ONLY;
        if (snapshot.state("palette") == State.UNAVAILABLE) return Update.SAVE_FAILED;
        NativeThemeLibrary.Record record;
        try { record = library.expected(id, expectedRevision); }
        catch (NativeThemeLibrary.Failure failure) { return Update.CONFLICT; }
        JSONObject value = snapshot.group("palette");
        put(value, "theme_style", "custom"); put(value, "custom_colors", NativeThemeLibrary.colors(record.theme)); put(value, "active_theme_id", record.id);
        return save("palette", value, true);
    }
    private final SharedPreferences.OnSharedPreferenceChangeListener changed = (prefs, key) -> {
        if (key != null && !GROUPS.contains(key)) return;
        Runnable refresh = () -> { if (!writing) refresh(); };
        if (Looper.myLooper() == Looper.getMainLooper()) refresh.run(); else main.post(refresh);
    };

    static NativeAppearancePreferences get(Context context) {
        requireMain();
        SharedPreferences prefs = context.getApplicationContext().getSharedPreferences(NAMESPACE, Context.MODE_PRIVATE);
        if (shared == null || shared.preferences != prefs) shared = new NativeAppearancePreferences(prefs);
        return shared;
    }
    NativeAppearancePreferences(Storage storage) { this(storage, null); }
    NativeAppearancePreferences(SharedPreferences prefs) {
        this(new Storage() {
            public String read(String group) {
                try { return prefs.getString(group, null); }
                catch (ClassCastException corrupt) { return "invalid preference type"; }
            }
            @SuppressWarnings("unchecked")
            // 成功必须确认落盘；失败后的回滚也须同步完成，不能异步发布失败值。
            @android.annotation.SuppressLint("ApplySharedPref")
            public boolean save(String group, String value) {
                Map<String, ?> before = prefs.getAll();
                Object old = before.get(group);
                try { if (prefs.edit().putString(group, value).commit()) return true; }
                catch (RuntimeException failed) { /* 失败可能已修改内存映射，需回滚。 */ }
                try {
                    SharedPreferences.Editor rollback = prefs.edit();
                    if (!before.containsKey(group)) rollback.remove(group);
                    else if (old instanceof String) rollback.putString(group, (String) old);
                    else if (old instanceof Integer) rollback.putInt(group, (Integer) old);
                    else if (old instanceof Long) rollback.putLong(group, (Long) old);
                    else if (old instanceof Float) rollback.putFloat(group, (Float) old);
                    else if (old instanceof Boolean) rollback.putBoolean(group, (Boolean) old);
                    else if (old instanceof Set) rollback.putStringSet(group, new LinkedHashSet<>((Set<String>) old));
                    rollback.commit();
                } catch (RuntimeException ignored) { /* 最近成功快照仍由入口保护。 */ }
                return false;
            }
        }, prefs);
        prefs.registerOnSharedPreferenceChangeListener(changed);
    }
    private NativeAppearancePreferences(Storage storage, SharedPreferences prefs) {
        requireMain(); this.storage = storage; preferences = prefs;
        Map<String, String> values = new LinkedHashMap<>(); Map<String, State> states = new LinkedHashMap<>();
        Map<String, Long> sequences = new LinkedHashMap<>();
        for (String group : GROUPS) { values.put(group, defaults(group).toString()); states.put(group, State.READY); sequences.put(group, 0L); }
        snapshot = new Snapshot(values, states, sequences, Set.of(), 0); refresh();
    }
    Snapshot snapshot() { requireMain(); return snapshot; }
    Subscription subscribe(Consumer<Snapshot> listener) {
        requireMain(); listeners.add(listener); return () -> { requireMain(); listeners.remove(listener); };
    }
    Snapshot refresh() {
        requireMain(); if (writing) return snapshot;
        Map<String, String> values = new LinkedHashMap<>(snapshot.groups);
        Map<String, State> states = new LinkedHashMap<>(snapshot.states);
        Set<String> bad = new LinkedHashSet<>();
        for (String group : GROUPS) {
            try {
                String raw = storage.read(group);
                if (failedValues.containsKey(group) && (failedValues.get(group).equals(raw)
                        || java.util.Objects.equals(failedBaselines.get(group), raw))) {
                    states.put(group, State.SAVE_FAILED);
                    for (String path : snapshot.badFields) if (path.equals(group) || path.startsWith(group + ".")) bad.add(path);
                    continue;
                }
                failedValues.remove(group); failedBaselines.remove(group);
                if (raw == null) { values.put(group, defaults(group).toString()); states.put(group, State.READY); continue; }
                JSONObject envelope;
                try { envelope = new JSONObject(raw); }
                catch (JSONException invalid) { values.put(group, defaults(group).toString()); states.put(group, State.CORRUPT); bad.add(group); continue; }
                Object version = envelope.opt("version");
                if (envelope.has("version") && (!(version instanceof Number) || ((Number) version).doubleValue() != 1)) {
                    states.put(group, State.READ_ONLY); continue;
                }
                if (!(envelope.opt(group) instanceof JSONObject)) {
                    values.put(group, defaults(group).toString()); states.put(group, State.CORRUPT); bad.add(group); continue;
                }
                Set<String> invalid = new LinkedHashSet<>();
                for (String key : keys(envelope)) if (!key.equals("version") && !key.equals(group)) invalid.add(group + "." + key);
                JSONObject parsed = validate(group, envelope.getJSONObject(group), invalid);
                values.put(group, parsed.toString()); states.put(group, invalid.isEmpty() ? State.READY : State.CORRUPT); bad.addAll(invalid);
            } catch (RuntimeException | JSONException unavailable) { states.put(group, State.UNAVAILABLE); }
        }
        publish(values, states, bad); return snapshot;
    }
    Update update(String group, JSONObject patch) {
        requireMain(); if (!GROUPS.contains(group) || patch == null) return Update.INVALID;
        refresh();
        if (snapshot.state(group) == State.READ_ONLY) return Update.READ_ONLY;
        if (snapshot.state(group) == State.UNAVAILABLE) return Update.SAVE_FAILED;
        JSONObject merged;
        try { merged = merge(group, snapshot.group(group), patch); }
        catch (IllegalArgumentException invalid) { return Update.INVALID; }
        return save(group, merged, group.equals("palette") && patch.has("custom_colors") && !patch.isNull("custom_colors"));
    }
    Update restoreGroup(String group) {
        requireMain(); if (!GROUPS.contains(group)) return Update.INVALID;
        refresh();
        if (snapshot.state(group) == State.READ_ONLY) return Update.READ_ONLY;
        if (snapshot.state(group) == State.UNAVAILABLE) return Update.SAVE_FAILED;
        return save(group, defaults(group));
    }
    private Update save(String group, JSONObject value) { return save(group, value, false); }
    private Update save(String group, JSONObject value, boolean validateNewCustom) {
        if (group.equals("palette") && (value.optString("theme_style").equals("custom") || validateNewCustom)) {
            JSONObject custom = value.optJSONObject("custom_colors");
            if (custom != null) {
                boolean more = systemMoreContrast || snapshot.value("accessibility", "contrast").equals("more");
                if (!NativeThemePalette.validate(custom, more)) return Update.INVALID;
            }
        }
        if (snapshot.groups.get(group).equals(value.toString()) && snapshot.state(group) == State.READY) return Update.UNCHANGED;
        JSONObject selections = new JSONObject(), defaults = defaults(group);
        for (String key : keys(value)) if (!value.opt(key).toString().equals(String.valueOf(defaults.opt(key)))) put(selections, key, value.opt(key));
        JSONObject envelope = new JSONObject(); put(envelope, "version", 1); put(envelope, group, selections);
        String raw = envelope.toString(); boolean saved; String before;
        try { before = storage.read(group); }
        catch (RuntimeException unavailable) { return Update.SAVE_FAILED; }
        writing = true;
        try { saved = storage.save(group, raw); } catch (RuntimeException failed) { saved = false; }
        finally { writing = false; }
        Map<String, State> states = new LinkedHashMap<>(snapshot.states);
        if (!saved) {
            failedValues.put(group, raw); failedBaselines.put(group, before); states.put(group, State.SAVE_FAILED);
            publish(snapshot.groups, states, snapshot.badFields); return Update.SAVE_FAILED;
        }
        failedValues.remove(group); failedBaselines.remove(group); states.put(group, State.READY);
        Map<String, String> values = new LinkedHashMap<>(snapshot.groups); values.put(group, value.toString());
        Set<String> bad = new LinkedHashSet<>(snapshot.badFields); bad.removeIf(path -> path.equals(group) || path.startsWith(group + "."));
        publish(values, states, bad); return Update.SAVED;
    }
    private void publish(Map<String, String> groups, Map<String, State> states, Set<String> bad) {
        if (snapshot.groups.equals(groups) && snapshot.states.equals(states) && snapshot.badFields.equals(bad)) return;
        Map<String, Long> sequences = new LinkedHashMap<>(snapshot.sequences);
        for (String group : GROUPS) if (!snapshot.groups.get(group).equals(groups.get(group))) sequences.put(group, sequences.get(group) + 1);
        Snapshot next = new Snapshot(groups, states, sequences, bad, snapshot.sequence + 1); snapshot = next;
        for (Consumer<Snapshot> listener : new ArrayList<>(listeners)) { if (snapshot != next) break; listener.accept(next); }
    }

    /** 草稿只替换预览中的一组；取消、失败与冲突都不丢失未提交内容。 */
    final class Draft implements AutoCloseable {
        final String group;
        private long baseline;
        private JSONObject baselineValue, value;
        private boolean closed;
        Draft(String group) { requireMain(); requireGroup(group); refresh(); this.group = group; reload(); }
        void reload() {
            requireMain(); checkOpen(); refresh(); baseline = snapshot.groupSequence(group);
            baselineValue = snapshot.group(group); value = object(baselineValue.toString());
        }
        Update update(JSONObject patch) {
            requireMain(); checkOpen(); if (patch == null) return Update.INVALID;
            try { value = merge(group, value, patch); return Update.SAVED; }
            catch (IllegalArgumentException invalid) { return Update.INVALID; }
        }
        boolean conflicted() { requireMain(); checkOpen(); refresh(); return baseline != snapshot.groupSequence(group); }
        Snapshot preview() {
            requireMain(); checkOpen(); Map<String, String> groups = new LinkedHashMap<>(snapshot.groups); groups.put(group, value.toString());
            return new Snapshot(groups, snapshot.states, snapshot.sequences, snapshot.badFields, snapshot.sequence);
        }
        Update commit(boolean confirmOverwrite) { return commit(confirmOverwrite, Set.of()); }
        /** 编辑器明确应用自定义配色，确认覆盖时也不能被外部内置风格选择吞掉。 */
        Update commitPalette(boolean confirmOverwrite) {
            if (!group.equals("palette")) return Update.INVALID;
            return commit(confirmOverwrite, Set.of("theme_style", "custom_colors", "active_theme_id"));
        }
        private Update commit(boolean confirmOverwrite, Set<String> forced) {
            requireMain(); checkOpen(); refresh();
            if (baseline != snapshot.groupSequence(group) && !confirmOverwrite) return Update.CONFLICT;
            if (snapshot.state(group) == State.READ_ONLY) return Update.READ_ONLY;
            if (snapshot.state(group) == State.UNAVAILABLE) return Update.SAVE_FAILED;
            // 只提交相对打开时基线的编辑，确认冲突也不覆盖同组未编辑的外部字段。
            JSONObject patch = new JSONObject(); Set<String> fields = new LinkedHashSet<>(keys(baselineValue)); fields.addAll(keys(value)); fields.addAll(forced);
            for (String field : fields) {
                if (!forced.contains(field) && baselineValue.has(field) == value.has(field)
                        && java.util.Objects.equals(String.valueOf(baselineValue.opt(field)), String.valueOf(value.opt(field)))) continue;
                put(patch, field, value.has(field) ? value.opt(field) : JSONObject.NULL);
            }
            Update result;
            try { result = save(group, merge(group, snapshot.group(group), patch),
                    group.equals("palette") && patch.has("custom_colors") && !patch.isNull("custom_colors")); }
            catch (IllegalArgumentException invalid) { return Update.INVALID; }
            if (result == Update.SAVED || result == Update.UNCHANGED) { baseline = snapshot.groupSequence(group); closed = true; }
            return result;
        }
        private void checkOpen() { if (closed) throw new IllegalStateException("Appearance draft is closed"); }
        @Override public void close() { requireMain(); closed = true; }
    }
    Draft draft(String group) { return new Draft(group); }

    private static JSONObject merge(String group, JSONObject current, JSONObject patch) {
        if (group.equals("palette") && patch.has("custom_colors") && patch.has("active_theme_id") && !patch.isNull("active_theme_id"))
            throw new IllegalArgumentException("Direct colors cannot also select a theme ID");
        JSONObject merged = object(current.toString());
        for (String key : keys(patch)) {
            Object value = patch.opt(key);
            if (value == JSONObject.NULL && group.equals("palette") && (key.equals("custom_colors") || key.equals("active_theme_id"))) merged.remove(key);
            else put(merged, key, value);
        }
        if (group.equals("palette") && patch.has("custom_colors")) merged.remove("active_theme_id");
        Set<String> bad = new LinkedHashSet<>(); JSONObject parsed = validate(group, merged, bad);
        if (!bad.isEmpty()) throw new IllegalArgumentException("Invalid appearance fields " + bad);
        return parsed;
    }
    private static JSONObject validate(String group, JSONObject input, Set<String> bad) {
        JSONObject result = defaults(group); Map<String, List<String>> enums = enums(group);
        for (String key : keys(input)) {
            Object value = input.opt(key); String path = group + "." + key;
            if (enums.containsKey(key)) {
                if (value instanceof String && enums.get(key).contains(value)) put(result, key, value); else bad.add(path);
            } else if (group.equals("palette") && key.equals("active_theme_id")) {
                if (value instanceof String && ((String) value).codePoints().anyMatch(code -> !Character.isWhitespace(code)
                        && !Character.isSpaceChar(code) && code != 0xFEFF) && ((String) value).codePointCount(0, ((String) value).length()) <= 128
                        && ((String) value).codePoints().noneMatch(Character::isISOControl)) put(result, key, value);
                else bad.add(path);
            } else if (group.equals("palette") && key.equals("custom_colors")) {
                if (!(value instanceof JSONObject)) { bad.add(path); continue; }
                JSONObject colors = (JSONObject) value, parsed = new JSONObject();
                Object base = colors.opt("base");
                if (base instanceof String && STYLES.contains(base)) put(parsed, "base", base);
                else { put(parsed, "base", "spool"); bad.add(path + ".base"); }
                for (String variant : keys(colors)) {
                    if (variant.equals("base")) continue;
                    if (!List.of("light", "dark").contains(variant) || !(colors.opt(variant) instanceof JSONObject)) { bad.add(path + "." + variant); continue; }
                    JSONObject overrides = colors.optJSONObject(variant), valid = new JSONObject();
                    for (String role : keys(overrides)) {
                        Object color = overrides.opt(role);
                        if (COLORS.contains(role) && color instanceof String && ((String) color).matches("#[0-9a-fA-F]{6}"))
                            put(valid, role, ((String) color).toUpperCase(java.util.Locale.ROOT));
                        else bad.add(path + "." + variant + "." + role);
                    }
                    put(parsed, variant, valid);
                }
                put(result, key, parsed);
            } else bad.add(path);
        }
        return result;
    }
    static JSONObject defaults(String group) {
        requireGroup(group); JSONObject value = new JSONObject();
        Map<String, List<String>> enums = enums(group);
        for (Map.Entry<String, List<String>> entry : enums.entrySet()) put(value, entry.getKey(), entry.getValue().get(0));
        return value;
    }
    private static Map<String, List<String>> enums(String group) {
        Map<String, List<String>> values = new LinkedHashMap<>();
        switch (group) {
            case "palette": values.put("theme_style", List.of("spool", "paper", "mist", "forest", "graphite", "custom")); break;
            case "reading": values.put("reading_font", List.of("system", "serif")); values.put("reading_spacing", List.of("normal", "compact", "relaxed")); values.put("reading_width", List.of("normal", "narrow", "wide")); break;
            case "code": values.put("code_size", List.of("inherit", "smaller", "larger")); values.put("code_theme", List.of("auto", "theme", "light", "dark")); break;
            case "layout": values.put("density", List.of("normal", "compact", "comfortable")); values.put("bubble_style", List.of("auto", "neutral", "tinted")); values.put("corner_style", List.of("normal", "subtle", "rounded")); break;
            case "accessibility": values.put("contrast", List.of("system", "more")); values.put("motion", List.of("system", "reduce")); values.put("transparency", List.of("system", "reduce")); break;
            default: throw new IllegalArgumentException("Unknown appearance group " + group);
        }
        return values;
    }
    private static List<String> keys(JSONObject value) {
        List<String> keys = new ArrayList<>(); value.keys().forEachRemaining(keys::add); Collections.sort(keys); return keys;
    }
    private static JSONObject object(String value) { try { return new JSONObject(value); } catch (JSONException impossible) { throw new IllegalArgumentException(impossible); } }
    private static void put(JSONObject object, String key, Object value) { try { object.put(key, value); } catch (JSONException invalid) { throw new IllegalArgumentException(invalid); } }
    private static void requireGroup(String group) { if (!GROUPS.contains(group)) throw new IllegalArgumentException("Unknown appearance group " + group); }
    static void requireMain() { if (Looper.myLooper() != Looper.getMainLooper()) throw new IllegalStateException("Appearance requires the main thread"); }
}
