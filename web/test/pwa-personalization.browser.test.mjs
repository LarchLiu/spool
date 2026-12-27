import assert from "node:assert/strict";
import test from "node:test";
import { mkdir, readFile, rm, writeFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { join } from "node:path";
import { chromium } from "playwright";
import schema from "../../ui/appearance-settings.json";
import { translator } from "../src/i18n.ts";
import { parseThemeFile } from "../src/theme-file.ts";
import { createTestViteServer } from "./vite-fixture.mjs";
import { createScratch, requireRunTemp } from "../../tools/test-scratch.mjs";

const enabled =
  process.env.SPOOL_PWA_INSTALL === "1" && !!process.env.CHROME_BIN;
const artifacts = fileURLToPath(
  new URL("../../build/artifacts/p5-pwa/", import.meta.url),
);
const tEn = translator("en");
async function ready(page) {
  page.setDefaultTimeout(20000);
  await page.waitForFunction(
    () =>
      document.documentElement.dataset.pwaReady === "true" &&
      !!window.spoolPersonalization?.library,
  );
}
async function choose(
  page,
  field,
  value,
  { keyboard = field === "text_size" } = {},
) {
  await page.bringToFront();
  const group = schema.groups.find((entry) =>
    entry.fields.some((entry) => entry.id === field),
  );
  const setting =
    group?.fields.find((entry) => entry.id === field) ?? schema.textSize;
  const row = page.locator(`[data-personalization-field="${field}"]`);
  const details = row.locator("xpath=ancestor::details[1]");
  if ((await details.count()) && !(await details.evaluate((node) => node.open)))
    await details.locator("summary").click();
  await row
    .getByRole("button", { name: tEn(setting.label), exact: true })
    .click();
  if (keyboard) {
    // 安装窗口同时覆盖真实键盘路径，不用 JS 修改 store 代替用户选择。
    await page.keyboard.press("Home");
    for (
      let i = 0;
      i < setting.options.findIndex((entry) => entry.value === value);
      i++
    )
      await page.keyboard.press("ArrowDown");
    await page.keyboard.press("Enter");
  } else {
    await page
      .getByRole("option", {
        name: tEn(setting.options.find((entry) => entry.value === value).label),
        exact: true,
      })
      .click();
  }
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
}
const snapshot = (page) =>
  page.evaluate(() => ({
    appearance: window.spoolPersonalization.appearance.getSnapshot(),
    typography: window.spoolPersonalization.typography.getSnapshot(),
    library: window.spoolPersonalization.library.getSnapshot(),
    standalone: matchMedia("(display-mode: standalone)").matches,
    serviceWorker: navigator.serviceWorker.controller?.scriptURL,
    language: document.documentElement.lang,
  }));

// 安装会产生真实系统集成；必须由用户明确授权并显式 opt-in，普通浏览器套件不安装。
test(
  "真实安装态 PWA 的主题编辑、关闭重开、浏览器冷启及离线恢复",
  { skip: !enabled, timeout: 300000 },
  async (t) => {
    requireRunTemp();
    const server = await createTestViteServer(t, {
      configFile: fileURLToPath(
        new URL("../personalization-pwa-preview.config.mjs", import.meta.url),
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
    const origin = server.resolvedUrls.local[0];
    const manifestId = new URL("/", origin).href;
    const profile = await createScratch("p5-pwa-profile");
    await mkdir(artifacts, { recursive: true });
    const report = {
      version: 1,
      scope: "生产 P5 组件、正式 SW 与测试命名的 manifest；不是完整业务 App",
      installed: false,
      removed: false,
      apiRequests: [],
      errors: [],
    };
    let context,
      cdp,
      installAttempted = false,
      failure;
    const launch = async () => {
      const next = await chromium.launchPersistentContext(profile, {
        executablePath: process.env.CHROME_BIN,
        headless: false,
        viewport: null,
        acceptDownloads: true,
        args: [
          "--disable-background-networking",
          "--no-first-run",
          "--no-default-browser-check",
          "--window-size=1280,1000",
        ],
      });
      next.on("page", (page) => {
        page.on("pageerror", (error) => report.errors.push(error.message));
        page.on("request", (request) => {
          if (new URL(request.url()).pathname.startsWith("/api/"))
            report.apiRequests.push(request.url());
        });
      });
      await next.route("**/*", (route) =>
        new URL(route.request().url()).origin === new URL(origin).origin
          ? route.continue()
          : route.abort(),
      );
      return next;
    };
    const launchApp = async () => {
      const { targetId } = await cdp.send("PWA.launch", { manifestId });
      const deadline = Date.now() + 20000;
      while (Date.now() < deadline) {
        for (const page of context.pages()) {
          const session = await context.newCDPSession(page);
          try {
            const { targetInfo } = await session.send("Target.getTargetInfo");
            // Chrome 可能在原生应用窗口初始化时替换 launch 返回的临时 target。
            // 只接管本 profile、同源且真实 standalone 的页面，不模拟 display-mode。
            if (
              page.url().startsWith(origin) &&
              (await page.evaluate(
                () => matchMedia("(display-mode: standalone)").matches,
              ))
            ) {
              await ready(page);
              const appIdentity = await session.send("Page.getAppId");
              assert.equal(
                appIdentity.appId,
                manifestId,
                "页面必须关联本轮真实安装的应用身份",
              );
              (report.launches ||= []).push({
                requestedTarget: targetId,
                targetId: targetInfo.targetId,
                ...appIdentity,
              });
              return page;
            }
          } finally {
            await session.detach();
          }
        }
        await new Promise((resolve) => setTimeout(resolve, 100));
      }
      report.launchDebug = {
        targetId,
        pages: context.pages().map((page) => page.url()),
        targets: await cdp.send("Target.getTargets"),
      };
      throw new Error(
        "已安装 PWA 没有创建可验证的独立窗口：" +
          JSON.stringify(report.launchDebug),
      );
    };
    try {
      context = await launch();
      cdp = await context.browser().newBrowserCDPSession();
      const tab = await context.newPage();
      await tab.goto(origin);
      await ready(tab);
      const pageCDP = await context.newCDPSession(tab);
      const manifest = await pageCDP.send("Page.getAppManifest");
      await pageCDP.detach();
      assert.deepEqual(manifest.errors, []);
      const parsed = JSON.parse(manifest.data);
      assert.equal(parsed.name, "Spool P5 Verify");
      assert.equal(parsed.display, "standalone");
      report.manifest = {
        url: manifest.url,
        id: manifestId,
        display: parsed.display,
        name: parsed.name,
      };
      installAttempted = true;
      await cdp.send("PWA.install", {
        manifestId,
        installUrlOrBundleUrl: origin,
      });
      report.installed = true;
      // CDP 安装默认可能采用浏览器标签页；设置本次已安装应用的真实启动偏好。
      await cdp.send("PWA.changeAppUserSettings", {
        manifestId,
        displayMode: "standalone",
      });
      let app = await launchApp();
      await tab.close();
      assert.equal(
        (await snapshot(app)).standalone,
        true,
        "不能以普通标签页或媒体模拟冒充安装态",
      );
      await app.evaluate(() =>
        window.spoolPersonalization.setUI({ theme: "light", language: "en" }),
      );
      await app
        .getByRole("heading", { name: "Personalization", exact: true })
        .waitFor();
      const input = app.locator(".personalization-preview-sample textarea");
      await input.fill("Synthetic PWA draft");
      await input.evaluate((node) => {
        window.p5OriginalInput = node;
        node.setSelectionRange(2, 8);
      });
      await choose(app, "theme_style", "forest");
      await choose(app, "text_size", "large");
      // 待原生窗口接管稳定后，额外用鼠标往返验证字号菜单，不用键盘结果掩盖鼠标路径。
      await app.evaluate(
        () =>
          new Promise((resolve) =>
            requestAnimationFrame(() => requestAnimationFrame(resolve)),
          ),
      );
      await choose(app, "text_size", "normal", { keyboard: false });
      await choose(app, "text_size", "large", { keyboard: false });
      assert.deepEqual(
        await input.evaluate((node) => ({
          same: node === window.p5OriginalInput,
          value: node.value,
          selection: [node.selectionStart, node.selectionEnd],
        })),
        { same: true, value: "Synthetic PWA draft", selection: [2, 8] },
      );

      const imported = {
        version: 1,
        name: "PWA synthetic",
        base: "paper",
        light: { accent: "#397257" },
      };
      await app.locator('input[type="file"]').setInputFiles({
        name: "synthetic.json",
        mimeType: "application/json",
        buffer: Buffer.from(JSON.stringify(imported)),
      });
      const actualEditor = app.getByRole("dialog", {
        name: "Edit custom colors",
        exact: true,
      });
      await actualEditor.waitFor();
      await actualEditor
        .getByRole("button", { name: "Save to library", exact: true })
        .click();
      await app.waitForFunction(
        () =>
          window.spoolPersonalization.library.getSnapshot().themes.length === 1,
      );
      assert.equal(
        (await snapshot(app)).appearance.preferences.palette.theme_style,
        "forest",
        "另存不能隐含应用",
      );
      // Web 正式另存会关闭编辑器，但不应用；随后通过库项的正式操作显式应用。
      await actualEditor.waitFor({ state: "detached" });
      await app
        .getByRole("button", {
          name: "Apply theme: PWA synthetic",
          exact: true,
        })
        .click();
      await app.waitForFunction(
        () =>
          window.spoolPersonalization.appearance.getSnapshot().preferences
            .palette.theme_style === "custom",
      );
      const downloadEvent = app.waitForEvent("download");
      await app
        .getByRole("button", { name: "Export theme", exact: true })
        .click();
      const download = await downloadEvent;
      const exported = JSON.parse(
        await readFile(await download.path(), "utf8"),
      );
      assert.deepEqual(
        parseThemeFile(JSON.stringify(exported)),
        parseThemeFile(JSON.stringify(imported)),
      );
      assert.equal(exported.id, undefined);
      assert.equal(exported.revision, undefined);
      report.saved = await snapshot(app);
      report.renderedRoots = await app
        .locator(".personalization-preview")
        .count();
      assert.equal(report.renderedRoots, 1, "安装页只能挂载一个正式预览根节点");
      // 原生 standalone 窗口的 fullPage 截图可能重复拼接，只保留实际窗口像素。
      await app.screenshot({ path: join(artifacts, "installed.png") });
      await app.close();
      app = await launchApp();
      const reopened = await snapshot(app);
      assert.equal(reopened.standalone, true);
      assert.equal(reopened.typography.textSize, "large");
      assert.equal(
        reopened.appearance.preferences.palette.theme_style,
        "custom",
      );
      assert.equal(reopened.library.themes.length, 1);
      assert.equal(reopened.language, "en");
      report.reopened = reopened;

      await context.close();
      context = undefined;
      context = await launch();
      cdp = await context.browser().newBrowserCDPSession();
      app = await launchApp();
      const cold = await snapshot(app);
      assert.equal(cold.standalone, true);
      assert.equal(cold.typography.textSize, "large");
      assert.equal(cold.library.themes[0].id, reopened.library.themes[0].id);
      assert.equal(
        cold.appearance.preferences.palette.custom_colors.light.accent,
        "#397257",
      );
      assert.equal(cold.language, "en");
      report.cold = cold;
      await context.setOffline(true);
      await choose(app, "theme_style", "graphite");
      assert.equal(
        (await snapshot(app)).appearance.preferences.palette.theme_style,
        "graphite",
      );
      await app.reload({ waitUntil: "domcontentloaded" });
      await app.locator("#offline-title").waitFor();
      report.offlineFallback = await app
        .locator("#offline-title")
        .textContent();
      await app.screenshot({ path: join(artifacts, "offline.png") });
      await context.setOffline(false);
      await app.goto(origin);
      await ready(app);
      const restored = await snapshot(app);
      assert.equal(
        restored.appearance.preferences.palette.theme_style,
        "graphite",
      );
      assert.equal(restored.typography.textSize, "large");
      assert.equal(restored.library.themes.length, 1);
      report.restored = restored;
      assert.deepEqual(report.errors, []);
      assert.deepEqual(report.apiRequests, []);
    } catch (error) {
      failure = error;
      report.error = error.message;
    } finally {
      try {
        if (installAttempted) {
          if (!context) {
            context = await launch();
            cdp = await context.browser().newBrowserCDPSession();
          }
          await cdp.send("PWA.uninstall", { manifestId });
          report.removed = true;
        }
      } catch (error) {
        report.cleanupError = error.message;
        failure ||= error;
      }
      try {
        await context?.close();
      } finally {
        await writeFile(
          join(artifacts, "report.json"),
          JSON.stringify(report, null, 2) + "\n",
        );
        await rm(profile, { recursive: true, force: true });
      }
    }
    if (failure) throw failure;
    assert.equal(report.installed, true);
    assert.equal(report.removed, true);
  },
);
