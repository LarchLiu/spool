import assert from "node:assert/strict";
import test from "node:test";
import { randomUUID, webcrypto } from "node:crypto";
import { createThemeLibraryForSurface } from "../src/theme-library-runtime.ts";
import {
  createThemeLibrary,
  browserThemeLibraryChannel,
  scopedThemeLibraryKey,
  appearanceWithThemeLibrary,
} from "../src/theme-library.ts";
import {
  browserAppearanceChannel,
  createAppearancePreferences,
  createAppearanceDraft,
  defaultAppearance,
  scopedAppearanceKey,
  validateAppearancePatch,
} from "../src/appearance-preferences.ts";

const theme = { version: 1, name: "森林", base: "forest" };
function fixture(
  t,
  pathname = "/",
  shared = new Map(),
  locks = { request: async (_, work) => work() },
) {
  const surface = new EventTarget(),
    document = new EventTarget();
  document.visibilityState = "visible";
  const storage = {
    get length() {
      return shared.size;
    },
    key: (index) => [...shared.keys()][index] ?? null,
    getItem: (key) => shared.get(key) ?? null,
    setItem: (key, value) => shared.set(key, value),
    removeItem: (key) => shared.delete(key),
  };
  Object.assign(surface, {
    location: { pathname },
    document,
    localStorage: storage,
    crypto: { randomUUID },
    navigator: { locks },
  });
  const store = createThemeLibrary(browserThemeLibraryChannel(surface));
  t.after(store.destroy);
  return { store, surface, storage, values: shared };
}

test("库使用稳定 ID、同名新建、严格文件解析和不可变快照", async (t) => {
  const { store, values } = fixture(t);
  const first = await store.create(theme),
    second = await store.create(theme);
  assert.notEqual(first.id, second.id);
  assert.equal(first.revision, 1);
  assert.equal(store.getSnapshot().themes.length, 2);
  assert.equal(store.getSnapshot().available, true);
  assert.ok(Object.isFrozen(store.getSnapshot().themes[0].theme));
  assert.equal(values.size, 2);
  for (const invalid of [
    { ...theme, version: 2 },
    { ...theme, unknown: true },
    { ...theme, name: "\nfoo" },
    { ...theme, light: { accent: "url(x)" } },
    { ...theme, name: "x".repeat(65536) },
  ])
    await assert.rejects(store.create(invalid));
  assert.equal(store.getSnapshot().themes.length, 2);
  const renamed = await store.rename(first.id, "  名称  ", first.revision);
  assert.equal(renamed.id, first.id);
  assert.equal(renamed.theme.name, "名称");
  assert.equal(renamed.revision, 2);
  await assert.rejects(store.rename(first.id, "stale", 1), /修改或删除/);
  await assert.rejects(store.duplicate(first.id, 1), /修改或删除/);
  await assert.rejects(store.remove(first.id, 1), /修改或删除/);
  const duplicate = await store.duplicate(first.id, 2);
  assert.notEqual(duplicate.id, first.id);
  assert.deepEqual(duplicate.theme, renamed.theme);
  await store.remove(first.id, 2);
  assert.equal(
    store.getSnapshot().themes.some((record) => record.id === first.id),
    false,
  );
});

test("不同窗口不同项不会丢失，同项乐观版本在跨窗口锁内验证", async (t) => {
  let queue = Promise.resolve();
  const locks = {
    request(_, work) {
      const result = queue.then(work);
      queue = result.catch(() => {});
      return result;
    },
  };
  const values = new Map();
  const a = fixture(t, "/", values, locks),
    b = fixture(t, "/", values, locks);
  const [one, two] = await Promise.all([
    a.store.create(theme),
    b.store.create(theme),
  ]);
  await Promise.all([
    a.store.rename(one.id, "one", 1),
    b.store.rename(two.id, "two", 1),
  ]);
  const results = await Promise.allSettled([
    a.store.rename(one.id, "winner", 2),
    b.store.remove(one.id, 2),
  ]);
  assert.equal(results.filter((item) => item.status === "fulfilled").length, 1);
  a.surface.dispatchEvent(new Event("focus"));
  assert.equal(a.store.getSnapshot().themes.length, 2);
  assert.equal(
    a.store.getSnapshot().themes.find((record) => record.id === one.id).theme
      .name,
    "winner",
  );
  b.surface.dispatchEvent(new Event("pageshow"));
  assert.deepEqual(a.store.getSnapshot().themes, b.store.getSnapshot().themes);
});

test("Relay 路径、独立主题键和未来版本保护，不因读取损坏清库", async (t) => {
  const values = new Map(),
    relay = `/web/${"a".repeat(52)}/`;
  const a = fixture(t, "/", values),
    b = fixture(t, relay + "wiki.html", values);
  await a.store.create(theme);
  assert.equal(b.store.getSnapshot().themes.length, 0);
  await b.store.create({ ...theme, name: "relay" });
  a.store.refresh();
  assert.equal(a.store.getSnapshot().themes.length, 1);
  const success = a.store.getSnapshot().themes;
  values.set(scopedThemeLibraryKey("/"), '{"version":9,"data":"keep"}');
  a.store.refresh();
  assert.equal(a.store.getSnapshot().status, "read-only");
  assert.equal(a.store.getSnapshot().available, false);
  assert.deepEqual(a.store.getSnapshot().themes, success);
  await assert.rejects(a.store.create(theme), /只读/);
  assert.equal(
    values.get(scopedThemeLibraryKey("/")),
    '{"version":9,"data":"keep"}',
  );
  values.delete(scopedThemeLibraryKey("/"));
  const key = [...values.keys()].find((key) =>
    key.startsWith(scopedThemeLibraryKey("/") + ".record."),
  );
  const good = values.get(key);
  values.set(key, "{");
  a.store.refresh();
  assert.equal(a.store.getSnapshot().status, "failed");
  assert.deepEqual(a.store.getSnapshot().themes, success);
  await assert.rejects(a.store.create(theme));
  assert.equal(values.get(key), "{");
  values.set(key, good);
  a.store.refresh();
  assert.equal(a.store.getSnapshot().status, "saved");
  assert.equal(a.store.getSnapshot().available, true);
});

test("选择权威记录只写一次 palette 并保留其余组，删除活动项只影响运行时不改原稿", async (t) => {
  const { store: library, surface, storage, values } = fixture(t);
  const record = await library.create(theme);
  const appearance = createAppearancePreferences(
    browserAppearanceChannel(surface),
  );
  t.after(appearance.destroy);
  await appearance.update("reading", { reading_font: "serif" });
  const writes = [];
  const save = storage.setItem;
  storage.setItem = (key, value) => {
    writes.push([key, value]);
    save(key, value);
  };
  // 传入的伪造颜色不能取代库中的权威内容。
  await appearance.selectSavedTheme({
    ...record,
    theme: { ...theme, base: "paper" },
  });
  assert.equal(writes.length, 1);
  assert.equal(writes[0][0], scopedAppearanceKey("palette", "/"));
  assert.deepEqual(appearance.getSnapshot().preferences.palette, {
    theme_style: "custom",
    custom_colors: { base: "forest" },
    active_theme_id: record.id,
  });
  assert.equal(
    appearance.getSnapshot().preferences.reading.reading_font,
    "serif",
  );
  assert.throws(() =>
    validateAppearancePatch("palette", {
      custom_colors: { base: "forest" },
      active_theme_id: record.id,
    }),
  );
  const before = values.get(scopedAppearanceKey("palette", "/"));
  await library.remove(record.id, 1);
  const effective = appearanceWithThemeLibrary(
    appearance.getSnapshot().preferences,
    library.getSnapshot(),
  );
  assert.equal(effective.palette.theme_style, "spool");
  assert.equal(effective.palette.custom_colors.base, "forest");
  assert.equal(
    appearance.getSnapshot().preferences.palette.active_theme_id,
    record.id,
  );
  assert.equal(values.get(scopedAppearanceKey("palette", "/")), before);
  await assert.rejects(appearance.selectSavedTheme(record), /删除/);
});

test("运行时区分未来/故障初值和可读受管页，跨窗口删除立即回退", () => {
  const preferences = {
    ...defaultAppearance,
    palette: {
      theme_style: "custom",
      custom_colors: { base: "forest" },
      active_theme_id: "saved",
    },
  };
  for (const status of ["failed", "read-only", "pending"])
    assert.equal(
      appearanceWithThemeLibrary(preferences, {
        themes: [],
        status,
        error: "",
        available: false,
      }),
      preferences,
    );
  assert.equal(
    appearanceWithThemeLibrary(preferences, {
      themes: [],
      status: "read-only",
      error: "",
      available: true,
    }).palette.theme_style,
    "spool",
  );
  assert.equal(
    appearanceWithThemeLibrary(preferences, {
      themes: [{ id: "saved", theme, revision: 1 }],
      status: "saved",
      error: "",
      available: true,
    }),
    preferences,
  );
});

test("宿主先订阅再读、拒绝旧序号、失败保留最近成功值并正确销毁", async (t) => {
  const order = [],
    record = { id: "saved", theme, revision: 1 };
  let current = { themes: [record], sequence: 2 },
    notify,
    stopped = false;
  const library = createThemeLibrary({
    read() {
      order.push("read");
      return current;
    },
    subscribe(listener) {
      order.push("subscribe");
      notify = listener;
      return () => {
        stopped = true;
      };
    },
  });
  t.after(library.destroy);
  assert.deepEqual(order.slice(0, 2), ["subscribe", "read"]);
  assert.equal(library.getSnapshot().status, "read-only");
  assert.equal(library.getSnapshot().available, true);
  current = { themes: [], sequence: 1 };
  notify();
  assert.equal(library.getSnapshot().themes.length, 1);
  current = { themes: [], sequence: 3, error: "unavailable" };
  notify();
  assert.equal(library.getSnapshot().status, "failed");
  assert.equal(library.getSnapshot().themes.length, 1);
  await assert.rejects(library.remove("saved", 1), /只读/);
  library.destroy();
  assert.equal(stopped, true);
});

test("无跨窗口锁的旧浏览器不允许不安全的覆盖和删除", async (t) => {
  const { store } = fixture(t, "/", new Map(), null);
  const record = await store.create(theme);
  await assert.rejects(store.rename(record.id, "unsafe", 1), /跨窗口/);
  await assert.rejects(store.remove(record.id, 1), /跨窗口/);
  assert.equal(store.getSnapshot().themes.length, 1);
});

test("持久化主题原文仍拒绝重复键，未来文件版本只读且不覆盖", async (t) => {
  const { store, values } = fixture(t);
  await store.create(theme);
  const [key, body] = [...values.entries()][0];
  const envelope = JSON.parse(body);
  envelope.theme_json =
    '{"version":1,"name":"first","name":"second","base":"forest"}';
  values.set(key, JSON.stringify(envelope));
  store.refresh();
  assert.equal(store.getSnapshot().status, "failed");
  assert.equal(store.getSnapshot().themes[0].theme.name, theme.name);
  await assert.rejects(store.create(theme));
  const future = JSON.stringify({
    ...envelope,
    theme_json: '{"version":2,"name":"future","base":"forest"}',
  });
  values.set(key, future);
  store.refresh();
  assert.equal(store.getSnapshot().status, "read-only");
  assert.equal(store.getSnapshot().available, false);
  await assert.rejects(store.remove(envelope.id, 1));
  assert.equal(values.get(key), future);
});

test("独立文档工厂只使用传入窗口和路径，未提供存储不能读全局库", async (t) => {
  const a = fixture(t),
    b = fixture(t, `/web/${"a".repeat(52)}/wiki.html`, a.values);
  await a.store.create(theme);
  const independent = createThemeLibraryForSurface(b.surface);
  t.after(independent.destroy);
  assert.equal(independent.getSnapshot().themes.length, 0);
  assert.equal(independent.getSnapshot().available, true);
  const isolated = new EventTarget();
  Object.assign(isolated, { document: new EventTarget() });
  const unavailable = createThemeLibraryForSurface(isolated);
  t.after(unavailable.destroy);
  assert.equal(unavailable.getSnapshot().status, "failed");
  assert.equal(unavailable.getSnapshot().available, false);
});

test("custom 基线草稿确认覆盖外部内置选择时原子恢复 custom 并取消库引用", async (t) => {
  const { store: library, surface, values } = fixture(t);
  const saved = await library.create(theme);
  const appearance = createAppearancePreferences(
    browserAppearanceChannel(surface),
  );
  t.after(appearance.destroy);
  await appearance.selectSavedTheme(saved);
  const draft = createAppearanceDraft(appearance, "palette");
  t.after(draft.cancel);
  // 颜色与打开时相同也必须保留“作为自定义副本应用”的显式意图。
  draft.edit({ theme_style: "custom", custom_colors: { base: "forest" } });
  values.set(
    scopedAppearanceKey("palette", "/"),
    JSON.stringify({
      version: 1,
      palette: { theme_style: "paper", custom_colors: { base: "forest" } },
    }),
  );
  values.set(
    scopedAppearanceKey("reading", "/"),
    JSON.stringify({ version: 1, reading: { reading_font: "serif" } }),
  );
  await assert.rejects(draft.apply(), /其他窗口/);
  await draft.apply(true);
  assert.deepEqual(appearance.getSnapshot().preferences.palette, {
    theme_style: "custom",
    custom_colors: { base: "forest" },
  });
  assert.equal(
    appearance.getSnapshot().preferences.reading.reading_font,
    "serif",
  );
});

test("同序号权威快照可恢复失败状态，旧序号仍不得覆盖", async (t) => {
  const current = {
    themes: [{ id: "saved", theme, revision: 1 }],
    sequence: 2,
  };
  const library = createThemeLibrary({
    read: () => current,
    write: () => {
      throw new Error("synthetic rejected rename");
    },
    subscribe: () => () => {},
  });
  t.after(library.destroy);
  await assert.rejects(library.rename("saved", "bad", 1));
  assert.equal(library.getSnapshot().status, "failed");
  library.refresh();
  assert.equal(library.getSnapshot().status, "saved");
  current.sequence = 1;
  current.themes = [];
  library.refresh();
  assert.equal(library.getSnapshot().themes.length, 1);
});

test("显式重新加载可从宿主缓存读取失败恢复并保留事件序号", async (t) => {
  const current = { themes: [], sequence: 1, error: "initial unavailable" };
  let reloads = 0;
  const library = createThemeLibrary({
    read: () => current,
    reload: async () => {
      reloads++;
      return { themes: [{ id: "saved", theme, revision: 1 }], sequence: 2 };
    },
    write: () => current,
    subscribe: () => () => {},
  });
  t.after(library.destroy);
  assert.equal(library.getSnapshot().status, "failed");
  await library.refresh();
  assert.equal(reloads, 1);
  assert.equal(library.getSnapshot().status, "saved");
  assert.equal(library.getSnapshot().themes.length, 1);
  assert.equal(library.getSnapshot().available, true);
});

test("保留的旧主题 ID 不让内置风格在删除库项后回退", async (t) => {
  const { store: library, surface } = fixture(t);
  const record = await library.create(theme);
  const appearance = createAppearancePreferences(
    browserAppearanceChannel(surface),
  );
  t.after(appearance.destroy);
  await appearance.selectSavedTheme(record);
  await appearance.update("palette", { theme_style: "paper" });
  await library.remove(record.id, 1);
  const preferences = appearance.getSnapshot().preferences;
  assert.equal(preferences.palette.active_theme_id, record.id);
  assert.equal(
    appearanceWithThemeLibrary(preferences, library.getSnapshot()),
    preferences,
  );
  assert.equal(preferences.palette.theme_style, "paper");
});

test("选择已存主题与跨窗口删除使用同一锁且在取得锁后重读记录", async (t) => {
  let queue = Promise.resolve();
  const lockNames = [];
  const locks = {
    request(name, work) {
      lockNames.push(name);
      const operation = queue.then(work);
      queue = operation.catch(() => {});
      return operation;
    },
  };
  const shared = new Map();
  const a = fixture(t, "/", shared, locks),
    b = fixture(t, "/", shared, locks);
  const record = await a.store.create(theme);
  const appearance = createAppearancePreferences(
    browserAppearanceChannel(a.surface),
  );
  t.after(appearance.destroy);
  let unlock;
  queue = new Promise((resolve) => {
    unlock = resolve;
  });
  const removal = b.store.remove(record.id, 1);
  // 确保删除请求已进入锁队列，而非只启动本地 Promise 队列。
  await Promise.resolve();
  const selection = appearance.selectSavedTheme(record);
  await Promise.resolve();
  unlock();
  await removal;
  await assert.rejects(selection, /删除/);
  assert.equal(
    appearance.getSnapshot().preferences.palette.theme_style,
    "spool",
  );
  assert.equal(shared.has(scopedAppearanceKey("palette", "/")), false);
  assert.equal(lockNames.length, 3);
  assert.ok(lockNames.every((name) => name === scopedThemeLibraryKey("/")));
});

test("局域网 HTTP 没有 randomUUID 时通过 getRandomValues 生成独立稳定 ID", async (t) => {
  const { store, surface } = fixture(t);
  surface.crypto = {
    getRandomValues: webcrypto.getRandomValues.bind(webcrypto),
  };
  const first = await store.create(theme),
    second = await store.create(theme);
  assert.match(first.id, /^[0-9a-f]{32}$/);
  assert.notEqual(first.id, second.id);
  store.refresh();
  assert.equal(
    store.getSnapshot().themes.some((record) => record.id === first.id),
    true,
  );
});
