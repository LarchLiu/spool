package com.cloudgeek.spool.android;

import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.Path;
import android.graphics.drawable.GradientDrawable;
import android.view.Gravity;
import android.view.ViewParent;
import android.widget.LinearLayout;
import android.widget.SeekBar;
import android.widget.TextView;
import java.util.function.IntFunction;

/** Web's 22px range track, 24px thumb and tick geometry, with native keyboard/a1y handling. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeReasoningSlider extends SeekBar {
    private final NativeUi ui;
    private final NativeDomainPresentation chrome;
    private final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Path track = new Path();
    private TextView valueLabel;
    private ViewParent lockedParent;

    private void lockParentTouch() {
        lockedParent = getParent();
        if (lockedParent != null) lockedParent.requestDisallowInterceptTouchEvent(true);
    }

    private void unlockParentTouch() {
        ViewParent parent = getParent();
        if (parent != null) parent.requestDisallowInterceptTouchEvent(false);
        if (lockedParent != null && lockedParent != parent) lockedParent.requestDisallowInterceptTouchEvent(false);
        lockedParent = null;
    }

    @Override protected void onDetachedFromWindow() {
        unlockParentTouch();
        super.onDetachedFromWindow();
    }

    void bindValue(String value, String tooltip, int selected, boolean enabled) {
        if (valueLabel != null) {
            valueLabel.setText(value);
            valueLabel.setTooltipText(tooltip.isEmpty() ? null : tooltip);
        }
        setTooltipText(tooltip.isEmpty() ? null : tooltip);
        if (android.os.Build.VERSION.SDK_INT >= 30) setStateDescription(value);
        setProgress(selected);
        setEnabled(getMax() > 0 && enabled);
    }

    NativeReasoningSlider(NativeUi parent, int levels, int selected) {
        super(parent.context);
        chrome = new NativeDomainPresentation(parent, this);
        NativeUi ui = chrome.ui; this.ui = ui;
        chrome.paint(this, next -> invalidate());
        setPadding(ui.dp(12), 0, ui.dp(12), 0);
        GradientDrawable thumb = ui.shape(0x00000000, 999, 0);
        thumb.setSize(ui.dp(24), ui.dp(24));
        setThumb(thumb);
        setThumbOffset(ui.dp(12));
        setSplitTrack(false);
        setMax(Math.max(0, levels - 1));
        setProgress(selected);
        setEnabled(levels >= 2);
        setContentDescription(ui.t("Reasoning level"));
        setFocusable(true);
        setFocusableInTouchMode(true);
        setDefaultFocusHighlightEnabled(false);
        setBackground(null);
    }

    /** Shared divider + blue value label + track + start/end captions for native and agent configuration menus. */
    static NativeReasoningSlider addSection(NativeUi source, LinearLayout parent, String valueText, String description,
            String tooltip, String startCaption, String endCaption, int levels, int selected, boolean enabled,
            IntFunction<String> onChange) {
        NativeDomainPresentation owner = NativeDomainPresentation.find(source);
        if (owner == null) owner = new NativeDomainPresentation(source, parent);
        NativeUi ui = owner.ui;
        LinearLayout.LayoutParams border = new LinearLayout.LayoutParams(-1, ui.dp(1));
        border.topMargin = ui.dp(13); border.bottomMargin = ui.dp(13);
        android.view.View divider = ui.divider(); parent.addView(divider, border); owner.margins(divider, 13, 13);
        TextView label = owner.label(valueText, "text.label"); owner.textColor(label, "primary");
        label.setGravity(Gravity.CENTER);
        if (!tooltip.isEmpty()) label.setTooltipText(tooltip);
        parent.addView(label, new LinearLayout.LayoutParams(-1, -2));
        NativeReasoningSlider slider = new NativeReasoningSlider(ui, levels, selected);
        slider.valueLabel = label;
        if (!description.isEmpty()) slider.setContentDescription(description);
        slider.setEnabled(slider.isEnabled() && enabled);
        if (!tooltip.isEmpty()) slider.setTooltipText(tooltip);
        if (android.os.Build.VERSION.SDK_INT >= 30) slider.setStateDescription(label.getText());
        slider.setOnSeekBarChangeListener(new SeekBar.OnSeekBarChangeListener() {
            @Override public void onProgressChanged(SeekBar view, int progress, boolean fromUser) {
                if (!fromUser || !view.isEnabled()) return;
                String next = onChange.apply(progress);
                if (next != null) {
                    label.setText(next);
                    if (android.os.Build.VERSION.SDK_INT >= 30) view.setStateDescription(next);
                }
            }
            @Override public void onStartTrackingTouch(SeekBar view) { slider.lockParentTouch(); }
            @Override public void onStopTrackingTouch(SeekBar view) { slider.unlockParentTouch(); }
        });
        LinearLayout.LayoutParams sliderParams = new LinearLayout.LayoutParams(-1, ui.dp(26));
        sliderParams.topMargin = ui.dp(18); sliderParams.bottomMargin = ui.dp(12);
        sliderParams.setMarginStart(ui.dp(1)); sliderParams.setMarginEnd(ui.dp(1));
        parent.addView(slider, sliderParams); owner.margins(slider, 18, 12);
        LinearLayout captions = ui.row();
        captions.addView(owner.meta(startCaption), new LinearLayout.LayoutParams(0, -2, 1));
        captions.addView(owner.meta(endCaption));
        parent.addView(captions);
        return slider;
    }

    @Override protected synchronized void onDraw(Canvas canvas) {
        WebPalette palette = chrome.snapshot().palette;
        float y = getHeight() / 2f, height = ui.dp(22), radius = ui.dp(15);
        float fraction = getMax() == 0 ? 1 : (float) getProgress() / getMax();
        paint.setColor(palette.track);
        paint.setAlpha(isEnabled() ? 255 : 128);
        canvas.drawRoundRect(0, y - height / 2, getWidth(), y + height / 2, radius, radius, paint);
        track.reset();
        track.addRoundRect(0, y - height / 2, getWidth(), y + height / 2, radius, radius, Path.Direction.CW);
        int checkpoint = canvas.save();
        canvas.clipPath(track);
        paint.setColor(palette.primary);
        paint.setAlpha(isEnabled() ? 255 : 128);
        canvas.drawRect(0, y - height / 2, getWidth() * fraction, y + height / 2, paint);
        canvas.restoreToCount(checkpoint);
        paint.setColor(palette.elevated);
        paint.setAlpha(isEnabled() ? 166 : 83);
        for (int i = 0; i <= getMax(); i++) {
            if (i == getProgress()) continue;
            float x = ui.dp(12) + (getWidth() - ui.dp(24)) * (getMax() == 0 ? 0 : (float) i / getMax());
            canvas.drawCircle(x, y, ui.dp(1.5f), paint);
        }
        float x = ui.dp(12) + (getWidth() - ui.dp(24)) * (getMax() == 0 ? 0 : fraction);
        paint.setColor(palette.thumb);
        paint.setAlpha(isEnabled() ? 255 : 128);
        paint.setShadowLayer(ui.dp(4), 0, ui.dp(1), 0x331e321e);
        canvas.drawCircle(x, y, ui.dp(12), paint);
        paint.clearShadowLayer();
        paint.setStyle(Paint.Style.STROKE);
        paint.setStrokeWidth(ui.dp(1));
        paint.setColor(NativeDomainPresentation.color(chrome.snapshot(), "border"));
        canvas.drawCircle(x, y, ui.dp(11.5f), paint);
        paint.setStyle(Paint.Style.FILL);
        paint.setAlpha(255);
    }
}
