import { isACP } from "./agent-presentation";
import type { ACPConfigCatalog, ACPConfigOption, ACPConfigSelection, Backend } from "./types";

export function isACPConfigCatalog(value: unknown): value is ACPConfigCatalog {
  if (!value || typeof value !== "object") return false;
  const catalog = value as ACPConfigCatalog;
  if (!["confirmed", "candidate", "unavailable"].includes(catalog.source) || !Array.isArray(catalog.config_options) ||
    (catalog.scope !== undefined && typeof catalog.scope !== "string")) return false;
  if (catalog.source === "unavailable" && catalog.config_options.length) return false;
  const ids = new Set<string>();
  return catalog.config_options.every(option => {
    if (!option || typeof option.id !== "string" || !option.id || ids.has(option.id) ||
      typeof option.name !== "string" || typeof option.type !== "string" ||
      (option.category !== undefined && typeof option.category !== "string") ||
      (option.description !== undefined && typeof option.description !== "string")) return false;
    ids.add(option.id);
    // 候选目录只是 schema，不得带入其他会话的当前选择。
    if (catalog.source === "candidate" ? option.current_value !== null :
      !["string", "boolean"].includes(typeof option.current_value)) return false;
    if (catalog.source === "confirmed" && ((option.type === "select" && typeof option.current_value !== "string") ||
      (option.type === "boolean" && typeof option.current_value !== "boolean"))) return false;
    return option.options === undefined || Array.isArray(option.options) && option.options.every(choice => choice &&
      typeof choice.value === "string" && typeof choice.name === "string" &&
      (choice.group === undefined || typeof choice.group === "string") &&
      (choice.description === undefined || typeof choice.description === "string"));
  });
}

export function acpConfigBaseScope(scope: string, projectID: string, backend: Backend,
  agent?: { version?: string; config_revision?: string }, executionScope?: string) {
  return [scope, projectID, backend, agent?.version || "", agent?.config_revision || "", executionScope || ""].join("\0");
}

export function adoptACPConfigSelection(selection: ACPConfigSelection | undefined, backend: Backend,
  draftScope: string, catalogScope: string | undefined, identity: string, chatID: string): ACPConfigSelection | undefined {
  if (!selection || selection.backend !== backend || selection.scope !== draftScope || !catalogScope || !chatID) return selection;
  return { ...selection, adoption: { identity, chatID, catalogScope } };
}

// 聊天身份接管不改变目录授权；新目录响应必须确认原服务端指纹。
export function resolveACPConfigSelection(selection: ACPConfigSelection | undefined, backend: Backend,
  draftScope: string, identity: string, chatID: string, catalog: ACPConfigCatalog | undefined) {
  const adoption = selection?.backend === backend ? selection.adoption : undefined;
  const adopting = !!adoption && adoption.identity === identity && adoption.chatID === chatID;
  const pending = adopting && !catalog;
  const resolved = adopting && catalog?.source !== "unavailable" && catalog?.scope === adoption.catalogScope && selection?.scope !== draftScope
    ? { ...selection!, scope: draftScope } : selection;
  return { selection: resolved, pending,
    stale: !pending && resolved?.backend === backend && !!resolved.scope && resolved.scope !== draftScope };
}

export type ACPConfigSection = "model" | "permission" | "other";

export function acpConfigCategory(backend: string, option: ACPConfigOption): string {
  const category = option.category || "";
  // 官方 AGY profile 明确这三个精确 ID，但未公布 category；显式分类始终优先。
  if (backend === "acp:antigravity" && (!category || category === "other") &&
    ["model", "thought_level", "mode"].includes(option.id)) return option.id;
  return category;
}

export function acpConfigSection(backend: string, option: ACPConfigOption): ACPConfigSection {
  const category = acpConfigCategory(backend, option);
  if (["model", "thought_level", "speed"].includes(category)) return "model";
  if (["permission", "permissions", "mode"].includes(category)) return "permission";
  return "other";
}

export function acpConfigOptions(backend: string, options: ACPConfigOption[], section: "model" | "permission") {
  return options.filter(option => section === "model"
    ? acpConfigSection(backend, option) !== "permission"
    : acpConfigSection(backend, option) === "permission");
}

export function acpConfigDraftSections(backend: string, options: ACPConfigOption[], values: Record<string, string | boolean>,
  previous: ACPConfigSelection["sections"] = {}) {
  return Object.fromEntries(Object.keys(values).map(id => {
    const option = options.find(option => option.id === id);
    return [id, previous[id] || (option && acpConfigSection(backend, option) === "permission" ? "permission" : "model")];
  })) as NonNullable<ACPConfigSelection["sections"]>;
}

export function invalidACPConfigIDs(options: ACPConfigOption[], values: Record<string, string | boolean>) {
  return Object.keys(values).filter(id => {
    const option = options.find(option => option.id === id), value = values[id];
    return !option || (option.type === "boolean" ? typeof value !== "boolean"
      : option.type !== "select" || typeof value !== "string" || !option.options?.some(choice => choice.value === value));
  });
}

export function acpConfigResetIDs(backend: string, options: ACPConfigOption[], draftIDs: readonly string[], section: "model" | "permission",
  sections: ACPConfigSelection["sections"] = {}) {
  const ids = new Set(acpConfigOptions(backend, options, section).map(option => option.id));
  for (const id of draftIDs) {
    const option = options.find(option => option.id === id) || { id, name: id, type: "unknown", current_value: null };
    const recorded = sections[id] || (acpConfigSection(backend, option) === "permission" ? "permission" : "model");
    if (recorded === section) ids.add(id); else ids.delete(id);
  }
  return [...ids];
}

export function optionalACPConfigOptions(backend: Backend, selection?: ACPConfigSelection) {
  return isACP(backend) && selection?.backend === backend && Object.keys(selection.values).length
    ? { config_options: selection.values } : {};
}

export function acpConfigValue(option: ACPConfigOption, source: ACPConfigCatalog["source"]) {
  return source === "candidate" ? null : option.current_value;
}
