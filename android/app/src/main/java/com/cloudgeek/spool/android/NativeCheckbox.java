package com.cloudgeek.spool.android;

import android.graphics.Canvas;
import android.graphics.ColorFilter;
import android.graphics.Paint;
import android.graphics.PixelFormat;
import android.graphics.drawable.Drawable;
import android.graphics.drawable.InsetDrawable;
import android.widget.CheckBox;
import androidx.core.graphics.ColorUtils;
import java.util.function.BooleanSupplier;

/** App checkbox: a shared glyph with native CheckBox interaction and accessibility. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeCheckbox extends CheckBox {
    static final int INLINE_SIZE = 13;
    static final int FOCUS_OUTSET = 4;
    private static final int SIZE = 16;

    NativeCheckbox(NativeUi ui) {
        super(ui.context);
        setDefaultFocusHighlightEnabled(false);
        ui.typography(this, 12, ui.text, 400);
        setBackground(null);
        setButtonTintList(null);
        setMinWidth(0); setMinimumWidth(0); setMinHeight(0); setMinimumHeight(0);
        setPadding(0, 0, 0, 0);
        int inset = ui.dp(FOCUS_OUTSET);
        setButtonDrawable(new InsetDrawable(glyph(ui, SIZE, this::isChecked, false), inset));
        ui.buttonKeys(this);
        NativeDomainPresentation.bindText(ui, this, "text.ui");
    }

    static Drawable inlineGlyph(NativeUi ui, BooleanSupplier checked) {
        return glyph(ui, INLINE_SIZE, checked, true);
    }

    private static Drawable glyph(NativeUi ui, int size, BooleanSupplier checked, boolean readOnly) {
        return new Drawable() {
            final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
            final Drawable tick = NativeIcons.drawable(ui.context, "check", 0xffffffff, ui.dp(size - 2));
            int focus() { return ColorUtils.blendARGB(ui.surface, ui.primary, .74f); }
            boolean enabled, focused, hovered, pressed;

            @Override public int getIntrinsicWidth() { return ui.dp(size); }
            @Override public int getIntrinsicHeight() { return ui.dp(size); }
            @Override public boolean isStateful() { return true; }
            @Override protected boolean onStateChange(int[] states) {
                enabled = focused = hovered = pressed = false;
                for (int state : states) {
                    if (state == android.R.attr.state_enabled) enabled = true;
                    if (state == android.R.attr.state_focused) focused = true;
                    if (state == android.R.attr.state_hovered) hovered = true;
                    if (state == android.R.attr.state_pressed) pressed = true;
                }
                invalidateSelf(); return true;
            }
            @Override protected void onBoundsChange(android.graphics.Rect bounds) {
                int inset = ui.dp(1);
                tick.setBounds(bounds.left + inset, bounds.top + inset, bounds.right - inset, bounds.bottom - inset);
            }
            @Override public void draw(Canvas canvas) {
                int save = canvas.save();
                if (!readOnly && !enabled) {
                    canvas.saveLayerAlpha(getBounds().left, getBounds().top, getBounds().right, getBounds().bottom, 128);
                }
                int transform = canvas.save();
                canvas.translate(getBounds().left, getBounds().top);
                canvas.scale(getBounds().width() / (float) size, getBounds().height() / (float) size);
                boolean selected = checked.getAsBoolean();
                int fill = selected ? enabled && pressed ? ui.primaryHover : ui.primary : ui.input;
                int edge = selected ? fill : enabled && (hovered || pressed) ? ui.primary : ui.muted;
                paint.setStyle(Paint.Style.FILL); paint.setColor(fill);
                float radius = NativeDomainPresentation.corner(ui, 4);
                canvas.drawRoundRect(0, 0, size, size, radius, radius, paint);
                paint.setStyle(Paint.Style.STROKE); paint.setStrokeWidth(1); paint.setColor(edge);
                canvas.drawRoundRect(.5f, .5f, size - .5f, size - .5f, Math.max(0, radius - .5f), Math.max(0, radius - .5f), paint);
                if (!readOnly && enabled && focused && ui.moreContrast()) {
                    paint.setStrokeWidth(2); paint.setColor(focus());
                    canvas.drawRoundRect(-3, -3, size + 3, size + 3, radius + 3, radius + 3, paint);
                }
                canvas.restoreToCount(transform);
                if (selected) tick.draw(canvas);
                canvas.restoreToCount(save);
            }
            @Override public void setAlpha(int alpha) {}
            @Override public void setColorFilter(ColorFilter filter) {}
            @Override public int getOpacity() { return PixelFormat.TRANSLUCENT; }
        };
    }
}
