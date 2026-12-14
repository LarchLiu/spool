import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  libraryDraft,
  newLibraryEntry,
  libraryEntryFromDraft,
  librarySaveCommand,
  LibraryEditor,
  LibraryPage,
} from "../.test-build/components/web/src/settings-library.js";
import {
  applyMCPJSON,
  parseMCPJSON,
  setBearerToken,
  clearBearerToken,
  undoBearerToken,
  saveMCPDraft,
  newCredentialRow,
} from "../.test-build/components/web/src/settings-mcp.js";
import { projectLibraryTitle } from "../.test-build/components/web/src/sidebar-library.js";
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
  draft.mcp = applyMCPJSON(
    draft.mcp,
    JSON.stringify({
      transport: "http",
      url: "https://example.test/mcp",
      env: {},
      headers: {},
    }),
  );
  assert.deepEqual(libraryEntryFromDraft(draft).mcp.env, {});
  assert.deepEqual(libraryEntryFromDraft(draft).mcp.headers, {});
  draft.mcp = applyMCPJSON(
    draft.mcp,
    JSON.stringify({
      transport: "stdio",
      command: "tool",
      env: { TOKEN: "replacement" },
    }),
  );
  assert.deepEqual(libraryEntryFromDraft(draft).mcp.env, {
    TOKEN: "replacement",
  });
});

test("SSE keeps its canonical transport and credentials without extra request fields", () => {
  const json = JSON.stringify({ transport: "sse", url: "https://example.test/events" });
  const fresh = libraryDraft(newLibraryEntry("mcp"));
  fresh.entry.name = "Legacy tools";
  fresh.mcp = applyMCPJSON(fresh.mcp, json);
  const freshCommand = librarySaveCommand(fresh);
  assert.deepEqual(freshCommand.item.mcp, { transport: "sse", url: "https://example.test/events" });
  assert.equal(Object.hasOwn(freshCommand, "library_sse"), false);
  assert.equal(Object.hasOwn(freshCommand.item, "supportsSSE"), false);
  assert.equal(Object.hasOwn(freshCommand.item.mcp, "supportsSSE"), false);
  const existing = libraryDraft({ ...newLibraryEntry("mcp"), id: "events", mcp: { transport: "sse", url: "https://example.test/events" }, header_keys: ["Authorization"] });
  const saved = librarySaveCommand(existing);
  assert.deepEqual(saved.item.mcp, { transport: "sse", url: "https://example.test/events" });
  assert.equal("credentials" in saved, false, "hidden headers remain omitted");
  assert.match(render(LibraryEditor, { draft: existing, onChange() {}, t }), /Service address \(SSE\)/);
  assert.match(render(LibraryEditor, { draft: existing, onChange() {}, t }), /Bearer Token/);
  existing.mcp = applyMCPJSON(existing.mcp, json);
  existing.mcp = setBearerToken(existing.mcp, "updated-token");
  assert.equal(librarySaveCommand(existing).item.mcp.transport, "sse");
  assert.deepEqual(librarySaveCommand(existing).credentials, { headers: { Authorization: "Bearer updated-token" } });
  assert.throws(() => parseMCPJSON(JSON.stringify({ transport: "sse", url: "https://example.test/events", command: "local" })), /Invalid MCP configuration/);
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
    assert.throws(() => parseMCPJSON(config), undefined, config);
    assert.throws(
      () => libraryEntryFromDraft(draft),
      /Apply or discard MCP JSON/,
      config,
    );
    assert.equal(draft.config, config);
  }
});

function savedHTTPDraft(authorization = "authorization") {
  return libraryDraft({
    ...newLibraryEntry("mcp"),
    id: "http",
    mcp: { transport: "http", url: "https://example.test/mcp" },
    header_keys: [authorization, "X-API-Key"],
  });
}

test("HTTP form uses password fields and a closed advanced import without exporting hidden values", () => {
  const draft = savedHTTPDraft();
  const html = render(LibraryEditor, { draft, onChange() {}, t });
  assert.match(html, /aria-label="MCP service address"[^>]*type="url"/);
  assert.match(
    html,
    /aria-label="Bearer Token"[^>]*type="password"[^>]*value=""/,
  );
  assert.match(html, /aria-label="Header value 2"[^>]*type="password"/);
  assert.match(html, /Saved; leave blank to keep/);
  assert.match(html, /<details class="settings-mcp-json">/);
  assert.equal(draft.config, "");
  assert.equal("credentials" in librarySaveCommand(draft), false);
  assert.equal("headers" in librarySaveCommand(draft).item.mcp, false);
});

test("Bearer changes produce only a single-key patch, with omission and explicit removal distinct", () => {
  const draft = savedHTTPDraft();
  for (const token of [
    "fixture-token",
    "Bearer fixture-token",
    "bearer fixture-token",
    " Bearer fixture-token ",
  ]) {
    draft.mcp = setBearerToken(draft.mcp, token);
    const command = librarySaveCommand(draft);
    assert.deepEqual(command.credentials, {
      headers: { Authorization: "Bearer fixture-token" },
    });
    assert.equal("headers" in command.item.mcp, false);
    assert.equal(draft.config, "");
  }
  draft.mcp = setBearerToken(draft.mcp, "");
  assert.equal("credentials" in librarySaveCommand(draft), false);
  draft.mcp = clearBearerToken(draft.mcp);
  assert.deepEqual(librarySaveCommand(draft).credentials, {
    headers: { Authorization: null },
  });
  draft.mcp = setBearerToken(draft.mcp, "");
  assert.equal("credentials" in librarySaveCommand(draft), false);
});

test("credential rows update or delete one saved key without replacing other hidden values", () => {
  const draft = savedHTTPDraft();
  const row = draft.mcp.http.headers.rows[1];
  row.value = "fixture-key";
  row.action = "set";
  assert.deepEqual(librarySaveCommand(draft).credentials, {
    headers: { "X-API-Key": "fixture-key" },
  });
  row.value = "";
  assert.throws(
    () => librarySaveCommand(draft),
    /explicitly choose an empty value/,
  );
  row.action = "empty";
  assert.deepEqual(librarySaveCommand(draft).credentials, {
    headers: { "X-API-Key": "" },
  });
  row.action = "delete";
  assert.deepEqual(librarySaveCommand(draft).credentials, {
    headers: { "X-API-Key": null },
  });
  row.action = "keep";
  assert.equal("credentials" in librarySaveCommand(draft), false);
});

test("headers reject case-insensitive duplicates and conflicting Authorization edits", () => {
  const draft = savedHTTPDraft();
  draft.mcp.http.headers.rows.push({
    ...newCredentialRow(),
    key: "x-api-key",
    value: "other",
  });
  assert.throws(() => librarySaveCommand(draft), /valid and unique/);
  draft.mcp.http.headers.rows.pop();
  draft.mcp.http.headers.rows[0].value = "Basic fixture";
  draft.mcp.http.headers.rows[0].action = "set";
  draft.mcp = setBearerToken(draft.mcp, "fixture-token");
  assert.throws(() => librarySaveCommand(draft), /not both/);
});

test("stdio form preserves individual arguments and case-sensitive environment keys", () => {
  const draft = libraryDraft(newLibraryEntry("mcp"));
  draft.mcp.stdio.command = "fixture-tool";
  draft.mcp.stdio.args = ["--name", "two words", "", " space "];
  draft.mcp.stdio.env.rows = [
    { ...newCredentialRow(), key: "TOKEN", value: "upper" },
    { ...newCredentialRow(), key: "token", value: "lower" },
  ];
  const command = librarySaveCommand(draft);
  assert.deepEqual(command.item.mcp.args, [
    "--name",
    "two words",
    "",
    " space ",
  ]);
  assert.deepEqual(command.credentials, {
    env: { TOKEN: "upper", token: "lower" },
  });
  const html = render(LibraryEditor, { draft, onChange() {}, t });
  assert.match(html, /aria-label="Argument 3"[^>]*value=""/);
  assert.match(html, /aria-label="Environment value 1"[^>]*type="password"/);
  draft.mcp.stdio.env.rows.push({
    ...newCredentialRow(),
    key: "TOKEN",
    value: "duplicate",
  });
  assert.throws(() => librarySaveCommand(draft), /valid and unique/);
});

test("JSON applies full replacement or clearing and omits credentials to retain saved values", () => {
  const draft = savedHTTPDraft();
  draft.mcp = setBearerToken(draft.mcp, "unsaved");
  draft.mcp = applyMCPJSON(
    draft.mcp,
    '{"transport":"http","url":"https://example.test/new"}',
  );
  assert.equal("credentials" in librarySaveCommand(draft), false);
  assert.equal("headers" in librarySaveCommand(draft).item.mcp, false);
  draft.mcp = applyMCPJSON(
    draft.mcp,
    '{"transport":"http","url":"https://example.test/mcp","headers":{"authorization":"Bearer imported","X-API-Key":"key"}}',
  );
  assert.equal(draft.mcp.http.token, "imported");
  assert.equal(
    draft.mcp.http.headers.rows.some(
      (row) => row.key.toLowerCase() === "authorization",
    ),
    false,
  );
  const command = librarySaveCommand(draft);
  assert.deepEqual(command.item.mcp.headers, {
    "X-API-Key": "key",
    Authorization: "Bearer imported",
  });
  assert.equal("credentials" in command, false);
  draft.mcp = applyMCPJSON(
    draft.mcp,
    '{"transport":"http","url":"https://example.test/mcp","headers":{}}',
  );
  assert.deepEqual(librarySaveCommand(draft).item.mcp.headers, {});
});

test("leaving an imported Bearer input blank keeps saved Authorization while replacing other headers", () => {
  for (const savedKey of ["Authorization", "authorization", "AUTHORIZATION"]) {
    for (const importedKey of [
      "Authorization",
      "authorization",
      "AUTHORIZATION",
    ]) {
      const draft = savedHTTPDraft(savedKey);
      draft.mcp = applyMCPJSON(
        draft.mcp,
        JSON.stringify({
          transport: "http",
          url: "https://example.test/new",
          headers: {
            [importedKey]: "Bearer new-token",
            "X-New": "new-value",
            "X-Empty": "",
          },
        }),
      );
      draft.mcp = setBearerToken(draft.mcp, "");
      const wire = JSON.stringify(librarySaveCommand(draft));
      const command = JSON.parse(wire);
      assert.deepEqual(command.credentials, {
        headers: {
          "X-New": "new-value",
          "X-Empty": "",
          "X-API-Key": null,
        },
      });
      assert.equal("headers" in command.item.mcp, false);
      assert.equal(command.item.mcp.url, "https://example.test/new");
      assert.doesNotMatch(wire, /new-token|authorization/i);
      const html = render(LibraryEditor, { draft, onChange() {}, t });
      assert.match(
        html,
        /aria-label="Bearer Token"[^>]*type="password"[^>]*value=""/,
      );
      assert.doesNotMatch(html, /new-token/);
    }
  }
});

test("Authorization keep respects header casing, explicit row edits, and absent saved credentials", () => {
  const draft = savedHTTPDraft("AUTHORIZATION");
  draft.mcp = applyMCPJSON(
    draft.mcp,
    '{"transport":"http","url":"https://example.test/mcp","headers":{"authorization":"Bearer new-token","x-api-key":"replacement"}}',
  );
  draft.mcp = setBearerToken(draft.mcp, "");
  assert.deepEqual(librarySaveCommand(draft).credentials, {
    headers: { "x-api-key": "replacement" },
  });
  assert.equal("headers" in librarySaveCommand(draft).item.mcp, false);

  const onlyAuthorization = libraryDraft({
    ...draft.entry,
    header_keys: ["AUTHORIZATION"],
  });
  onlyAuthorization.mcp = applyMCPJSON(
    onlyAuthorization.mcp,
    '{"transport":"http","url":"https://example.test/mcp","headers":{"Authorization":"Bearer new-token"}}',
  );
  onlyAuthorization.mcp = setBearerToken(onlyAuthorization.mcp, "");
  const keepOnlyCommand = librarySaveCommand(onlyAuthorization);
  assert.equal("headers" in keepOnlyCommand.item.mcp, false);
  assert.equal("credentials" in keepOnlyCommand, false);

  draft.mcp = applyMCPJSON(
    draft.mcp,
    '{"transport":"http","url":"https://example.test/mcp","headers":{"authorization":"Basic explicit","X-New":"value"}}',
  );
  draft.mcp = setBearerToken(draft.mcp, "");
  assert.deepEqual(librarySaveCommand(draft).item.mcp.headers, {
    authorization: "Basic explicit",
    "X-New": "value",
  });
  assert.equal("credentials" in librarySaveCommand(draft), false);

  for (const id of ["", "without-auth"]) {
    const withoutAuthorization = libraryDraft({
      ...newLibraryEntry("mcp"),
      id,
      mcp: { transport: "http", url: "https://example.test/mcp" },
      header_keys: ["X-API-Key"],
    });
    withoutAuthorization.mcp = applyMCPJSON(
      withoutAuthorization.mcp,
      '{"transport":"http","url":"https://example.test/mcp","headers":{"Authorization":"Bearer new-token","X-New":"value"}}',
    );
    withoutAuthorization.mcp = setBearerToken(withoutAuthorization.mcp, "");
    assert.deepEqual(
      librarySaveCommand(withoutAuthorization).item.mcp.headers,
      {
        "X-New": "value",
      },
    );
    assert.equal(
      "credentials" in librarySaveCommand(withoutAuthorization),
      false,
    );
  }
});

test("an imported Token can be kept, replaced, cleared, or restored without stale Authorization values", () => {
  const draft = savedHTTPDraft();
  draft.mcp = applyMCPJSON(
    draft.mcp,
    '{"transport":"http","url":"https://example.test/mcp","headers":{"AUTHORIZATION":"Bearer new-token","X-New":"value"}}',
  );
  draft.mcp = setBearerToken(draft.mcp, "");
  const keepCommand = librarySaveCommand(draft);
  assert.deepEqual(keepCommand.credentials, {
    headers: { "X-New": "value", "X-API-Key": null },
  });
  assert.equal("headers" in keepCommand.item.mcp, false);

  draft.mcp = clearBearerToken(draft.mcp);
  const clearCommand = librarySaveCommand(draft);
  assert.deepEqual(clearCommand.item.mcp.headers, { "X-New": "value" });
  assert.equal("credentials" in clearCommand, false);
  draft.mcp = undoBearerToken(draft.mcp);
  assert.deepEqual(librarySaveCommand(draft), keepCommand);

  draft.mcp = setBearerToken(draft.mcp, "Bearer replacement-token");
  const replaceCommand = librarySaveCommand(draft);
  assert.deepEqual(replaceCommand.item.mcp.headers, {
    "X-New": "value",
    Authorization: "Bearer replacement-token",
  });
  assert.equal("credentials" in replaceCommand, false);
  draft.mcp = clearBearerToken(draft.mcp);
  assert.deepEqual(librarySaveCommand(draft), clearCommand);
  draft.mcp = undoBearerToken(draft.mcp);
  assert.deepEqual(librarySaveCommand(draft), replaceCommand);

  draft.mcp = setBearerToken(draft.mcp, "");
  draft.mcp = applyMCPJSON(
    draft.mcp,
    '{"transport":"http","url":"https://example.test/mcp","headers":{}}',
  );
  const clearAllCommand = librarySaveCommand(draft);
  assert.deepEqual(clearAllCommand.item.mcp.headers, {});
  assert.equal("credentials" in clearAllCommand, false);
});

test("undoing Token removal restores an imported or newly entered Token without reverting other headers", () => {
  const draft = savedHTTPDraft();
  draft.mcp = applyMCPJSON(
    draft.mcp,
    '{"transport":"http","url":"https://example.test/mcp","headers":{"Authorization":"Bearer imported","X-Keep":"original"}}',
  );
  draft.mcp = clearBearerToken(draft.mcp);
  draft.mcp.http.headers.rows[0].value = "edited";
  draft.mcp = undoBearerToken(draft.mcp);
  assert.deepEqual(librarySaveCommand(draft).item.mcp.headers, {
    "X-Keep": "edited",
    Authorization: "Bearer imported",
  });
  draft.mcp = setBearerToken(savedHTTPDraft().mcp, "pending");
  draft.mcp = undoBearerToken(clearBearerToken(draft.mcp));
  assert.deepEqual(librarySaveCommand(draft).credentials, {
    headers: { Authorization: "Bearer pending" },
  });
  for (const value of ["Bearer", "Bearer ", " "]) {
    draft.mcp = setBearerToken(draft.mcp, value);
    assert.throws(() => librarySaveCommand(draft), /Enter a Bearer token/);
  }
});

test("switching transport clears incompatible saved credentials but switching back restores the draft", () => {
  const draft = savedHTTPDraft();
  draft.mcp = setBearerToken(draft.mcp, "pending-http");
  draft.mcp.transport = "stdio";
  draft.mcp.stdio.command = "fixture-tool";
  draft.mcp.stdio.args = ["two words", ""];
  const command = librarySaveCommand(draft);
  assert.deepEqual(command.item.mcp.headers, {});
  assert.equal("url" in command.item.mcp, false);
  assert.equal("credentials" in command, false);
  draft.mcp.transport = "http";
  assert.equal(
    librarySaveCommand(draft).item.mcp.url,
    "https://example.test/mcp",
  );
  assert.deepEqual(librarySaveCommand(draft).credentials, {
    headers: { Authorization: "Bearer pending-http" },
  });
  draft.mcp.transport = "stdio";
  assert.deepEqual(librarySaveCommand(draft).item.mcp.args, ["two words", ""]);
});

test("prototype-like credential names survive JSON serialization as own properties", () => {
  const draft = libraryDraft(newLibraryEntry("mcp"));
  draft.mcp.stdio.env.rows = [
    { ...newCredentialRow(), key: "__proto__", value: "fixture" },
  ];
  const wire = JSON.parse(JSON.stringify(librarySaveCommand(draft)));
  assert.equal(Object.hasOwn(wire.credentials.env, "__proto__"), true);
  assert.equal(wire.credentials.env.__proto__, "fixture");
  draft.mcp = applyMCPJSON(
    draft.mcp,
    '{"transport":"stdio","command":"tool","env":{"__proto__":"replacement"}}',
  );
  assert.equal(
    JSON.parse(JSON.stringify(saveMCPDraft(draft.mcp))).mcp.env.__proto__,
    "replacement",
  );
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
  assert.match(html, /role="tablist"[^>]*aria-label="Library"/);
  assert.match(html, /role="tab"[^>]*aria-selected="true"[^>]*>[\s\S]*?MCPs/);
  assert.match(
    html,
    /role="tab"[^>]*aria-selected="false"[^>]*>[\s\S]*?Skills/,
  );
  assert.match(html, /role="tabpanel"[^>]*aria-labelledby=/);
  assert.match(html, /MCPs/);
  assert.match(html, /Skills/);
  assert.match(html, /New MCP/);
  assert.match(html, /Tools/);
  assert.doesNotMatch(html, /Hidden skill|<textarea/);
  assert.match(html, /Library is managed only on this Desktop/);
});

test("project titles include public counts only when references exist", () => {
  assert.equal(projectLibraryTitle("Project", undefined, t), "Project");
  assert.equal(projectLibraryTitle("Project", [], t), "Project");
  const title = projectLibraryTitle(
    "Project",
    [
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
  );
  assert.equal(title, "Project\n1 MCPs · 2 Skills");
  assert.doesNotMatch(title, /Private name|Private description|Skill name/);
  assert.equal(
    projectLibraryTitle("Project", [{ kind: "mcp" }], t),
    "Project\n1 MCPs · 0 Skills",
  );
  assert.equal(
    projectLibraryTitle("Project", [{ kind: "skill" }], t),
    "Project\n0 MCPs · 1 Skills",
  );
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
