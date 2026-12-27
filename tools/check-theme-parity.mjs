#!/usr/bin/env bun
// 对照同一组合成输入的真实 JVM 导出；此检查补充而不取代两端独立标准向量。
import assert from "node:assert/strict";
import { readFile, mkdir, writeFile } from "node:fs/promises";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { parseArgs } from "node:util";
import { resolveThemePalette } from "../web/src/theme-palette.ts";
import { requireRunTemp } from "./test-scratch.mjs";
const root = fileURLToPath(new URL("..", import.meta.url));
export function resolveParityCase(input) {
  return resolveThemePalette(
    {
      theme_style: input.style,
      custom_colors: {
        base: input.base ?? "spool",
        ...(input.light ? { light: input.light } : {}),
        ...(input.night ? { dark: input.night } : {}),
      },
    },
    input.dark ? "dark" : "light",
    { moreContrast: !!input.more, reduceTransparency: !!input.reduce },
  );
}
export function checkThemeParity(dump, fixture) {
  assert.equal(fixture.version, 1);
  assert.equal(dump.version, 1);
  assert.equal(
    dump.cases.length,
    fixture.cases.length,
    "必须比较本轮全部共享输入，不能只取交集",
  );
  const ids = new Set();
  let colorChecks = 0,
    conflictChecks = 0;
  for (const [index, input] of fixture.cases.entries()) {
    const actual = dump.cases[index];
    assert.ok(!ids.has(input.id), "共享输入标识不可重复");
    ids.add(input.id);
    assert.equal(actual.id, input.id);
    assert.deepEqual(actual.input, input, `${input.id} 输入不一致`);
    const expected = resolveParityCase(input);
    assert.deepEqual(
      actual.colors,
      expected.colors,
      `${input.id} Web/Java 色值不同`,
    );
    assert.equal(actual.fallback, expected.fallback, `${input.id} 回退不同`);
    assert.equal(actual.base, expected.base);
    assert.equal(actual.mode, expected.mode);
    assert.equal(
      actual.conflicts.length,
      expected.conflicts.length,
      `${input.id} 冲突数量不同`,
    );
    for (const [position, row] of expected.conflicts.entries()) {
      const other = actual.conflicts[position];
      for (const key of ["id", "foreground", "background", "target"])
        assert.equal(other[key], row[key], `${input.id}/${row.id}/${key}`);
      assert.equal(
        other.suggestion ?? null,
        row.suggestion,
        `${input.id}/${row.id} 建议色不同`,
      );
      assert.ok(
        Number.isFinite(other.ratio) &&
          Math.abs(other.ratio - row.ratio) <= 1e-12,
        `${input.id}/${row.id} 未舍入比值不同：${other.ratio}/${row.ratio}`,
      );
      conflictChecks++;
    }
    colorChecks += Object.keys(expected.colors).length;
  }
  return Object.freeze({
    status: "passed",
    cases: ids.size,
    colorChecks,
    conflictChecks,
  });
}
if (import.meta.main) {
  const { values } = parseArgs({
    options: { dump: { type: "string" }, output: { type: "string" } },
  });
  if (!values.dump)
    throw new Error(
      "用法：bun tools/check-theme-parity.mjs --dump <本轮原生导出> [--output <摘要>]",
    );
  requireRunTemp();
  const dump = JSON.parse(await readFile(resolve(root, values.dump), "utf8"));
  const fixture = JSON.parse(
    await readFile(resolve(root, "ui/theme-palette-cases.json"), "utf8"),
  );
  const summary = checkThemeParity(dump, fixture);
  const output = resolve(
    root,
    values.output ?? "build/artifacts/appearance-p4/theme-parity.json",
  );
  await mkdir(dirname(output), { recursive: true });
  await writeFile(output, JSON.stringify(summary, null, 2) + "\n");
  console.log(
    `Web/Java 主题一致性：${summary.cases} 个输入，${summary.colorChecks} 个色值，${summary.conflictChecks} 个冲突全部一致。`,
  );
}
