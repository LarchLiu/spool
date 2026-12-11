import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  composerEnterAction,
  QueuedMessages,
} from "../.test-build/components/web/src/queued-messages.js";
import { deliveryReceipt } from "../.test-build/components/web/src/message-delivery.js";

const key = (event = {}) => ({
  key: "Enter", shiftKey: false, metaKey: false, ctrlKey: false, altKey: false,
  isComposing: false, keyCode: 13, ...event,
});

test("Enter sends, Shift+Enter breaks the line and the command key steers", () => {
  assert.equal(composerEnterAction(key(), false), "send");
  assert.equal(composerEnterAction(key({ shiftKey: true }), false), null);
  assert.equal(composerEnterAction(key({ metaKey: true }), false), "steer");
  assert.equal(composerEnterAction(key({ ctrlKey: true }), false), "steer");
  assert.equal(composerEnterAction(key({ altKey: true }), false), "send");
  assert.equal(composerEnterAction(key({ metaKey: true, shiftKey: true }), false), null);
  assert.equal(composerEnterAction(key({ key: "a" }), false), null);
});

test("a touch keyboard keeps Enter for line breaks", () => {
  assert.equal(composerEnterAction(key(), true), null);
  assert.equal(composerEnterAction(key({ altKey: true }), true), null);
  assert.equal(composerEnterAction(key({ shiftKey: true }), true), null);
  assert.equal(composerEnterAction(key({ metaKey: true }), true), "steer");
  assert.equal(composerEnterAction(key({ ctrlKey: true }), true), "steer");
});

test("Enter that confirms an input method choice does not send", () => {
  assert.equal(composerEnterAction(key({ isComposing: true }), false), null);
  // WebKit confirms after the composition ended, with only the key code left.
  assert.equal(composerEnterAction(key({ keyCode: 229 }), false), null);
  assert.equal(composerEnterAction(key({ keyCode: 229, metaKey: true }), false), null);
});

const render = (props) => renderToStaticMarkup(createElement(QueuedMessages, {
  messages: [], running: true, busy: false, t: (text) => text,
  onSteer: () => {}, onDelete: () => {}, onEdit: () => {}, onMove: () => {}, ...props,
}));

test("queued messages are listed in order with their actions", () => {
  assert.equal(render({}), "");
  const html = render({ messages: [
    { id: "a", message: "first", created_at: 1 },
    { id: "b", message: " ", attachments: ["notes.txt", "plan.png"], created_at: 2 },
  ] });
  assert.match(html, /aria-label="Queued messages"/);
  assert.ok(html.indexOf("first") < html.indexOf("notes.txt, plan.png"));
  assert.equal(html.match(/Steer/g).length, 2);
  assert.equal(html.match(/aria-label="Delete queued message"/g).length, 2);
  assert.equal(html.match(/aria-label="Queued message actions"/g).length, 2);
  assert.equal(html.match(/aria-label="Drag to reorder"/g).length, 2);
  assert.doesNotMatch(html, /disabled/);
});

test("queued slash commands have no Steer button while ordinary messages and Thread references keep it", () => {
  for (const message of ["/library:docs inspect", "/skill:mcps:plugin inspect", "/goal next", "/plan task", "/wiki ask question", "/review", "/library:invalid/path"]) {
    const html = render({ messages: [{ id: "command", message, created_at: 1 }] });
    assert.doesNotMatch(html, /queued-message-steer|>Steer</, message);
    assert.match(html, /aria-label="Delete queued message"/);
    assert.match(html, /aria-label="Queued message actions"/);
    const idle = render({ running: false, messages: [{ id: "command", message, created_at: 1 }] });
    assert.match(idle, /Send now/);
    assert.doesNotMatch(idle, />Steer</);
  }
  for (const message of ["ordinary", "Discuss #12", "/tmp/file", "text /review"])
    assert.match(render({ messages: [{ id: "ordinary", message, created_at: 1 }] }), />Steer</, message);
});

test("voice metadata does not make slash commands steerable", () => {
  const voice = { id: "voice", duration_ms: 1200, mime: "audio/webm" };
  for (const message of ["/goal next", "/library:docs inspect", "/library:invalid/path"])
    assert.doesNotMatch(render({ messages: [{ id: "voice-command", message, voice, created_at: 1 }] }), />Steer</, message);
  assert.match(render({ messages: [{ id: "voice", message: "ordinary voice text", voice, created_at: 1 }] }), />Steer</);
});

test("a queued message is sent rather than steered once nothing is running", () => {
  const html = render({ running: false, busy: true, messages: [{ id: "a", message: "first", created_at: 1 }] });
  assert.match(html, /Send now/);
  assert.doesNotMatch(html, /Steer/);
  assert.equal(html.match(/disabled=""/g).length, 3);
  assert.doesNotMatch(html, /aria-label="Drag to reorder"/);
});

test("attachment type icons precede message text for accepted and local queue entries", () => {
  for (const delivery_status of [undefined, "sending", "failed"]) {
    for (const [attachments, image, file] of [
      [[], false, false],
      [["photo.JPG", "plan.webp"], true, false],
      [["说明.md"], false, true],
      [["photo.jpg", "说明.md"], true, true],
    ]) {
      const html = render({ messages: [{ id: "files", message: "Follow-up", attachments, created_at: 1, delivery_status }] });
      assert.equal(html.includes('class="lucide lucide-image"'), image);
      assert.equal(html.includes('class="lucide lucide-file-text"'), file);
      assert.equal(html.includes('role="img"'), !!attachments.length);
      if (attachments.length) {
        assert.ok(html.includes(`aria-label="Attachments: ${attachments.join(", ")}"`));
        assert.ok(html.indexOf('role="img"') < html.indexOf("Follow-up"));
      }
    }
  }
});

test("local queue entries expose sending or recovery actions before they get a server ID", () => {
  const sending = render({ messages: [{ id: "local", message: "Immediate", created_at: 1, delivery_status: "sending" }] });
  assert.match(sending, /role="status"/);
  assert.match(sending, /Sending…/);
  assert.doesNotMatch(sending, />Steer<|aria-label="Delete queued message"|aria-label="Queued message actions"/);
  const failed = render({ messages: [{ id: "local", message: "Immediate", created_at: 1, delivery_status: "failed" }] });
  assert.match(failed, /Send failed/);
  assert.doesNotMatch(failed, /Edit message/);
  assert.match(failed, /aria-label="Queued message actions"/);
  assert.match(failed, /aria-label="Delete queued message"/);
});

test("a failed server queue entry keeps its recovery actions and error reason", () => {
  const reason = "Thread #12 is unavailable in this project";
  const html = render({ messages: [
    { id: "server", message: "Review #12", created_at: 1, send_error: reason },
  ] });
  assert.match(html, /role="status" title="Thread #12 is unavailable in this project"/);
  assert.match(html, /Send failed/);
  assert.match(html, /aria-label="Queued message actions"/);
  assert.match(html, /aria-label="Delete queued message"/);
  assert.doesNotMatch(html, />Steer</);
});

test("completed native controls confirm a fast delivery without queued entries or transcript parts", () => {
  const chat = { command_results: [
    { id: "queued-goal", command: "/goal", message: "No goal set.", created_at: 1 },
    { id: "another", client_message_id: "other", command: "/goal", message: "No goal set.", created_at: 1 },
  ], queued_messages: [], transcript: { parts: [] } };
  assert.deepEqual(deliveryReceipt(chat, "local"), { present: false, accepted: false });
  assert.deepEqual(deliveryReceipt(chat, "queued-goal"), { present: false, accepted: false }, "queue entry IDs are not client delivery IDs");
  chat.command_results.push({ id: "completed", client_message_id: "local", command: "/goal", message: "No goal set.", created_at: 2 });
  assert.deepEqual(deliveryReceipt(chat, "local"), { present: true, accepted: true });
  assert.deepEqual(chat.transcript.parts, []);
});

test("receipt identity distinguishes identical messages and provisional provider input", () => {
  const chat = { queued_messages: [{ message: "same", client_message_id: "other" }], transcript: { parts: [] } };
  assert.deepEqual(deliveryReceipt(chat, "local"), { present: false, accepted: false });
  chat.transcript.parts.push({ role: "user", text: "same", client_message_id: "local", pending: true });
  assert.deepEqual(deliveryReceipt(chat, "local"), { present: true, accepted: false });
  chat.transcript.parts[0].pending = false;
  assert.deepEqual(deliveryReceipt(chat, "local"), { present: true, accepted: true });
  chat.transcript.parts = [];
  chat.queued_messages[0].client_message_id = "local";
  assert.deepEqual(deliveryReceipt(chat, "local"), { present: true, accepted: true });
});
