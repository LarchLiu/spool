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
const { chromium } = createRequire(
  path.join(process.env.SPOOL_NODE_MODULES || path.join(root, "web/node_modules"), "__kanban.cjs"),
)("playwright");
const output = path.join(root, "build/artifacts/kanban-assignee");
const cleanup = [];
const server = await createTestViteServer({ after: (close) => cleanup.push(close) }, {
  configFile: false,
  root: path.join(root, "web"),
  plugins: [react()],
  server: { host: "127.0.0.1", port: 0, watch: null, hmr: false },
});
const account = "100000001", colleague = "100000002";
const project = { id: "project-one", name: "Planning", can_create: true };
let browser;
try {
  await mkdir(output, { recursive: true });
  await server.listen();
  browser = await chromium.launch({ channel: "chrome", headless: true });
  for (const width of [1280, 500]) {
    const context = await browser.newContext({ viewport: { width, height: 900 }, serviceWorkers: "block" });
    let releaseProfiles;
    const profilesReady = new Promise((resolve) => { releaseProfiles = resolve; });
    try {
      const page = await context.newPage();
      page.setDefaultTimeout(10000);
      const errors = [], writes = [], items = [];
      page.on("pageerror", (error) => errors.push(String(error)));
      await page.addInitScript(() => {
        localStorage.setItem("spool.ui-preferences.v1", JSON.stringify({ language: "en", theme: "light" }));
      });
      await page.route("**/api/**", async (route) => {
        const request = route.request(), pathname = new URL(request.url()).pathname;
        const json = (data) => route.fulfill({ contentType: "application/json", body: JSON.stringify(data) });
        if (pathname === "/api/me") return json({ user: { id: account, nickname: "Owner" }, csrf: "fixture" });
        if (pathname === "/api/projects") return json([project]);
        if (pathname === "/api/profiles") {
          await profilesReady;
          return json({ revision: 1, people: [
            { id: account, nickname: "Owner" },
            { id: colleague, nickname: "Reviewer", source_server_id: "office", source_server_name: "Office" },
          ] });
        }
        if (pathname === "/api/project-plugins/project-one/kanban")
          return json({ items, collections: [], views: [], tasks: [], can_edit: true, next_cursor: "" });
        if (pathname === "/api/project-plugins/project-one/kanban/items") {
          const input = request.postDataJSON();
          writes.push(input);
          const saved = { ...input, id: input.id || "item-one", version: input.version + 1 };
          const index = items.findIndex((item) => item.id === saved.id);
          if (index < 0) items.push(saved);
          else items[index] = saved;
          return json(saved);
        }
        throw new Error(`Unexpected API request: ${pathname}`);
      });
      await page.goto(server.resolvedUrls.local[0] + `kanban.html?project=${project.id}&account=${account}`);
      const add = page.locator(".tf-board-content-header").getByRole("button", { name: "Add item", exact: true });
      await page.waitForFunction(() => !document.querySelector(".tf-board-content-header .tf-primary")?.disabled);
      await add.click();
      const detail = page.locator(".tf-item-detail");
      const assignee = detail.getByRole("button", { name: "Assignee", exact: true });
      assert.equal(await assignee.innerText(), "Assigned to me");
      await detail.getByRole("textbox", { name: "Title", exact: true }).fill("Keep my draft");
      releaseProfiles();
      await assignee.filter({ hasText: "Owner" }).waitFor();
      assert.equal(await detail.getByRole("textbox", { name: "Title", exact: true }).inputValue(), "Keep my draft");
      await assignee.click();
      assert.deepEqual(await page.getByRole("option").allTextContents(), ["Unassigned", "Owner", "Reviewer · Office"]);
      await page.getByRole("option", { name: "Reviewer · Office", exact: true }).click();
      await page.screenshot({ path: path.join(output, `form-${width}.png`), animations: "disabled" });
      await detail.getByRole("button", { name: "Save", exact: true }).click();
      await detail.waitFor({ state: "hidden" });
      assert.equal(writes.at(-1).assignee, colleague);
      await page.locator(".tf-card-open").filter({ hasText: "Reviewer · Office" }).waitFor({ state: "attached" });
      await page.getByRole("button", { name: "Group by", exact: true }).click();
      await page.getByRole("option", { name: "Assignee", exact: true }).click();
      await page.locator('.tf-column[aria-label="Reviewer · Office"]').waitFor();
      await page.getByRole("tab", { name: "Table", exact: true }).click();
      const row = page.getByRole("row").filter({ hasText: "Keep my draft" });
      assert.ok((await row.innerText()).includes("Reviewer · Office"));
      await row.click();
      assert.equal(await assignee.innerText(), "Reviewer · Office");
      await assignee.click();
      await page.getByRole("option", { name: "Unassigned", exact: true }).click();
      await detail.getByRole("button", { name: "Save", exact: true }).click();
      await detail.waitFor({ state: "hidden" });
      assert.equal(writes.at(-1).assignee, "");
      await row.filter({ hasText: "Unassigned" }).waitFor();
      assert.deepEqual(errors, []);
    } finally {
      releaseProfiles();
      await context.close();
    }
  }
  console.log("Kanban assignees passed: delayed profiles preserve drafts, nicknames, server names, saved IDs, cards, groups, table, unassigned, desktop/mobile.");
} finally {
  await browser?.close();
  for (const close of cleanup.reverse()) await close();
}
