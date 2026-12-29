package com.cloudgeek.spool.android;

/** Generated from Pierre's pinned Web themes and CSS Lab color mixes. */
final class NativeDiffPalette {
    final int bg;
    final int fg;
    final int added;
    final int deleted;
    final int modified;
    final int number;
    final int additionBg;
    final int deletionBg;
    final int additionEmphasis;
    final int deletionEmphasis;
    final int additionGutter;
    final int deletionGutter;
    final int buffer;
    final int separator;
    NativeDiffPalette(boolean dark) { this(dark, null); }
    NativeDiffPalette(boolean dark, WebPalette theme) {
        bg = theme != null ? theme.input : (dark ? 0xff0a0a0a : 0xffffffff);
        fg = theme != null ? theme.text : (dark ? 0xfffafafa : 0xff0a0a0a);
        added = (dark ? 0xff07c480 : 0xff18a46c);
        deleted = (dark ? 0xffff2e3f : 0xffd52c36);
        modified = (dark ? 0xff009fff : 0xff009fff);
        number = theme != null ? theme.muted : (dark ? 0xff9d9d9d : 0xff575757);
        additionBg = theme != null ? mix(bg, added, dark ? .8 : .88) : (dark ? 0xff182d22 : 0xffe7f4ec);
        deletionBg = theme != null ? mix(bg, deleted, dark ? .8 : .88) : (dark ? 0xff381917 : 0xffffe8e4);
        additionEmphasis = theme != null ? androidx.core.graphics.ColorUtils.blendARGB(additionBg, added, dark ? .2f : .15f) : (dark ? 0xff154b35 : 0xffc8e8d9);
        deletionEmphasis = theme != null ? androidx.core.graphics.ColorUtils.blendARGB(deletionBg, deleted, dark ? .2f : .15f) : (dark ? 0xff601d1f : 0xfff9ccca);
        additionGutter = theme != null ? mix(bg, added, dark ? .85 : .91) : (dark ? 0xff16241c : 0xffedf7f1);
        deletionGutter = theme != null ? mix(bg, deleted, dark ? .85 : .91) : (dark ? 0xff2d1714 : 0xffffeeeb);
        buffer = theme != null ? theme.soft : (dark ? 0xff1d1d1d : 0xffe8e8e8);
        separator = theme != null ? theme.soft : (dark ? 0xff2b2b2b : 0xfff3f3f3);
    }
    // CSS Color 4 使用 D50 Lab，而非 Android ColorUtils 的 D65 Lab。
    private static final double[][] RGB_TO_XYZ = {{.4123907992659595,.357584339383878,.1804807884018343},{.2126390058715104,.715168678767756,.0721923153607337},{.0193308187155919,.119194779794626,.9505321522496607}};
    private static final double[][] XYZ_TO_RGB = {{3.2409699419045226,-1.537383177570094,-.4986107602930034},{-.9692436362808796,1.8759675015077202,.0415550574071756},{.0556300796969937,-.2039769588889765,1.0569715142428786}};
    private static final double[][] TO_D50 = {{1.0479298208405488,.0229467933410191,-.0501922295431356},{.0296278156881593,.990434484573249,-.0170738250293851},{-.0092430581525912,.0150551448965779,.7518742814281371}};
    private static final double[][] TO_D65 = {{.9554734527042182,-.0230985368742614,.0632593086610217},{-.0283697069632081,1.0099954580058226,.021041398966943},{.0123140016883199,-.0205076964334779,1.3303659366080753}};
    private static final double[] WHITE = {.3457/.3585,1,(1-.3457-.3585)/.3585};
    private static final double EPSILON = 216.0/24389, KAPPA = 24389.0/27;
    private static double[] multiply(double[][] matrix, double[] vector) {
        double[] result = new double[3];
        for (int row = 0; row < 3; row++) for (int col = 0; col < 3; col++) result[row] += matrix[row][col] * vector[col];
        return result;
    }
    private static double[] lab(int color) {
        double[] rgb = {((color >> 16) & 255)/255.0, ((color >> 8) & 255)/255.0, (color & 255)/255.0};
        for (int i = 0; i < 3; i++) rgb[i] = rgb[i] <= .04045 ? rgb[i]/12.92 : Math.pow((rgb[i]+.055)/1.055, 2.4);
        double[] f = multiply(TO_D50, multiply(RGB_TO_XYZ, rgb));
        for (int i = 0; i < 3; i++) { double value = f[i]/WHITE[i]; f[i] = value > EPSILON ? Math.cbrt(value) : (KAPPA*value+16)/116; }
        return new double[] {116*f[1]-16,500*(f[0]-f[1]),200*(f[1]-f[2])};
    }
    private static int mix(int first, int second, double firstWeight) {
        double[] a = lab(first), b = lab(second);
        for (int i = 0; i < 3; i++) a[i] = a[i]*firstWeight+b[i]*(1-firstWeight);
        double y = (a[0]+16)/116;
        double[] xyz = {y+a[1]/500,y,y-a[2]/200};
        for (int i = 0; i < 3; i++) { double cube = Math.pow(xyz[i],3); xyz[i] = (cube > EPSILON ? cube : (116*xyz[i]-16)/KAPPA)*WHITE[i]; }
        double[] rgb = multiply(XYZ_TO_RGB, multiply(TO_D65, xyz));
        int color = 0xff000000;
        for (int i = 0; i < 3; i++) { double value = rgb[i] <= .0031308 ? 12.92*rgb[i] : 1.055*Math.pow(rgb[i],1.0/2.4)-.055;
            color |= (int)Math.round(Math.max(0,Math.min(1,value))*255) << (16-8*i); }
        return color;
    }
}
