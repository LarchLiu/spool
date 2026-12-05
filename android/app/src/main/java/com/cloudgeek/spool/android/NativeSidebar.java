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
final class NativeSidebar extends LinearLayout {
    final LinearLayout brand, navigation, footer;
    final ScrollView scroll;
    final List<NativeProjectRow> projectRows = new ArrayList<>();
    final List<NativeChatLink> chatRows = new ArrayList<>();
    final List<View> headings = new ArrayList<>(), moreButtons = new ArrayList<>();
    final NativeSidebarState state;
    private final NativeUi ui;
    private final Consumer<String> select, create;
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
    private BiConsumer<String,String> taskNavigate=(project,task)->{};
    void taskNavigate(BiConsumer<String,String> action){taskNavigate=action;}
    private NativeFileBrowser.Read taskRead;
    void taskRead(NativeFileBrowser.Read value) { taskRead=value; }
    private final java.util.Set<String> taskModes, expandedTasks;
    private final java.util.Map<String,JSONArray> taskLists=new java.util.HashMap<>();
    private final java.util.Map<String,String> taskNext=new java.util.HashMap<>();
    private final java.util.Map<String,Integer> taskPageCount=new java.util.HashMap<>();
    private final java.util.Map<String,JSONArray> taskSessions=new java.util.HashMap<>();
    private final java.util.Map<String,String> taskSessionNext=new java.util.HashMap<>();
    private final java.util.Map<String,Integer> taskSessionPageCount=new java.util.HashMap<>();
    private final java.util.Map<String,String> taskErrors=new java.util.HashMap<>();
    private final java.util.Set<String> taskSessionLoading=new java.util.HashSet<>();
    private JSONObject taskSummary;
    private boolean summaryLoading;
    private final java.util.Set<String> taskLoading=new java.util.HashSet<>();
    private final Runnable refreshTasks=this::refreshTaskLists;
    private void refreshTaskLists(){if(!active||!isAttachedToWindow()||!isShown())return;loadTaskSummary();for(String id:new java.util.HashSet<>(taskModes))loadTasks(id);postDelayed(refreshTasks,3000);}
    private String taskIdentity="";
    private void loadTaskSummary(){if(taskRead==null||cached||summaryLoading||user.optString("id").isEmpty())return;summaryLoading=true;String identity=taskIdentity;taskRead.read("/api/tasks/summary",(value,error)->{if(!active||!identity.equals(taskIdentity))return;summaryLoading=false;if(error!=null)return;JSONObject previous=taskSummary;taskSummary=value;if(previous==null||!previous.toString().equals(value.toString())){signature="";render();}});}
    private void loadTasks(String project) {
        if(taskRead==null||cached||!taskLoading.add(project))return;
        String identity=serverID+":"+user.optString("id");
        loadTaskPages(project,identity,"",0,new JSONArray());
    }
    private void loadTaskPages(String project,String identity,String after,int page,JSONArray items){taskRead.read("/api/projects/"+project+"/tasks"+(after.isEmpty()?"":"?after="+android.net.Uri.encode(after)),(value,error)->{if(!active||!identity.equals(serverID+":"+user.optString("id")))return;if(error!=null){taskLoading.remove(project);taskErrors.put(project,error.getMessage());signature="";render();return;}taskErrors.remove(project);JSONArray values=value.optJSONArray("items");if(values!=null)for(int i=0;i<values.length();i++)items.put(values.opt(i));String next=value.optString("next_cursor");if(!next.isEmpty()&&page+1<taskPageCount.getOrDefault(project,1)){loadTaskPages(project,identity,next,page+1,items);return;}taskLoading.remove(project);taskNext.put(project,next);JSONArray previous=taskLists.put(project,items);if(previous==null||!previous.toString().equals(items.toString())){signature="";render();}for(int i=0;i<items.length();i++){String id=items.optJSONObject(i).optString("id");if(expandedTasks.contains(id))loadTaskSessions(project,id,"");}});}
    private void taskList(String project) {
        if(taskErrors.containsKey(project))empty(taskErrors.get(project),true);
        JSONArray values=taskLists.get(project);if(values==null){if(!taskErrors.containsKey(project)){empty("Loading…",true);post(()->loadTasks(project));}return;}
        for(int i=0;i<values.length();i++){
            JSONObject task=values.optJSONObject(i);if(task==null)continue;String id=task.optString("id");JSONObject spec=task.optJSONObject("spec");
            LinearLayout row=ui.row();row.addView(ui.icon(expandedTasks.contains(id)?"chevron-down":"chevron-right",14,ui.t("Expand"),()->{if(!expandedTasks.add(id))expandedTasks.remove(id);else loadTaskSessions(project,id,"");state.saveTaskNavigation();signature="";render();}));Button toggle=ui.quietButton((spec==null?id:spec.optString("title"))+" · "+task.optString("status"),()->taskNavigate.accept(project,id));row.addView(toggle,new LayoutParams(0,-2,1));navigation.addView(row);
            if(expandedTasks.contains(id)){JSONArray sessions=taskSessions.get(id);if(sessions==null){empty("Loading…",true);post(()->loadTaskSessions(project,id,""));}else for(int j=0;j<sessions.length();j++)chatRow(sessions.optJSONObject(j),true,"task:");String next=taskSessionNext.getOrDefault(id,"");if(!next.isEmpty())more("Show more",true,"task-sessions-more:"+id,()->loadTaskSessions(project,id,next));}
        }
        if(values.length()==0)empty("No tasks yet",true);
        if(!taskNext.getOrDefault(project,"").isEmpty())more("Show more",true,"task-more:"+project,()->{taskPageCount.put(project,taskPageCount.getOrDefault(project,1)+1);loadTasks(project);});
    }
    private void loadTaskSessions(String project,String task,String after) {
        if(taskRead==null||cached||!taskSessionLoading.add(task))return;
        if(!after.isEmpty())taskSessionPageCount.put(task,taskSessionPageCount.getOrDefault(task,1)+1);
        loadTaskSessionPages(project,task,taskIdentity,"",0,new JSONArray());
    }
    private void loadTaskSessionPages(String project,String task,String identity,String after,int page,JSONArray items) {
        taskRead.read("/api/projects/"+project+"/tasks/"+task+"/sessions"+(after.isEmpty()?"":"?after="+android.net.Uri.encode(after)),(value,error)->{
            if(!active||!identity.equals(taskIdentity))return;
            if(error!=null){taskSessionLoading.remove(task);return;}
            JSONArray values=value.optJSONArray("items");
            if(values!=null)for(int i=0;i<values.length();i++)items.put(values.opt(i));
            String next=value.optString("next_cursor");
            if(!next.isEmpty()&&page+1<taskSessionPageCount.getOrDefault(task,1)){loadTaskSessionPages(project,task,identity,next,page+1,items);return;}
            java.util.Map<String,JSONObject> sessions=new java.util.LinkedHashMap<>();
            for(int i=0;i<items.length();i++){
                JSONObject run=items.optJSONObject(i),bot=run.optJSONObject("bot");String session=run.optString("session_id");
                if(session.isEmpty())continue;
                JSONObject previous=sessions.get(session);int count=previous==null?1:previous.optInt("run_count")+1;
                if(previous!=null&&previous.optLong("updated_at")>run.optLong("created_at")){try{previous.put("run_count",count);}catch(org.json.JSONException ignored){}continue;}
                try{sessions.put(session,new JSONObject().put("id",session).put("project_id",project).put("origin_kind","project_task").put("task_id",task).put("session_role",run.optString("kind")).put("title",run.optString("kind")+" · "+(bot==null?"":bot.optString("name"))+" · "+count+" ×").put("backend",bot==null?"codex":bot.optString("backend")).put("status",run.optString("status")).put("run_count",count).put("updated_at",run.optLong("created_at")));}catch(org.json.JSONException ignored){}
            }
            JSONArray out=new JSONArray(sessions.values());
            JSONArray previous=taskSessions.put(task,out);taskSessionNext.put(task,next);taskSessionLoading.remove(task);
            if(previous==null||!previous.toString().equals(out.toString())){signature="";render();}
        });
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
    private String project = "", chat = "", backend = "", signature = "";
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
        this.taskModes = state.taskModes; this.expandedTasks = state.expandedTasks;
        setOrientation(VERTICAL); setPadding(0, 0, ui.dp(1), 0); setBackgroundColor(ui.sidebar); setWillNotDraw(false);
        brand = ui.row(); brand.setPadding(ui.dp(18), 0, ui.dp(18), 0); brand.addView(ui.logo(32));
        TextView name = ui.text("Spool", 17, ui.text); ui.typography(name, 17, ui.text, 750); ui.fixedLineHeight(name, 20f / 17); name.setLetterSpacing(-.5f / 17);
        LayoutParams label = new LayoutParams(0, -2, 1); label.setMarginStart(ui.dp(10)); brand.addView(name, label); brand.addView(ui.icon("palette", 18, ui.t("Appearance and language"), () -> { if (active) appearance.run(); })); brand.addView(ui.icon("close", 18, ui.t("Close sidebar"), () -> { if (active) close.run(); })); addView(brand, new LayoutParams(-1, ui.dp(49))); addView(ui.divider());
        scroll = new ScrollView(ui.context); scroll.setVerticalScrollBarEnabled(false); scroll.setContentDescription(ui.t("Workspace"));
        navigation = ui.column(); navigation.setPadding(ui.dp(4), 0, ui.dp(4), ui.dp(24)); scroll.addView(navigation, new ScrollView.LayoutParams(-1, -2)); addView(scroll, new LayoutParams(-1, 0, 1));
        scroll.setOnScrollChangeListener((view, x, y, oldX, oldY) -> { if (active) state.scrollY = y; });
        addView(ui.divider()); footer = ui.row(); footer.setPadding(ui.dp(10), ui.dp(14), ui.dp(10), ui.dp(14)); addView(footer, new LayoutParams(-1, ui.dp(63)));
    }

    void bind(JSONObject user, JSONArray projects, JSONArray chats, String project, String chat, String backend, boolean posting) {
        bind(user, projects, chats, project, chat, backend, posting, false);
    }

    void bind(JSONObject user, JSONArray projects, JSONArray chats, String project, String chat, String backend, boolean posting, boolean cached) {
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
        row.setBackground(ui.states(0, 6, 0, ui.hover, 0));
        TextView text = ui.text(ui.t(title), 13, ui.muted); ui.typography(text, 13, ui.muted, 500); ui.fixedLineHeight(text, 22f / 13);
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
        LayoutParams at = new LayoutParams(-1, ui.dp(31)); at.bottomMargin = ui.dp(9); navigation.addView(row, at); headings.add(row); if (android.os.Build.VERSION.SDK_INT >= 28) row.setAccessibilityHeading(true);
        return open;
    }
    private void more(String title, boolean nested, String tag, Runnable action) {
        Button button = ui.quietButton(ui.t(title), () -> { if (active) action.run(); }); ui.typography(button, 13, ui.muted, 400); ui.preciseText(button); button.setGravity(Gravity.START | Gravity.CENTER_VERTICAL); button.setPadding(ui.dp(8), ui.dp(6), ui.dp(8), ui.dp(6)); button.setBackground(ui.states(0, 7, 0, ui.hover, 0)); button.setTag(tag);
        LayoutParams at = new LayoutParams(-2, ui.dp(27)); if (nested) at.setMarginStart(ui.dp(24)); navigation.addView(button, at); moreButtons.add(button);
    }
    private void empty(String key, boolean nested) {
        TextView text = ui.text(ui.t(key), 11, ui.subtle); ui.fixedLineHeight(text, 1.8f); ui.preciseText(text); text.setPadding(ui.dp(nested ? 32 : 8), ui.dp(2), ui.dp(8), ui.dp(2));
        // The paragraph's 11px margin collapses with the heading's 9px and next section's 25px.
        LayoutParams at = new LayoutParams(-1, -2); at.topMargin = ui.dp(nested ? 11 : 2); at.bottomMargin = ui.dp(nested ? 11 : 0); navigation.addView(text, at);
    }
    private void list(String project, boolean nested) {
        List<JSONObject> ordered = NativeSidebarState.sorted(chats, project); int limit = project == null ? state.recentLimit : state.limit(project);
        for (int i = 0; i < Math.min(ordered.size(), limit); i++) {
            chatRow(ordered.get(i), nested, nested ? "project:" : "recent:");
        }
        if (ordered.isEmpty()) empty("No conversations yet.", nested);
        if (ordered.size() > 5) more(ordered.size() > limit ? "Show more" : "Show less", nested, "more:" + (project == null ? "recents" : project), () -> { state.moreChats(project, ordered.size()); render(); });
    }
    private void chatRow(JSONObject value, boolean nested, String prefix) {
        String id = value.optString("id");
        NativeChatLink row = new NativeChatLink(ui, value, nested, chat.equals(id), backend, person, () -> { if (!active || cached) return; state.expanded.add(value.optString("project_id")); select.accept(id); }); row.open.setEnabled(!cached); row.open.setTag(prefix + id); navigation.addView(row, new LayoutParams(-1, ui.dp(31))); chatRows.add(row);
        row.notification(notifications.kind(id));
        View.OnLongClickListener options = view -> {
            if (!active || cached) return false;
            chatOptions.accept(value, row.open);
            return true;
        };
        row.open.setOnLongClickListener(options);
        row.setOnLongClickListener(options);
    }
    private void render() {
        if (!active) return;
        String identity=serverID+":"+user.optString("id");if(!identity.equals(taskIdentity)){taskIdentity=identity;taskLists.clear();taskNext.clear();taskPageCount.clear();taskLoading.clear();taskSessions.clear();taskSessionNext.clear();taskSessionPageCount.clear();taskSessionLoading.clear();taskErrors.clear();taskSummary=null;summaryLoading=false;}
        StringBuilder next = new StringBuilder().append(serverID).append(serverLabel).append('\0').append(serverName).append(ServerProfiles.displayAccount(user)).append(project).append('\0').append(chat).append('\0').append(backend).append(posting).append(cached).append(state.projectLimit).append(state.recentLimit).append(state.expanded).append(state.chatLimits);
        next.append(state.pinned).append(state.collapsed).append(localRecordingsAvailable);
        if (user.optString("id").isEmpty() && !cached) next.append(connectionAction);
        // Metadata signatures must never serialize transcript payloads or hidden agent catalogs.
        for (int i = 0; i < projects.length(); i++) {
            JSONObject value = projects.optJSONObject(i);
            next.append(new JSONArray().put(value.optString("id")).put(value.optString("name")).put(value.optBoolean("can_create", true)));
        }
        for (int i = 0; i < chats.length(); i++) {
            JSONObject value = chats.optJSONObject(i);
            next.append(new JSONArray().put(value.optString("id")).put(value.optString("project_id")).put(value.optString("title"))
                    .put(value.optString("backend")).put(value.optString("status")).put(value.opt("updated_at")).put(value.optBoolean("local_session")).put(NativeChatState.canEdit(value)));
            JSONArray participants = value.optJSONArray("participants");
            if (participants != null) for (int j = 0; j < participants.length(); j++) next.append(ServerProfiles.displayAccount(person.apply(participants.optJSONObject(j).optString("id"))));
        }
        if (signature.contentEquals(next)) return;
        signature = next.toString();
        cancelScrollRestore();
        String focus = ""; View focused = findFocus(); if (focused != null && focused.getTag() != null) focus = focused.getTag().toString();
        int y = state.scrollY, renderEpoch = ++epoch;
        navigation.removeAllViews(); projectRows.clear(); chatRows.clear(); moreButtons.clear(); headings.clear();
        if (user.optString("id").isEmpty() && !cached) {
            empty(connectionAction.isEmpty() || connectionAction.equals("Sign in")
                    ? "Sign in to view this server’s workspace." : "Connect to view this server’s workspace.", false); footer(); return;
        }
        String taskLabel=ui.t("Tasks");
        if(taskSummary!=null){if(taskSummary.optInt("active")>0)taskLabel+=" · "+taskSummary.optInt("active")+" "+ui.t("Working");if(taskSummary.optInt("awaiting_me")>0)taskLabel+=" · "+taskSummary.optInt("awaiting_me")+" "+ui.t("Awaiting my action");}
        Button taskButton = ui.quietButton(taskLabel, () -> projectPlugins.accept(NativeProjectPlugins.TASKS, ""));
        ui.typography(taskButton, 13, ui.muted, 500);
        ui.fixedLineHeight(taskButton, 22f / 13);
        ui.setButtonIcon(taskButton, "list-todo", 14, false);
        taskButton.setGravity(Gravity.START | Gravity.CENTER_VERTICAL);
        taskButton.setPadding(ui.dp(8), 0, ui.dp(8), 0);
        LayoutParams taskParams = new LayoutParams(-1, ui.dp(31)); taskParams.bottomMargin = ui.dp(9);
        navigation.addView(taskButton, taskParams);
        if (localRecordingsAvailable && !cached) {
            Button recordings = ui.quietButton(ui.t("meetings.localRecordings"), () -> { if (active) openLocalRecordings.run(); });
            recordings.setTag("local-recordings");
            ui.typography(recordings, 13, ui.muted, 500);
            ui.setButtonIcon(recordings, "audio_lines", 14, false);
            recordings.setGravity(Gravity.START | Gravity.CENTER_VERTICAL);
            recordings.setPadding(ui.dp(8), 0, ui.dp(8), 0);
            LayoutParams recordingsParams = new LayoutParams(-1, ui.dp(40));
            recordingsParams.bottomMargin = ui.dp(9);
            navigation.addView(recordings, recordingsParams);
        }
        if(taskSummary==null)post(this::loadTaskSummary);
        if (heading("Pinned", "pinned")) {
            List<JSONObject> pinned = state.pinnedChats(chats);
            for (JSONObject value : pinned) chatRow(value, false, "pinned:");
            if (pinned.isEmpty()) empty("No pinned chats", false);
        }
        navigation.addView(ui.space(25));
        if (heading("Projects", "projects")) {
            for (int i = 0; i < Math.min(projects.length(), state.projectLimit); i++) {
                JSONObject value = projects.optJSONObject(i); String id = value.optString("id"); boolean open = state.expanded.contains(id);
                NativeProjectRow row = new NativeProjectRow(ui, () -> { if (!active) return; state.toggle(id); render(); }, () -> { if (active && !cached) create.accept(id); }, () -> { if (active && !cached) projectPlugins.accept(NativeProjectPlugins.WIKI, id); }); row.bind(value, open, posting || cached); row.toggle.setTag("project:" + id); row.create.setTag("new:" + id); row.wiki.setTag("wiki:" + id); row.wiki.setEnabled(!cached); row.wiki.setAlpha(cached ? .45f : 1f);
                row.status(chats, notifications);
                NativeUi.IconButton taskToggle=ui.icon(taskModes.contains(id)?"list-tree":"messages-square",14,ui.t(taskModes.contains(id)?"Task sessions; switch to human sessions":"Human sessions; switch to task sessions"),()->{if(!taskModes.add(id))taskModes.remove(id);else loadTasks(id);state.saveTaskNavigation();removeCallbacks(refreshTasks);postDelayed(refreshTasks,3000);signature="";render();});
                NativeUi.IconButton kanban=ui.icon("columns",14,ui.t("Kanban"),()->projectPlugins.accept(NativeProjectPlugins.KANBAN,id));
                NativeUi.IconButton meetings = ui.icon("audio_lines", 14, ui.t("meetings.openProject", "project", value.optString("name")),
                        () -> { if (active) projectPlugins.accept(NativeProjectPlugins.MEETINGS, id); });
                meetings.setTag("meetings:" + id);
                bindMeetingPulse(row);
                // Match Wiki/new-chat's 14dp glyph inside 27dp, rather than IconButton's default 32dp.
                int actionSize = ui.dp(27), glyphSize = ui.dp(14), inset = (actionSize - glyphSize) / 2;
                int endInset = actionSize - glyphSize - inset;
                for (NativeUi.IconButton action : new NativeUi.IconButton[] {taskToggle, kanban, meetings})
                    action.setPadding(inset, inset, endInset, endInset);
                taskToggle.setSelected(taskModes.contains(id));row.actions.addView(taskToggle,0,new LayoutParams(actionSize,actionSize));
                row.actions.addView(kanban,new LayoutParams(actionSize,actionSize));
                row.actions.addView(meetings,new LayoutParams(actionSize,actionSize));
                navigation.addView(row, new LayoutParams(-1, ui.dp(31))); projectRows.add(row); if (open) {if(taskModes.contains(id))taskList(id);else list(id,true);} navigation.addView(ui.space(5));
            }
            if (projects.length() == 0) empty("No authorized projects", false);
            if (projects.length() > state.projectLimit) more("Show more", false, "more:projects", () -> { state.moreProjects(); render(); });
        }
        navigation.addView(ui.space(25));
        if (heading("Recents", "recents")) { list(null, false); if (chats.length() == 0) navigation.addView(ui.space(11)); }
        footer();
        View restore = focus.isEmpty() ? null : findViewWithTag(focus);
        restoreScroll = () -> { restoreScroll = null; if (!active || renderEpoch != epoch) return; if (restore != null) restore.requestFocus(); scroll.scrollTo(0, y); };
        scroll.post(restoreScroll);
    }
    private void footer() {
        footer.removeAllViews();
        remote = null; adb = null; connection = null;
        JSONObject identity = account == null ? user : account;
        if (identity.optString("id").isEmpty()) {
            TextView name = ui.text(serverLabel, 12, ui.text); name.setSingleLine(true); name.setEllipsize(android.text.TextUtils.TruncateAt.END);
            footer.addView(name, new LayoutParams(0, -2, 1));
            if (!hasServer) return;
            footer.addView(ui.icon("settings", 16, ui.t("Settings"), () -> { if (active) settings.run(); }));
            Button action = ui.quietButton(ui.t(connectionAction.isEmpty() ? "Sign in" : connectionAction), () -> { if (active && !connectionPending) login.run(); });
            action.setEnabled(!connectionPending); connection = action; footer.addView(action);
            return;
        }
        boolean authenticated = connectionAction.isEmpty() && !user.optString("id").isEmpty();
        FrameLayout photo = new FrameLayout(ui.context); photo.setPadding(ui.dp(1), ui.dp(1), ui.dp(1), ui.dp(1)); photo.setBackground(ui.shape(ui.soft, 99, ui.borderStrong)); photo.addView(ui.avatar(identity, 32), new FrameLayout.LayoutParams(ui.dp(32), ui.dp(32), Gravity.CENTER)); photo.setFocusable(authenticated); photo.setContentDescription(ui.t("Change avatar")); photo.setEnabled(authenticated); photo.setOnClickListener(view -> { if (active && authenticated) avatar.run(); }); footer.addView(photo, new LayoutParams(ui.dp(34), ui.dp(34)));
        LinearLayout copy = ui.column(); TextView name = ui.text(NativeAvatars.name(identity), 12, ui.text); ui.fixedLineHeight(name, 14f / 12); ui.preciseText(name); name.setSingleLine(true); name.setEllipsize(android.text.TextUtils.TruncateAt.END); copy.addView(name, new LayoutParams(-1, -2));
        TextView hint = ui.text(serverName, 9, ui.muted); ui.fixedLineHeight(hint, 10f / 9); hint.setSingleLine(true); hint.setEllipsize(android.text.TextUtils.TruncateAt.END); LayoutParams detail = new LayoutParams(-1, -2); detail.topMargin = ui.dp(4); copy.addView(hint, detail);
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
            String label = ui.t("ADB bridge") + (adbStatus.isEmpty() ? "" : " · " + adbStatus);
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
        LayoutParams action = new LayoutParams(ui.dp(32), ui.dp(32)); action.setMarginStart(ui.dp(10)); footer.addView(ui.icon("settings", 16, ui.t("Settings"), () -> { if (active) settings.run(); }), action);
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
    void deactivate() { active = false; epoch++; cancelScrollRestore(); removeCallbacks(refreshTimes);removeCallbacks(refreshTasks); NativeCalendarClock.watch(getContext(), calendar, false); for (NativeChatLink row : chatRows) if (row.operators != null) row.operators.deactivate(); }
    @Override public void onVisibilityAggregated(boolean visible) {
        super.onVisibilityAggregated(visible);
        NativeCalendarClock.watch(getContext(), calendar, active && visible && isAttachedToWindow());
    }
    @Override protected void onAttachedToWindow() { super.onAttachedToWindow(); refreshTimes(); removeCallbacks(refreshTasks);postDelayed(refreshTasks,3000); }
    @Override protected void onVisibilityChanged(View changed, int visibility) { super.onVisibilityChanged(changed, visibility); refreshTimes(); }
    @Override protected void onWindowVisibilityChanged(int visibility) { super.onWindowVisibilityChanged(visibility); refreshTimes(); }
    @Override public void onWindowFocusChanged(boolean focused) { super.onWindowFocusChanged(focused); if (focused) refreshTimes(); }
    @Override protected void onDetachedFromWindow() { deactivate(); super.onDetachedFromWindow(); }
    @Override protected void onDraw(Canvas canvas) { super.onDraw(canvas); border.setColor(ui.line); canvas.drawRect(getWidth() - ui.dp(1), 0, getWidth(), getHeight(), border); }
}
