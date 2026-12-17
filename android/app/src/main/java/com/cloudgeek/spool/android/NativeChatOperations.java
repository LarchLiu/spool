package com.cloudgeek.spool.android;

import org.json.JSONArray;
import org.json.JSONObject;

/** Reply-footer fork semantics shared across agent backends. */
final class NativeChatOperations {
    static boolean canFork(JSONObject chat, boolean canCreate) { return canFork(chat, null, canCreate); }
    static boolean canFork(JSONObject chat, JSONObject agent, boolean canCreate) {
        return chat != null && !chat.optBoolean("archived") && !unboundDSH(chat) && canCreate && !chat.optBoolean("automation_chat") && chat.optString("project_plugin").isEmpty()
                && NativeChatState.canEdit(chat) && NativeAgentPresentation.control(chat, agent, "fork");
    }
    static boolean canRename(JSONObject chat) { return canRename(chat, null); }
    static boolean canRename(JSONObject chat, JSONObject agent) {
        return chat != null && !chat.optBoolean("local_session") && !"local".equals(chat.optString("origin_kind"))
                && !chat.optBoolean("automation_chat") && chat.optString("project_plugin").isEmpty()
                && NativeChatState.canEdit(chat) && NativeAgentPresentation.control(chat, agent, "rename");
    }

    static String forkMode(JSONObject chat, JSONObject turn) {
        if (chat == null || turn == null || chat.optBoolean("archived") || unboundDSH(chat) || chat.optBoolean("automation_chat") || "running".equals(turn.optString("status"))) return "";
        if (NativeAgentPresentation.supportsAgentConfig(chat.optString("backend"))) {
            if (!chat.optString("project_plugin").isEmpty() || !NativeAgentPresentation.control(chat, "fork")) return "";
            String mode = turn.optString("fork_mode");
            return mode.equals("reply") || mode.equals("session") ? mode : "";
        }
        String nativeID = turn.optString("native_turn_id");
        return NativeAgentPresentation.control(chat, "fork") && !nativeID.isEmpty() && !nativeID.startsWith("record-") ? "reply" : "";
    }

    static JSONObject forkRequest(JSONObject chat, JSONObject turn) {
        JSONObject body = NativeChatState.put(new JSONObject(), "backend", chat.optString("backend"));
        if (NativeAgentPresentation.supportsAgentConfig(chat.optString("backend"))) {
            if ("reply".equals(forkMode(chat, turn))) NativeChatState.put(body, "turn_id", turn.optString("id"));
        } else {
            NativeChatState.put(body, "model", chat.optString("model"));
            NativeChatState.put(body, "reasoning_effort", chat.optString("reasoning_effort"));
            NativeChatState.put(body, "turn_id", turn.optString("id"));
        }
        return body;
    }

    static boolean unboundDSH(JSONObject chat) {
        return chat != null && "deepseek-harness".equals(chat.optString("backend"))
                && (chat.optBoolean("local_session") || "local".equals(chat.optString("origin_kind")));
    }
    static boolean canArchive(JSONObject chat, JSONObject agent) {
        return chat != null && !chat.optBoolean("archived") && !unboundDSH(chat)
                && NativeChatState.canEdit(chat) && NativeAgentPresentation.control(chat, agent, "archive");
    }
    static boolean canImport(JSONObject chat, JSONObject agent) {
        JSONObject history = chat == null ? null : chat.optJSONObject("native_history");
        return unboundDSH(chat) && !chat.optBoolean("archived") && history != null && !history.optString("version").isEmpty()
                && ("available".equals(history.optString("status")) || "complete".equals(history.optString("status")) || "partial".equals(history.optString("status")))
                && NativeAgentPresentation.control(chat, agent, "history_bind");
    }
    static JSONObject bindRequest(JSONObject chat, String project) {
        return NativeChatState.put(NativeChatState.put(NativeChatState.put(new JSONObject(), "project_id", project),
                "source_id", chat.optString("id")), "source_version", chat.optJSONObject("native_history").optString("version"));
    }
    static JSONObject chatForkRequest(JSONObject chat) {
        JSONObject body = NativeChatState.put(new JSONObject(), "backend", chat.optString("backend"));
        if (!NativeAgentPresentation.supportsAgentConfig(chat.optString("backend"))) {
            NativeChatState.put(body, "model", chat.optString("model"));
            NativeChatState.put(body, "reasoning_effort", chat.optString("reasoning_effort"));
        }
        return body;
    }

    static boolean hasPendingApproval(JSONObject chat) {
        if (chat == null) return false;
        JSONObject state = chat.optJSONObject("agent_state");
        if (state != null && state.optJSONObject("pending_approval") != null) return true;
        JSONArray turns = chat.optJSONArray("turns");
        if (turns != null) for (int i = 0; i < turns.length(); i++) {
            JSONObject turn = turns.optJSONObject(i);
            if (turn != null && turn.optJSONObject("pending_approval") != null) return true;
        }
        return false;
    }

    static boolean idle(JSONObject chat) {
        JSONArray queue = chat == null ? null : chat.optJSONArray("queued_messages");
        return chat != null && !"running".equals(chat.optString("status")) && !NativeChatState.hasRunningTurn(chat)
                && (queue == null || queue.length() == 0) && !hasPendingApproval(chat);
    }
}
