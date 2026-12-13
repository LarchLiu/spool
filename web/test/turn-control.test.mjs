import { test } from "node:test";
import assert from "node:assert/strict";
import { hasRunningTurn, runningTurn, stopReply } from "../.test-build/turn-control.js";
import { reconcile } from "../.test-build/chat-state.js";

const turn = {
  id: "turn-1",
  prompt: "Hello",
  status: "running",
  started_at: 10,
};
const chat = {
  id: "chat-1",
  project_id: "project-1",
  title: "Hello",
  backend: "codex",
  status: "running",
  transcript: { parts: [] },
  turns: [turn],
  updated_at: 10,
};
const stopped = {
  ...chat,
  status: "stopped",
  updated_at: 20,
  turns: [
    { ...turn, status: "stopped", reply: "Partial reply", finished_at: 20 },
  ],
};

test("running-chat refresh follows any running turn, not only the last active turn", () => {
  assert.equal(hasRunningTurn(null), false);
  assert.equal(hasRunningTurn({ ...chat, turns: [] }), false);
  assert.equal(hasRunningTurn(stopped), false);
  assert.equal(hasRunningTurn(chat), true);
  const earlierRunning = { ...stopped, turns: [turn, ...stopped.turns] };
  assert.equal(hasRunningTurn(earlierRunning), true);
  assert.equal(runningTurn(earlierRunning), undefined);
});

test("ACP 后台 ready 回合不遮蔽前台停止目标", async () => {
  const foreground = { ...turn, part_start: 0, input_end: 0, part_end: 0 };
  const background = { ...foreground, id: "background", status: "ready" };
  const current = { ...chat, backend: "acp:antigravity", transcript: { source: "acp-spool", parts: [] }, turns: [foreground, background] };
  const calls = [];
  assert.equal(runningTurn(current), foreground);
  const merged = reconcile(current, { ...current, updated_at: 11 });
  assert.equal(merged.status, "running");
  await stopReply(merged, undefined, async (...args) => { calls.push(args); return stopped; });
  assert.deepEqual(calls, [[chat.id, turn.id]]);
  const finished = reconcile(merged, { ...merged, updated_at: 12, status: "ready", turns: [{ ...foreground, status: "stopped" }, background] });
  assert.equal(finished.status, "ready");
  assert.equal(runningTurn(finished), undefined);
});

test("stop targets the exact active server turn and preserves the partial reply", async () => {
  assert.equal(runningTurn(chat), turn);
  assert.equal(runningTurn(stopped), undefined);
  assert.equal(runningTurn(null), undefined);
  const calls = [];
  assert.equal(
    await stopReply(chat, undefined, async (...args) => {
      calls.push(args);
      return stopped;
    }),
    stopped,
  );
  assert.deepEqual(calls, [["chat-1", "turn-1"]]);
  assert.equal(reconcile(stopped, chat).status, "stopped");
  assert.equal(
    reconcile(stopped, { ...chat, updated_at: 20 }).status,
    "stopped",
  );
});

test("an immediate stop waits for first-chat creation and message acknowledgement", async () => {
  let acknowledge;
  const accepted = new Promise((resolve) => {
    acknowledge = resolve;
  });
  const optimistic = {
    ...chat,
    id: "pending-1",
    turns: [{ ...turn, id: "pending-1" }],
  };
  const calls = [];
  const stopping = stopReply(optimistic, accepted, async (...args) => {
    calls.push(args);
    return stopped;
  });
  await Promise.resolve();
  assert.deepEqual(calls, []);
  acknowledge(chat);
  assert.equal(await stopping, stopped);
  assert.deepEqual(calls, [["chat-1", "turn-1"]]);
});

test("failed submissions and already finished replies do not issue stale stop requests", async () => {
  let calls = 0;
  const stop = async () => {
    calls++;
    return stopped;
  };
  assert.equal(await stopReply(chat, Promise.resolve(null), stop), null);
  assert.equal(await stopReply(chat, Promise.resolve(stopped), stop), stopped);
  assert.equal(
    await stopReply(
      { ...chat, turns: [{ ...turn, id: "pending-1" }] },
      undefined,
      stop,
    ),
    null,
  );
  assert.equal(calls, 0);
});
