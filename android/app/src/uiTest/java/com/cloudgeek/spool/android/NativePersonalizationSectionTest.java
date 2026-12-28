package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.Context;
import android.content.SharedPreferences;
import android.graphics.Rect;
import android.os.Looper;
import android.view.View;
import android.view.ViewGroup;
import android.widget.FrameLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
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
import org.robolectric.shadows.ShadowAlertDialog;
import org.robolectric.util.ReflectionHelpers;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativePersonalizationSectionTest {
    private static final class AppearanceStorage implements NativeAppearancePreferences.Storage {
        final Map<String, String> values = new LinkedHashMap<>();
        final Set<String> failures = new LinkedHashSet<>(), unavailable = new LinkedHashSet<>();
        int writes;
        boolean mutate;
        public String read(String group) {
            if (unavailable.contains(group)) throw new IllegalStateException("Unavailable");
            return values.get(group);
        }
        public boolean save(String group, String value) {
            writes++;
            if (!failures.contains(group) || mutate) values.put(group, value);
            return !failures.contains(group);
        }
    }
    private static final class TextStorage implements NativeTypographyPreferences.Storage {
        String value;
        boolean fail, mutate, unavailable;
        int writes;
        public String read() {
            if (unavailable) throw new IllegalStateException("Unavailable");
            return value;
        }
        public boolean save(String next) { writes++; if (!fail || mutate) value = next; return !fail; }
    }
    private static void idle() { Shadows.shadowOf(Looper.getMainLooper()).idle(); }
    private static void layout(View view) {
        view.measure(View.MeasureSpec.makeMeasureSpec(360, View.MeasureSpec.EXACTLY),
                View.MeasureSpec.makeMeasureSpec(720, View.MeasureSpec.EXACTLY));
        view.layout(0, 0, 360, 720);
        idle();
    }
    private static final class Harness implements AutoCloseable {
        final ActivityController<Activity> controller;
        final AppearanceStorage storage = new AppearanceStorage();
        final TextStorage textStorage = new TextStorage();
        final NativeAppearancePreferences appearance = new NativeAppearancePreferences(storage);
        final NativeTypographyPreferences typography = new NativeTypographyPreferences(textStorage);
        final NativeAppearanceRuntime runtime = new NativeAppearanceRuntime(new NativeTypographyRuntime());
        final NativeAppearancePreferences.Subscription runtimeAppearance;
        final NativeTypographyPreferences.Subscription runtimeTypography;
        final NativeUi parent;
        final NativePersonalizationSection section;
        final ScrollView scroll;
        Harness() { this("en"); }
        Harness(String locale) { this(locale, null); }
        Harness(String locale, String readingWidth) {
            if (readingWidth != null) {
                storage.values.put("reading", "{\"version\":1,\"reading\":{\"reading_width\":\"" + readingWidth + "\"}}");
                appearance.refresh();
            }
            RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
            controller = Robolectric.buildActivity(Activity.class).setup();
            parent = new NativeUi(controller.get(), false, locale);
            parent.appearanceRuntime = runtime;
            refresh();
            runtimeAppearance = appearance.subscribe(ignored -> refresh());
            runtimeTypography = typography.subscribe(ignored -> refresh());
            section = new NativePersonalizationSection(parent, appearance, typography);
            scroll = new ScrollView(controller.get());
            scroll.addView(section);
            controller.get().setContentView(scroll);
            layout(scroll);
        }
        void refresh() {
            runtime.refresh("light", typography.snapshot(), appearance.snapshot(), NativeAppearanceSystem.Signals.defaults(),
                    parent.context.getResources().getConfiguration(), parent.context.getResources().getDisplayMetrics(), 360, parent.locale);
        }
        NativeSelect field(String group, String field) { return section.groups.get(group).fields.get(field); }
        void choose(String group, String field, String value) { choose(field(group, field), value); }
        void choose(NativeSelect select, String value) {
            Rect bounds = new Rect(); select.getDrawingRect(bounds); scroll.offsetDescendantRectToMyCoords(select, bounds);
            scroll.scrollTo(0, bounds.top); layout(scroll);
            select.performClick(); idle();
            NativePopover menu = section.ui.activePopover;
            assertNotNull(menu);
            List<String> values = new ArrayList<>();
            NativeAppearanceSettings.Field model = NativeAppearanceSettings.TEXT_SIZE;
            for (NativeAppearanceSettings.Group group : NativeAppearanceSettings.GROUPS)
                for (NativeAppearanceSettings.Field candidate : group.fields)
                    if (section.groups.get(group.id).fields.get(candidate.id) == select) model = candidate;
            assertEquals(model.options.size(), menu.content.getChildCount());
            for (int i = 0; i < model.options.size(); i++) {
                values.add(model.options.get(i).value);
                assertEquals(section.ui.t(model.options.get(i).label), menu.content.getChildAt(i).getContentDescription());
                assertTrue(menu.content.getChildAt(i).getHeight() >= section.ui.dp(48));
            }
            int index = values.indexOf(value); assertTrue(index >= 0);
            menu.content.getChildAt(index).performClick(); idle();
            assertNull(section.ui.activePopover);
        }
        AlertDialog resetDialog() {
            section.resetAll.performClick(); idle();
            AlertDialog dialog = ShadowAlertDialog.getLatestAlertDialog();
            assertNotNull(dialog); assertTrue(dialog.isShowing());
            return dialog;
        }
        void resetAll() { resetDialog().getButton(AlertDialog.BUTTON_POSITIVE).performClick(); idle(); }
        @Override public void close() {
            section.close(); runtimeAppearance.close(); runtimeTypography.close(); controller.close();
        }
    }

    @Test public void officialEntryOpensP5AndRetainsDisplayModeAndLanguage() {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeSettings.Content content = new NativeSettings.Content(new NativeUi(controller.get(), false),
                    "system", "ja", "test", (theme, language) -> {}, () -> {});
            controller.get().setContentView(content); layout(content);
            assertTrue(NativeSettings.P5_ENABLED);
            assertNotNull(content.personalization);
            assertNotNull(content.personalization.textSize);
            assertNotNull(content.personalization.themes);
            assertEquals(NativeAppearancePreferences.GROUPS, new ArrayList<>(content.personalization.groups.keySet()));
            assertNotNull(content.appearance);
            assertEquals(3, content.appearance.themes.getChildCount());
            assertEquals("ja", content.appearance.language.value());
            content.closePresentation();
        }
    }

    @Test public void serverConnectionSettingsDoNotOfferDevicePersonalization() {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeSettings.Content content = new NativeSettings.Content(new NativeUi(controller.get(), false),
                    "system", "ja", "test", (theme, language) -> {}, () -> {}, false);
            controller.get().setContentView(content); layout(content);
            assertNull(content.appearance);
            assertNull(content.personalization);
            content.closePresentation();
        }
    }

    private static void assertNoLabel(View view, String label) {
        assertNotEquals(label, view.getContentDescription());
        if (view instanceof TextView) assertNotEquals(label, ((TextView) view).getText().toString());
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++)
            assertNoLabel(((ViewGroup) view).getChildAt(i), label);
    }

    @Test public void disabledReadingWidthIsAbsentAndAllLegacyValuesSurviveOtherSettings() throws Exception {
        assertFalse(NativeAppearanceSettings.fieldEnabled("reading", "reading_width"));
        assertTrue(NativeAppearanceSettings.fieldEnabled("reading", "reading_font"));
        assertFalse(NativeAppearanceSettings.fieldEnabled("reading", "unknown"));
        assertFalse(NativeAppearanceSettings.fieldEnabled("unknown", "reading_width"));
        for (String locale : List.of("en", "zh-CN", "ja")) for (String width : List.of("narrow", "normal", "wide"))
            try (Harness h = new Harness(locale, width)) {
                assertNull(h.field("reading", "reading_width"));
                assertNoLabel(h.section, h.section.ui.t("Reading width"));
                assertEquals(width, h.appearance.snapshot().value("reading", "reading_width"));
                assertEquals(0, h.storage.writes);
                h.choose("reading", "reading_font", "serif");
                h.choose("reading", "reading_spacing", "relaxed");
                h.choose("palette", "theme_style", "forest");
                h.choose(h.section.textSize, "large");
                assertEquals(width, h.appearance.snapshot().value("reading", "reading_width"));
                assertEquals(width, new NativeAppearancePreferences(h.storage).snapshot().value("reading", "reading_width"));
                if (!width.equals("normal"))
                    assertEquals(width, new JSONObject(h.storage.values.get("reading")).getJSONObject("reading").getString("reading_width"));
                assertNull(h.field("reading", "reading_width"));
                assertNoLabel(h.section, h.section.ui.t("Reading width"));
            }
    }

    @Test public void everyEnabledSchemaOptionSavesThroughActualSelectControlsWithoutChangingTextSize() {
        try (Harness h = new Harness()) {
            assertEquals(NativeAppearancePreferences.GROUPS, new ArrayList<>(h.section.groups.keySet()));
            List<String> styles = new ArrayList<>();
            for (NativeAppearanceSettings.Option option : NativeAppearanceSettings.GROUPS.get(0).fields.get(0).options)
                styles.add(option.value);
            assertEquals(NativeAppearancePreferences.STYLES, styles);
            h.choose(h.section.textSize, "large");
            for (NativeAppearanceSettings.Group group : NativeAppearanceSettings.GROUPS) {
                assertEquals(group.fields.stream().filter(field -> field.enabled).count(), h.section.groups.get(group.id).fields.size());
                for (NativeAppearanceSettings.Field field : group.fields) {
                    NativeSelect original = h.field(group.id, field.id);
                    if (!field.enabled) { assertNull(original); continue; }
                    assertEquals(h.section.ui.t(field.label), original.getContentDescription());
                    for (NativeAppearanceSettings.Option option : field.options) {
                        h.choose(group.id, field.id, option.value);
                        assertEquals(option.value, h.appearance.snapshot().value(group.id, field.id));
                        assertEquals(option.value, original.value());
                        assertSame(original, h.field(group.id, field.id));
                        assertEquals("large", h.typography.snapshot().textSize);
                    }
                }
            }
            for (NativeAppearanceSettings.Option option : NativeAppearanceSettings.TEXT_SIZE.options) {
                h.choose(h.section.textSize, option.value);
                assertEquals(option.value, h.typography.snapshot().textSize);
            }
            assertEquals("serif", h.appearance.snapshot().value("reading", "reading_font"));
            assertEquals("Personalization saved.", h.section.status.getText().toString());
        }
    }

    @Test public void schemaLabelsAndOptionsUseTheSelectedLocale() {
        for (String locale : List.of("en", "zh-CN", "ja")) try (Harness h = new Harness(locale)) {
            for (NativeAppearanceSettings.Group model : NativeAppearanceSettings.GROUPS) {
                var controls = h.section.groups.get(model.id);
                assertEquals(NativeText.translate(model.resetLabel, locale), controls.reset.getText().toString());
                for (NativeAppearanceSettings.Field field : model.fields) {
                    if (!field.enabled) { assertNull(controls.fields.get(field.id)); continue; }
                    assertEquals(NativeText.translate(field.label, locale), controls.fields.get(field.id).getContentDescription());
                    h.choose(model.id, field.id, field.options.get(0).value);
                }
            }
            if (!locale.equals("en")) {
                assertNotEquals("Personalization", NativeText.translate("Personalization", locale));
                assertNotEquals("Custom colors", NativeText.translate("Custom colors", locale));
                assertNotEquals("Restore text size", h.section.resetTextSize.getText().toString());
            }
        }
    }

    @Test public void groupAndSizeResetsDoNotChangeOtherGroupsOrRebuildControls() {
        try (Harness h = new Harness("en", "wide")) {
            h.choose(h.section.textSize, "large");
            h.choose("palette", "theme_style", "forest");
            h.choose("reading", "reading_font", "serif");
            h.choose("reading", "reading_spacing", "relaxed");
            assertEquals("wide", h.appearance.snapshot().value("reading", "reading_width"));
            assertNull(h.field("reading", "reading_width"));
            h.choose("code", "code_theme", "dark");
            NativeSelect original = h.field("reading", "reading_font");
            h.section.groups.get("reading").reset.performClick();
            assertEquals(NativeAppearancePreferences.defaults("reading").toString(), h.appearance.snapshot().group("reading").toString());
            assertEquals("system", original.value());
            assertSame(original, h.field("reading", "reading_font"));
            assertEquals("forest", h.appearance.snapshot().value("palette", "theme_style"));
            assertEquals("dark", h.appearance.snapshot().value("code", "code_theme"));
            assertEquals("large", h.typography.snapshot().textSize);
            h.section.groups.get("palette").reset.performClick();
            assertEquals("spool", h.appearance.snapshot().value("palette", "theme_style"));
            assertEquals("large", h.typography.snapshot().textSize);
            assertEquals("dark", h.appearance.snapshot().value("code", "code_theme"));
            h.section.resetTextSize.performClick();
            assertEquals(NativeTypography.DEFAULT_TEXT_SIZE, h.typography.snapshot().textSize);
            assertEquals("dark", h.appearance.snapshot().value("code", "code_theme"));
        }
    }

    @Test public void failedSavesRestoreLastSavedSelectionsAndAllowExplicitRetry() {
        try (Harness h = new Harness()) {
            h.storage.failures.add("reading"); h.storage.mutate = true;
            h.choose("reading", "reading_font", "serif");
            assertEquals("system", h.appearance.snapshot().value("reading", "reading_font"));
            assertEquals("system", h.field("reading", "reading_font").value());
            assertEquals(View.VISIBLE, h.section.groups.get("reading").status.getVisibility());
            assertEquals(h.section.ui.t("Personalization could not be saved. Your last saved settings have been restored. Try again."),
                    h.section.status.getText().toString());
            assertTrue(h.field("reading", "reading_font").isEnabled());
            int writes = h.storage.writes;
            h.appearance.refresh(); assertEquals(writes, h.storage.writes);
            h.choose("palette", "theme_style", "forest");
            assertEquals("system", h.field("reading", "reading_font").value());
            h.storage.failures.clear();
            h.choose("reading", "reading_font", "serif");
            assertEquals("serif", h.field("reading", "reading_font").value());
            assertEquals(View.GONE, h.section.groups.get("reading").status.getVisibility());
            h.textStorage.fail = true; h.textStorage.mutate = true;
            h.choose(h.section.textSize, "large");
            assertEquals("normal", h.section.textSize.value());
            assertEquals("normal", h.typography.snapshot().textSize);
            int textWrites = h.textStorage.writes;
            h.typography.refresh(); assertEquals(textWrites, h.textStorage.writes);
            h.textStorage.fail = false;
            h.choose(h.section.textSize, "large");
            assertEquals("large", h.typography.snapshot().textSize);
        }
    }

    @Test public void unreadableTextStorageDoesNotTurnAnUnverifiedDefaultIntoResetSuccess() {
        try (Harness h = new Harness()) {
            h.textStorage.value = "large";
            h.textStorage.unavailable = true;
            h.textStorage.fail = true;
            h.section.resetTextSize.performClick();
            assertTrue(h.textStorage.writes > 0);
            assertEquals("large", h.textStorage.value);
            assertEquals(h.section.ui.t("Personalization could not be saved. Your last saved settings have been restored. Try again."),
                    h.section.status.getText().toString());
            h.resetAll();
            assertTrue(h.section.status.getText().toString().contains("Text size"));
            assertEquals(View.VISIBLE, h.section.retryReset.getVisibility());
            h.textStorage.unavailable = false;
            h.textStorage.fail = false;
            h.section.retryReset.performClick();
            assertEquals("normal", h.textStorage.value);
            assertEquals(View.GONE, h.section.retryReset.getVisibility());
        }
    }

    @Test public void closeDismissesASelectMenuEvenWhenTheSectionStaysAttached() {
        try (Harness h = new Harness()) {
            h.section.textSize.performClick(); idle();
            NativePopover menu = h.section.ui.activePopover;
            assertNotNull(menu);
            assertTrue(menu.isShowing());
            h.section.close(); idle();
            assertTrue(h.section.isAttachedToWindow());
            assertFalse(menu.isShowing());
            assertNull(h.section.ui.activePopover);
        }
    }

    @Test public void futureGroupsAndUnavailableStorageAreExplicitAndDoNotBlockOtherGroups() {
        try (Harness h = new Harness()) {
            h.storage.values.put("reading", "{\"version\":2,\"reading\":{\"future\":true}}");
            h.storage.unavailable.add("layout"); h.appearance.refresh();
            assertFalse(h.field("reading", "reading_font").isEnabled());
            assertFalse(h.section.groups.get("reading").reset.isEnabled());
            assertEquals(h.section.ui.t("These preferences were saved by a newer version and are read-only here."),
                    h.section.groups.get("reading").status.getText().toString());
            int writes = h.storage.writes;
            h.field("reading", "reading_font").performClick();
            assertNull(h.section.ui.activePopover);
            h.section.groups.get("reading").reset.performClick();
            assertEquals(writes, h.storage.writes);
            assertFalse(h.field("layout", "density").isEnabled());
            assertEquals(h.section.ui.t("Personalization could not be saved. Your last saved settings have been restored. Try again."),
                    h.section.groups.get("layout").status.getText().toString());
            h.choose("code", "code_theme", "dark");
            h.choose(h.section.textSize, "large");
            assertEquals("dark", h.appearance.snapshot().value("code", "code_theme"));
            assertEquals("large", h.typography.snapshot().textSize);
            assertTrue(h.storage.values.get("reading").contains("future"));
        }
    }

    @Test public void resetAllRequiresConfirmationAndReportsEveryPartialFailureWithWorkingRetries() throws Exception {
        try (Harness h = new Harness()) {
            h.choose(h.section.textSize, "large");
            h.choose("palette", "theme_style", "forest");
            h.choose("reading", "reading_font", "serif");
            String reading = h.storage.values.get("reading");
            h.choose("code", "code_theme", "dark");
            h.choose("layout", "density", "compact");
            h.choose("accessibility", "motion", "reduce");
            int writes = h.storage.writes, textWrites = h.textStorage.writes;
            AlertDialog dialog = h.resetDialog();
            assertEquals(writes, h.storage.writes); assertEquals(textWrites, h.textStorage.writes);
            dialog.getButton(AlertDialog.BUTTON_NEGATIVE).performClick(); idle();
            assertEquals(writes, h.storage.writes); assertEquals(textWrites, h.textStorage.writes);
            h.storage.values.put("reading", "{\"version\":2,\"reading\":{\"future\":true}}");
            h.appearance.refresh();
            h.storage.failures.add("code"); h.textStorage.fail = true;
            h.resetAll();
            assertEquals("spool", h.appearance.snapshot().value("palette", "theme_style"));
            assertEquals("normal", h.appearance.snapshot().value("layout", "density"));
            assertEquals("system", h.appearance.snapshot().value("accessibility", "motion"));
            assertEquals("serif", h.appearance.snapshot().value("reading", "reading_font"));
            assertEquals("dark", h.appearance.snapshot().value("code", "code_theme"));
            assertEquals("large", h.typography.snapshot().textSize);
            assertEquals(h.section.ui.t("Some preferences could not be reset: {groups}. Retry those groups.",
                    "groups", "Text size, Text and reading, Code appearance"), h.section.status.getText().toString());
            assertTrue(h.section.groups.get("code").reset.isEnabled());
            assertEquals(View.VISIBLE, h.section.retryReset.getVisibility());
            h.storage.values.put("reading", reading); h.storage.failures.clear(); h.textStorage.fail = false;
            h.appearance.refresh();
            h.appearance.update("palette", new JSONObject().put("theme_style", "paper"));
            int beforeRetry = h.storage.writes;
            h.section.retryReset.performClick();
            assertEquals(2, h.storage.writes - beforeRetry);
            assertEquals("paper", h.appearance.snapshot().value("palette", "theme_style"));
            assertEquals("system", h.appearance.snapshot().value("reading", "reading_font"));
            assertEquals("auto", h.appearance.snapshot().value("code", "code_theme"));
            assertEquals("normal", h.typography.snapshot().textSize);
            assertEquals("Personalization saved.", h.section.status.getText().toString());
            assertEquals(View.GONE, h.section.retryReset.getVisibility());
            h.resetAll();
            for (String group : NativeAppearancePreferences.GROUPS)
                assertEquals(NativeAppearancePreferences.defaults(group).toString(), h.appearance.snapshot().group(group).toString());
            assertEquals("All personalization was restored.", h.section.status.getText().toString());
        }
    }

    @Test public void individualGroupAndSizeResetsClearOldFailureSummaries() {
        try (Harness h = new Harness()) {
            h.choose(h.section.textSize, "large");
            h.choose("code", "code_theme", "dark");
            h.storage.failures.add("code"); h.textStorage.fail = true;
            h.resetAll(); assertEquals(View.VISIBLE, h.section.retryReset.getVisibility());
            h.section.groups.get("code").reset.performClick();
            assertEquals(View.GONE, h.section.retryReset.getVisibility());
            assertEquals(h.section.ui.t("Personalization could not be saved. Your last saved settings have been restored. Try again."),
                    h.section.status.getText().toString());
            h.resetAll(); assertEquals(View.VISIBLE, h.section.retryReset.getVisibility());
            h.section.resetTextSize.performClick();
            assertEquals(View.GONE, h.section.retryReset.getVisibility());
            assertEquals(h.section.ui.t("Personalization could not be saved. Your last saved settings have been restored. Try again."),
                    h.section.status.getText().toString());
        }
    }

    @Test public void builtinsKeepExistingCustomColorsWithoutOfferingAnEditorAndClearOnlyTheActiveLink() throws Exception {
        try (Harness h = new Harness("ja")) {
            JSONObject colors = new JSONObject("{\"base\":\"forest\",\"light\":{\"accent\":\"#397257\"}}");
            assertEquals(NativeAppearancePreferences.Update.SAVED, h.appearance.update("palette", new JSONObject()
                    .put("theme_style", "custom").put("custom_colors", colors)));
            h.appearance.update("palette", new JSONObject().put("active_theme_id", "existing-theme"));
            assertEquals("custom", h.field("palette", "theme_style").value());
            assertEquals(h.section.ui.t("Custom colors"), ((TextView) h.field("palette", "theme_style").getChildAt(0)).getText().toString());
            String custom = h.appearance.snapshot().group("palette").getJSONObject("custom_colors").toString();
            h.choose("palette", "theme_style", "paper");
            JSONObject palette = h.appearance.snapshot().group("palette");
            assertEquals(custom, palette.getJSONObject("custom_colors").toString());
            assertFalse(palette.has("active_theme_id"));
            h.section.groups.get("reading").reset.performClick();
            assertEquals(custom, h.appearance.snapshot().group("palette").getJSONObject("custom_colors").toString());
            h.resetDialog().getButton(AlertDialog.BUTTON_NEGATIVE).performClick(); idle();
            assertTrue(h.appearance.snapshot().group("palette").has("custom_colors"));
            h.section.groups.get("palette").reset.performClick();
            assertFalse(h.appearance.snapshot().group("palette").has("custom_colors"));
            assertEquals("spool", h.appearance.snapshot().value("palette", "theme_style"));
        }
    }

    @Test public void allResetTouchesOnlyNewGroupsAndSizeNotModeLanguageNotificationsSidebarOrSavedThemes() throws Exception {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            Context context = controller.get();
            SharedPreferences old = context.getSharedPreferences("p5-local-test", Context.MODE_PRIVATE);
            SharedPreferences grouped = context.getSharedPreferences("p5-group-test", Context.MODE_PRIVATE);
            old.edit().clear().putString("theme", "dark").putString("language", "ja")
                    .putString("text_size", "large").putBoolean("notifications", false).putString("sidebar", "collapsed").commit();
            grouped.edit().clear().putString("saved_themes", "keep-user-library").commit();
            NativeAppearancePreferences appearance = new NativeAppearancePreferences(grouped);
            NativeTypographyPreferences typography = new NativeTypographyPreferences(old);
            appearance.update("reading", new JSONObject().put("reading_font", "serif"));
            appearance.update("palette", new JSONObject().put("theme_style", "forest"));
            NativePersonalizationSection section = new NativePersonalizationSection(new NativeUi(context, true, "ja"), appearance, typography);
            ScrollView scroll = new ScrollView(context); scroll.addView(section); controller.get().setContentView(scroll); layout(scroll);
            try {
                section.resetAll.performClick(); idle();
                ShadowAlertDialog.getLatestAlertDialog().getButton(AlertDialog.BUTTON_POSITIVE).performClick(); idle();
                assertEquals(NativeText.translate("All personalization was restored.", "ja"), section.status.getText().toString());
                assertEquals("normal", old.getString("text_size", ""));
                assertEquals("dark", old.getString("theme", "")); assertEquals("ja", old.getString("language", ""));
                assertFalse(old.getBoolean("notifications", true)); assertEquals("collapsed", old.getString("sidebar", ""));
                assertEquals("keep-user-library", grouped.getString("saved_themes", ""));
                for (String group : NativeAppearancePreferences.GROUPS)
                    assertEquals(NativeAppearancePreferences.defaults(group).toString(), appearance.snapshot().group(group).toString());
            } finally { section.close(); old.edit().clear().commit(); grouped.edit().clear().commit(); }
        }
    }

    @Test public void subscriptionsDetachReattachAndCloseWithoutRetainingAnOpenConfirmation() throws Exception {
        try (Harness h = new Harness()) {
            List<?> appearanceListeners = ReflectionHelpers.getField(h.appearance, "listeners");
            List<?> typographyListeners = ReflectionHelpers.getField(h.typography, "listeners");
            int attachedAppearance = appearanceListeners.size(), attachedTypography = typographyListeners.size();
            NativeThemeLibrary library = h.section.themes.library;
            int initialRecords = h.section.themes.records.getChildCount();
            NativeThemeFile.Theme savedTheme = NativeThemeFile.parse("{\"version\":1,\"name\":\"Lifecycle\",\"base\":\"spool\"}");
            AlertDialog confirmation = h.resetDialog();
            h.controller.get().setContentView(new FrameLayout(h.controller.get())); idle();
            assertFalse(confirmation.isShowing());
            int detachedAppearance = appearanceListeners.size(), detachedTypography = typographyListeners.size();
            assertTrue(detachedAppearance < attachedAppearance); assertTrue(detachedTypography < attachedTypography);
            library.create(savedTheme); library.create(savedTheme);
            assertEquals(initialRecords, h.section.themes.records.getChildCount());
            h.appearance.update("reading", new JSONObject().put("reading_font", "serif"));
            h.typography.update("large");
            assertEquals("system", h.field("reading", "reading_font").value());
            assertEquals("normal", h.section.textSize.value());
            h.controller.get().setContentView(h.scroll); layout(h.scroll);
            assertEquals(attachedAppearance, appearanceListeners.size()); assertEquals(attachedTypography, typographyListeners.size());
            assertEquals(library.snapshot().themes.size(), h.section.themes.records.getChildCount());
            assertEquals("serif", h.field("reading", "reading_font").value());
            assertEquals("large", h.section.textSize.value());
            h.section.close();
            assertEquals(detachedAppearance, appearanceListeners.size()); assertEquals(detachedTypography, typographyListeners.size());
            int closedRecords = h.section.themes.records.getChildCount(); library.create(savedTheme);
            assertEquals(closedRecords, h.section.themes.records.getChildCount());
            h.appearance.restoreGroup("reading"); h.typography.restoreDefault();
            assertEquals("serif", h.field("reading", "reading_font").value());
            assertEquals("large", h.section.textSize.value());
            int writes = h.storage.writes;
            h.section.groups.get("code").reset.performClick(); assertEquals(writes, h.storage.writes);
        }
    }

    @Test public void paletteOnlyChangesRepaintTheSameSectionWithoutTextOrLayoutInvalidation() {
        try (Harness h = new Harness()) {
            NativeSelect select = h.field("palette", "theme_style");
            TextView label = (TextView) select.getChildAt(0);
            long typographyRevision = h.runtime.snapshot().typographyRevision;
            long layoutRevision = h.runtime.snapshot().layoutRevision;
            h.choose("palette", "theme_style", "forest");
            NativeAppearanceSnapshot next = h.runtime.snapshot();
            assertTrue(next.paletteChanged); assertFalse(next.typographyChanged); assertFalse(next.layoutChanged);
            assertEquals(typographyRevision, next.typographyRevision); assertEquals(layoutRevision, next.layoutRevision);
            assertSame(select, h.field("palette", "theme_style")); assertSame(label, select.getChildAt(0));
            assertSame(next, h.section.presentation.snapshot());
            assertEquals(next.palette.text, label.getCurrentTextColor());
            assertEquals(next.palette.input, h.section.ui.input);
        }
    }
}
