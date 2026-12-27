package com.cloudgeek.spool.android;

import android.app.Dialog;
import android.graphics.drawable.ColorDrawable;
import android.os.Build;
import android.view.Gravity;
import android.view.View;
import android.view.Window;
import android.view.WindowInsets;
import android.view.WindowManager;
import android.widget.FrameLayout;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.function.BiConsumer;
import java.util.function.Consumer;

/** Device-wide notification preferences, with explicit scope and independent server controls. */
final class NativePushSettings extends Dialog {
    record Server(String id, String name, String account, String source, boolean trusted,
            boolean enabled, String status, String detail, boolean ready, boolean problem) {}
    record State(boolean enabled, boolean permitted, java.util.Set<String> blockedChannels, List<Server> servers) {
        State(boolean enabled, boolean permitted, List<Server> servers) { this(enabled, permitted, java.util.Set.of(), servers); }
    }
    static String summary(android.content.Context context, String locale, State state) {
        if (!state.enabled()) return NativePush.text(context, locale, R.string.push_disabled);
        if (!state.permitted()) return NativePush.text(context, locale, R.string.push_permission_title);
        long ready = state.servers().stream().filter(Server::ready).count();
        return String.format(java.util.Locale.forLanguageTag(locale), NativePush.text(context, locale, R.string.push_summary), ready);
    }

    final NativeUi ui;
    private final NativeDomainPresentation presentation;
    final LinearLayout page, content, permission, ownServers, trustedServers;
    final ScrollView scroll;
    final NativeSwitch enabled;
    final TextView summary, empty;
    final Map<String, ServerRow> rows = new LinkedHashMap<>();
    private final Map<String, TextView> channelStatuses = new LinkedHashMap<>();
    private final Consumer<Boolean> enable;
    private final BiConsumer<String, Boolean> serverEnable;
    private boolean binding;
    private List<String> identities = List.of();
    private android.window.OnBackInvokedCallback backCallback;

    NativePushSettings(NativeUi parent, Consumer<Boolean> enable, BiConsumer<String, Boolean> serverEnable,
            Runnable permissionRequest, Runnable system, Consumer<String> channel) {
        super(parent.context);
        page = parent.column();
        presentation = new NativeDomainPresentation(parent, page);
        NativeUi ui = presentation.ui;
        this.ui = ui; this.enable = enable; this.serverEnable = serverEnable;
        requestWindowFeature(Window.FEATURE_NO_TITLE);
        page.setBackgroundColor(ui.sidebar);
        LinearLayout header = ui.toolbar(text(R.string.push_settings), this::dismiss);
        header.setMinimumHeight(ui.dp(60)); header.setBackgroundColor(ui.surface);
        presentation.text((TextView) header.getChildAt(1), "text.heading.md");
        page.addView(header); page.addView(ui.divider());
        content = ui.padded(20, 24); presentation.padding(content, 24, 24);
        // Keep long server names readable on phones and avoid stretched rows on tablets.
        FrameLayout centered = new FrameLayout(ui.context) {
            @Override protected void onMeasure(int widthSpec, int heightSpec) {
                int width = MeasureSpec.getSize(widthSpec), column = Math.min(width, ui.dp(640));
                content.measure(MeasureSpec.makeMeasureSpec(column, MeasureSpec.EXACTLY), MeasureSpec.makeMeasureSpec(0, MeasureSpec.UNSPECIFIED));
                setMeasuredDimension(width, content.getMeasuredHeight());
            }
        };
        centered.addView(content, new FrameLayout.LayoutParams(-1, -2, Gravity.TOP | Gravity.CENTER_HORIZONTAL));
        scroll = NativeDomainPresentation.scroll(ui); scroll.setFillViewport(true); scroll.setVerticalScrollBarEnabled(false); scroll.addView(centered);
        page.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));

        TextView intro = presentation.label(text(R.string.push_intro), "text.secondary");
        content.addView(intro); gap(content, 20);
        LinearLayout master = card();
        LinearLayout masterRow = row(master);
        icon(masterRow, "bell", ui.text);
        LinearLayout masterLabels = labels(masterRow, text(R.string.push_enable), text(R.string.push_scope_short));
        masterLabels.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO_HIDE_DESCENDANTS);
        enabled = new NativeSwitch(ui, text(R.string.push_enable) + ". " + text(R.string.push_scope_short)); masterRow.addView(enabled);
        // The row extends the touch target without becoming a second accessible switch.
        masterRow.setOnClickListener(view -> enabled.performClick());
        masterRow.setFocusable(false);
        masterRow.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
        enabled.setOnCheckedChangeListener((button, value) -> { if (!binding) enable.accept(value); });
        summary = presentation.label("", "text.secondary"); summary.setPadding(ui.dp(16), 0, ui.dp(16), ui.dp(16));
        presentation.padding(summary, 0, 16);
        summary.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        master.addView(summary); content.addView(master);

        permission = ui.padded(16, 16); presentation.padding(permission, 16, 16);
        presentation.paint(permission, next -> permission.setBackground(ui.shape(new WebPalette(next.dark).noticeBg, presentation.corner(next, 12), 0)));
        TextView permissionTitle = presentation.label(text(R.string.push_permission_title), "text.label"); presentation.textColor(permissionTitle, next -> new WebPalette(next.dark).noticeText);
        permission.addView(permissionTitle); gap(permission, 6);
        TextView permissionHelp = presentation.label(text(R.string.push_denied), "text.secondary");
        presentation.textColor(permissionHelp, next -> new WebPalette(next.dark).noticeText);
        permission.addView(permissionHelp); gap(permission, 12);
        permission.addView(presentation.button(text(R.string.push_permission_action), false, permissionRequest));
        LinearLayout.LayoutParams permissionParams = new LinearLayout.LayoutParams(-1, -2); permissionParams.topMargin = ui.dp(12);
        content.addView(permission, permissionParams);

        heading(R.string.push_servers);
        TextView scope = presentation.label(text(R.string.push_scope), "text.secondary");
        content.addView(scope); gap(content, 12);
        ownServers = card(); content.addView(ownServers);
        empty = presentation.label(text(R.string.push_no_servers), "text.secondary"); empty.setPadding(ui.dp(16), ui.dp(20), ui.dp(16), ui.dp(20));
        presentation.padding(empty, 20, 20);
        ownServers.addView(empty);

        heading(R.string.push_trusted_servers);
        TextView trustHelp = presentation.label(text(R.string.push_trusted_scope), "text.secondary");
        content.addView(trustHelp); gap(content, 12);
        trustedServers = card(); content.addView(trustedServers);

        heading(R.string.push_types);
        LinearLayout types = card();
        channelRow(types, NativePush.RESULTS, "circle_check", R.string.push_results, R.string.push_results_help, channel);
        types.addView(ui.divider());
        channelRow(types, NativePush.APPROVALS, "shield_question", R.string.push_approvals, R.string.push_approvals_help, channel);
        types.addView(ui.divider());
        channelRow(types, NativePush.MESSAGES, "messages_square", R.string.push_messages, R.string.push_messages_help, channel);
        content.addView(types); gap(content, 10);
        TextView channelHelp = presentation.label(text(R.string.push_channels_help), "text.secondary");
        content.addView(channelHelp); gap(content, 14);
        android.widget.Button systemButton = presentation.quiet(text(R.string.push_system_settings), system);
        ui.setButtonIcon(systemButton, "external_link"); content.addView(systemButton);

        setContentView(page); setCanceledOnTouchOutside(false);
        setOnKeyListener((dialog, code, event) -> {
            if (code != android.view.KeyEvent.KEYCODE_ESCAPE) return false;
            if (event.getAction() == android.view.KeyEvent.ACTION_UP && !event.isCanceled()) dismiss();
            return true;
        });
        Window window = getWindow();
        if (window != null) {
            window.setBackgroundDrawable(new ColorDrawable(ui.sidebar));
            window.clearFlags(WindowManager.LayoutParams.FLAG_DIM_BEHIND);
            window.setStatusBarColor(ui.surface); window.setNavigationBarColor(ui.sidebar);
            window.getDecorView().setSystemUiVisibility(ui.dark ? 0 : View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR | View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR);
            if (Build.VERSION.SDK_INT >= 30) window.setDecorFitsSystemWindows(false);
        }
        page.setOnApplyWindowInsetsListener((view, insets) -> {
            if (Build.VERSION.SDK_INT >= 30) {
                android.graphics.Insets bars = insets.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout());
                view.setPadding(bars.left, bars.top, bars.right, bars.bottom);
            } else view.setPadding(insets.getSystemWindowInsetLeft(), insets.getSystemWindowInsetTop(), insets.getSystemWindowInsetRight(), insets.getSystemWindowInsetBottom());
            return insets;
        });
    }

    String text(int id) { return NativePush.text(ui.context, ui.locale, id); }
    private void gap(LinearLayout parent, int height) { parent.addView(presentation.gap(height)); }
    private LinearLayout card() { LinearLayout card = ui.column(); presentation.surface(card, "elevated", 12, true); return card; }
    private LinearLayout row(LinearLayout parent) {
        LinearLayout row = ui.row(); row.setPadding(ui.dp(16), ui.dp(16), ui.dp(16), ui.dp(16));
        presentation.padding(row, 16, 16);
        row.setMinimumHeight(ui.dp(76)); parent.addView(row); return row;
    }
    private void heading(int label) {
        gap(content, 26); TextView heading = presentation.label(text(label), "text.label");
        heading.setPadding(ui.dp(2), 0, 0, ui.dp(10));
        presentation.padding(heading, 0, 10); androidx.core.view.ViewCompat.setAccessibilityHeading(heading, true); content.addView(heading);
    }
    private void icon(LinearLayout row, String kind, int tint) {
        ImageView image = new ImageView(ui.context); image.setImageDrawable(NativeIcons.drawable(ui.context, kind, tint, ui.dp(20)));
        image.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
        LinearLayout.LayoutParams box = new LinearLayout.LayoutParams(ui.dp(22), ui.dp(22)); box.setMarginEnd(ui.dp(12)); row.addView(image, box);
    }
    private LinearLayout labels(LinearLayout row, String title, String subtitle) {
        LinearLayout column = ui.column(); TextView label = presentation.label(title, "text.label"); column.addView(label);
        if (!subtitle.isEmpty()) {
            gap(column, 5); TextView help = presentation.label(subtitle, "text.secondary");  column.addView(help);
        }
        LinearLayout.LayoutParams fill = new LinearLayout.LayoutParams(0, -2, 1); fill.setMarginEnd(ui.dp(12)); row.addView(column, fill); return column;
    }
    private void channelRow(LinearLayout parent, String channel, String kind, int title, int subtitle, Consumer<String> open) {
        LinearLayout row = row(parent); icon(row, kind, ui.muted);
        LinearLayout copy = labels(row, text(title), text(subtitle));
        TextView blocked = presentation.label(text(R.string.push_channel_blocked), "text.secondary");
        presentation.textColor(blocked, next -> new WebPalette(next.dark).noticeText);
        blocked.setPadding(0, ui.dp(5), 0, 0);
        presentation.padding(blocked, 5, 0); blocked.setVisibility(View.GONE); copy.addView(blocked);
        channelStatuses.put(channel, blocked);
        icon(row, "chevron_right", ui.muted);
        androidx.core.view.ViewCompat.setScreenReaderFocusable(row, true);
        row.setBackground(ui.states(0, 12, 0, ui.controlActive, 0)); row.setFocusable(true); ui.buttonKeys(row); row.setOnClickListener(view -> open.accept(channel));
    }

    void bind(State state) {
        binding = true; enabled.setChecked(state.enabled()); binding = false;
        permission.setVisibility(state.enabled() && !state.permitted() ? View.VISIBLE : View.GONE);
        summary.setText(summary(ui.context, ui.locale, state));
        channelStatuses.forEach((id, view) -> view.setVisibility(state.blockedChannels().contains(id) ? View.VISIBLE : View.GONE));
        List<String> next = state.servers().stream().map(server -> server.id() + ":" + server.trusted()).toList();
        if (!identities.equals(next)) {
            identities = next; rows.clear(); ownServers.removeAllViews(); trustedServers.removeAllViews();
            for (Server server : state.servers()) {
                LinearLayout parent = server.trusted() ? trustedServers : ownServers;
                if (parent.getChildCount() > 0) parent.addView(ui.divider());
                ServerRow row = new ServerRow(server); rows.put(server.id(), row); parent.addView(row);
            }
            if (state.servers().stream().noneMatch(server -> !server.trusted())) ownServers.addView(empty);
        }
        trustedServers.setVisibility(state.servers().stream().anyMatch(Server::trusted) ? View.VISIBLE : View.GONE);
        for (Server server : state.servers()) rows.get(server.id()).bind(server);
    }

    final class ServerRow extends LinearLayout {
        final TextView name, account, state, detail;
        final NativeSwitch toggle;
        final String id;
        ServerRow(Server server) {
            super(ui.context); id = server.id(); setOrientation(VERTICAL); setPadding(ui.dp(16), ui.dp(16), ui.dp(16), ui.dp(16));
            presentation.padding(this, 16, 16);
            LinearLayout top = ui.row(), titles = ui.column();
            name = presentation.label(server.name(), "text.label"); titles.addView(name);
            account = presentation.label("", "text.secondary"); account.setPadding(0, ui.dp(5), 0, 0);
        presentation.padding(account, 5, 0); titles.addView(account);
            LinearLayout.LayoutParams fill = new LinearLayout.LayoutParams(0, -2, 1); fill.setMarginEnd(ui.dp(12)); top.addView(titles, fill);
            toggle = new NativeSwitch(ui, server.name()); top.addView(toggle); addView(top);
            toggle.setOnCheckedChangeListener((button, value) -> { if (!binding) serverEnable.accept(id, value); });
            state = presentation.label("", "text.secondary"); state.setPadding(0, ui.dp(12), 0, 0);
        presentation.padding(state, 12, 0); addView(state);
            detail = presentation.label("", "text.secondary");  detail.setPadding(0, ui.dp(5), 0, 0);
        presentation.padding(detail, 5, 0); addView(detail);
        }
        void bind(Server server) {
            name.setText(server.name());
            String identity = server.account();
            if (server.trusted()) identity += (identity.isEmpty() ? "" : " · ") + server.source();
            account.setText(identity); account.setVisibility(identity.isEmpty() ? View.GONE : View.VISIBLE);
            binding = true; toggle.setChecked(server.enabled()); binding = false;
            toggle.setContentDescription(String.format(java.util.Locale.forLanguageTag(ui.locale), text(R.string.push_server_toggle), server.name()));
            state.setText(server.status()); presentation.textColor(state, server.ready() ? "success" : server.problem() ? "error" : "muted");
            detail.setText(server.detail()); detail.setVisibility(server.detail().isEmpty() ? View.GONE : View.VISIBLE);
        }
    }

    @Override public void show() {
        ui.dismissMenus(); super.show();
        Window window = getWindow();
        if (window != null) {
            window.getDecorView().setPadding(0, 0, 0, 0);
            window.setLayout(WindowManager.LayoutParams.MATCH_PARENT, WindowManager.LayoutParams.MATCH_PARENT);
        }
        if (Build.VERSION.SDK_INT >= 33 && backCallback == null) {
            backCallback = this::dismiss;
            getOnBackInvokedDispatcher().registerOnBackInvokedCallback(android.window.OnBackInvokedDispatcher.PRIORITY_DEFAULT, backCallback);
        }
        page.requestApplyInsets();
    }

    @Override public void dismiss() {
        if (Build.VERSION.SDK_INT >= 33 && backCallback != null) {
            getOnBackInvokedDispatcher().unregisterOnBackInvokedCallback(backCallback);
            backCallback = null;
        }
        super.dismiss(); presentation.close();
    }
}
