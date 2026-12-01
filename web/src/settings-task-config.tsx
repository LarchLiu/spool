import { Users } from "lucide-react";
import { useState } from "react";
import { Card, type PageProps } from "./settings-ui";
import type { ManagedProject } from "./settings-client";
import { taskAdminIDs, type TaskConfig } from "./taskflow/types";
import { userName } from "./user-name";
import { ConfigSection } from "./taskflow/config-section";
import { TaskConfigFields } from "./taskflow/config-form";
import { useTaskConfigDraft } from "./taskflow/config-draft";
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
  const current = edit.value!;
  const repository = useTaskRepository(project.id, current.remote, true);
  const draft = repository.data
    ? repositoryDefaults(current, repository.data)
    : current;
  const members = data.users.filter(
    (u) => !u.disabled && project.members.includes(u.id),
  );
  const memberIDs = new Set(members.map((u) => u.id));
  const adminIDs = taskAdminIDs(draft).filter((id) => memberIDs.has(id));
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const change = (patch: Partial<TaskConfig>) =>
    edit.edit({ ...draft, ...patch });
  return (
    <Card title={t("Task settings")}>
      <div className="tf-settings-config">
        <fieldset
          className="tf-config-body"
          disabled={busy || project.archived}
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
        <div className="tf-config-footer">
          <div className="tf-config-feedback" role={error ? "alert" : "status"}>
            {error}
          </div>
          <button
            type="button"
            className="settings-primary"
            disabled={busy || project.archived || !adminIDs.length}
            onClick={async (event) => {
              if (busy || project.archived || !adminIDs.length) return;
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
                setError(String(e));
              } finally {
                setBusy(false);
              }
            }}
          >
            {busy ? t("Saving…") : t("Save task settings")}
          </button>
        </div>
      </div>
    </Card>
  );
}
