package com.cloudgeek.spool.android;

import android.view.Gravity;
import android.view.View;
import android.widget.LinearLayout;
import android.widget.TextView;

/** Small acknowledgement marker shared by queued rows and steering bubbles. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeDeliveryStatus extends LinearLayout {
    NativeDeliveryStatus(NativeUi parent, String status, Runnable edit) {
        super(parent.context);
        NativeDomainPresentation owner = NativeDomainPresentation.find(parent);
        NativeDomainPresentation chrome = owner == null ? new NativeDomainPresentation(parent, this) : owner;
        NativeUi ui = chrome.ui;
        NativeLocalPresentation.observe(ui, this);
        setGravity(Gravity.CENTER_VERTICAL);
        setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        boolean failed = status.equals("failed");
        View icon = failed ? ui.decorativeIcon("circle_alert", 12) : new NativeSpinner(ui, 12, "");
        if (failed) chrome.paint(icon, next -> ((android.widget.ImageView) icon).setImageTintList(
                android.content.res.ColorStateList.valueOf(NativeDomainPresentation.color(next, "error"))));
        icon.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
        addView(icon, new LayoutParams(ui.dp(12), ui.dp(12)));
        TextView text = chrome.secondary(ui.t(failed ? "Send failed" : "Sending…"));
        if (failed) chrome.textColor(text, "error");
        text.setMinimumHeight(ui.dp(26));
        LayoutParams label = new LayoutParams(-2, -2); label.leftMargin = ui.dp(5);
        text.setGravity(Gravity.CENTER_VERTICAL); addView(text, label);
        if (failed && edit != null) {
            android.widget.Button button = chrome.quiet(ui.t("Edit message"), edit);
            button.setMinHeight(ui.dp(26)); button.setMinimumHeight(ui.dp(26));
            button.setPadding(ui.dp(6), 0, ui.dp(4), 0);
            chrome.padding(button, 0, 0); addView(button, new LayoutParams(-2, -2));
        }
    }
}
