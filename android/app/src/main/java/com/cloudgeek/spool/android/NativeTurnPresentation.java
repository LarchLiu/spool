package com.cloudgeek.spool.android;

import java.util.ArrayList;
import java.util.Collections;
import java.util.IdentityHashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.json.JSONArray;
import org.json.JSONObject;

/** One turn's chronological presentation, shared by both transcript renderers. */
final class NativeTurnPresentation {
    final JSONObject turn;
    // Turn-local indices stay valid when earlier history is prepended.
    final JSONArray parts;
    final int inputEnd;
    final String input, answer, error;
    final long inputTimestamp;
    final JSONArray attachments, actions;
    final JSONObject approval;
    final boolean running, answered, hasFinalAnswer, allModelAnswer, workRecovery;

    static String recoverySource(NativeUi ui, JSONObject turn) {
        return turn.optString("actor_kind").equals("work_recovery") ? ui.t("work.autoRecovery.actor") : "";
    }
    final List<JSONObject> process, tasks, answerParts;

    private NativeTurnPresentation(JSONArray parts, int inputEnd, JSONObject turn) {
        this.turn = turn; this.parts = parts; this.inputEnd = inputEnd;
        workRecovery = turn.optString("actor_kind").equals("work_recovery");
        input = NativeUserRow.text(parts, 0, inputEnd);
        inputTimestamp = NativeUserRow.timestamp(parts, 0, inputEnd, turn.optLong("started_at"));
        attachments = array(turn, "attachments"); actions = array(turn, "actions");
        approval = turn.optJSONObject("pending_approval");
        error = turn.optString("status").equals("stopped") ? "" : turn.optString("error");
        running = turn.optString("status").equals("running");
        int lastUser = inputEnd - 1, lastActivity = inputEnd - 1;
        for (int i = inputEnd; i < parts.length(); i++) {
            JSONObject part = parts.optJSONObject(i);
            if (part == null) continue;
            if (part.optString("role").equals("user") || part.optString("role").equals("system") && part.optString("kind").equals("continuation")) lastUser = i;
            // 宿主结束后追加的交回事项不能截断未标 phase 的模型答复。
            if (activity(part) && !part.optString("kind").equals("work_acceptance") && !part.optString("kind").equals("work_progress") && !task(part)) lastActivity = i;
        }
        List<JSONObject> finals = new ArrayList<>();
        Set<String> messages = new java.util.HashSet<>();
        for (int i = lastUser + 1; i < parts.length(); i++) {
            JSONObject part = parts.optJSONObject(i);
            if (part != null && answerText(part) && part.optString("phase").equals("final_answer")) {
                finals.add(part); if (!part.optString("id").isEmpty()) messages.add(part.optString("id"));
            }
        }
        if (!finals.isEmpty()) {
            finals.clear();
            // 同一消息尚未补 phase 的片段与空白换行必须一起解析，不能只审查其中一片。
            for (int i = lastUser + 1; i < parts.length(); i++) {
                JSONObject part = parts.optJSONObject(i);
                if (part != null && answerText(part) && (part.optString("phase").equals("final_answer")
                        || part.optString("phase").isEmpty() && messages.contains(part.optString("id")))) finals.add(part);
            }
        } else for (int i = Math.max(lastUser, lastActivity) + 1; i < parts.length(); i++) {
            JSONObject part = parts.optJSONObject(i);
            if (part != null && answerText(part) && part.optString("phase").isEmpty()
                    && (!running || part.optString("text_origin").equals("model"))) finals.add(part);
        }
        if (finals.stream().noneMatch(NativeTurnPresentation::text)) finals.clear();
        answerParts = Collections.unmodifiableList(finals);
        allModelAnswer = !finals.isEmpty() && finals.stream().allMatch(part -> part.optString("text_origin").equals("model") && !part.optBoolean("cut"));
        answered = !finals.isEmpty();
        // 流式正文不等于最终回复；只有显式最终回复才能提前收起工具过程。
        hasFinalAnswer = finals.stream().anyMatch(part -> part.optString("phase").equals("final_answer"));
        Set<JSONObject> answers = Collections.newSetFromMap(new IdentityHashMap<>());
        answers.addAll(finals);
        List<JSONObject> activity = new ArrayList<>();
        List<JSONObject> liveTasks = new ArrayList<>();
        for (int i = inputEnd; i < parts.length(); i++) {
            JSONObject part = parts.optJSONObject(i);
            if (part == null || answers.contains(part)) continue;
            if (running && task(part)) liveTasks.add(part);
            else activity.add(part);
        }
        process = Collections.unmodifiableList(activity);
        tasks = Collections.unmodifiableList(liveTasks);
        StringBuilder result = new StringBuilder(); String previous = "";
        for (JSONObject part : finals) {
            String id = part.optString("id");
            if (result.length() > 0 && (id.isEmpty() || !id.equals(previous))) result.append("\n\n");
            result.append(part.optString("text")); previous = id;
        }
        answer = result.toString();
    }

    static NativeTurnPresentation turn(JSONArray all, JSONObject turn) {
        JSONArray parts = slice(all, turn.optInt("part_start"), turn.optInt("part_end", all.length()));
        return new NativeTurnPresentation(parts, NativeTurnExchange.split(parts, 0, parts.length()).get(0).inputEnd, turn);
    }

    /** Compatibility for callers that already supply only the response range. */
    static NativeTurnPresentation response(JSONArray parts, int start, int end, JSONObject turn) {
        return new NativeTurnPresentation(slice(parts, start, end), 0, turn);
    }

    private static JSONArray slice(JSONArray all, int start, int end) {
        JSONArray result = new JSONArray();
        for (int i = Math.max(0, start); i < Math.min(all.length(), end); i++) result.put(all.opt(i));
        return result;
    }
    private static JSONArray array(JSONObject value, String key) {
        JSONArray result = value.optJSONArray(key); return result == null ? new JSONArray() : result;
    }
    private static boolean answerText(JSONObject part) {
        return part.optString("role").equals("assistant") && part.optString("kind").equals("text");
    }
    private static boolean text(JSONObject part) {
        return answerText(part) && !part.optString("text").trim().isEmpty();
    }
    private static boolean activity(JSONObject part) {
        String kind = part.optString("kind");
        return !part.optString("role").equals("user") && (kind.equals("thinking") || kind.equals("tool_use") || kind.equals("tool_result") || kind.equals("continuation") || kind.equals("work_acceptance") || kind.equals("work_progress"));
    }
    private static boolean task(JSONObject part) {
        JSONObject tool = part.optJSONObject("tool");
        return tool != null && tool.optString("kind").equals("task");
    }

    static final class Cache {
        private String scope = "";
        private Map<String, NativeTurnPresentation> current = new LinkedHashMap<>();
        long builds;
        Map<String, NativeTurnPresentation> update(String scope, JSONObject page, Set<String> changed) {
            if (!this.scope.equals(scope)) { clear(); this.scope = scope; }
            Map<String, NativeTurnPresentation> next = new LinkedHashMap<>();
            if (page != null) {
                JSONArray turns = array(page, "turns"), parts = page.optJSONObject("transcript") == null
                        ? new JSONArray() : array(page.optJSONObject("transcript"), "parts");
                Map<String, Integer> occurrences = new LinkedHashMap<>();
                for (int i = 0; i < turns.length(); i++) {
                    JSONObject turn = turns.optJSONObject(i); if (turn == null) continue;
                    String id = turn.optString("id");
                    String renderKey = NativeChatState.renderKey(turn);
                    String key = new JSONArray().put(renderKey.isEmpty() ? "index" : "turn").put(renderKey.isEmpty() ? i : renderKey)
                            .put(occurrences.merge(renderKey, 1, Integer::sum)).toString();
                    NativeTurnPresentation value = current.get(key);
                    if (value == null || changed == null || id.isEmpty() || changed.contains(id)) { value = turn(parts, turn); builds++; }
                    next.put(key, value);
                }
            }
            current = next; return Collections.unmodifiableMap(current);
        }
        void clear() { current.clear(); scope = ""; }
    }
}
