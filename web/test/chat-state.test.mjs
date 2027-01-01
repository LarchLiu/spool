import { test } from "node:test";
import assert from "node:assert/strict";
import {
  adoptCreatedChat,
  acceptCommandOperation,
  canControlChat,
  canDeleteChat,
  canEditChat,
  canStopChat,
  optimisticChat,
  reconcile,
  reconcileMetadata,
  prependHistory,
} from "../.test-build/chat-state.js";
import { turnPresentation, workRecoverySource } from "../.test-build/turn-presentation.js";
import { translator } from "../src/i18n.ts";

test("host work recovery actor has an explicit non-human source in all clients' languages", () => {
  for (const [locale, label] of [["en", "Work-authorized automatic recovery"], ["zh-CN", "工作授权自动恢复"], ["ja", "作業の許可に基づく自動復旧"]]) {
    const t = translator(locale);
    assert.equal(workRecoverySource({ actor_kind: "work_recovery", user_id: "real-authorizer" }, t), label);
    for (const actor_kind of [undefined, "user", "bot", "work_recovery_unknown"]) assert.equal(workRecoverySource({ actor_kind }, t), undefined);
  }
});

test("all task assignees can control chat, while regular shared chats stay owner-only", () => {
  const task = {
    automation_chat: true,
    user_id: "alice",
    collaborator_ids: ["alice", "bob"],
  };
  assert.equal(canControlChat(task, "bob"), true);
  assert.equal(canControlChat(task, "charlie"), false);
  assert.equal(
    canControlChat({ ...task, collaborator_ids: ["bob"] }, "alice"),
    false,
  );
  assert.equal(canControlChat({ user_id: "alice" }, "bob"), false);
  assert.equal(canControlChat({ user_id: "alice" }, "alice"), true);
});

test("server-projected permissions override owner and task defaults, including local chats", () => {
  assert.equal(
    canControlChat({ user_id: "alice", can_control: true }, "bob"),
    true,
  );
  assert.equal(
    canControlChat({ user_id: "alice", can_control: false }, "alice"),
    false,
  );
  assert.equal(
    canControlChat(
      { automation_chat: true, collaborator_ids: ["bob"], can_control: false },
      "bob",
    ),
    false,
  );
  assert.equal(canControlChat({ local_session: true }, "bob"), false);
  assert.equal(
    canControlChat({ local_session: true, can_control: true }, "bob"),
    true,
  );
});

test("Antigravity Local 续聊只依赖服务器真实权限，不要求转换或Connect", () => {
  const local = { local_session: true, backend: "acp:antigravity", user_id: "owner" };
  assert.equal(canEditChat(local, "owner"), false);
  assert.equal(canEditChat({ ...local, can_control: true }, "other"), true);
  assert.equal(canEditChat({ ...local, can_edit: true }, "other"), true);
  assert.equal(canEditChat({ ...local, can_control: true, can_edit: false }, "owner"), false);
  assert.equal(canEditChat({ ...local, can_control: false }, "owner"), false);
});

test("meeting notes retain stop-only controls through detail and metadata updates", () => {
  const legacy = { ...chat([running], 10, helloTranscript), project_plugin: "meetings", can_control: true };
  assert.equal(canEditChat(legacy, "alice"), false);
  assert.equal(canStopChat(legacy, "alice"), false);

  const owner = reconcile(legacy, { ...legacy, can_control: false, can_edit: false, can_stop: true });
  assert.equal(canEditChat(owner, "alice"), false);
  assert.equal(canStopChat(owner, "alice"), true);
  const revoked = reconcileMetadata(owner, { id: owner.id, updated_at: 10, can_edit: false, can_stop: false });
  assert.equal(revoked.transcript, owner.transcript);
  assert.equal(canEditChat(revoked, "alice"), false);
  assert.equal(canStopChat(revoked, "alice"), false);

  const ordinary = { ...legacy, project_plugin: undefined, user_id: "bob", can_control: true };
  assert.equal(canEditChat(ordinary, "alice"), true);
  assert.equal(canStopChat(ordinary, "alice"), true);

});

test("permission metadata revokes controls without replacing history at the same revision", () => {
  const previous = {
    ...chat([running], 10, helloTranscript),
    can_control: true,
  };
  const next = reconcileMetadata(previous, {
    id: previous.id,
    updated_at: 10,
    can_control: false,
  });
  assert.equal(canControlChat(next, "alice"), false);
  assert.equal(next.transcript, previous.transcript);
});

test("delegated chat metadata retains its origin and inspection-only controls", () => {
  const previous = { ...chat([running], 10, helloTranscript), origin_kind: "agent_delegation", can_edit: false };
  const metadata = { id: previous.id, updated_at: 11, title: "Answer" };
  const current = reconcileMetadata(previous, metadata);
  assert.equal(current.origin_kind, "agent_delegation");
  assert.equal(canEditChat(current, "alice"), false);
  assert.equal(canDeleteChat(current, "alice"), false);
  assert.equal(current.transcript, previous.transcript);
});

test("a running child can be deleted independently of edit rights, until revoked", () => {
  const owner = { ...chat([running], 10, helloTranscript), origin_kind: "agent_delegation", status: "running", can_edit: false, can_delete: true };
  assert.equal(canEditChat(owner, "alice"), false);
  assert.equal(canDeleteChat(owner, "alice"), true);
  const revoked = reconcileMetadata(owner, { id: owner.id, updated_at: 10, can_delete: false });
  assert.equal(canDeleteChat(revoked, "alice"), false);
  assert.equal(revoked.transcript, owner.transcript);
});

test("Wiki conversation metadata retains its plugin marker without replacing history", () => {
  const previous = { ...chat([running], 10, helloTranscript), project_plugin: "wiki" };
  for (const metadata of [{}, { project_plugin: "wiki" }]) {
    const next = reconcileMetadata(previous, { id: previous.id, updated_at: 11, title: "Answer", ...metadata });
    assert.equal(next.project_plugin, "wiki");
    assert.equal(next.transcript, previous.transcript);
  }
});

test("a late stop snapshot retains projected shared controls after terminal SSE metadata", () => {
  for (const local of [false, true]) {
    const previous = {
      ...chat([running], 10, helloTranscript),
      user_id: local ? "" : "alice",
      local_session: local,
      can_control: true,
    };
    const streamed = reconcileMetadata(previous, {
      id: previous.id,
      updated_at: 11,
      can_control: true,
    });
    const response = {
      ...previous,
      updated_at: 11,
      status: "stopped",
      turns: [{ ...running, status: "stopped" }],
      can_control: true,
    };
    assert.equal(canControlChat(reconcile(streamed, response), "bob"), true);
    assert.equal(
      canControlChat(
        reconcile(streamed, { ...response, can_control: false }),
        "bob",
      ),
      false,
    );
  }
});

const userPart = { role: "user", kind: "text", text: "Hello" };
const answerPart = { role: "assistant", kind: "text", text: "Hi" };
const helloTranscript = { parts: [userPart, answerPart] };
const running = {
  id: "turn-1",
  part_start: 0,
  input_end: 1,
  part_end: 2,
  status: "running",
  started_at: 10,
};

function chat(turns, updated_at = 10, transcript = { parts: [] }) {
  return {
    id: "chat-1",
    project_id: "project-1",
    title: "Hello",
    backend: "codex",
    status: turns.at(-1)?.status || "ready",
    transcript,
    turns,
    updated_at,
  };
}

test("ACP canonical 快照接受同一稳定消息的缩短和清空替换", () => {
  const previous = { ...chat([{ ...running, status: "ready" }], 10, { source: "acp-spool", parts: [userPart, { ...answerPart, id: "stable", text: "long previous reply" }] }), backend: "acp:antigravity" };
  for (const text of ["short", ""]) {
    const parts = [userPart, { ...answerPart, id: "stable", text }];
    const next = { ...previous, updated_at: 11, transcript: { source: "acp-spool", parts } };
    const merged = reconcile(previous, next);
    assert.deepEqual(merged.transcript.parts, parts);
    assert.equal(merged.turns[0].part_end, 2);
    assert.equal(reconcile(merged, previous), merged, "较旧的快照不能恢复替换前正文");
  }
  const empty = reconcile(previous, { ...previous, updated_at: 11, transcript: { source: "acp-spool", parts: [] }, turns: [{ ...previous.turns[0], input_end: 0, part_end: 0 }] });
  assert.deepEqual(empty.transcript.parts, []);
  assert.equal(empty.turns[0].input_end, 0);
  assert.equal(empty.turns[0].part_end, 0);
});

test("ACP 替换不会丢失已补载的早先分页回合", () => {
  const previous = { ...chat([{ ...running, status: "ready" }], 10, { source: "acp-spool", parts: [userPart, answerPart] }), backend: "acp:antigravity" };
  const page = { ...previous, turns: [{ ...running, id: "older", status: "ready", started_at: 1 }], transcript: { source: "acp-spool", parts: [userPart, { ...answerPart, text: "older reply" }] } };
  const loaded = prependHistory(previous, page);
  const next = { ...previous, updated_at: 11, transcript: { source: "acp-spool", parts: [userPart, { ...answerPart, text: "" }] } };
  const merged = reconcile(loaded, next);
  assert.deepEqual(merged.turns.map(turn => turn.id), ["older", "turn-1"]);
  assert.deepEqual(merged.transcript.parts.map(part => part.text), ["Hello", "older reply", "Hello", ""]);
});

function acpOverlapSnapshot(parts, updated_at = 10, status = "ready") {
  return {
    ...chat([{ ...running, status, input_end: 0, part_end: parts.length }], updated_at,
      { source: "acp-spool", source_id: "stable-source", parts }),
    backend: "acp:antigravity",
    history: { before: "older-cursor", has_more: true },
  };
}

const confirmedACPPart = {
  ...answerPart, id: "stable-answer", text: "confirmed answer",
  phase: "final_answer", text_origin: "model",
};

test("ACP 重叠旧页保留已确认正文和来源，实时快照仍可权威替换", () => {
  for (const status of ["running", "ready"]) {
    const previous = acpOverlapSnapshot([confirmedACPPart], 10, status);
    for (const text of [confirmedACPPart.text, "confirmed", null]) {
      const parts = text === null ? [] : [{ ...answerPart, id: confirmedACPPart.id, text }];
      const page = acpOverlapSnapshot(parts, 9, status);
      page.history = { has_more: false };
      const merged = prependHistory(previous, page);
      assert.equal(merged.transcript.parts.length, 1);
      assert.equal(merged.transcript.parts[0].text, confirmedACPPart.text);
      assert.equal(merged.transcript.parts[0].text_origin, "model");
      assert.equal(merged.transcript.parts[0].phase, "final_answer");
      assert.equal(turnPresentation(merged.transcript.parts, status === "running").allModelAnswer, true);
      assert.equal(merged.turns[0].part_start, 0);
      assert.equal(merged.turns[0].input_end, 0);
      assert.equal(merged.turns[0].part_end, 1);
      assert.equal(merged.updated_at, 10);
      assert.deepEqual(merged.history, page.history);
      assert.deepEqual(previous.transcript.parts, [confirmedACPPart], "归并不能修改原快照");
      assert.deepEqual(reconcile(previous, { ...page, updated_at: 11 }).transcript.parts, parts,
        "实时权威快照不能恢复旧正文或来源");
    }
  }
});

test("ACP 重叠旧页按文件顺序去重并重排输入和正文范围", () => {
  const previous = {
    ...acpOverlapSnapshot([userPart, confirmedACPPart, userPart, answerPart]),
    turns: [
      { ...running, status: "ready" },
      { ...running, id: "tail", status: "ready", part_start: 2, input_end: 3, part_end: 4 },
    ],
  };
  const page = {
    ...acpOverlapSnapshot([userPart, answerPart, userPart,
      { ...answerPart, id: confirmedACPPart.id, text: "confirmed" }], 9),
    turns: [{ ...running, id: "older", status: "ready" },
      { ...running, status: "ready", part_start: 2, input_end: 3, part_end: 4 }],
  };
  const actual = prependHistory(previous, page);
  assert.deepEqual(actual.turns.map(turn => [turn.id, turn.part_start, turn.input_end, turn.part_end]),
    [["older", 0, 1, 2], ["turn-1", 2, 3, 4], ["tail", 4, 5, 6]]);
  assert.equal(actual.transcript.parts[3].text, confirmedACPPart.text);
  assert.equal(actual.transcript.parts[3].text_origin, "model");
  assert.equal(actual.transcript.parts[4], previous.transcript.parts[2]);
  assert.equal(actual.transcript.parts[5], previous.transcript.parts[3]);
});

test("ACP 重叠旧页不把新增、改写、身份变化或冲突来源提升为模型正文", () => {
  const previous = acpOverlapSnapshot([confirmedACPPart]);
  for (const part of [
    { ...answerPart, id: confirmedACPPart.id, text: "confirmed answer plus unknown" },
    { ...answerPart, id: confirmedACPPart.id, text: "untrusted answer" },
    { ...answerPart, id: confirmedACPPart.id, text: "changed" },
    { ...answerPart, id: "different-answer", text: confirmedACPPart.text },
    { ...answerPart, id: confirmedACPPart.id, text: "command", text_origin: "local_command" },
  ]) {
    const withTail = acpOverlapSnapshot([confirmedACPPart, { ...confirmedACPPart, id: "tail" }]);
    for (const before of [previous, withTail]) {
      const parts = prependHistory(before, acpOverlapSnapshot([part], 9)).transcript.parts;
      assert.equal(parts.length, 1);
      const actual = parts[0];
      assert.equal(actual.text, part.text);
      assert.equal(actual.text_origin, part.text_origin);
      if (part.text === "changed") assert.equal(actual.phase, undefined);
      assert.equal(turnPresentation([actual], false).allModelAnswer, false);
    }
  }
  const unknown = { ...confirmedACPPart };
  delete unknown.text_origin;
  const attributedPrefix = { ...confirmedACPPart, text: "confirmed" };
  const actual = prependHistory(acpOverlapSnapshot([unknown]), acpOverlapSnapshot([attributedPrefix], 9)).transcript.parts[0];
  assert.equal(actual.text, unknown.text);
  assert.equal(actual.text_origin, undefined, "已确认的短前缀不能为旧未知后缀补来源");
});

test("历史续聊来源切换保留确认回合的展示身份，但正文和分页仍完全采用新来源", () => {
  const baselineTurn = { ...running, id: "native-before", status: "completed" };
  const baseline = { ...chat([baselineTurn], 10, { source: "antigravity-native", source_id: "native-v1", parts: helloTranscript.parts }),
    backend: "acp:antigravity", native_history: { source_id: "native-session", status: "complete" } };
  const pending = optimisticChat(baseline, baseline.project_id, { ...running, id: "pending-follow" }, [{ ...userPart, text: "Follow up" }]);
  const live = { ...baseline, updated_at: 11, status: "running",
    turns: [baselineTurn, { ...running, id: "live-follow", part_start: 2, input_end: 3, part_end: 4 }],
    transcript: { source: "acp-spool", source_id: "live-batch", parts: [...helloTranscript.parts, { ...userPart, text: "Follow up" }, { ...answerPart, text: "Live answer" }] },
    history: { before: "live-page", has_more: true } };
  const accepted = reconcile(pending, live);
  assert.equal(accepted.turns.at(-1).render_key, "pending-follow");
  assert.equal(accepted.transcript, live.transcript);
  assert.equal(accepted.history, live.history);
  assert.equal(live.turns.at(-1).render_key, undefined, "不修改收到的快照");
  const native = { ...live, updated_at: 12, status: "completed", turns: [live.turns[1]],
    transcript: { source: "antigravity-native", source_id: "native-v2", parts: live.transcript.parts.slice(2) },
    history: { before: "native-page", has_more: false } };
  native.turns = [{ ...native.turns[0], status: "completed", part_start: 0, input_end: 1, part_end: 2 }];
  const settled = reconcile(accepted, native);
  assert.deepEqual(settled.turns.map(turn => [turn.id, turn.render_key]), [["live-follow", "pending-follow"]]);
  assert.equal(settled.transcript, native.transcript, "不恢复新来源未包含的旧正文");
  assert.equal(settled.history, native.history);
  const empty = { ...native, updated_at: 13, transcript: { ...native.transcript, source_id: "native-v3", parts: [] },
    turns: [{ ...native.turns[0], input_end: 0, part_end: 0 }] };
  const replaced = reconcile(settled, empty);
  assert.equal(replaced.turns[0].render_key, "pending-follow");
  assert.equal(replaced.transcript, empty.transcript, "合法清空仍立即生效");
});

test("不同原生会话或未知来源不把乐观回合绑定到新来源", () => {
  const baseline = { ...chat([{ ...running, status: "completed" }], 10, { source: "antigravity-native", source_id: "old-source", parts: helloTranscript.parts }),
    backend: "acp:antigravity", native_history: { source_id: "native-old", status: "complete" } };
  const pending = optimisticChat(baseline, baseline.project_id, { ...running, id: "pending-follow" }, [userPart]);
  for (const source of ["acp-spool", "codex-native"]) {
    const next = { ...baseline, updated_at: 11, native_history: { source_id: "native-other", status: "pending" },
      turns: [{ ...running, id: "foreign-turn" }], transcript: { source, source_id: "new-source", parts: helloTranscript.parts } };
    assert.equal(reconcile(pending, next), next);
    assert.equal(next.turns[0].render_key, undefined);
  }
});

test("Antigravity live batches stay single-copy until native history atomically replaces them", () => {
  const baselineTurn = { ...running, id: "native-before", status: "completed" };
  const baseline = {
    ...chat([baselineTurn], 10, { source: "antigravity-native", source_id: "native-baseline", parts: helloTranscript.parts }),
    backend: "acp:antigravity",
  };
  const liveTurn = { ...running, id: "live-turn", user_id: "alice", part_start: 2, input_end: 3, part_end: 4 };
  const live = {
    ...baseline, updated_at: 11, status: "running", turns: [baselineTurn, liveTurn],
    transcript: { source: "acp-spool", source_id: "live-batch", parts: [
      ...helloTranscript.parts,
      { ...userPart, text: "Follow up", user_id: "alice" },
      { ...answerPart, id: "live-message", text: "Long streamed answer" },
    ] },
    history: { before: "live-page", has_more: true },
  };
  let current = reconcile(baseline, live);
  const progress = {
    ...live, updated_at: 12,
    transcript: { ...live.transcript, parts: [...live.transcript.parts.slice(0, 3), { ...live.transcript.parts[3], text: "short" }] },
  };
  current = reconcile(current, progress);
  assert.equal(current.transcript.source_id, "live-batch");
  assert.deepEqual(current.turns.map(turn => turn.id), ["native-before", "live-turn"]);
  assert.deepEqual(current.transcript.parts.map(part => part.text), ["Hello", "Hi", "Follow up", "short"]);
  assert.equal(reconcile(current, JSON.parse(JSON.stringify(progress))), current, "replayed live snapshots do not duplicate turns or parts");

  const oldPage = {
    ...baseline, turns: [{ ...baselineTurn, id: "older-spool" }],
    transcript: { source: "acp-spool", source_id: "live-batch", parts: helloTranscript.parts },
    history: { has_more: false },
  };
  current = prependHistory(current, oldPage);
  assert.deepEqual(current.turns.map(turn => turn.id), ["older-spool", "native-before", "live-turn"]);
  const native = {
    ...baseline, updated_at: 13, status: "completed",
    turns: [baselineTurn, { ...running, id: "native-after", status: "completed", part_start: 2, input_end: 3, part_end: 4 }],
    transcript: { source: "antigravity-native", source_id: "native-complete", parts: [
      ...helloTranscript.parts, { ...userPart, text: "Follow up" }, { ...answerPart, text: "Native final answer" },
    ] },
    history: { before: "native-page", has_more: true },
  };
  current = reconcile(current, native);
  assert.equal(current, native, "the new source replaces loaded pages, live content, turn IDs and cursor together");
  assert.deepEqual(current.turns.map(turn => turn.id), ["native-before", "native-after"]);
  assert.equal(current.turns.some(turn => turn.user_id === "alice"), false, "unmapped native actors do not inherit the live operator");
  assert.equal(current.transcript.parts.some(part => part.user_id === "alice"), false);
  for (const stale of [baseline, live, progress]) assert.equal(reconcile(current, stale), current, "older snapshots cannot revive a retired source");
  for (const updated_at of [10, 14]) assert.equal(prependHistory(current, { ...oldPage, updated_at }), current, "retired source pages are rejected regardless of revision");
});

test("command result snapshots replace the notice list without creating transcript parts or turns", () => {
  const current = { ...chat([], 10), command_results: [], queued_messages: [] };
  const results = [
    { id: "queued-goal", client_message_id: "client-goal", command: "/goal", message: "No goal set.", created_at: 11 },
    { id: "queued-plan", command: "/plan", message: "Plan mode enabled.", created_at: 12 },
  ];
  const received = reconcile(current, { ...current, updated_at: 12, command_results: results });
  assert.deepEqual(received.command_results, results);
  assert.deepEqual(received.turns, []);
  assert.deepEqual(received.transcript.parts, []);
  const reconnected = reconcile(received, JSON.parse(JSON.stringify(received)));
  assert.equal(reconnected, received);
  const bounded = reconcile(received, { ...received, updated_at: 13, command_results: results.slice(1) });
  assert.deepEqual(bounded.command_results, results.slice(1));
  assert.equal(reconcile(bounded, received), bounded);
  const cleared = reconcile(bounded, { ...bounded, updated_at: 14, command_results: [] });
  assert.deepEqual(cleared.command_results, []);
  assert.deepEqual(cleared.turns, []);
  assert.deepEqual(cleared.transcript.parts, []);
  assert.deepEqual(prependHistory(received, { ...current, command_results: [] }).command_results, results);
});

test("command result metadata handles empty chats and preserves legacy frames and model history", () => {
  const results = [{ id: "queued-goal", command: "/goal clear", message: "No goal set.", created_at: 11 }];
  for (const current of [chat([], 10), chat([running], 10, helloTranscript)]) {
    const received = reconcileMetadata(current, { id: current.id, updated_at: 11, command_results: results });
    assert.deepEqual(received.command_results, results);
    assert.equal(received.turns, current.turns);
    assert.equal(received.transcript, current.transcript);
    const legacy = reconcileMetadata(received, { id: current.id, updated_at: 12 });
    assert.equal(legacy.command_results, results);
    assert.equal(reconcileMetadata(legacy, { id: current.id, updated_at: 10, command_results: [] }), legacy);
    assert.deepEqual(reconcileMetadata(legacy, { id: current.id, updated_at: 13, command_results: [] }).command_results, []);
  }
});

test("control metadata updates empty chats without turns and distinguishes absent from explicitly empty settings", () => {
  const previous = { ...chat([], 10), backend: "claude", model: "old-model", reasoning_effort: "high", permission_mode: "acceptEdits" };
  const plan = reconcileMetadata(previous, { id: previous.id, updated_at: 10, permission_mode: "plan" });
  assert.equal(plan.permission_mode, "plan");
  assert.equal(plan.backend, "claude");
  assert.equal(plan.model, "old-model");
  assert.equal(plan.reasoning_effort, "high");
  const model = reconcileMetadata(plan, { id: previous.id, updated_at: 11, backend: "claude", model: "new-model", reasoning_effort: "", permission_mode: "plan" });
  assert.equal(model.model, "new-model");
  assert.equal(model.reasoning_effort, "");
  const cleared = reconcileMetadata(model, { id: previous.id, updated_at: 12, model: "", reasoning_effort: "", permission_mode: "" });
  for (const key of ["model", "reasoning_effort", "permission_mode"]) assert.equal(cleared[key], "");
  assert.equal(cleared.backend, "claude");
  assert.equal(cleared.turns, previous.turns);
  assert.equal(cleared.transcript, previous.transcript);
  assert.deepEqual(cleared.turns, []);
  const legacy = reconcileMetadata(cleared, { id: previous.id, updated_at: 13, title: "Renamed" });
  for (const key of ["model", "reasoning_effort", "permission_mode"]) assert.equal(legacy[key], "");
  assert.equal(reconcileMetadata(legacy, { ...previous, updated_at: 12 }), legacy);
  assert.equal(reconcileMetadata(legacy, { ...previous, id: "other", updated_at: 20 }), legacy);
  assert.equal(reconcile(legacy, JSON.parse(JSON.stringify(legacy))), legacy);
});

test("equivalent snapshot revisions keep detail and history references without hiding live updates", () => {
  const current = chat([running], 10, helloTranscript);
  const duplicate = JSON.parse(JSON.stringify(current));
  duplicate.transcript.parts[1] = { text: "Hi", kind: "text", role: "assistant" };
  assert.equal(reconcile(current, duplicate), current);

  const priorTurn = { ...running, id: "older", status: "completed", part_end: 1 };
  const loaded = {
    ...current,
    history: { before: "previous-page", has_more: true },
    turns: [priorTurn, { ...running, part_start: 1, input_end: 2, part_end: 3 }],
    transcript: { parts: [userPart, ...helloTranscript.parts] },
  };
  const window = { ...duplicate, history: { before: "older", has_more: true } };
  assert.equal(reconcile(loaded, window), loaded);

  window.turns[0].pending_approval = { id: "approval", title: "Confirm change" };
  window.transcript.parts[1].text = "Hi, the draft is ready";
  const changed = reconcile(loaded, window);
  assert.equal(changed.turns.at(-1).pending_approval.id, "approval");
  assert.equal(changed.transcript.parts.at(-1).text, "Hi, the draft is ready");
});

test("a new native source replaces a paged fallback and rejects its in-flight pages", () => {
  const stale = { ...running, id: "fallback-turn", status: "completed", part_end: 1 };
  const real = { ...stale, id: "worktree-turn" };
  const active = { ...running, part_start: 1, input_end: 2 };
  const previous = {
    ...chat([stale, active], 10, { source_id: "fallback", parts: [answerPart, userPart] }),
    history: { before: "old-page", has_more: true },
  };
  const next = {
    ...chat([real, active], 10, { source_id: "worktree", parts: [{ ...answerPart, text: "Worktree history" }, userPart] }),
    history: { before: "worktree-page", has_more: true },
  };
  assert.deepEqual(reconcile(previous, next), next);
  assert.deepEqual(prependHistory(next, previous), next);
  const optimistic = optimisticChat(previous, previous.project_id, active, [userPart]);
  assert.equal(optimistic.transcript.source_id, "fallback");
});

test("DSH history versions replace loaded pages and authoritative bodies under one stable source", () => {
  const snapshot = (version, ids, text, updated_at = 10) => ({
    ...chat(ids.map((id, index) => ({ ...running, id, status: id === "live" ? "running" : "completed", render_key: id === "live" ? "stable-live" : undefined,
      part_start: index, input_end: index, part_end: index + 1 })), updated_at,
    { source: "dsh-native", source_id: "home-session", parts: text.map(value => ({ ...answerPart, text: value })) }),
    backend: "deepseek-harness", native_history: { source_id: "home-session", version, status: "complete" },
    history: { before: "same-cursor", has_more: true },
  });
  const previous = snapshot("header:10", ["older", "live"], ["Removed by compaction", "Long previous answer"]);
  const unchanged = snapshot("header:10", ["live"], ["Long previous answer"]);
  assert.deepEqual(reconcile(previous, unchanged).turns.map(turn => turn.id), ["older", "live"], "same-version tail snapshots keep loaded pages");
  for (const text of ["short", ""]) {
    const next = snapshot("header:11", ["live"], [text]);
    const metadata = reconcileMetadata(previous, { id: previous.id, updated_at: 10, title: "Renamed", native_history: next.native_history });
    assert.equal(metadata.native_history.version, "header:10", "metadata cannot relabel the rendered body before a snapshot");
    assert.equal(metadata.title, "Renamed");
    const current = reconcile(metadata, next);
    assert.deepEqual(current, next, "changed native history is authoritative even at the same updated_at");
    assert.equal(current.transcript.source_id, previous.transcript.source_id);
    for (const updated_at of [9, 10, 12]) assert.equal(prependHistory(current, { ...previous, updated_at }), current, "late old-version pages never reintroduce replaced turns or text");
    const page = snapshot("header:11", ["older-current"], ["Current older history"]);
    assert.deepEqual(prependHistory(current, page).turns.map(turn => turn.id), ["older-current", "live"]);
    assert.equal(prependHistory(current, { ...page, native_history: undefined }), current, "unversioned pages cannot be mixed into a versioned history");
  }
  const empty = snapshot("header:12", [], []);
  assert.deepEqual(reconcile(previous, empty), empty, "a replacement may remove every old turn");
});

test("DSH metadata preserves the rendered native source until its body arrives", () => {
  const previous = { ...chat([running], 10, helloTranscript), backend: "deepseek-harness",
    native_history: { source_id: "old-source", version: "same-version", status: "available" } };
  const native_history = { source_id: "new-source", version: "same-version", status: "available" };
  const metadata = reconcileMetadata(previous, { id: previous.id, updated_at: 11, native_history });
  assert.equal(metadata.native_history, previous.native_history);
  const next = { ...previous, updated_at: 11, native_history, turns: [], transcript: { parts: [] } };
  assert.equal(reconcile(metadata, next), next);
});

const compactOperation = { id: "11111111-2222-4333-8444-555555555555", command: "/shrink-context", status: "preparing", started_at: 1700000000000 };

test("command operation metadata restores real lifecycle independently of Turns, preserving legacy omissions", () => {
  const previous = { ...chat([], 10), backend: "deepseek-harness", command_operation: null };
  const restored = reconcileMetadata(previous, { id: previous.id, updated_at: 11, command_operation: compactOperation });
  assert.deepEqual(restored.command_operation, compactOperation);
  assert.equal(restored.transcript, previous.transcript);
  assert.deepEqual(restored.turns, []);
  assert.equal(restored.status, "ready");
  assert.deepEqual(reconcileMetadata(restored, { id: previous.id, updated_at: 12 }).command_operation, compactOperation);
  assert.equal(reconcileMetadata(restored, { id: previous.id, updated_at: 12, command_operation: null }).command_operation, null);
  const cancelling = reconcile(restored, { ...restored, command_operation: { ...compactOperation, status: "cancelling" } });
  assert.equal(reconcile(cancelling, { ...cancelling, command_operation: compactOperation }).command_operation.status, "cancelling");
  assert.equal(acceptCommandOperation(cancelling, compactOperation).command_operation.status, "cancelling");
});

test("terminal public UUIDs defeat late 202 acknowledgements and active metadata/full snapshots", () => {
  const previous = { ...chat([], 10), backend: "deepseek-harness", command_operation: compactOperation };
  for (const status of ["completed", "failed", "stopped", "unknown"]) {
    const result = { id: compactOperation.id, command: compactOperation.command, status, history_status: "unverified", message: "Native result", created_at: 11 };
    const terminal = reconcileMetadata(previous, { id: previous.id, updated_at: 11, command_operation: null, command_results: [result] });
    assert.equal(acceptCommandOperation(terminal, compactOperation).command_operation, null);
    const late = reconcile(terminal, { ...terminal, command_operation: compactOperation, command_results: [] });
    assert.equal(late.command_operation, null);
    assert.deepEqual(late.command_results, [result]);
    const repeated = reconcile(late, { ...late, command_operation: compactOperation, command_results: [] });
    assert.equal(repeated.command_operation, null, "连续迟到快照不能复活已完成的 operation");
    assert.deepEqual(repeated.command_results, [result]);
    assert.equal(acceptCommandOperation(repeated, compactOperation).command_operation, null, "迟到 202 仍受终态 tombstone 保护");
    const lateMetadata = reconcileMetadata(terminal, { id: previous.id, updated_at: 11, command_operation: { ...compactOperation, status: "running" } });
    assert.equal(lateMetadata.command_operation, null);
    assert.deepEqual(lateMetadata.turns, []);
    assert.equal(reconcile(terminal, { ...previous, updated_at: 10 }), terminal);
  }
  const newer = { ...previous, command_operation: { ...compactOperation, id: "66666666-2222-4333-8444-555555555555", started_at: compactOperation.started_at + 1 } };
  assert.equal(acceptCommandOperation(newer, compactOperation).command_operation, newer.command_operation);
});

test("terminal compact metadata cannot advance body versions; native revision GET replaces compacted turns and pages", () => {
  const previous = { ...chat([{ ...running, status: "completed" }], 10, helloTranscript), backend: "deepseek-harness",
    command_operation: compactOperation, native_history: { source_id: "same-native", version: "old", status: "complete" },
    history: { before: "old-page", has_more: true } };
  const result = { id: compactOperation.id, command: compactOperation.command, status: "completed", history_status: "confirmed", message: "Compacted", created_at: 11 };
  const native_history = { ...previous.native_history, version: "new" };
  const metadata = reconcileMetadata(previous, { id: previous.id, updated_at: 11, native_history, command_operation: null, command_results: [result] });
  assert.equal(metadata.native_history, previous.native_history);
  assert.equal(metadata.transcript, previous.transcript);
  const snapshot = { ...metadata, native_history, transcript: { source: "dsh-native", source_id: "same-native", parts: [{ ...answerPart, text: "summary" }] },
    turns: [], history: { has_more: false } };
  const compacted = reconcile(metadata, snapshot);
  assert.equal(compacted, snapshot);
  assert.deepEqual(compacted.transcript.parts.map(part => part.text), ["summary"]);
  assert.deepEqual(compacted.turns, []);
  assert.equal(prependHistory(compacted, previous), compacted);
});

test("late final phase metadata survives reconciliation with a longer streamed message", () => {
  const part = {
    ...answerPart,
    id: "message",
    text: "Complete streamed answer",
  };
  const previous = chat([running], 10, { parts: [userPart, part] });
  const next = chat([running], 11, {
    parts: [userPart, { ...part, text: "Complete", phase: "final_answer" }],
  });
  const merged = reconcile(previous, next);
  assert.equal(merged.transcript.parts[1].text, part.text);
  assert.equal(merged.transcript.parts[1].phase, "final_answer");
});

test("a same-revision snapshot cannot erase an already received final phase", () => {
  const part = { ...answerPart, id: "message", phase: "final_answer" };
  const previous = chat([running], 10, { parts: [userPart, part] });
  const unphased = { ...answerPart, id: "message" };
  const next = chat([running], 10, { parts: [userPart, unphased] });
  assert.equal(
    reconcile(previous, next).transcript.parts[1].phase,
    "final_answer",
  );
});

test("a steering message the model has yet to take is the server's to move or withdraw", () => {
  const steer = { role: "user", kind: "text", text: "Change course", timestamp: 15 };
  const waiting = { ...steer, pending: true };
  const texts = (value) => value.transcript.parts.map((part) => part.text);
  const turn = (parts, status = "running") => ({ ...running, status, part_end: parts });
  const shown = chat([turn(3)], 10, { parts: [userPart, answerPart, waiting] });
  // It went back to the queue while the turn runs, or when the turn stopped.
  for (const status of ["running", "stopped"]) {
    const withdrawn = reconcile(shown, chat([turn(2, status)], 11, helloTranscript));
    assert.deepEqual(texts(withdrawn), ["Hello", "Hi"], status);
    assert.equal(withdrawn.turns[0].part_end, 2);
    assert.equal(withdrawn.turns[0].input_end, 1);
  }
  // The model took it after more output: it is shown once, where it joined.
  const more = { role: "assistant", kind: "text", text: " there" };
  const taken = reconcile(shown, chat([turn(4)], 11, { parts: [userPart, answerPart, more, steer] }));
  assert.deepEqual(texts(taken), ["Hello", "Hi", " there", "Change course"]);
  assert.equal(taken.transcript.parts.some((part) => part.pending), false);
  // A snapshot that lags the stream replaces neither the output nor the message.
  const ahead = chat([turn(4)], 10, { parts: [userPart, answerPart, more, waiting] });
  for (const parts of [[userPart, answerPart], [userPart, answerPart, waiting], []])
    assert.deepEqual(texts(reconcile(ahead, chat([turn(parts.length)], 10, { parts }))), ["Hello", "Hi", " there", "Change course"]);
  // Once the turn has ended nothing waits on it, even before its history is read.
  const ended = reconcile(ahead, chat([{ ...running, status: "completed", part_end: 0, input_end: 0 }], 11));
  assert.deepEqual(texts(ended), ["Hello", "Hi", " there"]);
  assert.equal(ended.turns[0].input_end, 1);
});

test("live metadata updates PRs and task controls without replacing streamed content", () => {
  const previous = {
    ...chat([running], 10, helloTranscript),
    automation_chat: true,
    collaborator_ids: ["alice"],
  };
  const artifacts = [
    { type: "pull_request", url: "https://github.com/o/r/pull/81" },
  ];
  const next = reconcileMetadata(previous, {
    id: previous.id,
    updated_at: 11,
    automation_chat: true,
    collaborator_ids: ["bob"],
    artifacts,
  });
  assert.deepEqual(next.artifacts, artifacts);
  assert.equal(canControlChat(next, "bob"), true);
  assert.equal(canControlChat(next, "alice"), false);
  assert.equal(next.status, "running");
  assert.equal(next.turns, previous.turns);
  assert.equal(next.transcript, previous.transcript);
  const cleared = reconcileMetadata(next, {
    id: next.id,
    updated_at: 12,
    automation_chat: true,
  });
  assert.deepEqual(cleared.collaborator_ids, []);
  assert.deepEqual(cleared.artifacts, []);
  assert.equal(canControlChat(cleared, "bob"), false);
});

test("metadata ignores old revisions and other chats, and never creates a chat", () => {
  const previous = chat([running]);
  assert.equal(
    reconcileMetadata(previous, { id: previous.id, updated_at: 9 }),
    previous,
  );
  assert.equal(
    reconcileMetadata(previous, { id: "other-chat", updated_at: 20 }),
    previous,
  );
  assert.equal(
    reconcileMetadata(null, { id: previous.id, updated_at: 20 }),
    null,
  );
});

test("native title metadata updates the heading/sidebar without replaying history", () => {
  const previous = chat([running], 10, helloTranscript);
  const next = reconcileMetadata(previous, {
    id: previous.id,
    title: "Title from the native session",
    updated_at: previous.updated_at,
  });
  assert.equal(next.title, "Title from the native session");
  assert.equal(next.updated_at, previous.updated_at);
  assert.equal(next.turns, previous.turns);
  assert.equal(next.transcript, previous.transcript);
  assert.equal(next.status, previous.status);
  assert.equal(
    reconcileMetadata(next, { id: next.id, updated_at: 11 }).title,
    next.title,
  );
  assert.equal(
    reconcileMetadata(next, { id: next.id, title: "Stale", updated_at: 9 }),
    next,
  );
});

test("a turn replay at the metadata revision still delivers a pending approval", () => {
  const previous = chat([running], 10, helloTranscript);
  const metadata = reconcileMetadata(previous, {
    id: previous.id,
    updated_at: 20,
  });
  const turn = {
    ...running,
    pending_approval: { id: "approval-1", title: "Allow command?" },
  };
  assert.equal(
    reconcile(metadata, { ...metadata, updated_at: 10, turns: [turn] }),
    metadata,
  );
  const replay = reconcile(metadata, { ...metadata, turns: [turn] });
  assert.equal(replay.turns[0].pending_approval.id, "approval-1");
  assert.deepEqual(replay.transcript, metadata.transcript);
});

test("late REST acknowledgement cannot undo a completed SSE turn", () => {
  const completed = { ...running, status: "completed", finished_at: 20 };
  const previous = chat([completed], 20, {
    parts: [userPart, { ...answerPart, text: "Hi there" }],
  });
  assert.deepEqual(
    reconcile(previous, chat([running], 10, helloTranscript)),
    previous,
  );
  assert.equal(
    reconcile(previous, chat([running], 20, helloTranscript)).status,
    "completed",
  );
});

test("a stale snapshot cannot erase an optimistic user message", () => {
  const pending = {
    ...running,
    id: "pending-1",
    part_start: 2,
    input_end: 3,
    part_end: 3,
  };
  const completed = { ...running, status: "completed" };
  const previous = chat([completed, pending], 10, {
    parts: [...helloTranscript.parts, { ...userPart, text: "Next" }],
  });
  const result = reconcile(previous, chat([completed], 10, helloTranscript));
  assert.equal(result.turns.at(-1).id, "pending-1");
  assert.equal(result.status, "running");
  assert.equal(result.transcript.parts.at(-1).text, "Next");
});

test("server acknowledgement keeps the pending render key without duplicating the turn", () => {
  const pending = { ...running, id: "pending-1" };
  const result = reconcile(
    chat([pending], 9, helloTranscript),
    chat([running], 10, helloTranscript),
  );
  assert.deepEqual(result.turns, [{ ...running, render_key: pending.id }]);
  const replay = reconcile(result, chat([running], 11, helloTranscript));
  assert.equal(replay.turns[0].render_key, pending.id);
  assert.equal(replay.turns[0].id, running.id);
});

test("only the newest new server turn adopts the optimistic render key", () => {
  const pending = optimisticChat(null, "project-1", { ...running, id: "pending-1" }, [userPart]);
  pending.id = "chat-1";
  const older = { ...running, id: "older", status: "completed" };
  const result = reconcile(pending, chat([
    older,
    { ...running, part_start: 2, input_end: 3, part_end: 4 },
  ], 11, { parts: [...helloTranscript.parts, ...helloTranscript.parts] }));
  assert.deepEqual(result.turns.map(turn => [turn.id, turn.render_key]), [
    ["older", undefined], [running.id, "pending-1"],
  ]);
  assert.equal(pending.turns[0].render_key, undefined, "reconciliation does not mutate the pending turn");
});

test("shorter running snapshots do not remove streamed transcript text", () => {
  const previous = chat([running], 10, {
    parts: [userPart, { ...answerPart, text: "Hi there" }],
  });
  const result = reconcile(previous, chat([running], 10, helloTranscript));
  assert.equal(result.transcript.parts[1].text, "Hi there");
});

test("metadata-only completion stops the spinner without erasing live content", () => {
  const previous = chat([running], 10, {
    parts: [userPart, { ...answerPart, text: "streamed answer" }],
  });
  const persisted = {
    ...chat(
      [
        {
          ...running,
          status: "completed",
          finished_at: 30,
          part_end: 0,
          input_end: 0,
        },
      ],
      30,
    ),
    status: "completed",
  };
  const result = reconcile(previous, persisted);
  assert.equal(result.status, "completed");
  assert.equal(result.turns[0].status, "completed");
  assert.equal(result.turns[0].part_end, 2);
  assert.equal(result.transcript.parts[1].text, "streamed answer");
});

test("same-revision snapshots cannot remove a newly streamed turn", () => {
  const first = { ...running, status: "completed" };
  const second = {
    ...running,
    id: "turn-2",
    part_start: 2,
    input_end: 3,
    part_end: 4,
  };
  assert.equal(reconcile(chat([first, second]), chat([first])).turns.length, 2);
});

test("switching chats never merges another conversation", () => {
  const next = { ...chat([]), id: "chat-2" };
  assert.deepEqual(reconcile(chat([running], 10, helloTranscript), next), next);
});

test("first send can display a user message before a chat exists", () => {
  const turn = {
    ...running,
    id: "pending-first",
    backend: "codex",
    requested_model: "chosen-model",
    reasoning_effort: "high",
  };
  const pending = optimisticChat(null, "project-1", turn, [userPart]);
  assert.equal(pending.project_id, "project-1");
  assert.equal(pending.status, "running");
  assert.equal(pending.model, "chosen-model");
  assert.equal(pending.reasoning_effort, "high");
  assert.equal(pending.turns[0].part_end, 1);
  assert.deepEqual(pending.transcript.parts, [userPart]);
});

test("chat creation preserves the first message until REST or SSE acknowledges it", () => {
  const turn = {
    ...running,
    id: "pending-first",
    backend: "claude",
    requested_model: "chosen-claude",
    reasoning_effort: "",
  };
  const pending = optimisticChat(null, "project-1", turn, [userPart]);
  const created = {
    ...chat([], 20),
    backend: "claude",
    transcript: { parts: [userPart] },
  };
  const adopted = adoptCreatedChat(pending, created);
  assert.equal(adopted.id, created.id);
  assert.equal(adopted.backend, "claude");
  assert.equal(adopted.model, "chosen-claude");
  assert.deepEqual(adopted.turns, [pending.turns[0]]);
  assert.equal(adopted.status, "running");
  assert.deepEqual(reconcile(adopted, created).turns, [pending.turns[0]]);
  const accepted = { ...turn, id: "server-first", part_end: 1 };
  const acknowledged = reconcile(adopted, {
    ...created,
    turns: [accepted],
    transcript: { parts: [userPart] },
  });
  assert.deepEqual(acknowledged.turns, [{ ...accepted, render_key: turn.id }]);
});

test("later sends append to the existing chat without changing its identity or history", () => {
  const previous = chat(
    [{ ...running, status: "completed" }],
    10,
    helloTranscript,
  );
  const nextPart = { ...userPart, text: "Next" };
  const turn = { ...running, id: "pending-next" };
  const pending = optimisticChat(previous, previous.project_id, turn, [
    nextPart,
  ]);
  assert.equal(pending.id, previous.id);
  assert.equal(pending.updated_at, previous.updated_at);
  assert.equal(pending.turns.at(-1).part_start, 2);
  assert.deepEqual(pending.transcript.parts, [
    ...helloTranscript.parts,
    nextPart,
  ]);
  assert.equal(previous.turns.length, 1);
});

test("cross-agent acknowledgement adopts a new independent chat without merging the original", () => {
  const previous = chat(
    [{ ...running, status: "completed", backend: "codex" }],
    10,
    helloTranscript,
  );
  const pending = optimisticChat(
    previous,
    previous.project_id,
    { ...running, id: "pending-switch", backend: "claude" },
    [userPart],
  );
  const converted = {
    ...chat(
      [{ ...running, id: "new-native-turn", backend: "claude" }],
      20,
      helloTranscript,
    ),
    id: "new-chat",
    backend: "claude",
  };
  assert.equal(reconcile(pending, converted), converted);
  assert.equal(previous.id, "chat-1");
  assert.equal(previous.backend, "codex");
});

function nativeSnapshot(ids, times = ids.map(() => 0), revision = 20) {
  const parts = ids.flatMap((id) => [
    { ...userPart, text: "input-" + id },
    { ...answerPart, text: "answer-" + id },
  ]);
  return {
    ...chat(
      ids.map((id, i) => ({
        ...running,
        id,
        status: "completed",
        started_at: times[i],
        part_start: i * 2,
        input_end: i * 2 + 1,
        part_end: i * 2 + 2,
      })),
      revision,
      { parts, source: "codex-native" },
    ),
  };
}

function pagedSnapshot(ids, before, has_more = true, revision = 20) {
  return {
    ...nativeSnapshot(ids, undefined, revision),
    history: { before, has_more },
  };
}

test("older pages prepend in file order and survive newer tail snapshots", () => {
  const latest = pagedSnapshot(["three", "four"], "before-three");
  const earlier = pagedSnapshot(["one", "two"], undefined, false);
  const merged = prependHistory(latest, earlier);
  assert.deepEqual(
    merged.turns.map((turn) => turn.id),
    ["one", "two", "three", "four"],
  );
  assert.equal(merged.turns.at(-1).part_start, 6);
  assert.equal(merged.history.has_more, false);
  const next = reconcile(
    merged,
    pagedSnapshot(["four", "five"], "before-four", true, 21),
  );
  assert.deepEqual(
    next.turns.map((turn) => turn.id),
    ["one", "two", "three", "four", "five"],
  );
  assert.equal(next.history.has_more, false);
  assert.equal(next.turns.at(-1).part_start, 8);
  assert.deepEqual(
    next.transcript.parts.map((part) => part.text),
    [
      "input-one",
      "answer-one",
      "input-two",
      "answer-two",
      "input-three",
      "answer-three",
      "input-four",
      "answer-four",
      "input-five",
      "answer-five",
    ],
  );
});

test("paging preserves the oldest cursor, optimistic input and live lifecycle metadata", () => {
  const previous = pagedSnapshot(["one", "two"], "before-one");
  const pending = optimisticChat(
    previous,
    previous.project_id,
    { ...running, id: "pending-three" },
    [{ ...userPart, text: "third" }],
  );
  const refreshed = reconcile(
    pending,
    pagedSnapshot(["two"], "before-two", true, 21),
  );
  assert.deepEqual(
    refreshed.turns.map((turn) => turn.id),
    ["one", "two", "pending-three"],
  );
  assert.equal(refreshed.history.before, "before-one");
  const older = pagedSnapshot(["zero"], undefined, false, 10);
  older.title = "stale title";
  const merged = prependHistory(refreshed, older);
  assert.deepEqual(
    merged.turns.map((turn) => turn.id),
    ["zero", "one", "two", "pending-three"],
  );
  assert.equal(merged.updated_at, 21);
  assert.equal(merged.title, refreshed.title);
  assert.equal(merged.status, "running");
  assert.equal(merged.transcript.parts.at(-1).text, "third");
  assert.equal(merged.history.has_more, false);
});

test("pages from another chat cannot change the active history", () => {
  const latest = pagedSnapshot(["two"], "before-two");
  assert.equal(
    prependHistory(latest, {
      ...pagedSnapshot(["one"], undefined, false),
      id: "other",
    }),
    latest,
  );
});

test("full native snapshots preserve file order, not missing or backward timestamps", () => {
  const previous = nativeSnapshot(["one", "two"], [0, 200]);
  const next = reconcile(
    previous,
    nativeSnapshot(["one", "two", "three", "four"], [0, 200, 100, 90], 21),
  );
  assert.deepEqual(
    next.turns.map((turn) => turn.id),
    ["one", "two", "three", "four"],
  );
  assert.deepEqual(
    next.transcript.parts.map((part) => part.text),
    [
      "input-one",
      "answer-one",
      "input-two",
      "answer-two",
      "input-three",
      "answer-three",
      "input-four",
      "answer-four",
    ],
  );
  assert.equal(next.turns.at(-1).part_start, 6);
});

test("a replaced or truncated native history removes obsolete completed turns", () => {
  const previous = nativeSnapshot(["one", "two", "three"]);
  const next = reconcile(previous, nativeSnapshot(["two"], [0], 21));
  assert.deepEqual(
    next.turns.map((turn) => turn.id),
    ["two"],
  );
  assert.deepEqual(
    next.transcript.parts.map((part) => part.text),
    ["input-two", "answer-two"],
  );
  const empty = reconcile(next, nativeSnapshot([], [], 22));
  assert.deepEqual(empty.turns, []);
  assert.deepEqual(empty.transcript.parts, []);
});

test("unavailable history does not erase previously loaded content", () => {
  const previous = nativeSnapshot(["one", "two"]);
  const unavailable = {
    ...nativeSnapshot([], [], 21),
    history: { error: "Native session history is unavailable" },
  };
  const next = reconcile(previous, unavailable);
  assert.deepEqual(next.turns, previous.turns);
  assert.deepEqual(next.transcript.parts, previous.transcript.parts);
  assert.equal(next.history.error, unavailable.history.error);
});

test("a missing running turn remains after the complete native history", () => {
  const previous = nativeSnapshot(["one", "two"]);
  previous.turns[1].status = "running";
  const next = reconcile(previous, nativeSnapshot(["one"], [0], 21));
  assert.deepEqual(
    next.turns.map((turn) => turn.id),
    ["one", "two"],
  );
  assert.equal(next.status, "running");
  assert.equal(next.transcript.parts.at(-1).text, "answer-two");
  assert.equal(next.turns[1].input_end, 3);
});

test("native identity replaces a temporary live ID without duplicating its turn", () => {
  const previous = nativeSnapshot(["one", "live-two"]);
  previous.turns[1].native_turn_id = "native-two";
  const native = nativeSnapshot(["one", "history-two"], [0, 0], 21);
  native.turns[1].native_turn_id = "native-two";
  const next = reconcile(previous, native);
  assert.deepEqual(
    next.turns.map((turn) => turn.id),
    ["one", "history-two"],
  );
  assert.equal(next.transcript.parts.length, 4);
  assert.equal(next.turns[1].render_key, "live-two");
  assert.equal(reconcile(next, { ...native, updated_at: 22 }).turns[1].render_key, "live-two");
});

test("the optimistic render key survives native renaming and backward pagination", () => {
  const pending = optimisticChat(
    nativeSnapshot(["one"]), "project-1", { ...running, id: "pending-two" }, [userPart],
  );
  const live = nativeSnapshot(["one", "live-two"], [0, 10], 21);
  live.turns[1].native_turn_id = "native-two";
  const acknowledged = reconcile(pending, live);
  const native = nativeSnapshot(["one", "history-two"], [0, 10], 22);
  native.turns[1].native_turn_id = "native-two";
  const settled = reconcile(acknowledged, native);
  const paged = prependHistory(settled, nativeSnapshot(["older"], [0], 22));
  assert.equal(paged.turns.at(-1).id, "history-two");
  assert.equal(paged.turns.at(-1).render_key, "pending-two");
  const next = optimisticChat(paged, paged.project_id, { ...running, id: "pending-three" }, [userPart]);
  assert.equal(next.turns.at(-1).render_key || next.turns.at(-1).id, "pending-three");
});

test("a full native snapshot preserves optimistic input until acknowledgement", () => {
  const previous = nativeSnapshot(["one", "two"]);
  const pending = optimisticChat(
    previous,
    previous.project_id,
    { ...running, id: "pending-three" },
    [{ ...userPart, text: "third" }],
  );
  const next = reconcile(pending, nativeSnapshot(["one", "two"]));
  assert.deepEqual(
    next.turns.map((turn) => turn.id),
    ["one", "two", "pending-three"],
  );
  assert.equal(next.transcript.parts.at(-1).text, "third");
  assert.equal(next.status, "running");
});

test("complete native turn replaces a longer live shape without losing the final answer", () => {
  const previous = nativeSnapshot(["one"]);
  previous.turns[0].status = "running";
  previous.turns[0].part_end = 3;
  previous.transcript.parts = [
    userPart,
    { role: "assistant", kind: "context", text: "working" },
    { role: "tool", kind: "tool_result", text: "tool output" },
  ];
  const native = nativeSnapshot(["one"], [0], 21);
  native.transcript.source = "codex-native";
  native.transcript.parts = [userPart, answerPart];
  const next = reconcile(previous, native);
  assert.deepEqual(next.transcript.parts, [userPart, answerPart]);
  assert.equal(next.turns[0].part_end, 2);
  assert.equal(next.turns[0].status, "completed");
});

test("full-history reconciliation retains huge text and unlimited parts in a single turn", () => {
  const next = nativeSnapshot(["one"], [0], 21);
  const large = "x".repeat(900_000);
  next.transcript.parts = [
    userPart,
    ...Array.from({ length: 150_000 }, () => ({
      ...answerPart,
      text: "chunk",
    })),
    { ...answerPart, text: large },
  ];
  next.turns[0].part_end = next.transcript.parts.length;
  next.transcript.source = "codex-native";
  const merged = reconcile(nativeSnapshot(["one"]), next);
  assert.equal(merged.transcript.parts.length, 150_002);
  assert.equal(merged.transcript.parts.at(-1).text, large);
  assert.equal(merged.turns[0].part_end, 150_002);
});

test("reconcile preserves live text_origin when a snapshot omits it and refuses mismatched origins", () => {
  const previous = nativeSnapshot(["one"]);
  previous.turns[0].status = "running";
  previous.transcript.parts = [
    userPart,
    {
      ...answerPart,
      id: "a1",
      phase: "final_answer",
      text_origin: "model",
      text: "```intelligent-ui\nexport default function App() { return <Text>ok</Text>; }\n```",
    },
  ];
  const nextWithoutOrigin = nativeSnapshot(["one"], [0], 21);
  nextWithoutOrigin.turns[0].status = "running";
  nextWithoutOrigin.transcript.parts = [
    userPart,
    {
      ...answerPart,
      id: "a1",
      text: "```intelligent-ui\nexport default function App() { return <Text>ok</Text>; }\n```",
    },
  ];
  const merged = reconcile(previous, nextWithoutOrigin);
  assert.equal(merged.transcript.parts[1].text_origin, "model");
  assert.equal(merged.transcript.parts[1].phase, "final_answer");

  const unknownExtension = structuredClone(nextWithoutOrigin);
  unknownExtension.transcript.parts[1].text += '\n```intelligent-ui\n<Text>unknown</Text>\n```';
  assert.equal(reconcile(previous, unknownExtension).transcript.parts[1].text_origin, undefined);
  const unknownRewrite = structuredClone(nextWithoutOrigin);
  unknownRewrite.transcript.parts[1].text = previous.transcript.parts[1].text.replace("ok", "unknown content");
  assert.equal(reconcile(previous, unknownRewrite).transcript.parts[1].text_origin, undefined);

  const unknownPrevious = structuredClone(previous);
  delete unknownPrevious.transcript.parts[1].text_origin;
  const attributedPrefix = structuredClone(nextWithoutOrigin);
  attributedPrefix.transcript.parts[1].text = "```intelligent-ui";
  attributedPrefix.transcript.parts[1].text_origin = "model";
  assert.equal(reconcile(unknownPrevious, attributedPrefix).transcript.parts[1].text_origin, undefined);

  // Conflicting explicit text_origin must not copy phase/text from previous part
  const nextDifferentOrigin = nativeSnapshot(["one"], [0], 22);
  nextDifferentOrigin.turns[0].status = "running";
  nextDifferentOrigin.transcript.parts = [
    userPart,
    {
      ...answerPart,
      id: "a1",
      text_origin: "local_command",
      text: "short",
    },
  ];
  const conflicted = reconcile(previous, nextDifferentOrigin);
  assert.equal(conflicted.transcript.parts[1].text_origin, "local_command");
  assert.equal(conflicted.transcript.parts[1].text, "short");
});
