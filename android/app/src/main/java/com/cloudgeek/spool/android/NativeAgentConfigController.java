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

/** Owns agent configuration catalog fetching, in-flight save fencing, and scoped local drafts. */
final class NativeAgentConfigController {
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
            boolean adopting;
            String adoptionScope = "";
            Entry(JSONObject choices, Set<String> permissionIDs) {
                this.choices = choices; this.permissionIDs = permissionIDs;
            }
        }
        private final Map<DraftScope, Entry> entries = new LinkedHashMap<>();
        private long nextEdit;
        private final Map<Context, Long> edits = new LinkedHashMap<>();

        long edits(DraftScope scope) { return edits.getOrDefault(scope.context(), 0L); }

        private void edited(Context context) {
            edits.put(context, ++nextEdit);
            while (edits.size() > 8) edits.remove(edits.keySet().iterator().next());
        }

        /** 目录未知时保留当前 Context 的已知指纹；采用中的元信息补全也不能跨 Group。 */
        DraftScope retainedScope(DraftScope scope) {
            if (!scope.catalogScope().isEmpty() || entries.containsKey(scope)) return scope;
            DraftScope retained = scope;
            for (Map.Entry<DraftScope, Entry> item : entries.entrySet()) {
                DraftScope key = item.getKey();
                if (key.context().equals(scope.context()) || item.getValue().adopting && adoptionMatches(key.context(), scope.context())) retained = key;
            }
            return retained;
        }

        static boolean adoptionMatches(Context old, Context current) {
            if (!old.group().equals(current.group())) return false;
            String[] before = {old.agentVersion(), old.profileID(), old.configRevision(), old.projectPath(), old.directoryRevision(), old.chatCwd(), old.worktreePath(), old.workspacePath(), old.historySourceID()};
            String[] after = {current.agentVersion(), current.profileID(), current.configRevision(), current.projectPath(), current.directoryRevision(), current.chatCwd(), current.worktreePath(), current.workspacePath(), current.historySourceID()};
            for (int i = 0; i < before.length; i++) if (!before[i].isEmpty() && !after[i].isEmpty() && !before[i].equals(after[i])) return false;
            return true;
        }

        /** 仅归一化本地草稿，不重置 provider 状态，也不覆盖较新的明确选择。 */
        boolean reconcile(DraftScope scope, String backend, JSONObject state, JSONObject directory, boolean schemaKnown) {
            boolean changed = false;
            for (DraftScope key : new ArrayList<>(entries.keySet())) {
                if (!key.group().equals(scope.group()) || key.equals(scope)) continue;
                Entry previous = entries.get(key);
                boolean adopting = previous.adopting && adoptionMatches(key.context(), scope.context());
                String before = adopting ? previous.adoptionScope : key.catalogScope();
                if (!before.isEmpty() && !scope.catalogScope().isEmpty() && !before.equals(scope.catalogScope())) {
                    entries.remove(key); changed = true; continue;
                }
                if (adopting && !schemaKnown) continue;
                if (!adopting && !key.context().equals(scope.context())) {
                    entries.remove(key); changed = true;
                } else if (adopting || !scope.catalogScope().isEmpty() && key.catalogScope().isEmpty()) {
                    DraftScope target = scope.catalogScope().isEmpty() ? new DraftScope(scope.context(), key.catalogScope()) : scope;
                    Entry old = entries.remove(key), current = entries.get(target);
                    JSONObject merged = NativeChatState.copy(old.choices);
                    Set<String> permissions = new LinkedHashSet<>(old.permissionIDs);
                    if (current != null) {
                        current.choices.keys().forEachRemaining(id -> NativeChatState.put(merged, id, current.choices.opt(id)));
                        current.choices.keys().forEachRemaining(permissions::remove);
                        permissions.addAll(current.permissionIDs);
                    }
                    entries.put(target, new Entry(merged, permissions)); changed = true;
                }
            }
            DraftScope valueScope = retainedScope(scope);
            Entry entry = entries.get(valueScope);
            if (entry != null && entry.adopting) {
                if (!entry.adoptionScope.isEmpty() && !scope.catalogScope().isEmpty() && !entry.adoptionScope.equals(scope.catalogScope())) {
                    entries.remove(valueScope); return true;
                }
                if (!schemaKnown) return changed;
                entry.adopting = false; changed = true;
            }
            if (entry != null && NativeAgentConfig.schemaKnown(state, directory)) {
                JSONObject normalized = NativeAgentConfig.normalizedChoices(state, directory, entry.choices);
                Set<String> permissions = new LinkedHashSet<>();
                JSONArray options = NativeAgentConfig.schemaOptions(state, directory);
                for (int i = 0; i < options.length(); i++) {
                    JSONObject option = options.optJSONObject(i);
                    if (option != null && normalized.has(option.optString("id"))
                            && NativeAgentConfig.partition(backend, option) == NativeAgentConfig.Partition.PERMISSION) permissions.add(option.optString("id"));
                }
                if (!normalized.toString().equals(entry.choices.toString()) || !permissions.equals(entry.permissionIDs)) {
                    if (normalized.length() == 0) entries.remove(valueScope);
                    else entries.put(valueScope, new Entry(normalized, permissions));
                    changed = true;
                }
            }
            return changed;
        }

        boolean pending(DraftScope scope) {
            Entry entry = entries.get(retainedScope(scope));
            return entry != null && entry.adopting;
        }

        boolean isEmpty() { return entries.isEmpty(); }
        void clear() { entries.clear(); edits.clear(); }

        JSONObject get(DraftScope scope) {
            Entry entry = entries.get(scope);
            return entry == null ? new JSONObject() : entry.choices;
        }

        Set<String> ids(DraftScope scope, NativeAgentConfig.Partition partition) {
            Set<String> ids = new LinkedHashSet<>();
            Entry entry = entries.get(scope);
            if (entry != null) entry.choices.keys().forEachRemaining(id -> {
                if (entry.permissionIDs.contains(id) == (partition == NativeAgentConfig.Partition.PERMISSION)) ids.add(id);
            });
            return ids;
        }

        boolean hasStale(Group group, DraftScope current, NativeAgentConfig.Partition partition) {
            for (Map.Entry<DraftScope, Entry> item : entries.entrySet()) {
                if (!item.getKey().group().equals(group) || item.getKey().equals(current)) continue;
                if (partition == null) return true;
                Entry entry = item.getValue();
                java.util.Iterator<String> ids = entry.choices.keys();
                while (ids.hasNext()) {
                    if (entry.permissionIDs.contains(ids.next()) == (partition == NativeAgentConfig.Partition.PERMISSION)) return true;
                }
            }
            return false;
        }

        void save(DraftScope scope, JSONObject settings, String backend, JSONObject state, JSONObject directory) {
            edited(scope.context());
            if (settings.length() == 0) { entries.remove(scope); return; }
            Entry previous = entries.get(scope);
            Set<String> permissions = previous == null ? new LinkedHashSet<>() : new LinkedHashSet<>(previous.permissionIDs);
            JSONArray options = NativeAgentConfig.allOptions(state, directory);
            for (int i = 0; i < options.length(); i++) {
                JSONObject option = options.optJSONObject(i);
                if (option == null) continue;
                String id = option.optString("id");
                if (NativeAgentConfig.partition(backend, option) == NativeAgentConfig.Partition.PERMISSION) permissions.add(id);
                else permissions.remove(id);
            }
            permissions.removeIf(id -> !settings.has(id));
            Entry next = new Entry(NativeChatState.copy(settings), permissions);
            next.adopting = previous != null && previous.adopting;
            next.adoptionScope = previous == null ? "" : previous.adoptionScope;
            entries.put(scope, next);
            while (entries.size() > 8) entries.remove(entries.keySet().iterator().next());
        }

        void clearMatching(Group group, DraftScope current, NativeAgentConfig.Partition partition, boolean staleOnly) {
            for (DraftScope key : new ArrayList<>(entries.keySet())) {
                if (!key.group().equals(group) || staleOnly && key.equals(current)) continue;
                Entry entry = entries.get(key);
                List<String> ids = new ArrayList<>(); entry.choices.keys().forEachRemaining(ids::add);
                for (String id : ids) {
                    if (partition == null || entry.permissionIDs.contains(id) == (partition == NativeAgentConfig.Partition.PERMISSION)) {
                        entry.choices.remove(id); entry.permissionIDs.remove(id);
                    }
                }
                if (entry.choices.length() == 0) entries.remove(key);
            }
        }

        void clearSubmitted(DraftScope scope, JSONObject submitted) { clearSubmitted(scope, submitted, submitted); }

        void clearSubmitted(DraftScope scope, JSONObject submitted, JSONObject before) {
            Entry entry = entries.get(scope);
            if (entry == null) return;
            submitted.keys().forEachRemaining(id -> {
                if (before.has(id) && before.opt(id).equals(entry.choices.opt(id))) { entry.choices.remove(id); entry.permissionIDs.remove(id); }
            });
            if (entry.choices.length() == 0) entries.remove(scope);
        }

        void adopt(DraftScope oldScope, DraftScope newScope, JSONObject choices) {
            Entry old = entries.remove(oldScope);
            Set<String> permissions = old == null ? new LinkedHashSet<>() : new LinkedHashSet<>(old.permissionIDs);
            Entry adopted = new Entry(NativeChatState.copy(choices), permissions);
            adopted.adopting = true;
            adopted.adoptionScope = old != null && old.adopting ? old.adoptionScope : oldScope.catalogScope();
            entries.put(newScope, adopted);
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
        void acceptState(String chatID, int selectionEpoch, int authEpoch, Object state, boolean prepared);
        int selectionEpoch();
        int authEpoch();
        void updateComposer();
        void bindMenus();
        void expire();
    }

    private final class ActiveSave {
        final ReadScope scope = host.readScope();
        final Client owner = host.client();
        final NativeAgentConfig.Partition partition;
        final JSONObject applying;
        private String catalogScope = catalogScope();
        ActiveSave(NativeAgentConfig.Partition partition, JSONObject applying) {
            this.partition = partition;
            this.applying = applying == null ? new JSONObject() : NativeChatState.copy(applying);
        }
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
    private String directoryModel = "";
    private String directoryReadyModel = "";

    String directoryModel() { return directoryModel; }

    private String catalogModel() {
        if (!"deepseek-harness".equals(host.backend())) return "";
        Object model = host.draft().get(draftScope()).opt("model");
        return model instanceof String ? (String) model : "";
    }

    static String catalogDraftQuery(String backend, JSONObject choices) {
        Object model = choices == null ? null : choices.opt("model");
        return "deepseek-harness".equals(backend) && model instanceof String && !((String) model).isEmpty()
                ? "&config_options=" + Uri.encode(NativeChatState.put(new JSONObject(), "model", model).toString()) : "";
    }

    NativeAgentConfigController(Host host) { this.host = host; }

    String catalogScope() {
        return directory != null && host.readScope().equals(directoryScope) ? directory.optString("scope") : "";
    }

    DraftScope draftScope() {
        // 服务端指纹不参与读取键，接收目录响应不能再次触发读取。
        return host.draft().retainedScope(new DraftScope(host.readScope().context(), catalogScope()));
    }

    JSONObject trustedDirectory() {
        return !directoryLoading && !directoryNeedsRefresh && directoryError.isEmpty() && host.readScope().equals(directoryScope)
                && (!"deepseek-harness".equals(host.backend()) || directoryReadyModel.equals(catalogModel())
                && NativeAgentConfig.schemaKnown(null, directory)) ? directory : null;
    }

    JSONObject schemaState() {
        return "deepseek-harness".equals(host.backend()) && !catalogModel().isEmpty() ? null : host.currentState();
    }

    private void normalizeDraft() {
        DraftScope scope = new DraftScope(host.readScope().context(), catalogScope());
        JSONObject known = trustedDirectory();
        // 目标模型的 schema 只来自匹配的只读目录；旧会话不能裁剪目标模型草稿。
        JSONObject state = "deepseek-harness".equals(host.backend()) && known == null ? null : schemaState();
        if (host.draft().reconcile(scope, host.backend(), state, known,
                NativeAgentConfig.schemaKnown(state, known))) host.touchDraft();
    }

    boolean pending() {
        if (!NativeAgentPresentation.supportsAgentConfig(host.backend())) return false;
        normalizeDraft();
        DraftScope scope = draftScope();
        return host.draft().pending(scope) || "deepseek-harness".equals(host.backend())
                && host.draft().get(scope).length() > 0 && trustedDirectory() == null;
    }

    boolean saving() {
        if (save != null && !save.current()) save = null;
        return save != null;
    }

    boolean saving(NativeAgentConfig.Partition partition) {
        return saving() && (save.partition == null || save.partition == partition);
    }

    boolean savingAll() {
        return saving() && save.partition == null;
    }

    JSONObject applyingChoices() {
        return saving() ? NativeChatState.copy(save.applying) : new JSONObject();
    }

    JSONObject displayChoices() {
        JSONObject result = NativeChatState.copy(choices());
        if (saving()) {
            save.applying.keys().forEachRemaining(id -> NativeChatState.put(result, id, save.applying.opt(id)));
        }
        return result;
    }

    void clearSave() { save = null; }

    boolean canConfigure() { return host.canConfigureBase() && !saving() && !pending(); }

    JSONObject choices() {
        if (!NativeAgentPresentation.supportsAgentConfig(host.backend()) || !host.hasUser() || host.projectID().isEmpty()) return new JSONObject();
        normalizeDraft();
        return host.draft().get(draftScope());
    }

    boolean invalidDraft() {
        return NativeAgentPresentation.supportsAgentConfig(host.backend())
                && !NativeAgentConfig.invalidChoices(schemaState(), trustedDirectory(), choices()).isEmpty();
    }

    boolean stale() { return stale(null); }

    boolean stale(NativeAgentConfig.Partition partition) {
        if (!NativeAgentPresentation.supportsAgentConfig(host.backend())) return false;
        normalizeDraft();
        if (catalogScope().isEmpty()) return false;
        DraftScope scope = draftScope();
        return host.draft().hasStale(scope.group(), scope, partition);
    }

    void saveDraft(JSONObject settings) {
        host.draft().save(draftScope(), settings, host.backend(), host.currentState(), directory);
        host.touchDraft();
    }

    /** 先导入只读预览目录再保存选择，避免首次目录作用域到达后把草稿标为失效。 */
    boolean importPreview(ReadScope target, JSONObject catalog, JSONObject settings) {
        return importPreview(target, catalog, settings, "");
    }

    boolean importPreview(ReadScope target, JSONObject catalog, JSONObject settings, String model) {
        // DSH 可用当前预览目录接回旧草稿；模型专属 schema 仍需随后刷新，不能据此放行执行。
        boolean canImport = canConfigure() || "deepseek-harness".equals(host.backend()) && host.canConfigureBase()
                && !saving() && !host.draft().pending(draftScope());
        if (!target.equals(host.readScope()) || !canImport || catalog == null
                || !NativeAgentConfig.editable(host.currentState(), catalog)) return false;
        cancelDirectory();
        directory = NativeChatState.copy(catalog); directoryScope = target; directoryOwner = host.client();
        directoryModel = model == null ? "" : model;
        directoryReadyModel = directoryModel;
        directoryNeedsRefresh = false; directoryError = "";
        clearDrafts(NativeAgentConfig.Partition.MODEL, true);
        saveDraft(settings);
        return true;
    }

    void clearDrafts(NativeAgentConfig.Partition partition, boolean staleOnly) {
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
            cancelDirectory(); directory = null; directoryError = ""; directoryScope = null; directoryModel = "";
        }
        if (!host.canReadDirectory()) { cancelDirectory(); directory = null; directoryError = ""; directoryScope = null; directoryModel = ""; normalizeDraft(); return; }
        // 先按新模型读取，避免旧目录裁剪刚选的草稿。
        if (directoryScope == null || directoryNeedsRefresh || !directoryModel.equals(catalogModel())) loadDirectory();
        normalizeDraft();
    }

    void loadDirectory() {
        if (!host.canReadDirectory()) return;
        cancelDirectory();
        final ReadScope scope = host.readScope();
        directoryScope = scope; directoryOwner = host.client(); directoryNeedsRefresh = false;
        directoryModel = catalogModel();
        directoryLoading = true; directoryError = "";
        final int request = directoryRequest;
        final Client captured = host.client();
        String chatID = host.directoryChatID();
        String path = "/api/agents/config?project_id=" + Uri.encode(host.projectID()) + "&backend=" + Uri.encode(host.backend())
                + (chatID.isEmpty() ? "" : "&chat_id=" + Uri.encode(chatID))
                + catalogDraftQuery(host.backend(), host.draft().get(draftScope()));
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
                JSONObject value = NativeAgentConfig.validateDirectoryResponse(host.decodeResponse(read.run()));
                if (chatID.isEmpty() && "confirmed".equals(value.optString("source")))
                    throw new IOException("Invalid agent configuration catalog identity");
                host.main().post(() -> {
                    if (read != directoryRead || request != directoryRequest || !scope.equals(host.readScope())
                            || host.client() != captured || !host.canReadDirectory()) return;
                    cancelDirectory(); directory = value; directoryReadyModel = directoryModel; host.updateComposer();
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
        prepare(NativeChatState.copy(choices()), done);
    }

    void prepare(JSONObject settings, Consumer<Exception> done) {
        boolean dsh = "deepseek-harness".equals(host.backend());
        JSONObject known = trustedDirectory();
        JSONObject state = dsh ? null : schemaState();
        if (!host.canConfigureBase() || saving() || pending() || stale() || host.chatID().isEmpty()
                || settings.length() > 0 && (!NativeAgentConfig.schemaKnown(state, known)
                || !NativeAgentConfig.invalidChoices(state, known, settings).isEmpty())) {
            done.accept(new IOException(host.t("Chat session changed. Try again."))); return;
        }
        final DraftScope submittedScope = draftScope();
        final JSONObject before = NativeChatState.copy(choices());
        final ActiveSave active = new ActiveSave(null, settings);
        save = active; host.updateComposer();
        JSONObject body = new JSONObject();
        if (settings.length() > 0) NativeChatState.put(body, "config_options", NativeChatState.copy(settings));
        updateState("/agent", body, active, error -> {
            boolean current = save == active && active.current();
            if (save == active) save = null;
            JSONObject updated = host.currentState();
            if (error == null && current && settings.length() > 0
                    && updated != null && "ready".equals(updated.optString("status")) && updated.optBoolean("connected")) {
                host.draft().clearSubmitted(submittedScope, settings, before); host.touchDraft();
            }
            host.updateComposer();
            done.accept(error == null && !current ? new IOException(host.t("Chat session changed. Try again.")) : error);
        });
    }

    void configure(JSONObject settings, NativeAgentConfig.Partition partition, Consumer<Exception> done) {
        JSONObject state = host.currentState();
        JSONObject known = "deepseek-harness".equals(host.backend()) ? trustedDirectory() : directory;
        if (!canConfigure() || "deepseek-harness".equals(host.backend())
                && (known == null || !NativeAgentConfig.invalidChoices(null, known, settings).isEmpty()) || !NativeAgentConfig.editable(state, known)) {
            done.accept(new IOException(host.t("Chat session changed. Try again."))); return;
        }
        boolean confirmed = NativeAgentConfig.confirmed(state) || directory != null && "confirmed".equals(directory.optString("source"));
        if ("deepseek-harness".equals(host.backend()) && partition == NativeAgentConfig.Partition.MODEL
                || host.chatID().isEmpty() || !confirmed || state == null || !state.optBoolean("connected")) {
            clearDrafts(partition, true); saveDraft(settings); host.updateComposer(); done.accept(null); return;
        }
        final JSONObject before = NativeChatState.copy(choices());
        final ActiveSave active = new ActiveSave(partition, settings);
        save = active; host.updateComposer();
        JSONObject body = NativeChatState.put(new JSONObject(), "config_options", settings);
        updateState("/agent/config", body, active, error -> {
            boolean current = save == active && active.current();
            if (save == active) save = null;
            if (error == null && current) {
                clearDrafts(partition, true);
                host.draft().clearSubmitted(draftScope(), settings, before);
                host.touchDraft();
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
            if (value instanceof JSONObject && NativeAgentConfig.schemaKnown((JSONObject) value, null)
                    && active.scope.equals(directoryScope) && !("deepseek-harness".equals(host.backend()) && !catalogModel().isEmpty())) {
                // 完整成功状态刷新同作用域目录，防止断线后回退保存前的 schema；旧 GET 不得再覆盖它。
                JSONObject fresh = directory == null ? new JSONObject() : NativeChatState.copy(directory);
                NativeChatState.put(fresh, "source", "confirmed");
                NativeChatState.put(fresh, "config_options", NativeChatState.copy((JSONObject) value).optJSONArray("config_options"));
                fresh.remove("history_config_options");
                cancelDirectory(); directory = fresh; directoryOwner = host.client(); directoryError = ""; directoryNeedsRefresh = false;
            }
            host.acceptState(id, selected, session, value, "/agent".equals(path));
            done.accept(null);
        }, done);
    }
}
