package com.cloudgeek.spool.android;

import android.annotation.SuppressLint;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.RectF;
import android.view.MotionEvent;
import android.view.View;

import androidx.core.graphics.ColorUtils;

import java.util.Arrays;
import java.util.function.Consumer;

/** Rounded vertical-bar audio waveform supporting both playback seek and live recording levels. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeVoiceWaveformView extends View {
    private final NativeUi ui;
    private final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final RectF barRect = new RectF();
    private int[] bars;
    private float progress;
    private boolean playing;
    private boolean liveMode;
    private Consumer<Float> onSeek;

    NativeVoiceWaveformView(NativeUi ui, boolean liveMode) {
        super(ui.context);
        this.ui = ui;
        this.liveMode = liveMode;
        this.bars = new int[liveMode ? 24 : 28];
        Arrays.fill(this.bars, liveMode ? 14 : 24);
        paint.setStyle(Paint.Style.FILL);
    }

    void setBars(int[] next) {
        if (next == null || next.length == 0) return;
        bars = next;
        invalidate();
    }

    void pushLiveLevel(int level) {
        if (bars.length == 0) return;
        System.arraycopy(bars, 1, bars, 0, bars.length - 1);
        bars[bars.length - 1] = Math.max(14, Math.min(100, level));
        invalidate();
    }

    void resetLiveLevels() {
        Arrays.fill(bars, 14);
        invalidate();
    }

    void setLiveMode(boolean live) {
        if (liveMode == live) return;
        liveMode = live;
        if (live) {
            bars = new int[24];
            resetLiveLevels();
        }
        invalidate();
    }

    void setPlayback(boolean playing, float progress) {
        this.playing = playing;
        this.progress = Math.max(0f, Math.min(1f, progress));
        invalidate();
    }

    void setOnSeek(Consumer<Float> onSeek) {
        this.onSeek = onSeek;
        setClickable(onSeek != null);
    }

    int barCount() { return bars.length; }

    @Override protected void onMeasure(int widthSpec, int heightSpec) {
        int desiredHeight = ui.dp(28);
        int width = MeasureSpec.getMode(widthSpec) == MeasureSpec.UNSPECIFIED ? ui.dp(132) : MeasureSpec.getSize(widthSpec);
        setMeasuredDimension(resolveSize(width, widthSpec), resolveSize(desiredHeight, heightSpec));
    }

    @Override protected void onDraw(Canvas canvas) {
        super.onDraw(canvas);
        int count = bars.length;
        if (count == 0) return;
        int w = getWidth() - getPaddingLeft() - getPaddingRight();
        int h = getHeight() - getPaddingTop() - getPaddingBottom();
        if (w <= 0 || h <= 0) return;
        float gap = ui.dp(2);
        float rawBarWidth = (w - gap * (count - 1)) / (float) count;
        float barWidth = Math.max(ui.dp(1.5f), Math.min(ui.dp(3.5f), rawBarWidth));
        float totalWidth = count * barWidth + (count - 1) * gap;
        float startX = getPaddingLeft() + Math.max(0, (w - totalWidth) / 2f);
        float centerY = getPaddingTop() + h / 2f;
        int activeColor = ui.primary;
        int inactiveColor = ColorUtils.setAlphaComponent(ui.muted, 115);
        int liveColor = ColorUtils.setAlphaComponent(ui.primary, 205);
        float radius = barWidth / 2f;
        for (int i = 0; i < count; i++) {
            float pct = Math.max(18, Math.min(100, bars[i])) / 100f;
            float barH = Math.max(barWidth, h * pct);
            float left = startX + i * (barWidth + gap);
            float top = centerY - barH / 2f;
            if (liveMode) {
                paint.setColor(liveColor);
            } else {
                float ratio = (i + 0.5f) / count;
                paint.setColor((playing || progress > 0f) && ratio <= progress ? activeColor : inactiveColor);
            }
            barRect.set(left, top, left + barWidth, top + barH);
            canvas.drawRoundRect(barRect, radius, radius, paint);
        }
    }

    @SuppressLint("ClickableViewAccessibility")
    @Override public boolean onTouchEvent(MotionEvent event) {
        if (onSeek == null || liveMode) return super.onTouchEvent(event);
        int action = event.getActionMasked();
        if (action == MotionEvent.ACTION_DOWN || action == MotionEvent.ACTION_MOVE || action == MotionEvent.ACTION_UP) {
            int w = getWidth() - getPaddingLeft() - getPaddingRight();
            if (w > 0) {
                float ratio = (event.getX() - getPaddingLeft()) / (float) w;
                onSeek.accept(Math.max(0f, Math.min(1f, ratio)));
            }
            if (action == MotionEvent.ACTION_UP) performClick();
            return true;
        }
        return super.onTouchEvent(event);
    }
}
