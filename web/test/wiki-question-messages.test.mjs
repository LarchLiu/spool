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
