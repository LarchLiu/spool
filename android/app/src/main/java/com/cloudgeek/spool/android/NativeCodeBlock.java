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
final class NativeCodeBlock extends LinearLayout implements NativeMarkdownFlowBox {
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
    private NativeMermaid mermaid;
    private boolean diagram, sourceVisible, diagramReady;
    private int diagramHeight;
    NativeMermaidPreview preview;
    private boolean showingFeedback;

    NativeCodeBlock(NativeUi ui, int color, int containerSize) {
        this(ui, color, containerSize, value -> {
            ClipboardManager clipboard = (ClipboardManager) ui.context.getSystemService(android.content.Context.CLIPBOARD_SERVICE);
            if (clipboard == null) throw new IllegalStateException("Clipboard unavailable");
            clipboard.setPrimaryClip(ClipData.newPlainText(ui.t("Copy code"), value));
        });
    }

    NativeCodeBlock(NativeUi ui, int color, int containerSize, Copy writer) {
        super(ui.context); this.ui = ui; this.containerSize = containerSize;
        setOrientation(VERTICAL);
        setBackground(ui.shape(ui.input, 10, ui.borderStrong));
        setPadding(ui.dp(1), ui.dp(1), ui.dp(1), ui.dp(1));
        header = ui.row();
        header.setPadding(ui.dp(12), ui.dp(7), ui.dp(12), 0);
        ImageView icon = new ImageView(ui.context);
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
            sourceVisible = !sourceVisible; displayDiagram();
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
        copy.setEnabled(false);
    }

    void bind(String info, String literal) {
        String token = languageToken(info);
        diagram = token.equalsIgnoreCase("mermaid");
        boolean interactiveUi = isInteractiveUi(token);
        sourceToggle.setVisibility(diagram ? VISIBLE : GONE);
        enlarge.setVisibility(diagram ? VISIBLE : GONE);
        ((LayoutParams) copy.getLayoutParams()).setMarginStart(diagram ? ui.dp(8) : 0);
        if (!diagram) sourceVisible = false;
        String label = interactiveUi
                ? ui.t("Interactive component · Source only")
                : (plainLanguage(token) ? ui.t("Plain text") : token);
        if (!language.getText().toString().equals(label)) language.setText(label);
        if (literal.endsWith("\n")) literal = literal.substring(0, literal.length() - 1);
        boolean changed = !source.equals(literal);
        if (changed) {
            source = literal;
            NativeCodeTabs.setText(code, source, code.getTextSize() * containerSize / 12);
            copy.removeCallbacks(reset); reset.run();
        }
        String syntaxToken = interactiveUi ? "jsx" : token;
        if (changed || !syntaxLanguage.equals(syntaxToken)) {
            if (syntaxBinding != null) syntaxBinding.close();
            syntaxBinding = null; syntaxLanguage = syntaxToken;
            NativeSyntax.clearSpans(code.getText());
            if (ui.syntax != null && !plainLanguage(syntaxToken) && !source.isEmpty())
                syntaxBinding = ui.syntax.bindCode(code, syntaxToken, source, ui.dark);
            code.invalidate();
        }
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

    void resetFeedback() { copy.removeCallbacks(reset); reset.run(); }

    @Override public float cssHeight() {
        float body = mermaid != null && scroll.getVisibility() == GONE ? mermaid.getMeasuredHeight() : NativeUi.cssTextHeight(code);
        return getPaddingTop() + header.getMeasuredHeight() + body + getPaddingBottom();
    }

    @Override protected void onDetachedFromWindow() {
        resetFeedback();
        if (preview != null) { preview.dismiss(); preview = null; }
        super.onDetachedFromWindow();
    }
}
