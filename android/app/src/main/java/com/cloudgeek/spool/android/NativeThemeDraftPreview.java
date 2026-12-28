package com.cloudgeek.spool.android;

import android.view.View;
import android.widget.LinearLayout;
import android.widget.TextView;

/** 复用正式聊天组件的只读业务预览；每个变体仅拥有自己的内存运行时。 */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeThemeDraftPreview extends LinearLayout implements AutoCloseable {
    final NativeUi ui;
    final NativeAppearanceRuntime runtime;
    final NativeChatPresentation presentation;
    final NativeMessage user, assistant;
    final NativeUi.Composer composer;
    final TextView fallback;
    private final boolean dark;
    private final NativeUi parent;
    private NativeAppearanceSnapshot current;
    private NativeAppearancePreferences.Snapshot preferences;
    private boolean closed;

    NativeThemeDraftPreview(NativeUi parent, boolean dark, NativeAppearanceSnapshot current,
            NativeAppearancePreferences.Snapshot preferences) {
        super(parent.context);
        this.dark = dark;
        this.parent = parent;
        setOrientation(VERTICAL);
        ui = new NativeUi(parent.context, dark, parent.presentationLocale());
        // 只借用纯渲染服务，不继承账号、外层运行时、文件选择器或发送动作。
        ui.syntax = parent.syntax;
        ui.codeWorker = parent.codeWorker;
        ui.cjkFonts = parent.cjkFonts;
        NativeTypographyRuntime typography = new NativeTypographyRuntime();
        runtime = new NativeAppearanceRuntime(typography);
        ui.appearanceRuntime = runtime;
        preview(current, preferences);
        presentation = new NativeChatPresentation(this, ui, typography, runtime);
        setContentDescription(ui.t(dark ? "Dark variant" : "Light variant"));
        TextView title = ui.text(ui.t(dark ? "Dark variant" : "Light variant"), 15, ui.text);
        presentation.text(title, "text.heading.sm", false);
        addView(title);
        fallback = ui.text(ui.t("This variant is using a readable base because its overrides conflict."), 13, ui.muted);
        presentation.text(fallback, "text.secondary", false);
        addView(fallback);
        user = new NativeMessage(ui, ui.t("Example message"), true, "", 0, ui.chinese, ignored -> {});
        addSample(user);
        assistant = new NativeMessage(ui, assistantSource(), false, "", 0, ui.chinese, ignored -> {});
        addSample(assistant);
        composer = ui.new Composer(ui.t("Preview input"), () -> {}, () -> {}, () -> {}, () -> {});
        composer.input.setContentDescription(ui.t("Preview input"));
        composer.model.bind(ui.t("Preview action"), "code", ui.t("Model"));
        composer.permission.bind(ui.t("Preview action"), "shield-question", ui.t("Permissions"));
        addSample(composer);
        presentation.paint(this, next -> {
            if (next.paletteChanged || next.shapeChanged)
                setBackground(ui.shape(next.palette.surface, presentation.corner(10), next.palette.borderStrong));
            if (next.layoutChanged) {
                int padding = presentation.spacing(14);
                setPadding(padding, padding, padding, padding);
                for (View sample : new View[] {user, assistant, composer}) {
                    LinearLayout.LayoutParams params = (LinearLayout.LayoutParams) sample.getLayoutParams();
                    params.topMargin = presentation.spacing(16);
                    sample.setLayoutParams(params);
                }
            }
            fallback.setVisibility(next.themePalette.fallback ? VISIBLE : GONE);
        });
    }

    private void addSample(View sample) {
        addView(sample, new LinearLayout.LayoutParams(-1, -2));
    }

    void preview(NativeAppearanceSnapshot current, NativeAppearancePreferences.Snapshot preferences) {
        if (closed) return;
        this.current = current;
        this.preferences = preferences;
        String locale = parent.presentationLocale();
        boolean localeChanged = !ui.locale.equals(locale);
        // 仅更新本地 UI 的语言；不能 inherit 父级的运行时或业务服务。
        if (localeChanged && runtime.snapshot() != null) ui.refreshPresentation(runtime.snapshot(), locale);
        int width = getWidth() > 0 ? getWidth() : ui.dp(getResources().getConfiguration().screenWidthDp);
        runtime.refresh(dark ? "dark" : "light", new NativeTypographyPreferences.Snapshot(current.textSize, current.sequence),
                preferences, current.system, getResources().getConfiguration(), getResources().getDisplayMetrics(),
                width, locale);
        if (localeChanged && user != null) {
            user.bindSource(ui.t("Example message"));
            assistant.bindSource(assistantSource());
            setContentDescription(ui.t(dark ? "Dark variant" : "Light variant"));
            composer.input.bindHint(ui.t("Preview input"));
            composer.input.setContentDescription(ui.t("Preview input"));
            composer.model.bind(ui.t("Preview action"), "code", ui.t("Model"));
            composer.permission.bind(ui.t("Preview action"), "shield-question", ui.t("Permissions"));
        }
    }

    private String assistantSource() {
        return ui.t("A readable interface keeps your choices independent.")
                + "\n\n[" + ui.t("Read more") + "](#theme-editor-preview)"
                + "\n\n```js\nconst colors = { local: true };\n```";
    }

    @Override protected void onSizeChanged(int width, int height, int oldWidth, int oldHeight) {
        super.onSizeChanged(width, height, oldWidth, oldHeight);
        if (width != oldWidth && current != null) preview(current, preferences);
    }

    @Override public void close() {
        if (closed) return;
        closed = true;
        composer.commands.menu.dismiss();
        ui.dismissMenus();
        presentation.close();
    }
}
