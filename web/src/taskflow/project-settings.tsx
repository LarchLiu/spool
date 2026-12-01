import { useState } from "react";
import { TaskConfigFields } from "./config-form";
import { useTaskConfigDraft } from "./config-draft";
import { TaskConfigConflicts } from "./config-conflicts";
import { APIError, api } from "../api";
import type { Translator } from "../i18n";
import { taskAdminIDs, type TaskConfig, type Bot } from "./types";
import { useTaskData } from "./workspace";
import type { NamedPerson } from "../user-name";
import { Check, Settings2, X } from "lucide-react";
import { repositoryDefaults, useTaskRepository } from "./repository-fields";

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
    library = useTaskData<Bot[]>("/bots", account),
    members = useTaskData<NamedPerson[]>(
      `/projects/${encodeURIComponent(project)}/task-members`,
      account,
    );
  const draft = useTaskConfigDraft(config.data);
  const [error, setError] = useState(""),
    [saved, setSaved] = useState(false),
    [busy, setBusy] = useState(false),
    [viewedVersion, setViewedVersion] = useState<number>(),
    [staleVersion, setStaleVersion] = useState<number>();
  const viewingLatest =
    viewedVersion === draft.latest?.version && draft.conflicts.length > 0;
  const current = viewingLatest ? draft.latest : draft.value;
  const repository = useTaskRepository(project, current?.remote || "");
  const value =
    current && repository.data && !viewingLatest && !draft.rebased
      ? repositoryDefaults(current, repository.data)
      : current;
  const canEdit =
    !!draft.latest && taskAdminIDs(draft.latest).includes(account);
  const mustRefresh =
    staleVersion !== undefined && !!current && current.version <= staleVersion;
  const update = (patch: Partial<TaskConfig>) => {
    if (value) {
      draft.edit(patch, value);
      setSaved(false);
    }
  };
  return (
    <section className="tf-detail tf-project-settings">
      <div className="tf-config-header">
        <span className="tf-config-header-icon" aria-hidden="true">
          <Settings2 size={20} />
        </span>
        <div>
          <h2>{t("Task settings")}</h2>
          <p>{t("Configure how tasks run in this project.")}</p>
        </div>
        <button
          type="button"
          className="tf-config-close"
          aria-label={t("Close")}
          onClick={onClose}
        >
          <X size={18} />
        </button>
      </div>
      {config.error && (
        <p className="tf-error" role="alert">
          {config.error}
        </p>
      )}
      {value && (
        <form
          onSubmit={async (e) => {
            e.preventDefault();
            if (!canEdit || busy || mustRefresh || draft.conflicts.length)
              return;
            setBusy(true);
            setError("");
            setSaved(false);
            try {
              const { admin_ids: _admins, owner_id: _owner, ...input } = value;
              const next = await api<TaskConfig>(
                `/projects/${project}/task-config`,
                input,
              );
              draft.accept(next);
              setSaved(true);
              config.refresh();
            } catch (e) {
              if (e instanceof APIError && e.status === 409) {
                setStaleVersion(value.version);
                config.refresh();
              } else setError(e instanceof Error ? e.message : String(e));
            } finally {
              setBusy(false);
            }
          }}
        >
          <fieldset
            className="tf-config-body"
            disabled={!canEdit || busy || viewingLatest}
          >
            {members.error && (
              <p className="tf-error" role="alert">
                {members.error}
              </p>
            )}
            <TaskConfigFields
              value={value}
              library={library.data || []}
              members={members.data || []}
              repository={repository}
              onChange={update}
              t={t}
              moreAssistants={
                library.nextCursor && (
                  <button type="button" onClick={library.loadMore}>
                    {t("Show more")}
                  </button>
                )
              }
            />
          </fieldset>
          <TaskConfigConflicts
            draft={draft}
            viewingLatest={viewingLatest}
            onViewLatest={(show) =>
              setViewedVersion(show ? draft.latest?.version : undefined)
            }
            disabled={busy || mustRefresh}
            canResolve={canEdit}
            t={t}
          />
          <div className="tf-config-footer">
            <div
              className="tf-config-feedback"
              role={error || mustRefresh ? "alert" : "status"}
            >
              {error ||
                (mustRefresh ? (
                  t("Task settings changed. Refresh before retrying.")
                ) : !canEdit ? (
                  t("Read-only")
                ) : saved ? (
                  <>
                    <Check size={15} aria-hidden="true" />
                    {t("Saved")}
                  </>
                ) : !draft.conflicts.length && draft.rebased ? (
                  t("Task settings refreshed. Your edits are still here.")
                ) : null)}
            </div>
            {mustRefresh ? (
              <button
                type="button"
                className="tf-primary"
                disabled={!navigator.onLine}
                onClick={config.refresh}
              >
                {t("Refresh")}
              </button>
            ) : (
              <button
                className="tf-primary"
                disabled={
                  !canEdit ||
                  busy ||
                  !navigator.onLine ||
                  !!draft.conflicts.length
                }
              >
                {busy ? t("Saving…") : t("Save task settings")}
              </button>
            )}
          </div>
        </form>
      )}
    </section>
  );
}
