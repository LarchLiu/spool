import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";

async function fixture(t) {
  requireRunTemp();
  const server = await createTestViteServer(t, {
    configFile: false,
    root: fileURLToPath(new URL("..", import.meta.url)),
    plugins: [
      {
        name: "wiki-question-ui",
        configureServer(server) {
          server.middlewares.use((req, res, next) => {
            if (req.url !== "/wiki-question-ui") return next();
            res.setHeader("Content-Type", "text/html");
            res.end(
              '<!doctype html><html><head><meta name="viewport" content="width=device-width,initial-scale=1"></head><body><div id="root"></div><script type="module" src="/test/intelligent-ui-wiki-question-fixture.tsx"></script></body></html>',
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
      hmr: false,
      fs: { allow: [fileURLToPath(new URL("../..", import.meta.url))] },
    },
  });
  await server.listen();
  const browser = await chromium.launch({
    executablePath: process.env.CHROME_BIN,
    headless: true,
  });
  t.after(() => browser.close());
  const context = await browser.newContext({
    locale: "en-US",
    viewport: { width: 1100, height: 950 },
    permissions: ["clipboard-read", "clipboard-write"],
  });
  const page = await context.newPage();
  page.setDefaultTimeout(15000);
  const errors = [],
    workers = [];
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("worker", (worker) => workers.push(worker.url()));
  await page.goto(server.resolvedUrls.local[0] + "wiki-question-ui");
  await page.waitForFunction(() => Boolean(window.wikiQuestionUI));
  return { page, errors, workers };
}
const action = (page, count = 0, label = "Wiki answer") =>
  page.getByRole("button", { name: `${label} ${count}`, exact: true });
async function poll(page) {
  const reads = await page.evaluate(() => window.wikiQuestionUI.reads());
  await page.waitForFunction(
    (previous) => window.wikiQuestionUI.reads() > previous,
    reads,
  );
}

test(
  "Wiki 提问窗本地联动、源码复制、轮询保值与关闭/换身份清理",
  { skip: !process.env.CHROME_BIN, timeout: 90000 },
  async (t) => {
    const { page, errors, workers } = await fixture(t);
    await action(page).click();
    await action(page, 1).waitFor();
    await page.getByText("Linked 1", { exact: true }).waitFor();
    await poll(page);
    await action(page, 1).waitFor();
    const block = page
      .locator(".wiki-question-message.assistant .markdown-code-block")
      .first();
    await block.getByRole("button", { name: "Copy code", exact: true }).click();
    assert.equal(
      await page.evaluate(() => navigator.clipboard.readText()),
      await page.evaluate(() => window.wikiQuestionUI.counter("Wiki answer")),
    );
    await block.getByRole("button", { name: "Source", exact: true }).click();
    await block.locator("pre").waitFor();
    await block.getByRole("button", { name: "Preview", exact: true }).click();
    await action(page, 1).waitFor();
    await page.getByRole("button", { name: "Close", exact: true }).click();
    await page
      .locator(".wiki-question-message .iui-root")
      .waitFor({ state: "detached" });
    await page.evaluate(() => window.wikiQuestionUI.open(true));
    await action(page).click();
    await action(page, 1).waitFor();
    await page.evaluate(() =>
      window.wikiQuestionUI.identity({ account: "different-account" }),
    );
    await action(page).waitFor();
    assert.equal(workers.length, 1);
    assert.deepEqual(errors, []);
  },
);

test(
  "Wiki 提问窗流式前缀跨完成保值，切换引导/停止不执行历史答案",
  { skip: !process.env.CHROME_BIN, timeout: 90000 },
  async (t) => {
    const { page, errors } = await fixture(t);
    await action(page).waitFor();
    await page.evaluate(() =>
      window.wikiQuestionUI.update(
        '```intelligent-ui\nexport default function Counter(){const[count,setCount]=useValue("count",0);return <Stack><Button label={"Live "+count} onClick={()=>setCount(count+1)}/>',
        "running",
      ),
    );
    await action(page, 0, "Live").click();
    await action(page, 1, "Live").waitFor();
    await page.evaluate(() =>
      window.wikiQuestionUI.update(
        '```intelligent-ui\nexport default function Counter(){const[count,setCount]=useValue("count",0);return <Stack><Button label={"Live "+count} onClick={()=>setCount(count+1)}/></Stack>;}\n```\n',
        "completed",
        { phase: "final_answer" },
      ),
    );
    await action(page, 1, "Live").waitFor();
    await page.evaluate(() => {
      const api = window.wikiQuestionUI;
      const old = api.snapshot().transcript.parts;
      api.set([
        ...old,
        {
          role: "user",
          kind: "text",
          id: "next",
          text: "Wiki question:\nFollow-up",
        },
        {
          role: "assistant",
          kind: "text",
          text_origin: "model",
          text: api.fence(api.counter("Next")),
        },
      ]);
    });
    await action(page, 0, "Next").waitFor();
    assert.equal(await action(page, 1, "Live").count(), 0);
    assert.equal(await page.locator(".iui-root").count(), 1);
    await page.evaluate(() =>
      window.wikiQuestionUI.update(
        window.wikiQuestionUI.fence(window.wikiQuestionUI.counter("Next")),
        "stopped",
      ),
    );
    await page.locator(".iui-root").waitFor({ state: "detached" });
    assert.deepEqual(errors, []);
  },
);

test(
  "Wiki 提问窗混合来源、commentary 和截断不执行，权限失效清理",
  { skip: !process.env.CHROME_BIN, timeout: 90000 },
  async (t) => {
    const { page, errors } = await fixture(t);
    await action(page).waitFor();
    for (const extra of [
      { text_origin: "local_command" },
      { text_origin: undefined },
      { cut: 4 },
      { phase: "commentary" },
    ]) {
      await page.evaluate(
        (extra) =>
          window.wikiQuestionUI.update(
            window.wikiQuestionUI.source,
            "completed",
            extra,
          ),
        extra,
      );
      await poll(page);
      await page.locator(".iui-root").waitFor({ state: "detached" });
    }
    await page.evaluate(() => window.wikiQuestionUI.update());
    await action(page).waitFor();
    await page.evaluate(() => window.wikiQuestionUI.revoke(403));
    await page.getByText("Fixture access revoked", { exact: true }).waitFor();
    await page.locator(".iui-root").waitFor({ state: "detached" });
    assert.deepEqual(errors, []);
  },
);
