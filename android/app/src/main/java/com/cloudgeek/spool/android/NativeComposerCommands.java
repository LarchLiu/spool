package com.cloudgeek.spool.android;

import android.text.Editable;
import android.text.TextWatcher;
import android.view.KeyEvent;
import android.view.View;
import android.widget.LinearLayout;
import android.widget.TextView;

/** Owns native slash completion without taking the EditText's focus or replacing its document. */
final class NativeComposerCommands {
    interface ClientMenu {
        java.util.List<NativeSlashCommand> suggestions(String text);
        void select(NativeSlashCommand command);
        boolean canBack();
        boolean back();
        boolean commandsEnabled();
    }
    ClientMenu clientMenu;
    final TextView hint;
    final NativePopover menu;
    final java.util.List<NativeSlashCommandMenu> options = new java.util.ArrayList<>();
    NativeCommandNotice notice;
    TextView error;
    private LinearLayout errorRow;
    private final NativeUi ui;
    private final NativeDomainPresentation chrome;
    private final NativeUi.Composer composer;
    private boolean writable, posting, running, dismissed, hiding, localMenu, wikiMenu;
    private int handledKey;
    private int activeIndex;
    private java.util.List<NativeSlashCommand> catalog = java.util.Collections.emptyList(), suggestions;
    private String catalogKey = "", selectionKey = "", renderedKey = "";
    private String catalogMessage = "", catalogBackend = "";
    private boolean prepareAllowed, preparing, prepareVisible;
    private Runnable prepareAgent;
    LinearLayout prepareRow;

    void prepareAgent(boolean allowed, boolean pending, Runnable action) {
        if (prepareAllowed == allowed && preparing == pending && prepareAgent == action) return;
        prepareAllowed = allowed; preparing = pending; prepareAgent = action; refresh();
    }

    private int optionCount() { return options.size() + (prepareRow == null ? 0 : 1); }
    private View activeRow() { return activeIndex < options.size() ? options.get(activeIndex) : prepareRow; }
    private void markActive() {
        for (int i = 0; i < options.size(); i++) options.get(i).setActive(i == activeIndex);
        if (prepareRow != null) {
            boolean active = activeIndex == options.size(); prepareRow.setSelected(active);
            prepareRow.setBackground(menu.ui.states(active ? menu.ui.selected : 0,
                    menu.presentation.corner(menu.presentation.snapshot(), 7), 0, menu.ui.selected, 0));
        }
    }
    /** While a turn runs, the draft waits for its end or is steered into it; set by the composer's owner. */
    Runnable queue, steer;
    private String noticeText = "", errorText = "";
    private org.json.JSONObject libraryCatalog, librarySelection;
    private org.json.JSONArray librarySelected = new org.json.JSONArray();
    private String libraryScope = "", libraryState = "";
    private boolean libraryAllowed, libraryPending, libraryMenu, libraryFromStatus;
    private java.util.function.BiConsumer<String, Boolean> libraryToggle;
    private Runnable libraryRestore;
    LinearLayout libraryStatus;

    NativeComposerCommands(NativeUi parent, NativeUi.Composer composer, Runnable submit) {
        NativeDomainPresentation owner = NativeDomainPresentation.find(parent);
        chrome = owner == null ? new NativeDomainPresentation(parent, composer) : owner;
        NativeUi ui = chrome.ui; this.ui = ui; this.composer = composer;
        hint = chrome.meta(ui.t("/goal <condition> · /goal to view · /goal clear to remove"));
        hint.setPadding(ui.dp(19), 0, ui.dp(19), 0); chrome.padding(hint, 0, 8); hint.setVisibility(View.GONE);
        composer.box.addView(hint, composer.box.getChildCount() - 1, new LinearLayout.LayoutParams(-1, -2));
        menu = NativePopover.commands(parent);
        menu.content.setContentDescription(ui.t("Chat commands"));
        menu.dismissed = () -> {
            if (!hiding) {
                if (libraryMenu) closeLibrary(false, false);
                else dismissed = true;
            }
        };
        composer.input.setFilters(new android.text.InputFilter[] {new android.text.InputFilter.LengthFilter(131072)});
        composer.input.addTextChangedListener(new TextWatcher() {
            public void beforeTextChanged(CharSequence text, int start, int count, int after) {}
            public void onTextChanged(CharSequence text, int start, int before, int count) { dismissed = false; refresh(); }
            public void afterTextChanged(Editable text) {}
        });
        composer.input.setOnFocusChangeListener((view, focus) -> {
            if (!focus && libraryMenu) closeLibrary(false, false);
            else refresh();
        });
        composer.input.setOnKeyListener((view, key, event) -> {
            if (event.getAction() == KeyEvent.ACTION_UP && handledKey == key) { handledKey = 0; return true; }
            if (event.getAction() != KeyEvent.ACTION_DOWN || composing()) return false;
            boolean direct = event.isMetaPressed() || event.isCtrlPressed();
            boolean complete = menu.isShowing() && optionCount() > 0 && (key == KeyEvent.KEYCODE_DPAD_RIGHT && suggestions != null && activeIndex < suggestions.size() && (suggestions.get(activeIndex).local || suggestions.get(activeIndex).name.equals("wiki"))
                    || key == KeyEvent.KEYCODE_TAB || key == KeyEvent.KEYCODE_ENTER
                    && !direct && !event.isAltPressed() && !event.isShiftPressed());
            boolean navigation = menu.isShowing() && optionCount() > 0 && (key == KeyEvent.KEYCODE_DPAD_DOWN || key == KeyEvent.KEYCODE_DPAD_UP);
            boolean escape = menu.isShowing() && key == KeyEvent.KEYCODE_ESCAPE;
            boolean back = menu.isShowing() && key == KeyEvent.KEYCODE_DPAD_LEFT && (libraryMenu || wikiMenu || clientMenu != null && clientMenu.canBack());
            // Enter sends and Shift+Enter breaks the line. A touch keyboard has no
            // Shift+Enter, so its Enter keeps the line break and the button sends.
            boolean hardware = (event.getFlags() & KeyEvent.FLAG_SOFT_KEYBOARD) == 0
                    && event.getDeviceId() != android.view.KeyCharacterMap.VIRTUAL_KEYBOARD;
            boolean send = key == KeyEvent.KEYCODE_ENTER && !event.isShiftPressed()
                    && (direct || event.isAltPressed() || hardware);
            if (!complete && !navigation && !escape && !back && !send) return false;
            handledKey = key;
            if (event.getRepeatCount() != 0) return true;
            if (complete) {
                // 补全键只切换 MCP 项；无匹配时不能误触恢复默认按钮。
                if (!libraryMenu || suggestions.get(activeIndex).name.startsWith(NativeLibraryMcps.ITEM)) select();
            } else if (navigation) {
                activeIndex = (activeIndex + (key == KeyEvent.KEYCODE_DPAD_DOWN ? 1 : optionCount() - 1)) % optionCount();
                markActive(); menu.reveal(activeRow());
            } else if (back) { if (libraryMenu) closeLibrary(true, true); else if (wikiMenu) wikiBack(); else clientMenu.back(); }
            else if (escape) { if (libraryMenu) closeLibrary(false, true); else { dismissed = true; hide(); } }
            else if (send && !libraryMenu && writable && !posting) {
                // The key never stops a running turn; that is the button's job.
                if (composer.hasVoiceClip || !running) submit.run();
                else if (direct && steer != null) steer.run();
                else if (queue != null) queue.run();
            }
            return true;
        });
        composer.addOnAttachStateChangeListener(new View.OnAttachStateChangeListener() {
            public void onViewAttachedToWindow(View view) { composer.post(NativeComposerCommands.this::refresh); }
            public void onViewDetachedFromWindow(View view) { hide(); }
        });
    }

    void bind(boolean writable, boolean posting, boolean running) {
        this.writable = writable; this.posting = posting; this.running = running; refresh();
    }

    void catalog(String backend, org.json.JSONArray commands) {
        catalog(backend, commands, "");
    }

    void catalog(String backend, org.json.JSONArray commands, String message) {
        String key = backend + "\n" + commands + "\n" + message;
        if (key.equals(catalogKey)) return;
        catalogKey = key; catalogBackend = backend; catalogMessage = message; catalog = NativeSlashCommand.catalog(commands, "deepseek-harness".equals(backend)); refresh();
    }

    void library(String scope, org.json.JSONObject catalog, org.json.JSONObject selection, boolean allowed, boolean pending,
            java.util.function.BiConsumer<String, Boolean> toggle, Runnable restore) {
        if (!libraryScope.equals(scope)) {
            if (libraryMenu) { dismissed = true; hide(); }
            libraryMenu = false; libraryScope = scope;
        }
        libraryCatalog = catalog; librarySelection = selection; librarySelected = NativeLibraryMcps.selected(catalog, selection);
        libraryAllowed = allowed; libraryPending = pending; libraryToggle = toggle; libraryRestore = restore;
        if (!libraryAvailable()) libraryMenu = false;
        String state = scope + "\n" + catalog + "\n" + librarySelected + "\n" + allowed + "\n" + pending;
        if (!libraryState.equals(state)) { libraryState = state; renderLibraryStatus(); }
        refresh();
    }

    private boolean libraryAvailable() { return libraryAllowed && NativeLibraryMcps.available(libraryCatalog, librarySelected); }

    private void renderLibraryStatus() {
        if (libraryStatus != null) { composer.box.removeView(libraryStatus); libraryStatus = null; }
        if (!libraryAvailable() || librarySelected.length() == 0) return;
        libraryStatus = new NativeComposerChips(ui); libraryStatus.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        libraryStatus.setPadding(ui.dp(12), 0, ui.dp(12), 0); chrome.padding(libraryStatus, 12, 0);
        NativeComposerChips.Pill open = new NativeComposerChips.Pill(ui); open.setContentDescription(ui.t("Select MCPs for this chat"));
        open.setTooltipText(ui.t("{count} MCPs selected", "count", String.valueOf(librarySelected.length())));
        open.setFocusable(true); open.setOnClickListener(view -> openLibrary()); open.setEnabled(!libraryPending); open.setAlpha(libraryPending ? .45f : 1);
        LinearLayout.LayoutParams icon = new LinearLayout.LayoutParams(ui.dp(14), ui.dp(14)); icon.rightMargin = ui.dp(5);
        open.addView(ui.decorativeIcon("mcp", 14), icon);
        TextView label = chrome.label(ui.t("MCPs") + " · " + librarySelected.length(), "text.label"); label.setSingleLine(true);
        label.setEllipsize(android.text.TextUtils.TruncateAt.END);
        int count = librarySelected.length();
        chrome.paint(label, next -> {
            String value = ui.t("MCPs") + " · " + count;
            if (!value.contentEquals(label.getText())) label.setText(value);
        });
        label.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO); open.label(label, new LinearLayout.LayoutParams(-2, -2));
        libraryStatus.addView(open, new LinearLayout.LayoutParams(-2, -2));
        for (int i = 0; i < librarySelected.length(); i++) {
            String id = librarySelected.optString(i), name = NativeLibraryMcps.name(libraryCatalog, id);
            org.json.JSONObject resource = NativeLibraryMcps.find(libraryCatalog, id);
            NativeComposerChips.Pill selected = new NativeComposerChips.Pill(ui);
            TextView title = chrome.label(name + (resource != null && resource.optBoolean("enabled") ? "" : " · " + ui.t("Unavailable")), "text.label");
            title.setSingleLine(true); title.setEllipsize(android.text.TextUtils.TruncateAt.END);
            boolean available = resource != null && resource.optBoolean("enabled");
            chrome.paint(title, next -> {
                String value = name + (available ? "" : " · " + ui.t("Unavailable"));
                if (!value.contentEquals(title.getText())) title.setText(value);
            });
            LinearLayout.LayoutParams text = new LinearLayout.LayoutParams(-2, -2); text.rightMargin = ui.dp(5); selected.label(title, text);
            NativeUi.IconButton remove = chrome.icon("close", 12, ui.t("Remove {name}", "name", name), () -> {
                if (!libraryPending && libraryToggle != null) libraryToggle.accept(id, false);
            });
            remove.setPadding(ui.dp(2), ui.dp(2), ui.dp(2), ui.dp(2)); remove.setEnabled(!libraryPending);
            selected.addView(remove, new LinearLayout.LayoutParams(ui.dp(16), ui.dp(16)));
            libraryStatus.addView(selected, new LinearLayout.LayoutParams(-2, -2));
        }
        LinearLayout.LayoutParams position = new LinearLayout.LayoutParams(-1, -2); position.bottomMargin = ui.dp(6);
        composer.box.addView(libraryStatus, composer.box.indexOfChild(composer.attachmentScroll), position);
        chrome.margins(libraryStatus, 0, 6);
    }

    void openLibrary() { openLibrary(false); }

    void openLibrary(boolean slash) {
        if (!libraryAvailable()) return;
        // slash 入口消费命令；状态按钮入口不改普通草稿和光标。
        if (slash) { composer.input.setText("/"); composer.input.setSelection(1); }
        libraryFromStatus = !slash; libraryMenu = true; dismissed = false; renderedKey = "";
        composer.input.requestFocus(); refresh();
    }

    boolean libraryMenuShowing() { return libraryMenu; }

    private void closeLibrary(boolean back, boolean focus) {
        boolean slash = !libraryFromStatus;
        libraryMenu = false;
        if (slash) {
            composer.input.setText(back ? "/" : "");
            composer.input.setSelection(composer.input.length());
        }
        dismissed = !back; renderedKey = ""; refresh();
        if (focus) composer.input.requestFocus();
    }

    private boolean composing() { return android.view.inputmethod.BaseInputConnection.getComposingSpanStart(composer.input.getText()) >= 0; }

    void refresh() {
        String text = composer.input.getText().toString();
        boolean draftPrefix = NativeSlashCommand.draftSuffix(text) != null;
        suggestions = libraryMenu ? NativeLibraryMcps.options(ui, libraryCatalog, librarySelected, libraryPending)
                : draftPrefix || clientMenu == null ? null : clientMenu.suggestions(text);
        if (libraryMenu && !libraryFromStatus) {
            String query = NativeGoalCommand.trim(text.startsWith("/") ? text.substring(1) : text).toLowerCase(java.util.Locale.getDefault());
            suggestions.removeIf(item -> item.name.startsWith(NativeLibraryMcps.ITEM)
                    && !item.displayName.toLowerCase(java.util.Locale.getDefault()).contains(query));
        }
        localMenu = !libraryMenu && suggestions != null;
        wikiMenu = !libraryMenu && !localMenu && !draftPrefix && NativeSlashCommand.find(catalog, "wiki") != null && NativeWikiCommands.submenu(text);
        if (wikiMenu) suggestions = NativeWikiCommands.suggestions(text);
        if (suggestions == null) {
            java.util.List<NativeSlashCommand> root = new java.util.ArrayList<>(catalog);
            if (libraryAvailable()) root.add(new NativeSlashCommand(NativeLibraryMcps.ROOT, ui.t("MCPs"), ui.t("Select MCPs for this chat"), "mcp", true, true));
            suggestions = NativeSlashCommand.suggestions(text, root);
        }
        if (!libraryMenu && !localMenu && clientMenu != null && !clientMenu.commandsEnabled()) suggestions = null;
        if (!libraryMenu && !kanbanSuggestions() && !writable && suggestions != null) {
            suggestions = new java.util.ArrayList<>(suggestions); suggestions.removeIf(item -> !item.name.equals(NativeLibraryMcps.ROOT));
        }
        prepareVisible = ("deepseek-harness".equals(catalogBackend) || NativeAgentPresentation.isACP(catalogBackend)) && prepareAllowed && suggestions != null && writable
                && !libraryMenu && !localMenu && !wikiMenu;
        StringBuilder state = new StringBuilder(), identity = new StringBuilder();
        if (suggestions != null) for (NativeSlashCommand item : suggestions) {
            state.append(item.name).append(item.description).append(item.enabled).append('\n'); identity.append(item.name).append('\n');
        }
        String key = catalogKey + "\n" + text + "\n" + state + "\n" + libraryState + "\n" + libraryMenu + "\n" + prepareVisible + "\n" + preparing;
        String selection = text + "\n" + identity + "\n" + libraryMenu + "\n" + prepareVisible;
        if (!selectionKey.equals(selection)) { selectionKey = selection; activeIndex = 0; renderedKey = ""; }
        boolean textEntry = composer.input.getVisibility() == View.VISIBLE && !composer.hasVoiceClip;
        hint.setVisibility(!textEntry || "deepseek-harness".equals(catalogBackend) || NativeAgentPresentation.isACP(catalogBackend) || NativeGoalCommand.parse(text) == null ? View.GONE : View.VISIBLE);
        boolean mcpRoot = suggestions != null && suggestions.stream().anyMatch(item -> item.name.equals(NativeLibraryMcps.ROOT));
        boolean show = !dismissed && suggestions != null && (libraryMenu && libraryAvailable()
                || textEntry && (writable || mcpRoot) && composer.input.hasFocus() && !posting);
        if (show && composer.box.isAttachedToWindow() && composer.box.getWidth() > 0) {
            if (!renderedKey.equals(key)) { renderedKey = key; renderOptions(); }
            if (!menu.isShowing()) menu.show(composer.box, true);
        } else hide();
    }

    private void renderOptions() {
        NativeUi ui = menu.ui;
        NativeDomainPresentation presentation = menu.presentation;
        options.clear(); prepareRow = null; menu.content.removeAllViews(); boolean skills = false;
        if (libraryMenu) {
            NativeSlashCommand back = new NativeSlashCommand("library-back", ui.t("MCPs"), ui.t("Back"), "back", true, false);
            menu.content.addView(new NativeSlashCommandMenu(ui, back, false, () -> closeLibrary(true, true)), new LinearLayout.LayoutParams(-1, -2));
        } else if (wikiMenu) {
            NativeSlashCommand back = new NativeSlashCommand("wiki-back", "Wiki", ui.t("Back"), "back", true, false);
            menu.content.addView(new NativeSlashCommandMenu(ui, back, false, this::wikiBack), new LinearLayout.LayoutParams(-1, -2));
        }
        if (!prepareVisible && (suggestions.isEmpty() || !libraryMenu && !localMenu && !wikiMenu && !catalogMessage.isEmpty())) {
            TextView empty = presentation.secondary(catalogMessage.isEmpty() ? ui.t("No matching agent commands") : catalogMessage);
            empty.setPadding(ui.dp(12), 0, ui.dp(12), 0); presentation.padding(empty, 8, 8);
            empty.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.topMargin = params.bottomMargin = ui.dp(12);
            menu.content.addView(empty, params); presentation.margins(empty, 12, 12);
        }
        for (NativeSlashCommand command : suggestions) {
            if (command.skill() && !skills) {
                TextView group = presentation.label(ui.t("Skills"), "text.label"); presentation.textColor(group, "muted");
                group.setPadding(ui.dp(7), 0, ui.dp(7), 0); presentation.padding(group, 12, 5); menu.content.addView(group); skills = true;
            }
            boolean checkable = libraryMenu && command.name.startsWith(NativeLibraryMcps.ITEM);
            NativeSlashCommandMenu row = new NativeSlashCommandMenu(ui, command, options.size() == activeIndex,
                    checkable, checkable && NativeLibraryMcps.contains(librarySelected, command.name.substring(NativeLibraryMcps.ITEM.length())), () -> select(command));
            options.add(row); menu.content.addView(row, new LinearLayout.LayoutParams(-1, -2));
        }
        if (libraryMenu) {
            NativeSlashCommand done = new NativeSlashCommand("library-done", ui.t("Done"), "", "check", true, false);
            menu.content.addView(new NativeSlashCommandMenu(ui, done, false, () -> closeLibrary(false, true)), new LinearLayout.LayoutParams(-1, -2));
        }
        if (prepareVisible) {
            // 独立客户端动作不是 AgentCommand，也不改写或发送输入文档。
            prepareRow = menu.optionRow(ui.t(preparing ? "Preparing Agent…" : "Retry"), "", activeIndex == options.size(), this::selectPrepare);
            LinearLayout row = prepareRow;
            presentation.paint(row, next -> row.setBackground(ui.states(row.isSelected() ? ui.selected : 0,
                    presentation.corner(next, 7), 0, ui.selected, 0)));
            prepareRow.setTag("prepare-dsh-agent"); prepareRow.setEnabled(!preparing);
            prepareRow.setAlpha(preparing ? .45f : 1f);
            prepareRow.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
            menu.content.addView(prepareRow, new LinearLayout.LayoutParams(-1, -2)); markActive();
        }
        menu.reveal(optionCount() == 0 ? menu.content : activeRow());
    }

    private boolean kanbanSuggestions() {
        return localMenu && suggestions != null && !suggestions.isEmpty() && suggestions.get(0).name.startsWith("kanban");
    }

    /** The remote-agent target list can handle its own submission; Kanban never intercepts it. */
    boolean clientMenuShowing() { return localMenu && menu.isShowing() && !kanbanSuggestions(); }

    void select() {
        if (prepareRow != null && activeIndex == options.size()) selectPrepare();
        else if (suggestions != null && activeIndex < suggestions.size()) select(suggestions.get(activeIndex));
    }

    private void selectPrepare() {
        if (!prepareVisible || !prepareAllowed || preparing || prepareAgent == null) return;
        prepareAgent.run(); composer.input.requestFocus();
    }

    private boolean replaceDraftPrefix(String prefix) {
        Editable text = composer.input.getText();
        // 容量不足时保留完整草稿和选区，不能让 LengthFilter 截断命令前缀。
        for (android.text.InputFilter filter : composer.input.getFilters()) {
            if (filter instanceof android.text.InputFilter.LengthFilter limit && prefix.length() > limit.getMax() - (text.length() - 2)) return false;
        }
        int start = Math.max(0, composer.input.getSelectionStart() - 2), end = Math.max(0, composer.input.getSelectionEnd() - 2);
        text.replace(0, 2, prefix);
        composer.input.setSelection(start + prefix.length(), end + prefix.length());
        return true;
    }

    private void select(NativeSlashCommand command) {
        if (!command.enabled) return;
        String suffix = libraryMenu ? null : NativeSlashCommand.draftSuffix(composer.input.getText().toString());
        if (command.local && command.name.equals(NativeLibraryMcps.ROOT)) {
            if (suffix != null) {
                if (!libraryAvailable()) return;
                // 草稿快捷入口只移除新增的两个字符，按普通草稿模式保留关闭行为。
                openLibrary(false); replaceDraftPrefix("");
            } else openLibrary(true);
            return;
        }
        if (libraryMenu) {
            if (libraryPending) return;
            if (command.name.equals(NativeLibraryMcps.RESTORE)) { if (libraryRestore != null) libraryRestore.run(); }
            else if (command.name.startsWith(NativeLibraryMcps.ITEM) && libraryToggle != null) {
                String id = command.name.substring(NativeLibraryMcps.ITEM.length());
                libraryToggle.accept(id, !NativeLibraryMcps.contains(librarySelected, id));
            }
            refresh(); return;
        }
        if (suffix != null) {
            if (!replaceDraftPrefix("/" + command.name + " ")) return;
            dismissed = true; hide(); composer.input.requestFocus(); return;
        }
        if (command.local && clientMenu != null) { clientMenu.select(command); refresh(); composer.input.requestFocus(); return; }
        composer.input.setText(NativeSlashCommand.prefix(command.name)); composer.input.setSelection(composer.input.length());
        if (command.name.equals("wiki")) { dismissed = false; refresh(); composer.input.requestFocus(); return; }
        dismissed = false; hide(); composer.input.requestFocus();
    }

    private void wikiBack() { composer.input.setText("/"); composer.input.setSelection(1); dismissed = false; refresh(); composer.input.requestFocus(); }

    private void hide() {
        hiding = true;
        try { menu.dismiss(); } finally { hiding = false; }
    }

    void notice(String value, Runnable dismiss) {
        if (noticeText.equals(value)) return;
        noticeText = value;
        if (notice != null) { composer.removeView(notice); notice = null; }
        if (!value.isEmpty()) {
            notice = new NativeCommandNotice(ui, value, dismiss);
            LinearLayout.LayoutParams position = new LinearLayout.LayoutParams(-1, -2); position.bottomMargin = ui.dp(10);
            composer.addView(notice, error == null ? 0 : 1, position); chrome.margins(notice, 0, 10);
        }
    }

    void error(String value, Runnable dismiss) {
        if (errorText.equals(value)) return;
        errorText = value;
        if (errorRow != null) { composer.removeView(errorRow); errorRow = null; error = null; }
        if (!value.isEmpty()) {
            errorRow = ui.row(); errorRow.setGravity(android.view.Gravity.TOP);
            errorRow.setPadding(ui.dp(15), 0, ui.dp(15), 0); chrome.padding(errorRow, 12, 12);
            LinearLayout row = errorRow;
            chrome.paint(row, next -> row.setBackground(ui.shape(ui.errorBg, chrome.corner(next, 10), ui.errorBorder)));
            error = chrome.error(value);
            error.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_ASSERTIVE);
            errorRow.addView(error, new LinearLayout.LayoutParams(0, -2, 1));
            NativeUi.IconButton close = chrome.icon("close", 15, ui.t("Dismiss"), dismiss);
            close.setTranslationX(ui.dp(12)); chrome.paint(close, next -> close.setTranslationY(-chrome.spacing(next, 6)));
            LinearLayout.LayoutParams button = new LinearLayout.LayoutParams(ui.dp(32), ui.dp(32));
            button.leftMargin = ui.dp(10); errorRow.addView(close, button);
            LinearLayout.LayoutParams position = new LinearLayout.LayoutParams(-1, -2); position.topMargin = position.bottomMargin = ui.dp(10);
            composer.addView(errorRow, 0, position); chrome.margins(errorRow, 10, 10);
        }
    }
}
