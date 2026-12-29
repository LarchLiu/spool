import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { createTestViteServer } from "./vite-fixture.mjs";

const backend = "deepseek-harness";
const harness = `
import React from 'react';
import {createRoot} from 'react-dom/client';
import {WikiQuestionWindow} from '/src/wiki/question-window.tsx';
import '/src/style.css';
import '/src/wiki/reader.css';
const request = async (path, body) => {
  const response = await fetch('/fixture/' + path, body === undefined ? {} : {
    method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify(body)
  });
  const value = await response.json();
  if (!response.ok) throw new Error(value.error);
  return value;
};
const host = {project: 'project-fixture', account: 'user-fixture', server: 'local', locale: 'en', t: key => key,
  questions: {agents: () => request('agents'), permissions: () => request('permissions'),
    read: () => request('chat'), send: (id, input) => request('messages', input),
    stop: (id, turn) => request('stop', {turn_id: turn})}};
createRoot(document.getElementById('root')).render(React.createElement(WikiQuestionWindow, {
  host, open: true, document: {path: 'index.md', title: 'Overview'}, revision: 'pinned',
  initialChatID: 'wiki-fixture', components: {}, onClose() {}, onChatChange() {}
}));
`;

// 只替换宿主 HTTP 边界，实际窗口、输入框、补充、排队和 Stop 使用生产组件。
test("DSH Wiki 窗口保留独立 Stop，同范围补充与下一轮排队兼容旧服务器", {
  skip: !process.env.CHROME_BIN && "需要 CHROME_BIN", timeout: 60_000,
}, async context => {
  requireRunTemp();
  const server = await createTestViteServer(context, {
    root: fileURLToPath(new URL("..", import.meta.url)), configFile: false, logLevel: "error",
    server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" },
    plugins: [{ name: "wiki-question-test", resolveId: id => id === "virtual:wiki-question" ? "\0wiki-question" : null,
      load: id => id === "\0wiki-question" ? harness : null }],
  });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
  context.after(() => browser.close());
  const origin = `http://127.0.0.1:${server.httpServer.address().port}`;
  for (const capability of [false, true]) for (const width of [390, 1100]) await context.test(`${capability ? "new" : "old"} server / ${width}px`, async check => {
    const page = await browser.newPage({ locale: "en-US", viewport: { width, height: 850 } });
    check.after(() => page.close()); page.setDefaultTimeout(8_000);
    const requests = [], errors = [];
    let refuse = false;
    let chat = { id: "wiki-fixture", project_id: "project-fixture", backend, status: "running", updated_at: 1,
      model: "fixture-model", permission_mode: "read-only", can_control: true,
      transcript: { parts: [{ role: "user", kind: "text", text: "Wiki question:\nOriginal question" }] },
      turns: [{ id: "active", status: "running", part_start: 0, input_end: 1, part_end: 1 }] };
    page.on("pageerror", error => errors.push(error.message));
    await page.route("**/wiki-question-fixture", route => route.fulfill({ contentType: "text/html",
      body: '<div id="root" class="wiki-shell"></div><script type="module" src="/@id/virtual:wiki-question"></script>' }));
    await page.route("**/fixture/**", async route => {
      const path = new URL(route.request().url()).pathname;
      if (path.endsWith("/agents")) return route.fulfill({ json: { can_ask: true, ...(capability ? { wiki_steering: true } : {}),
        agents: ["codex", backend].map(backend => ({ backend, enabled: true, installed: true,
          catalog: { models: [{ model: "fixture-model", displayName: "Fixture model" }] } })) } });
      if (path.endsWith("/permissions")) return route.fulfill({ json: { default: "read-only", current: "read-only", modes: [{ id: "read-only", available: true }] } });
      if (route.request().method() === "POST") {
        const body = route.request().postDataJSON(); requests.push({ path, body });
        if (path.endsWith("/messages") && body.backend !== backend)
          return route.fulfill({ status: 409, json: { error: "Cannot change backend while running" } });
        if (refuse && path.endsWith("/messages")) return route.fulfill({ status: 409, json: { error: "Snapshot changed" } });
        if (path.endsWith("/messages")) {
          const parts = [...chat.transcript.parts, { role: "user", kind: "text", text: "Wiki question:\n" + body.question }];
          chat = { ...chat, updated_at: chat.updated_at + 1, transcript: { parts }, turns: [{ ...chat.turns[0], part_end: parts.length }] };
        } else if (path.endsWith("/stop")) chat = { ...chat, updated_at: chat.updated_at + 1, status: "completed",
          agent_state: { status: "ready", connected: true }, turns: [{ ...chat.turns[0], status: "stopped" }] };
        else throw new Error("Unexpected fixture write");
      }
      return route.fulfill({ json: chat });
    });
    await page.goto(origin + "/wiki-question-fixture");
    await page.getByText("Original question", { exact: true }).waitFor();
    const editor = page.getByRole("textbox", { name: "Ask a question", exact: true });
    const stop = page.getByRole("button", { name: "Stop response", exact: true });
    const supplement = page.getByRole("button", { name: "Supplement current Wiki answer", exact: true });
    const queue = page.getByRole("button", { name: "Queue next Wiki question", exact: true });
    await editor.fill("Keep draft"); await stop.waitFor();
    if (capability) {
      await supplement.click(); await page.waitForFunction(() => document.querySelector('textarea[aria-label="Ask a question"]').value === "");
      await editor.fill("Next question"); await queue.click();
      await page.waitForFunction(() => document.querySelector('textarea[aria-label="Ask a question"]').value === "");
      assert.deepEqual(requests.map(value => value.body), [
        { question: "Keep draft", document: "index.md", revision: "pinned", backend, files: [], delivery: "steer" },
        { question: "Next question", document: "index.md", revision: "pinned", backend, files: [], delivery: "queue" },
      ]);
      refuse = true; await editor.fill("Rejected question"); await supplement.click();
      await page.getByText("Snapshot changed", { exact: true }).waitFor();
      assert.equal(await editor.inputValue(), "Rejected question");
      chat = { ...chat, updated_at: chat.updated_at + 1, agent_state: { status: "recovering", connected: false } };
      await page.waitForFunction(() => document.querySelector('button[aria-label="Supplement current Wiki answer"]').disabled);
      assert.equal(await queue.isDisabled(), true); assert.equal(await stop.isEnabled(), true);
      assert.equal(await editor.inputValue(), "Rejected question");
      const box = await supplement.boundingBox(); assert.ok(box && box.x >= 0 && box.x + box.width <= width);
    } else {
      assert.equal(await supplement.count(), 0); assert.equal(await queue.count(), 0);
      assert.deepEqual(requests, []);
    }
    const draft = await editor.inputValue(); await stop.click(); await stop.waitFor({ state: "detached" });
    assert.deepEqual(requests.at(-1), { path: "/fixture/stop", body: { turn_id: "active" } });
    assert.equal(await editor.inputValue(), draft);
    assert.equal(await page.getByRole("button", { name: "No tools · Wiki snapshot only", exact: true }).isDisabled(), true,
      "Stop 后仍跟随恢复会话的 DSH，而不是默认 Codex");
    refuse = false;
    await editor.fill("Follow-up after Stop"); await page.getByRole("button", { name: "Send message", exact: true }).click();
    await page.waitForFunction(() => document.querySelector('textarea[aria-label="Ask a question"]').value === "");
    assert.deepEqual(requests.at(-1), { path: "/fixture/messages", body: {
      question: "Follow-up after Stop", document: "index.md", revision: "pinned", backend, files: [],
    } }, "空闲 DSH 请求保留 backend，省略默认配置和 delivery，兼容旧服务器");
    assert.deepEqual(errors, []);
  });
});
