import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type FormEvent,
  type ReactNode,
} from "react";
import { createRoot } from "react-dom/client";
import {
  AudioLines,
  ChevronLeft,
  Cloud,
  Menu,
  Mic,
  PanelRightClose,
  PanelRightOpen,
  Pause,
  Pencil,
  Play,
  Square,
  Users,
  X,
} from "lucide-react";
import en from "../../locales/en.json";
import { AgentModelMenu } from "./agent-model-menu";
import { api, APIError, setCSRF } from "./api";
import { appBasePath, appURL } from "./app-path";
import { ApplicationBoundary } from "./application-boundary";
import { controlDesktopMeeting, useDesktopMeeting } from "./desktop-meetings";
import { effortLabel, type MessageKey, type Translator } from "./i18n";
import {
  MeetingAccountChanged,
  meetingDialoguePages,
  meetingIdentity,
  meetingRead,
  meetingsAPI,
  type MeetingDetailUpdate,
  type MeetingPatch,
} from "./meetings-api";
import {
  localMeetingForProject,
  matchingSegments,
  meetingDialogueSpeakerName,
  meetingDialogueSpeakerNameLimit,
  meetingSelection,
  meetingTime,
  type LocalMeetingState,
  type MeetingCollection,
  type MeetingDetail,
  type MeetingDialoguePage,
  type MeetingDialogueReview,
  type MeetingNotes,
  type MeetingNotesAgent,
  type MeetingNotesLink,
  type MeetingSuggestion,
} from "./meetings-model";
import { MeetingPlayer, type MeetingSeek } from "./meetings-player";
import type { ModelSelection } from "./model-selection";
import { parsePreferences, preferencesStorageKey } from "./preferences";
import { ProjectPluginTitle } from "./project-plugin-title";
import {
  isDesktopChat,
  isMacDesktop,
  subscribeDesktopNotifications,
  takeDesktopNotification,
} from "./runtime";
import type { Backend, Project } from "./types";
import { usePresentation } from "./use-presentation";
import "./style.css";
import "./meetings.css";

const validID = /^[A-Za-z0-9_][A-Za-z0-9_-]{7,127}$/;
const statusKeys = {
  starting: "meetings.startingMicrophone",
  recording: "meetings.statusRecording",
  paused: "meetings.statusPaused",
  stopping: "meetings.statusStopping",
  processing: "meetings.statusProcessing",
  complete: "meetings.statusComplete",
  interrupted: "meetings.statusInterrupted",
} as const satisfies Record<string, MessageKey>;
function message(t: Translator, error: unknown) {
  const value = error instanceof Error ? error.message : String(error);
  return Object.hasOwn(en, value) ? t(value as MessageKey) : value;
}

async function findMeetingProject(id: string, signal: AbortSignal) {
  const projects = await meetingRead(signal, (readSignal) =>
    api<Project[]>("/projects", undefined, readSignal),
  );
  if (!Array.isArray(projects) || projects.some((project) => typeof project?.id !== "string" || !project.id))
    throw new Error("meetings.connectionLost");
  return projects.find((project) => project.id === id);
}

const notesAgentNames = {
  codex: "Codex",
  claude: "Claude Code",
} as const satisfies Record<"codex" | "claude", string>;
function notesAgentName(backend: Backend) {
  return backend === "codex" || backend === "claude" ? notesAgentNames[backend] : undefined;
}

function usePoll<T>(
  load: (signal: AbortSignal) => Promise<T>,
  success: ((value: T) => void) | undefined,
  failure: (error: unknown) => void,
  ms: number,
  refresh: number,
  enabled = true,
) {
  const delay = useRef(ms);
  useEffect(() => { delay.current = ms; }, [ms]);
  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    let running = false;
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => {
      if (running || controller.signal.aborted) return;
      running = true;
      clearTimeout(timer);
      try {
        const result = await load(controller.signal);
        if (!controller.signal.aborted) success?.(result);
      } catch (error) {
        if (!controller.signal.aborted) failure(error);
      } finally {
        running = false;
        if (!controller.signal.aborted) timer = setTimeout(poll, delay.current);
      }
    };
    void poll();
    const wake = () => {
      if (!document.hidden) void poll();
    };
    window.addEventListener("focus", wake);
    window.addEventListener("online", wake);
    document.addEventListener("visibilitychange", wake);
    return () => {
      controller.abort();
      clearTimeout(timer);
      window.removeEventListener("focus", wake);
      window.removeEventListener("online", wake);
      document.removeEventListener("visibilitychange", wake);
    };
  }, [load, success, failure, refresh, enabled]);
}

function Page() {
  const preferenceKey =
    (appBasePath() === "/" ? "" : appBasePath()) + preferencesStorageKey;
  const [preferences, setPreferences] = useState(() => {
    try {
      return parsePreferences(localStorage.getItem(preferenceKey));
    } catch {
      return parsePreferences(null);
    }
  });
  const { t, locale } = usePresentation(preferences);
  const [binding] = useState(() => {
    const query = new URLSearchParams(location.search);
    return {
      project: query.get("project") || "",
      account: query.get("account") || "",
    };
  });
  const verifiedAccount = useRef(binding.account);
  const [data, setData] = useState<{ account: string; project: Project }>();
  const [problem, setProblem] = useState("");
  const [retry, setRetry] = useState(0);
  useEffect(() => {
    document.title = `${t("meetings.title")} · Spool`;
    const changed = (event: StorageEvent) => {
      if (event.key === preferenceKey)
        setPreferences(parsePreferences(event.newValue));
    };
    window.addEventListener("storage", changed);
    return () => window.removeEventListener("storage", changed);
  }, [preferenceKey, t]);

  const invalidate = useCallback(
    (error: unknown) => {
      if (
        error instanceof MeetingAccountChanged ||
        (error instanceof APIError && [401, 403, 404].includes(error.status))
      ) {
        setData(undefined);
        setCSRF("");
        setProblem(
          error instanceof MeetingAccountChanged
            ? t("This window belongs to another account")
            : error.status === 401
              ? t("Sign in to continue")
              : message(t, error),
        );
        return true;
      }
      return false;
    },
    [t],
  );
  useEffect(() => {
    const abort = new AbortController();
    const expired = () => {
      abort.abort();
      setData(undefined);
      setCSRF("");
      setProblem(t("Sign in to continue"));
    };
    window.addEventListener("auth-expired", expired);
    if (
      !validID.test(binding.project) ||
      (binding.account && !validID.test(binding.account))
    ) {
      setProblem(t("meetings.openFromProject"));
    } else {
      void (async () => {
        try {
          const { user: { id: account } } = await meetingIdentity(
            verifiedAccount.current,
            abort.signal,
          );
          const project = await findMeetingProject(binding.project, abort.signal);
          if (!project) throw new APIError("Project is unavailable", 404);
          await meetingIdentity(account, abort.signal);
          if (!abort.signal.aborted) {
            verifiedAccount.current = account;
            setData({ account, project });
          }
        } catch (error) {
          if (!abort.signal.aborted && !invalidate(error))
            setProblem(message(t, error));
        }
      })();
    }
    return () => {
      abort.abort();
      window.removeEventListener("auth-expired", expired);
    };
  }, [binding, invalidate, retry, t]);

  return data ? (
    <Meetings
      key={data.account + ":" + data.project.id}
      {...data}
      t={t}
      locale={locale}
      invalidate={invalidate}
    />
  ) : (
    <main className="meeting-access">
      <AudioLines size={30} aria-hidden="true" />
      <h1>{t("meetings.title")}</h1>
      <p role={problem ? "alert" : "status"}>{problem || t("Loading…")}</p>
      {problem && (
        <div className="meeting-actions">
          <button
            type="button"
            onClick={() => {
              setProblem("");
              setRetry((n) => n + 1);
            }}
          >
            {t("Retry")}
          </button>
          {!isDesktopChat() && (
            <a href={appURL("/")} target="_blank" rel="noopener">
              {t("Open workspace")}
            </a>
          )}
        </div>
      )}
    </main>
  );
}

function urlMeeting() {
  const query = new URLSearchParams(location.search);
  const id =
    query.get("meeting") ||
    (isDesktopChat() ? query.get("conversation") : null);
  return id && validID.test(id) ? id : null;
}

type SharedProps = {
  t: Translator;
  locale: string;
  invalidate(error: unknown): boolean;
};

function Meetings({
  account,
  project,
  t,
  locale,
  invalidate,
}: SharedProps & { account: string; project: Project }) {
  const host = useMemo(
    () => meetingsAPI(project.id, account),
    [project.id, account],
  );
  const [collection, setCollection] = useState<MeetingCollection>();
  const [listError, setListError] = useState("");
  const [explicit, setExplicit] = useState(urlMeeting);
  const [archive, setArchive] = useState(false);
  const [wideInspector, setWideInspector] = useState(() =>
    !matchMedia("(max-width: 940px)").matches,
  );
  const [inspectorChoice, setInspectorChoice] = useState<{
    id: string;
    open: boolean;
  }>();
  const inspectorToggle = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    const media = matchMedia("(max-width: 940px)");
    const changed = () => setWideInspector(!media.matches);
    media.addEventListener("change", changed);
    return () => media.removeEventListener("change", changed);
  }, []);
  const [refresh, setRefresh] = useState(0);
  const reload = useCallback(() => setRefresh((n) => n + 1), []);
  const [pendingAction, setPendingAction] =
    useState<Parameters<typeof controlDesktopMeeting>[0]>();
  const pending = pendingAction !== undefined;
  const openingMicrophone =
    pendingAction === "start" || pendingAction === "resume";
  const native = useDesktopMeeting(account, project.id);
  const local = localMeetingForProject(native.snapshot.state, project.id);
  const [controlError, setControlError] = useState("");
  const [confirmDiscard, setConfirmDiscard] = useState<string>();
  const controlRequest = useRef<AbortController>(null);
  useEffect(() => () => controlRequest.current?.abort(), []);

  const load = useCallback(
    async (signal: AbortSignal) => {
      await meetingIdentity(account, signal);
      const list = () => meetingRead(signal, host.list);
      try {
        return await list();
      } catch (error) {
        if (!(error instanceof APIError) || error.status !== 404) throw error;
      }
      // 先清掉远端档案和详情，再核实 404；本机录音状态由宿主单独校验。
      setCollection(undefined);
      let visible: Project | undefined;
      let supported: boolean | undefined;
      try {
        visible = await findMeetingProject(project.id, signal);
        ({ meetings_api: supported } = await meetingIdentity(account, signal));
      } catch (error) {
        if (error instanceof MeetingAccountChanged ||
            (error instanceof APIError && error.status === 401)) throw error;
        throw new Error("meetings.connectionLost");
      }
      if (!visible) throw new APIError("Project is unavailable", 404);
      if (supported !== false) {
        // 权限可能在首次 404 与项目探测之间恢复；缺少能力字段不等于不支持。
        try {
          return await list();
        } catch (error) {
          if (!(error instanceof APIError) || error.status !== 404) throw error;
        }
      }
      throw new Error(supported ? "meetings.connectionLost" : "meetings.serverUnavailable");
    },
    [host, account, project.id],
  );
  const accept = useCallback((value: MeetingCollection) => {
    setCollection(value);
    setListError("");
  }, []);
  const fail = useCallback(
    (error: unknown) => {
      if (!invalidate(error)) setListError(message(t, error));
    },
    [invalidate, t],
  );
  usePoll(load, accept, fail, 4_000, refresh);

  const select = useCallback((id: string | null, push: boolean) => {
    setExplicit(id);
    setArchive(false);
    setInspectorChoice(undefined);
    const url = new URL(location.href);
    url.searchParams.delete("conversation");
    if (id) url.searchParams.set("meeting", id);
    else url.searchParams.delete("meeting");
    window.history[push ? "pushState" : "replaceState"]({}, "", url);
  }, []);
  useEffect(() => {
    const back = () => {
      setExplicit(urlMeeting());
      setArchive(false);
      setInspectorChoice(undefined);
    };
    window.addEventListener("popstate", back);
    if (!isDesktopChat())
      return () => window.removeEventListener("popstate", back);
    const receive = () => {
      const target = takeDesktopNotification();
      if (!target || target.user !== account) return;
      const query = new URL(target.url, location.origin).searchParams;
      const meeting = query.get("meeting");
      if (
        query.get("project") === project.id &&
        meeting &&
        validID.test(meeting)
      )
        select(meeting, false);
    };
    const off = subscribeDesktopNotifications(receive);
    receive();
    return () => {
      off();
      window.removeEventListener("popstate", back);
    };
  }, [account, project.id, select]);

  const list = collection?.meetings ?? [];
  const id = meetingSelection(explicit, local, list);
  const capture = local && (!collection || (local.id ?? "") === id) ? local : undefined;
  const inspectorID = collection ? id : undefined;
  const inspector = !!inspectorID && !archive &&
    (inspectorChoice?.id === inspectorID ? inspectorChoice.open : wideInspector);
  const floatingInspector = inspector && !wideInspector;
  function closeInspector() {
    if (!inspectorID) return;
    setInspectorChoice({ id: inspectorID, open: false });
    inspectorToggle.current?.focus();
  }
  const readOnly =
    (collection?.can_manage_recordings ?? project.can_create) === false;
  const discardLabel = t("meetings.discardLocalRecording");
  const archiveLabel = t("meetings.archive");
  const recordLabel = t("meetings.record");
  const localStatus = local && t(statusKeys[local.status]);
  async function control(action: Parameters<typeof controlDesktopMeeting>[0]) {
    if (controlRequest.current || (action === "start" && !collection?.can_record)) return;
    const request = new AbortController();
    controlRequest.current = request;
    setPendingAction(action);
    setControlError("");
    try {
      const state = await controlDesktopMeeting(
        action,
        project.id,
        account,
        action === "start"
          ? `${t("meetings.meeting")} · ${new Date().toLocaleString(locale)}`
          : undefined,
        request.signal,
        action === "discard" ? confirmDiscard : undefined,
      );
      if (request.signal.aborted) return;
      native.accept(state);
      if (action === "start" && state.state?.project === project.id)
        select(state.state.id ?? null, false);
      if (action === "discard") setConfirmDiscard(undefined);
    } catch (error) {
      if (!request.signal.aborted) setControlError(message(t, error));
    } finally {
      controlRequest.current = null;
      if (!request.signal.aborted) {
        setPendingAction(undefined);
        native.reload();
        reload();
      }
    }
  }

  return (
    <div
      className={`meeting-room${archive && collection ? " meeting-show-archive" : ""}`}
      onKeyDown={(event) => {
        if (floatingInspector && event.key === "Escape" && !event.defaultPrevented &&
            !(event.target instanceof Element && event.target.closest("dialog"))) {
          event.preventDefault();
          closeInspector();
        }
      }}
    >
      <header className="meeting-toolbar">
        <div className="meeting-brand">
          <button
            className="meeting-mobile-archive"
            type="button"
            aria-label={archiveLabel}
            title={archiveLabel}
            aria-expanded={archive && !!collection}
            aria-controls="meeting-archive"
            disabled={!collection}
            onClick={() => setArchive(!archive)}
          >
            {archive ? (
              <ChevronLeft size={17} aria-hidden="true" />
            ) : (
              <Menu size={17} aria-hidden="true" />
            )}
          </button>
          <AudioLines
            size={19}
            className="meeting-brand-mark"
            aria-hidden="true"
          />
          <ProjectPluginTitle
            feature={t("meetings.title")}
            project={project.name}
          />
        </div>
        {local && !capture && (
          <button
            type="button"
            aria-label={localStatus}
            title={localStatus}
            onClick={() => select(local.id ?? null, true)}
          >
            {local.status === "paused" ? (
              <Pause size={15} aria-hidden="true" />
            ) : (
              <AudioLines size={15} aria-hidden="true" />
            )}
            <span>{localStatus}</span>
          </button>
        )}
        {native.snapshot.supported && !local && (
          <button
            className="meeting-record"
            type="button"
            aria-label={recordLabel}
            title={recordLabel}
            disabled={
              pending || !collection?.can_record || !!native.snapshot.state
            }
            onClick={() => void control("start")}
          >
            <Mic size={15} aria-hidden="true" />
            <span>{recordLabel}</span>
          </button>
        )}
        {inspectorID && (
          <button
            ref={inspectorToggle}
            className="meeting-inspector-toggle"
            type="button"
            aria-label={t("meetings.details")}
            title={t("meetings.details")}
            aria-controls="meeting-inspector"
            aria-expanded={inspector}
            onClick={() => {
              setArchive(false);
              setInspectorChoice({ id: inspectorID, open: !inspector });
            }}
          >
            {inspector ? <PanelRightClose size={17} aria-hidden="true" /> : <PanelRightOpen size={17} aria-hidden="true" />}
          </button>
        )}
      </header>
      <aside
        id="meeting-archive"
        className="meeting-archive"
        aria-label={archiveLabel}
      >
        <h2>{archiveLabel}</h2>
        {list.map((meeting) => (
          <button
            key={meeting.id}
            type="button"
            aria-current={meeting.id === id ? "true" : undefined}
            onClick={() => select(meeting.id, true)}
          >
            <AudioLines size={14} aria-hidden="true" />
            <strong>{meeting.title || t("meetings.meeting")}</strong>
            <span>
              {new Date(meeting.created_at).toLocaleDateString(locale)}
              <span> · </span>
              {meetingTime(
                local?.id === meeting.id
                  ? local.elapsed_ms
                  : meeting.duration_ms,
              )}
            </span>
            <small>
              {t(
                local?.id === meeting.id
                  ? statusKeys[local.status]
                  : meeting.stale
                    ? "meetings.stale"
                    : statusKeys[meeting.status],
              )}
            </small>
          </button>
        ))}
        {collection && !list.length && <p>{t("meetings.empty")}</p>}
        {!collection && !listError && <p role="status">{t("Loading…")}</p>}
        {collection && listError && <p role="status">{t("meetings.connectionLost")}</p>}
      </aside>
      <main className="meeting-detail">
        {native.snapshot.supported &&
          !local &&
          (native.snapshot.state || collection?.can_record === false) && (
            <p className="meeting-notice" role="status">
              {t(
                readOnly
                  ? "Read-only"
                  : native.snapshot.state
                    ? "meetings.recordingUnavailable"
                    : "meetings.asrUnavailable",
              )}
            </p>
          )}
        {(openingMicrophone || capture?.status === "starting") && (
          <p className="meeting-notice" role="status">
            {t(
              isMacDesktop()
                ? "meetings.waitingForMicrophone"
                : "meetings.startingMicrophone",
            )}
          </p>
        )}
        {controlError && !confirmDiscard && (
          <p className="meeting-notice error" role="alert">
            {controlError}
          </p>
        )}
        {capture && capture.status !== "starting" && (
          <div inert={floatingInspector || undefined}>
            <Capture
              state={capture}
              pending={pending}
              onControl={control}
              onDiscard={() => {
                setControlError("");
                setConfirmDiscard(capture.local_id);
              }}
              t={t}
            />
          </div>
        )}
        {confirmDiscard && (
          <ReviewDialog
            title={discardLabel}
            action={discardLabel}
            description="meeting-discard-disclosure"
            canSubmit={native.snapshot.state?.local_id === confirmDiscard}
            busy={pending}
            error={controlError}
            t={t}
            close={() => {
              setConfirmDiscard(undefined);
              setControlError("");
            }}
            submit={() => void control("discard")}
          >
            <p id="meeting-discard-disclosure">
              {t("meetings.discardLocalRecordingConfirm")}
            </p>
          </ReviewDialog>
        )}
        {!collection && (
          <div className="meeting-notice" role={listError ? "alert" : "status"}>
            {listError || t("Loading…")}
            {listError && <div className="meeting-actions"><button type="button" onClick={reload}>{t("Retry")}</button></div>}
          </div>
        )}
        {collection && id ? (
          <Detail
            key={id}
            id={id}
            capture={capture}
            projectName={project.name}
            inspector={inspector}
            floatingInspector={floatingInspector}
            closeInspector={closeInspector}
            host={host}
            refresh={refresh}
            reload={reload}
            t={t}
            locale={locale}
            invalidate={invalidate}
          />
        ) : capture?.status === "recording" || capture?.status === "paused" ? (
          <MicrophoneLevel waveform={capture.waveform} t={t} />
        ) : collection && (
          <div className="meeting-empty">
            <AudioLines size={30} aria-hidden="true" />
            <h1>{t("meetings.title")}</h1>
            <p>
              {t(
                collection?.meetings?.length === 0
                  ? "meetings.empty"
                  : "meetings.selectMeeting",
              )}
            </p>
          </div>
        )}
      </main>
    </div>
  );
}

function Capture({
  state,
  pending,
  onControl,
  onDiscard,
  t,
}: {
  state: LocalMeetingState;
  pending: boolean;
  onControl(action: "pause" | "resume" | "stop" | "retry"): void;
  onDiscard(): void;
  t: Translator;
}) {
  return (
    <section
      className="meeting-capture"
      aria-label={t(statusKeys[state.status])}
    >
      <div className="meeting-capture-progress">
        <strong>
          <Mic size={15} aria-hidden="true" />
          {t(statusKeys[state.status])}
        </strong>
        <div className="meeting-capture-clock">
          <span>{t("meetings.recordedTime")}</span>
          <time>{meetingTime(state.elapsed_ms)}</time>
        </div>
        <span>
          {t("meetings.uploaded")} {meetingTime(state.uploaded_ms)}
        </span>
        {state.pending_ms > 0 && (
          <span>
            {t("meetings.pending")} {meetingTime(state.pending_ms)}
          </span>
        )}
        {state.error && (
          <p role="status">
            {message(t, state.error)}{" "}
            {state.pending_ms > 0 && t("meetings.savedLocally")}
          </p>
        )}
        {(state.can_retry || state.can_discard) && (
          <div className="meeting-actions">
            {state.can_retry && (
              <button
                type="button"
                disabled={pending}
                onClick={() => onControl("retry")}
              >
                {t("Retry")}
              </button>
            )}
            {state.can_discard && (
              <button type="button" disabled={pending} onClick={onDiscard}>
                {t("meetings.discardLocalRecording")}
              </button>
            )}
          </div>
        )}
      </div>
      {state.status !== "stopping" && (
        <div className="meeting-capture-controls">
          <button
            type="button"
            disabled={pending}
            onClick={() =>
              onControl(state.status === "paused" ? "resume" : "pause")
            }
          >
            {state.status === "paused" ? (
              <Play
                size={15}
                fill="currentColor"
                strokeWidth={0}
                aria-hidden="true"
              />
            ) : (
              <Pause
                size={15}
                fill="currentColor"
                strokeWidth={0}
                aria-hidden="true"
              />
            )}
            {t(
              state.status === "paused" ? "meetings.resume" : "meetings.pause",
            )}
          </button>
          <button
            className="meeting-record"
            type="button"
            disabled={pending}
            onClick={() => onControl("stop")}
          >
            <Square size={15} fill="currentColor" aria-hidden="true" />
            {t("meetings.stop")}
          </button>
        </div>
      )}
    </section>
  );
}

const microphoneBars = 40;

function MicrophoneLevel({
  waveform,
  t,
}: {
  waveform?: number[];
  t: Translator;
}) {
  const samples = waveform?.slice(-microphoneBars) ?? [];
  const padding = microphoneBars - samples.length;
  return (
    <figure
      className="meeting-microphone-level"
      aria-labelledby="meeting-microphone-label"
    >
      <figcaption id="meeting-microphone-label">
        {t("meetings.microphoneLevel")}
      </figcaption>
      <div className="meeting-microphone-bars" aria-hidden="true">
        {samples.map((sample, i) => {
          const level = Number.isFinite(sample)
            ? Math.max(0, Math.min(100, sample))
            : 0;
          const column = padding + i + 1;
          return (
            <i
              key={column}
              style={{ gridColumn: column, height: `max(2px, ${level}%)` }}
            />
          );
        })}
      </div>
    </figure>
  );
}

function MeetingInspector({ floating, close, t, children }: {
  floating: boolean;
  close(): void;
  t: Translator;
  children: ReactNode;
}) {
  const closeButton = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (floating) closeButton.current?.focus({ preventScroll: true });
  }, [floating]);
  return (
    <>
      {floating && <div className="meeting-inspector-shade" aria-hidden="true" onClick={close} />}
      <aside
        id="meeting-inspector"
        className={`meeting-inspector${floating ? " meeting-inspector-drawer" : ""}`}
        aria-label={t("meetings.details")}
      >
        {floating && (
          <div className="meeting-inspector-heading">
            <h2>{t("meetings.details")}</h2>
            <button ref={closeButton} type="button" aria-label={t("Close sidebar")} onClick={close}>
              <X size={17} aria-hidden="true" />
            </button>
          </div>
        )}
        {children}
      </aside>
    </>
  );
}

function Detail({
  id,
  capture,
  projectName,
  inspector,
  floatingInspector,
  closeInspector,
  host,
  refresh,
  reload,
  t,
  locale,
  invalidate,
}: SharedProps & {
  id: string;
  capture?: LocalMeetingState;
  projectName: string;
  inspector: boolean;
  floatingInspector: boolean;
  closeInspector(): void;
  host: ReturnType<typeof meetingsAPI>;
  refresh: number;
  reload(): void;
}) {
  const [snapshot, setSnapshot] = useState<MeetingDetailUpdate>();
  const detail = snapshot?.detail;
  const reader = useMemo(() => host.detail(id), [host, id]);
  const [loadError, setLoadError] = useState("");
  const [editError, setEditError] = useState("");
  const [notesLink, setNotesLink] = useState<
    MeetingNotesLink & { replaces?: string }
  >();
  const [notesChoice, setNotesChoice] = useState<{ chatID?: string }>();
  const [notesResult, setNotesResult] = useState<MeetingNotes>();
  const [notesError, setNotesError] = useState("");
  const [deniedNotesID, setDeniedNotesID] = useState<string>();
  const [draft, setDraft] = useState<{
    key: string;
    chatID: string;
    index: number;
    suggestion: MeetingSuggestion;
  }>();
  const [savedDrafts, setSavedDrafts] = useState<Set<string>>(() => new Set());
  const [busy, setBusy] = useState(false);
  const mutation = useRef<AbortController>(null);
  const [position, setPosition] = useState(0);
  const [seek, setSeek] = useState<MeetingSeek>();
  const monitoring =
    capture?.status === "recording" || capture?.status === "paused";
  useEffect(() => {
    if (monitoring) {
      setPosition(0);
      setSeek(undefined);
    }
  }, [monitoring]);
  const [search, setSearch] = useState("");
  const [speaker, setSpeaker] = useState("");
  const [tab, setTab] = useState<"transcript" | "dialogue" | "notes" | "tasks">(
    "transcript",
  );
  const [editor, setEditor] = useState<{
    label: string;
    value: string;
    maxBytes: number;
    patch: (value: string) => MeetingPatch;
  }>();
  function openEditor(value: NonNullable<typeof editor>) {
    setEditError("");
    setEditor(value);
  }
  function closeEditor() {
    setEditor(undefined);
    setEditError("");
  }
  useEffect(() => () => mutation.current?.abort(), []);
  const accept = useCallback((update: MeetingDetailUpdate) => {
    const value = update.detail;
    setSnapshot(update);
    setNotesLink((link) =>
      value.notes_chat_id && value.notes_chat_id !== link?.replaces
        ? undefined
        : link,
    );
    setLoadError("");
  }, []);
  const load = useCallback(
    (signal: AbortSignal) => reader.poll(signal, accept),
    [reader, accept],
  );
  const fail = useCallback(
    (error: unknown) => {
      if (error instanceof APIError && error.status === 404) {
        reader.reset();
        setSnapshot(undefined);
        setLoadError(message(t, error));
      } else if (invalidate(error)) reader.reset();
      else setLoadError(message(t, error));
    },
    [invalidate, reader, t],
  );
  usePoll(
    load,
    undefined,
    fail,
    detail?.status === "recording" || detail?.status === "processing"
      ? 2_200
      : 5_000,
    refresh,
  );
  const detailChatID = detail?.notes_chat_id;
  // POST 结果比尚未跟上的详情轮询更新，但随后由服务端详情确认新链接。
  const pendingLink =
    notesLink && (!detailChatID || detailChatID === notesLink.replaces)
      ? notesLink
      : undefined;
  const chatID = pendingLink?.notes_chat_id || detailChatID;
  const notesDenied = !!chatID && deniedNotesID === chatID;
  const notes =
    !notesDenied && notesResult?.notes_chat_id === chatID
      ? notesResult
      : undefined;
  const activeDraft =
    draft?.chatID === chatID && draft && !notes?.saved_drafts?.[draft.index]
      ? draft
      : undefined;
  const notesFailed =
    !!notes && ["failed", "stopped", "interrupted"].includes(notes.status);
  const loadNotes = useCallback(
    (signal: AbortSignal) =>
      chatID ? host.notesResult(id, signal) : Promise.resolve(undefined),
    [chatID, host, id],
  );
  const acceptNotes = useCallback(
    (value: MeetingNotes | undefined) => {
      setNotesResult(value);
      if (value && value.notes_chat_id === chatID) setDeniedNotesID(undefined);
      setNotesError("");
    },
    [chatID],
  );
  const failNotes = useCallback(
    (error: unknown) => {
      if (
        error instanceof APIError &&
        (error.status === 404 || error.status === 403)
      ) {
        setDeniedNotesID(chatID);
        setNotesResult(undefined);
        setDraft(undefined);
        setNotesChoice(undefined);
      }
      setNotesError(message(t, error));
    },
    [chatID, t],
  );
  const notesPending =
    chatID &&
    (!notes || notes.status === "ready" || notes.status === "running");
  usePoll(
    loadNotes,
    acceptNotes,
    failNotes,
    notesPending ? 2_200 : 6_000,
    refresh,
  );

  async function edit(run: (signal: AbortSignal) => Promise<void>) {
    if (mutation.current) return false;
    const work = new AbortController();
    mutation.current = work;
    setBusy(true);
    setEditError("");
    try {
      await run(work.signal);
      return !work.signal.aborted;
    } catch (error) {
      if (
        !work.signal.aborted &&
        !(error instanceof MeetingAccountChanged && invalidate(error))
      )
        setEditError(message(t, error));
      return false;
    } finally {
      mutation.current = null;
      if (!work.signal.aborted) {
        setBusy(false);
        reload();
      }
    }
  }
  const patch = (values: MeetingPatch, close = false) =>
    edit(async (signal) => {
      await host.patch(id, values, signal);
      if (!signal.aborted && close) closeEditor();
    });
  const loadNotesAgents = useCallback(
    (signal: AbortSignal) => host.notesAgents(id, signal),
    [host, id],
  );
  const handleNotesAgentsFailure = useCallback(
    (error: unknown) => {
      if (error instanceof APIError && [403, 404].includes(error.status)) {
        // 会议权限变化不等于项目不可访问。只刷新会议数据，在对话框显示错误。
        reload();
        return false;
      }
      return invalidate(error);
    },
    [invalidate, reload],
  );
  const generateNotes = (selection: ModelSelection) =>
    edit(async (signal) => {
      const result = await host.notes(id, selection, signal, notesChoice?.chatID);
      if (!signal.aborted) {
        setNotesLink({ ...result, replaces: chatID });
        setNotesResult(undefined);
        setNotesError("");
        setSavedDrafts(new Set());
        setNotesChoice(undefined);
      }
    });
  const canEditDraft = notes?.can_edit === true;
  const saveDraft = (values: MeetingSuggestion) =>
    canEditDraft &&
    activeDraft &&
    !savedDrafts.has(activeDraft.key) &&
    edit(async (signal) => {
      await host.saveDraft(id, activeDraft.chatID, activeDraft.index, values, signal);
      if (!signal.aborted) {
        setSavedDrafts((old) => new Set([...old, activeDraft.key]));
        setDraft(undefined);
      }
    });

  if (!detail)
    return (
      <>
        {monitoring && <MicrophoneLevel waveform={capture?.waveform} t={t} />}
        <p className="meeting-notice" role={loadError ? "alert" : "status"}>
          {loadError || t("Loading…")}
        </p>
        {inspector && (
          <MeetingInspector floating={floatingInspector} close={closeInspector} t={t}>
            <p role="status">{loadError || t("Loading…")}</p>
          </MeetingInspector>
        )}
      </>
    );
  const speakers = detail.speakers ?? {};
  const knownSpeakers = Object.entries(speakers);
  const segments = detail.segments ?? [];
  const filtered = matchingSegments(segments, search, speaker, locale);
  const active = segments.find(
    (segment) => position >= segment.start_ms && position < segment.end_ms,
  );
  const notesText = notes?.notes;
  const suggestions = notes?.task_suggestions ?? [];
  const canGenerate =
    (!chatID || notesFailed) &&
    detail.can_manage &&
    detail.status === "complete" &&
    segments.some((segment) => segment.text.trim());
  const notesAction = t(
    notesFailed ? "meetings.retryNotes" : "meetings.generateNotes",
  );
  const chatLink =
    !notesDenied &&
    chatID &&
    validID.test(chatID) &&
    (detailChatID === chatID || notes)
      ? appURL("/") + "?" + new URLSearchParams({ chat: chatID })
      : "";
  const notesBackend = notes?.backend ?? pendingLink?.backend;
  const notesModel = notes?.model ?? pendingLink?.model;
  const notesEffort = notes?.reasoning_effort ?? pendingLink?.reasoning_effort;
  const notesInput = notes?.input_source;
  const notesInputLabel = notesInput === "dialogue"
    ? "meetings.notesInputDialogue"
    : notesInput === "transcript"
      ? "meetings.notesInputTranscript"
      : notesInput === "transcript_fallback"
        ? "meetings.notesInputTranscriptFallback"
        : undefined;
  const notesStatus =
    notesError ||
    (notesPending
      ? t("meetings.notesRunning")
      : notesFailed
        ? t("meetings.notesFailed")
        : "");
  const showNotesChooser =
    notesChoice && notesChoice.chatID === chatID && canGenerate;
  const notesFooter = (
    <>
      {notesInputLabel && <p className="meeting-muted">{t(notesInputLabel)}</p>}
      {notesBackend &&
        notesAgentName(notesBackend) &&
        notes?.status === "completed" && (
          <p className="meeting-muted">
            {t("meetings.notesGeneratedBy", {
              agent: [
                notesAgentName(notesBackend),
                notesModel,
                notesEffort && effortLabel(notesEffort, t),
              ].filter(Boolean).join(" · "),
            })}
          </p>
        )}
      <div className="meeting-actions">
        {chatLink && (
          <a
            className="meeting-link-button"
            href={chatLink}
            target="_blank"
            rel="noopener"
          >
            {t("meetings.openNotesChat")}
          </a>
        )}
        {canGenerate && (
          <button
            type="button"
            disabled={busy}
            onClick={() => {
              setEditError("");
              setNotesChoice({ chatID });
            }}
          >
            {notesAction}
          </button>
        )}
      </div>
    </>
  );
  return (
    <>
      <div className="meeting-title-row" inert={floatingInspector || undefined}>
        <div>
          <h1>{detail.title || t("meetings.meeting")}</h1>
          <p>
            {new Date(detail.created_at).toLocaleString(locale)} ·{" "}
            {t(capture ? statusKeys[capture.status] : detail.stale ? "meetings.stale" : statusKeys[detail.status])}
          </p>
        </div>
        {detail.can_manage && (
          <button
            type="button"
            aria-label={t("meetings.editTitle")}
            title={t("meetings.editTitle")}
            disabled={busy}
            onClick={() =>
              openEditor({
                label: t("meetings.editTitle"),
                value: detail.title,
                maxBytes: 512,
                patch: (title) => ({ title }),
              })
            }
          >
            <Pencil size={15} aria-hidden="true" />
          </button>
        )}
      </div>
      {loadError && (
        <p className="meeting-notice" role="status">
          {t("meetings.connectionLost")}
        </p>
      )}
      {editError &&
        !showNotesChooser &&
        !editor &&
        !(activeDraft && canEditDraft) && (
          <p className="meeting-notice error" role="alert">
            {editError}
          </p>
        )}
      <div
        className={`meeting-detail-grid${inspector && !floatingInspector ? " meeting-show-inspector" : ""}`}
      >
        <div className="meeting-material" inert={floatingInspector || undefined}>
          {monitoring ? (
            <MicrophoneLevel waveform={capture?.waveform} t={t} />
          ) : (
            <MeetingPlayer
              detail={detail}
              moreChunks={snapshot?.moreChunks}
              seek={seek}
              onPosition={setPosition}
              audioURL={(seq) => host.audio(id, seq)}
              t={t}
            />
          )}
          <nav className="meeting-tabs" aria-label={t("meetings.details")}>
            {(["transcript", "dialogue", "notes", "tasks"] as const).map((name) => (
              <button
                type="button"
                key={name}
                aria-pressed={tab === name}
                onClick={() => setTab(name)}
              >
                {t(`meetings.${name}`)}
              </button>
            ))}
          </nav>
          {tab === "transcript" && (
            <section aria-label={t("meetings.transcript")}>
              <div className="meeting-filters">
                <input
                  type="search"
                  aria-label={t("meetings.search")}
                  placeholder={t("meetings.search")}
                  value={search}
                  onChange={(event) => setSearch(event.currentTarget.value)}
                />
                {knownSpeakers.length > 0 && (
                  <select
                    aria-label={t("meetings.speakers")}
                    value={speaker}
                    onChange={(event) => setSpeaker(event.currentTarget.value)}
                  >
                    <option value="">{t("meetings.allSpeakers")}</option>
                    {knownSpeakers.map(([key, name]) => (
                      <option key={key} value={key}>
                        {name}
                      </option>
                    ))}
                  </select>
                )}
              </div>
              <ol className="meeting-transcript">
                {filtered.map((segment) => (
                  <li
                    key={segment.id}
                    aria-current={
                      active?.id === segment.id ? "true" : undefined
                    }
                  >
                    <MeetingTimestamp
                      at={segment.start_ms}
                      seek={!monitoring ? (at) => setSeek({ at }) : undefined}
                    />
                    <div>
                      <strong>
                        {(segment.speaker && speakers[segment.speaker]) || t("meetings.unknownSpeaker")}
                      </strong>
                      <p>{segment.text}</p>
                    </div>
                  </li>
                ))}
              </ol>
              {snapshot?.moreSegments && (
                <p className="meeting-muted" role="status">{t("Loading…")}</p>
              )}
              {!snapshot?.moreSegments && !filtered.length && (
                <p className="meeting-muted">
                  {t(
                    segments.length
                      ? "meetings.noMatches"
                      : "meetings.noTranscript",
                  )}
                </p>
              )}
            </section>
          )}
          {tab === "dialogue" && (
            <DialoguePane
              id={id}
              detail={detail}
              ready={!capture && detail.status === "complete"}
              host={host}
              position={position}
              seek={(at) => setSeek({ at })}
              refresh={refresh}
              loadAgents={loadNotesAgents}
              handleAgentsFailure={handleNotesAgentsFailure}
              t={t}
              invalidate={invalidate}
            />
          )}
          {tab === "notes" && (
            <section aria-label={t("meetings.notes")} className="meeting-pane">
              {notesStatus && <p role="status">{notesStatus}</p>}
              {notesText ? (
                <p className="meeting-generated-notes">{notesText}</p>
              ) : (
                !notesStatus && (
                  <p className="meeting-muted">{t("meetings.noNotes")}</p>
                )
              )}
              {notesFooter}
            </section>
          )}
          {tab === "tasks" && (
            <section aria-label={t("meetings.tasks")} className="meeting-pane">
              {notesStatus && <p role="status">{notesStatus}</p>}
              {suggestions.length ? (
                <ul className="meeting-suggestions">
                  {suggestions.map((item, i) => {
                    const suggestion = item;
                    const key = JSON.stringify([
                      chatID,
                      i,
                      suggestion.title,
                      suggestion.description ?? "",
                    ]);
                    return (
                      <li key={i}>
                        <strong>{suggestion.title}</strong>
                        {suggestion.description && (
                          <p>{suggestion.description}</p>
                        )}
                        {notes?.saved_drafts?.[i] || savedDrafts.has(key) ? (
                          <small role="status">{t("Saved")}</small>
                        ) : (
                          canEditDraft &&
                          chatID && (
                            <button
                              type="button"
                              disabled={busy}
                              onClick={() => {
                                setEditError("");
                                setDraft({ key, chatID, index: i, suggestion });
                              }}
                            >
                              {t("meetings.reviewDraft")}
                            </button>
                          )
                        )}
                      </li>
                    );
                  })}
                </ul>
              ) : (
                !notesStatus && (
                  <p className="meeting-muted">{t("meetings.noTasks")}</p>
                )
              )}
              {notesFooter}
            </section>
          )}
        </div>
        {inspector && <MeetingInspector floating={floatingInspector} close={closeInspector} t={t}>
          <section>
            <h2>
              <Users size={16} aria-hidden="true" />
              {t("meetings.speakers")}
            </h2>
            {knownSpeakers.length ? (
              <ul>
                {knownSpeakers.map(([key, name]) => (
                  <li key={key}>{name}</li>
                ))}
              </ul>
            ) : (
              <p className="meeting-muted">{t("meetings.noSpeakers")}</p>
            )}
          </section>
          <section>
            <h2>
              <Cloud size={16} aria-hidden="true" />
              {t("meetings.sync")}
            </h2>
            <dl>
              <dt>
                {t(capture ? "meetings.recordedTime" : "meetings.duration")}
              </dt>
              <dd>{meetingTime(capture?.elapsed_ms ?? detail.duration_ms)}</dd>
              <dt>{t("meetings.uploaded")}</dt>
              <dd>{meetingTime(capture?.uploaded_ms ?? detail.uploaded_ms)}</dd>
              <dt>{t("meetings.device")}</dt>
              <dd>{detail.device || "—"}</dd>
              <dt>{t("meetings.project")}</dt>
              <dd>{projectName}</dd>
            </dl>
          </section>
        </MeetingInspector>}
      </div>
      {editor && (
        <Editor
          label={editor.label}
          value={editor.value}
          maxBytes={editor.maxBytes}
          busy={busy}
          error={editError}
          t={t}
          onClose={closeEditor}
          onSave={(value) => void patch(editor.patch(value), true)}
        />
      )}
      {showNotesChooser && (
        <MeetingAgentDialog
          label={notesAction}
          load={loadNotesAgents}
          invalidate={handleNotesAgentsFailure}
          busy={busy}
          error={editError}
          t={t}
          close={() => {
            setNotesChoice(undefined);
            setEditError("");
          }}
          submit={generateNotes}
        />
      )}
      {activeDraft && canEditDraft && (
        <ReviewDialog
          title={t("meetings.reviewDraft")}
          action={t("meetings.saveDraft")}
          busy={busy}
          error={editError}
          t={t}
          close={() => {
            setDraft(undefined);
            setEditError("");
          }}
          submit={(form) => {
            const title = String(form.get("title") || "").trim();
            if (title)
              void saveDraft({
                title,
                description: String(form.get("description") || "").trim(),
              });
          }}
        >
          <label>
            {t("Title")}
            <input
              name="title"
              defaultValue={activeDraft.suggestion.title}
              disabled={busy}
              required
              autoFocus
            />
          </label>
          <label>
            {t("Description")}
            <textarea
              name="description"
              defaultValue={activeDraft.suggestion.description}
              disabled={busy}
              rows={5}
            />
          </label>
        </ReviewDialog>
      )}
    </>
  );
}

function MeetingTimestamp({ at, seek }: { at: number; seek?(at: number): void }) {
  return seek ? (
    <button type="button" className="meeting-timestamp" onClick={() => seek(at)}>
      <time>{meetingTime(at)}</time>
    </button>
  ) : (
    <time className="meeting-timestamp meeting-timestamp-static">{meetingTime(at)}</time>
  );
}

function DialoguePane({
  id, detail, ready, host, position, seek, refresh, loadAgents, handleAgentsFailure,
  t, invalidate,
}: Pick<SharedProps, "t" | "invalidate"> & {
  id: string;
  detail: MeetingDetail;
  ready: boolean;
  host: ReturnType<typeof meetingsAPI>;
  position: number;
  seek(at: number): void;
  refresh: number;
  loadAgents(signal: AbortSignal): Promise<{ agents: MeetingNotesAgent[] }>;
  handleAgentsFailure(error: unknown): boolean;
}) {
  type Snapshot = { pages: MeetingDialoguePage[]; review?: MeetingDialogueReview; reviewError: boolean };
  const snapshot = useRef<Snapshot>(null);
  const [view, setView] = useState<Snapshot>();
  const [pageCount, setPageCount] = useState(1);
  const [retry, setRetry] = useState(0);
  const [loadError, setLoadError] = useState("");
  const [dialog, setDialog] = useState<"generate" | "names">();
  const [sending, setSending] = useState(false);
  const [sendError, setSendError] = useState("");
  const mutation = useRef<AbortController>(null);
  useEffect(() => () => mutation.current?.abort(), []);

  const load = useCallback(async (signal: AbortSignal): Promise<Snapshot | undefined> => {
    if (!ready) return undefined;
    const read = (after?: number) => meetingRead(signal, (s) => host.dialogue(id, s, after));
    let head = await read();
    const previous = snapshot.current;
    let review: MeetingDialogueReview | undefined;
    let reviewError = false;
    if (head.status === "complete") {
      try {
        review = await meetingRead(signal, (s) => host.dialogueReview(id, s));
      } catch (error) {
        signal.throwIfAborted();
        if (error instanceof APIError && error.status === 401) throw error;
        reviewError = true;
        if (!(error instanceof APIError && [403, 404].includes(error.status))) review = previous?.review;
      }
      // The first page may predate a newly completed review. Fetch it again
      // before publishing the completed status and refreshed assignments.
      if (review?.status === "complete" && previous?.review?.status !== "complete") head = await read();
      if (head.status !== "complete") review = undefined;
    }
    const pages = await meetingDialoguePages(read, head, pageCount, previous?.pages, signal);
    return { pages, review, reviewError };
  }, [ready, host, id, pageCount]);
  const accept = useCallback((result: Snapshot | undefined) => {
    snapshot.current = result ?? null;
    setView(result);
    setLoadError("");
  }, []);
  const fail = useCallback((error: unknown) => {
    if (error instanceof APIError && error.status === 401 && invalidate(error)) return;
    if (error instanceof APIError && [403, 404].includes(error.status)) {
      accept(undefined);
      setDialog(undefined);
      setLoadError(t("meetings.dialogueUnavailable"));
    } else setLoadError(t("meetings.connectionLost"));
  }, [accept, invalidate, t]);
  const head = ready ? view?.pages[0] : undefined;
  const status = head?.status;
  const review = head?.status === "complete" ? view?.review : undefined;
  const pending = status === "pending" || status === "running";
  const reviewing = review?.status === "pending" || review?.status === "running";
  usePoll(load, accept, fail, pending || reviewing ? 2_200 : 6_000, refresh + retry, !sending);

  const max = head?.max_speakers ?? 0;
  const canGenerate = ready && detail.can_manage && head?.can_generate === true &&
    Number.isSafeInteger(max) && max >= 1 && (status === "idle" || status === "failed");
  const speakerCount = head?.speaker_count ?? 0;
  const initial = Number.isSafeInteger(speakerCount) && speakerCount >= 1 && speakerCount <= max
    ? speakerCount : Math.min(2, max);
  const canEditNames = status === "complete" && head?.can_edit_speaker_names === true &&
    Number.isSafeInteger(speakerCount) && speakerCount >= 1 && speakerCount <= max;
  const action = t(status === "failed" ? "meetings.dialogueRetry" : "meetings.dialogueGenerate");
  const editNamesAction = t("meetings.dialogueEditSpeakerNames");
  const limit = head?.max_duration_ms;
  const exceedsLimit = limit && detail.duration_ms > limit;
  const count = view?.pages.length ?? 0;
  const hasMore = status === "complete" && view?.pages[count - 1]?.next !== undefined;
  const segments = useMemo(() => view?.pages.flatMap((page) => page.segments) ?? [], [view]);
  const reviewTextKey = review?.status === "pending" ? "meetings.dialogueReviewPending"
    : review?.status === "running" ? "meetings.dialogueReviewRunning"
    : review?.status === "failed" ? "meetings.dialogueReviewFailed"
    : review?.status === "complete" ? "meetings.dialogueReviewComplete" : undefined;
  const reviewStatus = review?.status === "complete" && review.updated_count !== undefined
    ? t("meetings.dialogueReviewUpdated", { count: review.updated_count })
    : reviewTextKey && t(reviewTextKey);
  const statusKey = status === "pending" ? "meetings.dialoguePending"
    : status === "running" ? "meetings.dialogueRunning"
    : status === "failed" ? "meetings.dialogueFailed"
    : status === "idle" && canGenerate ? "meetings.dialogueIdle"
    : status === "idle" || !ready ? "meetings.dialogueUnavailable" : undefined;
  const detected = head?.detected_speaker_count ?? 0;
  const requested = head?.requested_speaker_count ?? 0;
  const hasSpeakerShortfall = status === "complete" && Number.isSafeInteger(detected) &&
    Number.isSafeInteger(requested) && detected > 0 && detected < requested;

  function openDialog(kind: "generate" | "names") {
    setSendError("");
    setDialog(kind);
  }

  function submit(selection: ModelSelection, form: FormData, element: HTMLFormElement) {
    const speakers = Number(form.get("speakerCount"));
    if (!head || !canGenerate || !Number.isSafeInteger(speakers) || speakers < 1 || speakers > max)
      return Promise.resolve(false);
    return saveSpeakerNames(form, element, speakers, async (names, signal) => {
      await host.generateDialogue(id, speakers, names, selection, signal);
      if (!signal.aborted) accept({
        pages: [{
          ...head, status: "pending", can_generate: false, speaker_count: speakers,
          requested_speaker_count: speakers, detected_speaker_count: undefined, segments: [], next: undefined,
        }],
        reviewError: false,
      });
    });
  }

  async function saveSpeakerNames(
    form: FormData,
    element: HTMLFormElement,
    speakers: number,
    save: (names: string[], signal: AbortSignal) => Promise<void>,
  ) {
    if (mutation.current) return;
    const fields = Array.from({ length: speakers }, (_, slot) => meetingDialogueSpeakerName(String(form.get(`speaker-${slot}`) ?? "")));
    const invalid = fields.findIndex(({ error }) => error);
    if (invalid >= 0) {
      const field = element.elements.namedItem(`speaker-${invalid}`);
      if (field instanceof HTMLTextAreaElement) {
        const disclosure = field.closest("details");
        if (disclosure) disclosure.open = true;
        field.focus();
      }
      return;
    }
    const names = fields.map(({ name }) => name);
    const controller = new AbortController();
    mutation.current = controller;
    setSending(true);
    setSendError("");
    try {
      await save(names, controller.signal);
      if (controller.signal.aborted) return false;
      setDialog(undefined);
      return true;
    } catch (error) {
      if (!controller.signal.aborted &&
          !((error instanceof MeetingAccountChanged || error instanceof APIError && error.status === 401) && invalidate(error)))
        setSendError(message(t, error));
      return false;
    } finally {
      mutation.current = null;
      if (!controller.signal.aborted) {
        setSending(false);
        setRetry((n) => n + 1);
      }
    }
  }

  return (
    <section className="meeting-pane meeting-dialogue" aria-label={t("meetings.dialogue")}>
      {!head && ready && !loadError && <p role="status">{t("Loading…")}</p>}
      {statusKey && <p className="meeting-muted" role="status">{t(statusKey)}</p>}
      {status === "idle" && !canGenerate && exceedsLimit ? (
        <p className="meeting-muted">{t("meetings.dialogueDurationLimit", { minutes: limit / 60_000 })}</p>
      ) : null}
      {(loadError || (head && view?.reviewError)) && (
        <div className="meeting-actions">
          <p role="alert">{loadError || t("meetings.connectionLost")}</p>
          <button type="button" onClick={() => setRetry((n) => n + 1)}>{t("Retry")}</button>
        </div>
      )}
      {canGenerate && (
        <div className="meeting-actions">
          <button type="button" disabled={sending} onClick={() => openDialog("generate")}>{action}</button>
        </div>
      )}
      {hasSpeakerShortfall && (
        <p className="meeting-muted" role="status">{t("meetings.dialogueSpeakerShortfall", { detected, requested })}</p>
      )}
      {reviewStatus && <p className="meeting-muted" role="status">{reviewStatus}</p>}
      {canEditNames && (
        <div className="meeting-actions">
          <button type="button" disabled={sending} onClick={() => openDialog("names")}>{editNamesAction}</button>
        </div>
      )}
      {status === "complete" && (segments.length ? (
        <ol className="meeting-transcript">
          {segments.map((segment) => (
            <li key={segment.id} aria-current={position >= segment.start_ms && position < segment.end_ms ? "true" : undefined}>
              <MeetingTimestamp at={segment.start_ms} seek={seek} />
              <div>
                <strong>{segment.speaker === -1 ? t("meetings.dialogueOverlap")
                  : segment.speaker > 0 ? head?.speaker_names?.[segment.speaker - 1] || t("meetings.dialogueSpeaker", { speaker: segment.speaker })
                  : t("meetings.unknownSpeaker")}</strong>
                <p>{segment.text}</p>
              </div>
            </li>
          ))}
        </ol>
      ) : <p className="meeting-muted">{t("meetings.dialogueEmpty")}</p>)}
      {hasMore && (
        <div className="meeting-actions">
          <button type="button" disabled={pageCount > count && !loadError} onClick={() => {
            if (pageCount > count) setRetry((n) => n + 1);
            else setPageCount(count + 1);
          }}>{t("meetings.dialogueLoadMore")}</button>
        </div>
      )}
      {dialog === "generate" && canGenerate && (
        <MeetingAgentDialog
          disclosure="dialogue"
          label={action}
          load={loadAgents}
          invalidate={handleAgentsFailure}
          busy={sending}
          error={sendError}
          t={t}
          close={() => setDialog(undefined)}
          submit={submit}
        >
          <DialogueGenerationFields max={max} initial={initial} names={head.speaker_names} busy={sending} t={t} />
        </MeetingAgentDialog>
      )}
      {dialog === "names" && canEditNames && (
        <ReviewDialog
          title={editNamesAction}
          action={t("Save")}
          busy={sending}
          error={sendError}
          t={t}
          close={() => setDialog(undefined)}
          submit={(form, element) => void saveSpeakerNames(form, element, speakerCount, async (names, signal) => {
            const result = await host.renameDialogueSpeakers(id, names, signal);
            const current = snapshot.current;
            if (!signal.aborted && current) accept({
              ...current,
              pages: [{ ...current.pages[0], speaker_names: result.speaker_names }, ...current.pages.slice(1)],
            });
          })}
        >
          <DialogueSpeakerFields count={speakerCount} initial={head.speaker_names} busy={sending} t={t} />
        </ReviewDialog>
      )}
    </section>
  );
}

function DialogueSpeakerFields({ count, initial, busy, t }: {
  count: number;
  initial?: string[];
  busy: boolean;
  t: Translator;
}) {
  const id = useId();
  const [draft, setDraft] = useState(() => initial?.slice() ?? []);
  return (
    <fieldset className="meeting-dialogue-names" disabled={busy}>
      <legend>{t("meetings.dialogueSpeakerNames")}</legend>
      <p className="meeting-muted">{t("meetings.dialogueSpeakerNameHint")}</p>
      {Array.from({ length: count }, (_, slot) => {
        const value = draft[slot] ?? "";
        const { error } = meetingDialogueSpeakerName(value);
        const errorId = `${id}-${slot}-error`;
        return (
          <div key={slot}>
            <label>
              {t("meetings.dialogueSpeaker", { speaker: slot + 1 })}
              {/* A text input silently removes pasted line breaks before validation. */}
              <textarea rows={1} name={`speaker-${slot}`} value={value}
                aria-invalid={error ? true : undefined}
                aria-describedby={error ? errorId : undefined}
                onChange={(event) => {
                  const value = event.currentTarget.value;
                  setDraft((current) => {
                    const next = current.slice();
                    next[slot] = value;
                    return next;
                  });
                }}
                onKeyDown={(event) => {
                  if (event.key === "Enter" && !event.nativeEvent.isComposing) {
                    event.preventDefault();
                    event.currentTarget.form?.requestSubmit();
                  }
                }} />
            </label>
            {error && (
              <p id={errorId} role="alert" className="meeting-dialogue-name-error">
                {error === "tooLong" ? t("meetings.dialogueSpeakerNameTooLong", { count: meetingDialogueSpeakerNameLimit })
                  : t("meetings.dialogueSpeakerNameControl")}
              </p>
            )}
          </div>
        );
      })}
    </fieldset>
  );
}

function DialogueGenerationFields({ initial, max, names, busy, t }: {
  initial: number;
  max: number;
  names?: string[];
  busy: boolean;
  t: Translator;
}) {
  const [count, setCount] = useState(initial);
  const valid = Number.isSafeInteger(count) && count >= 1 && count <= max;
  return (
    <>
      <label>
        {t("meetings.dialogueSpeakerCount")}
        <input type="number" name="speakerCount" min={1} max={max} step={1}
          value={Number.isNaN(count) ? "" : count} disabled={busy} required
          onChange={(event) => setCount(event.currentTarget.valueAsNumber)} />
      </label>
      <details className="meeting-dialogue-name-options" hidden={!valid}>
        <summary>{t("meetings.dialogueSpeakerNames")}</summary>
        <DialogueSpeakerFields count={valid ? count : 0} initial={names} busy={busy} t={t} />
      </details>
    </>
  );
}

function Editor({
  label,
  value,
  maxBytes,
  busy,
  error,
  t,
  onSave,
  onClose,
}: {
  label: string;
  value: string;
  maxBytes: number;
  busy: boolean;
  error: string;
  t: Translator;
  onSave(value: string): void;
  onClose(): void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [text, setText] = useState(value);
  const trimmed = text.trim();
  const tooLong = new TextEncoder().encode(trimmed).length > maxBytes;
  useEffect(() => {
    dialog.current?.showModal();
  }, []);
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (trimmed && !tooLong && !busy) onSave(trimmed);
  }
  return (
    <dialog
      ref={dialog}
      className="meeting-editor"
      aria-label={label}
      onCancel={(event) => {
        event.preventDefault();
        if (!busy) onClose();
      }}
    >
      <form onSubmit={submit}>
        <label>
          {label}
          <input
            name="label"
            value={text}
            onChange={(event) => setText(event.currentTarget.value)}
            autoFocus
            required
            aria-invalid={tooLong ? true : undefined}
            aria-describedby={tooLong ? "meeting-label-too-long" : undefined}
            disabled={busy}
          />
        </label>
        {tooLong ? (
          <p id="meeting-label-too-long" role="alert" className="error">
            {t("meetings.labelTooLong", { count: maxBytes })}
          </p>
        ) : (
          error && (
            <p role="alert" className="error">
              {error}
            </p>
          )
        )}
        <div className="meeting-actions">
          <button type="button" disabled={busy} onClick={onClose}>
            {t("Cancel")}
          </button>
          <button disabled={busy || tooLong || !trimmed}>{t("Save")}</button>
        </div>
      </form>
    </dialog>
  );
}

function MeetingAgentDialog({
  label,
  load,
  invalidate,
  busy,
  error,
  t,
  close,
  submit,
  disclosure = "notes",
  children,
}: {
  label: string;
  load(signal: AbortSignal): Promise<{ agents: MeetingNotesAgent[] }>;
  invalidate(error: unknown): boolean;
  busy: boolean;
  error: string;
  t: Translator;
  close(): void;
  submit(selection: ModelSelection, form: FormData, element: HTMLFormElement): Promise<boolean | undefined>;
  disclosure?: "notes" | "dialogue";
  children?: ReactNode;
}) {
  const [choice, setChoice] = useState<ModelSelection>();
  const [available, setAvailable] = useState<MeetingNotesAgent[]>();
  const [failed, setFailed] = useState(false);
  const [retry, setRetry] = useState(0);
  function reload() {
    setChoice(undefined);
    setAvailable(undefined);
    setFailed(false);
    setRetry((n) => n + 1);
  }
  useEffect(() => {
    const request = new AbortController();
    void (async () => {
      try {
        const { agents } = await load(request.signal);
        if (!request.signal.aborted)
          setAvailable(
            (["codex", "claude"] as const).flatMap((backend) => {
              const agent = Array.isArray(agents) && agents.find((agent) =>
                agent?.backend === backend && agent.enabled === true &&
                agent.installed === true && agent.catalog &&
                typeof agent.catalog === "object" && !Array.isArray(agent.catalog),
              );
              // A backend-only response predates model selection. Allow a CLI
              // default only when the server confirms this Agent's catalog.
              if (!agent) return [];
              const models = agent.catalog.models;
              if (models == null) return [agent];
              if (!Array.isArray(models)) return [];
              const valid = models.filter((model) =>
                typeof model?.model === "string" && model.model.length > 0 &&
                typeof model.displayName === "string",
              );
              return models.length && !valid.length
                ? []
                : [{ ...agent, catalog: { ...agent.catalog, models: valid } }];
            }),
          );
      } catch (error) {
        if (!request.signal.aborted && !invalidate(error)) setFailed(true);
      }
    })();
    return () => request.abort();
  }, [load, invalidate, retry]);

  const description = `meeting-${disclosure}-disclosure`;
  return (
    <ReviewDialog
      title={label}
      action={label}
      description={description}
      canSubmit={!!choice}
      busy={busy}
      error={error}
      t={t}
      close={close}
      submit={async (form, element) => {
        if (choice && (await submit(choice, form, element)) === false) reload();
      }}
    >
      <p id={description} aria-live="polite">
        {choice
          ? t(`meetings.${disclosure}SendTo`, { agent: notesAgentName(choice.backend) || choice.backend })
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
            onChange={setChoice}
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

function ReviewDialog({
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

createRoot(document.getElementById("root")!).render(
  <ApplicationBoundary>
    <Page />
  </ApplicationBoundary>,
);
