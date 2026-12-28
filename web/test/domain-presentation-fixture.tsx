import { typographyPreferences } from "../src/typography";
import { appearancePreferences } from "../src/appearance";
import type { SettingsSnapshot } from "../src/settings-client";

// 仅 loopback 可用的夹具直接运行正式独立入口。
// 业务响应与本地偏好均为当前页面私有的合成数据。
const query = new URLSearchParams(location.search);
const domain = query.get("domain") || "kanban";
const memory = () => {
  const values = new Map<string, string>();
  return {
    get length() {
      return values.size;
    },
    key: (i: number) => [...values.keys()][i] ?? null,
    getItem: (key: string) => values.get(key) ?? null,
    setItem: (key: string, value: string) => {
      values.set(key, String(value));
    },
    removeItem: (key: string) => values.delete(key),
    clear: () => values.clear(),
  };
};
Object.defineProperty(window, "localStorage", {
  value: memory(),
  configurable: true,
});
Object.defineProperty(window, "sessionStorage", {
  value: memory(),
  configurable: true,
});
const savedReadingWidth = query.get("saved-reading-width");
if (savedReadingWidth)
  localStorage.setItem(
    "spool.appearance.v1.reading",
    JSON.stringify({
      version: 1,
      reading: { reading_width: savedReadingWidth },
    }),
  );
localStorage.setItem(
  "spool.ui-preferences.v1",
  JSON.stringify({ theme: "light", language: "en" }),
);
const project = {
  id: "project-fixture",
  name: "Project 中文 日本語 LongEnglishName",
  archived: false,
  shared_chats: false,
  can_create: true,
};
const account = "account-fixture";
const requests: { path: string; method: string }[] = [];
const bridge: string[] = [];
const subscriptions: string[] = [];
const events = new Map<string, Set<(value: unknown) => void>>();
const timer = window.setInterval.bind(window);
let polls = 0;
window.setInterval = ((fn: TimerHandler, ms?: number, ...args: unknown[]) => {
  if ((ms ?? 0) >= 160) polls++;
  return timer(fn, (ms ?? 0) >= 160 ? 3600000 : ms, ...args);
}) as typeof window.setInterval;
const timeout = window.setTimeout.bind(window);
window.setTimeout = ((fn: TimerHandler, ms?: number, ...args: unknown[]) => {
  if ((ms ?? 0) >= 160) polls++;
  return timeout(fn, (ms ?? 0) >= 160 ? 3600000 : ms, ...args);
}) as typeof window.setTimeout;
const settings: SettingsSnapshot = {
  section: "Service",
  message: "",
  preferences: { theme: "light", language: "en" },
  settings: {
    host: "127.0.0.1",
    port: 8787,
    public_url: "",
    idle_minutes: 30,
    history_cache_mib: 64,
    auto_start: true,
    tsnet_enabled: false,
    tsnet_hostname: "fixture",
    tsnet_port: 443,
    proxy_enabled: true,
    use_system_proxy: false,
    proxy_url: "",
    no_proxy: "",
    web_enabled: true,
  },
  open_at_login: false,
  notifications_enabled: false,
  notifications_supported: true,
  update_preferences: {
    automatic_checks: false,
    automatic_installs: false,
    check_interval_minutes: 1440,
  },
  status: {
    Running: true,
    RestartRequired: false,
    Address: "127.0.0.1:8787",
    Error: "",
    Online: [],
  },
  users: Array.from({ length: 30 }, (_, i) => ({
    id: `person-${i}`,
    username: `Person ${i} 中文 日本語`,
    nickname: "",
    admin: false,
    disabled: false,
    online: false,
    created_at: 0,
  })),
  projects: [
    {
      ...project,
      path: "/synthetic/project",
      members: [],
      member_access: {},
      member_own_access: {},
      member_upload: {},
      issues: {
        enabled: false,
        interval_minutes: 30,
        labels: [],
        repository: "",
        user_id: "",
        backend: "codex",
      },
    },
  ],
  library: [],
  agents: [
    {
      backend: "codex",
      enabled: true,
      installed: true,
      executable: "synthetic-codex",
      resolved_path: "/synthetic/bin",
      version: "fixture",
      checked_at: 0,
      catalog: {
        defaultModel: "synthetic-model",
        models: [
          {
            model: "synthetic-model",
            displayName: "Synthetic model",
            supportedReasoningEfforts: [],
          },
        ],
      },
    },
  ],
  updates: {
    Enabled: false,
    Checking: false,
    Installing: false,
    Installed: false,
    Version: "",
    Notes: "",
    Error: "",
    ErrorPhase: "",
    LastCheck: "",
    Downloaded: 0,
    Total: 0,
  },
  version: "fixture",
  database: "/synthetic/database",
  application_log: "/synthetic/log",
  crash_log: "",
  update_log: "",
  github_path: "",
  github_state: "",
  github_message: "",
  github_login: "",
};
const native = window.mygo;
const call = async (method: string, ...args: unknown[]) => {
  bridge.push(method);
  if (method === "DesktopSettings.Snapshot") return structuredClone(settings);
  if (method === "DesktopSettings.Execute") return structuredClone(settings);
  if (method === "DesktopSettings.Action") return true;
  if (method.endsWith("ReleaseHistory"))
    return {
      current_version: "fixture",
      target_version: "fixture",
      releases: [],
    };
  if (method.endsWith("LibraryList")) return [];
  if (method.endsWith("ASRStatus"))
    return { installed: false, installing: false };
  return undefined;
};
Object.assign(window, {
  mygo: {
    ...native,
    on(name: string, listener: (value: unknown) => void) {
      subscriptions.push(name);
      if (!events.has(name)) events.set(name, new Set());
      events.get(name)!.add(listener);
      const stop = native?.on?.(name, listener);
      return () => {
        events.get(name)?.delete(listener);
        stop?.();
      };
    },
    call,
    callWith: (method: string, args: unknown[]) => call(method, ...args),
  },
});
const prose =
  "Mixed prose 中文标点，日本語、I/l/1 and a long English paragraph. ".repeat(
    3,
  );
const threads = Array.from({ length: 24 }, (_, i) => ({
  id: `thread-${i}`,
  number: i + 1,
  project_id: project.id,
  version: 1,
  content_version: 1,
  title: `Thread ${i + 1} 中文 日本語 LongEnglishWord`,
  description: prose,
  acceptance: "Acceptance criteria",
  status: "draft",
  priority: "P2",
  assignee: account,
  labels: ["标签", "Label"],
  collections: [],
  archived: false,
  deleted: false,
  updated_at: 0,
}));
const meetings = Array.from({ length: 20 }, (_, i) => ({
  id: `meeting-${String(i).padStart(4, "0")}`,
  title: `Meeting ${i + 1} 中文 日本語`,
  status: "complete",
  duration_ms: 60000,
  uploaded_ms: 60000,
  created_at: "2026-01-01T12:00:00Z",
  can_manage: true,
}));
const detail = {
  ...meetings[0],
  speakers: { one: "Speaker 中文" },
  device: "Synthetic device",
  notes_chat_id: "notes-fixture",
  chunks: [{ seq: 1, offset_ms: 0, duration_ms: 60000 }],
  chunk_revision: 1,
  segment_revision: 1,
  segments: Array.from({ length: 32 }, (_, i) => ({
    id: `segment-${i}`,
    speaker: "one",
    text: `${i + 1}. ${prose}`,
    start_ms: i * 1000,
    end_ms: (i + 1) * 1000,
  })),
};
const fetchOriginal = window.fetch.bind(window);
window.fetch = async (input, init) => {
  const url = new URL(
    typeof input === "string"
      ? input
      : input instanceof URL
        ? input
        : input.url,
    location.href,
  );
  if (!url.pathname.startsWith("/api/")) return fetchOriginal(input, init);
  const method =
    init?.method || (input instanceof Request ? input.method : "GET");
  requests.push({ path: url.pathname + url.search, method });
  let data: unknown;
  if (method !== "GET")
    throw Error("Fixture forbids business writes: " + url.pathname);
  if (url.pathname === "/api/me")
    data = { user: { id: account }, csrf: "synthetic", meetings_api: true };
  else if (url.pathname === "/api/projects") data = [project];
  else if (url.pathname === "/api/profiles") data = { revision: 1, people: [] };
  else if (url.pathname.endsWith("/kanban"))
    data = { items: threads, collections: [], views: [], can_edit: true };
  else if (url.pathname.endsWith("/chats")) data = [];
  else if (url.pathname.endsWith("/notes/agents"))
    data = {
      agents: [
        {
          backend: "codex",
          enabled: true,
          installed: true,
          workflows: { notes: true, dialogue: true, sections: true },
          catalog: {
            defaultModel: "synthetic-model",
            models: [
              {
                model: "synthetic-model",
                displayName: "Synthetic model",
                supportedReasoningEfforts: [],
              },
            ],
          },
        },
      ],
    };
  else if (url.pathname.endsWith("/notes"))
    data = {
      notes_chat_id: "notes-fixture",
      status: "completed",
      backend: "codex",
      model: "synthetic-model",
      notes: prose.repeat(6),
      can_edit: true,
      task_suggestions: [{ title: "Suggested task 中文", description: prose }],
      saved_drafts: {},
    };
  else if (url.pathname.endsWith("/dialogue/review"))
    data = { status: "complete", revision: 1, updated_count: 1 };
  else if (url.pathname.endsWith("/dialogue"))
    data = {
      status: "complete",
      max_speakers: 8,
      speaker_count: 2,
      revision: 1,
      speaker_names: ["Speaker one", "Speaker two"],
      can_generate: false,
      can_edit_speaker_names: true,
      segments: detail.segments.map((row) => ({
        ...row,
        speaker: 1,
        original_speaker: 1,
      })),
    };
  else if (url.pathname.endsWith("/meetings"))
    data = { meetings, can_record: true, can_manage_recordings: true };
  else if (url.pathname.includes("/meetings/")) data = detail;
  else if (url.pathname.includes("/server-trust"))
    data = { incoming: [], outgoing: [], servers: [] };
  else throw Error("Unexpected synthetic request " + url.pathname);
  return new Response(JSON.stringify(data), {
    headers: { "Content-Type": "application/json" },
  });
};
const fixture = {
  domain,
  // 相邻条目故意同名，锚点不能只使用预览文本；仅编辑本地草稿，不提交提取。
  checklist: threads
    .map(
      (_, i) =>
        `${i % 2 ? "* [x]" : "- [ ]"} ${threads[Math.floor(i / 2)].title}: ${prose}`,
    )
    .join("\n"),
  requests,
  bridge,
  subscriptions,
  get polls() {
    return polls;
  },
  async change(
    mode: "small" | "normal" | "large",
    patch: Record<string, unknown> = {},
  ) {
    await typographyPreferences().update(mode);
    for (const [group, values] of Object.entries(patch))
      await appearancePreferences().update(group as never, values as never);
  },
  emit(name: string, value: unknown) {
    events.get(name)?.forEach((listener) => listener(value));
  },
  recording(url: string) {
    const args = new URL(url, location.origin).searchParams;
    bridge.push("meeting:" + args.get("action"));
    window.dispatchEvent(
      new CustomEvent("spool:meeting-reply", {
        detail: {
          id: args.get("id"),
          snapshot: {
            supported: true,
            state: {
              ...detail,
              project: project.id,
              account,
              local_id: "local-fixture",
              elapsed_ms: 12500,
              uploaded_ms: 10000,
              pending_ms: 2500,
              status: "recording",
              waveform: [12, 34, 57, 15],
            },
          },
        },
      }),
    );
  },
};
Object.assign(window, { domainFixture: fixture });
if (domain === "settings") await import("../src/settings-main");
else if (domain === "meetings") await import("../src/meetings-main");
else await import("../src/kanban-main");
