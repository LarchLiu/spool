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

    void protectReading(ScrollView viewport) {
        pendingAnchor = null;
        if (reading != null) reading.close();
        reading = new NativeTypographyProtection.Reading(viewport, readingRows, ui.dp(24));
    }

    void userMoved() { pendingAnchor = null; if (reading != null) reading.userMoved(); }

    void refresh(NativeTypographyPreferences.Snapshot snapshot) {
        if (closed) return;
        this.snapshot = snapshot;
        if (runtime.refresh(snapshot, root.getResources().getConfiguration(), root.getResources().getDisplayMetrics(), root.getWidth(), ui.locale)) {
            if (pendingAnchor != null) {
                pendingAnchor = new NativeTypographyProtection.Reading.Anchor(runtime.revision(),
                        pendingAnchor.movement, pendingAnchor.id, pendingAnchor.offset, pendingAnchor.following);
            } else {
                pendingAnchor = reading == null ? null : reading.capture(runtime.revision());
            }
        }
        applyVisible();
    }

    private void applyVisible() {
        NativeTypographyProtection.Input input = new NativeTypographyProtection.Input(root);
        for (Binding binding : bindings.values()) {
            TextView view = binding.view;
            int width = availableWidth(view);
            // 屏外绑定保留待更新状态，真正进入可见区域时再应用。
            if (width <= 0 || !view.getGlobalVisibleRect(new Rect())) continue;
            if (binding.revision != runtime.revision() || binding.width != width) {
                // Rows may enter the viewport long after this runtime revision was published.
                // Their deferred reflow needs the same protection as an immediate preference change.
                if (pendingAnchor == null && reading != null)
                    pendingAnchor = reading.capture(runtime.revision());
                ui.applyTypography(view, binding.role, runtime, width);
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
            if (reading.restore(pendingAnchor, runtime.revision())) anchorRestores++;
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
