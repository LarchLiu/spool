package com.cloudgeek.spool.android;

import android.text.TextPaint;
import android.text.style.MetricAffectingSpan;
import android.util.TypedValue;
import android.widget.TextView;

/** UI 标题中的元信息使用不可变绝对度量，不能以标题字号再次累乘。 */
final class NativeMetaTextSpan extends MetricAffectingSpan {
    private final float size, spacing;
    private final int color;
    private final android.graphics.Typeface face;
    NativeMetaTextSpan(TextView view, NativeAppearanceSnapshot snapshot) {
        NativeTypography.TextStyle style = NativeTypography.resolve("text.meta", snapshot.textSize);
        size = TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_SP, style.fontSizeSp, view.getResources().getDisplayMetrics());
        spacing = style.letterSpacingEm; face = NativeTypefaces.weight(style.fontWeight);
        color = NativeDomainPresentation.color(snapshot, "muted");
    }
    private void apply(TextPaint paint) { paint.setTextSize(size); paint.setLetterSpacing(spacing); paint.setTypeface(face); paint.setColor(color); }
    @Override public void updateDrawState(TextPaint paint) { apply(paint); }
    @Override public void updateMeasureState(TextPaint paint) { apply(paint); }
}
