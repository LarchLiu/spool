package com.cloudgeek.spool.android;

import android.content.pm.PackageManager;
import android.view.Gravity;
import android.view.InputDevice;
import android.view.MotionEvent;
import android.view.accessibility.AccessibilityManager;
import android.widget.Button;
import android.widget.LinearLayout;

/** Thread disclosure and its independent new-chat action, with touch and pointer controls. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeKanbanThreadRow extends LinearLayout {
    final Button toggle;
    final NativeUi.IconButton create;
    private boolean pointerHovered, touchControls;

    NativeKanbanThreadRow(NativeUi ui, String title, String createLabel, boolean expanded,
                       boolean canCreate, Runnable expand, Runnable newChat) {
        super(ui.context);
        setGravity(Gravity.CENTER_VERTICAL);
        setPadding(ui.dp(8), 0, 0, 0);
        setBackground(ui.states(0, 7, 0, ui.hover, 0, ui.hover));
        touchControls = ui.context.getPackageManager().hasSystemFeature(PackageManager.FEATURE_TOUCHSCREEN);
        toggle = ui.quietButton(title, expand);
        toggle.setGravity(Gravity.START | Gravity.CENTER_VERTICAL);
        toggle.setSingleLine(true);
        toggle.setEllipsize(android.text.TextUtils.TruncateAt.END);
        NativeNavigationPresentation navigation = new NativeNavigationPresentation(ui);
        navigation.paint(this, next -> setBackground(ui.states(0, navigation.corner(next, 7), 0, next.palette.hover, 0, next.palette.hover)));
        navigation.text(toggle, "text.ui");
        navigation.padding(toggle, toggle.getPaddingTop() / getResources().getDisplayMetrics().density,
                toggle.getPaddingBottom() / getResources().getDisplayMetrics().density);
        toggle.setBackgroundColor(android.graphics.Color.TRANSPARENT);
        ui.setButtonIcon(toggle, expanded ? "chevron-down" : "chevron-right", 12, false);
        if (android.os.Build.VERSION.SDK_INT >= 30)
            toggle.setStateDescription(ui.t(expanded ? "Expanded" : "Collapsed"));
        addView(toggle, new LayoutParams(0, -2, 1));
        create = ui.icon("square-pen", 13, createLabel, newChat);
        create.setEnabled(canCreate);
        addView(create);
        toggle.setOnFocusChangeListener((view, focused) -> updateControls());
        create.setOnFocusChangeListener((view, focused) -> updateControls());
        updateControls();
    }

    private void updateControls() {
        if (create == null) return;
        AccessibilityManager accessibility = (AccessibilityManager) getContext().getSystemService(android.content.Context.ACCESSIBILITY_SERVICE);
        boolean focused = toggle.hasFocus() || create.hasFocus();
        boolean visible = touchControls || pointerHovered || focused
                || accessibility != null && accessibility.isTouchExplorationEnabled();
        setHovered(pointerHovered || focused);
        create.setAlpha(visible ? create.isEnabled() ? 1f : .45f : 0f);
        create.setClickable(visible && create.isEnabled());
        create.setImportantForAccessibility(visible ? IMPORTANT_FOR_ACCESSIBILITY_AUTO : IMPORTANT_FOR_ACCESSIBILITY_NO);
    }

    @Override public boolean dispatchHoverEvent(MotionEvent event) {
        boolean handled = super.dispatchHoverEvent(event);
        pointerHovered = event.getActionMasked() != MotionEvent.ACTION_HOVER_EXIT;
        if (event.isFromSource(InputDevice.SOURCE_MOUSE)) touchControls = false;
        updateControls();
        return handled;
    }

    @Override public boolean dispatchTouchEvent(MotionEvent event) {
        if (event.getActionMasked() == MotionEvent.ACTION_DOWN && event.isFromSource(InputDevice.SOURCE_TOUCHSCREEN)) {
            touchControls = true;
            updateControls();
        }
        return super.dispatchTouchEvent(event);
    }

}
