package com.cloudgeek.spool.android;

import android.net.Uri;
import android.os.Handler;
import java.io.IOException;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.Executor;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONObject;
import spoolnet.Client;

/** Owns ACP configuration catalog fetching, in-flight save fencing, and scoped local drafts. */
final class NativeAcpConfigController {
    record Group(int authEpoch, String server, String userID, String projectID, String chatID, String backend) {}
    record Context(Group group, String agentVersion, String profileID, String configRevision,
            String projectPath, String directoryRevision, String chatCwd, String worktreePath,
            String workspacePath, String historySourceID) {}
    record ReadScope(String permissionScope, Context context) {}
    record DraftScope(Context context, String catalogScope) {
        Group group() { return context.group(); }
    }

    /** Single-map scoped draft storage: each entry keeps its values and permission IDs together. */
    static final class DraftChoices {
        private static final class Entry {
            final JSONObject choices;
            final Set<String> permissionIDs;
            Entry(JSONObject choices, Set<String> permissionIDs) {
                this.choices = choices; this.permissionIDs = permissionIDs;
            }
        }
        private final Map<DraftScope, Entry> entries = new LinkedHashMap<>();

        boolean isEmpty() { return entries.isEmpty(); }
        void clear() { entries.clear(); }

        JSONObject get(DraftScope scope) {
            Entry entry = entries.get(scope);
            return entry == null ? new JSONObject() : entry.choices;
        }

        Set<String> ids(DraftScope scope, NativeAcpConfig.Partition partition) {
            Set<String> ids = new LinkedHashSet<>();
            Entry entry = entries.get(scope);
            if (entry != null) entry.choices.keys().forEachRemaining(id -> {
                if (entry.permissionIDs.contains(id) == (partition == NativeAcpConfig.Partition.PERMISSION)) ids.add(id);
            });
            return ids;
        }

        boolean hasStale(Group group, DraftScope current, NativeAcpConfig.Partition partition) {
            for (Map.Entry<DraftScope, Entry> item : entries.entrySet()) {
                if (!item.getKey().group().equals(group) || item.getKey().equals(current)) continue;
                if (partition == null) return true;
                Entry entry = item.getValue();
                java.util.Iterator<String> ids = entry.choices.keys();
                while (ids.hasNext()) {
                    if (entry.permissionIDs.contains(ids.next()) == (partition == NativeAcpConfig.Partition.PERMISSION)) return true;
                }
            }
            return false;
        }

        void save(DraftScope scope, JSONObject settings, String backend, JSONObject state, JSONObject directory) {
            if (settings.length() == 0) { entries.remove(scope); return; }
            Entry previous = entries.get(scope);
            Set<String> permissions = previous == null ? new LinkedHashSet<>() : new LinkedHashSet<>(previous.permissionIDs);
            JSONArray options = NativeAcpConfig.allOptions(state, directory);
            for (int i = 0; i < options.length(); i++) {
                JSONObject option = options.optJSONObject(i);
                if (option == null) continue;
                String id = option.optString("id");
                if (NativeAcpConfig.partition(backend, option) == NativeAcpConfig.Partition.PERMISSION) permissions.add(id);
                else permissions.remove(id);
            }
            permissions.removeIf(id -> !settings.has(id));
            entries.put(scope, new Entry(NativeChatState.copy(settings), permissions));
            while (entries.size() > 8) entries.remove(entries.keySet().iterator().next());
        }

        void clearMatching(Group group, DraftScope current, NativeAcpConfig.Partition partition, boolean staleOnly) {
            for (DraftScope key : new ArrayList<>(entries.keySet())) {
                if (!key.group().equals(group) || staleOnly && key.equals(current)) continue;
                Entry entry = entries.get(key);
                List<String> ids = new ArrayList<>(); entry.choices.keys().forEachRemaining(ids::add);
                for (String id : ids) {
                    if (partition == null || entry.permissionIDs.contains(id) == (partition == NativeAcpConfig.Partition.PERMISSION)) {
                        entry.choices.remove(id); entry.permissionIDs.remove(id);
                    }
                }
                if (entry.choices.length() == 0) entries.remove(key);
            }
        }

        void clearSubmitted(DraftScope scope, JSONObject submitted) {
            Entry entry = entries.get(scope);
            if (entry == null) return;
            submitted.keys().forEachRemaining(id -> {
                if (submitted.opt(id).equals(entry.choices.opt(id))) { entry.choices.remove(id); entry.permissionIDs.remove(id); }
            });
            if (entry.choices.length() == 0) entries.remove(scope);
        }

        void adopt(DraftScope oldScope, DraftScope newScope, JSONObject choices) {
            Entry old = entries.remove(oldScope);
            Set<String> permissions = old == null ? new LinkedHashSet<>() : new LinkedHashSet<>(old.permissionIDs);
            entries.put(newScope, new Entry(NativeChatState.copy(choices), permissions));
        }
    }

    interface Host {
        Handler main();
        Executor io();
        Client client();
        String csrf();
        String locale();
        String t(String key);
        String backend();
        String projectID();
        String chatID();
        default String directoryChatID() { return chatID(); }
        boolean hasUser();
        boolean canReadDirectory();
        boolean canConfigureBase();
        ReadScope readScope();
        JSONObject currentState();
        DraftChoices draft();
        void touchDraft();
        Object decodeResponse(String raw) throws Exception;
        void api(String path, JSONObject body, Consumer<Object> ok, Consumer<Exception> failed);
        void acceptState(String chatID, int selectionEpoch, int authEpoch, Object state);
        int selectionEpoch();
        int authEpoch();
        void updateComposer();
        void bindMenus();
        void expire();
    }

    private final class ActiveSave {
        final ReadScope scope = host.readScope();
        final Client owner = host.client();
        private String catalogScope = catalogScope();
        boolean current() {
            if (owner != host.client() || !scope.equals(host.readScope())) return false;
            String known = catalogScope();
            if (!catalogScope.isEmpty() && !known.isEmpty() && !catalogScope.equals(known)) return false;
            // 首次目录只补充来源信息，不改变已发出请求的执行作用域。
            if (catalogScope.isEmpty()) catalogScope = known;
            return true;
        }
    }

    private final Host host;
    JSONObject directory;
    ReadScope directoryScope;
    String directoryError = "";
    boolean directoryLoading;
    ActiveSave save;
    private spoolnet.ReadRequest directoryRead;
    private Runnable directoryTimeout;
    private int directoryRequest;
    private Client directoryOwner;
    private boolean directoryNeedsRefresh;

    NativeAcpConfigController(Host host) { this.host = host; }

    String catalogScope() {
        return directory != null && host.readScope().equals(directoryScope) ? directory.optString("scope") : "";
    }

    DraftScope draftScope() {
        // 服务端指纹不参与读取键，接收目录响应不能再次触发读取。
        return new DraftScope(host.readScope().context(), catalogScope());
    }

    boolean saving() {
        if (save != null && !save.current()) save = null;
        return save != null;
    }

    void clearSave() { save = null; }

    boolean canConfigure() { return host.canConfigureBase() && !saving(); }

    JSONObject choices() {
        if (!NativeAgentPresentation.isACP(host.backend()) || !host.hasUser() || host.projectID().isEmpty()) return new JSONObject();
        return host.draft().get(draftScope());
    }

    JSONObject missingChoices(NativeAcpConfig.Partition partition) {
        JSONObject missing = new JSONObject(), choices = choices();
        JSONArray options = NativeAcpConfig.allOptions(host.currentState(), directory);
        for (String id : host.draft().ids(draftScope(), partition)) {
            boolean found = false;
            for (int i = 0; i < options.length(); i++) {
                JSONObject option = options.optJSONObject(i);
                if (option != null && id.equals(option.optString("id"))) { found = true; break; }
            }
            if (!found) NativeChatState.put(missing, id, choices.opt(id));
        }
        return missing;
    }

    boolean invalidDraft() {
        return NativeAgentPresentation.isACP(host.backend())
                && !NativeAcpConfig.invalidChoices(host.currentState(), directory, choices()).isEmpty();
    }

    boolean stale() { return stale(null); }

    boolean stale(NativeAcpConfig.Partition partition) {
        if (!NativeAgentPresentation.isACP(host.backend())) return false;
        DraftScope scope = draftScope();
        return host.draft().hasStale(scope.group(), scope, partition);
    }

    void saveDraft(JSONObject settings) {
        host.draft().save(draftScope(), settings, host.backend(), host.currentState(), directory);
        host.touchDraft();
    }

    /** 先导入只读预览目录再保存选择，避免首次目录作用域到达后把草稿标为失效。 */
    boolean importPreview(ReadScope target, JSONObject catalog, JSONObject settings) {
        if (!target.equals(host.readScope()) || !canConfigure() || catalog == null
                || !NativeAcpConfig.editable(host.currentState(), catalog)) return false;
        cancelDirectory();
        directory = NativeChatState.copy(catalog); directoryScope = target; directoryOwner = host.client();
        directoryNeedsRefresh = false; directoryError = "";
        clearDrafts(NativeAcpConfig.Partition.MODEL, true);
        saveDraft(settings);
        return true;
    }

    void clearDrafts(NativeAcpConfig.Partition partition, boolean staleOnly) {
        DraftScope scope = draftScope();
        host.draft().clearMatching(scope.group(), scope, partition, staleOnly);
        host.touchDraft();
    }

    void clearSubmitted(DraftChoices draft, DraftScope scope, JSONObject submitted) {
        draft.clearSubmitted(scope, submitted);
        host.touchDraft();
    }

    void cancelDirectory() {
        ++directoryRequest;
        if (directoryRead != null) directoryRead.cancel();
        directoryRead = null;
        if (directoryTimeout != null) host.main().removeCallbacks(directoryTimeout);
        directoryTimeout = null; directoryLoading = false;
    }

    void suspendDirectory() {
        directoryNeedsRefresh = true;
        cancelDirectory();
    }

    void ensureDirectory() {
        ReadScope scope = host.readScope();
        if (!scope.equals(directoryScope) || directoryOwner != null && directoryOwner != host.client()) {
            cancelDirectory(); directory = null; directoryError = ""; directoryScope = null;
        }
        if (!host.canReadDirectory()) { cancelDirectory(); directory = null; directoryError = ""; directoryScope = null; return; }
        if (directoryScope == null || directoryNeedsRefresh) loadDirectory();
    }

    void loadDirectory() {
        if (!host.canReadDirectory()) return;
        cancelDirectory();
        final ReadScope scope = host.readScope();
        directoryScope = scope; directoryOwner = host.client(); directoryNeedsRefresh = false;
        directoryLoading = true; directoryError = "";
        final int request = directoryRequest;
        final Client captured = host.client();
        String chatID = host.directoryChatID();
        String path = "/api/agents/config?project_id=" + Uri.encode(host.projectID()) + "&backend=" + Uri.encode(host.backend())
                + (chatID.isEmpty() ? "" : "&chat_id=" + Uri.encode(chatID));
        final spoolnet.ReadRequest read = captured.newRead(path, host.csrf(), host.locale());
        directoryRead = read;
        directoryTimeout = () -> {
            if (read == directoryRead && request == directoryRequest && scope.equals(host.readScope())
                    && host.client() == captured && host.canReadDirectory()) {
                cancelDirectory(); directoryError = host.t("Could not load agent settings"); host.updateComposer();
            }
        };
        host.main().postDelayed(directoryTimeout, 25000);
        host.io().execute(() -> {
            try {
                JSONObject value = NativeAcpConfig.validateDirectoryResponse(host.decodeResponse(read.run()));
                if (chatID.isEmpty() && "confirmed".equals(value.optString("source")))
                    throw new IOException("Invalid agent configuration catalog identity");
                host.main().post(() -> {
                    if (read != directoryRead || request != directoryRequest || !scope.equals(host.readScope())
                            || host.client() != captured || !host.canReadDirectory()) return;
                    cancelDirectory(); directory = value; host.updateComposer();
                });
            } catch (Exception error) {
                host.main().post(() -> {
                    if (read != directoryRead || request != directoryRequest || !scope.equals(host.readScope())
                            || host.client() != captured || !host.canReadDirectory()) return;
                    cancelDirectory();
                    if (error instanceof MainActivity.ApiFailure && ((MainActivity.ApiFailure) error).status == 401) { host.expire(); return; }
                    directoryError = error.getMessage() == null ? error.toString() : error.getMessage(); host.updateComposer();
                });
            }
        });
        host.bindMenus();
    }

    void prepare(Consumer<Exception> done) {
        if (!canConfigure() || host.chatID().isEmpty()) { done.accept(new IOException(host.t("Chat session changed. Try again."))); return; }
        final ActiveSave active = new ActiveSave();
        save = active; host.updateComposer();
        updateState("/agent", new JSONObject(), active, error -> {
            boolean current = save == active && active.current();
            if (save == active) save = null;
            host.updateComposer();
            done.accept(error == null && !current ? new IOException(host.t("Chat session changed. Try again.")) : error);
        });
    }

    void clearSettings(Consumer<Exception> done) {
        if (!canConfigure() || host.chatID().isEmpty()) { done.accept(new IOException(host.t("Chat session changed. Try again."))); return; }
        final ActiveSave active = new ActiveSave();
        save = active; host.updateComposer();
        JSONObject body = NativeChatState.put(new JSONObject(), "config_options", new JSONObject());
        updateState("/agent/config", body, active, error -> {
            boolean current = save == active && active.current();
            if (save == active) save = null;
            if (error == null && current) clearDrafts(null, false);
            host.updateComposer();
            done.accept(error == null && !current ? new IOException(host.t("Chat session changed. Try again.")) : error);
        });
    }

    void configure(JSONObject settings, NativeAcpConfig.Partition partition, Consumer<Exception> done) {
        JSONObject state = host.currentState();
        if (!canConfigure() || !NativeAcpConfig.editable(state, directory)) {
            done.accept(new IOException(host.t("Chat session changed. Try again."))); return;
        }
        boolean confirmed = NativeAcpConfig.confirmed(state) || directory != null && "confirmed".equals(directory.optString("source"));
        if (host.chatID().isEmpty() || !confirmed || state == null || !state.optBoolean("connected")) {
            clearDrafts(partition, true); saveDraft(settings); host.updateComposer(); done.accept(null); return;
        }
        final ActiveSave active = new ActiveSave();
        save = active; host.updateComposer();
        JSONObject body = NativeChatState.put(new JSONObject(), "config_options", settings);
        updateState("/agent/config", body, active, error -> {
            boolean current = save == active && active.current();
            if (save == active) save = null;
            if (error == null && current) {
                clearDrafts(partition, true);
                clearSubmitted(host.draft(), draftScope(), settings);
            }
            host.updateComposer();
            done.accept(error == null && !current ? new IOException(host.t("Chat session changed. Try again.")) : error);
        });
    }

    private void updateState(String path, JSONObject body, ActiveSave active, Consumer<Exception> done) {
        final String id = host.chatID();
        final int selected = host.selectionEpoch(), session = host.authEpoch();
        host.api("/chats/" + Uri.encode(id) + path, body, value -> {
            if (session != host.authEpoch() || selected != host.selectionEpoch() || active != save
                    || !active.current() || !id.equals(host.chatID())) {
                done.accept(new IOException(host.t("Chat session changed. Try again."))); return;
            }
            host.acceptState(id, selected, session, value);
            done.accept(null);
        }, done);
    }
}
