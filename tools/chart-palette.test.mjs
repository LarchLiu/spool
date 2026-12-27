import assert from "node:assert/strict";
import test from "node:test";
import {
  readChartPalette,
  validateChartPalette,
  chartPaletteOutputs,
} from "./chart-palette.mjs";

const source = readChartPalette();
test("分类色源保留八个固定身份和明确的双模式，不暴露可变数组", () => {
  assert.equal(source.light.length, 8);
  assert.equal(source.dark.length, 8);
  assert.ok(
    Object.isFrozen(source) &&
      Object.isFrozen(source.light) &&
      Object.isFrozen(source.dark),
  );
  assert.equal(source.light[0], "#257DE0");
  assert.equal(source.dark[0], "#338CED");
});
for (const [name, change] of [
  [
    "未知字段",
    (value) => {
      value.extra = true;
    },
  ],
  [
    "未知版本",
    (value) => {
      value.version = 2;
    },
  ],
  [
    "缺暗色",
    (value) => {
      delete value.dark;
    },
  ],
  [
    "缺槽",
    (value) => {
      value.light.pop();
    },
  ],
  [
    "多槽",
    (value) => {
      value.light.push("#FFFFFF");
    },
  ],
  [
    "重复身份",
    (value) => {
      value.light[1] = value.light[0].toLowerCase();
    },
  ],
  [
    "透明色",
    (value) => {
      value.dark[0] = "#00000080";
    },
  ],
  [
    "表达式",
    (value) => {
      value.dark[0] = "var(--color-primary)";
    },
  ],
  [
    "稀疏槽",
    (value) => {
      delete value.dark[0];
    },
  ],
])
  test(`分类色源拒绝${name}`, () => {
    const value = structuredClone(source);
    change(value);
    assert.throws(() => validateChartPalette(value));
  });
test("生成的 Web 模块实际执行并保留只读色组，Java 产物由同一模型输出", async () => {
  const outputs = chartPaletteOutputs(source);
  assert.equal(Object.keys(outputs).length, 2);
  const ts = outputs["web/src/generated/chart-palette.ts"];
  const js = new Bun.Transpiler({ loader: "ts" }).transformSync(ts);
  const { chartPalette } = await import(
    `data:text/javascript;base64,${Buffer.from(js).toString("base64")}`
  );
  assert.deepEqual(chartPalette.light, source.light);
  assert.deepEqual(chartPalette.dark, source.dark);
  assert.ok(
    Object.isFrozen(chartPalette) &&
      Object.isFrozen(chartPalette.light) &&
      Object.isFrozen(chartPalette.dark),
  );
});
