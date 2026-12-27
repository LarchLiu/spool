package com.cloudgeek.spool.android;

import android.graphics.Paint;
import android.graphics.Typeface;
import android.util.TypedValue;
import android.view.View;
import android.widget.TextView;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.function.Consumer;

/** IUI 的显式局部 presentation；共享宿主快照，不重放 guest 树、事件或编辑器。 */
final class NativeIUIPresentation implements AutoCloseable {
    private final NativeUi ui;
    private final View root;
    private final NativeAppearanceRuntime appearance;
    private final LinkedHashSet<Binding> bindings = new LinkedHashSet<>();
    private final java.util.WeakHashMap<TextView, String> metrics = new java.util.WeakHashMap<>();
    private NativeAppearancePreferences.Subscription subscription;
    private NativeAppearanceSnapshot snapshot;
    private NativeIUIPalette derived;
    private boolean closed, suspended;
    private final View.OnAttachStateChangeListener lifecycle = new View.OnAttachStateChangeListener() {
        public void onViewAttachedToWindow(View view) { attach(); }
        public void onViewDetachedFromWindow(View view) { detach(); }
    };

    NativeIUIPresentation(NativeUi ui, View root) {
        this.ui = ui; this.root = root;
        NativeDomainPresentation domain = NativeDomainPresentation.find(ui);
        appearance = ui.appearanceRuntime != null ? ui.appearanceRuntime
                : ui.documentPresentation != null ? ui.documentPresentation.appearance
                : domain != null ? domain.appearanceRuntime() : ui.chatPresentation == null ? null : ui.chatPresentation.appearanceRuntime();
        snapshot = current(); root.addOnAttachStateChangeListener(lifecycle);
        if (root.isAttachedToWindow()) attach();
    }
    private NativeAppearanceSnapshot current() {
        return appearance == null || appearance.snapshot() == null ? NativeCodePresentation.defaults(ui) : appearance.snapshot();
    }
    NativeAppearanceSnapshot snapshot() { return snapshot; }
    NativeIUIPalette palette(NativeAppearanceSnapshot next) {
        if (derived == null || derived.source != next.palette || derived.dark != next.dark || derived.moreContrast != next.moreContrast)
            derived = new NativeIUIPalette(next);
        return derived;
    }
    private void attach() {
        if (closed || suspended) return;
        if (appearance != null && subscription == null) subscription = appearance.subscribe(this::refresh);
        refresh(current());
    }
    private void detach() {
        if (subscription != null) { subscription.close(); subscription = null; }
    }
    private void refresh(NativeAppearanceSnapshot next) {
        if (closed || suspended) return;
        if (next.typographyChanged || next.layoutChanged) {
            if (ui.documentPresentation != null) ui.documentPresentation.beforeReflow();
            else if (ui.chatPresentation != null) ui.chatPresentation.beforeReflow.run();
        }
        snapshot = next;
        NativeTypographyProtection.Input input = new NativeTypographyProtection.Input(root);
        for (Binding binding : new ArrayList<>(bindings)) if (binding.active && binding.view.isAttachedToWindow()) binding.apply();
        input.restore();
    }
    void suspend() { suspended = true; detach(); }
    void resume() {
        if (closed) return;
        suspended = false; snapshot = current();
        if (root.isAttachedToWindow()) attach();
    }
    Binding bind(View view, Consumer<NativeAppearanceSnapshot> painter) {
        Binding binding = new Binding(view, painter); bindings.add(binding);
        view.addOnAttachStateChangeListener(binding); binding.apply(); return binding;
    }
    final class Binding implements AutoCloseable, View.OnAttachStateChangeListener {
        final View view;
        private final Consumer<NativeAppearanceSnapshot> painter;
        private boolean active = true, disposed;
        Binding(View view, Consumer<NativeAppearanceSnapshot> painter) { this.view = view; this.painter = painter; }
        void apply() { if (!disposed && active && !closed && !suspended) painter.accept(snapshot); }
        void suspend() { active = false; }
        void resume() { if (!disposed) { active = true; snapshot = current(); apply(); } }
        public void onViewAttachedToWindow(View view) { if (!disposed && active) { snapshot = current(); apply(); } }
        public void onViewDetachedFromWindow(View view) { /* 离窗节点不接收偏好回调，重挂时读取最新快照。 */ }
        public void close() { disposed = true; active = false; view.removeOnAttachStateChangeListener(this); bindings.remove(this); }
    }
    void text(TextView view, String role, NativeAppearanceSnapshot next) {
        text(view, role, next, -1, null);
    }
    void text(TextView view, String role, NativeAppearanceSnapshot next, int weight, Integer ink) {
        boolean narrow = root.getResources().getConfiguration().screenWidthDp <= NativeTypography.NARROW_EDITOR_MAX_WIDTH;
        NativeTypography.TextStyle style = NativeTypography.resolve(role, next.textSize, narrow, null);
        float sp = role.equals("text.code") ? NativeCodePresentation.sizeSp(next) : style.fontSizeSp;
        float px = TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_SP, sp, view.getResources().getDisplayMetrics());
        int actualWeight = weight < 0 ? style.fontWeight : weight;
        Typeface face = role.equals("text.code") ? Typeface.MONOSPACE : NativeTypefaces.weight(actualWeight);
        if (view instanceof NativeTextView) ((NativeTextView) view).preservePresentationBuffer = true;
        String key = role + '|' + px + '|' + actualWeight + '|' + style.lineHeight + '|' + style.letterSpacingEm + '|' + ui.locale;
        // 原生默认 paint 可能碰巧等于角色字号；首次仍须绑定真实行框与 fallback。
        if (!key.equals(metrics.get(view)) || view.getTextSize() != px || !face.equals(view.getTypeface()) || view.getLetterSpacing() != style.letterSpacingEm) {
            metrics.put(view, key);
            String features = view.getFontFeatureSettings();
            ui.typography(view, sp, ink == null ? color(style.colorName, next) : ink, actualWeight);
            if (role.equals("text.code")) view.setTypeface(face);
            if (features != null && features.contains("tnum")) view.setFontFeatureSettings(features);
            view.setLetterSpacing(style.letterSpacingEm);
            if (view instanceof android.widget.EditText) ui.lineHeight(view, style.lineHeight);
            else ui.cssLineHeight(view, style.lineHeight);
            if (android.os.Build.VERSION.SDK_INT >= 28) view.setFallbackLineSpacing(true);
        }
        view.setTextColor(ink == null ? color(style.colorName, next) : ink);
    }
    void paint(Paint paint, String role, NativeAppearanceSnapshot next) {
        NativeTypography.TextStyle style = NativeTypography.resolve(role, next.textSize);
        paint.setTextSize(TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_SP, style.fontSizeSp, root.getResources().getDisplayMetrics()));
        paint.setTypeface(NativeTypefaces.weight(style.fontWeight)); paint.setLetterSpacing(style.letterSpacingEm);
        paint.setTextLocale(java.util.Locale.forLanguageTag(ui.locale));
        paint.setColor(color(style.colorName, next));
    }
    int color(String name, NativeAppearanceSnapshot next) {
        return NativeDomainPresentation.color(next, name);
    }
    int spacing(float normal, NativeAppearanceSnapshot next) {
        return ui.dp(normal * NativeTypography.densitySpacing(next.preferences.value("layout", "density")));
    }
    float corner(float normal, NativeAppearanceSnapshot next) {
        return normal * NativeTypography.cornerScale(next.preferences.value("layout", "corner_style"));
    }
    void padding(View view, float top, float bottom, NativeAppearanceSnapshot next) {
        int above = spacing(top, next), below = spacing(bottom, next);
        if (view.getPaddingTop() != above || view.getPaddingBottom() != below)
            view.setPadding(view.getPaddingLeft(), above, view.getPaddingRight(), below);
    }
    void margin(View view, float top, float bottom, NativeAppearanceSnapshot next) {
        if (!(view.getLayoutParams() instanceof android.view.ViewGroup.MarginLayoutParams)) return;
        android.view.ViewGroup.MarginLayoutParams params = (android.view.ViewGroup.MarginLayoutParams) view.getLayoutParams();
        int above = spacing(top, next), below = spacing(bottom, next);
        if (params.topMargin != above || params.bottomMargin != below) { params.topMargin = above; params.bottomMargin = below; view.requestLayout(); }
    }
    @Override public void close() {
        if (closed) return;
        closed = true; detach(); root.removeOnAttachStateChangeListener(lifecycle);
        for (Binding binding : new ArrayList<>(bindings)) binding.close();
        metrics.clear();
    }
}
