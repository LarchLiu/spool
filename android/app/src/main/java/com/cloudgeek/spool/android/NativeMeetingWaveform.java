package com.cloudgeek.spool.android;

import android.graphics.Canvas;
import android.graphics.Paint;
import android.view.View;
import android.view.accessibility.AccessibilityNodeInfo;
import java.util.Arrays;

/** Read-only monitor: most recent microphone peak is at the right. */
final class NativeMeetingWaveform extends View {
    private final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final float maxBarWidth, minBarHeight;
    private int[] peaks = new int[0];

    NativeMeetingWaveform(NativeUi ui, String label) {
        super(ui.context);
        paint.setColor(ui.primary);
        maxBarWidth = ui.dp(4);
        minBarHeight = ui.dp(2);
        setContentDescription(label);
        setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_YES);
    }

    void showPeaks(int[] next) {
        if (Arrays.equals(peaks, next)) return;
        peaks = next;
        invalidate();
    }

    @Override public void onInitializeAccessibilityNodeInfo(AccessibilityNodeInfo info) {
        super.onInitializeAccessibilityNodeInfo(info);
        // Expose the current peak when queried, without announcing each sample.
        info.setClassName("android.widget.ProgressBar");
        if (peaks.length > 0)
            info.setRangeInfo(AccessibilityNodeInfo.RangeInfo.obtain(AccessibilityNodeInfo.RangeInfo.RANGE_TYPE_PERCENT,
                    0, 1, peaks[peaks.length - 1] / 100f));
    }

    @Override protected void onDraw(Canvas canvas) {
        float step = (float) getWidth() / NativeMeetingCapture.WAVEFORM_BARS;
        float halfWidth = Math.min(maxBarWidth, step * .65f) / 2;
        float centerY = getHeight() / 2f, minHeight = Math.min(minBarHeight, getHeight());
        for (int i = 0; i < peaks.length; i++) {
            float x = getWidth() - step * (peaks.length - i - .5f);
            float halfHeight = (minHeight + (getHeight() - minHeight) * peaks[i] / 100f) / 2;
            canvas.drawRoundRect(x - halfWidth, centerY - halfHeight, x + halfWidth, centerY + halfHeight,
                    halfWidth, halfWidth, paint);
        }
    }
}
