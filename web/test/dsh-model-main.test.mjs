import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { createTestViteServer } from "./vite-fixture.mjs";

const backend = "deepseek-harness";
const capabilities = { config: true, config_catalog: true };
const models = Array.from({ length: 30 }, (_, index) => ({ value: `provider/model-${index}`,
  name: index === 0 ? "Tiny" : `DeepSeek model ${index} reasoning configuration`, group: index < 15 ? "DeepSeek" : "Custom provider" }));
const options = model => [{ id: "model", name: "Model", category: "model", type: "select", current_value: model, options: models },
  { id: "reasoning_effort", name: "Thinking level", category: "thought_level", type: "select", current_value: "medium",
    options: [{ value: "low", name: "Low" }, { value: "medium", name: "Medium" }, { value: "high", name: "High" }] }];

// 驱动真实 Main 与 composer，覆盖实际模型名称换行、锚点摘要和完整思考区域。
for (const connected of [true, false]) test(`真实 DSH ${connected ? "已连接" : "新聊天"}长模型名选中不抖动，摘要自然测宽并包含思考等级`, {
  timeout: 45_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const server = await createTestViteServer(context, { root: fileURLToPath(new URL("..", import.meta.url)), configFile: false,
    logLevel: "error", server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" } });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
  context.after(() => browser.close());
  const page = await browser.newPage({ viewport: { width: 1100, height: 850 } });
  const errors = [], writes = [];
  page.on("pageerror", error => errors.push(error.message));
  let selected = models[0].value, releaseSave, saving, created = connected;
  const savePending = new Promise(resolve => { saving = resolve; });
  const saveGate = new Promise(resolve => { releaseSave = resolve; });
  context.after(() => releaseSave());
  const state = () => ({ status: "ready", connected: true, capabilities, config_options: options(selected) });
  const chat = () => ({ id: "chat", project_id: "project", backend, title: "Model selection", status: "ready", updated_at: 1,
    can_edit: true, can_control: true, turns: [], transcript: { parts: [] }, agent_state: state(),
    native_history: { source_id: "native", version: "v1", status: "available" } });
  await page.routeWebSocket("**/api/events?*", () => {});
  await page.route("**/api/**", async route => {
    const req = route.request(), url = new URL(req.url()), path = url.pathname;
    const body = req.method() === "POST" ? req.postDataJSON() : undefined;
    let result = {};
    if (body && path === "/api/federation/agents") result = [];
    else if (body) {
      writes.push({ path, body });
      if (path === "/api/chats") { created = true; result = chat(); }
      else if (path === "/api/chats/chat/messages") { selected = body.config_options.model || selected; result = chat(); }
      else return route.fulfill({ status: 400, json: { error: "Unexpected write" } });
    } else if (path.endsWith("/events")) return route.fulfill({ contentType: "text/event-stream", body: "event: snapshot\ndata: " + JSON.stringify(chat()) + "\n\n" });
    else if (path === "/api/version") result = { version: "test" };
    else if (path === "/api/me") result = { user: { id: "owner", nickname: "Owner" }, csrf: "fixture" };
    else if (path === "/api/navigation") result = { projects: [{ id: "project", name: "Project", archived: false, can_create: true }], chats: created ? [chat()] : [], sidebar: {} };
    else if (path === "/api/agents") result = [{ backend, enabled: true, installed: true, version: "test", capabilities, catalog: { models: [] } }];
    else if (path === "/api/profiles") result = { revision: 1, people: [] };
    else if (path === "/api/agents/config") {
      const model = JSON.parse(url.searchParams.get("config_options") || "{}").model;
      if (model) { saving(); await saveGate; }
      const confirmed = connected && !model;
      result = { source: confirmed ? "confirmed" : "candidate", scope: "native", config_options: options(model || selected).map(option => ({ ...option, current_value: confirmed ? option.current_value : null })) };
    }
    else if (path === "/api/chats/chat") result = chat();
    else if (path.endsWith("/workspace")) result = { path: "/fixture", kind: "main", branch: "main", workspaces: [], available: true };
    else if (path.endsWith("/files")) result = { path: ".", entries: [] };
    else if (/\/(online|people|kanban-items|commands)$/.test(path)) result = [];
    await route.fulfill({ json: result }).catch(() => {});
  });
  const screenshot = async name => {
    if (!process.env.SPOOL_UI_ARTIFACT_DIR) return;
    await mkdir(process.env.SPOOL_UI_ARTIFACT_DIR, { recursive: true });
    await page.screenshot({ path: join(process.env.SPOOL_UI_ARTIFACT_DIR, `${connected ? "connected" : "draft"}-${name}.png`) });
  };
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/${connected ? "?project=project&chat=chat" : ""}`);
  if (!connected) await page.getByRole("main").getByRole("button", { name: "New chat in Project", exact: true }).click();
  const picker = page.getByRole("button", { name: "Choose agent and model", exact: true });
  await picker.click();
  await page.getByRole("radio", { name: models[0].name, exact: true }).waitFor();
  const shortWidth = (await picker.boundingBox()).width;
  const effort = connected ? "Medium" : "Default";
  assert.match(await picker.getAttribute("title"), new RegExp(` · ${effort}$`));
  const slider = page.getByRole("slider", { name: "Thinking level", exact: true });
  if (connected) await slider.fill("2");
  await slider.fill(connected ? "1" : "2");
  await page.waitForFunction(() => document.querySelector(".picker-summary").title.endsWith(" · Medium"));
  const model = page.getByRole("radio", { name: models[22].name, exact: true });
  await model.waitFor(); await model.scrollIntoViewIfNeeded();
  assert.equal(await page.locator(".model-popover > .agent-config-status").count(), 0, "顶部不为保存状态保留空行");
  const before = await model.evaluate(node => {
    window.chosenRow = node;
    window.rowLabel = node.querySelector("span");
    window.modelScroller = node.closest(".agent-model-list");
    const box = value => { const rect = value.getBoundingClientRect(); return { x: rect.x, y: rect.y, width: rect.width, height: rect.height }; };
    return { row: box(node), label: box(window.rowLabel), menu: box(node.closest(".model-popover")), scroll: window.modelScroller.scrollTop };
  });
  await screenshot("before");
  await page.evaluate(() => {
    window.modelFrames = [];
    const sample = () => {
      const row = window.chosenRow.getBoundingClientRect(), list = window.modelScroller.getBoundingClientRect();
      const menu = window.chosenRow.closest(".model-popover").getBoundingClientRect();
      window.modelFrames.push({ x: row.x, y: row.y, height: row.height, listHeight: list.height, menuX: menu.x, menuY: menu.y });
      window.modelFrame = requestAnimationFrame(sample);
    };
    sample();
  });
  await model.click(); await savePending;
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  await screenshot("applying");
  const during = await model.evaluate(node => ({ selected: node.getAttribute("aria-checked"), mounted: node === window.chosenRow,
    height: node.getBoundingClientRect().height, labelWidth: node.querySelector("span").getBoundingClientRect().width,
    scroll: window.modelScroller.scrollTop }));
  const thinking = await page.locator(".agent-thinking-region").evaluate(node => ({ client: node.clientHeight, scroll: node.scrollHeight,
    region: node.getBoundingClientRect().toJSON(), children: [...node.querySelectorAll(".effort-heading,.effort-track,.effort-caption")].map(child => child.getBoundingClientRect().toJSON()) }));
  // 选择立即写入本地草稿；目录读取尚未完成时也不回退到已连接会话的旧模型。
  assert.equal(during.selected, "true", "目标目录挂起时立即展示本地选择");
  assert.ok(thinking.scroll <= thinking.client + 1, `thinking 被裁切：${JSON.stringify(thinking)}`);
  assert.match(await picker.getAttribute("title"), /model 22/);
  releaseSave();
  assert.equal(await page.getByText("Saving…", { exact: true }).count(), 0);
  assert.equal(await page.getByRole("button", { name: "Choose agent and model", exact: true }).isEnabled(), true, "后台保存不锁住菜单开关");
  await page.waitForFunction(() => document.querySelector('[data-config-id="model"] [aria-checked="true"]')?.getAttribute("aria-disabled") === "false");
  await page.waitForFunction(() => document.querySelector('[data-config-id="model"] [aria-checked="true"]')?.textContent.includes("model 22"));
  await screenshot("selected");
  const after = await model.evaluate(node => {
    const rect = node.closest(".model-popover").getBoundingClientRect();
    return { mounted: node === window.chosenRow, rowHeight: node.getBoundingClientRect().height,
      labelWidth: node.querySelector("span").getBoundingClientRect().width, scroll: window.modelScroller.scrollTop,
      menu: { x: rect.x, y: rect.y, width: rect.width, height: rect.height } };
  });
  assert.equal(after.mounted, true); assert.equal(after.rowHeight, before.row.height);
  assert.equal(after.labelWidth, before.label.width, "勾选图标不能压窄模型名使其换行");
  assert.ok(Math.abs(after.scroll - before.scroll) <= 1, JSON.stringify({ before, after }));
  assert.deepEqual(after.menu, before.menu, "模型摘要变化不能移动浮层锚点");
  assert.match(await picker.getAttribute("title"), / · Medium$/);
  assert.ok((await picker.boundingBox()).width > shortWidth, "摘要随实际模型名和思考等级自然测宽");
  const frames = await page.evaluate(() => { cancelAnimationFrame(window.modelFrame); return window.modelFrames; });
  assert.ok(frames.length >= 3);
  for (const frame of frames) assert.deepEqual(frame, frames[0], `逐帧布局发生抖动：${JSON.stringify(frames)}`);
  assert.deepEqual(writes, [], "模型与思考选择只修改草稿，不发送任何配置写请求");
  for (const viewport of [{ width: 390, height: 660 }, { width: 1100, height: 620 }]) {
    await page.setViewportSize(viewport);
    const layout = await page.locator(".agent-thinking-region").evaluate(region => {
      const box = region.getBoundingClientRect(), menu = region.closest(".model-popover").getBoundingClientRect();
      const captions = region.querySelector(".effort-caption").getBoundingClientRect();
      return { client: region.clientHeight, scroll: region.scrollHeight, top: box.top, bottom: box.bottom,
        menuTop: menu.top, menuBottom: menu.bottom, captionsBottom: captions.bottom };
    });
    assert.ok(layout.scroll <= layout.client + 1 && layout.captionsBottom <= layout.bottom + 1, JSON.stringify(layout));
    assert.ok(layout.menuTop >= 0 && layout.menuBottom <= viewport.height, JSON.stringify(layout));
  }
  await page.setViewportSize({ width: 1100, height: 850 });
  await page.keyboard.press("Escape");
  await page.locator("#chat-message").fill("Apply selected model");
  const sent = page.waitForRequest(request => new URL(request.url()).pathname === "/api/chats/chat/messages");
  await page.getByRole("button", { name: "Send message", exact: true }).click();
  const payload = (await sent).postDataJSON();
  assert.deepEqual(payload.config_options, { model: models[22].value, reasoning_effort: "medium" }, "发送时一次提交模型与思考草稿");
  assert.equal(Object.hasOwn(payload, "model"), false);
  assert.equal(Object.hasOwn(payload, "reasoning_effort"), false);
  assert.equal(writes.some(write => write.path.endsWith("/agent/config")), false);
  assert.deepEqual(errors, []);
});
