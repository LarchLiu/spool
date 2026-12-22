import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { createTestViteServer } from "./vite-fixture.mjs";

test("Desktop server dialog shows only the current remote version and reloads after reopen", {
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
  const browser = await chromium.launch({
    executablePath: process.env.CHROME_BIN,
    headless: true,
    args: ["--disable-background-networking", "--disable-component-update", "--disable-sync"],
  });
  context.after(() => browser.close());
  const page = await browser.newPage({ locale: "en-US", viewport: { width: 620, height: 760 } });
  page.setDefaultTimeout(6000);
  context.after(() => page.close());
  const profile = (id, active = true) => ({
    server: {
      id, name: id, server_name: id, address: `https://${id}.example`, direct: `https://${id}.example`,
      tailscale: "", relay: "", mode: "direct", enabled: true, automatic: true,
    },
    status: active ? "connected" : "disconnected", selected: true, active,
  });
  const initial = profile("first");
  await page.addInitScript(snapshot => {
    window.spoolServerDialog = snapshot;
    window.versionRequests = [];
    window.versionReplies = new Map();
    window.mygo = {
      call: async method => method === "DesktopServers.Snapshot" ? window.spoolServerDialog : true,
      callWith: (method, args, { signal }) => {
        if (method === "DesktopServers.Snapshot") return Promise.resolve(window.spoolServerDialog);
        if (method === "DesktopServers.DelegationPreferences") return Promise.resolve({ supported: false });
        if (method !== "DesktopServers.Version") return Promise.reject(new Error(`unexpected ${method}`));
        const id = args[0];
        window.versionRequests.push(id);
        return new Promise((resolve, reject) => {
          const finish = value => { signal?.removeEventListener("abort", abort); resolve(value); };
          const abort = () => reject(signal.reason || new DOMException("Aborted", "AbortError"));
          window.versionReplies.set(id, finish);
          if (signal?.aborted) abort();
          else signal?.addEventListener("abort", abort, { once: true });
          if (id === "second") setTimeout(() => finish("2.0.0"), 50);
        });
      },
    };
  }, initial);
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/servers.html`);
  await page.getByRole("heading", { level: 1, name: "first · Settings" }).waitFor();
  assert.equal(await page.getByText(/Server version:/).count(), 0);
  await page.evaluate(() => window.dispatchEvent(new CustomEvent("spool:server-dialog-visible", { detail: true })));
  await page.waitForFunction(() => window.versionRequests.includes("first"));
  await page.evaluate(() => {
    window.spoolServerDialog = {
      ...window.spoolServerDialog,
      server: { ...window.spoolServerDialog.server, id: "second", name: "second", server_name: "second", address: "https://second.example", direct: "https://second.example" },
    };
    window.dispatchEvent(new CustomEvent("spool:server-dialog", { detail: window.spoolServerDialog }));
  });
  await page.getByRole("heading", { level: 1, name: "second · Settings v2.0.0" }).waitFor();
  await page.evaluate(() => window.versionReplies.get("first")?.("1.0.0"));
  assert.equal(await page.getByRole("heading", { level: 1, name: "second · Settings v2.0.0" }).count(), 1);
  assert.equal(await page.getByText(/Server version:/).count(), 0);

  await page.evaluate(() => window.dispatchEvent(new CustomEvent("spool:server-dialog-visible", { detail: false })));
  await page.evaluate(() => window.dispatchEvent(new CustomEvent("spool:server-dialog-visible", { detail: true })));
  await page.waitForFunction(() => window.versionRequests.filter(id => id === "second").length === 2);
  await page.evaluate(() => window.versionReplies.get("second")?.("2.1.0"));
  await page.getByRole("heading", { level: 1, name: "second · Settings v2.1.0" }).waitFor();

  await page.evaluate(() => {
    window.spoolServerDialog = {
      ...window.spoolServerDialog,
      status: "disconnected",
      active: false,
    };
    window.dispatchEvent(new CustomEvent("spool:server-dialog", { detail: window.spoolServerDialog }));
  });
  await page.getByRole("heading", { level: 1, name: "second · Settings" }).waitFor();
  assert.deepEqual(await page.evaluate(() => window.versionRequests), ["first", "second", "second"]);
});
