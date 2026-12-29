import assert from "node:assert/strict";
import test from "node:test";
import { mkdir, writeFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { readDesktopPreload } from "./desktop-preload-fixture.mjs";
import { resolveTypography } from "../src/generated/typography.ts";

const chrome = process.env.CHROME_BIN;
const frames = (page) =>
  page.evaluate(
    () =>
      new Promise((resolve) =>
        requestAnimationFrame(() =>
          requestAnimationFrame(() => requestAnimationFrame(resolve)),
        ),
      ),
  );

test(
  "P2：真实布局重测、草稿选区、阅读/贴底保护与独立本地跨页同步",
  { skip: !chrome, timeout: 120000 },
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
    const context = await browser.newContext({
      locale: "en-US",
      viewport: { width: 1280, height: 1800 },
    });
    await context.addInitScript(() => {
      window.ownedTypographyStorage = localStorage;
    });
    const page = await context.newPage();
    const errors = [];
    page.on("pageerror", (error) => errors.push(error.message));
    const url = `${server.resolvedUrls.local[0]}dev/typography`;
    await page.goto(url);
    await page.getByLabel("配置", { exact: true }).selectOption("candidate");
    const editor = page.getByRole("textbox", {
      name: "合成多行草稿",
      exact: true,
    });
    await editor.fill(
      "未提交第一行\n中文・日本語・English\n第三行\n第四行\n第五行\n第六行\n第七行",
    );
    await editor.evaluate((el) => {
      window.originalDynamicEditor = el;
      el.focus();
      el.setSelectionRange(3, 9);
    });
    await page.evaluate(() =>
      window.spoolTypographyPreview.preferences.update("small"),
    );
    await frames(page);
    const clampedReading = await page.evaluate(async () => {
      const { protectTypographyScroll, preservingTypographyScroll, updateTypographyLayout } =
        await import("/src/typography-layout.ts");
      const scroller = document.createElement("div");
      scroller.style.cssText = "position:fixed;left:0;top:0;width:250px;height:100px;overflow:auto;overflow-anchor:none;z-index:2147483647;background:white";
      for (let i = 0; i < 30; i++) {
        const row = document.createElement("div");
        row.dataset.anchorId = `clamped:${i}`; row.style.height = "100px"; row.textContent = `Row ${i}`;
        scroller.append(row);
      }
      document.body.append(scroller);
      let following = false;
      const onScroll = () => {
        if (!preservingTypographyScroll(scroller))
          following = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight < 90;
      };
      scroller.addEventListener("scroll", onScroll);
      scroller.scrollTop = 2000;
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      const stop = protectTypographyScroll(scroller, () => following);
      try {
        updateTypographyLayout("clamped-reading", () => {
          for (const row of scroller.children) row.style.height = "30px";
        });
        await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => requestAnimationFrame(resolve))));
        return { top: scroller.scrollTop, following };
      } finally { stop(); scroller.remove(); }
    });
    assert.equal(clampedReading.top, 600, "布局钳制后仍恢复原来的可见消息");
    assert.equal(clampedReading.following, false, "布局产生的 scroll 不能误开启跟随最新");
    const before = await editor.evaluate((el) => ({
      width: el.offsetWidth,
      height: el.offsetHeight,
      lineHeight: getComputedStyle(el).lineHeight,
      value: el.value,
    }));
    await page.evaluate(async () => {
      const { captureTypographyAnchor } =
        await import("/src/typography-layout.ts");
      const history = document.querySelector(".tp-history");
      history.scrollTop = 300;
      window.dynamicAnchor = captureTypographyAnchor(history);
    });
    await page.evaluate(() =>
      window.spoolTypographyPreview.preferences.update("large"),
    );
    await frames(page);
    const after = await editor.evaluate((el) => ({
      width: el.offsetWidth,
      height: el.offsetHeight,
      lineHeight: getComputedStyle(el).lineHeight,
      value: el.value,
      same: el === window.originalDynamicEditor,
      active: document.activeElement === el,
      selection: [el.selectionStart, el.selectionEnd],
    }));
    assert.equal(after.width, before.width);
    assert.ok(after.height > before.height, "草稿与宽度不变时按新行高重测");
    assert.notEqual(after.lineHeight, before.lineHeight);
    assert.equal(after.value, before.value);
    assert.equal(after.same, true);
    assert.equal(after.active, true);
    assert.deepEqual(after.selection, [3, 9]);
    const anchor = await page.evaluate(async () => {
      const { captureTypographyAnchor } =
        await import("/src/typography-layout.ts");
      return {
        before: window.dynamicAnchor,
        after: captureTypographyAnchor(document.querySelector(".tp-history")),
      };
    });
    assert.ok(anchor.before);
    assert.equal(anchor.after.id, anchor.before.id);
    assert.ok(Math.abs(anchor.after.offset - anchor.before.offset) < 2);
    const longReplyBefore = await page.evaluate(async () => {
      const { captureTypographyAnchor } =
        await import("/src/typography-layout.ts");
      const history = document.querySelector(".tp-history");
      const paragraph = history.querySelectorAll(
        '[data-anchor-id="assistant-1"] p',
      )[4];
      history.scrollTop +=
        paragraph.getBoundingClientRect().top -
        history.getBoundingClientRect().top +
        12;
      return captureTypographyAnchor(history);
    });
    assert.equal(longReplyBefore.id, "assistant-1");
    assert.notEqual(longReplyBefore.block, undefined);
    await page.evaluate(() =>
      window.spoolTypographyPreview.preferences.update("normal"),
    );
    await frames(page);
    const longReplyAfter = await page.evaluate(async () => {
      const { captureTypographyAnchor } =
        await import("/src/typography-layout.ts");
      return captureTypographyAnchor(document.querySelector(".tp-history"));
    });
    assert.equal(longReplyAfter.id, longReplyBefore.id);
    assert.equal(longReplyAfter.block, longReplyBefore.block);
    assert.ok(
      Math.abs(longReplyAfter.offset - longReplyBefore.offset) < 2,
      "长回复内的段落保留阅读位置",
    );
    for (const [control, value] of [
      ["配置", "baseline"],
      ["配置", "candidate"],
      ["正文行高", "1.6"],
      ["正文行高", "1.85"],
      ["阅读宽度", "48em"],
      ["阅读宽度", "100%"],
      ["场景宽度", "768"],
      ["场景宽度", "auto"],
    ]) {
      const before = await page.evaluate(async () => {
        const { captureTypographyAnchor } =
          await import("/src/typography-layout.ts");
        const history = document.querySelector(".tp-history");
        const paragraph = history.querySelectorAll(
          '[data-anchor-id="assistant-1"] p',
        )[4];
        history.scrollTop +=
          paragraph.getBoundingClientRect().top -
          history.getBoundingClientRect().top +
          12;
        return captureTypographyAnchor(history);
      });
      await page.getByLabel(control, { exact: true }).selectOption(value);
      await frames(page);
      const after = await page.evaluate(async () => {
        const { captureTypographyAnchor } =
          await import("/src/typography-layout.ts");
        return captureTypographyAnchor(document.querySelector(".tp-history"));
      });
      assert.equal(after.id, before.id, `${control}=${value} 保留原回复`);
      assert.equal(after.block, before.block, `${control}=${value} 保留原段落`);
      assert.ok(
        Math.abs(after.offset - before.offset) < 2,
        `${control}=${value} 在样式提交前捕获阅读偏移`,
      );
    }
    await page.evaluate(() => {
      const history = document.querySelector(".tp-history");
      history.scrollTop = history.scrollHeight;
    });
    await page.evaluate(() =>
      window.spoolTypographyPreview.preferences.update("small"),
    );
    await frames(page);
    assert.ok(
      await page.evaluate(() => {
        const h = document.querySelector(".tp-history");
        return h.scrollHeight - h.clientHeight - h.scrollTop < 2;
      }),
    );
    await page.evaluate(() =>
      Promise.all(
        ["large", "small", "normal"].map((mode) =>
          window.spoolTypographyPreview.preferences.update(mode),
        ),
      ),
    );
    await frames(page);
    assert.equal(
      await page.evaluate(
        () => window.spoolTypographyPreview.preferences.getSnapshot().textSize,
      ),
      "normal",
    );
    const version = await page.evaluate(
      () => window.spoolTypographyPreview.measure().typographyRevision,
    );
    await page.getByLabel("主题", { exact: true }).selectOption("dark");
    await frames(page);
    assert.equal(
      await page.evaluate(
        () => window.spoolTypographyPreview.measure().typographyRevision,
      ),
      version,
      "纯颜色变化不触发历史重测",
    );
    const failed = await page.evaluate(async () => {
      const original = localStorage.setItem;
      localStorage.setItem = () => {
        throw new Error("合成保存失败");
      };
      try {
        await window.spoolTypographyPreview.preferences.update("large");
      } catch {
        /* 预期失败 */
      } finally {
        localStorage.setItem = original;
      }
      return window.spoolTypographyPreview.preferences.getSnapshot();
    });
    assert.equal(failed.textSize, "normal");
    assert.equal(failed.status, "failed");
    await page
      .getByRole("button", { name: "恢复实验默认", exact: true })
      .click();
    await frames(page);
    assert.equal(
      await page.evaluate(
        () => window.spoolTypographyPreview.preferences.getSnapshot().status,
      ),
      "saved",
    );

    // 仅在工具创建的全新浏览器 profile 上验证真实 storage 事件，不接触用户数据。
    await page.locator(".wiki-article").waitFor();
    const wikiBefore = await page.evaluate(async () => {
      const { captureTypographyAnchor } =
        await import("/src/typography-layout.ts");
      const scroller = document.querySelector(".wiki-reading-scroll");
      scroller.scrollTop = 160;
      return captureTypographyAnchor(scroller);
    });
    await page.evaluate(() =>
      window.spoolTypographyPreview.preferences.update("large"),
    );
    await frames(page);
    const wikiAfter = await page.evaluate(async () => {
      const { captureTypographyAnchor } =
        await import("/src/typography-layout.ts");
      return captureTypographyAnchor(
        document.querySelector(".wiki-reading-scroll"),
      );
    });
    assert.ok(wikiBefore);
    assert.equal(wikiAfter.id, wikiBefore.id);
    assert.ok(
      Math.abs(wikiAfter.offset - wikiBefore.offset) < 2,
      "Wiki 保留当前段落锚点",
    );
    const wikiNavigation = await page.evaluate(async () => {
      const { updateTypographyLayout } =
        await import("/src/typography-layout.ts");
      const scroller = document.querySelector(".wiki-reading-scroll");
      scroller.scrollTop = 80;
      updateTypographyLayout("wiki-navigation-regression");
      await new Promise(requestAnimationFrame);
      document.querySelector(".wiki-toc a:last-child").click();
      return scroller.scrollTop;
    });
    await frames(page);
    assert.ok(wikiNavigation > 80, "目录位于正文容器外，确实执行了主动跳转");
    assert.equal(
      await page.locator(".wiki-reading-scroll").evaluate((el) => el.scrollTop),
      wikiNavigation,
      "待恢复批次不能撤销两个布局帧之间的 Wiki 目录跳转",
    );
    const second = await context.newPage();
    await second.goto(url);
    for (const target of [page, second])
      await target.evaluate(async () => {
        const { createTypographyPreferences, browserTypographyChannel } =
          await import("/src/typography-preferences.ts");
        const surface = new Proxy(window, {
          get(object, property) {
            if (property === "localStorage")
              return window.ownedTypographyStorage;
            const value = Reflect.get(object, property);
            return typeof value === "function" ? value.bind(object) : value;
          },
        });
        window.browserTypography = createTypographyPreferences(
          browserTypographyChannel(surface),
        );
        window.relayTypography = createTypographyPreferences(
          browserTypographyChannel(
            surface,
            `/web/${"b".repeat(52)}/spool.typography.v1`,
          ),
        );
      });
    await page.evaluate(() => window.browserTypography.update("large"));
    await second.waitForFunction(
      () => window.browserTypography.getSnapshot().textSize === "large",
    );
    assert.equal(
      await second.evaluate(
        () => window.relayTypography.getSnapshot().textSize,
      ),
      "normal",
    );
    await second.reload();
    await second.evaluate(async () => {
      const { createTypographyPreferences, browserTypographyChannel } =
        await import("/src/typography-preferences.ts");
      const surface = new Proxy(window, {
        get(object, property) {
          if (property === "localStorage") return window.ownedTypographyStorage;
          const value = Reflect.get(object, property);
          return typeof value === "function" ? value.bind(object) : value;
        },
      });
      window.browserTypography = createTypographyPreferences(
        browserTypographyChannel(surface),
      );
    });
    assert.equal(
      await second.evaluate(
        () => window.browserTypography.getSnapshot().textSize,
      ),
      "large",
    );
    await page.evaluate(() => {
      window.ownedTypographyStorage.removeItem("spool.typography.v1");
      window.browserTypography.refresh();
    });
    await second.waitForFunction(
      () => window.browserTypography.getSnapshot().textSize === "normal",
    );
    for (const width of [320, 1280]) {
      await page.setViewportSize({ width, height: 1800 });
      for (const mode of ["small", "normal", "large"]) {
        await page.getByLabel("实验字号", { exact: true }).selectOption(mode);
        await frames(page);
        // 正式 Desktop 设置控件使用 text.ui；IUI 编辑框独立使用 text.input 与窄屏下限。
        const settingsExpected = `${resolveTypography("text.ui", mode).fontSize}px`;
        const inputExpected = `${resolveTypography("text.input", mode, { narrowEditor: width <= 720 }).fontSize}px`;
        assert.equal(
          await page
            .locator('[data-typography="settings"] .settings-row-control input')
            .first()
            .evaluate((el) => getComputedStyle(el).fontSize),
          settingsExpected,
          `设置编辑框 ${width}/${mode} 使用 text.ui`,
        );
        await page.locator('[data-typography="iui"]').scrollIntoViewIfNeeded();
        const iuiInput = page
          .locator('[data-typography="iui"] .iui-input')
          .first();
        await iuiInput.waitFor();
        assert.equal(
          await iuiInput.evaluate((el) => getComputedStyle(el).fontSize),
          inputExpected,
          `IUI 编辑框 ${width}/${mode} 使用 text.input 和窄屏输入下限`,
        );
      }
    }
    const desktop = await context.newPage();
    desktop.on("pageerror", (error) => errors.push(error.message));
    await desktop.addInitScript({
      content: `
      window.typographyNativeEvents = new Map();
      window.mygo = {platform: "linux", on: (name, listener) => window.typographyNativeEvents.set(name, listener)};
      ${await readDesktopPreload()}
    `,
    });
    await desktop.goto(url);
    await frames(desktop);
    assert.equal(
      await desktop.locator(".tp-preview").count(),
      0,
      "未收到宿主初值前不挂载排版内容",
    );
    assert.deepEqual(
      await desktop.evaluate(async () => {
        const { typographyRevision } =
          await import("/src/typography-layout.ts");
        return [
          document.documentElement.dataset.textSize ?? null,
          typographyRevision(),
        ];
      }),
      [null, 0],
      "不发布 normal，也不开始首次排版测量",
    );
    await desktop.evaluate(() => {
      window.typographyNativeEvents.get("spool:typography-changed")({
        text_size: "large",
        sequence: 7,
      });
    });
    await desktop.getByLabel("配置", { exact: true }).selectOption("candidate");
    assert.equal(
      await desktop.evaluate(
        () => window.spoolTypographyPreview.preferences.getSnapshot().textSize,
      ),
      "large",
      "Desktop 初值不取浏览器字号",
    );
    await desktop.evaluate(() => {
      window.typographyNativeEvents.get("spool:typography-changed")({
        text_size: "small",
        sequence: 8,
      });
    });
    await desktop.waitForFunction(
      () =>
        window.spoolTypographyPreview.preferences.getSnapshot().textSize ===
        "small",
    );
    await desktop.evaluate(() => {
      window.typographyNativeEvents.get("spool:typography-changed")({
        text_size: "large",
        sequence: 7,
      });
    });
    assert.equal(
      await desktop.evaluate(
        () => window.spoolTypographyPreview.preferences.getSnapshot().textSize,
      ),
      "small",
    );
    assert.equal(
      await desktop.evaluate(async () => {
        try {
          await window.spoolTypographyPreview.preferences.update("large");
          return false;
        } catch {
          return true;
        }
      }),
      true,
      "普通 Desktop 页面只有读取权限",
    );
    await desktop.reload();
    await frames(desktop);
    assert.equal(
      await desktop.locator(".tp-preview").count(),
      0,
      "重载后的文档同样等待宿主当前字号",
    );
    await desktop.evaluate(() => {
      window.typographyNativeEvents.get("spool:typography-changed")({
        text_size: "small",
        sequence: 8,
      });
    });
    await desktop.getByLabel("配置", { exact: true }).waitFor();
    assert.equal(
      await desktop.evaluate(() => document.documentElement.dataset.textSize),
      "small",
      "重载首次排版采用最新宿主快照",
    );
    await desktop.reload();
    await desktop.evaluate(() => {
      window.typographyNativeEvents.get("spool:typography-changed")({
        text_size: "normal",
        sequence: 9,
      });
    });
    await desktop.getByLabel("配置", { exact: true }).waitFor();
    assert.equal(await desktop.evaluate(() => document.documentElement.dataset.textSize), "normal",
      "与默认快照相同的宿主初值也必须在挂载前应用");
    assert.deepEqual(errors, []);
    const artifacts = fileURLToPath(
      new URL("../../build/artifacts/typography-p2/", import.meta.url),
    );
    await mkdir(artifacts, { recursive: true });
    await page.screenshot({ path: `${artifacts}/dynamic.png`, fullPage: true });
    await writeFile(
      `${artifacts}/dynamic.json`,
      JSON.stringify({ before, after, anchor, failed, errors }, null, 2) + "\n",
    );
  },
);
