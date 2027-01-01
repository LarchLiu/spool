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
const { DelegationPreferencesClient, defaultDelegationPreferences } =
  await server.ssrLoadModule("/src/delegation-preferences-client.ts");
const navigatorDescriptor = Object.getOwnPropertyDescriptor(
  globalThis,
  "navigator",
);
Object.defineProperty(globalThis, "navigator", {
  value: { languages: ["en"] },
  configurable: true,
});
test.after(() => {
  if (navigatorDescriptor)
    Object.defineProperty(globalThis, "navigator", navigatorDescriptor);
  else delete globalThis.navigator;
});
const { DelegationPreferencesSection, DelegationPreferencesSettings } =
  await server.ssrLoadModule("/src/delegation-preferences.tsx");
const { translator } = await server.ssrLoadModule("/src/i18n.ts");
const defaults = () => ({ ...defaultDelegationPreferences });
const deferred = () => {
  let resolve, reject;
  const promise = new Promise((yes, no) => {
    resolve = yes;
    reject = no;
  });
  return { promise, resolve, reject };
};
function elements(element, predicate) {
  if (!isValidElement(element)) return [];
  return [
    ...(predicate(element) ? [element] : []),
    ...Children.toArray(element.props.children).flatMap((child) =>
      elements(child, predicate),
    ),
  ];
}

test("shared Desktop/Web/PWA settings render server-scoped controls and an explicit local default", () => {
  const changes = [];
  const tree = DelegationPreferencesSection({
    state: {
      supported: true,
      loading: false,
      saving: false,
      preferences: defaults(),
      error: "",
    },
    t: (key) => key,
    onChange: (value) => changes.push(value),
    onRetry() {},
  });
  const html = renderToStaticMarkup(tree);
  assert.equal(elements(tree, (el) => el.props.role === "switch").length, 3);
  assert.equal((html.match(/aria-checked="false"/g) || []).length, 3);
  assert.match(html, /<h3[^>]*>Delegation and approvals<\/h3>/);
  for (const [locale, title] of [["en", "Delegation and approvals"], ["zh-CN", "委派与审批"], ["ja", "委任と承認"]]) {
    const localized = renderToStaticMarkup(DelegationPreferencesSection({ state: { supported: true, loading: false, saving: false, preferences: defaults(), error: "" }, t: translator(locale), onChange() {}, onRetry() {} }));
    assert.ok(localized.includes(`>${title}</h3>`), `${locale} renders the actual settings heading`);
    assert.equal((localized.match(/aria-checked="false"/g) || []).length, 3);
  }
  assert.match(html, /does not grant additional permissions/);
  assert.match(
    html,
    /Uncertain actions require human review; this is not blanket automatic approval/,
  );
  const radios = elements(tree, (el) => el.type === "input");
  assert.equal(radios[0].props.checked, true);
  assert.equal(radios[1].props.checked, false);
  radios[1].props.onChange();
  radios[0].props.onChange();
  assert.deepEqual(changes, [
    { include_remote: true },
    { include_remote: false },
  ]);
});

test("old servers and unauthenticated settings hide delegation automation", async () => {
  assert.equal(
    renderToStaticMarkup(
      createElement(DelegationPreferencesSection, {
        state: { supported: false },
        t: (key) => key,
      }),
    ),
    "",
  );
  assert.equal(
    renderToStaticMarkup(
      createElement(DelegationPreferencesSettings, {
        capability: true,
        userID: "",
        t: (key) => key,
      }),
    ),
    "",
  );
  const calls = [];
  const client = new DelegationPreferencesClient(async (...call) => {
    calls.push(call);
    return defaults();
  }, "Invalid response");
  await client.load();
  await client.save({ auto_delegate: true });
  client.reset(false);
  await client.load();
  await client.save({ include_remote: true });
  assert.deepEqual(calls, []);
});

test("reads full server values and sends only each edited field, including explicit false", async () => {
  const calls = [];
  let persisted = {
    auto_delegate: true,
    auto_send: true,
    parent_review: true,
    include_remote: true,
  };
  const client = new DelegationPreferencesClient(async (path, body) => {
    calls.push({ path, body });
    persisted = { ...persisted, ...body };
    return { ...persisted };
  }, "Invalid response");
  client.reset(true);
  await client.load();
  for (const field of Object.keys(defaults()))
    await client.save({ [field]: false });
  assert.equal(calls[0].path, "/delegation-preferences");
  assert.equal(calls[0].body, undefined);
  for (let index = 0; index < 4; index++)
    assert.deepEqual(calls[index + 1].body, {
      [Object.keys(defaults())[index]]: false,
    });
  assert.deepEqual(client.snapshot().preferences, defaults());
});

test("stale Desktop/Web/PWA clients never resend an authorization disabled by another device", async () => {
  let persisted = {
    auto_delegate: true,
    auto_send: true,
    parent_review: true,
    include_remote: true,
  };
  const calls = [];
  const request = async (_path, body) => {
    if (body) calls.push(body);
    persisted = { ...persisted, ...body };
    return { ...persisted };
  };
  const desktop = new DelegationPreferencesClient(request, "Invalid response");
  const web = new DelegationPreferencesClient(request, "Invalid response");
  desktop.reset(true);
  web.reset(true);
  await desktop.load();
  await web.load();
  await desktop.save({ auto_delegate: false, include_remote: false });
  assert.equal(web.snapshot().preferences.auto_delegate, true);
  assert.equal(web.snapshot().preferences.include_remote, true);
  await web.save({ auto_send: false });
  assert.deepEqual(calls, [
    { auto_delegate: false, include_remote: false },
    { auto_send: false },
  ]);
  assert.deepEqual(web.snapshot().preferences, {
    ...defaults(),
    parent_review: true,
  });
});

test("enabling an option omits untouched default fields and does not implicitly include remote servers", async () => {
  const calls = [];
  let persisted = defaults();
  const client = new DelegationPreferencesClient(async (_path, body) => {
    if (body) calls.push(body);
    persisted = { ...persisted, ...body };
    return { ...persisted };
  }, "Invalid response");
  client.reset(true);
  await client.load();
  await client.save({ auto_delegate: true });
  await client.save({ include_remote: true });
  assert.deepEqual(calls, [
    { auto_delegate: true },
    { include_remote: true },
  ]);
  assert.deepEqual(client.snapshot().preferences, {
    ...defaults(),
    auto_delegate: true,
    include_remote: true,
  });
});

test("failed and malformed saves retain persisted values and render an error", async () => {
  let mode = "read";
  const client = new DelegationPreferencesClient(async (_path, body) => {
    if (!body) return { ...defaults(), auto_delegate: true };
    if (mode === "fail") throw new Error("Save rejected");
    return { auto_delegate: false };
  }, "Invalid response");
  client.reset(true);
  await client.load();
  mode = "fail";
  await client.save({ auto_delegate: false });
  assert.equal(client.snapshot().preferences.auto_delegate, true);
  assert.equal(client.snapshot().error, "Save rejected");
  const html = renderToStaticMarkup(
    createElement(DelegationPreferencesSection, {
      state: client.snapshot(),
      t: (key) => key,
      onChange() {},
      onRetry() {},
    }),
  );
  assert.match(html, /aria-checked="true"/);
  assert.match(html, /role="alert">Save rejected/);
  mode = "malformed";
  await client.save({ auto_delegate: false });
  assert.equal(client.snapshot().preferences.auto_delegate, true);
  assert.equal(client.snapshot().error, "Invalid response");
});

test("pending saves keep old values, disable controls and do not send concurrent changes", async () => {
  const pending = deferred();
  let saves = 0;
  const client = new DelegationPreferencesClient(async (_path, body) => {
    if (!body) return defaults();
    saves++;
    return pending.promise;
  }, "Invalid response");
  client.reset(true);
  await client.load();
  const save = client.save({ auto_send: true });
  await client.save({ parent_review: true });
  assert.equal(saves, 1);
  assert.equal(client.snapshot().preferences.auto_send, false);
  const tree = DelegationPreferencesSection({
    state: client.snapshot(),
    t: (key) => key,
    onChange() {},
    onRetry() {},
  });
  for (const toggle of elements(tree, (el) => el.props.role === "switch"))
    assert.equal(toggle.props.disabled, true);
  pending.resolve({ ...defaults(), auto_send: true });
  await save;
  assert.equal(client.snapshot().preferences.auto_send, true);
});

test("account/server resets clear saved values and ignore late responses and failures", async () => {
  for (const operation of ["read", "save"])
    for (const outcome of ["success", "failure"]) {
      const pending = deferred();
      let signal;
      const client = new DelegationPreferencesClient(
        async (_path, body, current) => {
          signal = current;
          if (operation === "save" && !body)
            return { ...defaults(), auto_delegate: true };
          return pending.promise;
        },
        "Invalid response",
      );
      client.reset(true);
      if (operation === "save") await client.load();
      const request =
        operation === "read"
          ? client.load()
          : client.save({ auto_delegate: false });
      client.reset(true);
      assert.equal(signal.aborted, true);
      assert.equal(client.snapshot().preferences, undefined);
      if (outcome === "success")
        pending.resolve({ ...defaults(), include_remote: true });
      else pending.reject(new Error("Old server failed"));
      await request;
      assert.equal(client.snapshot().preferences, undefined);
      assert.equal(client.snapshot().error, "");
      assert.equal(client.snapshot().loading, false);
      assert.equal(client.snapshot().saving, false);
    }
});

test("rendered toggle disable actions preserve other options and explicitly emit false", () => {
  const changes = [];
  const tree = DelegationPreferencesSection({
    state: {
      supported: true,
      loading: false,
      saving: false,
      preferences: {
        auto_delegate: true,
        auto_send: true,
        parent_review: true,
        include_remote: false,
      },
      error: "",
    },
    t: (key) => key,
    onChange: (value) => changes.push(value),
    onRetry() {},
  });
  for (const button of elements(tree, (el) => el.props.role === "switch"))
    button.props.onClick();
  assert.deepEqual(changes, [
    { auto_delegate: false },
    { auto_send: false },
    { parent_review: false },
  ]);
});
