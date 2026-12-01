import { useState } from "react";
import { appBasePath } from "../app-path";

// Navigation metadata only. Task bodies, Bot configuration and chat content
// never enter persistent browser storage.
export function useTaskNavigationPreference<T>(
  scope: string,
  name: string,
  fallback: T,
) {
  const key = appBasePath() + "spool.task-navigation:" + scope + ":" + name;
  const read = () => {
    try {
      const value = localStorage.getItem(key);
      if (value === null) return fallback;
      const parsed: unknown = JSON.parse(value);
      return parsed !== null &&
        typeof parsed === typeof fallback &&
        Array.isArray(parsed) === Array.isArray(fallback)
        ? (parsed as T)
        : fallback;
    } catch {
      return fallback;
    }
  };
  const [state, setState] = useState(() => ({ key, value: read() }));
  const value = state.key === key ? state.value : read();
  return [
    value,
    (update: T | ((previous: T) => T)) => {
      const next =
        typeof update === "function"
          ? (update as (previous: T) => T)(value)
          : update;
      setState({ key, value: next });
      try {
        localStorage.setItem(key, JSON.stringify(next));
      } catch {
        /* Storage may be disabled. */
      }
    },
  ] as const;
}
