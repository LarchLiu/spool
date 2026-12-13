package com.cloudgeek.spool.android;

import android.widget.Button;
import android.widget.CheckBox;
import android.widget.LinearLayout;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONObject;

/** 仅显式准备和配置会启动 Agent；读取状态不会执行请求。 */
final class NativeAgentConfigMenu extends LinearLayout {
    interface Actions {
        void prepare(Consumer<Exception> done);
        void change(JSONObject settings, Consumer<Exception> done);
    }
    private final NativeUi ui;
    private final Actions actions;
    private final Consumer<Exception> failed;
    private JSONObject state;
    private boolean busy, enabled;
    private String shown = "";
    NativeAgentConfigMenu(NativeUi ui, JSONObject state, boolean enabled, Actions actions, Consumer<Exception> failed) {
        super(ui.context);
        this.ui = ui; this.actions = actions; this.failed = failed;
        setOrientation(VERTICAL);
        setContentDescription(ui.t("Agent settings"));
        bind(state, enabled);
    }
    void bind(JSONObject value, boolean enabled) {
        String next = String.valueOf(value) + "|" + enabled;
        this.state = value; this.enabled = enabled;
        if (next.equals(shown)) return;
        shown = next;
        render();
    }
    private void invoke(Consumer<Consumer<Exception>> operation) {
        if (busy || !enabled) return;
        busy = true; render();
        operation.accept(error -> {
            busy = false; render();
            if (error != null) failed.accept(error);
        });
    }
    private void render() {
        removeAllViews();
        Button prepare = ui.button(ui.t("Prepare agent"), false, () -> invoke(actions::prepare));
        prepare.setEnabled(enabled && !busy); addView(prepare);
        // Agent 升级后可能不再提供已保存的配置 ID，甚至不再声明配置能力。
        Button clear = ui.quietButton(ui.t("Clear saved agent settings"), () -> invoke(done -> actions.change(new JSONObject(), done)));
        clear.setEnabled(state != null && enabled && !busy); addView(clear);
        if (state == null) return;
        if (state.optString("status").equals("auth_required")) addView(ui.text(ui.t("Agent authentication required"), 12, ui.muted));
        if (!state.optString("error").isEmpty()) addView(ui.text(state.optString("error"), 12, ui.error));
        if (state.optString("cleanup").equals("process-group-limited")) {
            addView(ui.text(ui.t("Limited process cleanup"), 12, ui.muted));
            addView(ui.text(ui.t("Detached agent processes cannot be fully cleaned up."), 11, ui.muted));
        }
        JSONObject capabilities = state.optJSONObject("capabilities");
        if (capabilities == null || !capabilities.optBoolean("config")) return;
        JSONArray options = state.optJSONArray("config_options");
        if (options == null) return;
        for (int i = 0; i < options.length(); i++) {
            JSONObject option = options.optJSONObject(i);
            if (option == null || option.optString("id").isEmpty()) continue;
            String id = option.optString("id"), name = option.optString("name", id);
            Object current = option.opt("current_value");
            if (option.optString("type").equals("boolean") && current instanceof Boolean) {
                CheckBox checkbox = new CheckBox(ui.context);
                checkbox.setText(name); checkbox.setTextColor(ui.text); checkbox.setChecked((Boolean) current);
                checkbox.setEnabled(enabled && !busy);
                checkbox.setOnCheckedChangeListener((button, checked) -> invoke(done -> actions.change(settings(id, checked), done)));
                addView(checkbox);
            } else if (option.optString("type").equals("select") && current instanceof String) {
                addView(ui.text(name, 12, ui.text));
                JSONArray choices = option.optJSONArray("options");
                if (choices == null) continue;
                for (int j = 0; j < choices.length(); j++) {
                    JSONObject choice = choices.optJSONObject(j);
                    if (choice == null || !(choice.opt("value") instanceof String)) continue;
                    String value = choice.optString("value"), group = choice.optString("group");
                    String label = (group.isEmpty() ? "" : group + " · ") + choice.optString("name", value);
                    Button button = ui.quietButton(label, () -> invoke(done -> actions.change(settings(id, value), done)));
                    button.setSelected(value.equals(current));
                    button.setContentDescription(name + ": " + label);
                    button.setEnabled(enabled && !busy && !value.equals(current));
                    addView(button);
                }
            }
            if (!option.optString("description").isEmpty()) addView(ui.text(option.optString("description"), 11, ui.muted));
        }
    }
    private static JSONObject settings(String id, Object value) {
        JSONObject result = new JSONObject();
        try { result.put(id, value); } catch (org.json.JSONException error) { throw new IllegalArgumentException(error); }
        return result;
    }
}
