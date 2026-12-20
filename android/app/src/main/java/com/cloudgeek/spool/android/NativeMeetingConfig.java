package com.cloudgeek.spool.android;

import java.util.Iterator;
import org.json.JSONArray;
import org.json.JSONObject;

/** Meeting-only candidate schema; it never saves ordinary chat configuration. */
final class NativeMeetingConfig {
    static final String DSH = "deepseek-harness";
    private NativeMeetingConfig() {}

    static boolean dynamic(JSONObject agent, boolean dialogue) {
        JSONObject workflows = agent == null ? null : agent.optJSONObject("dynamic_workflows");
        return workflows != null && "dynamic".equals(workflows.optString("configuration"))
                && Boolean.TRUE.equals(workflows.opt(dialogue ? "dialogue" : "notes"))
                && (dialogue || Boolean.TRUE.equals(workflows.opt("sections")));
    }

    static JSONObject catalog(JSONObject agent, boolean dialogue) {
        JSONObject value = agent == null ? null : agent.optJSONObject("config_catalog");
        try { NativeAgentConfig.validateDirectoryResponse(value); }
        catch (Exception invalid) { return null; }
        if (value == null || !("candidate".equals(value.optString("source")) || "unavailable".equals(value.optString("source")))
                || value.optString("scope").isEmpty()
                || !value.optString("workflow").equals(dialogue ? "dialogue" : "notes")
                || !(value.opt("ready") instanceof Boolean) || !typed(value.optJSONObject("dependencies"))) return null;
        JSONArray options = value.optJSONArray("config_options");
        for (int i = 0; i < options.length(); i++) {
            if (NativeAgentConfig.partition(DSH, options.optJSONObject(i)) == NativeAgentConfig.Partition.PERMISSION) return null;
        }
        return value;
    }

    static boolean typed(JSONObject values) {
        if (values == null) return false;
        for (Iterator<String> keys = values.keys(); keys.hasNext();) {
            Object value = values.opt(keys.next());
            if (!(value instanceof String) && !(value instanceof Boolean)) return false;
        }
        return true;
    }

    static boolean matches(JSONObject catalog, JSONObject values, String source) {
        if (catalog == null || !"candidate".equals(catalog.optString("source")) || !typed(values)
                || !source.isEmpty() && !source.equals(catalog.optString("scope"))) return false;
        JSONObject dependencies = catalog.optJSONObject("dependencies");
        if (!typed(dependencies) || dependencies.length() != values.length()
                || !NativeAgentConfig.invalidChoices(null, catalog, values).isEmpty()) return false;
        for (Iterator<String> keys = values.keys(); keys.hasNext();) {
            String id = keys.next();
            if (!dependencies.has(id) || !values.opt(id).equals(dependencies.opt(id))) return false;
        }
        return true;
    }

    static void addRequest(JSONObject body, JSONObject values) {
        if (values != null && values.length() > 0) {
            try { body.put("config_options", NativeChatState.copy(values)); }
            catch (org.json.JSONException impossible) { throw new IllegalArgumentException(impossible); }
        }
    }
}
