import { useState } from "react";
import type { TaskConfig } from "./types";

// Unsaved edits keep their original version for conflict checking. Once saved,
// only bridge/API replies older than the save need the local value as a fallback.
export function useTaskConfigDraft(config: TaskConfig | null | undefined) {
  const [draft, setDraft] = useState<{ value: TaskConfig; saved: boolean }>();
  const value =
    draft && (!draft.saved || !config || draft.value.version > config.version)
      ? draft.value
      : config;
  return {
    value,
    edit: (value: TaskConfig) => setDraft({ value, saved: false }),
    accept: (value: TaskConfig) => setDraft({ value, saved: true }),
  };
}
