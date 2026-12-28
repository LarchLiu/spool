package com.cloudgeek.spool.android;

import android.text.TextUtils;
import android.view.Gravity;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.TextView;

/** FileSidebarHeader's native title/search/actions, with one CSS flex remainder. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeFileHeader extends LinearLayout {
    final LinearLayout title;
    final NativeSearchField searchField;
    final EditText search;
    final NativeUi.IconButton searchToggle, refresh, info, workspaceToggle;
    final NativeUi.IconButton web;
    final NativeSessionWorkspace workspaceInfo;
    private final NativeUi ui;
    private final NativeNavigationPresentation presentation;
    private final TextView project;
    private final String name;
    NativePopover workspaceMenu;
    private NativeFileModel state;
    java.util.function.Consumer<String> selectWorkspace;
    Runnable openWeb = () -> {};

    NativeFileHeader(NativeUi ui, String name, Runnable toggle, Runnable reload, Runnable close) {
        super(ui.context);
        this.ui = ui;
        this.name = name;
        presentation = new NativeNavigationPresentation(ui);
        setMinimumHeight(ui.dp(49));
        setOrientation(HORIZONTAL); setGravity(Gravity.CENTER_VERTICAL);
        // The browser owns the 1px left border; accumulate it with the 14px inset.
        setPadding(ui.dp(1 + 14) - ui.dp(1), 0, ui.dp(14), 0); NativeDomainPresentation.bindPadding(ui, this, 0, 0);
        setBackgroundColor(ui.sidebar); setClipChildren(false);
        presentation.paint(this, next -> setBackgroundColor(next.palette.sidebar));
        title = new LinearLayout(ui.context) {
            @Override protected void onMeasure(int widthSpec, int heightSpec) {
                measureTitle(widthSpec);
                super.onMeasure(widthSpec, heightSpec);
            }
        };
        title.setOrientation(HORIZONTAL); title.setGravity(Gravity.CENTER_VERTICAL);
        title.addView(ui.decorativeIcon("folder-open", 16));
        project = ui.bold(name.isEmpty() ? ui.t("Files") : name, 12);
        presentation.text(project, "text.label"); project.setSingleLine(true); project.setEllipsize(TextUtils.TruncateAt.END);
        LayoutParams projectParams = new LayoutParams(-2, -2); projectParams.setMarginStart(ui.dp(8)); title.addView(project, projectParams);
        workspaceToggle = ui.icon("chevron-down", 18, ui.t("Switch directory"), this::showWorkspaces);
        workspaceToggle.setVisibility(GONE); workspaceToggle.setMinimumWidth(0); workspaceToggle.setMinimumHeight(0);
        workspaceToggle.setPadding(ui.dp(5), ui.dp(5), ui.dp(5), ui.dp(5)); NativeDomainPresentation.bindPadding(ui, workspaceToggle, 5, 5);
        workspaceToggle.setImageTintList(android.content.res.ColorStateList.valueOf(ui.text));
        LayoutParams workspaceParams = new LayoutParams(ui.dp(28), ui.dp(28)); workspaceParams.setMarginStart(ui.dp(8)); title.addView(workspaceToggle, workspaceParams);
        workspaceInfo = new NativeSessionWorkspace(ui);
        info = ui.icon("info", 14, ui.t("Session directory"), this::showWorkspace);
        info.setMinimumWidth(0); info.setMinimumHeight(0); info.setVisibility(GONE);
        info.setPadding(ui.dp(4), ui.dp(5), ui.dp(4), ui.dp(5)); NativeDomainPresentation.bindPadding(ui, info, 5, 5);
        LayoutParams infoParams = new LayoutParams(ui.dp(22), ui.dp(24)); infoParams.setMarginStart(ui.dp(8)); title.addView(info, infoParams);
        LayoutParams titleParams = new LayoutParams(0, -2, 1); titleParams.setMarginEnd(ui.dp(8)); addView(title, titleParams);
        searchField = new NativeSearchField(ui, ui.t("Search files"), ui.t("Clear file search")); search = searchField.input;
        presentation.text(search, "text.ui");
        LayoutParams searchParams = new LayoutParams(0, ui.dp(32)); searchParams.setMarginEnd(ui.dp(8)); addView(searchField, searchParams);
        presentation.paint(searchField, next -> {
            NativeTypography.TextStyle style = NativeTypography.resolve("text.ui", next.textSize, true, null);
            float size = android.util.TypedValue.applyDimension(android.util.TypedValue.COMPLEX_UNIT_SP, style.fontSizeSp, getResources().getDisplayMetrics());
            int height = Math.max(ui.dp(32), (int) Math.ceil(size * style.lineHeight) + ui.dp(2));
            if (searchParams.height != height) { searchParams.height = height; searchField.setLayoutParams(searchParams); }
        });
        presentation.padding(this, 8, 8);
        web = ui.icon("globe", 18, ui.t("Web panel"), () -> openWeb.run());
        LayoutParams webParams = new LayoutParams(ui.dp(32), ui.dp(32)); webParams.setMarginEnd(ui.dp(2)); addView(web, webParams);
        searchToggle = ui.icon("search", 18, ui.t("Search files"), toggle); addView(searchToggle);
        refresh = ui.icon("refresh", 18, ui.t("Refresh files"), reload);
        LayoutParams action = new LayoutParams(ui.dp(32), ui.dp(32)); action.setMarginStart(ui.dp(2)); addView(refresh, action);
        LayoutParams collapse = new LayoutParams(ui.dp(32), ui.dp(32)); collapse.setMarginStart(ui.dp(4) - ui.dp(2));
        addView(ui.icon("files-close", 18, ui.t("Collapse file sidebar"), close), collapse);
    }

    private void showWorkspace() { workspaceInfo.popover.show(info, false); }

    private void showWorkspaces() {
        if (state == null || state.workspaces.length() < 2) return;
        if (workspaceMenu != null && workspaceMenu.isShowing()) { workspaceMenu.dismiss(); return; }
        workspaceMenu = new NativePopover(ui, 300, 10, 5);
        NativeNavigationPresentation menuPresentation = new NativeNavigationPresentation(workspaceMenu.ui);
        menuPresentation.padding(workspaceMenu.content, 5, 5);
        int selected = 0;
        for (int i = 0; i < state.workspaces.length(); i++) {
            org.json.JSONObject option = state.workspaces.optJSONObject(i);
            if (option == null) continue;
            String path = option.optString("path"), kind = option.optString("kind");
            boolean current = state.workspace != null && state.workspace.optString("path").equals(path);
            if (current) selected = i;
            NativeUi menuUi = workspaceMenu.ui;
            String branch = option.optString("branch", option.optString("commit"));
            String label = NativeLocalPresentation.compose(menuUi, NativeFileModel.directoryName(path), " · ",
                    menuUi.t(kind.equals("main") ? "Main checkout" : kind.equals("worktree") ? "Worktree" : "Directory"),
                    branch.isEmpty() ? "" : " · ", branch);
            LinearLayout row = workspaceMenu.selectOption(label, path, current, () -> {
                workspaceMenu.dismiss();
                if (option.optBoolean("available") && selectWorkspace != null) selectWorkspace.accept(path);
            });
            LinearLayout copy = (LinearLayout) row.getChildAt(0);
            menuPresentation.text((TextView) copy.getChildAt(0), "text.ui");
            menuPresentation.text((TextView) copy.getChildAt(1), "text.meta");
            menuPresentation.padding(row, 8, 8);
            if (!option.optBoolean("available")) { row.setEnabled(false); row.setAlpha(.45f); }
        }
        workspaceMenu.showSelect(workspaceToggle, selected, 300, 36, 5);
    }

    void dismiss() { workspaceInfo.popover.dismiss(); if (workspaceMenu != null) workspaceMenu.dismiss(); }

    private void measureTitle(int widthSpec) {
        project.setMaxWidth(Math.max(0, MeasureSpec.getSize(widthSpec) - ui.dp(16 + 8 + (info.getVisibility() == GONE ? 0 : 8 + 22) + (workspaceToggle.getVisibility() == GONE ? 0 : 8 + 28))));
    }

    void workspace(NativeFileModel state) {
        this.state = state;
        String path = state.workspace == null ? "" : state.workspace.optString("path");
        project.setText(path.isEmpty() ? name.isEmpty() ? ui.t("Files") : name : NativeFileModel.directoryName(path));
        project.setContentDescription(path.isEmpty() ? project.getText() : path);
        workspaceToggle.setVisibility(state.workspace != null && state.workspaces.length() > 1 ? VISIBLE : GONE);
        info.setVisibility(state.chat.isEmpty() ? GONE : VISIBLE);
        workspaceInfo.bind(state.workspace, state.workspaceError);
    }

    @Override protected void onMeasure(int widthSpec, int heightSpec) {
        if (searchField.getVisibility() != GONE) {
            LayoutParams flexible = (LayoutParams) searchField.getLayoutParams();
            // Round total fixed CSS length once, not each independent flex term.
            flexible.width = Math.max(0, MeasureSpec.getSize(widthSpec) - ui.dp(14 * 2 + 8 + 32 * 4 + 2 * 3));
        }
        super.onMeasure(widthSpec, heightSpec);
    }
}
