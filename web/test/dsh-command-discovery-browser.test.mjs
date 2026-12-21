import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { createTestViteServer } from "./vite-fixture.mjs";

const backend = "deepseek-harness";
const caps = { config: true, config_catalog: true, commands: true, native_skills: true };
const plan = { name: "plan", description: "Native plan", builtin: true, kind: "control", scope: "native", argumentHint: "[off]" };
const permission = { name: "permission", displayName: "Permission preset", description: "Switch the permission preset (sandbox mode + approval policy)", builtin: true, kind: "control", scope: "native", argumentHint: "[preset]", argumentPolicy: "optional_token" };
const feedback = { name: "feedback", displayName: "Feedback", description: "Record feedback about this session", builtin: true, kind: "control", scope: "native", argumentHint: "<text>", argumentPolicy: "required_text" };
const skill = { name: "inspect-project", description: "Inspect project", kind: "skill", scope: "native" };
const localized = {
  "zh-CN": { menu: "聊天指令", permission: "权限预设", feedback: "反馈", hint: "[预设]", description: "查看或切换权限预设（沙箱模式与审批策略）", feedbackDescription: "记录当前会话的反馈" },
  en: { menu: "Chat commands", permission: "Permission preset", feedback: "Feedback", hint: "[preset]", description: "View or switch the permission preset (sandbox mode + approval policy)", feedbackDescription: "Record feedback about this session" },
  ja: { menu: "チャットコマンド", permission: "権限プリセット", feedback: "フィードバック", hint: "[プリセット]", description: "権限プリセットを確認・切り替え（サンドボックスモードと承認ポリシー）", feedbackDescription: "このセッションのフィードバックを記録" },
};
const options = [{ id: "model", name: "Model", category: "model", type: "select", current_value: "alpha", options: [{ value: "alpha", name: "Alpha" }] }];

function deferred() {
  let resolve;
  const promise = new Promise(done => { resolve = done; });
  return { promise, resolve };
}

test("已连接 DSH 自动发现 slash，目录临时占用自动恢复，真实空目录不循环准备", {
  timeout: 60_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const server = await createTestViteServer(context, { root: fileURLToPath(new URL("..", import.meta.url)), configFile: false,
    logLevel: "error", server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" } });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
  context.after(() => browser.close());
  for (const scenario of ["missing", "empty", "failed", "legacy", "read-error", "busy", "reconnect",
    "running-return", "running-cached", "running-no-source", "running-live", "running-live-error", "running-live-command-error", ...Object.keys(localized)]) await context.test(scenario, async check => {
    const labels = localized[scenario];
    const running = scenario.startsWith("running-");
    const capabilities = { ...caps, ...(scenario === "running-no-source" || scenario === "running-live-error" ? { library_mcp: true, library_skills: true } : {}),
      ...(scenario.startsWith("running-live") ? { command_catalog_while_busy: true } : {}) };
    const page = await browser.newPage({ locale: labels ? scenario : "en" });
    page.setDefaultTimeout(6000);
    check.after(() => page.close());
    const writes = [], errors = [];
    let discovered = running || !!labels || scenario === "empty" || scenario === "read-error" || scenario === "busy", identityFails = false, directoryReads = 0, identityReads = 0;
    let identityGate, identityStarted, directoryGate, directoryStarted;
    check.after(() => {
      identityGate?.resolve(); identityStarted?.resolve();
      directoryGate?.resolve(); directoryStarted?.resolve();
    });
    const state = { status: "ready", connected: true, capabilities, config_options: options };
    if (scenario === "reconnect" || running) await page.addInitScript(() => {
      const Original = window.EventSource;
      window.chatSources = [];
      window.EventSource = class extends Original {
        constructor(...args) { super(...args); window.chatSources.push(this); }
      };
      window.injectChat = chat => window.chatSources.filter(source => source.url.includes("/chats/chat/events"))
        .forEach(source => source.dispatchEvent(new MessageEvent("snapshot", { data: JSON.stringify(chat) })));
    });
    const chat = { id: "chat", project_id: "project", backend, title: "Discovery", status: running && scenario !== "running-cached" ? "running" : "ready", updated_at: 1,
      origin_kind: "user", can_control: true, can_edit: true, turns: [], transcript: { parts: [] }, agent_state: state,
      native_history: { source_id: "native", status: "available", version: "v1" } };
    if (scenario === "running-no-source" || scenario === "running-live-error") delete chat.native_history;
    page.on("pageerror", error => errors.push(error.message));
    await page.routeWebSocket("**/api/events?*", () => {});
    await page.route("**/api/**", async route => {
      const request = route.request(), path = new URL(request.url()).pathname;
      const body = request.method() === "POST" ? request.postDataJSON() : undefined;
      let value = {};
      if (path === "/api/federation/agents") value = [];
      else if (body) {
        writes.push({ path, body });
        if (path !== "/api/chats/chat/agent") return route.fulfill({ status: 400, json: { error: "Unexpected write" } });
        discovered = scenario !== "failed";
        identityFails = scenario === "missing" && writes.length === 1;
        state.status = "ready"; state.connected = true;
        value = state;
      } else if (path.endsWith("/events")) return route.fulfill({ contentType: "text/event-stream", body: "event: snapshot\ndata: " + JSON.stringify(chat) + "\n\n" });
      else if (path === "/api/version") value = { version: "test" };
      else if (path === "/api/me") value = { user: { id: "owner", nickname: "Owner" }, csrf: "fixture" };
      else if (path === "/api/navigation") value = { projects: [{ id: "project", name: "Project" }], chats: [chat], sidebar: {} };
      else if (path === "/api/agents") value = [{ backend, enabled: true, installed: true, version: "test", capabilities, catalog: { models: [] } }];
      else if (path === "/api/profiles") value = { revision: 1, people: [] };
      else if (path === "/api/agents/config") value = { source: "confirmed", scope: "source", config_options: options };
      else if (path === "/api/chats/chat") {
        identityReads++;
        if (identityFails) { identityFails = false; return route.fulfill({ status: 503, json: { error: "Identity unavailable" } }); }
        if (identityGate) {
          identityStarted.resolve();
          await identityGate.promise;
        }
        value = chat;
      } else if (path === "/api/permissions") {
        if (scenario === "running-live-error" || scenario === "running-live-command-error") {
          directoryReads++;
          return route.fulfill({ status: 503, json: { error: "Permission discovery is unavailable", code: "permission_discovery_unavailable" } });
        }
        if (++directoryReads === 1) {
          if (scenario === "read-error") return route.fulfill({ status: 503, json: { error: "Directory unavailable" } });
          if (scenario === "busy") return route.fulfill({ status: 409, json: { error: "Native session busy", code: "dsh_session_busy" } });
        }
        if (directoryGate) {
          directoryStarted.resolve();
          await directoryGate.promise;
        }
        value = { backend, commandSource: "native", modes: [],
          ...(scenario === "legacy" ? {} : { commands_ready: discovered }),
          commands: labels ? [plan, permission, feedback, skill] : scenario === "empty" ? [] : discovered ? [plan, skill] : [skill] };
      }
      else if (path.endsWith("/workspace")) value = { path: "/fixture", available: true, kind: "main", branch: "main", workspaces: [] };
      else if (path.endsWith("/files")) value = { path: ".", entries: [] };
      else if (/\/(online|people|commands|kanban-items)$/.test(path)) value = [];
      await route.fulfill({ json: value }).catch(() => {});
    });
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/?project=project&chat=chat`);
    const editor = page.locator("#chat-message");
    await editor.fill("/");
    const menu = page.getByRole("listbox", { name: labels?.menu || "Chat commands", exact: true });
    if (scenario === "running-live-error" || scenario === "running-live-command-error") {
      const expectedError = scenario === "running-live-error"
        ? "DeepSeek Harness Library resources are unavailable"
        : "Could not load agent commands. Please retry.";
      await page.locator('.native-history-notice[role="alert"]').filter({ hasText: expectedError }).waitFor();
      assert.equal(await page.getByText("Permission discovery is unavailable", { exact: true }).count(), 0);
      assert.deepEqual(writes, []);
      assert.deepEqual(errors, []);
      return;
    }
    if (running) {
      if (scenario === "running-cached") {
        await menu.locator('[data-command="plan"]').waitFor();
        chat.status = "running"; chat.updated_at++;
        await page.evaluate(chat => window.injectChat(chat), chat);
        await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
        assert.equal(await menu.locator('[data-command="plan"]').count(), 1, "运行中保留同来源的已加载目录");
      }
      const before = directoryReads;
      // 重载丢失客户端目录，与切走再切回需要重新读取目录的情况相同。
      await page.reload();
      await editor.fill("/");
      if (scenario === "running-live") await menu.locator('[data-command="plan"]').waitFor();
      await page.waitForTimeout(250);
      if (scenario === "running-live") assert.ok(directoryReads > before, "新服务端运行中重新进入会话直接读取目录");
      else assert.equal(directoryReads, before, "旧服务端运行中重新进入会话延后读取目录");
      assert.equal(await menu.getByRole("option", { name: "Retry", exact: true }).count(), 0);
      assert.equal(await page.locator(".native-history-notice[role=alert]").count(), 0);
      chat.status = "ready"; chat.updated_at++;
      chat.native_history = { source_id: "native", status: "available", version: "v1" };
      await page.evaluate(chat => window.injectChat(chat), chat);
      await menu.locator('[data-command="plan"]').waitFor();
      assert.ok(directoryReads > before, "空闲后自动只读刷新目录");
      assert.deepEqual(writes, [], "切换会话与恢复目录不重放准备或消息");
    } else if (labels) {
      const permissionRow = menu.locator('[data-command="permission"]');
      const feedbackRow = menu.locator('[data-command="feedback"]');
      await permissionRow.waitFor();
      assert.equal(await permissionRow.locator("strong").innerText(), labels.permission);
      assert.equal(await permissionRow.locator("small").innerText(), `/permission ${labels.hint} · ${labels.description}`);
      assert.equal(await permissionRow.locator("small").getAttribute("title"), labels.description);
      assert.equal(await permissionRow.getAttribute("title"), `/permission ${labels.hint}`);
      assert.equal(await feedbackRow.locator("strong").innerText(), labels.feedback);
      assert.equal(await feedbackRow.locator("small").getAttribute("title"), labels.feedbackDescription);
      await feedbackRow.click();
      assert.deepEqual(writes, [], "本地化菜单选择只插入原始命令，不发写请求");
    } else if (scenario === "missing") {
      const retry = menu.getByRole("option", { name: "Retry", exact: true });
      await retry.waitFor();
      assert.equal(writes.length, 1);
      await retry.click();
      await menu.locator('[data-command="plan"]').waitFor();
      assert.match(await menu.locator('[data-command="plan"]').innerText(), /\/plan \[off\]/);
      assert.equal(writes.length, 1, "身份 GET 失败重试不重放已成功 Prepare");
    } else if (scenario === "failed") {
      const retry = menu.getByRole("option", { name: "Retry", exact: true });
      await retry.waitFor();
      await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
      assert.equal(writes.length, 1, "发现仍未就绪时停止自动循环");
      await retry.click();
      await page.waitForFunction(() => [...document.querySelectorAll('#slash-command-menu [role="option"]')].some(option => option.textContent.includes("Retry")));
      assert.equal(writes.length, 2, "只有显式重试才再次发现");
    } else if (scenario === "reconnect") {
      await menu.locator('[data-command="plan"]').waitFor();
      assert.equal(writes.length, 1);
      const beforeReads = identityReads, beforeDirectory = directoryReads;
      identityGate = deferred(); identityStarted = deferred();
      directoryGate = deferred(); directoryStarted = deferred();
      state.status = "not_prepared"; state.connected = false;
      await page.evaluate(chat => window.injectChat(chat), chat);
      await identityStarted.promise;
      await menu.getByRole("status").waitFor();
      assert.equal(writes.length, 2, "同来源断线必须重新 POST Prepare，不复用上轮完整成功状态");
      assert.equal(identityReads, beforeReads + 1, "新一轮只读取一次完整身份");
      assert.equal(directoryReads, beforeDirectory, "完整身份响应挂起时不能开始目录读取");
      identityGate.resolve(); identityGate = undefined;
      // 等待真实目录 handler 开始；两帧渲染不能保证后续网络请求已到达。
      await directoryStarted.promise;
      assert.ok(directoryReads > beforeDirectory, "身份成功后开始目录读取");
      await page.waitForTimeout(250);
      assert.equal(writes.length, 2, "慢目录读取不会触发自动 Prepare 循环");
      assert.equal(identityReads, beforeReads + 1, "慢目录读取不重复身份 GET");
      directoryGate.resolve(); directoryGate = undefined;
      await menu.locator('[data-command="plan"]').waitFor();
      assert.equal(writes.length, 2);
      directoryGate = deferred(); directoryStarted = deferred();
      discovered = false; chat.native_history.source_id = "replacement";
      await page.evaluate(chat => window.injectChat(chat), chat);
      await directoryStarted.promise;
      await menu.getByRole("status").waitFor();
      assert.equal(writes.length, 2, "新来源先只读目录，确认未就绪后才重新准备");
      const initialDirectory = directoryGate;
      directoryGate = deferred(); directoryStarted = deferred();
      initialDirectory.resolve();
      await directoryStarted.promise;
      assert.equal(writes.length, 3, "新来源不能沿用旧来源的发现已尝试标记");
      directoryGate.resolve(); directoryGate = undefined;
      await menu.locator('[data-command="plan"]').waitFor();
      assert.equal(await menu.getByRole("status").count(), 0);
    } else if (scenario === "read-error" || scenario === "busy") {
      await menu.locator('[data-command="plan"]').waitFor();
      assert.equal(directoryReads, 2, "目录临时失败自动重读 GET");
      assert.deepEqual(writes, [], "目录 GET 恢复不触发 Prepare 或其他写操作");
    } else {
      if (scenario === "empty") await menu.getByRole("status").filter({ hasText: "No matching agent commands" }).waitFor();
      else await menu.getByRole("status").waitFor({ state: "hidden" });
      if (scenario === "legacy") await menu.locator('[data-command="inspect-project"]').waitFor();
      if (scenario === "empty") {
        assert.equal(await menu.getByRole("status").innerText(), "No matching agent commands");
        const wiki = menu.locator('[data-command="wiki"]');
        assert.equal(await wiki.isEnabled(), true);
        await wiki.click();
        const submenu = page.getByRole("listbox", { name: "Wiki", exact: true });
        await submenu.locator('[data-command="wiki ask"]').waitFor();
        assert.equal(await submenu.getByRole("status").count(), 0, "Wiki 子菜单不继承原生空目录状态");
        await submenu.getByRole("button", { name: "Back", exact: true }).click();
      }
      assert.deepEqual(writes, [], "已发现空目录与旧服务器缺字段均不触发准备");
    }
    assert.equal(await editor.inputValue(), labels ? "/feedback " : "/");
    assert.deepEqual(errors, []);
    assert.ok(writes.every(write => write.path === "/api/chats/chat/agent" && Object.keys(write.body).length === 0));
  });
});

test("真实 Main 对确定性目录错误与损坏 JSON 只显示显式 Retry，不自动重读或 Prepare", {
  timeout: 60_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const server = await createTestViteServer(context, { root: fileURLToPath(new URL("..", import.meta.url)), configFile: false,
    logLevel: "error", server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" } });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
  context.after(() => browser.close());
  for (const scenario of [{ name: "invalid-catalog", status: 502, code: "invalid_permission_catalog" },
    { name: "source-rejected", status: 409, code: "dsh_source_rejected" }, { name: "malformed-json", status: 200 }])
    await context.test(scenario.name, async check => {
      const page = await browser.newPage({ locale: "en" });
      page.setDefaultTimeout(6000);
      check.after(() => page.close());
      const writes = [], errors = [];
      let rejected = true, directoryReads = 0;
      const state = { status: "ready", connected: true, capabilities: caps, config_options: options };
      const chat = { id: "chat", project_id: "project", backend, title: "Directory safety", status: "ready", updated_at: 1,
        origin_kind: "user", can_control: true, can_edit: true, turns: [], transcript: { parts: [] }, agent_state: state,
        native_history: { source_id: "native", status: "available", version: "v1" } };
      page.on("pageerror", error => errors.push(error.message));
      await page.routeWebSocket("**/api/events?*", () => {});
      await page.route("**/api/**", async route => {
        const request = route.request(), path = new URL(request.url()).pathname;
        let value = {};
        if (path === "/api/federation/agents") return route.fulfill({ json: [] });
        if (request.method() !== "GET") {
          writes.push({ path, method: request.method() });
          return route.fulfill({ status: 400, json: { error: "Unexpected write" } });
        }
        if (path.endsWith("/events")) return route.fulfill({ contentType: "text/event-stream", body: "event: snapshot\ndata: " + JSON.stringify(chat) + "\n\n" });
        if (path === "/api/version") value = { version: "test" };
        else if (path === "/api/me") value = { user: { id: "owner", nickname: "Owner" }, csrf: "fixture" };
        else if (path === "/api/navigation") value = { projects: [{ id: "project", name: "Project" }], chats: [chat], sidebar: {} };
        else if (path === "/api/agents") value = [{ backend, enabled: true, installed: true, version: "test", capabilities: caps, catalog: { models: [] } }];
        else if (path === "/api/profiles") value = { revision: 1, people: [] };
        else if (path === "/api/agents/config") value = { source: "confirmed", scope: "source", config_options: options };
        else if (path === "/api/chats/chat") value = chat;
        else if (path === "/api/permissions") {
          directoryReads++;
          if (rejected) return scenario.code
            ? route.fulfill({ status: scenario.status, json: { error: "Directory rejected", code: scenario.code } })
            : route.fulfill({ status: 200, contentType: "application/json", body: '{"commands":[' });
          value = { backend, commandSource: "native", modes: [], commands_ready: true, commands: [plan, skill] };
        } else if (path.endsWith("/workspace")) value = { path: "/fixture", available: true, kind: "main", branch: "main", workspaces: [] };
        else if (path.endsWith("/files")) value = { path: ".", entries: [] };
        else if (path === "/api/federation/agents" || /\/(online|people|commands|kanban-items)$/.test(path)) value = [];
        await route.fulfill({ json: value }).catch(() => {});
      });
      await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/?project=project&chat=chat`);
      const editor = page.locator("#chat-message");
      await editor.fill("/");
      const menu = page.getByRole("listbox", { name: "Chat commands", exact: true });
      const retry = menu.getByRole("option", { name: "Retry", exact: true });
      await retry.waitFor();
      assert.equal(directoryReads, 1, "确定性失败在首次 GET 后显示重试入口");
      await page.waitForTimeout(4_200);
      assert.equal(directoryReads, 1, "越过两次自动重读的退避期限后仍不发 GET");
      assert.deepEqual(writes, [], "目录失败不能触发 Prepare 或写请求");
      const alert = page.getByRole("alert").filter({ hasText: "Could not load agent commands. Please retry." });
      assert.equal(await alert.count(), 1, "共享目录错误只渲染一个 active Library source 提示");
      rejected = false;
      await alert.getByRole("button", { name: "Retry", exact: true }).click();
      await editor.focus();
      await menu.locator('[data-command="plan"]').waitFor();
      assert.equal(await alert.count(), 0);
      assert.equal(directoryReads, 2, "active Library source 的 Retry 只增加一次目录 GET");
      assert.deepEqual(writes, []);
      assert.equal(await editor.inputValue(), "/");
      assert.deepEqual(errors, []);
    });
});

test("真实 Main compact 提交后可 Stop，终态 metadata 触发零 turn 原生版本刷新且不重发", {
  timeout: 45_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const server = await createTestViteServer(context, { root: fileURLToPath(new URL("..", import.meta.url)), configFile: false,
    logLevel: "error", server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" } });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
  context.after(() => browser.close());
  const page = await browser.newPage({ locale: "en" });
  page.setDefaultTimeout(6000);
  context.after(() => page.close());
  await page.addInitScript(() => {
    const Original = window.EventSource;
    window.chatSources = [];
    window.EventSource = class extends Original {
      constructor(...args) { super(...args); window.chatSources.push(this); }
    };
    window.injectMetadata = metadata => window.chatSources.filter(source => source.url.includes("/chats/chat/events"))
      .forEach(source => source.dispatchEvent(new MessageEvent("metadata", { data: JSON.stringify(metadata) })));
  });
  const compact = { name: "shrink-context", displayName: "Compact context", description: "Compact older conversation history",
    builtin: true, kind: "control", scope: "native", argumentPolicy: "none", executionMode: "operation" };
  const operation = { id: "11111111-2222-4333-8444-555555555555", command: "/shrink-context", status: "preparing", started_at: 1700000000000 };
  const state = { status: "ready", connected: true, capabilities: caps, config_options: options };
  let chat = { id: "chat", project_id: "project", backend, title: "Compact flow", status: "ready", updated_at: 1,
    origin_kind: "user", can_control: true, can_edit: true, can_stop: true, command_operation: null, command_results: [], agent_state: state,
    turns: [{ id: "older-turn", backend, part_start: 0, input_end: 1, part_end: 2, status: "completed", started_at: 1 }],
    transcript: { source: "dsh-native", source_id: "native", parts: [
      { role: "user", kind: "text", text: "Earlier request" }, { role: "assistant", kind: "text", text: "Older history before compaction" }] },
    native_history: { source_id: "native", status: "available", version: "v1" }, history: { has_more: false } };
  const initialChat = structuredClone(chat), writes = [], errors = [], eventURLs = [], directoryCapabilities = [];
  let identityReads = 0, directoryReads = 0, releaseHistory;
  const historyGate = new Promise(resolve => { releaseHistory = resolve; });
  context.after(() => releaseHistory());
  page.on("pageerror", error => errors.push(error.message));
  await page.routeWebSocket("**/api/events?*", () => {});
  await page.route("**/api/**", async route => {
    const request = route.request(), url = new URL(request.url()), path = url.pathname;
    const body = request.method() === "POST" ? request.postDataJSON() : undefined;
    let value = {};
    if (path === "/api/federation/agents") value = [];
    else if (body) {
      writes.push({ path, body });
      if (path === "/api/chats/chat/commands") {
        chat = { ...chat, command_operation: operation };
        return route.fulfill({ status: 202, json: { message: "Accepted", operation } });
      }
      if (path !== "/api/chats/chat/stop") return route.fulfill({ status: 400, json: { error: "Unexpected write" } });
      chat = { ...chat, updated_at: 2, command_operation: { ...operation, status: "cancelling" } };
      value = chat;
    } else if (path.endsWith("/events")) {
      eventURLs.push(url);
      return route.fulfill({ contentType: "text/event-stream", body: "event: snapshot\ndata: " + JSON.stringify(initialChat) + "\n\n" });
    } else if (path === "/api/version") value = { version: "test" };
    else if (path === "/api/asr") value = { enabled: true, installed: true, ready: true, max_duration_ms: 60_000, max_bytes: 2_000_000 };
    else if (path === "/api/me") value = { user: { id: "owner", nickname: "Owner" }, csrf: "fixture" };
    else if (path === "/api/navigation") value = { projects: [{ id: "project", name: "Project" }], chats: [chat], sidebar: {} };
    else if (path === "/api/agents") value = [{ backend, enabled: true, installed: true, version: "test", capabilities: caps, catalog: { models: [] } }];
    else if (path === "/api/profiles") value = { revision: 1, people: [] };
    else if (path === "/api/agents/config") value = { source: "confirmed", scope: "source", config_options: options };
    else if (path === "/api/chats/chat") {
      identityReads++;
      if (chat.native_history.version === "v2") await historyGate;
      value = chat;
    } else if (path === "/api/permissions") {
      directoryReads++;
      const supported = (request.headers()["x-spool-client-capabilities"] || "").split(",").map(value => value.trim());
      directoryCapabilities.push(supported);
      value = { backend, commandSource: "native", modes: [], commands_ready: true, commands: supported.includes("dsh-compact-v1") ? [compact, plan, skill] : [plan, skill] };
    } else if (path.endsWith("/workspace")) value = { path: "/fixture", available: true, kind: "main", branch: "main", workspaces: [] };
    else if (path.endsWith("/files")) value = { path: ".", entries: [] };
    else if (/\/(online|people|commands|kanban-items)$/.test(path)) value = [];
    await route.fulfill({ json: value }).catch(() => {});
  });
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/?project=project&chat=chat`);
  await page.getByText("Older history before compaction", { exact: true }).waitFor();
  const editor = page.locator("#chat-message");
  await editor.fill("/shrink");
  const row = page.getByRole("listbox", { name: "Chat commands", exact: true }).locator('[data-command="shrink-context"]');
  await row.waitFor();
  assert.equal(await row.locator("strong").innerText(), "Compact context");
  assert.equal(await row.locator("small").innerText(), "/shrink-context · Compact older conversation history");
  await row.click();
  const submitted = await editor.inputValue();
  assert.equal(submitted.trim(), operation.command);
  await page.getByRole("button", { name: "Send message", exact: true }).click();
  await page.getByText(/Preparing to compact context…/).waitFor();
  const stop = page.getByRole("button", { name: "Stop response", exact: true });
  await stop.waitFor();
  assert.equal(await stop.isEnabled(), true);
  assert.equal(await page.locator("article.turn").count(), 1, "compact 不伪造模型 Turn");
  await editor.fill("/shrink-context");
  await editor.press("Enter");
  assert.equal(writes.filter(write => write.path.endsWith("/commands")).length, 1, "活动 operation 不重复提交");
  await page.getByRole("button", { name: "Switch to voice input", exact: true }).click();
  await page.getByRole("button", { name: "Switch to text input", exact: true }).waitFor();
  assert.equal(await stop.isEnabled(), true, "operation Stop 优先于语音按钮呈现");
  assert.equal(await page.getByRole("button", { name: "Start voice recording", exact: true }).count(), 0);
  await stop.click();
  await page.getByText(/Stopping context compaction…/).waitFor();
  assert.equal(await page.getByRole("button", { name: "Stopping…", exact: true }).isDisabled(), true);
  const beforeIdentity = identityReads, beforeDirectory = directoryReads;
  const result = { id: operation.id, command: operation.command, status: "stopped", history_status: "confirmed", message: "Native compaction stopped", created_at: 3 };
  chat = { ...chat, updated_at: 3, command_operation: null, command_results: [result],
    native_history: { ...chat.native_history, version: "v2" }, transcript: { ...chat.transcript, parts: [] }, turns: [] };
  await page.evaluate(metadata => window.injectMetadata(metadata), { id: chat.id, updated_at: chat.updated_at,
    command_operation: null, command_results: [result], native_history: chat.native_history });
  await page.getByText(/Context compaction stopped\./).waitFor();
  assert.equal(await page.getByText("Older history before compaction", { exact: true }).isVisible(), true, "metadata 不提前替换正文版本");
  assert.ok(identityReads > beforeIdentity, "终态重读已有 Chat GET");
  releaseHistory();
  await page.getByText("Older history before compaction", { exact: true }).waitFor({ state: "hidden" });
  assert.equal(await page.locator("article.turn").count(), 0, "零 turn 新原生 revision 移除旧正文而非追加");
  await page.getByText(/Native compaction stopped/).waitFor();
  assert.ok(directoryReads > beforeDirectory, "终态重读原生命令目录");
  assert.deepEqual(writes, [
    { path: "/api/chats/chat/commands", body: { command: submitted, execution_mode: "operation" } },
    { path: "/api/chats/chat/stop", body: { operation_id: operation.id } },
  ]);
  assert.ok(directoryCapabilities.every(value => value.includes("dsh-compact-v1")));
  assert.ok(eventURLs.length > 0 && eventURLs.every(url => url.searchParams.get("dsh_compact") === "1"));
  await page.getByRole("button", { name: "Switch to text input", exact: true }).click();
  assert.equal(await editor.inputValue(), "/shrink-context", "仅切换按钮呈现，不清除已有输入草稿");
  assert.deepEqual(errors, []);
});

test("真实 Main ready 会话的 bridge 开关先只读刷新 stale capability，单一共享目录无需新回合更新 Library", {
  timeout: 45_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const server = await createTestViteServer(context, { root: fileURLToPath(new URL("..", import.meta.url)), configFile: false,
    logLevel: "error", server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" } });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
  context.after(() => browser.close());
  const page = await browser.newPage({ locale: "en" });
  page.setDefaultTimeout(6000);
  context.after(() => page.close());
  const librarySkill = { name: "library:audit", displayName: "Audit", description: "Audit guide", kind: "skill", scope: "library" };
  const bridgeCaps = enabled => ({ ...caps, library_mcp: enabled, library_stdio: enabled, library_sse: false, library_skills: enabled });
  let enabled = false, socket, snapshotGate = Promise.resolve(), releaseSnapshot = () => {};
  const agent = () => ({ backend, enabled: true, installed: true, version: "unchanged", config_revision: "unchanged",
    capabilities: bridgeCaps(enabled), catalog: { models: [] } });
  let current = { id: "chat", project_id: "project", backend, title: "Bridge changes", status: "ready", updated_at: 1,
    origin_kind: "user", can_control: true, can_edit: true, turns: [], transcript: { parts: [] },
    native_history: { source_id: "native", status: "available", version: "v1" },
    agent_state: { status: "ready", connected: true, capabilities: bridgeCaps(false), config_options: options } };
  const writes = [], errors = [], directories = [];
  let chatReads = 0;
  context.after(() => releaseSnapshot());
  page.on("pageerror", error => errors.push(error.message));
  await page.routeWebSocket("**/api/events?*", value => { socket = value; });
  await page.route("**/api/**", async route => {
    const request = route.request(), url = new URL(request.url()), path = url.pathname;
    let value = {};
    if (path === "/api/federation/agents") value = [];
    else if (request.method() !== "GET") { writes.push({ path, method: request.method() }); return route.fulfill({ status: 400, json: { error: "Unexpected write" } }); }
    else if (path.endsWith("/events")) return route.fulfill({ contentType: "text/event-stream", body: "event: snapshot\ndata: " + JSON.stringify(current) + "\n\n" });
    else if (path === "/api/version") value = { version: "test" };
    else if (path === "/api/me") value = { user: { id: "owner", nickname: "Owner" }, csrf: "fixture" };
    else if (path === "/api/navigation") value = { projects: [{ id: "project", name: "Project" }], chats: [current], sidebar: {} };
    else if (path === "/api/agents") value = [agent()];
    else if (path === "/api/profiles") value = { revision: 1, people: [] };
    else if (path === "/api/agents/config") value = { source: "confirmed", scope: "source", config_options: options };
    else if (path === "/api/chats/chat") { chatReads++; await snapshotGate; value = current; }
    else if (path === "/api/permissions") {
      directories.push({ method: request.method(), params: Object.fromEntries(url.searchParams) });
      value = { backend, commandSource: "native", modes: [], commands_ready: true,
        commands: [plan, skill, ...(enabled ? [librarySkill] : [])], ...(enabled ? { library: { version: 1,
          mcps: [{ id: "docs", name: "Docs", kind: "mcp", enabled: true, transport: "http" }],
          default_mcp_ids: ["docs"], selected_mcp_ids: ["docs"] } } : {}) };
    } else if (path.endsWith("/workspace")) value = { path: "/fixture", available: true, kind: "main", workspaces: [] };
    else if (path.endsWith("/files")) value = { path: ".", entries: [] };
    else if (/\/(online|people|commands|kanban-items)$/.test(path)) value = [];
    await route.fulfill({ json: value }).catch(() => {});
  });
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/?project=project&chat=chat`);
  const editor = page.locator("#chat-message");
  await editor.fill("/");
  const menu = page.getByRole("listbox", { name: "Chat commands", exact: true });
  await menu.locator('[data-command="plan"]').waitFor();
  assert.equal(await menu.locator('[data-command="library:audit"], [data-command="mcps"]').count(), 0);
  for (const next of [true, false, true]) {
    const before = chatReads, directoryCount = directories.length;
    enabled = next;
    current = { ...current, agent_state: { ...current.agent_state, capabilities: bridgeCaps(enabled) } };
    snapshotGate = new Promise(resolve => { releaseSnapshot = resolve; });
    const read = page.waitForRequest(request => request.method() === "GET" && new URL(request.url()).pathname === "/api/chats/chat");
    socket.send(JSON.stringify({ type: "agents", data: [agent()] }));
    await read;
    if (next) assert.equal(await menu.locator('[data-command="library:audit"], [data-command="mcps"]').count(), 0,
      "advertised 能力不能代替还未返回的 negotiated Chat snapshot");
    releaseSnapshot();
    await menu.locator('[data-command="library:audit"]').waitFor({ state: next ? "visible" : "hidden" });
    await menu.locator('[data-command="mcps"]').waitFor({ state: next ? "visible" : "hidden" });
    await menu.locator('[data-command="plan"]').waitFor();
    assert.equal(chatReads, before + 1, "能力变化只读一次权威 Chat，不 POST Agent");
    assert.ok(directories.length > directoryCount, "版本及配置 revision 不变时能力变化仍失效目录");
    assert.ok(directories.every(request => request.method === "GET" && request.params.chat_id === "chat" &&
      request.params.project_id === "project" && request.params.backend === backend), "prepared 会话没有额外 draft Library 目录请求");
    assert.deepEqual(writes, []);
    assert.equal(await editor.inputValue(), "/");
  }
  assert.deepEqual(current.turns, []);
  assert.deepEqual(errors, []);
});
