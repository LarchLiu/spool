import { useEffect, useRef, useState } from "react";
import { api, APIError } from "./api";
import type { Backend, PermissionCatalog } from "./types";
import { supportsAgentConfig } from "./agent-presentation";

function agentLibraryError(error: unknown, backend: Backend) {
  if (error instanceof APIError && error.code === "permission_discovery_unavailable") {
    return backend === "deepseek-harness"
      ? "DeepSeek Harness Library resources are unavailable"
      : "Could not load agent settings";
  }
  return error instanceof Error ? error.message : String(error);
}

// Agent 目录读取不启用原生 permission 模式，也不准备或恢复 Agent。
export function useAgentLibrary(
  key: string,
  projectID: string,
  chatID: string,
  backend: Backend,
  enabled: boolean,
  paused = false,
  refreshKey?: string,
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
    if (!enabled || paused || !projectID || !supportsAgentConfig(backend)) return;
    const controller = new AbortController();
    setState((previous) => ({ key, catalog: previous.key === key ? previous.catalog : undefined, loading: true }));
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
          setState({ key, loading: false, error: agentLibraryError(error, backend) });
      });
    return () => controller.abort();
  }, [key, projectID, chatID, backend, enabled, revision, paused, refreshKey]);
  return {
    catalog: enabled && state.key === key ? state.catalog : undefined,
    loading: enabled && !paused && state.key === key && state.loading,
    error: enabled && !paused && state.key === key ? state.error : undefined,
    retry: () => setRevision((value) => value + 1),
  };
}
