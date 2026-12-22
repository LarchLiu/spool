import type {
  Agent,
  AgentCapabilities,
  AgentCommand,
  AgentState,
  Backend,
  Chat,
  ChatLibraryCatalog,
  LibraryMCPResponse,
  LibraryMCPSelection,
  LibrarySummary,
  PermissionCatalog,
} from "./types";

export const mcpsCommand: AgentCommand = {
  name: "mcps",
  displayName: "MCPs",
  description: "Select MCPs for this chat",
  builtin: true,
  kind: "client",
};

export function libraryMCPIDs(
  catalog: ChatLibraryCatalog,
  selection?: LibraryMCPSelection | null,
): string[] {
  return [
    ...new Set(
      selection === undefined
        ? catalog.selected_mcp_ids
        : selection === null
          ? catalog.default_mcp_ids
          : selection.ids,
    ),
  ];
}

export function libraryMCPItems(
  catalog: ChatLibraryCatalog,
  selected: readonly string[],
): LibrarySummary[] {
  const items = new Map(
    catalog.mcps
      .filter((item) => item.kind === "mcp")
      .map((item) => [item.id, item]),
  );
  for (const id of selected)
    if (!items.has(id))
      items.set(id, {
        id,
        kind: "mcp",
        name: "",
        enabled: false,
        revision: "",
      });
  return [...items.values()].sort((a, b) =>
    (a.name || a.id).localeCompare(b.name || b.id),
  );
}

export function libraryMCPCommands(
  items: LibrarySummary[],
  message: string,
): AgentCommand[] {
  const query = message.replace(/^\//, "").trim().toLocaleLowerCase();
  return items
    .filter(
      (item) =>
        !query || (item.name || item.id).toLocaleLowerCase().includes(query),
    )
    .map((item) => ({
      name: "library-mcp:" + item.id,
      displayName: item.name || item.id,
      description: item.description || "",
      builtin: true,
      kind: "client",
      scope: "library",
      pluginId: item.id,
    }));
}

export function toggleLibraryMCP(
  ids: readonly string[],
  id: string,
  selected: boolean,
): LibraryMCPSelection {
  return {
    ids: [
      ...new Set(selected ? [...ids, id] : ids.filter((value) => value !== id)),
    ],
  };
}

export function applyLibraryMCPResponse(
  chat: Chat,
  response: LibraryMCPResponse,
): Chat {
  if (
    response.updated_at !== undefined &&
    chat.updated_at > response.updated_at
  )
    return chat;
  return {
    ...chat,
    library_mcp_selection: response.library_mcp_selection,
    ...(response.updated_at === undefined
      ? {}
      : { updated_at: response.updated_at }),
  };
}

export type LibraryCapabilities = Pick<AgentCapabilities, "library_mcp" | "library_stdio" | "library_sse" | "library_skills">;

export function libraryCapabilities(state?: AgentState, agent?: Agent): LibraryCapabilities | undefined {
  // 已协商会话才是权威来源；未准备、原生历史占位、空状态及未协商出有效能力的失败状态回退目录。
  const status = state?.status;
  if (status && status !== "not_prepared" && status !== "native_history") {
    const negotiated = state.capabilities;
    const hasAny = !!negotiated && Object.entries(negotiated).some(([key, value]) => key !== "history_bind" && key !== "config_catalog" && value === true);
    if ((status !== "auth_required" && status !== "unavailable") || hasAny) {
      return negotiated;
    }
  }
  return agent?.capabilities ?? state?.capabilities;
}

export function libraryMCPAvailable(backend: Backend, state?: AgentState, agent?: Agent): boolean {
  if (backend === "codex" || backend === "claude") return true;
  const capabilities = libraryCapabilities(state, agent);
  return capabilities?.library_mcp === true || capabilities?.library_stdio === true || capabilities?.library_sse === true;
}

export function libraryMCPTransportSupported(backend: Backend, transport?: string, capabilities?: LibraryCapabilities): boolean {
  switch (transport) {
    case "http": return backend === "codex" || backend === "claude" || capabilities?.library_mcp === true;
    case "stdio": return backend === "codex" || backend === "claude" || capabilities?.library_stdio === true;
    case "sse": return backend !== "codex" && capabilities?.library_sse === true;
    default: return false;
  }
}

export function librarySkillCommands(commands: AgentCommand[] | undefined, supported: boolean): AgentCommand[] {
  if (!supported) return [];
  return (commands || []).filter(command => command.kind === "skill" && command.scope === "library" &&
    command.name.startsWith("library:") && command.name.length > "library:".length);
}

const RESERVED_ACP_COMMANDS = new Set(["wiki", "mcps", "mcp"]);

export function acpNativeCommands(catalog: PermissionCatalog | undefined, supported: boolean): AgentCommand[] {
  if (!supported || catalog?.commandSource !== "native") return [];
  const seen = new Set<string>();
  const result: AgentCommand[] = [];
  for (const command of catalog.commands || []) {
    const name = command.name?.trim();
    if (!name || command.scope !== "native" || command.kind !== "prompt") continue;
    const lower = name.toLowerCase();
    if (RESERVED_ACP_COMMANDS.has(lower) || lower.startsWith("library:") || seen.has(lower)) continue;
    seen.add(lower);
    result.push(command);
  }
  return result;
}

export function optionalLibraryMCPIDs(selection?: LibraryMCPSelection | null, backend?: Backend, supported = false): {
  library_mcp_ids?: string[];
} {
  // The negotiated capability and Library catalog must both exist on this server.
  return selection && (!backend || backend === "codex" || backend === "claude" || supported) ? { library_mcp_ids: [...selection.ids] } : {};
}

export function libraryMCPTransportCatalog(catalog: ChatLibraryCatalog | undefined, backend: Backend, reason: string, capabilities?: LibraryCapabilities): ChatLibraryCatalog | undefined {
  if (!catalog) return catalog;
  return { ...catalog, mcps: catalog.mcps.map(item => libraryMCPTransportSupported(backend, item.transport, capabilities) ? item : {
    ...item, enabled: false, description: reason,
  }) };
}

// 旧服务器缺字段时保留原状态；null 和空数组是明确的服务器状态，不能用 ?? 合并。
export function libraryMCPMetadata(value: {
  library_mcp_selection?: LibraryMCPSelection | null;
}) {
  return Object.hasOwn(value, "library_mcp_selection")
    ? { library_mcp_selection: value.library_mcp_selection }
    : {};
}
