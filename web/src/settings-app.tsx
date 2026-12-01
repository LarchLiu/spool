import { memo, useCallback, useEffect, useRef, useState } from "react";
import {
  ArrowLeft,
  Bot,
  Check,
  ChevronRight,
  FolderOpen,
  Info,
  Network,
  Radio,
  RefreshCw,
  Server,
  ShieldCheck,
  SlidersHorizontal,
  Users,
  Workflow,
} from "lucide-react";
import type { MessageKey } from "./i18n";
import { defaultPreferences } from "./preferences";
import { usePresentation } from "./use-presentation";
import {
  hasSettingsBridge,
  settingsCall,
  settingsCallWith,
  settingsSections,
  subscribeSettingsSection,
  subscribeSettingsVisibility,
  type SettingsSection,
  type SettingsSnapshot,
} from "./settings-client";
import {
  Hint,
  SettingsError,
  knownMessage,
  type PageProps,
  type Run,
} from "./settings-ui";
import {
  ServicePage,
  PeoplePage,
  AgentsPage,
  OnlinePage,
  NetworkPage,
  AppearancePage,
  AboutPage,
} from "./settings-pages";
import { SettingsChanges } from "./settings-changes";
import { PendingSettingsProvider } from "./settings-pending";
import { ProjectsPage } from "./settings-projects";
import { AssistantsPage } from "./settings-bots";
import { ServerTrustPage } from "./settings-federation";
import { createSettingsCommandQueue } from "./settings-autosave";
import { UpdateIndicator } from "./update-controls";
import {
  isSettingsAction,
  settingsCommandScope,
  settingsPageDataEqual,
  shareSettingsSnapshot,
} from "./settings-snapshot";

const pages = {
  Service: ServicePage,
  People: PeoplePage,
  Projects: ProjectsPage,
  Agents: AgentsPage,
  Assistants: AssistantsPage,
  Online: OnlinePage,
  Network: NetworkPage,
  Appearance: AppearancePage,
  About: AboutPage,
};
const SettingsPageBody = memo(
  function SettingsPageBody({
    section,
    ...props
  }: PageProps & { section: keyof typeof pages }) {
    const Page = pages[section];
    return <Page {...props} />;
  },
  (a, b) =>
    a.section === b.section &&
    a.run === b.run &&
    a.t === b.t &&
    settingsPageDataEqual(a.section, a.data, b.data),
);

const icons = {
  Service: Server,
  "Server trust": ShieldCheck,
  People: Users,
  Projects: FolderOpen,
  Agents: Workflow,
  Assistants: Bot,
  Online: Radio,
  Network,
  Appearance: SlidersHorizontal,
  About: Info,
};
const descriptions: Record<SettingsSection, MessageKey> = {
  Service: "Manage your local server and workspace access.",
  "Server trust": "Request and approve trust for this local server.",
  People:
    "Accounts are created here. Web clients cannot register or administer users.",
  Projects: "Local directories, project access and scheduled tasks.",
  Agents: "Your local coding tools, connected to Spool.",
  Assistants: "Manage assistants for this server and share them with projects.",
  Online: "See who is connected to your workspace.",
  Network: "Manage Spool's built-in network connections.",
  Appearance: "Make this workspace feel like yours.",
  About: "Keep Spool up to date, on your terms.",
};
export function SettingsApp() {
  const { t } = usePresentation(defaultPreferences);
  const [data, setData] = useState<SettingsSnapshot>();
  const snapshot = useRef<SettingsSnapshot>(undefined);
  const [section, setSection] = useState<SettingsSection>("Service");
  const [busy, setBusy] = useState(false);
  const [pendingScope, setPendingScope] = useState<SettingsSection>();
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [saveError, setSaveError] = useState("");
  const [saved, setSaved] = useState(false);
  const operation = useRef(false);
  const revision = useRef(0);
  const content = useRef<HTMLElement>(null);
  const available = hasSettingsBridge();
  const acceptSnapshot = useCallback((next: SettingsSnapshot) => {
    const shared = snapshot.current
      ? shareSettingsSnapshot(snapshot.current, next)
      : next;
    if (shared !== snapshot.current) {
      snapshot.current = shared;
      setData(shared);
    }
    return shared;
  }, []);
  const pollRequest = useRef(0);
  const pollAbort = useRef<AbortController | undefined>(undefined);
  const visible = useRef(true);
  const refresh = useCallback(
    async (initial = false) => {
      const generation = revision.current;
      const request = ++pollRequest.current;
      pollAbort.current?.abort();
      if (operation.current) return;
      const abort = new AbortController();
      pollAbort.current = abort;
      try {
        const next = await settingsCallWith<SettingsSnapshot>(
          { signal: abort.signal },
          "Snapshot",
        );
        if (
          abort.signal.aborted ||
          operation.current ||
          generation !== revision.current ||
          request !== pollRequest.current
        )
          return;
        acceptSnapshot(next);
        if (
          initial &&
          settingsSections.includes(next.section as SettingsSection)
        )
          setSection(next.section as SettingsSection);
      } catch (e) {
        if (initial && !abort.signal.aborted)
          setError(String(e instanceof Error ? e.message : e));
      } finally {
        if (pollAbort.current === abort) pollAbort.current = undefined;
      }
    },
    [acceptSnapshot],
  );
  useEffect(() => {
    content.current?.scrollTo(0, 0);
  }, [section]);
  useEffect(() => {
    if (!available) return;
    void refresh(true);
    const timer = setInterval(() => {
      if (visible.current && !document.hidden) void refresh();
    }, 3000);
    const visibility = subscribeSettingsVisibility((next) => {
      visible.current = next;
      if (next) void refresh();
      // The first snapshot prepares the page behind chat before it is shown.
      // Cancel later polling reads, but let this initial preload finish.
      else if (snapshot.current) pollAbort.current?.abort();
    });
    const pageVisibility = () => {
      if (document.hidden) {
        if (snapshot.current) pollAbort.current?.abort();
      } else if (visible.current) void refresh();
    };
    document.addEventListener("visibilitychange", pageVisibility);
    const unsubscribe = subscribeSettingsSection((next) => {
      setSection(next);
      setSaved(false);
      void refresh();
    });
    return () => {
      clearInterval(timer);
      pollRequest.current++;
      pollAbort.current?.abort();
      unsubscribe();
      visibility();
      document.removeEventListener("visibilitychange", pageVisibility);
    };
  }, [available, refresh]);
  useEffect(() => {
    if (!saved) return;
    const timer = setTimeout(() => setSaved(false), 2500);
    return () => clearTimeout(timer);
  }, [saved]);
  const [run] = useState<Run>((): Run => {
    const queued = createSettingsCommandQueue(
      async (command) => {
        operation.current = true;
        pollAbort.current?.abort();
        revision.current++;
        setBusy(command.kind !== "save-settings");
        setPendingScope(settingsCommandScope(command));
        setSaving(command.kind === "save-settings");
        setError("");
        if (command.kind === "save-settings") setSaveError("");
        setSaved(false);
        try {
          const next = await settingsCall<SettingsSnapshot>("Execute", command);
          const shared = acceptSnapshot(next);
          if (command.kind.startsWith("save-")) setSaved(true);
          return shared;
        } catch (e) {
          // The task settings editor owns conflict recovery and its feedback.
          if (command.kind === "save-task-config") throw e;
          const message = String(e instanceof Error ? e.message : e);
          if (command.kind === "save-settings") setSaveError(message);
          else setError(message);
        } finally {
          operation.current = false;
          setBusy(false);
          setPendingScope(undefined);
          setSaving(false);
        }
      },
      () => snapshot.current,
    );
    return async (command) => {
      if (typeof command !== "function" && isSettingsAction(command)) {
        try {
          await settingsCall<boolean>("Action", command);
          return snapshot.current;
        } catch (error) {
          setError(error instanceof Error ? error.message : String(error));
          return undefined;
        }
      }
      return queued(command);
    };
  });
  const navigate = useCallback(
    (next: SettingsSection) => {
      setSection(next);
      setSaved(false);
      setError("");
      void run({ kind: "navigate", section: next });
    },
    [run],
  );
  const props = data ? { data, run, t } : undefined;
  const shell = (
    <div className="desktop-settings-shell">
      <aside className="settings-sidebar">
        <div className="settings-sidebar-content">
          <h1>{t("Settings")}</h1>
          <nav aria-label={t("Settings")}>
            {[settingsSections.slice(0, 7), settingsSections.slice(7)].map(
              (group, index) => (
                <div className="settings-nav-group" key={index}>
                  <p>{t(index ? "Application" : "Workspace")}</p>
                  {group.map((key) => {
                    const Icon = icons[key];
                    return (
                      <button
                        key={key}
                        type="button"
                        className={section === key ? "selected" : ""}
                        aria-current={section === key ? "page" : undefined}
                        onClick={() => navigate(key)}
                        data-section={key}
                      >
                        <Icon size={17} />
                        <span>{t(key)}</span>
                        {key === "About" &&
                          data?.updates.Enabled &&
                          data.updates.Version && <UpdateIndicator t={t} />}
                        {section === key && <ChevronRight size={14} />}
                      </button>
                    );
                  })}
                </div>
              ),
            )}
          </nav>
        </div>
        <div className="settings-sidebar-bottom">
          <button
            type="button"
            className="icon"
            aria-label={t("Back to Chat")}
            title={t("Back to Chat")}
            disabled={!data}
            onClick={() => void run({ kind: "open-chat" })}
          >
            <ArrowLeft size={18} />
          </button>
          <span className="settings-sidebar-status" role="status">
            <span
              className={`settings-status-dot${data?.status.Running ? " running" : ""}`}
            />
            {t(data?.status.Running ? "Running" : "Stopped")}
          </span>
        </div>
      </aside>
      <div className="settings-main-area">
        <main ref={content} className="settings-main" id="settings-content">
          <div className="settings-page">
            <header className="settings-page-header">
              <h1>{t(section)}</h1>
              <p>{t(descriptions[section])}</p>
            </header>
            <SettingsError message={data?.message} t={t} />
            {!available ? (
              <div className="settings-notice">
                <ShieldCheck size={20} />
                <p>
                  {t(
                    "Desktop settings are only available in the Spool desktop app.",
                  )}
                </p>
              </div>
            ) : (
              <>
                <SettingsError
                  message={saveError || error}
                  t={t}
                  onDismiss={() => {
                    setSaveError("");
                    setError("");
                  }}
                >
                  {knownMessage(saveError || error, t)}
                  {!data && (
                    <button type="button" onClick={() => void refresh(true)}>
                      {t("Retry")}
                    </button>
                  )}
                </SettingsError>
                {!props ? (
                  <Hint>{t("Working…")}</Hint>
                ) : (
                  <fieldset className="settings-content">
                    {settingsSections.map((key) => (
                      <div key={key} data-page={key} hidden={section !== key}>
                        <fieldset
                          className="settings-page-controls"
                          disabled={pendingScope === key}
                          aria-busy={pendingScope === key}
                        >
                          {key === "Server trust" ? (
                            section === key && <ServerTrustPage {...props} />
                          ) : (
                            <SettingsPageBody section={key} {...props} />
                          )}
                        </fieldset>
                      </div>
                    ))}
                  </fieldset>
                )}
              </>
            )}
            <div
              role="status"
              className={`settings-save-status${saved || busy || saving ? " visible" : ""}`}
            >
              {busy || saving ? (
                <>
                  <RefreshCw size={14} className="settings-spinning" />
                  {t("Working…")}
                </>
              ) : (
                <>
                  <Check size={14} />
                  {t("Saved")}
                </>
              )}
            </div>
          </div>
        </main>
        {data && (
          <SettingsChanges data={data} run={run} t={t} disabled={busy} />
        )}
      </div>
    </div>
  );
  return (
    <PendingSettingsProvider reveal={navigate}>{shell}</PendingSettingsProvider>
  );
}
