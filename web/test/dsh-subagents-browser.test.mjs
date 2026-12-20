import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { createTestViteServer } from "./vite-fixture.mjs";

const backend = "deepseek-harness";
const nativeID = "c782f978-54b7-4c30-a6ea-bd4f08ffaf76", replacementID = "0f0a52a8-2ba5-4caa-b47d-6328ff9b128a";
const sourceID = "6b8fe9d22fce7908a014d5ca73fa216e", replacementSource = "29e19b6f01a1dce93c2f897e7baf13d0";
const caps = { config: true, config_catalog: true, commands: true, native_skills: true };
const child = { id: "child", root_id: nativeID, parent_id: nativeID, depth: 1, name: "Worker", mode: "continuable",
  active: true, running: true, can_interrupt: true, can_select_model: true, model: { provider: "provider", model: "reasoner", reasoning_effort: "high" } };
const models = [{ provider: "provider", provider_name: "Provider", model: "reasoner", name: "Reasoner", efforts: ["low", "high"], default_effort: "high" }];

test("real chat validates native roots, exposes child controls, and fences source/session changes", {
  timeout: 120_000, skip: !process.env.CHROME_BIN && "Requires CHROME_BIN",
}, async context => {
  const server = await createTestViteServer(context, { root: fileURLToPath(new URL("..", import.meta.url)), configFile: false,
    logLevel: "error", server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" } });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
  context.after(() => browser.close());
  for (const scenario of ["controls", "404", "405", "mutation-interrupt-404", "mutation-interrupt-405", "mutation-model-404", "mutation-model-405",
    "read-only", "denied", "wrong-root", "source-as-root", "wrong-refresh-root",
    "source-change", "session-change", "read-source-change", "read-session-change"]) await context.test(scenario, async check => {
    const page = await browser.newPage({ locale: "en", viewport: { width: 390, height: 850 } });
    check.after(() => page.close()); page.setDefaultTimeout(7000);
    const errors = [], writes = []; let reads = 0, interruptStatus = 504, holdWrite = false, releaseWrite;
    const writeGate = new Promise(resolve => { releaseWrite = resolve; }); check.after(() => releaseWrite());
    let holdRead = false, releaseRead, readStarted;
    const readGate = new Promise(resolve => { releaseRead = resolve; }); check.after(() => releaseRead());
    const heldReadStarted = new Promise(resolve => { readStarted = resolve; });
    const state = { status: "ready", connected: true, capabilities: caps, config_options: [] };
    const chat = { id: "chat", project_id: "project", backend, title: "Child controls", status: "running", updated_at: 1,
      can_control: scenario !== "read-only", can_edit: scenario !== "read-only", origin_kind: "user", turns: [], transcript: { parts: [] }, agent_state: state,
      native_session_id: nativeID, native_history: { source_id: sourceID, status: "available", version: "v1" } };
    const directory = { root_session_id: scenario === "wrong-root" ? replacementID : scenario === "source-as-root" ? sourceID : nativeID,
      subagents: [structuredClone(child), ...(scenario.startsWith("mutation-") ? [{ ...child, id: "healthy/worker%", name: "Healthy" }] : [])], models };
    function replaceIdentity() {
      if (scenario.endsWith("source-change")) chat.native_history.source_id = replacementSource;
      else chat.native_session_id = replacementID;
      chat.updated_at++;
      directory.root_session_id = chat.native_session_id;
      directory.subagents = [{ ...child, id: "replacement-child", root_id: chat.native_session_id, parent_id: chat.native_session_id, name: "Replacement" }];
    }
    await page.addInitScript(() => {
      const Original = window.EventSource; window.chatSources = [];
      window.EventSource = class extends Original { constructor(...args) { super(...args); window.chatSources.push(this); } };
      window.injectChat = chat => window.chatSources.filter(source => source.url.includes("/chats/chat/events"))
        .forEach(source => source.dispatchEvent(new MessageEvent("snapshot", { data: JSON.stringify(chat) })));
    });
    page.on("pageerror", error => errors.push(error.message));
    await page.routeWebSocket("**/api/events?*", () => {});
    await page.route("**/api/**", async route => {
      const request = route.request(), path = new URL(request.url()).pathname;
      const body = request.method() === "POST" ? request.postDataJSON() : undefined;
      if (path === "/api/federation/agents") return route.fulfill({ json: [] });
      if (body) {
        writes.push({ path, body });
        if (holdWrite) await writeGate;
        const control = path.match(/\/subagents\/([^/]+)\/(interrupt|model)$/);
        if (control) {
          const childID = decodeURIComponent(control[1]), verb = control[2];
          if (childID === "child" && scenario.startsWith(`mutation-${verb}-`))
            return route.fulfill({ status: Number(scenario.split("-").at(-1)), json: { error: "Child operation failed" } });
          const target = directory.subagents.find(item => item.id === childID);
          if (target && verb === "interrupt") {
            if (scenario === "denied") return route.fulfill({ status: 403, json: { error: "Child access denied" } });
            const status = childID === "child" ? interruptStatus : 200;
            if (status === 200) target.running = false;
            return route.fulfill({ status, json: { child_session_id: childID, accepted: true, stopped: status === 200,
              ...(status === 504 ? { error: "Not confirmed", code: "subagent_stop_unconfirmed" } : {}) } }).catch(() => {});
          }
          if (target && verb === "model") {
            target.model = body;
            return route.fulfill({ json: { child_session_id: childID, selected: body } }).catch(() => {});
          }
        }
        return route.fulfill({ status: 400, json: { error: "Unexpected write" } });
      }
      let value = {};
      if (path.endsWith("/subagents")) {
        reads++;
        if (scenario === "404" || scenario === "405") return route.fulfill({ status: Number(scenario), json: { error: "Old server" } });
        value = structuredClone(directory);
        if (holdRead) { readStarted(); await readGate; }
      } else if (path.endsWith("/events")) return route.fulfill({ contentType: "text/event-stream", body: "event: snapshot\ndata: " + JSON.stringify(chat) + "\n\n" });
      else if (path === "/api/version") value = { version: "test" };
      else if (path === "/api/me") value = { user: { id: "owner", nickname: "Owner" }, csrf: "fixture" };
      else if (path === "/api/navigation") value = { projects: [{ id: "project", name: "Project", can_create: true }], chats: [chat], sidebar: {} };
      else if (path === "/api/agents") value = [{ backend, enabled: true, installed: true, version: "test", capabilities: caps, catalog: { models: [] } }];
      else if (path === "/api/profiles") value = { revision: 1, people: [] };
      else if (path === "/api/agents/config") value = { source: "confirmed", scope: "source", config_options: [] };
      else if (path === "/api/chats/chat") value = chat;
      else if (path === "/api/permissions") value = { backend, commandSource: "native", commands_ready: true, commands: [], modes: [] };
      else if (path.endsWith("/workspace")) value = { path: "/fixture", available: true, kind: "main", workspaces: [] };
      else if (path.endsWith("/files")) value = { path: ".", entries: [] };
      else if (/\/(online|people|commands|kanban-items)$/.test(path)) value = [];
      await route.fulfill({ json: value }).catch(() => {});
    });
    const firstDirectory = page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/subagents"));
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/?project=project&chat=chat`);
    await firstDirectory;
    const toggle = page.getByRole("button", { name: /^Subagents/ });
    if (scenario === "404" || scenario === "405") {
      await page.getByRole("textbox", { name: "Message", exact: true }).waitFor().catch(() => page.locator("#chat-message").waitFor());
      await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
      assert.equal(await toggle.count(), 0); assert.equal(reads, 1); assert.deepEqual(writes, []);
      assert.equal(await page.locator("#chat-message").isVisible(), true, "legacy servers retain the ordinary chat composer");
    } else if (scenario === "wrong-root" || scenario === "source-as-root") {
      await toggle.click();
      const panel = page.getByRole("region", { name: "Subagents", exact: true });
      await panel.getByRole("alert").getByText("Could not load subagents", { exact: true }).waitFor();
      assert.equal(await panel.getByRole("button", { name: /^(?:Stop subagent|Select model):/ }).count(), 0);
      assert.deepEqual(writes, []);
    } else {
      await toggle.click();
      const panel = page.getByRole("region", { name: "Subagents", exact: true });
      const stop = panel.getByRole("button", { name: "Stop subagent: Worker", exact: true });
      const save = panel.getByRole("button", { name: "Select model: Worker", exact: true });
      await stop.waitFor();
      if (scenario === "read-only") {
        assert.equal(await stop.isDisabled(), true); assert.equal(await save.isDisabled(), true); assert.deepEqual(writes, []);
      } else if (scenario.startsWith("mutation-")) {
        const healthyStop = panel.getByRole("button", { name: "Stop subagent: Healthy", exact: true });
        const healthySave = panel.getByRole("button", { name: "Select model: Healthy", exact: true });
        const beforeMutation = reads;
        const refreshed = page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/subagents"));
        await (scenario.startsWith("mutation-model-") ? save : stop).click(); await refreshed;
        await panel.getByRole("alert").getByText("Child operation failed", { exact: true }).waitFor();
        assert.equal(await toggle.count(), 1); assert.equal(await panel.isVisible(), true);
        assert.ok(reads > beforeMutation, "单节点失败后自动刷新目录");
        assert.equal(await healthyStop.isEnabled(), true); assert.equal(await healthySave.isEnabled(), true);
        assert.equal(await panel.getByText(/^(?:Subagent stopped|Subagent model updated)$/).count(), 0, "失败不能伪报操作成功");
        const healthyRefreshed = page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/subagents"));
        await healthyStop.click(); await healthyRefreshed;
        await panel.getByText("Subagent stopped", { exact: true }).waitFor();
        assert.match(writes.at(-1).path, /\/subagents\/healthy%2Fworker%25\/interrupt$/);
        await healthySave.click(); await panel.getByText("Subagent model updated", { exact: true }).waitFor();
        assert.match(writes.at(-1).path, /\/subagents\/healthy%2Fworker%25\/model$/);
        const beforeRefresh = reads;
        const manualRefresh = page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/subagents"));
        await panel.getByRole("button", { name: "Refresh", exact: true }).click(); await manualRefresh;
        assert.ok(reads > beforeRefresh, "失败后目录手动刷新仍然可用");
        assert.equal(await healthyStop.isEnabled(), true); assert.equal(await healthySave.isEnabled(), true);
        assert.equal(writes.length, 3, "失败操作不重放，健康节点仍可停止和切换模型");
      } else if (scenario === "denied") {
        const refreshed = page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/subagents"));
        await stop.click(); await refreshed;
        await panel.getByRole("alert").getByText("Child access denied", { exact: true }).waitFor();
        assert.equal(await panel.getByText("Subagent stopped", { exact: true }).count(), 0);
      } else if (scenario === "wrong-refresh-root") {
        directory.root_session_id = sourceID;
        const refreshed = page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/subagents"));
        await panel.getByRole("button", { name: "Refresh", exact: true }).click(); await refreshed;
        await panel.getByRole("alert").getByText("Could not load subagents", { exact: true }).waitFor();
        assert.equal(await stop.count(), 0); assert.equal(await save.count(), 0); assert.deepEqual(writes, []);
      } else if (scenario.endsWith("-change")) {
        if (scenario.startsWith("read-")) {
          holdRead = true;
          await panel.getByRole("button", { name: "Refresh", exact: true }).click(); await heldReadStarted;
          holdRead = false;
        } else {
          holdWrite = true; await stop.click();
          await page.waitForFunction(() => document.querySelector('.dsh-subagents button[aria-label="Stop subagent: Worker"]').disabled);
        }
        replaceIdentity();
        const replaced = page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/subagents"));
        await page.evaluate(chat => window.injectChat(chat), chat); await replaced;
        await page.getByRole("button", { name: /^Subagents/ }).click();
        await page.getByRole("button", { name: "Stop subagent: Replacement", exact: true }).waitFor();
        releaseRead(); releaseWrite();
        await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
        assert.equal(await page.getByRole("button", { name: "Stop subagent: Worker", exact: true }).count(), 0);
        assert.equal(await page.getByText("Stop requested; not yet confirmed", { exact: true }).count(), 0);
        assert.equal(writes.length, scenario.startsWith("read-") ? 0 : 1, "identity replacement never replays a mutation");
      } else {
        await stop.click(); await panel.getByText("Stop requested; not yet confirmed", { exact: true }).waitFor();
        assert.equal(await panel.getByText("Subagent stopped", { exact: true }).count(), 0);
        assert.match(await panel.innerText(), /Running/);
        await save.click(); await panel.getByText("Subagent model updated", { exact: true }).waitFor();
        assert.deepEqual(writes.at(-1).body, { provider: "provider", model: "reasoner" });
        await panel.getByRole("combobox", { name: "Reasoning effort: Worker", exact: true }).selectOption("low");
        const selected = page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/subagents/child/model"));
        await save.click(); await selected;
        assert.equal(writes.at(-1).body.reasoning_effort, "low");
        interruptStatus = 200; await stop.click(); await panel.getByText("Subagent stopped", { exact: true }).waitFor();
        await panel.getByText(/Idle/).waitFor();
        assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), true, "narrow chat stays within viewport");
      }
    }
    assert.deepEqual(errors, []);
  });
});
