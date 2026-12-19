import { api } from "./api";
import { optionalAgentConfigOptions } from "./agent-config";
import { canReadDSHCommands } from "./use-dsh-commands";
import { chatHasPendingApproval } from "./agent-presentation";
import { hasRunningTurn } from "./turn-control";
import { optionalLibraryMCPIDs } from "./chat-library";
import { parseSlashCommand, slashCommandDraft } from "./slash-commands";
import type { AgentCapabilities, AgentCommand, AgentConfigSelection, AgentState, Backend, Chat, LibraryMCPSelection } from "./types";

export function shouldPrepareDSHCommands(message: string, libraryOpen: boolean, suggestions: AgentCommand[] | null) {
  if (libraryOpen) return false;
  const slash = parseSlashCommand(message);
  if (slash?.name.toLowerCase().startsWith("library:") || slash?.name.toLowerCase() === "mcps" &&
    !suggestions?.some(command => command.scope === "native")) return false;
  // 通用 / 仍发现原生命令；Library 展示名匹配不能遮蔽尚未发现的原生命令。
  return message === "/" || slashCommandDraft(message) !== undefined || !suggestions?.length ||
    suggestions.some(command => command.kind !== "client");
}

export function canPrepareDSHCommands(chat: Chat | null | undefined, backend: Backend, capabilities: AgentCapabilities | undefined, canCreate: boolean) {
  return backend === "deepseek-harness" && (capabilities?.commands === true || capabilities?.native_skills === true) &&
    (chat ? canReadDSHCommands(chat, backend, capabilities) && chat.status !== "running" && !hasRunningTurn(chat) &&
      !chat.queued_messages?.length && !chatHasPendingApproval(chat) : canCreate);
}

export type DSHPreparation = { chat?: Chat; state?: AgentState };
type Request = <T>(path: string, body?: unknown) => Promise<T>;

// 原生命令首次展开时按需准备；已成功的创建／准备不随身份读取重试而重放。
export async function prepareDSHCommands(operation: DSHPreparation, options: {
  projectID: string;
  chat?: Chat | null;
  selection?: AgentConfigSelection;
  libraryMCPSelection?: LibraryMCPSelection | null;
  libraryMCPSupported?: boolean;
  discoverCommands?: boolean;
  current: (snapshot?: Chat) => boolean;
  adopt: (chat: Chat) => void;
  accept: (chat: Chat) => void;
  request?: Request;
}) {
  const request = options.request ?? api;
  const check = (snapshot?: Chat) => {
    if (!options.current(snapshot)) throw new DOMException("Chat session changed. Try again.", "AbortError");
  };
  const validate = (chat: Chat, id?: string) => {
    if (!chat.id || id && chat.id !== id || chat.project_id !== options.projectID ||
      !canPrepareDSHCommands(chat, "deepseek-harness", { commands: true }, false))
      throw new Error("Chat is read-only");
  };
  check();
  if (!operation.chat) {
    if (options.chat) operation.chat = options.chat;
    else {
      const created = await request<Chat>("/chats", { project_id: options.projectID, backend: "deepseek-harness",
        ...optionalLibraryMCPIDs(options.libraryMCPSelection, "deepseek-harness", options.libraryMCPSupported) });
      check();
      validate(created);
      operation.chat = created;
      options.adopt(created);
    }
  }
  const chat = operation.chat;
  validate(chat);
  check();
  if (!operation.state) {
    if (!options.discoverCommands && chat.agent_state?.status === "ready" && chat.agent_state.connected === true && !options.selection?.values.model &&
      !Object.hasOwn(options.selection?.values ?? {}, "reasoning_effort")) operation.state = chat.agent_state;
    else {
      const state = await request<AgentState>("/chats/" + encodeURIComponent(chat.id) + "/agent",
        optionalAgentConfigOptions("deepseek-harness", options.selection));
      check();
      if (state.status !== "ready" || state.connected !== true) throw new Error("DeepSeek Harness preparation failed");
      operation.state = state;
    }
  }
  check();
  const snapshot = await request<Chat>("/chats/" + encodeURIComponent(chat.id));
  validate(snapshot, chat.id);
  if (!snapshot.native_history?.source_id || snapshot.native_history.status !== "available")
    throw new Error("Could not load agent commands. Please retry.");
  check(snapshot);
  const ready = { ...snapshot, agent_state: snapshot.agent_state ?? operation.state };
  options.accept(ready);
  // 完整身份确认结束本轮；成功凭据只为尚未完成的身份 GET 重试保留。
  operation.chat = undefined;
  operation.state = undefined;
  return ready;
}
