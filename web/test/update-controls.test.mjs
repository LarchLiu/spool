import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { UpdateCheckInterval } from "../.test-build/components/web/src/update-controls.js";
import {
  AppearanceDialog,
  ServerSettingsDialog,
} from "../.test-build/components/web/src/appearance-dialog.js";

const t = (key, values = {}) => key.replace(/\{([^}]+)\}/g, (_, name) => String(values[name] ?? `{${name}}`));
const intervals = [30, 60, 360, 720, 1440];

test("the update interval has exactly five choices and saves only a changed selection", () => {
  for (const value of intervals) {
    const changes = [];
    const props = { value, disabled: false, onChange: (next) => changes.push(next), t };
    const html = renderToStaticMarkup(createElement(UpdateCheckInterval, props));
    assert.match(html, /role="group" aria-label="Check interval"/);
    assert.equal((html.match(/<button/g) ?? []).length, 5);
    assert.equal((html.match(/aria-pressed="true"/g) ?? []).length, 1);
    for (const button of UpdateCheckInterval(props).props.children) button.props.onClick();
    assert.deepEqual(changes, intervals.filter((interval) => interval !== value));
  }
});

test("automatic checks can be disabled without losing the chosen interval", () => {
  const html = renderToStaticMarkup(createElement(UpdateCheckInterval, {
    value: 1440, disabled: true, onChange() {}, t,
  }));
  assert.equal((html.match(/disabled=""/g) ?? []).length, 5);
  assert.match(html, /aria-pressed="true"[^>]*>24 hours<\/button>/);
});

test("server settings show an available remote version beside the title", () => {
  const render = (serverVersion) => renderToStaticMarkup(createElement(ServerSettingsDialog, {
    serverName: "Office", accountName: "Test account", serverVersion, t, onClose() {}, children: null,
  }));
  assert.match(render("4.2.1"), /<h2 id="server-settings-title">Server settings <span class="server-version-title">v4\.2\.1<\/span><\/h2>/);
  assert.match(render(undefined), /<h2 id="server-settings-title">Server settings<\/h2>/);
  assert.match(render(""), /<h2 id="server-settings-title">Server settings<\/h2>/);
  assert.doesNotMatch(render("4.2.1"), /Server version/);
});

test("browser settings show the running version even while saving", () => {
  for (const saving of [true, false]) {
    const html = renderToStaticMarkup(createElement(AppearanceDialog, {
      preferences: { theme: "system", language: "en" },
      saving, version: "9.8.7", onChange() {}, onClose() {}, t,
    }));
    assert.match(html, /<span>Current version: 9\.8\.7<\/span>/);
  }
});
