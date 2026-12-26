package com.cloudgeek.spool.android;

import android.app.Activity;
import android.os.Build;
import android.os.Bundle;
import android.text.Layout;
import android.text.TextUtils;
import android.util.TypedValue;
import android.view.View;
import android.view.ViewGroup;
import android.widget.TextView;
import android.view.WindowInsets;
import android.widget.FrameLayout;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import java.io.File;
import java.io.FileOutputStream;
import java.nio.charset.StandardCharsets;
import java.util.LinkedHashMap;
import java.util.Map;
import org.json.JSONArray;
import org.json.JSONObject;

/** Isolated, network-permission-free device fixtures; never instantiates MainActivity or tsnet. */
public final class NativeVisualProbeActivity extends Activity {
    private final Map<String, View> measured = new LinkedHashMap<>();
    private FrameLayout root;
    private NativeUi ui;
    private String screen;
    private NativeSettings settings;
    private NativeAvatars avatars;
    private boolean destroyed;
    private boolean imeRequested;
    private java.util.concurrent.ExecutorService codeWorker;
    private NativeSyntax syntax;
    private NativeFileSource source;
    private volatile String syntaxError;
    private NativeFileBrowser pdfBrowser;
    private java.util.concurrent.ExecutorService pdfWorker;
    private NativeFileBrowser panelBrowser;
    private NativeDrawer panelDrawer;
    private NativeUi.Header panelHeader;
    private JSONObject pageBefore, pageAfter;
    private int historyPages;
    private boolean panelClosing, historyPending;
    private NativeSidebar sidebarProbe;
    private NativeQueuedMessages queueProbe;
    private final JSONArray queueMoves = new JSONArray();
    private JSONObject typographyFixture;
    private String typographyCase;
    private String typographyError;
    private NativeMarkwonHistory typographyHistory;
    private NativeIUIRenderer typographyIUI;
    private int typographyIUIEvents;
    private NativeTypographyPreferences typographyPreferences;
    private NativeTypographyPreferences.Subscription typographySubscription;
    private NativeTypographyRuntime typographyRuntime;
    private NativeTypographySession typographySession;
    private NativeChatPresentation chatPresentation;
    private NativeAppearancePreferences appearancePreferences;
    private NativeAppearancePreferences.Subscription appearanceSubscription;
    private NativeAppearanceRuntime appearanceRuntime;
    private NativeAppearanceSystem appearanceSystem;
    private NativeAppearanceSystem.Signals appearanceSignals = NativeAppearanceSystem.Signals.defaults();
    private NativeAppearancePreferences.Draft appearanceDraft;
    private LinearLayout appearancePreview;
    private TextView appearanceStatus, appearancePreviewText;
    private NativeUi.Composer appearancePreviewComposer;
    private String appearanceResult = "READY";
    private final Map<String, String> appearanceStorage = new LinkedHashMap<>();
    private boolean appearanceSaveFailed;
    private int appearanceWrites, appearanceEvents;
    private boolean appearanceBackRegistered;
    private android.window.OnBackInvokedCallback appearanceBack;

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        boolean dark = getIntent().getBooleanExtra("dark", false);
        setTheme(dark ? R.style.SpoolDarkTheme : R.style.SpoolTheme);
        String locale = getIntent().getStringExtra("locale");
        ui = new NativeUi(this, dark, NativePreferences.language(locale == null ? "en" : locale, new String[] {"en"}));
        root = NativeWindow.content(this, ui);
        screen = getIntent().getStringExtra("screen"); if (screen == null) screen = "login";
        try {
            if (screen.equals("chat-roles")) chatRoles();
            else if (screen.equals("typography")) typography();
            else if (screen.equals("markdown")) markdown();
            else if (screen.equals("messages")) messages();
            else if (screen.equals("workspace")) workspace();
            else if (screen.equals("source")) source();
            else if (screen.equals("pdf")) pdf();
            else if (screen.equals("panels")) panels();
            else if (screen.equals("sidebar")) sidebar();
            else if (screen.equals("queue")) queue();
            else login();
        } catch (Exception error) {
            if (screen.equals("typography")) typographyError = error.toString();
            root.addView(ui.text(error.getClass().getSimpleName() + ": " + error.getMessage(), 14, ui.error));
        }
        setContentView(root); root.requestApplyInsets();
        if (appearancePreferences != null && Build.VERSION.SDK_INT >= 33) {
            appearanceBack = this::onBackPressed;
            getOnBackInvokedDispatcher().registerOnBackInvokedCallback(0, appearanceBack); appearanceBackRegistered = true;
        }
        root.getViewTreeObserver().addOnGlobalLayoutListener(this::report);
        root.post(this::report);
        if (screen.equals("settings") || screen.equals("language")) root.postDelayed(() -> {
            settings();
            if (screen.equals("language")) settings.content.appearance.language.post(() -> {
                settings.content.appearance.language.performClick(); root.post(this::report);
            });
        }, 350);
    }

    private JSONObject fixture() throws Exception {
        return new JSONObject(asset("web-behavior.json"));
    }

    private String asset(String name) throws Exception {
        try (java.io.InputStream input = getAssets().open(name); java.io.ByteArrayOutputStream bytes = new java.io.ByteArrayOutputStream()) {
            byte[] buffer = new byte[8192]; int count;
            while ((count = input.read(buffer)) != -1) bytes.write(buffer, 0, count);
            return new String(bytes.toByteArray(), StandardCharsets.UTF_8);
        }
    }

    private void login() {
        NativeLogin login = new NativeLogin(ui, "", false, () -> {}, this::settings);
        root.addView(login, new FrameLayout.LayoutParams(-1, -1));
        measured.put("login", login); measured.put("username", login.username); measured.put("password", login.password);
        measured.put("submit", login.submit); measured.put("preferences", login.preferences);
    }

    private void settings() {
        settings = new NativeSettings(ui, ui.dark ? "dark" : "light", ui.locale, "native-verify", (theme, language) -> {}, () -> {
            if (settings != null) settings.dismiss();
        });
        if (screen.equals("settings")) {
            NativeConnectionSettings connection = new NativeConnectionSettings(ui,
                    new ConnectionPlan("https://spool.example.com", "https://spool.example.ts.net", "", ConnectionMode.TAILSCALE, false),
                    ignored -> {}, (plan, mode) -> {}, () -> {}, () -> {}, () -> {});
            connection.bind(ConnectionMode.TAILSCALE, false, false, false, true, java.util.Map.of(), "Synthetic offline fixture");
            settings.content.additions.addView(connection);
        }
        settings.show();
        root.post(this::report);
    }

    private LinearLayout scrollPage() {
        ScrollView scroll = new ScrollView(this); scroll.setFillViewport(true);
        LinearLayout page = ui.padded(18, 25); page.setBackgroundColor(ui.elevated);
        scroll.addView(page, new ScrollView.LayoutParams(-1, -2)); root.addView(scroll, new FrameLayout.LayoutParams(-1, -1));
        measured.put("scroll", scroll); measured.put("page", page); return page;
    }

    /** P3 使用与 MainActivity 相同的正式绑定，不以候选角色替代生产组件。 */
    private void chatRoles() throws Exception {
        typographyRuntime = new NativeTypographyRuntime();
        typographyPreferences = new NativeTypographyPreferences(new NativeTypographyPreferences.Storage() {
            private String value = "normal";
            public String read() { return value; }
            public boolean save(String next) { value = next; return true; }
        });
        appearancePreferences = new NativeAppearancePreferences(new NativeAppearancePreferences.Storage() {
            public String read(String group) { return appearanceStorage.get(group); }
            public boolean save(String group, String value) { appearanceStorage.put(group, value); return true; }
        });
        appearanceRuntime = new NativeAppearanceRuntime(typographyRuntime);
        appearanceSystem = new NativeAppearanceSystem(this, signals -> { appearanceSignals = signals; refreshAppearance(); });
        appearanceSystem.refresh();
        refreshAppearance();
        chatPresentation = new NativeChatPresentation(root, ui, typographyRuntime, appearanceRuntime);
        typographySession = chatPresentation.typography;
        typographySubscription = typographyPreferences.subscribe(ignored -> refreshAppearance());
        appearanceSubscription = appearancePreferences.subscribe(ignored -> refreshAppearance());
        root.addOnLayoutChangeListener((view, l, t, r, b, ol, ot, or, ob) -> refreshAppearance());
        LinearLayout page = ui.workspace();
        NativeUi.Header header = ui.new Header("Production chat", "Project metadata", () -> {}, () -> {}, () -> {});
        page.addView(header); measured.put("header", header); measured.put("navigation", header.title);
        typographyHistory = new NativeMarkwonHistory(ui, new NativeHistoryScroll.State(), ignored -> {});
        chatPresentation.beforeReflow = typographyHistory::preserveTypographyPosition;
        page.addView(typographyHistory, new LinearLayout.LayoutParams(-1, 0, 1)); measured.put("markwon", typographyHistory);
        typographyHistory.begin();
        for (int i = 0; i < 12; i++) {
            final int index = i;
            typographyHistory.chrome("user-" + i + "/heading", true, children -> children.use("message", "plain", () -> {
                NativeMessage message = new NativeMessage(ui, ("Plain user message 中文、日本語 and a long English sentence.\n").repeat(12),
                        true, "User", 1735787045000L, false, ignored -> {});
                measured.put("user-" + index, message);
                if (index == 0) { measured.put("metadata", message.footer.time); measured.put("author", message.footer.author); }
                return message;
            }));
        }
        typographyHistory.chrome("rich/heading", true, children -> children.use("message", "rich", () -> {
            NativeMessage rich = new NativeMessage(ui, "**Rich user** and [link](https://example.invalid) with `code`", true, "User", 0, false, ignored -> {});
            measured.put("rich-user", rich); return rich;
        }));
        typographyHistory.markdown("answer", "# Unmigrated heading\n\nAssistant paragraph with [link](https://example.invalid) and `code`.\n\n```text\nunchanged code\n```");
        typographyIUI = new NativeIUIRenderer(ui, (handler, values) -> ++typographyIUIEvents);
        typographyIUI.handle(new JSONObject().put("type", "render").put("tree", iuiNode("Input", new JSONObject().put("value", "Unsubmitted IUI draft"))));
        measured.put("iui", typographyIUI);
        typographyHistory.end();
        page.addView(typographyIUI, new LinearLayout.LayoutParams(-1, -2));
        NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, () -> {});
        composer.model.bind("Model", "codex", "Model"); composer.permission.bind("Ask", "shield-question", "Permission");
        composer.input.setText("Draft with composition 中文、日本語\nSecond line");
        page.addView(composer, new LinearLayout.LayoutParams(-1, -2));
        measured.put("composer", composer); measured.put("input", composer.input);
        root.addView(page, new FrameLayout.LayoutParams(-1, -1));
    }

    NativeTypographySession chatTypography() { return typographySession; }
    void chatTheme(String theme) { getIntent().putExtra("theme", theme); refreshAppearance(); }

    /** 默认保留 P0 基线；显式候选场景只使用内存偏好，不接触设备偏好或运行时 guest。 */
    private void typography() throws Exception {
        if (getIntent().getBooleanExtra("typography_candidate", false) || getIntent().getBooleanExtra("appearance_candidate", false)) {
            typographyRuntime = new NativeTypographyRuntime();
            typographyPreferences = new NativeTypographyPreferences(new NativeTypographyPreferences.Storage() {
                private String value = NativeTypography.DEFAULT_TEXT_SIZE;
                public String read() { return value; }
                public boolean save(String next) { value = next; return true; }
            });
            typographySession = new NativeTypographySession(root, ui, typographyRuntime);
            if (getIntent().getBooleanExtra("appearance_candidate", false)) {
                appearancePreferences = new NativeAppearancePreferences(new NativeAppearancePreferences.Storage() {
                    public String read(String group) { return appearanceStorage.get(group); }
                    public boolean save(String group, String value) {
                        appearanceWrites++; if (appearanceSaveFailed) return false;
                        appearanceStorage.put(group, value); return true;
                    }
                });
                appearanceRuntime = new NativeAppearanceRuntime(typographyRuntime);
                typographySession.afterTypography = (view, role) -> {
                    if (role.equals("text.body")) applyAppearanceText(view, appearanceRuntime.snapshot());
                };
                appearanceRuntime.subscribe(snapshot -> {
                    appearanceEvents++; typographySession.refreshAppearance(snapshot); applyAppearanceCandidate(snapshot);
                });
                appearanceSubscription = appearancePreferences.subscribe(ignored -> refreshAppearance());
                typographySubscription = typographyPreferences.subscribe(ignored -> refreshAppearance());
                appearanceSystem = new NativeAppearanceSystem(this, signals -> { appearanceSignals = signals; refreshAppearance(); });
                root.addOnLayoutChangeListener((view, l, t, r, b, ol, ot, or, ob) -> refreshAppearance());
                appearanceSystem.refresh();
            } else typographySubscription = typographyPreferences.subscribe(typographySession::refresh);
            typographyPreferences.update(getIntent().getStringExtra("text_size") == null ? "normal" : getIntent().getStringExtra("text_size"));
        }
        typographyFixture = new JSONObject(asset("typography-fixtures.json"));
        if (typographyFixture.getInt("version") != 1 || typographyFixture.getString("timestamp").isEmpty())
            throw new IllegalArgumentException("Unsupported synthetic typography fixture");
        JSONObject sample = typographyFixture.getJSONObject("samples").getJSONObject(ui.locale);
        typographyCase = getIntent().getStringExtra("case");
        if (typographyCase == null) typographyCase = "components";
        if (!java.util.List.of("components", "markwon", "iui").contains(typographyCase))
            throw new IllegalArgumentException("Unknown typography case");

        LinearLayout page = ui.workspace();
        NativeUi.Header header = ui.new Header(sample.getString("navigation"), sample.getString("title"), () -> {}, () -> {}, () -> {});
        page.addView(header); page.addView(ui.divider());
        measured.put("header", header); measured.put("navigation", header.title);
        if (typographySession != null) {
            LinearLayout choices = ui.row();
            for (String mode : NativeTypography.modes()) {
                View choice = ui.button(mode, false, () -> selectTypography(mode));
                choice.setContentDescription("Development text size: " + mode);
                choices.addView(choice); measured.put("text-size-" + mode, choice);
            }
            choices.addView(ui.button("Reset", false, this::restoreTypography));
            page.addView(choices);
        }
        if (appearancePreferences != null) appearanceControls(page);
        if (typographyCase.equals("markwon")) {
            // 复用 NativeMarkwonHistoryTest 的生产 Recycler/Markwon API，不用 NativeMarkdown.view() 代替。
            typographyHistory = new NativeMarkwonHistory(ui, new NativeHistoryScroll.State(), ignored -> {});
            page.addView(typographyHistory, new LinearLayout.LayoutParams(-1, 0, 1));
            measured.put("markwon", typographyHistory);
            typographyHistory.begin(); typographyHistory.markdown("typography", typographyMarkdown(sample)); typographyHistory.end();
        } else {
            ScrollView scroll = new ScrollView(this); scroll.setFillViewport(true);
            LinearLayout body = ui.padded(18, 25);
            scroll.addView(body, new ScrollView.LayoutParams(-1, -2));
            page.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1)); measured.put("scroll", scroll);
            if (typographyCase.equals("iui")) {
                // 候选场景的编辑保留本地待确认状态，不连接 guest 或服务器，也不模拟重放。
                typographyIUI = new NativeIUIRenderer(ui, (handler, values) -> typographySession == null ? 0 : ++typographyIUIEvents);
                JSONObject localHandler = new JSONObject().put("__iui_handler__", "typography-local");
                JSONObject tree = iuiNode("Stack", new JSONObject(),
                        iuiNode("Card", new JSONObject().put("title", sample.getString("title")).put("subtitle", sample.getString("secondary")),
                                iuiNode("Text", new JSONObject(), sample.getString("paragraph")),
                                iuiNode("Input", new JSONObject().put("label", sample.getString("heading")).put("value", sample.getString("note")).put("onChange", localHandler)),
                                iuiNode("Textarea", new JSONObject().put("label", sample.getString("title")).put("value", sample.getString("input")).put("rows", 3).put("onChange", localHandler)),
                                iuiNode("Button", new JSONObject().put("onClick", localHandler), sample.getString("action"))),
                        iuiNode("Card", new JSONObject().put("title", sample.getString("meeting")).put("subtitle", typographyFixture.getString("timestamp")),
                                iuiNode("Text", new JSONObject(), sample.getString("speaker")),
                                iuiNode("Text", new JSONObject(), sample.getString("quote"))),
                        iuiNode("Card", new JSONObject().put("title", sample.getString("task")),
                                iuiNode("Text", new JSONObject(), sample.getString("note"))));
                if (!typographyIUI.handle(new JSONObject().put("type", "render").put("tree", tree).put("stateVersion", 1).put("ackSeq", 0)))
                    throw new IllegalStateException("Synthetic IUI tree was not rendered");
                body.addView(typographyIUI, new LinearLayout.LayoutParams(-1, -2)); measured.put("iui", typographyIUI);
                if (typographySession != null) bindTypographyInputs(typographyIUI, "iui");
            } else {
                TextView title = ui.bold(sample.getString("title"), 22); body.addView(title); measured.put("title", title);
                body.addView(ui.bold(sample.getString("heading"), 18));
                TextView paragraph = ui.text(sample.getString("paragraph"), 14, ui.text); ui.lineHeight(paragraph, 1.85f);
                body.addView(paragraph); measured.put("paragraph", paragraph);
                body.addView(ui.text(sample.getString("secondary"), 12, ui.muted));
                body.addView(ui.text(typographyFixture.getString("timestamp"), 11, ui.muted));
                TextView navigation = ui.text(sample.getString("navigation"), 14, ui.text);
                navigation.setSingleLine(true); navigation.setEllipsize(TextUtils.TruncateAt.END);
                navigation.setContentDescription(sample.getString("navigation")); body.addView(navigation); measured.put("ellipsis", navigation);
                View action = ui.button(sample.getString("action"), true, () -> {}); body.addView(action); measured.put("action", action);
                long timestamp = java.time.Instant.parse(typographyFixture.getString("timestamp")).getEpochSecond();
                View user = new NativeUserRow(ui, null, sample.getString("paragraph"), timestamp, null, ignored -> {});
                body.addView(user, new LinearLayout.LayoutParams(-1, -2)); measured.put("user", user);
                body.addView(ui.bold(sample.getString("meeting"), 16));
                body.addView(ui.text(sample.getString("speaker"), 12, ui.muted));
                body.addView(ui.text(sample.getString("task"), 14, ui.text));
                if (typographySession != null) {
                    typographySession.bind("title", title, "text.title", false);
                    typographySession.bind("paragraph", paragraph, "text.body", true);
                    // 使用有界的合成阅读夹具验证可见区域按需更新和稳定段落 ID。
                    for (int i = 0; i < 12; i++) {
                        TextView reading = ui.text(sample.getString("paragraph"), 14, ui.text);
                        ui.lineHeight(reading, 1.85f); body.addView(reading);
                        String id = "reading-" + i;
                        measured.put(id, reading); typographySession.bind(id, reading, "text.body", true);
                    }
                    typographySession.protectReading(scroll);
                }
                measured.put("components", body);
            }
        }
        // Composer 使用真实生产 NativeAutosizeInput，不主动打开输入法或提交草稿。
        NativeUi.Composer composer = ui.new Composer(sample.getString("input"), () -> {}, () -> {}, () -> {}, () -> {});
        composer.input.setText(sample.getString("input")); composer.input.setSelection(0);
        page.addView(composer); measured.put("composer", composer); measured.put("input", composer.input);
        root.addView(page, new FrameLayout.LayoutParams(-1, -1)); measured.put("page", page);
        if (typographySession != null) {
            typographySession.bind("input", composer.input, "text.input", false);
            selectTypography(typographyPreferences.snapshot().textSize);
            if (appearancePreferences != null) refreshAppearance();
            else typographySession.refresh(typographyPreferences.snapshot());
        }
    }

    /** 仅验证场景开放新选项与隔离草稿，不读写正式应用偏好。 */
    private void appearanceControls(LinearLayout page) {
        LinearLayout choices = ui.row();
        choices.addView(ui.button("Color", false, () -> updateAppearance("palette", new JSONObject(java.util.Map.of(
                "theme_style", "custom", "custom_colors", new JSONObject(java.util.Map.of("base", "spool", "light",
                        new JSONObject(java.util.Map.of("text", "#397257")))))))));
        choices.addView(ui.button("Font", false, () -> updateAppearance("reading", new JSONObject(java.util.Map.of("reading_font", "serif")))));
        choices.addView(ui.button("Density", false, () -> updateAppearance("layout", new JSONObject(java.util.Map.of("density", "comfortable")))));
        choices.addView(ui.button("Draft", false, this::beginAppearanceDraft)); page.addView(choices);
        appearanceStatus = ui.text("Appearance development candidate", 12, ui.muted); page.addView(appearanceStatus);
        appearancePreview = ui.padded(8, 8);
        appearancePreviewText = ui.text("Isolated theme draft", 14, ui.text); appearancePreview.addView(appearancePreviewText);
        appearancePreviewComposer = ui.new Composer("Isolated draft input", () -> {}, () -> {}, () -> {}, () -> {});
        appearancePreviewComposer.input.setText("Preview only"); appearancePreview.addView(appearancePreviewComposer);
        LinearLayout actions = ui.row();
        actions.addView(ui.button("Preview", false, () -> previewAppearance(new JSONObject(java.util.Map.of("theme_style", "custom",
                "custom_colors", new JSONObject(java.util.Map.of("base", "spool", "light", new JSONObject(java.util.Map.of("text", "#397257")))))))));
        actions.addView(ui.button("Apply", false, () -> commitAppearanceDraft(false)));
        actions.addView(ui.button("Overwrite", false, () -> commitAppearanceDraft(true)));
        actions.addView(ui.button("Cancel", false, this::cancelAppearanceDraft)); appearancePreview.addView(actions);
        appearancePreview.setVisibility(View.GONE); page.addView(appearancePreview);
        measured.put("appearance-status", appearanceStatus); measured.put("appearance-preview", appearancePreview);
        measured.put("appearance-preview-input", appearancePreviewComposer.input);
    }

    private void refreshAppearance() {
        if (destroyed || appearanceRuntime == null) return;
        appearanceRuntime.refresh(getIntent().getStringExtra("theme") == null ? (ui.dark ? "dark" : "light") : getIntent().getStringExtra("theme"),
                typographyPreferences.snapshot(), appearancePreferences.snapshot(), appearanceSignals,
                getResources().getConfiguration(), getResources().getDisplayMetrics(), root.getWidth(), ui.locale);
    }

    private void applyAppearanceCandidate(NativeAppearanceSnapshot snapshot) {
        // P2 仅显式候选角色传播；不新建平行色板或迁移全部正式组件。
        for (Map.Entry<String, View> entry : measured.entrySet()) {
            if ((entry.getKey().equals("paragraph") || entry.getKey().startsWith("reading-")) && entry.getValue() instanceof TextView)
                applyAppearanceText((TextView) entry.getValue(), snapshot);
        }
        if (snapshot.layoutChanged) {
            View components = measured.get("components");
            if (components != null) {
                String density = snapshot.preferences.value("layout", "density");
                int padding = ui.dp(density.equals("comfortable") ? 24 : density.equals("compact") ? 12 : 18);
                components.setPadding(padding, components.getPaddingTop(), padding, components.getPaddingBottom());
            }
        }
        if (appearanceStatus != null) appearanceStatus.setText(appearanceStateText());
    }

    private void applyAppearanceText(TextView view, NativeAppearanceSnapshot snapshot) {
        if (snapshot == null) return;
        JSONObject colors = snapshot.preferences.value("palette", "theme_style").equals("custom")
                ? snapshot.preferences.group("palette").optJSONObject("custom_colors") : null;
        JSONObject variant = colors == null ? null : colors.optJSONObject(snapshot.dark ? "dark" : "light");
        view.setTextColor(variant != null && variant.has("text") ? android.graphics.Color.parseColor(variant.optString("text")) : ui.text);
    }

    private String appearanceStateText() {
        StringBuilder status = new StringBuilder(appearanceResult);
        for (String group : NativeAppearancePreferences.GROUPS) {
            NativeAppearancePreferences.State state = appearancePreferences.snapshot().state(group);
            if (state != NativeAppearancePreferences.State.READY) status.append(" — ").append(group).append(' ').append(state);
        }
        if (appearanceDraft != null && appearanceDraft.conflicted()) status.append(" — draft conflict");
        return status.toString();
    }

    NativeAppearancePreferences.Update updateAppearance(String group, JSONObject patch) {
        NativeAppearancePreferences.Update result = appearancePreferences.update(group, patch);
        appearanceResult = result.name(); if (appearanceStatus != null) appearanceStatus.setText(appearanceStateText());
        return result;
    }
    void beginAppearanceDraft() {
        if (appearanceDraft != null) appearanceDraft.close(); appearanceDraft = appearancePreferences.draft("palette");
        appearancePreview.setVisibility(View.VISIBLE); appearanceStatus.setText("DRAFT");
    }
    NativeAppearancePreferences.Update previewAppearance(JSONObject patch) {
        if (appearanceDraft == null) beginAppearanceDraft();
        NativeAppearancePreferences.Update result = appearanceDraft.update(patch);
        if (result != NativeAppearancePreferences.Update.INVALID) {
            NativeAppearancePreferences.Snapshot preview = appearanceDraft.preview();
            JSONObject colors = preview.value("palette", "theme_style").equals("custom")
                    ? preview.group("palette").optJSONObject("custom_colors") : null;
            JSONObject variant = colors == null ? null : colors.optJSONObject(ui.dark ? "dark" : "light");
            int text = variant != null && variant.has("text") ? android.graphics.Color.parseColor(variant.optString("text")) : ui.text;
            int background = variant != null && variant.has("background") ? android.graphics.Color.parseColor(variant.optString("background")) : ui.elevated;
            appearancePreview.setBackgroundColor(background); appearancePreviewText.setTextColor(text); appearancePreviewComposer.input.setTextColor(text);
        }
        appearanceStatus.setText(result == NativeAppearancePreferences.Update.INVALID ? "INVALID" : "DRAFT"); return result;
    }
    NativeAppearancePreferences.Update commitAppearanceDraft(boolean overwrite) {
        NativeAppearancePreferences.Update result = appearanceDraft.commit(overwrite); appearanceResult = result.name();
        if (result == NativeAppearancePreferences.Update.SAVED || result == NativeAppearancePreferences.Update.UNCHANGED) {
            appearanceDraft = null; appearancePreview.setVisibility(View.GONE);
        }
        appearanceStatus.setText(appearanceResult); return result;
    }
    void cancelAppearanceDraft() {
        if (appearanceDraft != null) appearanceDraft.close(); appearanceDraft = null;
        appearancePreview.setVisibility(View.GONE); appearanceStatus.setText("CANCELLED");
    }
    void failAppearanceSave(boolean fail) { appearanceSaveFailed = fail; }
    NativeAppearanceSnapshot appearanceSnapshot() { refreshAppearance(); return appearanceRuntime.snapshot(); }
    NativeAppearancePreferences.Snapshot appearanceDraftSnapshot() { return appearanceDraft.preview(); }

    NativeTypographyPreferences.Update selectTypography(String value) {
        if (typographyPreferences == null) throw new IllegalStateException("Candidate scene required");
        NativeTypographyPreferences.Update result = typographyPreferences.update(value);
        for (String mode : NativeTypography.modes()) {
            View choice = measured.get("text-size-" + mode);
            if (choice != null) choice.setSelected(mode.equals(typographyPreferences.snapshot().textSize));
        }
        return result;
    }

    NativeTypographyPreferences.Update restoreTypography() {
        return selectTypography(NativeTypography.DEFAULT_TEXT_SIZE);
    }

    View typographyView(String id) { return measured.get(id); }

    private void bindTypographyInputs(View view, String id) {
        if (view instanceof EditText) {
            typographySession.bind(id, (TextView) view, "text.input", false); measured.put(id, view);
        }
        if (view instanceof ViewGroup) {
            ViewGroup group = (ViewGroup) view;
            for (int i = 0; i < group.getChildCount(); i++) bindTypographyInputs(group.getChildAt(i), id + "." + i);
        }
    }

    @Override protected void onResume() {
        super.onResume();
        if (appearancePreferences != null) {
            typographyPreferences.refresh(); appearancePreferences.refresh(); appearanceSystem.refresh(); refreshAppearance();
        } else if (typographySession != null) typographySession.refresh(typographyPreferences.refresh());
    }

    @Override public void onConfigurationChanged(android.content.res.Configuration config) {
        super.onConfigurationChanged(config);
        if (appearanceSystem != null) appearanceSystem.refresh();
        else if (typographySession != null) typographySession.refresh(typographyPreferences.snapshot());
    }

    @Override public void onBackPressed() {
        if (appearanceDraft != null) cancelAppearanceDraft(); else super.onBackPressed();
    }

    @Override public boolean dispatchKeyEvent(android.view.KeyEvent event) {
        if (appearanceDraft != null && event.getKeyCode() == android.view.KeyEvent.KEYCODE_ESCAPE) {
            if (event.getAction() == android.view.KeyEvent.ACTION_UP) cancelAppearanceDraft();
            return true;
        }
        return super.dispatchKeyEvent(event);
    }

    @Override public boolean dispatchTouchEvent(android.view.MotionEvent event) {
        if (typographySession != null && event.getActionMasked() == android.view.MotionEvent.ACTION_DOWN) typographySession.userMoved();
        return super.dispatchTouchEvent(event);
    }

    private JSONObject iuiNode(String type, JSONObject props, Object... children) throws Exception {
        JSONArray list = new JSONArray(); for (Object child : children) list.put(child);
        return new JSONObject().put("type", type).put("props", props).put("children", list);
    }

    private String typographyMarkdown(JSONObject sample) throws Exception {
        StringBuilder source = new StringBuilder("# ").append(sample.getString("title")).append("\n\n");
        source.append(sample.getString("paragraph")).append("\n\n");
        for (int level = 1; level <= 6; level++) source.append("#".repeat(level)).append(" ").append(sample.getString("heading")).append("\n\n");
        source.append("**").append(sample.getString("task")).append("** `").append(sample.getString("speaker")).append("`\n\n")
                .append("- ").append(sample.getString("task")).append("\n  - ").append(sample.getString("note"))
                .append("\n    - ").append(sample.getString("navigation")).append("\n\n> ").append(sample.getString("quote")).append("\n\n")
                .append("| ").append(sample.getString("heading")).append(" | ").append(sample.getString("action")).append(" | ").append(sample.getString("speaker"))
                .append(" |\n| --- | --- | --- |\n| ").append(sample.getString("paragraph")).append(" | ").append(sample.getString("navigation"))
                .append(" | ").append(sample.getString("secondary")).append(" |\n\n- [ ] ").append(sample.getString("task"))
                .append("\n\n```text\n").append(sample.getString("input")).append("\n```\n\n[").append(sample.getString("action"))
                .append("](https://example.invalid/typography)\n\n").append(sample.getString("paragraph"));
        return source.toString();
    }

    private void markdown() throws Exception {
        // 仅用于旧 NativeMarkdown 基线，不能代表生产默认的 Markwon 渲染器。
        JSONArray cases = fixture().getJSONArray("markdownCases");
        LinearLayout page = scrollPage();
        String selected = getIntent().getStringExtra("case");
        for (int i = 0; i < cases.length(); i++) {
            JSONObject item = cases.getJSONObject(i);
            if (selected != null && !selected.equals(item.getString("id"))) continue;
            NativeUi localeUi = new NativeUi(this, ui.dark, item.optString("locale", ui.locale));
            View markdown = NativeMarkdown.view(localeUi, item.getString("text"), false, ignored -> {});
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.bottomMargin = ui.dp(22);
            page.addView(markdown, params); measured.put(item.getString("id"), markdown);
        }
    }

    private void messages() throws Exception {
        JSONArray goldens = new JSONArray(asset("web-fixtures.json"));
        avatars = new NativeAvatars(Runnable::run, (style, seed) -> {
            for (int i = 0; i < goldens.length(); i++) if (goldens.getJSONObject(i).getString("name").equals(style)) return goldens.getJSONObject(i).getString("svg");
            throw new java.io.IOException("Unknown synthetic avatar style");
        });
        LinearLayout page = scrollPage(); JSONArray cases = fixture().getJSONArray("messageCases");
        for (int i = 0; i < cases.length(); i++) {
            JSONObject item = cases.getJSONObject(i); if (item.has("attachment")) continue;
            NativeUi localeUi = new NativeUi(this, ui.dark, item.getString("locale")); localeUi.avatars = avatars;
            View row = item.optString("role").equals("assistant") ? new NativeMessage(localeUi, item.getString("text"), false, "", item.optLong("timestamp"), false, ignored -> {})
                    : new NativeUserRow(localeUi, item.optJSONObject("operator"), item.getString("text"), item.optLong("timestamp"), null, ignored -> {});
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.bottomMargin = ui.dp(22); page.addView(row, params);
        }
    }

    private void workspace() {
        LinearLayout page = ui.workspace();
        NativeUi.Header header = ui.new Header("New chat", "Mobile project", this::settings, () -> {}, () -> {});
        page.addView(header); page.addView(ui.divider());
        ScrollView history = new ScrollView(this); history.setFillViewport(true);
        LinearLayout body = ui.padded(18, 25);
        body.addView(ui.welcome(ui.t("What shall we build today?"), ui.t("Describe your idea. Your agent takes it from here."), "Mobile project", ui.t("Run locally. Pick up anytime.")));
        history.addView(body); page.addView(history, new LinearLayout.LayoutParams(-1, 0, 1));
        NativeUi.Composer composer = ui.new Composer("Message Codex", () -> {}, () -> {}, () -> {}, () -> {});
        composer.model.bind("gpt-6.1-codex", "codex", "Choose model"); composer.permission.bind("Ask for approval", "shield-question", "Permissions");
        page.addView(composer); root.addView(page, new FrameLayout.LayoutParams(-1, -1));
        measured.put("header", header); measured.put("history", history); measured.put("composer", composer); measured.put("input", composer.input);
    }

    private void queue() throws Exception {
        LinearLayout page = ui.workspace();
        page.addView(ui.new Header("Queue drag verification", "spool", () -> {}, () -> {}, () -> {}));
        page.addView(ui.welcome("Queue drag verification", "Synthetic queued messages", "spool", ""), new LinearLayout.LayoutParams(-1, 0, 1));
        NativeUi.Composer composer = ui.new Composer("Message Codex", () -> {}, () -> {}, () -> {}, () -> {});
        queueProbe = new NativeQueuedMessages(ui, id -> {}, id -> {}, id -> {}, (id, before) -> {
            queueMoves.put(new JSONObject(java.util.Map.of("id", id, "before", before)));
            root.post(this::report);
        });
        JSONArray messages = new JSONArray();
        int count = Math.max(2, Math.min(20, getIntent().getIntExtra("queueCount", 3)));
        for (int i = 0; i < count; i++) messages.put(new JSONObject().put("id", "queued-" + i).put("message", "Queued message " + i));
        queueProbe.bind(messages, true, false);
        composer.addView(queueProbe, 0, new LinearLayout.LayoutParams(-1, -2));
        page.addView(composer); root.addView(page, new FrameLayout.LayoutParams(-1, -1));
        measured.put("queue", queueProbe); measured.put("composer", composer);
    }

    private void source() {
        codeWorker = java.util.concurrent.Executors.newSingleThreadExecutor();
        NativeSyntaxEngine engine = new NativeSyntaxEngine(path -> new java.io.InputStreamReader(getAssets().open("syntax/" + path), StandardCharsets.UTF_8));
        syntax = new NativeSyntax(codeWorker, (path, contents, dark) -> {
            try { return engine.highlight(path, contents, dark); }
            catch (Exception error) { syntaxError = error.toString(); throw error; }
        }, engine::close);
        ui.syntax = syntax;
        LinearLayout page = scrollPage();
        android.widget.HorizontalScrollView scroll = new android.widget.HorizontalScrollView(this);
        source = new NativeFileSource(ui, "fixture.ts", "export const ready = true;\n\tconst label = 'Native source';\n// 中文と日本語\nfunction render() { return ready; }\n", 2);
        scroll.addView(source); page.addView(scroll, new LinearLayout.LayoutParams(-1, -2)); measured.put("source", source);
    }

    private void panels() {
        LinearLayout page = ui.workspace();
        panelHeader = ui.new Header(ui.label("Review Android sidebar and Git history pagination", "检查 Android 右侧栏及 Git 历史分页显示效果"), "spool", () -> {}, () -> {}, this::openPanel);
        panelHeader.bindPeople(java.util.List.of(new JSONObject(java.util.Map.of("id", "synthetic"))));
        panelHeader.chatOptions(true, true, () -> {});
        page.addView(panelHeader); page.addView(ui.divider());
        page.addView(ui.welcome(ui.t("What shall we build today?"), "Synthetic panel verification", "spool", ""));
        root.addView(page, new FrameLayout.LayoutParams(-1, -1));
        measured.put("header", panelHeader); measured.put("title", panelHeader.title); measured.put("titleAction", panelHeader.titleAction);
        measured.put("openFiles", panelHeader.getChildAt(panelHeader.getChildCount() - 1));
        openPanel();
    }

    private void openPanel() {
        if (panelDrawer != null || panelClosing) return;
        NativeFileModel model = new NativeFileModel("synthetic");
        try { model.workspace = new JSONObject().put("path", "/synthetic/spool").put("available", true).put("kind", "main"); }
        catch (Exception error) { throw new IllegalStateException(error); }
        panelBrowser = new NativeFileBrowser(ui, "spool", model, null, (path, done) -> {
            try {
                if (path.contains("/git?")) {
                    if (!path.contains("view=history")) {
                        JSONArray files = new JSONArray()
                                .put(new JSONObject().put("path", "android/NativeGitPanel.java").put("status", "M").put("staged", true).put("additions", 12).put("deletions", 3))
                                .put(new JSONObject().put("path", "web/git-panel.tsx").put("status", "M").put("unstaged", true).put("additions", 8).put("deletions", 2))
                                .put(new JSONObject().put("path", "docs/ui.md").put("status", "??").put("untracked", true).put("additions", 4));
                        done.done(new JSONObject().put("repository", true).put("branch", "feature/android-ui").put("commit", "a".repeat(40)).put("files", files)
                                .put("remote", "origin").put("remote_branch", "feature/android-ui").put("upstream", "origin/feature/android-ui")
                                .put("ahead", 2).put("behind", 1).put("remote_allowed", true).put("writable", true)
                                .put("last_commit", new JSONObject().put("id", "a".repeat(40)).put("subject", "Polish Android Git panel").put("author", "Developer")), null);
                        return;
                    }
                    int offset = path.contains("cursor=") ? 50 : 0;
                    JSONObject result = new JSONObject().put("repository", true).put("branch", "main").put("commit", "a".repeat(40)).put("files", new JSONArray());
                    JSONArray commits = new JSONArray();
                    for (int i = offset; i < offset + 50; i++) commits.put(new JSONObject().put("id", String.format("%040x", i + 1))
                            .put("subject", ui.label("Synthetic history commit ", "示例历史提交 ") + (i + 1)).put("author", "Developer").put("time", 1794900000 - i * 3600).put("unpushed", i < 3));
                    result.put("commits", commits); if (offset == 0) result.put("next_cursor", "older");
                    if (offset == 0) done.done(result, null);
                    else {
                        historyPending = true; report();
                        root.postDelayed(() -> {
                            if (destroyed || panelBrowser == null) return;
                            try { pageBefore = panelViewport(); }
                            catch (Exception error) { throw new IllegalStateException(error); }
                            done.done(result, null); historyPages++; historyPending = false;
                            NativeAfterPaint.schedule(panelBrowser.gitPanel.content, () -> {
                                try { pageAfter = panelViewport(); report(); }
                                catch (Exception error) { throw new IllegalStateException(error); }
                            });
                        }, 2500);
                    }
                } else {
                    JSONArray files = new JSONArray();
                    for (String name : new String[]{"android", "docs", "internal", "tools", "web"}) files.put(new JSONObject().put("name", name).put("path", name).put("kind", "directory"));
                    files.put(new JSONObject().put("name", "README.md").put("path", "README.md").put("kind", "file"));
                    done.done(new JSONObject().put("path", ".").put("entries", files), null);
                }
            } catch (Exception error) { done.done(null, error); }
        }, file -> {}, url -> {}, this::closePanel, value -> {});
        panelBrowser.gitPanel.write = (path, body, done) -> done.done(new JSONObject(), null);
        panelDrawer = new NativeDrawer(ui, true); panelDrawer.sheet.addView(panelBrowser, new LinearLayout.LayoutParams(-1, -1));
        root.addView(panelDrawer, new FrameLayout.LayoutParams(-1, -1)); panelDrawer.show(false); panelBrowser.start();
        measured.put("projectTab", panelBrowser.panelTabs.action("project")); measured.put("gitTab", panelBrowser.panelTabs.action("git"));
        measured.put("historyTab", panelBrowser.gitPanel.tabs.button("history")); measured.put("gitScroll", panelBrowser.gitPanel.scroll);
        measured.put("closeFiles", panelBrowser.header.getChildAt(panelBrowser.header.getChildCount() - 1));
    }

    private void closePanel() {
        panelClosing = true;
        panelBrowser.deactivate(); panelDrawer.dismiss(); panelBrowser = null; panelDrawer = null;
        root.postDelayed(() -> { panelClosing = false; report(); }, 250);
    }

    private void sidebar() throws Exception {
        sidebarProbe = new NativeSidebar(ui, new NativeSidebarState(), id -> new JSONObject(), () -> {}, id -> {}, id -> {}, () -> {}, () -> {}, () -> {});
        JSONArray projects = new JSONArray().put(new JSONObject().put("id", "one").put("name", "spool")).put(new JSONObject().put("id", "two").put("name", "Android UI"));
        sidebarProbe.bind(new JSONObject().put("id", "viewer").put("nickname", "Developer"), projects, new JSONArray(), "", "", "", false);
        panelDrawer = new NativeDrawer(ui, false); panelDrawer.sheet.addView(sidebarProbe, new LinearLayout.LayoutParams(-1, -1));
        root.addView(panelDrawer, new FrameLayout.LayoutParams(-1, -1)); panelDrawer.show(false);
        measured.put("brandWhitespace", sidebarProbe.brand.getChildAt(1));
    }

    private JSONObject panelViewport() throws Exception {
        NativeGitPanel panel = panelBrowser.gitPanel; int offset = panel.scroll.getScrollY();
        JSONObject result = new JSONObject().put("scrollY", offset);
        for (int i = 0; i < panel.content.getChildCount(); i++) {
            View row = panel.content.getChildAt(i);
            if (row instanceof NativeGitHistoryRow && row.getBottom() > offset) {
                result.put("anchor", row.getContentDescription()).put("anchorY", row.getTop() - offset); break;
            }
        }
        return result;
    }

    private void pdf() throws Exception {
        pdfWorker = java.util.concurrent.Executors.newSingleThreadExecutor();
        byte[] bytes;
        try (java.io.InputStream input = getAssets().open("pdf-preview.pdf")) { bytes = input.readAllBytes(); }
        NativeFileData data = new NativeFileData("application/octet-stream", getIntent().getBooleanExtra("invalidPdf", false) ? "%PDF-1.4\ninvalid".getBytes(StandardCharsets.UTF_8) : bytes);
        JSONObject metadata = new JSONObject().put("name", "PDF 预览测试.pdf").put("path", "/work/PDF 预览测试.pdf").put("kind", "binary")
                .put("media_type", "application/pdf").put("size", bytes.length).put("external", true);
        pdfBrowser = new NativeFileBrowser(ui, "PDF preview test", new NativeFileModel("pdf-test"), null,
                (owner, path) -> new NativePdfPreview(owner, pdfWorker, target -> data, path),
                (path, done) -> {
                    try { done.done(path.contains("/files?") ? new JSONObject("{\"path\":\".\",\"entries\":[]}") : metadata, null); }
                    catch (Exception error) { done.done(null, error); }
                }, file -> {}, address -> {}, () -> {}, value -> {});
        root.addView(pdfBrowser, new FrameLayout.LayoutParams(-1, -1));
        pdfBrowser.start(); pdfBrowser.select(new NativeFileTarget(metadata.getString("path"), 0, 0));
    }

    private JSONObject bounds(View view) throws Exception {
        int[] position = new int[2]; view.getLocationOnScreen(position);
        return new JSONObject().put("x", position[0]).put("y", position[1]).put("width", view.getWidth()).put("height", view.getHeight());
    }

    private JSONObject textMetrics(TextView view) throws Exception {
        Layout layout = view.getLayout();
        float pixels = view.getTextSize();
        float sp = Build.VERSION.SDK_INT >= 34
                ? TypedValue.deriveDimension(TypedValue.COMPLEX_UNIT_SP, pixels, getResources().getDisplayMetrics())
                : pixels / getResources().getDisplayMetrics().scaledDensity;
        JSONObject box = bounds(view);
        JSONObject result = new JSONObject().put("bounds", box).put("type", view.getClass().getSimpleName())
                .put("text", view.getText().toString()).put("textLength", view.length())
                .put("contentDescription", String.valueOf(view.getContentDescription()))
                .put("fontSizePx", pixels).put("fontSizeSp", sp).put("lineHeightPx", view.getLineHeight())
                .put("availableWidthPx", view.getWidth() - view.getCompoundPaddingLeft() - view.getCompoundPaddingRight())
                .put("includeFontPadding", view.getIncludeFontPadding()).put("layoutReady", layout != null).put("enabled", view.isEnabled())
                .put("scrollX", view.getScrollX()).put("scrollY", view.getScrollY());
        JSONArray lines = new JSONArray();
        if (layout != null) {
            result.put("layoutHeightPx", layout.getHeight());
            for (int line = 0; line < layout.getLineCount(); line++) lines.put(new JSONObject()
                    .put("baseline", layout.getLineBaseline(line))
                    .put("screenBaselineY", box.getInt("y") + view.getTotalPaddingTop() - view.getScrollY() + layout.getLineBaseline(line))
                    .put("start", layout.getLineStart(line)).put("end", layout.getLineEnd(line)).put("width", layout.getLineWidth(line))
                    .put("top", layout.getLineTop(line)).put("bottom", layout.getLineBottom(line))
                    .put("height", layout.getLineBottom(line) - layout.getLineTop(line))
                    .put("ellipsisStart", layout.getEllipsisStart(line)).put("ellipsisCount", layout.getEllipsisCount(line)));
        }
        if (view instanceof EditText) result.put("selectionStart", view.getSelectionStart()).put("selectionEnd", view.getSelectionEnd()).put("focused", view.hasFocus());
        // Markwon 标题和行内代码可通过 span 改变度量，不能只报告 TextView 的基础字号。
        JSONArray runs = new JSONArray();
        if (view.getText() instanceof android.text.Spanned) {
            android.text.Spanned text = (android.text.Spanned) view.getText();
            for (int start = 0; start < text.length();) {
                int end = text.nextSpanTransition(start, text.length(), android.text.style.MetricAffectingSpan.class);
                android.text.TextPaint paint = new android.text.TextPaint(view.getPaint());
                for (android.text.style.MetricAffectingSpan span : text.getSpans(start, end, android.text.style.MetricAffectingSpan.class)) span.updateMeasureState(paint);
                runs.put(new JSONObject().put("start", start).put("end", end).put("fontSizePx", paint.getTextSize())); start = end;
            }
        }
        return result.put("lines", lines).put("metricRuns", runs);
    }

    private void textMetrics(View view, String path, JSONObject result) throws Exception {
        if (view.getVisibility() != View.VISIBLE) return;
        if (view instanceof TextView) result.put(path, textMetrics((TextView) view));
        if (view instanceof ViewGroup) {
            ViewGroup group = (ViewGroup) view;
            for (int i = 0; i < group.getChildCount(); i++) textMetrics(group.getChildAt(i), path + "/" + i, result);
        }
    }

    JSONObject snapshot() throws Exception {
            JSONObject boxes = new JSONObject(); for (Map.Entry<String, View> entry : measured.entrySet()) boxes.put(entry.getKey(), bounds(entry.getValue()));
            WindowInsets insets = root.getRootWindowInsets();
            JSONObject data = new JSONObject().put("screen", screen).put("locale", ui.locale).put("dark", ui.dark).put("api", Build.VERSION.SDK_INT)
                    .put("density", getResources().getDisplayMetrics().density).put("scaledDensity", getResources().getDisplayMetrics().scaledDensity)
                    .put("root", bounds(root)).put("paddingTop", root.getPaddingTop()).put("paddingBottom", root.getPaddingBottom()).put("boxes", boxes);
            if (Build.VERSION.SDK_INT >= 30 && insets != null) data.put("imeVisible", insets.isVisible(WindowInsets.Type.ime()));
            if (screen.equals("markdown")) data.put("markdownRenderer", "native-markdown-legacy").put("productionDefault", false);
            if (screen.equals("typography")) {
                JSONObject texts = new JSONObject(); textMetrics(root, "root", texts);
                boolean ready = typographyError == null && typographyFixture != null && texts.length() > 0 && root.getWidth() > 0;
                for (java.util.Iterator<String> keys = texts.keys(); keys.hasNext();) {
                    JSONObject text = texts.getJSONObject(keys.next());
                    if (text.getInt("textLength") > 0 && (!text.getBoolean("layoutReady") || text.getJSONArray("lines").length() == 0)) ready = false;
                }
                JSONObject typography = new JSONObject().put("case", typographyCase).put("baseline", typographySession == null ? "current-native" : "candidate-local-bindings")
                        .put("measurementScope", typographySession == null ? "mounted-text-views" : "registered-visible-views");
                if (typographySession != null) {
                    NativeTypographySession.Measured input = typographySession.measured("input");
                    typography.put("textSize", typographyRuntime.textSize()).put("typographyRevision", typographyRuntime.revision())
                            .put("layoutRevision", typographyRuntime.layoutRevision())
                            .put("applications", typographySession.applications).put("measurements", typographySession.measurements)
                            .put("rejectedMeasurements", typographySession.rejectedMeasurements).put("anchorRestores", typographySession.anchorRestores)
                            .put("iuiEvents", typographyIUIEvents);
                    if (input != null) typography.put("inputMeasurement", new JSONObject().put("height", input.height).put("lines", input.lines));
                }
                if (typographyHistory != null) {
                    JSONObject metrics = typographyHistory.metrics(); typography.put("markwon", metrics);
                    ready &= typographyHistory.pending() == 0 && metrics.getInt("parseErrors") == 0 && metrics.getInt("blocks") > 0
                            && !typographyHistory.hasPendingAdapterUpdates() && typographyHistory.getChildCount() > 0;
                    if (metrics.getInt("parseErrors") > 0) typography.put("error", "Production Markwon could not parse the synthetic fixture");
                    data.put("markdownRenderer", "markwon-recycler").put("productionDefault", true);
                }
                if (typographyError != null) typography.put("error", typographyError);
                if (typographyFixture != null) data.put("fixture", new JSONObject().put("version", typographyFixture.getInt("version"))
                        .put("timestamp", typographyFixture.getString("timestamp")));
                data.put("fontScale", getResources().getConfiguration().fontScale)
                        .put("textViews", texts).put("typography", typography.put("ready", ready));
            }
            if (appearanceRuntime != null) {
                NativeAppearanceSnapshot appearance = appearanceRuntime.snapshot(); JSONObject states = new JSONObject();
                for (String group : NativeAppearancePreferences.GROUPS) states.put(group, appearance.preferences.state(group).name());
                data.put("appearance", new JSONObject().put("preferences", appearance.preferences.json()).put("sequence", appearance.sequence)
                        .put("states", states).put("badFields", new JSONArray(appearance.preferences.badFields))
                        .put("paletteRevision", appearance.paletteRevision).put("typographyRevision", appearance.typographyRevision)
                        .put("layoutRevision", appearance.layoutRevision).put("shapeChanged", appearance.shapeChanged).put("motionChanged", appearance.motionChanged)
                        .put("events", appearanceEvents).put("writes", appearanceWrites).put("result", appearanceResult)
                        .put("draft", appearanceDraft != null).put("conflict", appearanceDraft != null && appearanceDraft.conflicted())
                        .put("motionSupported", appearance.system.motionSupported).put("contrastSupported", appearance.system.contrastSupported)
                        .put("transparencySupported", appearance.system.transparencySupported));
            }
            if (source != null) {
                android.text.Spanned text = (android.text.Spanned) source.getText();
                int colors = text.getSpans(0, text.length(), android.text.style.ForegroundColorSpan.class).length;
                data.put("syntaxColorSpans", colors).put("syntaxCharacters", text.length());
                if (syntaxError != null) data.put("syntaxError", syntaxError);
            }
            if (panelHeader != null) {
                data.put("panelOpen", panelBrowser != null || panelClosing).put("historyPages", historyPages).put("historyPending", historyPending)
                        .put("titleVisibleCharacters", panelHeader.title.getLayout() == null ? 0 : panelHeader.title.getLayout().getEllipsisStart(0))
                        .put("titleFocused", panelHeader.titleAction.hasFocus());
                if (panelBrowser != null) data.put("viewport", panelViewport());
                if (pageBefore != null) data.put("pageBefore", pageBefore);
                if (pageAfter != null) data.put("pageAfter", pageAfter);
            }
            if (sidebarProbe != null) {
                JSONArray pressed = new JSONArray();
                for (NativeProjectRow row : sidebarProbe.projectRows) pressed.put(row.isPressed());
                data.put("sidebarBackgroundPressed", panelDrawer.sheet.isPressed()).put("projectsPressed", pressed);
            }
            if (queueProbe != null) {
                JSONArray rows = new JSONArray();
                android.view.ViewGroup list = (android.view.ViewGroup) queueProbe.getChildAt(0);
                for (int i = 0; i < list.getChildCount(); i++) {
                    android.view.ViewGroup row = (android.view.ViewGroup) list.getChildAt(i);
                    rows.put(new JSONObject().put("id", row.getTag()).put("bounds", bounds(row)).put("grip", bounds(row.getChildAt(0)))
                            .put("translationY", row.getTranslationY()).put("elevation", row.getElevation()));
                }
                data.put("queueRows", rows).put("queueMoves", queueMoves).put("queueScroll", queueProbe.getScrollY())
                        .put("queueCanScrollDown", queueProbe.canScrollVertically(1));
            }
            if (pdfBrowser != null) {
                NativePdfPreview pdf = pdfBrowser.preview.pdf;
                data.put("pdfOpen", pdf != null);
                if (pdf != null) {
                    data.put("pdfPosition", pdf.position.getText()).put("pdfZoom", pdf.page.zoom()).put("pdfReady", pdf.status.getVisibility() == View.GONE)
                            .put("pdfStatus", pdf.status.getText()).put("pdfPage", pdf.page.getContentDescription())
                            .put("pdfPageWidth", pdf.page.pageWidth()).put("pdfPageHeight", pdf.page.pageHeight()).put("pdfBitmapPixels", pdf.page.bitmapPixels())
                            .put("pdfScroll", pdf.page.scrollOffset()).put("pdfCachedPages", pdf.page.cachedPages());
                    boxes.put("pdfNext", bounds(pdf.next)).put("pdfPrevious", bounds(pdf.previous)).put("pdfZoomIn", bounds(pdf.zoomIn))
                            .put("pdfFit", bounds(pdf.fit)).put("pdfClose", bounds(pdfBrowser.preview.close)).put("pdfViewport", bounds(pdf.page));
                }
            }
            data.put("settingsShowing", settings != null && settings.isShowing()).put("languageMenuShowing", ui.activePopover != null && ui.activePopover.isShowing());
            if (screen.equals("language") && ui.activePopover != null) {
                JSONArray options = new JSONArray();
                for (int i = 0; i < ui.activePopover.content.getChildCount(); i++) options.put(String.valueOf(ui.activePopover.content.getChildAt(i).getContentDescription()));
                data.put("languageOptions", options);
            }
            return data;
    }

    private void save(String name, JSONObject value) throws Exception {
        try (FileOutputStream output = new FileOutputStream(new File(getFilesDir(), name))) { output.write(value.toString(2).getBytes(StandardCharsets.UTF_8)); }
    }

    private void report() {
        if (root.getWidth() == 0) return;
        try {
            save("probe.json", snapshot());
            if (!imeRequested && screen.equals("workspace") && getIntent().getBooleanExtra("imeProbe", false)) {
                imeRequested = true; root.postDelayed(this::imeProbe, 500);
            }
            if (!destroyed && source != null && syntaxError == null && ((android.text.Spanned) source.getText()).getSpans(0, source.length(), android.text.style.ForegroundColorSpan.class).length == 0)
                root.postDelayed(this::report, 150);
            if (!destroyed && typographyHistory != null && typographyHistory.pending() > 0) root.postDelayed(this::report, 150);
            if (!destroyed && pdfBrowser != null) root.postDelayed(this::report, 150);
            if (!destroyed && sidebarProbe != null) root.postDelayed(this::report, 150);
            if (!destroyed && queueProbe != null) root.postDelayed(this::report, 50);
        } catch (Exception error) { android.util.Log.e("SpoolNativeVerify", "Cannot save synthetic layout report", error); }
    }

    private void imeProbe() {
        JSONObject result = new JSONObject();
        EditText input = (EditText) measured.get("input");
        android.view.inputmethod.InputMethodManager manager = getSystemService(android.view.inputmethod.InputMethodManager.class);
        try {
            result.put("before", snapshot()); input.requestFocus();
            manager.showSoftInput(input, android.view.inputmethod.InputMethodManager.SHOW_IMPLICIT);
            awaitIme(true, 100, () -> {
                try {
                    result.put("visible", snapshot()); input.setText("Native\nTest\nTest\nTest");
                    root.postDelayed(() -> {
                        try {
                            result.put("grown", snapshot()); manager.hideSoftInputFromWindow(input.getWindowToken(), 0);
                            awaitIme(false, 100, () -> {
                                try { result.put("hidden", snapshot()); save("ime.json", result); }
                                catch (Exception error) { imeError(result, error); }
                            }, result);
                        } catch (Exception error) { imeError(result, error); }
                    }, 500);
                } catch (Exception error) { imeError(result, error); }
            }, result);
        } catch (Exception error) { imeError(result, error); }
    }

    private void awaitIme(boolean visible, int attempts, Runnable ready, JSONObject result) {
        if (destroyed) return;
        WindowInsets insets = root.getRootWindowInsets();
        if (Build.VERSION.SDK_INT >= 30 && insets != null && insets.isVisible(WindowInsets.Type.ime()) == visible) {
            root.postDelayed(() -> { if (!destroyed) ready.run(); }, 350);
        } else if (attempts > 0) root.postDelayed(() -> awaitIme(visible, attempts - 1, ready, result), 100);
        else imeError(result, new IllegalStateException("IME did not become " + visible));
    }

    private void imeError(JSONObject result, Exception error) {
        try { result.put("error", error.toString()); save("ime.json", result); }
        catch (Exception failure) { android.util.Log.e("SpoolNativeVerify", "Cannot save IME result", failure); }
    }

    @Override protected void onDestroy() {
        destroyed = true;
        if (appearanceBackRegistered && Build.VERSION.SDK_INT >= 33) {
            getOnBackInvokedDispatcher().unregisterOnBackInvokedCallback(appearanceBack); appearanceBackRegistered = false;
        }
        if (typographySubscription != null) typographySubscription.close();
        if (appearanceSubscription != null) appearanceSubscription.close();
        if (appearanceSystem != null) appearanceSystem.close();
        if (appearanceDraft != null) appearanceDraft.close();
        if (chatPresentation != null) chatPresentation.close();
        else if (typographySession != null) typographySession.close();
        if (settings != null) settings.dismiss(); if (avatars != null) avatars.clear();
        if (syntax != null) syntax.close(); if (codeWorker != null) codeWorker.shutdown();
        if (pdfBrowser != null) pdfBrowser.deactivate(); if (pdfWorker != null) pdfWorker.shutdown();
        if (panelBrowser != null) panelBrowser.deactivate();
        if (typographyHistory != null) typographyHistory.dispose();
        if (typographyIUI != null) typographyIUI.close();
        if (ui != null) ui.dismissMenus(); super.onDestroy();
    }
}
