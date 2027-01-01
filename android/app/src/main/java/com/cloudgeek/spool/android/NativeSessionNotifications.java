package com.cloudgeek.spool.android;

import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.Map;
import org.json.JSONObject;

/** Unread session events, kept in memory with their server/account workspace. */
final class NativeSessionNotifications {
    private static final java.util.regex.Pattern ID = java.util.regex.Pattern.compile("[a-zA-Z0-9_][a-zA-Z0-9_-]{7,127}");
    private static final class Status {
        final String id, kind;
        final long at;
        Status(String id, String kind, long at) { this.id = id; this.kind = kind; this.at = at; }
    }
    private final Map<String, Status> statuses = new HashMap<>();
    private final Map<String, String> reads = new LinkedHashMap<>(); // event ID → chat ID

    boolean receive(JSONObject value, String user, String viewedChat) {
        if (value == null || user.isEmpty() || !user.equals(value.optString("user"))) return false;
        String chat = value.optString("chat"), kind = value.optString("kind"), id = value.optString("id");
        if (!ID.matcher(chat).matches() || !validKind(kind) || (!id.isEmpty() && !ID.matcher(id).matches())
                || reads.containsKey(id)) return false;
        if (chat.equals(viewedChat)) return dismiss(chat, id);
        long at = value.optLong("sent_at");
        Status current = statuses.get(chat);
        if (at > 0 && current != null && current.at > at) return false;
        Status previous = statuses.put(chat, new Status(id, kind, at));
        return previous == null || !kind.equals(previous.kind);
    }

    static boolean validKind(String kind) { return kind.equals("completed") || kind.equals("failed") || kind.equals("approval") || kind.equals("work_recovery"); }
    String kind(String chat) { Status status = statuses.get(chat); return status == null ? "" : status.kind; }
    String eventID(String chat) { Status status = statuses.get(chat); return status == null ? "" : status.id; }
    boolean dismiss(String chat) { return dismiss(chat, ""); }
    private boolean dismiss(String chat, String id) {
        Status status = statuses.remove(chat);
        if (id.isEmpty() && status != null) id = status.id;
        if (ID.matcher(id).matches()) {
            reads.put(id, chat);
            if (reads.size() > 128) reads.remove(reads.keySet().iterator().next());
        }
        return status != null;
    }
    String lastRead(JSONObject value) {
        String id = value.optString("id");
        return value.optString("chat").equals(reads.get(id)) ? id : "";
    }
    Map<String, String> readSnapshot() { return new LinkedHashMap<>(reads); }
    void clear() { statuses.clear(); reads.clear(); }
    void copyFrom(NativeSessionNotifications source) {
        if (source == this) return;
        clear(); statuses.putAll(source.statuses); reads.putAll(source.reads);
    }
}
