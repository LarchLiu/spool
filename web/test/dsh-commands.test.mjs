import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { SlashCommandMenu } from "../.test-build/components/web/src/slash-command-menu.js";
import { commandSuggestions, wikiCommand } from "../.test-build/slash-commands.js";
import { translator } from "../src/i18n.ts";
import { reconcile, reconcileMetadata } from "../.test-build/chat-state.js";

const plan = { name: "plan", description: "Toggle native plan mode", builtin: true, kind: "control", scope: "native", argumentHint: "[off]", argumentPolicy: "optional_off" };
const permission = { name: "permission", description: "Switch the permission preset (sandbox mode + approval policy)", builtin: true, kind: "control", scope: "native", argumentHint: "[preset]", argumentPolicy: "optional_token" };
const feedback = { name: "feedback", description: "Record feedback about this session", builtin: true, kind: "control", scope: "native", argumentHint: "<text>", argumentPolicy: "required_text" };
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

const renderMenu = (commands, message, locale = "en") => renderToStaticMarkup(createElement(SlashCommandMenu, {
  t: translator(locale), commands: commandSuggestions("/", commands, true), nativeControls: true, activeIndex: 0, onActiveIndex() {}, onSelect() {}, message,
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

test("内置 Wiki 与原生命令状态共存，状态不改变可选项或重复空提示", () => {
  for (const message of ["Loading agent commands…", "Could not load agent commands. Please retry.", "No matching agent commands"]) {
    const html = renderMenu([wikiCommand], message);
    assert.match(html, /role="status"/);
    assert.ok(html.includes(message));
    assert.equal((html.match(/role="status"/g) || []).length, 1);
    assert.equal((html.match(/role="option"/g) || []).length, 1);
    assert.match(html, /id="slash-command-0"[^>]*data-command="wiki"/);
    assert.match(html, /aria-selected="true"/);
    assert.doesNotMatch(html, /disabled=""/);
  }
  assert.doesNotMatch(renderMenu([wikiCommand, plan, skill]), /role="status"/);
  assert.equal((renderMenu([], "No matching agent commands").match(/role="status"/g) || []).length, 1);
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

test("busy and transient directory failures retry only GET with a bounded backoff", async context => {
  const { readDSHCommands } = await client(context);
  const { APIError } = await import("../src/api.ts");
  for (const error of [new APIError("Busy", 409, "dsh_session_busy"), new APIError("Unavailable", 503), new TypeError("Offline")]) {
    const calls = [], delays = [], accepted = [];
    await readDSHCommands("project", "chat", new AbortController().signal, () => true, value => accepted.push(value),
      async (path, body, signal) => {
        calls.push({ path, body, signal });
        if (calls.length < 3) throw error;
        return catalog;
      }, async delay => { delays.push(delay); });
    assert.deepEqual(delays, [1000, 3000]);
    assert.equal(calls.length, 3);
    assert.ok(calls.every(call => call.path.startsWith("/permissions?") && call.body === undefined));
    assert.deepEqual(accepted, [catalog]);

    let failures = 0;
    await assert.rejects(readDSHCommands("project", "chat", new AbortController().signal, () => true, () => assert.fail("Failed catalog accepted"),
      async () => { failures++; throw error; }, async () => {}), value => value === error);
    assert.equal(failures, 3, "持续失败在第三次读取后结束");
  }
});

test("permission and non-busy conflicts or invalid catalogs do not automatically retry", async context => {
  const { readDSHCommands } = await client(context);
  const { APIError } = await import("../src/api.ts");
  for (const error of [new APIError("Forbidden", 403), new APIError("Missing", 404), new APIError("Archived", 409),
    new APIError("Other conflict", 409, "dsh_source_changed"), new APIError("Invalid JSON", 200), new Error("Invalid response")]) {
    let calls = 0;
    await assert.rejects(readDSHCommands("project", "chat", new AbortController().signal, () => true, () => assert.fail("Failed catalog accepted"),
      async () => { calls++; throw error; }, async () => assert.fail("Non-transient failure scheduled retry")), value => value === error);
    assert.equal(calls, 1);
  }
  let invalidReads = 0;
  await assert.rejects(readDSHCommands("project", "chat", new AbortController().signal, () => true, () => assert.fail("Invalid catalog accepted"),
    async () => { invalidReads++; return { ...catalog, commandSource: "library" }; }, async () => assert.fail("Invalid catalog scheduled retry")), /Invalid DSH command catalog/);
  assert.equal(invalidReads, 1);
});

test("确定性目录与来源错误即使返回 5xx 也不自动重读，显式 Retry 只发 GET", async context => {
  const { readDSHCommands } = await client(context);
  const { APIError } = await import("../src/api.ts");
  for (const code of ["invalid_permission_catalog", "dsh_source_rejected"]) for (const status of [409, 500, 502, 503]) {
    const calls = [], accepted = [];
    let rejected = true;
    globalThis.fetch = async (path, options) => {
      calls.push({ path, ...options });
      return rejected ? Response.json({ error: "Directory rejected", code }, { status }) : Response.json(catalog);
    };
    const read = () => readDSHCommands("project", "chat", new AbortController().signal, () => true,
      value => accepted.push(value), undefined, async () => assert.fail("确定性错误不能安排退避重读"));
    await assert.rejects(read(), error => error instanceof APIError && error.status === status && error.code === code);
    assert.equal(calls.length, 1);
    assert.deepEqual(accepted, []);
    rejected = false;
    await read();
    assert.equal(calls.length, 2, "显式重读仅增加一次目录 GET");
    assert.deepEqual(accepted, [catalog]);
    assert.ok(calls.every(call => call.method === "GET" && call.body === undefined && call.path.startsWith("/api/permissions?")));
  }
});

test("HTTP 200 损坏 JSON 经真实 API 解码后不自动重读目录", async context => {
  const { readDSHCommands } = await client(context);
  const { APIError } = await import("../src/api.ts");
  let calls = 0;
  globalThis.fetch = async () => { calls++; return new Response('{"commands":[', { status: 200 }); };
  await assert.rejects(readDSHCommands("project", "chat", new AbortController().signal, () => true,
    () => assert.fail("损坏目录不能发布"), undefined, async () => assert.fail("损坏 JSON 不能安排退避重读")),
  error => error instanceof APIError && error.status === 200);
  assert.equal(calls, 1);
});

test("cancellation or a changed chat/account scope stops scheduled directory recovery", async context => {
  const { readDSHCommands } = await client(context);
  const { APIError } = await import("../src/api.ts");
  for (const cancel of [false, true]) {
    const controller = new AbortController();
    let current = true, calls = 0, release;
    const pending = readDSHCommands("project", "chat", controller.signal, () => current, () => assert.fail("Stale catalog accepted"),
      async () => { calls++; throw new APIError("Busy", 409, "dsh_session_busy"); }, () => new Promise(resolve => { release = resolve; }));
    await Promise.resolve();
    if (cancel) controller.abort(); else current = false;
    release(); await pending;
    assert.equal(calls, 1);
  }
  const controller = new AbortController();
  let calls = 0;
  const pending = readDSHCommands("project", "chat", controller.signal, () => true, () => assert.fail("Canceled catalog accepted"),
    async () => { calls++; throw new TypeError("Offline"); });
  await Promise.resolve(); controller.abort(); await pending;
  assert.equal(calls, 1, "取消会清理真实退避定时器");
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

test("Library capability cache identity changes on every transport/Skill flag, not unrelated capabilities", async context => {
  const { dshLibraryCapabilitiesKey } = await client(context);
  const key = dshLibraryCapabilitiesKey(capabilities);
  assert.equal(dshLibraryCapabilitiesKey({ ...capabilities, library_mcp: false, media: true }), key);
  for (const flag of ["library_mcp", "library_stdio", "library_sse", "library_skills"])
    assert.notEqual(dshLibraryCapabilitiesKey({ ...capabilities, [flag]: true }), key, flag);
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

test("native permission and feedback controls render their own names/descriptions and enforce server argument policies", async context => {
  const { dshCatalogCommands, dshCommandAction, executeDSHControl, readDSHCommands } = await client(context);
  const fullCatalog = { ...catalog, commands: [plan, permission, feedback, skill] };
  const accepted = [];
  await readDSHCommands("project", "chat", new AbortController().signal, () => true, value => accepted.push(value), async () => fullCatalog);
  assert.deepEqual(accepted, [fullCatalog]);
  const commands = dshCatalogCommands(fullCatalog, capabilities);
  assert.equal(commands.length, 4);

  const html = renderMenu(commands);
  assert.match(html, /<strong>Plan mode<\/strong>/);
  assert.match(html, /<strong>Permission preset<\/strong>/);
  assert.match(html, /\/permission \[preset\] · View or switch the permission preset/);
  assert.match(html, /<strong>Feedback<\/strong>/);
  assert.match(html, /\/feedback &lt;text&gt; · Record feedback about this session/);
  // Non-plan native controls must not inherit the plan mode title or hint.
  assert.doesNotMatch(renderMenu([permission, feedback]), /Turn plan mode on/);

  for (const ok of ["/permission", "/permission read-only", "  /permission workspace-write  ", "/feedback helpful note", "/feedback multi\nline"])
    assert.deepEqual(dshCommandAction(ok, commands), { kind: "control", command: ok });
  for (const bad of ["/permission\nread-only", "/permission read-only"])
    assert.deepEqual(dshCommandAction(bad, commands), { kind: "error", error: "This command accepts at most one argument." });
  for (const bad of ["/feedback", "/feedback   ", "/feedback note"])
    assert.deepEqual(dshCommandAction(bad, commands), { kind: "error", error: "This command requires an argument." });

  // Unknown argumentPolicy in catalog fails closed.
  const rejected = [];
  await assert.rejects(
    readDSHCommands("project", "chat", new AbortController().signal, () => true, value => rejected.push(value),
      async () => ({ ...catalog, commands: [{ ...permission, argumentPolicy: "arbitrary_exec" }] })),
    /Invalid DSH command catalog/,
  );
  assert.deepEqual(rejected, []);

  // Legacy server omitting argumentPolicy falls back to plan's optional_off behavior.
  const legacyPlan = { name: "plan", description: "Plan", builtin: true, kind: "control", scope: "native", argumentHint: "[off]" };
  assert.deepEqual(dshCommandAction("/plan", [legacyPlan]), { kind: "control", command: "/plan" });
  assert.deepEqual(dshCommandAction("/plan off", [legacyPlan]), { kind: "control", command: "/plan off" });
  assert.deepEqual(dshCommandAction("/plan extra", [legacyPlan]), { kind: "error", error: "DSH plan mode only supports no argument or off." });

  // executeDSHControl preserves optional agent_state returned by /permission.
  const updatedState = { status: "ready", connected: true, capabilities, config_options: [{ id: "permission", name: "Permissions", category: "permission", type: "select", current_value: "read-only" }] };
  captureFetch({ message: "preset read-only", command_id: "cmd-perm", agent_state: updatedState });
  const permResult = await executeDSHControl("chat", "/permission read-only");
  assert.equal(permResult.message, "preset read-only");
  assert.deepEqual(permResult.agent_state, updatedState);
});

test("原生命令名称、说明、参数提示和悬浮提示随界面语言切换，命令 token 保持不变", () => {
  const localized = [
    { locale: "zh-CN", permissionTitle: "权限预设", feedbackTitle: "反馈", permissionHint: "[预设]", feedbackHint: "&lt;内容&gt;",
      permissionDescription: "查看或切换权限预设（沙箱模式与审批策略）", feedbackDescription: "记录当前会话的反馈" },
    { locale: "en", permissionTitle: "Permission preset", feedbackTitle: "Feedback", permissionHint: "[preset]", feedbackHint: "&lt;text&gt;",
      permissionDescription: "View or switch the permission preset (sandbox mode + approval policy)", feedbackDescription: "Record feedback about this session" },
    { locale: "ja", permissionTitle: "権限プリセット", feedbackTitle: "フィードバック", permissionHint: "[プリセット]", feedbackHint: "&lt;内容&gt;",
      permissionDescription: "権限プリセットを確認・切り替え（サンドボックスモードと承認ポリシー）", feedbackDescription: "このセッションのフィードバックを記録" },
  ];
  for (const expected of localized) {
    // 同时覆盖旧服务端缺少 displayName 和已核实 producer 改名后的稳定展示名。
    for (const commands of [[permission, feedback], [
      { ...permission, name: "access", displayName: "Permission preset" },
      { ...feedback, name: "report", displayName: "Feedback" },
    ]]) {
      const html = renderMenu(commands, undefined, expected.locale);
      assert.ok(html.includes(`<strong>${expected.permissionTitle}</strong>`));
      assert.ok(html.includes(`<strong>${expected.feedbackTitle}</strong>`));
      assert.ok(html.includes(`/${commands[0].name} ${expected.permissionHint} · ${expected.permissionDescription}`));
      assert.ok(html.includes(`/${commands[1].name} ${expected.feedbackHint} · ${expected.feedbackDescription}`));
      assert.ok(html.includes(`title="${expected.permissionDescription}"`));
      assert.ok(html.includes(`title="${expected.feedbackDescription}"`));
      assert.ok(html.includes(`title="/${commands[0].name} ${expected.permissionHint}"`));
      assert.ok(html.includes(`title="/${commands[1].name} ${expected.feedbackHint}"`));
    }
  }
});

test("翻译仅命中目录自身的字符串，原型名称动态文本保持原样且菜单不崩溃", () => {
  for (const locale of ["en", "zh-CN", "ja"]) {
    const t = translator(locale);
    for (const text of ["constructor", "toString", "__proto__", "hasOwnProperty"]) {
      assert.equal(t(text), text);
      const html = renderMenu([{ ...permission, name: "custom", displayName: text, description: text, argumentHint: text }], undefined, locale);
      assert.ok(html.includes(`<strong>${text}</strong>`));
      assert.ok(html.includes(`/custom ${text} · ${text}`));
      assert.ok(html.includes(`title="${text}"`));
    }
    assert.equal(t("Feedback"), locale === "zh-CN" ? "反馈" : locale === "ja" ? "フィードバック" : "Feedback");
    assert.equal(t("Unknown {value}", { value: "原始值" }), "Unknown 原始值");
  }
});

test("optional_token 接受完整单行预设键，保留 ASCII 分隔符和原始命令且不校验键目录", async context => {
  const { dshCommandAction } = await client(context);
  const commands = [{ ...permission, aliases: ["access"] }];
  for (const command of ["/permission", "  /permission  ", "/permission read-only extra", "/permission\tTeam\tpreset",
    "/permission  Team   preset  ", "/permission Team preset 名称　custom", "/permission " + "长".repeat(129),
    "  /access\t unknown preset\tname   "]) {
    assert.deepEqual(dshCommandAction(command, commands), { kind: "control", command });
  }
  for (const command of ["/permission\nread-only", "/permission read\nonly", "/permission read\ronly", "/permission\r\n",
    "\n/permission preset", "/permission preset\n", "/permission preset", "/permission preset",
    "/permission\vpreset", "/permission\fpreset"]) {
    assert.equal(dshCommandAction(command, commands).kind, "error", JSON.stringify(command));
  }
  for (const argumentPolicy of ["arbitrary_exec"]) {
    assert.deepEqual(dshCommandAction("/permission custom preset", [{ ...permission, argumentPolicy }]),
      { kind: "error", error: "This command's argument policy is unsupported." });
  }
});

function controlSnapshot(updated_at, preset) {
  return { ...chat, id: "chat / one", updated_at, status: "completed", transcript: { parts: [] },
    agent_state: { status: "ready", connected: true, config_options: [{ id: "permission", current_value: preset }] } };
}

test("成功命令只读刷新完整快照，较新的实时状态拒绝旧 GET 并按版本更新详情和列表", async context => {
  const { executeDSHControl, refreshDSHControlChat } = await client(context);
  for (const revision of [11, 13]) {
    const command = "  /permission Team\tpreset  ", calls = [];
    let finish;
    globalThis.fetch = async (path, options) => {
      calls.push({ path, ...options });
      if (options.method === "POST") return Response.json({ message: "preset changed", agent_state: { status: "failed" } });
      return new Promise(resolve => { finish = resolve; });
    };
    let detail = controlSnapshot(10, "before"), listed = detail;
    const other = { ...detail, id: "other" };
    let list = [listed, other];
    const result = await executeDSHControl(detail.id, command);
    const controller = new AbortController();
    const pending = refreshDSHControlChat(detail.id, controller.signal, () => true, snapshot => {
      detail = reconcile(detail, snapshot);
      list = list.map(previous => reconcileMetadata(previous, snapshot) || previous);
    });
    // GET 等待期间到达较新的实时状态；无版本的命令响应不参与归并。
    const live = controlSnapshot(12, "live preset");
    detail = live; listed = live; list = [listed, other];
    const snapshot = controlSnapshot(revision, "snapshot preset");
    finish(Response.json(snapshot));
    await pending;
    assert.equal(result.message, "preset changed");
    if (revision < live.updated_at) {
      assert.equal(detail, live);
      assert.equal(list[0], live);
    } else {
      assert.deepEqual(detail.agent_state, snapshot.agent_state);
      assert.deepEqual(list[0].agent_state, snapshot.agent_state);
      assert.equal(detail.updated_at, revision);
      assert.equal(list[0].updated_at, revision);
    }
    assert.equal(list[1], other);
    assert.deepEqual(calls.map(call => call.method), ["POST", "GET"]);
    assert.deepEqual(JSON.parse(calls[0].body), { command });
    assert.equal(new URL(calls[1].path, "https://fixture.invalid").pathname, "/api/chats/chat%20%2F%20one");
    assert.equal(calls[1].body, undefined);
    assert.equal(calls[1].signal, controller.signal);
  }
});

test("刷新网络、HTTP 或 JSON 失败不推翻命令成功、不应用状态且不重发命令", async context => {
  const { executeDSHControl, refreshDSHControlChat } = await client(context);
  for (const failedRefresh of [() => { throw new Error("offline"); },
    () => Response.json({ error: "unavailable" }, { status: 503 }), () => new Response("{", { status: 200 })]) {
    const calls = [], accepted = [];
    globalThis.fetch = async (path, options) => {
      calls.push({ path, ...options });
      return options.method === "POST" ? Response.json({ message: "preset changed" }) : failedRefresh();
    };
    const result = await executeDSHControl("chat", "/permission Team preset");
    await assert.doesNotReject(refreshDSHControlChat("chat", new AbortController().signal, () => true, snapshot => accepted.push(snapshot)));
    assert.equal(result.message, "preset changed");
    assert.deepEqual(accepted, []);
    assert.deepEqual(calls.map(call => call.method), ["POST", "GET"]);
  }
});

test("导航、账号会话围栏失效或取消后丢弃刷新，错误会话快照也不能发布", async context => {
  const { refreshDSHControlChat } = await client(context);
  for (const reason of ["navigation", "account", "session", "aborted", "wrong-chat"]) {
    let finish, current = true;
    const accepted = [], controller = new AbortController();
    const pending = refreshDSHControlChat("chat / one", controller.signal, () => current, snapshot => accepted.push(snapshot),
      () => new Promise(resolve => { finish = resolve; }));
    if (["navigation", "account", "session"].includes(reason)) current = false;
    if (reason === "aborted") controller.abort();
    const snapshot = controlSnapshot(20, "late preset");
    finish(reason === "wrong-chat" ? { ...snapshot, id: "other" } : snapshot);
    await pending;
    assert.deepEqual(accepted, [], reason);
  }
  for (const reason of ["stale", "aborted"]) {
    const controller = new AbortController();
    if (reason === "aborted") controller.abort();
    await refreshDSHControlChat("chat", controller.signal, () => reason !== "stale", () => assert.fail("不能发布"),
      () => assert.fail("不能启动失效范围的请求"));
  }
});

test("未知原生说明保留原文，Skill 自定义名称和说明不套用内置命令翻译", () => {
  const custom = { ...feedback, name: "custom", displayName: "Custom control", description: "Custom native description", argumentHint: "<custom>" };
  const customSkill = { ...skill, displayName: "Feedback", description: feedback.description };
  const html = renderMenu([custom, customSkill], undefined, "zh-CN");
  assert.ok(html.includes("<strong>Custom control</strong>"));
  assert.ok(html.includes("/custom &lt;custom&gt; · Custom native description"));
  assert.ok(html.includes("<strong>Feedback</strong>"));
  assert.ok(html.includes(feedback.description));
  assert.ok(!html.includes("记录当前会话的反馈"));
});

const compact = { name: "shrink-context", aliases: ["圧縮"], displayName: "Compact context", description: "Compact older conversation history",
  builtin: true, kind: "control", scope: "native", argumentPolicy: "none", executionMode: "operation" };
const operation = { id: "11111111-2222-4333-8444-555555555555", command: "/shrink-context", status: "preparing", started_at: 1700000000000 };

test("compact uses the verified producer's actual token/alias and no arguments, never legacy plan semantics", async context => {
  const { dshCatalogCommands, dshCommandAction, readDSHCommands } = await client(context);
  const native = { ...catalog, commands: [compact, plan, skill] }, accepted = [];
  await readDSHCommands("project", "chat", new AbortController().signal, () => true, value => accepted.push(value), async () => native);
  assert.deepEqual(accepted, [native]);
  assert.deepEqual(dshCatalogCommands(native, capabilities), native.commands);
  for (const text of ["/shrink-context", "/圧縮", "  /圧縮  "])
    assert.deepEqual(dshCommandAction(text, native.commands), { kind: "control", command: text, executionMode: "operation" });
  for (const text of ["/shrink-context off", "/shrink-context text", "/shrink-context\ntext", "/圧縮\targ", "/圧縮 arg"])
    assert.deepEqual(dshCommandAction(text, native.commands), { kind: "error", error: "This command does not accept arguments." });
  assert.deepEqual(dshCommandAction("/compact", native.commands), { kind: "error", error: "No matching agent commands" });
  assert.deepEqual(dshCommandAction("/圧縮", native.commands, true), { kind: "error", error: "Agent commands do not accept attachments" });
  assert.deepEqual(dshCommandAction("/plan", native.commands), { kind: "control", command: "/plan" });
  assert.deepEqual(dshCommandAction("/inspect-project unchanged", native.commands), { kind: "message" });
});

test("compact producer 改名或禁用时合法同名 Skill 不被误判为 operation", async context => {
  const { dshCatalogCommands, dshCommandAction, readDSHCommands } = await client(context);
  const compactSkill = { ...skill, name: "compact" };
  for (const commands of [[compactSkill], [compact, compactSkill]]) {
    const native = { ...catalog, commands }, accepted = [];
    await readDSHCommands("project", "chat", new AbortController().signal, () => true,
      value => accepted.push(value), async () => native);
    assert.deepEqual(accepted, [native]);
    assert.deepEqual(dshCatalogCommands(native, capabilities), commands);
    assert.deepEqual(dshCommandAction("/compact instructions", commands), { kind: "message" });
  }
});

test("unknown execution modes and operation-policy mismatches fail closed before POST", async context => {
  const { dshCommandAction, dshCatalogCommands, readDSHCommands, executeDSHControl } = await client(context);
  for (const invalid of [{ ...compact, executionMode: "short" }, { ...compact, executionMode: "immediate" },
    { ...compact, executionMode: "future" }, { ...compact, executionMode: undefined },
    { ...compact, argumentPolicy: "optional_off" }, { ...compact, argumentPolicy: "future" }]) {
    assert.equal(dshCommandAction("/shrink-context", [invalid]).kind, "error");
    assert.deepEqual(dshCatalogCommands({ ...catalog, commands: [invalid] }, capabilities), []);
    await assert.rejects(readDSHCommands("project", "chat", new AbortController().signal, () => true, () => assert.fail("accepted invalid mode"),
      async () => ({ ...catalog, commands: [invalid] })), /Invalid DSH command catalog/);
  }
  let calls = 0;
  await assert.rejects(executeDSHControl("chat", "/shrink-context", "future", async () => { calls++; return {}; }), /execution mode is unsupported/);
  assert.equal(calls, 0);
});

test("compact POST sends operation mode only, accepts UUID operations, and never retries a lost or malformed acknowledgement", async context => {
  const { executeDSHControl } = await client(context);
  const calls = captureFetch({ message: "Accepted", operation });
  const response = await executeDSHControl("chat / one", "/shrink-context", "operation");
  assert.deepEqual(response.operation, operation);
  assert.equal(calls.length, 1);
  assert.deepEqual(JSON.parse(calls[0].body), { command: "/shrink-context", execution_mode: "operation" });
  for (const status of ["preparing", "running", "cancelling"])
    assert.equal((await executeDSHControl("chat", "/圧縮", "operation", async () => ({ message: "Accepted", operation: { ...operation, status } }))).operation.status, status);
  for (const value of [undefined, null, { ...operation, id: "native-internal-id" }, { ...operation, status: "completed" },
    { ...operation, started_at: "1700000000000" }, { ...operation, command: "" }]) {
    let count = 0;
    await assert.rejects(executeDSHControl("chat", "/shrink-context", "operation", async () => { count++; return { message: "Accepted", operation: value }; }), /invalid response/);
    assert.equal(count, 1);
  }
  let attempts = 0;
  await assert.rejects(executeDSHControl("chat", "/shrink-context", "operation", async () => { attempts++; throw new TypeError("connection lost"); }), /connection lost/);
  assert.equal(attempts, 1);
});

test("GET/SSE operation recovery and stop requests never invent a Turn or replay compact", async context => {
  const { activeCommandOperation, stopDSHOperation, dshCommandsRefreshKey } = await client(context);
  const active = { ...chat, command_operation: operation, command_results: [] };
  assert.deepEqual(activeCommandOperation(active), operation);
  const result = { ...operation, status: "unknown", history_status: "unverified", message: "Lost result", created_at: 2 };
  const terminal = { ...active, command_results: [result] };
  assert.equal(activeCommandOperation(terminal), undefined);
  assert.notEqual(dshCommandsRefreshKey(active), dshCommandsRefreshKey(terminal));
  assert.deepEqual(active.turns, []);
  const requests = [];
  await stopDSHOperation("chat / one", operation.id, async (path, body) => { requests.push({ path, body }); return active; });
  assert.deepEqual(requests, [{ path: "/chats/chat%20%2F%20one/stop", body: { operation_id: operation.id } }]);
});

test("compact names, descriptions, operation states and unverified terminal notices are localized without changing Skills", async context => {
  const { dshOperationStatus, dshResultNotices } = await client(context);
  const expected = { en: ["Compact context", "Compact older conversation history", "Context compaction outcome is unknown."],
    "zh-CN": ["压缩上下文", "压缩较早的对话历史", "上下文压缩结果未知。"],
    ja: ["コンテキストを圧縮", "古い会話履歴を圧縮", "コンテキストの圧縮結果は不明です。"] };
  const result = { id: operation.id, command: operation.command, status: "unknown", history_status: "unverified", message: "Native literal <output>", created_at: 2 };
  for (const [locale, [title, description, terminal]] of Object.entries(expected)) {
    const t = translator(locale), html = renderMenu([compact, skill], undefined, locale);
    assert.ok(html.includes(`<strong>${title}</strong>`));
    assert.ok(html.includes(`/shrink-context · ${description}`));
    assert.ok(html.includes('title="/shrink-context"'));
    assert.ok(!html.includes("Turn plan mode on"));
    assert.ok(html.includes("Inspect project health"));
    for (const status of ["preparing", "running", "cancelling"])
      assert.ok(t(dshOperationStatus({ ...operation, status })).length > 0);
    const notices = dshResultNotices([result], t);
    assert.ok(notices[0].message.includes(terminal));
    assert.ok(notices[0].message.includes(t("Compacted history could not be confirmed. Reload this chat to check its native history.")));
    assert.ok(notices[0].message.includes(result.message));
    assert.equal(result.message, "Native literal <output>");
    for (const [status, message] of Object.entries({ completed: "Context compaction completed.", failed: "Context compaction failed.",
      stopped: "Context compaction stopped.", unknown: "Context compaction outcome is unknown." })) {
      const fixed = { ...result, status, history_status: "confirmed", message };
      assert.equal(dshResultNotices([fixed], t)[0].message, t(message));
      assert.equal(dshResultNotices([{ ...fixed, message: message + "\nNative detail" }], t)[0].message,
        t(message) + "\nNative detail");
      if (status === "failed" || status === "unknown") {
        const native = status === "failed" ? "Context compaction failed; the native history may have changed."
          : "Context compaction result is unknown; the native history may have changed.";
        assert.equal(dshResultNotices([{ ...fixed, message: native }], t)[0].message, t(message));
      }
    }
    const legacy = { id: "legacy", command: "/plan", message: "Plan enabled", created_at: 1 };
    assert.equal(dshResultNotices([legacy], t)[0], legacy);
  }
});

test("native /plan with policy=plan routes controls vs messages, supports attachments, and localizes hint", async context => {
  const { dshCommandAction, dshCatalogCommands, readDSHCommands } = await client(context);
  const planWork = {
    name: "plan",
    aliases: ["计划"],
    description: "Toggle plan mode",
    argumentHint: "[off|<message>]",
    argumentPolicy: "plan",
    kind: "control",
    scope: "native",
    builtin: true,
  };
  const goalWork = {
    name: "goal",
    displayName: "Goal",
    description: "Goal",
    argumentHint: "[<objective>|clear|edit <objective>|pause|resume]",
    argumentPolicy: "goal",
    executionMode: "operation",
    kind: "control",
    scope: "native",
    builtin: true,
  };
  const catalog = { backend: "deepseek-harness", commandSource: "native", modes: [], commands: [planWork, goalWork, skill], commands_ready: true };
  let accepted = null;
  await readDSHCommands("proj", "chat", new AbortController().signal, () => true, value => { accepted = value; }, async () => catalog);
  assert.deepEqual(accepted, catalog);
  const visible = dshCatalogCommands(catalog, { commands: true, native_skills: true });
  assert.equal(visible.length, 3);

  // Controls without attachments
  assert.deepEqual(dshCommandAction("/plan", visible, false), { kind: "control", command: "/plan" });
  assert.deepEqual(dshCommandAction("/plan off", visible, false), { kind: "control", command: "/plan off" });
  assert.deepEqual(dshCommandAction("/计划 off", visible, false), { kind: "control", command: "/计划 off" });

  // Message work with and without attachments
  assert.deepEqual(dshCommandAction("/plan design rollout", visible, false), { kind: "message" });
  assert.deepEqual(dshCommandAction("/plan\nmultiline\nplan", visible, false), { kind: "message" });
  assert.deepEqual(dshCommandAction("/plan design rollout", visible, true), { kind: "message" });
  assert.deepEqual(dshCommandAction("/plan", visible, true), { kind: "message" });
  assert.deepEqual(dshCommandAction("/计划 设计方案", visible, true), { kind: "message" });
  assert.deepEqual(dshCommandAction("/plan OFF", visible, false), { kind: "message" });

  // Non-horizontal whitespace before off must be rejected consistently with backend dshValidateControlArgs
  for (const badOff of ["/plan 　off", "/plan \voff", "/plan \foff", "/plan\noff"]) {
    assert.deepEqual(dshCommandAction(badOff, visible, false), { kind: "error", error: "Invalid native control command" });
  }

  // Empty/unmatched catalog with attachments should report missing command instead of misleading attachment error
  assert.deepEqual(dshCommandAction("/plan inspect", [], true), { kind: "error", error: "No matching agent commands" });

  // Attachment rejections
  assert.deepEqual(dshCommandAction("/plan off", visible, true), { kind: "error", error: "Attachments cannot accompany /plan off." });
  assert.deepEqual(dshCommandAction("/计划 off", visible, true), { kind: "error", error: "Attachments cannot accompany /plan off." });
  assert.deepEqual(dshCommandAction("/goal ship it", visible, true), { kind: "error", error: "Agent commands do not accept attachments" });
  assert.deepEqual(dshCommandAction("/inspect-project", visible, true), { kind: "error", error: "Agent commands do not accept attachments" });

  // Menu renders localized plan title and [off|<message>] hint
  for (const [locale, title, hint] of [
    ["en", "Plan mode", "[off|<message>]"],
    ["zh-CN", "计划模式", "[off|<消息>]"],
    ["ja", "プランモード", "[off|<メッセージ>]"],
  ]) {
    const html = renderMenu([planWork], undefined, locale);
    assert.ok(html.includes(`<strong>${title}</strong>`), `${locale}: missing title`);
    assert.ok(html.includes(`/plan ${hint.replace(/</g, "&lt;").replace(/>/g, "&gt;")}`), `${locale}: missing hint in ${html}`);
  }
});

test("DSH command catalog accepts valid Library catalog and library:<id> skills when bridge capabilities are enabled", async context => {
  const { dshCatalogCommands, dshCommandAction, readDSHCommands } = await client(context);
  const libSkill = {
    name: "library:audit-1",
    displayName: "Audit Guide",
    description: "Run audit checklist",
    builtin: false,
    kind: "skill",
    scope: "library",
    pluginId: "audit-1",
  };
  const withLibrary = {
    ...catalog,
    commands: [plan, skill, libSkill],
    library: {
      version: 1,
      default_mcp_ids: ["http-1"],
      selected_mcp_ids: ["http-1"],
      mcps: [
        { id: "http-1", kind: "mcp", name: "Docs HTTP", enabled: true, revision: "1", transport: "http" },
        { id: "sse-1", kind: "mcp", name: "Legacy SSE", enabled: true, revision: "1", transport: "sse" },
      ],
    },
  };
  const accepted = [];
  await readDSHCommands("project", "chat", new AbortController().signal, () => true, value => accepted.push(value), async () => withLibrary);
  assert.deepEqual(accepted, [withLibrary]);

  // Without library_skills capability, library:<id> stays hidden; with it, it is exposed.
  assert.deepEqual(dshCatalogCommands(withLibrary, { commands: true, native_skills: true }), [plan, skill]);
  assert.deepEqual(dshCatalogCommands(withLibrary, { commands: true, native_skills: true, library_skills: true }), [plan, skill, libSkill]);

  // /library:<id> submits as a message without attachments and rejects attachments.
  assert.deepEqual(dshCommandAction("/library:audit-1 check auth", [plan, skill, libSkill], false), { kind: "message" });
  assert.deepEqual(dshCommandAction("/library:audit-1", [plan, skill, libSkill], true), { kind: "error", error: "Agent commands do not accept attachments" });

  // Malformed library catalog or non-namespaced / wrong-case scope:library skill still fails closed.
  for (const bad of [
    { ...catalog, library: { version: 2, mcps: [], default_mcp_ids: [], selected_mcp_ids: [] } },
    { ...catalog, commands: [{ ...libSkill, name: "library:" }] },
    { ...catalog, commands: [{ ...libSkill, name: "LIBRARY:audit-1" }] },
    { ...catalog, commands: [{ ...libSkill, name: "audit-1" }] },
  ]) {
    await assert.rejects(
      readDSHCommands("project", "chat", new AbortController().signal, () => true, () => assert.fail("accepted invalid library catalog"), async () => bad),
      /Invalid DSH command catalog/,
    );
  }
});
