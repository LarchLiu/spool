import { useEffect, useRef, useState } from "react";
import { api, APIError } from "./api";
import type { MessageKey, Translator } from "./i18n";
import { parseSlashCommand, findSlashCommand } from "./slash-commands";
import type { AgentCapabilities, AgentCommand, AgentState, Backend, Chat, CommandOperation, CommandResult, PermissionCatalog } from "./types";

export function canReadDSHCommands(chat: Chat | null | undefined, backend: Backend, capabilities?: AgentCapabilities) {
  return backend === "deepseek-harness" && chat?.backend === backend && chat.can_control === true &&
    chat.can_edit !== false && !chat.archived && !chat.local_session && !chat.automation_chat && !chat.project_plugin &&
    (!chat.origin_kind || chat.origin_kind === "user") &&
    (capabilities?.commands === true || capabilities?.native_skills === true);
}

const reservedSkills = new Set(["wiki", "mcp", "mcps", "goal", "plan"]);
const supportedPolicies = new Set(["none", "optional_off", "plan", "optional_token", "required_text", "goal_control", "goal"]);
const supportedExecution = (command: AgentCommand) => command.executionMode === undefined && !["none", "goal_control", "goal"].includes(command.argumentPolicy || "") ||
  command.executionMode === "operation" && nativeControl(command) && ["none", "goal_control", "goal"].includes(command.argumentPolicy || "");
const nativeControl = (command: AgentCommand) => command.kind === "control" && command.scope === "native" && command.builtin === true;
const nativeSkill = (command: AgentCommand) => command.kind === "skill" && command.scope === "native" &&
  [command.name, ...(command.aliases || [])].every(token => !reservedSkills.has(token.toLowerCase()));
const librarySkill = (command: AgentCommand) => command.kind === "skill" && command.scope === "library" &&
  command.name.startsWith("library:") && command.name.length > "library:".length;
const validLibraryCatalog = (library: PermissionCatalog["library"]) => library === undefined ||
  typeof library === "object" && library !== null && library.version === 1 &&
  Array.isArray(library.mcps) && Array.isArray(library.default_mcp_ids) && Array.isArray(library.selected_mcp_ids);

export function dshCatalogCommands(catalog: PermissionCatalog | undefined, capabilities?: AgentCapabilities): AgentCommand[] {
  return (catalog?.commands || []).filter(command =>
    command.kind === "control" ? capabilities?.commands === true && nativeControl(command) :
      nativeSkill(command) ? capabilities?.native_skills === true :
        librarySkill(command) && capabilities?.library_skills === true).filter(supportedExecution);
}

export function dshCommandAction(message: string, commands: AgentCommand[], attachments = false) {
  const slash = parseSlashCommand(message);
  if (!slash) return { kind: "message" as const };
  const matches = commands.filter(command => command.name === slash.name || command.aliases?.includes(slash.name));
  const definition = matches.length === 1 ? findSlashCommand(commands, slash.name) : undefined;
  if (!definition) {
    return { kind: "error" as const, error: "No matching agent commands" as const };
  }
  if (!supportedExecution(definition)) return { kind: "error" as const, error: "This command's execution mode is unsupported." as const };
  if (definition.kind === "control") {
    if (!nativeControl(definition)) return { kind: "error" as const, error: "No matching agent commands" as const };
    const trimmed = message.trim();
    const rawInput = trimmed.slice(slash.name.length + 1);
    const policy = definition.argumentPolicy ?? "optional_off";
    if (policy === "plan") {
      if (rawInput !== "" && !/^[ \t\r\n]/.test(rawInput))
        return { kind: "error" as const, error: "Invalid native control command" as const };
      if (slash.arguments === "off") {
        if (attachments) return { kind: "error" as const, error: "Attachments cannot accompany /plan off." as const };
        if (rawInput === "" || (rawInput[0] !== " " && rawInput[0] !== "\t") || rawInput.replace(/^[ \t]+/, "") !== "off")
          return { kind: "error" as const, error: "Invalid native control command" as const };
        return { kind: "control" as const, command: message };
      }
      if (slash.arguments === "") {
        if (attachments) return { kind: "message" as const };
        if (rawInput !== "" && ((rawInput[0] !== " " && rawInput[0] !== "\t") || rawInput.replace(/^[ \t]+/, "") !== ""))
          return { kind: "error" as const, error: "Invalid native control command" as const };
        return { kind: "control" as const, command: message };
      }
      return { kind: "message" as const };
    }
    if (attachments) return { kind: "error" as const, error: "Agent commands do not accept attachments" as const };
    if (policy === "goal") {
      if (definition.executionMode !== "operation") return { kind: "error" as const, error: "This command's execution mode is unsupported." as const };
      if (rawInput !== "" && !/^[ \t\r\n]/.test(rawInput))
        return { kind: "error" as const, error: "Invalid native control command" as const };
      const args = slash.arguments;
      if (args === "" || /^(?:clear|pause)$/i.test(args)) {
        if (rawInput !== "" && (!/^[ \t]/.test(rawInput) || /[\r\n]/.test(rawInput)))
          return { kind: "error" as const, error: "Invalid native control command" as const };
        return { kind: "control" as const, command: message, executionMode: "operation" as const };
      }
      if (/^resume$/i.test(args)) {
        if (!/^[ \t]/.test(rawInput) || /[\r\n]/.test(rawInput))
          return { kind: "error" as const, error: "Invalid native control command" as const };
        return { kind: "message" as const };
      }
      if (/^edit$/i.test(args))
        return { kind: "error" as const, error: "Goal editing requires a replacement objective." as const };
      return { kind: "message" as const };
    }
    if (policy === "goal_control") {
      if (definition.executionMode !== "operation") return { kind: "error" as const, error: "This command's execution mode is unsupported." as const };
      if (rawInput !== "" && (!/^[ \t]/.test(rawInput) || /[\r\n]/.test(rawInput)) || !/^(?:clear|pause)?$/i.test(slash.arguments))
        return { kind: "error" as const, error: "DSH goal currently supports viewing, clear, and pause. Creating, editing, or resuming model work is unavailable." as const };
      return { kind: "control" as const, command: message, executionMode: "operation" as const };
    }
    if (policy === "none") {
      if (rawInput !== "") return { kind: "error" as const, error: "This command does not accept arguments." as const };
      return definition.executionMode === "operation"
        ? { kind: "control" as const, command: message, executionMode: "operation" as const }
        : { kind: "control" as const, command: message };
    }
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
  if (attachments) return { kind: "error" as const, error: "Agent commands do not accept attachments" as const };
  return nativeSkill(definition) || librarySkill(definition)
    ? { kind: "message" as const }
    : { kind: "error" as const, error: "No matching agent commands" as const };
}

export function dshLibraryCapabilitiesKey(capabilities?: AgentCapabilities) {
  return JSON.stringify([capabilities?.library_mcp === true, capabilities?.library_stdio === true,
    capabilities?.library_sse === true, capabilities?.library_skills === true]);
}

export function dshCommandsRefreshKey(chat: Chat | null | undefined) {
  const turn = [...(chat?.turns || [])].reverse().find(value => value.status !== "running" && !value.id.startsWith("pending-"));
  const result = [...(chat?.command_results || [])].reverse().find(value => value.status !== undefined);
  return JSON.stringify([chat?.native_history?.source_id, turn?.id, turn?.status, result?.id, result?.status, result?.history_status]);
}

function waitForDSHCommands(delay: number, signal: AbortSignal): Promise<void> {
  if (signal.aborted) return Promise.resolve();
  return new Promise(resolve => {
    const finish = () => {
      clearTimeout(timer);
      signal.removeEventListener("abort", finish);
      resolve();
    };
    const timer = setTimeout(finish, delay);
    signal.addEventListener("abort", finish, { once: true });
  });
}

export async function readDSHCommands(projectID: string, chatID: string, signal: AbortSignal,
  current: () => boolean, accept: (catalog: PermissionCatalog) => void, request = api<PermissionCatalog>, wait = waitForDSHCommands) {
  const params = new URLSearchParams({ project_id: projectID, backend: "deepseek-harness", chat_id: chatID });
  let catalog: PermissionCatalog;
  for (let attempt = 0; ; attempt++) {
    if (signal.aborted || !current()) return;
    try {
      catalog = await request("/permissions?" + params, undefined, signal);
      break;
    } catch (error) {
      if (signal.aborted || !current()) return;
      // 确定性目录与来源错误即使返回 5xx 也不能自动重读，保留显式 Retry。
      const transient = error instanceof APIError ? !["invalid_permission_catalog", "dsh_source_rejected"].includes(error.code) &&
        (error.status >= 500 || error.status === 409 && error.code === "dsh_session_busy") : error instanceof TypeError;
      const delay = [1_000, 3_000][attempt];
      if (!transient || delay === undefined) throw error;
      await wait(delay, signal);
    }
  }
  if (signal.aborted || !current()) return;
  if (catalog.backend !== "deepseek-harness" || catalog.commandSource !== "native" || !Array.isArray(catalog.modes) ||
    catalog.modes.length !== 0 || !Array.isArray(catalog.commands) || !validLibraryCatalog(catalog.library) ||
    catalog.commands.some(command => !command || typeof command.name !== "string" || !command.name ||
      typeof command.description !== "string" || command.aliases !== undefined && (!Array.isArray(command.aliases) || command.aliases.some(alias => typeof alias !== "string")) ||
      command.argumentPolicy !== undefined && (typeof command.argumentPolicy !== "string" || !supportedPolicies.has(command.argumentPolicy)) ||
      !supportedExecution(command) ||
      !(nativeControl(command) || command.kind === "skill" && command.scope === "native" || librarySkill(command))))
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

export function isCommandOperation(value: unknown): value is CommandOperation {
  if (!value || typeof value !== "object") return false;
  const operation = value as CommandOperation;
  return typeof operation.id === "string" && /^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/i.test(operation.id) &&
    (operation.kind === undefined || operation.kind === "goal") &&
    typeof operation.command === "string" && operation.command.trim() !== "" &&
    ["preparing", "running", "cancelling"].includes(operation.status) &&
    typeof operation.started_at === "number" && Number.isSafeInteger(operation.started_at) && operation.started_at >= 0;
}

export function activeCommandOperation(chat: Chat | null | undefined) {
  const operation = chat?.command_operation;
  return isCommandOperation(operation) && !chat?.command_results?.some(result => result.id === operation.id && result.status !== undefined)
    ? operation : undefined;
}

export type DSHControlResult = { message: string; agent_state?: AgentState; operation?: CommandOperation };
export async function executeDSHControl(chatID: string, command: string, executionMode?: "operation", request = api<DSHControlResult>) {
  if (executionMode !== undefined && executionMode !== "operation") throw new Error("This command's execution mode is unsupported.");
  const result = await request("/chats/" + encodeURIComponent(chatID) + "/commands", {
    command, ...(executionMode === "operation" && { execution_mode: executionMode }),
  });
  if (!result || typeof result.message !== "string" || (executionMode === "operation"
    ? !isCommandOperation(result.operation) : result.operation !== undefined))
    throw new Error("The server returned an invalid response");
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

export async function stopDSHOperation(chatID: string, operationID: string, request = api<Chat>) {
  return request("/chats/" + encodeURIComponent(chatID) + "/stop", { operation_id: operationID });
}

export function dshOperationStatus(operation: CommandOperation): MessageKey {
  if (operation.kind === "goal") return (operation.status === "preparing" ? "Preparing goal control…" : operation.status === "cancelling"
    ? "Stopping goal control…" : "Running goal control…") as MessageKey;
  return operation.status === "preparing" ? "Preparing to compact context…" : operation.status === "cancelling"
    ? "Stopping context compaction…" : "Compacting context…";
}

export function dshResultNotices(results: CommandResult[] | undefined, t: Translator) {
  return results?.map(result => {
    if (!result.status) return result;
    if (result.kind === "goal") {
      const history = "Goal history could not be confirmed. Reload this chat to check its native history." as MessageKey;
      const lines = result.message.split(/\r?\n/);
      const localized = lines.length > 0 ? [t(lines[0] as MessageKey), ...lines.slice(1)].join("\n") : "";
      return { ...result, message: [localized, result.history_status === "unverified" ? t(history) : ""].filter(Boolean).join("\n") };
    }
    const status: MessageKey = result.status === "completed" ? "Context compaction completed." : result.status === "failed"
      ? "Context compaction failed." : result.status === "stopped" ? "Context compaction stopped." : "Context compaction outcome is unknown.";
    // 服务端固定状态由客户端本地化一次，额外的原生说明仍保留原文。
    const history: MessageKey = "Compacted history could not be confirmed. Reload this chat to check its native history.";
    const known = new Set([status, t(status), history, t(history),
      "Context compaction failed; the native history may have changed.",
      "Context compaction result is unknown; the native history may have changed."]);
    const detail = result.message.split(/\r?\n/).filter(line => !known.has(line.trim())).join("\n");
    return { ...result, message: [t(status), detail, result.history_status === "unverified"
      ? t(history) : ""].filter(Boolean).join("\n") };
  });
}

// 原生目录独立于 Library，只读请求不准备或恢复 Agent。
export function useDSHCommands(key: string, projectID: string, chatID: string, enabled: boolean, refreshKey: string, paused = false) {
  const [state, setState] = useState<{ key: string; catalog?: PermissionCatalog; loading: boolean; error?: string }>({ key: "", loading: false });
  const [revision, setRevision] = useState(0);
  const current = useRef(key);
  current.current = key;
  useEffect(() => {
    // 兼容仍要求空闲的旧服务端；暂停时保留同作用域目录。
    if (!enabled || paused || !projectID || !chatID) return;
    const controller = new AbortController();
    setState(previous => ({ key, catalog: previous.key === key ? previous.catalog : undefined, loading: true }));
    void readDSHCommands(projectID, chatID, controller.signal, () => current.current === key,
      catalog => setState({ key, catalog, loading: false })).catch(error => {
        if (!controller.signal.aborted && current.current === key)
          setState({ key, loading: false, error: error.message });
      });
    return () => controller.abort();
  }, [key, projectID, chatID, enabled, refreshKey, revision, paused]);
  return {
    catalog: enabled && state.key === key ? state.catalog : undefined,
    loading: enabled && !paused && state.key === key && state.loading,
    error: enabled && !paused && state.key === key ? state.error : undefined,
    retry: () => setRevision(value => value + 1),
  };
}
