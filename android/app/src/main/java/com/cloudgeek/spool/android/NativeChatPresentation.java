package com.cloudgeek.spool.android;

import android.view.View;
import android.widget.TextView;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.WeakHashMap;
import java.util.function.Consumer;

/** 首批聊天角色只登记已挂载的正式控件，不扫描历史，也不接管富文本业务会话。 */
final class NativeChatPresentation implements AutoCloseable {
    final NativeTypographySession typography;
    private final NativeUi ui;
    private final View root;
    private final NativeTypographyRuntime runtime;
    private final NativeAppearancePreferences.Subscription subscription;
    private final Map<TextView, String> textIds = new WeakHashMap<>();
    private final Map<View, java.util.List<Consumer<NativeAppearanceSnapshot>>> painters = new LinkedHashMap<>();
    private NativeAppearanceSnapshot snapshot;
    private WebPalette palette;
    private int nextId;
    private boolean closed;

    NativeChatPresentation(View root, NativeUi ui, NativeTypographyRuntime runtime, NativeAppearanceRuntime appearance) {
        this.root = root; this.ui = ui; this.runtime = runtime;
        typography = new NativeTypographySession(root, ui, runtime);
        ui.chatPresentation = this;
        subscription = appearance.subscribe(this::refresh);
        snapshot = appearance.snapshot(); palette = new WebPalette(snapshot == null ? ui.dark : snapshot.dark);
        typography.beforeReflow = () -> beforeReflow.run();
        if (snapshot != null) typography.refreshAppearance(snapshot);
    }

    Runnable beforeReflow = () -> {};

    private void refresh(NativeAppearanceSnapshot next) {
        if (closed) return;
        snapshot = next; palette = new WebPalette(next.dark);
        if (next.layoutChanged) beforeReflow.run();
        typography.refreshAppearance(next);
        java.util.List<Consumer<NativeAppearanceSnapshot>> visible = new java.util.ArrayList<>();
        for (java.util.List<Consumer<NativeAppearanceSnapshot>> bindings : painters.values()) visible.addAll(bindings);
        for (Consumer<NativeAppearanceSnapshot> painter : visible) painter.accept(next);
    }

    void text(TextView view, String role, boolean readingRow) {
        if (closed) return;
        if (textIds.containsKey(view)) { typography.invalidate(textIds.get(view)); return; }
        String id = "chat-" + nextId++;
        textIds.put(view, id);
        // 构造时也读当前快照，复用项不能等到下一次偏好事件才得到正确初值。
        ui.applyTypography(view, role, runtime, viewportWidth());
        View.OnAttachStateChangeListener listener = new View.OnAttachStateChangeListener() {
            @Override public void onViewAttachedToWindow(View attached) {
                if (!closed && id.equals(textIds.get(view))) typography.bind(id, view, role, readingRow);
            }
            @Override public void onViewDetachedFromWindow(View detached) { typography.unbind(id); }
        };
        view.addOnAttachStateChangeListener(listener);
        if (view.isAttachedToWindow()) listener.onViewAttachedToWindow(view);
        paint(view, next -> {
            if (next.paletteChanged && id.equals(textIds.get(view))) {
                int foreground = color(NativeTypography.resolve(role, runtime.textSize()).colorName);
                view.setTextColor(foreground);
                view.setCompoundDrawableTintList(android.content.res.ColorStateList.valueOf(foreground));
            }
        });
    }

    boolean unbindText(TextView view) {
        String id = textIds.remove(view);
        if (id == null) return false;
        typography.unbind(id); painters.remove(view);
        return true;
    }

    void paint(View view, Consumer<NativeAppearanceSnapshot> painter) {
        View.OnAttachStateChangeListener listener = new View.OnAttachStateChangeListener() {
            @Override public void onViewAttachedToWindow(View attached) {
                if (closed) return;
                painters.computeIfAbsent(view, key -> new java.util.ArrayList<>()).add(painter);
                if (snapshot != null) painter.accept(initialPaint());
            }
            @Override public void onViewDetachedFromWindow(View detached) {
                java.util.List<Consumer<NativeAppearanceSnapshot>> bindings = painters.get(view);
                if (bindings != null) { bindings.remove(painter); if (bindings.isEmpty()) painters.remove(view); }
            }
        };
        view.addOnAttachStateChangeListener(listener);
        if (snapshot != null) painter.accept(initialPaint());
        if (view.isAttachedToWindow()) listener.onViewAttachedToWindow(view);
    }

    /** 新建和复用项应用完整初值，不能依赖最后一个事件恰好带有颜色或布局变化标记。 */
    private NativeAppearanceSnapshot initialPaint() {
        return new NativeAppearanceSnapshot(snapshot.theme, snapshot.textSize, snapshot.dark, snapshot.preferences, snapshot.system,
                snapshot.sequence, snapshot.paletteRevision, snapshot.typographyRevision, snapshot.layoutRevision, true, false, true, true, true);
    }

    int viewportWidth() {
        return root.getWidth() > 0 ? root.getWidth() : ui.dp(root.getResources().getConfiguration().screenWidthDp);
    }

    /** P3 只消费经典 WebPalette；未校验的自定义配色和主题派生留待 P4。 */
    int color(String role) {
        switch (role) {
            case "text": return palette.text;
            case "muted": return snapshot != null && snapshot.moreContrast ? palette.text : palette.muted;
            case "elevated": return palette.elevated;
            case "input": return palette.input;
            case "border": return snapshot != null && snapshot.moreContrast ? palette.text : palette.borderStrong;
            case "soft": return palette.soft;
            case "primary": return palette.primary;
            case "primaryHover": return palette.primaryHover;
            case "onPrimary": return palette.onPrimary;
            case "controlActive": return palette.controlActive;
            case "controlHover": return palette.controlHover;
            case "header": return snapshot != null && snapshot.reduceTransparency ? palette.elevated : palette.header;
            case "shadow": return palette.shadow;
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
        closed = true; subscription.close(); typography.close(); painters.clear(); textIds.clear();
        if (ui.chatPresentation == this) ui.chatPresentation = null;
    }
}
