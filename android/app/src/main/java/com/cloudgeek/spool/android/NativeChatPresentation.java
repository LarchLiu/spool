package com.cloudgeek.spool.android;

import android.view.View;
import android.widget.TextView;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.WeakHashMap;
import java.util.function.Consumer;

/** 聊天角色只登记已挂载的正式控件，不扫描历史，也不接管富文本业务会话。 */
final class NativeChatPresentation implements AutoCloseable {
    final NativeTypographySession typography;
    private final NativeUi ui;
    private final View root;
    private final NativeTypographyRuntime runtime;
    private final NativeAppearancePreferences.Subscription subscription;
    private final NativeAppearanceRuntime appearance;
    private final Map<TextView, String> textIds = new WeakHashMap<>();
    private final Map<TextView, View.OnAttachStateChangeListener> textListeners = new WeakHashMap<>();
    private final Map<TextView, Runnable> textPainters = new WeakHashMap<>();
    private final Map<TextView, String> textColors = new WeakHashMap<>();
    private final Map<View, java.util.List<Consumer<NativeAppearanceSnapshot>>> painters = new LinkedHashMap<>();
    private NativeAppearanceSnapshot snapshot;
    private WebPalette palette;
    private int nextId;
    private boolean closed;

    NativeChatPresentation(View root, NativeUi ui, NativeTypographyRuntime runtime, NativeAppearanceRuntime appearance) {
        this.root = root; this.ui = ui; this.runtime = runtime; this.appearance = appearance;
        typography = new NativeTypographySession(root, ui, runtime);
        ui.chatPresentation = this;
        subscription = appearance.subscribe(this::refresh);
        snapshot = appearance.snapshot(); palette = snapshot == null ? ui.currentPalette() : snapshot.palette;
        typography.beforeReflow = () -> beforeReflow.run();
        // 延迟进入视口的角色完成度量后，也要恢复当前快照的颜色。
        typography.afterTypography = this::paintText;
        if (snapshot != null) { ui.refreshPresentation(snapshot, ui.presentationLocale()); typography.refreshAppearance(snapshot); }
    }

    Runnable beforeReflow = () -> {};

    private void refresh(NativeAppearanceSnapshot next) {
        if (closed) return;
        ui.refreshPresentation(next, ui.presentationLocale());
        snapshot = next; palette = next.palette;
        if (next.layoutChanged) beforeReflow.run();
        typography.refreshAppearance(next);
        java.util.List<Consumer<NativeAppearanceSnapshot>> visible = new java.util.ArrayList<>();
        for (java.util.List<Consumer<NativeAppearanceSnapshot>> bindings : painters.values()) visible.addAll(bindings);
        for (Consumer<NativeAppearanceSnapshot> painter : visible) painter.accept(next);
    }

    void text(TextView view, String role, boolean readingRow) {
        if (textIds.containsKey(view)) { typography.invalidate(textIds.get(view)); return; }
        text(view, role, readingRow, null, null);
    }

    void text(TextView view, String role, boolean readingRow, Consumer<TextView> metrics, Consumer<TextView> laidOut) {
        text(view, role, readingRow, metrics, laidOut, false);
    }

    void preparedLabel(TextView view, String role) {
        text(view, role, false, null, null, true);
    }

    private void text(TextView view, String role, boolean readingRow, Consumer<TextView> metrics, Consumer<TextView> laidOut,
            boolean preparedLabel) {
        if (closed) return;
        if (view instanceof NativeTextView) ((NativeTextView) view).preservePresentationBuffer = true;
        unbindText(view);
        String id = "chat-" + nextId++;
        textIds.put(view, id);
        // 构造时也读当前快照，复用项不能等到下一次偏好事件才得到正确初值。
        long revision = runtime.revision(), layoutRevision = runtime.layoutRevision();
        typography.apply(view, role, readingRow, metrics, viewportWidth());
        View.OnAttachStateChangeListener listener = new View.OnAttachStateChangeListener() {
            @Override public void onViewAttachedToWindow(View attached) {
                TextView text = (TextView) attached;
                if (closed || !id.equals(textIds.get(text))) return;
                if (preparedLabel) typography.bindPreparedLabel(id, text, role, revision, layoutRevision, viewportWidth());
                else typography.bindNative(id, text, role, readingRow, metrics, laidOut);
            }
            @Override public void onViewDetachedFromWindow(View detached) { typography.unbind(id); }
        };
        textListeners.put(view, listener); view.addOnAttachStateChangeListener(listener);
        if (view.isAttachedToWindow()) listener.onViewAttachedToWindow(view);
        java.lang.ref.WeakReference<TextView> owner = new java.lang.ref.WeakReference<>(view);
        textPainters.put(view, paint(view, next -> {
            TextView text = owner.get();
            if (text != null && next.paletteChanged && id.equals(textIds.get(text))) {
                paintText(text, role);
            }
        }, preparedLabel));
    }

    private void paintText(TextView view, String role) {
        if (snapshot != null) NativeCodePresentation.inlineText(view, snapshot);
        String foregroundRole = textColors.get(view);
        int foreground = color(foregroundRole == null ? NativeTypography.resolve(role, runtime.textSize()).colorName : foregroundRole);
        view.setTextColor(foreground); view.setLinkTextColor(color("primary"));
        view.setCompoundDrawableTintList(android.content.res.ColorStateList.valueOf(foreground));
    }

    /** 引用保留次要文字语义，增强对比度仍由当前快照决定。 */
    void textColor(TextView view, String role) {
        int foreground = color(role);
        textColors.put(view, role); view.setTextColor(foreground);
    }

    boolean unbindText(TextView view) {
        String id = textIds.remove(view);
        if (id == null) return false;
        typography.unbind(id); textColors.remove(view);
        View.OnAttachStateChangeListener listener = textListeners.remove(view);
        if (listener != null) view.removeOnAttachStateChangeListener(listener);
        Runnable cleanup = textPainters.remove(view); if (cleanup != null) cleanup.run();
        return true;
    }

    Runnable paint(View view, Consumer<NativeAppearanceSnapshot> painter) {
        return paint(view, painter, false);
    }

    /** 预布局时已设置的样式，首次挂载只在快照变化后补刷新。 */
    Runnable paintPrepared(View view, Consumer<NativeAppearanceSnapshot> painter) {
        return paint(view, painter, true);
    }

    private Runnable paint(View view, Consumer<NativeAppearanceSnapshot> painter, boolean prepared) {
        long preparedSequence = prepared && snapshot != null ? snapshot.sequence : -1;
        View.OnAttachStateChangeListener listener = new View.OnAttachStateChangeListener() {
            private long paintedSequence = preparedSequence;
            @Override public void onViewAttachedToWindow(View attached) {
                if (closed) return;
                painters.computeIfAbsent(attached, key -> new java.util.ArrayList<>()).add(painter);
                boolean refresh = snapshot != null && snapshot.sequence != paintedSequence;
                paintedSequence = -1;
                if (refresh) painter.accept(initialPaint());
            }
            @Override public void onViewDetachedFromWindow(View detached) {
                java.util.List<Consumer<NativeAppearanceSnapshot>> bindings = painters.get(detached);
                if (bindings != null) { bindings.remove(painter); if (bindings.isEmpty()) painters.remove(detached); }
            }
        };
        view.addOnAttachStateChangeListener(listener);
        if (snapshot != null) painter.accept(initialPaint());
        if (view.isAttachedToWindow()) listener.onViewAttachedToWindow(view);
        java.lang.ref.WeakReference<View> owner = new java.lang.ref.WeakReference<>(view);
        return () -> {
            View target = owner.get(); if (target == null) return;
            target.removeOnAttachStateChangeListener(listener);
            java.util.List<Consumer<NativeAppearanceSnapshot>> bindings = painters.get(target);
            if (bindings != null) { bindings.remove(painter); if (bindings.isEmpty()) painters.remove(target); }
        };
    }

    /** 新建和复用项应用完整初值，不能依赖最后一个事件恰好带有颜色或布局变化标记。 */
    private NativeAppearanceSnapshot initialPaint() {
        return new NativeAppearanceSnapshot(snapshot.theme, snapshot.textSize, snapshot.dark, snapshot.preferences, snapshot.system,
                snapshot.sequence, snapshot.paletteRevision, snapshot.typographyRevision, snapshot.layoutRevision, true, false, true, true, true, snapshot.themePalette);
    }

    NativeTypographyRuntime runtime() { return runtime; }
    NativeAppearanceRuntime appearanceRuntime() { return appearance; }
    NativeAppearanceSnapshot snapshot() { return snapshot; }
    String readingChoice(String name) {
        return snapshot == null ? (name.equals("reading_font") ? "system" : "normal") : snapshot.preferences.value("reading", name);
    }

    /** 整份文档的八行预算取正文 strut，不受首块标题、代码或表格字号影响。 */
    float readingLineBox() {
        android.util.DisplayMetrics metrics = root.getResources().getDisplayMetrics();
        float size = android.util.TypedValue.applyDimension(android.util.TypedValue.COMPLEX_UNIT_SP,
                NativeTypography.resolve("text.body", runtime.textSize()).fontSizeSp, metrics);
        return NativeUi.cssLineBox(size, NativeTypography.readingSpacing(readingChoice("reading_spacing")), metrics.density);
    }

    /** 只限制正文叶子的宽度；含原生宽内容的列表/引用保持可用宽度。 */
    // 阅读容器依赖排版控制器与正文 TextView，由 Markdown 渲染器创建，不用于 XML 或布局编辑器反射构造。
    @android.annotation.SuppressLint("ViewConstructor")
    static final class ReadingBox extends android.widget.FrameLayout implements NativeMarkdownFlowBox {
        private static final boolean WIDTH_ENABLED = NativeAppearanceSettings.fieldEnabled("reading", "reading_width");
        final TextView text;
        final java.util.function.Function<String, String> choice;
        boolean reading;
        ReadingBox(NativeChatPresentation presentation, TextView text, boolean reading) {
            this(presentation::readingChoice, text, reading);
        }
        ReadingBox(NativeDocumentPresentation presentation, TextView text, boolean reading) {
            this(presentation::readingChoice, text, reading);
        }
        private ReadingBox(java.util.function.Function<String, String> choice, TextView text, boolean reading) {
            super(text.getContext()); this.choice = choice; this.text = text; this.reading = reading;
            addView(text, new LayoutParams(-1, -2));
        }
        @Override protected void onMeasure(int width, int height) {
            int available = MeasureSpec.getSize(width);
            // 暂时屏蔽阅读限宽；保留实现与旧偏好，所有正文按容器可用宽度布局。
            int cap = reading && WIDTH_ENABLED ? Math.round(text.getPaint().getTextSize()
                    * NativeTypography.readingWidth(choice.apply("reading_width"))) : available;
            int used = Math.min(available, cap);
            text.measure(MeasureSpec.makeMeasureSpec(used, MeasureSpec.getMode(width)),
                    MeasureSpec.makeMeasureSpec(0, MeasureSpec.UNSPECIFIED));
            setMeasuredDimension(resolveSize(text.getMeasuredWidth(), width), resolveSize(text.getMeasuredHeight(), height));
        }
        @Override public float cssHeight() { return NativeMarkdownFlow.contentHeight(text); }
        @Override public void roundingOffset(float x, float y) { NativeUi.cssTextRounding(text, y); }
        @Override public void layoutRounding() { NativeUi.alignCssText(text); }
    }

    /** 不可变的绝对角色 span 替换 Markwon 标题倍率，也覆盖引用中的标题。 */
    static final class HeadingMetrics extends android.text.style.MetricAffectingSpan implements android.text.style.LineHeightSpan {
        final int level;
        final float size, spacing;
        final android.graphics.Typeface face;
        final int height;
        HeadingMetrics(int level, NativeTypography.TextStyle style, TextView view) {
            this.level = level; size = android.util.TypedValue.applyDimension(android.util.TypedValue.COMPLEX_UNIT_SP,
                    style.fontSizeSp, view.getResources().getDisplayMetrics());
            spacing = style.letterSpacingEm; face = NativeTypefaces.weight(style.fontWeight);
            height = Math.round(size * style.lineHeight);
        }
        private void apply(android.text.TextPaint paint) {
            paint.setTypeface(android.graphics.Typeface.create(face, NativeTypefaces.style(paint.getTypeface())));
            paint.setTextSize(size); paint.setLetterSpacing(spacing);
        }
        @Override public void updateMeasureState(android.text.TextPaint paint) { apply(paint); }
        @Override public void updateDrawState(android.text.TextPaint paint) { apply(paint); }
        @Override public void chooseHeight(CharSequence text, int start, int end, int top, int y, android.graphics.Paint.FontMetricsInt fm) {
            lineHeight(fm, height);
        }
    }
    static final class ReadingFace extends android.text.style.MetricAffectingSpan {
        final String family;
        ReadingFace(String family) { this.family = family; }
        private void apply(android.text.TextPaint paint) {
            paint.setTypeface(android.graphics.Typeface.create(family, NativeTypefaces.style(paint.getTypeface())));
        }
        @Override public void updateMeasureState(android.text.TextPaint paint) { apply(paint); }
        @Override public void updateDrawState(android.text.TextPaint paint) { apply(paint); }
    }
    static final class ReadingHeight implements android.text.style.LineHeightSpan {
        final int height;
        ReadingHeight(int height) { this.height = height; }
        @Override public void chooseHeight(CharSequence text, int start, int end, int top, int y, android.graphics.Paint.FontMetricsInt fm) {
            lineHeight(fm, height);
        }
    }
    private static void lineHeight(android.graphics.Paint.FontMetricsInt fm, int height) {
        int extra = Math.max(0, height - (fm.descent - fm.ascent));
        fm.ascent -= extra / 2; fm.descent += extra - extra / 2;
        fm.top = Math.min(fm.top, fm.ascent); fm.bottom = Math.max(fm.bottom, fm.descent);
    }

    android.text.Spanned richText(TextView view, android.text.Spanned raw) {
        android.text.SpannableStringBuilder text = new android.text.SpannableStringBuilder(raw);
        NativeInlineCodeBackground.recolor(text, palette.soft);
        int length = text.length(); boolean[] special = new boolean[length], code = new boolean[length];
        for (io.noties.markwon.core.spans.HeadingSpan span : text.getSpans(0, length, io.noties.markwon.core.spans.HeadingSpan.class)) {
            int start = text.getSpanStart(span), end = text.getSpanEnd(span), flags = text.getSpanFlags(span);
            int lineEnd = end < length && text.charAt(end) == '\n' ? end + 1 : end;
            java.util.Arrays.fill(special, start, lineEnd, true); text.removeSpan(span);
            // 标题基础度量先执行，内部 CodeSpan、强调等样式再叠加，不能覆盖其字体与缩放。
            text.setSpan(new HeadingMetrics(span.getLevel(), NativeTypography.resolve(NativeTypography.headingRole(span.getLevel()),
                    runtime.textSize()), view), start, end, flags | android.text.Spanned.SPAN_PRIORITY);
        }
        for (io.noties.markwon.core.spans.CodeBlockSpan span : text.getSpans(0, length, io.noties.markwon.core.spans.CodeBlockSpan.class)) {
            int start = text.getSpanStart(span), end = text.getSpanEnd(span);
            java.util.Arrays.fill(special, start, end, true); java.util.Arrays.fill(code, start, end, true);
        }
        for (io.noties.markwon.core.spans.CodeSpan span : text.getSpans(0, length, io.noties.markwon.core.spans.CodeSpan.class)) {
            int start = text.getSpanStart(span), end = text.getSpanEnd(span), flags = text.getSpanFlags(span);
            java.util.Arrays.fill(code, start, end, true); text.removeSpan(span);
            text.setSpan(new NativeCodePresentation.InlineMetrics(NativeCodePresentation.sizePx(view, snapshot)), start, end, flags);
        }
        String family = NativeTypography.fontFamily(readingChoice("reading_font"));
        int height = Math.round(view.getPaint().getTextSize() * NativeTypography.readingSpacing(readingChoice("reading_spacing")));
        for (int start = 0; start < length;) {
            if (special[start]) { start++; continue; }
            int end = start + 1; while (end < length && !special[end]) end++;
            text.setSpan(new ReadingHeight(height), start, end, android.text.Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
            start = end;
        }
        for (int start = 0; start < length;) {
            if (special[start] || code[start]) { start++; continue; }
            int end = start + 1; while (end < length && !special[end] && !code[end]) end++;
            text.setSpan(new ReadingFace(family), start, end, android.text.Spanned.SPAN_EXCLUSIVE_EXCLUSIVE); start = end;
        }
        return text;
    }

    int viewportWidth() {
        return root.getWidth() > 0 ? root.getWidth() : ui.dp(root.getResources().getConfiguration().screenWidthDp);
    }

    /** 消费已校准的快照；显式自定义角色不能被 presentation 静默替换。 */
    int color(String role) {
        switch (role) {
            case "text": return palette.text;
            case "muted": return palette.muted;
            case "elevated": return palette.elevated;
            case "input": return palette.input;
            case "border": return palette.borderStrong;
            case "soft": return palette.soft;
            case "primary": return palette.primary;
            case "error": return palette.error;
            case "primaryHover": return palette.primaryHover;
            case "onPrimary": return palette.onPrimary;
            case "controlActive": return palette.controlActive;
            case "controlHover": return palette.controlHover;
            case "header": return palette.header;
            case "shadow": return palette.shadow;
            case "selected": return palette.selected;
            case "hover": return palette.hover;
            case "notificationCompleted": return palette.notificationCompleted;
            case "notificationFailed": return palette.notificationFailed;
            case "notificationApproval": return palette.notificationApproval;
            default: throw new IllegalArgumentException("未知聊天颜色角色 " + role);
        }
    }

    int spacing(float normal) {
        String choice = snapshot == null ? "normal" : snapshot.preferences.value("layout", "density");
        return ui.dp(normal * NativeTypography.densitySpacing(choice));
    }

    float corner(float normal) {
        String choice = snapshot == null ? "normal" : snapshot.preferences.value("layout", "corner_style");
        return normal * NativeTypography.cornerScale(choice);
    }

    @Override public void close() {
        if (closed) return;
        closed = true; subscription.close();
        for (TextView view : new java.util.ArrayList<>(textIds.keySet())) unbindText(view);
        typography.close(); painters.clear(); textIds.clear(); textListeners.clear(); textPainters.clear(); textColors.clear();
        if (ui.chatPresentation == this) ui.chatPresentation = null;
    }
}
