package com.cloudgeek.spool.android;

import android.app.Dialog;
import android.graphics.Color;
import android.view.Window;
import android.view.ViewTreeObserver;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import java.util.function.BiConsumer;

/** Native app settings shell, also used for the separate server connection settings. */
final class NativeSettings extends Dialog {
    Content content;
    private NativeUi ui;
    NativeModalFrame modal;
    private ScrollView scroll;
    private Integer pendingScroll;
    private final String version;
    private final BiConsumer<String, String> change;
    private final Runnable close;
    private final boolean appearanceOnly;

    NativeSettings(NativeUi ui, String theme, String language, String version,
            BiConsumer<String, String> change, Runnable close) {
        this(ui, theme, language, version, change, close, true);
    }

    NativeSettings(NativeUi ui, String theme, String language, String version,
            BiConsumer<String, String> change, Runnable close, boolean appearanceOnly) {
        super(ui.context);
        this.appearanceOnly = appearanceOnly;
        this.version = version;
        this.change = change;
        this.close = close;
        requestWindowFeature(Window.FEATURE_NO_TITLE);
        bind(ui, theme, language, body -> {});
        setCanceledOnTouchOutside(true);
        setOnKeyListener((dialog, code, event) -> {
            if (code != android.view.KeyEvent.KEYCODE_ESCAPE) return false;
            if (event.getAction() == android.view.KeyEvent.ACTION_DOWN) cancel();
            return true;
        });
    }

    /** Rebuild themed content without removing/re-adding the dialog's window. */
    boolean matchesAppearance(NativeUi candidate) { return ui.dark == candidate.dark && ui.locale.equals(candidate.locale); }

    void bind(NativeUi ui, String theme, String language, java.util.function.Consumer<LinearLayout> additions) {
        if (this.ui != null) this.ui.dismissMenus();
        this.ui = ui;
        int top = scroll == null ? 0 : scrollPosition();
        content = new Content(ui, theme, language, version, change, close, appearanceOnly);
        content.setBackgroundColor(Color.TRANSPARENT);
        additions.accept(content.additions);
        scroll = new ScrollView(ui.context) {
            @Override protected void onMeasure(int widthSpec, int heightSpec) {
                int available = MeasureSpec.getSize(heightSpec);
                int maximum = getResources().getDisplayMetrics().heightPixels - ui.dp(40);
                super.onMeasure(widthSpec, MeasureSpec.makeMeasureSpec(available > 0 ? Math.min(available, maximum) : maximum, MeasureSpec.AT_MOST));
            }
        };
        scroll.setVerticalScrollBarEnabled(false);
        scroll.addView(content);
        modal = new NativeModalFrame(ui, NativeModalFrame.Profile.APPEARANCE, scroll, this::cancel);
        setContentView(modal);
        NativeModalFrame.prepare(this, ui, modal.profile);
        if (top > 0) restorePosition(top, null);
    }

    int scrollPosition() { return pendingScroll == null ? scroll.getScrollY() : pendingScroll; }

    void resetScroll() {
        pendingScroll = null;
        if (scroll != null) scroll.scrollTo(0, 0);
    }

    void restorePosition(int top, android.view.View focus) {
        pendingScroll = top;
        ScrollView current = scroll;
        current.getViewTreeObserver().addOnPreDrawListener(new ViewTreeObserver.OnPreDrawListener() {
            @Override public boolean onPreDraw() {
                current.getViewTreeObserver().removeOnPreDrawListener(this);
                if (scroll != current) return true;
                pendingScroll = null;
                if (focus != null) {
                    focus.setFocusableInTouchMode(true);
                    focus.requestFocus();
                }
                current.scrollTo(0, top);
                return true;
            }
        });
    }

    @Override public void show() {
        ui.dismissMenus();
        super.show();
        NativeModalFrame.shown(this, content.close);
    }

    @Override public void dismiss() {
        ui.dismissMenus();
        super.dismiss();
    }

    @Override public void cancel() { close.run(); }

    static final class Content extends LinearLayout {
        final LinearLayout heading, additions, versionInfo, versionRow, updates;
        final NativeAppearanceSection appearance;
        final NativeUi.IconButton close, repository;
        final TextView version, title;
        Content(NativeUi ui, String theme, String language, String currentVersion,
                BiConsumer<String, String> change, Runnable dismiss) {
            this(ui, theme, language, currentVersion, change, dismiss, true);
        }
        Content(NativeUi ui, String theme, String language, String currentVersion,
                BiConsumer<String, String> change, Runnable dismiss, boolean appearanceOnly) {
            super(ui.context);
            setOrientation(VERTICAL);
            setPadding(ui.dp(25), ui.dp(25), ui.dp(25), ui.dp(25));
            setBackground(ui.shape(ui.elevated, 18, ui.borderStrong));
            heading = ui.row();
            title = ui.bold(ui.t("Settings"), 18);
            ui.fixedLineHeight(title, 7f / 6);
            heading.addView(title, new LayoutParams(0, -2, 1));
            close = ui.icon("close", 19, ui.t("Close settings"), dismiss);
            LayoutParams icon = new LayoutParams(ui.dp(32), ui.dp(32));
            icon.setMarginStart(ui.dp(12));
            heading.addView(close, icon);
            addView(heading);
            addView(ui.space(24));
            appearance = appearanceOnly ? new NativeAppearanceSection(ui, theme, language, change) : null;
            if (appearance != null) addView(appearance, new LayoutParams(-1, -2));
            additions = ui.column();
            addView(additions, new LayoutParams(-1, -2));
            version = ui.text(ui.t("Current version: {version}", "version", currentVersion), 11, ui.muted);
            version.setMaxLines(1);
            ui.fixedLineHeight(version, 1.8f);
            versionInfo = ui.row();
            repository = ui.icon("github", 16, ui.t("Open GitHub repository"), () -> {});
            LayoutParams repositoryParams = new LayoutParams(ui.dp(32), ui.dp(32));
            repositoryParams.setMarginEnd(ui.dp(4));
            versionInfo.addView(repository, repositoryParams);
            versionInfo.addView(version, new LayoutParams(-2, -2));
            versionRow = new LinearLayout(ui.context) {
                @Override protected void onMeasure(int widthSpec, int heightSpec) {
                    int natural = MeasureSpec.makeMeasureSpec(0, MeasureSpec.UNSPECIFIED);
                    versionInfo.measure(natural, natural);
                    int required = versionInfo.getMeasuredWidth() + ui.dp(12);
                    if (getChildCount() > 1) {
                        getChildAt(1).measure(natural, natural);
                        required += getChildAt(1).getMeasuredWidth();
                    }
                    boolean stacked = MeasureSpec.getMode(widthSpec) != MeasureSpec.UNSPECIFIED
                            && required > MeasureSpec.getSize(widthSpec);
                    setOrientation(stacked ? VERTICAL : HORIZONTAL);
                    LayoutParams infoParams = (LayoutParams) versionInfo.getLayoutParams();
                    infoParams.width = stacked ? -1 : 0; infoParams.weight = stacked ? 0 : 1;
                    super.onMeasure(widthSpec, heightSpec);
                }
            };
            versionRow.setGravity(android.view.Gravity.CENTER_VERTICAL);
            versionRow.addView(versionInfo, new LayoutParams(0, -2, 1));
            LayoutParams versionParams = new LayoutParams(-1, -2);
            versionParams.topMargin = ui.dp(22);
            if (appearanceOnly) addView(versionRow, versionParams);
            updates = ui.column();
            if (appearanceOnly) addView(updates, new LayoutParams(-1, -2));
        }

        void setUpdateView(NativeUpdateView view) {
            while (versionRow.getChildCount() > 1) versionRow.removeViewAt(1);
            updates.removeAllViews();
            LayoutParams buttons = new LayoutParams(-2, -2);
            buttons.gravity = android.view.Gravity.END;
            versionRow.addView(view.buttons, buttons);
            updates.addView(view, new LayoutParams(-1, -2));
        }
    }
}
