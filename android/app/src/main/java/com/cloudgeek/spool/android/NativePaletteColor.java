package com.cloudgeek.spool.android;

/** 与 palette-color.ts 保持一致的纯颜色数学，无需 Android 运行时。 */
public final class NativePaletteColor {
    public static final int ALGORITHM_VERSION = NativePaletteRules.algorithmVersion;
    private static final char[] HEX = "0123456789ABCDEF".toCharArray();

    private NativePaletteColor() {}

    private static void finite(double value) {
        if (!Double.isFinite(value)) throw new IllegalArgumentException("颜色分量必须是有限数值");
    }

    private static double clamp(double value) {
        return Math.max(0, Math.min(1, value));
    }

    /** 严格按 CSS 的 RGB 或 RGBA 顺序解析，不接受 ARGB；返回非预乘 sRGB。 */
    public static double[] parseColor(String value) {
        if (value == null || !value.matches("#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})")) {
            throw new IllegalArgumentException("颜色必须是 #RGB、#RGBA、#RRGGBB 或 #RRGGBBAA");
        }
        boolean shortHex = value.length() <= 5;
        int count = shortHex ? value.length() - 1 : (value.length() - 1) / 2;
        double[] result = {0, 0, 0, 1};
        for (int index = 0; index < count; index++) {
            int start = 1 + index * (shortHex ? 1 : 2);
            int channel = Integer.parseInt(value.substring(start, start + (shortHex ? 1 : 2)), 16);
            result[index] = (shortHex ? channel * 17 : channel) / 255.0;
        }
        return result;
    }

    /** 钳制有限的 RGB(A) 分量，按半入规则量化；量化后完全不透明时省略 alpha。 */
    public static String formatColor(double[] color) {
        if (color == null || (color.length != 3 && color.length != 4)) {
            throw new IllegalArgumentException("颜色必须包含三个或四个分量");
        }
        int[] bytes = new int[color.length];
        for (int index = 0; index < color.length; index++) {
            finite(color[index]);
            bytes[index] = (int) Math.floor(clamp(color[index]) * 255 + 0.5);
        }
        int count = bytes.length == 4 && bytes[3] == 255 ? 3 : bytes.length;
        StringBuilder result = new StringBuilder("#");
        for (int index = 0; index < count; index++) result.append(HEX[bytes[index] >> 4]).append(HEX[bytes[index] & 15]);
        return result.toString();
    }

    private static double[] composite(double[] foreground, double[] background) {
        double remaining = background[3] * (1 - foreground[3]);
        double alpha = foreground[3] + remaining;
        if (alpha == 0) return new double[] {0, 0, 0, 0};
        return new double[] {(foreground[0] * foreground[3] + background[0] * remaining) / alpha,
                (foreground[1] * foreground[3] + background[1] * remaining) / alpha,
                (foreground[2] * foreground[3] + background[2] * remaining) / alpha, alpha};
    }

    /** 在编码后的 sRGB 中执行非预乘 source-over；透明背景不能当作黑底。 */
    public static String compositeColor(String foreground, String background) {
        return formatColor(composite(parseColor(foreground), parseColor(background)));
    }

    private static double linearize(double value) {
        return value <= 0.04045 ? value / 12.92 : Math.pow((value + 0.055) / 1.055, 2.4);
    }

    private static double luminance(double[] color) {
        return 0.2126 * linearize(color[0]) + 0.7152 * linearize(color[1]) + 0.0722 * linearize(color[2]);
    }

    /** 先以完整精度合成前景，再计算 WCAG 对比度；传入的最终背景必须不透明。 */
    public static double contrastRatio(String fg, String bg) {
        double[] foreground = parseColor(fg), background = parseColor(bg);
        if (background[3] != 1) throw new IllegalArgumentException("计算对比度需要不透明的背景");
        double first = luminance(composite(foreground, background)), second = luminance(background);
        return (Math.max(first, second) + 0.05) / (Math.min(first, second) + 0.05);
    }

    /** 使用 Ottosson 的 D65 OKLab 矩阵；忽略 alpha，不先与黑底合成。 */
    public static double[] srgbToOklch(String hex) {
        double[] color = parseColor(hex);
        double r = linearize(color[0]), g = linearize(color[1]), b = linearize(color[2]);
        double l = Math.cbrt(0.4122214708 * r + 0.5363325363 * g + 0.0514459929 * b);
        double m = Math.cbrt(0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b);
        double s = Math.cbrt(0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b);
        double lightness = 0.2104542553 * l + 0.7936177850 * m - 0.0040720468 * s;
        double a = 1.9779984951 * l - 2.4285922050 * m + 0.4505937099 * s;
        double labB = 0.0259040371 * l + 0.7827717662 * m - 0.8086757660 * s;
        double chroma = Math.hypot(a, labB);
        double hue = chroma < NativePaletteRules.neutralChromaEpsilon ? 0 : ((Math.atan2(labB, a) * 180 / Math.PI) % 360 + 360) % 360;
        return new double[] {lightness, chroma, hue};
    }

    private static double[] oklchToLinear(double lightness, double chroma, double hue) {
        double a = chroma * Math.cos(hue), b = chroma * Math.sin(hue);
        double l = Math.pow(lightness + 0.3963377774 * a + 0.2158037573 * b, 3);
        double m = Math.pow(lightness - 0.1055613458 * a - 0.0638541728 * b, 3);
        double s = Math.pow(lightness - 0.0894841775 * a - 1.2914855480 * b, 3);
        return new double[] {4.0767416621 * l - 3.3077115913 * m + 0.2309699292 * s,
                -1.2684380046 * l + 2.6097574011 * m - 0.3413193965 * s,
                -0.0041960863 * l - 0.7034186147 * m + 1.7076147010 * s};
    }

    private static boolean inGamut(double[] color) {
        for (double value : color) if (!Double.isFinite(value) || value < 0 || value > 1) return false;
        return true;
    }

    private static double encode(double value) {
        return value <= 0.0031308 ? 12.92 * value : 1.055 * Math.pow(value, 1 / 2.4) - 0.055;
    }

    /** 保持钳制后的 L 与色相，通过固定次数的色域二分搜索降低非负色度 C。 */
    public static String oklchToSrgb(double L, double C, double h) {
        finite(L); finite(C); finite(h);
        if (C < 0) throw new IllegalArgumentException("色度必须非负");
        double lightness = clamp(L), hue = ((h % 360 + 360) % 360) * Math.PI / 180;
        // 明度取两个端点时，sRGB 色域内只有对应的中性色。
        if (lightness == 0 || lightness == 1) return lightness == 0 ? "#000000" : "#FFFFFF";
        // sRGB 的 OKLCH 色度始终小于 1；先限制搜索上界，避免有限的大 C 耗尽二分精度。
        double chroma = Math.min(C, 1);
        double[] color = oklchToLinear(lightness, chroma, hue);
        if (!inGamut(color)) {
            double low = 0, high = chroma;
            color = oklchToLinear(lightness, 0, hue);
            for (int iteration = 0; iteration < NativePaletteRules.gamutSearchIterations; iteration++) {
                double middle = low + (high - low) / 2;
                double[] candidate = oklchToLinear(lightness, middle, hue);
                if (inGamut(candidate)) { low = middle; color = candidate; }
                else high = middle;
            }
        }
        return formatColor(new double[] {encode(color[0]), encode(color[1]), encode(color[2])});
    }

    /** 对照 CSS color-mix(in srgb)：weight 是第二种颜色的占比，0 取 first，1 取 second。
     * 有限权重钳制到 [0, 1]；编码后的 sRGB 通道按预乘 alpha 插值。
     */
    public static String mixColor(String first, String second, double weight) {
        double[] a = parseColor(first), b = parseColor(second);
        finite(weight);
        double secondWeight = clamp(weight), firstWeight = 1 - secondWeight;
        double alpha = a[3] * firstWeight + b[3] * secondWeight;
        if (alpha == 0) return "#00000000";
        return formatColor(new double[] {(a[0] * a[3] * firstWeight + b[0] * b[3] * secondWeight) / alpha,
                (a[1] * a[3] * firstWeight + b[1] * b[3] * secondWeight) / alpha,
                (a[2] * a[3] * firstWeight + b[2] * b[3] * secondWeight) / alpha, alpha});
    }
}
