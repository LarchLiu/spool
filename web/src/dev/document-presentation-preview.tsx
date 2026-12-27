import { useEffect, useMemo, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import { ApplicationBoundary } from "../application-boundary";
import { usePresentation } from "../use-presentation";
import { typographyPreferences } from "../typography";
import { appearancePreferences, documentAppearance } from "../appearance";
import { WikiReader } from "../wiki/reader";
import type { WikiHost } from "../wiki/host";
import type { WikiBundle } from "../wiki/model";
import { FileContent } from "../file-content";
import { Sidebar } from "../sidebar";
import type { Chat } from "../types";
import { ActivityDetail } from "../tool-activity";
import type { UIPreferences } from "../preferences";
import fixtures from "../../../ui/typography-fixtures.json";
import "../style.css";
import "../wiki/reader.css";
import "./document-presentation-preview.css";

if (!import.meta.env.DEV) throw new Error("文档呈现预览不能在生产环境运行。");

function DocumentPresentationPreview() {
  const [ui, setUI] = useState<UIPreferences>({
    theme: "light",
    language: "en",
  });
  const { t, locale, theme } = usePresentation(ui);
  const [surface, setSurface] = useState("wiki");
  const [selectedChat, setSelectedChat] = useState("chat-0");
  const [collapsed, setCollapsed] = useState({
    pinned: false,
    projects: false,
    recents: false,
  });
  const requests = useRef<string[]>([]);
  const sample = fixtures.samples[locale];
  const markdown = useMemo(
    () =>
      new URLSearchParams(location.search).has("plain-wiki")
        ? sample.paragraph.repeat(3)
        : [
            ...Array.from(
              { length: 6 },
              (_, index) => `${"#".repeat(index + 1)} ${sample.heading}`,
            ),
            ...Array.from(
              { length: 14 },
              (_, index) => `Section ${index}. ${sample.paragraph.repeat(3)}`,
            ),
            `- ${sample.paragraph}\n  - ${sample.quote}\n    - ${sample.secondary}`,
            `> ${sample.quote}\n>\n> > ${sample.paragraph}`,
            `Inline \`inline-code\` · **\`bold-code\`** · *\`italic-code\`* · [${sample.heading}](https://example.invalid)`,
            '```ts\nconst label = "Hello 你好"; // syntax\n\tconst value = 42;\n' +
              "x".repeat(220) +
              "\n```",
            `> \`\`\`text\n> ${"long-unbroken-path".repeat(15)}\n> \`\`\``,
            `| ${sample.heading} | ${sample.secondary} |\n| --- | --- |\n| ${"wide-cell".repeat(20)} | ${sample.paragraph} |`,
            ...Array.from(
              { length: 8 },
              (_, index) => `## End ${index}\n\n${sample.paragraph.repeat(3)}`,
            ),
          ].join("\n\n"),
    [sample],
  );
  const projects = Array.from({ length: 6 }, (_, index) => ({
    id: `project-${index}`,
    name: `${sample.navigation} ${index}`,
    archived: false,
    shared_chats: false,
  }));
  const chats: Chat[] = Array.from({ length: 24 }, (_, index) => ({
    id: `chat-${index}`,
    project_id: projects[index % 6].id,
    title: `${sample.title} ${index}`,
    backend: "codex",
    status: "idle",
    transcript: { parts: [] },
    turns: [],
    updated_at: Date.parse(fixtures.timestamp) - index * 60000,
  }));
  const source =
    Array.from(
      { length: 90 },
      (_, index) => `\tconst item${index} = "${sample.secondary}"; // ${index}`,
    ).join("\n") +
    "\n" +
    "x".repeat(220);
  const host = useMemo<WikiHost>(() => {
    const revisions = ["r2", "r1"].map((revision_id) => ({
      revision_id,
      parent_revision_id: "",
      kind: "create",
      created_at: fixtures.timestamp,
      source_sha: "synthetic",
      source_dirty: false,
      validation: "passed",
      summary: revision_id,
    }));
    const bundle: WikiBundle = {
      project_id: "document-preview",
      account_id: "synthetic",
      project_name: sample.title,
      status: "published",
      updating: false,
      state: {
        revision_id: "r2",
        source_sha: "synthetic",
        source_dirty: false,
        updated_at: fixtures.timestamp,
      },
      revision: revisions[0],
      revisions,
      documents: [
        { path: "index.md", title: sample.heading, content: markdown },
      ],
      graph: {},
      changes: "",
    };
    return {
      project: bundle.project_id,
      account: bundle.account_id,
      server: "local",
      locale,
      t,
      async read(id) {
        requests.current.push(id);
        return {
          ...bundle,
          documents: [
            {
              ...bundle.documents[0],
              content:
                id === "r1"
                  ? markdown.replace("Hello 你好", "Before")
                  : markdown,
            },
          ],
        };
      },
      async source(ref) {
        requests.current.push(ref.path);
        return {
          path: ref.path,
          content: source,
          media_type: "text/plain",
        } as never;
      },
      questions: {} as WikiHost["questions"],
    };
  }, [locale, t, markdown, sample, source]);
  useEffect(() => {
    Object.assign(window, {
      spoolDocumentPresentation: {
        typography: typographyPreferences(),
        appearance: appearancePreferences(),
        snapshot: () => documentAppearance().getSnapshot(),
        setUI,
        setSurface,
        requests: requests.current,
      },
    });
    return () => {
      delete (window as Window & { spoolDocumentPresentation?: unknown })
        .spoolDocumentPresentation;
    };
  }, []);
  return (
    <main className="dp-preview">
      {surface === "sidebar" ? (
        <Sidebar
          serverIdentity="synthetic"
          serverSelection="synthetic"
          serverName="Preview server"
          user={{
            id: "synthetic",
            username: "reader",
            nickname: sample.speaker,
          }}
          projects={projects}
          chats={chats}
          notifications={{}}
          pinned={chats.slice(0, 10).map((chat) => chat.id)}
          collapsed={collapsed}
          onToggleSection={(section) =>
            setCollapsed((previous) => ({
              ...previous,
              [section]: !previous[section],
            }))
          }
          project={chats.find((chat) => chat.id === selectedChat)!.project_id}
          chatID={selectedChat}
          active
          open={false}
          posting={false}
          width={360}
          t={t}
          locale={locale}
          resolveProfile={(id) => ({ id, username: id, nickname: id })}
          onChat={(chat) => setSelectedChat(chat.id)}
          onThreadChat={() => {}}
          onClose={() => {}}
          onResize={() => {}}
          onTogglePin={() => {}}
          onRename={async () => {}}
          onArchive={async () => {}}
          onDelete={async () => {}}
          onError={() => {}}
          onNew={() => {}}
          onSettings={() => {}}
          onServerSettings={() => {}}
          onRemoteConnect={() => {}}
          remoteConnected={false}
          onAvatar={() => {}}
          onLogout={() => {}}
          onDiscardLocalMeeting={() => {}}
        />
      ) : surface === "wiki" ? (
        <WikiReader host={host} />
      ) : surface === "tool" ? (
        <ActivityDetail
          t={t}
          activity={{
            kind: "write",
            label: "Edit file",
            detail: "",
            use: {
              kind: "tool_use",
              role: "assistant",
              name: "apply_patch",
              text: "*** Begin Patch\n*** Update File: example.ts\n@@\n-const value = 1;\n+const value = 2;\n*** End Patch",
            },
          }}
        />
      ) : (
        <section className="file-preview">
          <FileContent
            file={{
              path: surface === "markdown" ? "index.md" : "example.ts",
              name: surface === "markdown" ? "index.md" : "example.ts",
              kind: "text",
              media_type: "text/plain",
              content: surface === "markdown" ? markdown : source,
              size: source.length,
              truncated: false,
            }}
            serverIdentity="synthetic"
            accountID="synthetic"
            project="document-preview"
            target={{ path: "example.ts" }}
            active
            locale={locale}
            t={t}
            theme={theme}
            onOpen={() => {}}
          />
        </section>
      )}
    </main>
  );
}
createRoot(document.getElementById("root")!).render(
  <ApplicationBoundary>
    <DocumentPresentationPreview />
  </ApplicationBoundary>,
);
