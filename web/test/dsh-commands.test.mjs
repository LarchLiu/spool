import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { SlashCommandMenu } from "../.test-build/components/web/src/slash-command-menu.js";
import { commandSuggestions } from "../.test-build/slash-commands.js";

const plan = { name: "plan", description: "Toggle native plan mode", builtin: true, kind: "control", scope: "native", argumentHint: "[off]" };
const skill = { name: "inspect-project", displayName: "Inspect project", description: "Inspect project health", builtin: false, kind: "skill", scope: "native" };
const catalog = { backend: "deepseek-harness", modes: [], commands: [skill, plan], commandSource: "native" };
const capabilities = { commands: true, native_skills: true };
const chat = { id: "chat", project_id: "project", backend: "deepseek-harness", can_control: true, can_edit: true, origin_kind: "user", turns: [] };

async function client(context) {
  const navigator = Object.getOwnPropertyDescriptor(globalThis, "navigator"), fetch = globalThis.fetch;
  Object.defineProperty(globalThis, "navigator", { configurable: true, value: { languages: ["en"] } });
  context.after(() => {
    globalThis.fetch = fetch;
    if (navigator) Object.defineProperty(globalThis, "navigator", navigator); else delete globalThis.navigator;
  });
  return import("../src/use-dsh-commands.ts");
}

function captureFetch(response = catalog) {
  const calls = [];
  globalThis.fetch = async (path, options) => {
    calls.push({ path, ...options });
    return Response.json(response);
  };
  return calls;
}

const renderMenu = (commands, message) => renderToStaticMarkup(createElement(SlashCommandMenu, {
  t: key => key, commands: commandSuggestions("/", commands, true), nativeControls: true, activeIndex: 0, onActiveIndex() {}, onSelect() {}, message,
}));

test("DSH commands render the existing Skills group and Native source without Library or Wiki", async context => {
  const { dshCatalogCommands } = await client(context);
  const commands = dshCatalogCommands(catalog, capabilities), html = renderMenu(commands);
  assert.equal(commands.length, 2);
  assert.match(html, /role="listbox"[^>]*aria-label="Chat commands"/);
  assert.match(html, /role="option"/);
  assert.match(html, /Plan mode/);
  assert.match(html, /\/plan \[off\] · Turn plan mode on/);
  assert.match(html, /Inspect project/);
  assert.match(html, /Inspect project health/);
  assert.match(html, />Skills</);
  assert.match(html, />Native</);
  assert.ok(html.indexOf("Plan mode") < html.indexOf("Skills"));
  assert.doesNotMatch(html, />Library<|>System<|>Wiki<|>MCPs</);
  assert.deepEqual(dshCatalogCommands(catalog, { commands: true }), [plan]);
  assert.deepEqual(dshCatalogCommands(catalog, { native_skills: true }), [skill]);
  assert.deepEqual(dshCatalogCommands(catalog, {}), []);
  assert.match(renderMenu([], "Prepare this chat's Agent before using native commands."), /role="status"/);
});

test("only capabilities on a writable canonical ordinary DSH chat enable native directory reads", async context => {
  const { canReadDSHCommands } = await client(context);
  assert.equal(canReadDSHCommands(chat, chat.backend, capabilities), true);
  for (const override of [{ backend: "codex" }, { can_control: false }, { can_edit: false }, { local_session: true },
    { archived: true }, { automation_chat: true }, { project_plugin: "meetings" }, { origin_kind: "agent_delegation" }, { origin_kind: "local" }])
    assert.equal(canReadDSHCommands({ ...chat, ...override }, chat.backend, capabilities), false, JSON.stringify(override));
  for (const caps of [undefined, {}, { library_skills: true, library_mcp: true }, { commands: false, native_skills: false }])
    assert.equal(canReadDSHCommands(chat, chat.backend, caps), false);
  assert.equal(canReadDSHCommands(null, chat.backend, capabilities), false);
  assert.equal(canReadDSHCommands(chat, "codex", capabilities), false);
});

test("reserved native Skill names and aliases cannot steal Spool or plan commands", async context => {
  const { dshCatalogCommands, dshCommandAction } = await client(context);
  for (const name of ["wiki", "mcp", "mcps", "goal", "plan", "Wiki"]) {
    const blocked = { ...skill, name };
    assert.deepEqual(dshCatalogCommands({ ...catalog, commands: [blocked] }, capabilities), []);
    assert.deepEqual(dshCatalogCommands({ ...catalog, commands: [{ ...skill, aliases: [name] }] }, capabilities), []);
    assert.deepEqual(dshCommandAction("/" + name, [blocked]), { kind: "error", error: "No matching agent commands" });
  }
  assert.deepEqual(dshCommandAction("/plan", [plan, { ...skill, aliases: ["plan"] }]), { kind: "error", error: "No matching agent commands" });
  assert.deepEqual(dshCatalogCommands({ ...catalog, commands: [plan, { ...skill, name: "plan" }] }, capabilities), [plan]);
});

test("unprepared DSH catalog GET stays read-only and accepts modes empty without a Library version", async context => {
  const { readDSHCommands } = await client(context);
  const empty = { ...catalog, commands: [] }, calls = captureFetch(empty), accepted = [];
  const controller = new AbortController();
  await readDSHCommands("project / one", "new chat", controller.signal, () => true, value => accepted.push(value));
  assert.deepEqual(accepted, [empty]);
  assert.equal(calls.length, 1);
  const url = new URL(calls[0].path, "https://fixture.invalid");
  assert.equal(url.pathname, "/api/permissions");
  assert.deepEqual(Object.fromEntries(url.searchParams), { project_id: "project / one", backend: "deepseek-harness", chat_id: "new chat" });
  assert.equal(calls[0].method, "GET");
  assert.equal(calls[0].body, undefined);
  assert.equal(calls[0].signal, controller.signal);
  assert.ok(calls.every(call => !call.path.includes("/agent") && !call.path.includes("/messages")));
});

test("stale scope and aborted responses cannot publish even when the transport ignores cancellation", async context => {
  const { readDSHCommands } = await client(context);
  let finish, scope = "chat-one";
  const accepted = [], controller = new AbortController();
  const pending = readDSHCommands("project", scope, controller.signal, () => scope === "chat-one", value => accepted.push(value),
    () => new Promise(resolve => { finish = resolve; }));
  scope = "chat-two";
  finish(catalog);
  await pending;
  assert.deepEqual(accepted, []);
  const other = new AbortController();
  const canceled = readDSHCommands("project", "chat-two", other.signal, () => true, value => accepted.push(value),
    () => new Promise(resolve => { finish = resolve; }));
  other.abort(); finish(catalog); await canceled;
  assert.deepEqual(accepted, []);
  await readDSHCommands("project", "chat-two", new AbortController().signal, () => true, value => accepted.push(value), async () => catalog);
  assert.deepEqual(accepted, [catalog]);
});

test("legacy permission or Library catalogs and unsupported native commands fail closed", async context => {
  const { readDSHCommands } = await client(context);
  for (const invalid of [{ ...catalog, backend: "codex" }, { ...catalog, commandSource: "protocol" },
    { ...catalog, modes: [{ id: "fullAccess", available: true }] }, { ...catalog, commands: undefined },
    { ...catalog, library: { version: 1 } }, { ...catalog, commands: [{ ...plan, scope: "user" }] },
    { ...catalog, commands: [{ ...plan, builtin: false }] },
    { ...catalog, commands: [{ ...skill, scope: "library" }] }, { ...catalog, commands: [{ ...skill, kind: "prompt" }] },
    { ...catalog, commands: [skill, { ...skill }] }, { ...catalog, commands: [plan, { ...skill, aliases: ["plan"] }] },
    { ...catalog, commands: [{ ...skill, aliases: "inspect" }] }, { ...catalog, commands_ready: "false" }]) {
    const accepted = [];
    await assert.rejects(readDSHCommands("project", "chat", new AbortController().signal, () => true, value => accepted.push(value), async () => invalid), /Invalid DSH command catalog/);
    assert.deepEqual(accepted, []);
  }
});

test("only the two plan forms use control; native Skills retain the original message gesture", async context => {
  const { dshCommandAction } = await client(context);
  for (const text of ["/plan", "/plan off", "  /plan off  "])
    assert.deepEqual(dshCommandAction(text, catalog.commands), { kind: "control", command: text });
  for (const text of ["/plan on", "/plan draft a change", "/plan off extra", "/plan off\ntext"])
    assert.deepEqual(dshCommandAction(text, catalog.commands), { kind: "error", error: "DSH plan mode only supports no argument or off." });
  for (const text of ["/goal", "/review", "/unknown", "/library:inspect"])
    assert.deepEqual(dshCommandAction(text, catalog.commands), { kind: "error", error: "No matching agent commands" });
  for (const text of ["/inspect-project", "/inspect-project 原始手势\n保留正文", "ordinary message", "/tmp/file"])
    assert.deepEqual(dshCommandAction(text, catalog.commands), { kind: "message" });
  for (const text of ["/plan", "/plan off", "/inspect-project"])
    assert.deepEqual(dshCommandAction(text, catalog.commands, true), { kind: "error", error: "Agent commands do not accept attachments" });
});

test("DSH control sends command only and never retries failed or unknown results", async context => {
  const { executeDSHControl } = await client(context);
  for (const command of ["/plan", "/plan off"]) {
    const calls = captureFetch({ message: "Native plan changed", command_id: "native-command" });
    const result = await executeDSHControl("chat / one", command);
    assert.equal(result.message, "Native plan changed");
    assert.equal(calls.length, 1);
    assert.equal(new URL(calls[0].path, "https://fixture.invalid").pathname, "/api/chats/chat%20%2F%20one/commands");
    assert.equal(calls[0].method, "POST");
    assert.deepEqual(JSON.parse(calls[0].body), { command });
    assert.equal(result.model, undefined); assert.equal(result.reasoning_effort, undefined); assert.equal(result.permission_mode, undefined);
  }
  for (const response of [Response.json({ error: "Native result unknown" }, { status: 502 }), Response.json({ command_id: "missing-result" })]) {
    let calls = 0;
    globalThis.fetch = async () => { calls++; return response; };
    await assert.rejects(executeDSHControl("chat", "/plan"));
    assert.equal(calls, 1);
  }
});

test("verified renamed native plan producers retain their actual tokens and never open Spool submenus", async context => {
  const { dshCatalogCommands, dshCommandAction, readDSHCommands } = await client(context);
  for (const name of ["planning", "goal", "wiki", "mcp", "mcps"]) {
    const renamed = { ...plan, name, aliases: ["计划"] };
    const native = { ...catalog, commands: [renamed, skill] };
    const accepted = [];
    await readDSHCommands("project", "chat", new AbortController().signal, () => true, value => accepted.push(value), async () => native);
    assert.deepEqual(accepted, [native]);
    assert.deepEqual(dshCatalogCommands(native, capabilities), [renamed, skill]);
    const suggestions = commandSuggestions("/" + name, native.commands, true);
    assert.deepEqual(suggestions, [renamed]);
    const html = renderMenu([renamed]);
    assert.match(html, /Plan mode/);
    assert.doesNotMatch(html, /Select MCPs|Set a goal|slash-command-next|>Wiki</);
    for (const gesture of ["/" + name, "/" + name + " off", "/计划 off"])
      assert.deepEqual(dshCommandAction(gesture, native.commands), { kind: "control", command: gesture });
    assert.deepEqual(dshCommandAction("/plan off", native.commands), { kind: "error", error: "No matching agent commands" });
    assert.deepEqual(dshCommandAction("/" + name + " on", native.commands), { kind: "error", error: "DSH plan mode only supports no argument or off." });
    assert.deepEqual(dshCatalogCommands({ ...native, commands: [{ ...renamed, scope: "user" }] }, capabilities), []);
    assert.deepEqual(dshCatalogCommands({ ...native, commands: [{ ...renamed, builtin: false }] }, capabilities), []);
  }
});

test("directory refresh keys change on native identity or a completed turn, not streamed output or catalog responses", async context => {
  const { dshCommandsRefreshKey } = await client(context);
  const previous = { ...chat, native_history: { source_id: "native", version: "one" }, turns: [{ id: "completed", status: "completed" }] };
  const key = dshCommandsRefreshKey(previous);
  assert.equal(dshCommandsRefreshKey({ ...previous, native_history: { ...previous.native_history, version: "streamed" }, agent_state: { status: "ready" },
    turns: [...previous.turns, { id: "running", status: "running" }] }), key);
  assert.notEqual(dshCommandsRefreshKey({ ...previous, turns: [...previous.turns, { id: "running", status: "completed" }] }), key);
  assert.notEqual(dshCommandsRefreshKey({ ...previous, native_history: { source_id: "different" } }), key);
});
