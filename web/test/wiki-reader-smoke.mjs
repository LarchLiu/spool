// Production Wiki page and host entry, real published artifacts, isolated browser.
import assert from "node:assert/strict";
import { readFile, mkdir, writeFile } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { createRequire } from "node:module";
import react from "@vitejs/plugin-react";
import { createTestViteServer } from "./vite-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
requireRunTemp();
const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../..");
const output = process.env.SPOOL_WIKI_ARTIFACTS || path.join(root, "build/artifacts/wiki-reader");
const require = createRequire(path.join(process.env.SPOOL_NODE_MODULES || path.join(root, "web/node_modules"), "__wiki__.cjs"));
const { chromium } = require("playwright");
const cleanup = [], report = [];
const wiki = path.join(root, "docs/business-wiki");
const state = JSON.parse(await readFile(path.join(wiki, ".business-wiki-state.json"), "utf8"));
const revisions = [];
for (let id = state.revision_id; id;) {
  const revision = JSON.parse(await readFile(path.join(wiki, ".wiki-history/revisions", id, "revision.json"), "utf8"));
  revisions.push(revision); id = revision.parent_revision_id;
}
// Overlay shareable summaries without changing immutable snapshots.
const revisionContext = {
  id: "revision-task-rounds", previous_revision_id: revisions[1]?.revision_id || null,
  requests: [
    { text: "改写权限说明并保留源码依据。", status: "superseded", resolution: "后续要求明确只调整术语，保留原有结构。", files: ["overview.md"] },
    { text: "统一权限术语，补充 Android 入口差异及 `<activity>` 配置。", status: "partial", resolution: "已调整术语；源码未实现的入口保留未知说明。", files: ["overview.md", "domains/access.md"] },
  ],
};
revisions[0] = { ...revisions[0], kind: "revise", summary: "修订权限术语与客户端差异", revision_context: revisionContext };
async function bundle(revision) {
  const directory = path.join(wiki, ".wiki-history/revisions", revision.revision_id);
  const documents = await Promise.all(Object.keys(revision.files).filter(p => p.endsWith(".md")).map(async p => {
    const content = await readFile(path.join(directory, "files", p), "utf8");
    return { path: p, content, title: content.match(/^# (.+)$/m)?.[1] || p };
  }));
  return { project_id: "project-123", project_name: "Spool", account_id: "account-123", status: revision.validation === "passed" ? "published" : "unverified", updating: false, documents,
    state: JSON.parse(await readFile(path.join(directory, "state.json"), "utf8")), revision, revisions,
    graph: JSON.parse(await readFile(path.join(directory, "files/impact-graph.json"), "utf8")), changes: await readFile(path.join(directory, "changes.md"), "utf8") };
}
const bundles = new Map(await Promise.all(revisions.map(async r => [r.revision_id, await bundle(r)])));
const latest = bundles.get(state.revision_id);
const source = `import React from 'react';import{createRoot}from'react-dom/client';import{ProjectPluginActions}from'/src/project-plugins.tsx';import{translator}from'/src/i18n.ts';import'/src/style.css';createRoot(document.getElementById('root')).render(<div className="project-row" style={{width:270,margin:20}}><span className="project-toggle">Spool</span><div className="project-actions"><ProjectPluginActions project="project-123" name="Spool" account="account-123" server="Development" disabled={false} t={translator('en')}/><button className="project-new icon" aria-label="New chat">+</button></div></div>);`;
const plugin = { name: "wiki-host-fixture", resolveId: id => id === "/__wiki-host.tsx" ? id : undefined, load: id => id === "/__wiki-host.tsx" ? source : undefined,
  configureServer(server) { server.middlewares.use(async (req, res, next) => { if (req.url !== "/__wiki-host") return next();res.setHeader("Content-Type", "text/html");res.end(await server.transformIndexHtml(req.url, '<!doctype html><div id="root"></div><script type="module" src="/__wiki-host.tsx"></script>')); }); } };
const server = await createTestViteServer({ after: f => cleanup.push(f) }, { configFile: false, root: path.join(root, "web"), plugins: [react(), plugin], server: { host: "127.0.0.1", port: 0 } });
let browser;
async function assertContextHeading(page, project, server) {
  const name = page.locator(".wiki-context h1"), serverName = page.locator(".wiki-context-server");
  assert.equal(await name.textContent(), project);
  assert.equal(await serverName.textContent(), server);
  assert.equal(await name.getAttribute("title"), project);
  assert.equal(await serverName.getAttribute("title"), server);
  const projectBox = await name.boundingBox(), serverBox = await serverName.boundingBox(), heading = await page.locator(".wiki-context-heading").boundingBox();
  assert.ok(serverBox.x > projectBox.x + projectBox.width, "Server follows the project name");
  assert.ok(serverBox.y >= projectBox.y && serverBox.y < projectBox.y + projectBox.height, "Project and server share one line");
  assert.ok(serverBox.x + serverBox.width <= heading.x + heading.width + 1, "Names stay inside the sidebar");
}
try {
  await mkdir(output, { recursive: true }); await server.listen();
  browser = await chromium.launch({ channel: "chrome", headless: true });
  const base = server.resolvedUrls.local[0];
  for (const [width, theme, locale] of [[1440,"light","en"],[390,"light","zh-CN"],[1440,"dark","en"],[390,"dark","zh-CN"]]) {
    const context = await browser.newContext({ viewport: { width, height: 950 }, serviceWorkers: "block" });
    const errors = []; let revoked = false, empty = false, holdComparison = false;
    const comparisonGate = Promise.withResolvers();
    try {
      await context.addInitScript(({ theme, locale }) => localStorage.setItem("spool.ui-preferences.v1", JSON.stringify({ theme, language: locale })), { theme, locale });
      await context.route("**/api/**", async route => {
        assert.equal(route.request().method(), "GET", "Reading never creates an agent task or writes artifacts");
        const url = new URL(route.request().url());
        if (url.pathname === "/api/me") return route.fulfill({ json: { user: { id: "account-123" }, csrf: "wiki-csrf" } });
        assert.equal(url.searchParams.get("account"), "account-123");
        if (revoked) return route.fulfill({ status: 403, json: { error: "Project access revoked" } });
        if (url.pathname.endsWith("/source")) return route.fulfill({ json: { path: url.searchParams.get("path"), name: "source.go", kind: "text", content: "package example\n\n// Authorized current source\nfunc Example() {}", media_type: "text/plain", truncated: false } });
        assert.equal(url.pathname, "/api/project-plugins/project-123/wiki");
        const version = url.searchParams.get("revision");
        if (holdComparison && version) {
          await comparisonGate.promise;
          return route.abort().catch(() => {});
        }
        const result = empty ? { ...latest, status: "missing", documents: [], revisions: [], revision: null } : bundles.get(version) || latest;
        return route.fulfill({ json: { ...result, history_incomplete: width < 720 } });
      });
      const page = await context.newPage(); page.on("pageerror", e => errors.push(String(e))); page.setDefaultTimeout(15_000);
      await page.goto(base + "wiki.html?project=project-123&account=account-123&server=Development");
      await page.locator(".wiki-article h1").waitFor();
      assert.equal(await page.locator(".wiki-document-list button").count(), latest.documents.length);
      assert.deepEqual(await page.locator(".wiki-document-list button").evaluateAll(nodes => nodes.slice(0,2).map(n => n.textContent)), [latest.documents.find(d => d.path === "index.md").title, latest.documents.find(d => d.path === "overview.md").title]);
      const brand = page.locator(".wiki-brand");
      const title = brand.getByText("Wiki", { exact: true });
      const projectName = brand.getByText("Spool", { exact: true });
      assert.equal(await projectName.isVisible(), true);
      if (width < 720) {
        await page.setViewportSize({ width: 320, height: 950 });
        assert.equal(await title.isVisible(), false);
        const toolbar = await page.locator(".wiki-toolbar").boundingBox();
        for (const button of await page.locator(".wiki-toolbar button:visible").all()) {
          const bounds = await button.boundingBox();
          assert.ok(bounds.x >= toolbar.x && bounds.x + bounds.width <= toolbar.x + toolbar.width, "All narrow toolbar actions stay within 320px");
        }
        assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false);
        await page.setViewportSize({ width, height: 950 });
        const navigationButton = page.locator(".wiki-mobile-navigation");
        const navigationBox = await navigationButton.boundingBox(), logo = await page.locator(".wiki-brand-mark").boundingBox();
        assert.ok(navigationBox.x + navigationBox.width <= logo.x, "Mobile navigation precedes the Wiki logo");
        await navigationButton.click();
        assert.equal(await navigationButton.getAttribute("aria-expanded"), "true");
      } else {
        const titleBox = await title.boundingBox(), projectBox = await projectName.boundingBox();
        assert.ok(titleBox.x + titleBox.width <= projectBox.x, "Project name follows Wiki on wide screens");
      }
      await assertContextHeading(page, "Spool", "Development");
      const navigation = page.locator(".wiki-document-list");
      const groups = navigation.locator("details");
      const overviewGroup = groups.nth(0), domainGroup = groups.nth(1), flowGroup = groups.nth(2);
      assert.deepEqual(await groups.evaluateAll(nodes => nodes.map(n => n.open)), [true, true, true, true], "Document groups start expanded");
      const index = latest.documents.find(d => d.path === "index.md");
      const indexEntry = overviewGroup.getByRole("button", { name: index.title, exact: true });
      await overviewGroup.locator("summary").click();
      assert.equal(await indexEntry.isVisible(), false, "Collapsing a group hides its documents");
      assert.equal(await flowGroup.locator("button").first().isVisible(), true, "Other groups stay open");
      assert.equal(await page.locator(".wiki-article h1").isVisible(), true, "Collapsing the current group keeps the article");
      await overviewGroup.locator("summary").press("Space"); assert.equal(await indexEntry.isVisible(), true);
      await overviewGroup.locator("summary").press("Enter"); assert.equal(await indexEntry.isVisible(), false);
      await domainGroup.locator("summary").click();
      assert.equal(await domainGroup.locator("button").first().isVisible(), false);
      const search = page.getByRole("textbox", { name: locale === "en" ? "Search documents" : "搜索文档", exact: true });
      const domainDoc = latest.documents.find(d => d.path.startsWith("domains/"));
      await search.fill(domainDoc.path);
      const matchingGroup = groups.filter({ has: page.getByRole("button", { name: domainDoc.title, exact: true, includeHidden: true }) });
      await matchingGroup.getByRole("button", { name: domainDoc.title, exact: true }).waitFor({ state: "visible" });
      assert.equal(await matchingGroup.locator("summary span").textContent(), String(await matchingGroup.locator("button").count()), "Group count follows search results");
      await matchingGroup.locator("summary").click();
      assert.equal(await matchingGroup.getByRole("button", { name: domainDoc.title, exact: true }).isVisible(), false, "Search results can also be collapsed");
      await search.fill(domainDoc.title);
      await matchingGroup.getByRole("button", { name: domainDoc.title, exact: true }).waitFor({ state: "visible" });
      await search.fill("no-document-matches-this-query");
      await navigation.getByText(locale === "en" ? "No matching documents" : "没有匹配的文档", { exact: true }).waitFor();
      await page.getByRole("button", { name: locale === "en" ? "Clear search" : "清空搜索", exact: true }).click();
      assert.deepEqual(await groups.evaluateAll(nodes => nodes.map(n => n.open)), [false, false, true, true], "Clearing search restores the previous groups");
      const flowDoc = latest.documents.find(d => d.path.startsWith("flows/"));
      await flowGroup.getByRole("button", { name: flowDoc.title, exact: true }).click();
      await page.locator(".wiki-article h1").filter({ hasText: flowDoc.title }).waitFor();
      await page.locator(".wiki-mode button").nth(1).click(); await page.locator(".wiki-raw-source").waitFor();
      await Promise.all([page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/wiki")), page.getByRole("button", { name: locale === "en" ? "Refresh" : "刷新", exact: true }).click()]);
      if (width < 720) await page.locator(".wiki-mobile-navigation").click();
      assert.deepEqual(await groups.evaluateAll(nodes => nodes.map(n => n.open)), [false, false, true, true], "Navigation, mode changes and data refresh keep group state");
      await page.screenshot({ path: path.join(output, `navigation-collapsed-${width}-${theme}.png`) });
      await overviewGroup.locator("summary").click(); await domainGroup.locator("summary").click();
      const doc = latest.documents.find(d => d.path === "overview.md");
      await page.locator(".wiki-document-list").getByRole("button", { name: doc.title, exact: true }).click();
      await page.locator(".wiki-article h1").filter({ hasText: doc.title }).waitFor();
      assert.equal(await page.locator(".wiki-related-section").evaluate(e => e.open), false, "Related content starts collapsed");
      assert.equal(await page.locator(".wiki-reference-section").evaluate(e => e.open), false, "Source evidence starts collapsed");
      if (width >= 1150) {
        const left = page.locator(".wiki-navigation > .panel-resize-handle");
        const right = page.locator(".wiki-inspector-panel > .panel-resize-handle");
        const waitWidths = async (leftWidth, rightWidth) => page.waitForFunction(([leftWidth, rightWidth]) =>
          Math.abs(document.querySelector(".wiki-navigation").getBoundingClientRect().width - leftWidth) < 1 &&
          Math.abs(document.querySelector(".wiki-inspector-panel").getBoundingClientRect().width - rightWidth) < 1, [leftWidth, rightWidth]);
        await waitWidths(250, 250);
        const drag = async (handle, delta) => {
          const box = await handle.boundingBox();
          await page.mouse.move(box.x + box.width / 2, box.y + 150);
          await page.mouse.down(); await page.mouse.move(box.x + box.width / 2 + delta, box.y + 150, { steps: 8 }); await page.mouse.up();
        };
        await drag(left, 66); await drag(right, -66); await waitWidths(316, 316);
        await page.locator(".wiki-brand").click();
        await page.screenshot({ path: path.join(output, `reader-resized-${theme}.png`) });
        await page.reload(); await page.locator(".wiki-article h1").waitFor(); await waitWidths(316, 316);
        for (const handle of [left, right]) { await handle.focus(); await handle.press("Home"); assert.equal(await handle.getAttribute("aria-valuenow"), "220"); }
        for (const handle of [left, right]) { await handle.press("End"); assert.equal(await handle.getAttribute("aria-valuenow"), "480"); }
        await waitWidths(480, 480);
        await page.setViewportSize({ width: 1180, height: 950 });
        await page.waitForFunction(() => {
          const center = document.querySelector(".wiki-center").getBoundingClientRect().width;
          return center >= 440 && center < 445;
        });
        await page.setViewportSize({ width: 900, height: 950 });
        await right.waitFor({ state: "hidden" }); await left.waitFor({ state: "visible" });
        await page.setViewportSize({ width: 390, height: 950 }); await left.waitFor({ state: "hidden" });
        await page.setViewportSize({ width, height: 950 }); await waitWidths(480, 480);
        for (const handle of [left, right]) await handle.dblclick();
        await waitWidths(250, 250);
        await page.locator(".wiki-brand").click();
        await left.focus(); await left.press("ArrowRight"); assert.equal(await left.getAttribute("aria-valuenow"), "260");
        await right.focus(); await right.press("ArrowLeft"); assert.equal(await right.getAttribute("aria-valuenow"), "260");
        for (const handle of [left, right]) await handle.dblclick();
        await waitWidths(250, 250);
      } else assert.equal(await page.locator('.panel-resize-handle:visible').count(), 0, "Phone drawers have no resize handles");
      await page.locator(".wiki-brand").click();
      await page.screenshot({ path: path.join(output, `reader-${width}-${theme}.png`) });
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false, "Reader does not overflow the viewport");
      if (width >= 1150) {
        const before = await page.locator(".wiki-navigation").boundingBox();
        await page.locator(".wiki-reading-scroll").evaluate(e => e.scrollTop = 500);
        assert.deepEqual(await page.locator(".wiki-navigation").boundingBox(), before, "Navigation stays fixed when the article scrolls");
      }
      if (width < 1150) await page.locator(".wiki-mobile-contents").click();
      const relatedSection = page.locator(".wiki-related-section"), referenceSection = page.locator(".wiki-reference-section");
      assert.equal(await relatedSection.locator(".wiki-relations").isVisible(), false);
      await relatedSection.locator("summary").click(); assert.equal(await relatedSection.locator(".wiki-relations").isVisible(), true);
      await relatedSection.locator("summary").press("Space"); assert.equal(await relatedSection.locator(".wiki-relations").isVisible(), false);
      await referenceSection.locator("summary").click(); assert.equal(await referenceSection.locator(".wiki-reference-list").isVisible(), true);
      await referenceSection.locator(".wiki-reference-list button").first().click();
      await page.locator(".wiki-source-dialog .file-source").waitFor(); await page.keyboard.press("Escape");
      if (width < 1150) await page.locator(".wiki-mobile-contents").click();
      await referenceSection.locator("summary").focus(); await referenceSection.locator("summary").press("Enter");
      assert.equal(await referenceSection.locator(".wiki-reference-list").isVisible(), false);
      const toc = page.locator(".wiki-toc a"); assert.ok(await toc.count() > 0);
      const anchor = await toc.first().getAttribute("href");
      await toc.first().click();
      assert.equal(await page.locator(".wiki-article").locator(`[id="${anchor.slice(1)}"]`).count(), 1, "TOC targets a rendered heading");
      await page.locator(".wiki-evidence").first().click();
      await page.locator(".wiki-source-dialog .file-source").waitFor();
      await page.keyboard.press("Escape"); await page.locator(".wiki-source-dialog").waitFor({ state: "detached" });
      await page.locator(".wiki-mode button").nth(1).click(); await page.locator(".wiki-raw-source").waitFor();
      assert.equal(await page.locator(".wiki-raw-source").textContent(), doc.content);
      const modes = page.locator(".wiki-mode");
      const labels = locale === "en" ? ["Read", "Source", "History"] : ["阅读", "源码", "历史"];
      for (const name of labels) assert.equal(await modes.getByRole("button", { name, exact: true }).count(), 1, `Mode ${name} has an accessible name at ${width}px`);
      const history = modes.getByRole("button", { name: labels[2], exact: true });
      await history.click(); await page.locator(".wiki-revision").first().waitFor();
      assert.equal(await page.locator(".wiki-revision").count(), revisions.length);
      const incomplete = page.getByText(locale === "en" ? "Wiki history is incomplete. Some saved versions are unavailable." : "Wiki 历史不完整，部分已保存的版本不可用。", { exact: true });
      assert.equal(await incomplete.isVisible(), width < 720, "Partial history retains readable versions and shows the localized notice");
      const revised = page.locator(".wiki-revision").first();
      await revised.locator(".wiki-tag").filter({ hasText: locale === "en" ? "Revised" : "已修订" }).waitFor();
      const requirements = revised.locator(".wiki-revision-requests");
      assert.equal(await requirements.evaluate(e => e.open), false);
      await requirements.locator("summary").click();
      assert.deepEqual(await requirements.locator("blockquote").allTextContents(), revisionContext.requests.map(r => r.text));
      assert.equal(await requirements.locator(".wiki-revision-requests-context").count(), 0, "Public summaries do not require conversation metadata");
      assert.deepEqual(await requirements.locator(".wiki-revision-requests-resolution").allTextContents(), revisionContext.requests.map(r => r.resolution));
      assert.equal(await requirements.locator("blockquote code, blockquote activity").count(), 0, "Request summaries remain inert plain text");
      assert.equal(await requirements.locator(".wiki-revision-requests-heading .wiki-tag").last().textContent(), locale === "en" ? "Partially applied" : "部分采纳");
      assert.ok((await requirements.textContent()).includes("revision-task-rounds"));
      assert.equal(await page.locator(".wiki-revision").nth(1).locator(".wiki-revision-requests").count(), 0, "Versions without revision requests stay readable");
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false);
      await page.screenshot({ path: path.join(output, `revision-requests-${width}-${theme}.png`) });
      await revised.getByRole("button", { name: locale === "en" ? "Read" : "阅读", exact: true }).click();
      await page.locator(".wiki-article h1").filter({ hasText: doc.title }).waitFor();
      assert.equal(await page.locator(".wiki-mode button").first().getAttribute("aria-pressed"), "true", "Reading the already loaded latest version returns to Read");
      await history.click();
      if (revisions.length > 1) {
        const controls = page.locator(".wiki-compare-controls");
        const fromLabel = locale === "en" ? "From" : "从";
        const toLabel = locale === "en" ? "To" : "到";
        const from = controls.getByRole("button", { name: fromLabel, exact: true });
        const to = controls.getByRole("button", { name: toLabel, exact: true });
        const listbox = name => page.getByRole("listbox", { name, exact: true });
        const versionOption = (name, index) => listbox(name).getByRole("option", { name: revisions[index].revision_id, exact: true });
        const compare = controls.getByRole("button", { name: locale === "en" ? "Compare" : "比较", exact: true });
        const pending = controls.getByRole("button", { name: locale === "en" ? "Loading…" : "正在加载…", exact: true });
        async function assertComparisonLayout(stacked) {
          const [form, older, newer, action] = await Promise.all([controls, from, to, compare].map(control => control.boundingBox()));
          assert.ok(action.width < form.width / 2, "Compare stays compact");
          assert.ok(older.width >= 160 && newer.width >= 160, "Both version selectors have room for revision IDs");
          assert.ok(action.x + action.width <= form.x + form.width + 1, "Compare stays inside the form");
          if (stacked) {
            assert.ok(newer.y > older.y + older.height && action.y > newer.y + newer.height, "Version selectors and Compare stack without overlap in a narrow pane");
          } else {
            assert.ok(newer.x > older.x + older.width && action.x > newer.x + newer.width, "Version selectors and Compare share a row without overlap");
            assert.ok(Math.abs(action.y + action.height - newer.y - newer.height) < 1, "Compare aligns with the selectors");
          }
        }
        await assertComparisonLayout(width < 720);
        await to.click();
        await listbox(toLabel).waitFor();
        assert.equal(await listbox(toLabel).getByRole("option", { selected: true }).textContent(), revisions[0].revision_id);
        await page.keyboard.press("Escape");
        await listbox(toLabel).waitFor({ state: "detached" });
        assert.equal(await to.evaluate(button => button === document.activeElement), true, "Escape returns focus to the version picker");
        if (width === 1440 && theme === "light") {
          await page.setViewportSize({ width: 730, height: 950 });
          await assertComparisonLayout(true);
          await page.setViewportSize({ width, height: 950 });
          holdComparison = true;
          await compare.click();
          await pending.waitFor();
          await from.press("ArrowDown");
          await versionOption(fromLabel, 1).waitFor();
          assert.equal(await versionOption(fromLabel, 1).evaluate(option => option === document.activeElement), true, "Keyboard opening focuses the current revision");
          await page.keyboard.press("Home");
          await page.keyboard.press("Enter");
          await compare.waitFor();
          assert.equal(await compare.isDisabled(), true, "Equal versions are not compared and do not show a busy state");
          assert.equal(await page.locator(".wiki-diff-title").count(), 0);
          holdComparison = false;
          comparisonGate.resolve();
          await from.click();
          await versionOption(fromLabel, 1).click();
        } else await compare.click();
        const changedLabel = locale === "en" ? "Changed document" : "变更文档";
        const changed = page.locator(".wiki-diff-title").getByRole("button", { name: changedLabel, exact: true });
        await changed.click();
        const documents = listbox(changedLabel).getByRole("option");
        await documents.first().waitFor();
        const selected = listbox(changedLabel).getByRole("option", { selected: true });
        assert.equal(await changed.textContent(), await selected.textContent(), "The active document is marked in the menu");
        if (await documents.count() > 1) {
          const next = documents.nth(1);
          const label = await next.textContent();
          await next.click();
          assert.equal(await changed.textContent(), label);
          const path = label.slice(label.indexOf(" · ") + 3);
          await page.locator("diffs-container").getByText(path, { exact: true }).waitFor();
        } else await page.keyboard.press("Escape");
        await listbox(changedLabel).waitFor({ state: "detached" });
        await page.locator("diffs-container").waitFor();
        await page.screenshot({ path: path.join(output, `history-${width}-${theme}.png`) });
        const archivedIndex = revisions.findIndex((r, index) => index > 0 && r.validation !== "passed");
        const oldIndex = archivedIndex > 0 ? archivedIndex : 1;
        const oldVersion = page.locator(".wiki-revision").nth(oldIndex).getByRole("button");
        const saved = page.locator(".wiki-notice").filter({ hasText: locale === "en" ? "Viewing a saved version" : "正在阅读历史版本" });
        await oldVersion.click();
        await saved.waitFor();
        await page.locator(".wiki-article h1").waitFor();
        const unverified = page.locator(".wiki-notice").filter({ hasText: locale === "en" ? "not validated" : "未校验" });
        assert.equal(await unverified.isVisible(), archivedIndex > 0, "The historical notice follows the selected revision's validation");
        await page.locator(".wiki-mode button").nth(2).click();
        await oldVersion.click();
        await page.locator(".wiki-article h1").waitFor();
        await page.locator(".wiki-mode button").nth(2).click();
        await saved.getByRole("button").click();
        await saved.waitFor({ state: "detached" });
        await page.locator(".wiki-article h1").filter({ hasText: doc.title }).waitFor();
      }
      empty = true; await page.getByRole("button", { name: locale === "en" ? "Refresh" : "刷新", exact: true }).click(); await page.locator(".wiki-empty code").waitFor();
      await page.screenshot({ path: path.join(output, `empty-${width}-${theme}.png`) });
      revoked = true; await page.evaluate(() => window.dispatchEvent(new Event("focus")));
      const alert = page.getByRole("alert");
      await alert.waitFor(); assert.equal(await page.locator(".wiki-article").count(), 0, "Revoked access clears document content");
      assert.equal(await page.locator(".wiki-document-list button").count(), 0);
      const retry = alert.getByRole("button", { name: locale === "en" ? "Retry" : "重试", exact: true });
      const [container, action] = await Promise.all([alert.boundingBox(), retry.boundingBox()]);
      assert.ok(action.width < container.width / 2, "Retry stays compact");
      assert.ok(Math.abs(action.x + action.width / 2 - container.x - container.width / 2) < 1, "Retry stays centered");
      revoked = false; empty = false;
      await retry.click(); await page.locator(".wiki-article h1").waitFor();
      assert.deepEqual(errors, []); report.push({ width, theme, locale, documents: latest.documents.length, passed: true });
    } catch (error) {
      const page = context.pages().at(-1);
      if (page) {
        console.error("Reader scene failed", { width, theme, locale, groups: await page.locator(".wiki-document-list details").evaluateAll(nodes => nodes.map(n => ({ title: n.querySelector("summary")?.textContent, open: n.open }))), search: await page.locator(".wiki-search input").inputValue() });
        await page.screenshot({ path: path.join(output, "reader-failure.png") });
      }
      throw error;
    } finally { comparisonGate.resolve(); await context.close(); }
  }
  // Long synthetic pages make heading collisions and two different remembered
  // scroll offsets observable without depending on a particular snapshot's text.
  const navigationContext = await browser.newContext({ viewport: { width: 1440, height: 850 }, serviceWorkers: "block" });
  try {
    const filler = "\n\nA line of article content.\n\n".repeat(36);
    const endSections = Array.from({ length: 36 }, (_, i) => `## End note ${i + 1}\n\nShort section.\n\n`).join("");
    const index = { path: "index.md", title: "Navigation fixture", content: `# Navigation fixture\n\n## Note${filler}## Note${filler}## Note-1${filler}${endSections}` };
    const other = { path: "other.md", title: "Other document", content: "# Other document\n\n## First\n\n## Last" };
    await navigationContext.route("**/api/**", route => route.fulfill({ json: new URL(route.request().url()).pathname === "/api/me" ? { user: { id: "account-123" }, csrf: "wiki-csrf" } : { ...latest, documents: [index, other] } }));
    const page = await navigationContext.newPage();
    page.setDefaultTimeout(10_000);
    const errors = []; page.on("pageerror", error => errors.push(String(error)));
    const readerURL = base + "wiki.html?project=project-123&account=account-123";
    await page.goto(readerURL);
    const scroller = page.locator(".wiki-reading-scroll");
    const nav = page.locator(".wiki-document-list");
    const modes = page.locator(".wiki-mode");
    const toc = page.locator(".wiki-toc a");
    await toc.first().waitFor();
    const anchors = await toc.evaluateAll(nodes => nodes.map(n => n.getAttribute("href")));
    assert.deepEqual(anchors.slice(0, 3), ["#note", "#note-1", "#note-1-1"], "TOC identifiers remain unique after a generated suffix collides with another heading");
    assert.deepEqual(await page.locator(".wiki-article h2").evaluateAll(nodes => nodes.map(n => `#${n.id}`)), anchors);
    const waitForPosition = offset => page.waitForFunction(value => Math.abs(document.querySelector(".wiki-reading-scroll")?.scrollTop - value) < 1, offset)
      .catch(async error => { throw new Error(`Expected scrollTop ${offset}; got ${await scroller.evaluate(e => e.scrollTop)}`, { cause: error }); });
    const scrollTo = async offset => {
      await scroller.evaluate((e, value) => e.scrollTop = value, offset);
      await page.waitForFunction(value => {
        const stored = JSON.parse(sessionStorage.getItem("spool.wiki.v1:/wiki.html:account-123:project-123") || "{}");
        return stored.path === "index.md" && Math.abs(stored.scroll - value) < 1;
      }, offset).catch(async error => { throw new Error(`Expected to save index.md at ${offset}; got ${await page.evaluate(() => sessionStorage.getItem("spool.wiki.v1:/wiki.html:account-123:project-123"))}`, { cause: error }); });
    };
    await scrollTo(340);
    await nav.getByRole("button", { name: other.title, exact: true }).click();
    await nav.getByRole("button", { name: index.title, exact: true }).click();
    await waitForPosition(340);
    await scrollTo(730);
    await modes.getByRole("button", { name: "History", exact: true }).click();
    await modes.getByRole("button", { name: "Read", exact: true }).click();
    await waitForPosition(730);
    const waitForAnchor = hash => page.waitForFunction(id => {
      const heading = document.querySelector(`.wiki-article ${id}`);
      if (!heading) return false;
      const offset = heading.getBoundingClientRect().top - document.querySelector(".wiki-reading-scroll").getBoundingClientRect().top;
      return offset >= 0 && offset < 60;
    }, hash).catch(error => { throw new Error(`Expected ${hash} near the top of the reader`, { cause: error }); });
    await page.locator(".wiki-toc").getByRole("link", { name: "Note-1", exact: true }).click();
    assert.equal(new URL(page.url()).hash, anchors[2]);
    await waitForAnchor(anchors[2]);
    await page.goto(readerURL + "&doc=index.md" + anchors[1]);
    await waitForAnchor(anchors[1]);
    assert.equal(await page.locator(`.wiki-article ${anchors[1]}`).textContent(), "Note");

    const active = hash => page.locator(`.wiki-toc a[href="${hash}"][aria-current="location"]`);
    const last = anchors.at(-1), penultimate = anchors.at(-2);
    await active(anchors[1]).waitFor();
    const second = await scroller.evaluate(e => e.scrollTop);
    await scrollTo(second - 60);
    await active(anchors[0]).waitFor();
    await scrollTo(second + 2);
    await active(anchors[1]).waitFor();
    const end = await scroller.evaluate(e => e.scrollHeight - e.clientHeight);
    const lastTopAtEnd = await scroller.evaluate((e, { last, end }) =>
      e.querySelector(last).getBoundingClientRect().top - e.getBoundingClientRect().top + e.scrollTop - end, { last, end });
    assert.ok(lastTopAtEnd > 100, "The final heading cannot reach the top of the viewport");
    await scrollTo(end);
    await active(last).waitFor();
    assert.ok(await active(last).evaluate(entry => entry.getBoundingClientRect().bottom <= entry.closest(".wiki-inspector").getBoundingClientRect().bottom + 1), "An offscreen active entry scrolls into view");
    await page.screenshot({ path: path.join(output, "reader-toc-at-end.png") });
    await toc.filter({ hasText: /^End note 35$/ }).click();
    await active(penultimate).waitFor();
    await waitForPosition(end);
    await scrollTo(end - 80);
    await page.waitForFunction(hash => document.querySelector('.wiki-toc [aria-current="location"]')?.getAttribute("href") !== hash, penultimate);
    await scrollTo(end);
    await active(last).waitFor();

    await page.setViewportSize({ width: 390, height: 850 });
    await scroller.evaluate(e => e.scrollTop = e.scrollHeight);
    await page.locator(".wiki-mobile-contents").click();
    await active(last).waitFor();
    await page.keyboard.press("Escape");
    await page.locator(".wiki-mobile-navigation").click();
    await nav.getByRole("button", { name: other.title, exact: true }).click();
    await page.locator(".wiki-mobile-contents").click();
    assert.equal(await toc.evaluateAll(entries => entries.some(entry => entry.hasAttribute("aria-current"))), false, "A page that fits without scrolling does not start at the last section");
    assert.deepEqual(errors, []);
    report.push({ scrollRestorationAndUniqueAnchors: true, contentsFollowsScroll: true, passed: true });
  } catch (error) {
    const page = navigationContext.pages().at(-1);
    if (page) await page.screenshot({ path: path.join(output, "reader-failure.png") });
    throw error;
  } finally { await navigationContext.close(); }
  // The native host hides macOS's title bar. Exercise the reader's traffic-light
  // clearance and toolbar hit targets with the real desktop preload.
  const chromeSource = await readFile(path.join(root, "cmd/desktop/window_chrome.go"), "utf8");
  const desktopPreload = chromeSource.match(/const desktopWindowPreload = `([\s\S]*?)`/)[1];
  for (const width of [1280, 600]) {
    const context = await browser.newContext({ viewport: { width, height: 850 }, colorScheme: "light", serviceWorkers: "block" });
    const errors = [];
    const projectName = width === 1280 ? "Spool Enterprise Product Workspace" : "Spool";
    const serverName = width === 1280 ? "Development shared workspace for the product team" : "Development";
    try {
      await context.addInitScript({ content: 'window.mygo = {platform:"darwin",locale:"zh-CN",on:()=>()=>{}};\n' + desktopPreload });
      await context.route("**/api/**", route => { assert.equal(route.request().method(), "GET"); return route.fulfill({ json: new URL(route.request().url()).pathname === "/api/me" ? { user: { id: "account-123" }, csrf: "wiki-csrf" } : { ...latest, project_name: projectName } }); });
      const page = await context.newPage();page.on("pageerror", error => errors.push(String(error)));
      await page.goto(base + "wiki.html?" + new URLSearchParams({ project: "project-123", account: "account-123", server: serverName }));
      await page.locator(".wiki-article h1").waitFor();
      if (width === 1280) {
        await page.locator(".wiki-navigation > .panel-resize-handle").focus();await page.keyboard.press("Home");
        await assertContextHeading(page, projectName, serverName);
        assert.equal(await page.locator(".wiki-context h1").evaluate(e => e.scrollWidth > e.clientWidth), true, "Long project name truncates");
        assert.equal(await page.locator(".wiki-context-server").evaluate(e => e.scrollWidth > e.clientWidth), true, "Long server name truncates");
      }
      const header = await page.locator(".wiki-toolbar").boundingBox();
      assert.equal(header.y, 0);assert.equal(header.height, 54);
      assert.equal((await page.locator(".wiki-brand").boundingBox()).x, 96, "Brand leaves room for native traffic lights");
      await page.locator(".wiki-mode button").nth(1).click();await page.locator(".wiki-raw-source").waitFor();
      await page.locator(".wiki-mode button").first().click();await page.locator(".wiki-article h1").waitFor();
      await page.getByRole("button", { name: "刷新", exact: true }).click();
      assert.equal(await page.locator(".wiki-toolbar").evaluate(e => getComputedStyle(e).getPropertyValue("--app-region").trim()), "drag");
      assert.equal(await page.locator(".wiki-mode button").first().evaluate(e => getComputedStyle(e).getPropertyValue("--app-region").trim()), "no-drag");
      await page.evaluate(() => document.documentElement.style.setProperty("--mygo-titlebar-inset-left", "0px"));
      assert.equal((await page.locator(".wiki-brand").boundingBox()).x, 16, "Fullscreen removes the traffic-light clearance");
      await page.evaluate(() => document.documentElement.style.setProperty("--mygo-titlebar-inset-left", "88px"));
      assert.equal((await page.locator(".wiki-brand").boundingBox()).x, 104, "Actual native insets override the fallback");
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false);
      await page.screenshot({ path: path.join(output, `reader-macos-header-${width}.png`) });
      assert.deepEqual(errors, []);report.push({ width, platform: "darwin", titlebarLayout: true, passed: true });
    } finally { await context.close(); }
  }
  // Web readers open in tabs in the host browser window, with target reuse and
  // an actionable fallback when the browser blocks opening a tab.
  const context = await browser.newContext();
  try {
    const page = await context.newPage();await page.goto(base + "__wiki-host");await page.locator(".project-row").hover();
    const entry = page.getByRole("link", { name: "Open Wiki for Spool", exact: true });
    const hostSession = await context.newCDPSession(page);
    const hostWindow = await hostSession.send("Browser.getWindowForTarget");
    const opened = context.waitForEvent("page"); await entry.click(); const tab = await opened; await tab.waitForLoadState("domcontentloaded");
    const tabSession = await context.newCDPSession(tab);
    const tabWindow = await tabSession.send("Browser.getWindowForTarget");
    assert.equal(tabWindow.windowId, hostWindow.windowId, "Wiki opens as a tab in the same browser window");
    assert.equal(await tab.evaluate(() => window.opener), null);
    await hostSession.detach();await tabSession.detach();
    await entry.click();assert.equal(context.pages().length, 2, "Repeated clicks reuse the bound Wiki tab");
    await tab.close();await page.evaluate(() => window.open = () => null);await page.locator(".project-row").hover();await entry.click();
    const fallback = page.getByRole("link", { name: "Open Wiki", exact: true });
    await fallback.waitFor();
    assert.equal(await fallback.evaluate(link => link === document.activeElement), true, "The recovery link receives focus");
    await page.mouse.move(500, 300);
    assert.equal(await page.locator(".project-row").evaluate(row => row.matches(":hover")), false);
    assert.equal(await fallback.evaluate(link => {
      for (let node = link; node; node = node.parentElement)
        if (Number(getComputedStyle(node).opacity) === 0) return false;
      return true;
    }), true, "The recovery link stays visible even when row actions fade");
    const escaped = context.waitForEvent("page"); await fallback.click();
    const recovered = await escaped; await recovered.waitForLoadState("domcontentloaded");
    assert.match(recovered.url(), /wiki.html\?project=project-123&account=account-123/);
    assert.equal(await recovered.evaluate(() => window.opener), null);
    await fallback.waitFor({ state: "detached" });
  } finally { await context.close(); }
  await writeFile(path.join(output, "report.json"), JSON.stringify(report, null, 2) + "\n");
  console.log(`Wiki reader: ${report.length} scenes passed; responsive modes, navigation, scroll restoration, collision-free anchors, revision reading and partial history, comparison interruption/recovery, empty/revoked projects, tab reuse and blocked-open recovery.`);
} finally { if (browser) await browser.close();for (const close of cleanup.reverse()) await close(); }
