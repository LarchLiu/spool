package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.content.res.Configuration;
import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.Rect;
import android.os.Build;
import android.os.Looper;
import android.text.Editable;
import android.text.Layout;
import android.text.Selection;
import android.text.Spannable;
import android.util.TypedValue;
import android.view.View;
import android.view.ViewGroup;
import android.view.inputmethod.BaseInputConnection;
import android.widget.Button;
import android.widget.HorizontalScrollView;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.io.File;
import java.nio.file.Files;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.Shadows;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;

/** P4 exit pressure matrix. Native graphics is not an OEM device, real IME or nonlinear-font acceptance. */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, qualifiers = "w320dp-h800dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeP4ExitMatrixTest {
    private static final String[] MODES = {"small", "normal", "large"};
    private static final String[] LOCALES = {"en", "zh-CN", "ja"};
    private static final String[] LABELS = {
            "Requirements with a long accessible name I/l/1 Ágjpqy",
            "需求与执行记录的完整可访问长名称，中文标点。",
            "要件と実行履歴の完全なアクセシブルな長い名前。"};
    private static final String DRAFT = "Draft 中文、日本語 Ágjpqy I/l/1\n".repeat(18);

    private static final class Environment implements AutoCloseable {
        final ActivityController<Activity> controller;
        final Configuration original;
        final NativeTypographyRuntime typography = new NativeTypographyRuntime();
        final NativeAppearanceRuntime appearance = new NativeAppearanceRuntime(typography);
        final NativeAppearancePreferences preferences;
        final NativeUi ui;
        final LinearLayout root;
        final NativeChatPresentation chat;
        android.widget.ScrollView viewport;
        String mode = "normal", theme = "light", locale;
        int width = 320, actions;
        Environment(float scale, String locale) throws Exception { this(scale, locale, 320); }
        Environment(float scale, String locale, int width) throws Exception {
            this.locale = locale; this.width = width;
            org.robolectric.RuntimeEnvironment.setQualifiers("w" + width + "dp-h800dp-mdpi");
            controller = Robolectric.buildActivity(Activity.class).setup().visible();
            original = new Configuration(controller.get().getResources().getConfiguration());
            Configuration config = new Configuration(original); config.fontScale = scale;
            controller.get().getResources().updateConfiguration(config, controller.get().getResources().getDisplayMetrics());
            Map<String, String> saved = new HashMap<>();
            preferences = new NativeAppearancePreferences(new NativeAppearancePreferences.Storage() {
                public String read(String group) { return saved.get(group); }
                public boolean save(String group, String value) { saved.put(group, value); return true; }
            });
            preferences.update("layout", json("density", "compact"));
            preferences.update("reading", json("reading_width", "narrow"));
            preferences.update("accessibility", json("motion", "reduce"));
            ui = new NativeUi(controller.get(), false, locale); ui.appearanceRuntime = appearance;
            root = ui.column(); root.setFocusableInTouchMode(true); refresh();
            chat = new NativeChatPresentation(root, ui, typography, appearance);
            controller.get().setContentView(root);
        }
        NativeAppearanceSnapshot refresh() {
            NativeAppearanceSnapshot next = appearance.refresh(theme, new NativeTypographyPreferences.Snapshot(mode, 0), preferences.snapshot(),
                    NativeAppearanceSystem.Signals.defaults(), root.getResources().getConfiguration(), root.getResources().getDisplayMetrics(), width, locale);
            ui.refreshPresentation(next, locale); root.setBackgroundColor(next.palette.surface); return next;
        }
        void readingViewport() {
            ((ViewGroup) root.getParent()).removeView(root);
            viewport = new android.widget.ScrollView(controller.get());
            viewport.addView(root, new android.widget.ScrollView.LayoutParams(-1, -2)); controller.get().setContentView(viewport);
        }
        void show(View target) {
            for (int frame = 0; frame < 2; frame++) {
                int top = 0; for (View at = target; at != root; at = (View) at.getParent()) top += at.getTop();
                viewport.scrollTo(0, top); frames();
            }
            assertTrue("The production lazy binding must actually enter the viewport", target.getGlobalVisibleRect(new Rect()));
        }
        void frames() {
            for (int frame = 0; frame < 3; frame++) {
                if (viewport == null) {
                    root.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
                    root.layout(0, 0, width, root.getMeasuredHeight());
                } else {
                    viewport.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
                    viewport.layout(0, 0, width, 800);
                }
                root.getViewTreeObserver().dispatchOnPreDraw(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            }
        }
        public void close() {
            chat.close(); ui.intelligentUI.reset();
            controller.get().getResources().updateConfiguration(original, controller.get().getResources().getDisplayMetrics());
            controller.close();
        }
    }
    private static JSONObject json(Object... pairs) throws Exception {
        JSONObject value = new JSONObject(); for (int i = 0; i < pairs.length; i += 2) value.put((String) pairs[i], pairs[i + 1]); return value;
    }
    private static JSONObject node(String type, JSONObject props, Object... children) throws Exception {
        JSONArray values = new JSONArray(); for (Object child : children) values.put(child);
        return json("type", type, "props", props, "children", values);
    }
    private static <T extends View> List<T> views(View root, Class<T> type) {
        List<T> found = new ArrayList<>(); if (type.isInstance(root)) found.add(type.cast(root));
        if (root instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) found.addAll(views(((ViewGroup) root).getChildAt(i), type));
        return found;
    }
    private static TextView text(View root, String value) {
        for (TextView view : views(root, TextView.class)) if (view.getVisibility() == View.VISIBLE && value.contentEquals(view.getText())) return view;
        throw new AssertionError("Missing " + value);
    }
    private static String hex(int color) { return String.format(Locale.ROOT, "#%06X", color & 0xffffff); }
    private static void contrast(int ink, int background, double target) {
        assertTrue(hex(ink) + " on " + hex(background) + " target " + target,
                NativePaletteColor.contrastRatio(hex(ink), hex(background)) + 1e-9 >= target);
    }
    private static void completeLines(TextView view) {
        if (view.getVisibility() != View.VISIBLE) return;
        Layout layout = view.getLayout(); assertNotNull(view.getText().toString(), layout);
        assertTrue("Text has usable width", view.getWidth() > view.getCompoundPaddingLeft() + view.getCompoundPaddingRight());
        assertTrue("Complete final line: " + view.getText(), layout.getHeight() <= view.getHeight() - view.getCompoundPaddingTop() - view.getCompoundPaddingBottom() + 1);
        Paint.FontMetrics metrics = view.getPaint().getFontMetrics();
        for (int i = 0; i < layout.getLineCount(); i++) {
            assertTrue("Upper glyph extent " + view.getText(), layout.getLineBaseline(i) + metrics.ascent >= layout.getLineTop(i) - 1);
            assertTrue("Lower glyph extent " + view.getText(), layout.getLineBaseline(i) + metrics.descent <= layout.getLineBottom(i) + 1);
        }
    }
    private static File artifact(String name) throws Exception {
        String directory = System.getenv("SPOOL_P4_EXIT_ARTIFACTS");
        if (directory == null) {
            String standard = System.getProperty("spool.ui.artifacts"); assertNotNull("Gradle must select a retained artifact directory", standard);
            directory = new File(standard, "p4-exit").getPath();
        }
        File output = new File(directory, name + "-api" + Build.VERSION.SDK_INT);
        assertTrue(output.getParentFile().isDirectory() || output.getParentFile().mkdirs()); return output;
    }
    private static void report(String name, JSONArray rows) throws Exception {
        Files.writeString(new File(artifact(name).getPath() + ".json").toPath(), json("api", Build.VERSION.SDK_INT,
                "environment", "Robolectric native graphics; synthetic fontScale, not OEM/nonlinear fonts/real IME", "rows", rows).toString(2));
    }
    private static void screenshot(View view, String name) throws Exception {
        Bitmap image = Bitmap.createBitmap(view.getWidth(), Math.min(1200, view.getHeight()), Bitmap.Config.ARGB_8888);
        try {
            view.draw(new Canvas(image));
            try (var stream = Files.newOutputStream(new File(artifact(name).getPath() + ".png").toPath())) { image.compress(Bitmap.CompressFormat.PNG, 100, stream); }
        } finally { image.recycle(); }
    }

    @Test public void threeAppSizesWithDefaultAndLargeSystemTextKeepTrilingualReadingInputAndTabsUsable() throws Exception {
        JSONArray rows = new JSONArray();
        for (float scale : new float[] {1, 2}) for (int language = 0; language < LOCALES.length; language++) for (int width : new int[] {320, 768}) {
            try (Environment env = new Environment(scale, LOCALES[language], width)) {
                env.readingViewport();
                assertEquals(scale, env.root.getResources().getConfiguration().fontScale, .001f);
                String paragraph = LABELS[language] + " [link](https://example.invalid/) " + LABELS[language];
                String source = ""; for (int level = 1; level <= 6; level++) source += "#".repeat(level) + " " + LABELS[language] + "\n\n";
                source += paragraph + "\n\n" + paragraph;
                LinearLayout markdown = NativeMarkdown.chatAssistantMessage(env.ui, source, ignored -> env.actions++);
                NativeAutosizeInput input = new NativeAutosizeInput(env.ui, "Draft", 16, 1.65f, 6);
                env.chat.text(input, "text.input", false); input.setPadding(8, 8, 8, 8); input.setText(DRAFT);
                NativeTabs tabs = new NativeTabs(env.ui, "Views", NativeTabs.Size.COMPACT);
                tabs.addTab("first", LABELS[language], () -> { env.actions++; tabs.select("first"); });
                tabs.addTab("second", "Second " + LABELS[language], () -> { env.actions++; tabs.select("second"); }); tabs.select("first");
                env.root.addView(tabs); env.root.addView(input); env.root.addView(markdown); env.frames();
                input.requestFocus(); input.setSelection(2, 7); Editable buffer = input.getText();
                var connection = input.onCreateInputConnection(new android.view.inputmethod.EditorInfo());
                assertNotNull(connection); assertTrue(connection.setComposingRegion(3, 6));
                List<TextView> originals = views(env.root, TextView.class);
                List<TextView> readingLabels = views(markdown, TextView.class); assertEquals(8, readingLabels.size());
                TextView body = readingLabels.get(6); Spannable bodyBuffer = (Spannable) body.getText(); Selection.setSelection(bodyBuffer, 1, 5);
                for (String theme : new String[] {"light", "dark"}) for (boolean more : new boolean[] {false, true}) for (String mode : MODES) {
                    env.preferences.update("accessibility", json("contrast", more ? "more" : "system"));
                    env.theme = theme; env.mode = mode; NativeAppearanceSnapshot snapshot = env.refresh(); env.frames(); env.show(input);
                    assertEquals(more, snapshot.moreContrast);
                    assertEquals("The Activity must really have the requested viewport", width, env.root.getWidth());
                    assertEquals(originals, views(env.root, TextView.class)); assertSame(buffer, input.getText()); assertSame(bodyBuffer, body.getText());
                    assertEquals(2, input.getSelectionStart()); assertEquals(7, input.getSelectionEnd()); assertTrue(input.hasFocus());
                    assertEquals(3, BaseInputConnection.getComposingSpanStart(buffer)); assertEquals(6, BaseInputConnection.getComposingSpanEnd(buffer));
                    assertEquals(1, body.getSelectionStart()); assertEquals(5, body.getSelectionEnd()); assertEquals(0, env.actions);
                    for (int index = 0; index < readingLabels.size(); index++) {
                        TextView label = readingLabels.get(index); env.show(label); completeLines(label);
                        String role = index < 6 ? NativeTypography.headingRole(index + 1) : "text.body";
                        float expected = TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_SP, NativeTypography.resolve(role, mode).fontSizeSp, label.getResources().getDisplayMetrics());
                        assertEquals("Visible " + role + " must consume " + mode, expected, label.getTextSize(), .02f);
                    }
                    assertEquals("narrow", snapshot.preferences.value("reading", "reading_width"));
                    assertEquals("旧窄宽度不能限制聊天正文列", markdown.getWidth(), body.getWidth());
                    assertEquals(body.getTextSize() * 1.75f, ((NativeTextView) body).lineBox, .02f);
                    env.show(tabs);
                    for (String key : new String[] {"first", "second"}) {
                        Button tab = tabs.button(key); completeLines(tab); assertEquals(key.equals("first"), tab.isSelected());
                        assertTrue("Full long name remains accessible", tab.getContentDescription().toString().contains(LABELS[language]));
                        assertTrue("Small size never shrinks tab target", tab.getHeight() >= 32);
                    }
                    env.show(input);
                    float editorSp = width == 320 ? mode.equals("large") ? 18 : 16 : NativeTypography.resolve("text.input", mode).fontSizeSp;
                    assertEquals("Editor mode=" + mode + " viewport=" + env.chat.viewportWidth() + " actualWidth=" + input.getWidth(), TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_SP, editorSp, input.getResources().getDisplayMetrics()), input.getTextSize(), .02f);
                    assertTrue("Long draft stays bounded", input.getHeight() < input.getLayout().getHeight());
                    input.scrollTo(0, input.getLayout().getHeight()); assertTrue("Clipped draft can be recovered by scrolling", input.getScrollY() > 0);
                    input.scrollTo(0, 0); assertEquals(DRAFT, buffer.toString());
                    contrast(body.getCurrentTextColor(), snapshot.palette.surface, more ? 7 : 4.5);
                    rows.put(json("fontScale", scale, "locale", env.locale, "width", width, "theme", theme, "moreContrast", more, "mode", mode,
                            "bodySp", NativeTypography.resolve("text.body", mode).fontSizeSp, "inputSp", editorSp,
                            "bodyPx", body.getTextSize(), "inputPx", input.getTextSize(), "tabHeight", tabs.button("first").getHeight(), "bodyLines", body.getLineCount()));
                    if (scale == 2 && language == 1 && theme.equals("dark") && mode.equals("large")) screenshot(env.root, "large-layout-" + width);
                }
            }
        }
        assertEquals(144, rows.length()); report("layout-matrix", rows);
    }

    private static final class TextCanvas extends Canvas {
        final List<Float> sizes = new ArrayList<>(); final List<String> values = new ArrayList<>();
        final List<Rect> bounds = new ArrayList<>();
        TextCanvas(Bitmap image) { super(image); }
        @Override public void drawText(String value, float x, float y, Paint paint) {
            Rect ink = new Rect(); paint.getTextBounds(value, 0, value.length(), ink);
            float shift = paint.getTextAlign() == Paint.Align.RIGHT ? -paint.measureText(value) : paint.getTextAlign() == Paint.Align.CENTER ? -paint.measureText(value) / 2 : 0;
            ink.offset(Math.round(x + shift), Math.round(y)); sizes.add(paint.getTextSize()); values.add(value); bounds.add(ink); super.drawText(value, x, y, paint);
        }
    }
    @Test public void largeSystemCanvasAndIuiInputsRemeasureAtNarrowAndWideWidthsWithoutReplacingControls() throws Exception {
        JSONArray rows = new JSONArray();
        for (float scale : new float[] {1, 2}) for (int width : new int[] {320, 768}) try (Environment env = new Environment(scale, "ja", width)) {
            NativeIUIRenderer renderer = new NativeIUIRenderer(env.ui, (handler, args) -> ++env.actions);
            try {
                env.root.addView(renderer);
                JSONObject chart = node("BarChart", json("title", "比較", "data", new JSONArray().put(json("label", "一", "value", -.0000002)).put(json("label", "二", "value", .0000004))));
                JSONObject tree = node("Stack", new JSONObject(), node("Textarea", json("label", "入力 中文 Ágjpqy", "value", DRAFT, "rows", 6, "onChange", json("__iui_handler__", "draft"))),
                        node("Segmented", json("label", "選択", "value", "一", "options", new JSONArray().put("一").put(LABELS[2]), "onChange", json("__iui_handler__", "choice"))), chart);
                assertTrue(renderer.handle(json("type", "render", "runtimeEpoch", 1, "stateVersion", 1, "tree", tree))); env.frames();
                NativeIUIInput input = views(renderer, NativeIUIInput.class).get(0); Editable buffer = input.getText(); input.requestFocus(); input.setSelection(1, 6);
                var connection = input.onCreateInputConnection(new android.view.inputmethod.EditorInfo()); assertNotNull(connection); assertTrue(connection.setComposingRegion(2, 5));
                List<TextView> originals = views(renderer, TextView.class); View plot = views(renderer, HorizontalScrollView.class).get(0).getChildAt(0);
                for (String mode : MODES) {
                    env.mode = mode; env.refresh(); env.frames();
                    assertEquals(width, env.root.getWidth());
                    assertEquals(originals, views(renderer, TextView.class)); assertSame(buffer, input.getText()); assertTrue(input.hasFocus());
                    assertEquals(1, input.getSelectionStart()); assertEquals(6, input.getSelectionEnd());
                    assertEquals(2, BaseInputConnection.getComposingSpanStart(buffer)); assertEquals(5, BaseInputConnection.getComposingSpanEnd(buffer));
                    assertEquals(0, env.actions); assertTrue(input.getHeight() < input.getLayout().getHeight());
                    input.scrollTo(0, input.getLayout().getHeight()); assertTrue(input.getScrollY() > 0); input.scrollTo(0, 0);
                    for (TextView label : originals) if (!(label instanceof NativeIUIInput)) completeLines(label);
                    Bitmap image = Bitmap.createBitmap(plot.getWidth(), plot.getHeight(), Bitmap.Config.ARGB_8888);
                    try {
                        TextCanvas canvas = new TextCanvas(image); plot.draw(canvas); assertEquals(7, canvas.sizes.size());
                        float expected = TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_SP, NativeTypography.resolve("text.secondary", mode).fontSizeSp, plot.getResources().getDisplayMetrics());
                        for (int i = 0; i < canvas.sizes.size(); i++) {
                            assertEquals(expected, canvas.sizes.get(i), .02f); Rect ink = canvas.bounds.get(i);
                            assertTrue(canvas.values.get(i) + " has complete Canvas ink " + ink + " in " + plot.getWidth() + "x" + plot.getHeight(),
                                    ink.left >= 0 && ink.top >= 0 && ink.right <= plot.getWidth() && ink.bottom <= plot.getHeight());
                        }
                        rows.put(json("fontScale", scale, "width", width, "mode", mode, "plotWidth", plot.getWidth(), "plotHeight", plot.getHeight(), "canvasPx", expected));
                    } finally { image.recycle(); }
                }
                env.root.removeView(renderer); env.mode = "small"; env.refresh(); env.root.addView(renderer); env.frames();
                assertSame(input, views(renderer, NativeIUIInput.class).get(0)); assertSame(buffer, input.getText()); assertEquals(DRAFT, buffer.toString()); assertEquals(0, env.actions);
                screenshot(env.root, "iui-canvas-" + width + "-scale-" + scale);
            } finally { renderer.close(); }
        }
        assertEquals(12, rows.length()); report("iui-canvas-matrix", rows);
    }

    private static int backgroundPixel(View view, int x, int y) {
        Bitmap image = Bitmap.createBitmap(view.getWidth(), view.getHeight(), Bitmap.Config.ARGB_8888);
        try { view.getBackground().setBounds(0, 0, view.getWidth(), view.getHeight()); view.getBackground().draw(new Canvas(image)); return image.getPixel(x, y); }
        finally { image.recycle(); }
    }
    private static void focusedAndPressed(View view, int fill, int pressed, int hovered, int focus, int outside) {
        // 框架为隔离着色，可能在首次绘制前对容器调用 mutate。
        view.setBackground(view.getBackground().mutate());
        view.setFocusableInTouchMode(true); assertTrue(view.requestFocus()); view.setPressed(false); view.refreshDrawableState();
        assertEquals("Focused control paints the calibrated focus border", focus, backgroundPixel(view, view.getWidth() / 2, 0));
        contrast(focus, outside, 3);
        assertTrue("Focus must also differ from the unfocused pixels on filled controls",
                Math.max(NativePaletteColor.contrastRatio(hex(focus), hex(fill)),
                        NativePaletteColor.contrastRatio(hex(backgroundPixel(view, view.getWidth() / 2, 2)), hex(fill))) >= 3);
        view.setPressed(true); view.refreshDrawableState();
        assertEquals("Focused+pressed keeps the pressed fill", pressed, backgroundPixel(view, view.getWidth() / 2, view.getHeight() / 2));
        assertEquals("Focused+pressed keeps visible focus", focus, backgroundPixel(view, view.getWidth() / 2, 0));
        view.setPressed(false); view.setHovered(true); view.refreshDrawableState();
        assertEquals("Focused+hovered keeps the hover fill", hovered, backgroundPixel(view, view.getWidth() / 2, view.getHeight() / 2));
        assertEquals(focus, backgroundPixel(view, view.getWidth() / 2, 0));
        view.setHovered(false); view.clearFocus(); view.refreshDrawableState();
        assertEquals(fill, backgroundPixel(view, view.getWidth() / 2, view.getHeight() / 2));
    }
    @Test public void nativeControlsAndTabsPaintKeyboardFocusPressedAndSelectedStatesOnEveryResolvedTheme() throws Exception {
        JSONArray rows = new JSONArray();
        try (Environment env = new Environment(1, "en"); NativeDomainPresentation domain = new NativeDomainPresentation(env.ui, env.root)) {
            Button action = domain.button("Apply", false, () -> env.actions++); Button primary = domain.button("Save", true, () -> env.actions++);
            TextView input = domain.field("Input", false); NativeTabs tabs = new NativeTabs(domain.ui, "Views");
            tabs.addTab("first", "First", () -> tabs.select("first")); tabs.addTab("second", "Second", () -> tabs.select("second")); tabs.select("first");
            env.root.addView(action); env.root.addView(primary); env.root.addView(input); env.root.addView(tabs);
            for (String style : new String[] {"spool", "paper", "mist", "forest", "graphite"}) for (String theme : new String[] {"light", "dark"}) for (boolean more : new boolean[] {false, true}) {
                env.preferences.update("palette", json("theme_style", style)); env.preferences.update("accessibility", json("contrast", more ? "more" : "system"));
                env.theme = theme; NativeAppearanceSnapshot snapshot = env.refresh(); env.frames(); WebPalette p = snapshot.palette; int focus = snapshot.themePalette.color("--focus-ring");
                assertEquals(more, snapshot.moreContrast); assertEquals(style, snapshot.preferences.value("palette", "theme_style"));
                focusedAndPressed(action, p.soft, p.controlActive, p.controlHover, focus, p.surface);
                focusedAndPressed(primary, p.primary, p.primaryHover, p.primaryHover, focus, p.surface);
                focusedAndPressed(input, p.input, p.input, p.controlHover, focus, p.surface);
                Button second = tabs.button("second"); second.setFocusableInTouchMode(true); assertTrue(second.requestFocus()); second.setPressed(false); second.refreshDrawableState();
                assertEquals("Tabs cannot disable the platform highlight without replacing keyboard focus", focus, backgroundPixel(second, second.getWidth() / 2, 0));
                contrast(focus, p.soft, 3); second.setPressed(true); second.refreshDrawableState();
                assertEquals(focus, backgroundPixel(second, second.getWidth() / 2, 0)); second.setPressed(false); second.clearFocus();
                tabs.select("second"); env.frames(); assertTrue(second.isSelected()); assertFalse(tabs.button("first").isSelected());
                assertEquals(p.text, second.getCurrentTextColor()); contrast(second.getCurrentTextColor(), snapshot.dark ? p.sidebar : p.elevated, more ? 7 : 4.5);
                assertEquals("Android keeps its historical light unselected text / dark muted convention; enhanced mode uses text", more || !snapshot.dark ? p.text : p.muted, tabs.button("first").getCurrentTextColor());
                assertEquals(0, env.actions); tabs.select("first");
                rows.put(json("style", style, "theme", theme, "moreContrast", more));
            }
            primary.setFocusableInTouchMode(true); primary.requestFocus(); primary.refreshDrawableState();
            screenshot(env.root, "control-states"); primary.setPressed(true); primary.refreshDrawableState();
            screenshot(env.root, "control-focused-pressed");
        }
        assertEquals(20, rows.length()); report("control-state-matrix", rows);
    }
    private static boolean nearbyInk(Bitmap image, int x, int y, int color) {
        for (int dy = -2; dy <= 2; dy++) for (int dx = -2; dx <= 2; dx++) if (image.getPixel(x + dx, y + dy) == color) return true;
        return false;
    }
    @Test public void allFiftySixDirectedCategoryNeighboursKeepEightSlotsLabelsValuesPercentagesAndReadableBoundaries() throws Exception {
        JSONArray evidence = new JSONArray();
        try (Environment env = new Environment(1, "en")) {
            NativeIUICharts chart = new NativeIUICharts(env.ui, "PieChart");
            try {
                JSONArray initial = new JSONArray();
                for (int slot = 0; slot < 8; slot++) initial.put(json("label", "Category " + slot, "value", 1));
                chart.bind(json("title", "Eight categories", "data", initial)); env.root.addView(chart); env.frames();
                LinearLayout legend = org.robolectric.util.ReflectionHelpers.getField(chart, "values");
                View plot = org.robolectric.util.ReflectionHelpers.getField(chart, "plot");
                Map<Integer, View> original = new HashMap<>();
                for (int slot = 0; slot < 8; slot++) original.put(slot, legend.getChildAt(slot));
                for (String theme : new String[] {"light", "dark"}) for (boolean more : new boolean[] {false, true}) {
                    env.theme = theme; env.preferences.update("accessibility", json("contrast", more ? "more" : "system"));
                    NativeAppearanceSnapshot snapshot = env.refresh(); env.frames();
                    for (int first = 0; first < 8; first++) for (int second = 0; second < 8; second++) {
                        if (first == second) continue;
                        // A representative reorder puts each directed pair at the same physical boundary.
                        List<Integer> order = new ArrayList<>(); order.add(first); order.add(second);
                        for (int slot = 0; slot < 8; slot++) if (slot != first && slot != second) order.add(slot);
                        JSONArray reordered = new JSONArray();
                        for (int slot : order) reordered.put(json("label", "Category " + slot, "value", 1));
                        chart.bind(json("title", "Eight categories", "data", reordered)); env.frames();
                        View selected = legend.getChildAt(0); selected.performClick(); env.frames();
                        assertTrue(selected.isSelected()); assertTrue(selected.createAccessibilityNodeInfo().isSelected());
                        assertEquals(8, legend.getChildCount());
                        for (int index = 0; index < 8; index++) {
                            int slot = order.get(index); TextView entry = (TextView) legend.getChildAt(index);
                            assertSame(original.get(slot), entry); assertTrue(entry.isEnabled()); assertEquals(1, entry.getAlpha(), .001f);
                            String label = "Category " + slot + " · 1 · 12.5%";
                            assertEquals(label, entry.getText().toString()); assertEquals(label, entry.getContentDescription().toString());
                            completeLines(entry); assertNull(entry.getCompoundDrawableTintList());
                            contrast(entry.getCurrentTextColor(), entry.isSelected() ? snapshot.palette.selected : snapshot.palette.surface, more ? 7 : 4.5);
                            var swatch = entry.getCompoundDrawablesRelative()[0];
                            Bitmap image = Bitmap.createBitmap(12, 12, Bitmap.Config.ARGB_8888);
                            try {
                                swatch.draw(new Canvas(image));
                                assertEquals(NativeIUIChartPalette.color(snapshot.dark, slot), image.getPixel(6, 6));
                                assertEquals(snapshot.palette.text, image.getPixel(0, 6));
                            } finally { image.recycle(); }
                        }
                        Bitmap image = Bitmap.createBitmap(plot.getWidth(), plot.getHeight(), Bitmap.Config.ARGB_8888);
                        try {
                            plot.draw(new Canvas(image)); int x = plot.getWidth() / 2, y = plot.getHeight() / 2;
                            assertEquals("The selected entity keeps its original slot fill", NativeIUIChartPalette.color(snapshot.dark, first), image.getPixel(x + 23, y - 55));
                            assertEquals("Readable outer ring is independent of neighbouring category hues", snapshot.palette.text, image.getPixel(x + 2, y - 78));
                            assertTrue("Readable radial separator for " + first + " -> " + second, nearbyInk(image, x + 30, y - 30, snapshot.palette.text));
                            contrast(snapshot.palette.text, snapshot.palette.surface, 3);
                        } finally { image.recycle(); }
                        evidence.put(json("theme", theme, "moreContrast", more, "first", first, "second", second));
                    }
                }
                screenshot(env.root, "eight-category-boundaries");
            } finally { chart.close(); }
        }
        assertEquals(224, evidence.length()); report("directed-category-pairs", evidence);
    }
    @Test public void iuiNecessaryBordersAndFocusedPressedSelectionMeetNormalAndEnhancedTargets() throws Exception {
        JSONArray rows = new JSONArray();
        try (Environment env = new Environment(1, "en")) {
            NativeIUIRenderer renderer = new NativeIUIRenderer(env.ui, (handler, args) -> ++env.actions);
            try {
                env.root.addView(renderer);
                JSONObject tree = node("Stack", new JSONObject(), node("Button", json("onClick", json("__iui_handler__", "apply")), "Apply"),
                        node("Button", json("variant", "primary", "onClick", json("__iui_handler__", "save")), "Save"),
                        node("Input", json("label", "Name", "value", "Draft", "onChange", json("__iui_handler__", "draft"))),
                        node("Segmented", json("label", "Choice", "value", "One", "options", new JSONArray().put("One").put("Two"), "onChange", json("__iui_handler__", "choice"))));
                assertTrue(renderer.handle(json("type", "render", "runtimeEpoch", 1, "stateVersion", 1, "tree", tree))); env.frames();
                TextView action = text(renderer, "Apply"), primary = text(renderer, "Save"), input = views(renderer, NativeIUIInput.class).get(0), selected = text(renderer, "One");
                for (String style : new String[] {"spool", "paper", "mist", "forest", "graphite"}) for (String theme : new String[] {"light", "dark"}) for (boolean more : new boolean[] {false, true}) {
                    env.preferences.update("palette", json("theme_style", style)); env.preferences.update("accessibility", json("contrast", more ? "more" : "system"));
                    env.theme = theme; NativeAppearanceSnapshot snapshot = env.refresh(); env.frames(); WebPalette p = snapshot.palette; int focus = snapshot.themePalette.color("--focus-ring");
                    assertEquals(more, snapshot.moreContrast); assertEquals(style, snapshot.preferences.value("palette", "theme_style"));
                    action.clearFocus(); input.clearFocus(); env.root.setFocusableInTouchMode(true); env.root.requestFocus();
                    contrast(backgroundPixel(input, input.getWidth() / 2, 0), p.surface, 3);
                    contrast(backgroundPixel(action, action.getWidth() / 2, 0), p.surface, 3);
                    focusedAndPressed(action, p.surface, p.controlActive, p.controlHover, focus, p.surface);
                    focusedAndPressed(primary, p.primary, p.primaryHover, p.primaryHover, focus, p.surface);
                    focusedAndPressed(input, p.input, p.controlActive, p.controlHover, focus, p.surface);
                    assertTrue(selected.isEnabled()); assertEquals(1, selected.getAlpha(), .001f);
                    assertTrue(selected.createAccessibilityNodeInfo().isChecked());
                    assertEquals(p.selected, backgroundPixel(selected, selected.getWidth() / 2, selected.getHeight() / 2));
                    contrast(selected.getCurrentTextColor(), p.selected, more ? 7 : 4.5);
                    contrast(primary.getCurrentTextColor(), p.primary, more ? 7 : 4.5); contrast(primary.getCurrentTextColor(), p.primaryHover, more ? 7 : 4.5);
                    assertEquals(0, env.actions); rows.put(json("style", style, "theme", theme, "moreContrast", more));
                }
            } finally { renderer.close(); }
        }
        assertEquals(20, rows.length()); report("iui-state-matrix", rows);
    }
}
