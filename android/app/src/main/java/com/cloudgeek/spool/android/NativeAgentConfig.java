package com.cloudgeek.spool.android;

import java.io.IOException;
import java.util.HashSet;
import java.util.Set;
import org.json.JSONArray;
import org.json.JSONObject;

/** Pure agent configuration option helpers shared across menus, summaries, and controller. */
final class NativeAgentConfig {
    enum Partition { MODEL, PERMISSION }

    private NativeAgentConfig() {}

    static boolean confirmed(JSONObject state) {
        if (state == null || !configSupported(state)) return false;
        // 离线时保留真实确认基线用于展示，但不能据此裁剪草稿。
        JSONArray options = state.optJSONArray("config_options");
        return options != null && options.length() > 0 && "ready".equals(state.optString("status"));
    }

    static boolean configSupported(JSONObject state) {
        JSONObject capabilities = state == null ? null : state.optJSONObject("capabilities");
        return capabilities != null && Boolean.TRUE.equals(capabilities.opt("config"));
    }

    static boolean editable(JSONObject state, JSONObject directory) {
        return configSupported(state) || !stateSchemaKnown(state) && directory != null && "candidate".equals(directory.optString("source"));
    }

    static boolean typed(JSONObject option, Object value) {
        return "boolean".equals(option.optString("type")) ? value instanceof Boolean
                : "select".equals(option.optString("type")) && value instanceof String;
    }

    // category 优先；仅对明确的 AGY profile 适配已文档化的精确 ID。
    static String category(String backend, JSONObject option) {
        String category = option.optString("category");
        if ("acp:antigravity".equals(backend) && (category.isEmpty() || category.equals("other"))) {
            String id = option.optString("id");
            if (id.equals("model") || id.equals("thought_level") || id.equals("mode")) return id;
        }
        return category;
    }

    static Partition partition(String backend, JSONObject option) {
        String category = category(backend, option);
        return category.equals("permission") || category.equals("permissions") || category.equals("mode")
                ? Partition.PERMISSION : Partition.MODEL;
    }

    private static boolean stateSchemaKnown(JSONObject state) {
        JSONObject capabilities = state == null ? null : state.optJSONObject("capabilities");
        if (capabilities == null || !(capabilities.opt("config") instanceof Boolean)
                || state.optJSONArray("config_options") == null) return false;
        // 协商成功后显式 false 是真实空 schema；断线旧快照和旧服务端缺字段不提供此证明。
        return "ready".equals(state.optString("status")) && state.optBoolean("connected");
    }

    static boolean schemaKnown(JSONObject state, JSONObject directory) {
        return stateSchemaKnown(state) || directory != null && directory.optJSONArray("config_options") != null
                && ("candidate".equals(directory.optString("source")) || "confirmed".equals(directory.optString("source")));
    }

    static JSONArray allOptions(JSONObject state, JSONObject directory) {
        return allOptions(state, directory, true);
    }

    private static JSONArray allOptions(JSONObject state, JSONObject directory, boolean includeHistory) {
        if (stateSchemaKnown(state)) return state.optJSONArray("config_options");
        JSONArray history = null;
        if (includeHistory) {
            // 显式历史目录（包括空数组）比离线快照更新；历史只能补展示值，不能提供执行 schema。
            if (directory != null && directory.has("history_config_options")) history = directory.optJSONArray("history_config_options");
            else if (configSupported(state)) history = state.optJSONArray("config_options");
        }
        if (!schemaKnown(null, directory)) return history == null ? new JSONArray() : history;
        JSONArray schema = schemaOptions(null, directory);
        if (history == null || history.length() == 0) return schema;
        JSONArray result = new JSONArray();
        Set<String> ids = new HashSet<>();
        for (int i = 0; i < schema.length(); i++) {
            JSONObject option = schema.optJSONObject(i);
            if (option == null) continue;
            JSONObject display = NativeChatState.copy(option);
            String id = option.optString("id"); ids.add(id);
            if (!typed(option, option.opt("current_value"))) for (int j = 0; j < history.length(); j++) {
                JSONObject baseline = history.optJSONObject(j);
                if (baseline != null && id.equals(baseline.optString("id")) && option.optString("type").equals(baseline.optString("type"))
                        && typed(option, baseline.opt("current_value"))) {
                    NativeChatState.put(display, "current_value", baseline.opt("current_value"));
                    retainCurrentName(display, baseline); break;
                }
            }
            result.put(display);
        }
        for (int i = 0; i < history.length(); i++) {
            JSONObject baseline = history.optJSONObject(i);
            if (baseline == null || !typed(baseline, baseline.opt("current_value")) || !ids.add(baseline.optString("id"))) continue;
            JSONObject display = NativeChatState.copy(baseline);
            retainCurrentName(display, baseline);
            // 已退出目录的配置仅展示历史基线，不再展示旧菜单中可选的其他值。
            if ("select".equals(display.optString("type"))) NativeChatState.put(display, "options", new JSONArray());
            result.put(display);
        }
        return result;
    }

    // 历史名称只补摘要，不把已退出目录的原生 JSON 模型 ID 加回可提交 choices。
    private static void retainCurrentName(JSONObject display, JSONObject baseline) {
        Object value = display.opt("current_value");
        JSONArray choices = baseline.optJSONArray("options");
        if (value == null || !value.equals(baseline.opt("current_value")) || choices == null) return;
        for (int i = 0; i < choices.length(); i++) {
            JSONObject choice = choices.optJSONObject(i);
            if (choice != null && value.equals(choice.opt("value"))) {
                NativeChatState.put(display, "history_current_name", choice.optString("name")); return;
            }
        }
    }

    static JSONArray schemaOptions(JSONObject state, JSONObject directory) {
        if (stateSchemaKnown(state)) return state.optJSONArray("config_options");
        return schemaKnown(null, directory) ? directory.optJSONArray("config_options") : new JSONArray();
    }

    static JSONArray partitionOptions(String backend, Partition partition, JSONObject state, JSONObject directory) {
        return partitionOptions(backend, partition, state, directory, true);
    }

    static JSONArray partitionOptions(String backend, Partition partition, JSONObject state, JSONObject directory, boolean includeHistory) {
        JSONArray result = new JSONArray(), options = allOptions(state, directory, includeHistory);
        for (int i = 0; i < options.length(); i++) {
            JSONObject option = options.optJSONObject(i);
            if (option != null && partition(backend, option) == partition) result.put(option);
        }
        return result;
    }

    static JSONArray selectChoices(JSONObject option) {
        JSONArray result = new JSONArray(), choices = option.optJSONArray("options");
        if (choices != null) for (int i = 0; i < choices.length(); i++) {
            JSONObject choice = choices.optJSONObject(i);
            if (choice != null && choice.opt("value") instanceof String) result.put(choice);
        }
        return result;
    }

    static int choiceIndex(JSONObject option, Object value) {
        JSONArray choices = selectChoices(option);
        for (int i = 0; i < choices.length(); i++) if (choices.optJSONObject(i).opt("value").equals(value)) return i;
        return -1;
    }

    static boolean validChoice(JSONObject option, Object value) {
        return option != null && typed(option, value)
                && (value instanceof Boolean || choiceIndex(option, value) >= 0);
    }

    /** 只有真实 schema 能证明本地值失效；未知、读取失败和 unavailable 不等于空 schema。 */
    static JSONObject normalizedChoices(JSONObject state, JSONObject directory, JSONObject draft) {
        JSONObject result = NativeChatState.copy(draft);
        for (String id : invalidChoices(state, directory, result)) result.remove(id);
        return result;
    }

    static Set<String> invalidChoices(JSONObject state, JSONObject directory, JSONObject draft) {
        Set<String> invalid = new java.util.LinkedHashSet<>();
        if (draft == null || !schemaKnown(state, directory)) return invalid;
        JSONArray options = schemaOptions(state, directory);
        draft.keys().forEachRemaining(id -> {
            JSONObject option = null;
            for (int i = 0; i < options.length(); i++) {
                JSONObject candidate = options.optJSONObject(i);
                if (candidate != null && id.equals(candidate.optString("id"))) { option = candidate; break; }
            }
            if (!validChoice(option, draft.opt(id))) invalid.add(id);
        });
        return invalid;
    }

    static String defaultLabel(NativeUi ui, String backend) {
        return ui.t(backend.equals("deepseek-harness") ? "Default" : "Agent default");
    }

    static String choiceLabel(NativeUi ui, String backend, JSONObject option, Object value) {
        if (value instanceof Boolean) return ui.t((Boolean) value ? "On" : "Off");
        if (value instanceof String) {
            JSONArray choices = option.optJSONArray("options");
            if (choices != null) for (int i = 0; i < choices.length(); i++) {
                JSONObject choice = choices.optJSONObject(i);
                if (choice != null && value.equals(choice.opt("value"))) return choice.optString("name", (String) value);
            }
            if (value.equals(option.opt("current_value")) && option.opt("history_current_name") instanceof String)
                return option.optString("history_current_name");
            return ui.t("Unknown: {value}", "value", (String) value);
        }
        return defaultLabel(ui, backend);
    }

    static String label(NativeUi ui, String backend, Partition partition, JSONObject state, JSONObject directory, JSONObject draft) {
        return label(ui, backend, partition, allOptions(state, directory), draft);
    }

    private static String label(NativeUi ui, String backend, Partition partition, JSONArray options, JSONObject draft) {
        for (boolean pending : new boolean[] {true, false}) {
            for (String group : partition == Partition.MODEL ? new String[] {"model"} : new String[] {"permission", "permissions", "mode"}) {
                for (int i = 0; i < options.length(); i++) {
                    JSONObject option = options.optJSONObject(i);
                    if (option == null || !group.equals(category(backend, option))) continue;
                    Object value = pending ? draft == null ? null : draft.opt(option.optString("id")) : option.opt("current_value");
                    if (typed(option, value)) return choiceLabel(ui, backend, option, value);
                }
            }
        }
        return partition == Partition.PERMISSION ? ui.t("Default") : defaultLabel(ui, backend);
    }

    static String modelSummary(NativeUi ui, String backend, JSONObject state, JSONObject directory, JSONObject choices) {
        boolean modelDraft = "deepseek-harness".equals(backend) && choices != null && choices.opt("model") instanceof String;
        // 目标模型草稿不能继承旧历史模型的思考等级，匹配目录中的真实 current_value 仍可展示。
        JSONArray options = allOptions(modelDraft ? null : state, directory, !modelDraft);
        String model = label(ui, backend, Partition.MODEL, options, choices);
        if (!"deepseek-harness".equals(backend)) return model;
        if (directory == null && modelDraft) model = choices.optString("model");
        for (int i = 0; i < options.length(); i++) {
            JSONObject option = options.optJSONObject(i);
            if (option == null || !"thought_level".equals(category(backend, option))) continue;
            Object value = choices == null ? null : choices.opt(option.optString("id"));
            if (!validChoice(option, value)) value = option.opt("current_value");
            if (typed(option, value)) return model + " · " + choiceLabel(ui, backend, option, value);
        }
        return model;
    }

    static JSONObject validateDirectoryResponse(Object response) throws IOException {
        if (!(response instanceof JSONObject)) throw new IOException("Invalid agent configuration catalog");
        JSONObject value = (JSONObject) response;
        String source = value.optString("source"); JSONArray options = value.optJSONArray("config_options");
        if (!(source.equals("candidate") || source.equals("confirmed") || source.equals("unavailable")) || options == null
                || source.equals("unavailable") && options.length() != 0) throw new IOException("Invalid agent configuration catalog");
        validateOptions(options, source.equals("candidate"));
        if (value.has("history_config_options")) {
            JSONArray history = value.optJSONArray("history_config_options");
            if (history == null) throw new IOException("Invalid agent configuration history");
            validateOptions(history, false);
        }
        return value;
    }

    private static void validateOptions(JSONArray options, boolean candidate) throws IOException {
        Set<String> ids = new HashSet<>();
        for (int i = 0; i < options.length(); i++) {
            JSONObject option = options.optJSONObject(i);
            if (option == null || !(option.opt("id") instanceof String) || option.optString("id").isEmpty() || !ids.add(option.optString("id"))
                    || !option.has("current_value") || !(option.opt("name") instanceof String)
                    || !(option.optString("type").equals("select") || option.optString("type").equals("boolean"))
                    || candidate && !option.isNull("current_value")
                    || !candidate && !typed(option, option.opt("current_value")))
                throw new IOException("Invalid agent configuration option");
            if (option.optString("type").equals("select")) {
                JSONArray choices = option.optJSONArray("options");
                if (choices == null) throw new IOException("Invalid agent configuration choices");
                for (int j = 0; j < choices.length(); j++) {
                    JSONObject choice = choices.optJSONObject(j);
                    if (choice == null || !(choice.opt("value") instanceof String)) throw new IOException("Invalid agent configuration choice");
                }
            }
        }
    }
}
