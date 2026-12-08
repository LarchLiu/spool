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
    private int epoch, projectRequest, agentRequest, serverRequest;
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
    private LinearLayout taskResult, taskApproval, taskActions;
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
            closeDialog(); calls.clear(); pollingTasks.clear(); retry = null;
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
            targetServer = targetProject = null; conversation = ""; agents = new JSONArray();
        }
        renderControls();
        if (active && enabled && !chat.isEmpty() && writable) schedule();
        else { main.removeCallbacks(poll); scheduled = false; }
    }

    void reset() {
        modelSelectionMemory.clear();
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
        if (!targeted() || busy || !writable || running) return false;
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
        menu.content.addView(new NativeAgentModelMenu(ui, available, selection, "", true, modelSelectionMemory, value -> { selection = value; changed(); }),
                new LinearLayout.LayoutParams(-1, -2));
        menu.show(composer.model, true);
    }

    void send(String message, boolean attachments, Consumer<Boolean> done) {
        if (!ready() || posting || running) return;
        if (attachments) { host.error(new IllegalArgumentException(ui.t("Remote calls currently accept text only"))); return; }
        JSONObject fields = json("server", targetServer.optString("id"), "project", targetProject.optString("id"),
                "agent", selection.backend, "model", selection.model, "reasoning_effort", selection.effort,
                "conversation_id", conversation, "message", message);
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
                JSONObject task = (JSONObject) value;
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
                busy = false; done.accept(true); changed(); schedule();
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
                targetServer = targetProject = null; conversation = ""; agents = new JSONArray();
            });
            if (!conversation.isEmpty()) {
                android.widget.Button fresh = ui.button(ui.t("New remote conversation"), false, () -> { conversation = ""; changed(); });
                fresh.setEnabled(!busy && !posting && !running && writable); controls.addView(fresh);
            }
        }
        if (!calls.isEmpty()) {
            JSONObject latest = task(calls.values().iterator().next().value);
            controls.addView(ui.button(ui.t("Agent calls") + " · " + calls.size() + " · " + status(latest), false, this::showCalls));
        }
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
        for (LiveCall entry : calls.values()) {
            JSONObject call = entry.value;
            dialog.body.addView(ui.button(label(call) + " · " + status(task(call)), false, () -> showTask(entry)));
        }
    }

    private void showTask(LiveCall entry) {
        if (!current(entry)) return;
        closeDialog(); displayedCall = entry;
        dialog = new NativeDialog(ui, label(entry.value), ui.t("Close"));
        renderTask(entry); dialog.show();
    }

    private void renderTask(LiveCall entry) {
        JSONObject call = entry.value, task = task(call);
        displayedState = displayState(call);
        if (taskResult == null) {
            taskResult = ui.column(); taskApproval = ui.column(); taskActions = ui.column();
            dialog.body.addView(taskResult); dialog.body.addView(taskApproval); dialog.body.addView(taskActions);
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
        String approvalKey = approval == null ? "" : approval.optString("id");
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
        renderControls();
        if (composer != null) composer.commands.refresh();
        if (dialog != null && dialog.isShowing()) {
            if (calls.isEmpty()) closeDialog();
            else if (displayedCall == null && !displayedState.equals(callsState())) renderCalls();
            else if (displayedCall != null && !current(displayedCall)) showCalls();
            else if (displayedCall != null && !displayingHistory && !displayedState.equals(displayState(displayedCall.value))) renderTask(displayedCall);
        }
        host.changed();
    }
    private void closeDialog() {
        if (dialog != null) dialog.dismiss();
        dialog = null; displayedCall = null; displayingHistory = false;
        taskResult = taskApproval = taskActions = null;
        displayedState = displayedResult = displayedApproval = "";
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
                .put(callKey(entry.value)).put(label(entry.value)).put(status(task(entry.value)))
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
