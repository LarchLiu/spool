import assert from "node:assert/strict";
import test from "node:test";
import { mkdir, writeFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { classicPalette } from "../src/generated/palette.ts";
import { resolvePaletteColors } from "../src/palette-audit.ts";
import { parseColor } from "../src/palette-color.ts";

const chrome = process.env.CHROME_BIN;
test(
  "P4：正式 CSS 导入保持经典色板、alpha、focus 派生与系统暗色首屏，无输入或度量重建",
  { skip: !chrome, timeout: 60000 },
  async (t) => {
    requireRunTemp();
    const server = await createTestViteServer(t, {
      root: fileURLToPath(new URL("..", import.meta.url)),
      configFile: false,
      appType: "custom",
      server: { host: "127.0.0.1", port: 0 },
      plugins: [
        {
          name: "palette-fixture",
          configureServer(server) {
            server.middlewares.use(async (request, response, next) => {
              if (
                new URL(request.url, "http://localhost").pathname !==
                "/palette-fixture"
              )
                return next();
              const html = await server.transformIndexHtml(
                request.url,
                `<!doctype html><html data-text-size="normal"><head><meta charset="utf-8"><link rel="stylesheet" href="/src/style.css"></head><body><label>Draft<textarea aria-label="Draft">Keep 中文・日本語 draft</textarea></label><button>Action</button><div id="probe">Color sample</div></body></html>`,
              );
              response.setHeader("Content-Type", "text/html; charset=utf-8");
              response.end(html);
            });
          },
        },
      ],
    });
    await server.listen();
    const browser = await chromium.launch({
      executablePath: chrome,
      headless: true,
    });
    t.after(() => browser.close());
    const page = await browser.newPage({
      locale: "en-US",
      viewport: { width: 600, height: 360 },
    });
    const errors = [],
      requests = [];
    page.on("pageerror", (error) => errors.push(error.message));
    page.on("request", (request) => {
      if (new URL(request.url()).pathname.startsWith("/api/"))
        requests.push(request.url());
    });
    await page.goto(`${server.resolvedUrls.local[0]}palette-fixture`);
    const initial = await page
      .getByRole("textbox", { name: "Draft" })
      .evaluate((input) => {
        window.paletteDraft = input;
        input.focus();
        input.setSelectionRange(2, 8);
        return {
          font: getComputedStyle(input).fontSize,
          line: getComputedStyle(input).lineHeight,
          height: input.getBoundingClientRect().height,
        };
      });
    const reports = [];
    for (const mode of ["light", "dark"]) {
      const expected = resolvePaletteColors(classicPalette[mode]);
      const actual = await page.evaluate(
        ({ mode, names }) => {
          document.documentElement.dataset.theme = mode;
          const probe = document.getElementById("probe"),
            context = document.createElement("canvas").getContext("2d");
          const colors = {};
          for (const name of names) {
            probe.style.backgroundColor = `var(${name})`;
            context.clearRect(0, 0, 1, 1);
            context.fillStyle = getComputedStyle(probe).backgroundColor;
            context.fillRect(0, 0, 1, 1);
            colors[name] = Array.from(context.getImageData(0, 0, 1, 1).data);
          }
          const input = document.querySelector("textarea");
          return {
            colors,
            body: {
              color: getComputedStyle(document.body).color,
              background: getComputedStyle(document.documentElement)
                .backgroundColor,
            },
            same: input === window.paletteDraft,
            selection: [input.selectionStart, input.selectionEnd],
            value: input.value,
            font: getComputedStyle(input).fontSize,
            line: getComputedStyle(input).lineHeight,
            height: input.getBoundingClientRect().height,
          };
        },
        { mode, names: Object.keys(expected) },
      );
      for (const [name, value] of Object.entries(expected)) {
        const channels = parseColor(value).map((channel) =>
          Math.floor(channel * 255 + 0.5),
        );
        // Canvas 会对含 alpha 的色值预乘再反预乘，8 位量化最多相差一个通道单位。
        actual.colors[name].forEach((channel, index) =>
          assert.ok(
            Math.abs(channel - channels[index]) <= 1,
            `${mode}/${name}/${index}: ${channel} vs ${channels[index]}`,
          ),
        );
      }
      assert.equal(actual.same, true);
      assert.deepEqual(actual.selection, [2, 8]);
      assert.equal(actual.value, "Keep 中文・日本語 draft");
      assert.equal(actual.font, initial.font);
      assert.equal(actual.line, initial.line);
      assert.equal(actual.height, initial.height);
      assert.equal(
        actual.body.background,
        mode === "light" ? "rgb(255, 255, 255)" : "rgb(36, 36, 35)",
      );
      assert.equal(
        actual.body.color,
        mode === "light" ? "rgb(48, 51, 46)" : "rgb(208, 208, 206)",
      );
      reports.push({ mode, ...actual });
    }
    await page.emulateMedia({ colorScheme: "dark" });
    const system = await page.evaluate(() => {
      delete document.documentElement.dataset.theme;
      const style = getComputedStyle(document.documentElement);
      return {
        color: style.color,
        background: style.backgroundColor,
        scheme: style.colorScheme,
      };
    });
    assert.deepEqual(system, {
      color: "rgb(208, 208, 206)",
      background: "rgb(36, 36, 35)",
      scheme: "dark",
    });
    assert.deepEqual(errors, []);
    assert.deepEqual(requests, []);
    const artifacts = fileURLToPath(
      new URL("../../build/artifacts/appearance-p4/", import.meta.url),
    );
    await mkdir(artifacts, { recursive: true });
    await writeFile(
      `${artifacts}/browser-palette.json`,
      JSON.stringify({ reports, system, errors, requests }, null, 2) + "\n",
    );
    await page.screenshot({ path: `${artifacts}/classic-system-dark.png` });
  },
);

test(
  "P4：开发审计展示真实冲突与建议，切换检查模式不写偏好或替换输入",
  { skip: !chrome, timeout: 60000 },
  async (t) => {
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
    const page = await browser.newPage({
      locale: "en-US",
      viewport: { width: 1280, height: 900 },
    });
    await page.addInitScript(() => {
      window.paletteOriginalStorage = localStorage;
    });
    const errors = [];
    page.on("pageerror", (error) => errors.push(error.message));
    await page.goto(
      `${server.resolvedUrls.local[0]}dev/typography?configuration=candidate`,
    );
    const editor = page.getByRole("textbox", {
      name: "合成多行草稿",
      exact: true,
    });
    await editor.fill("保留中文・日本語 draft");
    await editor.evaluate((input) => {
      window.paletteOriginalEditor = input;
      input.setSelectionRange(2, 8);
    });
    const audit = page.locator('details[aria-label="P4 经典色板可读性审计"]');
    await audit.locator("summary").click();
    assert.equal(await audit.locator("tbody tr").count(), 35);
    assert.match(await audit.locator("tbody").innerText(), /待校准；建议前景/);
    await audit
      .getByRole("combobox", { name: "审计变体" })
      .selectOption("dark");
    await audit.getByRole("checkbox", { name: "按增强文字对比度审计" }).check();
    assert.match(await audit.locator("tbody").innerText(), /7:1/);
    const retained = await editor.evaluate((input) => ({
      same: input === window.paletteOriginalEditor,
      value: input.value,
      selection: [input.selectionStart, input.selectionEnd],
      storage: window.paletteOriginalStorage.length,
    }));
    assert.deepEqual(retained, {
      same: true,
      value: "保留中文・日本語 draft",
      selection: [2, 8],
      storage: 0,
    });
    assert.deepEqual(errors, []);
    const artifacts = fileURLToPath(
      new URL("../../build/artifacts/appearance-p4/", import.meta.url),
    );
    await mkdir(artifacts, { recursive: true });
    await page.screenshot({ path: `${artifacts}/audit-preview.png` });
  },
);
