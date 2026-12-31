package com.cloudgeek.spool.android;

import android.view.Gravity;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.List;
import java.util.TimeZone;
import org.json.JSONArray;
import org.json.JSONObject;

/** The same operator, request summary and decision time shown by Web TurnActions. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeTurnActions extends LinearLayout {
    private final NativeDomainPresentation chrome;
    private static final int COLLAPSED_LIMIT = 5;
    static final class State { boolean expanded; }

    private final NativeUi ui;
    private final NativeUi businessUi;
    private final List<Row> rows = new ArrayList<>();
    private final NativeCalendarClock.Label calendar = (now, zone) -> {
        for (Row row : rows) row.refreshTimestamp(now, zone);
    };
    private State state = new State();
    private JSONArray values;
    private NativeDisclosureRow disclosure;
    private Object bound;
    private boolean visible;
    // Footer holders move between turns, including turns without any audit records.
    // Keep only a few detached rows; never retain a whole previous turn's view tree.
    private final ArrayDeque<Row> recycled = new ArrayDeque<>();

    NativeTurnActions(NativeUi parent) {
        super(parent.context);
        businessUi = parent;
        chrome = new NativeDomainPresentation(parent, this);
        NativeUi ui = chrome.ui; this.ui = ui;
        setOrientation(VERTICAL);
    }

    void bind(JSONArray values) { bind(values, state); }

    void bind(JSONArray values, State nextState) {
        if (state != nextState) { state = nextState; bound = null; }
        this.values = values;
        JSONArray actions = values == null ? new JSONArray() : values;
        JSONArray inputs = new JSONArray().put(actions).put(state.expanded);
        List<JSONObject> people = new ArrayList<>(actions.length());
        int total = 0;
        for (int i = 0; i < actions.length(); i++) {
            JSONObject action = actions.optJSONObject(i);
            if (action != null) total++;
            // 展示域独立，但成员来源仍读取业务宿主当前的解析器，不能缓存旧账号结果。
            JSONObject person = action == null || businessUi.people == null ? null : businessUi.people.apply(action.optString("user_id"));
            people.add(person); inputs.put(person);
        }
        if (NativeChatState.equivalent(bound, inputs)) return;
        bound = NativeChatState.snapshot(inputs);
        int count = 0, skipped = 0, hidden = state.expanded ? 0 : Math.max(0, total - COLLAPSED_LIMIT);
        for (int i = 0; i < actions.length(); i++) {
            JSONObject action = actions.optJSONObject(i);
            if (action == null || skipped++ < hidden) continue;
            Row row = count < rows.size() ? rows.get(count) : recycled.pollFirst();
            if (row == null) row = new Row();
            row.bind(action, people.get(i));
            if (row.getParent() == null) {
                LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.topMargin = ui.dp(6);
                addView(row, count + (disclosure != null && disclosure.getParent() == this ? 1 : 0), params); rows.add(row);
            }
            count++;
        }
        while (rows.size() > count) {
            Row row = rows.remove(rows.size() - 1);
            removeView(row);
            if (recycled.size() < 4) recycled.addFirst(row);
        }
        if (total > COLLAPSED_LIMIT) {
            String label = state.expanded ? ui.t("Show less") : NativeLocalPresentation.compose(ui, ui.t("Show more"), " (" + (total - COLLAPSED_LIMIT) + ")");
            if (disclosure == null) disclosure = new NativeDisclosureRow(ui, label, "", "", true, false, state.expanded, () -> {
                if (disclosure.getParent() != this) return;
                state.expanded = !state.expanded;
                bind(this.values);
            });
            NativeLocalPresentation.observe(ui, disclosure);
            disclosure.bind(label, "", ""); disclosure.setExpanded(state.expanded, true);
            if (disclosure.getParent() == null) {
                LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-2, -2); params.topMargin = ui.dp(6);
                addView(disclosure, 0, params);
            }
        } else if (disclosure != null) removeView(disclosure);
        int visibility = count == 0 ? GONE : VISIBLE;
        if (getVisibility() != visibility) setVisibility(visibility);
        watchCalendar();
    }

    private void watchCalendar() {
        NativeCalendarClock.watch(getContext(), calendar, visible && !rows.isEmpty());
    }

    @Override public void onVisibilityAggregated(boolean isVisible) {
        super.onVisibilityAggregated(isVisible);
        visible = isVisible && isAttachedToWindow();
        watchCalendar();
    }

    @Override protected void onDetachedFromWindow() {
        visible = false;
        watchCalendar();
        super.onDetachedFromWindow();
    }

    private final class Row extends LinearLayout {
        final ImageView avatar;
        final TextView text;
        String description;
        long timestamp;
        Row() {
            super(ui.context); setGravity(Gravity.CENTER_VERTICAL);
            avatar = NativeAvatars.placeholder(ui, 18);
            addView(avatar, new LinearLayout.LayoutParams(ui.dp(18), ui.dp(18)));
            text = NativeDomainPresentation.find(ui).label("", "text.secondary");
            text.setFontFeatureSettings("tnum");
            LinearLayout.LayoutParams content = new LinearLayout.LayoutParams(0, -2, 1); content.setMarginStart(ui.dp(7));
            addView(text, content);
            chrome.paint(this, next -> {
                if (description != null) refreshTimestamp(System.currentTimeMillis(), TimeZone.getDefault());
            });
        }

        void bind(JSONObject action, JSONObject person) {
            String id = action.optString("user_id"), kind = action.optString("kind");
            String name = person == null ? id : NativeAvatars.name(person);
            String key = kind.equals("stop") ? "Stopped by {name}" : kind.equals("approve") ? "Approved by {name}" : kind.equals("respond") ? "Answered by {name}" : kind.equals("cancel") ? "Cancelled by {name}" : "Denied by {name}";
            String source = action.optString("source"), agent = action.optString("agent");
            String label;
            boolean workAuthorization = source.equals("work_turn");
            if (workAuthorization) label = ui.t("Automatically confirmed by work authorization (authorized account: {name})", "name", name);
            else if (source.equals("policy")) label = ui.t(kind.equals("deny")
                    ? "Denied by settings (authorized account: {name})"
                    : "Automatically confirmed by settings (authorized account: {name})", "name", name);
            else if (source.equals("agent")) label = ui.t(kind.equals("review_handoff")
                    ? "Handed off to human review by parent agent {agent} (authorized account: {name})"
                    : kind.equals("approve") ? "Approved by parent agent {agent} (authorized account: {name})"
                    : kind.equals("deny") ? "Denied by parent agent {agent} (authorized account: {name})"
                    : "Reviewed by parent agent {agent} (authorized account: {name})", "name", name, "agent", NativeAgentPresentation.name(agent));
            else label = ui.t(key, "name", name);
            String summary = action.optString("summary");
            boolean automated = workAuthorization || source.equals("policy") || source.equals("agent");
            avatar.setImportantForAccessibility(automated ? IMPORTANT_FOR_ACCESSIBILITY_NO : IMPORTANT_FOR_ACCESSIBILITY_AUTO);
            if (automated) {
                // A recycled human avatar's asynchronous decode must not replace the decision-maker icon.
                avatar.setTag(null); avatar.setContentDescription(null);
                avatar.setImageDrawable(NativeIcons.drawable(ui.context, workAuthorization || source.equals("policy") ? "settings" : NativeAgentPresentation.icon(agent), ui.muted, ui.dp(18)));
            } else if (person != null && ui.avatars != null) ui.avatars.bind(avatar, ui, person, 18);
            else if (avatar.getTag() != null || avatar.getDrawable() != null) {
                // Invalidate any asynchronous decode belonging to the previous operator.
                avatar.setTag(null); avatar.setImageDrawable(null); avatar.setContentDescription(null);
            }
            description = NativeLocalPresentation.compose(ui, label, summary.isEmpty() ? "" : " · ", summary);
            timestamp = action.optLong("created_at");
            refreshTimestamp(System.currentTimeMillis(), TimeZone.getDefault());
        }

        void refreshTimestamp(long now, TimeZone zone) {
            NativeMessageTime formatted = NativeMessageTime.format(timestamp, ui.locale, now, zone);
            String value = NativeLocalPresentation.compose(ui, description,
                    formatted == null ? "" : "  " + formatted.label.replace(' ', '\u00a0'));
            if (!value.contentEquals(text.getText())) text.setText(value);
            String accessible = NativeLocalPresentation.compose(ui, description, formatted == null ? "" : " " + formatted.title);
            if (!accessible.equals(text.getContentDescription())) text.setContentDescription(accessible);
        }
    }
}
