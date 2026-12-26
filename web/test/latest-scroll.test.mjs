import assert from "node:assert/strict";
import test from "node:test";
import { createLatestScroll } from "../src/latest-scroll.ts";

function fixture(t) {
  const scroller = new EventTarget();
  const calls = [];
  Object.assign(scroller, {
    scrollHeight: 2000,
    clientHeight: 200,
    scrollTop: 0,
    scrollTo(options) {
      calls.push(options);
      if (options.behavior === "instant")
        this.scrollTop = Math.min(
          options.top,
          this.scrollHeight - this.clientHeight,
        );
    },
  });
  let reduceMotion = false;
  const listeners = new Set();
  const appearance = {
    getSnapshot: () => ({ reduceMotion }),
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
  };
  let completed = 0;
  const controller = createLatestScroll(
    scroller,
    appearance,
    () => completed++,
  );
  t.after(() => controller.dispose());
  return {
    scroller,
    calls,
    controller,
    completed: () => completed,
    listenerCount: () => listeners.size,
    reduce() {
      reduceMotion = true;
      for (const listener of listeners) listener();
    },
  };
}

test("进行中的自有 Latest 在减少动效时立即完成原来的贴底目标", (t) => {
  const f = fixture(t);
  f.controller.latest();
  assert.deepEqual(f.calls, [{ top: 2000, behavior: "smooth" }]);
  f.scroller.scrollTop = 300;
  f.reduce();
  assert.deepEqual(f.calls.at(-1), { top: 2000, behavior: "instant" });
  assert.equal(f.scroller.scrollTop, 1800);
  assert.equal(f.completed(), 1);
  f.reduce();
  assert.equal(f.calls.length, 2, "已经完成的滚动不再响应绘制更新");
});

test("开始前已减少动效时不创建 smooth 动画", (t) => {
  const f = fixture(t);
  f.reduce();
  f.controller.latest();
  assert.deepEqual(f.calls, [{ top: 2000, behavior: "instant" }]);
  assert.equal(f.completed(), 1);
});

for (const event of ["wheel", "touchmove", "pointerdown", "keydown"])
  test(`用户 ${event} 中断后切换动效不会覆盖阅读位置`, (t) => {
    const f = fixture(t);
    f.controller.latest();
    f.scroller.scrollTop = 320;
    f.scroller.dispatchEvent(new Event(event));
    assert.deepEqual(f.calls.at(-1), { top: 320, behavior: "instant" });
    f.scroller.scrollTop = 200;
    f.reduce();
    assert.equal(f.calls.length, 2);
    assert.equal(f.scroller.scrollTop, 200);
    assert.equal(f.completed(), 0);
  });

test("滚动正常结束后切换动效不拉回后来设置的阅读位置", (t) => {
  const f = fixture(t);
  f.controller.latest();
  f.scroller.dispatchEvent(new Event("scrollend"));
  f.scroller.scrollTop = 500;
  f.reduce();
  assert.equal(f.calls.length, 1);
  assert.equal(f.completed(), 0);
});

test("只有当前容器的 scrollend 能结束其自有滚动", (t) => {
  const f = fixture(t);
  f.controller.latest();
  const nested = new Event("scrollend");
  Object.defineProperty(nested, "target", { value: new EventTarget() });
  f.scroller.dispatchEvent(nested);
  f.reduce();
  assert.equal(f.scroller.scrollTop, 1800);
});

test("销毁取消自有动画及订阅，不影响后续滚动或重复清理", (t) => {
  const f = fixture(t);
  f.controller.latest();
  f.scroller.scrollTop = 300;
  f.controller.dispose();
  assert.deepEqual(f.calls.at(-1), { top: 300, behavior: "instant" });
  assert.equal(f.listenerCount(), 0);
  f.reduce();
  f.scroller.dispatchEvent(new Event("wheel"));
  f.controller.latest();
  f.controller.dispose();
  assert.equal(f.calls.length, 2);
  assert.equal(f.completed(), 0);
});
