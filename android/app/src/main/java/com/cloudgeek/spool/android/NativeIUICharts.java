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
// 依赖 NativeUi、图表类型与展示绑定，仅程序化构造，不支持 XML 布局加载。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeIUICharts extends LinearLayout {
    private final NativeUi ui;
    private final NativeIUIPresentation presentation;
    private final NativeIUIPresentation.Binding presentationBinding;
    private final boolean ownPresentation;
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

    NativeIUICharts(NativeUi ui, String kind) { this(ui, kind, null); }
    NativeIUICharts(NativeUi ui, String kind, NativeIUIPresentation shared) {
        super(ui.context);
        this.ui = ui; this.kind = kind;
        ownPresentation = shared == null;
        presentation = ownPresentation ? new NativeIUIPresentation(ui, this) : shared;
        setOrientation(VERTICAL);
        setPadding(ui.dp(17), ui.dp(17), ui.dp(17), ui.dp(17));
        setBackground(ui.shape(ui.surface, 14, ui.line));
        title = ui.text("", 0, ui.text); presentation.text(title, "text.heading.sm", presentation.snapshot());
        LayoutParams caption = new LayoutParams(-1, -2); caption.bottomMargin = ui.dp(6); addView(title, caption);
        reading = ui.text("", 0, ui.text); presentation.text(reading, "text.secondary", presentation.snapshot()); addView(reading, new LayoutParams(-1, -2));
        status = ui.text("", 0, ui.text); presentation.text(status, "text.secondary", presentation.snapshot()); status.setAccessibilityLiveRegion(ACCESSIBILITY_LIVE_REGION_POLITE);
        addView(status, new LayoutParams(-1, -2));
        plot = new Plot();
        scroll = new HorizontalScrollView(ui.context);
        scroll.setFillViewport(true); scroll.setHorizontalScrollBarEnabled(true);
        scroll.addView(plot, new HorizontalScrollView.LayoutParams(-1, -2));
        LayoutParams plotParams = new LayoutParams(-1, -2); plotParams.topMargin = ui.dp(12); plotParams.bottomMargin = ui.dp(4);
        addView(scroll, plotParams);
        values = ui.column(); addView(values, new LayoutParams(-1, -2));
        presentationBinding = presentation.bind(this, this::present);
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
                && rows != null && rows.length() <= (kind.equals("PieChart") ? NativeIUIChartPalette.COUNT : 48);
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
        boolean[] used = new boolean[NativeIUIChartPalette.COUNT];
        for (int slot : slots.values()) used[slot] = true;
        if (valid) {
            NumberFormat format = NumberFormat.getNumberInstance(Locale.forLanguageTag(ui.locale));
            format.setMaximumFractionDigits(340); format.setGroupingUsed(true);
            for (int i = 0; i < labels.size(); i++) {
                String label = labels.get(i);
                int slot = slots.containsKey(label) ? slots.get(label) : 0;
                if (!slots.containsKey(label) && kind.equals("PieChart")) {
                    while (slot < NativeIUIChartPalette.COUNT - 1 && used[slot]) slot++;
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
                button.setOnFocusChangeListener((view, focus) -> {
                    if (focus) select(index);
                    else paintSelection(view, presentation.snapshot());
                });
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
        present(presentation.snapshot());
        plot.requestLayout(); plot.invalidate();
    }
    private void present(NativeAppearanceSnapshot next) {
        WebPalette palette = next.palette;
        setBackground(ui.shape(palette.surface, presentation.corner(14, next), next.moreContrast ? palette.text : palette.line));
        presentation.padding(this, 17, 17, next);
        presentation.text(title, "text.heading.sm", next); presentation.margin(title, 0, 6, next);
        presentation.text(reading, "text.secondary", next); presentation.text(status, "text.secondary", next);
        presentation.margin(scroll, 12, 4, next);
        for (Button button : buttons.values()) {
            presentation.text(button, "text.secondary", next);
            presentation.padding(button, 6, 6, next); paintSelection(button, next);
        }
        if (kind.equals("PieChart")) for (Datum point : data) {
            Button button = buttons.get(point.label);
            if (button != null && button.getCompoundDrawablesRelative()[0] instanceof android.graphics.drawable.GradientDrawable) {
                // 系列色不是文字图标；通用按钮墨色不能覆盖分类色块。
                button.setCompoundDrawableTintList(null);
                android.graphics.drawable.GradientDrawable swatch = (android.graphics.drawable.GradientDrawable) button.getCompoundDrawablesRelative()[0];
                swatch.setColor(color(point)); swatch.setStroke(ui.dp(1), palette.text);
            }
        }
        if (plot.updateMetrics(next)) plot.requestLayout();
        plot.invalidate();
    }
    private void paintSelection(View button, NativeAppearanceSnapshot next) {
        WebPalette palette = next.palette;
        int selectedFill = palette.selected;
        button.setBackground(ui.shape(button.isSelected() ? selectedFill : 0, presentation.corner(6, next),
                button.hasFocus() && next.moreContrast ? palette.text : 0));
    }

    private static boolean textValid(String value, int max) { return value.length() <= max && !NativeIUIRenderer.trim(value).isEmpty(); }
    private int color(Datum point) { return NativeIUIChartPalette.color(presentation.snapshot().dark, point.slot); }
    private int active() {
        for (int i = 0; i < data.size(); i++) if (data.get(i).label.equals(selected)) return i;
        return data.size() - 1;
    }
    private void select(int index) {
        if (index < 0 || index >= data.size()) return;
        Datum point = data.get(index); selected = point.label; reading.setText(NativeLocalPresentation.compose(ui, point.label, " · ", point.display));
        for (int i = 0; i < values.getChildCount(); i++) {
            View button = values.getChildAt(i); button.setSelected(i == index);
            paintSelection(button, presentation.snapshot());
        }
        plot.invalidate();
    }
    void close() {
        presentationBinding.close(); if (ownPresentation) presentation.close();
        for (Button button : buttons.values()) {
            button.setOnClickListener(null); button.setOnFocusChangeListener(null); button.setOnHoverListener(null); button.setOnKeyListener(null);
        }
        values.removeAllViews(); buttons.clear(); data.clear(); slots.clear();
    }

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
        final RectF barBounds = new RectF();
        final Path bar = new Path();
        final float[] positiveRadii = new float[8], negativeRadii = new float[8];
        float left, top, bottom, labelBaseline;
        int plotHeight = ui.dp(180);
        Plot() { super(ui.context); setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO); }
        boolean updateMetrics(NativeAppearanceSnapshot next) {
            float oldSize = paint.getTextSize(), oldLeft = left; int oldHeight = plotHeight;
            presentation.paint(paint, "text.secondary", next);
            double hi = 0, lo = 0;
            for (Datum point : data) { double ratio = scale == 0 ? 0 : point.value / scale; hi = Math.max(hi, ratio); lo = Math.min(lo, ratio); }
            if (hi == lo) { hi = 1; lo = -1; }
            float labelWidth = 0;
            for (String label : tickLabels(hi, lo)) labelWidth = Math.max(labelWidth, paint.measureText(label));
            left = Math.max(ui.dp(44), labelWidth + ui.dp(10));
            Paint.FontMetrics metrics = paint.getFontMetrics();
            float line = Math.max(metrics.descent - metrics.ascent, paint.getTextSize() * NativeTypography.resolve("text.secondary", next.textSize).lineHeight);
            top = Math.max(ui.dp(10), line / 2); bottom = top + ui.dp(148);
            labelBaseline = bottom + ui.dp(6) - metrics.ascent;
            plotHeight = kind.equals("PieChart") ? ui.dp(180) : (int) Math.ceil(labelBaseline + metrics.descent + ui.dp(5));
            return oldSize != paint.getTextSize() || oldLeft != left || oldHeight != plotHeight;
        }
        @Override protected void onMeasure(int widthSpec, int heightSpec) {
            updateMetrics(presentation.snapshot());
            int width = MeasureSpec.getSize(widthSpec);
            if (!kind.equals("PieChart")) width = Math.max(width, (int) Math.ceil(left) + ui.dp(Math.max(1, data.size()) * 43 + 8));
            setMeasuredDimension(width, plotHeight);
        }
        @Override protected void onDraw(Canvas canvas) {
            if (!valid || data.isEmpty()) return;
            if (kind.equals("PieChart")) { drawPie(canvas); return; }
            NativeAppearanceSnapshot next = presentation.snapshot(); WebPalette palette = next.palette;
            updateMetrics(next);
            float right = getWidth() - ui.dp(8);
            double hi = 0, lo = 0;
            for (Datum point : data) { double ratio = scale == 0 ? 0 : point.value / scale; hi = Math.max(hi, ratio); lo = Math.min(lo, ratio); }
            double range = hi - lo;
            if (range == 0) { hi = 1; lo = -1; range = 2; }
            paint.setStrokeWidth(ui.dp(1));
            Paint.FontMetrics font = paint.getFontMetrics();
            String[] labels = tickLabels(hi, lo);
            for (int tick = 0; tick <= 4; tick++) {
                float y = top + (bottom - top) * tick / 4f;
                paint.setColor(next.moreContrast ? palette.text : palette.line); canvas.drawLine(left, y, right, y, paint);
                paint.setColor(presentation.color("muted", next));
                paint.setTextAlign(Paint.Align.RIGHT); canvas.drawText(labels[tick], left - ui.dp(5), y - (font.ascent + font.descent) / 2, paint);
            }
            float zero = (float) (top + hi / range * (bottom - top));
            paint.setColor(presentation.color("muted", next)); canvas.drawLine(left, zero, right, zero, paint);
            float step = (right - left) / data.size(), previousX = 0, previousY = 0;
            // 复用圆角数组，每帧仍使用当前屏幕密度，保持原有数据端圆角。
            float radius = ui.dp(4);
            for (int corner = 0; corner < 4; corner++) { positiveRadii[corner] = radius; negativeRadii[corner + 4] = radius; }
            for (int i = 0; i < data.size(); i++) {
                double ratio = scale == 0 ? 0 : data.get(i).value / scale;
                float x = left + (i + .5f) * step, y = (float) (top + (hi - ratio) / range * (bottom - top));
                paint.setColor(palette.primary); paint.setAlpha(i == active() ? 255 : 180);
                if (kind.equals("LineChart")) {
                    if (i > 0) { paint.setStrokeWidth(ui.dp(2)); paint.setStrokeCap(Paint.Cap.ROUND); canvas.drawLine(previousX, previousY, x, y, paint); }
                    paint.setAlpha(255); paint.setColor(palette.surface); canvas.drawCircle(x, y, ui.dp(i == active() ? 8 : 6), paint);
                    paint.setColor(palette.primary); canvas.drawCircle(x, y, ui.dp(i == active() ? 6 : 4), paint);
                } else if (ratio == 0) {
                    canvas.drawCircle(x, zero, ui.dp(4), paint);
                } else {
                    float half = Math.min(ui.dp(12), step * .29f);
                    barBounds.set(x - half, Math.min(y, zero), x + half, Math.max(y, zero));
                    bar.rewind();
                    bar.addRoundRect(barBounds, ratio > 0 ? positiveRadii : negativeRadii, Path.Direction.CW);
                    canvas.drawPath(bar, paint);
                }
                paint.setAlpha(255); paint.setColor(palette.text); paint.setTextAlign(Paint.Align.CENTER);
                canvas.drawText(Integer.toString(i + 1), x, labelBaseline, paint);
                previousX = x; previousY = y;
            }
        }
        private void drawPie(Canvas canvas) {
            if (scale == 0 || total == 0) return;
            float diameter = Math.min(ui.dp(156), Math.min(getWidth(), getHeight()) - ui.dp(8));
            RectF circle = new RectF((getWidth() - diameter) / 2, (getHeight() - diameter) / 2,
                    (getWidth() + diameter) / 2, (getHeight() + diameter) / 2);
            float angle = -90;
            Path[] edges = new Path[data.size()];
            for (int i = 0; i < data.size(); i++) {
                Datum point = data.get(i); float sweep = (float) ((point.value / scale) / total * 360);
                if (sweep > 0) {
                    paint.setColor(color(point)); paint.setAlpha(i == active() ? 255 : 190); paint.setStyle(Paint.Style.FILL);
                    canvas.drawArc(circle, angle, sweep, true, paint);
                    Path edge = edges[i] = new Path();
                    if (sweep < 360) { edge.addArc(circle, angle, sweep); edge.lineTo(circle.centerX(), circle.centerY()); edge.close(); }
                    else edge.addOval(circle, Path.Direction.CW);
                }
                angle += sweep;
            }
            // 分类填色不变；表面色间隔与可读轮廓让同色自定义底也保留扇区边界。
            WebPalette palette = presentation.snapshot().palette;
            paint.setAlpha(255); paint.setStyle(Paint.Style.STROKE); paint.setStrokeJoin(Paint.Join.ROUND);
            for (int pass = 0; pass < 2; pass++) {
                paint.setColor(pass == 0 ? palette.surface : palette.text);
                for (int i = 0; i < edges.length; i++) if (edges[i] != null) {
                    paint.setStrokeWidth(ui.dp(i == active() ? 2.5f : 1.25f) + (pass == 0 ? ui.dp(4) : 0));
                    canvas.drawPath(edges[i], paint);
                }
            }
            paint.setStyle(Paint.Style.FILL);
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
                float step = Math.max(1, (getWidth() - left - ui.dp(8)) / (float) data.size());
                select(Math.max(0, Math.min(data.size() - 1, (int) ((event.getX() - left) / step))));
            }
            if (event.getActionMasked() == MotionEvent.ACTION_UP) performClick();
            return true;
        }
        @Override public boolean performClick() { super.performClick(); return true; }
    }
}
