import { appURL } from "./app-path";
import { translator } from "./i18n";
import { resolveLanguage, type Locale } from "./preferences";
import { setToolDetailSource, toolDetailCache } from "./tool-detail.js";

setToolDetailSource((path, signal) => api(path, undefined, signal));

let csrf = "";
let language = resolveLanguage("system", navigator.languages);
export function setAPILanguage(locale: Locale) {
  language = locale;
}
export function setCSRF(value: string) {
  if (csrf !== value) toolDetailCache.clear();
  csrf = value;
}
export function getCSRF() {
  return csrf;
}

export function newRequestID(): string {
  // 局域网 HTTP 可能没有 randomUUID；非安全上下文仍可使用 getRandomValues。
  return crypto.randomUUID?.() ?? Array.from(
    crypto.getRandomValues(new Uint8Array(16)),
    byte => byte.toString(16).padStart(2, "0"),
  ).join("");
}

export function dshCompactEventsURL(url: URL) {
  url.searchParams.set("dsh_compact", "1");
  url.searchParams.set("dsh_goal", "1");
  url.searchParams.set("dsh_goal_work", "1");
  url.searchParams.set("dsh_plan_work", "1");
  url.searchParams.set("dsh_library", "1");
  return url;
}

export class APIError extends Error {
  constructor(
    message: string,
    readonly status: number,
    readonly code = "",
    readonly data?: unknown,
  ) {
    super(message);
    this.name = "APIError";
  }
}

export async function api<T>(
  path: string,
  body?: unknown,
  signal?: AbortSignal,
  method = body === undefined ? "GET" : "POST",
): Promise<T> {
  const multipart = body instanceof FormData;
  const lazyPath = path.startsWith("/chats/") && !path.includes("/tool-detail?")
    ? path + (path.includes("?") ? "&" : "?") + "tool_details=lazy" : path;
  const response = await fetch(appURL("/api" + lazyPath), {
    method,
    credentials: "same-origin",
    cache: "no-store",
    signal,
    headers: {
      "X-UI-Language": language,
      "X-Spool-Client-Capabilities": "agent-profiles-v1, dsh-native-v1, dsh-compact-v1, dsh-goal-v1, dsh-goal-work-v1, dsh-plan-work-v1, dsh-library-v1",
      ...(body === undefined
        ? {}
        : {
            ...(!multipart && { "Content-Type": "application/json" }),
            "X-CSRF-Token": csrf,
          }),
    },
    body:
      body === undefined ? undefined : multipart ? body : JSON.stringify(body),
  });
  const data = await response.json().catch(() => {
    const message = translator(language)(
      "The server returned an invalid response",
    );
    // A connection may fail after 200 headers arrive but before the JSON body
    // finishes. Never pass a fabricated error object to success handlers
    // that will treat it as a chat, transcript or navigation snapshot.
    if (response.ok) throw new APIError(message, response.status);
    return { error: message };
  });
  // A cancelled request from a previous session must not expire the current one.
  signal?.throwIfAborted();
  if (!response.ok) {
    if (response.status === 401 && path !== "/login")
      window.dispatchEvent(new Event("auth-expired"));
    throw new APIError(
      data?.error ||
        `${translator(language)("Request failed")} (${response.status})`,
      response.status,
      typeof data?.code === "string" ? data.code : "",
      data,
    );
  }
  return data as T;
}
