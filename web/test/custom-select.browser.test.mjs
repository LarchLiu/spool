import assert from "node:assert/strict";
import test from "node:test";
import { rm } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { createScratch } from "../../tools/test-scratch.mjs";

const chrome = process.env.CHROME_BIN;

async function start(t, viewport) {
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
  const profile = await createScratch("custom-select-profile");
  let context;
  try {
    context = await chromium.launchPersistentContext(profile, {
      executablePath: chrome,
      headless: process.env.SPOOL_CUSTOM_SELECT_HEADFUL !== "1",
      viewport,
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
  return { page, context, origin: server.resolvedUrls.local[0] };
}

test(
  "小窗口换色后，正式字号菜单滚动到最后一项仍可鼠标选择",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    const { page, origin } = await start(t, { width: 800, height: 600 });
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
      await page.goto(new URL("/dev/personalization", origin).href);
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

test(
  "字号菜单边缘与真实滚轮操作不会在选择前移除选项",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    const { page, origin } = await start(t, { width: 320, height: 360 });
    await page.goto(new URL("/dev/personalization", origin).href);
    await page.waitForFunction(() => !!window.spoolPersonalization);
    await page.evaluate(() => {
      window.spoolPersonalization.setUI({ theme: "light", language: "en" });
      window.selectEvents = [];
      const target = (node) =>
        node instanceof Element
          ? node.closest('[role="option"]')?.getAttribute("data-value") ||
            node.tagName
          : null;
      for (const type of [
        "pointerdown",
        "pointerup",
        "click",
        "focusin",
        "focusout",
      ])
        document.addEventListener(
          type,
          (event) =>
            window.selectEvents.push({
              type,
              target: target(event.target),
              related: target(event.relatedTarget),
              focused: document.hasFocus(),
              menu: !!document.querySelector('[role="listbox"]'),
            }),
          true,
        );
    });
    const trigger = page.locator(
      '[data-personalization-field="text_size"] .custom-select-trigger',
    );
    await trigger.click();
    const list = page.getByRole("listbox", { name: "Text size", exact: true });
    const bounds = await list.boundingBox();
    assert.ok(bounds);
    // 点击菜单自身的内边距，而非选项或外侧，不能使下一次选项点击失效。
    await page.mouse.click(bounds.x + 2, bounds.y + bounds.height / 2);
    assert.equal(
      await trigger.getAttribute("aria-expanded"),
      "true",
      JSON.stringify(await page.evaluate(() => window.selectEvents)),
    );
    await page.mouse.move(
      bounds.x + bounds.width / 2,
      bounds.y + bounds.height / 2,
    );
    await page.mouse.wheel(0, 400);
    const large = list.getByRole("option", { name: "Large text", exact: true });
    await page.waitForFunction(() => {
      const list = document.querySelector('[role="listbox"]');
      return list && list.scrollTop > 0;
    });
    assert.equal(await trigger.getAttribute("aria-expanded"), "true");
    await large.click();
    await page.waitForFunction(() => {
      const store = window.spoolPersonalization.typography.getSnapshot();
      return store.status !== "pending" && store.textSize === "large";
    });
    assert.equal(await trigger.getAttribute("aria-expanded"), "false");
    await trigger.click();
    const nextBounds = await list.boundingBox();
    await page.mouse.click(
      nextBounds.x + 2,
      nextBounds.y + nextBounds.height / 2,
    );
    assert.equal(
      await list.evaluate((node) => node === document.activeElement),
      true,
    );
    await page.keyboard.press("End");
    await page.keyboard.press("Enter");
    assert.equal(await trigger.getAttribute("aria-expanded"), "false");
    assert.equal(
      await trigger.evaluate((node) => node === document.activeElement),
      true,
    );
    await trigger.click();
    await page.keyboard.press("Tab");
    assert.equal(await trigger.getAttribute("aria-expanded"), "false");
    assert.equal(await list.count(), 0);
    await trigger.click();
    const theme = page.locator(
      '[data-personalization-field="theme_style"] .custom-select-trigger',
    );
    await theme.click();
    assert.equal(await trigger.getAttribute("aria-expanded"), "false");
    assert.equal(await list.count(), 0);
    await page.keyboard.press("Escape");
    assert.equal(
      await theme.evaluate((node) => node === document.activeElement),
      true,
    );
  },
);
