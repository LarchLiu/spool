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
        long revision = -1;
        int width;
        NativeTypographyRuntime.Measurement requested, measured;
        Measured result;
        Binding(TextView view, String role) { this.view = view; this.role = role; }
    }
    private final View root;
    private final NativeUi ui;
    private final NativeTypographyRuntime runtime;
    private final Map<String, Binding> bindings = new LinkedHashMap<>();
    private final Map<String, TextView> readingRows = new LinkedHashMap<>();
    private final ViewTreeObserver observer;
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
        observer = root.getViewTreeObserver(); observer.addOnPreDrawListener(this);
    }

    void bind(String id, TextView view, String role, boolean readingRow) {
        if (bindings.containsKey(id)) throw new IllegalArgumentException("Duplicate typography binding " + id);
        NativeTypography.resolve(role, runtime.textSize());
        bindings.put(id, new Binding(view, role));
        if (readingRow) readingRows.put(id, view);
    }

    void invalidate(String id) {
        Binding binding = bindings.get(id);
        if (binding != null) binding.revision = -1;
    }

    void unbind(String id) {
        bindings.remove(id); readingRows.remove(id);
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
        boolean protectedLayout = false;
        for (Binding binding : bindings.values()) {
            TextView view = binding.view;
            int width = availableWidth(view);
            // 屏外绑定保留待更新状态，真正进入可见区域时再应用。
            if (width <= 0 || !view.getGlobalVisibleRect(new Rect())) continue;
            if (binding.revision != runtime.revision() || binding.width != width) {
                if (!protectedLayout) { beforeReflow.run(); protectedLayout = true; }
                // Rows may enter the viewport long after this runtime revision was published.
                // Their deferred reflow needs the same protection as an immediate preference change.
                if (pendingAnchor == null && reading != null)
                    pendingAnchor = reading.capture(runtime.revision(), runtime.layoutRevision());
                ui.applyTypography(view, binding.role, runtime, width);
                if (appearance != null && readingRows.containsValue(view)) {
                    view.setTypeface(appearance.value("reading", "reading_font").equals("serif")
                            ? android.graphics.Typeface.create("serif", android.graphics.Typeface.NORMAL) : android.graphics.Typeface.DEFAULT);
                    String spacing = appearance.value("reading", "reading_spacing");
                    // 最终字体确定后，normal 也必须重算角色行高，不能沿用系统字体的度量。
                    ui.lineHeight(view, spacing.equals("compact") ? 1.5f : spacing.equals("relaxed") ? 1.9f
                            : NativeTypography.resolve(binding.role, runtime.textSize()).lineHeight);
                }
                // 延迟进入视口的角色也要重涂；不能等下一次外观快照事件。
                afterTypography.accept(view, binding.role);
                binding.revision = runtime.revision(); binding.width = width; applications++;
            }
            if (!view.isLayoutRequested() && !runtime.accepts(binding.requested, view, width)) measure(binding, width);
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
            if (binding.requested != ticket || !runtime.accepts(ticket, view, availableWidth(view))) {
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
        if (closed || snapshot == null) return true;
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
        if (observer.isAlive()) observer.removeOnPreDrawListener(this);
        ViewTreeObserver attached = root.getViewTreeObserver();
        if (attached != observer && attached.isAlive()) attached.removeOnPreDrawListener(this);
        bindings.clear(); readingRows.clear();
    }
}
