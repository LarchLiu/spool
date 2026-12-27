package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.annotation.Config;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = 35)
public class NativeThemeLibraryTest {
    static final class Storage implements NativeThemeLibrary.Storage {
        String value;
        boolean fail, unavailable, mutate;
        int writes;
        public String read() { if (unavailable) throw new IllegalStateException(); return value; }
        public boolean save(String value) { writes++; if (!fail || mutate) this.value = value; return !fail; }
    }
    static final class AppearanceStorage implements NativeAppearancePreferences.Storage {
        final Map<String, String> values = new LinkedHashMap<>();
        boolean fail;
        int writes;
        public String read(String group) { return values.get(group); }
        public boolean save(String group, String value) { writes++; if (!fail) values.put(group, value); return !fail; }
    }
    static NativeThemeFile.Theme theme(String name) { return NativeThemeFile.parse("{\"version\":1,\"name\":\"" + name + "\",\"base\":\"forest\",\"light\":{},\"dark\":{}}"); }
    @Test public void generatedEditorRolesAndBasesAreAcceptedByStrictParserAndResolveRealPaletteVariables() throws Exception {
        var palette = NativeThemePalette.resolve("spool", false, "spool", Map.of(), Map.of(), false, false);
        java.util.Set<String> roles = new java.util.LinkedHashSet<>();
        for (var role : NativeThemeEditorSettings.ROLES) {
            assertTrue(roles.add(role.id)); assertTrue(palette.colors.containsKey(role.variable));
            JSONObject file = new JSONObject().put("version", 1).put("name", "Contract").put("base", "spool")
                    .put("light", new JSONObject().put(role.id, "#123456"));
            assertEquals("#123456", NativeThemeFile.parse(file.toString()).light.get(role.id));
        }
        assertEquals(8, roles.size());
        var bases = NativeAppearanceSettings.GROUPS.stream().filter(group -> group.id.equals("palette")).findFirst().get().fields.get(0).options;
        assertEquals(NativeAppearancePreferences.STYLES, bases.stream().map(option -> option.value).collect(java.util.stream.Collectors.toList()));
        for (var base : bases) assertEquals(base.value, NativeThemeFile.parse(new JSONObject().put("version", 1).put("name", "Contract").put("base", base.value).toString()).base);
    }
    @Test public void createSameNameDuplicateAndRevisionConflictsRemainIndependent() {
        Storage storage = new Storage(); NativeThemeLibrary library = new NativeThemeLibrary(storage);
        var first = library.create(theme("Same")); var second = library.create(theme("Same"));
        assertNotEquals(first.id, second.id); assertEquals(1, first.revision);
        var renamed = library.rename(first.id, "Renamed", first.revision); assertEquals(2, renamed.revision);
        assertThrows(NativeThemeLibrary.Failure.class, () -> library.remove(first.id, first.revision));
        var copy = library.duplicate(renamed.id, renamed.revision); assertNotEquals(copy.id, renamed.id); assertEquals("Renamed", copy.theme.name);
        library.remove(second.id, second.revision); assertEquals(2, library.snapshot().themes.size());
        assertEquals("Renamed", new NativeThemeLibrary(storage).snapshot().find(first.id).theme.name);
    }
    @Test public void futureAndReadFailuresRetainRecordsWithoutClaimingDeletionOrWriting() {
        Storage storage = new Storage(); NativeThemeLibrary library = new NativeThemeLibrary(storage); var record = library.create(theme("Kept"));
        int writes = storage.writes; storage.value = "{\"version\":2,\"themes\":[]}"; library.refresh();
        assertEquals(NativeThemeLibrary.State.READ_ONLY, library.snapshot().state); assertNotNull(library.snapshot().find(record.id)); assertFalse(library.snapshot().missing("unknown"));
        assertThrows(NativeThemeLibrary.Failure.class, () -> library.create(theme("Blocked"))); assertEquals(writes, storage.writes);
        storage.unavailable = true; library.refresh(); assertEquals(NativeThemeLibrary.State.FAILED, library.snapshot().state); assertFalse(library.snapshot().missing("unknown"));
        assertNotNull(library.snapshot().find(record.id)); assertEquals(writes, storage.writes);
    }
    @Test public void failuresKeepLastSuccessfulRecordsAndAllowExplicitRetryWithoutAdmittingFailedMutation() {
        Storage storage = new Storage(); NativeThemeLibrary library = new NativeThemeLibrary(storage); library.create(theme("Kept"));
        storage.fail = true; assertThrows(NativeThemeLibrary.Failure.class, () -> library.create(theme("Retry"))); assertEquals(1, library.snapshot().themes.size());
        storage.fail = false; library.create(theme("Retry")); assertEquals(2, library.snapshot().themes.size());
        storage.fail = true; storage.mutate = true; assertThrows(NativeThemeLibrary.Failure.class, () -> library.create(theme("Not saved")));
        library.retry(); assertEquals(NativeThemeLibrary.State.FAILED, library.snapshot().state); assertEquals(2, library.snapshot().themes.size());
    }
    @Test public void savedThemeSelectionIsAtomicAndDoesNotWeakenArbitraryPatchValidation() throws Exception {
        Storage storage = new Storage(); NativeThemeLibrary library = new NativeThemeLibrary(storage); var record = library.create(theme("Selected"));
        AppearanceStorage target = new AppearanceStorage(); NativeAppearancePreferences preferences = new NativeAppearancePreferences(target);
        List<NativeAppearancePreferences.Snapshot> events = new ArrayList<>(); preferences.subscribe(events::add);
        assertEquals(NativeAppearancePreferences.Update.INVALID, preferences.update("palette", new JSONObject().put("custom_colors", NativeThemeLibrary.colors(record.theme)).put("active_theme_id", record.id)));
        assertEquals(NativeAppearancePreferences.Update.SAVED, preferences.applySavedTheme(library, record.id, record.revision));
        assertEquals(1, target.writes); assertEquals(1, events.size());
        assertEquals(record.id, events.get(0).value("palette", "active_theme_id")); assertEquals("custom", events.get(0).value("palette", "theme_style"));
        assertEquals("forest", events.get(0).group("palette").getJSONObject("custom_colors").getString("base"));
        library.rename(record.id, "New", record.revision);
        assertEquals(NativeAppearancePreferences.Update.CONFLICT, preferences.applySavedTheme(library, record.id, record.revision)); assertEquals(1, target.writes);
        preferences.restoreGroup("palette"); assertEquals(1, library.snapshot().themes.size());
    }
    @Test public void revisionLimitNeverOverflowsOrOverwritesUnrecognizedRecords() throws Exception {
        Storage storage = new Storage(); NativeThemeLibrary library = new NativeThemeLibrary(storage);
        var record = library.create(theme("Limit"));
        JSONObject root = new JSONObject(storage.value);
        root.getJSONArray("themes").getJSONObject(0).put("revision", NativeThemeLibrary.MAXIMUM_REVISION);
        storage.value = root.toString(); library.refresh();
        assertEquals(NativeThemeLibrary.State.SAVED, library.snapshot().state);
        String before = storage.value; int writes = storage.writes;
        assertThrows(NativeThemeLibrary.Failure.class, () -> library.rename(record.id, "Overflow", NativeThemeLibrary.MAXIMUM_REVISION));
        assertEquals(before, storage.value); assertEquals(writes, storage.writes);
        for (long revision : new long[] {NativeThemeLibrary.MAXIMUM_REVISION + 1, Long.MAX_VALUE}) {
            root.getJSONArray("themes").getJSONObject(0).put("revision", revision);
            storage.value = root.toString(); library.refresh();
            assertEquals(NativeThemeLibrary.State.FAILED, library.snapshot().state);
            assertThrows(NativeThemeLibrary.Failure.class, () -> library.rename(record.id, "Overflow", revision));
            assertEquals(root.toString(), storage.value); assertEquals(writes, storage.writes);
        }
    }
    @Test public void inactiveSavedIdDoesNotReplaceBuiltInStyleWhenRecordIsRemoved() throws Exception {
        Storage storage = new Storage(); NativeThemeLibrary library = new NativeThemeLibrary(storage);
        var record = library.create(theme("Selected"));
        NativeAppearancePreferences preferences = new NativeAppearancePreferences(new AppearanceStorage());
        assertEquals(NativeAppearancePreferences.Update.SAVED, preferences.applySavedTheme(library, record.id, 1));
        assertEquals(NativeAppearancePreferences.Update.SAVED, preferences.update("palette", new JSONObject().put("theme_style", "paper")));
        library.remove(record.id, 1);
        NativeAppearanceRuntime runtime = new NativeAppearanceRuntime(new NativeTypographyRuntime()); runtime.library(library.snapshot());
        var context = org.robolectric.RuntimeEnvironment.getApplication();
        var snapshot = runtime.refresh("light", new NativeTypographyPreferences.Snapshot("normal", 0), preferences.snapshot(), NativeAppearanceSystem.Signals.defaults(),
                context.getResources().getConfiguration(), context.getResources().getDisplayMetrics(), 360, "en");
        assertEquals("paper", snapshot.themePalette.effectiveBase);
        assertEquals(record.id, preferences.snapshot().value("palette", "active_theme_id"));
    }
    @Test public void selectFailureKeepsPaletteAndBothVariantsAreCheckedWithSystemContrast() throws Exception {
        Storage storage = new Storage(); NativeThemeLibrary library = new NativeThemeLibrary(storage); var record = library.create(theme("Selected"));
        AppearanceStorage target = new AppearanceStorage(); NativeAppearancePreferences preferences = new NativeAppearancePreferences(target);
        target.fail = true; assertEquals(NativeAppearancePreferences.Update.SAVE_FAILED, preferences.applySavedTheme(library, record.id, record.revision));
        assertEquals("spool", preferences.snapshot().value("palette", "theme_style"));
        target.fail = false;
        NativeThemeFile.Theme bad = NativeThemeFile.parse("{\"version\":1,\"name\":\"Bad\",\"base\":\"spool\",\"dark\":{\"text\":\"#111111\"}}");
        var invalid = library.create(bad); assertEquals(NativeAppearancePreferences.Update.INVALID, preferences.applySavedTheme(library, invalid.id, invalid.revision));
        JSONObject colors = new JSONObject("{\"base\":\"spool\",\"light\":{\"muted\":\"#555555\"}}");
        assertTrue(NativeThemePalette.validate(colors, false)); assertFalse(NativeThemePalette.validate(colors, true));
        preferences.systemMoreContrast(true);
        assertEquals(NativeAppearancePreferences.Update.INVALID, preferences.update("palette", new JSONObject().put("theme_style", "custom").put("custom_colors", colors)));
    }
}
