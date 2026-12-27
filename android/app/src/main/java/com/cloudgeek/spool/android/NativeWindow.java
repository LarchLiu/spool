package com.cloudgeek.spool.android;

import android.app.Activity;
import android.os.Build;
import android.view.View;
import android.view.WindowInsets;
import android.widget.FrameLayout;

/** Shared production window shell: content remains clear of system bars and the live IME. */
final class NativeWindow {
    /** 系统栏墨色依据最终页面底色，不把明暗模式等同于用户自定义颜色的亮度。 */
    static int barAppearance(WebPalette palette) {
        String surface = String.format(java.util.Locale.ROOT, "#%06X", palette.surface & 0xffffff);
        return NativePaletteColor.contrastRatio("#000000", surface) >= NativePaletteColor.contrastRatio("#FFFFFF", surface)
                ? View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR | View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR : 0;
    }
    static void palette(android.view.Window window, WebPalette palette) {
        window.setStatusBarColor(palette.surface); window.setNavigationBarColor(palette.surface);
        View decor = window.getDecorView();
        // Android 15 强制透明系统栏；带安全区 padding 的窗口也必须有相同底色。
        android.graphics.drawable.Drawable background = decor.getBackground();
        if (background instanceof android.graphics.drawable.ColorDrawable) {
            ((android.graphics.drawable.ColorDrawable) background.mutate()).setColor(palette.surface);
        } else window.setBackgroundDrawable(new android.graphics.drawable.ColorDrawable(palette.surface));
        int light = View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR | View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR;
        int flags = decor.getSystemUiVisibility(), next = (flags & ~light) | barAppearance(palette);
        if (flags != next) decor.setSystemUiVisibility(next);
    }
    static FrameLayout content(Activity activity, NativeUi ui) {
        palette(activity.getWindow(), ui.currentPalette());
        if (Build.VERSION.SDK_INT >= 30) activity.getWindow().setDecorFitsSystemWindows(false);
        FrameLayout root = new FrameLayout(activity);
        root.setBackgroundColor(ui.surface);
        root.setOnApplyWindowInsetsListener((view, insets) -> {
            if (Build.VERSION.SDK_INT >= 30) {
                android.graphics.Insets bars = insets.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.ime() | WindowInsets.Type.displayCutout());
                view.setPadding(bars.left, bars.top, bars.right, bars.bottom);
            } else {
                int left = insets.getSystemWindowInsetLeft(), top = insets.getSystemWindowInsetTop();
                int right = insets.getSystemWindowInsetRight(), bottom = insets.getSystemWindowInsetBottom();
                if (Build.VERSION.SDK_INT >= 28 && insets.getDisplayCutout() != null) {
                    android.view.DisplayCutout cutout = insets.getDisplayCutout();
                    left = Math.max(left, cutout.getSafeInsetLeft()); top = Math.max(top, cutout.getSafeInsetTop());
                    right = Math.max(right, cutout.getSafeInsetRight()); bottom = Math.max(bottom, cutout.getSafeInsetBottom());
                }
                view.setPadding(left, top, right, bottom);
            }
            return insets;
        });
        return root;
    }
}
