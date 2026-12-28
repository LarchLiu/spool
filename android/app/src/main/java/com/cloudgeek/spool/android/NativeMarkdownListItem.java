package com.cloudgeek.spool.android;

import android.view.View;
import android.view.ViewGroup;
import android.widget.TextView;

/** List markers sit outside the li content box, as CSS list-style-position: outside does. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeMarkdownListItem extends ViewGroup implements NativeMarkdownFlowBox {
    private final NativeMarkdownFlow content;
    private float markerWidth;
    private View marker;
    private int taskSize, taskTop, taskInset;
    private float roundingY;
    String markerType;

    NativeMarkdownListItem(NativeUi ui, NativeMarkdownFlow content, float markerWidth) {
        super(ui.context);
        this.content = content; this.markerWidth = markerWidth;
        setClipChildren(false); addView(content);
    }

    void markerWidth(float width) {
        if (markerWidth == width) return;
        markerWidth = width; requestLayout();
    }

    void marker(View marker) {
        if (this.marker == marker) return;
        if (this.marker != null) removeView(this.marker);
        this.marker = marker; taskSize = taskInset = taskTop = 0;
        if (marker != null) addView(marker);
    }
    void task(View marker, int size, int inset) {
        marker(marker); taskSize = size; taskInset = inset;
    }
    void refreshMarker() { if (marker != null) marker.invalidate(); }

    @Override protected void onMeasure(int width, int height) {
        int available = Math.max(0, MeasureSpec.getSize(width) - taskInset);
        content.measure(MeasureSpec.makeMeasureSpec(available, MeasureSpec.getMode(width)), MeasureSpec.makeMeasureSpec(0, MeasureSpec.UNSPECIFIED));
        if (taskSize > 0 && content.getChildCount() > 0) {
            View first = content.getChildAt(0);
            TextView text = first instanceof TextView ? (TextView) first
                    : first instanceof NativeChatPresentation.ReadingBox ? ((NativeChatPresentation.ReadingBox) first).text : null;
            if (text != null) taskTop = text.getBaseline() - taskSize;
        }
        if (marker != null) {
            int markerPixels = taskSize > 0 ? taskSize : Math.round(markerWidth);
            if (marker instanceof TextView) {
                marker.measure(MeasureSpec.makeMeasureSpec(0, MeasureSpec.UNSPECIFIED), MeasureSpec.makeMeasureSpec(0, MeasureSpec.UNSPECIFIED));
                markerPixels = Math.max(markerPixels, marker.getMeasuredWidth());
            }
            marker.measure(MeasureSpec.makeMeasureSpec(markerPixels, MeasureSpec.EXACTLY),
                    MeasureSpec.makeMeasureSpec(taskSize, taskSize > 0 ? MeasureSpec.EXACTLY : MeasureSpec.UNSPECIFIED));
        }
        setMeasuredDimension(resolveSize(content.getMeasuredWidth() + taskInset, width), content.getMeasuredHeight());
    }

    @Override protected void onLayout(boolean changed, int l, int t, int r, int b) {
        content.layout(taskInset, 0, taskInset + content.getMeasuredWidth(), content.getMeasuredHeight());
        content.layoutRounding();
        if (marker != null) {
            int x = taskSize > 0 ? 0 : -marker.getMeasuredWidth();
            NativeUi.cssTextRounding(marker, roundingY);
            marker.layout(x, taskTop, x + marker.getMeasuredWidth(), taskTop + marker.getMeasuredHeight());
            NativeUi.alignCssText(marker);
        }
    }

    @Override public float cssHeight() { return content.cssHeight(); }
    @Override public float collapsedBefore() { return content.collapsedBefore(); }
    @Override public float collapsedAfter() { return content.collapsedAfter(); }
    @Override public void roundingOffset(float x, float y) { roundingY = y; content.roundingOffset(x, y); }
    @Override public void layoutRounding() {
        content.layoutRounding();
        if (marker != null) { NativeUi.cssTextRounding(marker, roundingY); NativeUi.alignCssText(marker); }
    }
}
