package com.cloudgeek.spool.android;

import org.json.JSONArray;
import org.json.JSONObject;

/** Reply-footer fork semantics shared by native and ACP conversations. */
final class NativeACPChatOperations {
    static boolean canFork(JSONObject chat, boolean canCreate) {
        return chat != null && canCreate && !chat.optBoolean("automation_chat") && chat.optString("project_plugin").isEmpty()
                && NativeChatState.canEdit(chat) && NativeAgentPresentation.control(chat, "fork");
    }
    static boolean canRename(JSONObject chat) {
        return chat != null && !chat.optBoolean("local_session") && !"local".equals(chat.optString("origin_kind"))
                && !chat.optBoolean("automation_chat") && chat.optString("project_plugin").isEmpty()
                && NativeChatState.canEdit(chat) && NativeAgentPresentation.control(chat, "rename");
    }

    static String forkMode(JSONObject chat, JSONObject turn) {
        if (chat == null || turn == null || chat.optBoolean("automation_chat") || "running".equals(turn.optString("status"))) return "";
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
