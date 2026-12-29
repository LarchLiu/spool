package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.content.res.Configuration;
import android.graphics.drawable.ColorDrawable;
import android.os.Looper;
import android.text.Editable;
import android.text.Spanned;
import android.view.View;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.util.LinkedHashMap;
import java.util.Map;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, qualifiers = "w600dp-h800dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeThemeRuntimeTest {
    private static final int DISABLED_ICON_COLOR = 0xffbbbbb8;
    private static final class Storage implements NativeAppearancePreferences.Storage {
        final Map<String, String> values = new LinkedHashMap<>(); int writes;
        public String read(String group) { return values.get(group); }
        public boolean save(String group, String value) { writes++; values.put(group, value); return true; }
    }
    private void frame(View root) {
        for (int index = 0; index < 3; index++) {
            root.measure(View.MeasureSpec.makeMeasureSpec(600, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
            root.layout(0, 0, 600, 800); root.getViewTreeObserver().dispatchOnPreDraw(); Shadows.shadowOf(Looper.getMainLooper()).idle();
        }
    }
    private void assertIconPixels(NativeUi.IconButton button, int expected) {
        android.graphics.drawable.Drawable drawable = button.getDrawable();
        android.graphics.Rect bounds = new android.graphics.Rect(drawable.getBounds());
        android.graphics.Bitmap bitmap = android.graphics.Bitmap.createBitmap(32, 32, android.graphics.Bitmap.Config.ARGB_8888);
        try {
            drawable.setBounds(0, 0, 32, 32); drawable.draw(new android.graphics.Canvas(bitmap));
            int visible = 0;
            for (int y = 0; y < 32; y++) for (int x = 0; x < 32; x++) {
                int pixel = bitmap.getPixel(x, y);
                // Premultiplied antialiasing can round translucent RGB by one unit.
                if ((pixel >>> 24) != 255) continue;
                visible++;
                assertEquals("Rendered icon ink", expected & 0xffffff, pixel & 0xffffff);
            }
            assertTrue("The actual vector must render visible ink", visible > 0);
        } finally { drawable.setBounds(bounds); bitmap.recycle(); }
    }
    private void assertFrameBorder(View view, int expected) {
        assertTrue(view.getWidth() > 0 && view.getHeight() > 0);
        android.graphics.Bitmap bitmap = android.graphics.Bitmap.createBitmap(view.getWidth(), view.getHeight(), android.graphics.Bitmap.Config.ARGB_8888);
        try {
            view.draw(new android.graphics.Canvas(bitmap));
            assertEquals("The actual frame renders the semantic border", expected, bitmap.getPixel(view.getWidth() / 2, 0));
        } finally { bitmap.recycle(); }
    }
    private int buttonBackground(NativeUi.IconButton button) {
        return ((android.graphics.drawable.GradientDrawable) button.getBackground().getCurrent()).getColor().getDefaultColor();
    }
    private void assertComposerIcons(NativeUi ui, NativeUi.Composer composer, NativeUi.IconButton ordinaryMic,
            NativeAppearanceSnapshot snapshot) {
        int ink = snapshot.dark ? 0xffffffff : snapshot.palette.onPrimary;
        if (!snapshot.dark) {
            String foreground = String.format(java.util.Locale.ROOT, "#%06X", ink & 0xffffff);
            for (int background : new int[] {snapshot.palette.primary, snapshot.palette.primaryHover})
                assertTrue("浅色图标在正常和悬停背景上保持可辨识对比度",
                        NativePaletteColor.contrastRatio(foreground, String.format(java.util.Locale.ROOT, "#%06X", background & 0xffffff))
                                >= NativePaletteRules.minimumControlContrast);
        }
        assertEquals(snapshot.palette.onPrimary, ui.onPrimary);
        assertEquals("Text actions keep the global onPrimary contract", snapshot.palette.onPrimary,
                ui.button("Action", true, () -> {}).getCurrentTextColor());
        assertEquals("Theme refresh must retain the enabled primary ink", ink, composer.send.getImageTintList().getDefaultColor());
        assertIconPixels(composer.send, composer.send.isEnabled() ? ink : DISABLED_ICON_COLOR);
        for (String kind : new String[] {"send", "stop", "spinner", "mic"}) {
            composer.send.setEnabled(true); composer.send.setKind(kind);
            assertEquals(ink, composer.send.getImageTintList().getDefaultColor());
            assertIconPixels(composer.send, ink);
            composer.send.setEnabled(false);
            assertFalse(composer.send.isEnabled()); assertEquals(1f, composer.send.getAlpha(), 0f);
            assertEquals(snapshot.themePalette.color("--control-border-strong"), buttonBackground(composer.send));
            assertEquals("禁用主动作图标在明暗模式下保持相同灰色", DISABLED_ICON_COLOR,
                    composer.send.getImageTintList().getColorForState(composer.send.getDrawableState(), 0));
            assertIconPixels(composer.send, DISABLED_ICON_COLOR);
            composer.send.setKind(kind.equals("mic") ? "send" : "mic");
            assertIconPixels(composer.send, DISABLED_ICON_COLOR);
            composer.send.setKind(kind); assertIconPixels(composer.send, DISABLED_ICON_COLOR);
            composer.send.setEnabled(true);
            assertIconPixels(composer.send, ink);
            assertEquals(snapshot.palette.primary, buttonBackground(composer.send));
            composer.send.setPressed(true);
            assertEquals(snapshot.palette.primaryHover, buttonBackground(composer.send)); assertIconPixels(composer.send, ink);
            composer.send.setPressed(false); composer.send.setHovered(true);
            assertEquals(snapshot.palette.primaryHover, buttonBackground(composer.send)); assertIconPixels(composer.send, ink);
            composer.send.setHovered(false);
        }
        for (NativeUi.IconButton ordinary : new NativeUi.IconButton[] {composer.add, composer.voice, ordinaryMic}) {
            assertIconPixels(ordinary, snapshot.palette.muted);
            ordinary.setEnabled(false); assertEquals(.45f, ordinary.getAlpha(), .001f);
            assertIconPixels(ordinary, snapshot.palette.muted); ordinary.setEnabled(true);
        }
    }
    private void composerIconsFollowThemes(String binding) throws Exception {
        for (boolean initialDark : new boolean[] {false, true}) {
            try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
                Activity activity = controller.get();
                NativeAppearancePreferences preferences = new NativeAppearancePreferences(new Storage());
                assertEquals(NativeAppearancePreferences.Update.SAVED,
                        preferences.update("accessibility", new JSONObject().put("motion", "reduce")));
                // 两种变体故意使用非白色 onPrimary，验证深色主动作白色不影响全局前景。
                JSONObject colors = new JSONObject().put("background", "#000000").put("accent", "#FFFFFF");
                assertEquals(NativeAppearancePreferences.Update.SAVED, preferences.update("palette", new JSONObject().put("custom_colors",
                        new JSONObject().put("base", "spool").put("light", colors).put("dark", colors))));
                NativeTypographyRuntime typography = new NativeTypographyRuntime();
                NativeAppearanceRuntime runtime = new NativeAppearanceRuntime(typography);
                java.util.function.Function<Boolean, NativeAppearanceSnapshot> refresh = dark -> runtime.refresh(dark ? "dark" : "light",
                        new NativeTypographyPreferences.Snapshot("normal", 0), preferences.snapshot(), NativeAppearanceSystem.Signals.defaults(),
                        activity.getResources().getConfiguration(), activity.getResources().getDisplayMetrics(), 600, "en");
                NativeAppearanceSnapshot initial = refresh.apply(initialDark);
                NativeUi parent = new NativeUi(activity, initialDark, "en"); parent.appearanceRuntime = runtime;
                parent.refreshPresentation(initial, "en");
                LinearLayout root = parent.column(); activity.setContentView(root);
                try (NativeDomainPresentation domain = binding.equals("domain") ? new NativeDomainPresentation(parent, root) : null;
                     NativeChatPresentation chat = binding.equals("chat") ? new NativeChatPresentation(root, parent, typography, runtime) : null) {
                    NativeUi ui = domain == null ? parent : domain.ui;
                    NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, () -> {},
                            () -> {}, () -> {}, () -> {}, () -> {}, () -> {});
                    NativeUi.IconButton ordinaryMic = ui.icon("mic", "Microphone", () -> {});
                    if (chat != null) ui.chatIcon(ordinaryMic, 50, false);
                    else if (domain != null) NativeDomainPresentation.bindIcon(ui, ordinaryMic);
                    // Construction already owns the correct ink, before attachment or a theme event.
                    assertComposerIcons(ui, composer, ordinaryMic, initial);
                    root.addView(composer); root.addView(ordinaryMic); frame(root);
                    for (String style : new String[] {"spool", "paper", "mist", "forest", "graphite", "custom"}) {
                        assertNotEquals(NativeAppearancePreferences.Update.INVALID,
                                preferences.update("palette", new JSONObject().put("theme_style", style)));
                        for (boolean dark : new boolean[] {initialDark, !initialDark, initialDark}) {
                            composer.send.setEnabled(false);
                            NativeAppearanceSnapshot snapshot = refresh.apply(dark);
                            if (chat == null && domain == null) ui.refreshPresentation(snapshot, "en");
                            frame(root);
                            assertFalse(snapshot.themePalette.fallback);
                            int ink = snapshot.dark ? 0xffffffff : snapshot.palette.onPrimary;
                            if (style.equals("custom")) assertNotEquals(0xffffffff, snapshot.palette.onPrimary);
                            assertComposerIcons(ui, composer, ordinaryMic, snapshot);
                            // Local refresh must retain both disabled gray and immediate enabled restoration.
                            composer.send.setEnabled(false); NativeLocalPresentation.refresh(ui);
                            assertEquals(ink, composer.send.getImageTintList().getDefaultColor());
                            assertIconPixels(composer.send, DISABLED_ICON_COLOR);
                            assertEquals(snapshot.themePalette.color("--control-border-strong"), buttonBackground(composer.send));
                            composer.send.setEnabled(true);
                            assertIconPixels(composer.send, ink);
                            assertSame(composer, root.getChildAt(0));
                        }
                    }
                }
            }
        }
    }
    private android.graphics.Bitmap renderBackground(android.graphics.drawable.Drawable drawable, int width, int height, int... states) {
        drawable.setState(states);
        drawable.setBounds(0, 0, width, height);
        android.graphics.Bitmap bitmap = android.graphics.Bitmap.createBitmap(width, height, android.graphics.Bitmap.Config.ARGB_8888);
        drawable.draw(new android.graphics.Canvas(bitmap));
        return bitmap;
    }
    @Test public void focusOutlinesDefaultOffKeepThinBordersAndFollowUserAndSystemContrastLive() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            Activity activity = controller.get();
            for (boolean dark : new boolean[] {false, true}) {
                NativeAppearancePreferences preferences = new NativeAppearancePreferences(new Storage());
                NativeAppearanceRuntime runtime = new NativeAppearanceRuntime(new NativeTypographyRuntime());
                NativeUi ui = new NativeUi(activity, dark, "en"); ui.appearanceRuntime = runtime;
                android.graphics.drawable.Drawable[] focused = null, ordinary = null;
                // 默认关闭 → 用户开启 → 用户恢复默认 → 系统强制开启 → 系统恢复。
                for (int step = 0; step < 5; step++) {
                    assertNotEquals(NativeAppearancePreferences.Update.INVALID, preferences.update("accessibility",
                            new JSONObject().put("contrast", step == 1 ? "more" : "system")));
                    NativeAppearanceSnapshot snapshot = runtime.refresh(dark ? "dark" : "light", new NativeTypographyPreferences.Snapshot("normal", 0),
                            preferences.snapshot(), new NativeAppearanceSystem.Signals(false, step == 3, false, true, true, false),
                            activity.getResources().getConfiguration(), activity.getResources().getDisplayMetrics(), 600, "en");
                    ui.refreshPresentation(snapshot, "en");
                    assertEquals(step == 1 || step == 3, ui.moreContrast());
                    if (focused == null) {
                        focused = new android.graphics.drawable.Drawable[] {ui.states(ui.input, 8, ui.line, ui.controlActive, ui.soft),
                                ui.states(0, 8, 0, ui.controlActive, 0), ui.states(ui.primary, 8, 0, ui.primaryHover, ui.soft)};
                        ordinary = new android.graphics.drawable.Drawable[] {ui.states(ui.input, 8, ui.line, ui.controlActive, ui.soft),
                                ui.states(0, 8, 0, ui.controlActive, 0), ui.states(ui.primary, 8, 0, ui.primaryHover, ui.soft)};
                    }
                    // 本地颜色登记只能更新组件细边框，不能在普通模式重新引入焦点外圈。
                    NativeLocalPresentation.refresh(ui);
                    for (int index = 0; index < focused.length; index++) for (int extra : new int[] {0, android.R.attr.state_pressed, android.R.attr.state_hovered}) {
                        int[] focusStates = extra == 0 ? new int[] {android.R.attr.state_enabled, android.R.attr.state_focused}
                                : new int[] {android.R.attr.state_enabled, android.R.attr.state_focused, extra};
                        int[] normalStates = extra == 0 ? new int[] {android.R.attr.state_enabled} : new int[] {android.R.attr.state_enabled, extra};
                        android.graphics.Bitmap actual = renderBackground(focused[index], 80, 40, focusStates);
                        android.graphics.Bitmap expected = renderBackground(ordinary[index], 80, 40, normalStates);
                        try {
                            assertEquals("焦点只在无障碍显示开启时增加描边", !snapshot.moreContrast, actual.sameAs(expected));
                            if (index == 0 && !snapshot.moreContrast)
                                assertEquals("普通焦点仍保留组件细边框", snapshot.palette.line, actual.getPixel(40, 0));
                        } finally { actual.recycle(); expected.recycle(); }
                    }
                    android.graphics.Bitmap disabledFocus = renderBackground(focused[0], 80, 40, android.R.attr.state_focused);
                    android.graphics.Bitmap disabled = renderBackground(ordinary[0], 80, 40);
                    try { assertTrue("禁用态不绘制焦点强调", disabledFocus.sameAs(disabled)); }
                    finally { disabledFocus.recycle(); disabled.recycle(); }
                }
            }
        }
    }
    @Test public void selectedThemeCheckboxSwitchAndKeyboardKeepSemanticsWhenOutlinesToggle() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            Activity activity = controller.get();
            NativeAppearancePreferences preferences = new NativeAppearancePreferences(new Storage());
            NativeAppearanceRuntime runtime = new NativeAppearanceRuntime(new NativeTypographyRuntime());
            java.util.function.Supplier<NativeAppearanceSnapshot> refresh = () -> runtime.refresh("light", new NativeTypographyPreferences.Snapshot("normal", 0),
                    preferences.snapshot(), NativeAppearanceSystem.Signals.defaults(), activity.getResources().getConfiguration(), activity.getResources().getDisplayMetrics(), 600, "en");
            NativeUi parent = new NativeUi(activity, false, "en"); parent.appearanceRuntime = runtime; parent.refreshPresentation(refresh.get(), "en");
            LinearLayout root = parent.column(); activity.setContentView(root);
            try (NativeDomainPresentation domain = new NativeDomainPresentation(parent, root)) {
                NativeUi ui = domain.ui;
                java.util.concurrent.atomic.AtomicInteger clicks = new java.util.concurrent.atomic.AtomicInteger();
                android.widget.Button action = ui.button("Action", false, clicks::incrementAndGet);
                NativeThemeOption theme = ui.themeOption("Light", "sun", true, clicks::incrementAndGet);
                NativeCheckbox checkbox = new NativeCheckbox(ui); checkbox.setChecked(true);
                NativeSwitch toggle = new NativeSwitch(ui, "Enabled"); toggle.setChecked(true);
                NativeSelect select = new NativeSelect(ui, "Choice", "one", new String[] {"one"}, new String[] {"One"}, false, ignored -> {});
                root.addView(action); root.addView(theme, new LinearLayout.LayoutParams(120, 110)); root.addView(checkbox); root.addView(toggle); root.addView(select);
                frame(root);
                int height = theme.getHeight(), checkboxWidth = checkbox.getWidth(), padding = checkbox.getCompoundPaddingLeft();
                android.graphics.Bitmap switchView = android.graphics.Bitmap.createBitmap(toggle.getWidth(), toggle.getHeight(), android.graphics.Bitmap.Config.ARGB_8888);
                try {
                    toggle.draw(new android.graphics.Canvas(switchView)); toggle.draw(new android.graphics.Canvas(switchView));
                    assertFalse(toggle.isDirty()); NativeLocalPresentation.refresh(ui);
                    assertTrue("已绘制开关必须随共享外观刷新失效，不能只在手工 draw 时读到新外圈", toggle.isDirty());
                } finally { switchView.recycle(); }
                for (boolean more : new boolean[] {false, true, false}) {
                    assertNotEquals(NativeAppearancePreferences.Update.INVALID, preferences.update("accessibility", new JSONObject().put("contrast", more ? "more" : "system")));
                    NativeAppearanceSnapshot snapshot = refresh.get(); frame(root);
                    android.graphics.Bitmap tile = renderBackground(theme.getBackground(), 120, 110, android.R.attr.state_enabled);
                    android.graphics.Bitmap glyph = renderBackground(checkbox.getButtonDrawable(), 24, 24, android.R.attr.state_enabled, android.R.attr.state_focused);
                    android.graphics.Bitmap switchFocus = renderBackground(toggle.getBackground(), 80, 40, android.R.attr.state_enabled, android.R.attr.state_focused);
                    try {
                        assertEquals("选中卡片的普通细边框不使用强调色", more ? snapshot.palette.primary : NativeDomainPresentation.color(snapshot, "border"), tile.getPixel(60, 0));
                        assertEquals("选中背景保留", snapshot.palette.soft, tile.getPixel(60, 55));
                        assertEquals("勾选标记保留", View.VISIBLE, theme.getChildAt(2).getVisibility());
                        assertEquals("复选框只在无障碍模式绘制外侧焦点环", more, (glyph.getPixel(1, 12) >>> 24) != 0);
                        assertEquals("开关只在无障碍模式绘制焦点环", more, (switchFocus.getPixel(40, 0) >>> 24) != 0);
                    } finally { tile.recycle(); glyph.recycle(); switchFocus.recycle(); }
                    assertTrue(theme.isSelected()); assertTrue(checkbox.isChecked()); assertTrue(toggle.isChecked());
                    assertEquals(height, theme.getHeight()); assertEquals(checkboxWidth, checkbox.getWidth()); assertEquals(padding, checkbox.getCompoundPaddingLeft());
                    Object viewRoot = org.robolectric.util.ReflectionHelpers.callInstanceMethod(root, "getViewRootImpl");
                    org.robolectric.util.ReflectionHelpers.callInstanceMethod(viewRoot, "ensureTouchMode",
                            org.robolectric.util.ReflectionHelpers.ClassParameter.from(boolean.class, false));
                    for (View control : new View[] {action, theme, checkbox, toggle, select}) {
                        assertTrue("关闭外圈不关闭键盘焦点", control.isFocusable());
                        assertTrue(control.getClass().getSimpleName(), control.requestFocus()); assertTrue(control.hasFocus());
                    }
                    assertTrue(action.requestFocus());
                    action.dispatchKeyEvent(new android.view.KeyEvent(android.view.KeyEvent.ACTION_DOWN, android.view.KeyEvent.KEYCODE_SPACE));
                    action.dispatchKeyEvent(new android.view.KeyEvent(android.view.KeyEvent.ACTION_UP, android.view.KeyEvent.KEYCODE_SPACE));
                    assertTrue(checkbox.requestFocus());
                    checkbox.dispatchKeyEvent(new android.view.KeyEvent(android.view.KeyEvent.ACTION_DOWN, android.view.KeyEvent.KEYCODE_SPACE));
                    checkbox.dispatchKeyEvent(new android.view.KeyEvent(android.view.KeyEvent.ACTION_UP, android.view.KeyEvent.KEYCODE_SPACE));
                    assertFalse("空格仍切换复选框", checkbox.isChecked()); checkbox.setChecked(true);
                }
                assertEquals(3, clicks.get());
            }
        }
    }
    @Test public void chatComposerPrimaryIconsFollowThemesWithoutChangingOtherControls() throws Exception {
        composerIconsFollowThemes("chat");
    }
    @Test public void domainComposerPrimaryIconsFollowThemesWithoutChangingOtherControls() throws Exception {
        composerIconsFollowThemes("domain");
    }
    @Test public void unboundComposerPrimaryIconsFollowThemesWithoutChangingOtherControls() throws Exception {
        composerIconsFollowThemes("legacy");
    }
    @Test public void ordinaryFieldBordersFollowFramesLiveWhileCustomBordersAndAccessibleFocusStayIntact() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            Activity activity = controller.get();
            NativeAppearancePreferences preferences = new NativeAppearancePreferences(new Storage());
            NativeAppearanceRuntime runtime = new NativeAppearanceRuntime(new NativeTypographyRuntime());
            java.util.function.Function<Boolean, NativeAppearanceSnapshot> refresh = dark -> runtime.refresh(dark ? "dark" : "light",
                    new NativeTypographyPreferences.Snapshot("normal", 0), preferences.snapshot(), NativeAppearanceSystem.Signals.defaults(),
                    activity.getResources().getConfiguration(), activity.getResources().getDisplayMetrics(), 600, "en");
            NativeUi parent = new NativeUi(activity, false, "en"); parent.appearanceRuntime = runtime;
            parent.refreshPresentation(refresh.apply(false), "en");
            LinearLayout root = parent.column(); activity.setContentView(root);
            EditText local = parent.field("Local field", false);
            android.graphics.drawable.Drawable localBackground = local.getBackground();
            root.addView(local, new LinearLayout.LayoutParams(-1, 60));
            try (NativeDomainPresentation domain = new NativeDomainPresentation(parent, root)) {
                EditText bound = domain.field("Domain field", false);
                bound.setSingleLine(false);
                bound.setInputType(android.text.InputType.TYPE_CLASS_TEXT | android.text.InputType.TYPE_TEXT_FLAG_MULTI_LINE);
                bound.setText("unsent\ndraft"); bound.setSelection(1, 4); Editable draft = bound.getText();
                root.addView(bound, new LinearLayout.LayoutParams(-1, 60));
                for (String style : new String[] {"spool", "paper", "mist", "forest", "graphite"}) {
                    assertNotEquals(NativeAppearancePreferences.Update.INVALID,
                            preferences.update("palette", new JSONObject().put("theme_style", style)));
                    for (boolean dark : new boolean[] {false, true}) {
                        NativeAppearanceSnapshot snapshot = refresh.apply(dark);
                        parent.refreshPresentation(snapshot, "en"); frame(root);
                        for (EditText field : new EditText[] {local, bound}) {
                            field.clearFocus(); field.setEnabled(true);
                            assertFrameBorder(field, snapshot.palette.borderStrong);
                            field.setEnabled(false); assertFrameBorder(field, snapshot.palette.borderStrong);
                            field.setEnabled(true);
                        }
                        assertSame(localBackground, local.getBackground()); assertSame(draft, bound.getText());
                        assertEquals("unsent\ndraft", draft.toString()); assertEquals(1, bound.getSelectionStart()); assertEquals(4, bound.getSelectionEnd());
                        assertNotEquals(snapshot.palette.borderStrong, snapshot.themePalette.color("--control-border-strong"));
                    }
                }
                assertEquals(NativeAppearancePreferences.Update.SAVED, preferences.update("palette", new JSONObject().put("theme_style", "custom")
                        .put("custom_colors", new JSONObject().put("base", "spool").put("light", new JSONObject().put("border", "#667788")))));
                for (boolean more : new boolean[] {false, true, false}) {
                    assertNotEquals(NativeAppearancePreferences.Update.INVALID,
                            preferences.update("accessibility", new JSONObject().put("contrast", more ? "more" : "system")));
                    NativeAppearanceSnapshot snapshot = refresh.apply(false); parent.refreshPresentation(snapshot, "en"); frame(root);
                    assertFalse(snapshot.themePalette.fallback); assertEquals(0xff667788, snapshot.palette.borderStrong);
                    for (EditText field : new EditText[] {local, bound}) {
                        android.graphics.drawable.Drawable background = field.getBackground();
                        android.graphics.Bitmap ordinary = renderBackground(background, 80, 40, android.R.attr.state_enabled);
                        android.graphics.Bitmap focused = renderBackground(background, 80, 40, android.R.attr.state_enabled, android.R.attr.state_focused);
                        try {
                            assertEquals(snapshot.palette.borderStrong, ordinary.getPixel(40, 0));
                            assertEquals("基础边框仍只占 1dp", snapshot.palette.input, ordinary.getPixel(40, 1));
                            assertEquals("自定义细边框不会在普通模式重引入焦点外圈", !more, ordinary.sameAs(focused));
                        } finally { ordinary.recycle(); focused.recycle(); background.setState(field.getDrawableState()); }
                    }
                }
            }
        }
    }
    @Test public void modelPermissionAndOrdinaryFramesUseTheSameLiveBorderWithoutChangingDisabledSend() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            Activity activity = controller.get();
            NativeAppearancePreferences preferences = new NativeAppearancePreferences(new Storage());
            NativeAppearanceRuntime runtime = new NativeAppearanceRuntime(new NativeTypographyRuntime());
            java.util.function.Function<Boolean, NativeAppearanceSnapshot> refresh = dark -> runtime.refresh(dark ? "dark" : "light",
                    new NativeTypographyPreferences.Snapshot("normal", 0), preferences.snapshot(), NativeAppearanceSystem.Signals.defaults(),
                    activity.getResources().getConfiguration(), activity.getResources().getDisplayMetrics(), 600, "en");
            NativeUi parent = new NativeUi(activity, false, "en"); parent.appearanceRuntime = runtime;
            parent.refreshPresentation(refresh.apply(false), "en");
            LinearLayout root = parent.column(); activity.setContentView(root);
            try (NativeDomainPresentation domain = new NativeDomainPresentation(parent, root)) {
                NativeUi ui = domain.ui;
                View ordinary = ui.column(); domain.surface(ordinary, "elevated", 12, true);
                root.addView(ordinary, new LinearLayout.LayoutParams(-1, 64));
                NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, () -> {});
                root.addView(composer, new LinearLayout.LayoutParams(-1, -2));
                NativePopover model = NativePopover.model(ui), permission = NativePopover.permission(ui);
                try (NativeDomainPresentation modelPresentation = model.presentation;
                     NativeDomainPresentation permissionPresentation = permission.presentation) {
                    for (NativePopover menu : new NativePopover[] {model, permission}) {
                        menu.content.addView(menu.presentation.label("Choice", "text.ui"));
                        root.addView((View) menu.panel().getParent(), new LinearLayout.LayoutParams(-1, 100));
                    }
                    for (String style : new String[] {"spool", "paper"}) {
                        assertNotEquals(NativeAppearancePreferences.Update.INVALID,
                                preferences.update("palette", new JSONObject().put("theme_style", style)));
                        for (boolean more : new boolean[] {false, true}) {
                            assertNotEquals(NativeAppearancePreferences.Update.INVALID,
                                    preferences.update("accessibility", new JSONObject().put("contrast", more ? "more" : "system")));
                            for (boolean dark : new boolean[] {false, true}) {
                                composer.send.setEnabled(false);
                                NativeAppearanceSnapshot snapshot = refresh.apply(dark); frame(root);
                                assertEquals(more, snapshot.moreContrast);
                                assertFrameBorder(model.panel(), snapshot.palette.borderStrong);
                                assertFrameBorder(permission.panel(), snapshot.palette.borderStrong);
                                assertFrameBorder(ordinary, snapshot.palette.borderStrong);
                                assertFrameBorder(composer.box, snapshot.palette.borderStrong);
                                assertEquals(snapshot.themePalette.color("--control-border-strong"), buttonBackground(composer.send));
                                if (!more) assertNotEquals(snapshot.palette.borderStrong, buttonBackground(composer.send));
                            }
                        }
                    }
                }
            }
        }
    }
    @Test public void mountedDomainAndChatKeepTheirNodesBuffersSelectionAndLayoutsWhenOnlyPaletteChanges() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            Activity activity = controller.get(); Storage storage = new Storage();
            NativeAppearancePreferences preferences = new NativeAppearancePreferences(storage);
            NativeTypographyRuntime typography = new NativeTypographyRuntime(); NativeAppearanceRuntime runtime = new NativeAppearanceRuntime(typography);
            Configuration config = new Configuration(activity.getResources().getConfiguration());
            java.util.function.Supplier<NativeAppearanceSnapshot> refresh = () -> runtime.refresh("light", new NativeTypographyPreferences.Snapshot("normal", 0),
                    preferences.snapshot(), NativeAppearanceSystem.Signals.defaults(), config, activity.getResources().getDisplayMetrics(), 600, "en");
            NativeAppearanceSnapshot initial = refresh.get();
            NativeUi parent = new NativeUi(activity, false, "en"); parent.appearanceRuntime = runtime; parent.refreshPresentation(initial, "en");
            LinearLayout root = parent.column(), domainRoot = parent.column(), chatRoot = parent.column();
            root.addView(domainRoot, new LinearLayout.LayoutParams(-1, -2)); root.addView(chatRoot, new LinearLayout.LayoutParams(-1, -2));
            activity.setContentView(root);
            try (NativeDomainPresentation domain = new NativeDomainPresentation(parent, domainRoot);
                 NativeChatPresentation chat = new NativeChatPresentation(chatRoot, parent, typography, runtime)) {
                TextView domainText = domain.label("Domain 日本語", "text.ui"), chatText = parent.text("Chat 原文", 14, parent.text);
                EditText domainInput = domain.field("Domain draft", false);
                NativeAutosizeInput chatInput = new NativeAutosizeInput(parent, "Chat draft", 16, 1.6f, 6);
                domainRoot.addView(domainText); domainRoot.addView(domainInput); chatRoot.addView(chatText); chatRoot.addView(chatInput);
                chat.text(chatText, "text.ui", false); chat.text(chatInput, "text.input", false);
                domain.surface(domainRoot, "sidebar", 0, false); chat.paint(chatRoot, next -> chatRoot.setBackgroundColor(next.palette.elevated));
                domainInput.setText("unsubmitted 日本語"); domainInput.setSelection(2, 7);
                chatInput.setText("chat draft 中文"); chatInput.setSelection(1, 5);
                Object composing = new Object(); chatInput.getText().setSpan(composing, 2, 6, Spanned.SPAN_COMPOSING | Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
                frame(root);
                // 正式宿主在首帧尺寸落定后也发布一次快照；测试不能把挂载前 width=0 的版本当稳定基线。
                initial = refresh.get(); frame(root); initial = refresh.get();
                Editable domainBuffer = domainInput.getText(), chatBuffer = chatInput.getText(); CharSequence domainLabel = domainText.getText(), chatLabel = chatText.getText();
                android.text.Layout domainLayout = domainText.getLayout(), chatLayout = chatText.getLayout(), inputLayout = chatInput.getLayout();
                int domainApplications = domain.typography.applications, chatApplications = chat.typography.applications;
                for (String style : new String[] {"paper", "mist", "graphite", "spool"}) {
                    assertEquals(NativeAppearancePreferences.Update.SAVED, preferences.update("palette", new JSONObject().put("theme_style", style)));
                    NativeAppearanceSnapshot next = refresh.get();
                    assertTrue(next.paletteChanged); assertFalse(next.typographyChanged); assertFalse(next.layoutChanged);
                    assertEquals(initial.typographyRevision, next.typographyRevision); assertEquals(initial.layoutRevision, next.layoutRevision);
                    assertSame(domainText, domainRoot.getChildAt(0)); assertSame(chatText, chatRoot.getChildAt(0));
                    assertSame(domainLabel, domainText.getText()); assertSame(chatLabel, chatText.getText());
                    assertSame(domainBuffer, domainInput.getText()); assertSame(chatBuffer, chatInput.getText());
                    assertEquals(2, domainInput.getSelectionStart()); assertEquals(7, domainInput.getSelectionEnd());
                    assertEquals(1, chatInput.getSelectionStart()); assertEquals(5, chatInput.getSelectionEnd());
                    assertEquals(2, chatBuffer.getSpanStart(composing)); assertEquals(6, chatBuffer.getSpanEnd(composing));
                    assertSame(domainLayout, domainText.getLayout()); assertSame(chatLayout, chatText.getLayout()); assertSame(inputLayout, chatInput.getLayout());
                    assertEquals(domainApplications, domain.typography.applications); assertEquals(chatApplications, chat.typography.applications);
                    assertEquals(next.palette.text, domainText.getCurrentTextColor()); assertEquals(next.palette.text, chatText.getCurrentTextColor());
                    assertEquals(next.palette.input, domain.ui.input); assertEquals(next.palette.header, parent.header);
                    assertEquals(next.palette.elevated, ((ColorDrawable) chatRoot.getBackground()).getColor());
                }
                NativeUi child = new NativeUi(activity, true, "en"); child.inherit(parent);
                assertFalse(child.dark); assertEquals(parent.primary, child.primary); assertEquals(parent.borderStrong, child.borderStrong);
            }
        }
    }
    @Test public void selectedTabsUseTextRatherThanTheThumbAliasOnAWhiteCustomDarkSurface() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            Activity activity = controller.get(); NativeAppearancePreferences preferences = new NativeAppearancePreferences(new Storage());
            assertEquals(NativeAppearancePreferences.Update.SAVED, preferences.update("palette", new JSONObject(
                    "{\"theme_style\":\"custom\",\"custom_colors\":{\"base\":\"spool\",\"dark\":{\"background\":\"#FFFFFF\",\"accent\":\"#000000\"}}}")));
            NativeAppearanceRuntime runtime = new NativeAppearanceRuntime(new NativeTypographyRuntime());
            NativeAppearanceSnapshot snapshot = runtime.refresh("dark", new NativeTypographyPreferences.Snapshot("normal", 0), preferences.snapshot(),
                    NativeAppearanceSystem.Signals.defaults(), activity.getResources().getConfiguration(), activity.getResources().getDisplayMetrics(), 600, "en");
            NativeUi ui = new NativeUi(activity, true, "en"); ui.appearanceRuntime = runtime; ui.refreshPresentation(snapshot, "en");
            LinearLayout root = ui.column(); activity.setContentView(root);
            NativeTabs tabs = new NativeTabs(ui, "Views"); tabs.addTab("first", "First", () -> tabs.select("first"));
            tabs.addTab("second", "Second", () -> tabs.select("second")); tabs.select("first"); root.addView(tabs); frame(root);
            assertNotEquals("夹具必须能区分拇指与文字语义", snapshot.palette.thumb, snapshot.palette.text);
            assertEquals(snapshot.palette.text, tabs.button("first").getCurrentTextColor());
            assertTrue(NativePaletteColor.contrastRatio(String.format(java.util.Locale.ROOT, "#%06X", tabs.button("first").getCurrentTextColor() & 0xffffff),
                    snapshot.themePalette.colors.get("--sidebar")) >= 4.5);
            tabs.select("second"); frame(root); Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(250)); frame(root);
            assertEquals(snapshot.palette.text, tabs.button("second").getCurrentTextColor());
            for (boolean more : new boolean[] {false, true, false}) {
                assertNotEquals(NativeAppearancePreferences.Update.INVALID, preferences.update("accessibility", new JSONObject().put("contrast", more ? "more" : "system")));
                runtime.refresh("dark", new NativeTypographyPreferences.Snapshot("normal", 0), preferences.snapshot(), NativeAppearanceSystem.Signals.defaults(),
                        activity.getResources().getConfiguration(), activity.getResources().getDisplayMetrics(), 600, "en");
                frame(root);
                android.graphics.drawable.Drawable indicator = org.robolectric.util.ReflectionHelpers.getField(tabs, "indicator");
                android.graphics.Bitmap rendered = renderBackground(indicator, 80, 40);
                try {
                    assertEquals("暗色选中指示器的额外描边也遵循共享无障碍设置", !more, rendered.getPixel(40, 0) == rendered.getPixel(40, 20));
                } finally { rendered.recycle(); }
                assertTrue(tabs.button("second").isSelected());
            }
        }
    }
    @Test public void invalidSavedVariantFallsBackButNewUpdatesAndDraftCommitsDoNotWriteOrPublish() throws Exception {
        Storage storage = new Storage();
        JSONObject bad = new JSONObject("{\"base\":\"paper\",\"light\":{\"background\":\"#FFFFFF\",\"text\":\"#FFFFFF\"},\"dark\":{\"background\":\"#000000\",\"accent\":\"#FFFFFF\",\"text\":\"#FFFFFF\"}}");
        storage.values.put("palette", new JSONObject().put("version", 1).put("palette", new JSONObject().put("theme_style", "custom").put("custom_colors", bad)).toString());
        NativeAppearancePreferences preferences = new NativeAppearancePreferences(storage);
        String original = preferences.snapshot().json().toString(); long sequence = preferences.snapshot().sequence;
        assertTrue(NativeThemePalette.resolve(preferences.snapshot(), false, false, false).fallback);
        assertFalse(NativeThemePalette.resolve(preferences.snapshot(), true, false, false).fallback);
        assertEquals(original, preferences.snapshot().json().toString());
        assertEquals(NativeAppearancePreferences.Update.INVALID, preferences.update("palette", new JSONObject().put("custom_colors", bad)));
        assertEquals(0, storage.writes); assertEquals(sequence, preferences.snapshot().sequence);
        assertEquals(NativeAppearancePreferences.Update.SAVED, preferences.update("palette", new JSONObject().put("theme_style", "spool")));
        int writes = storage.writes; sequence = preferences.snapshot().sequence;
        // 即使当前使用内置，新增保存的 custom_colors 仍必须同时通过两变体。
        assertEquals(NativeAppearancePreferences.Update.INVALID, preferences.update("palette", new JSONObject().put("custom_colors", bad)));
        try (NativeAppearancePreferences.Draft draft = preferences.draft("palette")) {
            assertEquals(NativeAppearancePreferences.Update.SAVED, draft.update(new JSONObject().put("theme_style", "custom").put("custom_colors", bad)));
            assertTrue(NativeThemePalette.resolve(draft.preview(), false, false, false).fallback);
            assertEquals(NativeAppearancePreferences.Update.INVALID, draft.commit(false));
            assertEquals("custom", draft.preview().value("palette", "theme_style"));
        }
        assertEquals(writes, storage.writes); assertEquals(sequence, preferences.snapshot().sequence);
        assertEquals("spool", preferences.snapshot().value("palette", "theme_style"));
    }
}
