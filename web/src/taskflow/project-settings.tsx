import { TaskSelect } from "./select";
import { useState } from "react";
import {
  BotBindingSettings,
  CheckSettings,
  GrantSettings,
} from "./config-fields";
import { api } from "../api";
import type { Translator } from "../i18n";
import type { TaskConfig, Bot } from "./types";
import { useTaskData } from "./workspace";

export function TaskProjectSettings({
  project,
  account,
  t,
  onClose,
}: {
  project: string;
  account: string;
  t: Translator;
  onClose: () => void;
}) {
  const config = useTaskData<TaskConfig>(
      `/projects/${project}/task-config`,
      account,
    ),
    library = useTaskData<Bot[]>("/bots", account);
  const [draft, setDraft] = useState<TaskConfig | null>(null),
    [error, setError] = useState(""),
    [busy, setBusy] = useState(false);
  const value = draft || config.data;
  const update = (patch: Partial<TaskConfig>) => {
    if (value) setDraft({ ...value, ...patch });
  };
  return (
    <section className="tf-detail tf-project-settings">
      <div className="tf-toolbar">
        <h2>{t("Task settings")}</h2>
        <button onClick={onClose}>{t("Close")}</button>
      </div>
      {(error || config.error) && <p role="alert">{error || config.error}</p>}
      {value && (
        <form
          onSubmit={async (e) => {
            e.preventDefault();
            setBusy(true);
            setError("");
            try {
              const next = await api<TaskConfig>(
                `/projects/${project}/task-config`,
                { ...value, checks: value.checks },
              );
              setDraft(next);
              config.refresh();
            } catch (e) {
              setError(e instanceof Error ? e.message : String(e));
            } finally {
              setBusy(false);
            }
          }}
        >
          <fieldset disabled={value.owner_id !== account || busy}>
            {(
              [
                ["Remote", "remote"],
                ["Upstream branch", "upstream"],
                ["Target branch", "target"],
              ] as const
            ).map(([label, key]) => (
              <label key={key}>
                {t(label)}
                <input
                  required
                  value={value[key]}
                  onChange={(e) => update({ [key]: e.target.value })}
                />
              </label>
            ))}
            {(
              [
                ["Development assistant", "work_bot", "work"],
                ["Review assistant", "review_bot", "review"],
                ["Merge assistant", "merge_bot", "merge"],
              ] as const
            ).map(([label, key, role]) => (
              <label key={key}>
                {t(label)}
                <TaskSelect
                  value={value[key]}
                  onChange={(e) => update({ [key]: e })}
                >
                  <option value="">{t("Choose an assistant")}</option>
                  {library.data
                    ?.filter(
                      (b) =>
                        !b.disabled &&
                        !b.archived &&
                        b.roles.includes(role) &&
                        (role !== "review" || b.backend === "codex"),
                    )
                    .map((b) => (
                      <option key={b.id} value={b.id}>
                        {b.name} · {b.backend} · {b.model} · v{b.version}
                      </option>
                    ))}
                </TaskSelect>
              </label>
            ))}
            {library.nextCursor && (
              <button type="button" onClick={library.loadMore}>
                {t("Show more")}
              </button>
            )}
            <BotBindingSettings
              value={value.bot_bindings}
              library={library.data || []}
              onChange={(bot_bindings) => update({ bot_bindings })}
              t={t}
            />
            <label>
              {t("Review policy")}
              <TaskSelect
                value={value.review_policy}
                onChange={(e) => update({ review_policy: e })}
              >
                <option value="human">{t("Human")}</option>
                <option value="agent">{t("Assistant")}</option>
              </TaskSelect>
            </label>
            <label>
              {t("Review cycle limit")}
              <input
                type="number"
                min={1}
                max={100}
                required
                value={value.max_review_cycles}
                onChange={(e) =>
                  update({ max_review_cycles: Number(e.target.value) })
                }
              />
            </label>
            <CheckSettings
              value={value.checks || []}
              onChange={(checks) => update({ checks })}
              t={t}
            />
            <label>
              {t("Run time limit (seconds)")}
              <input
                type="number"
                min={1}
                max={86400}
                value={value.run_timeout_seconds || 3600}
                onChange={(e) =>
                  update({ run_timeout_seconds: Number(e.target.value) })
                }
              />
            </label>
            <GrantSettings
              value={value.grants || []}
              onChange={(grants) => update({ grants })}
              t={t}
            />
            <button className="tf-primary" disabled={busy || !navigator.onLine}>
              {t("Save task settings")}
            </button>
          </fieldset>
          {value.owner_id !== account && <p>{t("Read-only")}</p>}
        </form>
      )}
    </section>
  );
}
