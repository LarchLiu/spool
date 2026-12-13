import { test } from "node:test";
import assert from "node:assert/strict";
import { subscribeChatEvents, watchChatSnapshots } from "../.test-build/chat-stream.js";

function watchFixture(t) {
  t.mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  const seen = [], requests = [];
  const stop = watchChatSnapshots("chat-1", value => seen.push(value), signal =>
    new Promise(resolve => requests.push({ signal, resolve })));
  t.after(stop);
  return { seen, requests, stop, tick: ms => t.mock.timers.tick(ms) };
}

function snapshot(title, updated_at = 10) {
  return { id: "chat-1", project_id: "project-1", title, status: "running", updated_at, turns: [], transcript: { parts: [] } };
}

test("snapshot recovery bypasses a stall, bounds outstanding requests and cancels them on teardown", async t => {
  const f = watchFixture(t);
  assert.equal(f.requests.length, 1);
  f.tick(1000);
  assert.equal(f.requests.length, 2);
  f.tick(2000);
  assert.equal(f.requests.length, 2);
  assert.equal(f.requests[0].signal.aborted, false);

  f.tick(1000);
  assert.equal(f.requests[0].signal.aborted, true);
  assert.equal(f.requests.length, 3);
  f.requests[2].resolve(snapshot("Recovered"));
  await settle();
  f.stop();
  assert.equal(f.requests[1].signal.aborted, true);
  f.requests[0].resolve(snapshot("Timed out", 11));
  f.requests[1].resolve(snapshot("Old scope", 12));
  await settle();
  f.tick(10_000);
  assert.deepEqual(f.seen.map(v => v.title), ["Recovered"]);
  assert.equal(f.requests.length, 3);
});

test("snapshot recovery ignores malformed and superseded replies without discarding same-revision changes", async t => {
  const f = watchFixture(t);
  f.requests[0].resolve({ ...snapshot("Wrong chat"), id: "other" });
  await settle();
  f.tick(1000);
  f.requests[1].resolve({ ...snapshot("Malformed"), transcript: null });
  await settle();
  assert.deepEqual(f.seen, []);
  f.tick(1000);
  f.requests[2].resolve(snapshot("Initial"));
  await settle();
  f.tick(1000);
  f.tick(1000);
  f.requests[4].resolve(snapshot("Newer same-revision progress"));
  await settle();
  f.requests[3].resolve(snapshot("Delayed earlier request"));
  await settle();
  assert.deepEqual(f.seen.map(v => v.title), ["Initial", "Newer same-revision progress"]);
});

function fixture() {
  const listeners = new Map();
  const received = [];
  const requests = [];
  const auth = [];
  const source = {
    addEventListener: (name, callback) => listeners.set(name, callback),
    close: () => (source.closed = true),
    emit: (name, value) => listeners.get(name)({ data: JSON.stringify(value) }),
  };
  const close = subscribeChatEvents(
    "chat-1",
    Object.fromEntries(
      ["snapshot", "metadata", "turn", "connected", "error"].map((name) => [
        name,
        (value) => received.push([name, value]),
      ]),
    ),
    {
      open: (path) => {
        assert.equal(path, "/api/chats/chat-1/events?tool_details=lazy&agent_profiles=1");
        return source;
      },
      snapshot: (signal) =>
        new Promise((resolve, reject) => {
          requests.push({ signal, resolve, reject });
        }),
      checkAuth: async (signal) => auth.push(signal),
    },
  );
  return { source, received, requests, auth, close };
}
const settle = () => new Promise((resolve) => setImmediate(resolve));

test("SSE initializes and reconnects without a redundant history GET", () => {
  const f = fixture();
  assert.equal(f.requests.length, 0);
  const snapshot = { id: "chat-1", turns: [{ id: "turn-1" }] };
  f.source.emit("snapshot", snapshot);
  f.source.emit("metadata", { id: "chat-1", updated_at: 2 });
  f.source.emit("turn", { turn: { id: "turn-2" } });
  f.source.onerror();
  assert.equal(f.auth.length, 1);
  f.source.emit("snapshot", { ...snapshot, updated_at: 3 });
  assert.equal(f.requests.length, 0);
  assert.equal(f.received.filter(([name]) => name === "snapshot").length, 2);
  assert.equal(f.received.filter(([name]) => name === "turn").length, 1);
  assert.equal(f.received.filter(([name]) => name === "metadata").length, 1);
  assert.deepEqual(f.received.at(-2), ["connected", true]);
  f.close();
  assert.equal(f.source.closed, true);
});

test("snapshot, metadata and turn frames carry full command results through reconnects", () => {
  const f = fixture();
  try {
    const command_results = [{ id: "queued-goal", command: "/goal", message: "No goal set.", created_at: 1 }];
    const chat = { id: "chat-1", turns: [], command_results };
    f.source.emit("snapshot", chat);
    assert.deepEqual(f.received.at(-1), ["snapshot", chat]);
    f.source.emit("metadata", { id: "chat-1", command_results });
    assert.deepEqual(f.received.at(-1), ["metadata", { id: "chat-1", command_results }]);
    f.source.emit("turn", { turn: { id: "existing-turn" }, command_results: [] });
    assert.deepEqual(f.received.at(-1), ["turn", { turn: { id: "existing-turn" }, command_results: [] }]);
    f.source.onerror();
    f.source.emit("snapshot", chat);
    assert.deepEqual(f.received.at(-1), ["snapshot", chat]);
    assert.equal(f.requests.length, 0);
  } finally { f.close(); }
});

test("invalid relay event JSON keeps the last snapshot and accepts a later reconnect", () => {
  const f = fixture();
  try {
    const snapshot = { id: "chat-1", turns: [{ id: "turn-1" }] };
    f.source.emit("snapshot", snapshot);
    const before = f.received.filter(([kind]) => kind === "snapshot").length;
    assert.doesNotThrow(() => f.source.emit("snapshot", undefined));
    assert.equal(f.received.filter(([kind]) => kind === "snapshot").length, before);
    assert.deepEqual(f.received.at(-2), ["connected", false]);
    assert.ok(f.received.at(-1)[1] instanceof SyntaxError);
    f.source.onerror();
    f.source.emit("snapshot", { ...snapshot, updated_at: 3 });
    assert.deepEqual(f.received.at(-1), ["snapshot", { ...snapshot, updated_at: 3 }]);
    assert.equal(f.requests.length, 0, "a bad frame cannot discard the initialized conversation");
  } finally {
    f.close();
  }
});

test("failed initialization fetches once to surface HTTP/auth errors and can retry", async () => {
  const f = fixture();
  f.source.onerror();
  f.source.onerror();
  assert.equal(f.requests.length, 1);
  const error = new Error("Chat not found");
  f.requests[0].reject(error);
  await settle();
  assert.deepEqual(f.received.at(-1), ["error", error]);
  f.source.onerror();
  assert.equal(f.requests.length, 2);
  f.requests[1].resolve({ id: "chat-1" });
  await settle();
  assert.deepEqual(f.received.at(-1), ["snapshot", { id: "chat-1" }]);
  f.source.onerror();
  assert.equal(f.auth.length, 1);
  assert.equal(f.requests.length, 2);
  f.close();
});

test("an SSE snapshot cancels an outstanding fallback and cannot be overwritten", async () => {
  for (const fail of [false, true]) {
    const f = fixture();
    f.source.onerror();
    f.source.emit("snapshot", { id: "chat-1", updated_at: 2 });
    assert.equal(f.requests[0].signal.aborted, true);
    if (fail) f.requests[0].reject(new Error("stale request"));
    else f.requests[0].resolve({ id: "chat-1", updated_at: 1 });
    await settle();
    assert.deepEqual(f.received.at(-1), [
      "snapshot",
      { id: "chat-1", updated_at: 2 },
    ]);
    f.close();
  }
});

test("navigation cancels pending fallback, auth checks and stale stream events", async () => {
  for (const fail of [false, true]) {
    const f = fixture();
    f.source.onerror();
    f.close();
    assert.equal(f.requests[0].signal.aborted, true);
    const count = f.received.length;
    if (fail) f.requests[0].reject(new Error("old chat"));
    else f.requests[0].resolve({ id: "chat-1" });
    f.source.emit("snapshot", { id: "chat-1" });
    f.source.emit("metadata", { id: "chat-1" });
    f.source.emit("turn", { turn: { id: "old-turn" } });
    f.source.onerror();
    await settle();
    assert.equal(f.received.length, count);
  }
  const f = fixture();
  f.source.emit("snapshot", { id: "chat-1" });
  f.source.onerror();
  f.close();
  assert.equal(f.auth[0].aborted, true);
});
