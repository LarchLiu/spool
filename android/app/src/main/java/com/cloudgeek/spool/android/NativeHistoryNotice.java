package com.cloudgeek.spool.android;

import android.view.Gravity;
import android.view.View;
import android.widget.LinearLayout;
import android.widget.TextView;

/** Original history status paragraphs and the text-only retry control. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeHistoryNotice extends LinearLayout {
    private final NativeDomainPresentation chrome;
    final TextView unavailable, loading, retry;
    NativeHistoryNotice(NativeUi parent, boolean error, boolean more, boolean failed, Runnable reload) {
        super(parent.context);
        chrome = new NativeDomainPresentation(parent, this);
        NativeUi ui = chrome.ui; setOrientation(VERTICAL); setGravity(Gravity.CENTER_HORIZONTAL);
        unavailable = text(ui, ui.t("Native session history is unavailable"));
        loading = text(ui, ui.t("Loading earlier messages…"));
        retry = label(ui, ui.t("Retry loading earlier messages"), "text.ui");
        // Web 的 quiet 重试按钮使用 muted 墨色，不能被 text.ui 的默认正文色覆盖。
        chrome.textColor(retry, "muted");
        unavailable.setAccessibilityLiveRegion(ACCESSIBILITY_LIVE_REGION_POLITE);
        loading.setAccessibilityLiveRegion(ACCESSIBILITY_LIVE_REGION_POLITE);
        // 分数密度下整段水平留白只取整一次，避免左右各进位后把按钮额外撑宽。
        int leading = ui.dp(12);
        retry.setPadding(leading, ui.dp(8), ui.dp(24) - leading, ui.dp(8)); chrome.padding(retry, 8, 8);
        retry.setFocusable(true); retry.setOnClickListener(view -> reload.run()); ui.buttonKeys(retry);
        retry.setAccessibilityDelegate(new View.AccessibilityDelegate() {
            @Override public void onInitializeAccessibilityNodeInfo(View host, android.view.accessibility.AccessibilityNodeInfo info) {
                super.onInitializeAccessibilityNodeInfo(host, info); info.setClassName("android.widget.Button");
            }
        });
        add(unavailable, error, -1, ui); add(loading, more && !failed, -1, ui); add(retry, failed, -2, ui);
    }
    private TextView text(NativeUi ui, String value) {
        TextView text = label(ui, value, "text.secondary"); text.setGravity(Gravity.CENTER);
        return text;
    }
    private TextView label(NativeUi ui, String value, String role) {
        TextView text = chrome.label(value, role); ui.preciseText(text);
        // Web 的显式角色行高不被 CJK 回退字形撑大，保持完整行框并随共享字阶更新。
        chrome.paint(text, next -> ui.cssLineHeight(text, NativeTypography.resolve(role, next.textSize).lineHeight));
        return text;
    }
    private void add(TextView view, boolean visible, int width, NativeUi ui) {
        if (!visible) return;
        LayoutParams params = new LayoutParams(width, -2); params.bottomMargin = ui.dp(24);
        addView(view, params); NativeDomainPresentation.find(ui).margins(view, 0, 24);
    }
}
