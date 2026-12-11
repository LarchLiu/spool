import assert from "node:assert/strict";
import test from "node:test";
import { createElement, Fragment } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  observeUserMessageOverflow,
  hasUserMessage,
  UserMessage,
} from "../.test-build/components/web/src/user-message.js";
import { userMessageMarkdown } from "../.test-build/components/web/src/user-markdown.js";

test("filtered provider-only input hides the whole row while attachment-only input remains visible", () => {
  assert.equal(hasUserMessage("", []), false);
  assert.equal(hasUserMessage(" \n\t", []), false);
  assert.equal(hasUserMessage("Real prompt", []), true);
  assert.equal(hasUserMessage("", [{ id: "attachment" }]), true);
});

function overflowFixture(t, height = 40) {
  const previousStyle = globalThis.getComputedStyle;
  const previousObserver = globalThis.ResizeObserver;
  const observed = [];
  let resize;
  let disconnected = false;
  globalThis.getComputedStyle = () => ({ lineHeight: "24.5px" });
  globalThis.ResizeObserver = class {
    constructor(callback) {
      resize = callback;
    }
    observe(element) {
      observed.push(element);
    }
    disconnect() {
      disconnected = true;
    }
  };
  t.after(() => {
    if (previousStyle) globalThis.getComputedStyle = previousStyle;
    else delete globalThis.getComputedStyle;
    if (previousObserver) globalThis.ResizeObserver = previousObserver;
    else delete globalThis.ResizeObserver;
  });
  const markdown = {};
  const content = { scrollHeight: height, firstElementChild: markdown };
  const changes = [];
  const cleanup = observeUserMessageOverflow(content, (value) =>
    changes.push(value),
  );
  return {
    content,
    markdown,
    changes,
    observed,
    cleanup,
    resize: () => resize(),
    disconnected: () => disconnected,
  };
}

test("user messages preserve full Markdown and start collapsed without a premature toggle", () => {
  const text = "**Keep formatting**\n\n" + "Message line\n".repeat(30);
  const html = renderToStaticMarkup(
    createElement(UserMessage, { text, t: (key) => key }),
  );
  assert.match(html, /class="user-bubble"/);
  assert.match(html, /class="user-bubble-content"[^>]*data-expanded="false"/);
  assert.match(html, /<strong>Keep formatting<\/strong>/);
  assert.equal((html.match(/Message line/g) || []).length, 30);
  assert.doesNotMatch(html, /user-message-toggle|Show more|Show less/);
});

test("user messages display pasted SVG and XML source instead of dropping raw markup", () => {
  const svg =
    '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">\n  <path fill="currentColor" d="M3 7h18v10H3Z" />\n</svg>';
  for (const source of [
    svg,
    '<?xml version="1.0"?>\n' + svg,
    '<svg\n  viewBox="0 0 24 24"\n>\n  <path d="M3 7h18" />\n</svg>',
  ]) {
    const html = renderToStaticMarkup(
      createElement(UserMessage, {
        text: "**Use this icon**\n\n" + source + "\n\nKeep the detail.",
        t: (key) => key,
      }),
    );
    assert.match(html, /<strong>Use this icon<\/strong>/);
    for (const part of source.split(/(?=<svg)/i)) {
      assert.ok(
        html.includes(
          renderToStaticMarkup(createElement(Fragment, null, part.trimEnd())),
        ),
      );
    }
    assert.match(html, /<p>Keep the detail\.<\/p>/);
    assert.doesNotMatch(
      html,
      /<svg[^>]*viewBox="0 0 24 24"[^>]*>\s*<path fill=/,
    );
  }
});

test("raw markup stays inert while inline and fenced source remain visible", () => {
  const source =
    '<svg onload="alert(1)"><image href="https://example.com/track.svg" /></svg>';
  for (const text of [
    source,
    "Use " + source + " here.",
    "```svg\n" + source + "\n```",
    "<script>alert(1)</script>",
  ]) {
    const html = renderToStaticMarkup(
      createElement(UserMessage, { text, t: (key) => key }),
    );
    assert.ok(
      html.includes(
        renderToStaticMarkup(
          createElement(
            Fragment,
            null,
            text.startsWith("<script") ? text : source,
          ),
        ),
      ),
    );
    assert.doesNotMatch(html, /<script|<image|<svg[^>]*onload=/);
  }
});

test("SVG source handling preserves existing code, escaped markup and fence characters", () => {
  const svg = '<svg viewBox="0 0 24 24"><text>```</text></svg>';
  for (const text of [
    "`" + "<svg />" + "`",
    "```xml\n" + svg + "\n```",
    "    " + svg,
    "\\" + svg,
  ]) {
    assert.equal(userMessageMarkdown(text), text);
  }
  const source = "Before.\n\n" + svg + "\n\nAfter.";
  const html = renderToStaticMarkup(
    createElement(UserMessage, { text: source, t: (key) => key }),
  );
  assert.match(html, /<p>Before\.<\/p>/);
  assert.ok(
    html.includes(renderToStaticMarkup(createElement(Fragment, null, svg))),
  );
  assert.match(html, /<p>After\.<\/p>/);
  assert.equal((html.match(/class="markdown-code-block"/g) || []).length, 1);
});

test("unterminated SVG openings near the message limit preserve their source", () => {
  const tail = "<svg>".repeat(Math.floor((128 * 1024) / 5));
  assert.equal(userMessageMarkdown(tail), tail);
  const svg = '<svg viewBox="0 0 24 24"><path d="M3 7h18" /></svg>';
  const source = svg + "\n\n" + tail;
  const prepared = userMessageMarkdown(source);
  assert.equal(prepared, `\n\n\`\`\`svg\n${svg}\n\`\`\`\n\n\n\n${tail}`);
  const html = renderToStaticMarkup(
    createElement(UserMessage, { text: source, t: (key) => key }),
  );
  assert.equal((html.match(/class="markdown-code-block"/g) || []).length, 1);
  assert.ok(
    html.includes(renderToStaticMarkup(createElement(Fragment, null, svg))),
  );
  assert.equal((html.match(/&lt;svg&gt;/g) || []).length, tail.length / 5);
  assert.equal(html.includes(svg), false);
});

test("only messages taller than eight lines overflow, allowing for pixel rounding", async (t) => {
  for (const [height, expected] of [
    [24, false],
    [196, false],
    [197, false],
    [198, true],
    [900, true],
  ]) {
    await t.test(`${height}px`, (t) => {
      const f = overflowFixture(t, height);
      assert.deepEqual(f.changes, [expected]);
      f.cleanup();
    });
  }
});

test("overflow follows wrapping and Markdown height changes and disconnects on cleanup", (t) => {
  const f = overflowFixture(t);
  assert.deepEqual(f.observed, [f.content, f.markdown]);
  f.content.scrollHeight = 800;
  f.resize();
  f.content.scrollHeight = 100;
  f.resize();
  assert.deepEqual(f.changes, [false, true, false]);
  f.cleanup();
  assert.equal(f.disconnected(), true);
});
