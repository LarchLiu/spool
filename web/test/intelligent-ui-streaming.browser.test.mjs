import assert from "node:assert/strict";
import test from "node:test";
import { mkdtemp, rm } from "node:fs/promises";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";

const chrome = process.env.CHROME_BIN;
const fence = "```intelligent-ui\n";
const initial = `export default function StreamPanel() {
  const [count, setCount] = useValue("count", 0);
  const [note, setNote] = useValue("note", "seed");
  const [level, setLevel] = useValue("level", 2);
  return <Stack>`;
const controls = `
    <Card title="Streaming controls">
      <Row>
        <Text>{"Saved: " + note + " · Level: " + level}</Text>
        <Input label="Streaming note" value={note} onChange={setNote} />
        <Button label={"Count " + count} onClick={() => setCount(count + 1)} />
        <Slider label="Level" min={0} max={10} step={1} value={level} onChange={setLevel} />`;
const closeFunction = `
      </Row>
    </Card>
  </Stack>;
}`;

async function openFixture(t) {
  const temp = requireRunTemp();
  const server = await createTestViteServer(t, {
    configFile: false,
    root: fileURLToPath(new URL("..", import.meta.url)),
    plugins: [
      {
        name: "intelligent-ui-streaming-page",
        configureServer(server) {
          server.middlewares.use((req, res, next) => {
            if (req.url !== "/iui-streaming") return next();
            res.setHeader("Content-Type", "text/html");
            res.end(
              '<!doctype html><html><head><meta name="viewport" content="width=device-width, initial-scale=1"></head><body><div id="root"></div><script type="module" src="/test/intelligent-ui-streaming-fixture.tsx"></script></body></html>',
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
      fs: { allow: [fileURLToPath(new URL("../..", import.meta.url))] },
    },
  });
  await server.listen();
  const profile = await mkdtemp(join(temp, "iui-streaming-profile-"));
  let context;
  let page;
  let passed = false;
  const errors = [];
  const workers = [];
  t.after(async () => {
    try {
      if (!passed && page) {
        console.error("流式验收失败时的可见状态", {
          body: await page
            .locator("body")
            .innerText()
            .catch(() => "Page closed"),
          errors,
          workers,
        });
      }
    } finally {
      try {
        await context?.close();
      } finally {
        await rm(profile, { recursive: true, force: true });
      }
    }
  });
  context = await chromium.launchPersistentContext(profile, {
    executablePath: chrome,
    headless: true,
    viewport: { width: 1100, height: 1000 },
    permissions: ["clipboard-read", "clipboard-write"],
  });
  page = context.pages()[0];
  page.setDefaultTimeout(15000);
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("worker", (worker) => workers.push(worker.url()));
  await page.goto(server.resolvedUrls.local[0] + "iui-streaming");
  await page.waitForFunction(() => Boolean(window.iuiStreaming));
  return {
    page,
    context,
    errors,
    workers,
    markPassed: () => {
      passed = true;
    },
  };
}

async function change(page, method, ...args) {
  await page.evaluate(
    ({ method, args }) => window.iuiStreaming[method](...args),
    { method, args },
  );
}

test(
  "真实 Worker 输入拒绝保留焦点与已提交值，修正后恢复，硬配额仍熔断",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    const { page, errors, markPassed } = await openFixture(t);
    const source = `export default function Form(){
      const[note,setNote]=useValue("note","seed");
      const[level,setLevel]=useValue("level",2);
      return <Stack>
        <Input label="Validated note" value={note} onChange={v=>{setNote(v);if(v==="bad")throw Error("note rejected");if(v==="quota")setNote("x".repeat(70000));}}/>
        <Slider label="Validated level" min={0} max={10} value={level} onChange={v=>{setLevel(v);if(v>5)throw Error("level rejected");}}/>
        <Select label="Validated choice" value={note} options={["seed","bad","fine"]} onChange={v=>{setNote(v);if(v==="bad")throw Error("choice rejected");}}/>
        <Button label="Rejected action" onClick={()=>{setNote("wrong");throw Error("action rejected");}}/>
        <Text>{"Saved: "+note+" / "+level}</Text>
      </Stack>;
    }`;
    await change(page, "replace", fence + source + "\n```\n", { scopeId: "validated-inputs" });
    await change(page, "finish");
    const input = page.getByRole("textbox", {name:"Validated note", exact:true});
    await input.waitFor();
    const original = await input.elementHandle();
    await input.fill("bad");
    await page.getByRole("alert").filter({hasText:"note rejected"}).waitFor();
    assert.equal(await input.inputValue(), "seed");
    assert.equal(await original.evaluate(element => element.isConnected && document.activeElement === element), true);
    const describedBy = await input.getAttribute("aria-describedby");
    assert.ok(describedBy);
    assert.match(await page.locator(`[id="${describedBy}"]`).innerText(), /not applied/);
    await page.getByText("Saved: seed / 2", {exact:true}).waitFor();
    assert.equal(await page.locator(".iui-block-retry").count(), 0);
    await input.fill("fixed");
    await page.getByText("Saved: fixed / 2", {exact:true}).waitFor();
    assert.equal(await page.getByRole("alert").count(), 0);
    assert.equal(await input.getAttribute("aria-describedby"), null);
    const slider = page.getByRole("slider", {name:"Validated level", exact:true});
    await slider.fill("9");
    await page.getByRole("alert").filter({hasText:"level rejected"}).waitFor();
    assert.equal(await slider.inputValue(), "2");
    await slider.fill("4");
    await page.getByText("Saved: fixed / 4", {exact:true}).waitFor();
    await page.getByRole("button", {name:"Rejected action", exact:true}).click();
    await page.getByRole("alert").filter({hasText:"action rejected"}).waitFor();
    assert.equal(await input.inputValue(), "fixed");
    await page.getByRole("button", {name:"Validated choice", exact:true}).click();
    await page.getByRole("option", {name:"bad", exact:true}).click();
    await page.getByRole("alert").filter({hasText:"choice rejected"}).waitFor();
    assert.equal(await input.inputValue(), "fixed");
    await page.getByRole("button", {name:"Validated choice", exact:true}).click();
    await page.getByRole("option", {name:"fine", exact:true}).click();
    await page.getByText("Saved: fine / 4", {exact:true}).waitFor();
    assert.equal(await page.getByRole("alert").count(), 0);
    await input.fill("quota");
    await page.getByRole("button", {name:"Retry", exact:true}).waitFor();
    assert.equal(await page.locator(".iui-root input").count(), 0);
    await page.getByRole("button", {name:"Retry", exact:true}).click();
    await input.waitFor();
    assert.equal(await input.inputValue(), "fine");
    await page.getByText("Saved: fine / 4", {exact:true}).waitFor();
    assert.deepEqual(errors, []);
    markPassed();
  },
);

test(
  "重写立即撤销旧操作，业务错误等待后续声明，熔断跨源码切换且手动重试最新原文",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    const { page, errors, markPassed } = await openFixture(t);
    await change(page, "replace", fence + initial + controls, {
      scopeId: "rewrite-regression",
    });
    await counter(page, 0).waitFor();
    const next =
      'export default function Next(){const[count,setCount]=useValue("count",0);return <Stack>';
    const oldStillPresent = await page.evaluate(
      ({ fence, next }) => {
        window.iuiStreaming.replace(fence + next);
        const old = document.querySelector(".iui-root button");
        old?.click();
        return Boolean(old);
      },
      { fence, next },
    );
    assert.equal(oldStillPresent, false, "重写提交后不能继续点击旧树");
    await change(
      page,
      "append",
      '<Button label={"Count "+count} onClick={()=>setCount(count+1)}/>',
    );
    await counter(page, 0).waitFor();
    const call = "<Text>{getLimit()}</Text>";
    await change(page, "append", call);
    await page.waitForTimeout(180);
    await counter(page, 0).click();
    await counter(page, 1).waitFor();
    assert.equal(
      await page.locator(".iui-block-retry").count(),
      0,
      "引用错误不能被名字误判为硬限制",
    );
    await change(
      page,
      "append",
      '</Stack>} function getLimit(){return "function arrived";}',
    );
    await page.getByText("function arrived", { exact: true }).waitFor();

    await change(page, "replace", fence + '<Stack>{Array(501).fill("x")}', {
      scopeId: "quota-regression",
    });
    await page.getByRole("alert").waitFor();
    await page.getByRole("button", { name: "Source", exact: true }).click();
    await page.getByRole("button", { name: "Preview", exact: true }).click();
    await page.getByRole("alert").waitFor();
    await change(page, "finish", "</Stack>\n```\n");
    await page.waitForTimeout(150);
    assert.equal(
      await page.locator(".iui-root").count(),
      0,
      "可见性重新订阅不能解除熔断",
    );
    await change(
      page,
      "replace",
      fence + "<Text>Latest corrected source</Text>\n```\n",
    );
    await page.waitForTimeout(150);
    assert.equal(await page.locator(".iui-root").count(), 0);
    // pending 新源码尚未等到100ms定时器时点击，也必须执行当前已提交版本。
    await page.evaluate(
      ({ fence }) => {
        window.iuiStreaming.replace(
          fence + "<Text>Latest corrected source</Text> ",
        );
        document.querySelector(".iui-block-retry").click();
      },
      { fence },
    );
    await page.getByText("Latest corrected source", { exact: true }).waitFor();
    assert.deepEqual(errors, []);
    markPassed();
  },
);

test(
  "流式长面板离屏后保留高度，重新进入视口恢复预览",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    const { page, errors, markPassed } = await openFixture(t);
    await page.setViewportSize({ width: 1000, height: 640 });
    await page.evaluate(() => {
      const spacer = document.createElement("div");
      spacer.style.height = "2800px";
      document.body.append(spacer);
    });
    await change(
      page,
      "replace",
      fence + "<Stack>" + "<Card><Text>Section</Text></Card>".repeat(15),
      { scopeId: "height-regression" },
    );
    await page.locator(".iui-card").first().waitFor();
    const before = await page
      .locator(".iui-block-panel")
      .evaluate((el) => el.offsetHeight);
    assert.ok(before > 800);
    await page.evaluate(() => window.scrollTo(0, document.body.scrollHeight));
    await page.locator(".iui-block-streaming").waitFor({ state: "attached" });
    const after = await page
      .locator(".iui-block-panel")
      .evaluate((el) => el.offsetHeight);
    assert.ok(
      after >= before - 1,
      `离屏高度 ${after} 不应小于可见高度 ${before}`,
    );
    await page.evaluate(() => window.scrollTo(0, 0));
    await page.locator(".iui-card").first().waitFor();
    assert.deepEqual(errors, []);
    markPassed();
  },
);

function counter(page, value) {
  return page.getByRole("button", { name: `Count ${value}`, exact: true });
}

async function copySource(page, source) {
  await page
    .locator(".markdown-code-header")
    .getByRole("button", { name: /^(?:Copy code|Code copied)$/ })
    .click();
  await page.waitForFunction(
    async (expected) => (await navigator.clipboard.readText()) === expected,
    source,
  );
  assert.equal(
    await page.evaluate(() => navigator.clipboard.readText()),
    source,
    "复制内容必须是收到的原文，不能混入可执行前缀的补齐内容",
  );
}

async function inspectSource(page, source) {
  await copySource(page, source);
  await page.getByRole("button", { name: "Source", exact: true }).click();
  const code = page.locator(".markdown-code-block pre code");
  await code.waitFor();
  assert.equal(
    await code.textContent(),
    source + "\n",
    "源码视图仅允许原文加 CommonMark 展示换行，不得出现补齐内容",
  );
  await page.getByRole("button", { name: "Preview", exact: true }).click();
}

async function assertComposition(input, original, draft) {
  assert.equal(
    await input.evaluate((element, saved) => element === saved, original),
    true,
    "流式更新必须保留原始 React 输入框 DOM 节点",
  );
  assert.equal(
    await original.evaluate(
      (element) => element.isConnected && element === document.activeElement,
    ),
    true,
    "流式更新不得抢走焦点或卸载正在组字的输入框",
  );
  assert.equal(await input.inputValue(), draft);
  assert.equal(
    await input.evaluate((element) => element.dataset.compositionEnded ?? "0"),
    "0",
    "源码更新不得意外触发 compositionend",
  );
}

test(
  "未闭合嵌套块真实流式交互、保留半截源码上一帧，并跨追加和闭围栏保留原 DOM/焦点/原生 IME 草稿",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    const { page, context, errors, workers, markPassed } = await openFixture(t);
    let source = initial;
    await change(page, "replace", fence + source);
    await page
      .getByRole("status")
      .filter({ hasText: /(?:Generating|Loading) interactive component/ })
      .waitFor();
    assert.equal(await page.locator(".iui-root button").count(), 0);
    await inspectSource(page, source);

    source += controls;
    await change(page, "append", controls);
    await counter(page, 0).waitFor();
    const input = page.getByRole("textbox", {
      name: "Streaming note",
      exact: true,
    });
    const slider = page.getByRole("slider", { name: "Level", exact: true });
    assert.equal(await input.inputValue(), "seed");
    assert.equal(await slider.inputValue(), "2");
    assert.equal(
      await input.evaluate((element) =>
        element.closest("section")?.textContent.includes("Streaming controls"),
      ),
      true,
      "Card/Row 外层尚未闭合时，内部完整控件应已可见",
    );
    await counter(page, 0).click();
    await counter(page, 1).waitFor();
    await input.fill("local note");
    await slider.focus();
    await page.keyboard.press("ArrowRight");
    await page
      .getByText("Saved: local note · Level: 3", { exact: true })
      .waitFor();
    await inspectSource(page, source);
    await counter(page, 1).waitFor();

    // 顺序追加半截字符串属性、handler 和表达式，已完成的控件始终保持可用。
    for (const [chunk, before, after] of [
      ['\n        <Button label="', 1, 2],
      ['Bonus" onClick={() => setCount(', 2, 3],
    ]) {
      source += chunk;
      await change(page, "append", chunk);
      await counter(page, before).click();
      await counter(page, after).waitFor();
      assert.equal(
        await page.getByRole("button", { name: "Bonus", exact: true }).count(),
        0,
      );
      assert.equal(await input.inputValue(), "local note");
      await inspectSource(page, source);
    }
    const finishHandler = "count + 10)} />";
    source += finishHandler;
    await change(page, "append", finishHandler);
    await page.getByRole("button", { name: "Bonus", exact: true }).click();
    await counter(page, 13).waitFor();
    const expression = '\n        <Stat label="Live state" value={count +';
    source += expression;
    await change(page, "append", expression);
    await counter(page, 13).click();
    await counter(page, 14).waitFor();
    assert.equal(
      await page.getByText("Live state", { exact: true }).count(),
      0,
    );
    await inspectSource(page, source);
    const finishExpression = ' " · " + note + " · " + level} />';
    source += finishExpression;
    await change(page, "append", finishExpression);
    const stat = page.locator(".iui-stat").filter({
      has: page.getByText("Live state", { exact: true }),
    });
    await stat.getByText("14 · local note · 3", { exact: true }).waitFor();

    // Chrome 原生 IME 协议产生可信浏览器事件，不派发合成 composition 事件。
    const cdp = await context.newCDPSession(page);
    await input.focus();
    const original = await input.elementHandle();
    await input.evaluate((element) => {
      element.select();
      element.addEventListener("compositionstart", (event) => {
        element.dataset.trustedComposition = String(event.isTrusted);
      });
      element.addEventListener("compositionend", () => {
        element.dataset.compositionEnded = "1";
      });
    });
    await cdp.send("Input.imeSetComposition", {
      text: "zhong",
      selectionStart: 5,
      selectionEnd: 5,
    });
    assert.equal(await input.getAttribute("data-trusted-composition"), "true");
    await assertComposition(input, original, "zhong");
    await page
      .getByText("Saved: local note · Level: 3", { exact: true })
      .waitFor();

    const lateChild = "\n        <Text>Late child arrived</Text>";
    source += lateChild;
    await change(page, "append", lateChild);
    await page.getByText("Late child arrived", { exact: true }).waitFor();
    await assertComposition(input, original, "zhong");
    const finalTail = `
      </Row>
    </Card>
    <Text>Final original executed</Text>
  </Stack>;
}`;
    source += finalTail;
    await change(page, "append", finalTail);
    await page.getByText("Final original executed", { exact: true }).waitFor();
    // 每一段都超过节流窗口，覆盖 Markdown 将半截围栏先当作源码、随后回收的路径。
    for (const chunk of ["\n`", "`", "`", "\n"]) {
      await change(page, "append", chunk);
      await page.waitForTimeout(150);
      await assertComposition(input, original, "zhong");
    }
    await change(page, "finish");
    await page.locator('main[data-turn-state="complete"]').waitFor();
    await assertComposition(input, original, "zhong");
    await stat.getByText("14 · local note · 3", { exact: true }).waitFor();

    await cdp.send("Input.insertText", { text: "中文草稿" });
    await page
      .getByText("Saved: 中文草稿 · Level: 3", { exact: true })
      .waitFor();
    await stat.getByText("14 · 中文草稿 · 3", { exact: true }).waitFor();
    await counter(page, 14).click();
    await counter(page, 15).waitFor();
    await inspectSource(page, source);
    await counter(page, 15).waitFor();
    assert.equal(await input.inputValue(), "中文草稿");
    await original.dispose();
    await cdp.detach();
    assert.ok(workers.length > 0, "可见交互流程必须启动真实 Worker");
    assert.deepEqual(errors, []);
    markPassed();
  },
);

test(
  "最终原文语法错误、stopped/failed 与最终未闭合均降级原文并销毁旧控件，同 scope 恢复保留提交值、新 scope 重置初值",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    const { page, errors, markPassed } = await openFixture(t);
    const liveSource = initial + controls;
    for (const reason of [
      "invalid-final",
      "mismatched-final",
      "stopped",
      "failed",
      "truncated",
    ]) {
      const scopeId = `streaming-terminal-${reason}`;
      await change(page, "replace", fence + liveSource, { scopeId });
      await counter(page, 0).click();
      await counter(page, 1).waitFor();
      const input = page.getByRole("textbox", {
        name: "Streaming note",
        exact: true,
      });
      await input.fill("discard this state");
      await page
        .getByText("Saved: discard this state · Level: 2", { exact: true })
        .waitFor();
      const oldButton = await counter(page, 1).elementHandle();
      let rawSource = liveSource;
      if (reason === "invalid-final" || reason === "mismatched-final") {
        const invalidTail =
          reason === "invalid-final"
            ? closeFunction + "\nconst invalid = ;"
            : closeFunction.replace("</Card>", "</Stack>");
        rawSource += invalidTail;
        await change(page, "finish", invalidTail + "\n```\n");
        await page.getByRole("alert").waitFor();
      } else if (reason === "truncated") {
        await change(page, "finish");
      } else {
        await change(page, "stop", reason);
      }
      const code = page.locator(".markdown-code-block pre code");
      await code.waitFor();
      assert.equal(await code.textContent(), rawSource + "\n", reason);
      assert.equal(
        await page.locator(".iui-root button, .iui-root input").count(),
        0,
        reason,
      );
      assert.equal(
        await page.getByRole("button", { name: /^Count / }).count(),
        0,
        reason,
      );
      assert.equal(
        await oldButton.evaluate((element) => element.isConnected),
        false,
        reason,
      );
      // 对已卸载控件保留的引用不能复活已销毁实例。
      await oldButton.evaluate((element) => element.click());
      await oldButton.dispose();
      await copySource(page, rawSource);

      await change(page, "replace", fence + liveSource);
      await counter(page, 1).waitFor();
      assert.equal(
        await input.inputValue(),
        "discard this state",
        `${reason}：同 scope 恢复必须保留已提交值`,
      );
      await counter(page, 1).click();
      await counter(page, 2).waitFor();
      await change(page, "replace", fence + liveSource, {
        scopeId: `${scopeId}-new`,
      });
      await counter(page, 0).waitFor();
      assert.equal(
        await input.inputValue(),
        "seed",
        `${reason}：新 scope 恢复必须重置初值`,
      );
      await counter(page, 0).click();
      await counter(page, 1).waitFor();
    }
    assert.deepEqual(errors, []);
    markPassed();
  },
);
