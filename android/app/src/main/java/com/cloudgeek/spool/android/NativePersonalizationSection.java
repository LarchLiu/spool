package com.cloudgeek.spool.android;

import android.app.AlertDialog;
import android.os.Build;
import android.view.View;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.json.JSONException;
import org.json.JSONObject;

/** P5 独立分组入口；正式门控关闭时仍可在隔离测试中完整实例化。 */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativePersonalizationSection extends LinearLayout implements AutoCloseable {
    static final class GroupControls {
        final NativeAppearanceSettings.Group model;
        final Map<String, NativeSelect> fields = new LinkedHashMap<>();
        final TextView status;
        final Button reset;
        GroupControls(NativeAppearanceSettings.Group model, TextView status, Button reset) {
            this.model = model; this.status = status; this.reset = reset;
        }
    }

    final NativeDomainPresentation presentation;
    final NativeUi ui;
    final NativeSelect textSize;
    final Button resetTextSize, resetAll, retryReset;
    final NativeThemeLibrarySection themes;
    final TextView status;
    final Map<String, GroupControls> groups = new LinkedHashMap<>();
    private final NativeAppearancePreferences appearance;
    private final NativeTypographyPreferences typography;
    private NativeAppearancePreferences.Subscription appearanceSubscription;
    private NativeTypographyPreferences.Subscription typographySubscription;
    private AlertDialog confirmation;
    private final List<String> failedResetIds = new ArrayList<>();
    private boolean saving, closed;

    NativePersonalizationSection(NativeUi ui) {
        this(ui, NativeAppearancePreferences.get(ui.context), NativeTypographyPreferences.get(ui.context));
    }

    NativePersonalizationSection(NativeUi parent, NativeAppearancePreferences appearance,
            NativeTypographyPreferences typography) {
        super(parent.context);
        this.appearance = appearance; this.typography = typography;
        presentation = new NativeDomainPresentation(parent, this);
        ui = presentation.ui;
        setOrientation(VERTICAL);
        addView(heading(ui.t("Personalization")));
        addView(gap(6));
        addView(presentation.secondary(ui.t("Personalization is saved only on this device, not to your account.")));
        addView(gap(16));
        addView(label(ui.t(NativeAppearanceSettings.TEXT_SIZE.label)));
        addView(gap(6));
        textSize = select(NativeAppearanceSettings.TEXT_SIZE, typography.snapshot().textSize,
                value -> saveTextSize(value));
        addView(textSize, new LayoutParams(-1, -2));
        addView(gap(6));
        resetTextSize = action(ui.t("Restore text size"), this::restoreTextSize);
        addView(resetTextSize, new LayoutParams(-1, -2));
        for (NativeAppearanceSettings.Group model : NativeAppearanceSettings.GROUPS) {
            addView(gap(16));
            LinearLayout card = ui.column();
            card.setPadding(ui.dp(14), ui.dp(14), ui.dp(14), ui.dp(14));
            presentation.padding(card, 14, 14);
            presentation.surface(card, "elevated", 10, true);
            LinearLayout title = ui.row();
            android.widget.ImageView icon = ui.decorativeIcon(model.icon, 18);
            presentation.paint(icon, next -> icon.setImageTintList(android.content.res.ColorStateList.valueOf(next.palette.muted)));
            LayoutParams iconParams = new LayoutParams(ui.dp(18), ui.dp(18));
            iconParams.setMarginEnd(ui.dp(8));
            title.addView(icon, iconParams);
            title.addView(heading(ui.t(model.label)), new LayoutParams(0, -2, 1));
            card.addView(title);
            card.addView(gap(6));
            card.addView(presentation.secondary(ui.t(model.help)));
            TextView groupStatus = presentation.error("");
            groupStatus.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
            Button reset = action(ui.t(model.resetLabel), () -> restoreGroup(model.id));
            GroupControls controls = new GroupControls(model, groupStatus, reset);
            groups.put(model.id, controls);
            for (NativeAppearanceSettings.Field field : model.fields) {
                if (!field.enabled) continue;
                card.addView(gap(12));
                if (model.fields.size() != 1 || !field.label.equals(model.label)) {
                    card.addView(label(ui.t(field.label)));
                    card.addView(gap(6));
                }
                NativeSelect select = select(field, appearance.snapshot().value(model.id, field.id),
                        value -> saveField(model.id, field.id, value));
                controls.fields.put(field.id, select);
                card.addView(select, new LayoutParams(-1, -2));
            }
            card.addView(gap(8));
            card.addView(groupStatus, new LayoutParams(-1, -2));
            card.addView(reset, new LayoutParams(-1, -2));
            addView(card, new LayoutParams(-1, -2));
        }
        addView(gap(16));
        themes = new NativeThemeLibrarySection(ui, appearance);
        addView(themes, new LayoutParams(-1, -2));
        addView(gap(16));
        status = presentation.secondary("");
        status.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        addView(status, new LayoutParams(-1, -2));
        retryReset = action(ui.t("Retry"), this::retryFailedResets);
        addView(retryReset, new LayoutParams(-1, -2));
        resetAll = action(ui.t("Restore all personalization"), this::confirmRestoreAll);
        addView(resetAll, new LayoutParams(-1, -2));
        bind();
    }

    private TextView heading(String text) {
        TextView view = presentation.heading(text);
        if (Build.VERSION.SDK_INT >= 28) view.setAccessibilityHeading(true);
        return view;
    }
    private TextView label(String text) { return presentation.label(text, "text.label"); }
    private View gap(float size) { return presentation.gap(size); }
    private Button action(String title, Runnable click) {
        Button button = presentation.button(title, false, click);
        button.setMinimumHeight(ui.dp(48));
        return button;
    }
    private NativeSelect select(NativeAppearanceSettings.Field field, String current,
            java.util.function.Consumer<String> change) {
        String[] values = new String[field.options.size()], labels = new String[values.length];
        for (int i = 0; i < values.length; i++) {
            NativeAppearanceSettings.Option option = field.options.get(i);
            values[i] = option.value; labels[i] = ui.t(option.label);
        }
        NativeSelect select = new NativeSelect(ui, ui.t(field.label), current, values, labels, false, change);
        select.setMinimumHeight(ui.dp(48));
        select.setMinimumOptionHeight(48);
        return select;
    }

    /** 只更新选中值和状态，不替换控件、窗口或主界面。 */
    private void bind() {
        if (closed) return;
        textSize.bind(typography.snapshot().textSize);
        textSize.setEnabled(!saving);
        resetTextSize.setEnabled(!saving);
        NativeAppearancePreferences.Snapshot snapshot = appearance.snapshot();
        for (GroupControls controls : groups.values()) {
            String group = controls.model.id;
            NativeAppearancePreferences.State state = snapshot.state(group);
            boolean writable = !saving && state != NativeAppearancePreferences.State.READ_ONLY
                    && state != NativeAppearancePreferences.State.UNAVAILABLE;
            for (var field : controls.fields.entrySet()) {
                String value = snapshot.value(group, field.getKey());
                field.getValue().bind(value, value.equals("custom") ? ui.t("Custom colors") : value);
                field.getValue().setEnabled(writable);
            }
            controls.reset.setEnabled(writable);
            String message = state == NativeAppearancePreferences.State.READ_ONLY
                    ? ui.t("These preferences were saved by a newer version and are read-only here.")
                    : state == NativeAppearancePreferences.State.SAVE_FAILED || state == NativeAppearancePreferences.State.UNAVAILABLE
                    ? ui.t("Personalization could not be saved. Your last saved settings have been restored. Try again.") : "";
            controls.status.setText(message);
            controls.status.setVisibility(message.isEmpty() ? View.GONE : View.VISIBLE);
        }
        retryReset.setVisibility(failedResetIds.isEmpty() ? View.GONE : View.VISIBLE);
        retryReset.setEnabled(!saving);
        resetAll.setEnabled(!saving);
    }

    private boolean begin() {
        if (closed || saving) return false;
        saving = true;
        failedResetIds.clear();
        status.setText(ui.t("Saving personalization..."));
        presentation.textColor(status, "muted");
        bind();
        return true;
    }
    private void finish(boolean succeeded, boolean readOnly) {
        saving = false;
        bind();
        status.setText(succeeded ? ui.t("Personalization saved.") : readOnly
                ? ui.t("These preferences were saved by a newer version and are read-only here.")
                : ui.t("Personalization could not be saved. Your last saved settings have been restored. Try again."));
        presentation.textColor(status, succeeded ? "muted" : "error");
    }
    private boolean succeeded(NativeAppearancePreferences.Update update) {
        return update == NativeAppearancePreferences.Update.SAVED || update == NativeAppearancePreferences.Update.UNCHANGED;
    }
    private boolean succeeded(NativeTypographyPreferences.Update update) {
        return update == NativeTypographyPreferences.Update.SAVED || update == NativeTypographyPreferences.Update.UNCHANGED;
    }
    private void saveField(String group, String field, String value) {
        if (!begin()) return;
        JSONObject patch = new JSONObject();
        try {
            patch.put(field, value);
            // 选择内置风格退出活动主题关联，但不丢弃此前自定义颜色。
            if (group.equals("palette") && field.equals("theme_style")) patch.put("active_theme_id", JSONObject.NULL);
        } catch (JSONException impossible) { throw new IllegalArgumentException(impossible); }
        NativeAppearancePreferences.Update result = appearance.update(group, patch);
        finish(succeeded(result), result == NativeAppearancePreferences.Update.READ_ONLY);
    }
    private void saveTextSize(String value) {
        if (!begin()) return;
        finish(succeeded(typography.update(value)), false);
    }
    private void restoreTextSize() {
        if (!begin()) return;
        finish(succeeded(typography.restoreDefault()), false);
    }
    private void restoreGroup(String group) {
        if (!begin()) return;
        NativeAppearancePreferences.Update result = appearance.restoreGroup(group);
        finish(succeeded(result), result == NativeAppearancePreferences.Update.READ_ONLY);
    }

    private void confirmRestoreAll() {
        if (closed || saving || confirmation != null) return;
        AlertDialog dialog = new AlertDialog.Builder(ui.context)
                .setTitle(ui.t("Restore all personalization"))
                .setMessage(ui.t("Restore text size and all personalization groups? Display mode, language, notifications, sidebar settings, and saved themes will not change."))
                .setNegativeButton(ui.t("Cancel"), (ignored, which) -> {})
                .setPositiveButton(ui.t("Restore defaults"), (ignored, which) -> restoreAll())
                .create();
        confirmation = dialog;
        dialog.show();
        NativeDomainPresentation chrome = NativeDomainPresentation.alert(ui, dialog);
        dialog.setOnDismissListener(ignored -> { chrome.close(); if (confirmation == dialog) confirmation = null; });
    }
    private void restoreAll() {
        if (!begin()) return;
        List<String> targets = new ArrayList<>();
        targets.add(NativeAppearanceSettings.TEXT_SIZE.id);
        for (NativeAppearanceSettings.Group model : NativeAppearanceSettings.GROUPS) targets.add(model.id);
        restoreTargets(targets, true);
    }
    private void retryFailedResets() {
        if (failedResetIds.isEmpty()) return;
        // 只重试上次失败项；成功组之后发生的外部修改不能被再次覆盖。
        List<String> targets = new ArrayList<>(failedResetIds);
        if (begin()) restoreTargets(targets, false);
    }
    private void restoreTargets(List<String> targets, boolean all) {
        List<String> failed = new ArrayList<>();
        // 各组分别提交；失败不阻止其余组恢复，也不能被汇总成全部成功。
        for (String target : targets) {
            boolean text = target.equals(NativeAppearanceSettings.TEXT_SIZE.id);
            boolean saved = text ? succeeded(typography.restoreDefault()) : succeeded(appearance.restoreGroup(target));
            if (saved) continue;
            failedResetIds.add(target);
            failed.add(ui.t(text ? NativeAppearanceSettings.TEXT_SIZE.label : groups.get(target).model.label));
        }
        saving = false;
        bind();
        status.setText(failed.isEmpty() ? all ? ui.t("All personalization was restored.") : ui.t("Personalization saved.")
                : ui.t("Some preferences could not be reset: {groups}. Retry those groups.", "groups", String.join(", ", failed)));
        presentation.textColor(status, failed.isEmpty() ? "muted" : "error");
    }

    @Override protected void onAttachedToWindow() {
        super.onAttachedToWindow();
        if (closed || appearanceSubscription != null) return;
        appearanceSubscription = appearance.subscribe(snapshot -> bind());
        typographySubscription = typography.subscribe(snapshot -> bind());
        appearance.refresh(); typography.refresh(); bind();
    }
    private void unsubscribe() {
        ui.dismissMenus();
        if (appearanceSubscription != null) { appearanceSubscription.close(); appearanceSubscription = null; }
        if (typographySubscription != null) { typographySubscription.close(); typographySubscription = null; }
        if (confirmation != null) confirmation.dismiss();
    }
    @Override protected void onDetachedFromWindow() {
        unsubscribe();
        super.onDetachedFromWindow();
    }
    @Override public void close() {
        if (closed) return;
        closed = true;
        unsubscribe();
        themes.close();
        presentation.close();
    }
}
