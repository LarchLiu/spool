package com.cloudgeek.spool.android;

import android.text.InputFilter;
import android.text.InputType;
import android.view.Gravity;
import android.view.View;
import android.widget.Button;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.Space;
import android.widget.TextView;

/** LoginStory + login-panel, using the Web mobile dimensions and shared form controls. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeLogin extends FrameLayout {
    final EditText username, password;
    final TextView error;
    final Button submit;
    final LinearLayout story, brand, panel, form;
    final TextView headline, eyebrow, heading, description, usernameLabel, passwordLabel, help;
    final NativeUi.IconButton preferences;

    final NativeDomainPresentation presentation;

    NativeLogin(NativeUi parent, String errorText, boolean busy, Runnable login, Runnable settings) {
        super(parent.context);
        presentation = new NativeDomainPresentation(parent, this);
        NativeUi ui = presentation.ui;
        setBackgroundColor(ui.surface);
        ScrollView scroll = NativeDomainPresentation.scroll(ui);
        scroll.setFillViewport(true);
        scroll.setVerticalScrollBarEnabled(false);
        LinearLayout page = ui.column();
        story = ui.padded(28, 25);
        story.setBackground(ui.storyBackground());
        brand = ui.row();
        brand.addView(ui.logo(32));
        TextView word = ui.bold("Spool", 16);
        ui.typography(word, 16, ui.text, 750);
        word.setLetterSpacing(-.5f / 16);
        LinearLayout.LayoutParams wordParams = new LinearLayout.LayoutParams(-2, -2);
        wordParams.setMarginStart(ui.dp(10));
        brand.addView(word, wordParams);
        story.addView(brand);
        // Space 的自然高度为零；普通 View 在 AT_MOST 测量时会占满视口，挤出登录表单。
        story.addView(new Space(ui.context), new LinearLayout.LayoutParams(1, 0, 1));
        TextView title = NativeDomainPresentation.heading(ui, ui.t("Ideas, brought to life."), "text.title", 36);
        this.headline = title;

        LinearLayout.LayoutParams headline = new LinearLayout.LayoutParams(-1, -2);
        headline.topMargin = ui.dp(25);
        headline.bottomMargin = ui.dp(10);
        story.addView(title, headline);
        presentation.margins(title, 25, 10);
        story.setMinimumHeight(ui.dp(270));
        page.addView(story, new LinearLayout.LayoutParams(-1, -2));
        panel = ui.padded(28, 35);
        panel.setPadding(ui.dp(28), ui.dp(35), ui.dp(28), ui.dp(50)); NativeDomainPresentation.bindPadding(ui, panel, 35, 50);
        form = new LinearLayout(ui.context) {
            @Override protected void onMeasure(int widthSpec, int heightSpec) {
                super.onMeasure(MeasureSpec.makeMeasureSpec(Math.min(ui.dp(380), MeasureSpec.getSize(widthSpec)), MeasureSpec.EXACTLY), heightSpec);
            }
        };
        form.setOrientation(LinearLayout.VERTICAL);
        form.addView(NativeDomainPresentation.gap(ui, 8));
        eyebrow = ui.eyebrow(ui.t("Welcome back"), 9, .13f); presentation.text(eyebrow, "text.meta"); form.addView(eyebrow);
        form.addView(NativeDomainPresentation.gap(ui, 15));
        heading = NativeDomainPresentation.heading(ui, ui.t("Sign in to your workspace"), "text.heading.lg", 24);  form.addView(heading);
        form.addView(NativeDomainPresentation.gap(ui, 15));
        description = NativeDomainPresentation.label(ui, ui.t("Use the account created by your desktop administrator."), "text.secondary", 12, ui.muted); form.addView(description);
        form.addView(NativeDomainPresentation.gap(ui, 28));
        usernameLabel = NativeDomainPresentation.label(ui, ui.t("Username"), "text.label", 11, ui.muted); form.addView(usernameLabel);
        form.addView(NativeDomainPresentation.gap(ui, 8));
        username = NativeDomainPresentation.field(ui, "", false);
        username.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_VISIBLE_PASSWORD);
        username.setAutofillHints(View.AUTOFILL_HINT_USERNAME);
        username.setFilters(new InputFilter[] {new InputFilter.LengthFilter(64)});
        username.setContentDescription(ui.t("Username"));

        form.addView(username, new LinearLayout.LayoutParams(-1, -2));
        form.addView(NativeDomainPresentation.gap(ui, 20));
        passwordLabel = NativeDomainPresentation.label(ui, ui.t("Password"), "text.label", 11, ui.muted); form.addView(passwordLabel);
        form.addView(NativeDomainPresentation.gap(ui, 8));
        password = NativeDomainPresentation.field(ui, "", true);
        password.setAutofillHints(View.AUTOFILL_HINT_PASSWORD);
        password.setFilters(new InputFilter[] {new InputFilter.LengthFilter(72)});
        password.setContentDescription(ui.t("Password"));

        form.addView(password, new LinearLayout.LayoutParams(-1, -2));
        error = NativeDomainPresentation.label(ui, errorText, "text.ui", 12, ui.error);
        error.setPadding(ui.dp(14), ui.dp(11), ui.dp(14), ui.dp(11)); NativeDomainPresentation.bindPadding(ui, error, 11, 11);
        error.setBackground(ui.shape(ui.errorBg, 10, ui.errorBorder)); NativeDomainPresentation.bindBackground(ui, error, () -> ui.shape(ui.errorBg, NativeDomainPresentation.corner(ui, 10), ui.errorBorder));
        error.setVisibility(errorText.isEmpty() ? GONE : VISIBLE);
        form.addView(error);
        form.addView(NativeDomainPresentation.gap(ui, 28));
        submit = NativeDomainPresentation.button(ui, ui.t(busy ? "Signing in…" : "Enter workspace"), true, login);
        submit.setGravity(Gravity.START | Gravity.CENTER_VERTICAL);
        submit.setPadding(ui.dp(17), ui.dp(13), ui.dp(17), ui.dp(13)); NativeDomainPresentation.bindPadding(ui, submit, 13, 13);
        ui.setButtonIcon(submit, "send", 17, true);
        submit.setEnabled(!busy);
        form.addView(submit, new LinearLayout.LayoutParams(-1, -2));
        form.addView(NativeDomainPresentation.gap(ui, 18));
        help = NativeDomainPresentation.label(ui, ui.t("Need an account? Contact your desktop administrator."), "text.meta", 10, ui.subtle); form.addView(help);
        // The final inline small element participates in its parent's 19px line box.
        form.addView(NativeDomainPresentation.gap(ui, 8));
        LinearLayout.LayoutParams formParams = new LinearLayout.LayoutParams(-1, -2);
        formParams.gravity = Gravity.CENTER_HORIZONTAL;
        panel.addView(form, formParams);
        page.addView(panel);
        scroll.addView(page);
        addView(scroll, new FrameLayout.LayoutParams(-1, -1));
        presentation.padding(story, 25, 25); presentation.padding(panel, 35, 50);
        presentation.padding(submit, 13, 13); presentation.padding(error, 11, 11);
        presentation.paint(this, next -> setBackgroundColor(next.palette.surface));
        presentation.paint(error, next -> error.setBackground(ui.shape(ui.errorBg, presentation.corner(next, 10), ui.errorBorder)));
        preferences = ui.icon("settings", 20, ui.t("Settings"), settings);
        FrameLayout.LayoutParams top = new FrameLayout.LayoutParams(ui.dp(32), ui.dp(32), Gravity.TOP | Gravity.END);
        top.topMargin = ui.dp(20);
        top.setMarginEnd(ui.dp(20));
        // 头部按钮使用固定几何尺寸；内容密度更新不能覆盖主页面的居中位置。
        addView(preferences, top);
    }
}
