package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import java.io.IOException;
import java.util.ArrayList;
import java.util.List;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.annotation.Config;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = 35)
public class NativeSidebarPreferencesTest {
    private JSONObject snapshot(long revision, String... pins) {
        return NativeSidebarPreferences.object("revision", revision, "pinned", new JSONArray(List.of(pins)), "collapsed", new JSONObject());
    }
    private static final class Request {
        JSONObject change; Consumer<JSONObject> done; Consumer<Exception> failed;
        Request(JSONObject change, Consumer<JSONObject> done, Consumer<Exception> failed) { this.change = change; this.done = done; this.failed = failed; }
    }
    private final List<Request> requests = new ArrayList<>();
    private final List<Exception> errors = new ArrayList<>();
    private NativeSidebarPreferences sync(JSONObject local) {
        NativeSidebarPreferences sync = new NativeSidebarPreferences(local, value -> {});
        sync.configure((change, done, failed) -> requests.add(new Request(change, done, failed)), () -> {}, errors::add);
        return sync;
    }

    @Test public void queuedChangesRebaseOverLiveSnapshotsAndIgnoreDelayedResponses() throws Exception {
        NativeSidebarPreferences sync = sync(snapshot(0));
        sync.togglePin("local"); assertTrue(requests.isEmpty());
        sync.accept(snapshot(1, "remote"));
        assertEquals("local", requests.get(0).change.getString("chat_id"));
        assertTrue(requests.get(0).change.getBoolean("pinned"));
        sync.toggleSection("projects"); sync.togglePin("next"); assertEquals(1, requests.size());
        JSONObject newer = snapshot(3, "other", "local", "remote");
        newer.getJSONObject("collapsed").put("recents", true);
        sync.accept(newer);
        requests.get(0).done.accept(snapshot(2, "local", "remote"));
        assertEquals("[\"next\",\"other\",\"local\",\"remote\"]", sync.snapshot().getJSONArray("pinned").toString());
        assertTrue(sync.snapshot().getJSONObject("collapsed").getBoolean("projects"));
        assertFalse("Remote section state is ignored", sync.snapshot().getJSONObject("collapsed").getBoolean("recents"));
        assertEquals("next", requests.get(1).change.getString("chat_id"));
        newer.put("revision", 4); newer.getJSONObject("collapsed").put("projects", true);
        requests.get(1).done.accept(newer);
        sync.accept(snapshot(1)); assertEquals(4, sync.snapshot().getLong("revision"));
    }

    @Test public void localMigrationCannotReplaceEstablishedSettingsAndKeepsSubsequentEdits() throws Exception {
        JSONObject local = snapshot(0, "local"); local.getJSONObject("collapsed").put("projects", true);
        NativeSidebarPreferences sync = sync(local);
        sync.toggleSection("recents"); sync.accept(snapshot(0));
        assertTrue(requests.get(0).change.has("initial"));
        assertEquals("local", sync.snapshot().getJSONArray("pinned").getString(0));
        requests.get(0).done.accept(snapshot(1, "remote"));
        assertEquals("remote", sync.snapshot().getJSONArray("pinned").getString(0));
        assertTrue(sync.snapshot().getJSONObject("collapsed").getBoolean("projects"));
        assertTrue(sync.snapshot().getJSONObject("collapsed").getBoolean("recents"));
        assertEquals("Section toggles never write to the server", 1, requests.size());
        assertFalse(requests.get(0).change.getJSONObject("initial").has("collapsed"));
        NativeSidebarPreferences other = sync(local); other.accept(snapshot(8, "server"));
        assertEquals(1, requests.size()); assertEquals("server", other.snapshot().getJSONArray("pinned").getString(0));
    }

    @Test public void nativeProjectionMergesLegacyPinsAndDoesNotReplayObservedNativePins() throws Exception {
        NativeSidebarPreferences sync = sync(snapshot(0, "legacy", "native"));
        sync.accept(snapshot(5, "native", "new-native").put("legacy_import_pending", true));
        assertEquals("[\"legacy\",\"native\"]", requests.get(0).change.getJSONObject("initial").getJSONArray("pinned").toString());
        assertEquals("[\"native\",\"new-native\",\"legacy\"]", sync.snapshot().getJSONArray("pinned").toString());
        requests.get(0).failed.accept(new IOException("temporary failure"));
        NativeSidebarPreferences restarted = sync(sync.snapshot());
        restarted.accept(snapshot(6, "new-native").put("legacy_import_pending", true));
        assertEquals(requests.get(0).change.toString(), requests.get(1).change.toString());
        requests.get(1).done.accept(snapshot(7, "new-native", "legacy").put("legacy_import_pending", false));
        assertEquals(0, restarted.snapshot().getJSONArray("legacy_pinned").length());
        NativeSidebarPreferences observed = sync(snapshot(5, "native"));
        observed.accept(snapshot(6).put("legacy_import_pending", true));
        assertEquals(2, requests.size());
        assertEquals(0, observed.snapshot().getJSONArray("pinned").length());
    }

    @Test public void inactiveUnpinRebasesRollsBackAndHandlesOlderServers() throws Exception {
        JSONObject local = snapshot(0); local.getJSONObject("collapsed").put("pinned", true);
        NativeSidebarPreferences sync = sync(local);
        String inactive = NativeSidebarPreferences.INACTIVE_PINS;
        sync.accept(snapshot(1, "active").put(inactive, new JSONArray(List.of("inactive"))));
        sync.togglePin("inactive");
        assertEquals("inactive", requests.get(0).change.getString("chat_id"));
        assertFalse(requests.get(0).change.getBoolean("pinned"));
        assertEquals("[\"active\"]", sync.snapshot().getJSONArray("pinned").toString());
        assertEquals(0, sync.snapshot().getJSONArray(inactive).length());
        assertTrue(sync.snapshot().getJSONObject("collapsed").getBoolean("pinned"));
        sync.accept(snapshot(3, "active").put(inactive, new JSONArray(List.of("inactive", "other"))));
        assertEquals("[\"other\"]", sync.snapshot().getJSONArray(inactive).toString());
        requests.get(0).failed.accept(new IOException("temporary failure"));
        assertEquals(1, errors.size());
        assertEquals("[\"inactive\",\"other\"]", sync.snapshot().getJSONArray(inactive).toString());
        sync.togglePin("inactive");
        sync.accept(snapshot(5, "active").put(inactive, new JSONArray(List.of("other"))));
        requests.get(1).done.accept(snapshot(4).put(inactive, new JSONArray(List.of("inactive"))));
        assertEquals("[\"other\"]", sync.snapshot().getJSONArray(inactive).toString());
        sync.accept(snapshot(6, "active"));
        assertEquals(0, sync.snapshot().getJSONArray(inactive).length());
    }

    @Test public void inactiveNativePinsStayInTheirAccountCacheAndOutOfLegacyImport() throws Exception {
        android.content.Context context = org.robolectric.RuntimeEnvironment.getApplication();
        String storageKey = new JSONArray(List.of("server-a", "alice")).toString();
        String inactive = NativeSidebarPreferences.INACTIVE_PINS;
        JSONObject local = snapshot(0, "legacy", "live-inactive").put(inactive, new JSONArray(List.of("cached-inactive")));
        context.getSharedPreferences("sidebar", android.content.Context.MODE_PRIVATE).edit().putString(storageKey, local.toString()).apply();
        NativeSidebarState active = new NativeSidebarState(); active.bindPreferences(context, "server-a", "alice");
        assertTrue(active.hasPin("cached-inactive"));
        assertFalse(active.pinned.contains("cached-inactive"));
        active.sync.configure((change, done, failed) -> requests.add(new Request(change, done, failed)), active::refreshPreferences, errors::add);
        JSONObject remote = snapshot(1, "active").put("legacy_import_pending", true).put(inactive, new JSONArray(List.of("live-inactive")));
        active.acceptPreferences(remote);
        assertEquals("[\"legacy\"]", requests.get(0).change.getJSONObject("initial").getJSONArray("pinned").toString());
        assertEquals(List.of("active", "legacy"), new ArrayList<>(active.pinned));
        assertTrue(active.hasPin("live-inactive"));
        NativeSidebarState cached = new NativeSidebarState(); cached.copyFrom(active);
        active.bindPreferences(context, "server-a", "bob");
        assertFalse(active.hasPin("live-inactive"));
        assertTrue(cached.hasPin("live-inactive"));
        active.reset(); active.bindPreferences(context, "server-a", "alice");
        assertTrue(active.hasPin("live-inactive"));
        active.sync.configure((change, done, failed) -> requests.add(new Request(change, done, failed)), active::refreshPreferences, errors::add);
        active.acceptPreferences(remote);
        assertEquals(requests.get(0).change.toString(), requests.get(1).change.toString());
    }

    @Test public void failedWriteRollsBackOnlyItsOperationAndSharedWorkspaceKeepsPendingWrites() throws Exception {
        NativeSidebarPreferences sync = sync(snapshot(0)); sync.accept(snapshot(1));
        sync.togglePin("rejected"); sync.toggleSection("projects"); sync.togglePin("next");
        sync.accept(snapshot(2, "remote"));
        requests.get(0).failed.accept(new IOException("Could not save preferences"));
        assertEquals(1, errors.size());
        assertEquals("[\"next\",\"remote\"]", sync.snapshot().getJSONArray("pinned").toString());
        assertTrue(sync.snapshot().getJSONObject("collapsed").getBoolean("projects"));
        assertEquals(2, requests.size());
        android.content.Context context = org.robolectric.RuntimeEnvironment.getApplication();
        NativeSidebarState active = new NativeSidebarState(); active.bindPreferences(context, "server-a", "alice");
        active.sync = sync; active.refreshPreferences();
        NativeSidebarState cached = new NativeSidebarState(); cached.copyFrom(active);
        active.reset(); active.bindPreferences(context, "server-b", "bob");
        JSONObject accepted = snapshot(3, "remote"); accepted.getJSONObject("collapsed").put("projects", true);
        requests.get(1).done.accept(accepted);
        cached.refreshPreferences(); assertTrue(cached.collapsed.contains("projects"));
        assertTrue(active.pinned.isEmpty()); assertTrue(active.collapsed.isEmpty());
    }
}
