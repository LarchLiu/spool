package com.cloudgeek.spool.android;

import android.graphics.Canvas;
import android.graphics.Paint;
import android.view.View;
import android.view.accessibility.AccessibilityNodeInfo;
import java.util.Arrays;

/** 只读麦克风电平，最新一格显示在右侧。 */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeMeetingWaveform extends View {
    private final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final float maxBarWidth, minBarHeight;
    private int[] levels = new int[0];

    NativeMeetingWaveform(NativeUi ui, String label) {
        super(ui.context);
        paint.setColor(ui.primary);
        NativeDomainPresentation owner = NativeDomainPresentation.find(ui);
        if (owner != null) owner.paint(this, next -> { paint.setColor(next.palette.primary); invalidate(); });
        maxBarWidth = ui.dp(4);
        minBarHeight = ui.dp(2);
        setContentDescription(label);
        setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_YES);
    }

    void showLevels(int[] next) {
        if (Arrays.equals(levels, next)) return;
        levels = next;
        invalidate();
    }

    @Override public void onInitializeAccessibilityNodeInfo(AccessibilityNodeInfo info) {
        super.onInitializeAccessibilityNodeInfo(info);
        // 查询时提供当前电平，不逐次播报。
        info.setClassName("android.widget.ProgressBar");
        if (levels.length > 0)
            info.setRangeInfo(AccessibilityNodeInfo.RangeInfo.obtain(AccessibilityNodeInfo.RangeInfo.RANGE_TYPE_PERCENT,
                    0, 1, levels[levels.length - 1] / 100f));
    }

    @Override protected void onDraw(Canvas canvas) {
        float step = (float) getWidth() / NativeMeetingCapture.WAVEFORM_BARS;
        float halfWidth = Math.min(maxBarWidth, step * .65f) / 2;
        float centerY = getHeight() / 2f, minHeight = Math.min(minBarHeight, getHeight());
        for (int i = 0; i < levels.length; i++) {
            float x = getWidth() - step * (levels.length - i - .5f);
            float halfHeight = Math.max(minHeight, getHeight() * levels[i] / 100f) / 2;
            canvas.drawRoundRect(x - halfWidth, centerY - halfHeight, x + halfWidth, centerY + halfHeight,
                    halfWidth, halfWidth, paint);
        }
    }
}
