import assert from "node:assert/strict";
import test from "node:test";
import { mkdir, rm } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import schema from "../../ui/appearance-settings.json";
import { translator } from "../src/i18n.ts";
import { createTestViteServer } from "./vite-fixture.mjs";
import { createScratch } from "../../tools/test-scratch.mjs";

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
async function start(t, nested = false) {
  const nestedEntry = "/personalization-review-test.tsx";
  const server = await createTestViteServer(t, {
    plugins: nested
      ? [
          {
            name: "personalization-nested-dialog-fixture",
            transformIndexHtml: (html) =>
              html.replace("/src/dev/typography-bootstrap.ts", nestedEntry),
            resolveId: (id) => (id === nestedEntry ? id : null),
            load: (id) =>
              id === nestedEntry
                ? `
        import React, {useState} from "react";
        import {createRoot} from "react-dom/client";
        import {AppearanceDialog} from "/src/appearance-dialog.tsx";
        import {appearancePreferences} from "/src/appearance.ts";
        import {typographyPreferences} from "/src/typography.ts";
        import {translator} from "/src/i18n.ts";
        import "/src/style.css";
        const stores = {
          appearance: appearancePreferences(),
          typography: typographyPreferences(),
        };
        window.spoolPersonalization = {...stores, setUI() {}};
        window.outerSettingsClosed = 0;
        function Fixture() {
          const [open, setOpen] = useState(true);
          return open ? <AppearanceDialog
            preferences={{theme: "light", language: "en"}} saving={false}
            version="synthetic" t={translator("en")} onChange={() => {}}
            onClose={() => {window.outerSettingsClosed++; setOpen(false);}}
          /> : null;
        }
        createRoot(document.getElementById("root")).render(<Fixture />);
      `
                : null,
          },
        ]
      : [],
    configFile: fileURLToPath(
      new URL("../typography-preview.config.mjs", import.meta.url),
    ),
    server: { port: 0, strictPort: false, watch: null, hmr: false },
    optimizeDeps: {
      include: ["react", "react-dom", "react-dom/client", "react/jsx-runtime"],
    },
  });
  await server.listen();
  const profile = await createScratch("personalization-settings-profile");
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
  const page = await context.newPage();
  page.setDefaultTimeout(15000);
  const errors = [];
  const api = [];
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("request", (request) => {
    if (new URL(request.url()).pathname.startsWith("/api/"))
      api.push(request.url());
  });
  await page.addInitScript(() => {
    // 只放入合成哨兵，确保独立预览不读取或覆盖持久化配置。
    localStorage.setItem("spool.typography.v1", '{"text_size":"small"}');
    localStorage.setItem(
      "spool.appearance.v1.palette",
      '{"version":1,"palette":{"theme_style":"paper"}}',
    );
  });
  await page.goto(
    new URL("/dev/personalization", server.resolvedUrls.local[0]).href,
  );
  await page.waitForFunction(() => !!window.spoolPersonalization);
  await page.evaluate(() =>
    window.spoolPersonalization.setUI({ theme: "light", language: "en" }),
  );
  await page
    .getByRole("heading", { name: "Personalization", exact: true })
    .waitFor();
  return { page, context, errors, api };
}
async function choose(page, field, value, locale = "en") {
  const group = schema.groups.find((group) =>
    group.fields.some((entry) => entry.id === field),
  );
  const setting = group
    ? group.fields.find((entry) => entry.id === field)
    : schema.textSize;
  const t = translator(locale);
  const row = page.locator(`[data-personalization-field="${field}"]`);
  if (group) {
    const details = page.locator("details").filter({ has: row });
    if (!(await details.evaluate((node) => node.open)))
      await details.locator("summary").click();
  }
  await row
    .getByRole("button", { name: t(setting.label), exact: true })
    .click();
  await page
    .getByRole("option", {
      name: t(setting.options.find((entry) => entry.value === value).label),
      exact: true,
    })
    .click();
  await page.waitForFunction(
    ({ group, field, value }) => {
      const stores = window.spoolPersonalization;
      return group
        ? stores.appearance.getSnapshot().status !== "pending" &&
            stores.appearance.getSnapshot().preferences[group][field] === value
        : stores.typography.getSnapshot().status !== "pending" &&
            stores.typography.getSnapshot().textSize === value;
    },
    { group: group?.id, field, value },
  );
  await settle(page);
}
async function confirmRestore(page) {
  await page
    .getByRole("button", { name: "Restore all personalization", exact: true })
    .click();
  const dialog = page.getByRole("dialog", {
    name: "Restore all personalization",
    exact: true,
  });
  await dialog
    .getByRole("button", { name: "Restore defaults", exact: true })
    .click();
  await page.waitForFunction(
    () =>
      window.spoolPersonalization.appearance.getSnapshot().status !== "pending",
  );
  await settle(page);
}
function check(errors, api) {
  assert.deepEqual(errors, []);
  assert.deepEqual(api, []);
}

test(
  "统一设置真实控件即时保存所有离散选项，换色保留草稿节点和字号，预览不碰持久化配置",
  options,
  async (t) => {
    const { page, context, errors, api } = await start(t);
    assert.equal(
      await page.evaluate(
        () => window.spoolPersonalization.typography.getSnapshot().textSize,
      ),
      "normal",
    );
    assert.equal(
      await page.evaluate(
        () => window.spoolPersonalization.snapshot().palette.base,
      ),
      "spool",
    );
    const input = page.getByRole("textbox", {
      name: "Preview input",
      exact: true,
    });
    await input.fill("synthetic draft to keep");
    await input.evaluate((node) => {
      window.previewInput = node;
      node.setSelectionRange(2, 8);
    });
    await page.evaluate(() =>
      window.spoolPersonalization.appearance.update("reading", {
        reading_width: "wide",
      }),
    );
    assert.equal(
      await page
        .locator('[data-personalization-field="reading_width"]')
        .count(),
      0,
    );
    assert.equal(
      await page
        .getByRole("button", { name: "Reading width", exact: true })
        .count(),
      0,
    );
    const readingSummary = page
      .locator("details")
      .filter({
        has: page.locator('[data-personalization-field="reading_font"]'),
      })
      .locator("summary");
    assert.doesNotMatch(await readingSummary.textContent(), /Wide/);
    await choose(page, "text_size", "large");
    for (const group of schema.groups)
      for (const field of group.fields.filter(
        (field) => field.enabled !== false,
      ))
        for (const option of field.options)
          await choose(page, field.id, option.value);
    assert.equal(
      await page.evaluate(
        () =>
          window.spoolPersonalization.appearance.getSnapshot().preferences
            .reading.reading_width,
      ),
      "wide",
      "修改其他可见设置保留旧宽度值",
    );
    assert.equal(await input.inputValue(), "synthetic draft to keep");
    assert.equal(
      await input.evaluate((node) => node === window.previewInput),
      true,
    );
    assert.equal(
      await page.evaluate(
        () => window.spoolPersonalization.typography.getSnapshot().textSize,
      ),
      "large",
    );
    assert.equal(
      await page.locator(".personalization-status").textContent(),
      "Personalization saved.",
    );
    const state = await context.storageState();
    const entries = state.origins.flatMap((origin) => origin.localStorage);
    assert.deepEqual(
      entries.map(({ name, value }) => [name, value]).sort(),
      [
        [
          "spool.appearance.v1.palette",
          '{"version":1,"palette":{"theme_style":"paper"}}',
        ],
        ["spool.typography.v1", '{"text_size":"small"}'],
      ].sort(),
    );
    await mkdir(artifacts, { recursive: true });
    await page.screenshot({
      path: artifacts + "settings-light.png",
      fullPage: true,
    });
    check(errors, api);
  },
);

test(
  "恢复全部先确认，取消和 Esc 不写入；部分失败可见且仅重试失败组",
  options,
  async (t) => {
    const { page, errors, api } = await start(t);
    await choose(page, "text_size", "large");
    await choose(page, "reading_font", "serif");
    await choose(page, "code_size", "larger");
    await page.evaluate(() => {
      window.personalizationWrites = [];
      window.failCodeWrite = true;
      const storage = localStorage,
        write = storage.setItem.bind(storage);
      storage.setItem = (key, value) => {
        window.personalizationWrites.push(key);
        if (window.failCodeWrite && key.endsWith(".code"))
          throw new Error("synthetic write failure");
        write(key, value);
      };
    });
    const restore = page.getByRole("button", {
      name: "Restore all personalization",
      exact: true,
    });
    await restore.click();
    await page
      .getByRole("dialog")
      .getByRole("button", { name: "Cancel", exact: true })
      .click();
    await restore.click();
    await page.keyboard.press("Escape");
    assert.equal(await page.getByRole("dialog").count(), 0);
    assert.deepEqual(
      await page.evaluate(() => window.personalizationWrites),
      [],
    );
    assert.equal(
      await page.evaluate(
        () => window.spoolPersonalization.typography.getSnapshot().textSize,
      ),
      "large",
    );
    await confirmRestore(page);
    await page
      .getByRole("alert")
      .filter({ hasText: "Code appearance" })
      .waitFor();
    assert.equal(
      await page.evaluate(
        () =>
          window.spoolPersonalization.appearance.getSnapshot().preferences.code
            .code_size,
      ),
      "larger",
    );
    assert.equal(
      await page.evaluate(
        () => window.spoolPersonalization.typography.getSnapshot().textSize,
      ),
      "normal",
    );
    await page.evaluate(async () => {
      window.failCodeWrite = false;
      // 模拟另一个设置来源在恢复结束后修改已成功的组。
      await window.spoolPersonalization.appearance.update("reading", {
        reading_font: "serif",
      });
      window.personalizationWrites = [];
    });
    await page.getByRole("button", { name: "Retry", exact: true }).click();
    await page.waitForFunction(() => {
      const snapshot = window.spoolPersonalization.appearance.getSnapshot();
      // 偏好先发布 pending 预览，再异步写盘；重试断言必须等真实保存结束。
      return (
        snapshot.status === "saved" &&
        snapshot.preferences.code.code_size === "inherit"
      );
    });
    assert.deepEqual(await page.evaluate(() => window.personalizationWrites), [
      "spool.appearance.v1.code",
    ]);
    assert.equal(
      await page.evaluate(
        () =>
          window.spoolPersonalization.appearance.getSnapshot().preferences
            .reading.reading_font,
      ),
      "serif",
    );
    check(errors, api);
  },
);

test(
  "未来组只读不阻塞其他组，存储禁用显示仅本页而非保存成功",
  options,
  async (t) => {
    const { page, errors, api } = await start(t);
    const future = '{"version":8,"reading":{"future":"retained"}}';
    await page.evaluate((future) => {
      localStorage.setItem("spool.appearance.v1.reading", future);
      window.spoolPersonalization.appearance.refresh();
    }, future);
    const reading = page.locator("details").filter({
      has: page.locator('[data-personalization-field="reading_font"]'),
    });
    await reading.locator("summary").click();
    assert.equal(
      await reading
        .getByRole("button", { name: "Reading font", exact: true })
        .isDisabled(),
      true,
    );
    await reading
      .getByText(
        "These preferences were saved by a newer version and are read-only here.",
        { exact: true },
      )
      .waitFor();
    await choose(page, "code_size", "larger");
    assert.equal(
      await page.evaluate(() =>
        localStorage.getItem("spool.appearance.v1.reading"),
      ),
      future,
    );
    await page.evaluate(() => {
      const unavailable = () => {
        throw new Error("synthetic storage unavailable");
      };
      localStorage.getItem = unavailable;
      localStorage.setItem = unavailable;
      window.spoolPersonalization.appearance.refresh();
      window.spoolPersonalization.typography.refresh();
    });
    await choose(page, "text_size", "large");
    await page
      .getByText(
        "These preferences are only available on this page and will not survive a reload.",
        { exact: true },
      )
      .waitFor();
    await confirmRestore(page);
    await page
      .getByText(
        "These preferences are only available on this page and will not survive a reload.",
        { exact: true },
      )
      .waitFor();
    assert.equal(
      await page.getByText("Personalization saved.", { exact: true }).count(),
      0,
    );
    check(errors, api);
  },
);

test("嵌套恢复确认的 Esc 只关闭确认框，不关闭原设置", options, async (t) => {
  const { page, errors, api } = await start(t, true);
  await page
    .getByRole("button", { name: "Restore all personalization", exact: true })
    .click();
  await page
    .getByRole("dialog", { name: "Restore all personalization", exact: true })
    .waitFor();
  await page.keyboard.press("Escape");
  assert.equal(
    await page
      .getByRole("dialog", { name: "Restore all personalization", exact: true })
      .count(),
    0,
  );
  assert.equal(
    await page
      .getByRole("dialog", { name: "Appearance and language", exact: true })
      .count(),
    1,
  );
  assert.equal(await page.evaluate(() => window.outerSettingsClosed), 0);
  check(errors, api);
});

test(
  "异步保存后保留设置键盘焦点，菜单选项也满足触控尺寸",
  options,
  async (t) => {
    const { page, errors, api } = await start(t);
    await choose(page, "text_size", "small");
    await choose(page, "density", "compact");
    await page.evaluate(() => {
      const store = window.spoolPersonalization.typography;
      const update = store.update;
      store.update = async (value) => {
        await new Promise((resolve) => setTimeout(resolve, 100));
        return update(value);
      };
    });
    const trigger = page.locator(
      '[data-personalization-field="text_size"] .custom-select-trigger',
    );
    await trigger.focus();
    await page.keyboard.press("Enter");
    const heights = await page
      .getByRole("option")
      .evaluateAll((nodes) =>
        nodes.map((node) => node.getBoundingClientRect().height),
      );
    assert.ok(
      heights.length && heights.every((height) => height >= 44),
      JSON.stringify(heights),
    );
    await page.keyboard.press("End");
    await page.keyboard.press("Enter");
    await page.waitForFunction(
      () =>
        window.spoolPersonalization.typography.getSnapshot().textSize ===
        "large",
    );
    await settle(page);
    assert.equal(
      await trigger.evaluate((node) => node === document.activeElement),
      true,
    );
    await page.keyboard.press("Tab");
    assert.equal(
      await page
        .getByRole("button", { name: "Restore text size", exact: true })
        .evaluate((node) => node === document.activeElement),
      true,
    );
    check(errors, api);
  },
);

test("三语窄屏大字重排、键盘焦点和强制色设置保持可用", options, async (t) => {
  const { page, errors, api } = await start(t);
  for (const locale of ["zh-CN", "en", "ja"]) {
    await page.evaluate(
      (language) =>
        window.spoolPersonalization.setUI({ theme: "dark", language }),
      locale,
    );
    await settle(page);
    await choose(page, "text_size", "large", locale);
    await choose(page, "density", "compact", locale);
    await choose(page, "reading_spacing", "relaxed", locale);
    // 中间宽度在原生缩放测试覆盖；此处保留最窄和宽屏边界。
    for (const width of [320, 1280]) {
      await page.setViewportSize({ width, height: 1000 });
      for (const details of await page.locator("details").all())
        if (!(await details.evaluate((node) => node.open)))
          await details.locator("summary").click();
      await settle(page);
      const layout = await page
        .locator(".personalization-settings")
        .evaluate((node) => ({
          overflow: document.documentElement.scrollWidth - innerWidth,
          buttons: [...node.querySelectorAll("button")]
            .filter((button) => button.checkVisibility())
            .map((button) => ({
              height: button.getBoundingClientRect().height,
              width: button.getBoundingClientRect().width,
            })),
        }));
      assert.ok(layout.overflow <= 1, `${locale}/${width}: ${layout.overflow}`);
      assert.ok(
        layout.buttons.every(
          ({ height, width }) => height >= 44 && width >= 44,
        ),
      );
    }
  }
  await page.emulateMedia({ forcedColors: "active", reducedMotion: "reduce" });
  await page.setViewportSize({ width: 640, height: 1000 });
  const textSize = page.locator(
    '[data-personalization-field="text_size"] .custom-select-trigger',
  );
  await textSize.focus();
  await page.keyboard.press("Enter");
  await page.keyboard.press("Home");
  await page.keyboard.press("Enter");
  assert.equal(
    await page.evaluate(
      () => window.spoolPersonalization.typography.getSnapshot().textSize,
    ),
    "small",
  );
  await page.keyboard.press("Tab");
  const focus = await page.evaluate(() => ({
    visible: document.activeElement.matches(":focus-visible"),
    width: parseFloat(getComputedStyle(document.activeElement).outlineWidth),
  }));
  assert.ok(focus.visible && focus.width >= 2);
  await settle(page);
  const bubble = await page.locator(".user-bubble").evaluate((node) => {
    const content = node.querySelector(".user-bubble-content");
    return {
      height: content.scrollHeight,
      line: parseFloat(getComputedStyle(content).lineHeight),
      toggle: !!node.querySelector(".user-message-toggle"),
    };
  });
  assert.equal(bubble.toggle, false, JSON.stringify(bubble));
  await mkdir(artifacts, { recursive: true });
  await page.screenshot({
    path: artifacts + "settings-forced-colors.png",
    fullPage: true,
  });
  check(errors, api);
});
