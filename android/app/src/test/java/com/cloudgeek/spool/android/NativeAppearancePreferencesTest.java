package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.content.Context;
import android.content.SharedPreferences;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.annotation.Config;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = 35)
public class NativeAppearancePreferencesTest {
    private static final class Storage implements NativeAppearancePreferences.Storage {
        final Map<String, String> values = new LinkedHashMap<>();
        boolean fail, mutate, unavailable;
        int writes;
        public String read(String group) { if (unavailable) throw new IllegalStateException("Unavailable"); return values.get(group); }
        public boolean save(String group, String value) { writes++; if (!fail || mutate) values.put(group, value); return !fail; }
    }
    private JSONObject json(String value) throws Exception { return new JSONObject(value); }

    @Test public void completeDefaultsAndApplicationNamespaceKeepOldChannelsIndependent() throws Exception {
        Context context = RuntimeEnvironment.getApplication();
        SharedPreferences old = context.getSharedPreferences("MainActivity", Context.MODE_PRIVATE);
        old.edit().clear().putString("theme", "dark").putString("language", "ja").putString("text_size", "large").commit();
        context.getSharedPreferences("appearance_v1", Context.MODE_PRIVATE).edit().clear().commit();
        NativeAppearancePreferences prefs = NativeAppearancePreferences.get(context);
        assertSame(prefs, NativeAppearancePreferences.get(context.createConfigurationContext(context.getResources().getConfiguration())));
        JSONObject snapshot = prefs.snapshot().json(); assertEquals(6, snapshot.length()); assertEquals(1, snapshot.getInt("version"));
        assertEquals("spool", snapshot.getJSONObject("palette").getString("theme_style"));
        assertEquals("system", snapshot.getJSONObject("reading").getString("reading_font"));
        assertEquals("normal", snapshot.getJSONObject("reading").getString("reading_spacing"));
        assertEquals("normal", snapshot.getJSONObject("reading").getString("reading_width"));
        assertEquals("inherit", snapshot.getJSONObject("code").getString("code_size"));
        assertEquals("auto", snapshot.getJSONObject("code").getString("code_theme"));
        assertEquals("normal", snapshot.getJSONObject("layout").getString("density"));
        assertEquals("auto", snapshot.getJSONObject("layout").getString("bubble_style"));
        assertEquals("normal", snapshot.getJSONObject("layout").getString("corner_style"));
        for (String key : new String[] {"contrast", "motion", "transparency"}) assertEquals("system", snapshot.getJSONObject("accessibility").getString(key));
        assertEquals(NativeAppearancePreferences.Update.SAVED, prefs.update("reading", json("{\"reading_font\":\"serif\"}")));
        prefs.update("palette", json("{\"theme_style\":\"forest\"}")); prefs.restoreGroup("palette");
        assertEquals("serif", prefs.snapshot().value("reading", "reading_font"));
        assertEquals("large", old.getString("text_size", "")); assertEquals("dark", old.getString("theme", "")); assertEquals("ja", old.getString("language", ""));
        String saved = context.getSharedPreferences("appearance_v1", Context.MODE_PRIVATE).getString("reading", "");
        assertFalse(saved.contains("sequence")); assertFalse(saved.contains("Revision")); assertFalse(saved.contains("text_size"));
        assertFalse(saved.contains("reading_spacing"));
    }
    @Test public void minimalCorruptFieldFallbackAndFutureGroupProtectionNeverRewrite() throws Exception {
        Storage storage = new Storage();
        storage.values.put("reading", "{\"version\":1,\"reading\":{\"reading_font\":\"serif\",\"reading_spacing\":null,\"reading_width\":\"wide\"}}");
        storage.values.put("palette", "{\"version\":1,\"palette\":{\"theme_style\":\"custom\",\"active_theme_id\":\"saved\",\"custom_colors\":{\"base\":\"forest\",\"light\":{\"text\":\"#aAbBcC\",\"muted\":\"invalid\"},\"dark\":{\"background\":\"#112233\"}}}}");
        NativeAppearancePreferences prefs = new NativeAppearancePreferences(storage);
        assertEquals("serif", prefs.snapshot().value("reading", "reading_font")); assertEquals("normal", prefs.snapshot().value("reading", "reading_spacing"));
        assertEquals("wide", prefs.snapshot().value("reading", "reading_width"));
        JSONObject palette = prefs.snapshot().group("palette"); assertEquals("saved", palette.getString("active_theme_id"));
        assertEquals("#AABBCC", palette.getJSONObject("custom_colors").getJSONObject("light").getString("text"));
        assertFalse(palette.getJSONObject("custom_colors").getJSONObject("light").has("muted"));
        assertTrue(prefs.snapshot().badFields.contains("reading.reading_spacing"));
        assertTrue(prefs.snapshot().badFields.contains("palette.custom_colors.light.muted"));
        assertEquals(0, storage.writes);
        storage.values.put("reading", "{\"version\":2,\"reading\":{\"future\":true}}"); prefs.refresh();
        assertEquals(NativeAppearancePreferences.State.READ_ONLY, prefs.snapshot().state("reading")); assertEquals("serif", prefs.snapshot().value("reading", "reading_font"));
        assertEquals(NativeAppearancePreferences.Update.READ_ONLY, prefs.restoreGroup("reading"));
        assertEquals(NativeAppearancePreferences.Update.READ_ONLY, prefs.update("reading", json("{\"reading_font\":\"system\"}")));
        assertEquals(NativeAppearancePreferences.Update.SAVED, prefs.update("code", json("{\"code_theme\":\"theme\"}")));
        assertEquals("theme", new NativeAppearancePreferences(storage).snapshot().value("code", "code_theme"));
        assertEquals(NativeAppearancePreferences.Update.SAVED, prefs.restoreGroup("code"));
        assertEquals("auto", prefs.snapshot().value("code", "code_theme"));
        assertTrue(storage.values.get("reading").contains("future"));
        Storage future = new Storage(); future.values.put("palette", "{\"version\":8,\"palette\":{}}");
        assertEquals("spool", new NativeAppearancePreferences(future).snapshot().value("palette", "theme_style"));
    }
    @Test public void unknownExplicitVersionsAreReadOnlyAndMissingVersionIsCompatible() throws Exception {
        for (String version : List.of("0", "2", "null", "true", "\"1\"")) {
            Storage storage = new Storage(); storage.values.put("reading", "{\"version\":" + version + ",\"reading\":{\"reading_font\":\"serif\"}}");
            NativeAppearancePreferences prefs = new NativeAppearancePreferences(storage);
            assertEquals(NativeAppearancePreferences.State.READ_ONLY, prefs.snapshot().state("reading"));
            assertEquals(NativeAppearancePreferences.Update.READ_ONLY, prefs.restoreGroup("reading")); assertEquals(0, storage.writes);
        }
        Storage storage = new Storage(); storage.values.put("reading", "{\"reading\":{\"reading_font\":\"serif\"}}");
        NativeAppearancePreferences prefs = new NativeAppearancePreferences(storage); assertEquals("serif", prefs.snapshot().value("reading", "reading_font"));
        assertEquals(NativeAppearancePreferences.State.READY, prefs.snapshot().state("reading"));
        assertEquals(NativeAppearancePreferences.Update.INVALID, prefs.update("palette", json("{\"active_theme_id\":\"\\u00a0\\u3000\"}")));
        assertEquals(NativeAppearancePreferences.Update.INVALID, prefs.update("palette", new JSONObject().put("active_theme_id", "x".repeat(129))));
        assertEquals(NativeAppearancePreferences.Update.INVALID, prefs.update("palette", new JSONObject().put("active_theme_id", "has\u0085control")));
        assertEquals(NativeAppearancePreferences.Update.SAVED, prefs.update("palette", new JSONObject().put("active_theme_id", "\ud83c\udf33".repeat(128))));
    }

    @Test public void strictWritesClearOnlyNullableOverridesAndKeepCustomAcrossBuiltins() throws Exception {
        Storage storage = new Storage(); NativeAppearancePreferences prefs = new NativeAppearancePreferences(storage);
        for (String patch : List.of("{\"theme_style\":null}", "{\"theme_style\":\"unknown\"}", "{\"extra\":true}",
                "{\"custom_colors\":{\"base\":\"custom\"}}", "{\"custom_colors\":{\"base\":\"spool\",\"light\":{\"accent\":\"#FFF\"}}}"))
            assertEquals(NativeAppearancePreferences.Update.INVALID, prefs.update("palette", json(patch)));
        prefs.update("palette", json("{\"theme_style\":\"custom\",\"active_theme_id\":\"theme-one\"}"));
        assertEquals(NativeAppearancePreferences.Update.SAVED, prefs.update("palette", json("{\"custom_colors\":null,\"active_theme_id\":null}")));
        assertEquals(NativeAppearancePreferences.Update.SAVED, prefs.update("palette", json("{\"custom_colors\":{\"base\":\"paper\",\"light\":{\"accent\":\"#aabbcc\"}}}")));
        assertFalse(prefs.snapshot().group("palette").has("active_theme_id"));
        prefs.update("palette", json("{\"custom_colors\":{\"base\":\"forest\",\"dark\":{\"background\":\"#112233\"}}}"));
        assertFalse(prefs.snapshot().group("palette").getJSONObject("custom_colors").has("light"));
        prefs.update("palette", json("{\"theme_style\":\"mist\"}")); assertTrue(prefs.snapshot().group("palette").has("custom_colors"));
        prefs.update("palette", json("{\"active_theme_id\":\"other\"}")); prefs.update("palette", json("{\"active_theme_id\":null}"));
        assertTrue(prefs.snapshot().group("palette").has("custom_colors"));
        prefs.update("palette", json("{\"custom_colors\":null}")); assertFalse(prefs.snapshot().group("palette").has("custom_colors"));
        assertEquals("mist", prefs.snapshot().value("palette", "theme_style"));
        assertEquals(NativeAppearancePreferences.Update.INVALID, prefs.update("reading", json("{\"reading_width\":null}")));
    }
    @Test public void directColorsAllowExplicitlyClearedThemeIDsButRejectNonNullSelections() throws Exception {
        for (String colors : List.of("null", "{\"base\":\"paper\",\"light\":{\"text\":\"#223344\"}}")) {
            Storage storage = new Storage(); NativeAppearancePreferences prefs = new NativeAppearancePreferences(storage);
            prefs.update("palette", json("{\"theme_style\":\"custom\",\"active_theme_id\":\"selected\"}"));
            JSONObject patch = json("{\"custom_colors\":" + colors + ",\"active_theme_id\":null}");
            try (NativeAppearancePreferences.Draft draft = prefs.draft("palette")) {
                assertEquals(NativeAppearancePreferences.Update.SAVED, draft.update(patch));
                assertFalse(draft.preview().group("palette").has("active_theme_id"));
                assertEquals("selected", prefs.snapshot().value("palette", "active_theme_id"));
                assertEquals(NativeAppearancePreferences.Update.SAVED, draft.commit(false));
            }
            assertFalse(prefs.snapshot().group("palette").has("active_theme_id"));
            prefs.update("palette", json("{\"active_theme_id\":\"selected-again\"}"));
            assertEquals(NativeAppearancePreferences.Update.SAVED, prefs.update("palette", patch));
            assertFalse(prefs.snapshot().group("palette").has("active_theme_id"));
            assertEquals(!colors.equals("null"), prefs.snapshot().group("palette").has("custom_colors"));
            int writes = storage.writes;
            for (String id : List.of("\"selected\"", "\"\"")) {
                JSONObject conflict = json("{\"custom_colors\":" + colors + ",\"active_theme_id\":" + id + "}");
                assertEquals(NativeAppearancePreferences.Update.INVALID, prefs.update("palette", conflict));
                try (NativeAppearancePreferences.Draft draft = prefs.draft("palette")) {
                    assertEquals(NativeAppearancePreferences.Update.INVALID, draft.update(conflict));
                }
            }
            assertEquals(writes, storage.writes);
        }
    }

    @Test public void saveFailuresAndUnavailableReadsRetainSuccessAndAllowRetry() throws Exception {
        for (boolean mutate : new boolean[] {false, true}) {
            Storage storage = new Storage(); NativeAppearancePreferences prefs = new NativeAppearancePreferences(storage);
            prefs.update("layout", json("{\"density\":\"comfortable\"}"));
            storage.fail = true; storage.mutate = mutate;
            assertEquals(NativeAppearancePreferences.Update.SAVE_FAILED, prefs.update("layout", json("{\"density\":\"compact\"}")));
            assertEquals("comfortable", prefs.refresh().value("layout", "density")); assertEquals(NativeAppearancePreferences.State.SAVE_FAILED, prefs.snapshot().state("layout"));
            storage.fail = false; assertEquals(NativeAppearancePreferences.Update.SAVED, prefs.update("layout", json("{\"density\":\"compact\"}")));
            storage.unavailable = true; prefs.refresh(); assertEquals("compact", prefs.snapshot().value("layout", "density"));
            assertEquals(NativeAppearancePreferences.State.UNAVAILABLE, prefs.snapshot().state("layout"));
            storage.unavailable = false; assertEquals("compact", prefs.refresh().value("layout", "density"));
        }
    }
    @Test public void draftsArePrivateKeepFailuresAndRequireSameGroupConflictConfirmation() throws Exception {
        Storage storage = new Storage(); NativeAppearancePreferences prefs = new NativeAppearancePreferences(storage);
        List<NativeAppearancePreferences.Snapshot> seen = new ArrayList<>(); prefs.subscribe(seen::add);
        NativeAppearancePreferences.Draft draft = prefs.draft("palette"); draft.update(json("{\"theme_style\":\"paper\"}"));
        assertEquals("paper", draft.preview().value("palette", "theme_style")); assertEquals("spool", prefs.snapshot().value("palette", "theme_style"));
        assertEquals(0, storage.writes); assertTrue(seen.isEmpty());
        prefs.update("reading", json("{\"reading_font\":\"serif\"}")); assertFalse(draft.conflicted());
        storage.fail = true; assertEquals(NativeAppearancePreferences.Update.SAVE_FAILED, draft.commit(false));
        assertEquals("paper", draft.preview().value("palette", "theme_style")); storage.fail = false;
        prefs.update("palette", json("{\"theme_style\":\"forest\"}")); assertTrue(draft.conflicted());
        assertEquals(NativeAppearancePreferences.Update.CONFLICT, draft.commit(false)); assertEquals("paper", draft.preview().value("palette", "theme_style"));
        assertEquals(NativeAppearancePreferences.Update.SAVED, draft.commit(true)); assertEquals("serif", prefs.snapshot().value("reading", "reading_font"));
        int writes = storage.writes; try (NativeAppearancePreferences.Draft cancel = prefs.draft("palette")) { cancel.update(json("{\"theme_style\":\"mist\"}")); }
        assertEquals(writes, storage.writes); assertEquals("paper", prefs.snapshot().value("palette", "theme_style"));
    }
    @Test public void draftCommitPreservesUneditedSameGroupFieldsAndAtomicColorChanges() throws Exception {
        Storage storage = new Storage(); NativeAppearancePreferences prefs = new NativeAppearancePreferences(storage);
        NativeAppearancePreferences.Draft reading = prefs.draft("reading"); reading.update(json("{\"reading_font\":\"serif\"}"));
        prefs.update("reading", json("{\"reading_spacing\":\"relaxed\",\"reading_width\":\"wide\"}"));
        assertEquals(NativeAppearancePreferences.Update.CONFLICT, reading.commit(false));
        assertEquals(NativeAppearancePreferences.Update.SAVED, reading.commit(true));
        assertEquals("serif", prefs.snapshot().value("reading", "reading_font"));
        assertEquals("relaxed", prefs.snapshot().value("reading", "reading_spacing"));
        assertEquals("wide", prefs.snapshot().value("reading", "reading_width"));

        NativeAppearancePreferences.Draft style = prefs.draft("palette"); style.update(json("{\"theme_style\":\"paper\"}"));
        prefs.update("palette", json("{\"custom_colors\":{\"base\":\"forest\",\"light\":{\"accent\":\"#397257\"}}}"));
        prefs.update("palette", json("{\"active_theme_id\":\"external-theme\"}"));
        assertEquals(NativeAppearancePreferences.Update.SAVED, style.commit(true));
        assertEquals("paper", prefs.snapshot().value("palette", "theme_style"));
        assertEquals("external-theme", prefs.snapshot().value("palette", "active_theme_id"));
        assertEquals("forest", prefs.snapshot().group("palette").getJSONObject("custom_colors").getString("base"));

        NativeAppearancePreferences.Draft colors = prefs.draft("palette");
        colors.update(json("{\"custom_colors\":{\"base\":\"mist\",\"dark\":{\"background\":\"#112233\"}}}"));
        prefs.update("palette", json("{\"theme_style\":\"graphite\"}"));
        assertEquals(NativeAppearancePreferences.Update.SAVED, colors.commit(true));
        JSONObject palette = prefs.snapshot().group("palette");
        assertEquals("graphite", palette.getString("theme_style")); assertFalse(palette.has("active_theme_id"));
        assertFalse(palette.getJSONObject("custom_colors").has("light"));
        assertEquals("#112233", palette.getJSONObject("custom_colors").getJSONObject("dark").getString("background"));

        prefs.update("palette", json("{\"active_theme_id\":\"selected-theme\"}"));
        NativeAppearancePreferences.Draft clearID = prefs.draft("palette"); clearID.update(json("{\"active_theme_id\":null}"));
        prefs.update("palette", json("{\"theme_style\":\"forest\"}"));
        assertEquals(NativeAppearancePreferences.Update.SAVED, clearID.commit(true));
        assertFalse(prefs.snapshot().group("palette").has("active_theme_id")); assertTrue(prefs.snapshot().group("palette").has("custom_colors"));

        prefs.update("palette", json("{\"active_theme_id\":\"selected-again\"}"));
        NativeAppearancePreferences.Draft clearColors = prefs.draft("palette"); clearColors.update(json("{\"custom_colors\":null}"));
        prefs.update("palette", json("{\"theme_style\":\"mist\"}")); storage.fail = true;
        assertEquals(NativeAppearancePreferences.Update.SAVE_FAILED, clearColors.commit(true));
        assertFalse(clearColors.preview().group("palette").has("custom_colors"));
        assertTrue(prefs.snapshot().group("palette").has("custom_colors")); storage.fail = false;
        assertEquals(NativeAppearancePreferences.Update.SAVED, clearColors.commit(true));
        assertEquals("mist", prefs.snapshot().value("palette", "theme_style"));
        assertFalse(prefs.snapshot().group("palette").has("custom_colors")); assertFalse(prefs.snapshot().group("palette").has("active_theme_id"));
        assertEquals("serif", prefs.snapshot().value("reading", "reading_font"));
    }

    @Test public void failedSharedPreferencesCommitRestoresMemoryAndKeepsTheGroupSnapshot() throws Exception {
        SharedPreferences actual = RuntimeEnvironment.getApplication().getSharedPreferences("failed-appearance", Context.MODE_PRIVATE);
        actual.edit().putString("reading", "{\"version\":1,\"reading\":{\"reading_font\":\"serif\"}}").commit();
        SharedPreferences failing = failingReadingCommit(actual, false);
        NativeAppearancePreferences preferences = new NativeAppearancePreferences(failing);
        assertEquals(NativeAppearancePreferences.Update.SAVE_FAILED, preferences.update("reading", json("{\"reading_spacing\":\"relaxed\"}")));
        assertEquals("serif", preferences.refresh().value("reading", "reading_font")); assertEquals("normal", preferences.snapshot().value("reading", "reading_spacing"));
        assertEquals(NativeAppearancePreferences.State.SAVE_FAILED, preferences.snapshot().state("reading"));
        assertFalse(actual.getString("reading", "").contains("relaxed"));
        assertEquals("serif", new NativeAppearancePreferences(actual).snapshot().value("reading", "reading_font"));
    }

    @Test public void failedCommitsRestoreEveryOriginalPreferenceTypeAndCorruptionDiagnostics() throws Exception {
        SharedPreferences actual = RuntimeEnvironment.getApplication().getSharedPreferences("failed-appearance-types", Context.MODE_PRIVATE);
        for (boolean throwAfterCommit : new boolean[] {false, true}) {
            for (Object old : new Object[] {null, "invalid original JSON", 17, 18L, 1.5f, true, java.util.Set.of("invalid", "original")}) {
                SharedPreferences.Editor seed = actual.edit().clear();
                if (old instanceof String) seed.putString("reading", (String) old);
                else if (old instanceof Integer) seed.putInt("reading", (Integer) old);
                else if (old instanceof Long) seed.putLong("reading", (Long) old);
                else if (old instanceof Float) seed.putFloat("reading", (Float) old);
                else if (old instanceof Boolean) seed.putBoolean("reading", (Boolean) old);
                else if (old instanceof java.util.Set) seed.putStringSet("reading", java.util.Set.of("invalid", "original"));
                assertTrue(seed.commit());
                NativeAppearancePreferences prefs = new NativeAppearancePreferences(failingReadingCommit(actual, throwAfterCommit));
                assertEquals(old == null ? NativeAppearancePreferences.State.READY : NativeAppearancePreferences.State.CORRUPT,
                        prefs.snapshot().state("reading"));
                assertEquals(NativeAppearancePreferences.Update.SAVE_FAILED, prefs.update("reading", json("{\"reading_spacing\":\"relaxed\"}")));
                assertEquals(old, actual.getAll().get("reading")); assertEquals(old != null, actual.contains("reading"));
                assertEquals("normal", prefs.refresh().value("reading", "reading_spacing"));
                assertEquals(NativeAppearancePreferences.State.SAVE_FAILED, prefs.snapshot().state("reading"));
                assertEquals(old != null, prefs.snapshot().badFields.contains("reading"));
                NativeAppearancePreferences reopened = new NativeAppearancePreferences(actual);
                assertEquals(old == null ? NativeAppearancePreferences.State.READY : NativeAppearancePreferences.State.CORRUPT,
                        reopened.snapshot().state("reading"));
                assertEquals(old != null, reopened.snapshot().badFields.contains("reading"));
            }
        }
    }

    private SharedPreferences failingReadingCommit(SharedPreferences actual, boolean throwAfterCommit) {
        return (SharedPreferences) java.lang.reflect.Proxy.newProxyInstance(getClass().getClassLoader(),
                new Class<?>[] {SharedPreferences.class}, (proxy, method, args) -> {
                    if (!method.getName().equals("edit")) {
                        try { return method.invoke(actual, args); }
                        catch (java.lang.reflect.InvocationTargetException failed) { throw failed.getCause(); }
                    }
                    SharedPreferences.Editor editor = actual.edit(); boolean[] rejected = {false};
                    return java.lang.reflect.Proxy.newProxyInstance(getClass().getClassLoader(), new Class<?>[] {SharedPreferences.Editor.class}, (p, m, a) -> {
                        if (m.getName().equals("putString") && "reading".equals(a[0])) rejected[0] = a[1].toString().contains("relaxed");
                        Object result = m.invoke(editor, a);
                        if (m.getName().equals("commit") && rejected[0]) {
                            if (throwAfterCommit) throw new IllegalStateException("Commit failed after updating memory");
                            return false;
                        }
                        return result instanceof SharedPreferences.Editor ? p : result;
                    });
                });
    }

    @Test public void foregroundRefreshAndSubscriptionOnlyPublishOnceAndStopAfterClose() throws Exception {
        Storage storage = new Storage(); NativeAppearancePreferences prefs = new NativeAppearancePreferences(storage);
        List<Long> seen = new ArrayList<>(); NativeAppearancePreferences.Subscription subscription = prefs.subscribe(s -> seen.add(s.sequence));
        prefs.update("reading", json("{\"reading_font\":\"serif\",\"reading_spacing\":\"relaxed\"}")); assertEquals(1, seen.size());
        prefs.refresh(); assertEquals(1, seen.size());
        storage.values.put("reading", "{\"version\":1,\"reading\":{\"reading_width\":\"narrow\"}}"); prefs.refresh(); assertEquals(2, seen.size());
        subscription.close(); prefs.restoreGroup("reading"); assertEquals(2, seen.size());
        java.util.concurrent.atomic.AtomicReference<Throwable> failure = new java.util.concurrent.atomic.AtomicReference<>();
        Thread thread = new Thread(() -> { try { prefs.snapshot(); } catch (Throwable error) { failure.set(error); } }); thread.start(); thread.join();
        assertTrue(failure.get() instanceof IllegalStateException);
    }
}
