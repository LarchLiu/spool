package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import java.nio.charset.StandardCharsets;
import java.util.HashSet;
import java.util.Set;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.annotation.Config;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
public class NativeChatStateTest {
    private JSONObject fixtures() throws Exception {
        try (java.io.InputStream input = getClass().getResourceAsStream("/web-behavior.json")) {
            return new JSONObject(new String(input.readAllBytes(), StandardCharsets.UTF_8));
        }
    }
    private Set<String> keys(JSONObject value) {
        Set<String> result = new HashSet<>(); value.keys().forEachRemaining(result::add); return result;
    }
    private void same(Object expected, Object actual, String label) throws Exception {
        if (expected instanceof JSONObject) {
            assertTrue(label, actual instanceof JSONObject);
            JSONObject a = (JSONObject) expected, b = (JSONObject) actual;
            assertEquals(label + " keys", keys(a), keys(b));
            for (String key : keys(a)) same(a.get(key), b.get(key), label + "." + key);
        } else if (expected instanceof JSONArray) {
            assertTrue(label, actual instanceof JSONArray); JSONArray a = (JSONArray) expected, b = (JSONArray) actual;
            assertEquals(label + " length", a.length(), b.length());
            for (int i = 0; i < a.length(); i++) same(a.get(i), b.get(i), label + "[" + i + "]");
        } else if (expected instanceof Number) assertEquals(label, ((Number) expected).doubleValue(), ((Number) actual).doubleValue(), 0);
        else assertEquals(label, expected == JSONObject.NULL ? null : expected, actual == JSONObject.NULL ? null : actual);
    }

    @Test public void transcriptOriginStaysBoundToItsBodyAcrossStaleSnapshotsAndOriginChanges() throws Exception {
        JSONObject before = new JSONObject("{id:'chat',backend:'codex',updated_at:1,status:'running',turns:[{id:'turn',status:'running',part_start:0,part_end:1}],transcript:{parts:[{id:'answer',role:'assistant',kind:'text',text:'long model answer',text_origin:'model'}]}}");
        JSONObject stale = NativeChatState.copy(before).put("updated_at", 2);
        JSONObject incoming = stale.getJSONObject("transcript").getJSONArray("parts").getJSONObject(0);
        incoming.put("text", "long"); incoming.remove("text_origin");
        JSONObject kept = NativeChatState.reconcile(before, stale).getJSONObject("transcript").getJSONArray("parts").getJSONObject(0);
        assertEquals("long model answer", kept.getString("text")); assertEquals("model", kept.getString("text_origin"));
        incoming.put("text", "command").put("text_origin", "local_command");
        JSONObject changed = NativeChatState.reconcile(before, stale).getJSONObject("transcript").getJSONArray("parts").getJSONObject(0);
        assertEquals("command", changed.getString("text")); assertEquals("local_command", changed.getString("text_origin"));
        JSONObject unknown = NativeChatState.copy(before);
        unknown.getJSONObject("transcript").getJSONArray("parts").getJSONObject(0).remove("text_origin");
        JSONObject prefix = NativeChatState.copy(unknown).put("updated_at", 2);
        prefix.getJSONObject("transcript").getJSONArray("parts").getJSONObject(0).put("text", "long").put("text_origin", "model");
        JSONObject retained = NativeChatState.reconcile(unknown, prefix).getJSONObject("transcript").getJSONArray("parts").getJSONObject(0);
        assertEquals("long model answer", retained.getString("text"));
        assertFalse("已确认的前缀不能提升旧未知正文的来源", retained.has("text_origin"));
    }

    @Test public void commandOperationsRemainSeparateFromTurnsAndLateReceiptsCannotReviveTerminalResults() throws Exception {
        String id = "12345678-1234-4234-8234-123456789abc";
        JSONObject operation = new JSONObject().put("id", id).put("command", "/compact").put("status", "running").put("started_at", 1000);
        JSONObject original = new JSONObject("{id:'chat',backend:'deepseek-harness',updated_at:1,turns:[],command_operation:null}");
        JSONObject active = NativeChatState.acceptCommandOperation(original, operation);
        assertTrue(original.isNull("command_operation")); assertTrue(NativeChatState.hasCommandOperation(active));
        assertNull(NativeChatState.runningTurn(active)); assertFalse(NativeChatState.hasRunningTurn(active));
        JSONObject metadata = new JSONObject().put("id", "chat").put("updated_at", 2).put("command_operation", operation);
        assertTrue(NativeChatState.hasCommandOperation(NativeChatState.metadata(original, metadata)));
        assertTrue(NativeChatState.hasCommandOperation(NativeChatState.metadata(active, new JSONObject("{id:'chat',updated_at:2}"))));
        assertTrue(NativeChatState.metadata(active, new JSONObject("{id:'chat',updated_at:3,command_operation:null}")).isNull("command_operation"));
        for (String status : java.util.List.of("completed", "failed", "stopped", "unknown")) {
            JSONObject terminal = NativeChatState.copy(active).put("updated_at", 3).put("command_operation", JSONObject.NULL)
                    .put("command_results", new JSONArray().put(new JSONObject().put("id", id).put("status", status).put("history_status", "unverified")));
            JSONObject settled = NativeChatState.reconcile(active, terminal);
            assertFalse(NativeChatState.hasCommandOperation(settled)); assertSame(settled, NativeChatState.acceptCommandOperation(settled, operation));
            JSONObject staleActive = NativeChatState.copy(active).put("command_results", new JSONArray());
            for (int revision = 4; revision < 7; revision++) {
                staleActive.put("updated_at", revision);
                settled = NativeChatState.reconcile(settled, staleActive);
                assertTrue(settled.isNull("command_operation"));
                assertEquals(0, settled.getJSONArray("command_results").length());
                assertNotNull(NativeChatState.terminalCommandResult(settled, id));
                assertSame(settled, NativeChatState.acceptCommandOperation(settled, operation));
            }
            settled = NativeChatState.metadata(settled, staleActive.put("updated_at", 7));
            assertTrue(settled.isNull("command_operation"));
            assertSame(settled, NativeChatState.acceptCommandOperation(settled, operation));
            JSONArray summaries = NativeChatState.eventList(new JSONArray().put(terminal), "chat", "snapshot", staleActive);
            summaries = NativeChatState.eventList(summaries, "chat", "snapshot", NativeChatState.copy(staleActive).put("updated_at", 8));
            assertTrue(summaries.getJSONObject(0).isNull("command_operation"));
            assertNotNull(NativeChatState.terminalCommandResult(summaries.getJSONObject(0), id));
            JSONObject newer = NativeChatState.copy(operation).put("id", "22345678-1234-4234-8234-123456789abc");
            assertTrue(NativeChatState.hasCommandOperation(NativeChatState.acceptCommandOperation(settled, newer)));
        }
        assertFalse(NativeChatState.validCommandOperation(NativeChatState.copy(operation).put("id", "not-a-uuid")));
        assertFalse(NativeChatState.validCommandOperation(NativeChatState.copy(operation).put("status", "completed")));
        assertFalse(NativeChatState.validCommandOperation(NativeChatState.copy(operation).put("started_at", "1000")));
        JSONObject malformed = NativeChatState.copy(original).put("command_operation", "unsupported");
        assertTrue(NativeChatState.hasCommandOperation(malformed)); assertNull(NativeChatState.commandOperation(malformed));
        assertNull(NativeChatState.runningTurn(malformed));
    }

    @Test public void libraryMcpMetadataDistinguishesAbsentNullAndExplicitEmptySelection() throws Exception {
        JSONObject previous = new JSONObject("{id:'chat',updated_at:1,turns:[],library_mcp_selection:{ids:['one']}}");
        JSONObject legacy = new JSONObject("{id:'chat',updated_at:2}");
        JSONObject merged = NativeChatState.metadata(previous, legacy);
        assertEquals("[\"one\"]", merged.getJSONObject("library_mcp_selection").getJSONArray("ids").toString());
        JSONObject inherited = NativeChatState.metadata(merged, new JSONObject("{id:'chat',updated_at:3,library_mcp_selection:null}"));
        assertTrue(inherited.has("library_mcp_selection")); assertTrue(inherited.isNull("library_mcp_selection"));
        JSONObject cleared = NativeChatState.metadata(inherited, new JSONObject("{id:'chat',updated_at:4,library_mcp_selection:{ids:[]}}"));
        assertEquals(0, cleared.getJSONObject("library_mcp_selection").getJSONArray("ids").length());
        assertEquals("[\"one\"]", previous.getJSONObject("library_mcp_selection").getJSONArray("ids").toString());
        assertSame(cleared, NativeChatState.metadata(cleared, new JSONObject("{id:'chat',updated_at:1,library_mcp_selection:null}")));
        JSONObject snapshot = new JSONObject("{id:'chat',updated_at:5,turns:[],library_mcp_selection:null}");
        assertTrue(NativeChatState.event(cleared, "snapshot", snapshot).isNull("library_mcp_selection"));
        JSONArray list = NativeChatState.eventList(new JSONArray().put(cleared), "chat", "snapshot", snapshot);
        assertTrue(list.getJSONObject(0).has("library_mcp_selection")); assertTrue(list.getJSONObject(0).isNull("library_mcp_selection"));
        JSONObject created = NativeChatState.adoptCreated(new JSONObject("{id:'',status:'running',turns:[]}"),
                new JSONObject("{id:'created',updated_at:1,turns:[],library_mcp_selection:{ids:[]}}"));
        assertEquals(0, created.getJSONObject("library_mcp_selection").getJSONArray("ids").length());
    }

    @Test public void optimisticAdoptionReconciliationAndRunningTurnsMatchActualWebStateFunctions() throws Exception {
        JSONArray cases = fixtures().getJSONArray("chatStates"); assertTrue(cases.length() >= 20);
        for (int i = 0; i < cases.length(); i++) {
            JSONObject item = cases.getJSONObject(i), previous = item.optJSONObject("previous"), next = item.optJSONObject("next");
            String before = previous == null ? "" : previous.toString(), after = next == null ? "" : next.toString();
            JSONObject result;
            if (item.optString("operation").equals("optimistic") || item.optString("operation").equals("adopt")) {
                result = NativeChatState.optimistic(previous, item.getString("project"), item.getJSONObject("turn"), item.getJSONArray("input"));
                if (item.optString("operation").equals("adopt")) result = NativeChatState.adoptCreated(result, next);
            } else result = NativeChatState.reconcile(previous, next);
            same(item.get("expected"), result, item.getString("id"));
            same(item.get("running"), NativeChatState.runningTurn(result), item.getString("id") + ".running");
            assertEquals(item.getString("id") + ".turnRunning", item.getBoolean("turnRunning"), NativeChatState.hasRunningTurn(result));
            assertEquals(before, previous == null ? "" : previous.toString()); assertEquals(after, next == null ? "" : next.toString());
        }
    }

    private static JSONObject chatWithTranscript(String source, String historyTurn, String text) throws Exception {
        JSONObject history = new JSONObject().put("id", historyTurn).put("status", "completed")
                .put("part_start", 0).put("input_end", 1).put("part_end", 1);
        JSONObject live = new JSONObject().put("id", "live").put("status", "running")
                .put("part_start", 1).put("input_end", 2).put("part_end", 2);
        JSONArray parts = new JSONArray().put(new JSONObject().put("text", text))
                .put(new JSONObject().put("text", "Live prompt"));
        return new JSONObject().put("id", "chat").put("updated_at", 10).put("status", "running")
                .put("turns", new JSONArray().put(history).put(live))
                .put("transcript", new JSONObject().put("source_id", source).put("parts", parts))
                .put("history", new JSONObject().put("before", source + "-page").put("has_more", true));
    }

    @Test public void newNativeSourceReplacesPagedFallbackAndRejectsStalePages() throws Exception {
        JSONObject fallback = chatWithTranscript("fallback", "fallback-turn", "Old content");
        JSONObject worktree = chatWithTranscript("worktree", "worktree-turn", "Worktree content");
        JSONObject event = NativeChatState.copy(worktree).put("turn", worktree.getJSONArray("turns").getJSONObject(1));
        JSONObject merged = NativeChatState.event(fallback, "turn", event);
        assertEquals(2, merged.getJSONArray("turns").length());
        assertEquals("worktree-turn", merged.getJSONArray("turns").getJSONObject(0).getString("id"));
        assertEquals("Worktree content", merged.getJSONObject("transcript").getJSONArray("parts").getJSONObject(0).getString("text"));
        assertEquals("worktree-page", merged.getJSONObject("history").getString("before"));
        assertSame(merged, NativeChatState.prepend(merged, fallback));
    }

    private static JSONObject dshHistory(String version, String[] ids, String[] text) throws Exception {
        JSONArray turns = new JSONArray(), parts = new JSONArray();
        for (int i = 0; i < ids.length; i++) {
            JSONObject turn = new JSONObject().put("id", ids[i]).put("status", ids[i].equals("live") ? "running" : "completed")
                    .put("part_start", i).put("input_end", i).put("part_end", i + 1);
            if (ids[i].equals("live")) turn.put("render_key", "stable-live");
            turns.put(turn); parts.put(new JSONObject().put("role", "assistant").put("kind", "text").put("text", text[i]));
        }
        return new JSONObject().put("id", "chat").put("backend", "deepseek-harness").put("updated_at", 10).put("status", "running")
                .put("turns", turns).put("transcript", new JSONObject().put("source", "dsh-native").put("source_id", "home-session").put("parts", parts))
                .put("native_history", new JSONObject().put("source_id", "home-session").put("version", version).put("status", "complete"))
                .put("history", new JSONObject().put("before", "same-cursor").put("has_more", true));
    }

    @Test public void dshHistoryVersionReplacesLoadedPagesAndRejectsOldVersionsAfterMetadata() throws Exception {
        JSONObject previous = dshHistory("header:10", new String[] {"older", "live"}, new String[] {"Removed by compaction", "Long previous answer"});
        JSONObject unchanged = dshHistory("header:10", new String[] {"live"}, new String[] {"Long previous answer"});
        assertEquals(2, NativeChatState.reconcile(previous, unchanged).getJSONArray("turns").length());
        for (String text : new String[] {"short", ""}) {
            JSONObject next = dshHistory("header:11", new String[] {"live"}, new String[] {text});
            JSONObject metadata = new JSONObject().put("id", "chat").put("updated_at", 10).put("title", "Renamed").put("native_history", next.getJSONObject("native_history"));
            JSONObject before = NativeChatState.metadata(previous, metadata);
            assertEquals("header:10", before.getJSONObject("native_history").getString("version"));
            assertEquals("Renamed", before.getString("title"));
            JSONObject cached = NativeChatState.copy(previous); NativeChatState.copyNativeHistoryMetadata(cached, metadata);
            assertEquals("header:10", cached.getJSONObject("native_history").getString("version"));
            NativeChatState.Merge merge = NativeChatState.reconcileTracked(before, next);
            same(next, merge.chat, "new DSH history is authoritative"); assertNull(merge.changedTurns); assertTrue(merge.reordered);
            assertEquals("home-session", merge.chat.getJSONObject("transcript").getString("source_id"));
            for (int updated : new int[] {9, 10, 12}) {
                JSONObject stale = NativeChatState.copy(previous).put("updated_at", updated);
                assertSame(merge.chat, NativeChatState.prepend(merge.chat, stale));
            }
            JSONObject page = dshHistory("header:11", new String[] {"older-current"}, new String[] {"Current older history"});
            JSONObject loaded = NativeChatState.prepend(merge.chat, page);
            assertEquals("older-current", loaded.getJSONArray("turns").getJSONObject(0).getString("id"));
            assertEquals(2, loaded.getJSONArray("turns").length());
            page.remove("native_history"); assertSame(merge.chat, NativeChatState.prepend(merge.chat, page));
            JSONObject event = NativeChatState.copy(next).put("turn", next.getJSONArray("turns").getJSONObject(0));
            JSONObject streamed = NativeChatState.event(before, "turn", event);
            for (String key : new String[] {"transcript", "turns", "history", "native_history"})
                same(next.get(key), streamed.get(key), "turn events replace old DSH " + key);
        }
        JSONObject empty = dshHistory("header:12", new String[] {}, new String[] {});
        same(empty, NativeChatState.reconcile(previous, empty), "DSH may replace every old turn");
    }

    @Test public void dshStreamRevisionDropsAbsentPaginationAndEmptySnapshotsClearBodies() throws Exception {
        JSONObject previous = dshHistory("header:10", new String[] {"older", "live"}, new String[] {"removed", "long answer"});
        JSONObject next = dshHistory("header:11", new String[] {"live"}, new String[] {"short"});
        next.remove("history");
        JSONObject event = NativeChatState.copy(next).put("turn", next.getJSONArray("turns").getJSONObject(0));
        JSONObject streamed = NativeChatState.event(previous, "turn", event);
        assertFalse(streamed.has("history"));
        assertEquals(1, streamed.getJSONArray("turns").length());
        assertEquals("short", streamed.getJSONObject("transcript").getJSONArray("parts").getJSONObject(0).getString("text"));
        assertEquals("header:11", streamed.getJSONObject("native_history").getString("version"));
        JSONObject empty = dshHistory("header:12", new String[] {}, new String[] {});
        empty.remove("history");
        same(empty, NativeChatState.event(streamed, "snapshot", empty), "empty SSE history clears the prior body and cursor");
    }

    @Test public void dshMetadataDoesNotRelabelNativeSourceBeforeReplacementBody() throws Exception {
        JSONObject previous = dshHistory("header:10", new String[] {"live"}, new String[] {"old"});
        JSONObject next = dshHistory("header:10", new String[] {}, new String[] {});
        next.getJSONObject("native_history").put("source_id", "new-source");
        JSONObject metadata = new JSONObject().put("id", "chat").put("updated_at", 10).put("native_history", next.getJSONObject("native_history"));
        JSONObject current = NativeChatState.metadata(previous, metadata);
        assertEquals("home-session", current.getJSONObject("native_history").getString("source_id"));
        same(next, NativeChatState.event(current, "snapshot", next), "source replacement is authoritative");
    }

    @Test public void equivalentSnapshotsIgnoreObjectOrderButRetainExactArrayAndValueSemantics() throws Exception {
        JSONObject a = new JSONObject("{\"id\":\"one\",\"nested\":{\"a\":null,\"b\":[1,true,\"x\"]}}");
        JSONObject b = new JSONObject("{\"nested\":{\"b\":[1.0,true,\"x\"],\"a\":null},\"id\":\"one\"}");
        assertTrue(NativeChatState.equivalent(a, b)); assertTrue(NativeChatState.equivalent(null, null));
        assertFalse(NativeChatState.equivalent(a, null)); assertFalse(NativeChatState.equivalent(a, a.toString()));
        b.getJSONObject("nested").getJSONArray("b").put(1, 1);
        assertFalse(NativeChatState.equivalent(a, b));
        b = NativeChatState.copy(a); b.getJSONObject("nested").remove("a");
        assertFalse(NativeChatState.equivalent(a, b));
        assertFalse(NativeChatState.equivalent(new JSONArray("[1,2]"), new JSONArray("[2,1]")));
        assertFalse(NativeChatState.equivalent(new JSONArray("[1]"), new JSONArray("[1,2]")));
        assertFalse(NativeChatState.equivalent(JSONObject.NULL, null));
    }

    @Test public void listRefreshReconcilesOnlyExistingMatchingChatsAndRejectsOlderStatus() throws Exception {
        JSONObject old = new JSONObject("{\"id\":\"one\",\"updated_at\":20,\"status\":\"completed\",\"turns\":[]}");
        JSONObject other = new JSONObject("{\"id\":\"two\",\"updated_at\":1}");
        JSONArray chats = new JSONArray().put(old).put(other);
        JSONObject stale = new JSONObject("{\"id\":\"one\",\"updated_at\":10,\"status\":\"running\",\"turns\":[]}");
        JSONArray result = NativeChatState.reconcileList(chats, stale);
        assertSame(old, result.getJSONObject(0)); assertSame(other, result.getJSONObject(1));
        JSONObject fresh = new JSONObject("{\"id\":\"one\",\"updated_at\":30,\"title\":\"New title\",\"status\":\"completed\",\"turns\":[]}");
        result = NativeChatState.reconcileList(chats, fresh);
        assertEquals("New title", result.getJSONObject(0).getString("title")); assertSame(other, result.getJSONObject(1));
        assertFalse(old.has("title")); assertEquals(2, NativeChatState.reconcileList(chats, new JSONObject("{\"id\":\"missing\"}")).length());
    }

    @Test public void optimisticInputUsesTheActualWebHelperWhitespaceAndAttachmentSemantics() throws Exception {
        JSONArray cases = fixtures().getJSONArray("inputTranscripts");
        for (int i = 0; i < cases.length(); i++) {
            JSONObject item = cases.getJSONObject(i);
            same(item.getJSONArray("expected"), NativeChatState.input(item.getString("message"), item.getJSONArray("attachments")), "input " + i);
        }
    }

    private static final class NoSerialization extends JSONObject {
        @Override public String toString() { throw new AssertionError("A chat update must not serialize the transcript"); }
    }

    private JSONObject largeChat(String id, String body, int count) throws Exception {
        JSONArray parts = new JSONArray(), turns = new JSONArray();
        for (int i = 0; i < count; i++) {
            parts.put(new NoSerialization().put("role", "tool").put("kind", "tool_result").put("text", body));
            turns.put(new NoSerialization().put("id", id + i).put("status", "completed").put("part_start", i).put("input_end", i).put("part_end", i + 1));
        }
        return new NoSerialization().put("id", "large").put("updated_at", 10).put("status", "completed")
                .put("transcript", new NoSerialization().put("parts", parts)).put("turns", turns);
    }

    @Test public void largeSnapshotsCopyOnlyContainersAndReuseExactImmutableStrings() throws Exception {
        String body = "line with escaped characters \"\\\n".repeat(16384);
        JSONObject before = largeChat("turn", body, 80), copied = NativeChatState.copy(before);
        assertNotSame(before, copied); assertNotSame(before.getJSONObject("transcript"), copied.getJSONObject("transcript"));
        JSONArray original = before.getJSONObject("transcript").getJSONArray("parts"), parts = copied.getJSONObject("transcript").getJSONArray("parts");
        assertNotSame(original, parts);
        for (int i = 0; i < parts.length(); i++) {
            assertNotSame(original.getJSONObject(i), parts.getJSONObject(i));
            assertSame(body, parts.getJSONObject(i).get("text"));
        }
        parts.getJSONObject(0).put("text", "changed"); assertSame(body, original.getJSONObject(0).get("text"));
    }

    @Test public void longHistoryAndStreamUpdatesNeverSerializeOrMutateTheirInputs() throws Exception {
        String body = "large tool output\n".repeat(32768);
        JSONObject before = largeChat("turn", body, 80), page = largeChat("older", body, 2);
        JSONObject prepended = NativeChatState.prepend(before, page);
        assertEquals(82, prepended.getJSONArray("turns").length());
        assertEquals(80, before.getJSONArray("turns").length()); assertEquals(2, page.getJSONArray("turns").length());
        assertSame(before.getJSONObject("transcript").getJSONArray("parts").get(0), prepended.getJSONObject("transcript").getJSONArray("parts").get(2));
        JSONObject data = new NoSerialization().put("updated_at", 11).put("status", "running")
                .put("turn", new JSONObject().put("id", "turn79").put("status", "running").put("part_start", 79).put("part_end", 80).put("input_end", 79));
        JSONObject updated = NativeChatState.event(before, "turn", data);
        assertEquals(80, updated.getJSONArray("turns").length());
        assertSame(body, updated.getJSONObject("transcript").getJSONArray("parts").getJSONObject(0).get("text"));
        JSONObject metadata = NativeChatState.metadata(before, new JSONObject().put("id", "large").put("updated_at", 11).put("title", "New title"));
        assertSame(before.getJSONObject("transcript"), metadata.getJSONObject("transcript"));
        assertFalse(before.has("title")); assertFalse(data.has("turns"));
        JSONObject pending = NativeChatState.optimistic(before, "project", new JSONObject().put("id", "pending-one"), new JSONArray().put(new JSONObject().put("role", "user").put("text", "new input")));
        assertEquals(81, pending.getJSONArray("turns").length()); assertEquals(80, before.getJSONArray("turns").length());
        assertEquals(80, before.getJSONObject("transcript").getJSONArray("parts").length());
    }
}
