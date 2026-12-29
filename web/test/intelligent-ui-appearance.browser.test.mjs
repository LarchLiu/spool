import assert from "node:assert/strict";
import test from "node:test";
import { mkdir } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { contrastRatio } from "../src/palette-color.ts";

const chrome = process.env.CHROME_BIN;
const artifacts = fileURLToPath(
  new URL("../../build/artifacts/intelligent-ui-phase1a/", import.meta.url),
);

async function focused(locator) {
  assert.equal(
    await locator.evaluate((el) => el === document.activeElement),
    true,
  );
  const indicator = await locator.evaluate((el) => {
    const style = getComputedStyle(el);
    return {
      visible: el.matches(":focus-visible"),
      width: parseFloat(style.outlineWidth),
      style: style.outlineStyle,
      color: style.outlineColor,
      enabled: document.documentElement.dataset.appearanceContrast === "more" || matchMedia("(forced-colors: active)").matches,
    };
  });
  assert.ok(
    indicator.visible &&
      (indicator.enabled
        ? indicator.width >= 2 && indicator.style !== "none" && indicator.color !== "rgba(0, 0, 0, 0)"
        : indicator.width === 0 || indicator.style === "none"),
    `Visible keyboard focus: ${JSON.stringify(indicator)}`,
  );
}

async function readable(page) {
  const failures = await page.evaluate(() => {
    const ctx = document
      .createElement("canvas")
      .getContext("2d", { willReadFrequently: true });
    const rgba = (color) => {
      ctx.clearRect(0, 0, 1, 1);
      ctx.fillStyle = color;
      ctx.fillRect(0, 0, 1, 1);
      const values = [...ctx.getImageData(0, 0, 1, 1).data];
      return [...values.slice(0, 3), values[3] / 255];
    };
    const blend = (front, back) =>
      front
        .slice(0, 3)
        .map((v, i) => v * front[3] + back[i] * (1 - front[3]))
        .concat(1);
    const backgrounds = (el) => {
      if (!el) return [[255, 255, 255, 1]];
      const style = getComputedStyle(el);
      const bases = backgrounds(el.parentElement).map((back) =>
        blend(rgba(style.backgroundColor), back),
      );
      // 校验生产 Card 渐变的两个端点，不能只用 background-color 代替半透明渐变。
      const stops = style.backgroundImage.match(/(?:rgba?|color)\([^)]*\)/g);
      return stops
        ? stops.flatMap((color) =>
            bases.map((back) => blend(rgba(color), back)),
          )
        : bases;
    };
    const luminance = (rgb) =>
      rgb.slice(0, 3).reduce((sum, v, i) => {
        v /= 255;
        return (
          sum +
          (v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4) *
            [0.2126, 0.7152, 0.0722][i]
        );
      }, 0);
    return [
      ...document.querySelectorAll(
        ".iui-label, .iui-card-title, .iui-card-subtitle, .iui-badge, .iui-button-primary, .iui-block-notice-error",
      ),
    ].flatMap((el) => {
      const ratio = Math.min(
        ...backgrounds(el).map((bg) => {
          const fg = blend(rgba(getComputedStyle(el).color), bg);
          const a = luminance(fg),
            b = luminance(bg);
          return (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05);
        }),
      );
      return ratio < 4.5 ? [{ text: el.textContent, ratio }] : [];
    });
  });
  assert.deepEqual(
    failures,
    [],
    "Small control text must have at least 4.5:1 contrast",
  );
  const borders = await page.locator('.iui-button:not(.iui-button-primary):not(.iui-button-ghost):not(:disabled), .iui-input, .iui-select-trigger').evaluateAll(nodes =>
    nodes.map(node => {
      const style = getComputedStyle(node), field = node.matches(".iui-input, .iui-select-trigger");
      const probe = document.createElement("span"); probe.style.color = "var(--border-strong)";
      node.parentElement.append(probe); const frame = getComputedStyle(probe).color; probe.remove();
      return { border: style.borderTopColor, background: style.backgroundColor, field, frame };
    }),
  );
  const hex = color => "#" + color.match(/\d+/g).slice(0, 3).map(channel => Number(channel).toString(16).padStart(2, "0")).join("");
  for (const { border, background, field, frame } of borders) {
    if (field) assert.equal(border, frame, "普通输入基础边框与宿主弹窗一致");
    else assert.ok(contrastRatio(hex(border), hex(background)) >= 3, `Necessary control boundary: ${border}/${background}`);
  }
}

async function contained(page) {
  const overflow = await page.evaluate(() => {
    const viewport = document.documentElement.clientWidth;
    const escaped = [
      ...document.querySelectorAll(
        ".iui-root button, .iui-badge, .iui-field, .iui-table-wrap, .custom-select-menu",
      ),
    ]
      .filter((el) => {
        const box = el.getBoundingClientRect();
        return box.width && (box.left < -1 || box.right > viewport + 1);
      })
      .map((el) => ({
        text: el.textContent,
        width: el.getBoundingClientRect().width,
      }));
    return { page: document.documentElement.scrollWidth - viewport, escaped };
  });
  assert.deepEqual(
    overflow,
    { page: 0, escaped: [] },
    "Controls must fit, not merely be clipped by the code block",
  );
}

test(
  "Phase 1A: real Markdown/Worker controls fit 320/390px in both themes and work by keyboard",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    requireRunTemp();
    await mkdir(artifacts, { recursive: true });
    const server = await createTestViteServer(t, {
      configFile: false,
      root: fileURLToPath(new URL("..", import.meta.url)),
      plugins: [
        {
          name: "intelligent-ui-appearance-page",
          configureServer(server) {
            server.middlewares.use((req, res, next) => {
              if (!req.url?.startsWith("/iui-appearance")) return next();
              res.setHeader("Content-Type", "text/html");
              res.end(
                '<!doctype html><html><head><meta name="viewport" content="width=device-width, initial-scale=1"></head><body><div id="root"></div><script type="module" src="/test/intelligent-ui-appearance-fixture.tsx"></script></body></html>',
              );
            });
          },
        },
      ],
      esbuild: { jsx: "automatic" },
      optimizeDeps: {
        include: [
          "react",
          "react-dom/client",
          "react-dom",
          "react/jsx-runtime",
          "quickjs-emscripten-core",
          "@jitl/quickjs-wasmfile-release-sync",
          "sucrase",
          "sucrase/dist/esm/parser/index.js",
          "sucrase/dist/esm/parser/tokenizer/types.js",
          "@lezer/javascript",
        ],
      },
      server: {
        host: "127.0.0.1",
        port: 0,
        fs: { allow: [fileURLToPath(new URL("../..", import.meta.url))] },
      },
    });
    await server.listen();
    const browser = await chromium.launch({
      executablePath: chrome,
      headless: true,
    });
    t.after(() => browser.close());
    const page = await browser.newPage({
      locale: "en-US",
      viewport: { width: 320, height: 900 },
    });
    page.setDefaultTimeout(15000);
    const errors = [];
    page.on("pageerror", (error) => errors.push(error.message));
    const url = server.resolvedUrls.local[0] + "iui-appearance";

    for (const theme of ["light", "dark"]) {
      for (const width of [320, 390]) {
        await page.setViewportSize({ width, height: 900 });
        await page.goto(`${url}?theme=${theme}`);
        await page
          .getByRole("button", { name: "Run locally · 0", exact: true })
          .waitFor();
        await page.screenshot({
          path: `${artifacts}/preview-${theme}-${width}.png`,
          fullPage: true,
        });
        await contained(page);
        await readable(page);
        await page
          .getByRole("button", { name: "Run locally · 0", exact: true })
          .hover();
        await readable(page);
        await page.mouse.move(0, 0);
        assert.equal(
          await page
            .getByRole("button", { name: "Unavailable action", exact: true })
            .isDisabled(),
          true,
        );
        assert.equal(
          await page
            .getByRole("slider", { name: "Users", exact: true })
            .inputValue(),
          "10",
        );
        assert.equal(
          await page
            .getByRole("textbox", { name: "Local note", exact: true })
            .inputValue(),
          "",
        );

        // 从文档起点沿真实 DOM Tab 顺序验证。
        await page.keyboard.press("Tab");
        const source = page.getByRole("button", {
          name: "Source",
          exact: true,
        });
        await focused(source);
        const node = await source.evaluate(el => { window.outlineSourceNode = el; return el.textContent; });
        for (const contrast of ["more", "system"]) {
          await page.evaluate(contrast => window.iuiPresentation.appearance.update("accessibility", { contrast }), contrast);
          await page.waitForFunction(contrast => document.documentElement.dataset.appearanceContrast === contrast, contrast);
          await focused(source);
          assert.equal(await source.evaluate(el => el === window.outlineSourceNode && el.textContent), node, "无障碍外圈切换不重建 IUI 按钮或改变状态");
        }
        assert.equal(await source.locator("svg.lucide-code-xml").count(), 1);
        assert.equal(await source.getAttribute("aria-pressed"), "false");
        await page.keyboard.press("Enter");
        const preview = page.getByRole("button", {
          name: "Preview",
          exact: true,
        });
        await focused(preview);
        const previewGlyph = preview.locator("svg.lucide-eye");
        assert.equal(await previewGlyph.count(), 1);
        const glyphBox = await previewGlyph.boundingBox();
        assert.equal(glyphBox.width, 13);
        assert.equal(glyphBox.height, 13);
        assert.equal(await preview.getAttribute("aria-pressed"), "true");
        assert.equal(
          await page
            .locator(".iui-block-header > svg.lucide-mouse-pointer-click")
            .count(),
          1,
        );
        await page.locator(".markdown-code-block pre code").waitFor();
        await contained(page);
        if (theme === "dark" && width === 320)
          await page.screenshot({
            path: `${artifacts}/source-dark-320.png`,
            fullPage: true,
          });
        await page.keyboard.press("Tab");
        await focused(
          page.getByRole("button", { name: "Copy code", exact: true }),
        );
        await page.keyboard.press("Tab");
        const sourceRegion = page.getByRole("region", {
          name: "Source",
          exact: true,
        });
        await focused(sourceRegion);
        await page.keyboard.press("ArrowRight");
        await page.waitForFunction(
          () => document.querySelector(".iui-source").scrollLeft > 0,
        );
        await page.keyboard.press("Shift+Tab");
        await page.keyboard.press("Shift+Tab");
        await focused(preview);
        await page.keyboard.press("Space");
        await page
          .getByRole("button", { name: "Run locally · 0", exact: true })
          .waitFor();
        await focused(source);
        await page.keyboard.press("Tab");
        await focused(
          page.getByRole("button", { name: "Copy code", exact: true }),
        );
        await page.keyboard.press("Tab");
        await focused(
          page.getByRole("button", { name: "Run locally · 0", exact: true }),
        );
        await page.keyboard.press("Enter");
        await page
          .getByRole("button", { name: "Run locally · 1", exact: true })
          .waitFor();
        await page.keyboard.press("Space");
        await page
          .getByRole("button", { name: "Run locally · 2", exact: true })
          .waitFor();
        await page.keyboard.press("Tab");
        const slider = page.getByRole("slider", { name: "Users", exact: true });
        await focused(slider);
        await page.keyboard.press("ArrowRight");
        await page
          .getByText("Selection: starter · Users: 15 · Note:", { exact: true })
          .waitFor();
        assert.equal(await slider.inputValue(), "15");
        await page.keyboard.press("Tab");
        const note = page.getByRole("textbox", {
          name: "Local note",
          exact: true,
        });
        await focused(note);
        await page.keyboard.type("local keyboard note");
        await page
          .getByText(
            "Selection: starter · Users: 15 · Note: local keyboard note",
            { exact: true },
          )
          .waitFor();
        await page.keyboard.press("Tab");
        const select = page.getByRole("button", { name: "Plan", exact: true });
        await focused(select);
        await page.keyboard.press("ArrowDown");
        await focused(
          page.getByRole("option", { name: "Starter", exact: true }),
        );
        await contained(page);
        await page.keyboard.press("ArrowDown");
        await focused(page.getByRole("option", { name: "Team", exact: true }));
        await page.keyboard.press("Enter");
        await focused(select);
        assert.equal(await select.getAttribute("aria-expanded"), "false");
        await page
          .getByText(
            "Selection: team · Users: 15 · Note: local keyboard note",
            { exact: true },
          )
          .waitFor();
        await page.keyboard.press("Space");
        await focused(page.getByRole("option", { name: "Team", exact: true }));
        await page.keyboard.press("ArrowUp");
        await focused(
          page.getByRole("option", { name: "Starter", exact: true }),
        );
        if (theme === "dark" && width === 320)
          await page.screenshot({
            path: `${artifacts}/select-focus-dark-320.png`,
          });
        await page.keyboard.press("Escape");
        await focused(select);
        assert.equal(await select.innerText(), "Team");
        await page.keyboard.press("Enter");
        await focused(page.getByRole("option", { name: "Team", exact: true }));
        await page.keyboard.press("Tab");
        assert.equal(await select.getAttribute("aria-expanded"), "false");
        await focused(
          page.getByRole("button", {
            name: "A-very-long-unbroken-local-action-label-that-must-remain-readable-on-a-narrow-screen",
            exact: true,
          }),
        );
        await page.keyboard.press("Shift+Tab");
        await focused(select);
        await page.keyboard.press("Enter");
        await page.keyboard.press("Shift+Tab");
        await focused(note);
        assert.equal(await select.getAttribute("aria-expanded"), "false");
        await page.keyboard.press("Tab");
        await page.keyboard.press("Tab");
        await page.keyboard.press("Tab");
        const table = page.getByRole("region", { name: "Table", exact: true });
        await focused(table);
        await page.keyboard.press("ArrowRight");
        await page.waitForFunction(
          () => document.querySelector(".iui-table-wrap").scrollLeft > 0,
        );
        await contained(page);
      }
    }
    for (const [locale, labels] of [
      [
        "en",
        [
          "Interactive action",
          "Interactive slider",
          "Interactive input",
          "Interactive selection",
        ],
      ],
      ["zh-CN", ["交互操作", "交互滑块", "交互输入", "交互选择"]],
      [
        "ja",
        [
          "インタラクティブ操作",
          "インタラクティブスライダー",
          "インタラクティブ入力",
          "インタラクティブ選択",
        ],
      ],
    ]) {
      await page.goto(`${url}?theme=dark&unnamed&locale=${locale}`);
      await page
        .getByRole("button", { name: labels[0], exact: true })
        .waitFor();
      assert.equal(
        await page
          .getByRole("slider", { name: labels[1], exact: true })
          .inputValue(),
        "10",
      );
      assert.equal(
        await page
          .getByRole("textbox", { name: labels[2], exact: true })
          .inputValue(),
        "10",
      );
      await page.getByRole("button", { name: labels[3], exact: true }).click();
      await page
        .getByRole("listbox", { name: labels[3], exact: true })
        .waitFor();
      await page.keyboard.press("Escape");
    }
    for (const theme of ["light", "dark"]) {
      await page.setViewportSize({ width: 320, height: 900 });
      await page.goto(`${url}?theme=${theme}&error`);
      await page.getByRole("alert").waitFor();
      await contained(page);
      await readable(page);
      await page.keyboard.press("Tab");
      await page.keyboard.press("Tab");
      await page.keyboard.press("Tab");
      await focused(page.getByRole("button", { name: "Retry", exact: true }));
      await page.screenshot({ path: `${artifacts}/error-${theme}-320.png` });
      await page.keyboard.press("Enter");
      await page.getByRole("alert").waitFor();
      await page.getByRole("button", { name: "Retry", exact: true }).waitFor();
    }
    assert.deepEqual(errors, []);
  },
);

test(
  "P3: every published IUI primitive reflows in place without guest messages or reading overrides",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    requireRunTemp();
    const server = await createTestViteServer(t, {
      configFile: false,
      root: fileURLToPath(new URL("..", import.meta.url)),
      plugins: [
        {
          name: "iui-presentation-page",
          configureServer(server) {
            server.middlewares.use((req, res, next) => {
              if (!req.url?.startsWith("/iui-presentation")) return next();
              res.setHeader("Content-Type", "text/html");
              res.end(
                '<!doctype html><html><head><meta name="viewport" content="width=device-width, initial-scale=1"></head><body><div id="root"></div><script type="module" src="/test/intelligent-ui-appearance-fixture.tsx"></script></body></html>',
              );
            });
          },
        },
      ],
      esbuild: { jsx: "automatic" },
      optimizeDeps: {
        include: [
          "react",
          "react-dom/client",
          "react-dom",
          "react/jsx-runtime",
          "quickjs-emscripten-core",
          "@jitl/quickjs-wasmfile-release-sync",
          "sucrase",
          "sucrase/dist/esm/parser/index.js",
          "sucrase/dist/esm/parser/tokenizer/types.js",
          "@lezer/javascript",
        ],
      },
      server: {
        host: "127.0.0.1",
        port: 0,
        fs: { allow: [fileURLToPath(new URL("../..", import.meta.url))] },
      },
    });
    await server.listen();
    const browser = await chromium.launch({
      executablePath: chrome,
      headless: true,
    });
    t.after(() => browser.close());
    const page = await browser.newPage({ locale: "en-US" });
    const errors = [];
    page.on("pageerror", (error) => errors.push(error.message));
    const settle = () =>
      page.evaluate(
        () =>
          new Promise((resolve) =>
            requestAnimationFrame(() =>
              requestAnimationFrame(() => requestAnimationFrame(resolve)),
            ),
          ),
      );
    const modes = [
      ["small", 13, 14, 12, 11, 16, 24],
      ["normal", 14, 15, 13, 12, 18, 26],
      ["large", 16, 18, 15, 13, 21, 29],
    ];
    for (const theme of ["light", "dark"])
      for (const width of [320, 1280]) {
        await page.setViewportSize({ width, height: 900 });
        await page.goto(
          `${server.resolvedUrls.local[0]}iui-presentation?p3&theme=${theme}`,
        );
        await page.waitForFunction(
          (theme) => document.documentElement.dataset.theme === theme,
          theme,
        );
        await page
          .getByRole("button", { name: "Run locally · 0", exact: true })
          .waitFor();
        await page
          .getByRole("button", { name: "Run locally · 0", exact: true })
          .click();
        await page
          .getByRole("button", { name: "Run locally · 1", exact: true })
          .waitFor();
        const note = page.getByRole("textbox", {
          name: "Local note",
          exact: true,
        });
        await note.fill("Keep this local draft");
        await page
          .getByText(
            "Selection: starter · Users: 10 · Note: Keep this local draft",
            { exact: true },
          )
          .waitFor();
        const chart = page.locator(".ui-chart").first();
        await chart.getByRole("button").last().click();
        const select = page.getByRole("button", { name: "Plan", exact: true });
        await select.click();
        await page
          .getByRole("option", { name: "Starter", exact: true })
          .waitFor();
        await page.evaluate(() => {
          const selectors = [
            ".iui-root",
            ".iui-input",
            ".iui-select-menu",
            ".ui-chart",
            ".iui-table-wrap",
          ];
          window.iuiOriginalNodes = selectors.map((selector) =>
            document.querySelector(selector),
          );
          window.iuiOriginalMessages = JSON.stringify(
            window.iuiPresentation.messages,
          );
          window.iuiOriginalChart = [
            ...document.querySelectorAll(
              '.ui-chart button[aria-pressed="true"]',
            ),
          ];
        });
        for (const [mode, ui, body, secondary, meta, heading, title] of modes)
          for (const density of ["compact", "normal", "comfortable"]) {
            await page.evaluate(
              async ({ mode, density }) => {
                await window.iuiPresentation.typography.update(mode);
                await window.iuiPresentation.appearance.update("reading", {
                  reading_font: "serif",
                  reading_spacing: "relaxed",
                  reading_width: "narrow",
                });
                await window.iuiPresentation.appearance.update("code", {
                  code_size:
                    density === "compact"
                      ? "smaller"
                      : density === "comfortable"
                        ? "larger"
                        : "inherit",
                });
                await window.iuiPresentation.appearance.update("layout", {
                  density,
                  corner_style: "rounded",
                });
                await window.iuiPresentation.appearance.update(
                  "accessibility",
                  { motion: "reduce", contrast: "more" },
                );
              },
              { mode, density },
            );
            await settle();
            const result = await page.evaluate(() => {
              const style = (selector) => {
                const css = getComputedStyle(document.querySelector(selector));
                return [
                  parseFloat(css.fontSize),
                  parseFloat(css.lineHeight),
                  css.fontWeight,
                  css.fontFamily,
                ];
              };
              return {
                nodes: [
                  ".iui-root",
                  ".iui-input",
                  ".iui-select-menu",
                  ".ui-chart",
                  ".iui-table-wrap",
                ].every(
                  (selector, i) =>
                    document.querySelector(selector) ===
                    window.iuiOriginalNodes[i],
                ),
                messages:
                  JSON.stringify(window.iuiPresentation.messages) ===
                  window.iuiOriginalMessages,
                charts: window.iuiOriginalChart.every(
                  (node) =>
                    node.isConnected &&
                    node.getAttribute("aria-pressed") === "true",
                ),
                body: style(
                  ".iui-text:not(.iui-text-muted, .iui-text-heading, .iui-text-subheading, .iui-text-code)",
                ),
                code: style(".iui-text-code"),
                secondary: style(".iui-text-muted"),
                heading: style(".iui-text-heading"),
                subheading: style(".iui-text-subheading"),
                title: style(".iui-stat-value"),
                meta: style(".iui-badge"),
                label: style(".iui-label"),
                ui: style(".iui-select-trigger"),
                option: style('.iui-select-options [role="option"]'),
                input: style(".iui-input"),
                table: style(".iui-table"),
                chart: style(".ui-chart figcaption"),
                legend: style(".ui-chart button"),
                menu: document
                  .querySelector(".iui-select-trigger")
                  .getAttribute("aria-expanded"),
              };
            });
            assert.equal(result.nodes, true);
            assert.equal(result.messages, true);
            assert.equal(result.charts, true);
            assert.equal(result.menu, "true");
            for (const key of ["ui", "option", "table"])
              assert.equal(result[key][0], ui, `${key}/${mode}`);
            assert.equal(result.body[0], body);
            assert.equal(result.body[1], body * 1.75);
            assert.ok(result.body[3].includes("system-ui"));
            const codeSize = {
              small: [11, 12, 13],
              normal: [12, 13, 14],
              large: [13, 15, 16],
            }[mode][["compact", "normal", "comfortable"].indexOf(density)];
            assert.equal(result.code[0], codeSize);
            assert.ok(Math.abs(result.code[1] - codeSize * 1.65) < 0.5);
            assert.equal(result.secondary[0], secondary);
            assert.equal(result.meta[0], meta);
            assert.equal(result.label[0], secondary);
            assert.equal(result.heading[0], heading);
            assert.equal(result.heading[2], "600");
            assert.equal(result.subheading[0], body);
            assert.equal(result.chart[0], body);
            assert.equal(result.legend[0], secondary);
            assert.equal(result.title[0], title);
            assert.equal(result.title[2], "600");
            assert.equal(
              result.input[0],
              width <= 720 ? Math.max(body, 16) : body,
            );
            assert.equal(await note.inputValue(), "Keep this local draft");
            await contained(page);
          }
        await page.keyboard.press("Escape");
        await note.evaluate((node) => {
          node.focus({ preventScroll: true });
          node.setSelectionRange(2, 9);
        });
        await page.evaluate(() =>
          window.iuiPresentation.typography.update("normal"),
        );
        await settle();
        assert.deepEqual(
          await note.evaluate((node) => [
            node.selectionStart,
            node.selectionEnd,
            node === document.activeElement,
          ]),
          [2, 9, true],
        );
        await page
          .getByRole("button", { name: "Run locally · 1", exact: true })
          .click();
        await page
          .getByRole("button", { name: "Run locally · 2", exact: true })
          .waitFor();
        if (
          (theme === "dark" && width === 320) ||
          (theme === "light" && width === 1280)
        ) {
          await mkdir(artifacts, { recursive: true });
          for (let i = 0; i < 3; i++)
            await page
              .locator(".ui-chart")
              .nth(i)
              .screenshot({
                path: `${artifacts}/p3-chart-${theme}-${width}-${i}.png`,
              });
        }
      }
    assert.deepEqual(errors, []);
  },
);
