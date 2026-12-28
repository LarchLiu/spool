package com.cloudgeek.spool.android;

import android.graphics.Matrix;
import android.graphics.drawable.Drawable;
import android.os.Bundle;
import android.view.GestureDetector;
import android.view.KeyEvent;
import android.view.MotionEvent;
import android.view.accessibility.AccessibilityEvent;
import android.view.accessibility.AccessibilityNodeInfo;

/** 有界图片视口支持原始尺寸适配、焦点缩放与拖拽，并保留原生动画生命周期。 */
// 依赖 NativeUi 的原生图片展示，仅程序化构造，不支持 XML 布局加载。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeZoomableImage extends NativeImageView {
    private final Matrix transform = new Matrix();
    private final NativeImageGesture gesture = new NativeImageGesture();
    private final GestureDetector drag;
    private float scale, fit, x, y;
    private boolean ready;
    Runnable changed;

    NativeZoomableImage(NativeUi ui) {
        super(ui.context);
        setScaleType(ScaleType.MATRIX);
        setCropToPadding(true);
        setFocusable(true);
        setFocusableInTouchMode(true);
        drag = new GestureDetector(ui.context, new GestureDetector.SimpleOnGestureListener() {
            @Override public boolean onDown(MotionEvent event) { return true; }
            @Override public boolean onScroll(MotionEvent first, MotionEvent next, float dx, float dy) {
                if (!gesture.multiTouch()) { x -= dx; y -= dy; apply(); }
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
            gesture.clear();
            transform.reset(); setImageMatrix(transform);
            return;
        }
        fit = Math.min(1, Math.min((float) width / drawable.getIntrinsicWidth(), (float) height / drawable.getIntrinsicHeight()));
        scale = fit;
        x = (width - drawable.getIntrinsicWidth() * scale) / 2f;
        y = (height - drawable.getIntrinsicHeight() * scale) / 2f;
        gesture.rebase(scale, x, y);
        apply();
    }

    private void resize(float value, float centerX, float centerY) {
        resize(value, centerX, centerY, centerX, centerY);
        gesture.rebase(scale, x, y);
    }

    private void resize(float value, float fromX, float fromY, float toX, float toY) {
        if (scale <= 0 || !Float.isFinite(value)) return;
        value = Math.max(fit * .2f, Math.min(fit * 16, value));
        x = toX - (fromX - x) * value / scale;
        y = toY - (fromY - y) * value / scale;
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
        x += dx; y += dy; gesture.rebase(scale, x, y); apply();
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

    // 单击由手势检测器调用 performClick，避免拖拽／双击结束误点；平移另有键盘与读屏滚动操作。
    @android.annotation.SuppressLint("ClickableViewAccessibility")
    @Override public boolean onTouchEvent(MotionEvent event) {
        int action = event.getActionMasked();
        if (action == MotionEvent.ACTION_DOWN && getParent() != null) getParent().requestDisallowInterceptTouchEvent(true);
        if (ready) {
            gesture.onTouch(event, scale, x, y, this::resize);
            // 原生检测器在 POINTER_UP 排除抬起的指针，余指拖拽因此不会跳变。
            drag.onTouchEvent(event);
        }
        if (action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_CANCEL) {
            gesture.clear();
            if (getParent() != null) getParent().requestDisallowInterceptTouchEvent(false);
        }
        return true;
    }

    @Override public boolean performClick() { super.performClick(); return true; }
}
