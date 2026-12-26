import assert from "node:assert/strict";
import test from "node:test";
import { mkdir, writeFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { MarkdownMessage } from "../.test-build/markdown-message.js";
import { createTestViteServer } from "./vite-fixture.mjs";
import { readDesktopPreload } from "./desktop-preload-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { defaultAppearance } from "../.test-build/appearance-preferences.js";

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
        fontFamily: value.fontFamily,
        letterSpacing: value.letterSpacing,
        tag: element.tagName,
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
      headings: Array.from({ length: 6 }, (_, index) =>
        style(`.cp-rich h${index + 1}`),
      ),
      userHeadings: Array.from({ length: 6 }, (_, index) =>
        style(`.cp-rich-user h${index + 1}`),
      ),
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
            const headingSizes =
              mode === "small"
                ? [20, 16, 14, 14, 14, 14]
                : mode === "normal"
                  ? [22, 18, 15, 15, 15, 15]
                  : [25, 21, 18, 18, 18, 18];
            for (const headings of [report.headings, report.userHeadings])
              headings.forEach((heading, index) => {
                assert.equal(
                  heading.tag,
                  `H${index + 1}`,
                  "保留真实六级标题语义",
                );
                assert.equal(heading.fontSize, `${headingSizes[index]}px`);
                assert.equal(heading.fontWeight, "600");
                assert.ok(
                  ["0px", "normal"].includes(heading.letterSpacing),
                  "浏览器 normal 与零字距等价",
                );
                assert.ok(
                  Math.abs(
                    parseFloat(heading.lineHeight) -
                      headingSizes[index] * (index === 0 ? 1.25 : 1.4),
                  ) < 0.001,
                );
              });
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
    // 展开是异步 React 更新；先完成其布局，再捕获字号更新前的阅读位置。
    await page.waitForFunction(
      () =>
        document.querySelector(".user-bubble-content")?.dataset.expanded ===
        "true",
    );
    await frames(page);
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
    assert.ok(
      Math.abs(restored.offset - anchor.offset) < 2,
      `阅读锚点偏移：${JSON.stringify({ anchor, restored })}`,
    );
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
  "聊天引用末块：段落、六级标题和嵌套引用不增加尾间距，保留内部段落间距",
  { skip: !chrome, timeout: 60000 },
  async (t) => {
    const { context, url } = await start(t),
      page = await context.newPage(),
      errors = [];
    page.on("pageerror", (error) => errors.push(error.message));
    await page.goto(url);
    await page.waitForFunction(() => window.spoolChatPresentation);
    const markdown = [
      "普通首段\n\n普通第二段",
      "> 引用首段\n>\n> 引用末段",
      ...Array.from(
        { length: 6 },
        (_, index) =>
          `> 引用首段\n>\n> ${"#".repeat(index + 1)} 引用末标题 ${index + 1}`,
      ),
      "> 外层首段\n>\n> > 嵌套首段\n> >\n> > 嵌套末段",
      "# 普通标题\n\n普通收尾段落",
    ].join("\n\n");
    const markup = renderToStaticMarkup(
      createElement(
        "section",
        { className: "quote-spacing-fixture" },
        createElement(
          "div",
          { className: "assistant-text" },
          createElement(MarkdownMessage, null, markdown),
        ),
        createElement(
          "div",
          { className: "user-bubble" },
          createElement(
            "div",
            { className: "user-bubble-content", "data-expanded": "true" },
            createElement(MarkdownMessage, null, markdown),
          ),
        ),
      ),
    );
    await page.locator(".history-inner").evaluate((history, markup) => {
      history.insertAdjacentHTML("beforeend", markup);
    }, markup);
    for (const mode of ["small", "normal", "large"])
      for (const spacing of ["compact", "normal", "relaxed"]) {
        await page.evaluate(
          async ({ mode, spacing }) => {
            await window.spoolChatPresentation.typography.update(mode);
            await window.spoolChatPresentation.appearance.update("reading", {
              reading_spacing: spacing,
            });
          },
          { mode, spacing },
        );
        await frames(page);
        const reports = await page.evaluate(() =>
          [
            ...document.querySelectorAll(".quote-spacing-fixture .markdown"),
          ].map((markdown) => ({
            quotes: [...markdown.querySelectorAll("blockquote")].map(
              (quote) => {
                const last = quote.lastElementChild,
                  style = getComputedStyle(quote);
                return {
                  tag: last.tagName,
                  margin: getComputedStyle(last).marginBottom,
                  gap:
                    quote.getBoundingClientRect().bottom -
                    last.getBoundingClientRect().bottom,
                  padding:
                    parseFloat(style.paddingBottom) +
                    parseFloat(style.borderBottomWidth),
                  internalMargin: getComputedStyle(quote.firstElementChild)
                    .marginBottom,
                };
              },
            ),
            paragraphMargin: getComputedStyle(markdown.querySelector("p"))
              .marginBottom,
            headingMargin: getComputedStyle(
              markdown.querySelector(":scope > h1"),
            ).marginBottom,
          })),
        );
        assert.equal(reports.length, 2, "助手与用户使用真实 Markdown 组件");
        for (const report of reports) {
          assert.equal(report.quotes.length, 9);
          assert.deepEqual(
            [...new Set(report.quotes.map((quote) => quote.tag))].sort(),
            ["BLOCKQUOTE", "H1", "H2", "H3", "H4", "H5", "H6", "P"],
          );
          for (const quote of report.quotes) {
            assert.equal(
              quote.margin,
              "0px",
              `${mode}/${spacing}/${quote.tag}`,
            );
            assert.ok(
              Math.abs(quote.gap - quote.padding) < 1,
              "引用底边与末块之间只有原有 padding/border，没有多余空白",
            );
            assert.ok(
              parseFloat(quote.internalMargin) > 0,
              "保留引用内部段落间距",
            );
          }
          assert.ok(parseFloat(report.paragraphMargin) > 0, "保留普通段落间距");
          assert.ok(parseFloat(report.headingMargin) > 0, "保留普通标题间距");
        }
      }
    assert.deepEqual(errors, []);
  },
);

test(
  "P3 第二批：正式富文本阅读选项作用于段落/列表/引用，宽内容与界面不被收窄或换字体",
  { skip: !chrome, timeout: 180000 },
  async (t) => {
    const { context, url } = await start(t),
      page = await context.newPage(),
      errors = [];
    page.on("pageerror", (error) => errors.push(error.message));
    await page.goto(url);
    await page.waitForFunction(() => window.spoolChatPresentation);
    for (const [mode, body] of [
      ["small", 14],
      ["normal", 15],
      ["large", 18],
    ]) {
      await page.evaluate(
        (mode) => window.spoolChatPresentation.typography.update(mode),
        mode,
      );
      for (const font of ["system", "serif"])
        for (const [spacing, lineHeight] of [
          ["compact", 1.5],
          ["normal", 1.75],
          ["relaxed", 1.9],
        ])
          for (const [width, em] of [
            ["narrow", 40],
            ["normal", 48],
            ["wide", 56],
          ]) {
            await page.evaluate(
              (patch) =>
                window.spoolChatPresentation.appearance.update(
                  "reading",
                  patch,
                ),
              {
                reading_font: font,
                reading_spacing: spacing,
                reading_width: width,
              },
            );
            await frames(page);
            const result = await page.evaluate(() => {
              const markdown = document.querySelector(".cp-rich > .markdown");
              const measure = (el) => {
                const s = getComputedStyle(el);
                return {
                  font: s.fontFamily,
                  size: parseFloat(s.fontSize),
                  line: parseFloat(s.lineHeight),
                  width: el.getBoundingClientRect().width,
                  maxWidth: s.maxWidth,
                };
              };
              return {
                available: markdown.getBoundingClientRect().width,
                reading: [...markdown.querySelectorAll("p, ul, ol, blockquote")]
                  .filter(
                    (el) =>
                      !el.closest(".markdown-code-block, .markdown-table"),
                  )
                  .map((el) => ({
                    ...measure(el),
                    wide: !!el.querySelector(
                      ".markdown-code-block, .markdown-table",
                    ),
                  })),
                heading: measure(markdown.querySelector("h1")),
                code: measure(markdown.querySelector("pre code")),
                tables: [...markdown.querySelectorAll("table")].map(measure),
                wide: [
                  ...markdown.querySelectorAll(
                    ".markdown-code-block, .markdown-table",
                  ),
                ].map(measure),
                input: measure(document.querySelector(".composer textarea")),
                ui: measure(document.querySelector(".permission-summary")),
                clipped: measure(
                  document.querySelector(".user-bubble-content"),
                ),
                overflow: document.documentElement.scrollWidth > innerWidth + 1,
              };
            });
            for (const reading of result.reading) {
              assert.equal(reading.size, body);
              assert.ok(Math.abs(reading.line - body * lineHeight) < 0.001);
              assert.equal(reading.font.includes("ui-serif"), font === "serif");
              if (reading.wide)
                assert.equal(reading.maxWidth, "none", "含宽内容的祖先不收窄");
              else
                assert.ok(
                  reading.width <= Math.min(result.available, body * em) + 1,
                );
            }
            const paragraph = result.reading[0];
            assert.ok(
              Math.abs(
                paragraph.width - Math.min(result.available, body * em),
              ) < 1,
            );
            if (width === "narrow")
              for (const wide of result.wide)
                assert.ok(
                  wide.width > body * em,
                  "代码/表格包括嵌套引用保持宽容器",
                );
            assert.equal(result.heading.font.includes("ui-serif"), false);
            assert.equal(
              result.code.size,
              mode === "small" ? 12 : mode === "normal" ? 13 : 15,
              "第四批代码已迁移共享角色，不随阅读行距改变",
            );
            assert.match(result.code.font, /monospace/);
            assert.ok(
              Math.abs(result.code.line - result.code.size * 1.65) < 0.001,
            );
            for (const table of result.tables) {
              assert.equal(
                table.font.includes("ui-serif"),
                false,
                "嵌套引用中的表格也保留界面字体",
              );
              assert.ok(
                Math.abs(table.line - table.size * 1.75) < 0.001,
                "表格不继承阅读行距",
              );
            }
            for (const wide of result.wide) {
              assert.equal(wide.font.includes("ui-serif"), false);
              assert.ok(Math.abs(wide.line - body * 1.75) < 0.001);
            }
            assert.equal(result.input.font.includes("ui-serif"), false);
            assert.equal(result.ui.font.includes("ui-serif"), false);
            assert.ok(
              Math.abs(result.clipped.line - body * lineHeight) < 0.001,
            );
            assert.equal(result.overflow, false);
          }
    }
    await page.evaluate(async () => {
      await window.spoolChatPresentation.typography.update("normal");
      await window.spoolChatPresentation.appearance.update("reading", {
        reading_font: "serif",
        reading_spacing: "normal",
        reading_width: "narrow",
      });
    });
    await page.locator(".cp-rich h1").scrollIntoViewIfNeeded();
    await frames(page);
    const artifacts = fileURLToPath(
      new URL("../../build/artifacts/typography-p3/", import.meta.url),
    );
    await mkdir(artifacts, { recursive: true });
    await page.screenshot({ path: `${artifacts}/reading.png` });
    await page.setViewportSize({ width: 320, height: 1000 });
    await frames(page);
    assert.equal((await measure(page)).overflow, false);
    assert.deepEqual(errors, []);
  },
);

test(
  "P3 第二批：阅读更新沿用原消息和输入、保留段落锚点与贴底，宽度仅推进布局版本",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    const { context, url } = await start(t),
      page = await context.newPage();
    await page.goto(url);
    await page.waitForFunction(() => window.spoolChatPresentation);
    await frames(page);
    const input = page.getByRole("textbox", { name: "P3 合成草稿" });
    await input.fill("未提交的阅读切换草稿\n中文・日本語・English");
    await input.evaluate((el) => {
      window.originalReadingInput = el;
      el.focus();
      el.setSelectionRange(3, 8);
    });
    await page
      .locator(".user-message-toggle")
      .first()
      .evaluate((el) => el.click());
    await page.waitForFunction(
      () =>
        document.querySelector(".user-bubble-content")?.dataset.expanded ===
        "true",
    );
    await frames(page);
    const before = await page.evaluate(async () => {
      const { captureTypographyAnchor, typographyRevision, layoutRevision } =
        await import("/src/typography-layout.ts");
      const history = document.querySelector(".history");
      history.scrollTop =
        document.querySelector('[data-anchor-id="turn-4"]').offsetTop -
        history.offsetTop +
        80;
      window.originalReadingMessage = document.querySelector(
        ".cp-rich > .markdown",
      );
      window.originalReadingCode = document.querySelector(
        ".cp-rich .markdown-code-block",
      );
      return {
        anchor: captureTypographyAnchor(history),
        typography: typographyRevision(),
        layout: layoutRevision(),
      };
    });
    await page.evaluate(() =>
      window.spoolChatPresentation.appearance.update("reading", {
        reading_width: "narrow",
      }),
    );
    await frames(page);
    const width = await page.evaluate(async () => {
      const { typographyRevision, layoutRevision } =
        await import("/src/typography-layout.ts");
      return { typography: typographyRevision(), layout: layoutRevision() };
    });
    assert.equal(width.typography, before.typography);
    assert.ok(width.layout > before.layout);
    await page.evaluate(() =>
      window.spoolChatPresentation.appearance.update("reading", {
        reading_font: "serif",
        reading_spacing: "relaxed",
      }),
    );
    await frames(page);
    const after = await page.evaluate(async () => {
      const { captureTypographyAnchor, typographyRevision, layoutRevision } =
        await import("/src/typography-layout.ts");
      const input = document.querySelector(".composer textarea");
      return {
        anchor: captureTypographyAnchor(document.querySelector(".history")),
        typography: typographyRevision(),
        layout: layoutRevision(),
        sameMessage:
          window.originalReadingMessage ===
          document.querySelector(".cp-rich > .markdown"),
        sameCode:
          window.originalReadingCode ===
          document.querySelector(".cp-rich .markdown-code-block"),
        sameInput: window.originalReadingInput === input,
        active: document.activeElement === input,
        value: input.value,
        selection: [input.selectionStart, input.selectionEnd],
        expanded: document.querySelector(".user-bubble-content").dataset
          .expanded,
      };
    });
    assert.ok(after.typography > width.typography);
    assert.equal(after.layout, width.layout);
    assert.equal(after.anchor.id, before.anchor.id);
    assert.equal(after.anchor.block, before.anchor.block);
    assert.ok(
      Math.abs(after.anchor.offset - before.anchor.offset) < 2,
      `阅读锚点偏移：${JSON.stringify({ before: before.anchor, after: after.anchor })}`,
    );
    assert.equal(after.sameMessage, true);
    assert.equal(after.sameCode, true);
    assert.equal(after.sameInput, true);
    assert.equal(after.active, true);
    assert.deepEqual(after.selection, [3, 8]);
    assert.match(after.value, /未提交/);
    assert.equal(after.expanded, "true");
    await page.evaluate(() => {
      const history = document.querySelector(".history");
      history.scrollTop = history.scrollHeight;
    });
    await frames(page);
    await page.evaluate(() =>
      window.spoolChatPresentation.appearance.reset("reading"),
    );
    await frames(page);
    assert.ok(
      await page
        .locator(".history")
        .evaluate((el) => el.scrollHeight - el.clientHeight - el.scrollTop < 2),
    );
  },
);

test(
  "P3：Desktop 首次使用宿主字号与阅读初值，拒绝迟到快照并兼容 normal 同值",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    const { context, url } = await start(t),
      page = await context.newPage();
    await page.addInitScript({
      content: `window.chatNativeDefaults = ${JSON.stringify(defaultAppearance)}; window.chatNativeEvents = new Map(); window.mygo = { platform: "linux", on: (name, listener) => window.chatNativeEvents.set(name, listener) }; ${await readDesktopPreload()}`,
    });
    await page.goto(url);
    await frames(page);
    assert.equal(await page.locator(".composer").count(), 0);
    await page.evaluate(() => {
      window.chatNativeEvents.get("spool:appearance-preferences-changed")({
        preferences: {
          ...window.chatNativeDefaults,
          reading: {
            reading_font: "serif",
            reading_spacing: "relaxed",
            reading_width: "narrow",
          },
        },
        sequence: 7,
      });
      window.chatNativeEvents.get("spool:typography-changed")({
        text_size: "large",
        sequence: 4,
      });
    });
    await page.waitForFunction(() => window.spoolChatPresentation);
    await frames(page);
    const initial = await measure(page);
    assert.equal(initial.input.fontSize, "18px");
    assert.ok(
      initial.assistant.fontFamily.includes("ui-serif"),
      "初次挂载直接使用宿主阅读字体",
    );
    assert.ok(
      Math.abs(parseFloat(initial.assistant.lineHeight) - 18 * 1.9) < 0.001,
    );
    assert.equal(initial.assistant.width, 18 * 40);
    assert.equal(initial.headings[0].fontFamily.includes("ui-serif"), false);
    await page.evaluate(() =>
      window.chatNativeEvents.get("spool:appearance-preferences-changed")({
        preferences: window.chatNativeDefaults,
        sequence: 6,
      }),
    );
    assert.ok(
      (await measure(page)).assistant.fontFamily.includes("ui-serif"),
      "拒绝迟到阅读快照",
    );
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
