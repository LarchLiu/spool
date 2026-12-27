import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
// Bun 直接加载当前 TS 源码及生成规则，不使用可能陈旧的 .test-build 输出。
import * as color from "../src/palette-color.ts";
import { paletteRules } from "../src/generated/palette.ts";

const fixtures = JSON.parse(
  readFileSync(
    new URL("../../ui/palette-color-fixtures.json", import.meta.url),
    "utf8",
  ),
);
const byteHex = (value) => value.toString(16).padStart(2, "0").toUpperCase();
function close(actual, expected, tolerance, message) {
  assert.ok(
    Number.isFinite(actual) && Math.abs(actual - expected) <= tolerance,
    `${message}：期望 ${expected}，实际 ${actual}，容差 ${tolerance}`,
  );
}

test("共享的颜色标准与独立手算固定向量", () => {
  assert.equal(color.ALGORITHM_VERSION, fixtures.algorithmVersion);
  assert.equal(color.ALGORITHM_VERSION, paletteRules.algorithmVersion);
  for (const fixture of fixtures.vectors) {
    const actual = color[fixture.operation](...fixture.args);
    if (Array.isArray(fixture.expected)) {
      assert.equal(actual.length, fixture.expected.length, fixture.id);
      fixture.expected.forEach((value, index) =>
        close(
          actual[index],
          value,
          fixture.tolerance,
          `${fixture.id}[${index}]`,
        ),
      );
    } else if (typeof fixture.expected === "number")
      close(actual, fixture.expected, fixture.tolerance, fixture.id);
    else assert.equal(actual, fixture.expected, fixture.id);
  }
});

test("所有颜色 API 均拒绝 CSS、空白、错误长度及非字符串输入", () => {
  for (const value of [
    ...fixtures.invalidColors,
    null,
    undefined,
    0,
    NaN,
    Infinity,
    {},
    ["#fff"],
  ]) {
    for (const invoke of [
      () => color.parseColor(value),
      () => color.srgbToOklch(value),
      () => color.compositeColor(value, "#fff"),
      () => color.compositeColor("#fff", value),
      () => color.contrastRatio(value, "#fff"),
      () => color.contrastRatio("#fff", value),
      () => color.mixColor(value, "#fff", 0),
      () => color.mixColor("#fff", value, 0),
    ]) {
      assert.throws(invoke, `错误接受输入 ${JSON.stringify(value)}`);
    }
  }
  assert.deepEqual(color.parseColor("#1234"), [
    0x11 / 255,
    0x22 / 255,
    0x33 / 255,
    0x44 / 255,
  ]);
  assert.deepEqual(color.parseColor("#12345678"), [
    0x12 / 255,
    0x34 / 255,
    0x56 / 255,
    0x78 / 255,
  ]);
  assert.equal(color.formatColor(color.parseColor("#aBcD")), "#AABBCCDD");
});

test("格式化只接受有限数值 RGB 或 RGBA 数组，并钳制有限越界值", () => {
  for (const value of [
    null,
    undefined,
    {},
    [],
    [0],
    [0, 0],
    [0, 0, 0, 1, 1],
    new Array(4),
  ]) {
    assert.throws(() => color.formatColor(value));
  }
  for (const invalid of [NaN, Infinity, -Infinity, undefined, null, "0.5"]) {
    for (let index = 0; index < 4; index++) {
      const value = [0, 0, 0, 1];
      value[index] = invalid;
      assert.throws(() => color.formatColor(value));
    }
  }
  assert.equal(
    color.formatColor([
      -Number.MAX_VALUE,
      Number.MAX_VALUE,
      -0,
      Number.MAX_VALUE,
    ]),
    "#00FF00",
  );
  assert.equal(color.formatColor([1, 0, 0, -1]), "#FF000000");
});

test("半入量化临界值、alpha 省略边界及逐字节精确解析往返", () => {
  for (const lower of [0, 1, 127, 128, 254]) {
    for (const [offset, expected] of [
      [-1e-8, lower],
      [0, lower + 1],
      [1e-8, lower + 1],
    ]) {
      const value = (lower + 0.5 + offset) / 255;
      assert.equal(
        color.formatColor([value, value, value]),
        `#${byteHex(expected).repeat(3)}`,
      );
    }
  }
  assert.equal(color.formatColor([0, 0, 0, (254.5 - 1e-8) / 255]), "#000000FE");
  assert.equal(color.formatColor([0, 0, 0, 254.5 / 255]), "#000000");
  for (let value = 0; value < 256; value++) {
    const rgb = byteHex(value).repeat(3),
      alpha = byteHex(255 - value);
    assert.equal(
      color.formatColor(color.parseColor(`#${rgb}${alpha}`)),
      `#${rgb}${value === 0 ? "" : alpha}`,
    );
  }
});

test("source-over 保留非预乘通道、操作数顺序及透明恒等关系", () => {
  assert.equal(color.compositeColor("#FF000000", "#12345678"), "#12345678");
  assert.equal(color.compositeColor("#123456", "#FF000080"), "#123456");
  assert.equal(color.compositeColor("#FF000080", "#FFFFFF"), "#FF7F7F");
  assert.equal(color.compositeColor("#0000FF80", "#FF000080"), "#5500AAC0");
  assert.equal(
    color.compositeColor("#F008", "#00F8"),
    color.compositeColor("#FF000088", "#0000FF88"),
  );
});

test("对比度要求最终背景不透明，且不能先把透明颜色与黑底混合", () => {
  for (const bg of ["#FFFFFFFE", "#FFF0", "#00000000", "#80808080"]) {
    assert.throws(() => color.contrastRatio("#fff", bg));
  }
  assert.equal(color.contrastRatio("#FF000000", "#123456"), 1);
  assert.equal(color.contrastRatio("#fff", "#000F"), 21);
  close(
    color.contrastRatio("#f00", "#fff"),
    3.9984767707539985,
    1e-12,
    "WCAG 红色",
  );
  close(
    color.contrastRatio("#123456", "#ABCDEF"),
    color.contrastRatio("#ABCDEF", "#123456"),
    1e-14,
    "不透明颜色对称性",
  );
  assert.ok(
    color.contrastRatio("#0B0B0B20", "#0A0A0A") > 1,
    "不得先量化合成后的前景",
  );
});

test("红色 OKLab 参考值、忽略 alpha、中性色阈值及近灰非中性色", () => {
  const [L, C, h] = color.srgbToOklch("#f00");
  close(L, 0.6279553606145516, 1e-8, "红色 L");
  close(
    C * Math.cos((h * Math.PI) / 180),
    0.22486306106597398,
    1e-8,
    "红色 Lab a",
  );
  close(
    C * Math.sin((h * Math.PI) / 180),
    0.1258462985307351,
    1e-8,
    "红色 Lab b",
  );
  assert.deepEqual(color.srgbToOklch("#FF000000"), color.srgbToOklch("#f00"));
  for (const gray of ["#000", "#010101", "#808080", "#FEFEFE", "#fff"]) {
    const [, chroma, hue] = color.srgbToOklch(gray);
    assert.ok(chroma < paletteRules.neutralChromaEpsilon, gray);
    assert.equal(hue, 0, gray);
  }
  const [, chroma, hue] = color.srgbToOklch("#808081");
  assert.ok(chroma > paletteRules.neutralChromaEpsilon);
  assert.ok(hue > 0 && hue < 360);
});

test("OKLCH 拒绝非有限值及负色度，钳制 L，并规范化角度色相", () => {
  for (const invalid of [NaN, Infinity, -Infinity, undefined, null, "0.5"]) {
    for (let index = 0; index < 3; index++) {
      const value = [0.5, 0.1, 30];
      value[index] = invalid;
      assert.throws(() => color.oklchToSrgb(...value));
    }
  }
  assert.throws(() => color.oklchToSrgb(0.5, -0.001, 0));
  assert.equal(color.oklchToSrgb(-1, 0.4, 30), "#000000");
  assert.equal(color.oklchToSrgb(2, 0.4, 30), "#FFFFFF");
  assert.equal(
    color.oklchToSrgb(0, Number.MAX_VALUE, Number.MAX_VALUE),
    "#000000",
  );
  assert.equal(
    color.oklchToSrgb(1, Number.MAX_VALUE, Number.MAX_VALUE),
    "#FFFFFF",
  );
  for (const hue of [-720, -360, 0, 360, 720])
    assert.equal(color.oklchToSrgb(0.5, 0.4, hue), "#B5005E");
});

test("超色域时只降低色度，保留明度与色相，而非逐通道裁剪", () => {
  const mapped = color.oklchToSrgb(0.5, 0.4, 0);
  assert.equal(mapped, "#B5005E");
  for (const chroma of [1, 1000000, Number.MAX_VALUE])
    assert.equal(color.oklchToSrgb(0.5, chroma, 0), "#B5005E");
  const [L, C, hue] = color.srgbToOklch(mapped);
  close(L, 0.5, 0.002, "色域映射后的 L");
  assert.ok(C < 0.4 && C > 0.2);
  assert.ok(Math.min(hue, 360 - hue) < 1, `色相 ${hue}`);
  for (const source of [
    "#000",
    "#fff",
    "#f00",
    "#0f0",
    "#00f",
    "#123456",
    "#FF00FF",
    "#01FE80",
  ]) {
    const [lightness, chroma, h] = color.srgbToOklch(source);
    assert.equal(
      color.oklchToSrgb(lightness, chroma, h),
      color.formatColor(color.parseColor(source)),
      source,
    );
  }
});

test("RGB 网格往返时每个通道误差不超过一个量化字节", () => {
  for (const r of [0, 64, 128, 192, 255])
    for (const g of [0, 64, 128, 192, 255])
      for (const b of [0, 64, 128, 192, 255]) {
        const source = `#${byteHex(r)}${byteHex(g)}${byteHex(b)}`;
        const result = color.parseColor(
          color.oklchToSrgb(...color.srgbToOklch(source)),
        );
        [r, g, b].forEach((value, index) =>
          close(result[index] * 255, value, 1, `${source}[${index}]`),
        );
      }
});

test("sRGB 混合明确第二种颜色占比、权重端点钳制及 alpha 语义", () => {
  for (const weight of [NaN, Infinity, -Infinity, undefined, null, "0.5"]) {
    assert.throws(() => color.mixColor("#f00", "#00f", weight));
  }
  for (const weight of [-Number.MAX_VALUE, -1, 0])
    assert.equal(color.mixColor("#f00", "#00f", weight), "#FF0000");
  for (const weight of [1, 2, Number.MAX_VALUE])
    assert.equal(color.mixColor("#f00", "#00f", weight), "#0000FF");
  assert.equal(color.mixColor("#f00", "#00f", 0.25), "#BF0040");
  assert.equal(color.mixColor("#FF000080", "#0000FF80", 0.5), "#80008080");
  assert.equal(color.mixColor("#FF000000", "#0000FF00", 0.5), "#00000000");
  assert.equal(color.mixColor("#f00", "#0000FF00", 0.25), "#FF0000BF");
});
