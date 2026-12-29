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
import { defaultAppearance } from "../.test-build/appearance-preferences.js";
import { contrastRatio } from "../src/palette-color.ts";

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
// Only the read-only module server is shared; every test owns its browser state.
const server = chrome ? await createTestViteServer(test, {
  configFile: fileURLToPath(
    new URL("../typography-preview.config.mjs", import.meta.url),
  ),
  server: { port: 0, strictPort: false, watch: null, hmr: false },
}) : null;
if (server) await server.listen();

async function start(t) {
  const browser = await chromium.launch({
    executablePath: chrome,
    headless: true,
  });
  t.after(() => browser.close());
  const context = await browser.newContext({
    locale: "en-US",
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
      assistantColumn: style(".assistant-text > .markdown"),
      user: style(".user-bubble"),
      input: style(".composer textarea"),
      ui: style(".nav-chat-title"),
      meta: style(".message-footer time"),
      label: style(".permission-summary"),
      model: style(".picker-summary"),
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
  "弹窗外框：模型与权限恢复相同柔和细边框，原阴影、圆角和键盘焦点保留",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    const { context, url } = await start(t);
    const page = await context.newPage(), errors = [];
    page.on("pageerror", error => errors.push(error.message));
    await page.goto(url);
    await page.waitForFunction(() => !!window.spoolChatPresentation);
    const input = page.locator(".composer textarea");
    await input.fill("未提交的合成草稿");
    const artifacts = fileURLToPath(new URL("../../build/artifacts/popup-border-style/", import.meta.url));
    await mkdir(artifacts, { recursive: true });
    const themes = [
      ["spool", "rgb(218, 221, 211)", "rgb(65, 66, 61)"],
      ["paper", "rgb(214, 200, 178)", "rgb(81, 69, 53)"],
      ["mist", "rgb(200, 214, 224)", "rgb(58, 80, 97)"],
      ["forest", "rgb(200, 216, 190)", "rgb(64, 86, 58)"],
      ["graphite", "rgb(209, 209, 209)", "rgb(69, 69, 69)"],
    ];
    for (const [kind, trigger, selector, radius] of [
      ["model", ".picker-summary", ".model-popover", "17px"],
      ["permission", ".permission-summary", ".permission-popover", "13px"],
    ]) {
      await page.locator(trigger).click();
      const popup = page.locator(selector);
      await popup.waitFor();
      await popup.evaluate(node => { window.borderPopup = node; });
      const bounds = await popup.boundingBox();
      for (const [mode, index] of [["light", 1], ["dark", 2]]) {
        await page.evaluate(theme => window.spoolChatPresentation.setUI(previous => ({ ...previous, theme })), mode);
        for (const entry of themes) {
          await page.evaluate(style => window.spoolChatPresentation.appearance.update("palette", { theme_style: style }), entry[0]);
          await frames(page);
          const result = await popup.evaluate(node => {
            const computed = getComputedStyle(node);
            const shadow = document.createElement("span");
            shadow.style.boxShadow = "0 12px 40px var(--shadow)"; node.append(shadow);
            const expectedShadow = getComputedStyle(shadow).boxShadow; shadow.remove();
            return {
              same: node === window.borderPopup,
              color: ["Top", "Right", "Bottom", "Left"].map(side => computed[`border${side}Color`]),
              width: ["Top", "Right", "Bottom", "Left"].map(side => computed[`border${side}Width`]),
              style: computed.borderTopStyle, radius: computed.borderRadius,
              shadow: computed.boxShadow, expectedShadow,
              composer: getComputedStyle(document.querySelector(".composer")).borderTopColor,
              code: getComputedStyle(document.querySelector(".markdown-code-block")).borderTopColor,
            };
          });
          assert.equal(result.same, true);
          assert.deepEqual(result.color, Array(4).fill(entry[index]), `${kind}/${mode}/${entry[0]}`);
          assert.deepEqual(result.width, Array(4).fill("1px"));
          assert.equal(result.style, "solid");
          assert.equal(result.radius, radius);
          assert.equal(result.shadow, result.expectedShadow, "保留原来的 12px/40px 主题阴影");
          assert.equal(result.composer, entry[index], "输入框采用同一普通边框");
          assert.equal(result.code, entry[index], "代码块外框采用同一普通边框");
          const current = await popup.boundingBox();
          assert.equal(current.width, bounds.width);
          assert.equal(current.height, bounds.height);
          assert.equal(await input.inputValue(), "未提交的合成草稿");
          if (entry[0] === "spool") await popup.screenshot({ path: `${artifacts}${kind}-${mode}.png` });
        }
      }
      const focus = popup.locator("button:not(:disabled)").first();
      // 用真实键盘输入进入 focus-visible；鼠标打开后仅调用 focus() 不应强制显示键盘外圈。
      await page.keyboard.press("Tab");
      await focus.focus();
      assert.equal(await focus.evaluate(node => document.activeElement === node && node.matches(":focus-visible") && getComputedStyle(node).outlineStyle === "none"), true, "默认关闭键盘外圈，但保留真实焦点");
      await page.evaluate(() => window.spoolChatPresentation.appearance.update("accessibility", { contrast: "more" }));
      await frames(page);
      assert.equal(await focus.evaluate(node => document.activeElement === node && getComputedStyle(node).outlineStyle === "solid"), true, "开启增强对比度后立即显示键盘外圈");
      assert.equal(await popup.evaluate(node => {
        const probe = document.createElement("span"); probe.style.color = "var(--control-border-strong)"; node.append(probe);
        const color = getComputedStyle(probe).color; probe.remove();
        return getComputedStyle(node).borderTopColor === color;
      }), true, "主动增强对比度仍增强边界");
      await page.evaluate(() => window.spoolChatPresentation.appearance.update("accessibility", { contrast: "system" }));
      await page.keyboard.press("Escape");
      await popup.waitFor({ state: "detached" });
    }
    assert.deepEqual(errors, []);
  },
);

test(
  "正式聊天角色：三语亮暗轮换宽度，覆盖每档字号与每个宽度",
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
    // 每个语言/主题/字号组合选择一个宽度；轮换后仍覆盖全部
    // 字号/宽度配对，无须把语言与几何做完整笛卡尔积。
    for (const [languageIndex, language] of ["zh-CN", "en", "ja"].entries())
      for (const [themeIndex, theme] of ["light", "dark"].entries()) {
        await page.evaluate((ui) => window.spoolChatPresentation.setUI(ui), {
          language,
          theme,
        });
        for (const [modeIndex, [mode, body, ui, meta]] of [
          ["small", 14, 13, 11],
          ["normal", 15, 14, 12],
          ["large", 18, 16, 13],
        ].entries()) {
          const width = [320, 768, 1280][
            (languageIndex + themeIndex + modeIndex) % 3
          ];
          await page.setViewportSize({ width, height: 1000 });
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
                ) < 0.5,
              );
            });
          assert.equal(report.input.fontSize, `${input}px`);
          assert.ok(
            Math.abs(parseFloat(report.input.lineHeight) - input * 1.65) <
              0.5,
          );
          assert.equal(report.ui.fontSize, `${ui}px`);
          assert.equal(report.meta.fontSize, `${meta}px`);
          for (const summary of [report.label, report.model]) {
            assert.equal(summary.fontSize, `${meta}px`);
            assert.equal(summary.fontWeight, "400");
            assert.ok(summary.height >= 32, "紧凑摘要不缩小点击目标");
          }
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
          assert.ok(report.input.height >= parseFloat(report.input.lineHeight));
          assert.ok(report.input.width <= report.composer.width);
          assert.ok(report.ui.height >= parseFloat(report.ui.lineHeight));
          reports.push({ language, theme, width, mode, ...report });
        }
      }
    assert.equal(reports.length, 18);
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
  "用户气泡首尾不叠加阅读段距，保留段间距与长消息折叠",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    const { context, url } = await start(t),
      page = await context.newPage();
    await page.goto(url);
    await page.waitForFunction(() => window.spoolChatPresentation);
    await page.evaluate(() =>
      window.spoolChatPresentation.setUserMessage("这是一条消息。"),
    );
    const row = page.locator('[data-anchor-id="turn-0"] > .user-row').first();
    const bubble = row.locator(".user-bubble");
    const edges = () =>
      bubble.evaluate((el) => {
        const content = el.querySelector(".user-bubble-content"),
          markdown = content.querySelector(".markdown"),
          first = markdown.firstElementChild.getBoundingClientRect(),
          last = markdown.lastElementChild.getBoundingClientRect(),
          box = el.getBoundingClientRect(),
          style = getComputedStyle(el);
        return {
          height: box.height,
          firstTop: first.top - box.top,
          lastBottom: box.bottom - last.bottom,
          paddingTop: parseFloat(style.paddingTop),
          paddingBottom: parseFloat(style.paddingBottom),
          listTopMargin: markdown.firstElementChild.matches("ul, ol")
            ? parseFloat(
                getComputedStyle(markdown.firstElementChild.firstElementChild)
                  .marginTop,
              )
            : 0,
          listBottomMargin: markdown.lastElementChild.matches("ul, ol")
            ? parseFloat(
                getComputedStyle(markdown.lastElementChild.lastElementChild)
                  .marginBottom,
              )
            : 0,
          firstMargin: parseFloat(
            getComputedStyle(markdown.firstElementChild).marginTop,
          ),
          lastMargin: parseFloat(
            getComputedStyle(markdown.lastElementChild).marginBottom,
          ),
          paragraphMargin: parseFloat(
            getComputedStyle(
              markdown.querySelector("p") ?? markdown.firstElementChild,
            ).marginBottom,
          ),
        };
      });
    for (const theme of ["light", "dark"]) {
      await page.evaluate(
        (theme) =>
          window.spoolChatPresentation.setUI({ theme, language: "zh-CN" }),
        theme,
      );
      for (const width of [320, 1280]) {
        await page.setViewportSize({ width, height: 1000 });
        for (const mode of ["small", "normal", "large"])
          for (const spacing of ["compact", "normal", "relaxed"]) {
            await page.evaluate(
              async ({ mode, spacing }) => {
                await window.spoolChatPresentation.typography.update(mode);
                await window.spoolChatPresentation.appearance.update(
                  "reading",
                  { reading_spacing: spacing },
                );
              },
              { mode, spacing },
            );
            await frames(page);
            const value = await edges();
            assert.equal(
              value.lastMargin,
              0,
              `${theme}/${width}/${mode}/${spacing} 末段不残留段距`,
            );
            assert.ok(
              Math.abs(value.firstTop - value.paddingTop) < 1,
              "顶部只有气泡 padding",
            );
            assert.ok(
              Math.abs(value.lastBottom - value.paddingBottom) < 1,
              "底部只有气泡 padding，不叠加段距",
            );
            assert.equal(
              await bubble.locator(".user-message-toggle").count(),
              0,
              "短消息不误判为折叠内容",
            );
          }
      }
    }
    for (const text of [
      "第一段。\n\n第二段。",
      "# 标题\n\n正文。",
      "> 引用内容。",
      "- 项目一\n- 项目二",
    ]) {
      await page.evaluate(
        (text) => window.spoolChatPresentation.setUserMessage(text),
        text,
      );
      await frames(page);
      const value = await edges();
      assert.equal(value.firstMargin, 0);
      assert.equal(value.lastMargin, 0);
      // 列表项自身的 .25em 间距保留，不把它误当成段落尾部留白。
      assert.ok(
        Math.abs(value.firstTop - value.paddingTop - value.listTopMargin) < 1,
        `${text}: ${JSON.stringify(value)}`,
      );
      assert.ok(
        Math.abs(
          value.lastBottom - value.paddingBottom - value.listBottomMargin,
        ) < 1,
        `${text}: ${JSON.stringify(value)}`,
      );
      if (text.startsWith("第一段"))
        assert.ok(value.paragraphMargin > 0, "仍保留真实段落之间的间距");
    }
    await page.evaluate(() => {
      window.spoolChatPresentation.setUserMessage("这是一条消息。");
      window.spoolChatPresentation.typography.update("normal");
      window.spoolChatPresentation.appearance.update("reading", {
        reading_spacing: "normal",
      });
    });
    await page.setViewportSize({ width: 420, height: 1000 });
    await frames(page);
    await row.scrollIntoViewIfNeeded();
    const artifacts = fileURLToPath(
      new URL("../../build/artifacts/composer-style/", import.meta.url),
    );
    await mkdir(artifacts, { recursive: true });
    await row.screenshot({ path: `${artifacts}/user-message.png` });
  },
);

test(
  "聊天输入区：无聚焦外框、柔和可读提示语与紧凑摘要，不改变展开菜单",
  { skip: !chrome, timeout: 120000 },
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
    const input = page.getByRole("textbox", { name: "P3 合成草稿" });
    await input.fill("");
    const hex = (color) =>
      "#" +
      color
        .match(/[\d.]+/g)
        .slice(0, 3)
        .map((part) => Number(part).toString(16).padStart(2, "0"))
        .join("");
    const metrics = () =>
      input.evaluate((el) => {
        const style = getComputedStyle(el),
          hint = getComputedStyle(el, "::placeholder");
        const shell = getComputedStyle(el.closest(".composer"));
        return {
          ink: style.color,
          hint: hint.color,
          opacity: hint.opacity,
          background: shell.backgroundColor,
          border: shell.borderTopColor,
          borderWidth: shell.borderTopWidth,
          borderStyle: shell.borderTopStyle,
          outline: style.outlineStyle,
          shellOutline: shell.outlineStyle,
          shellOutlineWidth: parseFloat(shell.outlineWidth),
          width: el.getBoundingClientRect().width,
          height: el.getBoundingClientRect().height,
          padding: style.padding,
          radius: shell.borderRadius,
          shown: el.matches(":placeholder-shown"),
          focused: el === document.activeElement,
          sameInput: el === window.composerStyleInput,
        };
      });
    await input.evaluate((el) => {
      window.composerStyleInput = el;
      el.blur();
    });
    const resting = await metrics();
    await input.click();
    const focused = await metrics();
    for (const key of ["width", "height", "padding", "radius"])
      assert.equal(focused[key], resting[key], `聚焦不改变输入区 ${key}`);
    assert.equal(focused.outline, "none", "不再单独圈出上半编辑区");
    assert.equal(focused.shellOutline, "none", "输入区聚焦不额外显示外框");
    const artifacts = fileURLToPath(
      new URL("../../build/artifacts/composer-style/", import.meta.url),
    );
    await mkdir(artifacts, { recursive: true });
    const reports = [];
    for (const theme of ["light", "dark"]) {
      await page.evaluate(
        (theme) =>
          window.spoolChatPresentation.setUI({ theme, language: "zh-CN" }),
        theme,
      );
      for (const theme_style of [
        "spool",
        "paper",
        "mist",
        "forest",
        "graphite",
      ])
        for (const more of [false, true]) {
          await page.evaluate(
            async ({ theme_style, more }) => {
              const appearance = window.spoolChatPresentation.appearance;
              await appearance.update("palette", { theme_style });
              await appearance.update("accessibility", {
                contrast: more ? "more" : "system",
              });
            },
            { theme_style, more },
          );
          await frames(page);
          const report = await metrics(),
            target = more ? 7 : 4.5;
          const hintContrast = contrastRatio(
            hex(report.hint),
            hex(report.background),
          );
          assert.equal(report.shown, true);
          assert.equal(report.opacity, "1", "不靠透明度绕过可读性校准");
          assert.equal(report.focused, true);
          assert.equal(report.sameInput, true);
          assert.equal(report.outline, "none");
          assert.equal(report.shellOutline, "none");
          assert.equal(report.borderWidth, "1px");
          assert.equal(report.borderStyle, "solid");
          if (more)
            assert.equal(
              report.border,
              report.ink,
              "增强模式继续使用高对比外框",
            );
          else if (theme_style === "spool")
            assert.equal(
              hex(report.border).toUpperCase(),
              theme === "dark" ? "#41423D" : "#DADDD3",
              "普通模式恢复原来的淡细边框",
            );
          assert.ok(
            hintContrast >= target,
            `${theme}/${theme_style}/${more}/${hintContrast}`,
          );
          assert.ok(
            hintContrast <
              contrastRatio(hex(report.ink), hex(report.background)),
            "提示语明显低于实际输入的强调度",
          );
          reports.push({ theme, theme_style, more, hintContrast, ...report });
          if (theme_style === "spool" && !more)
            await page
              .locator(".composer")
              .screenshot({ path: `${artifacts}/${theme}.png` });
        }
    }
    await input.press("Tab");
    const toolbarFocus = await page
      .locator(".picker-summary")
      .evaluate((el) => ({
        focused: el === document.activeElement,
        outline: getComputedStyle(el).outlineStyle,
        width: parseFloat(getComputedStyle(el).outlineWidth),
      }));
    assert.equal(toolbarFocus.focused, true);
    assert.equal(toolbarFocus.outline, "solid", "其他控件仍保留键盘焦点环");
    assert.ok(toolbarFocus.width >= 2);
    for (const [mode, ui, meta] of [
      ["small", 13, 11],
      ["normal", 14, 12],
      ["large", 16, 13],
    ]) {
      await page.evaluate(
        (mode) => window.spoolChatPresentation.typography.update(mode),
        mode,
      );
      await page.locator(".picker-summary").click();
      await frames(page);
      assert.equal(
        await page
          .locator(".agent-model-option")
          .first()
          .evaluate((el) => getComputedStyle(el).fontSize),
        `${ui}px`,
      );
      assert.equal(
        await page
          .locator(".picker-summary")
          .evaluate((el) => getComputedStyle(el).fontSize),
        `${meta}px`,
      );
      await page.keyboard.press("Escape");
      await page.locator(".permission-summary").click();
      await frames(page);
      assert.equal(
        await page
          .locator(".permission-option strong")
          .first()
          .evaluate((el) => getComputedStyle(el).fontSize),
        `${ui}px`,
      );
      await page.keyboard.press("Escape");
    }
    await page.evaluate(async () => {
      const appearance = window.spoolChatPresentation.appearance;
      await appearance.update("accessibility", { contrast: "system" });
      await appearance.update("palette", {
        theme_style: "custom",
        custom_colors: {
          base: "paper",
          dark: { border: "#CCCCCC" },
        },
      });
    });
    await frames(page);
    assert.equal(
      hex((await metrics()).border).toUpperCase(),
      "#CCCCCC",
      "合法自定义外框仍由用户选择",
    );
    await page.emulateMedia({ forcedColors: "active", colorScheme: "dark" });
    await input.click();
    await frames(page);
    const forced = await metrics();
    assert.equal(forced.outline, "none");
    assert.equal(forced.shellOutline, "none", "强制色也不额外圈出完整输入区");
    assert.notEqual(forced.hint, forced.ink, "系统提示语色与输入文字区分");
    await page
      .locator(".composer")
      .screenshot({ path: `${artifacts}/forced-dark.png` });
    await input.fill("已输入文字，不是提示语");
    assert.equal((await metrics()).shown, false);
    assert.equal((await metrics()).sameInput, true);
    assert.deepEqual(errors, []);
    assert.deepEqual(requests, []);
    await writeFile(
      `${artifacts}/metrics.json`,
      JSON.stringify(reports, null, 2),
    );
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
  "聊天阅读：字体与行距作用于正文，宽度始终跟随消息列，宽内容与界面保持独立",
  { skip: !chrome, timeout: 180000 },
  async (t) => {
    const { context, url } = await start(t),
      page = await context.newPage(),
      errors = [];
    page.on("pageerror", (error) => errors.push(error.message));
    await page.goto(url);
    await page.waitForFunction(() => window.spoolChatPresentation);
    for (const [modeIndex, [mode, body]] of [
      ["small", 14],
      ["normal", 15],
      ["large", 18],
    ].entries()) {
      await page.evaluate(
        (mode) => window.spoolChatPresentation.typography.update(mode),
        mode,
      );
      for (const [fontIndex, font] of ["system", "serif"].entries())
        for (const [spacingIndex, [spacing, lineHeight]] of [
          ["compact", 1.5],
          ["normal", 1.75],
          ["relaxed", 1.9],
        ].entries()) {
          // Width is ignored by chat: rotate it while retaining every
          // size/font/spacing combination and every size/width pair.
          const [width, em] = [
            ["narrow", 40],
            ["normal", 48],
            ["wide", 56],
          ][(modeIndex + fontIndex + spacingIndex) % 3];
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
            assert.ok(Math.abs(reading.line - body * lineHeight) < 0.5);
            assert.equal(reading.font.includes("ui-serif"), font === "serif");
            assert.equal(
              reading.maxWidth,
              "none",
              "助手正文与工具信息共用消息列，不额外限制阅读宽度",
            );
            assert.ok(reading.width <= result.available + 1);
          }
          const paragraph = result.reading[0];
          assert.ok(Math.abs(paragraph.width - result.available) < 1);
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
            Math.abs(result.code.line - result.code.size * 1.65) < 0.5,
          );
          for (const table of result.tables) {
            assert.equal(
              table.font.includes("ui-serif"),
              false,
              "嵌套引用中的表格也保留界面字体",
            );
            assert.ok(
              Math.abs(table.line - table.size * 1.75) < 0.5,
              "表格不继承阅读行距",
            );
          }
          for (const wide of result.wide) {
            assert.equal(wide.font.includes("ui-serif"), false);
            assert.ok(Math.abs(wide.line - body * 1.75) < 0.5);
          }
          assert.equal(result.input.font.includes("ui-serif"), false);
          assert.equal(result.ui.font.includes("ui-serif"), false);
          assert.ok(
            Math.abs(result.clipped.line - body * lineHeight) < 0.5,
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
  "屏蔽正文宽度：用户气泡保留原布局和节点，旧值不改变正文换行",
  { skip: !chrome, timeout: 90000 },
  async (t) => {
    const { context, url } = await start(t);
    const page = await context.newPage();
    await page.goto(url);
    await page.waitForFunction(() => !!window.spoolChatPresentation);
    await page.evaluate(() => {
      window.originalUserReading = document.querySelector(
        ".cp-rich-user .user-bubble-content",
      );
    });
    for (const viewport of [320, 768, 1280]) {
      await page.setViewportSize({ width: viewport, height: 1000 });
      let original;
      for (const width of ["narrow", "normal", "wide"]) {
        await page.evaluate(
          (width) =>
            window.spoolChatPresentation.appearance.update("reading", {
              reading_width: width,
            }),
          width,
        );
        await frames(page);
        const result = await page.evaluate(() => ({
          same:
            window.originalUserReading ===
            document.querySelector(".cp-rich-user .user-bubble-content"),
          geometry: [
            ...document.querySelectorAll(
              ".cp-rich-user .markdown p, .cp-rich-user .markdown ul, .cp-rich-user .markdown blockquote",
            ),
          ].map((node) => ({
            width: node.getBoundingClientRect().width,
            height: node.getBoundingClientRect().height,
          })),
          saved:
            window.spoolChatPresentation.appearance.getSnapshot().preferences
              .reading.reading_width,
        }));
        assert.equal(result.same, true);
        assert.equal(result.saved, width);
        assert.ok(result.geometry.length > 0);
        if (original) {
          assert.equal(result.geometry.length, original.length);
          for (let index = 0; index < original.length; index++) {
            for (const dimension of ["width", "height"]) {
              assert.ok(
                Math.abs(
                  result.geometry[index][dimension] - original[index][dimension],
                ) < 0.5,
                `${viewport}/${width} 节点 ${index} 的 ${dimension} 不变（忽略浮点舍入）`,
              );
            }
          }
        } else original = result.geometry;
      }
    }
  },
);

test(
  "会话列宽：正式助手与工具信息在各档阅读宽度下使用同一消息列",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    const { context, url } = await start(t),
      page = await context.newPage();
    await page.goto(url + "?aligned-response");
    await page.waitForFunction(() => window.spoolChatPresentation);
    const response = page.locator(".cp-aligned-response");
    await response
      .getByRole("button", { name: "Synthetic tool process" })
      .click();
    await page.evaluate(() => {
      window.columnParagraph = document.querySelector(
        ".cp-aligned-response .assistant-text p",
      );
      window.columnTool = document.querySelector(
        ".cp-aligned-response .tool-progress-message p",
      );
    });
    for (const viewport of [320, 768, 1280]) {
      await page.setViewportSize({ width: viewport, height: 1000 });
      for (const mode of ["small", "normal", "large"])
        for (const width of ["narrow", "normal", "wide"]) {
          await page.evaluate(
            async ({ mode, width }) => {
              window.spoolChatPresentation.typography.update(mode);
              await window.spoolChatPresentation.appearance.update("reading", {
                reading_width: width,
              });
            },
            { mode, width },
          );
          await frames(page);
          const result = await response.evaluate((root) => {
            const paragraph = root.querySelector(".assistant-text p"),
              tool = root.querySelector(".tool-progress-message p");
            const bounds = (el) => {
              const r = el.getBoundingClientRect();
              return { left: r.left, right: r.right, width: r.width };
            };
            const toolBox = tool.closest(".tool-progress-message"),
              toolStyle = getComputedStyle(toolBox);
            return {
              column: bounds(root),
              paragraph: bounds(paragraph),
              toolBox: bounds(toolBox),
              tool: bounds(tool),
              toolPadding:
                parseFloat(toolStyle.paddingLeft) +
                parseFloat(toolStyle.paddingRight),
              paragraphMax: getComputedStyle(paragraph).maxWidth,
              toolMax: getComputedStyle(tool).maxWidth,
              retained:
                paragraph === window.columnParagraph &&
                tool === window.columnTool,
              overflow: document.documentElement.scrollWidth > innerWidth + 1,
            };
          });
          assert.ok(
            Math.abs(result.paragraph.width - result.column.width) < 1,
            `${viewport}/${mode}/${width} 正文填满消息列`,
          );
          assert.ok(
            Math.abs(result.toolBox.width - result.column.width) < 1,
            "工具外层与回复使用同一列宽",
          );
          assert.ok(
            Math.abs(
              result.tool.width + result.toolPadding - result.column.width,
            ) < 1,
            "工具正文只保留原有内边距，不额外收窄",
          );
          assert.equal(result.paragraphMax, "none");
          assert.equal(result.toolMax, "none");
          assert.equal(result.retained, true);
          assert.equal(result.overflow, false);
        }
    }
    await response.scrollIntoViewIfNeeded();
    const artifacts = fileURLToPath(
      new URL("../../build/artifacts/chat-column-width/", import.meta.url),
    );
    await mkdir(artifacts, { recursive: true });
    await response.screenshot({ path: artifacts + "aligned-response.png" });
  },
);

test(
  "P3 第二批：阅读更新沿用原消息和输入、保留段落锚点与贴底，已屏蔽宽度不推进版本",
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
    assert.equal(width.layout, before.layout);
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
  "P3：Desktop 先接收字号再接收阅读设置，动态跟随正文偏好并拒绝迟到快照",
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
      window.chatNativeEvents.get("spool:typography-changed")({
        text_size: "large",
        sequence: 4,
      });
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
      Math.abs(parseFloat(initial.assistant.lineHeight) - 18 * 1.9) < 0.5,
    );
    assert.equal(
      initial.assistant.width,
      initial.assistantColumn.width,
      "宿主的窄阅读设置不收窄会话回复",
    );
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
    for (const [sequence, font, width, spacing] of [
      [8, "serif", "wide", "relaxed"],
      [9, "system", "normal", "normal"],
    ]) {
      await page.evaluate(
        ({ sequence, font, width, spacing }) => {
          window.chatNativeEvents.get("spool:appearance-preferences-changed")({
            preferences: {
              ...window.chatNativeDefaults,
              reading: {
                reading_font: font,
                reading_width: width,
                reading_spacing: spacing,
              },
            },
            sequence,
          });
        },
        { sequence, font, width, spacing },
      );
      await frames(page);
      const current = await measure(page);
      assert.equal(
        current.assistant.fontFamily.includes("ui-serif"),
        font === "serif",
        "正文实际段落跟随宿主阅读字体，不仅检查外层容器",
      );
      assert.ok(
        Math.abs(
          parseFloat(current.assistant.lineHeight) -
            15 * (spacing === "relaxed" ? 1.9 : 1.75),
        ) < 0.5,
      );
      assert.equal(
        current.assistant.width,
        current.assistantColumn.width,
        "阅读宽度变化后回复仍填满消息列",
      );
      assert.equal(
        current.input.fontFamily.includes("ui-serif"),
        false,
        "阅读字体不传播到输入控件",
      );
    }
  },
);
