import type {
  AgentCommand,
  Backend,
  Chat,
  ChatLibraryCatalog,
  LibraryMCPResponse,
  LibraryMCPSelection,
  LibrarySummary,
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

export function optionalLibraryMCPIDs(selection?: LibraryMCPSelection | null, backend?: Backend, supported = false): {
  library_mcp_ids?: string[];
} {
  // 旧服务器的 mcp 能力仅表示 Spool MCP；第三方选择需单独协商。
  return selection && (!backend?.startsWith("acp:") || supported) ? { library_mcp_ids: [...selection.ids] } : {};
}

export function libraryMCPTransportCatalog(catalog: ChatLibraryCatalog | undefined, backend: Backend, reason: string): ChatLibraryCatalog | undefined {
  if (!catalog || !backend.startsWith("acp:")) return catalog;
  return { ...catalog, mcps: catalog.mcps.map(item => item.transport === "http" ? item : {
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
