import assert from "node:assert/strict";
import test from "node:test";
import { mkdtemp, rm } from "node:fs/promises";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";

const chrome = process.env.CHROME_BIN;
async function fixture(t, path = "docs/first.md") {
  const server = await createTestViteServer(t, {
    configFile: false,
    root: fileURLToPath(new URL("..", import.meta.url)),
    plugins: [{
      name: "file-sidebar-intelligent-ui",
      configureServer(server) {
        server.middlewares.use((req, res, next) => {
          if (!req.url?.startsWith("/file-sidebar-fixture")) return next();
          res.setHeader("Content-Type", "text/html");
          res.end('<!doctype html><html><body style="margin:0"><div id="root"></div><script type="module" src="/test/file-sidebar-intelligent-ui-fixture.tsx"></script></body></html>');
        });
      },
    }],
    esbuild: { jsx: "automatic" },
    optimizeDeps: { include: [
      "react", "react-dom", "react-dom/client", "react/jsx-runtime",
      "quickjs-emscripten-core", "@jitl/quickjs-wasmfile-release-sync", "sucrase",
      "sucrase/dist/esm/parser/index.js", "sucrase/dist/esm/parser/tokenizer/types.js", "@lezer/javascript",
    ] },
    server: { host: "127.0.0.1", port: 0, hmr: false, fs: { allow: [fileURLToPath(new URL("../..", import.meta.url))] } },
  });
  await server.listen();
  const profile = await mkdtemp(join(requireRunTemp(), "file-sidebar-profile-"));
  let context;
  t.after(async () => {
    try { await context?.close(); } finally { await rm(profile, { recursive: true, force: true }); }
  });
  context = await chromium.launchPersistentContext(profile, {
    executablePath: chrome, headless: true, viewport: { width: 1280, height: 1100 },
    permissions: ["clipboard-read", "clipboard-write"],
  });
  const page = context.pages()[0];
  page.setDefaultTimeout(15000);
  const errors = [], workers = [], leaked = [];
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("worker", (worker) => workers.push(worker.url()));
  page.on("request", (request) => { if (/example\.invalid|private-image/.test(request.url())) leaked.push(request.url()); });
  await page.goto(server.resolvedUrls.local[0] + "file-sidebar-fixture?file=" + encodeURIComponent(path));
  await page.waitForFunction(() => Boolean(window.fileFixture));
  await mode(page, "Source").waitFor();
  return { page, errors, workers, leaked };
}
const mode = (page, label) => page.locator(".file-preview-mode").getByRole("button", { name: label, exact: true });
const count = (page, value) => page.locator(".file-preview").getByRole("button", { name: `Document count: ${value}`, exact: true });
const shared = (page, value) => page.locator(".file-preview").getByText(`Shared count: ${value}`, { exact: true });
async function preview(page) { await mode(page, "Preview").click(); await count(page, 0).waitFor(); }
async function change(page, patch) { await page.evaluate((patch) => window.fileFixture.update(patch), patch); }
async function open(page, path) { await page.evaluate((path) => window.fileFixture.open(path), path); await mode(page, "Source").waitFor(); }
async function settle(page) { await page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)))); }
async function increment(page) { await count(page, 0).click(); await count(page, 1).waitFor(); await shared(page, 1).waitFor(); }

test("侧栏Markdown默认只读源码；Preview沙箱交互、跨块联动、模式和相同内容刷新保值、原文复制", { skip: !chrome, timeout: 90000 }, async (t) => {
  const { page, workers, errors } = await fixture(t);
  assert.equal(await mode(page, "Source").getAttribute("aria-pressed"), "true");
  await settle(page);
  assert.equal(workers.length, 0);
  assert.equal(await page.locator(".file-preview .iui-root").count(), 0);
  assert.equal(await page.locator(".file-preview textarea,[contenteditable=true]").count(), 0);
  await preview(page);
  await page.locator(".file-preview").getByText("Interactive component · Document", { exact: true }).first().waitFor();
  assert.equal(await page.locator(".file-preview").getByText("Interactive component · AI generated", { exact: true }).count(), 0);
  await increment(page);
  await mode(page, "Source").click();
  assert.equal(await page.locator(".file-preview .iui-root").count(), 0);
  await mode(page, "Preview").click();
  await count(page, 1).waitFor(); await shared(page, 1).waitFor();
  let reads = await page.evaluate(() => window.fileFixture.requests.filter((p) => p.includes("/file?")).length);
  await page.getByRole("button", { name: "Refresh file preview", exact: true }).click();
  await page.waitForFunction((reads) => window.fileFixture.requests.filter((p) => p.includes("/file?")).length > reads, reads);
  await count(page, 1).waitFor(); await shared(page, 1).waitFor();
  assert.equal(await mode(page, "Preview").getAttribute("aria-pressed"), "true");
  const first = page.locator(".file-preview .markdown-code-block").first();
  await first.getByRole("button", { name: "Copy code", exact: true }).click();
  assert.equal(await page.evaluate(() => navigator.clipboard.readText()), await page.evaluate(() => window.fileFixture.button));
  await first.getByRole("button", { name: "Source", exact: true }).click();
  await first.getByRole("region", { name: "Source", exact: true }).waitFor();
  assert.equal(await first.locator("pre code").textContent(), await page.evaluate(() => window.fileFixture.button + "\n"));
  await first.getByRole("button", { name: "Preview", exact: true }).click();
  await count(page, 1).waitFor();
  await page.locator(".file-preview").getByRole("button", { name: "Linked file" }).click();
  await page.waitForFunction(() => window.fileFixture.requests.some((p) => new URL(p, location.origin).searchParams.get("path") === "docs/./linked.ts"));
  assert.equal(workers.length, 1);
  assert.deepEqual(errors, []);
});

test("侧栏文件、完整内容与各身份变更隔离同名key，异步换文件不执行旧文档", { skip: !chrome, timeout: 120000 }, async (t) => {
  const { page, errors } = await fixture(t);
  await preview(page); await increment(page);
  await page.evaluate(() => { window.fileFixture.hold(); window.fileFixture.open("docs/second.md"); });
  assert.equal(await page.locator(".file-preview .iui-root").count(), 0);
  await page.evaluate(() => window.fileFixture.release());
  await preview(page); await increment(page);
  await open(page, "docs/first.md"); await preview(page); await increment(page);
  await page.evaluate(() => window.fileFixture.content("docs/first.md", window.fileFixture.original + "\nChanged prose with identical fences.\n"));
  await page.getByRole("button", { name: "Refresh file preview", exact: true }).click();
  await page.waitForFunction(() => document.querySelector('.file-preview-mode button[aria-pressed="true"]')?.textContent === "Source");
  await preview(page); await increment(page);
  for (const patch of [
    { accountID: "another-account" }, { serverIdentity: "another-server" },
    { project: { id: "another-project", name: "Another", archived: false, shared_chats: false } },
    { chatID: "another-chat" },
    { workspace: { path: "/fixture/another-workspace", kind: "directory", available: true } },
  ]) {
    await change(page, patch);
    await preview(page); await increment(page);
  }
  await change(page, { chatID: "pending-chat", workspace: undefined });
  assert.equal(await page.locator(".file-preview .iui-root").count(), 0);
  await page.getByText("Loading session directory…", { exact: false }).waitFor();
  await change(page, { workspace: { path: "/fixture/another-workspace", kind: "directory", available: true } });
  await preview(page);
  assert.deepEqual(errors, []);
});

test("侧栏关闭、隐藏、Git/Web和卸载释放文档scope且不清除同页聊天", { skip: !chrome, timeout: 120000 }, async (t) => {
  const { page, errors } = await fixture(t);
  await page.evaluate(() => window.fileFixture.chat(true));
  const chat = page.getByRole("region", { name: "Independent chat" });
  await chat.getByRole("button", { name: "Chat count: 0", exact: true }).click();
  await chat.getByRole("button", { name: "Chat count: 1", exact: true }).waitFor();
  await preview(page); await increment(page);
  await page.getByRole("button", { name: "Collapse file sidebar", exact: true }).click();
  assert.equal(await page.locator(".file-preview .iui-root").count(), 0);
  await change(page, { active: true });
  await count(page, 0).waitFor(); await increment(page);
  await page.getByRole("tab", { name: "Git panel", exact: true }).click();
  assert.equal(await page.locator(".file-preview .iui-root").count(), 0);
  await page.getByRole("tab", { name: "Project panel", exact: true }).click();
  await count(page, 0).waitFor(); await increment(page);
  await page.locator(".file-workspace-panel .file-sidebar-actions button").first().click();
  assert.equal(await page.locator(".file-preview .iui-root").count(), 0);
  await page.locator(".web-panel").getByRole("button", { name: "Project panel", exact: true }).click();
  await count(page, 0).waitFor(); await increment(page);
  await page.getByRole("button", { name: "Close file preview", exact: true }).click();
  await open(page, "docs/first.md"); await preview(page); await increment(page);
  await page.evaluate(() => window.fileFixture.mounted(false));
  await page.evaluate(() => window.fileFixture.mounted(true));
  await preview(page);
  await chat.getByRole("button", { name: "Chat count: 1", exact: true }).waitFor();
  assert.deepEqual(errors, []);
});

test("侧栏普通与截断Markdown不启动Worker；恶意与错误围栏安全降级，HTML策略保持", { skip: !chrome, timeout: 90000 }, async (t) => {
  const { page, workers, errors, leaked } = await fixture(t, "docs/plain.md");
  await mode(page, "Preview").click();
  await page.locator(".file-preview").getByRole("heading", { name: "Ordinary Markdown" }).waitFor();
  await settle(page);
  assert.equal(workers.length, 0);
  await open(page, "docs/truncated.md"); await mode(page, "Preview").click();
  await page.locator(".file-preview").getByRole("heading", { name: "File document" }).waitFor();
  await page.locator(".file-preview").getByText("Preview truncated.", { exact: false }).waitFor();
  await settle(page);
  assert.equal(workers.length, 0);
  assert.equal(await page.locator(".file-preview .iui-root").count(), 0);
  await open(page, "docs/malicious.md"); await mode(page, "Preview").click();
  // 错误会展开原始源码，可能把后续块推到视口外。
  for (const block of (await page.locator(".file-preview .markdown-code-block").all()).slice(0, 3)) {
    await block.scrollIntoViewIfNeeded();
    await block.getByRole("alert").waitFor();
  }
  const healthy = page.locator(".file-preview .markdown-code-block").last();
  await healthy.scrollIntoViewIfNeeded();
  await healthy.getByText("Healthy block survives", { exact: true }).waitFor();
  assert.equal(await page.locator(".file-preview .iui-block-notice-error").count(), 3);
  assert.equal(await page.evaluate(() => window.filePwned), undefined);
  const first = page.locator(".file-preview .markdown-code-block").first();
  await first.getByRole("button", { name: "Copy code", exact: true }).click();
  assert.match(await page.evaluate(() => navigator.clipboard.readText()), /fetch\("https:\/\/example\.invalid\/leak"\)/);
  await open(page, "docs/unsafe.html"); await mode(page, "Preview").click();
  const frame = page.locator(".file-html-preview");
  await frame.waitFor();
  assert.equal(await frame.getAttribute("sandbox"), "");
  assert.equal(await frame.getAttribute("referrerpolicy"), "no-referrer");
  await page.frameLocator(".file-html-preview").getByRole("heading", { name: "HTML remains sandboxed" }).waitFor();
  assert.equal(await page.evaluate(() => window.filePwned), undefined);
  assert.deepEqual(leaked, []);
  assert.deepEqual(errors, []);
});

test("P3 文件树：Shadow DOM 真实界面字号更新保留虚拟行、展开、选择和搜索输入", { skip: !chrome, timeout: 90000 }, async t => {
  const { page, errors } = await fixture(t, "docs/plain.md");
  const tree = page.locator('.file-navigation-tree');
  try {
    await tree.locator('[data-item-path="docs/plain.md"][aria-selected="true"]').waitFor();
  } catch (error) {
    console.error(await page.evaluate(() => { const host = document.querySelector('.file-navigation-tree'); return { requests: window.fileFixture.requests, bounds: host?.getBoundingClientRect().toJSON(), rows: [...(host?.shadowRoot?.querySelectorAll('[data-item-path]') || [])].map(row => ({ path: row.dataset.itemPath, selected: row.getAttribute('aria-selected'), rect: row.getBoundingClientRect().toJSON() })) }; }));
    throw error;
  }
  await page.getByRole('button', { name: 'Search files', exact: true }).click();
  const search = page.getByRole('searchbox', { name: 'Search files' });
  await search.fill('plain');
  await page.evaluate(() => {
    const input = document.querySelector('.file-sidebar-search input'); input.setSelectionRange(1, 4);
    window.fileNavigationBefore = { input, host: document.querySelector('.file-navigation-tree'), reads: window.fileFixture.requests.length };
  });
  for (const [mode, ui, label] of [["small", 13, 12], ["normal", 14, 13], ["large", 16, 15]]) {
    await page.evaluate(async mode => { window.fileFixture.typography.update(mode); await window.fileFixture.appearance.update('layout', { density: 'comfortable' }); await window.fileFixture.appearance.update('reading', { reading_font: 'serif' }); }, mode);
    await settle(page);
    const m = await page.evaluate(() => {
      const b = window.fileNavigationBefore, host = document.querySelector('.file-navigation-tree'), input = document.querySelector('.file-sidebar-search input');
      const row = host.shadowRoot.querySelector('[data-item-path="docs/plain.md"][role="treeitem"]'), style = getComputedStyle(row);
      const title = document.querySelector('.file-sidebar-title strong');
      return { host: b.host === host, input: b.input === input, value: input.value, start: input.selectionStart, end: input.selectionEnd, focused: document.activeElement === input, size: parseFloat(style.fontSize), family: style.fontFamily, height: row.getBoundingClientRect().height, selected: row.getAttribute('aria-selected'), expanded: host.shadowRoot.querySelector('[data-item-path="docs/"][role="treeitem"]').getAttribute('aria-expanded'), title: title ? parseFloat(getComputedStyle(title).fontSize) : null, search: parseFloat(getComputedStyle(input).fontSize), tab: parseFloat(getComputedStyle(document.querySelector('.file-panel-tabs [role="tab"]')).fontSize), reads: window.fileFixture.requests.length - b.reads };
    });
    assert.equal(m.host, true); assert.equal(m.input, true); assert.equal(m.value, 'plain'); assert.equal(m.start, 1); assert.equal(m.end, 4); assert.equal(m.focused, true);
    assert.equal(m.size, ui); assert.equal(m.search, ui); assert.equal(m.tab, ui); assert.equal(m.family.includes('ui-serif'), false); assert.equal(m.height, 30);
    assert.equal(m.selected, 'true'); assert.equal(m.expanded, 'true'); assert.equal(m.reads, 0);
  }
  await page.getByRole('button', { name: 'Close file search', exact: true }).click();
  assert.equal(await page.locator('.file-sidebar-title strong').evaluate(node => parseFloat(getComputedStyle(node).fontSize)), 15);
  assert.deepEqual(errors, []);
});
