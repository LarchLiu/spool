import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
import { createRequire } from "node:module";
import path from "node:path";
import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { createTestViteServer } from "./vite-fixture.mjs";

requireRunTemp();
const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../..");
const { chromium } = createRequire(path.join(root, "web/package.json"))("playwright");
const output = path.join(root, "build/artifacts/kanban-swipe");
const cleanup = [];
const server = await createTestViteServer({ after: (close) => cleanup.push(close) }, {
  configFile: false,
  root: path.join(root, "web"),
  plugins: [react()],
  server: { host: "127.0.0.1", port: 0, watch: null, hmr: false },
});

async function expectColumn(page, index) {
  await page.waitForFunction((index) => {
    const board = document.querySelector(".tf-columns");
    const column = board.children[index];
    return Math.abs(column.getBoundingClientRect().left - board.getBoundingClientRect().left - 16) < 2;
  }, index);
}

async function drag(page, from, to, during) {
  const cdp = await page.context().newCDPSession(page);
  const frame = () => page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  try {
    await cdp.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [from] });
    for (let step = 1; step <= 10; step++) {
      await cdp.send("Input.dispatchTouchEvent", {
        type: "touchMove",
        touchPoints: [{ x: from.x + (to.x - from.x) * step / 10, y: from.y + (to.y - from.y) * step / 10 }],
      });
      await frame();
      if (step === 5 || step === 9) await during?.(step);
    }
    await cdp.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
  } finally {
    await cdp.detach();
  }
}

let browser;
try {
  await mkdir(output, { recursive: true });
  await server.listen();
  browser = await chromium.launch({ channel: "chrome", headless: true });
  for (const width of [360, 500, 720]) {
    const context = await browser.newContext({ viewport: { width, height: 800 }, hasTouch: true, isMobile: true, serviceWorkers: "block" });
    try {
      const page = await context.newPage();
      page.setDefaultTimeout(10000);
      const errors = [];
      page.on("pageerror", (error) => errors.push(String(error)));
      await page.addInitScript(() => localStorage.setItem("spool.ui-preferences.v1", JSON.stringify({ language: "en", theme: "light" })));
      const items = Array.from({ length: 24 }, (_, i) => ({
        id: `item-${i}`, project_id: "project", title: `Planning item ${i}`, description: "", acceptance: "",
        status: "draft", priority: "P2", assignee: "owner", labels: ["delivery"], collections: [],
        version: 1, content_version: 1, archived: false, deleted: false,
      }));
      await page.route("**/api/**", async (route) => {
        const pathname = new URL(route.request().url()).pathname;
        const json = (value) => route.fulfill({ contentType: "application/json", body: JSON.stringify(value) });
        if (pathname === "/api/me") return json({ user: { id: "owner" }, csrf: "fixture" });
        if (pathname === "/api/projects") return json([{ id: "project", name: "Planning" }]);
        if (pathname === "/api/profiles") return json({ people: [] });
        if (pathname === "/api/project-plugins/project/kanban") return json({ items, collections: [], views: [], tasks: [], can_edit: true });
        throw new Error(`Unexpected request: ${pathname}`);
      });
      await page.goto(server.resolvedUrls.local[0] + "kanban.html?project=project&account=owner");
      const viewport = page.locator(".tf-columns");
      const left = () => viewport.evaluate((element) => element.scrollLeft);
      await page.locator(".tf-card-open").first().waitFor();
      const brand = page.locator(".tf-board-brand");
      assert.equal(await brand.getByText("Kanban", { exact: true }).isVisible(), false);
      await brand.getByRole("heading", { name: "Planning", exact: true }).waitFor();
      await page.setViewportSize({ width: 1024, height: 800 });
      const title = await brand.getByText("Kanban", { exact: true }).boundingBox();
      const project = await brand.getByText("Planning", { exact: true }).boundingBox();
      assert.ok(title.x + title.width <= project.x, "Project name follows Kanban on wide screens");
      await page.setViewportSize({ width, height: 800 });
      await expectColumn(page, 0);
      const card = await page.locator(".tf-card-open").first().boundingBox();
      const from = { x: card.x + card.width * 0.88, y: card.y + 25 };
      let halfway = 0;
      await drag(page, from, { x: card.x + card.width * 0.12, y: from.y }, async (step) => {
        const progress = await left();
        assert.ok(progress > 20 && progress < width, `width=${width}: continuous progress before touchEnd: ${progress}`);
        if (step === 5) halfway = progress;
        else assert.ok(progress > halfway + 20, "the column must continue following the finger");
      });
      await expectColumn(page, 1);
      assert.equal(await page.locator(".tf-item-detail").count(), 0, "dragging on a card must not open it");
      const ready = await page.locator('.tf-column[aria-label="Ready"]').boundingBox();
      const start = await left();
      await drag(page, { x: ready.x + ready.width * 0.12, y: ready.y + 100 },
        { x: ready.x + ready.width * 0.88, y: ready.y + 100 }, async () => {
          assert.ok(await left() < start - 20, "empty columns must follow backward drags too");
        });
      await expectColumn(page, 0);
      const cards = page.locator('.tf-column[aria-label="Draft"] .tf-column-items');
      const bounds = await cards.boundingBox();
      const heading = page.locator('.tf-column[aria-label="Draft"] h2');
      const top = await heading.evaluate((element) => element.getBoundingClientRect().top);
      const x = bounds.x + bounds.width / 2;
      await drag(page, { x, y: bounds.y + 260 }, { x, y: bounds.y + 60 });
      await page.waitForFunction(() => document.querySelector(".tf-column-items").scrollTop > 50);
      await expectColumn(page, 0);
      assert.equal(await heading.evaluate((element) => element.getBoundingClientRect().top), top);
      await cards.evaluate((element) => element.scrollTop = 0);
      await page.locator(".tf-card-open").first().tap();
      await page.locator(".tf-item-detail").waitFor();
      await page.locator(".tf-item-detail").getByRole("button", { name: "Close", exact: true }).click();
      await page.screenshot({ path: path.join(output, `board-${width}.png`), animations: "disabled" });
      assert.deepEqual(errors, []);
    } finally {
      await context.close();
    }
  }
  console.log("Kanban touch passed at 360/500/720px: continuous native dragging before release, snapping, both directions, vertical scrolling, no accidental card opens, normal taps.");
} finally {
  await browser?.close();
  for (const close of cleanup.reverse()) await close();
}
