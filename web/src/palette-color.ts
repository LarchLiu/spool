import { paletteRules } from "./generated/palette";

export const ALGORITHM_VERSION = paletteRules.algorithmVersion;

export type Rgba = readonly [number, number, number, number];
type Triple = readonly [number, number, number];

function finite(value: number): void {
  if (!Number.isFinite(value)) throw new Error("颜色分量必须是有限数值");
}

function clamp(value: number): number {
  return Math.max(0, Math.min(1, value));
}

/** 严格按 CSS 的 RGB 或 RGBA 顺序解析，不接受 ARGB；返回非预乘 sRGB。 */
export function parseColor(value: string): Rgba {
  if (
    typeof value !== "string" ||
    !/^#(?:[\da-f]{3}|[\da-f]{4}|[\da-f]{6}|[\da-f]{8})(?![\s\S])/i.test(value)
  ) {
    throw new Error("颜色必须是 #RGB、#RGBA、#RRGGBB 或 #RRGGBBAA");
  }
  const hex =
    value.length <= 5
      ? [...value.slice(1)].map((char) => char + char).join("")
      : value.slice(1);
  return [
    parseInt(hex.slice(0, 2), 16) / 255,
    parseInt(hex.slice(2, 4), 16) / 255,
    parseInt(hex.slice(4, 6), 16) / 255,
    hex.length === 8 ? parseInt(hex.slice(6, 8), 16) / 255 : 1,
  ];
}

/** 钳制有限的 RGB(A) 分量，按半入规则量化；量化后完全不透明时省略 alpha。 */
export function formatColor(color: readonly number[]): string {
  if (!Array.isArray(color) || (color.length !== 3 && color.length !== 4)) {
    throw new Error("颜色必须包含三个或四个分量");
  }
  const bytes = [];
  for (let index = 0; index < color.length; index++) {
    finite(color[index]);
    bytes.push(Math.floor(clamp(color[index]) * 255 + 0.5));
  }
  if (bytes.length === 4 && bytes[3] === 255) bytes.pop();
  return (
    "#" +
    bytes
      .map((value) => value.toString(16).padStart(2, "0"))
      .join("")
      .toUpperCase()
  );
}

/** 内部浮点通道入口：输入为已解析的非预乘 sRGB，不做中间量化。 */
export function compositeChannels(foreground: Rgba, background: Rgba): Rgba {
  const remaining = background[3] * (1 - foreground[3]);
  const alpha = foreground[3] + remaining;
  if (alpha === 0) return [0, 0, 0, 0];
  return [
    (foreground[0] * foreground[3] + background[0] * remaining) / alpha,
    (foreground[1] * foreground[3] + background[1] * remaining) / alpha,
    (foreground[2] * foreground[3] + background[2] * remaining) / alpha,
    alpha,
  ];
}

/** 在编码后的 sRGB 中执行非预乘 source-over；透明背景不能当作黑底。 */
export function compositeColor(foreground: string, background: string): string {
  return formatColor(
    compositeChannels(parseColor(foreground), parseColor(background)),
  );
}

function linearize(value: number): number {
  return value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4;
}

function luminance(color: Rgba): number {
  return (
    0.2126 * linearize(color[0]) +
    0.7152 * linearize(color[1]) +
    0.0722 * linearize(color[2])
  );
}

/** 先以完整精度合成前景，再计算 WCAG 对比度；传入的最终背景必须不透明。 */
export function contrastRatio(fg: string, bg: string): number {
  return contrastRatioChannels(parseColor(fg), parseColor(bg));
}

/** 内部浮点通道入口：保留表达式与背景合成的完整精度。 */
export function contrastRatioChannels(
  foreground: Rgba,
  background: Rgba,
): number {
  if (background[3] !== 1) throw new Error("计算对比度需要不透明的背景");
  const first = luminance(compositeChannels(foreground, background)),
    second = luminance(background);
  return (Math.max(first, second) + 0.05) / (Math.min(first, second) + 0.05);
}

/** 使用 Ottosson 的 D65 OKLab 矩阵；忽略 alpha，不先与黑底合成。 */
export function srgbToOklch(hex: string): Triple {
  const color = parseColor(hex);
  const r = linearize(color[0]),
    g = linearize(color[1]),
    b = linearize(color[2]);
  const l = Math.cbrt(0.4122214708 * r + 0.5363325363 * g + 0.0514459929 * b);
  const m = Math.cbrt(0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b);
  const s = Math.cbrt(0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b);
  const lightness = 0.2104542553 * l + 0.793617785 * m - 0.0040720468 * s;
  const a = 1.9779984951 * l - 2.428592205 * m + 0.4505937099 * s;
  const labB = 0.0259040371 * l + 0.7827717662 * m - 0.808675766 * s;
  const chroma = Math.hypot(a, labB);
  const hue =
    chroma < paletteRules.neutralChromaEpsilon
      ? 0
      : ((((Math.atan2(labB, a) * 180) / Math.PI) % 360) + 360) % 360;
  return [lightness, chroma, hue];
}

function oklchToLinear(lightness: number, chroma: number, hue: number): Triple {
  const a = chroma * Math.cos(hue),
    b = chroma * Math.sin(hue);
  const l = (lightness + 0.3963377774 * a + 0.2158037573 * b) ** 3;
  const m = (lightness - 0.1055613458 * a - 0.0638541728 * b) ** 3;
  const s = (lightness - 0.0894841775 * a - 1.291485548 * b) ** 3;
  return [
    4.0767416621 * l - 3.3077115913 * m + 0.2309699292 * s,
    -1.2684380046 * l + 2.6097574011 * m - 0.3413193965 * s,
    -0.0041960863 * l - 0.7034186147 * m + 1.707614701 * s,
  ];
}

function inGamut(color: Triple): boolean {
  return color.every(
    (value) => Number.isFinite(value) && value >= 0 && value <= 1,
  );
}

function encode(value: number): number {
  return value <= 0.0031308
    ? 12.92 * value
    : 1.055 * value ** (1 / 2.4) - 0.055;
}

/** 保持钳制后的 L 与色相，通过固定次数的色域二分搜索降低非负色度 C。 */
export function oklchToSrgb(L: number, C: number, h: number): string {
  finite(L);
  finite(C);
  finite(h);
  if (C < 0) throw new Error("色度必须非负");
  const lightness = clamp(L),
    hue = ((((h % 360) + 360) % 360) * Math.PI) / 180;
  // 明度取两个端点时，sRGB 色域内只有对应的中性色。
  if (lightness === 0 || lightness === 1)
    return lightness === 0 ? "#000000" : "#FFFFFF";
  // sRGB 的 OKLCH 色度始终小于 1；先限制搜索上界，避免有限的大 C 耗尽二分精度。
  const chroma = Math.min(C, 1);
  let color = oklchToLinear(lightness, chroma, hue);
  if (!inGamut(color)) {
    let low = 0,
      high = chroma;
    color = oklchToLinear(lightness, 0, hue);
    for (
      let iteration = 0;
      iteration < paletteRules.gamutSearchIterations;
      iteration++
    ) {
      const middle = low + (high - low) / 2;
      const candidate = oklchToLinear(lightness, middle, hue);
      if (inGamut(candidate)) {
        low = middle;
        color = candidate;
      } else high = middle;
    }
  }
  return formatColor(color.map(encode));
}

/** 对照 CSS color-mix(in srgb)：weight 是第二种颜色的占比，0 取 first，1 取 second。
 * 有限权重钳制到 [0, 1]；编码后的 sRGB 通道按预乘 alpha 插值。
 */
export function mixColor(
  first: string,
  second: string,
  weight: number,
): string {
  return formatColor(
    mixChannels(parseColor(first), parseColor(second), weight),
  );
}

/** 内部浮点通道入口：嵌套 CSS 混色在最后展示时才量化。 */
export function mixChannels(a: Rgba, b: Rgba, weight: number): Rgba {
  finite(weight);
  const secondWeight = clamp(weight),
    firstWeight = 1 - secondWeight;
  const alpha = a[3] * firstWeight + b[3] * secondWeight;
  if (alpha === 0) return [0, 0, 0, 0];
  return [
    (a[0] * a[3] * firstWeight + b[0] * b[3] * secondWeight) / alpha,
    (a[1] * a[3] * firstWeight + b[1] * b[3] * secondWeight) / alpha,
    (a[2] * a[3] * firstWeight + b[2] * b[3] * secondWeight) / alpha,
    alpha,
  ];
}
