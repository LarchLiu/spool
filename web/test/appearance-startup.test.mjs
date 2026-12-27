import assert from "node:assert/strict";
import test from "node:test";
import { Children, createElement, isValidElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createTestViteServer } from "./vite-fixture.mjs";

const server = await createTestViteServer(test, {
  root: new URL("..", import.meta.url).pathname,
  configFile: false,
  logLevel: "silent",
  appType: "custom",
  server: { middlewareMode: true, watch: null, hmr: false },
  esbuild: { jsx: "automatic" },
});
const { AppearancePage } = await server.ssrLoadModule(
  "/src/settings-pages.tsx",
);
const { AppearanceDialog } = await server.ssrLoadModule(
  "/src/appearance-dialog.tsx",
);

function props(openAtLogin, run = async () => undefined) {
  return {
    data: {
      settings: { auto_start: true },
      preferences: { theme: "system", language: "en" },
      open_at_login: openAtLogin,
      notifications_enabled: false,
      notifications_supported: true,
    },
    run,
    t: (key) => key,
  };
}

function startupToggle(element) {
  if (!isValidElement(element)) return;
  if (element.props.label === "Open at login") return element;
  for (const child of Children.toArray(element.props.children)) {
    const found = startupToggle(child);
    if (found) return found;
  }
}

test("Desktop navigation labels Appearance as General without changing its section ID", async (t) => {
  for (const [name, value] of Object.entries({
    matchMedia: () => ({ matches: false }),
    navigator: { languages: ["zh-CN"] },
  })) {
    const descriptor = Object.getOwnPropertyDescriptor(globalThis, name);
    Object.defineProperty(globalThis, name, {
      value,
      configurable: true,
      writable: true,
    });
    t.after(() => {
      if (descriptor) Object.defineProperty(globalThis, name, descriptor);
      else delete globalThis[name];
    });
  }
  const { SettingsApp } = await server.ssrLoadModule("/src/settings-app.tsx");
  const html = renderToStaticMarkup(createElement(SettingsApp));
  assert.match(
    html,
    /data-section="Appearance"[^>]*>[\s\S]*?<span>通用<\/span>/,
  );
  assert.doesNotMatch(html, /<span>外观<\/span>/);
});

test("Desktop 正式设置默认显示个性化与主题库，不依赖 smoke 快照", () => {
  for (const enabled of [undefined, false, true, "true"]) {
    const current = props(false);
    if (enabled !== undefined) current.data.personalization_smoke = enabled;
    const html = renderToStaticMarkup(createElement(AppearancePage, current));
    assert.ok(html.includes('class="personalization-settings"'));
    assert.ok(html.includes('class="theme-library-panel"'));
  }
});

test("Desktop startup switch renders the actual system state", () => {
  for (const enabled of [false, true]) {
    const html = renderToStaticMarkup(
      createElement(AppearancePage, props(enabled)),
    );
    assert.match(
      html,
      new RegExp(
        `role="switch" aria-label="Open at login" aria-checked="${enabled}"`,
      ),
    );
    assert.match(
      html,
      /Start Spool automatically when you log in to your computer\./,
    );
    assert.doesNotMatch(html, /Start Spool service on application launch/);
  }
});

test("startup changes use a dedicated command including an explicit false", () => {
  const calls = [];
  for (const enabled of [false, true]) {
    const current = props(enabled, async (command) => {
      calls.push(command);
      return undefined;
    });
    const toggle = startupToggle(AppearancePage(current));
    assert.ok(toggle);
    toggle.props.onChange(!enabled);
    assert.equal(toggle.props.value, enabled);
    assert.equal(current.data.open_at_login, enabled);
    assert.equal(current.data.settings.auto_start, true);
  }
  assert.deepEqual(calls, [
    { kind: "save-open-at-login", enabled: true },
    { kind: "save-open-at-login", enabled: false },
  ]);
});

test("an unavailable startup field hides the option in older Desktop snapshots", () => {
  const html = renderToStaticMarkup(
    createElement(AppearancePage, props(undefined)),
  );
  assert.doesNotMatch(html, /Open at login|>Startup</);
});

test("startup loading state disables only the Open at login switch", () => {
  const current = props(false);
  current.data.open_at_login_loading = true;
  const toggle = startupToggle(AppearancePage(current));
  assert.ok(toggle);
  assert.equal(toggle.props.disabled, true);
  const html = renderToStaticMarkup(createElement(AppearancePage, current));
  assert.match(
    html,
    /role="switch" aria-label="Open at login" aria-checked="false" disabled=""/,
  );
  assert.match(
    html,
    /role="switch" aria-label="Enable notifications" aria-checked="false"(?! disabled)/,
  );
});

test("Web and PWA appearance settings do not offer Desktop startup", () => {
  const html = renderToStaticMarkup(
    createElement(AppearanceDialog, {
      preferences: { theme: "system", language: "en" },
      saving: false,
      version: "test",
      t: (key) => key,
      onChange() {},
      onClose() {},
    }),
  );
  assert.doesNotMatch(html, /Open at login|>Startup</);
  assert.match(html, /Appearance and language/);
  assert.ok(html.includes('class="personalization-settings"'));
  assert.ok(html.includes('class="theme-library-panel"'));
});
