import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { createTestViteServer } from "./vite-fixture.mjs";

const backend = "deepseek-harness";
const caps = { commands: true, steering: true, config: true, config_catalog: true };
const browserOptions = { skip: !process.env.CHROME_BIN && "需要 CHROME_BIN", timeout: 90_000 };
async function fixture(context) {
  requireRunTemp();
  const server = await createTestViteServer(context, {
    root: fileURLToPath(new URL("..", import.meta.url)), configFile: false, logLevel: "error",
    server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" },
  });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
  context.after(() => browser.close());
  return { browser, origin: `http://127.0.0.1:${server.httpServer.address().port}` };
}

// 实际 Main 的键盘投递流程，HTTP 是唯一替换边界；原生同名命令不能遮蔽 Spool Wiki。
test("运行中 DSH 仅放行 Spool Wiki builtin，并将请求补充强制排队", browserOptions, async context => {
  const { browser, origin } = await fixture(context);
  for (const width of [390, 1100]) await context.test(`${width}px`, async check => {
    const page = await browser.newPage({ locale: "en", viewport: { width, height: 850 } });
    check.after(() => page.close()); page.setDefaultTimeout(8000);
    const writes = [], errors = [];
    let chat = { id: "chat", project_id: "project", backend, title: "Wiki delivery", status: "running", updated_at: 1,
      origin_kind: "user", can_control: true, can_edit: true,
      agent_state: { status: "ready", connected: true, capabilities: caps, config_options: [] },
      native_history: { source_id: "native", status: "available", version: "v1" },
      turns: [{ id: "active", status: "running", part_start: 0, input_end: 1, part_end: 1 }],
      transcript: { parts: [{ role: "user", kind: "text", text: "Original request" }] } };
    page.on("pageerror", error => errors.push(error.message));
    await page.routeWebSocket("**/api/events?*", () => {});
    await page.route("**/api/**", async route => {
      const request = route.request(), path = new URL(request.url()).pathname;
      if (path === "/api/federation/agents") return route.fulfill({ json: [] });
      if (request.method() !== "GET") {
        const body = request.postDataJSON(); writes.push({ path, body });
        if (path !== "/api/chats/chat/messages") return route.fulfill({ status: 400, json: { error: "Unexpected write" } });
        chat = { ...chat, updated_at: chat.updated_at + 1,
          queued_messages: [...(chat.queued_messages || []), { id: `queue-${writes.length}`, message: body.message, created_at: writes.length }] };
        return route.fulfill({ json: chat });
      }
      let value = {};
      if (path.endsWith("/events")) return route.fulfill({ contentType: "text/event-stream", body: "event: snapshot\ndata: " + JSON.stringify(chat) + "\n\n" });
      if (path === "/api/version") value = { version: "test" };
      else if (path === "/api/me") value = { user: { id: "owner", nickname: "Owner" }, csrf: "fixture" };
      else if (path === "/api/navigation") value = { projects: [{ id: "project", name: "Project", can_create: true }], chats: [chat], sidebar: {} };
      else if (path === "/api/agents") value = [{ backend, enabled: true, installed: true, capabilities: caps, catalog: { models: [] } }];
      else if (path === "/api/profiles") value = { revision: 1, people: [] };
      else if (path === "/api/chats/chat") value = chat;
      else if (path === "/api/agents/config") value = { source: "confirmed", scope: "source", config_options: [] };
      else if (path === "/api/permissions") value = { backend, commandSource: "native", commands_ready: true, modes: [], commands: [
        { name: "plan", builtin: true, kind: "control", scope: "native", description: "Native plan" },
        { name: "wiki", builtin: true, kind: "control", scope: "native", description: "Not Spool Wiki" },
      ] };
      else if (path.endsWith("/workspace")) value = { path: "/fixture", available: true, kind: "main", workspaces: [] };
      else if (path.endsWith("/files")) value = { path: ".", entries: [] };
      else if (path === "/api/federation/agents" || /\/(online|people|commands|kanban-items)$/.test(path)) value = [];
      return route.fulfill({ json: value });
    });
    await page.goto(origin + "/?project=project&chat=chat");
    const editor = page.locator("#chat-message");
    await page.getByText("Original request", { exact: true }).waitFor();
    for (const message of ["/plan", "/goal next", "/unknown"]) {
      await editor.fill(message); await editor.press("Control+Enter");
      await page.getByRole("alert").filter({ hasText: "Wait for the running response before using agent commands" }).waitFor();
      assert.equal(await editor.inputValue(), message);
      assert.deepEqual(writes, []);
    }
    await editor.fill("/wiki"); await editor.press("Control+Enter");
    await page.waitForFunction(() => document.querySelector("#chat-message").value === "/wiki ");
    assert.deepEqual(writes, []);
    await editor.fill("/wiki ask"); await editor.press("Control+Enter");
    await page.getByRole("alert").filter({ hasText: "Enter a question for Wiki" }).waitFor();
    assert.equal(await editor.inputValue(), "/wiki ask"); assert.deepEqual(writes, []);
    for (const message of ["/wiki create", "/wiki update", "/wiki regenerate", "/wiki revise Clarify login",
      "/WiKi ask Explain login", "/wiki assess Add login"]) {
      const response = page.waitForResponse(value => new URL(value.url()).pathname === "/api/chats/chat/messages" && value.request().method() === "POST");
      await editor.fill(message); await editor.press("Control+Enter"); await response;
      await page.locator(`[data-queue-id="queue-${writes.length}"]`).waitFor();
      assert.equal(await editor.inputValue(), "", "界面确认上一条已入队后再提交下一条");
      assert.equal(writes.at(-1).body.message, message);
      assert.equal(writes.at(-1).body.backend, backend);
      assert.equal(writes.at(-1).body.delivery, "queue", "请求 steer 也不能将 slash 写入运行回合");
      assert.equal(typeof writes.at(-1).body.client_message_id, "string");
    }
    assert.equal(writes.length, 6); assert.deepEqual(errors, []);
  });
});

// 实际 WikiPage -> scoped WikiHost -> WikiQuestionWindow，不使用普通 /chats 接口。
test("Wiki 私有队列显示失败原因，支持发送删除并在旧服务器停止后恢复发送", browserOptions, async context => {
  const { browser, origin } = await fixture(context);
  for (const capability of [false, true]) for (const width of [390, 1100])
    await context.test(`${capability ? "new" : "old"} server / ${width}px`, async check => {
      const page = await browser.newPage({ locale: "en", viewport: { width, height: 850 } });
      check.after(() => page.close()); page.setDefaultTimeout(8000);
      const project = "project-fixture", account = "user-fixture", id = "wiki-fixture";
      const privatePath = `/api/project-plugins/${project}/wiki/conversations/${id}`;
      const reason = "The pinned Wiki snapshot is unavailable. Select a published revision before trying again.";
      const requests = [], errors = [];
      let identity = account, refuse = true;
      let chat = { id, project_id: project, backend, title: "Private Wiki", status: "running", updated_at: 1, can_control: true,
        agent_state: { status: "ready", connected: true },
        transcript: { parts: [{ role: "user", kind: "text", text: "Wiki question:\nOriginal question" }] },
        turns: [{ id: "active", status: "running", part_start: 0, input_end: 1, part_end: 1 }],
        queued_messages: [
          { id: "next", message: "Wiki question:\nNext question", created_at: 1 },
          { id: "failed", message: "/wiki ask Failed question\n\n<app-context>\nWiki reader context: hidden scope</app-context>", attachments: ["evidence.md"], send_error: reason, created_at: 2 },
          { id: "remove", message: "Wiki question:\nRemove this question", send_error: "This question cannot be sent", created_at: 3 },
        ] };
      page.on("pageerror", error => errors.push(error.message));
      await page.route("**/api/**", async route => {
        const request = route.request(), url = new URL(request.url()), path = url.pathname;
        if (path === "/api/me") return route.fulfill({ json: { user: { id: identity }, csrf: "fixture" } });
        assert.ok(path.startsWith(`/api/project-plugins/${project}/wiki`), "Wiki 不访问普通聊天或其他项目宿主");
        assert.equal(url.searchParams.get("account"), account);
        let value;
        if (request.method() !== "GET") {
          assert.equal(request.headers()["x-csrf-token"], "fixture");
          const body = request.postDataJSON(); requests.push({ path, body });
          if (path === privatePath + "/queue") {
            assert.deepEqual(Object.keys(body).sort(), ["action", "id"]);
            if (body.id === "failed" && body.action === "steer" && refuse)
              return route.fulfill({ status: 409, json: { error: "Queued question rejected" } });
            chat = { ...chat, updated_at: chat.updated_at + 1,
              queued_messages: chat.queued_messages.filter(message => message.id !== body.id) };
          } else if (path === privatePath + "/stop") {
            assert.deepEqual(body, { turn_id: "active" });
            chat = { ...chat, updated_at: chat.updated_at + 1, status: "completed",
              agent_state: { status: "ready", connected: true }, turns: [{ ...chat.turns[0], status: "stopped" }] };
          } else throw new Error("Unexpected Wiki write");
          value = chat;
        } else if (path.endsWith("/agents")) value = { can_ask: true, ...(capability ? { wiki_steering: true } : {}),
          agents: ["codex", backend].map(backend => ({ backend, enabled: true, installed: true, catalog: { models: [] } })) };
        else if (path.endsWith("/permissions")) value = { default: "ask", current: "ask", modes: [{ id: "ask", available: true }] };
        else if (path === privatePath) value = chat;
        else if (path === `/api/project-plugins/${project}/wiki`) value = { project_id: project, account_id: account, project_name: "Project",
          status: "published", updating: false, state: { revision_id: "pinned", source_sha: "sha", updated_at: "" },
          revision: null, revisions: [], documents: [{ path: "index.md", title: "Overview", content: "# Overview" }], graph: {}, changes: "" };
        else throw new Error("Unexpected Wiki read");
        return route.fulfill({ json: value });
      });
      await page.goto(origin + `/wiki.html?project=${project}&account=${account}&conversation=${id}`);
      const panel = page.getByRole("dialog", { name: "Ask Wiki", exact: true });
      const queue = panel.getByRole("list", { name: "Queued messages", exact: true });
      await queue.getByText("Next question", { exact: true }).waitFor();
      const failed = queue.locator('[data-queue-id="failed"]');
      await failed.getByText("Failed question", { exact: true }).waitFor();
      await failed.getByText(reason, { exact: true }).waitFor();
      assert.equal(await failed.getByText("evidence.md", { exact: true }).count(), 1);
      assert.equal(await failed.getByText("Send failed", { exact: true }).count(), 1);
      assert.equal(await queue.getByText(/hidden scope/).count(), 0);
      assert.equal(await panel.getByRole("button", { name: "No tools · Wiki snapshot only", exact: true }).isDisabled(), true);
      for (const button of await queue.getByRole("button").all()) {
        const box = await button.boundingBox();
        assert.ok(box && box.x >= 0 && box.x + box.width <= width, "队列操作保持在窄屏视口内");
      }
      const editor = panel.getByRole("textbox", { name: "Ask a question", exact: true });
      await editor.fill("Keep private draft");
      if (capability) {
        await queue.locator('[data-queue-id="next"]').getByRole("button", { name: "Steer", exact: true }).click();
        await queue.locator('[data-queue-id="next"]').waitFor({ state: "detached" });
      } else assert.equal(await queue.getByRole("button", { name: "Steer", exact: true }).count(), 0);
      chat = { ...chat, updated_at: chat.updated_at + 1, agent_state: { status: "recovering", connected: false } };
      await page.waitForFunction(() => document.querySelector('button[aria-label="Stop response"]') !== null);
      if (capability) await page.waitForFunction(() => document.querySelector('.wiki-question-queue .queued-message-steer')?.disabled);
      await queue.locator('[data-queue-id="remove"]').getByRole("button", { name: "Delete queued message", exact: true }).click();
      await queue.locator('[data-queue-id="remove"]').waitFor({ state: "detached" });
      await panel.getByRole("button", { name: "Stop response", exact: true }).click();
      await failed.getByRole("button", { name: "Send now", exact: true }).waitFor();
      await failed.getByRole("button", { name: "Send now", exact: true }).click();
      await panel.getByText("Queued question rejected", { exact: true }).waitFor();
      assert.equal(await failed.getByText(reason, { exact: true }).count(), 1);
      assert.equal(await editor.inputValue(), "Keep private draft");
      chat = { ...chat, updated_at: chat.updated_at + 1, can_control: false };
      await page.waitForFunction(() => document.querySelector('.wiki-question-queue .queued-message-steer')?.disabled);
      assert.equal(await failed.getByRole("button", { name: "Delete queued message", exact: true }).isDisabled(), true);
      delete chat.can_control; chat = { ...chat, updated_at: chat.updated_at + 1 };
      await page.waitForFunction(() => document.querySelector('.wiki-question-queue .queued-message-steer')?.disabled === false);
      identity = "other-user";
      const count = requests.length;
      await failed.getByRole("button", { name: "Send now", exact: true }).click();
      await panel.getByText("This window belongs to another account. Open Wiki again.", { exact: true }).waitFor();
      assert.equal(requests.length, count, "换号后不向私有队列发写请求");
      identity = account; refuse = false;
      await failed.getByRole("button", { name: "Send now", exact: true }).click();
      await failed.waitFor({ state: "detached" });
      assert.equal(await editor.inputValue(), "Keep private draft");
      assert.deepEqual(requests.filter(value => value.path.endsWith("/queue")).map(value => value.body), [
        ...(capability ? [{ id: "next", action: "steer" }] : []),
        { id: "remove", action: "delete" }, { id: "failed", action: "steer" }, { id: "failed", action: "steer" },
      ]);
      for (const button of await queue.getByRole("button").all()) {
        const box = await button.boundingBox();
        assert.ok(!box || box.x >= 0 && box.x + box.width <= width, "队列操作保持在窄屏视口内");
      }
      assert.deepEqual(errors, []);
    });
});
