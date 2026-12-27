import assert from "node:assert/strict";
import test from "node:test";
import {
  createTypographyPreferences,
  browserTypographyChannel,
  scopedTypographyKey,
} from "../.test-build/typography-preferences.js";

function fixture(t, initial = { text_size: "normal" }) {
  let value = initial;
  let notify;
  const writes = [];
  const store = createTypographyPreferences({
    read: () => value,
    write: (mode) => {
      writes.push(mode);
      value = { text_size: mode };
    },
    subscribe: (refresh) => {
      notify = refresh;
      return () => {
        notify = undefined;
      };
    },
  });
  t.after(store.destroy);
  return {
    store,
    writes,
    external: (next) => {
      value = next;
      notify?.();
    },
  };
}

test("字号键按 Relay 路径隔离，不扩展原主题语言数据", async (t) => {
  const server = "a".repeat(52);
  assert.equal(scopedTypographyKey("/wiki.html"), "spool.typography.v1");
  assert.equal(
    scopedTypographyKey(`/web/${server}/wiki.html`),
    `/web/${server}/spool.typography.v1`,
  );
  const surface = new EventTarget();
  const values = new Map([
    ["spool.ui-preferences.v1", '{"theme":"dark","language":"ja"}'],
  ]);
  Object.assign(surface, {
    location: { pathname: "/" },
    document: new EventTarget(),
    localStorage: {
      getItem: (key) => values.get(key) ?? null,
      setItem: (key, value) => values.set(key, value),
    },
  });
  const store = createTypographyPreferences(browserTypographyChannel(surface));
  t.after(store.destroy);
  await store.update("large");
  assert.equal(values.get("spool.typography.v1"), '{"text_size":"large"}');
  assert.equal(
    values.get("spool.ui-preferences.v1"),
    '{"theme":"dark","language":"ja"}',
  );
  values.set("spool.ui-preferences.v1", '{"theme":"light"}');
  store.refresh();
  assert.equal(store.getSnapshot().textSize, "large");
  await store.reset();
  assert.equal(values.get("spool.typography.v1"), '{"text_size":"normal"}');
});

test("读取损坏或未来模式只回退字号，非法写入保留值，重复选择不提交", async (t) => {
  const { store, writes, external } = fixture(t, { text_size: "future" });
  assert.equal(store.getSnapshot().textSize, "normal");
  await store.update("large");
  const stable = store.getSnapshot();
  await store.update("large");
  assert.equal(store.getSnapshot(), stable);
  assert.deepEqual(writes, ["large"]);
  await assert.rejects(store.update("huge"), /非法/);
  assert.equal(store.getSnapshot(), stable);
  external(undefined);
  assert.equal(store.getSnapshot().textSize, "normal");
});

test("相同显示值的重置先重读存储，不等待跨页事件送达", async (t) => {
  let value = { text_size: "normal" };
  const writes = [];
  const store = createTypographyPreferences({
    read: () => value,
    write: (mode) => { writes.push(mode); value = { text_size: mode }; },
    subscribe: () => () => {},
  });
  t.after(store.destroy);
  value = { text_size: "large" };
  assert.equal(store.getSnapshot().textSize, "normal");
  await store.reset();
  assert.deepEqual(writes, ["normal"]);
  assert.equal(value.text_size, "normal");
  assert.equal(store.getSnapshot().textSize, "normal");
});

test("同页立即通知，外部更新只读不回写，取消订阅和销毁停止通知", async (t) => {
  const { store, writes, external } = fixture(t);
  const modes = [];
  const stop = store.subscribe(() => modes.push(store.getSnapshot().textSize));
  const save = store.update("small");
  assert.equal(store.getSnapshot().textSize, "small");
  assert.equal(store.getSnapshot().status, "pending");
  await save;
  external({ text_size: "large" });
  assert.equal(store.getSnapshot().textSize, "large");
  assert.deepEqual(writes, ["small"]);
  stop();
  const count = modes.length;
  external({ text_size: "normal" });
  assert.equal(modes.length, count);
  store.destroy();
  await assert.rejects(store.update("small"), /关闭/);
});

test("快速选择串行提交，旧响应不覆盖新选择，最后失败恢复最后成功值", async (t) => {
  const waiting = [];
  const writes = [];
  const store = createTypographyPreferences({
    read: () => ({ text_size: "normal" }),
    write: (mode) =>
      new Promise((resolve, reject) => {
        writes.push(mode);
        waiting.push({ resolve, reject });
      }),
    subscribe: () => () => {},
  });
  t.after(store.destroy);
  const first = store.update("small");
  const second = store.update("large");
  await Promise.resolve();
  assert.deepEqual(writes, ["small"]);
  assert.equal(store.getSnapshot().textSize, "large");
  waiting[0].resolve();
  await first;
  await Promise.resolve();
  assert.deepEqual(writes, ["small", "large"]);
  assert.equal(store.getSnapshot().textSize, "large");
  waiting[1].reject(new Error("合成保存失败"));
  await assert.rejects(second, /合成保存失败/);
  assert.equal(store.getSnapshot().textSize, "small");
  assert.equal(store.getSnapshot().status, "failed");
});

test("存储禁用明确仅本页生效；可读取存储的保存失败不能假称成功", async (t) => {
  for (const unreadable of [false, true]) {
    const store = createTypographyPreferences({
      read: () => {
        if (unreadable) throw new Error("禁用");
        return { text_size: "small" };
      },
      write: () => {
        throw new Error("写入失败");
      },
      subscribe: () => () => {},
      allowPageOnly: true,
    });
    t.after(store.destroy);
    if (unreadable) {
      await store.update("large");
      assert.equal(store.getSnapshot().textSize, "large");
      assert.equal(store.getSnapshot().status, "page-only");
    } else {
      await assert.rejects(store.update("large"));
      assert.equal(store.getSnapshot().textSize, "small");
      assert.equal(store.getSnapshot().status, "failed");
    }
  }
});

test("仅本页字号在存储仍不可用的前台刷新后保留", async (t) => {
  const store = createTypographyPreferences({
    read: () => { throw new Error("禁用"); },
    write: () => { throw new Error("禁用"); },
    subscribe: () => () => {},
    allowPageOnly: true,
  });
  t.after(store.destroy);
  await store.update("large");
  for (let i = 0; i < 3; i++) store.refresh();
  assert.equal(store.getSnapshot().textSize, "large");
  assert.equal(store.getSnapshot().status, "page-only");
});

test("存储恢复后保存失败必须回退而不是沿用仅本页状态", async (t) => {
  let readable = false;
  const store = createTypographyPreferences({
    read: () => {
      if (!readable) throw new Error("暂不可读");
      return { text_size: "small" };
    },
    write: () => { throw new Error("写入失败"); },
    subscribe: () => () => {},
    allowPageOnly: true,
  });
  t.after(store.destroy);
  readable = true;
  store.refresh();
  assert.equal(store.getSnapshot().status, "saved");
  await assert.rejects(store.update("large"), /写入失败/);
  assert.equal(store.getSnapshot().textSize, "small");
  assert.equal(store.getSnapshot().status, "failed");
});

test("重复的待保存选择共享原操作并向所有调用者报告失败", async (t) => {
  let reject;
  const store = createTypographyPreferences({
    read: () => ({ text_size: "normal" }),
    write: () => new Promise((resolve, failed) => { reject = failed; }),
    subscribe: () => () => {},
  });
  t.after(store.destroy);
  const first = store.update("large");
  const second = store.update("large");
  assert.equal(first, second);
  const firstFailed = assert.rejects(first, /保存失败/);
  const secondFailed = assert.rejects(second, /保存失败/);
  await Promise.resolve();
  reject(new Error("保存失败"));
  await Promise.all([firstFailed, secondFailed]);
  assert.equal(store.getSnapshot().textSize, "normal");
});

test("Desktop 先订阅再读初值，序号去重，不允许只读窗口写入", async (t) => {
  let notify;
  let value = { text_size: "large", sequence: 4 };
  const store = createTypographyPreferences({
    read: () => {
      assert.equal(typeof notify, "function");
      return value;
    },
    subscribe: (refresh) => {
      notify = refresh;
      return () => {};
    },
  });
  t.after(store.destroy);
  assert.equal(store.getSnapshot().textSize, "large");
  assert.equal(store.getSnapshot().status, "read-only");
  for (const sequence of [3, 4, -1, NaN]) {
    value = { text_size: "small", sequence };
    notify();
  }
  assert.equal(store.getSnapshot().textSize, "large");
  value = { text_size: "small", sequence: 5 };
  notify();
  assert.equal(store.getSnapshot().textSize, "small");
  await assert.rejects(store.update("large"), /只能读取/);
});
