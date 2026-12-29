import { test } from "node:test";
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { chromium } from "playwright";
import { readStyles } from "../../tools/read-styles.mjs";

const chrome = process.env.CHROME_BIN;
const root = new URL("../../", import.meta.url);
const tinyPNG = Buffer.from(
  "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII=",
  "base64",
);
function near(actual, expected, tolerance = 0.05) {
  assert.ok(
    Math.abs(actual - expected) < tolerance,
    `${actual} != ${expected}`,
  );
}
async function geometry(page, diagram = false) {
  return page
    .locator(diagram ? ".markdown-mermaid-viewport" : ".image-preview-viewport")
    .evaluate((host) => {
      const image = host.querySelector("img");
      const matrix = new DOMMatrix(getComputedStyle(image).transform);
      const bounds = host.getBoundingClientRect();
      const rendered = image.getBoundingClientRect();
      return {
        scale: matrix.a,
        x: matrix.e,
        y: matrix.f,
        width: host.clientWidth,
        height: host.clientHeight,
        left: bounds.left,
        top: bounds.top,
        imageWidth: image.naturalWidth,
        imageHeight: image.naturalHeight,
        renderedWidth: rendered.width,
        renderedHeight: rendered.height,
      };
    });
}
async function settled(page, diagram = false) {
  const selector = diagram
    ? ".markdown-mermaid-viewport img"
    : ".image-preview-viewport img";
  await page.waitForFunction((selector) => {
    const image = document.querySelector(selector);
    return image?.naturalWidth > 0 && !image.hidden && image.style.transform;
  }, selector);
  await page.evaluate(
    () =>
      new Promise((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(resolve)),
      ),
  );
  return geometry(page, diagram);
}

test(
  "image and Mermaid dialogs share real browser zoom, pan and reset semantics",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    assert.ok(
      process.env.SPOOL_RUN_ROOT,
      "run browser checks through tools/run.sh",
    );
    const result = await Bun.build({
      entrypoints: [
        new URL("image-preview-fixture.tsx", import.meta.url).pathname,
      ],
      target: "browser",
    });
    assert.equal(result.success, true, result.logs.map(String).join("\n"));
    const bundle = await result.outputs[0].text();
    const styles = readStyles(new URL("web/src/style.css", root));
    let retries = 0;
    const progressive = await readFile(
      new URL("image-preview-progressive.jpg", import.meta.url),
    );
    const streams = new Map();
    const finish = (id, bytes) => {
      const controller = streams.get(id);
      assert.ok(controller, `${id} image request is waiting`);
      controller.enqueue(bytes);
      controller.close();
      streams.delete(id);
    };
    const replace = (name, id) =>
      page.evaluate(
        ({ name, id }) =>
          window.dispatchEvent(
            new CustomEvent("preview:replace", {
              detail: { name, url: `/api/chats/test/attachments?id=${id}` },
            }),
          ),
        { name, id },
      );
    const server = Bun.serve({
      hostname: "127.0.0.1",
      port: 0,
      async fetch(request) {
        const url = new URL(request.url);
        if (url.pathname === "/viewer.js")
          return new Response(bundle, {
            headers: { "content-type": "text/javascript" },
          });
        if (url.pathname === "/style.css")
          return new Response(styles, {
            headers: { "content-type": "text/css" },
          });
        const files = {
          "/segmented-tabs.css": "web/src/segmented-tabs.css",
          "/history-search.css": "web/src/history-search.css",
        };
        if (files[url.pathname])
          return new Response(
            await readFile(new URL(files[url.pathname], root)),
            {
              headers: {
                "content-type": url.pathname.endsWith(".css")
                  ? "text/css"
                  : "text/javascript",
              },
            },
          );
        if (url.pathname === "/api/chats/test/attachments") {
          const id = url.searchParams.get("id");
          if (id === "switch")
            return new Response(tinyPNG, {
              headers: {
                "content-type": "image/png",
                "cache-control": "no-store",
              },
            });
          if (["slow", "progressive"].includes(id))
            return new Response(
              new ReadableStream({
                start(controller) {
                  streams.set(id, controller);
                  if (id === "progressive")
                    controller.enqueue(
                      progressive.subarray(0, progressive.length - 2),
                    );
                },
                cancel() {
                  streams.delete(id);
                },
              }),
              {
                headers: {
                  "content-type":
                    id === "progressive" ? "image/jpeg" : "image/png",
                  "cache-control": "no-store",
                },
              },
            );
          if (url.searchParams.get("id") === "animation")
            return new Response(
              await readFile(
                new URL(
                  "android/app/src/test/resources/image-animation/fast.gif",
                  root,
                ),
              ),
              {
                headers: { "content-type": "image/gif" },
              },
            );
          if (request.method === "GET") retries++;
          return retries === 1
            ? new Response("retry", { status: 503 })
            : new Response(tinyPNG, {
                headers: { "content-type": "image/png" },
              });
        }
        return new Response(
          '<!doctype html><html><head><link rel="stylesheet" href="/style.css"></head><body><div id="root"></div><script type="module" src="/viewer.js"></script></body></html>',
          {
            headers: { "content-type": "text/html" },
          },
        );
      },
    });
    t.after(() => server.stop(true));
    const browser = await chromium.launch({
      executablePath: chrome,
      headless: true,
    });
    t.after(() => browser.close());
    const page = await browser.newPage({
      locale: "en-US",
      viewport: { width: 1000, height: 800 },
      hasTouch: true,
    });
    page.setDefaultTimeout(10000);
    const errors = [],
      consoleErrors = [];
    page.on("pageerror", (error) => errors.push(error.message));
    page.on("console", (message) => {
      if (message.type() === "error") consoleErrors.push(message.text());
    });
    await page.goto(server.url.href);
    const scenario = async (name, check) => {
      try {
        await check();
      } catch (error) {
        error.message = `${name}: ${error.message}\n${await page.locator("body").innerText()}\n${[...errors, ...consoleErrors].join("\n")}`;
        throw error;
      } finally {
        await page.reload();
      }
    };

    await scenario(
      "ordinary images zoom at the pointer, drag, pinch, cancel and reset without closing",
      async () => {
        await page
          .getByRole("button", { name: "Open image", exact: true })
          .click();
        const initial = await settled(page);
        near(
          initial.scale,
          Math.min(
            (initial.width - 32) / 1600,
            (initial.height - 28) / 1200,
            1,
          ),
        );
        await page
          .getByRole("button", { name: "Zoom in", exact: true })
          .click();
        const zoomed = await geometry(page);
        near(zoomed.scale, initial.scale * 1.25);
        await page
          .getByRole("button", { name: "Zoom out", exact: true })
          .click();
        near((await geometry(page)).scale, initial.scale);
        const cx = initial.left + initial.width / 2,
          cy = initial.top + initial.height / 2;
        await page.mouse.move(cx, cy);
        await page.mouse.wheel(0, -60);
        near((await geometry(page)).scale, initial.scale);
        await page.keyboard.down("Control");
        await page.mouse.wheel(0, -60);
        await page.keyboard.up("Control");
        await page.waitForFunction(
          (scale) =>
            new DOMMatrix(
              getComputedStyle(
                document.querySelector(".image-preview-viewport img"),
              ).transform,
            ).a > scale,
          initial.scale,
        );
        const wheel = await geometry(page);
        near(wheel.scale, initial.scale * Math.exp(0.6));
        near(
          wheel.x +
            ((cx - initial.left - initial.x) / initial.scale) * wheel.scale,
          cx - initial.left,
        );
        await page.mouse.down();
        await page.mouse.move(cx + 50, cy + 30, { steps: 4 });
        await page.mouse.up();
        const moved = await geometry(page);
        near(moved.x, wheel.x + 50);
        near(moved.y, wheel.y + 30);
        assert.equal(await page.locator("dialog[open]").count(), 1);
        await page.getByRole("button", { name: "Fit image" }).click();
        near((await geometry(page)).scale, initial.scale);

        const cdp = await page.context().newCDPSession(page);
        const points = (distance, dx = 0, dy = 0) => [
          { x: cx - distance + dx, y: cy + dy, id: 1 },
          { x: cx + distance + dx, y: cy + dy, id: 2 },
        ];
        await cdp.send("Input.dispatchTouchEvent", {
          type: "touchStart",
          touchPoints: points(40),
        });
        await cdp.send("Input.dispatchTouchEvent", {
          type: "touchMove",
          touchPoints: points(80, 20, 15),
        });
        const pinched = await geometry(page);
        near(pinched.scale, initial.scale * 2);
        near(
          pinched.x,
          initial.width / 2 + 20 - (initial.width / 2 - initial.x) * 2,
        );
        near(
          pinched.y,
          initial.height / 2 + 15 - (initial.height / 2 - initial.y) * 2,
        );
        await cdp.send("Input.dispatchTouchEvent", {
          type: "touchCancel",
          touchPoints: [],
        });
        await cdp.detach();
        assert.equal(await page.locator("dialog[open]").count(), 1);
        await page.mouse.dblclick(cx, cy);
        near((await geometry(page)).scale, initial.scale);
        const [download] = await Promise.all([
          page.waitForEvent("download"),
          page.getByRole("link", { name: "Download large.png" }).click(),
        ]);
        assert.equal(download.suggestedFilename(), "large.png");
        await page.keyboard.press("Escape");
        await page.waitForSelector("dialog", { state: "detached" });
        await page
          .getByRole("button", { name: "Open image", exact: true })
          .click();
        near((await settled(page)).scale, initial.scale);
        await page
          .getByRole("button", { name: "Zoom in", exact: true })
          .click();
        await page.evaluate(() =>
          window.dispatchEvent(new Event("preview:replace")),
        );
        await page.waitForFunction(
          () =>
            document.querySelector(".image-preview-viewport img")
              ?.naturalWidth === 8,
        );
        const small = await settled(page);
        near(small.scale, 1);
        near(small.renderedWidth, 8);
        await page
          .getByRole("button", { name: "Zoom in", exact: true })
          .click();
        near((await geometry(page)).renderedWidth, 10);
        await page.setViewportSize({ width: 360, height: 640 });
        near((await settled(page)).scale, 1);
        const toolbar = await page
          .locator(".image-preview-toolbar")
          .evaluate((element) => ({
            width: element.clientWidth,
            scroll: element.scrollWidth,
          }));
        assert.ok(
          toolbar.scroll <= toolbar.width,
          "mobile toolbar does not overflow",
        );
        await page.mouse.click(1, 1);
        await page.waitForSelector("dialog", { state: "detached" });
      },
    );

    await scenario(
      "retry rebinds the picture and animated images keep their native image element",
      async () => {
        await page.getByRole("button", { name: "Open retry image" }).click();
        await page
          .getByRole("button", { name: "Retry", exact: true })
          .waitFor();
        assert.equal(
          await page
            .getByRole("button", { name: "Zoom in", exact: true })
            .isDisabled(),
          true,
        );
        await page.getByRole("button", { name: "Retry", exact: true }).click();
        near((await settled(page)).scale, 1);
        await page
          .getByRole("button", { name: "Zoom in", exact: true })
          .click();
        near((await geometry(page)).scale, 1.25);
        await page.getByRole("button", { name: "Close preview" }).click();
        await page.getByRole("button", { name: "Open animation" }).click();
        await settled(page);
        const image = await page
          .locator(".image-preview-viewport img")
          .elementHandle();
        await page
          .getByRole("button", { name: "Zoom in", exact: true })
          .click();
        assert.equal(
          await image.evaluate(
            (element) =>
              element ===
                document.querySelector(".image-preview-viewport img") &&
              element.isConnected,
          ),
          true,
        );
        // Canvas 的 drawImage 可能只读取 GIF 默认帧，直接检查浏览器实际绘制的像素。
        const frames = [];
        for (let i = 0; i < 8; i++) {
          frames.push(
            (await image.screenshot({ animations: "allow" })).toString(
              "base64",
            ),
          );
          await page.waitForTimeout(70);
        }
        assert.ok(new Set(frames).size > 1, "GIF keeps animating after zoom");
        await page.getByRole("button", { name: "Close preview" }).click();
      },
    );

    await scenario(
      "A to pending B to pending A never enables controls for the detached picture",
      async () => {
        await page
          .getByRole("button", { name: "Open image", exact: true })
          .click();
        await settled(page);
        await replace("switch.png", "switch");
        await settled(page);
        const old = await page
          .locator(".image-preview-viewport img")
          .elementHandle();
        // 浏览器可复用已解码的 A；延迟新节点的 load 通知，稳定复现挂载代次之间的窗口。
        await page.evaluate(() => {
          const hold = (event) => {
            if (
              event.target instanceof HTMLImageElement &&
              event.target.src.endsWith("id=switch")
            )
              event.stopImmediatePropagation();
          };
          document.addEventListener("load", hold, true);
          window.releaseSwitch = () => {
            document.removeEventListener("load", hold, true);
            document
              .querySelector(".image-preview-viewport img")
              .dispatchEvent(new Event("load"));
          };
        });
        await replace("slow.png", "slow");
        await page.waitForFunction(() =>
          document
            .querySelector(".image-preview-viewport img")
            ?.src.endsWith("id=slow"),
        );
        assert.equal(
          await page
            .getByRole("button", { name: "Zoom in", exact: true })
            .isDisabled(),
          true,
        );
        await replace("switch.png", "switch");
        await page.waitForFunction(() =>
          document
            .querySelector(".image-preview-viewport img")
            ?.src.endsWith("id=switch"),
        );
        assert.equal(await old.evaluate((image) => image.isConnected), false);
        assert.equal(
          await page
            .getByRole("button", { name: "Zoom in", exact: true })
            .isDisabled(),
          true,
        );
        assert.equal(
          await page
            .locator(".image-preview-viewport img")
            .evaluate((image) => image.style.transform),
          "",
        );
        await page.waitForFunction(
          () => document.querySelector(".image-preview-viewport img")?.complete,
        );
        await page.evaluate(() => window.releaseSwitch());
        const current = await settled(page);
        await page
          .getByRole("button", { name: "Zoom in", exact: true })
          .click();
        near((await geometry(page)).scale, current.scale * 1.25);
        assert.equal(await old.evaluate((image) => image.style.transform), "");
      },
    );

    await scenario(
      "progressive images remain centered and contained before load completes",
      async () => {
        await page
          .getByRole("button", { name: "Open image", exact: true })
          .click();
        await settled(page);
        await replace("progressive.jpg", "progressive");
        await page.waitForFunction(() => {
          const image = document.querySelector(".image-preview-viewport img");
          return (
            image?.src.endsWith("id=progressive") &&
            image.naturalWidth === 1600 &&
            !image.complete
          );
        });
        const pending = await page
          .locator(".image-preview-viewport")
          .evaluate((host) => {
            const image = host.querySelector("img"),
              bounds = host.getBoundingClientRect(),
              drawn = image.getBoundingClientRect();
            return {
              complete: image.complete,
              width: bounds.width,
              height: bounds.height,
              imageWidth: drawn.width,
              imageHeight: drawn.height,
              x: drawn.left - bounds.left,
              y: drawn.top - bounds.top,
            };
          });
        assert.equal(pending.complete, false);
        assert.ok(
          pending.imageWidth <= pending.width &&
            pending.imageHeight <= pending.height,
        );
        near(pending.x + pending.imageWidth / 2, pending.width / 2);
        near(pending.y + pending.imageHeight / 2, pending.height / 2);
        assert.equal(
          await page
            .getByRole("button", { name: "Zoom in", exact: true })
            .isDisabled(),
          true,
        );
        finish("progressive", progressive.subarray(progressive.length - 2));
        const loaded = await settled(page);
        near(
          loaded.scale,
          Math.min((loaded.width - 32) / 1600, (loaded.height - 28) / 1200, 1),
        );
      },
    );

    await scenario(
      "keyboard users can focus and pan all image edges without changing zoom",
      async () => {
        await page
          .getByRole("button", { name: "Open image", exact: true })
          .click();
        await settled(page);
        for (let i = 0; i < 4; i++)
          await page
            .getByRole("button", { name: "Zoom in", exact: true })
            .click();
        const initial = await geometry(page);
        await page.getByRole("button", { name: "Close preview" }).focus();
        await page.keyboard.press("Tab");
        assert.equal(
          await page
            .locator(".image-preview-viewport")
            .evaluate((host) => host === document.activeElement),
          true,
        );
        await page.keyboard.press("ArrowRight");
        await page.keyboard.press("ArrowDown");
        const moved = await geometry(page);
        near(moved.scale, initial.scale);
        near(moved.x, initial.x - initial.width * 0.1);
        near(moved.y, initial.y - initial.height * 0.1);
        await page.keyboard.press("ArrowLeft");
        await page.keyboard.press("ArrowUp");
        const restored = await geometry(page);
        near(restored.x, initial.x);
        near(restored.y, initial.y);
        near(restored.scale, initial.scale);
        await page.keyboard.press("Escape");
        await page.waitForSelector("dialog", { state: "detached" });
      },
    );

    await scenario(
      "right clicks hit the native image without suppressing its context menu",
      async () => {
        await page
          .getByRole("button", { name: "Open image", exact: true })
          .click();
        const initial = await settled(page);
        const cx = initial.left + initial.width / 2,
          cy = initial.top + initial.height / 2;
        assert.equal(
          await page.evaluate(
            ({ cx, cy }) => document.elementFromPoint(cx, cy)?.tagName,
            { cx, cy },
          ),
          "IMG",
        );
        await page.evaluate(() =>
          document.addEventListener(
            "contextmenu",
            (event) => {
              window.imageContext = {
                image: event.target.tagName === "IMG",
                prevented: event.defaultPrevented,
              };
            },
            { once: true },
          ),
        );
        await page.mouse.click(cx, cy, { button: "right" });
        assert.deepEqual(await page.evaluate(() => window.imageContext), {
          image: true,
          prevented: false,
        });
        assert.equal(await page.locator("dialog[open]").count(), 1);
        const current = await geometry(page);
        near(current.scale, initial.scale);
        near(current.x, initial.x);
        near(current.y, initial.y);
      },
    );

    for (const diagram of [false, true]) {
      await scenario(
        `only a complete background click closes the ${diagram ? "Mermaid" : "image"} dialog`,
        async () => {
          await page
            .getByRole("button", {
              name: diagram ? "Open diagram" : "Open image",
              exact: true,
            })
            .click();
          const image = await settled(page, diagram);
          const inside = [
            image.left + image.width / 2,
            image.top + image.height / 2,
          ];
          const toolbar = await page
            .locator(".image-preview-toolbar > span")
            .boundingBox();
          const title = [
            toolbar.x + toolbar.width / 2,
            toolbar.y + toolbar.height / 2,
          ];
          for (const [start, end] of [
            [[1, 1], inside],
            [inside, [1, 1]],
            [[1, 1], title],
            [title, [1, 1]],
          ]) {
            await page.mouse.move(...start);
            await page.mouse.down();
            await page.mouse.move(...end);
            await page.mouse.up();
            assert.equal(await page.locator("dialog[open]").count(), 1);
          }
          await page.mouse.move(1, 1);
          await page.mouse.down();
          await page
            .locator("dialog")
            .dispatchEvent("pointercancel", { pointerId: 1 });
          await page.mouse.up();
          assert.equal(await page.locator("dialog[open]").count(), 1);
          await page.mouse.click(1, 1);
          await page.waitForSelector("dialog", { state: "detached" });
        },
      );
    }

    for (const diagram of [false, true]) {
      await scenario(
        `${diagram ? "Mermaid" : "image"} two-finger translation preserves both zoom limits`,
        async () => {
          await page
            .getByRole("button", {
              name: diagram ? "Open diagram" : "Open image",
              exact: true,
            })
            .click();
          await settled(page, diagram);
          const host = page.locator(
            diagram ? ".markdown-mermaid-viewport" : ".image-preview-viewport",
          );
          const cdp = await page.context().newCDPSession(page);
          try {
            for (const deltaY of [-1000, 1000]) {
              await page
                .getByRole("button", {
                  name: diagram ? "Fit diagram" : "Fit image",
                })
                .click();
              await host.evaluate((element, deltaY) => {
                const bounds = element.getBoundingClientRect();
                element.dispatchEvent(
                  new WheelEvent("wheel", {
                    ctrlKey: true,
                    deltaY,
                    clientX: bounds.left + bounds.width / 2,
                    clientY: bounds.top + bounds.height / 2,
                    bubbles: true,
                    cancelable: true,
                  }),
                );
              }, deltaY);
              const initial = await geometry(page, diagram);
              const cx = initial.left + initial.width / 2,
                cy = initial.top + initial.height / 2;
              const points = (dx, dy) => [
                { id: 1, x: cx - 50 + dx, y: cy + dy },
                { id: 2, x: cx + 50 + dx, y: cy + dy },
              ];
              await cdp.send("Input.dispatchTouchEvent", {
                type: "touchStart",
                touchPoints: points(0, 0),
              });
              await cdp.send("Input.dispatchTouchEvent", {
                type: "touchMove",
                touchPoints: points(-10, 15),
              });
              const moved = await geometry(page, diagram);
              near(moved.scale, initial.scale);
              near(moved.x, initial.x - 10);
              near(moved.y, initial.y + 15);
              await cdp.send("Input.dispatchTouchEvent", {
                type: "touchCancel",
                touchPoints: [],
              });
            }
          } finally {
            await cdp.detach();
          }
          const initial = await geometry(page, diagram);
          await host.focus();
          await page.keyboard.press("ArrowRight");
          near(
            (await geometry(page, diagram)).x,
            initial.x - initial.width * 0.1,
          );
          near((await geometry(page, diagram)).scale, initial.scale);
        },
      );
    }

    await scenario(
      "Mermaid retains full-window fit and uses the same zoom controls",
      async () => {
        await page.setViewportSize({ width: 1000, height: 800 });
        await page.evaluate(() => {
          document.documentElement.dataset.theme = "dark";
        });
        await page.getByRole("button", { name: "Open diagram" }).click();
        const initial = await settled(page, true);
        await page
          .getByRole("button", { name: "Zoom in", exact: true })
          .click();
        near((await geometry(page, true)).scale, initial.scale * 1.25);
        await page.getByRole("button", { name: "Fit diagram" }).click();
        near((await geometry(page, true)).scale, initial.scale);
        await page.keyboard.press("Escape");
        await page.waitForSelector("dialog", { state: "detached" });
      },
    );
    assert.deepEqual(errors, []);
  },
);
