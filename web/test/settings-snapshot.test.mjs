import assert from "node:assert/strict";
import test from "node:test";
import {
  shareSettingsSnapshot,
  settingsPageDataEqual,
  settingsCommandScope,
  isSettingsAction,
} from "../.test-build/settings-snapshot.js";
import { settingsSections } from "../.test-build/settings-client.js";

function snapshot() {
  return {
    settings: { proxy_enabled: true, use_system_proxy: false },
    status: {
      Running: true,
      RestartRequired: false,
      TSNet: { State: "Running", URL: "https://spool.test.ts.net" },
      Online: [],
    },
    users: [{ id: "person", nickname: "Person" }],
    projects: [{ id: "project", members: ["person"] }],
    library: [{ id: "mcp-one", kind: "mcp", name: "Tools", revision: "rev-one" }],
    agents: [{ backend: "codex", catalog: { models: [{ model: "test" }] } }],
    description_prompts: {
      project: { value: "Project prompt" },
      agent: { value: "Agent prompt" },
    },
    preferences: { theme: "system", language: "en" },
    updates: { Downloaded: 0 },
    update_preferences: { automatic_checks: true },
    notifications_enabled: true,
    notifications_supported: true,
    open_at_login: false,
  };
}

test("login startup changes disable only the Appearance scope", () => {
  const command = { kind: "save-open-at-login", enabled: false };
  assert.equal(settingsCommandScope(command), "Appearance");
  assert.equal(isSettingsAction(command), false);
});

test("identical polling DTOs keep the entire snapshot, arrays and drafts stable", () => {
  const previous = snapshot();
  const next = shareSettingsSnapshot(previous, structuredClone(previous));
  assert.equal(next, previous);
  for (const section of settingsSections)
    assert.equal(settingsPageDataEqual(section, previous, next), true, section);
});

test("Agent cached models invalidate Agents on insertion, change and removal", () => {
  let previous = snapshot();
  for (const models of [
    [{ value: "alpha", name: "Alpha" }],
    [{ value: "beta", name: "Beta" }],
    undefined,
  ]) {
    const incoming = structuredClone(previous);
    if (models) incoming.agents[0].cached_models = models;
    else delete incoming.agents[0].cached_models;
    const next = shareSettingsSnapshot(previous, incoming);
    assert.notEqual(next.agents, previous.agents);
    assert.equal(settingsPageDataEqual("Agents", previous, next), false);
    assert.equal(next.projects, previous.projects);
    assert.equal(next.users, previous.users);
    assert.equal(shareSettingsSnapshot(next, structuredClone(next)), next);
    previous = next;
  }
});

test("changed status shares unrelated nested references without mutating either input", () => {
  const previous = snapshot();
  const incoming = structuredClone(previous);
  incoming.updates.Downloaded = 100;
  const next = shareSettingsSnapshot(previous, incoming);
  assert.notEqual(next, previous);
  assert.notEqual(next.updates, previous.updates);
  assert.equal(previous.updates.Downloaded, 0);
  assert.equal(next.updates.Downloaded, 100);
  for (const key of [
    "settings",
    "status",
    "users",
    "projects",
    "agents",
    "preferences",
  ])
    assert.equal(next[key], previous[key]);
  assert.deepEqual(incoming, { ...previous, updates: { Downloaded: 100 } });
  for (const section of settingsSections)
    assert.equal(
      settingsPageDataEqual(section, previous, next),
      section !== "About",
      section,
    );
});

test("Agent model list does not depend on project or owner names", () => {
  const previous = snapshot();
  previous.agents[0].cached_models = [{ value: "alpha", name: "Alpha" }];
  for (const edit of [next => { next.projects[0].name = "Renamed project"; }, next => { next.users[0].nickname = "Renamed owner"; }]) {
    const incoming = structuredClone(previous); edit(incoming);
    const next = shareSettingsSnapshot(previous, incoming);
    assert.equal(next.agents, previous.agents);
    assert.equal(settingsPageDataEqual("Agents", previous, next), true);
  }
});

test("page dependencies distinguish presence, membership, settings and appearance changes", () => {
  const cases = [
    [
      (next) => (next.description_prompts.agent.value = "Custom prompt"),
      ["Projects", "Agents"],
    ],
    [
      (next) =>
        (next.projects[0].summary = {
          text: "Project description",
          version: "v1",
        }),
      ["Projects", "Library"],
    ],
    [
      (next) =>
        (next.agents[0].catalog.models[0].summary = {
          text: "Model description",
          version: "v1",
        }),
      ["Projects", "Agents"],
    ],
    [(next) => (next.library[0].enabled = false), ["Library", "Projects"]],
    [(next) => (next.library[0].revision = "rev-two"), ["Library", "Projects"]],
    [(next) => (next.new_person_admin = true), ["People"]],
    [(next) => (next.library_detail = { id: "mcp-one", mcp: { command: "local" } }), []],
    [(next) => next.status.Online.push({ id: "person" }), ["Online"]],
    [
      (next) => (next.status.RemoteDesktopConnections = { person: 2 }),
      ["People"],
    ],
    [
      (next) => (next.users[0].nickname = "Updated"),
      ["Service", "People", "Projects"],
    ],
    [
      (next) =>
        (next.status.ADB = {
          Path: "/fixture/adb",
          Devices: [
            { Owner: "person", Transport: "usb", Serial: "127.0.0.1:41000" },
          ],
        }),
      ["Service"],
    ],
    [(next) => (next.settings.adb_bridge_enabled = true), ["Service"]],
    [(next) => (next.status.TSNet.State = "NeedsLogin"), ["Service"]],
    [(next) => (next.settings.use_system_proxy = true), ["Service", "Network"]],
    [(next) => (next.settings.proxy_enabled = false), ["Service", "Network"]],
    [
      (next) => (next.settings.proxy_url = "http://127.0.0.1:8889"),
      ["Service", "Network"],
    ],
    [
      (next) => (next.settings.no_proxy = "internal.example"),
      ["Service", "Network"],
    ],
    [(next) => (next.preferences.theme = "dark"), ["Appearance"]],
    [(next) => (next.personalization_smoke = true), ["Appearance"]],
    [(next) => (next.open_at_login = true), ["Appearance"]],
    [(next) => (next.open_at_login_loading = true), ["Appearance"]],
    [(next) => (next.notifications_enabled = false), ["Appearance"]],
    [(next) => (next.database = "/fixture/spool.db"), ["About"]],
    [(next) => (next.settings.idle_minutes = 30), ["Service", "About"]],
    [(next) => (next.settings.history_cache_mib = 128), ["Service", "About"]],
    [(next) => (next.application_log = "/fixture/application.log"), ["About"]],
    [(next) => (next.crash_log = "/fixture/crash.log"), ["About"]],
    [(next) => (next.status.RestartRequired = true), ["Service", "Network"]],
    [(next) => (next.status.WebDetecting = true), ["Service"]],
    [
      (next) =>
        (next.status.WebProxyCheck = {
          PublicURL: "https://spool.test",
          Port: 8788,
          Preflight: true,
          Succeeded: true,
        }),
      ["Service"],
    ],
    [
      (next) => next.agents[0].catalog.models.push({ model: "new" }),
      ["Agents", "Projects"],
    ],
  ];
  for (const [edit, changed] of cases) {
    const previous = snapshot();
    const incoming = structuredClone(previous);
    edit(incoming);
    const next = shareSettingsSnapshot(previous, incoming);
    for (const section of settingsSections)
      assert.equal(
        settingsPageDataEqual(section, previous, next),
        !changed.includes(section),
        section,
      );
  }
  for (const kind of ["project", "agent"]) {
    const scope = kind === "project" ? "Projects" : "Agents";
    assert.equal(
      settingsCommandScope({
        kind: "save-descriptions",
        descriptions: { kind },
      }),
      scope,
    );
    assert.equal(
      settingsCommandScope({ kind: "save-description-prompt", target: kind }),
      scope,
    );
  }
});

test("structural sharing retains item identity and handles insertions, removals and nulls", () => {
  const first = { id: "a", name: "A" };
  const second = { id: "b", name: "B" };
  const previous = [first, second];
  const next = shareSettingsSnapshot(previous, [
    { ...first },
    { ...second, name: "New" },
  ]);
  assert.equal(next[0], first);
  assert.notEqual(next[1], second);
  assert.deepEqual(shareSettingsSnapshot(previous, [{ ...first }]), [first]);
  assert.deepEqual(shareSettingsSnapshot(previous, []), []);
  assert.equal(shareSettingsSnapshot({}, null), null);
  assert.deepEqual(shareSettingsSnapshot(null, {}), {});
  assert.deepEqual(shareSettingsSnapshot({ removed: true }, {}), {});
});

test("clipboard, navigation and reveal actions bypass mutation scope while saves remain ordered", () => {
  for (const kind of [
    "navigate",
    "copy-tsnet-url",
    "copy-relay-web-url",
    "copy-relay-pairing-code",
    "show-file",
    "open-browser",
    "open-chat",
  ]) {
    assert.equal(isSettingsAction({ kind }), true);
    assert.equal(settingsCommandScope({ kind }), undefined);
  }
  for (const [kind, scope] of [
    ["save-settings", undefined],
    ["save-appearance", undefined],
    ["save-updates", undefined],
    ["restart-service", "Service"],
    ["detect-web-proxy", "Service"],
    ["set-adb-bridge", "Service"],
    ["set-relay-egress", "Service"],
    ["save-person", "People"],
    ["delete-person", "People"],
    ["disconnect-remote-desktop", "People"],
    ["save-project", "Projects"],
    ["read-library", "Library"],
    ["save-library", "Library"],
    ["import-library-skill", "Library"],
    ["delete-library", "Library"],
    ["refresh-agents", "Agents"],
    ["test-notification", "Appearance"],
    ["restart-update", "About"],
  ]) {
    assert.equal(isSettingsAction({ kind }), false);
    assert.equal(settingsCommandScope({ kind }), scope);
  }
});
