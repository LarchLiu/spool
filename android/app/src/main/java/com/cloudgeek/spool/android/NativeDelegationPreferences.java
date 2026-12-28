package com.cloudgeek.spool.android;

import android.content.res.ColorStateList;
import android.view.View;
import android.widget.LinearLayout;
import android.widget.RadioButton;
import android.widget.RadioGroup;
import android.widget.TextView;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.function.BiConsumer;
import org.json.JSONObject;

/** Current-server/current-user security preferences, never local theme/language storage. */
final class NativeDelegationPreferences {
    String scope = "";
    boolean supported, checkCapability, loading, saving;
    Values values;
    String error = "";

    void context(String current) {
        if (scope.equals(current)) return;
        reset(); scope = current;
    }

    void reset() {
        scope = ""; supported = false; checkCapability = false; loading = false; saving = false;
        values = null; error = "";
    }

    void capability(boolean enabled) {
        supported = enabled; checkCapability = false;
        if (!enabled) { values = null; loading = false; saving = false; error = ""; }
    }

    static final class Values {
        final boolean autoDelegate, autoSend, parentReview, includeRemote;
        Values(boolean autoDelegate, boolean autoSend, boolean parentReview, boolean includeRemote) {
            this.autoDelegate = autoDelegate; this.autoSend = autoSend; this.parentReview = parentReview; this.includeRemote = includeRemote;
        }
        static Values parse(Object response) throws Exception {
            if (!(response instanceof JSONObject)) throw new IllegalArgumentException("Invalid delegation preferences");
            JSONObject object = (JSONObject) response;
            for (String field : new String[] {"auto_delegate", "auto_send", "parent_review", "include_remote"})
                if (!(object.opt(field) instanceof Boolean)) throw new IllegalArgumentException("Invalid delegation preferences");
            return new Values(object.getBoolean("auto_delegate"), object.getBoolean("auto_send"), object.getBoolean("parent_review"), object.getBoolean("include_remote"));
        }
        boolean get(String field) {
            switch (field) {
                case "auto_delegate": return autoDelegate;
                case "auto_send": return autoSend;
                case "parent_review": return parentReview;
                case "include_remote": return includeRemote;
                default: throw new IllegalArgumentException(field);
            }
        }
        JSONObject change(String field, boolean value) {
            get(field); // 校验字段名，不复制可能已过期的缓存设置。
            JSONObject result = new JSONObject();
            // 显式 false 清除本次修改的设置，其他字段均省略。
            NativeChatState.put(result, field, value);
            return result;
        }
    }

    // 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
    @android.annotation.SuppressLint("ViewConstructor")
    static final class Content extends LinearLayout {
        final Map<String, NativeSwitch> switches = new LinkedHashMap<>();
        final RadioGroup scope;
        final RadioButton local, remote;
        final TextView error;

        Content(NativeUi ui, NativeDelegationPreferences state, BiConsumer<String, Boolean> change, Runnable retry) {
            super(ui.context);
            setOrientation(VERTICAL);
            addView(help(ui, "Saved for your current account on this server and shared across your devices. Automation does not expand the account's or agents' permissions."));
            boolean busy = state.loading || state.saving;
            if (state.values != null) {
                setting(ui, state, "auto_delegate", "Automatically confirm delegated tasks", "Skip confirmation when delegating tasks within the selected scope. This does not grant additional permissions.", change);
                setting(ui, state, "auto_send", "Automatically confirm messages to subagents", "Skip confirmation when sending messages to subagents within the selected scope. This does not grant additional permissions.", change);
                setting(ui, state, "parent_review", "Have the parent agent review native subagent actions", "Only reviewable categories of native subagent actions go to the parent agent. Uncertain actions require human review; this is not blanket automatic approval.", change);
                addView(NativeDomainPresentation.gap(ui, 8));
                addView(NativeDomainPresentation.label(ui, ui.t("Automation scope"), "text.heading.sm", 12, ui.text));
            }
            scope = new RadioGroup(ui.context);
            scope.setOrientation(VERTICAL);
            local = choice(ui, "Local only", busy);
            remote = choice(ui, "Local and mutually trusted remote servers", busy);
            scope.addView(local); scope.addView(remote);
            if (state.values != null) {
                scope.check(state.values.includeRemote ? remote.getId() : local.getId());
                scope.setOnCheckedChangeListener((group, id) -> change.accept("include_remote", id == remote.getId()));
                addView(scope);
                addView(help(ui, "All three settings use this scope. Remote servers are included only when you explicitly select them; existing trust and permissions still apply."));
            }
            if (busy) addView(help(ui, state.saving ? "Saving…" : "Loading…"));
            error = NativeDomainPresentation.label(ui, state.error, "text.secondary", 12, ui.error);
            NativeDomainPresentation owner = NativeDomainPresentation.find(ui);
            if (owner != null) owner.textColor(error, "error");
            error.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_ASSERTIVE);
            error.setVisibility(state.error.isEmpty() ? GONE : VISIBLE);
            addView(error);
            if (state.values == null && !busy) {
                var button = ui.button(ui.t("Retry"), false, retry); NativeDomainPresentation.bindButton(ui, button, false); addView(button);
            }
        }

        private void setting(NativeUi ui, NativeDelegationPreferences state, String field, String label, String explanation, BiConsumer<String, Boolean> change) {
            LinearLayout row = ui.row(); row.setPadding(0, ui.dp(12), 0, ui.dp(12)); NativeDomainPresentation.bindPadding(ui, row, 12, 12);
            LinearLayout labels = ui.column(); labels.addView(NativeDomainPresentation.label(ui, ui.t(label), "text.label", 12, ui.text)); labels.addView(help(ui, explanation));
            LayoutParams labelsParams = new LayoutParams(0, -2, 1); labelsParams.setMarginEnd(ui.dp(14)); row.addView(labels, labelsParams);
            NativeSwitch toggle = new NativeSwitch(ui, ui.t(label) + ". " + ui.t(explanation));
            toggle.setChecked(state.values.get(field)); toggle.setEnabled(!state.loading && !state.saving);
            toggle.setOnCheckedChangeListener((button, value) -> {
                // Switch widgets change optimistically; restore the persisted value until POST succeeds.
                button.setOnCheckedChangeListener(null); button.setChecked(state.values.get(field));
                change.accept(field, value);
            });
            switches.put(field, toggle); row.addView(toggle); addView(row);
        }

        private static TextView help(NativeUi ui, String key) {
            TextView view = NativeDomainPresentation.label(ui, ui.t(key), "text.secondary", 12, ui.muted); if (NativeDomainPresentation.find(ui) == null) ui.fixedLineHeight(view, 1.6f);
            view.setPadding(0, ui.dp(8), 0, ui.dp(8)); NativeDomainPresentation.bindPadding(ui, view, 8, 8); return view;
        }
        private static RadioButton choice(NativeUi ui, String key, boolean busy) {
            RadioButton view = new RadioButton(ui.context); view.setId(View.generateViewId());
            view.setText(ui.t(key)); view.setTextSize(12); view.setTextColor(ui.text);
            NativeDomainPresentation.bindText(ui, view, "text.ui");
            view.setButtonTintList(ColorStateList.valueOf(ui.primary)); view.setEnabled(!busy);
            view.setPadding(0, ui.dp(4), 0, ui.dp(4)); NativeDomainPresentation.bindPadding(ui, view, 4, 4); return view;
        }
    }
}
