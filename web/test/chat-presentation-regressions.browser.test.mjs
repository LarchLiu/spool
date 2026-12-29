import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { readDesktopPreload } from "./desktop-preload-fixture.mjs";
import { defaultAppearance } from "../.test-build/appearance-preferences.js";
import { requireRunTemp } from "../../tools/test-scratch.mjs";

const chrome = process.env.CHROME_BIN;
const frames = (page) =>
  page.evaluate(
    () =>
      new Promise((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(resolve)),
      ),
  );

async function start(t, client) {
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
    locale: "en-US",
    viewport: { width: 1280, height: 1000 },
    reducedMotion: "no-preference",
  });
  if (client === "Desktop") {
    const preload = await readDesktopPreload("desktopWindowPreload");
    await context.addInitScript(
      ({ preload, preferences }) => {
        window.testNativePreferences = preferences;
        window.testNativeSequence = 1;
        window.mygo = {
          platform: "darwin",
          on(name, listener) {
            (window.testNativeListeners ??= {})[name] = listener;
          },
          call: async () => ({}),
        };
        new Function(preload)();
        window.testNativeListeners["spool:appearance-preferences-changed"]({
          preferences,
          sequence: 1,
        });
        window.testNativeListeners["spool:typography-changed"]({
          text_size: "normal",
          sequence: 1,
        });
      },
      { preload, preferences: defaultAppearance },
    );
  }
  const page = await context.newPage();
  const errors = [];
  page.on("pageerror", (error) => errors.push(error.message));
  await page.goto(`${server.resolvedUrls.local[0]}dev/chat-presentation`);
  await page.waitForFunction(() => window.spoolChatPresentation);
  await frames(page);
  t.after(() => assert.deepEqual(errors, []));
  return page;
}

async function accessibility(page, client, patch) {
  await page.evaluate(
    async ({ client, patch }) => {
      if (client === "Desktop") {
        window.testNativePreferences = {
          ...window.testNativePreferences,
          accessibility: {
            ...window.testNativePreferences.accessibility,
            ...patch,
          },
        };
        window.testNativeListeners["spool:appearance-preferences-changed"]({
          preferences: window.testNativePreferences,
          sequence: ++window.testNativeSequence,
        });
      } else {
        await window.spoolChatPresentation.appearance.update(
          "accessibility",
          patch,
        );
      }
    },
    { client, patch },
  );
}

async function beginLatest(page) {
  const progress = await page.evaluate(async () => {
    const history = document.querySelector(".history");
    history.scrollTo({ top: 0, behavior: "instant" });
    document.querySelector(".workspace > header button").click();
    for (let frame = 0; frame < 60; frame++) {
      await new Promise(requestAnimationFrame);
      const remaining =
        history.scrollHeight - history.clientHeight - history.scrollTop;
      if (history.scrollTop > 0) return { top: history.scrollTop, remaining };
    }
    return { top: history.scrollTop, remaining: 0 };
  });
  assert.ok(
    progress.top > 0 && progress.remaining > 100,
    "必须在真实 smooth 动画尚未结束时切换",
  );
}
const remaining = (page) =>
  page
    .locator(".history")
    .evaluate(
      (history) =>
        history.scrollHeight - history.clientHeight - history.scrollTop,
    );

for (const client of ["Web/PWA", "Desktop"]) {
  test(`${client}：行内代码和顶栏分割线在后台切换主题后保持最新颜色`,
    { skip: !chrome, timeout: 60000 }, async (t) => {
      const page = await start(t, client);
      await page.evaluate(() => {
        window.retainedInline = document.querySelector(".cp-rich .markdown :not(pre) > code");
        window.retainedHeader = document.querySelector(".workspace > header");
        getSelection().selectAllChildren(window.retainedInline);
        window.retainedInlineSelection = getSelection().toString();
      });
      const cover = await page.context().newPage();
      try {
        for (const theme of ["light", "dark"]) for (const style of ["mist", "forest", "graphite"]) {
          await cover.bringToFront();
          await page.evaluate(async ({ client, theme, style }) => {
            window.spoolChatPresentation.setUI({ theme, language: "en" });
            if (client === "Desktop") {
              window.testNativePreferences = { ...window.testNativePreferences,
                palette: { ...window.testNativePreferences.palette, theme_style: style } };
              window.testNativeListeners["spool:appearance-preferences-changed"]({
                preferences: window.testNativePreferences, sequence: ++window.testNativeSequence,
              });
            } else await window.spoolChatPresentation.appearance.update("palette", { theme_style: style });
          }, { client, theme, style });
          await page.bringToFront(); await frames(page);
          const colors = await page.evaluate(() => {
            const inline = document.querySelector(".cp-rich .markdown :not(pre) > code"), header = document.querySelector(".workspace > header");
            const probe = document.createElement("span");
            probe.style.cssText = "background:var(--soft);color:var(--text);border-bottom:1px solid var(--line)";
            inline.parentElement.append(probe);
            const actual = getComputedStyle(inline), expected = getComputedStyle(probe);
            const result = { background: actual.backgroundColor, expectedBackground: expected.backgroundColor,
              text: actual.color, expectedText: expected.color, line: getComputedStyle(header).borderBottomColor,
              expectedLine: expected.borderBottomColor, same: inline === window.retainedInline && header === window.retainedHeader,
              selection: getSelection().toString() === window.retainedInlineSelection };
            probe.remove(); return result;
          });
          assert.equal(colors.background, colors.expectedBackground, `${client}/${theme}/${style}`);
          assert.equal(colors.text, colors.expectedText); assert.equal(colors.line, colors.expectedLine);
          assert.equal(colors.same, true); assert.equal(colors.selection, true);
        }
      } finally { await cover.close(); }
    });

  test(
    `${client}：先发起 Latest，再启用应用减少动效，立即终止动画并贴底`,
    { skip: !chrome, timeout: 60000 },
    async (t) => {
      const page = await start(t, client);
      await beginLatest(page);
      await accessibility(page, client, { motion: "reduce" });
      assert.ok(
        (await remaining(page)) < 1,
        "偏好发布完成时已落到终态，而非等待动画结束",
      );
      await frames(page);
      assert.ok((await remaining(page)) < 1);
    },
  );

  test(
    `${client}：进行中的 Latest 响应系统减少动效，不需要消息或布局更新`,
    { skip: !chrome, timeout: 60000 },
    async (t) => {
      const page = await start(t, client);
      await beginLatest(page);
      await page.emulateMedia({ reducedMotion: "reduce" });
      await page.waitForFunction(
        () => document.documentElement.dataset.appearanceMotion === "reduce",
      );
      assert.ok((await remaining(page)) < 1);
    },
  );

  test(
    `${client}：用户中断 Latest 后，动效变化保留他们的阅读位置`,
    { skip: !chrome, timeout: 60000 },
    async (t) => {
      const page = await start(t, client);
      await beginLatest(page);
      await page.locator(".history").evaluate((history) => {
        history.dispatchEvent(
          new WheelEvent("wheel", { bubbles: true, deltaY: -120 }),
        );
        history.scrollTo({ top: 240, behavior: "instant" });
      });
      // 先让浏览器提交用户中断后的阅读位置，再验证策略事件不会覆盖它。
      await frames(page);
      const position = await page
        .locator(".history")
        .evaluate((history) => history.scrollTop);
      await accessibility(page, client, { motion: "reduce" });
      await frames(page);
      assert.equal(
        await page.locator(".history").evaluate((history) => history.scrollTop),
        position,
      );
      assert.ok((await remaining(page)) > 100);
    },
  );

  test(
    `${client}：应用及系统增强对比度覆盖普通摘要，但保留危险权限状态色`,
    { skip: !chrome, timeout: 60000 },
    async (t) => {
      const page = await start(t, client);
      const colors = () =>
        page.evaluate(() => {
          const color = (selector) =>
            getComputedStyle(document.querySelector(selector)).color;
          return {
            text: color(".assistant-text .markdown p"),
            model: color(".picker-summary"),
            permission: color(".permission-summary"),
          };
        });
      for (const theme of ["light", "dark"]) {
        await page.evaluate(
          (theme) =>
            window.spoolChatPresentation.setUI({ language: "en", theme }),
          theme,
        );
        await accessibility(page, client, { contrast: "system" });
        await page.emulateMedia({
          contrast: "no-preference",
          forcedColors: "none",
        });
        await frames(page);
        const normal = await colors();
        assert.notEqual(normal.model, normal.text);
        assert.notEqual(normal.permission, normal.text);
        for (const source of ["app", "system"]) {
          await accessibility(page, client, {
            contrast: source === "app" ? "more" : "system",
          });
          await page.emulateMedia({
            contrast: source === "system" ? "more" : "no-preference",
          });
          await frames(page);
          const enhanced = await colors();
          assert.equal(enhanced.model, enhanced.text);
          assert.equal(enhanced.permission, enhanced.text);
          await page
            .locator(".permission-summary")
            .evaluate((button) => button.classList.add("danger"));
          const danger = (await colors()).permission;
          assert.notEqual(danger, enhanced.text);
          await page.locator(".permission-summary").evaluate((button) => {
            button.disabled = true;
          });
          assert.equal((await colors()).permission, danger);
          await page.locator(".permission-summary").evaluate((button) => {
            button.disabled = false;
            button.classList.remove("danger");
          });
        }
      }
    },
  );
}
