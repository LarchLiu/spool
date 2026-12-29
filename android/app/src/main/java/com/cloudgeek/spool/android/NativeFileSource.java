package com.cloudgeek.spool.android;

import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.Rect;
import android.graphics.Typeface;
import android.view.Gravity;

/** 原生可选源码保持不换行，只绘制视口内行号，并让行号沟槽随水平滚动保持固定。 */
// 仅由文件查看器程序化创建，必须传入 NativeUi、源码与定位行，不供 XML 膨胀。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeFileSource extends NativeTextView {
    private final NativeUi ui;
    private final Paint number = new Paint(Paint.ANTI_ALIAS_FLAG), fill = new Paint();
    private final Rect clip = new Rect();
    private NativeSourcePalette palette;
    private NativeDiffPalette chrome;
    private int gutter;
    float character;
    final int targetLine;
    private final int digits;
    private final String path, contents;
    private NativeSyntax.Binding syntaxBinding;
    private Boolean syntaxDark;
    private float presentationSize = -1;

    NativeFileSource(NativeUi ui, String contents, int line) { this(ui, "", contents, line); }
    NativeFileSource(NativeUi ui, String path, String contents, int line) {
        super(ui.context);
        this.ui = ui; this.path = path; this.contents = contents; targetLine = line;
        int count = 1;
        for (int i = 0; i < contents.length(); i++) if (contents.charAt(i) == '\n') count++;
        digits = String.valueOf(count).length();
        setTypeface(Typeface.MONOSPACE); getPaint().setLinearText(true); getPaint().setSubpixelText(true);
        setIncludeFontPadding(false); setGravity(Gravity.TOP | Gravity.START);
        setHorizontallyScrolling(true); setTextIsSelectable(true);
        NativeUi.simpleBreakStrategy(this);
        number.setTypeface(Typeface.MONOSPACE); number.setLinearText(true); number.setSubpixelText(true);
        number.setTextAlign(Paint.Align.RIGHT);
        NativeCodeTabs.setText(this, contents);
        setContentDescription(ui.t("Source"));
        NativeCodePresentation.bind(ui, this, this::presentation);
    }
    private void presentation(NativeAppearanceSnapshot snapshot) {
        float size = NativeCodePresentation.sizePx(this, snapshot);
        if (presentationSize != size) {
            NativeCodePresentation.beforeReflow(ui); presentationSize = size;
            NativeCodePresentation.text(ui, this, snapshot);
            float[] advances = new float[1]; getPaint().getTextWidths("0", advances); character = advances[0];
            gutter = Math.round((digits + 3) * character) + ui.dp(2);
            setPadding(gutter + Math.round(character), ui.dp(20), Math.round(character * 2), ui.dp(32));
            number.setTextSize(getTextSize()); requestLayout();
        }
        boolean dark = NativeCodePresentation.dark(snapshot);
        palette = NativeCodePresentation.source(snapshot); chrome = NativeCodePresentation.diff(snapshot);
        setTextColor(palette.foreground); setHighlightColor(palette.selection); setBackgroundColor(chrome.bg);
        if (syntaxDark == null || syntaxDark != dark) {
            syntaxDark = dark;
            if (syntaxBinding != null) { syntaxBinding.close(); syntaxBinding = null; }
            NativeSyntax.clearSpans(getText());
            if (ui.syntax != null && !path.isEmpty()) syntaxBinding = ui.syntax.bind(this, path, contents, dark, lines -> NativeSyntax.apply(this, lines, dark));
        }
        invalidate();
    }
    @Override protected void onDraw(Canvas canvas) {
        android.text.Layout layout = getLayout();
        int first = 0, last = -1;
        if (layout != null) {
            canvas.getClipBounds(clip);
            first = layout.getLineForVertical(Math.max(0, clip.top - getPaddingTop()));
            last = layout.getLineForVertical(Math.max(0, clip.bottom - getPaddingTop()));
            for (int i = first; i <= last; i++) if (i + 1 == targetLine) {
                fill.setColor(palette.selection);
                canvas.drawRect(0, getPaddingTop() + layout.getLineTop(i), getWidth(), getPaddingTop() + layout.getLineBottom(i), fill);
            }
        }
        super.onDraw(canvas);
        if (layout != null) {
            int left = getParent() instanceof android.widget.HorizontalScrollView ? ((android.widget.HorizontalScrollView) getParent()).getScrollX() : 0;
            fill.setColor(chrome.bg); canvas.drawRect(left, clip.top, left + gutter, clip.bottom, fill);
            for (int i = first; i <= last; i++) {
                if (i + 1 == targetLine) {
                    fill.setColor(palette.gutterSelection);
                    canvas.drawRect(left, getPaddingTop() + layout.getLineTop(i), left + gutter - ui.dp(2), getPaddingTop() + layout.getLineBottom(i), fill);
                }
                number.setColor(i + 1 == targetLine ? palette.selectedNumber : chrome.number);
                canvas.drawText(String.valueOf(i + 1), left + gutter - character - ui.dp(2), getPaddingTop() + layout.getLineBaseline(i), number);
            }
        }
    }
    int targetTop() { return getLayout() == null || targetLine < 1 || targetLine > getLineCount() ? -1 : getPaddingTop() + getLayout().getLineTop(targetLine - 1); }
    int targetHeight() { return getLayout() == null || targetLine < 1 || targetLine > getLineCount() ? 0 : getLayout().getLineBottom(targetLine - 1) - getLayout().getLineTop(targetLine - 1); }
}
