import assert from "node:assert/strict";
import test from "node:test";
import {
  derivedIUIColors,
  derivedPeopleColors,
} from "../src/derived-iui-palette.ts";
import { resolveThemePalette } from "../src/theme-palette.ts";
import { contrastRatio, mixColor } from "../src/palette-color.ts";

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
