package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.app.Activity;
import android.app.AlertDialog;
import android.content.res.Configuration;
import android.os.Looper;
import android.view.KeyEvent;
import java.util.ArrayList;
import java.util.List;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.Shadows;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeThemeEditorTest {
    private static final class Harness implements AutoCloseable {
        final ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup();
        final NativeThemeLibraryTest.Storage storage = new NativeThemeLibraryTest.Storage();
        final NativeThemeLibrary library = new NativeThemeLibrary(storage);
        final NativeThemeLibraryTest.AppearanceStorage target = new NativeThemeLibraryTest.AppearanceStorage();
        final NativeAppearancePreferences preferences = new NativeAppearancePreferences(target);
        final NativeAppearanceRuntime runtime = new NativeAppearanceRuntime(new NativeTypographyRuntime());
        final NativeUi ui = new NativeUi(controller.get(), false, "en");
        NativeAppearanceSystem.Signals signals = NativeAppearanceSystem.Signals.defaults();
        final NativeAppearancePreferences.Subscription appearanceSubscription, librarySubscription;
        NativeThemeEditor editor;
        Harness() {
            ui.appearanceRuntime = runtime; runtime.library(library.snapshot()); refresh();
            appearanceSubscription = preferences.subscribe(ignored -> refresh());
            librarySubscription = library.subscribe(snapshot -> { runtime.library(snapshot); refresh(); });
        }
        void refresh() { runtime.refresh("light", new NativeTypographyPreferences.Snapshot("normal", 0), preferences.snapshot(), signals,
                controller.get().getResources().getConfiguration(), controller.get().getResources().getDisplayMetrics(), 360, "en"); }
        NativeThemeEditor open() { return open(null); }
        NativeThemeEditor open(NativeThemeFile.Theme imported) { editor = new NativeThemeEditor(ui, preferences, library, imported, () -> {}); editor.show(); return editor; }
        void render() { editor.renderPreview(); Shadows.shadowOf(Looper.getMainLooper()).idle(); }
        public void close() {
            if (editor != null) editor.dismiss(); appearanceSubscription.close(); librarySubscription.close(); NativeThemeDocuments.close(controller.get()); controller.close();
        }
    }
    @Test public void typingAndCancelEscapeAndBackNeverPersistOrBroadcast() {
        for (int exit = 0; exit < 3; exit++) try (Harness h = new Harness()) {
            NativeThemeEditor editor = h.open(); List<NativeAppearancePreferences.Snapshot> events = new ArrayList<>(); h.preferences.subscribe(events::add);
            editor.fields.get("light.accent").setText("#123456"); editor.fields.get("dark.accent").setText("#ABCDEF"); h.render();
            assertEquals(0, h.target.writes); assertTrue(events.isEmpty()); assertEquals("spool", h.preferences.snapshot().value("palette", "theme_style"));
            assertEquals("#123456", editor.draft.preview().group("palette").optJSONObject("custom_colors").optJSONObject("light").optString("accent"));
            if (exit == 0) editor.cancel();
            else if (exit == 1) editor.dispatchKeyEvent(new KeyEvent(KeyEvent.ACTION_DOWN, KeyEvent.KEYCODE_ESCAPE));
            else editor.onBackPressed();
            assertFalse(editor.isShowing()); assertEquals(0, h.target.writes); assertTrue(events.isEmpty());
        }
    }
    @Test public void invalidHexAndInactiveVariantBlockApplyThenSuccessfulApplyPublishesOnce() {
        try (Harness h = new Harness()) {
            var editor = h.open(); editor.fields.get("light.accent").setText("red"); h.render(); assertFalse(editor.apply.isEnabled());
            editor.commit(false); assertEquals(0, h.target.writes);
            editor.fields.get("light.accent").setText("#123456"); editor.fields.get("dark.text").setText("#111111"); h.render(); assertFalse(editor.apply.isEnabled());
            assertTrue(editor.conflicts.getChildCount() > 0); editor.commit(false); assertEquals(0, h.target.writes);
            editor.fields.get("dark.text").setText(""); h.render(); assertTrue(editor.apply.isEnabled());
            List<NativeAppearancePreferences.Snapshot> events = new ArrayList<>(); h.preferences.subscribe(events::add);
            editor.commit(false); assertFalse(editor.isShowing()); assertEquals(1, h.target.writes); assertEquals(1, events.size());
            assertEquals("custom", h.preferences.snapshot().value("palette", "theme_style"));
        }
    }
    @Test public void saveAsCreatesNewSameNameWithoutApplyingAndFailureKeepsEditableDraft() {
        try (Harness h = new Harness()) {
            var editor = h.open(NativeThemeLibraryTest.theme("Imported")); editor.saveTheme(); editor.saveTheme();
            assertEquals(2, h.library.snapshot().themes.size()); assertNotEquals(h.library.snapshot().themes.get(0).id, h.library.snapshot().themes.get(1).id);
            assertEquals(0, h.target.writes); assertTrue(editor.isShowing());
            h.storage.fail = true; editor.name.setText("Retry"); editor.saveTheme(); assertEquals(2, h.library.snapshot().themes.size()); assertTrue(editor.isShowing());
            h.storage.fail = false; editor.saveTheme(); assertEquals(3, h.library.snapshot().themes.size());
            assertEquals("Retry", h.library.snapshot().themes.get(2).theme.name); assertEquals(0, h.target.writes);
        }
    }
    @Test public void externalConflictAndWriteFailureRetainDraftAndConfirmedApplyPreservesOtherGroups() throws Exception {
        try (Harness h = new Harness()) {
            h.preferences.update("palette", new JSONObject().put("theme_style", "custom").put("custom_colors", new JSONObject().put("base", "spool")));
            var editor = h.open(); editor.fields.get("light.accent").setText("#123456");
            h.preferences.update("palette", new JSONObject().put("theme_style", "forest"));
            h.preferences.update("reading", new JSONObject().put("reading_width", "wide")); h.render();
            assertTrue(editor.draft.conflicted()); editor.commit(false); assertTrue(editor.isShowing());
            assertEquals("#123456", editor.fields.get("light.accent").getText().toString());
            h.target.fail = true; editor.commit(true); assertTrue(editor.isShowing()); assertEquals("forest", h.preferences.snapshot().value("palette", "theme_style"));
            h.target.fail = false; editor.commit(true); assertFalse(editor.isShowing()); assertEquals("wide", h.preferences.snapshot().value("reading", "reading_width"));
            assertEquals("custom", h.preferences.snapshot().value("palette", "theme_style"));
            assertEquals("#123456", h.preferences.snapshot().group("palette").getJSONObject("custom_colors").getJSONObject("light").getString("accent"));
        }
    }
    @Test public void missingActiveIdFallsBackInRuntimeOnlyAndReadFailuresDoNotClaimMissing() {
        try (Harness h = new Harness()) {
            var record = h.library.create(NativeThemeLibraryTest.theme("Selected"));
            assertEquals(NativeAppearancePreferences.Update.SAVED, h.preferences.applySavedTheme(h.library, record.id, record.revision));
            assertEquals("forest", h.runtime.snapshot().themePalette.effectiveBase);
            int writes = h.target.writes; String custom = h.preferences.snapshot().group("palette").toString();
            h.library.remove(record.id, record.revision);
            assertEquals("spool", h.runtime.snapshot().themePalette.effectiveBase); assertEquals(writes, h.target.writes); assertEquals(custom, h.preferences.snapshot().group("palette").toString());
            h.storage.unavailable = true; h.library.refresh(); h.refresh();
            assertEquals("spool", h.runtime.snapshot().themePalette.effectiveBase); assertEquals(custom, h.preferences.snapshot().group("palette").toString());
            h.storage.unavailable = false; h.storage.value = "{\"version\":2,\"themes\":[]}"; h.library.refresh();
            assertEquals("forest", h.runtime.snapshot().themePalette.effectiveBase); assertEquals(custom, h.preferences.snapshot().group("palette").toString());
        }
    }
    @Test public void runtimeContrastChangesRevalidateOpenEditorWithoutPreferenceWrites() {
        try (Harness h = new Harness()) {
            var editor = h.open(); editor.fields.get("light.muted").setText("#555555"); h.render();
            assertTrue(editor.apply.isEnabled()); assertTrue(editor.save.isEnabled());
            long sequence = h.preferences.snapshot().sequence;
            h.signals = new NativeAppearanceSystem.Signals(false, true, false, true, true, true); h.refresh();
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertFalse(editor.apply.isEnabled()); assertFalse(editor.save.isEnabled()); assertFalse(editor.overwrite.isEnabled());
            assertEquals(0, h.target.writes); assertEquals(sequence, h.preferences.snapshot().sequence);
            h.signals = NativeAppearanceSystem.Signals.defaults(); h.refresh();
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertTrue(editor.apply.isEnabled()); assertTrue(editor.save.isEnabled());
            assertEquals("#555555", editor.fields.get("light.muted").getText().toString());
            editor.dismiss(); h.signals = new NativeAppearanceSystem.Signals(false, true, false, true, true, true); h.refresh();
            Shadows.shadowOf(Looper.getMainLooper()).idle(); assertEquals(0, h.target.writes);
        }
    }
    private static android.widget.Button button(android.view.View view, String title) {
        if (view instanceof android.widget.Button && ((android.widget.Button) view).getText().toString().equals(title)) return (android.widget.Button) view;
        if (view instanceof android.view.ViewGroup) {
            var group = (android.view.ViewGroup) view;
            for (int index = 0; index < group.getChildCount(); index++) { var found = button(group.getChildAt(index), title); if (found != null) return found; }
        }
        return null;
    }
    @Test public void explicitCorrectionRequiresConfirmationAndUndoRestoresOriginalOverridesWithoutWriting() {
        try (Harness h = new Harness()) {
            var editor = h.open(); editor.fields.get("dark.text").setText("#111111"); h.render();
            var correction = button(editor.conflicts, "Restore readable overrides"); assertNotNull(correction); correction.performClick();
            AlertDialog dialog = org.robolectric.shadows.ShadowAlertDialog.getLatestAlertDialog(); assertNotNull(dialog);
            assertEquals("#111111", editor.fields.get("dark.text").getText().toString()); assertEquals(0, h.target.writes);
            dialog.getButton(AlertDialog.BUTTON_POSITIVE).performClick(); h.render();
            assertEquals("", editor.fields.get("dark.text").getText().toString()); assertTrue(editor.apply.isEnabled());
            editor.undo.performClick(); h.render(); assertEquals("#111111", editor.fields.get("dark.text").getText().toString()); assertFalse(editor.apply.isEnabled()); assertEquals(0, h.target.writes);
        }
    }
    @Test public void libraryDeleteReconfirmsNewlyActiveThemeAndDoesNotPersistFallbackOrDeleteOnReset() {
        try (Harness h = new Harness(); NativeThemeLibrarySection section = new NativeThemeLibrarySection(h.ui, h.preferences, h.library)) {
            h.controller.get().setContentView(section); var record = h.library.create(NativeThemeLibraryTest.theme("Selected"));
            button(section.records, "Delete theme").performClick(); AlertDialog first = org.robolectric.shadows.ShadowAlertDialog.getLatestAlertDialog();
            assertEquals(NativeAppearancePreferences.Update.SAVED, h.preferences.applySavedTheme(h.library, record.id, record.revision));
            first.getButton(AlertDialog.BUTTON_POSITIVE).performClick(); AlertDialog active = org.robolectric.shadows.ShadowAlertDialog.getLatestAlertDialog();
            assertNotSame(first, active); assertEquals(1, h.library.snapshot().themes.size());
            active.getButton(AlertDialog.BUTTON_NEGATIVE).performClick(); Shadows.shadowOf(Looper.getMainLooper()).idle(); h.preferences.restoreGroup("palette"); assertEquals(1, h.library.snapshot().themes.size());
            h.preferences.applySavedTheme(h.library, record.id, record.revision); int writes = h.target.writes;
            button(section.records, "Delete theme").performClick(); org.robolectric.shadows.ShadowAlertDialog.getLatestAlertDialog().getButton(AlertDialog.BUTTON_POSITIVE).performClick();
            assertTrue(h.library.snapshot().themes.isEmpty()); assertEquals("spool", h.runtime.snapshot().themePalette.effectiveBase); assertEquals(writes, h.target.writes);
        }
    }
    @Test public void pickerCancelRestoresDraftAndClosingEditorWithPickerOpenDoesNotTouchClosedDraft() {
        try (Harness h = new Harness()) {
            var editor = h.open(); var input = editor.fields.get("light.accent"); input.setText("#123456");
            button(editor.getWindow().getDecorView(), "Choose color").performClick();
            input.setText("#ABCDEF"); org.robolectric.shadows.ShadowAlertDialog.getLatestAlertDialog().cancel();
            Shadows.shadowOf(Looper.getMainLooper()).idle(); assertEquals("#123456", input.getText().toString());
            button(editor.getWindow().getDecorView(), "Choose color").performClick(); input.setText("#654321"); editor.cancel();
            Shadows.shadowOf(Looper.getMainLooper()).idle(); assertFalse(editor.isShowing()); assertEquals(0, h.target.writes);
        }
    }
    @Test public void systemMoreContrastCannotBeBypassedByNormalPreferenceAndPreviewDoesNotRecolorEditorButtons() {
        try (Harness h = new Harness()) {
            h.signals = new NativeAppearanceSystem.Signals(true, true, true, true, true, true); h.refresh();
            var editor = h.open(); int chrome = editor.apply.getCurrentTextColor();
            editor.fields.get("light.muted").setText("#555555"); h.render(); assertFalse(editor.apply.isEnabled());
            editor.commit(false); assertEquals(0, h.target.writes); assertEquals(chrome, editor.apply.getCurrentTextColor());
            editor.fields.get("light.muted").setText(""); editor.fields.get("light.background").setText("#181818"); h.render();
            assertEquals(chrome, editor.apply.getCurrentTextColor()); assertEquals(0, h.target.writes);
            NativeDomainPresentation preview = org.robolectric.util.ReflectionHelpers.getField(editor, "preview");
            assertNull(preview.ui.appearanceRuntime); assertSame(h.runtime, h.ui.appearanceRuntime);
            assertEquals(preview.snapshot().themePalette.color("--focus-ring"), preview.ui.focusRing());
        }
    }
}
