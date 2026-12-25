import assert from "node:assert/strict";
import test from "node:test";
import { wikiQuestionMessages } from "../.test-build/wiki/question-messages.js";

const input = text => ({ role: "user", kind: "text", text: `/wiki ask ${text}\n\n<app-context>\nWiki reader context: {}\n</app-context>` });
const reply = text => ({ role: "assistant", kind: "text", text });
const file = { id: "file", name: "requirements.md", media_type: "text/markdown", size: 10 };

test("DSH host questions display only the original question, including command-like data", () => {
  const question = "/wiki update is question data";
  const parts = [{ role: "user", kind: "text", text: "Wiki question:\n" + question }, reply("Answer")];
  const messages = wikiQuestionMessages({ id: "chat", transcript: { parts }, turns: [{ id: "turn", part_start: 0, part_end: parts.length }] });
  assert.deepEqual(messages.map(({ role, text }) => [role, text]), [["user", question], ["assistant", "Answer"]]);
});

test("sent cards belong to the original question across follow-ups, with no tool process output", () => {
  const parts = [input("First"), { role: "tool", kind: "tool_result", text: "Hidden tool output" }, reply("Answer"), input("Follow-up"), reply("Second answer")];
  const chat = { id: "chat", transcript: { parts }, turns: [
    { id: "first", part_start: 0, part_end: 3, attachments: [file] },
    { id: "second", part_start: 3, part_end: 5 },
  ] };
  const messages = wikiQuestionMessages(chat);
  assert.deepEqual(messages.map(({ role, text }) => [role, text]), [["user", "First"], ["assistant", "Answer"], ["user", "Follow-up"], ["assistant", "Second answer"]]);
  assert.deepEqual(messages.map(message => message.files), [[file], [], [], []]);
  assert.equal(new Set(messages.map(message => message.id)).size, 4);
});

test("attachment-only and steered inputs render once using host exchange boundaries", () => {
  const inline = { role: "user", kind: "image", name: "screen.png", image_url: "data:image/png;base64,AA==", text: "[image]" };
  const parts = [{ role: "user", kind: "context", name: file.name, file_path: "/tmp/requirements.md", text: file.name }, reply("Answer"), input("Look at this too"), inline, reply("Image answer")];
  const messages = wikiQuestionMessages({ id: "chat", transcript: { parts }, turns: [{ id: "turn", part_start: 0, part_end: parts.length, attachments: [file] }] });
  assert.equal(messages[0].text, "");
  assert.deepEqual(messages[0].files, [file], "explicit attachment metadata replaces the transcript's duplicate file part");
  assert.equal(messages[2].text, "Look at this too");
  assert.equal(messages[2].files[0].preview_url, inline.image_url);
  assert.equal(messages.filter(message => message.role === "user").length, 2);
});

test("provider-restored attachments use the host's inline or authenticated file sources", () => {
  const parts = [input("Files"), { role: "user", kind: "context", name: "diagram.png", file_path: "/work/diagram.png", text: "diagram.png" }, reply("Answer")];
  const [message] = wikiQuestionMessages({ id: "chat", transcript: { parts }, turns: [{ id: "turn", part_start: 0, part_end: parts.length }] });
  assert.equal(message.files[0].preview_url, "/api/chats/chat/file?path=%2Fwork%2Fdiagram.png&image=1");
  assert.equal(message.text, "Files");
  assert.deepEqual(wikiQuestionMessages(null), []);
});

const fence = label => '```intelligent-ui\nexport default()=> <Button label="' + label + '"/>;\n```\n';
const model = (text, extra = {}) => ({ ...reply(text), text_origin: "model", ...extra });
function conversation(parts, status = "completed", extra = {}) {
  return { id: "chat", project_id: "project", project_plugin: "wiki", origin_kind: "project_plugin", transcript: { parts }, turns: [{ id: "turn", render_key: "stable-turn", status, part_start: 0, part_end: parts.length }], ...extra };
}

test("Wiki 当前模型答案按逻辑 Markdown 合并，流式、phase 和完成交接身份稳定", () => {
  const source = fence("Shared");
  const chunks = [model(source.slice(0, 40), { id: "one" }), model(source.slice(40), { id: "one" })];
  const live = wikiQuestionMessages(conversation([input("Question"), ...chunks], "running"));
  assert.equal(live[1].text, source);
  assert.equal(live[1].interactive.turn, "stable-turn");
  assert.equal(live[1].interactive.streaming, true);
  assert.equal(live[1].interactive.allowEOFClose, false);
  const done = wikiQuestionMessages(conversation([input("Question"), ...chunks.map(part => ({ ...part, phase: "final_answer" }))]));
  assert.equal(done[1].id, live[1].id);
  assert.equal(done[1].text, source);
  assert.equal(done[1].interactive.boundary, live[1].interactive.boundary);
  assert.equal(done[1].interactive.allowEOFClose, true);
});

test("commentary、工具、历史答复与 continuation 之前的正文不执行", () => {
  const old = model(fence("Old"), { phase: "final_answer" });
  const continuation = { role: "system", kind: "continuation", text: "internal" };
  for (const boundary of [input("Follow-up"), continuation]) {
    const messages = wikiQuestionMessages(conversation([input("First"), old, boundary, model(fence("Progress"), { phase: "commentary" }), { role: "tool", kind: "tool_result", text: fence("Tool") }, model(fence("Current"), { phase: "final_answer" })]));
    const interactive = messages.filter(message => message.interactive);
    assert.equal(interactive.length, 1);
    assert.match(interactive[0].text, /Current/);
    assert.ok(messages.some(message => message.text?.includes("Old") && !message.interactive));
    assert.ok(messages.some(message => message.text?.includes("Progress") && !message.interactive));
    assert.ok(!messages.some(message => message.text?.includes("Tool")));
  }
});

test("混合、未知、本地命令、截断、停止失败与非 Wiki 来源保持只读", () => {
  for (const part of [reply(fence("Unknown")), model(fence("Local"), { text_origin: "local_command" }), model(fence("Cut"), { cut: 10 })]) {
    assert.ok(wikiQuestionMessages(conversation([input("Question"), model("intro", { phase: "final_answer", id: "mixed" }), { ...part, id: "mixed" }])).every(message => !message.interactive));
  }
  for (const status of ["stopped", "failed"]) {
    assert.ok(wikiQuestionMessages(conversation([input("Question"), model(fence("Read only"))], status)).every(message => !message.interactive));
  }
  for (const extra of [{ automation_chat: true }, { origin_kind: "agent_delegation" }, { origin_kind: "unexpected" }, { project_plugin: "kanban" }]) {
    assert.ok(wikiQuestionMessages(conversation([input("Question"), model(fence("Read only"))], "completed", extra)).every(message => !message.interactive));
  }
});

test("新的引导答复切换 scope 边界，消息重新编号不切换同一答复", () => {
  const initial = wikiQuestionMessages(conversation([input("First"), model(fence("First"))]));
  const changed = wikiQuestionMessages(conversation([input("First"), model(fence("First")), input("Next"), model(fence("Next"))]));
  const next = changed.find(message => message.interactive);
  assert.notEqual(initial[1].id, next.id);
  assert.notEqual(initial[1].interactive.boundary, next.interactive.boundary);
  const renumbered = conversation([input("First"), model(fence("First"), { id: "restored" })]);
  renumbered.turns[0].id = "native-id";
  assert.equal(wikiQuestionMessages(renumbered)[1].id, initial[1].id);
});

test("each turn keeps its own failure after its messages, including failures without transcript parts", () => {
  const first = { id: "first", part_start: 0, part_end: 2, status: "failed", error: "First failure", finished_at: 10 };
  const second = { id: "second", part_start: 2, part_end: 3, status: "completed" };
  const empty = { id: "empty", part_start: 3, part_end: 3, status: "failed", error: "Failed before output", finished_at: 20 };
  const messages = wikiQuestionMessages({ id: "chat", transcript: { parts: [input("First"), reply("Partial answer"), input("Follow-up")] }, turns: [first, second, empty] });
  assert.deepEqual(messages.map(message => message.role), ["user", "assistant", "error", "user", "error"]);
  assert.equal(messages[2].turn, first);
  assert.equal(messages[4].turn, empty);
  assert.notEqual(messages[2].id, messages[4].id);
});
