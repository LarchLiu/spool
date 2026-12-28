package com.cloudgeek.spool.android;

import android.view.Gravity;
import android.view.View;
import android.widget.Button;
import android.widget.HorizontalScrollView;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import java.util.function.Consumer;
import org.json.JSONObject;

/** Inline project file preview; no system AlertDialog, remote HTML document or browser image loader. */
// 预览依赖工作区、文件目标和回调，只通过原生代码构造，不供 XML 反射创建。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeFilePreview extends LinearLayout {
    final LinearLayout header, mode;
    final ScrollView scroll;
    final NativeUi.IconButton download, refresh, close;
    Runnable reload = () -> {};
    final TextView name, size, externalFile;
    final LinearLayout notices;
    private final NativeUi ui;
    private final NativeDocumentPresentation presentation;
    private final NativeImages images;
    private final NativePdfPreview.Factory pdfFactory;
    NativePdfPreview pdf;
    NativeFileBrowser.Read officeReader;
    NativeOfficePreview office;
    private String officeKey = "";
    private String pdfKey = "";
    private final String project, chat;
    private final Consumer<NativeFileTarget> open;
    private final Consumer<String> external;
    private JSONObject file;
    private NativeFileTarget target;
    private boolean rendered, windowSuspended, ancestorSuspended;
    private final NativeIUIContext.Owner intelligentUI;
    private String hostIdentity = "", documentIdentity = "", fileIdentity = "";
    private NativeIUIContext documentContext;
    private String renderedTextIdentity;
    private String imageScope = "";
    String workspacePath = "";

    NativeFilePreview(NativeUi ui, String project, NativeImages images, Consumer<NativeFileTarget> open, Consumer<String> external, Consumer<JSONObject> save, Runnable clear) {
        this(ui, project, "", images, open, external, save, clear);
    }

    NativeFilePreview(NativeUi ui, String project, String chat, NativeImages images, Consumer<NativeFileTarget> open, Consumer<String> external, Consumer<JSONObject> save, Runnable clear) {
        this(ui, project, chat, images, null, open, external, save, clear);
    }

    final NativeDomainPresentation shellPresentation;

    NativeFilePreview(NativeUi parent, String project, String chat, NativeImages images, NativePdfPreview.Factory pdfFactory, Consumer<NativeFileTarget> open, Consumer<String> external, Consumer<JSONObject> save, Runnable clear) {
        super(parent.context);
        shellPresentation = new NativeDomainPresentation(parent, this);
        NativeUi ui = shellPresentation.ui;
        this.ui = ui; this.project = project; this.chat = chat; this.images = images; this.pdfFactory = pdfFactory; this.open = open; this.external = external;
        intelligentUI = new NativeIUIContext.Owner(ui.context);
        setOrientation(VERTICAL);
        setContentDescription(ui.t("File preview"));
        header = ui.row();
        header.setPadding(ui.dp(14), ui.dp(6), ui.dp(8), ui.dp(6)); NativeDomainPresentation.bindPadding(ui, header, 6, 6);
        header.setBackgroundColor(ui.soft);
        android.widget.ImageView icon = ui.decorativeIcon("file", 14);
        icon.setImageTintList(android.content.res.ColorStateList.valueOf(ui.text));
        header.addView(icon);
        name = ui.text("", 12, ui.text); name.setSingleLine(true); name.setEllipsize(android.text.TextUtils.TruncateAt.END);
        LayoutParams label = new LayoutParams(0, -2, 1); label.setMarginStart(ui.dp(6)); label.setMarginEnd(ui.dp(6));
        header.addView(name, label);
        externalFile = ui.text(ui.t("External file"), 10, ui.muted); header.addView(externalFile);
        size = ui.text("", 10, ui.muted);
        LayoutParams sizeParams = new LayoutParams(-2, -2); sizeParams.setMarginStart(ui.dp(6)); sizeParams.setMarginEnd(ui.dp(6)); header.addView(size, sizeParams);
        download = ui.icon("download", 14, ui.t("Download file"), () -> { if (file != null) save.accept(file); });
        refresh = ui.icon("refresh", 14, ui.t("Refresh file preview"), () -> reload.run());
        close = ui.icon("close", 15, ui.t("Close file preview"), () -> { releaseDocuments(); clear.run(); });
        header.addView(download); header.addView(refresh); header.addView(close); addView(header);
        mode = ui.row(); mode.setPadding(ui.dp(12), ui.dp(8), ui.dp(12), ui.dp(8)); NativeDomainPresentation.bindPadding(ui, mode, 8, 8); addView(mode);
        scroll = new NativeDocumentScroll(ui.context); scroll.setFillViewport(false); scroll.setVerticalScrollBarEnabled(false);
        addView(scroll, new LayoutParams(-1, 0, 1));
        notices = ui.column(); addView(notices);
        presentation = new NativeDocumentPresentation(ui, this, scroll);
        shellPresentation.text(name, "text.ui"); shellPresentation.text(externalFile, "text.meta"); shellPresentation.text(size, "text.meta");
        shellPresentation.padding(header, 6, 6); shellPresentation.padding(mode, 8, 8);
        shellPresentation.paint(header, next -> header.setBackgroundColor(next.palette.soft));
    }

    void identity(String identity) {
        String next = identity == null ? "" : identity;
        if (hostIdentity.equals(next)) return;
        hostIdentity = next; clearIntelligentUI(); rendered = false; file = null; fileIdentity = "";
        renderContent();
    }
    private void clearIntelligentUI() {
        // 已撤销的互动子树不能被相同正文复用；普通文本没有宿主状态需要重建。
        if (documentContext != null) renderedTextIdentity = null;
        intelligentUI.reset(); documentContext = null; documentIdentity = "";
    }
    private String identity(JSONObject value, NativeFileTarget selected) {
        return new org.json.JSONArray().put(hostIdentity).put(project).put(chat).put(workspacePath)
                .put(value == null ? selected == null ? "" : selected.path : value.optString("path")).toString();
    }
    private NativeIUIContext documentContext() {
        // 完整正文只参与文档身份；块身份仍由 Markdown 的稳定序号分配。
        String identity = new org.json.JSONArray().put(fileIdentity).put(file.optString("content")).toString();
        if (!documentIdentity.equals(identity)) {
            intelligentUI.identity(identity); documentIdentity = identity;
            documentContext = intelligentUI.scope("doc", false, true, identity);
        }
        return documentContext;
    }
    void bind(JSONObject file, NativeFileTarget target, String error) {
        bind(file, target, error, "");
    }

    void bind(JSONObject file, NativeFileTarget target, String error, String imageScope) {
        String identity = identity(file, target);
        if (!fileIdentity.equals(identity)) { rendered = false; clearIntelligentUI(); }
        fileIdentity = identity;
        String document = file == null ? "" : new org.json.JSONArray().put(fileIdentity).put(file.optString("content")).toString();
        if (!documentIdentity.isEmpty() && !documentIdentity.equals(document)) clearIntelligentUI();
        this.imageScope = imageScope;
        this.file = file; this.target = target;
        if (file == null || file.optBoolean("truncated")) clearIntelligentUI();
        String title = file == null ? target == null ? "" : target.path.substring(target.path.lastIndexOf('/') + 1) : file.optString("name");
        name.setText(NativeLocalPresentation.compose(ui, title, file != null && target != null && target.line > 0 ? ":" + target.line : "")); download.setVisibility(file == null ? GONE : VISIBLE);
        size.setVisibility(file == null ? GONE : VISIBLE);
        externalFile.setVisibility(file != null && file.optBoolean("external") ? VISIBLE : GONE);
        name.setContentDescription(target == null ? title : (file == null ? target.path : file.optString("path")) + (target.line > 0 ? ":" + target.line : ""));
        if (file != null) {
            size.setText(NativeFileModel.size(file.optLong("size")));
        }
        notices.removeAllViews();
        scroll.setVisibility(file == null ? GONE : VISIBLE);
        if (!error.isEmpty()) notices.addView(notice(ui, error));
        if (file != null && file.optString("kind").equals("text") && file.optBoolean("truncated"))
            notices.addView(notice(ui, ui.t("Preview truncated. Download the full file to see all content.")));
        renderContent();
    }

    private void renderContent() {
        String preview = file == null ? "" : NativeFileModel.previewKind(file);
        // 同文件选择和刷新会重复绑定旧正文，不能移除输入框、块内 Source 状态或阅读位置。
        // 图片请求序号不属于文本身份；Source 的新行定位和互动权限变化仍需重新渲染。
        boolean markdownPreview = rendered && preview.equals("markdown");
        String textIdentity = file != null && file.optString("kind").equals("text") && !preview.equals("pdf")
                ? new org.json.JSONArray().put(fileIdentity).put(preview).put(file.optString("content"))
                        .put(file.optBoolean("truncated")).put(rendered)
                        .put(markdownPreview || target == null ? 0 : target.line)
                        .put(markdownPreview && (windowSuspended || ancestorSuspended)).toString()
                : null;
        if (textIdentity != null && textIdentity.equals(renderedTextIdentity)) return;
        presentation.userMoved();
        renderedTextIdentity = textIdentity;
        mode.removeAllViews(); scroll.removeAllViews();
        mode.setVisibility(GONE);
        if (file == null) { releaseDocuments(); return; }
        if (!preview.equals("markdown")) clearIntelligentUI();
        if ((preview.equals("word") || preview.equals("spreadsheet")) && officeReader != null) {
            releasePdf(); scroll.setVisibility(GONE);
            String key = file.optString("path") + "\n" + imageScope;
            if (office == null || office.closed() || !key.equals(officeKey)) {
                releaseOffice(); officeKey = key;
                office = new NativeOfficePreview(ui, officeReader, NativeFileData.filePath(project,chat,file.optString("path"),"",workspacePath));
                addView(office,indexOfChild(scroll),new LayoutParams(-1,0,1));
            }
            return;
        }
        releaseOffice();
        if (preview.equals("pdf") && pdfFactory != null) {
            scroll.setVisibility(GONE);
            String key = file.optString("path") + "\n" + imageScope;
            if (pdf == null || pdf.closed() || !key.equals(pdfKey)) {
                releasePdf(); pdfKey = key;
                // Use the existing bounded binary transport, including on older service hosts.
                pdf = pdfFactory.create(ui, NativeFileData.filePath(project, chat, file.optString("path"), "download", workspacePath));
                addView(pdf, indexOfChild(scroll), new LayoutParams(-1, 0, 1));
            }
            return;
        }
        releasePdf(); scroll.setVisibility(VISIBLE);
        // HTML source remains native/selectable; arbitrary CSS/HTML is never put in a WebView.
        if (preview.equals("markdown")) {
            mode.setVisibility(VISIBLE);
            String[] labels = {ui.t("Source"), ui.t("Preview")};
            for (int i = 0; i < labels.length; i++) {
                boolean next = i == 1;
                Button button = ui.button(labels[i], false, () -> { rendered = next; renderContent(); });
                shellPresentation.tab(button); shellPresentation.padding(button, 4, 4);
                button.setPadding(ui.dp(9), ui.dp(4), ui.dp(9), ui.dp(4)); NativeDomainPresentation.bindPadding(ui, button, 4, 4);
                button.setBackground(ui.states(rendered == next ? ui.selected : 0, 5, 0, ui.controlHover, 0)); NativeDomainPresentation.bindBackground(ui, button, () -> ui.states(rendered == next ? ui.selected : 0, NativeDomainPresentation.corner(ui, 5), 0, ui.controlHover, 0));
                button.setSelected(rendered == next);
                LayoutParams params = new LayoutParams(-2, -2); if (i > 0) params.setMarginStart(ui.dp(3));
                mode.addView(button, params);
            }
        }
        if (file.optString("kind").equals("text")) {
            if (rendered && preview.equals("markdown")) {
                NativeIUIContext context = file.optBoolean("truncated") || windowSuspended || ancestorSuspended ? null : documentContext();
                View markdown = NativeMarkdown.readingFilePreview(presentation.ui, file.optString("content"), context, address -> {
                    NativeFileTarget link = NativeFileTarget.parse(address, file.optString("path"));
                    if (link != null) open.accept(link);
                    else if (NativeExternalLink.allowed(address)) external.accept(address);
                });
                scroll.addView(markdown, new ScrollView.LayoutParams(-1, -2));
            } else {
                NativeFileSource source = new NativeFileSource(presentation.ui, file.optString("path"), file.optString("content"), target == null ? 0 : target.line);
                HorizontalScrollView horizontal = new HorizontalScrollView(ui.context) {
                    @Override protected void onScrollChanged(int x, int y, int previousX, int previousY) { super.onScrollChanged(x, y, previousX, previousY); source.invalidate(); }
                };
                horizontal.setFillViewport(true); horizontal.setHorizontalScrollBarEnabled(false);
                horizontal.addView(source, new HorizontalScrollView.LayoutParams(-2, -2));
                scroll.addView(horizontal, new ScrollView.LayoutParams(-1, -2));
                source.post(() -> { int top = source.targetTop(); if (top >= 0) scroll.scrollTo(0, Math.max(0, top - (scroll.getHeight() - source.targetHeight()) / 2)); });
            }
        } else if (file.optString("kind").equals("image")) {
            LinearLayout wrapper = ui.column(); wrapper.setGravity(Gravity.CENTER_HORIZONTAL); wrapper.setPadding(ui.dp(14), ui.dp(14), ui.dp(14), ui.dp(14)); NativeDomainPresentation.bindPadding(ui, wrapper, 14, 14);
            NativeContainedImage image = new NativeContainedImage(ui, false); image.setContentDescription(file.optString("name"));
            wrapper.addView(image, new LayoutParams(-2, -2)); scroll.addView(wrapper, new ScrollView.LayoutParams(-1, -2));
            String address = NativeFileData.imageAction(project, chat, file, "image", workspacePath);
            NativeImageResource resource = NativeImageResource.source(file.optString("name"), address);
            if (images != null && resource != null) resource.load(images, image, imageScope, 2048, error -> {
                if (error != null && image.isAttachedToWindow()) {
                    wrapper.removeAllViews(); wrapper.addView(empty(ui, ui.t(NativeImageFailure.message(error))));
                    wrapper.addView(NativeDomainPresentation.button(ui, ui.t("Retry"), false, () -> reload.run()));
                }
            });
        } else scroll.addView(empty(ui, ui.t("This file has no text preview. Download it to open locally.")));
        scroll.scrollTo(0, 0);
    }

    void releasePdf() {
        if (pdf != null) { pdf.close(); removeView(pdf); pdf = null; }
        pdfKey = "";
    }

    private void releaseOffice() { if (office != null) { office.close(); removeView(office); office=null; } officeKey=""; }
    void refreshDocuments() { releasePdf(); releaseOffice(); }
    void releaseDocuments() { clearIntelligentUI(); refreshDocuments(); }
    @Override protected void onWindowVisibilityChanged(int visibility) {
        super.onWindowVisibilityChanged(visibility);
        if (intelligentUI == null) return;
        boolean suspended = visibility != VISIBLE;
        if (windowSuspended == suspended) return;
        windowSuspended = suspended;
        if (suspended) clearIntelligentUI();
        if (file != null && rendered && NativeFileModel.previewKind(file).equals("markdown")) renderContent();
    }
    private boolean hiddenByAncestor() {
        for (View view = this; ; ) {
            if (view.getVisibility() != VISIBLE) return true;
            if (!(view.getParent() instanceof View)) return false;
            view = (View) view.getParent();
        }
    }
    @Override protected void onVisibilityChanged(View changedView, int visibility) {
        super.onVisibilityChanged(changedView, visibility);
        // View 构造期间也可能回调，完整初始化前不读取文档或重建子树。
        if (intelligentUI == null || scroll == null || notices == null) return;
        boolean suspended = hiddenByAncestor();
        if (ancestorSuspended == suspended) return;
        ancestorSuspended = suspended;
        if (suspended) clearIntelligentUI();
        if (file != null && rendered && NativeFileModel.previewKind(file).equals("markdown")) renderContent();
    }
    @Override protected void onAttachedToWindow() {
        super.onAttachedToWindow();
        boolean suspended = hiddenByAncestor();
        boolean changed = ancestorSuspended != suspended || windowSuspended != (getWindowVisibility() != VISIBLE);
        ancestorSuspended = suspended; windowSuspended = getWindowVisibility() != VISIBLE;
        if (ancestorSuspended || windowSuspended) clearIntelligentUI();
        if (changed && file != null) renderContent();
    }
    @Override protected void onDetachedFromWindow() { windowSuspended = true; releaseDocuments(); super.onDetachedFromWindow(); }

    static TextView empty(NativeUi ui, String value) {
        TextView text = NativeDomainPresentation.label(ui, value, "text.secondary", 12, ui.muted);
        text.setPadding(ui.dp(16), ui.dp(16), ui.dp(16), ui.dp(16)); NativeDomainPresentation.bindPadding(ui, text, 16, 16); return text;
    }
    static TextView notice(NativeUi ui, String value) {
        TextView text = NativeDomainPresentation.label(ui, value, "text.secondary", 12, ui.noticeText);
        text.setPadding(ui.dp(14), ui.dp(9), ui.dp(14), ui.dp(9)); NativeDomainPresentation.bindPadding(ui, text, 9, 9); text.setBackgroundColor(ui.noticeBg);
        NativeDomainPresentation.bindPadding(ui, text, 9, 9);
        var owner = NativeDomainPresentation.find(ui); if (owner != null) owner.paint(text, next -> text.setBackgroundColor(next.palette.noticeBg));
        text.setAccessibilityLiveRegion(ACCESSIBILITY_LIVE_REGION_POLITE); return text;
    }
}
