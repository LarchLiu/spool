package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.graphics.Matrix;
import android.graphics.RectF;
import android.graphics.drawable.BitmapDrawable;
import android.os.Looper;
import android.os.SystemClock;
import android.view.InputDevice;
import android.view.KeyEvent;
import android.view.MotionEvent;
import android.view.View;
import android.view.accessibility.AccessibilityNodeInfo;
import java.io.IOException;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.Shadows;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
public class NativeImagePreviewTest {
    private static RectF drawnBounds(NativeZoomableImage image) {
        RectF bounds = new RectF(0, 0, image.getDrawable().getIntrinsicWidth(), image.getDrawable().getIntrinsicHeight());
        image.getImageMatrix().mapRect(bounds);
        return bounds;
    }

    private static void assertFit(NativeZoomableImage image) {
        RectF bounds = drawnBounds(image);
        float fit = Math.min(1, Math.min((float) image.getWidth() / image.getDrawable().getIntrinsicWidth(),
                (float) image.getHeight() / image.getDrawable().getIntrinsicHeight()));
        assertEquals(image.getDrawable().getIntrinsicWidth() * fit, bounds.width(), .001f);
        assertEquals(image.getDrawable().getIntrinsicHeight() * fit, bounds.height(), .001f);
        assertEquals(image.getWidth() / 2f, bounds.centerX(), .001f);
        assertEquals(image.getHeight() / 2f, bounds.centerY(), .001f);
    }

    private static void assertControls(NativeImagePreview.Content content, boolean enabled) {
        for (NativeUi.IconButton button : new NativeUi.IconButton[] {content.zoomOut, content.fit, content.zoomIn})
            assertEquals(enabled, button.isEnabled());
    }

    private static final class Events {
        long time = SystemClock.uptimeMillis(), down;
        void send(View target, int action, float... points) {
            if ((action & MotionEvent.ACTION_MASK) == MotionEvent.ACTION_DOWN) down = time;
            int count = points.length / 2;
            MotionEvent.PointerProperties[] properties = new MotionEvent.PointerProperties[count];
            MotionEvent.PointerCoords[] coordinates = new MotionEvent.PointerCoords[count];
            for (int i = 0; i < count; i++) {
                properties[i] = new MotionEvent.PointerProperties(); properties[i].id = i;
                properties[i].toolType = MotionEvent.TOOL_TYPE_FINGER;
                coordinates[i] = new MotionEvent.PointerCoords(); coordinates[i].x = points[i * 2]; coordinates[i].y = points[i * 2 + 1];
                coordinates[i].pressure = coordinates[i].size = 1;
            }
            MotionEvent event = MotionEvent.obtain(down, time, action, count, properties, coordinates, 0, 0, 1, 1, 0, 0, InputDevice.SOURCE_TOUCHSCREEN, 0);
            try { assertTrue(target.dispatchTouchEvent(event)); } finally { event.recycle(); }
            time += 16;
        }
    }

    private static final class Fixture implements AutoCloseable {
        final ActivityController<Activity> controller;
        final NativeUi ui;
        final NativeImagePreview dialog;
        final Events events = new Events();
        final AtomicInteger downloads = new AtomicInteger();
        final List<Bitmap> rasters = new ArrayList<>();
        Fixture(int width, int height) {
            RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
            controller = Robolectric.buildActivity(Activity.class).setup();
            ui = new NativeUi(controller.get(), false);
            dialog = new NativeImagePreview(ui, "image.png", downloads::incrementAndGet);
            if (width > 0) load(width, height);
            dialog.show(); stage(360, 800);
        }
        void load(int width, int height) {
            Bitmap raster = Bitmap.createBitmap(width, height, Bitmap.Config.ARGB_8888);
            raster.setDensity(Bitmap.DENSITY_NONE); raster.eraseColor(0xffa040d0); rasters.add(raster);
            dialog.content.image.setImageDrawable(new BitmapDrawable(ui.context.getResources(), raster));
            dialog.content.loaded(null);
        }
        void stage(int width, int height) {
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            View decor = dialog.getWindow().getDecorView();
            decor.measure(View.MeasureSpec.makeMeasureSpec(ui.dp(width), View.MeasureSpec.EXACTLY),
                    View.MeasureSpec.makeMeasureSpec(ui.dp(height), View.MeasureSpec.AT_MOST));
            decor.layout(0, 0, ui.dp(width), decor.getMeasuredHeight());
        }
        void touch(View origin, int action, float... points) {
            View decor = dialog.getWindow().getDecorView();
            // 弹窗保留小数位移，整数屏幕坐标会丢失双指缩放的精确焦点。
            float x = 0, y = 0;
            for (View current = origin; current != decor; current = (View) current.getParent()) {
                x += current.getX(); y += current.getY();
                if (current.getParent() instanceof View) { x -= ((View) current.getParent()).getScrollX(); y -= ((View) current.getParent()).getScrollY(); }
            }
            float[] translated = points.clone();
            for (int i = 0; i < translated.length; i += 2) { translated[i] += x; translated[i + 1] += y; }
            events.send(decor, action, translated);
        }
        void image(int action, float... points) { touch(dialog.content.image, action, points); }
        void tap(float x, float y) { image(MotionEvent.ACTION_DOWN, x, y); image(MotionEvent.ACTION_UP, x, y); }
        @Override public void close() {
            dialog.dismiss(); controller.close();
            for (Bitmap raster : rasters) raster.recycle();
        }
    }

    @Test public void smallImagesKeepIntrinsicDrawingButHaveRoomToZoomAndRenderTheirMatrix() {
        try (Fixture fixture = new Fixture(8, 6)) {
            NativeZoomableImage image = fixture.dialog.content.image;
            assertTrue(image.getWidth() > 128); assertTrue(image.getHeight() > 96);
            assertFit(image); assertControls(fixture.dialog.content, true);
            assertEquals("Zoom out", fixture.dialog.content.zoomOut.getContentDescription());
            assertEquals("Fit image", fixture.dialog.content.fit.getContentDescription());
            assertEquals("Zoom in", fixture.dialog.content.zoomIn.getContentDescription());
            for (int i = 0; i < 4; i++) fixture.dialog.content.zoomIn.performClick();
            RectF bounds = drawnBounds(image);
            assertEquals(8 * (float) Math.pow(1.25, 4), bounds.width(), .001f);
            assertEquals(6 * (float) Math.pow(1.25, 4), bounds.height(), .001f);
            Bitmap pixels = Bitmap.createBitmap(image.getWidth(), image.getHeight(), Bitmap.Config.ARGB_8888);
            try {
                image.draw(new Canvas(pixels));
                assertEquals(0xffa040d0, pixels.getPixel((int) bounds.centerX(), (int) bounds.centerY()));
                assertEquals(0xffa040d0, pixels.getPixel((int) bounds.left + 2, (int) bounds.top + 2));
                assertEquals(0, pixels.getPixel((int) bounds.left - 3, (int) bounds.centerY()));
            } finally { pixels.recycle(); }
        }
    }

    @Test public void keyboardAndAccessibilityPanTheFocusedImageWithoutChangingScale() {
        try (Fixture fixture = new Fixture(640, 360)) {
            NativeZoomableImage image = fixture.dialog.content.image;
            for (int i = 0; i < 4; i++) image.zoom("in");
            assertTrue(image.isFocusable()); assertTrue(image.requestFocus());
            RectF initial = drawnBounds(image);
            float dx = Math.max(20, image.getWidth() * .1f), dy = Math.max(20, image.getHeight() * .1f);
            for (int key : new int[] {KeyEvent.KEYCODE_DPAD_RIGHT, KeyEvent.KEYCODE_DPAD_DOWN}) {
                assertTrue(fixture.dialog.dispatchKeyEvent(new KeyEvent(KeyEvent.ACTION_DOWN, key)));
                fixture.dialog.dispatchKeyEvent(new KeyEvent(KeyEvent.ACTION_UP, key));
            }
            RectF moved = drawnBounds(image);
            assertEquals(initial.left - dx, moved.left, .001f); assertEquals(initial.top - dy, moved.top, .001f);
            assertEquals(initial.width(), moved.width(), .001f); assertEquals(initial.height(), moved.height(), .001f);
            for (int key : new int[] {KeyEvent.KEYCODE_DPAD_LEFT, KeyEvent.KEYCODE_DPAD_UP})
                assertTrue(fixture.dialog.dispatchKeyEvent(new KeyEvent(KeyEvent.ACTION_DOWN, key)));
            assertEquals(initial.left, drawnBounds(image).left, .001f); assertEquals(initial.top, drawnBounds(image).top, .001f);
            AccessibilityNodeInfo info = image.createAccessibilityNodeInfo();
            assertTrue(info.isFocusable()); assertTrue(info.isScrollable());
            for (AccessibilityNodeInfo.AccessibilityAction action : new AccessibilityNodeInfo.AccessibilityAction[] {
                    AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_RIGHT, AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_DOWN,
                    AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_LEFT, AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_UP}) {
                assertTrue(info.getActionList().contains(action));
                assertTrue(image.performAccessibilityAction(action.getId(), null));
            }
            assertEquals(initial.left, drawnBounds(image).left, .001f); assertEquals(initial.top, drawnBounds(image).top, .001f);
            assertTrue(image.performAccessibilityAction(AccessibilityNodeInfo.ACTION_SCROLL_FORWARD, null));
            assertEquals(initial.top - dy, drawnBounds(image).top, .001f);
            assertTrue(image.performAccessibilityAction(AccessibilityNodeInfo.ACTION_SCROLL_BACKWARD, null));
            assertEquals(initial.top, drawnBounds(image).top, .001f);
            image.setReady(false);
            assertFalse(image.createAccessibilityNodeInfo().isScrollable());
            assertFalse(image.performAccessibilityAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_RIGHT.getId(), null));
        }
    }

    @Test public void fitImageButtonUsesChineseAndJapaneseTranslations() {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            for (String[] locale : new String[][] {{"zh-CN", "适应窗口"}, {"ja", "画像を全体表示"}}) {
                NativeUi ui = new NativeUi(controller.get(), false, locale[0]);
                NativeImagePreview.Content content = new NativeImagePreview.Content(ui, "image.png", null, () -> {});
                assertEquals(locale[0], locale[1], content.fit.getContentDescription().toString());
            }
        }
    }

    @Test public void buttonsScaleAroundViewportCenterClampRelativeToFitAndClipOversizedDrawing() {
        try (Fixture fixture = new Fixture(640, 360)) {
            NativeImagePreview.Content content = fixture.dialog.content;
            NativeZoomableImage image = content.image;
            float width = drawnBounds(image).width();
            content.zoomIn.performClick(); assertEquals(width * 1.25f, drawnBounds(image).width(), .001f);
            content.zoomOut.performClick(); assertEquals(width, drawnBounds(image).width(), .001f);
            content.zoomOut.performClick(); assertEquals(width * .8f, drawnBounds(image).width(), .001f);
            content.fit.performClick(); assertFit(image);
            for (int i = 0; i < 100; i++) content.zoomIn.performClick();
            RectF maximum = drawnBounds(image);
            assertEquals(width * 16, maximum.width(), .01f);
            assertEquals(image.getWidth() / 2f, maximum.centerX(), .001f);
            Bitmap pixels = Bitmap.createBitmap(image.getWidth() + 40, image.getHeight() + 40, Bitmap.Config.ARGB_8888);
            try {
                Canvas canvas = new Canvas(pixels); canvas.translate(20, 20); image.draw(canvas);
                assertEquals(0xffa040d0, pixels.getPixel(21, 21));
                assertEquals("Matrix drawing cannot cover the toolbar or backdrop", 0, pixels.getPixel(19, 21));
                assertEquals(0, pixels.getPixel(image.getWidth() + 20, 21));
            } finally { pixels.recycle(); }
            for (int i = 0; i < 100; i++) content.zoomOut.performClick();
            assertEquals(width * .2f, drawnBounds(image).width(), .001f);
            content.fit.performClick(); assertFit(image);
        }
    }

    @Test public void loadingFailureRetryAndDrawableRevocationDisableZoomWithoutChangingDownload() {
        try (Fixture fixture = new Fixture(0, 0)) {
            NativeImagePreview.Content content = fixture.dialog.content;
            assertControls(content, false); assertEquals(View.GONE, content.image.getVisibility());
            content.zoomIn.performClick(); content.fit.performClick();
            AtomicInteger loads = new AtomicInteger(); content.reload = loads::incrementAndGet;
            content.loaded(new IOException("network")); assertControls(content, false);
            assertEquals(View.VISIBLE, content.retry.getVisibility());
            content.retry.performClick(); assertEquals(1, loads.get()); assertControls(content, false);
            assertEquals("Loading file…", content.status.getText().toString());
            fixture.load(640, 360); fixture.stage(360, 800); assertControls(content, true); assertFit(content.image);
            content.zoomIn.performClick(); content.loaded(null); assertFit(content.image);
            content.loading(); assertControls(content, false); assertEquals(View.GONE, content.image.getVisibility());
            content.loaded(new IOException("failed")); assertControls(content, false);
            content.loaded(null); assertControls(content, true); assertFit(content.image);
            content.image.setImageDrawable(null); assertControls(content, false);
            content.loaded(null); assertControls(content, false);
            content.download.performClick(); assertEquals(1, fixture.downloads.get());
        }
    }

    @Test public void draggingAndCancelledOrOutsideEndingImageGesturesNeverDismissTheModal() {
        try (Fixture fixture = new Fixture(640, 360)) {
            NativeZoomableImage image = fixture.dialog.content.image;
            AtomicInteger clicks = new AtomicInteger(); image.setOnClickListener(view -> clicks.incrementAndGet());
            RectF before = drawnBounds(image);
            fixture.image(MotionEvent.ACTION_DOWN, 100, 150);
            fixture.image(MotionEvent.ACTION_MOVE, 140, 120);
            fixture.image(MotionEvent.ACTION_CANCEL, 140, 120);
            RectF moved = drawnBounds(image);
            assertEquals(before.left + 40, moved.left, .001f); assertEquals(before.top - 30, moved.top, .001f);
            assertEquals(before.width(), moved.width(), .001f); assertTrue(fixture.dialog.isShowing());
            assertEquals("取消拖动不能触发点击", 0, clicks.get());
            fixture.tap(100, 150); assertTrue(fixture.dialog.isShowing());
            assertEquals("一次单击只分发一次点击", 1, clicks.get());
            fixture.events.time += 500;
            fixture.image(MotionEvent.ACTION_DOWN, 100, 150);
            fixture.image(MotionEvent.ACTION_MOVE, -40, 150);
            fixture.image(MotionEvent.ACTION_UP, -40, 150);
            assertTrue(fixture.dialog.isShowing());
        }
    }

    private static float[] sourceAt(NativeZoomableImage image, float x, float y) {
        Matrix inverse = new Matrix(); assertTrue(image.getImageMatrix().invert(inverse));
        float[] point = {x, y}; inverse.mapPoints(point); return point;
    }

    private static void assertFocus(NativeZoomableImage image, float[] source, float x, float y) {
        float[] point = source.clone(); image.getImageMatrix().mapPoints(point);
        assertEquals(x, point[0], .002f); assertEquals(y, point[1], .002f);
    }

    @Test public void pinchPreservesItsMovingFocusIncludingConstantSpanAndPointerTransitions() {
        try (Fixture fixture = new Fixture(640, 360)) {
            NativeZoomableImage image = fixture.dialog.content.image;
            float x = image.getWidth() / 2f, y = image.getHeight() / 2f;
            float[] source = sourceAt(image, x, y); float width = drawnBounds(image).width();
            fixture.image(MotionEvent.ACTION_DOWN, x - 60, y);
            fixture.image(MotionEvent.ACTION_POINTER_DOWN | (1 << MotionEvent.ACTION_POINTER_INDEX_SHIFT), x - 60, y, x + 60, y);
            fixture.image(MotionEvent.ACTION_MOVE, x - 60 + 10, y + 10, x + 60 + 10, y + 10);
            assertFocus(image, source, x + 10, y + 10); assertEquals(width, drawnBounds(image).width(), .001f);
            fixture.image(MotionEvent.ACTION_MOVE, x - 90 + 20, y + 15, x + 90 + 20, y + 15);
            assertFocus(image, source, x + 20, y + 15);
            fixture.image(MotionEvent.ACTION_MOVE, x - 120 + 30, y + 25, x + 120 + 30, y + 25);
            assertFocus(image, source, x + 30, y + 25); assertTrue(drawnBounds(image).width() > width);
            float scaledWidth = drawnBounds(image).width();
            fixture.image(MotionEvent.ACTION_MOVE, x - 120 + 40, y + 20, x + 120 + 40, y + 20);
            assertFocus(image, source, x + 40, y + 20); assertEquals(scaledWidth, drawnBounds(image).width(), .001f);
            RectF beforeLift = drawnBounds(image);
            fixture.image(MotionEvent.ACTION_POINTER_UP | (1 << MotionEvent.ACTION_POINTER_INDEX_SHIFT), x - 120 + 40, y + 20, x + 120 + 40, y + 20);
            assertEquals("抬指时绘制位置和缩放不应跳变", beforeLift, drawnBounds(image));
            fixture.image(MotionEvent.ACTION_MOVE, x - 120 + 55, y + 40);
            RectF dragged = drawnBounds(image);
            assertEquals(beforeLift.left + 15, dragged.left, .001f);
            assertEquals(beforeLift.top + 20, dragged.top, .001f);
            assertEquals(beforeLift.width(), dragged.width(), .001f);
            assertEquals(beforeLift.height(), dragged.height(), .001f);
            fixture.image(MotionEvent.ACTION_CANCEL, x - 120 + 55, y + 40);
            assertEquals(dragged, drawnBounds(image)); assertTrue(fixture.dialog.isShowing());
        }
    }

    @Test public void sequentialPointerMovesAtImageZoomLimitsDoNotAccumulateClampErrors() {
        try (Fixture fixture = new Fixture(640, 360)) {
            NativeZoomableImage image = fixture.dialog.content.image;
            float cx = image.getWidth() / 2f, cy = image.getHeight() / 2f;
            for (boolean maximum : new boolean[] {true, false}) {
                image.zoom("fit");
                for (int i = 0; i < 30; i++) image.zoom(maximum ? "in" : "out");
                RectF before = drawnBounds(image);
                float[] anchor = sourceAt(image, cx, cy);
                fixture.image(MotionEvent.ACTION_DOWN, cx - 50, cy);
                fixture.image(MotionEvent.ACTION_POINTER_DOWN | (1 << MotionEvent.ACTION_POINTER_INDEX_SHIFT), cx - 50, cy, cx + 50, cy);
                if (maximum) fixture.image(MotionEvent.ACTION_MOVE, cx - 50, cy, cx + 60, cy);
                else fixture.image(MotionEvent.ACTION_MOVE, cx - 40, cy, cx + 50, cy);
                fixture.image(MotionEvent.ACTION_MOVE, cx - 40, cy, cx + 60, cy);
                assertEquals(before.width(), drawnBounds(image).width(), .002f);
                assertFocus(image, anchor, cx + 10, cy);
                fixture.image(MotionEvent.ACTION_CANCEL, cx - 40, cy, cx + 60, cy);
            }
        }
    }

    @Test public void buttonsFitAndResizeRebaseAnActiveImagePinch() {
        try (Fixture fixture = new Fixture(640, 360)) {
            NativeZoomableImage image = fixture.dialog.content.image;
            float cx = image.getWidth() / 2f, cy = image.getHeight() / 2f;
            fixture.image(MotionEvent.ACTION_DOWN, cx - 50, cy);
            fixture.image(MotionEvent.ACTION_POINTER_DOWN | (1 << MotionEvent.ACTION_POINTER_INDEX_SHIFT), cx - 50, cy, cx + 50, cy);
            fixture.image(MotionEvent.ACTION_MOVE, cx - 75, cy, cx + 75, cy);
            image.zoom("out");
            float width = drawnBounds(image).width();
            fixture.image(MotionEvent.ACTION_MOVE, cx - 65, cy, cx + 85, cy);
            assertEquals(width, drawnBounds(image).width(), .002f);
            image.zoom("fit"); width = drawnBounds(image).width();
            fixture.image(MotionEvent.ACTION_MOVE, cx - 55, cy, cx + 95, cy);
            assertEquals(width, drawnBounds(image).width(), .002f);
            fixture.stage(320, 420); width = drawnBounds(image).width();
            fixture.image(MotionEvent.ACTION_MOVE, cx - 45, cy, cx + 105, cy);
            assertEquals(width, drawnBounds(image).width(), .002f);
            fixture.image(MotionEvent.ACTION_CANCEL, cx - 45, cy, cx + 105, cy);
        }
    }

    @Test public void doubleTapRestoresFitAfterZoomAndPan() {
        try (Fixture fixture = new Fixture(640, 360)) {
            NativeZoomableImage image = fixture.dialog.content.image;
            fixture.dialog.content.zoomIn.performClick();
            fixture.image(MotionEvent.ACTION_DOWN, 100, 150);
            fixture.image(MotionEvent.ACTION_MOVE, 140, 180);
            fixture.image(MotionEvent.ACTION_UP, 140, 180);
            fixture.events.time += 500;
            fixture.tap(100, 150); fixture.events.time += 80; fixture.tap(100, 150);
            assertFit(image); assertTrue(fixture.dialog.isShowing());
        }
    }

    @Test public void reopeningAndResizingResetFitWithinTheCurrentWindow() {
        try (Fixture fixture = new Fixture(640, 360)) {
            NativeZoomableImage image = fixture.dialog.content.image;
            fixture.dialog.content.zoomIn.performClick(); fixture.dialog.dismiss();
            fixture.dialog.show(); fixture.stage(360, 800); assertFit(image);
            for (int[] size : new int[][] {{320, 420}, {640, 800}, {360, 260}, {360, 800}}) {
                fixture.dialog.content.zoomIn.performClick(); fixture.stage(size[0], size[1]);
                assertFit(image);
                assertTrue(image.getBottom() <= fixture.dialog.content.getHeight() - fixture.ui.dp(1));
                assertTrue(fixture.dialog.modal.panel.height() <= Math.round(fixture.ui.dp(size[1]) * .92f));
            }
        }
    }

    @Test public void loadedImageStillAllowsBackdropCloseAndEscapeDismissal() {
        try (Fixture fixture = new Fixture(640, 360)) {
            NativeImagePreview dialog = fixture.dialog;
            fixture.touch(dialog.modal, MotionEvent.ACTION_DOWN, 0, dialog.modal.panel.centerY());
            fixture.touch(dialog.modal, MotionEvent.ACTION_UP, 0, dialog.modal.panel.centerY());
            assertFalse(dialog.isShowing());
            dialog.show(); fixture.stage(360, 800); dialog.content.close.performClick(); assertFalse(dialog.isShowing());
            dialog.show(); fixture.stage(360, 800);
            dialog.dispatchKeyEvent(new KeyEvent(KeyEvent.ACTION_DOWN, KeyEvent.KEYCODE_ESCAPE));
            dialog.dispatchKeyEvent(new KeyEvent(KeyEvent.ACTION_UP, KeyEvent.KEYCODE_ESCAPE));
            assertFalse(dialog.isShowing());
        }
    }
}
