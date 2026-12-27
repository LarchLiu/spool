import assert from "node:assert/strict";
import test from "node:test";
import { rm } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { createScratch } from "../../tools/test-scratch.mjs";

const chrome = process.env.CHROME_BIN;

test(
  "小窗口换色后，正式字号菜单滚动到最后一项仍可鼠标选择",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    const server = await createTestViteServer(t, {
      configFile: fileURLToPath(
        new URL("../typography-preview.config.mjs", import.meta.url),
      ),
      server: { port: 0, strictPort: false, watch: null, hmr: false },
      optimizeDeps: {
        include: [
          "react",
          "react-dom",
          "react-dom/client",
          "react/jsx-runtime",
        ],
      },
    });
    await server.listen();
    const profile = await createScratch("custom-select-profile");
    let context;
    try {
      context = await chromium.launchPersistentContext(profile, {
        executablePath: chrome,
        headless: process.env.SPOOL_CUSTOM_SELECT_HEADFUL !== "1",
        viewport: { width: 800, height: 600 },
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
    const page = await context.newPage();
    page.setDefaultTimeout(15000);
    const errors = [],
      api = [];
    page.on("pageerror", (error) => errors.push(error.message));
    page.on("request", (request) => {
      if (new URL(request.url()).pathname.startsWith("/api/"))
        api.push(request.url());
    });
    for (const viewport of [
      { width: 800, height: 600 },
      { width: 320, height: 360 },
    ]) {
      await page.setViewportSize(viewport);
      await page.goto(
        new URL("/dev/personalization", server.resolvedUrls.local[0]).href,
      );
      await page.waitForFunction(() => !!window.spoolPersonalization);
      await page.evaluate(() =>
        window.spoolPersonalization.setUI({ theme: "light", language: "en" }),
      );
      // 从下方草稿返回设置，走正式换色保存和焦点恢复，而非直接调用 store。
      const input = page.locator(".personalization-preview-sample textarea");
      await input.fill("Synthetic select draft");
      const palette = page.locator(
        '[data-personalization-field="theme_style"]',
      );
      await palette
        .getByRole("button", { name: "Theme style", exact: true })
        .click();
      await page.getByRole("option", { name: "Forest", exact: true }).click();
      await page.waitForFunction(() => {
        const store = window.spoolPersonalization.appearance.getSnapshot();
        return (
          store.status !== "pending" &&
          store.preferences.palette.theme_style === "forest"
        );
      });
      const trigger = page.locator(
        '[data-personalization-field="text_size"] .custom-select-trigger',
      );
      await trigger.click();
      const list = page.getByRole("listbox", {
        name: "Text size",
        exact: true,
      });
      assert.equal(await trigger.getAttribute("aria-expanded"), "true");
      assert.equal(
        await list.evaluate((node) => node.scrollHeight > node.clientHeight),
        true,
        "必须实际覆盖末项需要滚动的正式菜单",
      );
      const large = list.getByRole("option", {
        name: "Large text",
        exact: true,
      });
      await large.scrollIntoViewIfNeeded();
      assert.equal(
        await trigger.getAttribute("aria-expanded"),
        "true",
        "滚动末项不能关闭菜单",
      );
      await large.click();
      await page.waitForFunction(() => {
        const store = window.spoolPersonalization.typography.getSnapshot();
        return store.status !== "pending" && store.textSize === "large";
      });
      assert.equal(await trigger.getAttribute("aria-expanded"), "false");
      assert.equal(await page.getByRole("listbox").count(), 0);
      assert.equal(await trigger.innerText(), "Large text");
      assert.equal(await input.inputValue(), "Synthetic select draft");
    }
    assert.deepEqual(errors, []);
    assert.deepEqual(api, []);
  },
);
