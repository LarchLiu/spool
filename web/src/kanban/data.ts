import { useState, useEffect, useCallback } from "react";
import { api } from "../api";
import { loadBoardPages } from "./data-pages";
function initialBoardData<T>(scope: string, generation = 0) {
  return {
    scope,
    data: null as T | null,
    error: "",
    next: "",
    pageCount: 1,
    loadingMore: false,
    generation,
  };
}
export function useBoardData<T>(
  path: string,
  identity: string,
  enabled = true,
) {
  const scope = identity + "\n" + path;
  const [state, setState] = useState(() => initialBoardData<T>(scope));
  if (state.scope !== scope)
    setState(initialBoardData<T>(scope, state.generation + 1));
  const { generation, pageCount } = state;
  useEffect(() => {
    if (!enabled || !identity) return;
    const controller = new AbortController();
    let pending = false;
    const commit = (update: { data?: T; next: string; error: string }) => {
      if (controller.signal.aborted) return;
      setState((old) =>
        old.scope === scope &&
        old.generation === generation &&
        old.pageCount === pageCount
          ? { ...old, ...update, loadingMore: false }
          : old,
      );
    };
    const load = async () => {
      if (pending) return;
      pending = true;
      try {
        const { data, next } = await loadBoardPages<T>(
          path,
          pageCount,
          (url, signal) => api(url, undefined, signal),
          controller.signal,
        );
        commit({ data, next, error: "" });
      } catch (e) {
        commit({ next: "", error: e instanceof Error ? e.message : String(e) });
      } finally {
        pending = false;
      }
    };
    void load();
    const timer = window.setInterval(load, 3000);
    return () => {
      controller.abort();
      clearInterval(timer);
    };
  }, [path, identity, scope, enabled, pageCount, generation]);
  const current = state.scope === scope && enabled ? state : null;
  return {
    data: current?.data ?? null,
    error: current?.error ?? "",
    nextCursor: current?.next ?? "",
    loadMore: () => {
      if (!current?.next) return;
      setState((old) =>
        old.scope === scope && old.next === current.next && !old.loadingMore
          ? { ...old, pageCount: old.pageCount + 1, loadingMore: true }
          : old,
      );
    },
    refresh: useCallback(
      () => setState((old) => ({ ...old, generation: old.generation + 1 })),
      [],
    ),
  };
}
