import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { createTestViteServer } from "./vite-fixture.mjs";

const backend = "deepseek-harness";
const chatPath = "/api/chats/dsh-chat";
const workspacePath = "/fixture/created-chat";
const capabilities = { config: true, config_catalog: true, commands: true, native_skills: true };
const configOptions = [{
  id: "model", name: "Agent model", category: "model", type: "select", current_value: null,
  options: [{ value: "alpha", name: "Alpha" }, { value: "beta", name: "Beta" }],
}];
const commands = [
  { name: "plan", description: "Toggle native plan mode", builtin: true, kind: "control", scope: "native", argumentHint: "[off]" },
  { name: "inspect-project", displayName: "Inspect project", description: "Inspect project health", builtin: false, kind: "skill", scope: "native" },
];

function deferred() {
  let resolve;
  const promise = new Promise(done => { resolve = done; });
  return { promise, resolve };
}

// 与 acp-agent.test.mjs 一样加载真实 index/Main；只在 HTTP 边界替换服务端，
// composer、模型草稿、按需自动准备和原生目录读取均使用生产实现。
test("真实 DSH Main/composer 首次打开斜杠菜单自动准备，刷新完整身份后加载命令并保留草稿", {
  timeout: 90_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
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

  for (const scenario of [
    { name: "完整身份先到，首次 workspace 随后补全", workspaceFirst: false },
    { name: "首次 workspace 在 Agent 返回前从未知补全为真实目录", workspaceFirst: true },
    { name: "自动准备失败后修改模型：显式重试复用 chat 并采用最新草稿", workspaceFirst: false, retryPrepare: true },
  ]) await context.test(scenario.name, async check => {
    const page = await browser.newPage({ locale: "en-US" });
    page.setDefaultTimeout(8_000);
    const agent = deferred(), identity = deferred(), workspace = deferred();
    check.after(async () => {
      agent.resolve(); identity.resolve(); workspace.resolve();
      await page.close();
    });
    const requests = [], errors = [], unexpectedWrites = [];
    page.on("pageerror", error => errors.push(error.message));
    let created = false, prepared = false, identityRead = false, prepareCount = 0;
    let current = {
      id: "dsh-chat", project_id: "project", backend, title: "DSH chat", status: "ready", updated_at: 1,
      origin_kind: "user", can_control: true, can_edit: true, can_delete: true,
      turns: [], transcript: { parts: [] },
    };
    let state = { status: "ready", connected: true, capabilities,
      config_options: configOptions.map(option => ({ ...option, current_value: "beta" })) };
    await page.routeWebSocket("**/api/events?*", () => {});
    await page.route("**/api/**", async route => {
      const request = route.request(), url = new URL(request.url()), path = url.pathname, method = request.method();
      const body = method === "GET" || method === "HEAD" ? undefined :
        request.headers()["content-type"]?.includes("application/json") ? request.postDataJSON() : request.postData();
      // Federation 的 servers/calls 是既有 POST 只读查询，不是聊天写操作。
      const directoryRead = method === "POST" && path === "/api/federation/agents" &&
        ["servers", "calls"].includes(body?.operation) && typeof body.origin_chat === "string" && Object.keys(body).length === 2;
      requests.push({ method, path, params: Object.fromEntries(url.searchParams), ...(body !== undefined ? { body } : {}),
        ...(directoryRead ? { directoryRead: true } : {}) });
      let result = {};
      if (directoryRead) result = [];
      else if (method !== "GET" && method !== "HEAD") {
        if (method === "POST" && path === "/api/chats") {
          created = true; result = current;
        } else if (method === "POST" && path === chatPath + "/agent") {
          const attempt = ++prepareCount;
          await agent.promise;
          if (scenario.retryPrepare && attempt === 1)
            return route.fulfill({ status: 503, json: { error: "Preparation unavailable" } });
          state = { ...state, config_options: configOptions.map(option => ({ ...option, current_value: body.config_options?.model || "alpha" })) };
          prepared = true; result = state;
        } else {
          unexpectedWrites.push({ method, path, body });
          return route.fulfill({ status: 400, contentType: "application/json", body: JSON.stringify({ error: "Unexpected fixture write" }) });
        }
      } else if (path.endsWith("/events")) {
        return route.fulfill({ contentType: "text/event-stream", body: "event: snapshot\ndata: " + JSON.stringify(current) + "\n\n" });
      } else if (path === "/api/version") result = { version: "test" };
      else if (path === "/api/me") result = { user: { id: "owner", nickname: "Owner" }, csrf: "fixture" };
      else if (path === "/api/navigation") result = { projects: [{ id: "project", name: "Project", archived: false, can_create: true }], chats: created ? [current] : [], sidebar: {} };
      else if (path === "/api/agents") result = [{ backend, enabled: true, installed: true, version: "test", capabilities,
        catalog: { models: [], commands: [{ ...commands[1], name: "global-only", displayName: "Global only" }] } }];
      else if (path === "/api/profiles") result = { revision: 1, people: [] };
      else if (path === "/api/agents/config") result = { source: "candidate", scope: "same-model-directory", config_options: configOptions };
      else if (path === chatPath) {
        if (prepared) {
          await identity.promise;
          identityRead = true;
          current = { ...current, agent_state: state, native_history: { source_id: "dsh-native-session", version: "v1", status: "available" } };
        }
        result = current;
      } else if (path === chatPath + "/workspace") {
        await workspace.promise;
        result = { path: workspacePath, branch: "main", kind: "main", available: true, workspaces: [] };
      } else if (path === "/api/permissions") result = {
        backend, modes: [], commandSource: "native", commands: identityRead ? commands : [],
      };
      else if (path.endsWith("/files")) result = { path: ".", entries: [] };
      else if (path === "/api/federation/agents" || /\/(?:online|people|federation|remote-agents|commands|kanban-items)$/.test(path)) result = [];
      await route.fulfill({ contentType: "application/json", body: JSON.stringify(result) }).catch(() => {});
    });
    const writes = () => requests.filter(request => request.method !== "GET" && request.method !== "HEAD" && !request.directoryRead);
    const assertWrites = () => {
      assert.deepEqual(unexpectedWrites, [], "不允许 messages、commands、agent/config 或其他写请求");
      assert.deepEqual(writes().map(({ method, path, body }) => ({ method, path, body })), [
        { method: "POST", path: "/api/chats", body: { project_id: "project", backend } },
        { method: "POST", path: chatPath + "/agent", body: { config_options: { model: "beta" } } },
        ...(prepareCount > 1 ? [{ method: "POST", path: chatPath + "/agent", body: { config_options: { model: "alpha" } } }] : []),
      ], "仅一次 create；只有失败后显式重试才再次 prepare，选定模型通过准备请求保留");
    };

    try {
      await page.goto(origin + "/");
      await page.getByRole("main").getByRole("button", { name: "New chat in Project", exact: true }).click();
      const openFiles = page.getByRole("button", { name: "Open file sidebar", exact: true });
      if (await openFiles.count()) await openFiles.click();
      const model = page.getByRole("button", { name: "Choose agent and model", exact: true });
      await model.click();
      await page.getByRole("radio", { name: "Beta", exact: true }).click();
      await page.keyboard.press("Escape");
      const editor = page.locator("#chat-message");
      assert.deepEqual(writes(), [], "新建草稿与选模型均不写入会话");
      const menu = page.getByRole("listbox", { name: "Chat commands", exact: true });
      const prepare = menu.getByRole("option", { name: "Retry", exact: true });
      const draft = "/ Keep this unsent draft";
      const agentRequest = page.waitForRequest(request => request.method() === "POST" && new URL(request.url()).pathname === chatPath + "/agent");
      const workspaceRequest = page.waitForRequest(request => new URL(request.url()).pathname === chatPath + "/workspace");
      await editor.fill(draft);
      await editor.evaluate(input => input.setSelectionRange(2, 6));
      await Promise.all([agentRequest, workspaceRequest]);
      assertWrites();
      assert.equal(await menu.getByRole("option").count(), 1, "首次加载保留内置 Wiki，不要求用户选择准备动作");
      const wiki = menu.locator('[data-command="wiki"]');
      assert.equal(await wiki.isEnabled(), true);
      assert.equal(await menu.getByRole("status").innerText(), "Loading agent commands…");
      assert.equal(await editor.getAttribute("aria-activedescendant"), await wiki.getAttribute("id"));
      assert.equal(requests.some(request => request.path === "/api/permissions"), false, "身份确认前不读取或伪造原生目录");
      assert.equal(await editor.inputValue(), draft, "自动准备不补全或发送草稿");
      assert.deepEqual(await editor.evaluate(input => [input.selectionStart, input.selectionEnd]), [2, 6], "建聊接管保留输入光标与选择范围");
      assert.equal(await page.getByRole("button", { name: "Send message", exact: true }).isDisabled(), true, "准备期间发送按钮与事件门控保持一致");

      // 确认 Main 已采用真实 workspace（而非仅等 HTTP 返回），再放行 Agent。
      // 首次目录补全不是切换已有 worktree，不应使本次准备丢失完整身份刷新。
      const waitDirectory = () => page.waitForFunction(path =>
        [...document.querySelectorAll(".file-sidebar-header strong")].some(element => element.title === path), workspacePath);
      if (scenario.workspaceFirst) {
        workspace.resolve();
        await waitDirectory();
      }
      let identityRequest = scenario.retryPrepare ? undefined : page.waitForRequest(request => request.method() === "GET" && new URL(request.url()).pathname === chatPath);
      agent.resolve();
      if (scenario.retryPrepare) {
        await page.locator(".dismissible-error").filter({ hasText: "Preparation unavailable" }).waitFor();
        await prepare.waitFor();
        await page.waitForFunction(() => [...document.querySelectorAll('#slash-command-menu [role="option"]')]
          .some(option => option.textContent.trim() === "Retry" && !option.disabled));
        assert.equal(requests.some(request => request.path === "/api/permissions"), false);
        await model.click();
        await page.getByRole("radio", { name: "Alpha", exact: true }).click();
        await page.keyboard.press("Escape");
        await editor.fill(draft);
        await page.waitForFunction(() => [...document.querySelectorAll('#slash-command-menu [role="option"]')]
          .some(option => option.textContent.trim() === "Retry" && !option.disabled));
        identityRequest = page.waitForRequest(request => request.method() === "GET" && new URL(request.url()).pathname === chatPath);
        await prepare.click();
      }
      await identityRequest;
      await page.evaluate(() => new Promise(resolve => requestAnimationFrame(resolve)));
      assert.equal(requests.some(request => request.path === "/api/permissions"), false, "Agent 已 ready 但 full chat GET 未返回时不能读取目录");
      assert.equal(await editor.inputValue(), draft, "完整身份请求挂起时保留草稿");
      identity.resolve();
      await menu.locator('[data-command="plan"]').waitFor();
      await menu.locator('[data-command="inspect-project"]').waitFor();
      if (!scenario.workspaceFirst) {
        workspace.resolve();
        await waitDirectory();
      }
      assert.equal(identityRead, true, "POST Agent 响应不能代替完整 chat GET 中的 native_history 身份");
      const createIndex = requests.findIndex(request => request.method === "POST" && request.path === "/api/chats");
      const prepareIndex = requests.findIndex(request => request.method === "POST" && request.path === chatPath + "/agent");
      const identityIndex = requests.findIndex(request => request.method === "GET" && request.path === chatPath);
      const directories = requests.filter(request => request.path === "/api/permissions");
      assert.ok(createIndex < prepareIndex && prepareIndex < identityIndex, "create -> POST Agent -> full chat GET");
      assert.ok(directories.length > 0, "准备成功后实际读取 permissions 目录");
      for (const request of directories) {
        assert.equal(request.method, "GET");
        assert.deepEqual(request.params, { project_id: "project", backend, chat_id: "dsh-chat" });
        assert.ok(requests.indexOf(request) > identityIndex, "permissions 必须在完整身份 GET 之后");
      }
      assert.equal(await editor.inputValue(), draft, "原生目录到达和首次 workspace 补全均保留文本草稿");
      if (!scenario.retryPrepare) assert.deepEqual(await editor.evaluate(input => [input.selectionStart, input.selectionEnd, document.activeElement === input]), [2, 6, true], "完成准备后保留选择范围并归还输入焦点");
      assert.equal(await menu.locator('[data-command="global-only"], [data-command="mcps"]').count(), 0);
      assert.equal(await wiki.count(), 1);
      assert.equal(await menu.getByRole("status").count(), 0);
      await editor.press("Escape");
      await model.click();
      assert.equal(await page.getByRole("radiogroup", { name: "Agent model", exact: true }).getByRole("radio", { name: scenario.retryPrepare ? "Alpha" : "Beta", exact: true }).getAttribute("aria-checked"), "true", "准备和身份接管不清除所选模型");
      await page.keyboard.press("Escape");
      assert.equal(await editor.inputValue(), draft);
      assertWrites();
      assert.equal(await page.locator(".dismissible-error").count(), 0);
      assert.deepEqual(errors, []);
    } catch (error) {
      throw new Error(`${scenario.name}\n${JSON.stringify({ prepared, identityRead, requests, errors, body: await page.locator("body").innerText() }, null, 2)}`, { cause: error });
    }
  });
});

test("真实 Main 的 Library-only 草稿浏览零写入，随后原生准备保留 MCP override 与显式空选择", {
  timeout: 60_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  requireRunTemp();
  const server = await createTestViteServer(context, { root: fileURLToPath(new URL("..", import.meta.url)), configFile: false,
    logLevel: "error", server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" } });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
  context.after(() => browser.close());
  const librarySkill = { name: "library:audit", displayName: "Audit", description: "Audit guide", kind: "skill", scope: "library" };
  const bridge = { ...capabilities, library_mcp: true, library_stdio: true, library_skills: true };
  for (const ids of [[], ["extra"]]) await context.test(JSON.stringify(ids), async check => {
    const page = await browser.newPage({ locale: "en" });
    page.setDefaultTimeout(6000);
    check.after(() => page.close());
    const writes = [], errors = [];
    let created = false, prepared = false;
    let current = { id: "dsh-chat", project_id: "project", backend, title: "Library draft", status: "ready", updated_at: 1,
      origin_kind: "user", can_control: true, can_edit: true, turns: [], transcript: { parts: [] } };
    page.on("pageerror", error => errors.push(error.message));
    await page.routeWebSocket("**/api/events?*", () => {});
    await page.route("**/api/**", async route => {
      const request = route.request(), path = new URL(request.url()).pathname;
      const body = request.method() === "POST" ? request.postDataJSON() : undefined;
      let value = {};
      if (path === "/api/federation/agents") value = [];
      else if (request.method() !== "GET") {
        writes.push({ path, body });
        if (path === "/api/chats") {
          created = true; current = { ...current, library_mcp_selection: { ids: body.library_mcp_ids } }; value = current;
        } else if (path === chatPath + "/agent") {
          prepared = true; value = { status: "ready", connected: true, capabilities: bridge };
        } else return route.fulfill({ status: 400, json: { error: "Unexpected write" } });
      } else if (path.endsWith("/events")) return route.fulfill({ contentType: "text/event-stream", body: "event: snapshot\ndata: " + JSON.stringify(current) + "\n\n" });
      else if (path === "/api/version") value = { version: "test" };
      else if (path === "/api/me") value = { user: { id: "owner", nickname: "Owner" }, csrf: "fixture" };
      else if (path === "/api/navigation") value = { projects: [{ id: "project", name: "Project", can_create: true }], chats: created ? [current] : [], sidebar: {} };
      else if (path === "/api/agents") value = [{ backend, enabled: true, installed: true, version: "test", capabilities: bridge, catalog: { models: [] } }];
      else if (path === "/api/profiles") value = { revision: 1, people: [] };
      else if (path === "/api/agents/config") value = { source: "candidate", config_options: [] };
      else if (path === chatPath) value = current = { ...current, agent_state: { status: "ready", connected: true, capabilities: bridge },
        native_history: { source_id: "native", status: "available" } };
      else if (path === "/api/permissions") value = { backend, commandSource: "native", modes: [], commands_ready: prepared,
        commands: [...(prepared ? commands : []), librarySkill], library: { version: 1,
          mcps: ["project", "extra"].map(id => ({ id, name: id, kind: "mcp", enabled: true, transport: "http" })),
          default_mcp_ids: ["project"], selected_mcp_ids: current.library_mcp_selection?.ids ?? ["project"] } };
      else if (path.endsWith("/workspace")) value = { path: "/fixture", available: true, kind: "main", workspaces: [] };
      else if (path.endsWith("/files")) value = { path: ".", entries: [] };
      else if (/\/(online|people|commands|kanban-items)$/.test(path)) value = [];
      await route.fulfill({ json: value }).catch(() => {});
    });
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/`);
    await page.getByRole("main").getByRole("button", { name: "New chat in Project", exact: true }).click();
    const editor = page.locator("#chat-message");
    await editor.fill("/library:audit");
    await page.locator('[data-command="library:audit"]').waitFor();
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    assert.deepEqual(writes, [], "Library Skill 浏览不能创建或准备 chat");
    await editor.fill("/mcps");
    await page.locator('[data-command="mcps"]').click();
    const menu = page.getByRole("listbox", { name: "MCPs", exact: true });
    const project = menu.locator('[data-command="library-mcp:project"]');
    assert.equal(await project.getAttribute("aria-selected"), "true");
    await project.click();
    if (ids.length) await menu.locator('[data-command="library-mcp:extra"]').click();
    await menu.getByRole("button", { name: "Done", exact: true }).click();
    assert.deepEqual(writes, [], "MCP 子菜单修改草稿不能发写请求");
    await editor.fill("/plan");
    await page.locator('[data-command="plan"]').waitFor();
    assert.deepEqual(writes, [{ path: "/api/chats", body: { project_id: "project", backend, library_mcp_ids: ids } },
      { path: chatPath + "/agent", body: {} }]);
    assert.equal(await editor.inputValue(), "/plan");
    assert.deepEqual(errors, []);
  });
});
