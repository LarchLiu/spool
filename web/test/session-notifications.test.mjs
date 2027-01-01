import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import vm from "node:vm";
import ts from "typescript";

const compiled = ts.transpileModule(
  readFileSync(
    new URL("../src/use-session-notifications.ts", import.meta.url),
    "utf8",
  ),
  {
    compilerOptions: {
      target: ts.ScriptTarget.ES2022,
      module: ts.ModuleKind.CommonJS,
    },
  },
).outputText;
const module = { exports: {} };
vm.runInNewContext(compiled, {
  module,
  exports: module.exports,
  require: () => ({}),
});
const { receiveSessionNotifications } = module.exports;
const user = "user-12345678";
const note = (chat, kind, owner = user) => ({ id: `${chat}-${kind}`, chat, kind, user: owner });

test("session states keep the latest status per chat and isolate recipient accounts", () => {
  const previous = { first: note("first", "completed") };
  const next = receiveSessionNotifications(
    previous,
    [
      note("first", "failed"),
      note("second", "approval"),
      note("first", "completed", "another-user-123456"),
    ],
    user,
  );
  assert.deepEqual({ ...next }, { first: note("first", "failed"), second: note("second", "approval") });
  assert.deepEqual(previous, { first: note("first", "completed") });
});

test("foreground current-session events clear its indicator while other and background sessions update", () => {
  const previous = { current: note("current", "approval"), other: note("other", "completed") };
  const pending = [note("current", "completed"), note("other", "failed")];
  assert.deepEqual(
    { ...receiveSessionNotifications(previous, pending, user, "current") },
    { other: note("other", "failed") },
  );
  assert.deepEqual(
    { ...receiveSessionNotifications(previous, pending, user) },
    { current: note("current", "completed"), other: note("other", "failed") },
  );
});

test("work recovery updates remain unread information, isolated by account and cleared on view", () => {
  const update = { ...note("first", "work_recovery"), sent_at: 2000 };
  const older = { ...note("first", "completed"), sent_at: 1000 };
  const state = receiveSessionNotifications({}, [update], user);
  assert.equal(state.first.kind, "work_recovery");
  assert.deepEqual({ ...receiveSessionNotifications(state, [older, note("first", "approval", "another-user-123456")], user) }, { first: update });
  assert.deepEqual({ ...receiveSessionNotifications(state, [update], user, "first") }, {});
});

test("late events retain a newer session status while legacy events remain compatible", () => {
  const current = { ...note("first", "approval"), sent_at: 2000 };
  const late = { ...note("first", "completed"), sent_at: 1000 };
  assert.deepEqual({ ...receiveSessionNotifications({ first: current }, [late], user) }, { first: current });
  assert.deepEqual({ ...receiveSessionNotifications({ first: current }, [note("first", "failed")], user) }, { first: note("first", "failed") });
  assert.deepEqual({ ...receiveSessionNotifications({ first: current }, [late], user, "first") }, {});
});
