import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { cpSync, existsSync, mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";

const helper = fileURLToPath(new URL("./ci-go-test.mjs", import.meta.url));
const posix = { skip: process.platform === "win32" };
const groups = ["workspace", "remaining"];
const cacheInputs = [
  { group: "workspace", "cache-input": "internal/workspace/main_test.go" },
  { group: "remaining", "cache-input": "internal/agent/main_test.go" },
];
const packages = [
  "spool/cmd/server", "spool/internal/workspace", "spool/internal/workspace/future",
  "spool/internal/workspace/future/child", "spool/internal/workspace-extra",
  "spool/internal/workspaces", "spool/internal/agent", "spool/internal/codemode",
  "spool/internal/testutil/agentfixture", "spool/internal/future",
  "spool/sdk/acp", "spool/sdk/acp/future",
];
const expected = {
  workspace: packages.slice(1, 4),
  remaining: [packages[0], ...packages.slice(4)],
};
const workflows = ["build", "release"].map((name) => ({
  name,
  ...Bun.YAML.parse(readFileSync(new URL(`../.github/workflows/${name}.yml`, import.meta.url), "utf8")),
}));

function fixture(t, { withHelper = true } = {}) {
  const root = mkdtempSync(join(tmpdir(), "spool-ci-go-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const bin = join(root, "bin");
  const tools = join(root, "tools");
  const log = join(root, "go.jsonl");
  mkdirSync(bin);
  mkdirSync(tools);
  for (const name of ["go-test.mjs", "status.mjs", "run.sh", "run.mjs", "test-scratch.mjs", ...(withHelper ? ["ci-go-test.mjs"] : [])]) {
    cpSync(fileURLToPath(new URL(name, import.meta.url)), join(tools, name));
  }
  writeFileSync(join(bin, "go"), `#!${process.execPath}
import { appendFileSync } from "node:fs";
const args = process.argv.slice(2);
appendFileSync(process.env.GO_LOG, JSON.stringify({ args, env: Object.fromEntries(
  ["CHROME_BIN", "SPOOL_WEB_PANEL_BROWSER", "SPOOL_RUN_ROOT", "GOCACHE", "GOMODCACHE"].map(key => [key, process.env[key] ?? null])
) }) + "\\n");
if (args[0] === "list") {
  console.log(JSON.parse(process.env.GO_LIST_PACKAGES).join("\\n"));
  process.exit(Number(process.env.GO_LIST_STATUS));
}
if (process.env.GO_CHILD_SIGNAL) process.kill(process.pid, process.env.GO_CHILD_SIGNAL);
if (args[0] === "test") console.log(JSON.stringify({ Action: Number(process.env.GO_CHILD_STATUS) ? "fail" : "pass", Package: "fixture", Elapsed: 0.3 }));
process.exit(Number(process.env.GO_CHILD_STATUS));
`, { mode: 0o755 });

  const run = (command, args, extraEnv = {}) => {
    writeFileSync(log, "");
    const result = spawnSync(command, args, {
      cwd: root,
      env: {
        ...process.env, PATH: bin + ":" + process.env.PATH, NO_COLOR: "1", FORCE_COLOR: undefined,
        GO_LOG: log, GO_LIST_PACKAGES: JSON.stringify(packages), GO_LIST_STATUS: "0", GO_CHILD_STATUS: "0",
        GO_CHILD_SIGNAL: "", ...extraEnv,
      },
      encoding: "utf8", timeout: 10000,
    });
    assert.equal(result.error, undefined);
    const records = readFileSync(log, "utf8").trim().split("\n").filter(Boolean).map((line) => JSON.parse(line));
    return { ...result, records, commands: records.map((record) => record.args) };
  };
  return {
    root,
    cli: (args, env) => run(process.execPath, [helper, ...args], env),
    step: (step, group, env) => run("bash", ["-e", "-o", "pipefail", "-c", step.run], {
      CHROME_BIN: "", SPOOL_WEB_PANEL_BROWSER: "0", GO_TEST_GROUP: group, ...env,
    }),
  };
}

function success(result) {
  assert.equal(result.status, 0, result.stderr);
}

function wrapped(result) {
  for (const { env } of result.records) {
    assert.equal(env.CHROME_BIN, "");
    assert.equal(env.SPOOL_WEB_PANEL_BROWSER, "0");
    assert.ok(env.SPOOL_RUN_ROOT);
    assert.notEqual(env.SPOOL_RUN_ROOT, process.env.SPOOL_RUN_ROOT);
    assert.equal(existsSync(env.SPOOL_RUN_ROOT), false, "the step's owned run must be cleaned");
    assert.equal(env.GOCACHE, process.env.GOCACHE ?? null);
    assert.equal(env.GOMODCACHE, process.env.GOMODCACHE ?? null);
  }
}

const stepsFor = (workflow) => {
  const step = workflow.jobs["go-check"].steps.find((step) => step.id === "go-test");
  assert.ok(step, `${workflow.name}: missing go-test step`);
  return [step];
};

// 假 CLI 直接调用真实选择逻辑，不在夹具 dispatcher 中重复实现分组。
test("CI groups partition every listed package, including new workspace children and SDK packages", posix, (t) => {
  const f = fixture(t);
  for (const mode of ["test", "vet"]) {
    const selected = [];
    for (const group of groups) {
      const result = f.cli([mode, group]);
      success(result);
      assert.deepEqual(result.commands[0], ["list", "./...", "spool/sdk/acp/..."]);
      const prefix = mode === "test" ? ["test", "-json"] : ["vet"];
      assert.deepEqual(result.commands[1], [...prefix, ...expected[group]]);
      selected.push(...result.commands[1].slice(prefix.length));
      if (mode === "test") assert.match(result.stdout, /\[go-test\].*exit 0/);
    }
    assert.equal(new Set(selected).size, selected.length, "groups must not overlap");
    assert.deepEqual([...selected].sort(), [...packages].sort(), "no listed package may be omitted");
  }
});

test("CI forwards argv without shell evaluation and puts packages before test-binary args", posix, (t) => {
  const f = fixture(t);
  for (const boundary of ["-args", "--args"]) {
    const flags = ["-race", "-run", "^TestResult/(with space|other)$", "-count=1"];
    const binaryArgs = [boundary, "-custom", "value with spaces", "literal;$(not-a-command)"];
    const result = f.cli(["test", "remaining", ...flags, ...binaryArgs]);
    success(result);
    assert.deepEqual(result.commands[1], ["test", "-json", ...expected.remaining, ...flags, ...binaryArgs]);
  }
  const flagValue = f.cli(["test", "workspace", "-run", "-args", "-args", "-custom"]);
  success(flagValue);
  assert.deepEqual(flagValue.commands[1], ["test", "-json", ...expected.workspace, "-run", "-args", "-args", "-custom"]);
  const flags = ["-tags", "first second", "-printf.funcs=custom"];
  const result = f.cli(["vet", "workspace", ...flags]);
  success(result);
  assert.deepEqual(result.commands[1], ["vet", ...flags, ...expected.workspace]);
});

test("CI rejects unknown modes and groups before running Go", posix, (t) => {
  const f = fixture(t);
  for (const args of [["test", "unknown"], ["vet", "unknown"], ["test"], ["unknown", "workspace"], []]) {
    const result = f.cli(args);
    assert.equal(result.status, 2, result.stderr);
    assert.ok(result.stderr.trim());
    assert.deepEqual(result.commands, []);
  }
});

test("CI fails on an empty selection, failed go list or a missing Go executable", posix, (t) => {
  const f = fixture(t);
  for (const mode of ["test", "vet"]) {
    for (const group of groups) {
      for (const all of [[], expected[group === "workspace" ? "remaining" : "workspace"]]) {
        const result = f.cli([mode, group], { GO_LIST_PACKAGES: JSON.stringify(all) });
        assert.equal(result.status, 1, result.stderr);
        assert.equal(result.commands.length, 1);
      }
      const result = f.cli([mode, group], { GO_LIST_STATUS: "19" });
      assert.equal(result.status, 19, result.stderr);
      assert.deepEqual(result.commands, [["list", "./...", "spool/sdk/acp/..."]]);
    }
  }
  const result = f.cli(["test", "workspace"], { PATH: f.root });
  assert.equal(result.status, 1, result.stderr);
  assert.ok(result.stderr.trim());
  assert.deepEqual(result.commands, []);
});

test("CI preserves test and vet child failures and signal exit codes", posix, (t) => {
  const f = fixture(t);
  for (const mode of ["test", "vet"]) {
    for (const group of groups) {
      for (const [env, status] of [[{ GO_CHILD_STATUS: "23" }, 23], [{ GO_CHILD_SIGNAL: "SIGTERM" }, 143]]) {
        const result = f.cli([mode, group], env);
        assert.equal(result.status, status, result.stderr);
        assert.equal(result.commands.length, 2);
      }
    }
  }
});

for (const workflow of workflows) {
  test(`${workflow.name} installs Web dependencies before tooling and frontend build`, () => {
    const steps = workflow.jobs.prepare.steps;
    const installs = steps.map((step, index) => ({ step, index }))
      .filter(({ step }) => step.run === "bun run --bun --cwd web bun install --frozen-lockfile");
    assert.equal(installs.length, 1);
    const install = installs[0].index;
    const setup = steps.findIndex((step) => step.uses?.startsWith("oven-sh/setup-bun@"));
    const tools = steps.findIndex((step) => step.run === "make test-tools");
    const frontend = steps.findIndex((step) => step.name === "Build frontend");
    assert.ok(setup >= 0 && setup < install);
    assert.ok(install < tools && tools < frontend);
    const webTest = workflow.jobs["web-test"];
    assert.equal(webTest.needs, "prepare");
    assert.ok(webTest.steps.some((step) => step.run === "make test-web"));
  });

  test(`${workflow.name} YAML runs checks and builds concurrently after prepare and gates publication on all jobs`, () => {
    const { jobs } = workflow;
    const check = jobs["go-check"];
    assert.equal(check.needs, "prepare");
    assert.equal(check["runs-on"], "ubuntu-24.04");
    assert.equal(check.strategy["fail-fast"], true);
    assert.deepEqual(check.strategy.matrix, { include: cacheInputs });
    assert.deepEqual(check.env, { CHROME_BIN: "", SPOOL_WEB_PANEL_BROWSER: "0", GO_TEST_GROUP: "${{ matrix.group }}" });
    const checkout = check.steps.find((step) => step.uses?.startsWith("actions/checkout@"));
    assert.equal(checkout.with.ref, "${{ needs.prepare.outputs.commit }}");
    assert.equal(checkout.with["persist-credentials"], false);
    assert.ok(check.steps.some((step) => step.uses?.startsWith("oven-sh/setup-bun@") && step.with["bun-version-file"] === ".bun-version"));
    const download = check.steps.find((step) => step.uses?.startsWith("actions/download-artifact@"));
    assert.equal(download.with.name, `${workflow.name.toLowerCase()}-resources`);
    const upload = jobs.prepare.steps.find((step) => step.uses?.startsWith("actions/upload-artifact@") && step.with.name === download.with.name);
    assert.deepEqual(upload.with.path.trim().split(/\s+/), ["frontend/", "assets/icon.png", "tray.png"]);
    assert.equal(upload.with["if-no-files-found"], "error");
    assert.equal(jobs["browser-test"].needs, "prepare");
    assert.equal(jobs["browser-test"].steps.find((step) => step.id === "browser").env.CHROME_BIN, "/usr/bin/google-chrome");
    assert.equal(jobs["go-vet"].needs, "prepare");
    assert.ok(jobs["go-vet"].steps.some((step) => step.run?.includes("go vet ./... spool/sdk/acp/...")));
    for (const step of stepsFor(workflow)) {
      assert.equal(step.shell, "bash");
      assert.equal(step.if, undefined);
      assert.equal(step["continue-on-error"], undefined);
    }
    assert.equal(jobs.build.needs, "prepare");
    assert.deepEqual(jobs.smoke.needs, ["prepare", "build"]);
    const gated = ["prepare", "web-test", "browser-test", "go-check", "go-vet", "build", "smoke"];
    if (workflow.name === "Release") {
      assert.equal(jobs.android.needs, "prepare");
      assert.equal(jobs.relay.needs, "prepare");
      const relayTest = jobs.relay.steps.find((step) => step.name === "Test Relay and deployment configuration");
      assert.equal(relayTest.if, "matrix.image == 'relay' && matrix.arch == 'amd64'");
      assert.deepEqual(jobs.publish.needs, ["prepare", "web-test", "browser-test", "go-check", "go-vet", "build", "android", "smoke", "relay"]);
      gated.push("android", "relay", "publish");
    }
    for (const job of gated) {
      assert.equal(jobs[job].if, undefined, `${job} must keep the default success gate`);
      assert.equal(jobs[job]["continue-on-error"], undefined);
    }
  });

  test(`${workflow.name} Go check cache keys are separate and missing optional inputs remain compatible`, posix, (t) => {
    const f = fixture(t, { withHelper: false });
    const shared = ["go.sum", "sdk/acp/go.mod", "sdk/acp/go.sum"];
    const setups = Object.entries(workflow.jobs).flatMap(([job, config]) => (config.steps ?? [])
      .filter((step) => step.uses?.startsWith("actions/setup-go@") && step.with["go-version-file"] === "go.mod")
      .map((step) => ({ job, step })));
    assert.equal(setups.length, 6);
    let checkPatterns;
    for (const { job, step } of setups) {
      const patterns = step.with["cache-dependency-path"].trim().split("\n").map((line) => line.trim());
      if (job === "go-check") {
        assert.deepEqual(patterns, [...shared, "tools/ci-go-test.mjs", "${{ matrix.cache-input }}"]);
        checkPatterns = patterns;
      } else {
        assert.deepEqual(patterns, shared, `${job} must retain its original cache inputs`);
      }
    }
    const expanded = workflow.jobs["go-check"].strategy.matrix.include.map((entry) =>
      checkPatterns.map((pattern) => pattern === "${{ matrix.cache-input }}" ? entry["cache-input"] : pattern));
    const allPatterns = [shared, ...expanded];
    const matched = (patterns) => [...new Set(patterns.flatMap((pattern) =>
      [...new Bun.Glob(pattern).scanSync({ cwd: f.root, onlyFiles: true })]))].sort();
    const fingerprint = (patterns) => {
      const hash = createHash("sha256");
      // 与 setup-go 一致，散列文件内容而不是路径名称。
      for (const path of matched(patterns)) hash.update(createHash("sha256").update(readFileSync(join(f.root, path))).digest());
      return hash.digest("hex");
    };

    writeFileSync(join(f.root, "go.sum"), "root dependencies\n");
    for (const patterns of allPatterns) assert.deepEqual(matched(patterns), ["go.sum"]);
    mkdirSync(join(f.root, "sdk/acp"), { recursive: true });
    writeFileSync(join(f.root, "sdk/acp/go.mod"), "module spool/sdk/acp\n");
    for (const patterns of allPatterns) assert.deepEqual(matched(patterns), ["go.sum", "sdk/acp/go.mod"]);
    writeFileSync(join(f.root, "sdk/acp/go.sum"), "optional dependencies\n");
    for (const patterns of allPatterns) assert.deepEqual(matched(patterns), shared);

    cpSync(helper, join(f.root, "tools/ci-go-test.mjs"));
    for (const entry of cacheInputs) {
      const path = entry["cache-input"];
      mkdirSync(dirname(join(f.root, path)), { recursive: true });
      cpSync(fileURLToPath(new URL(`../${path}`, import.meta.url)), join(f.root, path));
    }
    assert.deepEqual(matched(shared), shared);
    for (const [index, patterns] of expanded.entries()) {
      assert.deepEqual(matched(patterns), [...shared, "tools/ci-go-test.mjs", cacheInputs[index]["cache-input"]].sort());
    }
    assert.equal(new Set(allPatterns.map(fingerprint)).size, 3, "prepare and both Go groups must have different content-derived keys");
  });

  test(`${workflow.name} verification steps run the helper through owned wrappers with browsers disabled`, posix, (t) => {
    const f = fixture(t);
    for (const group of groups) {
      for (const [index, step] of stepsFor(workflow).entries()) {
        const result = f.step(step, group);
        success(result);
        assert.deepEqual(result.commands, [
          ["list", "./...", "spool/sdk/acp/..."],
          index === 0 ? ["test", "-json", ...expected[group], "-race", "-v", "-timeout=25m"] : ["vet", ...expected[group]],
        ]);
        wrapped(result);
      }
    }
  });

  test(`${workflow.name} old sources run the full suite only in remaining and keep workspace steps successful`, posix, (t) => {
    const f = fixture(t, { withHelper: false });
    for (const group of groups) {
      for (const [index, step] of stepsFor(workflow).entries()) {
        const result = f.step(step, group);
        success(result);
        assert.deepEqual(result.commands, group === "workspace" ? [] : [index === 0
          ? ["test", "-json", "-race", "-v", "-timeout=25m", "./...", "spool/sdk/acp/..."]
          : ["vet", "./...", "spool/sdk/acp/..."]]);
        wrapped(result);
        if (group === "remaining") {
          const failed = f.step(step, group, { GO_CHILD_STATUS: "29" });
          assert.equal(failed.status, 29, failed.stderr);
          assert.equal(failed.commands.length, 1);
          wrapped(failed);
        }
      }
    }
  });

  test(`${workflow.name} present but failing helpers never fall back to the full suite`, posix, (t) => {
    const f = fixture(t);
    for (const group of groups) {
      for (const [index, step] of stepsFor(workflow).entries()) {
        const listed = f.step(step, group, { GO_LIST_STATUS: "17" });
        assert.equal(listed.status, 17, listed.stderr);
        assert.deepEqual(listed.commands, [["list", "./...", "spool/sdk/acp/..."]]);
        wrapped(listed);
        const failed = f.step(step, group, { GO_CHILD_STATUS: "31" });
        assert.equal(failed.status, 31, failed.stderr);
        assert.deepEqual(failed.commands, [
          ["list", "./...", "spool/sdk/acp/..."],
          index === 0 ? ["test", "-json", ...expected[group], "-race", "-v", "-timeout=25m"] : ["vet", ...expected[group]],
        ]);
        wrapped(failed);
      }
    }
  });
}
