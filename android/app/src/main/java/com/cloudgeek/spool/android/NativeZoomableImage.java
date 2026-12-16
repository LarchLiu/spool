package com.cloudgeek.spool.android;

import android.graphics.Matrix;
import android.graphics.drawable.Drawable;
import android.os.Bundle;
import android.view.GestureDetector;
import android.view.KeyEvent;
import android.view.MotionEvent;
import android.view.ScaleGestureDetector;
import android.view.accessibility.AccessibilityEvent;
import android.view.accessibility.AccessibilityNodeInfo;

/** 有界图片视口支持原始尺寸适配、焦点缩放与拖拽，并保留原生动画生命周期。 */
final class NativeZoomableImage extends NativeImageView {
    private final Matrix transform = new Matrix();
    private final ScaleGestureDetector pinch;
    private final GestureDetector drag;
    private float scale, fit, x, y, focusX, focusY;
    private boolean ready, multiTouch, trackingFocus;
    Runnable changed;

    NativeZoomableImage(NativeUi ui) {
        super(ui.context);
        setScaleType(ScaleType.MATRIX);
        setCropToPadding(true);
        setFocusable(true);
        setFocusableInTouchMode(true);
        pinch = new ScaleGestureDetector(ui.context, new ScaleGestureDetector.SimpleOnScaleGestureListener() {
            @Override public boolean onScale(ScaleGestureDetector detector) {
                resize(scale * detector.getScaleFactor(), detector.getFocusX(), detector.getFocusY());
                return true;
            }
        });
        pinch.setQuickScaleEnabled(false);
        drag = new GestureDetector(ui.context, new GestureDetector.SimpleOnGestureListener() {
            @Override public boolean onDown(MotionEvent event) { return true; }
            @Override public boolean onScroll(MotionEvent first, MotionEvent next, float dx, float dy) {
                if (!multiTouch && !pinch.isInProgress()) { x -= dx; y -= dy; apply(); }
                return true;
            }
            @Override public boolean onSingleTapUp(MotionEvent event) { performClick(); return true; }
            @Override public boolean onDoubleTap(MotionEvent event) { zoom("fit"); return true; }
        });
    }

    @Override public void setImageDrawable(Drawable drawable) {
        super.setImageDrawable(drawable);
        setReady(false);
    }

    boolean isReady() { return ready; }

    void setReady(boolean value) {
        Drawable drawable = getDrawable();
        ready = value && drawable != null && drawable.getIntrinsicWidth() > 0 && drawable.getIntrinsicHeight() > 0;
        if (transform != null) fitImage();
        if (changed != null) changed.run();
    }

    void zoom(String action) {
        if (!ready) return;
        if (action.equals("fit")) fitImage();
        else resize(scale * (action.equals("in") ? 1.25f : .8f), getWidth() / 2f, getHeight() / 2f);
    }

    private void fitImage() {
        Drawable drawable = getDrawable();
        int width = getWidth(), height = getHeight();
        if (!ready || width <= 0 || height <= 0) {
            scale = fit = x = y = 0;
            transform.reset(); setImageMatrix(transform);
            return;
        }
        fit = Math.min(1, Math.min((float) width / drawable.getIntrinsicWidth(), (float) height / drawable.getIntrinsicHeight()));
        scale = fit;
        x = (width - drawable.getIntrinsicWidth() * scale) / 2f;
        y = (height - drawable.getIntrinsicHeight() * scale) / 2f;
        apply();
    }

    private void resize(float value, float centerX, float centerY) {
        if (scale <= 0 || !Float.isFinite(value)) return;
        value = Math.max(fit * .2f, Math.min(fit * 16, value));
        x = centerX - (centerX - x) * value / scale;
        y = centerY - (centerY - y) * value / scale;
        scale = value;
        apply();
    }

    private void apply() {
        transform.setScale(scale, scale);
        transform.postTranslate(x, y);
        setImageMatrix(transform);
    }

    private boolean pan(float dx, float dy) {
        if (!ready) return false;
        x += dx; y += dy; apply();
        sendAccessibilityEvent(AccessibilityEvent.TYPE_VIEW_SCROLLED);
        return true;
    }

    @Override public boolean onKeyDown(int code, KeyEvent event) {
        return NativeImagePan.key(this, code, event, this::pan) || super.onKeyDown(code, event);
    }

    @Override public void onInitializeAccessibilityNodeInfo(AccessibilityNodeInfo info) {
        super.onInitializeAccessibilityNodeInfo(info);
        NativeImagePan.describe(info, ready);
    }

    @Override public boolean performAccessibilityAction(int action, Bundle arguments) {
        return NativeImagePan.action(this, action, this::pan) || super.performAccessibilityAction(action, arguments);
    }

    @Override protected void onMeasure(int widthSpec, int heightSpec) {
        int width = getResources().getDisplayMetrics().widthPixels;
        int height = Math.max(1, Math.round(getResources().getDisplayMetrics().heightPixels * .92f));
        setMeasuredDimension(resolveSize(width, widthSpec), resolveSize(height, heightSpec));
    }

    @Override protected void onSizeChanged(int width, int height, int oldWidth, int oldHeight) {
        super.onSizeChanged(width, height, oldWidth, oldHeight);
        fitImage();
    }

    @Override public boolean onTouchEvent(MotionEvent event) {
        int action = event.getActionMasked();
        if (action == MotionEvent.ACTION_DOWN) {
            multiTouch = trackingFocus = false;
            if (getParent() != null) getParent().requestDisallowInterceptTouchEvent(true);
        }
        if (ready) {
            if (event.getPointerCount() > 1) {
                multiTouch = true;
                float nextX = 0, nextY = 0;
                for (int i = 0; i < event.getPointerCount(); i++) { nextX += event.getX(i); nextY += event.getY(i); }
                nextX /= event.getPointerCount(); nextY /= event.getPointerCount();
                // 指间距不变时也先平移，再围绕新的焦点缩放。
                if (action == MotionEvent.ACTION_MOVE && trackingFocus) {
                    x += nextX - focusX; y += nextY - focusY; apply();
                }
                focusX = nextX; focusY = nextY;
                trackingFocus = action != MotionEvent.ACTION_POINTER_UP;
            }
            pinch.onTouchEvent(event);
            // 抬起一指后恢复单指拖拽；手势检测器会以余下手指重设位移基准，避免跳变。
            if (action == MotionEvent.ACTION_POINTER_UP && event.getPointerCount() == 2) multiTouch = false;
            drag.onTouchEvent(event);
        }
        if (action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_CANCEL) {
            trackingFocus = multiTouch = false;
            if (getParent() != null) getParent().requestDisallowInterceptTouchEvent(false);
        }
        return true;
    }

    @Override public boolean performClick() { super.performClick(); return true; }
}
