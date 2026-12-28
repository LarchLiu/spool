package com.cloudgeek.spool.android;

import android.view.Gravity;
import android.view.View;
import android.widget.LinearLayout;
import android.widget.TextView;

/** 输入框顶部共用的透明描边胶囊：空间足够时同行，否则按实际宽度换行。 */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeComposerChips extends LinearLayout {
    final NativeDomainPresentation presentation;
    private final int gap;
    private int verticalGap;

    NativeComposerChips(NativeUi ui) {
        super(ui.context); gap = ui.dp(6);
        NativeDomainPresentation chrome = NativeDomainPresentation.find(ui);
        if (chrome == null) chrome = new NativeDomainPresentation(ui, this);
        presentation = chrome;
        NativeDomainPresentation owner = chrome;
        chrome.paint(this, next -> { verticalGap = owner.spacing(next, 6); requestLayout(); });
    }

    // 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
    @android.annotation.SuppressLint("ViewConstructor")
    static final class Pill extends LinearLayout {
        private TextView label;
        private final NativeDomainPresentation chrome;

        Pill(NativeUi ui) {
            super(ui.context);
            NativeDomainPresentation owner = NativeDomainPresentation.find(ui);
            chrome = owner == null ? new NativeDomainPresentation(ui, this) : owner;
            setGravity(Gravity.CENTER_VERTICAL);
            setPadding(ui.dp(8), 0, ui.dp(8), 0); chrome.padding(this, 4, 4);
            setMinimumHeight(ui.dp(24));
            chrome.paint(this, next -> setBackground(chrome.ui.shape(0, chrome.corner(next, 12),
                    NativeDomainPresentation.color(next, "border"))));
        }

        void label(TextView value, LayoutParams params) {
            label = chrome.text(value, "text.label"); chrome.textColor(value, "muted"); addView(value, params);
        }

        @Override protected void onMeasure(int widthSpec, int heightSpec) {
            if (label != null) {
                int max = Integer.MAX_VALUE;
                if (MeasureSpec.getMode(widthSpec) != MeasureSpec.UNSPECIFIED) {
                    int reserved = getPaddingLeft() + getPaddingRight();
                    for (int i = 0; i < getChildCount(); i++) {
                        View child = getChildAt(i);
                        if (child == label || child.getVisibility() == GONE) continue;
                        measureChildWithMargins(child, widthSpec, 0, heightSpec, 0);
                        LayoutParams params = (LayoutParams) child.getLayoutParams();
                        reserved += child.getMeasuredWidth() + params.leftMargin + params.rightMargin;
                    }
                    LayoutParams params = (LayoutParams) label.getLayoutParams();
                    max = Math.max(0, MeasureSpec.getSize(widthSpec) - reserved - params.leftMargin - params.rightMargin);
                }
                // 不依赖标签位置或移除按钮的固定宽度；缩窄与恢复宽度都重新计算。
                label.setMaxWidth(max);
            }
            super.onMeasure(widthSpec, heightSpec);
        }
    }

    private int width(View child) {
        LayoutParams params = (LayoutParams) child.getLayoutParams();
        return child.getMeasuredWidth() + params.leftMargin + params.rightMargin;
    }

    private int height(View child) {
        LayoutParams params = (LayoutParams) child.getLayoutParams();
        return child.getMeasuredHeight() + params.topMargin + params.bottomMargin;
    }

    @Override protected void onMeasure(int widthSpec, int heightSpec) {
        int width = MeasureSpec.getSize(widthSpec), available = Math.max(0, width - getPaddingLeft() - getPaddingRight());
        int used = 0, rowHeight = 0, height = getPaddingTop() + getPaddingBottom();
        for (int i = 0; i < getChildCount(); i++) {
            View child = getChildAt(i);
            if (child.getVisibility() == GONE) continue;
            measureChildWithMargins(child, MeasureSpec.makeMeasureSpec(width, MeasureSpec.AT_MOST), 0,
                    MeasureSpec.makeMeasureSpec(0, MeasureSpec.UNSPECIFIED), 0);
            if (used > 0 && used + gap + width(child) > available) { height += rowHeight + verticalGap; used = 0; rowHeight = 0; }
            used += (used == 0 ? 0 : gap) + width(child); rowHeight = Math.max(rowHeight, height(child));
        }
        setMeasuredDimension(resolveSize(width, widthSpec), resolveSize(height + rowHeight, heightSpec));
    }

    @Override protected void onLayout(boolean changed, int left, int top, int right, int bottom) {
        int available = getWidth() - getPaddingLeft() - getPaddingRight(), y = getPaddingTop();
        for (int first = 0; first < getChildCount();) {
            int end = first, used = 0, rowHeight = 0;
            while (end < getChildCount()) {
                View child = getChildAt(end);
                if (child.getVisibility() == GONE) { end++; continue; }
                if (used > 0 && used + gap + width(child) > available) break;
                used += (used == 0 ? 0 : gap) + width(child); rowHeight = Math.max(rowHeight, height(child)); end++;
            }
            int x = getPaddingLeft();
            for (int i = first; i < end; i++) {
                View child = getChildAt(i);
                if (child.getVisibility() == GONE) continue;
                LayoutParams params = (LayoutParams) child.getLayoutParams();
                int childTop = y + params.topMargin + (rowHeight - height(child)) / 2;
                int childLeft = x + params.leftMargin;
                child.layout(childLeft, childTop, childLeft + child.getMeasuredWidth(), childTop + child.getMeasuredHeight());
                x += width(child) + gap;
            }
            y += rowHeight + verticalGap; first = end;
        }
    }
}
