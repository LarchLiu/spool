package com.cloudgeek.spool.android;

import android.content.res.ColorStateList;
import android.text.TextUtils;
import android.view.Gravity;
import android.view.View;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.util.function.Consumer;

// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeProjectPluginToolbar extends LinearLayout {
    private final NativeUi ui;
    private final TextView feature, project;
    private final View divider;
    private Boolean compact;
    Consumer<Boolean> onCompactChanged = value -> {};

    NativeProjectPluginToolbar(NativeUi ui, View navigation, String icon, String featureName, String projectName) {
        super(ui.context);
        this.ui = ui;
        setGravity(Gravity.CENTER_VERTICAL);
        setPadding(ui.dp(8), 0, ui.dp(8), 0);
        addView(navigation);
        ImageView mark = ui.decorativeIcon(icon, 19);
        mark.setImageTintList(ColorStateList.valueOf(ui.primary));
        LayoutParams markBounds = new LayoutParams(ui.dp(19), ui.dp(19));
        markBounds.setMarginStart(ui.dp(4)); markBounds.setMarginEnd(ui.dp(6));
        addView(mark, markBounds);

        LinearLayout title = ui.row();
        feature = ui.bold(featureName, 16);
        feature.setSingleLine(true);
        title.addView(feature, new LayoutParams(-2, -2));
        divider = new View(ui.context);
        divider.setBackgroundColor(ui.line);
        LayoutParams dividerBounds = new LayoutParams(ui.dp(1), ui.dp(16));
        dividerBounds.setMarginStart(ui.dp(10)); dividerBounds.setMarginEnd(ui.dp(10));
        title.addView(divider, dividerBounds);
        project = ui.text(projectName, 14, ui.muted);
        project.setSingleLine(true);
        project.setEllipsize(TextUtils.TruncateAt.END);
        title.addView(project, new LayoutParams(0, -2, 1));
        addView(title, new LayoutParams(0, -2, 1));
        NativeDomainPresentation.bindText(ui, feature, "text.heading.sm");
        NativeDomainPresentation.bindText(ui, project, "text.ui");
    }

    void setProjectName(String name) {
        if (!TextUtils.equals(project.getText(), name)) project.setText(name);
    }

    @Override protected void onMeasure(int widthSpec, int heightSpec) {
        boolean narrow = MeasureSpec.getSize(widthSpec) <= ui.dp(720);
        if (compact == null || compact != narrow) {
            compact = narrow;
            feature.setVisibility(narrow ? GONE : VISIBLE);
            divider.setVisibility(narrow ? GONE : VISIBLE);
            NativeDomainPresentation domain = NativeDomainPresentation.find(ui);
            if (domain == null) ui.typography(project, 14, narrow ? ui.text : ui.muted, narrow ? 650 : 400);
            else domain.textColor(project, narrow ? "text" : "muted");
            onCompactChanged.accept(narrow);
        }
        super.onMeasure(widthSpec, heightSpec);
    }
}
