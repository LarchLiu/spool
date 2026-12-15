package com.cloudgeek.spool.android;

import android.view.View;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.util.LinkedHashSet;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONObject;

/** 使用 Agent 的真实配置；候选选择保留在本地，直到首次实际发送。 */
final class NativeAgentConfigMenu extends LinearLayout {
    interface Actions {
        void change(JSONObject settings, Consumer<Exception> done);
        default void resetDraft(Consumer<Exception> done) { done.accept(new IllegalStateException("Local draft reset is not available")); }
        default void resetDraft(String id, Consumer<Exception> done) { done.accept(new IllegalStateException("Local draft reset is not available")); }
        default void retry() {}
    }

    private final NativeUi ui;
    private final String backend;
    private final NativeAcpConfig.Partition partition;
    private final Actions actions;
    private final Consumer<Exception> failed;
    private final NativePopover popover;
    private JSONObject state, directory, draft = new JSONObject(), missing = new JSONObject();
    private boolean busy, invoking, enabled, loading, stale, externalModelChoices, modelChoicesOnly;
    LinearLayout modelChoicesHost;
    private String operationError = "", error = "", shown = "", structure = "";
    private final Map<String, ThinkingSection> thinkingSections = new LinkedHashMap<>();

    private static final class ThinkingSection {
        final LinearLayout host, feedback;
        final NativeReasoningSlider slider;
        ThinkingSection(LinearLayout host, LinearLayout feedback, NativeReasoningSlider slider) {
            this.host = host; this.feedback = feedback; this.slider = slider;
        }
    }

    NativeAgentConfigMenu(NativeUi ui, NativePopover popover, String backend, NativeAcpConfig.Partition partition,
            JSONObject state, boolean enabled, Actions actions, Consumer<Exception> failed) {
        super(ui.context);
        this.ui = ui; this.popover = popover; this.backend = backend; this.partition = partition;
        this.actions = actions; this.failed = failed;
        setOrientation(VERTICAL);
        setContentDescription(ui.t(partition == NativeAcpConfig.Partition.PERMISSION ? "Permissions" : "Agent settings"));
        bind(state, null, new JSONObject(), false, "", enabled);
    }

    void draftStale(boolean value) { if (stale != value) { stale = value; render(); } }

    void bind(JSONObject value, boolean enabled) {
        bind(value, directory, draft, loading, error, enabled);
    }

    void bind(JSONObject value, JSONObject directory, JSONObject draft, boolean loading, String error, boolean enabled) {
        bind(value, directory, draft, new JSONObject(), loading, error, enabled);
    }

    void bind(JSONObject value, JSONObject directory, JSONObject draft, JSONObject missing, boolean loading, String error, boolean enabled) {
        String nextStructure = String.valueOf(value) + "|" + directory + "|" + loading + "|" + error + "|" + enabled;
        String next = nextStructure + "|" + draft + "|" + missing;
        boolean preserveInputs = !busy && nextStructure.equals(structure);
        this.state = value; this.directory = directory; this.draft = draft; this.missing = missing;
        this.loading = loading; this.error = error; this.enabled = enabled;
        if (next.equals(shown)) return;
        shown = next; structure = nextStructure;
        render(preserveInputs);
    }

    boolean hasConfigOptions() { return options().length() > 0; }

    boolean hasModelChoices() {
        if (stale && partition == NativeAcpConfig.Partition.MODEL) return true;
        JSONArray options = options();
        for (int i = 0; i < options.length(); i++) {
            JSONObject option = options.optJSONObject(i);
            if (option != null && "model".equals(NativeAcpConfig.category(backend, option))
                    && ("boolean".equals(option.optString("type"))
                    || "select".equals(option.optString("type")) && NativeAcpConfig.selectChoices(option).length() > 0)) return true;
        }
        return false;
    }

    /** Lets NativeAgentModelMenu own the container where ACP model rows render without cross-tree reparenting. */
    void renderModelChoicesInto(LinearLayout host) {
        externalModelChoices = true; modelChoicesHost = host;
        render();
    }

    /** 预览隐藏思考等级；模型、速度和其他设置均在右侧目录列。 */
    void modelChoicesOnly() { modelChoicesOnly = true; render(); }

    private JSONArray options() { return NativeAcpConfig.partitionOptions(backend, partition, state, directory); }

    private boolean pending() {
        JSONArray options = options();
        for (int i = 0; i < options.length(); i++) {
            if (draft != null && draft.has(options.optJSONObject(i).optString("id"))) return true;
        }
        return false;
    }

    private boolean candidate() {
        return !NativeAcpConfig.confirmed(state) && directory != null && "candidate".equals(directory.optString("source"));
    }

    private boolean localDraft() { return candidate() || state == null || !state.optBoolean("connected"); }

    private void invoke(boolean local, Consumer<Consumer<Exception>> operation) {
        if (invoking || busy || !enabled) return;
        operationError = ""; invoking = true;
        // 本地回调可能同步绑定 composer；整个过程保持输入控件挂载。
        if (!local) { busy = true; render(); }
        operation.accept(failure -> {
            invoking = false; busy = false;
            if (failure != null) operationError = failure.getMessage() == null ? failure.toString() : failure.getMessage();
            render(local);
            if (failure != null) failed.accept(failure);
        });
    }

    private LinearLayout row(String title, String description, boolean selected, Runnable click) {
        LinearLayout row = popover.optionRow(title, description, selected, click);
        row.setMinimumHeight(ui.dp(48)); row.setEnabled(enabled && !busy); row.setAlpha(row.isEnabled() ? 1f : .45f);
        addView(row, new LinearLayout.LayoutParams(-1, -2));
        return row;
    }

    private void resetRow(String title, String id) { resetRow(this, title, id); }

    private void resetRow(LinearLayout target, String title, String id) {
        LinearLayout row = popover.optionRow(title, "", false, () -> resetDraft(id));
        row.setTag("config:" + id + ":clear");
        row.setEnabled(enabled && !busy && (stale && id == null || id != null && missing.has(id) || NativeAcpConfig.editable(state, directory)));
        row.setAlpha(row.isEnabled() ? 1f : .45f);
        target.addView(row, new LinearLayout.LayoutParams(-1, -2));
    }

    private void resetDraft(String id) {
        if (!(stale && id == null || id != null && missing.has(id)) && !NativeAcpConfig.editable(state, directory)) return;
        invoke(true, done -> {
            Consumer<Exception> reset = failure -> {
                done.accept(failure);
                if (failure == null && partition == NativeAcpConfig.Partition.PERMISSION) popover.dismiss();
            };
            if (id == null) actions.resetDraft(reset); else actions.resetDraft(id, reset);
        });
    }

    private void heading(String title) {
        TextView heading = ui.text(title, 11, ui.muted);
        ui.typography(heading, 11, ui.muted, 700);
        heading.setPadding(ui.dp(8), ui.dp(10), ui.dp(8), ui.dp(6));
        addView(heading);
    }

    private void render() { render(false); }

    private void render(boolean preserveInputs) {
        if (!preserveInputs) { thinkingSections.clear(); removeAllViews(); }
        else for (int i = getChildCount() - 1; i >= 0; i--) {
            View child = getChildAt(i);
            if (thinkingSections.values().stream().noneMatch(section -> section.host == child)) removeViewAt(i);
        }
        if (modelChoicesHost != null) modelChoicesHost.removeAllViews();
        JSONArray options = options();
        if (partition == NativeAcpConfig.Partition.PERMISSION) {
            LinearLayout heading = ui.row(); heading.setPadding(ui.dp(9), ui.dp(9), ui.dp(9), ui.dp(9));
            TextView title = ui.text(ui.t("Permissions"), 12, ui.text);
            ui.preciseText(title, true); ui.typography(title, 12, ui.text, 700); ui.normalFallbackLineSpacing(title);
            heading.addView(title, new LinearLayout.LayoutParams(0, -2, 1));
            TextView agent = ui.text(NativeAgentPresentation.name(backend), 10, ui.subtle);
            ui.normalFallbackLineSpacing(agent); ui.preciseText(agent, true); heading.addView(agent);
            addView(heading);
        }
        if (loading) addView(ui.text(ui.t("Loading agent settings…"), 12, ui.muted));
        if (busy) addView(ui.text(ui.t("Saving…"), 12, ui.muted));
        if (!error.isEmpty()) {
            addView(ui.text(ui.t("Could not load agent settings") + " · " + error, 12, ui.error));
            row(ui.t("Retry"), "", false, actions::retry);
        }
        if (!operationError.isEmpty()) addView(ui.text(operationError, 12, ui.error));
        if (state != null) {
            if ("auth_required".equals(state.optString("status"))) addView(ui.text(ui.t("Agent authentication required"), 12, ui.muted));
            // 准备／执行失败由原操作反馈，不能当成模型或权限目录的错误重复展示。
        }
        if (stale && partition == NativeAcpConfig.Partition.PERMISSION) {
            addView(ui.text(ui.t("Agent settings changed. Choose settings again."), 12, ui.error));
            resetRow(ui.t("Clear selection"), null);
        } else if (stale) {
            LinearLayout target = externalModelChoices ? modelChoicesHost : this;
            if (target != null) {
                LinearLayout reset = NativePopover.modelOptionRow(ui, ui.t("Agent default"), "", false, false, () -> resetDraft(null));
                reset.setEnabled(enabled && !busy); reset.setAlpha(reset.isEnabled() ? 1f : .45f);
                target.addView(reset, new LinearLayout.LayoutParams(-1, -2));
            }
        }
        if (options.length() == 0) {
            if (!stale && !externalModelChoices && partition != NativeAcpConfig.Partition.PERMISSION) heading(ui.t("Agent default"));
            if (!loading) addView(ui.text(ui.t("Configuration not discovered yet"), 12, ui.muted));
        } else {
            for (int i = 0; i < options.length(); i++) {
                JSONObject option = options.optJSONObject(i);
                if (option == null || option.optString("id").isEmpty()) continue;
                String id = option.optString("id"), category = NativeAcpConfig.category(backend, option);
                if (partition == NativeAcpConfig.Partition.PERMISSION) {
                    if (options.length() > 1) heading(option.optString("name", id));
                    choices(this, option, false, false);
                    invalidFeedback(this, option);
                } else if (category.equals("model") && ("select".equals(option.optString("type")) || "boolean".equals(option.optString("type")))) {
                    LinearLayout target = externalModelChoices ? modelChoicesHost : this;
                    if (target == null) continue;
                    choices(target, option, true, false);
                    Object current = current(option);
                    invalidFeedback(target, option);
                    if ("select".equals(option.optString("type")) && NativeAcpConfig.typed(option, current) && NativeAcpConfig.choiceIndex(option, current) < 0)
                        addView(ui.text(NativeAcpConfig.choiceLabel(ui, option, current), 11, ui.muted));
                } else if (modelChoicesOnly && category.equals("thought_level")) {
                    continue;
                } else if (category.equals("thought_level")) {
                    thinking(option);
                } else {
                    heading(option.optString("name", id));
                    choices(this, option, false, true);
                    invalidFeedback(this, option);
                }
            }
        }
        if (!stale) missing.keys().forEachRemaining(id -> {
            addView(ui.text(id + " · " + ui.t("Unknown: {value}", "value", String.valueOf(missing.opt(id))), 11, ui.error));
            resetRow(ui.t("Clear selection"), id);
        });
        if (partition == NativeAcpConfig.Partition.PERMISSION && !stale && pending()) resetRow(ui.t("Clear selection"), null);
    }

    private boolean invalidDraft(JSONObject option) {
        String id = option.optString("id");
        return !stale && draft != null && draft.has(id) && !NativeAcpConfig.validChoice(option, draft.opt(id));
    }

    private void invalidFeedback(LinearLayout target, JSONObject option) {
        if (!invalidDraft(option)) return;
        String id = option.optString("id");
        target.addView(ui.text(option.optString("name", id) + " · "
                + ui.t("Unknown: {value}", "value", String.valueOf(draft.opt(id))), 11, ui.error));
    }

    private Object current(JSONObject option) {
        // 与 Web optionValue 一致：陈旧的待提交值不属于当前选项时回退确认值，不能退化成列表。
        Object value = stale || draft == null ? null : draft.opt(option.optString("id"));
        return NativeAcpConfig.validChoice(option, value) ? value : candidate() ? null : option.opt("current_value");
    }

    private String details(JSONObject option, String description) {
        String id = option.optString("id");
        if (!stale && draft != null && draft.has(id) && NativeAcpConfig.typed(option, option.opt("current_value"))) {
            String confirmed = ui.t("Confirmed: {value}", "value", NativeAcpConfig.choiceLabel(ui, option, option.opt("current_value")));
            return description.isEmpty() ? confirmed : description + " · " + confirmed;
        }
        return description;
    }

    private void choice(LinearLayout target, JSONObject option, String name, String description, Object value, boolean model) {
        boolean active = value == null ? !NativeAcpConfig.typed(option, current(option)) : value.equals(current(option));
        String detail = details(option, description);
        Runnable click = () -> { if (value == null) resetDraft(option.optString("id")); else choose(option.optString("id"), value); };
        View row = model ? NativePopover.modelOptionRow(ui, name, detail, false, active, click)
                : partition == NativeAcpConfig.Partition.PERMISSION ? popover.permissionOptionRow(name, description, active, click)
                : popover.optionRow(name, description, active, click);
        row.setTag("config:" + option.optString("id") + ":" + (value == null ? "default" : value));
        row.setTooltipText(detail.isEmpty() ? null : detail);
        if (!detail.isEmpty()) row.setContentDescription(name + ", " + detail);
        NativePopover.checkableButtonAccessibility(row);
        row.setEnabled(enabled && !busy && NativeAcpConfig.editable(state, directory)); row.setAlpha(row.isEnabled() ? 1f : .45f);
        target.addView(row, new LinearLayout.LayoutParams(-1, -2));
    }

    private void choices(LinearLayout target, JSONObject option, boolean model, boolean generic) {
        String type = option.optString("type");
        if (generic && !option.optString("description").isEmpty()) target.addView(ui.text(option.optString("description"), 11, ui.muted));
        if (!type.equals("select") && !type.equals("boolean")) return;
        if (partition != NativeAcpConfig.Partition.PERMISSION && !(model && stale)
                && (candidate() || !stale && draft != null && draft.has(option.optString("id")))) {
            boolean hasConfirmed = !candidate() && NativeAcpConfig.typed(option, option.opt("current_value"));
            choice(target, option, ui.t(hasConfirmed ? "Clear selection" : "Agent default"), "", null, model);
        }
        if ("boolean".equals(type)) {
            for (boolean value : new boolean[] {true, false}) choice(target, option, ui.t(value ? "On" : "Off"), "", value, model);
        } else {
            JSONArray choices = NativeAcpConfig.selectChoices(option);
            String previousGroup = "";
            for (int i = 0; i < choices.length(); i++) {
                JSONObject choice = choices.optJSONObject(i);
                String group = choice.optString("group");
                if (!group.equals(previousGroup) && !group.isEmpty()) {
                    TextView heading = ui.text(group, 11, ui.muted);
                    heading.setPadding(ui.dp(model ? 10 : 8), ui.dp(10), ui.dp(8), ui.dp(6)); target.addView(heading);
                }
                previousGroup = group;
                choice(target, option, choice.optString("name", choice.optString("value")), choice.optString("description"), choice.optString("value"), model);
            }
        }
    }

    private void thinking(JSONObject option) {
        JSONArray choices = NativeAcpConfig.selectChoices(option);
        LinkedHashSet<String> groups = new LinkedHashSet<>();
        for (int i = 0; i < choices.length(); i++) groups.add(choices.optJSONObject(i).optString("group"));
        Object value = current(option);
        int index = NativeAcpConfig.choiceIndex(option, value);
        boolean candidate = candidate();
        boolean unspecified = candidate && (value == null || value == JSONObject.NULL);
        if (!"select".equals(option.optString("type")) || choices.length() < 2 || groups.size() > 1 || index < 0 && !unspecified) {
            LinearLayout.LayoutParams border = new LinearLayout.LayoutParams(-1, ui.dp(1));
            border.topMargin = ui.dp(13); border.bottomMargin = ui.dp(13); addView(ui.divider(), border);
            heading(option.optString("name", ui.t("Thought level")));
            if ("select".equals(option.optString("type")) && index < 0)
                addView(ui.text(NativeAcpConfig.choiceLabel(ui, option, current(option)), 13, ui.muted));
            choices(this, option, false, false);
            invalidFeedback(this, option);
            return;
        }
        int offset = candidate ? 1 : 0;
        String first = candidate ? ui.t("Agent default") : choices.optJSONObject(0).optString("name", choices.optJSONObject(0).optString("value"));
        String last = choices.optJSONObject(choices.length() - 1).optString("name", choices.optJSONObject(choices.length() - 1).optString("value"));
        String id = option.optString("id");
        boolean editable = enabled && !busy && NativeAcpConfig.editable(state, directory);
        ThinkingSection section = thinkingSections.get(id);
        if (section == null) {
            LinearLayout host = ui.column(), feedback = ui.column();
            NativeReasoningSlider slider = NativeReasoningSlider.addSection(ui, host, NativeAcpConfig.choiceLabel(ui, option, value),
                    option.optString("name", ui.t("Thought level")), details(option, ""), first, last,
                    choices.length() + offset, index + offset, editable, progress -> {
                        if (candidate && progress == 0) resetDraft(id);
                        else choose(id, choices.optJSONObject(progress - offset).optString("value"));
                        return null;
                    });
            host.addView(feedback, new LinearLayout.LayoutParams(-1, -2));
            section = new ThinkingSection(host, feedback, slider); thinkingSections.put(id, section);
            addView(host, new LinearLayout.LayoutParams(-1, -2));
        } else {
            // 调整兄弟视图顺序，不移除等级区域或中断焦点与触摸追踪。
            bringChildToFront(section.host);
            section.slider.bindValue(NativeAcpConfig.choiceLabel(ui, option, value), details(option, ""), index + offset, editable);
            section.feedback.removeAllViews();
        }
        invalidFeedback(section.feedback, option);
        if (!stale && draft != null && draft.has(id) && (!candidate || invalidDraft(option)))
            resetRow(section.feedback, ui.t("Clear selection"), id);
    }

    private void choose(String id, Object value) {
        if (!NativeAcpConfig.editable(state, directory)) return;
        JSONObject settings = NativeChatState.copy(draft);
        NativeChatState.put(settings, id, value);
        // 已连接会话只更新一个真实配置 ID；未连接会话保留全部本地选择。
        if (!localDraft() && value != null) settings = NativeChatState.put(new JSONObject(), id, value);
        JSONObject selected = settings;
        invoke(localDraft(), done -> actions.change(selected, failure -> {
            done.accept(failure);
            if (failure == null && partition == NativeAcpConfig.Partition.PERMISSION) popover.dismiss();
        }));
    }
}
