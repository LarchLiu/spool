package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.content.Context;
import android.content.SharedPreferences;
import java.lang.reflect.Proxy;
import java.util.ArrayList;
import java.util.List;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.annotation.Config;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = 35)
public class NativeTypographyPreferencesTest {
    private static final class Storage implements NativeTypographyPreferences.Storage {
        String value;
        boolean fail, mutateOnFailure, throwOnFailure;
        int writes;
        public String read() { return value; }
        public boolean save(String next) {
            writes++;
            if (!fail || mutateOnFailure) value = next;
            if (throwOnFailure) throw new IllegalStateException("Synthetic persistence failure");
            return !fail;
        }
    }

    @Test public void unknownReadsFallbackWithoutRewritingAndInvalidWritesRetainTheValue() {
        for (String value : new String[] {null, "future", "", "LARGE"}) {
            Storage storage = new Storage(); storage.value = value;
            NativeTypographyPreferences preferences = new NativeTypographyPreferences(storage);
            assertEquals("normal", preferences.snapshot().textSize);
            assertEquals(0, storage.writes);
            assertEquals(NativeTypographyPreferences.Update.INVALID, preferences.update("future"));
            assertEquals(NativeTypographyPreferences.Update.INVALID, preferences.update(null));
            assertEquals(value, storage.value);
            assertEquals("normal", preferences.snapshot().textSize);
        }
    }

    @Test public void successfulSequentialWritesRepeatAndRestoreNotifyOnlyCommittedChanges() {
        Storage storage = new Storage();
        NativeTypographyPreferences preferences = new NativeTypographyPreferences(storage);
        List<String> seen = new ArrayList<>();
        NativeTypographyPreferences.Subscription subscription = preferences.subscribe(snapshot -> seen.add(snapshot.sequence + ":" + snapshot.textSize));
        assertEquals(NativeTypographyPreferences.Update.SAVED, preferences.update("small"));
        assertEquals(NativeTypographyPreferences.Update.SAVED, preferences.update("large"));
        assertEquals(NativeTypographyPreferences.Update.UNCHANGED, preferences.update("large"));
        assertEquals(NativeTypographyPreferences.Update.INVALID, preferences.update("broken"));
        assertEquals(NativeTypographyPreferences.Update.SAVED, preferences.restoreDefault());
        assertEquals(NativeTypographyPreferences.Update.UNCHANGED, preferences.restoreDefault());
        assertEquals(List.of("1:small", "2:large", "3:normal"), seen);
        assertEquals(3, storage.writes);
        assertEquals("normal", new NativeTypographyPreferences(storage).snapshot().textSize);
        subscription.close();
        preferences.update("large");
        assertEquals(3, seen.size());
    }

    @Test public void failedAndThrowingWritesKeepTheLastSuccessfulValueEvenIfMemoryWasChanged() {
        for (boolean throwing : new boolean[] {false, true}) {
            Storage storage = new Storage(); storage.value = "small";
            NativeTypographyPreferences preferences = new NativeTypographyPreferences(storage);
            List<String> seen = new ArrayList<>(); preferences.subscribe(snapshot -> seen.add(snapshot.textSize));
            storage.fail = true; storage.mutateOnFailure = true; storage.throwOnFailure = throwing;
            assertEquals(NativeTypographyPreferences.Update.SAVE_FAILED, preferences.update("large"));
            assertEquals("small", preferences.refresh().textSize);
            assertTrue(seen.isEmpty()); assertEquals(0, preferences.snapshot().sequence);
            storage.fail = false; storage.throwOnFailure = false;
            assertEquals(NativeTypographyPreferences.Update.SAVED, preferences.update("large"));
            assertEquals(List.of("large"), seen);
        }
    }

    @Test public void restoringLastSavedSizeRetriesWhenFailedWriteRemainsInStorage() {
        Storage storage = new Storage(); storage.value = "normal";
        NativeTypographyPreferences preferences = new NativeTypographyPreferences(storage);
        storage.fail = true; storage.mutateOnFailure = true;
        assertEquals(NativeTypographyPreferences.Update.SAVE_FAILED, preferences.update("large"));
        assertEquals("large", storage.value); assertEquals("normal", preferences.refresh().textSize);
        assertEquals(NativeTypographyPreferences.Update.SAVE_FAILED, preferences.restoreDefault());
        assertEquals(2, storage.writes);
        storage.fail = false;
        assertEquals(NativeTypographyPreferences.Update.SAVED, preferences.restoreDefault());
        assertEquals(3, storage.writes); assertEquals("normal", storage.value);
        assertEquals("normal", new NativeTypographyPreferences(storage).snapshot().textSize);
    }

    @Test public void localAppearanceAndServerWritesCannotOverwriteIndependentTypography() {
        Context context = RuntimeEnvironment.getApplication();
        SharedPreferences local = context.getSharedPreferences("MainActivity", Context.MODE_PRIVATE);
        local.edit().clear().putString("theme", "dark").putString("language", "ja").commit();
        NativeTypographyPreferences preferences = NativeTypographyPreferences.get(context);
        assertSame(preferences, NativeTypographyPreferences.get(context.createConfigurationContext(context.getResources().getConfiguration())));
        List<String> seen = new ArrayList<>(); preferences.subscribe(snapshot -> seen.add(snapshot.textSize));
        preferences.update("large");
        // 旧版主题和语言写入及服务器切换共用此文件，但不写入独立的排版键。
        local.edit().putString("theme", "light").putString("language", "en").putString("selectedServer", "other")
                .putString("serverOrigin", "https://example.invalid").putString("servers", "[]").commit();
        assertEquals("large", preferences.refresh().textSize); assertEquals(List.of("large"), seen);
        assertEquals("large", new NativeTypographyPreferences(local).snapshot().textSize);
        preferences.restoreDefault();
        assertEquals("normal", local.getString("text_size", ""));
        assertEquals("light", local.getString("theme", "")); assertEquals("en", local.getString("language", ""));
        assertEquals("other", local.getString("selectedServer", ""));
        local.edit().putString("text_size", "small").commit();
        assertEquals("small", preferences.snapshot().textSize);
        local.edit().remove("text_size").commit();
        assertEquals("normal", preferences.refresh().textSize);
        local.edit().putBoolean("text_size", true).commit();
        assertEquals("normal", preferences.refresh().textSize);
        assertTrue(local.getBoolean("text_size", false));
    }

    @Test public void failedSharedPreferencesCommitRollsBackItsInMemoryUpdateAndDoesNotNotify() {
        SharedPreferences actual = RuntimeEnvironment.getApplication().getSharedPreferences("failed-typography", Context.MODE_PRIVATE);
        actual.edit().putString("text_size", "small").commit();
        SharedPreferences failing = (SharedPreferences) Proxy.newProxyInstance(getClass().getClassLoader(), new Class<?>[] {SharedPreferences.class},
                (proxy, method, args) -> {
                    if (!method.getName().equals("edit")) return method.invoke(actual, args);
                    SharedPreferences.Editor editor = actual.edit();
                    boolean[] rejected = {false};
                    return Proxy.newProxyInstance(getClass().getClassLoader(), new Class<?>[] {SharedPreferences.Editor.class}, (p, m, a) -> {
                        if (m.getName().equals("putString") && "text_size".equals(a[0])) rejected[0] = "large".equals(a[1]);
                        Object result = m.invoke(editor, a);
                        if (m.getName().equals("commit") && rejected[0]) return false;
                        return result instanceof SharedPreferences.Editor ? p : result;
                    });
                });
        NativeTypographyPreferences preferences = new NativeTypographyPreferences(failing);
        List<String> seen = new ArrayList<>(); preferences.subscribe(snapshot -> seen.add(snapshot.textSize));
        assertEquals(NativeTypographyPreferences.Update.SAVE_FAILED, preferences.update("large"));
        assertEquals("small", actual.getString("text_size", ""));
        assertEquals("small", preferences.refresh().textSize);
        assertEquals("small", new NativeTypographyPreferences(actual).snapshot().textSize);
        assertTrue(seen.isEmpty());
    }

    @Test public void foregroundRefreshReadsLatestWithoutWritingOrRebroadcasting() {
        Storage storage = new Storage(); storage.value = "small";
        NativeTypographyPreferences preferences = new NativeTypographyPreferences(storage);
        List<String> seen = new ArrayList<>(); preferences.subscribe(snapshot -> seen.add(snapshot.textSize));
        storage.value = "large";
        assertEquals("large", preferences.refresh().textSize);
        preferences.refresh();
        storage.value = "future";
        assertEquals("normal", preferences.refresh().textSize);
        assertEquals(List.of("large", "normal"), seen); assertEquals(0, storage.writes);
    }
}
