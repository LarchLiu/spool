import assert from "node:assert/strict";
import test from "node:test";
import {
  defaultTextSize,
  textSizes,
  fontSizeTiers,
  typographyRoles,
  typographyTokens,
  parseTextSize,
  resolveTypography,
} from "../.test-build/generated/typography.js";

// 独立预期，不由生成器或 JSON 反推，防止三份产物一起生成错误却互相通过。
const expectedSizes = [
  [11, 12, 13],
  [12, 13, 15],
  [13, 14, 16],
  [14, 15, 18],
  [16, 18, 21],
  [20, 22, 25],
  [24, 26, 29],
];
const expectedRoles = [
  ["text.meta", 0, 400, 1.5, "tertiary"],
  ["text.secondary", 1, 400, 1.5, "secondary"],
  ["text.label", 1, 500, 1.5, "primary"],
  ["text.ui", 2, 400, 1.5, "primary"],
  ["text.body", 3, 400, 1.75, "primary"],
  ["text.input", 3, 400, 1.65, "primary"],
  ["text.heading.sm", 3, 600, 1.4, "primary"],
  ["text.heading.md", 4, 600, 1.4, "primary"],
  ["text.heading.lg", 5, 600, 1.25, "primary"],
  ["text.title", 6, 600, 1.25, "primary"],
  ["text.code", 1, 400, 1.65, "primary"],
];

test("共享解析器的七档、三模式及十一角色与独立预期一致", () => {
  assert.deepEqual(textSizes, ["small", "normal", "large"]);
  assert.deepEqual(fontSizeTiers, ["xs", "sm", "md", "lg", "xl", "2xl", "3xl"]);
  assert.deepEqual(
    typographyRoles,
    expectedRoles.map(([name]) => name),
  );
  for (const [role, tier, weight, height, color] of expectedRoles) {
    for (const [modeIndex, mode] of textSizes.entries()) {
      const resolved = resolveTypography(role, mode);
      const size = expectedSizes[tier][modeIndex];
      assert.equal(resolved.fontSize, size);
      assert.equal(resolved.fontSizeRem, `${size / 16}rem`);
      assert.equal(resolved.sizeTier, fontSizeTiers[tier]);
      assert.equal(resolved.fontWeight, weight);
      assert.equal(resolved.lineHeight, height);
      assert.equal(resolved.letterSpacingEm, 0);
      assert.equal(resolved.colorRole, color);
      assert.equal(
        resolved.color,
        color === "primary" ? "var(--text)" : "var(--muted)",
      );
      assert.equal(
        resolved.fontFamily,
        role === "text.code"
          ? 'ui-monospace, "SFMono-Regular", Consolas, "Liberation Mono", monospace'
          : 'system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif',
      );
    }
  }
});

test("P4 定稿保留15/1.75正文、48em阅读上限和独立宽内容，不创建第二套运行时默认值", () => {
  assert.equal(resolveTypography("text.body").fontSize, 15);
  assert.equal(resolveTypography("text.body").lineHeight, 1.75);
  assert.deepEqual(typographyTokens.spacing, {
    paragraph: 0.9,
    headingBefore: 1.2,
    headingAfter: 0.55,
    listItem: 0.25,
  });
  assert.deepEqual(typographyTokens.widths.readingMaxWidth, {
    value: 48,
    unit: "em",
  });
  for (const key of [
    "contentMaxWidth",
    "documentMaxWidth",
    "wideContentMaxWidth",
  ])
    assert.deepEqual(typographyTokens.widths[key], { value: 900, unit: "px" });
  assert.deepEqual(typographyTokens.presentation.readingSpacing, {
    compact: 1.5,
    normal: 1.75,
    relaxed: 1.9,
  });
  assert.deepEqual(typographyTokens.presentation.readingWidth, {
    narrow: 40,
    normal: 48,
    wide: 56,
  });
});

test("未知读取回退 normal，直接非法解析拒绝，不修改基础数据", () => {
  assert.equal(defaultTextSize, "normal");
  for (const invalid of [null, undefined, "future", "", 1, {}, ["large"]])
    assert.equal(parseTextSize(invalid), "normal");
  for (const mode of textSizes) assert.equal(parseTextSize(mode), mode);
  assert.throws(
    () => resolveTypography("text.body", "future"),
    /非法文字大小模式/,
  );
  assert.throws(() => resolveTypography("unknown", "normal"), /未知排版角色/);
  assert.throws(
    () => resolveTypography("text.body", "normal", { color: "missing" }),
    /未知文字颜色角色/,
  );
  assert.throws(() => {
    typographyTokens.fontSizes.lg.normal = 999;
  }, TypeError);
  assert.throws(() => {
    resolveTypography("text.body").fontSize = 999;
  }, TypeError);
  assert.equal(resolveTypography("text.body").fontSize, 15);
});

test("编辑下限独立于正文，不锁死大字上限或累乘字号", () => {
  assert.equal(
    resolveTypography("text.input", "small", { narrowEditor: true }).fontSize,
    16,
  );
  assert.equal(
    resolveTypography("text.input", "normal", { narrowEditor: true }).fontSize,
    16,
  );
  assert.equal(
    resolveTypography("text.input", "large", { narrowEditor: true }).fontSize,
    18,
  );
  assert.equal(
    resolveTypography("text.body", "small", { narrowEditor: true }).fontSize,
    14,
  );
  for (let index = 0; index < 4; index++)
    assert.equal(resolveTypography("text.input", "large").fontSize, 18);
  assert.equal(resolveTypography("text.input", "small").fontSize, 14);
});

test("颜色只引用既有主题变量，链接、错误和选中态可以明确覆写", () => {
  assert.equal(
    resolveTypography("text.body", "normal", { color: "link" }).color,
    "var(--color-primary)",
  );
  assert.equal(
    resolveTypography("text.body", "normal", { color: "error" }).color,
    "var(--error-text)",
  );
  assert.equal(
    resolveTypography("text.ui", "large", { color: "onPrimary" }).color,
    "var(--color-on-primary)",
  );
  assert.equal(typographyTokens.widths.readingMaxWidth.value, 48);
  assert.equal(typographyTokens.widths.readingMaxWidth.unit, "em");
  assert.equal(typographyTokens.widths.contentMaxWidth.value, 900);
  assert.equal(typographyTokens.spacing.paragraph, 0.9);
  assert.equal(typographyTokens.spacing.headingBefore, 1.2);
  assert.equal(typographyTokens.spacing.headingAfter, 0.55);
});
