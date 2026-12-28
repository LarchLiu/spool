import assert from "node:assert/strict";
import test from "node:test";
import { mkdir, writeFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { contrastRatio } from "../src/palette-color.ts";

const chrome = process.env.CHROME_BIN;
const options = { skip: !chrome, timeout: 180000 };
const artifacts = fileURLToPath(
  new URL("../../build/artifacts/appearance-p4/exit-web/", import.meta.url),
);
const settle = (page) =>
  page.evaluate(
    () =>
      new Promise((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(resolve)),
      ),
  );

async function start(t) {
  requireRunTemp();
  const server = await createTestViteServer(t, {
    configFile: fileURLToPath(
      new URL("../typography-preview.config.mjs", import.meta.url),
    ),
    plugins: [
      {
        name: "appearance-exit-fixture",
        configureServer(server) {
          server.middlewares.use((req, res, next) => {
            if (!req.url?.startsWith("/exit-iui")) return next();
            res.setHeader("Content-Type", "text/html");
            res.end(
              '<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"></head><body><div id="root"></div><script type="module" src="/test/intelligent-ui-appearance-fixture.tsx"></script></body></html>',
            );
          });
        },
      },
    ],
    optimizeDeps: {
      include: ["react", "react-dom", "react-dom/client", "react/jsx-runtime"],
    },
    server: {
      port: 0,
      strictPort: false,
      watch: null,
      hmr: false,
      fs: {
        allow: [
          fileURLToPath(new URL("../..", import.meta.url)),
          ...(process.env.SPOOL_RUN_ROOT ? [process.env.SPOOL_RUN_ROOT] : []),
        ],
      },
    },
  });
  await server.listen();
  const browser = await chromium.launch({
    executablePath: chrome,
    headless: true,
  });
  t.after(() => browser.close());
  const page = await browser.newPage({
    viewport: { width: 1280, height: 1000 },
    locale: "en-US",
  });
  page.setDefaultTimeout(20000);
  const errors = [];
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("response", (response) => {
    if (response.status() >= 400)
      errors.push(
        `HTTP ${response.status()} ${new URL(response.url()).pathname}`,
      );
  });
  await mkdir(artifacts, { recursive: true });
  return { page, errors, origin: server.resolvedUrls.local[0] };
}

async function paint(locator, pseudo) {
  return locator.evaluate((el, pseudo) => {
    const ctx = document
      .createElement("canvas")
      .getContext("2d", { willReadFrequently: true });
    const rgba = (color) => {
      ctx.clearRect(0, 0, 1, 1);
      ctx.fillStyle = color;
      ctx.fillRect(0, 0, 1, 1);
      return [...ctx.getImageData(0, 0, 1, 1).data];
    };
    const over = (front, back) =>
      front
        .slice(0, 3)
        .map((v, i) => (v * front[3]) / 255 + back[i] * (1 - front[3] / 255));
    const background = (node) =>
      !node
        ? [255, 255, 255]
        : over(
            rgba(getComputedStyle(node).backgroundColor),
            background(node.parentElement),
          );
    const style = getComputedStyle(el, pseudo),
      base = pseudo ? background(el) : background(el.parentElement);
    const hex = (rgb) =>
      "#" +
      rgb
        .slice(0, 3)
        .map((v) => Math.round(v).toString(16).padStart(2, "0"))
        .join("");
    const bg = over(rgba(style.backgroundColor), base);
    return {
      foreground: hex(over(rgba(style.color), bg)),
      background: hex(bg),
      parent: hex(base),
      border: hex(over(rgba(style.borderTopColor), base)),
      frameBorder: hex(
        over(rgba(style.getPropertyValue("--border-strong")), base),
      ),
      borderWidth: parseFloat(style.borderTopWidth),
      textEntry: el.matches(
        'input:not([type="checkbox"]):not([type="radio"]),textarea',
      ),
      field: el.matches('input,textarea,[aria-haspopup="listbox"]'),
      caret: style.caretColor,
      stroke:
        style.stroke === "none" ? null : hex(over(rgba(style.stroke), bg)),
      outline: hex(over(rgba(style.outlineColor), base)),
      outlineWidth: parseFloat(style.outlineWidth),
      outlineStyle: style.outlineStyle,
      focusVisible: el.matches(":focus-visible"),
      adjust: style.forcedColorAdjust,
    };
  }, pseudo);
}

async function assertGlyph(page, locator, name) {
  const colors = await paint(locator);
  const shot = await locator.screenshot({ path: artifacts + name + ".png" });
  const result = await page.evaluate(
    async ({ data, colors }) => {
      const image = new Image();
      image.src = `data:image/png;base64,${data}`;
      await image.decode();
      const canvas = document.createElement("canvas");
      canvas.width = image.width;
      canvas.height = image.height;
      const ctx = canvas.getContext("2d");
      ctx.drawImage(image, 0, 0);
      const pixels = ctx.getImageData(0, 0, image.width, image.height).data;
      const rgb = (hex) =>
        [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16));
      const ink = rgb(colors.foreground),
        paper = rgb(colors.background);
      let foreground = 0,
        background = 0;
      for (let y = 2; y < image.height - 2; y++)
        for (let x = 2; x < image.width - 2; x++) {
          const offset = (y * image.width + x) * 4;
          const matches = (color) =>
            color.every((value, i) => Math.abs(value - pixels[offset + i]) < 8);
          if (matches(ink)) foreground++;
          if (matches(paper)) background++;
        }
      return { foreground, background, colors };
    },
    { data: shot.toString("base64"), colors },
  );
  assert.ok(
    result.foreground > 5 && result.background > 5,
    "文字内区必须同时含字形墨色与底色，边缘或单色背板不能冒充字形：" +
      JSON.stringify(result),
  );
}

async function theme(page, mode, style, more) {
  await page.evaluate(
    async ({ mode, style, more }) => {
      const { documentAppearance } = await import("/src/appearance.ts");
      document.documentElement.dataset.theme = mode;
      documentAppearance().setTheme(mode);
      await window.iuiPresentation.appearance.update("accessibility", {
        contrast: more ? "more" : "system",
        motion: "reduce",
      });
      await window.iuiPresentation.appearance.update("palette", {
        theme_style: style,
      });
    },
    { mode, style, more },
  );
  await settle(page);
}

test(
  "P4 退出：五套亮暗的必要边界、placeholder、焦点与按下状态使用最终可读角色",
  options,
  async (t) => {
    const { page, errors, origin } = await start(t);
    await page.goto(origin + "exit-iui?p3&theme=light");
    const input = page.getByRole("textbox", {
      name: "Local note",
      exact: true,
    });
    await input.fill("未提交・日本語・English");
    await page.evaluate(async () =>
      (
        await import("/test/intelligent-ui-appearance-fixture.tsx")
      ).mountExitTabs(),
    );
    await page
      .getByRole("tab", { name: "First 中文 日本語", exact: true })
      .waitFor();
    await input.evaluate((el) => {
      window.exitInput = el;
      el.setSelectionRange(2, 7);
    });
    const messages = await page.evaluate(
      () => window.iuiPresentation.messages.length,
    );
    const primary = page.getByRole("button", {
      name: "Run locally · 0",
      exact: true,
    });
    const neutral = page.getByRole("button", {
      name: "A-very-long-unbroken-local-action-label-that-must-remain-readable-on-a-narrow-screen",
      exact: true,
    });
    const reports = [];
    for (const mode of ["light", "dark"])
      for (const style of ["spool", "paper", "mist", "forest", "graphite"])
        for (const more of [false, true]) {
          await theme(page, mode, style, more);
          const target = more ? 7 : 4.5,
            label = `${mode}/${style}/${more}`;
          for (const control of [
            input,
            neutral,
            page.getByRole("button", { name: "Plan", exact: true }),
          ]) {
            const actual = await paint(control);
            assert.ok(actual.borderWidth >= 1, label + " 控件保留细边框");
            if (actual.field && !more)
              assert.equal(
                actual.border,
                actual.frameBorder,
                label + " 输入和选择器使用主题普通边框",
              );
            if (!actual.field || more)
              assert.ok(
                contrastRatio(actual.border, actual.parent) >= 3 - 1e-6,
                label + " 必要控件与增强对比度边界 " + JSON.stringify(actual),
              );
          }
          const placeholder = await paint(input, "::placeholder");
          assert.ok(
            contrastRatio(placeholder.foreground, placeholder.background) >=
              target - 1e-6,
            label + " placeholder",
          );
          for (const control of [primary, neutral]) {
            await control.hover();
            const hovered = await paint(control);
            assert.ok(
              contrastRatio(hovered.foreground, hovered.background) >=
                target - 1e-6,
              label + " hover",
            );
            await page.mouse.down();
            try {
              const pressed = await paint(control);
              assert.ok(
                contrastRatio(pressed.foreground, pressed.background) >=
                  target - 1e-6,
                label + " pressed",
              );
            } finally {
              // 在命中区域外松开，不执行真实 guest 业务回调。
              await page.mouse.move(0, 0);
              await page.mouse.up();
            }
          }
          await page.keyboard.press("Tab");
          for (const control of [
            input,
            primary,
            page.getByRole("button", { name: "After component", exact: true }),
            page.getByRole("switch", { name: "Local switch", exact: true }),
            page.getByRole("tab", { name: "First 中文 日本語", exact: true }),
          ]) {
            await control.focus();
            const actual = await paint(control);
            assert.ok(actual.focusVisible, label + " 保留真实键盘焦点");
            if (actual.textEntry || !more) {
              assert.equal(
                actual.outlineStyle,
                "none",
                label + " 普通控件与文本输入不额外画外圈",
              );
              if (actual.textEntry)
                assert.ok(
                  !["transparent", "rgba(0, 0, 0, 0)"].includes(actual.caret),
                  label + " 输入光标可见",
                );
            } else {
              assert.ok(
                actual.outlineWidth >= 2 && actual.outlineStyle !== "none",
                label + " 增强对比度焦点外圈",
              );
              assert.ok(
                contrastRatio(actual.outline, actual.parent) >= 3 - 1e-6,
                label + " 焦点边界",
              );
            }
          }
          reports.push({ mode, style, more });
        }
    assert.equal(await input.evaluate((el) => el === window.exitInput), true);
    assert.equal(await input.inputValue(), "未提交・日本語・English");
    assert.deepEqual(
      await input.evaluate((el) => [el.selectionStart, el.selectionEnd]),
      [2, 7],
    );
    assert.equal(
      await page.evaluate(() => window.iuiPresentation.messages.length),
      messages,
    );
    assert.deepEqual(errors, []);
    await writeFile(
      artifacts + "control-states.json",
      JSON.stringify({ reports, errors }, null, 2) + "\n",
    );
  },
);

test(
  "P4 退出：强制色保留勾选、单选、开关、选择与图表身份和键盘焦点",
  options,
  async (t) => {
    const { page, errors, origin } = await start(t);
    await page.goto(origin + "exit-iui?p3&theme=light");
    await page
      .getByRole("switch", { name: "Local switch", exact: true })
      .waitFor();
    await page.evaluate(async () =>
      (
        await import("/test/intelligent-ui-appearance-fixture.tsx")
      ).mountExitTabs(),
    );
    await page
      .getByRole("tab", { name: "First 中文 日本語", exact: true })
      .waitFor();
    await page.emulateMedia({ forcedColors: "active" });
    for (const mode of ["light", "dark"]) {
      await page.emulateMedia({ colorScheme: mode });
      await theme(page, mode, "forest", true);
      const switched = page.getByRole("switch", {
        name: "Local switch",
        exact: true,
      });
      assert.equal(await switched.getAttribute("aria-checked"), "true");
      const mark = switched.locator(".iui-choice-mark"),
        thumb = switched.locator(".iui-switch-thumb");
      const outer = await paint(mark),
        inner = await paint(thumb);
      assert.ok(
        contrastRatio(inner.background, outer.background) >= 3,
        "系统强制色中开关滑块不能与轨道消失 " +
          JSON.stringify({ outer, inner }),
      );
      const radio = page
        .getByRole("radiogroup", { name: "Local radios", exact: true })
        .getByRole("radio", { name: "one", exact: true });
      const radioMark = radio.locator(".iui-choice-mark");
      const circle = await paint(radioMark),
        dot = await paint(radioMark, "::after");
      assert.ok(
        contrastRatio(dot.background, circle.background) >= 3,
        "强制色中单选点不能消失",
      );
      const segmentLabel = page
        .getByRole("radiogroup", { name: "Local segments", exact: true })
        .locator('[aria-checked="true"] .iui-choice-label');
      const segmentPaint = await paint(segmentLabel);
      assert.ok(
        contrastRatio(segmentPaint.foreground, segmentPaint.background) >= 4.5,
        "选中分段的实际文字与系统底配对 " + JSON.stringify(segmentPaint),
      );
      await assertGlyph(page, segmentLabel, `segmented-text-${mode}`);
      const tab = page.getByRole("tab", {
        name: "First 中文 日本語",
        exact: true,
      });
      assert.equal(await tab.getAttribute("aria-selected"), "true");
      await page.keyboard.press("Tab");
      await tab.focus();
      const tabPaint = await paint(tab);
      assert.ok(
        tabPaint.focusVisible &&
          tabPaint.outlineWidth >= 2 &&
          contrastRatio(tabPaint.foreground, tabPaint.background) >= 4.5 &&
          contrastRatio(tabPaint.outline, tabPaint.background) >= 3,
        `强制色 ${mode} 的选中标签文字和独立焦点：${JSON.stringify(tabPaint)}`,
      );
      await assertGlyph(
        page,
        tab.locator(".segmented-tab-label"),
        `tab-text-${mode}`,
      );
      await page.keyboard.press("Tab");
      const end = page.getByRole("button", {
        name: "After component",
        exact: true,
      });
      await end.focus();
      const focused = await paint(end);
      assert.ok(
        focused.focusVisible &&
          focused.outlineWidth >= 2 &&
          contrastRatio(focused.outline, focused.parent) >= 3,
      );
      const select = page.getByRole("button", { name: "Plan", exact: true });
      await select.focus();
      await page.keyboard.press("Enter");
      const selected = page.getByRole("option", {
        name: "Starter",
        exact: true,
      });
      assert.equal(await selected.getAttribute("aria-selected"), "true");
      const selectedPaint = await paint(selected);
      assert.ok(
        contrastRatio(selectedPaint.foreground, selectedPaint.background) >=
          4.5,
      );
      assert.notEqual(
        selectedPaint.background,
        selectedPaint.parent,
        "系统色明确标出选中项",
      );
      const selectedIcon = await paint(selected.locator("svg"));
      assert.ok(
        contrastRatio(selectedIcon.foreground, selectedPaint.background) >= 3,
        "选中勾选图标也必须使用配对系统墨色",
      );
      await page.keyboard.press("Escape");
      const pie = page.getByRole("figure", { name: "Local pie", exact: true });
      assert.equal(await pie.locator(".ui-chart-legend button").count(), 3);
      assert.equal(await pie.locator(".ui-chart-pie-boundary").count(), 3);
      for (const el of [mark, radioMark, select, pie])
        assert.equal((await paint(el)).adjust, "auto");
      await switched.scrollIntoViewIfNeeded();
      await page.screenshot({ path: artifacts + `forced-${mode}.png` });
    }
    assert.deepEqual(errors, []);
  },
);

test(
  "P4 退出：全部56个有向分类相邻对保留身份、系统边界、纹理和常驻数据",
  options,
  async (t) => {
    const { page, errors, origin } = await start(t);
    await page.goto(origin + "exit-iui?p3&theme=light");
    await page.evaluate(async () => {
      window.exitChartData = (
        await import("/test/intelligent-ui-appearance-fixture.tsx")
      ).mountChartIdentity();
      window.exitChartData(["A", "B", "C", "D", "E", "F", "G", "H"]);
    });
    const chart = page.getByRole("figure", {
      name: "Stable identity",
      exact: true,
    });
    await chart.getByRole("button").nth(7).waitFor();
    const labels = ["A", "B", "C", "D", "E", "F", "G", "H"];
    const reports = [];
    await page.emulateMedia({ forcedColors: "active" });
    for (const mode of ["light", "dark"]) {
      await page.emulateMedia({ colorScheme: mode });
      await theme(page, mode, "spool", true);
      const identities = await chart
        .locator(".ui-chart-legend button")
        .evaluateAll((nodes) =>
          Object.fromEntries(
            nodes.map((node) => [
              node.children[1].textContent,
              node.children[0].style.backgroundColor,
            ]),
          ),
        );
      const covered = new Set();
      for (const a of labels)
        for (const b of labels) {
          if (a === b) continue;
          const order = [
            a,
            b,
            ...labels.filter((label) => label !== a && label !== b),
          ];
          await page.evaluate((order) => window.exitChartData(order), order);
          await settle(page);
          const actual = await chart.evaluate((node) => ({
            rows: [...node.querySelectorAll(".ui-chart-legend button")].map(
              (button) => ({
                label: button.children[1].textContent,
                value: button.children[2].textContent,
                share: button.children[3].textContent,
                color: button.children[0].style.backgroundColor,
                texture: getComputedStyle(button.children[0]).backgroundImage,
              }),
            ),
            patterns: [...node.querySelectorAll("pattern")].map(
              (pattern) =>
                `${pattern.getAttribute("width")}/${pattern.getAttribute("patternTransform")}`,
            ),
            boundaries: [
              ...node.querySelectorAll(".ui-chart-pie-boundary"),
            ].map((path) => ({
              fill: getComputedStyle(path).fill,
              width: parseFloat(getComputedStyle(path).strokeWidth),
              length: path.getTotalLength(),
            })),
            overflow: document.documentElement.scrollWidth - innerWidth,
          }));
          assert.deepEqual(
            actual.rows.map((row) => row.label),
            order,
          );
          assert.deepEqual(
            Object.fromEntries(
              actual.rows.map((row) => [row.label, row.color]),
            ),
            identities,
          );
          assert.ok(
            actual.rows.every(
              (row) => row.value === "10" && row.share === "12.5%",
            ),
            "强制色可移除CSS渐变，身份仍由常驻名称／数值与SVG纹理保留：" +
              JSON.stringify(actual.rows),
          );
          assert.equal(
            new Set(actual.patterns).size,
            8,
            "八槽纹理必须有独立编码",
          );
          assert.equal(actual.boundaries.length, 8);
          assert.ok(
            actual.boundaries.every(
              (path) =>
                path.width >= 1 &&
                path.length > 0 &&
                path.fill.includes("url("),
            ),
          );
          const rowPaint = await paint(
            chart.locator(".ui-chart-legend button").first(),
          );
          const boundary = await paint(
            chart.locator(".ui-chart-pie-boundary").first(),
          );
          assert.ok(
            contrastRatio(rowPaint.foreground, rowPaint.background) >= 4.5,
          );
          assert.ok(contrastRatio(boundary.stroke, rowPaint.background) >= 3);
          assert.ok(actual.overflow <= 1);
          covered.add(a + b);
        }
      assert.equal(covered.size, 56);
      await chart.scrollIntoViewIfNeeded();
      await chart.screenshot({ path: artifacts + `chart-forced-${mode}.png` });
      reports.push({ mode, orderedAdjacencies: covered.size, identities });
    }
    assert.deepEqual(errors, []);
    await writeFile(
      artifacts + "chart-adjacencies.json",
      JSON.stringify(
        {
          reports,
          errors,
          scope:
            "全部有向相邻对的代表重排与非颜色退路；不宣称填色all-pairs色觉安全或8!全排列人工验收。",
        },
        null,
        2,
      ) + "\n",
    );
  },
);

test(
  "P4 退出：阅读候选保持独立角色与重排版本，配色草稿边框使用同一输入",
  options,
  async (t) => {
    const { page, errors, origin } = await start(t);
    await page.goto(origin + "dev/typography?configuration=candidate");
    await page.getByLabel("正文行高", { exact: true }).selectOption("1.6");
    const iui = page.locator('[data-typography="iui"]');
    await iui.scrollIntoViewIfNeeded();
    await iui.locator(".iui-text").first().waitFor();
    const nonReading = () =>
      page.evaluate(() =>
        [
          '[data-typography="iui"] .iui-text',
          '[data-typography="iui"] .iui-input',
          '[data-typography="assistant"] .markdown-code-block',
          '[data-typography="assistant"] .markdown-table',
          '[data-typography="composer"] textarea',
        ].map(
          (selector) =>
            getComputedStyle(document.querySelector(selector)).fontSize,
        ),
      );
    const before = await nonReading();
    const revision = await page.evaluate(
      () => window.spoolTypographyPreview.measure().typographyRevision,
    );
    await page
      .getByLabel("正文方案", { exact: true })
      .selectOption("reading-16");
    await settle(page);
    assert.equal(
      await page.getByLabel("正文行高", { exact: true }).inputValue(),
      "1.6",
    );
    assert.ok(
      (await page.evaluate(
        () => window.spoolTypographyPreview.measure().typographyRevision,
      )) > revision,
      "字号候选独立触发重排保护，即使行高未变",
    );
    await iui.scrollIntoViewIfNeeded();
    await iui.locator(".iui-text").first().waitFor();
    assert.deepEqual(
      await nonReading(),
      before,
      "阅读候选不能改变 IUI、代码、表格与输入角色",
    );
    assert.equal(
      await page
        .locator("[data-typography=assistant] .markdown > p")
        .first()
        .evaluate((node) => parseFloat(getComputedStyle(node).fontSize)),
      16,
    );
    await page
      .getByRole("button", { name: "编辑配色草稿", exact: true })
      .click();
    await page.getByLabel("草稿背景", { exact: true }).evaluate((el) => {
      el.value = "#ffffff";
      el.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await page.waitForFunction(() => {
      const style = getComputedStyle(document.querySelector(".tp-scenes"));
      return (
        style.getPropertyValue("--composer-border-color").trim() ===
        style.getPropertyValue("--border-strong").trim()
      );
    });
    assert.equal(
      await page.getByLabel("主题风格", { exact: true }).inputValue(),
      "spool",
      "预览不保存草稿",
    );
    await page
      .getByRole("button", { name: "取消配色草稿", exact: true })
      .click();
    await settle(page);
    assert.equal(
      await page
        .locator(".composer")
        .evaluate((el) => getComputedStyle(el).borderTopColor),
      "rgb(218, 221, 211)",
    );
    assert.deepEqual(errors, []);
  },
);
