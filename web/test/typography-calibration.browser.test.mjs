import assert from "node:assert/strict";
import test from "node:test";
import { mkdir, writeFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";

const chrome = process.env.CHROME_BIN;
const artifacts = fileURLToPath(
  new URL("../../build/artifacts/appearance-p4/calibration/", import.meta.url),
);
const frames = (page) =>
  page.evaluate(
    () =>
      new Promise((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(resolve)),
      ),
  );

test(
  "P4：经典基线的 IUI 状态颜色不继承文档自定义色板",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    requireRunTemp();
    const server = await createTestViteServer(t, {
      configFile: fileURLToPath(
        new URL("../typography-preview.config.mjs", import.meta.url),
      ),
      server: { port: 0, strictPort: false, watch: null, hmr: false },
    });
    await server.listen();
    const browser = await chromium.launch({
      executablePath: chrome,
      headless: true,
    });
    t.after(() => browser.close());
    const page = await browser.newPage({
      viewport: { width: 1280, height: 1000 },
    });
    const errors = [];
    page.on("pageerror", (error) => errors.push(error.message));
    await page.goto(
      `${server.resolvedUrls.local[0]}dev/typography?configuration=baseline&theme=light`,
    );
    await page
      .locator('.markdown-code-block[data-content-kind="intelligent-ui"]')
      .scrollIntoViewIfNeeded();
    const badge = page.locator("#typography-scenes .iui-badge").first();
    await badge.waitFor();
    const colors = () =>
      badge.evaluate((node) => ({
        color: getComputedStyle(node).color,
        background: getComputedStyle(node).backgroundColor,
      }));
    const before = await colors();
    await page.evaluate(async () => {
      const { appearancePreferences } = await import("/src/appearance.ts");
      await appearancePreferences().update("palette", {
        theme_style: "custom",
        custom_colors: {
          base: "spool",
          light: { background: "#000000", accent: "#FFFFFF" },
        },
      });
    });
    await frames(page);
    assert.equal(
      await page.evaluate(() =>
        getComputedStyle(document.documentElement)
          .getPropertyValue("--surface")
          .trim(),
      ),
      "#000000",
    );
    assert.deepEqual(await colors(), before);
    assert.deepEqual(errors, []);
  },
);

// 只评估合成生产场景的可恢复布局，不把颜色审计、设备缩放或视觉定稿混入通过条件。
test(
  "P4：三语言、双主题、三宽度与三档字号在紧凑/宽松阅读组合下可用",
  { skip: !chrome, timeout: 180000 },
  async (t) => {
    requireRunTemp();
    const server = await createTestViteServer(t, {
      configFile: fileURLToPath(
        new URL("../typography-preview.config.mjs", import.meta.url),
      ),
      server: { port: 0, strictPort: false, watch: null, hmr: false },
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
      window.calibrationOriginalStorage = localStorage;
    });
    const page = await context.newPage(),
      errors = [],
      reports = [];
    page.on("pageerror", (error) => errors.push(error.message));
    await mkdir(artifacts, { recursive: true });
    await page.goto(
      `${server.resolvedUrls.local[0]}dev/typography?configuration=candidate`,
    );
    const editor = page.getByRole("textbox", {
      name: "合成多行草稿",
      exact: true,
    });
    const draft =
      "未提交中文・日本語・English\n原始选区与输入节点保留\nLongUnbrokenComponentName.tsx";
    await editor.fill(draft);
    await editor.evaluate((input) => {
      window.calibrationEditor = input;
      input.setSelectionRange(2, 8);
    });
    const baseline = await page
      .locator('[data-typography="assistant"] > .markdown > p')
      .first()
      .evaluate((element) => ({
        fontSize: getComputedStyle(element).fontSize,
        lineHeight: getComputedStyle(element).lineHeight,
      }));
    await page.evaluate(async () => {
      const { appearancePreferences } = await import("/src/appearance.ts");
      const store = appearancePreferences();
      await store.update("layout", { density: "compact" });
      await store.update("reading", {
        reading_spacing: "relaxed",
        reading_width: "narrow",
      });
    });
    try {
      for (const locale of ["zh-CN", "en", "ja"]) {
        await page.getByLabel("语言", { exact: true }).selectOption(locale);
        for (const theme of ["light", "dark"]) {
          await page.getByLabel("主题", { exact: true }).selectOption(theme);
          for (const width of [320, 768, 1280]) {
            await page.setViewportSize({ width, height: 1000 });
            for (const [mode, size] of [
              ["small", 14],
              ["normal", 15],
              ["large", 18],
            ]) {
              await page
                .getByLabel("实验字号", { exact: true })
                .selectOption(mode);
              await frames(page);
              const result = await page.evaluate(() => {
                const scene = document.getElementById("typography-scenes");
                const assistant = scene.querySelector(
                  '[data-typography="assistant"]',
                );
                const paragraph = assistant.querySelector(".markdown > p"),
                  textStyle = getComputedStyle(paragraph);
                const input = scene.querySelector(
                    'textarea[aria-label="合成多行草稿"]',
                  ),
                  inputStyle = getComputedStyle(input);
                const box = (element) => {
                  const value = element.getBoundingClientRect();
                  return {
                    x: value.x,
                    right: value.right,
                    width: value.width,
                    height: value.height,
                  };
                };
                const headings = [
                  ...assistant.querySelectorAll("h1,h2,h3,h4,h5,h6"),
                ].map((element) => ({
                  level: element.tagName,
                  ...box(element),
                  fontSize: parseFloat(getComputedStyle(element).fontSize),
                  lineHeight: parseFloat(getComputedStyle(element).lineHeight),
                }));
                const wide = [
                  ...assistant.querySelectorAll(
                    ".markdown-code-block,.markdown-table",
                  ),
                ].map((element) => ({
                  ...box(element),
                  scrollWidth: element.scrollWidth,
                  overflowX: getComputedStyle(element).overflowX,
                }));
                const navigation = scene.querySelector(".nav-chat-open"),
                  title = navigation.querySelector(".nav-chat-title");
                return {
                  pageOverflow:
                    document.documentElement.scrollWidth -
                    document.documentElement.clientWidth,
                  fontSize: parseFloat(textStyle.fontSize),
                  lineHeight: parseFloat(textStyle.lineHeight),
                  paragraph: box(paragraph),
                  assistant: box(assistant),
                  headings,
                  wide,
                  input: {
                    ...box(input),
                    fontSize: parseFloat(inputStyle.fontSize),
                    overflowY: inputStyle.overflowY,
                    scrollHeight: input.scrollHeight,
                    clientHeight: input.clientHeight,
                    same: input === window.calibrationEditor,
                    value: input.value,
                    selection: [input.selectionStart, input.selectionEnd],
                  },
                  navigation: {
                    ...box(navigation),
                    titleWidth: title.getBoundingClientRect().width,
                    accessibleName:
                      navigation.getAttribute("aria-label") ||
                      navigation.getAttribute("title"),
                  },
                  storage: window.calibrationOriginalStorage.length,
                };
              });
              const label = `${locale}/${theme}/${width}/${mode}`;
              reports.push({ locale, theme, width, mode, ...result });
              assert.ok(
                result.pageOverflow <= 1,
                `${label} 不把宽代码/表格溢出传给页面：${result.pageOverflow}`,
              );
              assert.equal(result.fontSize, size, label);
              assert.ok(
                Math.abs(result.lineHeight - size * 1.9) < 0.1,
                `${label} 宽松行距`,
              );
              assert.ok(
                result.paragraph.width <=
                  Math.min(result.assistant.width, size * 40) + 1,
                `${label} 阅读宽度受可用区域限制`,
              );
              assert.ok(result.wide.length >= 2, `${label} 采到真实代码和表格`);
              for (const wide of result.wide) {
                assert.ok(
                  wide.right <= result.assistant.right + 1,
                  `${label} 宽内容不越过容器`,
                );
                if (width === 1280)
                  assert.ok(
                    wide.width > result.paragraph.width + 1,
                    `${label} 代码/表格不被阅读栏宽收窄`,
                  );
              }
              assert.equal(result.input.same, true, label);
              assert.equal(result.input.value, draft, label);
              assert.deepEqual(result.input.selection, [2, 8], label);
              assert.equal(
                result.input.fontSize,
                width <= 720 ? Math.max(16, size) : size,
                `${label} 窄屏输入下限`,
              );
              if (result.input.scrollHeight > result.input.clientHeight + 1)
                assert.ok(
                  ["auto", "scroll"].includes(result.input.overflowY),
                  `${label} 多行草稿可滚动而非裁切`,
                );
              assert.ok(
                result.input.width > 0 &&
                  result.input.height > 0 &&
                  result.input.right <= width + 1,
                `${label} 输入在视口内`,
              );
              assert.equal(result.headings.length, 6, label);
              for (const heading of result.headings)
                assert.ok(
                  heading.height >= heading.fontSize &&
                    heading.lineHeight >= heading.fontSize &&
                    heading.right <= result.assistant.right + 1,
                  `${label}/${heading.level} 完整行框`,
                );
              assert.ok(
                result.navigation.width > 0 &&
                  result.navigation.titleWidth > 0 &&
                  result.navigation.accessibleName,
                `${label} 长名称保留可访问原文`,
              );
              assert.equal(result.storage, 0, label);
            }
            if (locale === "zh-CN" && theme === "dark") {
              await editor.scrollIntoViewIfNeeded();
              await page.screenshot({
                path: `${artifacts}/reading-input-${width}.png`,
              });
            }
          }
        }
      }
      assert.equal(reports.length, 54);
      assert.deepEqual(errors, []);
    } catch (error) {
      await page.screenshot({ path: `${artifacts}/failure.png` });
      throw error;
    } finally {
      await writeFile(
        `${artifacts}/layout-matrix.json`,
        JSON.stringify(
          {
            scope:
              "合成生产聊天/标题/输入/导航布局；不是设备缩放、完整组件或视觉定稿。",
            baseline,
            reports,
            errors,
          },
          null,
          2,
        ) + "\n",
      );
    }
  },
);
