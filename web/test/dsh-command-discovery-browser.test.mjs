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

test("已连接 DSH 缺失命令缓存时自动发现 slash，真实空目录不重试，发现失败仅显式重试", {
  timeout: 60_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const server = await createTestViteServer(context, { root: fileURLToPath(new URL("..", import.meta.url)), configFile: false,
    logLevel: "error", server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" } });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
  context.after(() => browser.close());
  for (const scenario of ["missing", "empty", "failed", "legacy", "read-error", "reconnect", ...Object.keys(localized)]) await context.test(scenario, async check => {
    const labels = localized[scenario];
    const page = await browser.newPage({ locale: labels ? scenario : "en" });
    page.setDefaultTimeout(6000);
    check.after(() => page.close());
    const writes = [], errors = [];
    let discovered = !!labels || scenario === "empty" || scenario === "read-error", identityFails = false, directoryReads = 0, identityReads = 0;
    let holdDirectory = false, releaseDirectory;
    const directoryGate = new Promise(resolve => { releaseDirectory = resolve; });
    check.after(() => releaseDirectory());
    const state = { status: "ready", connected: true, capabilities: caps, config_options: options };
    if (scenario === "reconnect") await page.addInitScript(() => {
      const Original = window.EventSource;
      window.chatSources = [];
      window.EventSource = class extends Original {
        constructor(...args) { super(...args); window.chatSources.push(this); }
      };
      window.injectChat = chat => window.chatSources.filter(source => source.url.includes("/chats/chat/events"))
        .forEach(source => source.dispatchEvent(new MessageEvent("snapshot", { data: JSON.stringify(chat) })));
    });
    const chat = { id: "chat", project_id: "project", backend, title: "Discovery", status: "ready", updated_at: 1,
      origin_kind: "user", can_control: true, can_edit: true, turns: [], transcript: { parts: [] }, agent_state: state,
      native_history: { source_id: "native", status: "available", version: "v1" } };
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
      else if (path === "/api/agents") value = [{ backend, enabled: true, installed: true, version: "test", capabilities: caps, catalog: { models: [] } }];
      else if (path === "/api/profiles") value = { revision: 1, people: [] };
      else if (path === "/api/agents/config") value = { source: "confirmed", scope: "source", config_options: options };
      else if (path === "/api/chats/chat") {
        identityReads++;
        if (identityFails) { identityFails = false; return route.fulfill({ status: 503, json: { error: "Identity unavailable" } }); }
        value = chat;
      } else if (path === "/api/permissions") {
        if (++directoryReads === 1 && scenario === "read-error")
          return route.fulfill({ status: 503, json: { error: "Directory unavailable" } });
        if (holdDirectory) await directoryGate;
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
    if (labels) {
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
      holdDirectory = true;
      state.status = "not_prepared"; state.connected = false;
      await page.evaluate(chat => window.injectChat(chat), chat);
      await menu.getByRole("status").waitFor();
      await page.waitForFunction(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
      assert.equal(writes.length, 2, "同来源断线必须重新 POST Prepare，不复用上轮完整成功状态");
      assert.equal(identityReads, beforeReads + 1, "新一轮只读取一次完整身份");
      assert.ok(directoryReads > beforeDirectory, "身份成功后开始目录读取");
      await page.waitForTimeout(250);
      assert.equal(writes.length, 2, "慢目录读取不会触发自动 Prepare 循环");
      assert.equal(identityReads, beforeReads + 1, "慢目录读取不重复身份 GET");
      holdDirectory = false; releaseDirectory();
      await menu.locator('[data-command="plan"]').waitFor();
      assert.equal(writes.length, 2);
      discovered = false; chat.native_history.source_id = "replacement";
      await page.evaluate(chat => window.injectChat(chat), chat);
      await menu.getByRole("status").waitFor();
      await menu.locator('[data-command="plan"]').waitFor();
      assert.equal(writes.length, 3, "新来源不能沿用旧来源的发现已尝试标记");
    } else if (scenario === "read-error") {
      const retry = menu.getByRole("option", { name: "Retry", exact: true });
      await retry.waitFor();
      assert.equal(directoryReads, 1, "读取失败后等待显式重试");
      await retry.click();
      await menu.locator('[data-command="plan"]').waitFor();
      assert.equal(directoryReads, 2, "目录重试重新读取 GET");
      assert.deepEqual(writes, [], "目录 GET 失败不触发 Prepare 或其他写操作");
    } else {
      await menu.getByRole("status").waitFor({ state: scenario === "empty" ? "visible" : "hidden" });
      if (scenario === "legacy") await menu.locator('[data-command="inspect-project"]').waitFor();
      assert.deepEqual(writes, [], "已发现空目录与旧服务器缺字段均不触发准备");
    }
    assert.equal(await editor.inputValue(), labels ? "/feedback " : "/");
    assert.deepEqual(errors, []);
    assert.ok(writes.every(write => write.path === "/api/chats/chat/agent" && Object.keys(write.body).length === 0));
  });
});
