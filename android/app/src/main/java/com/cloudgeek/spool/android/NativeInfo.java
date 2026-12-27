package com.cloudgeek.spool.android;

import android.widget.LinearLayout;
import android.widget.TextView;
import java.util.function.Supplier;

/** Title-adjacent information, opened explicitly and refreshed while visible. */
final class NativeInfo {
    final NativeUi.IconButton button;
    private final NativeUi ui;
    private final String title;
    private final Supplier<String> details;
    private NativePopover popup;
    private TextView text;

    NativeInfo(NativeUi ui, String title, Supplier<String> details) {
        this.ui = ui; this.title = title; this.details = details;
        button = ui.icon("info", 14, NativeLocalPresentation.compose(ui, ui.t("Information"), ": ", title), this::show);
    }

    private void show() {
        if (popup != null && popup.isShowing()) { popup.dismiss(); return; }
        popup = new NativePopover(ui, 300, 10, 13);
        NativeUi ui = popup.ui;
        popup.content.addView(NativeDomainPresentation.heading(ui, title, "text.heading.sm", 12)); popup.content.addView(NativeDomainPresentation.gap(ui, 8));
        text = NativeDomainPresentation.label(ui, details.get(), "text.ui", 12, ui.text); text.setTextIsSelectable(true);
        popup.content.addView(text, new LinearLayout.LayoutParams(-1, -2));
        popup.show(button, false);
    }

    void refresh() { if (popup != null && popup.isShowing()) text.setText(details.get()); }
}
