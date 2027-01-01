import {
  resolveLanguage,
  type Locale,
  type UIPreferences,
} from "./preferences.js";
import { appBasePath } from "./app-path.js";
import { parseTextSize, type TextSize } from "./generated/typography.js";
import type { StoredAppearance } from "./appearance-preferences.js";
import type { StoredThemeLibrary } from "./theme-library.js";

export function desktopThemeLibrary(
  surface: unknown = globalThis,
): StoredThemeLibrary | undefined {
  if (!isDesktopChat(surface) || !("spoolDesktopThemeLibrary" in surface))
    return;
  const value = surface.spoolDesktopThemeLibrary;
  if (
    !value ||
    typeof value !== "object" ||
    !("themes" in value) ||
    !Array.isArray(value.themes) ||
    !("sequence" in value) ||
    typeof value.sequence !== "number" ||
    !Number.isSafeInteger(value.sequence) ||
    value.sequence < 1
  )
    return;
  return {
    themes: value.themes,
    sequence: value.sequence,
    read_only: "read_only" in value && value.read_only === true,
    error:
      "error" in value && typeof value.error === "string"
        ? value.error
        : undefined,
  };
}
export function subscribeDesktopThemeLibrary(
  listener: () => void,
  surface: unknown = globalThis,
): () => void {
  return subscribeDesktopEvent(
    "spool:theme-library-changed",
    listener,
    surface,
  );
}

export function desktopAppearancePreferences(surface: unknown = globalThis): StoredAppearance | undefined {
  if (!isDesktopChat(surface) || !("spoolDesktopAppearancePreferences" in surface)) return;
  const value = surface.spoolDesktopAppearancePreferences;
  if (!value || typeof value !== "object" || !("preferences" in value) || !("sequence" in value) || typeof value.sequence !== "number" || !Number.isSafeInteger(value.sequence) || value.sequence < 0) return;
  return { preferences: value.preferences, sequence: value.sequence, read_only: "read_only" in value && value.read_only === true };
}
export function subscribeDesktopAppearancePreferences(listener: () => void, surface: unknown = globalThis): () => void {
  return subscribeDesktopEvent("spool:appearance-preferences-changed", listener, surface);
}

export type DesktopTypography = Readonly<{ text_size: TextSize; sequence: number }>;
export function desktopTypography(surface: unknown = globalThis): DesktopTypography | undefined {
  if (!isDesktopChat(surface) || !("spoolDesktopTypography" in surface)) return;
  const value = surface.spoolDesktopTypography;
  if (typeof value !== "object" || !value || !("sequence" in value) ||
      typeof value.sequence !== "number" || !Number.isSafeInteger(value.sequence) || value.sequence < 0) return;
  return { text_size: parseTextSize("text_size" in value ? value.text_size : undefined), sequence: value.sequence };
}
export function subscribeDesktopTypography(listener: () => void, surface: unknown = globalThis): () => void {
  return subscribeDesktopEvent("spool:typography-changed", listener, surface);
}

// A presentation-only hint injected by the desktop's page preload. It must
// never be used for authentication or to grant API/native privileges.
export function isDesktopChat(
  surface: unknown = globalThis,
): surface is { spoolDesktop: true } {
  return (
    typeof surface === "object" &&
    surface !== null &&
    "spoolDesktop" in surface &&
    surface.spoolDesktop === true
  );
}

export const desktopSettingsPath = "/__desktop/settings";
export const desktopServersPath = "/__desktop/servers";
export const desktopServerConnectPath = "/__desktop/server-connect";
export const desktopServerReadyPath = "/__desktop/server-ready";
export const desktopSidebarWidthPath = "/__desktop/sidebar-width";

// Report type and React component locations, never exception messages or chat
// content. Native records this even when the failed App can no longer run effects.
export function reportDesktopRenderFailure(
  name: string,
  components: string,
  fatal: boolean,
  surface: unknown = globalThis,
): void {
  try {
    desktopNavigationHint(
      "/__desktop/render-error?" +
        new URLSearchParams({
          name: /^[A-Za-z0-9_.-]{1,80}$/.test(name) ? name : "Error",
          components: components.slice(0, 2048),
          fatal: String(fatal),
        }),
      surface,
    );
  } catch {
    // Diagnostics must not throw from the recovery boundary itself.
  }
}

export type DesktopServerStatus =
  "connected" | "connecting" | "login" | "error" | "disconnected";
export type DesktopServerConnection = {
  state: DesktopServerStatus;
  authenticated: boolean;
};
export type DesktopServerTabsSnapshot = {
  // Native owns the exchange, including when its destination is in the background.
  federation_pending?: DesktopFederationProgress;
  sidebar_width?: number;
  selection?: string;
  selected_tab?: string;
  transition?: {
    from: string;
    from_tab?: string;
    started_at: number;
    scroll_left?: number;
  };
  entries: {
    id: string;
    name: string;
    local: boolean;
    status: DesktopServerStatus;
    // Public identity and route hints; native code verifies sign-in destinations.
    server_id?: string;
    client_url?: string;
    federation_source?: string;
    federation_target?: string;
    // The session came from a federated sign-in, not a password.
    federated?: boolean;
    federation_targets?: {
      id: string;
      name: string;
      client_url?: string;
      client_mode?: string;
      status?: DesktopServerStatus;
    }[];
  }[];
  selected: string;
};

export type DesktopFederationProgress = {
  source?: string;
  target: string;
  state: "pending" | "done" | "failed";
  reason?: string;
};

// 只发送标签的来源和目标标识。原生端重新核验授权和线路。
export function requestDesktopFederationLogin(
  source: string,
  target: string,
  surface: unknown = globalThis,
  scrollLeft = 0,
): void {
  if (!/^[a-zA-Z0-9_-]{1,128}$/.test(source) || !/^[a-z2-7]{52}$/.test(target))
    return;
  if (!Number.isFinite(scrollLeft) || scrollLeft < 0 || scrollLeft > 1e7)
    return;
  desktopServerNavigationHint(
    "/__desktop/federation-login?" +
      new URLSearchParams({ source, target, scroll_left: String(scrollLeft) }),
    surface,
  );
}

// The page signals a change; native reads that page's own account and list.
export function notifyDesktopFederationTargets(
  surface: unknown = globalThis,
): void {
  desktopNavigationHint("/__desktop/federation-targets", surface);
}

export function subscribeDesktopFederation(
  listener: (progress: DesktopFederationProgress) => void,
  surface: unknown = globalThis,
): () => void {
  return subscribeDesktopEvent(
    "spool:federation",
    (event) => {
      const value: unknown = (event as CustomEvent).detail;
      if (
        typeof value !== "object" ||
        value === null ||
        !("target" in value) ||
        typeof value.target !== "string" ||
        !("state" in value) ||
        (value.state !== "pending" &&
          value.state !== "done" &&
          value.state !== "failed")
      )
        return;
      listener({
        source:
          "source" in value && typeof value.source === "string"
            ? value.source
            : undefined,
        target: value.target,
        state: value.state,
        reason:
          "reason" in value && typeof value.reason === "string"
            ? value.reason
            : undefined,
      });
    },
    surface,
  );
}
const emptyDesktopServers: DesktopServerTabsSnapshot = {
  entries: [],
  selected: "local",
};

export function desktopServers(
  surface: unknown = globalThis,
): DesktopServerTabsSnapshot {
  if (!isDesktopChat(surface) || !("spoolServers" in surface))
    return emptyDesktopServers;
  const value = surface.spoolServers as DesktopServerTabsSnapshot | undefined;
  return value &&
    Array.isArray(value.entries) &&
    value.entries.every(
      (server) =>
        server &&
        typeof server.id === "string" &&
        typeof server.name === "string" &&
        typeof server.local === "boolean" &&
        ["connected", "connecting", "login", "error", "disconnected"].includes(
          server.status,
        ),
    ) &&
    typeof value.selected === "string"
    ? value
    : emptyDesktopServers;
}

export function isLocalDesktopChat(surface: unknown = globalThis): boolean {
  return isDesktopChat(surface) && !isRemoteDesktopChat(surface);
}

export function isRemoteDesktopChat(surface: unknown = globalThis): boolean {
  if (!isDesktopChat(surface)) return false;
  // The mount belongs to this page even while the selected server changes.
  const pathname = (surface as { location?: Location }).location?.pathname;
  return appBasePath(pathname ?? "/") !== "/";
}

export function subscribeDesktopServers(
  listener: () => void,
  surface: unknown = globalThis,
): () => void {
  return subscribeDesktopEvent("spool:servers-changed", listener, surface);
}

export function selectDesktopServer(
  id: string,
  surface: unknown = globalThis,
  scrollLeft = 0,
): void {
  if (!/^[a-zA-Z0-9_-]{1,128}$/.test(id)) return;
  if (!Number.isFinite(scrollLeft) || scrollLeft < 0 || scrollLeft > 1e7)
    return;
  desktopServerNavigationHint(
    desktopServersPath +
      "?" +
      new URLSearchParams({ id, scroll_left: String(scrollLeft) }),
    surface,
  );
}

export function subscribeDesktopServerSelection(
  listener: () => void,
  surface: unknown = globalThis,
): () => void {
  return subscribeDesktopEvent("spool:server-selected", listener, surface);
}

export function notifyDesktopServerState(
  state: DesktopServerStatus,
  surface: unknown = globalThis,
  authenticated = state === "connected",
): void {
  desktopNavigationHint(
    "/__desktop/server-state?" +
      new URLSearchParams({ state, authenticated: String(authenticated) }),
    surface,
  );
}

export function notifyDesktopServerHeartbeat(
  surface: unknown = globalThis,
): void {
  desktopNavigationHint("/__desktop/server-heartbeat", surface);
}

export function subscribeDesktopServerRecovery(
  listener: () => void,
  surface: unknown = globalThis,
): () => void {
  return subscribeDesktopEvent("spool:server-recover", listener, surface);
}

export function reportDesktopServerState(
  state: DesktopServerStatus,
  surface: unknown = globalThis,
  authenticated = state === "connected",
): () => void {
  if (!isDesktopChat(surface)) return () => {};
  let retry: ReturnType<typeof setTimeout> | undefined;
  let stopped = false;
  const unsubscribe = subscribeDesktopEvent(
    "spool:server-state-ack",
    (event) => {
      const value = (event as CustomEvent<DesktopServerConnection>).detail;
      if (value?.state === state && value.authenticated === authenticated)
        stop();
    },
    surface,
  );
  const stop = () => {
    stopped = true;
    clearTimeout(retry);
    unsubscribe();
  };
  const notify = () => {
    if (stopped) return;
    notifyDesktopServerState(state, surface, authenticated);
    if (!stopped) retry = setTimeout(notify, 100);
  };
  // Cached native pages can suspend animation frames. Report health without
  // waiting for paint, and retry navigation hints until native receives one.
  notify();
  return stop;
}

export function connectDesktopServer(surface: unknown = globalThis): void {
  desktopNavigationHint(desktopServerConnectPath, surface);
}

export function notifyDesktopServerReady(
  state: DesktopServerStatus,
  selection: string,
  surface: unknown = globalThis,
  authenticated = state === "connected",
): void {
  desktopNavigationHint(
    desktopServerReadyPath +
      "?" +
      new URLSearchParams({
        state,
        selection,
        authenticated: String(authenticated),
      }),
    surface,
  );
}

export function subscribeDesktopServerReadyAck(
  listener: (paint: DesktopServerConnection & { selection: string }) => void,
  surface: unknown = globalThis,
): () => void {
  return subscribeDesktopEvent(
    "spool:server-ready-ack",
    (event) => {
      const paint: unknown = (event as CustomEvent).detail;
      if (
        !paint ||
        typeof paint !== "object" ||
        !("state" in paint) ||
        !("selection" in paint) ||
        typeof paint.selection !== "string" ||
        !("authenticated" in paint) ||
        typeof paint.authenticated !== "boolean"
      )
        return;
      const state = paint.state;
      if (
        state === "connected" ||
        state === "connecting" ||
        state === "login" ||
        state === "error" ||
        state === "disconnected"
      )
        listener({
          state,
          selection: paint.selection,
          authenticated: paint.authenticated,
        });
    },
    surface,
  );
}

export function notifyDesktopSidebarWidth(
  width: number,
  surface: unknown = globalThis,
): void {
  if (!Number.isFinite(width) || width < 220 || width > 480) return;
  desktopNavigationHint(
    desktopSidebarWidthPath +
      "?" +
      new URLSearchParams({ width: String(Math.round(width)) }),
    surface,
  );
}

export function desktopSidebarWidth(
  snapshot: DesktopServerTabsSnapshot,
): number {
  const width = snapshot.sidebar_width;
  return typeof width === "number" &&
    Number.isFinite(width) &&
    width >= 220 &&
    width <= 480
    ? width
    : 298;
}

export function notifyDesktopServerName(
  name: string,
  surface: unknown = globalThis,
): void {
  desktopNavigationHint(
    "/__desktop/server-name?" + new URLSearchParams({ name }),
    surface,
  );
}

// This carries no identity. Native code rereads and validates its HTTPOnly
// cookie after the chat has completed a login, logout or initial session load.
export async function notifyDesktopSessionChanged(
  surface: unknown = globalThis,
): Promise<void> {
  desktopNavigationHint("/__desktop/session-changed", surface);
}

let desktopViewRevision = 0;
const pendingDesktopView = new WeakMap<
  object,
  { sessionChanged: boolean; stop: () => void }
>();

export async function notifyDesktopViewChanged(
  chat: string,
  sessionChanged: boolean,
  surface: unknown = globalThis,
): Promise<void> {
  if (
    !isDesktopChat(surface) ||
    (chat && !/^[a-zA-Z0-9_][a-zA-Z0-9_-]{7,127}$/.test(chat))
  )
    return;
  const previous = pendingDesktopView.get(surface);
  // 切换所查看的会话时，保留尚未确认的账号刷新。
  sessionChanged ||= previous?.sessionChanged === true;
  previous?.stop();
  const params = new URLSearchParams({ chat });
  if (sessionChanged) params.set("session", "changed");
  if (
    !("spoolDesktopViewAck" in surface) ||
    surface.spoolDesktopViewAck !== true
  ) {
    desktopNavigationHint("/__desktop/view?" + params, surface);
    return;
  }

  // 重新打开同一会话时，不接受旧视图的迟到确认。
  params.set("revision", String(++desktopViewRevision));
  const path = "/__desktop/view?" + params;
  let retry: ReturnType<typeof setTimeout> | undefined;
  let attempts = 0;
  let stopped = false;
  const stop = () => {
    if (stopped) return;
    stopped = true;
    clearTimeout(retry);
    offAck();
    offPageHide();
    pendingDesktopView.delete(surface);
  };
  const offAck = subscribeDesktopEvent(
    "spool:server-navigation-ack",
    (event) => {
      if ((event as CustomEvent).detail === path) stop();
    },
    surface,
  );
  const offPageHide = subscribeDesktopEvent("pagehide", stop, surface);
  const send = () => {
    if (stopped) return;
    try {
      desktopNavigationHint(path, surface);
    } catch {
      // 导航暂时失败时重试，避免原生视图状态过期。
    }
    // 使用不同于健康和就绪提示的重试间隔，以免导航被反复覆盖。
    if (!stopped && ++attempts < 25) retry = setTimeout(send, 137);
  };
  pendingDesktopView.set(surface, { sessionChanged, stop });
  send();
}

const pendingDesktopServerNavigation = new WeakMap<object, () => void>();

function desktopServerNavigationHint(path: string, surface: unknown): void {
  if (
    !isDesktopChat(surface) ||
    !("spoolServerNavigationAck" in surface) ||
    surface.spoolServerNavigationAck !== true
  ) {
    desktopNavigationHint(path, surface);
    return;
  }
  pendingDesktopServerNavigation.get(surface)?.();
  let retry: ReturnType<typeof setTimeout> | undefined;
  let stopped = false;
  let attempts = 0;
  const stop = () => {
    stopped = true;
    clearTimeout(retry);
    unsubscribe();
    offPageHide();
    if (pendingDesktopServerNavigation.get(surface) === stop)
      pendingDesktopServerNavigation.delete(surface);
  };
  const unsubscribe = subscribeDesktopEvent(
    "spool:server-navigation-ack",
    (event) => {
      if ((event as CustomEvent).detail === path) stop();
    },
    surface,
  );
  const offPageHide = subscribeDesktopEvent("pagehide", stop, surface);
  const notify = () => {
    if (stopped) return;
    // WebKit can replace this navigation with a concurrent health/readiness
    // hint before native receives it. Only the latest user action may retry.
    desktopNavigationHint(path, surface);
    if (stopped) return;
    if (++attempts < 20) retry = setTimeout(notify, 100);
    else stop();
  };
  pendingDesktopServerNavigation.set(surface, stop);
  notify();
}

function desktopNavigationHint(path: string, surface: unknown): void {
  if (!isDesktopChat(surface) || !("location" in surface)) return;
  const location = surface.location;
  if (
    typeof location !== "object" ||
    location === null ||
    !("assign" in location) ||
    typeof location.assign !== "function"
  )
    return;
  location.assign(path);
}

export function isMacDesktop(surface: unknown = globalThis): boolean {
  return (
    isDesktopChat(surface) &&
    "mygo" in surface &&
    typeof surface.mygo === "object" &&
    surface.mygo !== null &&
    "platform" in surface.mygo &&
    surface.mygo.platform === "darwin"
  );
}

export function desktopFileAccessURL(
  chatID: string | undefined,
  path: string,
  surface: unknown = globalThis,
): string | undefined {
  if (!isMacDesktop(surface) || !chatID || !path.startsWith("/")) return;
  return `/__desktop/file-access?${new URLSearchParams({ chat: chatID, path })}`;
}

export type DesktopFileAccessResult = {
  chat_id: string;
  path: string;
  error?: string;
};

export type DesktopDownload = {
  id?: string;
  url: string;
  state: "downloading" | "cancelling" | "cancelled" | "saved" | "failed";
  path?: string;
  error?: string;
  received?: number;
  total?: number;
};

export function desktopDownloadScope(
  surface: unknown = globalThis,
): string | undefined {
  if (
    !isDesktopChat(surface) ||
    !("spoolDownloadControls" in surface) ||
    surface.spoolDownloadControls !== true ||
    !("spoolDownloadScope" in surface) ||
    typeof surface.spoolDownloadScope !== "string" ||
    !/^[A-Za-z0-9]{26}$/.test(surface.spoolDownloadScope) ||
    typeof globalThis.crypto?.randomUUID !== "function"
  )
    return;
  return surface.spoolDownloadScope;
}

export function desktopDownloadRequest(
  url: string,
  surface: unknown = globalThis,
): { url: string; id?: string } {
  const scope = desktopDownloadScope(surface);
  if (!scope) return { url };
  const id = `${scope}_${crypto.randomUUID()}`;
  const target = new URL(url);
  // 文件 GET 忽略该关联标识；旧宿主不发送它，不需要服务器升级。
  target.searchParams.set("__desktop_download", id);
  return { url: target.href, id };
}

const pendingDownloadCancellations = new WeakMap<
  object,
  Map<string, () => void>
>();

export function cancelDesktopDownload(
  id: string,
  surface: unknown = globalThis,
): () => void {
  const scope = desktopDownloadScope(surface);
  if (
    !scope ||
    !id.startsWith(`${scope}_`) ||
    !/^[A-Za-z0-9]{26}_[0-9a-f-]{36}$/.test(id)
  )
    return () => {};
  const target = surface as object;
  const requests =
    pendingDownloadCancellations.get(target) ?? new Map<string, () => void>();
  requests.get(id)?.();
  pendingDownloadCancellations.set(target, requests);
  const path = "/__desktop/download-cancel?" + new URLSearchParams({ id });
  let retry: ReturnType<typeof setTimeout> | undefined;
  let attempts = 0,
    stopped = false;
  const stop = () => {
    if (stopped) return;
    stopped = true;
    clearTimeout(retry);
    offAck();
    offResult();
    offPageHide();
    if (requests.get(id) === stop) requests.delete(id);
    if (!requests.size && pendingDownloadCancellations.get(target) === requests)
      pendingDownloadCancellations.delete(target);
  };
  const offAck = subscribeDesktopEvent(
    "spool:server-navigation-ack",
    (event) => {
      if ((event as CustomEvent).detail === path) stop();
    },
    surface,
  );
  const offResult = subscribeDesktopDownload((result) => {
    if (
      result.id === id &&
      result.state !== "downloading" &&
      result.state !== "cancelling"
    )
      stop();
  }, surface);
  const offPageHide = subscribeDesktopEvent("pagehide", stop, surface);
  const send = () => {
    if (stopped) return;
    try {
      desktopNavigationHint(path, surface);
    } catch {
      stop();
      return;
    }
    if (!stopped && ++attempts < 20) retry = setTimeout(send, 100);
    else if (!stopped) stop();
  };
  requests.set(id, stop);
  send();
  return stop;
}

export function subscribeDesktopDownload(
  listener: (result: DesktopDownload) => void,
  surface: unknown = globalThis,
): () => void {
  return subscribeDesktopEvent(
    "spool:download",
    (event) => {
      const result: unknown = (event as CustomEvent).detail;
      if (
        typeof result === "object" &&
        result !== null &&
        "url" in result &&
        typeof result.url === "string" &&
        "state" in result &&
        (result.state === "downloading" ||
          result.state === "cancelling" ||
          result.state === "cancelled" ||
          result.state === "failed" ||
          (result.state === "saved" &&
            "path" in result &&
            typeof result.path === "string" &&
            !!result.path)) &&
        (!("id" in result) ||
          (typeof result.id === "string" &&
            /^[A-Za-z0-9_-]{1,96}$/.test(result.id))) &&
        (!("received" in result) ||
          (typeof result.received === "number" &&
            Number.isSafeInteger(result.received) &&
            result.received >= 0)) &&
        (!("total" in result) ||
          (typeof result.total === "number" &&
            Number.isSafeInteger(result.total) &&
            result.total >= 0)) &&
        (!("error" in result) || typeof result.error === "string")
      )
        listener(result as DesktopDownload);
    },
    surface,
  );
}

export function subscribeDesktopFileAccess(
  listener: (result: DesktopFileAccessResult) => void,
  surface: unknown = globalThis,
): () => void {
  return subscribeDesktopEvent(
    "spool:file-access-result",
    (event) => {
      const result: unknown = (event as CustomEvent).detail;
      if (
        typeof result === "object" &&
        result !== null &&
        "chat_id" in result &&
        typeof result.chat_id === "string" &&
        "path" in result &&
        typeof result.path === "string" &&
        (!("error" in result) || typeof result.error === "string")
      )
        listener(result as DesktopFileAccessResult);
    },
    surface,
  );
}

type DesktopRuntime = {
  readonly locale: string;
  on: (event: string, listener: () => void) => () => void;
};

function desktopRuntime(surface: unknown): DesktopRuntime | undefined {
  if (!isDesktopChat(surface) || !("mygo" in surface)) return;
  const runtime = surface.mygo;
  if (
    typeof runtime === "object" &&
    runtime !== null &&
    "locale" in runtime &&
    typeof runtime.locale === "string" &&
    "on" in runtime &&
    typeof runtime.on === "function"
  ) {
    return runtime as DesktopRuntime;
  }
}

export function desktopLocale(
  surface: unknown = globalThis,
): Locale | undefined {
  const runtime = desktopRuntime(surface);
  return runtime ? resolveLanguage("system", [runtime.locale]) : undefined;
}

export function desktopTheme(
  surface: unknown = globalThis,
): "light" | "dark" | undefined {
  if (!isDesktopChat(surface) || !("spoolDesktopTheme" in surface)) return;
  const theme = surface.spoolDesktopTheme;
  return theme === "light" || theme === "dark" ? theme : undefined;
}

export function subscribeDesktopTheme(
  listener: () => void,
  surface: unknown = globalThis,
): () => void {
  return subscribeDesktopEvent("spool:appearance-changed", listener, surface);
}

export function desktopUpdateAvailable(surface: unknown = globalThis): boolean {
  return (
    isDesktopChat(surface) &&
    "spoolUpdateAvailable" in surface &&
    surface.spoolUpdateAvailable === true
  );
}

export function subscribeDesktopUpdates(
  listener: () => void,
  surface: unknown = globalThis,
): () => void {
  return subscribeDesktopEvent("spool:update-changed", listener, surface);
}

export type DesktopNotificationTarget = { url: string; user: string };

export type SessionNotificationKind = "completed" | "failed" | "approval" | "work_recovery";
export type SessionNotification = {
  id?: string;
  sent_at?: number;
  chat: string;
  user: string;
  kind: SessionNotificationKind;
};
export type DesktopSessionNotification = SessionNotification;

export function isSessionNotification(
  value: unknown,
): value is SessionNotification {
  const validID = /^[a-zA-Z0-9_][a-zA-Z0-9_-]{7,127}$/;
  return (
    typeof value === "object" &&
    value !== null &&
    "chat" in value &&
    typeof value.chat === "string" &&
    validID.test(value.chat) &&
    "user" in value &&
    typeof value.user === "string" &&
    validID.test(value.user) &&
    (!("id" in value) ||
      (typeof value.id === "string" && validID.test(value.id))) &&
    (!("sent_at" in value) ||
      (typeof value.sent_at === "number" &&
        Number.isSafeInteger(value.sent_at) &&
        value.sent_at >= 0)) &&
    "kind" in value &&
    (value.kind === "completed" ||
      value.kind === "failed" ||
      value.kind === "approval" ||
      value.kind === "work_recovery")
  );
}

export function takeDesktopSessionNotifications(
  surface: unknown = globalThis,
): DesktopSessionNotification[] {
  if (!isDesktopChat(surface) || !("spoolSessionNotifications" in surface))
    return [];
  const pending = surface.spoolSessionNotifications;
  delete (surface as { spoolSessionNotifications?: unknown })
    .spoolSessionNotifications;
  if (!Array.isArray(pending)) return [];
  return Array.from(pending).filter(isSessionNotification);
}

export function subscribeDesktopSessionNotifications(
  listener: () => void,
  surface: unknown = globalThis,
): () => void {
  return subscribeDesktopEvent(
    "spool:session-notification-changed",
    listener,
    surface,
  );
}

export function desktopViewedChat(surface: unknown = globalThis): string {
  if (!isDesktopChat(surface) || !("spoolViewedChat" in surface)) return "";
  const chat = surface.spoolViewedChat;
  return typeof chat === "string" &&
    /^[a-zA-Z0-9_][a-zA-Z0-9_-]{7,127}$/.test(chat)
    ? chat
    : "";
}

export function subscribeDesktopSessionView(
  listener: () => void,
  surface: unknown = globalThis,
): () => void {
  return subscribeDesktopEvent("spool:session-view-changed", listener, surface);
}

export function desktopSessionForeground(): boolean | undefined {
  const focused = (globalThis as { spoolSessionForeground?: unknown })
    .spoolSessionForeground;
  return typeof focused === "boolean" ? focused : undefined;
}

export function subscribeDesktopSessionForeground(
  listener: () => void,
): () => void {
  return subscribeDesktopEvent(
    "spool:session-foreground-changed",
    listener,
    globalThis,
  );
}

export function takeDesktopNotification(
  surface: unknown = globalThis,
): DesktopNotificationTarget | null {
  if (!isDesktopChat(surface) || !("spoolNotificationTarget" in surface))
    return null;
  const target = surface.spoolNotificationTarget;
  delete (surface as { spoolNotificationTarget?: unknown })
    .spoolNotificationTarget;
  if (
    typeof target !== "object" ||
    target === null ||
    !("url" in target) ||
    typeof target.url !== "string" ||
    !("user" in target) ||
    typeof target.user !== "string" ||
    !target.url.startsWith("/?") ||
    target.url.length > 512 ||
    !/^[a-zA-Z0-9_][a-zA-Z0-9_-]{7,127}$/.test(target.user)
  )
    return null;
  return { url: target.url, user: target.user };
}

export function subscribeDesktopNotifications(
  listener: () => void,
  surface: unknown = globalThis,
): () => void {
  return subscribeDesktopEvent("spool:notification-changed", listener, surface);
}

function subscribeDesktopEvent(
  event: string,
  listener: (event: Event) => void,
  surface: unknown,
): () => void {
  if (
    !isDesktopChat(surface) ||
    !("addEventListener" in surface) ||
    typeof surface.addEventListener !== "function" ||
    !("removeEventListener" in surface) ||
    typeof surface.removeEventListener !== "function"
  ) {
    return () => {};
  }
  const removeEventListener = surface.removeEventListener.bind(surface);
  surface.addEventListener(event, listener);
  return () => removeEventListener(event, listener);
}

export function subscribeDesktopLocale(
  listener: () => void,
  surface: unknown = globalThis,
): () => void {
  return desktopRuntime(surface)?.on("mygo:locale", listener) ?? (() => {});
}

export function chatPreferences(
  preferences: UIPreferences,
  locale: Locale | undefined,
  surface: unknown = globalThis,
): UIPreferences {
  if (!isDesktopChat(surface)) return preferences;
  // MyGo makes prefers-color-scheme reflect the native theme override, not
  // just the OS setting. Account preferences must not override desktop UI.
  return { theme: "system", language: locale ?? "system" };
}
