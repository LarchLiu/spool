import assert from "node:assert/strict";
import test from "node:test";
import { createElement as h } from "react";
import { renderToStaticMarkup as render } from "react-dom/server";
import { chatAgentControl, canImportNativeChat, chatForkRequest, nativeBindRequest, turnForkMode, turnForkRequest, isACP, nativeAgent } from "../src/agent-presentation.ts";
import { canEditChat, canDeleteChat, reconcileMetadata } from "../src/chat-state.ts";
import { NativeHistoryNotice } from "../src/native-history-notice.tsx";

const t = key => key;

test("导航会话在没有 agent_state 时使用 Agent 能力，保留 Local 和归档限制", () => {
  const navigation = { id: "navigation", backend: "deepseek-harness", project_id: "project", can_edit: true };
  const agent = { capabilities: { fork: true, rename: true, archive: true } };
  for (const capability of ["fork", "rename", "archive"]) {
    assert.equal(chatAgentControl(navigation, capability, agent), true);
    assert.equal(chatAgentControl(navigation, capability), false);
    assert.equal(chatAgentControl({ ...navigation, local_session: true }, capability, agent), false);
  }
  assert.equal(chatAgentControl({ ...navigation, archived: true }, "fork", agent), false);
  assert.equal(chatAgentControl({ ...navigation, archived: true }, "rename", agent), false);
});

test("只读 DSH 原生历史提示不依赖导入权限或 capability", () => {
  for (const origin of [{ local_session: true }, { origin_kind: "local" }]) {
    for (const status of ["available", "complete", "partial", "unavailable"]) {
      const local = { backend: "deepseek-harness", ...origin, native_history: { status } };
      const markup = render(h(NativeHistoryNotice, { chat: local, t }));
      assert.match(markup, /role="status"/);
      assert.match(markup, /Native history · Read only/);
      assert.doesNotMatch(markup, /<button/);
    }
  }
});
const turn = { id: "reply", status: "completed", fork_mode: "reply" };
const chat = { id: "dsh", backend: "deepseek-harness", project_id: "project", updated_at: 1, title: "DSH chat", can_edit: true,
  turns: [turn], transcript: { parts: [] }, status: "ready", agent_state: { status: "ready", connected: true, capabilities: { fork: true, archive: true, history_bind: true } },
  native_history: { source_id: "native", version: "revision", status: "available" } };

test("DSH whole and reply fork are capability gated and omit unused native configuration", () => {
  assert.equal(isACP(chat.backend), false); assert.equal(nativeAgent(chat.backend), false);
  assert.equal(chatAgentControl(chat, "fork"), true);
  assert.deepEqual(chatForkRequest(chat), { backend: "deepseek-harness" });
  assert.deepEqual(turnForkRequest(chat, turn), { backend: "deepseek-harness", turn_id: "reply" });
  assert.equal(turnForkMode(chat, turn), "reply");
  assert.equal(turnForkMode({ ...chat, agent_state: { ...chat.agent_state, capabilities: {} } }, turn), undefined);
  assert.equal(chatAgentControl({ ...chat, automation_chat: true }, "fork"), false);
  assert.equal(chatAgentControl({ ...chat, project_plugin: "wiki" }, "fork"), false);
  assert.deepEqual(chatForkRequest({ ...chat, backend: "codex", model: "chosen", reasoning_effort: "high" }), { backend: "codex", model: "chosen", reasoning_effort: "high" });
});

test("DSH archives require a declared capability; old native agents retain their actions", () => {
  assert.equal(chatAgentControl(chat, "archive"), true);
  const old = { ...chat, agent_state: undefined };
  assert.equal(chatAgentControl(old, "archive"), false);
  assert.equal(chatAgentControl(old, "archive", { capabilities: { archive: true } }), true);
  for (const backend of ["codex", "claude"]) assert.equal(chatAgentControl({ ...old, backend }, "archive"), true);
  assert.equal(chatAgentControl({ ...old, backend: "acp:other" }, "archive"), false);
  const archived = reconcileMetadata(chat, { id: chat.id, updated_at: 2, archived: true });
  assert.equal(archived.archived, true); assert.equal(canEditChat(archived, "owner"), false);
  assert.equal(turnForkMode(archived, turn), undefined);
  assert.equal(reconcileMetadata(archived, { id: chat.id, updated_at: 3, archived: false }).archived, false);
  assert.equal(canDeleteChat({ ...chat, can_delete: true }, "owner"), false);
});

test("Local DSH stays read-only even with stale edit grants and imports without a prompt or default keys", () => {
  for (const origin of [{ local_session: true }, { origin_kind: "local" }]) {
    const local = { ...chat, ...origin };
    assert.equal(canEditChat(local, "owner"), false);
    for (const capability of ["rename", "fork", "archive"]) assert.equal(chatAgentControl(local, capability), false);
    assert.equal(turnForkMode(local, turn), undefined);
    assert.equal(canImportNativeChat(local), true);
    assert.deepEqual(nativeBindRequest(local, "destination"), { project_id: "destination", source_id: "dsh", source_version: "revision" });
    const markup = render(h(NativeHistoryNotice, { chat: local, t, onImport() {} }));
    assert.match(markup, /Native history · Read only/); assert.doesNotMatch(markup, /Native history is unavailable/); assert.match(markup, />Import chat<|Import chat<\/button>/);
    assert.match(markup, /lucide-download/);
    assert.match(render(h(NativeHistoryNotice, { chat: local, t, onImport() {}, importing: true })), /disabled=""/);
    assert.equal(canImportNativeChat({ ...local, agent_state: undefined }), false);
    assert.equal(canImportNativeChat({ ...local, agent_state: undefined }, { capabilities: { history_bind: true } }), true);
    for (const status of ["pending", "unavailable"]) assert.equal(canImportNativeChat({ ...local, native_history: { ...local.native_history, status } }), false);
    assert.equal(canImportNativeChat({ ...local, native_history: { ...local.native_history, version: "" } }), false);
  }
  assert.equal(canImportNativeChat(chat), false);
  assert.equal(render(h(NativeHistoryNotice, { chat, t })), "");
  const acpLocal = { ...chat, local_session: true, backend: "acp:antigravity" };
  assert.equal(turnForkMode(acpLocal, turn), "reply", "ACP Local behavior is intentionally unchanged");
});
