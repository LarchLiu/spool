import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import vm from "node:vm";

const smoke = await readFile(new URL("../cmd/desktop/smoke.go", import.meta.url), "utf8");
const relaySmoke = await readFile(new URL("../cmd/desktop/relay_smoke.go", import.meta.url), "utf8");
const notificationSmoke = await readFile(new URL("../cmd/desktop/notifications_smoke.go", import.meta.url), "utf8");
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

function actualScript(source, name) {
  const script = source.match(new RegExp(`const ${name} = \x60([^\x60]+)\x60`))?.[1];
  assert.ok(script, `load the actual native ${name} probe`);
  return script;
}

function agentListFixture(backends = ["codex", "claude", "acp:antigravity"]) {
  const state = { backends: [...backends], hidden: false, busy: false, editor: false, clicked: [] };
  const row = id => ({
    dataset: { entityId: id },
    icons: [{ innerHTML: `<svg>${id}</svg>` }],
    querySelector(selector) { assert.equal(selector, ".agent-icon"); return this.icons[0] ?? null; },
    querySelectorAll(selector) { assert.equal(selector, ".agent-icon"); return this.icons; },
    click() { state.clicked.push(this.dataset.entityId); },
  });
  state.rows = backends.map(row);
  const runtime = {
    mygo: { async call(method) {
      assert.equal(method, "DesktopSettings.Snapshot");
      return { agents: state.backends.map(backend => ({ backend })) };
    } },
    smokeSettingsReady(section) { assert.equal(section, "Agents"); return !state.hidden && !state.busy; },
    document: {
      querySelector(selector) {
        if (selector === '[data-page="Agents"]') return { querySelector: () => state.editor ? {} : null };
        assert.equal(selector, '[data-page="Agents"] .settings-list-item[data-entity-id="codex"]');
        return state.rows.find(row => row.dataset.entityId === "codex") ?? null;
      },
      querySelectorAll(selector) {
        assert.equal(selector, '[data-page="Agents"] .settings-list-item');
        return state.rows;
      },
    },
  };
  runtime.window = runtime;
  const context = vm.createContext(runtime);
  return {
    state, row,
    check: () => vm.runInContext(`(async () => {${actualScript(smoke, "smokeAgentsListScript")}})()`, context),
    select: () => vm.runInContext(`(() => {${actualScript(smoke, "smokeSelectCodexScript")}})()`, context),
  };
}

test("native agent lists follow snapshot identities for two, three or more agents in any order", async () => {
  for (const backends of [
    ["codex", "claude"],
    ["codex", "claude", "acp:antigravity"],
    ["codex", "claude", "acp:antigravity", "future-agent"],
  ]) {
    const fixture = agentListFixture(backends);
    fixture.state.rows.reverse();
    assert.equal((await fixture.check()).ready, true);
    fixture.state.backends.reverse();
    assert.equal((await fixture.check()).ready, true);
  }
});

test("native agent lists reject missing, duplicate and unexpected identities even at the expected count", async () => {
  for (const change of [
    fixture => fixture.state.rows.pop(),
    fixture => { fixture.state.rows[2] = fixture.row("unexpected"); },
    fixture => { fixture.state.rows[2] = fixture.row("codex"); },
    fixture => fixture.state.rows.push(fixture.row("unexpected")),
  ]) {
    const fixture = agentListFixture();
    change(fixture);
    const result = await fixture.check();
    assert.equal(result.ready, false);
    assert.equal(result.checks.identities, false);
  }
});

test("native agent editing preserves the original registry identities rather than accepting a changed snapshot", async () => {
  const fixture = agentListFixture();
  assert.equal((await fixture.check()).ready, true);
  fixture.state.backends[2] = "unexpected";
  fixture.state.rows[2] = fixture.row("unexpected");
  const result = await fixture.check();
  assert.equal(result.ready, false);
  assert.equal(result.checks.registry, false);
  assert.deepEqual(Array.from(result.expected), ["codex", "claude", "acp:antigravity"]);
});

test("native agent lists require usable icons, distinct native icons and an idle overview", async () => {
  for (const [check, change] of [
    ["icons", fixture => { fixture.state.rows[2].icons = []; }],
    ["icons", fixture => { fixture.state.rows[2].icons[0].innerHTML = " "; }],
    ["icons", fixture => { fixture.state.rows[2].icons.push({ innerHTML: "duplicate" }); }],
    ["nativeIcons", fixture => { fixture.state.rows[1].icons[0].innerHTML = fixture.state.rows[0].icons[0].innerHTML; }],
    ["idle", fixture => { fixture.state.hidden = true; }],
    ["idle", fixture => { fixture.state.busy = true; }],
    ["list", fixture => { fixture.state.editor = true; }],
  ]) {
    const fixture = agentListFixture();
    change(fixture);
    const result = await fixture.check();
    assert.equal(result.ready, false, check);
    assert.equal(result.checks[check], false, check);
  }
});

test("native agent editing selects Codex by backend even when Codex is not first", () => {
  const fixture = agentListFixture(["acp:antigravity", "claude", "codex"]);
  fixture.select();
  assert.deepEqual(fixture.state.clicked, ["codex"]);
  fixture.state.rows.pop();
  assert.throws(fixture.select, /Codex is missing/);
});

function relayInlineFixture() {
  const state = { idle: true, text: "已连接", registration: false, sameRow: true, missingStatus: false, missingToggle: false,
    statusBounds: { left: 10, right: 90, top: 20, bottom: 40, width: 80, height: 20 },
    toggleBounds: { left: 98, right: 138, top: 20, bottom: 40, width: 40, height: 20 } };
  const row = {};
  const status = { get textContent() { return state.text; }, getBoundingClientRect: () => state.statusBounds,
    closest: () => state.sameRow ? row : null };
  const toggle = { getBoundingClientRect: () => state.toggleBounds, closest: () => row };
  const runtime = {
    smokeSettingsReady(section) { assert.equal(section, "Service"); return state.idle; },
    document: {
      visibilityState: "hidden", documentElement: { lang: "zh-CN" },
      querySelector(selector) {
        if (selector === '[aria-label="中继状态"]') return state.missingStatus ? null : status;
        if (selector === '[role="switch"][aria-label="启用 Spool 中继"]') return state.missingToggle ? null : toggle;
        assert.equal(selector, 'input[aria-label="中继注册令牌"]');
        return state.registration ? {} : null;
      },
    },
    mygo: { call() { throw new Error("DOM presentation must not wait for another bridge snapshot"); } },
  };
  return { state, check: () => vm.runInNewContext(`(() => {${actualScript(relaySmoke, "smokeRelayInlineScript")}})()`, runtime) };
}

test("native Relay presentation confirms visible connected controls without depending on background polling", () => {
  const fixture = relayInlineFixture();
  assert.equal(fixture.check().ready, true);
  assert.equal(fixture.check().visibility, "hidden");
  fixture.state.text = "正在连接";
  assert.equal(fixture.check().checks.connected, false);
  // 模拟现有 section 刷新将 connected 快照交给 React。
  fixture.state.text = "已连接";
  assert.equal(fixture.check().ready, true);
});

test("native Relay presentation diagnoses each condition and rejects hidden zero rectangles", () => {
  for (const [check, change] of [
    ["idle", state => { state.idle = false; }],
    ["connected", state => { state.text = "正在连接"; }],
    ["sameRow", state => { state.sameRow = false; }],
    ["leftOfToggle", state => { state.statusBounds.right = 99; }],
    ["registrationGone", state => { state.registration = true; }],
    ["visible", state => { state.statusBounds.width = 0; }],
    ["visible", state => { state.toggleBounds.height = 0; }],
    ["visible", state => { state.missingStatus = true; }],
    ["visible", state => { state.missingToggle = true; }],
    ["visible", state => {
      state.statusBounds = state.toggleBounds = { left: 0, right: 0, top: 0, bottom: 0, width: 0, height: 0 };
    }],
  ]) {
    const fixture = relayInlineFixture();
    change(fixture.state);
    const result = fixture.check();
    assert.equal(result.ready, false, check);
    assert.equal(result.checks[check], false, check);
    assert.equal(result.text, fixture.state.missingStatus ? "" : fixture.state.text);
    assert.equal(result.statusBounds?.right ?? null, fixture.state.missingStatus ? null : fixture.state.statusBounds.right);
  }
});

test("native notification settings select the translated notification toggle, not the first startup switch", async () => {
  for (const label of ["Enable notifications", "启用通知", "通知を有効にする"]) {
    const state = { checked: "true", idle: true, missing: false, persisted: true };
    const selector = '[role="switch"][aria-label=' + JSON.stringify(label) + ']';
    const runtime = {
      mygo: { async call(method) {
        assert.equal(method, "DesktopSettings.Snapshot");
        return { notifications_enabled: state.persisted };
      } },
      smokeSettingsReady(section, actual) {
        assert.equal(section, "Appearance");
        assert.equal(actual, selector);
        return state.idle;
      },
      document: { querySelector(actual) {
        if (actual === '[data-page="Appearance"] [role="switch"]') return { getAttribute: () => "false" };
        assert.equal(actual, '[data-page="Appearance"] ' + selector);
        return state.missing ? null : { getAttribute: () => state.checked };
      } },
    };
    runtime.window = runtime;
    const script = actualScript(notificationSmoke, "smokeNotificationSettingsScript").replace("%q", JSON.stringify(label));
    const check = () => vm.runInNewContext(`(async () => {${script}})()`, runtime);
    assert.equal((await check()).ready, true);
    state.persisted = false;
    const unsaved = await check();
    assert.equal(unsaved.checks.enabled, true);
    assert.equal(unsaved.checks.persisted, false);
    assert.equal(unsaved.ready, false);
    state.persisted = true;
    assert.equal((await check()).ready, true);
    state.checked = "false";
    assert.equal((await check()).checks.enabled, false);
    state.checked = "true";
    state.idle = false;
    assert.equal((await check()).ready, false);
    state.idle = true;
    state.missing = true;
    assert.equal((await check()).ready, false);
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
