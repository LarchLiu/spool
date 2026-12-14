package com.cloudgeek.spool.android;

import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import org.json.JSONArray;
import org.json.JSONObject;

/** Chat-use summaries only. Never consumes Library configuration or credentials. */
final class NativeLibraryMcps {
    static final String ROOT = "mcps", ITEM = "library-mcp:", RESTORE = "library-mcps-defaults";
    static JSONObject catalog(JSONObject permissions) {
        JSONObject library = permissions == null ? null : permissions.optJSONObject("library");
        return library != null && library.optInt("version") == 1 ? library : null;
    }
    static JSONObject capabilities(JSONObject state, JSONObject agent) {
        // 只有未准备或原生历史占位状态可以回退到 Agent 声明；已准备会话以协商能力为准。
        if (state != null && !"not_prepared".equals(state.optString("status")) && !"native_history".equals(state.optString("status")))
            return state.optJSONObject("capabilities");
        return agent == null ? null : agent.optJSONObject("capabilities");
    }
    static boolean capability(JSONObject capabilities, String name) {
        return capabilities != null && capabilities.optBoolean(name);
    }
    static boolean supported(String backend, JSONObject capabilities) {
        return NativeAgentPresentation.nativeAgent(backend) || capability(capabilities, "library_mcp")
                || capability(capabilities, "library_stdio") || !"codex".equals(backend) && capability(capabilities, "library_sse");
    }
    static boolean transportSupported(String backend, String transport, JSONObject capabilities) {
        if ("http".equals(transport)) return NativeAgentPresentation.nativeAgent(backend) || capability(capabilities, "library_mcp");
        if ("stdio".equals(transport)) return NativeAgentPresentation.nativeAgent(backend) || capability(capabilities, "library_stdio");
        return "sse".equals(transport) && !"codex".equals(backend) && capability(capabilities, "library_sse");
    }
    static JSONObject forBackend(JSONObject library, String backend, JSONObject capabilities) {
        if (library == null) return null;
        JSONObject result = NativeChatState.copy(library);
        JSONArray mcps = result.optJSONArray("mcps");
        if (mcps != null) for (int i = 0; i < mcps.length(); i++) {
            JSONObject resource = mcps.optJSONObject(i);
            if (resource != null && !transportSupported(backend, resource.optString("transport"), capabilities)) {
                NativeChatState.put(resource, "enabled", false);
                NativeChatState.put(resource, "unsupported_transport", true);
            }
        }
        return result;
    }
    static JSONArray skills(JSONObject permissions, boolean supported, String notice) {
        JSONArray result = new JSONArray(), commands = permissions == null ? null : permissions.optJSONArray("commands");
        if (supported && commands != null) for (int i = 0; i < commands.length(); i++) {
            JSONObject command = commands.optJSONObject(i);
            if (command == null || !"skill".equals(command.optString("kind")) || !"library".equals(command.optString("scope"))
                    || !command.optString("name").startsWith("library:") || command.optString("name").length() <= "library:".length()) continue;
            JSONObject copy = NativeChatState.copy(command);
            String description = copy.optString("description");
            NativeChatState.put(copy, "description", description.isEmpty() ? notice : description + " · " + notice);
            result.put(copy);
        }
        return result;
    }
    static JSONArray ids(JSONArray values) {
        LinkedHashSet<String> ids = new LinkedHashSet<>();
        if (values != null) for (int i = 0; i < values.length(); i++) {
            Object value = values.opt(i);
            if (value instanceof String && !((String) value).isEmpty()) ids.add((String) value);
        }
        JSONArray result = new JSONArray(); for (String id : ids) result.put(id); return result;
    }
    static boolean contains(JSONArray values, String id) {
        if (values != null) for (int i = 0; i < values.length(); i++) if (id.equals(values.opt(i))) return true;
        return false;
    }
    static JSONArray selected(JSONObject library, JSONObject selection) {
        return ids(selection != null ? selection.optJSONArray("ids") : library == null ? null : library.optJSONArray("default_mcp_ids"));
    }
    static JSONObject selection(JSONArray ids) { return NativeChatState.put(new JSONObject(), "ids", ids(ids)); }
    static JSONObject toggle(JSONArray current, String id, boolean selected) {
        JSONArray next = new JSONArray();
        for (int i = 0; i < current.length(); i++) if (!id.equals(current.optString(i))) next.put(current.optString(i));
        if (selected) next.put(id);
        return selection(next);
    }
    static JSONObject find(JSONObject library, String id) {
        JSONArray resources = library == null ? null : library.optJSONArray("mcps");
        if (resources != null) for (int i = 0; i < resources.length(); i++) {
            JSONObject resource = resources.optJSONObject(i);
            if (resource != null && "mcp".equals(resource.optString("kind")) && id.equals(resource.optString("id"))) return resource;
        }
        return null;
    }
    static boolean available(JSONObject library, JSONArray selected) {
        JSONArray resources = library == null ? null : library.optJSONArray("mcps");
        if (library == null) return false;
        if (selected.length() > 0) return true;
        if (resources != null) for (int i = 0; i < resources.length(); i++) {
            JSONObject item = resources.optJSONObject(i);
            if (item != null && "mcp".equals(item.optString("kind"))) return true;
        }
        return false;
    }
    static String name(JSONObject library, String id) {
        JSONObject resource = find(library, id);
        return resource == null || resource.optString("name").isEmpty() ? id : resource.optString("name");
    }
    static List<NativeSlashCommand> options(NativeUi ui, JSONObject library, JSONArray selected, boolean pending) {
        List<NativeSlashCommand> result = new ArrayList<>();
        LinkedHashSet<String> resources = new LinkedHashSet<>();
        JSONArray mcps = library.optJSONArray("mcps");
        if (mcps != null) for (int i = 0; i < mcps.length(); i++) {
            JSONObject resource = mcps.optJSONObject(i);
            if (resource != null && "mcp".equals(resource.optString("kind")) && !resource.optString("id").isEmpty()) resources.add(resource.optString("id"));
        }
        for (int i = 0; i < selected.length(); i++) resources.add(selected.optString(i));
        List<String> ordered = new ArrayList<>(resources);
        java.text.Collator order = java.text.Collator.getInstance();
        ordered.sort((first, second) -> order.compare(name(library, first), name(library, second)));
        for (String id : ordered) {
            JSONObject resource = find(library, id);
            boolean enabled = resource != null && resource.optBoolean("enabled");
            String detail = resource != null && resource.optBoolean("unsupported_transport") ? ui.t("This MCP transport is not supported by this agent")
                    : enabled ? resource.optString("description") : ui.t("Unavailable");
            String source = contains(library.optJSONArray("default_mcp_ids"), id) ? ui.t("Project default") : ui.t("Library");
            result.add(new NativeSlashCommand(ITEM + id, name(library, id), detail, "mcp", !pending && (enabled || contains(selected, id)), false, source));
        }
        result.add(new NativeSlashCommand(RESTORE, ui.t("Restore project defaults"), "", "repeat-2", !pending, false));
        return result;
    }
}
