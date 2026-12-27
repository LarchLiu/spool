package com.cloudgeek.spool.android;

import java.util.ArrayList;
import java.util.List;
import java.util.Locale;

/** IUI 局部派生：保留状态色相，复用正式主题的混色、可读性与明度搜索。 */
final class NativeIUIPalette {
    private static final List<String> TONES = List.of("info", "success", "warning", "danger");
    private static final int[] LIGHT = {0xff1d4ed8, 0xff11652d, 0xff92400e, 0xffb91c1c};
    private static final int[] DARK = {0xff60a5fa, 0xff4ade80, 0xfffbbf24, 0xfffda4af};
    final WebPalette source;
    final boolean dark, moreContrast;
    private final int[] foreground = new int[4], soft = new int[4];

    NativeIUIPalette(NativeAppearanceSnapshot snapshot) {
        source = snapshot.palette; dark = snapshot.dark; moreContrast = snapshot.moreContrast;
        double target = moreContrast ? NativePaletteRules.enhancedTextContrast : NativePaletteRules.minimumTextContrast;
        int[] seeds = dark ? DARK : LIGHT;
        for (double amount : new double[] {1, .5, 0}) {
            double tint = (dark ? .12 : .08) * amount;
            List<String> backgrounds = new ArrayList<>(List.of(hex(source.surface), hex(source.elevated), hex(source.input)));
            boolean neutralReadable = true;
            for (int i = 0; i < soft.length; i++) {
                soft[i] = color(NativePaletteColor.mixColor(hex(source.elevated), hex(seeds[i]), tint));
                backgrounds.add(hex(soft[i]));
                neutralReadable &= readable(hex(source.text), List.of(hex(soft[i])), target)
                        && readable(hex(source.muted), List.of(hex(soft[i])), target);
            }
            boolean tonesReadable = true;
            for (int i = 0; i < foreground.length; i++) {
                String ink = NativeThemePalette.readableAcross(hex(seeds[i]), backgrounds, target);
                boolean valid = readable(ink, backgrounds, target);
                foreground[i] = valid ? color(ink) : source.text;
                tonesReadable &= valid;
            }
            // 装饰浅底只能让步；不改用户中性墨色，也不降低正文目标。
            if (neutralReadable && tonesReadable || amount == 0) break;
        }
    }
    int foreground(String tone) { int index = TONES.indexOf(tone); return index < 0 ? source.text : foreground[index]; }
    int soft(String tone) { int index = TONES.indexOf(tone); return index < 0 ? source.elevated : soft[index]; }
    private static boolean readable(String ink, List<String> backgrounds, double target) {
        for (String background : backgrounds) if (NativePaletteColor.contrastRatio(ink, background) < target) return false;
        return true;
    }
    private static String hex(int color) { return String.format(Locale.ROOT, "#%06X", color & 0xffffff); }
    private static int color(String color) { return 0xff000000 | Integer.parseInt(color.substring(1), 16); }
}
