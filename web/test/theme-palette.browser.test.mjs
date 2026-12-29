import assert from "node:assert/strict";
import test from "node:test";
import { mkdir, writeFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { themeContrastPairs } from "../src/theme-palette.ts";
import { auditPaletteColors } from "../src/palette-audit.ts";
import { contrastRatio } from "../src/palette-color.ts";
const chrome = process.env.CHROME_BIN;
const frames = (page) =>
  page.evaluate(
    () =>
      new Promise((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(resolve)),
      ),
  );

test(
  "P4：正式运行时切换五套亮暗与增强配色，实际 CSS 可读且保留输入、度量和业务状态",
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
    const context = await browser.newContext({
      locale: "en-US",
      viewport: { width: 1280, height: 1100 },
    });
    await context.addInitScript(() => {
      window.themeOriginalStorage = localStorage;
      // 只控制 useBoardData 的 3s 业务轮询；其他 UI 定时器、超时、
      // 动画帧和真实 React 生命周期仍正常运行。下面主动执行一次轮询。
      const interval = window.setInterval.bind(window);
      const clear = window.clearInterval.bind(window);
      window.themePolls = new Map();
      window.setInterval = (callback, delay, ...args) => {
        if (typeof callback !== "function" || Number(delay) !== 3000)
          return interval(callback, delay, ...args);
        const id = interval(() => {}, delay);
        window.themePolls.set(id, () => callback(...args));
        return id;
      };
      window.clearInterval = (id) => {
        window.themePolls.delete(id);
        clear(id);
      };
    });
    const page = await context.newPage(),
      errors = [],
      requests = [];
    page.on("pageerror", (error) => errors.push(error.message));
    page.on("request", (request) => {
      if (new URL(request.url()).pathname.startsWith("/api/"))
        requests.push(request.url());
    });
    await page.goto(
      `${server.resolvedUrls.local[0]}dev/typography?configuration=candidate`,
    );
    await page.waitForLoadState("networkidle");
    await frames(page);
    // 正式组件初始化会请求本地合成 Kanban/profiles 夹具；主题变化不得新增或重放这些业务请求。
    const startupRequests = requests.slice();
    assert.ok(startupRequests.length > 0, "必须实际加载合成业务数据");
    const editor = page.getByRole("textbox", {
      name: "合成多行草稿",
      exact: true,
    });
    await editor.fill("未提交中文・日本語・English\n第二行");
    const baseline = await editor.evaluate(async (input) => {
      window.themeOriginalEditor = input;
      input.focus();
      input.setSelectionRange(2, 8);
      const { appearancePreferences, documentAppearance } =
        await import("/src/appearance.ts");
      const { typographyRevision, layoutRevision } =
        await import("/src/typography-layout.ts");
      window.themeStore = appearancePreferences();
      return {
        typography: typographyRevision(),
        layout: layoutRevision(),
        snapshot: documentAppearance().getSnapshot().paletteRevision,
        height: input.getBoundingClientRect().height,
        font: getComputedStyle(input).fontSize,
      };
    });
    const reports = [];
    for (const style of ["spool", "paper", "mist", "forest", "graphite"])
      for (const mode of ["light", "dark"])
        for (const enhanced of [false, true]) {
          // 通过真实控件同步 React 场景和文档运行时；选主题会移动焦点，随后恢复到原输入节点。
          await page.getByLabel("主题", { exact: true }).selectOption(mode);
          await editor.focus();
          await page.evaluate(
            async ({ style, enhanced }) => {
              await window.themeStore.update("palette", { theme_style: style });
              await window.themeStore.update("accessibility", {
                contrast: enhanced ? "more" : "system",
              });
            },
            { style, enhanced },
          );
          await frames(page);
          const result = await page.evaluate(
            async (names) => {
              const { documentAppearance } = await import("/src/appearance.ts");
              const { typographyRevision, layoutRevision } =
                await import("/src/typography-layout.ts");
              const snapshot = documentAppearance().getSnapshot(),
                input = document.querySelector(
                  'textarea[aria-label="合成多行草稿"]',
                );
              const root = document.documentElement,
                probe = document.createElement("div");
              root.append(probe);
              const colors = {},
                canvas = document.createElement("canvas"),
                ctx = canvas.getContext("2d");
              for (const name of names) {
                probe.style.backgroundColor = `var(${name})`;
                ctx.clearRect(0, 0, 1, 1);
                ctx.fillStyle = getComputedStyle(probe).backgroundColor;
                ctx.fillRect(0, 0, 1, 1);
                const bytes = [...ctx.getImageData(0, 0, 1, 1).data];
                colors[name] =
                  "#" +
                  bytes
                    .map((value) => value.toString(16).padStart(2, "0"))
                    .join("")
                    .toUpperCase();
              }
              const scene = document.getElementById("typography-scenes");
              const pixel = (value) => {
                ctx.clearRect(0, 0, 1, 1);
                ctx.fillStyle = value;
                ctx.fillRect(0, 0, 1, 1);
                return (
                  "#" +
                  [...ctx.getImageData(0, 0, 1, 1).data]
                    .map((byte) => byte.toString(16).padStart(2, "0"))
                    .join("")
                    .toUpperCase()
                );
              };
              const rendered = {
                heading: pixel(
                  getComputedStyle(scene.querySelector(".tp-section > h2"))
                    .color,
                ),
                background: pixel(getComputedStyle(scene).backgroundColor),
              };
              probe.remove();
              return {
                colors,
                rendered,
                fallback: snapshot.palette.fallback,
                paletteRevision: snapshot.paletteRevision,
                typography: typographyRevision(),
                layout: layoutRevision(),
                same: input === window.themeOriginalEditor,
                active: document.activeElement === input,
                selection: [input.selectionStart, input.selectionEnd],
                value: input.value,
                height: input.getBoundingClientRect().height,
                font: getComputedStyle(input).fontSize,
                scheme: getComputedStyle(root).colorScheme,
                storage: window.themeOriginalStorage.length,
              };
            },
            [
              ...new Set(
                themeContrastPairs.flatMap((row) => [
                  row.foreground,
                  row.background,
                ]),
              ),
            ],
          );
          assert.equal(result.fallback, false, `${style}/${mode}/${enhanced}`);
          assert.equal(result.rendered.heading, result.colors["--text"]);
          assert.equal(result.rendered.background, result.colors["--surface"]);
          assert.ok(
            contrastRatio(
              result.rendered.heading,
              result.rendered.background,
            ) >= (enhanced ? 7 : 4.5),
          );
          for (const row of auditPaletteColors(result.colors, {
            enhanced,
            pairs: themeContrastPairs,
          }))
            assert.ok(
              row.passes,
              `${style}/${mode}/${enhanced}/${row.id}: ${row.ratio}`,
            );
          assert.equal(result.typography, baseline.typography);
          assert.equal(result.layout, baseline.layout);
          assert.equal(result.same, true);
          assert.equal(result.active, true);
          assert.deepEqual(result.selection, [2, 8]);
          assert.equal(result.value, "未提交中文・日本語・English\n第二行");
          assert.equal(result.font, baseline.font);
          assert.equal(result.height, baseline.height);
          assert.equal(result.scheme, mode);
          assert.equal(result.storage, 0);
          reports.push({ style, mode, enhanced, ...result });
        }
    await page.evaluate(() =>
      window.themeStore.update("palette", {
        theme_style: "custom",
        custom_colors: {
          base: "paper",
          light: { accent: "#FFEE00", background: "#F4F0E4" },
          dark: { background: "#0A0C10" },
        },
      }),
    );
    await frames(page);
    const revision = await page.evaluate(
      async () =>
        (await import("/src/appearance.ts")).documentAppearance().getSnapshot()
          .paletteRevision,
    );
    const beforeRejected = await page.evaluate(
      () => window.themeStore.getSnapshot().preferences.palette,
    );
    const rejected = await page.evaluate(async () => {
      try {
        await window.themeStore.update("palette", {
          custom_colors: {
            base: "paper",
            light: { text: "#FFFFFF", background: "#FFFFFF" },
          },
        });
        return false;
      } catch {
        return true;
      }
    });
    assert.equal(rejected, true);
    assert.deepEqual(
      await page.evaluate(
        () => window.themeStore.getSnapshot().preferences.palette,
      ),
      beforeRejected,
    );
    assert.equal(
      await page.evaluate(
        async () =>
          (await import("/src/appearance.ts"))
            .documentAppearance()
            .getSnapshot().paletteRevision,
      ),
      revision,
    );
    // 草稿只改变局部场景：即使暗色文档预览白背景，普通标题也必须重新引用局部文字色。
    await page
      .getByRole("button", { name: "编辑配色草稿", exact: true })
      .click();
    await page.getByLabel("草稿变体", { exact: true }).selectOption("dark");
    await page.getByLabel("草稿背景", { exact: true }).evaluate((input) => {
      input.value = "#FFFFFF";
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await frames(page);
    const draft = await page.evaluate(() => {
      const scene = document.getElementById("typography-scenes"),
        probe = document.createElement("div");
      probe.style.color = "var(--text)";
      scene.append(probe);
      const result = {
        heading: getComputedStyle(scene.querySelector(".tp-section > h2"))
          .color,
        expected: getComputedStyle(probe).color,
        background: getComputedStyle(scene).backgroundColor,
        root: getComputedStyle(document.body).color,
      };
      probe.remove();
      return result;
    });
    assert.equal(draft.heading, draft.expected);
    assert.notEqual(draft.heading, draft.root);
    assert.equal(draft.background, "rgb(255, 255, 255)");
    assert.deepEqual(
      await page.evaluate(
        () => window.themeStore.getSnapshot().preferences.palette,
      ),
      beforeRejected,
    );
    assert.equal(
      await page.evaluate(
        async () =>
          (await import("/src/appearance.ts"))
            .documentAppearance()
            .getSnapshot().paletteRevision,
      ),
      revision,
    );
    await page
      .getByRole("button", { name: "取消配色草稿", exact: true })
      .click();
    await page.emulateMedia({ forcedColors: "active" });
    await frames(page);
    assert.equal(
      await page.evaluate(
        () =>
          getComputedStyle(document.querySelector("textarea"))
            .forcedColorAdjust,
      ),
      "auto",
    );
    assert.deepEqual(errors, []);
    assert.deepEqual(requests, startupRequests);
    // 同一生产回调的下一轮轮询仍正常请求；不会把正常定时刷新误判为换色重放。
    await page.evaluate(async () => {
      const callbacks = [...window.themePolls.values()];
      await Promise.all(callbacks.map((callback) => callback()));
    });
    await page.waitForLoadState("networkidle");
    await frames(page);
    assert.deepEqual(errors, []);
    assert.deepEqual(
      requests.slice(startupRequests.length).sort(),
      [...startupRequests].sort(),
    );
    const artifacts = fileURLToPath(
      new URL("../../build/artifacts/appearance-p4/", import.meta.url),
    );
    await mkdir(artifacts, { recursive: true });
    await writeFile(
      `${artifacts}/themes-browser.json`,
      JSON.stringify(
        { baseline, reports, rejected, errors, requests },
        null,
        2,
      ) + "\n",
    );
    await page.emulateMedia({ forcedColors: "none" });
    await frames(page);
    await page.screenshot({ path: `${artifacts}/theme-runtime.png` });
    await editor.scrollIntoViewIfNeeded();
    await editor.focus();
    await page.screenshot({ path: `${artifacts}/theme-input.png` });
    assert.deepEqual(errors, []);
  },
);

test(
  "P4：正式 usePresentation 的模式和语言更新不将主题元信息覆回经典值",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    requireRunTemp();
    const server = await createTestViteServer(t, {
      configFile: fileURLToPath(
        new URL("../typography-preview.config.mjs", import.meta.url),
      ),
      plugins: [
        {
          name: "resolved-theme-meta",
          transformIndexHtml() {
            return [
              {
                tag: "meta",
                attrs: { name: "theme-color", content: "#FFFFFF" },
                injectTo: "head",
              },
            ];
          },
        },
      ],
      server: { port: 0, strictPort: false },
    });
    await server.listen();
    const browser = await chromium.launch({
      executablePath: chrome,
      headless: true,
    });
    t.after(() => browser.close());
    const page = await browser.newPage({ locale: "en-US" }),
      errors = [];
    page.on("pageerror", (error) => errors.push(error.message));
    await page.goto(
      `${server.resolvedUrls.local[0]}dev/document-presentation?plain-wiki`,
    );
    await page.waitForFunction(
      () =>
        window.spoolDocumentPresentation &&
        document.querySelector(".wiki-article p"),
    );
    await page.evaluate(() =>
      window.spoolDocumentPresentation.appearance.update("palette", {
        theme_style: "paper",
      }),
    );
    for (const [theme, language] of [
      ["light", "en"],
      ["dark", "en"],
      ["dark", "ja"],
      ["light", "zh-CN"],
    ]) {
      await page.evaluate((ui) => window.spoolDocumentPresentation.setUI(ui), {
        theme,
        language,
      });
      await frames(page);
      const result = await page.evaluate(() => ({
        mode: document.documentElement.dataset.theme,
        locale: document.documentElement.lang,
        meta: document.querySelector('meta[name="theme-color"]').content,
        surface:
          window.spoolDocumentPresentation.snapshot().palette.colors[
            "--surface"
          ],
      }));
      assert.equal(result.mode, theme);
      assert.equal(result.locale, language);
      assert.equal(result.meta, result.surface);
      assert.notEqual(
        result.meta.toUpperCase(),
        theme === "dark" ? "#1E1E1E" : "#F6F6F3",
      );
    }
    assert.deepEqual(errors, []);
  },
);
