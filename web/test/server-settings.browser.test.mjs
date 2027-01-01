import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { createTestViteServer, mockDesktopNavigation } from "./vite-fixture.mjs";

// 驱动真实 Main 和设置控件，仅替换服务器与原生导航边界。
test("Desktop 远端保留原生设置，Web/PWA 的外观和当前账户委派分标签显示", {
  timeout: 60_000,
  skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const server = await createTestViteServer(context, {
    root: fileURLToPath(new URL("..", import.meta.url)),
    configFile: false,
    plugins: [mockDesktopNavigation(), {
      name: "server-settings-native-meeting-boundary",
      enforce: "pre",
      resolveId(source) {
        if (/^\.\/desktop-meetings(?:\.[jt]s)?$/.test(source)) return "\0server-settings-native-meeting";
      },
      load(id) {
        if (id === "\0server-settings-native-meeting") return `
          export function useDesktopMeeting() { return { snapshot: { supported: false }, accept() {}, reload() {} }; }
          export async function controlDesktopMeeting() { return { supported: false }; }
        `;
      },
    }],
    logLevel: "error",
    server: { host: "127.0.0.1", port: 0, watch: null, hmr: false },
    esbuild: { jsx: "automatic" },
  });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({
    executablePath: process.env.CHROME_BIN,
    headless: true,
    args: ["--disable-background-networking", "--disable-component-update", "--disable-sync"],
  });
  context.after(() => browser.close());
  const origin = `http://127.0.0.1:${server.httpServer.address().port}`;
  for (const scenario of [
    { name: "Desktop 远端", desktop: true, remote: true },
    { name: "Web/PWA 窄屏", width: 390 },
    { name: "旧服务器", legacy: true },
  ]) await context.test(scenario.name, async check => {
    const page = await browser.newPage({ viewport: { width: scenario.width || 1100, height: 800 }, locale: "zh-CN" });
    page.setDefaultTimeout(6000);
    check.after(() => page.close());
    const errors = [], requests = [];
    let meCalls = 0;
    let preferences = { auto_delegate: false, auto_send: false, parent_review: false, include_remote: false };
    page.on("pageerror", error => errors.push(error.message));
    await page.addInitScript(({ desktop, remote }) => {
      if (desktop) {
        window.spoolDesktop = true;
        window.spoolDesktopTypography = { text_size: "normal", sequence: 1 };
        window.spoolDesktopTheme = "dark";
        // 合成远端偏好与本机主题相反，确认远端页面仍以宿主为准。
        const base = remote ? `/web/${"a".repeat(52)}/` : "";
        localStorage.setItem(base + "spool.ui-preferences.v1", JSON.stringify({theme: "light", language: "system"}));
      }
      if (desktop && remote) {
        window.spoolServers = {
          entries: [{ id: "remote-1", name: "办公室", local: false, status: "connected" }],
          selected: "remote-1",
          transition: { started_at: 1700000000 },
        };
      }
    }, { desktop: !!scenario.desktop, remote: !!scenario.remote });
    await page.routeWebSocket("**/api/events?*", socket => {
      socket.onMessage(message => {
        if (JSON.parse(message).type === "hello") socket.send(JSON.stringify({ type: "ready", data: {} }));
      });
    });
    await page.route("**/api/**", async route => {
      const request = route.request();
      const path = new URL(request.url()).pathname.replace(/^\/web\/[a-z0-9]+/, "");
      let value = {};
      if (path === "/api/version") value = { version: scenario.remote ? "remote-fixture" : "fixture", server_name: "测试服务器" };
      else if (path === "/api/me") {
        meCalls++;
        value = {
          user: { id: "settings-owner", nickname: "测试账号" }, csrf: "fixture",
          ...(!scenario.legacy && { delegation_preferences_api: true }),
        };
      }
      else if (path === "/api/delegation-preferences") {
        requests.push({ method: request.method(), body: request.method() === "POST" ? request.postDataJSON() : undefined });
        if (scenario.legacy) return route.fulfill({ status: 404, json: { error: "Unsupported" } });
        if (request.method() === "POST") preferences = { ...preferences, ...request.postDataJSON() };
        value = preferences;
      } else if (path === "/api/navigation") value = { projects: [], chats: [], sidebar: {} };
      else if (path === "/api/profiles") value = { revision: 1, people: [] };
      else if (path === "/api/agents" || path === "/api/federation/agents" || /\/(online|people|kanban-items)$/.test(path)) value = [];
      await route.fulfill({ json: value }).catch(() => {});
    });
    const base = scenario.remote ? `/web/${"a".repeat(52)}/` : "/";
    await page.goto(origin + base);
    const sidebarToggle = page.getByRole("button", { name: "打开侧边栏", exact: true });
    if (scenario.width) await sidebarToggle.click();
    const open = page.getByRole("button", { name: "设置", exact: true });
    if (scenario.desktop && scenario.remote) {
      // Desktop 远端复用原有 native 设置入口，不再另加账号设置图标。
      const settings = page.locator('.side-foot a[href="/__desktop/settings"]');
      await settings.waitFor();
      assert.equal(await settings.count(), 1);
      assert.equal(await open.count(), 0);
      assert.equal(await page.evaluate(() => document.documentElement.dataset.theme), "dark");
      await page.evaluate(() => {
        window.spoolDesktopTheme = "light";
        window.dispatchEvent(new Event("spool:appearance-changed"));
      });
      await page.waitForFunction(() => document.documentElement.dataset.theme === "light");
      assert.deepEqual(requests, []);
      assert.deepEqual(errors, []);
      return;
    }
    await open.click();
    const dialog = page.getByRole("dialog", { name: "设置", exact: true });
    await dialog.waitFor();
    const appearance = dialog.getByRole("tabpanel", { name: "外观与语言", exact: true });
    const delegationTab = dialog.getByRole("tab", { name: "委派与审批", exact: true });
    assert.equal(await appearance.getByText("主题", { exact: true }).count(), 1);
    assert.equal(await appearance.locator(".delegation-preferences:visible").count(), 0);
    assert.deepEqual(requests, [], "外观标签不提前获取委派偏好");
    // 模拟其他客户端在首次进入委派标签前修改了服务器偏好。
    preferences = { ...preferences, auto_send: true };
    await delegationTab.click();
    const delegation = dialog.getByRole("tabpanel", { name: "委派与审批", exact: true });
    await delegationTab.focus();
    await page.keyboard.press("Tab");
    assert.equal(await delegation.evaluate(node => node === document.activeElement), true);
    await page.getByText(`${scenario.desktop && scenario.remote ? "办公室" : "测试服务器"} · 测试账号`, { exact: true }).waitFor();
    await page.waitForFunction(
      (version) =>
        document.querySelector(".server-version-title")?.textContent?.includes(version),
      scenario.remote ? "remote-fixture" : "fixture",
    );
    assert.equal(meCalls, 1);
    assert.equal(await appearance.count(), 0, "委派标签不显示外观面板");
    if (scenario.legacy) {
      assert.equal(await dialog.locator(".delegation-preferences").count(), 0);
      assert.deepEqual(requests, []);
    } else {
      const toggle = dialog.getByRole("switch", { name: "自动确认委派任务", exact: true });
      await toggle.waitFor();
      assert.equal(await toggle.getAttribute("aria-checked"), "false");
      assert.equal(await dialog.getByRole("switch", { name: "自动确认给子 Agent 留言", exact: true }).getAttribute("aria-checked"), "true");
      await toggle.click();
      await page.waitForFunction(() => document.querySelector(".delegation-preferences [role='switch']")?.getAttribute("aria-checked") === "true");
      assert.deepEqual(requests.filter(request => request.method === "POST"), [{ method: "POST", body: { auto_delegate: true } }]);
      await dialog.getByRole("button", { name: "关闭设置", exact: true }).click();
      preferences = { ...preferences, auto_delegate: false, auto_send: true };
      await open.click();
      await delegationTab.click();
      await toggle.waitFor();
      assert.equal(await toggle.getAttribute("aria-checked"), "false");
      assert.equal(await dialog.getByRole("switch", { name: "自动确认给子 Agent 留言", exact: true }).getAttribute("aria-checked"), "true");
      assert.equal(requests.filter(request => request.method === "GET").length, 2);
    }
    const bounds = await dialog.boundingBox();
    assert.ok(bounds.x >= 0 && bounds.x + bounds.width <= (scenario.width || 1100));
    assert.ok(bounds.y >= 0 && bounds.y + bounds.height <= 800);
    await dialog.getByRole("button", { name: "关闭设置", exact: true }).click();
    if (scenario.desktop) {
      assert.equal(await page.locator('a[href="/__desktop/settings"]').count(), 1);
    } else {
      await open.click();
      await appearance.waitFor();
      assert.equal(await appearance.locator(".delegation-preferences:visible").count(), 0);
      assert.equal(await appearance.getByText("主题", { exact: true }).count(), 1);
    }
    assert.deepEqual(errors, []);
  });
});
