package com.cloudgeek.spool.android;

import android.view.MotionEvent;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import java.util.ArrayList;
import java.util.List;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONObject;

/** Reusable native counterpart of Web AgentModelMenu, including an independently scrolling catalog. */
final class NativeAgentModelMenu extends LinearLayout {
    private final NativeUi ui;
    private JSONArray agents;
    private final String currentBackend;
    private final boolean remote, standalone;
    private final Consumer<NativeModelSelection> change;
    private NativeModelSelection selection;
    private final NativeModelSelection.Memory memory;
    final ScrollView catalog;
    private NativeAgentConfigMenu acpSettings;
    private boolean renderedACPOptions;

    void bindACPSettings(NativeAgentConfigMenu settings) { acpSettings = settings; render(); }
    void refreshACPSettings() { if (renderedACPOptions != selectedACPOptions()) render(); }
    private boolean selectedACPOptions() { return NativeAgentPresentation.isACP(selection.backend) && acpSettings != null && acpSettings.hasModelChoices(); }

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

    private NativeAgentModelMenu(NativeUi ui, JSONArray agents, NativeModelSelection selection,
            String currentBackend, boolean remote, boolean standalone, NativeModelSelection.Memory memory,
            Consumer<NativeModelSelection> change) {
        super(ui.context);
        this.ui = ui;
        this.agents = agents;
        this.selection = selection;
        this.memory = memory;
        memory.remember(selection);
        this.currentBackend = currentBackend;
        this.remote = remote;
        this.standalone = standalone;
        this.change = change;
        setOrientation(VERTICAL);
        setPadding(ui.dp(15), ui.dp(17), ui.dp(15), ui.dp(15));
        setContentDescription(ui.t("Choose agent and model"));
        catalog = new ScrollView(ui.context) {
            @Override protected void onMeasure(int widthSpec, int heightSpec) {
                super.onMeasure(widthSpec, MeasureSpec.makeMeasureSpec(ui.dp(240), MeasureSpec.AT_MOST));
            }
        };
        catalog.setVerticalScrollBarEnabled(false);
        catalog.setDefaultFocusHighlightEnabled(false);
        catalog.setNestedScrollingEnabled(true);
        catalog.setOnTouchListener((view, event) -> {
            if (event.getActionMasked() == MotionEvent.ACTION_DOWN) view.getParent().requestDisallowInterceptTouchEvent(true);
            else if (event.getActionMasked() == MotionEvent.ACTION_UP || event.getActionMasked() == MotionEvent.ACTION_CANCEL)
                view.getParent().requestDisallowInterceptTouchEvent(false);
            return false;
        });
        render();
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

    void bind(NativeModelSelection value) { selection = value; memory.remember(value); render(); }

    void bindAgents(JSONArray value) { agents = value; render(); }

    private void render() {
        renderedACPOptions = selectedACPOptions();
        int scrollY = catalog.getScrollY();
        removeAllViews();
        catalog.removeAllViews();
        LinearLayout groups = ui.column();
        LinearLayout acpModelHost = null;
        JSONObject chosen = new JSONObject();
        for (int i = 0; i < agents.length(); i++) {
            JSONObject agent = agents.optJSONObject(i);
            if (agent == null) continue;
            String backend = agent.optString("backend");
            if (backend.equals(selection.backend)) chosen = NativeModelSelection.model(agent, selection.model);
            if (i > 0) {
                LinearLayout.LayoutParams border = new LinearLayout.LayoutParams(-1, ui.dp(1));
                border.topMargin = ui.dp(10);
                border.bottomMargin = ui.dp(10);
                groups.addView(ui.divider(), border);
            }
            LinearLayout heading = ui.row();
            heading.setPadding(ui.dp(7), 0, ui.dp(7), 0);
            heading.addView(ui.decorativeIcon(NativeAgentPresentation.icon(backend), 14));
            TextView label = ui.text(NativeAgentPresentation.name(agent), 11, ui.muted);
            ui.typography(label, 11, ui.muted, 700);
            LinearLayout.LayoutParams title = new LinearLayout.LayoutParams(0, -2, 1);
            title.setMarginStart(ui.dp(7));
            heading.addView(label, title);
            boolean available = NativeAgentPresentation.available(agent) && (currentBackend.isEmpty() || currentBackend.equals(backend)
                    || NativeAgentPresentation.nativeAgent(currentBackend) && NativeAgentPresentation.nativeAgent(backend));
            heading.addView(ui.text(!agent.optBoolean("enabled") ? ui.t("Disabled")
                    : !agent.optBoolean("installed") ? ui.t("Not installed") : "", 11, ui.muted));
            LinearLayout.LayoutParams headingParams = new LinearLayout.LayoutParams(-1, -2);
            headingParams.bottomMargin = ui.dp(7);
            groups.addView(heading, headingParams);
            if (remote) {
                JSONObject summary = agent.optJSONObject("summary");
                if (summary != null && !summary.optString("text").isEmpty()) groups.addView(ui.text(summary.optString("text"), 11, ui.muted));
            }
            // 当前 ACP 的真实配置已提供选择器，不再勾选一个不会更新配置的默认模型行。
            if (renderedACPOptions && backend.equals(selection.backend)) {
                acpModelHost = ui.column();
                groups.addView(acpModelHost, new LinearLayout.LayoutParams(-1, -2));
                continue;
            }
            List<JSONObject> models = new ArrayList<>();
            JSONObject data = agent.optJSONObject("catalog");
            // ACP 的模型选项由 Agent 设置中的 config_options 提供。
            JSONArray entries = data == null || NativeAgentPresentation.isACP(backend) ? null : data.optJSONArray("models");
            boolean discovered = false;
            if (entries != null) for (int j = 0; j < entries.length(); j++) {
                JSONObject entry = entries.optJSONObject(j);
                if (entry == null || standalone && entry.optString("model").isBlank()) continue;
                discovered |= entry.optString("model").equals(selection.model);
                models.add(entry);
            }
            if (!NativeAgentPresentation.isACP(backend) && !standalone && backend.equals(selection.backend) && !selection.model.isEmpty() && !discovered)
                models.add(0, NativeModelSelection.entry(selection.model));
            if (models.isEmpty() && (!standalone || entries == null || entries.length() == 0)) models.add(new JSONObject());
            for (JSONObject entry : models) {
                String id = entry.optString("model");
                boolean active = backend.equals(selection.backend) && id.equals(selection.model);
                JSONObject summary = entry.optJSONObject("summary");
                String description = remote ? summary == null ? entry.optString("description") : summary.optString("text", entry.optString("description")) : "";
                LinearLayout row = NativePopover.modelOptionRow(ui,
                        entry.optString("displayName", id.isEmpty() ? ui.t(NativeAgentPresentation.isACP(backend) ? "Agent default" : "CLI default") : id),
                        description, remote, active, () -> {
                            selection = standalone && id.isEmpty() ? new NativeModelSelection(backend, "", "") : memory.choose(agent, id);
                            memory.remember(selection);
                            change.accept(selection);
                            render();
                        });
                row.setEnabled(available);
                row.setAlpha(available ? 1 : .45f);
                groups.addView(row, new LinearLayout.LayoutParams(-1, -2));
            }
        }
        if (acpSettings != null) acpSettings.renderModelChoicesInto(acpModelHost);
        catalog.addView(groups);
        addView(catalog, new LinearLayout.LayoutParams(-1, -2));
        catalog.post(() -> catalog.scrollTo(0, scrollY));
        List<String> levels = NativeAgentPresentation.isACP(selection.backend) ? java.util.Collections.emptyList() : NativeModelSelection.levels(selection.backend, chosen);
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
        } else if (!NativeAgentPresentation.isACP(selection.backend) && (!selection.backend.isEmpty() || !standalone)) note(ui.t("This model has no adjustable reasoning level."));
        if (!standalone) {
            if (NativeAgentPresentation.isACP(selection.backend) && acpSettings != null)
                addView(acpSettings, new LinearLayout.LayoutParams(-1, -2));
            if (!NativeAgentPresentation.isACP(selection.backend)) note(ui.t("Applies to the next message. Context is preserved."));
            if (!remote && NativeAgentPresentation.nativeAgent(selection.backend)) note(ui.t(!currentBackend.isEmpty() && !currentBackend.equals(selection.backend)
                    ? "The next message creates a new chat with the selected agent and converted context."
                    : "Only sending with another agent creates a new chat. The original chat stays unchanged."));
        }
    }

    private void note(String value) {
        TextView note = ui.text(value, 10, ui.muted);
        ui.fixedLineHeight(note, 1.7f);
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2);
        params.topMargin = ui.dp(10);
        addView(note, params);
    }
}
