import { useEffect, useState } from "react";
import { createRoot } from "react-dom/client";
import { api, setCSRF } from "./api";
import { appBasePath, appURL } from "./app-path";
import { ApplicationBoundary } from "./application-boundary";
import { parsePreferences, preferencesStorageKey } from "./preferences";
import { usePresentation } from "./use-presentation";
import type { Project } from "./types";
import { KanbanBoard } from "./taskflow/board";
import "./style.css";
import "./taskflow/workspace.css";
import {
  isDesktopChat,
  subscribeDesktopNotifications,
  takeDesktopNotification,
} from "./runtime";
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
  const { t } = usePresentation(preferences);
  useEffect(() => {
    const changed = (event: StorageEvent) => {
      if (event.key === preferenceKey)
        setPreferences(parsePreferences(event.newValue));
    };
    window.addEventListener("storage", changed);
    return () => window.removeEventListener("storage", changed);
  }, [preferenceKey]);
  const query = new URLSearchParams(location.search),
    project = query.get("project") || "",
    account = query.get("account") || "";
  const [data, setData] = useState<{
      account: string;
      project: Project;
    } | null>(null),
    [error, setError] = useState("");
  const [source, setSource] = useState({
    id: query.get("item") || "",
    request: 0,
  });
  const [taskLink, setTaskLink] = useState("");
  useEffect(() => {
    let active = true;
    const controller = new AbortController();
    void (async () => {
      try {
        const me = await api<{ user: { id: string }; csrf: string }>(
          "/me",
          undefined,
          controller.signal,
        );
        if (account && account !== me.user.id)
          throw new Error(t("This window belongs to another account"));
        setCSRF(me.csrf);
        const projects = await api<Project[]>(
          "/projects",
          undefined,
          controller.signal,
        );
        const value = projects.find((p) => p.id === project);
        if (!value) throw new Error(t("Project is unavailable"));
        if (active) setData({ account: me.user.id, project: value });
      } catch (e) {
        if (active) setError(e instanceof Error ? e.message : String(e));
      }
    })();
    const expired = () => {
      setData(null);
      setError(t("Sign in to continue"));
    };
    window.addEventListener("auth-expired", expired);
    return () => {
      active = false;
      controller.abort();
      window.removeEventListener("auth-expired", expired);
    };
  }, [account, project]);
  useEffect(() => {
    if (!isDesktopChat()) return;
    const receive = () => {
      const target = takeDesktopNotification();
      if (!target || target.user !== data?.account) return;
      const url = new URL(target.url, location.origin);
      if (url.searchParams.get("project") === project)
        setSource((old) => ({
          id: url.searchParams.get("item") || "",
          request: old.request + 1,
        }));
    };
    const off = subscribeDesktopNotifications(receive);
    receive();
    return off;
  }, [data?.account, project]);
  useEffect(() => {
    if (!data) return;
    let active = true;
    const verify = async () => {
      try {
        const me = await api<{ user: { id: string } }>("/me");
        if (active && me.user.id !== data.account) {
          setData(null);
          setError(t("This window belongs to another account"));
        }
      } catch {}
    };
    const timer = window.setInterval(() => void verify(), 5000);
    window.addEventListener("focus", verify);
    return () => {
      active = false;
      clearInterval(timer);
      window.removeEventListener("focus", verify);
    };
  }, [data?.account]);
  return data ? (
    <>
      {taskLink && (
        <p className="tf-toolbar">
          <a href={taskLink} target={"spool-workspace-" + data.account}>
            {t("Open workspace")}
          </a>
        </p>
      )}
      <KanbanBoard
        key={source.request}
        initialItem={source.id}
        account={data.account}
        project={data.project}
        t={t}
        openTask={(task) => {
          const params = new URLSearchParams({
            view: "tasks",
            project: task.project_id,
          });
          if (task.id) params.set("task", task.id);
          const href = appURL("/") + "?" + params;
          const opened = window.open(href, "spool-workspace-" + data.account);
          if (opened) {
            opened.opener = null;
            opened.focus();
            setTaskLink("");
          } else setTaskLink(href);
        }}
      />
    </>
  ) : (
    <main className="loading">
      {error || t("Loading…")}{" "}
      {error && <a href={appURL("/")}>{t("Open workspace")}</a>}
    </main>
  );
}
createRoot(document.getElementById("root")!).render(
  <ApplicationBoundary>
    <Page />
  </ApplicationBoundary>,
);
