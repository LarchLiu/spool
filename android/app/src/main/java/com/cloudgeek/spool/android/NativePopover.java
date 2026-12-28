package com.cloudgeek.spool.android;

import android.graphics.Rect;
import android.graphics.drawable.ColorDrawable;
import android.view.Gravity;
import android.view.View;
import android.widget.LinearLayout;
import android.widget.PopupWindow;
import android.widget.ScrollView;
import android.widget.TextView;

/** Reusable anchored, scrollable Web-style menu with keyboard/outside dismissal. */
final class NativePopover {
    static NativePopover actions(NativeUi ui) { return new NativePopover(ui, 200, 8, 5, 16); }
    static NativePopover model(NativeUi ui) { return new NativePopover(ui, 320, 17, 1, 46); }
    // Content padding includes the Web border, which NativeSurface paints inside its bounds.
    static NativePopover permission(NativeUi ui) {
        NativePopover menu = new NativePopover(ui, 320, 13, 9, 48);
        menu.permissionMode = true;
        return menu;
    }
    static NativePopover commands(NativeUi ui) {
        NativePopover menu = new NativePopover(ui, 390, 20, 6, 0);
        menu.commandMode = true;
        menu.restyle(20, ui.borderStrong, 6, 24, ui.shadow);
        menu.window.setFocusable(false);
        menu.window.setInputMethodMode(PopupWindow.INPUT_METHOD_NEEDED);
        return menu;
    }
    static NativePopover workspace(NativeUi ui) {
        NativePopover popup = new NativePopover(ui, 420, 10, 13, 16);
        popup.workspaceMode = true;
        popup.restyle(10, ui.line, 8, 30, 0x22000000);
        return popup;
    }
    static NativePopover queuedMessage(NativeUi parent, Runnable edit) {
        NativePopover menu = new NativePopover(parent, 180, 9, 5, 16);
        NativeUi ui = menu.ui;
        menu.queuedMessageMode = true;
        menu.restyle(9, ui.line, 6, 24, 0x22000000);
        LinearLayout row = menu.selectOption(ui.t("Edit message"), "pencil", 14, 8, ui.text, edit);
        // Web rows are 32px tall; touch needs the platform minimum target.
        row.setMinimumHeight(ui.dp(48));
        android.graphics.drawable.StateListDrawable background = new android.graphics.drawable.StateListDrawable();
        for (int state : new int[] {android.R.attr.state_pressed, android.R.attr.state_hovered, android.R.attr.state_activated})
            background.addState(new int[] {state}, ui.shape(ui.hover, 5, 0));
        background.addState(new int[0], ui.shape(0, 5, 0));
        row.setBackground(background);
        // Like :focus-visible, keyboard focus is highlighted but touch focus is not.
        row.setOnFocusChangeListener((view, focused) -> view.setActivated(focused && !view.isInTouchMode()));
        TextView label = (TextView) row.getChildAt(1);
        menu.presentation.text(label, "text.ui"); menu.presentation.padding(row, 8, 8);
        menu.presentation.paint(row, next -> {
            android.graphics.drawable.StateListDrawable states = new android.graphics.drawable.StateListDrawable();
            for (int state : new int[] {android.R.attr.state_pressed, android.R.attr.state_hovered, android.R.attr.state_activated})
                states.addState(new int[] {state}, ui.shape(ui.hover, menu.presentation.corner(next, 5), 0));
            states.addState(new int[0], ui.shape(0, menu.presentation.corner(next, 5), 0)); row.setBackground(states);
        });
        return menu;
    }

    final LinearLayout content;
    Runnable dismissed;
    final NativeUi ui;
    final NativeDomainPresentation presentation;
    private final NativeUi parentUi;
    private final PopupWindow window;
    private final ScrollView scroll;
    private final NativePopupFrame frame;
    private final int requestedWidth;
    private final int viewportReserve;
    private java.lang.ref.WeakReference<View> anchor;
    private boolean above;
    private boolean selectMode;
    private int selectMinimumWidth = 180;
    private int selectRowHeight = 36;
    private int selectMaximumRows;
    private boolean onlineMode;
    private boolean operatorMode;
    private boolean permissionMode;
    private boolean commandMode;
    private boolean workspaceMode;
    private boolean queuedMessageMode;
    private String search = "";
    private long searchAt;
    private android.view.ViewTreeObserver observer;
    private final android.view.ViewTreeObserver.OnGlobalLayoutListener layoutObserver = () -> scheduleResize();
    private final android.view.ViewTreeObserver.OnScrollChangedListener scrollObserver = () -> { if (operatorMode) dismiss(); else scheduleResize(); };
    private final Runnable resize = this::relayout;
    private final View.OnAttachStateChangeListener attachmentObserver = new View.OnAttachStateChangeListener() {
        @Override public void onViewAttachedToWindow(View view) {}
        @Override public void onViewDetachedFromWindow(View view) { dismiss(); }
    };

    NativePopover(NativeUi ui, int width, int radius, int padding) {
        this(ui, width, radius, padding, 32);
    }

    NativePopover(NativeUi parent, int width, int radius, int padding, int viewportReserve) {
        parentUi = parent;
        content = parent.padded(padding, padding);
        presentation = new NativeDomainPresentation(parent, content);
        NativeUi ui = presentation.ui;
        this.ui = ui;
        requestedWidth = ui.dp(width);
        this.viewportReserve = ui.dp(viewportReserve);
        presentation.padding(content, padding, padding);
        scroll = new ScrollView(ui.context);
        scroll.setFillViewport(false);
        scroll.setVerticalScrollBarEnabled(false);
        scroll.setBackground(null);
        scroll.addView(content, new ScrollView.LayoutParams(-1, -2));
        frame = new NativePopupFrame(ui, scroll, radius, ui.borderStrong, 12, 40, ui.shadow);
        frame.escape = () -> {
            View target = this.anchor == null ? null : this.anchor.get();
            dismiss();
            if (target != null && target.isAttachedToWindow()) target.requestFocus();
        };
        window = new PopupWindow(frame, ui.dp(width), -2, true);
        window.setBackgroundDrawable(new ColorDrawable(0x00000000));
        window.setOutsideTouchable(true);
        window.setElevation(0);
        bindOutsideDismissal();
        window.setInputMethodMode(PopupWindow.INPUT_METHOD_NOT_NEEDED);
        window.setOnDismissListener(() -> {
            // Some production popovers (session workspace) reopen the same controls.
            // Detach owns observer/subscription cleanup without destroying their bindings.
            presentation.detach();
            if (parentUi.activePopover == this) parentUi.activePopover = null;
            if (ui.activePopover == this) ui.activePopover = null;
            scroll.removeCallbacks(resize);
            unobserve();
            View target = this.anchor == null ? null : this.anchor.get();
            if (target instanceof NativeUi.ChoiceButton) target.setActivated(false);
            if (selectMode && target != null && target.isAttachedToWindow()) target.requestFocus();
            if (dismissed != null) dismissed.run();
        });
        content.addOnLayoutChangeListener((view, left, top, right, bottom, oldLeft, oldTop, oldRight, oldBottom) -> {
            if (!window.isShowing() || bottom - top == oldBottom - oldTop) return;
            scroll.removeCallbacks(resize);
            scroll.post(resize);
        });
    }

    // 仅拦截面板外触摸关闭菜单，不处理菜单项点击；键盘 Esc／系统返回亦可关闭，菜单项保留读屏操作。
    @android.annotation.SuppressLint("ClickableViewAccessibility")
    private void bindOutsideDismissal() {
        window.setTouchInterceptor((view, event) -> {
            if (event.getActionMasked() == android.view.MotionEvent.ACTION_OUTSIDE
                    || event.getActionMasked() == android.view.MotionEvent.ACTION_DOWN && !frame.hitsPanel(event.getX(), event.getY())) {
                dismiss(); return true;
            }
            return false;
        });
    }

    private void scheduleResize() {
        scroll.removeCallbacks(resize);
        if (window.isShowing()) scroll.post(resize);
    }

    private void unobserve() {
        View target = anchor == null ? null : anchor.get();
        if (target != null) target.removeOnAttachStateChangeListener(attachmentObserver);
        if (observer != null && observer.isAlive()) {
            observer.removeOnGlobalLayoutListener(layoutObserver);
            observer.removeOnScrollChangedListener(scrollObserver);
        }
        observer = null;
    }

    LinearLayout selectOption(String title, boolean selected, Runnable click) {
        return selectOption(title, "", selected, click);
    }

    LinearLayout actionOption(String title, String icon, boolean danger, boolean enabled, Runnable click) {
        LinearLayout row = selectOption(title, icon, 16, 10, danger ? ui.error : 0, () -> {
            dismiss(); click.run();
        });
        row.setMinimumHeight(ui.dp(48)); row.setEnabled(enabled); row.setAlpha(enabled ? 1f : .5f);
        return row;
    }

    void showActions(View anchor) {
        int initial = -1;
        for (int i = 0; i < content.getChildCount(); i++) if (content.getChildAt(i).isEnabled() && content.getChildAt(i).isFocusable()) { initial = i; break; }
        showSelect(anchor, initial, 180, 48);
    }

    /** Adds an option led by an icon; a non-zero color replaces the default label and icon colors. */
    LinearLayout selectOption(String title, String icon, int iconSize, int iconGap, int color, Runnable click) {
        LinearLayout row = selectOption(title, "", false, click);
        android.widget.ImageView symbol = ui.decorativeIcon(icon, iconSize);
        if (color != 0) {
            TextView label = (TextView) row.getChildAt(0);
            label.setTextColor(color);
            NativeDomainPresentation domain = NativeDomainPresentation.find(ui);
            if (domain != null) domain.textColor(label, color == ui.error ? "error" : "text");
            symbol.setImageTintList(android.content.res.ColorStateList.valueOf(color));
        }
        NativeDomainPresentation iconOwner = NativeDomainPresentation.find(ui);
        boolean danger = color != 0 && color == ui.error;
        if (iconOwner != null) iconOwner.paint(symbol, next -> symbol.setImageTintList(android.content.res.ColorStateList.valueOf(
                danger ? NativeDomainPresentation.color(next, "error") : next.palette.text)));
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(ui.dp(iconSize), ui.dp(iconSize));
        params.setMarginEnd(ui.dp(iconGap));
        row.addView(symbol, 0, params);
        return row;
    }

    LinearLayout selectOption(String title, String description, boolean selected, Runnable click) {
        LinearLayout row = optionRow(title, description, selected, click);
        content.addView(row, new LinearLayout.LayoutParams(-1, -2));
        return row;
    }

    /** 同样用于分组选择器，键盘导航遵循实际选项行。 */
    LinearLayout optionRow(String title, String description, boolean selected, Runnable click) {
        LinearLayout row = ui.row();
        row.setMinimumHeight(ui.dp(36));
        row.setPadding(ui.dp(8), ui.dp(8), ui.dp(8), ui.dp(8));
        row.setBackground(ui.states(selected ? ui.controlHover : 0x00000000, 6, 0, ui.controlHover, 0x00000000,
                selected ? ui.controlHover : (ui.controlHover & 0x00ffffff) | 0x80000000));
        TextView label = ui.text(title, 12, ui.text);
        ui.fixedLineHeight(label, 1.2f);
        NativeDomainPresentation domain = NativeDomainPresentation.find(ui);
        if (domain != null) {
            domain.text(label, "text.ui"); domain.padding(row, 8, 8);
            domain.paint(row, next -> {
                int hover = next.palette.controlHover;
                row.setBackground(ui.states(selected ? hover : 0x00000000, domain.corner(next, 6), 0, hover, 0x00000000,
                        selected ? hover : (hover & 0x00ffffff) | 0x80000000));
            });
        }
        if (description.isEmpty()) {
            label.setSingleLine(true);
            label.setEllipsize(android.text.TextUtils.TruncateAt.END);
            row.addView(label, new LinearLayout.LayoutParams(0, -2, 1));
        } else {
            LinearLayout copy = ui.column(); copy.addView(label);
            copy.addView(NativeDomainPresentation.label(ui, description, "text.secondary", 11, ui.muted));
            row.addView(copy, new LinearLayout.LayoutParams(0, -2, 1));
        }
        if (selected) {
            android.widget.ImageView check = ui.decorativeIcon("check", 14);
            check.setImageTintList(android.content.res.ColorStateList.valueOf(ui.text));
            if (domain != null) domain.paint(check, next -> check.setImageTintList(android.content.res.ColorStateList.valueOf(next.palette.text)));
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(ui.dp(14), ui.dp(14));
            params.setMarginStart(ui.dp(8));
            row.addView(check, params);
        }
        row.setSelected(selected);
        ui.focusOnPress(row);
        row.setContentDescription(title);
        row.setAccessibilityDelegate(new View.AccessibilityDelegate() {
            @Override public void onInitializeAccessibilityNodeInfo(View view, android.view.accessibility.AccessibilityNodeInfo info) {
                super.onInitializeAccessibilityNodeInfo(view, info);
                info.setClassName("android.widget.Button");
                info.setSelected(selected);
            }
        });
        row.setOnClickListener(view -> click.run());
        row.setOnKeyListener((view, code, event) -> {
            if (event.getAction() != android.view.KeyEvent.ACTION_DOWN) return false;
            if (code == android.view.KeyEvent.KEYCODE_ESCAPE || code == android.view.KeyEvent.KEYCODE_BACK || code == android.view.KeyEvent.KEYCODE_TAB) {
                dismiss();
                return true;
            }
            java.util.List<View> items = new java.util.ArrayList<>();
            focusableRows(content, items);
            int count = items.size(), index = items.indexOf(row), next = -1;
            if (count == 0) return false;
            if (code == android.view.KeyEvent.KEYCODE_DPAD_DOWN) next = (index + 1) % count;
            else if (code == android.view.KeyEvent.KEYCODE_DPAD_UP) next = (index - 1 + count) % count;
            else if (code == android.view.KeyEvent.KEYCODE_MOVE_HOME) next = 0;
            else if (code == android.view.KeyEvent.KEYCODE_MOVE_END) next = count - 1;
            else if (!event.isCtrlPressed() && !event.isAltPressed() && !event.isMetaPressed()) {
                int character = event.getUnicodeChar();
                if (character > 32 && !Character.isISOControl(character)) {
                    String text = new String(Character.toChars(character)).toLowerCase(java.util.Locale.ROOT);
                    search = event.getEventTime() - searchAt > 700 ? text : search + text;
                    searchAt = event.getEventTime();
                    String query = search.codePoints().allMatch(ch -> ch == text.codePointAt(0)) ? text : search;
                    for (int offset = 1; offset <= count; offset++) {
                        int candidate = (index + offset) % count;
                        if (String.valueOf(items.get(candidate).getContentDescription()).toLowerCase(java.util.Locale.ROOT).startsWith(query)) {
                            next = candidate;
                            break;
                        }
                    }
                }
            }
            if (next < 0) return false;
            items.get(next).requestFocus();
            return true;
        });
        return row;
    }

    /** 原生和 Agent 目录共用单行模型几何。 */
    static LinearLayout modelOptionRow(NativeUi ui, String title, String description, boolean remote,
            boolean selected, Runnable click) {
        LinearLayout row = ui.row();
        row.setPadding(ui.dp(10), ui.dp(8), ui.dp(10), ui.dp(8));
        row.setBackground(ui.states(selected ? ui.selected : 0, 7, 0, ui.selected, 0));
        TextView name = NativeDomainPresentation.label(ui, title, "text.ui", 12, ui.text);
        NativeDomainPresentation.bindPadding(ui, row, 8, 8);
        NativeDomainPresentation.bindBackground(ui, row, () -> ui.states(selected ? ui.selected : 0, NativeDomainPresentation.corner(ui, 7), 0, ui.selected, 0));
        LinearLayout copy = ui.column();
        if (remote) {
            copy.addView(name);
            if (!description.isEmpty()) copy.addView(NativeDomainPresentation.label(ui, description, "text.secondary", 11, ui.muted));
        }
        row.addView(remote ? copy : name, new LinearLayout.LayoutParams(0, -2, 1));
        if (selected) {
            LinearLayout.LayoutParams check = new LinearLayout.LayoutParams(ui.dp(14), ui.dp(14));
            check.setMarginStart(ui.dp(10));
            row.addView(ui.decorativeIcon("check", 14), check);
        }
        row.setContentDescription(description.isEmpty() ? title : title + ", " + description);
        row.setTooltipText(description.isEmpty() ? null : description);
        row.setFocusable(true); row.setDefaultFocusHighlightEnabled(false); row.setSelected(selected);
        row.setOnClickListener(view -> { if (view.isEnabled()) click.run(); });
        return row;
    }

    static void checkableButtonAccessibility(View row) {
        row.setAccessibilityDelegate(new View.AccessibilityDelegate() {
            @Override public void onInitializeAccessibilityNodeInfo(View view, android.view.accessibility.AccessibilityNodeInfo info) {
                super.onInitializeAccessibilityNodeInfo(view, info);
                info.setClassName("android.widget.Button"); info.setCheckable(true); info.setChecked(view.isSelected());
            }
        });
        if (row instanceof android.view.ViewGroup) {
            android.view.ViewGroup group = (android.view.ViewGroup) row;
            for (int i = 0; i < group.getChildCount(); i++) group.getChildAt(i).setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
        }
    }

    /** Agent 权限采用原生权限行，不套通用设置行。 */
    View permissionOptionRow(String title, String description, boolean selected, Runnable click) {
        return new PermissionOption(ui, title, ui.text, description, selected, true, click);
    }

    /** Shared permission option row used by both native PermissionPicker and agent configuration popover. */
    // 依赖 NativeUi、权限状态与业务点击回调，仅程序化构造，不支持 XML 布局加载。
    @android.annotation.SuppressLint("ViewConstructor")
    static final class PermissionOption extends android.widget.FrameLayout implements NativeMarkdownFlowBox {
        private final NativeUi ui;
        final TextView title, detail;
        final android.widget.ImageView check;
        private float height, titleHeight;

        PermissionOption(NativeUi ui, String name, int titleColor, String description, boolean selected, boolean enabled, Runnable click) {
            super(ui.context);
            this.ui = ui;
            title = NativeDomainPresentation.label(ui, name, "text.label", 12, titleColor);
            detail = NativeDomainPresentation.label(ui, description, "text.secondary", 10, ui.muted);
            detail.setVisibility(description.isEmpty() ? GONE : VISIBLE);
            setMinimumHeight(ui.dp(48)); setPadding(ui.dp(9), ui.dp(9), ui.dp(9), ui.dp(9));
            NativeDomainPresentation.bindPadding(ui, this, 9, 9);
            addView(title); addView(detail);
            check = selected ? ui.decorativeIcon("check", 15) : null;
            if (check != null) { check.setImageTintList(android.content.res.ColorStateList.valueOf(ui.text)); addView(check); }
            setSelected(selected); setEnabled(enabled); setAlpha(enabled ? 1f : .5f);
            setBackground(ui.states(selected ? ui.soft : 0, 7, 0, ui.soft, selected ? ui.soft : 0));
            NativeDomainPresentation.bindBackground(ui, this, () -> ui.states(isSelected() ? ui.soft : 0,
                    NativeDomainPresentation.corner(ui, 7), 0, ui.soft, isSelected() ? ui.soft : 0));
            NativeDomainPresentation owner = NativeDomainPresentation.find(ui);
            if (owner != null && check != null) owner.paint(check, next -> check.setImageTintList(android.content.res.ColorStateList.valueOf(NativeDomainPresentation.color(next, "text"))));
            ui.focusOnPress(this); ui.buttonKeys(this);
            setContentDescription(description.isEmpty() ? name : name + ", " + description);
            setOnClickListener(view -> { if (view.isEnabled()) click.run(); });
            checkableButtonAccessibility(this);
        }

        @Override protected void onMeasure(int widthSpec, int heightSpec) {
            int width = MeasureSpec.getSize(widthSpec), copyWidth = Math.max(0, width - ui.dp(18) - (check == null ? 0 : ui.dp(25)));
            int copy = MeasureSpec.makeMeasureSpec(copyWidth, MeasureSpec.EXACTLY), natural = MeasureSpec.makeMeasureSpec(0, MeasureSpec.UNSPECIFIED);
            title.measure(copy, natural); if (detail.getVisibility() != GONE) detail.measure(copy, natural);
            titleHeight = title.getMeasuredHeight();
            float content = titleHeight + (detail.getVisibility() == GONE ? 0 : NativeDomainPresentation.spacing(ui, 3) + detail.getMeasuredHeight());
            height = Math.max(getMinimumHeight(), content + getPaddingTop() + getPaddingBottom());
            if (check != null) check.measure(MeasureSpec.makeMeasureSpec(ui.dp(15), MeasureSpec.EXACTLY), MeasureSpec.makeMeasureSpec(ui.dp(15), MeasureSpec.EXACTLY));
            setMeasuredDimension(width, resolveSize(Math.round(height), heightSpec));
        }

        @Override protected void onLayout(boolean changed, int l, int t, int r, int b) {
            int x = getPaddingLeft();
            int content = Math.round(titleHeight) + (detail.getVisibility() == GONE ? 0 : NativeDomainPresentation.spacing(ui, 3) + detail.getMeasuredHeight());
            int y = getPaddingTop() + Math.max(0, (getHeight() - getPaddingTop() - getPaddingBottom() - content) / 2);
            title.layout(x, y, x + title.getMeasuredWidth(), y + title.getMeasuredHeight());
            if (detail.getVisibility() != GONE) {
                int detailY = y + title.getMeasuredHeight() + NativeDomainPresentation.spacing(ui, 3);
                detail.layout(x, detailY, x + detail.getMeasuredWidth(), detailY + detail.getMeasuredHeight());
            }
            if (check != null) {
                int left = getWidth() - ui.dp(24), top = (getHeight() - ui.dp(15)) / 2;
                check.layout(left, top, left + ui.dp(15), top + ui.dp(15));
            }
        }

        @Override public float cssHeight() { return height; }
    }

    private static void focusableRows(View view, java.util.List<View> items) {
        if (!view.isEnabled() || view.getVisibility() != View.VISIBLE) return;
        if (view.isFocusable()) { items.add(view); return; }
        if (view instanceof android.view.ViewGroup) {
            android.view.ViewGroup group = (android.view.ViewGroup) view;
            for (int i = 0; i < group.getChildCount(); i++) focusableRows(group.getChildAt(i), items);
        }
    }

    void showSelect(View anchor, int initial) {
        showSelect(anchor, initial, 180);
    }

    void showSelect(View anchor, int initial, int minimumWidth) {
        showSelect(anchor, initial, minimumWidth, 36);
    }

    void showSelect(View anchor, int initial, int minimumWidth, int rowHeight) {
        showSelect(anchor, initial, minimumWidth, rowHeight, 0);
    }

    void showSelect(View anchor, int initial, int minimumWidth, int rowHeight, int maximumRows) {
        selectMode = true;
        selectMinimumWidth = minimumWidth;
        selectRowHeight = rowHeight;
        selectMaximumRows = maximumRows;
        restyle(10, ui.borderStrong, 8, 28, 0x33000000);
        show(anchor, false);
        if (initial >= 0 && initial < content.getChildCount()) content.getChildAt(initial).requestFocus();
    }

    void showOnline(View anchor) {
        onlineMode = true;
        content.setPadding(ui.dp(16), ui.dp(13), ui.dp(16), ui.dp(13)); presentation.padding(content, 13, 13);
        restyle(12, ui.line, 8, 30, ui.shadow);
        show(anchor, false);
    }

    void showOperators(View anchor) {
        operatorMode = true;
        content.setPadding(ui.dp(7), ui.dp(7), ui.dp(7), ui.dp(7)); presentation.padding(content, 7, 7);
        restyle(12, ui.line, 8, 30, ui.shadow);
        show(anchor, false);
    }

    void show(View anchor, boolean above) {
        parentUi.dismissMenus();
        parentUi.activePopover = this;
        ui.activePopover = this;
        this.anchor = new java.lang.ref.WeakReference<>(anchor);
        this.above = above;
        relayout();
        if (window.isShowing()) {
            if (anchor instanceof NativeUi.ChoiceButton) anchor.setActivated(true);
            unobserve();
            observer = anchor.getViewTreeObserver();
            observer.addOnGlobalLayoutListener(layoutObserver);
            observer.addOnScrollChangedListener(scrollObserver);
            anchor.addOnAttachStateChangeListener(attachmentObserver);
            if (queuedMessageMode && content.getChildCount() > 0) {
                // The popup is not attached yet, so the trigger tells whether it was opened by keyboard.
                View first = content.getChildAt(0);
                first.requestFocus(); first.setActivated(first.isFocused() && !anchor.isInTouchMode());
            }
        }
    }

    private void restyle(int radius, int border, float shadowY, float blur, int color) {
        if (window.isShowing()) dismiss();
        frame.restyle(radius, border, shadowY, blur, color);
    }

    View panel() { return frame.surface; }

    void reveal(View row) {
        content.post(() -> {
            if (row.getParent() == null && row != content) return;
            int top = row == content ? 0 : row.getTop(), bottom = row == content ? 0 : row.getBottom();
            if (top < scroll.getScrollY()) scroll.scrollTo(0, top);
            else if (bottom > scroll.getScrollY() + scroll.getHeight()) scroll.scrollTo(0, bottom - scroll.getHeight());
        });
    }

    // windowX 来自屏幕物理左坐标，改用 START 会在 RTL 下改变定位原点。
    @android.annotation.SuppressLint("RtlHardcoded")
    private void place(View anchor, Rect viewport, int x, int y, int width, int height) {
        if (viewport.isEmpty() || width <= 0 || height <= 0) { dismiss(); return; }
        Rect bounds = frame.place(viewport, x, y, width, height);
        int[] screen = new int[2], inWindow = new int[2];
        anchor.getLocationOnScreen(screen); anchor.getLocationInWindow(inWindow);
        int windowX = bounds.left - screen[0] + inWindow[0], windowY = bounds.top - screen[1] + inWindow[1];
        if (window.isShowing()) window.update(windowX, windowY, bounds.width(), bounds.height());
        else {
            window.setWidth(bounds.width()); window.setHeight(bounds.height());
            window.showAtLocation(anchor, Gravity.TOP | Gravity.LEFT, windowX, windowY);
        }
    }

    private int contentHeight(int width) {
        content.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
        return content.getMeasuredHeight();
    }

    private int clampX(Rect viewport, int x, int width, int margin) {
        return Math.max(viewport.left + margin, Math.min(x, viewport.right - width - margin));
    }

    private void relayout() {
        View anchor = this.anchor == null ? null : this.anchor.get();
        if (anchor == null || !anchor.isAttachedToWindow()) { dismiss(); return; }
        Rect viewport = new Rect();
        anchor.getWindowVisibleDisplayFrame(viewport);
        int width = Math.max(ui.dp(1), Math.min(requestedWidth, viewport.width() - viewportReserve));
        int[] position = new int[2];
        anchor.getLocationOnScreen(position);
        if (queuedMessageMode) {
            int height = Math.min(contentHeight(width), viewport.height() - ui.dp(16));
            int x = clampX(viewport, position[0] + anchor.getWidth() - width, width, ui.dp(8));
            // The measured menu sits wholly above its trigger, or below when there is no room.
            int y = position[1] - height - ui.dp(6);
            if (y < viewport.top + ui.dp(8)) y = position[1] + anchor.getHeight() + ui.dp(4);
            place(anchor, viewport, x, y, width, height);
            return;
        }
        if (workspaceMode) {
            int height = Math.min(Math.max(1, viewport.height() - ui.dp(16)), contentHeight(width));
            int x = clampX(viewport, position[0], width, ui.dp(8));
            int y = Math.max(viewport.top + ui.dp(8), Math.min(position[1] + anchor.getHeight() + ui.dp(8), viewport.bottom - height - ui.dp(8)));
            place(anchor, viewport, x, y, width, height);
            return;
        }
        if (commandMode) {
            width = Math.max(ui.dp(1), Math.min(viewport.width(), anchor.getWidth() - ui.dp(2)));
            content.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
            int maximum = Math.min(ui.dp(320), viewport.height() / 2);
            maximum = Math.min(maximum, Math.max(1, position[1] - viewport.top - ui.dp(8)));
            int height = Math.min(maximum, content.getMeasuredHeight());
            place(anchor, viewport, position[0] + ui.dp(1), position[1] + ui.dp(1) - height - ui.dp(8), width, height);
            return;
        }
        if (permissionMode) {
            content.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY),
                    View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
            int height = Math.min(Math.min(ui.dp(580), Math.round(viewport.height() * .65f)), content.getMeasuredHeight());
            place(anchor, viewport, position[0] - ui.dp(35), position[1] - height - ui.dp(12), width, height);
            return;
        }
        if (operatorMode) {
            width = Math.max(ui.dp(1), Math.min(ui.dp(240), viewport.width() - ui.dp(16)));
            int height = Math.min(Math.min(ui.dp(320), viewport.height() - ui.dp(16)), contentHeight(width));
            int x = clampX(viewport, position[0], width, ui.dp(8));
            int y = position[1] - height - ui.dp(6);
            if (y < viewport.top + ui.dp(8)) y = position[1] + anchor.getHeight() + ui.dp(6);
            y = Math.max(viewport.top + ui.dp(8), Math.min(y, viewport.bottom - height - ui.dp(8)));
            place(anchor, viewport, x, y, width, height);
            return;
        }
        if (onlineMode) {
            int maximumWidth = Math.min(ui.dp(360), Math.max(ui.dp(1), viewport.width() - ui.dp(24)));
            content.measure(View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED), View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
            width = Math.min(maximumWidth, Math.max(ui.dp(210), content.getMeasuredWidth()));
            content.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
            int height = Math.min(Math.min(ui.dp(520), Math.round(viewport.height() * .7f)), content.getMeasuredHeight());
            int x = position[0] + anchor.getWidth() - width;
            x = Math.max(viewport.left + ui.dp(12), Math.min(x, viewport.right - width - ui.dp(12)));
            int y = position[1] + anchor.getHeight() + ui.dp(8);
            place(anchor, viewport, x, y, width, height);
            return;
        }
        if (selectMode) {
            if (!anchor.isEnabled() || position[1] + anchor.getHeight() <= viewport.top || position[1] >= viewport.bottom) { dismiss(); return; }
            float density = ui.context.getResources().getDisplayMetrics().density;
            NativeSelectLayout layout = new NativeSelectLayout(position[0] / density, position[1] / density,
                    (position[0] + anchor.getWidth()) / density, (position[1] + anchor.getHeight()) / density,
                    anchor.getWidth() / density, viewport.left / density, viewport.top / density,
                    viewport.width() / density, viewport.height() / density, content.getChildCount(), selectMinimumWidth, selectRowHeight);
            width = ui.dp(layout.width);
            content.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY),
                    View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
            if (selectMaximumRows > 0) {
                int desired = content.getPaddingTop() + content.getPaddingBottom();
                for (int i = 0; i < Math.min(selectMaximumRows, content.getChildCount()); i++) {
                    View row = content.getChildAt(i);
                    LinearLayout.LayoutParams params = (LinearLayout.LayoutParams) row.getLayoutParams();
                    desired += row.getMeasuredHeight() + params.topMargin + params.bottomMargin;
                }
                layout = new NativeSelectLayout(position[0] / density, position[1] / density,
                        (position[0] + anchor.getWidth()) / density, (position[1] + anchor.getHeight()) / density,
                        anchor.getWidth() / density, viewport.left / density, viewport.top / density,
                        viewport.width() / density, viewport.height() / density, content.getChildCount(), selectMinimumWidth, selectRowHeight, desired / density);
            }
            int height = Math.min(ui.dp(layout.maximum), content.getMeasuredHeight());
            if (height <= 0) { dismiss(); return; }
            int x = ui.dp(layout.left), y = ui.dp(layout.top) - (layout.above ? height : 0);
            place(anchor, viewport, x, y, width, height);
            return;
        }
        int maximum = Math.min(ui.dp(540), Math.max(ui.dp(120),
                (above ? position[1] - viewport.top : viewport.bottom - position[1] - anchor.getHeight()) - ui.dp(26)));
        // Measure intrinsic content, not the scroll root constrained by the old PopupWindow size.
        content.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY),
                View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
        int height = Math.min(maximum, content.getMeasuredHeight());
        int x = Math.max(viewport.left + ui.dp(16), Math.min(position[0] + anchor.getWidth() - width,
                viewport.right - width - ui.dp(16)));
        int y = above ? position[1] - height - ui.dp(13) : position[1] + anchor.getHeight() + ui.dp(6);
        y = Math.max(viewport.top + ui.dp(8), y);
        place(anchor, viewport, x, y, width, height);
    }

    void dismiss() {
        if (ui.activePopover == this) ui.activePopover = null;
        scroll.removeCallbacks(resize);
        window.dismiss();
    }
    boolean isShowing() { return window.isShowing(); }
}
