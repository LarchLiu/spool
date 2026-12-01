import { useState } from "react";
import { taskAdminIDs, type TaskConfig } from "./types";

// The Desktop bridge does not expose an HTTP status for this error.
export const taskConfigConflictMessage =
  "The resource changed; refresh before retrying";

// Remote and upstream are edited together. Collection fields are kept whole so
// a change to a check, administrator list, or permission grant needs review
// when the same collection was concurrently edited.
const fields = {
  "Task administrators": ["admin_ids"],
  "Remote and upstream branch": ["remote", "upstream"],
  "Target branch": ["target"],
  "Development assistant": ["work_bot"],
  "Review assistant": ["review_bot"],
  "Merge assistant": ["merge_bot"],
  "Project assistants": ["bot_bindings"],
  "Review policy": ["review_policy"],
  "Review cycle limit": ["max_review_cycles"],
  "Run time limit (seconds; 0 = unlimited)": ["run_timeout_seconds"],
  "Validation checks": ["checks"],
  "Task permissions": ["grants"],
} as const satisfies Record<string, readonly (keyof TaskConfig)[]>;

type Field = keyof typeof fields;
const editableFields = Object.keys(fields) as Field[];
type Draft = {
  latest?: TaskConfig;
  editingVersion?: number;
  edits: Partial<
    Record<
      Field,
      {
        original: string;
        patch: Partial<TaskConfig>;
      }
    >
  >;
};

function fieldValue(config: TaskConfig, field: Field) {
  return JSON.stringify(
    fields[field].map((key) => {
      switch (key) {
        case "admin_ids":
          return taskAdminIDs(config);
        case "bot_bindings":
          return config.bot_bindings ?? null;
        case "run_timeout_seconds":
          return config.run_timeout_seconds ?? 0;
        case "checks":
          return config.checks ?? [];
        case "grants":
          return (config.grants ?? []).map((grant) => ({
            ...grant,
            branches: grant.branches ?? [],
          }));
        default:
          return config[key];
      }
    }),
  );
}

function refresh(draft: Draft, latest: TaskConfig): Draft {
  if (draft.latest && latest.version <= draft.latest.version) return draft;
  const edits = { ...draft.edits };
  for (const field of editableFields) {
    const edit = edits[field];
    // The new snapshot may already contain the desired change.
    if (
      edit &&
      fieldValue(latest, field) ===
        fieldValue({ ...latest, ...edit.patch }, field)
    ) {
      delete edits[field];
    }
  }
  return { ...draft, latest, edits };
}

export function useTaskConfigDraft(config: TaskConfig | null | undefined) {
  const [state, setState] = useState<Draft>(() => ({
    latest: config ?? undefined,
    edits: {},
  }));
  const draft = config ? refresh(state, config) : state;
  if (draft !== state) setState(draft);
  const { latest, edits, editingVersion } = draft;
  const value =
    latest &&
    Object.assign(
      {},
      latest,
      ...Object.values(edits).map(({ patch }) => patch),
    );
  const conflicts = latest
    ? editableFields.filter((field) => {
        const edit = edits[field];
        return edit && edit.original !== fieldValue(latest, field);
      })
    : [];

  return {
    latest,
    value,
    conflicts,
    // Do not reapply inferred Git settings on top of a newer persisted value.
    rebased:
      !!latest &&
      editingVersion !== undefined &&
      latest.version > editingVersion,
    edit: (patch: Partial<TaskConfig>, displayed: TaskConfig) =>
      setState((old) => {
        if (!old.latest) return old;
        const currentConfig = old.latest;
        const edits = { ...old.edits };
        const value = { ...displayed, ...patch };
        for (const field of editableFields) {
          const keys = fields[field];
          if (!keys.some((key) => Object.hasOwn(patch, key))) continue;
          const current = fieldValue(currentConfig, field);
          if (current === fieldValue(value, field)) delete edits[field];
          else {
            const previous = edits[field];
            edits[field] = {
              original:
                previous?.original ??
                fieldValue(latest ?? currentConfig, field),
              patch: Object.fromEntries(keys.map((key) => [key, value[key]])),
            };
          }
        }
        return {
          ...old,
          edits,
          editingVersion:
            old.editingVersion ??
            (Object.keys(edits).length ? displayed.version : undefined),
        };
      }),
    resolve: (keepDraft: boolean) =>
      setState((old) => {
        if (old.latest !== latest || !latest) return old;
        const edits = { ...old.edits };
        for (const field of conflicts) {
          const edit = edits[field];
          if (keepDraft && edit)
            // Only accept the version the user has just viewed. A later
            // snapshot can conflict with this newly confirmed choice again.
            edits[field] = { ...edit, original: fieldValue(latest, field) };
          else delete edits[field];
        }
        return { ...old, edits };
      }),
    refresh: (latest: TaskConfig) => setState((old) => refresh(old, latest)),
    accept: (saved: TaskConfig) =>
      setState((old) => ({ latest: refresh(old, saved).latest, edits: {} })),
  };
}
