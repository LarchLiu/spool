package com.cloudgeek.spool.android;

import android.view.Gravity;
import android.view.MotionEvent;
import android.view.View;
import android.view.ViewGroup;
import android.view.ViewParent;
import android.widget.FrameLayout;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import java.util.ArrayList;
import java.util.List;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONObject;

/** Reusable native counterpart of Web AgentModelMenu, with independent agent rail and model list scrolling. */
// 依赖 NativeUi、模型目录和业务选择回调，仅程序化构造，不支持 XML 布局加载。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeAgentModelMenu extends LinearLayout {
    private final NativeDomainPresentation chrome;
    private final NativeUi ui;
    private JSONArray agents;
    private final String currentBackend;
    private final boolean remote, standalone;
    private final Consumer<NativeModelSelection> change;
    private NativeModelSelection selection;
    private final NativeModelSelection.Memory memory;
    final LinearLayout browser;
    final ScrollView agentRail;
    final ScrollView catalog;
    private NativeAgentConfigMenu agentConfigSettings, previewSettings;
    private Consumer<String> preview;
    private String previewBackend = "", requestedPreview = "";
    private boolean renderedAgentConfigOptions;
    private String activeBackend = "";
    private String renderedBackend = "";
    private String renderedAgents = "";
    private int renderVersion;

    void bindAgentConfig(NativeAgentConfigMenu settings) {
        if (agentConfigSettings == settings) { refreshAgentConfig(); return; }
        agentConfigSettings = settings; render();
    }
    void previewAgentConfig(Consumer<String> callback) { preview = callback; notifyPreview(); }
    void bindAgentConfigPreview(String backend, NativeAgentConfigMenu settings) {
        if (backend.equals(previewBackend) && settings == previewSettings) { refreshAgentConfig(); return; }
        previewBackend = backend; previewSettings = settings; render();
    }
    void refreshAgentConfig() { if (renderedAgentConfigOptions != selectedAgentConfigOptions()) render(); }
    private NativeAgentConfigMenu displayedSettings() {
        return activeBackend.equals(selection.backend) ? agentConfigSettings : activeBackend.equals(previewBackend) ? previewSettings : null;
    }
    private boolean selectedAgentConfigOptions() {
        NativeAgentConfigMenu settings = displayedSettings();
        return NativeAgentPresentation.supportsAgentConfig(activeBackend) && settings != null && settings.hasModelChoices();
    }
    private void notifyPreview() {
        String target = NativeAgentPresentation.supportsAgentConfig(activeBackend) && !activeBackend.equals(selection.backend) ? activeBackend : "";
        if (preview != null && !target.equals(requestedPreview)) { requestedPreview = target; preview.accept(target); }
    }

    NativeAgentModelMenu(NativeUi ui, JSONArray agents, NativeModelSelection selection,
            String currentBackend, Consumer<NativeModelSelection> change) {
        this(ui, agents, selection, currentBackend, false, change);
    }

    NativeAgentModelMenu(NativeUi ui, JSONArray agents, NativeModelSelection selection,
            String currentBackend, boolean remote, Consumer<NativeModelSelection> change) {
        this(ui, agents, selection, currentBackend, remote, new NativeModelSelection.Memory(), change);
    }

    NativeAgentModelMenu(NativeUi ui, JSONArray agents, NativeModelSelection selection,
            String currentBackend, boolean remote, NativeModelSelection.Memory memory, Consumer<NativeModelSelection> change) {
        this(ui, agents, selection, currentBackend, remote, false, memory, change);
    }

    static NativeAgentModelMenu forExplicitSelection(NativeUi ui, JSONArray agents, Consumer<NativeModelSelection> change) {
        return new NativeAgentModelMenu(ui, agents, new NativeModelSelection("", "", ""), "", false, true,
                new NativeModelSelection.Memory(), change);
    }

    private NativeAgentModelMenu(NativeUi parent, JSONArray agents, NativeModelSelection selection,
            String currentBackend, boolean remote, boolean standalone, NativeModelSelection.Memory memory,
            Consumer<NativeModelSelection> change) {
        super(parent.context);
        chrome = new NativeDomainPresentation(parent, this);
        NativeUi ui = chrome.ui;
        this.ui = ui;
        this.agents = agents;
        this.selection = selection;
        this.activeBackend = selection.backend;
        this.memory = memory;
        memory.remember(selection);
        this.currentBackend = currentBackend;
        this.remote = remote;
        this.standalone = standalone;
        this.change = change;
        setOrientation(VERTICAL);
        setPadding(ui.dp(15), ui.dp(15), ui.dp(15), ui.dp(15)); NativeDomainPresentation.find(ui).padding(this, 15, 15);
        setContentDescription(ui.t("Choose agent and model"));
        agentRail = independentScrollColumn(ui);
        agentRail.setContentDescription(ui.t("Agents"));
        catalog = independentScrollColumn(ui);
        browser = ui.row();
        browser.setGravity(Gravity.TOP);
        browser.setBaselineAligned(false);
        LinearLayout.LayoutParams railParams = new LinearLayout.LayoutParams(-2, -2);
        railParams.setMarginEnd(ui.dp(10));
        browser.addView(agentRail, railParams);
        LinearLayout.LayoutParams dividerParams = new LinearLayout.LayoutParams(ui.dp(1), -1);
        browser.addView(ui.divider(), dividerParams);
        LinearLayout.LayoutParams listParams = new LinearLayout.LayoutParams(0, -2, 1);
        listParams.setMarginStart(ui.dp(10));
        browser.addView(catalog, listParams);
        render();
    }

    // 仅协调独立滚动，不消费点击；ScrollView 保留读屏滚动，目录按钮保留键盘与点击操作。
    @android.annotation.SuppressLint("ClickableViewAccessibility")
    private static ScrollView independentScrollColumn(NativeUi ui) {
        ScrollView scroll = new ScrollView(ui.context) {
            @Override protected void onMeasure(int widthSpec, int heightSpec) {
                int limit = ui.dp(240);
                int mode = MeasureSpec.getMode(heightSpec);
                int size = MeasureSpec.getSize(heightSpec);
                int capped = mode == MeasureSpec.UNSPECIFIED ? MeasureSpec.makeMeasureSpec(limit, MeasureSpec.AT_MOST)
                        : MeasureSpec.makeMeasureSpec(Math.min(size, limit), MeasureSpec.AT_MOST);
                super.onMeasure(widthSpec, capped);
            }
        };
        scroll.setVerticalScrollBarEnabled(false);
        scroll.setDefaultFocusHighlightEnabled(false);
        scroll.setNestedScrollingEnabled(true);
        scroll.setOnTouchListener(new View.OnTouchListener() {
            private ViewParent lockedParent;
            @Override public boolean onTouch(View view, MotionEvent event) {
                int action = event.getActionMasked();
                if (action == MotionEvent.ACTION_DOWN) {
                    lockedParent = view.getParent();
                    if (lockedParent != null) lockedParent.requestDisallowInterceptTouchEvent(true);
                } else if (action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_CANCEL) {
                    ViewParent parent = view.getParent();
                    if (parent != null) parent.requestDisallowInterceptTouchEvent(false);
                    if (lockedParent != null && lockedParent != parent) lockedParent.requestDisallowInterceptTouchEvent(false);
                    lockedParent = null;
                }
                return false;
            }
        });
        return scroll;
    }

    static String effortLabel(NativeUi ui, String value) {
        switch (value) {
            case "none": return ui.t("None");
            case "minimal": return ui.t("Minimal");
            case "low": return ui.t("Low");
            case "medium": return ui.t("Medium");
            case "high": return ui.t("High");
            case "xhigh": return ui.t("Extra High");
            case "max": return ui.t("Max");
            default: return value.isEmpty() ? ui.t("Default") : value;
        }
    }

    void bind(NativeModelSelection value) {
        selection = value;
        if (!value.backend.isEmpty()) activeBackend = value.backend;
        memory.remember(value);
        render();
    }

    void bindAgents(JSONArray value) {
        if (renderedAgents.equals(String.valueOf(value))) { agents = value; refreshAgentConfig(); return; }
        agents = value; render();
    }

    private boolean isAvailable(JSONObject agent) {
        String backend = agent.optString("backend");
        return NativeAgentPresentation.available(agent) && NativeAgentPresentation.compatibleBackend(currentBackend, backend);
    }

    private String statusText(JSONObject agent) {
        return !agent.optBoolean("enabled") ? ui.t("Disabled")
                : !agent.optBoolean("installed") ? ui.t("Not installed") : "";
    }

    private JSONObject resolveActiveAgent() {
        JSONObject bySelection = null, firstAvailable = null, first = null;
        for (int i = 0; i < agents.length(); i++) {
            JSONObject agent = agents.optJSONObject(i);
            if (agent == null) continue;
            String backend = agent.optString("backend");
            boolean available = isAvailable(agent);
            if (backend.equals(activeBackend) && (available || backend.equals(selection.backend))) return agent;
            if (bySelection == null && !selection.backend.isEmpty() && backend.equals(selection.backend)) bySelection = agent;
            if (firstAvailable == null && available) firstAvailable = agent;
            if (first == null) first = agent;
        }
        return bySelection != null ? bySelection : firstAvailable != null ? firstAvailable : first;
    }

    private void render() {
        ++renderVersion;
        renderedAgents = String.valueOf(agents);
        int railScrollY = agentRail.getScrollY();
        int listScrollY = catalog.getScrollY();
        JSONObject activeAgent = resolveActiveAgent();
        String nextBackend = activeAgent == null ? "" : activeAgent.optString("backend");
        boolean switchedAgent = !nextBackend.equals(renderedBackend);
        activeBackend = nextBackend;
        renderedBackend = nextBackend;
        renderedAgentConfigOptions = selectedAgentConfigOptions();
        NativeAgentConfigMenu settings = displayedSettings();
        // 重建前解除两个模型容器的绑定，隐藏菜单不能把模型行填进思考等级区。
        if (agentConfigSettings != null) agentConfigSettings.renderModelChoicesInto(null);
        if (previewSettings != null) previewSettings.renderModelChoicesInto(null);

        detach(agentConfigSettings);
        detach(previewSettings);
        removeAllViews();
        agentRail.removeAllViews();
        catalog.removeAllViews();

        LinearLayout railItems = ui.column();
        JSONObject chosen = new JSONObject();
        for (int i = 0; i < agents.length(); i++) {
            JSONObject agent = agents.optJSONObject(i);
            if (agent == null) continue;
            String backend = agent.optString("backend");
            if (backend.equals(selection.backend)) chosen = NativeModelSelection.model(agent, selection.model);
            boolean available = isAvailable(agent);
            boolean viewing = backend.equals(activeBackend);
            boolean selectedBackend = backend.equals(selection.backend);
            String name = NativeAgentPresentation.name(agent);
            String status = statusText(agent);
            String label = status.isEmpty() ? name : name + " · " + status;

            FrameLayout tab = new FrameLayout(ui.context);
            tab.setBackground(ui.states(viewing ? ui.selected : 0, 9, 0, ui.selected, 0)); chrome.paint(tab, next -> { WebPalette palette = next.palette; tab.setBackground(ui.states(tab.isSelected() ? palette.selected : 0, chrome.corner(next, 9), 0, palette.selected, 0)); });
            ImageView icon = new ImageView(ui.context);
            icon.setImageDrawable(NativeIcons.drawable(ui.context, NativeAgentPresentation.icon(backend), viewing ? ui.text : ui.muted, ui.dp(18)));
            icon.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
            tab.addView(icon, new FrameLayout.LayoutParams(ui.dp(18), ui.dp(18), Gravity.CENTER));
            if (selectedBackend && !viewing) {
                View dot = new View(ui.context);
                dot.setBackground(ui.shape(ui.text, 3, 0)); NativeDomainPresentation.find(ui).paint(dot, next -> dot.setBackground(ui.shape(next.palette.text, NativeDomainPresentation.find(ui).corner(next, 3), 0)));
                dot.setAlpha(.55f);
                dot.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
                FrameLayout.LayoutParams dotParams = new FrameLayout.LayoutParams(ui.dp(5), ui.dp(5), Gravity.END | Gravity.BOTTOM);
                dotParams.setMarginEnd(ui.dp(4));
                dotParams.bottomMargin = ui.dp(4);
                tab.addView(dot, dotParams);
            }
            tab.setContentDescription(label);
            tab.setTooltipText(label);
            tab.setTag("agent-tab:" + backend);
            tab.setFocusable(true);
            tab.setDefaultFocusHighlightEnabled(false);
            tab.setSelected(viewing);
            tab.setEnabled(available);
            tab.setAlpha(available ? 1f : .35f);
            NativePopover.checkableButtonAccessibility(tab);
            tab.setOnClickListener(view -> {
                if (!view.isEnabled()) return;
                activeBackend = backend;
                catalog.scrollTo(0, 0);
                render();
            });
            LinearLayout.LayoutParams tabParams = new LinearLayout.LayoutParams(ui.dp(36), ui.dp(36));
            if (i > 0) tabParams.topMargin = ui.dp(4);
            railItems.addView(tab, tabParams);
        }
        agentRail.addView(railItems);

        LinearLayout modelsColumn = ui.column();
        LinearLayout agentConfigModelHost = null;
        if (activeAgent != null) {
            String backend = activeAgent.optString("backend");
            boolean available = isAvailable(activeAgent);
            LinearLayout heading = ui.row();
            heading.setPadding(ui.dp(10), ui.dp(2), ui.dp(10), 0); NativeDomainPresentation.find(ui).padding(heading, 2, 0);
            TextView label = NativeDomainPresentation.find(ui).label(NativeAgentPresentation.name(activeAgent), "text.label");

            heading.addView(label, new LinearLayout.LayoutParams(0, -2, 1));
            heading.addView(NativeDomainPresentation.find(ui).label(statusText(activeAgent), "text.secondary"));
            LinearLayout.LayoutParams headingParams = new LinearLayout.LayoutParams(-1, -2);
            headingParams.bottomMargin = ui.dp(7);
            modelsColumn.addView(heading, headingParams);
            if (remote) {
                JSONObject summary = activeAgent.optJSONObject("summary");
                if (summary != null && !summary.optString("text").isEmpty()) {
                    TextView note = NativeDomainPresentation.find(ui).label(summary.optString("text"), "text.secondary");
                    note.setPadding(ui.dp(10), 0, ui.dp(10), ui.dp(6)); NativeDomainPresentation.find(ui).padding(note, 0, 6);
                    modelsColumn.addView(note);
                }
            }
            // 当前 Agent 的真实配置已提供选择器，不再勾选一个不会更新配置的默认模型行。
            if (renderedAgentConfigOptions) {
                if (settings == agentConfigSettings) {
                    agentConfigModelHost = ui.column();
                    modelsColumn.addView(agentConfigModelHost, new LinearLayout.LayoutParams(-1, -2));
                }
            } else {
                List<JSONObject> models = new ArrayList<>();
                JSONObject data = activeAgent.optJSONObject("catalog");
                // 动态模型选项由 Agent 设置中的 config_options 提供。
                JSONArray entries = data == null || NativeAgentPresentation.supportsAgentConfig(backend) ? null : data.optJSONArray("models");
                boolean discovered = false;
                if (entries != null) for (int j = 0; j < entries.length(); j++) {
                    JSONObject entry = entries.optJSONObject(j);
                    if (entry == null || standalone && entry.optString("model").isBlank()) continue;
                    discovered |= entry.optString("model").equals(selection.model);
                    models.add(entry);
                }
                if (!NativeAgentPresentation.supportsAgentConfig(backend) && !standalone && backend.equals(selection.backend) && !selection.model.isEmpty() && !discovered)
                    models.add(0, NativeModelSelection.entry(selection.model));
                if (models.isEmpty() && (!standalone || entries == null || entries.length() == 0)) models.add(new JSONObject());
                for (JSONObject entry : models) {
                    String id = entry.optString("model");
                    boolean active = backend.equals(selection.backend) && id.equals(selection.model);
                    JSONObject summary = entry.optJSONObject("summary");
                    String description = remote ? summary == null ? entry.optString("description") : summary.optString("text", entry.optString("description")) : "";
                    LinearLayout row = NativePopover.modelOptionRow(ui,
                            entry.optString("displayName", id.isEmpty() ? NativeAgentPresentation.supportsAgentConfig(backend) ? NativeAgentConfig.defaultLabel(ui, backend) : ui.t("CLI default") : id),
                            description, remote, active, () -> {
                                if (!isAvailable(activeAgent)) return;
                                selection = standalone && id.isEmpty() ? new NativeModelSelection(backend, "", "") : memory.choose(activeAgent, id);
                                memory.remember(selection);
                                change.accept(selection);
                                render();
                            });
                    row.setEnabled(available);
                    row.setAlpha(available ? 1 : .45f);
                    modelsColumn.addView(row, new LinearLayout.LayoutParams(-1, -2));
                }
            }
        }
        if (settings == agentConfigSettings && settings != null) settings.renderModelChoicesInto(agentConfigModelHost);
        else if (settings != null) {
            settings.renderModelChoicesInto(settings);
            modelsColumn.addView(settings, new LinearLayout.LayoutParams(-1, -2));
        }
        catalog.addView(modelsColumn);
        addView(browser, new LinearLayout.LayoutParams(-1, -2));
        restoreScroll(agentRail, railScrollY);
        int nextListScrollY = switchedAgent ? 0 : listScrollY;
        restoreScroll(catalog, nextListScrollY);

        // 预览 DSH 时，不能把尚未切换的旧 Agent 思考控件带入新目录。
        boolean viewingDSH = "deepseek-harness".equals(activeBackend);
        List<String> levels = NativeAgentPresentation.supportsAgentConfig(selection.backend) || viewingDSH
                ? java.util.Collections.emptyList() : NativeModelSelection.levels(selection.backend, chosen);
        if (!levels.isEmpty()) {
            int selected = Math.max(0, levels.indexOf(selection.effort));
            NativeReasoningSlider.addSection(ui, this, effortLabel(ui, selection.effort), "", "",
                    ui.t(selection.backend.equals("claude") ? "Default" : "Less"), ui.t("More"),
                    levels.size(), selected, true, progress -> {
                        selection = selection.withEffort(levels.get(progress));
                        memory.remember(selection);
                        change.accept(selection);
                        return effortLabel(ui, selection.effort);
                    });
        } else if (!viewingDSH && !NativeAgentPresentation.supportsAgentConfig(selection.backend) && (!selection.backend.isEmpty() || !standalone)) note(ui.t("This model has no adjustable reasoning level."));
        if (activeBackend.equals(selection.backend) && NativeAgentPresentation.supportsAgentConfig(selection.backend) && agentConfigSettings != null)
            addView(agentConfigSettings, new LinearLayout.LayoutParams(-1, -2));
        notifyPreview();
    }

    private void restoreScroll(ScrollView scroll, int position) {
        int beforeLayout = scroll.getScrollY(), version = renderVersion;
        // 已排队的恢复不能覆盖之后的渲染、手势、键盘或调用者滚动。
        scroll.post(() -> { if (version == renderVersion && scroll.getScrollY() == beforeLayout) scroll.scrollTo(0, position); });
    }

    private static void detach(View view) {
        if (view != null && view.getParent() instanceof ViewGroup) ((ViewGroup) view.getParent()).removeView(view);
    }

    private void note(String value) {
        TextView note = NativeDomainPresentation.find(ui).label(value, "text.secondary");

        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2);
        params.topMargin = ui.dp(10);
        addView(note, params);
    }
}
