package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.view.View;
import android.widget.LinearLayout;
import java.util.HashMap;
import java.util.Map;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeChatLinkStateTest {
    private NativeChatLink row(NativeUi ui, boolean selected) throws Exception {
        JSONObject chat = new JSONObject().put("id", selected ? "selected" : "ordinary")
                .put("title", "会话").put("backend", "codex").put("status", "completed");
        return new NativeChatLink(ui, chat, false, selected, "", id -> new JSONObject(), () -> {});
    }

    private void assertBackground(NativeChatLink row, NativeUi ui, int expected) {
        int width = ui.dp(320), height = ui.dp(48);
        row.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY),
                View.MeasureSpec.makeMeasureSpec(height, View.MeasureSpec.EXACTLY));
        row.layout(0, 0, width, height);
        Bitmap image = Bitmap.createBitmap(width, height, Bitmap.Config.ARGB_8888);
        try {
            row.draw(new Canvas(image));
            // 在左侧留白中取色，避开文字、图标和圆角的抗锯齿边缘。
            assertEquals("会话行应绘制当前状态的背景", expected, image.getPixel(ui.dp(4), height / 2));
        } finally { image.recycle(); }
    }

    private void assertState(NativeChatLink row, int state) {
        boolean present = false;
        for (int value : row.getDrawableState()) if (value == state) present = true;
        assertTrue("会话行应接收自身或打开按钮的交互状态", present);
    }

    private void assertStates(NativeChatLink row, NativeUi ui, WebPalette palette) {
        int background = row.isSelected() ? palette.selected : 0;
        int interaction = row.isSelected() ? palette.selected : palette.hover;
        assertBackground(row, ui, background);
        for (View target : new View[] {row, row.open}) {
            target.setHovered(true); assertState(row, android.R.attr.state_hovered);
            assertBackground(row, ui, interaction);
            target.setPressed(true); assertState(row, android.R.attr.state_pressed);
            assertBackground(row, ui, interaction);
            target.setHovered(false);
            assertBackground(row, ui, interaction);
            target.setPressed(false);
            assertBackground(row, ui, background);
        }
        row.setEnabled(false); assertBackground(row, ui, background);
        row.setEnabled(true); assertBackground(row, ui, background);
    }

    @Test public void selectedBackgroundWinsOverRowAndOpenInteractionWithoutAppearanceBinding() throws Exception {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        for (boolean dark : new boolean[] {false, true})
            try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
                NativeUi ui = new NativeUi(controller.get(), dark, "en");
                for (boolean selected : new boolean[] {false, true}) {
                    NativeChatLink row = row(ui, selected);
                    controller.get().setContentView(row);
                    assertStates(row, ui, new WebPalette(dark));
                }
            }
    }

    private NativeAppearancePreferences preferences() {
        Map<String, String> values = new HashMap<>();
        return new NativeAppearancePreferences(new NativeAppearancePreferences.Storage() {
            public String read(String group) { return values.get(group); }
            public boolean save(String group, String value) { values.put(group, value); return true; }
        });
    }

    private void refresh(Activity activity, NativeAppearanceRuntime runtime, NativeAppearancePreferences preferences, String theme) {
        runtime.refresh(theme, new NativeTypographyPreferences.Snapshot("normal", 0), preferences.snapshot(),
                NativeAppearanceSystem.Signals.defaults(), activity.getResources().getConfiguration(),
                activity.getResources().getDisplayMetrics(), 320, "en");
    }

    @Test public void appearanceRepaintsAndNewRowsKeepSelectionWhileOpenIsHoveredAndPressed() throws Exception {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        for (boolean dark : new boolean[] {false, true})
            try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
                Activity activity = controller.get(); NativeUi ui = new NativeUi(activity, dark, "en");
                LinearLayout page = ui.column();
                NativeTypographyRuntime typography = new NativeTypographyRuntime();
                NativeAppearanceRuntime runtime = new NativeAppearanceRuntime(typography);
                NativeAppearancePreferences preferences = preferences();
                refresh(activity, runtime, preferences, dark ? "dark" : "light");
                try (NativeChatPresentation presentation = new NativeChatPresentation(page, ui, typography, runtime)) {
                    NativeChatLink selected = row(ui, true), ordinary = row(ui, false);
                    page.addView(selected); page.addView(ordinary); activity.setContentView(page);
                    assertStates(selected, ui, new WebPalette(dark));
                    assertStates(ordinary, ui, new WebPalette(dark));
                    selected.open.setHovered(true); selected.open.setPressed(true);
                    ordinary.open.setHovered(true); ordinary.open.setPressed(true);
                    String theme = dark ? "light" : "dark"; WebPalette palette = new WebPalette(!dark);
                    refresh(activity, runtime, preferences, theme);
                    assertBackground(selected, ui, palette.selected); assertBackground(ordinary, ui, palette.hover);
                    assertEquals(NativeAppearancePreferences.Update.SAVED,
                            preferences.update("layout", new JSONObject().put("corner_style", "rounded")));
                    refresh(activity, runtime, preferences, theme);
                    assertBackground(selected, ui, palette.selected); assertBackground(ordinary, ui, palette.hover);
                    selected.open.setHovered(false); selected.open.setPressed(false);
                    ordinary.open.setHovered(false); ordinary.open.setPressed(false);
                    assertStates(selected, ui, palette); assertStates(ordinary, ui, palette);
                    // 新建会话立即消费当前主题和圆角，不能等待下一次外观通知。
                    for (boolean active : new boolean[] {false, true}) {
                        NativeChatLink added = row(ui, active); page.addView(added);
                        assertStates(added, ui, palette);
                    }
                }
            }
    }
}
