package com.cloudgeek.spool.android;

import android.graphics.Paint;
import android.graphics.Typeface;
import android.util.TypedValue;
import android.view.View;
import android.widget.TextView;
import java.util.function.Consumer;

/** 代码偏好按生成的共享字阶解析；纯配色变化不失效文字几何。 */
final class NativeCodePresentation {
    private NativeCodePresentation() {}
    static NativeAppearanceSnapshot defaults(NativeUi ui) {
        NativeAppearancePreferences preferences = new NativeAppearancePreferences(new NativeAppearancePreferences.Storage() {
            public String read(String group) { return null; }
            public boolean save(String group, String value) { return false; }
        });
        return new NativeAppearanceSnapshot(ui.dark ? "dark" : "light", "normal", ui.dark, preferences.snapshot(),
                NativeAppearanceSystem.Signals.defaults(), 0, 0, 0, 0, true, true, true, true, true);
    }
    static void bind(NativeUi ui, View view, Consumer<NativeAppearanceSnapshot> update) {
        var domain = NativeDomainPresentation.find(ui);
        if (domain != null) domain.paint(view, update);
        else if (ui.documentPresentation != null) ui.documentPresentation.paint(view, update);
        else if (ui.chatPresentation != null) ui.chatPresentation.paint(view, update);
        else update.accept(defaults(ui));
    }
    static boolean dark(NativeAppearanceSnapshot snapshot) {
        String theme = snapshot.preferences.value("code", "code_theme");
        return theme.equals("dark") || (theme.equals("auto") || theme.equals("theme")) && snapshot.dark;
    }
    private static WebPalette theme(NativeAppearanceSnapshot snapshot) {
        return snapshot.preferences.value("code", "code_theme").equals("theme") ? snapshot.palette : null;
    }
    static NativeSourcePalette source(NativeAppearanceSnapshot snapshot) {
        return new NativeSourcePalette(dark(snapshot), theme(snapshot));
    }
    static NativeDiffPalette diff(NativeAppearanceSnapshot snapshot) {
        return new NativeDiffPalette(dark(snapshot), theme(snapshot));
    }
    static float sizeSp(NativeAppearanceSnapshot snapshot) {
        NativeTypography.TextStyle role = NativeTypography.resolve("text.code", snapshot.textSize);
        String[] tiers = NativeTypography.tiers();
        int index = java.util.Arrays.asList(tiers).indexOf(role.sizeTier);
        String choice = snapshot.preferences.value("code", "code_size");
        index += choice.equals("smaller") ? -1 : choice.equals("larger") ? 1 : 0;
        return NativeTypography.fontSize(tiers[Math.max(0, Math.min(tiers.length - 1, index))], snapshot.textSize);
    }
    static float sizePx(View view, NativeAppearanceSnapshot snapshot) {
        return TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_SP, sizeSp(snapshot), view.getResources().getDisplayMetrics());
    }
    static int lineHeight(View view, NativeAppearanceSnapshot snapshot) {
        return Math.round(sizePx(view, snapshot) * NativeTypography.resolve("text.code", snapshot.textSize).lineHeight);
    }
    static void text(NativeUi ui, TextView text, NativeAppearanceSnapshot snapshot) {
        if (text instanceof NativeTextView) ((NativeTextView) text).preservePresentationBuffer = true;
        text.setTextSize(TypedValue.COMPLEX_UNIT_SP, sizeSp(snapshot));
        text.setTextLocale(java.util.Locale.forLanguageTag(ui.locale));
        text.setTypeface(Typeface.MONOSPACE);
        text.setLetterSpacing(NativeTypography.resolve("text.code", snapshot.textSize).letterSpacingEm);
        ui.fixedLineHeight(text, NativeTypography.resolve("text.code", snapshot.textSize).lineHeight);
        NativeCodeTabs.update(text);
    }
    static void paint(Paint paint, View view, NativeAppearanceSnapshot snapshot) {
        paint.setTypeface(Typeface.MONOSPACE); paint.setTextSize(sizePx(view, snapshot));
    }
    /** 行内度量始终是不可变的实际字号，不让预计算文字读取可变快照。 */
    static final class InlineMetrics extends android.text.style.MetricAffectingSpan {
        final float size;
        InlineMetrics(float size) { this.size = size; }
        private void apply(android.text.TextPaint paint) {
            paint.setTypeface(Typeface.create(Typeface.MONOSPACE, NativeTypefaces.style(paint.getTypeface()))); paint.setTextSize(size);
        }
        public void updateMeasureState(android.text.TextPaint paint) { apply(paint); }
        public void updateDrawState(android.text.TextPaint paint) { apply(paint); }
    }
    static NativeAppearanceSnapshot snapshot(NativeUi ui) {
        var domain = NativeDomainPresentation.find(ui);
        if (domain != null) return domain.snapshot();
        if (ui.documentPresentation != null) return ui.documentPresentation.snapshot();
        return ui.chatPresentation == null || ui.chatPresentation.snapshot() == null ? defaults(ui) : ui.chatPresentation.snapshot();
    }
    static boolean precomputed(CharSequence text) {
        return text instanceof androidx.core.text.PrecomputedTextCompat
                || android.os.Build.VERSION.SDK_INT >= 28 && text instanceof android.text.PrecomputedText;
    }
    static void inlineText(TextView view, NativeAppearanceSnapshot snapshot) {
        // 颜色 span 可独立更新；预计算文字的度量 span 仍只由重排路径替换。
        if (!(view.getText() instanceof android.text.Spannable)) return;
        android.text.Spannable text = (android.text.Spannable) view.getText();
        if (NativeInlineCodeBackground.recolor(text, snapshot.palette.soft)) view.invalidate();
        if (precomputed(text)) return;
        float size = sizePx(view, snapshot);
        for (InlineMetrics span : text.getSpans(0, text.length(), InlineMetrics.class)) if (span.size != size) replace(text, span, new InlineMetrics(size));
        for (NativeMarkdown.InlineCode span : text.getSpans(0, text.length(), NativeMarkdown.InlineCode.class))
            if (span.size != null && span.size != size) replace(text, span, span.withSize(size));
    }
    private static void replace(android.text.Spannable text, Object previous, Object next) {
        int start = text.getSpanStart(previous), end = text.getSpanEnd(previous), flags = text.getSpanFlags(previous);
        text.removeSpan(previous); text.setSpan(next, start, end, flags);
    }
    /** 相同原文只替换格式 span，保留 TextView 的 buffer、选区与监听器。 */
    static boolean bindSpans(TextView view, android.text.Spanned next) {
        if (!(view.getText() instanceof android.text.Spannable) || !android.text.TextUtils.equals(view.getText(), next)
                || precomputed(view.getText())) return false;
        android.text.Spannable text = (android.text.Spannable) view.getText();
        for (Object span : text.getSpans(0, text.length(), Object.class)) if (!(span instanceof android.text.NoCopySpan)) text.removeSpan(span);
        for (Object span : next.getSpans(0, next.length(), Object.class)) if (!(span instanceof android.text.NoCopySpan))
            text.setSpan(span, next.getSpanStart(span), next.getSpanEnd(span), next.getSpanFlags(span));
        view.requestLayout(); view.invalidate(); return true;
    }
    static void beforeReflow(NativeUi ui) {
        var domain = NativeDomainPresentation.find(ui);
        if (domain != null) domain.beforeReflow();
        else if (ui.documentPresentation != null) ui.documentPresentation.beforeReflow();
        else if (ui.chatPresentation != null) ui.chatPresentation.beforeReflow.run();
    }
}
