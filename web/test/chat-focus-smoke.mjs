// Production navigation focus with touch input and delayed conversation snapshots.
// Run from the repository root through tools/run.sh.
import assert from "node:assert/strict";
import { mkdir, writeFile } from "node:fs/promises";
import { createRequire } from "node:module";
import path from "node:path";
import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { createTestViteServer, mockDesktopNavigation } from "./vite-fixture.mjs";

requireRunTemp();
const root = fileURLToPath(new URL("../../", import.meta.url));
const { chromium } = createRequire(path.join(process.env.SPOOL_NODE_MODULES || path.join(root, "web/node_modules"), "__chat_focus__.cjs"))("playwright");
const output = path.join(root, "build/artifacts/chat-focus");
const cleanup = [], reports = [];
const server = await createTestViteServer({ after: close => cleanup.push(close) }, {
  configFile: false, root: path.join(root, "web"), plugins: [react(), mockDesktopNavigation()],
  server: { host: "127.0.0.1", port: 0, hmr: false },
});
const makeChat = id => ({
  id, title: `Conversation ${id}`, project_id: "project", user_id: "owner", can_control: true,
  backend: "codex", status: "completed", updated_at: 1,
  turns: [{ id: `turn-${id}`, status: "completed", part_start: 0, input_end: 0, part_end: 1 }],
  transcript: { parts: [{ role: "assistant", kind: "text", text: `Response from ${id}` }] },
});
let browser;
try {
  await mkdir(output, { recursive: true });
  await server.listen();
  browser = await chromium.launch({ channel: "chrome", headless: true });
  for (const [width, desktop] of [[390, false], [900, false], [901, false], [1440, false], [900, true], [1440, true]]) {
    const mobile = width <= 900 && !desktop;
    const context = await browser.newContext({ viewport: { width, height: 844 }, isMobile: mobile, hasTouch: mobile, serviceWorkers: "block" });
    let release;
    const errors = [], chats = [makeChat("alpha-chat"), makeChat("beta-chat")];
    const report = { width, desktop, mobile, passed: false, errors };
    reports.push(report);
    try {
      const page = await context.newPage();
      page.setDefaultTimeout(10000);
      page.on("pageerror", error => errors.push(String(error)));
      await page.addInitScript(desktop => {
        localStorage.setItem("spool.ui-preferences.v1", JSON.stringify({ language: "en", theme: "light" }));
        if (desktop) {
          window.spoolDesktop = true;
          window.mygo = { platform: "darwin" };
        }
        window.WebSocket = class extends EventTarget { readyState = 0; send() {} close() { this.readyState = 3; } };
        window.composerFocusEvents = [];
        document.addEventListener("focusin", event => {
          if (event.target.id === "chat-message") window.composerFocusEvents.push(event.target.value);
        });
      }, desktop);
      let snapshotGate;
      await page.route("**/api/**", async route => {
        const request = route.request(), endpoint = new URL(request.url()).pathname;
        const json = value => route.fulfill({ contentType: "application/json", body: JSON.stringify(value) });
        if (endpoint === "/api/me") return json({ user: { id: "owner", nickname: "Owner" }, csrf: "fixture" });
        if (endpoint === "/api/version") return json({ version: "fixture" });
        if (endpoint === "/api/profiles") return json({ revision: 1, people: [{ id: "owner", nickname: "Owner" }] });
        if (endpoint === "/api/navigation") return json({ projects: [{ id: "project", name: "Project" }], chats });
        if (endpoint === "/api/agents") return json([{ backend: "codex", enabled: true, installed: true, catalog: { models: [] } }]);
        if (endpoint === "/api/permissions") return json({ backend: "codex", default: "ask", modes: [{ id: "ask", available: true }] });
        if (endpoint === "/api/chats" && request.method() === "POST") {
          const created = { ...makeChat("created-chat"), ...request.postDataJSON(), turns: [], transcript: { parts: [] } };
          chats.push(created);
          return json(created);
        }
        const chat = chats.find(item => endpoint.startsWith(`/api/chats/${item.id}`));
        if (endpoint.endsWith("/events")) {
          if (chat?.id === "beta-chat" && snapshotGate) await snapshotGate;
          return route.fulfill({ contentType: "text/event-stream", body: `event: snapshot\ndata: ${JSON.stringify(chat)}\n\n` });
        }
        if (endpoint.endsWith("/messages") && request.method() === "POST") {
          Object.assign(chat, makeChat(chat.id), { updated_at: 2 });
          return json(chat);
        }
        if (endpoint.endsWith("/workspace")) return json({ path: "/repo", kind: "main", available: true });
        if (endpoint.endsWith("/files")) return json({ path: ".", entries: [], truncated: false });
        if (endpoint.endsWith("/git")) return json({ repository: false });
        return json(chat || []);
      });
      const composer = page.locator("#chat-message");
      const click = locator => mobile ? locator.tap() : locator.click();
      const openSidebar = async () => {
        const open = page.getByRole("button", { name: "Open sidebar", exact: true });
        if (await open.isVisible()) await click(open);
      };
      const choose = async id => {
        await openSidebar();
        await click(page.locator(".nav-chat-open").filter({ hasText: `Conversation ${id}` }).first());
      };
      const resetFocusEvents = () => page.evaluate(() => { window.composerFocusEvents = []; });
      const assertNavigationFocus = async () => {
        if (!mobile) {
          await page.waitForFunction(() => document.activeElement?.id === "chat-message");
          return;
        }
        // Include queued animation frames so transient autofocus cannot open the IME unnoticed.
        await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
        assert.equal(await composer.evaluate(input => input === document.activeElement), false, `${width}px navigation leaves the composer unfocused`);
        assert.deepEqual(await page.evaluate(() => window.composerFocusEvents), [], `${width}px navigation never briefly focuses the composer`);
      };
      await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/?chat=alpha-chat`);
      await page.getByText("Response from alpha-chat", { exact: true }).waitFor();
      await assertNavigationFocus();
      await click(composer);
      assert.equal(await composer.evaluate(input => input === document.activeElement), true, "Manual input takes focus");
      await composer.fill("Unsent alpha draft");
      await resetFocusEvents();
      snapshotGate = new Promise(resolve => { release = resolve; });
      await choose("beta-chat");
      await page.waitForFunction(() => document.querySelector(".history")?.textContent.includes("Loading conversation…"));
      if (mobile) await assertNavigationFocus();
      release(); snapshotGate = undefined;
      await page.getByText("Response from beta-chat", { exact: true }).waitFor();
      assert.equal(await composer.isEnabled(), true);
      await assertNavigationFocus();
      await click(composer);
      assert.equal(await composer.evaluate(input => input === document.activeElement), true, "Tapping the loaded composer still focuses it");
      await resetFocusEvents();
      await choose("alpha-chat");
      await page.getByText("Response from alpha-chat", { exact: true }).waitFor();
      assert.equal(await composer.inputValue(), "Unsent alpha draft", "Switching restores the draft");
      await assertNavigationFocus();
      if (mobile) {
        await choose("alpha-chat");
        await assertNavigationFocus();
      }
      for (let attempt = 0; attempt < 2; attempt++) {
        await openSidebar();
        await click(page.getByRole("button", { name: "New chat in Project", exact: true }));
        await page.locator(".welcome").waitFor();
        await assertNavigationFocus();
      }
      await composer.fill("First message");
      await page.locator("form.composer").evaluate(form => form.requestSubmit());
      await page.getByText("Response from created-chat", { exact: true }).waitFor();
      assert.equal(await composer.evaluate(input => input === document.activeElement), true, "Sending the first message preserves manual input focus");
      assert.deepEqual(errors, []);
      report.passed = true;
      console.log(`PASS ${desktop ? "desktop" : "web"} ${width}px: initial selection, delayed snapshot, switching, restored drafts, repeated new chat, manual input and first send`);
    } finally {
      release?.();
      await context.close();
    }
  }
} finally {
  await browser?.close();
  for (const close of cleanup.reverse()) await close();
  await writeFile(path.join(output, "report.json"), JSON.stringify(reports, null, 2));
}
