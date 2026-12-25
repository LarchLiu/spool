import { test } from "node:test";
import assert from "node:assert/strict";
import { changedDocuments, evidenceMarkdown, graphChanges, orderedDocuments, references, relatedDocuments, resolveDocument, sourceRef } from "../src/wiki/model.ts";
import { defaultWikiWidths, fitWikiWidths, parseWikiWidths } from "../src/wiki/layout.ts";

test("Wiki links resolve within the published document collection", () => {
  assert.deepEqual(resolveDocument("domains/access.md", "../flows/login.md#状态"), { path: "flows/login.md", hash: "状态" });
  assert.deepEqual(resolveDocument("index.md", "#overview"), { path: "index.md", hash: "overview" });
  for (const link of ["../outside.md", "%2e%2e/secret.md", "/private/file.md", "https://evil.test/file.md", "javascript:alert(1)", "domains\\secret.md"]) assert.equal(resolveDocument("index.md", link), null);
});
test("Evidence uses explicit local source actions and keeps fenced examples verbatim", () => {
  assert.deepEqual(sourceRef("internal/wiki/reader.go:42-48"), { path: "internal/wiki/reader.go", line: 42 });
  for (const path of ["../secrets:1", "/etc/passwd:1", "file\\secret:1", "foo?token=secret:1"]) assert.equal(sourceRef(path), null);
  const source = "[ref: src/main.go:2]\n```md\n[ref: src/sample.go:3]\n```";
  const output = evidenceMarkdown(source);
  assert.ok(output.includes("[src/main.go:2](#wiki-source=src%2Fmain.go%3A2)"));
  assert.ok(output.includes("```md\n[ref: src/sample.go:3]\n```"));
});
test("Evidence preserves existing links, images, definitions and nested code byte for byte", () => {
  const examples = [
    "[[ref: src/linked.go:1]](guide.md)",
    "![ref: src/image.go:2](image.png)",
    "[[ref: src/reference.go:3]][guide]\n\n[guide]: guide.md \"[ref: src/title.go:4]\"",
    "`[ref: src/inline.go:5]`",
    "> ```intelligent-ui\n> <Text>[ref: src/quoted.go:6]</Text>\n> ```",
    "- example\n\n  ```intelligent-ui\n  <Text>[ref: src/list.go:7]</Text>\n  ```",
    "````md\n```intelligent-ui\n<Text>[ref: src/nested.go:8]</Text>\n```\n````",
  ];
  for (const example of examples) assert.equal(evidenceMarkdown(example), example);
  const raw = examples.join("\n\n") + "\n\n[ref: src/body.go:9]";
  assert.equal(evidenceMarkdown(raw), examples.join("\n\n") + "\n\n[src/body.go:9](#wiki-source=src%2Fbody.go%3A9)");
});

test("Graph evidence only includes explicit document paths or a matching business domain", () => {
  const graph = { features: [
    { domain_id: "access", code_refs: ["src/domain.go:10"] },
    { doc: "overview.md", code_refs: ["src/overview.go:20"] },
    { flow_doc: "flows/login.md", code_refs: ["src/login.go:30"] },
    { code_refs: ["src/unrelated.go:40"] },
  ] };
  const refs = (path, content = "") => references({ path, content, title: path }, graph);
  assert.deepEqual(refs("index.md", "[ref: src/index.go:50]"), [{ path: "src/index.go", line: 50 }]);
  assert.deepEqual(refs("overview.md"), [{ path: "src/overview.go", line: 20 }]);
  assert.deepEqual(refs("flows/login.md"), [{ path: "src/login.go", line: 30 }]);
  assert.deepEqual(refs("domains/access.md"), [{ path: "src/domain.go", line: 10 }]);
});
test("Relations expose link direction and graph domain evidence", () => {
  const a = { path: "domains/access.md", content: "[Login](../flows/login.md)", title: "Access" };
  const b = { path: "flows/login.md", content: "", title: "Login" };
  const c = { path: "flows/revoke.md", content: "", title: "Revoke" };
  const bundle = { documents: [a, b, c], graph: { features: [{ id: "revoke", domain_id: "access", flow_doc: c.path }] } };
  assert.deepEqual(relatedDocuments(a, bundle).map(r => [r.document.path, r.reason]), [[b.path, "Document link"], [c.path, "Shared business domain"]]);
  assert.deepEqual(relatedDocuments(b, bundle).map(r => r.reason), ["Linked from"]);
});
test("Version comparison includes added, changed and removed docs and stable graph IDs", () => {
  const before = { documents: [{ path: "index.md", content: "old" }, { path: "removed.md", content: "gone" }], graph: { domains: [{ id: "same", name: "Old" }], features: [{ id: "same", name: "Untouched", a: 1, b: 2 }] } };
  const after = { documents: [{ path: "index.md", content: "new" }, { path: "added.md", content: "hello" }], graph: { features: [{ b: 2, a: 1, name: "Untouched", id: "same" }], domains: [{ id: "same", name: "New" }] } };
  assert.deepEqual(changedDocuments(before, after).map(d => [d.path, d.kind]), [["added.md", "Added"], ["index.md", "Modified"], ["removed.md", "Removed"]]);
  assert.deepEqual(graphChanges(before, after), [{ id: "domains/same", name: "New", kind: "Modified" }]);
});

test("Overview starts with the Wiki index and project overview", () => {
  const docs = ["business-architecture.md", "overview.md", "history.md", "domains/access.md", "index.md"].map(path => ({ path }));
  assert.deepEqual(orderedDocuments(docs).map(d => d.path), ["index.md", "overview.md", "business-architecture.md", "history.md", "domains/access.md"]);
  assert.equal(docs[0].path, "business-architecture.md");
});

test("Wiki widths keep article space without replacing saved sizes", () => {
  assert.deepEqual(parseWikiWidths(null), defaultWikiWidths);
  assert.deepEqual(parseWikiWidths("invalid"), defaultWikiWidths);
  assert.deepEqual(parseWikiWidths('{"left":10,"right":900}'), { left: 220, right: 480 });
  assert.deepEqual(parseWikiWidths('{"left":"300","right":null}'), defaultWikiWidths);
  const saved = { left: 480, right: 480 };
  for (const viewport of [721, 900, 1150, 1151, 1200, 1440]) {
    const fitted = fitWikiWidths(saved, viewport);
    const center = viewport - fitted.left - (viewport > 1150 ? fitted.right : 0);
    assert.ok(center >= 440, `${viewport}px window keeps the article readable`);
    assert.ok(fitted.left >= 220);
    assert.ok(fitted.right >= 220);
  }
  assert.deepEqual(fitWikiWidths(saved, 1440), saved);
  assert.deepEqual(saved, { left: 480, right: 480 });
});

test("Project plugin URLs and tab targets keep each server mount and account binding", async () => {
  const { projectPluginURL, projectPluginWindowName } = await import("../src/project-plugins.tsx");
  const { wikiPlugin } = await import("../src/wiki/manifest.ts");
  const previous = globalThis.location;
  try {
    const mount = "/web/" + "a".repeat(52) + "/";
    globalThis.location = { origin: "https://relay.test", pathname: mount };
    const address = new URL(projectPluginURL(wikiPlugin, "project-123", "account-123", "Build server"), "https://relay.test");
    assert.equal(address.pathname, mount + "wiki.html");
    assert.equal(address.searchParams.get("project"), "project-123");
    assert.equal(address.searchParams.get("account"), "account-123");
    assert.equal(address.searchParams.get("server"), "Build server");
    const target = projectPluginWindowName(wikiPlugin, "project-123", "account-123");
    assert.equal(projectPluginWindowName(wikiPlugin, "project-123", "account-123"), target);
    assert.notEqual(projectPluginWindowName(wikiPlugin, "project-123", "account-456"), target);
    assert.notEqual(projectPluginWindowName(wikiPlugin, "project-456", "account-123"), target);
    globalThis.location = { origin: "https://relay.test", pathname: "/web/" + "b".repeat(52) + "/" };
    assert.notEqual(projectPluginWindowName(wikiPlugin, "project-123", "account-123"), target);
    globalThis.location = { origin: "https://other.test", pathname: mount };
    assert.notEqual(projectPluginWindowName(wikiPlugin, "project-123", "account-123"), target);
  } finally { globalThis.location = previous; }
});
