package com.cloudgeek.spool.android;

import android.animation.ValueAnimator;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.os.SystemClock;
import android.view.View;

/** Compact, independently reachable indicator placed immediately after the project label. */
// 依赖 NativeUi 的主题与会议状态绑定，仅程序化构造，不支持 XML 布局加载。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeMeetingPulse extends View {
    private final NativeUi ui;
    private final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private boolean paused, reduceMotion;
    private int ink;
    NativeMeetingPulse(NativeUi ui) {
        super(ui.context); this.ui = ui; ink = ui.notificationFailed;
        new NativeNavigationPresentation(ui).paint(this, next -> {
            ink = next.palette.notificationFailed; reduceMotion = next.reduceMotion; invalidate();
        });
        setFocusable(true); setVisibility(GONE);
        setAccessibilityDelegate(new AccessibilityDelegate() {
            @Override public void onInitializeAccessibilityNodeInfo(View host, android.view.accessibility.AccessibilityNodeInfo info) {
                super.onInitializeAccessibilityNodeInfo(host, info); info.setClassName("android.widget.Button");
            }
        });
    }
    void bind(NativeMeetingCapture.Snapshot snapshot, Runnable open) {
        boolean visible = snapshot != null && snapshot.mode().monitorsMic();
        paused = visible && snapshot.mode() == NativeMeetingCapture.Mode.PAUSED;
        setVisibility(visible ? VISIBLE : GONE);
        if (!visible) return;
        String label = ui.t(snapshot.mode().returnLabel());
        setContentDescription(label); setTooltipText(label); setOnClickListener(view -> open.run());
        invalidate();
    }
    @Override protected void onDraw(Canvas canvas) {
        super.onDraw(canvas);
        float x = getWidth() * .5f, y = getHeight() * .5f;
        paint.setColor(ink);
        float dot = ui.dp(3);
        if (paused) {
            for (int i = -1; i <= 1; i += 2) canvas.drawRoundRect(x + i * dot - 1, y - dot, x + i * dot + 1, y + dot, 1, 1, paint);
        } else {
            canvas.drawCircle(x, y, dot, paint);
            if (!reduceMotion && ValueAnimator.areAnimatorsEnabled() && isShown() && getWindowVisibility() == VISIBLE) {
                float progress = (SystemClock.uptimeMillis() % 1800) / 1800f;
                paint.setAlpha((int) (78 * (1 - progress)));
                canvas.drawCircle(x, y, dot + ui.dp(5) * progress, paint);
                postInvalidateDelayed(48);
            }
        }
    }
}
