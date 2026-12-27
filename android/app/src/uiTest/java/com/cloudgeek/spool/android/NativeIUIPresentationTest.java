package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.Typeface;
import android.os.Looper;
import android.text.Editable;
import android.util.TypedValue;
import android.view.View;
import android.view.ViewGroup;
import android.widget.Button;
import android.widget.HorizontalScrollView;
import android.widget.LinearLayout;
import android.widget.SeekBar;
import android.widget.TextView;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.After;
import org.junit.Before;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.Shadows;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;
import org.robolectric.util.ReflectionHelpers;

/** 正式 renderer/handle 的整树迁移，不以放大容器或重放交互替代真实控件度量。 */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, qualifiers = "w360dp-h800dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeIUIPresentationTest {
    private ActivityController<Activity> activity;
    private NativeUi ui;
    private LinearLayout root;
    private NativeIUIRenderer renderer;
    private NativeChatPresentation chat;
    private NativeAppearanceRuntime appearance;
    private NativeAppearancePreferences preferences;
    private final List<String> handlers = new ArrayList<>();
    private final List<JSONArray> calls = new ArrayList<>();
    private long version;
    private static final String[] MODES = {"small", "normal", "large"};
    private static final String[] DENSITIES = {"compact", "normal", "comfortable"};
    private static final float[] FACTORS = {.75f, 1, 1.25f};

    @Before public void start() {
        activity = Robolectric.buildActivity(Activity.class).setup().visible();
        ui = new NativeUi(activity.get(), false, "en"); root = ui.column();
        NativeTypographyRuntime typography = new NativeTypographyRuntime(); appearance = new NativeAppearanceRuntime(typography);
        Map<String, String> saved = new HashMap<>();
        preferences = new NativeAppearancePreferences(new NativeAppearancePreferences.Storage() {
            public String read(String group) { return saved.get(group); }
            public boolean save(String group, String value) { saved.put(group, value); return true; }
        });
        refresh("normal", "normal");
        chat = new NativeChatPresentation(root, ui, typography, appearance);
        renderer = new NativeIUIRenderer(ui, (handler, args) -> { handlers.add(handler); calls.add(args); return calls.size(); });
        root.addView(renderer); activity.get().setContentView(root);
    }
    @After public void stop() { renderer.close(); chat.close(); ui.intelligentUI.reset(); activity.close(); }
    private static JSONObject json(Object... pairs) throws Exception {
        JSONObject result = new JSONObject(); for (int i = 0; i < pairs.length; i += 2) result.put((String) pairs[i], pairs[i + 1]); return result;
    }
    private static JSONObject node(String type, JSONObject props, Object... children) throws Exception {
        JSONArray values = new JSONArray(); for (Object child : children) values.put(child);
        return json("type", type, "props", props, "children", values);
    }
    private static JSONObject control(String label, Object value) throws Exception {
        return json("label", label, "value", value, "onChange", json("__iui_handler__", "change-" + label));
    }
    private void refresh(String mode, String density) {
        try { preferences.update("layout", json("density", density)); } catch (Exception error) { throw new AssertionError(error); }
        appearance.refresh("light", new NativeTypographyPreferences.Snapshot(mode, 0), preferences.snapshot(),
                NativeAppearanceSystem.Signals.defaults(), root.getResources().getConfiguration(), root.getResources().getDisplayMetrics(), 360, "en");
    }
    private void frames() {
        for (int i = 0; i < 3; i++) {
            root.measure(View.MeasureSpec.makeMeasureSpec(360, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
            root.layout(0, 0, 360, root.getMeasuredHeight()); root.getViewTreeObserver().dispatchOnPreDraw();
            Shadows.shadowOf(Looper.getMainLooper()).idle();
        }
    }
    private void handle(JSONObject tree, long ack) throws Exception {
        assertTrue(renderer.handle(json("type", "render", "runtimeEpoch", 7, "stateVersion", ++version, "ackSeq", ack, "tree", tree))); frames();
    }
    private static <T extends View> List<T> views(View root, Class<T> type) {
        List<T> values = new ArrayList<>(); if (type.isInstance(root)) values.add(type.cast(root));
        if (root instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) values.addAll(views(((ViewGroup) root).getChildAt(i), type));
        return values;
    }
    private static TextView text(View root, String value) {
        for (TextView view : views(root, TextView.class)) if (view.getVisibility() == View.VISIBLE && value.contentEquals(view.getText())) return view;
        throw new AssertionError("Missing text " + value);
    }
    private void style(String value, float sp, String role, int weight) {
        TextView view = text(renderer, value); float px = TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_SP, sp, view.getResources().getDisplayMetrics());
        assertEquals(value, px, view.getPaint().getTextSize(), .01f);
        assertEquals(value, NativeTypefaces.weight(weight), view.getPaint().getTypeface());
        if (view instanceof NativeTextView) assertEquals(value, px * NativeTypography.resolve(role, "normal").lineHeight, ((NativeTextView) view).lineBox, .02f);
        assertNotNull(value, view.getLayout());
    }
    private JSONObject chart(String kind) throws Exception {
        return node(kind, json("title", kind, "data", new JSONArray().put(json("label", "A", "value", 2)).put(json("label", "B", "value", 4))));
    }
    private JSONObject all() throws Exception {
        JSONArray options = new JSONArray().put("One").put("Two");
        return node("Stack", json("gap", "lg"),
                node("Row", json("gap", "sm"), node("Stat", json("label", "Count", "value", 128, "delta", "+6%")), node("Badge", json("tone", "success"), "Ready")),
                node("Card", json("title", "Card", "subtitle", "Caption", "tone", "info"), node("Text", new JSONObject(), "Body")),
                node("Text", json("variant", "heading"), "Heading"), node("Text", json("variant", "subheading"), "Subheading"),
                node("Text", json("variant", "muted"), "Muted"), node("Text", json("variant", "code"), "let value = 1"),
                node("Button", json("onClick", json("__iui_handler__", "apply")), "Apply"),
                node("Slider", control("Capacity", 50)), node("Select", control("Select", "One").put("options", options)),
                node("RadioGroup", control("Radio", "One").put("options", options)), node("Checkbox", control("Check", "").put("checked", true)),
                node("Switch", control("Toggle", "").put("checked", true)), node("CheckboxGroup", control("Checks", new JSONArray().put("One")).put("options", options)),
                node("Segmented", control("Tabs", "One").put("options", options)), node("NumberInput", control("Number", 12)),
                node("Textarea", control("Notes", "Two lines\nDraft").put("rows", 12)), node("Input", control("Name", "Draft")),
                node("Table", json("columns", new JSONArray().put(json("key", "name", "label", "Column")), "rows", new JSONArray().put(json("name", "Cell")))),
                chart("BarChart"), chart("LineChart"), chart("PieChart"));
    }
    @Test public void everyPublishedPrimitiveUsesSharedRolesAndVerticalDensityWithoutReplacingNodes() throws Exception {
        JSONObject tree = all(); handle(tree, 0); refresh("normal", "normal"); frames();
        int before = root.getMeasuredHeight(); int[] captures = {0}, capturedHeight = {-1};
        chat.beforeReflow = () -> { captures[0]++; capturedHeight[0] = root.getMeasuredHeight(); };
        refresh("large", "normal");
        assertFalse("纯 IUI 字号变化不借密度推进布局版本", appearance.snapshot().layoutChanged);
        assertTrue("父容器只有真实 IUI 时也必须先捕获原锚点", captures[0] > 0);
        assertEquals(before, capturedHeight[0]); frames(); assertTrue(root.getMeasuredHeight() > before);
        Map<String, Object> nodes = new HashMap<>(ReflectionHelpers.getField(renderer, "nodes"));
        List<TextView> original = views(renderer, TextView.class); CharSequence cell = text(renderer, "Cell").getText();
        int horizontal = text(renderer, "Cell").getPaddingLeft();
        preferences.update("reading", json("reading_font", "serif", "reading_spacing", "relaxed", "reading_width", "narrow"));
        for (int mode = 0; mode < 3; mode++) for (int density = 0; density < 3; density++) {
            refresh(MODES[mode], DENSITIES[density]); frames();
            style("Body", new float[]{14, 15, 18}[mode], "text.body", 400);
            style("Heading", new float[]{16, 18, 21}[mode], "text.heading.md", 600);
            style("Subheading", new float[]{14, 15, 18}[mode], "text.heading.sm", 600);
            style("Card", new float[]{14, 15, 18}[mode], "text.heading.sm", 600);
            style("Caption", new float[]{12, 13, 15}[mode], "text.secondary", 400);
            assertEquals("IUI 次要角色使用当前已校准主题墨色", appearance.snapshot().palette.muted, text(renderer, "Caption").getCurrentTextColor());
            assertTrue(NativeThemePalette.audit(appearance.snapshot().themePalette.colors, false).isEmpty());
            style("Muted", new float[]{12, 13, 15}[mode], "text.secondary", 400);
            style("Count", new float[]{12, 13, 15}[mode], "text.secondary", 400);
            style("128", new float[]{24, 26, 29}[mode], "text.title", 600);
            style("+6%", new float[]{11, 12, 13}[mode], "text.meta", 400);
            style("Ready", new float[]{11, 12, 13}[mode], "text.meta", 400);
            style("Apply", new float[]{13, 14, 16}[mode], "text.ui", 400);
            style("Capacity", new float[]{12, 13, 15}[mode], "text.label", 500);
            style("Column", new float[]{12, 13, 15}[mode], "text.label", 500);
            style("Cell", new float[]{13, 14, 16}[mode], "text.ui", 400);
            for (NativeIUIInput input : views(renderer, NativeIUIInput.class)) {
                assertEquals(TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_SP, mode == 2 ? 18 : 16, input.getResources().getDisplayMetrics()), input.getTextSize(), .01f);
                assertEquals(NativeTypefaces.weight(400), input.getTypeface()); assertTrue(input.getHeight() >= 34);
                if ((input.getInputType() & android.text.InputType.TYPE_TEXT_FLAG_MULTI_LINE) != 0)
                    assertTrue("12 行 Textarea 仍保留原 320dp 可滚动编辑区", input.getMeasuredHeight() <= ui.dp(320));
            }
            for (TextView choice : views(renderer, TextView.class)) if (choice.createAccessibilityNodeInfo().isCheckable()) {
                assertEquals(new float[]{13, 14, 16}[mode], choice.getTextSize(), .01f);
                if (choice.isShown()) assertTrue("可见选择控件保留原最小目标", choice.getHeight() >= 34);
            }
            for (NativeIUICharts chart : views(renderer, NativeIUICharts.class)) {
                assertEquals(new float[]{14, 15, 18}[mode], text(chart, chart.getContentDescription().toString()).getTextSize(), .01f);
                assertEquals(new float[]{12, 13, 15}[mode], text(chart, "A · 2" + (chart.getContentDescription().equals("PieChart") ? " · 33.33%" : "")).getTextSize(), .01f);
            }
            assertEquals(original, views(renderer, TextView.class)); assertEquals(nodes, ReflectionHelpers.getField(renderer, "nodes"));
            assertSame(cell, text(renderer, "Cell").getText()); assertEquals(horizontal, text(renderer, "Cell").getPaddingLeft());
            assertEquals(Math.round(8 * FACTORS[density]), text(renderer, "Cell").getPaddingTop());
            ViewGroup stack = (ViewGroup) renderer.getChildAt(0);
            assertEquals(Math.round(18 * FACTORS[density]), ((ViewGroup.MarginLayoutParams) stack.getChildAt(1).getLayoutParams()).topMargin);
            ViewGroup row = (ViewGroup) stack.getChildAt(0);
            assertEquals("Density cannot multiply the horizontal Row gap", 8, row.getChildAt(1).getLeft() - row.getChildAt(0).getRight());
            assertTrue(calls.isEmpty());
        }
        assertEquals(Typeface.MONOSPACE, text(renderer, "let value = 1").getTypeface());
        preferences.update("code", json("code_size", "larger")); refresh("normal", "normal"); frames();
        assertEquals(14, text(renderer, "let value = 1").getTextSize(), .01f);
    }
    @Test public void inputsSelectionCompositionAndPendingEventIdentitySurvivePresentationCommits() throws Exception {
        JSONObject tree = node("Stack", new JSONObject(), node("Input", control("Name", "Saved")),
                node("Button", json("onClick", json("__iui_handler__", "apply")), "Apply"), node("Slider", control("Capacity", 50)));
        handle(tree, 0); NativeIUIInput input = views(renderer, NativeIUIInput.class).get(0);
        input.requestFocus(); input.setText("Local draft"); input.setSelection(2, 6); Editable editable = input.getText();
        android.view.inputmethod.InputConnection connection = input.onCreateInputConnection(new android.view.inputmethod.EditorInfo());
        assertNotNull(connection); assertTrue(connection.setComposingRegion(3, 5));
        assertEquals(3, android.view.inputmethod.BaseInputConnection.getComposingSpanStart(editable));
        assertEquals(5, android.view.inputmethod.BaseInputConnection.getComposingSpanEnd(editable));
        Object composing = new Object(); editable.setSpan(composing, 3, 5, android.text.Spanned.SPAN_COMPOSING);
        Button button = (Button) text(renderer, "Apply"); button.performClick(); assertEquals(List.of("apply"), handlers);
        int progress = views(renderer, SeekBar.class).get(0).getProgress();
        for (String mode : MODES) for (String density : DENSITIES) { refresh(mode, density); frames(); }
        // 字号相同的语言切换仍须更新 TextLocale/CJK 回退，不重建 guest 控件或重发事件。
        for (String locale : new String[]{"zh-CN", "ja", "en"}) {
            ui.refreshPresentation(false, locale);
            appearance.refresh("light", new NativeTypographyPreferences.Snapshot("large", 0), preferences.snapshot(),
                    NativeAppearanceSystem.Signals.defaults(), root.getResources().getConfiguration(),
                    root.getResources().getDisplayMetrics(), 360, locale); frames();
            assertEquals(java.util.Locale.forLanguageTag(locale), input.getTextLocale());
            assertEquals(java.util.Locale.forLanguageTag(locale), button.getTextLocale());
            assertSame(editable, input.getText()); assertEquals("Local draft", editable.toString());
            assertEquals(2, input.getSelectionStart()); assertEquals(6, input.getSelectionEnd());
            assertEquals(3, android.view.inputmethod.BaseInputConnection.getComposingSpanStart(editable));
            assertEquals(5, android.view.inputmethod.BaseInputConnection.getComposingSpanEnd(editable));
            assertEquals(1, calls.size());
        }
        assertSame(input, views(renderer, NativeIUIInput.class).get(0)); assertSame(editable, input.getText());
        assertEquals("Local draft", editable.toString()); assertEquals(2, input.getSelectionStart()); assertEquals(6, input.getSelectionEnd());
        assertEquals(3, editable.getSpanStart(composing)); assertEquals(5, editable.getSpanEnd(composing)); assertTrue(input.hasFocus());
        assertSame(button, text(renderer, "Apply")); assertFalse(button.isEnabled()); button.performClick(); assertEquals(1, calls.size());
        assertEquals(progress, views(renderer, SeekBar.class).get(0).getProgress());
        assertEquals(7L, ((Number) ReflectionHelpers.getField(renderer, "epoch")).longValue());
        assertEquals(0L, ((Number) ReflectionHelpers.getField(renderer, "ackSeq")).longValue());
        handle(tree, 1); assertTrue(button.isEnabled()); assertEquals(1, calls.size());
        assertFalse(renderer.handle(json("type", "render", "runtimeEpoch", 6, "stateVersion", 100, "tree", tree)));
    }
    private static final class Transport implements NativeIUIHost.Transport {
        Callback callback; final List<JSONObject> sent = new ArrayList<>();
        public void start(Callback callback) { this.callback = callback; }
        public void send(JSONObject request) { sent.add(request); }
        public void terminate() {} public void close() {}
        JSONObject latest() { return sent.get(sent.size() - 1); }
    }
    private static final class Clock implements NativeIUIHost.Clock {
        public long now() { return 0; } public NativeIUIHost.Cancellation after(long millis, Runnable task) { return () -> {}; }
        public void close() {}
    }
    private JSONObject response(JSONObject request, String type) throws Exception {
        return json("type", type, "requestId", request.getLong("requestId"), "scopeId", request.getString("scopeId"),
                "blockId", request.getString("blockId"), "instanceId", request.getString("instanceId"));
    }
    @Test public void realHostScopeAndHandlerStayBoundWithoutAdditionalGuestMessages() throws Exception {
        Transport transport = new Transport();
        try (NativeIUIHost host = new NativeIUIHost(activity.get(), new NativeIUIHost.Broker(() -> transport, new Clock()))) {
            renderer.close(); root.removeView(renderer);
            NativeIUIHost.Subscription[] subscription = new NativeIUIHost.Subscription[1];
            renderer = new NativeIUIRenderer(ui, (handler, args) -> subscription[0].dispatch(handler, args)); root.addView(renderer);
            subscription[0] = host.subscribe("original-scope", "original-block", reply -> renderer.handle(reply));
            try {
                subscription[0].update("export default () => <Button onClick={() => {}}>Apply</Button>;", false);
                transport.callback.message(json("type", "ready")); JSONObject mount = transport.latest();
                JSONObject tree = node("Button", json("onClick", json("__iui_handler__", "g1:r1:h1")), "Apply");
                transport.callback.message(response(mount, "render").put("revision", mount.getInt("revision")).put("stateVersion", 1)
                        .put("tree", tree).put("scopeValues", new JSONObject()).put("scopeDefaults", new JSONObject()));
                transport.callback.message(json("type", "done", "requestId", mount.getLong("requestId"), "ok", true)); frames();
                Button button = (Button) text(renderer, "Apply"); button.performClick(); JSONObject event = transport.latest();
                assertEquals("event", event.getString("type")); assertEquals("g1:r1:h1", event.getString("handlerId"));
                assertEquals(mount.getString("scopeId"), event.getString("scopeId")); assertEquals(1, event.getLong("eventSeq"));
                int messages = transport.sent.size();
                for (String mode : MODES) for (String density : DENSITIES) { refresh(mode, density); frames(); }
                assertSame(button, text(renderer, "Apply")); assertFalse(button.isEnabled()); assertEquals(messages, transport.sent.size());
                transport.callback.message(response(event, "render").put("revision", mount.getInt("revision")).put("stateVersion", 2)
                        .put("ackSeq", 1).put("tree", tree).put("scopeValues", new JSONObject()).put("scopeDefaults", new JSONObject()));
                transport.callback.message(json("type", "done", "requestId", event.getLong("requestId"), "ok", true)); frames();
                assertTrue(button.isEnabled()); button.performClick(); JSONObject second = transport.latest();
                assertEquals(2, second.getLong("eventSeq")); assertEquals(event.getString("handlerId"), second.getString("handlerId"));
                assertEquals(event.getString("scopeId"), second.getString("scopeId"));
            } finally { subscription[0].close(); }
        }
    }
    private static final class TextCanvas extends Canvas {
        final List<Float> sizes = new ArrayList<>(), lefts = new ArrayList<>(), baselines = new ArrayList<>();
        final List<Typeface> faces = new ArrayList<>();
        final List<java.util.Locale> locales = new ArrayList<>();
        TextCanvas(Bitmap bitmap) { super(bitmap); }
        @Override public void drawText(String value, float x, float y, Paint paint) {
            sizes.add(paint.getTextSize()); faces.add(paint.getTypeface()); locales.add(paint.getTextLocale());
            lefts.add(x - paint.measureText(value)); baselines.add(y);
            super.drawText(value, x, y, paint);
        }
    }
    @Test public void realCanvasLabelsUseSpFontScaleAndMeasuredGeometryNotBitmapScaling() throws Exception {
        handle(node("Stack", new JSONObject(), chart("BarChart"), chart("LineChart"), chart("PieChart")), 0);
        List<NativeIUICharts> charts = views(renderer, NativeIUICharts.class);
        float last = 0;
        for (String mode : MODES) {
            refresh(mode, "normal"); frames();
            for (NativeIUICharts chart : charts) {
                HorizontalScrollView scroll = views(chart, HorizontalScrollView.class).get(0); View plot = scroll.getChildAt(0);
                if (chart.getContentDescription().equals("PieChart")) continue;
                Bitmap bitmap = Bitmap.createBitmap(plot.getWidth(), plot.getHeight(), Bitmap.Config.ARGB_8888);
                try {
                    TextCanvas canvas = new TextCanvas(bitmap); plot.draw(canvas); assertEquals(7, canvas.sizes.size());
                    assertEquals(NativeTypefaces.weight(400), canvas.faces.get(0));
                    assertEquals(NativeTypography.resolve("text.secondary", mode).fontSizeSp, canvas.sizes.get(0), .01f);
                    for (int i = 0; i < 5; i++) assertTrue("Axis label must fit actual measured gutter", canvas.lefts.get(i) >= 0);
                    assertTrue(canvas.baselines.get(6) < plot.getHeight());
                    assertTrue(plot.getHeight() >= 180); last = canvas.sizes.get(0);
                } finally { bitmap.recycle(); }
            }
        }
        for (String locale : new String[]{"zh-CN", "ja", "en"}) {
            ui.refreshPresentation(false, locale);
            appearance.refresh("light", new NativeTypographyPreferences.Snapshot("large", 0), preferences.snapshot(),
                    NativeAppearanceSystem.Signals.defaults(), root.getResources().getConfiguration(),
                    root.getResources().getDisplayMetrics(), 360, locale); frames();
            View plot = views(charts.get(0), HorizontalScrollView.class).get(0).getChildAt(0);
            Bitmap bitmap = Bitmap.createBitmap(plot.getWidth(), plot.getHeight(), Bitmap.Config.ARGB_8888);
            try {
                TextCanvas canvas = new TextCanvas(bitmap); plot.draw(canvas); assertEquals(7, canvas.locales.size());
                for (java.util.Locale actual : canvas.locales) assertEquals(java.util.Locale.forLanguageTag(locale), actual);
            } finally { bitmap.recycle(); }
            assertEquals(charts, views(renderer, NativeIUICharts.class)); assertTrue(calls.isEmpty());
        }
        android.content.res.Configuration config = new android.content.res.Configuration(root.getResources().getConfiguration()); config.fontScale = 1.4f;
        root.getResources().updateConfiguration(config, root.getResources().getDisplayMetrics()); refresh("large", "compact"); frames();
        View plot = views(charts.get(0), HorizontalScrollView.class).get(0).getChildAt(0);
        Paint paint = ReflectionHelpers.getField(plot, "paint");
        assertEquals(TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_SP, 15, plot.getResources().getDisplayMetrics()), paint.getTextSize(), .01f);
        assertTrue(paint.getTextSize() > last);
    }
    @Test public void precomputedTextMetricsRemainImmutableWhenActualRendererReflows() throws Exception {
        handle(node("Text", new JSONObject(), "Precomputed"), 0); TextView body = text(renderer, "Precomputed");
        androidx.core.text.PrecomputedTextCompat frozen = androidx.core.text.PrecomputedTextCompat.create(body.getText(),
                androidx.core.widget.TextViewCompat.getTextMetricsParams(body));
        Object[] spans = frozen.getSpans(0, frozen.length(), Object.class); float size = frozen.getParams().getTextPaint().getTextSize();
        body.setText(frozen, TextView.BufferType.SPANNABLE); frames();
        refresh("large", "comfortable"); frames();
        assertSame(body, text(renderer, "Precomputed")); assertEquals(18, body.getTextSize(), .01f);
        assertEquals(size, frozen.getParams().getTextPaint().getTextSize(), .01f);
        assertArrayEquals(spans, frozen.getSpans(0, frozen.length(), Object.class));
        assertEquals("Precomputed", frozen.toString()); assertTrue(calls.isEmpty());
    }
    @Test public void paletteShapeAndReducedMotionKeepOriginalControlsAndStaticProgress() throws Exception {
        handle(node("Stack", new JSONObject(), node("Card", json("title", "Card"), node("Text", new JSONObject(), "Body")),
                node("Slider", control("Capacity", 50)), chart("PieChart")), 0);
        TextView body = text(renderer, "Body"); float size = body.getTextSize(); long revision = appearance.snapshot().typographyRevision;
        SeekBar slider = views(renderer, SeekBar.class).get(0); int progress = slider.getProgress();
        preferences.update("layout", json("corner_style", "rounded"));
        preferences.update("accessibility", json("contrast", "more", "motion", "reduce", "transparency", "reduce"));
        appearance.refresh("dark", new NativeTypographyPreferences.Snapshot("normal", 0), preferences.snapshot(),
                NativeAppearanceSystem.Signals.defaults(), root.getResources().getConfiguration(), root.getResources().getDisplayMetrics(), 360, "en"); frames();
        assertSame(body, text(renderer, "Body")); assertEquals(size, body.getTextSize(), .01f);
        assertEquals(revision, appearance.snapshot().typographyRevision); assertTrue(appearance.snapshot().reduceMotion);
        NativeAppearanceSnapshot enhanced = appearance.snapshot();
        assertTrue(NativeThemePalette.audit(enhanced.themePalette.colors, true).isEmpty());
        assertEquals(enhanced.palette.text, body.getCurrentTextColor()); assertSame(slider, views(renderer, SeekBar.class).get(0));
        assertEquals(progress, slider.getProgress()); assertEquals(enhanced.palette.muted, text(renderer, "A · 2 · 33.33%").getCurrentTextColor());
        View card = (View) text(renderer, "Card").getParent().getParent().getParent();
        assertEquals("rounded", appearance.snapshot().preferences.value("layout", "corner_style"));
        assertEquals("Card binding attached=" + card.isAttachedToWindow() + ", background=" + card.getBackground().getClass(),
                18, ((android.graphics.drawable.GradientDrawable) card.getBackground()).getCornerRadius(), .01f);
        preferences.update("accessibility", json("motion", "system"));
        appearance.refresh("dark", new NativeTypographyPreferences.Snapshot("normal", 0), preferences.snapshot(),
                new NativeAppearanceSystem.Signals(true, false, false, true, true, false), root.getResources().getConfiguration(),
                root.getResources().getDisplayMetrics(), 360, "en"); frames();
        assertTrue("System reduction wins over the application default", appearance.snapshot().reduceMotion);
        assertEquals(progress, slider.getProgress()); assertEquals(revision, appearance.snapshot().typographyRevision);
        assertTrue(calls.isEmpty());
    }
    @Test public void primaryActionsAndCheckedGlyphsUseResolvedOnPrimaryWithoutReplayingTheTree() throws Exception {
        JSONObject tree = node("Stack", new JSONObject(), node("Button", json("variant", "primary", "onClick", json("__iui_handler__", "apply")), "Apply"),
                node("RadioGroup", control("Choice", "One").put("options", new JSONArray().put("One").put("Two"))));
        handle(tree, 0); TextView action = text(renderer, "Apply"), choice = text(renderer, "One");
        assertEquals(NativeAppearancePreferences.Update.SAVED, preferences.update("palette", new JSONObject(
                "{\"theme_style\":\"custom\",\"custom_colors\":{\"base\":\"spool\",\"light\":{\"background\":\"#000000\",\"accent\":\"#FFFFFF\"},\"dark\":{\"background\":\"#FFFFFF\",\"accent\":\"#000000\"}}}")));
        for (String theme : new String[] {"light", "dark"}) {
            NativeAppearanceSnapshot snapshot = appearance.refresh(theme, new NativeTypographyPreferences.Snapshot("normal", 0), preferences.snapshot(),
                    NativeAppearanceSystem.Signals.defaults(), root.getResources().getConfiguration(), root.getResources().getDisplayMetrics(), 360, "en");
            frames(); assertSame(action, text(renderer, "Apply")); assertSame(choice, text(renderer, "One"));
            assertEquals(snapshot.palette.onPrimary, action.getCurrentTextColor());
            assertTrue(NativePaletteColor.contrastRatio(String.format(java.util.Locale.ROOT, "#%06X", action.getCurrentTextColor() & 0xffffff),
                    snapshot.themePalette.colors.get("--color-primary")) >= 4.5);
            assertTrue(choice.createAccessibilityNodeInfo().isChecked());
            Bitmap image = Bitmap.createBitmap(choice.getWidth(), choice.getHeight(), Bitmap.Config.ARGB_8888);
            try { choice.draw(new Canvas(image)); assertEquals(snapshot.palette.onPrimary, image.getPixel(ui.dp(14), choice.getHeight() / 2)); }
            finally { image.recycle(); }
        }
        assertTrue(calls.isEmpty());
    }
    @Test public void detachedParkedClosedAndReplacementNodesCannotReceiveLateBindings() throws Exception {
        JSONObject tree = node("Stack", new JSONObject(), node("Text", new JSONObject(), "Body"), node("Input", control("Name", "Saved")));
        handle(tree, 0); TextView body = text(renderer, "Body"); NativeIUIInput oldInput = views(renderer, NativeIUIInput.class).get(0);
        root.removeView(renderer); refresh("large", "comfortable"); frames(); assertEquals(15, body.getTextSize(), .01f);
        root.addView(renderer); frames(); assertEquals(18, body.getTextSize(), .01f); assertSame(oldInput, views(renderer, NativeIUIInput.class).get(0));
        renderer.clearFocus(); assertTrue(renderer.park()); refresh("small", "compact"); frames(); assertEquals(18, body.getTextSize(), .01f);
        handle(tree, 0); assertSame(body, text(renderer, "Body")); assertEquals(14, body.getTextSize(), .01f);
        assertNotSame(oldInput, views(renderer, NativeIUIInput.class).get(0));
        handle(node("Text", new JSONObject(), "Replacement"), 0); refresh("large", "normal"); frames(); assertEquals(14, body.getTextSize(), .01f);
        TextView replacement = text(renderer, "Replacement"); renderer.close(); refresh("small", "comfortable"); frames();
        assertEquals(18, replacement.getTextSize(), .01f); assertTrue(calls.isEmpty());
    }
}
