package com.cloudgeek.spool.android;

import android.app.Activity;
import android.app.AlertDialog;
import android.view.View;
import android.widget.Button;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.TextView;

/** 本地库操作不隐含应用；每个已有记录的操作携带打开时的修订号。 */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeThemeLibrarySection extends LinearLayout implements AutoCloseable {
    final NativeThemeLibrary library;
    final LinearLayout records;
    final TextView status;
    final Button edit, importTheme, retry;
    NativeThemeEditor editor;
    private final NativeAppearancePreferences appearance;
    private final NativeDomainPresentation presentation;
    private final NativeUi ui;
    private final NativeThemeDocuments documents;
    private NativeAppearancePreferences.Subscription librarySubscription, appearanceSubscription;
    private AlertDialog confirmation;
    private boolean closed;
    NativeThemeLibrarySection(NativeUi parent, NativeAppearancePreferences appearance) {
        this(parent, appearance, NativeThemeLibrary.get(parent.context));
    }
    NativeThemeLibrarySection(NativeUi parent, NativeAppearancePreferences appearance, NativeThemeLibrary library) {
        super(parent.context); this.appearance = appearance; this.library = library;
        presentation = new NativeDomainPresentation(parent, this); ui = presentation.ui;
        documents = parent.context instanceof Activity ? NativeThemeDocuments.get((Activity) parent.context) : null;
        setOrientation(VERTICAL);
        edit = action("Edit custom colors", () -> openEditor(null)); addView(edit);
        TextView fallback = presentation.error(""); addView(fallback);
        presentation.paint(fallback, next -> {
            fallback.setText(next.themePalette.fallback ? ui.t("This variant is using a readable base because its overrides conflict.") : "");
            fallback.setVisibility(next.themePalette.fallback ? View.VISIBLE : View.GONE);
        });
        addView(presentation.heading(ui.t("Local themes")));
        addView(presentation.secondary(ui.t("Theme files contain colors only. They do not include your account, chats, device settings, or paths.")));
        addView(presentation.secondary(ui.t("Choose a JSON theme file (64 KiB maximum).")));
        importTheme = action("Import theme", () -> {
            if (documents != null) documents.open(this, theme -> { if (!closed) openEditor(theme); }, this::notice);
        }); addView(importTheme);
        records = ui.column(); addView(records);
        status = presentation.error(""); status.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE); addView(status);
        retry = action("Retry", () -> { library.retry(); bind(); }); addView(retry);
        bind();
    }
    private Button action(String key, Runnable click) { Button button = presentation.button(ui.t(key), false, click); button.setMinimumHeight(ui.dp(48)); return button; }
    void openEditor(NativeThemeFile.Theme theme) {
        if (editor != null && editor.isShowing()) return;
        editor = new NativeThemeEditor(ui, appearance, library, theme, this::bind); editor.show();
    }
    void bind() {
        if (closed) return;
        NativeThemeLibrary.Snapshot snapshot = library.snapshot();
        records.removeAllViews();
        boolean writable = snapshot.state == NativeThemeLibrary.State.SAVED;
        if (writable && snapshot.themes.isEmpty()) records.addView(presentation.secondary(ui.t("No saved themes yet.")));
        for (NativeThemeLibrary.Record record : snapshot.themes) {
            LinearLayout card = ui.column(); card.setPadding(ui.dp(12), ui.dp(12), ui.dp(12), ui.dp(12)); presentation.surface(card, "elevated", 8, true);
            card.addView(presentation.heading(record.theme.name));
            if (active(record)) card.addView(presentation.secondary(ui.t("Active")));
            Button apply = action("Apply theme", () -> apply(record)); apply.setEnabled(writable); card.addView(apply);
            card.addView(action("Edit theme", () -> openEditor(record.theme)));
            Button rename = action("Rename theme", () -> rename(record)); rename.setEnabled(writable); card.addView(rename);
            Button duplicate = action("Duplicate theme", () -> operation(() -> library.duplicate(record.id, record.revision))); duplicate.setEnabled(writable); card.addView(duplicate);
            Button remove = action("Delete theme", () -> remove(record)); remove.setEnabled(writable); card.addView(remove);
            Button export = action("Export theme", () -> { if (documents != null) documents.export(this, record.theme, this::notice); });
            export.setEnabled(documents != null); card.addView(export); records.addView(card);
        }
        importTheme.setEnabled(documents != null && writable);
        retry.setVisibility(writable ? View.GONE : View.VISIBLE);
        if (!writable) notice("Theme library is read-only or unavailable.");
        else if (appearance.snapshot().value("palette", "theme_style").equals("custom")
                && snapshot.missing(appearance.snapshot().value("palette", "active_theme_id"))) notice("The selected theme is missing. Classic colors are shown; your saved colors are kept.");
        else if (status.getText().toString().equals(ui.t("Theme library is read-only or unavailable."))
                || status.getText().toString().equals(ui.t("The selected theme is missing. Classic colors are shown; your saved colors are kept."))) status.setText("");
    }
    private boolean active(NativeThemeLibrary.Record record) {
        var palette = appearance.snapshot();
        return palette.value("palette", "theme_style").equals("custom")
                && palette.value("palette", "active_theme_id").equals(record.id);
    }
    private void notice(String key) { if (!closed) status.setText(ui.t(key)); }
    private void apply(NativeThemeLibrary.Record record) {
        NativeAppearanceSnapshot snapshot = presentation.snapshot();
        appearance.systemMoreContrast(snapshot.system.moreContrast);
        var result = appearance.applySavedTheme(library, record.id, record.revision);
        notice(result == NativeAppearancePreferences.Update.SAVED || result == NativeAppearancePreferences.Update.UNCHANGED ? "Personalization saved."
                : result == NativeAppearancePreferences.Update.CONFLICT ? "A theme changed in another window. Reload the library before trying again."
                : "Could not apply colors. Your draft is kept. Try again.");
        bind();
    }
    private boolean operation(Runnable action) {
        boolean saved = false;
        String message;
        try { action.run(); message = "Theme library saved."; saved = true; }
        catch (NativeThemeLibrary.Failure failure) { message = failure.key; }
        catch (IllegalArgumentException failure) { message = "Theme name must contain 1–64 characters and no control characters."; }
        bind(); notice(message);
        return saved;
    }
    private void rename(NativeThemeLibrary.Record record) {
        if (confirmation != null) return;
        EditText input = presentation.field(ui.t("Theme name"), false); input.setSingleLine(true); input.setText(record.theme.name);
        LinearLayout body = ui.column(); body.setPadding(ui.dp(20), 0, ui.dp(20), 0); body.addView(input);
        AlertDialog dialog = new AlertDialog.Builder(ui.context).setTitle(ui.t("Rename theme")).setView(body)
                .setNegativeButton(ui.t("Cancel"), null).setPositiveButton(ui.t("Save theme"), null).create();
        show(dialog);
        dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener(view -> {
            try { library.rename(record.id, input.getText().toString(), record.revision); notice("Theme library saved."); dialog.dismiss(); }
            catch (NativeThemeLibrary.Failure failure) { notice(failure.key); }
            catch (IllegalArgumentException failure) { input.setError(ui.t("Theme name must contain 1–64 characters and no control characters.")); }
        });
    }
    private void remove(NativeThemeLibrary.Record record) {
        if (confirmation != null) return;
        boolean active = active(record);
        AlertDialog dialog = new AlertDialog.Builder(ui.context).setTitle(ui.t("Delete theme"))
                .setMessage(ui.t(active ? "Delete the active theme? The interface will return to classic colors." : "Delete this saved theme?"))
                .setNegativeButton(ui.t("Cancel"), null).setPositiveButton(ui.t("Delete theme"), null).create();
        show(dialog);
        dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener(view -> {
            // 确认期间才变为活动项时，必须重新说明回退经典的后果。
            if (!active && active(record)) {
                confirmation = null; dialog.dismiss(); remove(record); return;
            }
            if (operation(() -> library.remove(record.id, record.revision))) dialog.dismiss();
            else dialog.setMessage(ui.t(active(record)
                    ? "Delete the active theme? The interface will return to classic colors." : "Delete this saved theme?")
                    + "\n\n" + status.getText());
        });
    }
    private void show(AlertDialog dialog) {
        confirmation = dialog; dialog.show(); NativeDomainPresentation chrome = NativeDomainPresentation.alert(ui, dialog);
        dialog.setOnDismissListener(ignored -> { chrome.close(); if (confirmation == dialog) confirmation = null; });
    }
    @Override protected void onAttachedToWindow() {
        super.onAttachedToWindow(); if (closed || librarySubscription != null) return;
        librarySubscription = library.subscribe(ignored -> bind()); appearanceSubscription = appearance.subscribe(ignored -> bind());
        library.refresh(); bind();
    }
    private void detach() {
        if (librarySubscription != null) { librarySubscription.close(); librarySubscription = null; }
        if (appearanceSubscription != null) { appearanceSubscription.close(); appearanceSubscription = null; }
        if (confirmation != null) confirmation.dismiss(); if (editor != null) editor.dismiss();
        if (documents != null) documents.cancel(this);
    }
    @Override protected void onDetachedFromWindow() { detach(); super.onDetachedFromWindow(); }
    @Override public void close() { if (closed) return; closed = true; detach(); presentation.close(); }
}
