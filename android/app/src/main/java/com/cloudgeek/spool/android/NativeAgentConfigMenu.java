package com.cloudgeek.spool.android;

import android.view.View;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.util.Iterator;
import java.util.LinkedHashSet;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.Set;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONObject;

/** 使用 Agent 的真实配置；候选选择保留在本地，直到首次实际发送。 */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeAgentConfigMenu extends LinearLayout {
    private final NativeDomainPresentation chrome;
    interface Actions {
        void change(JSONObject settings, Consumer<Exception> done);
        default void resetDraft(String id, Consumer<Exception> done) { done.accept(new IllegalStateException("Local draft reset is not available")); }
        default void retry() {}
    }

    private final NativeUi ui;
    private String backend;
    private final NativeAgentConfig.Partition partition;
    private final Actions actions;
    private final Consumer<Exception> failed;
    private final NativePopover popover;
    private JSONObject state, directory, draft = new JSONObject(), applying = new JSONObject();
    private boolean busy, saving, invoking, enabled, loading, externalModelChoices, modelChoicesOnly;
    LinearLayout modelChoicesHost;
    private String operationError = "", error = "", shown = "";
    private final Map<String, ThinkingSection> thinkingSections = new LinkedHashMap<>();
    private record ModelRowKey(String id, Object value) {}
    private final Map<ModelRowKey, LinearLayout> modelRows = new LinkedHashMap<>();
    private final Map<String, TextView> modelHeadings = new LinkedHashMap<>();
    private final Set<ModelRowKey> keptModels = new LinkedHashSet<>();
    private final Set<String> keptHeadings = new LinkedHashSet<>();
    private TextView status;

    private boolean currentDirectory() { return !"deepseek-harness".equals(backend) || !loading && error.isEmpty(); }

    private void placeModelView(LinearLayout target, View view) {
        if (view.getParent() != target) {
            if (view.getParent() instanceof android.view.ViewGroup parent) parent.removeView(view);
            target.addView(view, new LinearLayout.LayoutParams(-1, -2));
        } else target.bringChildToFront(view);
    }

    private static final class ThinkingSection {
        final LinearLayout host, feedback;
        final NativeReasoningSlider slider;
        final String signature;
        ThinkingSection(LinearLayout host, LinearLayout feedback, NativeReasoningSlider slider, String signature) {
            this.host = host; this.feedback = feedback; this.slider = slider; this.signature = signature;
        }
    }

    NativeAgentConfigMenu(NativeUi parent, NativePopover popover, String backend, NativeAgentConfig.Partition partition,
            JSONObject state, boolean enabled, Actions actions, Consumer<Exception> failed) {
        super(parent.context);
        chrome = new NativeDomainPresentation(parent, this);
        NativeUi ui = chrome.ui;
        this.ui = ui; this.popover = popover; this.backend = backend; this.partition = partition;
        this.actions = actions; this.failed = failed;
        setOrientation(VERTICAL);
        setContentDescription(ui.t(partition == NativeAgentConfig.Partition.PERMISSION ? "Permissions" : "Agent settings"));
        bind(state, null, new JSONObject(), false, "", enabled);
    }

    String currentBackend() { return backend; }

    void setBackend(String value) {
        if (backend == null ? value == null : backend.equals(value)) return;
        backend = value;
        // The rendered rows carry backend-specific categories and defaults.
        // Force the next bind to rebuild them rather than reuse the old backend UI.
        shown = "";
        render();
    }

    void bind(JSONObject value, boolean enabled) {
        bind(value, directory, draft, loading, error, enabled);
    }

    void bind(JSONObject value, JSONObject directory, JSONObject draft, boolean loading, String error, boolean enabled) {
        bind(value, directory, draft, new JSONObject(), loading, error, enabled, false);
    }

    void bind(JSONObject value, JSONObject directory, JSONObject draft, JSONObject applying, boolean loading, String error, boolean enabled, boolean saving) {
        JSONObject schema = "deepseek-harness".equals(backend) && partition == NativeAgentConfig.Partition.MODEL
                && draft != null && draft.has("model") ? null : value;
        JSONObject normalized = "deepseek-harness".equals(backend) && (loading || !error.isEmpty()) ? NativeChatState.copy(draft)
                : NativeAgentConfig.normalizedChoices(schema, loading || !error.isEmpty() ? null : directory, draft);
        JSONObject nextApplying = applying == null ? new JSONObject() : NativeChatState.copy(applying);
        String next = String.valueOf(value) + "|" + directory + "|" + loading + "|" + error + "|" + enabled + "|" + saving + "|" + normalized + "|" + nextApplying;
        this.state = value; this.directory = directory; this.draft = normalized; this.applying = nextApplying;
        this.loading = loading; this.error = error; this.enabled = enabled; this.saving = saving;
        if (next.equals(shown)) return;
        shown = next;
        render();
    }

    boolean hasConfigOptions() { return options().length() > 0; }

    boolean hasModelChoices() {
        JSONArray options = options();
        for (int i = 0; i < options.length(); i++) {
            JSONObject option = options.optJSONObject(i);
            if (option != null && "model".equals(NativeAgentConfig.category(backend, option))
                    && ("boolean".equals(option.optString("type"))
                    || "select".equals(option.optString("type")) && (NativeAgentConfig.selectChoices(option).length() > 0
                    || option.opt("current_value") instanceof String))) return true;
        }
        return false;
    }

    /** Lets NativeAgentModelMenu own the container where agent model rows render without cross-tree reparenting. */
    void renderModelChoicesInto(LinearLayout host) {
        externalModelChoices = true; modelChoicesHost = host;
        render();
    }

    /** 预览隐藏思考等级；模型、速度和其他设置均在右侧目录列。 */
    void modelChoicesOnly() { modelChoicesOnly = true; render(); }

    private boolean modelDraft() { return "deepseek-harness".equals(backend) && partition == NativeAgentConfig.Partition.MODEL; }
    private JSONObject schemaState() { return modelDraft() && draft.has("model") ? null : state; }
    private JSONArray options() { return NativeAgentConfig.partitionOptions(backend, partition, schemaState(), directory, !modelDraft() || !draft.has("model")); }

    private boolean validSchemaChoice(String id, Object value) {
        if (!NativeAgentConfig.schemaKnown(schemaState(), directory)) return NativeAgentConfig.validChoice(option(id), value);
        JSONArray options = NativeAgentConfig.schemaOptions(schemaState(), directory);
        for (int i = 0; i < options.length(); i++) {
            JSONObject option = options.optJSONObject(i);
            if (option != null && id.equals(option.optString("id"))) return NativeAgentConfig.validChoice(option, value);
        }
        return false;
    }

    private boolean candidate() {
        return !NativeAgentConfig.schemaKnown(schemaState(), null) && directory != null && "candidate".equals(directory.optString("source"));
    }

    private boolean localDraft() {
        return modelDraft() || state == null || !state.optBoolean("connected")
                || !"deepseek-harness".equals(backend) && candidate();
    }

    private void invoke(boolean local, Consumer<Consumer<Exception>> operation) {
        if (invoking || busy || !enabled || !currentDirectory()) return;
        operationError = ""; invoking = true;
        // 整个过程按签名保留思考等级滑块挂载，避免触摸拖动或焦点被销毁。
        if (!local) { busy = true; render(); }
        operation.accept(failure -> {
            invoking = false; busy = false;
            if (failure != null) operationError = failure.getMessage() == null ? failure.toString() : failure.getMessage();
            render();
            if (failure != null) failed.accept(failure);
        });
    }

    private LinearLayout row(String title, String description, boolean selected, Runnable click) {
        LinearLayout row = popover.optionRow(title, description, selected, click);
        row.setMinimumHeight(ui.dp(48)); row.setEnabled(enabled && !busy); row.setAlpha(row.isEnabled() ? 1f : .45f);
        addView(row, new LinearLayout.LayoutParams(-1, -2));
        return row;
    }

    private void resetDraft(String id) {
        JSONObject option = option(id);
        if (!candidate() && (option == null || !NativeAgentConfig.typed(option, option.opt("current_value")))) return;
        invoke(true, done -> actions.resetDraft(id, failure -> {
            done.accept(failure);
            if (failure == null && partition == NativeAgentConfig.Partition.PERMISSION) popover.dismiss();
        }));
    }

    private JSONObject option(String id) {
        JSONArray options = options();
        for (int i = 0; i < options.length(); i++) {
            JSONObject option = options.optJSONObject(i);
            if (option != null && id.equals(option.optString("id"))) return option;
        }
        return null;
    }

    private void heading(String title) {
        TextView heading = NativeDomainPresentation.find(ui).label(title, "text.label");

        heading.setPadding(ui.dp(8), ui.dp(10), ui.dp(8), ui.dp(6)); NativeDomainPresentation.find(ui).padding(heading, 10, 6);
        addView(heading);
    }

    private void render() {
        for (int i = getChildCount() - 1; i >= 0; i--) {
            View child = getChildAt(i);
            if (child != status && !modelRows.containsValue(child) && !modelHeadings.containsValue(child)
                    && thinkingSections.values().stream().noneMatch(section -> section.host == child)) removeViewAt(i);
        }
        Set<String> kept = new LinkedHashSet<>();
        keptModels.clear(); keptHeadings.clear();
        JSONArray options = options();
        if (partition == NativeAgentConfig.Partition.PERMISSION) {
            LinearLayout heading = ui.row(); heading.setPadding(ui.dp(9), ui.dp(9), ui.dp(9), ui.dp(9)); NativeDomainPresentation.find(ui).padding(heading, 9, 9);
            TextView title = NativeDomainPresentation.find(ui).label(ui.t("Permissions"), "text.heading.sm");
            ui.preciseText(title, true);
            heading.addView(title, new LinearLayout.LayoutParams(0, -2, 1));
            TextView agent = NativeDomainPresentation.find(ui).label(NativeAgentPresentation.name(backend), "text.secondary");
             ui.preciseText(agent, true); heading.addView(agent);
            addView(heading);
        }
        if (partition == NativeAgentConfig.Partition.MODEL) {
            // 状态留在模型目录外；模型与思考后台保存不插入或预留 Saving… 空行。
            if (status == null) {
                status = NativeDomainPresentation.find(ui).label("", "text.secondary"); status.setSingleLine(true);
                status.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
                status.setMinimumHeight(ui.dp(20)); addView(status, new LinearLayout.LayoutParams(-1, -2));
            }
            status.setText(ui.t(loading ? "Loading agent settings…" : ""));
            status.setVisibility(status.getText().length() == 0 ? View.GONE : View.VISIBLE);
        } else {
            if (loading) addView(NativeDomainPresentation.find(ui).label(ui.t("Loading agent settings…"), "text.secondary"));
            if ((busy || saving) && !"deepseek-harness".equals(backend)) addView(NativeDomainPresentation.find(ui).label(ui.t("Saving…"), "text.secondary"));
        }
        if (!error.isEmpty()) {
            addView(NativeDomainPresentation.find(ui).error(ui.t("Could not load agent settings") + " · " + error));
            row(ui.t("Retry"), "", false, actions::retry);
        }
        if (!operationError.isEmpty()) addView(NativeDomainPresentation.find(ui).error(operationError));
        if (state != null) {
            if ("auth_required".equals(state.optString("status"))) addView(NativeDomainPresentation.find(ui).label(ui.t("Agent authentication required"), "text.secondary"));
            // 准备／执行失败由原操作反馈，不能当成模型或权限目录的错误重复展示。
        }
        if (options.length() == 0) {
            if (!externalModelChoices && partition != NativeAgentConfig.Partition.PERMISSION) heading(NativeAgentConfig.defaultLabel(ui, backend));
            if (!loading) addView(NativeDomainPresentation.find(ui).label(ui.t("Configuration not discovered yet"), "text.secondary"));
        } else {
            for (int i = 0; i < options.length(); i++) {
                JSONObject option = options.optJSONObject(i);
                if (option == null || option.optString("id").isEmpty()) continue;
                String id = option.optString("id"), category = NativeAgentConfig.category(backend, option);
                if (partition == NativeAgentConfig.Partition.PERMISSION) {
                    if (options.length() > 1) heading(option.optString("name", id));
                    choices(this, option, false, false);
                } else if (category.equals("model") && ("select".equals(option.optString("type")) || "boolean".equals(option.optString("type")))) {
                    LinearLayout target = externalModelChoices ? modelChoicesHost : this;
                    if (target == null) continue;
                    choices(target, option, true, false);
                } else if (modelChoicesOnly && category.equals("thought_level")) {
                    continue;
                } else if (category.equals("thought_level")) {
                    thinking(option, kept);
                } else {
                    heading(option.optString("name", id));
                    choices(this, option, false, true);
                }
            }
        }
        modelRows.entrySet().removeIf(entry -> {
            if (keptModels.contains(entry.getKey())) return false;
            if (entry.getValue().getParent() instanceof android.view.ViewGroup parent) parent.removeView(entry.getValue());
            return true;
        });
        modelHeadings.entrySet().removeIf(entry -> {
            if (keptHeadings.contains(entry.getKey())) return false;
            if (entry.getValue().getParent() instanceof android.view.ViewGroup parent) parent.removeView(entry.getValue());
            return true;
        });
        if (status != null) bringChildToFront(status);
        for (Iterator<Map.Entry<String, ThinkingSection>> it = thinkingSections.entrySet().iterator(); it.hasNext(); ) {
            Map.Entry<String, ThinkingSection> entry = it.next();
            if (!kept.contains(entry.getKey())) {
                removeView(entry.getValue().host);
                it.remove();
            }
        }
    }

    private Object current(JSONObject option) {
        // 与 Web optionValue 一致：优先展示正在应用的值，陈旧的待提交值不属于当前选项时回退确认值。
        String id = option.optString("id");
        Object pending = applying != null && applying.has(id) ? applying.opt(id) : draft == null ? null : draft.opt(id);
        return NativeAgentConfig.validChoice(option, pending) && validSchemaChoice(id, pending) ? pending : option.opt("current_value");
    }

    private String details(JSONObject option, String description) {
        String id = option.optString("id");
        if (draft != null && draft.has(id) && NativeAgentConfig.typed(option, option.opt("current_value"))) {
            String confirmed = ui.t("Confirmed: {value}", "value", NativeAgentConfig.choiceLabel(ui, backend, option, option.opt("current_value")));
            return description.isEmpty() ? confirmed : description + " · " + confirmed;
        }
        return description;
    }

    private void choice(LinearLayout target, JSONObject option, String name, String description, Object value, boolean model) {
        boolean baseline = value != null && value.equals(option.opt("current_value"));
        boolean active = value == null ? !NativeAgentConfig.typed(option, current(option)) : value.equals(current(option));
        String detail = details(option, description);
        Runnable click = () -> { if (value == null || baseline && (localDraft() || !NativeAgentConfig.editable(state, directory) || !validSchemaChoice(option.optString("id"), value))) resetDraft(option.optString("id")); else choose(option.optString("id"), value); };
        ModelRowKey key = new ModelRowKey(option.optString("id"), value);
        String tag = "config:" + key.id() + ":" + (value == null ? "default" : model && "default".equals(value) ? "string:default" : value);
        View row;
        if (model) {
            LinearLayout existing = modelRows.get(key);
            if (existing == null) {
                existing = NativePopover.modelOptionRow(ui, name, detail, false, true, click);
                LinearLayout item = existing; chrome.paint(item, next -> { WebPalette palette = next.palette; item.setBackground(ui.states(item.isSelected() ? palette.selected : 0, chrome.corner(next, 7), 0, palette.selected, 0)); }); modelRows.put(key, existing);
            }
            // ID/value 保持行身份；选中图标预留宽度，焦点与触摸目标不卸载。
            ((TextView) existing.getChildAt(0)).setText(name);
            existing.getChildAt(1).setVisibility(active ? View.VISIBLE : View.INVISIBLE);
            existing.setSelected(active);
            existing.setBackground(ui.states(active ? ui.selected : 0, chrome.corner(chrome.snapshot(), 7), 0, ui.selected, 0));
            existing.setOnClickListener(view -> { if (view.isEnabled() && currentDirectory()) click.run(); });
            keptModels.add(key); row = existing;
        } else row = partition == NativeAgentConfig.Partition.PERMISSION ? popover.permissionOptionRow(name, description, active, click)
                : popover.optionRow(name, description, active, click);
        row.setTag(tag);
        row.setTooltipText(detail.isEmpty() ? null : detail);
        row.setContentDescription(detail.isEmpty() ? name : name + ", " + detail);
        NativePopover.checkableButtonAccessibility(row);
        boolean actionable = enabled && !busy && currentDirectory() && (baseline || NativeAgentConfig.editable(state, directory)
                && (value == null || validSchemaChoice(option.optString("id"), value)));
        boolean preserveFocus = model && ("deepseek-harness".equals(backend)
                || (busy || saving) && currentDirectory() && NativeAgentConfig.editable(state, directory));
        if (preserveFocus) {
            // 原生 setEnabled(false) 会清掉键盘焦点并闪烁灰显；保留焦点，用无障碍禁用语义和事件守卫阻止操作。
            row.setFocusableInTouchMode(true); row.setEnabled(true);
            row.setOnClickListener(view -> { if (actionable && currentDirectory()) click.run(); });
            row.setAccessibilityDelegate(new View.AccessibilityDelegate() {
                @Override public void onInitializeAccessibilityNodeInfo(View view, android.view.accessibility.AccessibilityNodeInfo info) {
                    super.onInitializeAccessibilityNodeInfo(view, info);
                    info.setClassName("android.widget.Button"); info.setCheckable(true); info.setChecked(view.isSelected()); info.setEnabled(actionable);
                    if (!actionable) info.removeAction(android.view.accessibility.AccessibilityNodeInfo.AccessibilityAction.ACTION_CLICK);
                }
            });
        } else row.setEnabled(actionable);
        row.setAlpha(preserveFocus ? 1f : actionable ? 1f : .45f);
        if (model) placeModelView(target, row); else target.addView(row, new LinearLayout.LayoutParams(-1, -2));
    }

    private void choices(LinearLayout target, JSONObject option, boolean model, boolean generic) {
        String type = option.optString("type");
        if (generic && !option.optString("description").isEmpty()) target.addView(NativeDomainPresentation.find(ui).label(option.optString("description"), "text.secondary"));
        if (!type.equals("select") && !type.equals("boolean")) return;
        if ("select".equals(type) && option.opt("current_value") instanceof String
                && NativeAgentConfig.choiceIndex(option, option.opt("current_value")) < 0)
            choice(target, option, ui.t("Confirmed: {value}", "value", option.optString("current_value")), "", option.opt("current_value"), model);
        if (partition != NativeAgentConfig.Partition.PERMISSION && (candidate() || modelDraft()))
            choice(target, option, NativeAgentConfig.defaultLabel(ui, backend), "", null, model);
        if ("boolean".equals(type)) {
            for (boolean value : new boolean[] {true, false}) choice(target, option, ui.t(value ? "On" : "Off"), "", value, model);
        } else {
            JSONArray choices = NativeAgentConfig.selectChoices(option);
            String previousGroup = "";
            for (int i = 0; i < choices.length(); i++) {
                JSONObject choice = choices.optJSONObject(i);
                String group = choice.optString("group");
                if (!group.equals(previousGroup) && !group.isEmpty()) {
                    String key = option.optString("id") + "\u0000" + group;
                    TextView heading = model ? modelHeadings.get(key) : null;
                    if (heading == null) heading = NativeDomainPresentation.find(ui).label(group, "text.label");
                    heading.setPadding(ui.dp(model ? 10 : 8), ui.dp(10), ui.dp(8), ui.dp(6)); NativeDomainPresentation.find(ui).padding(heading, 10, 6);
                    if (model) { modelHeadings.put(key, heading); keptHeadings.add(key); placeModelView(target, heading); }
                    else target.addView(heading);
                }
                previousGroup = group;
                choice(target, option, choice.optString("name", choice.optString("value")), choice.optString("description"), choice.optString("value"), model);
            }
        }
    }

    private void thinking(JSONObject option, Set<String> kept) {
        JSONArray choices = NativeAgentConfig.selectChoices(option);
        LinkedHashSet<String> groups = new LinkedHashSet<>();
        for (int i = 0; i < choices.length(); i++) groups.add(choices.optJSONObject(i).optString("group"));
        Object value = current(option);
        int index = NativeAgentConfig.choiceIndex(option, value);
        boolean candidate = candidate();
        boolean unspecified = candidate && (value == null || value == JSONObject.NULL);
        boolean customBaseline = option.opt("current_value") instanceof String
                && NativeAgentConfig.choiceIndex(option, option.opt("current_value")) < 0;
        if (!"select".equals(option.optString("type")) || choices.length() < 2 || groups.size() > 1 || customBaseline || index < 0 && !unspecified) {
            LinearLayout.LayoutParams border = new LinearLayout.LayoutParams(-1, ui.dp(1));
            border.topMargin = ui.dp(13); border.bottomMargin = ui.dp(13); addView(ui.divider(), border);
            heading(option.optString("name", ui.t("Thought level")));
            choices(this, option, false, false);
            return;
        }
        int offset = candidate ? 1 : 0;
        String name = option.optString("name", ui.t("Thought level"));
        String first = candidate ? NativeAgentConfig.defaultLabel(ui, backend) : choices.optJSONObject(0).optString("name", choices.optJSONObject(0).optString("value"));
        String last = choices.optJSONObject(choices.length() - 1).optString("name", choices.optJSONObject(choices.length() - 1).optString("value"));
        String id = option.optString("id");
        String signature = candidate + "\u0000" + name + "\u0000" + first + "\u0000" + last + "\u0000" + choices;
        boolean editable = enabled && !busy && currentDirectory() && NativeAgentConfig.editable(state, directory);
        ThinkingSection section = thinkingSections.get(id);
        if (section == null || !section.signature.equals(signature) || section.host.getParent() != this) {
            if (section != null) removeView(section.host);
            LinearLayout host = ui.column(), feedback = ui.column();
            NativeReasoningSlider slider = NativeReasoningSlider.addSection(ui, host, NativeAgentConfig.choiceLabel(ui, backend, option, value),
                    name, details(option, ""), first, last,
                    choices.length() + offset, index + offset, editable, progress -> {
                        if (candidate && progress == 0) resetDraft(id);
                        else choose(id, choices.optJSONObject(progress - offset).optString("value"));
                        return null;
                    });
            host.addView(feedback, new LinearLayout.LayoutParams(-1, -2));
            section = new ThinkingSection(host, feedback, slider, signature); thinkingSections.put(id, section);
            addView(host, new LinearLayout.LayoutParams(-1, -2));
        } else {
            // 调整兄弟视图顺序，不移除等级区域或中断焦点与触摸追踪。
            bringChildToFront(section.host);
            section.slider.bindValue(NativeAgentConfig.choiceLabel(ui, backend, option, value), details(option, ""), index + offset, editable);
            section.feedback.removeAllViews();
        }
        kept.add(id);
    }

    private void choose(String id, Object value) {
        JSONObject option = option(id);
        if (localDraft() && option != null && value != null && value.equals(option.opt("current_value"))) {
            resetDraft(id); return;
        }
        if (!NativeAgentConfig.editable(state, directory) || !validSchemaChoice(id, value)) return;
        JSONObject settings = NativeChatState.copy(draft);
        NativeChatState.put(settings, id, value);
        // 已连接会话只更新一个真实配置 ID；未连接会话保留全部本地选择。
        if (!localDraft() && value != null) settings = NativeChatState.put(new JSONObject(), id, value);
        JSONObject selected = settings;
        invoke(localDraft(), done -> actions.change(selected, failure -> {
            done.accept(failure);
            if (failure == null && partition == NativeAgentConfig.Partition.PERMISSION) popover.dismiss();
        }));
    }
}
