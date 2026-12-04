package com.cloudgeek.spool.android;

import java.io.IOException;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.HashMap;
import java.util.Map;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONObject;

/** Immutable snapshots of one selected meeting, built on the network worker. */
final class NativeMeetingDetail {
    private record Cursor(String after, long since, long through) {
        JSONObject query() throws Exception {
            return after.isEmpty() ? new JSONObject().put("since", since).put("through", through)
                    : new JSONObject().put("after", after);
        }
    }

    record State(JSONObject metadata, JSONArray chunks, JSONArray segments, long chunkRevision, long segmentRevision,
                 Cursor chunkPage, Cursor segmentPage) {
        boolean moreChunks() { return chunkPage != null; }
        boolean moreSegments() { return segmentPage != null; }
        JSONObject detail() {
            JSONObject value = new JSONObject();
            try {
                for (var keys = metadata.keys(); keys.hasNext();) {
                    String key = keys.next(); value.put(key, metadata.get(key));
                }
                return value.put("chunks", chunks).put("segments", segments);
            } catch (org.json.JSONException ex) { throw new IllegalStateException(ex); }
        }
    }

    private static final Comparator<JSONObject> TIMELINE = Comparator.comparingLong((JSONObject row) -> row.optLong("start_ms"))
            .thenComparingLong(row -> row.optLong("end_ms")).thenComparing(row -> row.optString("id"));

    static void poll(NativeMeetingApi wire, String id, State state, Consumer<State> publish) throws Exception {
        boolean pending = state != null && (state.moreChunks() || state.moreSegments());
        boolean updateChunks = state != null && !state.moreChunks() && state.chunkRevision >= 0;
        boolean updateSegments = state != null && !state.moreSegments() && state.segmentRevision >= 0;
        JSONObject query = new JSONObject();
        if (pending) query.put("metadata", true);
        if (updateChunks) query.put("chunk_since", state.chunkRevision);
        if (updateSegments) query.put("segment_since", state.segmentRevision);
        JSONObject head;
        try { head = wire.request(id, "read", query.length() == 0 ? null : query); }
        catch (NativeMeetingNetwork.Failure failure) {
            if ((!updateChunks && !updateSegments) || failure.status != 409) throw failure;
            state = null;
            pending = updateChunks = updateSegments = false;
            head = wire.request(id, "read", null);
        }
        long headChunkRevision = head.optLong("chunk_revision", -1), headSegmentRevision = head.optLong("segment_revision", -1);
        boolean delta = (updateChunks || updateSegments) && headChunkRevision >= 0 && headSegmentRevision >= 0;
        long chunkRevision = state != null && state.moreChunks() ? state.chunkRevision : headChunkRevision;
        long segmentRevision = state != null && state.moreSegments() ? state.segmentRevision : headSegmentRevision;
        Cursor chunkPage = state != null && state.moreChunks() ? state.chunkPage :
                !pending || updateChunks ? cursor(head, true, headChunkRevision) : null;
        Cursor segmentPage = state != null && state.moreSegments() ? state.segmentPage :
                !pending || updateSegments ? cursor(head, false, headSegmentRevision) : null;
        JSONArray chunks = rows(head, "chunks"), segments = rows(head, "segments");
        if (delta || pending) {
            chunks = delta && updateChunks ? merge(state.chunks, chunks, true, true) : state.chunks;
            segments = delta && updateSegments ? merge(state.segments, segments, false, true) : state.segments;
        } else if (state != null) {
            // Old servers send a full refresh; avoid repainting unchanged rows.
            if (chunks.toString().equals(state.chunks.toString())) chunks = state.chunks;
            if (segments.toString().equals(state.segments.toString())) segments = state.segments;
        }
        state = new State(metadata(head, state), chunks, segments, chunkRevision, segmentRevision, chunkPage, segmentPage);
        publish.accept(state);
        Exception chunkError = null, segmentError = null;
        while (state.moreChunks() && chunkError == null || state.moreSegments() && segmentError == null) {
            if (state.moreChunks() && chunkError == null) {
                try { state = page(wire, id, state, true); publish.accept(state); }
                catch (Exception ex) { if (accessLost(ex)) throw ex; chunkError = ex; }
            }
            if (state.moreSegments() && segmentError == null) {
                try { state = page(wire, id, state, false); publish.accept(state); }
                catch (Exception ex) { if (accessLost(ex)) throw ex; segmentError = ex; }
            }
        }
        if (chunkError != null) throw chunkError;
        if (segmentError != null) throw segmentError;
    }

    private static State page(NativeMeetingApi wire, String id, State state, boolean chunks) throws Exception {
        Cursor previous = chunks ? state.chunkPage : state.segmentPage;
        String kind = chunks ? "chunks" : "segments";
        JSONObject page = wire.request(id, kind, previous.query());
        Cursor next = cursor(page, chunks, previous.through);
        if (next != null && !advances(previous, next, chunks)) throw new IOException("Invalid meeting page cursor");
        JSONArray rows = merge(chunks ? state.chunks : state.segments, page.getJSONArray(kind), chunks, previous.after.isEmpty());
        return chunks ? new State(state.metadata, rows, state.segments, state.chunkRevision, state.segmentRevision, next, state.segmentPage)
                : new State(state.metadata, state.chunks, rows, state.chunkRevision, state.segmentRevision, state.chunkPage, next);
    }

    private static boolean advances(Cursor previous, Cursor next, boolean chunks) {
        if (previous.after.isEmpty()) return next.after.isEmpty() && next.since > previous.since;
        if (next.after.isEmpty()) return false;
        if (chunks) return Long.parseLong(next.after) > Long.parseLong(previous.after);
        String[] a = previous.after.split("\\.", 3), b = next.after.split("\\.", 3);
        int start = Integer.compare(Integer.parseInt(b[0]), Integer.parseInt(a[0]));
        int end = Integer.compare(Integer.parseInt(b[1]), Integer.parseInt(a[1]));
        return (start != 0 ? start : end != 0 ? end : b[2].compareTo(a[2])) > 0;
    }

    private static Cursor cursor(JSONObject page, boolean chunks, long through) throws IOException {
        long since = page.optLong(chunks ? "next_chunk_revision" : "next_segment_revision", -1);
        if (since >= 0) {
            if (since > through) throw new IOException("Invalid meeting page revision");
            return new Cursor("", since, through);
        }
        String after = page.optString(chunks ? "next_chunk_seq" : "next_segment_cursor", "");
        return after.isEmpty() ? null : new Cursor(after, -1, -1);
    }

    private static JSONArray rows(JSONObject value, String key) {
        JSONArray rows = value.optJSONArray(key);
        return rows == null ? new JSONArray() : rows;
    }

    private static JSONArray merge(JSONArray current, JSONArray page, boolean chunks, boolean delta) throws Exception {
        if (page.length() == 0) return current;
        if (!delta) {
            JSONArray copy = new JSONArray();
            for (int i = 0; i < current.length(); i++) copy.put(current.getJSONObject(i));
            for (int i = 0; i < page.length(); i++) copy.put(page.getJSONObject(i));
            return copy;
        }
        String key = chunks ? "seq" : "id";
        Map<String, JSONObject> byID = new HashMap<>();
        for (JSONArray batch : new JSONArray[]{current, page}) {
            for (int i = 0; i < batch.length(); i++) {
                JSONObject row = batch.getJSONObject(i);
                byID.put(row.getString(key), row);
            }
        }
        var ordered = new ArrayList<>(byID.values());
        ordered.sort(chunks ? Comparator.comparingLong(row -> row.optLong("seq")) : TIMELINE);
        return new JSONArray(ordered);
    }

    private static JSONObject metadata(JSONObject value, State state) {
        JSONObject snapshot = new JSONObject();
        for (var keys = value.keys(); keys.hasNext();) {
            String key = keys.next();
            switch (key) {
                case "chunks", "segments", "next_chunk_seq", "next_segment_cursor", "next_chunk_revision",
                        "next_segment_revision", "chunk_revision", "segment_revision" -> { }
                default -> put(snapshot, key, value.opt(key));
            }
        }
        if (state != null && snapshot.toString().equals(state.metadata.toString())) return state.metadata;
        return snapshot;
    }

    private static void put(JSONObject value, String key, Object entry) {
        try { value.put(key, entry); }
        catch (org.json.JSONException ex) { throw new IllegalStateException(ex); }
    }

    private static boolean accessLost(Exception ex) {
        return ex instanceof NativeMeetingNetwork.Failure failure && failure.accessLost();
    }
}
