import { test } from "node:test";
import assert from "node:assert/strict";
import {
  chooseModel,
  compatibleChatBackend,
  effortChoices,
  chatSelection,
  ModelSelectionMemory,
  reconcileChatSelection,
} from "../.test-build/model-selection.js";
import { reconcile, reconcileMetadata } from "../.test-build/chat-state.js";

const codex = {
  backend: "codex",
  catalog: {
    defaultModel: "shared-id",
    defaultEffort: "high",
    models: [{ model: "shared-id", defaultReasoningEffort: "medium" }],
  },
};
const claude = {
  backend: "claude",
  catalog: {
    defaultModel: "shared-id",
    defaultEffort: "low",
    models: [
      {
        model: "shared-id",
        defaultReasoningEffort: "high",
        supportedReasoningEfforts: [
          { reasoningEffort: "low", description: "" },
          { reasoningEffort: "high", description: "" },
        ],
      },
    ],
  },
};

test("已有聊天的 ACP 边界不随回合数改变，新草稿和原生互切保持可用", () => {
  for (const [current, next, allowed] of [
    [undefined, "acp:antigravity", true], ["codex", "claude", true],
    ["acp:antigravity", "acp:antigravity", true], ["codex", "acp:antigravity", false],
    ["acp:antigravity", "codex", false], ["acp:antigravity", "acp:other", false],
  ]) assert.equal(compatibleChatBackend(current, next), allowed, `${current} -> ${next}`);
});

test("model IDs and effort defaults are scoped to the chosen agent", () => {
  assert.deepEqual(chooseModel(codex, "shared-id"), {
    backend: "codex",
    model: "shared-id",
    effort: "high",
  });
  assert.deepEqual(chooseModel(claude, "shared-id"), {
    backend: "claude",
    model: "shared-id",
    effort: "low",
  });
});

test("chat selection restores its own agent, model and reasoning preference", () => {
  assert.deepEqual(
    chatSelection([codex, claude], {
      backend: "claude",
      model: "custom-claude",
      reasoning_effort: "high",
    }),
    { backend: "claude", model: "custom-claude", effort: "high" },
  );
  assert.deepEqual(
    chatSelection([codex, claude], {
      backend: "codex",
      model: "shared-id",
      reasoning_effort: "low",
    }),
    { backend: "codex", model: "shared-id", effort: "low" },
  );
});

test("Claude offers only advertised levels plus an explicit CLI-default reset", () => {
  const model = claude.catalog.models[0];
  assert.deepEqual(
    effortChoices("claude", model).map((item) => item.reasoningEffort),
    ["", "low", "high"],
  );
  assert.deepEqual(
    effortChoices("codex", model),
    model.supportedReasoningEfforts,
  );
  assert.deepEqual(
    effortChoices("claude", { ...model, supportedReasoningEfforts: [] }),
    [],
  );
  assert.deepEqual(effortChoices("claude"), []);
});

test("Claude does not invent a default or carry an effort to a non-adjustable model", () => {
  const agent = {
    ...claude,
    catalog: {
      ...claude.catalog,
      defaultEffort: "",
      models: [
        { ...claude.catalog.models[0], defaultReasoningEffort: "" },
        {
          model: "fixed",
          defaultReasoningEffort: "",
          supportedReasoningEfforts: [],
        },
      ],
    },
  };
  assert.equal(chooseModel(agent, "shared-id").effort, "");
  assert.equal(chooseModel(agent, "fixed").effort, "");
});

test("an undiscovered catalog still allows a safe CLI-default selection", () => {
  const missing = { ...claude, catalog: { models: null } };
  assert.deepEqual(chatSelection([missing], { backend: "claude" }), {
    backend: "claude",
    model: "",
    effort: "",
  });
});

test("explicit chat defaults remain empty instead of being inferred from the catalog", () => {
  for (const agent of [codex, claude]) {
    assert.deepEqual(chatSelection([agent], { backend: agent.backend, model: "", reasoning_effort: "" }), {
      backend: agent.backend, model: "", effort: "",
    });
    assert.deepEqual(chatSelection([agent], { backend: agent.backend, model: "shared-id", reasoning_effort: "" }), {
      backend: agent.backend, model: "shared-id", effort: "",
    });
  }
});

function emptyChat(settings = {}) {
  return { id: "chat", backend: "claude", model: "shared-id", reasoning_effort: "high", updated_at: 10,
    title: "Chat", status: "ready", project_id: "project", turns: [], transcript: { parts: [] }, ...settings };
}

test("accepted control metadata synchronizes only changed composer settings and preserves explicit clears", () => {
  const previous = emptyChat();
  const composer = { backend: "claude", model: "unsent-model", effort: "low" };
  const plan = reconcileMetadata(previous, { id: previous.id, updated_at: 10, permission_mode: "plan" });
  assert.equal(reconcileChatSelection([claude], previous, plan, composer), composer);
  const model = reconcileMetadata(plan, { id: previous.id, updated_at: 10, model: "new-model" });
  assert.deepEqual(reconcileChatSelection([claude], plan, model, composer), { ...composer, model: "new-model" });
  const effort = reconcileMetadata(model, { id: previous.id, updated_at: 11, reasoning_effort: "" });
  assert.deepEqual(reconcileChatSelection([claude], model, effort, composer), { ...composer, effort: "" });
  const cleared = reconcileMetadata(effort, { id: previous.id, updated_at: 12, model: "", reasoning_effort: "" });
  assert.deepEqual(reconcileChatSelection([claude], effort, cleared, composer), { ...composer, model: "" });
  assert.deepEqual(reconcileChatSelection([claude], previous, cleared, composer), { backend: "claude", model: "", effort: "" });
  assert.deepEqual(reconcileChatSelection([claude], null, cleared, composer), { backend: "claude", model: "", effort: "" });
});

test("metadata, reconnects, legacy frames and catalog refreshes keep an unsent composer choice", () => {
  const previous = emptyChat();
  const composer = { backend: "claude", model: "unsent-model", effort: "low" };
  const refreshed = { ...claude, catalog: { ...claude.catalog, defaultModel: "other", defaultEffort: "high" } };
  for (const next of [
    reconcileMetadata(previous, { id: previous.id, updated_at: 11, title: "Renamed" }),
    reconcile(previous, JSON.parse(JSON.stringify(previous))),
    reconcileMetadata(previous, { id: previous.id, updated_at: 9, model: "stale", reasoning_effort: "" }),
    reconcileMetadata(previous, { id: "other", updated_at: 20, model: "foreign" }),
  ]) assert.equal(reconcileChatSelection([refreshed], previous, next, composer), composer);
  assert.equal(reconcileChatSelection([refreshed], previous, { ...previous, updated_at: 9, model: "stale" }, composer), composer);
  const otherBackend = { backend: "codex", model: "shared-id", effort: "medium" };
  const changed = reconcileMetadata(previous, { id: previous.id, updated_at: 11, model: "new-model", reasoning_effort: "" });
  assert.equal(reconcileChatSelection([codex, claude], previous, changed, otherBackend), otherBackend);
  assert.equal(reconcileChatSelection([claude], previous, { ...changed, turns: [{ id: "pending-send" }] }, composer), composer);
});

test("a remote backend switch follows the previous authoritative agent without overriding a local agent choice", () => {
  const previous = emptyChat();
  const following = { backend: "claude", model: "unsent-model", effort: "low" };
  const localChoice = { backend: "codex", model: "local-codex", effort: "medium" };
  const settings = { backend: "codex", model: "remote-codex", reasoning_effort: "" };
  for (const next of [
    reconcileMetadata(previous, { id: previous.id, updated_at: 11, ...settings }),
    reconcile(previous, { ...previous, updated_at: 11, ...settings }),
  ]) {
    assert.deepEqual(reconcileChatSelection([claude, codex], previous, next, following), {
      backend: "codex", model: "remote-codex", effort: "",
    });
    assert.equal(reconcileChatSelection([claude, codex], previous, next, localChoice), localChoice);
  }
  const cleared = reconcileMetadata(previous, { id: previous.id, updated_at: 11, backend: "codex", model: "", reasoning_effort: "" });
  assert.deepEqual(reconcileChatSelection([claude, codex], previous, cleared, following), { backend: "codex", model: "", effort: "" });
  assert.equal(reconcileChatSelection([claude, codex], previous, { ...cleared, updated_at: 9 }, following), following);
});

test("switching agents restores each model's effort, including matching model IDs", () => {
  const memory = new ModelSelectionMemory();
  const codexAgent = {
    ...codex,
    catalog: { ...codex.catalog, models: [claude.catalog.models[0]] },
  };
  memory.remember({ backend: "claude", model: "shared-id", effort: "high" });
  let selected = memory.choose(codexAgent, "shared-id");
  assert.equal(selected.effort, "high");
  memory.remember({ ...selected, effort: "low" });
  selected = memory.choose(claude, "shared-id");
  assert.equal(selected.effort, "high");
  memory.remember(selected);
  assert.equal(memory.choose(codexAgent, "shared-id").effort, "low");
  assert.equal(memory.choose(claude, "shared-id").effort, "high");
});

test("remembered efforts are per model and preserve an explicit Claude default", () => {
  const memory = new ModelSelectionMemory();
  const agent = {
    ...claude,
    catalog: {
      ...claude.catalog,
      models: [
        claude.catalog.models[0],
        { ...claude.catalog.models[0], model: "other-model" },
      ],
    },
  };
  memory.remember({ backend: "claude", model: "shared-id", effort: "" });
  memory.remember({ backend: "claude", model: "other-model", effort: "low" });
  assert.equal(memory.choose(agent, "shared-id").effort, "");
  assert.equal(memory.choose(agent, "other-model").effort, "low");
  memory.remember({ backend: "claude", model: "shared-id", effort: "high" });
  assert.equal(memory.choose(agent, "shared-id").effort, "high");
  assert.equal(memory.choose(agent, "other-model").effort, "low");
});

test("catalog changes fall back when a remembered effort is no longer supported", () => {
  const memory = new ModelSelectionMemory();
  memory.remember({ backend: "claude", model: "shared-id", effort: "max" });
  assert.deepEqual(memory.choose(claude, "shared-id"), chooseModel(claude, "shared-id"));
  memory.remember({ backend: "claude", model: "fixed", effort: "high" });
  const fixed = { ...claude, catalog: { models: [{ model: "fixed", supportedReasoningEfforts: [] }] } };
  assert.equal(memory.choose(fixed, "fixed").effort, "");
  assert.deepEqual(memory.choose({ ...claude, catalog: { models: null } }, "fixed"), {
    backend: "claude", model: "fixed", effort: "",
  });
});
