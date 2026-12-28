package com.cloudgeek.spool.android;

import android.view.View;
import android.widget.LinearLayout;

/** CSS border/content flow keeps fractional density until each cumulative edge is laid out. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeComposerBox extends NativeSurface {
    private final float density;
    NativeAttachmentDrop fileDrop;

    NativeComposerBox(NativeUi ui) {
        super(ui, ui.elevated, ui.borderStrong, 19, 0, 8, 32);
        useAnalyticBorder();
        density = getResources().getDisplayMetrics().density;
        setPadding(ui.dp(1), ui.dp(1), ui.dp(1), ui.dp(1));
    }

    @Override public boolean dispatchDragEvent(android.view.DragEvent event) {
        if (fileDrop == null) return super.dispatchDragEvent(event);
        boolean documents = fileDrop.handles(event);
        int action = event.getAction();
        if (action == android.view.DragEvent.ACTION_DRAG_STARTED || action == android.view.DragEvent.ACTION_DRAG_ENDED) {
            // URI drags can be either documents or ordinary links. Enroll the
            // editor at start and finish its lifecycle even when files hover.
            boolean handled = super.dispatchDragEvent(event);
            return (documents && fileDrop.dispatch(event)) || handled;
        }
        if (documents) return fileDrop.dispatch(event);
        // A non-document drop still ends any advertised file hover, then keeps
        // the editor's normal text/link insertion path.
        if (action == android.view.DragEvent.ACTION_DROP) fileDrop.dispatch(event);
        return super.dispatchDragEvent(event);
    }

    private float height(View child) {
        if (child instanceof NativeAutosizeInput) return ((NativeAutosizeInput) child).cssHeight();
        if (child instanceof NativeVoiceBar && ((NativeVoiceBar) child).inputCssHeight > 0) return ((NativeVoiceBar) child).inputCssHeight;
        // 标准工具栏保留原有分数像素边界，只在大字等使控件变高时扩展。
        if (child instanceof NativeComposerControls) return child.getMeasuredHeight() > Math.round(49 * density)
                ? child.getMeasuredHeight() : 49 * density;
        return child.getMeasuredHeight();
    }

    private int contentWidth(int width) {
        return Math.max(0, Math.round(Math.round(width / density) * density - 2 * density));
    }

    @Override protected void onMeasure(int widthSpec, int heightSpec) {
        super.onMeasure(widthSpec, heightSpec);
        int width = getMeasuredWidth();
        int contentWidth = contentWidth(width);
        float cursor = density;
        for (int i = 0; i < getChildCount(); i++) {
            View child = getChildAt(i);
            if (child.getVisibility() == GONE) continue;
            LinearLayout.LayoutParams params = (LinearLayout.LayoutParams) child.getLayoutParams();
            int childWidth = params.width >= 0 ? params.width : Math.max(0, contentWidth - params.leftMargin - params.rightMargin);
            int childHeight = params.height >= 0 ? MeasureSpec.makeMeasureSpec(params.height, MeasureSpec.EXACTLY)
                    : MeasureSpec.makeMeasureSpec(0, MeasureSpec.UNSPECIFIED);
            child.measure(MeasureSpec.makeMeasureSpec(childWidth, params.width == -2 ? MeasureSpec.AT_MOST : MeasureSpec.EXACTLY), childHeight);
            cursor += params.topMargin + height(child) + params.bottomMargin;
        }
        setMeasuredDimension(width, resolveSize(Math.round(cursor + density), heightSpec));
    }

    @Override protected void onLayout(boolean changed, int left, int top, int right, int bottom) {
        View wrapper = (View) getParent();
        int x = wrapper.getLeft() + getLeft(), y = wrapper.getTop() + getTop();
        float paintX = Math.round(x / density) * density, paintY = Math.round(y / density) * density;
        float cursor = density;
        int contentLeft = Math.round(paintX + density) - x;
        int contentWidth = contentWidth(getWidth());
        for (int i = 0; i < getChildCount(); i++) {
            View child = getChildAt(i);
            if (child.getVisibility() == GONE) continue;
            LinearLayout.LayoutParams params = (LinearLayout.LayoutParams) child.getLayoutParams();
            cursor += params.topMargin;
            int childTop = Math.round(paintY + cursor) - y;
            cursor += height(child);
            int childBottom = Math.round(paintY + cursor) - y;
            int childWidth = params.width == -1 ? Math.max(0, contentWidth - params.leftMargin - params.rightMargin) : child.getMeasuredWidth();
            child.measure(MeasureSpec.makeMeasureSpec(childWidth, MeasureSpec.EXACTLY), MeasureSpec.makeMeasureSpec(Math.max(0, childBottom - childTop), MeasureSpec.EXACTLY));
            child.layout(contentLeft + params.leftMargin, childTop, contentLeft + params.leftMargin + childWidth, childBottom);
            cursor += params.bottomMargin;
        }
    }
}
