package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.annotation.Config;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
public class NativeTurnPresentationTest {
    private JSONObject part(String role, String text) throws Exception {
        return new JSONObject().put("role", role).put("kind", "text").put("text", text);
    }
    private JSONObject turn(String id, int start, int end) throws Exception {
        return new JSONObject().put("id", id).put("part_start", start).put("part_end", end).put("status", "completed");
    }
    private JSONObject page(JSONArray parts, JSONArray turns) throws Exception {
        return new JSONObject().put("transcript", new JSONObject().put("parts", parts)).put("turns", turns);
    }

    @Test public void automaticRecoveryActorIsExplicitAndDoesNotChangeTheModelAnswer() throws Exception {
        for (String[] labels : new String[][] {{"en", "Work-authorized automatic recovery"}, {"zh-CN", "工作授权自动恢复"}, {"ja", "作業の許可に基づく自動復旧"}}) {
            NativeUi ui = new NativeUi(org.robolectric.RuntimeEnvironment.getApplication(), false, labels[0]);
            JSONArray parts = new JSONArray().put(part("user", "Host recovery prompt")).put(part("assistant", "Verified answer").put("phase", "final_answer"));
            JSONObject turn = turn("recovery", 0, parts.length()).put("actor_kind", "work_recovery").put("user_id", "real-authorizer");
            NativeTurnPresentation value = NativeTurnPresentation.turn(parts, turn); assertTrue(value.workRecovery); assertEquals("Verified answer", value.answer); assertEquals(labels[1], NativeTurnPresentation.recoverySource(ui, turn));
            for (String kind : new String[] {"user", "bot", "work_recovery_unknown"}) { turn.put("actor_kind", kind); assertFalse(NativeTurnPresentation.turn(parts, turn).workRecovery); assertEquals("", NativeTurnPresentation.recoverySource(ui, turn)); }
        }
    }

    @Test public void partialAnswersKeepWorkingUntilTheTurnActuallyFinishes() throws Exception {
        NativeUi ui = new NativeUi(org.robolectric.RuntimeEnvironment.getApplication(), false, true);
        JSONObject turn = new JSONObject().put("status", "running").put("started_at", 1000);
        for (boolean answered : new boolean[] {false, true}) {
            assertEquals(ui.t("Working for {seconds}s", "seconds", 5),
                    NativeTurn.summary(ui, turn, answered, 6000).toString());
            assertEquals(ui.t("Working for {minutes}m {seconds}s", "minutes", 1, "seconds", 1),
                    NativeTurn.summary(ui, turn, answered, 62000).toString());
        }
        turn.put("compacting", true);
        assertEquals(ui.t("Compacting context…"), NativeTurn.summary(ui, turn, true, 62000).toString());
        turn.put("compacting", false).put("status", "completed").put("finished_at", 6000);
        assertEquals(ui.t("Worked for {seconds}s", "seconds", 5), NativeTurn.summary(ui, turn, true, 62000).toString());
        turn.put("status", "stopped");
        assertEquals(ui.t("Stopped"), NativeTurn.summary(ui, turn, true, 62000).toString());
    }

    @Test public void antigravityTurnSummaryResolvesChoiceNamesAndFallsBackCleanly() throws Exception {
        NativeUi ui = new NativeUi(org.robolectric.RuntimeEnvironment.getApplication(), false, true);
        JSONArray configOptions = new JSONArray("["
                + "{id:'model',name:'Model',type:'select',current_value:'MODEL_PLACEHOLDER_M37',options:[{value:'MODEL_PLACEHOLDER_M37',name:'Gemini Helium'}]},"
                + "{id:'thought_level',name:'Thinking',category:'other',type:'select',current_value:'THOUGHT_HIGH',options:[{value:'THOUGHT_HIGH',name:'Deep think'}]}"
                + "]");
        JSONObject turn = new JSONObject()
                .put("backend", "acp:antigravity")
                .put("status", "completed")
                .put("started_at", 1000)
                .put("finished_at", 6000)
                .put("model", "MODEL_PLACEHOLDER_M37")
                .put("reasoning_effort", "THOUGHT_HIGH");
        assertEquals("已工作 5 秒 · Antigravity · Gemini Helium · Deep think",
                NativeTurn.summary(ui, turn, configOptions, true, 6000).toString());
        turn.put("reasoning_effort", "high");
        assertEquals("已工作 5 秒 · Antigravity · Gemini Helium · 高",
                NativeTurn.summary(ui, turn, configOptions, true, 6000).toString());
        turn.put("model", "gemini-helium");
        assertEquals("已工作 5 秒 · Antigravity · gemini-helium · 高",
                NativeTurn.summary(ui, turn, null, true, 6000).toString());
    }

    @Test public void systemContinuationIsAnActivityAndSeparatesFinalAnswers() throws Exception {
        JSONObject system = new JSONObject().put("role", "system").put("kind", "continuation")
                .put("text", "System: delegated tasks finished; continuing the assignment");
        JSONArray parts = new JSONArray().put(part("user", "Original assignment"))
                .put(part("assistant", "Waiting for child").put("phase", "final_answer"))
                .put(system).put(part("assistant", "Verified final result").put("phase", "final_answer"));
        NativeTurnPresentation value = NativeTurnPresentation.turn(parts, turn("one", 0, parts.length()));
        assertEquals("Original assignment", value.input);
        assertEquals("Verified final result", value.answer);
        assertEquals(2, value.process.size());
        NativeUi ui = new NativeUi(org.robolectric.RuntimeEnvironment.getApplication(), false, true);
        List<NativeActivityModel.Activity> activities = NativeActivityModel.fromParts(ui, value.process, "codex");
        assertEquals("message", activities.get(0).kind);
        assertEquals("other", activities.get(1).kind);
        assertTrue(activities.get(1).noDetails);
        assertEquals("系统：委派任务已完成，继续处理原任务", activities.get(1).label);
        assertEquals("", activities.get(1).detail);
        List<NativeActivityModel.Group> groups = NativeActivityModel.groups(ui, activities);
        assertEquals("系统：委派任务已完成，继续处理原任务", groups.get(1).label);
        assertFalse(groups.get(1).compound);
    }

    @Test public void pendingAcceptanceIsAHostActivityNotAnAnswerOrUserInput() throws Exception {
        JSONObject system = new JSONObject().put("role", "system").put("kind", "work_acceptance").put("text", "Host handoff");
        for (String phase : new String[] {"final_answer", ""}) {
            JSONArray parts = new JSONArray().put(part("user", "Original assignment"))
                    .put(part("assistant", "Parent finished").put("phase", phase)).put(system);
            NativeTurnPresentation value = NativeTurnPresentation.turn(parts, turn("one", 0, parts.length()));
            assertEquals("Original assignment", value.input); assertEquals("Parent finished", value.answer); assertEquals(1, value.process.size());
            NativeUi ui = new NativeUi(org.robolectric.RuntimeEnvironment.getApplication(), false, true);
            List<NativeActivityModel.Activity> activities = NativeActivityModel.fromParts(ui, value.process, "codex");
            assertEquals(1, activities.size()); assertEquals("other", activities.get(0).kind);
            assertEquals(ui.t("Pending acceptance"), activities.get(0).label);
            assertEquals(ui.t("The turn ended without completing acceptance. You can take over here; no execution was restarted."), activities.get(0).detail);
        }
    }

    @Test public void workProgressNoticeStaysVisibleAndKeepsTheModelAnswer() throws Exception {
        String text = "Work still has no substantive progress after the replanning reminder. This turn is handing the unfinished work back to the user. No healthy Worker was stopped and no work or Thread was automatically closed.";
        JSONObject system = new JSONObject().put("role", "system").put("kind", "work_progress").put("text", text);
        for (String phase : new String[] {"final_answer", ""}) {
            JSONArray parts = new JSONArray().put(part("user", "Original assignment"))
                    .put(part("assistant", "Parent finished").put("phase", phase)).put(system);
            NativeTurnPresentation value = NativeTurnPresentation.turn(parts, turn("one", 0, parts.length()));
            assertEquals("Parent finished", value.answer);
            NativeUi ui = new NativeUi(org.robolectric.RuntimeEnvironment.getApplication(), false, true);
            List<NativeActivityModel.Activity> activities = NativeActivityModel.fromParts(ui, value.process, "codex");
            assertEquals(1, activities.size());
            assertEquals(ui.t("work.overview"), activities.get(0).label);
            assertEquals(ui.t(text), activities.get(0).detail);
        }
    }

    @Test public void unchangedTurnsReuseTheirPresentationWithoutReadingTheirParts() throws Exception {
        class CountedParts extends JSONArray {
            int reads;
            @Override public Object opt(int index) { reads++; return super.opt(index); }
        }
        CountedParts parts = new CountedParts(); JSONArray turns = new JSONArray();
        for (int i = 0; i < 500; i++) {
            parts.put(part("user", "Question " + i)).put(part("assistant", "Answer " + i));
            turns.put(turn("turn-" + i, 2 * i, 2 * i + 2));
        }
        JSONObject page = page(parts, turns); NativeTurnPresentation.Cache cache = new NativeTurnPresentation.Cache();
        List<NativeTurnPresentation> before = new ArrayList<>(cache.update("chat", page, null).values());
        assertEquals(500, cache.builds); parts.reads = 0;
        parts.getJSONObject(999).put("text", "Updated answer"); parts.reads = 0;
        List<NativeTurnPresentation> after = new ArrayList<>(cache.update("chat", page, Set.of("turn-499")).values());
        assertEquals(501, cache.builds); assertEquals("Only the changed turn's local range is read", 2, parts.reads);
        for (int i = 0; i < 499; i++) assertSame(before.get(i), after.get(i));
        assertEquals("Updated answer", after.get(499).answer);
        cache.update("chat", page, Set.of()); assertEquals(501, cache.builds); assertEquals(2, parts.reads);
    }

    @Test public void prependedHistoryKeepsCachedInputsAndFilesInTurnLocalCoordinates() throws Exception {
        JSONArray recentParts = new JSONArray().put(part("user", "Recent question"))
                .put(new JSONObject("{role:'user',kind:'context',name:'recent.txt',file_path:'/recent.txt'}"))
                .put(part("assistant", "Recent answer"));
        NativeTurnPresentation.Cache cache = new NativeTurnPresentation.Cache();
        NativeTurnPresentation recent = cache.update("chat", page(recentParts, new JSONArray().put(turn("recent", 0, 3))), null).values().iterator().next();
        JSONArray all = new JSONArray().put(part("user", "Older")).put(part("assistant", "Old answer"));
        for (int i = 0; i < recentParts.length(); i++) all.put(recentParts.get(i));
        List<NativeTurnPresentation> values = new ArrayList<>(cache.update("chat", page(all,
                new JSONArray().put(turn("older", 0, 2)).put(turn("recent", 2, 5))), Set.of("older")).values());
        assertSame(recent, values.get(1)); assertEquals(2, recent.inputEnd);
        assertEquals("recent.txt", recent.parts.getJSONObject(1).getString("name")); assertEquals("Recent answer", recent.answer);
        assertEquals(2, cache.builds);
    }

    @Test public void steeringInputsEarlierAnswersActionsAndStatusShareOneChronology() throws Exception {
        JSONArray parts = new JSONArray().put(part("user", "Initial").put("timestamp", 1000))
                .put(part("assistant", "Earlier answer").put("phase", "final_answer"))
                .put(part("user", "Steer").put("timestamp", 2000))
                .put(new JSONObject("{role:'user',kind:'context',name:'notes.txt'}"))
                .put(new JSONObject("{role:'assistant',kind:'tool_use',name:'read_file'}"))
                .put(part("assistant", "Final ").put("phase", "final_answer").put("id", "answer"))
                .put(part("assistant", "answer.").put("phase", "final_answer").put("id", "answer"))
                .put(part("assistant", "Another paragraph.").put("phase", "final_answer").put("id", "next"));
        JSONObject turn = turn("turn", 0, parts.length()).put("started_at", 500).put("status", "running")
                .put("actions", new JSONArray("[{kind:'stop'}]")).put("attachments", new JSONArray("[{name:'initial.txt'}]"))
                .put("pending_approval", new JSONObject("{id:'approval'}")).put("error", "Failure");
        NativeTurnPresentation value = NativeTurnPresentation.turn(parts, turn);
        assertEquals("Initial", value.input); assertEquals(1000, value.inputTimestamp); assertEquals(1, value.inputEnd);
        assertEquals(4, value.process.size()); assertEquals("Earlier answer", value.process.get(0).getString("text"));
        assertEquals("Steer", value.process.get(1).getString("text")); assertEquals("notes.txt", value.process.get(2).getString("name"));
        assertEquals("Final answer.\n\nAnother paragraph.", value.answer); assertTrue(value.running); assertTrue(value.answered);
        assertSame(turn.getJSONArray("actions"), value.actions); assertSame(turn.getJSONObject("pending_approval"), value.approval);
        assertEquals("Failure", value.error); assertEquals("initial.txt", value.attachments.getJSONObject(0).getString("name"));
        turn.put("status", "stopped"); assertEquals("", NativeTurnPresentation.turn(parts, turn).error);
    }

    @Test public void streamedModelProgressIsNotAnExplicitFinalAnswer() throws Exception {
        JSONArray parts = new JSONArray().put(part("user", "Question"))
                .put(new JSONObject("{role:'assistant',kind:'tool_use',id:'first',name:'read_file'}"))
                .put(part("assistant", "Still checking").put("id", "progress").put("text_origin", "model"));
        JSONObject turn = turn("turn", 0, parts.length()).put("status", "running");
        NativeTurnPresentation value = NativeTurnPresentation.turn(parts, turn);
        assertEquals("Still checking", value.answer); assertTrue(value.answered); assertTrue(value.allModelAnswer);
        assertFalse(value.hasFinalAnswer); assertEquals(1, value.process.size());
        parts.put(new JSONObject("{role:'assistant',kind:'tool_use',id:'next',name:'read_file'}"));
        turn.put("part_end", parts.length()); value = NativeTurnPresentation.turn(parts, turn);
        assertEquals("", value.answer); assertFalse(value.hasFinalAnswer); assertEquals(3, value.process.size());
        parts.put(part("assistant", "Done").put("phase", "final_answer"));
        turn.put("part_end", parts.length()); value = NativeTurnPresentation.turn(parts, turn);
        assertEquals("Done", value.answer); assertTrue(value.hasFinalAnswer);
        parts.put(part("user", "Next request")); turn.put("part_end", parts.length());
        assertFalse("Earlier final answers do not close the new process", NativeTurnPresentation.turn(parts, turn).hasFinalAnswer);
        JSONArray chunks = new JSONArray().put(part("assistant", " \n").put("phase", "final_answer").put("id", "answer"));
        assertFalse(NativeTurnPresentation.response(chunks, 0, chunks.length(), turn).hasFinalAnswer);
        chunks.put(part("assistant", "Done").put("id", "answer"));
        assertTrue("Unphased chunks from the same final message belong to its answer",
                NativeTurnPresentation.response(chunks, 0, chunks.length(), turn).hasFinalAnswer);
    }

    @Test public void unphasedOutputBecomesAnAnswerOnlyAfterActivityCompletes() throws Exception {
        JSONArray parts = new JSONArray().put(part("user", "Question")).put(part("assistant", "Progress"))
                .put(new JSONObject("{role:'assistant',kind:'tool_use'}")).put(part("assistant", "Result"));
        JSONObject turn = turn("turn", 0, parts.length()).put("status", "running");
        NativeTurnPresentation running = NativeTurnPresentation.turn(parts, turn);
        assertFalse(running.answered); assertEquals(3, running.process.size());
        turn.put("status", "completed"); NativeTurnPresentation completed = NativeTurnPresentation.turn(parts, turn);
        assertEquals("Result", completed.answer); assertEquals(2, completed.process.size());
        parts.put(part("user", "One more request")); turn.put("part_end", parts.length());
        assertFalse(NativeTurnPresentation.turn(parts, turn).answered);
    }

    @Test public void lateSubagentsKeepUnphasedAnswersAndReturnToCompletedProcess() throws Exception {
        JSONObject task = new JSONObject("{role:'assistant',kind:'tool_use',name:'Inspect parser',tool:{kind:'task',status:'running'}}");
        JSONArray parts = new JSONArray().put(part("user", "Question")).put(part("assistant", "Main report")).put(task);
        JSONObject turn = turn("turn", 0, parts.length()).put("status", "running");
        NativeTurnPresentation live = NativeTurnPresentation.turn(parts, turn);
        assertFalse(live.answered);
        assertEquals(1, live.tasks.size()); assertSame(task, live.tasks.get(0));
        assertEquals(1, live.process.size()); assertEquals("Main report", live.process.get(0).getString("text"));
        turn.put("status", "completed"); task.getJSONObject("tool").put("status", "completed");
        NativeTurnPresentation completed = NativeTurnPresentation.turn(parts, turn);
        assertEquals("Main report", completed.answer); assertTrue(completed.tasks.isEmpty());
        assertEquals(1, completed.process.size()); assertSame(task, completed.process.get(0));
        parts.put(new JSONObject("{role:'assistant',kind:'tool_use',name:'Read'}")); turn.put("part_end", parts.length());
        assertFalse("An ordinary tool still separates progress from the final answer", NativeTurnPresentation.turn(parts, turn).answered);
    }

    @Test public void duplicateIdsRetirementAndSessionChangesDoNotAliasCachedPresentations() throws Exception {
        JSONArray parts = new JSONArray().put(part("assistant", "One")).put(part("assistant", "Two"));
        JSONObject page = page(parts, new JSONArray().put(turn("same", 0, 1)).put(turn("same", 1, 2)));
        NativeTurnPresentation.Cache cache = new NativeTurnPresentation.Cache();
        Map<String, NativeTurnPresentation> before = cache.update("session-a", page, null);
        assertEquals(2, before.size());
        assertEquals(List.of("One", "Two"), before.values().stream().map(v -> v.answer).collect(java.util.stream.Collectors.toList()));
        NativeTurnPresentation first = before.values().iterator().next();
        page.getJSONArray("turns").remove(1);
        assertEquals(1, cache.update("session-a", page, Set.of()).size());
        assertNotSame(first, cache.update("session-b", page, Set.of()).values().iterator().next());
        assertTrue(cache.update("session-b", null, Set.of()).isEmpty());
    }
}
