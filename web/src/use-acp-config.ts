import { useEffect, useRef, useState } from "react";
import { isACP } from "./agent-presentation";
import type { ACPConfigCatalog, ACPConfigSelection, Agent, AgentState, Backend } from "./types";
import { acpConfigBaseScope as configBaseScope, acpConfigDraftSections, adoptACPConfigSelection, invalidACPConfigIDs, isACPConfigCatalog, resolveACPConfigSelection } from "./acp-config";

export type ACPConfigRequest = <T>(path: string, body?: unknown, signal?: AbortSignal) => Promise<T>;
const configRequest: ACPConfigRequest = async (path, body, signal) => {
  const { api } = await import("./api");
  return api(path, body, signal);
};

type ConfigAgent = Pick<Agent, "backend" | "enabled" | "installed"> & Partial<Pick<Agent, "capabilities" | "version" | "config_revision">>;
export type ACPConfigPreview = {
  scope: string;
  executionScope?: string;
  projectID: string;
  chat?: { id: string; backend: Backend };
  enabled?: boolean;
  selection?: ACPConfigSelection;
  request?: ACPConfigRequest;
  choose: (agent: ConfigAgent, catalog: ACPConfigCatalog, values: Record<string, string | boolean>, resetIDs?: readonly string[]) => boolean;
};

// 仅保留当前作用域的目录；导航、账号或 Agent 变化取消读写请求。
// 菜单展开不参与依赖，也不触发 Agent 准备或目录发现。
export function useACPConfig({ scope, executionScope, projectID, chatID, backend, enabled, previewEnabled = enabled, agent, state, selection, previewChat, onDraft, onState, request = configRequest }: {
  scope: string; executionScope?: string; projectID: string; chatID: string; backend: Backend; enabled: boolean;
  previewEnabled?: boolean; previewChat?: ACPConfigPreview["chat"];
  agent?: ConfigAgent; state?: AgentState; selection?: ACPConfigSelection;
  onDraft: (selection: ACPConfigSelection | undefined) => void;
  onState: (state: AgentState) => void;
  request?: ACPConfigRequest;
}) {
  const baseScope = configBaseScope(scope, projectID, backend, agent, executionScope);
  const key = `${baseScope}\0${chatID}`;
  const current = useRef(key); current.current = key;
  const advertised = agent?.capabilities?.config_catalog === true;
  const active = enabled && isACP(backend);
  const [result, setResult] = useState<{ key: string; catalog?: ACPConfigCatalog; loading?: boolean; error?: string }>({ key: "" });
  const [revision, setRevision] = useState(0);
  const [save, setSave] = useState<{ key: string; pending: boolean; error: string; controller?: AbortController }>({ key: "", pending: false, error: "" });
  const pending = useRef<AbortController | null>(null);
  const latestSelection = useRef(selection);
  useEffect(() => {
    if (!active || !advertised || !projectID) return;
    let cancelled = false, controller: AbortController | undefined, timeout: ReturnType<typeof setTimeout> | undefined;
    const params = new URLSearchParams({ project_id: projectID, backend });
    if (chatID) params.set("chat_id", chatID);
    const load = () => {
      if (cancelled || controller) return;
      const loading = new AbortController(); controller = loading;
      timeout = setTimeout(() => loading.abort(), 25_000);
      setResult(previous => previous.key === key && previous.catalog ? { key, catalog: previous.catalog } : { key, loading: true });
      void request<ACPConfigCatalog>("/agents/config?" + params, undefined, loading.signal).then(catalog => {
        if (!isACPConfigCatalog(catalog)) throw new Error("Invalid Agent configuration catalog");
        if (!loading.signal.aborted && current.current === key) setResult({ key, catalog });
      }).catch(error => {
        if (!cancelled && current.current === key) {
          const message = error instanceof Error ? error.message : String(error);
          setResult(previous => previous.key === key && previous.catalog
            ? { key, catalog: previous.catalog, error: message }
            : { key, error: message });
        }
      }).finally(() => { clearTimeout(timeout); controller = undefined; });
    };
    void load();
    // 窗口回到前台时只读刷新目录作用域，不做后台常驻轮询。
    const refresh = () => { if (document.visibilityState === "visible") load(); };
    window.addEventListener("focus", refresh);
    return () => { cancelled = true; controller?.abort(); clearTimeout(timeout); window.removeEventListener("focus", refresh); };
  }, [key, active, advertised, projectID, chatID, backend, revision, request]);
  const directory = active && advertised && result.key === key ? result.catalog : undefined;
  const draftScope = `${baseScope}\0${directory?.scope || ""}`;
  const cancelSave = () => {
    const controller = pending.current;
    if (!controller) return;
    controller.abort(); pending.current = null;
    setSave(previous => previous.controller === controller ? { key: "", pending: false, error: "" } : previous);
  };
  useEffect(() => () => cancelSave(), [key, active]);
  // 缺失或未知能力按不支持处理，不能因携带 options 就虚构可配置能力。
  const confirmed = state?.capabilities?.config === true && Array.isArray(state.config_options) && state.config_options.length > 0;
  const source: ACPConfigCatalog["source"] = confirmed ? "confirmed" : directory?.source || "unavailable";
  const options = confirmed ? state.config_options! : directory?.config_options || [];
  const identity = configBaseScope(scope, projectID, backend, agent);
  const awaitingDirectory = active && advertised && (result.key !== key || !!result.loading);
  const resolveSelection = (value?: ACPConfigSelection) => {
    const resolved = resolveACPConfigSelection(value, backend, draftScope, identity, chatID,
      directory || (awaitingDirectory ? undefined : { source: "unavailable", config_options: [] }));
    const saved = resolved.selection;
    const invalidIDs = saved?.backend === backend && (!awaitingDirectory || confirmed) ? invalidACPConfigIDs(options, saved.values) : [];
    const pending = resolved.pending || !!saved && saved.backend === backend && Object.keys(saved.values).length > 0 && awaitingDirectory && !confirmed;
    const enriched = saved?.backend === backend && options.some(option => Object.hasOwn(saved.values, option.id) && !saved.sections?.[option.id])
      ? { ...saved, sections: acpConfigDraftSections(backend, options, saved.values, saved.sections) } : saved;
    return { ...resolved, selection: enriched, pending, scopeStale: resolved.stale, invalidIDs, stale: resolved.stale || invalidIDs.length > 0 };
  };
  const resolved = resolveSelection(selection);
  latestSelection.current = resolved.selection;
  const staleDraft = resolved.scopeStale;
  const choices = resolved.selection?.backend === backend && !staleDraft ? resolved.selection.values : {};
  const editable = active && !resolved.pending && (source === "candidate" || state?.capabilities?.config === true);
  useEffect(() => {
    if (resolved.selection !== selection) onDraft(resolved.selection);
  }, [selection, resolved.selection]);

  const commitRemote = async (values: Record<string, string | boolean>): Promise<boolean> => {
    if (!active || pending.current || current.current !== key || !chatID) return false;
    const controller = new AbortController(); pending.current = controller;
    const captured = key;
    setSave({ key, pending: true, error: "", controller });
    try {
      const updated = await request<AgentState>("/chats/" + encodeURIComponent(chatID) + "/agent/config", { config_options: values }, controller.signal);
      if (!controller.signal.aborted && pending.current === controller && current.current === captured) {
        onState(updated);
        const next = latestSelection.current?.backend === backend ? { ...latestSelection.current.values } : {};
        // 保存只清理本次确认的 ID；另一入口的草稿和保存期间的新选择仍须保留。
        for (const id of Object.keys(values)) if (next[id] === values[id]) delete next[id];
        onDraft(Object.keys(values).length && Object.keys(next).length ? { backend, scope: latestSelection.current?.scope || draftScope, values: next,
          sections: acpConfigDraftSections(backend, options, next, latestSelection.current?.sections) } : undefined);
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
    if (!active || resolved.pending || pending.current || current.current !== key) return false;
    if (!Object.keys(values).length) return clear();
    if (source === "candidate" || !chatID || !state?.connected) {
      const saved = latestSelection.current;
      const before = saved?.backend === backend && (!saved.scope || saved.scope === draftScope) ? saved.values : {};
      const next = { ...before, ...values };
      const sections = acpConfigDraftSections(backend, options, next, { ...saved?.sections, ...acpConfigDraftSections(backend, options, values) });
      onDraft(Object.keys(next).length ? { backend, scope: draftScope, values: next, sections,
        ...(saved?.adoption && !staleDraft ? { adoption: saved.adoption } : {}) } : undefined);
      return true;
    }
    return commitRemote(values);
  };

  const clear = async (): Promise<boolean> => {
    if (!active || resolved.pending || pending.current || current.current !== key) return false;
    if (!chatID || !state) {
      onDraft(undefined);
      return true;
    }
    return commitRemote({});
  };

  return {
    source, options, choices, editable, staleDraft, draftScope,
    draftSections: resolved.selection?.backend === backend ? resolved.selection.sections : undefined,
    invalidDraftIDs: resolved.invalidIDs,
    draftValues: resolved.selection?.backend === backend ? resolved.selection.values : {},
    selectionPending: resolved.pending,
    resolveSelection,
    adoptChat: (id: string, nextScope: string, value?: ACPConfigSelection) =>
      adoptACPConfigSelection(value, backend, draftScope, directory?.scope,
        configBaseScope(nextScope, projectID, backend, agent), id),
    draftIDs: selection?.backend === backend ? Object.keys(selection.values) : [],
    loading: active && advertised && result.key === key && !!result.loading,
    // 会话准备／执行错误不属于配置目录；这里仅展示目录读取或配置保存失败。
    error: save.key === key && save.error || active && advertised && result.key === key && result.error || "",
    saving: active && save.key === key && save.pending,
    change,
    clear,
    resetDraft: (ids?: string | readonly string[]) => {
      const saved = latestSelection.current?.backend === backend ? latestSelection.current : undefined;
      const next = ids ? { ...saved?.values } : {};
      for (const id of typeof ids === "string" ? [ids] : ids || []) delete next[id];
      onDraft(Object.keys(next).length ? { backend, scope: saved?.scope || draftScope, values: next,
        sections: acpConfigDraftSections(backend, options, next, saved?.sections),
        ...(saved?.adoption ? { adoption: saved.adoption } : {}) } : undefined);
    },
    retry: () => setRevision(value => value + 1),
    catalog: directory,
    preview: {
      scope, executionScope, projectID, chat: previewChat, enabled: previewEnabled && !chatID && !previewChat?.id, selection, request,
      choose: (target: ConfigAgent, catalog: ACPConfigCatalog, values: Record<string, string | boolean>, resetIDs?: readonly string[]) => {
        const defaultOnly = catalog.source === "unavailable" && Object.keys(values).length === 0 && resetIDs !== undefined;
        if (!previewEnabled || chatID || previewChat?.id || current.current !== key || pending.current || !availableConfigAgent(target)
          || !isACPConfigCatalog(catalog) || catalog.source !== "candidate" && !defaultOnly) return false;
        const targetBase = configBaseScope(scope, projectID, target.backend, target, executionScope);
        const targetScope = `${targetBase}\0${catalog.scope || ""}`;
        const saved = latestSelection.current;
        const resetOnly = resetIDs !== undefined && Object.keys(values).length === 0;
        const next = saved?.backend === target.backend && (resetOnly || !saved.scope || saved.scope === targetScope) ? { ...saved.values } : {};
        for (const id of resetIDs || []) delete next[id];
        Object.assign(next, values);
        // 预览与切换后的 Hook 使用同一目标作用域，首个目录响应不会使刚选的模型变成陈旧草稿。
        setResult({ key: `${targetBase}\0`, catalog });
        onDraft(Object.keys(next).length ? { backend: target.backend, scope: resetOnly && saved?.backend === target.backend ? saved.scope : targetScope, values: next,
          sections: acpConfigDraftSections(target.backend, catalog.config_options, next,
            { ...saved?.sections, ...acpConfigDraftSections(target.backend, catalog.config_options, values) }) } : undefined);
        return true;
      },
    } satisfies ACPConfigPreview,
  };
}

function availableConfigAgent(agent?: ConfigAgent): agent is ConfigAgent {
  return !!agent?.enabled && !!agent.installed && isACP(agent.backend) && agent.capabilities?.config_catalog === true;
}

// 与当前会话共用目录读取及校验；浏览只发 GET，只有点击真实模型才导入本地草稿并切换 Agent。
export function useACPConfigPreview(target: ACPConfigPreview | undefined, agent: ConfigAgent | undefined, onChoose: () => void) {
  const config = useACPConfig({
    scope: target?.scope || "", executionScope: target?.executionScope,
    projectID: target?.projectID || "", chatID: "", backend: agent?.backend || "codex",
    enabled: !!target && target.enabled !== false && !target.chat?.id && availableConfigAgent(agent), agent,
    selection: target?.selection, request: target?.request,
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
    resetDraft: (ids?: string | readonly string[]) => { reset(ids); },
  };
}
