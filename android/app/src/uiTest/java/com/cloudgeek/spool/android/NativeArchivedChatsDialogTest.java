package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.app.Activity;
import android.view.View;
import android.view.ViewGroup;
import android.widget.TextView;
import java.io.IOException;
import java.util.ArrayList;
import java.util.List;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.LooperMode;
import org.robolectric.util.ReflectionHelpers;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeArchivedChatsDialogTest {
    private static final class Harness implements AutoCloseable {
        final ActivityController<Activity> activity = Robolectric.buildActivity(Activity.class).setup();
        final List<Consumer<JSONArray>> reads = new ArrayList<>();
        final List<Consumer<Exception>> failures = new ArrayList<>(), restores = new ArrayList<>();
        final NativeUi ui = new NativeUi(activity.get(), false, "en");
        final NativeAppearanceRuntime appearance = new NativeAppearanceRuntime(new NativeTypographyRuntime());
        final NativeArchivedChatsDialog dialog;
        Harness() {
            ui.appearanceRuntime = appearance;
            dialog = new NativeArchivedChatsDialog(ui, "Project", new NativeArchivedChatsDialog.Actions() {
                public void read(Consumer<JSONArray> done, Consumer<Exception> failed) { reads.add(done); failures.add(failed); }
                public void restore(JSONObject chat, Consumer<Exception> done) { restores.add(done); }
            });
        }
        void appearance(String theme, String size) {
            appearance.refresh(theme, new NativeTypographyPreferences.Snapshot(size, 0), NativeCodePresentation.defaults(ui).preferences,
                    NativeAppearanceSystem.Signals.defaults(), ui.context.getResources().getConfiguration(), ui.context.getResources().getDisplayMetrics(),
                    ui.context.getResources().getDisplayMetrics().widthPixels, ui.locale);
        }
        void load() { ReflectionHelpers.callInstanceMethod(dialog, "load"); }
        @Override public void close() { dialog.dismiss(); activity.close(); }
    }
    private JSONObject chat(String id) throws Exception {
        return new JSONObject().put("id", id).put("title", id).put("backend", "deepseek-harness").put("archived", true).put("can_control", true);
    }
    private List<View> labeled(View root, String label) {
        List<View> result = new ArrayList<>();
        if (label.contentEquals(root.getContentDescription() == null ? "" : root.getContentDescription())) result.add(root);
        if (root instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) result.addAll(labeled(((ViewGroup) root).getChildAt(i), label));
        return result;
    }
    private View restore(Harness h, String id) { return labeled(h.dialog.body, "Restore chat: " + id).get(0); }
    private View closeButton(Harness h) { return labeled(h.dialog.getWindow().getDecorView(), "Cancel").get(0); }

    @Test public void restoringValidChatSkipsMalformedArrayEntries() throws Exception {
        try (Harness h = new Harness()) {
            h.dialog.show();
            h.reads.get(0).accept(new JSONArray().put(JSONObject.NULL).put("bad").put(17).put(new JSONArray()).put(chat("one")));
            assertEquals(1, labeled(h.dialog.body, "Restore chat: one").size()); restore(h, "one").performClick();
            assertEquals(1, h.restores.size()); assertFalse(restore(h, "one").isEnabled());
            h.restores.get(0).accept(null);
            assertTrue(labeled(h.dialog.body, "Restore chat: one").isEmpty()); assertEquals(1, h.dialog.body.getChildCount());
            assertEquals("No archived chats", ((TextView) h.dialog.body.getChildAt(0)).getText().toString()); assertTrue(closeButton(h).isEnabled());
        }
    }
    @Test public void overlappingReadsOnlyAcceptTheLatestTerminalCallback() throws Exception {
        try (Harness h = new Harness()) {
            h.dialog.show(); h.load(); assertEquals(2, h.reads.size());
            h.failures.get(0).accept(new IOException("old failure")); assertEquals(View.GONE, h.dialog.error.getVisibility());
            h.reads.get(1).accept(new JSONArray().put(chat("new")));
            h.reads.get(0).accept(new JSONArray().put(chat("old"))); h.failures.get(1).accept(new IOException("duplicate terminal callback"));
            assertEquals(1, labeled(h.dialog.body, "Restore chat: new").size()); assertTrue(labeled(h.dialog.body, "Restore chat: old").isEmpty());
            assertEquals(View.GONE, h.dialog.error.getVisibility()); assertTrue(restore(h, "new").isEnabled());
            h.load(); h.failures.get(2).accept(new IOException("current failure"));
            assertEquals(0, h.dialog.body.getChildCount()); assertEquals("current failure", h.dialog.error.getText().toString());
            assertEquals(View.VISIBLE, h.dialog.actions.getChildAt(0).getVisibility()); assertTrue(closeButton(h).isEnabled());
            h.dialog.actions.getChildAt(0).performClick(); assertEquals(4, h.reads.size()); h.reads.get(3).accept(null);
            assertEquals(View.GONE, h.dialog.error.getVisibility()); assertEquals("No archived chats", ((TextView) h.dialog.body.getChildAt(0)).getText().toString());
        }
    }
    @Test public void repeatedShowAndDismissIsolateReadsFromPreviousDisplay() throws Exception {
        try (Harness h = new Harness()) {
            h.appearance("light", "normal");
            h.dialog.show(); h.dialog.show(); assertEquals(2, h.reads.size());
            org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            assertTrue(h.dialog.getWindow().getDecorView().isAttachedToWindow()); assertTrue(h.dialog.body.isAttachedToWindow());
            NativeDomainPresentation presentation = h.dialog.presentation;
            assertNotSame(h.ui, h.dialog.ui); assertSame(presentation, NativeDomainPresentation.find(h.dialog.ui));
            assertEquals(1, ((List<?>) ReflectionHelpers.getField(h.appearance, "listeners")).size());
            TextView retry = (TextView) h.dialog.actions.getChildAt(0);
            float previousSize = retry.getTextSize();
            h.reads.get(0).accept(new JSONArray().put(chat("first"))); assertTrue(labeled(h.dialog.body, "Restore chat: first").isEmpty());
            h.dialog.dismiss();
            org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            assertFalse(h.dialog.getWindow().getDecorView().isAttachedToWindow()); assertFalse(h.dialog.body.isAttachedToWindow());
            h.reads.get(1).accept(new JSONArray().put(chat("closed"))); h.failures.get(1).accept(new IOException("closed failure"));
            assertEquals(0, h.dialog.body.getChildCount()); assertEquals(View.GONE, h.dialog.error.getVisibility());
            assertTrue(((List<?>) ReflectionHelpers.getField(h.appearance, "listeners")).isEmpty());
            assertNull(ReflectionHelpers.getField(presentation, "subscription"));
            assertNull(ReflectionHelpers.getField(presentation, "scrollObserver"));
            assertNull(ReflectionHelpers.getField(presentation.typography, "observer"));
            assertTrue(((java.util.Map<?, ?>) ReflectionHelpers.getField(presentation, "painters")).isEmpty());
            assertTrue(((java.util.Map<?, ?>) ReflectionHelpers.getField(presentation.typography, "bindings")).isEmpty());
            assertTrue(((java.util.Map<?, ?>) ReflectionHelpers.getField(presentation.typography, "reflowProtections")).isEmpty());
            h.appearance("dark", "large"); assertEquals(previousSize, retry.getTextSize(), 0f);
            h.dialog.show(); h.reads.get(2).accept(new JSONArray().put(chat("current")));
            org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            assertTrue(h.dialog.getWindow().getDecorView().isAttachedToWindow()); assertTrue(h.dialog.body.isAttachedToWindow());
            assertSame(presentation, NativeDomainPresentation.find(h.dialog.ui));
            assertSame(retry, h.dialog.actions.getChildAt(0));
            assertEquals(1, ((List<?>) ReflectionHelpers.getField(h.appearance, "listeners")).size());
            float expectedSize = android.util.TypedValue.applyDimension(android.util.TypedValue.COMPLEX_UNIT_SP,
                    NativeTypography.resolve("text.ui", "large").fontSizeSp, retry.getResources().getDisplayMetrics());
            assertEquals(expectedSize, retry.getTextSize(), .01f);
            assertEquals(new WebPalette(true).text, retry.getCurrentTextColor());
            TextView title = (TextView) ((ViewGroup) h.dialog.body.getChildAt(0)).getChildAt(0);
            assertEquals(expectedSize, title.getTextSize(), .01f); assertEquals(new WebPalette(true).text, title.getCurrentTextColor());
            assertTrue(restore(h, "current").isEnabled()); assertTrue(closeButton(h).isEnabled());
        }
    }
    @Test public void staleRestoreCannotClearAReopenedDialogsPendingRestore() throws Exception {
        try (Harness h = new Harness()) {
            h.dialog.show(); h.reads.get(0).accept(new JSONArray().put(chat("one"))); restore(h, "one").performClick();
            assertFalse(closeButton(h).isEnabled()); h.dialog.dismiss();
            assertEquals(0, h.dialog.body.getChildCount()); assertEquals(View.GONE, h.dialog.error.getVisibility());
            h.dialog.show(); h.reads.get(1).accept(new JSONArray().put(chat("one"))); assertTrue(closeButton(h).isEnabled()); restore(h, "one").performClick();
            assertEquals(2, h.restores.size()); h.restores.get(0).accept(null); h.restores.get(0).accept(new IOException("stale restore failure"));
            assertFalse(restore(h, "one").isEnabled()); assertFalse(closeButton(h).isEnabled()); assertEquals(View.GONE, h.dialog.error.getVisibility());
            h.restores.get(1).accept(new IOException("restore rejected"));
            assertTrue(restore(h, "one").isEnabled()); assertTrue(closeButton(h).isEnabled()); assertEquals("restore rejected", h.dialog.error.getText().toString());
            assertEquals(View.VISIBLE, h.dialog.actions.getChildAt(0).getVisibility());
            restore(h, "one").performClick(); assertEquals(View.GONE, h.dialog.error.getVisibility()); assertEquals(3, h.restores.size());
            h.restores.get(1).accept(null); assertFalse(restore(h, "one").isEnabled());
            h.restores.get(2).accept(null); assertTrue(labeled(h.dialog.body, "Restore chat: one").isEmpty()); assertTrue(closeButton(h).isEnabled());
        }
    }
}
