import assert from "node:assert/strict";
import test from "node:test";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";

const chrome = process.env.CHROME_BIN;

test(
  "交互控件使用最新回调、回滚丢失的草稿，真实 Worker 可交互并报告初始化失败",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    requireRunTemp();
    const server = await createTestViteServer(t, {
      configFile: false,
      root: new URL("..", import.meta.url).pathname,
      plugins: [
        {
          name: "intelligent-ui-regression-page",
          configureServer(server) {
            server.middlewares.use((req, res, next) => {
              if (req.url !== "/iui-regression") return next();
              res.setHeader("Content-Type", "text/html");
              res.end(
                '<!doctype html><html><body><div id="root"></div><script type="module" src="/test/intelligent-ui-fixture.tsx"></script></body></html>',
              );
            });
          },
        },
      ],
      esbuild: { jsx: "automatic" },
      optimizeDeps: {
        include: [
          "react",
          "react-dom/client",
          "react-dom",
          "react/jsx-runtime",
          "quickjs-emscripten-core",
          "@jitl/quickjs-wasmfile-release-sync",
          "sucrase",
          "sucrase/dist/esm/parser/index.js",
          "sucrase/dist/esm/parser/tokenizer/types.js",
          "@lezer/javascript",
        ],
      },
      server: {
        host: "127.0.0.1",
        port: 0,
        fs: { allow: [new URL("../..", import.meta.url).pathname] },
      },
    });
    await server.listen();
    const browser = await chromium.launch({
      executablePath: chrome,
      headless: true,
    });
    t.after(() => browser.close());
    const page = await browser.newPage();
    page.setDefaultTimeout(15000);
    const errors = [];
    page.on("pageerror", (error) => errors.push(error.message));
    const url = server.resolvedUrls.local[0] + "iui-regression";
    await page.goto(url);
    await page.waitForFunction(() => Boolean(window.iuiFixture));
    await page.evaluate(() => window.iuiFixture.controls());

    // rAF 调度后改变 handlerId 和 dispatch；帧执行时必须使用新的二者。
    await page.getByLabel("Users").fill("50");
    await page.evaluate(() => {
      window.iuiFixture.update({ handlerId: "h2" });
      window.iuiFixture.flushFrames();
    });
    assert.deepEqual(await page.evaluate(() => window.iuiFixture.calls), [
      { handlerId: "h2", args: [50], dispatch: 1 },
    ]);
    assert.equal(await page.getByLabel("Users").inputValue(), "50");
    await page.evaluate(() =>
      window.iuiFixture.update({ ack: 1, sliderValue: 50 }),
    );

    // 有未确认事件时，重启代数变化必须抛弃本地值，随后继续响应权威状态。
    await page.getByLabel("Users").fill("70");
    await page.evaluate(() => window.iuiFixture.flushFrames());
    await page.getByLabel("Note", { exact: true }).fill("unconfirmed");
    await page.evaluate(() =>
      window.iuiFixture.update({
        epoch: 1,
        ack: 0,
        sliderValue: 10,
        inputValue: "recovered",
      }),
    );
    await page.waitForFunction(
      () =>
        document.querySelector('input[type="range"]').value === "10" &&
        document.querySelector('input[type="text"]').value === "recovered",
    );
    await page.evaluate(() =>
      window.iuiFixture.update({ sliderValue: 25, inputValue: "sibling" }),
    );
    assert.equal(await page.getByLabel("Users").inputValue(), "25");
    assert.equal(
      await page.getByLabel("Note", { exact: true }).inputValue(),
      "sibling",
    );

    // 被拒绝的 dispatch 不等待永远不会抵达的确认。
    await page.evaluate(() => window.iuiFixture.update({ reject: true }));
    await page.getByLabel("Users").fill("80");
    await page.evaluate(() => window.iuiFixture.flushFrames());
    await page.getByLabel("Note", { exact: true }).fill("rejected");
    assert.equal(await page.getByLabel("Users").inputValue(), "25");
    assert.equal(
      await page.getByLabel("Note", { exact: true }).inputValue(),
      "sibling",
    );

    // 未发送的 rAF 也不能跨越重启被执行。
    const sentBefore = await page.evaluate(
      () => window.iuiFixture.calls.length,
    );
    await page.evaluate(() => window.iuiFixture.update({ reject: false }));
    await page.getByLabel("Users").fill("90");
    await page.evaluate(() => {
      window.iuiFixture.update({ epoch: 2 });
    });
    await page.evaluate(() => window.iuiFixture.flushFrames());
    assert.equal(
      await page.evaluate(() => window.iuiFixture.calls.length),
      sentBefore,
    );

    // 输入风暴只保留最新草稿；旧代次确认后用当前回调重发，最终值不丢失。
    await page.reload();
    await page.waitForFunction(() => Boolean(window.iuiFixture));
    await page.evaluate(() => window.iuiFixture.controls());
    const input = page.getByLabel("Note", { exact: true });
    await input.fill("first");
    for (const value of ["second", "third", "latest"]) await input.fill(value);
    assert.equal(await page.evaluate(() => window.iuiFixture.calls.length), 1);
    await page.evaluate(() => window.iuiFixture.update({ ack: 1, inputValue: "first" }));
    await page.waitForFunction(() => window.iuiFixture.calls.length === 2);
    assert.deepEqual(await page.evaluate(() => window.iuiFixture.calls[1].args), ["latest"]);
    await page.evaluate(() => window.iuiFixture.update({ ack: 2, dropped: 2 }));
    await page.waitForFunction(() => window.iuiFixture.calls.length === 3);
    assert.deepEqual(await page.evaluate(() => window.iuiFixture.calls[2].args), ["latest"]);
    await page.evaluate(() => window.iuiFixture.update({ ack: 3, inputValue: "latest" }));
    assert.equal(await input.inputValue(), "latest");
    await page.getByLabel("Users").fill("30");
    await page.evaluate(() => window.iuiFixture.flushFrames());
    for (const value of ["40", "50", "60"]) {
      await page.getByLabel("Users").fill(value);
      await page.evaluate(() => window.iuiFixture.flushFrames());
    }
    assert.equal(await page.evaluate(() => window.iuiFixture.calls.length), 4);
    await page.evaluate(() => window.iuiFixture.update({ ack: 4, sliderValue: 30 }));
    await page.waitForFunction(() => window.iuiFixture.calls.length === 5);
    assert.deepEqual(await page.evaluate(() => window.iuiFixture.calls[4].args), [60]);
    await page.evaluate(() => window.iuiFixture.update({ ack: 5, sliderValue: 60 }));
    assert.equal(await page.getByLabel("Users").inputValue(), "60");

    // 全新页面使用真正的 module Worker 和 QuickJS WASM，避免测试仅验证 fake Worker。
    await page.reload();
    await page.waitForFunction(() => Boolean(window.iuiFixture));
    await page.evaluate(() => window.iuiFixture.live());
    try {
      await page.getByRole("button", { name: "10", exact: true }).click();
    } catch (error) {
      error.message += `\n页面内容：${await page.locator("body").innerText()}\n错误：${JSON.stringify(errors)}`;
      throw error;
    }
    await page.getByRole("button", { name: "11", exact: true }).waitFor();
    await page
      .getByRole("button", { name: "Refresh parent 0", exact: true })
      .click();
    await page.getByRole("button", { name: "11", exact: true }).waitFor();
    assert.equal(
      await page
        .locator(
          ".iui-root h1, .iui-root h2, .iui-root h3, .iui-root h4, .iui-root h5, .iui-root h6",
        )
        .count(),
      0,
    );
    assert.deepEqual(errors, []);

    // WASM 404 应主动反馈真实错误，不等待宿主的 5 秒启动超时。
    await page.route("**/*.wasm*", (route) =>
      route.fulfill({ status: 404, body: "missing wasm" }),
    );
    await page.reload();
    await page.waitForFunction(() => Boolean(window.iuiFixture));
    await page.evaluate(() => window.iuiFixture.live());
    await page
      .getByText("Interactive runtime unavailable; showing source code", {
        exact: true,
      })
      .waitFor({ timeout: 3000 });
  },
);
