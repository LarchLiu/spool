import assert from "node:assert/strict";
import test from "node:test";
import { mkdir, rm, writeFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { translator } from "../src/i18n.ts";
import { createTestViteServer } from "./vite-fixture.mjs";
import { createScratch } from "../../tools/test-scratch.mjs";

const chrome = process.env.CHROME_BIN;
const options = { skip: !chrome, timeout: 180000 };
const artifacts = fileURLToPath(
  new URL("../../build/artifacts/p5-accessibility/", import.meta.url),
);
const settle = (page) =>
  page.evaluate(
    () =>
      new Promise((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(resolve)),
      ),
  );

async function start(t) {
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
  const profile = await createScratch("p5-accessibility-profile");
  let context;
  try {
    context = await chromium.launchPersistentContext(profile, {
      executablePath: chrome,
      headless: true,
      viewport: { width: 1280, height: 960 },
      locale: "en-US",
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
      api.push(new URL(request.url()).pathname);
  });
  await page.goto(
    new URL("/dev/personalization", server.resolvedUrls.local[0]).href,
  );
  await page.waitForFunction(() => !!window.spoolPersonalization?.library);
  await mkdir(artifacts, { recursive: true });
  return { page, context, errors, api };
}

async function chooseWithKeyboard(page, field, keys, expected) {
  const trigger = page.locator(
    `[data-personalization-field="${field}"] .custom-select-trigger`,
  );
  await trigger.scrollIntoViewIfNeeded();
  await trigger.focus();
  await page.keyboard.press("Enter");
  assert.equal(await trigger.getAttribute("aria-expanded"), "true");
  for (const key of keys) await page.keyboard.press(key);
  await page.keyboard.press("Enter");
  await page.waitForFunction(
    ({ field, expected }) => {
      const stores = window.spoolPersonalization;
      return field === "text_size"
        ? stores.typography.getSnapshot().status !== "pending" &&
            stores.typography.getSnapshot().textSize === expected
        : stores.appearance.getSnapshot().status !== "pending" &&
            stores.appearance.getSnapshot().preferences.palette.theme_style ===
              expected;
    },
    { field, expected },
  );
  await settle(page);
  assert.equal(await trigger.getAttribute("aria-expanded"), "false");
  assert.equal(
    await trigger.evaluate((node) => node === document.activeElement),
    true,
  );
}

async function chooseTextSizeWithMouse(page, tx) {
  const trigger = page.locator(
    '[data-personalization-field="text_size"] .custom-select-trigger',
  );
  for (const [value, label] of [
    ["normal", "Normal"],
    ["large", "Large text"],
  ]) {
    await trigger.click();
    const option = page.getByRole("option", { name: tx(label), exact: true });
    await option.scrollIntoViewIfNeeded();
    assert.equal(await trigger.getAttribute("aria-expanded"), "true");
    await option.click();
    await page.waitForFunction((value) => {
      const snapshot = window.spoolPersonalization.typography.getSnapshot();
      return snapshot.status !== "pending" && snapshot.textSize === value;
    }, value);
    await settle(page);
    assert.equal(await trigger.getAttribute("aria-expanded"), "false");
  }
}

async function inputState(input) {
  return input.evaluate((node) => ({
    same: node === window.p5AccessibilityInput,
    value: node.value,
    selection: [node.selectionStart, node.selectionEnd],
  }));
}

async function editorGeometry(dialog) {
  return dialog.evaluate((node) => {
    const rect = node.getBoundingClientRect();
    return {
      viewport: { width: innerWidth, height: innerHeight },
      bounds: {
        left: rect.left,
        top: rect.top,
        right: rect.right,
        bottom: rect.bottom,
      },
      overflow: node.scrollWidth - node.clientWidth,
      buttons: [...node.querySelectorAll("button")]
        .filter((button) => button.checkVisibility())
        .map((button) => {
          const box = button.getBoundingClientRect();
          return { width: box.width, height: box.height };
        }),
    };
  });
}

async function assertReachable(locator) {
  await locator.scrollIntoViewIfNeeded();
  const actual = await locator.evaluate((node) => {
    const box = node.getBoundingClientRect();
    const x = box.x + box.width / 2,
      y = box.y + box.height / 2;
    const hit = document.elementFromPoint(x, y);
    return {
      visible:
        node.checkVisibility() &&
        box.top >= -1 &&
        box.bottom <= innerHeight + 1,
      hit: !!hit && (node === hit || node.contains(hit)),
      width: box.width,
      height: box.height,
    };
  });
  assert.ok(
    actual.visible && actual.hit && actual.width >= 44 && actual.height >= 44,
    JSON.stringify(actual),
  );
}

async function captureViewport(page, path) {
  // 原生页面缩放后 Playwright 的裁切坐标可能偏移；直接采集当前实际视口。
  const session = await page.context().newCDPSession(page);
  try {
    // 只重置模态框背后的合成文档滚动，不改变框内滚动或焦点。
    // 非零页面偏移与原生缩放叠加时，Chrome 的截图裁切会错移顶层 dialog。
    await page.evaluate(() => scrollTo(0, 0));
    await settle(page);
    const viewport = await page.evaluate(() => ({
      x: visualViewport.pageLeft,
      y: visualViewport.pageTop,
      width: innerWidth,
      height: innerHeight,
      dpr: devicePixelRatio,
    }));
    assert.equal(viewport.x, 0);
    assert.equal(viewport.y, 0);
    const { visualViewport: dip } = await session.send("Page.getLayoutMetrics");
    const { data } = await session.send("Page.captureScreenshot", {
      format: "png",
      fromSurface: true,
      captureBeyondViewport: true,
      clip: {
        x: 0,
        y: 0,
        width: dip.clientWidth,
        height: dip.clientHeight,
        scale: 1,
      },
    });
    const image = Buffer.from(data, "base64");
    const size = {
      width: image.readUInt32BE(16),
      height: image.readUInt32BE(20),
    };
    assert.ok(
      Math.abs(size.width - viewport.width * viewport.dpr) <= 2 &&
        Math.abs(size.height - viewport.height * viewport.dpr) <= 2,
      JSON.stringify({ size, viewport }),
    );
    await writeFile(path, image);
  } finally {
    await session.detach();
  }
}

async function checkModalTabCycle(page, dialog) {
  const visited = new Set();
  let completed = false,
    browserChromeStops = 0,
    dialogRootStops = 0;
  for (let index = 0; index < 100; index++) {
    const focus = await dialog.evaluate((node) => {
      const active = document.activeElement;
      const controls = [
        ...node.querySelectorAll(
          "button,input,textarea,select,summary,a[href]",
        ),
      ];
      const style = getComputedStyle(active);
      return {
        inside: node.contains(active),
        element: active.tagName,
        documentFocused: document.hasFocus(),
        modal: node.matches(":modal"),
        index: controls.indexOf(active),
        visible: active.matches(":focus-visible"),
        outline: parseFloat(style.outlineWidth),
        outlineStyle: style.outlineStyle,
        textEntry: !active.readOnly && (active.matches("textarea") || (active.matches("input") && ["text", "search", "email", "url", "tel", "password", "number"].includes(active.type))),
        caret: style.caretColor,
      };
    });
    // 原生模态框仍允许进入浏览器工具栏；这时文档失焦且 activeElement 为 BODY。
    // 不将浏览器 chrome 当成页面焦点逃逸，页面内的背景控件仍必须不可达。
    if (
      !focus.inside &&
      focus.element === "BODY" &&
      !focus.documentFocused &&
      focus.modal
    ) {
      browserChromeStops++;
      assert.ok(browserChromeStops <= 5, "键盘必须能从浏览器工具栏返回模态框");
      await page.keyboard.press("Tab");
      continue;
    }
    // 从浏览器工具栏返回时，Chrome 可先聚焦原生 dialog 根节点，再进入其控件。
    if (focus.inside && focus.element === "DIALOG" && focus.index === -1) {
      assert.ok(focus.documentFocused && focus.modal);
      dialogRootStops++;
      assert.ok(dialogRootStops <= 5, "键盘必须能从模态框根节点进入控件");
      await page.keyboard.press("Tab");
      continue;
    }
    assert.ok(
      focus.inside && focus.index >= 0,
      "页面焦点不能落到模态窗口外：" + JSON.stringify(focus),
    );
    assert.ok(focus.visible, "必须保留真实键盘焦点：" + JSON.stringify(focus));
    if (focus.textEntry) {
      assert.equal(focus.outlineStyle, "none", "文本输入不额外画外圈");
      assert.notEqual(focus.caret, "transparent", "输入位置保留可见光标");
      assert.notEqual(focus.caret, "rgba(0, 0, 0, 0)");
    } else {
      assert.ok(focus.outline >= 2, "按钮和选择器的键盘焦点必须可见：" + JSON.stringify(focus));
    }
    if (visited.has(focus.index)) {
      completed = true;
      break;
    }
    visited.add(focus.index);
    await page.keyboard.press("Tab");
  }
  assert.ok(completed && visited.size >= 10, "必须走完真实模态 Tab 循环");
  return { tabStops: visited.size, browserChromeStops, dialogRootStops };
}

test(
  "P5 三语亮暗设置与编辑器在 Chrome 原生 200% 页面和文本缩放下保持重排与操作",
  options,
  async (t) => {
    const { page, context, errors, api } = await start(t);
    const input = page.locator(".personalization-preview-sample textarea");
    const draft = "Synthetic 中文・日本語 draft stays intact";
    await input.fill(draft);
    await input.evaluate((node) => {
      window.p5AccessibilityInput = node;
      node.setSelectionRange(2, 8);
    });
    const settings = await context.newPage();
    await settings.goto("chrome://settings/");
    const cases = [];
    for (const { kind, font, factor } of [
      { kind: "page", font: 16, factor: 2 },
      { kind: "text", font: 32, factor: 1 },
    ]) {
      // 修改的是真正的 Chrome 偏好，且仅属于本轮一次性 profile，不使用 pinch 或 CSS zoom。
      await settings.evaluate(
        async ({ font, factor }) => {
          await new Promise((resolve) =>
            chrome.settingsPrivate.setPref(
              "webkit.webprefs.default_font_size",
              font,
              undefined,
              resolve,
            ),
          );
          await chrome.settingsPrivate.setDefaultZoom(factor);
        },
        { font, factor },
      );
      for (const width of [1280, 640]) {
        await page.setViewportSize({ width, height: 960 });
        await page.waitForFunction(
          ({ width, font, factor }) =>
            innerWidth === width / factor &&
            getComputedStyle(document.documentElement).fontSize ===
              font + "px" &&
            visualViewport.scale === 1 &&
            devicePixelRatio === factor,
          { width, font, factor },
        );
        for (const locale of ["zh-CN", "en", "ja"]) {
          const tx = translator(locale);
          for (const mode of ["light", "dark"]) {
            await page.evaluate(
              ({ mode, locale }) =>
                window.spoolPersonalization.setUI({
                  theme: mode,
                  language: locale,
                }),
              { mode, locale },
            );
            await settle(page);
            await chooseWithKeyboard(page, "text_size", ["Home"], "small");
            await chooseWithKeyboard(page, "text_size", ["End"], "large");
            await chooseWithKeyboard(page, "theme_style", ["Home"], "spool");
            await chooseWithKeyboard(page, "theme_style", ["End"], "graphite");
            if (width === 640) {
              await page.bringToFront();
              await chooseTextSizeWithMouse(page, tx);
            }
            assert.ok(
              await page.evaluate(
                () => document.documentElement.scrollWidth <= innerWidth + 1,
              ),
            );
            assert.deepEqual(await inputState(input), {
              same: true,
              value: draft,
              selection: [2, 8],
            });
            const trigger = page.getByRole("button", {
              name: tx("Edit custom colors"),
              exact: true,
            });
            await trigger.scrollIntoViewIfNeeded();
            await trigger.focus();
            await page.keyboard.press("Enter");
            const dialog = page.getByRole("dialog", {
              name: tx("Edit custom colors"),
              exact: true,
            });
            await dialog.waitFor();
            const advanced = dialog.getByText(tx("Advanced colors"), {
              exact: true,
            });
            await advanced.focus();
            await page.keyboard.press("Enter");
            assert.equal(
              await advanced.evaluate((node) => node.closest("details").open),
              true,
            );
            const geometry = await editorGeometry(dialog);
            assert.ok(
              geometry.overflow <= 1,
              JSON.stringify({ kind, width, locale, mode, geometry }),
            );
            assert.ok(
              geometry.bounds.left >= -1 &&
                geometry.bounds.top >= -1 &&
                geometry.bounds.right <= geometry.viewport.width + 1 &&
                geometry.bounds.bottom <= geometry.viewport.height + 1,
              JSON.stringify(geometry),
            );
            assert.ok(
              geometry.buttons.length &&
                geometry.buttons.every(
                  (box) => box.width >= 44 && box.height >= 44,
                ),
            );
            for (const label of ["Save to library", "Apply colors", "Cancel"]) {
              await assertReachable(
                dialog
                  .getByRole("button", { name: tx(label), exact: true })
                  .last(),
              );
            }
            if (width === 640 && mode === "dark") {
              await dialog
                .getByRole("button", { name: tx("Cancel"), exact: true })
                .last()
                .focus();
              await settle(page);
              await captureViewport(
                page,
                artifacts + `${kind}-200-${locale}.png`,
              );
            }
            await page.keyboard.press("Escape");
            assert.equal(await page.getByRole("dialog").count(), 0);
            assert.equal(
              await trigger.evaluate((node) => node === document.activeElement),
              true,
            );
            assert.deepEqual(await inputState(input), {
              same: true,
              value: draft,
              selection: [2, 8],
            });
            cases.push({
              kind,
              font,
              factor,
              width,
              locale,
              mode,
              mouseTextSizeRoundTrip: width === 640,
              ...geometry,
            });
          }
        }
      }
    }
    assert.equal(cases.length, 24);
    assert.deepEqual(errors, []);
    assert.deepEqual(api, []);
    await writeFile(
      artifacts + "native-zoom.json",
      JSON.stringify(
        {
          cases,
          errors,
          api,
          scope:
            "Chrome 原生页面/文本缩放与生产 P5 组件；不是 pinch、真人读屏、安装态业务 PWA 或原生 WebView 验收。",
        },
        null,
        2,
      ) + "\n",
    );
  },
);

test(
  "P5 强制色与减少动态下的编辑器键盘循环、错误语义和关闭焦点保持",
  options,
  async (t) => {
    const { page, errors, api } = await start(t);
    await page.setViewportSize({ width: 640, height: 720 });
    await page.emulateMedia({
      forcedColors: "active",
      reducedMotion: "reduce",
      contrast: "more",
    });
    const cases = [];
    for (const locale of ["zh-CN", "en", "ja"]) {
      const tx = translator(locale);
      await page.evaluate(
        (language) =>
          window.spoolPersonalization.setUI({ theme: "dark", language }),
        locale,
      );
      await settle(page);
      await chooseWithKeyboard(page, "text_size", ["End"], "large");
      const trigger = page.getByRole("button", {
        name: tx("Edit custom colors"),
        exact: true,
      });
      await trigger.focus();
      await page.keyboard.press("Enter");
      const dialog = page.getByRole("dialog", {
        name: tx("Edit custom colors"),
        exact: true,
      });
      await dialog.waitFor();
      const accent = dialog.getByRole("textbox", {
        name: tx("Accent color"),
        exact: true,
      });
      const original = await accent.inputValue();
      await accent.fill("#12");
      assert.equal(await accent.getAttribute("aria-invalid"), "true");
      assert.equal(
        await dialog
          .getByRole("button", { name: tx("Apply colors"), exact: true })
          .isDisabled(),
        true,
      );
      await accent.fill(original);
      assert.equal(await accent.getAttribute("aria-invalid"), "false");
      await accent.press("Tab");
      const keyboard = await checkModalTabCycle(page, dialog);
      const signals = await page.evaluate(() => {
        const snapshot = window.spoolPersonalization.snapshot();
        return {
          forcedColors: snapshot.system.forcedColors,
          reduceMotion: snapshot.reduceMotion,
          moreContrast: snapshot.moreContrast,
        };
      });
      assert.deepEqual(signals, {
        forcedColors: true,
        reduceMotion: true,
        moreContrast: true,
      });
      await dialog
        .getByRole("button", { name: tx("Cancel"), exact: true })
        .last()
        .focus();
      await settle(page);
      await captureViewport(page, artifacts + `forced-colors-${locale}.png`);
      await page.keyboard.press("Escape");
      assert.equal(await page.getByRole("dialog").count(), 0);
      assert.equal(
        await trigger.evaluate((node) => node === document.activeElement),
        true,
      );
      cases.push({ locale, ...keyboard, signals });
    }
    assert.deepEqual(errors, []);
    assert.deepEqual(api, []);
    await writeFile(
      artifacts + "keyboard-and-system-signals.json",
      JSON.stringify(
        {
          cases,
          errors,
          api,
          scope:
            "浏览器强制色/减少动态/增强对比度模拟与真实键盘事件，不等于真人屏幕阅读器验收。",
        },
        null,
        2,
      ) + "\n",
    );
  },
);

async function accessibilityNodes(session) {
  const { nodes } = await session.send("Accessibility.getFullAXTree");
  return nodes.filter((node) => !node.ignored);
}

function accessibleAlert(nodes, message) {
  const byID = new Map(nodes.map((node) => [node.nodeId, node]));
  const content = (node) =>
    [
      node.name?.value || "",
      ...(node.childIds || []).map((id) => content(byID.get(id) || {})),
    ].join(" ");
  const alert = nodes.find(
    (node) => node.role?.value === "alert" && content(node).includes(message),
  );
  assert.ok(alert, "辅助技术树必须包含错误反馈：" + message);
  assert.equal(
    alert.properties?.find((entry) => entry.name === "live")?.value.value,
    "assertive",
  );
  return { message, live: "assertive" };
}

// 验证浏览器实际辅助技术树，不将其称为真人读屏或语音播报验收。
test(
  "P5 三语辅助技术树暴露模态名称、非法输入、冲突与失败重试反馈",
  options,
  async (t) => {
    const { page, errors, api } = await start(t);
    const session = await page.context().newCDPSession(page);
    const cases = [];
    try {
      for (const locale of ["zh-CN", "en", "ja"]) {
        await page.reload();
        await page.waitForFunction(
          () => !!window.spoolPersonalization?.library,
        );
        const tx = translator(locale);
        await page.evaluate(
          (language) =>
            window.spoolPersonalization.setUI({ theme: "light", language }),
          locale,
        );
        await settle(page);
        const trigger = page.getByRole("button", {
          name: tx("Edit custom colors"),
          exact: true,
        });
        await trigger.focus();
        await page.keyboard.press("Enter");
        const dialog = page.getByRole("dialog", {
          name: tx("Edit custom colors"),
          exact: true,
        });
        await dialog.waitFor();
        const accent = dialog.getByRole("textbox", {
          name: tx("Accent color"),
          exact: true,
        });
        await accent.fill("#12");
        let nodes = await accessibilityNodes(session);
        const modal = nodes.find(
          (node) =>
            node.role?.value === "dialog" &&
            node.name?.value === tx("Edit custom colors"),
        );
        assert.ok(modal);
        assert.equal(
          modal.properties?.find((entry) => entry.name === "modal")?.value
            .value,
          true,
        );
        const input = nodes.find(
          (node) =>
            node.role?.value === "textbox" &&
            node.name?.value === tx("Accent color"),
        );
        assert.ok(input);
        assert.equal(
          input.properties?.find((entry) => entry.name === "invalid")?.value
            .value,
          "true",
        );
        const apply = nodes.find(
          (node) =>
            node.role?.value === "button" &&
            node.name?.value === tx("Apply colors"),
        );
        assert.equal(
          apply?.properties?.find((entry) => entry.name === "disabled")?.value
            .value,
          true,
        );
        const invalid = accessibleAlert(
          nodes,
          tx("Enter an opaque color in #RRGGBB format."),
        );
        await accent.fill("#397257");
        await settle(page);
        await page.evaluate(async () => {
          await window.spoolPersonalization.typography.update("large");
          await window.spoolPersonalization.appearance.update("reading", {
            reading_font: "serif",
          });
          await window.spoolPersonalization.appearance.update("palette", {
            theme_style: "paper",
          });
        });
        const conflictMessage = tx(
          "Other windows changed these colors. Your draft is kept. Reload or confirm overwrite.",
        );
        await dialog.getByText(conflictMessage, { exact: true }).waitFor();
        nodes = await accessibilityNodes(session);
        const conflict = accessibleAlert(nodes, conflictMessage);
        for (const name of ["Reload colors", "Confirm overwrite"])
          assert.ok(
            nodes.some(
              (node) =>
                node.role?.value === "button" && node.name?.value === tx(name),
            ),
          );
        await page.evaluate(() => {
          const write = localStorage.setItem.bind(localStorage);
          window.p5RejectPaletteWrite = true;
          localStorage.setItem = (key, value) => {
            if (window.p5RejectPaletteWrite && key.endsWith(".palette"))
              throw new Error("synthetic palette write failure");
            write(key, value);
          };
        });
        await dialog
          .getByRole("button", { name: tx("Confirm overwrite"), exact: true })
          .click();
        const failureMessage = tx(
          "Could not apply colors. Your draft is kept. Try again.",
        );
        await dialog.getByText(failureMessage, { exact: true }).waitFor();
        const failure = accessibleAlert(
          await accessibilityNodes(session),
          failureMessage,
        );
        assert.equal(await accent.inputValue(), "#397257");
        await page.evaluate(() => {
          window.p5RejectPaletteWrite = false;
        });
        await dialog
          .getByRole("button", { name: tx("Confirm overwrite"), exact: true })
          .click();
        await dialog.waitFor({ state: "detached" });
        const saved = await page.evaluate(() => ({
          palette:
            window.spoolPersonalization.appearance.getSnapshot().preferences
              .palette,
          reading:
            window.spoolPersonalization.appearance.getSnapshot().preferences
              .reading.reading_font,
          text: window.spoolPersonalization.typography.getSnapshot().textSize,
        }));
        assert.equal(saved.palette.custom_colors.light.accent, "#397257");
        assert.equal(saved.reading, "serif");
        assert.equal(saved.text, "large");
        assert.equal(
          await trigger.evaluate((node) => node === document.activeElement),
          true,
        );
        cases.push({
          locale,
          modal: true,
          invalid,
          conflict,
          failure,
          retrySaved: true,
          unrelatedGroupsPreserved: true,
        });
      }
      assert.deepEqual(errors, []);
      assert.deepEqual(api, []);
      await writeFile(
        artifacts + "accessibility-tree.json",
        JSON.stringify(
          {
            cases,
            errors,
            api,
            scope:
              "浏览器实际辅助技术树与合成存储故障，不等于真人读屏或操作系统语音播报验收。",
          },
          null,
          2,
        ) + "\n",
      );
    } finally {
      await session.detach();
    }
  },
);
