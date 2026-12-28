import schema from "../../ui/theme-editor.json";
import type {
  AppearancePreferences,
  ColorOverrides,
  CustomColors,
} from "./appearance-preferences";
import { parseThemeFile, type ThemeFile } from "./theme-file";
import { validateThemePalette, type ThemeOptions } from "./theme-palette";

export const themeEditorSchema = schema;
export type ThemeRole = keyof ColorOverrides;
export function editableThemeColors(
  palette: AppearancePreferences["palette"],
): CustomColors {
  return structuredClone(
    palette.theme_style === "custom"
      ? (palette.custom_colors ?? { base: "spool" })
      : { base: palette.theme_style },
  );
}
export function themeFileFromPalette(
  name: string,
  palette: AppearancePreferences["palette"],
): ThemeFile {
  return parseThemeFile(
    JSON.stringify({ version: 1, name, ...editableThemeColors(palette) }),
  );
}
export function exportThemeFile(theme: ThemeFile): string {
  // 显式白名单投影，分享文件永不包含本地 ID、revision 或设备字段。
  return (
    JSON.stringify(
      parseThemeFile(
        JSON.stringify({
          version: 1,
          name: theme.name,
          base: theme.base,
          ...(theme.light ? { light: theme.light } : {}),
          ...(theme.dark ? { dark: theme.dark } : {}),
        }),
      ),
      null,
      2,
    ) + "\n"
  );
}
export function paletteFromThemeFile(
  theme: ThemeFile,
): AppearancePreferences["palette"] {
  return {
    theme_style: "custom",
    custom_colors: {
      base: theme.base,
      ...(theme.light ? { light: { ...theme.light } } : {}),
      ...(theme.dark ? { dark: { ...theme.dark } } : {}),
    },
  };
}
export function changeThemeRole(
  colors: CustomColors,
  variant: "light" | "dark",
  role: ThemeRole,
  color: string | null,
): CustomColors {
  if (
    !themeEditorSchema.roles.some((entry) => entry.id === role) ||
    (color !== null && (color.length !== 7 || !/^#[\da-f]{6}$/i.test(color)))
  )
    throw new Error("非法主题颜色。");
  const next = structuredClone(colors);
  const overrides = { ...next[variant] };
  if (color === null) delete overrides[role];
  else overrides[role] = color.toUpperCase();
  if (Object.keys(overrides).length) next[variant] = overrides;
  else delete next[variant];
  return next;
}

// 修正是可预览、可撤销的显式草稿操作，不会静默改写用户覆盖。
// 优先撤销冲突高级墨色，再逐项恢复相关表面；最终基底始终可读。
export function proposeReadableTheme(
  colors: CustomColors,
  options: ThemeOptions = {},
) {
  let next = structuredClone(colors);
  const removed: {
    variant: "light" | "dark";
    role: ThemeRole;
    color: string;
  }[] = [];
  for (const variant of ["light", "dark"] as const) {
    for (const role of [
      "text",
      "muted",
      "border",
      "sidebar",
      "elevated",
      "input",
      "background",
      "accent",
    ] as const) {
      const palette = { theme_style: "custom" as const, custom_colors: next };
      if (
        !validateThemePalette(palette, options).find(
          (result) => result.mode === variant,
        )!.fallback
      )
        break;
      const color = next[variant]?.[role];
      if (!color) continue;
      next = changeThemeRole(next, variant, role, null);
      removed.push({ variant, role, color });
    }
  }
  return { colors: next, removed };
}
