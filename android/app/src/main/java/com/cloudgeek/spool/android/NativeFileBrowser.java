package com.cloudgeek.spool.android;

import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.drawable.Drawable;
import android.text.Editable;
import android.text.TextWatcher;
import android.view.Gravity;
import android.view.GestureDetector;
import android.view.KeyEvent;
import android.view.MotionEvent;
import android.view.View;
import android.view.ViewGroup;
import android.widget.BaseAdapter;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.ListView;
import android.widget.TextView;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Set;
import java.util.function.Consumer;
import org.json.JSONObject;

/** Web mobile ProjectFiles: lazy directory tree, loaded-entry search and inline resizable preview. */
// 依赖 NativeUi、文件状态与业务读写回调，仅程序化构造，不支持 XML 布局加载。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeFileBrowser extends LinearLayout {
    interface Completion { void done(JSONObject value, Exception error); }
    interface Read { void read(String relativeAPIPath, Completion completion); }
    interface Write { void write(String relativeAPIPath, JSONObject body, Completion completion); }
    final NativeFileModel state;
    final NativeFileHeader header;
    final LinearLayout treePane, notices;
    final NativeFileSplit split;
    final ListView list;
    final TextView empty;
    final NativeSpinner loading;
    final EditText search;
    final NativeSearchField searchField;
    final NativeUi.IconButton searchToggle;
    final NativeFilePreview preview;
    final NativePanelTabs panelTabs;
    final NativeGitPanel gitPanel;
    final NativeWebPanel webPanel;
    private final View headerBorder;
    java.util.function.BooleanSupplier canUpload = () -> false;
    Consumer<String> upload = directory -> {};
    Runnable uploadScopeChanged = () -> {};
    boolean uploadBusy;
    private NativePopover uploadMenu;
    private boolean uploadLongPressed, uploadMenuAllowed;
    private String uploadMessage = "";
    private boolean uploadFailed;
    private final NativeUi ui;
    private final NativeNavigationPresentation presentation;
    private final Read read;
    private final LinearLayout title;
    private final FrameLayout treeSection;
    private final Paint borderPaint = new Paint();
    private final Set<String> pending = new LinkedHashSet<>();
    private List<NativeFileModel.Row> rows = new ArrayList<>();
    private boolean active = true, syncingSearch, started, workspacePending, running;
    private int workspaceRequest, directoryRequest;
    private final Runnable workspacePoll = this::refreshWorkspace;
    private String revealing = "";
    private final BaseAdapter adapter = new BaseAdapter() {
        @Override public int getCount() { return rows.size(); }
        @Override public Object getItem(int position) { return rows.get(position); }
        @Override public long getItemId(int position) { return position; }
        @Override public View getView(int position, View reusable, ViewGroup parent) {
            Row row = reusable instanceof Row ? (Row) reusable : new Row();
            row.bind(rows.get(position), position); return row;
        }
    };

    NativeFileBrowser(NativeUi ui, String name, NativeFileModel state, NativeImages images, Read read,
            Consumer<JSONObject> download, Consumer<String> external, Runnable close, java.util.function.DoubleConsumer resize) {
        this(ui, name, state, images, null, read, download, external, close, resize);
    }

    final NativeDomainPresentation shellPresentation;

    NativeFileBrowser(NativeUi sourceUi, String name, NativeFileModel state, NativeImages images, NativePdfPreview.Factory pdfFactory, Read read,
            Consumer<JSONObject> download, Consumer<String> external, Runnable close, java.util.function.DoubleConsumer resize) {
        super(sourceUi.context);
        shellPresentation = new NativeDomainPresentation(sourceUi, this);
        NativeUi ui = shellPresentation.ui;
        this.ui = ui; this.state = state; this.read = read; presentation = new NativeNavigationPresentation(ui);
        shellPresentation.surface(this, "elevated", 0, false);
        setOrientation(VERTICAL); setBackgroundColor(ui.elevated); setWillNotDraw(false);
        setPadding(ui.dp(1), 0, 0, 0);
        setContentDescription(ui.t("Project files"));
        header = new NativeFileHeader(ui, name, () -> toggleSearch(!state.searchOpen), this::reload, close);
        header.selectWorkspace = this::selectWorkspace;
        header.openWeb = this::showWeb;
        title = header.title; searchField = header.searchField; search = header.search; searchToggle = header.searchToggle;
        addView(header, new LayoutParams(-1, -2));
        headerBorder = ui.divider(); addView(headerBorder, new LayoutParams(-1, ui.dp(50) - ui.dp(49)));
        panelTabs = new NativePanelTabs(ui, ui.t("Project panels"));
        panelTabs.add("project", ui.t("Project panel"), "file-list", () -> selectPanel(false));
        panelTabs.add("git", ui.t("Git panel"), "git-branch", () -> selectPanel(true));
        addView(panelTabs);
        treePane = ui.column(); treePane.setPadding(0, ui.dp(58) - ui.dp(50), 0, 0); presentation.padding(treePane, state.project.isEmpty() ? 0 : 8, 0);
        treeSection = new FrameLayout(ui.context);
        list = new ListView(ui.context); list.setDivider(null); list.setDividerHeight(0); list.setVerticalScrollBarEnabled(false);
        list.setSelector(new android.graphics.drawable.ColorDrawable(0)); list.setCacheColorHint(0); list.setPadding(ui.dp(14), 0, ui.dp(14), 0); NativeDomainPresentation.bindPadding(ui, list, 0, 0); list.setClipToPadding(false);
        list.setContentDescription(ui.t("Project file tree")); list.setAdapter(adapter);
        list.setOnItemClickListener((parent, view, position, id) -> activate(position));
        list.setOnItemLongClickListener((parent, view, position, id) -> {
            if (position < 0 || position >= rows.size()) return false;
            NativeFileModel.Entry entry = rows.get(position).entry;
            return uploadLongPressed = showUploadMenu(view, entry.directory ? entry.path : parentDirectory(entry.path));
        });
        GestureDetector longPress = new GestureDetector(ui.context, new GestureDetector.SimpleOnGestureListener() {
            @Override public boolean onDown(MotionEvent event) { return true; }
            @Override public void onLongPress(MotionEvent event) {
                if (uploadLongPressed) return;
                // Horizontal padding alongside a row belongs to that row's directory.
                int position = list.pointToPosition(list.getWidth() / 2, (int) event.getY());
                NativeFileModel.Entry entry = position < 0 || position >= rows.size() ? null : rows.get(position).entry;
                View anchor = entry == null ? list : list.getChildAt(position - list.getFirstVisiblePosition());
                uploadLongPressed = showUploadMenu(anchor, entry == null ? "." : entry.directory ? entry.path : parentDirectory(entry.path));
                if (uploadLongPressed) {
                    // Retire ListView's own tap/long-press handling, so releasing
                    // this gesture cannot expand a folder or open a preview.
                    MotionEvent cancel = MotionEvent.obtain(event); cancel.setAction(MotionEvent.ACTION_CANCEL);
                    list.onTouchEvent(cancel); cancel.recycle();
                    list.performHapticFeedback(android.view.HapticFeedbackConstants.LONG_PRESS);
                }
            }
        });
        bindUploadGesture(longPress);
        list.setOnKeyListener((view, code, event) -> key(code, event));
        list.setOnFocusChangeListener((view, focused) -> adapter.notifyDataSetChanged());
        treeSection.addView(list, new FrameLayout.LayoutParams(-1, -1));
        empty = NativeFilePreview.empty(ui, ui.t("This directory is empty.")); presentation.text(empty, "text.secondary"); presentation.padding(empty, 16, 16); treeSection.addView(empty, new FrameLayout.LayoutParams(-1, -2));
        empty.setOnLongClickListener(view -> showUploadMenu(view, "."));
        loading = new NativeSpinner(ui, 14, ui.t("Loading files…"));
        FrameLayout.LayoutParams progress = new FrameLayout.LayoutParams(ui.dp(14), ui.dp(14), Gravity.BOTTOM | Gravity.END); progress.setMarginEnd(ui.dp(12)); progress.bottomMargin = ui.dp(10);
        treeSection.addView(loading, progress); presentation.margins(loading, 0, 10);
        treePane.addView(treeSection, new LayoutParams(-1, 0, 1)); notices = ui.column(); treePane.addView(notices);
        split = new NativeFileSplit(ui, treePane, state.split, value -> { state.split = value; resize.accept(value); });
        addView(split, new LayoutParams(-1, 0, 1));
        preview = new NativeFilePreview(ui, state.project, state.chat, images, pdfFactory, this::select,
                address -> {
                    if (!active) return;
                    String url = NativeWebSession.webURL(address);
                    if (url == null) external.accept(address); else openWeb(url);
                }, file -> { if (active) download.accept(file); }, this::clearPreview);
        preview.reload = () -> { if (state.target != null) { preview.refreshDocuments(); select(state.target); } };
        preview.officeReader = (address, completion) -> {
            int epoch = state.epoch;
            if (active) read.read(address, (value, error) -> { if (active && epoch == state.epoch) completion.done(value,error); });
        };
        gitPanel = new NativeGitPanel(ui, state, read, resize); addView(gitPanel, new LayoutParams(-1, 0, 1));
        webPanel = new NativeWebPanel(ui, state, address -> { if (active) external.accept(address); }, () -> selectPanel(state.gitPanel), close);
        addView(webPanel, new LayoutParams(-1, 0, 1));
        boolean restoreWeb = state.webPanel;
        selectPanel(state.gitPanel);
        if (restoreWeb) showWeb();
        search.addTextChangedListener(new TextWatcher() {
            public void beforeTextChanged(CharSequence value, int start, int count, int after) {}
            public void onTextChanged(CharSequence value, int start, int before, int count) { if (!syncingSearch) { state.search(value.toString()); renderTree(); loadExpanded(); } }
            public void afterTextChanged(Editable value) {}
        });
        search.setOnKeyListener((view, key, event) -> {
            if (key == KeyEvent.KEYCODE_ESCAPE && event.getAction() == KeyEvent.ACTION_DOWN) { toggleSearch(false); return true; }
            return false;
        });
        bindSearch(); renderTree(); bindPreview();
        if (state.project.isEmpty()) {
            panelTabs.setVisibility(GONE); gitPanel.setVisibility(GONE);
            searchToggle.setVisibility(GONE); header.refresh.setVisibility(GONE);
            treePane.setPadding(0, 0, 0, 0);
            empty.setText(ui.t("Choose a project to browse its files."));
        }
    }

    // 仅补充留白处长按，普通点击仍由 ListView 处理；行与空目录另有原生／读屏长按上传操作。
    @android.annotation.SuppressLint("ClickableViewAccessibility")
    private void bindUploadGesture(GestureDetector longPress) {
        list.setOnTouchListener((view, event) -> {
            if (event.getActionMasked() == MotionEvent.ACTION_DOWN) uploadLongPressed = false;
            longPress.onTouchEvent(event);
            boolean consumed = uploadLongPressed;
            if (event.getActionMasked() == MotionEvent.ACTION_UP || event.getActionMasked() == MotionEvent.ACTION_CANCEL) uploadLongPressed = false;
            return consumed;
        });
    }

    void start() {
        active = true; running = true; webPanel.activate(state.webPanel);
        if (state.webPanel || state.project.isEmpty() || started) return;
        started = true;
        if (!state.chat.isEmpty()) refreshWorkspace();
        else { loadDirectory("."); loadExpanded(); }
        gitPanel.activate(state.gitPanel && !state.webPanel);
        if (state.target != null && !state.gitPanel && !state.webPanel) select(state.target);
    }
    void resume() { if (!active) { started = false; start(); } else refreshWorkspace(); }
    void deactivate() {
        active = false; running = false; state.epoch++; state.fileRequest++;
        webPanel.activate(false);
        gitPanel.activate(false);
        preview.releaseDocuments();
        workspaceRequest++; workspacePending = false; removeCallbacks(workspacePoll);
        header.dismiss();
        dismissUploadMenu();
        state.requested.removeAll(pending); pending.clear();
        hideKeyboard();
    }
    void toggleSearch(boolean open) {
        if (open) state.beginSearch(); else state.closeSearch();
        syncingSearch = true; search.setText(""); syncingSearch = false;
        bindSearch(); renderTree();
        if (open) {
            search.requestFocus();
            ((android.view.inputmethod.InputMethodManager) ui.context.getSystemService(android.content.Context.INPUT_METHOD_SERVICE)).showSoftInput(search, android.view.inputmethod.InputMethodManager.SHOW_IMPLICIT);
        } else { hideKeyboard(); searchToggle.requestFocus(); }
    }
    private void hideKeyboard() { ((android.view.inputmethod.InputMethodManager) ui.context.getSystemService(android.content.Context.INPUT_METHOD_SERVICE)).hideSoftInputFromWindow(search.getWindowToken(), 0); }
    private void bindSearch() {
        boolean showSearch = state.searchOpen && !state.gitPanel;
        title.setVisibility(showSearch ? GONE : VISIBLE); searchField.setVisibility(showSearch ? VISIBLE : GONE); search.setVisibility(showSearch ? VISIBLE : GONE);
        searchToggle.setKind(state.searchOpen ? "close" : "search"); searchToggle.setContentDescription(state.searchOpen ? ui.t("Close file search") : ui.t("Search files"));
        if (!search.getText().toString().equals(state.query)) { syncingSearch = true; search.setText(state.query); syncingSearch = false; }
    }

    void reload() {
        if (!active) return;
        if (state.gitPanel) { gitPanel.reload(); return; }
        state.resetDirectories();
        directoryRequest++; pending.clear(); revealing = "";
        refreshWorkspace(); loadDirectory(".");
        renderTree();
    }

    void refreshWorkspace() {
        if (!active || state.webPanel || state.chat.isEmpty() || workspacePending) return;
        removeCallbacks(workspacePoll);
        workspacePending = true;
        int request = ++workspaceRequest;
        read.read(state.apiBase() + "/workspace", (value, error) -> {
            if (!active || request != workspaceRequest) return;
            workspacePending = false;
            if (error == null && (value == null || value.optString("path").isEmpty())) error = new java.io.IOException(ui.t("Session directory is unavailable"));
            JSONObject previous = state.workspace;
            boolean wasReady = state.ready();
            String oldPath = previous == null ? "" : previous.optString("path");
            if (error == null) state.receiveWorkspace(value); else state.workspace = null;
            String newPath = state.workspace == null ? "" : state.workspace.optString("path");
            state.workspaceError = error == null ? "" : error.getMessage() == null ? ui.t("Request failed") : error.getMessage();
            if (!oldPath.equals(newPath) || wasReady != state.ready()) {
                header.dismiss();
                dismissUploadMenu(); uploadScopeChanged.run(); uploadMessage = "";
                NativeFileTarget target = previous == null || oldPath.equals(newPath) ? state.target : null;
                state.clearScope(); pending.clear(); revealing = "";
                gitPanel.scopeChanged();
                bindSearch();
                // Restore the file for the same scope without switching away from Web.
                if (target != null) loadPreview(target);
                else bindPreview();
            }
            if (state.ready() && !state.gitPanel && !state.webPanel) {
                loadDirectory("."); loadExpanded();
                if (state.file != null && !state.file.optBoolean("external")) reveal(state.file.optString("path"));
            }
            if (state.gitPanel && !state.webPanel) gitPanel.reload(true);
            renderTree();
            if (!state.webPanel) postDelayed(workspacePoll, 10_000);
        });
    }
    void selectWorkspace(String path) {
        if (!active || state.workspace != null && path.equals(state.workspace.optString("path")) || !state.selectWorkspace(path)) return;
        dismissUploadMenu(); uploadScopeChanged.run(); uploadMessage = "";
        state.clearScope(); pending.clear(); revealing = "";
        gitPanel.scopeChanged();
        header.dismiss(); bindSearch(); bindPreview(); renderTree();
        loadDirectory(".");
    }
    private void loadExpanded() { for (String path : new ArrayList<>(state.expanded)) loadDirectory(path); }
    void loadDirectory(String input) {
        String path = NativeFileModel.key(input);
        if (!active || !state.ready() || state.requested.contains(path)) return;
        state.requested.add(path); pending.add(path); renderTree();
        int epoch = state.epoch, generation = directoryRequest;
        read.read(state.directoryPath(path), (value, error) -> {
            if (!active || epoch != state.epoch || generation != directoryRequest) return;
            pending.remove(path);
            if (error != null) state.error = error.getMessage() == null ? ui.t("Request failed") : error.getMessage();
            else state.accept(path, value);
            renderTree();
            if (!revealing.isEmpty()) reveal(revealing);
            loadExpanded();
        });
    }

    void select(NativeFileTarget target) {
        if (!active) return;
        if (state.gitPanel || state.webPanel) selectPanel(false);
        loadPreview(target);
    }

    private void loadPreview(NativeFileTarget target) {
        if (state.target == null || !state.target.path.equals(target.path)) { preview.releaseDocuments(); state.file = null; state.loadedTarget = null; }
        state.target = target; state.selected = target.path; state.fileError = ""; revealing = "";
        int request = ++state.fileRequest, epoch = state.epoch;
        bindPreview(); renderTree();
        read.read(state.filePath(target.path, ""), (value, error) -> {
            if (!active || epoch != state.epoch || request != state.fileRequest) return;
            if (error != null) { state.file = null; state.fileError = error.getMessage() == null ? ui.t("Request failed") : error.getMessage(); }
            else {
                state.file = value; state.loadedTarget = target;
                if (!value.optBoolean("external") && state.ready()) { loadDirectory("."); revealing = value.optString("path"); reveal(revealing); }
            }
            bindPreview(); renderTree();
        });
    }
    private void reveal(String path) {
        state.selected = path;
        Set<String> ancestors = new LinkedHashSet<>(); NativeFileModel.ancestors(path, ancestors);
        for (String directory : ancestors) {
            state.expanded.add(directory);
            if (!state.directories.containsKey(directory)) { loadDirectory(directory); return; }
        }
        revealing = "";
        state.focused = path;
        list.post(() -> { if (!active) return; for (int i = 0; i < rows.size(); i++) if (rows.get(i).entry.path.equals(path)) { list.smoothScrollToPosition(i); break; } });
    }
    private void clearPreview() { state.target = null; state.file = null; state.loadedTarget = null; state.selected = ""; state.fileError = ""; state.fileRequest++; revealing = ""; bindPreview(); renderTree(); }
    private void bindPreview() {
        if (state.target == null) { preview.releaseDocuments(); split.preview(null); return; }
        String imageScope = (state.workspace == null ? "" : state.workspace.optString("path")) + "\n" + state.epoch + ":" + state.fileRequest;
        preview.workspacePath = state.workspacePath();
        preview.bind(state.file, state.file == null ? state.target : state.loadedTarget, state.fileError, imageScope);
        if (split.preview != preview) split.preview(preview);
    }

    void selectPanel(boolean git) {
        dismissUploadMenu();
        boolean wasWeb = state.webPanel;
        state.webPanel = false;
        webPanel.activate(false);
        setContentDescription(ui.t("Project files"));
        header.setVisibility(VISIBLE); headerBorder.setVisibility(VISIBLE); webPanel.setVisibility(GONE);
        panelTabs.setVisibility(state.project.isEmpty() ? GONE : VISIBLE);
        state.gitPanel = git;
        header.refresh.setContentDescription(ui.t(git ? "Refresh Git information" : "Refresh files"));
        panelTabs.select(git ? "git" : "project"); split.setVisibility(git ? GONE : VISIBLE); gitPanel.setVisibility(git ? VISIBLE : GONE);
        searchToggle.setVisibility(git || state.project.isEmpty() ? GONE : VISIBLE); bindSearch();
        if (started) {
            gitPanel.activate(git);
            if (wasWeb && running) refreshWorkspace();
        }
        else if (running) start();
    }

    void showWeb() {
        dismissUploadMenu(); header.dismiss(); hideKeyboard();
        removeCallbacks(workspacePoll);
        state.webPanel = true;
        setContentDescription(ui.t("Web panel"));
        header.setVisibility(GONE); headerBorder.setVisibility(GONE); panelTabs.setVisibility(GONE);
        split.setVisibility(GONE); gitPanel.setVisibility(GONE); gitPanel.activate(false);
        webPanel.setVisibility(VISIBLE);
        webPanel.activate(active);
    }

    void openWeb(String url) {
        if (NativeWebSession.webURL(url) == null) return;
        showWeb(); start(); webPanel.navigate(url);
    }
    boolean webBack() { return active && state.webPanel && webPanel.back(); }

    private static String parentDirectory(String path) { int slash = path.lastIndexOf('/'); return slash < 0 ? "." : path.substring(0, slash); }
    private void dismissUploadMenu() { if (uploadMenu != null) { uploadMenu.dismiss(); uploadMenu = null; } }
    boolean showUploadMenu(View anchor, String directory) {
        if (!active || state.project.isEmpty() || state.gitPanel || !state.ready()) return false;
        dismissUploadMenu();
        String target = NativeFileModel.key(directory);
        int scope = state.scope;
        NativePopover menu = NativePopover.actions(ui);
        uploadMenu = menu;
        menu.content.setContentDescription(ui.t("Project file actions"));
        boolean allowed = canUpload.getAsBoolean(); uploadMenuAllowed = allowed;
        menu.actionOption(ui.t("Upload files"), "upload", false, allowed && !uploadBusy, () -> {
            dismissUploadMenu();
            if (active && scope == state.scope && !uploadBusy && canUpload.getAsBoolean()) upload.accept(target);
        });
        menu.showActions(anchor);
        return true;
    }
    void uploadPermissionsChanged() { if (uploadMenu != null && uploadMenuAllowed != canUpload.getAsBoolean()) dismissUploadMenu(); }
    void uploadStatus(String message, boolean failed) { uploadMessage = message; uploadFailed = failed; renderTree(); }
    void uploaded(String directory) {
        // Retire older listing callbacks so they cannot hide the newly saved file.
        directoryRequest++; state.requested.removeAll(pending); pending.clear();
        state.requested.remove(NativeFileModel.key(directory));
        if (!directory.equals(".")) { state.expanded.add(directory); NativeFileModel.ancestors(directory, state.expanded); }
        loadDirectory("."); loadDirectory(directory); loadExpanded(); renderTree();
    }

    private void activate(int position) {
        if (position < 0 || position >= rows.size()) return;
        NativeFileModel.Row row = rows.get(position); state.focused = row.entry.path;
        if (row.entry.directory) {
            if (!state.expanded.remove(row.entry.path)) { state.expanded.add(row.entry.path); loadDirectory(row.entry.path); }
            renderTree();
        } else select(new NativeFileTarget(row.entry.path, 0, 0));
    }
    private boolean key(int code, KeyEvent event) {
        if (event.getAction() != KeyEvent.ACTION_DOWN || rows.isEmpty()) return false;
        int position = 0;
        for (int i = 0; i < rows.size(); i++) if (rows.get(i).entry.path.equals(state.focused)) position = i;
        NativeFileModel.Row row = rows.get(position);
        if (code == KeyEvent.KEYCODE_DPAD_DOWN) position = Math.min(rows.size() - 1, position + 1);
        else if (code == KeyEvent.KEYCODE_DPAD_UP) position = Math.max(0, position - 1);
        else if (code == KeyEvent.KEYCODE_MOVE_HOME) position = 0;
        else if (code == KeyEvent.KEYCODE_MOVE_END) position = rows.size() - 1;
        else if (code == KeyEvent.KEYCODE_ENTER || code == KeyEvent.KEYCODE_SPACE) { activate(position); return true; }
        else if (code == KeyEvent.KEYCODE_DPAD_RIGHT && row.entry.directory) { if (!row.expanded) activate(position); else if (position + 1 < rows.size()) position++; }
        else if (code == KeyEvent.KEYCODE_DPAD_LEFT) {
            if (row.expanded) { activate(position); return true; }
            for (int i = position - 1; i >= 0; i--) if (rows.get(i).depth < row.depth) { position = i; break; }
        } else return false;
        state.focused = rows.get(position).entry.path; list.setSelection(position); adapter.notifyDataSetChanged(); return true;
    }

    void renderTree() {
        header.workspace(state);
        rows = state.rows();
        String candidate = state.focused;
        while (!candidate.isEmpty() && !containsRow(candidate)) {
            int slash = candidate.lastIndexOf('/');
            candidate = slash < 0 ? "" : candidate.substring(0, slash);
        }
        state.focused = candidate.isEmpty() && !rows.isEmpty() ? rows.get(0).entry.path : candidate;
        adapter.notifyDataSetChanged(); loading.setVisibility(pending.isEmpty() ? GONE : VISIBLE);
        empty.setVisibility(state.ready() && pending.isEmpty() && state.directories.values().stream().allMatch(List::isEmpty) && state.error.isEmpty() ? VISIBLE : GONE);
        notices.removeAllViews();
        if (!uploadMessage.isEmpty()) {
            boolean failed = uploadFailed;
            TextView status = notice(uploadMessage, next -> {
                WebPalette palette = next.palette;
                return failed ? palette.error : palette.muted;
            });
            status.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE); notices.addView(status);
        }
        if (!state.ready()) {
            String message = !state.workspaceError.isEmpty() ? state.workspaceError : state.workspace == null ? ui.t("Loading session directory…") : ui.t("Session directory is unavailable");
            TextView notice = notice(NativeLocalPresentation.compose(ui, message, state.workspaceError.isEmpty() ? "" : "  ", state.workspaceError.isEmpty() ? "" : ui.t("Retry")));
            if (!state.workspaceError.isEmpty()) { notice.setFocusable(true); notice.setOnClickListener(view -> reload()); }
            notices.addView(notice);
        }
        if (!state.error.isEmpty()) {
            TextView notice = notice(NativeLocalPresentation.compose(ui, state.error, "  ", ui.t("Retry"))); notice.setFocusable(true); notice.setOnClickListener(view -> reload()); notices.addView(notice);
        }
        if (state.truncated) notices.addView(notice(ui.t("Large directories show up to 2,000 entries.")));
    }

    private TextView notice(String message) { return notice(message, next -> next.palette.noticeText); }
    private TextView notice(String message, java.util.function.ToIntFunction<NativeAppearanceSnapshot> foreground) {
        TextView notice = NativeFilePreview.notice(ui, message);
        presentation.text(notice, "text.secondary"); presentation.textColor(notice, foreground);
        presentation.padding(notice, 9, 9);
        return notice;
    }

    private boolean containsRow(String path) {
        for (NativeFileModel.Row row : rows) if (row.entry.path.equals(path)) return true;
        return false;
    }

    private final class Row extends NativeTreeRow {
        NativeFileModel.Row data;
        Drawable icon;
        Row() { super(ui); setSingleLine(true); setGravity(Gravity.CENTER_VERTICAL); setMinimumHeight(ui.dp(30)); setLayoutParams(new android.widget.AbsListView.LayoutParams(-1, -2)); presentation.text(this, "text.ui"); }
        void bind(NativeFileModel.Row data, int position) {
            this.data = data;
            float height = 30 * getResources().getDisplayMetrics().density;
            // 保留 30dp 累积边缘和点击目标；角色行框需要更多空间时自然增高，不做树行密度缩放。
            int pixels = Math.round((position + 1) * height) - Math.round(position * height);
            setMinimumHeight(pixels);
            setText(data.entry.name);
            setPadding(ui.dp(32 + data.depth * 24), 0, ui.dp(10), 0); NativeDomainPresentation.bindPadding(ui, this, 0, 0);
            boolean selected = state.selected.equals(data.entry.path);
            setTreeState(selected);
            setContentDescription(data.entry.path + (data.entry.directory ? "/" : ""));
            icon = NativeIcons.drawable(ui.context, data.entry.directory ? "tree-chevron" : NativeTreeIcons.file(data.entry.path), selected && data.entry.directory ? ui.text : 0xff84848a, ui.dp(16));
            if (android.os.Build.VERSION.SDK_INT >= 30) setStateDescription(data.entry.directory ? data.expanded ? ui.label("Expanded", "已展开") : ui.label("Collapsed", "已折叠") : selected ? ui.label("Selected", "已选择") : "");
            invalidate();
        }
        @Override public void onInitializeAccessibilityNodeInfo(android.view.accessibility.AccessibilityNodeInfo info) {
            super.onInitializeAccessibilityNodeInfo(info);
            if (data != null) {
                info.setLongClickable(true);
                info.addAction(android.view.accessibility.AccessibilityNodeInfo.AccessibilityAction.ACTION_LONG_CLICK);
            }
        }
        @Override public boolean performAccessibilityAction(int action, android.os.Bundle arguments) {
            if (action == android.view.accessibility.AccessibilityNodeInfo.ACTION_LONG_CLICK && data != null) {
                // 读屏复用真实列表长按处理器，不改变触摸分发或直接执行上传。
                int position = list.getPositionForView(this);
                return list.getOnItemLongClickListener().onItemLongClick(list, this, position, position);
            }
            return super.performAccessibilityAction(action, arguments);
        }
        @Override protected void drawLeading(Canvas canvas) {
            if (data == null) return;
            int left = ui.dp(10 + data.depth * 24);
            float top = (getHeight() - ui.dp(16)) / 2f;
            canvas.save(); canvas.translate(left, top);
            if (data.entry.directory && !data.expanded) canvas.rotate(-90, ui.dp(8), ui.dp(8));
            icon.draw(canvas); canvas.restore();
        }
    }

    @Override protected void onDraw(Canvas canvas) {
        super.onDraw(canvas);
        borderPaint.setColor(ui.line); canvas.drawRect(0, 0, ui.dp(1), getHeight(), borderPaint);
    }
}
