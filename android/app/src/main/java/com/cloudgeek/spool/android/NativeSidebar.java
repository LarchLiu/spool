package com.cloudgeek.spool.android;

import android.graphics.Canvas;
import android.graphics.Paint;
import android.view.Gravity;
import android.view.View;
import android.widget.Button;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import java.util.ArrayList;
import java.util.List;
import java.util.function.Consumer;
import java.util.function.BiConsumer;
import java.util.function.Function;
import org.json.JSONArray;
import org.json.JSONObject;

/** Reusable native Web-mobile sidebar, with session state owned separately from its overlay. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeSidebar extends LinearLayout {
    final LinearLayout brand, navigation, footer;
    final ScrollView scroll;
    final List<NativeProjectRow> projectRows = new ArrayList<>();
    final List<NativeChatLink> chatRows = new ArrayList<>();
    final List<View> headings = new ArrayList<>(), moreButtons = new ArrayList<>();
    final NativeSidebarState state;
    private final NativeUi ui;
    private final NativeNavigationPresentation presentation;
    private final Consumer<String> select, create;
    private NativeKanbanNavigation kanban;
    private BiConsumer<String,JSONObject> newThreadChat = (project,item) -> {};
    void kanban(NativeFileBrowser.Read read, BiConsumer<String,JSONObject> create) {
        newThreadChat=create; kanban=new NativeKanbanNavigation(read,()->post(()->{ if(active){signature=""; render();} }));
    }
    private final Runnable refreshKanban = this::refreshKanban;
    private void refreshKanban() {
        if(!this.active||kanban==null||!isAttachedToWindow()||!isShown())return;
        for(String id:state.threadProjects)if(state.expanded.contains(id)) {
            kanban.load(NativeKanbanNavigation.path(id),false);
            JSONObject page=kanban.page(NativeKanbanNavigation.path(id)); JSONArray items=page==null?null:page.optJSONArray("items");
            if(items!=null)for(int i=0;i<items.length();i++){String item=items.optJSONObject(i).optString("id");if(state.expandedThreads.contains(id+":"+item))kanban.load(NativeKanbanNavigation.chats(id,item),false);}
        }
        postDelayed(refreshKanban,5000);
    }
    private void scheduleKanban(){removeCallbacks(refreshKanban);if(active&&kanban!=null&&isAttachedToWindow()&&isShown())postDelayed(refreshKanban,5000);}
    private BiConsumer<String,String> projectPlugins = (plugin, project) -> {};
    void projectPlugins(BiConsumer<String,String> action) { projectPlugins = action; }
    private NativeMeetingCapture.Snapshot meetingRecording;
    private boolean localRecordingsAvailable;
    private Runnable openLocalRecordings = () -> {};
    void localRecordingsAction(Runnable open) { openLocalRecordings = open; }
    void localRecordingsAvailable(boolean available) {
        if (localRecordingsAvailable == available) return;
        localRecordingsAvailable = available;
        render();
    }
    void meetingRecording(NativeMeetingCapture.Snapshot snapshot) {
        meetingRecording = snapshot;
        for (NativeProjectRow row : projectRows) bindMeetingPulse(row);
    }
    private void bindMeetingPulse(NativeProjectRow row) {
        String id = row.projectID();
        NativeMeetingCapture.Snapshot local = meetingRecording != null && meetingRecording.scope().project().equals(id) ? meetingRecording : null;
        row.meetingPulse.bind(local, () -> { if (active) projectPlugins.accept(NativeProjectPlugins.MEETINGS, id); });
    }
    private final Runnable avatar, settings, logout, login;
    private String serverLabel = "Spool", serverID = "";
    private String serverName = "Home";
    private final Function<String, JSONObject> person;
    private final Paint border = new Paint();
    private JSONArray projects = new JSONArray(), chats = new JSONArray();
    private JSONObject user = new JSONObject();
    private JSONObject account;
    private String connectionAction = "";
    private boolean connectionPending;
    View connection;
    private String project = "", chat = "", backend = "", signature = "", structureSignature = "";
    // 只记录本次导航已有的普通会话分组，不缓存正文、历史页或额外的 View。
    private record ChatGroup(String project, boolean pinned, int start, int total, int shown) {}
    private final List<ChatGroup> groups = new ArrayList<>();
    private final java.util.Map<NativeChatLink, String> rowMetadata = new java.util.IdentityHashMap<>();
    private boolean posting, cached, active = true;
    private boolean hasServer = true, desktopAvailable;
    private Runnable desktop = () -> {};
    NativeUi.IconButton remote;
    NativeUi.IconButton adb;
    private boolean adbAvailable;
    private String adbPhase = "IDLE", adbStatus = "";
    private Runnable openAdb = () -> {};
    private NativeServerTabs serverTabs;
    private String serverSignature = "";
    private int epoch;
    private Runnable restoreScroll;
    private BiConsumer<JSONObject, View> chatOptions = (value, anchor) -> {};
    private NativeSessionNotifications notifications = new NativeSessionNotifications();
    private final Runnable refreshTimes = this::refreshTimes;
    private final java.util.Map<String, View> typographyRows = new java.util.LinkedHashMap<>();
    private NativeTypographyProtection.Reading typographyReading;
    private NativeTypographyProtection.Reading.Anchor typographyAnchor;
    private boolean typographyLaidOut;
    private NativeTypographySession typographySession;
    private final android.view.ViewTreeObserver.OnPreDrawListener typographyDraw = this::restoreTypography;

    private boolean restoreTypography() {
        if (!navigation.isLayoutRequested() && !scroll.isLayoutRequested()) {
            typographyLaidOut = true;
            if (typographyAnchor != null && ui.chatPresentation != null) {
                NativeTypographyRuntime runtime = ui.chatPresentation.runtime();
                typographyReading.restore(typographyAnchor, runtime.revision(), runtime.layoutRevision());
                typographyAnchor = null;
            }
        }
        return true;
    }

    /** 只保护已登记的侧栏行；不重建导航，也不改变用户的滚动意图。 */
    private void prepareTypography(NativeAppearanceSnapshot snapshot) {
        if (snapshot.typographyChanged || snapshot.layoutChanged)
            prepareTypography(snapshot.typographyRevision, snapshot.layoutRevision);
    }

    private void prepareTypography() {
        if (ui.chatPresentation == null) return;
        NativeTypographyRuntime runtime = ui.chatPresentation.runtime();
        prepareTypography(runtime.revision(), runtime.layoutRevision());
    }

    private void prepareTypography(long revision, long layoutRevision) {
        if (!active || !typographyLaidOut || typographyReading == null) return;
        typographyRows.clear();
        for (int i = 0; i < navigation.getChildCount(); i++) {
            View row = navigation.getChildAt(i);
            Object id = row instanceof NativeChatLink ? ((NativeChatLink) row).open.getTag() : row.getTag();
            typographyRows.put(id == null ? "navigation:" + i : id.toString(), row);
        }
        if (typographyAnchor == null) typographyAnchor = typographyReading.capture(revision, layoutRevision);
        else typographyAnchor = new NativeTypographyProtection.Reading.Anchor(revision, layoutRevision,
                typographyAnchor.movement, typographyAnchor.id, typographyAnchor.offset, typographyAnchor.following);
    }

    private void typographyUserMoved() {
        typographyAnchor = null;
        if (typographyReading != null) typographyReading.userMoved();
    }
    private final NativeCalendarClock.Label calendar = (now, zone) -> {
        for (NativeChatLink row : chatRows) row.refreshTime(now, zone);
    };

    private void refreshTimes() {
        removeCallbacks(refreshTimes);
        if (!active || !isAttachedToWindow() || !isShown() || getWindowVisibility() != VISIBLE) return;
        calendar.refresh(System.currentTimeMillis(), java.util.TimeZone.getDefault());
        postDelayed(refreshTimes, 60_000);
    }

    void notifications(NativeSessionNotifications value) {
        notifications = value;
        for (NativeChatLink row : chatRows) row.notification(value.kind(row.chatID));
        for (NativeProjectRow row : projectRows) row.status(chats, value);
    }

    void chatOptions(BiConsumer<JSONObject, View> action) { chatOptions = action; }

    NativeSidebar(NativeUi ui, NativeSidebarState state, Function<String, JSONObject> person, Runnable close, Consumer<String> select, Consumer<String> create, Runnable avatar, Runnable settings, Runnable logout) {
        this(ui, state, person, close, select, create, avatar, settings, logout, () -> {});
    }
    NativeSidebar(NativeUi ui, NativeSidebarState state, Function<String, JSONObject> person, Runnable close, Consumer<String> select, Consumer<String> create, Runnable avatar, Runnable settings, Runnable logout, Runnable login) {
        this(ui, state, person, close, select, create, avatar, settings, logout, login, () -> {});
    }
    NativeSidebar(NativeUi ui, NativeSidebarState state, Function<String, JSONObject> person, Runnable close, Consumer<String> select, Consumer<String> create, Runnable avatar, Runnable settings, Runnable logout, Runnable login, Runnable appearance) {
        super(ui.context); this.ui = ui; this.state = state; this.person = person; this.select = select; this.create = create; this.avatar = avatar; this.settings = settings; this.logout = logout; this.login = login;
        presentation = new NativeNavigationPresentation(ui, true);
        setOrientation(VERTICAL); setPadding(0, 0, ui.dp(1), 0); setBackgroundColor(ui.sidebar); setWillNotDraw(false);
        presentation.paint(this, next -> setBackgroundColor(next.palette.sidebar));
        brand = ui.row(); brand.setPadding(ui.dp(18), 0, ui.dp(18), 0); brand.addView(ui.logo(32));
        TextView name = ui.text("Spool", 17, ui.text); ui.typography(name, 17, ui.text, 750); ui.fixedLineHeight(name, 20f / 17); name.setLetterSpacing(-.5f / 17);
        LayoutParams label = new LayoutParams(0, -2, 1); label.setMarginStart(ui.dp(10)); brand.addView(name, label); brand.addView(ui.icon("settings_gear", 18, ui.t("App settings"), () -> { if (active) appearance.run(); })); brand.addView(ui.icon("close", 18, ui.t("Close sidebar"), () -> { if (active) close.run(); })); addView(brand, new LayoutParams(-1, ui.dp(49))); addView(ui.divider());
        scroll = new ScrollView(ui.context) {
            @Override public boolean dispatchTouchEvent(android.view.MotionEvent event) {
                // 子会话行可能处理触摸；不能等到 ScrollView 自己的 onTouch 才取消旧校正。
                if (event.getActionMasked() == android.view.MotionEvent.ACTION_DOWN || event.getActionMasked() == android.view.MotionEvent.ACTION_MOVE)
                    typographyUserMoved();
                return super.dispatchTouchEvent(event);
            }
            @Override public boolean dispatchGenericMotionEvent(android.view.MotionEvent event) {
                if (event.getActionMasked() == android.view.MotionEvent.ACTION_SCROLL) typographyUserMoved();
                return super.dispatchGenericMotionEvent(event);
            }
            @Override public boolean dispatchKeyEvent(android.view.KeyEvent event) {
                if (event.getAction() == android.view.KeyEvent.ACTION_DOWN) {
                    switch (event.getKeyCode()) {
                        case android.view.KeyEvent.KEYCODE_DPAD_UP:
                        case android.view.KeyEvent.KEYCODE_DPAD_DOWN:
                        case android.view.KeyEvent.KEYCODE_PAGE_UP:
                        case android.view.KeyEvent.KEYCODE_PAGE_DOWN:
                        case android.view.KeyEvent.KEYCODE_MOVE_HOME:
                        case android.view.KeyEvent.KEYCODE_MOVE_END:
                        case android.view.KeyEvent.KEYCODE_SPACE:
                            typographyUserMoved();
                    }
                }
                return super.dispatchKeyEvent(event);
            }
            @Override public boolean performAccessibilityAction(int action, android.os.Bundle arguments) {
                if (action == android.view.accessibility.AccessibilityNodeInfo.ACTION_SCROLL_FORWARD
                        || action == android.view.accessibility.AccessibilityNodeInfo.ACTION_SCROLL_BACKWARD
                        || action == android.view.accessibility.AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_UP.getId()
                        || action == android.view.accessibility.AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_DOWN.getId())
                    typographyUserMoved();
                return super.performAccessibilityAction(action, arguments);
            }
        };
        scroll.setVerticalScrollBarEnabled(false); scroll.setContentDescription(ui.t("Workspace"));
        navigation = ui.column(); navigation.setPadding(ui.dp(4), 0, ui.dp(4), ui.dp(24)); presentation.padding(navigation, 0, 24); scroll.addView(navigation, new ScrollView.LayoutParams(-1, -2)); addView(scroll, new LayoutParams(-1, 0, 1));
        scroll.setOnScrollChangeListener((view, x, y, oldX, oldY) -> { if (active) state.scrollY = y; });
        if (ui.chatPresentation != null) ui.chatPresentation.paint(scroll, this::prepareTypography);
        addView(ui.divider()); footer = ui.row(); footer.setPadding(ui.dp(10), ui.dp(14), ui.dp(10), ui.dp(14)); footer.setMinimumHeight(ui.dp(63)); presentation.padding(footer, 14, 14); addView(footer, new LayoutParams(-1, -2));
    }

    void bind(JSONObject user, JSONArray projects, JSONArray chats, String project, String chat, String backend, boolean posting) {
        bind(user, projects, chats, project, chat, backend, posting, false);
    }

    void bind(JSONObject user, JSONArray projects, JSONArray chats, String project, String chat, String backend, boolean posting, boolean cached) {
        if(kanban!=null)kanban.scope(serverID+"\n"+user.optString("id"));
        this.user = user; this.projects = projects; this.chats = chats; this.project = project; this.chat = chat; this.backend = backend; this.posting = posting; this.cached = cached;
        state.select(project, chat, projects, chats);
        render();
    }

    void connection(JSONObject account, String action, boolean pending) {
        boolean changed = this.account == null || !this.account.toString().equals(account.toString())
                || !connectionAction.equals(action) || connectionPending != pending;
        this.account = account; connectionAction = action; connectionPending = pending;
        if (changed && active) footer();
    }

    void servers(ServerProfiles profiles, java.util.Map<String, String> online, Consumer<String> choose, Runnable add) {
        servers(profiles, online, choose, add, java.util.List.of(), "");
    }
    void servers(ServerProfiles profiles, java.util.Map<String, String> online, Consumer<String> choose, Runnable add,
                 java.util.List<NativeFederation.Tab> trusted, String selectedFederationTab) {
        hasServer = profiles.active() != null;
        serverLabel = hasServer ? profiles.active().displayName() : ui.t("No servers yet.");
        serverName = hasServer ? profiles.active().serverName : "Home";
        serverID = profiles.selected;
        StringBuilder structure = new StringBuilder();
        for (ServerProfiles.Server server : profiles.entries) structure.append(server.id).append('\0').append(server.displayName()).append('\0').append(server.account.optString("source_server_id")).append('\0');
        for (NativeFederation.Tab entry : trusted) structure.append('\1').append(entry.key()).append('\0')
                .append(entry.server == null ? "" : entry.server.id).append('\0').append(entry.target.name).append('\0')
                .append(entry.server == null ? "" : entry.server.displayName()).append('\0');
        String signature = structure.toString();
        if (serverTabs != null && serverSignature.equals(signature)) { serverTabs.status(online, selectedFederationTab); return; }
        serverSignature = signature;
        int scroll = serverTabs == null ? 0 : serverTabs.scroll.getScrollX();
        View focused = serverTabs == null ? null : serverTabs.findFocus();
        if (serverTabs != null) removeView(serverTabs);
        serverTabs = new NativeServerTabs(ui, profiles, online, id -> { if (active) choose.accept(id); }, true, () -> { if (active) add.run(); }, trusted);
        serverTabs.status(online, selectedFederationTab);
        serverTabs.startAtScroll(scroll);
        addView(serverTabs, indexOfChild(brand) + 1, new LayoutParams(-1, -2));
        if (focused != null && focused.getTag() instanceof String && serverTabs.button((String) focused.getTag()) != null)
            serverTabs.button((String) focused.getTag()).requestFocus();
    }
    private boolean heading(String title, String section) {
        boolean open = !state.collapsed.contains(section);
        LinearLayout row = ui.row(); row.setPadding(ui.dp(8), 0, ui.dp(8), 0); row.setFocusable(true); row.setContentDescription(ui.t(title)); row.setTag("section:" + section);
        presentation.paint(row, next -> row.setBackground(ui.states(0, presentation.corner(next, 6), 0, next.palette.hover, 0)));
        TextView text = ui.text(ui.t(title), 13, ui.muted); presentation.text(text, "text.label");
        row.addView(text, new LayoutParams(0, -2, 1));
        row.addView(ui.decorativeIcon(open ? "chevron-down" : "chevron-right", 14), new LayoutParams(ui.dp(14), ui.dp(14)));
        row.setOnClickListener(view -> { if (active) { state.toggleSection(section); render(); } });
        row.setAccessibilityDelegate(new View.AccessibilityDelegate() {
            @Override public void onInitializeAccessibilityNodeInfo(View view, android.view.accessibility.AccessibilityNodeInfo info) {
                super.onInitializeAccessibilityNodeInfo(view, info); info.setClassName("android.widget.Button");
                if (android.os.Build.VERSION.SDK_INT >= 30) info.setStateDescription(ui.t(open ? "Expanded" : "Collapsed"));
                info.addAction(open ? android.view.accessibility.AccessibilityNodeInfo.AccessibilityAction.ACTION_COLLAPSE : android.view.accessibility.AccessibilityNodeInfo.AccessibilityAction.ACTION_EXPAND);
            }
            @Override public boolean performAccessibilityAction(View view, int action, android.os.Bundle args) {
                if (action == android.view.accessibility.AccessibilityNodeInfo.ACTION_EXPAND && !open || action == android.view.accessibility.AccessibilityNodeInfo.ACTION_COLLAPSE && open) return row.performClick();
                return super.performAccessibilityAction(view, action, args);
            }
        });
        row.setMinimumHeight(ui.dp(31)); presentation.padding(row, 4, 4);
        LayoutParams at = new LayoutParams(-1, -2); at.bottomMargin = ui.dp(9); navigation.addView(row, at); presentation.margins(row, 0, 9); headings.add(row); if (android.os.Build.VERSION.SDK_INT >= 28) row.setAccessibilityHeading(true);
        return open;
    }
    private void more(String title, boolean nested, String tag, Runnable action) {
        Button button = ui.quietButton(ui.t(title), () -> { if (active) action.run(); }); presentation.text(button, "text.ui"); ui.preciseText(button); button.setGravity(Gravity.START | Gravity.CENTER_VERTICAL); button.setPadding(ui.dp(8), ui.dp(6), ui.dp(8), ui.dp(6)); presentation.padding(button, 6, 6); button.setMinimumHeight(ui.dp(27)); presentation.paint(button, next -> button.setBackground(ui.states(0, presentation.corner(next, 7), 0, next.palette.hover, 0))); button.setTag(tag);
        LayoutParams at = new LayoutParams(-2, -2); if (nested) at.setMarginStart(ui.dp(24)); navigation.addView(button, at); moreButtons.add(button);
    }
    private void empty(String key, boolean nested) {
        TextView text = ui.text(ui.t(key), 11, ui.muted); presentation.text(text, "text.secondary"); ui.preciseText(text); text.setPadding(ui.dp(nested ? 32 : 8), ui.dp(2), ui.dp(8), ui.dp(2)); presentation.padding(text, 2, 2);
        LayoutParams at = new LayoutParams(-1, -2); at.topMargin = ui.dp(nested ? 11 : 2); at.bottomMargin = ui.dp(nested ? 11 : 0); navigation.addView(text, at); presentation.margins(text, nested ? 11 : 2, nested ? 11 : 0);
    }
    private void list(String project, boolean nested) {
        List<JSONObject> ordered = NativeSidebarState.sorted(chats, project); int limit = project == null ? state.recentLimit : state.limit(project);
        int total = ordered.size(), shown = Math.min(total, limit);
        groups.add(new ChatGroup(project, false, chatRows.size(), total, shown));
        for (int i = 0; i < shown; i++) chatRow(ordered.get(i), nested, nested ? "project:" : "recent:");
        if (ordered.isEmpty()) empty("No conversations yet.", nested);
        if (total > 5) more(total > limit ? "Show more" : "Show less", nested, "more:" + (project == null ? "recents" : project), () -> { state.moreChats(project, total); render(); });
    }
    private TextView threadWarning(String value) {
        TextView warning = ui.text(ui.t(value), 12, ui.error);
        presentation.text(warning, "text.secondary");
        presentation.textColor(warning, next -> next.palette.error);
        warning.setPadding(ui.dp(32), ui.dp(2), ui.dp(8), ui.dp(2));
        presentation.padding(warning, 2, 2);
        return warning;
    }

    private void threadList(String project, boolean canCreate) {
        if(kanban==null)return;
        String path=NativeKanbanNavigation.path(project); JSONObject page=kanban.page(path);
        scheduleKanban();
        if(page==null){String failure=kanban.error(path);if(failure.isEmpty()){empty("Loading…",true);kanban.load(path,false);}else{navigation.addView(threadWarning(failure));more("Retry",true,"retry:"+project,()->kanban.load(path,false));}return;}
        String error=kanban.error(path); if(!error.isEmpty()) navigation.addView(threadWarning(error));
        JSONArray items=page.optJSONArray("items");
        if(items==null||items.length()==0)empty("No active threads",true);
        if(items!=null)for(int i=0;i<items.length();i++) {
            JSONObject item=items.optJSONObject(i); String id=item.optString("id"), key=project+":"+id; boolean open=state.expandedThreads.contains(key);
            NativeKanbanThreadRow row=new NativeKanbanThreadRow(ui,"#"+item.optInt("number")+" "+item.optString("title"),ui.t("New chat for {thread}","thread","#"+item.optInt("number")),open,!cached&&!posting&&canCreate,
                ()->{if(!active)return;if(!state.expandedThreads.add(key))state.expandedThreads.remove(key);signature="";render();},
                ()->{if(active&&!cached&&!posting)newThreadChat.accept(project,item);});
            row.toggle.setTag("kanban:"+key);
            LayoutParams itemPosition=new LayoutParams(-1,-2);itemPosition.setMarginStart(ui.dp(24));navigation.addView(row,itemPosition);
            if(open) {
                String chatPath=NativeKanbanNavigation.chats(project,id);JSONObject linked=kanban.page(chatPath);
                if(linked==null){String failure=kanban.error(chatPath);if(failure.isEmpty()){empty("Loading…",true);kanban.load(chatPath,false);}else{navigation.addView(threadWarning(failure));more("Retry",true,"retry:"+key,()->kanban.load(chatPath,false));}}
                else {JSONArray related=linked.optJSONArray("items");if(related==null||related.length()==0)empty("No related chats",true);else for(int j=0;j<related.length();j++)chatRow(related.optJSONObject(j),true,"kanban-chat:"+id+":");if(!linked.optString("next_cursor").isEmpty())more("Show more",true,"more:"+key,()->kanban.load(chatPath,true));}
            }
        }
        if(!page.optString("next_cursor").isEmpty())more("Show more",true,"more:kanban:"+project,()->kanban.load(path,true));
        scheduleKanban();
    }
    private void chatRow(JSONObject value, boolean nested, String prefix) {
        NativeChatLink row = createChatRow(value, nested, prefix);
        if (!isAttachedToWindow()) rowMetadata.put(row, chatMetadata(value));
        navigation.addView(row); chatRows.add(row);
    }
    private NativeChatLink createChatRow(JSONObject value, boolean nested, String prefix) {
        String id = value.optString("id"), projectID = value.optString("project_id");
        NativeChatLink row = new NativeChatLink(ui, value, nested, chat.equals(id), backend, person, () -> {
            if (!active || cached) return;
            state.expanded.add(projectID); select.accept(id);
        });
        row.open.setEnabled(!cached); row.open.setTag(prefix + id);
        row.setLayoutParams(new LayoutParams(-1, ui.chatPresentation == null ? ui.dp(31) : -2));
        JSONObject linked = prefix.startsWith("kanban-chat:") ? value : null;
        if (linked != null) row.indent(56);
        row.notification(notifications.kind(id));
        View.OnLongClickListener options = view -> {
            if (!active || cached || row.getParent() != navigation) return false;
            // 同名同状态的会话也可能已更换权限或选项；看板关联行则来自独立的分页结果。
            JSONObject current = linked;
            for (int i = 0; current == null && i < chats.length(); i++) {
                JSONObject item = chats.optJSONObject(i);
                if (NativeSidebarState.mainChat(item) && id.equals(item.optString("id"))) current = item;
            }
            if (current == null) return false;
            chatOptions.accept(current, row.open); return true;
        };
        row.open.setOnLongClickListener(options);
        row.setOnLongClickListener(options);
        return row;
    }
    private String chatMetadata(JSONObject value) {
        JSONObject history = value.optJSONObject("native_history");
        JSONArray fields = new JSONArray().put(value.optString("id")).put(value.optString("project_id")).put(value.optString("title"))
                .put(value.optString("backend")).put(value.optString("status")).put(value.opt("updated_at")).put(value.optBoolean("local_session"))
                .put(NativeChatState.canEdit(value)).put(NativeSidebarState.mainChat(value)).put(history == null ? null : NativeChatState.nativeHistoryStatusKey(history));
        JSONArray participants = value.optJSONArray("participants");
        if (participants != null) for (int j = 0; j < participants.length(); j++) fields.put(ServerProfiles.displayAccount(person.apply(participants.optJSONObject(j).optString("id"))));
        return fields.toString();
    }

    // 仅更新尚未上屏的预布局。分组条数改变可能影响空状态和分页按钮，沿用完整构建。
    private boolean refreshPreparedChats() {
        List<List<JSONObject>> ordered = new ArrayList<>();
        for (ChatGroup group : groups) {
            List<JSONObject> values = group.pinned ? state.pinnedChats(chats) : NativeSidebarState.sorted(chats, group.project);
            if (values.size() != group.total) return false;
            ordered.add(values);
        }
        List<View> wanted = new ArrayList<>(navigation.getChildCount());
        for (int i = 0; i < navigation.getChildCount(); i++) wanted.add(navigation.getChildAt(i));
        for (int g = 0; g < groups.size(); g++) {
            ChatGroup group = groups.get(g);
            if (group.shown == 0) continue;
            int first = navigation.indexOfChild(chatRows.get(group.start));
            // 每组独立匹配，同一会话的置顶、项目和最近行不能共用一个 View。
            java.util.Map<String, NativeChatLink> previous = new java.util.HashMap<>();
            for (int i = 0; i < group.shown; i++) {
                NativeChatLink row = chatRows.get(group.start + i);
                previous.put(rowMetadata.remove(row), row);
            }
            for (int i = 0; i < group.shown; i++) {
                JSONObject value = ordered.get(g).get(i);
                String metadata = chatMetadata(value);
                NativeChatLink row = previous.remove(metadata);
                if (row == null) row = createChatRow(value, group.project != null, group.pinned ? "pinned:" : group.project == null ? "recent:" : "project:");
                rowMetadata.put(row, metadata);
                chatRows.set(group.start + i, row); wanted.set(first + i, row);
            }
        }
        NativeKeyedViews.sync(navigation, wanted);
        for (NativeProjectRow row : projectRows) row.status(chats, notifications);
        return true;
    }
    private void render() {
        if (!active) return;
        // 签名只使用显示元数据，不能序列化对话正文、隐藏的 Agent 目录或项目库配置。
        JSONArray structure = new JSONArray().put(serverID).put(serverLabel).put(serverName).put(ServerProfiles.displayAccount(user))
                .put(project).put(chat).put(backend).put(posting).put(cached).put(state.projectLimit).put(state.recentLimit)
                .put(new JSONArray(state.expanded)).put(new JSONObject(state.chatLimits)).put(new JSONArray(state.threadProjects))
                .put(new JSONArray(state.expandedThreads)).put(new JSONArray(state.pinned)).put(new JSONArray(state.collapsed))
                .put(localRecordingsAvailable).put(chats.length() == 0);
        if (user.optString("id").isEmpty() && !cached) structure.put(connectionAction);
        for (int i = 0; i < projects.length(); i++) {
            JSONObject value = projects.optJSONObject(i);
            structure.put(new JSONArray().put(value.optString("id")).put(value.optString("name")).put(value.optBoolean("can_create", true))
                    .put(NativeProjectRow.librarySummary(ui, value.optJSONArray("library"))));
        }
        String layout = structure.toString();
        StringBuilder next = new StringBuilder(layout);
        for (int i = 0; i < chats.length(); i++) next.append(chatMetadata(chats.optJSONObject(i)));
        if (signature.contentEquals(next)) return;
        boolean refresh = !isAttachedToWindow() && !signature.isEmpty() && structureSignature.equals(layout) && state.threadProjects.isEmpty();
        typographyAnchor = null; typographyLaidOut = false; typographyRows.clear();
        signature = next.toString(); structureSignature = layout;
        if (refresh && refreshPreparedChats()) return;
        groups.clear(); rowMetadata.clear();
        cancelScrollRestore();
        String focus = ""; View focused = findFocus(); if (focused != null && focused.getTag() != null) focus = focused.getTag().toString();
        int y = state.scrollY, renderEpoch = ++epoch;
        navigation.removeAllViews(); projectRows.clear(); chatRows.clear(); moreButtons.clear(); headings.clear();
        if (user.optString("id").isEmpty() && !cached) {
            empty(connectionAction.isEmpty() || connectionAction.equals("Sign in")
                    ? "Sign in to view this server’s workspace." : "Connect to view this server’s workspace.", false); footer(); return;
        }
        if (localRecordingsAvailable && !cached) {
            Button recordings = ui.quietButton(ui.t("meetings.localRecordings"), () -> { if (active) openLocalRecordings.run(); });
            recordings.setTag("local-recordings");
            presentation.text(recordings, "text.ui");
            ui.setButtonIcon(recordings, "audio_lines", 14, false);
            recordings.setGravity(Gravity.START | Gravity.CENTER_VERTICAL);
            recordings.setPadding(ui.dp(8), 0, ui.dp(8), 0);
            recordings.setMinimumHeight(ui.dp(40));
            LayoutParams recordingsParams = new LayoutParams(-1, -2);
            recordingsParams.bottomMargin = ui.dp(9);
            navigation.addView(recordings, recordingsParams); presentation.margins(recordings, 0, 9);
        }
        if (heading("Pinned", "pinned")) {
            List<JSONObject> pinned = state.pinnedChats(chats);
            groups.add(new ChatGroup(null, true, chatRows.size(), pinned.size(), pinned.size()));
            for (JSONObject value : pinned) chatRow(value, false, "pinned:");
            if (pinned.isEmpty()) empty("No pinned chats", false);
        }
        navigationSpace(25);
        if (heading("Projects", "projects")) {
            for (int i = 0; i < Math.min(projects.length(), state.projectLimit); i++) {
                JSONObject value = projects.optJSONObject(i); String id = value.optString("id"); boolean open = state.expanded.contains(id);
                NativeProjectRow row = new NativeProjectRow(ui, () -> { if (!active) return; state.toggle(id); render(); }, () -> { if (active && !cached) create.accept(id); }, () -> { if (active && !cached) projectPlugins.accept(NativeProjectPlugins.WIKI, id); }); row.bind(value, open, posting || cached); row.toggle.setTag("project:" + id); row.create.setTag("new:" + id); row.wiki.setTag("wiki:" + id); row.wiki.setEnabled(!cached); row.wiki.setAlpha(cached ? .45f : 1f);
                row.status(chats, notifications);
                boolean threadsMode = state.threadProjects.contains(id);
                NativeUi.IconButton mode = ui.icon(threadsMode ? "messages_square" : "hash", 14,
                        ui.t(threadsMode ? "Show project chats" : "Show threads"),
                        () -> { if (active) { state.toggleThreads(id); render(); } });
                mode.setTag("kanban-mode:" + id);
                mode.setSelected(threadsMode);
                NativeUi.IconButton kanban = ui.icon("columns", 14, ui.t("Kanban"), () -> projectPlugins.accept(NativeProjectPlugins.KANBAN, id));
                NativeUi.IconButton meetings = ui.icon("audio_lines", 14, ui.t("meetings.openProject", "project", value.optString("name")),
                        () -> { if (active) projectPlugins.accept(NativeProjectPlugins.MEETINGS, id); });
                meetings.setTag("meetings:" + id);
                bindMeetingPulse(row);
                // Match Wiki/new-chat's 14dp glyph inside 27dp, rather than IconButton's default 32dp.
                int actionSize = ui.dp(27), glyphSize = ui.dp(14), inset = (actionSize - glyphSize) / 2;
                int endInset = actionSize - glyphSize - inset;
                for (NativeUi.IconButton action : new NativeUi.IconButton[] {mode, kanban, meetings})
                    action.setPadding(inset, inset, endInset, endInset);
                row.actions.addView(mode, 0, new LayoutParams(actionSize, actionSize));
                row.actions.addView(kanban, new LayoutParams(actionSize, actionSize));
                row.actions.addView(meetings, new LayoutParams(actionSize, actionSize));
                presentation.text(row.title, "text.ui"); row.setMinimumHeight(ui.dp(31)); row.setTag("project-row:" + id);
                row.toggle.setMinimumHeight(ui.dp(25)); row.toggle.getLayoutParams().height = -2; presentation.padding(row.toggle, 5, 5);
                navigation.addView(row, new LayoutParams(-1, -2)); projectRows.add(row); if (open) {if(state.threadProjects.contains(id))threadList(id,value.optBoolean("can_create",true));else list(id,true);} navigationSpace(5);
            }
            if (projects.length() == 0) empty("No authorized projects", false);
            if (projects.length() > state.projectLimit) more("Show more", false, "more:projects", () -> { state.moreProjects(); render(); });
        }
        navigationSpace(25);
        if (heading("Recents", "recents")) { list(null, false); if (chats.length() == 0) navigationSpace(11); }
        footer();
        View restore = focus.isEmpty() ? null : findViewWithTag(focus);
        restoreScroll = () -> { restoreScroll = null; if (!active || renderEpoch != epoch) return; if (restore != null) restore.requestFocus(); scroll.scrollTo(0, y); };
        scroll.post(restoreScroll);
    }
    private void navigationSpace(int normal) {
        View space = ui.space(normal); navigation.addView(space); presentation.gap(space, normal);
    }
    private void footer() {
        footer.removeAllViews();
        remote = null; adb = null; connection = null;
        JSONObject identity = account == null ? user : account;
        if (identity.optString("id").isEmpty()) {
            TextView name = ui.text(serverLabel, 12, ui.text); presentation.text(name, "text.ui"); name.setSingleLine(true); name.setEllipsize(android.text.TextUtils.TruncateAt.END);
            footer.addView(name, new LayoutParams(0, -2, 1));
            if (!hasServer) return;
            footer.addView(ui.icon("settings", 16, ui.t("Server settings"), () -> { if (active) settings.run(); }));
            Button action = ui.quietButton(ui.t(connectionAction.isEmpty() ? "Sign in" : connectionAction), () -> { if (active && !connectionPending) login.run(); });
            presentation.text(action, "text.ui"); action.setEnabled(!connectionPending); connection = action; footer.addView(action);
            return;
        }
        boolean authenticated = connectionAction.isEmpty() && !user.optString("id").isEmpty();
        FrameLayout photo = new FrameLayout(ui.context); photo.setPadding(ui.dp(1), ui.dp(1), ui.dp(1), ui.dp(1)); photo.setBackground(ui.shape(ui.soft, 99, ui.borderStrong)); photo.addView(ui.avatar(identity, 32), new FrameLayout.LayoutParams(ui.dp(32), ui.dp(32), Gravity.CENTER)); photo.setFocusable(authenticated); photo.setContentDescription(ui.t("Change avatar")); photo.setEnabled(authenticated); photo.setOnClickListener(view -> { if (active && authenticated) avatar.run(); }); footer.addView(photo, new LayoutParams(ui.dp(34), ui.dp(34)));
        LinearLayout copy = ui.column(); TextView name = ui.text(NativeAvatars.name(identity), 12, ui.text); presentation.text(name, "text.ui"); ui.preciseText(name); name.setSingleLine(true); name.setEllipsize(android.text.TextUtils.TruncateAt.END); copy.addView(name, new LayoutParams(-1, -2));
        TextView hint = ui.text(serverName, 9, ui.muted); presentation.text(hint, "text.meta"); hint.setSingleLine(true); hint.setEllipsize(android.text.TextUtils.TruncateAt.END); LayoutParams detail = new LayoutParams(-1, -2); detail.topMargin = ui.dp(4); copy.addView(hint, detail); presentation.margins(hint, 4, 0);
        LayoutParams identityParams = new LayoutParams(0, -2, 1); identityParams.setMarginStart(ui.dp(10)); footer.addView(copy, identityParams);
        if (!connectionAction.isEmpty()) {
            NativeUi.IconButton action = ui.icon(connectionPending ? "spinner" : connectionAction.equals("Retry") ? "refresh" : "plug", 16, ui.t(connectionAction), () -> { if (active && !connectionPending) login.run(); });
            action.setEnabled(!connectionPending); connection = action;
            LayoutParams at = new LayoutParams(ui.dp(32), ui.dp(32)); at.setMarginStart(ui.dp(6)); footer.addView(action, at);
        } else if (desktopAvailable && authenticated) {
            remote = ui.icon("monitor-up", 16, ui.t("Remote connection"), () -> { if (active && desktopAvailable) desktop.run(); });
            remote.setTooltipText(ui.t("Remote connection"));
            LayoutParams action = new LayoutParams(ui.dp(32), ui.dp(32)); action.setMarginStart(ui.dp(6));
            footer.addView(remote, action);
        }
        if (adbAvailable && authenticated) {
            String label = NativeLocalPresentation.compose(ui, ui.t("ADB bridge"), adbStatus.isEmpty() ? "" : " · ", adbStatus);
            adb = ui.icon("smartphone", 16, label, () -> { if (active && adbAvailable) openAdb.run(); });
            adb.setTooltipText(label);
            FrameLayout entry = new FrameLayout(ui.context);
            entry.addView(adb, new FrameLayout.LayoutParams(ui.dp(32), ui.dp(32)));
            if (!adbPhase.equals("IDLE") && !adbPhase.equals("FAILED")) {
                View dot = new View(ui.context);
                dot.setTag("adb-status");
                dot.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
                dot.setBackground(ui.shape(adbPhase.equals("ONLINE") ? ui.green : ui.noticeText, 99, ui.sidebar));
                FrameLayout.LayoutParams position = new FrameLayout.LayoutParams(ui.dp(8), ui.dp(8), Gravity.TOP | Gravity.END);
                position.topMargin = ui.dp(3); position.setMarginEnd(ui.dp(3)); entry.addView(dot, position);
            }
            LayoutParams position = new LayoutParams(ui.dp(32), ui.dp(32)); position.setMarginStart(ui.dp(6));
            footer.addView(entry, position);
        }
        LayoutParams action = new LayoutParams(ui.dp(32), ui.dp(32)); action.setMarginStart(ui.dp(10)); footer.addView(ui.icon("settings", 16, ui.t("Server settings"), () -> { if (active) settings.run(); }), action);
        LayoutParams exit = new LayoutParams(ui.dp(32), ui.dp(32)); exit.setMarginStart(ui.dp(10));
        NativeUi.IconButton signOut = ui.icon("log-out", 16, ui.t("Sign out"), () -> { if (active && authenticated) logout.run(); });
        signOut.setEnabled(authenticated); footer.addView(signOut, exit);
    }
    void desktop(boolean available, Runnable connect) {
        desktop = connect;
        if (desktopAvailable == available) return;
        desktopAvailable = available;
        if (active) footer();
    }
    void adb(boolean available, String phase, String status, Runnable open) {
        openAdb = open;
        if (adbAvailable == available && adbPhase.equals(phase) && adbStatus.equals(status)) return;
        adbAvailable = available; adbPhase = phase; adbStatus = status;
        if (active) footer();
    }
    private void cancelScrollRestore() { if (restoreScroll != null) scroll.removeCallbacks(restoreScroll); restoreScroll = null; }
    void deactivate() {
        active = false; typographyAnchor = null; typographyLaidOut = false; typographyRows.clear();
        if (typographySession != null) { typographySession.unprotectReflow(scroll); typographySession = null; }
        if (typographyReading != null) { typographyReading.close(); typographyReading = null; }
        if (getViewTreeObserver().isAlive()) getViewTreeObserver().removeOnPreDrawListener(typographyDraw);
        removeCallbacks(refreshKanban); if(kanban!=null)kanban.close(); epoch++; cancelScrollRestore(); removeCallbacks(refreshTimes);
        NativeCalendarClock.watch(getContext(), calendar, false);
        for (NativeChatLink row : chatRows) if (row.operators != null) row.operators.deactivate();
    }
    @Override public void onVisibilityAggregated(boolean visible) {
        super.onVisibilityAggregated(visible); scheduleKanban();
        NativeCalendarClock.watch(getContext(), calendar, active && visible && isAttachedToWindow());
    }
    @Override protected void onAttachedToWindow() {
        super.onAttachedToWindow();
        groups.clear(); rowMetadata.clear();
        if (active && ui.chatPresentation != null) {
            typographySession = ui.chatPresentation.typography;
            typographySession.protectReflow(scroll, this::prepareTypography);
            typographyReading = new NativeTypographyProtection.Reading(scroll, typographyRows, ui.dp(24));
            getViewTreeObserver().addOnPreDrawListener(typographyDraw);
        }
        refreshTimes(); scheduleKanban();
    }
    @Override protected void onVisibilityChanged(View changed, int visibility) { super.onVisibilityChanged(changed, visibility); refreshTimes(); }
    @Override protected void onWindowVisibilityChanged(int visibility) { super.onWindowVisibilityChanged(visibility); refreshTimes(); }
    @Override public void onWindowFocusChanged(boolean focused) { super.onWindowFocusChanged(focused); if (focused) refreshTimes(); }
    @Override protected void onDetachedFromWindow() { deactivate(); super.onDetachedFromWindow(); }
    @Override protected void onDraw(Canvas canvas) { super.onDraw(canvas); border.setColor(ui.line); canvas.drawRect(getWidth() - ui.dp(1), 0, getWidth(), getHeight(), border); }
}
