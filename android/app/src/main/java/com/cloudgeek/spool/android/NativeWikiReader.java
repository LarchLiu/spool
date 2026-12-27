package com.cloudgeek.spool.android;

import android.app.Dialog;
import android.graphics.Insets;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;
import android.view.*;
import android.widget.*;
import java.util.*;
import java.util.function.Consumer;
import org.json.*;

/** Bundled Wiki plugin's native container. All reads use the host's authorized
 * project-plugin bridge; no chat selection or provider state is accessed here. */
final class NativeWikiReader extends Dialog {
    final LinearLayout shell, body, toolbar;
    final NativeProjectPluginToolbar header;
    final ScrollView scroll;
    NativeDrawer navigation, inspector;
    private final NativeUi.IconButton navigationButton, inspectorButton, askButton;
    private final LinearLayout detailToolbar;
    private final NativeUi ui;
    private final NativeDocumentPresentation presentation;
    private final NativeNavigationPresentation shellPresentation;
    private final NativeUi disclosureUi;
    private final NativeFileBrowser.Read read;
    private final NativeFileBrowser.Write write;
    private final FrameLayout viewport;
    NativeWikiQuestions questions;
    NativeWikiQuestions.Pick attachmentPicker;
    NativeWikiQuestions.Assets attachmentAssets;
    private final Consumer<String> external;
    private final String project, account, endpoint, server, projectName;
    private final NativeIUIContext.Owner intelligentUI;
    private String hostIdentity = "";
    private NativeIUIContext documentContext;
    private LinearLayout documentMarkdown;
    private final Handler main = new Handler(Looper.getMainLooper());
    private JSONObject bundle;
    private LinkedHashMap<String, JSONObject> documents = new LinkedHashMap<>();
    private String path = "index.md", revision = "", mode = "Read", query = "", headingPath = "", headingContent = "";
    private final Map<String, NativeDocumentAnchor> positions = new HashMap<>();
    private final Set<String> collapsedDocumentGroups = new HashSet<>(), collapsedSearchGroups = new HashSet<>();
    private final List<View> headings = new ArrayList<>();
    private View clampedHeading;
    private int clampedOffset;
    private NativeWikiInspector contentsView;
    private final TextView notice;
    private int epoch, viewEpoch;
    private boolean closed, loadingBundle, windowSuspended, restoringReadingPosition;
    private final NativeWikiInspector.State inspectorState = new NativeWikiInspector.State();
    private String loadError;
    private Runnable refreshDetail, refreshNavigation;
    private android.window.OnBackInvokedCallback backCallback;
    private final Runnable polling = () -> { if (!closed && !windowSuspended && isShowing()) load(false); };

    NativeWikiReader(NativeUi ui, String project, String account, String name, String server,
                     NativeFileBrowser.Read read, Consumer<String> external) {
        this(ui,project,account,name,server,read,null,external);
    }
    NativeWikiReader(NativeUi parent, String project, String account, String name, String server,
                     NativeFileBrowser.Read read, NativeFileBrowser.Write write, Consumer<String> external) {
        super(parent.context);
        NativeUi scaffold = new NativeUi(parent.context, parent.dark, parent.locale); scaffold.inherit(parent);
        this.project = project; this.account = account; this.read = read; this.write = write; this.external = external; this.server = server;
        projectName = name;
        intelligentUI = new NativeIUIContext.Owner(parent.context);
        endpoint = "/api/project-plugins/" + android.net.Uri.encode(project) + "/wiki";
        requestWindowFeature(Window.FEATURE_NO_TITLE);
        shell = scaffold.column();
        viewport=new FrameLayout(parent.context) {
            @Override protected void onDetachedFromWindow() {
                if (!closed) { windowSuspended = true; clearDocument(); main.removeCallbacks(polling); }
                super.onDetachedFromWindow();
            }
            @Override protected void onWindowVisibilityChanged(int visibility) {
                super.onWindowVisibilityChanged(visibility);
                if (body == null || closed) return;
                boolean suspended = visibility != VISIBLE;
                if (windowSuspended == suspended) return;
                windowSuspended = suspended;
                if (suspended) { clearDocument(); main.removeCallbacks(polling); }
                if (mode.equals("Read")) render();
                if (!suspended && isShowing()) main.post(polling);
            }
        };
        viewport.setOnApplyWindowInsetsListener((view, insets) -> {
            if (Build.VERSION.SDK_INT >= 30) { Insets safe = insets.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout() | WindowInsets.Type.ime()); view.setPadding(safe.left, safe.top, safe.right, safe.bottom); }
            else view.setPadding(insets.getSystemWindowInsetLeft(), insets.getSystemWindowInsetTop(), insets.getSystemWindowInsetRight(), insets.getSystemWindowInsetBottom());
            return insets;
        });
        scroll = new NativeDocumentScroll(parent.context); scroll.setFillViewport(true);
        body = scaffold.column(); scroll.addView(body, new ScrollView.LayoutParams(-1, -2));
        presentation = new NativeDocumentPresentation(parent, viewport, scroll);
        this.ui = presentation.ui; NativeUi ui = this.ui;
        ui.beforeDisclosure = view -> {};
        shellPresentation = new NativeNavigationPresentation(presentation);
        // The reader's explicit document ui already has local hooks, never the host chat's hooks.
        disclosureUi = ui;
        presentation.paint(shell, next -> {
            WebPalette palette = new WebPalette(next.dark); shell.setBackgroundColor(palette.surface);
            Window window = getWindow();
            if (window != null) {
                window.setStatusBarColor(palette.surface); window.setNavigationBarColor(palette.surface);
                window.getDecorView().setSystemUiVisibility(next.dark ? 0 : View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR | View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR);
            }
        });
        navigationButton = headerButton("menu", 17, ui.t("Documents"), this::toggleNavigation);
        header = new NativeProjectPluginToolbar(ui, navigationButton, "book_open", "Wiki", projectName);
        toolbar = ui.row(); toolbar.setPadding(ui.dp(2), ui.dp(2), ui.dp(2), ui.dp(2)); toolbar.setBackground(ui.shape(ui.sidebar, 8, 0)); header.addView(toolbar);
        askButton = headerButton("message", 17, ui.t("Ask Wiki"), this::ask); askButton.setEnabled(false); header.addView(askButton);
        header.addView(headerButton("refresh", 17, ui.t("Refresh"), () -> load(true)));
        inspectorButton = headerButton("list", 17, ui.t("Contents"), this::toggleInspector); header.addView(inspectorButton);
        header.addView(headerButton("close",17,ui.t("Close"),this::dismiss));
        header.setMinimumHeight(ui.dp(56)); shell.addView(header,new LinearLayout.LayoutParams(-1,-2)); shell.addView(ui.divider());
        detailToolbar = ui.row(); detailToolbar.addView(icon("back", 18, ui.t("Back"), this::back)); shell.addView(detailToolbar);
        notice = label("", "text.meta"); notice.setPadding(ui.dp(18), ui.dp(9), ui.dp(18), ui.dp(9)); notice.setBackgroundColor(ui.sidebar); notice.setVisibility(View.GONE); notice.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE); shell.addView(notice);
        shell.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
        scroll.setOnScrollChangeListener((view, x, y, oldX, oldY) -> {
            rememberReadingPosition();
            updateContentsSelection();
        });
        View.OnLayoutChangeListener updateContents = (view, l, t, r, b, oldL, oldT, oldR, oldB) -> updateContentsSelection();
        scroll.addOnLayoutChangeListener(updateContents);
        body.addOnLayoutChangeListener(updateContents);
        LinearLayout titles = (LinearLayout) header.getChildAt(2);
        shellPresentation.text((TextView) titles.getChildAt(0), "text.label");
        TextView headerProject = (TextView) titles.getChildAt(2);
        shellPresentation.text(headerProject, "text.ui");
        header.onCompactChanged = compact -> presentation.text(headerProject, "text.ui", false);
        shellPresentation.padding(header, 8, 8); shellPresentation.padding(toolbar, 2, 2);
        header.addOnLayoutChangeListener((view, l, t, r, b, ol, ot, or, ob) -> {
            if (inspector == null) return;
            FrameLayout.LayoutParams at = (FrameLayout.LayoutParams) inspector.getLayoutParams();
            int top = b + ui.dp(1);
            if (at.topMargin != top) { at.topMargin = top; inspector.setLayoutParams(at); }
        });
        shellPresentation.text(notice, "text.meta"); shellPresentation.padding(notice, 9, 9);
        presentation.paint(body, this::bodyGeometry);
        presentation.paint(toolbar, next -> toolbar.setBackground(ui.shape(new WebPalette(next.dark).sidebar,
                8 * NativeTypography.cornerScale(next.preferences.value("layout", "corner_style")), 0)));
        presentation.paint(notice, next -> notice.setBackgroundColor(new WebPalette(next.dark).sidebar));
        viewport.addView(shell,new FrameLayout.LayoutParams(-1,-1));setContentView(viewport); setCanceledOnTouchOutside(false);
        Window window = getWindow();
        if (window != null) { window.setBackgroundDrawableResource(android.R.color.transparent); window.setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE); if (Build.VERSION.SDK_INT >= 30) window.setDecorFitsSystemWindows(false); window.setStatusBarColor(ui.surface); window.setNavigationBarColor(ui.surface); window.getDecorView().setSystemUiVisibility(ui.dark ? 0 : View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR | View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR); }
        setOnKeyListener((dialog, code, event) -> {
            if (code != KeyEvent.KEYCODE_ESCAPE) return false;
            if (event.getAction() == KeyEvent.ACTION_UP && !event.isCanceled()) back();
            return true;
        });
        render();
    }
    void identity(String identity) {
        String next = identity == null ? "" : identity;
        if (hostIdentity.equals(next)) return;
        hostIdentity = next; clearDocument(); positions.clear(); epoch++;
        bundle = null; documents.clear(); headings.clear(); headingContent = "";
        if (questions != null) { questions.identity(next); questions.unbindContext(); }
        if (!closed) render();
    }
    private void rememberReadingPosition() {
        if (restoringReadingPosition || !mode.equals("Read") || !headingPath.equals(path)
                || documentMarkdown == null || documentMarkdown.getParent() != body) return;
        NativeDocumentAnchor position = NativeDocumentAnchor.captureReadingPosition(scroll, documentMarkdown);
        if (position != null) positions.put(path, position);
    }
    private void clearDocument() {
        rememberReadingPosition();
        intelligentUI.reset(); documentContext = null; documentMarkdown = null;
    }
    private void bindDocumentContext() {
        JSONObject document = bundle == null ? null : documents.get(path);
        if (document == null || windowSuspended) { clearDocument(); return; }
        JSONObject version = bundle.optJSONObject("revision");
        String id = version == null ? "" : version.optString("revision_id");
        // 跟随最新只是请求方式；作用域必须绑定实际版本，无版本时绑定完整正文。
        String identity = new JSONArray().put(hostIdentity).put(server).put(account).put(project).put(path)
                .put(id.isEmpty() ? new JSONArray().put("unversioned").put(document.optString("content"))
                        : new JSONArray().put("revision").put(id)).toString();
        intelligentUI.identity(identity);
        NativeIUIContext next = intelligentUI.scope("doc", false, true, identity);
        if (!next.sameScope(documentContext)) documentMarkdown = null;
        documentContext = next;
    }
    private NativeUi.IconButton icon(String kind, int size, String label, Runnable action) {
        NativeUi.IconButton button = ui.icon(kind, size, label, action);
        presentation.paint(button, next -> button.setImageTintList(android.content.res.ColorStateList.valueOf(NativeDomainPresentation.color(next, "muted"))));
        return button;
    }
    private NativeUi.IconButton headerButton(String icon,int size,String label,Runnable action) {
        NativeUi.IconButton button=icon(icon,size,label,action);
        button.setPadding(ui.dp((28-size)/2f),ui.dp((28-size)/2f),ui.dp((28-size)/2f),ui.dp((28-size)/2f));
        button.setLayoutParams(new LinearLayout.LayoutParams(ui.dp(28),ui.dp(28)));return button;
    }
    @Override public void show() {
        ui.dismissMenus(); super.show();
        if (Build.VERSION.SDK_INT >= 33 && backCallback == null) {
            backCallback = this::back;
            getOnBackInvokedDispatcher().registerOnBackInvokedCallback(android.window.OnBackInvokedDispatcher.PRIORITY_DEFAULT, backCallback);
        }
        Window window = getWindow();
        if (window != null) { window.getDecorView().setPadding(0, 0, 0, 0); window.setLayout(-1, -1); }
        load(true);
    }
    @Override public void onWindowFocusChanged(boolean focused) { super.onWindowFocusChanged(focused); if (closed) return; main.removeCallbacks(polling); if (focused && !windowSuspended && isShowing()) main.post(polling); }
    @Override public void dismiss() {
        closed = true; epoch++;
        if (Build.VERSION.SDK_INT >= 33 && backCallback != null) {
            getOnBackInvokedDispatcher().unregisterOnBackInvokedCallback(backCallback); backCallback = null;
        }
        ui.dismissMenus(); main.removeCallbacksAndMessages(null); closeNavigation(); closeInspector();
        clearQuestions(); clearDocument(); presentation.close();
        refreshDetail = null; bundle = null; documents.clear(); positions.clear(); headings.clear(); headingContent = ""; body.removeAllViews();
        super.dismiss();
    }
    @android.annotation.SuppressLint("GestureBackNavigation")
    @Override public void onBackPressed() { back(); }
    private void back() {
        if (questions != null && questions.ui.activePopover != null) questions.ui.dismissMenus();
        else if (ui.activePopover != null) ui.dismissMenus();
        else if (navigation != null) closeNavigation();
        else if (inspector != null) closeInspector();
        else if (questions != null && questions.getVisibility() == View.VISIBLE) questions.hide();
        else if (!mode.equals("Read")) selectTab("Read");
        else dismiss();
    }
    private void toggleNavigation() {
        if (navigation != null) { closeNavigation(); return; }
        closeInspector();
        ui.dismissMenus();
        navigation = new NativeDrawer(ui, false, this::closeNavigation);
        LinearLayout context = ui.row(); context.setPadding(ui.dp(16), ui.dp(12), ui.dp(12), ui.dp(12));
        LinearLayout names = ui.row();
        TextView name = label(bundle == null ? ui.t("Project Wiki") : bundle.optString("project_name"), "text.heading.md");
        shellPresentation.text(name, "text.heading.md"); shellPresentation.padding(context, 12, 12);
        name.setSingleLine(true); name.setEllipsize(android.text.TextUtils.TruncateAt.END); names.addView(name, new LinearLayout.LayoutParams(0, -2, 1));
        TextView serverName = label(server, "text.meta"); shellPresentation.text(serverName, "text.meta"); serverName.setSingleLine(true); serverName.setEllipsize(android.text.TextUtils.TruncateAt.END); serverName.setMaxWidth(ui.dp(120)); serverName.setPadding(ui.dp(8), 0, ui.dp(8), 0); names.addView(serverName);
        context.addView(names, new LinearLayout.LayoutParams(0, -2, 1));
        context.addView(icon("close", 18, ui.t("Close"), this::closeNavigation));
        navigation.sheet.addView(context); navigation.sheet.addView(ui.divider());
        NativeDocumentScroll list = new NativeDocumentScroll(ui.context); list.setFillViewport(true);
        LinearLayout content = ui.column(); content.setPadding(ui.dp(18), ui.dp(12), ui.dp(18), ui.dp(24)); shellPresentation.padding(content, 12, 24);
        documentList(content); list.addView(content); protectNavigationScroll(list); navigation.sheet.addView(list, new LinearLayout.LayoutParams(-1, 0, 1));
        viewport.addView(navigation, new FrameLayout.LayoutParams(-1, -1)); navigation.show(); navigationButton.setSelected(true);
        shell.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO_HIDE_DESCENDANTS);
    }
    private void navigationAnchors(View view, String id, Map<String, View> anchors) {
        if (!view.isShown()) return;
        if (view instanceof TextView || view instanceof NativeDisclosureRow) { anchors.put(id, view); return; }
        if (view instanceof ViewGroup) {
            ViewGroup group = (ViewGroup) view;
            for (int i = 0; i < group.getChildCount(); i++) navigationAnchors(group.getChildAt(i), id + ":" + i, anchors);
        }
    }
    /** 导航抽屉的排版只保护自己的逻辑行，不校正被遮住的正文。 */
    private void protectNavigationScroll(NativeDocumentScroll list) {
        class Protection implements View.OnAttachStateChangeListener, android.view.ViewTreeObserver.OnPreDrawListener {
            final Map<String, View> anchors = new LinkedHashMap<>();
            NativeTypographyProtection.Reading reading;
            NativeTypographyProtection.Reading.Anchor pending;
            android.view.ViewTreeObserver observer;
            boolean laidOut;
            void prepare() {
                if (!laidOut || reading == null) return;
                NativeTypographyRuntime runtime = presentation.runtime;
                if (pending == null) {
                    anchors.clear(); navigationAnchors(list, "navigation", anchors);
                    pending = reading.capture(runtime.revision(), runtime.layoutRevision());
                } else pending = new NativeTypographyProtection.Reading.Anchor(runtime.revision(), runtime.layoutRevision(),
                        pending.movement, pending.id, pending.offset, pending.following);
            }
            public void onViewAttachedToWindow(View view) {
                reading = new NativeTypographyProtection.Reading(list, anchors, 0);
                list.userMoved = () -> { pending = null; reading.userMoved(); };
                presentation.typography.protectReflow(list, this::prepare);
                observer = list.getViewTreeObserver(); observer.addOnPreDrawListener(this);
            }
            public void onViewDetachedFromWindow(View view) {
                presentation.typography.unprotectReflow(list); list.userMoved = () -> {};
                if (observer != null && observer.isAlive()) observer.removeOnPreDrawListener(this);
                if (reading != null) reading.close(); reading = null; pending = null; laidOut = false; anchors.clear();
            }
            public boolean onPreDraw() {
                if (!list.isLayoutRequested() && !viewport.isLayoutRequested()) {
                    laidOut = true;
                    if (pending != null) {
                        reading.restore(pending, presentation.runtime.revision(), presentation.runtime.layoutRevision()); pending = null;
                    }
                }
                return true;
            }
        }
        Protection protection = new Protection(); list.addOnAttachStateChangeListener(protection);
        if (list.isAttachedToWindow()) protection.onViewAttachedToWindow(list);
        shellPresentation.paint(list, next -> { if (next.typographyChanged || next.layoutChanged) protection.prepare(); });
    }
    private void closeNavigation() {
        if (navigation == null) return;
        NativeDrawer previous = navigation; navigation = null; refreshNavigation = null;
        previous.dismiss(); navigationButton.setSelected(false);
        shell.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_AUTO);
        if (!closed) navigationButton.requestFocus();
    }
    private void toggleInspector() {
        if (inspector != null) { closeInspector(); return; }
        if (!documents.containsKey(path)) return;
        closeNavigation(); ui.dismissMenus();
        inspector = new NativeDrawer(ui, true, this::closeInspector);
        inspector.limitSheetWidth(ui.dp(260));inspector.setBackgroundColor(0x33000000);inspector.setOnClickListener(view->closeInspector());
        inspector.sheet.setBackgroundColor(ui.surface);
        NativeDocumentScroll list = new NativeDocumentScroll(ui.context); list.setFillViewport(true);
        list.setForeground(new android.graphics.drawable.Drawable() {
            final android.graphics.Paint paint=new android.graphics.Paint();
            @Override public void draw(android.graphics.Canvas canvas){paint.setColor(ui.line);canvas.drawRect(0,0,ui.dp(1),getBounds().height(),paint);}
            @Override public void setAlpha(int alpha){paint.setAlpha(alpha);}
            @Override public void setColorFilter(android.graphics.ColorFilter filter){paint.setColorFilter(filter);}
            @Override public int getOpacity(){return android.graphics.PixelFormat.TRANSLUCENT;}
        });
        LinearLayout content = ui.column(); contents(content); list.addView(content); protectNavigationScroll(list); inspector.sheet.addView(list, new LinearLayout.LayoutParams(-1, 0, 1));
        FrameLayout.LayoutParams at=new FrameLayout.LayoutParams(-1,-1);at.topMargin=header.getBottom()+ui.dp(1);
        viewport.addView(inspector, at); inspector.show(); inspectorButton.setSelected(true);
        scroll.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO_HIDE_DESCENDANTS);
        updateContentsSelection();
        NativeWikiInspector opened = contentsView;
        androidx.core.view.OneShotPreDrawListener.add(opened, opened::revealActiveHeading);
    }
    private void closeInspector() {
        if (inspector == null) return;
        NativeDrawer previous = inspector; inspector = null; contentsView = null; previous.dismiss(); inspectorButton.setSelected(false);
        scroll.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_AUTO);
        if (!closed) inspectorButton.requestFocus();
    }
    private void ask() {
        if (write == null || questions == null && !hasQuestionContext()) return;
        closeNavigation(); closeInspector();
        if (questions == null) {
            questions = new NativeWikiQuestions(ui, url(""), read, write, href -> { questions.hide(); openLinkFrom("index.md", href); });
            questions.identity(hostIdentity);
            viewport.addView(questions, new FrameLayout.LayoutParams(-1, -1));
        }
        questions.attachmentPicker(attachmentPicker); questions.attachmentAssets(attachmentAssets); bindQuestions(); questions.reveal();
    }
    private boolean hasQuestionContext() { return bundle != null && documents.containsKey(path); }
    private void bindQuestions() {
        askButton.setEnabled(write != null && (hasQuestionContext() || questions != null));
        if (questions == null) return;
        if (!hasQuestionContext()) { questions.unbindContext(); return; }
        JSONObject version = bundle.optJSONObject("revision");
        questions.bind(path, documents.get(path).optString("title"), version == null ? "" : version.optString("revision_id"));
    }
    private void clearQuestions() {
        if (questions == null) return;
        questions.close(); viewport.removeView(questions); questions = null;
    }
    private void openRevision(String id) {
        presentation.userMoved();
        if (!revision.equals(id)) {
            clearDocument(); bundle = null; documents.clear(); closeNavigation(); closeInspector(); refreshDetail = null; bindQuestions();
        }
        revision = id; mode = "Read"; load(true);
    }
    private void selectTab(String tab) { rememberReadingPosition(); presentation.userMoved(); closeNavigation(); closeInspector(); if (!tab.equals("Read") && !tab.equals("Source")) clearDocument(); refreshDetail = null; mode = tab; render(); }
    private String url(String suffix) { return endpoint + suffix + (suffix.contains("?") ? "&" : "?") + "account=" + android.net.Uri.encode(account); }
    private String readError(Exception error) {
        return ui.t(error == null || error.getMessage() == null ? "Project plugin is unavailable" : error.getMessage());
    }
    private void load(boolean manual) {
        if (closed || !manual && loadingBundle) return;
        int request = ++epoch;
        Runnable requestedDetail = refreshDetail;
        loadingBundle = true;
        if (manual && bundle == null) { loadError = null; render(); }
        main.removeCallbacks(polling);
        read.read(url("?revision=" + android.net.Uri.encode(revision)), (value, error) -> {
            if (closed || request != epoch) return;
            loadingBundle = false;
            boolean mismatched = value != null && (!account.equals(value.optString("account_id")) || !project.equals(value.optString("project_id")));
            if (error != null || value == null || mismatched) {
                closeNavigation(); closeInspector();
                boolean revoked = mismatched;
                if (error instanceof MainActivity.ApiFailure) {
                    MainActivity.ApiFailure failure = (MainActivity.ApiFailure) error;
                    revoked |= failure.status == 401 || failure.status == 403
                            || (failure.status == 404 && !failure.code.equals("wiki_revision_unavailable"));
                }
                if (revoked) clearQuestions();
                clearDocument(); bundle = null; documents.clear(); headings.clear(); headingContent = "";
                bindQuestions();
                loadError = readError(error);
                render();
            } else {
                boolean recovering = bundle == null;
                boolean changed = recovering || !bundle.toString().equals(value.toString());
                loadError = null;
                bundle = value; documents = NativeWikiModel.documents(value);
                if (changed && refreshNavigation != null) refreshNavigation.run();
                if (changed) closeInspector();
                if (!documents.containsKey(path)) path = documents.containsKey("index.md") ? "index.md" : documents.keySet().stream().findFirst().orElse("");
                bindQuestions();
                // A background bundle check must not replace the open detail or interrupt its read.
                if (refreshDetail != null) {
                    updateNotice();
                    if (recovering || manual && requestedDetail == refreshDetail) refreshDetail.run();
                } else if (changed || manual) render();
            }
            main.postDelayed(polling, 30_000);
        });
    }
    private void updateNotice() {
        header.setProjectName(bundle == null ? projectName : bundle.optString("project_name", projectName));
        String message = "";
        if (bundle != null) {
            String status = bundle.optString("status");
            message = bundle.optBoolean("updating") ? ui.t("Wiki is updating. Showing the last published version.") : status.equals("unverified") ? ui.t("Imported snapshot · not validated") : status.equals("unversioned") ? ui.t("Unversioned Wiki · update it to start recording history.") : "";
            if (!revision.isEmpty()) message = NativeLocalPresentation.compose(ui, ui.t("Viewing a saved version"), " · ", revision);
        }
        notice.setText(message); notice.setVisibility(message.isEmpty() ? View.GONE : View.VISIBLE);
    }
    private void renderToolbar() {
        toolbar.removeAllViews();
        detailToolbar.setVisibility(mode.equals("Evidence") || mode.equals("Comparison") ? View.VISIBLE : View.GONE);
        for (String tab : new String[]{"Read", "Source", "History"}) {
            String icon = tab.equals("Read") ? "book_open" : tab.equals("Source") ? "code-xml" : "history";
            NativeUi.IconButton button = headerButton(icon, 14, ui.t(tab), () -> selectTab(tab));
            button.setSelected(mode.equals(tab)); button.setEnabled(!documents.isEmpty());
            presentation.paint(button, next -> {
                WebPalette palette = new WebPalette(next.dark);
                button.setBackground(ui.states(button.isSelected() ? palette.surface : 0, 6 * NativeTypography.cornerScale(next.preferences.value("layout", "corner_style")), 0, palette.controlActive, 0));
            });
            toolbar.addView(button);
        }
    }
    private void render() { render(""); }
    private void render(String anchor) {
        rememberReadingPosition();
        restoringReadingPosition = mode.equals("Read");
        int renderedView = ++viewEpoch;
        clampedHeading = null;
        renderToolbar(); updateNotice();
        if ((mode.equals("Read") || mode.equals("Source")) && bundle != null && documents.containsKey(path)) bindDocumentContext();
        // 同版本刷新保留 Markdown 根节点，避免重新挂载组件和输入框。
        for (int i = body.getChildCount() - 1; i >= 0; i--)
            if (!mode.equals("Read") || body.getChildAt(i) != documentMarkdown) body.removeViewAt(i);
        boolean noDocument = bundle != null && documents.isEmpty() && !mode.equals("History");
        boolean centered = bundle == null || noDocument;
        body.setGravity(centered ? Gravity.CENTER : Gravity.START | Gravity.TOP);
        bodyGeometry(presentation.snapshot());
        if (centered) scroll.scrollTo(0, 0);
        if (bundle == null) {
            if (loadError != null) {
                addEmptyRow(emptyMark(false), 0);
                addEmptyRow(emptyTitle("Wiki unavailable"), 15);
                addEmptyRow(emptyText(loadError), 15);
                addEmptyRow(button(ui.t("Retry"), true, () -> load(true)), 15);
                if (!revision.isEmpty()) addEmptyRow(button(ui.t("Back to latest"), false, () -> openRevision("")), 8);
            } else if (loadingBundle) addEmptyRow(emptyText(ui.t("Loading…")), 0);
            return;
        }
        if (noDocument) {
            emptyWiki();
            return;
        }
        switch (mode) {
            case "History": history(); break;
            case "Source": heading(documents.get(path).optString("title")); code(documents.get(path).optString("content")); break;
            case "Read": renderDocument(anchor, renderedView); break;
        }
        if (!mode.equals("Read")) scroll.post(() -> { if (!closed && renderedView == viewEpoch) scroll.scrollTo(0, 0); });
    }
    private void emptyWiki() {
        body.addView(emptyMark(true), new LinearLayout.LayoutParams(ui.dp(80), ui.dp(80)));
        TextView eyebrow = label(ui.t("PROJECT KNOWLEDGE"), "text.label");
        eyebrow.setGravity(Gravity.CENTER);
        addEmptyRow(eyebrow, 25);
        addEmptyRow(emptyTitle("Your project, documented."), 15);
        addEmptyRow(emptyText(ui.t(bundle.optBoolean("updating")
                ? "The first Wiki is being generated. Refresh after it is published."
                : "Create a Wiki from the chat to explore business domains, flows and source evidence.")), 15);
        TextView command = ui.text("/wiki create", Math.round(NativeCodePresentation.sizeSp(presentation.snapshot())), ui.text);
        NativeCodePresentation.bind(ui, command, next -> NativeCodePresentation.text(ui, command, next));
        command.setTextIsSelectable(true);
        command.setPadding(ui.dp(24), ui.dp(10), ui.dp(24), ui.dp(10));
        shellPresentation.padding(command, 10, 10);
        presentation.paint(command, next -> command.setBackground(ui.shape(new WebPalette(next.dark).sidebar,
                7 * NativeTypography.cornerScale(next.preferences.value("layout", "corner_style")), NativeDomainPresentation.color(next, "border"))));
        addEmptyRow(command, 23);
        addEmptyRow(emptyText(ui.t("Use / → Wiki → Create Wiki in the project chat.")), 23);
    }
    private ImageView emptyMark(boolean framed) {
        int size = framed ? 34 : 30;
        ImageView icon = ui.decorativeIcon("book_open", size);
        icon.setImageDrawable(NativeIcons.drawable(ui.context, "book_open", ui.primary, ui.dp(size)));
        if (framed) {
            int inset = ui.dp(23); icon.setPadding(inset, inset, inset, inset);
        }
        presentation.paint(icon, next -> {
            WebPalette palette = new WebPalette(next.dark); icon.setImageTintList(android.content.res.ColorStateList.valueOf(palette.primary));
            if (framed) icon.setBackground(ui.shape(palette.sidebar, 22 * NativeTypography.cornerScale(next.preferences.value("layout", "corner_style")), NativeDomainPresentation.color(next, "border")));
        });
        return icon;
    }
    private TextView emptyTitle(String key) {
        TextView title = label(ui.t(key), "text.title");
        title.setGravity(Gravity.CENTER);
        androidx.core.view.ViewCompat.setAccessibilityHeading(title, true);
        return title;
    }
    private TextView emptyText(String value) {
        TextView text = label(value, "text.secondary");
        text.setGravity(Gravity.CENTER); text.setMaxWidth(ui.dp(360)); return text;
    }
    private void addEmptyRow(View view, int gap) {
        LinearLayout.LayoutParams bounds = new LinearLayout.LayoutParams(-2, -2);
        bounds.topMargin = ui.dp(gap);
        body.addView(view, bounds); shellPresentation.margins(view, gap, 0);
    }
    private void renderDocument(String anchor, int renderedView) {
        JSONObject document = documents.get(path); if (document == null) return;
        TextView meta = label(path, "text.meta"); shellPresentation.text(meta, "text.meta"); body.addView(meta, 0); body.addView(gap(18), 1);
        String source = NativeWikiModel.evidence(document.optString("content"));
        if (documentMarkdown == null) documentMarkdown = NativeMarkdown.document(presentation.ui, source, documentContext, this::openLink);
        else NativeMarkdown.bind(documentMarkdown, source, documentContext);
        LinearLayout markdown = documentMarkdown;
        if (markdown.getParent() != body) body.addView(markdown);
        headings.clear(); collectHeadings(markdown); headingPath=path; headingContent=document.optString("content");
        body.addView(gap(24)); body.addView(ui.divider());
        JSONObject state = bundle.optJSONObject("state");
        if (state != null) navigationMeta(NativeLocalPresentation.compose(ui, ui.t("Source baseline"), " · ", state.optString("source_sha"),
                state.optBoolean("source_dirty") ? " · " : "", state.optBoolean("source_dirty") ? ui.t("Working changes included") : ""));
        View target = anchor.isEmpty() ? null : findHeading(anchor);
        restoreReadingPosition(markdown, target, renderedView);
    }
    private void restoreReadingPosition(View layoutTarget, View heading, int renderedView) {
        NativeDocumentAnchor position = positions.get(path);
        androidx.core.view.OneShotPreDrawListener.add(layoutTarget, () -> {
            if (closed || renderedView != viewEpoch) return;
            if (heading == null && layoutTarget.isLayoutRequested()) {
                restoreReadingPosition(layoutTarget, null, renderedView); return;
            }
            // 导航恢复优先于新子树首次排版捕获的临时锚点；后续原地重排仍正常保护。
            presentation.userMoved();
            if (heading != null) jump(heading);
            else {
                if (position == null || !position.restoreReadingPosition(scroll, layoutTarget)) scroll.scrollTo(0, 0);
                updateContentsSelection();
            }
            restoringReadingPosition = false;
            rememberReadingPosition();
        });
    }
    private void documentList(LinearLayout parent) {
        LinearLayout searchRow = ui.row(); searchRow.setPadding(ui.dp(10), 0, ui.dp(4), 0); searchRow.setBackground(ui.shape(ui.surface, 7, ui.line)); parent.addView(searchRow, new LinearLayout.LayoutParams(-1, -2));
        presentation.paint(searchRow, next -> searchRow.setBackground(ui.shape(new WebPalette(next.dark).surface,
                7 * NativeTypography.cornerScale(next.preferences.value("layout", "corner_style")), NativeDomainPresentation.color(next, "border"))));
        searchRow.addView(ui.decorativeIcon("search", 14));
        EditText search = new EditText(ui.context); search.setSingleLine(true); search.setTextSize(NativeTypography.resolve("text.ui", presentation.snapshot().textSize).fontSizeSp); search.setBackground(null); search.setPadding(ui.dp(8), ui.dp(10), ui.dp(8), ui.dp(10)); search.setTextColor(ui.text); search.setHintTextColor(ui.muted); search.setHint(ui.t("Search documents")); search.setContentDescription(ui.t("Search documents")); search.setText(query); shellPresentation.target(search); shellPresentation.text(search, "text.ui"); shellPresentation.padding(search, 10, 10); searchRow.addView(search, new LinearLayout.LayoutParams(0, -2, 1));
        NativeUi.IconButton clear = icon("close", 12, ui.t("Clear search"), () -> search.setText("")); clear.setVisibility(query.isEmpty() ? View.GONE : View.VISIBLE); searchRow.addView(clear);
        LinearLayout list = ui.column(); parent.addView(list);
        Runnable filter = () -> {
            list.removeAllViews(); String needle = query.toLowerCase(Locale.ROOT);
            Map<String,List<JSONObject>> groups = new LinkedHashMap<>();
            for (String label : new String[]{"Overview", "Business domains", "Business flows", "Diagrams and models"}) groups.put(label, new ArrayList<>());
            for (JSONObject d : documents.values()) {
                if (!(d.optString("title") + "\n" + d.optString("path") + "\n" + d.optString("content")).toLowerCase(Locale.ROOT).contains(needle)) continue;
                String p = d.optString("path");
                String label = !p.contains("/") ? "Overview" : p.startsWith("domains/") ? "Business domains" : p.startsWith("flows/") ? "Business flows" : "Diagrams and models";
                groups.get(label).add(d);
            }
            Set<String> collapsed = query.isEmpty() ? collapsedDocumentGroups : collapsedSearchGroups;
            for (Map.Entry<String,List<JSONObject>> group : groups.entrySet()) {
                if (group.getValue().isEmpty()) continue;
                String label = group.getKey();
                disclosure(list, label, "file-text", group.getValue().size(), !collapsed.contains(label), expanded -> {
                    if (expanded) collapsed.remove(label); else collapsed.add(label);
                }, content -> {
                    for (JSONObject d : group.getValue()) {
                        boolean selected = d.optString("path").equals(path);
                        Button entry = ui.quietButton(d.optString("title"), () -> open(d.optString("path")));
                        entry.setGravity(Gravity.CENTER_VERTICAL | Gravity.START); ui.setButtonIcon(entry, "file-text", 14, false); entry.setSelected(selected); shellPresentation.target(entry); shellPresentation.selectedText(entry, "text.ui", false);
                        presentation.paint(entry, next -> {
                            WebPalette palette = new WebPalette(next.dark);
                            entry.setBackground(ui.states(entry.isSelected() ? palette.selected : 0, 7 * NativeTypography.cornerScale(next.preferences.value("layout", "corner_style")), 0, palette.controlActive, 0));
                        });
                        content.addView(entry, new LinearLayout.LayoutParams(-1,-2)); shellPresentation.padding(entry, 8, 8);
                    }
                });
            }
            if (!query.isEmpty() && list.getChildCount() == 0) {
                TextView empty = label(ui.t("No matching documents"), "text.secondary"); shellPresentation.text(empty, "text.secondary"); list.addView(empty);
            }
        };
        refreshNavigation = filter;
        search.addTextChangedListener(new android.text.TextWatcher() { public void beforeTextChanged(CharSequence s,int start,int count,int after){} public void onTextChanged(CharSequence s,int start,int before,int count){query = s.toString();clear.setVisibility(query.isEmpty() ? View.GONE : View.VISIBLE);collapsedSearchGroups.clear();filter.run();} public void afterTextChanged(android.text.Editable text){} }); filter.run();
    }
    private void open(String next) { open(next, ""); }
    private void open(String next, String anchor) { if(!documents.containsKey(next))return;rememberReadingPosition();presentation.userMoved();closeNavigation();closeInspector();path = next; refreshDetail = null; mode = "Read"; bindQuestions(); render(anchor); }
    private void openLink(String href) {
        openLinkFrom(path,href);
    }
    private void openLinkFrom(String base,String href) {
        if (href.startsWith("#wiki-source=")) { NativeWikiModel.Ref ref = NativeWikiModel.reference(android.net.Uri.decode(href.substring(13))); if (ref != null) source(ref); return; }
        String next = NativeWikiModel.resolve(base, href);
        if (documents.containsKey(next)) {
            int hash = href.indexOf('#');
            open(next, hash < 0 ? "" : android.net.Uri.decode(href.substring(hash + 1)));
        } else if (href.startsWith("https://") || href.startsWith("http://")) external.accept(href);
    }
    private View findHeading(String anchor) {
        Set<String> used = new HashSet<>();
        Map<String, Integer> nextSuffix = new HashMap<>();
        for (View view : headings) if (view instanceof TextView) {
            String slug = ((TextView) view).getText().toString().toLowerCase(Locale.ROOT).trim()
                    .replaceAll("[^\\p{L}\\p{N}_\\-\\s]", "").replaceAll("\\s", "-");
            if (slug.isEmpty()) slug = "section";
            String id = slug;
            if (!used.add(id)) {
                int suffix = nextSuffix.getOrDefault(slug, 1);
                do { id = slug + "-" + suffix++; } while (!used.add(id));
                nextSuffix.put(slug, suffix);
            }
            if (anchor.equals(id)) return view;
        }
        return null;
    }
    private void collectHeadings(View view) { if (String.valueOf(view.getTag()).matches("markdown:h[1-6]")) headings.add(view); if (view instanceof ViewGroup) { ViewGroup group=(ViewGroup)view; for (int i=0;i<group.getChildCount();i++) collectHeadings(group.getChildAt(i)); } }
    private int headingTop(View heading) {
        int top = 0;
        for (View view = heading; view != scroll; view = (View) view.getParent()) top += view.getTop();
        return top;
    }
    private int headingInset() { return ui.dp(20); }
    private int scrollEnd() { return Math.max(0, body.getHeight() - scroll.getHeight()); }
    private void jump(View heading) {
        presentation.userMoved();
        scroll.scrollTo(0, Math.max(0, headingTop(heading) - headingInset()));
        // 页尾多个标题可能共用同一滚动位置，保留主动选中的标题直到再次滚动。
        clampedOffset = scroll.getScrollY();
        clampedHeading = clampedOffset == scrollEnd() && NativeWikiInspector.isSection(heading) ? heading : null;
        updateContentsSelection();
    }
    private void updateContentsSelection() {
        int offset = scroll.getScrollY(), end = scrollEnd();
        if (offset != clampedOffset || offset != end) clampedHeading = null;
        if (contentsView == null) return;
        int active = -1;
        if (mode.equals("Read") && scroll.isLaidOut()) {
            if (clampedHeading != null) active = headings.indexOf(clampedHeading);
            else {
                boolean atEnd = end > 0 && offset >= end;
                int line = offset + headingInset();
                for (int i = 0; i < headings.size(); i++) {
                    View heading = headings.get(i);
                    if (!NativeWikiInspector.isSection(heading)) continue;
                    if (!atEnd && headingTop(heading) > line) break;
                    active = i;
                }
            }
        }
        contentsView.setActiveHeading(active);
    }
    private void openContentsHeading(int index) {
        closeInspector();
        if (mode.equals("Read")) { jump(headings.get(index)); return; }
        selectTab("Read");
        int renderedView = viewEpoch;
        androidx.core.view.OneShotPreDrawListener.add(body, () -> {
            if (!closed && renderedView == viewEpoch && index < headings.size()) jump(headings.get(index));
        });
    }
    private void contents(LinearLayout parent) {
        JSONObject d=documents.get(path);
        // Headings come from actual rendered Markdown views, including setext.
        if (!headingPath.equals(path) || !headingContent.equals(d.optString("content"))) { LinearLayout markdown=NativeMarkdown.view(ui, NativeWikiModel.evidence(d.optString("content")), false, this::openLink); headings.clear(); collectHeadings(markdown); headingPath=path; headingContent=d.optString("content"); }
        contentsView = new NativeWikiInspector(ui, shellPresentation, d, bundle, headings, inspectorState, this::openContentsHeading, this::open, this::source);
        parent.addView(contentsView, new LinearLayout.LayoutParams(-1, -2));
    }
    private void navigationMeta(String value) {
        TextView view = label(value, "text.meta");
        view.setPadding(0, ui.dp(4), 0, ui.dp(9)); shellPresentation.padding(view, 4, 9);
        view.setTextIsSelectable(true); body.addView(view);
    }
    private void disclosure(String label, String symbol, int count, boolean expanded, Consumer<Boolean> remember, Consumer<LinearLayout> populate) {
        disclosure(body, label, symbol, count, expanded, remember, populate);
    }
    private void disclosure(LinearLayout parent, String label, String symbol, int count, boolean expanded, Consumer<Boolean> remember, Consumer<LinearLayout> populate) {
        LinearLayout content=ui.column();
        content.setPadding(ui.dp(12),ui.dp(6),0,ui.dp(14));
        content.setVisibility(expanded?View.VISIBLE:View.GONE);
        NativeDisclosureRow toggle=NativeLocalPresentation.observe(ui,new NativeDisclosureRow(disclosureUi,ui.t(label),symbol,String.valueOf(count),false,true,expanded,()->{}));
        toggle.setTag("wiki:"+label);
        toggle.setContentDescription(NativeLocalPresentation.compose(ui, ui.t(label), " · ", String.valueOf(count)));
        toggle.setOnClickListener(view->{
            boolean next=!toggle.isSelected(); remember.accept(next); toggle.setExpanded(next);
            if(next&&content.getChildCount()==0)populate.accept(content);
            content.setVisibility(next?View.VISIBLE:View.GONE);
        });
        shellPresentation.disclosureLabel(toggle.label); toggle.label.setMinimumHeight(ui.dp(36));
        for (int i = 0; i < toggle.getChildCount(); i++) {
            View child = toggle.getChildAt(i);
            if (child instanceof TextView && child != toggle.label) shellPresentation.text((TextView) child, "text.meta");
        }
        shellPresentation.padding(toggle, 8, 8); shellPresentation.padding(content, 6, 14);
        parent.addView(toggle,new LinearLayout.LayoutParams(-1,-2));
        parent.addView(content,new LinearLayout.LayoutParams(-1,-2));
        if(expanded)populate.accept(content);
    }
    private void showDetail(String detail, Runnable refresh) {
        presentation.userMoved();
        closeNavigation(); closeInspector(); clearDocument();
        mode = detail;
        refreshDetail = refresh;
        renderToolbar();
        refresh.run();
    }
    private void source(NativeWikiModel.Ref ref) {
        showDetail("Evidence", () -> loadSource(ref));
    }
    private void sourceHeader(NativeWikiModel.Ref ref) {
        body.removeAllViews();
        heading(ref.value());
        paragraph(ui.t("Current source file. It may differ from the Wiki source baseline."));
    }
    private void loadSource(NativeWikiModel.Ref ref) {
        int request = ++viewEpoch;
        sourceHeader(ref);
        paragraph(ui.t("Loading…"));
        read.read(url("/source?path=" + android.net.Uri.encode(ref.path)), (file, error) -> {
            if (closed || request != viewEpoch) return;
            sourceHeader(ref);
            if (error != null) { paragraph(readError(error)); return; }
            if (file == null || !file.optString("kind").equals("text")) { paragraph(ui.t("Text preview unavailable")); return; }
            if (file.optBoolean("truncated")) paragraph(ui.t("File preview is truncated"));
            NativeFileSource source = sourceCode(file.optString("path", ref.path), file.optString("content"), ref.line);
            androidx.core.view.OneShotPreDrawListener.add(source, () -> {
                if (!closed && request == viewEpoch) {
                    int top = source.targetTop();
                    if (top >= 0) scroll.scrollTo(0, Math.max(0, source.getParent() instanceof View
                            ? ((View) source.getParent()).getTop() + top - source.targetHeight() * 4 : top));
                }
            });
        });
    }
    private void history() {
        heading(ui.t("Version history"));paragraph(ui.t("Saved Wiki snapshots, independent of source commits."));
        if (bundle.optBoolean("history_incomplete")) paragraph(ui.t("Wiki history is incomplete. Some saved versions are unavailable."));
        if (!revision.isEmpty()) action(ui.t("Back to latest"), () -> openRevision(""));
        JSONArray revisions=bundle.optJSONArray("revisions");if(revisions==null||revisions.length()==0){paragraph(ui.t("No saved versions yet. Update the Wiki to begin recording history."));return;}
        for(int i=0;i<revisions.length();i++){
            JSONObject r=revisions.optJSONObject(i);if(r==null)continue;String id=r.optString("revision_id");
            body.addView(gap(16));heading(r.optString("created_at"));
            String kind=r.optString("kind");
            paragraph(ui.t(kind.equals("revise")?"Revised":kind.equals("create")?"Created":kind.equals("regenerate")?"Regenerated":kind.equals("import")?"Imported":"Updated"));
            paragraph(r.optString("summary"));meta(NativeLocalPresentation.compose(ui, id, " · ", ui.t("Source baseline"), " ", r.optString("source_sha")));
            if(!r.optString("validation").equals("passed"))paragraph(ui.t("Imported snapshot · not validated"));
            revisionContext(r.optJSONObject("revision_context"));
            action(ui.t("Read"), () -> openRevision(id)); body.addView(ui.divider());
        }
        if (revisions.length() > 1) comparisonControls(revisions);
    }
    private void comparisonControls(JSONArray revisions) {
        heading(ui.t("Compare versions"));
        String[] ids = new String[revisions.length()];
        for (int i = 0; i < ids.length; i++) ids[i] = revisions.optJSONObject(i).optString("revision_id");
        String[] selected = {ids[1], ids[0]};
        Button compare = button(ui.t("Compare"), true, () -> compare(selected[0], selected[1]));
        compare.setMinimumHeight(ui.dp(48));
        NativeSelect[] fields = new NativeSelect[2];
        for (int i = 0; i < fields.length; i++) {
            int index = i;
            String label = ui.t(i == 0 ? "From" : "To");
            paragraph(label);
            fields[i] = new NativeSelect(ui, label, selected[i], ids, ids, false, value -> {
                selected[index] = value;
                fields[index].bind(value);
                compare.setEnabled(!selected[0].equals(selected[1]));
            });
            fields[i].setMinimumHeight(ui.dp(48));
            body.addView(fields[i], new LinearLayout.LayoutParams(-1, -2));
            NativeSelect field = fields[i]; shellPresentation.text((TextView) field.getChildAt(0), "text.ui"); shellPresentation.padding(field, 9, 9);
            presentation.paint(field, next -> {
                WebPalette palette = new WebPalette(next.dark);
                field.setBackground(ui.states(palette.input, 9 * NativeTypography.cornerScale(next.preferences.value("layout", "corner_style")), NativeDomainPresentation.color(next, "border"), palette.input, palette.input));
            });
        }
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-2, -2);
        params.gravity = Gravity.END;
        body.addView(compare, params);
    }
    private void revisionContext(JSONObject revisionContext) {
        if(revisionContext==null)return;
        JSONArray requests=revisionContext.optJSONArray("requests");if(requests==null)return;
        disclosure("Revision requests and results","file-text",requests.length(),false,value->{},content->{
            content.addView(label(NativeLocalPresentation.compose(ui, ui.t("Revision task ID"), " · ", revisionContext.optString("id")), "text.meta"));
            String previous=revisionContext.optString("previous_revision_id","");
            if(!previous.isEmpty()&&!previous.equals("null"))content.addView(label(NativeLocalPresentation.compose(ui, ui.t("Previous revision in this task"), " · ", previous), "text.meta"));
            for(int i=0;i<requests.length();i++){
                JSONObject request=requests.optJSONObject(i);if(request==null)continue;
                content.addView(gap(16));
                String status=request.optString("status"),label=status.equals("applied")?"Applied":status.equals("partial")?"Partially applied":status.equals("not_applied")?"Not applied":status.equals("superseded")?"Superseded":"Pending";
                content.addView(label(NativeLocalPresentation.compose(ui, ui.t("Request {number}","number",i+1), " · ", ui.t(label)), "text.heading.sm"));
                if(!request.isNull("context")&&!request.optString("context").isEmpty()){
                    content.addView(label(ui.t("Clarification context"), "text.meta"));
                    content.addView(requestText(request.optString("context"),ui.muted));
                }
                // Render saved requests as selectable plain text; historical
                // links and markup must not become commands or source actions.
                TextView original=requestText(request.optString("text"),ui.text);
                original.setPadding(ui.dp(10),0,ui.dp(10),0); presentation.paint(original, next -> {
                    original.setBackgroundColor(new WebPalette(next.dark).sidebar);
                    original.setPadding(ui.dp(10), shellPresentation.spacing(next, 10), ui.dp(10), shellPresentation.spacing(next, 10));
                });
                content.addView(original,new LinearLayout.LayoutParams(-1,-2));
                String received=request.optString("received_at","");String ref=request.optString("message_ref","");
                if(received.equals("null"))received="";if(ref.equals("null"))ref="";
                if(!received.isEmpty()||!ref.isEmpty())content.addView(label(received+(ref.isEmpty()?"":" · "+ref), "text.meta"));
                content.addView(requestText(request.optString("resolution"),ui.muted));
                JSONArray files=request.optJSONArray("files");
                if(files!=null&&files.length()>0){List<String> names=new ArrayList<>();for(int j=0;j<files.length();j++)names.add(files.optString(j));content.addView(requestText(NativeLocalPresentation.compose(ui, ui.t("Affected documents"), " · ", String.join(", ",names)),ui.muted));}
            }
        });
    }
    private TextView requestText(String text,int color) {
        TextView view=ui.text(text, Math.round(NativeTypography.resolve("text.body", presentation.snapshot().textSize).fontSizeSp), color);
        view.setTextIsSelectable(true); presentation.text(view, "text.body", true); presentation.textColor(view, color == ui.muted ? "muted" : "text");
        shellPresentation.padding(view, 6, 8); return view;
    }
    private void compare(String oldID, String nextID) {
        if (!oldID.equals(nextID)) showDetail("Comparison", () -> loadComparison(oldID, nextID));
    }
    private void comparisonHeader(String oldID, String nextID) {
        body.removeAllViews();
        heading(ui.t("Compare versions"));
        paragraph(oldID + " → " + nextID);
    }
    private void loadComparison(String oldID, String nextID) {
        int request = ++viewEpoch;
        comparisonHeader(oldID, nextID);
        paragraph(ui.t("Loading…"));
        read.read(url("?revision=" + android.net.Uri.encode(oldID)), (older, error) -> {
            if (closed || request != viewEpoch) return;
            if (error != null || older == null) { comparisonHeader(oldID, nextID); paragraph(readError(error)); return; }
            read.read(url("?revision=" + android.net.Uri.encode(nextID)), (newer, failure) -> {
                if (closed || request != viewEpoch) return;
                comparisonHeader(oldID, nextID);
                if (failure != null || newer == null) { paragraph(readError(failure)); return; }
                renderComparison(older, newer);
            });
        });
    }
    private void renderComparison(JSONObject older, JSONObject newer) {
        body.addView(NativeMarkdown.document(presentation.ui, newer.optString("changes"), null, this::openLink));
        Map<String, JSONObject> a = NativeWikiModel.documents(older), b = NativeWikiModel.documents(newer);
        TreeSet<String> paths = new TreeSet<>(a.keySet());
        paths.addAll(b.keySet());
        int count = 0;
        for (String p : paths) {
            String before = a.containsKey(p) ? a.get(p).optString("content") : "";
            String after = b.containsKey(p) ? b.get(p).optString("content") : "";
            if (before.equals(after)) continue;
            count++;
            heading(NativeLocalPresentation.compose(ui, !a.containsKey(p) ? ui.t("Added") : !b.containsKey(p) ? ui.t("Removed") : ui.t("Modified"), " · ", p));
            HorizontalScrollView horizontal = new HorizontalScrollView(ui.context);
            horizontal.addView(new NativeUnifiedDiff(presentation.ui, NativeWikiModel.patch(before, after)));
            body.addView(horizontal, new LinearLayout.LayoutParams(-1, -2));
        }
        paragraph(ui.t("{count} changed documents", "count", count));
        graphDiff(older.optJSONObject("graph"), newer.optJSONObject("graph"));
    }
    private void graphDiff(JSONObject older,JSONObject newer) {
        Map<String,String> a=graphIndex(older),b=graphIndex(newer);TreeSet<String> ids=new TreeSet<>(a.keySet());ids.addAll(b.keySet());List<String> changed=new ArrayList<>();for(String id:ids)if(!Objects.equals(a.get(id),b.get(id)))changed.add(NativeLocalPresentation.compose(ui, !a.containsKey(id)?ui.t("Added"):!b.containsKey(id)?ui.t("Removed"):ui.t("Modified"), " · ", id));heading(ui.t("{count} graph changes","count",changed.size()));for(String text:changed)paragraph(text);
    }
    private static Map<String,String> graphIndex(JSONObject graph) {Map<String,String> result=new TreeMap<>();if(graph!=null)for(Iterator<String> keys=graph.keys();keys.hasNext();){String group=keys.next();JSONArray entries=graph.optJSONArray(group);if(entries!=null)for(int i=0;i<entries.length();i++){JSONObject e=entries.optJSONObject(i);if(e!=null&&!e.optString("id").isEmpty())result.put(group+"/"+e.optString("id"),canonical(e));}}return result;}
    private static String canonical(Object value) {if(value instanceof JSONObject){JSONObject object=(JSONObject)value;TreeMap<String,String> sorted=new TreeMap<>();for(Iterator<String> keys=object.keys();keys.hasNext();){String key=keys.next();sorted.put(key,canonical(object.opt(key)));}return sorted.toString();}if(value instanceof JSONArray){JSONArray array=(JSONArray)value;List<String> list=new ArrayList<>();for(int i=0;i<array.length();i++)list.add(canonical(array.opt(i)));return list.toString();}return String.valueOf(value);}
    private TextView label(String value, String role) {
        TextView view = ui.text(value == null ? "" : value, Math.round(NativeTypography.resolve(role, presentation.snapshot().textSize).fontSizeSp), ui.text);
        shellPresentation.text(view, role); return view;
    }
    private void heading(String text) {
        TextView view = label(text, "text.heading.md"); shellPresentation.padding(view, 12, 10);
        androidx.core.view.ViewCompat.setAccessibilityHeading(view, true); body.addView(view);
    }
    private void paragraph(String text) {
        TextView view = label(text, "text.secondary"); shellPresentation.padding(view, 4, 9); view.setTextIsSelectable(true); body.addView(view);
    }
    private void meta(String text) {
        TextView view = label(text, "text.meta"); shellPresentation.padding(view, 4, 9); view.setTextIsSelectable(true); body.addView(view);
    }
    private Button button(String text, boolean primary, Runnable action) {
        Button button = primary ? ui.button(text, true, action) : ui.quietButton(text, action);
        shellPresentation.target(button); shellPresentation.text(button, "text.ui");
        shellPresentation.padding(button, button.getPaddingTop() / getContext().getResources().getDisplayMetrics().density,
                button.getPaddingBottom() / getContext().getResources().getDisplayMetrics().density);
        presentation.textColor(button, primary ? "onPrimary" : "text");
        presentation.paint(button, next -> {
            WebPalette palette = new WebPalette(next.dark);
            float corner = 8 * NativeTypography.cornerScale(next.preferences.value("layout", "corner_style"));
            button.setBackground(ui.states(primary ? palette.primary : 0, corner, 0, primary ? palette.primaryHover : palette.controlActive, primary ? palette.primary : 0));
        }); return button;
    }
    private View gap(int normal) { View view = ui.space(normal); shellPresentation.gap(view, normal); return view; }
    private void bodyGeometry(NativeAppearanceSnapshot next) {
        boolean centered = body.getGravity() == Gravity.CENTER;
        body.setPadding(ui.dp(centered ? 24 : 20), shellPresentation.spacing(next, centered ? 45 : 24),
                ui.dp(centered ? 24 : 20), shellPresentation.spacing(next, centered ? 45 : 32));
    }
    private void action(String text, Runnable action) { body.addView(button(text, false, action), new LinearLayout.LayoutParams(-1, -2)); }
    private void code(String text) { sourceCode(path, text, 0); }
    private NativeFileSource sourceCode(String path, String text, int line) {
        NativeFileSource source = new NativeFileSource(presentation.ui, path, text, line);
        HorizontalScrollView horizontal = new HorizontalScrollView(ui.context) {
            @Override protected void onScrollChanged(int x, int y, int oldX, int oldY) {
                super.onScrollChanged(x, y, oldX, oldY); source.invalidate();
            }
        };
        horizontal.setFillViewport(true); horizontal.addView(source);
        body.addView(horizontal, new LinearLayout.LayoutParams(-1, -2)); return source;
    }
}
