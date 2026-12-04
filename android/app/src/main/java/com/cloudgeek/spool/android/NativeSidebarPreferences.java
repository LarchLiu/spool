package com.cloudgeek.spool.android;

import java.util.ArrayDeque;
import java.util.LinkedHashSet;
import java.util.Set;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONObject;

/** Account-scoped sync model, shared with the cached workspace while switching servers. */
final class NativeSidebarPreferences {
    interface Writer { void send(JSONObject change, Consumer<JSONObject> done, Consumer<Exception> failed); }
    private JSONObject base, value;
    private JSONArray legacyPins;
    private final ArrayDeque<JSONObject> pending = new ArrayDeque<>();
    private final Set<String> collapsed = new LinkedHashSet<>();
    private boolean ready, busy;
    private Writer writer;
    private Consumer<Exception> failed = error -> {};
    private Runnable changed = () -> {};
    private final Consumer<JSONObject> cache;

    NativeSidebarPreferences(JSONObject stored, Consumer<JSONObject> cache) {
        base = normalize(stored, -1); this.cache = cache;
        legacyPins = new JSONArray(pinIds(stored, "legacy_pinned"));
        if (stored.optJSONArray("legacy_pinned") == null && stored.optLong("revision", 0) <= 0)
            legacyPins = base.optJSONArray("pinned");
        legacyPins = withoutInactivePins(legacyPins, base);
        JSONObject groups = stored.optJSONObject("collapsed");
        for (String section : new String[] {"pinned", "projects", "recents"})
            if (groups != null && Boolean.TRUE.equals(groups.opt(section))) collapsed.add(section);
        emit();
    }
    static JSONObject object(Object... pairs) {
        JSONObject result = new JSONObject();
        try { for (int i = 0; i < pairs.length; i += 2) result.put((String) pairs[i], pairs[i + 1]); }
        catch (org.json.JSONException error) { throw new IllegalStateException(error); }
        return result;
    }
    static final String INACTIVE_PINS = "inactive_native_pins";

    private static Set<String> pinIds(JSONObject value, String field) {
        Set<String> ids = new LinkedHashSet<>();
        JSONArray pins = value.optJSONArray(field);
        if (pins != null) for (int i = 0; i < pins.length(); i++) {
            Object id = pins.opt(i); if (id instanceof String && !((String) id).isEmpty()) ids.add((String) id);
        }
        return ids;
    }
    private static JSONArray withoutInactivePins(JSONArray pins, JSONObject snapshot) {
        Set<String> inactive = pinIds(snapshot, INACTIVE_PINS);
        JSONArray result = new JSONArray();
        for (int i = 0; i < pins.length(); i++) if (!inactive.contains(pins.optString(i))) result.put(pins.opt(i));
        return result;
    }
    private static JSONObject normalize(JSONObject value, long revision) {
        JSONObject result = object("pinned", new JSONArray(pinIds(value, "pinned")), "revision", revision,
                INACTIVE_PINS, new JSONArray(pinIds(value, INACTIVE_PINS)));
        if (value.has("legacy_import_pending")) {
            try { result.put("legacy_import_pending", value.optBoolean("legacy_import_pending")); }
            catch (org.json.JSONException error) { throw new IllegalStateException(error); }
        }
        return result;
    }
    private static boolean canImport(JSONObject value) {
        return value.optBoolean("legacy_import_pending", value.optLong("revision") == 0);
    }
    JSONObject snapshot() { return value; }
    void configure(Writer writer, Runnable changed, Consumer<Exception> failed) {
        this.writer = writer; this.changed = changed; this.failed = failed; pump();
    }
    void accept(JSONObject snapshot) {
        if (snapshot == null || snapshot.optLong("revision", -1) < 0) return;
        if (!ready) {
            ready = true;
            if (canImport(snapshot) && legacyPins.length() > 0) {
                legacyPins = withoutInactivePins(legacyPins, snapshot);
                if (legacyPins.length() > 0) {
                    JSONArray limited = new JSONArray();
                    for (int i = 0; i < Math.min(legacyPins.length(), 1000); i++) limited.put(legacyPins.opt(i));
                    pending.addFirst(object("initial", object("pinned", limited)));
                }
            }
        }
        if (snapshot.optLong("revision") >= base.optLong("revision")) base = normalize(snapshot, snapshot.optLong("revision"));
        emit(); pump();
    }
    void togglePin(String chat) {
        boolean pinned = contains(value.optJSONArray("pinned"), chat) || contains(value.optJSONArray(INACTIVE_PINS), chat);
        if (!pinned) collapsed.remove("pinned");
        change(object("chat_id", chat, "pinned", !pinned));
    }
    void toggleSection(String section) { if (!collapsed.add(section)) collapsed.remove(section); emit(); }
    private void change(JSONObject operation) { pending.add(operation); emit(); pump(); }
    private void emit() {
        value = normalize(base, base.optLong("revision"));
        for (JSONObject operation : pending) value = apply(value, operation);
        JSONObject groups = new JSONObject();
        try {
            for (String section : new String[] {"pinned", "projects", "recents"}) groups.put(section, collapsed.contains(section));
            if (ready && !canImport(base)) legacyPins = new JSONArray();
            value.put("collapsed", groups);
            value.put("legacy_pinned", legacyPins);
        } catch (org.json.JSONException error) { throw new IllegalStateException(error); }
        cache.accept(value); changed.run();
    }
    private static boolean contains(JSONArray ids, String chat) {
        for (int i = 0; i < ids.length(); i++) if (chat.equals(ids.optString(i))) return true;
        return false;
    }
    private static JSONArray withoutPin(JSONArray ids, String chat, boolean prepend) {
        JSONArray result = new JSONArray();
        if (prepend) result.put(chat);
        for (int i = 0; i < ids.length(); i++) if (!chat.equals(ids.optString(i))) result.put(ids.opt(i));
        return result;
    }
    private static JSONObject apply(JSONObject old, JSONObject operation) {
        if (operation.has("initial") && !canImport(old)) return old;
        JSONObject next = normalize(old, old.optLong("revision"));
        try {
            if (operation.has("initial")) {
                Set<String> ids = pinIds(old, "pinned");
                Set<String> initial = pinIds(operation.optJSONObject("initial"), "pinned");
                initial.removeAll(pinIds(old, INACTIVE_PINS));
                ids.addAll(initial);
                next.put("pinned", new JSONArray(ids));
            } else {
                String chat = operation.optString("chat_id"); boolean pin = operation.optBoolean("pinned");
                JSONArray active = old.optJSONArray("pinned");
                if (!pin || !contains(active, chat)) next.put("pinned", withoutPin(active, chat, pin));
                next.put(INACTIVE_PINS, withoutPin(old.optJSONArray(INACTIVE_PINS), chat, false));
            }
        } catch (org.json.JSONException error) { throw new IllegalStateException(error); }
        return next;
    }
    private void pump() {
        if (!ready || busy || writer == null || pending.isEmpty()) return;
        busy = true;
        Consumer<Exception> onFailure = failed;
        writer.send(pending.getFirst(), snapshot -> {
            pending.removeFirst();
            if (snapshot.optLong("revision", -1) >= base.optLong("revision")) base = normalize(snapshot, snapshot.optLong("revision"));
            busy = false; emit(); pump();
        }, error -> {
            pending.removeFirst(); busy = false; onFailure.accept(error); emit(); pump();
        });
    }
}
