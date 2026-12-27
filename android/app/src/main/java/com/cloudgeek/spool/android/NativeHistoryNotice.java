package com.cloudgeek.spool.android;

import android.view.Gravity;
import android.view.View;
import android.widget.LinearLayout;
import android.widget.TextView;

/** Original history status paragraphs and the text-only retry control. */
final class NativeHistoryNotice extends LinearLayout {
    private final NativeDomainPresentation chrome;
    final TextView unavailable, loading, retry;
    NativeHistoryNotice(NativeUi parent, boolean error, boolean more, boolean failed, Runnable reload) {
        super(parent.context);
        chrome = new NativeDomainPresentation(parent, this);
        NativeUi ui = chrome.ui; setOrientation(VERTICAL); setGravity(Gravity.CENTER_HORIZONTAL);
        unavailable = text(ui, ui.t("Native session history is unavailable"));
        loading = text(ui, ui.t("Loading earlier messages…"));
        retry = chrome.label(ui.t("Retry loading earlier messages"), "text.ui");
        unavailable.setAccessibilityLiveRegion(ACCESSIBILITY_LIVE_REGION_POLITE);
        loading.setAccessibilityLiveRegion(ACCESSIBILITY_LIVE_REGION_POLITE);
        retry.setPadding(ui.dp(12), ui.dp(8), ui.dp(12), ui.dp(8)); NativeDomainPresentation.find(ui).padding(retry, 8, 8);
        retry.setFocusable(true); retry.setOnClickListener(view -> reload.run()); ui.buttonKeys(retry);
        retry.setAccessibilityDelegate(new View.AccessibilityDelegate() {
            @Override public void onInitializeAccessibilityNodeInfo(View host, android.view.accessibility.AccessibilityNodeInfo info) {
                super.onInitializeAccessibilityNodeInfo(host, info); info.setClassName("android.widget.Button");
            }
        });
        add(unavailable, error, -1, ui); add(loading, more && !failed, -1, ui); add(retry, failed, -2, ui);
    }
    private TextView text(NativeUi ui, String value) {
        TextView text = NativeDomainPresentation.find(ui).label(value, "text.secondary"); text.setGravity(Gravity.CENTER);
        ui.preciseText(text);
        return text;
    }
    private void add(TextView view, boolean visible, int width, NativeUi ui) {
        if (!visible) return;
        LayoutParams params = new LayoutParams(width, -2); params.bottomMargin = ui.dp(24);
        addView(view, params); NativeDomainPresentation.find(ui).margins(view, 0, 24);
    }
}
