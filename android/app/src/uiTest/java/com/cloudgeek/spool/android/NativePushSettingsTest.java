package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.view.View;
import android.view.ViewGroup;
import java.io.File;
import java.io.FileOutputStream;
import java.util.List;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativePushSettingsTest {
    private String text(Activity activity, String locale, int id) { return NativePush.text(activity, locale, id); }
    private List<NativePushSettings.Server> servers(Activity activity, String locale) {
        return List.of(
                new NativePushSettings.Server("home", "Home Mac", "alex", "", false, true, text(activity, locale, R.string.push_ready), "", true, false),
                new NativePushSettings.Server("work", "Studio", "alex.work", "", false, false, text(activity, locale, R.string.push_server_muted), text(activity, locale, R.string.push_server_muted_help), false, false),
                new NativePushSettings.Server("trust", "Shared workspace", "alex", String.format(text(activity, locale, R.string.push_trusted_source), "Home Mac"), true, true, text(activity, locale, R.string.push_ready), "", true, false));
    }
    private void layout(NativePushSettings page, int width, int height) {
        page.page.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(height, View.MeasureSpec.EXACTLY));
        page.page.layout(0, 0, width, height);
    }
    private void snapshot(NativePushSettings page, String file) throws Exception {
        File directory = new File(System.getProperty("spool.ui.artifacts"), "notification-settings");
        assertTrue(directory.isDirectory() || directory.mkdirs());
        Bitmap bitmap = Bitmap.createBitmap(page.page.getWidth(), page.page.getHeight(), Bitmap.Config.ARGB_8888);
        try (FileOutputStream output = new FileOutputStream(new File(directory, file + ".png"))) {
            page.page.draw(new Canvas(bitmap)); assertTrue(bitmap.compress(Bitmap.CompressFormat.PNG, 100, output));
        } finally { bitmap.recycle(); }
    }
    private void contentFits(View view, int width) {
        assertTrue("A row must fit the settings column", view.getWidth() <= width);
        if (view instanceof ViewGroup group) for (int index = 0; index < group.getChildCount(); index++) contentFits(group.getChildAt(index), view.getWidth());
    }

    @Test public void notificationPagePreservesControlsAndFitsPhonesTabletsThemesAndLocales() throws Exception {
        for (boolean dark : new boolean[] {false, true}) for (String locale : new String[] {"en", "zh-CN", "ja"}) {
            RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
            var controller = Robolectric.buildActivity(Activity.class).setup();
            Activity activity = controller.get();
            NativeUi ui = new NativeUi(activity, dark, locale);
            NativePushSettings page = new NativePushSettings(ui, value -> {}, (id, value) -> {}, () -> {}, () -> {}, channel -> {});
            try {
                List<NativePushSettings.Server> values = servers(activity, locale);
                page.bind(new NativePushSettings.State(true, true, values)); page.show();
                Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
                layout(page, 360, 800);
                assertTrue(page.enabled.isChecked());
                assertEquals(View.GONE, page.permission.getVisibility());
                assertEquals(3, page.rows.size());
                NativePushSettings.ServerRow home = page.rows.get("home");
                page.bind(new NativePushSettings.State(true, true, values));
                assertSame("Status updates must preserve row identity/focus", home, page.rows.get("home"));
                contentFits(page.content, 360);
                snapshot(page, locale + (dark ? "-dark" : "-light") + "-top");
                page.scroll.scrollTo(0, page.content.getHeight());
                snapshot(page, locale + (dark ? "-dark" : "-light") + "-channels");
                layout(page, 320, 640); contentFits(page.content, 320);
                layout(page, 840, 900); contentFits(page.content, 640);
                assertTrue(page.content.getWidth() <= 640);
                page.bind(new NativePushSettings.State(true, false, values));
                assertEquals(View.VISIBLE, page.permission.getVisibility());
                page.bind(new NativePushSettings.State(false, false, List.of()));
                assertEquals(View.GONE, page.permission.getVisibility());
                assertTrue(page.rows.isEmpty()); assertEquals(View.VISIBLE, page.empty.getVisibility());
            } finally { page.dismiss(); controller.pause().stop().destroy(); }
        }
    }

    @Test public void permissionChannelsAndServerControlsInvokeOnlyTheirOwnActions() throws Exception {
        var controller = Robolectric.buildActivity(Activity.class).setup();
        Activity activity = controller.get();
        AtomicReference<String> action = new AtomicReference<>("");
        NativePushSettings page = new NativePushSettings(new NativeUi(activity, false, "en"), value -> action.set("global:" + value),
                (id, value) -> action.set(id + ":" + value), () -> action.set("permission"), () -> action.set("system"), action::set);
        try {
            page.bind(new NativePushSettings.State(true, false, servers(activity, "en")));
            page.rows.get("work").toggle.performClick(); assertEquals("work:true", action.get());
            assertTrue(page.rows.get("home").toggle.isChecked());
            View masterRow = (View) page.enabled.getParent();
            assertEquals(View.IMPORTANT_FOR_ACCESSIBILITY_NO, masterRow.getImportantForAccessibility());
            assertTrue(page.enabled.createAccessibilityNodeInfo().isCheckable());
            masterRow.performClick(); assertEquals("global:false", action.get());
            ((ViewGroup) page.permission).getChildAt(page.permission.getChildCount() - 1).performClick(); assertEquals("permission", action.get());
            // Dispatch by visible semantics, just as a user/touch service would.
            java.util.ArrayList<View> found = new java.util.ArrayList<>();
            page.content.findViewsWithText(found, "Task results", View.FIND_VIEWS_WITH_TEXT);
            found.removeIf(view -> !(view instanceof android.widget.TextView label) || !label.getText().toString().equals("Task results"));
            assertEquals(1, found.size());
            ((View) found.get(0).getParent().getParent()).performClick(); assertEquals(NativePush.RESULTS, action.get());
        } finally { page.dismiss(); controller.pause().stop().destroy(); }
    }
}
