package com.cloudgeek.spool.android;

import android.icu.text.IDNA;
import android.net.Uri;
import android.text.Editable;
import android.text.TextWatcher;
import android.text.InputType;
import android.view.Gravity;
import android.view.inputmethod.EditorInfo;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.TextView;
import android.widget.FrameLayout;
import java.net.URI;
import java.util.Locale;
import java.util.function.Consumer;

/** Native controls around the system WebView; no authenticated workspace bridge. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeWebPanel extends LinearLayout {
    private static final IDNA WEB_IDNA = IDNA.getUTS46Instance(
            IDNA.NONTRANSITIONAL_TO_ASCII | IDNA.CHECK_BIDI | IDNA.CHECK_CONTEXTJ);
    final EditText address;
    final TextView error;
    final FrameLayout page;
    final NativeUi.IconButton refresh, closePage, externalButton;
    private final NativeUi ui;
    private final NativeFileModel state;
    private boolean active, editing, syncing, invalidAddress;
    private final NativeWebSession.Listener listener;

    final NativeDomainPresentation presentation;

    NativeWebPanel(NativeUi parent, NativeFileModel state, Consumer<String> external, Runnable project, Runnable close) {
        super(parent.context);
        presentation = new NativeDomainPresentation(parent, this);
        NativeUi ui = presentation.ui;
        this.ui = ui; this.state = state;
        listener = new NativeWebSession.Listener() {
            public void changed() { bindPage(); }
            public void external(String url) { if (active) external.accept(url); }
        };
        setOrientation(VERTICAL); setContentDescription(ui.t("Web panel"));
        LinearLayout header = ui.row(); header.setGravity(Gravity.CENTER_VERTICAL);
        header.setPadding(ui.dp(14), 0, ui.dp(14), 0); NativeDomainPresentation.bindPadding(ui, header, 0, 0); header.setBackgroundColor(ui.sidebar);
        header.addView(ui.decorativeIcon("globe", 16));
        TextView title = NativeDomainPresentation.heading(ui, ui.t("Web panel"), "text.heading.sm", 12);
        LayoutParams titleParams = new LayoutParams(0, -2, 1); titleParams.setMarginStart(ui.dp(8)); header.addView(title, titleParams);
        header.addView(ui.icon("file-list", 18, ui.t("Project panel"), project));
        refresh = ui.icon("refresh", 18, ui.t("Refresh page"), () -> { if (active && state.webSession != null) state.webSession.reload(); });
        refresh.setEnabled(false); header.addView(refresh);
        header.addView(ui.icon("files-close", 18, ui.t("Collapse file sidebar"), close));
        header.setMinimumHeight(ui.dp(49)); presentation.padding(header, 6, 6); addView(header, new LayoutParams(-1, -2)); addView(ui.divider(), new LayoutParams(-1, ui.dp(1)));
        LinearLayout form = ui.row(); form.setGravity(Gravity.CENTER_VERTICAL); form.setPadding(ui.dp(12), ui.dp(10), ui.dp(12), ui.dp(10)); NativeDomainPresentation.bindPadding(ui, form, 10, 10);
        address = NativeDomainPresentation.field(ui, ui.t("Enter a web address"), false);
        address.setContentDescription(ui.t("Web address"));
        address.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_URI);
        address.setImeOptions(EditorInfo.IME_ACTION_GO);
         address.setPadding(ui.dp(8), ui.dp(4), ui.dp(8), ui.dp(4)); NativeDomainPresentation.bindPadding(ui, address, 4, 4); presentation.padding(address, 4, 4); address.setText(state.webAddress);
        form.addView(address, new LayoutParams(0, -2, 1));
        error = NativeDomainPresentation.label(ui, ui.t("Enter a valid HTTP or HTTPS address."), "text.ui", 12, ui.error);
        Runnable submit = () -> {
            if (!active) return;
            String url = normalize(address.getText().toString());
            if (url == null) { invalidAddress = true; bindError(); return; }
            navigate(url);
            ((android.view.inputmethod.InputMethodManager) ui.context.getSystemService(android.content.Context.INPUT_METHOD_SERVICE)).hideSoftInputFromWindow(address.getWindowToken(), 0);
        };
        LayoutParams go = new LayoutParams(ui.dp(32), ui.dp(32)); go.setMarginStart(ui.dp(4));
        form.addView(ui.icon("arrow-right", 18, ui.t("Go to address"), submit), go);
        closePage = ui.icon("close", 18, ui.t("Close web page"), this::closePage);
        closePage.setVisibility(GONE);
        form.addView(closePage, new LayoutParams(ui.dp(32), ui.dp(32)));
        externalButton = ui.icon("external-link", 18, ui.t("Open in Browser"), () -> {
            if (active && state.webSession != null && !state.webSession.url.isEmpty()) external.accept(state.webSession.url);
        });
        externalButton.setVisibility(GONE);
        form.addView(externalButton, new LayoutParams(ui.dp(32), ui.dp(32)));
        presentation.padding(form, 10, 10); presentation.padding(error, 0, 8);
        presentation.paint(header, next -> header.setBackgroundColor(next.palette.sidebar));
        addView(form);
        error.setPadding(ui.dp(12), 0, ui.dp(12), ui.dp(8)); NativeDomainPresentation.bindPadding(ui, error, 0, 8); error.setVisibility(GONE); error.setAccessibilityLiveRegion(ACCESSIBILITY_LIVE_REGION_POLITE); addView(error);
        page = new FrameLayout(ui.context); page.setContentDescription(ui.t("Web page")); addView(page, new LayoutParams(-1, 0, 1));
        address.setOnEditorActionListener((view, action, event) -> {
            if (action == EditorInfo.IME_ACTION_GO || event != null && event.getKeyCode() == android.view.KeyEvent.KEYCODE_ENTER && event.getAction() == android.view.KeyEvent.ACTION_DOWN) { submit.run(); return true; }
            return false;
        });
        address.addTextChangedListener(new TextWatcher() {
            public void beforeTextChanged(CharSequence text, int start, int count, int after) {}
            public void onTextChanged(CharSequence text, int start, int before, int count) {
                state.webAddress = text.toString();
                if (!syncing) { editing = true; invalidAddress = false; error.setVisibility(GONE); }
            }
            public void afterTextChanged(Editable text) {}
        });
    }

    void activate(boolean value) {
        active = value;
        if (state.webSession == null) return;
        state.webSession.listener = listener;
        state.webSession.activate(value);
        bindPage();
    }

    void navigate(String url) {
        if (!active || NativeWebSession.webURL(url) == null) return;
        editing = invalidAddress = false; address.clearFocus();
        if (state.webSession == null) state.webSession = new NativeWebSession(ui.context);
        state.webSession.listener = listener; state.webSession.activate(true);
        state.webSession.navigate(url);
    }

    boolean back() { return active && state.webSession != null && state.webSession.back(); }

    private void closePage() {
        if (!active) return;
        state.closeWeb();
        editing = invalidAddress = false;
        syncing = true; address.setText(""); syncing = false;
        refresh.setEnabled(false); closePage.setVisibility(GONE); externalButton.setVisibility(GONE);
        bindError(); address.requestFocus();
    }

    private void bindPage() {
        NativeWebSession session = state.webSession;
        if (session == null || session.listener != listener) return;
        if (!editing) {
            syncing = true; address.setText(session.url); syncing = false;
        }
        refresh.setEnabled(!session.url.isEmpty());
        closePage.setVisibility(session.url.isEmpty() ? GONE : VISIBLE);
        externalButton.setVisibility(session.url.isEmpty() ? GONE : VISIBLE);
        bindError();
        if (session.view != null && session.view.getParent() != page) {
            if (session.view.getParent() instanceof android.view.ViewGroup)
                ((android.view.ViewGroup) session.view.getParent()).removeView(session.view);
            page.addView(session.view, new FrameLayout.LayoutParams(-1, -1));
        }
    }

    private void bindError() {
        error.setText(ui.t(invalidAddress ? "Enter a valid HTTP or HTTPS address." : "Could not load this web page."));
        error.setVisibility(invalidAddress || state.webSession != null && state.webSession.failed ? VISIBLE : GONE);
    }

    @Override protected void onDetachedFromWindow() {
        if (state.webSession != null) state.webSession.detach(listener);
        super.onDetachedFromWindow();
    }

    static String normalize(String value) {
        String input = value.trim();
        if (input.isEmpty() || input.matches("(?s).*[\\x00-\\x20\\x7f\\\\].*")) return null;
        if (input.startsWith("/") && !input.matches("^//[^/].*")) return null;
        if (input.matches("(?i)^https?:///.*")) return null;
        boolean explicit = input.matches("(?i)^https?://.*");
        boolean hostPort = input.matches("(?i)^(?:localhost|[^:/?#]+\\.[^:/?#]+|\\[[a-f\\d:]+\\]):\\d+(?:[/?#].*)?$");
        if (input.matches("(?i)^[a-z][a-z\\d+.-]*:.*") && !explicit && !hostPort) return null;
        try {
            URI uri = new URI(explicit ? input : "https://" + input.replaceFirst("^//", ""));
            String host = uri.getHost();
            int port = uri.getPort();
            if (host == null) {
                // Java URI does not recognize Unicode DNS names as hosts. Match the browser's
                // nontransitional IDNA conversion without re-encoding the path, query or fragment.
                String authority = uri.getRawAuthority();
                if (authority == null || authority.indexOf('@') >= 0 || authority.startsWith("[")) return null;
                int separator = authority.lastIndexOf(':');
                String rawHost = separator < 0 ? authority : authority.substring(0, separator);
                IDNA.Info info = new IDNA.Info();
                String ascii = WEB_IDNA.nameToASCII(Uri.decode(rawHost), new StringBuilder(), info).toString();
                if (info.hasErrors() || !ascii.matches("[a-zA-Z0-9.-]+")) return null;
                URI dns = new URI(uri.getScheme() + "://" + ascii + (separator < 0 ? "" : authority.substring(separator)));
                host = dns.getHost();
                port = dns.getPort();
            }
            if (host == null || uri.getRawUserInfo() != null || port > 65535) return null;
            String scheme = uri.getScheme().toLowerCase(Locale.ROOT);
            if (!scheme.equals("https") && !scheme.equals("http")) return null;
            host = host.toLowerCase(Locale.ROOT);
            if (!explicit && host.matches("(?:localhost|127(?:\\.\\d+){3}|\\[::1\\])")) scheme = "http";
            String authority = host + (port < 0 || port == (scheme.equals("https") ? 443 : 80) ? "" : ":" + port);
            String path = uri.getRawPath();
            String normalized = scheme + "://" + authority + (path == null || path.isEmpty() ? "/" : path)
                    + (uri.getRawQuery() == null ? "" : "?" + uri.getRawQuery()) + (uri.getRawFragment() == null ? "" : "#" + uri.getRawFragment());
            return NativeWebSession.webURL(normalized);
        } catch (Exception invalid) { return null; }
    }
}
