#!/usr/bin/env bun
// 基线报告不冒充验收通过；--strict 对任意不合格配色返回失败。
import { mkdir, writeFile } from "node:fs/promises";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { parseArgs } from "node:util";
import { classicPalette, paletteRules } from "../web/src/generated/palette.ts";
import { auditPaletteColors } from "../web/src/palette-audit.ts";
import { requireRunTemp } from "./test-scratch.mjs";

const { values } = parseArgs({
  options: {
    strict: { type: "boolean", default: false },
    output: { type: "string" },
  },
});
requireRunTemp();
const root = fileURLToPath(new URL("..", import.meta.url));
const file = resolve(
  root,
  values.output ?? "build/artifacts/appearance-p4/contrast.json",
);
const variants = [];
for (const mode of ["light", "dark"])
  for (const enhanced of [false, true]) {
    const results = auditPaletteColors(classicPalette[mode], { enhanced });
    variants.push({
      mode,
      enhanced,
      checks: results.length,
      failures: results.filter((result) => !result.passes).length,
      results,
    });
  }
const failures = variants.reduce((sum, variant) => sum + variant.failures, 0);
const report = {
  version: 1,
  algorithmVersion: paletteRules.algorithmVersion,
  status: failures ? "needs-calibration" : "passed",
  scope: "经典亮暗色板的已登记文字与控件配色；不是完整组件、强制色或实机验收。",
  variants,
  failures,
};
await mkdir(dirname(file), { recursive: true });
await writeFile(file, JSON.stringify(report, null, 2) + "\n");
console.log(
  `色板审计：${variants.reduce((sum, variant) => sum + variant.checks, 0)} 组检查，${failures} 组待校准。报告：${file}`,
);
if (values.strict && failures) process.exitCode = 1;
