import { useEffect, useRef, useState } from "react";
import { api } from "./api";
import type { Backend, PermissionCatalog } from "./types";
import { supportsAgentConfig } from "./agent-presentation";

// Agent 目录读取不启用原生 permission 模式，也不准备或恢复 Agent。
export function useAgentLibrary(
  key: string,
  projectID: string,
  chatID: string,
  backend: Backend,
  enabled: boolean,
) {
  const [state, setState] = useState<{
    key: string;
    catalog?: PermissionCatalog;
    loading: boolean;
    error?: string;
  }>({ key: "", loading: false });
  const [revision, setRevision] = useState(0);
  const current = useRef(key);
  current.current = key;
  useEffect(() => {
    if (!enabled || !projectID || !supportsAgentConfig(backend)) return;
    const controller = new AbortController();
    setState({ key, loading: true });
    const params = new URLSearchParams({ project_id: projectID, backend });
    if (chatID) params.set("chat_id", chatID);
    api<PermissionCatalog>(
      "/permissions?" + params,
      undefined,
      controller.signal,
    )
      .then((catalog) => {
        if (catalog.backend !== backend || !Array.isArray(catalog.modes) || catalog.modes.length !== 0 ||
          catalog.library?.version !== 1)
          throw new Error("Invalid Agent Library catalog");
        if (!controller.signal.aborted && current.current === key)
          setState({ key, catalog, loading: false });
      })
      .catch((error) => {
        if (!controller.signal.aborted && current.current === key)
          setState({ key, loading: false, error: error.message });
      });
    return () => controller.abort();
  }, [key, projectID, chatID, backend, enabled, revision]);
  return {
    catalog: enabled && state.key === key ? state.catalog : undefined,
    loading: enabled && state.key === key && state.loading,
    error: enabled && state.key === key ? state.error : undefined,
    retry: () => setRevision((value) => value + 1),
  };
}
