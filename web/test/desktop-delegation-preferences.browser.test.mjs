import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { createTestViteServer } from "./vite-fixture.mjs";

test("本机 Agents 页面使用原生绑定，仅保存已显示账号的单个委派选项", {
  timeout: 30_000,
  skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const server = await createTestViteServer(context, {
    root: fileURLToPath(new URL("..", import.meta.url)),
    configFile: false,
    logLevel: "error",
    appType: "custom",
    plugins: [{
      name: "native-delegation-agents-fixture",
      resolveId: id => id === "virtual:delegation-agents" ? "\0delegation-agents" : null,
      load(id) {
        if (id !== "\0delegation-agents") return;
        return `
          import React, {useState} from 'react';
          import {createRoot} from 'react-dom/client';
          import {AgentsPage} from '/src/settings-pages.tsx';
          import {translator} from '/src/i18n.ts';
          import '/src/style.css';
          import '/src/settings.css';
          function Harness() {
            const [locale, setLocale] = useState('zh-CN');
            window.setFixtureLocale = setLocale;
            return React.createElement(AgentsPage, {
              data: {
                agents: [{backend: 'codex', display_name: 'Codex', executable: '', resolved_path: '/usr/bin/codex', installed: true, enabled: true, version: '1.0', catalog: {models: []}}],
              },
              run: async () => undefined,
              t: translator(locale),
            });
          }
          createRoot(document.getElementById('root')).render(React.createElement(Harness));
        `;
      },
    }],
    server: { host: "127.0.0.1", port: 0, watch: null, hmr: false },
  });
  server.middlewares.use((request, response, next) => {
    if (request.url !== "/native-settings-fixture") return next();
    response.setHeader("Content-Type", "text/html");
    response.end('<div class="desktop-settings-shell"><main id="root" class="settings-main"></main></div><script type="module" src="/@id/virtual:delegation-agents"></script>');
  });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
  context.after(() => browser.close());
  for (const signedIn of [true, false]) await context.test(signedIn ? "账号变更隔离" : "先登录再加载", async check => {
    const page = await browser.newPage({ locale: "en-US" });
    page.setDefaultTimeout(6000);
    check.after(() => page.close());
    const errors = [], http = [];
    page.on("pageerror", error => errors.push(error.message));
    await page.route("**/api/**", route => { http.push(route.request().url()); return route.fulfill({ status: 500, json: {} }); });
    await page.addInitScript(signedIn => {
      window.nativeAccount = signedIn ? "first" : "";
      window.nativeCalls = [];
      window.nativePreferences = {};
      window.nativeNextMalformed = false;
      window.nativeHoldSave = null;
      const defaults = { auto_delegate: false, auto_send: false, parent_review: false, include_remote: false };
      window.mygo = {
        on: () => () => {},
        callWith(method, args, options) {
          window.nativeCalls.push({ method, args, via: "callWith", hasSignal: !!options?.signal });
          return this.dispatch(method, args);
        },
        call(method, ...args) {
          window.nativeCalls.push({ method, args, via: "call", hasSignal: false });
          return this.dispatch(method, args);
        },
        async dispatch(method, args) {
          if (!window.nativeAccount) throw new Error("Sign in to your workspace");
          if (method === "DesktopSettings.SaveDelegationPreferences") {
            if (window.nativeHoldSave) await window.nativeHoldSave;
            if (args[0] !== window.nativeAccount) throw new Error("The signed-in account changed. Reload delegation settings.");
            window.nativePreferences[window.nativeAccount] = { ...defaults, ...window.nativePreferences[window.nativeAccount], ...args[1] };
          } else if (method !== "DesktopSettings.DelegationPreferences") throw new Error("Unexpected native method");
          return {
            user: { id: window.nativeAccount, nickname: window.nativeAccount },
            preferences: window.nativeNextMalformed
              ? ((window.nativeNextMalformed = false), { auto_delegate: "invalid" })
              : { ...defaults, ...window.nativePreferences[window.nativeAccount] },
          };
        },
      };
    }, signedIn);
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/native-settings-fixture`);
    const toggle = page.getByRole("switch", { name: "自动确认委派任务", exact: true });
    if (!signedIn) {
      await page.getByRole("alert").waitFor();
      assert.equal(await toggle.count(), 0);
      // 切换语言后错误文案应同步刷新为新语言。
      await page.evaluate(() => window.setFixtureLocale("en"));
      await page.getByText("Sign in to your workspace", { exact: true }).waitFor();
      await page.evaluate(() => window.setFixtureLocale("zh-CN"));
      await page.getByText("登录工作空间", { exact: true }).waitFor();
      await page.evaluate(() => { window.nativeAccount = "first"; });
      await page.getByRole("button", { name: "重试", exact: true }).click();
    }
    await toggle.waitFor();
    for (const [locale, title] of [["zh-CN", "委派与审批"], ["en", "Delegation and approvals"], ["ja", "委任と承認"]]) {
      await page.evaluate(locale => window.setFixtureLocale(locale), locale);
      await page.getByRole("heading", { name: title, exact: true }).waitFor();
      assert.deepEqual(await page.locator(".delegation-preferences [role='switch']").evaluateAll(nodes => nodes.map(node => node.getAttribute("aria-checked"))), ["false", "false", "false"]);
      assert.equal(await page.locator("input[name='delegation-scope']").first().isChecked(), true);
    }
    await page.evaluate(() => window.setFixtureLocale("zh-CN"));
    await toggle.waitFor();
    // 校验 .desktop-settings-shell 中的单选框、fieldset 与卡片内边距样式。
    const layout = await page.evaluate(() => {
      const radio = document.querySelector('input[name="delegation-scope"]');
      const fieldset = document.querySelector(".delegation-preferences fieldset");
      const container = document.querySelector(".desktop-delegation-preferences");
      const radioStyle = getComputedStyle(radio);
      const fieldsetStyle = getComputedStyle(fieldset);
      const containerStyle = getComputedStyle(container);
      return {
        radioMinHeight: radioStyle.minHeight,
        radioPaddingLeft: radioStyle.paddingLeft,
        fieldsetBorderTopWidth: fieldsetStyle.borderTopWidth,
        containerPaddingLeft: parseFloat(containerStyle.paddingLeft),
      };
    });
    assert.notEqual(layout.radioMinHeight, "32px");
    assert.equal(layout.radioPaddingLeft, "0px");
    assert.equal(layout.fieldsetBorderTopWidth, "0px");
    assert.ok(layout.containerPaddingLeft >= 16);
    await toggle.click();
    await page.waitForFunction(() => document.querySelector('[role="switch"]')?.getAttribute("aria-checked") === "true");
    assert.deepEqual(
      await page.evaluate(() => window.nativeCalls.filter(call => call.method.endsWith("SaveDelegationPreferences"))),
      [{ method: "DesktopSettings.SaveDelegationPreferences", args: ["first", { auto_delegate: true }], via: "call", hasSignal: false }],
    );
    await page.evaluate(() => { window.nativeAccount = "second"; });
    await toggle.click();
    await page.getByRole("alert").waitFor();
    assert.match(await page.getByRole("alert").textContent(), /登录账号已变更/);
    assert.equal(await page.evaluate(() => window.nativePreferences.second), undefined);
    // 刷新返回新账号但 preferences 格式非法时，不能将新账号标识与旧开关错配。
    await page.evaluate(() => { window.nativeNextMalformed = true; });
    await page.getByRole("button", { name: "刷新", exact: true }).click();
    await page.getByText("服务返回了无效响应", { exact: true }).waitFor();
    assert.equal(await toggle.count(), 0);
    assert.equal(await page.getByText("委派设置对本机服务器上的账号 second 生效。", { exact: true }).count(), 0);
    // 正常刷新后加载 second 账号。
    await page.getByRole("button", { name: "刷新", exact: true }).click();
    await page.getByText("委派设置对本机服务器上的账号 second 生效。", { exact: true }).waitFor();
    assert.equal(await toggle.getAttribute("aria-checked"), "false");
    await toggle.click();
    await page.waitForFunction(() => window.nativePreferences.second?.auto_delegate === true);
    const calls = await page.evaluate(() => window.nativeCalls.filter(call => call.method.endsWith("SaveDelegationPreferences")));
    assert.deepEqual(calls.at(-1), { method: "DesktopSettings.SaveDelegationPreferences", args: ["second", { auto_delegate: true }], via: "call", hasSignal: false });
    // 退出登录后触发窗口 focus 刷新，必须清空已退出账号名称与开关并露出重试按钮。
    await page.evaluate(() => {
      window.nativeAccount = "";
      window.dispatchEvent(new Event("focus"));
    });
    await page.getByText("登录工作空间", { exact: true }).waitFor();
    assert.equal(await toggle.count(), 0);
    assert.equal(await page.getByText("委派设置对本机服务器上的账号 second 生效。", { exact: true }).count(), 0);
    await page.getByRole("button", { name: "重试", exact: true }).waitFor();
    // 保存未完成时进入 Agent 详情卸载卡片，写操作仍应完成而不被中止。
    await page.evaluate(() => { window.nativeAccount = "second"; });
    await page.getByRole("button", { name: "重试", exact: true }).click();
    await toggle.waitFor();
    await page.evaluate(() => {
      window.nativeHoldSave = new Promise(resolve => { window.releaseSave = resolve; });
    });
    await toggle.click();
    await page.getByRole("button", { name: /Codex/ }).click();
    await page.evaluate(() => window.releaseSave());
    await page.waitForFunction(() => window.nativePreferences.second?.auto_delegate === false);
    assert.deepEqual(http, []);
    assert.deepEqual(errors, []);
  });
});
