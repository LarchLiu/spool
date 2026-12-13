import assert from "node:assert/strict";
import test from "node:test";
import { createElement as h } from "react";
import { renderToStaticMarkup as render } from "react-dom/server";
import { agentName, agentControl, availableAgent, nativeMessageOptions } from "../src/agent-presentation.ts";
import { AgentIcon } from "../src/agent-icon.tsx";
import { AgentModelMenu } from "../src/agent-model-menu.tsx";
import { ACPAgentControls } from "../src/acp-agent-controls.tsx";
import { canDeleteChat, canEditChat, reconcileMetadata } from "../src/chat-state.ts";
import { fileURLToPath } from "node:url";
import { optionalLibraryMCPIDs } from "../src/chat-library.ts";
import { createTestViteServer } from "./vite-fixture.mjs";

test("浏览器显式准备和 boolean false 配置，后台审批只在真实点击后提交空 turn_id", {
  timeout: 30_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const id = "virtual:acp-controls";
  const initial = { ...state, config_options: state.config_options.map(option => option.id === "thinking" ? { ...option, current_value: true } : option) };
  const fixture = `
    import "/src/style.css";
    import { createElement as h, useState } from "react";
    import { createRoot } from "react-dom/client";
    import { ACPAgentControls } from "/src/acp-agent-controls.tsx";
    import { ApprovalCard } from "/src/approval-card.tsx";
    import { api } from "/src/api.ts";
    import { usePermissionModes } from "/src/permission-picker.tsx";
    window.permissionReads = 0;
    function App() {
      const [state, update] = useState(${JSON.stringify(initial)});
      const permission = usePermissionModes("project", "chat", "acp:antigravity", true, "fullAccess", async () => { window.permissionReads++; return { modes: [] }; });
      return h("div", { style: { padding: "16px", paddingTop: "400px" } },
        h("output", { "data-testid": "permission-state" }, String(permission.ready) + "/" + String(permission.loading) + "/" + permission.mode),
        h(ACPAgentControls, { state, disabled: false, t: key => key,
          onPrepare: async () => update(await api("/chats/chat/agent", {})),
          onChange: async config_options => update(await api("/chats/chat/agent/config", { config_options })), onError: error => { throw error; } }),
        h(ApprovalCard, { request: { id: "background-approval", title: "Background tool" }, chatID: "chat", turnID: "", t: key => key, onError: error => { throw error; } }));
    }
    createRoot(document.getElementById("root")).render(h(App));`;
  const server = await createTestViteServer(context, {
    root: fileURLToPath(new URL("..", import.meta.url)), configFile: false,
    logLevel: "error", appType: "custom", server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" },
    plugins: [{ name: "acp-controls", resolveId(source) { if (source === id) return "\0" + id; }, load(source) { if (source === "\0" + id) return fixture; },
      configureServer(server) { server.middlewares.use((request, response, next) => { if (request.url !== "/acp-controls") return next(); response.setHeader("Content-Type", "text/html"); response.end('<div id="root"></div><script type="module" src="/@id/' + id + '"></script>'); }); } }],
  });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
  context.after(() => browser.close());
  const page = await browser.newPage({ viewport: { width: 360, height: 850 } });
  const requests = [];
  await page.route("**/api/chats/chat/**", async route => {
    const request = route.request(), body = request.postDataJSON();
    requests.push({ path: new URL(request.url()).pathname, body, capability: request.headers()["x-spool-client-capabilities"] });
    let result = new URL(request.url()).pathname.endsWith("/agent")
      ? { ...initial, status: "error", capabilities: { config: false }, config_options: [], error: "saved configuration is unavailable" }
      : initial;
    if (Object.hasOwn(body, "config_options")) result = { ...initial, config_options: initial.config_options.map(option => Object.hasOwn(body.config_options, option.id) ? { ...option, current_value: body.config_options[option.id] } : option) };
    await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(result) });
  });
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/acp-controls`);
  await page.locator("summary").click();
  await page.getByLabel("Thinking", { exact: true }).waitFor();
  assert.deepEqual(requests, []);
  assert.equal(await page.getByTestId("permission-state").textContent(), "true/false/");
  assert.equal(await page.evaluate(() => window.permissionReads), 0);
  const bounds = await page.locator(".acp-agent-panel").boundingBox();
  assert.ok(bounds.x >= 0 && bounds.x + bounds.width <= 360, "窄屏配置面板不应越过视口");
  await Promise.all([
    page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/agent/config") && response.status() === 200),
    page.getByLabel("Thinking", { exact: true }).click(),
  ]);
  await page.waitForFunction(() => !document.querySelector('input[type="checkbox"]').checked);
  assert.deepEqual(requests[0].body, { config_options: { thinking: false } });
  assert.equal(requests[0].capability, "agent-profiles-v1");
  await Promise.all([
    page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/agent") && response.status() === 200),
    page.getByRole("button", { name: "Prepare agent", exact: true }).click(),
  ]);
  assert.deepEqual(requests[1].body, {});
  await page.getByText("saved configuration is unavailable").waitFor();
  await Promise.all([
    page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/agent/config") && response.status() === 200),
    page.getByRole("button", { name: "Clear saved agent settings", exact: true }).click(),
  ]);
  assert.deepEqual(requests[2].body, { config_options: {} });
  await page.getByLabel("Thinking", { exact: true }).waitFor();
  await page.locator("summary").click();
  await page.getByRole("button", { name: "Deny", exact: true }).click();
  await page.waitForFunction(() => document.querySelector(".approval-card").classList.contains("resolved") || [...document.querySelectorAll(".approval-card button")].every(button => button.disabled));
  assert.equal(requests[3].body.id, "background-approval");
  assert.equal(requests[3].body.turn_id, "");
  assert.equal(requests[3].body.allow, false);
});

test("真实 composer Prepare 保留显式 MCP 选择，配置清除和后续发送不会回传旧模型", {
  timeout: 60_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const server = await createTestViteServer(context, {
    root: fileURLToPath(new URL("..", import.meta.url)), configFile: false, logLevel: "error",
    server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" },
  });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
  context.after(() => browser.close());
  for (const selected of [[], ["http-extra"]]) {
    const page = await browser.newPage();
    const requests = [], pageErrors = [];
    page.on("pageerror", error => pageErrors.push(error.message));
    page.on("console", message => { if (message.type() === "error") pageErrors.push(message.text()); });
    const capabilities = { config: true, library_mcp: true };
    let created = false;
    let agentState = { ...state, capabilities, config_options: [{ id: "model", name: "Agent model", type: "select", current_value: "old-model", options: [{ value: "old-model", name: "Old model" }, { value: "new-model", name: "New model" }] }] };
    let current = { id: "chat", project_id: "project", backend: "acp:antigravity", title: "ACP chat", status: "ready", updated_at: 1, model: "old-model", reasoning_effort: "high", turns: [], transcript: { source: "acp-spool", parts: [] }, agent_state: agentState, can_edit: true, can_delete: true };
    await page.route("**/api/**", async route => {
      const request = route.request(), path = new URL(request.url()).pathname;
      const body = request.method() === "POST" ? request.postDataJSON() : undefined;
      if (body) requests.push({ path, body });
      let result = {};
      if (path === "/api/version") result = { version: "test" };
      else if (path === "/api/me") result = { user: { id: "owner", nickname: "Owner" }, csrf: "fixture" };
      else if (path === "/api/navigation") result = { projects: [{ id: "project", name: "Project", archived: false }], chats: created ? [current] : [], sidebar: {} };
      else if (path === "/api/agents") result = [{ backend: current.backend, enabled: true, installed: true, version: "test", capabilities, catalog: { models: [], defaultModel: "old-model", defaultEffort: "high" } }];
      else if (path === "/api/profiles") result = { revision: 1, people: [] };
      else if (path === "/api/permissions") result = { modes: [], library: { version: 1, mcps: ["http-default", "http-extra"].map(id => ({ id, name: id, kind: "mcp", enabled: true, transport: "http" })), default_mcp_ids: ["http-default"], selected_mcp_ids: current.library_mcp_selection?.ids || ["http-default"] } };
      else if (path === "/api/chats") { created = true; current = { ...current, library_mcp_selection: { ids: body.library_mcp_ids || ["http-default"] } }; result = current; }
      else if (path === "/api/chats/chat/agent/config") {
        agentState = { ...agentState, config_options: agentState.config_options.map(option => ({ ...option, current_value: body.config_options.model || "old-model" })) };
        result = agentState;
      } else if (path === "/api/chats/chat/agent") result = agentState;
      else if (path === "/api/chats/chat" || path === "/api/chats/chat/messages") result = current;
      else if (path === "/api/chats/chat/workspace") result = { path: "/fixture", branch: "main", kind: "main", available: true, workspaces: [] };
      else if (path.endsWith("/files")) result = { path: ".", entries: [] };
      else if (path === "/api/federation/agents" || /\/(?:online|people|federation|remote-agents|commands|kanban-items)$/.test(path)) result = [];
      await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(result) });
    });
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/`);
    await page.getByRole("button", { name: "Remove http-default", exact: true }).waitFor();
    if (selected.length) {
      await page.getByRole("button", { name: "Select MCPs for this chat", exact: true }).click();
      await page.getByRole("option", { name: /http-extra/ }).click();
      await page.getByRole("button", { name: "Done", exact: true }).click();
    }
    await page.getByRole("button", { name: "Remove http-default", exact: true }).click();
    await page.locator(".acp-agent-controls summary").click();
    await page.getByRole("button", { name: "Prepare agent", exact: true }).click();
    const modelSelect = page.locator(".acp-agent-panel").getByRole("combobox");
    await modelSelect.waitFor({ state: "attached" });
    if (!await modelSelect.isVisible()) await page.locator(".acp-agent-controls summary").click();
    assert.deepEqual(requests.find(value => value.path === "/api/chats").body, { project_id: "project", backend: current.backend, library_mcp_ids: selected });
    try {
      await page.getByRole("button", { name: "Clear saved agent settings", exact: true }).click({ timeout: 5_000 });
    } catch (error) {
      throw new Error(JSON.stringify({ pageErrors, requests, visible: await page.locator("body").innerText() }), { cause: error });
    }
    await page.waitForFunction(() => document.querySelector('.acp-agent-panel button')?.disabled === false);
    assert.deepEqual(requests.find(value => value.path.endsWith("/agent/config")).body, { config_options: {} });
    await modelSelect.selectOption("new-model");
    await page.waitForFunction(() => document.querySelector('.acp-agent-panel select')?.value === 'new-model' && !document.querySelector('.acp-agent-panel select').disabled);
    await page.locator("#chat-message").fill("Hello after changing agent model");
    await Promise.all([
      page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/messages")),
      page.locator("#chat-message").press("Enter"),
    ]);
    const message = requests.find(value => value.path.endsWith("/messages")).body;
    assert.equal(message.message, "Hello after changing agent model");
    for (const field of ["model", "reasoning_effort", "permission_mode", "config_options"]) assert.equal(Object.hasOwn(message, field), false, field);
    await page.close();
  }
});

const t = key => key;
const state = { status: "ready", connected: true, capabilities: { config: true }, config_options: [
  { id: "model", name: "Agent model", type: "select", current_value: "provider/model", options: [{ value: "provider/model", name: "Model", group: "Provider" }] },
  { id: "thinking", name: "Thinking", type: "boolean", current_value: false },
  { id: "future", name: "Future option", type: "future", current_value: "opaque" },
] };

test("公共 Agent 身份不伪装成原生连接器，ACP 控件按能力默认关闭", () => {
  assert.equal(agentName("acp:antigravity"), "Antigravity");
  assert.equal(agentName("acp:other"), "acp:other");
  assert.equal(agentName("acp:other", "Other Agent"), "Other Agent");
  assert.match(render(h(AgentIcon, { backend: "acp:antigravity" })), /aria-label="Antigravity"/);
  assert.match(render(h(AgentIcon, { backend: "acp:other" })), /aria-label="acp:other"/);
  assert.equal(agentControl("codex", undefined, "media"), true);
  assert.equal(agentControl("acp:antigravity", undefined, "steering"), false);
  assert.equal(agentControl("acp:antigravity", state, "config"), true);
  assert.equal(availableAgent({ backend: "unknown", enabled: true, installed: true }), false);
  assert.equal(availableAgent({ backend: "acp:other", enabled: true, installed: true }), true);
  const chat = { backend: "acp:antigravity", user_id: "owner", can_edit: true, agent_state: { capabilities: { delete: false } } };
  assert.equal(canDeleteChat(chat, "owner"), false);
  assert.equal(canDeleteChat({ ...chat, can_delete: true }, "owner"), true);
  assert.equal(canDeleteChat({ ...chat, can_delete: false }, "owner"), false);
  assert.equal(canEditChat({ ...chat, can_control: true, can_edit: false }, "owner"), false);
  assert.equal(canEditChat({ ...chat, can_control: false, can_edit: true }, "owner"), true);
  assert.deepEqual(optionalLibraryMCPIDs({ ids: ["native-resource"] }, "acp:antigravity"), {});
  assert.deepEqual(optionalLibraryMCPIDs({ ids: ["native-resource"] }, "codex"), { library_mcp_ids: ["native-resource"] });
});

test("动态配置保留实际模型值与 boolean false，渲染不会准备或配置 Agent", () => {
  let calls = 0;
  const html = render(h(ACPAgentControls, { state, disabled: false, t,
    onPrepare: async () => calls++, onChange: async () => calls++, onError: assert.fail }));
  assert.match(html, /Prepare agent/);
  assert.match(html, /value="provider\/model" selected/);
  assert.match(html, /Provider · Model/);
  assert.match(html, /type="checkbox"/);
  assert.doesNotMatch(html, /checked=""|Future option/);
  assert.equal(calls, 0);
  const unavailable = render(h(ACPAgentControls, { state: { ...state, capabilities: { config: false } }, disabled: true, t,
    onPrepare: async () => calls++, onChange: async () => calls++, onError: assert.fail }));
  assert.doesNotMatch(unavailable, /<select|checkbox/);
});

test("ACP 菜单禁用跨连接器转换，不展示原生 effort 或转换提示", () => {
  const agents = ["codex", "acp:antigravity", "acp:other"].map(backend => ({ backend, enabled: true, installed: true, catalog: { models: [] } }));
  const html = render(h(AgentModelMenu, { agents, selection: { backend: "acp:antigravity", model: "", effort: "" }, currentBackend: "acp:antigravity", t, onChange: assert.fail }));
  assert.match(html, /Antigravity/);
  assert.doesNotMatch(html, /type="range"|no adjustable reasoning|converted context|Only sending with another agent/);
  assert.equal((html.match(/disabled=""/g) || []).length, 2);
});

test("ACP 消息不回传过时的原生选择，原生 Agent 保留原有请求字段", () => {
  assert.deepEqual(nativeMessageOptions("acp:antigravity", "old-model", "high", "plan"), {});
  for (const backend of ["codex", "claude"]) {
    assert.deepEqual(nativeMessageOptions(backend, "chosen-model", "high", "plan"), {
      model: "chosen-model", reasoning_effort: "high", permission_mode: "plan",
    });
  }
  assert.deepEqual(optionalLibraryMCPIDs({ ids: ["http-extra"] }, "acp:antigravity", true), { library_mcp_ids: ["http-extra"] });
  assert.deepEqual(optionalLibraryMCPIDs({ ids: [] }, "acp:antigravity", true), { library_mcp_ids: [] });
  assert.deepEqual(optionalLibraryMCPIDs(undefined, "acp:antigravity", true), {});
});

test("已失效配置的清除入口不依赖 Agent 仍公布 config 能力", () => {
  const html = render(h(ACPAgentControls, { state: { ...state, status: "error", capabilities: { config: false }, config_options: [], error: "unavailable configuration" }, disabled: false, t,
    onPrepare: assert.fail, onChange: assert.fail, onError: assert.fail }));
  assert.match(html, /<button type="button">Clear saved agent settings<\/button>/);
  const draft = render(h(ACPAgentControls, { disabled: false, t, onPrepare: assert.fail, onChange: assert.fail, onError: assert.fail }));
  assert.match(draft, /<button type="button" disabled="">Clear saved agent settings<\/button>/);
});

test("Agent 状态与后台审批在旧服务端 metadata 缺失时保留，在新状态时替换", () => {
  const previous = { id: "chat", updated_at: 1, turns: [], agent_state: { ...state, pending_approval: { id: "approval" } } };
  const legacy = reconcileMetadata(previous, { id: "chat", updated_at: 2 });
  assert.equal(legacy.agent_state.pending_approval.id, "approval");
  const next = reconcileMetadata(legacy, { id: "chat", updated_at: 3, agent_state: state });
  assert.equal(next.agent_state, state);
  assert.equal(next.agent_state.pending_approval, undefined);
});
