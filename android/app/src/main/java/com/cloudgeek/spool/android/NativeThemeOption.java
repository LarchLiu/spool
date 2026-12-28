package com.cloudgeek.spool.android;

import android.view.ViewGroup;
import android.widget.ImageView;
import android.widget.TextView;

/** CSS two-row theme tile; auto grid tracks share surplus height when a sibling label wraps. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeThemeOption extends ViewGroup {
    private final NativeUi ui;
    private final ImageView icon, check;
    private final TextView label;

    NativeThemeOption(NativeUi ui, String title, String symbol, boolean selected, Runnable click) {
        super(ui.context);
        this.ui = ui;
        icon = ui.decorativeIcon(symbol, 21);
        icon.setImageTintList(android.content.res.ColorStateList.valueOf(ui.text));
        addView(icon);
        label = ui.text(title, 11, ui.text);
        label.setGravity(android.view.Gravity.CENTER);
        ui.fixedLineHeight(label, 1.2f);
        addView(label);
        check = ui.decorativeIcon("check", 12);
        addView(check);
        NativeDomainPresentation domain = NativeDomainPresentation.find(ui);
        if (domain != null) {
            domain.text(label, "text.ui");
            domain.paint(this, next -> refreshAppearance());
        }
        setContentDescription(title);
        setSelected(selected);
        setFocusable(true);
        setAccessibilityDelegate(new android.view.View.AccessibilityDelegate() {
            @Override public void onInitializeAccessibilityNodeInfo(android.view.View view, android.view.accessibility.AccessibilityNodeInfo info) {
                super.onInitializeAccessibilityNodeInfo(view, info);
                info.setClassName("android.widget.Button");
                info.setSelected(view.isSelected());
            }
        });
        setOnClickListener(view -> { if (isEnabled()) click.run(); });
    }

    @Override public void setSelected(boolean selected) {
        super.setSelected(selected);
        if (check == null) return;
        check.setVisibility(selected ? VISIBLE : GONE);
        refreshAppearance();
    }

    private void refreshAppearance() {
        NativeDomainPresentation domain = NativeDomainPresentation.find(ui);
        NativeAppearanceSnapshot next = domain == null ? null : domain.snapshot();
        WebPalette palette = next == null ? ui.currentPalette() : next.palette;
        icon.setImageTintList(android.content.res.ColorStateList.valueOf(palette.text));
        check.setImageTintList(android.content.res.ColorStateList.valueOf(palette.primary));
        // 选中背景和勾选始终保留，强调描边仅在无障碍显示开启时替代组件细边框。
        int border = isSelected() && ui.moreContrast() ? palette.primary : next == null ? palette.line : NativeDomainPresentation.color(next, "border");
        setBackground(ui.states(isSelected() ? palette.soft : palette.input,
                domain == null ? 11 : domain.corner(next, 11), border, palette.controlActive, palette.input));
    }

    private int vertical(float value) {
        NativeDomainPresentation domain = NativeDomainPresentation.find(ui);
        return domain == null ? ui.dp(value) : domain.spacing(domain.snapshot(), value);
    }

    @Override protected void onMeasure(int widthSpec, int heightSpec) {
        int width = MeasureSpec.getSize(widthSpec);
        icon.measure(MeasureSpec.makeMeasureSpec(ui.dp(21), MeasureSpec.EXACTLY), MeasureSpec.makeMeasureSpec(ui.dp(21), MeasureSpec.EXACTLY));
        label.measure(MeasureSpec.makeMeasureSpec(Math.max(0, width - ui.dp(12)), MeasureSpec.AT_MOST), MeasureSpec.makeMeasureSpec(0, MeasureSpec.UNSPECIFIED));
        if (check != null) check.measure(MeasureSpec.makeMeasureSpec(ui.dp(12), MeasureSpec.EXACTLY), MeasureSpec.makeMeasureSpec(ui.dp(12), MeasureSpec.EXACTLY));
        setMeasuredDimension(width, resolveSize(vertical(19) + ui.dp(21) + vertical(12 + 13) + label.getMeasuredHeight(), heightSpec));
    }

    @Override protected void onLayout(boolean changed, int left, int top, int right, int bottom) {
        int width = right - left;
        float extra = Math.max(0, bottom - top - vertical(19 + 12 + 13) - ui.dp(21) - label.getMeasuredHeight());
        int x = (width - icon.getMeasuredWidth()) / 2, y = vertical(19) + Math.round(extra / 4);
        icon.layout(x, y, x + icon.getMeasuredWidth(), y + icon.getMeasuredHeight());
        x = (width - label.getMeasuredWidth()) / 2;
        y = vertical(19 + 12) + ui.dp(21) + Math.round(extra * .75f);
        label.layout(x, y, x + label.getMeasuredWidth(), y + label.getMeasuredHeight());
        if (check != null) check.layout(width - ui.dp(20), ui.dp(8), width - ui.dp(8), ui.dp(20));
    }
}
