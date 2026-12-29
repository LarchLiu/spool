import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { createTestViteServer } from "./vite-fixture.mjs";

const backend = "acp:antigravity";
const capabilities = { commands: true, config: true, config_catalog: true, library_mcp: true };
const options = [{ id: "model", name: "Agent model", category: "model", type: "select", current_value: null,
  options: [{ value: "alpha", name: "Alpha" }, { value: "beta", name: "Beta" }] }];
const nativeCommands = [{ name: "plan", kind: "prompt", scope: "native", description: "Plan task" }];
const state = { status: "ready", connected: true, capabilities, commands_revision: "ready",
  config_options: options.map(option => ({ ...option, current_value: "beta" })) };
const chat = id => ({ id, project_id: "project", backend, title: "Chat " + id, status: "ready", updated_at: 1,
  can_edit: true, can_control: true, can_delete: true, origin_kind: "user", turns: [], transcript: { parts: [] } });

function deferred() {
  let resolve;
  const promise = new Promise(done => resolve = done);
  return { promise, resolve };
}

async function fixture(context, browser, origin, initial = []) {
  const page = await browser.newPage({ locale: "en-US", viewport: { width: 1200, height: 900 } });
  page.setDefaultTimeout(8_000);
  const requests = [], errors = [], prepares = [], chats = new Map(initial.map(value => [value.id, value])), ready = new Set();
  const prepareWaiters = new Set();
  const waitForPrepare = count => new Promise((resolve, reject) => {
    const check = () => { if (prepares.length >= count) { clearTimeout(timer); prepareWaiters.delete(check); resolve(); } };
    const timer = setTimeout(() => { prepareWaiters.delete(check); reject(new Error(`Prepare ${count} did not reach the HTTP fixture`)); }, 8_000);
    prepareWaiters.add(check); check();
  });
  let failCreate = false, failPrepare = false, hold = false, adoptedCatalogFailure = "";
  page.on("pageerror", error => errors.push(error.message));
  await page.routeWebSocket("**/api/events?*", () => {});
  context.after(async () => { for (const request of prepares) request.gate.resolve(); await page.close(); });
  await page.route("**/api/**", async route => {
    const request = route.request(), url = new URL(request.url()), path = url.pathname, method = request.method();
    const body = method === "GET" || method === "HEAD" ? undefined :
      request.headers()["content-type"]?.includes("application/json") ? request.postDataJSON() : request.postData();
    requests.push({ path, method, ...(body !== undefined ? { body } : {}) });
    let result = {}, status = 200;
    if (method === "POST" && path === "/api/chats") {
      if (failCreate) { status = 503; result = { error: "Creation unavailable" }; }
      else { result = chat("created"); chats.set(result.id, result); }
    } else if (method === "POST" && path.endsWith("/agent")) {
      const id = path.split("/")[3], gate = deferred(), failure = failPrepare;
      prepares.push({ id, gate });
      for (const notify of prepareWaiters) notify();
      if (hold) await gate.promise;
      if (failure) { status = 503; result = { error: "Preparation unavailable" }; }
      else { result = state; ready.add(id); chats.set(id, { ...chats.get(id), agent_state: state }); }
    } else if (path.endsWith("/messages") && method === "POST") result = chats.get(path.split("/")[3]);
    else if (path.endsWith("/events")) return route.fulfill({ contentType: "text/event-stream", body: "" }).catch(() => {});
    else if (path === "/api/version") result = { version: "test" };
    else if (path === "/api/me") result = { user: { id: "owner", nickname: "Owner" }, csrf: "fixture" };
    else if (path === "/api/navigation") result = { projects: [{ id: "project", name: "Project", can_create: true, archived: false }], chats: [...chats.values()], sidebar: {} };
    else if (path === "/api/agents") result = [{ backend, enabled: true, installed: true, version: "test", capabilities, catalog: { models: [], commands: [] } }];
    else if (path === "/api/profiles") result = { revision: 1, people: [] };
    else if (path === "/api/agents/config") {
      if (url.searchParams.get("chat_id") === "created" && adoptedCatalogFailure) {
        if (adoptedCatalogFailure === "unavailable") result = { source: "unavailable", config_options: [] };
        else { status = 503; result = { error: "Configuration unavailable" }; }
      } else result = { source: "candidate", scope: "models", config_options: options };
    }
    else if (path === "/api/permissions") {
      const known = ready.has(url.searchParams.get("chat_id"));
      result = { backend, modes: [], commandSource: "native", commands_ready: known, commands: known ? nativeCommands : [],
        library: { version: 1, mcps: [], default_mcp_ids: [], selected_mcp_ids: [] } };
    } else if (/^\/api\/chats\/[^/]+$/.test(path)) result = chats.get(path.split("/")[3]);
    else if (path.endsWith("/workspace")) result = { path: "/fixture", kind: "main", available: true, workspaces: [] };
    else if (path.endsWith("/files")) result = { path: ".", entries: [] };
    else if (path === "/api/federation/agents" || /\/(?:online|people|federation|remote-agents|commands|kanban-items)$/.test(path)) result = [];
    await route.fulfill({ status, contentType: "application/json", body: JSON.stringify(result) }).catch(() => {});
  });
  await page.goto(origin + (initial.length ? "/?chat=" + initial[0].id : "/"));
  if (!initial.length) await page.getByRole("main").getByRole("button", { name: "New chat in Project", exact: true }).click();
  const editor = page.locator("#chat-message");
  await editor.waitFor();
  return { page, editor, requests, errors, prepares, ready, waitForPrepare,
    configure: patch => { if ("failCreate" in patch) failCreate = patch.failCreate;
      if ("failPrepare" in patch) failPrepare = patch.failPrepare; if ("hold" in patch) hold = patch.hold;
      if ("adoptedCatalogFailure" in patch) adoptedCatalogFailure = patch.adoptedCatalogFailure; } };
}

async function openChat(page, id) {
  const open = page.getByRole("button", { name: "Open sidebar", exact: true });
  if (await open.count()) await open.click();
  await page.locator(".nav-chat-open").filter({ hasText: "Chat " + id }).first().click();
  await page.getByRole("button", { name: "Chat options: Chat " + id, exact: true }).waitFor();
}

const writes = requests => requests.filter(request => request.method === "POST" && request.path !== "/api/federation/agents");

test("真实 ACP composer 按需准备草稿并隔离迟到请求", {
  timeout: 120_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  requireRunTemp();
  const server = await createTestViteServer(context, {
    root: fileURLToPath(new URL("..", import.meta.url)), configFile: false, logLevel: "error",
    server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" },
  });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
  context.after(() => browser.close());
  const origin = `http://127.0.0.1:${server.httpServer.address().port}`;

  await context.test("草稿首条原生命令不需要普通消息，接管保留模型、文本和选区", async check => {
    const f = await fixture(check, browser, origin);
    f.configure({ hold: true });
    await f.page.getByRole("button", { name: "Choose agent and model", exact: true }).click();
    await f.page.getByRole("radio", { name: "Beta", exact: true }).click();
    await f.page.keyboard.press("Escape");
    assert.deepEqual(writes(f.requests), []);
    await f.editor.fill("/ Keep this unsent draft");
    await f.editor.evaluate(input => input.setSelectionRange(2, 6));
    await f.page.waitForFunction(() => document.querySelector('[aria-label="Chat options: Chat created"]') !== null);
    await f.page.getByRole("status").filter({ hasText: "Loading agent commands…" }).waitFor();
    assert.deepEqual(writes(f.requests), [
      { method: "POST", path: "/api/chats", body: { project_id: "project", backend } },
      { method: "POST", path: "/api/chats/created/agent", body: { config_options: { model: "beta" } } },
    ]);
    assert.equal(await f.editor.inputValue(), "/ Keep this unsent draft");
    assert.deepEqual(await f.editor.evaluate(input => [input.selectionStart, input.selectionEnd]), [2, 6]);
    assert.equal(await f.page.getByRole("button", { name: "Send message", exact: true }).isDisabled(), true);
    f.prepares[0].gate.resolve();
    await f.page.locator('[data-command="plan"]').waitFor();
    assert.equal(await f.editor.inputValue(), "/ Keep this unsent draft");
    assert.deepEqual(await f.editor.evaluate(input => [input.selectionStart, input.selectionEnd]), [2, 6]);
    await f.editor.fill("/plan first task");
    await f.editor.press("Escape");
    const sent = f.page.waitForRequest(request => new URL(request.url()).pathname.endsWith("/messages"));
    await f.page.getByRole("button", { name: "Send message", exact: true }).click();
    await sent;
    assert.equal(writes(f.requests).filter(request => request.path.endsWith("/messages")).length, 1);
    assert.deepEqual(f.errors, []);
  });

  for (const failure of ["create", "prepare"]) await context.test(`${failure} 失败后显式重试，不重复已成功创建的聊天`, async check => {
    const f = await fixture(check, browser, origin);
    await f.page.getByRole("button", { name: "Choose agent and model", exact: true }).click();
    await f.page.getByRole("radio", { name: "Beta", exact: true }).click();
    await f.page.keyboard.press("Escape");
    f.configure({ failCreate: failure === "create", failPrepare: failure === "prepare" });
    await f.editor.fill("/");
    const retry = f.page.getByRole("listbox", { name: "Chat commands", exact: true }).getByRole("option", { name: "Retry", exact: true });
    await retry.waitFor();
    assert.equal(await f.editor.inputValue(), "/");
    assert.equal(writes(f.requests).filter(request => request.path === "/api/chats").length, 1);
    f.configure({ failCreate: false, failPrepare: false });
    await retry.click();
    await f.page.locator('[data-command="plan"]').waitFor();
    assert.equal(writes(f.requests).filter(request => request.path === "/api/chats").length, failure === "create" ? 2 : 1);
    assert.equal(writes(f.requests).filter(request => request.path.endsWith("/agent")).length, failure === "prepare" ? 2 : 1);
    for (const request of writes(f.requests).filter(request => request.path.endsWith("/agent")))
      assert.deepEqual(request.body, { config_options: { model: "beta" } }, "准备失败不丢弃已验证的模型草稿");
    assert.equal(writes(f.requests).some(request => request.path.endsWith("/messages")), false);
    assert.equal(await f.editor.inputValue(), "/");
    assert.deepEqual(f.errors, []);
  });

  for (const failure of ["error", "unavailable"]) await context.test(`接管后的配置目录 ${failure} 不阻塞显式重试已验证模型`, async check => {
    const f = await fixture(check, browser, origin);
    await f.page.getByRole("button", { name: "Choose agent and model", exact: true }).click();
    await f.page.getByRole("radio", { name: "Beta", exact: true }).click();
    await f.page.keyboard.press("Escape");
    f.configure({ failPrepare: true, adoptedCatalogFailure: failure });
    const catalog = f.page.waitForResponse(response => {
      const url = new URL(response.url());
      return url.pathname === "/api/agents/config" && url.searchParams.get("chat_id") === "created";
    });
    await f.editor.fill("/ Preserve this draft");
    await catalog;
    const retry = f.page.getByRole("listbox", { name: "Chat commands", exact: true }).getByRole("option", { name: "Retry", exact: true });
    await retry.waitFor();
    f.configure({ failPrepare: false });
    await retry.click();
    await f.page.locator('[data-command="plan"]').waitFor();
    const prepared = writes(f.requests).filter(request => request.path.endsWith("/agent"));
    assert.equal(prepared.length, 2);
    for (const request of prepared) assert.deepEqual(request.body, { config_options: { model: "beta" } });
    assert.equal(writes(f.requests).filter(request => request.path === "/api/chats").length, 1);
    assert.equal(writes(f.requests).some(request => request.path.endsWith("/messages")), false);
    assert.equal(await f.editor.inputValue(), "/ Preserve this draft");
    assert.deepEqual(f.errors, []);
  });

  await context.test("Wiki、MCP 和 Library 专用输入不创建或准备原生会话", async check => {
    const f = await fixture(check, browser, origin);
    for (const text of ["/wiki", "/mcps", "/library:checks"]) {
      await f.editor.fill(text);
      await f.page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
      assert.equal(await f.editor.inputValue(), text);
    }
    assert.deepEqual(writes(f.requests), []);
    assert.deepEqual(f.errors, []);
  });

  await context.test("同一聊天的新 Prepare 不被旧请求 finally 提前解除", async check => {
    const f = await fixture(check, browser, origin, [chat("a"), chat("b")]);
    f.configure({ hold: true });
    let preparing = f.page.waitForRequest(request => request.method() === "POST" && new URL(request.url()).pathname === "/api/chats/a/agent");
    await f.editor.fill("/"); await preparing;
    await openChat(f.page, "b");
    preparing = f.page.waitForRequest(request => request.method() === "POST" && new URL(request.url()).pathname === "/api/chats/b/agent");
    await f.editor.fill("/"); await preparing;
    preparing = f.page.waitForRequest(request => request.method() === "POST" && new URL(request.url()).pathname === "/api/chats/a/agent");
    await openChat(f.page, "a"); await preparing; await f.waitForPrepare(3);
    assert.equal(f.prepares.length, 3);
    const completed = f.page.waitForResponse(response => new URL(response.url()).pathname === "/api/chats/a/agent");
    f.prepares[0].gate.resolve(); await completed;
    await f.page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    await f.page.getByRole("status").filter({ hasText: "Loading agent commands…" }).waitFor();
    assert.equal(await f.page.getByRole("button", { name: "Send message", exact: true }).isDisabled(), true);
    f.prepares[2].gate.resolve();
    await f.page.locator('[data-command="plan"]').waitFor();
    assert.deepEqual(f.errors, []);
  });

  for (const failure of [false, true]) await context.test(`切换聊天后 Prepare ${failure ? "失败" : "成功"}仍结束旧 pending，不更新当前聊天`, async check => {
    const f = await fixture(check, browser, origin, [chat("a"), chat("b")]);
    f.configure({ hold: true, failPrepare: failure });
    const preparing = f.page.waitForRequest(request => request.method() === "POST" && new URL(request.url()).pathname === "/api/chats/a/agent");
    await f.editor.fill("/");
    await preparing;
    await f.page.getByRole("status").filter({ hasText: "Loading agent commands…" }).waitFor();
    await f.waitForPrepare(1);
    assert.equal(f.prepares.length, 1);
    await openChat(f.page, "b");
    assert.equal(await f.editor.inputValue(), "");
    // 成功响应只修改服务端夹具；返回 A 时仍应从原有目录显式重试。
    const completed = f.page.waitForResponse(response => new URL(response.url()).pathname === "/api/chats/a/agent");
    f.prepares[0].gate.resolve();
    await completed;
    f.ready.delete("a");
    await openChat(f.page, "a");
    const retry = f.page.getByRole("listbox", { name: "Chat commands", exact: true }).getByRole("option", { name: "Retry", exact: true });
    await retry.waitFor();
    assert.equal(await retry.isEnabled(), true);
    assert.equal(await f.editor.inputValue(), "/");
    f.configure({ hold: false, failPrepare: false });
    await retry.click();
    await f.page.locator('[data-command="plan"]').waitFor();
    assert.equal(f.prepares.length, 2);
    assert.deepEqual(f.errors, []);
  });

  await context.test("手动 Prepare agent 透传并清理未发送的 ACP 配置草稿", async check => {
    const f = await fixture(check, browser, origin, [chat("a")]);
    f.configure({ hold: true });
    await f.editor.fill("follow up");
    await f.page.getByRole("button", { name: "Choose agent and model", exact: true }).click();
    await f.page.getByRole("radio", { name: "Beta", exact: true }).click();
    await f.page.keyboard.press("Escape");
    assert.deepEqual(writes(f.requests), []);
    const prepared = f.page.waitForResponse(response => response.request().method() === "POST"
      && new URL(response.url()).pathname === "/api/chats/a/agent" && response.status() === 200);
    await f.page.getByRole("button", { name: "Chat options: Chat a", exact: true }).click();
    await f.page.getByRole("menuitem", { name: /Prepare agent/ }).click();
    await f.waitForPrepare(1);
    await f.page.waitForFunction(() => document.querySelector('button[aria-label="Send message"]')?.disabled === true);
    assert.equal(writes(f.requests).some(request => request.path.endsWith("/messages")), false);
    f.prepares[0].gate.resolve();
    await prepared;
    assert.deepEqual(writes(f.requests), [
      { method: "POST", path: "/api/chats/a/agent", body: { config_options: { model: "beta" } } },
    ]);
    await f.editor.fill("follow up");
    const sent = f.page.waitForRequest(request => request.method() === "POST" && new URL(request.url()).pathname === "/api/chats/a/messages");
    await f.page.getByRole("button", { name: "Send message", exact: true }).click();
    const messageRequest = await sent;
    assert.equal("config_options" in messageRequest.postDataJSON(), false);
    assert.deepEqual(f.errors, []);
  });
});
