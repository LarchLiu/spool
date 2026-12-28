package com.cloudgeek.spool.android;

import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import org.json.JSONArray;
import org.json.JSONObject;

/** 高度受限且可选择文本的控制结果区域，独立于历史回合。 */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeCommandNotice extends NativeSurface {
    private final NativeDomainPresentation chrome;
    final TextView text;
    final NativeUi.IconButton close;
    final LinearLayout row;
    private JSONArray displayedResults;

    NativeCommandNotice(NativeUi ui, String value, Runnable dismiss) {
        super(ui, ui.elevated, ui.line, 10, 0, 0, 0);
        chrome = new NativeDomainPresentation(ui, this);
        chrome.paint(this, next -> { WebPalette palette = next.palette; updateAppearance(palette.elevated, NativeDomainPresentation.color(next, "border"), chrome.corner(next, 10), palette.shadow); });
        setPadding(ui.dp(1), ui.dp(1), ui.dp(1), ui.dp(1)); chrome.padding(this, 1, 1);
        ScrollView scroll = new ScrollView(ui.context);
        scroll.setVerticalScrollBarEnabled(false);
        row = ui.row(); row.setGravity(android.view.Gravity.TOP);
        row.setPadding(ui.dp(15), ui.dp(12), ui.dp(15), ui.dp(12)); chrome.padding(row, 12, 12);
        text = chrome.label(value, "text.code"); text.setTypeface(android.graphics.Typeface.MONOSPACE);

        text.setTextIsSelectable(true); ui.preciseText(text);
        text.setAccessibilityLiveRegion(ACCESSIBILITY_LIVE_REGION_POLITE);
        row.addView(text, new LayoutParams(0, -2, 1));
        close = ui.icon("close", 15, ui.t("Dismiss"), dismiss == null ? () -> {} : dismiss);
        if (dismiss == null) close.setVisibility(GONE);
        LayoutParams button = new LayoutParams(ui.dp(32), ui.dp(32)); button.leftMargin = ui.dp(10); row.addView(close, button);
        scroll.addView(row, new ScrollView.LayoutParams(-1, -2));
        addView(scroll, new LayoutParams(-1, -2));
    }

    /** 完整替换快照：重连不重复追加结果，空数组清空通知区域。 */
    void bindResults(JSONArray results) {
        if (NativeChatState.equivalent(displayedResults, results)) return;
        displayedResults = (JSONArray) NativeChatState.snapshot(results);
        StringBuilder value = new StringBuilder();
        for (int i = results == null ? -1 : results.length() - 1; i >= 0; i--) {
            JSONObject result = results.optJSONObject(i);
            if (result == null) continue;
            if (value.length() > 0) value.append("\n\n");
            value.append(result.optString("command")).append('\n').append(result.optString("message"));
        }
        text.setText(value.toString());
        setVisibility(value.length() == 0 ? GONE : VISIBLE);
    }

    @Override protected void onMeasure(int widthSpec, int heightSpec) {
        int maximum = Math.min(Math.round(180 * getResources().getDisplayMetrics().density),
                MeasureSpec.getMode(heightSpec) == MeasureSpec.UNSPECIFIED ? Integer.MAX_VALUE : MeasureSpec.getSize(heightSpec));
        super.onMeasure(widthSpec, MeasureSpec.makeMeasureSpec(maximum, MeasureSpec.AT_MOST));
    }
}
