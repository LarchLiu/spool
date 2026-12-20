import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { SlashCommandMenu } from "../.test-build/components/web/src/slash-command-menu.js";

const chat = { id: "chat / one", project_id: "project", backend: "deepseek-harness", can_control: true, can_edit: true,
  origin_kind: "user", status: "idle", turns: [] };
const state = { status: "ready", connected: true };
const ready = { ...chat, agent_state: state, native_history: { source_id: "native", status: "available" } };

async function client(context) {
  const navigator = Object.getOwnPropertyDescriptor(globalThis, "navigator");
  Object.defineProperty(globalThis, "navigator", { configurable: true, value: { languages: ["en"] } });
  context.after(() => {
    if (navigator) Object.defineProperty(globalThis, "navigator", navigator); else delete globalThis.navigator;
  });
  return import("../src/dsh-preparation.ts");
}
function fixture(operation = {}, overrides = {}) {
  const calls = [], adopted = [], accepted = [];
  const options = { projectID: "project", current: () => true, adopt: value => adopted.push(value), accept: value => accepted.push(value),
    request: async (path, body) => { calls.push({ path, body }); return path === "/chats" ? chat : path.endsWith("/agent") ? state : ready; }, ...overrides };
  return { operation, options, calls, adopted, accepted };
}

test("准备失败的重试是独立菜单动作，组件渲染不触发网络请求", () => {
  let writes = 0;
  const html = renderToStaticMarkup(createElement(SlashCommandMenu, { t: key => key, commands: [], activeIndex: 0,
    onActiveIndex() {}, onSelect() {}, preparation: { pending: false, disabled: false, onPrepare() { writes++; } } }));
  assert.match(html, /role="option"[^>]*id="slash-command-0"/);
  assert.match(html, /aria-selected="true"/);
  assert.match(html, />Retry</);
  assert.doesNotMatch(html, /Prepare Agent and load commands/);
  assert.doesNotMatch(html, /data-command/);
  assert.equal(writes, 0);
});

test("Wiki 与 Retry 共存时状态不占用索引，等待准备仅禁用 Retry", () => {
  const html = renderToStaticMarkup(createElement(SlashCommandMenu, { t: key => key,
    commands: [{ name: "wiki", displayName: "Wiki", description: "Wiki", builtin: true, kind: "prompt" }], activeIndex: 1,
    message: "Loading agent commands…", onActiveIndex() {}, onSelect() {},
    preparation: { pending: true, disabled: false, onPrepare() {} } }));
  assert.equal((html.match(/role="option"/g) || []).length, 2);
  assert.match(html, /role="status"/);
  assert.match(html, /id="slash-command-0"[^>]*data-command="wiki"[^>]*aria-selected="false"/);
  assert.match(html, /role="option"[^>]*id="slash-command-1"[^>]*aria-selected="true"[^>]*disabled=""/);
  assert.doesNotMatch(html, /data-command="wiki"[^>]*disabled/);
});

test("新聊天显式准备按创建、准备、完整身份读取顺序执行，空配置省略", async context => {
  const { prepareDSHCommands } = await client(context), f = fixture();
  const result = await prepareDSHCommands(f.operation, f.options);
  assert.deepEqual(f.calls, [{ path: "/chats", body: { project_id: "project", backend: "deepseek-harness" } },
    { path: "/chats/chat%20%2F%20one/agent", body: {} }, { path: "/chats/chat%20%2F%20one", body: undefined }]);
  assert.deepEqual(f.adopted, [chat]); assert.deepEqual(f.accepted, [ready]); assert.deepEqual(result, ready);
  assert.ok(f.calls.every(call => !/\/messages|\/commands/.test(call.path)));
});

test("原生准备创建草稿聊天保留 Library override 和显式空 ids，仅支持且实际覆盖时发送新字段", async context => {
  const { prepareDSHCommands } = await client(context);
  for (const libraryMCPSupported of [false, true]) for (const libraryMCPSelection of [undefined, null, { ids: [] }, { ids: ["extra"] }]) {
    const f = fixture({}, { libraryMCPSupported, libraryMCPSelection });
    await prepareDSHCommands(f.operation, f.options);
    assert.deepEqual(f.calls[0], { path: "/chats", body: { project_id: "project", backend: "deepseek-harness",
      ...(libraryMCPSupported && libraryMCPSelection ? { library_mcp_ids: libraryMCPSelection.ids } : {}) } });
    assert.deepEqual(f.calls[1].body, {}, "MCP override 只属于创建请求，不随 Agent 准备重发");
  }
});

test("Library-only 浏览不自动准备，通用菜单与原生命令仍正确发现", async context => {
  const { shouldPrepareDSHCommands } = await client(context);
  const native = { name: "inspect", kind: "skill", scope: "native" };
  const library = { name: "library:audit", kind: "skill", scope: "library" };
  const mcps = { name: "mcps", kind: "client" };
  for (const [message, open, suggestions, expected] of [
    ["/library:audit", false, [], false], ["/library:", false, [library], false],
    ["/LiBrArY:audit", false, [], false],
    ["/mcps", false, [], false], ["/MCPS", false, [mcps], false], ["/mcp", false, [mcps], false],
    ["/audit", false, [library], true], ["/plan", false, [{ ...library, displayName: "Plan" }], true],
    ["/", true, [native], false],
    ["/", false, [library, mcps], true], ["/ Keep this draft", false, [library], true],
    ["/inspect", false, [native], true], ["/plan", false, [], true], ["/unknown", false, [], true],
    ["/audit", false, [library, native], true], ["/mcps", false, [{ ...native, name: "mcps", kind: "control" }], true],
  ]) assert.equal(shouldPrepareDSHCommands(message, open, suggestions), expected, message);
  const { dshCommandAction } = await import("../src/use-dsh-commands.ts");
  assert.deepEqual(dshCommandAction("/LiBrArY:audit", [library]), { kind: "error", error: "No matching agent commands" });
});

test("已确认的非空配置只使用 config_options，已有聊天不重复创建", async context => {
  const { prepareDSHCommands } = await client(context);
  for (const selection of [undefined, { backend: "deepseek-harness", values: {} }, { backend: "codex", values: { model: "other" } },
    { backend: "deepseek-harness", values: { model: "beta", reasoning_effort: "high" } }]) {
    const f = fixture({}, { chat, selection });
    await prepareDSHCommands(f.operation, f.options);
    assert.equal(f.calls.length, 2); assert.equal(f.adopted.length, 0);
    assert.deepEqual(f.calls[0].body, selection?.backend === "deepseek-harness" && Object.keys(selection.values).length ? { config_options: selection.values } : {});
    assert.deepEqual(Object.keys(f.calls[0].body).filter(key => key !== "config_options"), []);
  }
});

test("Prepare 成功但身份读取失败时重试只 GET，创建和 Prepare 不重放", async context => {
  const { prepareDSHCommands } = await client(context), f = fixture();
  const request = f.options.request; let failed = false;
  f.options.request = async (path, body) => {
    if (path === "/chats/chat%20%2F%20one" && !failed) { failed = true; f.calls.push({ path, body }); throw new Error("identity unavailable"); }
    return request(path, body);
  };
  await assert.rejects(prepareDSHCommands(f.operation, f.options), /identity unavailable/);
  assert.equal(f.accepted.length, 0);
  await prepareDSHCommands(f.operation, f.options);
  assert.deepEqual(f.calls.map(call => call.path), ["/chats", "/chats/chat%20%2F%20one/agent", "/chats/chat%20%2F%20one", "/chats/chat%20%2F%20one"]);
  assert.equal(f.adopted.length, 1); assert.deepEqual(f.accepted, [ready]);
});

test("完整成功结束恢复凭据，后续同来源断线会重新准备且不重复创建", async context => {
  const { prepareDSHCommands } = await client(context), f = fixture();
  await prepareDSHCommands(f.operation, f.options);
  assert.deepEqual(f.operation, { chat: undefined, state: undefined });
  f.options.chat = { ...ready, agent_state: { status: "not_prepared", connected: false } };
  f.options.discoverCommands = true;
  await prepareDSHCommands(f.operation, f.options);
  assert.deepEqual(f.calls.map(call => call.path), ["/chats", "/chats/chat%20%2F%20one/agent", "/chats/chat%20%2F%20one",
    "/chats/chat%20%2F%20one/agent", "/chats/chat%20%2F%20one"]);
  assert.equal(f.adopted.length, 1);
});

test("创建后 Prepare 失败保留已创建 chat，重试只准备和读身份", async context => {
  const { prepareDSHCommands } = await client(context), f = fixture();
  const request = f.options.request; let failed = false;
  f.options.request = async (path, body) => {
    if (path.endsWith("/agent") && !failed) { failed = true; f.calls.push({ path, body }); throw new Error("prepare unavailable"); }
    return request(path, body);
  };
  await assert.rejects(prepareDSHCommands(f.operation, f.options), /prepare unavailable/);
  await prepareDSHCommands(f.operation, f.options);
  assert.deepEqual(f.calls.map(call => call.path), ["/chats", "/chats/chat%20%2F%20one/agent", "/chats/chat%20%2F%20one/agent", "/chats/chat%20%2F%20one"]);
  assert.equal(f.adopted.length, 1);
});

test("作用域变化在每阶段停止，不应用迟到结果或继续写请求", async context => {
  const { prepareDSHCommands } = await client(context);
  for (const stopAt of ["before", "/chats", "/chats/chat%20%2F%20one/agent", "/chats/chat%20%2F%20one"]) {
    let current = stopAt !== "before";
    const f = fixture({}, { current: () => current }); const request = f.options.request;
    f.options.request = async (path, body) => { const result = await request(path, body); if (path === stopAt) current = false; return result; };
    await assert.rejects(prepareDSHCommands(f.operation, f.options), error => error.name === "AbortError");
    assert.equal(f.accepted.length, 0);
    assert.equal(f.calls.length, ["before", "/chats", "/chats/chat%20%2F%20one/agent", "/chats/chat%20%2F%20one"].indexOf(stopAt));
  }
});

test("旧服务器、只读、Local、归档、非普通和忙碌聊天不能准备", async context => {
  const { canPrepareDSHCommands, prepareDSHCommands } = await client(context), caps = { commands: true };
  assert.equal(canPrepareDSHCommands(null, chat.backend, caps, true), true);
  assert.equal(canPrepareDSHCommands(null, chat.backend, caps, false), false);
  assert.equal(canPrepareDSHCommands(null, chat.backend, undefined, true), false);
  for (const override of [{ backend: "codex" }, { can_control: false }, { can_edit: false }, { local_session: true }, { archived: true },
    { automation_chat: true }, { project_plugin: "meetings" }, { origin_kind: "agent_delegation" }, { status: "running" },
    { turns: [{ id: "turn", status: "running" }] }, { queued_messages: [{ id: "queued" }] },
    { agent_state: { pending_approval: { id: "approval" } } }, { turns: [{ id: "turn", pending_approval: { id: "approval" } }] }]) {
    const blocked = { ...chat, ...override }, f = fixture({}, { chat: blocked });
    assert.equal(canPrepareDSHCommands(blocked, chat.backend, caps, true), false, JSON.stringify(override));
    await assert.rejects(prepareDSHCommands(f.operation, f.options), /read-only/);
    assert.equal(f.calls.length, 0);
  }
});

test("完整身份必须属于同项目、chat、权限和可用原生来源", async context => {
  const { prepareDSHCommands } = await client(context);
  for (const snapshot of [{ ...ready, id: "other" }, { ...ready, project_id: "other" }, { ...ready, can_control: false },
    { ...ready, native_history: { source_id: "native", status: "unavailable" } }, { ...ready, native_history: undefined }]) {
    const f = fixture({ chat, state }, { request: async () => snapshot });
    await assert.rejects(prepareDSHCommands(f.operation, f.options)); assert.equal(f.accepted.length, 0);
  }
});
