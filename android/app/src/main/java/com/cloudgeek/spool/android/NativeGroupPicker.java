package com.cloudgeek.spool.android;

import android.app.Dialog;
import android.view.Gravity;
import android.view.View;
import android.view.Window;
import android.widget.Button;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Set;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONObject;

/** Reusable Web PeopleGroupPicker, with session-scoped async submit and live available-member pruning. */
final class NativeGroupPicker extends Dialog {
    interface Completion { void done(JSONObject group, String code); }
    interface Submit { void submit(String name, List<String> members, Completion completion); }
    final LinearLayout content, heading, body, memberRows, actions;
    final EditText name;
    final TextView count, error, notice;
    final Button submit;
    final ScrollView scroll;
    final Set<String> selected = new LinkedHashSet<>();
    final String target;
    private final NativeUi ui;
    private final NativeDomainPresentation chrome;
    private final Submit request;
    private final Consumer<JSONObject> done;
    private JSONArray available = new JSONArray();
    private int limit, epoch;
    private boolean busy, dismissed;
    final NativeModalFrame modal;

    NativeGroupPicker(NativeUi parent, JSONObject group, Submit request, Consumer<JSONObject> done) {
        super(parent.context);
        requestWindowFeature(Window.FEATURE_NO_TITLE);
        chrome = new NativeDomainPresentation(parent, getWindow().getDecorView());
        NativeUi ui = chrome.ui; this.ui = ui; this.request = request; this.done = done;
        target = group == null ? "" : group.optString("id"); limit = 32 - (group == null ? 1 : group.optJSONArray("members").length());
        int padding = ui.context.getResources().getDisplayMetrics().widthPixels <= ui.dp(400) ? 20 : 24;
        content = ui.column(); content.setPadding(ui.dp(1), ui.dp(1), ui.dp(1), ui.dp(1)); NativeDomainPresentation.find(ui).padding(content, 1, 1);
        heading = ui.row(); heading.setPadding(ui.dp(padding), ui.dp(20), ui.dp(padding), ui.dp(16)); NativeDomainPresentation.find(ui).padding(heading, 20, 16);
        TextView title = NativeDomainPresentation.find(ui).label(ui.t(group == null ? "New group chat" : "Invite people"), "text.heading.sm");
        heading.addView(title, new LinearLayout.LayoutParams(0, -2, 1)); heading.addView(ui.icon("close", 18, ui.t("Close group chat"), this::dismiss)); content.addView(heading);
        heading.setFocusableInTouchMode(true);
        body = ui.column(); body.setPadding(ui.dp(padding), 0, ui.dp(padding), ui.dp(20)); NativeDomainPresentation.find(ui).padding(body, 0, 20); body.setClipChildren(false);
        LinearLayout naming = ui.column(); naming.setClipChildren(false); naming.setClipToPadding(false); naming.setPadding(0, 0, 0, ui.dp(12)); chrome.padding(naming, 0, 12);
        TextView nameLabel = NativeDomainPresentation.find(ui).label(ui.t("Group name"), "text.label"); naming.addView(nameLabel); naming.addView(NativeDomainPresentation.find(ui).gap(8));
        int inputSize = padding == 20 ? 16 : 14;
        name = NativeDomainPresentation.find(ui).field(ui.t("Group chat"), false); name.setMinHeight(ui.dp(inputSize * 1.5f + 20)); name.setPadding(ui.dp(13), ui.dp(10), ui.dp(13), ui.dp(10)); NativeDomainPresentation.find(ui).padding(name, 10, 10); name.setBackground(ui.shape(ui.input, 9, ui.borderStrong)); NativeDomainPresentation.find(ui).paint(name, next -> name.setBackground(ui.shape(next.palette.input, NativeDomainPresentation.find(ui).corner(next, 9), next.palette.borderStrong))); name.setFilters(new android.text.InputFilter[] {new android.text.InputFilter.LengthFilter(80)});
        naming.addView(name); naming.setVisibility(group == null ? View.VISIBLE : View.GONE); body.addView(naming);
        notice = NativeDomainPresentation.find(ui).label(ui.t("Only selected members can see this group. No history is saved; the group closes when everyone disconnects."), "text.secondary");
        LinearLayout.LayoutParams note = new LinearLayout.LayoutParams(-1, -2); note.bottomMargin = ui.dp(20); body.addView(notice, note);
        LinearLayout members = ui.column(); TextView legend = NativeDomainPresentation.find(ui).label(ui.t("Select online people"), "text.label"); members.addView(legend); members.addView(NativeDomainPresentation.find(ui).gap(8)); memberRows = ui.column(); members.addView(memberRows);
        ScrollView memberScroll = new ScrollView(ui.context) { @Override protected void onMeasure(int width, int height) { super.onMeasure(width, MeasureSpec.makeMeasureSpec(ui.dp(280), MeasureSpec.AT_MOST)); } }; memberScroll.setVerticalScrollBarEnabled(false); memberScroll.addView(members); body.addView(memberScroll);
        error = NativeDomainPresentation.find(ui).error(""); error.setPadding(ui.dp(14), ui.dp(11), ui.dp(14), ui.dp(11)); NativeDomainPresentation.find(ui).padding(error, 11, 11); error.setBackground(ui.shape(ui.errorBg, 10, ui.errorBorder)); NativeDomainPresentation.find(ui).paint(error, next -> error.setBackground(ui.shape(next.palette.errorBg, NativeDomainPresentation.find(ui).corner(next, 10), next.palette.errorBorder))); error.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE); error.setVisibility(View.GONE);
        LinearLayout.LayoutParams errorParams = new LinearLayout.LayoutParams(-1, -2); errorParams.topMargin = ui.dp(12); body.addView(error, errorParams);
        scroll = new ScrollView(ui.context); scroll.setVerticalScrollBarEnabled(false); scroll.addView(body); content.addView(scroll, new LinearLayout.LayoutParams(-1, -2, 1));
        content.addView(ui.divider()); actions = ui.row(); actions.setPadding(ui.dp(padding), ui.dp(16), ui.dp(padding), ui.dp(16)); NativeDomainPresentation.find(ui).padding(actions, 16, 16);
        count = NativeDomainPresentation.find(ui).meta(""); count.setSingleLine(true); count.getPaint().setLinearText(true); count.getPaint().setSubpixelText(true); actions.addView(count); actions.addView(NativeDomainPresentation.find(ui).gap(0), new LinearLayout.LayoutParams(0, 0, 1));
        submit = NativeDomainPresentation.find(ui).button(ui.t(group == null ? "Create group" : "Invite people"), true, this::send); submit.setSingleLine(true); submit.setMinWidth(ui.dp(112)); submit.setMinHeight(ui.dp(38)); submit.setPadding(ui.dp(18), ui.dp(9), ui.dp(18), ui.dp(9)); NativeDomainPresentation.find(ui).padding(submit, 9, 9);
        submit.setGravity(Gravity.CENTER);
        LinearLayout.LayoutParams button = new LinearLayout.LayoutParams(-2, -2); button.setMarginStart(ui.dp(12)); actions.addView(submit, button); content.addView(actions);
        modal = new NativeModalFrame(ui, NativeModalFrame.Profile.GROUP, content, null); setContentView(modal);
        setCanceledOnTouchOutside(false);
        NativeModalFrame.prepare(this, ui, modal.profile);
        setOnKeyListener((dialog, code, event) -> { if (code != android.view.KeyEvent.KEYCODE_ESCAPE) return false; if (event.getAction() == android.view.KeyEvent.ACTION_DOWN) cancel(); return true; });
        controls();
    }
    void bind(JSONArray people, JSONObject group) {
        available = people; if (group != null) limit = 32 - group.optJSONArray("members").length();
        Set<String> allowed = new LinkedHashSet<>(); for (int i = 0; i < people.length(); i++) allowed.add(people.optJSONObject(i).optString("id")); selected.retainAll(allowed); rows();
    }
    private void rows() {
        memberRows.removeAllViews();
        if (available.length() == 0) {
            LinearLayout empty = ui.column(); empty.setGravity(Gravity.CENTER); empty.setMinimumHeight(ui.dp(104)); empty.setPadding(ui.dp(16), ui.dp(16), ui.dp(16), ui.dp(16)); NativeDomainPresentation.find(ui).padding(empty, 16, 16);
            android.graphics.drawable.GradientDrawable background = ui.shape(ui.input, 10, 0); background.setStroke(ui.dp(1), ui.line, ui.dp(3), ui.dp(3)); empty.setBackground(background);
            android.widget.ImageView icon = ui.decorativeIcon("people", 24); icon.setColorFilter(ui.subtle); empty.addView(icon, new LinearLayout.LayoutParams(ui.dp(24), ui.dp(24))); empty.addView(NativeDomainPresentation.find(ui).gap(10));
            TextView label = NativeDomainPresentation.find(ui).label(ui.t("No other people online."), "text.secondary"); label.setGravity(Gravity.CENTER); empty.addView(label); memberRows.addView(empty, new LinearLayout.LayoutParams(-1, -2));
        }
        for (int i = 0; i < available.length(); i++) {
            JSONObject person = available.optJSONObject(i); String id = person.optString("id");
            int focusInset = ui.dp(NativeCheckbox.FOCUS_OUTSET);
            LinearLayout row = ui.row(); row.setPaddingRelative(ui.dp(11) - focusInset, ui.dp(9), ui.dp(11), ui.dp(9)); chrome.padding(row, 9, 9); row.setMinimumHeight(ui.dp(44));
            NativeCheckbox check = new NativeCheckbox(ui); check.setChecked(selected.contains(id)); check.setEnabled(!busy && (selected.contains(id) || selected.size() < limit)); check.setContentDescription(NativeAvatars.name(person));
            row.addView(check, new LinearLayout.LayoutParams(-2, -2));
            int fill = selected.contains(id) ? androidx.core.graphics.ColorUtils.blendARGB(ui.elevated, ui.primary, .08f) : 0;
            int border = selected.contains(id) && ui.moreContrast() ? androidx.core.graphics.ColorUtils.setAlphaComponent(ui.primary, 64) : 0;
            row.setBackground(ui.states(fill, 9, border, ui.controlActive, fill)); row.setAlpha(check.isEnabled() ? 1 : .55f);
            chrome.paint(row, next -> {
                WebPalette palette = next.palette;
                int selectedFill = check.isChecked() ? androidx.core.graphics.ColorUtils.blendARGB(palette.elevated, palette.primary, .08f) : 0;
                int selectedBorder = check.isChecked() && next.moreContrast ? androidx.core.graphics.ColorUtils.setAlphaComponent(palette.primary, 64) : 0;
                row.setBackground(ui.states(selectedFill, chrome.corner(next, 9), selectedBorder, palette.controlActive, selectedFill));
            });
            LinearLayout.LayoutParams avatar = new LinearLayout.LayoutParams(ui.dp(26), ui.dp(26)); avatar.setMarginStart(ui.dp(10) - focusInset); row.addView(ui.avatar(person, 26), avatar);
            LinearLayout.LayoutParams label = new LinearLayout.LayoutParams(0, -2, 1); label.setMarginStart(ui.dp(10)); row.addView(NativeDomainPresentation.find(ui).label(NativeAvatars.name(person), "text.ui"), label);
            check.setOnCheckedChangeListener((view, checked) -> { if (checked) selected.add(id); else selected.remove(id); rows(); }); row.setOnClickListener(view -> { if (check.isEnabled()) check.toggle(); }); memberRows.addView(row);
        }
        controls();
    }
    private void controls() {
        name.setEnabled(!busy); submit.setEnabled(!busy && !selected.isEmpty()); submit.setText(ui.t(busy ? "Working…" : target.isEmpty() ? "Create group" : "Invite people"));
        count.setText(ui.t("{count} selected", "count", selected.size()));
    }
    private void send() {
        if (busy || selected.isEmpty()) return;
        busy = true; error.setVisibility(View.GONE); rows(); int requestEpoch = ++epoch;
        request.submit(name.getText().toString(), new ArrayList<>(selected), (group, code) -> {
            if (dismissed || requestEpoch != epoch) return;
            busy = false;
            if (code == null || code.isEmpty()) { done.accept(group); return; }
            error.setText(ui.t(NativePeopleModel.errorKey(code, true))); error.setVisibility(View.VISIBLE); rows();
        });
    }
    @Override public void show() { ui.dismissMenus(); dismissed = false; super.show(); NativeModalFrame.shown(this, target.isEmpty() ? name : null); }
    @Override public void dismiss() { dismissed = true; epoch++; super.dismiss(); chrome.close(); }
}
