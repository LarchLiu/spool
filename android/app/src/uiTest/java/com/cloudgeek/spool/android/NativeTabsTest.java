package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.animation.ValueAnimator;
import android.app.Activity;
import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.view.View;
import android.widget.FrameLayout;
import java.io.File;
import java.nio.file.Files;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;
import org.robolectric.util.ReflectionHelpers;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeTabsTest {
    private static void layout(View view, int width) {
        view.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(120, View.MeasureSpec.EXACTLY));
        view.layout(0, 0, width, 120);
    }

    private static NativeTabs tabs(NativeUi ui, FrameLayout page, NativeTabs.Size size) {
        NativeTabs tabs = new NativeTabs(ui, "Git views", size);
        tabs.addTab("changes", "Changes", () -> tabs.select("changes"));
        tabs.addTab("history", "History", () -> tabs.select("history"));
        tabs.select("changes"); page.addView(tabs, new FrameLayout.LayoutParams(-1, -2)); layout(page, 360);
        return tabs;
    }

    private static Bitmap image(View view) {
        Bitmap image = Bitmap.createBitmap(view.getWidth(), view.getHeight(), Bitmap.Config.ARGB_8888);
        view.draw(new Canvas(image)); return image;
    }

    @Test public void taskButtonsAndTabsCenterChineseAndEnglishLabels() throws Exception {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        for (String locale : new String[]{"en", "zh-CN"})
            try (ActivityController<Activity> activity = Robolectric.buildActivity(Activity.class).setup()) {
                NativeUi ui = new NativeUi(activity.get(), false, locale);
                ui.cjkFonts = NativeCjkFallbackTest.runtimeFonts();
                android.widget.LinearLayout page = ui.padded(16, 16);
                page.setBackgroundColor(ui.surface);
                activity.get().setContentView(page);
                android.widget.Button create = ui.button(ui.t("New task"), true, () -> {});
                page.addView(create, new android.widget.LinearLayout.LayoutParams(-2, -2));
                for (NativeTabs.Size size : NativeTabs.Size.values()) {
                    NativeTabs tabs = new NativeTabs(ui, ui.t("Tasks"), size);
                    for (String key : new String[]{"Requirements", "Execution", "Result", "Action history"})
                        tabs.addTab(key, ui.t(key), () -> tabs.select(key));
                    tabs.select("Result");
                    page.addView(tabs, new android.widget.LinearLayout.LayoutParams(-1, -2));
                }
                page.measure(View.MeasureSpec.makeMeasureSpec(360, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(200, View.MeasureSpec.EXACTLY));
                page.layout(0, 0, 360, 200);
                Bitmap bitmap = image(page);
                File output = new File(System.getProperty("spool.ui.artifacts"), "tabs/labels-" + locale + "-api" + android.os.Build.VERSION.SDK_INT + ".png");
                assertTrue(output.getParentFile().isDirectory() || output.getParentFile().mkdirs());
                try (java.io.OutputStream stream = Files.newOutputStream(output.toPath())) { bitmap.compress(Bitmap.CompressFormat.PNG, 100, stream); }
                finally { bitmap.recycle(); }
                for (int i = 0; i < page.getChildCount(); i++) {
                    View child = page.getChildAt(i);
                    if (child instanceof NativeTabs) for (int j = 0; j < ((NativeTabs) child).tabs.getChildCount(); j++)
                        assertLabelCentered((android.widget.Button) ((NativeTabs) child).tabs.getChildAt(j));
                    else assertLabelCentered((android.widget.Button) child);
                }
            }
    }

    private static void assertLabelCentered(android.widget.Button button) {
        Bitmap bitmap = image(button);
        try {
            int top = bitmap.getHeight(), bottom = -1, color = button.getCurrentTextColor();
            for (int y = 0; y < bitmap.getHeight(); y++) for (int x = 0; x < bitmap.getWidth(); x++) {
                int pixel = bitmap.getPixel(x, y);
                if (Math.abs(android.graphics.Color.red(pixel) - android.graphics.Color.red(color)) > 25
                        || Math.abs(android.graphics.Color.green(pixel) - android.graphics.Color.green(color)) > 25
                        || Math.abs(android.graphics.Color.blue(pixel) - android.graphics.Color.blue(color)) > 25) continue;
                top = Math.min(top, y); bottom = Math.max(bottom, y);
            }
            assertTrue("Label must paint: " + button.getText(), bottom >= top);
            assertEquals("Painted label must be vertically centered: " + button.getText(),
                    button.getHeight() / 2f, (top + bottom + 1) / 2f, 1f);
        } finally { bitmap.recycle(); }
    }

    // Sample above the label so the bounds describe the painted selection, including during motion.
    private static int[] markerBounds(NativeTabs tabs, NativeUi ui) {
        Bitmap image = image(tabs.tabs);
        try {
            int color = ui.dark ? ui.sidebar : ui.elevated;
            int y = tabs.button("changes").getTop() + ui.dp(6);
            int left = -1, right = -1;
            for (int x = 0; x < image.getWidth(); x++) if (image.getPixel(x, y) == color) { if (left < 0) left = x; right = x + 1; }
            assertTrue("The selected tab must paint a background", left >= 0); return new int[]{left, right};
        } finally { image.recycle(); }
    }

    private static int markerLeft(NativeTabs tabs, NativeUi ui) { return markerBounds(tabs, ui)[0]; }

    private static void assertAligned(NativeTabs tabs, NativeUi ui, String key) {
        int[] bounds = markerBounds(tabs, ui);
        assertEquals(tabs.button(key).getLeft(), bounds[0], ui.dp(2));
        assertEquals(tabs.button(key).getRight(), bounds[1], ui.dp(2));
        assertTrue(tabs.button(key).isSelected());
    }

    private static void screenshot(Bitmap start, Bitmap middle, Bitmap end, String name) throws Exception {
        Bitmap strip = Bitmap.createBitmap(start.getWidth(), start.getHeight() * 3, Bitmap.Config.ARGB_8888);
        try {
            Canvas canvas = new Canvas(strip); canvas.drawBitmap(start, 0, 0, null);
            canvas.drawBitmap(middle, 0, start.getHeight(), null); canvas.drawBitmap(end, 0, start.getHeight() * 2, null);
            File output = new File(System.getProperty("spool.ui.artifacts"), "tabs"); assertTrue(output.isDirectory() || output.mkdirs());
            try (java.io.OutputStream stream = Files.newOutputStream(new File(output, name + "-api" + android.os.Build.VERSION.SDK_INT + ".png").toPath())) {
                strip.compress(Bitmap.CompressFormat.PNG, 100, stream);
            }
        } finally { strip.recycle(); }
    }

    @Test public void iconOnlyTabKeepsItsGlyphCenteredAcrossRelayoutAndReplacement() throws Exception {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        try (ActivityController<Activity> activity = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en");
            FrameLayout page = new FrameLayout(activity.get()); activity.get().setContentView(page);
            NativeTabs tabs = new NativeTabs(ui, "Servers");
            android.widget.Button tab = tabs.addTab("home", "", () -> tabs.select("home"));
            page.addView(tabs); tabs.select("home");
            for (String setter : new String[] {"relative", "absolute", "relative-intrinsic", "absolute-intrinsic"})
            for (int color : new int[] {android.graphics.Color.RED, android.graphics.Color.GREEN}) {
                android.graphics.drawable.GradientDrawable glyph = ui.shape(color, 0, 0); glyph.setSize(12, 12); glyph.setBounds(0, 0, 12, 12);
                switch (setter) {
                    case "absolute": tab.setCompoundDrawables(null, glyph, null, null); break;
                    case "relative-intrinsic": tab.setCompoundDrawablesRelativeWithIntrinsicBounds(null, glyph, null, null); break;
                    case "absolute-intrinsic": tab.setCompoundDrawablesWithIntrinsicBounds(null, glyph, null, null); break;
                    default: tab.setCompoundDrawablesRelative(null, glyph, null, null);
                }
                for (int height : new int[] {40, 80, 40}) {
                    tab.setMinimumHeight(height); tab.requestLayout(); layout(page, 360);
                    Bitmap pixels = image(tab);
                    try {
                        int top = pixels.getHeight(), bottom = -1;
                        // 原生主题会给图标着色，尺寸断言必须读取实际显示的语义颜色。
                        int ink = tab.getCompoundDrawableTintList() == null ? color
                                : tab.getCompoundDrawableTintList().getColorForState(tab.getDrawableState(), color);
                        for (int y = 0; y < pixels.getHeight(); y++) for (int x = 0; x < pixels.getWidth(); x++) {
                            if (pixels.getPixel(x, y) == ink) { top = Math.min(top, y); bottom = Math.max(bottom, y); }
                        }
                        if (bottom < top) {
                            java.nio.file.Path directory = java.nio.file.Path.of(System.getProperty("spool.ui.artifacts")).getParent().resolve("android-lint-warning-cleanup");
                            Files.createDirectories(directory);
                            try (java.io.OutputStream output = Files.newOutputStream(directory.resolve("tabs-icon-api" + android.os.Build.VERSION.SDK_INT + ".png"))) {
                                pixels.compress(Bitmap.CompressFormat.PNG, 100, output);
                            }
                            System.out.println("Icon bounds=" + tab.getCompoundDrawablesRelative()[1].getBounds() + "; tint=" + Integer.toHexString(ink)
                                    + "; padding=" + tab.getPaddingTop() + "; height=" + tab.getHeight());
                        }
                        assertEquals("原始图标尺寸不能随重复布局改变", 12, bottom - top + 1);
                        assertEquals("空标签的图标始终按实际按钮高度居中", tab.getHeight() / 2f, (top + bottom + 1) / 2f, 1f);
                    } finally { pixels.recycle(); }
                }
            }
        }
    }

    @Test public void iconOnlyTabPreservesInstalledLevelsAndForwardsLaterLevelChanges() {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        try (ActivityController<Activity> activity = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en");
            NativeTabs tabs = new NativeTabs(ui, "Views");
            android.widget.Button tab = tabs.addTab("home", "", () -> {});
            for (int initial : new int[] {1, 0}) {
                android.graphics.drawable.LevelListDrawable glyph = new android.graphics.drawable.LevelListDrawable();
                android.graphics.drawable.Drawable zero = ui.shape(android.graphics.Color.RED, 0, 0);
                android.graphics.drawable.Drawable one = ui.shape(android.graphics.Color.GREEN, 0, 0);
                glyph.addLevel(0, 0, zero); glyph.addLevel(1, 1, one);
                glyph.setBounds(0, 0, 12, 12); glyph.setLevel(initial);
                tab.setCompoundDrawablesRelative(null, glyph, null, null);
                android.graphics.drawable.Drawable installed = tab.getCompoundDrawablesRelative()[1];
                assertEquals(initial, installed.getLevel()); assertEquals(initial, glyph.getLevel());
                assertSame(initial == 0 ? zero : one, glyph.getCurrent());
                installed.setLevel(1 - initial);
                assertEquals(1 - initial, glyph.getLevel());
                assertSame(initial == 0 ? one : zero, glyph.getCurrent());
            }
        }
    }

    @Test public void selectionSlidesAndTextColorsTransitionInBothSharedSizes() throws Exception {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        for (boolean dark : new boolean[]{false, true}) for (NativeTabs.Size size : NativeTabs.Size.values())
            try (ActivityController<Activity> activity = Robolectric.buildActivity(Activity.class).setup()) {
                NativeUi ui = new NativeUi(activity.get(), dark, "en"); FrameLayout page = new FrameLayout(activity.get()); activity.get().setContentView(page);
                NativeTabs tabs = tabs(ui, page, size); assertAligned(tabs, ui, "changes");
                int first = markerLeft(tabs, ui), color = tabs.button("history").getCurrentTextColor();
                Bitmap start = image(tabs);
                tabs.button("history").performClick(); layout(page, 360);
                assertTrue(tabs.button("history").isSelected()); assertFalse(tabs.button("changes").isSelected());
                assertEquals("The marker starts at its previous position", first, markerLeft(tabs, ui));
                ValueAnimator animation = ReflectionHelpers.getField(tabs, "animation"); assertNotNull(animation);
                animation.setCurrentPlayTime(80);
                int middleLeft = markerLeft(tabs, ui), target = tabs.button("history").getLeft();
                assertTrue("The marker moves between tabs", middleLeft > first && middleLeft < target);
                if (dark) { assertNotEquals(color, tabs.button("history").getCurrentTextColor()); assertNotEquals(tabs.ui.text, tabs.button("history").getCurrentTextColor()); }
                Bitmap middle = image(tabs); animation.end(); assertAligned(tabs, ui, "history");
                assertEquals("Selection animates to the calibrated text role, not the scrollbar thumb", tabs.ui.text, tabs.button("history").getCurrentTextColor());
                Bitmap end = image(tabs);
                try { screenshot(start, middle, end, size.name().toLowerCase(java.util.Locale.ROOT) + "-" + (dark ? "dark" : "light")); }
                finally { start.recycle(); middle.recycle(); end.recycle(); }
            }
    }

    @Test public void rapidReversalContinuesFromThePaintedPositionAndResizeAndDetachSettleSelection() {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        try (ActivityController<Activity> activity = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(activity.get(), true, "en"); FrameLayout page = new FrameLayout(activity.get()); activity.get().setContentView(page);
            NativeTabs tabs = tabs(ui, page, NativeTabs.Size.COMPACT);
            tabs.button("history").performClick(); layout(page, 360);
            ValueAnimator outgoing = ReflectionHelpers.getField(tabs, "animation"); outgoing.setCurrentPlayTime(65);
            int middle = markerLeft(tabs, ui);
            tabs.button("changes").performClick(); layout(page, 360);
            assertFalse(outgoing.isRunning()); assertEquals(middle, markerLeft(tabs, ui));
            ValueAnimator returning = ReflectionHelpers.getField(tabs, "animation"); returning.setCurrentPlayTime(80);
            assertTrue(markerLeft(tabs, ui) < middle); returning.end(); assertAligned(tabs, ui, "changes");
            tabs.button("history").performClick(); layout(page, 360);
            layout(page, 240); assertAligned(tabs, ui, "history");
            tabs.button("changes").performClick(); layout(page, 240);
            ValueAnimator detached = ReflectionHelpers.getField(tabs, "animation"); assertNotNull(detached);
            page.removeView(tabs); assertFalse(detached.isRunning());
            page.addView(tabs); layout(page, 240); assertAligned(tabs, ui, "changes");
        }
    }

    @Test public void disabledSystemAnimationsSelectImmediately() {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        float previous = ReflectionHelpers.callStaticMethod(ValueAnimator.class, "getDurationScale");
        ReflectionHelpers.callStaticMethod(ValueAnimator.class, "setDurationScale", ReflectionHelpers.ClassParameter.from(float.class, 0f));
        try (ActivityController<Activity> activity = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(activity.get(), true, "en"); FrameLayout page = new FrameLayout(activity.get()); activity.get().setContentView(page);
            NativeTabs tabs = tabs(ui, page, NativeTabs.Size.COMPACT);
            tabs.button("history").performClick(); layout(page, 360); assertAligned(tabs, ui, "history");
            assertNull(ReflectionHelpers.getField(tabs, "animation")); assertEquals(tabs.ui.text, tabs.button("history").getCurrentTextColor());
        } finally { ReflectionHelpers.callStaticMethod(ValueAnimator.class, "setDurationScale", ReflectionHelpers.ClassParameter.from(float.class, previous)); }
    }

    @Test public void scrollingAndInterruptedSelectionsContinueFromThePaintedScreenPosition() {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        try (ActivityController<Activity> activity = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(activity.get(), true, "en");
            FrameLayout page = new FrameLayout(activity.get()); activity.get().setContentView(page);
            NativeTabs tabs = new NativeTabs(ui, "Servers");
            tabs.addTab("changes", "Home Dev", () -> tabs.select("changes"));
            for (int i = 1; i < 8; i++) {
                String key = "server-" + i;
                tabs.addTab(key, "Server " + i, () -> tabs.select(key));
            }
            tabs.select("changes"); page.addView(tabs); layout(page, 240);
            int before = markerLeft(tabs, ui) - tabs.scroll.getScrollX();
            tabs.button("server-2").performClick(); layout(page, 240);
            assertTrue("The later tab is revealed", tabs.scroll.getScrollX() > 0);
            assertEquals("Scroll reveal does not displace the first animation frame", before,
                    markerLeft(tabs, ui) - tabs.scroll.getScrollX(), 1);
            ValueAnimator outgoing = ReflectionHelpers.getField(tabs, "animation"); assertNotNull(outgoing);
            outgoing.setCurrentPlayTime(40);
            int middle = markerLeft(tabs, ui) - tabs.scroll.getScrollX();
            tabs.button("server-1").performClick(); layout(page, 240);
            assertEquals("Interrupted selection continues from the painted position", middle,
                    markerLeft(tabs, ui) - tabs.scroll.getScrollX(), 1);
            ValueAnimator returning = ReflectionHelpers.getField(tabs, "animation"); assertNotNull(returning); returning.end();
            before = markerLeft(tabs, ui) - tabs.scroll.getScrollX();
            tabs.button("changes").performClick(); layout(page, 240);
            assertEquals("Returning to the first tab preserves the starting screen position", before,
                    markerLeft(tabs, ui) - tabs.scroll.getScrollX(), 1);
            ValueAnimator home = ReflectionHelpers.getField(tabs, "animation"); assertNotNull(home);
            int previous = before;
            for (int time : new int[]{30, 60, 100, 160, 220}) {
                home.setCurrentPlayTime(time);
                int current = markerLeft(tabs, ui) - tabs.scroll.getScrollX();
                assertTrue("The indicator moves toward home without reversing", current <= previous + 1);
                previous = current;
            }
            home.end(); assertAligned(tabs, ui, "changes");
        }
    }
}
