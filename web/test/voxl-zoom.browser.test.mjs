import { test } from "node:test";
import assert from "node:assert/strict";
import { chromium } from "playwright";

const chrome = process.env.CHROME_BIN;
const point = (x, y, id) => ({ x, y, id });
const frames = (page) =>
  page.evaluate(
    () =>
      new Promise((resolve) =>
        requestAnimationFrame(() =>
          requestAnimationFrame(() => requestAnimationFrame(resolve)),
        ),
      ),
  );
function near(actual, expected, tolerance = 0.02) {
  assert.ok(
    Math.abs(actual - expected) < tolerance,
    `${actual} != ${expected}`,
  );
}
async function geometry(page) {
  return page.locator("#surface").evaluate((surface) => {
    const matrix = new DOMMatrix(getComputedStyle(surface).transform);
    return {
      scale: matrix.a,
      x: matrix.e,
      y: matrix.f,
      width: surface.offsetWidth,
      height: surface.offsetHeight,
    };
  });
}
async function remoteEvents(page) {
  return page.evaluate(() => window.remoteEvents);
}
async function clearEvents(page) {
  await page.evaluate(() => {
    window.remoteEvents = [];
  });
}
const activeTouches = new WeakMap();
async function touch(cdp, type, touchPoints, modifiers = 0) {
  if (type === "touchCancel" && !activeTouches.get(cdp)) return;
  await cdp.send("Input.dispatchTouchEvent", { type, touchPoints, modifiers });
  activeTouches.set(cdp, touchPoints.length > 0 && type !== "touchCancel");
  // Chrome 会按帧合并连续触摸移动，等其派发后再观察生产处理器结果。
  await cdp.send("Runtime.evaluate", {
    expression:
      "new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))",
    awaitPromise: true,
  });
}
async function end(cdp) {
  await touch(cdp, "touchEnd", []);
}
function unchanged(actual, expected) {
  near(actual.scale, expected.scale);
  near(actual.x, expected.x);
  near(actual.y, expected.y);
}

// 使用生产接管代码及真实 Chrome 指针事件，仅验证 surface 事件边界。
// 此处的记录器不是上游 Voxl 客户端，不能证明远端鼠标释放或协议发送成功。
const html = `<!doctype html><html><head><meta name="viewport" content="width=device-width, initial-scale=1"><style>
  html, body { margin: 0; width: 100%; height: 100%; overflow: hidden; }
  body { display: grid; place-items: center; }
  #surface { width: 100vw; height: 56.25vw; background: #333; touch-action: none; }
  #stripe { width: 100%; height: 100%; }
  #tools { position: fixed; right: 12px; bottom: 12px; display: flex; }
  .ib { display: inline-grid; width: 32px; height: 32px; }
  svg { width: 24px; height: 24px; }
</style></head><body><div id="surface"><div id="stripe"></div></div><div id="tools" class="touch"></div>
<script type="module">
  import { setupVoxlZoom, updatePresentationLayout } from '/zoom.js';
  window.setupFrameZoom = setupVoxlZoom;
  window.updatePresentationLayout = updatePresentationLayout;
  window.remoteEvents = [];
  window.cleanupZoom = setupVoxlZoom(document, (key) => key);
  const surface = document.getElementById('surface');
  for (const type of ['pointerdown', 'pointermove', 'pointerup', 'pointercancel', 'wheel']) {
    surface.addEventListener(type, (event) => {
      window.remoteEvents.push({
        type: event.type, id: event.pointerId, pointerType: event.pointerType,
        trusted: event.isTrusted, deltaX: event.deltaX, deltaY: event.deltaY,
        deltaMode: event.deltaMode, ctrlKey: event.ctrlKey, metaKey: event.metaKey,
      });
      event.preventDefault();
    }, { passive: false });
  }
  window.ready = true;
</script></body></html>`;

test(
  "远程桌面触屏接管、三指滚动与鼠标模式的 Chrome 事件边界",
  {
    skip: !chrome,
    timeout: 120000,
  },
  async (t) => {
    assert.ok(
      process.env.SPOOL_RUN_ROOT,
      "run browser checks through tools/run.sh",
    );
    const result = await Bun.build({
      entrypoints: [new URL("../src/voxl-zoom.ts", import.meta.url).pathname],
      target: "browser",
      plugins: [
        {
          name: "expose-production-layout-for-test",
          setup(build) {
            build.onLoad({ filter: /voxl-zoom\.ts$/ }, async ({ path }) => ({
              contents:
                (await Bun.file(path).text()) +
                '\nexport { updatePresentationLayout } from "./typography-layout";',
              loader: "ts",
            }));
          },
        },
      ],
    });
    assert.equal(result.success, true, result.logs.map(String).join("\n"));
    const bundle = await result.outputs[0].text();
    const server = Bun.serve({
      hostname: "127.0.0.1",
      port: 0,
      fetch(request) {
        return new URL(request.url).pathname === "/zoom.js"
          ? new Response(bundle, {
              headers: { "content-type": "text/javascript" },
            })
          : new Response(html, { headers: { "content-type": "text/html" } });
      },
    });
    t.after(() => server.stop(true));
    const browser = await chromium.launch({
      executablePath: chrome,
      headless: true,
    });
    let cdp;
    t.after(async () => {
      try {
        if (cdp) await cdp.detach();
      } finally {
        await browser.close();
      }
    });
    const page = await browser.newPage({
      locale: "en-US",
      viewport: { width: 1000, height: 800 },
      hasTouch: true,
      isMobile: true,
    });
    page.setDefaultTimeout(10000);
    const errors = [];
    page.on("pageerror", (error) => errors.push(error.message));
    cdp = await page.context().newCDPSession(page);
    const scenario = async (name, check) => {
      await page.goto(server.url.href);
      await page.waitForFunction(() => window.ready);
      try {
        await check();
      } catch (error) {
        error.message = `${name}: ${error.message}\n${JSON.stringify(await remoteEvents(page))}`;
        throw error;
      } finally {
        await touch(cdp, "touchCancel", []);
      }
    };

    await scenario("倍率上下限逐指等距平移不积累裁剪误差", async () => {
      for (let i = 0; i < 8; i++)
        await page
          .getByRole("button", { name: "Zoom in", exact: true })
          .click();
      await touch(cdp, "touchStart", [point(450, 400, 1), point(550, 400, 2)]);
      await touch(cdp, "touchMove", [point(450, 400, 1), point(560, 400, 2)]);
      await touch(cdp, "touchMove", [point(460, 400, 1), point(560, 400, 2)]);
      const maximum = await geometry(page);
      near(maximum.scale, 5);
      near(maximum.x, 10);
      await end(cdp);
      await page.getByRole("button", { name: "Fit desktop to window" }).click();
      await touch(cdp, "touchStart", [point(450, 400, 1), point(550, 400, 2)]);
      await touch(cdp, "touchMove", [point(460, 400, 1), point(550, 400, 2)]);
      await touch(cdp, "touchMove", [point(460, 400, 1), point(560, 400, 2)]);
      const minimum = await geometry(page);
      near(minimum.scale, 1);
      near(minimum.x, 0);
      near(minimum.y, 0);
      await end(cdp);
    });

    await scenario(
      "双指过程中按钮、fit、wheel 与 resize 重建基准",
      async () => {
        await page
          .getByRole("button", { name: "Zoom in", exact: true })
          .click();
        await touch(cdp, "touchStart", [
          point(450, 400, 1),
          point(550, 400, 2),
        ]);
        await touch(cdp, "touchMove", [point(425, 400, 1), point(575, 400, 2)]);
        const movePair = async (offset) =>
          touch(cdp, "touchMove", [
            point(425 + offset, 400, 1),
            point(575 + offset, 400, 2),
          ]);
        await page
          .getByRole("button", { name: "Zoom out", exact: true })
          .evaluate((button) => button.click());
        const buttonZoom = await geometry(page);
        await movePair(10);
        near((await geometry(page)).scale, buttonZoom.scale);
        await page
          .getByRole("button", { name: "Fit desktop to window" })
          .evaluate((button) => button.click());
        await movePair(20);
        near((await geometry(page)).scale, 1);
        await page
          .locator(".mouse-pan-mode")
          .evaluate((button) => button.click());
        await cdp.send("Input.dispatchMouseEvent", {
          type: "mouseWheel",
          x: 500,
          y: 400,
          deltaX: 0,
          deltaY: -10,
          modifiers: 2,
        });
        await page.waitForFunction(
          () =>
            new DOMMatrix(
              getComputedStyle(document.querySelector("#surface")).transform,
            ).a > 1,
        );
        const wheeled = await geometry(page);
        await movePair(30);
        near((await geometry(page)).scale, wheeled.scale);
        await page.setViewportSize({ width: 900, height: 800 });
        await page.waitForFunction(
          () => document.querySelector("#surface").offsetWidth === 900,
        );
        await page.evaluate(
          () =>
            new Promise((resolve) =>
              requestAnimationFrame(() => requestAnimationFrame(resolve)),
            ),
        );
        const resized = await geometry(page);
        await movePair(40);
        near((await geometry(page)).scale, resized.scale);
        await end(cdp);
        await page.setViewportSize({ width: 1000, height: 800 });
      },
    );

    await scenario("单指始终远端，双指默认缩放和等距平移", async () => {
      assert.equal(
        await page.getByRole("button", { name: "Pan desktop" }).isVisible(),
        false,
      );
      assert.equal(
        await page
          .getByRole("button", { name: "Zoom in", exact: true })
          .isEnabled(),
        true,
      );
      const fitted = await geometry(page);
      await touch(cdp, "touchStart", [point(450, 400, 1)]);
      await touch(cdp, "touchMove", [point(460, 410, 1)]);
      await end(cdp);
      unchanged(await geometry(page), fitted);
      assert.deepEqual(
        (await remoteEvents(page)).map((event) => event.type),
        ["pointerdown", "pointermove", "pointerup"],
      );
      await clearEvents(page);
      await touch(cdp, "touchStart", [point(450, 400, 1), point(550, 400, 2)]);
      await touch(cdp, "touchMove", [point(350, 400, 1), point(650, 400, 2)]);
      const zoomed = await geometry(page);
      near(zoomed.scale, 3);
      near(zoomed.x, 0);
      near(zoomed.y, 0);
      await touch(cdp, "touchMove", [point(410, 440, 1), point(710, 440, 2)]);
      const panned = await geometry(page);
      near(panned.scale, 3);
      near(panned.x, 60);
      near(panned.y, 40);
      await end(cdp);
      const events = await remoteEvents(page);
      assert.deepEqual(
        events.map((event) => event.type),
        ["pointerdown", "pointercancel"],
      );
      assert.equal(events[0].trusted, true);
      assert.equal(events[1].trusted, false);
      assert.equal(events[0].id, events[1].id);

      // 即使桌面鼠标模式被打开，单指仍不能变成本地平移。
      await page
        .locator(".mouse-pan-mode")
        .evaluate((button) => button.click());
      await clearEvents(page);
      await touch(cdp, "touchStart", [point(500, 400, 1)]);
      await touch(cdp, "touchMove", [point(550, 430, 1)]);
      await end(cdp);
      unchanged(await geometry(page), panned);
      assert.deepEqual(
        (await remoteEvents(page)).map((event) => event.type),
        ["pointerdown", "pointermove", "pointerup"],
      );
    });

    await scenario("远端拖拽转双指先取消，降指和新落指都不能复活", async () => {
      await touch(cdp, "touchStart", [point(450, 400, 1)]);
      await touch(cdp, "touchMove", [point(460, 410, 1)]);
      const before = await remoteEvents(page);
      await touch(cdp, "touchStart", [point(460, 410, 1), point(540, 410, 2)]);
      const claimed = await remoteEvents(page);
      assert.deepEqual(
        claimed.map((event) => event.type),
        ["pointerdown", "pointermove", "pointercancel"],
      );
      assert.equal(claimed[2].id, before[0].id);
      await touch(cdp, "touchMove", [point(420, 410, 1), point(580, 410, 2)]);
      const zoomed = await geometry(page);
      near(zoomed.scale, 2);
      await clearEvents(page);
      await touch(cdp, "touchEnd", [point(420, 410, 1)]);
      await touch(cdp, "touchMove", [point(500, 450, 1)]);
      unchanged(await geometry(page), zoomed);
      await touch(cdp, "touchStart", [point(500, 450, 1), point(600, 450, 3)]);
      await touch(cdp, "touchMove", [point(400, 450, 1), point(700, 450, 3)]);
      unchanged(await geometry(page), zoomed);
      await end(cdp);
      assert.deepEqual(await remoteEvents(page), []);
      await touch(cdp, "touchStart", [point(500, 400, 1)]);
      await end(cdp);
      assert.deepEqual(
        (await remoteEvents(page)).map((event) => event.type),
        ["pointerdown", "pointerup"],
      );
    });

    await scenario(
      "双指转三指只滚动不跳动，降回双指后吞掉所有余指",
      async () => {
        await page
          .locator(".mouse-pan-mode")
          .evaluate((button) => button.click());
        await touch(cdp, "touchStart", [
          point(450, 400, 1),
          point(550, 400, 2),
        ]);
        await touch(cdp, "touchMove", [point(400, 400, 1), point(600, 400, 2)]);
        const zoomed = await geometry(page);
        await clearEvents(page);
        await touch(cdp, "touchStart", [
          point(400, 400, 1),
          point(600, 400, 2),
          point(700, 500, 3),
        ]);
        unchanged(await geometry(page), zoomed);
        assert.deepEqual(await remoteEvents(page), []);
        // 原始手势带修饰键也不能使合成滚轮进入本地鼠标缩放分支。
        await touch(
          cdp,
          "touchMove",
          [point(430, 460, 1), point(630, 460, 2), point(730, 560, 3)],
          6,
        );
        unchanged(await geometry(page), zoomed);
        const wheels = await remoteEvents(page);
        assert.ok(wheels.length > 0);
        assert.ok(
          wheels.every(
            (event) =>
              event.type === "wheel" &&
              !event.ctrlKey &&
              !event.metaKey &&
              event.deltaMode === 0,
          ),
        );
        near(
          wheels.reduce((sum, event) => sum + event.deltaX, 0),
          -30,
        );
        near(
          wheels.reduce((sum, event) => sum + event.deltaY, 0),
          -60,
        );
        await clearEvents(page);
        await touch(cdp, "touchEnd", [point(430, 460, 1), point(630, 460, 2)]);
        await touch(cdp, "touchMove", [point(330, 420, 1), point(730, 420, 2)]);
        unchanged(await geometry(page), zoomed);
        await touch(cdp, "touchStart", [
          point(330, 420, 1),
          point(730, 420, 2),
          point(600, 500, 4),
        ]);
        await touch(cdp, "touchMove", [
          point(350, 450, 1),
          point(750, 450, 2),
          point(620, 530, 4),
        ]);
        await end(cdp);
        assert.deepEqual(await remoteEvents(page), []);
        unchanged(await geometry(page), zoomed);
        await touch(cdp, "touchStart", [
          point(450, 400, 1),
          point(550, 400, 2),
        ]);
        await touch(cdp, "touchMove", [point(400, 400, 1), point(600, 400, 2)]);
        near((await geometry(page)).scale, 4);
        await end(cdp);
      },
    );

    await scenario(
      "只读模式仍能双指本地操作，但三指不产生远端输入",
      async () => {
        await page
          .locator("#tools")
          .evaluate((tools) => tools.classList.add("read-only"));
        await touch(cdp, "touchStart", [
          point(450, 400, 1),
          point(550, 400, 2),
        ]);
        await touch(cdp, "touchMove", [point(400, 400, 1), point(600, 400, 2)]);
        const zoomed = await geometry(page);
        near(zoomed.scale, 2);
        await touch(cdp, "touchStart", [
          point(400, 400, 1),
          point(600, 400, 2),
          point(700, 500, 3),
        ]);
        await clearEvents(page);
        await touch(cdp, "touchMove", [
          point(420, 430, 1),
          point(620, 430, 2),
          point(720, 530, 3),
        ]);
        await end(cdp);
        unchanged(await geometry(page), zoomed);
        assert.deepEqual(await remoteEvents(page), []);
        await page
          .getByRole("button", { name: "Fit desktop to window" })
          .click();
        near((await geometry(page)).scale, 1);
      },
    );

    await scenario("真实触屏取消和失焦清掉基准并隔离余指", async () => {
      await touch(cdp, "touchStart", [point(450, 400, 1), point(550, 400, 2)]);
      await touch(cdp, "touchMove", [point(400, 400, 1), point(600, 400, 2)]);
      const zoomed = await geometry(page);
      await clearEvents(page);
      await touch(cdp, "touchCancel", []);
      unchanged(await geometry(page), zoomed);
      assert.deepEqual(await remoteEvents(page), []);
      await touch(cdp, "touchStart", [point(500, 400, 1)]);
      const single = await remoteEvents(page);
      // 注入窗口生命周期事件；触屏本身仍由 Chrome CDP 产生。
      await page.evaluate(() => window.dispatchEvent(new Event("blur")));
      const blurred = await remoteEvents(page);
      assert.deepEqual(
        blurred.map((event) => event.type),
        ["pointerdown", "pointercancel"],
      );
      assert.equal(blurred[1].id, single[0].id);
      await clearEvents(page);
      await touch(cdp, "touchMove", [point(520, 430, 1)]);
      await touch(cdp, "touchStart", [point(520, 430, 1), point(620, 430, 2)]);
      await touch(cdp, "touchMove", [point(420, 430, 1), point(720, 430, 2)]);
      await end(cdp);
      unchanged(await geometry(page), zoomed);
      assert.deepEqual(await remoteEvents(page), []);
      await touch(cdp, "touchStart", [point(450, 400, 1), point(550, 400, 2)]);
      await touch(cdp, "touchMove", [point(400, 400, 1), point(600, 400, 2)]);
      near((await geometry(page)).scale, 4);
      await end(cdp);
    });

    await scenario("失焦丢失抬指事件后，新主触点恢复远端操作", async () => {
      await touch(cdp, "touchStart", [point(500, 400, 1)]);
      await page.evaluate(() => {
        window.dispatchEvent(new Event("blur"));
        window.addEventListener(
          "pointerup",
          (event) => event.stopImmediatePropagation(),
          { capture: true, once: true },
        );
      });
      await end(cdp);
      await clearEvents(page);
      await touch(cdp, "touchStart", [point(510, 410, 1)]);
      await end(cdp);
      assert.deepEqual(
        (await remoteEvents(page)).map((event) => event.type),
        ["pointerdown", "pointerup"],
      );
      near((await geometry(page)).scale, 1);
    });

    await scenario(
      "辅助控件不依赖模式，缩放与平移保持边界，fit 重置",
      async () => {
        for (let i = 0; i < 8; i++)
          await page
            .getByRole("button", { name: "Zoom in", exact: true })
            .click();
        near((await geometry(page)).scale, 5);
        assert.equal(
          await page
            .getByRole("button", { name: "Zoom in", exact: true })
            .isDisabled(),
          true,
        );
        await page
          .getByRole("button", { name: "Fit desktop to window" })
          .click();
        await touch(cdp, "touchStart", [
          point(450, 400, 1),
          point(550, 400, 2),
        ]);
        await touch(cdp, "touchMove", [point(350, 400, 1), point(650, 400, 2)]);
        await end(cdp);
        await touch(cdp, "touchStart", [
          point(300, 400, 1),
          point(700, 400, 2),
        ]);
        for (let i = 1; i <= 20; i++) {
          await touch(cdp, "touchMove", [
            point(300 + i * 100, 400 + i * 100, 1),
            point(700 + i * 100, 400 + i * 100, 2),
          ]);
        }
        await end(cdp);
        const bounded = await geometry(page);
        near(bounded.scale, 3);
        near(bounded.x, (bounded.width * 3 - 1000) / 2);
        near(bounded.y, (bounded.height * 3 - 800) / 2);
        await page
          .getByRole("button", { name: "Fit desktop to window" })
          .click();
        const fitted = await geometry(page);
        near(fitted.scale, 1);
        near(fitted.x, 0);
        near(fitted.y, 0);
        assert.equal(
          await page
            .getByRole("button", { name: "Zoom out", exact: true })
            .isDisabled(),
          true,
        );
        await page
          .getByRole("button", { name: "Zoom in", exact: true })
          .click();
        await page
          .getByRole("button", { name: "Zoom out", exact: true })
          .click();
        near((await geometry(page)).scale, 1);
      },
    );

    const mouse = await browser.newPage({
      locale: "en-US",
      viewport: { width: 1000, height: 800 },
    });
    mouse.on("pageerror", (error) => errors.push(error.message));
    await mouse.goto(server.url.href);
    await mouse.waitForFunction(() => window.ready);
    const mode = mouse.getByRole("button", { name: "Pan desktop" });
    assert.equal(await mode.isVisible(), true);
    await mouse.mouse.move(500, 400);
    await mouse.mouse.down();
    await mouse.mouse.move(530, 420);
    await mouse.mouse.up();
    assert.deepEqual(
      (await remoteEvents(mouse)).map((event) => event.type),
      ["pointermove", "pointerdown", "pointermove", "pointerup"],
    );
    await mode.click();
    await mouse.getByRole("button", { name: "Fit desktop to window" }).click();
    for (let i = 0; i < 3; i++)
      await mouse.getByRole("button", { name: "Zoom in", exact: true }).click();
    await mouse.mouse.move(500, 400);
    await clearEvents(mouse);
    const beforeDrag = await geometry(mouse);
    await mouse.mouse.down();
    await mouse.mouse.move(550, 430, { steps: 3 });
    await mouse.mouse.up();
    const dragged = await geometry(mouse);
    near(dragged.x, beforeDrag.x + 50);
    near(dragged.y, beforeDrag.y + 30);
    assert.deepEqual(await remoteEvents(mouse), []);
    await mouse.keyboard.down("Control");
    await mouse.mouse.wheel(0, -30);
    await mouse.keyboard.up("Control");
    await mouse.waitForFunction(
      (scale) =>
        new DOMMatrix(
          getComputedStyle(document.querySelector("#surface")).transform,
        ).a > scale,
      dragged.scale,
    );
    const wheelZoom = await geometry(mouse);
    near(wheelZoom.scale, dragged.scale * Math.exp(0.3));
    assert.deepEqual(await remoteEvents(mouse), []);
    await mouse.mouse.wheel(0, 40);
    await mouse.waitForFunction(() =>
      window.remoteEvents.some((event) => event.type === "wheel"),
    );
    unchanged(await geometry(mouse), wheelZoom);
    await mode.click();
    unchanged(await geometry(mouse), wheelZoom);
    await mouse.getByRole("button", { name: "Fit desktop to window" }).click();
    near((await geometry(mouse)).scale, 1);
    await scenario(
      "宿主共享字号不按远端文档 rem 解析，原始 surface 与 frame root 不改写",
      async () => {
        const css = await Bun.file(
          new URL("../src/generated/typography.css", import.meta.url),
        ).text();
        await page.evaluate(async (css) => {
          const style = document.createElement("style");
          style.textContent = css;
          document.head.append(style);
          document.documentElement.style.fontSize = "32px";
          document.documentElement.dataset.textSize = "normal";
          const frame = document.createElement("iframe");
          frame.id = "original-viewer";
          frame.srcdoc =
            '<!doctype html><style>html{font-size:10px}#surface{width:300px;height:120px}.ib{height:32px;width:32px}</style><div id="surface"></div><div id="tools"></div>';
          await new Promise((resolve) => {
            frame.addEventListener("load", resolve, { once: true });
            document.body.append(frame);
          });
          window.frameSurface = frame.contentDocument.getElementById("surface");
          window.stopFrameZoom = window.setupFrameZoom(
            frame.contentDocument,
            (key) => key,
          );
          window.frameFit = frame.contentDocument.querySelector(".zoom-level");
          window.hostChildCount = document.body.childElementCount;
        }, css);
        for (const [mode, size] of [
          ["normal", 24],
          ["small", 22],
          ["large", 26],
        ]) {
          await page.evaluate(
            (mode) =>
              window.updatePresentationLayout(mode, "same-frame", () => {
                document.documentElement.dataset.textSize = mode;
              }),
            mode,
          );
          await frames(page);
          const metrics = await page.evaluate(() => {
            const doc =
              document.getElementById("original-viewer").contentDocument;
            const fit = doc.querySelector(".zoom-level"),
              style = doc.defaultView.getComputedStyle(fit);
            return {
              size: parseFloat(style.fontSize),
              line: parseFloat(style.lineHeight),
              height: fit.getBoundingClientRect().height,
              root: doc.defaultView.getComputedStyle(doc.documentElement)
                .fontSize,
              same:
                fit === window.frameFit &&
                doc.getElementById("surface") === window.frameSurface,
              children:
                document.body.childElementCount === window.hostChildCount,
            };
          });
          near(metrics.size, size);
          assert.ok(metrics.height >= metrics.line + 8);
          assert.deepEqual(
            [metrics.root, metrics.same, metrics.children],
            ["10px", true, true],
          );
        }
        await page.evaluate(() => window.stopFrameZoom());
        assert.equal(
          await page
            .locator("#original-viewer")
            .evaluate(
              (frame) =>
                frame.contentDocument.querySelector("#spool-voxl-zoom") ===
                null,
            ),
          true,
        );
      },
    );
    assert.deepEqual(errors, []);
  },
);
