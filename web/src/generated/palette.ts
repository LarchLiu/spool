// 由 tools/generate-design-tokens.mjs 生成，请修改 ui/design-tokens.json，不要手工编辑。
function freeze<T>(value: T): T {
  if (value && typeof value === "object") {
    Object.values(value).forEach(freeze);
    Object.freeze(value);
  }
  return value;
}
// Values remain CSS expressions: inherited aliases/mixes resolve in their active theme.
export const classicPalette = freeze({
  "light": {
    "--text": "#30332e",
    "--muted": "#858981",
    "--subtle": "#a0a599",
    "--line": "#e5e6e0",
    "--green": "#304e3b",
    "--color-primary": "#b74e2d",
    "--color-primary-hover": "#963e25",
    "--color-on-primary": "#fff",
    "--color-primary-focus": "color-mix(in srgb, var(--color-primary) 74%, var(--surface))",
    "--surface": "#fff",
    "--sidebar": "#f5f5f2",
    "--elevated": "#fff",
    "--soft": "#f0f1eb",
    "--hover": "#e9eae5",
    "--control-hover": "#dce0d5",
    "--control-active": "#d0d7c8",
    "--focus-ring": "var(--color-primary-focus)",
    "--selected": "#e2e3dd",
    "--input": "#fafbf7",
    "--header": "#ffffffd9",
    "--atmosphere": "#f8f9f5",
    "--border-strong": "#daddd3",
    "--shadow": "#18241616",
    "--error-bg": "#fff6ef",
    "--error-border": "#ecd6cb",
    "--error-text": "#a14f32",
    "--notice-bg": "#f6f1df",
    "--notice-text": "#8b7747",
    "--notification-completed": "#21844a",
    "--notification-failed": "#d13e3e",
    "--notification-approval": "#bd650d",
    "--track": "#e5e9e1",
    "--thumb": "#fff"
  },
  "dark": {
    "--text": "#d0d0ce",
    "--muted": "#979795",
    "--subtle": "#777874",
    "--line": "#30302e",
    "--green": "#46725a",
    "--color-primary": "#ca7657",
    "--color-primary-hover": "#d78869",
    "--color-on-primary": "#fff",
    "--color-primary-focus": "color-mix(in srgb, var(--color-primary) 74%, var(--surface))",
    "--surface": "#242423",
    "--sidebar": "#1e1e1e",
    "--elevated": "#2b2b29",
    "--soft": "#30312e",
    "--hover": "#2a2a29",
    "--control-hover": "#3c3e37",
    "--control-active": "#494d41",
    "--focus-ring": "var(--color-primary-focus)",
    "--selected": "#343433",
    "--input": "#272725",
    "--header": "#242423e6",
    "--atmosphere": "#282925",
    "--border-strong": "#41423d",
    "--shadow": "#00000045",
    "--error-bg": "#382b25",
    "--error-border": "#614334",
    "--error-text": "#edac90",
    "--notice-bg": "#393427",
    "--notice-text": "#d2bd8a",
    "--notification-completed": "#6ccc8b",
    "--notification-failed": "#ff8787",
    "--notification-approval": "#ffb45c",
    "--track": "#464a43",
    "--thumb": "#e6e9e2"
  }
} as const);
export const paletteBindings = freeze({
  "text": "--text",
  "muted": "--muted",
  "subtle": "--subtle",
  "line": "--line",
  "green": "--green",
  "primary": "--color-primary",
  "primaryHover": "--color-primary-hover",
  "onPrimary": "--color-on-primary",
  "surface": "--surface",
  "sidebar": "--sidebar",
  "elevated": "--elevated",
  "soft": "--soft",
  "hover": "--hover",
  "controlHover": "--control-hover",
  "controlActive": "--control-active",
  "selected": "--selected",
  "input": "--input",
  "header": "--header",
  "atmosphere": "--atmosphere",
  "borderStrong": "--border-strong",
  "error": "--error-text",
  "errorBg": "--error-bg",
  "errorBorder": "--error-border",
  "noticeBg": "--notice-bg",
  "noticeText": "--notice-text",
  "notificationCompleted": "--notification-completed",
  "notificationFailed": "--notification-failed",
  "notificationApproval": "--notification-approval",
  "shadow": "--shadow",
  "track": "--track",
  "thumb": "--thumb"
} as const);
export const paletteRules = freeze({
  "accentHoverMix": 0.12,
  "accentSelectedMix": 0.1,
  "algorithmVersion": 1,
  "backgroundAtmosphereMix": 0.02,
  "backgroundControlActiveMix": 0.12,
  "backgroundControlHoverMix": 0.08,
  "backgroundElevatedMix": 0,
  "backgroundHoverMix": 0.06,
  "backgroundInputMix": 0.015,
  "backgroundSelectedMix": 0.08,
  "backgroundSidebarMix": 0.035,
  "backgroundSoftMix": 0.04,
  "enhancedTextContrast": 7,
  "gamutSearchIterations": 20,
  "headerAlphaDark": 0.9,
  "headerAlphaLight": 0.85,
  "minimumControlContrast": 3,
  "minimumLargeTextContrast": 3,
  "minimumTextContrast": 4.5,
  "neutralChromaEpsilon": 1e-7
} as const);
// System dark intentionally changes only these root properties, not all dark tokens.
export const classicPaletteRules = freeze({
  "dark": {
    "color-scheme": "dark"
  },
  "light": {
    "background": "var(--surface)",
    "color": "var(--text)",
    "color-scheme": "light"
  },
  "systemDark": {
    "background": "#242423",
    "color": "#d0d0ce",
    "color-scheme": "dark"
  }
} as const);
export type PaletteVariable = keyof typeof classicPalette.light;
export type PaletteMode = keyof typeof classicPalette;
export type PaletteBinding = keyof typeof paletteBindings;
export type ClassicPalette = Readonly<Record<PaletteMode, Readonly<Record<PaletteVariable, string>>>>;
