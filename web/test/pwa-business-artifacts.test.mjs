import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  copyFile,
  mkdir,
  mkdtemp,
  readFile,
  rm,
  symlink,
  writeFile,
} from "node:fs/promises";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import test from "node:test";

const driver = fileURLToPath(
  new URL("./pwa-business-smoke.mjs", import.meta.url),
);
const input = JSON.stringify({
  origin: "http://127.0.0.1:1",
  personalization: false,
  background: false,
  chatIDs: ["first", "second"],
  artifacts: "/not-an-owned-artifact-directory",
});

test("PWA 烟测只接受有界任务目录名，并在安装或写入前验证输出目录", () => {
  for (const [task, message] of [
    ["../escape", "artifact task must be a bounded directory name"],
    ["/absolute", "artifact task must be a bounded directory name"],
    ["a".repeat(65), "artifact task must be a bounded directory name"],
    ["", "only the owned artifact directory is writable"],
    ["superagent-pwa", "only the owned artifact directory is writable"],
  ]) {
    const result = spawnSync(process.execPath, [driver], {
      env: {
        ...process.env,
        SPOOL_PWA_INSTALL: "1",
        CHROME_BIN: "/must-not-be-launched",
        SPOOL_PWA_ARTIFACT_TASK: task,
      },
      input,
      encoding: "utf8",
      timeout: 10000,
    });
    assert.equal(result.error, undefined);
    assert.notEqual(result.status, 0);
    assert.ok(
      result.stderr.includes(message),
      `${JSON.stringify(task)}: ${result.stderr}`,
    );
  }
});

test("PWA artifact validation rejects directory symlinks before deleting files", async (t) => {
  const repository = fileURLToPath(new URL("../../", import.meta.url));
  const parts = ["build", "artifacts", "superagent-pwa"];
  for (let component = 0; component < parts.length; component++) {
    const root = await mkdtemp(join(requireRunTemp(), "pwa-artifacts-"));
    t.after(() => rm(root, { recursive: true, force: true }));
    const fixture = join(root, "fixture");
    const outside = join(root, "outside");
    await mkdir(join(fixture, "web", "test"), { recursive: true });
    await mkdir(outside);
    await writeFile(join(outside, "report.json"), "synthetic existing report");
    const fixtureDriver = join(fixture, "web", "test", "pwa-business-smoke.mjs");
    await copyFile(driver, fixtureDriver);
    const parent = join(fixture, ...parts.slice(0, component));
    await mkdir(parent, { recursive: true });
    try {
      for (const [source, destination, type] of [
        [join(repository, "web", "src"), join(fixture, "web", "src"), "dir"],
        [join(repository, "web", "node_modules"), join(fixture, "web", "node_modules"), "dir"],
        [join(repository, "tools"), join(fixture, "tools"), "dir"],
        [join(repository, "web", "test", "pwa-business-lifecycle.mjs"), join(fixture, "web", "test", "pwa-business-lifecycle.mjs"), "file"],
        [outside, join(parent, parts[component]), "dir"],
      ]) await symlink(source, destination, type);
    } catch (error) {
      if (process.platform === "win32" && ["EPERM", "EACCES"].includes(error.code)) {
        t.skip("directory symlinks require Windows privileges");
        return;
      }
      throw error;
    }
    const result = spawnSync(process.execPath, [fixtureDriver], {
      env: {
        ...process.env,
        SPOOL_PWA_INSTALL: "1",
        CHROME_BIN: "/must-not-be-launched",
        SPOOL_PWA_ARTIFACT_TASK: "superagent-pwa",
      },
      input: JSON.stringify({
        ...JSON.parse(input),
        artifacts: join(fixture, ...parts),
      }),
      encoding: "utf8",
      timeout: 10000,
    });
    assert.equal(result.error, undefined);
    assert.notEqual(result.status, 0);
    assert.ok(result.stderr.includes("not symlinks"), result.stderr);
    assert.equal(await readFile(join(outside, "report.json"), "utf8"), "synthetic existing report");
  }
});
