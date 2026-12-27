package com.cloudgeek.spool.android;

import android.view.View;
import android.view.ViewTreeObserver;
import android.widget.ScrollView;
import android.widget.TextView;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.WeakHashMap;
import java.util.function.Consumer;

/** 正式文档显式绑定复用共享角色，但独立持有根节点、可用宽度与阅读锚点。 */
final class NativeDocumentPresentation implements AutoCloseable {
    final NativeUi ui;
    final NativeTypographyRuntime runtime = new NativeTypographyRuntime();
    final NativeTypographySession typography;
    final NativeAppearanceRuntime appearance;
    private final View root;
    private final ScrollView scroll;
    private final Map<View, java.util.List<Consumer<NativeAppearanceSnapshot>>> painters = new LinkedHashMap<>();
    private final Map<TextView, String> ids = new WeakHashMap<>(), roles = new WeakHashMap<>();
    private final Map<TextView, Boolean> readings = new WeakHashMap<>();
    private final Map<TextView, View.OnAttachStateChangeListener> textListeners = new WeakHashMap<>();
    private final Map<TextView, Runnable> textPainters = new WeakHashMap<>();
    private final Map<TextView, String> colors = new WeakHashMap<>();
    private NativeAppearancePreferences.Subscription subscription;
    private NativeAppearanceSnapshot snapshot;
    private NativeDocumentAnchor pending;
    private int nextId, movement, pendingMovement;
    private boolean closed, attached;
    private final ViewTreeObserver.OnPreDrawListener restore = this::restoreAnchor;
    private boolean restoreAnchor() {
        if (pending != null && !root.isLayoutRequested()) {
            NativeDocumentAnchor anchor = pending; pending = null;
            if (pendingMovement == movement) anchor.restore(scroll);
        }
        return true;
    }
    NativeDocumentPresentation(NativeUi parent, View root, ScrollView scroll) {
        this.root = root; this.scroll = scroll;
        NativeDomainPresentation owner = NativeDomainPresentation.find(parent);
        appearance = parent.appearanceRuntime != null ? parent.appearanceRuntime : owner != null ? owner.appearanceRuntime()
                : parent.documentPresentation != null ? parent.documentPresentation.appearance
                : parent.chatPresentation == null ? null : parent.chatPresentation.appearanceRuntime();
        ui = new NativeUi(parent.context, parent.dark, parent.locale);
        ui.inherit(parent); ui.appearanceRuntime = appearance;
        ui.documentPresentation = this;
        typography = new NativeTypographySession(root, ui, runtime);
        typography.detach();
        typography.beforeReflow = this::beforeReflow;
        typography.afterTypography = (view, role) -> {
            NativeCodePresentation.inlineText(view, snapshot);
            WebPalette palette = new WebPalette(snapshot.dark);
            view.setTextColor(NativeDomainPresentation.color(snapshot, colors.getOrDefault(view, "text")));
            view.setLinkTextColor(palette.primary);
        };
        if (scroll instanceof NativeDocumentScroll) ((NativeDocumentScroll) scroll).userMoved = this::userMoved;
        root.addOnAttachStateChangeListener(new View.OnAttachStateChangeListener() {
            public void onViewAttachedToWindow(View view) { attach(); }
            public void onViewDetachedFromWindow(View view) { detach(); }
        });
        snapshot = appearance == null || appearance.snapshot() == null ? NativeCodePresentation.defaults(ui) : appearance.snapshot();
        ui.refreshPresentation(snapshot.dark, ui.presentationLocale()); typography.refreshAppearance(snapshot);
        if (root.isAttachedToWindow()) attach();
    }
    private void attach() {
        if (closed || attached) return;
        attached = true; typography.attach();
        if (appearance != null) subscription = appearance.subscribe(this::refresh);
        root.getViewTreeObserver().addOnPreDrawListener(restore);
        refresh(appearance == null || appearance.snapshot() == null ? snapshot : appearance.snapshot());
    }
    private void detach() {
        attached = false;
        if (subscription != null) { subscription.close(); subscription = null; }
        typography.detach();
        ViewTreeObserver observer = root.getViewTreeObserver();
        if (observer.isAlive()) observer.removeOnPreDrawListener(restore);
        pending = null;
    }
    private void refresh(NativeAppearanceSnapshot next) {
        if (closed) return;
        NativeTypographyProtection.Input input = new NativeTypographyProtection.Input(root);
        snapshot = next; ui.refreshPresentation(next.dark, ui.presentationLocale()); typography.refreshAppearance(next);
        java.util.List<Consumer<NativeAppearanceSnapshot>> visible = new ArrayList<>();
        for (java.util.List<Consumer<NativeAppearanceSnapshot>> bindings : painters.values()) visible.addAll(bindings);
        for (Consumer<NativeAppearanceSnapshot> painter : visible) painter.accept(next);
        input.restore();
    }
    void text(TextView view, String role, boolean reading) {
        if (role.equals("text.meta")) view.setFontFeatureSettings("kern, tnum");
        if (view instanceof NativeTextView) ((NativeTextView) view).preservePresentationBuffer = true;
        String previous = ids.get(view);
        if (previous != null && role.equals(roles.get(view)) && Boolean.valueOf(reading).equals(readings.get(view))) { typography.invalidate(previous); return; }
        if (previous != null) unbindText(view);
        String id = "document-" + nextId++; ids.put(view, id); roles.put(view, role); readings.put(view, reading);
        typography.apply(view, role, reading, null, root.getWidth());
        View.OnAttachStateChangeListener listener = new View.OnAttachStateChangeListener() {
            public void onViewAttachedToWindow(View attached) {
                if (!closed && id.equals(ids.get(view))) typography.bind(id, view, role, reading);
            }
            public void onViewDetachedFromWindow(View detached) { typography.unbind(id); }
        };
        textListeners.put(view, listener); view.addOnAttachStateChangeListener(listener);
        if (view.isAttachedToWindow()) listener.onViewAttachedToWindow(view);
        textPainters.put(view, paint(view, next -> {
            if (!id.equals(ids.get(view))) return;
            WebPalette palette = new WebPalette(next.dark);
            view.setTextColor(NativeDomainPresentation.color(next, colors.getOrDefault(view, "text")));
            view.setLinkTextColor(palette.primary);
        }));
    }
    private void unbindText(TextView view) {
        String id = ids.remove(view); roles.remove(view); readings.remove(view);
        if (id != null) typography.unbind(id);
        View.OnAttachStateChangeListener listener = textListeners.remove(view);
        if (listener != null) view.removeOnAttachStateChangeListener(listener);
        Runnable cleanup = textPainters.remove(view); if (cleanup != null) cleanup.run();
    }
    Runnable paint(View view, Consumer<NativeAppearanceSnapshot> painter) {
        painter.accept(snapshot);
        View.OnAttachStateChangeListener listener = new View.OnAttachStateChangeListener() {
            public void onViewAttachedToWindow(View attached) {
                if (!closed) { painters.computeIfAbsent(view, key -> new ArrayList<>()).add(painter); painter.accept(snapshot); }
            }
            public void onViewDetachedFromWindow(View detached) {
                java.util.List<Consumer<NativeAppearanceSnapshot>> bindings = painters.get(view);
                if (bindings != null) { bindings.remove(painter); if (bindings.isEmpty()) painters.remove(view); }
            }
        };
        view.addOnAttachStateChangeListener(listener);
        if (view.isAttachedToWindow()) painters.computeIfAbsent(view, key -> new ArrayList<>()).add(painter);
        java.lang.ref.WeakReference<View> owner = new java.lang.ref.WeakReference<>(view);
        return () -> {
            View target = owner.get(); if (target == null) return;
            target.removeOnAttachStateChangeListener(listener);
            java.util.List<Consumer<NativeAppearanceSnapshot>> bindings = painters.get(target);
            if (bindings != null) { bindings.remove(painter); if (bindings.isEmpty()) painters.remove(target); }
        };
    }
    void textColor(TextView view, String role) {
        colors.put(view, role);
        view.setTextColor(NativeDomainPresentation.color(snapshot, role));
    }
    NativeAppearanceSnapshot snapshot() { return snapshot; }
    String readingChoice(String field) { return snapshot.preferences.value("reading", field); }
    void beforeReflow() {
        if (pending == null) { pending = NativeDocumentAnchor.capture(scroll); pendingMovement = movement; }
    }
    void userMoved() { movement++; pending = null; }
    @Override public void close() {
        if (closed) return;
        closed = true; detach();
        for (TextView view : new ArrayList<>(ids.keySet())) unbindText(view);
        typography.close(); painters.clear(); ids.clear(); roles.clear(); readings.clear(); colors.clear(); ui.documentPresentation = null;
        if (scroll instanceof NativeDocumentScroll) ((NativeDocumentScroll) scroll).userMoved = () -> {};
    }
}
