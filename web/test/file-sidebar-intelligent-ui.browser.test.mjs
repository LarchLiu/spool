import assert from "node:assert/strict";
import test from "node:test";
import { mkdtemp, rm, mkdir } from "node:fs/promises";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { assertThinScrollbars } from "./scrollbar-assertions.mjs";

const chrome = process.env.CHROME_BIN;
async function fixture(t, path = "docs/first.md", params = {}, launchOptions = {}) {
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
    ...launchOptions,
  });
  const page = context.pages()[0];
  page.setDefaultTimeout(15000);
  const errors = [], workers = [], leaked = [];
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("worker", (worker) => workers.push(worker.url()));
  page.on("request", (request) => { if (/example\.invalid|private-image/.test(request.url())) leaked.push(request.url()); });
  await page.goto(server.resolvedUrls.local[0] + "file-sidebar-fixture?" + new URLSearchParams({ file: path, ...params }));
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

test("Project panel 滚动条：真实文件树 Shadow DOM 的亮暗细条保持虚拟滚动、文件预览与面板状态", { skip: !chrome, timeout: 90000 }, async (t) => {
  const { page, errors, leaked } = await fixture(t, "docs/first.md", { "tree-rows": "120" }, {
    ignoreDefaultArgs: ["--hide-scrollbars"],
    viewport: { width: 1280, height: 520 },
  });
  const scroller = page.locator('.file-navigation-tree [data-file-tree-virtualized-scroll="true"]');
  await scroller.waitFor();
  assert.ok(await scroller.evaluate(node => node.scrollHeight > node.clientHeight + 100), "必须使用真实虚拟文件树的溢出视口");
  const before = await page.evaluate(() => {
    window.projectTreeHost = document.querySelector(".file-navigation-tree");
    window.projectTreeScroller = window.projectTreeHost.shadowRoot.querySelector('[data-file-tree-virtualized-scroll="true"]');
    return { requests: [...window.fileFixture.requests], preview: document.querySelector(".file-preview").textContent };
  });
  const artifacts = fileURLToPath(new URL("../../build/artifacts/project-panel-scrollbars/", import.meta.url));
  await mkdir(artifacts, { recursive: true });
  for (const theme of ["light", "dark"]) {
    await page.evaluate(theme => window.fileFixture.theme(theme), theme);
    await settle(page);
    const scrollers = await assertThinScrollbars(page, theme);
    assert.ok(scrollers.some(entry => entry.shadow && entry.vertical), "必须验证 Shadow DOM 内的实际滚动条");
    await scroller.evaluate(node => { node.scrollTop = 0; });
    await scroller.hover();
    await page.mouse.wheel(0, 180);
    await page.waitForFunction(() => window.projectTreeScroller.scrollTop > 0);
    assert.equal(await scroller.evaluate(node => node === window.projectTreeScroller && node.getRootNode().host === window.projectTreeHost), true, "换主题不重建文件树或滚动容器");
    const rendered = await scroller.locator('[role="treeitem"]').count();
    assert.ok(rendered > 0 && rendered < 120, "继续使用虚拟化，不渲染全部文件来伪造滚动");
    assert.deepEqual(await page.evaluate(() => ({ requests: [...window.fileFixture.requests], preview: document.querySelector(".file-preview").textContent })), before, "滚动和主题变化不重读文件或清除预览");
    await page.locator(".file-sidebar").screenshot({ path: artifacts + `${theme}.png` });
  }
  const top = await scroller.evaluate(node => node.scrollTop);
  await page.getByRole("tab", { name: "Git panel", exact: true }).click();
  await page.getByRole("tab", { name: "Project panel", exact: true }).click();
  assert.deepEqual(await scroller.evaluate(node => [node === window.projectTreeScroller, node.scrollTop]), [true, top], "切换面板仍保留文件树和滚动位置");
  await assertThinScrollbars(page, "dark");
  await page.emulateMedia({ forcedColors: "active" });
  assert.equal(await scroller.evaluate(node => getComputedStyle(node).scrollbarColor), "auto", "系统强制色仍优先");
  assert.deepEqual(errors, []);
  assert.deepEqual(leaked, []);
});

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

const shellModes = [["small", 13, 11, 12], ["normal", 14, 12, 13], ["large", 16, 13, 15]];
async function shellAppearance(page, mode, density = "normal") {
  await page.evaluate(async ({ mode, density }) => {
    window.fileFixture.typography.update(mode);
    await window.fileFixture.appearance.update("layout", { density });
    await window.fileFixture.appearance.update("reading", { reading_font: "serif" });
  }, { mode, density });
  await settle(page);
}

test("P3 文件外壳：目录信息弹窗更新真实角色与几何，保留原路径选区和打开状态", { skip: !chrome, timeout: 90000 }, async t => {
  const { page, errors } = await fixture(t, "docs/plain.md");
  const workspace = { path: "/fixture/workspace with long selectable directory name", kind: "worktree", branch: "feature/file-shell", available: true };
  await change(page, { workspace });
  await mode(page, "Source").waitFor();
  for (const width of [320, 1280]) {
    await page.setViewportSize({ width, height: 1000 });
    await settle(page);
    await page.getByRole("button", { name: "Session directory", exact: true }).evaluate(node => node.focus({ preventScroll: true }));
    const popup = page.getByRole("tooltip");
    await popup.waitFor();
    await settle(page);
    await page.evaluate(() => {
      const popup = document.querySelector(".session-workspace-popover"), path = popup.querySelector(".session-workspace-path");
      const range = document.createRange(); range.setStart(path.firstChild, 2); range.setEnd(path.firstChild, 18);
      const selection = getSelection(); selection.removeAllRanges(); selection.addRange(range);
      window.fileInfoBefore = { popup, path, text: selection.toString(), reads: window.fileFixture.requests.length };
    });
    for (const [mode, , meta] of shellModes) {
      await shellAppearance(page, mode, "comfortable");
      const m = await page.evaluate(() => {
        const before = window.fileInfoBefore, popup = document.querySelector(".session-workspace-popover"), path = popup.querySelector(".session-workspace-path"), style = getComputedStyle(path), bounds = popup.getBoundingClientRect();
        return { popup: popup === before.popup, path: path === before.path, text: getSelection().toString(), expected: before.text, size: parseFloat(style.fontSize), line: parseFloat(style.lineHeight), family: style.fontFamily, branch: parseFloat(getComputedStyle(popup.querySelector(".session-workspace-branch")).fontSize), left: bounds.left, right: bounds.right, top: bounds.top, bottom: bounds.bottom, width: innerWidth, height: innerHeight, reads: window.fileFixture.requests.length - before.reads };
      });
      assert.equal(m.popup, true); assert.equal(m.path, true); assert.equal(m.text, m.expected);
      assert.equal(m.size, meta); assert.equal(m.branch, meta); assert.equal(m.line, meta * 1.5);
      assert.equal(m.family.includes("ui-serif"), false); assert.equal(m.reads, 0);
      assert.ok(m.left >= 8 && m.right <= m.width - 8 + 1, JSON.stringify(m));
      assert.ok(m.top >= 8 && m.bottom <= m.height - 8 + 1, JSON.stringify(m));
    }
    await page.keyboard.press("Escape");
    await popup.waitFor({ state: "detached" });
    await page.getByRole("button", { name: "Session directory", exact: true }).evaluate(node => node.blur());
  }
  await change(page, { workspace: { ...workspace, available: false } });
  await page.getByRole("button", { name: "Session directory", exact: true }).focus();
  const missing = page.getByRole("tooltip").getByRole("status");
  await missing.waitFor();
  assert.equal(await missing.evaluate(node => parseFloat(getComputedStyle(node).fontSize)), 15);
  assert.match(await missing.textContent(), /Session directory is unavailable/);
  assert.deepEqual(errors, []);
});

test("P3 文件外壳：工作区菜单三档字号与密度保留五个完整选项、焦点和禁用选择", { skip: !chrome, timeout: 90000 }, async t => {
  const { page, errors } = await fixture(t, "docs/plain.md");
  const workspaces = Array.from({ length: 7 }, (_, index) => ({ path: index === 0 ? "/fixture/workspace" : `/fixture/workspace-${index}-with-long-directory-description`, kind: index === 0 ? "main" : "worktree", branch: `feature/shell-${index}`, available: index !== 1 }));
  await change(page, { workspaces });
  for (const width of [320, 1280]) {
    await page.setViewportSize({ width, height: 1000 });
    const trigger = page.getByRole("button", { name: "Switch directory", exact: true });
    await trigger.click();
    const menu = page.getByRole("listbox", { name: "Switch directory", exact: true });
    await menu.waitFor();
    await page.keyboard.press("ArrowDown");
    await page.evaluate(() => { window.fileMenuBefore = { menu: document.querySelector(".file-workspace-menu"), focused: document.activeElement, reads: window.fileFixture.requests.length }; });
    for (const [mode, ui, meta] of shellModes) for (const density of ["compact", "normal", "comfortable"]) {
      await shellAppearance(page, mode, density);
      const m = await page.evaluate(() => {
        const before = window.fileMenuBefore, menu = document.querySelector(".file-workspace-menu"), button = menu.querySelector('[role="option"]'), description = button.querySelector("small"), style = getComputedStyle(menu), bounds = menu.getBoundingClientRect();
        const firstFive = [...menu.children].slice(0, 5).reduce((height, row) => height + row.getBoundingClientRect().height, 0) + parseFloat(style.paddingTop) + parseFloat(style.paddingBottom) + parseFloat(style.borderTopWidth) + parseFloat(style.borderBottomWidth);
        const tab = document.querySelector('.file-panel-tabs [aria-selected="true"]');
        return { menu: menu === before.menu, focus: document.activeElement === before.focused, focused: document.activeElement.dataset.value, selected: menu.querySelector('[aria-selected="true"]').dataset.value, disabled: menu.querySelectorAll(":disabled").length, choices: window.fileFixture.workspaceChoices.length, reads: window.fileFixture.requests.length - before.reads, ui: parseFloat(getComputedStyle(button).fontSize), meta: parseFloat(getComputedStyle(description).fontSize), family: getComputedStyle(button).fontFamily, firstFive, height: bounds.height, left: bounds.left, right: bounds.right, viewport: innerWidth, tab: parseFloat(getComputedStyle(tab).fontSize), weight: getComputedStyle(tab).fontWeight, tabHeight: tab.getBoundingClientRect().height };
      });
      assert.equal(m.menu, true); assert.equal(m.focus, true); assert.equal(m.focused, workspaces[2].path);
      assert.equal(m.selected, workspaces[0].path); assert.equal(m.disabled, 1); assert.equal(m.choices, 0); assert.equal(m.reads, 0);
      assert.equal(m.ui, ui); assert.equal(m.meta, meta); assert.equal(m.family.includes("ui-serif"), false);
      assert.ok(Math.abs(m.height - m.firstFive) < 2, JSON.stringify(m));
      assert.ok(m.left >= 8 && m.right <= m.viewport - 8 + 1, JSON.stringify(m));
      assert.equal(m.tab, ui); assert.equal(m.weight, "600"); assert.ok(m.tabHeight >= 40);
    }
    await page.keyboard.press("Escape");
    await menu.waitFor({ state: "detached" });
    assert.equal(await trigger.evaluate(node => document.activeElement === node), true);
  }
  await page.getByRole("button", { name: "Switch directory", exact: true }).click();
  await page.getByRole("option").filter({ hasText: "workspace-2-with-long-directory-description" }).click();
  await page.waitForFunction(path => window.fileFixture.requests.some(request => new URL(request, location.origin).searchParams.get("workspace") === path), workspaces[2].path);
  assert.deepEqual(await page.evaluate(() => window.fileFixture.workspaceChoices), [workspaces[2].path]);
  const project = page.getByRole("tab", { name: "Project panel", exact: true });
  await project.focus(); await page.keyboard.press("ArrowRight");
  assert.equal(await page.getByRole("tab", { name: "Git panel", exact: true }).getAttribute("aria-selected"), "true");
  await page.keyboard.press("ArrowLeft");
  assert.equal(await project.getAttribute("aria-selected"), "true");
  assert.deepEqual(errors, []);
});

test("P3 文件外壳：错误重试、截断与上传通知消费辅助角色且偏好更新不重放请求", { skip: !chrome, timeout: 90000 }, async t => {
  const { page, errors } = await fixture(t, "docs/plain.md");
  await page.evaluate(() => window.fileFixture.directory("Fixture directory unavailable"));
  await page.getByRole("button", { name: "Refresh files", exact: true }).click();
  const notice = page.locator(".file-tree-pane > .file-panel-notice").filter({ hasText: "Fixture directory unavailable" });
  await notice.waitFor();
  await notice.getByRole("button", { name: "Retry", exact: true }).focus();
  await page.evaluate(() => { window.fileNoticeBefore = { notice: document.querySelector('.file-tree-pane > .file-panel-notice'), focus: document.activeElement, reads: window.fileFixture.requests.length }; });
  for (const [mode, , , secondary] of shellModes) {
    await shellAppearance(page, mode, "comfortable");
    const m = await page.evaluate(() => {
      const before = window.fileNoticeBefore, notice = document.querySelector('.file-tree-pane > .file-panel-notice'), style = getComputedStyle(notice);
      return { node: notice === before.notice, focus: document.activeElement === before.focus, reads: window.fileFixture.requests.length - before.reads, size: parseFloat(style.fontSize), line: parseFloat(style.lineHeight), text: notice.textContent };
    });
    assert.equal(m.node, true); assert.equal(m.focus, true); assert.equal(m.reads, 0);
    assert.equal(m.size, secondary); assert.equal(m.line, secondary * 1.5); assert.match(m.text, /Fixture directory unavailable/);
  }
  await page.evaluate(() => window.fileFixture.directory("", true));
  await notice.getByRole("button", { name: "Retry", exact: true }).click();
  await page.getByText("Large directories show up to 2,000 entries.", { exact: true }).waitFor();
  await change(page, { project: { id: "fixture-project", name: "Fixture files", archived: false, shared_chats: false, can_upload: true } });
  await page.getByLabel("Upload files", { exact: true }).setInputFiles({ name: "fixture.txt", mimeType: "text/plain", buffer: Buffer.from("synthetic file") });
  const upload = page.locator(".file-upload-status").getByRole("alert");
  await upload.waitFor();
  await page.evaluate(() => { window.fileUploadBefore = { notice: document.querySelector('.file-upload-status'), requests: window.fileFixture.requests.length }; });
  for (const [mode, , , secondary] of shellModes) {
    await shellAppearance(page, mode);
    const m = await page.evaluate(() => {
      const before = window.fileUploadBefore, notice = document.querySelector('.file-upload-status');
      return { node: notice === before.notice, size: parseFloat(getComputedStyle(notice.querySelector('[role="alert"]')).fontSize), requests: window.fileFixture.requests.length - before.requests };
    });
    assert.equal(m.node, true); assert.equal(m.size, secondary); assert.equal(m.requests, 0);
  }
  assert.match(await upload.textContent(), /Fixture upload rejected/);
  await page.locator(".file-upload-status").getByRole("button", { name: "Dismiss", exact: true }).click();
  assert.equal(await page.locator(".file-upload-status").count(), 0);
  assert.deepEqual(errors, []);
});
