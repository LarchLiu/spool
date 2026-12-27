package com.cloudgeek.spool.android;

/** 从 ui/chart-palette.json 生成；独立分类身份，不随 UI accent 改变。 */
final class NativeIUIChartPalette {
    static final int COUNT = 8;
    private static final int[] LIGHT = {0xff257de0, 0xfff47230, 0xff00b894, 0xfff2a600, 0xffee7fac, 0xff008a17, 0xff6a4ce2, 0xffec4647};
    private static final int[] DARK = {0xff338ced, 0xffe76624, 0xff00a888, 0xffd28e05, 0xffe24d8b, 0xff0aac23, 0xff9887ef, 0xffeb6263};
    static int color(boolean dark, int slot) { return (dark ? DARK : LIGHT)[slot]; }
}
