import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { LOCAL_VISUAL_TESTS, resolveWebTests } from "./web-test.mjs";

const webDir = fileURLToPath(new URL("../web", import.meta.url));

test("LOCAL_VISUAL_TESTS entries are unique and exist under web/test", () => {
  assert.equal(new Set(LOCAL_VISUAL_TESTS).size, LOCAL_VISUAL_TESTS.length);
  for (const rel of LOCAL_VISUAL_TESTS) {
    assert.match(rel, /^\.\/test\/.+\.test\.mjs$/);
    assert.equal(existsSync(join(webDir, rel)), true, `missing ${rel}`);
  }
});

test("ci and visual modes partition web/test without overlap or omission", () => {
  const all = readdirSync(join(webDir, "test"), { withFileTypes: true })
    .filter((entry) => entry.isFile() && entry.name.endsWith(".test.mjs"))
    .map((entry) => `./test/${entry.name}`)
    .sort();
  const ci = resolveWebTests("ci", ["./test"], { webDir });
  const visual = resolveWebTests("visual", [], { webDir });

  assert.equal(ci.skippedVisual, LOCAL_VISUAL_TESTS.length);
  assert.deepEqual(visual.files, [...LOCAL_VISUAL_TESTS]);
  assert.equal(visual.skippedVisual, 0);

  const combined = [...ci.files, ...visual.files];
  assert.equal(new Set(combined).size, combined.length, "ci and visual must not overlap");
  assert.deepEqual(combined.sort(), all, "every web/test/*.test.mjs must be in ci or visual");
});

test("explicit WEB_TESTS selections bypass default visual filtering", () => {
  const explicit = resolveWebTests("ci", ["test/chrome-presentation.browser.test.mjs", "./test/preferences.test.mjs"], { webDir });
  assert.equal(explicit.skippedVisual, 0);
  assert.deepEqual(explicit.files, [
    "test/chrome-presentation.browser.test.mjs",
    "./test/preferences.test.mjs",
  ]);
});

test("resolveWebTests rejects unknown modes", () => {
  assert.throws(() => resolveWebTests("unknown", [], { webDir }), /Unknown web test mode/);
});

function runnerFixture(t) {
  const root = mkdtempSync(join(tmpdir(), "spool-web-runner-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  mkdirSync(join(root, "test"));
  writeFileSync(join(root, "test/filter.test.mjs"), `
import assert from "node:assert/strict";
import test from "node:test";
test("selected pass", () => console.log("selected test ran"));
test("unselected failure", () => assert.fail("unselected test ran"));
`);
  return (args) => spawnSync(process.execPath, [
    fileURLToPath(new URL("./web-test.mjs", import.meta.url)), "ci", ...args,
  ], { cwd: root, env: { ...process.env, WEB_TEST_JOBS: "2" }, encoding: "utf8", timeout: 10000 });
}

test("Web runner forwards explicit Bun patterns and test-name filters", (t) => {
  const run = runnerFixture(t);
  for (const target of ["./test/filter.test.mjs", "filter"]) {
    const result = run([target, "--test-name-pattern", "^selected pass$"]);
    assert.equal(result.error, undefined);
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.match(result.stdout + result.stderr, /selected test ran/);
  }
});

test("Web runner returns a failing test's exit status", (t) => {
  const result = runnerFixture(t)(["./test/filter.test.mjs"]);
  assert.equal(result.error, undefined);
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(result.stdout + result.stderr, /unselected test ran/);
});
