import assert from "node:assert/strict";
import test from "node:test";
import { acpConfigBaseScope, adoptACPConfigSelection, optionalACPConfigOptions, resolveACPConfigSelection } from "../src/acp-config.ts";

const backend = "acp:antigravity";
const agent = { version: "v1", config_revision: "r1" };
const identity = acpConfigBaseScope("account/server/new-chat", "project", backend, agent);
const before = { backend, scope: "old-client-scope\0directory-fingerprint", values: { model: "beta", mode: "plan", guard: false } };
const adopt = () => adoptACPConfigSelection(before, backend, before.scope, "directory-fingerprint", identity, "new-chat");
const resolve = (selection, catalog, overrides = {}) => resolveACPConfigSelection(selection, backend,
  overrides.draftScope || "new-client-scope\0directory-fingerprint", overrides.identity || identity, overrides.chatID || "new-chat", catalog);
const catalog = { source: "confirmed", scope: "directory-fingerprint", config_options: [] };

test("创建聊天只迁移该次拥有且未过期的 ACP 草稿，发送不泄露本地接管元数据", () => {
  const selection = adopt();
  assert.notEqual(selection, before);
  assert.deepEqual(selection.values, before.values);
  assert.equal(before.adoption, undefined);
  assert.equal(adoptACPConfigSelection(before, backend, "different-client-scope", catalog.scope, identity, "new-chat"), before);
  assert.equal(adoptACPConfigSelection(before, "codex", before.scope, catalog.scope, identity, "new-chat"), before);
  assert.equal(adoptACPConfigSelection(before, backend, before.scope, undefined, identity, "new-chat"), before);
  assert.deepEqual(optionalACPConfigOptions(backend, selection), { config_options: before.values });
});

test("新聊天目录未到达先保留草稿，指纹确认后接管 chatID 与工作区路径补全", () => {
  const selection = adopt();
  const pending = resolve(selection, undefined);
  assert.equal(pending.pending, true);
  assert.equal(pending.stale, false);
  assert.equal(pending.selection, selection);
  for (const draftScope of ["new-client-scope\0directory-fingerprint", "new-client-scope-with-workspace-path\0directory-fingerprint"]) {
    const result = resolve(selection, catalog, { draftScope });
    assert.equal(result.pending, false);
    assert.equal(result.stale, false);
    assert.equal(result.selection.scope, draftScope);
    assert.deepEqual(result.selection.values, { model: "beta", mode: "plan", guard: false });
    assert.equal(resolve(result.selection, catalog, { draftScope }).selection, result.selection);
  }
});

test("账号、服务器、Agent revision、导航和真实目录变化不能借接管绕过失效", () => {
  const selection = adopt();
  for (const overrides of [
    { identity: acpConfigBaseScope("other-account/server/new-chat", "project", backend, agent) },
    { identity: acpConfigBaseScope("account/server/new-chat", "project", backend, { ...agent, config_revision: "r2" }) },
    { identity: acpConfigBaseScope("account/server/new-chat", "other-project", backend, agent) },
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
