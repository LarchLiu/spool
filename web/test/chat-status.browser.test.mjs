import assert from "node:assert/strict";
import test from "node:test";
import { mkdir } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { join } from "node:path";
import { createTestViteServer } from "./vite-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";

// 用匿名演示数据驱动真实 Main，检查已有答复后的九格动画，不访问真实会话或模型。
const progressText = "后端检查已通过，Web 和 Android 的最后一组测试还在运行。等结果确认后，再汇总最终结论。";
const followupText = "最后一组测试仍在运行，暂时还不能确认全部通过。";
const completedText = "最后一组 Web 和 Android 测试已全部通过，验证完成。";
const demoChat = () => ({
  id: "chat-status-demo", project_id: "demo-project", user_id: "demo-user", backend: "claude",
  title: "后台测试演示", status: "running", updated_at: 1, origin_kind: "user",
  can_control: true, can_edit: true, can_stop: true, participants: [], queued_messages: [],
  turns: [{ id: "demo-turn", user_id: "demo-user", backend: "claude", status: "running",
    part_start: 0, input_end: 1, part_end: 3, started_at: Date.now() - 61_000, finished_at: 0 }],
  transcript: { parts: [
    { role: "user", kind: "text", text: "检查这次修改，等所有测试结束后给出最终结果。" },
    { role: "assistant", kind: "thinking", text: "后端检查已完成，继续等待剩余测试。" },
    { id: "progress-answer", role: "assistant", kind: "text", phase: "final_answer", text: progressText },
  ] }, history: { has_more: false },
});

async function openDemo(context, browser, origin, width) {
  const page = await browser.newPage({ viewport: { width, height: 800 }, locale: "zh-CN", colorScheme: "light" });
  context.after(() => page.close());
  page.setDefaultTimeout(10_000);
  const state = { chat: demoChat(), errors: [] };
  page.on("pageerror", error => state.errors.push(error.message));
  await page.addInitScript(chat => {
    window.demoStreams = [];
    window.EventSource = class extends EventTarget {
      constructor(url) {
        super(); this.url = url; window.demoStreams.push(this);
        if (url.includes("/chats/chat-status-demo/events")) setTimeout(() =>
          this.dispatchEvent(new MessageEvent("snapshot", { data: JSON.stringify(chat) })), 0);
      }
      close() { window.demoStreams = window.demoStreams.filter(source => source !== this); }
    };
    window.showDemoSnapshot = next => window.demoStreams.filter(source => source.url.includes("/chats/chat-status-demo/events"))
      .forEach(source => source.dispatchEvent(new MessageEvent("snapshot", { data: JSON.stringify(next) })));
  }, state.chat);
  await page.routeWebSocket("**/api/events?*", () => {});
  await page.route("**/api/**", async route => {
    const path = new URL(route.request().url()).pathname;
    let value = {};
    if (path === "/api/chats/chat-status-demo") value = state.chat;
    else if (path === "/api/version") value = { version: "demo", server_name: "本地演示" };
    else if (path === "/api/me") value = { user: { id: "demo-user", nickname: "演示用户" }, csrf: "demo" };
    else if (path === "/api/navigation") value = { projects: [{ id: "demo-project", name: "演示项目", members: ["demo-user"] }], chats: [state.chat], sidebar: {} };
    else if (path === "/api/agents") value = [{ backend: "claude", enabled: true, installed: true, version: "demo", catalog: { models: [], commands: [] } }];
    else if (path === "/api/profiles") value = { revision: 1, people: [] };
    else if (path === "/api/permissions") value = { backend: "claude", modes: [], commands_ready: true, commands: [] };
    else if (path.endsWith("/workspace")) value = { path: "/demo", available: true, kind: "main", branch: "main", workspaces: [] };
    else if (path.endsWith("/files")) value = { path: ".", entries: [] };
    else if (/\/(online|people|commands|kanban-items)$/.test(path) || path === "/api/federation/agents") value = [];
    await route.fulfill({ json: value }).catch(() => {});
  });
  await page.goto(`${origin}/?project=demo-project&chat=chat-status-demo`);
  await page.getByText(progressText, { exact: true }).waitFor();
  return { page, state };
}

test("真实 Main 在阶段性答复后保留九格动画，终态才移除", {
  skip: !process.env.CHROME_BIN && "需要 CHROME_BIN", timeout: 60_000,
}, async context => {
  requireRunTemp();
  const server = await createTestViteServer(context, { root: fileURLToPath(new URL("..", import.meta.url)), configFile: false,
    logLevel: "error", server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" } });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true,
    args: ["--disable-background-networking", "--disable-component-update", "--disable-sync"] });
  context.after(() => browser.close());
  const origin = `http://127.0.0.1:${server.httpServer.address().port}`;
  const artifacts = process.env.SPOOL_CHAT_STATUS_SCREENSHOTS;
  if (artifacts) await mkdir(artifacts, { recursive: true });
  for (const width of [1100, 390]) await context.test(`${width}px`, async check => {
    const { page, state } = await openDemo(check, browser, origin, width);
    const indicator = page.locator(".turn .chat-status-grid-beat");
    await indicator.waitFor();
    assert.equal(await indicator.locator("span").count(), 9);
    assert.match(await page.locator(".turn .work-label").textContent(), /工作中/);
    await page.getByRole("button", { name: "停止回复", exact: true }).waitFor();
    await page.evaluate(() => {
      window.originalDemoIndicator = document.querySelector(".turn .chat-status-grid-beat");
      window.demoAnimationTime = window.originalDemoIndicator.querySelector("span").getAnimations()[0].currentTime;
    });
    // 实际浏览器动画的时间推进，而不是只匹配 CSS 声明。
    await page.waitForFunction(() => {
      const animations = [...window.originalDemoIndicator.querySelectorAll("span")].flatMap(dot => dot.getAnimations());
      return animations.length === 9 && animations.every(animation => animation.playState === "running") &&
        animations[0].currentTime > window.demoAnimationTime + 150;
    });
    state.chat = { ...state.chat, updated_at: 2, transcript: { parts: [...state.chat.transcript.parts,
      { id: "followup-answer", role: "assistant", kind: "text", phase: "final_answer", text: followupText }] },
      turns: [{ ...state.chat.turns[0], part_end: 4 }] };
    await page.evaluate(chat => window.showDemoSnapshot(chat), state.chat);
    await page.getByText(followupText, { exact: true }).waitFor();
    assert.equal(await indicator.evaluate(node => node === window.originalDemoIndicator), true);
    assert.match(await page.locator(".turn .work-label").textContent(), /工作中/);
    if (artifacts) {
      await page.screenshot({ path: join(artifacts, `running-${width}.png`) });
      if (width === 1100) await page.locator(".turn").screenshot({ path: join(artifacts, "running-detail.png") });
    }
    state.chat = { ...state.chat, status: "completed", updated_at: state.chat.updated_at + 1,
      turns: [{ ...state.chat.turns[0], status: "completed", finished_at: Date.now() }],
      transcript: { parts: [...state.chat.transcript.parts,
        { id: "final-answer", role: "assistant", kind: "text", phase: "final_answer", text: completedText }] } };
    state.chat.turns[0].part_end = state.chat.transcript.parts.length;
    await page.evaluate(chat => window.showDemoSnapshot(chat), state.chat);
    await indicator.waitFor({ state: "detached" });
    await page.getByText(completedText, { exact: true }).waitFor();
    assert.match(await page.locator(".turn .work-label").textContent(), /已工作/);
    if (artifacts && width === 1100)
      await page.locator(".turn").screenshot({ path: join(artifacts, "completed-detail.png") });
    assert.deepEqual(state.errors, []);
    // 自动工作来源只替换宿主生成的初始输入，不把后续人工输入伪装为自动来源。
    const recovery = await openDemo(check, browser, origin, width);
    recovery.state.chat = { ...recovery.state.chat, updated_at: 2, turns: [{ ...recovery.state.chat.turns[0], actor_kind: "work_recovery", mandate_id: "mandate", mandate_version: 1, mandate_attempt_id: "attempt" }] };
    await recovery.page.evaluate(chat => window.showDemoSnapshot(chat), recovery.state.chat);
    const source = recovery.page.getByRole("note", { name: "工作授权自动恢复", exact: true }); await source.waitFor();
    assert.equal(await recovery.page.locator(".turn > .user-row").count(), 0); assert.equal(await recovery.page.getByText("检查这次修改，等所有测试结束后给出最终结果。", { exact: true }).count(), 0);
    await source.getByText("此回合由宿主依照已有工作授权启动，并非真人刚发送了新消息。", { exact: true }).waitFor();
    recovery.state.chat = { ...recovery.state.chat, updated_at: 3, transcript: { parts: [...recovery.state.chat.transcript.parts, { role: "user", kind: "text", user_id: "demo-user", text: "真人接管补充输入", timestamp: 4000 }] }, turns: [{ ...recovery.state.chat.turns[0], part_end: 4 }] };
    await recovery.page.evaluate(chat => window.showDemoSnapshot(chat), recovery.state.chat); await recovery.page.getByText("真人接管补充输入", { exact: true }).waitFor();
    assert.equal(await source.count(), 1); assert.equal(await recovery.page.locator(".turn > .user-row").count(), 0); assert.equal(await recovery.page.locator(".turn .user-row").count(), 1);
    if (artifacts) await recovery.page.locator(".turn").screenshot({ path: join(artifacts, `recovery-source-${width}.png`) });
    assert.deepEqual(recovery.state.errors, []);
    // 每个终态使用独立会话夹具，不将已经完成的同一回合伪装成重新运行。
    for (const status of ["stopped", "failed"]) {
      const terminal = await openDemo(check, browser, origin, width);
      const grid = terminal.page.locator(".turn .chat-status-grid-beat");
      await grid.waitFor();
      terminal.state.chat = { ...terminal.state.chat, status, updated_at: 2,
        turns: [{ ...terminal.state.chat.turns[0], status, finished_at: Date.now() }] };
      await terminal.page.evaluate(chat => window.showDemoSnapshot(chat), terminal.state.chat);
      await grid.waitFor({ state: "detached" });
      assert.deepEqual(terminal.state.errors, []);
    }
  });
});
