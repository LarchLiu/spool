package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.app.AlertDialog;
import android.widget.Button;
import android.widget.TextView;
import android.view.View;
import android.view.ViewGroup;
import java.io.File;
import java.nio.file.Files;
import java.util.List;
import java.util.concurrent.atomic.AtomicLong;
import java.util.concurrent.atomic.AtomicReference;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Rule;
import org.junit.Test;
import org.junit.rules.TemporaryFolder;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RobolectricTestRunner;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.annotation.Config;
import org.robolectric.shadows.ShadowDialog;

@RunWith(RobolectricTestRunner.class)
@Config(sdk = 35)
public class NativeMeetingQueueTest {
    @Rule public final TemporaryFolder tmp = new TemporaryFolder();
    private final NativeMeetingSpool.Scope scope = new NativeMeetingSpool.Scope("server", "https://spool.example", "owner", "removed-project");
    private final NativeMeetingNetwork.Login owner = login(scope.server(), scope.origin(), scope.account(), "owner-session");

    @Test public void localQueueCanDiscardAfterProjectRevocationAndNeverCrossesAccountOrRoute() throws Exception {
        var spool = new NativeMeetingSpool(tmp.newFolder());
        var own = saved(spool, scope, "Owner's recording");
        var other = saved(spool, new NativeMeetingSpool.Scope(scope.server(), scope.origin(), "other", scope.project()), "Other recording");
        var otherRoute = saved(spool, new NativeMeetingSpool.Scope(scope.server(), "https://other.example", scope.account(), scope.project()), "Other route recording");
        var capture = new NativeMeetingCapture(RuntimeEnvironment.getApplication(), spool);
        capture.login(owner);
        capture.projectRevoked(scope);
        NativeVoiceTest.await(() -> capture.pendingRecordings(owner).size() == 1);
        var row = capture.pendingRecordings(owner).get(0);
        assertEquals(own.key, row.key());
        assertEquals("meetings.localAccessLost", row.status());
        assertFalse(row.canRetry());
        assertTrue(row.canDiscard());
        for (var rejected : List.of(login(scope.server(), scope.origin(), "other", "other-session"),
                login(scope.server(), otherRoute.scope.origin(), scope.account(), "other-route-session"),
                login("other-server", scope.origin(), scope.account(), owner.csrf()),
                login(scope.server(), scope.origin(), scope.account(), "stale-session"))) {
            assertTrue(capture.pendingRecordings(rejected).isEmpty());
            capture.resolveLocal(rejected, scope, own.key, true, error -> fail(error.toString()));
        }
        capture.resolveLocal(owner, other.scope, other.key, true, error -> fail(error.toString()));
        capture.revoke(scope.server(), scope.origin());
        assertTrue(capture.pendingRecordings(owner).isEmpty());
        capture.resolveLocal(owner, scope, own.key, true, error -> fail(error.toString()));
        assertTrue(own.dir.isDirectory());
        var current = login(scope.server(), scope.origin(), scope.account(), "new-owner-session");
        capture.login(current);
        assertEquals("meetings.localAccessLost", capture.pendingRecordings(current).get(0).status());
        capture.resolveLocal(current, scope, own.key, true, error -> fail(error.toString()));
        NativeVoiceTest.await(() -> capture.pendingRecordings(current).isEmpty());
        assertFalse(own.dir.exists());
        assertTrue(other.dir.isDirectory());
        assertTrue(otherRoute.dir.isDirectory());
    }

    @Test public void missingLocalChunkIsDiscardOnlyAfterRestartAndNeedsConfirmation() throws Exception {
        var spool = new NativeMeetingSpool(tmp.newFolder());
        var job = spool.create(scope, "Interrupted review", "Android");
        job.identify("meeting-01");
        job.add(new short[1600], 1600);
        job.add(new short[1600], 1600);
        job.seal(true);
        var missing = (NativeMeetingSpool.Chunk) job.nextUpload();
        assertTrue(missing.file().delete());
        var tail = new File(job.dir, "2-1600.wav");
        assertTrue(tail.isFile());
        assertTrue(spool.recover().get(0).isMissingChunk());
        var capture = new NativeMeetingCapture(RuntimeEnvironment.getApplication(), spool);
        capture.login(owner);
        NativeVoiceTest.await(() -> capture.pendingRecordings(owner).size() == 1);
        var row = capture.pendingRecordings(owner).get(0);
        assertEquals(NativeMeetingCapture.MISSING_CHUNK, row.status());
        assertFalse(row.canRetry());
        assertTrue(row.canDiscard());
        capture.resolveLocal(owner, scope, job.key, false, error -> fail(error.toString()));
        assertTrue(tail.isFile());

        try (var activity = Robolectric.buildActivity(Activity.class).setup()) {
            var ui = new NativeUi(activity.get(), false, "en");
            var auth = new AtomicReference<>(owner);
            var opened = new AtomicReference<AlertDialog>();
            var sidebar = new NativeSidebar(ui, new NativeSidebarState(), id -> new JSONObject(), () -> {}, id -> {}, id -> {}, () -> {}, () -> {}, () -> {});
            sidebar.localRecordingsAction(() -> NativeMeetingQueueDialog.show(ui, capture, auth::get, id -> id, opened::set, dialog -> {}));
            sidebar.bind(new JSONObject().put("id", scope.account()), new JSONArray(), new JSONArray(), "", "", "", false);
            sidebar.localRecordingsAvailable(true);
            assertTrue(sidebar.findViewWithTag("local-recordings").performClick());
            var dialog = opened.get();
            assertNotNull(dialog);
            String discardLabel = ui.t("meetings.discardLocalRecording");
            var root = dialog.getWindow().getDecorView();
            assertNotNull(text(root, job.title));
            assertNotNull(text(root, ui.t(NativeMeetingCapture.MISSING_CHUNK)));
            assertNull(text(root, ui.t("Retry")));
            Button discard = (Button) text(root, discardLabel);
            assertTrue(discard.performClick());
            var confirmation = (AlertDialog) ShadowDialog.getLatestDialog();
            confirmation.getButton(AlertDialog.BUTTON_NEGATIVE).performClick();
            org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            assertTrue(tail.isFile());
            assertTrue(discard.performClick());
            confirmation = (AlertDialog) ShadowDialog.getLatestDialog();
            assertNotNull(text(confirmation.getWindow().getDecorView(), ui.t("meetings.discardLocalRecordingConfirm")));
            confirmation.getButton(AlertDialog.BUTTON_POSITIVE).performClick();
            NativeVoiceTest.await(() -> capture.pendingRecordings(owner).isEmpty());
            assertFalse(tail.exists());
            assertTrue(spool.recover().isEmpty());
            dialog.dismiss();
        }
    }

    @Test public void freeSpaceReserveBlocksNewAudioWithoutDeletingSavedChunks() throws Exception {
        int samples = NativeMeetingSpool.CHUNK_SAMPLES;
        long chunkBytes = 44 + 2L * samples;
        var freeBytes = new AtomicLong(NativeMeetingSpool.FREE_SPACE_RESERVE + chunkBytes);
        var spool = new NativeMeetingSpool(new File(tmp.newFolder(), "spool"), NativeMeetingSpool.MAX_BYTES, volume -> {
            assertTrue(volume.isDirectory());
            return freeBytes.get();
        });
        var job = spool.create(scope, "Review", "Android");
        job.checkChunkCapacity();
        job.add(new short[samples], samples);
        freeBytes.decrementAndGet();
        assertThrows(NativeMeetingSpool.Limit.class, job::checkChunkCapacity);
        assertThrows(NativeMeetingSpool.Limit.class, () -> job.add(new short[samples], samples));
        assertThrows(NativeMeetingSpool.Limit.class, () -> spool.create(scope, "Second", "Android"));
        job.seal(true);
        var recovered = spool.recover().get(0);
        var chunk = (NativeMeetingSpool.Chunk) recovered.nextUpload();
        assertTrue(Files.exists(chunk.file().toPath()));
        recovered.acknowledge(chunk);
        assertEquals(new NativeMeetingSpool.Finish(1, true), recovered.nextUpload());
    }

    private static NativeMeetingSpool.Job saved(NativeMeetingSpool spool, NativeMeetingSpool.Scope scope, String title) throws Exception {
        var job = spool.create(scope, title, "Android");
        job.add(new short[1600], 1600);
        job.seal(true);
        return job;
    }

    private static NativeMeetingNetwork.Login login(String server, String origin, String account, String csrf) {
        return new NativeMeetingNetwork.Login(server, origin, account, null, csrf, "en");
    }

    private static View text(View view, String value) {
        if (view instanceof TextView text && value.contentEquals(text.getText())) return view;
        if (view instanceof ViewGroup group) for (int i = 0; i < group.getChildCount(); i++) {
            View match = text(group.getChildAt(i), value);
            if (match != null) return match;
        }
        return null;
    }
}
