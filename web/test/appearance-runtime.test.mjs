import assert from "node:assert/strict";
import test from "node:test";
import { AppearanceRuntime, defaultAppearanceInput, appearanceMediaQueries, subscribeAppearanceSystem } from "../.test-build/appearance-state.js";
import { patchAppearance } from "../.test-build/appearance-preferences.js";
import { updatePresentationLayout, typographyRevision, layoutRevision, typographyMeasurement, acceptsTypographyMeasurement, subscribeTypographyMeasurements } from "../.test-build/typography-layout.js";
import { desktopAppearancePreferences, subscribeDesktopAppearancePreferences } from "../.test-build/runtime.js";
import { settingsCall } from "../.test-build/settings-client.js";
import { createDocumentAppearance } from "../.test-build/appearance.js";
import { createAppearancePreferences } from "../.test-build/appearance-preferences.js";
import { createTypographyPreferences } from "../.test-build/typography-preferences.js";

function documentStyle() {
  const values = new Map();
  return {
    setProperty: (name, value) => values.set(name, value),
    getPropertyValue: (name) => values.get(name) ?? "",
  };
}

test("组合只读快照区分颜色、文字、布局、形状和动效，同提交只产生一次最终变化", () => {
  const runtime = new AppearanceRuntime();
  let input = defaultAppearanceInput();
  const initial = runtime.update(input);
  assert.ok(Object.isFrozen(initial));
  input = { ...input, preferences: patchAppearance(input.preferences, "palette", { theme_style: "forest" }) };
  const palette = runtime.update(input);
  assert.equal(palette.paletteRevision, initial.paletteRevision + 1);
  assert.equal(palette.typographyRevision, initial.typographyRevision);
  assert.equal(palette.layoutRevision, initial.layoutRevision);
  input = { ...input, preferences: patchAppearance(input.preferences, "reading", { reading_font: "serif", reading_spacing: "relaxed", reading_width: "narrow" }) };
  const mixed = runtime.update(input);
  assert.equal(mixed.typographyRevision, palette.typographyRevision + 1);
  assert.equal(mixed.layoutRevision, palette.layoutRevision);
  input = { ...input, preferences: patchAppearance(input.preferences, "layout", { corner_style: "rounded" }) };
  const shape = runtime.update(input);
  assert.equal(shape.changes.shape, true); assert.equal(shape.changes.typography, false); assert.equal(shape.changes.layout, false);
  input = { ...input, preferences: patchAppearance(input.preferences, "accessibility", { motion: "reduce" }) };
  const motion = runtime.update(input);
  assert.equal(motion.changes.motion, true); assert.equal(motion.reduceMotion, true); assert.equal(motion.layoutRevision, shape.layoutRevision);
  assert.equal(runtime.update(input), motion);
});
test("屏蔽阅读宽度保留合法旧值，但不改变任何呈现版本", () => {
  const runtime = new AppearanceRuntime();
  let input = defaultAppearanceInput();
  const initial = runtime.update(input);
  for (const reading_width of ["narrow", "normal", "wide"]) {
    input = {
      ...input,
      preferences: patchAppearance(input.preferences, "reading", {
        reading_width,
      }),
    };
    const snapshot = runtime.update(input);
    assert.equal(snapshot.preferences.reading.reading_width, reading_width);
    assert.equal(snapshot.typographyRevision, initial.typographyRevision);
    assert.equal(snapshot.layoutRevision, initial.layoutRevision);
    assert.equal(snapshot.paletteRevision, initial.paletteRevision);
    assert.equal(snapshot.changes.layout, false);
  }
});
test("字号保持独立；代码字号改变文字度量，纯代码配色和系统色仅改变颜色版本", () => {
  const runtime = new AppearanceRuntime(); let input = defaultAppearanceInput(); let before = runtime.update(input);
  input = { ...input, textSize: "large" }; let after = runtime.update(input);
  assert.equal(after.typographyRevision, before.typographyRevision + 1); assert.equal(after.paletteRevision, before.paletteRevision);
  before = after; input = { ...input, preferences: patchAppearance(input.preferences, "code", { code_theme: "dark" }) }; after = runtime.update(input);
  assert.equal(after.paletteRevision, before.paletteRevision + 1); assert.equal(after.typographyRevision, before.typographyRevision);
  before = after; input = { ...input, preferences: patchAppearance(input.preferences, "code", { code_size: "larger" }) }; after = runtime.update(input);
  assert.equal(after.typographyRevision, before.typographyRevision + 1);
  before = after; input = { ...input, system: { moreContrast: true, reduceMotion: true, reduceTransparency: true, forcedColors: true } }; after = runtime.update(input);
  assert.equal(after.moreContrast, true); assert.equal(after.reduceMotion, true); assert.equal(after.reduceTransparency, true);
  assert.equal(after.typographyRevision, before.typographyRevision); assert.equal(after.layoutRevision, before.layoutRevision);
});
test("系统媒体订阅真实变化和前台复核，销毁后不再通知", () => {
  const surface = new EventTarget(), document = new EventTarget(), media = new Map();
  for (const query of Object.values(appearanceMediaQueries)) { const item = new EventTarget(); item.matches = false; media.set(query, item); }
  Object.assign(surface, { document, matchMedia: query => media.get(query) });
  const snapshots = [];
  const stop = subscribeAppearanceSystem(surface, value => snapshots.push(value));
  const more = media.get(appearanceMediaQueries.moreContrast); more.matches = true; more.dispatchEvent(new Event("change"));
  assert.equal(snapshots.at(-1).moreContrast, true);
  more.matches = false; surface.dispatchEvent(new Event("focus")); assert.equal(snapshots.at(-1).moreContrast, false);
  const count = snapshots.length; stop(); more.dispatchEvent(new Event("change")); surface.dispatchEvent(new Event("pageshow")); assert.equal(snapshots.length, count);
});
test("文档环境区分宽高、字体和语言，销毁取消 resize/font/media 订阅", t => {
  const surface = new EventTarget(), document = new EventTarget(), fonts = new EventTarget();
  const root = { dataset: { theme: "light" }, lang: "zh-CN", style: documentStyle() };
  const style = { fontFamily: "system", fontSize: "16px", fontWeight: "400", lineHeight: "normal", letterSpacing: "normal" };
  Object.assign(document, { documentElement: root, fonts });
  Object.assign(surface, { document, innerWidth: 800, innerHeight: 600, devicePixelRatio: 1, getComputedStyle: () => style, matchMedia: () => Object.assign(new EventTarget(), { matches: false }) });
  const preferences = createAppearancePreferences({ read: () => undefined, subscribe: () => () => {} });
  const typography = createTypographyPreferences({ read: () => undefined, subscribe: () => () => {} });
  t.after(preferences.destroy); t.after(typography.destroy);
  const runtime = createDocumentAppearance(surface, preferences, typography); t.after(runtime.destroy);
  const initial = runtime.getSnapshot();
  surface.innerWidth = 400; surface.dispatchEvent(new Event("resize"));
  const narrowed = runtime.getSnapshot(); assert.equal(narrowed.layoutRevision, initial.layoutRevision + 1); assert.equal(narrowed.typographyRevision, initial.typographyRevision);
  style.fontFamily = "serif"; fonts.dispatchEvent(new Event("loadingdone"));
  const font = runtime.getSnapshot(); assert.equal(font.typographyRevision, narrowed.typographyRevision + 1); assert.equal(font.layoutRevision, narrowed.layoutRevision);
  root.lang = "ja"; runtime.setTheme("light"); assert.equal(runtime.getSnapshot().typographyRevision, font.typographyRevision + 1);
  const language = runtime.getSnapshot(); runtime.setTheme("dark"); assert.equal(runtime.getSnapshot().typographyRevision, language.typographyRevision); assert.equal(runtime.getSnapshot().paletteRevision, language.paletteRevision + 1);
  runtime.destroy(); const last = runtime.getSnapshot(); surface.innerWidth = 200; surface.dispatchEvent(new Event("resize")); fonts.dispatchEvent(new Event("loadingdone")); assert.equal(runtime.getSnapshot(), last);
});

test("Desktop 字号门控前的字体和尺寸更新不能吞掉首次 DOM 色板", t => {
  const surface = new EventTarget(), document = new EventTarget(), fonts = new EventTarget();
  const root = { dataset: { theme: "dark" }, lang: "en", style: documentStyle() };
  const meta = new Map();
  Object.assign(document, { documentElement: root, fonts, querySelector: () => ({ setAttribute: (key, value) => meta.set(key, value) }) });
  Object.assign(surface, { spoolDesktop: true, document, innerWidth: 800, innerHeight: 600,
    getComputedStyle: () => ({ fontFamily: "system", fontSize: "16px" }),
    matchMedia: () => Object.assign(new EventTarget(), { matches: false }),
  });
  const preferences = createAppearancePreferences({ read: () => ({ preferences: patchAppearance(defaultAppearanceInput().preferences, "palette", { theme_style: "paper" }) }), subscribe: () => () => {} });
  const typography = createTypographyPreferences({ read: () => ({ text_size: "normal" }), subscribe: () => () => {} });
  t.after(preferences.destroy); t.after(typography.destroy);
  const runtime = createDocumentAppearance(surface, preferences, typography); t.after(runtime.destroy);
  fonts.dispatchEvent(new Event("loadingdone"));
  surface.innerWidth = 400; surface.dispatchEvent(new Event("resize"));
  assert.equal(runtime.getSnapshot().changes.palette, false);
  assert.equal(root.style.getPropertyValue("--surface"), "", "未取得权威字号时不应用 DOM");
  surface.spoolDesktopTypography = { text_size: "normal", sequence: 1 };
  surface.dispatchEvent(new Event("spool:typography-changed"));
  assert.equal(root.style.getPropertyValue("--surface"), runtime.getSnapshot().palette.colors["--surface"]);
  assert.equal(root.style.colorScheme, "dark");
  assert.equal(root.dataset.appearanceThemeStyle, "paper");
  assert.equal(meta.get("content"), runtime.getSnapshot().palette.colors["--surface"]);
});

test("独立窗口使用自己的字号、布局通知和帧队列，不修改全局窗口", async t => {
  const previous = { window: globalThis.window, document: globalThis.document, getComputedStyle: globalThis.getComputedStyle };
  t.after(() => {
    for (const [key, value] of Object.entries(previous)) {
      if (value === undefined) delete globalThis[key]; else globalThis[key] = value;
    }
  });
  function surface() {
    const window = new EventTarget(), document = new EventTarget(), frames = new Map(); let frame = 0;
    const root = { dataset: { theme: "light" }, lang: "zh-CN", style: documentStyle() };
    Object.assign(document, { documentElement: root });
    Object.assign(window, { document, innerWidth: 800, innerHeight: 600, devicePixelRatio: 1,
      getComputedStyle: () => ({ fontFamily: "system", fontSize: "16px" }),
      matchMedia: () => Object.assign(new EventTarget(), { matches: false }),
      requestAnimationFrame: callback => { frames.set(++frame, callback); return frame; },
      cancelAnimationFrame: id => frames.delete(id),
    });
    return { window, root, flush() { while (frames.size) { const callbacks = [...frames.values()]; frames.clear(); for (const callback of callbacks) callback(); } } };
  }
  const global = surface(), first = surface(), second = surface();
  Object.assign(globalThis, { window: global.window, document: global.window.document, getComputedStyle: global.window.getComputedStyle });
  const beforeGlobal = { ...global.root.dataset };
  let globalMeasurements = 0, firstMeasurements = 0, secondMeasurements = 0;
  t.after(subscribeTypographyMeasurements(() => globalMeasurements++));
  t.after(subscribeTypographyMeasurements(() => firstMeasurements++, first.window));
  t.after(subscribeTypographyMeasurements(() => secondMeasurements++, second.window));
  function stores(text_size) {
    const preferences = createAppearancePreferences({ read: () => undefined, subscribe: () => () => {} });
    const typography = createTypographyPreferences({ read: () => ({ text_size }), write: next => ({ text_size: next }), subscribe: () => () => {} });
    t.after(preferences.destroy); t.after(typography.destroy);
    return { preferences, typography };
  }
  const firstStores = stores("small"), secondStores = stores("large");
  const firstRuntime = createDocumentAppearance(first.window, firstStores.preferences, firstStores.typography);
  const secondRuntime = createDocumentAppearance(second.window, secondStores.preferences, secondStores.typography);
  t.after(firstRuntime.destroy); t.after(secondRuntime.destroy);
  assert.equal(first.root.dataset.textSize, "small"); assert.equal(second.root.dataset.textSize, "large");
  assert.deepEqual(global.root.dataset, beforeGlobal);
  assert.equal(firstMeasurements + secondMeasurements + globalMeasurements, 0);
  first.flush(); assert.equal(firstMeasurements, 1); assert.equal(secondMeasurements, 0);
  second.flush(); assert.equal(secondMeasurements, 1); assert.equal(globalMeasurements, 0);
  const firstVersion = typographyRevision(first.window), secondVersion = typographyRevision(second.window), globalVersion = typographyRevision();
  const ticket = typographyMeasurement("草稿", 800, second.window);
  await firstStores.typography.update("large"); first.flush();
  assert.equal(first.root.dataset.textSize, "large");
  assert.equal(typographyRevision(first.window), firstVersion + 1);
  assert.equal(typographyRevision(second.window), secondVersion);
  assert.equal(typographyRevision(), globalVersion);
  assert.equal(acceptsTypographyMeasurement(ticket, "草稿", 800, second.window), true);
  assert.deepEqual(global.root.dataset, beforeGlobal);
  second.window.innerWidth = 400; second.window.dispatchEvent(new Event("resize")); second.flush();
  assert.equal(acceptsTypographyMeasurement(ticket, "草稿", 800, second.window), false);
  assert.equal(firstMeasurements, 2); assert.equal(secondMeasurements, 2); assert.equal(globalMeasurements, 0);
});
test("同窗口传入独立字号 store 时使用该实例而非 singleton", t => {
  const previous = { window: globalThis.window, document: globalThis.document, getComputedStyle: globalThis.getComputedStyle };
  t.after(() => { for (const [key, value] of Object.entries(previous)) { if (value === undefined) delete globalThis[key]; else globalThis[key] = value; } });
  const surface = new EventTarget(), document = new EventTarget(), root = { dataset: {}, lang: "en", style: documentStyle() };
  Object.assign(document, { documentElement: root });
  Object.assign(surface, { document, innerWidth: 800, innerHeight: 600, getComputedStyle: () => ({}), matchMedia: () => Object.assign(new EventTarget(), { matches: false }) });
  Object.assign(globalThis, { window: surface, document, getComputedStyle: surface.getComputedStyle });
  const store = createAppearancePreferences({ read: () => undefined, subscribe: () => () => {} });
  const typography = createTypographyPreferences({ read: () => ({ text_size: "large" }), subscribe: () => () => {} });
  t.after(store.destroy); t.after(typography.destroy);
  const runtime = createDocumentAppearance(surface, store, typography); t.after(runtime.destroy);
  assert.equal(root.dataset.textSize, "large");
  assert.equal(runtime.getSnapshot().textSize, "large");
});
test("布局版本独立失效迟到测量，纯绘制不重测；同提交混合变化只重测一次", t => {
  const calls = [];
  const stop = subscribeTypographyMeasurements(() => calls.push("measure")); t.after(stop);
  updatePresentationLayout("body-normal", "width-wide");
  const ticket = typographyMeasurement("草稿", 800), type = typographyRevision(), layout = layoutRevision();
  assert.equal(acceptsTypographyMeasurement(ticket, "草稿", 800), true);
  updatePresentationLayout("body-normal", "width-narrow");
  assert.equal(typographyRevision(), type); assert.equal(layoutRevision(), layout + 1);
  assert.equal(acceptsTypographyMeasurement(ticket, "草稿", 800), false);
  const count = calls.length; updatePresentationLayout("body-normal", "width-narrow", () => calls.push("paint"));
  assert.deepEqual(calls.slice(count), ["paint"]);
  const before = calls.filter(value => value === "measure").length;
  updatePresentationLayout("body-large", "width-wide");
  assert.equal(calls.filter(value => value === "measure").length, before + 1);
});
test("Desktop 外观快照、独立事件和组 patch 设置桥不改变旧 Windows 协议", async t => {
  const surface = new EventTarget(); Object.assign(surface, { spoolDesktop: true, spoolDesktopAppearancePreferences: { preferences: defaultAppearanceInput().preferences, sequence: 7 } });
  assert.equal(desktopAppearancePreferences(surface).sequence, 7);
  let notifications = 0; const stop = subscribeDesktopAppearancePreferences(() => notifications++, surface);
  surface.dispatchEvent(new Event("spool:appearance")); assert.equal(notifications, 0);
  surface.dispatchEvent(new Event("spool:appearance-preferences-changed")); assert.equal(notifications, 1);
  stop(); surface.dispatchEvent(new Event("spool:appearance-preferences-changed")); assert.equal(notifications, 1);
  surface.spoolDesktopAppearancePreferences.sequence = -1; assert.equal(desktopAppearancePreferences(surface), undefined);
  surface.spoolDesktop = false; assert.equal(desktopAppearancePreferences(surface), undefined);
  const previous = globalThis.mygo; t.after(() => { globalThis.mygo = previous; });
  const calls = []; globalThis.mygo = { on: () => () => {}, call: async (...args) => { calls.push(args); return {}; } };
  await settingsCall("Appearance"); await settingsCall("UpdateAppearance", "reading", { reading_font: "serif" }); await settingsCall("ResetAppearance", "reading");
  assert.deepEqual(calls, [["DesktopSettings.Appearance"], ["DesktopSettings.UpdateAppearance", "reading", { reading_font: "serif" }], ["DesktopSettings.ResetAppearance", "reading"]]);
});
