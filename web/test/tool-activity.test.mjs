import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  ActivityDetail,
  activitiesFromParts,
  changeStats,
  displayActivity,
  ToolActivityList,
  TurnResponse,
  ToolDiffBoundary,
  toolResultDiffs,
  viewedImagePaths,
} from "../.test-build/components/web/src/tool-activity.js";
import { LocalFileContext } from "../.test-build/components/web/src/local-file-context.js";
import { projectFileURL } from "../.test-build/components/web/src/local-file-links.js";
import { turnPresentation, turnWorkLabel } from "../.test-build/components/web/src/turn-presentation.js";
import { shellOperations, toolCommand } from "../.test-build/components/web/src/tool-kind.js";

const t = (message, values = {}) =>
  message.replace(/\{(\w+)\}/g, (_, key) => String(values[key] ?? key));
const tool = (name, text) => ({ role: "assistant", kind: "tool_use", name, text });
const message = (text, phase, id) => ({ role: "assistant", kind: "text", text, phase, id });

test("system continuation keeps earlier answers in process and never renders a user instruction", () => {
  const system = { role: "system", kind: "continuation", text: "System: delegated tasks finished; continuing the assignment", input_id: "internal" };
  const parts = [message("Waiting for child", "final_answer"), system, message("Verified final result", "final_answer")];
  const presentation = turnPresentation(parts, false);
  assert.equal(presentation.answer, "Verified final result");
  assert.deepEqual(presentation.process, parts.slice(0, 2));
  const html = renderToStaticMarkup(createElement(ToolActivityList, { parts: presentation.process, backend: "codex", t, live: true }));
  assert.match(html, /System: delegated tasks finished; continuing the assignment/);
  assert.match(html, /Waiting for child/);
  assert.doesNotMatch(html, /tool-progress-user|user-row|user-message/);
  assert.equal(activitiesFromParts([system], "codex", t)[0].noDetails, true);
});

test("待验收交回显示为宿主事项，不冒充模型答复或新用户输入", () => {
  const system = { role: "system", kind: "work_acceptance", text: "Host handoff", id: "handoff" };
  for (const phase of ["final_answer", undefined]) {
    const parts = [message("Parent finished", phase), system];
    const value = turnPresentation(parts, false);
    assert.equal(value.answer, "Parent finished");
    assert.deepEqual(value.process, [system]);
  }
  const value = turnPresentation([message("Parent finished"), system], false);
  const activities = activitiesFromParts(value.process, "codex", t);
  assert.equal(activities.length, 1);
  assert.equal(activities[0].label, "Pending acceptance");
  assert.match(activities[0].detail, /turn ended without completing acceptance/);
  const html = renderToStaticMarkup(createElement(ToolActivityList, { parts: value.process, backend: "codex", t, live: true }));
  assert.match(html, /Pending acceptance/);
  assert.doesNotMatch(html, /user-row|user-message/);
});

test("work progress notices remain visible without replacing the model answer", () => {
  for (const text of [
    "Work has made no substantive progress across two completed rework or review round trips. Change the plan, explain the basis for continuing, or ask the user to decide. The work remains unfinished.",
    "Work still has no substantive progress after the replanning reminder. This turn is handing the unfinished work back to the user. No healthy Worker was stopped and no work or Thread was automatically closed.",
  ]) {
    const system = { role: "system", kind: "work_progress", text, id: "progress" };
    for (const phase of ["final_answer", undefined]) {
      const value = turnPresentation([message("Parent finished", phase), system], false);
      assert.equal(value.answer, "Parent finished");
      assert.deepEqual(value.process, [system]);
      const activities = activitiesFromParts(value.process, "codex", t);
      assert.equal(activities.length, 1);
      assert.equal(activities[0].detail, text);
      const html = renderToStaticMarkup(createElement(ToolActivityList, { parts: value.process, backend: "codex", t, live: true }));
      assert.match(html, /work.overview/);
      assert.doesNotMatch(html, /user-row|user-message/);
    }
  }
});

test("新答复只执行当前模型答复中的组件，历史正文保持源码", () => {
  const source = '```intelligent-ui\nexport default () => <Text>local</Text>;\n```\n';
  const old = { ...message(source, undefined, "old"), text_origin: "model" };
  const current = { ...message(source, "final_answer", "current"), text_origin: "model" };
  for (const boundary of [
    { role: "system", kind: "continuation", text: "continue" },
    { role: "user", kind: "text", id: "new-input", text: "next" },
  ]) {
    const html = renderToStaticMarkup(createElement(TurnResponse, {
      parts: [old, boundary, current], t, running: true, summary: null,
      intelligentUI: { scopeId: "new-answer", allowEOFClose: false },
    }));
    assert.equal((html.match(/iui-block-header/g) ?? []).length, 1);
    assert.equal((html.match(/iui-block-loading/g) ?? []).length, 1);
  }
});

test("模型流式正文使用完整逻辑 Markdown，commentary 和未知来源不执行", () => {
  const source = '```intelligent-ui\nexport default () => <Text>正式组件</Text>;\n```\n';
  const draft = { ...message(source, "commentary", "draft"), text_origin: "model" };
  const chunks = [
    { ...message(source.slice(0, 40), undefined, "same-message"), text_origin: "model" },
    { ...message(source.slice(40), undefined, "same-message"), text_origin: "model" },
  ];
  const parts = [draft, ...chunks];
  const live = turnPresentation(parts, true, true);
  assert.equal(live.answer, source);
  assert.deepEqual(live.process, [draft]);
  const html = renderToStaticMarkup(createElement(TurnResponse, {
    parts, t, running: true, summary: null,
    intelligentUI: { scopeId: "live-answer", allowEOFClose: false },
  }));
  assert.equal((html.match(/iui-block-loading/g) ?? []).length, 1);
  assert.equal((html.match(/iui-block-header/g) ?? []).length, 1);
  assert.match(html, /data-response-state="streaming"/);
  const unknown = { ...chunks[0], text_origin: undefined };
  assert.equal(turnPresentation([unknown], true, true).answer, "");
  assert.equal(turnPresentation([draft], true, true).answer, "");
});

test("同一消息的空白片段和多个组件在流式到完成之间使用相同解析输入", () => {
  const texts = [
    '```intelligent-ui\nexport default () => <Text>一</Text>;',
    '\n',
    '```\n\n```intelligent-ui\nexport default () => <Text>二</Text>;\n```\n',
  ];
  const parts = texts.map(text => ({ ...message(text, undefined, "shared"), text_origin: "model" }));
  assert.equal(turnPresentation(parts, true, true).answer, texts.join(""));
  assert.equal(turnPresentation(parts, false, true).answer, texts.join(""));
  for (let index = 0; index < parts.length; index++) {
    const phased = parts.map((part, position) => position === index ? { ...part, phase: "final_answer" } : part);
    assert.equal(turnPresentation(phased, true, true).answer, texts.join(""));
  }
  const html = renderToStaticMarkup(createElement(TurnResponse, {
    parts, t, running: true, summary: null,
    intelligentUI: { scopeId: "two-blocks", allowEOFClose: false },
  }));
  assert.equal((html.match(/iui-block-loading/g) ?? []).length, 2);
  assert.doesNotMatch(html, /iui-block-streaming/);
});

test("truncated model answers remain readable but never gain execution eligibility", () => {
  const source = '```intelligent-ui\nexport default () => <Text>clipped</Text>;\n```\n';
  const part = { ...message(source, "final_answer", "clipped"), text_origin: "model", cut: 10 };
  assert.equal(turnPresentation([part], false).answer, source);
  assert.equal(turnPresentation([part], false).allModelAnswer, false);
  const html = renderToStaticMarkup(createElement(TurnResponse, {
    parts: [part], t, running: false, summary: null,
    intelligentUI: { scopeId: "clipped", allowEOFClose: true },
  }));
  assert.doesNotMatch(html, /iui-block-header|iui-block-loading/);
});

test("native command tasks display progress and terminal state before their report", () => {
  for (const [status, label] of [["running", "Running"], ["completed", "Completed"], ["failed", "Failed"]]) {
    const part = { ...tool("/code-review", "/code-review\nChecking changed files\nTool uses: 3"), id: "review", tool: { kind: "task", version: status, bytes: 50, status, duration_ms: 1500 } };
    const activity = displayActivity(part, "claude", t);
    assert.equal(activity.label, "/code-review");
    const html = renderToStaticMarkup(createElement(ToolActivityList, { parts: [part], backend: "claude", t, live: true }));
    assert.match(html, new RegExp(`/code-review</span><span class="tool-activity-outcome">${label}<`));
    const detail = renderToStaticMarkup(createElement(ActivityDetail, { activity, t }));
    assert.match(detail, /Checking changed files/);
    assert.match(detail, /Tool uses: 3/);
  }
});

test("compound Codex and Claude commands fold into one summary and have no per-step details", () => {
  const cases = JSON.parse(readFileSync(new URL("../../android/app/src/test/resources/tool-operations.json", import.meta.url), "utf8"));
  for (const fixture of cases) {
    const part = { ...tool(fixture.name, fixture.input ? JSON.stringify(fixture.input) : fixture.text), id: "call" };
    const result = { role: "tool", kind: "tool_result", id: "call", text: "combined output" };
    const original = JSON.stringify(part);
    const activities = activitiesFromParts([part, result], "claude", t);
    if (fixture.operations.length) {
      assert.deepEqual(shellOperations(toolCommand(part.text, fixture.input)), fixture.operations, fixture.id);
      assert.equal(activities.length, fixture.operations.length, fixture.id);
      const projected = { ...part, text: "", tool: { kind: "shell", operations: fixture.operations, href: "/chats/chat/tool-detail?ref=call" } };
      const lazy = activitiesFromParts([projected, result], "claude", t);
      assert.deepEqual(lazy.map(a => [a.kind, a.label, a.noDetails]), activities.map(a => [a.kind, a.label, a.noDetails]), fixture.id + " lazy");
      for (const activity of activities) {
        assert.equal(activity.use, part);
        assert.equal(activity.result, result);
        assert.equal(activity.noDetails, true);
        assert.equal(renderToStaticMarkup(createElement(ActivityDetail, { activity, t })), "");
      }
      for (const input of [[part, result], [projected, result]]) {
        const html = renderToStaticMarkup(createElement(ToolActivityList, { parts: input, backend: "claude", t, live: true }));
        assert.equal((html.match(/tool-activity-compound/g) || []).length, 1, fixture.id);
        assert.match(html, /class="tool-activity-summary" aria-expanded="false"/);
        assert.doesNotMatch(html, /tool-activity-static/);
        assert.doesNotMatch(html, /<button[^>]+class="tool-activity-item-summary|class="tool-detail"/);
      }
    } else {
      assert.equal(activities.length, 1, fixture.id);
      assert.ok(!activities[0].noDetails, fixture.id);
    }
    assert.equal(JSON.stringify(part), original, "provider input must remain unchanged");
  }
});

test("compound summaries deduplicate kinds and keep original calls and progress boundaries", () => {
  const command = tool("Bash", JSON.stringify({ command: "git status --short; cat browser-report.json; rg TODO src | head -20" }));
  const parts = [tool("Read", '{"file_path":"before.txt"}'), { ...command, id: "one" },
    { ...command, id: "two" }, message("Progress between calls", "commentary"), { ...command, id: "three" },
    tool("Read", '{"file_path":"after.txt"}')];
  const html = renderToStaticMarkup(createElement(ToolActivityList, { parts, backend: "claude", t, live: true }));
  assert.equal((html.match(/tool-activity-compound/g) || []).length, 3);
  assert.equal((html.match(/Ran command, read files/g) || []).length, 3);
  assert.match(html, /Read before.txt/); assert.match(html, /Read after.txt/);
  assert.doesNotMatch(html, /browser-report|rg TODO|tool-activity-static|read files, read files/);
  assert.match(html, /Progress between calls/);
  const sameKind = renderToStaticMarkup(createElement(ToolActivityList, { parts: [tool("shell", "cat a; cat b"), tool("shell", "cat c; cat d")], t, live: true }));
  assert.equal((sameKind.match(/tool-activity-compound/g) || []).length, 2);
});

test("derived command rows retain original IDs through out-of-order results", () => {
  const one = { ...tool("Bash", '{"command":"git status; cat a.txt"}'), id: "one" };
  const two = { ...tool("exec_command", '{"cmd":"cat b.txt; rg TODO src | head -20"}'), id: "two" };
  const result = id => ({ role: "tool", kind: "tool_result", id, text: id + " output" });
  const activities = activitiesFromParts([one, two, result("two"), result("one")], "codex", t);
  assert.deepEqual(activities.map(a => [a.use.id, a.result.id, a.noDetails]), [["one", "one", true], ["one", "one", true], ["two", "two", true], ["two", "two", true]]);
  assert.deepEqual(activities.map(a => a.label), ["Ran command · git status", "Read a.txt", "Read b.txt", "Searched for TODO in src"]);
});

test("DSH live results stay inside their tool cards and override the running status", () => {
  const calls = ["a", "b"].map(id => ({ ...tool("read_file", JSON.stringify({ path: id + ".txt" })), id,
    tool: { kind: "read", path: id + ".txt", status: "running", version: id, bytes: 1 } }));
  const results = ["b", "a"].map(id => ({ role: "tool", kind: "tool_result", id, text: id + " output",
    tool: { kind: "other", status: id === "b" ? "failed" : "completed", version: id + "-result", bytes: 8 } }));
  const parts = [...calls, ...results];
  const activities = activitiesFromParts(parts, "deepseek-harness", t);
  assert.equal(activities.length, 2);
  assert.deepEqual(activities.map(activity => [activity.use.id, activity.result.id]), [["a", "a"], ["b", "b"]]);
  const html = renderToStaticMarkup(createElement(ToolActivityList, { parts, backend: "deepseek-harness", t, live: true }));
  assert.doesNotMatch(html, /Tool result|tool-activity-outcome">Running/);
  assert.match(html, /tool-activity-outcome">Failed/);
});

test("a lone pipeline is one call with its own details, labelled by what it searched or read", () => {
  const search = { ...tool("Bash", '{"command":"rg -n TODO src | head -20"}'), id: "search" };
  const read = { ...tool("exec_command", '{"cmd":"sed -n \'1,40p\' src/a.go"}'), id: "read" };
  const activities = activitiesFromParts([search, read], "claude", t);
  assert.deepEqual(activities.map(a => [a.kind, a.label, a.noDetails]), [["search", "Searched for TODO in src", undefined], ["read", "Read src/a.go", undefined]]);
});

test("a compound command keeps its complete command and combined output under its rows", () => {
  const operations = [{ kind: "read", command: "cat a.txt", path: "a.txt" }, { kind: "search", command: "rg TODO src", path: "src", query: "TODO" }];
  const use = { ...tool("shell", ""), id: "call", tool: { kind: "shell", operations, version: "v1", bytes: 24, ref: "use", href: "/chats/chat/tool-detail?ref=use", status: "failed", exit_code: 2 } };
  const result = { role: "tool", kind: "tool_result", id: "call", text: "", tool: { kind: "other", version: "v2", bytes: 9, ref: "result", href: "/chats/chat/tool-detail?ref=result" } };
  const activities = activitiesFromParts([use, result], "codex", t);
  assert.deepEqual(activities.map(a => a.label), ["Read a.txt", "Searched for TODO in src"]);
  const collapsed = renderToStaticMarkup(createElement(ToolActivityList, { parts: [use, result], backend: "codex", t, live: true }));
  assert.match(collapsed, /Read files, searched files<\/span><span class="tool-activity-outcome">Exit code 2</);
  assert.doesNotMatch(collapsed, /Command and output/);
});

test("failed and declined calls say so and do not count as changes", () => {
  const edit = (id, status) => ({ ...tool("fileChange", "*** Update File: a.go"), id, tool: { kind: "write", path: "a.go", version: id, bytes: 1, status, changes: { additions: 3, deletions: 1 } } });
  const run = (id, summary) => ({ ...tool("shell", "npm test"), id, tool: { kind: "shell", version: id, bytes: 1, ...summary } });
  const failedResult = { role: "tool", kind: "tool_result", id: "claude", text: "boom", tool: { kind: "other", version: "r", bytes: 4, status: "failed" } };
  const cases = [
    [[edit("ok", "completed")], "", "+3 -1"],
    [[edit("declined", "declined")], "Declined", ""],
    [[edit("failed", "failed")], "Failed", ""],
    [[run("exit", { status: "failed", exit_code: 1 })], "Exit code 1", ""],
    [[run("running", { status: "running" })], "", ""],
    [[{ ...tool("Bash", '{"command":"npm test"}'), id: "claude" }, failedResult], "Failed", ""],
  ];
  for (const [parts, outcome, stats] of cases) {
    const activities = activitiesFromParts(parts, "codex", t);
    const html = renderToStaticMarkup(createElement(ToolActivityList, { parts, backend: "codex", t, live: true }));
    assert.equal((html.match(/class="tool-activity-outcome">([^<]*)</) || [])[1] || "", outcome, parts[0].id);
    assert.equal(changeStats(activities), stats, parts[0].id);
    if (["failed", "declined"].includes(parts[0].tool?.status) && parts[0].name === "fileChange") {
      assert.equal(activities[0].label, "Edit a.go");
      assert.doesNotMatch(html, /Edited a\.go/);
    }
  }
  const group = [edit("one", "completed"), edit("two", "failed"), edit("three", "completed")];
  const html = renderToStaticMarkup(createElement(ToolActivityList, { parts: group, backend: "codex", t, live: true }));
  assert.match(html, /Edited files<\/span><span class="tool-activity-outcome">1 failed</);
  assert.match(html, /class="tool-activity-stats"><span class="tool-activity-additions">\+6<\/span> <span class="tool-activity-deletions">−2<\/span><\/span><span class="tool-activity-caret">/);
  const rejected = [edit("one", "failed"), edit("two", "declined")];
  assert.match(renderToStaticMarkup(createElement(ToolActivityList, { parts: rejected, backend: "codex", t, live: true })), /Edit files<\/span>/);
});

test("Codex and Claude tool classification matches server and native shared regression cases", () => {
  const cases = JSON.parse(readFileSync(new URL("../../android/app/src/test/resources/tool-classification.json", import.meta.url), "utf8"));
  const labels = { shell: "Ran command", list: "Listed files", read: "Read files", search: "Searched files", web: "Searched the web" };
  for (const fixture of cases) {
    const part = tool(fixture.name, fixture.input ? JSON.stringify(fixture.input) : fixture.text);
    const activity = displayActivity(part, "claude", t);
    assert.equal(activity.kind, fixture.kind, fixture.id);
    if (labels[fixture.kind] && !fixture.path && !fixture.query) assert.equal(activity.label, labels[fixture.kind], fixture.id);
    const projected = displayActivity({ ...part, text: "", tool: { kind: fixture.kind, path: fixture.path, query: fixture.query } }, "claude", t);
    if (fixture.kind !== "image") assert.equal(projected.label, activity.label, fixture.id + " lazy projection");
  }
});

test("Codex view_image and Claude Read images render grouped thumbnails with complete chat-scoped paths", () => {
  const path = "/work/build/artifacts/page 1.png";
  for (const name of ["view_image", "functions.view_image", "mcp__tools__view_image", "Read"]) {
    assert.deepEqual(viewedImagePaths(tool(name, JSON.stringify({ file_path: path }))), [path]);
  }
  assert.deepEqual(viewedImagePaths(tool("Read", '{"file_path":"main.go"}')), []);
  const parts = [tool("functions.view_image", JSON.stringify({ path })), tool("view_image", '{"path":"page2.png"}'), message("Checked both pages", "commentary"), tool("Read", '{"file_path":"page3.png"}')];
  const html = renderToStaticMarkup(createElement(LocalFileContext.Provider, { value: {
    imageURL: (target) => projectFileURL("project", target.path, "image", "chat"),
    previewImage() {},
  } }, createElement(ToolActivityList, { parts, backend: "codex", t, live: true })));
  assert.match(html, /Viewed 2 images/);
  assert.match(html, /Viewed 1 image/);
  assert.equal((html.match(/class="viewed-image"/g) || []).length, 3);
  assert.match(html, /src="\/api\/chats\/chat\/file\?path=%2Fwork%2Fbuild%2Fartifacts%2Fpage\+1.png&amp;image=1"/);
  assert.match(html, /object-fit|loading="lazy"/);
  assert.ok(html.indexOf("Viewed 2 images") < html.indexOf("Checked both pages"));
  assert.doesNotMatch(html, /<pre>|&quot;path&quot;|tool-detail/);
});

test("Claude parallel image results pair by tool_use_id and prefer persisted images over missing files", () => {
  const first = { ...tool("Read", '{"file_path":"first.png"}'), id: "one" };
  const second = { ...tool("Read", '{"file_path":"second.png"}'), id: "two" };
  const result = (id) => ({ role: "tool", kind: "tool_result", id, text: "", tool: { kind: "other", image_urls: [`/api/chats/chat/tool-image?ref=${id}&index=0`] } });
  const parts = [first, second, result("two"), result("one")];
  const activities = activitiesFromParts(parts, "claude", t);
  assert.equal(activities.length, 2);
  assert.equal(activities[0].result.id, "one");
  assert.equal(activities[1].result.id, "two");
  const html = renderToStaticMarkup(createElement(ToolActivityList, { parts, backend: "claude", t, live: true }));
  assert.match(html, /Viewed 2 images/);
  assert.equal((html.match(/<img /g) || []).length, 2);
  assert.match(html, /tool-image\?ref=one&amp;index=0/);
  assert.doesNotMatch(html, /disabled|<pre>|attachments/);
});

test("native Codex imageView summaries preview saved pixels without reopening the original file", () => {
  const source = "/api/chats/chat/tool-image?ref=native-tool-eyJjIjoiY2hhdCJ9&index=0";
  const part = { ...tool("view_image", ""), id: "image-call", tool: { kind: "image", image_paths: ["/removed/screenshot.png"], image_urls: [source] } };
  const html = renderToStaticMarkup(createElement(LocalFileContext.Provider, { value: {
    imageURL() { throw new Error("Removed screenshot must use saved tool pixels"); }, previewImage() {},
  } }, createElement(ToolActivityList, { parts: [part], backend: "codex", t, live: true })));
  assert.match(html, /Viewed 1 image/);
  assert.match(html, /tool-image\?ref=native-tool-eyJjIjoiY2hhdCJ9&amp;index=0/);
  assert.doesNotMatch(html, /disabled|<pre>|\/file\?/);
});

test("lazy image summaries and parallel batches retain thumbnails without loading raw tool bodies", () => {
  const batch = tool("multi_tool_use.parallel", JSON.stringify({ tool_uses: ["a.png", "b.png"].map((path) => ({ recipient_name: "functions.view_image", parameters: { path } })) }));
  assert.deepEqual(viewedImagePaths(batch), ["a.png", "b.png"]);
  const lazy = { ...batch, text: "", tool: { kind: "image", image_paths: ["a.png", "b.png"], href: "/chats/chat/tool-detail?ref=batch" } };
  const html = renderToStaticMarkup(createElement(ToolActivityList, { parts: [lazy], t, live: true }));
  assert.match(html, /Viewed 2 images/);
  assert.equal((html.match(/class="viewed-image"/g) || []).length, 2);
  assert.doesNotMatch(html, /Loading tool details|tool-detail-block|<pre>/);
  assert.deepEqual(viewedImagePaths(tool("Bash", '{"path":"a.png"}')), []);
});

test("unmatched image result IDs remain separate and remote or active image sources are never fetched", () => {
  const parts = [
    { ...tool("Read", '{"file_path":"notes.txt"}'), id: "text-call" },
    { role: "tool", kind: "tool_result", id: "other-call", text: "[image]", images: ["https://example.com/track.png", "data:image/svg+xml;base64,PHN2Zz4="] },
  ];
  const activities = activitiesFromParts(parts, "claude", t);
  assert.equal(activities.length, 2);
  assert.equal(activities[0].kind, "read");
  assert.equal(activities[0].result, undefined);
  const html = renderToStaticMarkup(createElement(ToolActivityList, { parts, backend: "claude", t, live: true }));
  assert.match(html, /Viewed 2 images/);
  assert.doesNotMatch(html, /<img|src=|https:\/\/example.com|data:image/);
});

test("compaction is only a live work label, never a historical status", () => {
  const turn = { status: "running", compacting: true, started_at: 1000 };
  assert.equal(turnWorkLabel(turn, t, 6000), "Compacting context…");
  assert.equal(turnWorkLabel(turn, t, 6000, true), "Compacting context…");
  assert.equal(turnWorkLabel({ ...turn, compacting: false }, t, 6000), "Working for 5s");
  assert.equal(turnWorkLabel({ ...turn, compacting: false }, t, 62000, true), "Working for 1m 1s");
  for (const status of ["completed", "stopped", "failed", "interrupted"]) {
    assert.doesNotMatch(turnWorkLabel({ ...turn, status, finished_at: 6000 }, t, 9000), /Compacting/);
  }
});

test("partial answers keep the work label live until the turn finishes", () => {
  const turn = { status: "running", started_at: 1000 };
  for (const answered of [false, true]) {
    assert.equal(turnWorkLabel(turn, t, 6000, answered), "Working for 5s");
    assert.equal(turnWorkLabel(turn, t, 62000, answered), "Working for 1m 1s");
  }
  assert.equal(turnWorkLabel({ ...turn, status: "completed", finished_at: 6000 }, t, 62000, true), "Worked for 5s");
  assert.equal(turnWorkLabel({ ...turn, status: "stopped" }, t, 62000, true), "Stopped");
});

test("thinking summaries keep their icon and full Markdown in a compact preview", () => {
  const title = "Designing the animation ".repeat(30).trim();
  const text = `**${title}**\n\nMore details with \`code\`.\n\n- Final step`;
  for (const part of [
    { role: "assistant", kind: "thinking", text },
    tool("reasoning", text),
  ]) {
    const html = renderToStaticMarkup(createElement(ToolActivityList, {
      parts: [part], backend: "codex", t, live: true,
    }));
    assert.match(html, /class="tool-activity-item-summary"[^>]*aria-expanded="false"/);
    assert.match(html, /lucide-brain/);
    assert.match(html, /class="tool-thinking-label-prefix">Think<\/span>/);
    assert.match(html, /class="markdown markdown-preview"/);
    assert.ok(html.includes(`<strong>${title}</strong>`));
    assert.match(html, /<code>code<\/code>/);
    assert.doesNotMatch(html, /class="tool-detail"|<p>|<ul>/);
    const activity = displayActivity(part, "codex", t);
    assert.equal(activity.detail, text);
    const detail = renderToStaticMarkup(createElement(ActivityDetail, { activity, t }));
    assert.match(detail, /class="tool-detail-label">Thought<\/span>/);
    assert.match(detail, /class="markdown"><p><strong>/);
    assert.ok(detail.includes(`<strong>${title}</strong>`));
    assert.match(detail, /<ul>\n<li>Final step<\/li>/);
    assert.doesNotMatch(detail, /markdown-preview/);
  }
});

test("progress messages stay between tools and do not merge tool groups across them", () => {
  const parts = [
    message("First progress", "commentary", "first"),
    tool("Read", '{"file_path":"a.txt"}'),
    { role: "tool", kind: "tool_result", text: "contents" },
    message("Second progress", "commentary", "second"),
    tool("Read", '{"file_path":"b.txt"}'),
    message(" \n", undefined, "ack"),
  ];
  const presentation = turnPresentation(parts, true);
  assert.equal(presentation.answer, "");
  assert.equal(presentation.expanded, true);
  const activities = activitiesFromParts(presentation.process, "claude", t);
  assert.deepEqual(activities.map((item) => item.kind), ["message", "read", "message", "read"]);
  assert.equal(activities[1].result.text, "contents");
  const html = renderToStaticMarkup(createElement(TurnResponse, {
    parts, backend: "claude", t, running: true, summary: "Working for 5s",
  }));
  const positions = ["First progress", "Read a.txt", "Second progress", "Read b.txt"].map((text) => html.indexOf(text));
  assert.ok(positions.every((position) => position >= 0));
  assert.deepEqual(positions, [...positions].sort((a, b) => a - b));
  assert.equal((html.match(/class="tool-progress-message"/g) || []).length, 2);
  assert.doesNotMatch(html, /class="assistant"/);
});

test("steering user inputs stay among tools, retain their files and do not interrupt call-result pairing", () => {
  const call = { ...tool("Read", '{"file_path":"a.txt"}'), id: "call" };
  const input = { role: "user", kind: "text", id: "follow", text: "Follow up" };
  const file = { role: "user", kind: "context", id: "follow", name: "notes.txt", file_path: "/work/notes.txt", text: "notes.txt" };
  const next = { role: "user", kind: "text", id: "next", text: "Next input" };
  const result = { role: "tool", kind: "tool_result", id: "call", text: "contents" };
  const parts = [call, input, file, next, result, tool("Read", '{"file_path":"b.txt"}')];
  const activities = activitiesFromParts(parts, "codex", t);
  assert.deepEqual(activities.map(activity => activity.kind), ["read", "user", "user", "read"]);
  assert.deepEqual(activities[1].input, [input, file]);
  assert.equal(activities[0].result, result);
  const legacy = activitiesFromParts([call, { ...input, id: undefined }, result, { ...next, id: undefined }], "codex", t);
  assert.deepEqual(legacy.map(activity => activity.kind), ["read", "user", "user"]);
  const html = renderToStaticMarkup(createElement(ToolActivityList, { parts, t, live: true,
    renderUser: input => createElement("p", {}, input.map(part => part.text).join(" / ")) }));
  const positions = ["Read a.txt", "Follow up / notes.txt", "Next input", "Read b.txt"].map(text => html.indexOf(text));
  assert.ok(positions.every(position => position >= 0));
  assert.deepEqual(positions, [...positions].sort((a,b) => a-b));
  assert.equal((html.match(/tool-progress-user/g) || []).length, 2);
  const closed = renderToStaticMarkup(createElement(TurnResponse, { parts: [...parts, message("Final", "final_answer")], t, running: false, summary: "Worked for 5s" }));
  assert.match(closed, /Final/);
  assert.doesNotMatch(closed, /Follow up|Next input|Read a.txt|tool-progress-user/);
});

test("未标注阶段的模型消息不会在后续工具到来前自动收起工具过程", () => {
  const first = tool("Read", '{"file_path":"a.txt"}');
  const progress = { ...message("Still checking", undefined, "progress"), text_origin: "model" };
  const next = tool("Read", '{"file_path":"b.txt"}');
  const final = { ...message("Done", "final_answer", "final"), text_origin: "model" };
  const snapshots = [
    { parts: [first], answer: "", process: [first], expanded: true },
    { parts: [first, progress], answer: progress.text, process: [first], expanded: true },
    { parts: [first, progress, next], answer: "", process: [first, progress, next], expanded: true },
    { parts: [first, progress, next, final], answer: final.text, process: [first, progress, next], expanded: false },
  ];
  for (const { parts, answer, process, expanded } of snapshots) {
    const presentation = turnPresentation(parts, true, true);
    assert.equal(presentation.answer, answer);
    assert.deepEqual(presentation.process, process);
    assert.equal(presentation.expanded, expanded);
    const html = renderToStaticMarkup(createElement(TurnResponse, {
      parts, t, running: true, summary: "Working for 5s",
      intelligentUI: { scopeId: "tool-progress", allowEOFClose: false },
    }));
    assert.ok(html.includes(`class="work-label work-label-toggle" aria-expanded="${expanded}"`));
    if (expanded) assert.match(html, /Read a\.txt/);
    else assert.doesNotMatch(html, /Read a\.txt|Read b\.txt|Still checking/);
  }
  assert.equal(turnPresentation([first, progress], false, true).expanded, false);
});

test("final_answer collapses the process before turn completion and renders only the final outside it", () => {
  const progress = message("Hidden progress", "commentary", "progress");
  const final = message("**Final answer**", "final_answer", "final");
  const parts = [progress, tool("Read", '{"file_path":"a.txt"}'), final];
  for (const running of [true, false]) {
    const presentation = turnPresentation(parts, running);
    assert.deepEqual(presentation.process, parts.slice(0, 2));
    assert.equal(presentation.answer, final.text);
    assert.equal(presentation.expanded, false);
    const html = renderToStaticMarkup(createElement(TurnResponse, {
      parts, backend: "codex", t, running, summary: "Worked for 5s",
    }));
    assert.match(html, /aria-expanded="false"/);
    assert.match(html, /<strong>Final answer<\/strong>/);
    assert.doesNotMatch(html, /Hidden progress|Read a\.txt/);
    assert.equal((html.match(/Final answer/g) || []).length, 1);
  }
});

test("unphased Claude and legacy replies use trailing text only after the turn ends", () => {
  const progress = message("Checking", undefined, "progress");
  const final = message("Done", undefined, "final");
  const parts = [progress, tool("Read", '{"file_path":"a.txt"}'), final];
  assert.equal(turnPresentation(parts, true).answer, "");
  const complete = turnPresentation(parts, false);
  assert.equal(complete.answer, "Done");
  assert.deepEqual(complete.process, parts.slice(0, 2));
  const noAnswer = turnPresentation(parts.slice(0, 2), false);
  assert.equal(noAnswer.answer, "");
  assert.equal(noAnswer.expanded, false);
  assert.equal(turnPresentation([message("Progress only", "commentary")], false).answer, "");
});

test("answer chunks from the same message join without inventing spaces but separate messages retain boundaries", () => {
  const parts = [
    message("Hello ", "final_answer", "one"),
    message("world", "final_answer", "one"),
    message("Another message", "final_answer", "two"),
  ];
  assert.equal(turnPresentation(parts, false).answer, "Hello world\n\nAnother message");
  assert.equal(turnPresentation([message(" \n", "final_answer")], true).expanded, true);
});

test("tool output after a progress message does not become that message's result", () => {
  const parts = [tool("Read", '{"file_path":"a.txt"}'), message("Still working"), { role: "tool", kind: "tool_result", text: "output" }];
  const activities = activitiesFromParts(parts, "claude", t);
  assert.equal(activities[1].kind, "message");
  assert.equal(activities[1].result, undefined);
  assert.equal(activities[2].result.text, "output");
});

test("apply_patch is a named file activity even when its code mentions shell commands", () => {
  const patch = [
    "*** Begin Patch",
    "*** Add File: pong.html",
    "+<title>RALLY</title>",
    "+const controls = ['up', 'down'];",
    "+// find, cat, rg and websearch are part of this game, not tool calls",
    "*** End Patch",
  ].join("\n");
  const activity = displayActivity(tool("apply_patch", patch), "codex", t);
  assert.equal(activity.kind, "create");
  assert.equal(activity.label, "Created pong.html");
  assert.equal(activity.detail, patch);
  assert.equal(changeStats([activity]), "+3 -0");
});

function renderResult(text) {
  const [activity] = activitiesFromParts([
    tool("apply_patch", "update workspace files"),
    { role: "tool", kind: "tool_result", text },
  ], "codex", t);
  return renderToStaticMarkup(createElement(ActivityDetail, { activity, t }));
}

const filePatch = (name, old = "old", next = "new") =>
  `diff --git a/${name} b/${name}\n--- a/${name}\n+++ b/${name}\n@@ -1 +1 @@\n-${old}\n+${next}\n`;

const titlePatch = [
  "*** Begin Patch",
  "*** Update File: index.html",
  "@@",
  "-  <title>FALL LINE — 俄罗斯方块</title>",
  "+  <title>Spool · FALL LINE — 俄罗斯方块</title>",
  "*** Update File: gomoku.html",
  "@@",
  "-  <title>山海 · 五子棋</title>",
  "+  <title>Spool · 山海 · 五子棋</title>",
  "*** Update File: pong.html",
  "@@",
  "-  <title>RALLY · 乒乓球</title>",
  "+  <title>Spool · RALLY · 乒乓球</title>",
  "*** End Patch",
].join("\n");

const rawMarkup = (text) => renderToStaticMarkup(createElement("pre", null, text));
const renderInput = (text) => renderToStaticMarkup(createElement(ActivityDetail, {
  activity: displayActivity(tool("apply_patch", text), "codex", t), t,
}));

test("unnumbered apply_patch input renders all three title edits with original source available", () => {
  const files = toolResultDiffs(titlePatch);
  assert.deepEqual(files.map(({ name }) => name), ["index.html", "gomoku.html", "pong.html"]);
  assert.deepEqual(files.map(({ type }) => type), ["change", "change", "change"]);
  for (const file of files) {
    assert.equal(file.lineNumbersUnavailable, true);
    assert.equal(file.hunks.length, 1);
    assert.equal(file.hunks[0].hunkSpecs, undefined);
    assert.equal(file.deletionLines.length, 1);
    assert.equal(file.additionLines.length, 1);
    assert.ok(file.additionLines[0].includes("Spool · "));
  }
  const text = `\n${titlePatch}\n\n`;
  const html = renderInput(text);
  assert.equal((html.match(/class="tool-diff"/g) || []).length, 3);
  assert.match(html, /<summary>Raw input<\/summary>/);
  assert.ok(html.includes(rawMarkup(text)));
  assert.equal((renderResult(titlePatch).match(/class="tool-diff"/g) || []).length, 3);
});

test("apply_patch preserves separate context chunks, moves and literal file paths", () => {
  const oldName = 'folder/旧 "game".html';
  const newName = 'folder/new "game".html';
  const patch = [
    "*** Begin Patch",
    `*** Update File: ${oldName}`,
    `*** Move to: ${newName}`,
    "@@ function first()",
    " context",
    "-old",
    "+new",
    "@@ function last()",
    "-last",
    "+last edited",
    "",
    "*** End of File",
    "*** End Patch",
  ].join("\r\n");
  const [file] = toolResultDiffs(patch);
  assert.ok(file);
  assert.equal(file.name, newName);
  assert.equal(file.prevName, oldName);
  assert.equal(file.type, "rename-changed");
  assert.equal(file.hunks.length, 2);
  assert.deepEqual(file.hunks.map(({ hunkContext }) => hunkContext), ["function first()", "function last()"]);
  assert.deepEqual(file.additionLines, ["context\n", "new\n", "last edited\n", "\n"]);
  assert.deepEqual(file.deletionLines, ["context\n", "old\n", "last\n", "\n"]);
  assert.equal(file.hunks[1].noEOFCRAdditions, false);
  assert.equal(file.hunks[1].noEOFCRDeletions, false);
});

test("apply_patch supports additions, deletions, implicit hunks and empty new files", () => {
  const patch = [
    "*** Begin Patch",
    "*** Add File: a/file with spaces.txt",
    "+first",
    "+",
    "+last",
    "*** Add File: empty.txt",
    "*** Delete File: deleted.txt",
    "*** Update File: edited.txt",
    "-before",
    "+after",
    "*** End Patch",
  ].join("\n");
  const files = toolResultDiffs(patch);
  assert.deepEqual(files.map(({ name }) => name), ["a/file with spaces.txt", "empty.txt", "deleted.txt", "edited.txt"]);
  assert.deepEqual(files.map(({ type }) => type), ["new", "new", "deleted", "change"]);
  assert.deepEqual(files[0].additionLines, ["first\n", "\n", "last\n"]);
  assert.deepEqual(files[0].deletionLines, []);
  assert.equal(files[0].lineNumbersUnavailable, false);
  assert.equal(files[1].hunks.length, 0);
  assert.equal(files[2].contentsUnavailable, true);
  assert.deepEqual(files[2].deletionLines, []);
  assert.match(renderInput(patch), /File contents are not included in this patch\./);
});

test("malformed and incomplete apply_patch inputs fall back to the complete raw text", () => {
  for (const text of [
    titlePatch.replace("*** End Patch", ""),
    titlePatch.replace("*** Begin Patch", ""),
    titlePatch.replace("+  <title>Spool", "unmarked <title>Spool"),
    titlePatch.replace("*** Update File: gomoku.html", "*** Unknown File: gomoku.html"),
    "*** Begin Patch\n*** Add File: a.txt\n+first\nnot an addition\n*** End Patch",
    "*** Begin Patch\n*** Delete File: a.txt\n-old\n*** End Patch",
    "*** Begin Patch\n*** Update File: a.txt\n@@\n@@\n-old\n+new\n*** End Patch",
    "*** Begin Patch\n*** Update File: a.txt\n@@\n-old\n+new\n*** End of File\n+extra\n*** End Patch",
    "*** Begin Patch\n*** Update File: a.txt\n@@\n context only\n*** End Patch",
    titlePatch + "\n*** Begin Patch\n*** Add File: unfinished.txt\n+not complete",
  ]) {
    assert.deepEqual(toolResultDiffs(text), []);
    const html = renderInput(text);
    assert.doesNotMatch(html, /class="tool-diff"/);
    assert.ok(html.includes(rawMarkup(text)));
  }
});

test("multi-file tool results render every parsed file instead of crashing PatchDiff", () => {
  const patch = ["a.js", "b.js", "c.js"].map((name) => filePatch(name)).join("");
  const files = toolResultDiffs(patch);
  assert.deepEqual(files.map(({ name }) => name), ["a.js", "b.js", "c.js"]);
  for (const file of files) {
    assert.deepEqual(file.additionLines, ["new\n"]);
    assert.deepEqual(file.deletionLines, ["old\n"]);
  }
  const html = renderResult(patch);
  assert.equal((html.match(/class="tool-diff"/g) || []).length, 3);
  assert.equal((html.match(/class="tool-activity-additions">\+1<\/span> <span class="tool-activity-deletions">−1<\/span>/g) || []).length, 3);
  assert.match(html, /<summary>Raw output<\/summary>/);
  assert.ok(html.includes(`<pre>${patch}</pre>`));
});

test("a single file and unified multi-file patches still render as file diffs", () => {
  for (const git of [true, false]) {
    const patch = ["a.txt", "b.txt"].map((name) => filePatch(name)).join("");
    const input = git ? patch : patch.replace(/^diff --git .*\n/gm, "");
    assert.equal(toolResultDiffs(input).length, 2);
    assert.equal((renderResult(input).match(/class="tool-diff"/g) || []).length, 2);
  }
  assert.equal(toolResultDiffs(filePatch("single.txt")).length, 1);
  assert.equal((renderResult(filePatch("single.txt")).match(/class="tool-diff"/g) || []).length, 1);
});

test("unsupported, partial and malformed patch results retain the complete raw output", () => {
  for (const text of [
    "Success. Updated the following files:\nA pong.html",
    "diff --git a/a.js b/a.js\n--- a/a.js\n+++ b/a.js\n@@ -2,3 +2,3 @@\n-partial\n",
    filePatch("a.js") + "diff --git invalid header\n@@ -1 +1 @@\n-old\n+new\n",
    "--- a/a.js\n+++ b/a.js\n@@ not a hunk @@\n-full source\n+still present\n",
  ]) {
    assert.deepEqual(toolResultDiffs(text), []);
    const html = renderResult(text);
    assert.doesNotMatch(html, /class="tool-diff"/);
    const escaped = text.replaceAll("&", "&amp;").replaceAll("<", "&lt;").replaceAll(">", "&gt;");
    assert.ok(html.includes(`<pre>${escaped}</pre>`));
  }
});

test("diff parsing preserves the final whitespace-only context line and surrounding output", () => {
  const patch = "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1,2 +1,2 @@\n-old\n+new\n \n";
  const text = "Exit code: 0\nOutput:\n" + patch;
  const [file] = toolResultDiffs(text);
  assert.ok(file);
  assert.deepEqual(file.additionLines, ["new\n", "\n"]);
  assert.deepEqual(file.deletionLines, ["old\n", "\n"]);
  const html = renderResult(text);
  assert.match(html, /class="tool-diff"/);
  assert.ok(html.includes(`<pre>${text}</pre>`));
});

test("a renderer failure falls back to complete output instead of removing the conversation", () => {
  const raw = filePatch("fallback.txt");
  const boundary = new ToolDiffBoundary({ raw, children: createElement("div", null, "rendered diff") });
  assert.equal(boundary.state.failed, false);
  boundary.state = ToolDiffBoundary.getDerivedStateFromError(new Error("renderer failure"));
  const html = renderToStaticMarkup(boundary.render());
  assert.equal(html, `<pre>${raw}</pre>`);
});

test("patch headers determine edit/delete classification and paths with spaces", () => {
  for (const [name, action, kind, label] of [
    ["functions.apply_patch", "Update", "write", "Edited folder/my game.html"],
    ["apply_patch", "Delete", "delete", "Deleted folder/my game.html"],
  ]) {
    const activity = displayActivity(
      tool(name, `*** Begin Patch\n*** ${action} File: folder/my game.html\n-cat\n+find\n*** End Patch`),
      "codex",
      t,
    );
    assert.equal(activity.kind, kind);
    assert.equal(activity.label, label);
  }
  const mixed = displayActivity(
    tool("apply_patch", "*** Begin Patch\n*** Add File: a.html\n+new\n*** Update File: b.html\n-old\n+new\n*** End Patch"),
    "codex",
    t,
  );
  assert.equal(mixed.kind, "write");
  assert.equal(mixed.label, "Edited files");
});

test("edit and write tools are not classified from words in source code", () => {
  for (const [name, kind] of [["Edit", "write"], ["Write", "create"]]) {
    const activity = displayActivity(
      tool(name, JSON.stringify({ file_path: "pong.html", content: "controls.find cat websearch" })),
      "claude",
      t,
    );
    assert.equal(activity.kind, kind);
    assert.match(activity.label, /pong\.html$/);
  }
  const shell = displayActivity(tool("exec_command", '{"cmd":"ls -la"}'), "codex", t);
  assert.equal(shell.kind, "list");
});

test("converted patch input and result remain in expandable tool details in full", () => {
  const patch = "*** Begin Patch\n*** Add File: pong.html\n" + "+<p>complete game line</p>\n".repeat(25_000) + "*** End Patch";
  const [file] = toolResultDiffs(patch);
  assert.equal(file.additionLines.length, 25_000);
  assert.equal(file.hunks[0].additionLines, 25_000);
  assert.equal(file.additionLines.at(-1), "<p>complete game line</p>\n");
  const output = "Success. Updated the following files:\nA pong.html";
  const parts = [tool("apply_patch", patch), { role: "tool", kind: "tool_result", text: output }];
  const activities = activitiesFromParts(parts, "codex", t);
  assert.equal(activities.length, 1);
  assert.equal(activities[0].label, "Created pong.html");
  assert.equal(activities[0].use.text, patch);
  assert.equal(activities[0].result.text, output);
  assert.equal(changeStats(activities), "+25000 -0");
  const html = renderToStaticMarkup(createElement(ActivityDetail, { activity: activities[0], t }));
  assert.match(html, /\*\*\* Add File: pong\.html/);
  assert.match(html, /\*\*\* End Patch/);
  assert.match(html, /Success\. Updated the following files:/);
  assert.match(html, /Command · apply_patch/);
  assert.match(html, /<summary>Raw input<\/summary>/);
  assert.equal((html.match(/class="tool-diff"/g) || []).length, 1);
  assert.equal((html.match(/complete game line/g) || []).length, 25_000);
  const list = renderToStaticMarkup(
    createElement(ToolActivityList, { parts, backend: "codex", t, live: true, summary: "Worked for 1m 52s" }),
  );
  assert.match(list, /Created pong\.html/);
  assert.match(list, /title="apply_patch"/);
  assert.match(list, /class="tool-activity-additions">\+25000<\/span> <span class="tool-activity-deletions">−0<\/span>/);
});

test("parallel live subagents stay visible after the main final reply and keep separate progress", () => {
  const parts = [
    { ...tool("Inspect database", "Inspect database\nChecking migrations"), id: "task-one", tool: { kind: "task", version: "1", bytes: 40, status: "running", task: { id: "one", summary: "Checking migrations", last_tool: "Read", background: true, agent_type: "Explore" } } },
    { ...tool("Inspect parser", "Inspect parser\nChecking syntax"), id: "task-two", tool: { kind: "task", version: "1", bytes: 40, status: "failed", task: { id: "two", parent_id: "one", summary: "Checking syntax" } } },
    message("Main report", "final_answer", "report"),
  ];
  const before = JSON.stringify(parts);
  const html = renderToStaticMarkup(createElement(TurnResponse, { parts, backend: "claude", t, running: true, summary: "Working" }));
  assert.match(html, /Inspect database/);
  assert.match(html, /Checking migrations/);
  assert.match(html, /Inspect parser/);
  assert.match(html, /Checking syntax/);
  assert.match(html, /Background/);
  assert.match(html, /Running/);
  assert.match(html, /Failed/);
  assert.equal((html.match(/Main report/g) || []).length, 1);
  assert.equal((html.match(/class="tool-task-title"/g) || []).length, 2);
  assert.equal((html.match(/lucide-bot\b/g) || []).length, 2);
  assert.equal(JSON.stringify(parts), before);
  const completed = renderToStaticMarkup(createElement(TurnResponse, { parts, backend: "claude", t, running: false, summary: "Completed" }));
  assert.doesNotMatch(completed, /Inspect database|Checking migrations|Inspect parser/);
  assert.match(completed, /Main report/);
});

test("a live subagent row tells what the child is doing and its detail lists its recent steps", () => {
  const steps = [
    { kind: "message", text: "Reading the grammar" },
    { kind: "read", name: "Read", path: "…/parser/grammar.go", status: "completed" },
    { kind: "search", name: "Grep", query: "TODO", path: "src", status: "failed" },
    { kind: "shell", name: "Bash", text: "go test ./...", status: "running" },
  ];
  const part = (status, extra = {}) => ({
    ...tool("Inspect parser", "Inspect parser\nCheck the grammar"), id: "task",
    tool: { kind: "task", version: "1", bytes: 40, status, ...extra,
      task: { id: "one", agent_type: "Explore", prompt: "Check the grammar", summary: "Tests are **running**", tool_uses: 3, tokens: 12345, started_at: Date.now() - 65_000, steps } },
  });
  const render = (value) => [
    renderToStaticMarkup(createElement(ToolActivityList, { parts: [value], backend: "claude", t, live: true })),
    renderToStaticMarkup(createElement(ActivityDetail, { activity: displayActivity(value, "claude", t), t })),
  ];
  const [row, detail] = render(part("running"));
  // The row names the call in progress and counts from when the child started.
  assert.match(row, /class="tool-task-progress tool-task-meta">Explore · Ran command · go test \.\/\.\.\. · 3 tool uses · 1m \ds</);
  assert.match(detail, /Prompt<\/span><pre>Check the grammar<\/pre>/);
  assert.deepEqual(
    [...detail.matchAll(/class="tool-task-step-label">([^<]*)</g)].map((match) => match[1]),
    ["Reading the grammar", "Read …/parser/grammar.go", "Searched for TODO in src", "Ran command · go test ./..."],
  );
  assert.match(detail, /Searched for TODO in src<\/span><span class="tool-activity-outcome">Failed</);
  assert.match(detail, /go test \.\/\.\.\.<\/span><span class="tool-activity-outcome">Running</);
  assert.doesNotMatch(detail, /grammar\.go<\/span><span class="tool-activity-outcome"/);
  assert.match(detail, /Latest update<\/span>[\s\S]*<strong>running<\/strong>/);
  assert.match(detail, /class="tool-detail-block tool-task-facts">Explore · 3 tool uses · 12\.3k tokens · 1m \ds</);

  // A finished child took what was reported, and is no longer doing anything.
  const [doneRow, doneDetail] = render(part("completed", { duration_ms: 125_000 }));
  assert.match(doneRow, /class="tool-task-progress tool-task-meta">Explore · 3 tool uses · 2m 5s</);
  assert.match(doneDetail, /Result<\/span>/);
  assert.doesNotMatch(doneDetail, /Latest update/);
  assert.match(doneDetail, /12\.3k tokens · 2m 5s</);
});

test("late task updates do not hide an unphased main answer on completion", () => {
  const parts = [message("Main report", undefined, "report"), { ...tool("Inspect parser", "Done"), tool: { kind: "task", status: "completed", version: "1", bytes: 4 } }];
  assert.equal(turnPresentation(parts, false).answer, "Main report");
});


test("ACP work state distinguishes waiting, idle and unobserved children without stale live activity", () => {
  const cases = [
    ["idle", "unknown", "Idle", false],
    ["requires_action", "running", "Waiting for action", false],
    ["unknown", "running", "Status unavailable", false],
    ["unset", "running", "Status unavailable", false],
    ["future_state", "running", "Status unavailable", false],
    ["running", "unknown", "Status unavailable", false],
    ["running", "running", "Running", true],
    [undefined, "running", "Running", true],
    ["", "running", "Running", true],
  ];
  for (const [workState, status, label, running] of cases) {
    const part = {
      ...tool("Inspect parser", "Latest report"), id: "child",
      tool: { kind: "task", version: "1", bytes: 20, status,
        task: { id: "child", parent_id: "parent", ...(workState === undefined ? {} : { work_state: workState }),
          prompt: "Check syntax", summary: "Latest report", agent_type: "Explore", tool_uses: 3,
          started_at: Date.now() - 65_000, last_tool: "Bash", steps: [
            { kind: "search", name: "Grep", query: "TODO", status: "failed" },
            { kind: "shell", name: "Bash", text: "go test ./...", status: "running" },
          ] },
      },
    };
    const original = JSON.stringify(part);
    const row = renderToStaticMarkup(createElement(ToolActivityList, { parts: [part], t, live: true }));
    const detail = renderToStaticMarkup(createElement(ActivityDetail, { activity: displayActivity(part, undefined, t), t }));
    assert.ok(row.includes('class="tool-activity-outcome">' + label + '</span>'), String(workState));
    assert.match(row, /Latest report/);
    assert.match(row, /3 tool uses/);
    assert.match(detail, /Ran command · go test \.\/\.\.\./);
    assert.match(detail, /Searched for TODO<\/span><span class="tool-activity-outcome">Failed/);
    assert.match(detail, /Latest update/);
    assert.doesNotMatch(row + detail, /tool-activity-outcome">Completed|tool-detail-label">Result/);
    if (running) {
      assert.match(row, /tool-task-running/);
      assert.match(row, /Explore · Ran command · go test \.\/\.\.\. · 3 tool uses · 1m \ds/);
      assert.match(detail, /tool-task-step-running/);
    } else {
      assert.doesNotMatch(row, /tool-task-running|Ran command|Bash|1m \ds/);
      assert.doesNotMatch(detail, /tool-task-step-running|tool-activity-outcome">Running|1m \ds/);
    }
    assert.equal(JSON.stringify(part), original);
  }
});

test("known ACP work results win over session state without retaining live step indicators", () => {
  for (const workState of ["idle", "requires_action", "unknown", "unset", "future_state"]) {
    for (const [status, label] of [["completed", "Completed"], ["stopped", "Stopped"], ["failed", "Failed"], ["declined", "Declined"]]) {
      const part = { ...tool("Inspect parser", "Work report"), tool: { kind: "task", version: "1", bytes: 10, status, duration_ms: 8000,
        task: { id: "child", work_state: workState, summary: "Work report", started_at: Date.now() - 65_000,
          steps: [{ kind: "shell", name: "Bash", text: "go test ./...", status: "running" }] } } };
      const row = renderToStaticMarkup(createElement(ToolActivityList, { parts: [part], t, live: true }));
      const detail = renderToStaticMarkup(createElement(ActivityDetail, { activity: displayActivity(part, undefined, t), t }));
      assert.ok(row.includes('class="tool-activity-outcome">' + label + '</span>'), workState + '/' + status);
      assert.match(row, /8s/);
      assert.doesNotMatch(row + detail, /tool-task-running|tool-task-step-running|tool-activity-outcome">Running|Waiting for action|Status unavailable|tool-activity-outcome">Idle/);
      assert.ok(detail.includes(status === "completed" || status === "failed" ? '>Result</span>' : '>Latest update</span>'));
    }
  }
});
