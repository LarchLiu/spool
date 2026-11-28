// Verify the production sidebar using synthetic web pages and disposable browsers.
import assert from "node:assert/strict";
import { mkdir, writeFile } from "node:fs/promises";
import path from "node:path";
import { createRequire } from "node:module";
import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { createTestViteServer } from "./vite-fixture.mjs";

requireRunTemp();
const root = fileURLToPath(new URL("../../", import.meta.url));
const { chromium, webkit } = createRequire(path.join(process.env.SPOOL_NODE_MODULES || path.join(root, "web/node_modules"), "__web_panel__.cjs"))("playwright");
const output = path.join(root, "build/artifacts/web-panel");
const cleanup = [], reports = [];
const projectLayout = () => {
  const panel = document.querySelector(".file-workspace-panel");
  const split = panel.querySelector(".has-preview");
  const tree = split.querySelector(".file-tree-pane");
  const preview = split.querySelector(".file-preview-pane");
  return [panel, split, tree, preview].map(node => {
    const { x, y, width, height } = node.getBoundingClientRect();
    return { x, y, width, height };
  });
};
const source = `
import React,{useState} from 'react';import {createRoot} from 'react-dom/client';
import {FileSidebar} from '/src/file-sidebar.tsx';import {translator} from '/src/i18n.ts';import '/src/style.css';
const params=new URL(location.href).searchParams;const t=translator('en');
document.documentElement.dataset.theme=params.get('theme');
if(params.has('desktop'))window.spoolDesktop=true;
function Scene(){const [selection,setSelection]=useState(null),[active,setActive]=useState(true);
window.selectFile=()=>setSelection({target:{path:'readme.txt'},request:Date.now(),scope:'p'});
window.setSidebarActive=setActive;
return <div className={'app left-collapsed'+(active?'':' right-collapsed')} style={{'--right-panel-width':'460px'}}><main className="workspace"/><FileSidebar
 project={params.has('empty')?undefined:{id:'p',name:'Project'}} onSelectWorkspace={()=>{}} onRefreshWorkspace={()=>{}}
 active={active} mobileOpen={active} width={460} selection={selection} t={t} theme={params.get('theme')||'light'}
 onOpen={target=>setSelection({target,request:Date.now(),scope:'p'})} onClose={()=>setActive(false)} onResize={()=>{}} onClear={()=>setSelection(null)}/></div>}
createRoot(document.getElementById('root')).render(<Scene/>);`;
const crossOriginURL = "https://example.test/web-panel";
const preview = `<!doctype html><meta name="viewport" content="width=device-width,initial-scale=1"><style>body{font:16px system-ui;margin:24px;color:#183248;background:#f5f9fc}button,input{font:inherit;padding:8px;margin:8px 0}h1{font-size:24px}</style><h1>Project preview</h1><p>Synthetic Web panel fixture</p><button onclick="this.textContent=String(Number(this.textContent)+1)">0</button><br><input aria-label="Page note" placeholder="Keep this note"><p id="isolation"></p><script>try{parent.document.querySelector('main');document.querySelector('#isolation').textContent='Workspace exposed'}catch{document.querySelector('#isolation').textContent='Workspace isolated'}</script><a href="/__next">Next page</a>`;
const plugin = {
  name: "web-panel-fixture",
  resolveId: id => id === "/__web-panel.tsx" ? id : undefined,
  load: id => id === "/__web-panel.tsx" ? source : undefined,
  configureServer(server) {
    server.middlewares.use(async (req, res, next) => {
      if (req.url.startsWith("/__preview")) { res.setHeader("Content-Type", "text/html"); res.end(preview); return; }
      if (req.url === "/__next") { res.setHeader("Content-Type", "text/html"); res.end(`<h1>Next fixture page</h1><a href="${crossOriginURL}">Visit another origin</a>`); return; }
      if (req.url.startsWith("/__blocked")) { res.setHeader("X-Frame-Options", "DENY"); res.setHeader("Content-Type", "text/html"); res.end("<h1>External only</h1>"); return; }
      if (!req.url.startsWith("/__web-panel?")) return next();
      res.setHeader("Content-Type", "text/html");
      res.end(await server.transformIndexHtml(req.url, '<!doctype html><meta name="viewport" content="width=device-width,initial-scale=1"><div id="root"></div><script type="module" src="/__web-panel.tsx"></script>'));
    });
  },
};
const server = await createTestViteServer({ after: fn => cleanup.push(fn) }, {
  configFile: false, root: path.join(root, "web"), plugins: [react(), plugin], server: { host: "127.0.0.1", port: 0 },
});
let browser;
try {
  await mkdir(output, { recursive: true }); await server.listen();
  const origin = `http://127.0.0.1:${server.httpServer.address().port}`;
  for (const [engine, driver, width, theme, extra] of [
    ["chromium", chromium, 1280, "light", ""], ["chromium", chromium, 320, "light", ""],
    ["chromium", chromium, 1280, "dark", ""], ["chromium", chromium, 390, "dark", ""],
    ["webkit", webkit, 1280, "light", "&desktop=1"], ["chromium", chromium, 390, "light", "&empty=1"],
    ["chromium", chromium, 1280, "light", "&compact=1"], ["webkit", webkit, 1280, "dark", "&desktop=1&compact=1"],
  ]) {
    browser = await driver.launch({ ...(engine === "chromium" ? { channel: "chrome" } : process.env.WEBKIT_BIN ? { executablePath: process.env.WEBKIT_BIN } : {}), headless: true });
    const context = await browser.newContext({ viewport: { width, height: extra.includes("compact") ? 420 : 900 } });
    const page = await context.newPage(); const errors = [];
    page.on("pageerror", error => errors.push(String(error)));
    page.setDefaultTimeout(15000);
    try {
      await page.route("**/api/**", route => {
        const file = new URL(route.request().url()).pathname.endsWith("/file");
        return route.fulfill({ contentType: "application/json", body: JSON.stringify(file ? {
          path: "readme.txt", name: "readme.txt", kind: "text", media_type: "text/plain", content: "Project contents", size: 16,
        } : { entries: [{ path: "readme.txt", name: "readme.txt", kind: "file" }] }) });
      });
      await page.route(crossOriginURL, route => route.fulfill({
        contentType: "text/html", body: "<h1>Cross-origin fixture page</h1>",
      }));
      await page.addInitScript(() => {
        if (window === window.top && location.pathname === "/__web-panel") {
          localStorage.setItem("spool.file-preview-split.v1", "0.15");
          // Loopback HTTP is treated as secure; simulate plain HTTP elsewhere.
          Object.defineProperty(Crypto.prototype, "randomUUID", { value: undefined });
        }
      });
      await page.goto(`${origin}/__web-panel?theme=${theme}${extra}`);
      const button = name => page.getByRole("button", { name, exact: true });
      const panel = page.locator(".web-panel");
      let layout;
      if (!extra.includes("empty")) {
        await page.locator('[data-item-path="readme.txt"]').click();
        await page.getByRole("region", { name: "File preview", exact: true }).waitFor();
        await button("Search files").click();
        await page.getByRole("searchbox", { name: "Search files", exact: true }).fill("readme");
        const webBounds = await button("Web").boundingBox();
        const searchBounds = await page.getByRole("searchbox", { name: "Search files", exact: true }).boundingBox();
        assert.ok(webBounds.x >= searchBounds.x + searchBounds.width, "Web control stays beside file search at narrow widths");
        layout = await page.evaluate(projectLayout);
      }
      await button("Web").click(); await panel.waitFor();
      if (layout) {
        assert.equal(await page.getByRole("tree", { name: "Project file tree" }).count(), 0, "inactive Project controls stay out of the accessibility tree");
      }
      const address = page.getByRole("textbox", { name: "Web address", exact: true });
      assert.equal(await address.evaluate(node => node === document.activeElement), true);
      assert.equal(await page.locator(".web-panel-frame").count(), 0);
      assert.equal(await button("Close web page").count(), 0);
      assert.equal(await button("Refresh page").count(), 0);
      await address.fill("javascript:alert(1)"); await address.press("Enter");
      assert.equal(await address.getAttribute("aria-invalid"), "true");
      await page.getByRole("alert").waitFor();
      assert.equal(await page.locator(".web-panel-frame").count(), 0);
      await address.fill(`${origin}/__preview`); await button("Go to address").click();
      const frame = page.frameLocator(".web-panel-frame");
      await frame.getByRole("heading", { name: "Project preview" }).waitFor();
      await frame.getByText("Workspace isolated", { exact: true }).waitFor();
      const externalBounds = await page.getByRole("link", {name: "Open in Browser", exact: true}).boundingBox();
      const goBounds = await button("Go to address").boundingBox();
      const closeBounds = await button("Close web page").boundingBox();
      assert.ok(closeBounds.x >= goBounds.x + goBounds.width, "page close action follows Go in the URL row");
      assert.ok(externalBounds.x >= closeBounds.x + closeBounds.width, "external browser action is rightmost in the URL row");
      assert.ok(Math.abs(externalBounds.y - goBounds.y) < 2, "URL actions stay on one row");
      await frame.getByRole("button", { name: "0", exact: true }).click();
      await frame.getByRole("textbox", { name: "Page note" }).fill("Preserve page state");
      const bounds = await page.locator(".file-sidebar").boundingBox();
      assert.ok(bounds.x >= -1 && bounds.x + bounds.width <= width + 1);
      assert.equal(await page.locator(".web-panel").evaluate(node => node.scrollWidth <= node.clientWidth), true);
      await page.locator(".file-sidebar").screenshot({ path: path.join(output, `${engine}-${width}-${theme}${extra.includes("empty") ? "-empty" : ""}${extra.includes("compact") ? "-compact" : ""}.png`) });
      if (layout) {
        await button("Project panel").evaluate(node => node.addEventListener("click", () => {
          window.projectFrames = [];
          const sample = () => {
            const panel = document.querySelector(".file-workspace-panel");
            const split = panel.querySelector(".has-preview");
            window.projectFrames.push([panel, split, split.querySelector(".file-tree-pane"), split.querySelector(".file-preview-pane")].map(node => {
              const { x, y, width, height } = node.getBoundingClientRect();
              return { x, y, width, height };
            }));
            if (window.projectFrames.length < 10) requestAnimationFrame(sample);
          };
          requestAnimationFrame(sample);
        }, { once: true }));
      }
      await button("Project panel").click();
      if (!extra.includes("empty")) {
        await page.waitForFunction(() => window.projectFrames?.length === 10);
        for (const frame of await page.evaluate(() => window.projectFrames))
          assert.deepEqual(frame, layout, "Project geometry stays stable from the first frame after returning from Web");
        assert.equal(await page.getByRole("searchbox", { name: "Search files", exact: true }).inputValue(), "readme");
        await page.getByRole("region", { name: "File preview", exact: true }).waitFor();
      } else await page.getByText("Choose a project to browse its files.", { exact: true }).waitFor();
      await button("Web").click();
      assert.equal(await frame.getByRole("textbox", { name: "Page note" }).inputValue(), "Preserve page state");
      assert.equal(await frame.getByRole("button", { name: "1", exact: true }).count(), 1);
      await button("Collapse file sidebar").click();
      await panel.waitFor({ state: "hidden" });
      await page.evaluate(() => window.setSidebarActive(true));
      await panel.waitFor();
      assert.equal(await frame.getByRole("textbox", { name: "Page note" }).inputValue(), "Preserve page state");
      await frame.getByRole("link", { name: "Next page" }).click();
      await frame.getByRole("heading", { name: "Next fixture page" }).waitFor();
      await frame.getByRole("link", { name: "Visit another origin" }).click();
      await frame.getByRole("heading", { name: "Cross-origin fixture page" }).waitFor();
      assert.equal(await button("Refresh page").count(), 0);
      assert.equal(await address.inputValue(), `${origin}/__preview`);
      assert.equal(await page.getByRole("link", { name: "Open in Browser" }).getAttribute("href"), `${origin}/__preview`);
      await button("Project panel").click(); await button("Web").click();
      await frame.getByRole("heading", { name: "Cross-origin fixture page" }).waitFor();
      await button("Go to address").click();
      await frame.getByRole("button", { name: "0", exact: true }).waitFor();
      assert.equal(await frame.getByRole("textbox", { name: "Page note" }).inputValue(), "");
      await address.fill("javascript:alert(1)"); await address.press("Enter");
      await page.getByRole("alert").waitFor();
      await button("Close web page").click();
      assert.equal(await panel.isVisible(), true, "closing the page keeps the Web panel open");
      assert.equal(await page.locator(".web-panel-frame").count(), 0, "closing the page removes its browsing context");
      assert.equal(await address.inputValue(), "");
      assert.equal(await address.evaluate(node => node === document.activeElement), true);
      assert.equal(await page.getByRole("alert").count(), 0);
      assert.equal(await button("Close web page").count(), 0);
      assert.equal(await page.getByRole("link", { name: "Open in Browser" }).count(), 0);
      await button("Project panel").click(); await button("Web").click();
      assert.equal(await page.locator(".web-panel-frame").count(), 0, "switching panels cannot restore a closed page");
      await address.fill(`${origin}/__preview`); await address.press("Enter");
      await frame.getByRole("button", { name: "0", exact: true }).waitFor();
      assert.equal(await frame.getByRole("textbox", { name: "Page note" }).inputValue(), "");
      await address.fill(`${origin}/__blocked`); await address.press("Enter");
      const external = page.getByRole("link", { name: "Open in Browser", exact: true });
      assert.equal(await external.getAttribute("href"), `${origin}/__blocked`);
      const popupPromise = context.waitForEvent("page"); await external.click(); const popup = await popupPromise;
      await popup.getByRole("heading", { name: "External only" }).waitFor(); await popup.close();
      if (!extra.includes("empty")) {
        await page.evaluate(() => window.selectFile());
        await page.getByRole("tab", { name: "Project panel", exact: true }).waitFor();
        assert.equal(await panel.isVisible(), false);
      }
      assert.deepEqual(errors, []);
      reports.push({ engine, width, theme, compact: extra.includes("compact"), emptyProject: extra.includes("empty"), passed: true });
    } finally { await context.close(); await browser.close(); browser = undefined; }
  }
  await writeFile(path.join(output, "browser-report.json"), JSON.stringify(reports, null, 2) + "\n");
  console.log(`Verified Web/Project switching, page closing/reopening, URL validation, sandboxing, iframe navigation and external fallback in ${reports.length} browser scenes.`);
} finally {
  await browser?.close(); for (const finish of cleanup.reverse()) await finish();
}
