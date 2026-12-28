import assert from "node:assert/strict";
import test from "node:test";
import { mkdir, rm } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { createScratch } from "../../tools/test-scratch.mjs";
import { parseThemeFile } from "../src/theme-file.ts";
import { translator } from "../src/i18n.ts";
import {
  compositeChannels,
  contrastRatioChannels,
} from "../src/palette-color.ts";

const chrome = process.env.CHROME_BIN;
const options = { skip: !chrome, timeout: 120000 };
const artifacts = fileURLToPath(
  new URL("../../build/artifacts/appearance-p5/", import.meta.url),
);
const settle = (page) =>
  page.evaluate(
    () =>
      new Promise((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(resolve)),
      ),
  );
async function start(t, legacyAPIs = false) {
  const server = await createTestViteServer(t, {
    configFile: fileURLToPath(
      new URL("../typography-preview.config.mjs", import.meta.url),
    ),
    server: { port: 0, strictPort: false, watch: null, hmr: false },
    optimizeDeps: {
      include: ["react", "react-dom", "react-dom/client", "react/jsx-runtime"],
    },
  });
  await server.listen();
  const profile = await createScratch("theme-editor-browser");
  let context;
  try {
    context = await chromium.launchPersistentContext(profile, {
      executablePath: chrome,
      headless: true,
      viewport: { width: 1280, height: 1000 },
    });
  } catch (error) {
    await rm(profile, { recursive: true, force: true });
    throw error;
  }
  t.after(async () => {
    try {
      await context.close();
    } finally {
      await rm(profile, { recursive: true, force: true });
    }
  });
  if (legacyAPIs) {
    await context.addInitScript(() => {
      // 这里只保存本测试私有 browser profile 的存储，不接触用户浏览器。
      window.syntheticThemeStorage = localStorage;
      Object.defineProperty(navigator, "locks", { value: undefined });
      Object.defineProperty(crypto, "randomUUID", { value: undefined });
    });
  }
  const page = await context.newPage();
  page.setDefaultTimeout(15000);
  const errors = [],
    api = [];
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("request", (request) => {
    if (new URL(request.url()).pathname.startsWith("/api/"))
      api.push(request.url());
  });
  await page.goto(
    new URL("/dev/personalization", server.resolvedUrls.local[0]).href,
  );
  await page.waitForFunction(() => !!window.spoolPersonalization?.library);
  await page.evaluate(() => {
    window.spoolPersonalization.setUI({ theme: "light", language: "en" });
    window.themeWrites = [];
    const write = localStorage.setItem.bind(localStorage);
    localStorage.setItem = (key, value) => {
      window.themeWrites.push({ key, value });
      write(key, value);
    };
  });
  await page
    .getByRole("button", { name: "Edit custom colors", exact: true })
    .waitFor();
  return { page, errors, api };
}
async function editor(page, locale = "en") {
  const t = translator(locale);
  await page
    .getByRole("button", { name: t("Edit custom colors"), exact: true })
    .click();
  const dialog = page.getByRole("dialog", {
    name: t("Edit custom colors"),
    exact: true,
  });
  await dialog.waitFor();
  return dialog;
}
async function upload(page, text, name = "theme.json") {
  await page.locator('input[type="file"]').setInputFiles({
    name,
    mimeType: "application/json",
    buffer: Buffer.from(text),
  });
}
const originalPalette = (page) =>
  page.evaluate(
    () =>
      window.spoolPersonalization.appearance.getSnapshot().preferences.palette,
  );
const writes = (page) => page.evaluate(() => window.themeWrites);
const check = (errors, api) => {
  assert.deepEqual(errors, []);
  assert.deepEqual(api, []);
};

test(
  "双变体草稿按帧预览而不落盘，取消与Esc不影响主题、字号或输入",
  options,
  async (t) => {
    const { page, errors, api } = await start(t);
    const input = page
      .locator(".personalization-preview-sample")
      .getByRole("textbox", { name: "Preview input" });
    await input.fill("keep input and selection");
    await input.evaluate((node) => {
      window.originalInput = node;
      node.setSelectionRange(2, 8);
    });
    const before = await originalPalette(page);
    const root = await page.evaluate(() =>
      getComputedStyle(document.documentElement).getPropertyValue("--surface"),
    );
    const dialog = await editor(page);
    await dialog
      .getByRole("textbox", { name: "Accent color", exact: true })
      .fill("#397257");
    await dialog
      .locator('input[type="color"]')
      .first()
      .evaluate((node) => {
        for (const value of ["#223344", "#334455", "#445566", "#556677"]) {
          node.value = value;
          node.dispatchEvent(new Event("input", { bubbles: true }));
        }
      });
    await settle(page);
    assert.deepEqual(await writes(page), []);
    assert.deepEqual(await originalPalette(page), before);
    assert.equal(
      await page.evaluate(() =>
        getComputedStyle(document.documentElement).getPropertyValue(
          "--surface",
        ),
      ),
      root,
    );
    const light = await dialog
      .locator('[data-theme-preview="light"]')
      .evaluate((node) => getComputedStyle(node).backgroundColor);
    const dark = await dialog
      .locator('[data-theme-preview="dark"]')
      .evaluate((node) => getComputedStyle(node).backgroundColor);
    assert.notEqual(light, dark);
    await dialog
      .getByRole("textbox", { name: "Accent color", exact: true })
      .fill("#12");
    await dialog
      .getByRole("button", { name: "Dark variant", exact: true })
      .click();
    assert.equal(
      await dialog
        .getByRole("button", { name: "Apply colors", exact: true })
        .isDisabled(),
      true,
    );
    await dialog
      .getByRole("button", { name: "Light variant", exact: true })
      .click();
    assert.equal(
      await dialog
        .getByRole("textbox", { name: "Accent color", exact: true })
        .inputValue(),
      "#12",
    );
    await dialog
      .getByRole("button", { name: "Cancel", exact: true })
      .last()
      .click();
    await editor(page);
    await page.keyboard.press("Escape");
    assert.equal(await page.getByRole("dialog").count(), 0);
    assert.equal(await input.inputValue(), "keep input and selection");
    assert.equal(
      await input.evaluate((node) => node === window.originalInput),
      true,
    );
    assert.deepEqual(await writes(page), []);
    check(errors, api);
  },
);

test(
  "局部亮暗预览重新解析真实文字墨色与代码模式，不继承文档的另一变体",
  options,
  async (t) => {
    const { page, errors, api } = await start(t);
    const dialog = await editor(page);
    for (const enhanced of [false, true]) {
      await page.emulateMedia({
        contrast: enhanced ? "more" : "no-preference",
      });
      await settle(page);
      const readings = await dialog
        .locator("[data-theme-preview]")
        .evaluateAll((nodes) => {
          const context = document
            .createElement("canvas")
            .getContext("2d", { willReadFrequently: true });
          const rgba = (color) => {
            context.clearRect(0, 0, 1, 1);
            context.fillStyle = color;
            context.fillRect(0, 0, 1, 1);
            return [...context.getImageData(0, 0, 1, 1).data].map(
              (byte) => byte / 255,
            );
          };
          return nodes.flatMap((preview) =>
            [
              ["body", ".assistant-text .markdown > p"],
              ["bubble", ".user-bubble p"],
              ["hint", ".composer-hint"],
              ["placeholder", "textarea", "::placeholder"],
              ["selected", ".nav-chat-title"],
            ].map(([role, selector, pseudo]) => {
              const target = preview.querySelector(selector);
              if (!target) throw new Error(`Missing preview ${role}`);
              const layers = [];
              for (let node = target; node; node = node.parentElement) {
                layers.push(rgba(getComputedStyle(node).backgroundColor));
              }
              return {
                mode: preview.dataset.themePreview,
                role,
                color: rgba(getComputedStyle(target, pseudo).color),
                layers,
              };
            }),
          );
        });
      for (const reading of readings) {
        const background = reading.layers.reduceRight(
          (surface, layer) => compositeChannels(layer, surface),
          [1, 1, 1, 1],
        );
        const ratio = contrastRatioChannels(reading.color, background);
        assert.ok(
          ratio >= (enhanced ? 7 : 4.5) - 0.02,
          `${reading.mode}/${reading.role}/${enhanced}: ${ratio}`,
        );
      }
    }
    const backgrounds = () =>
      dialog
        .locator("[data-theme-preview] .markdown-code-block pre")
        .evaluateAll((nodes) =>
          nodes.map((node) => getComputedStyle(node).backgroundColor),
        );
    const auto = await backgrounds();
    assert.equal(auto.length, 2);
    assert.notEqual(auto[0], auto[1]);
    await page.evaluate(() =>
      window.spoolPersonalization.appearance.update("code", {
        code_theme: "light",
      }),
    );
    await settle(page);
    const fixed = await backgrounds();
    assert.equal(fixed[0], fixed[1]);
    assert.equal(fixed[0], auto[0]);
    await mkdir(artifacts, { recursive: true });
    await dialog.screenshot({ path: artifacts + "editor-preview.png" });
    const savedWrites = await writes(page);
    assert.equal(savedWrites.length, 1);
    assert.ok(savedWrites[0].key.endsWith(".code"));
    assert.deepEqual(await originalPalette(page), { theme_style: "spool" });
    check(errors, api);
  },
);

test(
  "应用一次只提交配色，保存失败保留草稿，同组冲突须确认而其他组保持新值",
  options,
  async (t) => {
    const { page, errors, api } = await start(t);
    const dialog = await editor(page);
    await dialog
      .getByRole("textbox", { name: "Accent color", exact: true })
      .fill("#397257");
    await page.evaluate(async () => {
      await window.spoolPersonalization.typography.update("large");
      await window.spoolPersonalization.appearance.update("reading", {
        reading_font: "serif",
      });
      await window.spoolPersonalization.appearance.update("palette", {
        theme_style: "paper",
      });
      window.themeWrites = [];
    });
    await dialog
      .getByText(
        "Other windows changed these colors. Your draft is kept. Reload or confirm overwrite.",
        { exact: true },
      )
      .waitFor();
    await dialog
      .getByRole("button", { name: "Apply colors", exact: true })
      .click();
    assert.deepEqual(await writes(page), []);
    assert.equal((await originalPalette(page)).theme_style, "paper");
    await page.evaluate(() => {
      const write = localStorage.setItem.bind(localStorage);
      window.allowThemeWrite = false;
      localStorage.setItem = (key, value) => {
        if (!window.allowThemeWrite && key.endsWith(".palette"))
          throw new Error("synthetic storage failure");
        write(key, value);
      };
    });
    await dialog
      .getByRole("button", { name: "Confirm overwrite", exact: true })
      .click();
    await dialog
      .getByText("Could not apply colors. Your draft is kept. Try again.", {
        exact: true,
      })
      .waitFor();
    assert.equal(
      await dialog
        .getByRole("textbox", { name: "Accent color", exact: true })
        .inputValue(),
      "#397257",
    );
    await page.evaluate(() => {
      window.allowThemeWrite = true;
    });
    await dialog
      .getByRole("button", { name: "Confirm overwrite", exact: true })
      .click();
    await dialog.waitFor({ state: "detached" });
    assert.equal((await writes(page)).length, 1);
    assert.equal(
      (await originalPalette(page)).custom_colors.light.accent,
      "#397257",
    );
    const prefs = await page.evaluate(() => ({
      text: window.spoolPersonalization.typography.getSnapshot().textSize,
      font: window.spoolPersonalization.appearance.getSnapshot().preferences
        .reading.reading_font,
    }));
    assert.deepEqual(prefs, { text: "large", font: "serif" });
    check(errors, api);
  },
);

test(
  "三语 placeholder 变化重测同一个空输入，保留随后输入的草稿与选区",
  options,
  async (t) => {
    const { page, errors, api } = await start(t);
    const input = page.locator(".personalization-preview-sample textarea");
    await input.evaluate((node) => {
      window.placeholderInput = node;
      node.style.width = "380px";
      node.style.fontSize = "20px";
      node.style.lineHeight = "1.65";
    });
    await settle(page);
    const heights = [];
    for (const language of ["ja", "en", "zh-CN", "en"]) {
      await page.evaluate(
        (language) =>
          window.spoolPersonalization.setUI({ theme: "light", language }),
        language,
      );
      await settle(page);
      const result = await input.evaluate((node) => {
        const css = getComputedStyle(node);
        const line = parseFloat(css.lineHeight);
        const padding =
          parseFloat(css.paddingTop) + parseFloat(css.paddingBottom);
        const border =
          parseFloat(css.borderTopWidth) + parseFloat(css.borderBottomWidth);
        const probe = node.cloneNode(false);
        Object.assign(probe.style, {
          position: "absolute",
          visibility: "hidden",
          width: `${node.getBoundingClientRect().width}px`,
          height: "0px",
          minHeight: "0px",
          maxHeight: "none",
        });
        node.after(probe);
        try {
          return {
            same: node === window.placeholderInput,
            value: node.value,
            height: node.getBoundingClientRect().height,
            expected: Math.max(
              Math.ceil(line + padding + border),
              Math.min(
                probe.scrollHeight + border,
                Math.ceil(6 * line + padding + border),
              ),
            ),
          };
        } finally {
          probe.remove();
        }
      });
      assert.equal(result.same, true);
      assert.equal(result.value, "");
      assert.ok(
        Math.abs(result.height - result.expected) <= 1,
        `${language}: ${result.height} != ${result.expected}`,
      );
      heights.push(result.height);
    }
    assert.ok(new Set(heights).size > 1, "不同提示必须实际触发高度变化");
    await input.fill("Synthetic draft");
    await input.evaluate((node) => {
      node.focus();
      node.setSelectionRange(2, 8);
    });
    await page.evaluate(() =>
      window.spoolPersonalization.setUI({ theme: "light", language: "ja" }),
    );
    await settle(page);
    assert.deepEqual(
      await input.evaluate((node) => ({
        same: node === window.placeholderInput,
        value: node.value,
        selection: [node.selectionStart, node.selectionEnd],
        focused: document.activeElement === node,
      })),
      {
        same: true,
        value: "Synthetic draft",
        selection: [2, 8],
        focused: true,
      },
    );
    check(errors, api);
  },
);

test("主题名只约束另存，不阻断应用配色或确认覆盖", options, async (t) => {
  const { page, errors, api } = await start(t);
  for (const name of ["", "x".repeat(65)]) {
    const dialog = await editor(page);
    await dialog
      .getByRole("textbox", { name: "Theme name", exact: true })
      .fill(name);
    await dialog
      .getByRole("textbox", { name: "Accent color", exact: true })
      .fill("#397257");
    await page.evaluate(() => {
      window.themeWrites = [];
    });
    await dialog
      .getByRole("button", { name: "Save to library", exact: true })
      .click();
    await dialog
      .getByText(
        "Theme name must contain 1–64 characters and no control characters.",
        { exact: true },
      )
      .waitFor();
    assert.deepEqual(await writes(page), []);
    if (name) {
      await page.evaluate(async () => {
        await window.spoolPersonalization.appearance.update("palette", {
          theme_style: "paper",
        });
        window.themeWrites = [];
      });
      await dialog
        .getByRole("button", { name: "Confirm overwrite", exact: true })
        .click();
    } else {
      await dialog
        .getByRole("button", { name: "Apply colors", exact: true })
        .click();
    }
    await dialog.waitFor({ state: "detached" });
    assert.equal((await writes(page)).length, 1);
    assert.equal((await originalPalette(page)).theme_style, "custom");
    assert.equal(
      (await originalPalette(page)).custom_colors.light.accent,
      "#397257",
    );
    assert.equal(
      await page.evaluate(
        () => window.spoolPersonalization.library.getSnapshot().themes.length,
      ),
      0,
    );
  }
  check(errors, api);
});

test(
  "不合格深浅覆盖阻止提交，显式修正有预告且可撤销，增强对比度不可绕过",
  options,
  async (t) => {
    const { page, errors, api } = await start(t);
    await page.emulateMedia({ contrast: "more" });
    const dialog = await editor(page);
    await dialog.getByText("Advanced colors", { exact: true }).click();
    await dialog
      .getByRole("textbox", { name: "Primary text", exact: true })
      .fill("#FFFFFF");
    await dialog
      .getByRole("region", { name: "Readability conflicts" })
      .waitFor();
    assert.equal(
      await dialog
        .getByRole("button", { name: "Apply colors", exact: true })
        .isDisabled(),
      true,
    );
    await dialog
      .getByText("Correction removes these overrides:", { exact: false })
      .waitFor();
    await dialog
      .getByRole("button", { name: "Restore readable overrides", exact: true })
      .click();
    assert.equal(
      await dialog
        .getByRole("button", { name: "Apply colors", exact: true })
        .isDisabled(),
      false,
    );
    await dialog
      .getByRole("button", { name: "Undo correction", exact: true })
      .click();
    assert.equal(
      await dialog
        .getByRole("button", { name: "Apply colors", exact: true })
        .isDisabled(),
      true,
    );
    assert.deepEqual(await writes(page), []);
    await dialog
      .getByRole("button", { name: "Restore readable overrides", exact: true })
      .click();
    await dialog
      .getByRole("button", { name: "Dark variant", exact: true })
      .click();
    await dialog
      .getByRole("textbox", { name: "Primary text", exact: true })
      .fill("#000000");
    await settle(page);
    assert.equal(
      await dialog
        .getByRole("button", { name: "Apply colors", exact: true })
        .isDisabled(),
      true,
    );
    await mkdir(artifacts, { recursive: true });
    await dialog.screenshot({ path: artifacts + "editor-conflicts.png" });
    check(errors, api);
  },
);

test(
  "严格导入先预览，同名新建、复制、重命名和安全导出，活动删除确认后回退经典",
  options,
  async (t) => {
    const { page, errors, api } = await start(t);
    const json = JSON.stringify({
      version: 1,
      name: "Synthetic theme",
      base: "forest",
    });
    await upload(page, json);
    const dialog = page.getByRole("dialog", {
      name: "Edit custom colors",
      exact: true,
    });
    await dialog.waitFor();
    assert.equal((await writes(page)).length, 0);
    assert.deepEqual(await originalPalette(page), { theme_style: "spool" });
    await dialog
      .getByRole("button", { name: "Save to library", exact: true })
      .click();
    await dialog.waitFor({ state: "detached" });
    assert.equal((await originalPalette(page)).theme_style, "spool");
    await upload(page, json);
    await dialog
      .getByRole("button", { name: "Save to library", exact: true })
      .click();
    await dialog.waitFor({ state: "detached" });
    const rows = page.locator("[data-saved-theme]");
    assert.equal(await rows.count(), 2);
    await rows
      .first()
      .getByRole("button", { name: "Duplicate theme", exact: true })
      .click();
    await page.waitForFunction(
      () =>
        window.spoolPersonalization.library.getSnapshot().themes.length === 3,
    );
    await rows
      .first()
      .getByRole("button", { name: "Rename theme", exact: true })
      .click();
    const rename = page.getByRole("dialog", {
      name: "Rename theme",
      exact: true,
    });
    await rename
      .getByRole("textbox", { name: "Theme name" })
      .fill("Renamed theme");
    await rename.getByRole("button", { name: "Save", exact: true }).click();
    await rename.waitFor({ state: "detached" });
    const renamed = rows.filter({
      has: page.locator("strong", { hasText: "Renamed theme" }),
    });
    const download = page.waitForEvent("download");
    await renamed
      .getByRole("button", { name: "Export theme", exact: true })
      .click();
    const downloaded = await download;
    const text = await Bun.file(await downloaded.path()).text();
    assert.equal(parseThemeFile(text).name, "Renamed theme");
    assert.deepEqual(Object.keys(JSON.parse(text)).sort(), [
      "base",
      "name",
      "version",
    ]);
    await renamed
      .getByRole("button", { name: "Apply theme: Renamed theme", exact: true })
      .click();
    await page.waitForFunction(
      () =>
        !!window.spoolPersonalization.appearance.getSnapshot().preferences
          .palette.active_theme_id,
    );
    await page.getByText("Applied", { exact: true }).waitFor();
    await renamed
      .getByRole("button", { name: "Delete theme", exact: true })
      .click();
    const confirm = page.getByRole("dialog", {
      name: "Delete theme",
      exact: true,
    });
    await confirm
      .getByText(
        "Delete the active theme? The interface will return to classic colors.",
        { exact: true },
      )
      .waitFor();
    await confirm.getByRole("button", { name: "Cancel", exact: true }).click();
    assert.equal(await rows.count(), 3);
    await renamed
      .getByRole("button", { name: "Delete theme", exact: true })
      .click();
    await confirm
      .getByRole("button", { name: "Delete theme", exact: true })
      .click();
    await page.waitForFunction(
      () => window.spoolPersonalization.snapshot().palette.base === "spool",
    );
    assert.equal(await rows.count(), 2);
    check(errors, api);
  },
);

test(
  "保存主题失败后保留同一草稿和保存按钮并允许直接重试",
  options,
  async (t) => {
    const { page, errors, api } = await start(t);
    const dialog = await editor(page);
    await dialog
      .getByRole("textbox", { name: "Theme name", exact: true })
      .fill("Retry draft");
    await dialog
      .getByRole("textbox", { name: "Accent color", exact: true })
      .fill("#397257");
    await settle(page);
    await page.evaluate(() => {
      const write = localStorage.setItem.bind(localStorage);
      window.failThemeLibraryWrite = true;
      localStorage.setItem = (key, value) => {
        if (window.failThemeLibraryWrite && key.includes("theme-library"))
          throw new Error("synthetic library failure");
        write(key, value);
      };
    });
    const save = dialog.getByRole("button", {
      name: "Save to library",
      exact: true,
    });
    await save.click();
    await dialog
      .getByRole("alert")
      .filter({ hasText: "The theme library could not be saved." })
      .waitFor();
    assert.equal(await save.isEnabled(), true);
    assert.equal(
      await dialog
        .getByRole("textbox", { name: "Theme name", exact: true })
        .inputValue(),
      "Retry draft",
    );
    assert.equal(
      await dialog
        .getByRole("textbox", { name: "Accent color", exact: true })
        .inputValue(),
      "#397257",
    );
    await page.evaluate(() => {
      window.failThemeLibraryWrite = false;
    });
    await save.click();
    await dialog.waitFor({ state: "detached" });
    assert.equal(await page.locator("[data-saved-theme]").count(), 1);
    assert.deepEqual(await originalPalette(page), { theme_style: "spool" });
    check(errors, api);
  },
);

test(
  "缺少安全上下文新API时仍可新建，IndexedDB事务保证跨页同项修改互斥",
  options,
  async (t) => {
    const { page, errors, api } = await start(t, true);
    const other = await page.context().newPage();
    other.on("pageerror", (error) => errors.push(error.message));
    await other.goto(page.url());
    const prepare = async (target) =>
      target.evaluate(async () => {
        const { createThemeLibrary, browserThemeLibraryChannel } =
          await import("/src/theme-library.ts");
        const surface = new EventTarget();
        Object.assign(surface, {
          location: { pathname: "/synthetic-theme-locks/" },
          localStorage: window.syntheticThemeStorage,
          navigator,
          crypto,
          indexedDB,
          document,
        });
        window.fallbackLibrary = createThemeLibrary(
          browserThemeLibraryChannel(surface),
        );
        if (navigator.locks || crypto.randomUUID)
          throw new Error("Legacy fixture still has modern APIs");
      });
    await Promise.all([prepare(page), prepare(other)]);
    const record = await page.evaluate(() =>
      window.fallbackLibrary.create({
        version: 1,
        name: "Synthetic shared",
        base: "forest",
      }),
    );
    assert.match(record.id, /^[A-Za-z0-9_-]+$/);
    const results = await Promise.all([
      page.evaluate(async (id) => {
        try {
          await window.fallbackLibrary.rename(id, "One winner", 1);
          return "saved";
        } catch {
          return "conflict";
        }
      }, record.id),
      other.evaluate(async (id) => {
        try {
          await window.fallbackLibrary.remove(id, 1);
          return "saved";
        } catch {
          return "conflict";
        }
      }, record.id),
    ]);
    assert.deepEqual(results.sort(), ["conflict", "saved"]);
    for (const target of [page, other]) {
      await target.evaluate(() => window.fallbackLibrary.refresh());
    }
    const snapshots = await Promise.all(
      [page, other].map((target) =>
        target.evaluate(() => window.fallbackLibrary.getSnapshot()),
      ),
    );
    assert.deepEqual(snapshots[0].themes, snapshots[1].themes);
    assert.ok(
      snapshots[0].themes.length === 0 || snapshots[0].themes[0].revision === 2,
    );
    await Promise.all(
      [page, other].map((target) =>
        target.evaluate(() => window.fallbackLibrary.destroy()),
      ),
    );
    assert.deepEqual(await originalPalette(page), { theme_style: "spool" });
    check(errors, api);
  },
);

test(
  "恶意、重复键、超限与非法编码导入不落库也不自动应用",
  options,
  async (t) => {
    const { page, errors, api } = await start(t);
    for (const source of [
      '{"version":1,"name":"one","name":"two","base":"spool"}',
      '{"version":2,"name":"new","base":"spool"}',
      '{"version":1,"name":"url","base":"spool","script":"https://invalid.example"}',
      " ".repeat(65537),
    ]) {
      await upload(page, source);
      await page
        .getByText("The theme file is invalid or larger than 64 KiB.", {
          exact: true,
        })
        .waitFor();
      assert.equal(await page.getByRole("dialog").count(), 0);
    }
    await page.locator('input[type="file"]').setInputFiles({
      name: "bad.json",
      mimeType: "application/json",
      buffer: Buffer.from([0xff, 0xfe, 0xff]),
    });
    await settle(page);
    assert.deepEqual(await writes(page), []);
    assert.equal(await page.locator("[data-saved-theme]").count(), 0);
    assert.deepEqual(await originalPalette(page), { theme_style: "spool" });
    check(errors, api);
  },
);

test(
  "三语大字窄屏编辑器和强制色保持可读、可操作，取消按钮不受草稿换色影响",
  options,
  async (t) => {
    const { page, errors, api } = await start(t);
    await page.evaluate(() =>
      window.spoolPersonalization.typography.update("large"),
    );
    for (const [localeIndex, locale] of ["zh-CN", "en", "ja"].entries()) {
      const tx = translator(locale);
      await page.evaluate(
        (language) =>
          window.spoolPersonalization.setUI({ theme: "dark", language }),
        locale,
      );
      await settle(page);
      // 普通布局只保留三语代表宽度；原生缩放另测编辑器重排与操作。
      const width = localeIndex === 1 ? 1280 : 320;
      await page.setViewportSize({ width, height: 900 });
      const dialog = await editor(page, locale);
      await dialog.getByText(tx("Advanced colors"), { exact: true }).click();
      const geometry = await dialog.evaluate((node) => ({
        overflow: node.scrollWidth - node.clientWidth,
        buttons: [...node.querySelectorAll("button")]
          .filter((button) => button.checkVisibility())
          .map((button) => button.getBoundingClientRect().height),
      }));
      assert.ok(
        geometry.overflow <= 1,
        `${locale}/${width} overflow=${geometry.overflow}`,
      );
      assert.ok(geometry.buttons.every((height) => height >= 44));
      await dialog
        .getByRole("button", { name: tx("Cancel"), exact: true })
        .last()
        .click();
    }
    await page.emulateMedia({ forcedColors: "active" });
    const dialog = await editor(page, "ja");
    await mkdir(artifacts, { recursive: true });
    await dialog.screenshot({ path: artifacts + "editor-forced-colors.png" });
    await page.keyboard.press("Escape");
    assert.equal(await page.getByRole("dialog").count(), 0);
    check(errors, api);
  },
);
