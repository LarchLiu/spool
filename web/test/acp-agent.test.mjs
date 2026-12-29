import assert from "node:assert/strict";
import test from "node:test";
import { createElement as h } from "react";
import { renderToStaticMarkup as render } from "react-dom/server";
import { agentName, agentControl, availableAgent, isACP, nativeAgent, supportsAgentConfig, turnForkMode, nativeMessageOptions } from "../src/agent-presentation.ts";
import { pasteAttachments } from "../src/attachment-selection.ts";
import { AgentIcon } from "../src/agent-icon.tsx";
import { AgentModelMenu } from "../src/agent-model-menu.tsx";
import { AgentModelControls, AgentThinkingControls, AgentConfigOptions, agentConfigModelLabel, agentConfigPermissionLabel } from "../src/agent-config-controls.tsx";
import { agentConfigCategory, agentConfigDraftSections, agentConfigOptions, agentConfigSection, agentConfigValue, invalidAgentConfigIDs, isAgentConfigCatalog, optionalAgentConfigOptions } from "../src/agent-config.ts";
import { canDeleteChat, canEditChat, reconcileMetadata } from "../src/chat-state.ts";
import { fileURLToPath } from "node:url";
import { optionalLibraryMCPIDs, libraryMCPAvailable } from "../src/chat-library.ts";
import { chooseModel, chatSelection, compatibleChatBackend, effortChoices } from "../src/model-selection.ts";
import { TurnWorkSummary } from "../src/turn-work-summary.tsx";
import { translator } from "../src/i18n.ts";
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
    import { ChatTitleMenu } from "/src/chat-title-menu.tsx";
    import { ComposerModelPicker } from "/src/chat-composer.tsx";
    import { ApprovalCard } from "/src/approval-card.tsx";
    import { api } from "/src/api.ts";
    import { usePermissionModes } from "/src/permission-picker.tsx";
    window.permissionReads = 0;
    function App() {
      const [state, update] = useState(${JSON.stringify(initial)}), [open, setOpen] = useState(false);
      const change = async config_options => update(await api("/chats/chat/agent/config", { config_options }));
      const config = { source: "confirmed", options: state.capabilities?.config ? state.config_options : [], choices: {}, editable: !!state.capabilities?.config, error: state.error, change, resetDraft: () => {}, retry: () => {} };
      const permission = usePermissionModes("project", "chat", "acp:antigravity", true, "fullAccess", async () => { window.permissionReads++; return { modes: [] }; });
      return h("div", { style: { padding: "16px", paddingTop: "400px" } },
        h("output", { "data-testid": "permission-state" }, String(permission.ready) + "/" + String(permission.loading) + "/" + permission.mode),
        h(ChatTitleMenu, { title: "ACP chat", pinned: false, onTogglePin: () => {}, canRename: false, canArchive: false, canDelete: false, t: key => key,
          onPrepareAgent: async () => update(await api("/chats/chat/agent", {})), onRename: async () => {}, onArchive: async () => {}, onDelete: async () => {}, onError: error => { throw error; } }),
        h(ComposerModelPicker, { open, onOpen: setOpen, disabled: false, agentConfig: config, agents: [{ backend: "acp:antigravity", enabled: true, installed: true, catalog: { models: [] } }], selection: { backend: "acp:antigravity", model: "", effort: "" }, t: key => key, onChange: () => {} }),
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
  const page = await browser.newPage({ locale: "en-US", viewport: { width: 360, height: 850 } });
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
  assert.equal(await page.getByRole("button", { name: "Agent settings", exact: true }).count(), 0);
  assert.equal(await page.getByRole("menuitem", { name: /^Prepare agent/ }).count(), 0);
  await page.getByRole("button", { name: "Choose agent and model", exact: true }).click();
  await page.getByRole("radiogroup", { name: "Thinking", exact: true }).waitFor();
  assert.deepEqual(requests, []);
  assert.equal(await page.getByTestId("permission-state").textContent(), "true/false/");
  assert.equal(await page.evaluate(() => window.permissionReads), 0);
  const bounds = await page.getByRole("region", { name: "Choose agent and model", exact: true }).boundingBox();
  assert.ok(bounds.x >= 0 && bounds.x + bounds.width <= 360, "窄屏配置面板不应越过视口");
  await Promise.all([
    page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/agent/config") && response.status() === 200),
    page.getByRole("radiogroup", { name: "Thinking", exact: true }).getByRole("radio", { name: "Off", exact: true }).click(),
  ]);
  await page.waitForFunction(() => document.querySelector('[data-config-id="thinking"] [role="radio"][aria-checked="true"]')?.textContent === "Off");
  assert.deepEqual(requests[0].body, { config_options: { thinking: false } });
  const capabilities = requests[0].capability.split(",").map(capability => capability.trim());
  assert.ok(capabilities.includes("agent-profiles-v1"), "ACP 请求协商 Agent 身份，允许其他 capability 扩展");
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: "Chat options: ACP chat", exact: true }).click();
  await page.getByText("Prepare creates or resumes an agent session.", { exact: true }).waitFor();
  await Promise.all([
    page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/agent") && response.status() === 200),
    page.getByRole("menuitem", { name: /^Prepare agent/ }).click(),
  ]);
  assert.deepEqual(requests[1].body, {});
  await page.getByRole("button", { name: "Choose agent and model", exact: true }).click();
  await page.getByText("saved configuration is unavailable").waitFor();
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: "Chat options: ACP chat", exact: true }).click();
  assert.equal(await page.getByRole("menuitem", { name: "Clear saved agent settings", exact: true }).count(), 0);
  assert.equal(requests.length, 2, "打开菜单不会自动重置远端配置");
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: "Deny", exact: true }).click();
  await page.waitForFunction(() => document.querySelector(".approval-card").classList.contains("resolved") || [...document.querySelectorAll(".approval-card button")].every(button => button.disabled));
  assert.equal(requests[2].body.id, "background-approval");
  assert.equal(requests[2].body.turn_id, "");
  assert.equal(requests[2].body.allow, false);
});

test("真实 ACP/DSH composer 复用模型与权限入口、候选与默认请求合同", {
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
  for (const backend of ["acp:antigravity", "deepseek-harness"]) for (const selected of [[], ["http-extra"]]) {
    const page = await browser.newPage({ locale: "en-US" });
    const requests = [], reads = [], pageErrors = [];
    page.on("pageerror", error => pageErrors.push(error.message));
    page.on("console", message => { if (message.type() === "error") pageErrors.push(message.text()); });
    const capabilities = { config: true, config_catalog: true, library_mcp: true };
    let created = false;
    let agentState = { ...state, capabilities, config_options: [
      { id: "model", name: "Agent model", category: "model", type: "select", current_value: "old-model", options: [{ value: "old-model", name: "Old model" }, { value: "new-model", name: "New model" }] },
      { id: "thought_level", name: "Thinking", category: "thought_level", type: "boolean", current_value: true },
      { id: "mode", name: "Agent mode", category: "permission", type: "select", current_value: "ask", options: [{ value: "ask", name: "Ask" }, { value: "plan", name: "Plan" }] },
    ] };
    let current = { id: "chat", project_id: "project", backend, title: "ACP chat", status: "ready", updated_at: 1, model: "old-model", reasoning_effort: "high", turns: [], transcript: { source: "acp-spool", parts: [] }, agent_state: agentState, can_edit: true, can_delete: true };
    await page.routeWebSocket("**/api/events?*", () => {});
    await page.route("**/api/**", async route => {
      const request = route.request(), path = new URL(request.url()).pathname;
      const body = request.method() === "POST" ? request.postDataJSON() : undefined;
      if (body && path.startsWith("/api/chats")) requests.push({ path, body });
      if (!body) reads.push({ path, params: new URL(request.url()).searchParams.toString() });
      if (path.endsWith("/events")) return route.fulfill({ contentType: "text/event-stream", body: "event: snapshot\ndata: " + JSON.stringify(current) + "\n\n" });
      let result = {};
      if (path === "/api/version") result = { version: "test" };
      else if (path === "/api/me") result = { user: { id: "owner", nickname: "Owner" }, csrf: "fixture" };
      else if (path === "/api/navigation") result = { projects: [{ id: "project", name: "Project", archived: false }], chats: created ? [current] : [], sidebar: {} };
      else if (path === "/api/agents") result = [{ backend: current.backend, enabled: true, installed: true, version: "test", capabilities, catalog: { models: [], defaultModel: "old-model", defaultEffort: "high" } }];
      else if (path === "/api/profiles") result = { revision: 1, people: [] };
      else if (path === "/api/agents/config") result = { source: created ? "confirmed" : "candidate", config_options: agentState.config_options.map(option => created ? option : { ...option, current_value: null }) };
      else if (path === "/api/permissions") result = { backend: current.backend, modes: [], library: { version: 1, mcps: ["http-default", "http-extra"].map(id => ({ id, name: id, kind: "mcp", enabled: true, transport: "http" })), default_mcp_ids: ["http-default"], selected_mcp_ids: current.library_mcp_selection?.ids || ["http-default"] } };
      else if (path === "/api/chats") { created = true; current = { ...current, library_mcp_selection: { ids: body.library_mcp_ids || ["http-default"] } }; result = current; }
      else if (path === "/api/chats/chat/agent/config") {
        agentState = { ...agentState, config_options: agentState.config_options.map(option => ({ ...option, current_value: Object.keys(body.config_options).length
          ? Object.hasOwn(body.config_options, option.id) ? body.config_options[option.id] : option.current_value
          : option.id === "model" ? "old-model" : option.id === "thought_level" ? true : "ask" })) };
        current = { ...current, agent_state: agentState };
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
    await page.getByRole("button", { name: "Choose agent and model", exact: true }).click();
    await page.getByRole("radiogroup", { name: "Agent model", exact: true }).waitFor();
    assert.equal(reads.filter(value => value.path === "/api/agents/config").length, 1, "菜单展开前已预取目录");
    assert.equal(new URLSearchParams(reads.find(value => value.path === "/api/agents/config").params).has("chat_id"), false);
    assert.equal(await page.getByRole("radiogroup", { name: "Agent model", exact: true }).getByRole("radio", { name: backend === "deepseek-harness" ? "Default" : "Agent default", exact: true }).getAttribute("aria-checked"), "true");
    assert.equal(await page.getByRole("radiogroup", { name: "Agent mode", exact: true }).count(), 0);
    assert.equal(await page.locator('.permission-picker').evaluate(element => !!element.closest('.composer-tools')), true);
    const permissionButton = page.getByRole("button", { name: "Permissions: Default", exact: true });
    assert.equal(await permissionButton.locator('svg.lucide-shield-question').count(), 1);
    assert.deepEqual(requests, [], "新建/选择Agent/打开关闭菜单不会POST");
    if (!selected.length) {
      await page.getByRole("radio", { name: "New model", exact: true }).click();
      await page.getByRole("radiogroup", { name: "Thinking", exact: true }).getByRole("radio", { name: "Off", exact: true }).click();
      await permissionButton.click();
      const permissionMenu = page.getByRole("region", { name: "Permissions", exact: true });
      await permissionMenu.waitFor();
      assert.equal(await page.getByRole("region", { name: "Choose agent and model", exact: true }).count(), 0);
      assert.equal(await permissionMenu.getByRole("radiogroup", { name: "Agent model", exact: true }).count(), 0);
      assert.equal(await permissionMenu.locator("h3").count(), 1, "单 mode ID 只保留 Permissions + Agent 标题");
      await permissionMenu.getByRole("radio", { name: "Plan", exact: true }).click();
      assert.deepEqual(requests, [], "两个菜单的候选配置选择只更改同一份本地草稿");
      assert.equal(await page.getByRole("button", { name: "Permissions: Plan", exact: true }).count(), 1);
      await page.waitForFunction(() => !document.querySelector('.permission-popover'));
      assert.equal(await page.getByRole("button", { name: "Permissions: Plan", exact: true }).evaluate(button => button === document.activeElement), true, "本地草稿也关闭并归还焦点");
      await page.getByRole("button", { name: "Choose agent and model", exact: true }).click();
      assert.equal(await page.getByRole("radio", { name: "New model", exact: true }).getAttribute("aria-checked"), "true");
      await page.getByRole("radiogroup", { name: "Agent model", exact: true }).getByRole("radio", { name: backend === "deepseek-harness" ? "Default" : "Agent default", exact: true }).click();
      // DSH 模型默认会刷新目录；等新 schema 恢复摘要后确认权限草稿仍保留。
      await page.getByRole("button", { name: "Permissions: Plan", exact: true }).waitFor();
      assert.equal(await page.getByRole("radiogroup", { name: "Thinking", exact: true }).getByRole("radio", { name: "Off", exact: true }).getAttribute("aria-checked"), "true");
      await page.getByRole("radio", { name: "New model", exact: true }).click();
      if (backend === "deepseek-harness") await page.waitForFunction(() =>
        document.querySelector('[data-config-id="model"] [aria-checked="true"]')?.getAttribute("aria-disabled") === "false");
      await page.keyboard.press("Escape");
      await page.locator("#chat-message").fill("Hello with candidate configuration");
      await Promise.all([page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/messages")), page.locator("#chat-message").press("Enter")]);
      assert.deepEqual(requests.find(value => value.path.endsWith("/messages")).body.config_options, { thought_level: false, mode: "plan", model: "new-model" });
      assert.equal(requests.some(value => /\/agent(?:\/config)?$/.test(value.path)), false, "正常first send无需Prepare或配置POST");
      await page.reload();
      await page.locator("#chat-message").waitFor();
    } else {
      await page.keyboard.press("Escape");
      await page.locator("#chat-message").fill("Hello with default configuration");
      await Promise.all([page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/messages")), page.locator("#chat-message").press("Enter")]);
      assert.equal(Object.hasOwn(requests.find(value => value.path.endsWith("/messages")).body, "config_options"), false);
      await page.reload();
      await page.locator("#chat-message").waitFor();
    }
    await page.waitForFunction(() => document.querySelector('#chat-message')?.disabled === false);
    assert.equal(await page.getByRole("button", { name: "Agent settings", exact: true }).count(), 0);
    assert.equal(await page.getByText("Connection management", { exact: true }).count(), 0);
    await page.getByRole("button", { name: "Chat options: ACP chat", exact: true }).click();
    await page.getByRole("menuitem", { name: /^Prepare agent/ }).click();
    await page.waitForFunction(() => !document.querySelector('[role="menu"]'));
    assert.equal(await page.locator(".application-error").count(), 0);
    assert.equal(await page.locator("#chat-message").isEnabled(), true);
    await page.getByRole("button", { name: "Chat options: ACP chat", exact: true }).click();
    assert.deepEqual(requests.find(value => value.path === "/api/chats").body, { project_id: "project", backend: current.backend, library_mcp_ids: selected });
    assert.equal(await page.getByRole("menuitem", { name: "Clear saved agent settings", exact: true }).count(), 0);
    assert.equal(requests.some(value => value.path.endsWith("/agent/config")), false, "准备和打开菜单不会重置配置");
    await page.keyboard.press("Escape");
    await page.getByRole("button", { name: "Choose agent and model", exact: true }).click();
    await page.getByRole("radio", { name: "New model", exact: true }).click();
    await page.waitForFunction(() => document.querySelector('[data-config-id="model"] [aria-checked="true"]')?.textContent === 'New model');
    if (backend === "deepseek-harness") await page.waitForFunction(() =>
      document.querySelector('[data-config-id="model"] [aria-checked="true"]')?.getAttribute("aria-disabled") === "false");
    await page.keyboard.press("Escape");
    await page.locator("#chat-message").fill("Hello after changing agent model");
    await Promise.all([
      page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/messages")),
      page.locator("#chat-message").press("Enter"),
    ]);
    const message = requests.findLast(value => value.path.endsWith("/messages")).body;
    assert.equal(message.message, "Hello after changing agent model");
    for (const field of ["model", "reasoning_effort", "permission_mode"]) assert.equal(Object.hasOwn(message, field), false, field);
    if (backend === "deepseek-harness") assert.deepEqual(message.config_options, { model: "new-model" }, "DSH 与原生选择流程一致，发送时应用模型草稿");
    else assert.equal(Object.hasOwn(message, "config_options"), false);
    if (!selected.length) for (const partial of [{}, { status: "ready", capabilities: null }]) {
      current = { ...current, agent_state: partial };
      await page.reload();
      await page.locator("#chat-message").waitFor();
      await page.waitForFunction(() => document.querySelector('#chat-message')?.disabled === false);
      assert.equal(await page.locator(".application-error").count(), 0);
      await page.getByRole("button", { name: "Choose agent and model", exact: true }).click();
      await page.getByRole("region", { name: "Choose agent and model", exact: true }).waitFor();
      await page.keyboard.press("Escape");
      assert.equal(await page.getByRole("button", { name: "Agent settings", exact: true }).count(), 0);
      assert.equal(await page.getByText("Connection management", { exact: true }).count(), 0);
    }
    if (!selected.length) for (const canEdit of [true, false]) {
      current = { ...current, local_session: true, native_history: { source_id: "local-source", version: "v1", status: "complete" }, can_control: canEdit, can_edit: canEdit };
      await page.reload();
      // 未导入的 DSH Local 会话始终只读，不能沿用 ACP 的显式编辑标志。
      const readOnly = backend === "deepseek-harness" || !canEdit;
      const label = `ACP chat · Native history${readOnly ? " · Read only" : ""}`;
      const sourceRow = page.getByRole("button", { name: label, exact: true }).first();
      await sourceRow.waitFor();
      assert.equal(await sourceRow.getAttribute("aria-label"), label);
      assert.equal(await sourceRow.locator(".nav-chat-title").getAttribute("title"), null);
      assert.equal(await page.locator(".application-error").count(), 0);
    }
    assert.deepEqual(pageErrors, []);
    await page.close();
  }
});

test("真实 ACP composer 创建后发送失败：接管同指纹草稿、恢复文本/附件，真实目录变化仍失效", {
  timeout: 90_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const server = await createTestViteServer(context, {
    root: fileURLToPath(new URL("..", import.meta.url)), configFile: false, logLevel: "error",
    server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" },
  });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
  context.after(() => browser.close());
  const deferred = () => {
    let resolve;
    const promise = new Promise(done => { resolve = done; });
    return { promise, resolve };
  };
  const stale = "Agent settings changed. Choose settings again or use Agent default.";
  const configOptions = { model: "new-model", thought_level: false, mode: "plan" };
  const capabilities = { config_catalog: true, media: true };
  const options = [
    { id: "model", name: "Agent model", type: "select", current_value: null, options: [{ value: "old-model", name: "Old model" }, { value: "new-model", name: "New model" }] },
    { id: "thought_level", name: "Thinking", type: "boolean", current_value: null },
    { id: "mode", name: "Agent mode", type: "select", current_value: null, options: [{ value: "ask", name: "Ask" }, { value: "plan", name: "Plan" }] },
  ];
  for (const scenario of [
    { name: "文本恢复主编辑器", attachment: false, occupied: false },
    { name: "附件恢复主编辑器", attachment: true, occupied: false },
    { name: "文本失败项恢复", attachment: false, occupied: true },
    { name: "附件失败项恢复", attachment: true, occupied: true },
    { name: "工作区到达但目录指纹改变", attachment: true, occupied: true, changed: true },
    { name: "相同指纹但模型目录缩窄", attachment: true, occupied: true, narrowed: true },
  ]) await context.test(scenario.name, async check => {
    const page = await browser.newPage({ locale: "en-US" });
    const failedMessage = deferred(), chatCatalog = deferred(), workspace = deferred(), workspaceCatalog = deferred(), workspaceRead = deferred();
    check.after(async () => {
      for (const gate of [failedMessage, chatCatalog, workspace, workspaceCatalog]) gate.resolve();
      await page.close();
    });
    const requests = [], catalogReads = [], pageErrors = [];
    page.on("pageerror", error => pageErrors.push(error.message));
    let created = false, workspaceDelivered = false, chatCatalogReads = 0, messageCount = 0;
    const current = { id: "chat", project_id: "project", backend: "acp:antigravity", title: "ACP chat", status: "ready", updated_at: 1, turns: [], transcript: { source: "acp-spool", parts: [] }, can_edit: true, can_delete: true };
    await page.routeWebSocket("**/api/events?*", () => {});
    await page.route("**/api/**", async route => {
      const request = route.request(), url = new URL(request.url()), path = url.pathname;
      let body, files = [];
      if (request.method() === "POST") {
        if (request.headers()["content-type"]?.startsWith("multipart/form-data")) {
          const form = await new Request(request.url(), { method: "POST", headers: request.headers(), body: request.postDataBuffer() }).formData();
          body = {};
          for (const [key, value] of form) {
            if (typeof value === "string") body[key] = key === "config_options" ? JSON.parse(value) : value;
            else files.push({ field: key, name: value.name, type: value.type.split(";")[0], text: await value.text() });
          }
        } else body = request.postDataJSON();
        if (path.startsWith("/api/chats")) requests.push({ path, body, files });
      }
      if (path.endsWith("/events")) return route.fulfill({ contentType: "text/event-stream", body: "event: snapshot\ndata: " + JSON.stringify(current) + "\n\n" });
      let result = {};
      if (path === "/api/version") result = { version: "test" };
      else if (path === "/api/me") result = { user: { id: "owner", nickname: "Owner" }, csrf: "fixture" };
      else if (path === "/api/navigation") result = { projects: [{ id: "project", name: "Project", archived: false }], chats: created ? [current] : [], sidebar: {} };
      else if (path === "/api/agents") result = [{ backend: current.backend, enabled: true, installed: true, version: "test", capabilities, catalog: { models: [] } }];
      else if (path === "/api/profiles") result = { revision: 1, people: [] };
      else if (path === "/api/agents/config") {
        catalogReads.push({ chatID: url.searchParams.get("chat_id"), workspaceDelivered });
        if (workspaceDelivered) workspaceRead.resolve();
        if (url.searchParams.has("chat_id")) await (++chatCatalogReads === 1 ? chatCatalog : workspaceCatalog).promise;
        result = { source: "candidate", scope: scenario.changed && workspaceDelivered ? "changed-catalog-fingerprint" : "same-catalog-fingerprint",
          config_options: scenario.narrowed && workspaceDelivered ? options.map(option => option.id === "model"
            ? { ...option, options: option.options.filter(choice => choice.value !== "new-model") } : option) : options };
      } else if (path === "/api/chats" && body) { created = true; result = current; }
      else if (path === "/api/chats/chat/messages" && body) {
        if (++messageCount === 1) {
          await failedMessage.promise;
          return route.fulfill({ status: 500, contentType: "application/json", body: JSON.stringify({ error: "fixture send failed" }) });
        }
        result = current;
      } else if (path === "/api/chats/chat") result = current;
      else if (path === "/api/chats/chat/workspace") {
        await workspace.promise;
        workspaceDelivered = true;
        result = { path: "/fixture/created-chat", branch: "main", kind: "main", available: true, workspaces: [] };
      } else if (path.endsWith("/files")) result = { path: ".", entries: [] };
      else if (path === "/api/federation/agents" || /\/(?:online|people|federation|remote-agents|commands|kanban-items)$/.test(path)) result = [];
      await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(result) });
    });
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/`);
    const editor = page.locator("#chat-message"), send = page.getByRole("button", { name: "Send message", exact: true });
    const modelPicker = page.getByRole("button", { name: "Choose agent and model", exact: true });
    await modelPicker.click();
    await page.getByRole("radio", { name: "New model", exact: true }).click();
    await page.getByRole("radiogroup", { name: "Thinking", exact: true }).getByRole("radio", { name: "Off", exact: true }).click();
    await page.getByRole("button", { name: "Permissions: Default", exact: true }).click();
    await page.getByRole("region", { name: "Permissions", exact: true }).getByRole("radio", { name: "Plan", exact: true }).click();
    assert.deepEqual(requests, [], "没有 chatID 时选模型/false/权限只改变草稿");
    assert.ok(catalogReads.some(read => read.chatID === null), "候选目录读取不带 chat_id");
    const message = "Retry candidate configuration with " + scenario.name;
    await editor.fill(message);
    if (scenario.attachment) {
      await page.locator('input[type="file"][aria-label="Add files or images"]').setInputFiles({ name: "retry.txt", mimeType: "text/plain", buffer: Buffer.from("attachment survives failed first send") });
      await page.locator(".composer-attachments").getByText("retry.txt", { exact: true }).waitFor();
    }
    const firstMessage = page.waitForRequest(request => new URL(request.url()).pathname === "/api/chats/chat/messages" && request.method() === "POST");
    const firstCatalog = page.waitForRequest(request => new URL(request.url()).pathname === "/api/agents/config" && new URL(request.url()).searchParams.get("chat_id") === "chat");
    const workspaceRequest = page.waitForRequest(request => new URL(request.url()).pathname === "/api/chats/chat/workspace");
    await send.click();
    await Promise.all([firstMessage, firstCatalog, workspaceRequest]);
    if (scenario.occupied) await editor.fill("Newer input must not be overwritten");
    const failedResponse = page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/messages") && response.status() === 500);
    failedMessage.resolve();
    await failedResponse;
    await page.getByText("fixture send failed", { exact: true }).waitFor();
    if (scenario.occupied) {
      assert.equal(await editor.inputValue(), "Newer input must not be overwritten");
      const edit = page.getByRole("button", { name: "Edit message", exact: true });
      assert.equal(await edit.isDisabled(), true, "失败项不能覆盖已占用的主编辑器");
      await editor.fill("");
      await edit.click();
      assert.equal(await edit.count(), 0, "恢复失败项后只保留主编辑器草稿");
    }
    await page.waitForFunction(message => document.querySelector("#chat-message")?.value === message, message);
    assert.equal(await page.locator(".composer-attachments").getByText("retry.txt", { exact: true }).count(), scenario.attachment ? 1 : 0);
    assert.equal(await send.isDisabled(), true, "新聊天目录未到达，恢复的配置草稿暂禁发送");
    await modelPicker.click();
    assert.equal(await page.getByText(stale, { exact: false }).count(), 0, "等待目录确认不是 stale");
    await page.keyboard.press("Escape");
    await editor.press("Enter");
    assert.equal(messageCount, 1, "Enter 也不能绕过接管目录 pending");
    const assertChoices = async () => {
      await modelPicker.click();
      const models = page.getByRole("radiogroup", { name: "Agent model", exact: true });
      await models.getByRole("radio", { name: "New model", exact: true }).waitFor();
      assert.equal(await models.getByRole("radio", { name: "New model", exact: true }).getAttribute("aria-checked"), "true");
      assert.equal(await page.getByRole("radiogroup", { name: "Thinking", exact: true }).getByRole("radio", { name: "Off", exact: true }).getAttribute("aria-checked"), "true");
      assert.equal(await page.getByText(stale, { exact: false }).count(), 0);
      await page.keyboard.press("Escape");
      await page.getByRole("button", { name: "Permissions: Plan", exact: true }).click();
      assert.equal(await page.getByRole("region", { name: "Permissions", exact: true }).getByRole("radio", { name: "Plan", exact: true }).getAttribute("aria-checked"), "true");
      await page.keyboard.press("Escape");
      await page.waitForFunction(() => document.querySelector(".composer .send")?.disabled === false);
    };
    const catalogResponse = page.waitForResponse(response => new URL(response.url()).pathname === "/api/agents/config" && new URL(response.url()).searchParams.get("chat_id") === "chat");
    chatCatalog.resolve();
    await catalogResponse;
    await assertChoices();
    // 工作区路径晚于首次新 chat 目录到达，再次改变客户端 executionScope。
    workspace.resolve();
    await workspaceRead.promise;
    assert.equal(catalogReads.at(-1).workspaceDelivered, true, "workspace.path 到达实际触发目录 scope 重读");
    assert.equal(await send.isDisabled(), true);
    await modelPicker.click();
    assert.equal(await page.getByText(stale, { exact: false }).count(), 0, "执行 scope 补全等待目录时也不误报 stale");
    await page.keyboard.press("Escape");
    const nextCatalogResponse = page.waitForResponse(response => new URL(response.url()).pathname === "/api/agents/config" && new URL(response.url()).searchParams.get("chat_id") === "chat");
    workspaceCatalog.resolve();
    await nextCatalogResponse;
    if (scenario.changed || scenario.narrowed) {
      await modelPicker.click();
      assert.equal(await page.getByText(stale, { exact: false }).count(), 0, "模型菜单不重复显示草稿恢复提示");
      if (scenario.changed) {
        assert.equal(await page.locator('.model-popover').getByRole('button', { name: 'Agent default', exact: true }).count(), 0, "有真实模型列表时不增加恢复按钮");
        assert.equal(await page.getByRole("radio", { name: "New model", exact: true }).getAttribute("aria-checked"), "false", "真正的新目录不能借接管标记重用旧选择");
      } else {
        assert.equal(await page.getByRole("radio", { name: "New model", exact: true }).count(), 0);
        assert.equal(await page.getByRole("alert").filter({ hasText: "Unknown: new-model" }).count(), 0, "失效本地模型已经自动清理");
      }
      await page.keyboard.press("Escape");
      await page.waitForFunction(() => document.querySelector('.composer .send')?.disabled === false);
      await Promise.all([
        page.waitForResponse(response => new URL(response.url()).pathname.endsWith('/messages') && response.status() === 200),
        editor.press('Enter'),
      ]);
      assert.equal(messageCount, 2, "自动回退后直接复用原聊天重发");
      assert.equal(await editor.inputValue(), '');
      assert.equal(await page.getByText(stale, { exact: false }).count(), 0);
    } else {
      await assertChoices();
      await Promise.all([
        page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/messages") && response.status() === 200),
        send.click(),
      ]);
      assert.equal(await editor.inputValue(), "");
      assert.equal(await page.getByRole("button", { name: "Edit message", exact: true }).count(), 0);
      assert.equal(await page.getByText(stale, { exact: false }).count(), 0);
    }
    assert.deepEqual(requests.filter(value => value.path === "/api/chats").map(value => value.body), [{ project_id: "project", backend: current.backend }], "恢复/重试均复用已创建的 chat");
    const messages = requests.filter(value => value.path.endsWith("/messages"));
    assert.equal(messages.length, 2);
    for (const [index, request] of messages.entries()) {
      const expectedConfig = index === 0 || !scenario.changed && !scenario.narrowed ? configOptions
        : scenario.changed ? undefined : { thought_level: false, mode: 'plan' };
      assert.deepEqual(request.body, { message, backend: current.backend, ...(expectedConfig ? { config_options: expectedConfig } : {}) }, "重发只带有效覆盖，不泄露本地 adoption/scope");
      assert.deepEqual(request.files, scenario.attachment ? [{ field: "files", name: "retry.txt", type: "text/plain", text: "attachment survives failed first send" }] : []);
    }
    assert.deepEqual(pageErrors, []);
  });
});

test("真实 ACP composer 仅协商相应 MCP transport 与宿主 Skills，旧 server 不读取新目录", {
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
  const hostSkill = { name: "library:checks", displayName: "Project checks", kind: "skill", scope: "library", pluginId: "checks", description: "Check the project" };
  for (const capabilities of [undefined, { mcp: true }, { library_stdio: true }, { library_sse: true }, { library_mcp: true }, { library_skills: true }]) {
    const page = await browser.newPage({ locale: "en-US" });
    const reads = [], errors = [];
    page.on("pageerror", error => errors.push(error.message));
    await page.route("**/api/**", async route => {
      const path = new URL(route.request().url()).pathname;
      reads.push(path);
      let result = {};
      if (path === "/api/version") result = { version: "test" };
      else if (path === "/api/me") result = { user: { id: "owner", nickname: "Owner" }, csrf: "fixture" };
      else if (path === "/api/navigation") result = { projects: [{ id: "project", name: "Project", archived: false }], chats: [], sidebar: {} };
      else if (path === "/api/agents") result = [{ backend: "acp:test", enabled: true, installed: true, capabilities, catalog: { models: [], commands: [{ ...hostSkill, name: "native", scope: "user" }], defaultModel: "stale-model", defaultEffort: "high" } }];
      else if (path === "/api/profiles") result = { revision: 1, people: [] };
      else if (path === "/api/permissions") result = { backend: "acp:test", modes: [], commands: [hostSkill, { ...hostSkill, name: "native", scope: "user" }], library: { version: 1, mcps: ["http", "stdio", "sse", "missing"].map(transport => ({ id: transport, name: transport + " tools", kind: "mcp", enabled: true, ...(transport === "missing" ? {} : { transport }) })), default_mcp_ids: [], selected_mcp_ids: [] } };
      else if (path.endsWith("/files")) result = { path: ".", entries: [] };
      else if (path === "/api/federation/agents" || /\/(?:online|people|federation|remote-agents|commands|kanban-items)$/.test(path)) result = [];
      await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(result) });
    });
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/`);
    await page.locator("#chat-message").fill("/");
    await page.locator('[data-command="wiki"]').waitFor();
    const negotiated = !!(capabilities?.library_stdio || capabilities?.library_mcp || capabilities?.library_sse || capabilities?.library_skills);
    if (negotiated) await page.waitForFunction(() => !!document.querySelector('[data-command="mcps"], [data-command="library:checks"]'));
    assert.equal(reads.includes("/api/permissions"), negotiated);
    assert.equal(await page.locator('[data-command="native"]').count(), 0);
    assert.equal(await page.locator('[data-command="library:checks"]').count(), capabilities?.library_skills ? 1 : 0);
    if (capabilities?.library_skills) assert.equal(await page.locator('[data-command="library:checks"] .slash-command-content small').innerText(), hostSkill.description);
    assert.doesNotMatch(await page.locator("body").innerText(), /Third-party MCP tools use their own permissions|Spool Skill via MCP/);
    const transport = capabilities?.library_stdio ? "stdio" : capabilities?.library_sse ? "sse" : capabilities?.library_mcp ? "http" : undefined;
    assert.equal(await page.locator('[data-command="mcps"]').count(), transport ? 1 : 0);
    if (transport) {
      await page.locator('[data-command="mcps"]').click();
      for (const option of ["http", "stdio", "sse", "missing"]) assert.equal(await page.locator(`[data-command="library-mcp:${option}"]`).isEnabled(), option === transport);
      assert.match(await page.locator('[data-command="library-mcp:missing"]').innerText(), /Unavailable/);
    }
    assert.deepEqual(errors, []);
    await page.close();
  }
});

test("配置只读预取：两分区草稿、false、scope、保存保持与原生权限确认", {
  timeout: 40_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const id = "virtual:agent-config-catalog";
  const confirmed = { ...state, connected: false, config_options: [
    ...state.config_options.map(option => option.id === "thinking" ? { ...option, current_value: true } : option),
    { id: "mode", name: "Agent mode", type: "select", current_value: "ask", options: [{ value: "ask", name: "Ask" }, { value: "plan", name: "Plan" }] },
  ] };
  const options = confirmed.config_options.filter(option => option.type !== "future").map(option => ({ ...option, current_value: null }));
  const fixture = `
    import "/src/style.css";
    import { createElement as h, useState } from "react";
    import { createRoot } from "react-dom/client";
    import { useAgentConfig } from "/src/use-agent-config.ts";
    import { optionalAgentConfigOptions } from "/src/agent-config.ts";
    import { ChatTitleMenu } from "/src/chat-title-menu.tsx";
    import { ChatComposerControls, ComposerModelPicker } from "/src/chat-composer.tsx";
    import { PermissionPicker } from "/src/permission-picker.tsx";
    window.nativeChoices = [];
    const t = (key, vars) => vars ? key.replace("{value}", vars.value) : key;
    function App() {
      const [mode, setMode] = useState("candidate"), [selection, setSelection] = useState(), [actual, setActual] = useState(), [open, setOpen] = useState(false), [permissionOpen, setPermissionOpen] = useState(false);
      const [native, setNative] = useState(""), [nativeMode, setNativeMode] = useState("ask");
      window.setMode = mode => { setMode(mode); setOpen(false); setPermissionOpen(false); setActual(mode === "confirmed" ? ${JSON.stringify(confirmed)} : undefined); };
      window.connect = () => setActual(value => ({ ...value, connected: true }));
      window.disconnect = () => setActual(value => ({ ...value, connected: false }));
      window.setNative = backend => { setNative(backend); setOpen(false); setPermissionOpen(false); setNativeMode(backend === "claude" ? "acceptEdits" : "ask"); };
      const agent = { backend: "acp:antigravity", version: "v1", enabled: true, installed: true, capabilities: mode === "legacy" ? {} : { config_catalog: true }, catalog: { models: [{ model: "stale", displayName: "Stale model" }], defaultModel: "stale" } };
      const config = useAgentConfig({ scope: "account/server", projectID: mode, chatID: actual ? "chat" : "", backend: agent.backend, enabled: !native, agent, state: actual, selection, onDraft: setSelection, onState: setActual });
      const value = { mode: native ? nativeMode : "fullAccess", ready: true, loading: false, failed: false, saving: false, saveError: "", retry: () => {}, catalog: { modes: ["ask", "auto", "acceptEdits", "plan", "fullAccess", "bypassPermissions"].map(id => ({ id, available: true })) }, choose: async id => { window.nativeChoices.push({ backend: native || agent.backend, mode: id }); setNativeMode(id); return true; } };
      return h("div", { style: { padding: "16px", paddingTop: "400px" } },
        h("output", { "data-testid": "config-source" }, config.source),
        h("output", { "data-testid": "draft-payload" }, JSON.stringify(optionalAgentConfigOptions(agent.backend, selection))),
        h("output", { "data-testid": "confirmed" }, JSON.stringify(actual?.config_options)),
        actual && !native && h(ChatTitleMenu, { title: "ACP chat", pinned: false, onTogglePin: () => {}, canRename: false, canArchive: false, canDelete: false, t, onClearAgentSettings: () => config.change({}), onRename: async () => {}, onArchive: async () => {}, onDelete: async () => {}, onError: () => {} }),
        h(ChatComposerControls, {
          tools: h(PermissionPicker, { backend: native || agent.backend, value, disabled: config.saving, open: permissionOpen, onOpen: open => { setPermissionOpen(open); if (open) setOpen(false); }, agentConfig: native ? undefined : config, onConfigError: () => {}, t }),
          actions: !native && h(ComposerModelPicker, { open, onOpen: open => { setOpen(open); if (open) setPermissionOpen(false); }, disabled: config.saving, agents: [agent], selection: { backend: agent.backend, model: "", effort: "" }, agentConfig: config, onConfigError: () => {}, t, onChange: () => {} }),
        }));
    }
    createRoot(document.getElementById("root")).render(h(App));`;
  const server = await createTestViteServer(context, {
    root: fileURLToPath(new URL("..", import.meta.url)), configFile: false, logLevel: "error", appType: "custom",
    server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" },
    plugins: [{ name: id, resolveId(source) { if (source === id) return "\0" + id; }, load(source) { if (source === "\0" + id) return fixture; },
      configureServer(server) { server.middlewares.use((request, response, next) => { if (request.url !== "/agent-config") return next(); response.setHeader("Content-Type", "text/html"); response.end('<div id="root"></div><script type="module" src="/@id/' + id + '"></script>'); }); } }],
  });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true }); context.after(() => browser.close());
  const page = await browser.newPage({ locale: "en-US", viewport: { width: 360, height: 850 } });
  const requests = [], reads = [], errors = [];
  let failSave = true, releaseSlow, savedState = confirmed;
  page.on("pageerror", error => errors.push(error.message));
  await page.route("**/api/**", async route => {
    const request = route.request(), url = new URL(request.url());
    if (request.method() === "POST") {
      const body = request.postDataJSON();
      requests.push({ path: url.pathname, body });
      if (!failSave) savedState = { ...savedState, connected: true, config_options: savedState.config_options.map(option => ({ ...option, current_value: Object.keys(body.config_options).length
        ? Object.hasOwn(body.config_options, option.id) ? body.config_options[option.id] : option.current_value
        : confirmed.config_options.find(initial => initial.id === option.id).current_value })) };
      await route.fulfill({ status: failSave ? 409 : 200, contentType: "application/json", body: JSON.stringify(failSave ? { error: "configuration rejected" } : savedState) });
      return;
    }
    const project = url.searchParams.get("project_id"); reads.push(project);
    if (project === "slow") await new Promise(resolve => { releaseSlow = resolve; });
    const result = project === "cold" ? { source: "unavailable", config_options: [] } : project === "confirmed" ? { source: "confirmed", config_options: confirmed.config_options } : { source: "candidate", config_options: options };
    await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(result) }).catch(() => {});
  });
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/agent-config`);
  await page.waitForFunction(() => document.querySelector('[data-testid="config-source"]').textContent === "candidate");
  assert.deepEqual(reads, ["candidate"], "打开草稿就预取，不等待菜单");
  await page.getByRole("button", { name: "Choose agent and model", exact: true }).click();
  assert.equal(await page.getByText("Stale model", { exact: true }).count(), 0);
  const thinking = page.getByRole("radiogroup", { name: "Thinking", exact: true });
  await thinking.getByRole("radio", { name: "Off", exact: true }).focus();
  await page.keyboard.press("Home");
  assert.equal(await page.evaluate(() => document.activeElement.textContent), "Agent default");
  await thinking.getByRole("radio", { name: "Off", exact: true }).click();
  await page.waitForFunction(() => document.querySelector('[data-testid="draft-payload"]').textContent === '{"config_options":{"thinking":false}}');
  assert.equal(await thinking.getByRole("radio", { name: "Off", exact: true }).getAttribute("aria-checked"), "true");
  assert.deepEqual(requests, []);
  const bounds = await page.getByRole("region", { name: "Choose agent and model", exact: true }).boundingBox();
  assert.ok(bounds.x >= 0 && bounds.x + bounds.width <= 360);
  await page.keyboard.press("Escape");
  assert.equal(await page.getByRole("button", { name: "Choose agent and model", exact: true }).evaluate(button => button === document.activeElement), true);
  await page.getByRole("button", { name: "Permissions: Default", exact: true }).click();
  await page.getByRole("radio", { name: "Plan", exact: true }).click();
  assert.equal(await page.getByRole("button", { name: "Permissions: Plan", exact: true }).count(), 1);
  assert.deepEqual(JSON.parse(await page.getByTestId("draft-payload").textContent()), { config_options: { thinking: false, mode: "plan" } });
  assert.equal(await page.getByText("Configuration not discovered yet", { exact: true }).count(), 0, "mode-only 权限分区不显示冷目录提示");
  assert.deepEqual(requests, []);
  await page.getByRole("button", { name: "Permissions: Plan", exact: true }).click();
  const candidatePermission = page.getByRole("region", { name: "Permissions", exact: true });
  assert.equal(await candidatePermission.getByRole("radio", { name: "Default", exact: true }).count(), 0, "Ask/Plan 目录没有虚构 Default choice");
  assert.equal(await candidatePermission.getByRole("button", { name: "Clear selection", exact: true }).count(), 0);
  await candidatePermission.getByRole("radio", { name: "Ask", exact: true }).click();
  await page.waitForFunction(() => !document.querySelector('.permission-popover'));
  assert.deepEqual(JSON.parse(await page.getByTestId("draft-payload").textContent()), { config_options: { thinking: false, mode: 'ask' } });
  assert.equal(await page.getByRole("button", { name: "Permissions: Ask", exact: true }).evaluate(button => button === document.activeElement), true);
  await page.getByRole("button", { name: "Permissions: Ask", exact: true }).click();
  assert.equal(await candidatePermission.getByRole("button", { name: "Clear selection", exact: true }).count(), 0);
  await candidatePermission.getByRole("radio", { name: "Plan", exact: true }).click();
  assert.deepEqual(requests, [], "本地撤回不产生配置 API");
  await page.evaluate(() => window.setMode("cold"));
  await page.waitForFunction(() => document.querySelector('[data-testid="config-source"]').textContent === "unavailable");
  await page.getByRole("button", { name: "Choose agent and model", exact: true }).click();
  assert.equal(await page.getByText("Agent settings changed. Choose settings again or use Agent default.", { exact: false }).count(), 0);
  const recovery = page.getByRole("region", { name: "Choose agent and model", exact: true }).getByRole("button", { name: "Agent default", exact: true });
  assert.equal(await recovery.count(), 1);
  await recovery.click();
  await page.waitForFunction(() => document.querySelector('[data-testid="draft-payload"]').textContent === '{}');
  await page.getByText("Configuration not discovered yet", { exact: true }).waitFor();
  await page.getByRole("button", { name: "Permissions: Default", exact: true }).click();
  assert.equal(await page.getByRole("region", { name: "Permissions", exact: true }).getByRole("button", { name: "Clear selection", exact: true }).count(), 0);
  await page.getByRole("region", { name: "Permissions", exact: true }).getByText("Configuration not discovered yet", { exact: true }).waitFor();
  await page.evaluate(() => window.setMode("legacy"));
  await page.getByRole("button", { name: "Choose agent and model", exact: true }).click();
  await page.getByText("Configuration not discovered yet", { exact: true }).waitFor();
  assert.equal(reads.includes("legacy"), false);
  const slowRequest = page.waitForRequest(request => new URL(request.url()).searchParams.get("project_id") === "slow");
  await page.evaluate(() => window.setMode("slow"));
  await slowRequest;
  await page.evaluate(() => window.setMode("cold"));
  releaseSlow?.();
  await page.waitForFunction(() => document.querySelector('[data-testid="config-source"]').textContent === "unavailable");
  await page.evaluate(() => window.setMode("confirmed"));
  await page.waitForFunction(() => document.querySelector('[data-testid="config-source"]').textContent === "confirmed");
  await page.getByRole("button", { name: "Choose agent and model", exact: true }).click();
  await page.getByRole("radiogroup", { name: "Thinking", exact: true }).getByRole("radio", { name: "Off", exact: true }).click();
  assert.equal(await page.locator('[data-config-id="thinking"][title]').getAttribute('title'), 'Confirmed: On');
  assert.equal(await page.getByText("Settings draft", { exact: false }).count(), 0);
  assert.equal(await page.getByRole("radiogroup", { name: "Thinking", exact: true }).getByRole("radio", { name: "Off", exact: true }).getAttribute("aria-checked"), "true");
  assert.deepEqual(requests, [], "disconnected修改只draft，确认值保持true");
  assert.equal(JSON.parse(await page.getByTestId("confirmed").textContent()).find(option => option.id === "thinking").current_value, true);
  await page.getByRole("button", { name: "Permissions: Ask", exact: true }).click();
  await page.getByRole("radio", { name: "Plan", exact: true }).click();
  await page.waitForFunction(() => !document.querySelector('.permission-popover'));
  await page.getByRole("button", { name: "Permissions: Plan", exact: true }).click();
  assert.equal(await page.locator('[data-config-id="mode"]').getAttribute('title'), 'Confirmed: Ask');
  await page.getByRole("button", { name: "Choose agent and model", exact: true }).click();
  assert.equal(await page.getByRole("radiogroup", { name: "Thinking", exact: true }).getByRole("radio", { name: "Clear selection", exact: true }).count(), 0);
  await page.getByRole("radiogroup", { name: "Thinking", exact: true }).getByRole("radio", { name: "On", exact: true }).click();
  assert.deepEqual(JSON.parse(await page.getByTestId("draft-payload").textContent()), { config_options: { mode: "plan" } }, "离线选择确认基线仅撤销thinking覆盖，保留权限草稿");
  await page.evaluate(() => window.connect());
  await page.getByRole("radiogroup", { name: "Thinking", exact: true }).getByRole("radio", { name: "Off", exact: true }).click();
  await page.getByText("configuration rejected", { exact: false }).waitFor();
  assert.equal(await page.getByRole("radiogroup", { name: "Thinking", exact: true }).getByRole("radio", { name: "On", exact: true }).getAttribute("aria-checked"), "true");
  assert.deepEqual(JSON.parse(await page.getByTestId("draft-payload").textContent()), { config_options: { mode: "plan" } }, "失败保留本地草稿和原确认值");
  failSave = false;
  await page.getByRole("radiogroup", { name: "Thinking", exact: true }).getByRole("radio", { name: "Off", exact: true }).click();
  await page.waitForFunction(() => JSON.parse(document.querySelector('[data-testid="confirmed"]').textContent).find(option => option.id === "thinking").current_value === false);
  assert.deepEqual(JSON.parse(await page.getByTestId("draft-payload").textContent()), { config_options: { mode: "plan" } }, "模型保存成功仅清理已提交 ID");
  await page.evaluate(() => window.disconnect());
  await page.getByRole("radiogroup", { name: "Thinking", exact: true }).getByRole("radio", { name: "On", exact: true }).click();
  await page.getByRole("button", { name: "Permissions: Plan", exact: true }).click();
  await page.evaluate(() => window.connect());
  await page.getByRole("radio", { name: "Plan", exact: true }).click();
  await page.waitForFunction(() => JSON.parse(document.querySelector('[data-testid="confirmed"]').textContent).find(option => option.id === "mode").current_value === "plan");
  assert.deepEqual(JSON.parse(await page.getByTestId("draft-payload").textContent()), { config_options: { thinking: true } }, "权限保存成功保留模型分区草稿");
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: "Chat options: ACP chat", exact: true }).click();
  assert.equal(await page.getByRole("menuitem", { name: "Clear saved agent settings", exact: true }).count(), 0);
  assert.deepEqual(JSON.parse(await page.getByTestId('draft-payload').textContent()), { config_options: { thinking: true } });
  assert.deepEqual(requests.map(request => request.body), [{ config_options: { thinking: false } }, { config_options: { thinking: false } }, { config_options: { mode: "plan" } }]);
  await page.keyboard.press('Escape');
  assert.equal(await page.evaluate(() => window.nativeChoices.length), 0, "ACP 选项不进入 native choose 路径");
  for (const backend of ["codex", "claude"]) {
    await page.evaluate(backend => window.setNative(backend), backend);
    const initialLabel = backend === "codex" ? "Ask for approval" : "Accept edits";
    await page.getByRole("button", { name: "Permissions: " + initialLabel, exact: true }).click();
    const unrestricted = backend === "codex" ? "Full access" : "Bypass permissions";
    const confirmation = backend === "codex" ? "Enable full access" : "Enable bypass";
    const menu = page.getByRole("region", { name: "Permissions", exact: true });
    assert.equal(await menu.getByRole("button", { name: /^Approve for me/ }).count(), backend === "codex" ? 1 : 0);
    assert.equal(await menu.getByRole("group", { name: "Execution mode", exact: true }).count(), 0);
    const before = await page.evaluate(() => window.nativeChoices.length);
    await menu.getByRole("button", { name: new RegExp("^" + unrestricted) }).click();
    await menu.getByRole("alert").waitFor();
    assert.equal(await page.evaluate(() => window.nativeChoices.length), before, "原生危险模式保持显式确认");
    await menu.getByRole("button", { name: confirmation, exact: true }).click();
    assert.equal(await page.getByRole("region", { name: "Permissions", exact: true }).count(), 0);
    assert.equal(await page.getByRole("button", { name: "Permissions: " + unrestricted, exact: true }).locator("svg.lucide-shield-check").count(), 1);
    assert.deepEqual(await page.evaluate(() => window.nativeChoices.at(-1)), { backend, mode: backend === "codex" ? "fullAccess" : "bypassPermissions" });
  }
  assert.deepEqual(errors, []);
});

test("确认基线可选择且只撤销本ID：custom、空模型、thinking fallback与离线已列值", {
  timeout: 30_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const id = "virtual:acp-confirmed-baseline";
  const fixture = `
    import {createElement as h,useState} from "react";
    import {createRoot} from "react-dom/client";
    import {useAgentConfig} from "/src/use-agent-config.ts";
    import {optionalAgentConfigOptions} from "/src/agent-config.ts";
    import {AgentModelMenu} from "/src/agent-model-menu.tsx";
    import {AgentConfigOptions} from "/src/agent-config-controls.tsx";
    const agent={backend:"acp:antigravity",enabled:true,installed:true,capabilities:{config_catalog:true},catalog:{models:[]}};
    const request=async(path,body)=>{if(body!==undefined){window.writes.push(body);throw new Error("Unexpected POST");}return {source:"unavailable",config_options:[]};};
    window.writes=[];
    function App(){
      const [kind,setKind]=useState("custom"),[draft,setDraft]=useState({backend:agent.backend,values:{model:"beta",thought_level:"high",guard:false}});
      const options=[...(kind==="none"?[]:[{id:"model",name:"Agent model",type:"select",current_value:kind==="listed"?"alpha":"custom-model",options:kind==="empty"?[]:[{value:"alpha",name:"Alpha"},{value:"beta",name:"Beta"}]}]),
        ...(kind==="none"?[]:[{id:"thought_level",name:"Thinking",type:"select",current_value:kind==="listed"?"low":"custom-thinking",options:[{value:"low",name:"Low"},{value:"high",name:"High"}]}]),
        {id:"guard",name:"Guard",category:"permission",type:"boolean",current_value:true}];
      const state={status:"error",connected:false,capabilities:{config:true},config_options:options};
      const hook=useAgentConfig({scope:"account",projectID:"project",chatID:"chat",backend:agent.backend,enabled:true,agent,state,selection:draft,onDraft:setDraft,onState:()=>{},request});
      const config={...hook,editable:false};
      window.actions={setKind,draft:()=>setDraft({backend:agent.backend,values:{model:"beta",thought_level:"high",guard:false}})};
      const t=(key,vars)=>vars?key.replace("{value}",vars.value):key;
      return h("div",null,h("output",{id:"payload"},JSON.stringify(optionalAgentConfigOptions(agent.backend,draft))),
        h(AgentModelMenu,{agents:[agent],selection:{backend:agent.backend,model:"",effort:""},agentConfig:config,t,onChange:()=>{},onConfigError:error=>{throw error;}}),
        h(AgentConfigOptions,{config,options:options.filter(option=>option.id==="guard"),backend:agent.backend,t,onError:error=>{throw error;}}));
    }
    createRoot(document.getElementById("root")).render(h(App));`;
  const server = await createTestViteServer(context, {
    root: fileURLToPath(new URL("..", import.meta.url)), configFile: false, logLevel: "error", appType: "custom",
    server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" },
    plugins: [{ name: id, resolveId(source) { if (source === id) return "\0" + id; }, load(source) { if (source === "\0" + id) return fixture; },
      configureServer(server) { server.middlewares.use((request, response, next) => { if (request.url !== "/baseline") return next(); response.setHeader("Content-Type", "text/html"); response.end('<div id="root"></div><script type="module" src="/@id/' + id + '"></script>'); }); } }],
  });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true }); context.after(() => browser.close());
  const page = await browser.newPage({ locale: "en-US" }); page.setDefaultTimeout(5_000);
  const errors = []; page.on("pageerror", error => errors.push(error.message));
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/baseline`);
  const payload = () => page.locator("#payload").evaluate(node => JSON.parse(node.textContent));
  for (const kind of ["custom", "empty"]) {
    await page.evaluate(kind => { window.actions.setKind(kind); window.actions.draft(); }, kind);
    const models = page.getByRole("radiogroup", { name: "Agent model", exact: true });
    await models.getByRole("radio", { name: "Confirmed: custom-model", exact: true }).click();
    assert.deepEqual((await payload()).config_options, { thought_level: "high", guard: false });
    assert.equal(await models.getByRole("radio", { name: "Confirmed: custom-model", exact: true }).getAttribute("aria-checked"), "true");
    assert.equal(await page.getByRole("button", { name: "Agent default", exact: true }).count(), 0, "空choices模型也显示真实确认基线");
    await page.getByRole("radiogroup", { name: "Thinking", exact: true }).getByRole("radio", { name: "Confirmed: custom-thinking", exact: true }).click();
    assert.deepEqual((await payload()).config_options, { guard: false });
    await page.getByRole("radiogroup", { name: "Guard", exact: true }).getByRole("radio", { name: "On", exact: true }).click();
    assert.deepEqual(await payload(), {});
  }
  await page.evaluate(() => { window.actions.setKind("listed"); window.actions.draft(); });
  await page.getByRole("radiogroup", { name: "Agent model", exact: true }).getByRole("radio", { name: "Alpha", exact: true }).click();
  assert.deepEqual((await payload()).config_options, { thought_level: "high", guard: false }, "离线已列baseline仅撤同ID");
  await page.getByRole("radiogroup", { name: "Thinking", exact: true }).getByRole("radio", { name: "Low", exact: true }).click();
  assert.deepEqual((await payload()).config_options, { guard: false }, "离线不可编辑的thinking仍能通过确认基线撤销同ID");
  await page.evaluate(() => { window.actions.setKind("none"); window.actions.draft(); });
  await page.getByRole("button", { name: "Agent default", exact: true }).click();
  assert.deepEqual((await payload()).config_options, { guard: false }, "正常Agent default兑现模型分区默认，不清权限");
  assert.deepEqual(await page.evaluate(() => window.writes), []);
  assert.equal(await page.getByRole("button", { name: "Clear selection", exact: true }).count(), 0);
  assert.deepEqual(errors, []);
});

const t = (key, vars) => vars ? key.replace("{value}", vars.value) : key;
const state = { status: "ready", connected: true, capabilities: { config: true }, config_options: [
  { id: "model", name: "Agent model", category: "model", type: "select", current_value: "provider/model", options: [{ value: "provider/model", name: "Model", group: "Provider", description: "Provider model" }] },
  { id: "thinking", name: "Thinking", category: "thought_level", type: "boolean", current_value: false },
  { id: "future", name: "Future option", type: "future", current_value: "opaque" },
] };

test("DSH 保留独立身份并复用动态模型权限；缺省能力、转换和原生配置关闭", async context => {
  const previous = Object.getOwnPropertyDescriptor(globalThis, "navigator");
  Object.defineProperty(globalThis, "navigator", { configurable: true, value: { languages: ["en"] } });
  context.after(() => { if (previous) Object.defineProperty(globalThis, "navigator", previous); else delete globalThis.navigator; });
  const { PermissionPicker } = await import("../src/permission-picker.tsx");
  const backend = "deepseek-harness";
  const agent = { backend, enabled: true, installed: true, catalog: { defaultModel: "stale", defaultEffort: "high", models: [{ model: "stale", displayName: "Legacy model", supportedReasoningEfforts: [{ reasoningEffort: "high" }] }] } };
  assert.equal(agentName(backend), "DeepSeek Harness");
  assert.equal(isACP(backend), false);
  assert.equal(nativeAgent(backend), false);
  assert.equal(supportsAgentConfig(backend), true);
  assert.equal(availableAgent(agent), true);
  for (const capability of ["config", "config_catalog", "resume", "rename", "delete", "mcp", "media", "steering", "fork", "fork_from_reply", "history_bind", "library_mcp", "library_stdio", "library_sse", "library_skills"])
    assert.equal(agentControl(backend, undefined, capability, agent), false, capability);
  assert.equal(libraryMCPAvailable(backend), false);
  for (const next of ["codex", "claude", "acp:antigravity"]) {
    assert.equal(compatibleChatBackend(backend, next), false);
    assert.equal(compatibleChatBackend(next, backend), false);
  }
  assert.equal(compatibleChatBackend(undefined, backend), true);
  assert.equal(compatibleChatBackend(backend, backend), true);
  assert.deepEqual(chooseModel(agent, "stale"), { backend, model: "", effort: "" });
  assert.deepEqual(chatSelection([agent], { backend, model: "stale", reasoning_effort: "high" }), { backend, model: "", effort: "" });
  assert.deepEqual(effortChoices(backend, agent.catalog.models[0]), []);
  assert.deepEqual(nativeMessageOptions(backend, "stale", "high", "bypassPermissions"), {});
  assert.deepEqual(optionalAgentConfigOptions(backend), {});
  assert.deepEqual(optionalAgentConfigOptions(backend, { backend, values: {} }), {});
  assert.deepEqual(optionalAgentConfigOptions(backend, { backend, values: { preset: "workspace-write", thinking: false } }), { config_options: { preset: "workspace-write", thinking: false } });
  assert.deepEqual(optionalLibraryMCPIDs({ ids: ["old-resource"] }, backend), {});
  assert.equal(canDeleteChat({ backend, user_id: "owner", can_edit: true }, "owner"), false);
  assert.equal(turnForkMode({ backend, turns: [] }, { id: "turn", status: "completed", fork_mode: "reply", native_turn_id: "native" }), undefined);
  const options = [state.config_options[0], { id: "reasoning", name: "Reasoning", category: "thought_level", type: "select", current_value: "balanced", options: [{ value: "balanced", name: "Balanced" }, { value: "deliberate", name: "Deliberate" }] },
    { id: "preset", name: "Native preset", category: "permission", type: "select", current_value: "workspace-write", options: [{ value: "read-only", name: "Read only" }, { value: "workspace-write", name: "Workspace only" }] }];
  const config = { source: "confirmed", options, choices: {}, editable: true, change: assert.fail, resetDraft: assert.fail, retry: assert.fail };
  const models = render(h(AgentModelMenu, { agents: [agent], selection: { backend, model: "", effort: "" }, agentConfig: config, t, onChange: assert.fail }));
  assert.match(models, /DeepSeek Harness/);
  assert.match(models, /aria-label="Agent model"/);
  assert.match(models, /aria-label="Reasoning"/);
  assert.doesNotMatch(models, /Legacy model|Native preset|no adjustable reasoning/);
  const permission = render(h(PermissionPicker, { backend, value: { mode: "bypassPermissions" }, disabled: false, open: true, onOpen: assert.fail, agentConfig: config, t }));
  assert.match(permission, /Permissions: Workspace only/);
  assert.match(permission, /Read only/);
  assert.doesNotMatch(permission, /Enable bypass|Bypass permissions|Agent model|bypass-confirmation/);
  const candidate = { ...config, source: "candidate", options: options.map(option => ({ ...option, current_value: null })) };
  assert.equal(agentConfigModelLabel(candidate, t, backend), "Default");
  assert.equal(agentConfigModelLabel(undefined, t, backend), "Default");
  assert.equal(agentConfigPermissionLabel(backend, candidate, t), "Default");
  for (const controls of [candidate, { ...candidate, options: [] }]) {
    const menu = render(h(AgentModelMenu, { agents: [agent], selection: { backend, model: "", effort: "" }, agentConfig: controls, t, onChange: assert.fail }));
    assert.match(menu, /<span>Default<\/span>/);
    assert.doesNotMatch(menu, /Agent default|CLI default/);
  }
});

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
  const controls = { source: "confirmed", options: state.config_options, choices: {}, editable: true, change: async () => calls++, resetDraft: assert.fail, retry: assert.fail };
  const html = render(h(AgentModelControls, { config: controls, disabled: false, t, onError: assert.fail }));
  assert.doesNotMatch(html, /Permissions are managed by the agent/);
  assert.doesNotMatch(html, /Prepare agent|Connection management|<select|checkbox|Future option/);
  const options = render(h(AgentConfigOptions, { config: { source: "confirmed", options: state.config_options, choices: {}, editable: true, change: async () => calls++, resetDraft: assert.fail, retry: assert.fail }, t, onError: assert.fail }));
  assert.match(options, /role="radiogroup" aria-label="Agent model"/);
  assert.match(options, /role="group" aria-label="Provider"/);
  assert.match(options, /Provider model/);
  assert.match(options, /aria-checked="true"[^>]*><span><strong>Off/);
  assert.doesNotMatch(options, /select|checkbox|Future option/);
  assert.equal(calls, 0);
  const unavailable = render(h(AgentModelControls, { config: { ...controls, source: "unavailable", options: [], editable: false }, disabled: true, t, onError: assert.fail }));
  assert.doesNotMatch(unavailable, /<select|checkbox/);
});

test("ACP 菜单禁用跨连接器转换，不展示原生 effort 或转换提示", () => {
  const agents = ["codex", "acp:antigravity", "acp:other"].map(backend => ({ backend, enabled: true, installed: true, catalog: { models: backend.startsWith("acp:") ? [{ model: "stale-native-model", displayName: "Stale model" }] : [], defaultModel: "stale-native-model", defaultEffort: "high" } }));
  const html = render(h(AgentModelMenu, { agents, selection: { backend: "acp:antigravity", model: "", effort: "" }, currentBackend: "acp:antigravity", t, onChange: assert.fail }));
  assert.match(html, /Antigravity/);
  assert.doesNotMatch(html, /stale-native-model|Stale model|type="range"|no adjustable reasoning|converted context|Only sending with another agent/);
  assert.equal((html.match(/disabled=""/g) || []).length, 2);
  const configured = render(h(AgentModelMenu, { agents, selection: { backend: "acp:antigravity", model: "", effort: "" }, currentBackend: "acp:antigravity", t, onChange: assert.fail,
    agentConfig: { source: "confirmed", options: state.config_options, choices: {}, editable: true, change: assert.fail, resetDraft: assert.fail, retry: assert.fail } }));
  assert.match(configured, /role="radiogroup" aria-label="Agent model"/);
  assert.match(configured, /aria-checked="true" class="agent-model-option selected"/);
  assert.doesNotMatch(configured, /aria-pressed="true"/);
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

test("partial 或未知 Agent 状态按不支持处理，正常空聊天渲染不触发操作", () => {
  for (const partial of [undefined, {}, { status: "ready" }, { ...state, capabilities: {} }, { ...state, capabilities: undefined }]) {
    assert.equal(agentControl("acp:antigravity", partial, "config"), false);
    const html = render(h(AgentModelControls, { config: { source: "unavailable", options: [], choices: {}, editable: false, change: assert.fail, resetDraft: assert.fail, retry: assert.fail }, disabled: false, t, onError: assert.fail }));
    assert.doesNotMatch(html, /Permissions are managed by the agent/);
    assert.doesNotMatch(html, /select|checkbox|Prepare agent|Clear saved agent settings/);
  }
});

test("DeepSeek Harness media follows catalog capabilities until connected, then follows the session", () => {
  const backend = "deepseek-harness";
  const catalogWithMedia = { capabilities: { media: true } };
  const catalogWithoutMedia = { capabilities: { media: false } };
  assert.equal(agentControl(backend, undefined, "media", catalogWithMedia), true);
  assert.equal(agentControl(backend, undefined, "media", catalogWithoutMedia), false);
  for (const status of ["not_prepared", "native_history", "auth_required", "unavailable", "disconnected", "ready"]) {
    assert.equal(agentControl(backend, { status, connected: false, capabilities: { media: false } }, "media", catalogWithMedia), true);
    assert.equal(agentControl(backend, { status, connected: false, capabilities: { media: true } }, "media", catalogWithoutMedia), false);
  }
  assert.equal(agentControl(backend, { status: "ready", connected: true, capabilities: { media: true } }, "media", catalogWithoutMedia), true);
  assert.equal(agentControl(backend, { status: "ready", connected: true, capabilities: { media: false } }, "media", catalogWithMedia), false);
});

test("ACP media 能力在未准备与原生历史占位时回退目录，已连接后以会话实测为准，禁用粘贴不吞事件", () => {
  const catalogWithMedia = { capabilities: { media: true } };
  const catalogWithoutMedia = { capabilities: { media: false } };
  assert.equal(agentControl("acp:antigravity", undefined, "media", catalogWithMedia), true);
  assert.equal(agentControl("acp:antigravity", { status: "", capabilities: {} }, "media", catalogWithMedia), true);
  assert.equal(agentControl("acp:antigravity", { status: "not_prepared", capabilities: { media: false } }, "media", catalogWithMedia), true);
  assert.equal(agentControl("acp:antigravity", { status: "native_history", capabilities: {} }, "media", catalogWithMedia), true);
  assert.equal(agentControl("acp:antigravity", { status: "auth_required", capabilities: { history_bind: true } }, "media", catalogWithMedia), true);
  assert.equal(agentControl("acp:antigravity", { status: "unavailable", capabilities: { history_bind: true, media: false } }, "media", catalogWithMedia), true);
  for (const status of ["auth_required", "unavailable", "disconnected", "ready"]) {
    assert.equal(agentControl("acp:antigravity", { status, connected: false, capabilities: { config: true, mcp: true, media: false } }, "media", catalogWithMedia), true);
    assert.equal(agentControl("acp:antigravity", { status, connected: false, capabilities: { media: true } }, "media", catalogWithoutMedia), false);
    assert.equal(agentControl("acp:antigravity", { status, connected: false, capabilities: { media: true } }, "media"), true);
  }
  assert.equal(agentControl("acp:antigravity", { status: "ready", connected: true, capabilities: { media: false } }, "media", catalogWithMedia), false);
  assert.equal(agentControl("acp:antigravity", { status: "ready", connected: true, capabilities: { media: true } }, "media", catalogWithoutMedia), true);
  assert.equal(agentControl("acp:antigravity", { status: "unavailable", connected: false, capabilities: { mcp:true, config:false } }, "config", {capabilities:{config:true}}), false);
  assert.equal(agentControl("acp:antigravity", undefined, "media", catalogWithoutMedia), false);
  let prevented = false, added = 0;
  const fakeEvent = {
    clipboardData: { files: [{ name: "shot.png" }], items: [] },
    preventDefault() { prevented = true; },
  };
  pasteAttachments(fakeEvent, () => { added++; }, false);
  assert.equal(prevented, false);
  assert.equal(added, 0);
  pasteAttachments(fakeEvent, () => { added++; }, true);
  assert.equal(prevented, true);
  assert.equal(added, 1);
});

test("断线旧媒体快照不禁用附件与截图，连接后仍服从真实能力", {
  timeout: 30_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const id = "virtual:acp-media-controls";
  const fixture = `
    import { createElement as h, useState } from "react";
    import { createRoot } from "react-dom/client";
    import { ComposerAttachmentTools } from "/src/chat-composer.tsx";
    import { agentControl } from "/src/agent-presentation.ts";
    import "/src/style.css";
    function App() {
      const [state, setState] = useState({status:"unavailable",connected:false,error:"ACP preparation failed",capabilities:{config:true,mcp:true,media:false}});
      const [media, setMedia] = useState(true), [files, setFiles] = useState([]), [error, setError] = useState("");
      window.mediaState = (connected, saved, current) => { setMedia(current); setState({status:connected?"ready":"disconnected",connected,capabilities:{config:true,mcp:true,media:saved}}); };
      const enabled = agentControl("acp:antigravity",state,"media",{capabilities:{media}});
      return h("div", null, h("output", {id:"files"}, JSON.stringify(files)), h("output", {id:"error"},error),
        h(ComposerAttachmentTools, {enabled,context:"account/project/chat",onFiles:batch=>setFiles(files=>[...files,...batch.map(file=>file.name)]),
          onError:setError,onComplete:()=>{},t:key=>key}));
    }
    createRoot(document.getElementById("root")).render(h(App));`;
  const server = await createTestViteServer(context, {
    root:fileURLToPath(new URL("..", import.meta.url)),configFile:false,logLevel:"error",appType:"custom",
    server:{host:"127.0.0.1",port:0,watch:null,hmr:false},esbuild:{jsx:"automatic"},
    plugins:[{name:id,resolveId(source){if(source===id)return "\0"+id;},load(source){if(source==="\0"+id)return fixture;},
      configureServer(server){server.middlewares.use((request,response,next)=>{if(request.url!=="/media")return next();response.setHeader("Content-Type","text/html");response.end('<div id="root"></div><script type="module" src="/@id/'+id+'"></script>');});}}],
  });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({executablePath:process.env.CHROME_BIN,headless:true});
  context.after(()=>browser.close());
  const page = await browser.newPage({ locale: "en-US" });
  page.setDefaultTimeout(8_000);
  await page.addInitScript(()=>{window.spoolDesktop=true;window.mygo={platform:"darwin"};});
  const errors = [];
  page.on("pageerror",error=>errors.push(error.message));
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/media`);
  const attachment = page.getByRole("button",{name:"Add files or images",exact:true});
  const screenshot = page.getByRole("button",{name:"Take screenshot",exact:true});
  await attachment.waitFor();
  assert.equal(await attachment.isEnabled(),true); assert.equal(await screenshot.getAttribute("aria-disabled"),null);
  await page.locator('input[type="file"]').setInputFiles({name:"notes.txt",mimeType:"text/plain",buffer:Buffer.from("notes")});
  assert.deepEqual(JSON.parse(await page.locator("#files").textContent()),["notes.txt"]);
  // 仅替代原生截图交付，不请求操作系统权限或捕获真实屏幕。
  await screenshot.evaluate(link=>link.addEventListener("click",event=>{
    event.preventDefault(); window.screenshotToken=new URL(link.href).searchParams.get("token");
  }));
  await screenshot.click();
  await page.evaluate(()=>window.dispatchEvent(new CustomEvent("spool:screenshot",{detail:{token:window.screenshotToken,files:[{name:"shot.png",type:"image/png",data:"AQID",modified:1}]}})));
  await page.waitForFunction(()=>JSON.parse(document.querySelector("#files").textContent).includes("shot.png"));
  await page.evaluate(()=>window.mediaState(true,false,true));
  assert.equal(await attachment.isEnabled(),false); assert.equal(await screenshot.getAttribute("aria-disabled"),"true");
  await page.evaluate(()=>window.mediaState(false,true,false));
  assert.equal(await attachment.isEnabled(),false); assert.equal(await screenshot.getAttribute("aria-disabled"),"true");
  await page.evaluate(()=>window.mediaState(false,false,true));
  assert.equal(await attachment.isEnabled(),true); assert.equal(await screenshot.getAttribute("aria-disabled"),null);
  assert.equal(await page.locator("#error").textContent(),""); assert.deepEqual(errors,[]);
});

test("目录 schema 明确区分已确认值、候选 schema 和不可用，false 与默认省略保留", () => {
  assert.equal(isAgentConfigCatalog({ source: "confirmed", config_options: state.config_options }), true);
  const options = state.config_options.map(option => ({ ...option, current_value: null }));
  const candidate = { source: "candidate", config_options: options };
  assert.equal(isAgentConfigCatalog(candidate), true);
  for (const malformed of [null, {}, { source: "unknown", config_options: [] }, { source: "candidate", config_options: state.config_options }, { source: "unavailable", config_options: options }, { source: "confirmed", config_options: null }, { source: "confirmed", config_options: [{ ...state.config_options[0], options: [{ value: false, name: "Invalid" }] }] }, { ...candidate, config_options: [options[0], options[0]] }])
    assert.equal(isAgentConfigCatalog(malformed), false);
  assert.equal(isAgentConfigCatalog({ source: "unavailable", config_options: [] }), true);
  assert.equal(agentConfigValue(options[1], "candidate"), null);
  assert.equal(agentConfigValue({ ...options[1], current_value: true }, "confirmed"), true);
  for (const selection of [undefined, { backend: "acp:antigravity", values: {} }, { backend: "acp:other", values: { thinking: false } }])
    assert.deepEqual(optionalAgentConfigOptions("acp:antigravity", selection), {});
  assert.deepEqual(optionalAgentConfigOptions("acp:antigravity", { backend: "acp:antigravity", values: { thinking: false } }), { config_options: { thinking: false } });
  assert.deepEqual(optionalAgentConfigOptions("codex", { backend: "codex", values: { model: "stale" } }), {});
  const config = { source: "candidate", options, choices: {}, editable: true, change: assert.fail, resetDraft: assert.fail, retry: assert.fail };
  assert.equal(agentConfigModelLabel(config, t), "Agent default");
  const html = render(h(AgentConfigOptions, { config, t, onError: assert.fail }));
  assert.doesNotMatch(html, /Candidate settings|Pending settings|Confirmed agent setting|Agent execution mode/);
  assert.match(html, /aria-checked="false"[^>]*><span><strong>Model/);
  assert.match(html, /aria-checked="true"[^>]*><span><strong>Agent default/);
  assert.doesNotMatch(html, /select|checkbox/);
});

test("ACP 分区以明确 category 为准，仅精确 AGY profile 允许三个文档 ID 回退", () => {
  const option = (id, category) => ({ id, category, name: "Permissions plan model", description: "full access", type: "select", current_value: null, options: [{ value: "plan", name: "Plan" }] });
  for (const backend of ["acp:antigravity", "acp:other"]) {
    for (const category of ["model", "thought_level", "speed"])
      assert.equal(agentConfigSection(backend, option("mode", category)), "model");
    for (const category of ["permission", "permissions", "mode"])
      assert.equal(agentConfigSection(backend, option("model", category)), "permission");
    assert.equal(agentConfigSection(backend, option("mode", "custom")), "other", "不覆盖其他明确分类");
    assert.equal(agentConfigSection(backend, option("MODE")), "other", "ID 不做模糊匹配");
    assert.equal(agentConfigSection(backend, option("unrelated")), "other", "不从名称、描述或 plan 值猜权限");
  }
  for (const id of ["model", "thought_level", "mode"]) for (const category of [undefined, "", "other"]) {
    assert.equal(agentConfigCategory("acp:antigravity", option(id, category)), id);
    assert.equal(agentConfigSection("acp:antigravity", option(id, category)), id === "mode" ? "permission" : "model");
    assert.equal(agentConfigSection("acp:other", option(id, category)), "other");
  }
  const options = [option("model"), option("thought_level"), option("mode"), option("grant", "permissions"), option("opaque", "custom")];
  assert.deepEqual(agentConfigOptions("acp:antigravity", options, "model").map(value => value.id), ["model", "thought_level", "opaque"]);
  assert.deepEqual(agentConfigOptions("acp:antigravity", options, "permission").map(value => value.id), ["mode", "grant"]);
  const config = { source: "candidate", options, choices: {}, editable: true, change: assert.fail, resetDraft: assert.fail, retry: assert.fail };
  const html = render(h(AgentModelControls, { backend: "acp:antigravity", config, t, onError: assert.fail }));
  assert.match(html, /Other settings/);
  assert.match(html, /data-config-id="opaque"/);
  assert.doesNotMatch(html, /data-config-id="mode"|data-config-id="grant"/);
  const confirmedWithDraft = render(h(AgentConfigOptions, {
    options: [{ id: "custom", name: "Custom", type: "select", current_value: "a", options: [{ value: "a", name: "A" }, { value: "b", name: "B" }] }],
    config: { source: "confirmed", options: [], choices: { custom: "b" }, editable: true, change: assert.fail, resetDraft: assert.fail, retry: assert.fail },
    t, onError: assert.fail,
  }));
  assert.doesNotMatch(confirmedWithDraft, />Clear selection</);
  assert.doesNotMatch(confirmedWithDraft, />Agent default</);
  const candidateWithDraft = render(h(AgentConfigOptions, {
    options: [{ id: "custom", name: "Custom", type: "select", current_value: null, options: [{ value: "a", name: "A" }, { value: "b", name: "B" }] }],
    config: { source: "candidate", options: [], choices: { custom: "b" }, editable: true, change: assert.fail, resetDraft: assert.fail, retry: assert.fail },
    t, onError: assert.fail,
  }));
  assert.match(candidateWithDraft, />Agent default</);
  assert.doesNotMatch(candidateWithDraft, />Clear selection</);
});

test("ACP 权限只展示真实 Default，不生成顶部草稿操作或假选默认值", async context => {
  const previous = Object.getOwnPropertyDescriptor(globalThis, "navigator");
  Object.defineProperty(globalThis, "navigator", { configurable: true, value: { languages: ["en"] } });
  context.after(() => { if (previous) Object.defineProperty(globalThis, "navigator", previous); else delete globalThis.navigator; });
  const { PermissionPicker } = await import("../src/permission-picker.tsx");
  const option = { id: "mode", name: "Agent mode", type: "select", current_value: "base-wire", options: [{ value: "base-wire", name: "Default" }, { value: "plan", name: "Plan" }] };
  const value = { mode: "ask", saving: false, loading: false, choose: assert.fail };
  for (const source of ["candidate", "confirmed"]) for (const pending of [false, true]) {
    const config = { source, options: [{ ...option, current_value: source === "candidate" ? null : option.current_value }], choices: pending ? { mode: "plan" } : {}, editable: true, change: assert.fail, resetDraft: assert.fail, retry: assert.fail };
    const html = render(h(PermissionPicker, { backend: "acp:antigravity", value, open: true, onOpen: assert.fail, disabled: false, agentConfig: config, t }));
    assert.equal((html.match(/<strong>Default<\/strong>/g) || []).length, 1);
    assert.equal((html.match(/role="radio"/g) || []).length, 2);
    assert.doesNotMatch(html, /Settings draft|Agent default|<p(?:\s|>)|<details/);
    assert.doesNotMatch(html, /Clear selection/, "用户直接选择权限，不暴露内部草稿清理入口");
    assert.match(html, new RegExp('aria-checked="' + (!pending && source === "confirmed") + '"[^>]*><span><strong>Default'));
    assert.match(html, new RegExp('aria-checked="' + pending + '"[^>]*><span><strong>Plan'));
  }
  const renderPermission = config => render(h(PermissionPicker, { backend: "acp:antigravity", value, open: true, onOpen: assert.fail, disabled: false, agentConfig: config, t }));
  const controls = { source: "candidate", options: [{ ...option, current_value: null }], choices: { mode: "plan" }, editable: true, change: assert.fail, resetDraft: assert.fail, retry: assert.fail };
  for (const flags of [{ saving: true }, { editable: false }]) {
    assert.doesNotMatch(renderPermission({ ...controls, ...flags }), /Clear selection/);
  }
  assert.doesNotMatch(renderPermission({ ...controls, choices: { thought_level: "budget-a" } }), /Clear selection/, "另一分区草稿不产生权限清除入口");
  const stale = renderPermission({ ...controls, choices: {}, draftIDs: ["mode"], staleDraft: true });
  assert.doesNotMatch(stale, /Clear selection|Agent settings changed/, "恢复由归一化处理，不展示额外按钮");
  const boolean = renderPermission({ ...controls, options: [{ id: "guard", name: "Guard", category: "permission", type: "boolean", current_value: null }], choices: { guard: false } });
  assert.doesNotMatch(boolean, /Clear selection/);
  assert.match(boolean, /aria-checked="true"/, "false 仍然是有效的权限选择");
  const cold = render(h(PermissionPicker, { backend: "acp:antigravity", value, open: false, onOpen: assert.fail, disabled: false, t }));
  assert.match(cold, /aria-label="Permissions: Default"/);
});

test("ACP 摘要优先有效 pending、保留 false 和确认值，冷权限使用 Default", () => {
  const options = [
    { id: "model", name: "Agent model", type: "select", current_value: "old", options: [{ value: "old", name: "Old model" }, { value: "new", name: "New model" }] },
    { id: "mode", name: "Agent mode", type: "select", current_value: "ask", options: [{ value: "ask", name: "Ask" }, { value: "plan", name: "Plan" }] },
    { id: "guard", name: "Guard", category: "permission", type: "boolean", current_value: true },
  ];
  const config = { source: "confirmed", options, choices: { model: "new", mode: "plan" }, editable: true, change: assert.fail, resetDraft: assert.fail, retry: assert.fail };
  assert.equal(agentConfigModelLabel(config, t, "acp:antigravity"), "New model");
  assert.equal(agentConfigPermissionLabel("acp:antigravity", config, t), "Plan");
  assert.equal(agentConfigPermissionLabel("acp:antigravity", { ...config, choices: { guard: false } }, t), "Off");
  assert.equal(agentConfigModelLabel({ ...config, choices: { model: "invalid" } }, t, "acp:antigravity"), "Old model");
  assert.equal(agentConfigPermissionLabel("acp:antigravity", { ...config, choices: { mode: "invalid", guard: "false" } }, t), "Ask");
  for (const source of ["candidate", "unavailable"]) {
    const cold = { ...config, source, options: [], choices: {} };
    assert.equal(agentConfigModelLabel(cold, t, "acp:antigravity"), "Agent default");
    assert.equal(agentConfigPermissionLabel("acp:antigravity", cold, t), "Default");
  }
  const html = render(h(AgentConfigOptions, { config, backend: "acp:antigravity", options: options.slice(1), t: (key, vars) => vars ? key.replace("{value}", vars.value) : key, onError: assert.fail }));
  assert.match(html, /title="Confirmed: Ask"/);
  assert.match(html, /aria-checked="true"[^>]*><span><strong>Plan/);
  assert.doesNotMatch(html, /Agent execution mode|Candidate settings|Pending settings|Confirmed agent setting/);
  const agents = [{ backend: "acp:antigravity", enabled: true, installed: true, catalog: { models: [] } }];
  const modeOnly = render(h(AgentModelMenu, { agents, selection: { backend: "acp:antigravity", model: "", effort: "" }, t, onChange: assert.fail, agentConfig: { ...config, options: [options[1]], choices: {} } }));
  assert.match(modeOnly, /agent-model-option selected/);
  assert.match(modeOnly, /Agent default/);
  assert.match(modeOnly, /Configuration not discovered yet/);
  assert.doesNotMatch(modeOnly, /data-config-id="mode"/);
});

test("ACP 菜单生产CSS几何对齐原生，thinking真实选择与权限成功关闭/失败保留", {
  timeout: 60_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const id = "virtual:acp-menu-parity";
  const modelOption = { id: "model", name: "Agent model", type: "select", current_value: "alpha", description: "Do not repeat this model description", options: [{ value: "alpha", name: "Model Alpha", description: "Model tooltip detail" }, { value: "beta", name: "Model Beta" }] };
  const thought = { id: "thought_level", name: "Thinking depth", type: "select", current_value: "budget-a", options: thoughtChoices };
  const modeOption = { id: "mode", name: "Agent mode", type: "select", current_value: "ask", description: "Do not repeat this permission description", options: [{ value: "base-wire", name: "Default" }, { value: "ask", name: "Ask", description: "You approve requests outside the sandbox." }, { value: "plan", name: "Plan", description: "Plan before making changes." }] };
  const initial = { status: "ready", connected: true, capabilities: { config: true }, config_options: [modelOption, thought, modeOption] };
  const fixture = `
    import "/src/style.css";
    import { createElement as h, useState } from "react";
    import { createRoot } from "react-dom/client";
    import { ComposerModelPicker, ChatComposerControls } from "/src/chat-composer.tsx";
    import { PermissionPicker } from "/src/permission-picker.tsx";
    import { useAgentConfig } from "/src/use-agent-config.ts";
    import { api } from "/src/api.ts";
    const request = (path, body, signal) => api(path, body, window.ignoreSaveAbort && body ? undefined : signal);
    window.saveResults = [];
    const initial = ${JSON.stringify(initial)};
    const t = (key, vars) => vars ? key.replace("{value}", vars.value) : key;
    function App() {
      const [scenario, setScenario] = useState("known"), [backend, setBackend] = useState("acp:antigravity");
      const [actual, setActual] = useState(initial), [draft, setDraft] = useState(), [modelOpen, setModelOpen] = useState(false), [permissionOpen, setPermissionOpen] = useState(false);
      window.scenario = next => {
        setScenario(next); setBackend("acp:antigravity"); setModelOpen(false); setPermissionOpen(false);
        setDraft(next === "pending" ? { backend: "acp:antigravity", values: { thought_level: "budget-m", mode: "plan" } } : undefined);
        setActual(next === "candidate" ? undefined : { ...initial, connected: next !== "pending", capabilities: { config: next === "cap-missing" ? undefined : next === "cap-null" ? null : next === "cap-false" ? false : true },
          config_options: initial.config_options.map(option => option.id === "thought_level" ? { ...option, current_value: next === "unknown" ? "unlisted" : option.current_value,
            options: next === "grouped" ? option.options.map((choice, index) => ({ ...choice, group: index ? "Review" : "Quick" })) : next === "singleton" ? [option.options[1]] : option.options } : option) });
      };
      window.backend = next => { setBackend(next); setModelOpen(false); setPermissionOpen(false); };
      window.connect = () => setActual(previous => ({ ...previous, connected: true }));
      window.narrowThinking = () => setActual(previous => ({ ...previous, connected: true, config_options: previous.config_options.map(option =>
        option.id === "thought_level" ? { ...option, current_value: "budget-a", options: option.options.slice(0, 2) } : option) }));
      const agent = { backend: "acp:antigravity", enabled: true, installed: true, version: "v1", capabilities: { config_catalog: true }, catalog: { models: [] } };
      const shared = useAgentConfig({ scope: "test", projectID: scenario, chatID: actual ? "chat" : "", backend, enabled: backend === agent.backend, agent, state: actual, selection: draft, onDraft: setDraft, onState: setActual, request });
      window.resolveDraft = () => shared.resolveSelection(draft);
      window.connected = () => actual?.connected;
      const config = { ...shared, change: async values => { const success = await shared.change(values); window.saveResults.push(success); return success; } };
      const agents = [agent, ...["codex", "claude"].map(backend => ({ backend, enabled: true, installed: true, catalog: { models: [{ model: "native", displayName: "Native model", supportedReasoningEfforts: [{ reasoningEffort: "low" }, { reasoningEffort: "medium" }, { reasoningEffort: "high" }] }] } }))];
      const value = { mode: "ask", saving: false, loading: false, failed: false, retry: () => {}, catalog: { modes: [{ id: "ask", available: true }] }, choose: async () => true };
      return h("div", { style: { padding: "16px", paddingTop: "440px", width: "360px" } },
        h("output", { "data-testid": "source" }, config.source),
        h("output", { "data-testid": "draft" }, JSON.stringify(draft?.values || {})),
        h(ChatComposerControls, { tools: h(PermissionPicker, { backend, value, disabled: false, open: permissionOpen, onOpen: next => { setPermissionOpen(next); if (next) setModelOpen(false); }, agentConfig: config, onConfigError: () => {}, t }),
          actions: h(ComposerModelPicker, { open: modelOpen, onOpen: next => { setModelOpen(next); if (next) setPermissionOpen(false); }, disabled: false, agents, selection: { backend, model: backend === agent.backend ? "" : "native", effort: "medium" }, agentConfig: config, onConfigError: () => {}, onChange: () => {}, t }) }));
    }
    createRoot(document.getElementById("root")).render(h(App));`;
  const server = await createTestViteServer(context, {
    root: fileURLToPath(new URL("..", import.meta.url)), configFile: false, logLevel: "error", appType: "custom",
    server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" },
    plugins: [{ name: id, resolveId(source) { if (source === id) return "\0" + id; }, load(source) { if (source === "\0" + id) return fixture; },
      configureServer(server) { server.middlewares.use((request, response, next) => { if (request.url !== "/menu-parity") return next(); response.setHeader("Content-Type", "text/html"); response.end('<div id="root"></div><script type="module" src="/@id/' + id + '"></script>'); }); } }],
  });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true }); context.after(() => browser.close());
  const page = await browser.newPage({ locale: "en-US", viewport: { width: 360, height: 900 } });
  const requests = [], errors = []; let reject = false, releaseSave, signalSave, narrowCandidate = false;
  const saveStarted = new Promise(resolve => { signalSave = resolve; });
  context.after(() => { if (typeof releaseSave === 'function') releaseSave(); });
  page.on("pageerror", error => errors.push(error.message));
  await page.route("**/api/**", async route => {
    const request = route.request(), url = new URL(request.url());
    if (request.method() !== "POST") {
      const candidate = url.searchParams.get("project_id") === "candidate";
      const catalog = { source: candidate ? "candidate" : "confirmed", config_options: initial.config_options.map(option => candidate
        ? { ...option, current_value: null, ...(narrowCandidate && option.id === "thought_level" ? { options: option.options.slice(0, 2) } : {}) } : option) };
      assert.equal(isAgentConfigCatalog(catalog), true, "fixture 走合法生产 schema，不代表真实账号目录");
      return route.fulfill({ contentType: "application/json", body: JSON.stringify(catalog) });
    }
    const body = request.postDataJSON(); requests.push({ path: url.pathname, body });
    if (releaseSave === "wait") await new Promise(resolve => { releaseSave = resolve; signalSave(); });
    await route.fulfill({ status: reject ? 409 : 200, contentType: "application/json", body: JSON.stringify(reject ? { error: "configuration rejected" } : { ...initial, config_options: initial.config_options.map(option => ({ ...option, current_value: body.config_options[option.id] ?? option.current_value })) }) }).catch(() => {});
  });
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/menu-parity`);
  const openModel = async () => { await page.getByRole("button", { name: "Choose agent and model", exact: true }).click(); await page.getByRole("region", { name: "Choose agent and model", exact: true }).waitFor(); };
  const metrics = locator => locator.evaluate(element => {
    const style = getComputedStyle(element), box = element.getBoundingClientRect(), name = element.querySelector('span'), icon = element.querySelector('svg');
    const text = name && getComputedStyle(name.querySelector('strong') || name);
    return { height: box.height, width: box.width, padding: style.padding, font: text?.fontSize || style.fontSize, weight: text?.fontWeight || style.fontWeight,
      background: style.backgroundColor, inset: name ? name.getBoundingClientRect().x - box.x : undefined, icon: icon?.getBoundingClientRect().width };
  });
  await openModel();
  const modelRow = page.getByRole("radio", { name: "Model Alpha", exact: true });
  assert.equal(await modelRow.locator("small, strong").count(), 0);
  assert.equal(await modelRow.getAttribute("title"), "Model tooltip detail");
  const acpModel = await metrics(modelRow);
  const slider = page.getByRole("slider", { name: "Thinking depth", exact: true });
  assert.equal(await slider.getAttribute("aria-valuetext"), "Deep review");
  assert.equal(await slider.inputValue(), "1");
  assert.equal(await slider.evaluate(element => !!element.closest('.agent-model-groups')), false, "thinking 在滚动列表外");
  assert.deepEqual(await page.locator('.effort-caption span').allTextContents(), ["Quick pass", "Full analysis"]);
  const acpRange = await metrics(slider), acpEffort = await metrics(page.locator('.model-effort'));
  await slider.focus(); await page.keyboard.press("ArrowRight");
  await page.waitForFunction(() => document.querySelector('[aria-label="Thinking depth"]')?.getAttribute('aria-valuetext') === 'Full analysis');
  assert.deepEqual(requests.at(-1).body, { config_options: { thought_level: "budget-m" } });
  assert.equal(await page.getByRole("region", { name: "Choose agent and model", exact: true }).count(), 1);
  try {
    releaseSave = "wait";
    const previousSignalSave = signalSave;
    const modelSaveStarted = new Promise(resolve => { signalSave = resolve; });
    const betaRow = page.getByRole("radio", { name: "Model Beta", exact: true });
    const betaBefore = await betaRow.boundingBox();
    const popoverBefore = await page.locator(".model-popover").boundingBox();
    await betaRow.click();
    await modelSaveStarted;
    signalSave = previousSignalSave;
    assert.equal(await page.getByText("Saving…", { exact: true }).count(), 0, "ACP 模型保存不插入 Saving… 引起列表跳动");
    assert.equal(await betaRow.getAttribute("aria-checked"), "true", "模型保存期间乐观展示新选择");
    assert.equal(await betaRow.getAttribute("aria-disabled"), "true", "模型保存期间以 aria-disabled 保留焦点");
    assert.equal(await betaRow.evaluate(node => node === document.activeElement), true, "模型保存期间不丢失按钮焦点");
    assert.deepEqual(await betaRow.boundingBox(), betaBefore, "模型保存期间行几何位置不跳动");
    assert.deepEqual(await page.locator(".model-popover").boundingBox(), popoverBefore, "模型保存期间浮层位置不跳动");
    assert.equal(await page.getByRole("button", { name: "Permissions: Ask", exact: true }).isEnabled(), true, "保存模型不禁用或刷新权限按钮");
    assert.equal(await page.getByRole("button", { name: "Choose agent and model", exact: true }).isEnabled(), true, "后台保存模型不锁定模型按钮");
    await page.getByRole("button", { name: "Permissions: Ask", exact: true }).click();
    assert.equal(await page.getByRole("region", { name: "Permissions", exact: true }).getByRole("radio", { name: /^Plan/ }).isDisabled(), true,
      "保存模型时权限菜单可浏览，但不能展示会被保存互斥拒绝的可操作行");
    assert.equal(await page.getByText("Saving…", { exact: true }).count(), 0);
    await openModel();
    const responsePromise = page.waitForResponse(response => new URL(response.url()).pathname.endsWith('/agent/config'));
    releaseSave();
    await responsePromise;
    await page.waitForFunction(() => document.querySelector('button[role="radio"][aria-checked="true"]')?.getAttribute('aria-disabled') !== 'true');
    assert.deepEqual(await betaRow.boundingBox(), betaBefore, "模型保存完成后行几何位置保持稳定");
  } catch (error) {
    throw new Error(JSON.stringify({ requests, errors, visible: await page.locator('body').innerText() }), { cause: error });
  }
  assert.deepEqual(requests.at(-1).body, { config_options: { model: "beta" } });
  assert.equal(await page.getByRole("region", { name: "Choose agent and model", exact: true }).count(), 1);
  await page.getByRole("button", { name: "Permissions: Ask", exact: true }).click();
  const permissionMenu = page.getByRole("region", { name: "Permissions", exact: true });
  assert.equal(await permissionMenu.locator('h3').count(), 1);
  assert.equal(await permissionMenu.locator('p, details').count(), 0, "正常权限菜单无顶部说明、重复描述或折叠说明");
  assert.doesNotMatch(await permissionMenu.innerText(), /candidate|pending|confirmed|cleanup|process|Spool permissions|Do not repeat/i);
  const acpPermission = await metrics(permissionMenu.getByRole('radio', { name: /^Ask/ }));
  const acpHeader = await metrics(permissionMenu.locator('h3'));
  for (const backend of ["codex", "claude"]) {
    await page.evaluate(backend => window.backend(backend), backend); await openModel();
    assert.deepEqual(await metrics(page.getByRole('group', { name: backend === 'codex' ? 'Codex' : 'Claude', exact: true }).getByRole('button', { name: 'Native model', exact: true })), acpModel, backend + ' 模型行几何/背景一致');
    assert.deepEqual(await metrics(page.getByRole('slider', { name: 'Reasoning level', exact: true })), acpRange, backend + ' range 几何一致');
    assert.deepEqual(await metrics(page.locator('.model-effort')), acpEffort, backend + ' thinking 区域几何一致');
    await page.getByRole('button', { name: 'Permissions: Ask for approval', exact: true }).click();
    assert.deepEqual(await metrics(page.getByRole('region', { name: 'Permissions', exact: true }).getByRole('button', { name: /^Ask for approval/ })), acpPermission, backend + ' 权限行几何/背景一致');
    assert.deepEqual(await metrics(page.locator('.permission-popover h3')), acpHeader);
  }
  await page.evaluate(() => window.scenario('candidate'));
  await page.waitForFunction(() => document.querySelector('[data-testid="source"]').textContent === 'candidate');
  await openModel();
  const candidateSlider = page.getByRole('slider', { name: 'Thinking depth', exact: true });
  assert.equal(await candidateSlider.inputValue(), '0', '候选未选停在默认档，不假设真实第一级');
  assert.equal(await candidateSlider.getAttribute('aria-valuetext'), 'Agent default');
  assert.equal(await candidateSlider.getAttribute('max'), '3');
  assert.equal(await page.locator('.model-effort').getByRole('radio').count(), 0);
  assert.deepEqual(JSON.parse(await page.getByTestId('draft').textContent()), {});
  const beforeCandidate = requests.length;
  await candidateSlider.focus(); await page.keyboard.press('ArrowRight');
  await page.waitForFunction(() => document.querySelector('[data-testid="draft"]').textContent.includes('budget-z'));
  assert.equal(await candidateSlider.inputValue(), '1');
  await page.getByRole('slider', { name: 'Thinking depth' }).focus(); await page.keyboard.press('ArrowRight');
  await page.waitForFunction(() => document.querySelector('[data-testid="draft"]').textContent.includes('budget-a'));
  await page.getByRole('button', { name: 'Permissions: Default', exact: true }).click();
  await page.getByRole('radio', { name: /^Plan/ }).click();
  await page.waitForFunction(() => !document.querySelector('.permission-popover'));
  assert.equal(await page.getByRole('button', { name: 'Permissions: Plan', exact: true }).evaluate(button => button === document.activeElement), true);
  assert.deepEqual(JSON.parse(await page.getByTestId('draft').textContent()), { thought_level: 'budget-a', mode: 'plan' });
  assert.equal(requests.length, beforeCandidate);
  await page.getByRole('button', { name: 'Permissions: Plan', exact: true }).click();
  assert.equal(await permissionMenu.getByRole('radio', { name: 'Default', exact: true }).count(), 1);
  assert.equal(await permissionMenu.getByRole('radio', { name: 'Agent default', exact: true }).count(), 0);
  assert.equal(await permissionMenu.locator('p, details').count(), 0);
  await page.getByRole('radio', { name: 'Default', exact: true }).click();
  await page.waitForFunction(() => !document.querySelector('.permission-popover'));
  assert.deepEqual(JSON.parse(await page.getByTestId('draft').textContent()), { thought_level: 'budget-a', mode: 'base-wire' }, '真实 Default 保留原值及 thinking 草稿，不是清除操作');
  await page.getByRole('button', { name: 'Permissions: Default', exact: true }).click();
  assert.equal(await permissionMenu.getByRole('button', { name: 'Clear selection', exact: true }).count(), 0);
  assert.deepEqual(JSON.parse(await page.getByTestId('draft').textContent()), { thought_level: 'budget-a', mode: 'base-wire' });
  await permissionMenu.getByRole('radio', { name: /^Plan/ }).click();
  await openModel();
  assert.equal(await page.locator('.model-effort').getByRole('button', { name: 'Clear selection', exact: true }).count(), 0);
  await candidateSlider.focus(); await page.keyboard.press('Home');
  assert.deepEqual(JSON.parse(await page.getByTestId('draft').textContent()), { mode: 'plan' }, '默认档撤回只清 thinking ID');
  assert.equal(await candidateSlider.inputValue(), '0', 'candidate 清除后仍保留滑块');
  assert.equal(await candidateSlider.getAttribute('aria-valuetext'), 'Agent default');
  assert.equal(await page.locator('.model-effort').getByRole('radio').count(), 0);
  assert.equal(await page.getByText('Settings draft', { exact: false }).count(), 0);
  assert.equal(requests.length, beforeCandidate);
  for (const scenario of ['pending', 'unknown', 'grouped']) {
    await page.evaluate(scenario => window.scenario(scenario), scenario); await openModel();
    if (scenario === 'pending') {
      assert.equal(await page.getByRole('slider').getAttribute('aria-valuetext'), 'Full analysis');
      assert.equal(await page.locator('.effort-heading').getAttribute('title'), 'Confirmed: Deep review');
      assert.equal(await page.getByText('Settings draft', { exact: false }).count(), 0);
      const beforeChoice = requests.length;
      assert.equal(await page.locator('.model-effort').getByRole('button', { name: 'Clear selection', exact: true }).count(), 0);
      await page.getByRole('slider').focus(); await page.keyboard.press('ArrowLeft');
      await page.waitForFunction(() => document.querySelector('[data-testid="draft"]').textContent === '{"mode":"plan"}');
      assert.deepEqual(JSON.parse(await page.getByTestId('draft').textContent()), { mode: 'plan' }, '离线滑块回到确认档仅撤回同ID');
      await page.getByRole('slider').focus(); await page.keyboard.press('ArrowLeft');
      await page.waitForFunction(() => document.querySelector('[data-testid="draft"]').textContent.includes('budget-z'));
      assert.equal(requests.length, beforeChoice, '断连时正常选择只修改本地草稿');
      await page.evaluate(() => window.connect());
      await page.waitForFunction(() => window.connected());
      await page.getByRole('slider').focus(); await page.keyboard.press('ArrowRight');
      try {
        await page.waitForFunction(() => document.querySelector('[data-testid="draft"]').textContent === '{"mode":"plan"}', undefined, { timeout: 5000 });
      } catch (error) { throw new Error(JSON.stringify({ requests: requests.slice(beforeChoice), draft: await page.getByTestId('draft').textContent(), html: await page.locator('.model-effort').innerHTML() }), { cause: error }); }
      assert.equal(await page.getByRole('slider').getAttribute('aria-valuetext'), 'Deep review');
      await page.getByRole('button', { name: 'Permissions: Plan', exact: true }).click();
      assert.equal(await permissionMenu.getByRole('button', { name: 'Clear selection', exact: true }).count(), 0);
      await permissionMenu.getByRole('radio', { name: /^Ask/ }).click();
      await page.waitForFunction(() => !document.querySelector('.permission-popover'));
      assert.deepEqual(JSON.parse(await page.getByTestId('draft').textContent()), {});
      assert.equal(await page.getByRole('button', { name: 'Permissions: Ask', exact: true }).evaluate(button => button === document.activeElement), true);
      assert.deepEqual(requests.slice(beforeChoice).map(request => request.body), [{ config_options: { thought_level: 'budget-a' } }, { config_options: { mode: 'ask' } }]);
    } else {
      assert.equal(await page.getByRole('slider').count(), 0);
      if (scenario === 'unknown') {
        assert.equal(await page.locator('.effort-heading').textContent(), 'Unknown: unlisted');
        assert.equal(await page.getByRole('radio', { name: 'Quick pass', exact: true }).getAttribute('aria-checked'), 'false');
      } else {
        await page.getByRole('group', { name: 'Quick', exact: true }).waitFor();
        await page.getByRole('group', { name: 'Review', exact: true }).waitFor();
      }
      await Promise.all([page.waitForResponse(response => new URL(response.url()).pathname.endsWith('/agent/config')), page.getByRole('radio', { name: 'Full analysis', exact: true }).click()]);
      assert.deepEqual(requests.at(-1).body, { config_options: { thought_level: 'budget-m' } });
      await page.waitForFunction(() => {
        const slider = document.querySelector('input[aria-label="Thinking depth"]');
        return slider?.getAttribute('aria-valuetext') === 'Full analysis' && !slider.disabled;
      });
    }
  }
  await page.evaluate(() => window.scenario('singleton')); await openModel();
  assert.equal(await page.getByRole('slider').count(), 0, '单choice保持真实选择路径，与Android一致');
  assert.equal(await page.getByRole('radio', { name: 'Deep review', exact: true }).getAttribute('aria-checked'), 'true');
  // 同作用域候选目录缩窄：自动清理失效值，无需用户寻找恢复入口。
  await page.evaluate(() => window.scenario('candidate'));
  await page.waitForFunction(() => document.querySelector('[data-testid="source"]').textContent === 'candidate');
  await openModel(); await candidateSlider.focus(); await page.keyboard.press('End');
  await page.waitForFunction(() => document.querySelector('[data-testid="draft"]').textContent.includes('budget-m'));
  narrowCandidate = true;
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
  const beforeNormalization = requests.length;
  await page.waitForFunction(() => document.querySelector('[data-testid="draft"]').textContent === '{}');
  assert.equal(await candidateSlider.inputValue(), '0');
  assert.equal(await page.getByRole('alert').filter({hasText:'Unknown: budget-m'}).count(), 0);
  assert.equal((await page.evaluate(() => window.resolveDraft())).stale, false);
  assert.equal(await page.locator('.model-effort').getByRole('button', {name:'Clear selection',exact:true}).count(), 0);
  assert.equal(requests.length, beforeNormalization);
  narrowCandidate = false;
  // 已确认模型缩窄时自动回落真实确认值，保留有效权限草稿。
  await page.evaluate(() => window.scenario('pending')); await openModel();
  await page.evaluate(() => window.narrowThinking());
  await page.waitForFunction(() => document.querySelector('[data-testid="draft"]').textContent === '{"mode":"plan"}');
  assert.equal(await candidateSlider.getAttribute('aria-valuetext'), 'Deep review');
  assert.equal(await page.getByRole('alert').filter({hasText:'Unknown: budget-m'}).count(), 0);
  assert.deepEqual((await page.evaluate(() => window.resolveDraft())).invalidIDs, []);
  assert.equal((await page.evaluate(() => window.resolveDraft())).stale, false);
  for (const scenario of ['cap-missing', 'cap-null', 'cap-false']) {
    await page.evaluate(scenario => window.scenario(scenario), scenario); await openModel();
    assert.equal(await page.getByRole('radio', { name: 'Model Alpha', exact: true }).isDisabled(), true, 'confirmed目录不绕过明确config=true门控');
    assert.equal(await page.getByRole('slider').isDisabled(), true);
    await page.getByRole('button', { name: 'Permissions: Ask', exact: true }).click();
    assert.equal(await page.getByRole('radio', { name: /^Plan/ }).isDisabled(), true);
  }
  await page.evaluate(() => window.scenario('known'));
  await page.getByRole('button', { name: 'Permissions: Ask', exact: true }).click();
  reject = true;
  await page.getByRole('radio', { name: /^Plan/ }).click();
  await page.getByRole('alert').waitFor();
  assert.match(await page.getByRole('alert').innerText(), /configuration rejected/);
  assert.equal(await permissionMenu.count(), 1, '保存失败保持菜单');
  reject = false; releaseSave = 'wait';
  await page.getByRole('radio', { name: /^Plan/ }).click();
  await page.getByText('Saving…', { exact: true }).waitFor();
  await saveStarted;
  assert.equal(await page.getByRole('radio', { name: /^Plan/ }).isDisabled(), true);
  assert.equal(await page.getByRole('button', { name: 'Choose agent and model', exact: true }).isEnabled(), true, '保存权限不禁用模型按钮');
  releaseSave();
  await page.waitForFunction(() => !document.querySelector('.permission-popover'));
  assert.equal(await page.getByRole('button', { name: 'Permissions: Plan', exact: true }).evaluate(button => button === document.activeElement), true);
  assert.deepEqual(requests.at(-1).body, { config_options: { mode: 'plan' } });
  await page.getByRole('button', { name: 'Permissions: Plan', exact: true }).click();
  await page.getByRole('radio', { name: 'Default', exact: true }).click();
  await page.waitForFunction(() => !document.querySelector('.permission-popover'));
  assert.deepEqual(requests.at(-1).body, { config_options: { mode: 'base-wire' } }, '已连接 Default 提交真实 Agent 值，不提交空设置');
  await page.getByRole('button', { name: 'Permissions: Default', exact: true }).click();
  await page.getByRole('radio', { name: /^Plan/ }).click();
  await page.waitForFunction(() => !document.querySelector('.permission-popover'));
  await page.evaluate(() => { window.ignoreSaveAbort = true; });
  releaseSave = 'wait';
  const oldStarted = new Promise(resolve => { signalSave = resolve; });
  await page.getByRole('button', { name: 'Permissions: Plan', exact: true }).click();
  await page.getByRole('radio', { name: /^Plan/ }).click(); await oldStarted;
  await page.evaluate(() => window.scenario('scope-next'));
  await page.getByRole('button', { name: 'Permissions: Ask', exact: true }).click();
  await permissionMenu.waitFor();
  const oldResponse = page.waitForResponse(response => new URL(response.url()).pathname.endsWith('/agent/config'));
  releaseSave(); await oldResponse;
  await page.waitForFunction(() => window.saveResults.at(-1) === false);
  assert.equal(await permissionMenu.count(), 1, '旧scope请求完成不关闭新scope的权限菜单');
  assert.equal(await permissionMenu.getByRole('radio', { name: /^Ask/ }).getAttribute('aria-checked'), 'true', '不采用旧scope配置');
  assert.equal(await permissionMenu.getByRole('alert').count(), 0, '正常取消不显示错误');
  assert.deepEqual(errors, []);
});

test("草稿保留原分区，目录删除权限 ID 后模型恢复不清除权限", () => {
  const backend = "acp:antigravity";
  const options = [{ id: "model", name: "Model", category: "model", type: "select", current_value: null },
    { id: "guard", name: "Guard", category: "permission", type: "boolean", current_value: null }];
  const values = { model: "gemini", guard: false };
  const sections = agentConfigDraftSections(backend, options, values);
  assert.deepEqual(sections, { model: "model", guard: "permission" });
  assert.deepEqual(agentConfigDraftSections(backend, [], { guard: false }, sections), { guard: "permission" });
  assert.deepEqual(optionalAgentConfigOptions(backend, { backend, values, sections }), { config_options: values });
});

test("真实配置 schema 校验拒绝目录外草稿、丢失 ID 和错误类型，保留 boolean false", () => {
  const options = [{ id: "thought", type: "select", options: [{ value: "low" }, { value: "high" }] }, { id: "guard", type: "boolean" }];
  assert.deepEqual(invalidAgentConfigIDs(options, { thought: "xhigh", guard: false, removed: "old" }), ["thought", "removed"]);
  assert.deepEqual(invalidAgentConfigIDs(options, { thought: "high", guard: false }), []);
  assert.deepEqual(invalidAgentConfigIDs(options, { thought: false, guard: "false" }), ["thought", "guard"]);
});

test("失效 thinking 草稿有明确反馈和逐项撤回，即使滑块已停在默认档", () => {
  const backend = "acp:antigravity", id = "thought_level";
  const option = { id, name: "Thinking Level", type: "select", current_value: "high", options: [{ value: "low", name: "Low" }, { value: "high", name: "High" }] };
  for (const source of ["candidate", "confirmed"]) {
    const config = { source, options: [{ ...option, current_value: source === "candidate" ? null : "high" }], choices: { [id]: "xhigh" },
      invalidDraftIDs: [id], draftValues: { [id]: "xhigh" }, editable: true, change: assert.fail, resetDraft: assert.fail, retry: assert.fail };
    const html = render(h(AgentThinkingControls, { config, backend, t, onError: assert.fail }));
    assert.match(html, /role="alert">Thinking Level: Unknown: xhigh/);
    assert.doesNotMatch(html, />Clear selection<\/button>/);
    assert.match(html, source === "candidate" ? /max="2"[^>]*value="0"/ : /max="1"[^>]*value="1"/);
  }
});

test("模型菜单没有专门恢复行，冷目录仍能正常选择 Agent", () => {
  const backend = "acp:antigravity";
  const model = { id: "model", name: "Model", category: "model", type: "select", current_value: null,
    options: [{ value: "gemini", name: "Gemini" }] };
  const agents = [{ backend, enabled: true, installed: true, catalog: { models: [] } }];
  for (const source of ["candidate", "confirmed", "unavailable"]) {
    for (const options of [[], [{ ...model, current_value: source === "confirmed" ? "gemini" : null }]]) {
      const config = { source, options, choices: {}, draftIDs: ["removed-model"], staleDraft: true, editable: source !== "unavailable",
        change: assert.fail, resetDraft: assert.fail, retry: assert.fail };
      const html = render(h(AgentModelMenu, { agents, selection: { backend, model: "", effort: "" }, agentConfig: config, t, onChange: assert.fail }));
      assert.equal((html.match(/<span>Agent default<\/span>/g) || []).length, !options.length || source === 'candidate' ? 1 : 0, source);
      assert.doesNotMatch(html, /Agent settings changed|role="alert"|>Clear selection</);
      if (options.length) assert.match(html, /role="radio"[^>]*><span>Gemini<\/span>/);
      else assert.match(html, /aria-pressed="true"><span>Agent default<\/span>/);
      const blocked = render(h(AgentModelControls, { config: { ...config, saving: true }, backend, t, onError: assert.fail }));
      assert.doesNotMatch(blocked, />Clear selection</);
      assert.doesNotMatch(blocked, />Saving…<\/p>/);
      if (options.length) assert.match(blocked, source === "unavailable" ? /disabled=""/ : /aria-disabled="true"/);
    }
  }
});

const thoughtChoices = [
  { value: "budget-z", name: "Quick pass" },
  { value: "budget-a", name: "Deep review" },
  { value: "budget-m", name: "Full analysis" },
];

test("thinking select 使用真实 name/value/目录顺序，未知与候选不假选第一级", () => {
  const backend = "acp:antigravity";
  const option = { id: "thought_level", name: "Thinking depth", type: "select", current_value: "budget-a", options: thoughtChoices };
  const controls = { source: "confirmed", options: [option], choices: {}, editable: true, change: assert.fail, resetDraft: assert.fail, retry: assert.fail };
  const html = render(h(AgentThinkingControls, { config: controls, backend, t, onError: assert.fail }));
  assert.match(html, /aria-label="Thinking depth" aria-valuetext="Deep review"/);
  assert.match(html, /max="2"[^>]*value="1"/);
  assert.match(html, /<span>Quick pass<\/span><span>Full analysis<\/span>/);
  assert.doesNotMatch(html, /Low|Medium|High|Maximum|radiogroup|Clear selection/);
  const draft = render(h(AgentThinkingControls, { config: { ...controls, choices: { thought_level: "budget-m" } }, backend, t, onError: assert.fail }));
  assert.match(draft, /title="Confirmed: Deep review"/);
  assert.match(draft, /aria-valuetext="Full analysis"/);
  assert.match(draft, /max="2"[^>]*value="2"/);
  assert.doesNotMatch(draft, />Clear selection<\/button>/);
  for (const flags of [{ saving: true }, { editable: false }]) {
    const blocked = render(h(AgentThinkingControls, { config: { ...controls, choices: { thought_level: "budget-m" }, ...flags }, backend, t, onError: assert.fail }));
    assert.doesNotMatch(blocked, /Clear selection/);
    assert.match(blocked, /type="range"[^>]*disabled=""/);
  }
  const stale = render(h(AgentThinkingControls, { config: { ...controls, choices: { thought_level: "budget-m" }, staleDraft: true }, backend, t, onError: assert.fail }));
  assert.doesNotMatch(stale, /Clear selection/);
  const candidate = { ...controls, source: "candidate", options: [{ ...option, current_value: null }] };
  const unselected = render(h(AgentThinkingControls, { config: candidate, backend, t, onError: assert.fail }));
  assert.match(unselected, /aria-label="Thinking depth" aria-valuetext="Agent default"/);
  assert.match(unselected, /max="3"[^>]*value="0"/);
  assert.match(unselected, /<span>Agent default<\/span><span>Full analysis<\/span>/);
  assert.doesNotMatch(unselected, /radiogroup|Clear selection/);
  const selected = render(h(AgentThinkingControls, { config: { ...candidate, choices: { thought_level: "budget-m" } }, backend, t, onError: assert.fail }));
  assert.match(selected, /max="3"[^>]*value="3"/);
  assert.match(selected, /aria-valuetext="Full analysis"/);
  assert.doesNotMatch(selected, /radiogroup|Clear selection/);
  const fallback = render(h(AgentThinkingControls, { config: { ...controls, options: [{ ...option, current_value: "unlisted" }] }, backend, t, onError: assert.fail }));
  assert.doesNotMatch(fallback, /type="range"/);
  assert.match(fallback, /role="radiogroup" aria-label="Thinking depth"/);
  assert.doesNotMatch(fallback, /aria-checked="true"[^>]*><span>Quick pass/);
  assert.match(fallback, /Unknown: unlisted/);
  const singleton = render(h(AgentThinkingControls, { config: { ...controls, options: [{ ...option, options: [thoughtChoices[1]] }] }, backend, t, onError: assert.fail }));
  assert.doesNotMatch(singleton, /type="range"/);
  assert.match(singleton, /aria-checked="true" class="agent-model-option selected"[^>]*><span>Deep review/);
  const grouped = render(h(AgentThinkingControls, { config: { ...controls, options: [{ ...option, options: thoughtChoices.map((choice, index) => ({ ...choice, group: index ? "Review" : "Quick" })) }] }, backend, t, onError: assert.fail }));
  assert.doesNotMatch(grouped, /type="range"/);
  assert.match(grouped, /role="group" aria-label="Quick"/);
  assert.match(grouped, /role="group" aria-label="Review"/);
  const agents = [{ backend, enabled: true, installed: true, catalog: { models: [] } }];
  const menu = render(h(AgentModelMenu, { agents, selection: { backend, model: "", effort: "" }, agentConfig: controls, t, onChange: assert.fail }));
  assert.match(menu, /agent-model-option selected[^>]*aria-pressed="true"/);
  assert.match(menu, /Agent default/);
  const emptyModel = render(h(AgentModelMenu, { agents, selection: { backend, model: "", effort: "" }, agentConfig: { ...controls, source: "candidate", options: [{ ...option, current_value: null }, { id: "model", name: "Empty models", type: "select", current_value: null, options: [] }] }, t, onChange: assert.fail }));
  assert.match(emptyModel, /agent-model-option selected[^>]*aria-pressed="true"/);
  assert.doesNotMatch(emptyModel, /radiogroup" aria-label="Empty models"/);
  assert.equal(agentConfigModelLabel({ ...controls, options: [{ ...option, id: "model", current_value: "unlisted" }] }, t, backend), "Unknown: unlisted");
});

test("Agent 状态与后台审批在旧服务端 metadata 缺失时保留，在新状态时替换", () => {
  const previous = { id: "chat", updated_at: 1, turns: [], agent_state: { ...state, pending_approval: { id: "approval" } } };
  const legacy = reconcileMetadata(previous, { id: "chat", updated_at: 2 });
  assert.equal(legacy.agent_state.pending_approval.id, "approval");
  const next = reconcileMetadata(legacy, { id: "chat", updated_at: 3, agent_state: state });
  assert.equal(next.agent_state, state);
  assert.equal(next.agent_state.pending_approval, undefined);
});

test("TurnWorkSummary 解析 Antigravity 模型与思考等级名称并在无目录时原样回退", () => {
  const zh = translator("zh-CN");
  const options = [
    { id: "model", name: "Model", type: "select", current_value: "MODEL_PLACEHOLDER_M37", options: [{ value: "MODEL_PLACEHOLDER_M37", name: "Gemini Helium" }] },
    { id: "thought_level", name: "Thinking", category: "other", type: "select", current_value: "THOUGHT_HIGH", options: [{ value: "THOUGHT_HIGH", name: "Deep think" }] },
  ];
  const turn = { id: "t1", backend: "acp:antigravity", status: "completed", started_at: 1000, finished_at: 6000, model: "MODEL_PLACEHOLDER_M37", reasoning_effort: "THOUGHT_HIGH" };
  const named = render(h(TurnWorkSummary, { turn, configOptions: options, t: zh, answered: true }));
  assert.match(named, /Antigravity · Gemini Helium · Deep think/);
  const localized = render(h(TurnWorkSummary, { turn: { ...turn, reasoning_effort: "high" }, configOptions: options, t: zh, answered: true }));
  assert.match(localized, /Antigravity · Gemini Helium · 高/);
  const fallback = render(h(TurnWorkSummary, { turn: { ...turn, model: "gemini-helium", reasoning_effort: "high" }, t: zh, answered: true }));
  assert.match(fallback, /Antigravity · gemini-helium · 高/);
});
