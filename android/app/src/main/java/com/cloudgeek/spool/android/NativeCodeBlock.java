package com.cloudgeek.spool.android;

import android.content.ClipData;
import android.content.ClipboardManager;
import android.graphics.Typeface;
import android.text.TextUtils;
import android.view.View;
import android.widget.HorizontalScrollView;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.TextView;

/** Selectable Markdown code with a fixed language/copy header outside the scroll area. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeCodeBlock extends NativeSurface implements NativeMarkdownFlowBox {
    interface Copy { void write(String text); }
    final TextView language, code;
    final NativeUi.IconButton copy;
    final NativeUi.IconButton sourceToggle, enlarge;
    final HorizontalScrollView scroll;
    private final NativeUi ui;
    private final LinearLayout header;
    private final int containerSize;
    private final Runnable reset;
    private String source = "";
    private String syntaxLanguage = "";
    private NativeSyntax.Binding syntaxBinding;
    private boolean syntaxDark;
    private float presentationSize = -1;
    private WebPalette codeChrome;
    private NativeMermaid mermaid;
    private boolean diagram, sourceVisible, diagramReady;
    private int diagramHeight;
    NativeMermaidPreview preview;
    private boolean showingFeedback;
    private final ImageView sourceIcon;
    private NativeIUIContext intelligentUI;
    private String intelligentBlockId = "", submittedSource, interactiveFailure = "";
    private NativeIUIHost.Subscription subscription;
    private NativeIUIRenderer interactive;
    private TextView interactiveError, interactiveNotice;
    private android.widget.Button interactiveRetry;
    private boolean interactiveKind, interactivePending, submittedPending, interactiveReady, interactiveHalted, interactiveRetryable = true;
    private int interactiveRevision, subscriptionEpoch, requiredRevision;
    private boolean viewportParked, recyclerRow, needsPreviewMeasure;
    private int parkedHeight;
    /** 仅保存测量值，不保留 View、guest 或事件处理器；随逻辑块而非 Recycler holder 存活。 */
    static final class Measurement {
        private String scope = "", block = "", source = "", locale = "";
        private float density, scaledDensity;
        private int width, height;
        void bind(NativeIUIContext context, String block, String source, NativeUi ui) {
            android.util.DisplayMetrics metrics = ui.context.getResources().getDisplayMetrics();
            String scope = context == null ? "" : context.scopeId;
            if (!this.scope.equals(scope) || !this.block.equals(block) || !this.source.equals(source)
                    || !locale.equals(ui.locale) || density != metrics.density || scaledDensity != metrics.scaledDensity) {
                width = height = 0;
            }
            this.scope = scope; this.block = block; this.source = source; locale = ui.locale;
            density = metrics.density; scaledDensity = metrics.scaledDensity;
        }
        int height(int width) { return this.width == width ? height : 0; }
        void record(int width, int height) { this.width = width; this.height = height; }
    }
    private Measurement measurement = new Measurement();
    private final android.graphics.Rect viewport = new android.graphics.Rect();
    private final android.view.ViewTreeObserver.OnPreDrawListener visibilityCheck = () -> { reconcileViewport(); return true; };

    NativeCodeBlock(NativeUi ui, int color, int containerSize) {
        this(ui, color, containerSize, value -> {
            ClipboardManager clipboard = (ClipboardManager) ui.context.getSystemService(android.content.Context.CLIPBOARD_SERVICE);
            if (clipboard == null) throw new IllegalStateException("Clipboard unavailable");
            clipboard.setPrimaryClip(ClipData.newPlainText(ui.t("Copy code"), value));
        });
    }

    NativeCodeBlock(NativeUi ui, int color, int containerSize, Copy writer) {
        // 复用抗锯齿内圆角遮罩，防止源码、图表或交互内容的矩形背景盖住外框。
        super(ui, ui.input, ui.borderStrong, 10, 0, 0, 0); this.ui = ui; this.containerSize = containerSize;
        setOrientation(VERTICAL);
        setPadding(ui.dp(1), ui.dp(1), ui.dp(1), ui.dp(1));
        header = ui.row();
        header.setPadding(ui.dp(12), ui.dp(7), ui.dp(12), 0);
        ImageView icon = new ImageView(ui.context); sourceIcon = icon;
        icon.setImageDrawable(NativeIcons.drawable(ui.context, "code-xml", ui.muted, ui.dp(14)));
        icon.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
        header.addView(icon, new LayoutParams(ui.dp(14), ui.dp(14)));
        language = ui.text("", 12, ui.muted);
        language.setSingleLine(); language.setEllipsize(TextUtils.TruncateAt.END);
        ui.preciseText(language); ui.fixedLineHeight(language, 1.5f);
        LayoutParams labelParams = new LayoutParams(0, -2, 1);
        labelParams.setMarginStart(ui.dp(8)); labelParams.setMarginEnd(ui.dp(8));
        header.addView(language, labelParams);
        sourceToggle = ui.icon("code-xml", 13, ui.t("Source"), () -> {
            viewportParked = false; parkedHeight = 0; setMinimumHeight(0);
            sourceVisible = !sourceVisible;
            if (interactiveKind) { if (sourceVisible) releaseInteractive(); else startInteractive(); displayInteractive(); }
            else displayDiagram();
            if (interactiveKind && interactiveHalted) showInteractiveError(interactiveFailure);
        });
        enlarge = ui.icon("maximize-2", 13, ui.t("Enlarge diagram"), () -> {
            if (preview != null && preview.isShowing()) return;
            preview = new NativeMermaidPreview(ui); preview.bind(source); preview.show();
        });
        for (NativeUi.IconButton control : new NativeUi.IconButton[] {sourceToggle, enlarge}) {
            control.setBackground(ui.states(0, 6, 0, ui.soft, 0));
            int gap = ui.dp(28) - ui.dp(13);
            control.setPadding(gap / 2, gap / 2, gap - gap / 2, gap - gap / 2);
            control.setVisibility(GONE);
            LayoutParams params = new LayoutParams(ui.dp(28), ui.dp(28));
            if (control == enlarge) params.setMarginStart(ui.dp(8));
            header.addView(control, params);
        }
        android.graphics.drawable.StateListDrawable toggleBackground = new android.graphics.drawable.StateListDrawable();
        toggleBackground.addState(new int[] {android.R.attr.state_selected}, ui.shape(ui.soft, 6, 0));
        toggleBackground.addState(new int[0], ui.states(0, 6, 0, ui.soft, 0)); sourceToggle.setBackground(toggleBackground);
        sourceToggle.setImageTintList(new android.content.res.ColorStateList(new int[][] {new int[] {android.R.attr.state_selected}, new int[0]},
                new int[] {ui.text, ui.muted}));
        copy = ui.icon("copy", 13, ui.t("Copy code"), () -> {});
        copy.setBackground(ui.states(0, 6, 0, ui.soft, 0));
        copyPadding();
        header.addView(copy, new LayoutParams(ui.dp(28), ui.dp(28)));
        addView(header, new LayoutParams(-1, -2));
        reset = () -> { if (showingFeedback) feedback("copy", "Copy code", false); };
        copy.setOnClickListener(view -> {
            try { writer.write(source); feedback("check", "Code copied", true); }
            catch (RuntimeException error) { feedback("circle-alert", "Could not copy code", true); }
            copy.removeCallbacks(reset); copy.postDelayed(reset, 2000);
        });
        code = ui.text("", 12, color);
        code.setTypeface(Typeface.MONOSPACE); ui.preciseText(code);
        code.setTextIsSelectable(true); code.setHorizontallyScrolling(true);
        // Match the CSS pre's tab grid and line strut around its 12px code text.
        ui.fixedLineHeight(code, containerSize * 1.65f / 12);
        code.setPadding(ui.dp(16), ui.dp(8), ui.dp(16), ui.dp(14));
        scroll = new HorizontalScrollView(ui.context);
        scroll.setHorizontalScrollBarEnabled(false);
        scroll.addView(code, new android.widget.FrameLayout.LayoutParams(-2, -2));
        scroll.setTag("markdown:pre");
        addView(scroll, new LayoutParams(-1, -2));
        copy.setEnabled(false); syntaxDark = ui.dark;
        NativeCodePresentation.bind(ui, this, this::presentation);
    }

    private void presentation(NativeAppearanceSnapshot snapshot) {
        float size = NativeCodePresentation.sizePx(code, snapshot);
        boolean metrics = presentationSize != size;
        boolean dark = NativeCodePresentation.dark(snapshot);
        if (metrics) {
            NativeCodePresentation.beforeReflow(ui);
            presentationSize = size; NativeCodePresentation.text(ui, code, snapshot);
            requestLayout();
        }
        NativeDiffPalette palette = NativeCodePresentation.diff(snapshot);
        NativeSourcePalette sourcePalette = NativeCodePresentation.source(snapshot);
        WebPalette chrome = codeChrome = snapshot.palette;
        updateAppearance(chrome.input, chrome.borderStrong, 10, chrome.shadow);
        // 宿主外壳跟随主题；正文的背景、前景与选区仍整套服从 code_theme。
        scroll.setBackgroundColor(palette.bg);
        code.setTextColor(sourcePalette.foreground); code.setHighlightColor(sourcePalette.selection);
        if (interactive != null) interactive.setBackgroundColor(chrome.surface);
        if (interactiveNotice != null) interactiveNotice.setTextColor(chrome.muted);
        if (interactiveError != null) {
            interactiveError.setTextColor(chrome.error);
            interactiveError.setBackgroundColor(chrome.errorBg);
        }
        language.setTextColor(chrome.muted);
        sourceIcon.setImageTintList(android.content.res.ColorStateList.valueOf(chrome.muted));
        for (NativeUi.IconButton control : new NativeUi.IconButton[] {copy, sourceToggle, enlarge}) {
            control.setImageTintList(android.content.res.ColorStateList.valueOf(chrome.muted));
            control.setBackground(ui.states(0, 6, 0, chrome.soft, 0));
        }
        android.graphics.drawable.StateListDrawable toggle = new android.graphics.drawable.StateListDrawable();
        toggle.addState(new int[] {android.R.attr.state_selected}, ui.shape(chrome.selected, 6, 0));
        toggle.addState(new int[0], ui.states(0, 6, 0, chrome.soft, 0));
        sourceToggle.setBackground(toggle);
        sourceToggle.setImageTintList(new android.content.res.ColorStateList(new int[][] {new int[] {android.R.attr.state_selected}, new int[0]},
                new int[] {chrome.text, chrome.muted}));
        if (syntaxDark != dark) {
            syntaxDark = dark;
            if (syntaxBinding != null) { syntaxBinding.close(); syntaxBinding = null; }
            NativeSyntax.clearSpans(code.getText()); code.invalidate(); reconcileSyntax();
        }
    }

    void bindIntelligentUI(NativeIUIContext context, String blockId, boolean pending) {
        bindIntelligentUI(context, blockId, pending, null);
    }
    void bindIntelligentUI(NativeIUIContext context, String blockId, boolean pending, Measurement saved) {
        if (!(context == null ? intelligentUI == null : context.sameScope(intelligentUI)) || !intelligentBlockId.equals(blockId)) {
            releaseInteractive(); sourceVisible = false; interactiveHalted = false; interactiveRetryable = true; interactiveFailure = ""; viewportParked = false; parkedHeight = 0; setMinimumHeight(0);
            measurement = new Measurement();
        }
        recyclerRow = saved != null;
        if (!recyclerRow || pending) releaseParkedRenderer();
        if (saved != null) measurement = saved;
        intelligentUI = context; intelligentBlockId = blockId; interactivePending = pending;
    }

    void bind(String info, String literal) {
        String token = languageToken(info);
        diagram = token.equalsIgnoreCase("mermaid");
        boolean interactiveUi = isInteractiveUi(token);
        interactiveKind = interactiveUi && intelligentUI != null && intelligentUI.valid();
        if (!interactiveKind) releaseInteractive();
        int headerColor = interactiveUi ? androidx.core.graphics.ColorUtils.blendARGB(codeChrome.muted, codeChrome.text, .4f) : codeChrome.muted;
        language.setTextColor(headerColor);
        sourceIcon.setImageDrawable(NativeIcons.drawable(ui.context, interactiveUi ? "mouse-pointer-click" : "code-xml", headerColor, ui.dp(14)));
        sourceToggle.setVisibility(diagram || interactiveKind ? VISIBLE : GONE);
        enlarge.setVisibility(diagram ? VISIBLE : GONE);
        ((LayoutParams) copy.getLayoutParams()).setMarginStart(diagram || interactiveKind ? ui.dp(8) : 0);
        if (!diagram && !interactiveKind) sourceVisible = false;
        String label = interactiveKind ? ui.t(intelligentUI.sourceKind.equals("doc") ? "Interactive component · Document" : "Interactive component · AI generated") : interactiveUi
                ? ui.t("Interactive component · Source only")
                : (plainLanguage(token) ? ui.t("Plain text") : token);
        if (!language.getText().toString().equals(label)) language.setText(label);
        if (literal.endsWith("\n")) literal = literal.substring(0, literal.length() - 1);
        boolean changed = !source.equals(literal);
        if (changed) {
            releaseParkedRenderer();
            source = literal;
            NativeCodeTabs.setText(code, source);
            copy.removeCallbacks(reset); reset.run();
        }
        String syntaxToken = interactiveUi ? "jsx" : token;
        if (changed || !syntaxLanguage.equals(syntaxToken)) {
            if (syntaxBinding != null) syntaxBinding.close();
            syntaxBinding = null; syntaxLanguage = syntaxToken;
            NativeSyntax.clearSpans(code.getText()); code.invalidate();
        }
        measurement.bind(intelligentUI, intelligentBlockId, source, ui);
        if (diagram && !source.isEmpty()) {
            if (mermaid == null) {
                mermaid = new NativeMermaid(ui, (state, height) -> {
                    diagramReady = state == NativeMermaid.State.READY; diagramHeight = height; displayDiagram();
                });
                addView(mermaid, new LayoutParams(-1, 0));
            }
            mermaid.bind(source);
        } else if (mermaid != null) {
            removeView(mermaid); mermaid = null;
            scroll.setVisibility(VISIBLE);
        }
        sourceToggle.setEnabled(!source.isEmpty()); enlarge.setEnabled(!source.isEmpty());
        if (preview != null && preview.isShowing()) {
            if (diagram && !source.isEmpty()) preview.bind(source);
            else preview.dismiss();
        }
        copy.setEnabled(!source.isEmpty());
        if (interactiveKind) { reconcileViewport(); displayInteractive(); }
        else { viewportParked = false; parkedHeight = 0; setMinimumHeight(0); }
        reconcileSyntax();
    }

    private void reconcileSyntax() {
        boolean needed = !interactiveKind || sourceVisible || interactiveHalted;
        if (!needed && syntaxBinding != null) { syntaxBinding.close(); syntaxBinding = null; }
        if (needed && syntaxBinding == null && ui.syntax != null && !plainLanguage(syntaxLanguage) && !source.isEmpty())
            syntaxBinding = ui.syntax.bindCode(code, syntaxLanguage, source, syntaxDark);
    }

    private void startInteractive() {
        if (!interactiveKind || interactiveHalted || viewportParked || sourceVisible || intelligentUI == null || !intelligentUI.valid() || !isAttachedToWindow() || !isShown() || getWindowVisibility() != VISIBLE) return;
        if (interactive == null) {
            interactive = new NativeIUIRenderer(ui, (handler, args) -> subscription == null ? -1 : subscription.dispatch(handler, args));
            interactive.setPadding(ui.dp(14), ui.dp(14), ui.dp(14), ui.dp(14));
            interactive.setBackgroundColor(codeChrome.surface);
            addView(interactive, new LayoutParams(-1, -2));
        }
        if (subscription == null) {
            // Entry 在完全回收后可从首修订重建，旧订阅的接受门槛不能带入新会话。
            requiredRevision = 0;
            NativeIUIContext bound = intelligentUI; int epoch = ++subscriptionEpoch;
            subscription = bound.owner.host().subscribe(bound.scopeId, intelligentBlockId, response -> {
                if (!bound.sameScope(intelligentUI) || epoch != subscriptionEpoch || subscription == null || !bound.valid()) return;
                String type = response.optString("type");
                if (type.equals("render") && response.optInt("revision", 0) < requiredRevision) return;
                String notice = response.optString("notice");
                if (!notice.isEmpty()) showInteractiveNotice(ui.t(notice));
                org.json.JSONArray conflicts = response.optJSONArray("defaultConflicts");
                if (conflicts != null && conflicts.length() > 0) showInteractiveNotice(ui.t("Conflicting useValue initial values for {count} shared keys. The saved values were kept.", "count", conflicts.length()));
                boolean rendered;
                try { rendered = interactive.handle(response); }
                catch (IllegalArgumentException invalid) {
                    interactiveHalted = true; releaseInteractive();
                    showInteractiveError(ui.t("Interactive component could not render")); displayInteractive(); return;
                }
                if (rendered) {
                    // 离屏期间若按旧高度占位（例如撤掉过冲突提示），新树必须能恢复真实高度。
                    if (!interactiveReady && needsPreviewMeasure) requestLayout();
                    interactiveReady = true; interactive.setEnabled(true); showInteractiveError("");
                    if (notice.isEmpty() && (conflicts == null || conflicts.length() == 0)) showInteractiveNotice("");
                }
                else if (type.equals("error") || type.equals("boot_error")) {
                    showInteractiveNotice(""); interactiveRetryable = response.optBoolean("retryable", true);
                    if (response.optBoolean("hard") || !interactivePending && !response.has("ackSeq") && !response.optBoolean("committed") || type.equals("boot_error")) {
                        interactiveHalted = true; releaseInteractive();
                    }
                    showInteractiveError(ui.t("Interactive component could not render") + " · " + response.optString("message"));
                }
                displayInteractive();
            });
            submittedSource = null;
            // 首次挂载立即提示；仅在原行快速返回时，给新实例留出一小段确认时间。
            if (interactive.isParked()) {
                remountNotice = () -> {
                    if (epoch != subscriptionEpoch || !bound.valid() || interactiveReady) return;
                    showInteractiveNotice(ui.t("Generating interactive component…"));
                    displayInteractive();
                };
                postDelayed(remountNotice, 150);
            } else showInteractiveNotice(ui.t("Generating interactive component…"));
        }
        if (!source.equals(submittedSource) || interactivePending != submittedPending) {
            boolean invalidate = submittedSource != null && (!source.startsWith(submittedSource) || submittedPending && !interactivePending);
            if (invalidate) interactive.setEnabled(false);
            submittedSource = source; submittedPending = interactivePending;
            interactiveRevision = subscription.update(source, interactivePending);
            if (invalidate) requiredRevision = interactiveRevision;
        }
    }
    private Runnable remountNotice;
    private void cancelRemountNotice() {
        if (remountNotice != null) { removeCallbacks(remountNotice); remountNotice = null; }
    }
    private void showInteractiveNotice(String message) {
        cancelRemountNotice();
        if (interactiveNotice == null && !message.isEmpty()) {
            interactiveNotice = ui.text("", 12, ui.muted); interactiveNotice.setPadding(ui.dp(12), ui.dp(6), ui.dp(12), ui.dp(6));
            interactiveNotice.setAccessibilityLiveRegion(ACCESSIBILITY_LIVE_REGION_POLITE); addView(interactiveNotice);
        }
        if (interactiveNotice != null) {
            if (!TextUtils.equals(interactiveNotice.getText(), message)) interactiveNotice.setText(message);
            interactiveNotice.setVisibility(message.isEmpty() ? GONE : VISIBLE);
        }
    }
    private void showInteractiveError(String message) {
        interactiveFailure = message;
        if (interactiveError == null && !message.isEmpty()) {
            interactiveError = ui.text("", 12, codeChrome.error);
            interactiveError.setBackgroundColor(codeChrome.errorBg);
            interactiveError.setPadding(ui.dp(12), ui.dp(8), ui.dp(12), ui.dp(8));
            interactiveError.setAccessibilityLiveRegion(ACCESSIBILITY_LIVE_REGION_POLITE); addView(interactiveError);
        }
        if (interactiveError != null) {
            if (!TextUtils.equals(interactiveError.getText(), message)) interactiveError.setText(message);
            interactiveError.setVisibility(message.isEmpty() ? GONE : VISIBLE);
        }
        if (interactiveRetry == null && !message.isEmpty()) {
            interactiveRetry = ui.quietButton(ui.t("Retry"), () -> {
                if (intelligentUI == null || !intelligentUI.valid()) return;
                releaseInteractive(); interactiveHalted = false; interactiveFailure = ""; sourceVisible = false;
                intelligentUI.owner.host().retry(intelligentUI.scopeId, intelligentBlockId);
                startInteractive(); displayInteractive();
            });
            addView(interactiveRetry, new LayoutParams(-2, -2));
        }
        if (interactiveRetry != null) interactiveRetry.setVisibility(message.isEmpty() || !interactiveRetryable ? GONE : VISIBLE);
    }
    private void displayInteractive() {
        boolean preview = interactiveKind && !sourceVisible && !interactiveHalted;
        boolean visible = preview && interactiveReady;
        // 首次生成也不测量整段 JSX；错误和显式 Source 模式仍显示真实原文。
        scroll.setVisibility(preview ? GONE : VISIBLE);
        if (interactive != null) {
            // 真正要显示提示时才让出空间，避免提示排在不可见的旧树下方。
            boolean reserve = preview && interactive.isParked() && (interactiveNotice == null || interactiveNotice.getVisibility() != VISIBLE)
                    && (interactiveError == null || interactiveError.getVisibility() != VISIBLE);
            interactive.setVisibility(visible ? VISIBLE : reserve ? INVISIBLE : GONE);
        }
        sourceToggle.setKind(sourceVisible ? "eye" : "code-xml");
        // setKind 使用通用 32dp 按钮的内边距；此处固定为 Web 的 28dp / 13dp。
        int gap = ui.dp(28) - ui.dp(13);
        sourceToggle.setPadding(gap / 2, gap / 2, gap - gap / 2, gap - gap / 2);
        sourceToggle.setSelected(sourceVisible); sourceToggle.setContentDescription(ui.t(sourceVisible ? "Preview" : "Source"));
        reconcileSyntax();
    }
    private void releaseSubscription() {
        subscriptionEpoch++;
        if (subscription != null) { subscription.close(); subscription = null; }
    }
    void releaseParkedRenderer() {
        if (interactive != null && interactive.isParked()) releaseInteractive();
    }
    void releaseInteractive() { releaseInteractive(false); }
    private void releaseInteractive(boolean offscreen) {
        releaseSubscription();
        // 只借用仍绑定原行的有限 Recycler 缓存。回收、切源码、隐藏窗口和身份变化均彻底清理。
        boolean keep = offscreen && recyclerRow && !interactivePending && !interactiveHalted && !sourceVisible
                && intelligentUI != null && intelligentUI.valid() && interactive != null
                && (interactive.isParked() || interactiveReady && interactive.park());
        if (!keep && interactive != null) { interactive.close(); removeView(interactive); interactive = null; }
        if (interactiveError != null) { removeView(interactiveError); interactiveError = null; }
        if (interactiveRetry != null) { removeView(interactiveRetry); interactiveRetry = null; }
        cancelRemountNotice();
        if (interactiveNotice != null) {
            if (keep) showInteractiveNotice("");
            else { removeView(interactiveNotice); interactiveNotice = null; }
        }
        interactiveReady = false; submittedSource = null;
        scroll.setVisibility(interactiveKind && !sourceVisible && !interactiveHalted ? GONE : VISIBLE);
    }

    private void displayDiagram() {
        boolean visible = diagramReady && !sourceVisible;
        scroll.setVisibility(visible ? GONE : VISIBLE);
        if (mermaid != null) mermaid.setLayoutParams(new LayoutParams(-1, visible ? diagramHeight : 0));
        sourceToggle.setKind(sourceVisible ? "workflow" : "code-xml");
        int gap = ui.dp(28) - ui.dp(13);
        sourceToggle.setPadding(gap / 2, gap / 2, gap - gap / 2, gap - gap / 2);
        sourceToggle.setSelected(sourceVisible); sourceToggle.setContentDescription(ui.t(sourceVisible ? "Preview" : "Source"));
    }

    static String languageToken(String info) { return info.trim().split("\\s+", 2)[0]; }
    static boolean isInteractiveUi(String token) { return token.equalsIgnoreCase("intelligent-ui"); }
    static String displayLabel(String info, String locale) {
        String token = languageToken(info);
        if (isInteractiveUi(token)) return NativeText.translate("Interactive component · Source only", locale);
        return plainLanguage(token) ? NativeText.translate("Plain text", locale) : token;
    }
    static boolean plainLanguage(String token) {
        return token.isEmpty() || token.equalsIgnoreCase("text") || token.equalsIgnoreCase("txt") || token.equalsIgnoreCase("plaintext");
    }

    private void feedback(String icon, String key, boolean announce) {
        showingFeedback = !icon.equals("copy");
        copy.setKind(icon); copyPadding(); copy.setContentDescription(ui.t(key));
        if (announce) copy.announceForAccessibility(ui.t(key));
    }

    private void copyPadding() {
        int gap = ui.dp(28) - ui.dp(13);
        copy.setPadding(gap / 2, gap / 2, gap - gap / 2, gap - gap / 2);
    }

    void invalidateInteractive(boolean onlyPending) {
        // 已闭合且提交的原文在 running→completed 时仍有效，不等待一个不会产生的新树。
        if (onlyPending && !interactivePending) return;
        requiredRevision = interactiveRevision + 1;
        releaseParkedRenderer();
        if (interactive != null) interactive.setEnabled(false);
    }
    void resetFeedback() { copy.removeCallbacks(reset); reset.run(); }

    @Override protected void onMeasure(int widthSpec, int heightSpec) {
        super.onMeasure(widthSpec, heightSpec);
        needsPreviewMeasure = false;
        if (!interactiveKind || sourceVisible || interactiveHalted) { parkedHeight = 0; return; }
        if (interactiveReady) {
            parkedHeight = 0;
            measurement.record(getMeasuredWidth(), getMeasuredHeight());
        } else {
            int saved = measurement.height(getMeasuredWidth());
            parkedHeight = saved > 0 ? saved : Math.max(getMeasuredHeight(), ui.dp(72));
            needsPreviewMeasure = saved == 0 || parkedHeight != getMeasuredHeight();
            setMeasuredDimension(getMeasuredWidthAndState(), resolveSizeAndState(parkedHeight, heightSpec, 0));
        }
    }

    @Override public float cssHeight() {
        if (interactiveKind && !sourceVisible && !interactiveHalted && !interactiveReady && parkedHeight > 0) return parkedHeight;
        float body = interactive != null && interactive.getVisibility() == VISIBLE ? interactive.getMeasuredHeight()
                : mermaid != null && scroll.getVisibility() == GONE ? mermaid.getMeasuredHeight()
                : scroll.getVisibility() == VISIBLE ? NativeUi.cssTextHeight(code) : Math.max(0, getMinimumHeight() - header.getMeasuredHeight() - getPaddingTop() - getPaddingBottom());
        if (interactiveError != null && interactiveError.getVisibility() == VISIBLE) body += interactiveError.getMeasuredHeight();
        if (interactiveRetry != null && interactiveRetry.getVisibility() == VISIBLE) body += interactiveRetry.getMeasuredHeight();
        if (interactiveNotice != null && interactiveNotice.getVisibility() == VISIBLE) body += interactiveNotice.getMeasuredHeight();
        return getPaddingTop() + header.getMeasuredHeight() + body + getPaddingBottom();
    }

    private void reconcileViewport() {
        if (!interactiveKind || sourceVisible || !isAttachedToWindow() || !isShown() || getWindowVisibility() != VISIBLE || getHeight() == 0) return;
        boolean visible = getGlobalVisibleRect(viewport);
        if (!visible && !viewportParked) {
            viewportParked = true; releaseInteractive(true);
        } else if (visible) {
            if (!viewportParked && subscription != null && source.equals(submittedSource) && interactivePending == submittedPending) return;
            viewportParked = false; startInteractive(); displayInteractive();
            if (interactiveHalted) showInteractiveError(interactiveFailure);
        }
    }
    @Override protected void onAttachedToWindow() {
        super.onAttachedToWindow(); getViewTreeObserver().addOnPreDrawListener(visibilityCheck);
        viewportParked = false;
        if (getHeight() > 0) reconcileViewport();
        else post(this::reconcileViewport);
        if (interactiveKind && interactiveHalted) showInteractiveError(interactiveFailure);
    }
    @Override protected void onVisibilityChanged(View changed, int visibility) {
        super.onVisibilityChanged(changed, visibility);
        if (scroll == null) return;
        if (!isShown()) releaseInteractive(); else post(this::reconcileViewport);
    }
    @Override protected void onWindowVisibilityChanged(int visibility) {
        super.onWindowVisibilityChanged(visibility);
        if (scroll == null) return;
        // Android 在 detach 前也会合成 GONE，此时宿主窗口仍可见；真正退后台必须完整释放。
        if (visibility == VISIBLE) post(this::reconcileViewport);
        else releaseInteractive(visibility == GONE && getWindowVisibility() == VISIBLE);
    }
    @Override protected void onDetachedFromWindow() {
        getViewTreeObserver().removeOnPreDrawListener(visibilityCheck);
        releaseInteractive(true); resetFeedback();
        if (preview != null) { preview.dismiss(); preview = null; }
        super.onDetachedFromWindow();
    }
}
