import assert from "node:assert/strict";
import test from "node:test";
import { spawnSync } from "node:child_process";
import { readFile, rm } from "node:fs/promises";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { createScratch, requireRunTemp } from "./test-scratch.mjs";

const root = fileURLToPath(new URL("..", import.meta.url));
test("审计基线保留不合格状态，严格入口不会把已知冲突误报为验收通过", async (t) => {
  requireRunTemp();
  const scratch = await createScratch("palette-audit-test");
  t.after(() => rm(scratch, { recursive: true, force: true }));
  const file = join(scratch, "contrast.json");
  for (const strict of [false, true]) {
    const result = spawnSync(
      process.execPath,
      [
        "tools/audit-palette.mjs",
        "--output",
        file,
        ...(strict ? ["--strict"] : []),
      ],
      { cwd: root, encoding: "utf8", timeout: 30000 },
    );
    assert.equal(result.error, undefined);
    assert.equal(result.status, strict ? 1 : 0, result.stderr);
    const report = JSON.parse(await readFile(file, "utf8"));
    assert.equal(report.status, "needs-calibration");
    assert.equal(report.algorithmVersion, 1);
    assert.equal(report.variants.length, 4);
    assert.equal(
      report.variants.reduce((sum, variant) => sum + variant.checks, 0),
      140,
    );
    assert.equal(report.failures, 62);
    assert.equal(
      report.variants.reduce(
        (sum, variant) =>
          sum + variant.results.filter((row) => !row.passes).length,
        0,
      ),
      report.failures,
    );
  }
});

test("运行时五套亮暗审计与历史基线分开保存，严格模式确实通过全部已登记组合", async (t) => {
  requireRunTemp();
  const scratch = await createScratch("themes-audit-test");
  t.after(() => rm(scratch, { recursive: true, force: true }));
  const file = join(scratch, "themes.json");
  const result = spawnSync(
    process.execPath,
    ["tools/audit-palette.mjs", "--resolved", "--strict", "--output", file],
    { cwd: root, encoding: "utf8", timeout: 30000 },
  );
  assert.equal(result.error, undefined);
  assert.equal(result.status, 0, result.stderr);
  const report = JSON.parse(await readFile(file, "utf8"));
  assert.equal(report.source, "resolved-themes");
  assert.equal(report.status, "passed");
  assert.equal(report.failures, 0);
  assert.equal(report.variants.length, 20);
  assert.equal(
    new Set(report.variants.map((variant) => variant.style)).size,
    5,
  );
  assert.equal(
    report.variants.reduce((sum, variant) => sum + variant.checks, 0),
    960,
  );
  for (const variant of report.variants)
    for (const row of variant.results)
      assert.ok(
        row.passes && row.ratio >= row.target,
        `${variant.style}/${variant.mode}/${row.id}`,
      );
});
