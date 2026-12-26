import assert from "node:assert/strict";
import test from "node:test";
import { mkdir, writeFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { readDesktopPreload } from "./desktop-preload-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";

const chrome = process.env.CHROME_BIN;
const frames = (page) =>
  page.evaluate(
    () =>
      new Promise((resolve) =>
        requestAnimationFrame(() =>
          requestAnimationFrame(() => requestAnimationFrame(resolve)),
        ),
      ),
  );
async function start(t) {
  requireRunTemp();
  const server = await createTestViteServer(t, {
    configFile: fileURLToPath(
      new URL("../typography-preview.config.mjs", import.meta.url),
    ),
    server: { port: 0, strictPort: false },
  });
  await server.listen();
  const browser = await chromium.launch({
    executablePath: chrome,
    headless: true,
  });
  t.after(() => browser.close());
  const context = await browser.newContext({
    viewport: { width: 1280, height: 1000 },
  });
  await context.addInitScript(() => {
    window.ownedChatStorage = localStorage;
  });
  return {
    context,
    url: `${server.resolvedUrls.local[0]}dev/chat-presentation`,
  };
}
async function measure(page) {
  return page.evaluate(() => {
    const style = (selector) => {
      const element = document.querySelector(selector),
        value = getComputedStyle(element),
        box = element.getBoundingClientRect();
      return {
        fontSize: value.fontSize,
        lineHeight: value.lineHeight,
        fontWeight: value.fontWeight,
        color: value.color,
        width: box.width,
        height: box.height,
        scrollWidth: element.scrollWidth,
        clientWidth: element.clientWidth,
        paddingTop: value.paddingTop,
        radius: value.borderTopLeftRadius,
      };
    };
    return {
      root: getComputedStyle(document.documentElement).fontSize,
      assistant: style(".assistant-text .markdown p"),
      user: style(".user-bubble"),
      input: style(".composer textarea"),
      ui: style(".nav-chat-title"),
      meta: style(".message-footer time"),
      label: style(".permission-summary"),
      toggle: style(".user-message-toggle"),
      link: style(".assistant-text a"),
      composer: style(".composer"),
      overflow: document.documentElement.scrollWidth > innerWidth + 1,
    };
  });
}

test(
  "P3 首批：正式聊天组件三模式、三语言、双主题与三宽度的真实角色绑定",
  { skip: !chrome, timeout: 180000 },
  async (t) => {
    const { context, url } = await start(t),
      page = await context.newPage(),
      errors = [],
      requests = [];
    page.on("pageerror", (error) => errors.push(error.message));
    page.on("request", (request) => {
      if (new URL(request.url()).pathname.startsWith("/api/"))
        requests.push(request.url());
    });
    await page.goto(url);
    await page.waitForFunction(() => window.spoolChatPresentation);
    const reports = [];
    for (const language of ["zh-CN", "en", "ja"])
      for (const theme of ["light", "dark"]) {
        await page.evaluate((ui) => window.spoolChatPresentation.setUI(ui), {
          language,
          theme,
        });
        for (const width of [320, 768, 1280]) {
          await page.setViewportSize({ width, height: 1000 });
          for (const [mode, body, ui, meta] of [
            ["small", 14, 13, 11],
            ["normal", 15, 14, 12],
            ["large", 18, 16, 13],
          ]) {
            await page.evaluate(
              (mode) => window.spoolChatPresentation.typography.update(mode),
              mode,
            );
            await frames(page);
            const report = await measure(page),
              input = width === 320 ? Math.max(16, body) : body;
            assert.equal(report.root, "16px", "不改变浏览器根字号");
            for (const role of ["assistant", "user"]) {
              assert.equal(
                report[role].fontSize,
                `${body}px`,
                `${language}/${theme}/${width}/${mode}/${role}`,
              );
              assert.equal(parseFloat(report[role].lineHeight), body * 1.75);
              assert.equal(report[role].fontWeight, "400");
            }
            assert.equal(report.input.fontSize, `${input}px`);
            assert.ok(
              Math.abs(parseFloat(report.input.lineHeight) - input * 1.65) <
                0.001,
            );
            assert.equal(report.ui.fontSize, `${ui}px`);
            assert.equal(report.meta.fontSize, `${meta}px`);
            assert.equal(report.label.fontSize, `${ui}px`);
            assert.equal(report.label.fontWeight, "400");
            assert.equal(report.toggle.fontSize, `${ui}px`);
            assert.equal(report.toggle.color, report.ui.color);
            assert.equal(
              report.input.color,
              report.assistant.color,
              "输入与正文使用正文色，不用品牌色",
            );
            assert.notEqual(
              report.link.color,
              report.assistant.color,
              "链接保留独立颜色语义",
            );
            assert.equal(report.overflow, false);
            assert.ok(
              report.input.height >= parseFloat(report.input.lineHeight),
            );
            assert.ok(report.input.width <= report.composer.width);
            assert.ok(report.ui.height >= parseFloat(report.ui.lineHeight));
            reports.push({ language, theme, width, mode, ...report });
          }
        }
      }
    assert.equal(
      await page.evaluate(() => window.ownedChatStorage.length),
      0,
      "隔离预览不访问真实偏好",
    );
    assert.deepEqual(requests, []);
    assert.deepEqual(errors, []);
    const artifacts = fileURLToPath(
      new URL("../../build/artifacts/typography-p3/", import.meta.url),
    );
    await mkdir(artifacts, { recursive: true });
    await writeFile(
      `${artifacts}/chat-matrix.json`,
      JSON.stringify(reports, null, 2),
    );
    await page.screenshot({ path: `${artifacts}/chat.png` });
  },
);

test(
  "P3 首批：切换保留输入、合成状态、消息展开和阅读锚点；密度/配色/动效分类",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    const { context, url } = await start(t),
      page = await context.newPage(),
      errors = [];
    page.on("pageerror", (error) => errors.push(error.message));
    await page.goto(url);
    await page.waitForFunction(() => window.spoolChatPresentation);
    await frames(page);
    const input = page.getByRole("textbox", { name: "P3 合成草稿" });
    await input.fill(
      "未提交中文・日本語・English\n第二行\n第三行\n第四行\n第五行\n第六行",
    );
    await input.evaluate((el) => {
      window.originalChatInput = el;
      el.focus();
      el.setSelectionRange(2, 9);
      window.compositionEnded = 0;
      el.addEventListener("compositionend", () => window.compositionEnded++);
      el.dispatchEvent(
        new CompositionEvent("compositionstart", {
          bubbles: true,
          data: "中文",
        }),
      );
    });
    await page
      .locator(".user-message-toggle")
      .first()
      .evaluate((el) => el.click());
    const anchor = await page.evaluate(async () => {
      const { captureTypographyAnchor } =
        await import("/src/typography-layout.ts");
      const history = document.querySelector(".history");
      history.scrollTop =
        document.querySelector('[data-anchor-id="turn-4"]').offsetTop -
        history.offsetTop +
        80;
      return captureTypographyAnchor(history);
    });
    const before = await measure(page);
    const measureCount = await page.evaluate(async () => {
      const { subscribeTypographyMeasurements } =
        await import("/src/typography-layout.ts");
      let count = 0;
      const stop = subscribeTypographyMeasurements(() => count++);
      try {
        await window.spoolChatPresentation.typography.update("large");
        await new Promise((resolve) =>
          requestAnimationFrame(() =>
            requestAnimationFrame(() => requestAnimationFrame(resolve)),
          ),
        );
      } finally {
        stop();
      }
      return count;
    });
    assert.equal(measureCount, 1, "同一次字号提交只通知一次正式测量");
    await frames(page);
    const after = await measure(page);
    assert.ok(after.input.height > before.input.height);
    const state = await input.evaluate((el) => ({
      same: el === window.originalChatInput,
      active: document.activeElement === el,
      value: el.value,
      selection: [el.selectionStart, el.selectionEnd],
      ended: window.compositionEnded,
    }));
    assert.equal(state.same, true);
    assert.equal(state.active, true);
    assert.deepEqual(state.selection, [2, 9]);
    assert.match(state.value, /未提交/);
    assert.equal(state.ended, 0);
    assert.equal(
      await page
        .locator(".user-bubble-content")
        .first()
        .getAttribute("data-expanded"),
      "true",
    );
    const restored = await page.evaluate(async () => {
      const { captureTypographyAnchor } =
        await import("/src/typography-layout.ts");
      return captureTypographyAnchor(document.querySelector(".history"));
    });
    assert.ok(anchor);
    assert.equal(restored.id, anchor.id);
    assert.equal(restored.block, anchor.block);
    assert.ok(Math.abs(restored.offset - anchor.offset) < 2);
    await input.evaluate((el) =>
      el.dispatchEvent(
        new KeyboardEvent("keydown", {
          bubbles: true,
          key: "Enter",
          isComposing: true,
        }),
      ),
    );
    assert.equal(
      await page.evaluate(() => window.spoolChatPresentation.submitted()),
      0,
    );
    const versions = () =>
      page.evaluate(async () => {
        const { typographyRevision, layoutRevision } =
          await import("/src/typography-layout.ts");
        return { typography: typographyRevision(), layout: layoutRevision() };
      });
    const initialVersions = await versions();
    await page.evaluate(() =>
      window.spoolChatPresentation.appearance.update("layout", {
        density: "compact",
        corner_style: "rounded",
      }),
    );
    await frames(page);
    const dense = await measure(page),
      densityVersions = await versions();
    assert.equal(densityVersions.typography, initialVersions.typography);
    assert.ok(densityVersions.layout > initialVersions.layout);
    assert.equal(
      parseFloat(dense.input.paddingTop),
      parseFloat(after.input.paddingTop) * 0.75,
    );
    assert.equal(
      parseFloat(dense.composer.radius),
      parseFloat(after.composer.radius) * 1.5,
    );
    assert.equal(dense.input.fontSize, after.input.fontSize);
    assert.ok(
      await page
        .locator(".send")
        .evaluate((el) => el.getBoundingClientRect().height >= 32),
      "密度不缩小发送按钮",
    );
    await page.evaluate(() =>
      window.spoolChatPresentation.setUI({ language: "zh-CN", theme: "dark" }),
    );
    await frames(page);
    assert.deepEqual(await versions(), densityVersions, "主题只刷新绘制");
    await page.evaluate(() =>
      window.spoolChatPresentation.appearance.update("accessibility", {
        motion: "reduce",
        contrast: "more",
        transparency: "reduce",
      }),
    );
    await frames(page);
    assert.deepEqual(await versions(), densityVersions);
    assert.equal(
      await page
        .locator(".turn")
        .first()
        .evaluate((el) => getComputedStyle(el).animationName),
      "none",
    );
    const contrast = await measure(page);
    assert.equal(contrast.meta.color, contrast.assistant.color);
    assert.equal(
      await page.evaluate(async () =>
        (await import("/src/appearance.ts")).presentationScrollBehavior(),
      ),
      "auto",
    );
    await page.locator(".workspace > header button").click();
    await frames(page);
    assert.ok(
      await page
        .locator(".history")
        .evaluate((el) => el.scrollHeight - el.clientHeight - el.scrollTop < 2),
      "减少动效时主动贴底不做平滑位移",
    );
    await page.evaluate(() =>
      window.spoolChatPresentation.typography.update("small"),
    );
    await frames(page);
    assert.ok(
      await page
        .locator(".history")
        .evaluate((el) => el.scrollHeight - el.clientHeight - el.scrollTop < 2),
      "字号切换保留跟随最新",
    );
    await page.evaluate(() =>
      window.spoolChatPresentation.appearance.reset("accessibility"),
    );
    await page.emulateMedia({
      reducedMotion: "reduce",
      forcedColors: "active",
    });
    await frames(page);
    assert.equal(
      await page.evaluate(async () =>
        (await import("/src/appearance.ts")).presentationScrollBehavior(),
      ),
      "auto",
      "应用默认不能关闭系统减少动效",
    );
    assert.equal(
      await page
        .locator(".composer")
        .evaluate((el) => getComputedStyle(el).forcedColorAdjust),
      "auto",
    );
    assert.deepEqual(errors, []);
  },
);

test(
  "P3 首批：Desktop 初次挂载使用真实只读宿主字号，normal 同值初值也应用",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    const { context, url } = await start(t),
      page = await context.newPage();
    await page.addInitScript({
      content: `window.chatNativeEvents = new Map(); window.mygo = { platform: "linux", on: (name, listener) => window.chatNativeEvents.set(name, listener) }; ${await readDesktopPreload()}`,
    });
    await page.goto(url);
    await frames(page);
    assert.equal(await page.locator(".composer").count(), 0);
    await page.evaluate(() =>
      window.chatNativeEvents.get("spool:typography-changed")({
        text_size: "large",
        sequence: 4,
      }),
    );
    await page.waitForFunction(() => window.spoolChatPresentation);
    await frames(page);
    assert.equal((await measure(page)).input.fontSize, "18px");
    await page.evaluate(() =>
      window.chatNativeEvents.get("spool:typography-changed")({
        text_size: "small",
        sequence: 3,
      }),
    );
    assert.equal((await measure(page)).input.fontSize, "18px", "拒绝迟到快照");
    await page.reload();
    await frames(page);
    assert.equal(await page.locator(".composer").count(), 0);
    await page.evaluate(() =>
      window.chatNativeEvents.get("spool:typography-changed")({
        text_size: "normal",
        sequence: 5,
      }),
    );
    await page.waitForFunction(() => window.spoolChatPresentation);
    await frames(page);
    assert.equal((await measure(page)).input.fontSize, "15px");
  },
);
