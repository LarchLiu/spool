import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { AgentModelMenu } from "./agent-model-menu";
import { agentName } from "./agent-presentation";
import type { Translator } from "./i18n";
import { eligibleMeetingNotesAgents, meetingConfigCatalog, meetingConfigMatches, meetingDynamicConfig, type MeetingConfigValues, type MeetingModelSelection, type MeetingWorkflow, type MeetingNotesAgent } from "./meetings-model";
import type { ModelSelection } from "./model-selection";
import type { AgentConfigSelection, Backend } from "./types";
import { useAgentConfig, type AgentConfigRequest } from "./use-agent-config";
import { useDomainPresentationScroll } from "./domain-presentation";

export function MeetingAgentDialog({
  label,
  load,
  invalidate,
  busy,
  error,
  t,
  close,
  submit,
  disclosure = "notes",
  scope,
  projectID,
  initial,
  children,
}: {
  label: string;
  scope: string;
  projectID: string;
  initial?: { backend?: Backend; model?: string; reasoning_effort?: string; config_options?: MeetingConfigValues };
  load(signal: AbortSignal, workflow?: MeetingWorkflow, values?: MeetingConfigValues): Promise<{ agents: MeetingNotesAgent[] }>;
  invalidate(error: unknown): boolean;
  busy: boolean;
  error: string;
  t: Translator;
  close(): void;
  submit(selection: MeetingModelSelection, form: FormData, element: HTMLFormElement): Promise<boolean | undefined>;
  disclosure?: "notes" | "dialogue";
  children?: ReactNode;
}) {
  const [choice, setChoice] = useState<ModelSelection | undefined>(() => initial?.backend
    ? { backend: initial.backend, model: initial.backend === "deepseek-harness" ? "" : initial.model || "",
      effort: initial.backend === "deepseek-harness" ? "" : initial.reasoning_effort || "" } : undefined);
  const [draft, setDraft] = useState<AgentConfigSelection | undefined>(() => initial?.backend === "deepseek-harness" &&
    initial.config_options && Object.keys(initial.config_options).length
    ? { backend: initial.backend, values: initial.config_options } : undefined);
  const [choiceScope, setChoiceScope] = useState(scope);
  const [choiceSource, setChoiceSource] = useState<string>();
  const [available, setAvailable] = useState<MeetingNotesAgent[]>();
  const [failed, setFailed] = useState(false);
  const [retry, setRetry] = useState(0);
  const values = useRef(draft?.values || {}); values.current = draft?.values || {};
  const adapter = useCallback<AgentConfigRequest>(async (path, body, signal) => {
    if (body !== undefined || !signal || !path.startsWith("/agents/config?")) throw new Error("Invalid meeting configuration request");
    const params = new URLSearchParams(path.slice(path.indexOf("?") + 1));
    const dependencies = JSON.parse(params.get("config_options") || "{}") as MeetingConfigValues;
    const { agents } = await load(signal, disclosure, dependencies);
    signal.throwIfAborted();
    const agent = eligibleMeetingNotesAgents(agents, disclosure).find(agent => agent.backend === params.get("backend"));
    if (!meetingDynamicConfig(agent, disclosure) || !meetingConfigCatalog(agent?.config_catalog, disclosure))
      throw new Error("Configuration not discovered yet");
    return agent.config_catalog as never;
  }, [load, disclosure]);
  const selected = available?.find(agent => agent.backend === choice?.backend);
  const dynamic = meetingDynamicConfig(selected, disclosure);
  const config = useAgentConfig({ scope, projectID, chatID: "", backend: choice?.backend || "codex",
    enabled: !!dynamic, previewEnabled: !busy, agent: selected, selection: draft,
    catalogDependencies: true, preserveDraft: true, request: adapter, onDraft: setDraft, onState: () => {},
    onUserDraft: () => { setChoiceScope(scope); setChoiceSource(undefined); } });
  // Restored values acquire the current stable source once; a later source change is never adopted implicitly.
  useEffect(() => {
    if (draft && !draft.scope && meetingConfigMatches(config.catalog, disclosure, draft.values))
      setDraft({ ...draft, scope: config.draftScope });
  }, [draft, config.catalog, config.draftScope, disclosure]);
  const catalog = meetingConfigCatalog(config.catalog, disclosure) ? config.catalog : undefined;
  useEffect(() => {
    if (choice?.backend === "deepseek-harness" && choiceScope === scope && !choiceSource &&
      meetingConfigMatches(catalog, disclosure, draft?.values || {})) setChoiceSource(catalog!.scope);
  }, [choice?.backend, choiceScope, scope, choiceSource, catalog, draft]);
  const configured = dynamic && meetingConfigMatches(catalog, disclosure, draft?.values || {}, choiceSource) &&
    catalog?.ready === true && !config.error && !config.loading && !config.selectionPending && !config.staleDraft && !config.invalidDraftIDs.length;
  const retainedConfig = !!draft && draft.backend === choice?.backend && Object.keys(draft.values).length > 0;
  const canSubmit = !!choice && !!selected && !failed && (dynamic ? configured : !retainedConfig);
  function reload() {
    // An execution/connection failure must not silently replace a custom route with Default.
    setFailed(false);
    setRetry((n) => n + 1);
    config.retry();
  }
  useEffect(() => {
    let controller: AbortController | undefined;
    let cancelled = false;
    const refresh = () => {
      if (cancelled || controller) return;
      const request = new AbortController(); controller = request;
      void load(request.signal, disclosure, values.current).then(({ agents }) => {
        if (!cancelled && !request.signal.aborted) {
          setAvailable(eligibleMeetingNotesAgents(agents, disclosure)); setFailed(false);
        }
      }).catch(error => {
        if (!cancelled && !request.signal.aborted && !invalidate(error)) setFailed(true);
      }).finally(() => { controller = undefined; });
    };
    refresh();
    window.addEventListener("focus", refresh);
    return () => { cancelled = true; controller?.abort(); window.removeEventListener("focus", refresh); };
  }, [load, invalidate, retry, disclosure]);

  const description = `meeting-${disclosure}-disclosure`;
  return (
    <ReviewDialog
      title={label}
      action={label}
      description={description}
      canSubmit={canSubmit}
      busy={busy}
      error={error || config.error || (choice && !canSubmit && !config.loading && !config.selectionPending
        ? t("Configuration not discovered yet") : "")}
      t={t}
      close={close}
      submit={async (form, element) => {
        if (canSubmit && choice && (await submit({ ...choice,
          ...(dynamic && retainedConfig ? { config_options: draft!.values } : {}) }, form, element)) === false) reload();
      }}
    >
      <p id={description} aria-live="polite">
        {choice
          ? t(`meetings.${disclosure}SendTo`, { agent: agentName(choice.backend) })
          : t(`meetings.${disclosure}Confirm`)}
      </p>
      {children}
      {available?.length ? (
        <fieldset className="meeting-notes-agents" disabled={busy}>
          <legend>{t("Choose agent and model")}</legend>
          <AgentModelMenu
            inline
            agents={available}
            selection={choice}
            t={t}
            agentConfig={dynamic ? config : undefined}
            agentConfigPreview={config.preview}
            onConfigError={() => config.retry()}
            onChange={next => {
              setChoice(next);
              if (next.backend !== "deepseek-harness" || !meetingDynamicConfig(available.find(agent => agent.backend === next.backend), disclosure))
                setDraft(undefined);
            }}
          />
        </fieldset>
      ) : failed || available ? (
        <div className="meeting-notes-agents-empty">
          <p role={failed ? "alert" : "status"}>
            {t(
              failed
                ? "meetings.loadNotesAgentsFailed"
                : disclosure === "dialogue" ? "No agents available." : "meetings.noNotesAgents",
            )}
          </p>
          <button type="button" onClick={reload}>
            {t("Retry")}
          </button>
        </div>
      ) : (
        <p role="status">{t("Loading…")}</p>
      )}
    </ReviewDialog>
  );
}

export function ReviewDialog({
  title,
  action,
  description,
  canSubmit = true,
  children,
  busy,
  error,
  t,
  close,
  submit,
}: {
  title: string;
  action: string;
  description?: string;
  canSubmit?: boolean;
  children: import("react").ReactNode;
  busy: boolean;
  error: string;
  t: Translator;
  close(): void;
  submit(form: FormData, element: HTMLFormElement): void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  useDomainPresentationScroll(dialog, ".meeting-editor", "meeting-review");
  useEffect(() => {
    dialog.current?.showModal();
  }, []);
  return (
    <dialog
      ref={dialog}
      className="meeting-editor"
      aria-labelledby="meeting-review-title"
      aria-describedby={description}
      onCancel={(event) => {
        event.preventDefault();
        if (!busy) close();
      }}
    >
      <form
        onSubmit={(event) => {
          event.preventDefault();
          if (!busy && canSubmit) submit(new FormData(event.currentTarget), event.currentTarget);
        }}
      >
        <h2 id="meeting-review-title">{title}</h2>
        {children}
        {error && (
          <p role="alert" className="error">
            {error}
          </p>
        )}
        <div className="meeting-actions">
          <button type="button" disabled={busy} onClick={close}>
            {t("Cancel")}
          </button>
          <button disabled={busy || !canSubmit}>{action}</button>
        </div>
      </form>
    </dialog>
  );
}
