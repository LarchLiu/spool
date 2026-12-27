import { readFileSync } from "node:fs";
import path from "node:path";

/** 独立分类色域；不允许从 UI accent 重新生成分类身份。 */
export function validateChartPalette(value) {
  if (
    !value ||
    typeof value !== "object" ||
    Array.isArray(value) ||
    Object.keys(value).sort().join(",") !== "dark,light,version" ||
    value.version !== 1
  )
    throw new Error("非法图表色板结构或版本");
  const result = { version: 1 };
  for (const mode of ["light", "dark"]) {
    if (
      !Array.isArray(value[mode]) ||
      value[mode].length !== 8 ||
      Array.from(value[mode]).some(
        (color) => typeof color !== "string" || !/^#[0-9a-f]{6}$/i.test(color),
      ) ||
      new Set(value[mode].map((color) => color.toUpperCase())).size !== 8
    )
      throw new Error("图表亮暗变体必须各有八个不同的不透明颜色");
    result[mode] = Object.freeze(
      value[mode].map((color) => color.toUpperCase()),
    );
  }
  return Object.freeze(result);
}
export function readChartPalette({ root = process.cwd() } = {}) {
  return validateChartPalette(
    JSON.parse(readFileSync(path.join(root, "ui/chart-palette.json"), "utf8")),
  );
}
export function chartPaletteOutputs(model) {
  const data = validateChartPalette(model);
  return {
    "web/src/generated/chart-palette.ts": `// 由 android/tools/sync-web-ui.mjs 从 ui/chart-palette.json 生成，不手工修改。\nexport const chartPalette = Object.freeze({\n${["light", "dark"].map((mode) => `  ${mode}: Object.freeze(${JSON.stringify(data[mode])} as const),`).join("\n")}\n});\n`,
    "android/app/src/main/java/com/cloudgeek/spool/android/NativeIUIChartPalette.java": `package com.cloudgeek.spool.android;\n\n/** 从 ui/chart-palette.json 生成；独立分类身份，不随 UI accent 改变。 */\nfinal class NativeIUIChartPalette {\n    static final int COUNT = 8;\n${["light", "dark"].map((mode) => `    private static final int[] ${mode.toUpperCase()} = {${data[mode].map((color) => "0xff" + color.slice(1).toLowerCase()).join(", ")}};`).join("\n")}\n    static int color(boolean dark, int slot) { return (dark ? DARK : LIGHT)[slot]; }\n}\n`,
  };
}
