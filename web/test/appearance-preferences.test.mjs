import assert from "node:assert/strict";
import test from "node:test";
import { validateThemePalette } from "../.test-build/theme-palette.js";
import { changeThemeRole } from "../src/theme-editor.ts";
import { appearanceGroups, defaultAppearance, parseAppearance, patchAppearance, validateAppearancePatch, scopedAppearanceKey, browserAppearanceChannel, createAppearancePreferences, createAppearanceDraft } from "../.test-build/appearance-preferences.js";
function fixture(t, initial = defaultAppearance) {
  let current = initial, notify;
  const writes = [];
  let failure = false;
  const store = createAppearancePreferences({ read: () => ({ preferences: current }), write(group, patch) {
    if (failure) throw new Error("disk failed");
    writes.push([group, patch]);
    const before = parseAppearance(current);
    if (before.readOnly) throw new Error("read-only");
    current = patch === null ? { ...before.preferences, [group]: defaultAppearance[group] } : patchAppearance(before.preferences, group, patch);
    return { preferences: current };
  }, subscribe(refresh) { notify = refresh; return () => { notify = undefined; }; } });
  t.after(store.destroy);
  return { store, writes, external(value) { current = value; notify?.(); }, fail(value) { failure = value; } };
}
function browser(t, pathname = "/", values = new Map(), locks = { request: async (_, work) => work() }) {
  const surface = new EventTarget();
  Object.assign(surface, { location: { pathname }, navigator: { locks }, document: new EventTarget(), localStorage: { getItem: key => values.get(key) ?? null, setItem: (key, value) => values.set(key, value) } });
  const store = createAppearancePreferences(browserAppearanceChannel(surface));
  t.after(store.destroy);
  return { store, surface, values };
}
test("五组默认与严格字段/枚举、色值、空覆盖校验", () => {
  assert.deepEqual(defaultAppearance, { version: 1, palette: { theme_style: "spool" }, reading: { reading_font: "system", reading_spacing: "normal", reading_width: "normal" }, code: { code_size: "inherit", code_theme: "auto" }, layout: { density: "normal", bubble_style: "auto", corner_style: "normal" }, accessibility: { contrast: "system", motion: "system", transparency: "system" } });
  assert.ok(Object.isFrozen(defaultAppearance.reading));
  for (const [group, patch] of [["reading", { reading_font: "webfont" }], ["layout", { density: null }], ["accessibility", { motion: "allow" }], ["code", { text_size: "large" }], ["palette", { custom_colors: { base: "custom" } }], ["palette", { custom_colors: { base: "spool", light: { accent: "url(example)" } } }], ["palette", { custom_colors: { base: "spool", dark: { accent: "#11223344" } } }], ["palette", { custom_colors: { base: "spool" }, active_theme_id: "id" }]]) assert.throws(() => validateAppearancePatch(group, patch));
  assert.equal(patchAppearance(defaultAppearance, "palette", { custom_colors: { base: "forest", light: { accent: "#aabbcc" } } }).palette.custom_colors.light.accent, "#AABBCC");
});
test("跟随主题配色可保存并从浏览器存储恢复，重置仍使用跟随显示模式", async t => {
  const values = new Map();
  const first = browser(t, "/", values);
  await first.store.update("code", { code_theme: "theme" });
  assert.equal(first.store.getSnapshot().preferences.code.code_theme, "theme");
  const restored = browser(t, "/", values);
  assert.equal(restored.store.getSnapshot().preferences.code.code_theme, "theme");
  await restored.store.reset("code");
  assert.equal(restored.store.getSnapshot().preferences.code.code_theme, "auto");
});
test("末尾换行的色值在各写入口拒绝，读取只丢弃坏角色而不破坏其余配色", () => {
  for (const suffix of ["\n", "\r", "\r\n", "\u2028", "\u2029"]) {
    const color = "#FFFFFF" + suffix;
    assert.throws(() => validateAppearancePatch("palette", { custom_colors: { base: "spool", light: { text: color } } }));
    assert.throws(() => validateThemePalette({ theme_style: "custom", custom_colors: { base: "spool", light: { text: color } } }));
    assert.throws(() => changeThemeRole({ base: "spool" }, "light", "text", color));
    const parsed = parseAppearance({ palette: { theme_style: "custom", custom_colors: { base: "spool", light: { text: color, accent: "#123456" } } } }).preferences;
    assert.deepEqual(parsed.palette.custom_colors.light, { accent: "#123456" });
    assert.doesNotThrow(() => validateThemePalette(parsed.palette));
  }
});
test("跨页普通组提交等待同作用域锁并保留其他页面的不同字段", async t => {
  const values = new Map(), names = [];
  let unlock, queue = new Promise(resolve => { unlock = resolve; });
  const locks = { request(name, work) { names.push(name); const result = queue.then(work); queue = result.catch(() => {}); return result; } };
  const a = browser(t, "/", values, locks), b = browser(t, "/", values, locks);
  const first = a.store.update("reading", { reading_font: "serif" });
  const second = b.store.update("reading", { reading_width: "wide" });
  await Promise.resolve();
  assert.equal(values.size, 0);
  assert.deepEqual(names, ["spool.theme-library.v1", "spool.theme-library.v1"]);
  unlock(); await Promise.all([first, second]);
  assert.deepEqual(JSON.parse(values.get(scopedAppearanceKey("reading", "/"))).reading,
    { reading_font: "serif", reading_spacing: "normal", reading_width: "wide" });
});
test("没有安全跨页锁时拒绝普通整组覆盖，不假报保存", async t => {
  const { store, values } = browser(t, "/", new Map(), null);
  await assert.rejects(store.update("reading", { reading_font: "serif" }), /跨窗口/);
  assert.equal(values.size, 0); assert.equal(store.getSnapshot().status, "failed");
});
test("配色在获得锁后用最新辅助功能设置重验，不保存不可读的实际组合", async t => {
  const palette = { theme_style: "custom", custom_colors: { base: "spool", light: { muted: "#555555" } } };
  assert.ok(validateThemePalette(palette).every(variant => !variant.fallback));
  assert.ok(validateThemePalette(palette, { moreContrast: true }).some(variant => variant.fallback));
  let unlock;
  const gate = new Promise(resolve => { unlock = resolve; });
  const { store, values } = browser(t, "/", new Map(), { request: (_, work) => gate.then(work) });
  const pending = store.update("palette", palette);
  const rejected = assert.rejects(pending, /可读性/);
  values.set(scopedAppearanceKey("accessibility", "/"), JSON.stringify({ version: 1, accessibility: { contrast: "more" } }));
  unlock(); await rejected;
  assert.equal(values.has(scopedAppearanceKey("palette", "/")), false);
  assert.equal(store.getSnapshot().status, "failed");
});
test("损坏只回退坏字段，保存主题引用不依赖字段顺序，未来版本不修复", () => {
  const parsed = parseAppearance({ version: 1, reading: { reading_font: "serif", reading_spacing: "broken", reading_width: "wide" }, layout: { density: "compact" }, palette: { active_theme_id: "saved-id", custom_colors: { base: "forest" } } });
  assert.deepEqual(parsed.preferences.reading, { reading_font: "serif", reading_spacing: "normal", reading_width: "wide" });
  assert.equal(parsed.preferences.layout.density, "compact");
  assert.equal(parsed.preferences.palette.active_theme_id, "saved-id");
  assert.equal(parseAppearance({ version: 2, reading: { reading_font: "serif" } }).readOnly, true);
  const before = patchAppearance(parsed.preferences, "palette", { theme_style: "paper" });
  assert.equal(before.palette.custom_colors.base, "forest");
  assert.equal(patchAppearance(before, "palette", { custom_colors: { base: "spool" } }).palette.active_theme_id, undefined);
  assert.equal(patchAppearance(before, "palette", { custom_colors: null }).palette.custom_colors, undefined);
  const nested = parseAppearance({ palette: { custom_colors: { base: "unknown", light: { accent: "#aabbcc", text: "broken" }, dark: { background: "#112233" } } } }).preferences.palette.custom_colors;
  assert.deepEqual(nested, { base: "spool", light: { accent: "#AABBCC" }, dark: { background: "#112233" } });
  for (const version of [0, -1, 1.2, "1", null]) assert.equal(parseAppearance({ version }).readOnly, true);
  for (const active_theme_id of [" ", "a".repeat(129), "control\u0080"]) assert.throws(() => validateAppearancePatch("palette", { active_theme_id }));
  assert.equal(validateAppearancePatch("palette", { active_theme_id: "🎨".repeat(128) }).active_theme_id.length, 256);
});
test("Web 按路径和组隔离，提交重读合并，不覆盖字号主题语言或其他组", async t => {
  const { store, values } = browser(t);
  values.set("spool.typography.v1", '{"text_size":"large"}');
  values.set("spool.ui-preferences.v1", '{"theme":"dark","language":"ja"}');
  await store.update("reading", { reading_font: "serif" });
  values.set(scopedAppearanceKey("reading", "/"), JSON.stringify({ version: 1, reading: { reading_font: "serif", reading_width: "wide" } }));
  await store.update("reading", { reading_spacing: "relaxed" });
  await store.update("layout", { density: "compact" });
  assert.deepEqual(store.getSnapshot().preferences.reading, { reading_font: "serif", reading_spacing: "relaxed", reading_width: "wide" });
  await store.reset("reading");
  assert.equal(store.getSnapshot().preferences.layout.density, "compact");
  assert.equal(values.get("spool.typography.v1"), '{"text_size":"large"}');
  assert.equal(values.get("spool.ui-preferences.v1"), '{"theme":"dark","language":"ja"}');
  assert.equal(scopedAppearanceKey("code", `/web/${"a".repeat(52)}/wiki.html`), `/web/${"a".repeat(52)}/spool.appearance.v1.code`);
  assert.equal(JSON.parse(values.get(scopedAppearanceKey("layout", "/"))).sequence, undefined);
});
test("未来组只读不覆写，其他组仍可保存，外部更新无反向写入", async t => {
  const { store, values } = browser(t);
  await store.update("reading", { reading_font: "serif" });
  const future = '{"version":9,"reading":{"new_font":"future"}}';
  values.set(scopedAppearanceKey("reading", "/"), future);
  store.refresh();
  assert.deepEqual(store.getSnapshot().readOnlyGroups, ["reading"]);
  assert.equal(store.getSnapshot().preferences.reading.reading_font, "serif");
  await assert.rejects(store.update("reading", { reading_font: "serif" }), /只读/);
  await assert.rejects(store.reset("reading"), /只读/);
  await store.update("code", { code_size: "larger" });
  assert.deepEqual(store.getSnapshot().readOnlyGroups, ["reading"]);
  assert.match(store.getSnapshot().error, /较新版本/);
  assert.equal(values.get(scopedAppearanceKey("reading", "/")), future);
  const snapshot = new Map(values);
  store.refresh();
  assert.deepEqual(values, snapshot);
});
test("同页立即通知、去重与失败回退只使用最近成功值", async t => {
  const { store, writes, fail } = fixture(t);
  const statuses = [];
  const stop = store.subscribe(() => statuses.push(store.getSnapshot().status));
  t.after(stop);
  await store.update("reading", { reading_font: "serif" });
  assert.deepEqual(statuses, ["pending", "saved"]);
  const stable = store.getSnapshot();
  await store.update("reading", { reading_font: "serif" });
  assert.equal(store.getSnapshot(), stable);
  assert.equal(writes.length, 1);
  fail(true);
  await assert.rejects(store.update("layout", { density: "compact" }), /disk/);
  assert.equal(store.getSnapshot().preferences.reading.reading_font, "serif");
  assert.equal(store.getSnapshot().preferences.layout.density, "normal");
  assert.equal(store.getSnapshot().status, "failed");
  fail(false); await store.reset("reading");
  assert.equal(store.getSnapshot().status, "saved");
});
test("串行快速提交拒绝旧响应覆盖新选择，序号去重且先订阅再读取", async t => {
  let persisted = defaultAppearance, refresh;
  const operations = [], order = [];
  const store = createAppearancePreferences({ read() { order.push("read"); return { preferences: persisted, sequence: 1 }; }, write(group, patch) { return new Promise(resolve => operations.push(() => { persisted = patchAppearance(persisted, group, patch); resolve({ preferences: persisted, sequence: operations.length + 2 }); })); }, subscribe(listener) { order.push("subscribe"); refresh = listener; return () => {}; } });
  t.after(store.destroy);
  assert.deepEqual(order.slice(0, 2), ["subscribe", "read"]);
  const first = store.update("layout", { density: "compact" });
  const second = store.update("layout", { density: "comfortable" });
  await Promise.resolve();
  assert.equal(operations.length, 1);
  operations[0](); await first;
  assert.equal(store.getSnapshot().preferences.layout.density, "comfortable");
  await Promise.resolve(); operations[1](); await second;
  assert.equal(store.getSnapshot().preferences.layout.density, "comfortable");
  const stable = store.getSnapshot(); refresh(); assert.equal(store.getSnapshot(), stable);
});
test("读取不可用明确仅本页，正常读取后的写入失败不能假报成功", async t => {
  const surface = new EventTarget();
  Object.assign(surface, { location: { pathname: "/" }, navigator: { locks: { request: async (_, work) => work() } }, document: new EventTarget() });
  const unavailable = createAppearancePreferences(browserAppearanceChannel(surface)); t.after(unavailable.destroy);
  await unavailable.update("reading", { reading_font: "serif" });
  assert.equal(unavailable.getSnapshot().status, "page-only");
  assert.equal(unavailable.getSnapshot().preferences.reading.reading_font, "serif");
  Object.assign(surface, { localStorage: { getItem: () => null, setItem: () => { throw new Error("quota"); } } });
  const failed = createAppearancePreferences(browserAppearanceChannel(surface)); t.after(failed.destroy);
  await assert.rejects(failed.update("reading", { reading_font: "serif" }));
  assert.equal(failed.getSnapshot().preferences.reading.reading_font, "system");
  assert.equal(failed.getSnapshot().status, "failed");
});
test("仅本页外观在 focus、pageshow 和前台复核失败后仍保留", async t => {
  const surface = new EventTarget();
  Object.assign(surface, { location: { pathname: "/" }, navigator: { locks: { request: async (_, work) => work() } }, document: new EventTarget() });
  const store = createAppearancePreferences(browserAppearanceChannel(surface)); t.after(store.destroy);
  await store.update("reading", { reading_font: "serif" });
  for (const event of ["focus", "pageshow"]) {
    surface.dispatchEvent(new Event(event));
    assert.equal(store.getSnapshot().preferences.reading.reading_font, "serif");
    assert.equal(store.getSnapshot().status, "page-only");
  }
  surface.document.dispatchEvent(new Event("visibilitychange"));
  assert.equal(store.getSnapshot().preferences.reading.reading_font, "serif");
});
test("显式同值更新和恢复先复核尚未收到事件的权威存储", async t => {
  const { store, values } = browser(t);
  const key = scopedAppearanceKey("reading", "/");
  values.set(key, JSON.stringify({ version: 1, reading: { reading_font: "serif", reading_width: "wide" } }));
  await store.update("reading", { reading_font: "system" });
  assert.deepEqual(JSON.parse(values.get(key)).reading, { reading_font: "system", reading_spacing: "normal", reading_width: "wide" });
  values.set(key, JSON.stringify({ version: 1, reading: { reading_font: "serif" } }));
  await store.reset("reading");
  assert.deepEqual(JSON.parse(values.get(key)).reading, defaultAppearance.reading);
  const future = '{"version":9,"reading":{"new_font":"future"}}';
  values.set(key, future);
  await assert.rejects(store.reset("reading"), /只读/);
  assert.equal(values.get(key), future);
});
test("重复的 pending 提交与原操作共同拒绝保存失败，队列仍可重试", async t => {
  let rejectWrite, writes = 0;
  const store = createAppearancePreferences({
    read: () => ({ preferences: defaultAppearance }),
    write: () => { writes++; return new Promise((_, reject) => { rejectWrite = reject; }); },
    subscribe: () => () => {},
  }); t.after(store.destroy);
  const first = store.update("reading", { reading_font: "serif" });
  const duplicate = store.update("reading", { reading_font: "serif" });
  const rejected = Promise.all([assert.rejects(first, /quota/), assert.rejects(duplicate, /quota/)]);
  await Promise.resolve(); rejectWrite(new Error("quota")); await rejected;
  assert.equal(writes, 1);
  assert.equal(store.getSnapshot().status, "failed");
  assert.equal(store.getSnapshot().preferences.reading.reading_font, "system");
  const retry = store.update("reading", { reading_font: "serif" });
  const retryRejected = assert.rejects(retry, /quota/);
  await Promise.resolve(); rejectWrite(new Error("quota")); await retryRejected;
  assert.equal(writes, 2);
});
test("存储恢复可读后清除仅本页模式，后续配额失败拒绝并回滚", async t => {
  const surface = new EventTarget(); let readable = false;
  Object.assign(surface, { location: { pathname: "/" }, navigator: { locks: { request: async (_, work) => work() } }, document: new EventTarget(), localStorage: {
    getItem: () => { if (!readable) throw new Error("unavailable"); return null; },
    setItem: () => { throw new Error("quota"); },
  } });
  const store = createAppearancePreferences(browserAppearanceChannel(surface)); t.after(store.destroy);
  await store.update("reading", { reading_font: "serif" });
  assert.equal(store.getSnapshot().status, "page-only");
  readable = true; surface.dispatchEvent(new Event("focus"));
  assert.equal(store.getSnapshot().status, "saved");
  await assert.rejects(store.update("reading", { reading_font: "serif" }), /quota/);
  assert.equal(store.getSnapshot().status, "failed");
  assert.equal(store.getSnapshot().preferences.reading.reading_font, "system");
});
test("待保存时其他组的显式恢复不会跳过存储重读", async t => {
  let persisted = defaultAppearance, finish;
  const store = createAppearancePreferences({
    read: () => ({ preferences: persisted }),
    write(group, patch) {
      const apply = () => { persisted = patch === null ? { ...persisted, [group]: defaultAppearance[group] } : patchAppearance(persisted, group, patch); return { preferences: persisted }; };
      return group === "layout" ? new Promise(resolve => { finish = () => resolve(apply()); }) : apply();
    }, subscribe: () => () => {},
  }); t.after(store.destroy);
  const first = store.update("layout", { density: "compact" });
  persisted = patchAppearance(persisted, "reading", { reading_font: "serif" });
  const reset = store.reset("reading");
  await Promise.resolve(); finish(); await first; await reset;
  assert.equal(persisted.reading.reading_font, "system");
  assert.equal(persisted.layout.density, "compact");
});
test("清除自定义颜色可同时显式清除主题引用", () => {
  const initial = parseAppearance({ palette: { theme_style: "custom", custom_colors: { base: "forest" }, active_theme_id: "saved" } }).preferences;
  const cleared = patchAppearance(initial, "palette", { custom_colors: null, active_theme_id: null });
  assert.equal(cleared.palette.custom_colors, undefined);
  assert.equal(cleared.palette.active_theme_id, undefined);
  const changed = patchAppearance(initial, "palette", { custom_colors: { base: "paper" }, active_theme_id: null });
  assert.deepEqual(changed.palette.custom_colors, { base: "paper" });
  assert.equal(changed.palette.active_theme_id, undefined);
});
test("草稿编辑取消不保存，应用只写编辑字段，不覆盖其他组与同组未编辑字段", async t => {
  const { store, writes, external } = fixture(t);
  let draft = createAppearanceDraft(store, "palette");
  draft.edit({ custom_colors: { base: "spool", light: { background: "#F0F0F0" } } });
  assert.equal(writes.length, 0); draft.cancel();
  assert.throws(() => draft.edit({ theme_style: "custom" }), /关闭/);
  draft = createAppearanceDraft(store, "reading"); t.after(draft.cancel);
  draft.edit({ reading_font: "serif" });
  external(patchAppearance(defaultAppearance, "layout", { density: "compact" }));
  assert.equal(draft.getSnapshot().conflict, false);
  await draft.apply();
  assert.deepEqual(writes[0], ["reading", { reading_font: "serif" }]);
  assert.equal(store.getSnapshot().preferences.layout.density, "compact");
});
test("草稿保留同组并发冲突和保存失败，重试/确认覆盖只提交差量", async t => {
  const { store, writes, external, fail } = fixture(t);
  const draft = createAppearanceDraft(store, "reading"); t.after(draft.cancel);
  draft.edit({ reading_font: "serif" });
  external(patchAppearance(defaultAppearance, "reading", { reading_width: "wide" }));
  assert.equal(draft.getSnapshot().conflict, true);
  await assert.rejects(draft.apply(), /其他窗口/);
  assert.equal(writes.length, 0);
  fail(true); await assert.rejects(draft.apply(true));
  assert.equal(draft.getSnapshot().value.reading_font, "serif");
  fail(false); await draft.apply(true);
  assert.equal(store.getSnapshot().preferences.reading.reading_width, "wide");
  assert.equal(store.getSnapshot().preferences.reading.reading_font, "serif");
  draft.reload(); assert.equal(draft.getSnapshot().conflict, false);
});
test("只读入口拒绝写入，取消订阅和销毁停止通知", async t => {
  let refresh, reads = 0;
  const store = createAppearancePreferences({ read() { reads++; return { preferences: defaultAppearance }; }, subscribe(listener) { refresh = listener; return () => { refresh = undefined; }; } });
  await assert.rejects(store.update("reading", { reading_font: "serif" }), /只读/);
  assert.equal(store.getSnapshot().status, "read-only");
  store.destroy(); assert.equal(refresh, undefined); assert.equal(reads, 1);
  assert.deepEqual(appearanceGroups, ["palette", "reading", "code", "layout", "accessibility"]);
});
