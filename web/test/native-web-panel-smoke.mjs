import assert from "node:assert/strict";
import { createRequire } from "node:module";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { createTestViteServer } from "./vite-fixture.mjs";

requireRunTemp();
const web = fileURLToPath(new URL("../", import.meta.url));
const { chromium, webkit } = createRequire(
  path.join(
    process.env.SPOOL_NODE_MODULES || path.join(web, "node_modules"),
    "__panel__.cjs",
  ),
)("playwright");
const cleanups = [];
const server = await createTestViteServer(
  { after: (fn) => cleanups.push(fn) },
  {
    root: web,
    configFile: false,
    server: { host: "127.0.0.1", port: 0 },
    plugins: [
      {
        name: "native-web-panel-fixture",
        configureServer(server) {
          server.middlewares.use((req, res, next) => {
            if (req.url !== "/__native-panel") return next();
            res.setHeader("Content-Type", "text/html");
            res.end(
              '<!doctype html><meta name="viewport" content="width=device-width,initial-scale=1"><div id="root"></div><script type="module" src="/__native-panel-fixture.js"></script>',
            );
          });
        },
        resolveId(id) {
          return id === "/__native-panel-fixture.js" ? id : undefined;
        },
        load(id) {
          if (id !== "/__native-panel-fixture.js") return;
          return `
          import React from 'react';
          import { createRoot } from 'react-dom/client';
          import { useNativeWebPanel } from '/src/native-web-panel.ts';
          import '/src/style.css';
          window.spoolDesktop = true;
          window.spoolNativeWebPanel = true;
          window.hints = [];
          window.acknowledge = true;
          const send = (hint) => {
            hints.push(hint);
            if (acknowledge) window.dispatchEvent(new CustomEvent('spool:web-panel', {
              detail: { request: hint.id, url: hint.url, failed: false },
            }));
          };
          function Scene() {
            const [active, setActive] = React.useState(false);
            const [url, setURL] = React.useState('https://example.org/');
            const [revision, revise] = React.useState(0);
            const { slot, status } = useNativeWebPanel(active, url, revision, 'navigate', send);
            return React.createElement('div', { className: 'app right-collapsed' },
              React.createElement('button', { id: 'open', onClick: () => setActive(true) }, 'Open'),
              React.createElement('button', { id: 'retry', onClick: () => revise((n) => n + 1) }, 'Retry'),
              React.createElement('button', { id: 'close', onClick: () => { setURL(''); revise((n) => n + 1); } }, 'Close page'),
              React.createElement('button', { id: 'navigate', onClick: () => { setURL('https://example.org/'); revise((n) => n + 1); } }, 'Navigate'),
              React.createElement('aside', { className: 'file-sidebar' + (active ? ' open' : '') },
                url && React.createElement('div', { id: 'slot', ref: slot, style: {width:'100%',height:'70vh'} })),
              status?.failed && React.createElement('p', { role: 'alert' }, 'Not acknowledged'));
          }
          createRoot(document.getElementById('root')).render(React.createElement(Scene));`;
        },
      },
    ],
    optimizeDeps: { include: ["react", "react-dom/client"] },
  },
);

try {
  await server.listen();
  for (const [driver, options] of [
    [chromium, { channel: "chrome" }],
    [
      webkit,
      process.env.WEBKIT_BIN ? { executablePath: process.env.WEBKIT_BIN } : {},
    ],
  ]) {
    const browser = await driver.launch(options);
    try {
      const page = await browser.newPage({
        viewport: { width: 780, height: 800 },
      });
      await page.addInitScript(() => {
        // Native views can run in insecure contexts even though this fixture uses loopback.
        Object.defineProperty(Crypto.prototype, "randomUUID", { value: undefined });
      });
      await page.goto(
        `http://127.0.0.1:${server.httpServer.address().port}/__native-panel`,
      );
      await page.locator("#open").evaluate((button) => button.click());
      await page.waitForFunction(
        () => hints.at(-1)?.visible && hints.at(-1).bounds[2] > 0.99,
      );
      assert.ok(
        await page.evaluate(() =>
          hints.some((hint) => hint.visible && hint.bounds[2] < 0.95),
        ),
        "native surface should follow intermediate widths",
      );
      await page.evaluate(() => {
        const backdrop = document.createElement("div");
        backdrop.className = "chat-menu-backdrop";
        const menu = document.createElement("div");
        menu.role = "menu";
        menu.style.cssText =
          "position:fixed;left:0;top:0;width:10px;height:10px";
        document.body.append(backdrop, menu);
        backdrop.onclick = () => {
          backdrop.remove();
          menu.remove();
        };
      });
      await page.waitForFunction(() => !hints.at(-1).visible);
      await page
        .locator(".chat-menu-backdrop")
        .evaluate((node) => node.click());
      await page.waitForFunction(() => hints.at(-1).visible);
      await page.locator("#close").evaluate((button) => button.click());
      await page.waitForFunction(() => hints.at(-1).action === "close");
      const closed = await page.evaluate(() => hints.at(-1));
      assert.equal(closed.visible, false);
      assert.equal(closed.url, "");
      assert.deepEqual(closed.bounds, [0, 0, 0, 0]);
      assert.equal(await page.locator("#slot").count(), 0);
      await page.locator("#navigate").evaluate((button) => button.click());
      await page.waitForFunction(() => hints.at(-1).visible && hints.at(-1).action === "navigate");
      assert.notEqual(await page.evaluate(() => hints.at(-1).command), closed.command);
      await page.evaluate(() => {
        window.acknowledge = false;
      });
      await page.locator("#retry").evaluate((button) => button.click());
      await page.getByRole("alert").waitFor();
      assert.equal(
        await page.evaluate(
          () => hints.filter((hint) => hint.id === hints.at(-1).id).length,
        ),
        5,
      );
    } finally {
      await browser.close();
    }
  }
  console.log(
    "Native bridge verified with Chrome and WebKit: slide-in bounds, menu backdrop, page close/reopen, and bounded unacknowledged requests.",
  );
} finally {
  for (const finish of cleanups.reverse()) await finish();
}
