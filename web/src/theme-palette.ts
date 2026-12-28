import type {
  AppearancePreferences,
  ColorOverrides,
  CustomColors,
} from "./appearance-preferences";
import { classicPalette, paletteRules } from "./generated/palette";
import { builtInThemes, type BuiltInTheme } from "./generated/themes";
import {
  auditPaletteColors,
  paletteContrastPairs,
  resolvePaletteColors,
  type PaletteContrastPair,
} from "./palette-audit";
import {
  compositeColor,
  contrastRatio,
  formatColor,
  mixColor,
  oklchToSrgb,
  parseColor,
  srgbToOklch,
} from "./palette-color";

export type ThemeMode = "light" | "dark";
export const themeContrastPairs: readonly PaletteContrastPair[] = Object.freeze(
  [
    ...paletteContrastPairs,
    ...[
      "surface",
      "sidebar",
      "elevated",
      "input",
      "soft",
      "selected",
      "hover",
      "control-hover",
      "control-active",
      "header",
    ].map((background) =>
      Object.freeze({
        id: `subtle.${background}`,
        foreground: "--subtle",
        background: `--${background}`,
        kind: "text" as const,
      }),
    ),
    ...["surface", "input", "elevated"].map((background) =>
      Object.freeze({
        id: `border.${background}`,
        foreground: "--control-border-strong",
        background: `--${background}`,
        kind: "control" as const,
      }),
    ),
  ],
);
export type ThemeConflict = ReturnType<typeof auditPaletteColors>[number];
export type ThemePalette = Readonly<{
  colors: Readonly<Record<string, string>>;
  conflicts: readonly ThemeConflict[];
  fallback: boolean;
  base: BuiltInTheme;
  mode: ThemeMode;
}>;
export type ThemeOptions = Readonly<{
  moreContrast?: boolean;
  reduceTransparency?: boolean;
}>;
const backgrounds = [
  "surface",
  "sidebar",
  "elevated",
  "input",
  "soft",
  "selected",
  "hover",
  "control-hover",
  "control-active",
  "header",
];
const allowedOverrides = [
  "accent",
  "background",
  "sidebar",
  "elevated",
  "input",
  "text",
  "muted",
  "border",
];

/** 在全部实际背景上找同一个前景；保留已合格原色，只对派生值或明确的建议执行。 */
export function readableAcross(
  color: string,
  surfaces: readonly string[],
  target: number,
): string | null {
  const passes = (candidate: string) =>
    surfaces.every(
      (background) => contrastRatio(candidate, background) >= target,
    );
  if (passes(color)) return color;
  const [L, C, h] = srgbToOklch(color);
  let best: { color: string; distance: number } | undefined;
  for (const endpoint of [0, 1]) {
    let outside = L,
      inside = endpoint;
    let candidate = oklchToSrgb(inside, C, h);
    if (!passes(candidate)) continue;
    for (let index = 0; index < paletteRules.gamutSearchIterations; index++) {
      const middle = (outside + inside) / 2;
      const next = oklchToSrgb(middle, C, h);
      if (passes(next)) {
        inside = middle;
        candidate = next;
      } else outside = middle;
    }
    const distance = Math.abs(inside - L);
    if (!best || distance < best.distance)
      best = { color: candidate, distance };
  }
  return best?.color ?? null;
}
function builtIn(style: string): asserts style is BuiltInTheme {
  if (!Object.hasOwn(builtInThemes, style)) throw new Error("未知内置风格");
}
function validateOverrides(custom: CustomColors | undefined) {
  if (!custom) return;
  builtIn(custom.base);
  if (
    Object.keys(custom).some((key) => !["base", "light", "dark"].includes(key))
  )
    throw new Error("未知自定义主题字段");
  for (const mode of ["light", "dark"] as const) {
    const overrides = custom[mode];
    if (overrides === undefined) continue;
    if (!overrides || typeof overrides !== "object" || Array.isArray(overrides))
      throw new Error("非法主题变体");
    for (const [role, color] of Object.entries(overrides)) {
      if (
        !allowedOverrides.includes(role) ||
        typeof color !== "string" ||
        color.length !== 7 ||
        !/^#[\da-f]{6}$/i.test(color)
      )
        throw new Error("只接受已登记角色的不透明 #RRGGBB 配色");
    }
  }
}
function generate(
  base: BuiltInTheme,
  mode: ThemeMode,
  overrides: ColorOverrides | undefined,
  options: ThemeOptions,
) {
  const colors: Record<string, string> = {
    ...resolvePaletteColors({
      ...classicPalette[mode],
      ...builtInThemes[base][mode],
    }),
  };
  const custom = Object.fromEntries(
    Object.entries(overrides ?? {}).map(([key, value]) => [
      key,
      value.toUpperCase(),
    ]),
  ) as ColorOverrides;
  const surface = custom.background ?? colors["--surface"];
  const ink =
    contrastRatio("#000000", surface) >= contrastRatio("#FFFFFF", surface)
      ? "#000000"
      : "#FFFFFF";
  if (custom.background) {
    colors["--surface"] = surface;
    const mixes = {
      sidebar: paletteRules.backgroundSidebarMix,
      elevated: paletteRules.backgroundElevatedMix,
      input: paletteRules.backgroundInputMix,
      soft: paletteRules.backgroundSoftMix,
      hover: paletteRules.backgroundHoverMix,
      "control-hover": paletteRules.backgroundControlHoverMix,
      "control-active": paletteRules.backgroundControlActiveMix,
      selected: paletteRules.backgroundSelectedMix,
      atmosphere: paletteRules.backgroundAtmosphereMix,
    };
    for (const [name, weight] of Object.entries(mixes))
      colors[`--${name}`] = mixColor(surface, ink, weight);
    colors["--line"] = colors["--control-active"];
    colors["--border-strong"] = colors["--control-active"];
    colors["--track"] = colors["--control-hover"];
    colors["--thumb"] = colors["--elevated"];
    colors["--header"] = formatColor([
      ...parseColor(surface).slice(0, 3),
      mode === "light"
        ? paletteRules.headerAlphaLight
        : paletteRules.headerAlphaDark,
    ]);
  }
  if (custom.accent) {
    colors["--color-primary"] = custom.accent;
    colors["--color-primary-hover"] = mixColor(
      custom.accent,
      ink,
      paletteRules.accentHoverMix,
    );
    colors["--selected"] = mixColor(
      surface,
      custom.accent,
      paletteRules.accentSelectedMix,
    );
  }
  for (const name of [
    "sidebar",
    "elevated",
    "input",
    "text",
    "muted",
    "border",
  ] as const)
    if (custom[name])
      colors[name === "border" ? "--border-strong" : `--${name}`] =
        custom[name];
  if (options.reduceTransparency)
    colors["--header"] = compositeColor(
      colors["--header"],
      colors["--surface"],
    );
  const background = (name: string) =>
    compositeColor(colors[`--${name}`], colors["--surface"]);
  const textTarget = options.moreContrast
    ? paletteRules.enhancedTextContrast
    : paletteRules.minimumTextContrast;
  const controlTarget = paletteRules.minimumControlContrast;
  const frameBorder = colors["--border-strong"];
  const repair = (name: string, names: readonly string[], target: number) => {
    const suggestion = readableAcross(
      colors[name],
      names.map(background),
      target,
    );
    if (suggestion) colors[name] = suggestion;
  };
  for (const name of ["text", "muted", "subtle"] as const)
    if (!(name in custom)) repair(`--${name}`, backgrounds, textTarget);
  repair(
    "--color-primary",
    ["surface", "sidebar", "elevated", "selected", "hover"],
    textTarget,
  );
  repair(
    "--color-primary-hover",
    ["surface", "sidebar", "elevated", "selected", "hover"],
    textTarget,
  );
  repair(
    "--color-on-primary",
    ["color-primary", "color-primary-hover"],
    textTarget,
  );
  repair("--error-text", ["error-bg"], textTarget);
  repair("--notice-text", ["notice-bg"], textTarget);
  colors["--focus-ring"] = colors["--color-primary"];
  repair("--focus-ring", ["surface", "input", "elevated"], controlTarget);
  colors["--color-primary-focus"] = colors["--focus-ring"];
  if (!custom.border)
    repair("--border-strong", ["surface", "input", "elevated"], controlTarget);
  // 普通外框沿用主题原细边框；必要控件状态仍使用校准后的边界色并接受审计。
  colors["--control-border-strong"] = colors["--border-strong"];
  if (!options.moreContrast && !custom.border)
    colors["--border-strong"] = frameBorder;
  for (const status of ["completed", "failed", "approval"])
    repair(`--notification-${status}`, ["surface"], controlTarget);
  const conflicts = auditPaletteColors(colors, {
    enhanced: options.moreContrast,
    pairs: themeContrastPairs,
  }).filter((row) => !row.passes).map((row) =>
    row.foreground === "--control-border-strong"
      ? Object.freeze({ ...row, foreground: "--border-strong" })
      : row,
  );
  return { colors: Object.freeze(colors), conflicts: Object.freeze(conflicts) };
}
const defaults = new Map<string, ReturnType<typeof generate>>();
function defaultPalette(
  base: BuiltInTheme,
  mode: ThemeMode,
  options: ThemeOptions,
) {
  const key = JSON.stringify([
    base,
    mode,
    !!options.moreContrast,
    !!options.reduceTransparency,
  ]);
  let value = defaults.get(key);
  if (!value) {
    value = generate(base, mode, undefined, options);
    if (value.conflicts.length)
      throw new Error(
        `内置主题未通过可读性校验：${base}/${mode}；${value.conflicts.map((row) => `${row.id} ${row.foregroundColor}/${row.backgroundColor} ${row.ratio}/${row.target}`).join("；")}`,
      );
    defaults.set(key, value);
  }
  return value;
}
/** 每次从内置基底解析，不从已着色 DOM 反读；坏变体只临时回退，不改写用户原稿。 */
export function resolveThemePalette(
  palette: AppearancePreferences["palette"],
  mode: ThemeMode,
  options: ThemeOptions = {},
): ThemePalette {
  if (mode !== "light" && mode !== "dark") throw new Error("未知主题模式");
  const custom =
    palette.theme_style === "custom" ? palette.custom_colors : undefined;
  validateOverrides(custom);
  const base =
    palette.theme_style === "custom"
      ? (custom?.base ?? "spool")
      : palette.theme_style;
  builtIn(base);
  const baseline = defaultPalette(base, mode, options);
  const result = custom?.[mode]
    ? generate(base, mode, custom[mode], options)
    : baseline;
  return Object.freeze({
    colors: result.conflicts.length ? baseline.colors : result.colors,
    conflicts: result.conflicts,
    fallback: result.conflicts.length > 0,
    base,
    mode,
  });
}
/** 草稿提交前同时检查亮暗变体；不把运行时回退当成用户覆盖已合格。 */
export function validateThemePalette(
  palette: AppearancePreferences["palette"],
  options: ThemeOptions = {},
) {
  return Object.freeze(
    (["light", "dark"] as const).map((mode) =>
      resolveThemePalette(palette, mode, options),
    ),
  );
}
