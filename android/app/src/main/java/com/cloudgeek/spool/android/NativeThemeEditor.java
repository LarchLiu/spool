package com.cloudgeek.spool.android;

import android.app.AlertDialog;
import android.app.Dialog;
import android.graphics.Color;
import android.text.Editable;
import android.text.TextWatcher;
import android.view.KeyEvent;
import android.view.View;
import android.widget.Button;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.SeekBar;
import android.widget.TextView;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import org.json.JSONObject;

/** 双变体编辑只写本地草稿；编辑器 chrome 与合成预览拥有不同展示域。 */
final class NativeThemeEditor extends Dialog {
    static final String[] ROLES = NativeThemeEditorSettings.ROLES.stream().map(role -> role.id).toArray(String[]::new);
    static final String[] LABELS = NativeThemeEditorSettings.ROLES.stream().map(role -> role.label).toArray(String[]::new);
    private static final String[] VARIABLES = NativeThemeEditorSettings.ROLES.stream().map(role -> role.variable).toArray(String[]::new);
    final NativeAppearancePreferences.Draft draft;
    final EditText name;
    final Map<String, EditText> fields = new LinkedHashMap<>();
    final LinearLayout conflicts;
    final Button apply, save, reload, overwrite, undo;
    final TextView status;
    final NativeSelect base;
    private final NativeAppearancePreferences appearance;
    private final NativeThemeLibrary library;
    private final NativeDomainPresentation chrome;
    final NativeThemeDraftPreview lightPreview, darkPreview;
    private final NativeUi ui;
    private final LinearLayout root;
    private final ScrollView scroll;
    private JSONObject colors, previous;
    private boolean binding, closed, queued;
    private AlertDialog child;
    private final Runnable changed;
    private NativeAppearancePreferences.Subscription subscription, runtimeSubscription;

    NativeThemeEditor(NativeUi parent, NativeAppearancePreferences appearance, NativeThemeLibrary library,
            NativeThemeFile.Theme imported, Runnable changed) {
        super(parent.context);
        this.appearance = appearance; this.library = library; this.changed = changed;
        draft = appearance.draft("palette");
        requestWindowFeature(android.view.Window.FEATURE_NO_TITLE);
        LinearLayout shell = new LinearLayout(parent.context); shell.setOrientation(LinearLayout.VERTICAL);
        chrome = new NativeDomainPresentation(parent, shell); ui = chrome.ui;
        chrome.surface(shell, "elevated", 12, true);
        root = ui.column(); root.setPadding(ui.dp(18), ui.dp(18), ui.dp(18), ui.dp(18));
        root.addView(chrome.heading(ui.t("Edit theme")));
        root.addView(chrome.secondary(ui.t(imported == null ? "Theme changes have not been applied." : "Imported themes are previewed first. Saving creates a new theme, even when the name already exists.")));
        root.addView(chrome.label(ui.t("Theme name"), "text.label"));
        name = chrome.field(ui.t("Theme name"), false); name.setSingleLine(true); root.addView(name);
        root.addView(chrome.label(ui.t("Base style"), "text.label"));
        var baseOptions = NativeAppearanceSettings.GROUPS.stream().filter(group -> group.id.equals("palette")).findFirst().orElseThrow().fields.get(0).options;
        String[] bases = baseOptions.stream().map(option -> option.value).toArray(String[]::new);
        String[] labels = baseOptions.stream().map(option -> ui.t(option.label)).toArray(String[]::new);
        base = new NativeSelect(ui, ui.t("Base style"), "spool", bases, labels, false, value -> {
            NativeThemeLibrary.put(colors, "base", value); updateDraft(); schedulePreview();
        }); base.setMinimumHeight(ui.dp(48)); base.setMinimumOptionHeight(48); root.addView(base);
        for (String mode : List.of("light", "dark")) {
            root.addView(chrome.heading(ui.t(mode.equals("light") ? "Light variant" : "Dark variant")));
            LinearLayout advanced = ui.column(); advanced.setVisibility(View.GONE);
            for (int index = 0; index < ROLES.length; index++) {
                final String role = ROLES[index], key = mode + "." + role;
                if (NativeThemeEditorSettings.ROLES.get(index).advanced && (index == 0 || !NativeThemeEditorSettings.ROLES.get(index - 1).advanced)) {
                    Button expand = action(ui.t("Advanced colors"), () -> {});
                    java.util.function.Consumer<Boolean> disclosure = open -> {
                        advanced.setVisibility(open ? View.VISIBLE : View.GONE);
                        String label = NativeLocalPresentation.compose(ui, ui.t(mode.equals("light") ? "Light variant" : "Dark variant"), ": ", ui.t("Advanced colors"));
                        String state = ui.t(open ? "Expanded" : "Collapsed");
                        expand.setContentDescription(android.os.Build.VERSION.SDK_INT >= 30 ? label
                                : NativeLocalPresentation.compose(ui, label, ", ", state));
                        if (android.os.Build.VERSION.SDK_INT >= 30) expand.setStateDescription(state);
                    };
                    expand.setOnClickListener(view -> disclosure.accept(advanced.getVisibility() != View.VISIBLE));
                    disclosure.accept(false);
                    NativeLocalPresentation.onLocaleChange(ui, expand, () -> disclosure.accept(advanced.getVisibility() == View.VISIBLE));
                    root.addView(expand); root.addView(advanced);
                }
                LinearLayout host = NativeThemeEditorSettings.ROLES.get(index).advanced ? advanced : root;
                host.addView(chrome.label(ui.t(LABELS[index]), "text.label"));
                LinearLayout row = ui.row();
                EditText input = chrome.field(ui.t("Inherit color"), false); input.setSingleLine(true);
                String variantLabel = ui.t(mode.equals("light") ? "Light variant" : "Dark variant");
                String roleLabel = ui.t(LABELS[index]);
                input.setContentDescription(NativeLocalPresentation.compose(ui, variantLabel, ": ", roleLabel));
                fields.put(key, input); row.addView(input, new LinearLayout.LayoutParams(0, -2, 1));
                Button picker = action(ui.t("Choose color"), () -> pick(mode, role));
                picker.setContentDescription(NativeLocalPresentation.compose(ui, variantLabel, ": ", roleLabel, ": ", ui.t("Choose color")));
                row.addView(picker, new LinearLayout.LayoutParams(-2, -2)); host.addView(row);
                watch(input, () -> {
                    if (binding || closed) return;
                    String text = input.getText().toString().trim();
                    boolean valid = text.isEmpty() || text.matches("#[0-9a-fA-F]{6}");
                    input.setError(valid ? null : ui.t("Enter an opaque color in #RRGGBB format."));
                    if (valid) {
                        JSONObject overrides = colors.optJSONObject(mode);
                        if (overrides == null) { overrides = new JSONObject(); NativeThemeLibrary.put(colors, mode, overrides); }
                        if (text.isEmpty()) overrides.remove(role); else NativeThemeLibrary.put(overrides, role, text.toUpperCase(Locale.ROOT));
                        updateDraft();
                    }
                    schedulePreview();
                });
            }
        }
        root.addView(chrome.heading(ui.t("Theme draft preview")));
        root.addView(chrome.secondary(ui.t("Preview only: your display mode and saved colors do not change.")));
        lightPreview = new NativeThemeDraftPreview(ui, false, effective(), draft.preview());
        darkPreview = new NativeThemeDraftPreview(ui, true, effective(), draft.preview());
        for (NativeThemeDraftPreview preview : List.of(lightPreview, darkPreview)) {
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2);
            params.topMargin = ui.dp(16); root.addView(preview, params);
        }
        conflicts = ui.column(); root.addView(conflicts);
        undo = action(ui.t("Undo correction"), () -> {
            if (previous == null) return; JSONObject current = colors; colors = previous; previous = current; bindFields(); updateDraft(); schedulePreview();
        }); root.addView(undo);
        status = chrome.error(""); status.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE); root.addView(status);
        reload = action(ui.t("Reload colors"), () -> { draft.reload(); load(null); status.setText(""); schedulePreview(); }); root.addView(reload);
        overwrite = action(ui.t("Confirm overwrite"), () -> confirm(ui.t("Other windows changed these colors. Your draft is kept. Reload or confirm overwrite."), () -> commit(true))); root.addView(overwrite);
        scroll = NativeDomainPresentation.scroll(ui); scroll.addView(root);
        shell.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
        String[] lastStatus = {""};
        watch(status, () -> {
            String message = status.getText().toString();
            if (message.equals(lastStatus[0])) return;
            lastStatus[0] = message;
            if (!message.isEmpty()) scroll.post(() -> {
                if (!closed) status.requestRectangleOnScreen(
                        new android.graphics.Rect(0, 0, status.getWidth(), status.getHeight()), true);
            });
        });
        LinearLayout footer = ui.column(); footer.setPadding(ui.dp(18), ui.dp(10), ui.dp(18), ui.dp(10));
        LinearLayout actions = ui.row();
        apply = action(ui.t("Apply colors"), () -> commit(false));
        save = action(ui.t("Save to library"), this::saveTheme);
        actions.addView(save, new LinearLayout.LayoutParams(0, -2, 1));
        LinearLayout.LayoutParams applyParams = new LinearLayout.LayoutParams(0, -2, 1); applyParams.setMarginStart(ui.dp(8));
        actions.addView(apply, applyParams); footer.addView(actions);
        footer.addView(action(ui.t("Cancel"), this::cancel)); shell.addView(footer);
        setContentView(shell);
        getWindow().setSoftInputMode(android.view.WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE);
        setCanceledOnTouchOutside(true);
        setOnKeyListener((dialog, key, event) -> {
            if (key != KeyEvent.KEYCODE_ESCAPE) return false;
            if (event.getAction() == KeyEvent.ACTION_DOWN) cancel(); return true;
        });
        setOnDismissListener(ignored -> dispose());
        load(imported);
    }
    @Override public void dismiss() {
        // OnDismiss 通过消息异步通知；先停止订阅和帧回调，避免已提交的草稿再次预览。
        dispose();
        super.dismiss();
    }
    @Override public void show() {
        super.show(); getWindow().setLayout(-1, -1);
        subscription = appearance.subscribe(ignored -> schedulePreview());
        NativeAppearanceRuntime runtime = chrome.appearanceRuntime();
        if (runtime != null) runtimeSubscription = runtime.subscribe(ignored -> schedulePreview());
        renderPreview();
    }
    private Button action(String label, Runnable click) { Button result = chrome.button(label, false, click); result.setMinimumHeight(ui.dp(48)); return result; }
    private static void watch(TextView field, Runnable callback) {
        field.addTextChangedListener(new TextWatcher() {
            public void beforeTextChanged(CharSequence text, int start, int count, int after) {}
            public void onTextChanged(CharSequence text, int start, int before, int count) { callback.run(); }
            public void afterTextChanged(Editable text) {}
        });
    }
    private void load(NativeThemeFile.Theme imported) {
        JSONObject palette = draft.preview().group("palette");
        colors = imported == null ? palette.optJSONObject("custom_colors") : NativeThemeLibrary.colors(imported);
        if (imported == null && !palette.optString("theme_style").equals("custom")) colors = null;
        if (colors == null) { colors = new JSONObject(); NativeThemeLibrary.put(colors, "base", NativeAppearancePreferences.STYLES.contains(palette.optString("theme_style")) ? palette.optString("theme_style") : "spool"); }
        name.setText(imported == null ? ui.t("Custom colors") : imported.name); previous = null;
        bindFields(); updateDraft();
    }
    private void bindFields() {
        binding = true;
        base.bind(colors.optString("base", "spool"));
        for (var entry : fields.entrySet()) {
            String[] key = entry.getKey().split("\\."); JSONObject mode = colors.optJSONObject(key[0]);
            entry.getValue().setText(mode == null ? "" : mode.optString(key[1])); entry.getValue().setError(null);
        }
        binding = false;
    }
    private void updateDraft() {
        JSONObject patch = new JSONObject(); NativeThemeLibrary.put(patch, "theme_style", "custom"); NativeThemeLibrary.put(patch, "custom_colors", colors); draft.update(patch);
    }
    private void schedulePreview() {
        if (closed || queued) return; queued = true;
        root.postOnAnimation(() -> { queued = false; if (!closed) renderPreview(); });
    }
    private NativeAppearanceSnapshot effective() {
        NativeAppearanceRuntime runtime = chrome.appearanceRuntime();
        return runtime == null || runtime.snapshot() == null ? chrome.snapshot() : runtime.snapshot();
    }
    private boolean inputsValid() {
        for (EditText input : fields.values()) {
            String value = input.getText().toString().trim();
            if (!value.isEmpty() && !value.matches("#[0-9a-fA-F]{6}")) return false;
        }
        return true;
    }
    private List<NativeThemePalette.Conflict> audit(boolean night) {
        NativeAppearanceSnapshot effective = effective();
        var result = NativeThemePalette.resolve(draft.preview(), night, effective.moreContrast, effective.reduceTransparency);
        return result.conflicts;
    }
    void renderPreview() {
        if (closed || !isShowing()) return;
        NativeAppearanceSnapshot current = effective();
        NativeAppearancePreferences.Snapshot preferences = draft.preview();
        lightPreview.preview(current, preferences);
        darkPreview.preview(current, preferences);
        conflicts.removeAllViews();
        for (boolean night : new boolean[] {false, true}) {
            List<NativeThemePalette.Conflict> issues = audit(night);
            if (issues.isEmpty()) continue;
            String mode = night ? "dark" : "light";
            conflicts.addView(chrome.heading(ui.t("Readability conflicts")));
            conflicts.addView(chrome.secondary(ui.t("This variant is using a readable base because its overrides conflict.")));
            for (NativeThemePalette.Conflict conflict : issues) {
                conflicts.addView(chrome.secondary(ui.t("{variant}: {role} on {background}, {ratio}:1; required {target}:1.",
                        "variant", ui.t(night ? "Dark variant" : "Light variant"), "role", roleLabel(conflict.foreground), "background", roleLabel(conflict.background),
                        "ratio", String.format(Locale.ROOT, "%.2f", conflict.ratio), "target", String.format(Locale.ROOT, "%.1f", conflict.target))));
                String role = role(conflict.foreground);
                if (conflict.suggestion != null && role != null) conflicts.addView(action(ui.t("Suggested foreground: {color}", "color", conflict.suggestion), () -> {
                    previous = copy(colors); JSONObject overrides = colors.optJSONObject(mode);
                    if (overrides == null) { overrides = new JSONObject(); NativeThemeLibrary.put(colors, mode, overrides); }
                    NativeThemeLibrary.put(overrides, role, conflict.suggestion); bindFields(); updateDraft(); schedulePreview();
                }));
                else conflicts.addView(chrome.secondary(ui.t("Adjust the background or remove the override.")));
            }
            Set<String> clear = clearable(mode, issues);
            if (!clear.isEmpty()) conflicts.addView(action(ui.t("Restore readable overrides"), () -> confirm(
                    ui.t("Correction removes these overrides: {roles}.", "roles", String.join(", ", clear.stream().map(this::roleLabel).toArray(String[]::new))), () -> {
                        previous = copy(colors); JSONObject overrides = colors.optJSONObject(mode); for (String role : clear) overrides.remove(role);
                        bindFields(); updateDraft(); schedulePreview();
                    })));
        }
        boolean conflict = draft.conflicted(); reload.setVisibility(conflict ? View.VISIBLE : View.GONE); overwrite.setVisibility(conflict ? View.VISIBLE : View.GONE);
        if (conflict) status.setText(ui.t("Other windows changed these colors. Your draft is kept. Reload or confirm overwrite."));
        undo.setEnabled(previous != null);
        boolean valid = inputsValid() && NativeThemePalette.validate(colors, current.moreContrast);
        apply.setEnabled(valid); save.setEnabled(valid); overwrite.setEnabled(valid);
    }
    private Set<String> clearable(String mode, List<NativeThemePalette.Conflict> issues) {
        Set<String> clear = new LinkedHashSet<>(); JSONObject overrides = colors.optJSONObject(mode);
        if (overrides == null) return clear;
        for (var issue : issues) for (String token : List.of(issue.foreground, issue.background)) {
            String role = role(token);
            if (role != null && NativeThemeEditorSettings.ROLES.get(List.of(ROLES).indexOf(role)).advanced && overrides.has(role)) clear.add(role);
        }
        return clear;
    }
    private String roleLabel(String token) {
        String role = role(token); if (role == null && List.of(ROLES).contains(token)) role = token;
        for (int index = 0; index < ROLES.length; index++) if (ROLES[index].equals(role)) return ui.t(LABELS[index]);
        return token;
    }
    private static String role(String token) { for (int index = 0; index < VARIABLES.length; index++) if (VARIABLES[index].equals(token)) return ROLES[index]; return null; }
    void commit(boolean overwrite) {
        NativeAppearanceSnapshot current = effective();
        if (!inputsValid() || !NativeThemePalette.validate(colors, current.moreContrast)) { status.setText(ui.t("Both light and dark variants must pass the readability check.")); return; }
        appearance.systemMoreContrast(current.system.moreContrast);
        NativeAppearancePreferences.Update result = draft.commitPalette(overwrite);
        if (result == NativeAppearancePreferences.Update.SAVED || result == NativeAppearancePreferences.Update.UNCHANGED) { changed.run(); dismiss(); }
        else { status.setText(ui.t(result == NativeAppearancePreferences.Update.CONFLICT ? "Other windows changed these colors. Your draft is kept. Reload or confirm overwrite." : "Could not apply colors. Your draft is kept. Try again.")); renderPreview(); }
    }
    void saveTheme() {
        if (!inputsValid() || !NativeThemePalette.validate(colors, effective().moreContrast)) { status.setText(ui.t("Both light and dark variants must pass the readability check.")); return; }
        try {
            JSONObject file = copy(colors); NativeThemeLibrary.put(file, "version", 1); NativeThemeLibrary.put(file, "name", name.getText().toString());
            NativeThemeFile.Theme theme = NativeThemeFile.parse(file.toString()); library.create(theme);
            status.setText(ui.t("Theme library saved.")); changed.run();
        } catch (NativeThemeLibrary.Failure failure) { status.setText(ui.t(failure.key)); }
        catch (IllegalArgumentException invalid) { name.setError(ui.t("Theme name must contain 1–64 characters and no control characters.")); }
    }
    private void confirm(String message, Runnable action) {
        if (child != null) return;
        child = new AlertDialog.Builder(ui.context).setMessage(message).setNegativeButton(ui.t("Cancel"), null)
                .setPositiveButton(ui.t("Confirm"), (ignored, which) -> action.run()).create();
        child.show(); NativeDomainPresentation owner = NativeDomainPresentation.alert(ui, child);
        child.setOnDismissListener(ignored -> { owner.close(); child = null; });
    }
    private void pick(String mode, String role) {
        if (child != null) return;
        EditText field = fields.get(mode + "." + role);
        String raw = field.getText().toString();
        if (!raw.matches("#[0-9a-fA-F]{6}")) {
            var result = NativeThemePalette.resolve(draft.preview(), mode.equals("dark"), effective().moreContrast, effective().reduceTransparency);
            int index = List.of(ROLES).indexOf(role); raw = result.colors.get(VARIABLES[index]);
        }
        int color = Color.parseColor(raw); int[] channels = {Color.red(color), Color.green(color), Color.blue(color)};
        String before = field.getText().toString(); LinearLayout body = ui.column(); body.setPadding(ui.dp(20), 0, ui.dp(20), 0);
        String[] labels = {"Red", "Green", "Blue"};
        for (int index = 0; index < 3; index++) {
            final int channel = index; body.addView(chrome.label(ui.t(labels[index]), "text.label"));
            SeekBar slider = new SeekBar(ui.context); slider.setMax(255); slider.setProgress(channels[index]); slider.setContentDescription(ui.t(labels[index]));
            slider.setOnSeekBarChangeListener(new SeekBar.OnSeekBarChangeListener() {
                public void onProgressChanged(SeekBar bar, int progress, boolean fromUser) {
                    if (!fromUser) return; channels[channel] = progress;
                    field.setText(String.format(Locale.ROOT, "#%02X%02X%02X", channels[0], channels[1], channels[2]));
                }
                public void onStartTrackingTouch(SeekBar bar) {}
                public void onStopTrackingTouch(SeekBar bar) {}
            }); body.addView(slider);
        }
        boolean[] accepted = {false};
        child = new AlertDialog.Builder(ui.context).setTitle(ui.t("Choose color")).setView(body)
                .setNegativeButton(ui.t("Cancel"), null).setPositiveButton(ui.t("Confirm"), (ignored, which) -> accepted[0] = true).create();
        child.show(); NativeDomainPresentation owner = NativeDomainPresentation.alert(ui, child);
        child.setOnDismissListener(ignored -> { if (!closed && !accepted[0]) field.setText(before); owner.close(); child = null; });
    }
    private static JSONObject copy(JSONObject value) {
        try { return new JSONObject(value.toString()); } catch (org.json.JSONException impossible) { throw new IllegalArgumentException(impossible); }
    }
    private void dispose() {
        if (closed) return; closed = true; if (child != null) child.dismiss();
        if (subscription != null) { subscription.close(); subscription = null; }
        if (runtimeSubscription != null) { runtimeSubscription.close(); runtimeSubscription = null; }
        draft.close(); lightPreview.close(); darkPreview.close(); chrome.close();
    }
}
