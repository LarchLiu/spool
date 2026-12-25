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

const wikiHarness = `
import React from "react";
import { createRoot } from "react-dom/client";
import { WikiReader } from "/src/wiki/reader.tsx";
import { translator } from "/src/i18n.ts";
import "/src/style.css";
import "/src/wiki/reader.css";
const root = createRoot(document.getElementById("root"));
const content = '\`\`\`intelligent-ui\\nexport default function App(){const[n,set]=useValue("n",1);return <Button label={"Wiki value "+n} onClick={()=>set(n+1)}/>}\\n\`\`\`';
let revision = "r1";
const host = {project:"project-fixture",account:"account-fixture",server:"local",locale:"en",t:translator("en"),
  async read(){return {project_id:this.project,account_id:this.account,project_name:"Fixture",status:"published",updating:false,state:{},
    revision:{revision_id:revision},revisions:[],documents:[{path:"index.md",title:"Overview",content},{path:"other.md",title:"Other document",content:"Other content"}],graph:{},changes:""}}};
function show(){root.render(React.createElement(WikiReader,{host}));}
window.wikiLifecycle={show,leave(){root.render(null)},revision(value){revision=value}};
show();
`;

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

test("Wiki leaving a document, revision, or reader clears local interactive state", {
  skip: !chrome, timeout: 120000,
}, async (t) => {
  requireRunTemp();
  const server = await createTestViteServer(t, {
    configFile: false, root: new URL("..", import.meta.url).pathname,
    esbuild: { jsx: "automatic" },
    plugins: [{ name: "wiki-lifecycle", resolveId: id => id === "virtual:wiki-lifecycle" ? "\0wiki-lifecycle" : null,
      load: id => id === "\0wiki-lifecycle" ? wikiHarness : null }],
    server: { host: "127.0.0.1", port: 0 },
  });
  await server.listen();
  const browser = await chromium.launch({ executablePath: chrome, headless: true });
  t.after(() => browser.close());
  const page = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
  page.setDefaultTimeout(15000);
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  await page.route("**/wiki-lifecycle", route => route.fulfill({ contentType: "text/html",
    body: '<div id="root"></div><script type="module" src="/@id/virtual:wiki-lifecycle"></script>' }));
  await page.goto(server.resolvedUrls.local[0] + "wiki-lifecycle");
  const initial = () => page.getByRole("button", { name: "Wiki value 1", exact: true });
  const edit = async () => { await initial().click(); await page.getByRole("button", { name: "Wiki value 2", exact: true }).waitFor(); };
  await edit();
  // Raw/read is still the same document and deliberately retains its state.
  await page.locator(".wiki-mode").getByRole("button", { name: "Source", exact: true }).click();
  await page.locator(".wiki-mode").getByRole("button", { name: "Read", exact: true }).click();
  await page.getByRole("button", { name: "Wiki value 2", exact: true }).waitFor();
  await page.locator(".wiki-document-list").getByRole("button", { name: "Other document", exact: true }).click();
  await page.locator(".wiki-document-list").getByRole("button", { name: "Overview", exact: true }).click();
  await initial().waitFor();
  await edit();
  await page.evaluate(() => window.wikiLifecycle.revision("r2"));
  await page.getByRole("button", { name: "Refresh", exact: true }).click();
  await initial().waitFor();
  await edit();
  await page.evaluate(() => window.wikiLifecycle.revision("r1"));
  await page.getByRole("button", { name: "Refresh", exact: true }).click();
  await initial().waitFor();
  await edit();
  await page.evaluate(() => window.wikiLifecycle.leave());
  await page.locator(".wiki-shell").waitFor({ state: "detached" });
  await page.evaluate(() => window.wikiLifecycle.show());
  await initial().waitFor();
  await edit();
  await page.evaluate(() => window.dispatchEvent(new Event("auth-expired")));
  await page.getByText("Sign in again to read this Wiki.", { exact: true }).waitFor();
  await page.getByRole("button", { name: "Retry", exact: true }).click();
  await initial().waitFor();
  assert.deepEqual(errors, []);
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
    await page.evaluate(() => window.iuiHostFixture.status({ restartNotice: true }));
    await page.getByRole("status").filter({
      hasText: "The runtime restarted. Unconfirmed inputs were discarded.",
    }).waitFor();
    await page.evaluate(() => window.iuiHostFixture.status({ restartNotice: false }));
    assert.equal(await page.getByText("The runtime restarted. Unconfirmed inputs were discarded.").count(), 0);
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
    // 成功渲染诊断可在源码模式阅读；不显示key/初值/用户值，切换不创建guest。
    for (const [locale, warning] of [
      ["en", "Conflicting useValue initial values for 1 shared keys. The saved values were kept."],
      ["zh-CN", "1 个共享键的 useValue 声明初值不一致，已保留现有保存值。"],
      ["ja", "1 個の共有キーで useValue の初期値宣言が一致しません。保存済みの値を維持しました。"],
    ]) {
      await page.evaluate(() => {
        window.iuiHostFixture.statuses();
        window.iuiHostFixture.visibility([0], true);
        window.iuiHostFixture.status({defaultConflicts:["private-key"]});
      });
      assert.equal(await page.getByText(warning,{exact:true}).count(),0);
      await page.evaluate(locale => window.iuiHostFixture.sourceMode(locale),locale);
      const notice = page.getByRole("status");
      assert.equal(await notice.innerText(),warning);
      assert.equal((await notice.innerText()).includes("private-key"),false);
      await page.getByText("trusted fallback source",{exact:true}).waitFor();
      assert.equal(await page.evaluate(()=>window.iuiHostFixture.attempts.length),1);
      await page.evaluate(locale => window.iuiHostFixture.sourceMode(locale,"different-scope"),locale);
      assert.equal(await page.getByRole("status").count(),0);
      await page.evaluate(locale => window.iuiHostFixture.sourceMode(locale,"status","rewritten"),locale);
      assert.equal(await page.getByRole("status").count(),0);
      assert.equal(await page.evaluate(()=>window.iuiHostFixture.attempts.length),1);
      // 失败态不显示过期冲突提示。
      await page.evaluate(() => {
        window.iuiHostFixture.statuses();
        window.iuiHostFixture.visibility([0], true);
        window.iuiHostFixture.status({status:"error",error:"boom",defaultConflicts:["private-key"]});
      });
      await page.evaluate(locale => window.iuiHostFixture.sourceMode(locale),locale);
      assert.equal(await page.getByRole("status").count(),0);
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
