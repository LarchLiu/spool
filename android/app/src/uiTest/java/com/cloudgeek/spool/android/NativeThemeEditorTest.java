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
    @Test public void latePreviewAfterApplyOrCancelNeverReadsClosedDraftOrWritesAgain() {
        for (boolean apply : new boolean[] {true, false}) try (Harness h = new Harness()) {
            var editor = h.open(); editor.fields.get("light.accent").setText("#123456");
            if (apply) editor.commit(false); else editor.cancel();
            assertFalse(editor.isShowing());
            // 真机的帧回调可能先于异步 OnDismiss；迟到刷新必须是无操作。
            editor.renderPreview(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals(apply ? 1 : 0, h.target.writes); assertEquals(0, h.library.snapshot().themes.size());
            assertEquals(apply ? "custom" : "spool", h.preferences.snapshot().value("palette", "theme_style"));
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
    private static void assertJsonObject(JSONObject expected, JSONObject actual) {
        assertEquals(expected.length(), actual.length());
        for (var keys = expected.keys(); keys.hasNext();) {
            String key = keys.next(); assertTrue(actual.has(key));
            if (expected.opt(key) instanceof JSONObject) assertJsonObject(expected.optJSONObject(key), actual.optJSONObject(key));
            else assertEquals(expected.opt(key), actual.opt(key));
        }
    }
    @Test public void savedInactiveThemeOpensAsDraftAndSavingCreatesCopyWithoutApplyingOrChangingOriginal() {
        try (Harness h = new Harness(); NativeThemeLibrarySection section = new NativeThemeLibrarySection(h.ui, h.preferences, h.library)) {
            var active = h.library.create(NativeThemeLibraryTest.theme("Theme A"));
            var other = h.library.create(NativeThemeFile.parse("{\"version\":1,\"name\":\"Theme B\",\"base\":\"paper\"}"));
            h.preferences.applySavedTheme(h.library, active.id, active.revision);
            h.controller.get().setContentView(section);
            int writes = h.target.writes; JSONObject palette = h.preferences.snapshot().group("palette");
            android.view.View card = null;
            for (int index = 0; index < section.records.getChildCount(); index++) {
                var candidate = section.records.getChildAt(index);
                if (texts(candidate).stream().anyMatch(text -> text.getText().toString().equals("Theme B"))) card = candidate;
            }
            assertNotNull(card); var edit = button(card, "Edit theme"); assertNotNull(edit); edit.performClick();
            var editor = section.editor; assertNotNull(editor); assertTrue(editor.isShowing());
            assertEquals("Theme B", editor.name.getText().toString());
            assertEquals("paper", editor.draft.preview().group("palette").optJSONObject("custom_colors").optString("base"));
            assertJsonObject(palette, h.preferences.snapshot().group("palette")); assertEquals(writes, h.target.writes);
            assertEquals(2, h.library.snapshot().themes.size());
            editor.name.setText("Theme B copy"); editor.saveTheme();
            assertEquals(3, h.library.snapshot().themes.size());
            var original = h.library.snapshot().themes.stream().filter(record -> record.id.equals(other.id)).findFirst().orElseThrow();
            assertEquals(other.revision, original.revision); assertEquals("Theme B", original.theme.name);
            assertEquals("paper", original.theme.base); assertJsonObject(palette, h.preferences.snapshot().group("palette"));
            assertEquals(writes, h.target.writes); editor.cancel();
        }
    }

    @Test public void everyColorPickerNamesItsVariantAndRoleInAllThreeLanguages() {
        for (String locale : List.of("zh-CN", "en", "ja")) try (Harness h = new Harness()) {
            h.ui.refreshPresentation(h.runtime.snapshot(), locale); var editor = h.open(); h.render();
            for (var text : texts(editor.getWindow().getDecorView())) {
                if (text instanceof android.widget.Button && text.getText().toString().equals(h.ui.t("Advanced colors"))) text.performClick();
            }
            h.render();
            java.util.Set<String> labels = new java.util.HashSet<>();
            for (var entry : editor.fields.entrySet()) {
                var row = (android.view.ViewGroup) entry.getValue().getParent();
                var picker = (android.widget.Button) row.getChildAt(1);
                var node = picker.createAccessibilityNodeInfo();
                try {
                    String label = node.getContentDescription().toString(); assertTrue(labels.add(label));
                    assertEquals(entry.getValue().getContentDescription() + ": " + h.ui.t("Choose color"), label);
                    assertEquals(h.ui.t("Choose color"), picker.getText().toString());
                } finally { node.recycle(); }
            }
            assertEquals(16, labels.size()); assertEquals(0, h.target.writes);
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
    @Test public void failedLibraryDeleteKeepsConfirmationAndShowsFailureUntilRetrySucceeds() {
        try (Harness h = new Harness(); NativeThemeLibrarySection section = new NativeThemeLibrarySection(h.ui, h.preferences, h.library)) {
            h.controller.get().setContentView(section); h.library.create(NativeThemeLibraryTest.theme("Keep on failure"));
            button(section.records, "Delete theme").performClick();
            AlertDialog dialog = org.robolectric.shadows.ShadowAlertDialog.getLatestAlertDialog();
            h.storage.fail = true; dialog.getButton(AlertDialog.BUTTON_POSITIVE).performClick();
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertTrue(dialog.isShowing()); assertEquals(1, h.library.snapshot().themes.size());
            assertTrue(texts(dialog.getWindow().getDecorView()).stream().anyMatch(text -> text.getText().toString().contains(
                    "The theme library could not be saved. Your draft is kept. Try again.")));
            h.storage.fail = false; dialog.getButton(AlertDialog.BUTTON_POSITIVE).performClick();
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertFalse(dialog.isShowing()); assertTrue(h.library.snapshot().themes.isEmpty());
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
    private static List<android.widget.TextView> texts(android.view.View view) {
        List<android.widget.TextView> result = new ArrayList<>();
        if (view instanceof android.widget.TextView) result.add((android.widget.TextView) view);
        if (view instanceof android.view.ViewGroup) {
            var group = (android.view.ViewGroup) view;
            for (int index = 0; index < group.getChildCount(); index++) result.addAll(texts(group.getChildAt(index)));
        }
        return result;
    }
    private static NativeCodeBlock code(android.view.View view) {
        if (view instanceof NativeCodeBlock) return (NativeCodeBlock) view;
        if (view instanceof android.view.ViewGroup) {
            var group = (android.view.ViewGroup) view;
            for (int index = 0; index < group.getChildCount(); index++) { var found = code(group.getChildAt(index)); if (found != null) return found; }
        }
        return null;
    }
    private static void layout(android.view.View view, int width) {
        for (int frame = 0; frame < 3; frame++) {
            view.measure(android.view.View.MeasureSpec.makeMeasureSpec(width, android.view.View.MeasureSpec.EXACTLY),
                    android.view.View.MeasureSpec.makeMeasureSpec(0, android.view.View.MeasureSpec.UNSPECIFIED));
            view.layout(0, 0, width, view.getMeasuredHeight());
            view.getViewTreeObserver().dispatchOnPreDraw();
            Shadows.shadowOf(Looper.getMainLooper()).idle();
        }
    }
    private static void artifact(android.view.View view, String name) throws Exception {
        String directory = System.getenv("SPOOL_P5_PREVIEW_ARTIFACTS");
        if (directory == null || android.os.Build.VERSION.SDK_INT != 35) return;
        java.io.File target = new java.io.File(directory, name + ".png");
        assertTrue(target.getParentFile().isDirectory() || target.getParentFile().mkdirs());
        android.graphics.Bitmap image = android.graphics.Bitmap.createBitmap(view.getWidth(), view.getHeight(), android.graphics.Bitmap.Config.ARGB_8888);
        try (var stream = java.nio.file.Files.newOutputStream(target.toPath())) {
            view.invalidate(); view.draw(new android.graphics.Canvas(image));
            assertTrue(image.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, stream));
        } finally { image.recycle(); }
    }
    private static int listeners(NativeAppearanceRuntime runtime) {
        return ((List<?>) org.robolectric.util.ReflectionHelpers.getField(runtime, "listeners")).size();
    }
    @Test public void bothVariantsMountProductionMessagesMarkdownCodeAndComposerWithoutUsingTheHostRuntime() {
        try (Harness h = new Harness()) {
            int before = listeners(h.runtime); var editor = h.open(); h.render();
            assertFalse(editor.lightPreview.runtime.snapshot().dark); assertTrue(editor.darkPreview.runtime.snapshot().dark);
            for (NativeThemeDraftPreview preview : List.of(editor.lightPreview, editor.darkPreview)) {
                assertSame(preview.presentation, preview.ui.chatPresentation);
                assertTrue(NativeMarkdown.chatPlaintext(preview.user.content.getChildAt(0)));
                assertTrue(texts(preview.assistant).stream().anyMatch(text -> text.getText().toString().contains("A readable interface")));
                assertNotNull(code(preview.assistant));
                assertEquals("Preview input", preview.composer.input.getContentDescription().toString());
                assertNotSame(h.runtime, preview.presentation.appearanceRuntime());
                assertTrue(preview.getVisibility() == android.view.View.VISIBLE);
            }
            assertEquals(0, h.target.writes);
            editor.cancel(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals(before, listeners(h.runtime));
            for (NativeThemeDraftPreview preview : List.of(editor.lightPreview, editor.darkPreview)) {
                assertNull(preview.ui.chatPresentation); assertEquals(0, listeners(preview.runtime));
            }
        }
    }
    @Test public void paletteFramesPreserveBothComposerBuffersSelectionsAndCompositionWithoutTextOrLayoutInvalidation() {
        try (Harness h = new Harness()) {
            var editor = h.open(); h.render();
            for (NativeThemeDraftPreview preview : List.of(editor.lightPreview, editor.darkPreview)) {
                layout(preview, h.ui.dp(360));
                preview.composer.input.setText("Synthetic draft stays here");
                preview.composer.input.setSelection(2, 8);
            }
            var light = editor.lightPreview; var dark = editor.darkPreview;
            android.text.Editable buffer = light.composer.input.getText();
            Object composing = new Object(); buffer.setSpan(composing, 3, 7, android.text.Spanned.SPAN_COMPOSING | android.text.Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
            long typography = light.runtime.snapshot().typographyRevision, geometry = light.runtime.snapshot().layoutRevision;
            long palette = light.runtime.snapshot().paletteRevision, outer = h.runtime.snapshot().paletteRevision;
            var user = light.user; var assistant = light.assistant; var composer = light.composer;
            editor.fields.get("light.accent").setText("#397257"); editor.fields.get("dark.accent").setText("#7AC49D"); h.render();
            assertSame(user, light.user); assertSame(assistant, light.assistant); assertSame(composer, light.composer);
            assertSame(buffer, composer.input.getText()); assertEquals(2, composer.input.getSelectionStart()); assertEquals(8, composer.input.getSelectionEnd());
            assertEquals(3, buffer.getSpanStart(composing)); assertEquals(7, buffer.getSpanEnd(composing));
            assertEquals("Synthetic draft stays here", dark.composer.input.getText().toString());
            assertEquals(typography, light.runtime.snapshot().typographyRevision); assertEquals(geometry, light.runtime.snapshot().layoutRevision);
            assertTrue(light.runtime.snapshot().paletteRevision > palette); assertEquals(outer, h.runtime.snapshot().paletteRevision);
            assertEquals(0, h.target.writes);
            light.composer.send.performClick(); light.composer.add.performClick(); assertEquals(0, h.target.writes);
            assertEquals("Synthetic draft stays here", composer.input.getText().toString());
        }
    }
    private static void changeLanguage(Harness h, String locale) {
        h.ui.refreshPresentation(h.runtime.snapshot(), locale);
        h.runtime.refresh("light", new NativeTypographyPreferences.Snapshot("normal", 0), h.preferences.snapshot(), h.signals,
                h.controller.get().getResources().getConfiguration(), h.controller.get().getResources().getDisplayMetrics(), 360, locale);
        Shadows.shadowOf(Looper.getMainLooper()).idle();
    }
    @Test public void openPreviewsFollowHostLanguageWithoutReplacingComposerDrafts() {
        try (Harness h = new Harness()) {
            var editor = h.open(); h.render();
            for (var preview : List.of(editor.lightPreview, editor.darkPreview)) {
                preview.composer.input.setText("Synthetic draft"); preview.composer.input.setSelection(2, 8);
                preview.composer.input.getText().setSpan(this, 3, 7, android.text.Spanned.SPAN_COMPOSING | android.text.Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
            }
            var lightBuffer = editor.lightPreview.composer.input.getText();
            var darkBuffer = editor.darkPreview.composer.input.getText();
            for (String locale : List.of("ja", "zh-CN", "en")) {
                changeLanguage(h, locale);
                for (var preview : List.of(editor.lightPreview, editor.darkPreview)) {
                    assertEquals(locale, preview.ui.locale);
                    assertEquals(NativeText.translate("Preview input", locale), preview.composer.input.getHint().toString());
                    assertEquals(NativeText.translate("Preview input", locale), preview.composer.input.getContentDescription().toString());
                    assertTrue(texts(preview.user).stream().anyMatch(text -> text.getText().toString().contains(NativeText.translate("Example message", locale))));
                    assertTrue(texts(preview.assistant).stream().anyMatch(text -> text.getText().toString().contains(NativeText.translate("A readable interface keeps your choices independent.", locale))));
                    assertSame(preview == editor.lightPreview ? lightBuffer : darkBuffer, preview.composer.input.getText());
                    assertEquals("Synthetic draft", preview.composer.input.getText().toString());
                    assertEquals(2, preview.composer.input.getSelectionStart()); assertEquals(8, preview.composer.input.getSelectionEnd());
                    assertEquals(3, preview.composer.input.getText().getSpanStart(this)); assertEquals(7, preview.composer.input.getText().getSpanEnd(this));
                }
            }
            assertEquals(0, h.target.writes);
        }
    }
    @Test public void expandedDisclosureAnnouncementsFollowHostLanguageWithoutCollapsing() {
        try (Harness h = new Harness()) {
            var editor = h.open(); h.render();
            var expand = button(editor.getWindow().getDecorView(), "Advanced colors"); assertNotNull(expand);
            expand.performClick(); assertTrue(editor.fields.get("light.text").isShown());
            for (String locale : List.of("ja", "zh-CN", "en")) {
                changeLanguage(h, locale);
                assertTrue(editor.fields.get("light.text").isShown());
                String label = NativeText.translate("Light variant", locale) + ": " + NativeText.translate("Advanced colors", locale);
                String state = NativeText.translate("Expanded", locale);
                if (android.os.Build.VERSION.SDK_INT >= 30) {
                    assertEquals(label, expand.getContentDescription().toString()); assertEquals(state, expand.getStateDescription().toString());
                } else assertEquals(label + ", " + state, expand.getContentDescription().toString());
            }
        }
    }
    @Test public void footerSaveRevealsSuccessAndFailureFeedbackFromTopOfEditor() {
        org.robolectric.RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        try (Harness h = new Harness()) {
            var editor = h.open(); h.render();
            var scroll = (android.widget.ScrollView) org.robolectric.util.ReflectionHelpers.getField(editor, "scroll");
            editor.name.setText("Feedback copy"); editor.name.clearFocus();
            for (boolean failure : new boolean[] {false, true}) {
                h.storage.fail = failure; scroll.scrollTo(0, 0); editor.save.performClick(); h.render();
                assertTrue("保存结果必须滚入可见区域", scroll.getScrollY() > 0);
                android.graphics.Rect visible = new android.graphics.Rect(); assertTrue(editor.status.getGlobalVisibleRect(visible));
                assertTrue(visible.height() > 0); assertEquals(1, h.library.snapshot().themes.size());
                if (!failure) assertEquals("Theme library saved.", editor.status.getText().toString());
                else assertNotEquals("Theme library saved.", editor.status.getText().toString());
            }
        }
    }
    @Test public void openPreviewsFollowLatestIndependentTextAndCodePreferencesAndKeepCodeModeSeparateFromUI() throws Exception {
        try (Harness h = new Harness()) {
            var editor = h.open(); h.render();
            var lightCode = code(editor.lightPreview.assistant); var darkCode = code(editor.darkPreview.assistant);
            assertNotNull(lightCode); assertNotNull(darkCode);
            assertNotEquals(lightCode.code.getCurrentTextColor(), darkCode.code.getCurrentTextColor());
            h.preferences.update("code", new JSONObject().put("code_theme", "light"));
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals(lightCode.code.getCurrentTextColor(), darkCode.code.getCurrentTextColor());
            h.runtime.refresh("light", new NativeTypographyPreferences.Snapshot("large", 1), h.preferences.snapshot(), h.signals,
                    h.controller.get().getResources().getConfiguration(), h.controller.get().getResources().getDisplayMetrics(), 360, "en");
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals("large", editor.lightPreview.runtime.snapshot().textSize); assertEquals("large", editor.darkPreview.runtime.snapshot().textSize);
            assertFalse(editor.lightPreview.runtime.snapshot().dark); assertTrue(editor.darkPreview.runtime.snapshot().dark);
            assertEquals(1, h.target.writes); assertEquals("spool", h.preferences.snapshot().value("palette", "theme_style"));
        }
    }
    @Test public void syntheticNarrowLargeTextPreviewsKeepThreeLanguageContentAndReadableInks() throws Exception {
        org.robolectric.RuntimeEnvironment.setQualifiers("w320dp-h900dp-mdpi");
        for (String locale : List.of("zh-CN", "en", "ja")) try (Harness h = new Harness()) {
            var resources = h.controller.get().getResources();
            Configuration config = new Configuration(resources.getConfiguration()); config.fontScale = 1.5f;
            resources.updateConfiguration(config, resources.getDisplayMetrics());
            h.runtime.refresh("light", new NativeTypographyPreferences.Snapshot("large", 1), h.preferences.snapshot(), h.signals,
                    config, resources.getDisplayMetrics(), 320, locale);
            h.ui.refreshPresentation(h.runtime.snapshot(), locale);
            var editor = h.open(); h.render();
            for (NativeThemeDraftPreview preview : List.of(editor.lightPreview, editor.darkPreview)) {
                layout(preview, h.ui.dp(320));
                var snapshot = preview.runtime.snapshot();
                assertTrue(preview.composer.box.getRight() <= preview.composer.getWidth());
                assertTrue(preview.getMeasuredHeight() > 0);
                assertEquals(NativeText.translate("Preview input", locale), preview.composer.input.getHint().toString());
                android.text.Layout hint = org.robolectric.util.ReflectionHelpers.getField(preview.composer.input, "mHintLayout");
                assertNotNull(hint);
                int available = preview.composer.input.getHeight() - preview.composer.input.getPaddingTop() - preview.composer.input.getPaddingBottom();
                assertTrue(locale + ": 正式预览的多行提示必须完整显示", available + 1 >= hint.getHeight());
                String foreground = String.format(java.util.Locale.ROOT, "#%06X", preview.composer.input.getCurrentTextColor() & 0xffffff);
                assertTrue(NativePaletteColor.contrastRatio(foreground, snapshot.themePalette.colors.get("--elevated")) >= 4.5);
                artifact(preview, "native-preview-" + locale + (snapshot.dark ? "-dark" : "-light"));
            }
        }
    }
    @Test public void advancedColorsAreExplicitlyExpandedAndFooterStaysReachableInNarrowOrKeyboardSizedWindows() throws Exception {
        org.robolectric.RuntimeEnvironment.setQualifiers("w320dp-h900dp-mdpi");
        for (String locale : List.of("zh-CN", "en", "ja")) try (Harness h = new Harness()) {
            var resources = h.controller.get().getResources();
            Configuration config = new Configuration(resources.getConfiguration()); config.fontScale = 1.5f;
            resources.updateConfiguration(config, resources.getDisplayMetrics());
            h.runtime.refresh("light", new NativeTypographyPreferences.Snapshot("large", 1), h.preferences.snapshot(), h.signals,
                    config, resources.getDisplayMetrics(), 320, locale);
            h.ui.refreshPresentation(h.runtime.snapshot(), locale);
            var editor = h.open(); h.render();
            var advanced = button(editor.getWindow().getDecorView(), h.ui.t("Advanced colors"));
            assertNotNull(advanced); assertFalse(editor.fields.get("light.text").isShown());
            advanced.performClick(); assertTrue(editor.fields.get("light.text").isShown());
            advanced.performClick(); assertFalse(editor.fields.get("light.text").isShown());
            android.view.View window = editor.getWindow().getDecorView();
            for (int height : new int[] {900, 360}) {
                for (int frame = 0; frame < 3; frame++) {
                    Shadows.shadowOf(Looper.getMainLooper()).idle();
                    window.measure(android.view.View.MeasureSpec.makeMeasureSpec(h.ui.dp(320), android.view.View.MeasureSpec.EXACTLY),
                            android.view.View.MeasureSpec.makeMeasureSpec(h.ui.dp(height), android.view.View.MeasureSpec.EXACTLY));
                    window.layout(0, 0, h.ui.dp(320), h.ui.dp(height));
                    window.getViewTreeObserver().dispatchOnPreDraw();
                }
                // 连同装饰和 inset 一起缩窗，且不让排队的原窗口 traversal 覆盖夹具。
                assertEquals(h.ui.dp(320), window.getWidth()); assertEquals(h.ui.dp(height), window.getHeight());
                artifact(window, "native-editor-" + locale + "-" + height);
                for (android.widget.Button action : List.of(editor.apply, editor.save, button(window, h.ui.t("Cancel")))) {
                    String label = locale + "/" + height + "/" + action.getText();
                    android.graphics.Rect bounds = new android.graphics.Rect(); assertTrue(label, action.getGlobalVisibleRect(bounds));
                    assertTrue(label + " height=" + bounds.height() + ", measured=" + action.getHeight(), bounds.height() >= h.ui.dp(48));
                    assertTrue(label + " width=" + bounds.width(), bounds.width() >= h.ui.dp(48));
                    int[] position = new int[2]; window.getLocationOnScreen(position);
                    assertTrue(label, bounds.bottom <= position[1] + window.getHeight());
                }
            }
            assertEquals(android.view.WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE,
                    editor.getWindow().getAttributes().softInputMode & android.view.WindowManager.LayoutParams.SOFT_INPUT_MASK_ADJUST);
        }
    }
    private static void syntheticDoubleSystemFont(Harness h, String locale) {
        // 这是 Robolectric 合成配置，不代表真机系统大字或真实 IME 验收。
        var resources = h.controller.get().getResources();
        Configuration config = new Configuration(resources.getConfiguration()); config.fontScale = 2.0f;
        resources.updateConfiguration(config, resources.getDisplayMetrics());
        h.runtime.refresh("light", new NativeTypographyPreferences.Snapshot("large", 1), h.preferences.snapshot(), h.signals,
                config, resources.getDisplayMetrics(), 320, locale);
        h.ui.refreshPresentation(h.runtime.snapshot(), locale);
        assertEquals(2.0f, resources.getConfiguration().fontScale, 0.001f);
    }
    private static void layoutWindow(android.view.View window, int width, int height) {
        // 排队的原窗口 traversal 必须先执行，再施加本次合成窄屏或键盘剩余尺寸。
        for (int frame = 0; frame < 3; frame++) {
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            window.measure(android.view.View.MeasureSpec.makeMeasureSpec(width, android.view.View.MeasureSpec.EXACTLY),
                    android.view.View.MeasureSpec.makeMeasureSpec(height, android.view.View.MeasureSpec.EXACTLY));
            window.layout(0, 0, width, height); window.getViewTreeObserver().dispatchOnPreDraw();
        }
        assertEquals(width, window.getWidth()); assertEquals(height, window.getHeight());
    }
    private static void assertCompleteText(android.widget.TextView text, String label) {
        android.text.Layout lines = text.getLayout(); assertNotNull(label, lines);
        assertTrue(label, text.length() > 0); assertTrue(label, lines.getLineCount() > 0);
        assertEquals(label + "：末尾字符不能因最大行数丢失", text.length(), lines.getLineEnd(lines.getLineCount() - 1));
        int width = text.getWidth() - text.getCompoundPaddingLeft() - text.getCompoundPaddingRight();
        int height = text.getHeight() - text.getCompoundPaddingTop() - text.getCompoundPaddingBottom();
        assertTrue(label + "：末行必须完整容纳，实际=" + height + "，文字=" + lines.getHeight(), height + 1 >= lines.getHeight());
        for (int line = 0; line < lines.getLineCount(); line++) {
            assertEquals(label + "：不能靠省略号隐藏文本", 0, lines.getEllipsisCount(line));
            assertTrue(label + "：第 " + line + " 行左侧不能裁字", lines.getLineLeft(line) >= -1);
            assertTrue(label + "：第 " + line + " 行右侧不能裁字，实际=" + width + "，文字=" + lines.getLineRight(line),
                    lines.getLineRight(line) <= width + 1);
        }
    }
    private static void assertFullyVisible(android.view.View view, String label) {
        android.graphics.Rect visible = new android.graphics.Rect(); assertTrue(label, view.getGlobalVisibleRect(visible));
        assertEquals(label + "：纵向不能被父容器裁切", view.getHeight(), visible.height());
        assertEquals(label + "：横向不能被父容器裁切", view.getWidth(), visible.width());
    }
    @Test public void syntheticDoubleSystemFontKeepsActualThreeLanguagePreviewTextAndHintsUnclippedAtEditorWidth() {
        org.robolectric.RuntimeEnvironment.setQualifiers("w320dp-h900dp-mdpi");
        for (String locale : List.of("zh-CN", "en", "ja")) try (Harness h = new Harness()) {
            syntheticDoubleSystemFont(h, locale); var editor = h.open(); h.render();
            var window = editor.getWindow().getDecorView(); layoutWindow(window, h.ui.dp(320), h.ui.dp(900));
            for (var preview : List.of(editor.lightPreview, editor.darkPreview)) {
                var body = texts(preview.user.content).get(0);
                var prose = texts(preview.assistant).stream().filter(text -> text.getText().toString().contains(
                        h.ui.t("A readable interface keeps your choices independent."))).findFirst().orElseThrow();
                assertEquals(h.ui.t("Example message"), body.getText().toString());
                assertCompleteText(body, locale + "/用户正文"); assertCompleteText(prose, locale + "/助手正文");
                var input = preview.composer.input;
                float sp = NativeTypography.resolve("text.input", "large").fontSizeSp;
                float expected = android.util.TypedValue.applyDimension(android.util.TypedValue.COMPLEX_UNIT_SP, sp,
                        input.getResources().getDisplayMetrics());
                assertEquals(expected, input.getTextSize(), 0.1f);
                assertTrue("必须实际应用系统字号，而非只设置配置字段", input.getTextSize() > sp * input.getResources().getDisplayMetrics().density + 1);
                assertEquals(h.ui.t("Preview input"), input.getHint().toString()); assertEquals("", input.getText().toString());
                android.text.Layout hint = org.robolectric.util.ReflectionHelpers.getField(input, "mHintLayout"); assertNotNull(hint);
                int available = input.getHeight() - input.getCompoundPaddingTop() - input.getCompoundPaddingBottom();
                assertTrue(locale + "/真实编辑器宽度内提示末行不能裁切", available + 1 >= hint.getHeight());
                assertEquals(input.getHint().length(), hint.getLineEnd(hint.getLineCount() - 1));
                for (int line = 0; line < hint.getLineCount(); line++) assertEquals(0, hint.getEllipsisCount(line));
                input.setText(h.ui.t("Example message"));
            }
            layoutWindow(window, h.ui.dp(320), h.ui.dp(900));
            for (var preview : List.of(editor.lightPreview, editor.darkPreview)) {
                assertCompleteText(preview.composer.input, locale + "/真实输入文本");
                assertTrue(preview.composer.input.getBottom() <= preview.composer.bottom.getTop());
                assertTrue(preview.getWidth() < window.getWidth());
            }
            assertEquals(0, h.target.writes); assertTrue(h.library.snapshot().themes.isEmpty());
        }
    }
    @Test public void syntheticDoubleSystemFontKeepsThreeLanguageFooterLabelsAndLastColorReachableInKeyboardSizedWindow() {
        org.robolectric.RuntimeEnvironment.setQualifiers("w320dp-h900dp-mdpi");
        for (String locale : List.of("zh-CN", "en", "ja")) try (Harness h = new Harness()) {
            syntheticDoubleSystemFont(h, locale); var editor = h.open(); h.render();
            var window = editor.getWindow().getDecorView();
            for (var text : texts(window)) if (text instanceof android.widget.Button && text.getText().toString().equals(h.ui.t("Advanced colors"))) text.performClick();
            var last = editor.fields.get("dark.border"); assertTrue(last.isShown());
            var scroll = (android.widget.ScrollView) org.robolectric.util.ReflectionHelpers.getField(editor, "scroll");
            for (int height : new int[] {900, 360, 900}) {
                layoutWindow(window, h.ui.dp(320), h.ui.dp(height));
                for (var action : List.of(editor.apply, editor.save, button(window, h.ui.t("Cancel")))) {
                    String label = locale + "/" + height + "/" + action.getText();
                    assertCompleteText(action, label); assertFullyVisible(action, label);
                    assertTrue(label, action.getWidth() >= h.ui.dp(48)); assertTrue(label, action.getHeight() >= h.ui.dp(48));
                    var node = action.createAccessibilityNodeInfo();
                    try {
                        assertEquals(action.getText().toString(), node.getText().toString());
                        assertTrue(label, node.isClickable()); assertTrue(label, node.isEnabled()); assertTrue(label, node.isVisibleToUser());
                        assertTrue(label, (node.getActions() & android.view.accessibility.AccessibilityNodeInfo.ACTION_CLICK) != 0);
                    } finally { node.recycle(); }
                }
                assertTrue(locale + "/" + height + "：键盘剩余空间必须保留可滚动正文", scroll.getHeight() > 0);
                assertTrue(last.requestFocus());
                last.requestRectangleOnScreen(new android.graphics.Rect(0, 0, last.getWidth(), last.getHeight()), true);
                assertTrue(locale + "/" + height + "：高级颜色最后一项必须可滚达", scroll.getScrollY() > 0);
                assertFullyVisible(last, locale + "/" + height + "/最后一个颜色输入");
                var node = last.createAccessibilityNodeInfo();
                try {
                    assertTrue(node.isEditable()); assertTrue(node.isFocused()); assertTrue(node.isVisibleToUser());
                    assertEquals(h.ui.t("Dark variant") + ": " + h.ui.t("Control border"), node.getContentDescription().toString());
                } finally { node.recycle(); }
            }
            assertEquals(0, h.target.writes); assertTrue(h.library.snapshot().themes.isEmpty());
            assertEquals(android.view.WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE,
                    editor.getWindow().getAttributes().softInputMode & android.view.WindowManager.LayoutParams.SOFT_INPUT_MASK_ADJUST);
        }
    }
    @Test public void systemMoreContrastCannotBeBypassedByNormalPreferenceAndPreviewDoesNotRecolorEditorButtons() {
        try (Harness h = new Harness()) {
            h.signals = new NativeAppearanceSystem.Signals(true, true, true, true, true, true); h.refresh();
            var editor = h.open(); int chrome = editor.apply.getCurrentTextColor();
            for (NativeThemeDraftPreview preview : List.of(editor.lightPreview, editor.darkPreview)) {
                var snapshot = preview.runtime.snapshot();
                assertTrue(snapshot.moreContrast);
                String ink = String.format(java.util.Locale.ROOT, "#%06X", preview.composer.input.getCurrentHintTextColor() & 0xffffff);
                assertTrue(NativePaletteColor.contrastRatio(ink, snapshot.themePalette.colors.get("--elevated")) >= 7);
                var body = texts(preview.user.content).get(0);
                ink = String.format(java.util.Locale.ROOT, "#%06X", body.getCurrentTextColor() & 0xffffff);
                assertTrue(NativePaletteColor.contrastRatio(ink, snapshot.themePalette.colors.get("--soft")) >= 7);
            }
            editor.fields.get("light.muted").setText("#555555"); h.render(); assertFalse(editor.apply.isEnabled());
            editor.commit(false); assertEquals(0, h.target.writes); assertEquals(chrome, editor.apply.getCurrentTextColor());
            editor.fields.get("light.muted").setText(""); editor.fields.get("light.background").setText("#181818"); h.render();
            assertEquals(chrome, editor.apply.getCurrentTextColor()); assertEquals(0, h.target.writes);
            for (NativeThemeDraftPreview preview : List.of(editor.lightPreview, editor.darkPreview)) {
                assertNotSame(h.runtime, preview.runtime);
                assertSame(preview.runtime, preview.ui.appearanceRuntime);
                assertEquals(preview.runtime.snapshot().themePalette.color("--focus-ring"), preview.ui.focusRing());
            }
            assertSame(h.runtime, h.ui.appearanceRuntime);
        }
    }
}
