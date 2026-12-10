import { test } from "node:test";
import assert from "node:assert/strict";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  copyMessageText,
  MessageFooter,
  messageTime,
} from "../.test-build/components/web/src/message-footer.js";
import { TurnResponse } from "../.test-build/components/web/src/tool-activity.js";
import { turnPresentation } from "../.test-build/components/web/src/turn-presentation.js";

const t = (key) => key;
const timestamp = Date.parse("2026-10-29T02:34:56Z");
const renderFooter = (
  role,
  text = "**Original**\n\nMessage",
  time = timestamp,
) =>
  renderToStaticMarkup(
    createElement(MessageFooter, {
      role,
      text,
      timestamp: time,
      locale: "en",
      t,
    }),
  );

test("user footers put time before copy, while agent footers put copy before time", () => {
  const user = renderFooter("user");
  assert.match(user, /class="message-footer message-footer-user"/);
  assert.ok(user.indexOf("<time") < user.indexOf("<button"));
  const assistant = renderFooter("assistant");
  assert.match(assistant, /class="message-footer message-footer-assistant"/);
  assert.ok(assistant.indexOf("<button") < assistant.indexOf("<time"));
  for (const html of [user, assistant]) {
    assert.match(html, /dateTime="2026-10-29T02:34:56.000Z"/);
    assert.match(html, /<time[^>]*title="[^"]+"/);
    assert.match(html, /type="button"[^>]*aria-label="Copy message"/);
    assert.match(html, /lucide-copy/);
    assert.match(html, /role="status"/);
    assert.doesNotMatch(html, /\*\*Original\*\*/);
  }
});

test("delivery status precedes the author and timestamp in the same footer", () => {
  const html = renderToStaticMarkup(createElement(MessageFooter, {
    role: "user", author: "Owner", text: "Message", timestamp, locale: "en", t,
    leading: createElement("span", { role: "status" }, "Sending…"),
  }));
  assert.ok(html.indexOf("Sending…") < html.indexOf('class="message-author"'));
  assert.ok(html.indexOf('class="message-author"') < html.indexOf("<time"));
});

test("assistant fork is beside copy and before time, with an independent disabled state", () => {
  for (const disabled of [false, true]) {
    const html = renderToStaticMarkup(createElement(MessageFooter, {
      role: "assistant", text: "Answer", timestamp, t, onFork() {}, forkDisabled: disabled,
    }));
    assert.ok(html.indexOf('aria-label="Copy message"') < html.indexOf('aria-label="Fork from here"'));
    assert.ok(html.indexOf('aria-label="Fork from here"') < html.indexOf("<time"));
    assert.match(html, /lucide-git-fork/);
    const button = html.match(/<button[^>]*aria-label="Fork from here"[^>]*>/)[0];
    assert.equal(button.includes('disabled=""'), disabled);
  }
  for (const role of ["user", "assistant"]) {
    const html = renderToStaticMarkup(createElement(MessageFooter, { role, text: "Text", t, ...(role === "user" ? { onFork() {} } : {}) }));
    assert.doesNotMatch(html, /Fork from here/);
  }
});

test("running answers and replies without an answer have no fork action", () => {
  for (const [running, parts] of [[true, [{ role: "assistant", kind: "text", phase: "final_answer", text: "Partial" }]],
    [false, [{ role: "assistant", kind: "thinking", text: "Process" }]]]) {
    const html = renderToStaticMarkup(createElement(TurnResponse, { parts, running, summary: "Worked", t, onFork() {} }));
    assert.doesNotMatch(html, /Fork from here/);
  }
});

test("message times follow the viewer locale and omit missing or invalid timestamps", (context) => {
  context.mock.timers.enable({ apis: ["Date"], now: timestamp });
  for (const locale of ["en", "zh-CN", "ja"]) {
    const time = messageTime(timestamp, locale);
    assert.equal(time.dateTime, new Date(timestamp).toISOString());
    assert.equal(
      time.label,
      new Intl.DateTimeFormat(locale, {
        hour: "2-digit",
        minute: "2-digit",
        hour12: false,
      }).format(timestamp),
    );
  }
  for (const time of [undefined, 0, -1, NaN, Infinity, 1e20]) {
    assert.equal(messageTime(time, "en"), null);
    assert.doesNotMatch(renderFooter("assistant", "Reply", time || 0), /<time/);
  }
});

test("message dates show only time today, month/day this year and the full date in other years", (context) => {
  context.mock.timers.enable({
    apis: ["Date"],
    now: new Date(2026, 9, 29, 12).getTime(),
  });
  const cases = [
    { date: new Date(2025, 9, 29, 12), showYear: true, showDate: true },
    { date: new Date(2026, 0, 1, 0, 15), showYear: false, showDate: true },
    { date: new Date(2026, 9, 28, 23, 59), showYear: false, showDate: true },
    { date: new Date(2026, 9, 29, 0), showYear: false, showDate: false },
    { date: new Date(2026, 9, 29, 23, 59), showYear: false, showDate: false },
    { date: new Date(2026, 9, 30, 0, 1), showYear: false, showDate: true },
    { date: new Date(2027, 9, 29, 12), showYear: true, showDate: true },
  ];
  for (const locale of ["en", "zh-CN", "ja"]) {
    for (const { date, showYear, showDate } of cases) {
      const time = messageTime(date.getTime(), locale);
      const formatter = new Intl.DateTimeFormat(locale, {
        ...(showYear ? { year: "numeric" } : {}),
        ...(showDate ? { month: "2-digit", day: "2-digit" } : {}),
        hour: "2-digit",
        minute: "2-digit",
        hour12: false,
      });
      assert.equal(time.label, formatter.format(date));
      assert.equal(time.dateTime, date.toISOString());
      assert.equal(time.title, date.toLocaleString(locale, { hour12: false }));
    }
  }
  context.mock.timers.setTime(new Date(2027, 0, 1, 0, 1).getTime());
  assert.match(messageTime(timestamp, "zh-CN").label, /2026/);
  assert.doesNotMatch(
    messageTime(new Date(2027, 0, 1, 0, 15).getTime(), "zh-CN").label,
    /2027/,
  );
});

test("message date labels follow the local day when formatting again after midnight", (context) => {
  context.mock.timers.enable({
    apis: ["Date"],
    now: new Date(2026, 9, 29, 23, 59).getTime(),
  });
  const date = new Date(2026, 9, 29, 12, 34);
  const time = messageTime(date.getTime(), "zh-CN");
  assert.equal(time.label, "12:34");
  context.mock.timers.setTime(new Date(2026, 9, 30, 0, 1).getTime());
  assert.equal(messageTime(date.getTime(), "zh-CN").label, "10/29 12:34");
  assert.equal(messageTime(date.getTime(), "zh-CN").title, time.title);
});

test("message date style and displayed timestamps use the same time zone", () => {
  const now = Date.parse("2027-01-01T00:30:00Z");
  const timestamp = Date.parse("2026-12-31T23:00:00Z");
  for (const [zone, includeYear] of [["UTC", true], ["America/Los_Angeles", false]]) {
    const time = messageTime(timestamp, "en", now, zone);
    const full = { year: "numeric", month: "numeric", day: "numeric", hour: "numeric", minute: "numeric", second: "numeric" };
    const date = includeYear ? { year: "numeric", month: "2-digit", day: "2-digit" } : {};
    assert.equal(time.label, new Intl.DateTimeFormat("en", {
      ...date, hour: "2-digit", minute: "2-digit", hour12: false, timeZone: zone,
    }).format(timestamp));
    assert.equal(time.title, new Intl.DateTimeFormat("en", { ...full, hour12: false, timeZone: zone }).format(timestamp));
    assert.equal(time.dateTime, new Date(timestamp).toISOString());
  }
});

test("attachment-only messages disable copy without losing their send time", () => {
  const html = renderFooter("user", "");
  assert.match(html, /<time/);
  assert.match(html, /<button[^>]*disabled=""/);
});

test("agent footers use completion time and copy only the final answer, not hidden activity", async () => {
  const parts = [
    { role: "assistant", kind: "text", phase: "commentary", text: "Progress" },
    { role: "assistant", kind: "thinking", text: "Private reasoning" },
    { role: "assistant", kind: "tool_use", name: "Read", text: "tool input" },
    {
      role: "assistant",
      kind: "text",
      phase: "final_answer",
      text: "**Done**\n\n```js\n  code();\n```",
    },
  ];
  const html = renderToStaticMarkup(
    createElement(TurnResponse, {
      parts,
      t,
      running: false,
      summary: "Worked",
      timestamp,
      locale: "en",
    }),
  );
  assert.match(html, /class="message-footer message-footer-assistant"/);
  assert.match(html, /dateTime="2026-10-29T02:34:56.000Z"/);
  assert.ok(
    html.indexOf("<strong>Done</strong>") < html.indexOf("message-footer"),
  );
  const copies = [];
  await copyMessageText(
    turnPresentation(parts, false).answer,
    { writeText: async (text) => copies.push(text) },
    {},
  );
  assert.deepEqual(copies, [parts.at(-1).text]);
  const working = renderToStaticMarkup(
    createElement(TurnResponse, {
      parts: parts.slice(0, 3),
      t,
      running: true,
      summary: "Working",
    }),
  );
  assert.doesNotMatch(working, /message-footer|Copy message/);
});

function legacyClipboard(copied = true) {
  const events = [];
  const range = {};
  const textarea = {
    style: {},
    focus: (options) => events.push(["focus textarea", options]),
    select: () => events.push("select"),
    remove: () => events.push("remove"),
  };
  const doc = {
    activeElement: {
      focus: (options) => events.push(["restore focus", options]),
    },
    getSelection: () => ({
      rangeCount: 1,
      getRangeAt: () => ({ cloneRange: () => range }),
      removeAllRanges: () => events.push("clear selection"),
      addRange: (value) => events.push(["restore selection", value]),
    }),
    createElement: (tag) => {
      assert.equal(tag, "textarea");
      return textarea;
    },
    body: { append: (value) => assert.equal(value, textarea) },
    execCommand: (command) => {
      assert.equal(command, "copy");
      events.push("copy");
      return copied;
    },
  };
  return { events, range, textarea, doc };
}

test("clipboard API copies the exact Markdown without touching the document", async () => {
  const text = "**Hello**\n\n```html\n  <div>original</div>\n```\n";
  const copies = [];
  await copyMessageText(
    text,
    { writeText: async (value) => copies.push(value) },
    {},
  );
  assert.deepEqual(copies, [text]);
});

test("HTTP/webview fallback restores focus and selected text after copying", async () => {
  for (const clipboard of [
    {},
    {
      writeText: async () => {
        throw new Error("Not allowed");
      },
    },
  ]) {
    const f = legacyClipboard();
    await copyMessageText("  exact\ntext\n", clipboard, f.doc);
    assert.equal(f.textarea.value, "  exact\ntext\n");
    assert.equal(f.textarea.readOnly, true);
    assert.match(f.textarea.style.cssText, /position:fixed/);
    assert.deepEqual(f.events, [
      ["focus textarea", { preventScroll: true }],
      "select",
      "copy",
      "remove",
      ["restore focus", { preventScroll: true }],
      "clear selection",
      ["restore selection", f.range],
    ]);
  }
});

test("failed copies propagate failure and still clean up the fallback", async () => {
  const f = legacyClipboard(false);
  await assert.rejects(
    copyMessageText("text", {}, f.doc),
    /Clipboard copy failed/,
  );
  assert.ok(f.events.includes("remove"));
  assert.ok(f.events.some((event) => event[0] === "restore focus"));
  assert.ok(f.events.some((event) => event[0] === "restore selection"));
});
