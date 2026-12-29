package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.content.Context;
import android.graphics.drawable.GradientDrawable;
import android.text.Editable;
import android.view.inputmethod.BaseInputConnection;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.TextView;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
public class NativeLocalPresentationTest {
    @Test public void onlyMarkedProductTextChangesAndLateLabelsUseTheCurrentLocale() {
        Context context = RuntimeEnvironment.getApplication();
        NativeUi ui = new NativeUi(context, false, "en");
        LinearLayout root = ui.column();
        String cached = ui.t("Close");
        TextView product = ui.text(cached, 14, ui.text);
        TextView user = ui.text(new String(cached), 14, ui.text);
        TextView custom = ui.text(ui.label("Product only", "产品文案"), 14, ui.text);
        TextView composed = ui.text(NativeLocalPresentation.compose(ui, cached, " · ", new String(cached)), 14, ui.text);
        EditText input = ui.field(ui.t("Close"), false);
        input.setText(cached); input.setSelection(1, 3);
        android.view.inputmethod.InputConnection connection = input.onCreateInputConnection(new android.view.inputmethod.EditorInfo());
        assertNotNull(connection); assertTrue(connection.setComposingRegion(0, 4));
        assertEquals(0, BaseInputConnection.getComposingSpanStart(input.getText()));
        assertEquals(4, BaseInputConnection.getComposingSpanEnd(input.getText()));
        Editable editable = input.getText();
        NativeAutosizeInput autosize = new NativeAutosizeInput(ui, cached, 16, 1.65f, 6);
        autosize.setHint(ui.t("Settings"));
        autosize.measure(android.view.View.MeasureSpec.makeMeasureSpec(300, android.view.View.MeasureSpec.EXACTLY),
                android.view.View.MeasureSpec.makeMeasureSpec(180, android.view.View.MeasureSpec.AT_MOST));
        root.addView(autosize);
        root.addView(product); root.addView(user); root.addView(custom); root.addView(composed); root.addView(input);
        root.setContentDescription(ui.t("Close"));
        root.setTooltipText(NativeLocalPresentation.compose(ui, ui.t("Close"), " · ", new String(cached)));
        product.setTooltipText(ui.t("Close")); user.setTooltipText(new String(cached));
        ui.refreshPresentation(true, "zh-CN");
        assertEquals(NativeText.translate("Close", "zh-CN"), product.getText().toString());
        assertEquals("Close", user.getText().toString()); assertEquals("产品文案", custom.getText().toString());
        assertEquals(NativeText.translate("Close", "zh-CN") + " · Close", composed.getText().toString());
        assertEquals(NativeText.translate("Close", "zh-CN"), input.getHint().toString());
        assertEquals(NativeText.translate("Settings", "zh-CN"), autosize.getHint().toString());
        assertEquals(NativeText.translate("Close", "zh-CN"), root.getContentDescription().toString());
        assertEquals(NativeText.translate("Close", "zh-CN") + " · Close", root.getTooltipText().toString());
        assertEquals(NativeText.translate("Close", "zh-CN"), product.getTooltipText().toString());
        assertEquals("Close", user.getTooltipText().toString());
        assertSame(editable, input.getText()); assertEquals("Close", editable.toString());
        assertEquals(1, input.getSelectionStart()); assertEquals(3, input.getSelectionEnd());
        assertEquals(0, BaseInputConnection.getComposingSpanStart(editable)); assertEquals(4, BaseInputConnection.getComposingSpanEnd(editable));
        TextView late = ui.text(cached, 14, ui.text);
        assertEquals(NativeText.translate("Close", "zh-CN"), late.getText().toString());
        product.setText("Changed by business");
        String raw = new String(NativeText.translate("Close", "zh-CN"));
        product.setTooltipText(raw);
        // 平台 setter 会忽略同内容覆盖；先清空，确认原文 identity 确实写入后再切换语言。
        root.setContentDescription(null); root.setContentDescription(raw);
        input.setHint(null); input.setHint(raw);
        assertSame(raw, root.getContentDescription()); assertSame(raw, input.getHint());
        ui.refreshPresentation(false, "ja");
        assertEquals("Changed by business", product.getText().toString());
        assertEquals(raw, product.getTooltipText().toString());
        assertEquals(raw, root.getContentDescription().toString()); assertEquals(raw, input.getHint().toString());
        assertEquals(NativeText.translate("Close", "ja") + " · Close", root.getTooltipText().toString());
        assertEquals(NativeText.translate("Close", "ja"), late.getText().toString());
        assertEquals("Product only", custom.getText().toString());
    }

    @Test public void explicitLocaleRendererSkipsPaletteUpdatesAndResumesAfterReattachment() {
        try (var controller = org.robolectric.Robolectric.buildActivity(android.app.Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            LinearLayout root = ui.column(); controller.get().setContentView(root);
            TextView formatted = ui.text("COMMAND", 14, ui.text);
            java.util.concurrent.atomic.AtomicInteger renders = new java.util.concurrent.atomic.AtomicInteger();
            NativeLocalPresentation.onLocaleChange(ui, formatted, () -> {
                renders.incrementAndGet(); formatted.setText(ui.t("Command").toUpperCase(java.util.Locale.ROOT));
            });
            root.addView(formatted);
            ui.refreshPresentation(true, "en"); assertEquals(0, renders.get());
            ui.refreshPresentation(true, "zh-CN");
            assertEquals(1, renders.get()); assertEquals(ui.t("Command"), formatted.getText().toString());
            root.removeView(formatted);
            ui.refreshPresentation(false, "ja"); assertEquals(1, renders.get());
            root.addView(formatted);
            assertEquals(2, renders.get()); assertEquals(ui.t("Command"), formatted.getText().toString());
            ui.refreshPresentation(true, "ja"); assertEquals(2, renders.get());
        }
    }

    @Test public void atmosphereCachesRefreshAtTheSameBoundsWithoutReplacingTheDrawable() {
        for (boolean story : new boolean[] {false, true}) {
            NativeUi ui = new NativeUi(RuntimeEnvironment.getApplication(), false, "en");
            android.graphics.drawable.Drawable drawable = story ? ui.storyBackground() : ui.workspaceBackground();
            drawable.setBounds(0, 0, 80, 80);
            android.graphics.Bitmap actual = android.graphics.Bitmap.createBitmap(80, 80, android.graphics.Bitmap.Config.ARGB_8888);
            android.graphics.Bitmap expected = android.graphics.Bitmap.createBitmap(80, 80, android.graphics.Bitmap.Config.ARGB_8888);
            try {
                drawable.draw(new android.graphics.Canvas(actual));
                ui.refreshPresentation(true, "en");
                drawable.draw(new android.graphics.Canvas(actual));
                NativeUi current = new NativeUi(RuntimeEnvironment.getApplication(), true, "en");
                android.graphics.drawable.Drawable reference = story ? current.storyBackground() : current.workspaceBackground();
                reference.setBounds(0, 0, 80, 80); reference.draw(new android.graphics.Canvas(expected));
                assertTrue("同 bounds 的存活背景应与当前主题的新背景一致", actual.sameAs(expected));
            } finally { actual.recycle(); expected.recycle(); }
        }
    }

    @Test public void generatedSlotsRefreshButAmbiguousColorsAreNotGuessed() {
        NativeUi ui = new NativeUi(RuntimeEnvironment.getApplication(), false, "en");
        TextView text = ui.text("User", 14, ui.text);
        android.widget.ImageView icon = ui.decorativeIcon("people", 14);
        android.widget.ImageView owned = ui.decorativeIcon("people", 14);
        owned.setImageTintList(android.content.res.ColorStateList.valueOf(0xff112233));
        GradientDrawable background = ui.shape(ui.sidebar, 8, ui.borderStrong);
        GradientDrawable ambiguous = ui.shape(ui.surface, 8, 0);
        int previous = ambiguous.getColor().getDefaultColor();
        ui.refreshPresentation(true, "en");
        WebPalette dark = new WebPalette(true);
        assertEquals(dark.text, ui.text); assertEquals(dark.elevated, ui.elevated);
        assertEquals(dark.text, text.getCurrentTextColor());
        assertEquals(dark.muted, icon.getImageTintList().getDefaultColor());
        assertEquals(0xff112233, owned.getImageTintList().getDefaultColor());
        assertEquals(dark.sidebar, background.getColor().getDefaultColor());
        // surface/elevated 在浅色可能同色，不能选中任意一个深色槽。
        if (new WebPalette(false).surface == new WebPalette(false).elevated && dark.surface != dark.elevated)
            assertEquals(previous, ambiguous.getColor().getDefaultColor());
        ui.refreshPresentation(false, "en");
        WebPalette light = new WebPalette(false);
        assertEquals(light.text, text.getCurrentTextColor());
        assertEquals(light.muted, icon.getImageTintList().getDefaultColor());
        assertEquals(0xff112233, owned.getImageTintList().getDefaultColor());
        assertEquals(light.sidebar, background.getColor().getDefaultColor());
    }
}
