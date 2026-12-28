package com.cloudgeek.spool.android;

import android.app.AlertDialog;
import android.app.Dialog;
import android.content.res.ColorStateList;
import android.view.View;
import android.view.ViewGroup;
import android.widget.Button;
import android.widget.EditText;
import android.widget.TextView;
import java.lang.ref.WeakReference;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.WeakHashMap;
import java.util.function.Consumer;

/** 显式绑定看板、会议与设置；每个窗口独立拥有度量，不借用聊天阅读区域。 */
final class NativeDomainPresentation implements AutoCloseable {
    private static final Map<NativeUi, WeakReference<NativeDomainPresentation>> owners = new WeakHashMap<>();
    private static final Map<TextView, WeakReference<NativeDomainPresentation>> textOwners = new WeakHashMap<>();
    final NativeUi ui;
    final NativeTypographyRuntime runtime = new NativeTypographyRuntime();
    final NativeTypographySession typography;
    private final View root;
    private final NativeAppearanceRuntime appearance;
    private final Map<TextView, String> ids = new WeakHashMap<>();
    private final Map<TextView, String> roles = new WeakHashMap<>();
    private final Map<TextView, View.OnAttachStateChangeListener> textListeners = new WeakHashMap<>();
    private final Map<TextView, Runnable> textCleanups = new WeakHashMap<>();
    private final Map<TextView, Boolean> tabs = new WeakHashMap<>();
    private final Map<TextView, String> typefaces = new WeakHashMap<>();
    private final Map<View, float[]> paddings = new WeakHashMap<>();
    private final Map<TextView, java.util.function.ToIntFunction<NativeAppearanceSnapshot>> colors = new WeakHashMap<>();
    private final Map<View, java.util.List<Consumer<NativeAppearanceSnapshot>>> painters = new LinkedHashMap<>();
    private final Map<android.widget.ScrollView, ScrollScope> scrolls = new LinkedHashMap<>();
    private final android.view.ViewTreeObserver.OnPreDrawListener restoreScrolls = this::restoreScrolls;
    private android.view.ViewTreeObserver scrollObserver;
    private final class ScrollScope {
        final android.widget.ScrollView viewport;
        NativeDocumentAnchor pending;
        android.view.ViewTreeObserver observer;
        int x, y, height;
        boolean restoring;
        final android.view.ViewTreeObserver.OnScrollChangedListener moved = this::observeScroll;
        ScrollScope(android.widget.ScrollView viewport) { this.viewport = viewport; }
        int contentHeight() { return viewport.getChildCount() == 0 ? 0 : viewport.getChildAt(0).getHeight(); }
        void rememberScroll() { x = viewport.getScrollX(); y = viewport.getScrollY(); height = contentHeight(); }
        void observeScroll() {
            if (!restoring && height == contentHeight() && (x != viewport.getScrollX() || y != viewport.getScrollY())) pending = null;
            rememberScroll();
        }
        void attach() {
            if (observer != null) return;
            rememberScroll(); observer = viewport.getViewTreeObserver(); observer.addOnScrollChangedListener(moved);
        }
        void capture() {
            observeScroll();
            if (pending == null && viewport.isShown()) pending = NativeDocumentAnchor.capture(viewport);
        }
        void restore() {
            if (pending == null || viewport.isLayoutRequested() || !viewport.isShown()) return;
            observeScroll();
            NativeDocumentAnchor anchor = pending; pending = null;
            if (anchor == null) return;
            restoring = true;
            try { anchor.restore(viewport); } finally { rememberScroll(); restoring = false; }
        }
        void detach() {
            pending = null;
            if (observer != null && observer.isAlive()) observer.removeOnScrollChangedListener(moved);
            observer = null;
        }
    }
    void protectScroll(android.widget.ScrollView viewport) {
        if (closed || scrolls.containsKey(viewport)) return;
        ScrollScope scope = new ScrollScope(viewport); scrolls.put(viewport, scope);
        typography.protectReflow(viewport, scope::capture);
        viewport.addOnAttachStateChangeListener(new View.OnAttachStateChangeListener() {
            public void onViewAttachedToWindow(View view) {
                if (!closed) { scrolls.put(viewport, scope); typography.protectReflow(viewport, scope::capture); scope.attach(); }
            }
            public void onViewDetachedFromWindow(View view) {
                scope.detach(); scrolls.remove(viewport); typography.unprotectReflow(viewport);
            }
        });
        if (attached && viewport.isAttachedToWindow()) scope.attach();
    }
    boolean reflowing(android.widget.ScrollView viewport) {
        ScrollScope scope = scrolls.get(viewport);
        return scope != null && (scope.pending != null || scope.restoring);
    }
    private NativeAppearancePreferences.Subscription subscription;
    private NativeAppearanceSnapshot snapshot;
    private boolean attached, closed;
    private int nextId;

    NativeDomainPresentation(NativeUi parent, View root) { this(parent, root, false); }
    /** 隔离预览只接收显式快照，绝不订阅或发布实际应用外观。 */
    NativeDomainPresentation(NativeUi parent, View root, boolean isolated) {
        this.root = root;
        NativeDomainPresentation owner = find(parent);
        appearance = isolated ? null : parent.appearanceRuntime != null ? parent.appearanceRuntime : owner != null ? owner.appearance : parent.documentPresentation != null ? parent.documentPresentation.appearance
                : parent.chatPresentation == null ? null : parent.chatPresentation.appearanceRuntime();
        ui = new NativeUi(parent.context, parent.dark, parent.locale);
        ui.inherit(parent);
        if (isolated) ui.appearanceRuntime = null;
        owners.put(ui, new WeakReference<>(this));
        snapshot = appearance == null || appearance.snapshot() == null ? NativeCodePresentation.defaults(ui) : appearance.snapshot();
        ui.refreshPresentation(snapshot, ui.presentationLocale());
        typography = new NativeTypographySession(root, ui, runtime);
        typography.detach();
        typography.beforeReflow = this::beforeReflow;
        typography.afterTypography = (view, role) -> foreground(view, role);
        typography.refreshAppearance(snapshot);
        root.addOnAttachStateChangeListener(new View.OnAttachStateChangeListener() {
            public void onViewAttachedToWindow(View view) { attach(); }
            public void onViewDetachedFromWindow(View view) { detach(); }
        });
        if (root.isAttachedToWindow()) attach();
    }
    static NativeDomainPresentation find(NativeUi ui) {
        WeakReference<NativeDomainPresentation> owner = owners.get(ui);
        return owner == null ? null : owner.get();
    }
    private void attach() {
        if (closed || attached) return;
        attached = true; typography.attach();
        scrollObserver = root.getViewTreeObserver(); scrollObserver.addOnPreDrawListener(restoreScrolls);
        for (ScrollScope scope : scrolls.values()) if (scope.viewport.isAttachedToWindow()) scope.attach();
        if (appearance != null) subscription = appearance.subscribe(this::refresh);
        refresh(appearance == null || appearance.snapshot() == null ? snapshot : appearance.snapshot());
    }
    void detach() {
        attached = false;
        if (scrollObserver != null && scrollObserver.isAlive()) scrollObserver.removeOnPreDrawListener(restoreScrolls);
        scrollObserver = null;
        for (ScrollScope scope : scrolls.values()) scope.detach();
        if (subscription != null) { subscription.close(); subscription = null; }
        typography.detach();
    }
    void preview(NativeAppearanceSnapshot next) { refresh(next); }
    private void refresh(NativeAppearanceSnapshot next) {
        if (closed) return;
        NativeTypographyProtection.Input input = new NativeTypographyProtection.Input(root);
        // 在文字和间距 painter 之前捕获；快速连续变化共享同一个待恢复锚点。
        if (next.typographyChanged || next.layoutChanged) beforeReflow();
        snapshot = next;
        ui.refreshPresentation(next, ui.presentationLocale());
        typography.refreshAppearance(next);
        var visible = new ArrayList<Consumer<NativeAppearanceSnapshot>>();
        for (var bindings : painters.values()) visible.addAll(bindings);
        for (var painter : visible) painter.accept(next);
        input.restore();
    }
    void beforeReflow() {
        if (!closed) for (ScrollScope scope : scrolls.values()) scope.capture();
    }
    private boolean restoreScrolls() {
        if (!root.isLayoutRequested()) for (ScrollScope scope : new ArrayList<>(scrolls.values())) scope.restore();
        return true;
    }
    static android.widget.ScrollView scroll(NativeUi ui) { return new Scroll(ui); }
    /** 各域视口独立保护段落／字符位置；用户操作和业务导航优先于旧布局恢复。 */
    // 仅由 scroll(NativeUi) 程序化创建，需从 NativeUi 绑定所属窗口的阅读锚点，不供 XML 膨胀。
    @android.annotation.SuppressLint("ViewConstructor")
    static class Scroll extends android.widget.ScrollView {
        private final ScrollScope scope;
        private boolean layingOut;
        Scroll(NativeUi ui) {
            super(ui.context);
            NativeDomainPresentation owner = find(ui);
            if (owner != null) owner.protectScroll(this);
            scope = owner == null ? null : owner.scrolls.get(this);
        }
        void cancelAnchor() { if (scope != null) scope.pending = null; }
        @Override public void scrollTo(int x, int y) {
            if (!layingOut && (scope == null || !scope.restoring)) cancelAnchor();
            super.scrollTo(x, y);
        }
        @Override protected void onLayout(boolean changed, int left, int top, int right, int bottom) {
            layingOut = true;
            try { super.onLayout(changed, left, top, right, bottom); } finally { layingOut = false; }
        }
        @Override public boolean dispatchTouchEvent(android.view.MotionEvent event) {
            if (event.getActionMasked() == android.view.MotionEvent.ACTION_DOWN
                    || event.getActionMasked() == android.view.MotionEvent.ACTION_MOVE) cancelAnchor();
            return super.dispatchTouchEvent(event);
        }
        @Override public boolean dispatchGenericMotionEvent(android.view.MotionEvent event) {
            if (event.getActionMasked() == android.view.MotionEvent.ACTION_SCROLL) cancelAnchor();
            return super.dispatchGenericMotionEvent(event);
        }
        @Override public boolean dispatchKeyEvent(android.view.KeyEvent event) {
            if (event.getAction() == android.view.KeyEvent.ACTION_DOWN) cancelAnchor();
            return super.dispatchKeyEvent(event);
        }
    }
    NativeAppearanceSnapshot snapshot() { return snapshot; }
    NativeAppearanceRuntime appearanceRuntime() { return appearance; }
    <T extends TextView> T text(T view, String role) {
        if (role.equals(roles.get(view))) return view;
        WeakReference<NativeDomainPresentation> previous = textOwners.get(view);
        if (previous != null && previous.get() != null && previous.get() != this) previous.get().unbindText(view);
        unbindText(view); textOwners.put(view, new WeakReference<>(this));
        if (view instanceof NativeTextView) ((NativeTextView) view).preservePresentationBuffer = true;
        String id = "domain-" + nextId++; ids.put(view, id); roles.put(view, role);
        typography.apply(view, role, role.equals("text.body"), null, viewportWidth());
        View.OnAttachStateChangeListener listener = new View.OnAttachStateChangeListener() {
            public void onViewAttachedToWindow(View attached) {
                TextView target = (TextView) attached;
                if (!closed && id.equals(ids.get(target))) {
                    ViewGroup.LayoutParams bounds = target.getLayoutParams();
                    if (bounds != null && bounds.height > 0) {
                        target.setMinimumHeight(Math.max(target.getMinimumHeight(), bounds.height));
                        bounds.height = ViewGroup.LayoutParams.WRAP_CONTENT; target.setLayoutParams(bounds);
                    }
                    typography.apply(target, role, role.equals("text.body"), null, viewportWidth());
                    typography.bind(id, target, role, role.equals("text.body"));
                }
            }
            public void onViewDetachedFromWindow(View detached) { typography.unbind(id); }
        };
        textListeners.put(view, listener); view.addOnAttachStateChangeListener(listener);
        if (view.isAttachedToWindow()) typography.bind(id, view, role, role.equals("text.body"));
        WeakReference<TextView> owner = new WeakReference<>(view);
        textCleanups.put(view, paint(view, next -> { TextView target = owner.get(); if (target != null) foreground(target, role); }));
        return view;
    }
    private void unbindText(TextView view) {
        String id = ids.remove(view); roles.remove(view);
        WeakReference<NativeDomainPresentation> owner = textOwners.get(view);
        if (owner != null && owner.get() == this) textOwners.remove(view);
        if (id != null) typography.unbind(id);
        View.OnAttachStateChangeListener listener = textListeners.remove(view);
        if (listener != null) view.removeOnAttachStateChangeListener(listener);
        Runnable cleanup = textCleanups.remove(view); if (cleanup != null) cleanup.run();
    }
    private int viewportWidth() { return root.getWidth() > 0 ? root.getWidth() : ui.dp(root.getResources().getConfiguration().screenWidthDp); }
    void textTypeface(TextView view, String family) {
        typefaces.put(view, family);
        view.setTypeface(android.graphics.Typeface.create(family, android.graphics.Typeface.NORMAL));
    }
    private void foreground(TextView view, String role) {
        String family = typefaces.get(view);
        if (family != null) {
            android.graphics.Typeface face = android.graphics.Typeface.create(family, android.graphics.Typeface.NORMAL);
            if (!face.equals(view.getTypeface())) view.setTypeface(face);
        }
        var custom = colors.get(view);
        int color = custom == null ? color(snapshot, NativeTypography.resolve(role, runtime.textSize()).colorName) : custom.applyAsInt(snapshot);
        view.setTextColor(color); view.setLinkTextColor(snapshot.palette.primary);
        view.setCompoundDrawableTintList(ColorStateList.valueOf(color));
        if (tabs.containsKey(view)) {
            int weight = NativeTypography.resolve(view.isSelected() ? "text.heading.sm" : "text.ui", runtime.textSize()).fontWeight;
            // onLayout 会刷新选项卡前景；权重未变时不得再次设置字体触发重布局循环。
            if (!NativeTypefaces.weight(weight).equals(view.getTypeface()))
                ui.typography(view, NativeTypography.resolve("text.ui", runtime.textSize()).fontSizeSp, color, weight);
        }
    }
    void tab(Button view) {
        if (tabs.put(view, Boolean.TRUE) == null) {
            text(view, "text.ui");
            WeakReference<Button> owner = new WeakReference<>(view);
            textColor(view, next -> {
                Button target = owner.get();
                return color(next, target != null && target.isSelected() ? "text" : "muted");
            });
        }
        foreground(view, "text.ui");
    }
    void textColor(TextView view, String name) { textColor(view, next -> color(next, name)); }
    void textColor(TextView view, java.util.function.ToIntFunction<NativeAppearanceSnapshot> color) {
        colors.put(view, color); int ink = color.applyAsInt(snapshot);
        view.setTextColor(ink); view.setCompoundDrawableTintList(ColorStateList.valueOf(ink));
    }
    static int color(NativeAppearanceSnapshot next, String name) {
        WebPalette palette = next.palette;
        switch (name) {
            case "muted": return palette.muted;
            case "primary": return palette.primary;
            case "onPrimary": return palette.onPrimary;
            case "error": return palette.error;
            case "success": return palette.notificationCompleted;
            case "border": return palette.borderStrong;
            default: return palette.text;
        }
    }
    TextView label(String value, String role) {
        TextView view = text(ui.text(value, Math.round(NativeTypography.resolve(role, runtime.textSize()).fontSizeSp), ui.text), role);
        if (role.equals("text.meta")) view.setFontFeatureSettings("kern, tnum");
        return view;
    }
    TextView error(String value) { TextView view = secondary(value); textColor(view, "error"); return view; }
    TextView secondary(String value) { return label(value, "text.secondary"); }
    TextView meta(String value) { TextView text = label(value, "text.meta"); text.setFontFeatureSettings("kern, tnum"); return text; }
    TextView heading(String value) { return label(value, "text.heading.sm"); }
    Button button(String value, boolean primary, Runnable click) {
        Button button = text(ui.button(value, primary, click), "text.ui");
        textColor(button, primary ? "onPrimary" : "text"); padding(button, button.getPaddingTop() / ui.context.getResources().getDisplayMetrics().density, button.getPaddingBottom() / ui.context.getResources().getDisplayMetrics().density);
        paint(button, next -> { WebPalette palette = next.palette;
            button.setBackground(ui.states(primary ? palette.primary : palette.soft, corner(next, 8), primary ? 0 : color(next, "border"),
                    primary ? palette.primaryHover : palette.controlActive, primary ? palette.primary : palette.soft,
                    primary ? palette.primaryHover : palette.controlHover)); });
        return button;
    }
    Button quiet(String value, Runnable click) { Button button = text(ui.quietButton(value, click), "text.ui"); padding(button, button.getPaddingTop() / ui.context.getResources().getDisplayMetrics().density, button.getPaddingBottom() / ui.context.getResources().getDisplayMetrics().density); return button; }
    NativeUi.IconButton icon(String kind, int size, String label, Runnable click) {
        NativeUi.IconButton view = ui.icon(kind, size, label, click);
        bindIcon(ui, view); return view;
    }
    static void bindIcon(NativeUi ui, NativeUi.IconButton view) {
        var owner = find(ui); if (owner == null) return;
        owner.paint(view, next -> {
            view.setImageTintList(ColorStateList.valueOf(color(next, "muted")));
        });
    }
    EditText field(String hint, boolean secret) {
        EditText input = text(ui.field(hint, secret), "text.input"); padding(input, input.getPaddingTop() / ui.context.getResources().getDisplayMetrics().density, input.getPaddingBottom() / ui.context.getResources().getDisplayMetrics().density);
        paint(input, next -> { WebPalette palette = next.palette; input.setHintTextColor(color(next, "muted"));
            input.setBackground(ui.states(palette.input, corner(next, 9), color(next, "border"), palette.input, palette.input)); });
        return input;
    }
    Runnable paint(View view, Consumer<NativeAppearanceSnapshot> painter) {
        painter.accept(snapshot);
        View.OnAttachStateChangeListener listener = new View.OnAttachStateChangeListener() {
            public void onViewAttachedToWindow(View attached) {
                if (closed) return;
                painters.computeIfAbsent(attached, key -> new ArrayList<>()).add(painter); painter.accept(snapshot);
            }
            public void onViewDetachedFromWindow(View detached) {
                var bindings = painters.get(detached);
                if (bindings != null) { bindings.remove(painter); if (bindings.isEmpty()) painters.remove(detached); }
            }
        };
        view.addOnAttachStateChangeListener(listener);
        if (view.isAttachedToWindow()) painters.computeIfAbsent(view, key -> new ArrayList<>()).add(painter);
        WeakReference<View> owner = new WeakReference<>(view);
        return () -> {
            View target = owner.get(); if (target == null) return;
            target.removeOnAttachStateChangeListener(listener);
            var bindings = painters.get(target);
            if (bindings != null) { bindings.remove(painter); if (bindings.isEmpty()) painters.remove(target); }
        };
    }
    int spacing(NativeAppearanceSnapshot next, float normal) { return ui.dp(normal * NativeTypography.densitySpacing(next.preferences.value("layout", "density"))); }
    float corner(NativeAppearanceSnapshot next, float normal) { return normal * NativeTypography.cornerScale(next.preferences.value("layout", "corner_style")); }
    void padding(View view, float top, float bottom) {
        float[] normal = paddings.get(view);
        if (normal != null) { normal[0] = view.getPaddingLeft(); normal[1] = top; normal[2] = view.getPaddingRight(); normal[3] = bottom; }
        else {
            normal = new float[] {view.getPaddingLeft(), top, view.getPaddingRight(), bottom}; paddings.put(view, normal);
            float[] baseline = normal;
            paint(view, next -> applyPadding(view, (int) baseline[0], spacing(next, baseline[1]), (int) baseline[2], spacing(next, baseline[3])));
        }
        applyPadding(view, (int) normal[0], spacing(snapshot, normal[1]), (int) normal[2], spacing(snapshot, normal[3]));
    }
    private static void applyPadding(View view, int left, int top, int right, int bottom) {
        // CheckedTextView 重复设置相同 padding 也可能请求布局；回收行附着时只提交真实变化。
        if (view.getPaddingLeft() != left || view.getPaddingTop() != top
                || view.getPaddingRight() != right || view.getPaddingBottom() != bottom)
            view.setPadding(left, top, right, bottom);
    }
    View gap(float normal) { View gap = ui.space(Math.round(normal)); paint(gap, next -> {
        ViewGroup.LayoutParams at = gap.getLayoutParams();
        if (at != null && at.height != spacing(next, normal)) { at.height = spacing(next, normal); gap.setLayoutParams(at); }
    }); return gap; }
    void margins(View view, float top, float bottom) { paint(view, next -> {
        if (!(view.getLayoutParams() instanceof ViewGroup.MarginLayoutParams)) return;
        var at = (ViewGroup.MarginLayoutParams) view.getLayoutParams(); int above = spacing(next, top), below = spacing(next, bottom);
        if (at.topMargin != above || at.bottomMargin != below) { at.topMargin = above; at.bottomMargin = below; view.setLayoutParams(at); }
    }); }
    void surface(View view, String surface, float radius, boolean border) { paint(view, next -> {
        WebPalette palette = next.palette;
        int fill = surface.equals("sidebar") ? palette.sidebar : surface.equals("elevated") ? palette.elevated : palette.surface;
        view.setBackground(ui.shape(fill, corner(next, radius), border ? color(next, "border") : 0));
    }); }
    static void bindText(NativeUi ui, TextView view, String role) { var owner = find(ui); if (owner != null) owner.text(view, role); }
    static void bindButton(NativeUi ui, Button view, boolean primary) {
        var owner = find(ui); if (owner == null) return;
        owner.text(view, "text.ui"); owner.textColor(view, primary ? "onPrimary" : "text");
        float density = view.getResources().getDisplayMetrics().density;
        owner.padding(view, view.getPaddingTop() / density, view.getPaddingBottom() / density);
    }
    static void bindPadding(NativeUi ui, View view, float top, float bottom) { var owner = find(ui); if (owner != null) owner.padding(view, top, bottom); }
    static View gap(NativeUi ui, float normal) { var owner = find(ui); return owner == null ? ui.space(Math.round(normal)) : owner.gap(normal); }
    static TextView label(NativeUi ui, String value, String role, float oldSize, int oldColor) {
        var owner = find(ui);
        TextView view = owner == null ? ui.text(value, Math.round(oldSize), oldColor) : owner.label(value, role);
        if (owner != null && oldColor != ui.text && oldColor != ui.muted && oldColor != ui.subtle) {
            if (oldColor == ui.error) owner.textColor(view, "error");
            else if (oldColor == ui.primary) owner.textColor(view, "primary");
            else if (oldColor == ui.onPrimary) owner.textColor(view, "onPrimary");
            else if (oldColor == ui.noticeText) owner.textColor(view, next -> next.palette.noticeText);
        }
        return view;
    }
    static TextView heading(NativeUi ui, String value, String role, float oldSize) { return label(ui, value, role, oldSize, ui.text); }
    static EditText field(NativeUi ui, String hint, boolean secret) { var owner = find(ui); return owner == null ? ui.field(hint, secret) : owner.field(hint, secret); }
    static Button button(NativeUi ui, String value, boolean primary, Runnable click) { var owner = find(ui); return owner == null ? ui.button(value, primary, click) : owner.button(value, primary, click); }
    static void bindMargins(NativeUi ui, View view, float top, float bottom) { var owner = find(ui); if (owner != null) owner.margins(view, top, bottom); }
    static void bindSurface(NativeUi ui, View view, String surface, float radius, boolean border) { var owner = find(ui); if (owner != null) owner.surface(view, surface, radius, border); }
    static void bindTextColor(NativeUi ui, TextView view, String color) { var owner = find(ui); if (owner != null) owner.textColor(view, color); }
    static float corner(NativeUi ui, float radius) { var owner = find(ui); return owner == null || radius >= 50 ? radius : owner.corner(owner.snapshot(), radius); }
    static int spacing(NativeUi ui, float normal) { var owner = find(ui); return owner == null ? ui.dp(normal) : owner.spacing(owner.snapshot(), normal); }
    static void bindBackground(NativeUi ui, View view, java.util.function.Supplier<android.graphics.drawable.Drawable> background) { var owner = find(ui); if (owner != null) owner.paint(view, next -> view.setBackground(background.get())); }
    static void bindCanvas(NativeUi ui, View view, android.graphics.Paint paint, String role, Runnable metrics) {
        var owner = find(ui); if (owner == null) return;
        boolean[] measured = {false};
        owner.paint(view, next -> {
            NativeTypography.TextStyle style = NativeTypography.resolve(role, next.textSize);
            if (!measured[0] || next.typographyChanged || next.layoutChanged) {
                measured[0] = true;
                paint.setTextSize(android.util.TypedValue.applyDimension(android.util.TypedValue.COMPLEX_UNIT_SP, style.fontSizeSp, view.getResources().getDisplayMetrics()));
                paint.setTypeface(NativeTypefaces.weight(style.fontWeight)); metrics.run(); view.requestLayout();
            }
            paint.setColor(color(next, style.colorName)); view.invalidate();
        });
    }

    /** 按平台弹窗公开的标题、消息、按钮与列表槽位绑定，不遍历任意自定义内容。 */
    static NativeDomainPresentation alert(NativeUi parent, AlertDialog dialog) {
        var owner = new NativeDomainPresentation(parent, dialog.getWindow().getDecorView());
        owner.chrome(dialog); return owner;
    }
    void chrome(AlertDialog dialog) {
        NativeDomainPresentation owner = this;
        // 平台标题只有内部资源名，没有公开 R.id；只查系统标题槽位，找不到就跳过绑定。
        @android.annotation.SuppressLint("DiscouragedApi")
        int titleID = ui.context.getResources().getIdentifier("alertTitle", "id", "android");
        TextView title = dialog.findViewById(titleID), message = dialog.findViewById(android.R.id.message);
        if (title != null) owner.text(title, "text.heading.md");
        if (message != null) owner.text(message, "text.secondary");
        for (int which : new int[] {Dialog.BUTTON_POSITIVE, Dialog.BUTTON_NEGATIVE, Dialog.BUTTON_NEUTRAL}) {
            Button button = dialog.getButton(which); if (button != null) owner.text(button, "text.ui");
        }
        if (dialog.getListView() != null) {
            android.widget.ListAdapter original = dialog.getListView().getAdapter();
            dialog.getListView().setAdapter(new android.widget.BaseAdapter() {
                public int getCount() { return original.getCount(); }
                public Object getItem(int position) { return original.getItem(position); }
                public long getItemId(int position) { return original.getItemId(position); }
                public boolean isEnabled(int position) { return original.isEnabled(position); }
                public View getView(int position, View convert, ViewGroup parent) {
                    View view = original.getView(position, convert, parent);
                    if (view instanceof TextView) owner.text((TextView) view, "text.ui");
                    return view;
                }
            });
        }
    }
    @Override public void close() {
        if (closed) return;
        closed = true; detach(); scrolls.clear();
        for (TextView view : new ArrayList<>(ids.keySet())) unbindText(view);
        typography.close(); painters.clear(); ids.clear(); roles.clear(); colors.clear(); tabs.clear(); owners.remove(ui);
    }
}
