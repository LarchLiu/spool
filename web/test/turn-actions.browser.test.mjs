import { test } from "node:test";
import assert from "node:assert/strict";
import { chromium } from "playwright";
import { readStyles } from "../../tools/read-styles.mjs";

const chrome = process.env.CHROME_BIN;

test(
  "审批记录支持展开、收起、实时追加和回合切换",
  {
    skip: !chrome,
    timeout: 60000,
  },
  async (context) => {
    assert.ok(process.env.SPOOL_RUN_ROOT, "通过 tools/run.sh 运行浏览器检查");
    const result = await Bun.build({
      entrypoints: ["spool-turn-actions-fixture"],
      target: "browser",
      plugins: [
        {
          name: "turn-actions-fixture",
          setup(build) {
            build.onResolve({ filter: /^spool-turn-actions-fixture$/ }, () => ({
              path: "fixture",
              namespace: "turn-actions-fixture",
            }));
            build.onLoad(
              { filter: /.*/, namespace: "turn-actions-fixture" },
              () => ({
                loader: "tsx",
                resolveDir: new URL("..", import.meta.url).pathname,
                contents: `
            import React from 'react';
            import { createRoot } from 'react-dom/client';
            import { flushSync } from 'react-dom';
            import { TurnActions } from './src/turn-identity.tsx';
            import { translator } from './src/i18n.ts';
            const root = createRoot(document.getElementById('root'));
            const person = { id: 'operator', nickname: 'Fixture' };
            const chat = { id: 'chat', user_id: person.id, participants: [person] };
            window.renderActions = (count, turnId = 'turn') => {
              const actions = Array.from({ length: count }, (_, index) => ({
                id: 'action-' + index,
                user_id: person.id,
                kind: 'approve',
                summary: '审批命令 ' + index + ' 结束',
                created_at: 1000 + index,
              }));
              flushSync(() => root.render(<TurnActions chat={chat}
                turn={{ id: turnId, actions }} locale="zh-CN" t={translator('zh-CN')} />));
            };
            window.renderActions(12);
          `,
              }),
            );
          },
        },
      ],
    });
    assert.equal(result.success, true, result.logs.map(String).join("\n"));
    const bundle = await result.outputs[0].text();
    const styles = readStyles(new URL("../src/style.css", import.meta.url));
    const server = Bun.serve({
      hostname: "127.0.0.1",
      port: 0,
      fetch(request) {
        const path = new URL(request.url).pathname;
        if (path === "/fixture.js")
          return new Response(bundle, {
            headers: { "content-type": "text/javascript" },
          });
        if (path === "/style.css")
          return new Response(styles, {
            headers: { "content-type": "text/css" },
          });
        return new Response(
          `<!doctype html><html lang="zh-CN"><head>
        <meta name="viewport" content="width=device-width, initial-scale=1">
        <link rel="stylesheet" href="/style.css">
        </head><body><main style="padding:16px" id="root"></main>
        <script type="module" src="/fixture.js"></script></body></html>`,
          { headers: { "content-type": "text/html" } },
        );
      },
    });
    context.after(() => server.stop(true));
    const browser = await chromium.launch({
      executablePath: chrome,
      headless: true,
    });
    context.after(() => browser.close());
    for (const width of [1000, 390]) {
      const page = await browser.newPage({ locale: "en-US", viewport: { width, height: 800 } });
      try {
        const errors = [];
        page.on("pageerror", (error) => errors.push(error.message));
        await page.goto(server.url.href);
        await page.waitForFunction(
          () => typeof window.renderActions === "function",
        );
        const rows = page.locator(".turn-actions > li");
        const toggle = page.getByRole("button", { name: /显示更多|收起/ });
        const summaries = () =>
          rows
            .allTextContents()
            .then((values) =>
              values.map((value) =>
                Number(value.match(/审批命令 (\d+) 结束/)[1]),
              ),
            );
        assert.deepEqual(await summaries(), [7, 8, 9, 10, 11]);
        assert.equal(await toggle.textContent(), "显示更多 (7)");
        assert.equal(await toggle.getAttribute("aria-expanded"), "false");
        const listId = await toggle.getAttribute("aria-controls");
        assert.equal(await page.locator("ul").getAttribute("id"), listId);
        await toggle.focus();
        await page.keyboard.press("Enter");
        assert.equal(await rows.count(), 12);
        assert.equal(await toggle.getAttribute("aria-expanded"), "true");
        assert.equal(await toggle.textContent(), "收起");
        await page.evaluate(() => window.renderActions(13));
        assert.equal(await rows.count(), 13, "同一回合更新保留展开状态");
        await toggle.click();
        assert.deepEqual(await summaries(), [8, 9, 10, 11, 12]);
        await page.evaluate(() => window.renderActions(14));
        assert.deepEqual(await summaries(), [9, 10, 11, 12, 13]);
        assert.equal(await toggle.textContent(), "显示更多 (9)");
        await toggle.click();
        await page.evaluate(() => window.renderActions(8, "another-turn"));
        assert.equal(await rows.count(), 5, "新回合不继承其他回合的展开状态");
        assert.deepEqual(await summaries(), [3, 4, 5, 6, 7]);
        await page.evaluate(() => window.renderActions(5, "another-turn"));
        assert.equal(await rows.count(), 5);
        assert.equal(await toggle.count(), 0);
        await page.evaluate(() => window.renderActions(0, "another-turn"));
        assert.equal(await rows.count(), 0);
        assert.equal(await page.locator("#root").textContent(), "");
        assert.deepEqual(errors, []);
      } finally {
        await page.close();
      }
    }
  },
);
