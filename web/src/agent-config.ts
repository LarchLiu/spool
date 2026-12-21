import { supportsAgentConfig } from "./agent-presentation";
import type { AgentConfigCatalog, AgentConfigOption, AgentConfigSelection, Backend } from "./types";

export function isAgentConfigCatalog(value: unknown): value is AgentConfigCatalog {
  if (!value || typeof value !== "object") return false;
  const catalog = value as AgentConfigCatalog;
  if (!["confirmed", "candidate", "unavailable"].includes(catalog.source) || !Array.isArray(catalog.config_options) ||
    (catalog.scope !== undefined && typeof catalog.scope !== "string")) return false;
  if (catalog.source === "unavailable" && catalog.config_options.length) return false;
  return validAgentConfigOptions(catalog.config_options, catalog.source) &&
    (catalog.history_config_options === undefined || Array.isArray(catalog.history_config_options) &&
      validAgentConfigOptions(catalog.history_config_options, "confirmed"));
}

function validAgentConfigOptions(options: AgentConfigOption[], source: AgentConfigCatalog["source"]) {
  const ids = new Set<string>();
  return options.every(option => {
    if (!option || typeof option.id !== "string" || !option.id || ids.has(option.id) ||
      typeof option.name !== "string" || typeof option.type !== "string" ||
      (option.category !== undefined && typeof option.category !== "string") ||
      (option.description !== undefined && typeof option.description !== "string")) return false;
    ids.add(option.id);
    // 候选目录只是 schema，不得带入其他会话的当前选择。
    if (source === "candidate" ? option.current_value !== null :
      !["string", "boolean"].includes(typeof option.current_value)) return false;
    if (source === "confirmed" && ((option.type === "select" && typeof option.current_value !== "string") ||
      (option.type === "boolean" && typeof option.current_value !== "boolean"))) return false;
    return option.options === undefined || Array.isArray(option.options) && option.options.every(choice => choice &&
      typeof choice.value === "string" && typeof choice.name === "string" &&
      (choice.group === undefined || typeof choice.group === "string") &&
      (choice.description === undefined || typeof choice.description === "string"));
  });
}

export function agentConfigBaseScope(scope: string, projectID: string, backend: Backend,
  agent?: { version?: string; config_revision?: string }, executionScope?: string) {
  return [scope, projectID, backend, agent?.version || "", agent?.config_revision || "", executionScope || ""].join("\0");
}

export function adoptAgentConfigSelection(selection: AgentConfigSelection | undefined, backend: Backend,
  draftScope: string, catalogScope: string | undefined, identity: string, chatID: string): AgentConfigSelection | undefined {
  if (!selection || selection.backend !== backend || !chatID) return selection;
  const sameContext = selection.scope === draftScope || selection.scope?.includes("\0") && draftScope.includes("\0") &&
    selection.scope.slice(0, selection.scope.lastIndexOf("\0") + 1) === draftScope.slice(0, draftScope.lastIndexOf("\0") + 1) &&
    agentConfigScopesMatch(selection.scope, draftScope);
  if (!sameContext) return selection;
  return { ...selection, adoption: { identity, chatID, catalogScope: catalogScope || agentConfigScopeFingerprint(selection.scope) } };
}

// 聊天身份接管不改变目录授权；新目录响应必须确认原服务端指纹。
export function resolveAgentConfigSelection(selection: AgentConfigSelection | undefined, backend: Backend,
  draftScope: string, identity: string, chatID: string, catalog: AgentConfigCatalog | undefined) {
  const adoption = selection?.backend === backend ? selection.adoption : undefined;
  const adopting = !!adoption && adoption.identity === identity && adoption.chatID === chatID;
  const fingerprint = catalog?.scope || "";
  const previousFingerprint = adopting ? adoption.catalogScope : agentConfigScopeFingerprint(selection?.scope);
  const changed = !!previousFingerprint && !!fingerprint && previousFingerprint !== fingerprint;
  const pending = adopting && !changed && (!catalog || catalog.source === "unavailable");
  // 老服务端可不返回 scope；可信 schema 到达即可完成接管，不能把缺失指纹当成变更。
  const targetScope = !fingerprint && draftScope.endsWith("\0") ? draftScope + previousFingerprint : draftScope;
  const resolved = adopting && catalog && catalog.source !== "unavailable" && !changed && selection?.scope !== targetScope
    ? { ...selection!, scope: targetScope } : selection;
  return { selection: resolved, pending,
    stale: !pending && resolved?.backend === backend && !!resolved.scope && resolved.scope !== draftScope &&
      (changed || !!adoption && !adopting || !agentConfigScopesMatch(resolved.scope, draftScope)) };
}

export type AgentConfigSection = "model" | "permission" | "other";

export function agentConfigCategory(backend: string, option: AgentConfigOption): string {
  const category = option.category || "";
  // 官方 AGY profile 明确这三个精确 ID，但未公布 category；显式分类始终优先。
  if (backend === "acp:antigravity" && (!category || category === "other") &&
    ["model", "thought_level", "mode"].includes(option.id)) return option.id;
  return category;
}

export function agentConfigSection(backend: string, option: AgentConfigOption): AgentConfigSection {
  const category = agentConfigCategory(backend, option);
  if (["model", "thought_level", "speed"].includes(category)) return "model";
  if (["permission", "permissions", "mode"].includes(category)) return "permission";
  return "other";
}

export function agentConfigOptions(backend: string, options: AgentConfigOption[], section: "model" | "permission") {
  return options.filter(option => section === "model"
    ? agentConfigSection(backend, option) !== "permission"
    : agentConfigSection(backend, option) === "permission");
}

export function agentConfigDraftSections(backend: string, options: AgentConfigOption[], values: Record<string, string | boolean>,
  previous: AgentConfigSelection["sections"] = {}) {
  return Object.fromEntries(Object.keys(values).map(id => {
    const option = options.find(option => option.id === id);
    const recorded = Object.hasOwn(previous, id) ? previous[id] : undefined;
    return [id, option ? agentConfigSection(backend, option) === "permission" ? "permission" : "model"
      : recorded === "permission" ? "permission" : "model"];
  })) as NonNullable<AgentConfigSelection["sections"]>;
}

export function invalidAgentConfigIDs(options: AgentConfigOption[], values: Record<string, string | boolean>) {
  return Object.keys(values).filter(id => {
    const option = options.find(option => option.id === id), value = values[id];
    return !option || (option.type === "boolean" ? typeof value !== "boolean"
      : option.type !== "select" || typeof value !== "string" || !option.options?.some(choice => choice.value === value));
  });
}

export function agentConfigScopeFingerprint(scope?: string) {
  return scope?.slice(scope.lastIndexOf("\0") + 1) || "";
}

export function agentConfigScopesMatch(previous?: string, next?: string) {
  const before = agentConfigScopeFingerprint(previous), after = agentConfigScopeFingerprint(next);
  return !before || !after || before === after;
}

// 只根据目标作用域的可信目录清理本地覆盖；未知目录不能当成空目录。
export function normalizeAgentConfigSelection(selection: AgentConfigSelection | undefined, backend: Backend,
  scope: string, options: AgentConfigOption[] | undefined, initialScope?: string): AgentConfigSelection | undefined {
  if (!selection || selection.backend !== backend) return selection;
  if (selection.scope && initialScope && !selection.scope.startsWith(initialScope) && selection.scope !== scope) return undefined;
  if (!agentConfigScopesMatch(selection.scope, scope)) return undefined;
  if (!options) return selection;
  const invalid = new Set(invalidAgentConfigIDs(options, selection.values));
  const values = Object.fromEntries(Object.entries(selection.values).filter(([id]) => !invalid.has(id)));
  if (!Object.keys(values).length) return undefined;
  const sections = agentConfigDraftSections(backend, options, values, selection.sections);
  const nextScope = !agentConfigScopeFingerprint(scope) && scope.endsWith("\0") ? scope + agentConfigScopeFingerprint(selection.scope) : scope;
  const unchanged = !invalid.size && selection.scope === nextScope && selection.sections
    && Object.keys(selection.sections).length === Object.keys(sections).length
    && Object.entries(sections).every(([id, section]) => Object.hasOwn(selection.sections!, id) && selection.sections![id] === section);
  return unchanged ? selection : { ...selection, scope: nextScope, values, sections };
}

export function optionalAgentConfigOptions(backend: Backend, selection?: AgentConfigSelection) {
  return supportsAgentConfig(backend) && selection?.backend === backend && Object.keys(selection.values).length
    ? { config_options: selection.values } : {};
}

export function agentConfigValue(option: AgentConfigOption, source: AgentConfigCatalog["source"]) {
  return source === "candidate" ? null : option.current_value;
}
