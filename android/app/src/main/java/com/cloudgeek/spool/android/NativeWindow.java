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
        return barAppearance(palette.surface, palette.surface);
    }
    private static int barAppearance(int status, int navigation) {
        return (lightBar(status) ? View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR : 0)
                | (lightBar(navigation) ? View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR : 0);
    }
    private static boolean lightBar(int background) {
        String surface = String.format(java.util.Locale.ROOT, "#%06X", background & 0xffffff);
        return NativePaletteColor.contrastRatio("#000000", surface) >= NativePaletteColor.contrastRatio("#FFFFFF", surface);
    }
    static void palette(android.view.Window window, WebPalette palette) {
        palette(window, palette, palette.surface, null);
    }
    /** 异色系统栏复用原安全区，不改 inset、IME 或全屏布局。 */
    static void palette(android.view.Window window, WebPalette palette, int navigation, View insetContent) {
        window.setStatusBarColor(palette.surface); window.setNavigationBarColor(navigation);
        View decor = window.getDecorView();
        // Android 15 强制透明系统栏；安全区后方必须分别绘制真实底色。
        android.graphics.drawable.Drawable background = decor.getBackground();
        if (background instanceof BarBackground && ((BarBackground) background).content == insetContent) {
            ((BarBackground) background).colors(palette.surface, navigation);
        } else if (insetContent != null) {
            window.setBackgroundDrawable(new BarBackground(insetContent, palette.surface, navigation));
        } else if (background instanceof android.graphics.drawable.ColorDrawable) {
            ((android.graphics.drawable.ColorDrawable) background.mutate()).setColor(palette.surface);
        } else window.setBackgroundDrawable(new android.graphics.drawable.ColorDrawable(palette.surface));
        if (insetContent != null) {
            android.graphics.drawable.Drawable contentBackground = insetContent.getBackground();
            if (contentBackground instanceof BarBackground) ((BarBackground) contentBackground).colors(palette.surface, navigation);
            else insetContent.setBackground(new BarBackground(insetContent, palette.surface, navigation));
        }
        int light = View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR | View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR;
        int flags = decor.getSystemUiVisibility(), next = (flags & ~light) | barAppearance(palette.surface, navigation);
        if (flags != next) decor.setSystemUiVisibility(next);
    }
    private static final class BarBackground extends android.graphics.drawable.ColorDrawable {
        final View content;
        private int status;
        private final android.graphics.Paint paint = new android.graphics.Paint();
        BarBackground(View content, int status, int navigation) {
            super(navigation); this.content = content; this.status = status;
        }
        void colors(int status, int navigation) { this.status = status; setColor(navigation); invalidateSelf(); }
        @Override public void draw(android.graphics.Canvas canvas) {
            super.draw(canvas);
            android.graphics.Rect bounds = getBounds();
            paint.setColor(status);
            canvas.drawRect(bounds.left, bounds.top, bounds.right,
                    Math.min(bounds.bottom, bounds.top + content.getPaddingTop()), paint);
        }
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
