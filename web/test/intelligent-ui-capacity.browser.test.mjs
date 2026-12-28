import assert from "node:assert/strict";
import test from "node:test";
import { mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";

const chrome = process.env.CHROME_BIN;
const stress = process.env.IUI_CAPACITY_STRESS === "1";
const dragMs = stress ? 30000 : 4000;
const scrollMs = stress ? 15000 : 0;
const rounds = stress ? 3 : 2;
const reportPath = fileURLToPath(
  new URL(
    "../../build/artifacts/intelligent-ui-phase1b/report.json",
    import.meta.url,
  ),
);

async function fixture(t) {
  const temp = requireRunTemp();
  const server = await createTestViteServer(t, {
    configFile: false,
    root: fileURLToPath(new URL("..", import.meta.url)),
    plugins: [
      {
        name: "intelligent-ui-capacity-page",
        configureServer(server) {
          server.middlewares.use((req, res, next) => {
            if (req.url !== "/iui-capacity") return next();
            res.setHeader("Content-Type", "text/html");
            res.end(
              '<!doctype html><html><head><meta name="viewport" content="width=device-width, initial-scale=1"></head><body><div id="root"></div><script type="module" src="/test/intelligent-ui-capacity-fixture.tsx"></script></body></html>',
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
  const profile = await mkdtemp(join(temp, "iui-capacity-profile-"));
  let context;
  t.after(async () => {
    try {
      await context?.close();
    } finally {
      await rm(profile, { recursive: true, force: true });
    }
  });
  context = await chromium.launchPersistentContext(profile, {
    executablePath: chrome,
    headless: true,
    viewport: { width: 1100, height: 720 },
  });
  const page = context.pages()[0];
  page.setDefaultTimeout(10000);
  const errors = [];
  let navigations = 0;
  const workerURLs = [];
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("worker", (worker) => workerURLs.push(worker.url()));
  page.on("framenavigated", (frame) => {
    if (frame === page.mainFrame()) navigations++;
  });
  await page.goto(server.resolvedUrls.local[0] + "iui-capacity");
  await page.waitForFunction(() => Boolean(window.iuiCapacity));
  return { page, context, errors, workerURLs, navigations: () => navigations };
}

const panel = (page, index) => page.locator(`article[data-index="${index}"]`);
const metrics = (page) => page.evaluate(() => window.iuiCapacity.metrics());
const start = (page, mode) =>
  page.evaluate((mode) => window.iuiCapacity.start(mode), mode);

async function idle(page) {
  await page.waitForFunction(() => {
    const m = window.iuiCapacity.metrics();
    return (
      m.inFlight === 0 && m.pendingEvents === 0 && m.unacknowledgedEvents === 0
    );
  });
  // 跨过两个绘制帧，让真实观察器、React effects 和空位通知完成。
  await page.evaluate(
    () =>
      new Promise((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(resolve)),
      ),
  );
  await page.waitForFunction(() => {
    const m = window.iuiCapacity.metrics();
    return (
      m.inFlight === 0 && m.pendingEvents === 0 && m.unacknowledgedEvents === 0
    );
  });
}

async function scrollTo(page, selector) {
  const position = await page.locator(selector).evaluate((element) => {
    window.scrollTo(
      0,
      window.scrollY +
        element.getBoundingClientRect().top -
        12 +
        (element.hasAttribute("data-tail") ? 900 : 0),
    );
    return { top: element.getBoundingClientRect().top, scroll: window.scrollY };
  });
  await page.evaluate(
    () =>
      new Promise((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(resolve)),
      ),
  );
  return position;
}

async function stablePosition(page, selector) {
  const before = await page.locator(selector).evaluate((element) => ({
    top: element.getBoundingClientRect().top,
    scroll: window.scrollY,
    height: document.documentElement.scrollHeight,
  }));
  await idle(page);
  const after = await page.locator(selector).evaluate((element) => ({
    top: element.getBoundingClientRect().top,
    scroll: window.scrollY,
    height: document.documentElement.scrollHeight,
  }));
  const drift = Math.max(
    Math.abs(before.top - after.top),
    Math.abs(before.scroll - after.scroll),
  );
  assert.ok(
    drift <= 1,
    `稳定后不能自行跳动：${JSON.stringify({ before, after })}`,
  );
  return drift;
}

function assertHealthy(m) {
  assert.equal(
    m.nativeIntersectionObserver,
    true,
    "不能替换真实 IntersectionObserver",
  );
  assert.equal(m.workers, 1, "每个场景共用一个真实 Worker，不能靠重启隐藏问题");
  assert.equal(m.terminatedWorkers, 0);
  assert.ok(m.maxSubscriptions <= 12, `活跃订阅峰值 ${m.maxSubscriptions}`);
  assert.ok(
    m.maxWorkerInstances <= 12,
    `Worker 实例峰值 ${m.maxWorkerInstances}`,
  );
  assert.ok(m.maxInFlight <= 1, `串行 Worker 派发峰值 ${m.maxInFlight}`);
  assert.deepEqual(m.errors, []);
}

function summary(m) {
  const latency = [...m.eventLatencyMs].sort((a, b) => a - b);
  const percentile = (p) =>
    latency.length
      ? Math.round(
          latency[
            Math.min(latency.length - 1, Math.ceil(latency.length * p) - 1)
          ] * 100,
        ) / 100
      : null;
  const { eventLatencyMs, ...rest } = m;
  return {
    ...rest,
    eventLatencyMs: {
      count: latency.length,
      p50: percentile(0.5),
      p95: percentile(0.95),
      max: percentile(1),
    },
  };
}

async function longDocument(page) {
  const began = performance.now();
  await start(page, "long");
  await panel(page, 0)
    .getByRole("button", { name: "Panel 0: 0", exact: true })
    .waitFor();
  const expected = Array(18).fill(0);
  let visits = 0;
  let maxPositionDrift = 0;
  let maxRemountScrollDrift = 0;
  let maxRemountHeightDelta = 0;
  let maxPlaceholderHeightDelta = 0;
  const heights = new Map();
  const deadline = began + scrollMs;
  let round = 0;
  do {
    const order = [...Array(18).keys()];
    for (const index of [...order, ...order.reverse()]) {
      const selector = `article[data-index="${index}"]`;
      const hadHeight = heights.get(index);
      const remountPosition = await scrollTo(page, selector);
      const article = panel(page, index);
      const button = article.getByRole("button", {
        name: `Panel ${index}: ${expected[index]}`,
        exact: true,
      });
      await button.waitFor();
      assert.ok(
        (await article
          .locator(".iui-block-panel")
          .evaluate((element) => element.offsetHeight)) > 1000,
        "必须使用真实长面板，而不是仅放空白占位",
      );
      if (round === 0 && expected[index] === 0) {
        await button.click();
        expected[index]++;
        await article
          .getByRole("button", {
            name: `Panel ${index}: ${expected[index]}`,
            exact: true,
          })
          .waitFor();
      }
      await idle(page);
      const height = await article
        .locator(".iui-block-panel")
        .evaluate((element) => element.offsetHeight);
      if (hadHeight !== undefined) {
        const after = await article.evaluate((element) => ({
          top: element.getBoundingClientRect().top,
          scroll: window.scrollY,
        }));
        const drift = Math.max(
          Math.abs(after.top - remountPosition.top),
          Math.abs(after.scroll - remountPosition.scroll),
        );
        maxRemountScrollDrift = Math.max(maxRemountScrollDrift, drift);
        maxRemountHeightDelta = Math.max(
          maxRemountHeightDelta,
          Math.abs(height - hadHeight),
        );
        assert.ok(
          drift <= 1,
          `块 ${index} 重新挂载不能造成页面跳动：${JSON.stringify({ before: remountPosition, after })}`,
        );
        assert.ok(
          Math.abs(height - hadHeight) <= 1,
          `块 ${index} 恢复后的高度必须保持`,
        );
      }
      heights.set(index, height);
      maxPositionDrift = Math.max(
        maxPositionDrift,
        await stablePosition(page, selector),
      );
      // 最近离屏块必须已经卸载，且保留原长面板高度，防止滚动锚点跳跃。
      for (const [previous, originalHeight] of heights) {
        if (previous === index) continue;
        const state = await panel(page, previous).evaluate((element) => {
          const panel = element.querySelector(".iui-block-panel");
          const rect = panel.getBoundingClientRect();
          return {
            outside: rect.bottom < 0 || rect.top > innerHeight,
            mounted: Boolean(element.querySelector(".iui-root")),
            height: panel.offsetHeight,
          };
        });
        if (state.outside) {
          assert.equal(state.mounted, false, `离屏块 ${previous} 必须回收`);
          const delta = Math.abs(state.height - originalHeight);
          maxPlaceholderHeightDelta = Math.max(
            maxPlaceholderHeightDelta,
            delta,
          );
          assert.ok(
            delta <= 1,
            `块 ${previous} 占位高度 ${state.height} 应等于 ${originalHeight}`,
          );
        }
      }
      visits++;
    }
    round++;
  } while (round < rounds || performance.now() < deadline);
  await scrollTo(page, "[data-tail]");
  await page.waitForFunction(
    () => window.iuiCapacity.metrics().subscriptions === 0,
  );
  await idle(page);
  const m = await metrics(page);
  assertHealthy(m);
  assert.equal(m.workerInstances, 0);
  assert.ok(Object.keys(m.mounts).length >= 18, "第13至18块必须都真实挂载过");
  assert.ok(
    Object.values(m.mounts).every((count) => count >= rounds),
    "每块必须反复卸载/挂载并恢复提交值",
  );
  assert.ok(Object.values(m.unmounts).every((count) => count >= rounds));
  assert.equal(await page.getByRole("alert").count(), 0);
  assert.equal(
    await page.getByText(/limit exceeded|runtime unavailable/i).count(),
    0,
  );
  return {
    durationMs: Math.round(performance.now() - began),
    rounds: round,
    visits,
    blocks: 18,
    committedValues: expected,
    maxPositionDrift,
    maxRemountScrollDrift,
    maxRemountHeightDelta,
    maxPlaceholderHeightDelta,
    ...summary(m),
  };
}

async function overlapping(page) {
  const began = performance.now();
  await start(page, "overlap");
  await page.waitForFunction(
    () => document.querySelectorAll(".iui-root").length === 12,
  );
  await idle(page);
  const visible = await page.locator("article").evaluateAll(
    (elements) =>
      elements.filter((element) => {
        const rect = element
          .querySelector(".iui-block-panel")
          .getBoundingClientRect();
        return (
          rect.top < innerHeight &&
          rect.bottom > 0 &&
          rect.left < innerWidth &&
          rect.right > 0
        );
      }).length,
  );
  assert.equal(visible, 16, "16块必须真正同时进入观察器视口");
  let m = await metrics(page);
  assert.equal(m.subscriptions, 12);
  assert.equal(m.waiting, 4);
  const released = [];
  const resumed = [];
  for (let i = 0; i < 4; i++) {
    const index = await page
      .locator("article")
      .evaluateAll((elements) =>
        Number(
          elements.find((element) => element.querySelector(".iui-root"))
            ?.dataset.index,
        ),
      );
    released.push(index);
    const waitingIndices = await page
      .locator("article")
      .evaluateAll((elements) =>
        elements
          .filter(
            (element) =>
              !element.querySelector(".iui-root") &&
              element.getBoundingClientRect().top >= 0,
          )
          .map((element) => Number(element.dataset.index)),
      );
    await page.evaluate((index) => window.iuiCapacity.release(index), index);
    await page.waitForFunction(
      (before) =>
        window.iuiCapacity.metrics().waiting === before - 1 &&
        document.querySelectorAll(".iui-root").length === 12,
      m.waiting,
    );
    await idle(page);
    const restored = [];
    for (const candidate of waitingIndices) {
      if (await panel(page, candidate).locator(".iui-root").count())
        restored.push(candidate);
    }
    assert.equal(restored.length, 1, "每个真实离屏空位必须自动唤醒一个等待块");
    resumed.push(...restored);
    m = await metrics(page);
  }
  assertHealthy(m);
  assert.equal(m.waiting, 0);
  assert.equal(m.maxSubscriptions, 12);
  assert.equal(m.maxWorkerInstances, 12);
  assert.equal(Object.keys(m.mounts).length, 16);
  for (const index of released)
    assert.equal(await panel(page, index).locator(".iui-root").count(), 0);
  assert.equal(await page.getByRole("alert").count(), 0);
  return {
    durationMs: Math.round(performance.now() - began),
    simultaneouslyVisible: visible,
    released,
    resumed,
    ...summary(m),
  };
}

async function dragging(page) {
  const began = performance.now();
  await start(page, "drag");
  const slider = page.getByRole("slider", { name: "Load", exact: true });
  await slider.waitFor();
  await page.getByText("Linked: 10", { exact: true }).waitFor();
  await idle(page);
  const box = await slider.boundingBox();
  await slider.focus();
  await page.keyboard.press("Home");
  await page.keyboard.press("ArrowRight");
  await page.getByText("Linked: 1", { exact: true }).waitFor();
  await page.mouse.move(
    box.x + 8 + (box.width - 16) / 100,
    box.y + box.height / 2,
  );
  await page.mouse.down();
  const dragBegan = performance.now();
  let moves = 0;
  do {
    // 原生鼠标持续按住往返；不直接赋值、不派发合成 input/change。
    const fraction =
      moves % 120 < 60 ? (moves % 60) / 60 : 1 - (moves % 60) / 60;
    await page.mouse.move(
      box.x + 8 + (box.width - 16) * fraction,
      box.y + box.height / 2,
    );
    moves++;
  } while (performance.now() - dragBegan < dragMs);
  await page.mouse.move(
    box.x + 8 + (box.width - 16) * 0.73,
    box.y + box.height / 2,
  );
  await page.mouse.up();
  const actualDragMs = Math.round(performance.now() - dragBegan);
  await idle(page);
  const mouseFinal = Number(await slider.inputValue());
  await page.getByText(`Linked: ${mouseFinal}`, { exact: true }).waitFor();
  assert.ok(mouseFinal >= 70 && mouseFinal <= 76);
  await slider.focus();
  await page.keyboard.press("End");
  await page.keyboard.press("ArrowLeft");
  await page.keyboard.press("ArrowLeft");
  await page.keyboard.press("ArrowLeft");
  const finalValue = 97;
  await page.getByText(`Committed: ${finalValue}`, { exact: true }).waitFor();
  await page.getByText(`Linked: ${finalValue}`, { exact: true }).waitFor();
  assert.equal(await slider.inputValue(), String(finalValue));
  await idle(page);
  const beforeUnmount = await metrics(page);
  assert.ok(
    beforeUnmount.trustedInputs >= 50,
    `真实连续输入只有 ${beforeUnmount.trustedInputs} 次`,
  );
  assert.equal(beforeUnmount.untrustedInputs, 0);
  assert.ok(beforeUnmount.trustedKeys >= 6);
  assert.ok(
    beforeUnmount.linkedRenders >= 20,
    "必须通过异步 Worker 回包持续联动另一个真实块",
  );
  assert.ok(
    beforeUnmount.maxUnacknowledgedEvents <= 1,
    `单 Slider 未确认事件峰值 ${beforeUnmount.maxUnacknowledgedEvents}`,
  );
  assert.ok(
    beforeUnmount.maxPendingEvents <= 2,
    `单 Slider 未结束事件峰值 ${beforeUnmount.maxPendingEvents}：仅允许一个已确认但尚未 done 的请求和一个后续事件`,
  );
  assert.ok(beforeUnmount.requests.event <= beforeUnmount.trustedInputs + 1);
  for (let round = 0; round < 3; round++) {
    await scrollTo(page, "[data-tail]");
    await page.waitForFunction(
      () => window.iuiCapacity.metrics().subscriptions === 0,
    );
    await idle(page);
    assert.equal((await metrics(page)).workerInstances, 0);
    await page.evaluate(() => window.scrollTo(0, 0));
    await page.getByText(`Committed: ${finalValue}`, { exact: true }).waitFor();
    await page.getByText(`Linked: ${finalValue}`, { exact: true }).waitFor();
    assert.equal(await slider.inputValue(), String(finalValue));
  }
  await idle(page);
  const m = await metrics(page);
  assertHealthy(m);
  assert.equal(await page.getByRole("alert").count(), 0);
  return {
    durationMs: Math.round(performance.now() - began),
    requestedDragMs: dragMs,
    actualDragMs,
    mouseMoves: moves,
    mouseFinal,
    finalValue,
    restoreRounds: 3,
    ...summary(m),
  };
}

async function lowBudget(page) {
  const began = performance.now();
  await start(page, "budget");
  const scope = (label) => page.locator(`[data-scope="${label}"]`);
  const button = (label, count) =>
    scope(label).getByRole("button", {
      name: `${label}: ${count}`,
      exact: true,
    });
  const visit = async (label, count) => {
    await scrollTo(page, `[data-scope="${label}"]`);
    await button(label, count).waitFor();
    await idle(page);
    await button("P", 9).waitFor();
    await scope(label).getByText(`Scope ${label}`, { exact: true }).waitFor();
    await scope("P").getByText("Scope P", { exact: true }).waitFor();
  };
  await button("P", 0).waitFor();
  for (let i = 0; i < 9; i++) {
    await button("P", i).click();
    await button("P", i + 1).waitFor();
  }
  await visit("A", 0);
  await button("A", 0).click();
  await button("A", 1).waitFor();
  await visit("B", 0);
  for (let i = 0; i < 2; i++) {
    await button("B", i).click();
    await button("B", i + 1).waitFor();
  }
  // A 的重新订阅触摸 LRU，随后 C 占用第四份快照时必须淘汰 B，而非 A 或活跃 P。
  await visit("A", 1);
  assert.equal(
    await scope("A")
      .getByText("Interactive state was reset due to memory budget", {
        exact: true,
      })
      .count(),
    0,
  );
  await visit("C", 0);
  for (let i = 0; i < 3; i++) {
    await button("C", i).click();
    await button("C", i + 1).waitFor();
  }
  await idle(page);
  await visit("A", 1);
  await visit("B", 0);
  await scope("B")
    .getByRole("status")
    .filter({ hasText: "Interactive state was reset due to memory budget" })
    .waitFor();
  assert.equal(
    await scope("P")
      .getByText("Interactive state was reset due to memory budget", {
        exact: true,
      })
      .count(),
    0,
  );
  await button("B", 0).click();
  await button("B", 1).waitFor();
  await page.waitForFunction(
    () =>
      !document
        .querySelector('[data-scope="B"]')
        .textContent.includes(
          "Interactive state was reset due to memory budget",
        ),
  );
  await button("P", 9).waitFor();
  await idle(page);
  const m = await metrics(page);
  assertHealthy(m);
  assert.ok(m.requests.disposeScope >= 1, "LRU 必须实际释放 Worker scope");
  assert.equal(await page.getByRole("alert").count(), 0);
  return {
    durationMs: Math.round(performance.now() - began),
    snapshotBudgetBytes: 3600,
    statePayloadCharsPerScope: 514,
    includesDeclaredDefaults: true,
    lruVictim: "B",
    protectedActiveScope: "P",
    sameKeysIsolated: true,
    noticeClearedAfterCommit: true,
    ...summary(m),
  };
}

test(
  "真实QuickJS容量管理：18长块往返、16可见块等待恢复、持续原生拖动与低预算LRU隔离",
  { skip: !chrome, timeout: stress ? 240000 : 120000 },
  async (t) => {
    const began = performance.now();
    const report = {
      mode: stress ? "stress" : "default",
      configured: {
        longBlocks: 18,
        scrollRounds: rounds,
        minimumScrollMs: scrollMs,
        dragMs,
      },
      environment: {
        engine: "Chromium",
        headless: true,
        viewport: { width: 1100, height: 720 },
      },
      boundaries: [
        "真实React UIBlock、生产CSS、QuickJS module Worker与原生IntersectionObserver",
        "测试夹具文档布局，不包含完整聊天/Wiki路由、原生WebView、Android真机或PWA离线切换",
        "未确认事件从公开sendEvent接收计至带ackSeq的render/ack/error；未结束事件计至Worker done，不读取私有队列",
        "延迟为浏览器公开事件发送至Worker done，不等于生产基准或内存峰值",
      ],
      scenarios: {},
      status: "running",
    };
    let f;
    try {
      f = await fixture(t);
      report.environment.version =
        f.context.browser()?.version() ?? "persistent-context";
      for (const [name, run] of [
        ["longDocument", longDocument],
        ["overlapping", overlapping],
        ["dragging", dragging],
        ["lowBudget", lowBudget],
      ]) {
        report.scenarios[name] = await run(f.page);
        assert.deepEqual(f.errors, []);
      }
      assert.equal(f.navigations(), 1, "Vite优化依赖不能在测试途中触发reload");
      assert.equal(f.workerURLs.length, 4, "四个场景都必须创建真实Worker");
      report.status = "passed";
    } catch (error) {
      report.status = "failed";
      report.failure = {
        message: String(error?.stack ?? error),
        pageErrors: f?.errors ?? [],
        visibleText: await f?.page
          .locator("body")
          .innerText()
          .catch(() => "Page closed"),
        metrics: await f?.page
          .evaluate(() => window.iuiCapacity?.metrics())
          .catch(() => null),
      };
      throw error;
    } finally {
      report.durationMs = Math.round(performance.now() - began);
      if (f) {
        await f.page.evaluate(() => window.iuiCapacity.reset()).catch(() => {});
        report.pageErrors = f.errors;
        report.navigations = f.navigations();
        report.workerCount = f.workerURLs.length;
      }
      await mkdir(join(reportPath, ".."), { recursive: true });
      await writeFile(reportPath, JSON.stringify(report, null, 2) + "\n");
      console.info(
        "容量验收摘要",
        JSON.stringify({
          status: report.status,
          mode: report.mode,
          durationMs: report.durationMs,
          configured: report.configured,
          scenarios: Object.fromEntries(
            Object.entries(report.scenarios).map(([name, value]) => [
              name,
              {
                durationMs: value.durationMs,
                maxSubscriptions: value.maxSubscriptions,
                maxWorkerInstances: value.maxWorkerInstances,
                maxPendingEvents: value.maxPendingEvents,
                maxUnacknowledgedEvents: value.maxUnacknowledgedEvents,
                requests: value.requests,
                eventLatencyMs: value.eventLatencyMs,
              },
            ]),
          ),
          failure: report.failure && {
            message: report.failure.message,
            metrics: report.failure.metrics
              ? summary(report.failure.metrics)
              : null,
          },
          reportPath,
        }),
      );
    }
  },
);
