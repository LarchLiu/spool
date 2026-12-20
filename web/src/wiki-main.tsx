import { useEffect, useMemo, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import { ApplicationBoundary } from "./application-boundary";
import { BookOpen, LogIn } from "lucide-react";
import { api, APIError, setCSRF } from "./api";
import { appBasePath, appURL } from "./app-path";
import { parsePreferences, preferencesStorageKey } from "./preferences";
import { usePresentation } from "./use-presentation";
import type { ProjectFile } from "./types";
import { WikiReader } from "./wiki/reader";
import type { WikiHost } from "./wiki/host";
import type { WikiBundle } from "./wiki/model";
import { WikiLoginDialog } from "./wiki/login-dialog";
import {
  isDesktopChat,
  subscribeDesktopNotifications,
  takeDesktopNotification,
} from "./runtime";
import { notificationChatFromURL } from "./web-push";
import "./style.css";
import "./wiki/reader.css";

type WikiAccess =
  | { state: "checking" | "signed-out" }
  | { state: "ready"; account: string }
  | { state: "error"; message: string };
const validID = /^[a-zA-Z0-9_][a-zA-Z0-9_-]{7,127}$/;

function WikiPage() {
  const key =
    (appBasePath() === "/" ? "" : appBasePath()) + preferencesStorageKey;
  const [preferences, setPreferences] = useState(() => {
    try {
      return parsePreferences(localStorage.getItem(key));
    } catch {
      return parsePreferences(null);
    }
  });
  const { t, locale } = usePresentation(preferences);
  const [binding] = useState(() => {
    const params = new URLSearchParams(location.search);
    return {
      project: params.get("project") || "",
      account: params.get("account") || "",
      server: params.get("server") || location.host,
    };
  });
  const [access, setAccess] = useState<WikiAccess>(() =>
    isDesktopChat() &&
    validID.test(binding.project) &&
    validID.test(binding.account)
      ? { state: "ready", account: binding.account }
      : { state: "checking" },
  );
  const [initialConversation] = useState(() => {
    const id = new URLSearchParams(location.search).get("conversation") || "";
    return validID.test(id) ? id : "";
  });
  const [conversationTarget, setConversationTarget] = useState({
    id: "",
    account: "",
    request: 0,
  });
  const [loginOpen, setLoginOpen] = useState(false);
  const loginButton = useRef<HTMLButtonElement>(null);
  const [retry, setRetry] = useState(0);
  const account = access.state === "ready" ? access.account : "";
  useEffect(() => {
    const open = (id: string) =>
      setConversationTarget((previous) => ({
        id,
        account,
        request: previous.request + 1,
      }));
    if (isDesktopChat()) {
      const receive = () => {
        const target = takeDesktopNotification();
        if (!target || target.user !== binding.account) return;
        const id = notificationChatFromURL(
          new URL(target.url, location.origin).href,
        );
        if (id) open(id);
      };
      const unsubscribe = subscribeDesktopNotifications(receive);
      receive();
      return unsubscribe;
    }
    if (!("serviceWorker" in navigator)) return;
    const receive = (event: MessageEvent) => {
      const target = event.data;
      if (
        target?.type !== "OPEN_WIKI_CONVERSATION" ||
        target.project !== binding.project ||
        !account ||
        target.account !== account ||
        typeof target.id !== "string" ||
        !validID.test(target.id)
      )
        return;
      open(target.id);
      event.ports[0]?.postMessage({ handled: true });
    };
    navigator.serviceWorker.addEventListener("message", receive);
    return () =>
      navigator.serviceWorker.removeEventListener("message", receive);
  }, [account, binding]);
  const host = useMemo<WikiHost>(() => {
    const path = `/project-plugins/${encodeURIComponent(binding.project)}/wiki`;
    const query = { account };
    const request = async <T,>(
      route: string,
      body?: unknown,
      signal?: AbortSignal,
      params: Record<string, string> = {},
    ): Promise<T> => {
      if (body !== undefined) {
        const identity = await api<{ user: { id: string }; csrf: string }>(
          "/me",
        );
        if (identity.user.id !== account)
          throw new Error(
            t("This window belongs to another account. Open Wiki again."),
          );
        setCSRF(identity.csrf);
      }
      return api<T>(
        path +
          route +
          "?" +
          new URLSearchParams({ ...params, ...query, tool_details: "lazy" }),
        body,
        signal,
      );
    };
    return {
      ...binding,
      account,
      t,
      locale,
      read: (revision, signal) =>
        api<WikiBundle>(
          path + "?" + new URLSearchParams({ ...query, revision }),
          undefined,
          signal,
        ),
      source: (reference, signal) =>
        api<ProjectFile>(
          path +
            "/source?" +
            new URLSearchParams({ ...query, path: reference.path }),
          undefined,
          signal,
        ),
      questions: {
        agents: (signal) => request("/agents", undefined, signal),
        permissions: (params, body, signal) =>
          request("/permissions", body, signal, Object.fromEntries(params)),
        create: (backend) => request("/conversations", { backend }),
        history: (id, before, signal) =>
          request(
            `/conversations/${encodeURIComponent(id)}/history`,
            undefined,
            signal,
            { before },
          ),
        read: (id, signal) =>
          request(
            `/conversations/${encodeURIComponent(id)}`,
            undefined,
            signal,
          ),
        send: (id, input) => {
          const { document, revision, files, question, ...fields } = input;
          const body = new FormData();
          body.set("message", question);
          for (const [key, value] of Object.entries(fields))
            if (value !== undefined && value !== "") body.set(key, value);
          for (const file of files) body.append("files", file, file.name);
          return request(
            `/conversations/${encodeURIComponent(id)}/messages`,
            body,
            undefined,
            { document, revision },
          );
        },
        queue: (id, input) =>
          request(`/conversations/${encodeURIComponent(id)}/queue`, input),
        stop: (id, turn) =>
          request(`/conversations/${encodeURIComponent(id)}/stop`, {
            turn_id: turn,
          }),
        approve: (id, input) =>
          request(`/conversations/${encodeURIComponent(id)}/approvals`, input),
      },
    };
  }, [binding, account, t, locale]);
  useEffect(() => {
    const changed = (event: StorageEvent) => {
      if (event.key === key) setPreferences(parsePreferences(event.newValue));
    };
    window.addEventListener("storage", changed);
    return () => window.removeEventListener("storage", changed);
  }, [key]);
  useEffect(() => {
    if (
      !validID.test(binding.project) ||
      (isDesktopChat() && !validID.test(binding.account))
    ) {
      setAccess({
        state: "error",
        message: t("Open this Wiki from the project sidebar."),
      });
      return;
    }
    // Desktop lifecycle and identity belong to the native host. Only the Web
    // entry needs its own sign-in flow when opened without the workspace.
    if (isDesktopChat()) return;
    let stopped = false;
    let running: AbortController | null = null;
    const expired = () => {
      running?.abort();
      setCSRF("");
      setAccess({ state: "signed-out" });
    };
    const verify = async () => {
      running?.abort();
      const controller = new AbortController();
      running = controller;
      try {
        const identity = await api<{ user: { id: string }; csrf: string }>(
          "/me",
          undefined,
          controller.signal,
        );
        if (stopped || controller.signal.aborted) return;
        // A shared URL cannot choose the visitor's identity. Project access is
        // checked by the server using the actual signed-in account.
        if (
          !validID.test(identity?.user?.id || "") ||
          typeof identity?.csrf !== "string"
        )
          throw new Error(t("The server returned an invalid response"));
        setCSRF(identity.csrf);
        setAccess((previous) =>
          previous.state === "ready" && previous.account === identity.user.id
            ? previous
            : { state: "ready", account: identity.user.id },
        );
        setLoginOpen(false);
      } catch (error) {
        if (stopped || controller.signal.aborted) return;
        if (error instanceof APIError && error.status === 401) {
          expired();
          return;
        }
        // 保留已认证的阅读器；只有确定退出或换号才清除其私有状态。
        setAccess((previous) =>
          previous.state === "ready" || previous.state === "signed-out"
            ? previous
            : { state: "error", message: (error as Error).message },
        );
      }
    };
    const focus = () => {
      if (!document.hidden) void verify();
    };
    window.addEventListener("auth-expired", expired);
    window.addEventListener("focus", focus);
    document.addEventListener("visibilitychange", focus);
    void verify();
    return () => {
      stopped = true;
      running?.abort();
      window.removeEventListener("auth-expired", expired);
      window.removeEventListener("focus", focus);
      document.removeEventListener("visibilitychange", focus);
    };
  }, [binding, t, retry]);
  useEffect(() => {
    if (access.state !== "ready") document.title = "Wiki · Spool";
  }, [access.state]);
  if (access.state === "ready")
    return (
      <WikiReader
        key={account}
        host={host}
        conversation={
          conversationTarget.account === account
            ? conversationTarget.id
            : account === binding.account
              ? initialConversation
              : undefined
        }
        conversationRequest={conversationTarget.request}
      />
    );
  return (
    <div className="wiki-shell wiki-access">
      <header className="wiki-toolbar">
        <div className="wiki-brand">
          <img className="brand-mark" src={appURL("/logo.png")} alt="Spool" />
          <span>Wiki</span>
        </div>
      </header>
      <main className="wiki-access-content">
        <div className="wiki-access-mark">
          <BookOpen size={26} strokeWidth={1.5} />
        </div>
        <span className="eyebrow">{binding.server}</span>
        <h1>
          {access.state === "signed-out"
            ? t("Sign in to read this Wiki.")
            : access.state === "checking"
              ? t("Connecting to your workspace…")
              : t("Wiki unavailable")}
        </h1>
        {access.state === "signed-out" && (
          <>
            <p>{t("Use an account with access to this project.")}</p>
            <button
              ref={loginButton}
              className="primary"
              onClick={() => setLoginOpen(true)}
            >
              <LogIn size={16} />
              {t("Sign in")}
            </button>
          </>
        )}
        {access.state === "error" && (
          <>
            <p role="alert">{access.message}</p>
            <button
              className="quiet"
              onClick={() => {
                setAccess({ state: "checking" });
                setRetry((value) => value + 1);
              }}
            >
              {t("Retry")}
            </button>
          </>
        )}
      </main>
      {loginOpen && (
        <WikiLoginDialog
          t={t}
          onClose={() => {
            setLoginOpen(false);
            loginButton.current?.focus();
          }}
          onSignedIn={() => {
            setLoginOpen(false);
            setAccess({ state: "checking" });
            setRetry((value) => value + 1);
          }}
        />
      )}
    </div>
  );
}

createRoot(document.getElementById("root")!).render(
  <ApplicationBoundary>
    <WikiPage />
  </ApplicationBoundary>,
);
