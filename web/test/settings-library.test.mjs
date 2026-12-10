import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  libraryDraft,
  newLibraryEntry,
  libraryEntryFromDraft,
  LibraryEditor,
  LibraryPage,
} from "../.test-build/components/web/src/settings-library.js";
import { ProjectLibraryBadge } from "../.test-build/components/web/src/sidebar-library.js";
import { SlashCommandMenu } from "../.test-build/components/web/src/slash-command-menu.js";

const t = (key, values = {}) =>
  key.replace(/\{(\w+)\}/g, (_, name) => String(values[name] ?? `{${name}}`));
const render = (Component, props) =>
  renderToStaticMarkup(createElement(Component, props));

test("MCP editor shows configured key names and references without serializing secrets", () => {
  const entry = {
    ...newLibraryEntry("mcp"),
    id: "one",
    name: "Tools",
    env_keys: ["TOKEN"],
    header_keys: ["Authorization"],
    references: [{ id: "project", name: "Project" }],
  };
  const draft = libraryDraft(entry);
  const html = render(LibraryEditor, {
    draft,
    projects: [
      {
        id: "project",
        name: "Project",
        library_bindings: { mcps: [entry.id], skills: [] },
      },
    ],
    onChange() {},
    t,
  });
  assert.match(html, /MCP configuration \(JSON\)/);
  assert.match(html, /Configured environment keys: TOKEN/);
  assert.match(html, /Configured header keys: Authorization/);
  assert.match(html, /Referenced by projects/);
  assert.match(html, /Project/);
  assert.match(html, /role="switch"[^>]*aria-checked="true"/);
  const saved = libraryEntryFromDraft(draft);
  assert.equal("env" in saved.mcp, false);
  assert.equal("headers" in saved.mcp, false);
  for (const key of ["references", "env_keys", "header_keys"])
    assert.equal(key in saved, false);
  draft.config = JSON.stringify({
    transport: "http",
    url: "https://example.test/mcp",
    env: {},
    headers: {},
  });
  assert.deepEqual(libraryEntryFromDraft(draft).mcp.env, {});
  assert.deepEqual(libraryEntryFromDraft(draft).mcp.headers, {});
  draft.config = JSON.stringify({
    transport: "stdio",
    command: "tool",
    env: { TOKEN: "replacement" },
  });
  assert.deepEqual(libraryEntryFromDraft(draft).mcp.env, {
    TOKEN: "replacement",
  });
});

test("invalid MCP JSON remains a validation failure, not a partial save", () => {
  for (const config of [
    "broken",
    "null",
    "[]",
    '{"transport":"ftp"}',
    '{"transport":"stdio","env":null}',
    '{"transport":"stdio","headers":{"Authorization":42}}',
    '{"transport":"stdio","args":"x"}',
    '{"transport":"stdio","unknown":true}',
  ]) {
    const draft = libraryDraft(newLibraryEntry("mcp"));
    draft.config = config;
    assert.throws(() => libraryEntryFromDraft(draft), undefined, config);
    assert.equal(draft.config, config);
  }
});

test("SKILL.md UTF-8 edits preserve other files and executable markers; importing sends no embedded replacement", () => {
  const entry = newLibraryEntry("skill");
  entry.name = "docs";
  entry.skill.files = [
    {
      path: "SKILL.md",
      content: Buffer.from("旧正文").toString("base64"),
      executable: false,
    },
    {
      path: "scripts/run.sh",
      content: Buffer.from("script").toString("base64"),
      executable: true,
    },
    { path: "resources/image.png", content: "AAECAw==", executable: false },
  ];
  const draft = libraryDraft(entry);
  assert.equal(draft.body, "旧正文");
  draft.body = "新正文 日本語";
  const saved = libraryEntryFromDraft(draft);
  const file = saved.skill.files.find((file) => file.path === "SKILL.md");
  assert.equal(
    Buffer.from(file.content, "base64").toString("utf8"),
    draft.body,
  );
  assert.deepEqual(
    saved.skill.files.filter((file) => file.path !== "SKILL.md"),
    entry.skill.files.slice(1),
  );
  assert.equal(
    Buffer.from(entry.skill.files[0].content, "base64").toString("utf8"),
    "旧正文",
  );
  draft.directory = "/local/skill";
  assert.equal("skill" in libraryEntryFromDraft(draft), false);
  const html = render(LibraryEditor, { draft, onChange() {}, t });
  assert.match(html, /Import local Skill directory/);
  assert.match(html, /aria-label="SKILL.md content"[^>]*disabled/);
  assert.match(html, /Import copies files without executing them/);
});

test("Skill display metadata stays separate from SKILL.md native metadata", () => {
  const entry = newLibraryEntry("skill");
  entry.name = "项目检查";
  entry.description = "资源库显示说明";
  entry.skill.name = "inspect-library";
  entry.skill.description = "Inspect project files";
  entry.skill.files = [
    { path: "scripts/check.sh", content: "ZXhpdCAwCg==", executable: true },
  ];
  const draft = libraryDraft(entry);
  draft.body =
    "---\nname: inspect-library\ndescription: Inspect project files\n---\n\n检查项目。\n";
  const saved = libraryEntryFromDraft(draft);
  assert.equal(saved.name, "项目检查");
  assert.equal(saved.description, "资源库显示说明");
  assert.equal(saved.skill.name, "");
  assert.equal(saved.skill.description, "");
  assert.equal(
    Buffer.from(
      saved.skill.files.find((file) => file.path === "SKILL.md").content,
      "base64",
    ).toString("utf8"),
    draft.body,
  );
  assert.deepEqual(
    saved.skill.files.find((file) => file.path === "scripts/check.sh"),
    entry.skill.files[0],
  );
});

test("Library list separates MCPs and Skills and offers local-only creation", () => {
  const html = render(LibraryPage, {
    data: {
      library: [
        { id: "mcp", kind: "mcp", name: "Tools", enabled: true },
        { id: "skill", kind: "skill", name: "Hidden skill", enabled: false },
      ],
    },
    run: async () => {},
    t,
  });
  assert.match(html, /aria-label="Library"/);
  assert.match(html, /MCPs/);
  assert.match(html, /Skills/);
  assert.match(html, /New MCP/);
  assert.match(html, /Tools/);
  assert.doesNotMatch(html, /Hidden skill|<textarea/);
  assert.match(html, /Library is managed only on this Desktop/);
});

test("project badges contain only public counts and are absent without references", () => {
  assert.equal(render(ProjectLibraryBadge, { t }), "");
  assert.equal(render(ProjectLibraryBadge, { items: [], t }), "");
  const html = render(ProjectLibraryBadge, {
    items: [
      {
        kind: "mcp",
        name: "Private name",
        description: "Private description",
        enabled: false,
      },
      { kind: "skill", name: "Skill name" },
      { kind: "skill", name: "Another" },
    ],
    t,
  });
  assert.match(html, /title="1 MCPs · 2 Skills"/);
  assert.match(html, /aria-label="1 MCPs · 2 Skills"/);
  assert.doesNotMatch(html, /Private name|Private description|Skill name/);
});

test("Library Skills keep native command identity and show their source in the slash menu", () => {
  const command = {
    name: "docs",
    displayName: "Docs",
    description: "Generate docs",
    kind: "skill",
    scope: "library",
    builtin: false,
  };
  const html = render(SlashCommandMenu, {
    commands: [command],
    activeIndex: 0,
    onActiveIndex() {},
    onSelect() {},
    t,
  });
  assert.match(html, /data-command="docs"/);
  assert.match(html, /slash-command-group[^>]*>Skills/);
  assert.match(html, /slash-command-source[^>]*>Library/);
  assert.doesNotMatch(html, /System|\/private\/|skill_path/);
  assert.equal(command.kind, "skill");
  assert.equal(command.name, "docs");
});
