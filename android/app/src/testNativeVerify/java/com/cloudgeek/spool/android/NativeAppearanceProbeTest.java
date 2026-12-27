package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.content.Intent;
import android.os.Looper;
import android.provider.Settings;
import android.text.Editable;
import android.view.View;
import android.widget.EditText;
import android.widget.ScrollView;
import android.widget.TextView;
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
@Config(sdk = 35)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeAppearanceProbeTest {
    private ActivityController<NativeVisualProbeActivity> scene(String kind) { return scene(kind, false); }
    private ActivityController<NativeVisualProbeActivity> scene(String kind, boolean dark) {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        Intent intent = new Intent(RuntimeEnvironment.getApplication(), NativeVisualProbeActivity.class)
                .putExtra("screen", "typography").putExtra("case", kind).putExtra("locale", "en").putExtra("appearance_candidate", true)
                .putExtra("dark", dark);
        return Robolectric.buildActivity(NativeVisualProbeActivity.class, intent).setup();
    }
    private void frames(NativeVisualProbeActivity activity) {
        for (int i = 0; i < 6; i++) { NativeMarkwonHistoryTest.layout(activity.findViewById(android.R.id.content)); Shadows.shadowOf(Looper.getMainLooper()).idle(); }
    }
    private JSONObject typography(NativeVisualProbeActivity activity) throws Exception { return activity.snapshot().getJSONObject("typography"); }
    private JSONObject appearance(NativeVisualProbeActivity activity) throws Exception { return activity.snapshot().getJSONObject("appearance"); }

    @Test public void pureColorCodePaletteShapeAndMotionDoNotMeasureOrRebuildComposer() throws Exception {
        try (ActivityController<NativeVisualProbeActivity> controller = scene("components")) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity);
            EditText input = (EditText) activity.typographyView("input"); input.requestFocus(); input.setSelection(2, 8); Editable editable = input.getText();
            JSONObject before = typography(activity); long p = appearance(activity).getLong("paletteRevision");
            assertEquals(NativeAppearancePreferences.Update.SAVED, activity.updateAppearance("palette", new JSONObject("{\"theme_style\":\"custom\",\"custom_colors\":{\"base\":\"spool\",\"light\":{\"text\":\"#234C37\"}}}")));
            frames(activity); JSONObject color = typography(activity);
            assertEquals(android.graphics.Color.parseColor("#234C37"), ((TextView) activity.typographyView("paragraph")).getCurrentTextColor());
            assertTrue(appearance(activity).getLong("paletteRevision") > p);
            assertEquals(before.getLong("typographyRevision"), color.getLong("typographyRevision")); assertEquals(before.getLong("layoutRevision"), color.getLong("layoutRevision"));
            assertEquals(before.getInt("measurements"), color.getInt("measurements")); assertEquals(before.getInt("applications"), color.getInt("applications"));
            activity.updateAppearance("code", new JSONObject("{\"code_theme\":\"dark\"}"));
            activity.updateAppearance("layout", new JSONObject("{\"corner_style\":\"rounded\"}"));
            activity.updateAppearance("accessibility", new JSONObject("{\"motion\":\"reduce\"}")); frames(activity);
            JSONObject after = typography(activity); assertEquals(color.getInt("measurements"), after.getInt("measurements"));
            assertEquals(color.getLong("layoutRevision"), after.getLong("layoutRevision")); assertEquals(color.getInt("anchorRestores"), after.getInt("anchorRestores"));
            assertSame(input, activity.typographyView("input")); assertSame(editable, input.getText()); assertEquals(2, input.getSelectionStart()); assertEquals(8, input.getSelectionEnd());
        }
    }
    @Test @Config(sdk = {26, 27, 28, 29, 30, 31, 32})
    public void legacyPlatformsLaunchBaselineAndAppearanceScenesAndCancelDraft() throws Exception {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        for (String screen : new String[] {"login", "workspace", "typography"}) {
            Intent intent = new Intent(RuntimeEnvironment.getApplication(), NativeVisualProbeActivity.class)
                    .putExtra("screen", screen).putExtra("case", "components").putExtra("locale", "en");
            try (ActivityController<NativeVisualProbeActivity> controller = Robolectric.buildActivity(NativeVisualProbeActivity.class, intent).setup()) {
                NativeVisualProbeActivity activity = controller.get(); frames(activity);
                assertEquals(screen, activity.snapshot().getString("screen"));
                assertFalse(activity.snapshot().has("appearance"));
                if (screen.equals("typography")) assertFalse(typography(activity).has("error"));
            }
        }
        try (ActivityController<NativeVisualProbeActivity> controller = scene("components")) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity);
            assertFalse(typography(activity).has("error"));
            activity.beginAppearanceDraft(); activity.previewAppearance(new JSONObject("{\"theme_style\":\"paper\"}"));
            activity.onBackPressed(); assertFalse(appearance(activity).getBoolean("draft"));
            assertEquals("spool", activity.appearanceSnapshot().preferences.value("palette", "theme_style"));
        }
    }

    @Test @Config(sdk = {33, 35}, shadows = NativeWikiReaderTest.BackDispatcher.class)
    public void predictiveBackCancelsDraftAndUnregistersTheSavedCallbackOnDestroy() throws Exception {
        try (ActivityController<NativeVisualProbeActivity> controller = scene("components")) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity);
            NativeWikiReaderTest.BackDispatcher dispatcher = org.robolectric.shadow.api.Shadow.extract(activity.getOnBackInvokedDispatcher());
            assertNotNull(dispatcher.registered);
            activity.beginAppearanceDraft(); activity.previewAppearance(new JSONObject("{\"theme_style\":\"paper\"}"));
            dispatcher.registered.onBackInvoked(); assertFalse(appearance(activity).getBoolean("draft"));
            assertEquals("spool", activity.appearanceSnapshot().preferences.value("palette", "theme_style"));
            controller.pause().stop().destroy(); assertNull(dispatcher.registered);
        }
    }

    @Test public void builtinsRetainCustomColorsButDoNotApplyThemToCandidateOrDraft() throws Exception {
        JSONObject colors = new JSONObject("{\"base\":\"spool\",\"light\":{\"text\":\"#234C37\",\"background\":\"#F7FAF8\"},"
                + "\"dark\":{\"text\":\"#D6EADD\",\"background\":\"#17211C\"}}");
        // 探针测试重绑定与保稿；夹具必须先满足正式两变体校验，不能使用已被拒绝的旧色对。
        assertTrue(NativeThemePalette.validate(colors, false));
        for (boolean dark : new boolean[] {false, true}) try (ActivityController<NativeVisualProbeActivity> controller = scene("components", dark)) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity);
            TextView paragraph = (TextView) activity.typographyView("paragraph");
            int customText = android.graphics.Color.parseColor(dark ? "#D6EADD" : "#234C37");
            activity.updateAppearance("palette", new JSONObject().put("theme_style", "custom").put("custom_colors", colors)); frames(activity);
            assertEquals(customText, paragraph.getCurrentTextColor());
            String retainedColors = activity.appearanceSnapshot().preferences.group("palette").getJSONObject("custom_colors").toString();
            for (String style : new String[] {"spool", "paper"}) {
                activity.updateAppearance("palette", new JSONObject().put("theme_style", style)); frames(activity);
                assertEquals(builtin(style, dark).color("--text"), paragraph.getCurrentTextColor());
                assertEquals(retainedColors, activity.appearanceSnapshot().preferences.group("palette").getJSONObject("custom_colors").toString());
                activity.updateAppearance("palette", new JSONObject().put("theme_style", "custom")); frames(activity);
                assertEquals(customText, paragraph.getCurrentTextColor());
            }
            int writes = appearance(activity).getInt("writes"), events = appearance(activity).getInt("events");
            activity.beginAppearanceDraft(); activity.previewAppearance(new JSONObject("{\"theme_style\":\"spool\"}"));
            android.widget.LinearLayout preview = (android.widget.LinearLayout) activity.typographyView("appearance-preview");
            TextView previewText = (TextView) preview.getChildAt(0);
            EditText previewInput = (EditText) activity.typographyView("appearance-preview-input");
            for (String style : new String[] {"spool", "paper"}) {
                activity.previewAppearance(new JSONObject().put("theme_style", "custom"));
                assertEquals(customText, previewText.getCurrentTextColor()); assertEquals(customText, previewInput.getCurrentTextColor());
                assertEquals(android.graphics.Color.parseColor(dark ? "#17211C" : "#F7FAF8"),
                        ((android.graphics.drawable.ColorDrawable) preview.getBackground()).getColor());
                activity.previewAppearance(new JSONObject().put("theme_style", style));
                // 每套内置风格采用自己的正式解析结果，不再把暖纸当作经典的同色别名。
                NativeThemePalette.Result expected = builtin(style, dark);
                assertEquals(expected.color("--text"), previewText.getCurrentTextColor()); assertEquals(expected.color("--text"), previewInput.getCurrentTextColor());
                assertEquals(expected.color("--surface"), ((android.graphics.drawable.ColorDrawable) preview.getBackground()).getColor());
                assertEquals(retainedColors, activity.appearanceDraftSnapshot().group("palette").getJSONObject("custom_colors").toString());
            }
            assertEquals(writes, appearance(activity).getInt("writes")); assertEquals(events, appearance(activity).getInt("events"));
            assertEquals(customText, paragraph.getCurrentTextColor()); activity.cancelAppearanceDraft();
        }
    }

    @Test public void customTextSurvivesImmediateAndDeferredRoleRebindingsWithoutNewAppearanceEvents() throws Exception {
        try (ActivityController<NativeVisualProbeActivity> controller = scene("components")) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity);
            TextView paragraph = (TextView) activity.typographyView("paragraph");
            TextView last = (TextView) activity.typographyView("reading-11");
            ScrollView scroll = (ScrollView) activity.typographyView("scroll");
            activity.updateAppearance("palette", new JSONObject("{\"theme_style\":\"custom\",\"custom_colors\":{\"base\":\"spool\","
                    + "\"light\":{\"text\":\"#234C37\"},\"dark\":{\"text\":\"#D6EADD\"}}}")); frames(activity);
            activity.selectTypography("large"); frames(activity);
            assertEquals(android.graphics.Color.parseColor("#234C37"), paragraph.getCurrentTextColor());
            activity.getIntent().putExtra("theme", "dark"); activity.appearanceSnapshot(); frames(activity);
            assertEquals(14f, last.getTextSize(), .01f);
            NativeAppearanceSnapshot before = activity.appearanceSnapshot(); int events = appearance(activity).getInt("events");
            int applications = typography(activity).getInt("applications");
            scroll.scrollTo(0, scroll.getChildAt(0).getHeight()); frames(activity);
            assertEquals(18f, last.getTextSize(), .01f); assertEquals(android.graphics.Color.parseColor("#D6EADD"), last.getCurrentTextColor());
            assertTrue(typography(activity).getInt("applications") > applications);
            assertSame(before, activity.appearanceSnapshot()); assertEquals(events, appearance(activity).getInt("events"));
        }
    }

    @Test public void densityLocallyRemeasuresAndKeepsLogicalReadingAnchorAndTextSize() throws Exception {
        try (ActivityController<NativeVisualProbeActivity> controller = scene("components")) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity);
            ScrollView scroll = (ScrollView) activity.typographyView("scroll"); scroll.scrollTo(0, activity.typographyView("reading-5").getTop() + 10); frames(activity);
            View anchor = null;
            for (int i = 0; i < 12; i++) { View row = activity.typographyView("reading-" + i); if (offset(row, scroll) + row.getHeight() > 0) { anchor = row; break; } }
            assertNotNull(anchor); int position = offset(anchor, scroll); JSONObject before = typography(activity);
            activity.updateAppearance("layout", new JSONObject("{\"density\":\"comfortable\"}")); frames(activity); JSONObject after = typography(activity);
            assertEquals(before.getLong("typographyRevision"), after.getLong("typographyRevision")); assertTrue(after.getLong("layoutRevision") > before.getLong("layoutRevision"));
            assertTrue(after.getInt("measurements") > before.getInt("measurements")); assertEquals(position, offset(anchor, scroll)); assertEquals("normal", after.getString("textSize"));
            activity.updateAppearance("reading", new JSONObject("{\"reading_font\":\"serif\",\"reading_spacing\":\"relaxed\"}")); frames(activity);
            assertTrue(typography(activity).getLong("typographyRevision") > after.getLong("typographyRevision"));
        }
    }
    @Test public void nativeIUIAndUnsubmittedInputSurviveAppearanceAndTypographyEvents() throws Exception {
        try (ActivityController<NativeVisualProbeActivity> controller = scene("iui")) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity);
            View renderer = activity.typographyView("iui"); EditText input = firstInput(renderer); assertNotNull(input);
            input.setText("Unsubmitted appearance draft"); input.requestFocus(); input.setSelection(2, 7); frames(activity); Editable text = input.getText();
            int events = typography(activity).getInt("iuiEvents");
            activity.updateAppearance("palette", new JSONObject("{\"theme_style\":\"forest\"}")); activity.updateAppearance("reading", new JSONObject("{\"reading_font\":\"serif\"}"));
            activity.selectTypography("large"); frames(activity);
            assertSame(renderer, activity.typographyView("iui")); assertSame(text, input.getText()); assertEquals("Unsubmitted appearance draft", input.getText().toString());
            assertEquals(2, input.getSelectionStart()); assertEquals(7, input.getSelectionEnd()); assertTrue(input.hasFocus()); assertEquals(events, typography(activity).getInt("iuiEvents"));
        }
    }
    @Test public void isolatedDraftCancelFailureConflictAndOverwriteNeverLoseOtherGroupsOrSize() throws Exception {
        try (ActivityController<NativeVisualProbeActivity> controller = scene("components")) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity);
            int writes = appearance(activity).getInt("writes"), events = appearance(activity).getInt("events");
            activity.beginAppearanceDraft(); activity.previewAppearance(new JSONObject("{\"theme_style\":\"paper\"}"));
            assertEquals(writes, appearance(activity).getInt("writes")); assertEquals(events, appearance(activity).getInt("events"));
            assertEquals("spool", activity.appearanceSnapshot().preferences.value("palette", "theme_style"));
            activity.onBackPressed(); assertFalse(appearance(activity).getBoolean("draft")); assertEquals(writes, appearance(activity).getInt("writes"));
            activity.beginAppearanceDraft();
            activity.dispatchKeyEvent(new android.view.KeyEvent(android.view.KeyEvent.ACTION_DOWN, android.view.KeyEvent.KEYCODE_ESCAPE));
            activity.dispatchKeyEvent(new android.view.KeyEvent(android.view.KeyEvent.ACTION_UP, android.view.KeyEvent.KEYCODE_ESCAPE));
            assertFalse(appearance(activity).getBoolean("draft")); assertEquals(writes, appearance(activity).getInt("writes"));
            activity.beginAppearanceDraft(); activity.previewAppearance(new JSONObject("{\"theme_style\":\"mist\"}"));
            activity.failAppearanceSave(true); assertEquals(NativeAppearancePreferences.Update.SAVE_FAILED, activity.commitAppearanceDraft(false));
            assertEquals("mist", activity.appearanceDraftSnapshot().value("palette", "theme_style"));
            activity.failAppearanceSave(false); activity.updateAppearance("reading", new JSONObject("{\"reading_font\":\"serif\"}")); activity.selectTypography("large");
            activity.updateAppearance("palette", new JSONObject("{\"theme_style\":\"forest\"}"));
            assertTrue(appearance(activity).getBoolean("conflict")); assertEquals(NativeAppearancePreferences.Update.CONFLICT, activity.commitAppearanceDraft(false));
            assertEquals(NativeAppearancePreferences.Update.SAVED, activity.commitAppearanceDraft(true));
            assertEquals("large", activity.appearanceSnapshot().textSize); assertEquals("serif", activity.appearanceSnapshot().preferences.value("reading", "reading_font"));
            assertEquals("mist", activity.appearanceSnapshot().preferences.value("palette", "theme_style")); assertFalse(appearance(activity).getBoolean("draft"));
        }
    }
    @Test public void configurationAndForegroundSystemReviewDoNotRebuildAndDestroyStopsEvents() throws Exception {
        try (ActivityController<NativeVisualProbeActivity> controller = scene("components")) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity); View input = activity.typographyView("input"); JSONObject before = typography(activity);
            Settings.Global.putFloat(activity.getContentResolver(), Settings.Global.ANIMATOR_DURATION_SCALE, 0f); Shadows.shadowOf(Looper.getMainLooper()).idle(); frames(activity);
            assertTrue(activity.appearanceSnapshot().reduceMotion); assertSame(input, activity.typographyView("input")); assertEquals(before.getInt("measurements"), typography(activity).getInt("measurements"));
            controller.pause(); Settings.Global.putFloat(activity.getContentResolver(), Settings.Global.ANIMATOR_DURATION_SCALE, 1f); controller.resume(); frames(activity);
            assertFalse(activity.appearanceSnapshot().reduceMotion);
            android.content.res.Configuration original = new android.content.res.Configuration(activity.getResources().getConfiguration());
            android.util.DisplayMetrics originalMetrics = new android.util.DisplayMetrics(); originalMetrics.setTo(activity.getResources().getDisplayMetrics());
            android.content.res.Configuration config = new android.content.res.Configuration(original); config.fontScale += .2f;
            try {
                activity.getResources().updateConfiguration(config, originalMetrics); activity.onConfigurationChanged(config); frames(activity);
                assertTrue(typography(activity).getLong("typographyRevision") > before.getLong("typographyRevision")); assertSame(input, activity.typographyView("input"));
            } finally {
                // Resources 的缩放转换缓存跨场景复用，测试必须显式恢复自己的系统配置。
                activity.getResources().updateConfiguration(original, originalMetrics); activity.onConfigurationChanged(original);
            }
            controller.pause().stop().destroy(); int events = appearance(activity).getInt("events");
            Settings.Global.putFloat(activity.getContentResolver(), Settings.Global.ANIMATOR_DURATION_SCALE, 0f); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals(events, appearance(activity).getInt("events"));
        }
    }
    private static NativeThemePalette.Result builtin(String style, boolean dark) {
        return NativeThemePalette.resolve(style, dark, "spool", java.util.Map.of(), java.util.Map.of(), false, false);
    }
    private static int offset(View row, View viewport) { int[] a = new int[2], b = new int[2]; row.getLocationOnScreen(a); viewport.getLocationOnScreen(b); return a[1] - b[1]; }
    private static EditText firstInput(View view) {
        if (view instanceof EditText) return (EditText) view;
        if (view instanceof android.view.ViewGroup) { android.view.ViewGroup group = (android.view.ViewGroup) view;
            for (int i = 0; i < group.getChildCount(); i++) { EditText found = firstInput(group.getChildAt(i)); if (found != null) return found; } }
        return null;
    }
}
