package com.cloudgeek.spool.android;

/** 从 Web people-chat sRGB 混色生成；运行时使用有效色板，不缓存经典亮暗值。 */
final class NativePeoplePalette {
    final int selection;
    final int own;
    final int border;
    NativePeoplePalette(boolean dark) {
        this(new WebPalette(dark));
    }
    NativePeoplePalette(WebPalette palette) {
        this(palette, false);
    }
    NativePeoplePalette(NativeAppearanceSnapshot snapshot) {
        this(snapshot.palette, snapshot.moreContrast);
    }
    private NativePeoplePalette(WebPalette palette, boolean moreContrast) {
        double target = moreContrast ? NativePaletteRules.enhancedTextContrast : NativePaletteRules.minimumTextContrast;
        selection = mix(palette, 0.09, palette.primary, target);
        own = mix(palette, 0.11, palette.text, target);
        border = (palette.primary & 0x00ffffff) | 0x2e000000;
    }
    private static String hex(int color) {
        return String.format(java.util.Locale.ROOT, "#%06X", color & 0xffffff);
    }
    private static int mix(WebPalette palette, double amount, int ink, double target) {
        for (double factor : new double[] {1, 0.5}) {
            String background = NativePaletteColor.mixColor(hex(palette.elevated), hex(palette.primary), amount * factor);
            if (NativePaletteColor.contrastRatio(hex(ink), background) >= target)
                return 0xff000000 | (int) Long.parseLong(background.substring(1), 16);
        }
        return palette.elevated;
    }
}
