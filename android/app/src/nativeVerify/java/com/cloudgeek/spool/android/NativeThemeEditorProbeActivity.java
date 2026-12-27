package com.cloudgeek.spool.android;

import android.app.Activity;
import android.graphics.Rect;
import android.os.Build;
import android.os.Bundle;
import android.text.Editable;
import android.view.View;
import android.view.ViewGroup;
import android.view.inputmethod.InputMethodManager;
import android.widget.Button;
import android.widget.FrameLayout;
import java.io.FileDescriptor;
import java.io.PrintWriter;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.UUID;
import org.json.JSONObject;

/** 无网络权限的独立验证包：默认内存，仅显式生命周期场景使用本包私有存储。 */
public final class NativeThemeEditorProbeActivity extends Activity {
    static final String MARKER = "SPOOL_P5_PROBE:";
    private final String token = UUID.randomUUID().toString();
    private final Map<String, String> storage = new LinkedHashMap<>();
    private NativeAppearancePreferences preferences;
    private NativeThemeLibrary library;
    private NativeAppearanceRuntime runtime;
    private NativeAppearanceSystem system;
    private NativeAppearanceSystem.Signals signals = NativeAppearanceSystem.Signals.defaults();
    private NativeAppearancePreferences.Subscription subscription;
    private NativeThemeEditor editor;
    private NativeUi ui;
    private FrameLayout root;
    private String textSize, error;
    private int writes, libraryWrites;
    private boolean destroyed, manual, persistent;

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        boolean dark = getIntent().getBooleanExtra("dark", false);
        manual = getIntent().getBooleanExtra("manual", false);
        persistent = getIntent().getBooleanExtra("persistent", false);
        if (manual && persistent) throw new IllegalArgumentException("Manual input must remain in memory");
        setTheme(dark ? R.style.SpoolDarkTheme : R.style.SpoolTheme);
        String locale = getIntent().getStringExtra("locale");
        if (locale == null || !java.util.List.of("en", "zh-CN", "ja").contains(locale)) locale = "en";
        textSize = "large".equals(getIntent().getStringExtra("text_size")) ? "large" : "normal";
        ui = new NativeUi(this, dark, locale);
        root = NativeWindow.content(this, ui);
        root.addView(ui.text("Isolated P5 verification — synthetic data only", 14, ui.text));
        setContentView(root);
        preferences = new NativeAppearancePreferences(new NativeAppearancePreferences.Storage() {
            public String read(String group) { return storage.get(group); }
            public boolean save(String group, String value) { writes++; storage.put(group, value); return true; }
        });
        library = new NativeThemeLibrary(new NativeThemeLibrary.Storage() {
            private String value;
            public String read() { return value; }
            public boolean save(String next) { libraryWrites++; value = next; return true; }
        });
        // 仅显式生命周期场景使用验证包自身的正式私有存储，卸载时一并清理。
        if (persistent) {
            preferences = NativeAppearancePreferences.get(this);
            library = NativeThemeLibrary.get(this);
        }
        runtime = new NativeAppearanceRuntime(new NativeTypographyRuntime());
        runtime.library(library.snapshot());
        ui.appearanceRuntime = runtime;
        subscription = preferences.subscribe(ignored -> refresh());
        system = new NativeAppearanceSystem(this, next -> { signals = next; refresh(); });
        system.refresh(); refresh();
        root.addOnLayoutChangeListener((view, l, t, r, b, ol, ot, or, ob) -> refresh());
        root.post(() -> {
            if (destroyed) return;
            try {
                editor = new NativeThemeEditor(ui, preferences, library, null, () -> {});
                editor.show(); editor.name.setText("Synthetic P5 theme");
            } catch (RuntimeException failure) { error = failure.toString(); }
        });
    }

    private void refresh() {
        if (destroyed || runtime == null) return;
        runtime.refresh(ui.dark ? "dark" : "light", new NativeTypographyPreferences.Snapshot(textSize, 0),
                preferences.snapshot(), signals, getResources().getConfiguration(),
                getResources().getDisplayMetrics(), root.getWidth(), ui.locale);
    }

    private NativeThemeDraftPreview preview(String mode) {
        if (editor == null || !editor.isShowing()) throw new IllegalStateException("Editor is not showing");
        if (!mode.equals("light") && !mode.equals("dark")) throw new IllegalArgumentException("Unknown variant");
        return mode.equals("light") ? editor.lightPreview : editor.darkPreview;
    }

    void command(String action) {
        if (action.equals("snapshot")) return;
        if (editor == null || !editor.isShowing()) throw new IllegalStateException("Editor is not showing");
        if (manual && java.util.List.of("draft", "grow", "save", "apply", "capture").contains(action))
            throw new IllegalStateException("Manual session requires user input and explicit UI actions");
        switch (action) {
            case "capture": {
                // 只渲染自有窗口，不采集系统通知、状态栏、输入法或其他应用的像素。
                View decor = editor.getWindow().getDecorView();
                android.graphics.Bitmap bitmap = android.graphics.Bitmap.createBitmap(decor.getWidth(), decor.getHeight(), android.graphics.Bitmap.Config.ARGB_8888);
                try (var output = new java.io.FileOutputStream(new java.io.File(getCacheDir(), "p5-editor.png"))) {
                    decor.draw(new android.graphics.Canvas(bitmap));
                    if (!bitmap.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, output)) throw new java.io.IOException("No bitmap output");
                } catch (java.io.IOException failure) { throw new IllegalStateException("Cannot capture owned editor", failure); }
                finally { bitmap.recycle(); }
                break;
            }
            case "text-normal": case "text-large":
                textSize = action.substring("text-".length()); refresh();
                break;
            case "preview-light": case "preview-dark": {
                NativeThemeDraftPreview sample = preview(action.endsWith("light") ? "light" : "dark");
                sample.requestRectangleOnScreen(new Rect(0, 0, sample.getWidth(), sample.getHeight()), true);
                break;
            }
            case "hint-long":
                editor.lightPreview.composer.input.bindHint((ui.t("Preview input") + " ").repeat(5).trim());
                break;
            case "hint-short":
                editor.lightPreview.composer.input.bindHint(ui.t("Preview input"));
                break;
            case "ime-show": {
                var input = editor.lightPreview.composer.input;
                input.requestFocus(); input.requestRectangleOnScreen(new Rect(0, 0, input.getWidth(), input.getHeight()), true);
                input.post(() -> getSystemService(InputMethodManager.class).showSoftInput(input, InputMethodManager.SHOW_IMPLICIT));
                break;
            }
            case "draft": {
                Editable buffer = editor.lightPreview.composer.input.getText();
                buffer.append("Synthetic draft\nSecond line");
                editor.lightPreview.composer.input.setSelection(2, 8);
                break;
            }
            case "grow": {
                editor.lightPreview.composer.input.getText().append("\nThird\nFourth\nFifth\nSixth\nSeventh\nEighth");
                editor.lightPreview.composer.input.setSelection(2, 8);
                break;
            }
            case "color":
                editor.fields.get("light.accent").setText("#123456");
                editor.fields.get("dark.accent").setText("#ABCDEF");
                editor.renderPreview();
                break;
            case "ime-hide":
                getSystemService(InputMethodManager.class).hideSoftInputFromWindow(editor.lightPreview.composer.input.getWindowToken(), 0);
                editor.name.clearFocus(); editor.lightPreview.composer.input.clearFocus();
                break;
            case "save": editor.save.performClick(); break;
            case "apply": editor.apply.performClick(); break;
            default: throw new IllegalArgumentException("Unknown probe action");
        }
    }

    private static JSONObject box(View view) throws org.json.JSONException {
        int[] position = new int[2]; view.getLocationOnScreen(position);
        Rect visible = new Rect(); boolean shown = view.getGlobalVisibleRect(visible);
        return new JSONObject().put("x", position[0]).put("y", position[1])
                .put("width", view.getWidth()).put("height", view.getHeight())
                .put("visible", shown).put("visibleWidth", shown ? visible.width() : 0)
                .put("visibleHeight", shown ? visible.height() : 0);
    }

    private JSONObject sample(NativeThemeDraftPreview sample) throws org.json.JSONException {
        var input = sample.composer.input;
        NativeAppearanceSnapshot current = sample.runtime.snapshot();
        JSONObject result = new JSONObject().put("box", box(sample)).put("composer", box(sample.composer)).put("input", box(input))
                .put("inputId", System.identityHashCode(input)).put("bufferId", System.identityHashCode(input.getText()))
                .put("textLength", input.length())
                .put("composingStart", android.view.inputmethod.BaseInputConnection.getComposingSpanStart(input.getText()))
                .put("composingEnd", android.view.inputmethod.BaseInputConnection.getComposingSpanEnd(input.getText()))
                .put("hint", input.getHint()).put("focused", input.hasFocus())
                .put("selectionStart", input.getSelectionStart()).put("selectionEnd", input.getSelectionEnd())
                .put("lines", input.getLineCount()).put("maxLines", input.getMaxLines()).put("lineHeight", input.getLineHeight())
                .put("oneLineHeight", input.oneLineCssHeight()).put("cssHeight", input.cssHeight())
                .put("padding", input.getCompoundPaddingTop() + input.getCompoundPaddingBottom())
                .put("paletteRevision", current.paletteRevision).put("typographyRevision", current.typographyRevision)
                .put("layoutRevision", current.layoutRevision).put("fallback", current.themePalette.fallback);
        // 手动输入只返回长度、摘要与 span 范围，不把输入原文写进诊断报告。
        if (manual) result.put("textDigest", textDigest(input.getText()));
        else result.put("value", input.getText().toString());
        return result;
    }

    private static String textDigest(CharSequence text) {
        try {
            byte[] digest = java.security.MessageDigest.getInstance("SHA-256")
                    .digest(text.toString().getBytes(java.nio.charset.StandardCharsets.UTF_8));
            StringBuilder result = new StringBuilder();
            for (byte value : digest) result.append(String.format(java.util.Locale.ROOT, "%02x", value & 0xff));
            return result.toString();
        } catch (java.security.NoSuchAlgorithmException unavailable) { throw new AssertionError(unavailable); }
    }

    private Button cancel(View view) {
        if (view instanceof Button && ((Button) view).getText().toString().equals(ui.t("Cancel"))) return (Button) view;
        if (view instanceof ViewGroup) {
            ViewGroup group = (ViewGroup) view;
            for (int i = 0; i < group.getChildCount(); i++) { Button found = cancel(group.getChildAt(i)); if (found != null) return found; }
        }
        return null;
    }

    JSONObject snapshot() throws org.json.JSONException {
        JSONObject result = new JSONObject().put("version", 1).put("token", token)
                .put("locale", ui.locale).put("dark", ui.dark).put("textSize", textSize).put("api", Build.VERSION.SDK_INT)
                .put("fontScale", getResources().getConfiguration().fontScale).put("density", getResources().getDisplayMetrics().density)
                .put("writes", persistent ? JSONObject.NULL : writes).put("libraryWrites", persistent ? JSONObject.NULL : libraryWrites)
                .put("storageMode", persistent ? "package-private" : "memory").put("themes", library.snapshot().themes.size())
                .put("palette", preferences.snapshot().group("palette"))
                .put("themeIds", new org.json.JSONArray(library.snapshot().themes.stream().map(record -> record.id).toArray()))
                .put("themeStyle", preferences.snapshot().value("palette", "theme_style"))
                .put("showing", editor != null && editor.isShowing()).put("formalGate", NativeSettings.P5_ENABLED).put("manual", manual);
        if (error != null) result.put("error", error);
        if (editor == null) return result.put("ready", false);
        View decor = editor.isShowing() ? editor.getWindow().getDecorView() : root;
        var insets = androidx.core.view.ViewCompat.getRootWindowInsets(decor);
        Rect frame = new Rect(); decor.getWindowVisibleDisplayFrame(frame);
        result.put("window", box(decor)).put("focusedWindow", decor.hasWindowFocus())
                .put("visibleBottom", frame.bottom).put("ready", decor.getWidth() > 0 && editor.lightPreview.getWidth() > 0);
        if (insets != null) {
            int ime = androidx.core.view.WindowInsetsCompat.Type.ime();
            result.put("imeVisible", insets.isVisible(ime)).put("imeBottom", insets.getInsets(ime).bottom);
        }
        if (editor.isShowing()) {
            Button cancel = cancel(decor);
            JSONObject footer = new JSONObject().put("apply", box(editor.apply)).put("save", box(editor.save));
            if (cancel != null) footer.put("cancel", box(cancel));
            result.put("footer", footer).put("applyEnabled", editor.apply.isEnabled()).put("saveEnabled", editor.save.isEnabled())
                    .put("light", sample(editor.lightPreview)).put("darkPreview", sample(editor.darkPreview));
        }
        return result;
    }

    @Override public void dump(String prefix, FileDescriptor fd, PrintWriter writer, String[] args) {
        if (args == null || args.length < 2 || !args[0].equals("spool-p5")) { super.dump(prefix, fd, writer, args); return; }
        try {
            // 只接收当前进程令牌；命令留在验证包内，不注入系统事件或操作其他应用。
            if (args.length == 3 && token.equals(args[2])) command(args[1]);
            else if (args.length != 2 || !args[1].equals("snapshot")) throw new IllegalArgumentException("Invalid probe token");
            writer.println(MARKER + snapshot());
        } catch (Exception failure) {
            writer.println(MARKER + new JSONObject(java.util.Map.of("error", failure.toString(), "token", token)));
        }
    }

    @Override protected void onDestroy() {
        destroyed = true;
        if (editor != null) editor.dismiss();
        if (subscription != null) subscription.close();
        if (system != null) system.close();
        if (ui != null) ui.dismissMenus();
        super.onDestroy();
    }
}
