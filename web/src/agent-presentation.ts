import type { Agent, AgentState, Backend } from "./types";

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
export function agentControl(backend: Backend, state: AgentState | undefined, capability: keyof AgentState["capabilities"]): boolean {
  return nativeAgent(backend) || state?.capabilities?.[capability] === true;
}
export function libraryMCPAvailable(backend: Backend, state?: AgentState, agent?: Agent): boolean {
  return nativeAgent(backend) || (state?.status !== "not_prepared" ? state?.capabilities?.library_mcp ?? agent?.capabilities?.library_mcp : agent?.capabilities?.library_mcp) === true;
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
