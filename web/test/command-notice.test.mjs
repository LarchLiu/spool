import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { CommandNotice, CommandResults } from "../.test-build/components/web/src/command-notice.js";

const render = (results) => renderToStaticMarkup(createElement(CommandResults, { results }));

test("legacy and explicitly empty command result snapshots render no notice region", () => {
  assert.equal(render(undefined), "");
  assert.equal(render([]), "");
});

test("native command successes render as newest-first independent status notices with literal output", () => {
  const results = [
    { id: "queued-goal", command: "/goal clear", message: "No goal set.", created_at: 1 },
    { id: "queued-plan", command: "/plan", message: "Plan mode enabled.\n<no model turn>", created_at: 2 },
  ];
  const html = render(results);
  assert.equal(html.match(/role="status"/g)?.length, 2);
  assert.match(html, /<pre>\/goal clear\nNo goal set\.<\/pre>/);
  assert.match(html, /Plan mode enabled\.\n&lt;no model turn&gt;/);
  assert.ok(html.indexOf("/plan") < html.indexOf("/goal clear"));
  assert.equal(results[0].id, "queued-goal", "rendering does not mutate the snapshot order");
  assert.doesNotMatch(html, /assistant|transcript|message-footer|<button/);
  assert.equal(render(JSON.parse(JSON.stringify(results))), html, "reconnection reuses the complete list, not appended events");
  const replaced = render(results.slice(1));
  assert.equal(replaced.match(/role="status"/g)?.length, 1);
  assert.doesNotMatch(replaced, /No goal set/);
});

test("direct command notices retain selectable preformatted output and their dismiss action", () => {
  const html = renderToStaticMarkup(createElement(CommandNotice, {
    text: "Goal details\nNext step", dismiss: { label: "Dismiss", onClick: () => {} },
  }));
  assert.match(html, /role="status"/);
  assert.match(html, /<pre>Goal details\nNext step<\/pre>/);
  assert.match(html, /<button[^>]*aria-label="Dismiss"/);
});
