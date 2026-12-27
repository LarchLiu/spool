package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.content.Intent;
import android.os.Looper;
import java.io.PrintWriter;
import java.io.StringWriter;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.Shadows;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeThemeEditorProbeTest {
    private ActivityController<NativeThemeEditorProbeActivity> scene(String locale, String size) { return scene(locale, size, false); }
    private ActivityController<NativeThemeEditorProbeActivity> scene(String locale, String size, boolean manual) { return scene(locale, size, manual, false); }
    private ActivityController<NativeThemeEditorProbeActivity> scene(String locale, String size, boolean manual, boolean persistent) {
        RuntimeEnvironment.setQualifiers("w411dp-h900dp-mdpi");
        Intent intent = new Intent(RuntimeEnvironment.getApplication(), NativeThemeEditorProbeActivity.class)
                .putExtra("locale", locale).putExtra("text_size", size).putExtra("manual", manual).putExtra("persistent", persistent);
        var controller = Robolectric.buildActivity(NativeThemeEditorProbeActivity.class, intent).setup();
        Shadows.shadowOf(Looper.getMainLooper()).idle();
        return controller;
    }
    private JSONObject dump(NativeThemeEditorProbeActivity activity, String... args) throws Exception {
        StringWriter output = new StringWriter(); activity.dump("", null, new PrintWriter(output), args);
        String line = output.toString().trim();
        assertTrue(line.startsWith(NativeThemeEditorProbeActivity.MARKER));
        return new JSONObject(line.substring(NativeThemeEditorProbeActivity.MARKER.length()));
    }
    @Test public void explicitPersistentSceneRestoresSavedColorsAndLibraryAcrossActivityInstances() throws Exception {
        String palette, themeId;
        try (var controller = scene("en", "normal", false, true)) {
            var activity = controller.get();
            assertEquals("package-private", activity.snapshot().getString("storageMode"));
            activity.command("color"); activity.command("save"); activity.command("apply");
            var state = activity.snapshot();
            assertTrue(state.isNull("writes")); assertTrue(state.isNull("libraryWrites"));
            assertEquals("custom", state.getString("themeStyle")); assertEquals(1, state.getInt("themes"));
            palette = state.getJSONObject("palette").toString(); themeId = state.getJSONArray("themeIds").getString(0);
        }
        try (var controller = scene("en", "normal", false, true)) {
            var state = controller.get().snapshot();
            assertEquals(palette, state.getJSONObject("palette").toString());
            assertEquals(themeId, state.getJSONArray("themeIds").getString(0));
            assertTrue(state.getBoolean("showing")); assertFalse(state.getBoolean("formalGate"));
        }
    }
    @Test public void missingOrUnsupportedLocaleFallsBackWithoutCrashing() throws Exception {
        for (String locale : new String[] {null, "fr"}) try (var controller = scene(locale, "normal")) {
            JSONObject snapshot = controller.get().snapshot();
            assertEquals("en", snapshot.getString("locale"));
            assertTrue(snapshot.getBoolean("showing")); assertFalse(snapshot.has("error"));
        }
    }
    @Test public void imeReportAndFooterWidthsAreAvailableOnEverySupportedSdk() throws Exception {
        try (var controller = scene("en", "normal")) {
            JSONObject snapshot = controller.get().snapshot();
            assertTrue(snapshot.has("imeVisible")); assertTrue(snapshot.has("imeBottom"));
            for (String action : new String[] {"apply", "save", "cancel"})
                assertTrue(snapshot.getJSONObject("footer").getJSONObject(action).has("visibleWidth"));
        }
    }
    @Test public void threeLocalesUseProductionEditorWithMemoryStorageAndClosedFormalGate() throws Exception {
        for (String locale : new String[] {"en", "zh-CN", "ja"}) try (var controller = scene(locale, "large")) {
            JSONObject snapshot = controller.get().snapshot();
            assertEquals(locale, snapshot.getString("locale")); assertEquals("large", snapshot.getString("textSize"));
            assertTrue(snapshot.getBoolean("showing")); assertFalse(snapshot.has("error"));
            assertFalse(snapshot.getBoolean("formalGate")); assertEquals(0, snapshot.getInt("writes"));
            assertEquals(0, snapshot.getInt("libraryWrites")); assertEquals(0, snapshot.getInt("themes"));
        }
    }
    @Test public void manualSessionRedactsInputAndKeepsCompositionDuringColorAndSizeChanges() throws Exception {
        try (var controller = scene("zh-CN", "normal", true)) {
            var activity = controller.get();
            var editor = (NativeThemeEditor) org.robolectric.shadows.ShadowDialog.getLatestDialog();
            var input = editor.lightPreview.composer.input;
            input.requestFocus();
            var connection = input.onCreateInputConnection(new android.view.inputmethod.EditorInfo());
            assertNotNull(connection); assertTrue(connection.setComposingText("zhongwenceshi", 1));
            var before = activity.snapshot().getJSONObject("light");
            assertFalse(before.has("value")); assertEquals(0, before.getInt("composingStart"));
            assertEquals(input.length(), before.getInt("composingEnd")); assertEquals(64, before.getString("textDigest").length());
            for (String action : new String[] {"color", "text-large", "text-normal"}) {
                activity.command(action); Shadows.shadowOf(Looper.getMainLooper()).idle();
                var after = activity.snapshot().getJSONObject("light");
                assertFalse(after.has("value"));
                for (String key : new String[] {"inputId", "bufferId", "textLength", "textDigest", "selectionStart", "selectionEnd", "composingStart", "composingEnd"})
                    assertEquals(key, before.get(key), after.get(key));
            }
            String token = activity.snapshot().getString("token");
            for (String action : new String[] {"draft", "grow", "save", "apply", "capture"})
                assertTrue(dump(activity, "spool-p5", action, token).has("error"));
            assertEquals(0, activity.snapshot().getInt("writes")); assertEquals(0, activity.snapshot().getInt("libraryWrites"));
            assertTrue(connection.finishComposingText());
            assertEquals(-1, activity.snapshot().getJSONObject("light").getInt("composingStart"));
            assertFalse(activity.snapshot().toString().contains("zhongwenceshi"));
        }
    }
    @Test public void tokenProtectedActionsPreserveDraftAndSaveApplyRemainIndependent() throws Exception {
        try (var controller = scene("en", "normal")) {
            var activity = controller.get(); var initial = dump(activity, "spool-p5", "snapshot");
            var rejected = dump(activity, "spool-p5", "color", "not-this-process"); assertTrue(rejected.has("error"));
            assertEquals(0, activity.snapshot().getInt("writes"));
            String token = initial.getString("token");
            dump(activity, "spool-p5", "draft", token); var before = activity.snapshot().getJSONObject("light");
            dump(activity, "spool-p5", "color", token); Shadows.shadowOf(Looper.getMainLooper()).idle();
            var after = activity.snapshot().getJSONObject("light");
            for (String key : new String[] {"inputId", "bufferId", "value", "selectionStart", "selectionEnd"}) assertEquals(before.get(key), after.get(key));
            assertTrue(after.getLong("paletteRevision") > before.getLong("paletteRevision"));
            assertEquals(before.getLong("typographyRevision"), after.getLong("typographyRevision"));
            assertEquals(before.getLong("layoutRevision"), after.getLong("layoutRevision"));
            dump(activity, "spool-p5", "save", token); var saved = activity.snapshot();
            assertEquals(0, saved.getInt("writes")); assertEquals(1, saved.getInt("libraryWrites"));
            assertEquals(1, saved.getInt("themes")); assertTrue(saved.getBoolean("showing"));
            dump(activity, "spool-p5", "apply", token); var applied = activity.snapshot();
            assertEquals(1, applied.getInt("writes")); assertEquals("custom", applied.getString("themeStyle"));
            assertFalse(applied.getBoolean("showing")); assertEquals(1, applied.getInt("themes"));
        }
    }
}
