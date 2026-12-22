import { useEffect, useRef, useState } from "react";
import { supportsAgentConfig } from "./agent-presentation";
import type { AgentConfigCatalog, AgentConfigSelection, Agent, AgentState, Backend } from "./types";
import { agentConfigCategory, agentConfigBaseScope as configBaseScope, agentConfigDraftSections, agentConfigSection, agentConfigScopesMatch, adoptAgentConfigSelection, invalidAgentConfigIDs, isAgentConfigCatalog, normalizeAgentConfigSelection, resolveAgentConfigSelection } from "./agent-config";

export type AgentConfigRequest = <T>(path: string, body?: unknown, signal?: AbortSignal) => Promise<T>;
const configRequest: AgentConfigRequest = async (path, body, signal) => {
  const { api } = await import("./api");
  return api(path, body, signal);
};

type ConfigAgent = Pick<Agent, "backend" | "enabled" | "installed"> & Partial<Pick<Agent, "capabilities" | "version" | "config_revision">>;
export type AgentConfigPreview = {
  scope: string;
  executionScope?: string;
  projectID: string;
  chat?: { id: string; backend: Backend };
  enabled?: boolean;
  selection?: AgentConfigSelection;
  request?: AgentConfigRequest;
  catalogDependencies?: boolean;
  preserveDraft?: boolean;
  choose: (agent: ConfigAgent, catalog: AgentConfigCatalog, values: Record<string, string | boolean>, resetIDs?: readonly string[]) => boolean;
};

// 仅保留当前作用域的目录；导航、账号或 Agent 变化取消读写请求。
// 菜单展开不参与依赖，也不触发 Agent 准备或目录发现。
export function useAgentConfig({ scope, executionScope, projectID, chatID, backend, enabled, previewEnabled = enabled, agent, state, selection, previewChat, catalogDependencies = false, preserveDraft = false, onDraft, onState, onUserDraft, request = configRequest }: {
  scope: string; executionScope?: string; projectID: string; chatID: string; backend: Backend; enabled: boolean;
  previewEnabled?: boolean; previewChat?: AgentConfigPreview["chat"];
  // Federated catalogs depend on every explicit option, not just the model.
  catalogDependencies?: boolean;
  // Workflow previews retain invalid/source-stale choices until an explicit reselection.
  preserveDraft?: boolean;
  agent?: ConfigAgent; state?: AgentState; selection?: AgentConfigSelection;
  onDraft: (selection: AgentConfigSelection | undefined) => void;
  onState: (state: AgentState) => void;
  onUserDraft?: () => void;
  request?: AgentConfigRequest;
}) {
  const baseScope = configBaseScope(scope, projectID, backend, agent, executionScope);
  const key = `${baseScope}\0${chatID}`;
  const current = useRef(key); current.current = key;
  // DSH 按未发送的模型草稿刷新思考选项，首条消息前同样可选。
  const catalogModel = backend === "deepseek-harness" && selection?.backend === backend && typeof selection.values.model === "string"
    && (!selection.scope || selection.scope.startsWith(baseScope + "\0")
      || !!selection.adoption && selection.adoption.chatID === chatID
        && selection.adoption.identity === configBaseScope(scope, projectID, backend, agent)) ? selection.values.model : "";
  const catalogValues = catalogDependencies && selection?.backend === backend && (!selection.scope || selection.scope.startsWith(baseScope + "\0"))
    ? selection.values : catalogModel ? { model: catalogModel } : {};
  const catalogQuery = JSON.stringify(Object.fromEntries(Object.entries(catalogValues).sort(([a], [b]) => a.localeCompare(b))));
  const catalogKey = key + "\0" + (catalogDependencies ? catalogQuery : catalogModel);
  const currentCatalog = useRef(catalogKey); currentCatalog.current = catalogKey;
  const advertised = agent?.capabilities?.config_catalog === true;
  const active = enabled && supportsAgentConfig(backend);
  const [result, setResult] = useState<{ key: string; catalog?: AgentConfigCatalog; loading?: boolean; error?: string }>({ key: "" });
  // 模型行的展示快照不参与 schema 校验；模型草稿变化只刷新执行目录。
  const modelDisplay = useRef<{ key: string; catalog: AgentConfigCatalog } | undefined>(undefined);
  useEffect(() => {
    if (!active || modelDisplay.current?.key !== key) modelDisplay.current = undefined;
  }, [key, active]);
  const [revision, setRevision] = useState(0);
  const catalogGeneration = useRef(0);
  const [save, setSave] = useState<{
    key: string; pending: boolean; error: string;
    section?: "model" | "permission" | "all";
    values?: Record<string, string | boolean>; controller?: AbortController;
  }>({ key: "", pending: false, error: "" });
  const pending = useRef<AbortController | null>(null);
  const latestSelection = useRef(selection);
  useEffect(() => {
    if (!active || !advertised || !projectID) return;
    let cancelled = false, controller: AbortController | undefined, timeout: ReturnType<typeof setTimeout> | undefined;
    const params = new URLSearchParams({ project_id: projectID, backend });
    if (chatID) params.set("chat_id", chatID);
    if (Object.keys(catalogValues).length) params.set("config_options", catalogQuery);
    const load = () => {
      if (cancelled || controller) return;
      const loading = new AbortController(); controller = loading;
      const generation = catalogGeneration.current;
      timeout = setTimeout(() => loading.abort(), 25_000);
      setResult(previous => previous.key === catalogKey && previous.catalog ? { key: catalogKey, catalog: previous.catalog } : { key: catalogKey, loading: true });
      void request<AgentConfigCatalog>("/agents/config?" + params, undefined, loading.signal).then(catalog => {
        if (!isAgentConfigCatalog(catalog)) throw new Error("Invalid Agent configuration catalog");
        if (!loading.signal.aborted && currentCatalog.current === catalogKey && catalogGeneration.current === generation) {
          modelDisplay.current = { key, catalog };
          setResult({ key: catalogKey, catalog });
        }
      }).catch(error => {
        if (!cancelled && currentCatalog.current === catalogKey && catalogGeneration.current === generation) {
          const message = error instanceof Error ? error.message : String(error);
          setResult(previous => previous.key === catalogKey && previous.catalog
            ? { key: catalogKey, catalog: previous.catalog, error: message }
            : { key: catalogKey, error: message });
        }
      }).finally(() => { clearTimeout(timeout); controller = undefined; });
    };
    void load();
    // 窗口回到前台时只读刷新目录作用域，不做后台常驻轮询。
    const refresh = () => { if (document.visibilityState === "visible") load(); };
    window.addEventListener("focus", refresh);
    return () => { cancelled = true; controller?.abort(); clearTimeout(timeout); window.removeEventListener("focus", refresh); };
  }, [catalogKey, active, advertised, projectID, chatID, backend, revision, request]);
  const directory = active && advertised && result.key === catalogKey ? result.catalog : undefined;
  const draftScope = `${baseScope}\0${directory?.scope || ""}`;
  const cancelSave = () => {
    const controller = pending.current;
    if (!controller) return;
    controller.abort(); pending.current = null;
    setSave(previous => previous.controller === controller ? { key: "", pending: false, error: "" } : previous);
  };
  useEffect(() => () => cancelSave(), [key, active]);
  // 失败/断线状态只保留显示基线，不把旧快照当作目标的新 schema。
  // 只有完整的实时状态能确认空目录；旧 server 缺字段不是“空”。
  const stateCatalog: AgentConfigCatalog | undefined = typeof state?.capabilities?.config === "boolean" &&
    Array.isArray(state.config_options) && isAgentConfigCatalog({ source: "confirmed", config_options: state.config_options })
    ? { source: "confirmed", config_options: state.config_options } : undefined;
  const liveState = !!stateCatalog && state?.status === "ready" && state.connected === true;
  // 模型草稿的思考目录来自目标模型 GET；已连接会话仍属于发送前的旧模型。
  const useLiveSchema = liveState && !catalogModel;
  const trustedCatalog = useLiveSchema ? stateCatalog : directory?.source !== "unavailable" ? directory : undefined;
  const baseline = !catalogModel && state?.capabilities?.config === true && stateCatalog?.config_options.length ? stateCatalog : undefined;
  const displayCatalog = trustedCatalog || baseline || directory;
  const dsh = backend === "deepseek-harness";
  // 独立历史数组整体优先（包括空数组）；字段缺省才回退离线状态，实时状态仍优先。
  // 展示基线不替换当前执行目录，也不借旧状态补全已明确返回的部分历史。
  const history = liveState ? stateCatalog!.config_options : directory?.history_config_options ?? stateCatalog?.config_options ?? [];
  const baselineOptions = dsh && !useLiveSchema ? history.filter(option =>
    !catalogModel || agentConfigSection(backend, option) === "permission") : undefined;
  const executionCatalog = dsh ? trustedCatalog : displayCatalog;
  const source: AgentConfigCatalog["source"] = executionCatalog?.source || "unavailable";
  const options = executionCatalog?.config_options || [];
  // 快照只维持模型行；草稿模型不能继承旧模型当前值，历史专有 ID 没有可提交 choices。
  const snapshot = trustedCatalog || (active && modelDisplay.current?.key === key ? modelDisplay.current.catalog : undefined);
  const modelDisplayCatalog: AgentConfigCatalog | undefined = dsh && (snapshot || baselineOptions?.length) ? {
    source: catalogModel ? "candidate" : snapshot?.source || "unavailable",
    config_options: [...(snapshot?.config_options || []).map(option => catalogModel ? { ...option, current_value: null } : option),
      ...(baselineOptions || []).filter(option => !snapshot?.config_options.some(current => current.id === option.id))
        .map(option => ({ ...option, options: [] }))],
  } : undefined;
  const identity = configBaseScope(scope, projectID, backend, agent);
  const awaitingDirectory = active && advertised && (result.key !== catalogKey || !!result.loading);
  const resolveSelection = (value?: AgentConfigSelection) => {
    const resolved = resolveAgentConfigSelection(value, backend, draftScope, identity, chatID,
      trustedCatalog ? { ...trustedCatalog, scope: directory?.scope } : directory ||
        (awaitingDirectory ? undefined : { source: "unavailable", config_options: [] }));
    const trustedOptions = trustedCatalog?.config_options;
    const saved = preserveDraft || resolved.pending ? resolved.selection : normalizeAgentConfigSelection(resolved.selection, backend, draftScope,
      trustedOptions, `${baseScope}\0`);
    const invalidIDs = !resolved.pending && saved?.backend === backend && trustedOptions ? invalidAgentConfigIDs(trustedOptions, saved.values) : [];
    const pending = resolved.pending || !!saved && saved.backend === backend && Object.keys(saved.values).length > 0 && !useLiveSchema &&
      (awaitingDirectory || dsh && !trustedCatalog);
    const scopeStale = !pending && !!saved && saved.backend === backend && !!saved.scope &&
      (!agentConfigScopesMatch(saved.scope, draftScope) || preserveDraft && !saved.scope.startsWith(baseScope + "\0"));
    return { ...resolved, selection: saved, pending, scopeStale, invalidIDs, stale: scopeStale || invalidIDs.length > 0 };
  };
  const resolved = resolveSelection(selection);
  latestSelection.current = resolved.selection;
  const staleDraft = resolved.scopeStale;
  const choices = resolved.selection?.backend === backend && !staleDraft ? resolved.selection.values : {};
  const editable = active && !resolved.pending && (!dsh || !!trustedCatalog) &&
    (source === "candidate" || !!baseline || liveState && state?.capabilities?.config === true);
  useEffect(() => {
    if (resolved.selection !== selection) onDraft(resolved.selection);
  }, [selection, resolved.selection]);

  const commitRemote = async (values: Record<string, string | boolean>): Promise<boolean> => {
    if (!active || pending.current || current.current !== key || !chatID) return false;
    const controller = new AbortController(); pending.current = controller;
    const captured = key;
    const submittedDraft = latestSelection.current?.backend === backend ? latestSelection.current.values : undefined;
    const keys = Object.keys(values);
    let section: "model" | "permission" | "all" = "all";
    if (keys.length) {
      const sections = new Set(keys.map(id => {
        const option = options.find(item => item.id === id);
        if (option) return agentConfigSection(backend, option) === "permission" ? "permission" : "model";
        return latestSelection.current?.sections?.[id] === "permission" ? "permission" : "model";
      }));
      if (sections.size === 1) section = sections.has("permission") ? "permission" : "model";
    }
    setSave({ key, pending: true, error: "", section, values, controller });
    try {
      const updated = await request<AgentState>("/chats/" + encodeURIComponent(chatID) + "/agent/config", { config_options: values }, controller.signal);
      if (!controller.signal.aborted && pending.current === controller && current.current === captured) {
        onState(updated);
        // 保存返回的实时 schema 比先前 GET 更新；迟到的旧 GET（含错误）不能覆盖它。
        if (!catalogModel && updated.status === "ready" && updated.connected === true && typeof updated.capabilities?.config === "boolean" &&
          isAgentConfigCatalog({ source: "confirmed", config_options: updated.config_options })) {
          catalogGeneration.current++;
          const catalog: AgentConfigCatalog = { source: "confirmed", scope: directory?.scope, config_options: updated.config_options! };
          modelDisplay.current = { key, catalog };
          setResult({ key: currentCatalog.current, catalog });
        }
        const next = latestSelection.current?.backend === backend ? { ...latestSelection.current.values } : {};
        // 保存只清理本次确认的 ID；另一入口的草稿和保存期间的新选择仍须保留。
        for (const id of Object.keys(values)) if (Object.hasOwn(next, id) && next[id] === submittedDraft?.[id]) delete next[id];
        onDraft(Object.keys(values).length && Object.keys(next).length ? { backend, scope: latestSelection.current?.scope || draftScope, values: next,
          sections: agentConfigDraftSections(backend, options, next, latestSelection.current?.sections) } : undefined);
        onUserDraft?.();
        return true;
      }
    } catch (error) {
      if (!controller.signal.aborted && pending.current === controller && current.current === captured) {
        setSave({ key, pending: false, error: error instanceof Error ? error.message : String(error), controller });
        throw error;
      }
    } finally {
      if (pending.current === controller) pending.current = null;
      setSave(previous => previous.controller === controller ? { ...previous, pending: false } : previous);
    }
    return false;
  };

  const change = async (values: Record<string, string | boolean>): Promise<boolean> => {
    if (!editable || resolved.pending || pending.current || current.current !== key) return false;
    if (!Object.keys(values).length) return clear();
    if (dsh && (!trustedCatalog || invalidAgentConfigIDs(trustedCatalog.config_options, values).length)) return false;
    const localModel = backend === "deepseek-harness" && Object.keys(values).every(id => {
      const option = options.find(option => option.id === id);
      return !!option && ["model", "thought_level"].includes(agentConfigCategory(backend, option));
    });
    if (localModel || !chatID || !liveState) {
      const saved = latestSelection.current;
      const before = saved?.backend === backend && !staleDraft && agentConfigScopesMatch(saved.scope, draftScope) ? saved.values : {};
      const next = { ...before, ...values };
      const sections = agentConfigDraftSections(backend, options, next, { ...saved?.sections, ...agentConfigDraftSections(backend, options, values) });
      onDraft(Object.keys(next).length ? { backend, scope: draftScope, values: next, sections,
        ...(saved?.adoption && !staleDraft ? { adoption: saved.adoption } : {}) } : undefined);
      onUserDraft?.();
      return true;
    }
    return commitRemote(values);
  };

  const clear = async (): Promise<boolean> => {
    if (!active || resolved.pending || pending.current || current.current !== key) return false;
    if (!chatID || !state) {
      onDraft(undefined);
      onUserDraft?.();
      return true;
    }
    return commitRemote({});
  };

  return {
    source, options, displayCatalog: modelDisplayCatalog, baselineOptions,
    permissionCatalog: modelDisplayCatalog,
    // 仅展示正在应用的值；执行、归一化与提交继续使用已确认 schema 和真实草稿。
    applyingChoices: active && save.key === key && save.pending ? save.values : undefined,
    savingSection: active && save.key === key && save.pending ? save.section : undefined,
    choices, editable, localBaseline: !liveState, staleDraft, draftScope,
    draftSections: resolved.selection?.backend === backend ? resolved.selection.sections : selection?.backend === backend ? selection.sections : undefined,
    invalidDraftIDs: resolved.invalidIDs,
    draftValues: resolved.selection?.backend === backend ? resolved.selection.values : {},
    selectionPending: resolved.pending,
    resolveSelection,
    adoptChat: (id: string, nextScope: string, value?: AgentConfigSelection) =>
      adoptAgentConfigSelection(value, backend, draftScope, directory?.scope,
        configBaseScope(nextScope, projectID, backend, agent), id),
    draftIDs: selection?.backend === backend ? Object.keys(selection.values) : [],
    loading: active && advertised && result.key === catalogKey && !!result.loading,
    // 会话准备／执行错误不属于配置目录；这里仅展示目录读取或配置保存失败。
    error: save.key === key && save.error || active && advertised && result.key === catalogKey && result.error || "",
    saving: active && save.key === key && save.pending,
    change,
    clear,
    resetDraft: (ids?: string | readonly string[]) => {
      const saved = latestSelection.current?.backend === backend ? latestSelection.current : undefined;
      const next = ids ? { ...saved?.values } : {};
      for (const id of typeof ids === "string" ? [ids] : ids || []) delete next[id];
      onDraft(Object.keys(next).length ? { backend, scope: saved?.scope || draftScope, values: next,
        sections: agentConfigDraftSections(backend, options, next, saved?.sections),
        ...(saved?.adoption ? { adoption: saved.adoption } : {}) } : undefined);
      onUserDraft?.();
    },
    retry: () => setRevision(value => value + 1),
    catalog: directory,
    preview: {
      scope, executionScope, projectID, chat: previewChat, enabled: previewEnabled && !chatID && !previewChat?.id, selection, request, catalogDependencies, preserveDraft,
      choose: (target: ConfigAgent, catalog: AgentConfigCatalog, values: Record<string, string | boolean>, resetIDs?: readonly string[]) => {
        const defaultOnly = catalog.source === "unavailable" && Object.keys(values).length === 0 && resetIDs !== undefined;
        if (!previewEnabled || chatID || previewChat?.id || current.current !== key || pending.current || !availableConfigAgent(target)
          || !isAgentConfigCatalog(catalog) || catalog.source !== "candidate" && !defaultOnly
          || target.backend === "deepseek-harness" && invalidAgentConfigIDs(catalog.config_options, values).length) return false;
        const targetBase = configBaseScope(scope, projectID, target.backend, target, executionScope);
        const targetScope = `${targetBase}\0${catalog.scope || ""}`;
        const saved = latestSelection.current;
        const resetOnly = resetIDs !== undefined && Object.keys(values).length === 0;
        let next = saved?.backend === target.backend && (resetOnly || agentConfigScopesMatch(saved.scope, targetScope)) ? { ...saved.values } : {};
        for (const id of resetIDs || []) delete next[id];
        next = { ...next, ...values };
        // 预览与切换后的 Hook 使用同一目标作用域，首个目录响应不会使刚选的模型变成陈旧草稿。
        modelDisplay.current = { key: targetBase + "\0", catalog };
        if (target.backend !== "deepseek-harness" || next.model === saved?.values.model)
          setResult({ key: targetBase + "\0\0" + (target.backend === "deepseek-harness" && typeof next.model === "string" ? next.model : ""), catalog });
        onDraft(Object.keys(next).length ? { backend: target.backend, scope: resetOnly && saved?.backend === target.backend ? saved.scope : targetScope, values: next,
          sections: agentConfigDraftSections(target.backend, catalog.config_options, next,
            { ...saved?.sections, ...agentConfigDraftSections(target.backend, catalog.config_options, values) }) } : undefined);
        onUserDraft?.();
        return true;
      },
    } satisfies AgentConfigPreview,
  };
}

function availableConfigAgent(agent?: ConfigAgent): agent is ConfigAgent {
  return !!agent?.enabled && !!agent.installed && supportsAgentConfig(agent.backend) && agent.capabilities?.config_catalog === true;
}

// 与当前会话共用目录读取及校验；浏览只发 GET，只有点击真实模型才导入本地草稿并切换 Agent。
export function useAgentConfigPreview(target: AgentConfigPreview | undefined, agent: ConfigAgent | undefined, onChoose: () => void) {
  const config = useAgentConfig({
    scope: target?.scope || "", executionScope: target?.executionScope,
    projectID: target?.projectID || "", chatID: "", backend: agent?.backend || "codex",
    enabled: !!target && target.enabled !== false && !target.chat?.id && availableConfigAgent(agent), agent,
    selection: target?.selection, request: target?.request, catalogDependencies: target?.catalogDependencies, preserveDraft: target?.preserveDraft,
    onDraft: () => {}, onState: () => {},
  });
  if (!target || !availableConfigAgent(agent)) return undefined;
  const editable = target.enabled !== false && !target.chat?.id && config.source === "candidate";
  const reset = (ids?: string | readonly string[], useDefault = false) => {
    const resetIDs = typeof ids === "string" ? [ids] : ids || config.draftIDs;
    const catalog = config.catalog || { source: "unavailable" as const, config_options: [] };
    if (target.enabled === false || target.chat?.id || (!editable && !useDefault) || !target.choose(agent, catalog, {}, resetIDs)) return false;
    onChoose();
    return true;
  };
  return {
    ...config,
    editable,
    isPreview: true,
    change: async (values: Record<string, string | boolean>) => {
      if (!Object.keys(values).length) return reset();
      if (!editable || !config.catalog || !target.choose(agent, config.catalog, values)) return false;
      onChoose();
      return true;
    },
    clear: async () => reset(undefined, true),
    resetDraft: (ids?: string | readonly string[]) => { reset(ids, true); },
  };
}
