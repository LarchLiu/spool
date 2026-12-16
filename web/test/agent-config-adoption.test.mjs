import assert from "node:assert/strict";
import test from "node:test";
import { agentConfigBaseScope, adoptAgentConfigSelection, optionalAgentConfigOptions, resolveAgentConfigSelection } from "../src/agent-config.ts";

const backend = "acp:antigravity";
const agent = { version: "v1", config_revision: "r1" };
const identity = agentConfigBaseScope("account/server/new-chat", "project", backend, agent);
const before = { backend, scope: "old-client-scope\0directory-fingerprint", values: { model: "beta", mode: "plan", guard: false } };
const adopt = () => adoptAgentConfigSelection(before, backend, before.scope, "directory-fingerprint", identity, "new-chat");
const resolve = (selection, catalog, overrides = {}) => resolveAgentConfigSelection(selection, backend,
  overrides.draftScope || "new-client-scope\0directory-fingerprint", overrides.identity || identity, overrides.chatID || "new-chat", catalog);
const catalog = { source: "confirmed", scope: "directory-fingerprint", config_options: [] };

test("创建聊天只迁移该次拥有且未过期的 Agent 配置草稿，发送不泄露本地接管元数据", () => {
  const selection = adopt();
  assert.notEqual(selection, before);
  assert.deepEqual(selection.values, before.values);
  assert.equal(before.adoption, undefined);
  assert.equal(adoptAgentConfigSelection(before, backend, "different-client-scope", catalog.scope, identity, "new-chat"), before);
  assert.equal(adoptAgentConfigSelection(before, "codex", before.scope, catalog.scope, identity, "new-chat"), before);
  assert.equal(adoptAgentConfigSelection(before, backend, before.scope, undefined, identity, "new-chat").adoption.catalogScope, "directory-fingerprint");
  assert.equal(adoptAgentConfigSelection(before, backend, "old-client-scope\0", undefined, identity, "new-chat").adoption.catalogScope, "directory-fingerprint", "同上下文目录省略scope仍保留原指纹接管");
  assert.deepEqual(optionalAgentConfigOptions(backend, selection), { config_options: before.values });
});

test("新聊天目录未到达先保留草稿，指纹确认后接管 chatID 与工作区路径补全", () => {
  const selection = adopt();
  for (const unknown of [undefined, { source: 'unavailable', config_options: [] }]) {
    const pending = resolve(selection, unknown);
    assert.equal(pending.pending, true);
    assert.equal(pending.stale, false);
    assert.equal(pending.selection, selection, '没有可用目录不等于原指纹失效');
  }
  for (const draftScope of ["new-client-scope\0directory-fingerprint", "new-client-scope-with-workspace-path\0directory-fingerprint"]) {
    const result = resolve(selection, catalog, { draftScope });
    assert.equal(result.pending, false);
    assert.equal(result.stale, false);
    assert.equal(result.selection.scope, draftScope);
    assert.deepEqual(result.selection.values, { model: "beta", mode: "plan", guard: false });
    assert.equal(resolve(result.selection, catalog, { draftScope }).selection, result.selection);
  }
});

test("可信 schema 缺可选 scope 也能完成接管，未知目录仍等待", () => {
  for (const scope of [undefined, ""]) {
    const selection = adoptAgentConfigSelection({ ...before, scope: "old-client-scope\0" }, backend,
      "old-client-scope\0", scope, identity, "new-chat");
    assert.equal(resolve(selection, undefined).pending, true);
    const result = resolve(selection, { source: "candidate", config_options: [] }, { draftScope: "new-client-scope\0" });
    assert.equal(result.pending, false);
    assert.equal(result.stale, false);
    assert.equal(result.selection.scope, "new-client-scope\0");
  }
  const existing = adopt();
  const result = resolve(existing, { source: "candidate", config_options: [] }, { draftScope: "new-client-scope\0" });
  assert.equal(result.pending, false);
  assert.equal(result.stale, false);
  assert.equal(result.selection.scope, "new-client-scope\0directory-fingerprint");
  const changed = resolve(existing, { source: "unavailable", scope: "new-fingerprint", config_options: [] });
  assert.equal(changed.pending, false, "明确新指纹不再等待旧schema");
  assert.equal(changed.stale, true);
});

test("账号、服务器、Agent revision、导航和真实目录变化不能借接管绕过失效", () => {
  const selection = adopt();
  for (const overrides of [
    { identity: agentConfigBaseScope("other-account/server/new-chat", "project", backend, agent) },
    { identity: agentConfigBaseScope("account/server/new-chat", "project", backend, { ...agent, config_revision: "r2" }) },
    { identity: agentConfigBaseScope("account/server/new-chat", "other-project", backend, agent) },
    { chatID: "other-chat" },
  ]) {
    const result = resolve(selection, catalog, overrides);
    assert.equal(result.pending, false);
    assert.equal(result.stale, true);
    assert.equal(result.selection, selection);
  }
  const changed = resolve(selection, { ...catalog, scope: "changed-directory" });
  assert.equal(changed.pending, false);
  assert.equal(changed.stale, true);
  assert.equal(changed.selection, selection);
});
