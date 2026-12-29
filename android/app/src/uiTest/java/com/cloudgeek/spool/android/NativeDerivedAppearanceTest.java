package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.app.Dialog;
import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.graphics.Insets;
import android.graphics.Rect;
import android.graphics.drawable.Drawable;
import android.os.Build;
import android.os.Looper;
import android.text.Editable;
import android.text.Selection;
import android.text.Spannable;
import android.text.Spanned;
import android.view.View;
import android.view.ViewGroup;
import android.view.Window;
import android.view.WindowInsets;
import android.view.WindowManager;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Rule;
import org.junit.Test;
import org.junit.rules.TemporaryFolder;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.Shadows;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;
import org.robolectric.util.ReflectionHelpers;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, qualifiers = "w600dp-h800dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeDerivedAppearanceTest {
    @Rule public final TemporaryFolder temporary = new TemporaryFolder();
    private static final class Environment implements AutoCloseable {
        final ActivityController<Activity> activity = Robolectric.buildActivity(Activity.class).setup().visible();
        final NativeAppearanceRuntime appearance = new NativeAppearanceRuntime(new NativeTypographyRuntime());
        final NativeAppearancePreferences preferences;
        final LinearLayout root;
        final NativeDomainPresentation domain;
        final NativeUi ui;
        String theme = "light";
        Environment() {
            Map<String, String> values = new HashMap<>();
            preferences = new NativeAppearancePreferences(new NativeAppearancePreferences.Storage() {
                public String read(String group) { return values.get(group); }
                public boolean save(String group, String value) { values.put(group, value); return true; }
            });
            NativeUi parent = new NativeUi(activity.get(), false, "en"); parent.appearanceRuntime = appearance;
            root = parent.column(); activity.get().setContentView(root); frames(root);
            publish(); parent.refreshPresentation(appearance.snapshot(), "en");
            domain = new NativeDomainPresentation(parent, root); ui = domain.ui;
        }
        NativeAppearanceSnapshot publish() {
            return appearance.refresh(theme, new NativeTypographyPreferences.Snapshot("normal", 0), preferences.snapshot(),
                    NativeAppearanceSystem.Signals.defaults(), root.getResources().getConfiguration(), root.getResources().getDisplayMetrics(), 600, "en");
        }
        NativeAppearanceSnapshot update(String group, JSONObject values) {
            NativeAppearancePreferences.Update changed = preferences.update(group, values);
            assertTrue(changed == NativeAppearancePreferences.Update.SAVED || changed == NativeAppearancePreferences.Update.UNCHANGED);
            return publish();
        }
        NativeAppearanceSnapshot custom(String background, String sidebar, String accent) throws Exception {
            JSONObject colors = new JSONObject().put("background", background).put("accent", accent);
            if (sidebar != null) colors.put("sidebar", sidebar);
            NativeAppearanceSnapshot next = update("palette", new JSONObject().put("theme_style", "custom")
                    .put("custom_colors", new JSONObject().put("base", "spool").put(theme, colors)));
            assertFalse(next.themePalette.fallback); return next;
        }
        public void close() { domain.close(); activity.close(); }
    }
    private static void frames(View root) {
        for (int i = 0; i < 3; i++) {
            root.measure(View.MeasureSpec.makeMeasureSpec(600, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
            root.layout(0, 0, 600, 800); root.getViewTreeObserver().dispatchOnPreDraw();
            Shadows.shadowOf(Looper.getMainLooper()).idle();
        }
    }
    private static void layout(View view) {
        view.measure(View.MeasureSpec.makeMeasureSpec(600, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
        view.layout(0, 0, 600, 800);
    }
    private static <T> T first(View root, Class<T> type) {
        if (type.isInstance(root)) return type.cast(root);
        if (root instanceof ViewGroup group) for (int i = 0; i < group.getChildCount(); i++) {
            T result = first(group.getChildAt(i), type); if (result != null) return result;
        }
        return null;
    }
    private static TextView text(View root, String value) {
        if (root instanceof TextView label && root.getVisibility() == View.VISIBLE && value.contentEquals(label.getText())) return label;
        if (root instanceof ViewGroup group) for (int i = 0; i < group.getChildCount(); i++) {
            TextView result = text(group.getChildAt(i), value); if (result != null) return result;
        }
        return null;
    }
    private static int pixel(View view, int x, int y) {
        Bitmap image = Bitmap.createBitmap(view.getWidth(), view.getHeight(), Bitmap.Config.ARGB_8888);
        try { view.draw(new Canvas(image)); return image.getPixel(x, y); } finally { image.recycle(); }
    }
    private static int background(Drawable drawable, int x, int y) {
        Rect old = new Rect(drawable.getBounds()); Bitmap image = Bitmap.createBitmap(600, 800, Bitmap.Config.ARGB_8888);
        try { drawable.setBounds(0, 0, 600, 800); drawable.draw(new Canvas(image)); return image.getPixel(x, y); }
        finally { drawable.setBounds(old); image.recycle(); }
    }
    private static void paints(View view, int color) {
        Bitmap image = Bitmap.createBitmap(view.getWidth(), view.getHeight(), Bitmap.Config.ARGB_8888);
        try {
            view.draw(new Canvas(image));
            for (int y = 0; y < image.getHeight(); y++) for (int x = 0; x < image.getWidth(); x++) if (image.getPixel(x, y) == color) return;
            fail("Missing rendered ink " + Integer.toHexString(color));
        } finally { image.recycle(); }
    }
    private static String hex(int color) { return String.format(java.util.Locale.ROOT, "#%06X", color & 0xffffff); }
    private static void readable(int foreground, int background) {
        assertTrue(hex(foreground) + " on " + hex(background), NativePaletteColor.contrastRatio(hex(foreground), hex(background)) >= 4.5);
    }
    private static void insets(View content, boolean ime) throws Exception {
        WindowInsets insets = Build.VERSION.SDK_INT >= 30 ? new WindowInsets.Builder()
                .setInsets(WindowInsets.Type.systemBars(), Insets.of(2, 24, 3, 20))
                .setInsets(WindowInsets.Type.ime(), Insets.of(0, 0, 0, ime ? 240 : 0))
                .setVisible(WindowInsets.Type.systemBars() | WindowInsets.Type.ime(), true).build()
                : WindowInsets.class.getConstructor(Rect.class).newInstance(new Rect(2, 24, 3, ime ? 240 : 20));
        content.dispatchApplyWindowInsets(insets);
    }
    private static void bars(Window window, WebPalette palette, int navigation, int unrelated) {
        int flags = window.getDecorView().getSystemUiVisibility();
        assertEquals(unrelated, flags & unrelated);
        boolean statusLight = NativePaletteColor.contrastRatio("#000000", hex(palette.surface)) >= NativePaletteColor.contrastRatio("#FFFFFF", hex(palette.surface));
        boolean navigationLight = NativePaletteColor.contrastRatio("#000000", hex(navigation)) >= NativePaletteColor.contrastRatio("#FFFFFF", hex(navigation));
        assertEquals(statusLight, (flags & View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR) != 0);
        assertEquals(navigationLight, (flags & View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR) != 0);
        readable(statusLight ? 0xff000000 : 0xffffffff, palette.surface);
        readable(navigationLight ? 0xff000000 : 0xffffffff, navigation);
        if (Build.VERSION.SDK_INT >= 35) {
            assertEquals(0, window.getStatusBarColor()); assertEquals(0, window.getNavigationBarColor());
        } else {
            assertEquals(palette.surface, window.getStatusBarColor()); assertEquals(navigation, window.getNavigationBarColor());
        }
        assertEquals(palette.surface, background(window.getDecorView().getBackground(), 300, 5));
        assertEquals(navigation, background(window.getDecorView().getBackground(), 300, 795));
    }
    @Test public void pushStartupAndLiveBarsUseSeparateBackgroundsWithoutReplacingControlsOrCallingActions() throws Exception {
        try (Environment env = new Environment()) {
            env.custom("#000000", null, "#FFFFFF");
            List<String> actions = new ArrayList<>();
            NativePushSettings page = new NativePushSettings(env.ui, value -> actions.add("global"), (id, value) -> actions.add("server"),
                    () -> actions.add("permission"), () -> actions.add("system"), actions::add);
            try {
                Window window = page.getWindow();
                assertEquals(0, window.getDecorView().getSystemUiVisibility() & (View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR | View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR));
                page.bind(new NativePushSettings.State(true, true, List.of(new NativePushSettings.Server("fake", "Local fixture", "", "", false, true, "Ready", "", true, false))));
                page.show(); frames(page.page); insets(page.page, false); layout(page.page);
                int unrelated = View.SYSTEM_UI_FLAG_LAYOUT_FULLSCREEN | View.SYSTEM_UI_FLAG_IMMERSIVE_STICKY;
                window.getDecorView().setSystemUiVisibility(window.getDecorView().getSystemUiVisibility() | unrelated);
                window.setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE | WindowManager.LayoutParams.SOFT_INPUT_STATE_HIDDEN);
                int softInput = window.getAttributes().softInputMode;
                View row = page.rows.get("fake"), toggle = page.enabled; Drawable backing = window.getDecorView().getBackground(), pageBackground = page.page.getBackground();
                Object label = page.summary.getText(), layout = page.summary.getLayout(); int width = page.page.getWidth(), height = page.page.getHeight();
                bars(window, env.appearance.snapshot().palette, env.appearance.snapshot().palette.sidebar, unrelated);
                // 两个灰阶横跨黑白图标的最优分界，但仍允许同一正文墨色达到 4.5。
                NativeAppearanceSnapshot split = env.custom("#757575", "#777777", "#FFFFFF");
                assertEquals(0, window.getDecorView().getSystemUiVisibility() & View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR);
                assertNotEquals(0, window.getDecorView().getSystemUiVisibility() & View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR);
                for (int i = 0; i < 3; i++) {
                    NativeAppearanceSnapshot next = i == 0 ? split : i == 1 ? env.custom("#FFFFFF", null, "#000000")
                            : env.update("palette", new JSONObject().put("theme_style", "forest"));
                    bars(window, next.palette, next.palette.sidebar, unrelated);
                    assertEquals(next.palette.surface, pixel(page.page, 300, 5));
                    assertEquals(next.palette.sidebar, pixel(page.page, 300, 795));
                    assertSame(backing, window.getDecorView().getBackground()); assertSame(pageBackground, page.page.getBackground());
                    assertSame(row, page.rows.get("fake")); assertSame(toggle, page.enabled); assertSame(label, page.summary.getText()); assertSame(layout, page.summary.getLayout());
                    assertEquals(softInput, window.getAttributes().softInputMode); assertEquals(width, page.page.getWidth()); assertEquals(height, page.page.getHeight());
                    assertEquals(24, page.page.getPaddingTop()); assertEquals(20, page.page.getPaddingBottom()); assertTrue(actions.isEmpty());
                }
            } finally { page.dismiss(); }
        }
    }
    @Test public void meetingStartupAndLiveBarsKeepImeSearchCompositionAndRequests() throws Exception {
        try (Environment env = new Environment()) {
            env.theme = "dark"; env.custom("#FFFFFF", null, "#000000");
            var scope = new NativeMeetingSpool.Scope("fake", "https://example.invalid", "fixture", "project");
            var auth = new NativeMeetingNetwork.Login(scope.server(), scope.origin(), scope.account(), null, "isolated", "en");
            NativeMeetingCapture capture = new NativeMeetingCapture(env.activity.get(), new NativeMeetingSpool(temporary.newFolder()));
            List<String> requests = new ArrayList<>();
            JSONObject detail = new JSONObject("{id:'meeting',title:'Local fixture',status:'complete',can_manage:true,segments:[{id:'s',text:'Transcript body',start_ms:0,end_ms:1000}]}");
            NativeMeetingWindow dialog = new NativeMeetingWindow(env.ui, scope, capture, "Local fixture", () -> auth, Runnable::run,
                    (title, failed) -> fail("Palette must not record"), value -> fail("Palette must not navigate"), "meeting", (login, owner) -> new NativeMeetingApi() {
                        public void verify() {} public void close() {}
                        public JSONObject request(String id, String action, JSONObject body) { requests.add(action); assertEquals("read", action); return detail; }
                    });
            try {
                Window window = dialog.getWindow();
                assertNotEquals(0, window.getDecorView().getSystemUiVisibility() & View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR);
                dialog.show(); View viewport = ReflectionHelpers.getField(dialog, "viewport"); frames(viewport); insets(viewport, true); layout(viewport);
                EditText search = first(viewport, EditText.class); assertNotNull(search); search.setText("Transcript"); search.setSelection(1, 4); assertTrue(search.requestFocus());
                Editable buffer = search.getText(); Object composing = new Object(); buffer.setSpan(composing, 2, 5, Spanned.SPAN_COMPOSING | Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
                layout(viewport); Object layout = search.getLayout(), backing = window.getDecorView().getBackground(); int count = requests.size();
                int unrelated = View.SYSTEM_UI_FLAG_FULLSCREEN | View.SYSTEM_UI_FLAG_LAYOUT_FULLSCREEN | View.SYSTEM_UI_FLAG_IMMERSIVE_STICKY;
                window.getDecorView().setSystemUiVisibility(window.getDecorView().getSystemUiVisibility() | unrelated);
                window.setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE); int softInput = window.getAttributes().softInputMode;
                for (String background : new String[] {"#000000", "#FFFFFF"}) {
                    NativeAppearanceSnapshot next = env.custom(background, null, background.equals("#FFFFFF") ? "#000000" : "#FFFFFF");
                    bars(window, next.palette, next.palette.surface, unrelated);
                    assertEquals(next.palette.surface, pixel(viewport, 300, 5)); assertEquals(next.palette.surface, pixel(viewport, 300, 795));
                    assertSame(backing, window.getDecorView().getBackground()); assertSame(search, first(viewport, EditText.class)); assertSame(buffer, search.getText()); assertSame(layout, search.getLayout());
                    assertEquals(1, search.getSelectionStart()); assertEquals(4, search.getSelectionEnd()); assertEquals(2, buffer.getSpanStart(composing)); assertEquals(5, buffer.getSpanEnd(composing));
                    assertEquals(240, viewport.getPaddingBottom()); assertEquals(24, viewport.getPaddingTop()); assertEquals(softInput, window.getAttributes().softInputMode); assertEquals(count, requests.size());
                }
            } finally { dialog.dismiss(); }
        }
    }
    @Test public void codeAndMermaidChromeFollowHostWhileReadingPairsBuffersAndCompilationStayIndependent() throws Exception {
        try (Environment env = new Environment()) {
            env.custom("#FFFFFF", null, "#000000"); env.update("code", new JSONObject().put("code_theme", "dark").put("code_size", "larger"));
            List<Runnable> syntaxJobs = new ArrayList<>(); env.ui.syntax = new NativeSyntax(syntaxJobs::add, (language, source, dark) -> List.of(), () -> {});
            NativeCodeBlock block = new NativeCodeBlock(env.ui, env.ui.text, 14, value -> {}); block.bind("js", "\tconst value = 1;"); env.root.addView(block);
            NativeFileSource file = new NativeFileSource(env.ui, "sample.js", "\tconst value = 1;", 0); env.root.addView(file);
            View raw = NativeActivityList.raw(env.ui, "\traw input"); env.root.addView(raw); TextView rawText = first(raw, TextView.class);
            String diff = "diff --git a/f.js b/f.js\n--- a/f.js\n+++ b/f.js\n@@ -1 +1 @@\n-old\n+new\n";
            NativePatchView patch = (NativePatchView) NativePatchView.render(env.ui, diff, false); env.root.addView(patch);
            NativeUnifiedDiff unified = new NativeUnifiedDiff(env.ui, diff); env.root.addView(unified);
            String diagram = "graph TD; A-->B"; env.ui.mermaidCache.put(env.ui.mermaidCache.key(diagram, false), NativeMermaidCache.ERROR);
            NativeMermaidPreview preview = new NativeMermaidPreview(env.ui);
            try {
                preview.bind(diagram); preview.show(); frames(env.root); frames(preview.getWindow().getDecorView());
                assertEquals(NativeCodePresentation.sizePx(preview.source, env.appearance.snapshot()), preview.source.getTextSize(), .01f);
                Spannable buffer = (Spannable) block.code.getText(); Selection.setSelection(buffer, 1, 5);
                Spannable sourceBuffer = (Spannable) preview.source.getText(); Selection.setSelection(sourceBuffer, 1, 5);
                Object codeLayout = block.code.getLayout(), rawLayout = rawText.getLayout(), previewLayout = preview.source.getLayout(), fileLayout = file.getLayout();
                Object rawBuffer = rawText.getText(), fileBuffer = file.getText(); int jobs = syntaxJobs.size();
                Object diagramView = preview.diagram, rows = unified.rows; long typography = env.appearance.snapshot().typographyRevision, layout = env.appearance.snapshot().layoutRevision;
                for (String style : new String[] {"paper", "mist", "forest", "graphite", "spool"}) {
                    NativeAppearanceSnapshot next = env.update("palette", new JSONObject().put("theme_style", style));
                    // NativeSurface 由 onDraw 绘制基础表面，不要求额外的 background Drawable。
                    assertEquals(next.palette.input, pixel(block, block.getWidth() / 2, 5));
                    assertEquals(next.palette.muted, block.language.getCurrentTextColor()); readable(block.language.getCurrentTextColor(), next.palette.input);
                    assertEquals(next.palette.borderStrong, background(patch.getChildAt(0).getBackground(), 300, 0));
                    NativeSurface surface = first(preview.getWindow().getDecorView(), NativeSurface.class); assertNotNull(surface);
                    // NativeModalFrame 拥有宿主 elevated 表面；源码 fallback 自有整套 code_theme。
                    assertEquals(next.palette.elevated, pixel(surface, surface.getWidth() / 2, 5));
                    readable(text(surface, "Mermaid").getCurrentTextColor(), next.palette.elevated);
                    assertEquals(new NativeDiffPalette(true).bg, pixel(block.scroll, block.scroll.getWidth() - 2, 2));
                    assertEquals(new NativeSourcePalette(true).foreground, block.code.getCurrentTextColor()); readable(block.code.getCurrentTextColor(), new NativeDiffPalette(true).bg);
                    assertEquals(next.palette.input, pixel(rawText, rawText.getWidth() - 2, 1));
                    assertEquals(next.palette.text, rawText.getCurrentTextColor());
                    assertEquals(next.palette.selected, rawText.getHighlightColor());
                    assertEquals(new NativeDiffPalette(true).bg, pixel(preview.fallback, preview.fallback.getWidth() - 2, 1));
                    assertEquals(new NativeSourcePalette(true).foreground, preview.source.getCurrentTextColor());
                    assertEquals(new NativeDiffPalette(true).bg, pixel(file, file.getWidth() - 2, 1));
                    assertEquals(new NativeDiffPalette(true).bg, pixel(unified, 1, 1));
                    assertSame(buffer, block.code.getText()); assertEquals(1, block.code.getSelectionStart()); assertEquals(5, block.code.getSelectionEnd());
                    assertSame(sourceBuffer, preview.source.getText()); assertEquals(1, preview.source.getSelectionStart()); assertEquals(5, preview.source.getSelectionEnd());
                    assertSame(rawBuffer, rawText.getText()); assertSame(fileBuffer, file.getText());
                    assertSame(codeLayout, block.code.getLayout()); assertSame(rawLayout, rawText.getLayout()); assertSame(previewLayout, preview.source.getLayout()); assertSame(fileLayout, file.getLayout());
                    assertSame(diagramView, preview.diagram); assertSame(rows, unified.rows); assertEquals(jobs, syntaxJobs.size());
                    assertEquals(typography, next.typographyRevision); assertEquals(layout, next.layoutRevision);
                }
                int generation = ReflectionHelpers.getField(preview.diagram, "generation");
                env.update("code", new JSONObject().put("code_theme", "light"));
                assertEquals(new NativeSourcePalette(false).foreground, block.code.getCurrentTextColor());
                assertEquals(new NativeSourcePalette(false).foreground, preview.source.getCurrentTextColor());
                assertEquals(new NativeDiffPalette(false).bg, pixel(preview.fallback, preview.fallback.getWidth() - 2, 1));
                assertSame(sourceBuffer, preview.source.getText()); assertEquals(generation, (int) ReflectionHelpers.getField(preview.diagram, "generation"));
                assertEquals("只更新语法任务，不重新提交图表", jobs + 3, syntaxJobs.size());
                env.update("code", new JSONObject().put("code_theme", "theme"));
                for (String style : new String[] {"mist", "forest", "custom"}) {
                    NativeAppearanceSnapshot next = env.update("palette", new JSONObject().put("theme_style", style));
                    assertEquals(next.palette.input, pixel(block.scroll, block.scroll.getWidth() - 2, 2));
                    assertEquals(next.palette.text, block.code.getCurrentTextColor()); assertEquals(next.palette.selected, block.code.getHighlightColor());
                    assertEquals(next.palette.input, pixel(file, file.getWidth() - 2, 1)); assertEquals(next.palette.text, file.getCurrentTextColor());
                    assertEquals(next.palette.input, pixel(unified, 1, 1));
                    assertEquals(next.palette.input, ((NativeDiffPalette) ReflectionHelpers.getField(patch, "palette")).bg);
                    assertEquals(next.palette.input, pixel(preview.fallback, preview.fallback.getWidth() - 2, 1));
                    assertEquals(next.palette.text, preview.source.getCurrentTextColor()); assertEquals(next.palette.selected, preview.source.getHighlightColor());
                    assertSame(buffer, block.code.getText()); assertEquals(1, block.code.getSelectionStart()); assertEquals(5, block.code.getSelectionEnd());
                    assertSame(sourceBuffer, preview.source.getText()); assertEquals(1, preview.source.getSelectionStart()); assertEquals(5, preview.source.getSelectionEnd());
                    assertEquals(typography, next.typographyRevision); assertEquals(layout, next.layoutRevision);
                    assertEquals(generation, (int) ReflectionHelpers.getField(preview.diagram, "generation"));
                }
            } finally { preview.dismiss(); env.ui.syntax.close(); }
        }
    }
    @Test public void themeFollowingUsesExactBackgroundAndKeepsOriginalSyntaxInPlace() throws Exception {
        try (Environment env = new Environment()) {
            env.update("code", new JSONObject().put("code_theme", "theme"));
            List<Runnable> jobs = new ArrayList<>();
            env.ui.syntax = new NativeSyntax(jobs::add, (path, source, dark) -> List.of(new NativeSyntaxEngine.Line(0, source.length(),
                    List.of(new NativeSyntaxEngine.Run(0, source.length(), 0xff737373, 0)))), () -> {});
            String source = "// Original 日本語 comment " + "long source ".repeat(40);
            NativeCodeBlock block = new NativeCodeBlock(env.ui, env.ui.text, 14, value -> {}); block.bind("js", source); env.root.addView(block);
            NativeFileSource file = new NativeFileSource(env.ui, "sample.js", source, 0); env.root.addView(file); frames(env.root);
            // 分词提交后先改变背景；迟到的完成回调必须按最新配色绘制。
            env.update("palette", new JSONObject().put("theme_style", "custom").put("custom_colors",
                    new JSONObject().put("base", "spool").put("light", new JSONObject().put("input", "#9D9D9D"))));
            int pending = jobs.size(); for (int i = 0; i < pending; i++) jobs.get(i).run(); frames(env.root);
            Object[] buffers = {block.code.getText(), file.getText()}, layouts = {block.code.getLayout(), file.getLayout()};
            android.text.style.ForegroundColorSpan[] spans = new android.text.style.ForegroundColorSpan[2];
            TextView[] views = {block.code, file};
            for (int i = 0; i < views.length; i++) {
                Selection.setSelection((Spannable) views[i].getText(), 1, 5);
                spans[i] = ((Spanned) buffers[i]).getSpans(0, source.length(), android.text.style.ForegroundColorSpan.class)[0];
            }
            block.scroll.scrollTo(80, 0); int left = block.scroll.getScrollX(); assertTrue(left > 0);
            long typography = env.appearance.snapshot().typographyRevision, layout = env.appearance.snapshot().layoutRevision;
            for (String input : new String[] {"#9D9D9D", "#18A46C", "#FFFFFF", "#9D9D9D"}) {
                NativeAppearanceSnapshot next = env.update("palette", new JSONObject().put("theme_style", "custom").put("custom_colors",
                        new JSONObject().put("base", "spool").put("light", new JSONObject().put("input", input))));
                assertFalse(next.themePalette.fallback); assertEquals(android.graphics.Color.parseColor(input), next.palette.input);
                for (int i = 0; i < views.length; i++) {
                    assertEquals(0xff737373, spans[i].getForegroundColor());
                    assertEquals(next.palette.input, i == 0 ? pixel(block.scroll, block.scroll.getWidth() - 2, 2) : pixel(file, file.getWidth() - 2, 1));
                    assertSame(spans[i], ((Spanned) buffers[i]).getSpans(0, source.length(), android.text.style.ForegroundColorSpan.class)[0]);
                    assertSame(buffers[i], views[i].getText()); assertSame(layouts[i], views[i].getLayout()); assertEquals(source, views[i].getText().toString());
                    assertEquals(1, views[i].getSelectionStart()); assertEquals(5, views[i].getSelectionEnd());
                }
                assertEquals(left, block.scroll.getScrollX()); assertEquals(pending, jobs.size());
                assertEquals(typography, next.typographyRevision); assertEquals(layout, next.layoutRevision);
            }
            env.ui.syntax.close();
        }
    }
    @Test public void themeFollowingKeepsExactBackgroundAndOriginalDiffColorsEvenWhenEqual() throws Exception {
        try (Environment env = new Environment()) {
            env.update("code", new JSONObject().put("code_theme", "theme"));
            NativeAppearanceSnapshot next = env.update("palette", new JSONObject().put("theme_style", "custom").put("custom_colors",
                    new JSONObject().put("base", "spool").put("light", new JSONObject().put("input", "#18A46C"))));
            assertFalse(next.themePalette.fallback); assertEquals(0xff18a46c, next.palette.input);
            NativeDiffPalette palette = NativeCodePresentation.diff(next), original = new NativeDiffPalette(false);
            assertEquals(next.palette.input, palette.bg); assertEquals(original.added, palette.added);
            assertEquals(original.deleted, palette.deleted); assertEquals(original.modified, palette.modified);
            assertEquals(palette.bg, palette.additionBg); assertEquals(palette.bg, palette.additionGutter);
        }
    }
    @Test public void themeFollowingDiffTintsMatchSharedCssLabColors() {
        NativeDiffPalette light = new NativeDiffPalette(false, new WebPalette(false));
        assertEquals(0xffe3f1e5, light.additionBg); assertEquals(0xfffbe4de, light.deletionBg);
        NativeDiffPalette dark = new NativeDiffPalette(true, new WebPalette(true));
        assertEquals(0xff2e4336, dark.additionBg); assertEquals(0xff50302a, dark.deletionBg);
    }

    @Test public void codeErrorUsesItsOwnReadableBackgroundOnCreationAndAppearanceUpdates() throws Exception {
        try (Environment env = new Environment()) {
            env.custom("#757575", null, "#FFFFFF");
            NativeCodeBlock block = new NativeCodeBlock(env.ui, env.ui.text, 14, value -> fail("Must not copy"));
            env.root.addView(block);
            ReflectionHelpers.callInstanceMethod(block, "showInteractiveError", ReflectionHelpers.ClassParameter.from(String.class, "Local render failed"));
            frames(env.root);
            TextView error = text(block, "Local render failed"); assertNotNull(error);
            Object buffer = error.getText();
            for (String color : new String[] {"#757575", "#FFFFFF", "#000000"}) {
                NativeAppearanceSnapshot next = env.custom(color, null, "#FFFFFF");
                int background = background(error.getBackground(), 300, 400);
                assertEquals(next.palette.errorBg, background); assertEquals(next.palette.error, error.getCurrentTextColor());
                readable(error.getCurrentTextColor(), background); assertSame(buffer, error.getText());
            }
        }
    }
    @Test public void malformedHunkAddressesDoNotCrashOrHideLaterValidDiffRows() {
        try (Environment env = new Environment()) {
            for (String hunk : new String[] {"@@ -999999999999999999999 +1 @@", "@@ -1 +999999999999999999999 @@"}) {
                NativeUnifiedDiff diff = new NativeUnifiedDiff(env.ui, hunk + "\n-bad\n+bad\n@@ -2 +3 @@\n-old\n+new\n");
                env.root.addView(diff); frames(env.root);
                assertEquals(2, diff.rows.size()); assertEquals("old", diff.rows.get(0).text); assertEquals(2, diff.rows.get(0).old);
                assertEquals("new", diff.rows.get(1).text); assertEquals(3, diff.rows.get(1).next);
                assertTrue(diff.getContentDescription().toString().contains("+new")); env.root.removeView(diff);
            }
        }
    }
    @Test public void mermaidTransparentVectorKeepsItsOriginalThemeBackgroundAndPixelsDuringHostUpdates() throws Exception {
        try (Environment env = new Environment()) {
            for (boolean dark : new boolean[] {false, true}) {
                env.theme = dark ? "dark" : "light"; env.publish();
                String source = "graph TD; Original-->Vector";
                NativeMermaidCache.Image vector = NativeMermaidCache.decode("<svg xmlns='http://www.w3.org/2000/svg' width='100' height='80' viewBox='0 0 100 80'><rect x='10' y='10' width='20' height='20' fill='#FF1234'/></svg>");
                env.ui.mermaidCache.put(env.ui.mermaidCache.key(source, dark), vector);
                NativeMermaid diagram = new NativeMermaid(env.ui, (state, height) -> {}); env.root.addView(diagram, new LinearLayout.LayoutParams(-1, 240)); diagram.bind(source); frames(env.root);
                View image = diagram.getChildAt(0); int generation = ReflectionHelpers.getField(diagram, "generation");
                assertEquals(dark ? 0xff333333 : 0xffffffff, pixel(diagram, 1, 1)); paints(diagram, 0xffff1234);
                env.theme = dark ? "light" : "dark"; env.custom(dark ? "#FFFFFF" : "#000000", null, "#6080D0");
                diagram.bind(source);
                assertEquals(dark ? 0xff333333 : 0xffffffff, pixel(diagram, 1, 1)); paints(diagram, 0xffff1234);
                assertSame(image, diagram.getChildAt(0)); assertSame(vector, ReflectionHelpers.getField(diagram, "vector")); assertEquals(generation, (int) ReflectionHelpers.getField(diagram, "generation"));
                env.root.removeView(diagram);
            }
        }
    }
    @Test public void peopleSendInkUsesOnPrimaryAndKeepsDraftCompositionAndBusinessCallbacks() throws Exception {
        try (Environment env = new Environment()) {
            NativePeopleModel model = new NativePeopleModel();
            JSONArray profiles = new JSONArray("[{id:'peer',nickname:'Local fixture'}]"), online = new JSONArray("[{id:'peer',state:'online'}]");
            model.open("peer", profiles); model.draft("peer", "Unsubmitted draft"); List<String> actions = new ArrayList<>();
            NativePeoplePanel panel = new NativePeoplePanel(env.ui, model, id -> profiles.optJSONObject(0), null, value -> actions.add("resize"),
                    actions::add, value -> actions.add("draft"), () -> actions.add("send"), () -> actions.add("dismiss"), () -> actions.add("group"), () -> actions.add("invite"));
            env.root.addView(panel, new LinearLayout.LayoutParams(-1, 700)); panel.bind("fixture", online, true); frames(env.root);
            panel.editor.setSelection(1, 5); Editable buffer = panel.editor.getText(); Object composing = new Object(); buffer.setSpan(composing, 2, 6, Spanned.SPAN_COMPOSING | Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
            Object layout = panel.editor.getLayout(); View log = panel.log.getChildAt(0), arrow = panel.send.getChildAt(0), spinner = panel.send.getChildAt(1); int count = actions.size();
            for (String background : new String[] {"#FFFFFF", "#000000"}) {
                NativeAppearanceSnapshot next = env.custom(background, null, background.equals("#FFFFFF") ? "#000000" : "#FFFFFF");
                readable(next.palette.onPrimary, next.palette.primary); readable(next.palette.onPrimary, next.palette.primaryHover);
                paints(arrow, next.palette.onPrimary);
                assertEquals(next.palette.muted, panel.editor.getCurrentHintTextColor()); readable(panel.editor.getCurrentHintTextColor(), next.palette.input);
                assertSame(buffer, panel.editor.getText()); assertSame(layout, panel.editor.getLayout()); assertSame(log, panel.log.getChildAt(0));
                assertEquals(1, panel.editor.getSelectionStart()); assertEquals(5, panel.editor.getSelectionEnd()); assertEquals(2, buffer.getSpanStart(composing)); assertEquals(6, buffer.getSpanEnd(composing));
                assertEquals(count, actions.size()); assertTrue(model.sending.isEmpty()); assertEquals("Unsubmitted draft", model.draft("peer"));
            }
            NativePeopleModel.Send pending = model.begin("peer", "local-pending"); assertNotNull(pending);
            panel.bind("fixture", online, true); frames(env.root); count = actions.size();
            for (String background : new String[] {"#FFFFFF", "#000000"}) {
                NativeAppearanceSnapshot next = env.custom(background, null, background.equals("#FFFFFF") ? "#000000" : "#FFFFFF");
                assertEquals(View.VISIBLE, spinner.getVisibility()); paints(spinner, next.palette.onPrimary);
                assertSame(pending, model.sending.get("peer")); assertEquals(count, actions.size());
            }
        }
    }
    private static View plainView(View root) {
        if (root.getClass() == View.class && root.getBackground() != null) return root;
        if (root instanceof ViewGroup group) for (int i = 0; i < group.getChildCount(); i++) {
            View result = plainView(group.getChildAt(i)); if (result != null) return result;
        }
        return null;
    }
    private static int mixed(int base, int foreground, double amount) {
        int result = 0xff000000;
        for (int shift : new int[] {0, 8, 16}) result |= (int) Math.floor((base >> shift & 255) * (1 - amount) + (foreground >> shift & 255) * amount + .5) << shift;
        return result;
    }
    @Test public void peopleOwnAndSelectionMixEffectiveElevatedAndAccentWithoutReplacingMessagesOrSelection() throws Exception {
        try (Environment env = new Environment()) {
            JSONObject person = new JSONObject("{id:'peer',nickname:'Local fixture'}"); JSONArray profiles = new JSONArray().put(person);
            NativePeopleModel model = new NativePeopleModel(); model.open("peer", profiles);
            NativePeopleConversations conversations = new NativePeopleConversations(env.ui, id -> fail("Palette must not select"), () -> fail("Palette must not create groups"));
            conversations.bind("fixture", model, new JSONArray(), true, id -> person); env.root.addView(conversations, new LinearLayout.LayoutParams(-1, 260));
            NativePeopleMessage message = new NativePeopleMessage(env.ui, new JSONObject("{text:'Original 日本語 selected',sent_at:1000}"), person, true); env.root.addView(message); frames(env.root);
            View selected = null;
            for (int i = 0; i < conversations.items.getChildCount(); i++) if ("peer".equals(conversations.items.getChildAt(i).getTag())) selected = conversations.items.getChildAt(i);
            assertNotNull(selected); TextView name = text(selected, "Local fixture"); assertNotNull(name);
            View dot = plainView(selected); assertNotNull(dot);
            Spannable buffer = (Spannable) message.text.getText(); Selection.setSelection(buffer, 1, 5); Object layout = message.text.getLayout();
            for (boolean dark : new boolean[] {false, true}) for (String color : new String[] {"#FFFFFF", "#000000"}) {
                env.theme = dark ? "dark" : "light"; NativeAppearanceSnapshot next = env.custom(color, null, color.equals("#FFFFFF") ? "#000000" : "#FFFFFF");
                int own = mixed(next.palette.elevated, next.palette.primary, .11), selection = mixed(next.palette.elevated, next.palette.primary, .09);
                assertEquals(own, pixel(message.bubble, message.bubble.getWidth() / 2, 2));
                assertEquals(selection, pixel(selected, selected.getWidth() / 2, 2));
                assertEquals(next.palette.subtle, pixel(dot, dot.getWidth() / 2, dot.getHeight() / 2)); readable(next.palette.subtle, next.palette.sidebar);
                NativePeoplePalette derived = new NativePeoplePalette(next.palette);
                assertEquals(46, android.graphics.Color.alpha(derived.border)); assertEquals(next.palette.primary & 0xffffff, derived.border & 0xffffff);
                readable(message.text.getCurrentTextColor(), own); readable(name.getCurrentTextColor(), selection);
                assertSame(buffer, message.text.getText()); assertSame(layout, message.text.getLayout()); assertEquals(1, message.text.getSelectionStart()); assertEquals(5, message.text.getSelectionEnd());
                assertTrue(selected.isSelected()); assertEquals("peer", model.active); assertTrue(model.messages.isEmpty());
            }
            // 有效中灰色的对比度余量很小，装饰混色必须让位于文字可读性。
            for (boolean dark : new boolean[] {false, true}) {
                env.theme = dark ? "dark" : "light";
                NativeAppearanceSnapshot next = env.custom("#757575", null, "#FFFFFF");
                int rawOwn = mixed(next.palette.elevated, next.palette.primary, .11);
                assertTrue(NativePaletteColor.contrastRatio(hex(next.palette.text), hex(rawOwn)) < 4.5);
                readable(message.text.getCurrentTextColor(), pixel(message.bubble, message.bubble.getWidth() / 2, 2));
                readable(name.getCurrentTextColor(), pixel(selected, selected.getWidth() / 2, 2));
                assertSame(buffer, message.text.getText()); assertSame(layout, message.text.getLayout());
                assertTrue(selected.isSelected()); assertEquals("peer", model.active);
                env.update("accessibility", new JSONObject().put("contrast", "more"));
                next = env.custom("#FFFFFF", null, "#FFFFFF");
                assertTrue(NativePaletteColor.contrastRatio(hex(message.text.getCurrentTextColor()), hex(pixel(message.bubble, message.bubble.getWidth() / 2, 2))) >= 7);
                assertTrue(NativePaletteColor.contrastRatio(hex(name.getCurrentTextColor()), hex(pixel(selected, selected.getWidth() / 2, 2))) >= 7);
                env.update("accessibility", new JSONObject().put("contrast", "system"));
            }
        }
    }
    private static void snapshot(View view, String name) throws Exception {
        java.io.File directory = new java.io.File(new java.io.File(System.getProperty("spool.ui.artifacts")).getParentFile(), "appearance-p4/derived-android");
        assertTrue(directory.isDirectory() || directory.mkdirs());
        Bitmap image = Bitmap.createBitmap(view.getWidth(), view.getHeight(), Bitmap.Config.ARGB_8888);
        try (var output = new java.io.FileOutputStream(new java.io.File(directory, name + ".png"))) {
            view.draw(new Canvas(image)); assertTrue(image.compress(Bitmap.CompressFormat.PNG, 100, output));
        } finally { image.recycle(); }
    }
    @Test public void iuiStateSoftPairsPreserveNeutralRolesAndMeetActualBackgroundTargetsWithoutAccentRecoloring() throws Exception {
        try (Environment env = new Environment()) {
            NativeIUIRenderer renderer = new NativeIUIRenderer(env.ui, (handler, args) -> { fail("Palette must not dispatch"); return -1; });
            try {
                env.root.addView(renderer);
                JSONObject tree = new JSONObject("{type:'Card',props:{tone:'warning',title:'State card',subtitle:'Muted caption'},children:[{type:'Badge',props:{tone:'info'},children:['Information']},{type:'Badge',props:{tone:'success'},children:['Success']},{type:'Badge',props:{tone:'warning'},children:['Warning']},{type:'Badge',props:{tone:'danger'},children:['Danger']},{type:'Stat',props:{label:'Stable value',value:'128',tone:'success'}}]}");
                assertTrue(renderer.handle(new JSONObject().put("type", "render").put("runtimeEpoch", 1).put("stateVersion", 1).put("tree", tree))); frames(env.root);
                View card = renderer.getChildAt(0); TextView title = text(renderer, "State card"), caption = text(renderer, "Muted caption");
                TextView[] badges = {text(renderer, "Information"), text(renderer, "Success"), text(renderer, "Warning"), text(renderer, "Danger")};
                Object titleLayout = title.getLayout(), captionLayout = caption.getLayout();
                for (boolean dark : new boolean[] {false, true}) for (String contrast : new String[] {"system", "more"}) for (String color : new String[] {"#FFFFFF", "#000000"}) {
                    env.theme = dark ? "dark" : "light";
                    env.update("accessibility", new JSONObject().put("contrast", contrast)); NativeAppearanceSnapshot next = env.custom(color, null, "#A050D0");
                    double target = contrast.equals("more") ? 7 : 4.5;
                    assertEquals(next.palette.text, title.getCurrentTextColor()); assertEquals(next.palette.muted, caption.getCurrentTextColor());
                    int[] backdrop = {background(card.getBackground(), 300, 6), background(card.getBackground(), 300, 400)};
                    for (int surface : backdrop) {
                        assertTrue(NativePaletteColor.contrastRatio(hex(title.getCurrentTextColor()), hex(surface)) >= target);
                        assertTrue(NativePaletteColor.contrastRatio(hex(caption.getCurrentTextColor()), hex(surface)) >= target);
                    }
                    int[] stateColors = new int[badges.length], soft = new int[badges.length];
                    for (int i = 0; i < badges.length; i++) {
                        TextView badge = badges[i]; stateColors[i] = badge.getCurrentTextColor(); soft[i] = background(badge.getBackground(), 300, 400);
                        assertEquals(255, android.graphics.Color.alpha(soft[i]));
                        assertTrue(NativePaletteColor.contrastRatio(hex(stateColors[i]), hex(soft[i])) >= target);
                        assertTrue(NativePaletteColor.contrastRatio(hex(next.palette.text), hex(soft[i])) >= target);
                        assertTrue(NativePaletteColor.contrastRatio(hex(next.palette.muted), hex(soft[i])) >= target);
                        for (int surface : new int[] {next.palette.surface, next.palette.elevated, next.palette.input})
                            assertTrue(NativePaletteColor.contrastRatio(hex(stateColors[i]), hex(surface)) >= target);
                    }
                    for (int ink : stateColors) for (int surface : soft) assertTrue(NativePaletteColor.contrastRatio(hex(ink), hex(surface)) >= target);
                    int[] seeds = dark ? new int[] {0xff60a5fa, 0xff4ade80, 0xfffbbf24, 0xfffda4af} : new int[] {0xff1d4ed8, 0xff11652d, 0xff92400e, 0xffb91c1c};
                    boolean sharedStep = false;
                    for (double amount : new double[] {1, .5, 0}) {
                        boolean matches = true;
                        for (int i = 0; i < soft.length; i++) matches &= soft[i] == mixed(next.palette.elevated, seeds[i], (dark ? .12 : .08) * amount);
                        sharedStep |= matches;
                    }
                    assertTrue("四状态共用跨端约定的三档装饰浅底", sharedStep);
                    env.custom(color, null, "#E0B030");
                    for (int i = 0; i < badges.length; i++) { assertEquals(stateColors[i], badges[i].getCurrentTextColor()); assertEquals(soft[i], background(badges[i].getBackground(), 300, 400)); }
                    assertSame(card, renderer.getChildAt(0)); assertSame(titleLayout, title.getLayout()); assertSame(captionLayout, caption.getLayout());
                    View stat = (View) text(renderer, "128").getParent(); assertEquals(env.appearance.snapshot().palette.surface, background(stat.getBackground(), 300, 400));
                }
                frames(env.root); snapshot(renderer, "iui-state");
            } finally { renderer.close(); }
        }
    }
    @Test public void chartCanvasSeparatorsMatchTheirSurfaceAndSelectionKeepsSeriesSlotsAndNodes() throws Exception {
        try (Environment env = new Environment()) {
            NativeIUICharts chart = new NativeIUICharts(env.ui, "PieChart");
            try {
                chart.bind(new JSONObject("{title:'Stable categories',data:[{label:'A',value:2},{label:'B',value:2}]}")); env.root.addView(chart); frames(env.root);
                View plot = ReflectionHelpers.getField(chart, "plot"); LinearLayout values = ReflectionHelpers.getField(chart, "values");
                TextView selected = (TextView) values.getChildAt(1); Drawable swatch = selected.getCompoundDrawablesRelative()[0];
                assertEquals(NativeIUIChartPalette.color(false, 1), background(swatch, 300, 400));
                Object layout = selected.getLayout();
                for (boolean dark : new boolean[] {false, true}) for (String contrast : new String[] {"system", "more"}) for (String color : new String[] {"#FFFFFF", "#000000"}) {
                    env.theme = dark ? "dark" : "light"; env.update("accessibility", new JSONObject().put("contrast", contrast));
                    NativeAppearanceSnapshot next = env.custom(color, null, "#A050D0");
                    int series = NativeIUIChartPalette.color(dark, 1);
                    assertEquals(next.palette.text, pixel(plot, plot.getWidth() / 2, plot.getHeight() / 2 - 60));
                    assertEquals(next.palette.surface, pixel(plot, plot.getWidth() / 2 + 2, plot.getHeight() / 2 - 60)); readable(next.palette.text, next.palette.surface);
                    assertEquals(next.palette.selected, background(selected.getBackground(), 300, 400)); readable(selected.getCurrentTextColor(), next.palette.selected);
                    assertEquals(series, background(swatch, 300, 400)); assertSame(swatch, selected.getCompoundDrawablesRelative()[0]); assertSame(selected, values.getChildAt(1)); assertSame(layout, selected.getLayout());
                    assertEquals("B · 2 · 50%", selected.getText().toString());
                }
                snapshot(chart, "iui-canvas");
            } finally { chart.close(); }
        }
    }
    @Test public void chartEqualSurfaceKeepsReadableSectorAndSwatchOutlinesWithoutChangingSeriesOrAccessibility() throws Exception {
        try (Environment env = new Environment()) {
            NativeIUICharts chart = new NativeIUICharts(env.ui, "PieChart");
            try {
                chart.bind(new JSONObject("{title:'Equal surface categories',data:[{label:'A',value:1},{label:'B',value:1},{label:'C',value:2}]}")); env.root.addView(chart); frames(env.root);
                View plot = ReflectionHelpers.getField(chart, "plot"); LinearLayout values = ReflectionHelpers.getField(chart, "values");
                TextView selected = (TextView) values.getChildAt(2); Drawable swatch = selected.getCompoundDrawablesRelative()[0]; Object layout = selected.getLayout();
                Rect bounds = new Rect(0, 0, plot.getWidth(), plot.getHeight()); chart.offsetDescendantRectToMyCoords(plot, bounds);
                int cx = bounds.centerX(), cy = bounds.centerY();
                // 等色绿底只用可保存的普通对比；增强对比的黑白底矩阵由相邻测试覆盖。
                for (boolean dark : new boolean[] {false, true}) {
                    env.theme = dark ? "dark" : "light";
                    int series = NativeIUIChartPalette.color(dark, 2); NativeAppearanceSnapshot next = env.custom(hex(series), null, "#A050D0");
                    if (!dark) assertEquals(0xff00b894, next.palette.surface);
                    assertEquals(series, next.palette.surface); readable(next.palette.text, next.palette.surface);
                    assertEquals(series, pixel(chart, cx - 40, cy));
                    assertEquals(next.palette.text, pixel(chart, cx - 78, cy));
                    assertEquals(next.palette.text, pixel(chart, cx, cy + 40));
                    Bitmap image = Bitmap.createBitmap(swatch.getBounds().width(), swatch.getBounds().height(), Bitmap.Config.ARGB_8888);
                    try {
                        swatch.draw(new Canvas(image)); assertEquals(series, image.getPixel(6, 6)); assertEquals(next.palette.text, image.getPixel(0, 6));
                    } finally { image.recycle(); }
                    assertSame(selected, values.getChildAt(2)); assertSame(swatch, selected.getCompoundDrawablesRelative()[0]); assertSame(layout, selected.getLayout());
                    assertEquals("C · 2 · 50%", selected.getText().toString()); assertEquals(selected.getText().toString(), selected.getContentDescription().toString());
                    assertTrue(selected.isSelected()); assertTrue(selected.createAccessibilityNodeInfo().isSelected()); assertEquals(3, values.getChildCount());
                    if (!dark) snapshot(chart, "iui-canvas-equal-surface");
                }
                chart.bind(new JSONObject("{title:'Equal surface categories',data:[{label:'C',value:2}]}")); frames(env.root);
                bounds.set(0, 0, plot.getWidth(), plot.getHeight()); chart.offsetDescendantRectToMyCoords(plot, bounds); cx = bounds.centerX(); cy = bounds.centerY();
                assertSame(selected, values.getChildAt(0)); assertEquals("C · 2 · 100%", selected.getContentDescription().toString());
                assertEquals(NativeIUIChartPalette.color(true, 2), pixel(chart, cx, cy));
                assertEquals(env.appearance.snapshot().palette.text, pixel(chart, cx - 78, cy));
            } finally { chart.close(); }
        }
    }
    @Test public void iuiNeutralCanvasAndInputFollowCustomPaletteWithoutReplayingEventsOrRebuildingTheTree() throws Exception {
        try (Environment env = new Environment()) {
            List<String> events = new ArrayList<>(); NativeIUIRenderer renderer = new NativeIUIRenderer(env.ui, (handler, args) -> { events.add(handler); return events.size(); });
            try {
                env.root.addView(renderer);
                JSONObject tree = new JSONObject("{type:'Stack',children:[{type:'Checkbox',props:{label:'Checked',checked:true,onChange:{__iui_handler__:'check'}}},{type:'Input',props:{label:'Draft',value:'Original',onChange:{__iui_handler__:'input'}}}]}");
                assertTrue(renderer.handle(new JSONObject().put("type", "render").put("runtimeEpoch", 1).put("stateVersion", 1).put("tree", tree))); frames(env.root);
                EditText input = first(renderer, EditText.class); assertNotNull(input); input.setSelection(1, 4);
                Editable buffer = input.getText(); Object composing = new Object(); buffer.setSpan(composing, 1, 3, Spanned.SPAN_COMPOSING | Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
                Object layout = input.getLayout(), node = renderer.getChildAt(0); TextView choice = text(renderer, "Checked"); assertNotNull(choice);
                for (String background : new String[] {"#FFFFFF", "#000000"}) {
                    NativeAppearanceSnapshot next = env.custom(background, null, background.equals("#FFFFFF") ? "#000000" : "#FFFFFF");
                    paints(choice, next.palette.onPrimary); paints(choice, next.palette.primary);
                    readable(next.palette.onPrimary, next.palette.primary); readable(input.getCurrentTextColor(), next.palette.input);
                    assertSame(node, renderer.getChildAt(0)); assertSame(buffer, input.getText()); assertSame(layout, input.getLayout());
                    assertEquals(1, input.getSelectionStart()); assertEquals(4, input.getSelectionEnd()); assertEquals(1, buffer.getSpanStart(composing)); assertEquals(3, buffer.getSpanEnd(composing)); assertTrue(events.isEmpty());
                }
            } finally { renderer.close(); }
        }
    }
}
