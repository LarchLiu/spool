package com.cloudgeek.spool.android;

import android.content.res.Configuration;
import android.graphics.Paint;
import android.graphics.text.LineBreakConfig;
import android.os.Build;
import android.text.Layout;
import android.text.Spanned;
import android.text.SpannedString;
import android.text.StaticLayout;
import android.text.TextDirectionHeuristic;
import android.text.TextDirectionHeuristics;
import android.text.TextPaint;
import android.text.TextUtils;
import android.text.method.PasswordTransformationMethod;
import android.text.style.AlignmentSpan;
import android.text.style.LeadingMarginSpan;
import android.text.style.LineHeightSpan;
import android.text.style.MetricAffectingSpan;
import android.text.style.ParagraphStyle;
import android.text.style.ReplacementSpan;
import android.text.style.TabStopSpan;
import android.util.DisplayMetrics;
import android.util.TypedValue;
import android.view.View;
import android.widget.TextView;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Objects;

/** 单个渲染环境的临时度量版本，与偏好通知序号相互独立。 */
final class NativeTypographyRuntime {
    private String textSize = NativeTypography.DEFAULT_TEXT_SIZE;
    private String environment, layoutEnvironment;
    private String typographyChoices = "", layoutChoices = "";
    private long typographyRevision, layoutRevision;

    void configure(NativeAppearancePreferences.Snapshot appearance) {
        typographyChoices = appearance.value("reading", "reading_font") + '|' + appearance.value("reading", "reading_spacing")
                + '|' + appearance.value("code", "code_size");
        layoutChoices = (NativeAppearanceSettings.fieldEnabled("reading", "reading_width")
                ? appearance.value("reading", "reading_width") : "") + '|' + appearance.value("layout", "density");
    }

    long layoutRevision() { return layoutRevision; }

    String textSize() { return textSize; }
    long revision() { return typographyRevision; }

    boolean refresh(NativeTypographyPreferences.Snapshot snapshot, Configuration config, DisplayMetrics metrics,
                    int availableWidthPx, String locale) {
        // 有意排除 uiMode、主题和颜色；SP 转换保留 Android 的非线性字体缩放。
        StringBuilder key = new StringBuilder(snapshot.textSize).append('|').append(config.fontScale)
                .append('|').append(metrics.density).append('|').append(metrics.densityDpi)
                .append('|').append(config.getLocales().toLanguageTags()).append('|').append(locale).append('|').append(typographyChoices);
        if (Build.VERSION.SDK_INT >= 31) key.append('|').append(config.fontWeightAdjustment);
        for (String tier : NativeTypography.tiers()) key.append('|').append(TypedValue.applyDimension(
                TypedValue.COMPLEX_UNIT_SP, NativeTypography.fontSize(tier, snapshot.textSize), metrics));
        String next = key.toString();
        String layout = config.screenWidthDp + "|" + config.screenHeightDp + '|' + config.orientation
                + '|' + availableWidthPx + '|' + metrics.widthPixels + '|' + metrics.heightPixels + '|' + layoutChoices;
        boolean changed = false;
        if (!next.equals(environment)) { environment = next; textSize = snapshot.textSize; typographyRevision++; changed = true; }
        if (!layout.equals(layoutEnvironment)) { layoutEnvironment = layout; layoutRevision++; changed = true; }
        return changed;
    }

    private static TextPaint copyPaint(TextPaint paint) {
        TextPaint copy = new TextPaint(); copy.set(paint); return copy;
    }

    private static boolean samePaint(TextPaint a, TextPaint b) {
        if (a.baselineShift != b.baselineShift || a.density != b.density) return false;
        if (Build.VERSION.SDK_INT >= 28) return a.equalsForTextMeasurement(b);
        // 旧版分支只比较 API 26/27 可用的度量，API 28 起交给上面的原生比较。
        return a.getTextSize() == b.getTextSize() && a.getTextScaleX() == b.getTextScaleX()
                && a.getTextSkewX() == b.getTextSkewX() && a.getLetterSpacing() == b.getLetterSpacing()
                && a.isElegantTextHeight() == b.isElegantTextHeight()
                && (a.getFlags() & ~(Paint.UNDERLINE_TEXT_FLAG | Paint.STRIKE_THRU_TEXT_FLAG))
                    == (b.getFlags() & ~(Paint.UNDERLINE_TEXT_FLAG | Paint.STRIKE_THRU_TEXT_FLAG))
                && Objects.equals(a.getTypeface(), b.getTypeface()) && Objects.equals(a.getTextLocales(), b.getTextLocales())
                && Objects.equals(a.getFontFeatureSettings(), b.getFontFeatureSettings())
                && Objects.equals(a.getFontVariationSettings(), b.getFontVariationSettings());
    }

    /** Snapshot the effect of spans, not their identities: metric spans can be mutable. */
    private static final class SpanMetrics {
        final Class<?> kind;
        final int start, end, flags;
        final TextPaint paint;
        final List<Object> values = new ArrayList<>();
        SpanMetrics(Spanned text, Object span, TextPaint base) {
            kind = span.getClass(); start = text.getSpanStart(span); end = text.getSpanEnd(span); flags = text.getSpanFlags(span);
            paint = copyPaint(base);
            if (span instanceof MetricAffectingSpan) ((MetricAffectingSpan) span).updateMeasureState(paint);
            Paint.FontMetricsInt fm = paint.getFontMetricsInt();
            if (span instanceof ReplacementSpan) values.add(((ReplacementSpan) span).getSize(paint, text, start, end, fm));
            if (span instanceof LeadingMarginSpan) {
                values.add(((LeadingMarginSpan) span).getLeadingMargin(true));
                values.add(((LeadingMarginSpan) span).getLeadingMargin(false));
                if (span instanceof LeadingMarginSpan.LeadingMarginSpan2)
                    values.add(((LeadingMarginSpan.LeadingMarginSpan2) span).getLeadingMarginLineCount());
            }
            if (span instanceof TabStopSpan) values.add(((TabStopSpan) span).getTabStop());
            if (span instanceof AlignmentSpan) values.add(((AlignmentSpan) span).getAlignment());
            if (span instanceof LineHeightSpan.WithDensity)
                ((LineHeightSpan.WithDensity) span).chooseHeight(text, start, end, 0, 0, fm, paint);
            else if (span instanceof LineHeightSpan) ((LineHeightSpan) span).chooseHeight(text, start, end, 0, 0, fm);
            values.addAll(Arrays.asList(fm.top, fm.ascent, fm.descent, fm.bottom, fm.leading));
        }
        boolean matches(SpanMetrics other) {
            return kind == other.kind && start == other.start && end == other.end && flags == other.flags
                    && samePaint(paint, other.paint) && values.equals(other.values);
        }
    }

    private static TextDirectionHeuristic textDirection(TextView view) {
        if (Build.VERSION.SDK_INT >= 29) return view.getTextDirectionHeuristic();
        if (Build.VERSION.SDK_INT >= 28) return view.getTextMetricsParams().getTextDirection();
        if (view.getTransformationMethod() instanceof PasswordTransformationMethod) return TextDirectionHeuristics.LTR;
        switch (view.getTextDirection()) {
            case View.TEXT_DIRECTION_ANY_RTL: return TextDirectionHeuristics.ANYRTL_LTR;
            case View.TEXT_DIRECTION_LTR: return TextDirectionHeuristics.LTR;
            case View.TEXT_DIRECTION_RTL: return TextDirectionHeuristics.RTL;
            case View.TEXT_DIRECTION_LOCALE: return TextDirectionHeuristics.LOCALE;
            case View.TEXT_DIRECTION_FIRST_STRONG_LTR: return TextDirectionHeuristics.FIRSTSTRONG_LTR;
            case View.TEXT_DIRECTION_FIRST_STRONG_RTL: return TextDirectionHeuristics.FIRSTSTRONG_RTL;
            default: return view.getLayoutDirection() == View.LAYOUT_DIRECTION_RTL
                    ? TextDirectionHeuristics.FIRSTSTRONG_RTL : TextDirectionHeuristics.FIRSTSTRONG_LTR;
        }
    }

    private static final class LayoutParameters {
        final int width, ellipsizedWidth, breakStrategy, hyphenation, justification, maxLines;
        final float extra, multiplier;
        final boolean includePad, fallback, useBounds, shiftOverhang;
        final TextDirectionHeuristic direction;
        final Layout.Alignment alignment;
        final TextUtils.TruncateAt ellipsize;
        final LineBreakConfig lineBreak;
        final Paint.FontMetrics minimum;
        final List<Object> key;
        LayoutParameters(TextView view, int availableWidth) {
            Layout actual = view.getLayout();
            width = actual == null ? availableWidth : actual.getWidth();
            ellipsizedWidth = actual == null ? availableWidth : actual.getEllipsizedWidth();
            alignment = actual == null ? Layout.Alignment.ALIGN_NORMAL : actual.getAlignment();
            direction = textDirection(view); extra = view.getLineSpacingExtra(); multiplier = view.getLineSpacingMultiplier();
            includePad = view.getIncludeFontPadding(); breakStrategy = view.getBreakStrategy(); hyphenation = view.getHyphenationFrequency();
            justification = view.getJustificationMode(); maxLines = view.getMaxLines() < 0 ? Integer.MAX_VALUE : view.getMaxLines();
            ellipsize = view.getKeyListener() == null ? view.getEllipsize() : null;
            fallback = Build.VERSION.SDK_INT >= 28 && view.isFallbackLineSpacing();
            lineBreak = Build.VERSION.SDK_INT >= 33 ? new LineBreakConfig.Builder()
                    .setLineBreakStyle(view.getLineBreakStyle()).setLineBreakWordStyle(view.getLineBreakWordStyle()).build() : null;
            useBounds = Build.VERSION.SDK_INT >= 35 && view.getUseBoundsForWidth();
            shiftOverhang = Build.VERSION.SDK_INT >= 35 && view.getShiftDrawingOffsetForStartOverhang();
            Paint.FontMetrics metrics = Build.VERSION.SDK_INT >= 35 && actual != null ? actual.getMinimumFontMetrics() : null;
            minimum = metrics == null ? null : new Paint.FontMetrics();
            if (minimum != null) {
                minimum.top = metrics.top; minimum.ascent = metrics.ascent; minimum.descent = metrics.descent;
                minimum.bottom = metrics.bottom; minimum.leading = metrics.leading;
            }
            key = Arrays.asList(width, ellipsizedWidth, alignment, direction, extra, multiplier, includePad,
                    breakStrategy, hyphenation, justification, maxLines, ellipsize, fallback, lineBreak, useBounds, shiftOverhang,
                    minimum == null ? null : Arrays.asList(minimum.top, minimum.ascent, minimum.descent, minimum.bottom, minimum.leading));
        }
        StaticLayout.Builder apply(StaticLayout.Builder builder) {
            builder.setAlignment(alignment).setTextDirection(direction).setIncludePad(includePad).setLineSpacing(extra, multiplier)
                    .setBreakStrategy(breakStrategy).setHyphenationFrequency(hyphenation).setJustificationMode(justification)
                    .setMaxLines(maxLines).setEllipsize(ellipsize).setEllipsizedWidth(ellipsizedWidth);
            if (Build.VERSION.SDK_INT >= 28) builder.setUseLineSpacingFromFallbacks(fallback);
            if (Build.VERSION.SDK_INT >= 33) builder.setLineBreakConfig(lineBreak);
            if (Build.VERSION.SDK_INT >= 35) builder.setUseBoundsForWidth(useBounds)
                    .setShiftDrawingOffsetForStartOverhang(shiftOverhang).setMinimumFontMetrics(minimum);
            return builder;
        }
    }

    static final class Measurement {
        final long typographyRevision, layoutRevision;
        final CharSequence content;
        final TextPaint paint;
        final int availableWidthPx;
        private final LayoutParameters parameters;
        private final List<SpanMetrics> spans = new ArrayList<>();
        Measurement(long revision, long layoutRevision, CharSequence content, TextPaint paint, int width, LayoutParameters parameters) {
            typographyRevision = revision; this.layoutRevision = layoutRevision;
            this.content = new SpannedString(content); this.paint = copyPaint(paint); availableWidthPx = width; this.parameters = parameters;
            if (this.content instanceof Spanned) {
                Spanned text = (Spanned) this.content;
                for (Object span : text.getSpans(0, text.length(), Object.class))
                    if (span instanceof MetricAffectingSpan || span instanceof ParagraphStyle) spans.add(new SpanMetrics(text, span, this.paint));
            }
        }
        StaticLayout layout() {
            StaticLayout.Builder builder = StaticLayout.Builder.obtain(content, 0, content.length(), paint,
                    parameters == null ? availableWidthPx : parameters.width);
            return (parameters == null ? builder : parameters.apply(builder)).build();
        }
        boolean matches(Measurement other) {
            if (typographyRevision != other.typographyRevision || layoutRevision != other.layoutRevision
                    || availableWidthPx != other.availableWidthPx || !content.toString().equals(other.content.toString())
                    || !samePaint(paint, other.paint) || spans.size() != other.spans.size()
                    || !Objects.equals(parameters == null ? null : parameters.key, other.parameters == null ? null : other.parameters.key)) return false;
            for (int i = 0; i < spans.size(); i++) if (!spans.get(i).matches(other.spans.get(i))) return false;
            return true;
        }
    }

    Measurement measurement(CharSequence content, int availableWidthPx) {
        if (availableWidthPx <= 0) throw new IllegalArgumentException("Measurement needs an available width");
        return new Measurement(typographyRevision, layoutRevision, content, new TextPaint(), availableWidthPx, null);
    }

    Measurement measurement(TextView view, int availableWidthPx) {
        if (availableWidthPx <= 0) throw new IllegalArgumentException("Measurement needs an available width");
        CharSequence text = view.getText();
        if (view.getTransformationMethod() != null) text = view.getTransformationMethod().getTransformation(text, view);
        return new Measurement(typographyRevision, layoutRevision, text, view.getPaint(), availableWidthPx,
                new LayoutParameters(view, availableWidthPx));
    }

    /** 手动缓存和异步完成结果都必须在使用时重新校验，包括局部 spans 与 View 排版参数。 */
    boolean accepts(Measurement measurement, CharSequence currentContent, int availableWidthPx) {
        return measurement != null && availableWidthPx > 0 && measurement.matches(measurement(currentContent, availableWidthPx));
    }

    boolean accepts(Measurement measurement, TextView view, int availableWidthPx) {
        return measurement != null && availableWidthPx > 0 && measurement.matches(measurement(view, availableWidthPx));
    }
}
