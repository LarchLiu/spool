import assert from "node:assert/strict";
import test from "node:test";
import {
  createSettingsPoller,
  hasSettingsBridge,
  settingsCall,
  settingsCallWith,
  subscribeSettingsSection,
  subscribeSettingsStartup,
  newPerson,
  personForSave,
  newProject,
  projectDraft,
  projectMembers,
  projectLibraryBindings,
  projectForSave,
  settingsSections,
} from "../.test-build/settings-client.js";

function mockRuntime(t, value) {
  const descriptor = Object.getOwnPropertyDescriptor(globalThis, "mygo");
  Object.defineProperty(globalThis, "mygo", {
    value,
    configurable: true,
    writable: true,
  });
  t.after(() => {
    if (descriptor) Object.defineProperty(globalThis, "mygo", descriptor);
    else delete globalThis.mygo;
  });
}

test("management has no HTTP fallback or presentation-flag authorization", async () => {
  for (const surface of [
    null,
    {},
    { spoolDesktop: true },
    { mygo: {} },
    { mygo: { call: true, on() {} } },
  ])
    assert.equal(hasSettingsBridge(surface), false);
  await assert.rejects(settingsCall("Snapshot"), /only available/);
});

test("management calls use the native methods and propagate native failures", async (t) => {
  const calls = [];
  mockRuntime(t, {
    call: async (...args) => {
      calls.push(args);
      return { section: "Service" };
    },
    on() {},
  });
  const command = { kind: "stop-service" };
  assert.deepEqual(await settingsCall("Execute", command), {
    section: "Service",
  });
  await settingsCall("ChoosePath", "directory", "/tmp/project");
  await settingsCall("ReleaseNotes");
  await settingsCall("FederationTrust", "list", "");
  assert.deepEqual(calls, [
    ["DesktopSettings.Execute", command],
    ["DesktopSettings.ChoosePath", "directory", "/tmp/project"],
    ["DesktopSettings.ReleaseNotes"],
    ["DesktopSettings.FederationTrust", "list", ""],
  ]);
  globalThis.mygo.call = async () => {
    throw new Error("only the desktop settings page");
  };
  await assert.rejects(
    settingsCall("Snapshot"),
    /only the desktop settings page/,
  );
});

test("login startup commands preserve false and propagate system approval errors", async (t) => {
  const calls = [];
  mockRuntime(t, {
    call: async (method, command) => {
      calls.push([method, command]);
      return { open_at_login: command.enabled };
    },
    on() {},
  });
  for (const enabled of [true, false]) {
    assert.deepEqual(
      await settingsCall("Execute", { kind: "save-open-at-login", enabled }),
      { open_at_login: enabled },
    );
  }
  assert.deepEqual(calls, [
    ["DesktopSettings.Execute", { kind: "save-open-at-login", enabled: true }],
    ["DesktopSettings.Execute", { kind: "save-open-at-login", enabled: false }],
  ]);
  globalThis.mygo.call = async () => {
    throw new Error("Allow Spool in System Settings > General > Login Items");
  };
  await assert.rejects(
    settingsCall("Execute", { kind: "save-open-at-login", enabled: true }),
    /System Settings > General > Login Items/,
  );
});

test("native navigation accepts only known settings sections", (t) => {
  let handler,
    removed = false;
  mockRuntime(t, {
    call() {},
    on(event, listener) {
      assert.equal(event, "spool:settings-section");
      handler = listener;
      return () => {
        removed = true;
      };
    },
  });
  const selected = [];
  const off = subscribeSettingsSection((section) => selected.push(section));
  for (const value of [...settingsSections, "Chat", "anything"]) handler(value);
  assert.deepEqual(selected, settingsSections);
  off();
  assert.equal(removed, true);
});

test("startup state subscription accepts only booleans and unsubscribes cleanly", (t) => {
  let handler,
    removed = false;
  mockRuntime(t, {
    call() {},
    on(event, listener) {
      assert.equal(event, "spool:settings-startup");
      handler = listener;
      return () => {
        removed = true;
      };
    },
  });
  const received = [];
  const off = subscribeSettingsStartup((enabled) => received.push(enabled));
  for (const value of [true, false, "true", 1, null, undefined]) handler(value);
  assert.deepEqual(received, [true, false]);
  off();
  assert.equal(removed, true);
});

test("settings poller runs sequentially without overlapping slow snapshots", async () => {
  let active = true;
  let nextTimerId = 1;
  const timers = new Map();
  const calls = [];
  const resolvers = [];
  const poller = createSettingsPoller({
    intervalMs: 3000,
    isActive: () => active,
    poll: (initial) => {
      calls.push(initial);
      return new Promise((resolve) => resolvers.push(resolve));
    },
    setTimer(fn, ms) {
      assert.equal(ms, 3000);
      const id = nextTimerId++;
      timers.set(id, fn);
      return id;
    },
    clearTimer(id) {
      timers.delete(id);
    },
  });
  poller.start();
  assert.deepEqual(calls, [true]);
  assert.equal(timers.size, 0);

  // 慢快照执行期间的事件不会取消当前请求，也不会开启第二个并发请求。
  poller.trigger();
  poller.trigger();
  assert.deepEqual(calls, [true]);
  assert.equal(timers.size, 0);
  resolvers.shift()();
  await Promise.resolve();
  assert.deepEqual(calls, [true, false]);
  assert.equal(timers.size, 0);
  resolvers.shift()();
  await Promise.resolve();
  assert.equal(timers.size, 1);

  // Firing the scheduled timer starts the next poll and waits until it finishes to re-arm.
  const [[id, fn]] = [...timers.entries()];
  timers.delete(id);
  fn();
  assert.deepEqual(calls, [true, false, false]);
  assert.equal(timers.size, 0);

  // Pausing while hidden suppresses re-arming when the in-flight poll finishes.
  active = false;
  poller.pause();
  resolvers.shift()();
  await Promise.resolve();
  assert.equal(timers.size, 0);

  // Returning to active triggers an immediate poll and resumes sequential scheduling.
  active = true;
  poller.trigger();
  assert.deepEqual(calls, [true, false, false, false]);
  resolvers.shift()();
  await Promise.resolve();
  assert.equal(timers.size, 1);

  poller.stop();
  assert.equal(timers.size, 0);
});

test("停止或隐藏设置页会清除慢请求期间合并的后续刷新", async () => {
  for (const mode of ["pause", "stop"]) {
    let active = true;
    let calls = 0;
    let finish;
    const timers = new Set();
    const poller = createSettingsPoller({
      intervalMs: 3000,
      isActive: () => active,
      poll: () => {
        calls++;
        return new Promise(resolve => { finish = resolve; });
      },
      setTimer(fn) { timers.add(fn); return fn; },
      clearTimer(id) { timers.delete(id); },
    });
    poller.start();
    poller.trigger();
    assert.equal(calls, 1);
    if (mode === "pause") active = false;
    poller[mode]();
    finish();
    await Promise.resolve();
    assert.equal(calls, 1, mode);
    assert.equal(timers.size, 0, mode);
    poller.stop();
  }
});

test("cancelable reads reach the native context without canceling committed commands", async (t) => {
  const calls = [];
  mockRuntime(t, {
    call: async (...args) => { calls.push(args); return true; },
    callWith(method, args, { signal }) {
      calls.push([method, ...args]);
      return new Promise((resolve, reject) => signal.addEventListener("abort", () => reject(signal.reason), { once: true }));
    },
    on() {},
  });
  const abort = new AbortController();
  const request = settingsCallWith({ signal: abort.signal }, "Snapshot");
  abort.abort(new Error("settings closed"));
  await assert.rejects(request, /settings closed/);
  await assert.rejects(settingsCallWith({ signal: abort.signal }, "Snapshot"), /settings closed/);
  await settingsCall("Execute", { kind: "stop-service" });
  assert.deepEqual(calls, [["DesktopSettings.Snapshot"], ["DesktopSettings.Execute", { kind: "stop-service" }]]);
});

test("new entities do not share mutable state or passwords", () => {
  const first = newProject(),
    second = newProject();
  first.members.push("person");
  first.issues.labels.push("bug");
  assert.deepEqual(second.members, []);
  assert.deepEqual(second.issues.labels, []);
  assert.equal(newPerson().password, "");
  assert.equal("read_only" in newPerson(), false);
  assert.deepEqual(second.member_access, {});
  assert.deepEqual(second.member_own_access, {});
  assert.deepEqual(second.member_upload, {});
  assert.equal(second.shared_local_chats, false);
  assert.equal(second.allow_external_files, true);
});

test("member roles default only for the first local person and survive compatible edits", () => {
  assert.equal(newPerson().admin, false);
  const first = newPerson(true);
  assert.equal(first.admin, true);
  assert.equal(personForSave(first, first).admin, true);
  assert.equal(personForSave({ ...first, admin: false }, first).admin, false);

  const ordinary = { ...newPerson(), id: "ordinary", nickname: "Ordinary" };
  assert.equal("admin" in personForSave(ordinary, ordinary), false);
  const legacy = { ...ordinary };
  delete legacy.admin;
  assert.equal("admin" in personForSave(legacy, legacy), false);
  assert.equal(
    personForSave({ ...ordinary, admin: true }, ordinary).admin,
    true,
  );
  const administrator = { ...ordinary, admin: true };
  assert.equal(
    personForSave({ ...administrator, nickname: "Renamed" }, administrator)
      .admin,
    true,
  );
  assert.equal(
    personForSave({ ...administrator, admin: false }, administrator).admin,
    false,
  );

  const external = { ...ordinary, source_server_id: "source", admin: true };
  assert.deepEqual(personForSave(external, external), {
    id: external.id,
    disabled: false,
    remote_desktop: false,
    adb_bridge: false,
  });
});

test("project edit drafts are independent from polling snapshots and support legacy assignees", () => {
  const project = newProject();
  project.issues.user_id = "person";
  delete project.issues.assignee_ids;
  const draft = projectDraft(project);
  assert.deepEqual(draft.issues.assignee_ids, ["person"]);
  draft.issues.labels.push("bug");
  draft.name = "unsaved";
  assert.deepEqual(project.issues.labels, []);
  assert.equal(project.name, "");
});

test("upload permissions default off in legacy drafts and survive unrelated edits", () => {
  const project = newProject();
  delete project.member_upload;
  assert.deepEqual(projectDraft(project).member_upload, {});
  const draft = projectMembers(projectDraft(project), ["alice", "bob"]);
  assert.deepEqual(draft.member_upload, { alice: false, bob: false });
  draft.member_upload.alice = true;
  const copy = projectDraft(draft);
  copy.member_upload.alice = false;
  assert.equal(draft.member_upload.alice, true);
  const retained = projectMembers(draft, ["alice"]);
  assert.deepEqual(retained.member_upload, { alice: true });
  assert.deepEqual(projectMembers(projectMembers(draft, ["bob"]), ["alice", "bob"]).member_upload, { alice: false, bob: false });
});

test("external session files default on for legacy drafts and retain explicit opt-outs", () => {
  const legacy = newProject();
  delete legacy.allow_external_files;
  assert.equal(projectDraft(legacy).allow_external_files, true);
  const disabled = newProject();
  disabled.allow_external_files = false;
  assert.equal(projectDraft(disabled).allow_external_files, false);
});

test("Library bindings omit unused fields, preserve selections, and clear existing references explicitly", () => {
  const original = newProject();
  const draft = projectDraft(original);
  draft.library_bindings = { mcps: [], skills: [] };
  assert.equal("library_bindings" in projectForSave(draft, original), false);
  original.library = [{ id: "mcp-one", kind: "mcp" }, { id: "skill-one", kind: "skill" }];
  assert.deepEqual(projectLibraryBindings(original), { mcps: ["mcp-one"], skills: ["skill-one"] });
  const edited = projectDraft(original);
  assert.deepEqual(projectForSave(edited, original).library_bindings, { mcps: ["mcp-one"], skills: ["skill-one"] });
  edited.library_bindings = { mcps: [], skills: [] };
  const cleared = projectForSave(edited, original);
  assert.deepEqual(cleared.library_bindings, { mcps: [], skills: [] });
  assert.equal("library" in cleared, false);
  assert.equal(original.library.length, 2);
  const selected = projectDraft(newProject());
  selected.library_bindings = { mcps: ["mcp-one"], skills: [] };
  assert.deepEqual(projectForSave(selected, newProject()).library_bindings, selected.library_bindings);
  assert.notEqual(projectForSave(selected, newProject()).library_bindings, selected.library_bindings);
});

test("removing members also removes automation controllers and chooses a valid owner", () => {
  const project = newProject();
  project.members = ["a", "b"];
  project.issues.assignee_ids = ["a", "b"];
  project.issues.user_id = "a";
  project.member_access = { a: "read-only", b: "control" };
  project.member_own_access = { a: "read-only", b: "create" };
  const next = projectMembers(project, ["b"]);
  assert.deepEqual(next.issues.assignee_ids, ["b"]);
  assert.deepEqual(next.member_access, { b: "control" });
  assert.deepEqual(next.member_own_access, { b: "create" });
  assert.deepEqual(projectMembers(next, ["a", "b"]).member_own_access, { a: "create", b: "create" });
  assert.deepEqual(projectMembers(next, ["a", "b"]).member_access, { a: "control", b: "control" });
  assert.equal(next.issues.user_id, "b");
  const empty = projectMembers(next, []);
  assert.deepEqual(empty.issues.assignee_ids, []);
  assert.equal(empty.issues.user_id, "");
  assert.deepEqual(project.members, ["a", "b"]);
});
