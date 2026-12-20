package com.cloudgeek.spool.android;

import android.os.Handler;
import android.os.Looper;
import android.view.View;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import java.util.function.Consumer;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.json.JSONArray;
import org.json.JSONObject;

/** Call reports for local and federated agents, with composer routing only to trusted servers. */
final class NativeRemoteAgents implements NativeComposerCommands.ClientMenu {
    interface Host {
        void request(JSONObject input, Consumer<Object> done, Consumer<Exception> failed);
        void parent(Consumer<String> done, Consumer<Exception> failed);
        void changed();
        void error(Exception error);
        void open(String url);
        void openChat(String id);
    }
    private static final String LOCAL_DESTINATION = "local";
    private static final Pattern MENTION = Pattern.compile("(?:^|\\s)@([^\\s]*)$");
    // Android 不支持 UNICODE_CHARACTER_CLASS；显式补齐宿主 Java 的 Unicode 空白语义。
    private static final Pattern TITLE_SENTENCE = Pattern.compile("^.*?(?:[.!?](?=[\\s\\p{Z}\\u0085]|$)|[。！？])");
    private final Host host;
    private final Handler main = new Handler(Looper.getMainLooper());
    private final Runnable poll = this::refreshCalls;
    private NativeUi ui;
    private NativeUi.Composer composer;
    private LinearLayout controls;
    private String controlsKey = "", scope = "", chat = "", targetsKey = "";
    private String projectError = "";
    private SendReceipt retry;
    private static final class SendReceipt {
        final String key, server, id = UUID.randomUUID().toString();
        boolean observed;
        SendReceipt(String key, String server) { this.key = key; this.server = server; }
    }
    private int epoch, projectRequest, agentRequest, serverRequest, configRequest;
    private static final String DSH = "deepseek-harness";
    private String peerGeneration = "", configScope = "", configError = "";
    private JSONObject configDirectory, configChoices = new JSONObject(), continuationChoices;
    private boolean configLoading;
    private NativePopover modelPopover, permissionPopover;
    private NativeAgentModelMenu modelMenu;
    private NativeAgentConfigMenu configMenu, permissionMenu;
    private boolean enabled, active, writable, posting, running, busy, serversLoaded, serversLoading, projectsLoading, polling, scheduled;
    private JSONArray servers = new JSONArray(), projects = new JSONArray(), agents = new JSONArray();
    // Keep an entry identity only while the authorized list continuously includes it.
    private Map<String, LiveCall> calls = new LinkedHashMap<>();
    private final Set<LiveCall> pollingTasks = new HashSet<>();
    private static final class LiveCall {
        JSONObject value;
        boolean optimistic, detailed, changing;
        int taskRequest;
        LiveCall(JSONObject value) { this.value = value; }
    }
    private JSONObject menuServer, targetServer, targetProject;
    private String conversation = "";
    NativeModelSelection selection = new NativeModelSelection("codex", "", "");
    private final NativeModelSelection.Memory modelSelectionMemory = new NativeModelSelection.Memory();
    private NativeDialog dialog;
    private LiveCall displayedCall;
    private LinearLayout taskRounds, taskResult, taskApproval, taskActions;
    private String displayedRounds = "";
    private boolean displayingHistory;
    private String displayedState = "", displayedResult = "", displayedApproval = "";

    NativeRemoteAgents(Host host) { this.host = host; }

    void attach(NativeUi ui, NativeUi.Composer composer) {
        closeDialog();
        this.ui = ui; this.composer = composer;
        controls = ui.column(); controlsKey = "";
        composer.box.addView(controls, 0, new LinearLayout.LayoutParams(-1, -2));
        composer.commands.clientMenu = this;
    }

    void bind(String scope, String chat, boolean enabled, boolean active, boolean writable,
            boolean posting, boolean running, JSONArray targets) {
        if (!this.scope.equals(scope) || !this.chat.equals(chat)) {
            reset(); this.scope = scope; this.chat = chat;
        }
        if ((this.enabled && !enabled) || (this.writable && !writable)) {
            ++epoch; polling = busy = serversLoading = projectsLoading = false;
            closeDialog(); calls.clear(); pollingTasks.clear(); retry = null; clearConfig();
        }
        this.enabled = enabled; this.active = active; this.writable = writable;
        this.posting = posting; this.running = running;
        // A temporarily missing list is not an answer about trust; keep the known servers.
        if (enabled && targets != null) {
            String key = targets.toString();
            if (!targetsKey.equals(key)) {
                ++serverRequest; serversLoading = false;
                targetsKey = key; servers = targets;
                serversLoaded = false;
            }
        }
        if (targeted() && find(servers, targetServer.optString("id")) == null) {
            targetServer = targetProject = null; conversation = ""; agents = new JSONArray(); clearConfig();
        }
        renderControls();
        if (active && enabled && !chat.isEmpty() && writable) schedule();
        else { main.removeCallbacks(poll); scheduled = false; }
    }

    void reset() {
        modelSelectionMemory.clear();
        clearConfig();
        if (modelPopover != null) modelPopover.dismiss();
        if (permissionPopover != null) permissionPopover.dismiss();
        modelMenu = null; configMenu = permissionMenu = null;
        ++epoch; ++projectRequest; ++agentRequest; ++serverRequest; main.removeCallbacks(poll); closeDialog();
        busy = serversLoading = serversLoaded = polling = projectsLoading = scheduled = false;
        menuServer = targetServer = targetProject = null;
        conversation = projectError = targetsKey = controlsKey = "";
        retry = null; calls.clear(); pollingTasks.clear();
        projects = agents = servers = new JSONArray();
        selection = new NativeModelSelection("codex", "", "");
    }

    void suspend() { active = false; scheduled = false; main.removeCallbacks(poll); closeDialog(); }
    void adoptChat(String id) { chat = id; }
    boolean targeted() { return targetServer != null && targetProject != null; }
    boolean busy() { return busy; }
    boolean ready() {
        if (!enabled || !targeted() || busy || !writable || running) return false;
        if (DSH.equals(selection.backend) && (!dynamicReady() || continuationChoices != null)) return false;
        boolean available = false;
        for (int i = 0; i < agents.length(); i++) {
            JSONObject agent = at(agents, i);
            if (agent.optString("backend").equals(selection.backend)) available = agent.optBoolean("enabled") && agent.optBoolean("installed");
        }
        return available && targetProject.optBoolean("can_create");
    }

    static String mention(String value) {
        Matcher match = MENTION.matcher(value);
        return match.find() ? match.group(1) : null;
    }
    static String consumeMention(String value) {
        String text = value.replaceFirst("(^|\\s)@[^\\s]*$", "$1");
        int end = text.length(); while (end > 0 && NativeGoalCommand.space(text.charAt(end - 1))) --end;
        return text.substring(0, end);
    }
    private String draft() { return composer.input.getText().toString(); }
    private void draft(String value) {
        composer.input.setText(value); composer.input.setSelection(composer.input.length()); composer.input.requestFocus();
    }

    @Override public List<NativeSlashCommand> suggestions(String text) {
        if (!enabled) return null;
        String query = mention(text);
        if (query == null) { menuServer = null; return null; }
        loadServers();
        List<NativeSlashCommand> rows = new ArrayList<>();
        JSONArray entries = menuServer == null ? servers : projects;
        String filter = query.toLowerCase(Locale.ROOT);
        for (int i = 0; i < entries.length(); i++) {
            JSONObject item = at(entries, i);
            if (menuServer == null && LOCAL_DESTINATION.equals(item.optString("id"))) continue;
            String detail = summary(item);
            if (!(item.optString("name") + " " + detail).toLowerCase(Locale.ROOT).contains(filter)) continue;
            if (menuServer != null && !item.optBoolean("can_create")) detail = (detail.isEmpty() ? "" : detail + " · ") + ui.t("Read-only");
            rows.add(option((menuServer == null ? "server:" : "project:") + item.optString("id"), item.optString("name"), detail,
                    menuServer == null ? "globe" : "folder", menuServer == null || item.optBoolean("can_create"), menuServer == null));
        }
        if (rows.isEmpty()) {
            // Ordinary text may end in "@word". With no server to offer, it stays a message.
            if (menuServer == null) return null;
            rows.add(option("empty", ui.t(projectsLoading ? "Loading conversation…" : "No authorized remote projects."), projectError, "info", false, false));
        }
        if (menuServer != null) rows.add(option("remote-back", ui.t("Back"), menuServer.optString("name"), "back", true, false));
        return rows;
    }

    @Override public void select(NativeSlashCommand command) {
        if (!command.enabled || busy || posting || running || !writable) return;
        String name = command.name;
        if (name.equals("remote-back")) back();
        else if (name.startsWith("server:")) {
            String id = name.substring(7);
            if (LOCAL_DESTINATION.equals(id)) return;
            menuServer = find(servers, id);
            if (menuServer == null) return;
            projects = new JSONArray(); projectError = ""; projectsLoading = true;
            draft(draft().replaceFirst("@[^\\s]*$", "@"));
            int request = ++projectRequest;
            request("projects", json("server", menuServer.optString("id")), value -> {
                if (request != projectRequest) return;
                projects = (JSONArray) value; projectsLoading = false; changed();
            }, error -> { if (request == projectRequest) { projectsLoading = false; projectError = error.getMessage(); changed(); } });
        } else if (name.startsWith("project:") && menuServer != null) {
            JSONObject project = find(projects, name.substring(8));
            if (project == null || !project.optBoolean("can_create")) return;
            String message = consumeMention(draft());
            chooseTarget(menuServer, project, "", null);
            draft(message);
        }
    }

    @Override public boolean canBack() { return menuServer != null; }
    @Override public boolean commandsEnabled() { return !targeted(); }

    @Override public boolean back() {
        if (menuServer != null) { ++projectRequest; menuServer = null; draft(draft().replaceFirst("@[^\\s]*$", "@")); return true; }
        return false;
    }

    boolean menuSubmission() {
        // Only the open target list takes the send. A mention that matched no
        // server, or a list the user dismissed, leaves the text to be sent.
        if (mention(draft()) != null && composer.commands.clientMenuShowing()) { composer.commands.select(); return true; }
        return false;
    }

    private void loadServers() {
        if (serversLoaded || serversLoading || !active || !writable || posting || running) return;
        serversLoading = true;
        int version = ++serverRequest;
        request("servers", new JSONObject(), value -> {
            if (version != serverRequest) return;
            serversLoading = false; serversLoaded = true; servers = (JSONArray) value;
            changed();
        }, error -> {
            if (version != serverRequest) return;
            // A failed refresh is not an empty list.
            serversLoading = false; serversLoaded = true; host.error(error); changed();
        });
    }

    private void chooseTarget(JSONObject server, JSONObject project, String conversation, NativeModelSelection keep) {
        if (targetServer == null || targetProject == null
                || !targetServer.optString("id").equals(server.optString("id"))
                || !targetProject.optString("id").equals(project.optString("id"))) modelSelectionMemory.clear();
        clearConfig();
        targetServer = server; targetProject = project; this.conversation = conversation; menuServer = null;
        agents = new JSONArray(); if (keep != null) selection = keep;
        int version = ++agentRequest;
        String serverID = server.optString("id"), projectID = project.optString("id");
        request("agents", json("server", serverID, "project", projectID), value -> {
            if (version != agentRequest || !targeted() || !targetServer.optString("id").equals(serverID) || !targetProject.optString("id").equals(projectID)) return;
            agents = (JSONArray) value;
            if (keep == null) for (int i = 0; i < agents.length(); i++) {
                JSONObject agent = at(agents, i);
                if (!agent.optBoolean("enabled") || !agent.optBoolean("installed")) continue;
                selection = NativeModelSelection.chat(agents, json("backend", agent.optString("backend"))); break;
            }
            // Probe failure is not an empty/successful capability answer. Legacy
            // agents remain available, while DSH never comes from the v1 list.
            JSONArray legacy = new JSONArray();
            for (int i = 0; i < agents.length(); i++) if (!DSH.equals(at(agents, i).optString("backend"))) legacy.put(at(agents, i));
            agents = legacy;
            request("dsh-delegation", json("server", serverID), response -> {
                if (version != agentRequest || !(response instanceof JSONObject probe) || !validProbe(probe)) {
                    if (version == agentRequest) host.error(new java.io.IOException("Invalid DSH delegation capabilities"));
                    return;
                }
                peerGeneration = probe.optString("peer_generation");
                request("agents-dynamic", json("server", serverID, "project", projectID), dynamic -> {
                    if (version != agentRequest || !(dynamic instanceof JSONArray)) return;
                    agents = (JSONArray) dynamic;
                    if (keep == null && findAgent(selection.backend) == null) for (int i = 0; i < agents.length(); ++i) {
                        JSONObject agent = at(agents, i);
                        if (agent.optBoolean("enabled") && agent.optBoolean("installed")) {
                            selection = NativeModelSelection.chat(agents, json("backend", agent.optString("backend"))); break;
                        }
                    }
                    if (DSH.equals(selection.backend)) loadConfig();
                    changed();
                });
            }, error -> { if (version == agentRequest) { host.error(error); changed(); } });
            changed();
        });
        changed();
    }

    void chooseModel() {
        if (!targeted() || busy) return;
        JSONArray available = agents;
        if (!conversation.isEmpty()) {
            available = new JSONArray();
            for (int i = 0; i < agents.length(); i++) {
                JSONObject agent = at(agents, i);
                if (agent.optString("backend").equals(selection.backend)) available.put(agent);
            }
        }
        NativePopover menu = NativePopover.model(ui);
        modelPopover = menu;
        modelMenu = new NativeAgentModelMenu(ui, available, selection, conversation.isEmpty() ? "" : selection.backend, true, modelSelectionMemory, value -> {
            if (!selection.backend.equals(value.backend)) { ++configRequest; configChoices = new JSONObject(); configScope = ""; configDirectory = null; configLoading = false; configError = ""; }
            selection = value;
            if (DSH.equals(value.backend)) loadConfig();
            changed();
        });
        menu.content.addView(modelMenu, new LinearLayout.LayoutParams(-1, -2));
        configMenu = newConfigMenu(menu, NativeAgentConfig.Partition.MODEL);
        configMenu.bind(null, configDirectory, configChoices, configLoading, configError, dynamicReady() && !posting && writable);
        modelMenu.bindAgentConfig(configMenu);
        modelMenu.previewAgentConfig(backend -> {
            if (DSH.equals(backend) && conversation.isEmpty() && !peerGeneration.isEmpty()) {
                modelMenu.bindAgentConfigPreview(DSH, configMenu);
                loadConfig();
            }
        });
        bindConfigMenus();
        menu.show(composer.model, true);
    }

    boolean usesDynamicConfig() { return targeted() && DSH.equals(selection.backend) && !peerGeneration.isEmpty(); }
    String modelLabel() { return NativeAgentConfig.modelSummary(ui, DSH, null, configDirectory, configChoices); }
    String permissionLabel() { return NativeAgentConfig.label(ui, DSH, NativeAgentConfig.Partition.PERMISSION, null, configDirectory, configChoices); }
    void choosePermission() {
        if (!usesDynamicConfig() || busy || posting || !writable) return;
        NativePopover menu = NativePopover.permission(ui); permissionPopover = menu;
        permissionMenu = newConfigMenu(menu, NativeAgentConfig.Partition.PERMISSION);
        permissionMenu.bind(null, configDirectory, configChoices, configLoading, configError, dynamicReady() && !posting && writable);
        menu.content.addView(permissionMenu, new LinearLayout.LayoutParams(-1, -2));
        bindConfigMenus(); menu.show(composer.permission, true);
    }
    private NativeAgentConfigMenu newConfigMenu(NativePopover menu, NativeAgentConfig.Partition partition) {
        final int source = epoch;
        final String target = configTarget();
        return new NativeAgentConfigMenu(ui, menu, DSH, partition, null, false, new NativeAgentConfigMenu.Actions() {
            public void change(JSONObject settings, Consumer<Exception> done) {
                if (source != epoch || !target.equals(configTarget()) || !dynamicReady() || busy || posting || !writable) {
                    done.accept(new java.io.IOException(ui.t("Chat session changed. Try again."))); return;
                }
                if (!NativeAgentConfig.invalidChoices(null, configDirectory, settings).isEmpty()) {
                    done.accept(new java.io.IOException("Invalid remote Agent configuration")); return;
                }
                selection = new NativeModelSelection(DSH, "", "");
                if (modelMenu != null) modelMenu.bind(selection);
                configChoices = explicitChoices(settings);
                loadConfig(); changed(); done.accept(null);
            }
            public void resetDraft(String id, Consumer<Exception> done) {
                if (source != epoch || !target.equals(configTarget()) || busy || posting || !writable) {
                    done.accept(new java.io.IOException(ui.t("Chat session changed. Try again."))); return;
                }
                configChoices = copy(configChoices); configChoices.remove(id);
                if (DSH.equals(selection.backend)) loadConfig();
                changed(); done.accept(null);
            }
            public void retry() { if (source == epoch && target.equals(configTarget())) loadConfig(); }
        }, host::error);
    }
    private JSONObject findAgent(String backend) {
        for (int i = 0; i < agents.length(); ++i) if (backend.equals(at(agents, i).optString("backend"))) return at(agents, i);
        return null;
    }
    private void clearConfig() {
        ++configRequest; peerGeneration = configScope = configError = "";
        configLoading = false; configDirectory = null; configChoices = new JSONObject(); continuationChoices = null;
    }
    private String configTarget() {
        return new JSONArray().put(scope).put(chat).put(targetServer == null ? "" : targetServer.optString("id"))
                .put(targetProject == null ? "" : targetProject.optString("id")).put(conversation).put(peerGeneration).toString();
    }
    private static String dependencyKey(JSONObject values) {
        Map<String, Object> ordered = new java.util.TreeMap<>();
        values.keys().forEachRemaining(id -> ordered.put(id, values.opt(id)));
        return new JSONObject(ordered).toString();
    }
    private static JSONObject explicitChoices(JSONObject values) {
        JSONObject result = new JSONObject();
        values.keys().forEachRemaining(id -> {
            Object value = values.opt(id);
            if (value instanceof Boolean || value instanceof String && !((String) value).isEmpty()) put(result, id, value);
        });
        return result;
    }
    private String configKey() { return configTarget() + "\n" + dependencyKey(configChoices); }
    private boolean dynamicReady() {
        return enabled && !peerGeneration.isEmpty() && configDirectory != null && !configLoading && configError.isEmpty()
                && configScope.equals(configKey()) && NativeAgentConfig.schemaKnown(null, configDirectory)
                && NativeAgentConfig.invalidChoices(null, configDirectory, configChoices).isEmpty();
    }
    private static boolean validCapabilities(JSONObject value) {
        JSONObject capabilities = value == null ? null : value.optJSONObject("capabilities");
        return capabilities != null && Boolean.TRUE.equals(capabilities.opt("dynamic_config"))
                && Boolean.TRUE.equals(capabilities.opt("delegation")) && Boolean.TRUE.equals(capabilities.opt("config_dependencies"));
    }
    private static boolean validProbe(JSONObject value) {
        return DSH.equals(value.optString("backend")) && value.optInt("schema_version") == 1
                && !value.optString("peer_generation").isEmpty() && validCapabilities(value);
    }
    private void loadConfig() {
        if (!enabled || !targeted() || peerGeneration.isEmpty()) return;
        final String key = configKey(), target = configTarget(), generation = peerGeneration;
        final JSONObject values = copy(configChoices);
        JSONObject fields = json("server", targetServer.optString("id"), "project", targetProject.optString("id"), "agent", DSH);
        if (!conversation.isEmpty()) put(fields, "conversation_id", conversation);
        if (values.length() > 0) put(fields, "config_options", values);
        int version = ++configRequest; configLoading = true; configError = ""; changed();
        request("config", fields, response -> {
            if (version != configRequest || !target.equals(configTarget()) || !key.equals(configKey())) return;
            try {
                JSONObject catalog = NativeAgentConfig.validateDirectoryResponse(response);
                if (catalog.optString("scope").isEmpty() || !generation.equals(catalog.optString("peer_generation")) || !validCapabilities(catalog)
                        || catalog.optJSONObject("dependencies") == null || !dependencyKey(values).equals(dependencyKey(catalog.optJSONObject("dependencies"))))
                    throw new java.io.IOException("Remote configuration capabilities or dependencies changed");
                if (configDirectory != null && !configDirectory.optString("scope").equals(catalog.optString("scope")) && configChoices.length() > 0) {
                    configChoices = new JSONObject(); configDirectory = null; configLoading = false;
                    host.error(new java.io.IOException("Remote configuration scope changed")); loadConfig(); return;
                }
                configDirectory = catalog; configScope = key; configLoading = false;
                configChoices = NativeAgentConfig.normalizedChoices(null, catalog, configChoices);
                if (!key.equals(configKey())) { loadConfig(); return; }
                if (continuationChoices != null) {
                    configChoices = NativeAgentConfig.normalizedChoices(null, catalog, continuationChoices); continuationChoices = null;
                    loadConfig(); return;
                }
                changed();
            } catch (java.io.IOException error) { configLoading = false; configError = error.getMessage(); host.error(error); changed(); }
        }, error -> {
            if (version != configRequest || !target.equals(configTarget()) || !key.equals(configKey())) return;
            configLoading = false; configError = error.getMessage() == null ? error.toString() : error.getMessage();
            host.error(error); changed();
        });
    }
    private void bindConfigMenus() {
        boolean editable = dynamicReady() && !busy && !posting && writable;
        if (modelPopover != null && modelPopover.isShowing() && configMenu != null) {
            configMenu.bind(null, configDirectory, configChoices, configLoading, configError, editable);
            if (modelMenu != null) modelMenu.refreshAgentConfig();
        }
        if (permissionPopover != null && permissionPopover.isShowing() && permissionMenu != null)
            permissionMenu.bind(null, configDirectory, configChoices, configLoading, configError, editable);
    }

    void send(String message, boolean attachments, Consumer<Boolean> done) {
        if (!ready() || posting || running) return;
        if (attachments) { host.error(new IllegalArgumentException(ui.t("Remote calls currently accept text only"))); return; }
        JSONObject fields = json("server", targetServer.optString("id"), "project", targetProject.optString("id"),
                "agent", selection.backend, "conversation_id", conversation, "message", message);
        if (DSH.equals(selection.backend)) {
            JSONObject values = explicitChoices(configChoices);
            if (values.length() > 0) put(fields, "config_options", values);
        } else { put(fields, "model", selection.model); put(fields, "reasoning_effort", selection.effort); }
        String key = fields.toString();
        if (retry == null || !retry.key.equals(key)) retry = new SendReceipt(key, fields.optString("server"));
        SendReceipt receipt = retry;
        put(fields, "request_id", receipt.id); put(fields, "wait_seconds", 1);
        busy = true; changed();
        int source = epoch;
        host.parent(id -> {
            if (source != epoch) return;
            adoptChat(id);
            request("delegate", fields, value -> {
                if (!(value instanceof JSONObject task) || task.optString("task_id").isEmpty() || task.optString("conversation_id").isEmpty() || task.optString("status").isEmpty()) {
                    busy = false; host.error(new java.io.IOException("Invalid remote delegation receipt")); done.accept(false); changed(); return;
                }
                JSONObject valueCall = json("server", receipt.server, "request_id", receipt.id, "message", message, "task", task);
                String idKey = callKey(valueCall);
                LiveCall previous = calls.get(idKey);
                if (!receipt.observed && previous == null) {
                    LiveCall entry = new LiveCall(valueCall);
                    entry.optimistic = true;
                    Map<String, LiveCall> next = new LinkedHashMap<>();
                    next.put(idKey, entry); next.putAll(calls); calls = next;
                }
                if (!receipt.observed || actionable(previous)) conversation = task.optString("conversation_id");
                retry = null;
                configChoices = new JSONObject(); configDirectory = null; ++configRequest;
                busy = false; if (DSH.equals(selection.backend)) loadConfig();
                done.accept(true); changed(); schedule();
            }, error -> { busy = false; host.error(error); done.accept(false); changed(); });
        }, error -> { if (source == epoch) { busy = false; host.error(error); done.accept(false); changed(); } });
    }

    private void refreshCalls() {
        scheduled = false;
        if (!active || !enabled || !writable || chat.isEmpty() || polling) return;
        polling = true;
        Set<LiveCall> optimisticAtStart = new HashSet<>();
        for (LiveCall entry : calls.values()) if (entry.optimistic) optimisticAtStart.add(entry);
        request("calls", new JSONObject(), value -> {
            polling = false;
            if (!active || !enabled || !writable) return;
            JSONArray latest = (JSONArray) value;
            Map<String, LiveCall> next = new LinkedHashMap<>();
            for (int i = 0; i < latest.length(); i++) {
                JSONObject call = at(latest, i);
                if (retry != null && retry.server.equals(call.optString("server"))
                        && retry.id.equals(call.optString("request_id", task(call).optString("request_id")))) retry.observed = true;
                String key = callKey(call);
                LiveCall entry = calls.get(key);
                JSONObject receipt = task(call);
                boolean historical = call.optBoolean("history_only");
                if (entry == null || entry.value.optBoolean("history_only") != historical || !sameTurn(task(entry.value), receipt)) entry = new LiveCall(call);
                JSONObject previous = task(entry.value);
                // 运行中的持久化回执不能覆盖已读取的实时详情。
                boolean keepDetail = !historical && ((running(receipt) && (entry.detailed || previous.optJSONObject("pending_approval") != null))
                        || (entry.detailed && !running(previous) && previous.optString("status").equals(receipt.optString("status"))
                            && previous.optLong("updated_at") >= receipt.optLong("updated_at")));
                if (keepDetail) {
                    call = copy(call);
                    put(call, "task", previous);
                } else {
                    entry.detailed = false;
                    if (running(previous) && !running(receipt)) ++entry.taskRequest;
                }
                entry.value = call; entry.optimistic = false;
                next.put(key, entry);
            }
            for (Map.Entry<String, LiveCall> pair : calls.entrySet()) {
                LiveCall entry = pair.getValue();
                if (entry.optimistic && !optimisticAtStart.contains(entry)) next.putIfAbsent(pair.getKey(), entry);
            }
            calls = next;
            changed();
            for (LiveCall entry : next.values()) if (!entry.optimistic) pollTask(entry);
            schedule();
        }, error -> { polling = false; schedule(); });
    }

    private void pollTask(LiveCall entry) {
        JSONObject call = entry.value;
        if (!actionable(entry) || !running(task(call)) || entry.changing || !pollingTasks.add(entry)) return;
        int revision = ++entry.taskRequest;
        request("task", taskFields(call), result -> {
            pollingTasks.remove(entry);
            if (active) updateTask(entry, result, revision);
        }, error -> pollingTasks.remove(entry));
    }

    private void schedule() {
        if (active && enabled && writable && !chat.isEmpty() && !scheduled && !polling) {
            scheduled = true; main.postDelayed(poll, 1500);
        }
    }

    private boolean current(LiveCall entry) { return entry != null && calls.get(callKey(entry.value)) == entry; }
    private boolean actionable(LiveCall entry) { return enabled && writable && current(entry) && !entry.value.optBoolean("history_only"); }

    private void updateTask(LiveCall entry, Object result, int revision) {
        if (!actionable(entry) || revision != entry.taskRequest || !(result instanceof JSONObject nextTask)) return;
        JSONObject previous = task(entry.value);
        long before = previous.optLong("updated_at"), after = nextTask.optLong("updated_at");
        if (!previous.optString("task_id").equals(nextTask.optString("task_id")) || !sameTurn(previous, nextTask)
                || (!running(previous) && (running(nextTask) || !previous.optString("status").equals(nextTask.optString("status"))))
                || (running(previous) == running(nextTask) && before > 0 && after > 0 && after < before)) return;
        JSONObject next = copy(entry.value);
        put(next, "task", nextTask);
        entry.value = next;
        entry.detailed = true;
        changed();
    }

    private void renderControls() {
        if (controls == null) return;
        String key = targeted() + "|" + targetServer + "|" + targetProject + "|" + conversation + "|" + busy + "|" + posting + "|" + running + "|" + writable + "|" + callsState();
        if (controlsKey.equals(key)) return;
        controlsKey = key; controls.removeAllViews();
        controls.setVisibility(!targeted() && calls.isEmpty() ? View.GONE : View.VISIBLE);
        controls.setPadding(ui.dp(12), ui.dp(8), ui.dp(12), 0);
        if (targeted()) {
            control("@" + targetServer.optString("name") + "/" + targetProject.optString("name"), "Remove remote target", () -> {
                targetServer = targetProject = null; conversation = ""; agents = new JSONArray(); clearConfig();
            });
            if (!conversation.isEmpty()) {
                android.widget.Button fresh = ui.button(ui.t("New remote conversation"), false, () -> { conversation = ""; configChoices = new JSONObject(); configDirectory = null; continuationChoices = null; ++configRequest; if (DSH.equals(selection.backend)) loadConfig(); changed(); });
                fresh.setEnabled(!busy && !posting && !running && writable); controls.addView(fresh);
            }
        }
        if (!calls.isEmpty()) controls.addView(ui.button(callsSummary(), false, this::showCalls));
    }

    private void control(String title, String removeLabel, Runnable clear) {
        LinearLayout row = ui.row();
        TextView label = ui.text(title, 12, ui.text);
        label.setSingleLine(true); label.setEllipsize(android.text.TextUtils.TruncateAt.END);
        row.addView(label, new LinearLayout.LayoutParams(0, -2, 1));
        NativeUi.IconButton remove = ui.icon("close", 14, ui.t(removeLabel), () -> {
            if (busy || posting || running || !writable) return;
            clear.run(); changed();
        });
        remove.setEnabled(!busy && !posting && !running && writable);
        row.addView(remove, new LinearLayout.LayoutParams(ui.dp(32), ui.dp(32))); controls.addView(row);
    }

    private void showCalls() {
        if (calls.isEmpty()) return;
        closeDialog(); dialog = new NativeDialog(ui, ui.t("Agent calls"), ui.t("Close"));
        renderCalls(); dialog.show();
    }

    private void renderCalls() {
        displayedState = callsState();
        dialog.body.removeAllViews();
        text(dialog.body, ui.t("Showing recent calls; older calls may be omitted."));
        for (CallGroup group : groups()) {
            JSONObject call = group.latest().value;
            android.widget.Button row = ui.button(group.title() + "\n" + group.subtitle(), false, () -> showTask(group.latest()));
            row.setGravity(android.view.Gravity.START | android.view.Gravity.CENTER_VERTICAL);
            ui.setButtonIcon(row, NativeAgentPresentation.icon(task(call).optString("agent")), 18, false);
            dialog.body.addView(row);
        }
    }

    private void showTask(LiveCall entry) {
        if (!current(entry)) return;
        closeDialog(); displayedCall = entry;
        CallGroup group = group(entry);
        dialog = new NativeDialog(ui, group.title(), ui.t("Close"));
        renderTask(entry); dialog.show();
    }

    private void renderTask(LiveCall entry) {
        JSONObject call = entry.value, task = task(call);
        displayedState = displayState(call) + callsState();
        if (taskResult == null) {
            taskRounds = ui.column(); taskResult = ui.column(); taskApproval = ui.column(); taskActions = ui.column();
            dialog.body.addView(taskRounds); dialog.body.addView(taskResult); dialog.body.addView(taskApproval); dialog.body.addView(taskActions);
        }
        CallGroup group = group(entry);
        String roundsKey = group.subtitle() + "|" + callKey(call);
        roundsKey += "|" + group.metadataComplete() + "|" + group.historyTruncated();
        for (LiveCall round : group.rounds) roundsKey += "|" + callKey(round.value) + "|" + round.value.optInt("round_number") + "|" + status(task(round.value));
        if (!roundsKey.equals(displayedRounds)) {
            displayedRounds = roundsKey; taskRounds.removeAllViews();
            TextView subtitle = ui.text(group.subtitle(), 12, ui.muted);
            ui.setButtonIcon(subtitle, NativeAgentPresentation.icon(task(group.latest().value).optString("agent")), 18, false);
            taskRounds.addView(subtitle);
            if (group.historyTruncated()) text(taskRounds, ui.t("Some rounds are not shown in this recent-call window."));
            if (!group.metadataComplete()) text(taskRounds, ui.t("Round numbers and title are based on visible calls only (older server or imported history)."));
            if (group.rounds.size() > 1 || group.historyTruncated()) {
                taskRounds.setContentDescription(ui.t("Delegation rounds"));
                for (int i = group.rounds.size() - 1; i >= 0; --i) {
                    LiveCall round = group.rounds.get(i);
                    String roundLabel = message(hasRoundMetadata(round.value) ? "Round {number}" : "Visible round {number}", "number",
                            hasRoundMetadata(round.value) ? round.value.optInt("round_number") : group.rounds.size() - i) + " · " + status(task(round.value));
                    android.widget.Button button = ui.button(roundLabel, false, () -> showTask(round));
                    button.setSelected(round == entry); taskRounds.addView(button);
                }
            }
        }
        boolean historyOnly = call.optBoolean("history_only");
        JSONObject resultState = copy(task);
        resultState.remove("pending_approval"); resultState.remove("updated_at");
        String resultKey = json("message", call.optString("message"), "task", resultState).toString();
        if (!resultKey.equals(displayedResult)) {
            displayedResult = resultKey;
            taskResult.removeAllViews();
            text(taskResult, task.optString("agent") + " · " + task.optString("model") + " · " + task.optString("reasoning_effort") + " · " + status(task));
            text(taskResult, call.optString("message"));
            if (historyOnly) text(taskResult, ui.t("Historical remote call. Open the original server to refresh or continue."));
            String result = task.optString(task.optString("status").equals("completed") ? "text" : "progress");
            if (!result.isEmpty()) taskResult.addView(NativeMarkdown.view(ui, result, false, host::open));
            text(taskResult, task.optString("error"));
            if (task.optBoolean("truncated")) text(taskResult, truncatedLabel(call));
        }
        JSONObject approval = historyOnly ? null : task.optJSONObject("pending_approval");
        String approvalKey = approval == null ? "" : approval.toString();
        if (!approvalKey.equals(displayedApproval)) {
            displayedApproval = approvalKey;
            taskApproval.removeAllViews();
            if (approval != null) approval(taskApproval, entry, approval);
        }
        taskActions.removeAllViews();
        if (!historyOnly && running(task)) taskActions.addView(ui.button(ui.t("Stop response"), false, () -> {
            if (!actionable(entry) || entry.changing || !running(task(entry.value))) return;
            entry.changing = true;
            int revision = ++entry.taskRequest;
            request("cancel", taskFields(entry.value), value -> {
                entry.changing = false;
                updateTask(entry, value, revision);
            }, error -> { entry.changing = false; if (actionable(entry)) host.error(error); });
        }));
        if (!historyOnly) {
            String child = task.optString("conversation_id");
            if (!isLocal(call) && !running(task)) {
                taskActions.addView(ui.button(ui.t("Continue conversation"), false, () -> resume(entry)));
            } else if (isLocal(call) && !child.isEmpty()) {
                taskActions.addView(ui.button(ui.t("Open child chat"), false, () -> {
                    if (actionable(entry)) { closeDialog(); host.openChat(child); }
                }));
            }
            taskActions.addView(ui.button(historyLabel(call), false, () -> history(entry, "")));
        }
        if (task.optString("status").equals("completed") && !task.optString("text").isEmpty()) {
            taskActions.addView(ui.button(ui.t("Use result as context"), false, () -> {
                if (!writable || busy || posting || running || !current(entry)) return;
                JSONObject context = json("remote_server", call.optString("server"), "remote_conversation", task.optString("conversation_id"),
                        "remote_task", task.optString("task_id"), "reference_output", task.optString("text"), "truncated", task.optBoolean("truncated"));
                String reference = context.toString();
                String next = draft().isEmpty() ? reference : draft() + "\n\n" + reference;
                if (next.getBytes(java.nio.charset.StandardCharsets.UTF_8).length > 131072) {
                    host.error(new IllegalArgumentException(ui.t("Message and remote result exceed the message limit."))); return;
                }
                targetServer = targetProject = null; conversation = ""; closeDialog(); draft(next); changed();
            }));
        }
    }

    private void approval(LinearLayout parent, LiveCall entry, JSONObject approval) {
        if (approval.optString("review_state").equals("parent")) {
            text(parent, ui.t("Main Agent is reviewing")); text(parent, approval.optString("review_reason"));
            if (canTakeOver(approval)) {
                android.widget.Button[] takeover = new android.widget.Button[1];
                takeover[0] = ui.button(ui.t("Take over review"), false, () -> {
                    JSONObject current = task(entry.value).optJSONObject("pending_approval");
                    if (!active || !actionable(entry) || entry.changing || current == null
                            || !approval.optString("id").equals(current.optString("id")) || !canTakeOver(current)) return;
                    JSONObject body = taskFields(entry.value);
                    put(body, "approval", json("id", current.optString("id"), "turn_id", task(entry.value).optString("turn_id"), "decision", "human", "allow", false));
                    entry.changing = true; takeover[0].setEnabled(false);
                    int revision = ++entry.taskRequest;
                    Consumer<Exception> failed = error -> {
                        entry.changing = false;
                        if (actionable(entry)) { host.error(error); takeover[0].setEnabled(writable); }
                    };
                    request("approve", body, value -> {
                        if (!actionable(entry) || revision != entry.taskRequest) { entry.changing = false; return; }
                        request("task", taskFields(entry.value), next -> {
                            entry.changing = false; updateTask(entry, next, revision);
                        }, failed);
                    }, failed);
                });
                takeover[0].setEnabled(writable); parent.addView(takeover[0]);
            }
            return;
        }
        text(parent, ui.t("Approval required")); text(parent, ui.t(approval.optString("title")));
        text(parent, approval.optString("reason")); text(parent, approval.optString("detail"));
        text(parent, ui.t(approval.optString("unavailable")));
        String url = approval.optString("url");
        if (!url.isEmpty()) parent.addView(ui.button(ui.t("Open authorization page"), false, () -> host.open(url)));
        NativeApprovalForm form = new NativeApprovalForm(ui, approval); form.setEnabled(writable); parent.addView(form);
        TextView detail = ui.text("", 11, ui.muted); parent.addView(detail);
        NativeApprovalActions[] actions = new NativeApprovalActions[1];
        actions[0] = new NativeApprovalActions(ui, approval, detail, choice -> {
            if (!active || !actionable(entry) || entry.changing) return;
            JSONObject call = entry.value;
            JSONObject current = task(call).optJSONObject("pending_approval");
            if (current == null || !approval.optString("id").equals(current.optString("id"))) return;
            try {
                boolean allow = NativeApprovalActions.contentRequired(choice);
                JSONObject body = taskFields(call);
                put(body, "approval", json("id", approval.optString("id"), "turn_id", task(call).optString("turn_id"),
                        "allow", allow, "decision", choice.optString("id"), "content", allow ? form.content() : null, "feedback", form.feedback()));
                actions[0].setEnabled(false); form.setEnabled(false);
                entry.changing = true;
                int revision = ++entry.taskRequest;
                request("approve", body, value -> {
                    if (!actionable(entry) || revision != entry.taskRequest) { entry.changing = false; return; }
                    request("task", taskFields(call), next -> {
                        entry.changing = false;
                        updateTask(entry, next, revision);
                    }, error -> {
                        entry.changing = false;
                        if (!actionable(entry)) return;
                        host.error(error); actions[0].setEnabled(writable); form.setEnabled(writable);
                    });
                }, error -> {
                    entry.changing = false;
                    if (!actionable(entry)) return;
                    host.error(error); actions[0].setEnabled(writable); form.setEnabled(writable);
                });
            } catch (IllegalArgumentException error) { host.error(error); }
        });
        actions[0].setEnabled(writable); parent.addView(actions[0]);
    }

    static boolean canTakeOver(JSONObject approval) {
        if (!approval.optString("review_state").equals("parent") || !approval.optString("unavailable").isEmpty()) return false;
        JSONArray decisions = approval.optJSONArray("decisions");
        if (decisions == null) return true;
        for (int i = 0; i < decisions.length(); ++i) {
            String kind = at(decisions, i).optString("kind");
            if (kind.equals("approve") || kind.equals("submit")) return true;
        }
        return false;
    }

    private void resume(LiveCall entry) {
        if (!actionable(entry)) return;
        JSONObject call = entry.value;
        NativeDialog source = dialog;
        String server = call.optString("server"); JSONObject task = task(call);
        if (isLocal(call)) return;
        request("projects", json("server", server), value -> {
            if (!actionable(entry) || dialog != source || !source.isShowing()) return;
            JSONObject project = find((JSONArray) value, task.optString("project_id"));
            if (project == null) { host.error(new IllegalArgumentException(ui.t("No authorized remote projects."))); return; }
            if (!project.optBoolean("can_create")) { host.error(new IllegalArgumentException(ui.t("Read-only"))); return; }
            JSONObject target = find(servers, server);
            chooseTarget(target == null ? json("id", server, "name", server) : target, project, task.optString("conversation_id"),
                    new NativeModelSelection(task.optString("agent"), task.optString("model"), task.optString("reasoning_effort")));
            if (DSH.equals(task.optString("agent")) && task.optJSONObject("config_options") != null)
                continuationChoices = explicitChoices(task.optJSONObject("config_options"));
            closeDialog(); composer.input.requestFocus();
        });
    }

    private void history(LiveCall entry, String before) {
        if (!actionable(entry)) return;
        JSONObject call = entry.value;
        NativeDialog source = dialog;
        request("history", json("server", call.optString("server"), "conversation_id", task(call).optString("conversation_id"), "before", before), value -> {
            if (!actionable(entry) || dialog != source || !source.isShowing()) return;
            JSONObject page = (JSONObject) value;
            closeDialog(); displayedCall = entry; displayingHistory = true;
            dialog = new NativeDialog(ui, historyLabel(call), ui.t("Close"));
            JSONArray turns = page.optJSONArray("turns");
            if (turns != null) for (int i = 0; i < turns.length(); i++) {
                JSONObject turn = at(turns, i);
                JSONArray messages = turn.optJSONArray("messages");
                if (messages != null) for (int j = 0; j < messages.length(); j++) {
                    JSONObject message = at(messages, j); text(dialog.body, message.optString("role"));
                    dialog.body.addView(NativeMarkdown.view(ui, message.optString("text"), message.optString("role").equals("user"), host::open));
                }
                if (turn.optBoolean("truncated")) text(dialog.body, truncatedLabel(call));
            }
            if (!page.optString("next").isEmpty()) dialog.body.addView(ui.button(ui.t("Load older messages"), false, () -> history(entry, page.optString("next"))));
            dialog.show();
        });
    }

    private final class CallGroup {
        final String key;
        final List<LiveCall> rounds = new ArrayList<>();
        CallGroup(String key) { this.key = key; }
        LiveCall latest() { return rounds.get(0); }
        boolean metadataComplete() { return rounds.stream().allMatch(round -> hasRoundMetadata(round.value)); }
        int totalRounds() { return metadataComplete() ? rounds.stream().mapToInt(round -> round.value.optInt("total_rounds")).max().orElse(rounds.size()) : rounds.size(); }
        boolean historyTruncated() {
            return rounds.stream().anyMatch(round -> round.value.optBoolean("history_truncated")) || totalRounds() > rounds.size();
        }
        String title() {
            for (LiveCall round : rounds) if (hasRoundMetadata(round.value) && round.value.has("group_title")) {
                String title = shortTitle(round.value.optString("group_title"));
                return title.isEmpty() ? ui.t("Agent calls") : title;
            }
            for (int i = rounds.size() - 1; i >= 0; --i) {
                String title = shortTitle(rounds.get(i).value.optString("title"));
                if (!title.isEmpty()) return title;
            }
            for (int i = rounds.size() - 1; i >= 0; --i) {
                String message = shortTitle(rounds.get(i).value.optString("message"));
                if (!message.isEmpty()) return message;
            }
            return ui.t("Agent calls");
        }
        String subtitle() {
            return label(latest().value) + " · " + status(task(latest().value)) + " · " +
                    message(metadataComplete() ? "{count} rounds" : "{count} visible rounds", "count", totalRounds());
        }
    }
    private List<CallGroup> groups() {
        Map<String, CallGroup> groups = new LinkedHashMap<>();
        for (LiveCall entry : calls.values()) {
            String key = conversationKey(entry.value);
            CallGroup group = groups.get(key);
            if (group == null) { group = new CallGroup(key); groups.put(key, group); }
            group.rounds.add(entry);
        }
        for (CallGroup group : groups.values()) group.rounds.sort((a, b) -> group.metadataComplete()
                ? Integer.compare(b.value.optInt("round_number"), a.value.optInt("round_number"))
                : Long.compare(task(b.value).optLong("updated_at"), task(a.value).optLong("updated_at")));
        return new ArrayList<>(groups.values());
    }
    private CallGroup group(LiveCall entry) {
        for (CallGroup group : groups()) if (group.key.equals(conversationKey(entry.value))) return group;
        throw new IllegalArgumentException("Missing delegation conversation");
    }
    private String callsSummary() {
        List<CallGroup> groups = groups();
        StringBuilder label = new StringBuilder(ui.t("Agent calls"))
                .append(" · ").append(message("{count} conversations", "count", groups.size()))
                .append(" · ").append(message("{count} executions", "count", calls.size()));
        for (String state : new String[] {"awaiting_approval", "running", "failed", "stopped", "interrupted", "completed"}) {
            int count = 0;
            for (CallGroup group : groups) {
                String latest = task(group.latest().value).optString("status");
                if (!List.of("awaiting_approval", "running", "failed", "stopped", "interrupted", "completed").contains(latest)) latest = "interrupted";
                if (state.equals(latest)) ++count;
            }
            if (count > 0) label.append(" · ").append(status(json("status", state))).append(" ").append(count);
        }
        return label.toString();
    }
    private static boolean hasRoundMetadata(JSONObject call) {
        int number = call.optInt("round_number"), total = call.optInt("total_rounds");
        return number > 0 && total >= number && call.optDouble("round_number") == number && call.optDouble("total_rounds") == total;
    }
    private String message(String key, String argument, int value) {
        return ui.t(key).replace("{" + argument + "}", Integer.toString(value));
    }
    static String shortTitle(String text) {
        String line = text.trim().split("[\\r\\n]", 2)[0];
        Matcher sentence = TITLE_SENTENCE.matcher(line);
        String first = (sentence.find() ? sentence.group() : line).replaceAll("[\\s\\p{Z}\\u0085]+", " ").trim();
        return first.codePointCount(0, first.length()) > 80 ? first.substring(0, first.offsetByCodePoints(0, 79)) + "…" : first;
    }
    private static String conversationKey(JSONObject call) {
        String conversation = task(call).optString("conversation_id");
        return new JSONArray().put(call.optString("server")).put(conversation.isEmpty() ? JSONObject.NULL : conversation)
                .put(conversation.isEmpty() ? task(call).optString("task_id") : JSONObject.NULL).toString();
    }

    private String label(JSONObject call) {
        JSONObject task = task(call);
        String project = task.optString("project_name", task.optString("project_id"));
        if (isLocal(call)) return project.isEmpty() ? ui.t("Local") : ui.t("Local") + " / " + project;
        JSONObject server = find(servers, call.optString("server"));
        return "@" + (server == null ? call.optString("server_name", call.optString("server")) : server.optString("name")) + "/" + project;
    }
    private String historyLabel(JSONObject call) {
        return isLocal(call) ? ui.t("Conversation history") : ui.t("Remote history");
    }
    private String truncatedLabel(JSONObject call) {
        return isLocal(call) ? ui.t("Output truncated. Read conversation history for details.") : ui.t("Output truncated. Read remote history for details.");
    }
    private String status(JSONObject task) {
        switch (task.optString("status")) {
            case "running": return ui.t("Running");
            case "completed": return ui.t("Completed");
            case "awaiting_approval": return ui.t("Approval required");
            case "stopped": return ui.t("Stopped");
            case "failed": return ui.t("Failed");
            case "interrupted": return ui.t("Interrupted");
            default: return task.optString("status");
        }
    }
    private void text(LinearLayout parent, String value) {
        if (value == null || value.isEmpty()) return;
        TextView text = ui.text(value, 12, ui.text); text.setTextIsSelectable(true);
        text.setPadding(0, ui.dp(6), 0, ui.dp(6)); parent.addView(text);
    }
    private void changed() {
        bindConfigMenus();
        renderControls();
        if (composer != null) composer.commands.refresh();
        if (dialog != null && dialog.isShowing()) {
            if (calls.isEmpty()) closeDialog();
            else if (displayedCall == null && !displayedState.equals(callsState())) renderCalls();
            else if (displayedCall != null && !current(displayedCall)) showCalls();
            else if (displayedCall != null && !displayingHistory && !displayedState.equals(displayState(displayedCall.value) + callsState())) renderTask(displayedCall);
        }
        host.changed();
    }
    private void closeDialog() {
        if (dialog != null) dialog.dismiss();
        dialog = null; displayedCall = null; displayingHistory = false;
        taskRounds = taskResult = taskApproval = taskActions = null;
        displayedState = displayedResult = displayedApproval = displayedRounds = "";
    }
    private void request(String operation, JSONObject fields, Consumer<Object> done) { request(operation, fields, done, host::error); }
    private void request(String operation, JSONObject fields, Consumer<Object> done, Consumer<Exception> failed) {
        put(fields, "operation", operation); put(fields, "origin_chat", chat);
        int source = epoch;
        host.request(fields, result -> { if (source == epoch) done.accept(result); }, error -> { if (source == epoch) failed.accept(error); });
    }
    private static boolean running(JSONObject task) { return task.optString("status").equals("running") || task.optString("status").equals("awaiting_approval"); }
    private static boolean sameTurn(JSONObject before, JSONObject after) {
        String priorTurn = before.optString("turn_id"), nextTurn = after.optString("turn_id");
        return before.optString("conversation_id").equals(after.optString("conversation_id"))
                && !(before.optString("status").equals("failed") && priorTurn.isEmpty() && !nextTurn.isEmpty())
                && (priorTurn.isEmpty() || nextTurn.isEmpty() || priorTurn.equals(nextTurn));
    }
    private String callsState() {
        JSONArray state = new JSONArray();
        for (LiveCall entry : calls.values()) state.put(new JSONArray()
                .put(callKey(entry.value)).put(conversationKey(entry.value)).put(entry.value.optString("title")).put(entry.value.optString("message"))
                .put(label(entry.value)).put(status(task(entry.value))).put(task(entry.value).optLong("updated_at"))
                .put(entry.value.optBoolean("history_only")));
        return state.toString();
    }
    private static String displayState(JSONObject call) {
        JSONObject state = copy(task(call));
        state.remove("updated_at");
        return json("message", call.optString("message"), "task", state).toString();
    }
    private static JSONObject copy(JSONObject source) {
        try { return new JSONObject(source.toString()); }
        catch (org.json.JSONException error) { throw new IllegalArgumentException(error); }
    }
    private static boolean isLocal(JSONObject call) { return LOCAL_DESTINATION.equals(call.optString("server")); }
    private static String callKey(JSONObject call) { return call.optString("server") + "\n" + task(call).optString("task_id"); }
    private static JSONObject task(JSONObject call) { JSONObject value = call.optJSONObject("task"); return value == null ? new JSONObject() : value; }
    private static JSONObject taskFields(JSONObject call) { return json("server", call.optString("server"), "task_id", task(call).optString("task_id")); }
    private static NativeSlashCommand option(String name, String title, String detail, String icon, boolean enabled, boolean next) {
        return new NativeSlashCommand(name, title, detail, icon, enabled, next);
    }
    private static String summary(JSONObject item) { JSONObject summary = item.optJSONObject("summary"); return summary == null ? "" : summary.optString("text"); }
    private static JSONObject at(JSONArray values, int index) { JSONObject value = values.optJSONObject(index); return value == null ? new JSONObject() : value; }
    private static JSONObject find(JSONArray values, String id) { for (int i = 0; i < values.length(); i++) if (at(values, i).optString("id").equals(id)) return at(values, i); return null; }
    static JSONObject json(Object... pairs) {
        JSONObject value = new JSONObject();
        for (int i = 0; i + 1 < pairs.length; i += 2) put(value, (String) pairs[i], pairs[i + 1]);
        return value;
    }
    private static void put(JSONObject value, String key, Object data) {
        try { value.put(key, data); } catch (org.json.JSONException error) { throw new IllegalArgumentException(error); }
    }
}
