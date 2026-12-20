import { useEffect, useRef, useState } from "react";
import { Bot, ChevronDown, ChevronRight, RefreshCw, Settings2, Square } from "lucide-react";
import { api, APIError } from "./api";
import { effortLabel, type MessageKey, type Translator } from "./i18n";
import type { Chat } from "./types";
import "./dsh-subagents.css";

export type DSHSubagentModel = { provider: string; model: string; reasoning_effort?: string };
export type DSHSubagentModelChoice = DSHSubagentModel & {
  provider_name?: string; name?: string; efforts?: string[]; default_effort?: string;
};
export type DSHSubagent = {
  id: string; parent_id: string; root_id: string; depth: number; name?: string; label?: string;
  mode: string; running: boolean; active: boolean; model?: DSHSubagentModel;
  can_interrupt: boolean; can_select_model: boolean; diagnostic?: string;
};
export type DSHSubagentTree = { root_session_id: string; subagents: DSHSubagent[]; models?: DSHSubagentModelChoice[] };
export type DSHSubagentInterrupt = { child_session_id: string; accepted: boolean; stopped: boolean };

export function canReadDSHSubagents(chat?: Chat | null) {
  return !!chat?.id && chat.backend === "deepseek-harness" && !!chat.native_session_id && !!chat.native_history?.source_id &&
    !chat.archived && !chat.local_session && !chat.automation_chat && !chat.project_plugin &&
    (!chat.origin_kind || chat.origin_kind === "user");
}
export function subagentTitle(child: DSHSubagent) {
  return [child.name?.trim(), child.label?.trim()].filter(Boolean).join(" · ") || child.id;
}
export function subagentModelBody(choice: DSHSubagentModelChoice, effort = ""): DSHSubagentModel {
  effort = effort.trim();
  return { provider: choice.provider, model: choice.model,
    ...(effort && effort !== "default" && effort !== choice.default_effort ? { reasoning_effort: effort } : {}) };
}
// 仅用于目录 GET 的旧服务器判断，不能用于单节点 mutation。
export function subagentsUnsupported(error: unknown) {
  return error instanceof APIError && (error.status === 404 || error.status === 405);
}
export function subagentInterruptNotice(result: DSHSubagentInterrupt): MessageKey {
  return result.stopped ? "Subagent stopped" : result.accepted ? "Stop requested; not yet confirmed" : "Subagent stop was not accepted";
}
export async function interruptDSHSubagent(chatID: string, childID: string, signal?: AbortSignal): Promise<DSHSubagentInterrupt> {
  let result: DSHSubagentInterrupt;
  try {
    result = await api<DSHSubagentInterrupt>(`/chats/${encodeURIComponent(chatID)}/subagents/${encodeURIComponent(childID)}/interrupt`, {}, signal);
  } catch (error) {
    if (!(error instanceof APIError) || error.status !== 504) throw error;
    result = error.data as DSHSubagentInterrupt;
    if (result?.stopped !== false) throw error;
  }
  if (result?.child_session_id !== childID || typeof result.accepted !== "boolean" || typeof result.stopped !== "boolean")
    throw new Error("Invalid subagent interrupt response");
  return result;
}
export async function selectDSHSubagentModel(chatID: string, childID: string, choice: DSHSubagentModelChoice, effort: string, signal?: AbortSignal) {
  const result = await api<{ child_session_id: string; selected: DSHSubagentModel }>(
    `/chats/${encodeURIComponent(chatID)}/subagents/${encodeURIComponent(childID)}/model`, subagentModelBody(choice, effort), signal);
  if (result?.child_session_id !== childID || !result.selected?.provider || !result.selected?.model)
    throw new Error("Invalid subagent model response");
  return result;
}

function ModelControl({ child, models, disabled, t, onSelect }: {
  child: DSHSubagent; models: DSHSubagentModelChoice[]; disabled: boolean; t: Translator;
  onSelect: (choice: DSHSubagentModelChoice, effort: string) => void;
}) {
  const selectedIndex = models.findIndex(model => model.provider === child.model?.provider && model.model === child.model?.model);
  const [index, setIndex] = useState(selectedIndex), [effort, setEffort] = useState(child.model?.reasoning_effort || "");
  useEffect(() => { setIndex(selectedIndex); setEffort(child.model?.reasoning_effort || ""); }, [selectedIndex, child.model?.reasoning_effort]);
  const choice = models[index];
  return <form className="dsh-subagent-model" onSubmit={event => { event.preventDefault(); if (!disabled && choice) onSelect(choice, effort); }}>
    <label>{t("Model")}<select aria-label={`${t("Model")}: ${subagentTitle(child)}`} disabled={disabled} value={index} onChange={event => { setIndex(Number(event.target.value)); setEffort(""); }}>
      <option value={-1} disabled>{t("Select model")}</option>
      {models.map((model, i) => <option key={`${model.provider}:${model.model}`} value={i}>{model.provider_name || model.provider} · {model.name || model.model}</option>)}
    </select></label>
    <label>{t("Reasoning effort")}<select aria-label={`${t("Reasoning effort")}: ${subagentTitle(child)}`} disabled={disabled || !choice} value={choice?.efforts?.includes(effort) ? effort : ""} onChange={event => setEffort(event.target.value)}>
      <option value="">{t("Default")}</option>
      {choice?.efforts?.filter(value => value !== "default" && value !== choice.default_effort).map(value => <option key={value} value={value}>{effortLabel(value, t)}</option>)}
    </select></label>
    <button className="quiet" disabled={disabled || !choice} type="submit" aria-label={`${t("Select model")}: ${subagentTitle(child)}`}><Settings2 size={15} aria-hidden="true" />{t("Select model")}</button>
  </form>;
}

export function DSHSubagentsView({ tree, open, pending, writable, error, notices, t, onToggle, onRefresh, onInterrupt, onSelect }: {
  tree?: DSHSubagentTree; open: boolean; pending: boolean; writable: boolean; error: string;
  notices: Record<string, MessageKey>; t: Translator; onToggle: () => void; onRefresh: () => void;
  onInterrupt: (child: DSHSubagent) => void;
  onSelect: (child: DSHSubagent, choice: DSHSubagentModelChoice, effort: string) => void;
}) {
  return <section className="dsh-subagents" aria-label={t("Subagents")}>
    <button className="quiet dsh-subagents-toggle" type="button" aria-expanded={open} onClick={onToggle}>
      <Bot size={15} aria-hidden="true" />{t("Subagents")}{tree && ` (${tree.subagents.length})`}
      {open ? <ChevronDown size={15} aria-hidden="true" /> : <ChevronRight size={15} aria-hidden="true" />}
    </button>
    {open && <div className="dsh-subagents-content">
      <button className="quiet" type="button" disabled={pending} onClick={onRefresh}><RefreshCw size={15} aria-hidden="true" />{t("Refresh")}</button>
      {error && <p role="alert">{error}</p>}
      {!tree && !error && <p role="status">{t("Loading…")}</p>}
      {tree?.subagents.length === 0 && <p>{t("No subagents")}</p>}
      <ul>{tree?.subagents.map(child => <li key={child.id}>
        <div className="dsh-subagent-heading"><Bot size={15} aria-hidden="true" /><strong>{subagentTitle(child)}</strong>
          <span>{child.diagnostic || child.mode === "unknown" || child.mode === "external" ? t("Status unavailable") : <>{t(child.running ? "Running" : "Idle")} · {t(child.active ? "Active" : "Inactive")}</>}</span></div>
        <small>{child.id} · {child.mode} · {t("Depth {depth}", { depth: child.depth })}</small>
        <small>{t("Parent")}: {child.parent_id}</small>
        {child.model && <p>{t("Model")}: {child.model.provider} · {child.model.model}{child.model.reasoning_effort && ` · ${effortLabel(child.model.reasoning_effort, t)}`}</p>}
        {child.diagnostic && <p>{child.diagnostic}</p>}
        {notices[child.id] && <p role="status">{t(notices[child.id])}</p>}
        {child.can_interrupt && <button className="quiet" type="button" disabled={pending || !writable} aria-label={`${t("Stop subagent")}: ${subagentTitle(child)}`} onClick={() => onInterrupt(child)}><Square size={15} aria-hidden="true" />{t("Stop subagent")}</button>}
        {child.can_select_model && !!tree.models?.length && <ModelControl child={child} models={tree.models} disabled={pending || !writable} t={t} onSelect={(choice, effort) => onSelect(child, choice, effort)} />}
      </li>)}</ul>
    </div>}
  </section>;
}

/** One directory per chat, never one guest/request per task card. A scoped mount fences server/account/source changes. */
export function DSHSubagentsPanel({ chat, writable, t }: { chat: Chat; writable: boolean; t: Translator }) {
  const [tree, setTree] = useState<DSHSubagentTree>(), [open, setOpen] = useState(false), [hidden, setHidden] = useState(false);
  const [pending, setPending] = useState(false), [error, setError] = useState(""), [actionError, setActionError] = useState(""), [revision, setRevision] = useState(0);
  const [notices, setNotices] = useState<Record<string, MessageKey>>({});
  const lifetime = useRef<AbortController | null>(null), mutating = useRef(false), readVersion = useRef(0);
  useEffect(() => {
    const controller = new AbortController(); lifetime.current = controller;
    return () => { controller.abort(); lifetime.current = null; };
  }, []);
  useEffect(() => {
    if (hidden) return;
    const controller = new AbortController(); let busy = false;
    async function load() {
      if (busy || mutating.current || controller.signal.aborted) return;
      busy = true; const version = ++readVersion.current;
      try {
        const next = await api<DSHSubagentTree>(`/chats/${encodeURIComponent(chat.id)}/subagents`, undefined, controller.signal);
        if (!next || next.root_session_id !== chat.native_session_id || !Array.isArray(next.subagents)) {
          if (!controller.signal.aborted && version === readVersion.current) setTree(undefined);
          throw new Error(t("Could not load subagents"));
        }
        if (!controller.signal.aborted && version === readVersion.current) { setTree(next); setError(""); }
      } catch (reason) {
        if (!controller.signal.aborted && version === readVersion.current) {
          if (subagentsUnsupported(reason)) setHidden(true);
          else setError(reason instanceof Error ? reason.message : t("Could not load subagents"));
        }
      } finally { busy = false; }
    }
    void load();
    const timer = open ? setInterval(() => void load(), 3000) : undefined;
    return () => { controller.abort(); clearInterval(timer); };
  }, [chat.id, chat.native_history?.source_id, chat.native_session_id, hidden, open, revision, t]);
  async function mutate(child: DSHSubagent, choice?: DSHSubagentModelChoice, effort = "") {
    const controller = lifetime.current;
    if (!controller || mutating.current || !writable || (choice ? !child.can_select_model : !child.can_interrupt)) return;
    mutating.current = true; ++readVersion.current; setPending(true); setActionError("");
    try {
      const message = choice ? (await selectDSHSubagentModel(chat.id, child.id, choice, effort, controller.signal), "Subagent model updated" as const)
        : subagentInterruptNotice(await interruptDSHSubagent(chat.id, child.id, controller.signal));
      if (!controller.signal.aborted) setNotices(old => ({ ...old, [child.id]: message }));
    } catch (reason) {
      // 单节点操作的 404/405 不是目录不受支持；保留面板并在 finally 刷新其他节点。
      if (!controller.signal.aborted) setActionError(reason instanceof Error ? reason.message : t("Request failed"));
    } finally {
      mutating.current = false;
      if (!controller.signal.aborted) { setPending(false); setRevision(old => old + 1); }
    }
  }
  if (hidden || !tree && !error) return null;
  return <DSHSubagentsView tree={tree} open={open} pending={pending} writable={writable} error={actionError || error} notices={notices} t={t}
    onToggle={() => setOpen(value => !value)} onRefresh={() => { setActionError(""); setRevision(value => value + 1); }}
    onInterrupt={child => void mutate(child)} onSelect={(child, choice, effort) => void mutate(child, choice, effort)} />;
}
