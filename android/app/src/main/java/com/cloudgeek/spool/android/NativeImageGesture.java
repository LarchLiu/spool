package com.cloudgeek.spool.android;

import android.view.MotionEvent;

/** 双指共享固定倍率/间距和图片空间锚点；单指拖拽仍由原生 GestureDetector 跟踪。 */
final class NativeImageGesture {
    interface Pinch {
        void zoomAt(float scale, float fromX, float fromY, float toX, float toY);
    }
    private int count, firstId = -1, secondId = -1;
    private float midX, midY, span, startScale, startSpan, anchorX, anchorY;

    boolean multiTouch() { return count > 1; }

    void clear() {
        count = 0; firstId = secondId = -1; span = startSpan = 0;
    }

    void rebase(float scale, float x, float y) {
        startSpan = count == 2 && scale > 0 ? span : 0;
        startScale = scale;
        if (startSpan > 0) { anchorX = (midX - x) / scale; anchorY = (midY - y) / scale; }
    }

    void onTouch(MotionEvent event, float scale, float x, float y, Pinch pinch) {
        int action = event.getActionMasked();
        if (action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_CANCEL) { clear(); return; }
        if (action == MotionEvent.ACTION_DOWN) clear();
        int skip = action == MotionEvent.ACTION_POINTER_UP ? event.getActionIndex() : -1;
        int nextCount = event.getPointerCount() - (skip >= 0 ? 1 : 0);
        int first = skip == 0 ? 1 : 0, second = first + 1;
        if (second == skip) second++;
        int nextFirstId = nextCount > 0 ? event.getPointerId(first) : -1;
        int nextSecondId = nextCount == 2 ? event.getPointerId(second) : -1;
        boolean changed = nextCount != count || nextFirstId != firstId || nextSecondId != secondId;
        count = nextCount; firstId = nextFirstId; secondId = nextSecondId;
        if (count != 2) { startSpan = 0; return; }
        midX = (event.getX(first) + event.getX(second)) / 2;
        midY = (event.getY(first) + event.getY(second)) / 2;
        span = (float) Math.hypot(event.getX(first) - event.getX(second), event.getY(first) - event.getY(second));
        if (changed || action != MotionEvent.ACTION_MOVE || startSpan <= 0) rebase(scale, x, y);
        else pinch.zoomAt(startScale * span / startSpan, x + anchorX * scale, y + anchorY * scale, midX, midY);
    }
}
