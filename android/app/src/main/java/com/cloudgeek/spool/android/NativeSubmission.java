package com.cloudgeek.spool.android;

import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.UUID;
import org.json.JSONObject;

/** Immutable submitted bytes, with selection adoption and one deferred stop for the server ID. */
final class NativeSubmission<T> {
    final int session;
    final String message, turnID = "pending-" + UUID.randomUUID();
    final List<T> files;
    final List<JSONObject> kanbanThreads;
    final List<JSONObject> contextThreads;
    String key, chatID;
    boolean stopRequested;

    NativeSubmission(int session, String key, String chatID, String message, List<T> files) {
        this(session, key, chatID, message, files, List.of());
    }
    NativeSubmission(int session, String key, String chatID, String message, List<T> files, List<JSONObject> kanbanThreads) {
        this(session, key, chatID, message, files, kanbanThreads, List.of());
    }
    NativeSubmission(int session, String key, String chatID, String message, List<T> files, List<JSONObject> kanbanThreads, List<JSONObject> contextThreads) {
        this.session = session; this.key = key; this.chatID = chatID;
        this.message = message; this.files = Collections.unmodifiableList(new ArrayList<>(files));
        this.kanbanThreads = List.copyOf(kanbanThreads);
        this.contextThreads = List.copyOf(contextThreads);
    }

    boolean current(int session, String key) { return this.session == session && this.key.equals(key); }
    void adopt(String id) { chatID = id; key = id; }
    boolean requestStop() { if (stopRequested) return false; stopRequested = true; return true; }
}
