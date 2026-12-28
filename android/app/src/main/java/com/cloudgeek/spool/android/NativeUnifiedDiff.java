package com.cloudgeek.spool.android;

import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.Rect;
import android.graphics.Typeface;
import android.view.View;
import java.util.ArrayList;
import java.util.List;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/** One custom-painted unified column; only the rows in the viewport are drawn. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeUnifiedDiff extends View implements NativeDocumentAnchor.Lines {
    static final class Row {
        final String text; final char kind; final int old, next;
        Row(String text, char kind, int old, int next) { this.text = text; this.kind = kind; this.old = old; this.next = next; }
    }
    final List<Row> rows = new ArrayList<>();
    private final NativeUi ui;
    private NativeDiffPalette palette;
    private final Paint text = new Paint(Paint.ANTI_ALIAS_FLAG), fill = new Paint();
    private final Rect clip = new Rect();
    private int lineHeight, gutter, numberWidth, contentWidth;
    NativeUnifiedDiff(NativeUi ui, String patch) {
        super(ui.context); this.ui = ui; palette = new NativeDiffPalette(ui.dark);
        text.setTypeface(Typeface.MONOSPACE);
        text.setSubpixelText(true); text.setLinearText(true);
        Pattern pattern = Pattern.compile("^@@ -(\\d+)(?:,\\d+)? \\+(\\d+)(?:,\\d+)? @@");
        int old = 0, next = 0; boolean hunk = false; float width = 0;
        for (String value : patch.replaceFirst("\\n$", "").split("\n", -1)) {
            Matcher match = pattern.matcher(value); char kind = 'm'; String body = value; int before = 0, after = 0;
            if (match.find()) {
                if (!rows.isEmpty()) rows.add(new Row("⋯", 'm', 0, 0));
                try {
                    old = Integer.parseInt(match.group(1)); next = Integer.parseInt(match.group(2)); hunk = true;
                } catch (NumberFormatException invalid) {
                    // 无效或超出表示范围的 hunk 地址不能导致原生阅读器崩溃。
                    hunk = false;
                }
            }
            else if (value.startsWith("diff --git ")) hunk = false;
            else if (hunk && !value.isEmpty()) {
                char prefix = value.charAt(0);
                if (prefix == '+' || prefix == '-' || prefix == ' ') {
                    kind = prefix; body = value.substring(1);
                    if (prefix != '+') before = old++;
                    if (prefix != '-') after = next++;
                }
            }
            if (kind != 'm') { rows.add(new Row(body, kind, before, after)); width = Math.max(width, NativeCodeTabs.width(text, body, body.length())); }
        }
        contentWidth = Math.round(width) + gutter + ui.dp(12);
        StringBuilder accessible = new StringBuilder(ui.t("Git diff"));
        for (Row row : rows) accessible.append('\n').append(row.kind == 'm' ? ' ' : row.kind).append(row.text);
        setContentDescription(accessible);
        NativeCodePresentation.bind(ui, this, snapshot -> {
            float size = NativeCodePresentation.sizePx(this, snapshot);
            if (text.getTextSize() != size || lineHeight == 0) {
                NativeCodePresentation.beforeReflow(ui); NativeCodePresentation.paint(text, this, snapshot);
                lineHeight = NativeCodePresentation.lineHeight(this, snapshot);
                int digits = 1;
                for (Row row : rows) digits = Math.max(digits, Math.max(String.valueOf(row.old).length(), String.valueOf(row.next).length()));
                numberWidth = Math.round(text.measureText("0") * Math.max(4, digits + 1));
                gutter = numberWidth * 2 + Math.round(text.measureText("0") * 4);
                float widest = 0;
                for (Row row : rows) widest = Math.max(widest, NativeCodeTabs.width(text, row.text, row.text.length()));
                contentWidth = Math.round(widest) + gutter + ui.dp(12); requestLayout();
            }
            palette = new NativeDiffPalette(NativeCodePresentation.dark(snapshot));
            setBackgroundColor(palette.bg); invalidate();
        });
    }
    @Override public int lineAt(int y) { return Math.max(0, Math.min(rows.size() - 1, (y - ui.dp(8)) / lineHeight)); }
    @Override public int lineTop(int line) { return ui.dp(8) + Math.max(0, Math.min(rows.size(), line)) * lineHeight; }
    @Override protected void onMeasure(int widthSpec, int heightSpec) {
        setMeasuredDimension(resolveSize(contentWidth, widthSpec), resolveSize(ui.dp(32) + rows.size() * lineHeight, heightSpec));
    }
    @Override protected void onDraw(Canvas canvas) {
        canvas.getClipBounds(clip); int first = Math.max(0, (clip.top - ui.dp(8)) / lineHeight);
        for (int i = first; i < rows.size(); i++) {
            int top = ui.dp(8) + i * lineHeight; if (top > clip.bottom) break;
            Row row = rows.get(i); fill.setColor(row.kind == '+' ? palette.additionBg : row.kind == '-' ? palette.deletionBg : row.kind == 'm' ? palette.separator : palette.bg);
            canvas.drawRect(0, top, getWidth(), top + lineHeight, fill);
            float baseline = top + (lineHeight - text.ascent() - text.descent()) / 2;
            float ch = text.measureText("0"); text.setColor(palette.number);
            if (row.old > 0) canvas.drawText(String.valueOf(row.old), ch, baseline, text);
            if (row.next > 0) canvas.drawText(String.valueOf(row.next), ch + numberWidth, baseline, text);
            if (row.kind == '+' || row.kind == '-') canvas.drawText(String.valueOf(row.kind), gutter - ch * 2, baseline, text);
            text.setColor(row.kind == 'm' ? palette.number : palette.fg); NativeCodeTabs.draw(canvas, text, row.text, gutter, baseline);
        }
    }
}
