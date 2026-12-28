package com.cloudgeek.spool.android;

import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import org.json.JSONArray;
import org.json.JSONObject;

/** Web chat-state/turn-control semantics shared by optimistic sends, REST and SSE. */
final class NativeChatState {
    private NativeChatState() {}
    // 仅保存在客户端的终态身份不受服务端 command_results 窗口裁剪影响。
    private static final String COMMAND_OPERATION_TOMBSTONES = "_command_operation_tombstones";
    static JSONObject copy(JSONObject value) {
        return (JSONObject) snapshot(value);
    }
    // Copy containers, never serialize transcript bodies. Strings are immutable and shared.
    static Object snapshot(Object value) {
        if (value instanceof JSONObject) {
            JSONObject source = (JSONObject) value, result = new JSONObject();
            java.util.Iterator<String> keys = source.keys();
            while (keys.hasNext()) { String key = keys.next(); put(result, key, snapshot(source.opt(key))); }
            return result;
        }
        if (value instanceof JSONArray) {
            JSONArray source = (JSONArray) value, result = new JSONArray();
            for (int i = 0; i < source.length(); i++) result.put(snapshot(source.opt(i)));
            return result;
        }
        return value;
    }
    private static JSONObject shallow(JSONObject value) {
        if (value == null) return null;
        JSONObject result = new JSONObject(); java.util.Iterator<String> keys = value.keys();
        while (keys.hasNext()) { String key = keys.next(); put(result, key, value.opt(key)); }
        return result;
    }
    static JSONObject put(JSONObject value, String key, Object item) {
        try { value.put(key, item); return value; } catch (Exception error) { throw new IllegalArgumentException(error); }
    }
    private static JSONArray array(JSONObject value, String key) {
        JSONArray items = value == null ? null : value.optJSONArray(key); return items == null ? new JSONArray() : items;
    }
    private static JSONObject part(JSONArray values, int index) {
        JSONObject value = values.optJSONObject(index); return value == null ? new JSONObject() : value;
    }
    private static JSONArray slice(JSONArray values, int start, int end) {
        JSONArray result = new JSONArray();
        for (int i = Math.max(0, start); i < Math.min(end, values.length()); i++) result.put(values.opt(i));
        return result;
    }
    static JSONObject runningTurn(JSONObject chat) {
        if (chat == null) return null;
        JSONArray turns = array(chat, "turns");
        // 动态配置 Agent 的后台消息 ready turn 可能排在前台 turn 之后。
        if (NativeAgentPresentation.supportsAgentConfig(chat.optString("backend"))) {
            for (int i = turns.length() - 1; i >= 0; i--) {
                JSONObject turn = turns.optJSONObject(i);
                if (turn != null && turn.optString("status").equals("running")) return turn;
            }
            return null;
        }
        JSONObject turn = turns.optJSONObject(turns.length() - 1);
        return chat.optString("status").equals("running") && turn != null && turn.optString("status").equals("running") ? turn : null;
    }

    /** View identity survives optimistic/server/native IDs; actions still use the server id. */
    static String renderKey(JSONObject turn) {
        String key = turn.optString("render_key");
        return key.isEmpty() ? turn.optString("id") : key;
    }

    static boolean validCommandOperation(JSONObject operation) {
        return operation != null && operation.optString("id").matches("[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}")
                && (!operation.has("kind") || "goal".equals(operation.opt("kind")))
                && operation.opt("command") instanceof String && !operation.optString("command").isEmpty()
                && operation.opt("started_at") instanceof Number && operation.optLong("started_at") > 0
                && ("preparing".equals(operation.optString("status")) || "running".equals(operation.optString("status"))
                    || "cancelling".equals(operation.optString("status")));
    }

    static JSONObject terminalCommandResult(JSONObject chat, String id) {
        JSONArray results = array(chat, "command_results");
        for (int i = 0; i < results.length(); i++) {
            JSONObject result = results.optJSONObject(i);
            if (result != null && id.equals(result.optString("id")) && terminalCommandStatus(result.optString("status"))) return result;
        }
        JSONObject tombstones = chat == null ? null : chat.optJSONObject(COMMAND_OPERATION_TOMBSTONES);
        return tombstones == null ? null : tombstones.optJSONObject(id);
    }

    private static void rememberTerminalCommandResults(JSONObject target, JSONObject previous) {
        JSONObject remembered = previous == null ? null : previous.optJSONObject(COMMAND_OPERATION_TOMBSTONES);
        JSONObject tombstones = remembered == null ? new JSONObject() : shallow(remembered);
        for (JSONObject source : new JSONObject[] {previous, target}) {
            JSONArray results = array(source, "command_results");
            for (int i = 0; i < results.length(); i++) {
                JSONObject result = results.optJSONObject(i);
                if (result != null && !result.optString("id").isEmpty() && terminalCommandStatus(result.optString("status")))
                    put(tombstones, result.optString("id"), result);
            }
        }
        if (tombstones.length() > 0) put(target, COMMAND_OPERATION_TOMBSTONES, tombstones);
    }

    static boolean newTerminalCommandResult(JSONObject previous, JSONObject next) {
        JSONArray results = array(next, "command_results");
        for (int i = 0; i < results.length(); i++) {
            JSONObject result = results.optJSONObject(i);
            if (result != null && !result.optString("id").isEmpty() && terminalCommandStatus(result.optString("status"))
                    && terminalCommandResult(previous, result.optString("id")) == null) return true;
        }
        return false;
    }

    private static boolean terminalCommandStatus(String status) {
        return "completed".equals(status) || "failed".equals(status) || "stopped".equals(status) || "unknown".equals(status);
    }

    static JSONObject commandOperation(JSONObject chat) {
        JSONObject operation = chat == null ? null : chat.optJSONObject("command_operation");
        return validCommandOperation(operation) && terminalCommandResult(chat, operation.optString("id")) == null ? operation : null;
    }

    static boolean hasCommandOperation(JSONObject chat) {
        if (chat == null || !chat.has("command_operation") || chat.isNull("command_operation")) return false;
        JSONObject operation = chat.optJSONObject("command_operation");
        return operation == null || terminalCommandResult(chat, operation.optString("id")) == null;
    }

    /** 迟到的 POST 受理回复不是状态修订，不能复活已结束的操作。 */
    static JSONObject acceptCommandOperation(JSONObject chat, JSONObject operation) {
        if (chat == null || !validCommandOperation(operation) || terminalCommandResult(chat, operation.optString("id")) != null) return chat;
        JSONObject current = commandOperation(chat);
        if (current != null && (!current.optString("id").equals(operation.optString("id"))
                || "cancelling".equals(current.optString("status"))
                || "running".equals(current.optString("status")) && "preparing".equals(operation.optString("status")))) return chat;
        return put(shallow(chat), "command_operation", operation);
    }

    private static void copyCommandOperation(JSONObject target, JSONObject source, JSONObject previous) {
        rememberTerminalCommandResults(target, previous);
        if (source.has("command_operation")) nullable(target, source, "command_operation");
        else if (previous != null && previous.has("command_operation")) nullable(target, previous, "command_operation");
        JSONObject operation = target.optJSONObject("command_operation");
        if (operation != null && (terminalCommandResult(target, operation.optString("id")) != null
                || terminalCommandResult(previous, operation.optString("id")) != null)) put(target, "command_operation", JSONObject.NULL);
    }

    static String commandOperationStatusKey(JSONObject operation) {
        if (operation == null) return "Native command outcome is unknown.";
        if ("goal".equals(operation.optString("kind"))) {
            switch (operation.optString("status")) {
                case "preparing": return "Preparing goal control…";
                case "running": return "Running goal control…";
                case "cancelling": return "Stopping goal control…";
                case "completed": return "Goal control completed.";
                case "failed": return "Goal control failed.";
                case "stopped": return "Goal control stopped before execution.";
                default: return "Goal control outcome is unknown. Reload this chat before trying again.";
            }
        }
        switch (operation.optString("status")) {
            case "preparing": return "Preparing to compact context…";
            case "running": return "Compacting context…";
            case "cancelling": return "Stopping context compaction…";
            case "completed": return "Context compaction completed.";
            case "failed": return "Context compaction failed.";
            case "stopped": return "Context compaction stopped.";
            default: return "Context compaction outcome is unknown.";
        }
    }

    static boolean hasRunningTurn(JSONObject chat) {
        JSONArray turns = array(chat, "turns");
        for (int i = 0; i < turns.length(); i++) if (part(turns, i).optString("status").equals("running")) return true;
        return false;
    }

    static boolean equivalent(Object left, Object right) {
        if (left == right) return true;
        if (left == null || right == null) return false;
        if (left instanceof JSONObject && right instanceof JSONObject) {
            JSONObject a = (JSONObject) left, b = (JSONObject) right;
            if (a.length() != b.length()) return false;
            java.util.Iterator<String> keys = a.keys();
            while (keys.hasNext()) { String key = keys.next(); if (!b.has(key) || !equivalent(a.opt(key), b.opt(key))) return false; }
            return true;
        }
        if (left instanceof JSONArray && right instanceof JSONArray) {
            JSONArray a = (JSONArray) left, b = (JSONArray) right;
            if (a.length() != b.length()) return false;
            for (int i = 0; i < a.length(); i++) if (!equivalent(a.opt(i), b.opt(i))) return false;
            return true;
        }
        if (left instanceof Number && right instanceof Number) return ((Number) left).doubleValue() == ((Number) right).doubleValue();
        return left.equals(right);
    }

    static JSONArray reconcileList(JSONArray chats, JSONObject next) {
        JSONArray result = new JSONArray();
        for (int i = 0; i < chats.length(); i++) {
            JSONObject item = part(chats, i);
            result.put(item.optString("id").equals(next.optString("id")) ? reconcile(item, next) : item);
        }
        return result;
    }

    static JSONArray prependList(JSONArray chats, JSONObject next) {
        JSONArray result = new JSONArray();
        String id = next == null ? "" : next.optString("id");
        if (!id.isEmpty()) result.put(next);
        if (chats != null) for (int i = 0; i < chats.length(); i++) {
            JSONObject item = part(chats, i);
            if (!id.equals(item.optString("id"))) result.put(item);
        }
        return result;
    }

    private static void nullable(JSONObject target, JSONObject source, String key) { put(target, key, source.opt(key)); }
    private static Object coalesce(JSONObject value, String key, Object fallback) {
        Object item = value.opt(key); return item == null || item == JSONObject.NULL ? fallback : item;
    }

    static boolean delegatedChild(JSONObject chat) { return chat != null && "agent_delegation".equals(chat.optString("origin_kind")); }

    static boolean canEdit(JSONObject chat) { return chat != null && !chat.optBoolean("archived") && !NativeChatOperations.unboundDSH(chat) && capability(chat, "can_edit"); }

    /** REST/SSE 初始化成功前验证快照，空数组是合法状态。 */
    static boolean isChatSnapshot(JSONObject value) {
        if (value == null || value.optString("id").isEmpty() || value.optJSONArray("turns") == null) return false;
        if (!value.has("transcript")) return true;
        JSONObject transcript = value.optJSONObject("transcript");
        return transcript != null && transcript.optJSONArray("parts") != null;
    }
    // 动态配置 Agent 的删除只处理 Spool 本地聊天，不能用 Agent 原生 delete 能力代替应用权限。
    static boolean canDelete(JSONObject chat) { return chat != null && !"deepseek-harness".equals(chat.optString("backend")) && (NativeAgentPresentation.supportsAgentConfig(chat.optString("backend"))
            ? chat.optBoolean("can_delete") : chat.optBoolean("can_delete", canEdit(chat))); }
    static boolean canStop(JSONObject chat) { return capability(chat, "can_stop"); }

    private static boolean capability(JSONObject chat, String key) {
        return chat != null && chat.optBoolean(key, !"meetings".equals(chat.optString("project_plugin"))
                && chat.optBoolean("can_control"));
    }

    static void copyCapabilities(JSONObject target, JSONObject source) {
        for (String key : new String[] {"can_control", "can_edit", "can_stop", "can_delete"}) nullable(target, source, key);
    }

    // Body-free metadata must not advance DSH's rendered history version before its snapshot.
    static void copyNativeHistoryMetadata(JSONObject target, JSONObject source) {
        if (!source.has("native_history")) return;
        if (target.optString("backend").equals("deepseek-harness")) {
            JSONObject before = target.optJSONObject("native_history"), after = source.optJSONObject("native_history");
            String fromVersion = before == null ? "" : before.optString("version"), toVersion = after == null ? "" : after.optString("version");
            String fromSource = before == null ? "" : before.optString("source_id"), toSource = after == null ? "" : after.optString("source_id");
            if (!fromVersion.equals(toVersion) || !fromSource.equals(toSource)) return;
        }
        nullable(target, source, "native_history");
    }

    static JSONObject metadata(JSONObject previous, JSONObject next) {
        if (previous == null || !previous.optString("id").equals(next.optString("id")) || previous.optDouble("updated_at") > next.optDouble("updated_at")) return previous;
        JSONObject result = shallow(previous);
        for (String key : new String[] {"title", "participants", "can_control", "can_edit", "can_stop", "can_delete"}) put(result, key, coalesce(next, key, previous.opt(key)));
        nullable(result, next, "updated_at");
        // Missing means legacy server; explicit null restores project inheritance.
        if (next.has("library_mcp_selection")) nullable(result, next, "library_mcp_selection");
        if (next.has("command_results")) nullable(result, next, "command_results");
        copyCommandOperation(result, next, previous);
        if (next.has("agent_state")) nullable(result, next, "agent_state");
        if (next.has("archived")) nullable(result, next, "archived");
        copyNativeHistoryMetadata(result, next);
        // 缺失兼容旧服务端；显式空字符串清除上一次控制命令的设置。
        for (String key : new String[] {"backend", "model", "reasoning_effort", "permission_mode"})
            if (next.has(key)) nullable(result, next, key);
        put(result, "automation_chat", coalesce(next, "automation_chat", false));
        put(result, "project_plugin", coalesce(next, "project_plugin", previous.opt("project_plugin")));
        put(result, "origin_kind", coalesce(next, "origin_kind", previous.opt("origin_kind")));
        put(result, "kanban_item_ids", coalesce(next, "kanban_item_ids", previous.opt("kanban_item_ids")));
        for (String key : new String[] {"collaborator_ids", "artifacts"}) put(result, key, coalesce(next, key, new JSONArray()));
        return result;
    }

    static JSONObject event(JSONObject previous, String kind, JSONObject data) { return eventTracked(previous, kind, data).chat; }

    /** Apply one SSE frame and report which turns a render must rebind. */
    static Merge eventTracked(JSONObject previous, String kind, JSONObject data) {
        if (kind.equals("snapshot")) return reconcileTracked(previous, data);
        if (kind.equals("metadata")) {
            JSONObject next = metadata(previous, data);
            boolean unchanged = !topChanged(previous, next);
            boolean rebindFooters = !unchanged && forkMetadataChanged(previous, next);
            return new Merge(next, rebindFooters ? null : java.util.Collections.emptySet(), false, unchanged);
        }
        if (!kind.equals("turn") || previous == null) return Merge.same(previous);
        JSONObject next = shallow(previous);
        for (String key : new String[] {"title", "backend", "model", "reasoning_effort", "permission_mode", "status", "transcript", "history", "updated_at"}) nullable(next, data, key);
        // Older servers do not send the queue; keep whatever the snapshot held.
        if (data.has("queued_messages")) nullable(next, data, "queued_messages");
        if (data.has("command_results")) nullable(next, data, "command_results");
        copyCommandOperation(next, data, previous);
        if (data.has("agent_state")) nullable(next, data, "agent_state");
        if (data.has("native_history")) nullable(next, data, "native_history");
        if (data.has("library_mcp_selection")) nullable(next, data, "library_mcp_selection");
        JSONArray supplied = data.optJSONArray("turns");
        JSONArray turns = supplied == null ? null : slice(supplied, 0, supplied.length());
        if (turns == null) {
            turns = new JSONArray();
            for (int i = 0; i < array(previous, "turns").length(); i++) {
                JSONObject turn = part(array(previous, "turns"), i);
                if (!turn.optString("id").startsWith("pending-")) turns.put(turn);
            }
        }
        JSONObject incoming = data.optJSONObject("turn");
        if (incoming == null) return Merge.same(previous);
        int index = -1;
        for (int i = 0; i < turns.length(); i++) if (part(turns, i).optString("id").equals(incoming.optString("id"))) index = i;
        if (index < 0) turns.put(incoming);
        else try { turns.put(index, incoming); } catch (Exception error) { throw new IllegalArgumentException(error); }
        put(next, "turns", turns);
        return reconcileTracked(previous, next);
    }

    static JSONArray eventList(JSONArray chats, String chatID, String kind, JSONObject data) {
        JSONArray result = new JSONArray();
        for (int i = 0; i < chats.length(); i++) {
            JSONObject previous = part(chats, i), next = previous;
            if (kind.equals("metadata")) next = metadata(previous, data);
            else if (kind.equals("snapshot") && previous.optString("id").equals(data.optString("id")) && previous.optDouble("updated_at") <= data.optDouble("updated_at")) {
                next = shallow(previous);
                for (String key : new String[] {"title", "participants", "kanban_item_ids"}) nullable(next, data, key);
                if (data.has("library_mcp_selection")) nullable(next, data, "library_mcp_selection");
                if (data.has("agent_state")) nullable(next, data, "agent_state");
                if (data.has("native_history")) nullable(next, data, "native_history");
                if (data.has("archived")) nullable(next, data, "archived");
                copyCapabilities(next, data);
                if (data.has("command_results")) nullable(next, data, "command_results");
                copyCommandOperation(next, data, previous);
            } else if (kind.equals("turn") && previous.optString("id").equals(chatID)
                    && previous.optDouble("updated_at", 0) <= data.optDouble("updated_at", 0)) {
                next = shallow(previous);
                for (String key : new String[] {"title", "backend", "model", "reasoning_effort", "status", "updated_at"}) nullable(next, data, key);
                if (data.has("agent_state")) nullable(next, data, "agent_state");
                if (data.has("native_history")) nullable(next, data, "native_history");
                if (data.has("archived")) nullable(next, data, "archived");
            }
            result.put(next);
        }
        return result;
    }

    static JSONArray input(String message, JSONArray attachments) {
        return input(message, attachments, null);
    }

    static JSONArray input(String message, JSONArray attachments, JSONObject voice) {
        JSONArray parts = new JSONArray(); String text = NativeGoalCommand.trim(message);
        if (!text.isEmpty() || voice != null) {
            JSONObject part = put(put(put(new JSONObject(), "role", "user"), "kind", "text"), "text", text);
            if (voice != null) put(part, "voice", voice);
            parts.put(part);
        }
        for (int i = 0; i < attachments.length(); i++) {
            JSONObject file = part(attachments, i), item = new JSONObject(); boolean image = file.optString("media_type").startsWith("image/");
            put(item, "role", "user"); put(item, "kind", image ? "image" : "context"); put(item, "name", file.optString("name"));
            put(item, "text", image ? "[image]" : file.optString("name")); parts.put(item);
        }
        return parts;
    }

    static JSONObject optimistic(JSONObject chat, String project, JSONObject turn, JSONArray input) {
        JSONObject next = chat == null ? new JSONObject() : shallow(chat);
        if (chat == null) {
            put(next, "id", turn.optString("id")); put(next, "project_id", project); put(next, "title", "New chat"); put(next, "updated_at", 0);
        }
        JSONArray existingParts = array(next.optJSONObject("transcript"), "parts");
        JSONArray parts = slice(existingParts, 0, existingParts.length());
        int start = parts.length();
        JSONObject pending = shallow(turn);
        put(pending, "part_start", start); put(pending, "input_end", start + input.length()); put(pending, "part_end", start + input.length());
        for (int i = 0; i < input.length(); i++) parts.put(input.opt(i));
        JSONArray existingTurns = array(next, "turns");
        JSONArray turns = slice(existingTurns, 0, existingTurns.length()); turns.put(pending);
        put(next, "backend", pending.optString("backend", chat == null ? "codex" : chat.optString("backend", "codex")));
        put(next, "model", pending.optString("requested_model")); put(next, "reasoning_effort", pending.optString("reasoning_effort"));
        put(next, "permission_mode", pending.optString("permission_mode")); put(next, "status", "running");
        put(next, "transcript", put(put(new JSONObject(), "source_id", transcriptSourceID(next)), "parts", parts)); put(next, "turns", turns);
        return next;
    }

    static JSONObject adoptCreated(JSONObject pending, JSONObject created) {
        JSONObject previous = shallow(pending), next = shallow(created);
        put(previous, "id", created.optString("id")); put(previous, "updated_at", created.optLong("updated_at"));
        for (String key : new String[] {"model", "reasoning_effort", "permission_mode"}) put(next, key, pending.opt(key));
        return reconcile(previous, next);
    }

    static JSONObject reconcile(JSONObject previous, JSONObject next) { return reconcileTracked(previous, next).chat; }

    static Merge reconcileTracked(JSONObject previous, JSONObject next) {
        return reconcileTracked(previous, next, false);
    }

    /** Wiki detail and mutation responses are tail windows, not replacements for loaded pages. */
    static Merge reconcileHistory(JSONObject previous, JSONObject next) {
        return reconcileTracked(previous, next, true);
    }

    private static Merge reconcileTracked(JSONObject previous, JSONObject next, boolean tailWindow) {
        if (previous == null || !previous.optString("id").equals(next.optString("id"))) return Merge.all(next);
        if (previous.optDouble("updated_at") > next.optDouble("updated_at")) return Merge.same(previous);
        JSONObject operation = next.optJSONObject("command_operation");
        boolean inheritHistory = !next.has("native_history") && previous.has("native_history");
        boolean inheritResults = !next.has("command_results") && previous.has("command_results");
        boolean inheritOperation = !next.has("command_operation") && previous.has("command_operation");
        boolean settledOperation = operation != null && (terminalCommandResult(next, operation.optString("id")) != null
                || terminalCommandResult(previous, operation.optString("id")) != null);
        boolean rememberTerminals = previous.has(COMMAND_OPERATION_TOMBSTONES)
                || array(previous, "command_results").length() > 0 || array(next, "command_results").length() > 0;
        if (inheritHistory || inheritResults || inheritOperation || settledOperation || rememberTerminals) {
            next = shallow(next);
            if (inheritHistory) nullable(next, previous, "native_history");
            if (inheritResults) nullable(next, previous, "command_results");
            copyCommandOperation(next, next, previous);
        }
        if (transcriptSourceChanged(previous, next)) return Merge.all(reconcileSourceRenderKeys(previous, next));
        // With no turn ranges, the transcript cannot be rebased; render it as a single row.
        if (tailWindow && array(previous, "turns").length() == 0 && array(next, "turns").length() == 0)
            return equivalent(previous, next) ? Merge.same(previous) : Merge.all(next);
        return mergeTurnsTracked(previous, next, false, tailWindow);
    }

    static JSONObject prepend(JSONObject previous, JSONObject page) { return prependTracked(previous, page).chat; }

    static Merge prependTracked(JSONObject previous, JSONObject page) {
        if (previous == null || !previous.optString("id").equals(page.optString("id")) || transcriptSourceChanged(previous, page)) return Merge.same(previous);
        return mergeTurnsTracked(previous, page, true, false);
    }

    // 来源切换仍整体替换正文与分页，只保留精确回合身份及同一原生会话的续聊确认 key。
    private static JSONObject reconcileSourceRenderKeys(JSONObject previous, JSONObject next) {
        Map<String, JSONObject> byID = new LinkedHashMap<>();
        JSONArray before = array(previous, "turns"), incoming = array(next, "turns");
        for (int i = 0; i < before.length(); i++) { JSONObject turn = part(before, i); byID.put(turn.optString("id"), turn); }
        JSONObject pending = part(before, before.length() - 1), acknowledged = null;
        JSONObject from = previous.optJSONObject("transcript"), to = next.optJSONObject("transcript");
        JSONObject oldOrigin = previous.optJSONObject("native_history"), newOrigin = next.optJSONObject("native_history");
        boolean resuming = previous.optString("backend").equals(next.optString("backend"))
                && from != null && (from.optString("source").endsWith("-native") || !from.has("source"))
                && to != null && to.optString("source").equals("acp-spool")
                && oldOrigin != null && newOrigin != null && !oldOrigin.optString("source_id").isEmpty()
                && oldOrigin.optString("source_id").equals(newOrigin.optString("source_id"));
        if (resuming && pending.optString("id").startsWith("pending-")) {
            for (int i = 0; i < incoming.length(); i++) {
                JSONObject turn = part(incoming, i); String id = turn.optString("id");
                if (!id.startsWith("pending-") && !byID.containsKey(id)) acknowledged = turn;
            }
        }
        JSONArray turns = new JSONArray(); boolean changed = false;
        for (int i = 0; i < incoming.length(); i++) {
            JSONObject turn = part(incoming, i), old = byID.get(turn.optString("id"));
            String key = old != null ? old.optString("render_key") : turn == acknowledged ? renderKey(pending) : "";
            if (!key.isEmpty() && !key.equals(turn.optString("id")) && !key.equals(turn.optString("render_key"))) {
                turn = put(shallow(turn), "render_key", key); changed = true;
            }
            turns.put(turn);
        }
        return changed ? put(shallow(next), "turns", turns) : next;
    }

    private static Object transcriptSourceID(JSONObject chat) {
        JSONObject transcript = chat.optJSONObject("transcript");
        return transcript == null ? null : transcript.opt("source_id");
    }

    private static boolean transcriptSourceChanged(JSONObject previous, JSONObject next) {
        // DSH source identity survives native surface replacement; pages are version-scoped.
        if (previous.optString("backend").equals("deepseek-harness") && next.optString("backend").equals("deepseek-harness")) {
            JSONObject before = previous.optJSONObject("native_history"), after = next.optJSONObject("native_history");
            String fromVersion = before == null ? "" : before.optString("version"), toVersion = after == null ? "" : after.optString("version");
            String fromSource = before == null ? "" : before.optString("source_id"), toSource = after == null ? "" : after.optString("source_id");
            if (!fromVersion.equals(toVersion) || !fromSource.equals(toSource)) return true;
        }
        Object from = transcriptSourceID(previous), to = transcriptSourceID(next);
        return from instanceof String && to instanceof String && !from.equals(to);
    }

    /** A merged chat plus the turns whose data changed, so a render can rebind only those rows. */
    static final class Merge {
        final JSONObject chat;
        /** Changed turn ids; null means every turn must be rebound. */
        final java.util.Set<String> changedTurns;
        final boolean reordered, unchanged;
        Merge(JSONObject chat, java.util.Set<String> changedTurns, boolean reordered, boolean unchanged) {
            this.chat = chat; this.changedTurns = changedTurns; this.reordered = reordered; this.unchanged = unchanged;
        }
        static Merge all(JSONObject chat) { return new Merge(chat, null, true, false); }
        static Merge same(JSONObject chat) { return new Merge(chat, java.util.Collections.emptySet(), false, true); }
    }

    // mergeParts restores the old reference of every unchanged part, so identity decides cheaply.
    private static boolean sameParts(JSONArray old, JSONArray next) {
        if (old == next) return true;
        if (old.length() != next.length()) return false;
        for (int i = 0; i < old.length(); i++) if (old.opt(i) != next.opt(i)) return false;
        return true;
    }
    private static JSONObject stripRanges(JSONObject turn) {
        JSONObject copy = shallow(turn); copy.remove("part_start"); copy.remove("input_end"); copy.remove("part_end"); return copy;
    }
    private static boolean forkMetadataChanged(JSONObject previous, JSONObject next) {
        if (previous == null || next == null) return true;
        return canEdit(previous) != canEdit(next)
                || previous.optBoolean("automation_chat") != next.optBoolean("automation_chat")
                || !previous.optString("project_plugin").equals(next.optString("project_plugin"))
                || !previous.optString("backend").equals(next.optString("backend"))
                || !equivalent(previous.opt("agent_state"), next.opt("agent_state"));
    }

    private static boolean topChanged(JSONObject previous, JSONObject next) {
        if (previous == next) return false;
        if (previous == null || next == null) return true;
        JSONObject a = shallow(previous), b = shallow(next);
        for (String key : new String[] {"turns", "transcript"}) { a.remove(key); b.remove(key); }
        return !equivalent(a, b);
    }

    /**
     * A steering message its model has yet to take in is the server's to place: it may join the turn
     * elsewhere, or return to the queue. Only the snapshot at hand says which are waiting.
     */
    private static JSONArray settled(JSONArray parts) {
        JSONArray result = null;
        for (int i = 0; i < parts.length(); i++) {
            boolean pending = part(parts, i).optBoolean("pending");
            if (pending && result == null) result = slice(parts, 0, i);
            else if (!pending && result != null) result.put(parts.opt(i));
        }
        return result == null ? parts : result;
    }

    private static boolean compatiblePartPrefix(JSONObject before, JSONObject after) {
        for (String key : new String[] {"role", "kind", "name", "model", "id"})
            if (!before.optString(key).equals(after.optString(key))) return false;
        String oldOrigin = before.optString("text_origin"), newOrigin = after.optString("text_origin");
        return (oldOrigin.isEmpty() || newOrigin.isEmpty() || oldOrigin.equals(newOrigin))
                && before.optString("text").startsWith(after.optString("text"));
    }

    private static JSONArray mergeParts(JSONArray old, JSONArray next) {
        JSONArray kept = settled(old), incoming = settled(next);
        if (kept.length() > incoming.length()) {
            boolean compatible = true;
            for (int i = 0; i < incoming.length(); i++) compatible &= compatiblePartPrefix(part(kept, i), part(incoming, i));
            if (compatible) return old;
        }
        JSONArray parts = slice(next, 0, next.length());
        for (int i = 0; i < Math.min(kept.length(), parts.length()); i++) {
            JSONObject before = part(kept, i), after = part(parts, i);
            if (equivalent(before, after)) {
                try { parts.put(i, before); } catch (Exception error) { throw new IllegalArgumentException(error); }
                continue;
            }
            boolean same = true;
            for (String key : new String[] {"role", "kind", "name", "model", "id"}) same &= before.optString(key).equals(after.optString(key));
            String oldOrigin = before.optString("text_origin"), newOrigin = after.optString("text_origin");
            if (!same || !oldOrigin.isEmpty() && !newOrigin.isEmpty() && !oldOrigin.equals(newOrigin)) continue;
            if (!before.optString("text").startsWith(after.optString("text")) && !after.optString("text").startsWith(before.optString("text"))) continue;
            after = shallow(after);
            if (!oldOrigin.isEmpty() && newOrigin.isEmpty() && before.optString("text").startsWith(after.optString("text")))
                put(after, "text_origin", oldOrigin);
            if (!before.optString("phase").isEmpty() && after.optString("phase").isEmpty()) put(after, "phase", before.opt("phase"));
            if (before.optString("text").length() > after.optString("text").length()) {
                put(after, "text", before.optString("text")); put(after, "cut", before.opt("cut"));
                // 短前缀的来源不能覆盖保留下来的未知后缀。
                if (oldOrigin.isEmpty()) after.remove("text_origin");
                else put(after, "text_origin", oldOrigin);
            }
            try { parts.put(i, after); } catch (Exception error) { throw new IllegalArgumentException(error); }
        }
        return parts;
    }

    /** ACP 权威正文允许缩短或清空；仅完整相同时复用原有引用。 */
    private static JSONArray replaceParts(JSONArray old, JSONArray next) {
        JSONArray parts = slice(next, 0, next.length());
        for (int i = 0; i < Math.min(old.length(), next.length()); i++) {
            if (!equivalent(old.opt(i), next.opt(i))) continue;
            try { parts.put(i, old.opt(i)); } catch (Exception error) { throw new IllegalArgumentException(error); }
        }
        return parts;
    }

    private static JSONObject mergeTurn(JSONObject before, JSONObject after) {
        if (before == null) return after;
        if (!before.optString("status").equals("running") && after.optString("status").equals("running")) return before;
        if (before.optInt("part_end") > before.optInt("part_start") && after.optInt("part_end") == after.optInt("part_start")) {
            JSONObject result = shallow(after);
            for (String key : new String[] {"part_start", "input_end", "part_end"}) put(result, key, before.opt(key));
            return result;
        }
        return after;
    }

    private static final class Entry {
        final JSONObject turn; final JSONArray parts;
        Entry(JSONObject turn, JSONArray parts) { this.turn = turn; this.parts = parts; }
    }

    private static Merge mergeTurnsTracked(JSONObject previous, JSONObject next, boolean older, boolean tailWindow) {
        java.util.Set<String> changedIDs = new java.util.HashSet<>();
        Map<String, Entry> entries = new LinkedHashMap<>(); Map<String, String> aliases = new LinkedHashMap<>(), renamed = new LinkedHashMap<>();
        JSONArray oldTurns = array(previous, "turns"), incoming = array(next, "turns");
        JSONArray oldParts = array(previous.optJSONObject("transcript"), "parts"), incomingParts = array(next.optJSONObject("transcript"), "parts");
        for (int i = 0; i < oldTurns.length(); i++) {
            JSONObject turn = part(oldTurns, i); String id = turn.optString("id");
            entries.put(id, new Entry(turn, slice(oldParts, turn.optInt("part_start"), turn.optInt("part_end"))));
            if (!turn.optString("native_turn_id").isEmpty()) aliases.put(turn.optString("native_turn_id"), id);
        }
        JSONObject pending = oldTurns.optJSONObject(oldTurns.length() - 1), acknowledged = null;
        if (!older && pending != null && pending.optString("id").startsWith("pending-")) {
            for (int i = 0; i < incoming.length(); i++) {
                JSONObject turn = part(incoming, i);
                if (!turn.optString("id").startsWith("pending-") && !entries.containsKey(turn.optString("id"))
                        && !aliases.containsKey(turn.optString("native_turn_id"))) acknowledged = turn;
            }
        }
        List<String> incomingIDs = new ArrayList<>(); boolean newServerTurn = false;
        JSONObject transcript = next.optJSONObject("transcript");
        boolean nativeSource = transcript != null && transcript.optString("source").endsWith("-native");
        // 旧分页可能与已显示的回合重叠，不能按实时权威快照清空正文或来源。
        boolean canonicalACP = !older && transcript != null && transcript.optString("source").equals("acp-spool");
        for (int i = 0; i < incoming.length(); i++) {
            JSONObject turn = part(incoming, i); String id = turn.optString("id"); incomingIDs.add(id);
            String oldID = entries.containsKey(id) ? id : aliases.get(turn.optString("native_turn_id"));
            Entry old = oldID == null ? null : entries.get(oldID);
            if (old == null && !id.startsWith("pending-")) newServerTurn = true;
            if (oldID != null && !oldID.equals(id)) { entries.remove(oldID); renamed.put(oldID, id); }
            JSONArray parts = slice(incomingParts, turn.optInt("part_start"), turn.optInt("part_end"));
            boolean complete = !turn.optString("status").equals("running") && nativeSource && parts.length() > 0;
            // No message waits on a turn that has ended.
            JSONArray shown = old == null ? null : turn.optString("status").equals("running") ? old.parts : settled(old.parts);
            if (old != null) {
                if (canonicalACP) parts = replaceParts(old.parts, parts);
                else if (!complete) parts = mergeParts(shown, parts);
            }
            int inputs = old != null && parts == shown ?old.turn.optInt("input_end") - old.turn.optInt("part_start") : turn.optInt("input_end") - turn.optInt("part_start");
            JSONObject before = old == null ? null : put(shallow(old.turn), "id", id);
            JSONObject merged = shallow(canonicalACP ? turn : mergeTurn(before, turn)); put(merged, "part_start", 0); put(merged, "input_end", inputs);
            String renderKey = old != null ? renderKey(old.turn) : turn == acknowledged ? renderKey(pending) : "";
            if (!renderKey.isEmpty() && !renderKey.equals(id)) put(merged, "render_key", renderKey);
            // Rebased ranges are not data changes; renamed, new, re-sliced or edited turns are.
            if (old == null || !oldID.equals(id) || !sameParts(old.parts, parts) || !equivalent(stripRanges(old.turn), stripRanges(merged))) changedIDs.add(id);
            entries.put(id, new Entry(merged, parts));
        }
        JSONObject history = next.optJSONObject("history");
        boolean nativeSnapshot = !older && !tailWindow && nativeSource && (history == null || history.optString("error").isEmpty() && !history.optBoolean("has_more"));
        java.util.Set<String> incomingSet = new java.util.HashSet<>(incomingIDs);
        List<String> missing = new ArrayList<>();
        for (int i = 0; i < oldTurns.length(); i++) {
            String id = part(oldTurns, i).optString("id"); id = renamed.containsKey(id) ? renamed.get(id) : id;
            if (incomingSet.contains(id)) continue;
            JSONObject turn = entries.get(id).turn;
            boolean live = id.startsWith("pending-") || turn.optString("status").equals("running");
            if (older || (live ? !newServerTurn : !nativeSnapshot)) missing.add(id);
        }
        List<String> order = new ArrayList<>();
        if (older) { order.addAll(incomingIDs); order.addAll(missing); }
        else {
            for (String id : missing) if (!id.startsWith("pending-") && !entries.get(id).turn.optString("status").equals("running")) order.add(id);
            order.addAll(incomingIDs);
            for (String id : missing) if (id.startsWith("pending-") || entries.get(id).turn.optString("status").equals("running")) order.add(id);
        }
        List<String> sequence = new ArrayList<>(new LinkedHashSet<>(order));
        JSONArray parts = new JSONArray(), turns = new JSONArray();
        for (String id : sequence) {
            Entry entry = entries.get(id); int start = parts.length();
            int inputs = Math.min(entry.parts.length(), entry.turn.optInt("input_end") - entry.turn.optInt("part_start"));
            for (int i = 0; i < entry.parts.length(); i++) parts.put(entry.parts.opt(i));
            JSONObject turn = shallow(entry.turn); put(turn, "part_start", start); put(turn, "input_end", start + inputs); put(turn, "part_end", parts.length()); turns.put(turn);
        }
        JSONObject result = shallow(older ? previous : next);
        if (older) put(result, "history", next.opt("history"));
        else if (!part(turns, 0).optString("id").equals(part(incoming, 0).optString("id"))) {
            JSONObject retained = previous.optJSONObject("history") == null ? new JSONObject() : shallow(previous.optJSONObject("history"));
            put(retained, "error", history == null ? null : history.opt("error")); put(result, "history", retained);
        }
        put(result, "turns", turns);
        JSONObject base = older ? previous.optJSONObject("transcript") : transcript;
        JSONObject mergedTranscript = put(base == null ? new JSONObject() : shallow(base), "parts", parts);
        Object sourceID = transcriptSourceID(next);
        put(mergedTranscript, "source_id", sourceID instanceof String ? sourceID : transcriptSourceID(previous));
        put(result, "transcript", mergedTranscript);
        if (turns.length() > 0) {
            boolean foregroundRunning = NativeAgentPresentation.supportsAgentConfig(result.optString("backend")) && hasRunningTurn(result);
            put(result, "status", foregroundRunning ? "running" : part(turns, turns.length() - 1).optString("status"));
        }
        List<String> oldOrder = new ArrayList<>();
        for (int i = 0; i < oldTurns.length(); i++) { String id = part(oldTurns, i).optString("id"); oldOrder.add(renamed.containsKey(id) ? renamed.get(id) : id); }
        boolean reordered = !oldOrder.equals(sequence);
        return new Merge(result, changedIDs, reordered, changedIDs.isEmpty() && !reordered && !topChanged(previous, result));
    }

    static String nativeHistoryStatusKey(JSONObject source) {
        if (source == null) return "Native history is unavailable";
        switch (source.optString("status")) {
            case "available":
            case "complete": return "";
            case "partial": return "Some history steps could not be read";
            case "pending": return "Native history is waiting to sync";
            default: return "Native history is unavailable";
        }
    }

    static boolean nativeHistoryNoticeVisible(JSONObject chat) {
        JSONObject source = chat == null ? null : chat.optJSONObject("native_history");
        return source != null && (NativeChatOperations.unboundDSH(chat) || "partial".equals(source.optString("status")) || "unavailable".equals(source.optString("status")));
    }

    static String nativeHistoryNoticeText(NativeUi ui, JSONObject chat) {
        JSONObject source = chat == null ? null : chat.optJSONObject("native_history");
        if (!nativeHistoryNoticeVisible(chat)) return "";
        String status = nativeHistoryStatusKey(source);
        boolean readOnly = NativeChatOperations.unboundDSH(chat);
        return NativeLocalPresentation.compose(ui, readOnly ? ui.t("Native history · Read only") : "",
                readOnly && !status.isEmpty() ? " · " : "", status.isEmpty() ? "" : ui.t(status),
                "partial".equals(source.optString("status")) && source.optInt("skipped_steps") > 0
                    ? " · " + source.optInt("skipped_steps") : "");
    }
}
