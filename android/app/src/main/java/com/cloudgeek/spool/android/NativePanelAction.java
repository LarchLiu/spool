package com.cloudgeek.spool.android;

import android.graphics.Canvas;
import android.graphics.Paint;
import android.text.TextUtils;
import android.view.Gravity;
import android.view.accessibility.AccessibilityNodeInfo;

/** Panel action with application-painted feedback, without a platform button skin. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
class NativePanelAction extends NativeTextView {
    final NativeUi ui;
    private final Paint background = new Paint(Paint.ANTI_ALIAS_FLAG);
    boolean tab, underline = true;

    NativePanelAction(NativeUi ui, String label, Runnable click) {
        super(ui.context); this.ui = ui;
        ui.typography(this, 12, ui.text, 400); ui.cssLineHeight(this, 20f / 12);
        setGravity(Gravity.CENTER_VERTICAL); setPadding(ui.dp(12), 0, ui.dp(12), 0);
        setSingleLine(true); setEllipsize(TextUtils.TruncateAt.END);
        setText(label); setContentDescription(label); setBackground(null);
        setOnClickListener(view -> click.run()); ui.focusOnPress(this); ui.buttonKeys(this);
        NativeDomainPresentation.bindText(ui, this, "text.ui");
        NativeDomainPresentation.bindPadding(ui, this, 4, 4);
    }
    @Override protected void onDraw(Canvas canvas) {
        if (!(tab && !underline) && (isPressed() || isHovered() || !tab && isSelected())) {
            background.setColor(isSelected() ? ui.selected : ui.hover);
            float radius = NativeDomainPresentation.corner(ui, tab && underline ? 0 : 5);
            canvas.drawRoundRect(0, 0, getWidth(), getHeight(), ui.dp(radius), ui.dp(radius), background);
        }
        if (tab && underline && isSelected()) {
            background.setColor(ui.primary); canvas.drawRect(0, getHeight() - ui.dp(2), getWidth(), getHeight(), background);
        }
        super.onDraw(canvas);
    }
    @Override protected void drawableStateChanged() { super.drawableStateChanged(); invalidate(); }
    @Override public void onInitializeAccessibilityNodeInfo(AccessibilityNodeInfo info) {
        super.onInitializeAccessibilityNodeInfo(info); info.setClassName(tab ? "android.widget.TabWidget" : "android.widget.Button");
        info.setSelected(isSelected());
    }
}
