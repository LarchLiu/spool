package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.content.Context;
import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.os.Looper;
import android.view.InputDevice;
import android.view.KeyEvent;
import android.view.MotionEvent;
import android.view.View;
import android.view.ViewGroup;
import android.view.accessibility.AccessibilityManager;
import android.view.accessibility.AccessibilityNodeInfo;
import android.widget.Button;
import android.widget.HorizontalScrollView;
import android.widget.TextView;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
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

/** 直接验证生产图表的焦点、分类交互和 Canvas 刻度，不连接原生服务或真实数据。 */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = 35)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeIUIChartsTest {
    private static final String[] KINDS = {"BarChart", "LineChart", "PieChart"};
    private ActivityController<Activity> activity;
    private NativeIUICharts chart;

    @Before public void start() {
        RuntimeEnvironment.setQualifiers("w320dp-h800dp-mdpi");
        activity = Robolectric.buildActivity(Activity.class).setup().visible();
    }
    @After public void stop() {
        if (chart != null) chart.close();
        activity.close();
    }
    private void show(String kind, JSONObject props) {
        if (chart != null) chart.close();
        chart = new NativeIUICharts(new NativeUi(activity.get(), false, "en"), kind);
        activity.get().setContentView(chart);
        bind(props);
    }
    private void bind(JSONObject props) {
        chart.bind(props);
        chart.measure(View.MeasureSpec.makeMeasureSpec(320, View.MeasureSpec.EXACTLY),
                View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
        chart.layout(0, 0, 320, chart.getMeasuredHeight());
        Shadows.shadowOf(Looper.getMainLooper()).idle();
    }
    private static JSONObject props(String unit, Object... rows) throws Exception {
        JSONArray data = new JSONArray();
        for (int i = 0; i < rows.length; i += 2) {
            data.put(new JSONObject().put("label", rows[i]).put("value", rows[i + 1]));
        }
        return new JSONObject().put("title", "Values").put("unit", unit).put("data", data);
    }
    private List<Button> buttons() {
        ArrayList<Button> result = new ArrayList<>();
        collectButtons(chart, result);
        return result;
    }
    private static void collectButtons(View root, List<Button> result) {
        if (root instanceof Button) result.add((Button) root);
        if (root instanceof ViewGroup) {
            ViewGroup group = (ViewGroup) root;
            for (int i = 0; i < group.getChildCount(); i++) collectButtons(group.getChildAt(i), result);
        }
    }
    private Button button(String label) {
        for (Button button : buttons()) if (button.getText().toString().startsWith(label + " · ")) return button;
        throw new AssertionError("分类不存在：" + label);
    }
    private void assertSelected(String label) {
        for (Button button : buttons()) {
            boolean expected = button == button(label);
            assertEquals(button.getText().toString(), expected, button.isSelected());
            assertEquals("读屏应读取相同的选中状态", expected, button.createAccessibilityNodeInfo().isSelected());
        }
    }
    private void assertReading(String text) {
        for (int i = 0; i < chart.getChildCount(); i++) {
            View view = chart.getChildAt(i);
            if (view instanceof TextView && view.getVisibility() == View.VISIBLE
                    && ((TextView) view).getText().toString().equals(text)) return;
        }
        throw new AssertionError("当前值未更新：" + text);
    }
    private void keyboardMode() {
        Object root = ReflectionHelpers.callInstanceMethod(chart, "getViewRootImpl");
        ReflectionHelpers.callInstanceMethod(root, "ensureTouchMode",
                ReflectionHelpers.ClassParameter.from(boolean.class, false));
    }
    private static void key(View target, int key) {
        assertTrue(target.dispatchKeyEvent(new KeyEvent(KeyEvent.ACTION_DOWN, key)));
        target.dispatchKeyEvent(new KeyEvent(KeyEvent.ACTION_UP, key));
    }

    @Test @Config(sdk = {26, 35}) public void focusedCategoryOnlyAddsABorderInMoreContrastAndKeepsSelection() throws Exception {
        java.util.Map<String, String> values = new java.util.HashMap<>();
        NativeAppearancePreferences preferences = new NativeAppearancePreferences(new NativeAppearancePreferences.Storage() {
            public String read(String group) { return values.get(group); }
            public boolean save(String group, String value) { values.put(group, value); return true; }
        });
        NativeAppearanceRuntime runtime = new NativeAppearanceRuntime(new NativeTypographyRuntime());
        java.util.function.Supplier<NativeAppearanceSnapshot> refresh = () -> runtime.refresh("light", new NativeTypographyPreferences.Snapshot("normal", 0),
                preferences.snapshot(), NativeAppearanceSystem.Signals.defaults(), activity.get().getResources().getConfiguration(),
                activity.get().getResources().getDisplayMetrics(), 320, "en");
        NativeUi ui = new NativeUi(activity.get(), false); ui.appearanceRuntime = runtime; ui.refreshPresentation(refresh.get(), "en");
        for (String kind : KINDS) {
            if (chart != null) chart.close(); chart = new NativeIUICharts(ui, kind);
            android.widget.LinearLayout content = ui.column(); Button outside = ui.button("Outside chart", false, () -> {});
            content.addView(chart); content.addView(outside); activity.get().setContentView(content);
            bind(props("kg", "A", 3, "B", 7)); keyboardMode(); Button category = button("B");
            assertTrue(category.requestFocus()); category.performClick();
            for (boolean more : new boolean[] {false, true, false}) {
                assertNotEquals(NativeAppearancePreferences.Update.INVALID, preferences.update("accessibility", new JSONObject().put("contrast", more ? "more" : "system")));
                refresh.get(); Shadows.shadowOf(Looper.getMainLooper()).idle();
                var background = category.getBackground(); background.setBounds(0, 0, 80, 40);
                Bitmap image = Bitmap.createBitmap(80, 40, Bitmap.Config.ARGB_8888);
                try {
                    background.draw(new Canvas(image));
                    assertEquals("普通分类焦点不增加描边，选中背景保留", !more, image.getPixel(40, 0) == image.getPixel(40, 20));
                } finally { image.recycle(); }
                assertSame(category, button("B")); assertSame(category, chart.findFocus()); assertSelected("B");
                assertTrue(category.getText().toString().contains("7 kg"));
                assertTrue(outside.requestFocus()); assertFalse(category.hasFocus()); assertSelected("B");
                background = category.getBackground(); background.setBounds(0, 0, 80, 40);
                Bitmap blurred = Bitmap.createBitmap(80, 40, Bitmap.Config.ARGB_8888);
                try {
                    background.draw(new Canvas(blurred));
                    assertEquals("离开图表后不能留下旧焦点描边，选中底色仍保留", blurred.getPixel(40, 20), blurred.getPixel(40, 0));
                } finally { blurred.recycle(); }
                assertTrue(category.requestFocus());
            }
        }
    }
    @Test @Config(sdk = {26, 35}) public void valueUpdatesPreserveKeyboardFocusSelectionAndCurrentValues() throws Exception {
        for (String kind : KINDS) {
            show(kind, props("", "A", 1, "B", 2, "C", 3));
            keyboardMode();
            Button focused = button("B");
            assertTrue(focused.requestFocus());
            assertSelected("B");
            bind(props("kg", "A", 2, "B", 9, "C", 9).put("title", "Updated values"));
            assertSame("数值更新必须复用分类按钮", focused, button("B"));
            assertSame("键盘焦点不能在 bind 时丢失", focused, chart.findFocus());
            assertSelected("B");
            assertTrue(focused.getText().toString().startsWith("B · 9 kg"));
            assertEquals(focused.getText().toString(), focused.getContentDescription().toString());
            if (kind.equals("PieChart")) assertTrue(focused.getText().toString().endsWith(" · 45%"));
            else assertReading("B · 9 kg");
            key(focused, KeyEvent.KEYCODE_DPAD_DOWN);
            assertSame(button("C"), chart.findFocus());
            assertSelected("C");
            if (!kind.equals("PieChart")) assertReading("C · 9 kg");
        }
    }

    @Test @Config(sdk = {26, 35}) public void valueUpdatesAndReorderingPreserveTalkBackFocus() throws Exception {
        AccessibilityManager manager = (AccessibilityManager) activity.get().getSystemService(Context.ACCESSIBILITY_SERVICE);
        Shadows.shadowOf(manager).setEnabled(true);
        Shadows.shadowOf(manager).setTouchExplorationEnabled(true);
        for (String kind : KINDS) {
            show(kind, props("", "A", 1, "B", 2, "C", 3));
            Button focused = button("B");
            focused.performClick();
            assertTrue(focused.performAccessibilityAction(AccessibilityNodeInfo.ACTION_ACCESSIBILITY_FOCUS, null));
            assertTrue(focused.isAccessibilityFocused());
            bind(props("kg", "A", 2, "B", 9, "C", 9));
            assertSame(focused, button("B"));
            assertTrue("数值更新不能清除 TalkBack 焦点", focused.isAccessibilityFocused());
            assertTrue(focused.createAccessibilityNodeInfo().isAccessibilityFocused());
            assertSelected("B");
            assertTrue(focused.getContentDescription().toString().startsWith("B · 9 kg"));
            bind(props("kg", "C", 9, "A", 2, "B", 9));
            assertSame(focused, buttons().get(2));
            assertTrue("分类重排不能脱离仍被读屏聚焦的节点", focused.isAccessibilityFocused());
            assertSelected("B");
        }
    }

    @Test public void reorderedAndFilteredCategoriesReuseSurvivorsAndRefreshEveryCallback() throws Exception {
        for (String kind : KINDS) {
            show(kind, props("", "A", 1, "B", 2, "C", 3));
            keyboardMode();
            Button a = button("A"), b = button("B"), c = button("C");
            assertTrue(b.requestFocus());
            bind(props("kg", "C", 30, "A", 10, "B", 20, "D", 40));
            assertEquals(Arrays.asList(c, a, b, button("D")), buttons());
            assertSame(b, chart.findFocus());
            assertSelected("B");
            key(b, KeyEvent.KEYCODE_DPAD_UP);
            assertSame("方向键应使用重排后的下标", a, chart.findFocus());
            assertSelected("A");
            key(a, KeyEvent.KEYCODE_MOVE_END);
            assertSame(button("D"), chart.findFocus());
            key(button("D"), KeyEvent.KEYCODE_MOVE_HOME);
            assertSame(c, chart.findFocus());
            b.performClick();
            assertSelected("B");
            if (!kind.equals("PieChart")) assertReading("B · 20 kg");
            MotionEvent hover = MotionEvent.obtain(0, 0, MotionEvent.ACTION_HOVER_ENTER, 1, 1, 0);
            hover.setSource(InputDevice.SOURCE_MOUSE);
            try { a.dispatchGenericMotionEvent(hover); } finally { hover.recycle(); }
            assertSelected("A");
            assertTrue(b.requestFocus());
            assertSelected("B");
            bind(props("kg", "B", 200, "A", 100));
            assertEquals(Arrays.asList(b, a), buttons());
            assertNull("已过滤的分类应移除", c.getParent());
            assertSame(b, chart.findFocus());
            assertSelected("B");
            key(b, KeyEvent.KEYCODE_DPAD_DOWN);
            assertSame(a, chart.findFocus());
            assertSelected("A");
            if (!kind.equals("PieChart")) assertReading("A · 100 kg");
        }
    }

    @Test public void invalidAndEmptyDataRemoveObsoleteCategoryButtons() throws Exception {
        show("BarChart", props("", "A", 1, "B", 2));
        Button old = button("A");
        bind(props(""));
        assertTrue(buttons().isEmpty());
        assertNull(old.getParent());
        bind(props("", "A", 3));
        assertNotSame(old, button("A"));
        assertSelected("A");
        bind(props("", "A", "not a number"));
        assertTrue(buttons().isEmpty());
        bind(props("", "B", 4));
        assertSelected("B");
    }

    private static final class TickCanvas extends Canvas {
        final ArrayList<String> labels = new ArrayList<>();
        final ArrayList<android.graphics.Path> bars = new ArrayList<>();
        TickCanvas(Bitmap image) { super(image); }
        @Override public void drawPath(android.graphics.Path path, Paint paint) {
            bars.add(new android.graphics.Path(path)); super.drawPath(path, paint);
        }
        @Override public void drawText(String text, float x, float y, Paint paint) {
            if (paint.getTextAlign() == Paint.Align.RIGHT) labels.add(text);
            super.drawText(text, x, y, paint);
        }
    }
    private List<String> drawnTicks() {
        HorizontalScrollView scroll = null;
        for (int i = 0; i < chart.getChildCount(); i++) {
            if (chart.getChildAt(i) instanceof HorizontalScrollView) scroll = (HorizontalScrollView) chart.getChildAt(i);
        }
        assertNotNull(scroll);
        View plot = scroll.getChildAt(0);
        Bitmap image = Bitmap.createBitmap(plot.getWidth(), plot.getHeight(), Bitmap.Config.ARGB_8888);
        try {
            TickCanvas canvas = new TickCanvas(image);
            plot.draw(canvas);
            assertEquals("数值轴必须绘制五条刻度", 5, canvas.labels.size());
            return canvas.labels;
        } finally { image.recycle(); }
    }
    private void saveChart(String kind) throws Exception {
        String root = System.getProperty("spool.iui.chart.artifacts");
        if (root == null || root.isBlank()) return;
        java.nio.file.Path directory = java.nio.file.Path.of(root);
        java.nio.file.Files.createDirectories(directory);
        Bitmap image = Bitmap.createBitmap(chart.getWidth(), chart.getHeight(), Bitmap.Config.ARGB_8888);
        try {
            chart.getViewTreeObserver().dispatchOnPreDraw();
            chart.draw(new Canvas(image));
            try (java.io.OutputStream output = java.nio.file.Files.newOutputStream(directory.resolve("small-positive-" + kind + ".png"))) {
                assertTrue(image.compress(Bitmap.CompressFormat.PNG, 100, output));
            }
        } finally { image.recycle(); }
    }
    private void assertTicks(String kind, double[] values, String... expected) throws Exception {
        Object[] rows = new Object[values.length * 2];
        for (int i = 0; i < values.length; i++) { rows[i * 2] = "Q" + i; rows[i * 2 + 1] = values[i]; }
        show(kind, props("", rows));
        assertEquals(Arrays.asList(expected), drawnTicks());
    }

    @Test public void mixedSignBarsKeepRoundedDataEndsAndSeparatePathsAcrossFrames() throws Exception {
        show("BarChart", props("", "Positive", 2, "Negative", -2));
        HorizontalScrollView scroll = null;
        for (int i = 0; i < chart.getChildCount(); i++)
            if (chart.getChildAt(i) instanceof HorizontalScrollView) scroll = (HorizontalScrollView) chart.getChildAt(i);
        assertNotNull(scroll); View plot = scroll.getChildAt(0);
        for (int frame = 0; frame < 3; frame++) {
            if (frame == 2) bind(props("", "Positive", -1, "Negative", 3));
            Bitmap pixels = Bitmap.createBitmap(plot.getWidth(), plot.getHeight(), Bitmap.Config.ARGB_8888);
            try {
                TickCanvas canvas = new TickCanvas(pixels); plot.draw(canvas);
                assertEquals("每个非零数值只绘制自己的柱形", 2, canvas.bars.size());
                float previousRight = -1;
                for (int i = 0; i < canvas.bars.size(); i++) {
                    android.graphics.Path actualPath = canvas.bars.get(i);
                    android.graphics.RectF bounds = new android.graphics.RectF(); actualPath.computeBounds(bounds, true);
                    assertTrue("复用路径不能累积前一个柱形", bounds.left > previousRight); previousRight = bounds.right;
                    float radius = 4 * plot.getResources().getDisplayMetrics().density;
                    boolean positive = frame < 2 ? i == 0 : i == 1;
                    android.graphics.Path expectedPath = new android.graphics.Path();
                    expectedPath.addRoundRect(bounds, positive ? new float[] {radius,radius,radius,radius,0,0,0,0}
                            : new float[] {0,0,0,0,radius,radius,radius,radius}, android.graphics.Path.Direction.CW);
                    Bitmap actual = Bitmap.createBitmap(pixels.getWidth(), pixels.getHeight(), Bitmap.Config.ARGB_8888);
                    Bitmap expected = Bitmap.createBitmap(pixels.getWidth(), pixels.getHeight(), Bitmap.Config.ARGB_8888);
                    try {
                        Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
                        new Canvas(actual).drawPath(actualPath, paint); new Canvas(expected).drawPath(expectedPath, paint);
                        assertTrue("正负柱形只在数据端圆角，基线端保持直角", actual.sameAs(expected));
                    } finally { actual.recycle(); expected.recycle(); }
                }
            } finally { pixels.recycle(); }
        }
    }

    @Test public void canvasTicksKeepPositiveNegativeSmallDecimalsAndUsualValuesDistinct() throws Exception {
        for (String kind : new String[] {"BarChart", "LineChart"}) {
            assertTicks(kind, new double[] {.001, .002}, "0.002", "0.0015", "0.001", "0.0005", "0");
            assertEquals("Q0 · 0.001", button("Q0").getText().toString());
            assertEquals("Q1 · 0.002", button("Q1").getContentDescription().toString());
            assertReading("Q1 · 0.002");
            saveChart(kind);
            button("Q0").performClick();
            assertSelected("Q0");
            assertReading("Q0 · 0.001");
            assertTicks(kind, new double[] {-.001, -.002}, "0", "-0.0005", "-0.001", "-0.0015", "-0.002");
            assertEquals("Q0 · -0.001", button("Q0").getContentDescription().toString());
            assertReading("Q1 · -0.002");
            assertTicks(kind, new double[] {-.002, .002}, "0.002", "0.001", "0", "-0.001", "-0.002");
            assertTicks(kind, new double[] {0, -0d}, "0", "0", "0", "0", "0");
            assertTicks(kind, new double[] {12.34, 24.68}, "24.68", "18.51", "12.34", "6.17", "0");
            assertTicks(kind, new double[] {-1, 3}, "3", "2", "1", "0", "-1");
        }
    }

    @Test public void canvasTicksUseCompactSignificantDigitsForTinyAndHugeScales() throws Exception {
        for (String kind : new String[] {"BarChart", "LineChart"}) {
            assertTicks(kind, new double[] {1e-7, 2e-7}, "2E-7", "1.5E-7", "1E-7", "5E-8", "0");
            assertTicks(kind, new double[] {-2e-7, 2e-7}, "2E-7", "1E-7", "0", "-1E-7", "-2E-7");
            assertTicks(kind, new double[] {Double.MIN_VALUE},
                    "4.9E-324", "3.68E-324", "2.45E-324", "1.22E-324", "0");
            assertTicks(kind, new double[] {-Double.MIN_VALUE, Double.MIN_VALUE},
                    "4.9E-324", "2.45E-324", "0", "-2.45E-324", "-4.9E-324");
            assertTicks(kind, new double[] {-Double.MAX_VALUE, Double.MAX_VALUE},
                    "1.8E308", "8.99E307", "0", "-8.99E307", "-1.8E308");
        }
    }
}
