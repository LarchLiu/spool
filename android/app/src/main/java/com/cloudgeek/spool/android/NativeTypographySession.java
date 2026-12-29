package com.cloudgeek.spool.android;

import android.graphics.Rect;
import android.text.StaticLayout;
import android.view.View;
import android.view.ViewTreeObserver;
import android.widget.ScrollView;
import android.widget.TextView;
import java.util.LinkedHashMap;
import java.util.Map;

/** 可复用、显式启用的局部绑定与手动测量缓存，不遍历聊天历史或适配器。 */
final class NativeTypographySession implements AutoCloseable, ViewTreeObserver.OnPreDrawListener {
    static final class Measured {
        final int height, lines;
        Measured(StaticLayout layout) { height = layout.getHeight(); lines = layout.getLineCount(); }
    }
    private static final class Binding {
        final TextView view;
        final String role;
        long revision = -1, layoutRevision = -1;
        final boolean reading;
        boolean manualMeasurement = true, widthIndependent;
        final java.util.function.Consumer<TextView> metrics, laidOut;
        int width;
        NativeTypographyRuntime.Measurement requested, measured;
        Measured result;
        Binding(TextView view, String role, boolean reading, java.util.function.Consumer<TextView> metrics,
                java.util.function.Consumer<TextView> laidOut) {
            this.view = view; this.role = role; this.reading = reading; this.metrics = metrics; this.laidOut = laidOut;
        }
    }
    private final View root;
    private final NativeUi ui;
    private final NativeTypographyRuntime runtime;
    private final Map<String, Binding> bindings = new LinkedHashMap<>();
    private final Map<String, TextView> readingRows = new LinkedHashMap<>();
    private final Map<View, Runnable> reflowProtections = new java.util.IdentityHashMap<>();
    private ViewTreeObserver observer;
    private NativeTypographyPreferences.Snapshot snapshot;
    private NativeTypographyProtection.Reading reading;
    private NativeTypographyProtection.Reading.Anchor pendingAnchor;
    private boolean closed;
    private long observedTypography = -1, observedLayout = -1;
    private NativeAppearancePreferences.Snapshot appearance;
    Runnable beforeReflow = () -> {};
    java.util.function.BiConsumer<TextView, String> afterTypography = (view, role) -> {};
    int applications, measurements, rejectedMeasurements, anchorRestores;

    NativeTypographySession(View root, NativeUi ui, NativeTypographyRuntime runtime) {
        this.root = root; this.ui = ui; this.runtime = runtime;
        attach();
    }

    /** 临时离开窗口时停止共享 observer 的回调，重新挂载后复用原绑定。 */
    void attach() {
        if (closed) return;
        ViewTreeObserver attached = root.getViewTreeObserver();
        if (observer == attached && observer.isAlive()) return;
        detach(); observer = attached; observer.addOnPreDrawListener(this);
    }

    void detach() {
        pendingAnchor = null;
        if (observer != null && observer.isAlive()) observer.removeOnPreDrawListener(this);
        ViewTreeObserver attached = root.getViewTreeObserver();
        if (attached != observer && attached.isAlive()) attached.removeOnPreDrawListener(this);
        observer = null;
    }

    void bind(String id, TextView view, String role, boolean readingRow) {
        bind(id, view, role, readingRow, null, null);
    }

    void bind(String id, TextView view, String role, boolean readingRow, java.util.function.Consumer<TextView> metrics,
            java.util.function.Consumer<TextView> laidOut) {
        if (bindings.containsKey(id)) throw new IllegalArgumentException("Duplicate typography binding " + id);
        NativeTypography.resolve(role, runtime.textSize());
        bindings.put(id, new Binding(view, role, readingRow, metrics, laidOut));
        if (readingRow) readingRows.put(id, view);
    }

    /** 正式控件消费原生 Layout 或专有 worker，不启用无人消费的手工 StaticLayout 缓存。 */
    void bindNative(String id, TextView view, String role, boolean readingRow, java.util.function.Consumer<TextView> metrics,
            java.util.function.Consumer<TextView> laidOut) {
        bind(id, view, role, readingRow, metrics, laidOut);
        bindings.get(id).manualMeasurement = false;
    }

    /** 导航标签的角色样式不依赖标签宽度；原生 Layout 仍单独处理换行和省略。 */
    void bindPreparedLabel(String id, TextView view, String role, long revision, long layoutRevision, int viewportWidth) {
        bindNative(id, view, role, false, null, null);
        Binding binding = bindings.get(id);
        binding.widthIndependent = true;
        // 关闭时错过的偏好更新必须赶在首次布局前，不能等预绘制再改行高。
        if (revision != runtime.revision() || layoutRevision != runtime.layoutRevision()) {
            apply(view, role, false, null, viewportWidth);
            applications++;
        }
        binding.revision = runtime.revision();
        binding.layoutRevision = runtime.layoutRevision();
    }

    void apply(TextView view, String role, boolean readingRow, java.util.function.Consumer<TextView> metrics, int width) {
        boolean nativeReading = appearance != null && readingRow && metrics == null;
        String family = nativeReading ? NativeTypography.fontFamily(appearance.value("reading", "reading_font")) : null;
        if (view instanceof NativeTextView)
            ((NativeTextView) view).platformReadingFallback = nativeReading && !"sans-serif".equals(family);
        ui.applyTypography(view, role, runtime, width);
        if (nativeReading) {
            view.setTypeface(android.graphics.Typeface.create(family, android.graphics.Typeface.NORMAL));
            float spacing = NativeTypography.readingSpacing(appearance.value("reading", "reading_spacing"));
            if (view.getText() instanceof android.text.Spanned)
                spacing = NativeMarkdown.inlineLineHeight(view, (android.text.Spanned) view.getText(), spacing);
            ui.lineHeight(view, spacing);
        }
        if (metrics != null) metrics.accept(view);
        afterTypography.accept(view, role);
    }

    void invalidate(String id) {
        Binding binding = bindings.get(id);
        if (binding != null) binding.revision = -1;
    }

    void unbind(String id) {
        bindings.remove(id); readingRows.remove(id);
    }

    /** 局部视口的绑定只保护自己的滚动生命周期，不触发聊天历史的全局校正。 */
    void protectReflow(View viewport, Runnable prepare) { reflowProtections.put(viewport, prepare); }

    void unprotectReflow(View viewport) { reflowProtections.remove(viewport); }

    private Runnable reflowProtection(View view) {
        for (View current = view; current != null;) {
            Runnable prepare = reflowProtections.get(current);
            if (prepare != null) return prepare;
            current = current.getParent() instanceof View ? (View) current.getParent() : null;
        }
        return beforeReflow;
    }

    void protectReading(ScrollView viewport) {
        pendingAnchor = null;
        if (reading != null) reading.close();
        reading = new NativeTypographyProtection.Reading(viewport, readingRows, ui.dp(24));
    }

    void userMoved() { pendingAnchor = null; if (reading != null) reading.userMoved(); }

    void refresh(NativeTypographyPreferences.Snapshot snapshot) {
        if (closed) return;
        this.snapshot = snapshot;
        runtime.refresh(snapshot, root.getResources().getConfiguration(), root.getResources().getDisplayMetrics(), root.getWidth(), ui.locale);
        if (observedTypography != runtime.revision() || observedLayout != runtime.layoutRevision()) {
            if (pendingAnchor != null) {
                pendingAnchor = new NativeTypographyProtection.Reading.Anchor(runtime.revision(), runtime.layoutRevision(),
                        pendingAnchor.movement, pendingAnchor.id, pendingAnchor.offset, pendingAnchor.following);
            } else {
                pendingAnchor = reading == null ? null : reading.capture(runtime.revision(), runtime.layoutRevision());
            }
            observedTypography = runtime.revision(); observedLayout = runtime.layoutRevision();
        }
        applyVisible();
    }

    /** 仅显式绑定的视图消费新选项，不整体放大未迁移的宿主。 */
    void refreshAppearance(NativeAppearanceSnapshot snapshot) {
        appearance = snapshot.preferences; runtime.configure(appearance);
        refresh(new NativeTypographyPreferences.Snapshot(snapshot.textSize, snapshot.sequence));
    }

    private void applyVisible() {
        NativeTypographyProtection.Input input = new NativeTypographyProtection.Input(root);
        java.util.Set<Runnable> protectedLayouts = null;
        for (Binding binding : bindings.values()) {
            TextView view = binding.view;
            int width = availableWidth(view);
            boolean needsApply = binding.revision != runtime.revision() || binding.layoutRevision != runtime.layoutRevision()
                    || (!binding.widthIndependent && binding.width != width);
            // 已完成的原生控件无需逐帧求可见矩形或复制度量；新版本、宽度和 worker 回调仍照常消费。
            if (!needsApply && !binding.manualMeasurement && binding.laidOut == null) continue;
            // 屏外绑定保留待更新状态，真正进入可见区域时再应用。
            if (width <= 0 || !view.getGlobalVisibleRect(new Rect())) continue;
            if (needsApply) {
                Runnable prepare = reflowProtection(view);
                if (protectedLayouts == null)
                    protectedLayouts = java.util.Collections.newSetFromMap(new java.util.IdentityHashMap<>());
                if (protectedLayouts.add(prepare)) prepare.run();
                // 屏外行在同一版本下延迟排版，也只捕获所属视口的锚点。
                if (prepare == beforeReflow && pendingAnchor == null && reading != null)
                    pendingAnchor = reading.capture(runtime.revision(), runtime.layoutRevision());
                apply(view, binding.role, binding.reading, binding.metrics, width);
                binding.revision = runtime.revision(); binding.layoutRevision = runtime.layoutRevision();
                binding.width = width; applications++;
            }
            if (!view.isLayoutRequested()) {
                // 专用行拥有自己的 worker 度量，不再额外排队主线程 StaticLayout。
                if (binding.laidOut != null) binding.laidOut.accept(view);
                else if (binding.manualMeasurement && !runtime.accepts(binding.requested, view, width)) measure(binding, width);
            }
        }
        input.restore();
    }

    private void measure(Binding binding, int width) {
        TextView view = binding.view;
        NativeTypographyRuntime.Measurement ticket = runtime.measurement(view, width);
        binding.requested = ticket;
        // The immutable ticket supplies both the validation key and the actual layout parameters.
        view.post(() -> {
            if (closed) return;
            Measured result = new Measured(ticket.layout());
            if (!bindings.containsValue(binding) || binding.requested != ticket || !runtime.accepts(ticket, view, availableWidth(view))) {
                rejectedMeasurements++; return;
            }
            binding.measured = ticket; binding.result = result; measurements++;
        });
    }

    Measured measured(String id) {
        Binding binding = bindings.get(id);
        return binding != null && runtime.accepts(binding.measured, binding.view, availableWidth(binding.view)) ? binding.result : null;
    }

    @Override public boolean onPreDraw() {
        if (closed || observer == null || snapshot == null) return true;
        refresh(snapshot);
        // 等待尺寸变化完成布局，不应用旧版本或用户手势之前的校正。
        if (pendingAnchor != null && !root.isLayoutRequested()) {
            if (reading.restore(pendingAnchor, runtime.revision(), runtime.layoutRevision())) anchorRestores++;
            pendingAnchor = null;
        }
        return true;
    }

    private static int availableWidth(TextView view) {
        return view.getWidth() - view.getCompoundPaddingLeft() - view.getCompoundPaddingRight();
    }

    @Override public void close() {
        closed = true; pendingAnchor = null;
        if (reading != null) reading.close();
        detach();
        bindings.clear(); readingRows.clear(); reflowProtections.clear();
    }
}
