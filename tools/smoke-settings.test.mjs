import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import vm from "node:vm";

const smoke = await readFile(new URL("../cmd/desktop/smoke.go", import.meta.url), "utf8");
const helper = smoke.match(/const smokeSettingsReadyScript = `([^`]+)`/)?.[1];
assert.ok(helper, "native smoke must expose its actual settings readiness predicate");

function firstEntryFixture() {
  const selection = smoke.match(/const smokeSettingsSelectionScript = `([^`]+)`/)?.[1];
  const firstEntry = smoke.match(/const smokeSettingsFirstEntryScript = `([^`]+)`/)?.[1];
  assert.ok(selection);
  assert.ok(firstEntry);
  const state = {
    section: "Service",
    rect: { x: 18, y: 150, width: 207, height: 38 },
    background: "rgb(52, 52, 51)",
  };
  const callbacks = new Map();
  let nextFrame = 0;
  const cancelled = [];
  const selected = {
    get dataset() { return { section: state.section }; },
    getBoundingClientRect: () => ({ ...state.rect }),
  };
  const runtime = {
    document: {
      querySelector(selector) {
        assert.equal(selector, '.settings-nav-group [aria-current="page"]');
        return selected;
      },
    },
    getComputedStyle: () => ({ backgroundColor: state.background }),
    requestAnimationFrame(callback) {
      callbacks.set(++nextFrame, callback);
      return nextFrame;
    },
    cancelAnimationFrame(id) {
      cancelled.push(id);
      callbacks.delete(id);
    },
    setTimeout(callback, delay) {
      assert.equal(delay, 250);
      callback();
    },
  };
  runtime.window = runtime;
  const context = vm.createContext(runtime);
  return {
    state,
    cancelled,
    get frames() { return runtime.smokeSettingsFrames; },
    start: () => vm.runInContext(selection, context),
    finish: () => vm.runInContext(`(async () => {${firstEntry}})()`, context),
    frame() {
      const [id, callback] = callbacks.entries().next().value;
      callbacks.delete(id);
      callback();
    },
  };
}

test("first Settings entry compares preloaded and revealed layout when animation callbacks pause", async () => {
  const fixture = firstEntryFixture();
  fixture.start();
  assert.equal(fixture.frames.length, 1);
  // No animation callback fires while the system WebView is covered or inactive.
  await fixture.finish();
  assert.equal(fixture.frames.length, 2);
  assert.equal(fixture.frames[0], fixture.frames[1]);
  assert.deepEqual(fixture.cancelled, [1]);
});

test("first Settings entry still rejects selection, geometry and appearance changes without animation callbacks", async () => {
  for (const change of [
    (state) => { state.section = "People"; },
    (state) => { state.rect.width = 176; },
    (state) => { state.background = "rgb(255, 255, 255)"; },
  ]) {
    const fixture = firstEntryFixture();
    fixture.start();
    change(fixture.state);
    await assert.rejects(fixture.finish(), /Settings selection changed during first entry/);
    assert.equal(fixture.frames.length, 2);
    assert.deepEqual(fixture.cancelled, [1]);
  }
});

test("first Settings entry keeps intermediate animation samples even when the final layout recovers", async () => {
  const fixture = firstEntryFixture();
  fixture.start();
  fixture.state.rect.width = 176;
  fixture.frame();
  fixture.state.rect.width = 207;
  await assert.rejects(fixture.finish(), /Settings selection changed during first entry/);
  assert.equal(fixture.frames.length, 3);
  assert.equal(fixture.frames[0], fixture.frames[2]);
  assert.deepEqual(fixture.cancelled, [2]);
});

test("first Settings entry requires Service to be selected before revealing the page", () => {
  const fixture = firstEntryFixture();
  fixture.state.section = "People";
  assert.throws(fixture.start, /Service must be selected before Settings is shown/);
});

test("smoke blur delivers one React focusout with active, occluded or partial native event delivery", () => {
  const script = smoke.match(/const smokeInputBlurScript = `([^`]+)`/)?.[1];
  assert.ok(script);
  for (const nativeEvents of [["blur", "focusout"], [], ["blur"], ["focusout"]]) {
    const input = new EventTarget();
    const events = [];
    let blurCalls = 0;
    input.blur = () => {
      blurCalls++;
      for (const type of nativeEvents) input.dispatchEvent(new Event(type, {bubbles: type === "focusout"}));
    };
    for (const type of ["blur", "focusout"]) input.addEventListener(type, event => events.push({type: event.type, bubbles: event.bubbles}));
    const window = {};
    vm.runInNewContext(script, {window, FocusEvent: Event});
    window.smokeBlurInput(input);
    assert.equal(blurCalls, 1);
    assert.equal(events.filter(event => event.type === "blur").length, 1);
    assert.deepEqual(events.filter(event => event.type === "focusout"), [{type: "focusout", bubbles: true}]);
    if (nativeEvents.length === 0) assert.deepEqual(events.map(event => event.type), ["blur", "focusout"]);
  }
});

test("visual smoke settles finite transitions without stopping ongoing activity", () => {
  const script = smoke.match(/const smokeFinishAnimationsScript = `([^`]+)`/)?.[1];
  assert.ok(script);
  const animations = [
    {playState: "running", endTime: 120},
    {playState: "paused", endTime: 200},
    {playState: "finished", endTime: 120},
    {playState: "running", endTime: Infinity},
    {playState: "running"},
  ].map(state => ({
    playState: state.playState,
    ...(state.endTime !== undefined ? {effect: {getComputedTiming: () => ({endTime: state.endTime})}} : {}),
    finishes: 0,
    finish() { this.finishes++; },
  }));
  const window = {};
  vm.runInNewContext(script, {window, document: {getAnimations: () => animations}});
  window.smokeFinishAnimations();
  assert.deepEqual(animations.map(animation => animation.finishes), [1, 1, 0, 0, 0]);
});

test("preloaded settings accepts DPI rounding while requiring its full viewport and loaded data", () => {
  const script = smoke.match(
    /const smokePreloadedSettingsViewportScript = `([^`]+)`/,
  )?.[1];
  assert.ok(script);
  const fixture = {
    innerWidth: 1028,
    innerHeight: 749,
    sidebar: 210,
    loaded: true,
  };
  const check = vm.runInNewContext(`(${script})`, {
    get innerWidth() {
      return fixture.innerWidth;
    },
    get innerHeight() {
      return fixture.innerHeight;
    },
    document: {
      querySelector(selector) {
        if (selector === ".settings-sidebar")
          return { getBoundingClientRect: () => ({ width: fixture.sidebar }) };
        if (selector === '[data-page="Service"] input')
          return fixture.loaded ? {} : null;
        throw new Error(selector);
      },
    },
  });
  for (const [width, height] of [
    [1028, 749],
    [1028, 750],
    [1027, 748],
  ]) {
    assert.equal(check(width, height).ready, true);
  }
  for (const [width, height] of [
    [1028, 760],
    [1280, 860],
    [0, 0],
  ]) {
    const result = check(width, height);
    assert.equal(result.ready, false);
    assert.equal(result.checks.viewport, false);
    assert.deepEqual(Array.from(result.expected), [width, height]);
  }
  fixture.loaded = false;
  assert.equal(check(1028, 749).checks.data, false);
  assert.equal(check(1028, 749).ready, false);
  fixture.loaded = true;
  fixture.sidebar = 0;
  assert.equal(check(1028, 749).checks.sidebar, false);
  assert.equal(check(1028, 749).ready, false);
  fixture.sidebar = 210;
  fixture.innerWidth = fixture.innerHeight = 0;
  assert.equal(check(1028, 749).ready, false);
});

function fixture() {
  const outer = { disabled: false };
  const pages = new Map();
  for (const section of ["People", "Projects", "Agents"]) {
    const controls = { disabled: false };
    const back = { disabled: false };
    controls.matches = (selector) => {
      assert.equal(selector, ":disabled");
      return controls.disabled || outer.disabled;
    };
    back.matches = (selector) => {
      assert.equal(selector, ":disabled");
      return back.disabled || controls.matches(selector);
    };
    pages.set(section, {
      hidden: false,
      controls,
      back,
      querySelector(selector) {
        if (selector === ".settings-page-controls") return this.controls;
        if (selector === ".settings-back") return this.back;
        return null;
      },
    });
  }
  const window = {};
  vm.runInNewContext(helper, {
    window,
    document: {
      querySelector(selector) {
        const section = selector.match(/^\[data-page="([^"]+)"\]$/)?.[1];
        return pages.get(section) ?? null;
      },
    },
  });
  return { outer, pages, ready: window.smokeSettingsReady };
}

test("persisted settings do not make Back ready before the page save acknowledgement", () => {
  for (const section of ["People", "Projects", "Agents"]) {
    const { outer, pages, ready } = fixture();
    const page = pages.get(section);
    assert.equal(ready(section, ".settings-back"), true);
    page.controls.disabled = true;
    // Saving has reached native storage, but React still awaits the bridge reply.
    assert.equal(outer.disabled, false);
    assert.equal(page.back.disabled, false);
    assert.equal(ready(section), false);
    assert.equal(ready(section, ".settings-back"), false);
    page.controls.disabled = false;
    assert.equal(ready(section, ".settings-back"), true);
  }
});

test("readiness checks missing, hidden and effectively disabled controls without blocking other pages", () => {
  const { outer, pages, ready } = fixture();
  const people = pages.get("People");
  assert.equal(ready("Missing"), false);
  assert.equal(ready("People", ".missing-button"), false);
  people.hidden = true;
  assert.equal(ready("People"), false);
  people.hidden = false;
  people.back.disabled = true;
  assert.equal(ready("People"), true);
  assert.equal(ready("People", ".settings-back"), false);
  people.back.disabled = false;
  people.controls.disabled = true;
  assert.equal(ready("People"), false);
  assert.equal(ready("Projects", ".settings-back"), true);
  people.controls = null;
  assert.equal(ready("People"), false);
  outer.disabled = true;
  assert.equal(ready("Projects", ".settings-back"), false);
});
