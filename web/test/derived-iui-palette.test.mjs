import assert from "node:assert/strict";
import test from "node:test";
import {
  composerBorderColor,
  derivedComposerColors,
  derivedIUIColors,
  derivedPeopleColors,
} from "../src/derived-iui-palette.ts";
import { resolveThemePalette } from "../src/theme-palette.ts";
import { contrastRatio, mixColor } from "../src/palette-color.ts";

for (const [theme_style, light, dark] of [
  ["spool", "#DADDD3", "#41423D"],
  ["paper", "#D6C8B2", "#514535"],
  ["mist", "#C8D6E0", "#3A5061"],
  ["forest", "#C8D8BE", "#40563A"],
  ["graphite", "#D1D1D1", "#454545"],
])
  for (const [mode, expected] of [
    ["light", light],
    ["dark", dark],
  ])
    test(`输入区外框：${theme_style}/${mode} 恢复原始装饰边框但不降低必要边界`, () => {
      const preferences = { theme_style };
      const palette = resolveThemePalette(preferences, mode);
      assert.equal(
        composerBorderColor(palette, preferences).toUpperCase(),
        expected,
      );
      assert.ok(
        contrastRatio(
          palette.colors["--control-border-strong"],
          palette.colors["--elevated"],
        ) >= 3,
      );
      assert.equal(
        composerBorderColor(palette, preferences, true),
        palette.colors["--border-strong"],
      );
    });

test("输入区外框：合法自定义边框保持用户选择，不覆盖成经典色", () => {
  const preferences = {
    theme_style: "custom",
    custom_colors: { base: "paper", dark: { border: "#CCCCCC" } },
  };
  const palette = resolveThemePalette(preferences, "dark");
  assert.equal(palette.fallback, false);
  assert.equal(composerBorderColor(palette, preferences), "#CCCCCC");
});

test("输入区外框：无效自定义回退到有效基底的装饰边框", () => {
  const preferences = {
    theme_style: "custom",
    custom_colors: { base: "paper", dark: { text: "#000000" } },
  };
  const palette = resolveThemePalette(preferences, "dark");
  assert.equal(palette.fallback, true);
  assert.equal(composerBorderColor(palette, preferences), "#514535");
});

for (const mode of ["light", "dark"])
  for (const moreContrast of [false, true])
    for (const theme_style of ["spool", "paper", "mist", "forest", "graphite"])
      test(`输入提示语：${theme_style}/${mode}/${moreContrast} 低强调且可读`, () => {
        const palette = resolveThemePalette({ theme_style }, mode, {
          moreContrast,
        });
        const before = JSON.stringify(palette.colors);
        const derived = derivedComposerColors(palette.colors, moreContrast);
        const hint = derived["--composer-placeholder-color"];
        const background = palette.colors["--elevated"];
        const target = moreContrast ? 7 : 4.5;
        const ratio = contrastRatio(hint, background);
        assert.ok(ratio >= target, `${hint}/${background}/${target}`);
        assert.ok(
          ratio < target + 0.15,
          "在实际单一表面上保持柔和，不沿用过亮的跨背景文字色",
        );
        assert.ok(ratio < contrastRatio(palette.colors["--text"], background));
        assert.equal(JSON.stringify(palette.colors), before);
        assert.ok(Object.isFrozen(derived));
      });

for (const mode of ["light", "dark"])
  for (const moreContrast of [false, true])
    for (const background of ["#000000", "#FFFFFF", "#757575"])
      test(`People 派生：${mode}/${moreContrast}/${background} 保留可读名称与正文`, () => {
        const palette = resolveThemePalette(
          {
            theme_style: "custom",
            custom_colors: {
              base: "spool",
              [mode]: { background, accent: "#FFFFFF" },
            },
          },
          mode,
          { moreContrast },
        );
        const before = JSON.stringify(palette.colors);
        const colors = derivedPeopleColors(palette.colors, moreContrast);
        assert.equal(JSON.stringify(palette.colors), before);
        assert.ok(Object.isFrozen(colors));
        const target = moreContrast ? 7 : 4.5;
        for (const [key, ink, amount] of [
          ["selection", "--color-primary", 0.09],
          ["own", "--text", 0.11],
        ]) {
          const tint = mixColor(
            palette.colors["--elevated"],
            palette.colors["--color-primary"],
            amount,
          );
          const result = colors[`--appearance-people-${key}`];
          assert.ok(contrastRatio(palette.colors[ink], result) >= target);
          if (contrastRatio(palette.colors[ink], tint) >= target)
            assert.equal(result, tint);
        }
        if (background === "#757575" && !moreContrast) {
          assert.equal(palette.fallback, false);
          assert.ok(
            contrastRatio(
              palette.colors["--text"],
              mixColor(
                palette.colors["--elevated"],
                palette.colors["--color-primary"],
                0.11,
              ),
            ) < 4.5,
          );
        }
      });

for (const mode of ["light", "dark"])
  for (const moreContrast of [false, true])
    for (const style of [
      "spool",
      "paper",
      "mist",
      "forest",
      "graphite",
      "#000000",
      "#FFFFFF",
      "#7384C9",
    ])
      test(`IUI 派生：${mode}/${moreContrast}/${style} 保留中性角色和状态可读性`, () => {
        const preferences = style.startsWith("#")
          ? {
              theme_style: "custom",
              custom_colors: {
                base: "spool",
                [mode]: { background: style, accent: "#FFFF00" },
              },
            }
          : { theme_style: style };
        const palette = resolveThemePalette(preferences, mode, {
          moreContrast,
        });
        assert.equal(
          palette.fallback,
          moreContrast && style === "#7384C9",
          "紫色底在 7:1 不可达时应使用可读基底，不能降低目标",
        );
        const before = JSON.stringify(palette.colors);
        const derived = derivedIUIColors(palette.colors, mode, moreContrast);
        assert.equal(JSON.stringify(palette.colors), before);
        assert.equal(Object.keys(derived).length, 8);
        assert.ok(Object.isFrozen(derived));
        const tones = ["info", "success", "warning", "danger"];
        const backgrounds = ["--surface", "--elevated", "--input"]
          .map((key) => palette.colors[key])
          .concat(
            tones.map((tone) => derived[`--appearance-iui-${tone}-soft`]),
          );
        const target = moreContrast ? 7 : 4.5;
        for (const foreground of [
          palette.colors["--text"],
          palette.colors["--muted"],
          ...tones.map((tone) => derived[`--appearance-iui-${tone}`]),
        ])
          for (const background of backgrounds)
            assert.ok(
              contrastRatio(foreground, background) >= target,
              `${foreground}/${background}/${target}`,
            );
      });
