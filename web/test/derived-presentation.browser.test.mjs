import assert from "node:assert/strict";
import test from "node:test";
import { mkdir } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { readDesktopPreload } from "./desktop-preload-fixture.mjs";
import { defaultAppearance } from "../src/appearance-preferences.ts";

const chrome = process.env.CHROME_BIN;
const options = { skip: !chrome, timeout: 120000 };
const artifacts = fileURLToPath(
  new URL("../../build/artifacts/appearance-p4/derived-web/", import.meta.url),
);
const frames = (page) =>
  page.evaluate(
    () =>
      new Promise((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(resolve)),
      ),
  );
async function start(t) {
  requireRunTemp();
  const server = await createTestViteServer(t, {
    root: fileURLToPath(new URL("..", import.meta.url)),
    configFile: false,
    esbuild: { jsx: "automatic" },
    plugins: [
      {
        name: "derived-presentation",
        // 普通 Chrome 没有原生 OnWillNavigate；只替换截图协议导航，保留真实绘图与 Stage。
        transform(code, id) {
          if (id.endsWith("/src/screenshot-main.tsx"))
            return code.replaceAll(
              "location.assign(",
              "window.screenshotNavigate(",
            );
        },
        configureServer(server) {
          server.middlewares.use((req, res, next) => {
            if (!req.url?.startsWith("/derived-iui")) return next();
            res.setHeader("Content-Type", "text/html");
            res.end(
              '<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"></head><body><div id="root"></div><script type="module" src="/test/intelligent-ui-appearance-fixture.tsx"></script></body></html>',
            );
          });
        },
      },
    ],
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
      watch: null,
      hmr: false,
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
    viewport: { width: 1100, height: 1100 },
  });
  page.setDefaultTimeout(20000);
  const errors = [];
  page.on("pageerror", (error) => errors.push(error.message));
  await mkdir(artifacts, { recursive: true });
  return { page, errors, origin: server.resolvedUrls.local[0] };
}

// 独立读取真实合成底与渐变端点，而不是只比较声明或 resolver 自报的颜色。
async function readable(page, target) {
  const failures = await page.evaluate((target) => {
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
        ".iui-label, .iui-card-title, .iui-card-subtitle, .iui-text, .iui-stat-label, .iui-stat-value, .iui-stat-delta, .iui-badge, .iui-button-primary:not(:disabled), .iui-block-header, .iui-block-notice-error",
      ),
    ]
      .filter((el) => el.getClientRects().length)
      .flatMap((el) => {
        const ratio = Math.min(
          ...backgrounds(el).map((bg) => {
            const a = luminance(blend(rgba(getComputedStyle(el).color), bg)),
              b = luminance(bg);
            return (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05);
          }),
        );
        return ratio < target - 1e-6
          ? [
              {
                selector: el.className,
                text: el.textContent,
                foreground: getComputedStyle(el).color,
                backgrounds: backgrounds(el),
                ratio,
                target,
              },
            ]
          : [];
      });
  }, target);
  assert.deepEqual(
    failures,
    [],
    "实际 IUI 文本、状态和外壳必须与最终合成底配对",
  );
}

async function palette(page, mode, background, enhanced = false) {
  await page.evaluate(
    async ({ mode, background, enhanced }) => {
      const { documentAppearance } = await import("/src/appearance.ts");
      document.documentElement.dataset.theme = mode;
      documentAppearance().setTheme(mode);
      const store = window.iuiPresentation.appearance;
      await store.update("accessibility", {
        contrast: enhanced ? "more" : "system",
        motion: "reduce",
      });
      await store.update(
        "palette",
        background === "paper"
          ? { theme_style: "paper" }
          : {
              theme_style: "custom",
              custom_colors: {
                base: "spool",
                [mode]: { background, accent: "#FFFF00" },
              },
            },
      );
    },
    { mode, background, enhanced },
  );
  await frames(page);
  assert.equal(
    await page.evaluate(
      async () =>
        (await import("/src/appearance.ts")).documentAppearance().getSnapshot()
          .palette.fallback,
    ),
    false,
  );
}

test(
  "P4：IUI 真实 Worker、主按钮、状态与 Source 外壳响应有效色板且不重放 guest",
  options,
  async (t) => {
    const { page, errors, origin } = await start(t);
    await page.goto(origin + "derived-iui?p3&theme=light");
    await page
      .getByRole("button", { name: "Run locally · 0", exact: true })
      .waitFor();
    const note = page.getByRole("textbox", { name: "Local note", exact: true });
    await note.fill("Keep this local draft");
    await page
      .getByText(
        "Selection: starter · Users: 10 · Note: Keep this local draft",
        { exact: true },
      )
      .waitFor();
    await note.evaluate((node) => {
      node.focus();
      node.setSelectionRange(2, 9);
      window.derivedOriginal = {
        node,
        root: document.querySelector(".iui-root"),
        messages: JSON.stringify(window.iuiPresentation.messages),
      };
    });
    const revisions = await page.evaluate(async () => {
      const { documentAppearance } = await import("/src/appearance.ts");
      const snapshot = documentAppearance().getSnapshot();
      return [snapshot.typographyRevision, snapshot.layoutRevision];
    });
    for (const mode of ["light", "dark"])
      for (const code_theme of ["light", "dark"])
        for (const background of ["paper", "#000000", "#FFFFFF", "#7384C9"])
          for (const enhanced of background === "#7384C9"
            ? [false]
            : [false, true]) {
            await page.evaluate(
              (code_theme) =>
                window.iuiPresentation.appearance.update("code", {
                  code_theme,
                }),
              code_theme,
            );
            await palette(page, mode, background, enhanced);
            await readable(page, enhanced ? 7 : 4.5);
            const button = page.getByRole("button", {
              name: "Run locally · 0",
              exact: true,
            });
            await button.hover();
            await readable(page, enhanced ? 7 : 4.5);
            await page.mouse.move(0, 0);
            const stable = await page.evaluate(async () => {
              const { documentAppearance } = await import("/src/appearance.ts");
              const current = documentAppearance().getSnapshot(),
                before = window.derivedOriginal,
                node = document.querySelector(".iui-input");
              const mark = document.querySelector(
                '.iui-choice[aria-checked="true"] .iui-choice-mark',
              );
              return {
                same:
                  node === before.node &&
                  document.querySelector(".iui-root") === before.root,
                draft: node.value,
                selection: [node.selectionStart, node.selectionEnd],
                messages:
                  JSON.stringify(window.iuiPresentation.messages) ===
                  before.messages,
                revisions: [current.typographyRevision, current.layoutRevision],
                mark: getComputedStyle(mark).color,
                scheme: getComputedStyle(node).colorScheme,
                shellScheme: getComputedStyle(
                  node.closest(".markdown-code-block"),
                ).colorScheme,
                onPrimary: getComputedStyle(buttonFromDocument()).color,
              };
              function buttonFromDocument() {
                return document.querySelector(".iui-button-primary");
              }
            });
            assert.equal(stable.scheme, mode);
            assert.equal(stable.shellScheme, mode);
            assert.equal(stable.same, true);
            assert.equal(stable.messages, true);
            assert.equal(stable.draft, "Keep this local draft");
            assert.deepEqual(stable.selection, [2, 9]);
            assert.deepEqual(stable.revisions, revisions);
            assert.equal(
              stable.mark,
              stable.onPrimary,
              "选中标记与按钮共用已校准 onPrimary",
            );
          }
    await palette(page, "light", "#00B894");
    const pie = page.locator('figure[aria-label="Local pie"]');
    const collision = await pie.evaluate((figure) => {
      const swatch = figure.querySelectorAll(
        ".ui-chart-legend button > span:first-child",
      )[2];
      const boundary = figure.querySelectorAll(".ui-chart-pie-boundary")[2];
      return {
        sameFill:
          getComputedStyle(swatch).backgroundColor ===
          getComputedStyle(figure).backgroundColor,
        border: getComputedStyle(swatch).borderStyle,
        borderColor: getComputedStyle(swatch).borderColor,
        ink: getComputedStyle(figure).color,
        stroke: getComputedStyle(boundary).stroke,
        texture: getComputedStyle(boundary).fill,
        swatchTexture: getComputedStyle(swatch).backgroundImage,
        entries: figure.querySelectorAll(".ui-chart-legend button").length,
      };
    });
    assert.equal(
      collision.sameFill,
      true,
      "确实覆盖系列与合法背景完全同色的输入",
    );
    assert.equal(collision.border, "solid");
    assert.equal(collision.borderColor, collision.ink);
    assert.equal(collision.stroke, collision.ink);
    assert.match(collision.texture, /url\(/);
    assert.notEqual(collision.swatchTexture, "none");
    assert.equal(collision.entries, 3);
    await pie.screenshot({ path: artifacts + "pie-same-color.png" });
    await page.getByRole("button", { name: "Source", exact: true }).click();
    await page.locator(".iui-source").waitFor();
    const source = await page.locator(".iui-source").evaluate((el) => {
      const style = getComputedStyle(el);
      return { background: style.backgroundColor, color: style.color };
    });
    assert.notEqual(source.background, source.color);
    await readable(page, 4.5);
    assert.deepEqual(errors, []);
  },
);

test(
  "P4：Mermaid 透明图内容配对独立底，UI seed 更新不重编译、重置缩放或重染 classDef",
  options,
  async (t) => {
    const { page, errors, origin } = await start(t);
    await page.goto(origin + "derived-iui?p3&p4&theme=light");
    await page
      .getByRole("button", { name: "Enlarge diagram", exact: true })
      .click();
    const dialog = page.getByRole("dialog", {
      name: "Enlarge diagram",
      exact: true,
    });
    const image = dialog.locator(".markdown-mermaid-image");
    await image.waitFor();
    await dialog.getByRole("button", { name: "Zoom in", exact: true }).click();
    const before = await image.evaluate((node) => {
      window.derivedDiagram = node;
      return {
        url: node.src,
        transform: node.style.transform,
        width: node.style.width,
      };
    });
    assert.match(
      decodeURIComponent(before.url),
      /138, 48, 161|#8a30a1/i,
      "编译器保留显式 classDef",
    );
    for (const background of ["#000000", "#7384C9", "#FFFFFF"]) {
      await palette(page, "light", background);
      const result = await image.evaluate((node) => ({
        same: node === window.derivedDiagram,
        url: node.src,
        transform: node.style.transform,
        width: node.style.width,
        background: getComputedStyle(node.parentElement).backgroundColor,
      }));
      assert.deepEqual(result, {
        same: true,
        ...before,
        background: "rgb(255, 255, 255)",
      });
    }
    await dialog.screenshot({ path: artifacts + "mermaid-custom-host.png" });
    await dialog
      .getByRole("button", { name: "Close preview", exact: true })
      .click();
    await page
      .getByRole("button", { name: "Enlarge diagram", exact: true })
      .click();
    await image.waitFor();
    assert.equal(
      await image.getAttribute("src"),
      before.url,
      "重开复用成套图内容，不因 UI 色板污染缓存",
    );
    assert.deepEqual(errors, []);
  },
);

test(
  "P4：Desktop 截图标注保存创建墨色，后续快照不重染内容且预览导出一致",
  options,
  async (t) => {
    const { page, errors, origin } = await start(t);
    await page.addInitScript(
      ({ preferences }) => {
        const events = new Map();
        window.screenshotEvents = events;
        window.screenshotCalls = [];
        window.screenshotNavigations = [];
        window.screenshotNavigate = (url) =>
          window.screenshotNavigations.push(url);
        window.mygo = {
          on(name, listener) {
            events.set(name, listener);
          },
          async call(method, ...args) {
            window.screenshotCalls.push({ method, args });
            if (method === "DesktopScreenshot.Stage")
              window.screenshotExport = args[1];
          },
        };
        const canvas = document.createElement("canvas");
        canvas.width = 800;
        canvas.height = 600;
        const ctx = canvas.getContext("2d");
        ctx.fillStyle = "#c0d0e0";
        ctx.fillRect(0, 0, 800, 600);
        window.spoolScreenshot = {
          token: "synthetic-p4",
          image: canvas.toDataURL(),
          bounds: { x: 0, y: 0, width: 800, height: 600 },
          windows: [],
          cursor: { x: 100, y: 100 },
          locale: "en",
          theme: "light",
          selected: true,
        };
        window.screenshotPreferences = preferences;
      },
      { preferences: defaultAppearance },
    );
    await page.addInitScript({
      content: await readDesktopPreload("desktopScreenshotPreload"),
    });
    await page.addInitScript(() => {
      window.screenshotEvents.get("spool:typography-changed")({
        text_size: "normal",
        sequence: 1,
      });
      window.screenshotEvents.get("spool:appearance-preferences-changed")({
        preferences: window.screenshotPreferences,
        sequence: 1,
      });
    });
    await page.goto(origin + "screenshot.html");
    await page.getByRole("button", { name: "Rectangle", exact: true }).click();
    await page.mouse.move(100, 100);
    await page.mouse.down();
    await page.mouse.move(220, 180, { steps: 3 });
    await page.mouse.up();
    await frames(page);
    const before = await page.locator(".capture-preview").evaluate((node) => {
      window.derivedCanvas = node;
      return {
        pixel: [...node.getContext("2d").getImageData(150, 100, 1, 1).data],
        original: [...node.getContext("2d").getImageData(300, 300, 1, 1).data],
        png: node.toDataURL(),
        primary: getComputedStyle(document.documentElement).getPropertyValue(
          "--color-primary",
        ),
      };
    });
    await page.evaluate(() =>
      window.screenshotEvents.get("spool:appearance-preferences-changed")({
        preferences: {
          ...window.screenshotPreferences,
          palette: {
            theme_style: "custom",
            custom_colors: {
              base: "spool",
              light: { background: "#000000", accent: "#FFFF00" },
            },
          },
        },
        sequence: 2,
      }),
    );
    await frames(page);
    const after = await page.locator(".capture-preview").evaluate((node) => ({
      same: node === window.derivedCanvas,
      png: node.toDataURL(),
      primary: getComputedStyle(document.documentElement).getPropertyValue(
        "--color-primary",
      ),
    }));
    assert.equal(after.same, true);
    assert.equal(after.png, before.png);
    assert.notEqual(after.primary, before.primary);
    assert.notDeepEqual(
      before.pixel,
      before.original,
      "已真实画出矩形，不以空画布冒充标注",
    );
    assert.deepEqual(
      before.original,
      [192, 208, 224, 255],
      "截图原始像素不重染",
    );
    await page.getByRole("button", { name: "Capture", exact: true }).click();
    await page.waitForFunction(
      () =>
        !!window.screenshotExport &&
        window.screenshotNavigations.some(
          (url) => new URL(url).searchParams.get("action") === "complete",
        ),
    );
    assert.deepEqual(
      await page.evaluate(() =>
        window.screenshotNavigations.map((url) =>
          new URL(url).searchParams.get("action"),
        ),
      ),
      ["ready", "complete"],
    );
    assert.deepEqual(
      await page.evaluate(() =>
        window.screenshotCalls.map((call) => call.method),
      ),
      ["DesktopScreenshot.Stage"],
    );
    const exported = await page.evaluate(async () => {
      const image = new Image();
      image.src = `data:image/png;base64,${window.screenshotExport}`;
      await image.decode();
      const canvas = document.createElement("canvas");
      canvas.width = image.naturalWidth;
      canvas.height = image.naturalHeight;
      const ctx = canvas.getContext("2d");
      ctx.drawImage(image, 0, 0);
      return {
        pixel: [...ctx.getImageData(150, 100, 1, 1).data],
        original: [...ctx.getImageData(300, 300, 1, 1).data],
      };
    });
    assert.deepEqual(exported.pixel, before.pixel);
    assert.deepEqual(exported.original, before.original);
    assert.deepEqual(errors, []);
  },
);

test(
  "P4：分类过滤重排保留色槽、选择和 DOM，UI accent 不改变系列身份",
  options,
  async (t) => {
    const { page, errors, origin } = await start(t);
    await page.goto(origin + "derived-iui?p3&theme=light");
    await page
      .getByRole("button", { name: "Run locally · 0", exact: true })
      .waitFor();
    await page.evaluate(async () => {
      const { mountChartIdentity } =
        await import("/test/intelligent-ui-appearance-fixture.tsx");
      window.derivedChartData = mountChartIdentity();
    });
    const chart = page.getByRole("figure", {
      name: "Stable identity",
      exact: true,
    });
    await chart.waitFor();
    const colors = () =>
      chart.evaluate((figure) =>
        Object.fromEntries(
          [...figure.querySelectorAll(".ui-chart-legend button")].map(
            (button) => [
              button.children[1].textContent,
              getComputedStyle(button.children[0]).backgroundColor,
            ],
          ),
        ),
      );
    const before = await colors();
    const chosen = chart.getByRole("button").nth(1);
    await chosen.click();
    await chosen.evaluate((node) => {
      window.derivedChartChoice = node;
    });
    await page.evaluate(() => window.derivedChartData(["C", "B", "D"]));
    await frames(page);
    assert.deepEqual(await colors(), { C: before.C, B: before.B, D: before.A });
    await palette(page, "light", "#000000");
    assert.deepEqual(await colors(), { C: before.C, B: before.B, D: before.A });
    assert.deepEqual(
      await chart
        .getByRole("button")
        .nth(1)
        .evaluate((node) => [
          node === window.derivedChartChoice,
          node.getAttribute("aria-pressed"),
        ]),
      [true, "true"],
    );
    // 空数据状态会移除 Pie，但图表的分类身份必须保留。
    await page.evaluate(() => window.derivedChartData(["C", "B", "D"], 0));
    await chart.getByRole("status").waitFor();
    await page.evaluate(() => window.derivedChartData(["C", "D", "B"]));
    await frames(page);
    assert.deepEqual(await colors(), { C: before.C, D: before.A, B: before.B });
    assert.equal(
      await chart.getByRole("button").nth(2).getAttribute("aria-pressed"),
      "true",
    );
    await page.evaluate(() => window.derivedChartData(["C", "D", "B"], -1));
    await page.getByText("Invalid chart data", { exact: true }).waitFor();
    await page.evaluate(() => window.derivedChartData(["C", "B", "D"]));
    await frames(page);
    assert.deepEqual(await colors(), { C: before.C, B: before.B, D: before.A });
    assert.deepEqual(errors, []);
  },
);
