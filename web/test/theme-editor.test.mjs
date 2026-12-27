import assert from "node:assert/strict";
import test from "node:test";
import {
  changeThemeRole,
  editableThemeColors,
  exportThemeFile,
  paletteFromThemeFile,
  proposeReadableTheme,
  themeEditorSchema,
  themeFileFromPalette,
} from "../.test-build/components/theme-editor.js";
import { validateThemePalette } from "../.test-build/components/theme-palette.js";
import { parseThemeFile } from "../.test-build/components/theme-file.js";
import en from "../../locales/en.json";
import zh from "../../locales/zh-CN.json";
import ja from "../../locales/ja.json";

test("编辑内置风格从当前基底创建副本，不偷用已保存的其他自定义色", () => {
  const palette = {
    theme_style: "paper",
    custom_colors: { base: "forest", light: { accent: "#112233" } },
    active_theme_id: "old",
  };
  assert.deepEqual(editableThemeColors(palette), { base: "paper" });
  const current = {
    theme_style: "custom",
    custom_colors: palette.custom_colors,
  };
  const colors = editableThemeColors(current);
  colors.light.accent = "#445566";
  assert.equal(current.custom_colors.light.accent, "#112233");
});

test("八角色编辑只更新指定变体，继承清除覆盖而非复制基底派生色", () => {
  const before = { base: "mist", dark: { accent: "#AABBCC" } };
  let colors = before;
  for (const role of themeEditorSchema.roles)
    colors = changeThemeRole(colors, "light", role.id, "#c0ffee");
  assert.deepEqual(colors.dark, before.dark);
  assert.equal(Object.keys(colors.light).length, 8);
  assert.equal(colors.light.text, "#C0FFEE");
  for (const role of themeEditorSchema.roles)
    colors = changeThemeRole(colors, "light", role.id, null);
  assert.deepEqual(colors, before);
  assert.throws(() => changeThemeRole(before, "dark", "script", "#112233"));
  assert.throws(() => changeThemeRole(before, "dark", "text", "#11223344"));
});

test("显式修正可撤销且双变体可读，不改变原稿或无冲突变体", () => {
  for (const moreContrast of [false, true]) {
    const colors = {
      base: "forest",
      light: { text: "#FFFFFF", background: "#FFFFFF" },
      dark: { accent: "#7AC49D" },
    };
    const original = structuredClone(colors);
    const repair = proposeReadableTheme(colors, { moreContrast });
    assert.deepEqual(colors, original);
    assert.ok(
      repair.removed.some(
        (entry) => entry.variant === "light" && entry.role === "text",
      ),
    );
    assert.deepEqual(repair.colors.dark, colors.dark);
    assert.ok(
      validateThemePalette(
        { theme_style: "custom", custom_colors: repair.colors },
        { moreContrast },
      ).every((entry) => !entry.fallback),
    );
  }
});

test("导出仅配色白名单，严格重读并限制名称和未知输入", () => {
  const palette = {
    theme_style: "custom",
    custom_colors: { base: "paper", dark: { background: "#17221D" } },
    active_theme_id: "private-id",
  };
  const theme = themeFileFromPalette("  Shared theme  ", palette);
  assert.equal(theme.name, "Shared theme");
  const text = exportThemeFile({
    ...theme,
    id: "private-id",
    revision: 42,
    account: "synthetic-account",
    text_size: "large",
  });
  assert.deepEqual(parseThemeFile(text), theme);
  assert.doesNotMatch(text, /private-id|revision|account|text_size/);
  assert.deepEqual(paletteFromThemeFile(theme), {
    theme_style: "custom",
    custom_colors: { base: "paper", dark: { background: "#17221D" } },
  });
  assert.throws(() => themeFileFromPalette(" ", palette));
  assert.throws(() => themeFileFromPalette("x".repeat(65), palette));
  assert.throws(() => themeFileFromPalette("a\nb", palette));
});

test("编辑器共享文案三语齐全且占位符一致", () => {
  for (const key of [
    ...themeEditorSchema.roles.map((entry) => entry.label),
    ...themeEditorSchema.messages,
  ])
    for (const [locale, catalog] of Object.entries({ en, "zh-CN": zh, ja })) {
      assert.equal(typeof catalog[key], "string", `${locale}: ${key}`);
      assert.deepEqual(
        [...catalog[key].matchAll(/\{([^}]+)\}/g)]
          .map((entry) => entry[1])
          .sort(),
        [...key.matchAll(/\{([^}]+)\}/g)].map((entry) => entry[1]).sort(),
      );
    }
});
