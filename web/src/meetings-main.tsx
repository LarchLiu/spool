import {
  useCallback,
  useEffect,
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
  meetingIdentity,
  meetingRead,
  meetingsAPI,
  type MeetingDetailUpdate,
  type MeetingPatch,
} from "./meetings-api";
import {
  localMeetingForProject,
  matchingSegments,
  meetingSelection,
  meetingTime,
  type LocalMeetingState,
  type MeetingCollection,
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
} as const satisfies Record<Backend, string>;

function usePoll<T>(
  load: (signal: AbortSignal) => Promise<T>,
  success: ((value: T) => void) | undefined,
  failure: (error: unknown) => void,
  ms: number,
  refresh: number,
) {
  const delay = useRef(ms);
  useEffect(() => { delay.current = ms; }, [ms]);
  useEffect(() => {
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
  }, [load, success, failure, refresh]);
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
  const [tab, setTab] = useState<"transcript" | "notes" | "tasks">(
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
      {notesBackend &&
        notesAgentNames[notesBackend] &&
        notes?.status === "completed" && (
          <p className="meeting-muted">
            {t("meetings.notesGeneratedBy", {
              agent: [
                notesAgentNames[notesBackend],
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
  const NEW_SPEAKER = ":new";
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
            {(["transcript", "notes", "tasks"] as const).map((name) => (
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
                    {monitoring ? (
                      <time className="meeting-timestamp meeting-timestamp-static">
                        {meetingTime(segment.start_ms)}
                      </time>
                    ) : (
                      <button
                        type="button"
                        className="meeting-timestamp"
                        onClick={() => setSeek({ at: segment.start_ms })}
                      >
                        <time>{meetingTime(segment.start_ms)}</time>
                      </button>
                    )}
                    <div>
                      {detail.can_manage ? (
                        <select
                          aria-label={t("meetings.changeSpeaker", {
                            time: meetingTime(segment.start_ms),
                          })}
                          disabled={busy}
                          value={segment.speaker || ""}
                          onChange={(event) => {
                            const key = event.currentTarget.value;
                            if (key === NEW_SPEAKER) {
                              const speakerID = Array.from(
                                crypto.getRandomValues(new Uint8Array(16)),
                                (n) => n.toString(16).padStart(2, "0"),
                              ).join("");
                              openEditor({
                                label: t("meetings.speakers"),
                                value: "",
                                maxBytes: 128,
                                patch: (value) => ({
                                  speaker_id: speakerID,
                                  speaker_name: value,
                                  segment_id: segment.id,
                                  segment_speaker: speakerID,
                                }),
                              });
                            } else
                              void patch({
                                segment_id: segment.id,
                                segment_speaker: key,
                              });
                          }}
                        >
                          <option value="">
                            {t("meetings.unknownSpeaker")}
                          </option>
                          {knownSpeakers.map(([key, name]) => (
                            <option key={key} value={key}>
                              {name}
                            </option>
                          ))}
                          <option value={NEW_SPEAKER}>
                            {t("meetings.newSpeaker")}
                          </option>
                        </select>
                      ) : (
                        <strong>
                          {(segment.speaker && speakers[segment.speaker]) ||
                            t("meetings.unknownSpeaker")}
                        </strong>
                      )}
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
                  <li key={key}>
                    {name}
                    {detail.can_manage && (
                      <button
                        type="button"
                        aria-label={t("meetings.renameSpeaker", {
                          speaker: name,
                        })}
                        title={t("meetings.renameSpeaker", { speaker: name })}
                        disabled={busy}
                        onClick={() =>
                          openEditor({
                            label: t("meetings.renameSpeaker", {
                              speaker: name,
                            }),
                            value: name,
                            maxBytes: 128,
                            patch: (value) => ({
                              speaker_id: key,
                              speaker_name: value,
                            }),
                          })
                        }
                      >
                        <Pencil size={13} aria-hidden="true" />
                      </button>
                    )}
                  </li>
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
        <NotesAgentDialog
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

function NotesAgentDialog({
  label,
  load,
  invalidate,
  busy,
  error,
  t,
  close,
  submit,
}: {
  label: string;
  load(signal: AbortSignal): Promise<{ agents: MeetingNotesAgent[] }>;
  invalidate(error: unknown): boolean;
  busy: boolean;
  error: string;
  t: Translator;
  close(): void;
  submit(selection: ModelSelection): Promise<boolean>;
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

  return (
    <ReviewDialog
      title={label}
      action={label}
      description="meeting-notes-disclosure"
      canSubmit={!!choice}
      busy={busy}
      error={error}
      t={t}
      close={close}
      submit={async () => {
        if (choice && !(await submit(choice))) reload();
      }}
    >
      <p id="meeting-notes-disclosure" aria-live="polite">
        {choice
          ? t("meetings.notesSendTo", { agent: notesAgentNames[choice.backend] })
          : t("meetings.notesConfirm")}
      </p>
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
                : "meetings.noNotesAgents",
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
  submit(form: FormData): void;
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
          if (!busy && canSubmit) submit(new FormData(event.currentTarget));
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
