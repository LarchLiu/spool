package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.graphics.Color;
import android.graphics.drawable.AdaptiveIconDrawable;
import android.graphics.drawable.Drawable;
import android.os.Build;
import java.io.OutputStream;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
public class NativeLauncherIconTest {
    @Test public void launcherKeepsTheAdaptiveLogoAndOffersAThemedMaskOnSupportedAndroid() throws Exception {
        Drawable drawable = RuntimeEnvironment.getApplication().getDrawable(R.mipmap.ic_spool);
        assertTrue(drawable instanceof AdaptiveIconDrawable);
        AdaptiveIconDrawable icon = (AdaptiveIconDrawable) drawable;
        assertNotNull(icon.getBackground()); assertNotNull(icon.getForeground());
        render(icon, "launcher-api" + Build.VERSION.SDK_INT + ".png");
        if (Build.VERSION.SDK_INT >= 33) {
            Drawable monochrome = icon.getMonochrome(); assertNotNull(monochrome);
            monochrome.setTint(Color.WHITE);
            render(monochrome, "launcher-monochrome-api" + Build.VERSION.SDK_INT + ".png");
        }
    }

    private void render(Drawable drawable, String name) throws Exception {
        Bitmap bitmap = Bitmap.createBitmap(128, 128, Bitmap.Config.ARGB_8888);
        try {
            drawable.setBounds(0, 0, 128, 128); drawable.draw(new Canvas(bitmap));
            int painted = 0, transparent = 0;
            for (int y = 0; y < 128; y++) for (int x = 0; x < 128; x++) {
                if (Color.alpha(bitmap.getPixel(x, y)) > 0) painted++; else transparent++;
            }
            assertTrue("图标必须实际绘出，不能是空白资源", painted > 128);
            assertTrue("图标必须保留外部透明安全区", transparent > 0);
            Path directory = Path.of(System.getProperty("spool.ui.artifacts")).getParent().resolve("android-lint-warning-cleanup");
            Files.createDirectories(directory);
            try (OutputStream output = Files.newOutputStream(directory.resolve(name))) {
                assertTrue(bitmap.compress(Bitmap.CompressFormat.PNG, 100, output));
            }
        } finally { bitmap.recycle(); }
    }
}
