import { contrastRatio, mixColor } from "./palette-color";
import {
  readableAcross,
  type ThemeMode,
  type ThemePalette,
} from "./theme-palette";
import type { AppearancePreferences } from "./appearance-preferences";
import { classicPalette, paletteRules } from "./generated/palette";
import { builtInThemes } from "./generated/themes";

/** 输入区外框是装饰分隔；普通主题沿用原细边框，增强模式与自定义边框不变。 */
export function composerBorderColor(
  palette: ThemePalette,
  preferences: AppearancePreferences["palette"],
  moreContrast = false,
): string {
  if (
    moreContrast ||
    (preferences.theme_style === "custom" && !palette.fallback)
  )
    return palette.colors["--border-strong"];
  const overrides: Readonly<Record<string, string>> =
    builtInThemes[palette.base][palette.mode];
  return (
    overrides["--border-strong"] ??
    classicPalette[palette.mode]["--border-strong"]
  );
}

/** 提示语只在输入区实际表面上校准，低于正文强调度但仍保持可读。 */
export function derivedComposerColors(
  colors: Readonly<Record<string, string>>,
  moreContrast = false,
): Readonly<Record<string, string>> {
  const background = colors["--elevated"];
  const target = moreContrast
    ? paletteRules.enhancedTextContrast
    : paletteRules.minimumTextContrast;
  return Object.freeze({
    "--composer-placeholder-color":
      readableAcross(background, [background], target) ?? colors["--text"],
  });
}

/** People 装饰浅底不能降低已校准的正文／选中名称对比。 */
export function derivedPeopleColors(
  colors: Readonly<Record<string, string>>,
  moreContrast = false,
): Readonly<Record<string, string>> {
  const target = moreContrast
    ? paletteRules.enhancedTextContrast
    : paletteRules.minimumTextContrast;
  const tint = (amount: number, ink: string) => {
    for (const factor of [1, 0.5]) {
      const background = mixColor(
        colors["--elevated"],
        colors["--color-primary"],
        amount * factor,
      );
      if (contrastRatio(ink, background) >= target) return background;
    }
    return colors["--elevated"];
  };
  return Object.freeze({
    "--appearance-people-selection": tint(0.09, colors["--color-primary"]),
    "--appearance-people-own": tint(0.11, colors["--text"]),
  });
}

const seeds = {
  light: {
    info: "#1D4ED8",
    success: "#11652D",
    warning: "#92400E",
    danger: "#B91C1C",
  },
  dark: {
    info: "#60A5FA",
    success: "#4ADE80",
    warning: "#FBBF24",
    danger: "#FDA4AF",
  },
} as const;

/** 仅派生宿主绘制变量，不扩充主色板、guest 协议或业务状态。 */
export function derivedIUIColors(
  colors: Readonly<Record<string, string>>,
  mode: ThemeMode,
  moreContrast = false,
): Readonly<Record<string, string>> {
  const target = moreContrast
    ? paletteRules.enhancedTextContrast
    : paletteRules.minimumTextContrast;
  const base = [colors["--surface"], colors["--elevated"], colors["--input"]];
  const entries = Object.entries(seeds[mode]);
  // 中性墨色（包括用户显式覆盖）不偷偷改写；必要时只减淡装饰性底色。
  for (const amount of [1, 0.5, 0]) {
    const soft = entries.map(([, seed]) =>
      mixColor(
        colors["--elevated"],
        seed,
        (mode === "dark" ? 0.12 : 0.08) * amount,
      ),
    );
    const backgrounds = [...base, ...soft];
    if (
      amount &&
      ![colors["--text"], colors["--muted"]].every((ink) =>
        backgrounds.every(
          (background) => contrastRatio(ink, background) >= target,
        ),
      )
    )
      continue;
    const ink = entries.map(([, seed]) =>
      readableAcross(seed, backgrounds, target),
    );
    if (amount && ink.some((color) => !color)) continue;
    return Object.freeze(
      Object.fromEntries([
        ...entries.flatMap(([tone], index) => [
          [`--appearance-iui-${tone}`, ink[index] ?? colors["--text"]],
          [`--appearance-iui-${tone}-soft`, soft[index]],
        ]),
      ]),
    );
  }
  throw new Error("无法解析交互组件派生配色");
}
