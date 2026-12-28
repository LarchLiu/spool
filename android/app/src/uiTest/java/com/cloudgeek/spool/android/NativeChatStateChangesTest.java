package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import java.nio.charset.StandardCharsets;
import java.util.Set;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.annotation.Config;

/** Merges report exactly the turns whose rows must rebind; everything else keeps its references. */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
public class NativeChatStateChangesTest {
    private JSONObject fixtures() throws Exception {
        try (java.io.InputStream input = getClass().getResourceAsStream("/web-behavior.json")) {
            return new JSONObject(new String(input.readAllBytes(), StandardCharsets.UTF_8));
        }
    }
    private static JSONObject stripped(JSONObject turn) throws Exception {
        JSONObject copy = new JSONObject(turn.toString());
        for (String key : new String[] {"part_start", "input_end", "part_end"}) copy.remove(key);
        return copy;
    }
    private static JSONObject turnById(JSONObject chat, String id) {
        JSONArray turns = chat.optJSONArray("turns");
        for (int i = 0; turns != null && i < turns.length(); i++) if (turns.optJSONObject(i).optString("id").equals(id)) return turns.optJSONObject(i);
        return null;
    }
    private static JSONObject part(String role, String text) throws Exception { return new JSONObject().put("role", role).put("kind", "text").put("text", text); }
    private static JSONObject chat() throws Exception {
        JSONArray turns = new JSONArray(), parts = new JSONArray();
        for (int i = 0; i < 3; i++) {
            parts.put(part("user", "Prompt " + i)); parts.put(part("assistant", "Answer " + i).put("phase", "final_answer"));
            turns.put(new JSONObject().put("id", "t" + i).put("status", "completed").put("part_start", i * 2).put("input_end", i * 2 + 1).put("part_end", i * 2 + 2));
        }
        return new JSONObject().put("id", "c").put("title", "T").put("updated_at", 10).put("status", "completed").put("can_control", true)
                .put("participants", new JSONArray()).put("automation_chat", false).put("collaborator_ids", new JSONArray()).put("artifacts", new JSONArray())
                .put("turns", turns).put("transcript", new JSONObject().put("parts", parts));
    }
    private static JSONObject copy(JSONObject value) throws Exception { return new JSONObject(value.toString()); }

    @Test public void trackedMergesMatchTheUntrackedEntryPointsAndUnchangedTurnsKeepTheirPartReferences() throws Exception {
        JSONArray cases = fixtures().getJSONArray("chatStates"); int reconciled = 0;
        for (int i = 0; i < cases.length(); i++) {
            JSONObject item = cases.getJSONObject(i);
            if (item.optString("operation").equals("optimistic") || item.optString("operation").equals("adopt")) continue;
            JSONObject previous = item.optJSONObject("previous"), next = item.optJSONObject("next");
            NativeChatState.Merge merge = NativeChatState.reconcileTracked(previous, next); reconciled++;
            assertTrue(item.getString("id"), NativeChatState.equivalent(NativeChatState.reconcile(previous, next), merge.chat));
            if (merge.unchanged) assertTrue(item.getString("id") + " unchanged merges are deep-equal", NativeChatState.equivalent(previous, merge.chat));
            if (merge.changedTurns == null || previous == null) continue;
            JSONArray turns = merge.chat.getJSONArray("turns"), parts = merge.chat.getJSONObject("transcript").getJSONArray("parts");
            JSONArray oldParts = previous.getJSONObject("transcript").getJSONArray("parts");
            for (int t = 0; t < turns.length(); t++) {
                JSONObject turn = turns.getJSONObject(t); String id = turn.getString("id");
                if (merge.changedTurns.contains(id)) continue;
                JSONObject old = turnById(previous, id);
                assertNotNull(item.getString("id") + ": an unlisted turn must have existed before: " + id, old);
                // Skipping a row's rebind is only safe when its data and its part objects are identical.
                assertTrue(item.getString("id") + "/" + id, NativeChatState.equivalent(stripped(old), stripped(turn)));
                assertEquals(old.getInt("part_end") - old.getInt("part_start"), turn.getInt("part_end") - turn.getInt("part_start"));
                for (int p = 0; p < turn.getInt("part_end") - turn.getInt("part_start"); p++)
                    assertSame(item.getString("id") + "/" + id + "[" + p + "]", oldParts.get(old.getInt("part_start") + p), parts.get(turn.getInt("part_start") + p));
            }
        }
        assertTrue(reconciled >= 10);
    }

    @Test public void turnEventsNameOnlyTheChangedTurnAndIdenticalSnapshotsAreUnchanged() throws Exception {
        JSONObject chat = chat();
        JSONObject data = copy(chat).put("updated_at", 11).put("status", "running");
        data.getJSONObject("transcript").getJSONArray("parts").getJSONObject(5).put("text", "Answer 2 streaming");
        data.getJSONArray("turns").getJSONObject(2).put("status", "running");
        data.put("turn", data.getJSONArray("turns").getJSONObject(2));
        data.remove("id"); data.remove("can_control"); data.remove("participants"); data.remove("automation_chat"); data.remove("collaborator_ids"); data.remove("artifacts");
        NativeChatState.Merge merge = NativeChatState.eventTracked(chat, "turn", data);
        assertEquals(Set.of("t2"), merge.changedTurns); assertFalse(merge.reordered); assertFalse(merge.unchanged);
        assertEquals("Answer 2 streaming", merge.chat.getJSONObject("transcript").getJSONArray("parts").getJSONObject(5).getString("text"));
        assertSame(chat.getJSONObject("transcript").getJSONArray("parts").get(0), merge.chat.getJSONObject("transcript").getJSONArray("parts").get(0));
        NativeChatState.Merge same = NativeChatState.reconcileTracked(merge.chat, copy(merge.chat));
        assertTrue(same.unchanged); assertTrue(same.changedTurns.isEmpty()); assertFalse(same.reordered);
        NativeChatState.Merge older = NativeChatState.reconcileTracked(merge.chat, copy(chat));
        assertTrue("An older snapshot changes nothing", older.unchanged); assertSame(merge.chat, older.chat);
        NativeChatState.Merge other = NativeChatState.reconcileTracked(chat, copy(chat).put("id", "elsewhere"));
        assertNull("A different chat rebinds everything", other.changedTurns); assertFalse(other.unchanged);
    }

    @Test public void commandResultsUseFullSnapshotMetadataAndTurnReplacementWithoutRebindingModelTurns() throws Exception {
        JSONArray results = new JSONArray("[{id:'queued-goal',client_message_id:'client-goal',command:'/goal clear',message:'No goal set.',created_at:11}]");
        for (JSONObject previous : new JSONObject[] {chat(), chat().put("turns", new JSONArray()).put("transcript", new JSONObject().put("parts", new JSONArray()))}) {
            previous.put("command_results", new JSONArray());
            JSONObject metadata = new JSONObject().put("id", "c").put("updated_at", 11).put("command_results", results);
            NativeChatState.Merge received = NativeChatState.eventTracked(previous, "metadata", metadata);
            assertFalse(received.unchanged); assertTrue(received.changedTurns.isEmpty()); assertFalse(received.reordered);
            assertEquals(results.toString(), received.chat.getJSONArray("command_results").toString());
            assertSame(previous.getJSONArray("turns"), received.chat.getJSONArray("turns"));
            assertSame(previous.getJSONObject("transcript"), received.chat.getJSONObject("transcript"));
            NativeChatState.Merge reconnected = NativeChatState.eventTracked(received.chat, "snapshot", copy(received.chat));
            assertTrue(reconnected.unchanged); assertTrue(reconnected.changedTurns.isEmpty());
            JSONObject legacy = NativeChatState.event(received.chat, "metadata", new JSONObject().put("id", "c").put("updated_at", 12));
            assertEquals(results.toString(), legacy.getJSONArray("command_results").toString());
            NativeChatState.Merge cleared = NativeChatState.eventTracked(legacy, "metadata", new JSONObject().put("id", "c").put("updated_at", 13).put("command_results", new JSONArray()));
            assertFalse(cleared.unchanged); assertTrue(cleared.changedTurns.isEmpty());
            assertEquals(0, cleared.chat.getJSONArray("command_results").length());
            assertSame(cleared.chat, NativeChatState.event(cleared.chat, "snapshot", received.chat));
            JSONObject page = copy(previous).put("command_results", new JSONArray());
            assertEquals(results.toString(), NativeChatState.prepend(received.chat, page).getJSONArray("command_results").toString());
        }
        JSONObject previous = chat().put("command_results", results);
        JSONObject data = copy(previous).put("updated_at", 12).put("command_results", new JSONArray());
        data.put("turn", data.getJSONArray("turns").getJSONObject(2));
        NativeChatState.Merge turn = NativeChatState.eventTracked(previous, "turn", data);
        assertFalse(turn.unchanged); assertTrue(turn.changedTurns.isEmpty()); assertFalse(turn.reordered);
        assertEquals(0, turn.chat.getJSONArray("command_results").length());
        data.remove("command_results");
        assertEquals(results.toString(), NativeChatState.event(previous, "turn", data).getJSONArray("command_results").toString());
        JSONObject snapshot = copy(previous).put("updated_at", 12).put("command_results", new JSONArray());
        assertEquals(0, NativeChatState.event(previous, "snapshot", snapshot).getJSONArray("command_results").length());
    }

    @Test public void controlMetadataPreservesMissingSettingsAndClearsExplicitDefaultsWithoutRebindingTurns() throws Exception {
        for (JSONObject previous : new JSONObject[] {chat(), chat().put("turns", new JSONArray()).put("transcript", new JSONObject().put("parts", new JSONArray()))}) {
            previous.put("backend", "claude").put("model", "old-model").put("reasoning_effort", "high").put("permission_mode", "acceptEdits");
            JSONObject plan = NativeChatState.event(previous, "metadata", new JSONObject().put("id", "c").put("updated_at", 10).put("permission_mode", "plan"));
            assertEquals("plan", plan.getString("permission_mode")); assertEquals("old-model", plan.getString("model"));
            assertEquals("high", plan.getString("reasoning_effort")); assertEquals("claude", plan.getString("backend"));
            JSONObject metadata = new JSONObject().put("id", "c").put("updated_at", 11).put("backend", "claude").put("model", "new-model").put("reasoning_effort", "");
            NativeChatState.Merge changed = NativeChatState.eventTracked(plan, "metadata", metadata);
            assertFalse(changed.unchanged); assertTrue(changed.changedTurns.isEmpty()); assertFalse(changed.reordered);
            assertEquals("new-model", changed.chat.getString("model")); assertEquals("", changed.chat.getString("reasoning_effort"));
            assertEquals("plan", changed.chat.getString("permission_mode"));
            assertSame(previous.getJSONArray("turns"), changed.chat.getJSONArray("turns"));
            assertSame(previous.getJSONObject("transcript"), changed.chat.getJSONObject("transcript"));
            JSONObject cleared = NativeChatState.event(changed.chat, "metadata", new JSONObject().put("id", "c").put("updated_at", 12)
                    .put("model", "").put("reasoning_effort", "").put("permission_mode", ""));
            JSONObject legacy = NativeChatState.event(cleared, "metadata", new JSONObject().put("id", "c").put("updated_at", 13).put("title", "Renamed"));
            for (String key : new String[] {"model", "reasoning_effort", "permission_mode"}) assertEquals(key, "", legacy.getString(key));
            assertSame(legacy, NativeChatState.event(legacy, "metadata", metadata));
            assertSame(legacy, NativeChatState.event(legacy, "metadata", copy(metadata).put("id", "other").put("updated_at", 20)));
            assertTrue(NativeChatState.eventTracked(legacy, "snapshot", copy(legacy)).unchanged);
        }
    }

    private static JSONObject acpOverlapSnapshot(JSONArray parts, int updatedAt, String status) throws Exception {
        return new JSONObject().put("id", "c").put("backend", "acp:antigravity").put("updated_at", updatedAt).put("status", status)
                .put("history", new JSONObject().put("before", "older-cursor").put("has_more", true))
                .put("turns", new JSONArray().put(new JSONObject().put("id", "turn-1").put("status", status)
                        .put("part_start", 0).put("input_end", 0).put("part_end", parts.length())))
                .put("transcript", new JSONObject().put("source", "acp-spool").put("source_id", "stable-source").put("parts", parts));
    }

    private static JSONObject confirmedACPPart() throws Exception {
        return part("assistant", "confirmed answer").put("id", "stable-answer").put("phase", "final_answer").put("text_origin", "model");
    }

    @Test public void olderACPOverlapPreservesConfirmedBodyAndOriginWhileLiveSnapshotsReplace() throws Exception {
        for (String status : new String[] {"running", "ready"}) {
            JSONObject confirmed = confirmedACPPart();
            JSONObject previous = acpOverlapSnapshot(new JSONArray().put(confirmed), 10, status);
            for (String text : new String[] {"confirmed answer", "confirmed", null}) {
                JSONArray incoming = new JSONArray();
                if (text != null) incoming.put(part("assistant", text).put("id", "stable-answer"));
                JSONObject page = acpOverlapSnapshot(incoming, 9, status).put("history", new JSONObject().put("has_more", false));
                JSONObject merged = NativeChatState.prependTracked(previous, page).chat;
                JSONArray actual = merged.getJSONObject("transcript").getJSONArray("parts");
                assertEquals(1, actual.length()); assertTrue(NativeChatState.equivalent(confirmed, actual.get(0)));
                JSONObject turn = merged.getJSONArray("turns").getJSONObject(0);
                assertEquals(0, turn.getInt("part_start")); assertEquals(0, turn.getInt("input_end")); assertEquals(1, turn.getInt("part_end"));
                assertTrue(NativeTurnPresentation.turn(actual, turn).allModelAnswer);
                assertEquals(10, merged.getInt("updated_at"));
                assertTrue(NativeChatState.equivalent(page.get("history"), merged.get("history")));
                assertEquals("model", confirmed.getString("text_origin")); assertEquals("confirmed answer", confirmed.getString("text"));
                JSONObject live = NativeChatState.reconcile(previous, copy(page).put("updated_at", 11));
                assertTrue("实时权威快照不能恢复旧正文或来源", NativeChatState.equivalent(incoming, live.getJSONObject("transcript").get("parts")));
            }
        }
    }

    @Test public void olderACPOverlapDeduplicatesTurnsAndRebasesInputRanges() throws Exception {
        JSONObject previous = chat().put("backend", "acp:antigravity");
        previous.getJSONObject("transcript").put("source", "acp-spool").put("source_id", "stable-source");
        JSONObject confirmed = previous.getJSONObject("transcript").getJSONArray("parts").getJSONObject(1);
        confirmed.put("id", "stable-answer").put("text_origin", "model");
        JSONObject page = copy(previous).put("updated_at", 9);
        page.getJSONArray("turns").remove(2);
        page.getJSONArray("turns").getJSONObject(0).put("id", "older");
        page.getJSONArray("turns").getJSONObject(1).put("id", "t0");
        JSONArray incoming = page.getJSONObject("transcript").getJSONArray("parts");
        incoming.remove(5); incoming.remove(4);
        incoming.put(3, part("assistant", "Answer").put("id", "stable-answer"));
        NativeChatState.Merge merge = NativeChatState.prependTracked(previous, page);
        JSONArray turns = merge.chat.getJSONArray("turns"), parts = merge.chat.getJSONObject("transcript").getJSONArray("parts");
        String[] order = {"older", "t0", "t1", "t2"};
        assertEquals(order.length, turns.length());
        for (int i = 0; i < order.length; i++) {
            JSONObject turn = turns.getJSONObject(i);
            assertEquals(order[i], turn.getString("id"));
            assertEquals(i * 2, turn.getInt("part_start")); assertEquals(i * 2 + 1, turn.getInt("input_end")); assertEquals(i * 2 + 2, turn.getInt("part_end"));
        }
        assertEquals("Answer 0", parts.getJSONObject(3).getString("text")); assertEquals("model", parts.getJSONObject(3).getString("text_origin"));
        for (int i = 2; i < 6; i++) assertSame(previous.getJSONObject("transcript").getJSONArray("parts").get(i), parts.get(i + 2));
        assertTrue(merge.changedTurns.contains("older")); assertFalse(merge.changedTurns.contains("t1")); assertFalse(merge.changedTurns.contains("t2"));
        assertTrue(merge.reordered);
    }

    @Test public void olderACPOverlapDoesNotAttributeUnknownOrConflictingBodies() throws Exception {
        JSONObject previous = acpOverlapSnapshot(new JSONArray().put(confirmedACPPart()), 10, "ready");
        JSONObject[] incoming = {
            part("assistant", "confirmed answer plus unknown").put("id", "stable-answer"),
            part("assistant", "untrusted answer").put("id", "stable-answer"),
            part("assistant", "changed").put("id", "stable-answer"),
            part("assistant", "confirmed answer").put("id", "different-answer"),
            part("assistant", "command").put("id", "stable-answer").put("text_origin", "local_command")
        };
        for (JSONObject part : incoming) {
            JSONObject withTail = acpOverlapSnapshot(new JSONArray().put(confirmedACPPart()).put(confirmedACPPart().put("id", "tail")), 10, "ready");
            for (JSONObject before : new JSONObject[] {previous, withTail}) {
                JSONObject merged = NativeChatState.prepend(before, acpOverlapSnapshot(new JSONArray().put(part), 9, "ready"));
                JSONArray parts = merged.getJSONObject("transcript").getJSONArray("parts");
                assertEquals(1, parts.length());
                JSONObject actual = parts.getJSONObject(0);
                assertEquals(part.getString("text"), actual.getString("text"));
                assertEquals(part.optString("text_origin"), actual.optString("text_origin"));
                if (part.getString("text").equals("changed")) assertFalse(actual.has("phase"));
                assertFalse(NativeTurnPresentation.turn(parts, merged.getJSONArray("turns").getJSONObject(0)).allModelAnswer);
            }
        }
        JSONObject unknown = confirmedACPPart(); unknown.remove("text_origin");
        JSONObject prefix = confirmedACPPart().put("text", "confirmed");
        JSONObject merged = NativeChatState.prepend(acpOverlapSnapshot(new JSONArray().put(unknown), 10, "ready"),
                acpOverlapSnapshot(new JSONArray().put(prefix), 9, "ready"));
        JSONObject actual = merged.getJSONObject("transcript").getJSONArray("parts").getJSONObject(0);
        assertEquals(unknown.getString("text"), actual.getString("text"));
        assertFalse("已确认的短前缀不能为旧未知后缀补来源", actual.has("text_origin"));
    }

    @Test public void canonicalACPSnapshotsReplaceShorterEmptyAndRemovedParts() throws Exception {
        for (String status : new String[] {"running", "ready"}) {
            JSONObject previous = chat().put("backend", "acp:test").put("status", status);
            previous.getJSONObject("transcript").put("source", "acp-spool").put("source_id", "c");
            previous.getJSONArray("turns").getJSONObject(2).put("status", status);
            JSONObject body = previous.getJSONObject("transcript").getJSONArray("parts").getJSONObject(5);
            body.put("text", "Original longer body").put("cut", true);
            for (String replacement : new String[] {"short", ""}) {
                JSONObject next = copy(previous).put("updated_at", 11);
                JSONObject replaced = next.getJSONObject("transcript").getJSONArray("parts").getJSONObject(5);
                replaced.put("text", replacement); replaced.remove("phase"); replaced.remove("cut");
                NativeChatState.Merge merge = NativeChatState.reconcileTracked(previous, next);
                assertEquals(Set.of("t2"), merge.changedTurns);
                JSONObject actual = merge.chat.getJSONObject("transcript").getJSONArray("parts").getJSONObject(5);
                assertEquals(replacement, actual.getString("text"));
                assertFalse(actual.has("phase")); assertFalse(actual.has("cut"));
                assertSame(previous.getJSONObject("transcript").getJSONArray("parts").get(0), merge.chat.getJSONObject("transcript").getJSONArray("parts").get(0));
                assertTrue(NativeChatState.reconcileTracked(merge.chat, copy(merge.chat)).unchanged);
            }
            JSONObject cleared = copy(previous).put("updated_at", 12);
            cleared.getJSONObject("transcript").getJSONArray("parts").remove(5);
            cleared.getJSONObject("transcript").getJSONArray("parts").remove(4);
            cleared.getJSONArray("turns").getJSONObject(2).put("input_end", 4).put("part_end", 4);
            JSONObject actual = NativeChatState.reconcile(previous, cleared);
            assertEquals(4, actual.getJSONObject("transcript").getJSONArray("parts").length());
            assertEquals(4, actual.getJSONArray("turns").getJSONObject(2).getInt("part_end"));
            assertEquals("Original longer body", body.getString("text"));
        }
    }

    @Test public void historyContinuationKeepsRenderIdentityWhileSourceReplacesBodiesAndPages() throws Exception {
        JSONObject baseline = chat().put("backend", "acp:antigravity")
                .put("native_history", new JSONObject("{source_id:'native-session',status:'complete'}"));
        baseline.getJSONObject("transcript").put("source", "antigravity-native").put("source_id", "native-v1");
        JSONObject pending = copy(baseline);
        pending.getJSONObject("transcript").remove("source"); // 乐观输入只保留原生 source_id。
        pending.getJSONArray("turns").getJSONObject(2).put("id", "pending-follow").put("status", "running");
        JSONObject live = copy(baseline).put("updated_at", 11).put("history", new JSONObject("{before:'live-page',has_more:true}"));
        live.getJSONObject("transcript").put("source", "acp-spool").put("source_id", "live-batch");
        live.getJSONArray("turns").getJSONObject(2).put("id", "live-follow").put("status", "running");
        JSONObject accepted = NativeChatState.reconcile(pending, live);
        assertEquals("pending-follow", NativeChatState.renderKey(turnById(accepted, "live-follow")));
        assertSame(live.getJSONObject("transcript"), accepted.getJSONObject("transcript"));
        assertFalse(live.getJSONArray("turns").getJSONObject(2).has("render_key"));
        JSONObject nativeHistory = copy(live).put("updated_at", 12).put("history", new JSONObject("{before:'native-page',has_more:false}"));
        nativeHistory.getJSONObject("transcript").put("source", "antigravity-native").put("source_id", "native-v2");
        nativeHistory.getJSONArray("turns").getJSONObject(2).put("status", "completed");
        JSONObject settled = NativeChatState.reconcile(accepted, nativeHistory);
        assertEquals("pending-follow", NativeChatState.renderKey(turnById(settled, "live-follow")));
        assertSame(nativeHistory.getJSONObject("transcript"), settled.getJSONObject("transcript"));
        assertSame(nativeHistory.getJSONObject("history"), settled.getJSONObject("history"));
        JSONObject empty = copy(nativeHistory).put("updated_at", 13);
        empty.getJSONObject("transcript").put("source_id", "native-v3").put("parts", new JSONArray());
        empty.put("turns", new JSONArray().put(copy(empty.getJSONArray("turns").getJSONObject(2))
                .put("part_start", 0).put("input_end", 0).put("part_end", 0)));
        JSONObject replaced = NativeChatState.reconcile(settled, empty);
        assertEquals(1, replaced.getJSONArray("turns").length());
        assertEquals("pending-follow", NativeChatState.renderKey(turnById(replaced, "live-follow")));
        assertSame(empty.getJSONObject("transcript"), replaced.getJSONObject("transcript"));
    }

    @Test public void differentNativeSessionDoesNotAcknowledgePendingRenderIdentity() throws Exception {
        JSONObject previous = chat().put("backend", "acp:antigravity")
                .put("native_history", new JSONObject("{source_id:'native-old'}"));
        previous.getJSONObject("transcript").put("source", "antigravity-native").put("source_id", "native-v1");
        previous.getJSONArray("turns").getJSONObject(2).put("id", "pending-follow");
        JSONObject next = copy(previous).put("updated_at", 11).put("native_history", new JSONObject("{source_id:'native-other'}"));
        next.getJSONObject("transcript").put("source", "acp-spool").put("source_id", "live-batch");
        next.getJSONArray("turns").getJSONObject(2).put("id", "foreign-turn");
        assertSame(next, NativeChatState.reconcile(previous, next));
        assertFalse(turnById(next, "foreign-turn").has("render_key"));
    }

    @Test public void antigravityLiveBatchIsSingleCopyUntilNativeSourceReplacesEveryRowAndRejectsStaleReplies() throws Exception {
        JSONObject baseline = chat().put("backend", "acp:antigravity");
        baseline.getJSONObject("transcript").put("source", "antigravity-native").put("source_id", "native-baseline");
        JSONObject live = copy(baseline).put("updated_at", 11).put("status", "running")
                .put("history", new JSONObject("{before:'live-page',has_more:true}"));
        live.getJSONObject("transcript").put("source", "acp-spool").put("source_id", "live-batch");
        live.getJSONArray("turns").getJSONObject(2).put("id", "live-turn").put("status", "running").put("user_id", "alice");
        live.getJSONObject("transcript").getJSONArray("parts").getJSONObject(4).put("user_id", "alice");
        live.getJSONObject("transcript").getJSONArray("parts").getJSONObject(5).put("id", "live-message").put("text", "Long streamed answer");
        JSONObject current = NativeChatState.event(baseline, "snapshot", live);
        JSONObject progress = copy(live).put("updated_at", 12);
        progress.getJSONObject("transcript").getJSONArray("parts").getJSONObject(5).put("text", "short");
        JSONObject turnEvent = copy(progress).put("turn", progress.getJSONArray("turns").getJSONObject(2));
        current = NativeChatState.event(current, "turn", turnEvent);
        assertEquals("live-batch", current.getJSONObject("transcript").getString("source_id"));
        assertEquals(3, current.getJSONArray("turns").length());
        assertEquals(6, current.getJSONObject("transcript").getJSONArray("parts").length());
        assertEquals("live-turn", current.getJSONArray("turns").getJSONObject(2).getString("id"));
        assertEquals("short", current.getJSONObject("transcript").getJSONArray("parts").getJSONObject(5).getString("text"));
        assertTrue("Replayed live snapshots do not duplicate rows or parts", NativeChatState.eventTracked(current, "snapshot", copy(progress)).unchanged);

        JSONObject oldPage = copy(live).put("updated_at", 10).put("history", new JSONObject("{has_more:false}"));
        oldPage.put("turns", new JSONArray().put(copy(baseline.getJSONArray("turns").getJSONObject(0)).put("id", "older-spool")));
        oldPage.getJSONObject("transcript").put("parts", new JSONArray()
                .put(baseline.getJSONObject("transcript").getJSONArray("parts").get(0))
                .put(baseline.getJSONObject("transcript").getJSONArray("parts").get(1)));
        current = NativeChatState.prepend(current, oldPage);
        assertEquals(4, current.getJSONArray("turns").length());
        assertEquals("older-spool", current.getJSONArray("turns").getJSONObject(0).getString("id"));
        JSONObject nativeHistory = copy(baseline).put("updated_at", 13)
                .put("history", new JSONObject("{before:'native-page',has_more:true}"));
        nativeHistory.getJSONObject("transcript").put("source_id", "native-complete");
        nativeHistory.getJSONArray("turns").getJSONObject(2).put("id", "native-after");
        nativeHistory.getJSONObject("transcript").getJSONArray("parts").getJSONObject(5).put("text", "Native final answer");
        NativeChatState.Merge takeover = NativeChatState.eventTracked(current, "snapshot", nativeHistory);
        assertSame("The new source replaces live content, loaded pages and cursor together", nativeHistory, takeover.chat);
        assertNull("Source replacement must rebind even unchanged native rows", takeover.changedTurns);
        assertTrue(takeover.reordered); assertFalse(takeover.unchanged);
        current = takeover.chat;
        assertEquals(3, current.getJSONArray("turns").length());
        assertEquals("native-after", current.getJSONArray("turns").getJSONObject(2).getString("id"));
        assertNotEquals("Unmapped native actors do not inherit the live operator", "alice", current.getJSONArray("turns").getJSONObject(2).optString("user_id"));
        assertNotEquals("alice", current.getJSONObject("transcript").getJSONArray("parts").getJSONObject(4).optString("user_id"));
        for (JSONObject stale : new JSONObject[] {baseline, live, progress}) {
            NativeChatState.Merge ignored = NativeChatState.eventTracked(current, "snapshot", stale);
            assertSame(current, ignored.chat); assertTrue(ignored.unchanged); assertTrue(ignored.changedTurns.isEmpty());
        }
        assertSame(current, NativeChatState.event(current, "turn", turnEvent));
        for (int revision : new int[] {10, 14}) {
            NativeChatState.Merge ignored = NativeChatState.prependTracked(current, copy(oldPage).put("updated_at", revision));
            assertSame("Retired source pages are rejected regardless of revision", current, ignored.chat);
            assertTrue(ignored.unchanged); assertTrue(ignored.changedTurns.isEmpty());
        }
    }

    @Test public void nativeRunningHistoryStillRetainsLongerPartialText() throws Exception {
        for (String source : new String[] {"codex-native", "claude-native", "antigravity-native"}) {
            JSONObject previous = chat().put("backend", source.startsWith("antigravity") ? "acp:antigravity" : source.split("-")[0]);
            previous.getJSONObject("transcript").put("source", source);
            previous.getJSONArray("turns").getJSONObject(2).put("status", "running");
            JSONObject next = copy(previous).put("updated_at", 11);
            next.getJSONObject("transcript").getJSONArray("parts").getJSONObject(5).put("text", "");
            assertEquals("Answer 2", NativeChatState.reconcile(previous, next).getJSONObject("transcript").getJSONArray("parts").getJSONObject(5).getString("text"));
        }
    }

    @Test public void acpBackgroundReadyTurnsDoNotHideTheForegroundRunningTurn() throws Exception {
        JSONObject previous = chat().put("backend", "acp:test").put("status", "running");
        previous.getJSONObject("transcript").put("source", "acp-spool");
        previous.getJSONArray("turns").getJSONObject(2).put("status", "running");
        JSONObject next = copy(previous).put("updated_at", 11).put("status", "ready");
        JSONObject background = new JSONObject("{id:'background-generation',status:'ready',part_start:6,input_end:6,part_end:7}");
        next.getJSONArray("turns").put(background);
        next.getJSONObject("transcript").getJSONArray("parts").put(part("assistant", "Background notice"));
        assertEquals("t2", NativeChatState.runningTurn(next).getString("id"));
        for (String kind : new String[] {"snapshot", "turn"}) {
            JSONObject event = copy(next).put("turn", background);
            JSONObject merged = NativeChatState.event(previous, kind, event);
            assertEquals("running", merged.getString("status"));
            assertEquals("t2", NativeChatState.runningTurn(merged).getString("id"));
            assertEquals("background-generation", merged.getJSONArray("turns").getJSONObject(3).getString("id"));
            JSONObject finished = copy(merged).put("updated_at", 12).put("status", "ready");
            finished.getJSONArray("turns").getJSONObject(2).put("status", "stopped");
            assertNull(NativeChatState.runningTurn(NativeChatState.reconcile(merged, finished)));
        }
        // 原生历史继续保留有意不同的末尾 turn 停止规则。
        for (String backend : new String[] {"codex", "claude"}) {
            JSONObject nativeChat = copy(next).put("backend", backend).put("status", "running");
            assertNull(NativeChatState.runningTurn(nativeChat));
            nativeChat.put("status", "stopped"); assertNull(NativeChatState.runningTurn(nativeChat));
        }
    }

    @Test public void prependedPagesAndMetadataReportTheirScope() throws Exception {
        JSONObject chat = chat();
        JSONArray turns = new JSONArray(), parts = new JSONArray();
        for (int i = 0; i < 2; i++) {
            parts.put(part("user", "Older prompt " + i)); parts.put(part("assistant", "Older answer " + i));
            turns.put(new JSONObject().put("id", "o" + i).put("status", "completed").put("part_start", i * 2).put("input_end", i * 2 + 1).put("part_end", i * 2 + 2));
        }
        JSONObject page = new JSONObject().put("id", "c").put("turns", turns).put("transcript", new JSONObject().put("parts", parts)).put("history", new JSONObject().put("has_more", false));
        NativeChatState.Merge merge = NativeChatState.prependTracked(chat, page);
        assertEquals(Set.of("o0", "o1"), merge.changedTurns); assertTrue(merge.reordered); assertFalse(merge.unchanged);
        assertEquals(5, merge.chat.getJSONArray("turns").length());
        assertEquals("t0", merge.chat.getJSONArray("turns").getJSONObject(2).getString("id"));
        assertSame(chat.getJSONObject("transcript").getJSONArray("parts").get(0), merge.chat.getJSONObject("transcript").getJSONArray("parts").get(4));
        NativeChatState.Merge titled = NativeChatState.eventTracked(chat, "metadata", new JSONObject().put("id", "c").put("updated_at", 10).put("title", "Renamed"));
        assertTrue(titled.changedTurns.isEmpty()); assertFalse(titled.unchanged); assertEquals("Renamed", titled.chat.getString("title"));
        NativeChatState.Merge identical = NativeChatState.eventTracked(chat, "metadata", new JSONObject().put("id", "c").put("updated_at", 10).put("title", "T"));
        assertTrue("Identical metadata is unchanged", identical.unchanged); assertTrue(identical.changedTurns.isEmpty());
        assertEquals(chat.toString(), NativeChatState.event(chat, "metadata", new JSONObject().put("id", "c").put("updated_at", 10).put("title", "T")).toString());
    }
}
