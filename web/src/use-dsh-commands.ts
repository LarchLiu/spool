import { useEffect, useRef, useState } from "react";
import { api } from "./api";
import { parseSlashCommand, findSlashCommand } from "./slash-commands";
import type { AgentCapabilities, AgentCommand, AgentState, Backend, Chat, PermissionCatalog } from "./types";

export function canReadDSHCommands(chat: Chat | null | undefined, backend: Backend, capabilities?: AgentCapabilities) {
  return backend === "deepseek-harness" && chat?.backend === backend && chat.can_control === true &&
    chat.can_edit !== false && !chat.archived && !chat.local_session && !chat.automation_chat && !chat.project_plugin &&
    (!chat.origin_kind || chat.origin_kind === "user") &&
    (capabilities?.commands === true || capabilities?.native_skills === true);
}

const reservedSkills = new Set(["wiki", "mcp", "mcps", "goal", "plan"]);
const supportedPolicies = new Set(["optional_off", "optional_token", "required_text"]);
const nativeControl = (command: AgentCommand) => command.kind === "control" && command.scope === "native" && command.builtin === true;
const nativeSkill = (command: AgentCommand) => command.kind === "skill" && command.scope === "native" &&
  [command.name, ...(command.aliases || [])].every(token => !reservedSkills.has(token.toLowerCase()));

export function dshCatalogCommands(catalog: PermissionCatalog | undefined, capabilities?: AgentCapabilities): AgentCommand[] {
  return (catalog?.commands || []).filter(command =>
    command.kind === "control" ? capabilities?.commands === true && nativeControl(command) :
      nativeSkill(command) && capabilities?.native_skills === true);
}

export function dshCommandAction(message: string, commands: AgentCommand[], attachments = false) {
  const slash = parseSlashCommand(message);
  if (!slash) return { kind: "message" as const };
  if (attachments) return { kind: "error" as const, error: "Agent commands do not accept attachments" as const };
  const matches = commands.filter(command => command.name === slash.name || command.aliases?.includes(slash.name));
  const definition = matches.length === 1 ? findSlashCommand(commands, slash.name) : undefined;
  if (!definition) return { kind: "error" as const, error: "No matching agent commands" as const };
  if (definition.kind === "control") {
    if (!nativeControl(definition)) return { kind: "error" as const, error: "No matching agent commands" as const };
    const trimmed = message.trim();
    const rawInput = trimmed.slice(slash.name.length + 1);
    const policy = definition.argumentPolicy || "optional_off";
    if (policy === "optional_off") {
      if (rawInput !== "" && (rawInput[0] !== " " && rawInput[0] !== "\t" || rawInput.replace(/^[ \t]+/, "") !== "off"))
        return { kind: "error" as const, error: "DSH plan mode only supports no argument or off." as const };
      return { kind: "control" as const, command: message };
    }
    if (policy === "optional_token") {
      if (/[\r\n]/.test(message) || rawInput !== "" && rawInput[0] !== " " && rawInput[0] !== "\t")
        return { kind: "error" as const, error: "This command accepts at most one argument." as const };
      return { kind: "control" as const, command: message };
    }
    if (policy === "required_text") {
      if (rawInput === "" || !/^[ \t\r\n]/.test(rawInput) || slash.arguments === "")
        return { kind: "error" as const, error: "This command requires an argument." as const };
      return { kind: "control" as const, command: message };
    }
    return { kind: "error" as const, error: "This command's argument policy is unsupported." as const };
  }
  return nativeSkill(definition)
    ? { kind: "message" as const }
    : { kind: "error" as const, error: "No matching agent commands" as const };
}

export function dshCommandsRefreshKey(chat: Chat | null | undefined) {
  const turn = [...(chat?.turns || [])].reverse().find(value => value.status !== "running" && !value.id.startsWith("pending-"));
  return JSON.stringify([chat?.native_history?.source_id, turn?.id, turn?.status]);
}

export async function readDSHCommands(projectID: string, chatID: string, signal: AbortSignal,
  current: () => boolean, accept: (catalog: PermissionCatalog) => void, request = api<PermissionCatalog>) {
  const params = new URLSearchParams({ project_id: projectID, backend: "deepseek-harness", chat_id: chatID });
  const catalog = await request("/permissions?" + params, undefined, signal);
  if (signal.aborted || !current()) return;
  if (catalog.backend !== "deepseek-harness" || catalog.commandSource !== "native" || !Array.isArray(catalog.modes) ||
    catalog.modes.length !== 0 || !Array.isArray(catalog.commands) || catalog.library !== undefined ||
    catalog.commands.some(command => !command || typeof command.name !== "string" || !command.name ||
      typeof command.description !== "string" || command.aliases !== undefined && (!Array.isArray(command.aliases) || command.aliases.some(alias => typeof alias !== "string")) ||
      command.argumentPolicy !== undefined && (typeof command.argumentPolicy !== "string" || !supportedPolicies.has(command.argumentPolicy)) ||
      !(nativeControl(command) || command.kind === "skill" && command.scope === "native")))
    throw new Error("Invalid DSH command catalog");
  if (catalog.commands_ready !== undefined && typeof catalog.commands_ready !== "boolean") throw new Error("Invalid DSH command catalog");
  const tokens = new Set<string>();
  for (const command of catalog.commands) {
    for (const token of new Set([command.name, ...(command.aliases || [])].map(value => value.toLowerCase()))) {
      if (tokens.has(token)) throw new Error("Invalid DSH command catalog");
      tokens.add(token);
    }
  }
  accept(catalog);
}

export async function executeDSHControl(chatID: string, command: string, request = api<{ message: string; agent_state?: AgentState }>) {
  const result = await request("/chats/" + encodeURIComponent(chatID) + "/commands", { command });
  if (typeof result.message !== "string") throw new Error("The server returned an invalid response");
  return result;
}

// 命令已经成功，只读刷新失败不能变成命令失败，也不能触发重发。
export async function refreshDSHControlChat(chatID: string, signal: AbortSignal,
  current: () => boolean, accept: (snapshot: Chat) => void, request = api<Chat>) {
  if (signal.aborted || !current()) return;
  let snapshot: Chat;
  try {
    snapshot = await request("/chats/" + encodeURIComponent(chatID), undefined, signal);
  } catch {
    return;
  }
  if (signal.aborted || !current() || snapshot?.id !== chatID) return;
  accept(snapshot);
}

// 原生目录独立于 Library，只读请求不准备或恢复 Agent。
export function useDSHCommands(key: string, projectID: string, chatID: string, enabled: boolean, refreshKey: string) {
  const [state, setState] = useState<{ key: string; catalog?: PermissionCatalog; loading: boolean; error?: string }>({ key: "", loading: false });
  const [revision, setRevision] = useState(0);
  const current = useRef(key);
  current.current = key;
  useEffect(() => {
    if (!enabled || !projectID || !chatID) return;
    const controller = new AbortController();
    setState({ key, loading: true });
    void readDSHCommands(projectID, chatID, controller.signal, () => current.current === key,
      catalog => setState({ key, catalog, loading: false })).catch(error => {
        if (!controller.signal.aborted && current.current === key)
          setState({ key, loading: false, error: error.message });
      });
    return () => controller.abort();
  }, [key, projectID, chatID, enabled, refreshKey, revision]);
  return {
    catalog: enabled && state.key === key ? state.catalog : undefined,
    loading: enabled && state.key === key && state.loading,
    error: enabled && state.key === key ? state.error : undefined,
    retry: () => setRevision(value => value + 1),
  };
}
