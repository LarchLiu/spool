// Deterministic voice-control visuals and layout across playback states.
import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
import { createRequire } from "node:module";
import path from "node:path";
import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { createTestViteServer } from "./vite-fixture.mjs";

requireRunTemp();
const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../..");
const require = createRequire(path.join(root, "web/package.json"));
const { chromium } = require("playwright");
const output = path.join(root, "build/artifacts/voice-player");
const cleanup = [];
const fixturePath = "/voice-player-fixture.html";
const server = await createTestViteServer({ after: fn => cleanup.push(fn) }, {
  configFile: false,
  root: path.join(root, "web"),
  plugins: [react(), {
    name: "voice-player-fixture",
    configureServer(server) {
      server.middlewares.use(async (req, res, next) => {
        if (req.url?.split("?")[0] !== fixturePath) return next();
        const html = `<!doctype html><html><head><meta name="viewport" content="width=device-width, initial-scale=1"></head><body>
          <div id="root" style="padding:12px"></div><script type="module">
          import React from "react";
          import { createRoot } from "react-dom/client";
          import { VoiceMessageBubble } from "/src/voice-message.tsx";
          import "/src/style.css";
          const query = new URLSearchParams(location.search);
          document.documentElement.dataset.theme = query.get("theme");
          createRoot(document.getElementById("root")).render(React.createElement(VoiceMessageBubble, {
            voice: { id: "clip", url: "/fixture.wav", duration_ms: Number(query.get("ms")), waveform: [20,45,80,60,30,50,75,40] },
            text: "A recorded voice message", t: text => text
          }));
          </script></body></html>`;
        res.setHeader("Content-Type", "text/html");
        res.end(await server.transformIndexHtml(req.url, html));
      });
    },
  }],
  server: { host: "127.0.0.1", port: 0 },
});
let browser;
try {
  await mkdir(output, { recursive: true });
  await server.listen();
  browser = await chromium.launch({ channel: "chrome", headless: true });
  const page = await browser.newPage({ viewport: { width: 360, height: 240 }, deviceScaleFactor: 2 });
  const errors = [];
  page.on("pageerror", error => errors.push(String(error)));
  await page.addInitScript(() => {
    window.Audio = class extends EventTarget {
      currentTime = 0;
      duration = 754;
      readyState = 1;
      ended = false;
      constructor() { super(); window.__audio = this; }
      play() { return Promise.resolve(); }
      pause() { this.dispatchEvent(new Event("pause")); }
      removeAttribute() {}
      load() {}
    };
  });
  const origin = `http://127.0.0.1:${server.httpServer.address().port}`;
  for (const width of [320, 360, 412, 1280]) for (const theme of ["light", "dark"]) {
    await page.setViewportSize({ width, height: 240 });
    for (const [duration, total, current] of [[4200, "0:04", "0:02"], [754000, "12:34", "00:05"]]) {
      await page.goto(`${origin}${fixturePath}?theme=${theme}&ms=${duration}`);
      const bubble = page.locator(".voice-bubble");
      const timer = bubble.locator(".voice-duration");
      await page.getByRole("button", { name: "Play voice message" }).waitFor();
      await page.evaluate(() => document.fonts.ready);
      assert.equal(await timer.textContent(), total);
      const metrics = () => bubble.evaluate(el => {
        const box = selector => {
          const { x, width } = el.querySelector(selector).getBoundingClientRect();
          return { x, width };
        };
        return { waveform: box(".voice-waveform"), time: box(".voice-duration") };
      });
      const before = await metrics();
      const colors = await bubble.locator(".voice-play-btn").evaluate(el => {
        const css = getComputedStyle(el), icon = getComputedStyle(el.querySelector("svg"));
        return { background: css.backgroundColor, foreground: css.color, fill: icon.fill, strokeWidth: icon.strokeWidth,
          width: el.getBoundingClientRect().width, glyphWidth: el.querySelector("svg").getBoundingClientRect().width };
      });
      assert.equal(colors.background, theme === "dark" ? "rgb(208, 208, 206)" : "rgb(48, 51, 46)");
      assert.equal(colors.foreground, theme === "dark" ? "rgb(36, 36, 35)" : "rgb(255, 255, 255)");
      assert.equal(colors.fill, colors.foreground);
      assert.equal(colors.strokeWidth, "0px");
      assert.equal(colors.width, 32);
      assert.equal(colors.glyphWidth, 15);
      if (duration === 754000) await bubble.screenshot({ path: path.join(output, `web-${width}-${theme}-idle.png`) });

      await page.getByRole("button", { name: "Play voice message" }).click();
      await page.getByRole("button", { name: "Pause voice message" }).waitFor();
      await page.evaluate(seconds => {
        window.__audio.currentTime = seconds;
        window.__audio.dispatchEvent(new Event("timeupdate"));
      }, duration === 4200 ? 2 : 5);
      await page.waitForFunction(text => document.querySelector(".voice-duration").textContent === text, current);
      assert.deepEqual(await metrics(), before, "Playing keeps the waveform and timer in place");
      if (duration === 754000) await bubble.screenshot({ path: path.join(output, `web-${width}-${theme}-playing.png`) });
      await page.getByRole("button", { name: "Pause voice message" }).click();
      assert.equal(await timer.textContent(), total);
      assert.deepEqual(await metrics(), before, "Pausing restores the total without shifting the layout");
      await page.getByRole("button", { name: "Play voice message" }).click();
      await page.getByRole("button", { name: "Pause voice message" }).waitFor();
      await page.evaluate(() => {
        window.__audio.ended = true;
        window.__audio.dispatchEvent(new Event("ended"));
      });
      await page.getByRole("button", { name: "Play voice message" }).waitFor();
      assert.equal(await timer.textContent(), total);
      assert.deepEqual(await metrics(), before, "Completion restores the total without shifting the layout");
    }
  }
  assert.deepEqual(errors, []);
  console.log("PASS: filled voice controls, theme colors and stable padded playback times at mobile and desktop widths.");
} finally {
  await browser?.close();
  for (const dispose of cleanup.reverse()) await dispose();
}
