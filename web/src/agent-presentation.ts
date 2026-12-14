import type { Agent, AgentCapabilities, AgentState, Backend, Chat } from "./types";
export { libraryMCPAvailable } from "./chat-library";

export function isACP(backend: string): boolean {
  return /^acp:[a-z0-9._-]{1,128}$/.test(backend);
}
export function nativeAgent(backend: string): boolean {
  return backend === "codex" || backend === "claude";
}
export function agentName(backend: string, displayName?: string): string {
  if (displayName) return displayName;
  if (backend === "codex") return "Codex";
  if (backend === "claude") return "Claude";
  if (backend === "acp:antigravity") return "Antigravity";
  return backend || "Agent";
}
function hasNegotiatedCapabilities(capabilities?: AgentCapabilities): boolean {
  if (!capabilities) return false;
  return Object.entries(capabilities).some(([key, value]) => key !== "history_bind" && value === true);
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
  return effectiveAgentCapabilities(state, agent)?.[capability] === true;
}
export function chatAgentControl(
  chat: Chat,
  capability: keyof NonNullable<AgentState["capabilities"]>,
  agent?: Pick<Agent, "capabilities">,
): boolean {
  // 本地历史视图可续聊，但高级操作尚未开放；不能只看 Agent 的协议能力。
  if (isACP(chat.backend) && ["rename", "fork"].includes(capability) &&
    (chat.local_session || chat.origin_kind === "local" || chat.automation_chat || chat.project_plugin)) return false;
  return agentControl(chat.backend, chat.agent_state, capability, agent);
}
// ACP 配置由 Agent settings 管理，不能把旧 composer 选择作为新一轮配置回传。
export function nativeMessageOptions(backend: Backend, model: string, effort: string, permissionMode: string): {
  model?: string; reasoning_effort?: string; permission_mode?: string;
} {
  return nativeAgent(backend) ? { model, reasoning_effort: effort, permission_mode: permissionMode } : {};
}
export function availableAgent(agent: Pick<Agent, "backend" | "enabled" | "installed">): boolean {
  return (nativeAgent(agent.backend) || isACP(agent.backend)) && agent.enabled && agent.installed;
}
