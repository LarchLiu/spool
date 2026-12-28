import assert from "node:assert/strict";
import test from "node:test";
import { builtInThemes } from "../src/generated/themes.ts";
import { classicPalette } from "../src/generated/palette.ts";
import {
  auditPaletteColors,
  resolvePaletteColors,
} from "../src/palette-audit.ts";
import { contrastRatio, parseColor } from "../src/palette-color.ts";
import {
  resolveThemePalette,
  validateThemePalette,
  themeContrastPairs,
} from "../src/theme-palette.ts";
import {
  AppearanceRuntime,
  defaultAppearanceInput,
} from "../src/appearance-state.ts";
import {
  createAppearancePreferences,
  createAppearanceDraft,
  patchAppearance,
} from "../src/appearance-preferences.ts";

// 固定输入的预期由十进制混色手算，而不是读取另一个生成产物作为答案。
test("五套亮暗风格按普通/增强与透明策略逐组通过，原始经典证据保持不变", () => {
  assert.equal(themeContrastPairs.length, 48);
  const backgrounds = new Set();
  for (const theme_style of Object.keys(builtInThemes))
    for (const mode of ["light", "dark"])
      for (const moreContrast of [false, true])
        for (const reduceTransparency of [false, true]) {
          const result = resolveThemePalette({ theme_style }, mode, {
            moreContrast,
            reduceTransparency,
          });
          assert.equal(result.fallback, false);
          assert.deepEqual(result.conflicts, []);
          assert.equal(result.base, theme_style);
          assert.equal(result.mode, mode);
          assert.ok(Object.isFrozen(result));
          assert.ok(Object.isFrozen(result.colors));
          const rows = auditPaletteColors(result.colors, {
            enhanced: moreContrast,
            pairs: themeContrastPairs,
          });
          for (const row of rows)
            assert.ok(
              row.ratio >= row.target,
              `${theme_style}/${mode}/${row.id}: ${row.ratio}`,
            );
          if (reduceTransparency)
            assert.equal(parseColor(result.colors["--header"])[3], 1);
          if (!moreContrast && !reduceTransparency)
            backgrounds.add(result.colors["--surface"]);
        }
  assert.equal(backgrounds.size, 10);
  const original = resolvePaletteColors(classicPalette.light);
  assert.equal(original["--muted"], "#858981");
  assert.ok(contrastRatio(original["--muted"], original["--surface"]) < 4.5);
  const calibrated = resolveThemePalette({ theme_style: "spool" }, "light");
  assert.equal(
    calibrated.colors["--text"],
    "#30332E",
    "合格的内置色不经过有损往返",
  );
  assert.notEqual(calibrated.colors["--muted"], original["--muted"]);
});
test("全部普通外框共用原始细边框，必要状态校准与增强模式保持独立", () => {
  for (const [theme_style, light, dark] of [
    ["spool", "#DADDD3", "#41423D"],
    ["paper", "#D6C8B2", "#514535"],
    ["mist", "#C8D6E0", "#3A5061"],
    ["forest", "#C8D8BE", "#40563A"],
    ["graphite", "#D1D1D1", "#454545"],
  ]) for (const [mode, expected] of [["light", light], ["dark", dark]]) {
    const normal = resolveThemePalette({ theme_style }, mode);
    assert.equal(normal.colors["--border-strong"], expected, `${theme_style}/${mode}`);
    assert.notEqual(normal.colors["--control-border-strong"], expected);
    for (const background of ["--surface", "--input", "--elevated"])
      assert.ok(contrastRatio(normal.colors["--control-border-strong"], normal.colors[background]) >= 3);
    const enhanced = resolveThemePalette({ theme_style }, mode, { moreContrast: true });
    assert.equal(enhanced.colors["--border-strong"], enhanced.colors["--control-border-strong"]);
    assert.deepEqual(enhanced.conflicts, []);
  }
  const custom = resolveThemePalette({ theme_style: "custom", custom_colors: {
    base: "spool", light: { border: "#767676" },
  } }, "light");
  assert.equal(custom.fallback, false);
  assert.equal(custom.colors["--border-strong"], "#767676");
  assert.equal(custom.colors["--control-border-strong"], "#767676");
  const bad = resolveThemePalette({ theme_style: "custom", custom_colors: {
    base: "spool", light: { border: "#ffffff" },
  } }, "light");
  assert.equal(bad.fallback, true);
  assert.ok(bad.conflicts.some(row => row.id === "border.surface" && row.foreground === "--border-strong"));
  for (const conflict of bad.conflicts) {
    assert.ok(Object.isFrozen(conflict));
    assert.throws(() => { conflict.suggestion = "#000000"; }, TypeError);
  }
});

test("背景种子重算全部中性层次；白黑种子与头部 alpha 符合独立手算", () => {
  const palette = {
    theme_style: "custom",
    custom_colors: {
      base: "spool",
      light: { background: "#ffffff" },
      dark: { background: "#000000" },
    },
  };
  const light = resolveThemePalette(palette, "light"),
    dark = resolveThemePalette(palette, "dark");
  for (const value of [light, dark]) assert.equal(value.fallback, false);
  assert.equal(light.colors["--surface"], "#FFFFFF");
  assert.equal(light.colors["--sidebar"], "#F6F6F6"); // 255 × (1 - 0.035) -> 246。
  assert.equal(light.colors["--input"], "#FBFBFB");
  assert.equal(light.colors["--control-active"], "#E0E0E0");
  assert.equal(light.colors["--header"], "#FFFFFFD9");
  assert.equal(dark.colors["--sidebar"], "#090909");
  assert.equal(dark.colors["--control-active"], "#1F1F1F");
  assert.equal(dark.colors["--header"], "#000000E6");
});
test("极端强调种子经派生后可读，状态语义不随强调色整板替换", () => {
  for (const accent of [
    "#FFFFFF",
    "#000000",
    "#FFFF00",
    "#0000FF",
    "#FF00FF",
    "#777777",
  ])
    for (const mode of ["light", "dark"]) {
      const result = resolveThemePalette(
        {
          theme_style: "custom",
          custom_colors: { base: "forest", [mode]: { accent } },
        },
        mode,
      );
      assert.equal(result.fallback, false, `${accent}/${mode}`);
      assert.ok(
        contrastRatio(
          result.colors["--color-primary"],
          result.colors["--surface"],
        ) >= 4.5,
      );
      assert.ok(
        contrastRatio(
          result.colors["--color-on-primary"],
          result.colors["--color-primary"],
        ) >= 4.5,
      );
      assert.notEqual(
        result.colors["--notification-failed"],
        result.colors["--color-primary"],
      );
    }
});
test("显式冲突不被静默修改；仅当前坏变体临时回退，原稿与另一个变体保留", () => {
  const custom = {
    base: "paper",
    light: { text: "#FFFFFF", background: "#FFFFFF" },
    dark: { background: "#101010", accent: "#77BB99" },
  };
  const before = JSON.stringify(custom),
    palette = { theme_style: "custom", custom_colors: custom };
  const light = resolveThemePalette(palette, "light"),
    dark = resolveThemePalette(palette, "dark");
  assert.equal(light.fallback, true);
  assert.equal(dark.fallback, false);
  assert.ok(
    light.conflicts.some((row) => row.id === "text.surface" && row.ratio === 1),
  );
  assert.deepEqual(
    light.colors,
    resolveThemePalette({ theme_style: "paper" }, "light").colors,
  );
  assert.equal(dark.colors["--surface"], "#101010");
  assert.equal(JSON.stringify(custom), before);
  const variants = validateThemePalette(palette);
  assert.deepEqual(
    variants.map((value) => value.fallback),
    [true, false],
  );
});
test("不可达的增强目标如实回退，border覆盖也必须达到控件目标", () => {
  const gray = resolveThemePalette(
    {
      theme_style: "custom",
      custom_colors: { base: "spool", light: { background: "#777777" } },
    },
    "light",
    { moreContrast: true },
  );
  assert.equal(gray.fallback, true);
  assert.ok(gray.conflicts.length > 0);
  const border = resolveThemePalette(
    {
      theme_style: "custom",
      custom_colors: { base: "spool", light: { border: "#FFFFFF" } },
    },
    "light",
  );
  assert.equal(border.fallback, true);
  assert.ok(border.conflicts.some((row) => row.id === "border.surface"));
});
test("反复切换从基底重新计算，无累计漂移或对未激活自定义值的误应用", () => {
  const palette = {
    theme_style: "custom",
    custom_colors: {
      base: "mist",
      light: { accent: "#FFAA00", background: "#EEF1F9" },
    },
  };
  const expected = resolveThemePalette(palette, "light");
  for (let i = 0; i < 10; i++) {
    resolveThemePalette({ ...palette, theme_style: "graphite" }, "dark");
    assert.deepEqual(resolveThemePalette(palette, "light"), expected);
  }
  assert.deepEqual(
    resolveThemePalette({ ...palette, theme_style: "paper" }, "light").colors,
    resolveThemePalette({ theme_style: "paper" }, "light").colors,
  );
  for (const palette of [
    { theme_style: "unknown" },
    { theme_style: "custom", custom_colors: { base: "custom" } },
    {
      theme_style: "custom",
      custom_colors: { base: "spool", light: { accent: "#FFF" } },
    },
    {
      theme_style: "custom",
      custom_colors: { base: "spool", light: { unknown: "#112233" } },
    },
  ])
    assert.throws(() => resolveThemePalette(palette, "light"));
});
test("正式快照实际持有配色，纯颜色切换不增加文字/布局版本且无关更新复用配色", () => {
  const runtime = new AppearanceRuntime();
  let input = defaultAppearanceInput();
  const first = runtime.update(input);
  input = {
    ...input,
    preferences: patchAppearance(input.preferences, "palette", {
      theme_style: "forest",
    }),
  };
  const next = runtime.update(input);
  assert.notEqual(
    first.palette.colors["--surface"],
    next.palette.colors["--surface"],
  );
  assert.equal(next.typographyRevision, first.typographyRevision);
  assert.equal(next.layoutRevision, first.layoutRevision);
  const reading = runtime.update({ ...input, textSize: "large" });
  assert.equal(reading.palette, next.palette);
  assert.equal(reading.paletteRevision, next.paletteRevision);
});
test("草稿可展示冲突，但提交前校验两变体，失败不写盘也不改已保存配色", async (t) => {
  let writes = 0;
  const store = createAppearancePreferences({
    read: () => undefined,
    subscribe: () => () => {},
    write: async () => {
      writes++;
    },
  });
  t.after(store.destroy);
  const draft = createAppearanceDraft(store, "palette");
  t.after(() => draft.cancel());
  draft.edit({
    theme_style: "custom",
    custom_colors: {
      base: "spool",
      dark: { background: "#000000", text: "#000000" },
    },
  });
  await assert.rejects(draft.apply(), /可读性/);
  assert.equal(writes, 0);
  assert.equal(store.getSnapshot().preferences.palette.theme_style, "spool");
  assert.equal(draft.getSnapshot().value.custom_colors.dark.text, "#000000");
  await store.update("palette", { theme_style: "forest" });
  assert.equal(writes, 1);
  assert.equal(store.getSnapshot().preferences.palette.theme_style, "forest");
});
