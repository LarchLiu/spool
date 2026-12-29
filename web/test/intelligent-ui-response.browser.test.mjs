import assert from "node:assert/strict";
import test from "node:test";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";

const chrome = process.env.CHROME_BIN;

test(
  "完整逻辑答案隔离 commentary、跨片段围栏与实例，并在完成时保留源码和 IME",
  {
    skip: !chrome,
    timeout: 120000,
  },
  async (t) => {
    requireRunTemp();
    const server = await createTestViteServer(t, {
      configFile: false,
      root: new URL("..", import.meta.url).pathname,
      plugins: [
        {
          name: "intelligent-ui-response-page",
          configureServer(server) {
            server.middlewares.use((req, res, next) => {
              if (req.url !== "/iui-response") return next();
              res.setHeader("Content-Type", "text/html");
              res.end(
                '<!doctype html><html><body><div id="root"></div><script type="module" src="/test/intelligent-ui-response-fixture.tsx"></script></body></html>',
              );
            });
          },
        },
      ],
      esbuild: { jsx: "automatic" },
      optimizeDeps: {
        include: [
          "react",
          "react-dom",
          "react-dom/client",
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
    const page = await browser.newPage({
      locale: "en-US",
      viewport: { width: 1000, height: 1000 },
    });
    page.setDefaultTimeout(15000);
    const errors = [];
    page.on("pageerror", (error) => errors.push(error.message));
    await page.goto(server.resolvedUrls.local[0] + "iui-response");
    await page.waitForFunction(() => Boolean(window.iuiResponse));
    await page.evaluate(() => window.iuiResponse.start(true));
    await page
      .getByRole("button", { name: "First 100", exact: true })
      .waitFor();
    assert.equal(await page.locator(".iui-block-streaming").count(), 1);
    await page.getByRole("button", { name: "Working", exact: true }).click();
    assert.equal(
      await page.locator(".tool-progress-message .iui-root").count(),
      0,
    );
    await page.evaluate(() => window.iuiResponse.closeFence());
    await page
      .getByRole("button", { name: "Second 200", exact: true })
      .waitFor();
    assert.equal(
      await page.locator(".assistant .markdown-code-block").count(),
      2,
    );
    assert.equal(await page.locator(".iui-block-streaming").count(), 0);
    await page.getByRole("button", { name: "First 100", exact: true }).click();
    await page
      .getByRole("button", { name: "First 101", exact: true })
      .waitFor();
    await page.getByRole("button", { name: "Second 200", exact: true }).click();
    await page
      .getByRole("button", { name: "Second 201", exact: true })
      .waitFor();

    // 源码块和另一个控件的未提交 IME 草稿同时跨越 phase 更新与完成快照合并。
    await page
      .locator(".assistant .markdown-code-block")
      .first()
      .getByRole("button", { name: "Source", exact: true })
      .click();
    const input = page.getByLabel("Composition", { exact: true });
    await input.focus();
    await input.dispatchEvent("compositionstart", { data: "" });
    await input.fill("zhong");
    await page.evaluate(() => {
      window.savedInput = document.querySelector(".iui-input");
      window.savedSource = document.querySelector(".assistant pre");
      window.iuiResponse.finish();
    });
    await page.locator('.assistant[data-response-state="complete"]').waitFor();
    assert.equal(
      await page.evaluate(
        () =>
          document.activeElement === window.savedInput &&
          window.savedInput.isConnected,
      ),
      true,
    );
    assert.equal(
      await page.evaluate(
        () => document.querySelector(".assistant pre") === window.savedSource,
      ),
      true,
    );
    assert.equal(await input.inputValue(), "zhong");
    await input.fill("中文草稿");
    await input.dispatchEvent("compositionend", { data: "中文草稿" });
    await page.getByText("Saved: 中文草稿", { exact: true }).waitFor();
    await page
      .locator(".assistant .markdown-code-block")
      .first()
      .getByRole("button", { name: "Preview", exact: true })
      .click();
    await page
      .getByRole("button", { name: "First 101", exact: true })
      .waitFor();
    await page
      .getByRole("button", { name: "Second 201", exact: true })
      .waitFor();
    await page.evaluate(() => window.iuiResponse.leave());
    await page.evaluate(() => window.iuiResponse.returnToChat());
    await page
      .getByRole("button", { name: "First 100", exact: true })
      .waitFor();
    await page
      .getByRole("button", { name: "Second 200", exact: true })
      .waitFor();
    assert.equal(await input.inputValue(), "");
    assert.deepEqual(errors, []);
  },
);
