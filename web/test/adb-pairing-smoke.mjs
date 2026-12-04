// Production App, shared Desktop/Web event handling, and the Go-generated ADB QR.
import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { promisify } from "node:util";
import { mkdir, writeFile } from "node:fs/promises";
import { createRequire } from "node:module";
import path from "node:path";
import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import {
  createTestViteServer,
  mockDesktopNavigation,
} from "./vite-fixture.mjs";

requireRunTemp();
const root = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  "../..",
);
const require = createRequire(path.join(root, "web/package.json"));
const { chromium, webkit } = require("playwright");
const { stdout } = await promisify(execFile)(
  "go",
  ["run", "./tools/adb-qr-fixture"],
  { cwd: root },
);
const { qr } = JSON.parse(stdout);
const output = path.join(root, "build/artifacts/adb-pairing");
const cleanup = [];
const reports = [];
await mkdir(output, { recursive: true });
const decoder = {
  name: "adb-qr-decoder",
  resolveId: (id) => (id === "/__adb-qr-decoder.js" ? id : undefined),
  load: (id) =>
    id === "/__adb-qr-decoder.js"
      ? `import jsQR from 'jsqr'; export default jsQR;`
      : undefined,
  transform(_source, id) {
    // The native meeting recorder has its own navigation guard, absent here.
    if (id === path.join(root, "web/src/desktop-meetings.ts"))
      return `const snapshot = { supported: false };
        export const useDesktopMeeting = () => ({ snapshot, reload() {} });
        export const controlDesktopMeeting = async () => snapshot;`;
  },
};
const server = await createTestViteServer(
  { after: (fn) => cleanup.push(fn) },
  {
    configFile: false,
    root: path.join(root, "web"),
    plugins: [react(), mockDesktopNavigation(), decoder],
    optimizeDeps: { include: ["jsqr"] },
    server: { host: "127.0.0.1", port: 0 },
  },
);
let browser;
let failure;
try {
  await server.listen();
  const origin = `http://127.0.0.1:${server.httpServer.address().port}`;
  for (const [engine, type, launch] of [
    ["chromium", chromium, { channel: "chrome" }],
    ["webkit", webkit, { executablePath: process.env.WEBKIT_BIN }],
  ]) {
    browser = await type.launch({ ...launch, headless: true });
    for (const [surface, width] of [
      ["web", 1100],
      ["desktop", 1100],
      ["mobile-web", 390],
    ]) {
      const page = await browser.newPage({
        viewport: { width, height: 800 },
        serviceWorkers: "block",
      });
      const errors = [];
      const navigations = [];
      page.on("framenavigated", (frame) => {
        if (frame === page.mainFrame()) navigations.push(frame.url());
      });
      page.on("pageerror", (error) => errors.push(String(error)));
      page.setDefaultTimeout(10000);
      try {
        await page.addInitScript(
          ({ surface }) => {
            localStorage.setItem(
              "spool.ui-preferences.v1",
              JSON.stringify({ language: "zh-CN", theme: "dark" }),
            );
            if (surface === "desktop") {
              window.spoolDesktop = true;
              window.mygo = {
                platform: "darwin",
                locale: "zh-CN",
                on: () => () => {},
              };
              window.spoolDesktopTheme = "dark";
              window.spoolServers = {
                selected: "remote",
                entries: [
                  {
                    id: "remote",
                    name: "Headless",
                    local: false,
                    status: "connected",
                  },
                ],
              };
            }
            window.WebSocket = class {
              readyState = 0;
              constructor(url) {
                if (String(url).includes("/api/events"))
                  window.workspaceSocket = this;
                setTimeout(() => {
                  this.readyState = 1;
                  this.onopen?.({});
                  this.onmessage?.({ data: JSON.stringify({ type: "ready" }) });
                }, 0);
              }
              send() {}
              close() {
                this.readyState = 3;
              }
            };
            const wallNow = Date.now.bind(Date);
            window.wallSkew = 86_400_000;
            Date.now = () => wallNow() + window.wallSkew;
            const monotonicNow = performance.now.bind(performance);
            window.elapsedOffset = 0;
            performance.now = () => monotonicNow() + window.elapsedOffset;
          },
          { surface },
        );
        await page.route("**/api/**", (route) => {
          const endpoint = new URL(route.request().url()).pathname;
          const body =
            endpoint === "/api/me"
              ? { user: { id: "alice", nickname: "Alice" }, csrf: "fixture" }
              : endpoint === "/api/version"
                ? { version: "synthetic" }
                : endpoint === "/api/profiles"
                  ? {
                      revision: 1,
                      people: [{ id: "alice", nickname: "Alice" }],
                    }
                  : endpoint === "/api/navigation"
                    ? {
                        projects: [],
                        chats: [],
                        sidebar: { revision: 1, pinned: [] },
                      }
                    : endpoint === "/api/agents"
                      ? []
                      : {};
          return route.fulfill({
            contentType: "application/json",
            body: JSON.stringify(body),
          });
        });
        await page.goto(origin);
        await page.waitForFunction(
          () =>
            window.workspaceSocket?.readyState === 1 &&
            typeof window.workspaceSocket.onmessage === "function",
        );
        const send = (...data) =>
          page.evaluate((data) => {
            window.workspaceSocket.onmessage({
              data: JSON.stringify({ type: "adb_pairings", data }),
            });
          }, data);
        const first = {
          id: "first",
          device: "Pixel synthetic",
          qr,
          remaining_ms: 30000,
        };
        const second = {
          id: "second",
          device: "Redmi synthetic",
          qr: `${qr}#second`,
          remaining_ms: 20000,
        };
        const dialog = page.getByRole("dialog", {
          name: "将此手机与服务器配对",
          exact: true,
        });
        const close = dialog.getByRole("button", { name: "关闭", exact: true });
        const picker = dialog.getByRole("combobox", {
          name: "选择要配对的设备",
          exact: true,
        });
        const image = dialog.getByRole("img", {
          name: "ADB 配对二维码",
          exact: true,
        });
        const originalFocus = page.locator(".online summary");
        const assertRestored = async () => {
          await dialog.waitFor({ state: "detached" });
          assert.equal(
            await originalFocus.evaluate(
              (node) => node === document.activeElement,
            ),
            true,
          );
        };
        await originalFocus.focus();
        await send(first, second);
        await dialog.waitFor();
        assert.equal(await picker.inputValue(), first.id);
        assert.match(
          await dialog.getByRole("timer").textContent(),
          /30 秒后失效/,
        );
        const decoded = await page.evaluate(async () => {
          const { default: jsQR } = await import("/__adb-qr-decoder.js");
          const image = document.querySelector(".adb-pairing-qr");
          await image.decode();
          const canvas = document.createElement("canvas");
          canvas.width = image.naturalWidth;
          canvas.height = image.naturalHeight;
          const context = canvas.getContext("2d");
          context.drawImage(image, 0, 0);
          return jsQR(
            context.getImageData(0, 0, canvas.width, canvas.height).data,
            canvas.width,
            canvas.height,
          )?.data;
        });
        assert.equal(decoded, "WIFI:T:ADB;S:spool-synthetic;P:012345678901;;");
        const bounds = await dialog.boundingBox();
        assert.ok(
          bounds.x >= 0 &&
            bounds.x + bounds.width <= width &&
            bounds.y >= 0 &&
            bounds.y + bounds.height <= 800,
        );
        await page.screenshot({
          path: path.join(output, `${engine}-${surface}.png`),
        });
        await send(second, { ...first, remaining_ms: 24000 });
        await page.waitForFunction(() =>
          document
            .querySelector('[role="timer"]')
            ?.textContent.includes("24 秒后失效"),
        );
        assert.equal(
          await picker.inputValue(),
          first.id,
          "reorder preserves selection",
        );
        await picker.selectOption(second.id);
        assert.equal(await image.getAttribute("src"), second.qr);
        await page.evaluate(() => {
          window.wallSkew *= -1;
        });
        await send(first, { ...second, remaining_ms: 12000 });
        await page.waitForFunction(() =>
          document
            .querySelector('[role="timer"]')
            ?.textContent.includes("12 秒后失效"),
        );
        assert.equal(
          await picker.inputValue(),
          second.id,
          "refresh preserves selection",
        );
        await send(first);
        await dialog.getByText(first.device, { exact: true }).waitFor();
        assert.equal(
          await image.getAttribute("src"),
          first.qr,
          "removing selection falls back to another invitation",
        );
        await send();
        await assertRestored();

        const manual = { ...first, id: "manual" };
        const alsoManual = { ...second, id: "also-manual" };
        await send(manual, alsoManual);
        await dialog.waitFor();
        await close.click();
        await assertRestored();
        const escape = { ...first, id: "escape" };
        await send(manual, alsoManual, escape);
        await dialog.getByText(escape.device, { exact: true }).waitFor();
        assert.equal(
          await picker.count(),
          0,
          "replayed snapshot preserves all manual dismissals",
        );
        await page.keyboard.press("Escape");
        await assertRestored();

        await send({ ...first, id: "expires" });
        await dialog.waitFor();
        await page.evaluate(() => {
          window.elapsedOffset += 29000;
        });
        await page.waitForFunction(() =>
          document
            .querySelector('[role="timer"]')
            ?.textContent.includes("1 秒后失效"),
        );
        await page.evaluate(() => {
          window.elapsedOffset += 1000;
        });
        await assertRestored();
        assert.deepEqual(errors, []);
        reports.push({
          engine,
          surface,
          qrDecodes: true,
          multipleInvitations: true,
          focusRestored: true,
          wallClockIndependent: true,
        });
      } catch (error) {
        await Promise.allSettled([
          page.screenshot({
            path: path.join(output, `${engine}-${surface}-failure.png`),
          }),
          page
            .locator("dialog")
            .allTextContents()
            .then((dialogs) =>
              console.error({ engine, surface, navigations, errors, dialogs }),
            ),
        ]);
        throw error;
      } finally {
        await page.close();
      }
    }
    await browser.close();
    browser = undefined;
  }
  console.log(JSON.stringify(reports, null, 2));
} catch (error) {
  failure = error;
  throw error;
} finally {
  // Each cleanup must run even when another resource fails to close or the
  // artifact directory is unwritable. Keep the original scenario failure.
  const errors = [];
  for (const finish of [
    () => browser?.close(),
    ...cleanup.reverse(),
    () =>
      writeFile(
        path.join(output, "browser-report.json"),
        JSON.stringify(reports, null, 2) + "\n",
      ),
  ]) {
    try {
      await finish();
    } catch (error) {
      errors.push(error);
    }
  }
  if (errors.length) {
    const error = new AggregateError(
      errors,
      "ADB pairing smoke teardown or report failed",
    );
    if (failure) console.error(error);
    else throw error;
  }
}
