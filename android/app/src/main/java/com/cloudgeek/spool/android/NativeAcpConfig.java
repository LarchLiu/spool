package com.cloudgeek.spool.android;

import java.io.IOException;
import java.util.HashSet;
import java.util.Set;
import org.json.JSONArray;
import org.json.JSONObject;

/** Pure ACP configuration option helpers shared across menus, summaries, and controller. */
final class NativeAcpConfig {
    enum Partition { MODEL, PERMISSION }

    private NativeAcpConfig() {}

    static boolean confirmed(JSONObject state) {
        if (state == null || !configSupported(state)) return false;
        JSONArray options = state.optJSONArray("config_options");
        return options != null && options.length() > 0;
    }

    static boolean configSupported(JSONObject state) {
        JSONObject capabilities = state == null ? null : state.optJSONObject("capabilities");
        return capabilities != null && Boolean.TRUE.equals(capabilities.opt("config"));
    }

    static boolean editable(JSONObject state, JSONObject directory) {
        return configSupported(state) || !confirmed(state) && directory != null && "candidate".equals(directory.optString("source"));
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

    static JSONArray allOptions(JSONObject state, JSONObject directory) {
        if (confirmed(state)) return state.optJSONArray("config_options");
        JSONArray options = directory == null ? null : directory.optJSONArray("config_options");
        return options == null ? new JSONArray() : options;
    }

    static JSONArray partitionOptions(String backend, Partition partition, JSONObject state, JSONObject directory) {
        JSONArray result = new JSONArray(), options = allOptions(state, directory);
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

    /** 保留失效草稿的原值，但不能将其提交到已变化的目录。 */
    static Set<String> invalidChoices(JSONObject state, JSONObject directory, JSONObject draft) {
        Set<String> invalid = new java.util.LinkedHashSet<>();
        if (draft == null) return invalid;
        JSONArray options = allOptions(state, directory);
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

    static String choiceLabel(NativeUi ui, JSONObject option, Object value) {
        if (value instanceof Boolean) return ui.t((Boolean) value ? "On" : "Off");
        if (value instanceof String) {
            JSONArray choices = option.optJSONArray("options");
            if (choices != null) for (int i = 0; i < choices.length(); i++) {
                JSONObject choice = choices.optJSONObject(i);
                if (choice != null && value.equals(choice.opt("value"))) return choice.optString("name", (String) value);
            }
            return ui.t("Unknown: {value}", "value", (String) value);
        }
        return ui.t("Agent default");
    }

    static String label(NativeUi ui, String backend, Partition partition, JSONObject state, JSONObject directory, JSONObject draft) {
        JSONArray options = allOptions(state, directory);
        for (boolean pending : new boolean[] {true, false}) {
            for (String group : partition == Partition.MODEL ? new String[] {"model"} : new String[] {"permission", "permissions", "mode"}) {
                for (int i = 0; i < options.length(); i++) {
                    JSONObject option = options.optJSONObject(i);
                    if (option == null || !group.equals(category(backend, option))) continue;
                    Object value = pending ? draft == null ? null : draft.opt(option.optString("id")) : option.opt("current_value");
                    if (typed(option, value)) return choiceLabel(ui, option, value);
                }
            }
        }
        return ui.t(partition == Partition.PERMISSION ? "Default" : "Agent default");
    }

    static JSONObject validateDirectoryResponse(Object response) throws IOException {
        if (!(response instanceof JSONObject)) throw new IOException("Invalid agent configuration catalog");
        JSONObject value = (JSONObject) response;
        String source = value.optString("source"); JSONArray options = value.optJSONArray("config_options");
        if (!(source.equals("candidate") || source.equals("confirmed") || source.equals("unavailable")) || options == null
                || source.equals("unavailable") && options.length() != 0) throw new IOException("Invalid agent configuration catalog");
        Set<String> ids = new HashSet<>();
        for (int i = 0; i < options.length(); i++) {
            JSONObject option = options.optJSONObject(i);
            if (option == null || !(option.opt("id") instanceof String) || option.optString("id").isEmpty() || !ids.add(option.optString("id"))
                    || !option.has("current_value") || !(option.opt("name") instanceof String)
                    || !(option.optString("type").equals("select") || option.optString("type").equals("boolean"))
                    || source.equals("candidate") && !option.isNull("current_value")
                    || source.equals("confirmed") && !typed(option, option.opt("current_value")))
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
        return value;
    }
}
