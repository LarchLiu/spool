import assert from "node:assert/strict";
import test from "node:test";
import { mkdir, writeFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { readDesktopPreload } from "./desktop-preload-fixture.mjs";
import { defaultAppearance } from "../.test-build/appearance-preferences.js";
const chrome = process.env.CHROME_BIN;
const frames = page => page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => requestAnimationFrame(resolve)))));
async function start(t) {
  requireRunTemp();
  const server = await createTestViteServer(t, { configFile: fileURLToPath(new URL("../typography-preview.config.mjs", import.meta.url)), server: { port: 0, strictPort: false } });
  await server.listen();
  const browser = await chromium.launch({ executablePath: chrome, headless: true }); t.after(() => browser.close());
  const context = await browser.newContext({ locale: "en-US", viewport: { width: 1280, height: 1800 } });
  await context.addInitScript(() => { window.ownedAppearanceStorage = localStorage; });
  return { context, url: `${server.resolvedUrls.local[0]}dev/typography` };
}
test("外观 P2：真实候选布局、纯色不重测、隔离草稿应用/取消与系统信号", { skip: !chrome, timeout: 120000 }, async t => {
  const { context, url } = await start(t); const page = await context.newPage(); const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  await page.goto(url); await page.getByLabel("配置", { exact: true }).selectOption("candidate"); await frames(page);
  const baseline = await page.evaluate(async () => {
    const { appearancePreferences, documentAppearance } = await import("/src/appearance.ts");
    const { typographyRevision, layoutRevision } = await import("/src/typography-layout.ts");
    window.appearanceExperiment = appearancePreferences();
    return { typography: typographyRevision(), layout: layoutRevision(), snapshot: documentAppearance().getSnapshot() };
  });
  await page.evaluate(() => window.appearanceExperiment.update("palette", { theme_style: "custom", custom_colors: { base: "spool", light: { background: "#EEEEEE" }, dark: { background: "#222222" } } })); await frames(page);
  const painted = await page.evaluate(async () => {
    const { typographyRevision, layoutRevision } = await import("/src/typography-layout.ts");
    return { typography: typographyRevision(), layout: layoutRevision(), background: getComputedStyle(document.querySelector("#typography-scenes")).backgroundColor };
  });
  assert.equal(painted.typography, baseline.typography); assert.equal(painted.layout, baseline.layout); assert.equal(painted.background, "rgb(238, 238, 238)");
  const editor = page.getByRole("textbox", { name: "合成多行草稿", exact: true }); await editor.fill("未提交中文・日本語・English\n第二行\n第三行");
  await editor.evaluate(el => { window.appearanceOriginalInput = el; el.focus(); el.setSelectionRange(2, 7); });
  await page.evaluate(() => window.appearanceExperiment.update("layout", { density: "compact" })); await frames(page);
  const density = await page.evaluate(async () => {
    const { typographyRevision, layoutRevision } = await import("/src/typography-layout.ts");
    const el = document.querySelector('textarea[aria-label="合成多行草稿"]');
    return { typography: typographyRevision(), layout: layoutRevision(), same: el === window.appearanceOriginalInput, active: document.activeElement === el, selection: [el.selectionStart, el.selectionEnd], value: el.value };
  });
  assert.equal(density.typography, painted.typography); assert.ok(density.layout > painted.layout); assert.equal(density.same, true); assert.equal(density.active, true); assert.deepEqual(density.selection, [2, 7]); assert.match(density.value, /未提交/);
  await page.getByLabel("阅读字体", { exact: true }).selectOption("serif"); await page.getByLabel("阅读行距", { exact: true }).selectOption("relaxed"); assert.equal(await page.getByLabel("阅读栏宽", { exact: true }).count(), 0); await page.evaluate(() => window.appearanceExperiment.update("reading", { reading_width: "narrow" })); await frames(page);
  const reading = await page.evaluate(async () => {
    const { typographyRevision, layoutRevision } = await import("/src/typography-layout.ts");
    const paragraph = document.querySelector(".assistant-text .markdown p");
    return { typography: typographyRevision(), layout: layoutRevision(), family: getComputedStyle(paragraph).fontFamily, fontSize: getComputedStyle(paragraph).fontSize, lineHeight: getComputedStyle(paragraph).lineHeight, maxWidth: getComputedStyle(paragraph).maxWidth };
  });
  assert.ok(reading.typography > density.typography); assert.equal(reading.layout, density.layout); assert.match(reading.family, /serif/); assert.equal(reading.maxWidth, "none");
  const storage = () => page.evaluate(() => Array.from({ length: localStorage.length }, (_, index) => { const key = localStorage.key(index); return [key, localStorage.getItem(key)]; }));
  await page.getByRole("button", { name: "编辑配色草稿", exact: true }).click(); const beforeDraft = await storage();
  await page.getByLabel("草稿背景", { exact: true }).fill("#dddddd"); await frames(page);
  assert.deepEqual(await storage(), beforeDraft, "草稿不写盘或发布偏好");
  assert.equal(await page.locator("#typography-scenes").evaluate(el => getComputedStyle(el).backgroundColor), "rgb(221, 221, 221)");
  await page.getByRole("button", { name: "取消配色草稿", exact: true }).click(); await frames(page);
  assert.deepEqual(await storage(), beforeDraft); assert.equal(await page.locator("#typography-scenes").evaluate(el => getComputedStyle(el).backgroundColor), "rgb(238, 238, 238)");
  await page.getByRole("button", { name: "编辑配色草稿", exact: true }).click(); await page.getByLabel("草稿背景", { exact: true }).fill("#cccccc"); await frames(page);
  await page.getByRole("button", { name: "应用配色草稿", exact: true }).click(); await frames(page);
  assert.notDeepEqual(await storage(), beforeDraft);
  assert.equal(await page.locator("#typography-scenes").evaluate(el => getComputedStyle(el).backgroundColor), "rgb(204, 204, 204)");
  const beforeSystem = await page.evaluate(async () => { const { typographyRevision } = await import("/src/typography-layout.ts"); return typographyRevision(); });
  await page.emulateMedia({ reducedMotion: "reduce", contrast: "more", forcedColors: "active" }); await frames(page);
  const system = await page.evaluate(async () => { const { documentAppearance } = await import("/src/appearance.ts"); const { typographyRevision } = await import("/src/typography-layout.ts"); return { snapshot: documentAppearance().getSnapshot(), typography: typographyRevision() }; });
  assert.equal(system.snapshot.reduceMotion, true); assert.equal(system.snapshot.moreContrast, true); assert.equal(system.snapshot.system.forcedColors, true); assert.equal(system.typography, beforeSystem);
  assert.equal(await page.evaluate(() => window.ownedAppearanceStorage.length), 0, "开发预览不污染真实存储");
  const artifact = fileURLToPath(new URL("../../build/artifacts/appearance-p2/", import.meta.url)); await mkdir(artifact, { recursive: true });
  await writeFile(`${artifact}/dynamic.json`, JSON.stringify({ baseline, painted, density, reading, system, errors }, null, 2)); await page.screenshot({ path: `${artifact}/dynamic.png` });
  assert.deepEqual(errors, []);
});
test("外观 P2：真实跨页组存储、Relay 隔离、未来版本保护与 Desktop 实际 preload", { skip: !chrome, timeout: 120000 }, async t => {
  const { context, url } = await start(t); const one = await context.newPage(), two = await context.newPage(); const errors = [];
  for (const page of [one, two]) { page.on("pageerror", error => errors.push(error.message)); await page.goto(url); await page.evaluate(async () => {
    Object.defineProperty(window, "localStorage", { configurable: true, value: window.ownedAppearanceStorage });
    const { createAppearancePreferences, browserAppearanceChannel } = await import("/src/appearance-preferences.ts");
    window.realAppearance = createAppearancePreferences(browserAppearanceChannel(window));
  }); }
  await one.evaluate(() => window.realAppearance.update("reading", { reading_font: "serif" }));
  await two.waitForFunction(() => window.realAppearance.getSnapshot().preferences.reading.reading_font === "serif");
  await two.evaluate(() => window.realAppearance.update("layout", { density: "compact" }));
  await one.waitForFunction(() => window.realAppearance.getSnapshot().preferences.layout.density === "compact");
  await one.evaluate(async () => { localStorage.setItem("spool.typography.v1", '{"text_size":"large"}'); localStorage.setItem("spool.ui-preferences.v1", '{"theme":"dark","language":"ja"}'); await window.realAppearance.reset("reading"); });
  await two.waitForFunction(() => window.realAppearance.getSnapshot().preferences.reading.reading_font === "system");
  assert.equal(await one.evaluate(() => localStorage.getItem("spool.typography.v1")), '{"text_size":"large"}');
  const server = "a".repeat(52); await one.evaluate(async server => {
    const { createAppearancePreferences, browserAppearanceChannel } = await import("/src/appearance-preferences.ts");
    const surface = new Proxy(window, { get(target, key) { if (key === "location") return { pathname: `/web/${server}/wiki.html` }; const value = Reflect.get(target, key); return typeof value === "function" ? value.bind(target) : value; } });
    window.relayAppearance = createAppearancePreferences(browserAppearanceChannel(surface)); await window.relayAppearance.update("reading", { reading_width: "wide" });
  }, server);
  assert.equal(await one.evaluate(() => window.realAppearance.getSnapshot().preferences.reading.reading_width), "normal");
  await one.evaluate(() => { localStorage.setItem("spool.appearance.v1.code", '{"version":7,"code":{"future":"value"}}'); window.realAppearance.refresh(); });
  assert.equal(await one.evaluate(async () => { try { await window.realAppearance.update("code", { code_size: "larger" }); return false; } catch { return true; } }), true);
  await one.evaluate(() => window.realAppearance.update("layout", { density: "comfortable" }));
  assert.equal(await one.evaluate(() => localStorage.getItem("spool.appearance.v1.code")), '{"version":7,"code":{"future":"value"}}');
  const native = await context.newPage(); const preload = await readDesktopPreload("desktopWindowPreload");
  await native.addInitScript(({ preload, preferences }) => {
    window.nativeAppearanceDefaults = preferences;
    window.mygo = { platform: "darwin", on(name, listener) { (window.appearanceNativeListeners ??= {})[name] = listener; }, call: async () => ({}) };
    new Function(preload)();
    window.appearanceNativeListeners["spool:appearance-preferences-changed"]({ preferences: { ...window.nativeAppearanceDefaults, reading: { ...window.nativeAppearanceDefaults.reading, reading_font: "serif" }, accessibility: { ...window.nativeAppearanceDefaults.accessibility, motion: "reduce" } }, sequence: 5 });
  }, { preload, preferences: defaultAppearance });
  native.on("pageerror", error => errors.push(error.message)); await native.goto(url); await frames(native);
  const actual = await native.evaluate(async () => {
    const { appearancePreferences, documentAppearance } = await import("/src/appearance.ts"); const store = appearancePreferences();
    documentAppearance();
    const first = store.getSnapshot();
    window.appearanceNativeListeners["spool:typography-changed"]({ text_size: "normal", sequence: 1 });
    const motionAtReady = document.documentElement.dataset.appearanceMotion;
    window.appearanceNativeListeners["spool:appearance-preferences-changed"]({ preferences: { ...window.nativeAppearanceDefaults, reading: { ...window.nativeAppearanceDefaults.reading, reading_font: "system" } }, sequence: 6 });
    window.appearanceNativeListeners["spool:appearance-preferences-changed"]({ preferences: { ...window.nativeAppearanceDefaults, reading: { ...window.nativeAppearanceDefaults.reading, reading_font: "serif" } }, sequence: 5 });
    let rejected = false; try { await store.update("reading", { reading_font: "serif" }); } catch { rejected = true; }
    return { first, final: store.getSnapshot(), motionAtReady, rejected, frozen: Object.isFrozen(window.spoolDesktopAppearancePreferences) };
  });
  assert.equal(actual.first.preferences.reading.reading_font, "serif"); assert.equal(actual.final.preferences.reading.reading_font, "system"); assert.equal(actual.final.status, "read-only"); assert.equal(actual.rejected, true); assert.equal(actual.frozen, true); assert.equal(actual.motionAtReady, "reduce");
  assert.deepEqual(errors, []);
});
