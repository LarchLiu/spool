package com.cloudgeek.spool.android;

import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.view.View;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;

final class ProjectPluginScreenshots {
    private ProjectPluginScreenshots() {}

    static void capture(View view, String name) throws IOException {
        capture(view, "project-plugin-empty", name);
    }

    static void capture(View view, String group, String name) throws IOException {
        Path directory = Path.of(System.getProperty("spool.ui.artifacts"), group);
        Files.createDirectories(directory);
        Bitmap image = Bitmap.createBitmap(view.getWidth(), view.getHeight(), Bitmap.Config.ARGB_8888);
        try (var output = Files.newOutputStream(directory.resolve(name + ".png"))) {
            view.draw(new Canvas(image));
            if (!image.compress(Bitmap.CompressFormat.PNG, 100, output)) {
                throw new IOException("Failed to capture project window");
            }
        } finally {
            image.recycle();
        }
    }
}
