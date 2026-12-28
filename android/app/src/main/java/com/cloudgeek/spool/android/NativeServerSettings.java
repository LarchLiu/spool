package com.cloudgeek.spool.android;

import android.text.InputFilter;
import android.view.KeyEvent;
import android.view.inputmethod.EditorInfo;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.util.function.Consumer;

/** Shared inline identity fields for new and saved server connections. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeServerSettings extends LinearLayout {
    final EditText name;
    final NativeSwitch enabled;
    private final Consumer<String> rename;
    private final Runnable versionChanged;
    private String savedName;
    private String boundServerID = "", serverVersion = "";
    private long versionToken;
    private boolean binding;
    NativeServerSettings(NativeUi ui, ServerProfiles.Server server, Consumer<Boolean> enable, Consumer<String> rename) {
        this(ui, server, enable, rename, () -> {});
    }
    NativeServerSettings(NativeUi ui, ServerProfiles.Server server, Consumer<Boolean> enable, Consumer<String> rename, Runnable versionChanged) {
        super(ui.context); setOrientation(VERTICAL);
        this.rename = rename;
        this.versionChanged = versionChanged;
        LinearLayout identity = ui.row(); identity.setGravity(android.view.Gravity.CENTER_VERTICAL);
        TextView caption = NativeDomainPresentation.label(ui, ui.t("Display name (optional)"), "text.label", 12, ui.text);
        if (NativeDomainPresentation.find(ui) == null) ui.typography(caption, 12, ui.text, 500);
        LayoutParams captionParams = new LayoutParams(0, -2, 1); captionParams.setMarginEnd(ui.dp(16));
        identity.addView(caption, captionParams);
        name = ui.field(server.serverName, false);
        if (NativeDomainPresentation.find(ui) == null) ui.typography(name, 12, ui.text, 400);
        else NativeDomainPresentation.bindText(ui, name, "text.input");
        name.setPadding(ui.dp(10), ui.dp(6), ui.dp(10), ui.dp(6)); NativeDomainPresentation.bindPadding(ui, name, 6, 6);
        name.setId(android.view.View.generateViewId()); caption.setLabelFor(name.getId());
        name.setContentDescription(ui.t("Display name (optional)"));
        name.setImportantForAutofill(IMPORTANT_FOR_AUTOFILL_NO);
        name.setFilters(new InputFilter[] {new InputFilter.LengthFilter(80)});
        name.setImeOptions(EditorInfo.IME_ACTION_DONE);
        name.setMinimumHeight(ui.dp(32));
        identity.addView(name, new LayoutParams(0, NativeDomainPresentation.find(ui) == null ? ui.dp(32) : -2, 1));
        NativeDomainPresentation.bindPadding(ui, name, 6, 6);
        addView(identity); addView(NativeDomainPresentation.gap(ui, 8));
        TextView help = NativeDomainPresentation.label(ui, ui.t("Leave blank to use the name from the server's settings."), "text.secondary", 11, ui.muted);
        if (NativeDomainPresentation.find(ui) == null) ui.fixedLineHeight(help, 1.5f); addView(help); addView(NativeDomainPresentation.gap(ui, 10));
        LinearLayout connection = ui.row();
        TextView label = NativeDomainPresentation.label(ui, ui.t("Connect to this server"), "text.label", 12, ui.text);
        connection.addView(label, new LayoutParams(0, -2, 1));
        enabled = new NativeSwitch(ui, ui.t("Connect to this server")); enabled.setChecked(server.enabled);
        enabled.setOnCheckedChangeListener((button, checked) -> { if (!binding) enable.accept(checked); });
        connection.addView(enabled); addView(connection, new LayoutParams(-1, -2));
        bind(server);
        name.setOnFocusChangeListener((view, focused) -> { if (!focused) commitName(); });
        name.setOnEditorActionListener((view, action, event) -> {
            if (action != EditorInfo.IME_ACTION_DONE && (event == null || event.getKeyCode() != KeyEvent.KEYCODE_ENTER)) return false;
            if (event == null || event.getAction() == KeyEvent.ACTION_UP) commitName();
            return true;
        });
    }
    void bind(ServerProfiles.Server server) {
        if (!boundServerID.equals(server.id)) {
            boundServerID = server.id;
            serverVersion = "";
            ++versionToken;
        }
        savedName = server.name;
        if (!name.hasFocus() && !name.getText().toString().equals(server.name)) name.setText(server.name);
        name.setHint(ServerProfiles.serverName(server.serverName));
        binding = true; enabled.setChecked(server.enabled); binding = false;
        versionChanged.run();
    }
    long beginVersionLoad() {
        serverVersion = "";
        versionChanged.run();
        return ++versionToken;
    }
    boolean bindVersion(long token, String serverID, String version) {
        if (token != versionToken || !boundServerID.equals(serverID)) return false;
        serverVersion = version == null ? "" : version.trim();
        versionChanged.run();
        return true;
    }
    void bindVersion(String version) {
        bindVersion(++versionToken, boundServerID, version);
    }
    String versionSuffix() { return serverVersion.isEmpty() ? "" : "\u2002v" + serverVersion; }
    void commitName() {
        String value = name.getText().toString().trim();
        if (value.equals(savedName)) return;
        savedName = value;
        rename.accept(value);
    }
}
