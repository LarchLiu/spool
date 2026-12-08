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
      let collections = [], views = [];
      const viewWrites = [];
      page.on("pageerror", (error) => errors.push(String(error)));
      await page.addInitScript(() => {
        localStorage.setItem("spool.ui-preferences.v1", JSON.stringify({ language: "en", theme: "light" }));
      });
      await page.route("**/api/**", async (route) => {
        const request = route.request();
        const { pathname, searchParams } = new URL(request.url());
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
        if (pathname === "/api/project-plugins/project-one/kanban") {
          const search = searchParams.get("search") || "";
          const selected = searchParams.get("collections") || "";
          const matches = items
            .filter((item) => `${item.title} ${item.description}`.includes(search) && (!selected || item.collections?.includes(selected)))
            .map((item) => ({ ...item, labels: null, collections: item.collections?.length ? item.collections : null }));
          return json({ items: matches, collections, views, can_edit: true, next_cursor: "" });
        }
        if (pathname.endsWith("/chats")) return json({items:[],next_cursor:""});
        if (pathname === "/api/project-plugins/project-one/kanban/items") {
          const input = request.postDataJSON();
          writes.push(input);
          const saved = { ...input, id: input.id || "item-one", number: input.number || 12, version: input.version + 1 };
          const index = items.findIndex((item) => item.id === saved.id);
          if (index < 0) items.push(saved);
          else items[index] = saved;
          return json(saved);
        }
        if (pathname === "/api/project-plugins/project-one/kanban/views") {
          const input = request.postDataJSON();
          viewWrites.push(input);
          if (input.version !== views[0].version) {
            return route.fulfill({
              status: 409,
              contentType: "application/json",
              body: JSON.stringify({ error: "The resource changed; refresh before retrying" }),
            });
          }
          const saved = { ...views[0], ...input, version: input.version + 1 };
          views = [saved];
          return json(saved);
        }
        throw new Error(`Unexpected API request: ${pathname}`);
      });
      await page.goto(server.resolvedUrls.local[0] + `kanban.html?project=${project.id}&account=${account}`);
      const add = page.locator(".tf-board-content-header").getByRole("button", { name: "Add thread", exact: true });
      await page.waitForFunction(() => !document.querySelector(".tf-board-content-header .tf-primary")?.disabled);
      await add.click();
      const detail = page.locator(".tf-item-detail");
      const assignee = detail.getByRole("button", { name: "Assignee", exact: true });
      assert.equal(await assignee.innerText(), "Assigned to me");
      await detail.getByRole("textbox", { name: "Title", exact: true }).fill("Keep my draft");
      await detail.getByRole("textbox", { name: "Description", exact: true }).fill("after review");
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
      assert.equal(await page.locator(".tf-card-open strong").innerText(),"#12 Keep my draft");
      await page.locator(".tf-card-open").filter({ hasText: "Reviewer · Office" }).waitFor({ state: "attached" });
      await page.getByRole("button", { name: "Group by", exact: true }).click();
      await page.getByRole("option", { name: "Assignee", exact: true }).click();
      await page.locator('.tf-column[aria-label="Reviewer · Office"]').waitFor();
      await page.getByRole("tab", { name: "Table", exact: true }).click();
      const row = page.getByRole("row").filter({ hasText: "Keep my draft" });
      assert.ok((await row.innerText()).includes("Reviewer · Office"));
      assert.equal(await row.getByRole("button").first().innerText(),"#12 Keep my draft");
      await row.click();
      assert.equal(await assignee.innerText(), "Reviewer · Office");
      assert.equal(await detail.getByRole("button", { name: "Convert to task", exact: true }).count(), 0);
      assert.equal(await page.getByRole("columnheader", { name: "Tasks", exact: true }).count(), 0);
      assert.equal(await detail.getByRole("textbox", { name: "Labels", exact: true }).inputValue(), "");
      await detail.getByRole("button", { name: "Status", exact: true }).click();
      await page.getByRole("option", { name: "Canceled", exact: true }).waitFor();
      await page.getByRole("option", { name: "Working", exact: true }).click();
      await assignee.click();
      await page.getByRole("option", { name: "Unassigned", exact: true }).click();
      await detail.getByRole("button", { name: "Save", exact: true }).click();
      await detail.waitFor({ state: "hidden" });
      assert.equal(writes.at(-1).assignee, "");
      assert.equal(writes.at(-1).status, "running");
      await row.filter({ hasText: "Unassigned" }).waitFor();
      if (width <= 720) await page.getByRole("button", { name: "Open sidebar", exact: true }).click();
      const search = page.getByRole("textbox", { name: "Search threads", exact: true });
      await search.fill("no matching card");
      await row.waitFor({ state: "detached" });
      await search.fill("draft after");
      if (width <= 720) await page.locator("#board-navigation").getByRole("button", { name: "Close sidebar", exact: true }).click();
      await row.waitFor();
      await page.getByRole("button", { name: "Group by", exact: true }).click();
      await page.getByRole("option", { name: "Status", exact: true }).click();
      await page.getByRole("tab", { name: "Kanban", exact: true }).click();
      const canceled = page.locator('.tf-column[aria-label="Canceled"]');
      await canceled.waitFor({ state: "attached" });
      assert.equal(await canceled.locator(".tf-card-open").count(), 0);
      if (width > 720) {
        const transfer = await page.evaluateHandle(() => new DataTransfer());
        const card = page.locator(".tf-board-card").filter({ hasText: "Keep my draft" });
        await card.dispatchEvent("dragstart", { dataTransfer: transfer });
        await canceled.dispatchEvent("drop", { dataTransfer: transfer });
        await canceled.locator(".tf-card-open").waitFor({ state: "attached" });
        assert.equal(writes.at(-1).status, "canceled");

        collections = [{ id: "to-delete", name: "Transient collection" }];
        views = [{
          id: "personal-view", name: "Personal filter", version: 1, schema_version: 1,
          type: "table", collections: ["to-delete"], search: "", priority: "", assignee: "", order: null,
        }];
        items[0].collections = ["to-delete"];
        const refresh = page.getByRole("button", { name: "Refresh", exact: true });
        await refresh.click();
        await page.getByRole("button", { name: "Personal filter", exact: true }).click();
        await row.waitFor();
        collections = [];
        views = [{ ...views[0], version: 2, collections: [] }];
        items[0].collections = [];
        const updated = page.waitForResponse((response) => {
          const url = new URL(response.url());
          return url.pathname.endsWith("/kanban") && url.searchParams.get("collections") === "";
        });
        await refresh.click();
        await updated;
        await row.waitFor();
        await page.getByRole("button", { name: "Edit", exact: true }).click();
        await page.getByRole("textbox", { name: "View name", exact: true }).fill("Renamed filter");
        await page.getByRole("button", { name: "Save", exact: true }).click();
        await page.getByRole("button", { name: "Renamed filter", exact: true }).waitFor();
        assert.deepEqual(viewWrites.at(-1).collections, []);
        assert.equal(viewWrites.at(-1).version, 2);

        await page.getByRole("button", { name: "Renamed filter", exact: true }).click();
        views = [{ ...views[0], version: 4, descending: true }];
        const refreshed = page.waitForResponse((response) => new URL(response.url()).pathname.endsWith("/kanban"));
        await refresh.click();
        await refreshed;
        await page.getByRole("button", { name: "Edit", exact: true }).click();
        await page.getByRole("textbox", { name: "View name", exact: true }).fill("Local edit");
        await page.getByRole("button", { name: "Save", exact: true }).click();
        await page.getByRole("alert").filter({ hasText: "The resource changed" }).waitFor();
        assert.equal(viewWrites.at(-1).version, 3);
        assert.equal(views[0].descending, true);
      }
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
