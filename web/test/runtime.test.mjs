import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import vm from "node:vm";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  isDesktopChat,
  isLocalDesktopChat,
  desktopSettingsPath,
  desktopLocale,
  desktopTheme,
  subscribeDesktopLocale,
  subscribeDesktopTheme,
  desktopUpdateAvailable,
  subscribeDesktopUpdates,
  chatPreferences,
  takeDesktopNotification,
  subscribeDesktopNotifications,
  desktopFileAccessURL,
  subscribeDesktopFileAccess,
  subscribeDesktopDownload,
  desktopDownloadScope,
  desktopDownloadRequest,
  cancelDesktopDownload,
  notifyDesktopSessionChanged,
  notifyDesktopViewChanged,
  selectDesktopServer,
  reportDesktopRenderFailure,
  notifyDesktopServerHeartbeat,
  subscribeDesktopServerRecovery,
} from "../.test-build/runtime.js";
import { resolveLanguage, resolveTheme } from "../.test-build/preferences.js";
import { DesktopSettingsLink, ChatSettingsControl, ServerSettingsControl } from "../.test-build/components/web/src/desktop-settings.js";

test("render diagnostics are native-only bounded hints without exception messages", () => {
  const calls = [];
  const location = { assign: value => calls.push(value) };
  reportDesktopRenderFailure("TypeError", "at App", true, { location });
  assert.deepEqual(calls, []);
  reportDesktopRenderFailure("TypeError", "x".repeat(3000), true, { spoolDesktop: true, location });
  const url = new URL(calls[0], "https://loopback.test");
  assert.equal(url.pathname, "/__desktop/render-error");
  assert.equal(url.searchParams.get("name"), "TypeError");
  assert.equal(url.searchParams.get("fatal"), "true");
  assert.equal(url.searchParams.get("components").length, 2048);
  reportDesktopRenderFailure("arbitrary message with spaces", "at Markdown", false, { spoolDesktop: true, location });
  assert.equal(new URL(calls[1], "https://loopback.test").searchParams.get("name"), "Error");
});

test("native connection recovery crosses the preload bridge without changing the selected server", async () => {
  const source = await readFile(new URL("../../cmd/desktop/window_chrome.go", import.meta.url), "utf8");
  const script = source.match(/const desktopWindowPreload = `([\s\S]*?)`/)[1];
  const callbacks = new Map(), listeners = new Map(), navigations = [];
  const surface = {
    spoolDesktop: true,
    mygo: { on: (name, receive) => callbacks.set(name, receive) },
    location: { assign: value => navigations.push(value) },
    addEventListener: (name, receive) => listeners.set(name, receive),
    removeEventListener: name => listeners.delete(name),
    dispatchEvent: event => listeners.get(event.type)?.(event),
  };
  // The preload also initializes appearance, chrome and notification callbacks.
  vm.runInNewContext(script, { window: surface, Event, CustomEvent, document: {
    addEventListener() {}, documentElement: { style: { setProperty() {} } },
  } });
  let recovered = 0;
  const off = subscribeDesktopServerRecovery(() => recovered++, surface);
  callbacks.get("spool:server-recover")(true);
  assert.equal(recovered, 1);
  notifyDesktopServerHeartbeat(surface);
  assert.deepEqual(navigations, ["/__desktop/server-heartbeat"]);
  off(); callbacks.get("spool:server-recover")(true);
  assert.equal(recovered, 1);
});

test("desktop presentation requires the explicit preload flag, not a query or generic MyGo runtime", () => {
  assert.equal(isDesktopChat({ spoolDesktop: true }), true);
  for (const surface of [null, {}, { spoolDesktop: "true" }, { spoolDesktop: false }, { mygo: {} }, { location: { search: "?desktop=true" } }]) {
    assert.equal(isDesktopChat(surface), false);
  }
});

test("only the local desktop page uses native session notifications", () => {
  assert.equal(isLocalDesktopChat({}), false);
  assert.equal(isLocalDesktopChat({ spoolDesktop: true }), true);
  const location = { pathname: `/web/${"a".repeat(52)}/` };
  assert.equal(isLocalDesktopChat({ location }), false);
  for (const selected of [undefined, "local", "remote-1234"]) {
    const surface = { spoolDesktop: true, spoolServers: { entries: [], selected } };
    assert.equal(isLocalDesktopChat(surface), true);
    assert.equal(isLocalDesktopChat({ ...surface, location }), false);
  }
});

test("desktop session changes send only a refresh hint, without an account or credentials", async () => {
  const calls = [];
  const location = { assign: (...args) => { calls.push(args); } };
  for (const surface of [null, {}, { location }, { spoolDesktop: true }, { spoolDesktop: true, location: {} }]) {
    await notifyDesktopSessionChanged(surface);
  }
  assert.deepEqual(calls, []);
  await notifyDesktopSessionChanged({ spoolDesktop: true, location });
  assert.deepEqual(calls, [["/__desktop/session-changed"]]);
  await assert.rejects(notifyDesktopSessionChanged({
    spoolDesktop: true,
    location: { assign: () => { throw new Error("page unavailable"); } },
  }), /page unavailable/);
});

test("desktop viewed-session hints distinguish navigation from account changes", async () => {
  const calls = [];
  const location = { assign: (target) => calls.push(target) };
  const surface = { spoolDesktop: true, spoolServerNavigationAck: true, location };
  await notifyDesktopViewChanged("chat-12345678", false, surface);
  await notifyDesktopViewChanged("", false, surface);
  await notifyDesktopViewChanged("chat-12345678", true, surface);
  await notifyDesktopViewChanged("", true, surface);
  assert.deepEqual(calls, [
    "/__desktop/view?chat=chat-12345678", "/__desktop/view?chat=",
    "/__desktop/view?chat=chat-12345678&session=changed", "/__desktop/view?chat=&session=changed",
  ]);
  for (const chat of ["short", "chat-12345678&user=someone", "/api/me"]) await notifyDesktopViewChanged(chat, true, surface);
  await notifyDesktopViewChanged("chat-12345678", false, { location });
  assert.equal(calls.length, 4, "invalid IDs or browser surfaces must not navigate");
});

test("interrupted desktop view hints retry independently until acknowledged or pagehide", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const calls = [];
  const surface = Object.assign(new EventTarget(), {
    spoolDesktop: true,
    spoolServerNavigationAck: true,
    spoolDesktopViewAck: true,
    location: { assign: (path) => calls.push(path) },
  });
  const acknowledge = (detail) => surface.dispatchEvent(new CustomEvent(
    "spool:server-navigation-ack", { detail },
  ));
  t.after(() => surface.dispatchEvent(new Event("pagehide")));

  const chat = "chat-12345678";
  await notifyDesktopViewChanged(chat, true, surface);
  const first = calls.at(-1);
  await notifyDesktopViewChanged("", false, surface);
  const hidden = calls.at(-1);
  const hiddenParams = new URL(hidden, "http://localhost").searchParams;
  assert.equal(hiddenParams.get("chat"), "");
  assert.equal(hiddenParams.get("session"), "changed");
  acknowledge(first);
  selectDesktopServer("remote-1234", surface);
  const server = calls.at(-1);
  t.mock.timers.tick(150);
  assert.deepEqual(calls, [first, hidden, server, server, hidden]);
  acknowledge(hidden);
  acknowledge(server);
  t.mock.timers.tick(300);
  assert.equal(calls.length, 5);

  await notifyDesktopViewChanged(chat, false, surface);
  const shown = calls.at(-1);
  assert.equal(new URL(shown, "http://localhost").searchParams.has("session"), false);
  await notifyDesktopViewChanged("", false, surface);
  const hiddenAgain = calls.at(-1);
  await notifyDesktopViewChanged(chat, false, surface);
  const shownAgain = calls.at(-1);
  assert.notEqual(shownAgain, shown, "a second visit must have a distinct revision");
  acknowledge(shown);
  acknowledge(hiddenAgain);
  t.mock.timers.tick(150);
  assert.deepEqual(calls.slice(5), [shown, hiddenAgain, shownAgain, shownAgain]);
  surface.dispatchEvent(new Event("pagehide"));
  t.mock.timers.tick(500);
  assert.equal(calls.length, 9);
});

test("attachment access links preserve the exact file and only appear on macOS desktop", () => {
  const chat = "chat-12345678", path = "/Users/example/合同 & notes.docx";
  const native = { spoolDesktop: true, mygo: { platform: "darwin" } };
  const link = new URL(desktopFileAccessURL(chat, path, native), "http://127.0.0.1:8787/");
  assert.equal(link.pathname, "/__desktop/file-access");
  assert.equal(link.searchParams.get("chat"), chat);
  assert.equal(link.searchParams.get("path"), path);
  for (const surface of [{}, { mygo: native.mygo }, { spoolDesktop: true }, { spoolDesktop: true, mygo: { platform: "windows" } }]) {
    assert.equal(desktopFileAccessURL(chat, path, surface), undefined);
  }
  assert.equal(desktopFileAccessURL(undefined, path, native), undefined);
  assert.equal(desktopFileAccessURL(chat, "relative.docx", native), undefined);
});

test("attachment access results validate native event payloads and unsubscribe", () => {
  const events = new Map();
  const surface = {
    spoolDesktop: true,
    addEventListener: (name, listener) => events.set(name, listener),
    removeEventListener: (name) => events.delete(name),
  };
  const received = [];
  const off = subscribeDesktopFileAccess((result) => received.push(result), surface);
  const send = (detail) => events.get("spool:file-access-result")({ detail });
  for (const invalid of [null, {}, { chat_id: 7, path: "/file" }, { chat_id: "chat", path: "/file", error: {} }]) send(invalid);
  assert.equal(received.length, 0);
  const success = { chat_id: "chat-12345678", path: "/合同.docx" };
  send(success);
  send({ ...success, error: "Access denied" });
  assert.deepEqual(received, [success, { ...success, error: "Access denied" }]);
  off();
  assert.equal(events.size, 0);
  subscribeDesktopFileAccess(() => assert.fail("browser subscribed"), {})();
});

test("download request identities are opt-in and preserve file query parameters", () => {
  const url = "http://localhost/file?download=1&path=report.bin&workspace=%2Frepo";
  for (const surface of [{}, { spoolDesktop: true }, { spoolDesktop: true, spoolDownloadControls: true }]) {
    assert.equal(desktopDownloadScope(surface), undefined);
    assert.deepEqual(desktopDownloadRequest(url, surface), { url });
  }
  const native = { spoolDesktop: true, spoolDownloadControls: true, spoolDownloadScope: "A".repeat(26) };
  const first = desktopDownloadRequest(url, native), next = desktopDownloadRequest(url, native);
  assert.match(first.id, /^[A-Za-z0-9]{26}_[0-9a-f-]{36}$/);
  assert.notEqual(first.id, next.id, "same-file retries must have different identities");
  const target = new URL(first.url);
  assert.equal(target.searchParams.get("path"), "report.bin");
  assert.equal(target.searchParams.get("workspace"), "/repo");
  assert.equal(target.searchParams.get("download"), "1");
  assert.equal(target.searchParams.get("__desktop_download"), first.id);
});

test("download cancellation retries are independent and release listeners on acknowledgements, terminal results and pagehide", () => {
  const events = new EventTarget(), listeners = new Set(), paths = [];
  const native = { spoolDesktop: true, spoolDownloadControls: true, spoolDownloadScope: "A".repeat(26),
    location: { assign: value => paths.push(value) },
    addEventListener(name, fn) { listeners.add(fn); events.addEventListener(name, fn); },
    removeEventListener(name, fn) { listeners.delete(fn); events.removeEventListener(name, fn); },
  };
  const first = desktopDownloadRequest("http://localhost/file?download=1", native).id;
  const second = desktopDownloadRequest("http://localhost/file?download=1", native).id;
  cancelDesktopDownload(first, native);
  cancelDesktopDownload(second, native);
  assert.equal(paths.length, 2);
  assert.equal(new URL(paths[0], "http://localhost").searchParams.get("id"), first);
  assert.equal(listeners.size, 6);
  events.dispatchEvent(new CustomEvent("spool:server-navigation-ack", { detail: paths[0] }));
  assert.equal(listeners.size, 3, "one cancellation consumed another's subscription");
  events.dispatchEvent(new CustomEvent("spool:download", { detail: { id: first, url: "/file", state: "cancelled" } }));
  assert.equal(listeners.size, 3);
  events.dispatchEvent(new CustomEvent("spool:download", { detail: { id: second, url: "/file", state: "cancelled" } }));
  assert.equal(listeners.size, 0);
  cancelDesktopDownload(first, native);
  events.dispatchEvent(new Event("pagehide"));
  assert.equal(listeners.size, 0);
  cancelDesktopDownload(first.replace(/^A/, "B"), native);
  cancelDesktopDownload(first, { spoolDesktop: true });
  assert.equal(paths.length, 3, "another document or old host accepted controls");
});

test("native downloads cross the preload bridge, validate results and unsubscribe", async () => {
  const source = await readFile(new URL("../../cmd/desktop/window_chrome.go", import.meta.url), "utf8");
  const preload = source.match(/const desktopWindowPreload = `([\s\S]*?)`/)[1];
  const listeners = new Map();
  const surface = Object.assign(new EventTarget(), {
    mygo: { platform: "linux", on: (name, listener) => listeners.set(name, listener) },
  });
  vm.runInNewContext(preload, { window: surface, Event, CustomEvent });
  listeners.get("spool:download-scope")("A".repeat(26));
  assert.equal(surface.spoolDownloadScope, "A".repeat(26));
  listeners.get("spool:download-scope")("invalid scope");
  assert.equal(surface.spoolDownloadScope, "A".repeat(26));
  const received = [];
  const off = subscribeDesktopDownload(result => received.push(result), surface);
  const send = listeners.get("spool:download");
  assert.equal(typeof send, "function", "the native preload must forward download events");
  for (const invalid of [null, {}, { url: 7, state: "failed" }, { url: "/file", state: "saved" }, { url: "/file", state: "saved", path: "" }, { url: "/file", state: "failed", error: 7 }, { url: "/file", state: "downloading", received: -1 }, { url: "/file", state: "saved", path: "/Downloads/file", total: Infinity }, { url: "/file", state: "downloading", id: "bad/id" }]) send(invalid);
  assert.deepEqual(received, []);
  const results = [{ url: "/file", state: "downloading" }, { url: "/file", state: "saved", path: "/Downloads/报告 (2).pdf" }, { url: "/file", state: "failed", error: "disk full" }, { id: "A".repeat(26) + "_00000000-0000-0000-0000-000000000001", url: "", state: "cancelled", received: 0, total: 0 }];
  results.forEach(send);
  assert.deepEqual(received, results);
  off(); send(results[0]);
  assert.equal(received.length, results.length);
});

test("desktop notification navigation buffers cold clicks and consumes only native account-scoped targets", () => {
  const target = { url: "/?chat=chat-12345678", user: "user-12345678" };
  const surface = { spoolDesktop: true, spoolNotificationTarget: target };
  assert.deepEqual(takeDesktopNotification(surface), target);
  assert.equal(takeDesktopNotification(surface), null);
  for (const bad of [null, {}, { url: "https://evil.test/", user: target.user }, { url: target.url, user: "bad" }]) {
    assert.equal(takeDesktopNotification({ spoolDesktop: true, spoolNotificationTarget: bad }), null);
  }
  assert.equal(takeDesktopNotification({ spoolNotificationTarget: target }), null);
  let received = 0;
  const events = new Map();
  const native = {
    spoolDesktop: true,
    addEventListener: (key, listener) => events.set(key, listener),
    removeEventListener: (key) => events.delete(key),
  };
  const off = subscribeDesktopNotifications(() => received++, native);
  events.get("spool:notification-changed")();
  assert.equal(received, 1);
  off();
  assert.equal(events.size, 0);
});

test("native settings link is desktop-only, localized, and stays in the same page", (t) => {
  const render = () => renderToStaticMarkup(createElement(DesktopSettingsLink, {
    t: (key) => key === "Settings" ? "设置" : key,
    className: "test-settings",
  }));
  assert.equal(render(), "");
  globalThis.spoolDesktop = true;
  t.after(() => { delete globalThis.spoolDesktop; });
  const html = render();
  assert.match(html, /class="icon desktop-settings test-settings desktop-settings-labeled"/);
  assert.ok(html.includes(`href="${desktopSettingsPath}"`));
  assert.match(html, /aria-label="设置"/);
  assert.match(html, /<span>设置<\/span>/);
  assert.doesNotMatch(html, /target=|onclick=|window\.open/);
});

test("current server settings opens the account-scoped dialog without native navigation", () => {
  let opened = 0;
  const control = ServerSettingsControl({
    t: (key) => key === "Server settings" ? "服务器设置" : key,
    onSettings() { opened++; },
  });
  const html = renderToStaticMarkup(control);
  assert.match(html, /^<button[^>]*aria-label="服务器设置"/);
  assert.match(html, /lucide-settings/);
  assert.doesNotMatch(html, /href=/);
  control.props.onClick();
  assert.equal(opened, 1);
});

test("footer settings replaces appearance in desktop but preserves the browser control", (t) => {
  const render = () => renderToStaticMarkup(createElement(ChatSettingsControl, {
    t: (key) => key,
    onAppearance() { assert.fail("render must not open a dialog"); },
  }));
  const browser = render();
  assert.match(browser, /^<button[^>]*aria-label="Appearance and language"/);
  assert.match(browser, /lucide-palette/);
  assert.doesNotMatch(browser, /href=/);
  globalThis.spoolDesktop = true;
  const originalLocation = Object.getOwnPropertyDescriptor(globalThis, "location");
  t.after(() => {
    delete globalThis.spoolDesktop;
    if (originalLocation) Object.defineProperty(globalThis, "location", originalLocation);
    else delete globalThis.location;
  });
  Object.defineProperty(globalThis, "location", { configurable: true, value: { pathname: "/" } });
  const desktop = render();
  assert.ok(desktop.includes(`href="${desktopSettingsPath}"`));
  assert.match(desktop, /aria-label="Settings"/);
  assert.match(desktop, /lucide-settings"/);
  assert.doesNotMatch(desktop, /lucide-settings2/);
  assert.doesNotMatch(desktop, /<button|<span>|Appearance and language/);
  assert.doesNotMatch(desktop, /desktop-settings-labeled/);
  Object.defineProperty(globalThis, "location", { configurable: true, value: { pathname: `/web/${"a".repeat(52)}/` } });
  const remote = render();
  assert.match(remote, /lucide-settings2/);
  assert.ok(remote.includes(`href="${desktopSettingsPath}"`));
});

test("only local desktop settings marks updates with a localized dot", (t) => {
  const originalLocation = Object.getOwnPropertyDescriptor(globalThis, "location");
  t.after(() => {
    delete globalThis.spoolDesktop;
    delete globalThis.spoolUpdateAvailable;
    if (originalLocation) Object.defineProperty(globalThis, "location", originalLocation);
    else delete globalThis.location;
  });
  for (const desktop of [true, false]) {
    globalThis.spoolDesktop = desktop;
    for (const pathname of ["/", `/web/${"a".repeat(52)}/`]) {
      Object.defineProperty(globalThis, "location", { configurable: true, value: { pathname } });
      for (const available of [false, true, false]) {
        globalThis.spoolUpdateAvailable = available;
        const html = renderToStaticMarkup(createElement(ChatSettingsControl, {
          t: (key) => `translated:${key}`,
          onAppearance() {},
        }));
        const showIndicator = desktop && pathname === "/" && available;
        assert.equal(html.includes('class="update-indicator"'), showIndicator,
          `desktop=${desktop}, pathname=${pathname}, available=${available}`);
        if (showIndicator) assert.match(html, /role="img" aria-label="translated:Update available"/);
      }
    }
  }
});

test("desktop update availability follows native events and unsubscribes", () => {
  const listeners = new Map();
  const surface = {
    spoolDesktop: true,
    addEventListener(name, listener) { listeners.set(name, listener); },
    removeEventListener(name, listener) {
      if (listeners.get(name) === listener) listeners.delete(name);
    },
  };
  assert.equal(desktopUpdateAvailable(surface), false);
  const seen = [];
  const off = subscribeDesktopUpdates(() => seen.push(desktopUpdateAvailable(surface)), surface);
  for (const available of [true, false]) {
    surface.spoolUpdateAvailable = available;
    listeners.get("spool:update-changed")();
  }
  assert.deepEqual(seen, [true, false]);
  off();
  assert.equal(listeners.size, 0);
  for (const invalid of [null, {}, { spoolUpdateAvailable: true }, { spoolDesktop: true, spoolUpdateAvailable: "true" }]) {
    assert.equal(desktopUpdateAvailable(invalid), false);
    assert.doesNotThrow(() => subscribeDesktopUpdates(() => assert.fail("invalid surface subscribed"), invalid)());
  }
});

test("desktop locale starts with the native setting and updates through MyGo events", () => {
  const listeners = new Set();
  const runtime = {
    locale: "ja-JP",
    on(event, listener) {
      assert.equal(event, "mygo:locale");
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
  };
  const surface = { spoolDesktop: true, mygo: runtime };
  assert.equal(desktopLocale(surface), "ja");
  const seen = [];
  const off = subscribeDesktopLocale(() => seen.push(desktopLocale(surface)), surface);
  runtime.locale = "zh-Hans";
  for (const listener of listeners) listener();
  assert.deepEqual(seen, ["zh-CN"]);
  off();
  assert.equal(listeners.size, 0);
  assert.equal(desktopLocale({ mygo: runtime }), undefined);
  subscribeDesktopLocale(() => assert.fail("browser subscribed to native events"), { mygo: runtime })();
  assert.equal(listeners.size, 0);
  for (const mygo of [null, {}, { locale: "en" }, { locale: 7, on() {} }]) {
    const invalid = { spoolDesktop: true, mygo };
    assert.equal(desktopLocale(invalid), undefined);
    assert.doesNotThrow(() => subscribeDesktopLocale(() => {}, invalid)());
  }
});

test("embedded Windows appearance overrides stale media queries without affecting browsers", () => {
  const listeners = new Map();
  const surface = {
    spoolDesktop: true,
    addEventListener(name, listener) { listeners.set(name, listener); },
    removeEventListener(name, listener) {
      if (listeners.get(name) === listener) listeners.delete(name);
    },
  };
  assert.equal(desktopTheme(surface), undefined);
  const seen = [];
  const off = subscribeDesktopTheme(() => seen.push(desktopTheme(surface)), surface);
  surface.spoolDesktopTheme = "light";
  listeners.get("spool:appearance-changed")();
  surface.spoolDesktopTheme = "dark";
  listeners.get("spool:appearance-changed")();
  assert.deepEqual(seen, ["light", "dark"]);
  off();
  assert.equal(listeners.size, 0);
  surface.spoolDesktopTheme = "invalid";
  assert.equal(desktopTheme(surface), undefined);
  assert.equal(desktopTheme({ spoolDesktopTheme: "dark" }), undefined);
  subscribeDesktopTheme(() => assert.fail("browser subscribed to native theme"), { spoolDesktopTheme: "dark" })();
});

test("desktop ignores account and logged-out preferences while browser settings remain independent", () => {
  for (const theme of ["system", "dark", "light"]) {
    for (const language of ["system", "en", "zh-CN", "ja"]) {
      const account = { theme, language };
      const desktop = chatPreferences(account, "ja", { spoolDesktop: true });
      assert.deepEqual(desktop, { theme: "system", language: "ja" });
      assert.equal(resolveTheme(desktop.theme, true), "dark");
      assert.equal(resolveTheme(desktop.theme, false), "light");
      assert.equal(resolveLanguage(desktop.language, ["en-US"]), "ja");
      assert.equal(chatPreferences(account, "ja", {}), account);
      assert.deepEqual(account, { theme, language });
    }
  }
  assert.deepEqual(chatPreferences({ theme: "dark", language: "ja" }, undefined, { spoolDesktop: true }), {
    theme: "system", language: "system",
  });
});
