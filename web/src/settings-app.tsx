import { memo, useCallback, useEffect, useRef, useState } from "react";
import {
  ArrowLeft,
  Check,
  ChevronRight,
  FolderOpen,
  Info,
  Library,
  Network,
  Radio,
  RefreshCw,
  Repeat,
  Server,
  ShieldCheck,
  SlidersHorizontal,
  Sparkles,
  Users,
} from "lucide-react";
import type { MessageKey } from "./i18n";
import { defaultPreferences } from "./preferences";
import { usePresentation } from "./use-presentation";
import { useDomainPresentationScroll } from "./domain-presentation";
import {
  createSettingsPoller,
  hasSettingsBridge,
  settingsCall,
  settingsCallWith,
  settingsSectionGroups,
  settingsSections,
  settingsSectionLabel,
  subscribeSettingsSection,
  subscribeSettingsStartup,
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
import { LibraryPage } from "./settings-library";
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
  Library: LibraryPage,
  Agents: AgentsPage,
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
  "Server trust": Repeat,
  People: Users,
  Projects: FolderOpen,
  Library,
  Agents: Sparkles,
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
  Library: "Manage local MCPs and Skills, then reference them from projects.",
  Agents: "Your local coding tools, connected to Spool.",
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
  const sectionRevision = useRef(0);
  const [busy, setBusy] = useState(false);
  const [pendingScope, setPendingScope] = useState<SettingsSection>();
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [saveError, setSaveError] = useState("");
  const [saved, setSaved] = useState(false);
  const operation = useRef(false);
  const revision = useRef(0);
  const content = useRef<HTMLElement>(null);
  const surface = useRef<HTMLDivElement>(null);
  useDomainPresentationScroll(
    surface,
    ".settings-main, .settings-sidebar-content",
    section,
  );
  const available = hasSettingsBridge();
  const startupUpdate = useRef({ revision: 0, enabled: false });
  const acceptSnapshot = useCallback(
    (
      next: SettingsSnapshot,
      startupRevision = startupUpdate.current.revision,
    ) => {
      // 请求发出之后收到的系统状态推送比该请求里的缓存更新，不能被旧回复覆盖。
      if (startupRevision !== startupUpdate.current.revision) {
        next = { ...next, open_at_login: startupUpdate.current.enabled };
        delete next.open_at_login_loading;
      }
      const shared = snapshot.current
        ? shareSettingsSnapshot(snapshot.current, next)
        : next;
      if (shared !== snapshot.current) {
        snapshot.current = shared;
        setData(shared);
      }
      return shared;
    },
    [],
  );
  const pollRequest = useRef(0);
  const pollAbort = useRef<AbortController | undefined>(undefined);
  const pollerRef = useRef<ReturnType<typeof createSettingsPoller> | undefined>(
    undefined,
  );
  const visible = useRef(true);
  const refresh = useCallback(
    async (initial = false) => {
      const generation = revision.current;
      const navigation = sectionRevision.current;
      const startupRevision = startupUpdate.current.revision;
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
        acceptSnapshot(next, startupRevision);
        if (initial) setError("");
        if (
          initial &&
          navigation === sectionRevision.current &&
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
    const poller = createSettingsPoller({
      intervalMs: 3000,
      isActive: () => visible.current && !document.hidden,
      poll: () => refresh(!snapshot.current),
    });
    pollerRef.current = poller;
    poller.start();
    const visibility = subscribeSettingsVisibility((next) => {
      visible.current = next;
      if (next) poller.trigger();
      else {
        poller.pause();
        // The first snapshot prepares the page behind chat before it is shown.
        // Cancel later polling reads, but let this initial preload finish.
        if (snapshot.current) pollAbort.current?.abort();
      }
    });
    const pageVisibility = () => {
      if (document.hidden) {
        poller.pause();
        if (snapshot.current) pollAbort.current?.abort();
      } else if (visible.current) poller.trigger();
    };
    document.addEventListener("visibilitychange", pageVisibility);
    const unsubscribe = subscribeSettingsSection((next) => {
      sectionRevision.current++;
      setSection(next);
      setSaved(false);
      poller.trigger();
    });
    const unsubscribeStartup = subscribeSettingsStartup((enabled) => {
      startupUpdate.current = {
        revision: startupUpdate.current.revision + 1,
        enabled,
      };
      const current = snapshot.current;
      if (!current) return;
      const next: SettingsSnapshot = { ...current, open_at_login: enabled };
      delete next.open_at_login_loading;
      acceptSnapshot(next);
    });
    return () => {
      poller.stop();
      if (pollerRef.current === poller) pollerRef.current = undefined;
      pollRequest.current++;
      pollAbort.current?.abort();
      unsubscribe();
      unsubscribeStartup();
      visibility();
      document.removeEventListener("visibilitychange", pageVisibility);
    };
  }, [available, acceptSnapshot, refresh]);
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
        const autosave = command.kind === "save-settings";
        const relayConsent = command.kind === "set-relay-egress";
        setBusy(!autosave);
        setPendingScope(settingsCommandScope(command));
        setSaving(autosave);
        setError("");
        if (autosave || relayConsent) setSaveError("");
        setSaved(false);
        try {
          const startupRevision = startupUpdate.current.revision;
          const next = await settingsCall<SettingsSnapshot>("Execute", command);
          const shared = acceptSnapshot(next, startupRevision);
          if (command.kind.startsWith("save-") || relayConsent) setSaved(true);
          return shared;
        } catch (e) {
          const message = String(e instanceof Error ? e.message : e);
          if (autosave) setSaveError(message);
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
      sectionRevision.current++;
      setSection(next);
      setSaved(false);
      setError("");
      void run({ kind: "navigate", section: next });
    },
    [run],
  );
  const props = data ? { data, run, t } : undefined;
  const shell = (
    <div className="desktop-settings-shell" ref={surface}>
      <aside className="settings-sidebar">
        <div className="settings-sidebar-content">
          <h1>{t("Settings")}</h1>
          <nav aria-label={t("Settings")}>
            {settingsSectionGroups.map(({ label, sections }) => (
              <div className="settings-nav-group" key={label}>
                <p>{t(label)}</p>
                {sections.map((key) => {
                  const Icon = icons[key];
                  return (
                    <button
                      key={key}
                      type="button"
                      className={section === key ? "selected" : ""}
                      aria-current={section === key ? "page" : undefined}
                      onClick={() => navigate(key)}
                      data-section={key}
                      data-anchor-id={`settings-section:${key}`}
                    >
                      <Icon size={17} />
                      <span>{t(settingsSectionLabel(key))}</span>
                      {key === "About" &&
                        data?.updates.Enabled &&
                        data.updates.Version && <UpdateIndicator t={t} />}
                      {section === key && <ChevronRight size={14} />}
                    </button>
                  );
                })}
              </div>
            ))}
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
              <h1>{t(settingsSectionLabel(section))}</h1>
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
                    <button
                      type="button"
                      onClick={() => pollerRef.current?.trigger()}
                    >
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
