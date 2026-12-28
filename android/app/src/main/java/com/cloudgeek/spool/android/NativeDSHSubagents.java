package com.cloudgeek.spool.android;

import android.view.View;
import android.widget.ArrayAdapter;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.Spinner;
import android.widget.TextView;
import java.util.HashMap;
import java.util.Map;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONObject;

/** Chat-level native child directory. Never infer ownership or completion from a task card. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeDSHSubagents extends LinearLayout {
    private final NativeDomainPresentation chrome;
    interface Actions {
        boolean current();
        void request(String path, JSONObject body, Consumer<JSONObject> done, Consumer<Exception> failed);
    }
    private final NativeUi ui;
    private final String chatID, rootID;
    private final Actions actions;
    private final Button toggle;
    private final LinearLayout content;
    private final Runnable poll = this::load;
    private final Map<String, String> notices = new HashMap<>();
    private static final class ModelDraft {
        final String source;
        String provider, model, effort;
        ModelDraft(JSONObject selected) {
            source = modelKey(selected);
            provider = selected == null ? "" : selected.optString("provider");
            model = selected == null ? "" : selected.optString("model");
            effort = selected == null ? "" : selected.optString("reasoning_effort");
        }
    }
    private final Map<String, ModelDraft> modelDrafts = new HashMap<>();
    private static String modelKey(JSONObject selected) {
        return selected == null ? "" : new JSONArray().put(selected.optString("provider")).put(selected.optString("model")).put(selected.optString("reasoning_effort")).toString();
    }
    private JSONObject tree;
    private String error = "", actionError = "";
    private boolean open, writable, pending, loading, disposed, unsupported;
    private int version;

    static boolean eligible(JSONObject chat) {
        JSONObject history = chat == null ? null : chat.optJSONObject("native_history");
        return chat != null && !chat.optString("id").isEmpty() && "deepseek-harness".equals(chat.optString("backend"))
                && !chat.optString("native_session_id").isEmpty() && history != null && !history.optString("source_id").isEmpty() && !chat.optBoolean("archived")
                && !chat.optBoolean("local_session") && !chat.optBoolean("automation_chat") && chat.optString("project_plugin").isEmpty()
                && (chat.optString("origin_kind").isEmpty() || "user".equals(chat.optString("origin_kind")));
    }
    static String title(JSONObject child) {
        String name = child.optString("name").trim(), label = child.optString("label").trim();
        return !name.isEmpty() && !label.isEmpty() ? name + " · " + label : !name.isEmpty() ? name : !label.isEmpty() ? label : child.optString("id");
    }
    static JSONObject modelBody(JSONObject choice, String effort) {
        JSONObject body = new JSONObject();
        NativeChatState.put(body, "provider", choice.optString("provider"));
        NativeChatState.put(body, "model", choice.optString("model"));
        effort = effort.trim();
        if (!effort.isEmpty() && !"default".equals(effort) && !effort.equals(choice.optString("default_effort")))
            NativeChatState.put(body, "reasoning_effort", effort);
        return body;
    }
    static String interruptNotice(JSONObject result, String childID) {
        if (result == null || !childID.equals(result.optString("child_session_id"))
                || !(result.opt("accepted") instanceof Boolean) || !(result.opt("stopped") instanceof Boolean))
            throw new IllegalArgumentException("Invalid subagent interrupt response");
        return result.optBoolean("stopped") ? "Subagent stopped" : result.optBoolean("accepted")
                ? "Stop requested; not yet confirmed" : "Subagent stop was not accepted";
    }
    private static boolean unsupported(Exception failure) {
        return failure instanceof MainActivity.ApiFailure && (((MainActivity.ApiFailure) failure).status == 404 || ((MainActivity.ApiFailure) failure).status == 405);
    }

    NativeDSHSubagents(NativeUi parent, String chatID, String rootID, Actions actions) {
        super(parent.context);
        chrome = new NativeDomainPresentation(parent, this);
        NativeUi ui = chrome.ui; this.ui = ui; this.chatID = chatID; this.rootID = rootID; this.actions = actions;
        setOrientation(VERTICAL); setPadding(ui.dp(12), ui.dp(4), ui.dp(12), ui.dp(8)); NativeDomainPresentation.find(ui).padding(this, 4, 8);
        toggle = NativeDomainPresentation.find(ui).quiet(ui.t("Subagents"), () -> {
            open = !open; render();
            if (open) load(); else removeCallbacks(poll);
        });
        ui.setButtonIcon(toggle, "bot", 15, false);
        toggle.setContentDescription(ui.t("Subagents"));
        addView(toggle);
        content = ui.column(); content.setPadding(ui.dp(12), ui.dp(8), ui.dp(12), ui.dp(8)); NativeDomainPresentation.find(ui).padding(content, 8, 8);
        content.setBackground(ui.shape(ui.input, 9, ui.borderStrong)); NativeDomainPresentation.find(ui).paint(content, next -> content.setBackground(ui.shape(next.palette.input, NativeDomainPresentation.find(ui).corner(next, 9), next.palette.borderStrong)));
        addView(content);
        setVisibility(GONE);
    }
    void start() { load(); }
    void writable(boolean value) { if (writable != value) { writable = value; render(); } }
    void dispose() { chrome.close(); disposed = true; ++version; removeCallbacks(poll); }
    private boolean current(int token) { return !disposed && token == version && actions.current(); }
    @Override protected void onDetachedFromWindow() { removeCallbacks(poll); super.onDetachedFromWindow(); }
    @Override protected void onAttachedToWindow() { super.onAttachedToWindow(); schedule(); }
    private void schedule() {
        removeCallbacks(poll);
        if (!disposed && !unsupported && open && isAttachedToWindow() && actions.current()) postDelayed(poll, 3000);
    }
    private String path(String child, String verb) {
        String base = "/chats/" + android.net.Uri.encode(chatID) + "/subagents";
        return child == null ? base : base + "/" + android.net.Uri.encode(child) + "/" + verb;
    }
    private void load() {
        if (disposed || unsupported || pending || loading || !actions.current()) return;
        removeCallbacks(poll); loading = true; final int token = ++version;
        actions.request(path(null, ""), null, result -> {
            if (!current(token)) return;
            loading = false;
            if (result == null || !rootID.equals(result.optString("root_session_id")) || result.optJSONArray("subagents") == null) {
                tree = null;
                error = ui.t("Could not load subagents");
            } else { tree = result; error = ""; }
            render(); schedule();
        }, failure -> {
            if (!current(token)) return;
            loading = false; unsupported = unsupported(failure);
            error = failure.getMessage() == null ? ui.t("Could not load subagents") : failure.getMessage();
            render(); schedule();
        });
    }
    private void render() {
        setVisibility(unsupported || tree == null && error.isEmpty() ? GONE : VISIBLE);
        JSONArray children = tree == null ? null : tree.optJSONArray("subagents");
        toggle.setText(NativeLocalPresentation.compose(ui, ui.t("Subagents"), children == null ? "" : " (" + children.length() + ")"));
        toggle.setSelected(open);
        content.setVisibility(open ? VISIBLE : GONE);
        if (!open) return;
        content.removeAllViews();
        Button refresh = NativeDomainPresentation.find(ui).quiet(ui.t("Refresh"), () -> { actionError = ""; load(); });
        ui.setButtonIcon(refresh, "refresh", 15, false); refresh.setEnabled(!pending && !loading);
        content.addView(refresh);
        String shownError = actionError.isEmpty() ? error : actionError;
        if (!shownError.isEmpty()) {
            TextView message = NativeDomainPresentation.find(ui).error(shownError); message.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
            content.addView(message);
        }
        if (children == null) { if (error.isEmpty()) content.addView(NativeDomainPresentation.find(ui).label(ui.t("Loading…"), "text.secondary")); return; }
        if (children.length() == 0) content.addView(NativeDomainPresentation.find(ui).label(ui.t("No subagents"), "text.secondary"));
        for (int i = 0; i < children.length(); i++) {
            JSONObject child = children.optJSONObject(i);
            if (child == null || child.optString("id").isEmpty()) continue;
            if (i > 0) content.addView(ui.divider());
            LinearLayout row = ui.column(); row.setPadding(0, ui.dp(10), 0, ui.dp(10)); content.addView(row);
            LinearLayout heading = ui.row(); heading.addView(ui.decorativeIcon("bot", 15));
            TextView name = NativeDomainPresentation.find(ui).label(title(child), "text.heading.sm");
            LayoutParams nameParams = new LayoutParams(0, -2, 1); nameParams.setMarginStart(ui.dp(7)); heading.addView(name, nameParams); row.addView(heading);
            boolean statusUnavailable = !child.optString("diagnostic").isEmpty() || "unknown".equals(child.optString("mode")) || "external".equals(child.optString("mode"));
            row.addView(NativeDomainPresentation.find(ui).label(statusUnavailable ? ui.t("Status unavailable") : NativeLocalPresentation.compose(ui, ui.t(child.optBoolean("running") ? "Running" : "Idle"), " · ", ui.t(child.optBoolean("active") ? "Active" : "Inactive")), "text.secondary"));
            row.addView(NativeDomainPresentation.find(ui).label(NativeLocalPresentation.compose(ui, child.optString("id"), " · ", child.optString("mode"), " · ", ui.t("Depth {depth}", "depth", child.optInt("depth"))), "text.secondary"));
            row.addView(NativeDomainPresentation.find(ui).label(NativeLocalPresentation.compose(ui, ui.t("Parent"), ": ", child.optString("parent_id")), "text.secondary"));
            JSONObject model = child.optJSONObject("model");
            if (model != null) row.addView(NativeDomainPresentation.find(ui).label(NativeLocalPresentation.compose(ui, ui.t("Model"), ": ", model.optString("provider"), " · ", model.optString("model"),
                    model.optString("reasoning_effort").isEmpty() ? "" : " · ", model.optString("reasoning_effort").isEmpty() ? "" : NativeAgentModelMenu.effortLabel(ui, model.optString("reasoning_effort"))), "text.secondary"));
            if (!child.optString("diagnostic").isEmpty()) row.addView(NativeDomainPresentation.find(ui).label(child.optString("diagnostic"), "text.secondary"));
            String notice = notices.get(child.optString("id"));
            if (notice != null) {
                TextView message = NativeDomainPresentation.find(ui).label(ui.t(notice), "text.secondary"); message.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE); row.addView(message);
            }
            if (Boolean.TRUE.equals(child.opt("can_interrupt"))) {
                Button stop = NativeDomainPresentation.find(ui).quiet(ui.t("Stop subagent"), () -> mutate(child, null));
                ui.setButtonIcon(stop, "stop", 15, false); stop.setContentDescription(NativeLocalPresentation.compose(ui, ui.t("Stop subagent"), ": ", title(child)));
                stop.setEnabled(writable && !pending); row.addView(stop);
            }
            JSONArray models = tree.optJSONArray("models");
            if (Boolean.TRUE.equals(child.opt("can_select_model")) && models != null && models.length() > 0) modelControl(row, child, models);
        }
    }
    private void modelControl(LinearLayout row, JSONObject child, JSONArray models) {
        java.util.List<JSONObject> choices = new java.util.ArrayList<>();
        java.util.List<String> labels = new java.util.ArrayList<>(); labels.add(ui.t("Select model"));
        JSONObject selected = child.optJSONObject("model"); int index = 0;
        ModelDraft saved = modelDrafts.get(child.optString("id"));
        if (saved == null || !saved.source.equals(modelKey(selected))) {
            saved = new ModelDraft(selected); modelDrafts.put(child.optString("id"), saved);
        }
        final ModelDraft draft = saved;
        for (int i = 0; i < models.length(); i++) {
            JSONObject choice = models.optJSONObject(i);
            if (choice == null || choice.optString("provider").isEmpty() || choice.optString("model").isEmpty()) continue;
            choices.add(choice); labels.add(choice.optString("provider_name", choice.optString("provider")) + " · " + choice.optString("name", choice.optString("model")));
            if (draft.provider.equals(choice.optString("provider")) && draft.model.equals(choice.optString("model"))) index = choices.size();
        }
        row.addView(NativeDomainPresentation.find(ui).label(ui.t("Model"), "text.secondary"));
        Spinner model = spinner(labels); model.setContentDescription(NativeLocalPresentation.compose(ui, ui.t("Model"), ": ", title(child))); model.setSelection(index); row.addView(model);
        row.addView(NativeDomainPresentation.find(ui).label(ui.t("Reasoning effort"), "text.secondary"));
        Spinner effort = spinner(java.util.Collections.singletonList(ui.t("Default"))); effort.setContentDescription(NativeLocalPresentation.compose(ui, ui.t("Reasoning effort"), ": ", title(child))); row.addView(effort);
        java.util.List<String> efforts = new java.util.ArrayList<>();
        Button save = NativeDomainPresentation.find(ui).quiet(ui.t("Select model"), () -> {
            int position = model.getSelectedItemPosition() - 1, effortIndex = effort.getSelectedItemPosition();
            if (position >= 0 && position < choices.size()) mutate(child, modelBody(choices.get(position), effortIndex >= 0 && effortIndex < efforts.size() ? efforts.get(effortIndex) : ""));
        });
        ui.setButtonIcon(save, "settings", 15, false); save.setContentDescription(NativeLocalPresentation.compose(ui, ui.t("Select model"), ": ", title(child))); row.addView(save);
        boolean enabled = writable && !pending;
        model.setEnabled(enabled); effort.setEnabled(enabled && index > 0); save.setEnabled(enabled && index > 0);
        final int initial = index; final boolean[] first = {true};
        model.setOnItemSelectedListener(new android.widget.AdapterView.OnItemSelectedListener() {
            public void onNothingSelected(android.widget.AdapterView<?> parent) {}
            public void onItemSelected(android.widget.AdapterView<?> parent, View view, int position, long id) {
                efforts.clear(); efforts.add(""); java.util.List<String> names = new java.util.ArrayList<>(); names.add(ui.t("Default"));
                if (position > 0) {
                    JSONObject choice = choices.get(position - 1); JSONArray supported = choice.optJSONArray("efforts");
                    if (supported != null) for (int i = 0; i < supported.length(); i++) {
                        String value = supported.optString(i);
                        if (value.isEmpty() || "default".equals(value) || value.equals(choice.optString("default_effort"))) continue;
                        efforts.add(value); names.add(NativeAgentModelMenu.effortLabel(ui, value));
                    }
                }
                effort.setAdapter(spinnerAdapter(names));
                String current = first[0] && position == initial ? draft.effort : "";
                draft.provider = position > 0 ? choices.get(position - 1).optString("provider") : "";
                draft.model = position > 0 ? choices.get(position - 1).optString("model") : "";
                draft.effort = current;
                effort.setSelection(Math.max(0, efforts.indexOf(current))); first[0] = false;
                effort.setEnabled(enabled && position > 0); save.setEnabled(enabled && position > 0);
            }
        });
        effort.setOnItemSelectedListener(new android.widget.AdapterView.OnItemSelectedListener() {
            public void onNothingSelected(android.widget.AdapterView<?> parent) {}
            public void onItemSelected(android.widget.AdapterView<?> parent, View view, int position, long id) {
                if (position >= 0 && position < efforts.size()) draft.effort = efforts.get(position);
            }
        });
    }
    private ArrayAdapter<String> spinnerAdapter(java.util.List<String> values) {
        return new ArrayAdapter<>(ui.context, android.R.layout.simple_spinner_dropdown_item, values) {
            private View bind(View view) { if (view instanceof TextView) { chrome.text((TextView) view, "text.ui"); chrome.padding(view, 8, 8); view.setMinimumHeight(ui.dp(48)); } return view; }
            @Override public View getView(int position, View convert, android.view.ViewGroup parent) { return bind(super.getView(position, convert, parent)); }
            @Override public View getDropDownView(int position, View convert, android.view.ViewGroup parent) { return bind(super.getDropDownView(position, convert, parent)); }
        };
    }
    private Spinner spinner(java.util.List<String> values) {
        Spinner spinner = NativeLocalPresentation.observe(ui, new Spinner(ui.context)); spinner.setAdapter(spinnerAdapter(values));
        spinner.setMinimumHeight(ui.dp(48)); return spinner;
    }
    private void mutate(JSONObject child, JSONObject body) {
        if (disposed || unsupported || pending || !writable || !actions.current()
                || !Boolean.TRUE.equals(child.opt(body == null ? "can_interrupt" : "can_select_model"))) return;
        pending = true; loading = false; removeCallbacks(poll); actionError = ""; final int token = ++version;
        render(); final String childID = child.optString("id");
        actions.request(path(childID, body == null ? "interrupt" : "model"), body == null ? new JSONObject() : body, result -> {
            if (!current(token)) return;
            try {
                if (body == null) notices.put(childID, interruptNotice(result, childID));
                else {
                    JSONObject selected = result == null ? null : result.optJSONObject("selected");
                    if (result == null || !childID.equals(result.optString("child_session_id")) || selected == null || selected.optString("provider").isEmpty() || selected.optString("model").isEmpty())
                        throw new IllegalArgumentException("Invalid subagent model response");
                    notices.put(childID, "Subagent model updated");
                }
            } catch (Exception failure) { actionError = failure.getMessage(); }
            pending = false; render(); load();
        }, failure -> {
            if (!current(token)) return;
            boolean unconfirmed = false;
            if (body == null && failure instanceof MainActivity.ApiFailure) {
                MainActivity.ApiFailure response = (MainActivity.ApiFailure) failure;
                if (response.status == 504 && response.data != null && Boolean.FALSE.equals(response.data.opt("stopped"))) {
                    try { notices.put(childID, interruptNotice(response.data, childID)); unconfirmed = true; }
                    catch (IllegalArgumentException ignored) { /* A malformed response cannot confirm completion. */ }
                }
            }
            // 单节点操作的 404/405 不代表目录不受支持；保留面板并刷新其他节点。
            actionError = unconfirmed ? "" : failure.getMessage() == null ? ui.t("Request failed") : failure.getMessage();
            pending = false; render(); load();
        });
    }
}
