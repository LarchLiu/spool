import { useEffect, useRef, useState } from "react";
import { api } from "./api";
import {
  libraryMCPIDs,
  libraryMCPItems,
  toggleLibraryMCP,
} from "./chat-library";
import type {
  ChatLibraryCatalog,
  LibraryMCPResponse,
  LibraryMCPSelection,
} from "./types";

export function useChatLibrary({
  key,
  chatID,
  catalog,
  loading,
  selection,
  updatedAt,
  onDraft,
  onSaved,
}: {
  key: string;
  chatID: string;
  catalog?: ChatLibraryCatalog;
  loading: boolean;
  selection?: LibraryMCPSelection | null;
  updatedAt?: number;
  onDraft: (selection: LibraryMCPSelection | null) => void;
  onSaved: (id: string, response: LibraryMCPResponse) => void;
}) {
  const active = useRef(key);
  active.current = key;
  const latestUpdatedAt = useRef(updatedAt);
  latestUpdatedAt.current = updatedAt;
  const cache = useRef<{
    key: string;
    source: ChatLibraryCatalog;
    value: ChatLibraryCatalog;
  }>(undefined);
  if (cache.current?.key !== key) cache.current = undefined;
  if (catalog?.version === 1 && catalog !== cache.current?.source)
    cache.current = { key, source: catalog, value: catalog };
  else if (catalog ? catalog.version !== 1 : !loading)
    cache.current = undefined;
  const value = cache.current?.value;
  const ids = value ? libraryMCPIDs(value, selection) : [];
  const items = value ? libraryMCPItems(value, ids) : [];
  const inFlight = useRef(new Set<string>());
  const requests = useRef(new Map<string, AbortController>());
  useEffect(
    () => () => {
      requests.current.get(key)?.abort();
    },
    [key],
  );
  const [save, setSave] = useState({ key: "", pending: false, error: "" });
  const [picker, setPicker] = useState({ key: "", slash: false });
  const open = picker.key === key && !!value;
  async function change(id?: string, selected?: boolean) {
    if (!value || inFlight.current.has(key)) return;
    if (id && selected && !items.some((item) => item.id === id && item.enabled))
      return;
    if (!chatID) {
      onDraft(id === undefined ? null : toggleLibraryMCP(ids, id, !!selected));
      return;
    }
    inFlight.current.add(key);
    const controller = new AbortController();
    requests.current.set(key, controller);
    setSave({ key, pending: true, error: "" });
    try {
      const response = await api<LibraryMCPResponse>(
        "/chats/" + encodeURIComponent(chatID) + "/library-mcps",
        id === undefined ? {} : { id, selected },
        controller.signal,
        id === undefined ? "DELETE" : "PUT",
      );
      if (active.current !== key) return;
      const stale =
        response.updated_at !== undefined &&
        (latestUpdatedAt.current || 0) > response.updated_at;
      if (cache.current && !stale)
        cache.current.value = {
          ...cache.current.value,
          selected_mcp_ids: response.selected_mcp_ids,
          ...(response.library_mcp_selection === null
            ? { default_mcp_ids: response.selected_mcp_ids }
            : {}),
        };
      onSaved(chatID, response);
      setSave({ key, pending: false, error: "" });
    } catch (error) {
      if (active.current === key)
        setSave({
          key,
          pending: false,
          error: error instanceof Error ? error.message : String(error),
        });
    } finally {
      inFlight.current.delete(key);
      requests.current.delete(key);
      setSave((previous) =>
        previous.key === key ? { ...previous, pending: false } : previous,
      );
    }
  }
  return {
    catalog: value,
    ids,
    items,
    available: !!value && !!items.length,
    visible: !!value && !!ids.length,
    open,
    slash: open && picker.slash,
    pending: save.key === key && save.pending,
    error: save.key === key ? save.error : "",
    show: (slash = false) => setPicker({ key, slash }),
    close: () => setPicker({ key: "", slash: false }),
    toggle: (id: string, selected: boolean) => change(id, selected),
    restore: () => change(),
  };
}
