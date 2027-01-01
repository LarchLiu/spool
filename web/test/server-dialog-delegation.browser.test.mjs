import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { createTestViteServer } from "./vite-fixture.mjs";

// 使用原有服务器设置页面与真实委派控件，仅替换原生调用边界。
test("Desktop 远端委派设置复用服务器连接弹窗，并隔离关闭和切服后的回复", {
  timeout: 60_000,
  skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const server = await createTestViteServer(context, {
    root: fileURLToPath(new URL("..", import.meta.url)),
    configFile: false,
    logLevel: "error",
    server: { host: "127.0.0.1", port: 0, watch: null, hmr: false },
    esbuild: { jsx: "automatic" },
  });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
  context.after(() => browser.close());
  for (const scenario of ["supported", "connecting", "ws-disconnected", "localized-errors", "old", "signed-out", "add-server", "disconnected"]) await context.test(scenario, async check => {
    const page = await browser.newPage({ locale: scenario === "localized-errors" ? "zh-CN" : "en-US", viewport: { width: 560, height: 660 } });
    page.setDefaultTimeout(6000);
    check.after(() => page.close());
    const errors = [], http = [];
    page.on("pageerror", error => errors.push(error.message));
    await page.route("**/api/**", route => { http.push(route.request().url()); return route.fulfill({ status: 500, json: {} }); });
    await page.addInitScript(scenario => {
      const defaults = { auto_delegate: false, auto_send: false, parent_review: false, include_remote: false };
      window.nativePreferences = { first: { ...defaults }, second: { ...defaults, auto_send: true } };
      window.nativeCalls = [];
      window.nativeHoldRead = null;
      window.nativeHoldSave = null;
      window.nativeFailSave = false;
      window.nativeFailRead = scenario === "localized-errors" ? "Could not load server information" : "";
      window.nativeMalformed = false;
      window.nativeProfile = (id, active = true) => ({
        server: { id, name: id, server_name: id, address: `https://${id}.example`, direct: `https://${id}.example`, tailscale: "", relay: "", mode: "direct", enabled: active, automatic: true },
        status: active ? "connected" : "disconnected", selected: true, active,
      });
      window.spoolServerDialog = window.nativeProfile(scenario === "add-server" ? "" : "first", scenario !== "disconnected");
      if (scenario === "connecting") window.spoolServerDialog.status = "connecting";
      if (scenario === "ws-disconnected") { window.spoolServerDialog.status = "disconnected"; window.spoolServerDialog.active = false; }
      window.nativeShow = visible => window.dispatchEvent(new CustomEvent("spool:server-dialog-visible", { detail: visible }));
      window.nativeSelect = id => {
        window.spoolServerDialog = window.nativeProfile(id);
        window.dispatchEvent(new CustomEvent("spool:server-dialog", { detail: window.spoolServerDialog }));
      };
      window.mygo = {
        callWith(method, args, { signal }) {
          window.nativeCalls.push({ method, args, signal: !!signal });
          return this.dispatch(method, args);
        },
        call(method, ...args) {
          window.nativeCalls.push({ method, args, signal: false });
          return this.dispatch(method, args);
        },
        async dispatch(method, args) {
          if (method === "DesktopServers.Snapshot") return window.spoolServerDialog;
          if (method === "DesktopServers.Version") return "fixture";
          if (method === "DesktopServers.Ready") return true;
          if (method === "DesktopServers.Close") { window.nativeShow(false); return true; }
          if (method === "DesktopServers.DelegationPreferences" || method === "DesktopServers.SaveDelegationPreferences") {
            if (scenario === "old" || scenario === "signed-out") return { supported: false };
            const id = args[0];
            if (method === "DesktopServers.DelegationPreferences" && window.nativeFailRead) throw new Error(window.nativeFailRead);
            if (method === "DesktopServers.DelegationPreferences" && window.nativeHoldRead) await window.nativeHoldRead;
            if (method === "DesktopServers.SaveDelegationPreferences") {
              if (window.nativeHoldSave) await window.nativeHoldSave;
              if (window.nativeFailSave) throw new Error(typeof window.nativeFailSave === "string" ? window.nativeFailSave : "Could not load server information");
              if (args[1] !== `owner-${id}`) throw new Error("The signed-in account changed. Reload delegation settings.");
              window.nativePreferences[id] = { ...window.nativePreferences[id], ...args[2] };
            }
            return { supported: true, user: { id: `owner-${id}`, nickname: `Owner ${id}` }, preferences: window.nativeMalformed ? { auto_delegate: "invalid" } : { ...window.nativePreferences[id] } };
          }
          throw new Error(`unexpected native call: ${method}`);
        },
      };
    }, scenario);
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/servers.html`);
    const title = scenario === "add-server" ? "Add server" : scenario === "localized-errors" ? "first · 设置" : "first · Settings";
    await page.getByRole("heading", { name: title, exact: true }).waitFor();
    assert.deepEqual(await page.evaluate(() => window.nativeCalls.filter(call => call.method.includes("DelegationPreferences"))), []);
    await page.evaluate(() => window.nativeShow(true));
    if (scenario === "localized-errors") {
      const alert = page.getByRole("alert"), retry = page.getByRole("button", { name: "重试", exact: true });
      await page.getByRole("tab", { name: "委派与审批", exact: true }).click();
      await alert.waitFor();
      assert.equal(await alert.textContent(), "读取服务器信息失败");
      await page.evaluate(() => { window.nativeFailRead = "The server returned an invalid response"; });
      await retry.click();
      await page.waitForFunction(() => document.querySelector("[role='alert']")?.textContent === "服务返回了无效响应");
      await page.evaluate(() => { window.nativeFailRead = ""; });
      await retry.click();
      const toggle = page.locator(".delegation-preferences [role='switch']").first();
      await toggle.waitFor();
      await page.evaluate(() => { window.nativeFailSave = "Could not load server information"; });
      await toggle.click();
      await alert.waitFor();
      assert.equal(await alert.textContent(), "读取服务器信息失败");
      assert.equal(await toggle.getAttribute("aria-checked"), "false");
      assert.deepEqual(http, []); assert.deepEqual(errors, []);
      return;
    }
    if (!["supported", "connecting", "ws-disconnected"].includes(scenario)) {
      if (scenario === "old" || scenario === "signed-out") await page.waitForFunction(() => window.nativeCalls.some(call => call.method === "DesktopServers.DelegationPreferences") && !document.querySelector(".delegation-preferences"));
      else assert.deepEqual(await page.evaluate(() => window.nativeCalls.filter(call => call.method.includes("DelegationPreferences"))), []);
      assert.equal(await page.getByRole("switch", { name: "Automatically confirm delegated tasks", exact: true }).count(), 0);
      assert.equal(await page.getByRole("tab", { name: "Delegation and approvals", exact: true }).count(), 0);
      assert.equal(await page.getByRole("switch", { name: "Connect to this server", exact: true }).count(), 1);
      assert.equal(await page.getByRole("alert").count(), 0);
      assert.deepEqual(http, []);
      assert.deepEqual(errors, []);
      return;
    }
    const toggle = page.getByRole("switch", { name: "Automatically confirm delegated tasks", exact: true });
    const connectionTab = page.getByRole("tab", { name: "Connection", exact: true });
    const delegationTab = page.getByRole("tab", { name: "Delegation and approvals", exact: true });
    const showDelegation = () => delegationTab.click();
    await connectionTab.waitFor();
    assert.equal(await connectionTab.getAttribute("aria-selected"), "true");
    assert.equal(await page.getByRole("switch", { name: "Connect to this server", exact: true }).count(), 1);
    assert.equal(await page.getByRole("button", { name: "Delete server", exact: true }).count(), 1);
    assert.equal(await toggle.count(), 0, "连接页不同时显示委派设置");
    await showDelegation();
    await toggle.waitFor();
    await page.getByText("Owner first", { exact: true }).waitFor();
    assert.equal(await delegationTab.getAttribute("aria-selected"), "true");
    assert.equal(await page.getByRole("tabpanel", { name: "Delegation and approvals", exact: true }).count(), 1);
    assert.equal(await page.getByRole("switch", { name: "Connect to this server", exact: true }).count(), 0);
    assert.equal(await page.getByRole("button", { name: "Delete server", exact: true }).count(), 0);
    assert.equal(await page.getByRole("dialog").count(), 0);
    const beforeTabSwitch = await page.evaluate(() => window.nativeCalls.filter(call => call.method.includes("DelegationPreferences")).length);
    await delegationTab.press("ArrowLeft");
    await page.getByRole("switch", { name: "Connect to this server", exact: true }).waitFor();
    assert.equal(await toggle.count(), 0);
    await connectionTab.press("ArrowRight");
    await toggle.waitFor();
    assert.equal(await page.evaluate(() => window.nativeCalls.filter(call => call.method.includes("DelegationPreferences")).length), beforeTabSwitch, "切换标签不重新加载或提交委派设置");
    await toggle.click();
    await page.waitForFunction(() => document.querySelector(".delegation-preferences [role='switch']")?.getAttribute("aria-checked") === "true");
    await toggle.click();
    await page.waitForFunction(() => document.querySelector(".delegation-preferences [role='switch']")?.getAttribute("aria-checked") === "false");
    assert.deepEqual(await page.evaluate(() => window.nativeCalls.filter(call => call.method === "DesktopServers.SaveDelegationPreferences")), [
      { method: "DesktopServers.SaveDelegationPreferences", args: ["first", "owner-first", { auto_delegate: true }], signal: false },
      { method: "DesktopServers.SaveDelegationPreferences", args: ["first", "owner-first", { auto_delegate: false }], signal: false },
    ]);
    // 重开或切服不能丢弃正在提交的写入；先等旧写完成，再读取权威值。
    const readCount = await page.evaluate(() => window.nativeCalls.filter(call => call.method === "DesktopServers.DelegationPreferences" && call.args[0] === "first").length);
    await page.evaluate(() => { window.nativeHoldSave = new Promise(resolve => { window.nativeReleaseSave = resolve; }); });
    await toggle.click();
    await page.waitForFunction(() => window.nativeCalls.filter(call => call.method === "DesktopServers.SaveDelegationPreferences").length === 3);
    await connectionTab.click();
    await page.getByRole("switch", { name: "Connect to this server", exact: true }).waitFor();
    await showDelegation();
    assert.equal(await toggle.isDisabled(), true, "切换标签不能解除正在保存的状态");
    assert.equal(await page.evaluate(() => window.nativeCalls.filter(call => call.method === "DesktopServers.SaveDelegationPreferences").length), 3);
    await page.evaluate(() => window.nativeShow(false));
    await toggle.waitFor({ state: "detached" });
    await page.evaluate(() => window.nativeShow(true));
    assert.equal(await connectionTab.getAttribute("aria-selected"), "true", "重开默认回到连接页");
    await showDelegation();
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    assert.equal(await page.evaluate(() => window.nativeCalls.filter(call => call.method === "DesktopServers.DelegationPreferences" && call.args[0] === "first").length), readCount, "旧保存完成前不能读取尚未提交的偏好");
    await page.locator(".delegation-preferences").getByRole("status").waitFor();
    assert.equal(await toggle.count(), 0, "旧保存完成前不显示过期的可编辑开关");
    await page.evaluate(() => window.nativeSelect("second"));
    await showDelegation();
    await page.getByText("Owner second", { exact: true }).waitFor();
    await page.evaluate(() => window.nativeSelect("first"));
    await showDelegation();
    await page.locator(".delegation-preferences").getByRole("status").waitFor();
    assert.equal(await toggle.count(), 0);
    assert.equal(await page.evaluate(() => window.nativeCalls.filter(call => call.method === "DesktopServers.DelegationPreferences" && call.args[0] === "first").length), readCount);
    await page.evaluate(() => { window.nativeHoldSave = null; window.nativeReleaseSave(); });
    await toggle.waitFor();
    assert.equal(await toggle.getAttribute("aria-checked"), "true");
    await toggle.click();
    await page.waitForFunction(() => document.querySelector(".delegation-preferences [role='switch']")?.getAttribute("aria-checked") === "false");
    assert.equal(await page.evaluate(() => window.nativePreferences.first.auto_delegate), false, "较新的关闭操作不能被旧开启覆盖");
    await page.evaluate(() => { window.nativeFailSave = true; });
    await toggle.click();
    await page.getByRole("alert").waitFor();
    assert.equal(await toggle.getAttribute("aria-checked"), "false");
    await page.getByRole("button", { name: "Retry", exact: true }).click();
    await page.getByRole("alert").waitFor({ state: "detached" });
    assert.equal(await toggle.getAttribute("aria-checked"), "false");
    await page.evaluate(() => { window.nativeFailSave = false; window.nativeShow(false); });
    await toggle.waitFor({ state: "detached" });
    await page.evaluate(() => { window.nativePreferences.first.auto_delegate = true; window.nativeShow(true); });
    await showDelegation();
    await toggle.waitFor();
    assert.equal(await toggle.getAttribute("aria-checked"), "true");
    const beforeHeldRead = await page.evaluate(() => window.nativeCalls.filter(call => call.method === "DesktopServers.DelegationPreferences").length);
    await page.evaluate(() => { window.nativeHoldRead = new Promise(resolve => { window.nativeReleaseRead = resolve; }); window.nativeShow(false); });
    await toggle.waitFor({ state: "detached" });
    await page.evaluate(() => window.nativeShow(true));
    await page.waitForFunction(count => window.nativeCalls.filter(call => call.method === "DesktopServers.DelegationPreferences").length === count + 1, beforeHeldRead);
    await page.evaluate(() => { window.nativeHoldRead = null; window.nativeSelect("second"); });
    // 版本会异步追加到标题；等待最终状态，不依赖短暂的无版本中间态。
    await page.getByRole("heading", { name: "second · Settings vfixture", exact: true }).waitFor();
    await showDelegation();
    await page.getByText("Owner second", { exact: true }).waitFor();
    await page.evaluate(() => window.nativeReleaseRead());
    assert.equal(await toggle.getAttribute("aria-checked"), "false");
    assert.equal(await page.getByRole("switch", { name: "Automatically confirm messages to subagents", exact: true }).getAttribute("aria-checked"), "true");
    assert.equal(await page.getByText("Owner first", { exact: true }).count(), 0);
    const bounds = await page.locator(".delegation-preferences").boundingBox();
    assert.ok(bounds.x >= 0 && bounds.x + bounds.width <= 560);
    await connectionTab.click();
    const address = page.getByRole("textbox", { name: "Public HTTPS address", exact: true });
    await address.fill("invalid address");
    await showDelegation();
    const beforeInvalidClose = await page.evaluate(() => window.nativeCalls.filter(call => call.method === "DesktopServers.Close").length);
    await page.getByRole("button", { name: "Close", exact: true }).click();
    await address.waitFor();
    assert.equal(await connectionTab.getAttribute("aria-selected"), "true", "关闭校验失败时返回连接标签");
    assert.equal(await address.evaluate(input => input.validity.valid), false);
    assert.equal(await page.evaluate(() => window.nativeCalls.filter(call => call.method === "DesktopServers.Close").length), beforeInvalidClose);
    assert.deepEqual(http, []);
    assert.deepEqual(errors, []);
  });
});
