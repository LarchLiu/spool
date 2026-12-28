package com.cloudgeek.spool.android;

import android.animation.ValueAnimator;
import android.graphics.Canvas;
import android.graphics.Color;
import android.graphics.Paint;
import android.view.View;
import android.view.animation.LinearInterpolator;
import android.view.animation.PathInterpolator;
import android.widget.LinearLayout;

/** 九点状态保留原节奏；局部外观更新不重建状态或重新开始动画。 */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeChatStatus extends View {
    private final Paint dot = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final PathInterpolator ease = new PathInterpolator(.42f, 0, .58f, 1);
    private final NativeUi ui;
    private ValueAnimator beat;
    private float phase;
    private boolean reduceMotion;

    NativeChatStatus(NativeUi ui) {
        super(ui.context);
        this.ui = ui;
        LinearLayout.LayoutParams box = new LinearLayout.LayoutParams(ui.dp(12), ui.dp(12));
        box.setMarginStart(ui.dp(2)); box.topMargin = ui.dp(8);
        setLayoutParams(box);
        setContentDescription(ui.t("Working"));
        NativeLocalPresentation.observe(ui, this);
        setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_YES);
        setAccessibilityLiveRegion(ACCESSIBILITY_LIVE_REGION_POLITE);
        if (ui.chatPresentation != null) ui.chatPresentation.paint(this, this::appearance);
        else if (ui.documentPresentation != null) ui.documentPresentation.paint(this, this::appearance);
        else {
            NativeDomainPresentation domain = NativeDomainPresentation.find(ui);
            if (domain != null) domain.paint(this, this::appearance);
        }
    }

    private void appearance(NativeAppearanceSnapshot next) {
        boolean motionChanged = reduceMotion != next.reduceMotion;
        reduceMotion = next.reduceMotion;
        if (motionChanged) update();
        android.view.ViewGroup.LayoutParams bounds = getLayoutParams();
        if (bounds != null) {
            int size = ui.dp(12);
            boolean changed = bounds.width != size || bounds.height != size;
            bounds.width = size; bounds.height = size;
            if (bounds instanceof android.view.ViewGroup.MarginLayoutParams) {
                var margins = (android.view.ViewGroup.MarginLayoutParams) bounds;
                int top = ui.dp(8 * NativeTypography.densitySpacing(next.preferences.value("layout", "density")));
                changed |= margins.topMargin != top || margins.getMarginStart() != ui.dp(2);
                margins.topMargin = top; margins.setMarginStart(ui.dp(2));
            }
            if (changed) setLayoutParams(bounds);
        }
        invalidate();
    }

    private void update() {
        if (!reduceMotion && isAttachedToWindow() && isShown() && getWindowVisibility() == VISIBLE && ValueAnimator.areAnimatorsEnabled()) {
            if (beat != null) return;
            beat = ValueAnimator.ofFloat(0, 1);
            beat.setDuration(1100);
            beat.setRepeatCount(ValueAnimator.INFINITE);
            beat.setInterpolator(new LinearInterpolator());
            beat.addUpdateListener(value -> { phase = (float) value.getAnimatedValue(); invalidate(); });
            beat.start();
        } else stop();
    }

    private void stop() {
        if (beat != null) { beat.cancel(); beat = null; }
        invalidate();
    }

    @Override protected void onDraw(Canvas canvas) {
        super.onDraw(canvas);
        NativeDomainPresentation domain = NativeDomainPresentation.find(ui);
        NativeAppearanceSnapshot next = ui.chatPresentation != null ? ui.chatPresentation.snapshot()
                : ui.documentPresentation != null ? ui.documentPresentation.snapshot() : domain == null ? null : domain.snapshot();
        int color = next == null ? ui.muted : NativeDomainPresentation.color(next, "muted");
        float density = getResources().getDisplayMetrics().density;
        dot.setColor(color);
        for (int index = 0; index < 9; index++) {
            float opacity = .65f;
            if (beat != null) {
                float time = (phase + Math.abs(index - 4) * 120f / 1100) % 1;
                opacity = time < .5f ? 1 - .7f * ease.getInterpolation(time * 2)
                        : .3f + .7f * ease.getInterpolation((time - .5f) * 2);
            }
            dot.setAlpha(Math.round(Color.alpha(color) * opacity));
            canvas.drawCircle((1.5f + index % 3 * 4.5f) * density,
                    (1.5f + index / 3 * 4.5f) * density, 1.5f * density, dot);
        }
    }

    @Override protected void onAttachedToWindow() { super.onAttachedToWindow(); update(); }
    @Override protected void onDetachedFromWindow() { stop(); super.onDetachedFromWindow(); }
    @Override protected void onVisibilityChanged(View changed, int visibility) { super.onVisibilityChanged(changed, visibility); update(); }
    @Override protected void onWindowVisibilityChanged(int visibility) { super.onWindowVisibilityChanged(visibility); update(); }
}
