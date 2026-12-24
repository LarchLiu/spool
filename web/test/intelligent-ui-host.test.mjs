import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { chromium } from "playwright";
import { MarkdownMessage } from "../.test-build/markdown-message.js";
import { translator } from "../.test-build/i18n.js";
import { createTestViteServer } from "./vite-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";

const chrome = process.env.CHROME_BIN;
const localOnlyKey =
  "Inputs and actions stay local. They are not sent to AI or external services.";

test("交互组件来源与本地处理说明由宿主渲染，文档和 AI 来源保持独立", () => {
  for (const locale of ["en", "zh-CN", "ja"]) {
    const t = translator(locale);
    for (const sourceKind of ["ai", "doc"]) {
      const html = renderToStaticMarkup(
        createElement(
          MarkdownMessage,
          {
            t,
            intelligentUI: {
              enabled: true,
              scopeId: "trusted-header",
              allowEOFClose: true,
              locale,
              sourceKind,
            },
          },
          '```intelligent-ui\nexport default () => <Card title="Untrusted title" />;\n```',
        ),
      );
      const header = html.match(
        /<div class="markdown-code-header iui-block-header">([\s\S]*?)<\/div>/,
      )?.[1];
      assert.ok(header);
      assert.ok(
        header.includes(
          t(
            sourceKind === "doc"
              ? "Interactive component · Document"
              : "Interactive component · AI generated",
          ),
        ),
      );
      assert.ok(header.includes(t(localOnlyKey)));
      assert.ok(!header.includes("Untrusted title"));
      assert.ok(html.includes('aria-label="' + t("Source") + '"'));
    }
  }
});

test(
  "交互宿主只挂载可见块、空位恢复等待块，并保留重试、重置提示与可信 chrome",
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
          name: "intelligent-ui-host-page",
          configureServer(server) {
            server.middlewares.use((req, res, next) => {
              if (req.url !== "/iui-host") return next();
              res.setHeader("Content-Type", "text/html");
              res.end(
                '<!doctype html><html><body><div id="root"></div><script type="module" src="/test/intelligent-ui-host-fixture.tsx"></script></body></html>',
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
    const errors = [];
    page.on("pageerror", (error) => errors.push(error.message));
    page.setDefaultTimeout(10000);
    await page.goto(server.resolvedUrls.local[0] + "iui-host");
    await page.waitForFunction(() => Boolean(window.iuiHostFixture));

    // 尚未收到可见性回调的块不应先占满 12 个配额。
    await page.evaluate(() => window.iuiHostFixture.blocks(15));
    assert.deepEqual(
      await page.evaluate(() => window.iuiHostFixture.attempts),
      [],
    );
    await page.evaluate(() => window.iuiHostFixture.visibility([14], true));
    await page
      .locator('[data-index="14"]')
      .getByRole("button", { name: "Local action" })
      .waitFor();
    assert.deepEqual(
      await page.evaluate(() => window.iuiHostFixture.attempts),
      ["ui-14"],
    );
    await page.evaluate(() => window.iuiHostFixture.visibility([14], false));
    assert.equal(
      await page.getByRole("button", { name: "Local action" }).count(),
      0,
    );

    // 使用生产配额实现：13 个可见块中最后一个等待，离屏释放后自动恢复。
    await page.evaluate(() => {
      window.iuiHostFixture.blocks(13);
      window.iuiHostFixture.visibility(
        Array.from({ length: 13 }, (_, index) => index),
        true,
      );
    });
    await page.waitForFunction(
      () => document.querySelectorAll(".iui-root").length === 12,
    );
    const waiting = page.locator('[data-index="12"]');
    assert.equal(
      await waiting.getByRole("status").innerText(),
      "Loading interactive component…",
    );
    assert.equal(await waiting.getByRole("alert").count(), 0);
    await page.evaluate(() => window.iuiHostFixture.visibility([0], false));
    await waiting.getByRole("button", { name: "Local action" }).waitFor();
    assert.equal(
      await page.evaluate(
        () =>
          window.iuiHostFixture.attempts.filter((id) => id === "ui-12").length,
      ),
      2,
    );

    await page.evaluate(() => {
      window.iuiHostFixture.statuses();
      window.iuiHostFixture.visibility([0], true);
      window.iuiHostFixture.status({ stateResetNotice: true });
    });
    await page
      .getByText("Interactive state was reset due to memory budget", {
        exact: true,
      })
      .waitFor();
    // 正式闭合的块也可能尚无有效树，必须继续显示加载态而非空白交互区域。
    await page.evaluate(() =>
      window.iuiHostFixture.status({ status: "pending", tree: null }),
    );
    await page
      .getByText("Loading interactive component…", { exact: true })
      .waitFor();
    assert.equal(await page.locator(".iui-root").count(), 0);
    await page.evaluate(() => window.iuiHostFixture.statuses());
    await page.evaluate(() => {
      window.iuiHostFixture.visibility([0], true);
      window.iuiHostFixture.status({ stateResetNotice: true });
    });
    await page.getByLabel("Local note").fill("local draft");
    await page.waitForFunction(() => window.iuiHostFixture.events.length === 1);
    const event = await page.evaluate(() => window.iuiHostFixture.events[0]);
    assert.equal(event[1], "message-2:ui-0");
    assert.equal(event[3], "input");
    assert.deepEqual(event[4], ["local draft"]);
    assert.deepEqual(event[5], { continuous: true });

    // 错误与熔断只响应用户 Retry，不能因全局空位通知反复执行失败代码。
    await page.evaluate(() => {
      window.iuiHostFixture.status({ status: "error", error: "render failed" });
      window.iuiHostFixture.capacity();
    });
    await page
      .getByRole("alert")
      .getByText("Interactive component could not render: render failed", {
        exact: true,
      })
      .waitFor();
    assert.equal(
      await page.evaluate(() => window.iuiHostFixture.attempts.length),
      1,
    );
    await page.getByRole("button", { name: "Retry", exact: true }).click();
    await page.getByRole("button", { name: "Local action" }).waitFor();
    assert.equal(
      await page.evaluate(() => window.iuiHostFixture.retryCalls()),
      1,
    );
    await page
      .getByText("Interactive state was reset due to memory budget", {
        exact: true,
      })
      .waitFor();

    await page.evaluate(() =>
      window.iuiHostFixture.status(
        { status: "circuit_broken", error: "timeout" },
        false,
      ),
    );
    await page
      .getByText("Interactive component paused after timing out", {
        exact: true,
      })
      .waitFor();
    await page.getByText("trusted fallback source", { exact: true }).waitFor();
    await page.getByRole("button", { name: "Retry", exact: true }).click();
    await page.getByRole("button", { name: "Local action" }).waitFor();
    assert.equal(
      await page.evaluate(() => window.iuiHostFixture.attempts.length),
      2,
    );

    // 来源和本地说明在常驻宿主标题栏，源码模式及流式占位期间仍可读。
    await page.setViewportSize({ width: 360, height: 720 });
    for (const sourceKind of ["ai", "doc"]) {
      await page.evaluate(
        (kind) => window.iuiHostFixture.markdown("zh-CN", kind),
        sourceKind,
      );
      const header = page.locator(".markdown-code-header");
      assert.ok(
        (await header.innerText()).includes(
          sourceKind === "doc" ? "交互组件 · 文档内容" : "交互组件 · AI 生成",
        ),
      );
      assert.ok(
        (await header.innerText()).includes(
          "输入与操作仅在本地处理，不会发送给 AI 或调用外部服务。",
        ),
      );
      assert.equal(
        await header.getByText("Guest title", { exact: true }).count(),
        0,
      );
      assert.equal(
        await header.evaluate((element) => {
          const notice = element.querySelector(".iui-block-local-only");
          const outer = element.getBoundingClientRect();
          const inner = notice.getBoundingClientRect();
          return (
            inner.left >= outer.left &&
            inner.right <= outer.right &&
            inner.bottom <= outer.bottom &&
            inner.width > 0
          );
        }),
        true,
      );
      await page.getByRole("button", { name: "源码", exact: true }).click();
      await page
        .locator("pre")
        .getByText(/Guest title/)
        .waitFor();
      assert.equal(
        await page.locator(".iui-block-local-only").isVisible(),
        true,
      );
      await page.getByRole("button", { name: "预览", exact: true }).click();
    }
    // React 已渲染但尚未提交的新答复不能污染旧订阅的节流或容量回调。
    await page.evaluate(() => {
      window.iuiHostFixture.concurrentSetup();
      window.iuiHostFixture.visibility([0], true);
      window.iuiHostFixture.concurrentSuspend();
    });
    await page.waitForFunction(
      () => window.iuiHostFixture.concurrentResult().speculativeRendered,
    );
    await page.waitForTimeout(160);
    await page.evaluate(() => {
      window.iuiHostFixture.status({ status: "waiting", tree: null });
      window.iuiHostFixture.capacity();
    });
    const updates = await page.evaluate(
      () => window.iuiHostFixture.concurrentResult().sourceUpdates,
    );
    assert.ok(updates.length > 0);
    assert.ok(
      updates.every(
        (update) =>
          update.scopeId === "old-scope" && update.source === "old source",
      ),
    );
    assert.deepEqual(errors, []);
    await page.evaluate(() => window.iuiHostFixture.reset());
  },
);
