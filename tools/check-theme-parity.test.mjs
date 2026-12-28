import assert from "node:assert/strict";
import test from "node:test";
import { readFile } from "node:fs/promises";
import { checkThemeParity, resolveParityCase } from "./check-theme-parity.mjs";
const fixture = JSON.parse(
  await readFile(
    new URL("../ui/theme-palette-cases.json", import.meta.url),
    "utf8",
  ),
);
// 此处只测检查器是否漏报；算法正确性由独立颜色向量及真实 JVM 导出另行验证。
function fixtureDump() {
  return {
    version: 1,
    cases: fixture.cases.map((input) => {
      const value = resolveParityCase(input);
      return {
        id: input.id,
        input,
        ...value,
        conflicts: value.conflicts.map((row) => ({ ...row })),
      };
    }),
  };
}
test("一致性检查要求完整输入，验证每个色值、回退与未舍入冲突", () => {
  const dump = fixtureDump(),
    summary = checkThemeParity(dump, fixture);
  assert.equal(summary.cases, 28);
  assert.equal(summary.colorChecks, 952);
  assert.ok(summary.conflictChecks > 0);
  for (const change of [
    (value) => value.cases.pop(),
    (value) => {
      value.cases[0].colors["--text"] = "#112233";
    },
    (value) => {
      delete value.cases[0].colors["--control-border-strong"];
    },
    (value) => {
      value.cases[0].colors["--control-border-strong"] = "#112233";
    },
    (value) => {
      value.cases[0].fallback = true;
    },
    (value) => {
      value.cases[0].input.style = "paper";
    },
    (value) => {
      value.cases.find((row) => row.conflicts.length).conflicts[0].ratio +=
        0.0001;
    },
    (value) => {
      value.cases.find((row) => row.conflicts.length).conflicts[0].suggestion =
        "#123456";
    },
  ]) {
    const bad = structuredClone(dump);
    change(bad);
    assert.throws(() => checkThemeParity(bad, fixture));
  }
});
