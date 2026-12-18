import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { createTestViteServer } from "./vite-fixture.mjs";

const backend = "deepseek-harness";
const capabilities = { config: true, config_catalog: true, commands: true, native_skills: true };
const options = [{ id: "model", name: "Model", category: "model", type: "select", current_value: "alpha", options: [{ value: "alpha", name: "Alpha" }] }];
const compact = { name: "shrink-context", displayName: "Compact context", description: "Compact older conversation history",
  builtin: true, kind: "control", scope: "native", argumentPolicy: "none", executionMode: "operation" };
const operation = { id: "11111111-2222-4333-8444-555555555555", command: "/shrink-context", status: "preparing", started_at: 1700000000000 };
const initialChat = () => ({ id: "chat", project_id: "project", backend, title: "Compact recovery", status: "ready", updated_at: 1,
  origin_kind: "user", can_control: true, can_edit: true, can_stop: true, command_operation: null, command_results: [],
  agent_state: { status: "ready", connected: true, capabilities, config_options: options },
  turns: [{ id: "older-turn", backend, part_start: 0, input_end: 1, part_end: 2, status: "completed", started_at: 1 }],
  transcript: { source: "dsh-native", source_id: "native", parts: [
    { role: "user", kind: "text", text: "Earlier request" }, { role: "assistant", kind: "text", text: "History before compaction" }] },
  native_history: { source_id: "native", status: "available", version: "v1" }, history: { has_more: false } });
const completedChat = chat => ({ ...chat, updated_at: 3, command_operation: null,
  command_results: [{ id: operation.id, command: operation.command, status: "completed", history_status: "confirmed",
    message: "Context compaction completed.", created_at: 3 }],
  native_history: { ...chat.native_history, version: "v2" }, transcript: { ...chat.transcript, parts: [] }, turns: [] });

// 只驱动真实 Main 的短恢复流程；协议和权限矩阵由后端测试覆盖。
async function fixture(context, browser, origin, onWrite, command = compact, chat = initialChat()) {
  const page = await browser.newPage({ locale: "en" });
  context.after(() => page.close());
  page.setDefaultTimeout(6000);
  const state = { chat, writes: [], reads: 0, failHistory: false, errors: [] };
  page.on("pageerror", error => state.errors.push(error.message));
  await page.addInitScript(chat => {
    window.chatSources = [];
    // 保留初始快照，但后续流帧完全由测试控制，模拟已初始化 SSE 断流。
    window.EventSource = class extends EventTarget {
      constructor(url) {
        super(); this.url = url; window.chatSources.push(this);
        if (url.includes("/chats/chat/events")) setTimeout(() => this.dispatchEvent(new MessageEvent("snapshot", { data: JSON.stringify(chat) })), 0);
      }
      close() { window.chatSources = window.chatSources.filter(source => source !== this); }
    };
    window.injectMetadata = metadata => window.chatSources.filter(source => source.url.includes("/chats/chat/events"))
      .forEach(source => source.dispatchEvent(new MessageEvent("metadata", { data: JSON.stringify(metadata) })));
    window.breakChatStream = () => window.chatSources.filter(source => source.url.includes("/chats/chat/events"))
      .forEach(source => source.onerror?.(new Event("error")));
  }, state.chat);
  await page.routeWebSocket("**/api/events?*", () => {});
  await page.route("**/api/**", async route => {
    const request = route.request(), path = new URL(request.url()).pathname;
    const body = request.method() === "POST" ? request.postDataJSON() : undefined;
    let value = {};
    if (path === "/api/federation/agents") value = [];
    else if (body) {
      state.writes.push({ path, body });
      if (path === "/api/chats/chat/commands" || !command && ["/api/chats/chat/messages", "/api/chats/chat/stop"].includes(path)) return onWrite(route, state);
      return route.fulfill({ status: 400, json: { error: "Unexpected write" } });
    } else if (path === "/api/chats/chat") {
      state.reads++;
      if (state.failHistory) return route.fulfill({ status: 503, json: { error: "History unavailable" } });
      value = state.chat;
    } else if (path === "/api/version") value = { version: "test" };
    else if (path === "/api/me") value = { user: { id: "owner", nickname: "Owner" }, csrf: "fixture" };
    else if (path === "/api/navigation") value = { projects: [{ id: "project", name: "Project" }], chats: [state.chat], sidebar: {} };
    else if (path === "/api/agents") value = [{ backend, enabled: true, installed: true, version: "test", capabilities, catalog: { models: [] } }];
    else if (path === "/api/profiles") value = { revision: 1, people: [] };
    else if (path === "/api/agents/config") value = { source: "confirmed", scope: "source", config_options: options };
    else if (path === "/api/permissions") value = { backend, commandSource: "native", modes: [], commands_ready: true, commands: command ? [command] : [] };
    else if (path.endsWith("/workspace")) value = { path: "/fixture", available: true, kind: "main", branch: "main", workspaces: [] };
    else if (path.endsWith("/files")) value = { path: ".", entries: [] };
    else if (/\/(online|people|commands|kanban-items)$/.test(path)) value = [];
    await route.fulfill({ json: value }).catch(() => {});
  });
  await page.goto(origin + "/?project=project&chat=chat");
  await page.getByText("History before compaction", { exact: true }).waitFor();
  const editor = page.locator("#chat-message");
  if (command) {
    await editor.fill("/" + command.name);
    await page.getByRole("listbox", { name: "Chat commands", exact: true }).locator(`[data-command="${command.name}"]`).waitFor();
  }
  return { page, editor, state };
}

async function submit(page) {
  await page.getByRole("button", { name: "Send message", exact: true }).click();
}

const unknownNotice = page => page.getByRole("status").filter({ hasText: "Native command may have started. Reload this chat to check before trying again." });

test("真实 Main 的 DSH operation 恢复与 steering Stop 短流程", {
  timeout: 75_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const server = await createTestViteServer(context, { root: fileURLToPath(new URL("..", import.meta.url)), configFile: false,
    logLevel: "error", server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" } });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
  context.after(() => browser.close());
  const origin = `http://127.0.0.1:${server.httpServer.address().port}`;

  await context.test("另一个客户端的同名活动 operation 不清除尚未成功提交的草稿", async check => {
    let release, entered;
    const gate = new Promise(resolve => { release = resolve; });
    const started = new Promise(resolve => { entered = resolve; });
    check.after(() => release());
    const { page, editor, state } = await fixture(check, browser, origin, async route => {
      entered();
      await gate;
      await route.fulfill({ status: 409, json: { error: "Another operation is already running" } }).catch(() => {});
    });
    await submit(page);
    await started;
    state.chat = { ...state.chat, updated_at: 2, command_operation: operation };
    await page.evaluate(chat => window.injectMetadata(chat), state.chat);
    await page.getByText(/Preparing to compact context…/).waitFor();
    assert.equal(await editor.inputValue(), operation.command);
    release();
    await page.getByText("Another operation is already running", { exact: true }).waitFor();
    assert.equal(await editor.inputValue(), operation.command, "409 拒绝的提交不能被其他客户端的快照伪装为成功");
    assert.equal(state.writes.length, 1);
    assert.deepEqual(state.errors, []);
  });

  for (const failure of ["offline", "408"]) await context.test(`${failure} 后显式 Reload 的空闲快照解除围栏，但保留草稿和未知提示`, async check => {
    const { page, editor, state } = await fixture(check, browser, origin, route => failure === "offline"
      ? route.abort("failed") : route.fulfill({ status: 408, json: { error: "Request timed out" } }));
    await submit(page);
    const notice = unknownNotice(page);
    await notice.waitFor();
    assert.equal(await editor.inputValue(), operation.command);
    assert.equal(await page.getByRole("button", { name: "Send message", exact: true }).isDisabled(), true);
    await notice.getByRole("button", { name: "Reload", exact: true }).click();
    await notice.waitFor({ state: "hidden" });
    await page.waitForFunction(() => !document.querySelector('button[aria-label="Send message"]').disabled);
    assert.equal(await editor.inputValue(), operation.command);
    await page.getByText("Native command outcome is unknown.", { exact: true }).waitFor();
    await editor.fill("Continue normally");
    assert.equal(await page.getByRole("button", { name: "Send message", exact: true }).isEnabled(), true);
    assert.equal(state.writes.length, 1, "只读恢复不自动重发 compact");
    assert.deepEqual(state.errors, []);
  });

  await context.test("202 后 SSE 断流且 REST 正常时自动接管 compact 终态和替换正文", async check => {
    const { page, editor, state } = await fixture(check, browser, origin, (route, state) => {
      state.chat = { ...state.chat, updated_at: 2, command_operation: operation };
      return route.fulfill({ status: 202, json: { message: "Accepted", operation } });
    });
    await submit(page);
    await page.getByText(/Preparing to compact context…/).waitFor();
    await page.evaluate(() => window.breakChatStream());
    state.chat = completedChat(state.chat);
    await page.getByText(/Context compaction completed\./).waitFor();
    await page.getByText("History before compaction", { exact: true }).waitFor({ state: "hidden" });
    await page.getByRole("button", { name: "Stop response", exact: true }).waitFor({ state: "hidden" });
    assert.ok(state.reads > 0, "没有新 SSE 帧也有只读 watchdog GET");
    await editor.fill("Continue normally");
    assert.equal(await page.getByRole("button", { name: "Send message", exact: true }).isEnabled(), true);
    assert.equal(state.writes.length, 1);
    assert.deepEqual(state.errors, []);
  });

  await context.test("改名 goal 在真实 Main 走原生 operation，终态只读刷新且不创建消息", async check => {
    const goal = { name: "native-goal", displayName: "Goal", description: "Set or view the goal for a long-running task",
      builtin: true, kind: "control", scope: "native", argumentPolicy: "goal_control", argumentHint: "[clear|pause]", executionMode: "operation" };
    const goalOperation = { ...operation, kind: "goal", command: "/native-goal pause" };
    const { page, editor, state } = await fixture(check, browser, origin, (route, state) => {
      state.chat = { ...state.chat, updated_at: 2, command_operation: goalOperation };
      return route.fulfill({ status: 202, json: { message: "Accepted", operation: goalOperation } });
    }, goal);
    const row = page.getByRole("listbox", { name: "Chat commands", exact: true }).locator('[data-command="native-goal"]');
    assert.equal(await row.locator("strong").innerText(), "Goal");
    assert.equal(await row.locator("svg.lucide-goal").count(), 1);
    await editor.fill(goalOperation.command);
    await submit(page);
    await page.getByText(/Preparing goal control…/).waitFor();
    assert.equal(await editor.inputValue(), "");
    await page.getByRole("button", { name: "Stop response", exact: true }).waitFor();
    assert.deepEqual(state.writes, [{ path: "/api/chats/chat/commands", body: { command: goalOperation.command, execution_mode: "operation" } }]);
    state.chat = { ...state.chat, updated_at: 3, command_operation: null,
      command_results: [{ id: goalOperation.id, kind: "goal", command: goalOperation.command, status: "completed",
        history_status: "confirmed", message: "Goal control completed.", created_at: 3 }] };
    await page.evaluate(chat => window.injectMetadata(chat), state.chat);
    await page.getByRole("status").filter({ hasText: "Goal control completed." }).waitFor();
    await page.getByRole("button", { name: "Stop response", exact: true }).waitFor({ state: "hidden" });
    await editor.fill("Continue normally");
    assert.equal(await page.getByRole("button", { name: "Send message", exact: true }).isEnabled(), true);
    assert.equal(await page.getByText("History before compaction", { exact: true }).isVisible(), true);
    assert.equal(state.writes.length, 1, "终态只读刷新不会重复命令或回退本地 goal/messages");
    assert.deepEqual(state.errors, []);
  });

  await context.test("真实 Main 运行中 steer 经 Stop 安全回队，重读不重复投递", async check => {
    const running = initialChat();
    running.status = "running";
    running.queued_messages = [];
    running.agent_state.capabilities.steering = true;
    running.turns[0] = { ...running.turns[0], id: "app-turn", status: "running" };
    const { page, editor, state } = await fixture(check, browser, origin, async (route, state) => {
      const path = new URL(route.request().url()).pathname;
      const body = route.request().postDataJSON();
      if (path.endsWith("/messages")) {
        assert.equal(body.delivery, "steer");
        assert.equal(body.message, "same steering");
        assert.ok(body.client_message_id);
        state.chat = { ...state.chat, updated_at: 2, transcript: { ...state.chat.transcript, parts: [...state.chat.transcript.parts,
          { role: "user", kind: "text", text: body.message, input_id: "steer-input", client_message_id: body.client_message_id, pending: true }] },
          turns: [{ ...state.chat.turns[0], part_end: 3 }] };
        return route.fulfill({ status: 202, json: state.chat });
      }
      assert.deepEqual(body, { turn_id: "app-turn" });
      const sent = state.writes.find(write => write.path.endsWith("/messages")).body;
      state.chat = { ...state.chat, status: "stopped", updated_at: 3,
        turns: [{ ...state.chat.turns[0], status: "stopped", part_end: 2 }],
        transcript: { ...state.chat.transcript, parts: state.chat.transcript.parts.slice(0, 2) },
        native_history: { ...state.chat.native_history, version: "v2" },
        queued_messages: [{ id: "steer-input", message: sent.message, client_message_id: sent.client_message_id, backend, created_at: 3 }] };
      return route.fulfill({ json: state.chat });
    }, null, running);
    await editor.fill("same steering");
    await editor.press("Control+Enter");
    await page.getByText("same steering", { exact: true }).waitFor();
    assert.equal(await editor.inputValue(), "");
    assert.equal(state.writes.filter(write => write.path.endsWith("/messages")).length, 1);
    assert.equal(state.chat.queued_messages.length, 0, "原生已接管的pending输入不同时进入本地队列");
    await page.getByRole("button", { name: "Stop response", exact: true }).click();
    await page.getByRole("button", { name: "Stop response", exact: true }).waitFor({ state: "hidden" });
    assert.equal(await page.getByText("same steering", { exact: true }).count(), 1);
    await page.reload();
    await page.getByText("same steering", { exact: true }).waitFor();
    assert.equal(await page.getByText("same steering", { exact: true }).count(), 1);
    assert.equal(state.writes.filter(write => write.path.endsWith("/messages")).length, 1);
    assert.equal(state.writes.filter(write => write.path.endsWith("/stop")).length, 1);
    assert.deepEqual(state.errors, []);
  });

  await context.test("终态 metadata 的历史 GET 失败显示可重试 Reload，不重发 compact", async check => {
    const { page, editor, state } = await fixture(check, browser, origin, () => assert.fail("只读恢复不能发命令"));
    state.chat = completedChat(state.chat);
    state.failHistory = true;
    await page.evaluate(chat => window.injectMetadata(chat), state.chat);
    const notice = page.getByRole("status").filter({ hasText: "Native history could not be confirmed. Reload this chat to check its native history." });
    await notice.waitFor();
    assert.equal(await page.getByText("History before compaction", { exact: true }).isVisible(), true);
    state.failHistory = false;
    await notice.getByRole("button", { name: "Reload", exact: true }).click();
    await notice.waitFor({ state: "hidden" });
    await page.getByText("History before compaction", { exact: true }).waitFor({ state: "hidden" });
    assert.equal(await page.locator("article.turn").count(), 0);
    assert.equal(await editor.inputValue(), operation.command, "其他客户端的终态不清草稿");
    assert.deepEqual(state.writes, []);
    assert.deepEqual(state.errors, []);
  });
});
