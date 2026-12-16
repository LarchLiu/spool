package com.cloudgeek.spool.android;

import org.json.JSONObject;

/** 公共 Agent 身份不再回退为某个原生连接器。 */
final class NativeAgentPresentation {
    static boolean isACP(String backend) { return backend.matches("acp:[a-z0-9._-]{1,128}"); }
    static boolean supportsAgentConfig(String backend) { return isACP(backend) || backend.equals("deepseek-harness"); }
    static boolean nativeAgent(String backend) { return backend.equals("codex") || backend.equals("claude"); }
    static boolean compatibleBackend(String current, String target) {
        return current.isEmpty() || current.equals(target) || nativeAgent(current) && nativeAgent(target);
    }
    static String name(String backend) {
        switch (backend) {
            case "codex": return "Codex";
            case "claude": return "Claude";
            case "deepseek-harness": return "DeepSeek Harness";
            case "acp:antigravity": return "Antigravity";
            default: return backend.isEmpty() ? "Agent" : backend;
        }
    }
    static String name(JSONObject agent) {
        return agent.optString("display_name").isEmpty() ? name(agent.optString("backend")) : agent.optString("display_name");
    }
    static String icon(String backend) {
        switch (backend) {
            case "codex": return "codex";
            case "claude": return "claude";
            case "deepseek-harness": return "deepseek";
            case "acp:antigravity": return "antigravity";
            default: return "bot";
        }
    }
    static boolean control(String backend, JSONObject state, String capability) {
        return control(backend, state, null, capability);
    }
    static boolean control(String backend, JSONObject state, JSONObject agent, String capability) {
        if (nativeAgent(backend)) return true;
        // 断线快照可能早于媒体支持或 CLI 升级；下次发送使用当前发现值，连接后仍以实测值为准。
        JSONObject catalog = agent == null ? null : agent.optJSONObject("capabilities");
        if ("media".equals(capability) && state != null && !state.optBoolean("connected") && catalog != null
                && catalog.opt("media") instanceof Boolean) return Boolean.TRUE.equals(catalog.opt("media"));
        JSONObject capabilities = NativeLibraryMcps.capabilities(state, agent);
        if (capabilities == null && state != null) capabilities = state.optJSONObject("capabilities");
        return capabilities != null && capabilities.optBoolean(capability);
    }
    static boolean control(JSONObject chat, String capability) {
        return control(chat, null, capability);
    }
    static boolean control(JSONObject chat, JSONObject agent, String capability) {
        return chat != null && control(chat.optString("backend"), chat.optJSONObject("agent_state"), agent, capability);
    }
    static boolean available(JSONObject agent) {
        String backend = agent.optString("backend");
        return (nativeAgent(backend) || supportsAgentConfig(backend)) && agent.optBoolean("enabled") && agent.optBoolean("installed");
    }
}
