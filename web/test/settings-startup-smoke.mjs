// Exercise settings preloading when native visibility arrives during its first read.
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { createTestViteServer } from "./vite-fixture.mjs";

const root = fileURLToPath(new URL("../", import.meta.url));
const scratch = requireRunTemp();
const { chromium } = createRequire(
  join(
    process.env.SPOOL_NODE_MODULES || join(root, "node_modules"),
    "__settings_startup__.cjs",
  ),
)("playwright");
const cleanup = [];
const server = await createTestViteServer(
  { after: (close) => cleanup.push(close) },
  {
    root,
    logLevel: "error",
    optimizeDeps: { entries: ["desktop.html"] },
    server: {
      host: "127.0.0.1",
      port: 0,
      strictPort: false,
      hmr: false,
      watch: null,
    },
  },
);
let context;
try {
  await server.listen();
  context = await chromium.launchPersistentContext(join(scratch, "chrome"), {
    channel: "chrome",
    headless: true,
    locale: "en-US",
    viewport: { width: 1028, height: 749 },
  });
  const page = context.pages()[0];
  page.setDefaultTimeout(5000);
  const errors = [];
  page.on("pageerror", (error) => errors.push(error.message));
  await page.addInitScript(() => {
    const snapshot = {
      section: "Service",
      settings: {
        server_name: "Preloaded server",
        host: "127.0.0.1",
        port: 8787,
        public_url: "",
        idle_minutes: 15,
      },
      status: { Running: true, Address: "127.0.0.1:8787", Online: [] },
      preferences: { theme: "light", language: "en" },
      update_preferences: {},
      updates: { Enabled: false },
      users: [],
      projects: [],
      agents: [],
      bots: [],
    };
    const listeners = new Map();
    window.fixture = {
      requests: [],
      visible(value) {
        listeners.get("spool:settings-visible")(value);
      },
      hidden(value) {
        Object.defineProperty(document, "hidden", {
          configurable: true,
          value,
        });
        document.dispatchEvent(new Event("visibilitychange"));
      },
    };
    window.mygo = {
      platform: "windows",
      locale: "en",
      on(event, listener) {
        listeners.set(event, listener);
        return () => listeners.delete(event);
      },
      call() {
        throw new Error("Unexpected settings command");
      },
      callWith(method, args, { signal }) {
        if (method !== "DesktopSettings.Snapshot") throw new Error(method);
        return new Promise((resolve, reject) => {
          const request = {
            aborted: false,
            finish() {
              resolve(structuredClone(snapshot));
            },
          };
          window.fixture.requests.push(request);
          signal.addEventListener(
            "abort",
            () => {
              request.aborted = true;
              reject(signal.reason);
            },
            { once: true },
          );
        });
      },
    };
  });
  await page.goto(
    `http://127.0.0.1:${server.httpServer.address().port}/desktop.html`,
  );
  await page.waitForFunction(() => window.fixture.requests.length === 1);
  await page.evaluate(() => {
    window.fixture.visible(false);
    window.fixture.hidden(true);
    window.fixture.requests[0].finish();
  });
  const serverName = page.locator('[data-page="Service"] input').first();
  await serverName.waitFor();
  assert.equal(
    await serverName.inputValue(),
    "Preloaded server",
    "the first snapshot must finish before settings is revealed",
  );
  assert.equal(
    await page.evaluate(() => window.fixture.requests[0].aborted),
    false,
  );

  // Once preloaded, ordinary reads still stop when the settings page is hidden.
  await page.evaluate(() => {
    window.fixture.hidden(false);
    window.fixture.visible(true);
  });
  await page.waitForFunction(() => window.fixture.requests.length === 2);
  await page.evaluate(() => window.fixture.visible(false));
  await page.waitForFunction(() => window.fixture.requests[1].aborted);
  assert.equal(await serverName.inputValue(), "Preloaded server");

  await page.evaluate(() => window.fixture.visible(true));
  await page.waitForFunction(() => window.fixture.requests.length === 3);
  await page.evaluate(() => window.fixture.hidden(true));
  await page.waitForFunction(() => window.fixture.requests[2].aborted);
  assert.equal(await serverName.inputValue(), "Preloaded server");
  assert.deepEqual(errors, []);
  console.log(
    "PASS: settings preloads through visibility changes and cancels later background reads",
  );
} finally {
  try {
    await context?.close();
  } finally {
    for (const close of cleanup.reverse()) await close();
  }
}
