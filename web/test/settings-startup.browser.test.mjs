import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { createTestViteServer } from "./vite-fixture.mjs";

test(
  "设置页慢快照不重叠，启动项推送不被旧快照或保存回复覆盖",
  {
    timeout: 30_000,
    skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
  },
  async (context) => {
    const server = await createTestViteServer(context, {
      root: fileURLToPath(new URL("..", import.meta.url)),
      configFile: false,
      logLevel: "error",
      appType: "custom",
      esbuild: { jsx: "automatic" },
      plugins: [
        {
          name: "settings-startup-fixture",
          resolveId: (id) =>
            id === "virtual:settings-startup" ? "\0settings-startup" : null,
          load(id) {
            if (id !== "\0settings-startup") return;
            return `
          import React from 'react';
          import {createRoot} from 'react-dom/client';
          import {SettingsApp} from '/src/settings-app.tsx';
          import '/src/style.css';
          import '/src/settings.css';
          createRoot(document.getElementById('root')).render(React.createElement(SettingsApp));
        `;
          },
        },
      ],
      server: { host: "127.0.0.1", port: 0, watch: null, hmr: false },
    });
    server.middlewares.use((request, response, next) => {
      if (request.url !== "/settings-startup-fixture") return next();
      response.setHeader("Content-Type", "text/html");
      response.end(
        '<div id="root"></div><script type="module" src="/@id/virtual:settings-startup"></script>',
      );
    });
    await server.listen();
    const { chromium } = await import("playwright");
    const browser = await chromium.launch({
      executablePath: process.env.CHROME_BIN,
      headless: true,
    });
    context.after(() => browser.close());
    const page = await browser.newPage({ locale: "en-US" });
    context.after(() => page.close());
    page.setDefaultTimeout(6000);
    const errors = [];
    page.on("pageerror", (error) => errors.push(error.message));
    await page.route("**/api/**", (route) =>
      route.fulfill({ status: 200, json: {} }),
    );
    await page.addInitScript(() => {
      const listeners = new Map();
      const snapshot = {
        section: "Appearance",
        message: "",
        settings: {
          host: "127.0.0.1",
          port: 8787,
          public_url: "",
          idle_minutes: 30,
          history_cache_mib: 64,
          auto_start: true,
          tsnet_enabled: false,
          tsnet_hostname: "spool-server",
          tsnet_port: 443,
          proxy_enabled: true,
          use_system_proxy: false,
          proxy_url: "",
          no_proxy: "",
        },
        preferences: { theme: "system", language: "en" },
        open_at_login: false,
        open_at_login_loading: true,
        notifications_enabled: false,
        notifications_supported: true,
        update_preferences: {
          automatic_checks: false,
          automatic_installs: false,
          check_interval_minutes: 1440,
        },
        status: {
          Running: true,
          RestartRequired: false,
          Address: "127.0.0.1:8787",
          Error: "",
          Online: [],
        },
        users: [],
        projects: [],
        library: [],
        agents: [],
        updates: { Enabled: false },
        version: "test",
        database: "",
        application_log: "",
        crash_log: "",
        update_log: "",
        github_path: "",
        github_state: "",
        github_message: "",
        github_login: "",
      };
      const fixture = (window.settingsFixture = {
        reads: [],
        saves: [],
        active: 0,
        maxActive: 0,
        aborts: 0,
        emit(name, value) {
          for (const listener of listeners.get(name) ?? []) listener(value);
        },
        hold(list, signal) {
          const reply = structuredClone(snapshot);
          fixture.active++;
          fixture.maxActive = Math.max(fixture.maxActive, fixture.active);
          return new Promise((resolve, reject) => {
            let finished = false;
            const finish = (fn) => {
              if (finished) return;
              finished = true;
              fixture.active--;
              fn();
            };
            list.push(() => finish(() => resolve(reply)));
            signal?.addEventListener(
              "abort",
              () =>
                finish(() => {
                  fixture.aborts++;
                  reject(new DOMException("Canceled", "AbortError"));
                }),
              { once: true },
            );
          });
        },
      });
      window.mygo = {
        on(name, listener) {
          if (!listeners.has(name)) listeners.set(name, new Set());
          listeners.get(name).add(listener);
          return () => listeners.get(name).delete(listener);
        },
        callWith(method, args, { signal }) {
          if (method === "DesktopSettings.Snapshot")
            return fixture.hold(fixture.reads, signal);
          return this.call(method, ...args);
        },
        async call(method, command) {
          if (method === "DesktopSettings.Action") {
            if (command.kind === "navigate") {
              snapshot.section = command.section;
              fixture.emit("spool:settings-visible", true);
              fixture.emit("spool:settings-section", command.section);
            } else if (command.kind === "open-chat")
              fixture.emit("spool:settings-visible", false);
            return true;
          }
          if (method === "DesktopSettings.Execute")
            return fixture.hold(fixture.saves);
          if (method === "DesktopSettings.DelegationPreferences")
            throw new Error("Sign in to your workspace");
          throw new Error("Unexpected native method: " + method);
        },
      };
    });
    await page.clock.install();
    await page.goto(
      `http://127.0.0.1:${server.httpServer.address().port}/settings-startup-fixture`,
    );
    await page.waitForFunction(() => window.settingsFixture.reads.length === 1);

    // 首次快照尚未返回时已收到推送，且导航事件连续触发，不应取消或重叠读取。
    await page.evaluate(() =>
      window.settingsFixture.emit("spool:settings-startup", true),
    );
    await page.locator('[data-section="Network"]').click();
    await page.evaluate(() =>
      window.settingsFixture.emit("spool:settings-section", "Network"),
    );
    await page.clock.runFor(10_000);
    assert.deepEqual(
      await page.evaluate(() => ({
        reads: window.settingsFixture.reads.length,
        active: window.settingsFixture.active,
        aborts: window.settingsFixture.aborts,
      })),
      { reads: 1, active: 1, aborts: 0 },
    );
    await page.evaluate(() => window.settingsFixture.reads[0]());
    await page.waitForFunction(() => window.settingsFixture.reads.length === 2);
    await page.locator(".settings-content").waitFor();
    assert.equal(
      await page
        .locator('[data-section="Network"]')
        .getAttribute("aria-current"),
      "page",
    );
    await page.locator('[data-section="Appearance"]').click();
    const startup = page.getByRole("switch", {
      name: "Open at login",
      exact: true,
    });
    await page.waitForFunction(() => {
      const toggle = document.querySelector(
        '[role="switch"][aria-label="Open at login"]',
      );
      return (
        toggle?.getAttribute("aria-checked") === "true" && !toggle.disabled
      );
    });

    // 已在途快照不能覆盖之后到达的推送，也不能将已就绪的开关重新锁回 loading。
    await page.evaluate(() =>
      window.settingsFixture.emit("spool:settings-startup", false),
    );
    await page.evaluate(() => window.settingsFixture.reads[1]());
    await page.waitForFunction(() => {
      const toggle = document.querySelector(
        '[role="switch"][aria-label="Open at login"]',
      );
      return (
        toggle?.getAttribute("aria-checked") === "false" && !toggle.disabled
      );
    });
    assert.equal(await startup.isDisabled(), false);
    await page.clock.runFor(3001);
    await page.waitForFunction(() => window.settingsFixture.reads.length === 3);
    await page.clock.runFor(10_000);
    assert.equal(
      await page.evaluate(() => window.settingsFixture.reads.length),
      3,
    );

    // 保存回复也走同一个状态合并边界。
    await page.getByRole("button", { name: "Dark", exact: true }).click();
    await page.waitForFunction(() => window.settingsFixture.saves.length === 1);
    await page.evaluate(() => {
      window.settingsFixture.emit("spool:settings-startup", true);
      window.settingsFixture.saves[0]();
    });
    await page.waitForFunction(() => {
      const toggle = document.querySelector(
        '[role="switch"][aria-label="Open at login"]',
      );
      return (
        toggle?.getAttribute("aria-checked") === "true" && !toggle.disabled
      );
    });
    assert.equal(
      await page.evaluate(() => window.settingsFixture.maxActive),
      1,
    );
    await page
      .getByRole("button", { name: "Back to Chat", exact: true })
      .click();
    const readCount = await page.evaluate(
      () => window.settingsFixture.reads.length,
    );
    await page.clock.runFor(10_000);
    assert.equal(
      await page.evaluate(() => window.settingsFixture.reads.length),
      readCount,
    );
    assert.deepEqual(errors, []);
  },
);
