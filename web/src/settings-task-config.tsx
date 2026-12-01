import { CheckSettings } from "./taskflow/config-fields";
import { useState } from "react";
import { Card, Row, TextField, Toggle, type PageProps } from "./settings-ui";
import type { ManagedProject } from "./settings-client";
import type { TaskConfig } from "./taskflow/types";
import { userName } from "./user-name";

export function ProjectTaskSettings({
  project,
  data,
  run,
  t,
}: PageProps & { project: ManagedProject }) {
  const [draft, setDraft] = useState<TaskConfig>(
    project.task_config || {
      project_id: project.id,
      version: 0,
      owner_id: "",
      remote: "origin",
      upstream: "refs/heads/main",
      target: "refs/heads/main",
      work_bot: "",
      review_bot: "",
      merge_bot: "",
      review_policy: "human",
      max_review_cycles: 3,
      checks: [],
      grants: [],
    },
  );
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const change = (patch: Partial<TaskConfig>) =>
    setDraft((old) => ({ ...old, ...patch }));
  return (
    <Card title={t("Task settings")}>
      <Row title={t("Task administrator")}>
        <select
          aria-label={t("Task administrator")}
          value={draft.owner_id}
          onChange={(e) => change({ owner_id: e.target.value })}
        >
          <option value="">{t("Select a person")}</option>
          {data.users
            .filter((u) => !u.disabled && project.members.includes(u.id))
            .map((u) => (
              <option key={u.id} value={u.id}>
                {userName(u)}
              </option>
            ))}
        </select>
      </Row>
      <TextField
        title={t("Remote")}
        value={draft.remote}
        onChange={(remote) => change({ remote })}
      />
      <TextField
        title={t("Upstream branch")}
        value={draft.upstream}
        onChange={(upstream) => change({ upstream })}
      />
      <TextField
        title={t("Target branch")}
        value={draft.target}
        onChange={(target) => change({ target })}
      />
      <TextField
        title={t("Run time limit (seconds)")}
        value={String(draft.run_timeout_seconds || 3600)}
        onChange={(value) => change({ run_timeout_seconds: Number(value) })}
      />
      {data.users
        .filter(
          (u) =>
            !u.disabled &&
            project.members.includes(u.id) &&
            u.id !== draft.owner_id,
        )
        .map((u) => {
          const grant = draft.grants.find((g) => g.user_id === u.id) || {
            user_id: u.id,
            edit: false,
            review: false,
            branches: [],
          };
          const update = (v: Partial<typeof grant>) =>
            change({
              grants: [
                ...draft.grants.filter((g) => g.user_id !== u.id),
                { ...grant, ...v },
              ],
            });
          return (
            <Row key={u.id} title={userName(u)} wide>
              <div>
                <label>
                  {t("Planning edit")}{" "}
                  <Toggle
                    label={`${userName(u)} · ${t("Planning edit")}`}
                    value={grant.edit}
                    onChange={(edit) => update({ edit })}
                  />
                </label>{" "}
                <label>
                  {t("Review")}{" "}
                  <Toggle
                    label={`${userName(u)} · ${t("Review")}`}
                    value={grant.review}
                    onChange={(review) => update({ review })}
                  />
                </label>
                <label>
                  {t("Allowed merge branches")}
                  <input
                    aria-label={`${userName(u)} · ${t("Allowed merge branches")}`}
                    value={grant.branches.join(", ")}
                    placeholder="refs/heads/main"
                    onChange={(e) =>
                      update({
                        branches: e.target.value
                          .split(",")
                          .map((s) => s.trim())
                          .filter(Boolean),
                      })
                    }
                  />
                </label>
              </div>
            </Row>
          );
        })}
      <CheckSettings
        value={draft.checks || []}
        onChange={(checks) => change({ checks })}
        t={t}
      />
      {error && (
        <p role="alert" className="settings-error">
          {error}
        </p>
      )}
      <button
        type="button"
        disabled={busy || !draft.owner_id}
        onClick={async () => {
          setBusy(true);
          setError("");
          try {
            const next = await run({
              kind: "save-task-config",
              task_config: draft,
            });
            const saved = next?.projects.find(
              (p) => p.id === project.id,
            )?.task_config;
            if (saved) setDraft(saved);
          } catch (e) {
            setError(String(e));
          } finally {
            setBusy(false);
          }
        }}
      >
        {t("Save task settings")}
      </button>
    </Card>
  );
}
