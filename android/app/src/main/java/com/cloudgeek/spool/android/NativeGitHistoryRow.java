package com.cloudgeek.spool.android;

import android.graphics.Canvas;
import android.graphics.Paint;
import android.text.SpannableStringBuilder;
import android.text.Spanned;
import android.text.style.ReplacementSpan;
import android.view.View;
import android.widget.LinearLayout;
import org.json.JSONArray;
import org.json.JSONObject;

/** Custom history row with inline tag badges and an outgoing-commit icon. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeGitHistoryRow extends LinearLayout {
    NativeGitHistoryRow(NativeUi ui, JSONObject commit, Runnable click) {
        super(ui.context); setOrientation(VERTICAL); setPadding(ui.dp(12), ui.dp(7), ui.dp(12), ui.dp(7)); NativeDomainPresentation.bindPadding(ui, this, 7, 7);
        setBackground(ui.states(0, 5, 0, ui.selected, 0, ui.hover)); NativeDomainPresentation.bindBackground(ui, this, () -> ui.states(0, NativeDomainPresentation.corner(ui, 5), 0, ui.selected, 0, ui.hover)); ui.focusOnPress(this); ui.buttonKeys(this);
        setOnClickListener(view -> click.run());
        String subject = commit.optString("subject"), id = commit.optString("id");
        NativeTextView heading = heading(ui, commit, subject);
        heading.setMaxLines(2); heading.setEllipsize(android.text.TextUtils.TruncateAt.END);
        heading.setOnClickListener(view -> performClick()); heading.setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO); addView(heading, new LayoutParams(-1, -2));
        String stamp = commit.optLong("time") == 0 ? "" : " · " + java.text.DateFormat.getDateInstance(java.text.DateFormat.SHORT).format(new java.util.Date(commit.optLong("time") * 1000));
        NativeTextView metadata = new NativeTextView(ui.context); NativeDomainPresentation.bindText(ui, metadata, "text.meta");
        String detail = id.substring(0, Math.min(7, id.length())) + " · " + commit.optString("author") + stamp;
        metadata.setText(detail); metadata.setSingleLine(true); metadata.setEllipsize(android.text.TextUtils.TruncateAt.END);
        metadata.setOnClickListener(view -> performClick()); metadata.setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO); addView(metadata, new LayoutParams(-1, -2));
        setContentDescription(heading.getContentDescription() + " · " + detail); setTooltipText(heading.getContentDescription());
        setAccessibilityDelegate(new View.AccessibilityDelegate() {
            @Override public void onInitializeAccessibilityNodeInfo(View view, android.view.accessibility.AccessibilityNodeInfo info) {
                super.onInitializeAccessibilityNodeInfo(view, info); info.setClassName("android.widget.Button");
            }
        });
    }
    static NativeTextView heading(NativeUi ui, JSONObject commit, String prefix) {
        SpannableStringBuilder title = new SpannableStringBuilder(prefix); java.util.List<String> description = new java.util.ArrayList<>();
        if (!prefix.isEmpty()) description.add(prefix);
        JSONArray tags = commit.optJSONArray("tags");
        if (tags != null) for (int i = 0; i < tags.length(); i++) {
            String tag = tags.optString(i); badge(title, new Badge(ui, tag)); description.add(tag);
        }
        if (commit.optBoolean("unpushed")) { badge(title, new Badge(ui, null)); description.add(ui.t("Not pushed")); }
        NativeTextView heading = new NativeTextView(ui.context); NativeDomainPresentation.bindText(ui, heading, "text.label");
        heading.setText(title); heading.setContentDescription(String.join(" · ", description)); return heading;
    }
    private static void badge(SpannableStringBuilder text, Badge badge) {
        if (text.length() > 0) text.append(" "); int start = text.length(); text.append(badge.label == null ? "↑" : badge.label);
        text.setSpan(badge, start, text.length(), Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
    }
    private static final class Badge extends ReplacementSpan {
        final NativeUi ui; final String label;
        Badge(NativeUi ui, String label) { this.ui = ui; this.label = label; }
        // Match the light/dark tag ink in web/src/git-panel.css.
        private int color() { return label == null ? ui.muted : ui.dark ? 0xff6bcf9a : 0xff18794e; }
        private Paint ink(Paint source) {
            Paint ink = new Paint(source); var owner = NativeDomainPresentation.find(ui);
            var style = NativeTypography.resolve("text.meta", owner == null ? "normal" : owner.snapshot().textSize);
            ink.setTextSize(android.util.TypedValue.applyDimension(android.util.TypedValue.COMPLEX_UNIT_SP, style.fontSizeSp, ui.context.getResources().getDisplayMetrics()));
            ink.setColor(color()); return ink;
        }
        @Override public int getSize(Paint paint, CharSequence text, int start, int end, Paint.FontMetricsInt metrics) {
            Paint copy = ink(paint);
            if (metrics != null) {
                Paint.FontMetricsInt glyph = copy.getFontMetricsInt();
                metrics.ascent = Math.min(metrics.ascent, glyph.ascent - ui.dp(2)); metrics.top = Math.min(metrics.top, metrics.ascent);
                metrics.descent = Math.max(metrics.descent, glyph.descent + ui.dp(2)); metrics.bottom = Math.max(metrics.bottom, metrics.descent);
            }
            return Math.round((label == null ? ui.dp(11) : copy.measureText(label) + ui.dp(16)) + ui.dp(6));
        }
        @Override public void draw(Canvas canvas, CharSequence text, int start, int end, float x, int top, int y, int bottom, Paint paint) {
            Paint ink = ink(paint); float width = getSize(paint, text, start, end, null);
            float height = Math.min(bottom - top, Math.max(ui.dp(15), ink.descent() - ink.ascent() + NativeDomainPresentation.spacing(ui, 4)));
            float center = (top + bottom) / 2f, at = center - height / 2, stroke = ui.dp(1), inset = stroke / 2;
            ink.setStyle(Paint.Style.STROKE); ink.setStrokeWidth(stroke); ink.setColor(label == null ? ui.borderStrong : color());
            float radius = ui.dp(NativeDomainPresentation.corner(ui, 3));
            // 描边居中于路径，须内缩半个笔宽，并按真实行框居中，避免顶部与左边被裁切。
            canvas.drawRoundRect(x + inset, at + inset, x + width - inset, at + height - inset, radius, radius, ink);
            int iconSize = ui.dp(label == null ? 11 : 10);
            android.graphics.drawable.Drawable icon = NativeIcons.drawable(ui.context, label == null ? "arrow_up" : "tag", color(), iconSize);
            int save = canvas.save(); canvas.translate(x + ui.dp(3), center - iconSize / 2f); icon.draw(canvas); canvas.restoreToCount(save);
            if (label != null) { ink.setStyle(Paint.Style.FILL); ink.setColor(color()); canvas.drawText(label, x + ui.dp(16), center - (ink.ascent() + ink.descent()) / 2, ink); }
        }
    }
}
