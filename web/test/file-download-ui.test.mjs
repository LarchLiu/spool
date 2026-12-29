import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createTestViteServer } from "./vite-fixture.mjs";
import { FileDownloadStatus, formatDownloadBytes } from "../src/use-file-download.tsx";
import { translator } from "../src/i18n.ts";

const render = notice => renderToStaticMarkup(createElement(FileDownloadStatus, {
  notice, dismiss() {}, cancel() {}, t: translator("zh-CN"),
}));

test("download status exposes determinate progress and a localized cancel action", () => {
  const html = render({ state: "downloading", name: "report.bin", received: 1024, total: 2048, canCancel: true });
  assert.match(html, /<progress[^>]*aria-label="下载进度"/);
  assert.match(html, /value="1024"/);
  assert.match(html, /max="2048"/);
  assert.match(html, /1 KiB.*2 KiB.*50%/);
  assert.match(html, /aria-label="取消下载"/);
  assert.doesNotMatch(html, /已保存到/);
});

test("unknown totals, old hosts and browser handoff never invent completion or controls", () => {
  const unknown = render({ state: "downloading", name: "report.bin", received: 1024, total: 0 });
  assert.match(unknown, /<progress/);
  assert.doesNotMatch(unknown, /<progress[^>]*(?:value|max)=/);
  assert.match(unknown, /1 KiB/);
  assert.doesNotMatch(unknown, /\d+%|aria-label="取消下载"/);
  const old = render({ state: "downloading", name: "report.bin", canCancel: false });
  assert.doesNotMatch(old, /<progress|aria-label="取消下载"/);
  const handed = render({ state: "handed-off", name: "report.bin" });
  assert.match(handed, /交给浏览器/);
  assert.doesNotMatch(handed, /已保存到|<progress|aria-label="取消下载"/);
  assert.equal(formatDownloadBytes(0), "0 B");
  assert.equal(formatDownloadBytes(1536), "1.5 KiB");
  assert.equal(formatDownloadBytes(1024 ** 3), "1 GiB");
});

test("native cancellation remains pending until its actual terminal outcome", () => {
  const cancelling = render({ state: "cancelling", name: "report.bin", canCancel: true });
  assert.match(cancelling, /正在取消/);
  assert.doesNotMatch(cancelling, /已取消下载|已保存到/);
  const cancelled = render({ state: "cancelled", name: "report.bin" });
  assert.match(cancelled, /已取消下载/);
  assert.doesNotMatch(cancelled, /<progress|aria-label="取消下载"/);
  const saved = render({ state: "saved", name: "report.bin", path: "/Downloads/report (2).bin" });
  assert.match(saved, /已保存到 \/Downloads\/report \(2\).bin/);
  assert.doesNotMatch(saved, /<progress|aria-label="取消下载"/);
});

test("browser flow streams progress, cancels partial writes and rejects stale native identities", {
  timeout: 45_000,
  skip: !process.env.CHROME_BIN && "Set CHROME_BIN for the download browser flow",
}, async context => {
  const runtime = fileURLToPath(new URL("../src/runtime.ts", import.meta.url));
  const id = "virtual:file-download-flow";
  const bridge = "\0download-flow-runtime";
  const fixture = `
    import "/src/style.css";
    import { createElement as h } from "react";
    import { createRoot } from "react-dom/client";
    import { useFileDownload, FileDownloadStatus } from "/src/use-file-download.tsx";
    import { translator } from "/src/i18n.ts";
    const mode = new URL(location.href).searchParams.get("native");
    const native = !!mode;
    window.nativeDownloads = []; window.nativeCancellations = [];
    window.fetches = 0; window.written = 0; window.aborted = false; window.sourceCancelled = false;
    if (native) {
      window.spoolDesktop = true; window.spoolDownloadControls = mode === "1"; window.spoolDownloadScope = mode === "1" ? "A".repeat(26) : undefined;
      HTMLAnchorElement.prototype.click = function() { window.nativeDownloads.push(this.href); };
      window.fetch = async (url, options) => { if (options.method !== "HEAD") throw new Error("Native file buffered in JS"); return new Response(null); };
    } else {
      window.showSaveFilePicker = async () => ({ name: "report (2).bin", createWritable: async () => new WritableStream({
        write(chunk) { window.written += chunk.byteLength; },
        close() { window.closeRequested = true; return new Promise(resolve => window.finishClose = resolve); },
        abort() { window.aborted = true; },
      }) });
      window.fetch = async () => {
        window.fetches++; window.closeRequested = false;
        return new Response(new ReadableStream({ start(controller) { window.downloadStream = controller; }, cancel() { window.sourceCancelled = true; } }), { headers: { "Content-Length": "16" } });
      };
    }
    function App() {
      const download = useFileDownload(), t = translator("zh-CN");
      return h("main", {},
        h("button", { onClick: () => download.download("/file?download=1", "report.bin", t) }, "开始下载"),
        h(FileDownloadStatus, { notice: download.notice, dismiss: download.dismiss, cancel: download.cancel, t }));
    }
    createRoot(document.getElementById("root")).render(h(App));`;
  const server = await createTestViteServer(context, {
    root: fileURLToPath(new URL("..", import.meta.url)), configFile: false,
    logLevel: "error", appType: "custom", server: { host: "127.0.0.1", port: 0, watch: null, hmr: false },
    esbuild: { jsx: "automatic" },
    plugins: [{ name: "file-download-flow", enforce: "pre",
      async resolveId(source, importer) {
        if (source === id) return "\0" + id;
        if (/^\.\/runtime(?:\.[jt]s)?$/.test(source)) {
          const resolved = await this.resolve(source, importer, { skipSelf: true });
          if (resolved?.id === runtime) return bridge;
        }
      },
      load(source) {
        if (source === "\0" + id) return fixture;
        if (source === bridge) return `export * from ${JSON.stringify(runtime)};
import { cancelDesktopDownload as sendCancel } from ${JSON.stringify(runtime)};
export function cancelDesktopDownload(id) {
  return sendCancel(id, { spoolDesktop: true, spoolDownloadControls: window.spoolDownloadControls, spoolDownloadScope: window.spoolDownloadScope,
    addEventListener: window.addEventListener.bind(window), removeEventListener: window.removeEventListener.bind(window),
    location: { assign: path => { window.nativeCancellations.push(path); window.dispatchEvent(new CustomEvent('spool:server-navigation-ack', {detail: path})); } } });
}`;
      },
      configureServer(server) { server.middlewares.use((request, response, next) => {
        if (!request.url.startsWith("/download-flow")) return next();
        response.setHeader("Content-Type", "text/html");
        response.end('<div id="root"></div><script type="module" src="/@id/' + id + '"></script>');
      }); },
    }],
  });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
  context.after(() => browser.close());
  const page = await browser.newPage({ locale: "en-US" });
  const origin = `http://127.0.0.1:${server.httpServer.address().port}`;
  await page.goto(origin + "/download-flow");
  await page.getByRole("button", { name: "开始下载" }).click();
  await page.waitForFunction(() => window.fetches === 1);
  await page.evaluate(() => window.downloadStream.enqueue(new Uint8Array(8)));
  await page.waitForFunction(() => window.written === 8);
  const progress = page.getByRole("progressbar", { name: "下载进度" });
  await page.waitForFunction(() => document.querySelector('progress[aria-label="下载进度"]')?.getAttribute("value") === "8");
  assert.equal(await progress.getAttribute("value"), "8");
  assert.equal(await progress.getAttribute("max"), "16");
  assert.match(await page.locator(".file-download-status").innerText(), /50%/);
  await page.getByRole("button", { name: "取消下载" }).click();
  await page.getByText("已取消下载", { exact: true }).waitFor();
  assert.deepEqual(await page.evaluate(() => [window.aborted, window.sourceCancelled]), [true, true]);
  await page.getByRole("button", { name: "开始下载" }).click();
  await page.waitForFunction(() => window.fetches === 2);
  await page.evaluate(() => { window.downloadStream.enqueue(new Uint8Array(16)); window.downloadStream.close(); });
  await page.waitForFunction(() => window.closeRequested);
  assert.doesNotMatch(await page.locator(".file-download-status").innerText(), /已保存到/);
  await page.evaluate(() => window.finishClose());
  await page.getByText("下载完成，已保存到 report (2).bin", { exact: true }).waitFor();

  await page.goto(origin + "/download-flow?native=1");
  await page.getByRole("button", { name: "开始下载" }).click();
  await page.waitForFunction(() => window.nativeDownloads.length === 1);
  const first = await page.evaluate(() => window.nativeDownloads[0]);
  const firstID = new URL(first).searchParams.get("__desktop_download");
  const emit = detail => page.evaluate(detail => window.dispatchEvent(new CustomEvent("spool:download", { detail })), detail);
  await emit({ id: firstID, url: first, state: "downloading", received: 8, total: 16 });
  await page.getByRole("button", { name: "取消下载" }).click();
  await page.waitForFunction(() => window.nativeCancellations.length === 1);
  assert.equal(new URL(await page.evaluate(() => window.nativeCancellations[0]), origin).searchParams.get("id"), firstID);
  assert.match(await page.locator(".file-download-status").innerText(), /正在取消/);
  await emit({ id: firstID, url: first, state: "cancelled" });
  await page.getByText("已取消下载", { exact: true }).waitFor();
  await page.getByRole("button", { name: "开始下载" }).click();
  await page.waitForFunction(() => window.nativeDownloads.length === 2);
  const second = await page.evaluate(() => window.nativeDownloads[1]);
  const secondID = new URL(second).searchParams.get("__desktop_download");
  assert.notEqual(secondID, firstID);
  await emit({ id: firstID, url: first, state: "saved", path: "/Downloads/old.bin" });
  await emit({ id: secondID, url: second, state: "downloading", received: 4, total: 0 });
  await page.waitForFunction(() => document.querySelector(".file-download-progress span")?.textContent === "4 B");
  assert.doesNotMatch(await page.locator(".file-download-status").innerText(), /old.bin|\d+%/);
  assert.equal(await progress.getAttribute("value"), null);
  await emit({ id: secondID, url: second, state: "saved", path: "/Downloads/report (2).bin" });
  await page.getByText("下载完成，已保存到 /Downloads/report (2).bin", { exact: true }).waitFor();

  await page.goto(origin + "/download-flow?native=legacy");
  await page.getByRole("button", { name: "开始下载" }).click();
  await page.waitForFunction(() => window.nativeDownloads.length === 1);
  const legacyURL = await page.evaluate(() => window.nativeDownloads[0]);
  assert.equal(new URL(legacyURL).searchParams.has("__desktop_download"), false);
  await emit({ url: legacyURL, state: "downloading" });
  assert.equal(await page.getByRole("button", { name: "取消下载" }).count(), 0);
  await emit({ url: legacyURL, state: "saved", path: "/Downloads/legacy.bin" });
  await page.getByText("下载完成，已保存到 /Downloads/legacy.bin", { exact: true }).waitFor();
});
