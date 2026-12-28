package com.cloudgeek.spool.android;

import android.view.Gravity;
import android.view.View;
import android.widget.FrameLayout;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.TextView;

/** Web's loading page while the retained session is being checked. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeConnecting extends FrameLayout {
    final TextView message;
    final Button retry;
    final NativeDomainPresentation presentation;
    NativeConnecting(NativeUi parent, String error, Runnable retry, Runnable settings) {
        super(parent.context);
        presentation = new NativeDomainPresentation(parent, this);
        NativeUi ui = presentation.ui;
        LinearLayout body = ui.padded(28, 25);
        body.setGravity(Gravity.CENTER);
        body.addView(ui.logo(32));
        presentation.padding(body, 25, 25);
        presentation.surface(this, "surface", 0, false);
        body.addView(presentation.gap(15));
        TextView status = presentation.secondary(ui.t("Connecting to your workspace…"));
        status.setGravity(Gravity.CENTER);
        status.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        body.addView(status);
        body.addView(presentation.gap(15));
        message = presentation.error(""); message.setGravity(Gravity.CENTER);
        body.addView(message); body.addView(presentation.gap(15));
        this.retry = presentation.button(ui.t("Retry"), false, retry); body.addView(this.retry);
        bind(error, false);
        addView(body, new LayoutParams(-1, -1));
        NativeUi.IconButton preferences = ui.icon("settings", 20, ui.t("Settings"), settings);
        LayoutParams top = new LayoutParams(ui.dp(32), ui.dp(32), Gravity.TOP | Gravity.END);
        top.topMargin = ui.dp(20);
        top.setMarginEnd(ui.dp(20));
        addView(preferences, top);
        presentation.margins(preferences, 20, 0);
    }
    void bind(String error, boolean busy) {
        message.setText(error == null ? "" : error);
        message.setVisibility(error == null || error.isEmpty() ? GONE : VISIBLE);
        retry.setVisibility(message.getVisibility()); retry.setEnabled(!busy);
    }
}
