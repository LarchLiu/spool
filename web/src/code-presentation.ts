import {
  fontSizeTiers,
  resolveTypography,
  typographyTokens,
  type TextSize,
} from "./generated/typography";
import type { AppearancePreferences } from "./appearance-preferences";
/** 跟随主题直接使用主题背景；语法亮暗跟随显示模式，不按对比度改色。 */
export function resolveCodeTheme(
  choice: AppearancePreferences["code"]["code_theme"],
  mode: "light" | "dark",
): "light" | "dark" {
  return choice === "auto" || choice === "theme" ? mode : choice;
}

/** 从共享角色移动档位，不在组件维护第二套代码字号表。 */
export function codeFontSize(
  mode: TextSize,
  choice: AppearancePreferences["code"]["code_size"],
) {
  const tier = resolveTypography("text.code", mode).sizeTier;
  const step = choice === "smaller" ? -1 : choice === "larger" ? 1 : 0;
  const index = Math.max(
    0,
    Math.min(fontSizeTiers.length - 1, fontSizeTiers.indexOf(tier) + step),
  );
  return typographyTokens.fontSizes[fontSizeTiers[index]][mode];
}
