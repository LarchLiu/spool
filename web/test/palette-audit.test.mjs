import assert from "node:assert/strict";
import test from "node:test";
import { classicPalette, paletteRules } from "../src/generated/palette.ts";
import {
  auditPaletteColors,
  resolvePaletteColors,
  suggestReadableForeground,
} from "../src/palette-audit.ts";
import { contrastRatio } from "../src/palette-color.ts";

const pair = {
  id: "fixture",
  foreground: "--text",
  background: "--surface",
  kind: "text",
};
test("色板审计用最终合成颜色，不把 alpha 当成 ARGB 或直接忽略", () => {
  const [row] = auditPaletteColors(
    { "--text": "#00000080", "--surface": "#FFFFFF" },
    { pairs: [pair] },
  );
  assert.equal(row.composedForeground, "#7F7F7F");
  assert.equal(row.composedBackground, "#FFFFFF");
  assert.equal(row.target, 4.5);
  assert.ok(row.ratio > 3.9 && row.ratio < 4.1);
  assert.equal(row.passes, false);
});
test("半透明顶栏先在真实页面背景合成，再计算文字对比", () => {
  const [row] = auditPaletteColors(
    { "--text": "#FFFFFF", "--surface": "#000000", "--header": "#FFFFFF80" },
    { pairs: [{ ...pair, background: "--header" }] },
  );
  assert.equal(row.composedBackground, "#808080");
  assert.ok(row.ratio < 4);
  assert.equal(row.passes, false);
});
test("嵌套混色和透明背景在测量前不量化，临界配色按浮点结果验收", () => {
  const source = {
    "--surface": "#000000",
    "--text": "#FFFFFF",
    "--white": "#FFFFFF",
    "--gray": "color-mix(in srgb, var(--surface) 53.5%, var(--white))",
    "--nested": "color-mix(in srgb, var(--gray) 50%, var(--surface))",
  };
  const [row] = auditPaletteColors(source, {
    pairs: [{ ...pair, background: "--gray" }],
  });
  const expected = 1.05 / (((0.465 + 0.055) / 1.055) ** 2.4 + 0.05);
  assert.ok(Math.abs(row.ratio - expected) < 1e-12);
  assert.equal(row.composedBackground, "#777777"); // 展示值不能重新作为测量输入。
  assert.equal(row.passes, true);
  assert.equal(resolvePaletteColors(source)["--nested"], "#3B3B3B");
  const [foreground] = auditPaletteColors(
    {
      ...source,
      "--surface": "#FFFFFF",
      "--text": "color-mix(in srgb, var(--black) 53.5%, var(--white))",
      "--black": "#000000",
    },
    { pairs: [pair] },
  );
  assert.ok(Math.abs(foreground.ratio - expected) < 1e-12);
  assert.equal(foreground.passes, true);
  const [translucent] = auditPaletteColors(
    { "--surface": "#000000", "--header": "#01010180", "--text": "#FFFFFF" },
    { pairs: [{ ...pair, background: "--header" }] },
  );
  const channel = 128 / (255 * 255);
  assert.ok(
    Math.abs(translucent.ratio - 1.05 / (channel / 12.92 + 0.05)) < 1e-12,
  );
});

test("阈值使用未四舍五入比值；正常文字、控件和增强模式分别验收", () => {
  const source = { "--text": "#777777", "--surface": "#FFFFFF" };
  const [text] = auditPaletteColors(source, { pairs: [pair] });
  const [control] = auditPaletteColors(source, {
    pairs: [{ ...pair, kind: "control" }],
  });
  const [enhanced] = auditPaletteColors(source, {
    enhanced: true,
    pairs: [pair],
  });
  assert.ok(text.ratio > 4.47 && text.ratio < 4.48);
  assert.equal(text.passes, false);
  assert.equal(control.target, 3);
  assert.equal(control.passes, true);
  assert.equal(enhanced.target, 7);
  assert.equal(enhanced.passes, false);
});
test("只解析被允许的变量与 srgb mix；拒绝远程、循环、缺失及脚本表达式", () => {
  const colors = resolvePaletteColors({
    "--black": "#000",
    "--white": "#fff",
    "--alias": "var(--black)",
    "--mix": "color-mix(in srgb, var(--black) 25%, var(--white))",
  });
  assert.equal(colors["--alias"], "#000000");
  assert.equal(colors["--mix"], "#BFBFBF");
  assert.ok(Object.isFrozen(colors));
  for (const source of [
    { "--x": "var(--x)" },
    { "--x": "var(--y)", "--y": "var(--x)" },
    { "--x": "var(--absent)" },
    { "--x": "url(https://example.invalid/x)" },
    { "--x": "red; background: red" },
    { "--x": "#12345" },
    { "--x": "color-mix(in srgb, var(--x) 101%, var(--x))" },
  ])
    assert.throws(() => resolvePaletteColors(source));
});
test("修复只给出符合目标的建议，原色板和用户覆盖保持原值", () => {
  const source = Object.freeze({ "--text": "#BBBBBB", "--surface": "#FFFFFF" });
  const [row] = auditPaletteColors(source, { pairs: [pair] });
  assert.equal(source["--text"], "#BBBBBB");
  assert.equal(row.passes, false);
  assert.ok(row.suggestion);
  assert.ok(contrastRatio(row.suggestion, "#FFFFFF") >= 4.5);
  assert.equal(suggestReadableForeground("#000000", "#FFFFFF", 4.5), "#000000");
});
test("背景自身无法达到 7:1 时报告无可行前景，不伪造修复成功", () => {
  assert.equal(suggestReadableForeground("#888888", "#777777", 7), null);
  for (const target of [0, 22, NaN, Infinity])
    assert.throws(() =>
      suggestReadableForeground("#888888", "#FFFFFF", target),
    );
  assert.throws(() =>
    auditPaletteColors(
      { "--text": "#000", "--surface": "#FFFFFF80" },
      { pairs: [pair] },
    ),
  );
});
test("现有经典配色的不合格项明确保留，不把无损迁移当作视觉校准完成", () => {
  const light = auditPaletteColors(classicPalette.light);
  const dark = auditPaletteColors(classicPalette.dark);
  const muted = light.find((row) => row.id === "muted.surface");
  const darkAction = dark.find((row) => row.id === "action.color-primary");
  assert.ok(muted.ratio > 3.5 && muted.ratio < 3.7);
  assert.equal(muted.passes, false);
  assert.equal(darkAction.passes, false);
  assert.equal(light.find((row) => row.id === "text.surface").passes, true);
  assert.equal(paletteRules.minimumTextContrast, 4.5);
  for (const row of [...light, ...dark]) {
    assert.ok(Number.isFinite(row.ratio));
    if (row.suggestion)
      assert.ok(
        contrastRatio(row.suggestion, row.composedBackground) >= row.target,
      );
  }
});
