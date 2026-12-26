package com.cloudgeek.spool.android;

import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.Path;
import android.graphics.RectF;
import android.view.KeyEvent;
import android.view.MotionEvent;
import android.view.View;
import android.widget.Button;
import android.widget.HorizontalScrollView;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.math.BigDecimal;
import java.text.DecimalFormat;
import java.text.DecimalFormatSymbols;
import java.text.NumberFormat;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.Locale;
import org.json.JSONArray;
import org.json.JSONObject;

/** 图形仅作增强；完整标签、原值和占比始终能用键盘及读屏访问。 */
final class NativeIUICharts extends LinearLayout {
    // 按 dataviz 的相邻色/CVD/亮暗门禁验证；亮色低对比项由常驻文字表补足。
    private static final int[] LIGHT = {0xff257de0, 0xfff47230, 0xff00b894, 0xfff2a600,
            0xffee7fac, 0xff008a17, 0xff6a4ce2, 0xffec4647};
    private static final int[] DARK = {0xff338ced, 0xffe76624, 0xff00a888, 0xffd28e05,
            0xffe24d8b, 0xff0aac23, 0xff9887ef, 0xffeb6263};
    private final NativeUi ui;
    private final String kind;
    private final TextView title, reading, status;
    private final LinearLayout values;
    private final Plot plot;
    private final HorizontalScrollView scroll;
    private final ArrayList<Datum> data = new ArrayList<>();
    private final HashMap<String, Integer> slots = new HashMap<>();
    private final HashMap<String, Button> buttons = new HashMap<>();
    private String selected, signature;
    private double scale, total;
    private boolean valid;

    private static final class Datum {
        final String label, display;
        final double value;
        final int slot;
        Datum(String label, double value, String display, int slot) {
            this.label = label; this.value = value; this.display = display; this.slot = slot;
        }
    }

    NativeIUICharts(NativeUi ui, String kind) {
        super(ui.context);
        this.ui = ui; this.kind = kind;
        setOrientation(VERTICAL);
        setPadding(ui.dp(17), ui.dp(17), ui.dp(17), ui.dp(17));
        setBackground(ui.shape(ui.surface, 14, ui.line));
        title = ui.bold("", 15); ui.cssLineHeight(title, 1.5f);
        LayoutParams caption = new LayoutParams(-1, -2); caption.bottomMargin = ui.dp(6); addView(title, caption);
        reading = ui.text("", 13, ui.text); ui.cssLineHeight(reading, 1.5f); addView(reading, new LayoutParams(-1, -2));
        status = ui.text("", 13, ui.text); ui.cssLineHeight(status, 1.5f); status.setAccessibilityLiveRegion(ACCESSIBILITY_LIVE_REGION_POLITE);
        addView(status, new LayoutParams(-1, -2));
        plot = new Plot();
        scroll = new HorizontalScrollView(ui.context);
        scroll.setFillViewport(true); scroll.setHorizontalScrollBarEnabled(true);
        scroll.addView(plot, new HorizontalScrollView.LayoutParams(-1, ui.dp(180)));
        LayoutParams plotParams = new LayoutParams(-1, ui.dp(180)); plotParams.topMargin = ui.dp(12); plotParams.bottomMargin = ui.dp(4);
        addView(scroll, plotParams);
        values = ui.column(); addView(values, new LayoutParams(-1, -2));
    }

    void bind(JSONObject props) {
        String nextSignature = props.toString();
        if (nextSignature.equals(signature)) return;
        signature = nextSignature;
        Object rawTitle = props.opt("title"), rawUnit = props.opt("unit");
        String caption = rawTitle instanceof String ? (String) rawTitle : "";
        String unit = rawUnit instanceof String ? (String) rawUnit : "";
        JSONArray rows = props.optJSONArray("data");
        valid = textValid(caption, 160) && (unit.isEmpty() || textValid(unit, 16))
                && rows != null && rows.length() <= (kind.equals("PieChart") ? 8 : 48);
        ArrayList<String> labels = new ArrayList<>();
        HashSet<String> seen = new HashSet<>();
        scale = 0; total = 0; data.clear();
        if (valid) for (int i = 0; i < rows.length(); i++) {
            JSONObject row = rows.optJSONObject(i);
            Object label = row == null ? null : row.opt("label");
            Object value = row == null ? null : row.opt("value");
            if (!(label instanceof String) || !textValid((String) label, 80)
                    || !seen.add(NativeIUIRenderer.trim((String) label)) || !(value instanceof Number)
                    || !Double.isFinite(((Number) value).doubleValue())
                    || kind.equals("PieChart") && ((Number) value).doubleValue() < 0) {
                valid = false; break;
            }
            labels.add((String) label);
            scale = Math.max(scale, Math.abs(((Number) value).doubleValue()));
        }
        // 已展示分类不会因过滤重排换色，新分类只使用当前空闲的固定槽。
        slots.keySet().retainAll(labels);
        boolean[] used = new boolean[8];
        for (int slot : slots.values()) used[slot] = true;
        if (valid) {
            NumberFormat format = NumberFormat.getNumberInstance(Locale.forLanguageTag(ui.locale));
            format.setMaximumFractionDigits(340); format.setGroupingUsed(true);
            for (int i = 0; i < labels.size(); i++) {
                String label = labels.get(i);
                int slot = slots.containsKey(label) ? slots.get(label) : 0;
                if (!slots.containsKey(label) && kind.equals("PieChart")) {
                    while (slot < 7 && used[slot]) slot++;
                    slots.put(label, slot); used[slot] = true;
                }
                double value = rows.optJSONObject(i).optDouble("value");
                data.add(new Datum(label, value, format.format(value) + (unit.isEmpty() ? "" : " " + unit), slot));
                total += scale == 0 ? 0 : value / scale;
            }
        }
        title.setText(caption); setContentDescription(caption);
        boolean empty = valid && (data.isEmpty() || kind.equals("PieChart") && scale == 0);
        status.setText(ui.t(valid ? "No chart data" : "Invalid chart data"));
        status.setVisibility(!valid || empty ? VISIBLE : GONE);
        scroll.setVisibility(valid && !empty ? VISIBLE : GONE);
        reading.setVisibility(valid && !empty && !kind.equals("PieChart") ? VISIBLE : GONE);
        // 只移除消失的分类；保留同一 View 才能保住键盘和 TalkBack 的焦点。
        for (String label : new ArrayList<>(buttons.keySet())) {
            if (valid && !empty && labels.contains(label)) continue;
            values.removeView(buttons.remove(label));
        }
        if (valid && !empty) {
            if (!labels.contains(selected)) selected = data.get(data.size() - 1).label;
            NumberFormat percent = NumberFormat.getPercentInstance(Locale.forLanguageTag(ui.locale));
            percent.setMaximumFractionDigits(2);
            for (int i = 0; i < data.size(); i++) {
                Datum point = data.get(i);
                String text = point.label + " · " + point.display;
                if (kind.equals("PieChart")) text += " · " + percent.format((point.value / scale) / total);
                final int index = i;
                Button button = buttons.get(point.label);
                if (button == null) {
                    button = ui.quietButton(text, () -> select(index));
                    button.setTextColor(ui.text); ui.lineHeight(button, 1.5f); button.setPadding(ui.dp(6), ui.dp(6), ui.dp(6), ui.dp(6));
                    button.setGravity(android.view.Gravity.START | android.view.Gravity.CENTER_VERTICAL);
                    button.setMinimumHeight(ui.dp(36));
                    buttons.put(point.label, button);
                    values.addView(button, new LayoutParams(-1, -2));
                }
                button.setText(text); button.setContentDescription(text);
                // 分类可能重排，所有监听器都必须使用本次数据的下标。
                button.setOnClickListener(view -> select(index));
                button.setOnFocusChangeListener((view, focus) -> { if (focus) select(index); });
                button.setOnHoverListener((view, event) -> { if (event.getActionMasked() == MotionEvent.ACTION_HOVER_ENTER) select(index); return false; });
                button.setOnKeyListener((view, key, event) -> {
                    if (event.getAction() != KeyEvent.ACTION_DOWN || !event.hasNoModifiers()) return false;
                    int next = key == KeyEvent.KEYCODE_DPAD_RIGHT || key == KeyEvent.KEYCODE_DPAD_DOWN ? (index + 1) % data.size()
                            : key == KeyEvent.KEYCODE_DPAD_LEFT || key == KeyEvent.KEYCODE_DPAD_UP ? (index + data.size() - 1) % data.size()
                            : key == KeyEvent.KEYCODE_MOVE_HOME ? 0 : key == KeyEvent.KEYCODE_MOVE_END ? data.size() - 1 : -1;
                    if (next < 0) return false;
                    values.getChildAt(next).requestFocus(); select(next); return true;
                });
                if (kind.equals("PieChart")) {
                    android.graphics.drawable.GradientDrawable swatch = ui.shape(color(point), 2, 0);
                    swatch.setBounds(0, 0, ui.dp(12), ui.dp(12));
                    button.setCompoundDrawablesRelative(swatch, null, null, null); button.setCompoundDrawablePadding(ui.dp(8));
                }
            }
            boolean reordered = false;
            for (int i = 0; i < data.size(); i++) reordered |= values.getChildAt(i) != buttons.get(data.get(i).label);
            // bringChildToFront 只改变子项顺序，不 detach 存活的分类和焦点节点。
            if (reordered) for (Datum point : data) values.bringChildToFront(buttons.get(point.label));
            select(labels.indexOf(selected));
        }
        plot.requestLayout(); plot.invalidate();
    }

    private static boolean textValid(String value, int max) { return value.length() <= max && !NativeIUIRenderer.trim(value).isEmpty(); }
    private int color(Datum point) { return (ui.dark ? DARK : LIGHT)[point.slot]; }
    private int active() {
        for (int i = 0; i < data.size(); i++) if (data.get(i).label.equals(selected)) return i;
        return data.size() - 1;
    }
    private void select(int index) {
        if (index < 0 || index >= data.size()) return;
        Datum point = data.get(index); selected = point.label; reading.setText(point.label + " · " + point.display);
        for (int i = 0; i < values.getChildCount(); i++) {
            View button = values.getChildAt(i); button.setSelected(i == index);
            int selectedFill = 0x14000000 | ui.primary & 0xffffff;
            int focus = androidx.core.graphics.ColorUtils.blendARGB(ui.surface, ui.primary, .74f);
            button.setBackground(ui.shape(i == index ? selectedFill : 0, 6, button.hasFocus() ? focus : 0));
        }
        plot.invalidate();
    }
    void close() { values.removeAllViews(); buttons.clear(); data.clear(); slots.clear(); }

    private String[] tickLabels(double hi, double lo) {
        Locale locale = Locale.forLanguageTag(ui.locale);
        NumberFormat format;
        if (scale > 0 && (scale < .001 || scale >= 10000)) {
            // 极小／极大尺度用有效数字，避免在固定宽度轴栏中展开长串零。
            format = new DecimalFormat("0.##E0", DecimalFormatSymbols.getInstance(locale));
        } else {
            format = NumberFormat.getNumberInstance(locale);
            double step = scale * ((hi - lo) / 4);
            int precision = step > 0 ? Math.max(2, 1 - (int) Math.floor(Math.log10(step))) : 2;
            format.setMaximumFractionDigits(Math.min(340, precision));
        }
        String zero = NumberFormat.getNumberInstance(locale).format(0);
        String[] labels = new String[5];
        BigDecimal multiplier = BigDecimal.valueOf(scale);
        for (int tick = 0; tick < labels.length; tick++) {
            double fraction = tick / 4d;
            // 在归一化空间插值后用十进制放大，避免有限极值溢出或极小刻度下溢。
            BigDecimal value = BigDecimal.valueOf(hi * (1 - fraction) + lo * fraction).multiply(multiplier);
            labels[tick] = value.signum() == 0 ? zero : format.format(value);
        }
        return labels;
    }

    private final class Plot extends View {
        final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
        Plot() { super(ui.context); setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO); }
        @Override protected void onMeasure(int widthSpec, int heightSpec) {
            int width = MeasureSpec.getSize(widthSpec);
            if (!kind.equals("PieChart")) width = Math.max(width, ui.dp(Math.max(1, data.size()) * 43 + 56));
            setMeasuredDimension(width, ui.dp(180));
        }
        @Override protected void onDraw(Canvas canvas) {
            if (!valid || data.isEmpty()) return;
            if (kind.equals("PieChart")) { drawPie(canvas); return; }
            float left = ui.dp(44), right = getWidth() - ui.dp(8), top = ui.dp(10), bottom = ui.dp(158);
            double hi = 0, lo = 0;
            for (Datum point : data) { double ratio = scale == 0 ? 0 : point.value / scale; hi = Math.max(hi, ratio); lo = Math.min(lo, ratio); }
            double range = hi - lo;
            if (range == 0) { hi = 1; lo = -1; range = 2; }
            paint.setStrokeWidth(ui.dp(1)); paint.setTextSize(ui.dp(10)); paint.setTypeface(NativeTypefaces.weight(400));
            String[] labels = tickLabels(hi, lo);
            for (int tick = 0; tick <= 4; tick++) {
                float y = top + (bottom - top) * tick / 4f;
                paint.setColor(ui.line); canvas.drawLine(left, y, right, y, paint);
                paint.setColor(ui.dark ? 0xffa6aaa2 : 0xff62665e);
                paint.setTextAlign(Paint.Align.RIGHT); canvas.drawText(labels[tick], left - ui.dp(5), y + ui.dp(3), paint);
            }
            float zero = (float) (top + hi / range * (bottom - top));
            paint.setColor(ui.dark ? 0xffa6aaa2 : 0xff62665e); canvas.drawLine(left, zero, right, zero, paint);
            float step = (right - left) / data.size(), previousX = 0, previousY = 0;
            for (int i = 0; i < data.size(); i++) {
                double ratio = scale == 0 ? 0 : data.get(i).value / scale;
                float x = left + (i + .5f) * step, y = (float) (top + (hi - ratio) / range * (bottom - top));
                paint.setColor(ui.primary); paint.setAlpha(i == active() ? 255 : 180);
                if (kind.equals("LineChart")) {
                    if (i > 0) { paint.setStrokeWidth(ui.dp(2)); paint.setStrokeCap(Paint.Cap.ROUND); canvas.drawLine(previousX, previousY, x, y, paint); }
                    paint.setAlpha(255); paint.setColor(ui.elevated); canvas.drawCircle(x, y, ui.dp(i == active() ? 8 : 6), paint);
                    paint.setColor(ui.primary); canvas.drawCircle(x, y, ui.dp(i == active() ? 6 : 4), paint);
                } else if (ratio == 0) {
                    canvas.drawCircle(x, zero, ui.dp(4), paint);
                } else {
                    float half = Math.min(ui.dp(12), step * .29f);
                    RectF rect = new RectF(x - half, Math.min(y, zero), x + half, Math.max(y, zero));
                    Path bar = new Path();
                    float radius = ui.dp(4);
                    bar.addRoundRect(rect, ratio > 0 ? new float[] {radius,radius,radius,radius,0,0,0,0}
                            : new float[] {0,0,0,0,radius,radius,radius,radius}, Path.Direction.CW);
                    canvas.drawPath(bar, paint);
                }
                paint.setAlpha(255); paint.setColor(ui.text); paint.setTextAlign(Paint.Align.CENTER);
                canvas.drawText(Integer.toString(i + 1), x, getHeight() - ui.dp(5), paint);
                previousX = x; previousY = y;
            }
        }
        private void drawPie(Canvas canvas) {
            if (scale == 0 || total == 0) return;
            float diameter = Math.min(ui.dp(156), Math.min(getWidth(), getHeight()) - ui.dp(8));
            RectF circle = new RectF((getWidth() - diameter) / 2, (getHeight() - diameter) / 2,
                    (getWidth() + diameter) / 2, (getHeight() + diameter) / 2);
            float angle = -90;
            for (int i = 0; i < data.size(); i++) {
                Datum point = data.get(i); float sweep = (float) ((point.value / scale) / total * 360);
                if (sweep > 0) {
                    paint.setColor(color(point)); paint.setAlpha(i == active() ? 255 : 190); paint.setStyle(Paint.Style.FILL);
                    canvas.drawArc(circle, angle, sweep, true, paint);
                    // 扇区交界留同宽的表面色间隔，不用数据色外框。
                    if (sweep < 360) {
                        double radians = Math.toRadians(angle);
                        paint.setColor(ui.elevated); paint.setAlpha(255); paint.setStrokeWidth(ui.dp(2));
                        canvas.drawLine(circle.centerX(), circle.centerY(), circle.centerX() + (float) Math.cos(radians) * diameter / 2,
                                circle.centerY() + (float) Math.sin(radians) * diameter / 2, paint);
                    }
                }
                angle += sweep;
            }
            paint.setAlpha(255);
        }
        @Override public boolean onTouchEvent(MotionEvent event) {
            if (data.isEmpty() || !valid || event.getActionMasked() == MotionEvent.ACTION_CANCEL) return false;
            if (event.getActionMasked() != MotionEvent.ACTION_DOWN && event.getActionMasked() != MotionEvent.ACTION_UP) return true;
            if (kind.equals("PieChart")) {
                if (total == 0) return false;
                double angle = (Math.toDegrees(Math.atan2(event.getY() - getHeight() / 2f, event.getX() - getWidth() / 2f)) + 450) % 360;
                double sum = 0;
                for (int i = 0; i < data.size(); i++) { sum += (data.get(i).value / scale) / total * 360; if (angle < sum) { select(i); break; } }
            } else {
                float step = Math.max(1, (getWidth() - ui.dp(52)) / (float) data.size());
                select(Math.max(0, Math.min(data.size() - 1, (int) ((event.getX() - ui.dp(44)) / step))));
            }
            if (event.getActionMasked() == MotionEvent.ACTION_UP) performClick();
            return true;
        }
        @Override public boolean performClick() { super.performClick(); return true; }
    }
}
