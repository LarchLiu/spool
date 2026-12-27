import { paletteRules } from "./generated/palette";
import {
  compositeChannels,
  contrastRatioChannels,
  formatColor,
  mixChannels,
  oklchToSrgb,
  parseColor,
  srgbToOklch,
  type Rgba,
} from "./palette-color";

export type PaletteContrastPair = Readonly<{
  id: string;
  foreground: string;
  background: string;
  kind: "text" | "control";
}>;

// 只登记必要信息与控件；分隔线、阴影和禁用状态不冒充普通文字对比度。
const surfaces = [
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
export const paletteContrastPairs: readonly PaletteContrastPair[] =
  Object.freeze([
    ...["text", "muted"].flatMap((ink) =>
      surfaces.map((background) =>
        Object.freeze({
          id: `${ink}.${background}`,
          foreground: `--${ink}`,
          background: `--${background}`,
          kind: "text" as const,
        }),
      ),
    ),
    ...["surface", "sidebar", "elevated", "selected", "hover"].map(
      (background) =>
        Object.freeze({
          id: `link.${background}`,
          foreground: "--color-primary",
          background: `--${background}`,
          kind: "text" as const,
        }),
    ),
    ...["color-primary", "color-primary-hover"].map((background) =>
      Object.freeze({
        id: `action.${background}`,
        foreground: "--color-on-primary",
        background: `--${background}`,
        kind: "text" as const,
      }),
    ),
    {
      id: "error.message",
      foreground: "--error-text",
      background: "--error-bg",
      kind: "text",
    },
    {
      id: "notice.message",
      foreground: "--notice-text",
      background: "--notice-bg",
      kind: "text",
    },
    ...["surface", "input", "elevated"].map((background) =>
      Object.freeze({
        id: `focus.${background}`,
        foreground: "--focus-ring",
        background: `--${background}`,
        kind: "control" as const,
      }),
    ),
    ...["completed", "failed", "approval"].map((status) =>
      Object.freeze({
        id: `notification.${status}`,
        foreground: `--notification-${status}`,
        background: "--surface",
        kind: "control" as const,
      }),
    ),
  ]);

/** 只解析生成色板允许的声明式表达式，不运行 CSS、URL 或脚本。 */
export function resolvePaletteColors(source: Readonly<Record<string, string>>) {
  return Object.freeze(
    Object.fromEntries(
      Object.entries(resolvePaletteChannels(source)).map(([name, color]) => [
        name,
        formatColor(color),
      ]),
    ),
  );
}

function resolvePaletteChannels(source: Readonly<Record<string, string>>) {
  const resolved: Record<string, Rgba> = {};
  const visiting = new Set<string>();
  const resolve = (name: string): Rgba => {
    if (Object.hasOwn(resolved, name)) return resolved[name];
    if (!Object.hasOwn(source, name)) throw new Error(`未知颜色引用：${name}`);
    if (visiting.has(name)) throw new Error(`循环颜色引用：${name}`);
    visiting.add(name);
    const value = source[name].trim();
    let color: Rgba;
    if (/^#[0-9a-f]{3,8}$/i.test(value)) color = parseColor(value);
    else {
      const reference = value.match(/^var\(\s*(--[a-z][a-z0-9-]*)\s*\)$/);
      const mix = value.match(
        /^color-mix\(\s*in\s+srgb\s*,\s*var\(\s*(--[a-z][a-z0-9-]*)\s*\)\s+(\d+(?:\.\d+)?)%\s*,\s*var\(\s*(--[a-z][a-z0-9-]*)\s*\)\s*\)$/,
      );
      if (reference) color = resolve(reference[1]);
      else if (mix && Number(mix[2]) <= 100)
        color = mixChannels(
          resolve(mix[1]),
          resolve(mix[3]),
          1 - Number(mix[2]) / 100,
        );
      else throw new Error(`不支持的颜色表达式：${name}`);
    }
    visiting.delete(name);
    return (resolved[name] = Object.freeze(color));
  };
  for (const name of Object.keys(source)) resolve(name);
  return Object.freeze(resolved);
}

/** 只返回建议，不修改覆盖或提交；同背景无可行前景时返回 null。 */
export function suggestReadableForeground(
  foreground: string,
  background: string,
  target: number,
): string | null {
  return suggestReadableForegroundAgainst(
    foreground,
    parseColor(background),
    target,
  );
}

function suggestReadableForegroundAgainst(
  foreground: string,
  background: Rgba,
  target: number,
): string | null {
  if (!Number.isFinite(target) || target < 1 || target > 21)
    throw new Error("非法对比度目标");
  const contrast = (color: string) =>
    contrastRatioChannels(parseColor(color), background);
  if (contrast(foreground) >= target) return foreground;
  const [lightness, chroma, hue] = srgbToOklch(foreground);
  const candidates: { color: string; distance: number }[] = [];
  for (const endpoint of [0, 1]) {
    let outside = lightness,
      inside = endpoint;
    let color = oklchToSrgb(inside, chroma, hue);
    if (contrast(color) < target) continue;
    for (let index = 0; index < paletteRules.gamutSearchIterations; index++) {
      const midpoint = (outside + inside) / 2;
      const candidate = oklchToSrgb(midpoint, chroma, hue);
      if (contrast(candidate) >= target) {
        inside = midpoint;
        color = candidate;
      } else outside = midpoint;
    }
    candidates.push({ color, distance: Math.abs(inside - lightness) });
  }
  candidates.sort((first, second) => first.distance - second.distance);
  return candidates[0]?.color ?? null;
}

export function auditPaletteColors(
  source: Readonly<Record<string, string>>,
  options: { enhanced?: boolean; pairs?: readonly PaletteContrastPair[] } = {},
) {
  const colors = resolvePaletteChannels(source);
  const surface = colors["--surface"];
  if (!surface || surface[3] !== 1)
    throw new Error("审计必须有不透明的页面背景");
  return Object.freeze(
    (options.pairs ?? paletteContrastPairs).map((pair) => {
      const foreground = colors[pair.foreground],
        background = colors[pair.background];
      if (!foreground || !background)
        throw new Error(`审计引用缺失：${pair.id}`);
      const composedBackground = compositeChannels(background, surface);
      const target =
        pair.kind === "control"
          ? paletteRules.minimumControlContrast
          : options.enhanced
            ? paletteRules.enhancedTextContrast
            : paletteRules.minimumTextContrast;
      const ratio = contrastRatioChannels(foreground, composedBackground);
      const passes = ratio >= target;
      return Object.freeze({
        ...pair,
        foregroundColor: formatColor(foreground),
        backgroundColor: formatColor(background),
        composedBackground: formatColor(composedBackground),
        composedForeground: formatColor(
          compositeChannels(foreground, composedBackground),
        ),
        ratio,
        target,
        passes,
        suggestion: passes
          ? null
          : suggestReadableForegroundAgainst(
              formatColor(foreground),
              composedBackground,
              target,
            ),
      });
    }),
  );
}
