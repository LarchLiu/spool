// Real pointer input against the production tabs. Run through tools/run.sh.
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { mkdir, writeFile } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import {
  createTestViteServer,
  mockDesktopNavigation,
} from "./vite-fixture.mjs";

requireRunTemp();
const root = fileURLToPath(new URL("../..", import.meta.url));
const require = createRequire(
  path.join(
    process.env.SPOOL_NODE_MODULES || path.join(root, "web/node_modules"),
    "__tabs__.cjs",
  ),
);
const { chromium, webkit } = require("playwright");
const { PNG } = require("pngjs");
const engines = [
  ["chromium", chromium, { channel: "chrome" }],
  ["webkit", webkit, { executablePath: process.env.WEBKIT_BIN }],
].filter(
  ([engine]) =>
    !process.env.SPOOL_SMOKE_ENGINE ||
    process.env.SPOOL_SMOKE_ENGINE === engine,
);
assert.ok(engines.length, "SPOOL_SMOKE_ENGINE must be chromium or webkit");
const cleanup = [];
const output = path.join(root, "build/artifacts/segmented-tabs");
const fixturePath = "/__server-tabs-fixture.js";
const fixture = {
  name: "server-tabs-pointer-fixture",
  resolveId(id) {
    if (id === fixturePath) return id;
  },
  load(id) {
    if (id !== fixturePath) return;
    return `
import { createElement, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { SegmentedTabs } from '/src/segmented-tabs.tsx';
import { DesktopServerTabs } from '/src/desktop-servers.tsx';
import '/src/style.css';
const initialOptions = Array.from({ length: 8 }, (_, i) => ({ id: 'server-' + i, value: 'server-' + i, label: 'Server ' + i, activateCurrent: true }));
window.fixtureSelections = [];
function Fixture() {
  const [options, setOptions] = useState(initialOptions);
  const [value, select] = useState(options[0].value);
  const [width, resize] = useState(298);
  const [, rerender] = useState(0);
  window.fixtureSelect = select;
  window.fixtureConfigure = ({ disabledLast = false, longLast = false, longFirst = false, trusted = false } = {}) => setOptions(initialOptions.map((option, i) => ({ ...option, disabled: disabledLast && i === 7, className: trusted && i === 1 ? 'desktop-federation-target' : undefined, label: (longLast && i === 7) || (longFirst && i === 0) ? 'A very long server name that must stay inside the viewport' : option.label })));
  window.fixtureResize = resize;
  window.fixtureRerender = () => rerender(n => n + 1);
  return createElement('main', { style: { width, margin: 24 } },
    createElement(SegmentedTabs, {
      label: 'Servers', navigation: true, className: 'desktop-server-tabs',
      options, value, onChange(id) { window.fixtureSelections.push(id); select(id); },
      trailing: createElement('a', { href: '#add', className: 'icon desktop-server-add', 'aria-label': 'Add server' }, '+'),
    }),
    createElement('output', null, value));
}
window.spoolDesktop = true;
window.spoolServers = {
  selected: 'server-0',
  entries: initialOptions.map((option, index) => ({ id: option.value, name: option.label, local: index === 0, status: 'connected' })),
};
createRoot(document.getElementById('root')).render(location.pathname === '/production-server-tabs-fixture'
  ? createElement('main', { style: { width: 220, margin: 24 } }, createElement(DesktopServerTabs, { t: key => key }))
  : createElement(Fixture));`;
  },
  configureServer(server) {
    server.middlewares.use(async (request, response, next) => {
      if (
        !["/server-tabs-fixture", "/production-server-tabs-fixture"].includes(
          request.url,
        )
      )
        return next();
      response.setHeader("Content-Type", "text/html");
      response.end(
        await server.transformIndexHtml(
          request.url,
          `<div id="root"></div><script type="module" src="${fixturePath}"></script>`,
        ),
      );
    });
  },
};
const navigation = mockDesktopNavigation();
const loadNavigation = navigation.load;
navigation.load = function (id) {
  const source = loadNavigation.call(this, id);
  return (
    source &&
    source +
      `
export function selectDesktopServer(id, surface, scrollLeft) {
  window.fixtureSelections.push(id);
  const from = window.spoolServers.selected;
  const present = () => {
    window.fixtureHandoffPending = false;
    window.spoolServers = { ...window.spoolServers, selected: id, selection: undefined,
      transition: { from, started_at: Date.now(), scroll_left: scrollLeft } };
    window.dispatchEvent(new Event('spool:servers-changed'));
  };
  if (window.fixtureHandoffDelay) {
    // Native retires the outgoing presentation metadata while retaining
    // that page's own selected server, before presenting the cached page.
    window.fixtureHandoffPending = true;
    window.spoolServers = { ...window.spoolServers, selection: from + ':0', transition: undefined };
    window.dispatchEvent(new Event('spool:servers-changed'));
    setTimeout(present, window.fixtureHandoffDelay);
  } else present();
}
export function requestDesktopFederationLogin(source, target, surface, scrollLeft) {
  window.fixtureFederationRequests = (window.fixtureFederationRequests || 0) + 1;
  const saved = window.spoolServers.entries.find(server => server.federation_source === source && server.federation_target === target);
  if (!saved) return;
  if (window.fixtureFederationDelay) {
    window.spoolServers = { ...window.spoolServers, federation_pending: { source, target, state: 'pending' } };
    window.dispatchEvent(new Event('spool:servers-changed'));
    setTimeout(() => {
      window.spoolServers = { ...window.spoolServers, federation_pending: undefined };
      selectDesktopServer(saved.id, surface, scrollLeft);
    }, window.fixtureFederationDelay);
  } else selectDesktopServer(saved.id, surface, scrollLeft);
}
`
  );
};
const server = await createTestViteServer(
  { after: (fn) => cleanup.push(fn) },
  {
    configFile: false,
    root: path.join(root, "web"),
    plugins: [navigation, fixture],
    server: { host: "127.0.0.1", port: 0, strictPort: false },
  },
);

let browser;
try {
  await mkdir(output, { recursive: true });
  await server.listen();
  const origin = `http://127.0.0.1:${server.httpServer.address().port}`;
  for (const [engine, type, launch] of engines) {
    browser = await type.launch({ ...launch, headless: true });
    const page = await browser.newPage({
      viewport: { width: 800, height: 400 },
    });
    const errors = [];
    page.on("pageerror", (error) => errors.push(String(error)));
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.goto(origin + "/server-tabs-fixture");
    const tabs = page.getByRole("navigation", { name: "Servers" });
    const scroll = tabs.locator(".segmented-tabs-viewport");
    await tabs.locator('[aria-current="page"]').waitFor();

    // Keyboard focus still works, but server tabs and + must never paint the
    // global accent outline (which otherwise leaks through as a clipped edge).
    const assertNoFocusRing = async (control, name) => {
      const focused = await control.evaluate(
        (button) => button === document.activeElement,
      );
      assert.ok(focused, `${engine}: ${name} receives keyboard focus`);
      const image = PNG.sync.read(
        await tabs.screenshot({
          path: path.join(output, `${engine}-${name}.png`),
        }),
      );
      let accentPixels = 0;
      for (let at = 0; at < image.data.length; at += 4)
        if (
          image.data[at] > 180 &&
          image.data[at + 1] < 70 &&
          image.data[at + 2] > 180
        )
          accentPixels++;
      assert.equal(
        accentPixels,
        0,
        `${engine}: ${name} must not paint a focus outline`,
      );
    };
    for (const theme of ["dark", "light"]) {
      await page.evaluate((theme) => {
        document.documentElement.dataset.theme = theme;
        document.documentElement.style.setProperty(
          "--focus-ring",
          "rgb(255, 0, 255)",
        );
        window.fixtureConfigure({ trusted: true });
      }, theme);
      await page.keyboard.press("Tab");
      await assertNoFocusRing(
        tabs.locator("#server-0"),
        `focus-${theme}-ordinary`,
      );
      await page.keyboard.press("ArrowRight");
      await assertNoFocusRing(
        tabs.locator("#server-1"),
        `focus-${theme}-trusted`,
      );
      await page.keyboard.press("End");
      // macOS WebKit may skip links in the sequential keyboard focus order.
      await tabs.getByRole("link", { name: "Add server" }).focus();
      await assertNoFocusRing(
        tabs.getByRole("link", { name: "Add server" }),
        `focus-${theme}-add`,
      );
      await tabs.locator("#server-7").click();
      await assertNoFocusRing(
        tabs.locator("#server-7"),
        `focus-${theme}-mouse`,
      );
      await page.goto(origin + "/server-tabs-fixture");
      await tabs.locator('[aria-current="page"]').waitFor();
    }

    // A server name/status refresh may move a pressed tab before mouseup.
    // The stationary mouse must still activate the tab that received the press.
    const refreshingTab = await tabs.locator("#server-1").boundingBox();
    await page.mouse.move(
      refreshingTab.x + refreshingTab.width / 2,
      refreshingTab.y + refreshingTab.height / 2,
    );
    await page.mouse.down();
    await page.evaluate(() => window.fixtureConfigure({ longFirst: true }));
    await page.waitForFunction(
      () => document.querySelector("#server-0").offsetWidth > 150,
    );
    await page.mouse.up();
    assert.equal(
      await page.locator("output").textContent(),
      "server-1",
      `${engine}: a layout refresh during a press must preserve the intended tab`,
    );
    assert.deepEqual(
      await page.evaluate(() => window.fixtureSelections),
      ["server-1"],
      `${engine}: a refreshed press activates exactly once`,
    );
    await page.goto(origin + "/server-tabs-fixture");
    await tabs.locator('[aria-current="page"]').waitFor();

    // A partially clipped tab must keep the same position between press and
    // release. Native focus scrolling can otherwise move a different label
    // under the pointer before the click is delivered.
    const target = await scroll.evaluate((scroller) => {
      const button = scroller.querySelectorAll("button")[3];
      scroller.scrollLeft = button.offsetLeft + button.offsetWidth - 20;
      const bounds = scroller.getBoundingClientRect();
      const label = button.getBoundingClientRect();
      return {
        x: bounds.x + 8,
        y: label.y + label.height / 2,
        left: scroller.scrollLeft,
        value: button.textContent.trim(),
      };
    });
    await page.mouse.move(target.x, target.y);
    await page.mouse.down();
    const pressed = await scroll.evaluate((scroller) => scroller.scrollLeft);
    assert.ok(
      Math.abs(pressed - target.left) < 1,
      `${engine}: pressing the visible edge of ${target.value} must not scroll the tabs (${target.left} → ${pressed})`,
    );
    await page.mouse.up();
    assert.equal(await page.locator("output").textContent(), "server-3");

    const fullyVisible = async (locator) => {
      const viewport = await scroll.boundingBox();
      const box = await locator.boundingBox();
      assert.ok(
        box.x >= viewport.x - 1 &&
          box.x + box.width <= viewport.x + viewport.width + 1,
        `${engine}: ${await locator.textContent()} must fit fully inside the viewport`,
      );
    };
    await fullyVisible(tabs.locator("#server-3"));

    // The ordinary mouse wheel moves the list without selecting another tab.
    const bounds = await scroll.boundingBox();
    await page.evaluate(() => window.fixtureSelect("server-0"));
    await page.waitForFunction(
      () => document.querySelector(".segmented-tabs-viewport").scrollLeft < 1,
    );
    const before = await page.evaluate(() => window.fixtureSelections.length);
    await page.mouse.move(
      bounds.x + bounds.width / 2,
      bounds.y + bounds.height / 2,
    );
    await page.mouse.wheel(0, 180);
    await page.waitForFunction(
      () => document.querySelector(".segmented-tabs-viewport").scrollLeft > 100,
    );
    assert.equal(
      await page.evaluate(() => window.fixtureSelections.length),
      before,
    );
    const afterWheel = await scroll.evaluate((scroller) => scroller.scrollLeft);
    await page.evaluate(() => window.fixtureRerender());
    await page.evaluate(
      () =>
        new Promise((resolve) =>
          requestAnimationFrame(() => requestAnimationFrame(resolve)),
        ),
    );
    assert.equal(
      await scroll.evaluate((scroller) => scroller.scrollLeft),
      afterWheel,
      `${engine}: status rerenders preserve wheel scrolling`,
    );
    await page.mouse.wheel(-1000, 0);
    await page.waitForFunction(
      () => document.querySelector(".segmented-tabs-viewport").scrollLeft < 1,
    );

    // Mouse dragging no longer scrolls or changes selection.
    await page.mouse.move(
      bounds.x + bounds.width - 12,
      bounds.y + bounds.height / 2,
    );
    await page.mouse.down();
    await page.mouse.move(bounds.x + 12, bounds.y + bounds.height / 2, {
      steps: 10,
    });
    await page.mouse.up();
    assert.equal(
      await page.evaluate(() => window.fixtureSelections.length),
      before,
    );
    assert.ok(
      await scroll.evaluate((scroller) => scroller.scrollLeft < 1),
      `${engine}: mouse dragging does not scroll tabs`,
    );
    // Returning to the original point must not turn a drag into a click.
    const startX = bounds.x + 12;
    const startY = bounds.y + bounds.height / 2;
    await page.mouse.move(startX, startY);
    await page.mouse.down();
    await page.mouse.move(startX + 80, startY, { steps: 5 });
    await page.mouse.move(startX, startY, { steps: 5 });
    await page.mouse.up();
    assert.equal(
      await page.evaluate(() => window.fixtureSelections.length),
      before,
      `${engine}: dragging out and back does not activate a tab`,
    );
    await page.mouse.click(startX, startY);
    assert.equal(
      await page.evaluate(() => window.fixtureSelections.length),
      before + 1,
      `${engine}: the first click after dragging works without scrolling`,
    );
    await page.mouse.wheel(0, 1000);
    await page.waitForFunction(() => {
      const scroller = document.querySelector(".segmented-tabs-viewport");
      return (
        scroller.scrollLeft >= scroller.scrollWidth - scroller.clientWidth - 1
      );
    });
    const add = tabs.getByRole("link", { name: "Add server" });
    await fullyVisible(add);

    // Selecting the final available tab reveals + in one update, including
    // repeated activation. Earlier tabs keep their current scroll position.
    const clipAdd = async (index, revealAdd = true) => {
      const point = await scroll.evaluate((scroller, index) => {
        const button = scroller.querySelectorAll("button")[index];
        scroller.scrollLeft =
          button.offsetLeft + button.offsetWidth - scroller.clientWidth;
        const box = button.getBoundingClientRect();
        return { x: box.x + box.width / 2, y: box.y + box.height / 2 };
      }, index);
      const plus = await add.boundingBox();
      assert.ok(
        plus.x + plus.width > bounds.x + bounds.width + 1,
        `${engine}: + starts clipped`,
      );
      const before = await scroll.evaluate((scroller) => scroller.scrollLeft);
      await page.mouse.click(point.x, point.y);
      await fullyVisible(tabs.locator(`#server-${index}`));
      if (revealAdd) await fullyVisible(add);
      else
        assert.equal(
          await scroll.evaluate((scroller) => scroller.scrollLeft),
          before,
          `${engine}: earlier tabs do not pull + into view`,
        );
    };
    await clipAdd(7);
    assert.equal(await page.locator("output").textContent(), "server-7");
    await clipAdd(7);
    await page.evaluate(() => window.fixtureConfigure({ disabledLast: true }));
    await tabs.locator("#server-7:disabled").waitFor();
    await clipAdd(6);
    assert.equal(await page.locator("output").textContent(), "server-6");
    await clipAdd(5, false);

    // A right-edge fragment must select the tab originally pressed and then
    // reveal the entire tab, just like the left-edge fragment above.
    await page.evaluate(() => {
      window.fixtureConfigure();
      window.fixtureSelect("server-0");
    });
    await tabs.locator("#server-0[aria-current=page]").waitFor();
    const rightEdge = await scroll.evaluate((scroller) => {
      const button = scroller.querySelector("#server-4");
      scroller.scrollLeft = button.offsetLeft - scroller.clientWidth + 18;
      const box = scroller.getBoundingClientRect();
      return {
        x: box.right - 8,
        y: box.y + box.height / 2,
        left: scroller.scrollLeft,
      };
    });
    await page.mouse.move(rightEdge.x, rightEdge.y);
    await page.mouse.down();
    assert.equal(
      await scroll.evaluate((scroller) => scroller.scrollLeft),
      rightEdge.left,
    );
    await page.mouse.up();
    assert.equal(await page.locator("output").textContent(), "server-4");
    await fullyVisible(tabs.locator("#server-4"));

    // Keyboard selection also reveals just the full tab.
    await tabs.locator("#server-4").press("End");
    await fullyVisible(tabs.locator("#server-7"));
    await tabs.locator("#server-7").press("Home");
    await fullyVisible(tabs.locator("#server-0"));

    // Keep the selection slider, with no competing scroll animation.
    await page.emulateMedia({ reducedMotion: "no-preference" });
    const click = await scroll.evaluate((scroller) => {
      const viewport = scroller.getBoundingClientRect();
      const button = [...scroller.querySelectorAll("button")].find((button) => {
        const box = button.getBoundingClientRect();
        return box.left >= viewport.left && box.right <= viewport.right;
      });
      const box = button.getBoundingClientRect();
      return {
        x: box.x + box.width / 2,
        y: box.y + box.height / 2,
        id: button.id,
      };
    });
    await page.mouse.click(click.x, click.y);
    assert.equal(await page.locator("output").textContent(), click.id);
    assert.equal(
      await page.evaluate(() => window.fixtureSelections.at(-1)),
      click.id,
    );
    // Pick a different visible option, then pause the slider halfway through.
    const animation = await page.evaluate(() => {
      document.getElementById("server-1").click();
      return new Promise((resolve) =>
        requestAnimationFrame(() => {
          const marker = document.querySelector(".segmented-tabs-indicator");
          const animation = marker.getAnimations()[0];
          if (!animation) return resolve(null);
          animation.pause();
          animation.currentTime = 90;
          resolve({
            marker: marker.getBoundingClientRect().x,
            from: document.getElementById("server-0").getBoundingClientRect().x,
            to: document.getElementById("server-1").getBoundingClientRect().x,
          });
        }),
      );
    });
    assert.ok(
      animation &&
        animation.marker > animation.from &&
        animation.marker < animation.to,
      `${engine}: the selected background slides between tabs: ${JSON.stringify(animation)}`,
    );
    await tabs.screenshot({
      path: path.join(output, `${engine}-slider.png`),
      animations: "allow",
    });
    await page.evaluate(() =>
      document
        .querySelector(".segmented-tabs-indicator")
        .getAnimations()
        .forEach((animation) => animation.finish()),
    );

    // Long labels fit inside a narrow sidebar without reserving room for +.
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.evaluate(() => {
      window.fixtureConfigure({ longLast: true });
      window.fixtureResize(190);
      window.fixtureSelect("server-7");
    });
    await tabs.locator("#server-7[aria-current=page]").waitFor();
    await fullyVisible(tabs.locator("#server-7"));
    const narrowAdd = await add.boundingBox();
    const narrowViewport = await scroll.boundingBox();
    assert.ok(
      narrowAdd.x + narrowAdd.width >
        narrowViewport.x + narrowViewport.width + 1,
      `${engine}: selecting a long final tab leaves + outside the viewport`,
    );
    await tabs.screenshot({ path: path.join(output, `${engine}-narrow.png`) });
    await page.evaluate(() => window.fixtureResize(298));
    await fullyVisible(tabs.locator("#server-7"));

    // Exercise the production server bar and its native selection/scroll
    // handoff, in addition to the shared control above.
    await page.goto(origin + "/production-server-tabs-fixture");
    await tabs.locator('[aria-current="page"]').waitFor();
    await page.emulateMedia({ reducedMotion: "no-preference" });
    const traces = await page.evaluate(async () => {
      const track = document.querySelector(".segmented-tabs-viewport");
      const marker = document.querySelector(".segmented-tabs-indicator");
      const buttons = [...track.querySelectorAll("button")];
      const frame = () => new Promise(requestAnimationFrame);
      const bounds = () => {
        const box = marker.getBoundingClientRect();
        return { left: box.left, right: box.right, scroll: track.scrollLeft };
      };
      const click = async (index) => {
        buttons[index].click();
        await frame();
        const animation = marker.getAnimations()[0];
        if (animation) animation.pause();
        return animation;
      };
      const traces = [];
      const sample = async (from, to, interrupt, cached = false) => {
        const reset = await click(from);
        reset?.finish();
        await frame();
        if (interrupt !== undefined) {
          const animation = await click(interrupt);
          if (animation) animation.currentTime = 40;
          await frame();
        }
        const before = bounds();
        let animation;
        if (cached) {
          // An incoming cached WebView already has its own tab selected.
          const reset = await click(to);
          reset?.finish();
          await frame();
          window.spoolServers = {
            ...window.spoolServers,
            transition: {
              from: "server-" + from,
              started_at: Date.now(),
              scroll_left: before.scroll,
            },
          };
          window.dispatchEvent(new Event("spool:servers-changed"));
          await frame();
          animation = marker.getAnimations()[0];
          animation?.pause();
        } else animation = await click(to);
        const frames = [];
        for (const time of [0, 30, 60, 100, 160, 220]) {
          if (animation) animation.currentTime = time;
          await frame();
          frames.push({ time, ...bounds() });
        }
        animation?.finish();
        await frame();
        const selected = buttons[to].getBoundingClientRect();
        const viewport = track.getBoundingClientRect();
        traces.push({
          from,
          to,
          interrupt,
          cached,
          before,
          frames,
          after: bounds(),
          selected: { left: selected.left, right: selected.right },
          viewport: { left: viewport.left, right: viewport.right },
        });
      };
      await sample(0, 2);
      await sample(2, 0);
      await sample(0, 7);
      await sample(6, 7);
      await sample(7, 0);
      await sample(0, 1, 2);
      await sample(2, 1, 0);
      await sample(0, 7, undefined, true);
      await sample(7, 0, undefined, true);
      return traces;
    });
    await writeFile(
      path.join(output, `${engine}-animation-trace.json`),
      JSON.stringify(traces, null, 2) + "\n",
    );
    for (const trace of traces) {
      assert.ok(
        trace.selected.left >= trace.viewport.left - 1 &&
          trace.selected.right <= trace.viewport.right + 1,
        `${engine}: ${trace.from} → ${trace.to} fully reveals the selected tab`,
      );
      assert.ok(
        trace.frames.every((frame) => frame.scroll === trace.after.scroll),
        `${engine}: ${trace.from} → ${trace.to} does not scroll again during the indicator animation`,
      );
      for (const edge of ["left", "right"]) {
        // Cached pages use their own label metrics; selected font weight can
        // account for a few pixels, but not a scroll-sized displacement.
        assert.ok(
          Math.abs(trace.frames[0][edge] - trace.before[edge]) <
            (trace.cached ? 4 : 1),
          `${engine}: ${trace.from} → ${trace.to} starts from its painted ${edge} without a jump: ${JSON.stringify(trace)}`,
        );
        const start = trace.frames[0][edge],
          end = trace.after[edge];
        const direction = Math.sign(end - start);
        let previous = start;
        for (const frame of trace.frames) {
          assert.ok(
            (frame[edge] - previous) * direction >= -1 &&
              frame[edge] >= Math.min(start, end) - 1 &&
              frame[edge] <= Math.max(start, end) + 1,
            `${engine}: ${trace.from} → ${trace.to} moves directly to its target without reversing: ${JSON.stringify(trace)}`,
          );
          previous = frame[edge];
        }
      }
    }
    await page.emulateMedia({ reducedMotion: "reduce" });
    const productionBounds = await scroll.boundingBox();
    await page.mouse.move(productionBounds.x + 20, productionBounds.y + 16);
    await page.mouse.wheel(0, 1000);
    await page.waitForFunction(() => {
      const viewport = document.querySelector(".segmented-tabs-viewport");
      return (
        viewport.scrollLeft >= viewport.scrollWidth - viewport.clientWidth - 1
      );
    });
    const lastServer = tabs.getByRole("button").last();
    await lastServer.click();
    assert.equal(await lastServer.getAttribute("aria-current"), "page");
    assert.equal(
      await page.evaluate(() => window.fixtureSelections.at(-1)),
      "server-7",
    );
    await fullyVisible(lastServer);
    await fullyVisible(add);
    await lastServer.press("Home");
    await fullyVisible(tabs.getByRole("button").first());
    await lastServer.evaluate((button) => button.click());
    await fullyVisible(lastServer);
    await fullyVisible(add);
    await tabs.screenshot({
      path: path.join(output, `${engine}-production.png`),
    });
    // Match the ordinary/trusted Mac mini arrangement reported in the
    // sidebar, with + already visible at the end of the scroll range.
    await page.evaluate(() => {
      const home = "b".repeat(52),
        mac = "c".repeat(52);
      const entry = (id, name, extra = {}) => ({
        id,
        name,
        local: id === "local",
        status: "connected",
        ...extra,
      });
      window.spoolServers = {
        selected: "mac",
        entries: [
          entry("local", "Home Dev", {
            federation_targets: [{ id: home, name: "Home" }],
          }),
          entry("mac", "Mac mini"),
          entry("pc", "PC", {
            federation_targets: [{ id: mac, name: "Mac mini" }],
          }),
          entry("local-home", "Home", {
            federation_source: "local",
            federation_target: home,
          }),
          entry("pc-mac", "Mac mini", {
            federation_source: "pc",
            federation_target: mac,
          }),
        ],
      };
      document.querySelector("main").style.width = "400px";
      window.dispatchEvent(new Event("spool:servers-changed"));
    });
    await tabs
      .getByRole("button", {
        name: "Mac mini, Connected · Signed in",
        exact: true,
      })
      .waitFor();
    await page.emulateMedia({ reducedMotion: "no-preference" });
    const mixedTraces = await page.evaluate(async () => {
      const viewport = document.querySelector(".segmented-tabs-viewport");
      const marker = document.querySelector(".segmented-tabs-indicator");
      const buttons = [...viewport.querySelectorAll("button")];
      const frame = () => new Promise(requestAnimationFrame);
      const bounds = () => {
        const box = marker.getBoundingClientRect();
        return {
          left: box.left,
          right: box.right,
          scroll: viewport.scrollLeft,
        };
      };
      const traces = [];
      for (const width of [400, 360, 300]) {
        document.querySelector("main").style.width = width + "px";
        for (const plusVisible of [false, true]) {
          for (const [from, to] of [
            [2, 4],
            [4, 2],
          ]) {
            buttons[from].click();
            await frame();
            marker.getAnimations().forEach((animation) => animation.finish());
            await frame();
            viewport.scrollLeft = plusVisible
              ? viewport.scrollWidth
              : buttons[4].offsetLeft +
                buttons[4].offsetWidth -
                viewport.clientWidth;
            await frame();
            const before = bounds();
            buttons[to].click();
            await frame();
            const animation = marker.getAnimations()[0];
            animation?.pause();
            const frames = [];
            for (const time of [0, 30, 60, 100, 160, 220]) {
              if (animation) animation.currentTime = time;
              await frame();
              frames.push({ time, ...bounds() });
            }
            animation?.finish();
            await frame();
            const add = viewport
              .querySelector(".desktop-server-add")
              .getBoundingClientRect();
            traces.push({
              width,
              plusVisible,
              from,
              to,
              before,
              frames,
              after: bounds(),
              addVisible:
                add.right <= viewport.getBoundingClientRect().right + 1,
            });
          }
        }
      }
      return traces;
    });
    await writeFile(
      path.join(output, `${engine}-mixed-animation-trace.json`),
      JSON.stringify(mixedTraces, null, 2) + "\n",
    );
    for (const trace of mixedTraces) {
      if (trace.to === 4)
        assert.ok(
          trace.addVisible,
          `${engine}: selecting the final Mac mini reveals +`,
        );
      assert.ok(
        trace.frames.every((frame) => frame.scroll === trace.after.scroll),
        `${engine}: revealing + completes before the slider animation`,
      );
      for (const edge of ["left", "right"]) {
        assert.ok(
          Math.abs(trace.frames[0][edge] - trace.before[edge]) < 1,
          `${engine}: Mac mini → Mac mini starts without jumping: ${JSON.stringify(trace)}`,
        );
        const start = trace.frames[0][edge],
          end = trace.after[edge],
          direction = Math.sign(end - start);
        let previous = start;
        for (const frame of trace.frames) {
          assert.ok(
            (frame[edge] - previous) * direction >= -1 &&
              frame[edge] >= Math.min(start, end) - 1 &&
              frame[edge] <= Math.max(start, end) + 1,
            `${engine}: Mac mini → Mac mini does not reverse: ${JSON.stringify(trace)}`,
          );
          previous = frame[edge];
        }
      }
    }
    // Native sign-in temporarily disables the pressed trusted tab before the
    // page switch. Exercise real pointer focus at the scroll boundary too.
    const ordinaryMac = tabs.locator("button").nth(2);
    const trustedMac = tabs.locator("button").nth(4);
    await page.evaluate(() => {
      document.querySelector("main").style.width = "362px";
      window.fixtureFederationDelay = 400;
    });
    await ordinaryMac.click();
    await page.waitForFunction(() => window.spoolServers.selected === "mac");
    await page.waitForFunction(
      () =>
        !document.querySelector(".segmented-tabs-indicator").getAnimations()
          .length,
    );
    await scroll.evaluate((viewport) => {
      viewport.scrollLeft = viewport.scrollWidth;
    });
    await fullyVisible(add);
    const pendingStart = await page.evaluate(() => {
      const viewport = document.querySelector(".segmented-tabs-viewport");
      const marker = document.querySelector(".segmented-tabs-indicator");
      window.fixturePendingSamples = [];
      window.fixtureSamplePending = () => {
        window.fixturePendingSamples.push({
          scroll: viewport.scrollLeft,
          left: marker.getBoundingClientRect().left,
          pending: !!window.spoolServers.federation_pending,
          selected: window.spoolServers.selected,
        });
      };
      window.fixtureSamplePending();
      const tick = () => {
        window.fixtureSamplePending();
        window.fixturePendingFrame = requestAnimationFrame(tick);
      };
      window.fixturePendingFrame = requestAnimationFrame(tick);
      viewport.addEventListener("scroll", window.fixtureSamplePending);
      return {
        scroll: viewport.scrollLeft,
        requests: window.fixtureFederationRequests || 0,
      };
    });
    await trustedMac.click();
    await page.waitForFunction(() => !!window.spoolServers.federation_pending);
    // Playwright refuses activating disabled controls, so press the same
    // coordinates again to verify that pending clicks cannot resubmit.
    const pendingBox = await trustedMac.boundingBox();
    await page.mouse.click(
      pendingBox.x + pendingBox.width / 2,
      pendingBox.y + pendingBox.height / 2,
    );
    await page.waitForFunction(
      () =>
        window.spoolServers.selected === "pc-mac" &&
        !window.spoolServers.federation_pending,
    );
    await page.waitForFunction(
      () =>
        !document.querySelector(".segmented-tabs-indicator").getAnimations()
          .length,
    );
    const pendingTrace = await page.evaluate(() => {
      cancelAnimationFrame(window.fixturePendingFrame);
      document
        .querySelector(".segmented-tabs-viewport")
        .removeEventListener("scroll", window.fixtureSamplePending);
      window.fixtureFederationDelay = 0;
      return {
        samples: window.fixturePendingSamples,
        requests: window.fixtureFederationRequests,
      };
    });
    await writeFile(
      path.join(output, `${engine}-pending-animation-trace.json`),
      JSON.stringify(pendingTrace, null, 2) + "\n",
    );
    assert.ok(
      pendingTrace.samples.some((sample) => sample.pending),
      `${engine}: exercises sign-in pending before switching`,
    );
    assert.equal(
      pendingTrace.requests,
      pendingStart.requests + 1,
      `${engine}: pending trusted tab ignores repeated activation`,
    );
    for (const sample of pendingTrace.samples) {
      assert.ok(
        Math.abs(sample.scroll - pendingStart.scroll) < 1,
        `${engine}: pending sign-in with + visible must not scroll the tabs: ${JSON.stringify(sample)}`,
      );
      if (sample.pending)
        assert.ok(
          Math.abs(sample.left - pendingTrace.samples[0].left) < 1,
          `${engine}: outgoing marker stays still during sign-in`,
        );
    }
    // The selected tab may have been manually scrolled out of view. Native
    // must not reveal it again while retiring this page for a visible tab.
    const handoffTraces = [];
    for (const scenario of [
      { from: 4, to: 1, scroll: 104 },
      { from: 4, to: 1, scroll: 0 },
      { from: 0, to: 4, scroll: "end" },
    ]) {
      const before = await page.evaluate(async (scenario) => {
        const viewport = document.querySelector(".segmented-tabs-viewport");
        const marker = document.querySelector(".segmented-tabs-indicator");
        const buttons = [...viewport.querySelectorAll("button")];
        buttons[scenario.from].click();
        await new Promise(requestAnimationFrame);
        marker.getAnimations().forEach((animation) => animation.finish());
        await new Promise(requestAnimationFrame);
        viewport.scrollLeft =
          scenario.scroll === "end" ? viewport.scrollWidth : scenario.scroll;
        window.fixtureHandoffDelay = 350;
        window.fixtureHandoffSamples = [];
        const sample = () => {
          window.fixtureHandoffSamples.push({
            scroll: viewport.scrollLeft,
            left: marker.getBoundingClientRect().left,
            pending: !!window.fixtureHandoffPending,
            selected: buttons.findIndex((button) =>
              button.classList.contains("selected"),
            ),
          });
          window.fixtureHandoffFrame = requestAnimationFrame(sample);
        };
        sample();
        return window.fixtureHandoffSamples[0];
      }, scenario);
      const target = await tabs
        .locator("button")
        .nth(scenario.to)
        .boundingBox();
      await page.mouse.click(
        target.x + target.width / 2,
        target.y + target.height / 2,
      );
      await page.waitForFunction(() => window.fixtureHandoffPending);
      await page.waitForFunction(() => !window.fixtureHandoffPending);
      const samples = await page.evaluate(() => {
        cancelAnimationFrame(window.fixtureHandoffFrame);
        window.fixtureHandoffDelay = 0;
        return window.fixtureHandoffSamples;
      });
      handoffTraces.push({ scenario, before, samples });
      const outgoing = samples.filter((sample) => sample.pending);
      assert.ok(outgoing.length, `${engine}: records the outgoing native page`);
      for (const sample of outgoing) {
        assert.equal(
          sample.selected,
          scenario.from,
          `${engine}: outgoing page keeps its selected server`,
        );
        assert.ok(
          Math.abs(sample.scroll - before.scroll) < 1 &&
            Math.abs(sample.left - before.left) < 1,
          `${engine}: selecting a visible tab must not first reveal the old hidden selection: ${JSON.stringify({ scenario, before, sample })}`,
        );
      }
      await fullyVisible(tabs.locator("button").nth(scenario.to));
    }
    await writeFile(
      path.join(output, `${engine}-outgoing-handoff-trace.json`),
      JSON.stringify(handoffTraces, null, 2) + "\n",
    );
    const presentation = await page.evaluate(async () => {
      const viewport = document.querySelector(".segmented-tabs-viewport");
      const marker = document.querySelector(".segmented-tabs-indicator");
      const buttons = [...viewport.querySelectorAll("button")];
      const frame = () => new Promise(requestAnimationFrame);
      const settle = async (index) => {
        buttons[index].click();
        await frame();
        marker.getAnimations().forEach((animation) => animation.finish());
        await frame();
      };
      document.querySelector("main").style.width = "400px";
      await settle(2);
      viewport.scrollLeft = viewport.scrollWidth;
      await frame();
      const source = marker.getBoundingClientRect();
      const scrollLeft = viewport.scrollLeft;
      await settle(4);
      // Native keeps this cached page behind the outgoing page while its
      // shell renders, then acknowledges its presentation after two frames.
      const startedAt = Date.now() - 80,
        selection = "pc-mac:" + startedAt;
      window.spoolServers = {
        ...window.spoolServers,
        selection,
        transition: {
          from: "mac",
          started_at: startedAt,
          scroll_left: scrollLeft,
        },
      };
      window.dispatchEvent(new Event("spool:servers-changed"));
      await frame();
      await frame();
      const waiting = marker.getBoundingClientRect();
      const paused = marker.getAnimations()[0]?.playState === "paused";
      window.dispatchEvent(
        new CustomEvent("spool:server-ready-ack", {
          detail: {
            selection: "mac:older-selection",
            state: "connected",
            authenticated: true,
          },
        }),
      );
      await frame();
      const ignoresOlderPresentation =
        marker.getAnimations()[0]?.playState === "paused";
      window.dispatchEvent(
        new CustomEvent("spool:server-ready-ack", {
          detail: { selection, state: "connected", authenticated: true },
        }),
      );
      await frame();
      const running = marker.getAnimations()[0]?.playState === "running";
      marker.getAnimations().forEach((animation) => animation.finish());
      return {
        source: { left: source.left, right: source.right },
        waiting: { left: waiting.left, right: waiting.right },
        paused,
        ignoresOlderPresentation,
        running,
      };
    });
    await writeFile(
      path.join(output, `${engine}-native-presentation.json`),
      JSON.stringify(presentation, null, 2) + "\n",
    );
    assert.ok(
      Math.abs(presentation.waiting.left - presentation.source.left) < 4 &&
        Math.abs(presentation.waiting.right - presentation.source.right) < 4,
      `${engine}: native preparation must not skip the beginning of the slider with + visible: ${JSON.stringify(presentation)}`,
    );
    assert.ok(
      presentation.paused &&
        presentation.ignoresOlderPresentation &&
        presentation.running,
      `${engine}: a cached Mac mini starts its slider when native presents it: ${JSON.stringify(presentation)}`,
    );
    const touchPage = await browser.newPage({
      hasTouch: true,
      viewport: { width: 800, height: 400 },
    });
    await touchPage.goto(origin + "/server-tabs-fixture");
    const touchTab = await touchPage.locator("#server-1").boundingBox();
    await touchPage.touchscreen.tap(
      touchTab.x + touchTab.width / 2,
      touchTab.y + touchTab.height / 2,
    );
    assert.equal(
      await touchPage.locator("output").textContent(),
      "server-1",
      `${engine}: touch taps still select tabs`,
    );
    await touchPage.close();
    assert.deepEqual(errors, []);
    console.log(
      `${engine}: layout refresh during press, first click after dragging, touch taps, clipped-tab clicks, wheel scrolling, final-tab + reveal, keyboard selection, slider animation, and narrow layouts passed`,
    );
    await browser.close();
    browser = undefined;
  }
} finally {
  if (browser) await browser.close();
  for (const close of cleanup.reverse()) await close();
}
