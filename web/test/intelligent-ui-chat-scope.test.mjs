import assert from "node:assert/strict";
import test from "node:test";
import {
  intelligentUIAnswerBoundary,
  intelligentUIChatScope,
  intelligentUIResponseParts,
} from "../src/intelligent-ui/chat-scope.ts";
import { turnPresentation } from "../src/turn-presentation.ts";

const turn = { id: "turn", status: "running" };
const input = { role: "user", kind: "text", text: "开始" };
const answer = {
  role: "assistant",
  kind: "text",
  phase: "final_answer",
  text_origin: "model",
  text: "答复",
};
const continuation = { role: "system", kind: "continuation", text: "继续" };
const scope = (parts, options = {}) => intelligentUIChatScope(
  options.server ?? "/server-a/",
  options.account ?? "account-a",
  options.chat ?? "chat",
  options.turn ?? turn,
  parts,
);

test("相同会话和回合在不同服务端或账户中使用独立作用域", () => {
  const parts = [input, answer];
  const scopes = new Set([
    scope(parts),
    scope(parts, { server: "/server-b/" }),
    scope(parts, { account: "account-b" }),
    scope(parts, { server: "/server-b/", account: "account-b" }),
    scope(parts, { chat: "another-chat" }),
    scope(parts, { turn: { id: "another-turn" } }),
  ]);
  assert.equal(scopes.size, 6);
  assert.notEqual(
    scope(parts, { server: 'server","account', account: "other" }),
    scope(parts, { server: "server", account: 'account","other' }),
  );
});

test("乐观回合到服务端及原生 ID 的 render_key 交接保留作用域", () => {
  const pending = { id: "pending-turn" };
  const accepted = { id: "server-turn", render_key: pending.id };
  const native = { id: "native-turn", render_key: pending.id };
  const before = scope([input, answer], { turn: pending });
  const confirmedInput = { ...input, id: "native-input", input_id: "server-input", timestamp: 123 };
  assert.equal(scope([confirmedInput, answer], { turn: accepted }), before);
  assert.equal(scope([confirmedInput, answer], { turn: native }), before);
  assert.notEqual(scope([input, answer], { turn: { id: "server-turn" } }), before);
});

test("追加 assistant token、文本块和工具进度不会改变当前答复边界", () => {
  const parts = [input, answer, { ...input, input_id: "follow-up", text: "后续" }];
  const initial = scope(parts);
  for (const response of [
    [{ ...answer, text: "新" }],
    [{ ...answer, id: "streaming-message", text: "新的完整答复" }],
    [
      { role: "assistant", kind: "thinking", text: "思考" },
      { role: "assistant", kind: "tool_use", text: "{}" },
      { role: "tool", kind: "tool_result", text: "结果" },
      { ...answer, text: "第一块" },
      { ...answer, text: "第二块" },
    ],
  ]) {
    assert.equal(scope([...parts, ...response]), initial);
  }
  assert.equal(scope([...parts, answer], { turn: { ...turn, status: "completed" } }), initial);
});

test("同一输入的正文、附件和后补消息元信息共用作用域", () => {
  const first = { ...input, input_id: "input-a" };
  const parts = [first];
  const initial = scope(parts);
  parts.push({ ...first, kind: "image", text: "[图片]" });
  assert.equal(scope(parts), initial);
  parts.push({ ...first, kind: "context", text: "资料" });
  assert.equal(scope(parts), initial);
  assert.equal(scope(parts.map((part) => ({ ...part, id: "native-input", timestamp: 123 }))), initial);
});

test("同 turn 新 user 到达时立即隔离旧答复且不等待新答案", () => {
  const previous = [input, answer];
  const next = [...previous, { ...input, text: "新的问题" }];
  const initial = scope(previous);
  assert.notEqual(scope(next), initial);
  assert.equal(turnPresentation(next, true).answer, "");
  const updated = [...next, { ...answer, text: "新的答复" }];
  assert.equal(scope(updated), scope(next));
  assert.equal(turnPresentation(updated, true).answer, "新的答复");
});

test("没有 assistant 间隔的独立输入也遵循 turnExchanges 边界", () => {
  for (const [first, second] of [
    [{ input_id: "input-a" }, { input_id: "input-b" }],
    [{ id: "native-a" }, { id: "native-b" }],
    [{ user_id: "user-a" }, { user_id: "user-b" }],
    [{ timestamp: 123 }, { timestamp: 456 }],
  ]) {
    const parts = [{ ...input, ...first }];
    assert.notEqual(scope([...parts, { ...input, ...second }]), scope(parts));
  }
});

test("system continuation 开启新答复且重复续答各自隔离", () => {
  const parts = [input, answer];
  const identities = [scope(parts)];
  for (let index = 0; index < 3; index++) {
    parts.push({ ...continuation });
    const current = scope(parts);
    identities.push(current);
    assert.equal(turnPresentation(parts, true).answer, "");
    parts.push({ ...answer, text: `续答 ${index}` });
    assert.equal(scope(parts), current);
  }
  assert.equal(new Set(identities).size, identities.length);
});

test("user 与 continuation 交错时不复用早先答复的作用域", () => {
  const parts = [];
  const identities = [];
  for (const boundary of [input, continuation, continuation, input, continuation, input]) {
    parts.push({ ...boundary });
    identities.push(scope(parts));
    parts.push({ ...answer });
    assert.equal(scope(parts), identities.at(-1));
  }
  assert.equal(new Set(identities).size, identities.length);
});

test("当前答复集合排除旧 model text，只保留新输入后的原始 part 引用", () => {
  const previous = { ...answer, text: "旧答复" };
  const steering = { ...input, text: "新问题" };
  const progress = { ...answer, phase: "commentary", text: "当前进度" };
  const thinking = { role: "assistant", kind: "thinking", text: "思考" };
  const toolUse = { role: "assistant", kind: "tool_use", text: "{}" };
  const toolResult = { role: "tool", kind: "tool_result", text: "结果" };
  const final = { ...answer, text: "当前答复" };
  const current = [progress, thinking, toolUse, toolResult, final];
  const parts = Object.freeze([input, previous, steering, ...current]);
  const selected = intelligentUIResponseParts(parts);
  assert.deepEqual([...selected], current);
  assert.equal(selected.has(previous), false);
  assert.equal(selected.has(steering), false);
  for (const part of current) assert.equal(selected.has(part), true);
  assert.equal(selected.has({ ...progress }), false);
  assert.deepEqual([...intelligentUIResponseParts(parts.slice(0, 3))], []);
});

test("最后 continuation 前的 model text 全部排除，续答多块共享当前集合", () => {
  const before = { ...answer, text: "原答复" };
  const intermediate = { ...answer, text: "首次续答" };
  const latest = { ...continuation };
  const progress = { ...answer, phase: "commentary", text: "续答进度" };
  const final = { ...answer, text: "最新续答" };
  const parts = [input, before, continuation, intermediate, latest];
  assert.deepEqual([...intelligentUIResponseParts(parts)], []);
  parts.push(progress, final);
  const selected = intelligentUIResponseParts(parts);
  assert.deepEqual([...selected], [progress, final]);
  for (const part of [input, before, continuation, intermediate, latest]) {
    assert.equal(selected.has(part), false);
  }
});

test("多附件逻辑输入全部排除，不会把同一输入拆成多个答复", () => {
  const previous = { ...answer, text: "旧答复" };
  const followUp = { ...input, input_id: "follow-up", text: "分析附件" };
  const image = { ...followUp, kind: "image", text: "[图片]" };
  const file = { ...followUp, kind: "context", text: "资料" };
  const progress = { ...answer, phase: "commentary", text: "分析中" };
  const parts = [input, previous, followUp, image, file];
  const identity = scope(parts);
  assert.deepEqual([...intelligentUIResponseParts(parts)], []);
  parts.push(progress);
  assert.deepEqual([...intelligentUIResponseParts(parts)], [progress]);
  assert.equal(scope(parts), identity);
  parts.push({ ...answer, text: "结果" });
  assert.equal(scope(parts), identity);
  assert.deepEqual([...intelligentUIResponseParts(parts)], parts.slice(5));
});

test("没有初始输入时保留全部答复，但后续 user 或 continuation 仍清除旧集合", () => {
  const initial = { ...answer };
  assert.deepEqual([...intelligentUIResponseParts([initial])], [initial]);
  assert.deepEqual([...intelligentUIResponseParts([initial, input])], []);
  assert.deepEqual([...intelligentUIResponseParts([initial, continuation])], []);
  assert.deepEqual([...intelligentUIResponseParts([])], []);
  const toolContinuation = { role: "tool", kind: "continuation", text: "不是系统续答" };
  assert.deepEqual([...intelligentUIResponseParts([initial, toolContinuation])], [initial, toolContinuation]);
});

test("新的 user 优先于早先 continuation，并排除无响应间隔的其他逻辑输入", () => {
  const old = { ...answer };
  const first = { ...input, input_id: "first" };
  const latest = { ...input, input_id: "latest" };
  const next = { ...answer, phase: "commentary", text: "最新进度" };
  assert.deepEqual(
    [...intelligentUIResponseParts([input, old, continuation, old, first, latest, next])],
    [next],
  );
});

test("缺少初始 user 的历史答复可隔离 continuation，且计算不修改输入", () => {
  const before = Object.freeze([Object.freeze({ ...answer })]);
  const after = Object.freeze([...before, Object.freeze({ ...continuation })]);
  assert.notEqual(intelligentUIAnswerBoundary(before), intelligentUIAnswerBoundary(after));
  assert.notEqual(scope(before), scope(after));
  assert.equal(scope(before), scope([{ ...answer, text: "流式更新" }]));
  assert.equal(scope([]), scope([]));
});
