import assert from "node:assert/strict";
import test from "node:test";
import { createStreamFixture } from "./chat-stream-fixture.mjs";

for (const scenario of ["history", "ordinary", "tools", "final", "scroll"]) {
  test(`真实聊天分帧实时更新保留旧回合与可见画面：${scenario}`, { timeout: 60_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN" }, async context => {
    const { url } = await createStreamFixture(context, { history: scenario === "history" });
    const { chromium } = await import("playwright");
    const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
    context.after(() => browser.close());
    const page = await browser.newPage({ locale: "en-US", viewport: { width: 1200, height: 850 } });
    const errors = [], navigations = [];
    page.on("pageerror", error => errors.push(error.message));
    page.on("request", request => { if (request.resourceType() === "document" && request.frame() === page.mainFrame()) navigations.push(request.url()); });
    await page.goto(url);
    await page.waitForSelector('.turn');
    const result = await page.evaluate(scenario => window.spoolStreamProbe.run({ scenario }), scenario);
    context.diagnostic(JSON.stringify(result));
    assert.deepEqual(errors, []);
    assert.equal(navigations.length, 1, "实时事件不能重新加载 document");
    assert.deepEqual(result.lifecycle, []);
    assert.deepEqual(result.animations, [], "已显示回合不能重复淡入");
    assert.deepEqual(result.removed, [], "未替换身份的回合不能重挂载");
    if (scenario === "scroll") assert.equal(result.after, result.before, "上滚后追加正文不能重新跟随底部");
    else {
      assert.equal(result.transparent, 0, "旧回合不能出现透明帧");
      assert.equal(result.oldTurns, result.currentTurns);
    }
  });
}
