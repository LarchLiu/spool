import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import MCP from "@lobehub/icons/es/MCP/components/Mono.js";
import {
  libraryMCPIDs,
  libraryMCPItems,
  libraryMCPCommands,
  toggleLibraryMCP,
  optionalLibraryMCPIDs,
  libraryMCPMetadata,
  applyLibraryMCPResponse,
  mcpsCommand,
  libraryCapabilities,
  libraryMCPAvailable,
  libraryMCPTransportSupported,
  libraryMCPTransportCatalog,
  librarySkillCommands,
  acpNativeCommands,
} from "../.test-build/chat-library.js";
import { commandSuggestions, findSlashCommand } from "../.test-build/slash-commands.js";
import { effectiveAgentCapabilities } from "../.test-build/agent-presentation.js";
import { reconcileMetadata } from "../.test-build/chat-state.js";
import { mergeNavigationChats } from "../.test-build/workspace-stream.js";
import { SlashCommandMenu } from "../.test-build/components/web/src/slash-command-menu.js";

const t = (key, values = {}) =>
  key.replace(/\{(\w+)\}/g, (_, name) => String(values[name] ?? `{${name}}`));
const entry = (id, name, enabled = true) => ({
  id,
  name,
  kind: "mcp",
  enabled,
  revision: "r1",
});
const catalog = {
  version: 1,
  mcps: [
    entry("project", "Project tools"),
    entry("extra", "Extra tools"),
    entry("disabled", "Disabled tools", false),
  ],
  default_mcp_ids: ["project"],
  selected_mcp_ids: ["project"],
};

function renderMenu(selection, activeIndex = 0, pending = false) {
  const selected = libraryMCPIDs(catalog, selection);
  const items = libraryMCPItems(catalog, selected);
  return renderToStaticMarkup(
    createElement(SlashCommandMenu, {
      t,
      commands: libraryMCPCommands(items, "/"),
      activeIndex,
      onActiveIndex() {},
      onSelect() {},
      onBack() {},
      mcps: {
        items,
        selected,
        defaults: catalog.default_mcp_ids,
        pending,
        onRestore() {},
        onDone() {},
      },
    }),
  );
}
function row(html, id) {
  return (
    html.match(
      new RegExp(
        `<button[^>]*data-command="library-mcp:${id}"[^>]*>[\\s\\S]*?<\\/button>`,
      ),
    )?.[0] || ""
  );
}

test("ACP Library transport capabilities are independent, fail closed, and preserve native compatibility", () => {
  const transports = ["http", "stdio", "sse", undefined, "future"];
  for (const [capabilities, expected] of [
    [undefined, []], [{ mcp: true }, []], [{ library_mcp: true }, ["http"]],
    [{ library_stdio: true }, ["stdio"]], [{ library_sse: true }, ["sse"]],
    [{ library_skills: true }, []],
    [{ library_mcp: true, library_stdio: true, library_sse: true }, ["http", "stdio", "sse"]],
  ]) {
    assert.deepEqual(transports.filter(transport => libraryMCPTransportSupported("acp:test", transport, capabilities)), expected);
    const resources = { ...catalog, mcps: transports.map((transport, index) => ({ ...entry(String(index), String(index)), transport })) };
    const gated = libraryMCPTransportCatalog(resources, "acp:test", "Unsupported transport", capabilities);
    assert.deepEqual(gated.mcps.filter(item => item.enabled).map(item => item.transport), expected);
    assert.equal(resources.mcps.every(item => item.enabled), true, "gating must not mutate the server catalog");
    assert.equal(libraryMCPAvailable("acp:test", undefined, { capabilities }), expected.length > 0);
  }
  for (const backend of ["codex", "claude"]) {
    assert.equal(libraryMCPAvailable(backend), true);
    assert.equal(libraryMCPTransportSupported(backend, "stdio"), true);
    assert.equal(libraryMCPTransportSupported(backend, "http"), true);
    assert.equal(libraryMCPTransportSupported(backend, undefined, { library_mcp: true }), false);
    assert.equal(libraryMCPTransportSupported(backend, "sse"), false);
  }
  assert.equal(libraryMCPTransportSupported("codex", "sse", { library_sse: true }), false);
  assert.equal(libraryMCPTransportSupported("claude", "sse", { library_sse: true }), true);
  const agent = { capabilities: { library_stdio: true, library_skills: true } };
  assert.deepEqual(libraryCapabilities({ status: "ready", capabilities: {} }, agent), {});
  assert.deepEqual(libraryCapabilities({ status: "not_prepared", capabilities: {} }, agent), agent.capabilities);
  const native = { status: "native_history", connected: false, capabilities: { history_bind: true } };
  assert.deepEqual(libraryCapabilities(native, agent), agent.capabilities);
  assert.equal(libraryMCPAvailable("acp:antigravity", native, agent), true);
  assert.equal(librarySkillCommands([{ name: "library:checks", kind: "skill", scope: "library", description: "Checks" }], libraryCapabilities(native, agent).library_skills).length, 1);
  assert.equal(libraryMCPAvailable("acp:antigravity", native), false);
  assert.equal(libraryMCPAvailable("acp:antigravity", { ...native, status: "ready", connected: true }, agent), false);
  assert.deepEqual(optionalLibraryMCPIDs({ ids: [] }, "acp:test"), {});
  assert.deepEqual(optionalLibraryMCPIDs({ ids: [] }, "acp:test", true), { library_mcp_ids: [] });
  assert.deepEqual(optionalLibraryMCPIDs(null, "acp:test", true), {});
});

test("ACP host Skill menu admits only negotiated library tokens, without native discovery or preloaded instructions", () => {
  const skill = { name: "library:checks", displayName: "Checks", description: "Check the project", kind: "skill", scope: "library", pluginId: "checks", builtin: false };
  const commands = [skill, { ...skill, name: "native", scope: "user" }, { ...skill, kind: "prompt" }, { ...skill, name: "library:" }, { ...skill, name: "other:checks" }];
  assert.deepEqual(librarySkillCommands(commands, false), []);
  assert.deepEqual(librarySkillCommands(undefined, true), []);
  const allowed = librarySkillCommands(commands, true);
  assert.deepEqual(allowed, [skill]);
  assert.equal(skill.description, "Check the project");
  const html = renderToStaticMarkup(createElement(SlashCommandMenu, { t, commands: allowed, activeIndex: 0, onActiveIndex() {}, onSelect() {} }));
  assert.match(html, /data-command="library:checks"/);
  assert.match(html, /<small[^>]*>Check the project<\/small>/);
  assert.match(html, /slash-command-source[^>]*>Library/);
  assert.doesNotMatch(html, /SKILL\.md|data-command="native"|Spool Skill via MCP/);
  const { description, ...withoutDescription } = skill;
  assert.deepEqual(librarySkillCommands([withoutDescription], true), [withoutDescription]);
});

test("ACP native command catalog filters reserved tokens, deduplicates, and preserves agent capability fallback", () => {
  const catalog = {
    backend: "acp:antigravity",
    modes: [],
    commandSource: "native",
    commands_ready: true,
    commands: [
      { name: "usage", description: "Show usage", kind: "prompt", scope: "native" },
      { name: "USAGE", description: "Duplicate", kind: "prompt", scope: "native" },
      { name: "plan", description: "Plan task", argumentHint: "task", kind: "prompt", scope: "native" },
      { name: "goal", description: "Manage goal", kind: "prompt", scope: "native" },
      { name: "wiki", description: "Reserved", kind: "prompt", scope: "native" },
      { name: "mcps", description: "Reserved", kind: "prompt", scope: "native" },
      { name: "library:checks", description: "Library skill", kind: "skill", scope: "library" },
      { name: "control", description: "Unsupported kind", kind: "control", scope: "native" },
    ],
  };
  assert.deepEqual(acpNativeCommands(catalog, false), []);
  assert.deepEqual(acpNativeCommands({ ...catalog, commandSource: "protocol" }, true), []);
  const native = acpNativeCommands(catalog, true);
  assert.deepEqual(native.map((cmd) => cmd.name), ["usage", "plan", "goal"]);
  assert.equal(findSlashCommand(native, "usage")?.name, "usage");
  assert.equal(findSlashCommand(native, "goal")?.name, "goal");
  // 未协商的 auth_required / unavailable 状态仅携带 commands: true 时，不应掩盖 /agents 发现的媒体等能力。
  const discovered = { capabilities: { commands: true, media: true, library_skills: true } };
  assert.deepEqual(
    effectiveAgentCapabilities({ status: "auth_required", connected: false, capabilities: { history_bind: true, commands: true } }, discovered),
    discovered.capabilities,
  );
  const html = renderToStaticMarkup(createElement(SlashCommandMenu, { t, commands: native, activeIndex: 0, onActiveIndex() {}, onSelect() {} }));
  assert.match(html, /data-command="usage"/);
  assert.match(html, /data-command="plan"/);
  assert.match(html, /data-command="goal"/);
  assert.doesNotMatch(html, /data-command="wiki"/);
});

test("late MCP responses cannot overwrite newer metadata and resets carry the authoritative revision", () => {
  const newer = {
    id: "chat",
    updated_at: 20,
    library_mcp_selection: { ids: ["project", "extra"] },
  };
  assert.equal(
    applyLibraryMCPResponse(newer, {
      updated_at: 19,
      library_mcp_selection: { ids: ["project"] },
      selected_mcp_ids: ["project"],
    }),
    newer,
  );
  const reset = applyLibraryMCPResponse(newer, {
    updated_at: 21,
    library_mcp_selection: null,
    selected_mcp_ids: ["project"],
  });
  assert.equal(reset.library_mcp_selection, null);
  assert.equal(reset.updated_at, 21);
  assert.deepEqual(
    applyLibraryMCPResponse(reset, {
      library_mcp_selection: { ids: [] },
      selected_mcp_ids: [],
    }).library_mcp_selection,
    { ids: [] },
  );
});

test("MCP inheritance, explicit empty and override never union project defaults", () => {
  assert.deepEqual(libraryMCPIDs(catalog, null), ["project"]);
  assert.deepEqual(libraryMCPIDs(catalog), ["project"]);
  assert.deepEqual(libraryMCPIDs(catalog, { ids: [] }), []);
  assert.deepEqual(libraryMCPIDs(catalog, { ids: ["extra", "extra"] }), [
    "extra",
  ]);
  assert.deepEqual(toggleLibraryMCP(["project"], "project", false), {
    ids: [],
  });
  assert.deepEqual(toggleLibraryMCP(["project"], "extra", true), {
    ids: ["project", "extra"],
  });
  assert.deepEqual(optionalLibraryMCPIDs(), {});
  assert.deepEqual(optionalLibraryMCPIDs(null), {});
  assert.deepEqual(optionalLibraryMCPIDs({ ids: [] }), { library_mcp_ids: [] });
});

test("DSH Library capabilities allow HTTP and stdio MCPs, disable SSE, and omit library_mcp_ids when bridge is disabled", () => {
  const bridgeOff = { commands: true, native_skills: true };
  const bridgeOn = {
    commands: true,
    native_skills: true,
    mcp: true,
    library_mcp: true,
    library_stdio: true,
    library_sse: false,
    library_skills: true,
  };
  assert.equal(libraryMCPAvailable("deepseek-harness", undefined, { capabilities: bridgeOff }), false);
  assert.equal(libraryMCPAvailable("deepseek-harness", undefined, { capabilities: bridgeOn }), true);
  assert.equal(libraryMCPTransportSupported("deepseek-harness", "http", bridgeOn), true);
  assert.equal(libraryMCPTransportSupported("deepseek-harness", "stdio", bridgeOn), true);
  assert.equal(libraryMCPTransportSupported("deepseek-harness", "sse", bridgeOn), false);
  assert.equal(libraryMCPTransportSupported("deepseek-harness", "http", bridgeOff), false);
  assert.equal(libraryMCPTransportSupported("deepseek-harness", "stdio", bridgeOff), false);

  const dshResources = {
    version: 1,
    default_mcp_ids: ["http-1"],
    selected_mcp_ids: ["http-1"],
    mcps: [
      { id: "http-1", kind: "mcp", name: "Docs HTTP", enabled: true, revision: "1", transport: "http" },
      { id: "stdio-1", kind: "mcp", name: "Helper Stdio", enabled: true, revision: "1", transport: "stdio" },
      { id: "sse-1", kind: "mcp", name: "Legacy SSE", enabled: true, revision: "1", transport: "sse" },
    ],
  };
  const gated = libraryMCPTransportCatalog(dshResources, "deepseek-harness", "Unsupported transport", bridgeOn);
  assert.deepEqual(
    gated.mcps.map((item) => [item.id, item.enabled, item.description || ""]),
    [
      ["http-1", true, ""],
      ["stdio-1", true, ""],
      ["sse-1", false, "Unsupported transport"],
    ],
  );
  // Older server / bridge-off compatibility: omit library_mcp_ids when unsupported or unchanged.
  assert.deepEqual(optionalLibraryMCPIDs({ ids: ["http-1"] }, "deepseek-harness", false), {});
  assert.deepEqual(optionalLibraryMCPIDs(undefined, "deepseek-harness", true), {});
  assert.deepEqual(optionalLibraryMCPIDs({ ids: ["http-1", "stdio-1"] }, "deepseek-harness", true), {
    library_mcp_ids: ["http-1", "stdio-1"],
  });
});

test("MCP directory sorts safe summaries and retains missing selected resources for removal", () => {
  const items = libraryMCPItems(
    {
      ...catalog,
      mcps: [...catalog.mcps, { ...entry("skill", "Skill"), kind: "skill" }],
    },
    ["missing"],
  );
  assert.deepEqual(
    items.map((item) => item.id),
    ["disabled", "extra", "missing", "project"],
  );
  assert.equal(items.find((item) => item.id === "missing").enabled, false);
  assert.deepEqual(
    libraryMCPCommands(items, "/extra").map((item) => item.name),
    ["library-mcp:extra"],
  );
  assert.ok(
    libraryMCPCommands(items, "/").every(
      (item) => item.scope === "library" && item.kind === "client",
    ),
  );
});

test("MCP root stays before Skills and Library skill tokens remain unambiguous", () => {
  const skill = {
    name: "library:skill-id",
    displayName: "Project checks",
    scope: "library",
    pluginId: "skill-id",
    kind: "skill",
    description: "Check project",
  };
  const native = {
    ...skill,
    name: "checks",
    scope: "user",
    pluginId: undefined,
  };
  const commands = commandSuggestions("/", [skill, mcpsCommand, native]);
  assert.ok(commands.indexOf(mcpsCommand) < commands.indexOf(skill));
  const html = renderToStaticMarkup(
    createElement(SlashCommandMenu, {
      t,
      commands,
      activeIndex: 0,
      onActiveIndex() {},
      onSelect() {},
    }),
  );
  assert.match(html, /data-command="mcps"/);
  assert.ok(html.includes(renderToStaticMarkup(
    createElement(MCP, { size: 18, "aria-hidden": true, focusable: "false" }),
  )));
  assert.match(html, /data-command="library:skill-id"/);
  assert.match(html, /slash-command-source[^>]*>Library/);
  assert.doesNotMatch(html, /From skill-id/);
});

test("MCP checked selection is separate from keyboard active highlighting", () => {
  const html = renderMenu(null, 1);
  assert.match(html, /aria-multiselectable="true"/);
  assert.match(row(html, "project"), /aria-selected="true"/);
  assert.doesNotMatch(row(html, "project"), /data-active="true"/);
  assert.match(row(html, "project"), /Project default/);
  assert.match(row(html, "extra"), /aria-selected="false"/);
  assert.match(row(html, "extra"), /data-active="true"/);
  assert.match(html, /Restore project defaults/);
  assert.doesNotMatch(html, /Changes apply on the next turn/);
  assert.match(html, />Done<\/button>/);
});

test("unavailable selected MCPs stay removable while unavailable new selections and pending saves are disabled", () => {
  const html = renderMenu({ ids: ["disabled", "missing"] });
  assert.match(row(html, "missing"), /aria-selected="true"/);
  assert.match(row(html, "missing"), /Unavailable/);
  assert.doesNotMatch(row(html, "missing"), /disabled=""/);
  assert.doesNotMatch(row(html, "disabled"), /disabled=""/);
  assert.match(row(renderMenu(null), "disabled"), /disabled=""/);
  for (const id of ["disabled", "extra", "project"])
    assert.match(row(renderMenu(null, 0, true), id), /disabled=""/);
});

test("metadata and navigation retain explicit null and empty MCP selections without inventing legacy fields", () => {
  const old = {
    id: "chat",
    updated_at: 10,
    library_mcp_selection: { ids: ["project"] },
  };
  assert.deepEqual(
    reconcileMetadata(old, { id: "chat", updated_at: 11 })
      .library_mcp_selection,
    old.library_mcp_selection,
  );
  assert.equal(
    reconcileMetadata(old, {
      id: "chat",
      updated_at: 11,
      library_mcp_selection: null,
    }).library_mcp_selection,
    null,
  );
  assert.deepEqual(
    reconcileMetadata(old, {
      id: "chat",
      updated_at: 11,
      library_mcp_selection: { ids: [] },
    }).library_mcp_selection,
    { ids: [] },
  );
  assert.deepEqual(libraryMCPMetadata({}), {});
  assert.deepEqual(libraryMCPMetadata({ library_mcp_selection: null }), {
    library_mcp_selection: null,
  });
  assert.equal(
    mergeNavigationChats(
      [old],
      [{ ...old, updated_at: 11, library_mcp_selection: null }],
    )[0].library_mcp_selection,
    null,
  );
  assert.deepEqual(
    mergeNavigationChats(
      [old],
      [{ ...old, updated_at: 9, library_mcp_selection: null }],
    )[0].library_mcp_selection,
    old.library_mcp_selection,
  );
});

test("production resource hook only writes IDs, supports draft-only choice, and serializes mutations", async (context) => {
  const previousNavigator = Object.getOwnPropertyDescriptor(
    globalThis,
    "navigator",
  );
  const previousWindow = globalThis.window,
    previousFetch = globalThis.fetch;
  Object.defineProperty(globalThis, "navigator", {
    configurable: true,
    value: { languages: ["en"] },
  });
  globalThis.window = new EventTarget();
  context.after(() => {
    globalThis.window = previousWindow;
    globalThis.fetch = previousFetch;
    if (previousNavigator)
      Object.defineProperty(globalThis, "navigator", previousNavigator);
    else delete globalThis.navigator;
  });
  const { useChatLibrary } = await import("../src/use-chat-library.ts");
  function hook(props) {
    let result;
    function Probe() {
      result = useChatLibrary({
        key: "scope",
        catalog,
        loading: false,
        selection: null,
        onDraft() {},
        onSaved() {},
        ...props,
      });
      return null;
    }
    renderToStaticMarkup(createElement(Probe));
    return result;
  }
  for (const [selection, visible] of [
    [undefined, true],
    [null, true],
    [{ ids: [] }, false],
    [{ ids: ["project"] }, true],
    [{ ids: ["extra"] }, true],
    [{ ids: ["missing", "disabled"] }, true],
  ]) {
    const state = hook({ chatID: "", selection });
    assert.equal(state.visible, visible);
    assert.equal(
      state.available,
      true,
      "hidden chips must not remove the MCP picker",
    );
    assert.deepEqual(state.ids, libraryMCPIDs(catalog, selection));
  }
  const unboundCatalog = {
    ...catalog,
    default_mcp_ids: [],
    selected_mcp_ids: [],
  };
  for (const selection of [undefined, null, { ids: [] }]) {
    const state = hook({ chatID: "", catalog: unboundCatalog, selection });
    assert.equal(state.visible, false, "没有项目配置或会话选择时应隐藏胶囊");
    assert.equal(state.available, true, "资源库有候选不等于会话已配置 MCP");
  }
  assert.equal(
    hook({ chatID: "", catalog: unboundCatalog, selection: { ids: ["extra"] } })
      .visible,
    true,
  );
  const unavailable = hook({
    chatID: "",
    catalog: undefined,
    selection: { ids: ["extra"] },
  });
  assert.equal(unavailable.visible, false);
  assert.equal(unavailable.available, false);
  const empty = hook({
    chatID: "",
    catalog: {
      ...catalog,
      mcps: [],
      default_mcp_ids: [],
      selected_mcp_ids: [],
    },
  });
  assert.equal(empty.visible, false);
  assert.equal(empty.available, false);
  const drafts = [],
    writes = [];
  globalThis.fetch = async (...args) => {
    writes.push(args);
    return Response.json({
      library_mcp_selection: { ids: ["extra"] },
      selected_mcp_ids: ["extra"],
    });
  };
  const draft = hook({ chatID: "", onDraft: (value) => drafts.push(value) });
  await draft.toggle("project", false);
  await draft.restore();
  assert.deepEqual(drafts, [{ ids: [] }, null]);
  assert.equal(writes.length, 0);
  const saved = [];
  const chat = hook({
    chatID: "chat-id",
    onSaved: (id, value) => saved.push([id, value]),
  });
  await chat.toggle("disabled", true);
  assert.equal(writes.length, 0);
  await chat.toggle("extra", true);
  assert.equal(writes[0][1].method, "PUT");
  assert.deepEqual(JSON.parse(writes[0][1].body), {
    id: "extra",
    selected: true,
  });
  assert.equal(saved[0][0], "chat-id");
  await chat.restore();
  assert.equal(writes[1][1].method, "DELETE");
  let release;
  globalThis.fetch = () =>
    new Promise((resolve) => {
      release = () =>
        resolve(
          Response.json({
            library_mcp_selection: { ids: [] },
            selected_mcp_ids: [],
          }),
        );
    });
  const first = chat.toggle("project", false);
  await chat.toggle("extra", true);
  release();
  await first;
  assert.equal(saved.length, 3);
});
