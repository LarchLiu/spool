import type { Agent, AgentCapabilities, AgentState, Backend, Chat, Turn } from "./types";
export { libraryMCPAvailable } from "./chat-library";

export function isACP(backend: string): boolean {
  return /^acp:[a-z0-9._-]{1,128}$/.test(backend);
}
// Shared dynamic configuration is a UI/API contract, independent of ACP transport.
export function supportsAgentConfig(backend: string): boolean {
  return isACP(backend) || backend === "deepseek-harness";
}
export function nativeAgent(backend: string): boolean {
  return backend === "codex" || backend === "claude";
}
export function agentName(backend: string, displayName?: string): string {
  if (displayName) return displayName;
  if (backend === "codex") return "Codex";
  if (backend === "claude") return "Claude";
  if (backend === "deepseek-harness") return "DeepSeek Harness";
  if (backend === "acp:antigravity") return "Antigravity";
  return backend || "Agent";
}
function hasNegotiatedCapabilities(capabilities?: AgentCapabilities): boolean {
  if (!capabilities) return false;
  return Object.entries(capabilities).some(([key, value]) => key !== "history_bind" && key !== "config_catalog" && key !== "commands" && value === true);
}
export function effectiveAgentCapabilities(
  state?: AgentState,
  agent?: Pick<Agent, "capabilities">,
): AgentCapabilities | undefined {
  const status = state?.status;
  if (status && status !== "not_prepared" && status !== "native_history") {
    if ((status !== "auth_required" && status !== "unavailable") || hasNegotiatedCapabilities(state.capabilities)) {
      return state.capabilities;
    }
  }
  return agent?.capabilities ?? state?.capabilities;
}
export function agentControl(
  backend: Backend,
  state: AgentState | undefined,
  capability: keyof NonNullable<AgentState["capabilities"]>,
  agent?: Pick<Agent, "capabilities">,
): boolean {
  if (nativeAgent(backend)) return true;
  // 断线快照可能早于媒体支持或 CLI 升级；下一次发送按当前发现能力准入，连接后仍以实际协商为准。
  if (capability === "media" && state && !state.connected && typeof agent?.capabilities?.media === "boolean") {
    return agent.capabilities.media;
  }
  return effectiveAgentCapabilities(state, agent)?.[capability] === true;
}
export function chatAgentControl(
  chat: Chat,
  capability: keyof NonNullable<AgentState["capabilities"]>,
  agent?: Pick<Agent, "capabilities">,
): boolean {
  if (chat.archived && capability !== "archive" || unboundDSHChat(chat) && ["rename", "fork", "archive"].includes(capability)) return false;
  if (supportsAgentConfig(chat.backend) && ["rename", "fork"].includes(capability) &&
    (chat.automation_chat || chat.project_plugin || capability === "rename" && (chat.local_session || chat.origin_kind === "local"))) return false;
  return agentControl(chat.backend, chat.agent_state, capability, agent);
}

export function chatHasPendingApproval(chat?: Pick<Chat, "agent_state" | "turns"> | null): boolean {
  return Boolean(chat?.agent_state?.pending_approval || chat?.turns?.some((turn) => Boolean(turn.pending_approval)));
}

export function turnForkMode(chat: Chat, turn: Turn): "reply" | "session" | undefined {
  if (chat.archived || unboundDSHChat(chat) || chat.automation_chat || turn.status === "running") return;
  if (supportsAgentConfig(chat.backend)) {
    if (chat.project_plugin || !agentControl(chat.backend, chat.agent_state, "fork")) return;
    // The server resolves capability and the real tail before pagination.
    return turn.fork_mode === "reply" || turn.fork_mode === "session" ? turn.fork_mode : undefined;
  }
  if (agentControl(chat.backend, chat.agent_state, "fork") && turn.native_turn_id && !turn.native_turn_id.startsWith("record-")) return "reply";
}

export function unboundDSHChat(chat: Pick<Chat, "backend" | "local_session" | "origin_kind">): boolean {
  return chat.backend === "deepseek-harness" && (chat.local_session === true || chat.origin_kind === "local");
}
export function canImportNativeChat(chat: Chat, agent?: Pick<Agent, "capabilities">): boolean {
  return unboundDSHChat(chat) && !chat.archived && !!chat.native_history?.version &&
    ["available", "complete", "partial"].includes(chat.native_history.status) && agentControl(chat.backend, chat.agent_state, "history_bind", agent);
}
export function nativeBindRequest(chat: Chat, projectID: string) {
  return { project_id: projectID, source_id: chat.id, source_version: chat.native_history!.version };
}
export function chatForkRequest(chat: Chat) {
  return supportsAgentConfig(chat.backend) ? { backend: chat.backend } :
    { backend: chat.backend, model: chat.model || "", reasoning_effort: chat.reasoning_effort || "" };
}
export function turnForkRequest(chat: Chat, turn: Turn) {
  if (supportsAgentConfig(chat.backend)) return { backend: chat.backend, ...(turnForkMode(chat, turn) === "reply" ? { turn_id: turn.id } : {}) };
  return { backend: chat.backend, model: chat.model || "", reasoning_effort: chat.reasoning_effort || "", turn_id: turn.id };
}
// 动态配置由 Agent settings 管理，不能把旧 composer 选择作为新一轮配置回传。
export function nativeMessageOptions(backend: Backend, model: string, effort: string, permissionMode: string): {
  model?: string; reasoning_effort?: string; permission_mode?: string;
} {
  return nativeAgent(backend) ? { model, reasoning_effort: effort, permission_mode: permissionMode } : {};
}
export function availableAgent(agent: Pick<Agent, "backend" | "enabled" | "installed">): boolean {
  return (nativeAgent(agent.backend) || supportsAgentConfig(agent.backend)) && agent.enabled && agent.installed;
}
