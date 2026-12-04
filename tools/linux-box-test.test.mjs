import assert from "node:assert/strict";
import { mkdir, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import test from "node:test";
import { publishLinuxBoxDesktop, runBoxCleanups, stopLinuxProcessGroup } from "./linux-box-test.mjs";
import { requireRunTemp } from "./test-scratch.mjs";

test("Box runs every cleanup and preserves diagnostics even when an earlier callback throws", async () => {
  const calls = [];
  const errors = await runBoxCleanups([
    () => calls.push("PulseAudio log"),
    async () => { calls.push("FIFO"); throw new Error("Broken pipe"); },
  ]);
  assert.deepEqual(calls, ["FIFO", "PulseAudio log"]);
  assert.equal(errors.length, 1);
  assert.match(errors[0], /Broken pipe/);
});

test("Box waits for the owned process group, escalating only after the grace period", async () => {
  for (const stuck of [false, true]) {
    let now = 0;
    let killedAt;
    const signals = [];
    const stop = stopLinuxProcessGroup((signal) => {
      if (signal === 0) return stuck || killedAt === undefined || now < killedAt + 100;
      signals.push(signal);
      if (signal === "SIGKILL") killedAt = now;
      return true;
    }, async (ms) => { now += ms; }, () => now);
    if (stuck) await assert.rejects(stop, /Owned process group did not stop/);
    else await stop;
    assert.deepEqual(signals, ["SIGTERM", "SIGKILL"]);
    assert.equal(killedAt, 2_000);
    assert.equal(now, stuck ? 3_000 : 2_100);
  }
});

test("latest Box report replaces previous success and isolates concurrent runs and historical paths", async (t) => {
  const root = await mkdtemp(join(requireRunTemp(), "linux-box-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const current = join(root, "current");
  const manifest = async () => JSON.parse(await readFile(join(current, "runner.json"), "utf8"));
  const files = [{ name: "report.json" }, { name: "recording.png" }];
  await mkdir(current);
  await writeFile(join(root, "report.json"), "historical");
  await writeFile(join(current, "unmanaged.txt"), "unmanaged");
  const success = () => publishLinuxBoxDesktop(current, files, async () => ({
    report: { exitCode: 0 }, payloads: Object.fromEntries(files.map(({ name }) => [name, Buffer.from(name).toString("base64")])),
  }));
  await success();
  assert.deepEqual((await manifest()).files, ["report.json", "recording.png"]);
  assert.equal(await readFile(join(current, "recording.png"), "utf8"), "recording.png");

  for (const error of ["cross compilation failed", "Box could not be started"]) {
    await assert.rejects(publishLinuxBoxDesktop(current, files, async () => {
      assert.deepEqual(await manifest(), { phase: "running", files: [], missingFiles: ["report.json", "recording.png"] });
      await assert.rejects(success(), /Another check owns/);
      throw new Error(error);
    }), { message: error });
    assert.deepEqual(await manifest(), { phase: "finished", error, files: [], missingFiles: ["report.json", "recording.png"] });
    await assert.rejects(readFile(join(current, "report.json")), { code: "ENOENT" });
    await assert.rejects(readFile(join(current, "recording.png")), { code: "ENOENT" });
    await success();
  }
  await publishLinuxBoxDesktop(current, files, async () => ({
    report: { exitCode: 1, files: ["report.json", "recording.png"] },
    payloads: { "report.json": Buffer.from("failed this time").toString("base64") },
  }));
  assert.deepEqual(await manifest(), { phase: "finished", exitCode: 1, files: ["report.json"], missingFiles: ["recording.png"] });
  assert.equal(await readFile(join(current, "report.json"), "utf8"), "failed this time");
  await assert.rejects(readFile(join(current, "recording.png")), { code: "ENOENT" });
  assert.equal(await readFile(join(root, "report.json"), "utf8"), "historical");
  assert.equal(await readFile(join(current, "unmanaged.txt"), "utf8"), "unmanaged");
});
