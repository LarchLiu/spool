import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  canTakeOverRemoteReview,
  groupRemoteCalls,
  remoteCallTitle,
  remoteGroupStatuses,
  remoteGroupPendingAttentionCount,
} from "../src/remote-agent-groups.ts";

const call = (id, status, fields = {}) => ({
  server: "server",
  message: "First request",
  ...fields,
  task: {
    task_id: id,
    conversation_id: "conversation",
    agent: "codex",
    status,
    ...fields.task,
  },
});

test("conversation grouping keeps task identities, separates servers and empty conversations, and orders task updates", () => {
  const first = call("first", "completed", {
    title: "Original delegation",
    task: { updated_at: 100 },
  });
  const latest = call("latest", "awaiting_approval", {
    title: "Changed follow-up",
    task: { updated_at: 300 },
  });
  const middle = call("middle", "failed", { task: { updated_at: 200 } });
  const calls = [
    first,
    latest,
    middle,
    call("other-server", "stopped", { server: "local" }),
    call("empty-one", "failed", { task: { conversation_id: "" } }),
    call("empty-two", "interrupted", { task: { conversation_id: "" } }),
  ];
  const groups = groupRemoteCalls(calls);
  assert.equal(groups.length, 4);
  assert.equal(groups[0].title, "Original delegation");
  assert.deepEqual(
    groups[0].calls.map((item) => item.task.task_id),
    ["latest", "middle", "first"],
  );
  assert.equal(
    groups[0].calls[2],
    first,
    "Grouping must preserve each original authorized task receipt",
  );
  assert.equal(
    groupRemoteCalls([
      { ...latest, title: "Another renamed continuation" },
      middle,
      first,
    ])[0].title,
    "Original delegation",
  );
  assert.deepEqual(
    calls.slice(0, 3),
    [first, latest, middle],
    "Derivation must not reorder or mutate authorized receipts",
  );
});

test("oldest nonempty title wins, message fallback takes first sentence/line and bounds Unicode", () => {
  const oldest = call("oldest", "completed", {
    message: "  First   instructions. Later instruction\nAnother line",
  });
  const latest = call("latest", "running", {
    message: "New direction",
    task: { updated_at: 200 },
  });
  assert.equal(
    groupRemoteCalls([latest, oldest])[0].title,
    "First instructions.",
  );
  assert.equal(
    groupRemoteCalls([{ ...latest, title: "Explicit title" }, oldest])[0].title,
    "Explicit title",
  );
  assert.equal(remoteCallTitle(" First   line\nNext line"), "First line");
  assert.equal(remoteCallTitle("第一句。后续内容"), "第一句。");
  assert.equal(
    remoteCallTitle("First instructions. Next sentence"),
    "First instructions.",
  );
  assert.equal(Array.from(remoteCallTitle("😀".repeat(90))).length, 80);
  assert.equal(remoteCallTitle("😀".repeat(90)).endsWith("…"), true);
  assert.equal(
    groupRemoteCalls([call("empty", "completed", { message: "" })])[0].title,
    "",
  );
});

test("pending questions count only the exact negotiated execution", () => {
  const attention = {attention_id: "question", task_id: "worker", turn_id: "turn", question: "Choose a path", recipient: "user_required", state: "awaiting_answer"};
  const local = call("worker", "running", {server: "local", task: {turn_id: "turn"}, attentions: [attention, {...attention, server: "another-server"}, {...attention, turn_id: "old-turn"}, {...attention, task_id: "another-task"}, {...attention, state: "expired"}]});
  const localGroup = groupRemoteCalls([local])[0];
  assert.equal(remoteGroupPendingAttentionCount(localGroup), 1);
  assert.equal(remoteGroupPendingAttentionCount(groupRemoteCalls([{...local, history_only: true}])[0]), 0);
  assert.equal(remoteGroupPendingAttentionCount(groupRemoteCalls([{...local, server: "remote"}])[0]), 0);
  assert.equal(remoteGroupPendingAttentionCount(groupRemoteCalls([{...local, server: "remote", task: {...local.task, attention_bridge: true}}])[0]), 1);
});

test("summary counts each current conversation status, not the first receipt or old completed rounds", () => {
  const statuses = [
    "completed",
    "awaiting_approval",
    "running",
    "failed",
    "stopped",
    "interrupted",
  ];
  const calls = statuses.map((status, index) =>
    call(String(index), status, {
      task: { conversation_id: "conversation-" + index },
    }),
  );
  calls.push(
    call("old-completed", "completed", {
      task: { conversation_id: "conversation-1", updated_at: 1 },
    }),
  );
  calls[1].task.updated_at = 2;
  assert.deepEqual(remoteGroupStatuses(groupRemoteCalls(calls)), [
    { status: "awaiting_approval", count: 1 },
    { status: "running", count: 1 },
    { status: "failed", count: 1 },
    { status: "stopped", count: 1 },
    { status: "interrupted", count: 1 },
    { status: "completed", count: 1 },
  ]);
  assert.deepEqual(
    remoteGroupStatuses(groupRemoteCalls([call("future", "new-state")])),
    [{ status: "interrupted", count: 1 }],
  );
});

test("full-ledger title and round ordinals survive 25 rounds, reloads, and missing windows", () => {
  const calls = Array.from({ length: 25 }, (_, index) =>
    call(`round-${index + 1}`, "completed", {
      title:
        index === 0 ? "Original delegation" : `Changed follow-up ${index + 1}`,
      group_title: "Original delegation",
      round_number: index + 1,
      total_rounds: 25,
      task: { updated_at: index === 0 ? 10000 : index + 1 },
    }),
  );
  const complete = groupRemoteCalls(calls)[0];
  assert.equal(complete.historyTruncated, false);
  assert.equal(
    complete.calls[0].task.task_id,
    "round-25",
    "Refreshing round one must not make it the latest round",
  );
  for (const visible of [
    calls.slice(5),
    [calls[0], calls[12], calls[24]],
    [calls[24]],
  ]) {
    const group = groupRemoteCalls(JSON.parse(JSON.stringify(visible)))[0];
    assert.equal(group.title, "Original delegation");
    assert.equal(group.totalRounds, 25);
    assert.equal(group.metadataComplete, true);
    assert.equal(group.historyTruncated, true);
    assert.equal(group.calls[0].round_number, 25);
    assert.deepEqual(
      group.calls.map((item) => item.round_number),
      visible.map((item) => item.round_number).reverse(),
    );
  }
  calls.push(
    call("round-26", "running", {
      group_title: "Original delegation",
      round_number: 26,
      total_rounds: 26,
    }),
  );
  calls.forEach((item) => (item.total_rounds = 26));
  const next = groupRemoteCalls(calls.slice(6))[0];
  assert.equal(next.title, "Original delegation");
  assert.equal(next.totalRounds, 26);
  assert.equal(next.calls[0].round_number, 26);
  assert.equal(next.calls.at(-1).round_number, 7);
});

test("old hosts and imported empty group titles retain an explicit visible-window fallback", () => {
  const imported = call("imported", "completed", {
    history_only: true,
    group_title: "",
    message: "Imported first instructions. Later text",
  });
  const group = groupRemoteCalls([imported])[0];
  assert.equal(group.title, "Imported first instructions.");
  assert.equal(group.metadataComplete, false);
  assert.equal(group.totalRounds, undefined);
  assert.equal(group.historyTruncated, false);
  const invalid = groupRemoteCalls([
    { ...imported, round_number: 0, total_rounds: 25 },
  ])[0];
  assert.equal(invalid.metadataComplete, false);
  assert.equal(invalid.title, "Imported first instructions.");
  const emptyRoot = groupRemoteCalls([
    { ...imported, history_only: false, round_number: 1, total_rounds: 1 },
  ])[0];
  assert.equal(emptyRoot.metadataComplete, true);
  assert.equal(
    emptyRoot.title,
    "",
    "A genuinely empty authoritative root title must not be renamed from the window",
  );
});

test("parent review does not grant human approval unsupported by the existing form", () => {
  assert.equal(canTakeOverRemoteReview({ review_state: "parent" }), true);
  assert.equal(canTakeOverRemoteReview({ review_state: "human" }), false);
  assert.equal(
    canTakeOverRemoteReview({
      review_state: "parent",
      unavailable: "Original client only",
    }),
    false,
  );
  assert.equal(
    canTakeOverRemoteReview({ review_state: "parent", decisions: [] }),
    false,
  );
  assert.equal(
    canTakeOverRemoteReview({
      review_state: "parent",
      decisions: [{ id: "deny", kind: "deny" }],
    }),
    false,
  );
  assert.equal(
    canTakeOverRemoteReview({
      review_state: "parent",
      decisions: [{ id: "allow", kind: "approve" }],
    }),
    true,
  );
  assert.equal(
    canTakeOverRemoteReview({
      review_state: "parent",
      decisions: [{ id: "input", kind: "submit" }],
    }),
    true,
  );
});

test("rendered trigger reports conversation and execution counts with all current states", async (context) => {
  const navigator = Object.getOwnPropertyDescriptor(globalThis, "navigator");
  Object.defineProperty(globalThis, "navigator", {
    configurable: true,
    value: { languages: ["en"] },
  });
  context.after(() =>
    navigator
      ? Object.defineProperty(globalThis, "navigator", navigator)
      : delete globalThis.navigator,
  );
  const { RemoteCalls } = await import("../src/remote-agents.tsx");
  const { translator } = await import("../src/i18n.ts");
  const calls = [
    call("done", "completed", { task: { conversation_id: "done" } }),
    call("live", "running", { task: { updated_at: 200 } }),
    call("prior", "completed", { task: { updated_at: 100 } }),
    call("needs-check", "running", {
      execution_issue: "unreachable",
      task: { conversation_id: "needs-check" },
    }),
    call("stop-pending", "running", {
      execution_issue: "cleanup_unconfirmed",
      task: { conversation_id: "stop-pending" },
    }),
  ];
  const html = renderToStaticMarkup(
    createElement(RemoteCalls, {
      remote: { calls, contextKey: "account/chat" },
      t: translator("en"),
      onContext() {},
      onError() {},
      onOpenChat() {},
    }),
  );
  assert.match(html, /4 conversations/);
  assert.match(html, /5 executions/);
  assert.match(html, /Stop unconfirmed 1/);
  assert.match(html, /Execution status unverified 1/);
  assert.match(html, /Running 1/);
  assert.match(html, /Completed 1/);
  assert.doesNotMatch(html, /Completed 3/);
});
