import { useState } from "react";
import { createRoot } from "react-dom/client";
import { usePresentation } from "../src/use-presentation";
import { typographyPreferences } from "../src/typography";
import { appearancePreferences, documentAppearance } from "../src/appearance";
import { translator } from "../src/i18n";
import { WikiReader } from "../src/wiki/reader";
import { WikiQuestionWindow } from "../src/wiki/question-window";
import { WikiLoginDialog } from "../src/wiki/login-dialog";
import { GitPanel } from "../src/git-panel";
import { WebPanel } from "../src/web-panel";
import { FileSidebarHeader } from "../src/file-sidebar-header";
import { Sidebar } from "../src/sidebar";
import { DesktopServerTabBar } from "../src/desktop-servers";
import { DirectMessagePanel } from "../src/direct-message-panel";
import { PeopleGroupPicker } from "../src/people-group-picker";
import { AvatarDialog } from "../src/avatar-dialog";
import { ADBPairingInvitations } from "../src/adb-pairing-dialog";
import { ApprovalCard } from "../src/approval-card";
import { VoiceMessageBubble } from "../src/voice-message";
import { ChatTitleMenu } from "../src/chat-title-menu";
import { ActivityDetail } from "../src/tool-activity";
import { FileDownloadStatus } from "../src/use-file-download";
import { ReleaseHistoryVersions } from "../src/release-notes";
import { AppearanceDialog } from "../src/appearance-dialog";
import { DelegationPreferencesSettings } from "../src/delegation-preferences";
import { ComposerSendButton } from "../src/composer-send-button";
import { ChatComposer, ChatComposerControls } from "../src/chat-composer";
import type { UIPreferences } from "../src/preferences";
import type { Chat, ApprovalRequest } from "../src/types";
import type { WikiHost } from "../src/wiki/host";
import type { WikiBundle } from "../src/wiki/model";
import "../src/style.css";
import "../src/wiki/reader.css";

// The fixture only supplies private synthetic data to production components.
// No fixture markup implements a menu, editor, media player, or modal.
const memory = () => {
  const values = new Map<string, string>();
  return {
    get length() {
      return values.size;
    },
    key: (i: number) => [...values.keys()][i] ?? null,
    getItem: (key: string) => values.get(key) ?? null,
    setItem: (key: string, value: string) => values.set(key, String(value)),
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
const savedReadingWidth = new URLSearchParams(location.search).get(
  "saved-reading-width",
);
if (savedReadingWidth)
  localStorage.setItem(
    "spool.appearance.v1.reading",
    JSON.stringify({
      version: 1,
      reading: { reading_width: savedReadingWidth },
    }),
  );
const requests: string[] = [],
  operations: string[] = [];
const t = translator("en");
const prose =
  "Readable 中文标点，日本語、I/l/1 and mixed English prose with a complete paragraph. ".repeat(
    4,
  );
const markdown =
  "# Question title\n\n" +
  Array.from({ length: 32 }, (_, i) => `## Section ${i}\n\n${prose}`).join(
    "\n\n",
  ) +
  '\n\n```ts\nconst answer = "中文";\n```';
const project = {
  id: "project-fixture",
  name: "Project 中文 日本語 LongEnglishName",
  archived: false,
  shared_chats: false,
};
const person = {
  id: "person-fixture",
  username: "Person 中文 日本語",
  nickname: "",
};
const people = Array.from({ length: 24 }, (_, i) => ({
  id: `person-${i}`,
  username: `Person ${i} 中文 日本語`,
  nickname: "",
}));
const chats = Array.from({ length: 30 }, (_, i) => ({
  id: `chat-${i}`,
  project_id: project.id,
  title: `Chat ${i} 中文 日本語`,
  backend: "codex",
  status: "idle",
  transcript: { parts: [] },
  turns: [],
  updated_at: 1,
})) as Chat[];
const question: Chat = {
  id: "question-fixture",
  project_id: project.id,
  backend: "deepseek-harness",
  status: "completed",
  title: "Wiki conversation",
  updated_at: 1,
  can_control: true,
  transcript: {
    parts: [
      {
        role: "user",
        kind: "text",
        text: "Wiki question:\nQuestion 中文 日本語",
      },
      {
        role: "assistant",
        kind: "text",
        text: markdown,
        id: "answer",
        text_origin: "model",
      },
    ],
  },
  turns: [
    {
      id: "turn-fixture",
      status: "completed",
      started_at: 1,
      part_start: 0,
      input_end: 1,
      part_end: 2,
    },
  ],
} as Chat;
const revisions = Array.from({ length: 24 }, (_, i) => ({
  revision_id: `revision-${i}`,
  parent_revision_id: "",
  kind: "create",
  created_at: "2026-01-01T12:00:00Z",
  source_sha: "synthetic",
  source_dirty: false,
  validation: "passed",
  summary: prose,
  revision_context: {
    id: `task-${i}`,
    requests: [
      {
        text: prose,
        context: prose,
        resolution: prose,
        status: "completed",
        files: ["index.md"],
      },
    ],
  },
}));
let emptyWiki = false;
const bundle = {
  project_id: project.id,
  account_id: person.id,
  project_name: project.name,
  status: "published",
  updating: false,
  state: {
    revision_id: "revision-0",
    source_sha: "synthetic",
    source_dirty: false,
    updated_at: "2026-01-01T12:00:00Z",
  },
  revision: revisions[0],
  revisions,
  documents: [
    { path: "index.md", title: "Overview 中文", content: markdown },
    {
      path: "domains/linked.md",
      title: "Linked 日本語",
      content: "# Linked\n\n" + prose,
    },
  ],
  graph: {},
  changes: markdown,
} as WikiBundle;
const host: WikiHost = {
  project: project.id,
  account: person.id,
  server: "synthetic",
  locale: "en",
  t,
  async read(revision) {
    requests.push(`wiki:${revision}`);
    return { ...bundle, documents: emptyWiki ? [] : bundle.documents };
  },
  async source(ref) {
    requests.push(`source:${ref.path}`);
    return {
      path: ref.path,
      kind: "text",
      content: "const source = 1;",
      media_type: "text/plain",
    } as never;
  },
  questions: {
    async agents() {
      requests.push("question:agents");
      return {
        can_ask: true,
        wiki_steering: true,
        agents: [
          {
            backend: "deepseek-harness",
            enabled: true,
            installed: true,
            catalog: {
              models: [{ model: "synthetic", displayName: "Synthetic model" }],
            },
          },
        ],
      } as never;
    },
    async read() {
      requests.push("question:read");
      return structuredClone(question);
    },
    async permissions() {
      requests.push("question:permissions");
      return {
        current: "read-only",
        default: "read-only",
        modes: [{ id: "read-only", available: true }],
      } as never;
    },
    async create() {
      operations.push("question:create");
      return structuredClone(question);
    },
    async history() {
      requests.push("question:history");
      return structuredClone(question);
    },
    async send() {
      throw Error("Presentation must not send a question");
    },
    async queue() {
      throw Error("Presentation must not queue a question");
    },
    async stop() {
      throw Error("Presentation must not stop a question");
    },
    async approve() {
      throw Error("Presentation must not approve a question");
    },
  },
};
const files = Array.from({ length: 30 }, (_, i) => ({
  path: `src/file-${i}.ts`,
  status: i === 0 ? "MM" : " M",
  staged: i === 0,
  unstaged: true,
  untracked: false,
  additions: i + 1,
  deletions: i,
  staged_additions: 1,
  staged_deletions: 0,
}));
const git = {
  repository: true,
  branch: "feature/中文",
  commit: "synthetic-head",
  writable: true,
  index: "synthetic-index",
  remote: "origin",
  remote_branch: "feature/中文",
  upstream: "origin/feature",
  remote_allowed: true,
  ahead: 2,
  behind: 1,
  files,
  commits: Array.from({ length: 30 }, (_, i) => ({
    id: `commit-${i}`,
    subject: `Commit ${i} 中文 日本語`,
    message: prose,
    author: person.username,
    time: 100 + i,
    tags: i === 0 ? ["release"] : [],
  })),
};
// 仅分页回归启用游标；其他展示用例继续使用原来的完整快照。
const gitPageSize = Number(
  new URLSearchParams(location.search).get("git_page_size"),
);
const delegationPreferences = {auto_delegate: false, auto_send: false, parent_review: false, include_remote: false};
const originalFetch = window.fetch.bind(window);
window.fetch = async (input, init) => {
  const url = new URL(
    typeof input === "string"
      ? input
      : input instanceof URL
        ? input
        : input.url,
    location.href,
  );
  if (!url.pathname.startsWith("/api/")) return originalFetch(input, init);
  requests.push(`${init?.method ?? "GET"}:${url.pathname}${url.search}`);
  if (url.pathname.endsWith("/delegation-preferences")) {
    if (init?.method === "POST") Object.assign(delegationPreferences, JSON.parse(String(init.body)));
    return Response.json(delegationPreferences);
  }
  if (init?.method && init.method !== "GET")
    throw Error("Unexpected fixture write");
  let value: unknown;
  if (url.pathname.endsWith("/git")) {
    value =
      url.searchParams.get("view") === "diff"
        ? {
            path: url.searchParams.get("path"),
            patch:
              "diff --git a/file b/file\n@@ -1,80 +1,80 @@\n" +
              Array.from(
                { length: 80 },
                (_, i) =>
                  `${i % 2 ? "+" : "-"}const item${i} = '${"wide-source".repeat(16)}';`,
              ).join("\n"),
            binary: false,
            truncated: false,
          }
        : git;
    if (url.searchParams.get("view") === "history" && gitPageSize > 0) {
      const offset = Number(url.searchParams.get("cursor") || 0);
      value = {
        ...git,
        commits: Array.from({ length: gitPageSize }, (_, i) => ({
          ...git.commits[i % git.commits.length],
          id: `commit-${offset + i}`,
          subject: `Commit ${offset + i} 中文 日本語`,
        })),
        next_cursor:
          offset + gitPageSize < 120 ? String(offset + gitPageSize) : undefined,
      };
    }
  } else if (url.pathname.endsWith("/kanban"))
    value = { items: [], collections: [], views: [], can_edit: true };
  else if (url.pathname.endsWith("/chats")) value = [];
  else throw Error(`Unexpected fixture read ${url.pathname}`);
  return new Response(JSON.stringify(value), {
    headers: { "Content-Type": "application/json" },
  });
};
// Keep ordinary polling registered, but outside a short typography assertion.
const interval = window.setInterval.bind(window),
  timeout = window.setTimeout.bind(window);
window.setInterval = ((fn: TimerHandler, ms?: number, ...args: unknown[]) =>
  interval(
    fn,
    (ms ?? 0) >= 200 ? 3600000 : ms,
    ...args,
  )) as typeof window.setInterval;
window.setTimeout = ((fn: TimerHandler, ms?: number, ...args: unknown[]) =>
  timeout(
    fn,
    (ms ?? 0) >= 200 ? 3600000 : ms,
    ...args,
  )) as typeof window.setTimeout;
const approval = {
  id: "approval-fixture",
  kind: "tool",
  title: "Approval 中文 日本語",
  reason: prose,
  detail: "echo 'synthetic 中文 日本語 I/l/1'",
  json_form: true,
  schema: { type: "object", properties: { enabled: { type: "boolean" } } },
  fields: [
    { name: "answer", type: "string", label: "Answer 中文", required: true },
    {
      name: "config",
      type: "json",
      label: "JSON config",
      default: { enabled: true },
    },
  ],
  decisions: [
    { id: "allow", label: "Allow once", kind: "approve", description: "Only this synthetic request." },
    { id: "deny", label: "Deny", kind: "deny" },
  ],
} as unknown as ApprovalRequest;

function App() {
  const [domain, setDomain] = useState(
    new URLSearchParams(location.search).get("domain") || "wiki",
  );
  const [ui, setUI] = useState<UIPreferences>({
    theme: "light",
    language: "en",
  });
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [actionsDisabled, setActionsDisabled] = useState(false);
  const authenticated = domain !== "settings-logged-out";
  const [draft, setDraft] = useState("");
  const [fileSearchOpen, setFileSearchOpen] = useState(false);
  const [selected, select] = useState("chat-0");
  const [collapsed, collapse] = useState({
    pinned: false,
    projects: false,
    recents: false,
  });
  const { t, locale } = usePresentation(ui);
  Object.assign(window, {
    chromeFixture: {
      requests,
      operations,
      host,
      setDomain,
      disableActions: setActionsDisabled,
      empty(value: boolean) {
        emptyWiki = value;
      },
      theme(value: "light" | "dark") {
        setUI({ ...ui, theme: value });
      },
      async change(
        mode: "small" | "normal" | "large",
        patch: Record<string, unknown> = {},
      ) {
        await typographyPreferences().update(mode);
        for (const [group, values] of Object.entries(patch))
          await appearancePreferences().update(group as never, values as never);
      },
      snapshot: () => documentAppearance().getSnapshot(),
    },
  });
  const close = () => operations.push("close");
  if (domain === "composer-actions")
    return (
      <main style={{ padding: 32, maxWidth: 720 }}>
        {["send", "stop", "stopping", "record", "recording", "voice-ready"].map((state) => (
          <section key={state} data-composer-action={state}>
            <h2>{state}</h2>
            <ChatComposer onSubmit={(event) => { event.preventDefault(); operations.push("send"); }}>
              <ChatComposerControls
                tools={<button type="button" className="icon" aria-label="Other action">+</button>}
                actions={<ComposerSendButton
                  active={state === "stop" || state === "stopping"}
                  stopping={state === "stopping"}
                  disabled={state === "stopping" || actionsDisabled}
                  voiceCapture={state === "record" || state === "recording" ? {
                    active: state === "recording",
                    start: () => operations.push("record-start"),
                    finish: () => operations.push("record-finish"),
                    cancel: () => operations.push("record-cancel"),
                  } : undefined}
                  recordedVoice={state === "voice-ready"}
                  t={t}
                  onStop={() => operations.push("stop")}
                />}
              />
            </ChatComposer>
          </section>
        ))}
      </main>
    );
  if (domain === "release")
    return (
      <section className="desktop-settings-shell">
        <ReleaseHistoryVersions
          t={t}
          history={{
            current_version: "1.0.0",
            target_version: "1.0.1",
            releases: [
              {
                version: "1.0.1",
                name: "Synthetic release",
                url: "https://example.invalid/release",
                published_at: "",
                prerelease: false,
                body: prose + "\n\n- " + prose + "\n\n> " + prose,
              },
            ],
          }}
        />
      </section>
    );
  if (domain === "wiki") return <WikiReader host={host} />;
  if (domain === "question")
    return (
      <div className="wiki-shell">
        <WikiQuestionWindow
          host={host}
          open
          initialChatID={question.id}
          document={{ path: "index.md", title: "Overview 中文" }}
          revision="revision-0"
          components={{}}
          onClose={close}
          onChatChange={() => {}}
        />
      </div>
    );
  if (domain === "login")
    return (
      <div className="wiki-shell">
        <WikiLoginDialog
          t={t}
          onClose={close}
          onSignedIn={() => operations.push("login")}
        />
      </div>
    );
  if (domain === "git")
    return (
      <div
        className="file-sidebar"
        style={{ width: "100%", height: "100dvh", position: "static" }}
      >
        <GitPanel
          base="/projects/project-fixture"
          scope="synthetic"
          active
          ready
          refresh={0}
          t={t}
        />
      </div>
    );
  if (domain === "web")
    return (
      <div
        className="file-sidebar"
        style={{ width: "100%", height: "100dvh", position: "static" }}
      >
        <WebPanel active t={t} onProject={close} onClose={close} />
      </div>
    );
  if (domain === "direct")
    return (
      <DirectMessagePanel
        user="self"
        peer={person}
        people={people}
        unread={{}}
        connected
        status="online"
        messages={Array.from({ length: 30 }, (_, i) => ({
          id: `message-${i}`,
          request_id: `request-${i}`,
          from: i % 2 ? person.id : "self",
          to: i % 2 ? "self" : person.id,
          text: prose,
          sent_at: 1000 + i,
        }))}
        draft={draft}
        sending={false}
        locale={locale}
        t={t}
        onSend={async () => {
          throw Error("Presentation must not send");
        }}
        onDraftChange={setDraft}
        onPeer={close}
        onClose={close}
      />
    );
  if (domain === "group")
    return (
      <PeopleGroupPicker
        people={people}
        t={t}
        onClose={close}
        onDone={close}
        onSubmit={async () => {
          throw Error("Presentation must not submit");
        }}
      />
    );
  if (domain === "avatar")
    return (
      <AvatarDialog
        user={person}
        t={t}
        onClose={close}
        onSave={async () => {
          throw Error("Presentation must not save");
        }}
      />
    );
  if (domain === "pairing")
    return (
      <ADBPairingInvitations
        invitations={[0, 1].map(
          (i) =>
            ({
              id: `invitation-${i}`,
              device: `Synthetic phone ${i} 中文`,
              deadline: performance.now() + 60000,
              qr: "data:image/svg+xml,<svg xmlns='http://www.w3.org/2000/svg'/>",
            }) as never,
        )}
        t={t}
      />
    );
  if (domain === "approval")
    return (
      <section className="app" style={{ display: "block", overflow: "auto" }}>
        <ApprovalCard
          request={approval}
          chatID="synthetic"
          turnID="synthetic"
          t={t}
          onError={close}
          onDecision={async () => {
            throw Error("Presentation must not decide");
          }}
        />
      </section>
    );
  if (domain === "voice")
    return (
      <VoiceMessageBubble
        voice={{
          id: "voice-fixture",
          media_type: "audio/wav",
          size: 44 + 16000 * 2 * 60,
          url: "/fixture.wav",
          duration_ms: 60000,
          waveform: [12, 28, 40, 64, 32],
        }}
        text={prose}
        t={t}
      />
    );
  if (domain === "tool")
    return (
      <ActivityDetail
        t={t}
        activity={{
          kind: "write",
          label: "Edit file 中文",
          detail: prose,
          use: {
            kind: "tool_use",
            role: "assistant",
            name: "apply_patch",
            text: "*** Begin Patch\n*** Update File: example.ts\n@@\n-const value = 1;\n+const value = 2;\n*** End Patch",
          },
        }}
      />
    );
  if (domain === "tool-raw")
    return (
      <ActivityDetail
        t={t}
        activity={{
          kind: "shell",
          label: "Run command 中文",
          detail: prose,
          use: {
            kind: "tool_use",
            role: "assistant",
            name: "shell",
            text: "printf '中文 日本語 I/l/1'\n".repeat(24),
          },
          result: {
            kind: "tool_result",
            role: "user",
            text: "Synthetic output 中文 日本語 I/l/1\n".repeat(12),
          },
        }}
      />
    );
  if (domain === "tool-task")
    return (
      <ActivityDetail
        t={t}
        activity={{
          kind: "task",
          label: "Inspect example.ts",
          detail: prose,
          use: {
            kind: "tool_use",
            role: "assistant",
            name: "task",
            text: "Inspect example.ts",
            tool: {
              kind: "task",
              version: "fixture",
              bytes: 0,
              status: "completed",
              task: {
                id: "synthetic-task",
                prompt: "Inspect example.ts 中文 日本語 I/l/1",
                steps: [{ kind: "read", path: "example.ts", status: "completed" }],
                summary: "Checked example.ts.\n\n```ts\nconst value = 2;\n```",
              },
            },
          },
        }}
      />
    );
  if (domain === "download")
    return (
      <FileDownloadStatus
        notice={{
          state: "downloading",
          name: "File 中文 日本語.ts",
          received: 1024,
          total: 8192,
          canCancel: true,
        }}
        t={t}
        dismiss={close}
        cancel={close}
      />
    );
  if (domain === "menu")
    return (
      <div className="workspace" style={{ height: "100dvh" }}>
        <header>
          <ChatTitleMenu
            title="Chat 中文 日本語"
            t={t}
            pinned={false}
            onTogglePin={close}
            onRename={async () => {
              operations.push("rename");
            }}
            onArchive={async () => {
              operations.push("archive");
            }}
            onDelete={async () => {
              operations.push("delete");
            }}
            onError={close}
          />
        </header>
      </div>
    );
  return (
    <div className="app">
      {settingsOpen && <AppearanceDialog
        preferences={ui} saving={false} version="synthetic" title={t("Settings")} t={t}
        onChange={setUI} onClose={() => setSettingsOpen(false)}
        serverSettings={authenticated ? {
          serverName: "Synthetic server", accountName: person.username, version: "synthetic",
          children: <DelegationPreferencesSettings userID={person.id} capability={true} t={t} />,
        } : undefined}
      />}
      <Sidebar
        serverIdentity="synthetic"
        serverSelection="synthetic"
        serverName="Synthetic server"
        user={authenticated ? person : null}
        projects={[project]}
        chats={chats}
        pinned={chats.slice(0, 5).map((chat) => chat.id)}
        notifications={{}}
        collapsed={collapsed}
        onToggleSection={(section) =>
          collapse({ ...collapsed, [section]: !collapsed[section] })
        }
        project={project.id}
        chatID={selected}
        active
        open
        posting={false}
        width={280}
        t={t}
        locale={locale}
        resolveProfile={(id) => ({ id, username: id, nickname: "" })}
        onChat={(chat) => select(chat.id)}
        onThreadChat={close}
        onClose={close}
        onResize={close}
        onTogglePin={close}
        onRename={async () => {}}
        onArchive={async () => {}}
        onDelete={async () => {}}
        onError={close}
        onNew={close}
        onSettings={() => setSettingsOpen(true)}
        onRemoteConnect={close}
        remoteConnected={false}
        onAvatar={close}
        onLogout={close}
        onDiscardLocalMeeting={close}
      />
      <section className="workspace">
        {domain === "layout" ? (
          <header>
            <div className="heading">
              <div className="heading-copy has-agent">
                <div className="chat-heading">
                  <ChatTitleMenu
                    title="Chat 中文 日本語 LongEnglishName"
                    t={t}
                    pinned={false}
                    onTogglePin={close}
                    onRename={async () => {}}
                    onArchive={async () => {}}
                    onDelete={async () => {}}
                    onError={close}
                  />
                </div>
                <span className="heading-project">
                  <span className="heading-project-name">{project.name}</span>
                  <button className="heading-project-new icon" aria-label="New project chat" onClick={close}>+</button>
                </span>
              </div>
            </div>
            <div className="header-actions">
              <button className="icon" aria-label="Latest" onClick={close}>↓</button>
            </div>
          </header>
        ) : <DesktopServerTabBar
          t={t}
          servers={
            {
              selected: "one",
              selection: "one",
              entries: [
                {
                  id: "one",
                  name: "Server 中文 LongEnglishName",
                  status: "connected",
                },
                { id: "two", name: "Server 日本語", status: "disconnected" },
              ],
            } as never
          }
        />}
      </section>
      {domain === "layout" && <aside className="file-sidebar">
        <FileSidebarHeader
          name="Files 中文 日本語"
          t={t}
          search={{
            isOpen: fileSearchOpen,
            onOpen: () => setFileSearchOpen(true),
            onClose: () => setFileSearchOpen(false),
            onChange: () => {},
          }}
          onClose={close}
        />
      </aside>}
    </div>
  );
}
createRoot(document.getElementById("root")!).render(<App />);
