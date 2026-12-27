import assert from "node:assert/strict";
import test from "node:test";
import {
  TypographyRevision,
  captureTypographyAnchor,
  restoreTypographyAnchor,
  protectTypographyScroll,
  preservingTypographyScroll,
  cancelTypographyScroll,
  updateTypographyLayout,
  subscribeTypographyMeasurements,
  subscribePresentationLayoutChanges,
  updatePresentationLayout,
  typographyRevision,
} from "../.test-build/typography-layout.js";

function scrollFixture() {
  const scroller = new EventTarget();
  const items = [
    {
      dataset: { anchorId: "first" },
      getBoundingClientRect: () => ({ top: -60, bottom: 0 }),
    },
    {
      dataset: { anchorId: "reading" },
      getBoundingClientRect: () => ({ top: 20, bottom: 240 }),
    },
  ];
  Object.assign(scroller, {
    scrollTop: 80,
    scrollHeight: 1000,
    clientHeight: 200,
    isConnected: true,
    querySelectorAll: () => items,
    getBoundingClientRect: () => ({ top: 10, bottom: 210 }),
  });
  return { scroller, items };
}

test("临时版本仅随度量变化，异步结果同时核对版本、内容和宽度", () => {
  const revision = new TypographyRevision();
  assert.equal(revision.update("normal/system/400/1.5/0/640"), true);
  const measured = revision.capture("未提交草稿", 640);
  assert.equal(revision.accepts(measured, "未提交草稿", 640), true);
  assert.equal(revision.update("normal/system/400/1.5/0/640"), false);
  assert.equal(revision.revision, 1);
  assert.equal(revision.accepts(measured, "新内容", 640), false);
  assert.equal(revision.accepts(measured, "未提交草稿", 320), false);
  revision.update("large/system/400/1.5/0/640");
  assert.equal(revision.accepts(measured, "未提交草稿", 640), false);
});

test("阅读位置按稳定 ID 和可见偏移恢复，贴底继续跟随最新", () => {
  const { scroller, items } = scrollFixture();
  const anchor = captureTypographyAnchor(scroller);
  assert.deepEqual(anchor, { id: "reading", offset: 10 });
  items[1].getBoundingClientRect = () => ({ top: 90, bottom: 400 });
  restoreTypographyAnchor(scroller, anchor, false);
  assert.equal(scroller.scrollTop, 150);
  restoreTypographyAnchor(scroller, anchor, true);
  assert.equal(scroller.scrollTop, 1000);
});

test("布局先保存后应用、合并快速切换、先重测后恢复，用户操作取消旧校正", (t) => {
  const previousRequest = globalThis.requestAnimationFrame;
  const previousCancel = globalThis.cancelAnimationFrame;
  const frames = new Map();
  let next = 0;
  globalThis.requestAnimationFrame = (callback) => {
    frames.set(++next, callback);
    return next;
  };
  globalThis.cancelAnimationFrame = (id) => frames.delete(id);
  t.after(() => {
    globalThis.requestAnimationFrame = previousRequest;
    globalThis.cancelAnimationFrame = previousCancel;
  });
  const tick = () => {
    const callbacks = [...frames.values()];
    frames.clear();
    callbacks.forEach((callback) => callback());
  };
  const { scroller, items } = scrollFixture();
  let following = false;
  const stop = protectTypographyScroll(scroller, () => following);
  t.after(stop);
  const stopMeasure = subscribeTypographyMeasurements(() => {
    items[1].getBoundingClientRect = () => ({ top: 120, bottom: 400 });
  });
  t.after(stopMeasure);
  assert.equal(preservingTypographyScroll(scroller), false);
  updateTypographyLayout("first", () => {
    assert.equal(preservingTypographyScroll(scroller), true);
    items[1].getBoundingClientRect = () => ({ top: 80, bottom: 300 });
  });
  updateTypographyLayout("second");
  tick();
  tick();
  assert.equal(
    scroller.scrollTop,
    180,
    "恢复第一轮更新前的锚点，不采用中间状态",
  );
  assert.equal(preservingTypographyScroll(scroller), false);
  const version = typographyRevision();
  updateTypographyLayout("second", () => {});
  assert.equal(typographyRevision(), version, "同一度量下的绘制变化不失效测量");
  updateTypographyLayout("third");
  scroller.dispatchEvent(new Event("wheel"));
  assert.equal(preservingTypographyScroll(scroller), false, "用户操作立即恢复跟随状态更新");
  scroller.scrollTop = 300;
  tick();
  tick();
  assert.equal(scroller.scrollTop, 300);
  updateTypographyLayout("navigation");
  tick();
  cancelTypographyScroll(scroller);
  scroller.scrollTop = 400;
  tick();
  assert.equal(
    scroller.scrollTop,
    400,
    "容器外的主动导航取消两个布局帧之间的旧校正",
  );
  updateTypographyLayout("following-changed");
  tick();
  following = true;
  scroller.scrollTop = 800;
  tick();
  assert.equal(
    scroller.scrollTop,
    800,
    "恢复前重新核对跟随状态，不覆盖滚到最新",
  );
  following = false;
  updateTypographyLayout("retired");
  stop();
  tick();
  tick();
  assert.equal(
    scroller.scrollTop,
    800,
    "取消订阅后已捕获的校正不能再改变滚动位置",
  );
});

test("阅读锚点只响应所属窗口的布局批次", t => {
  const surface = new EventTarget(), other = new EventTarget();
  const { scroller, items } = scrollFixture();
  scroller.ownerDocument = { defaultView: surface };
  t.after(protectTypographyScroll(scroller, () => false));
  t.after(subscribeTypographyMeasurements(() => {
    items[1].getBoundingClientRect = () => ({ top: 120, bottom: 400 });
  }, surface));
  updateTypographyLayout("other-window", () => {}, other);
  assert.equal(scroller.scrollTop, 80);
  updateTypographyLayout("own-window", () => {}, surface);
  assert.equal(scroller.scrollTop, 180);
});
test("源码 Shadow DOM 锚点共用所属窗口批次与用户取消，不回退宿主条目", t => {
  const { scroller } = scrollFixture();
  const surface = new EventTarget();
  scroller.ownerDocument = { defaultView: surface };
  let captures = 0, restores = 0;
  const anchors = {
    capture() { captures++; return { id: "line-20", offset: 3 }; },
    restore(anchor, following) { assert.deepEqual(anchor, { id: "line-20", offset: 3 }); assert.equal(following, false); restores++; },
  };
  t.after(protectTypographyScroll(scroller, () => false, () => true, anchors));
  updateTypographyLayout("shadow-lines", () => {}, surface);
  assert.equal(captures, 1); assert.equal(restores, 1);
  updateTypographyLayout("shadow-navigation", () => cancelTypographyScroll(scroller), surface);
  assert.equal(captures, 2); assert.equal(restores, 1);
});

test("布局变化在应用前通知所属窗口，合并批次仍逐次通知，纯绘制和解绑不通知", (t) => {
  const frames = new Map();
  let next = 0;
  const surface = {
    requestAnimationFrame(callback) {
      frames.set(++next, callback);
      return next;
    },
    cancelAnimationFrame(id) {
      frames.delete(id);
    },
  };
  const other = {};
  const changes = [];
  let value = "initial";
  const stop = subscribePresentationLayoutChanges(
    () => changes.push(value),
    surface,
  );
  t.after(stop);
  updatePresentationLayout("other", "other", () => {}, other);
  assert.deepEqual(changes, [], "其他窗口不影响本地分页");
  const apply = (typography, layout, nextValue) =>
    updatePresentationLayout(
      typography,
      layout,
      () => {
        value = nextValue;
      },
      surface,
    );
  apply("normal", "normal", "normal");
  apply("small", "normal", "small");
  apply("small", "compact", "compact");
  assert.deepEqual(
    changes,
    ["initial", "normal", "small"],
    "每次重排在应用前暂停业务观察器",
  );
  apply("small", "compact", "paint");
  while (frames.size) {
    const current = [...frames.values()];
    frames.clear();
    current.forEach((callback) => callback());
  }
  assert.equal(changes.length, 3, "重测、恢复和纯绘制不重复发布变化");
  stop();
  updatePresentationLayout("large", "compact", () => {}, surface);
  assert.equal(changes.length, 3, "关闭面板后不再通知");
});

test("长回复保留可见段落而不只是整条回复的顶部", () => {
  const { scroller, items } = scrollFixture();
  const turn = items[1];
  turn.getBoundingClientRect = () => ({ top: -200, bottom: 500 });
  const paragraphs = [
    { getBoundingClientRect: () => ({ top: -200, bottom: -10 }) },
    { getBoundingClientRect: () => ({ top: 20, bottom: 180 }) },
  ];
  for (const paragraph of paragraphs)
    paragraph.closest = (selector) =>
      selector === "[data-anchor-id]" ? turn : null;
  turn.querySelectorAll = () => paragraphs;
  const anchor = captureTypographyAnchor(scroller);
  assert.deepEqual(anchor, { id: "reading", offset: 10, block: 1 });
  paragraphs[1].getBoundingClientRect = () => ({ top: 110, bottom: 280 });
  restoreTypographyAnchor(scroller, anchor, false);
  assert.equal(scroller.scrollTop, 170);
});
