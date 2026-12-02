import { Users } from "lucide-react";
import { useState } from "react";
import { Card, knownMessage, type PageProps } from "./settings-ui";
import {
  settingsCall,
  type ManagedProject,
  type SettingsSnapshot,
} from "./settings-client";
import { taskAdminIDs, type TaskConfig } from "./taskflow/types";
import { userName } from "./user-name";
import { ConfigSection } from "./taskflow/config-section";
import { TaskConfigFields } from "./taskflow/config-form";
import {
  taskConfigConflictMessage,
  useTaskConfigDraft,
} from "./taskflow/config-draft";
import { TaskConfigConflicts } from "./taskflow/config-conflicts";
import {
  repositoryDefaults,
  useTaskRepository,
} from "./taskflow/repository-fields";

export function ProjectTaskSettings({
  project,
  data,
  run,
  t,
}: PageProps & { project: ManagedProject }) {
  const edit = useTaskConfigDraft(
    project.task_config ?? {
      project_id: project.id,
      version: 0,
      remote: "",
      upstream: "",
      target: "",
      work_bot: "",
      review_bot: "",
      merge_bot: "",
      review_policy: "human",
      max_review_cycles: 3,
      run_timeout_seconds: 0,
      checks: [],
      grants: [],
    },
  );
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [viewedVersion, setViewedVersion] = useState<number>();
  const [staleVersion, setStaleVersion] = useState<number>();
  const viewingLatest =
    viewedVersion === edit.latest?.version && edit.conflicts.length > 0;
  const current = (viewingLatest ? edit.latest : edit.value)!;
  const repository = useTaskRepository(project.id, current.remote, true);
  const draft =
    repository.data && !viewingLatest && !edit.rebased
      ? repositoryDefaults(current, repository.data)
      : current;
  const mustRefresh =
    staleVersion !== undefined && current.version <= staleVersion;
  const members = data.users.filter(
    (u) => !u.disabled && (project.members ?? []).includes(u.id),
  );
  const memberIDs = new Set(members.map((u) => u.id));
  const adminIDs = taskAdminIDs(draft).filter((id) => memberIDs.has(id));
  const change = (patch: Partial<TaskConfig>) => edit.edit(patch, draft);
  const refresh = async () => {
    try {
      const latest = (
        await settingsCall<SettingsSnapshot>("Snapshot")
      ).projects.find((p) => p.id === project.id)?.task_config;
      if (latest) edit.refresh(latest);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };
  return (
    <Card title={t("Task settings")}>
      <div className="tf-settings-config">
        <fieldset
          className="tf-config-body"
          disabled={busy || project.archived || viewingLatest}
        >
          <ConfigSection title={t("Task administrators")} icon={Users}>
            <div className="settings-check-list">
              {members.map((u) => (
                <label key={u.id}>
                  <input
                    type="checkbox"
                    checked={adminIDs.includes(u.id)}
                    onChange={(e) =>
                      change({
                        admin_ids: e.target.checked
                          ? [...adminIDs, u.id]
                          : adminIDs.filter((id) => id !== u.id),
                      })
                    }
                  />
                  {userName(u)}
                </label>
              ))}
            </div>
          </ConfigSection>
          <TaskConfigFields
            value={draft}
            library={data.bots}
            members={members}
            repository={repository}
            onChange={change}
            t={t}
          />
        </fieldset>
        <TaskConfigConflicts
          draft={edit}
          viewingLatest={viewingLatest}
          onViewLatest={(show) =>
            setViewedVersion(show ? edit.latest?.version : undefined)
          }
          disabled={busy || project.archived || mustRefresh}
          t={t}
        />
        <div className="tf-config-footer">
          <div
            className="tf-config-feedback"
            role={error || mustRefresh ? "alert" : "status"}
          >
            {error
              ? knownMessage(error, t)
              : mustRefresh
                ? t("Task settings changed. Refresh before retrying.")
                : !edit.conflicts.length && edit.rebased
                  ? t("Task settings refreshed. Your edits are still here.")
                  : null}
          </div>
          <button
            type="button"
            className="settings-primary"
            disabled={
              busy ||
              project.archived ||
              (!mustRefresh && (!adminIDs.length || !!edit.conflicts.length))
            }
            onClick={async (event) => {
              if (busy || project.archived) return;
              if (mustRefresh) {
                setBusy(true);
                setError("");
                try {
                  await refresh();
                } finally {
                  setBusy(false);
                }
                return;
              }
              if (!adminIDs.length || edit.conflicts.length) return;
              const controls = event.currentTarget
                .closest(".tf-settings-config")!
                .querySelectorAll<HTMLInputElement | HTMLTextAreaElement>(
                  "input, textarea",
                );
              if ([...controls].some((control) => !control.reportValidity()))
                return;
              setBusy(true);
              setError("");
              try {
                const next = await run({
                  kind: "save-task-config",
                  task_config: { ...draft, admin_ids: adminIDs },
                });
                const saved = next?.projects.find(
                  (p) => p.id === project.id,
                )?.task_config;
                if (saved) edit.accept(saved);
              } catch (e) {
                const message = e instanceof Error ? e.message : String(e);
                if (message === taskConfigConflictMessage) {
                  setStaleVersion(draft.version);
                  await refresh();
                } else setError(message);
              } finally {
                setBusy(false);
              }
            }}
          >
            {mustRefresh
              ? t("Refresh")
              : busy
                ? t("Saving…")
                : t("Save task settings")}
          </button>
        </div>
      </div>
    </Card>
  );
}
