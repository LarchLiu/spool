package com.cloudgeek.spool.android;

import android.app.Dialog;
import android.view.Gravity;
import android.view.View;
import android.view.Window;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.lang.ref.WeakReference;
import java.util.function.Consumer;

/** 原生图片预览：缩放工具栏、有界原始尺寸图片视口与弹窗背景。 */
final class NativeImagePreview extends Dialog {
    final Content content;
    private final NativeUi ui;
    final NativeModalFrame modal;
    final NativeDomainPresentation presentation;

    NativeImagePreview(NativeUi parent, String name, Runnable download) {
        super(parent.context);
        this.ui = parent;
        requestWindowFeature(Window.FEATURE_NO_TITLE);
        presentation = new NativeDomainPresentation(parent, getWindow().getDecorView());
        NativeUi ui = presentation.ui;
        content = new Content(ui, name, download, this::dismiss);
        modal = new NativeModalFrame(ui, NativeModalFrame.Profile.IMAGE, content, this::cancel);
        setContentView(modal);
        setCanceledOnTouchOutside(true);
        NativeModalFrame.prepare(this, ui, modal.profile);
        setOnKeyListener((dialog, code, event) -> { if (code != android.view.KeyEvent.KEYCODE_ESCAPE) return false; if (event.getAction() == android.view.KeyEvent.ACTION_DOWN) cancel(); return true; });
    }

    @Override public void show() {
        ui.dismissMenus();
        super.show();
        content.image.zoom("fit");
        NativeModalFrame.shown(this, content.close);
    }

    Consumer<Exception> completion() {
        WeakReference<NativeImagePreview> owner = new WeakReference<>(this);
        return error -> {
            NativeImagePreview current = owner.get();
            if (current != null && current.isShowing()) current.content.loaded(error);
        };
    }

    // 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
    @android.annotation.SuppressLint("ViewConstructor")
    static final class Content extends NativeSurface {
        final NativeZoomableImage image;
        final NativeUi.IconButton zoomOut, fit, zoomIn, close, download;
        final TextView status;
        final android.widget.Button retry;
        Runnable reload;
        final LinearLayout toolbar;
        private final NativeUi ui;
        private final NativeDomainPresentation chrome;
        private boolean loadFailed;
        Content(NativeUi parent, String name, Runnable save, Runnable dismiss) {
            super(parent, parent.elevated, parent.borderStrong, 14, 0, 0, 0, 0);
            NativeDomainPresentation owner = NativeDomainPresentation.find(parent);
            chrome = owner == null ? new NativeDomainPresentation(parent, this) : owner;
            NativeUi ui = chrome.ui; this.ui = ui;
            chrome.paint(this, next -> updateAppearance(ui.elevated, NativeDomainPresentation.color(next, "border"), chrome.corner(next, 14), 0));
            setOrientation(VERTICAL);
            setGravity(Gravity.CENTER_HORIZONTAL);
            setPadding(ui.dp(1), ui.dp(1), ui.dp(1), ui.dp(1));
            setContentDescription(ui.t("Preview {name}", "name", name));
            setOnClickListener(view -> dismiss.run());
            image = new NativeZoomableImage(ui);
            toolbar = ui.row();
            toolbar.setPadding(ui.dp(12), 0, ui.dp(12), 0); chrome.padding(toolbar, 9, 9);
            toolbar.setOnClickListener(view -> {});
            TextView title = chrome.label(name, "text.ui");
            title.setSingleLine(true);
            title.setEllipsize(android.text.TextUtils.TruncateAt.END);
            toolbar.addView(title, new LayoutParams(0, -2, 1));
            zoomOut = chrome.icon("minus", 18, ui.t("Zoom out"), () -> image.zoom("out"));
            fit = chrome.icon("fit", 18, ui.t("Fit image"), () -> image.zoom("fit"));
            zoomIn = chrome.icon("plus", 18, ui.t("Zoom in"), () -> image.zoom("in"));
            download = chrome.icon("download", 18, ui.t("Download {name}", "name", name), () -> { if (save != null) save.run(); });
            download.setEnabled(save != null);
            chrome.paint(download, next -> download.setImageTintList(android.content.res.ColorStateList.valueOf(
                    NativeDomainPresentation.color(next, "text"))));
            close = chrome.icon("close", 20, ui.t("Close preview"), dismiss);
            for (NativeUi.IconButton button : new NativeUi.IconButton[] {zoomOut, fit, zoomIn, download, close}) {
                LayoutParams params = new LayoutParams(ui.dp(32), ui.dp(32));
                params.setMarginStart(ui.dp(7));
                toolbar.addView(button, params);
            }
            image.changed = () -> {
                for (NativeUi.IconButton button : new NativeUi.IconButton[] {zoomOut, fit, zoomIn}) button.setEnabled(image.isReady());
            };
            image.setReady(false);
            addView(toolbar, new LayoutParams(-1, -2));
            status = chrome.secondary(ui.t("Loading file…"));
            chrome.textColor(status, next -> NativeDomainPresentation.color(next, loadFailed ? "error" : "muted"));
            status.setPadding(ui.dp(12), 0, ui.dp(12), 0); chrome.padding(status, 12, 16);
            status.setAccessibilityLiveRegion(ACCESSIBILITY_LIVE_REGION_POLITE);
            addView(status);
            retry = chrome.button(ui.t("Retry"), false, () -> { if (reload != null) { loading(); reload.run(); } });
            retry.setVisibility(GONE);
            addView(retry);
            image.setContentDescription(name);
            image.setOnClickListener(view -> {});
            image.setVisibility(GONE);
            addView(image, new LayoutParams(-1, -2));
        }

        void loaded(Exception error) {
            boolean success = error == null && image.getDrawable() != null; loadFailed = !success;
            image.setReady(success);
            image.setVisibility(success ? VISIBLE : GONE);
            status.setVisibility(success ? GONE : VISIBLE);
            retry.setVisibility(!success && reload != null ? VISIBLE : GONE);
            if (!success) { status.setText(ui.t(NativeImageFailure.message(error)));
                status.setTextColor(NativeDomainPresentation.color(chrome.snapshot(), "error")); }
            requestLayout();
        }

        void loading() {
            loadFailed = false; image.setReady(false);
            image.setVisibility(GONE); status.setVisibility(VISIBLE); retry.setVisibility(GONE);
            status.setText(ui.t("Loading file…")); status.setTextColor(NativeDomainPresentation.color(chrome.snapshot(), "muted"));
        }

    }
}
