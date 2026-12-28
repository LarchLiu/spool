package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.content.Intent;
import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.media.AudioManager;
import android.media.AudioRecord;
import android.media.AudioRecordingConfiguration;
import android.os.Looper;
import android.view.KeyEvent;
import android.view.View;
import android.view.ViewGroup;
import android.widget.Button;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.SeekBar;
import android.widget.TextView;
import java.io.File;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.nio.file.Files;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.Executor;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.function.Predicate;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Rule;
import org.junit.Test;
import org.junit.rules.TemporaryFolder;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RobolectricTestRunner;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.Implementation;
import org.robolectric.annotation.Implements;
import org.robolectric.shadows.ShadowAudioRecord;
import org.robolectric.util.ReflectionHelpers;

@RunWith(RobolectricTestRunner.class)
@Config(sdk = 35, shadows = NativeMeetingTest.MicConfiguration.class)
public class NativeMeetingTest {
    @Rule public final TemporaryFolder tmp = new TemporaryFolder();
    private final NativeMeetingSpool.Scope project = new NativeMeetingSpool.Scope("profile", "https://spool.example", "owner", "project-a");

    @Test public void pendingJobsAcrossAccountsShareTheDesktopLimitAndFreeSlotsOnRemoval() throws Exception {
        File dir = tmp.newFolder();
        var spool = new NativeMeetingSpool(dir);
        for (int i = 0; i < 16; i++) {
            var scope = new NativeMeetingSpool.Scope("server-" + i, project.origin(), "account-" + i, project.project());
            spool.create(scope, "Pending " + i, "Android").seal(true);
        }
        var reopened = new NativeMeetingSpool(dir);
        var recovered = reopened.recover().jobs();
        assertEquals(16, recovered.size());
        assertThrows(NativeMeetingSpool.Limit.class, () -> reopened.create(project, "Blocked", "Android"));
        reopened.cleanupFinished(recovered.get(0).confirmFinish());
        assertNotNull(reopened.create(project, "Available again", "Android"));
    }

    @Test public void recorderStopsAtTheSharedByteLimitAndTheRecoveredAudioStillDrains() throws Exception {
        var context = RuntimeEnvironment.getApplication();
        Shadows.shadowOf(context).grantPermissions(android.Manifest.permission.RECORD_AUDIO);
        var dir = tmp.newFolder();
        int samples = NativeMeetingSpool.CHUNK_SAMPLES;
        long budget = 2 * (44L + 2L * samples);
        var spool = new NativeMeetingSpool(dir, budget, volume -> Long.MAX_VALUE);
        var other = new NativeMeetingSpool.Scope("other-server", project.origin(), "other-account", project.project());
        var backlog = spool.create(other, "Existing audio", "Android");
        backlog.identify("existing-id");
        backlog.add(new short[samples], samples);
        var capture = new NativeMeetingCapture(context, spool);
        var previous = ReflectionHelpers.getStaticField(NativeMeetingCapture.class, "instance");
        ReflectionHelpers.setStaticField(NativeMeetingCapture.class, "instance", capture);
        var take = new NativeMeetingCapture.Take(project, "Last free chunk", "Project", "en");
        AtomicInteger readSamples = new AtomicInteger();
        ShadowAudioRecord.setSource(new ShadowAudioRecord.AudioRecordSource() {
            @Override public int readInShortArray(short[] buffer, int offset, int size, boolean blocking) {
                readSamples.addAndGet(size);
                return size;
            }
        });
        var service = Robolectric.buildService(MeetingRecorderService.class).create();
        try {
            ReflectionHelpers.setField(capture, "active", take);
            service.get().onStartCommand(new Intent(context, MeetingRecorderService.class).setAction(MeetingRecorderService.START)
                    .putExtra(MeetingRecorderService.TOKEN, take.token), 0, 1);
            NativeVoiceTest.await(() -> capture.snapshot() == null);
            assertEquals(samples, readSamples.get());
            assertEquals(NativeMeetingCapture.STORAGE_LIMIT, capture.captureFailure(project, take.token).error());
            assertNull(ReflectionHelpers.getField(service.get(), "mic"));
            var reopened = new NativeMeetingSpool(dir, budget, volume -> Long.MAX_VALUE);
            var recovered = reopened.recover().jobs();
            var saved = recovered.stream().filter(job -> job.scope.equals(project)).findFirst().orElseThrow();
            assertThrows(NativeMeetingSpool.Limit.class, () -> reopened.create(project, "Still full", "Android"));
            var chunk = (NativeMeetingSpool.Chunk) saved.nextUpload();
            assertEquals(samples, chunk.samples());
            saved.acknowledge(chunk);
            assertEquals(new NativeMeetingSpool.Finish(1, true), saved.nextUpload());
            assertNotNull(reopened.create(project, "New take after ACK", "Android"));
            var existing = recovered.stream().filter(job -> job.scope.equals(other)).findFirst().orElseThrow();
            assertEquals(1, ((NativeMeetingSpool.Chunk) existing.nextUpload()).seq());
        } finally {
            capture.control(take.token, MeetingRecorderService.STOP);
            try { NativeVoiceTest.await(() -> capture.snapshot() == null); }
            finally {
                service.destroy();
                ShadowAudioRecord.clearSource();
                ReflectionHelpers.setStaticField(NativeMeetingCapture.class, "instance", previous);
            }
        }
    }

    @Test public void recoveredRecordingNeverRestartsAndRetriesOnlyUnackedChunks() throws Exception {
        File dir = tmp.newFolder();
        NativeMeetingSpool spool = new NativeMeetingSpool(dir);
        NativeMeetingSpool.Job take = spool.create(project, "Release review", "Android");
        take.identify("meeting-01");
        short[] pcm = new short[NativeMeetingSpool.CHUNK_SAMPLES];
        pcm[0] = 0x1234;
        take.add(pcm, pcm.length);
        NativeMeetingSpool.Chunk first = (NativeMeetingSpool.Chunk) take.nextUpload();
        assertEquals(1, first.seq());
        assertEquals(0, first.start());
        byte[] bytes = Files.readAllBytes(first.file().toPath());
        ByteBuffer wav = ByteBuffer.wrap(bytes).order(ByteOrder.LITTLE_ENDIAN);
        assertEquals(44 + 960000, bytes.length);
        assertEquals(1, wav.getShort(22));
        assertEquals(16000, wav.getInt(24));
        assertEquals(16, wav.getShort(34));
        assertEquals(960000, wav.getInt(40));
        assertEquals(0x1234, wav.getShort(44));
        take.acknowledge(first);
        assertFalse(first.file().exists());
        take.add(pcm, 16000);
        Files.write(new File(take.dir, "chunk.partial").toPath(), new byte[]{1, 2, 3});

        List<NativeMeetingSpool.Job> recovered = new NativeMeetingSpool(dir).recover().jobs();
        assertEquals(1, recovered.size());
        NativeMeetingSpool.Job job = recovered.get(0);
        assertEquals(project, job.scope);
        assertEquals(take.key, job.key);
        assertEquals("meeting-01", job.id);
        assertTrue(job.isSealed());
        assertFalse(new File(job.dir, "chunk.partial").exists());
        assertEquals(30_000, job.acknowledgedMs());
        NativeMeetingSpool.Chunk remaining = (NativeMeetingSpool.Chunk) job.nextUpload();
        assertEquals(2, remaining.seq());
        assertEquals(480_000, remaining.start());
        assertEquals(16_000, remaining.samples());
        job.acknowledge(remaining);
        assertEquals(new NativeMeetingSpool.Finish(2, true), job.nextUpload());
        spool.cleanupFinished(job.confirmFinish());
        assertTrue(spool.recover().jobs().isEmpty());
    }

    @Test public void rejectedUploadKeepsUnsentAudioUntilExplicitRetryOrLocalDiscard() throws Exception {
        NativeMeetingSpool spool = new NativeMeetingSpool(tmp.newFolder());
        NativeMeetingSpool.Job job = spool.create(project, "Review", "Android");
        job.identify("existing-server-recording");
        job.add(new short[1600], 1600);
        job.acknowledge((NativeMeetingSpool.Chunk) job.nextUpload());
        job.add(new short[3200], 3200);
        job.reject();
        job = spool.recover().jobs().get(0);
        assertTrue(job.isRejected()); assertTrue(job.isSealed());
        NativeMeetingSpool.Chunk tail = (NativeMeetingSpool.Chunk) job.nextUpload();
        assertEquals(2, tail.seq()); assertEquals(3200, tail.samples()); assertTrue(tail.file().isFile());
        job.retryRejected();
        job = spool.recover().jobs().get(0);
        assertFalse(job.isRejected()); assertEquals("existing-server-recording", job.id);
        assertEquals(tail, job.nextUpload());
        job.reject(); job.discard();
        assertFalse(tail.file().exists()); assertTrue(spool.recover().jobs().isEmpty());
        for (int status : new int[]{400, 409, 413, 415, 422})
            assertTrue(new NativeMeetingNetwork.Failure(status, "rejected").uploadRejected());
        for (int status : new int[]{401, 403, 404, 408, 425, 429, 503})
            assertFalse(new NativeMeetingNetwork.Failure(status, "retry or reauthorize").uploadRejected());
    }

    @Test public void explicitlyFinishedRecordingRecoversWithoutInterruption() throws Exception {
        NativeMeetingSpool spool = new NativeMeetingSpool(tmp.newFolder());
        NativeMeetingSpool.Job job = spool.create(project, "Review", "Android");
        job.add(new short[12000], 12000);
        job.seal(false);
        NativeMeetingSpool.Job restored = spool.recover().jobs().get(0);
        assertTrue(restored.isSealed());
        NativeMeetingSpool.Chunk tail = (NativeMeetingSpool.Chunk) restored.nextUpload();
        assertEquals(12000, tail.samples());
        restored.acknowledge(tail);
        assertEquals(new NativeMeetingSpool.Finish(1, false), restored.nextUpload());
        NativeMeetingNetwork.Login same = new NativeMeetingNetwork.Login("profile", "https://spool.example", "owner", null, "", "en");
        assertTrue(same.matches(restored.scope));
        assertFalse(new NativeMeetingNetwork.Login("other", "https://spool.example", "owner", null, "", "en").matches(restored.scope));
        assertFalse(new NativeMeetingNetwork.Login("profile", "https://other.example", "owner", null, "", "en").matches(restored.scope));
        assertFalse(new NativeMeetingNetwork.Login("profile", "https://spool.example", "other", null, "", "en").matches(restored.scope));
        assertNotEquals(same.scope("project-b"), restored.scope);
    }

    @Test public void interruptedTailMustBeAcknowledgedBeforeFinishAndRemoval() throws Exception {
        NativeMeetingSpool spool = new NativeMeetingSpool(tmp.newFolder());
        NativeMeetingSpool.Job job = spool.create(project, "Review", "Android");
        assertNull(job.nextUpload()); // Uploader was idle immediately before Stop flushed the tail.
        job.add(new short[1600], 1600);
        job.seal(true);
        NativeMeetingSpool.Chunk tail = (NativeMeetingSpool.Chunk) job.nextUpload();
        assertEquals(1, tail.seq());
        assertTrue(tail.file().exists());
        assertEquals(tail, job.nextUpload());
        job.acknowledge(tail);
        assertFalse(tail.file().exists());
        assertEquals(new NativeMeetingSpool.Finish(1, true), job.nextUpload());
        assertEquals(new NativeMeetingSpool.Finish(1, true), spool.recover().jobs().get(0).nextUpload());
    }

    @Test public void interruptedFinishDoesNotSkipMissingUnacknowledgedAudio() throws Exception {
        NativeMeetingSpool spool = new NativeMeetingSpool(tmp.newFolder());
        NativeMeetingSpool.Job job = spool.create(project, "Review", "Android");
        job.add(new short[1600], 1600);
        NativeMeetingSpool.Chunk tail = (NativeMeetingSpool.Chunk) job.nextUpload();
        job.seal(true);
        assertTrue(tail.file().delete());
        assertThrows(java.io.IOException.class, job::nextUpload);
        assertThrows(java.io.IOException.class, spool.recover().jobs().get(0)::nextUpload);
    }

    @Test public void onlyFreshSameScopeGrantsRestoreDeniedRecordings() throws Exception {
        NativeMeetingCapture capture = NativeMeetingCapture.get(RuntimeEnvironment.getApplication());
        var login = new NativeMeetingNetwork.Login(project.server(), project.origin(), project.account(), null, "meeting-csrf", "en");
        capture.login(login);
        var other = login.scope("project-b");
        var spool = new NativeMeetingSpool(tmp.newFolder());
        var manageable = spool.create(project, "Manageable", "Android");
        manageable.identify("owned-recording");
        var forbidden = spool.create(project, "Forbidden", "Android");
        forbidden.identify("other-recording");
        var missing = spool.create(project, "Missing", "Android");
        missing.identify("missing-recording");
        var awaitingCreate = spool.create(project, "Not created yet", "Android");
        var unrelated = spool.create(other, "Other project", "Android");
        List<NativeMeetingSpool.Job> jobs = ReflectionHelpers.getField(capture, "jobs");
        var fixtures = List.of(manageable, forbidden, missing, awaitingCreate, unrelated);
        jobs.addAll(fixtures);
        JSONArray archive = new JSONArray()
                .put(new JSONObject().put("id", manageable.id).put("can_manage", true))
                .put(new JSONObject().put("id", forbidden.id).put("can_manage", false));
        try {
            var stale = capture.beginProjectAuthorization(login, project);
            assertNotNull(stale);
            capture.projectRevoked(project);
            capture.projectRevoked(other);
            var afterRevocation = capture.beginProjectAuthorization(login, project);
            capture.projectAuthorization(stale, true, archive);
            assertFalse(uploadAllowed(capture, manageable));

            var differentLogin = new NativeMeetingNetwork.Login(project.server(), project.origin(), project.account(), null, "different-csrf", "en");
            capture.login(differentLogin);
            capture.projectAuthorization(afterRevocation, true, archive);
            assertFalse(uploadAllowed(capture, manageable));
            assertNull(capture.beginProjectAuthorization(login, project));
            assertNull(capture.beginProjectAuthorization(differentLogin,
                    new NativeMeetingSpool.Scope(project.server(), "https://other.example", project.account(), project.project())));

            capture.login(login);
            var older = capture.beginProjectAuthorization(login, project);
            var restored = capture.beginProjectAuthorization(login, project);
            capture.projectAuthorization(restored, true, archive);
            capture.projectAuthorization(older, false, new JSONArray());
            assertTrue(uploadAllowed(capture, manageable));
            assertTrue(uploadAllowed(capture, awaitingCreate));
            assertFalse(uploadAllowed(capture, forbidden));
            assertFalse(uploadAllowed(capture, missing));
            assertFalse(uploadAllowed(capture, unrelated));
        } finally {
            jobs.removeAll(fixtures);
            capture.disconnect(project.server());
        }
    }

    private static boolean uploadAllowed(NativeMeetingCapture capture, NativeMeetingSpool.Job job) {
        return ReflectionHelpers.callInstanceMethod(capture, "allowed", ReflectionHelpers.ClassParameter.from(NativeMeetingSpool.Job.class, job));
    }

    @Test public void failedTakeRemainsQueryableByExactScopeAndTokenAfterItStops() throws Exception {
        var context = RuntimeEnvironment.getApplication();
        Shadows.shadowOf(context).grantPermissions(android.Manifest.permission.POST_NOTIFICATIONS);
        NativeMeetingCapture capture = NativeMeetingCapture.get(context);
        var take = new NativeMeetingCapture.Take(project, "Private title", "Private project", "en");
        take.mode = NativeMeetingCapture.Mode.RECORDING;
        take.job = new NativeMeetingSpool(tmp.newFolder()).create(project, take.title, "Android");
        ReflectionHelpers.setField(capture, "active", take);
        capture.ended(take, NativeMeetingCapture.STORAGE_FAILED);
        assertNull(capture.snapshot());
        assertNull(capture.captureFailure(project, "unrelated-token"));
        var other = new NativeMeetingSpool.Scope(project.server(), project.origin(), "other-owner", project.project());
        assertNull(capture.captureFailure(other, take.token));
        assertEquals(project, capture.notificationScope(take.token));
        assertEquals(NativeMeetingCapture.STORAGE_FAILED, capture.captureFailure(project, take.token).error());
        take.job.identify("recovered-id");
        var failure = capture.captureFailure(project, "");
        assertEquals("recovered-id", failure.id());
        assertEquals(take.token, failure.token());
        var manager = context.getSystemService(android.app.NotificationManager.class);
        var notice = Arrays.stream(manager.getActiveNotifications()).filter(item -> take.token.equals(item.getTag())).findFirst().orElseThrow().getNotification();
        assertEquals(android.app.Notification.VISIBILITY_PRIVATE, notice.visibility);
        assertEquals(NativeText.translate(NativeMeetingCapture.STORAGE_FAILED, "en"), notice.extras.getCharSequence(android.app.Notification.EXTRA_TEXT));
        assertFalse(notice.extras.toString().contains(take.title));
        assertNotNull(capture.captureFailure(project, take.token)); // State is not consumed by polling or notification.

        var replacement = new NativeMeetingCapture.Take(project, "Replacement", "Project", "en");
        replacement.job = new NativeMeetingSpool(tmp.newFolder()).create(project, replacement.title, "Android");
        ReflectionHelpers.setField(capture, "active", replacement);
        capture.started(replacement, replacement.job);
        capture.ended(replacement, "");
        assertNull(capture.captureFailure(project, ""));
        assertNull(capture.notificationScope(take.token));
        assertFalse(Arrays.stream(manager.getActiveNotifications()).anyMatch(item -> take.token.equals(item.getTag())));
    }

    @Test public void microphoneFailureAfterStartupPreservesTheInterruptedTail() throws Exception {
        var context = RuntimeEnvironment.getApplication();
        Shadows.shadowOf(context).grantPermissions(android.Manifest.permission.RECORD_AUDIO);
        NativeMeetingCapture capture = NativeMeetingCapture.get(context);
        var take = new NativeMeetingCapture.Take(project, "Review", "Project", "en");
        ReflectionHelpers.setField(capture, "active", take);
        var reads = new AtomicInteger();
        ShadowAudioRecord.setSource(new ShadowAudioRecord.AudioRecordSource() {
            @Override public int readInShortArray(short[] buffer, int offset, int size, boolean blocking) {
                if (reads.getAndIncrement() != 0) return android.media.AudioRecord.ERROR_DEAD_OBJECT;
                buffer[offset] = Short.MAX_VALUE;
                return size;
            }
        });
        var controller = Robolectric.buildService(MeetingRecorderService.class).create();
        try {
            var service = controller.get();
            service.onStartCommand(new android.content.Intent(context, MeetingRecorderService.class).setAction(MeetingRecorderService.START)
                    .putExtra(MeetingRecorderService.TOKEN, take.token), 0, 1);
            long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(5);
            while (capture.snapshot() != null && System.nanoTime() < deadline) {
                Thread.sleep(10);
                idle(0);
            }
            assertNull(capture.snapshot());
            var wakeLock = Shadows.shadowOf(context.getSystemService(android.os.PowerManager.class)).getLatestWakeLock();
            assertNotNull(wakeLock); assertFalse(wakeLock.isHeld());
            assertNull(ReflectionHelpers.getField(service, "recordingCallback"));
            assertEquals(2, reads.get());
            assertEquals(NativeMeetingCapture.MICROPHONE_FAILED, capture.captureFailure(project, take.token).error());
            NativeMeetingSpool.Chunk tail = (NativeMeetingSpool.Chunk) take.job.nextUpload();
            assertEquals(1600, tail.samples());
            take.job.acknowledge(tail);
            assertEquals(new NativeMeetingSpool.Finish(1, true), take.job.nextUpload());
        } finally {
            controller.destroy();
            ShadowAudioRecord.clearSource();
            if (take.job != null) take.job.discard();
        }
    }

    // Robolectric's AudioRecord can supply PCM but has no platform recording monitor service.
    @Implements(className = "android.media.AudioRecordingMonitorImpl", isInAndroidSdk = false, minSdk = 29)
    public static class MicConfiguration {
        static volatile AudioRecordingConfiguration current;
        static volatile AudioManager.AudioRecordingCallback callback;

        @Implementation protected void registerAudioRecordingCallback(Executor executor, AudioManager.AudioRecordingCallback next) {
            callback = next; // Don't dispatch an event for a recording config that hasn't changed.
        }
        @Implementation protected void unregisterAudioRecordingCallback(AudioManager.AudioRecordingCallback previous) {
            callback = null;
        }
        @Implementation protected AudioRecordingConfiguration getActiveRecordingConfiguration() { return current; }

        static AudioRecordingConfiguration silenced() {
            var configuration = ReflectionHelpers.callConstructor(AudioRecordingConfiguration.class);
            ReflectionHelpers.setField(configuration, "mClientSilenced", true);
            return configuration;
        }
    }

    @Test
    public void alreadySilencedMicrophoneStopsBeforeItsFirstRead() throws Exception {
        checkAlreadySilencedMic(false);
    }

    @Test public void alreadySilencedResumeKeepsTheTailFromBeforePause() throws Exception {
        checkAlreadySilencedMic(true);
    }

    private void checkAlreadySilencedMic(boolean resume) throws Exception {
        var context = RuntimeEnvironment.getApplication();
        Shadows.shadowOf(context).grantPermissions(android.Manifest.permission.RECORD_AUDIO);
        var spool = new NativeMeetingSpool(tmp.newFolder());
        var capture = new NativeMeetingCapture(context, spool);
        var previous = ReflectionHelpers.getStaticField(NativeMeetingCapture.class, "instance");
        ReflectionHelpers.setStaticField(NativeMeetingCapture.class, "instance", capture);
        var take = new NativeMeetingCapture.Take(project, "Review", "Project", "en");
        ReflectionHelpers.setField(capture, "active", take);
        CountDownLatch reading = new CountDownLatch(1), returnRead = new CountDownLatch(1);
        var reads = new AtomicInteger();
        MicConfiguration.current = resume ? null : MicConfiguration.silenced();
        ShadowAudioRecord.setSource(new ShadowAudioRecord.AudioRecordSource() {
            @Override public int readInShortArray(short[] buffer, int offset, int size, boolean blocking) {
                if (resume && reads.getAndIncrement() == 0) {
                    reading.countDown();
                    if (unblocked(returnRead)) return pcmRead(buffer, offset, (short) 4096);
                } else if (!resume) reads.incrementAndGet();
                return AudioRecord.ERROR_DEAD_OBJECT;
            }
        });
        var service = Robolectric.buildService(MeetingRecorderService.class).create();
        try {
            service.get().onStartCommand(new Intent(context, MeetingRecorderService.class).setAction(MeetingRecorderService.START)
                    .putExtra(MeetingRecorderService.TOKEN, take.token), 0, 1);
            if (resume) {
                assertTrue(reading.await(5, TimeUnit.SECONDS));
                capture.control(take.token, MeetingRecorderService.PAUSE);
                returnRead.countDown();
                NativeVoiceTest.await(() -> take.mode == NativeMeetingCapture.Mode.PAUSED);
                assertNull(MicConfiguration.callback);
                MicConfiguration.current = MicConfiguration.silenced();
                capture.control(take.token, MeetingRecorderService.RESUME);
            }
            NativeVoiceTest.await(() -> capture.snapshot() == null);
            assertEquals(resume ? 1 : 0, reads.get());
            assertNull(MicConfiguration.callback);
            assertEquals(NativeMeetingCapture.MICROPHONE_FAILED, capture.captureFailure(project, take.token).error());
            if (resume) {
                var tail = (NativeMeetingSpool.Chunk) take.job.nextUpload();
                assertEquals(1280, tail.samples());
                take.job.acknowledge(tail);
            }
            assertEquals(new NativeMeetingSpool.Finish(resume ? 1 : 0, true), take.job.nextUpload());
        } finally {
            capture.control(take.token, MeetingRecorderService.STOP);
            returnRead.countDown();
            try { NativeVoiceTest.await(() -> capture.snapshot() == null); }
            finally {
                service.destroy();
                ReflectionHelpers.setStaticField(NativeMeetingCapture.class, "instance", previous);
                ShadowAudioRecord.clearSource();
                MicConfiguration.current = null;
            }
        }
    }

    @Test public void microphoneServiceIsPrivateAndDoesNotRestartWithoutALiveUserStart() throws Exception {
        var context = RuntimeEnvironment.getApplication();
        var component = new android.content.ComponentName(context, MeetingRecorderService.class);
        var serviceInfo = context.getPackageManager().getServiceInfo(component, 0);
        assertFalse(serviceInfo.exported);
        assertEquals(android.content.pm.ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE, serviceInfo.getForegroundServiceType());
        var permissions = context.getPackageManager().getPackageInfo(context.getPackageName(), android.content.pm.PackageManager.GET_PERMISSIONS).requestedPermissions;
        assertTrue(List.of(permissions).contains(android.Manifest.permission.WAKE_LOCK));
        assertTrue(List.of(permissions).contains(android.Manifest.permission.FOREGROUND_SERVICE_MICROPHONE));
        var controller = org.robolectric.Robolectric.buildService(MeetingRecorderService.class).create();
        try {
            var service = controller.get();
            assertEquals(android.app.Service.START_NOT_STICKY, service.onStartCommand(null, 0, 1));
            var stale = new android.content.Intent(context, MeetingRecorderService.class).setAction(MeetingRecorderService.START)
                    .putExtra(MeetingRecorderService.TOKEN, "dead-process-token");
            assertEquals(android.app.Service.START_NOT_STICKY, service.onStartCommand(stale, 0, 2));
            assertNull(org.robolectric.Shadows.shadowOf(service).getLastForegroundNotification());
        } finally { controller.destroy(); }
    }

    @Test public void pauseDrainsOnlyTheInFlightReadBeforeFreezing() throws Exception {
        checkPauseDrain(false);
    }

    @Test public void quickResumeDiscardsUnreadAudioFromTheOldMicrophone() throws Exception {
        checkPauseDrain(true);
    }

    @Test public void pausedRecordingCanResumeAfterAnUploadFreesSpace() throws Exception {
        checkPauseDrain(false, true);
    }

    private void checkPauseDrain(boolean quickResume) throws Exception { checkPauseDrain(quickResume, false); }

    private void checkPauseDrain(boolean quickResume, boolean limited) throws Exception {
        var context = RuntimeEnvironment.getApplication();
        Shadows.shadowOf(context).grantPermissions(android.Manifest.permission.RECORD_AUDIO);
        var previous = NativeMeetingCapture.get(context);
        NativeMeetingCapture capture = limited ? new NativeMeetingCapture(context, new NativeMeetingSpool(tmp.newFolder(),
                44L + 2L * NativeMeetingSpool.CHUNK_SAMPLES, volume -> Long.MAX_VALUE)) : previous;
        if (limited) ReflectionHelpers.setStaticField(NativeMeetingCapture.class, "instance", capture);
        var take = new NativeMeetingCapture.Take(project, "Review", "Project", "en");
        ReflectionHelpers.setField(capture, "active", take);
        CountDownLatch readingTail = new CountDownLatch(1), returnTail = new CountDownLatch(1);
        CountDownLatch readingAfterResume = new CountDownLatch(1), returnAfterResume = new CountDownLatch(1);
        AtomicInteger reads = new AtomicInteger();
        var recorders = new AudioRecord[2];
        ShadowAudioRecord.setSourceProvider(recorder -> new ShadowAudioRecord.AudioRecordSource() {
            @Override public int readInShortArray(short[] chunk, int start, int size, boolean blocking) {
                if (!blocking || size < 1280) return AudioRecord.ERROR_BAD_VALUE;
                switch (reads.getAndIncrement()) {
                    case 0 -> { recorders[0] = recorder; return pcmRead(chunk, start, (short) 4096); }
                    case 1 -> {
                        readingTail.countDown();
                        if (unblocked(returnTail)) return pcmRead(chunk, start, Short.MIN_VALUE);
                    }
                    case 2 -> {
                        recorders[1] = recorder;
                        readingAfterResume.countDown();
                        if (unblocked(returnAfterResume)) return pcmRead(chunk, start, (short) 8192);
                    }
                    default -> { }
                }
                return AudioRecord.ERROR_INVALID_OPERATION;
            }
        });
        var controller = Robolectric.buildService(MeetingRecorderService.class).create();
        var service = controller.get();
        try {
            service.onStartCommand(new Intent(context, MeetingRecorderService.class)
                    .setAction(MeetingRecorderService.START).putExtra(MeetingRecorderService.TOKEN, take.token), 0, 1);
            assertTrue(readingTail.await(5, TimeUnit.SECONDS));
            capture.control(take.token, MeetingRecorderService.PAUSE);
            assertEquals(NativeMeetingCapture.Mode.PAUSING, capture.snapshot().mode());
            assertEquals(80, capture.snapshot().duration());
            assertArrayEquals(new int[]{45}, capture.waveform(take.token));
            if (quickResume) {
                capture.control(take.token, MeetingRecorderService.RESUME);
                assertEquals(NativeMeetingCapture.Mode.RESUMING, capture.snapshot().mode());
                capture.control(take.token, MeetingRecorderService.PAUSE);
                assertEquals(NativeMeetingCapture.Mode.PAUSING, capture.snapshot().mode());
                capture.control(take.token, MeetingRecorderService.RESUME);
                assertEquals(NativeMeetingCapture.Mode.RESUMING, capture.snapshot().mode());
            }
            returnTail.countDown();
            if (!quickResume) {
                NativeVoiceTest.await(() -> take.mode == NativeMeetingCapture.Mode.PAUSED);
                idle(1250);
                assertEquals(2, reads.get());
                assertEquals(160, capture.snapshot().duration());
                assertArrayEquals(new int[]{45, 100}, capture.waveform(take.token));
                if (limited) {
                    capture.control(take.token, MeetingRecorderService.RESUME);
                    NativeVoiceTest.await(() -> capture.resumeBlocked(take.token));
                    assertEquals(NativeMeetingCapture.Mode.PAUSED, capture.snapshot().mode());
                    assertEquals(2, reads.get());
                    take.job.acknowledge((NativeMeetingSpool.Chunk) take.job.nextUpload());
                }
                capture.control(take.token, MeetingRecorderService.RESUME);
            }
            assertTrue(readingAfterResume.await(5, TimeUnit.SECONDS));
            assertNotSame(recorders[0], recorders[1]);
            assertEquals(AudioRecord.STATE_UNINITIALIZED, recorders[0].getState());
            if (!limited) {
                var tail = (NativeMeetingSpool.Chunk) take.job.nextUpload();
                assertEquals(2560, tail.samples());
                assertEquals(Short.MIN_VALUE, ByteBuffer.wrap(Files.readAllBytes(tail.file().toPath()))
                        .order(ByteOrder.LITTLE_ENDIAN).getShort(44 + 1280 * 2));
                take.job.acknowledge(tail);
            }
            assertEquals(160, capture.snapshot().duration());
            assertEquals(160, capture.snapshot().uploaded());
            assertArrayEquals(new int[]{45, 100}, capture.waveform(take.token));

            capture.control(take.token, MeetingRecorderService.STOP);
            returnAfterResume.countDown();
            NativeVoiceTest.await(() -> capture.snapshot() == null);
            var resumed = (NativeMeetingSpool.Chunk) take.job.nextUpload();
            assertEquals(2560, resumed.start());
            assertEquals(1280, resumed.samples());
            assertEquals(3, reads.get());
            assertEquals(240, take.durationMs());
            take.job.acknowledge(resumed);
            assertEquals(new NativeMeetingSpool.Finish(2, false), take.job.nextUpload());
        } finally {
            capture.control(take.token, MeetingRecorderService.STOP);
            returnTail.countDown();
            returnAfterResume.countDown();
            try { NativeVoiceTest.await(() -> capture.snapshot() == null); }
            finally {
                controller.destroy();
                ShadowAudioRecord.clearSource();
                if (limited) ReflectionHelpers.setStaticField(NativeMeetingCapture.class, "instance", previous);
                if (take.job != null) take.job.discard();
            }
        }
    }

    private static int pcmRead(short[] chunk, int start, short value) {
        Arrays.fill(chunk, start, start + 1280, value);
        return 1280;
    }

    private static boolean unblocked(CountDownLatch latch) {
        try { return latch.await(5, TimeUnit.SECONDS); }
        catch (InterruptedException interrupted) { Thread.currentThread().interrupt(); return false; }
    }

    @Test public void waveformShowsQuietSpeechWithoutOverstatingShortPeaks() {
        var take = new NativeMeetingCapture.Take(project, "Review", "Project", "en");
        take.mode = NativeMeetingCapture.Mode.RECORDING;
        short[] pcm = new short[1282];
        pcm[0] = Short.MIN_VALUE; // 读入范围之外。
        Arrays.fill(pcm, 1, 1281, (short) -1024);
        take.captured(pcm, 1, 640);
        assertArrayEquals(new int[0], take.waveform());
        take.captured(pcm, 641, 640);
        Arrays.fill(pcm, 1, 1281, (short) 0);
        pcm[1] = Short.MIN_VALUE;
        take.captured(pcm, 1, 1280);
        Arrays.fill(pcm, 1, 1281, Short.MIN_VALUE);
        take.captured(pcm, 1, 1280);
        Arrays.fill(pcm, 1, 1281, (short) 0);
        take.captured(pcm, 1, 1280);
        assertArrayEquals(new int[]{21, 20, 100, 0}, take.waveform());
        for (int i = 0; i < 38; i++) take.captured(pcm, 1, 1280);
        Arrays.fill(pcm, 1, 1281, (short) 8192);
        take.captured(pcm, 1, 1280);
        int[] expected = new int[40];
        expected[39] = 65;
        assertArrayEquals(expected, take.waveform());
    }

    @Test @GraphicsMode(GraphicsMode.Mode.NATIVE)
    public void localMeetingShowsRealLevelsAndElapsedTimeThenRestoresPlaybackOnStop() throws Exception {
        NativeMeetingCapture capture = NativeMeetingCapture.get(RuntimeEnvironment.getApplication());
        var take = new NativeMeetingCapture.Take(project, "Review", "Project", "en");
        take.job = new NativeMeetingSpool(tmp.newFolder()).create(project, "Review", "Android");
        take.job.identify("local-meeting");
        ReflectionHelpers.setField(capture, "active", take);
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            // 会议窗口使用经过对比度校准的默认快照，不能以父级原始 WebPalette 为像素期望。
            int primary = NativeCodePresentation.defaults(ui).palette.primary;
            take.mode = NativeMeetingCapture.Mode.RECORDING;
            short[] pcm = new short[NativeMeetingSpool.RATE];
            NativeMeetingWindow window = meetingWindow(ui, capture, "local-meeting", "local-meeting");
            try {
                View root = window.getWindow().getDecorView();
                assertText(root, "Recording");
                assertText(root, "00:00");
                var meter = (NativeMeetingWaveform) find(root, view -> view instanceof NativeMeetingWaveform);
                assertNotNull(meter);
                assertEquals("Microphone level", meter.getContentDescription());
                assertFalse(meter.isClickable());
                assertNull(meter.createAccessibilityNodeInfo().getRangeInfo());
                Bitmap empty = drawMeter(meter);
                assertEquals(0, empty.getPixel(316, 15));
                assertPlayback(root, false);

                take.captured(pcm, 0, pcm.length);
                idle(250);
                assertText(root, "Recording");
                assertText(root, "00:01");
                assertText(root, "Uploaded 00:00  ·  Pending upload 00:01");
                assertEquals(0f, meter.createAccessibilityNodeInfo().getRangeInfo().getCurrent(), 0f);
                Bitmap silence = drawMeter(meter);
                assertEquals(primary, silence.getPixel(316, 15));
                assertEquals(0, silence.getPixel(316, 2));

                Arrays.fill(pcm, (short) -1024);
                take.captured(pcm, 0, pcm.length - 1280);
                idle(250);
                assertEquals(.21f, meter.createAccessibilityNodeInfo().getRangeInfo().getCurrent(), 0f);
                assertEquals(primary, drawMeter(meter).getPixel(316, 13));
                capture.control(take.token, MeetingRecorderService.PAUSE);
                assertText(root, ui.t("meetings.statusPausing"));
                assertText(root, "00:01");
                assertText(root, "Resume recording");
                assertText(root, "Stop recording");
                assertPlayback(root, false);

                // The last read completes a waveform bucket and brings the timer to 2 seconds.
                Arrays.fill(pcm, Short.MIN_VALUE);
                take.captured(pcm, 0, 1280);
                assertTrue(take.finishPause());
                capture.changed(take);
                View pausedRoot = window.getWindow().getDecorView();
                var pausedMeter = (NativeMeetingWaveform) find(pausedRoot, view -> view instanceof NativeMeetingWaveform);
                assertNotNull(pausedMeter);
                assertEquals(1f, pausedMeter.createAccessibilityNodeInfo().getRangeInfo().getCurrent(), 0f);
                Bitmap paused = drawMeter(pausedMeter);
                assertEquals(primary, paused.getPixel(316, 2));
                idle(1250);
                assertText(pausedRoot, "Paused");
                assertText(pausedRoot, "00:02");
                assertPlayback(pausedRoot, false);
                assertTrue(paused.sameAs(drawMeter(pausedMeter)));
                capture.control(take.token, MeetingRecorderService.RESUME);
                Arrays.fill(pcm, (short) 0);
                take.captured(pcm, 0, pcm.length);
                idle(250);
                View resumedRoot = window.getWindow().getDecorView();
                assertText(resumedRoot, "Recording");
                assertText(resumedRoot, "00:03");
                var resumedMeter = (NativeMeetingWaveform) find(resumedRoot, view -> view instanceof NativeMeetingWaveform);
                assertEquals(0f, resumedMeter.createAccessibilityNodeInfo().getRangeInfo().getCurrent(), 0f);
                assertEquals(3000, capture.snapshot().duration());
                assertPlayback(resumedRoot, false);

                capture.control(take.token, MeetingRecorderService.STOP);
                assertNull(find(root, view -> view instanceof NativeMeetingWaveform));
                assertPlayback(root, true);
            } finally { window.dismiss(); }
        } finally { ReflectionHelpers.setField(capture, "active", null); }
    }

    @Test @Config(qualifiers = "w360dp-h800dp-mdpi") @GraphicsMode(GraphicsMode.Mode.NATIVE)
    public void recordingInspectorAndPollKeepTheActiveTakeAndUploadProgress() throws Exception {
        NativeMeetingCapture capture = NativeMeetingCapture.get(RuntimeEnvironment.getApplication());
        var take = new NativeMeetingCapture.Take(project, "版本发布周会", "示例项目", "zh-CN");
        take.job = new NativeMeetingSpool(tmp.newFolder()).create(project, take.title, "Android");
        take.job.identify("local-meeting");
        take.mode = NativeMeetingCapture.Mode.RECORDING;
        short[] firstChunk = new short[NativeMeetingSpool.CHUNK_SAMPLES];
        take.captured(firstChunk, 0, firstChunk.length);
        take.job.add(firstChunk, firstChunk.length);
        take.job.acknowledge((NativeMeetingSpool.Chunk) take.job.nextUpload());
        take.captured(firstChunk, 0, 10 * NativeMeetingSpool.RATE);
        short[] bucket = new short[NativeMeetingSpool.RATE * NativeMeetingCapture.WAVEFORM_BUCKET_MS / 1000];
        int[] amplitudes = {64, 256, 1024, 4608, 9216, 3584, 6144, 2048, 640, 256, 64, 64, 384, 2816, 5632, 1792, 10240, 6400, 1152, 512,
                192, 96, 128, 896, 2560, 7168, 12288, 5120, 1536, 3072, 896, 384, 96, 192, 1792, 4608, 9216, 5632, 2304, 768};
        for (int amplitude : amplitudes) {
            Arrays.fill(bucket, (short) amplitude);
            take.captured(bucket, 0, bucket.length);
        }

        JSONObject detail = new JSONObject().put("id", take.job.id).put("title", take.title)
                .put("status", "recording").put("device", "Android").put("can_manage", true)
                .put("duration_ms", 30_000).put("uploaded_ms", 30_000)
                .put("speakers", new JSONObject().put("speaker-1", "说话人 1").put("speaker-2", "说话人 2"))
                .put("segments", new JSONArray()
                        .put(new JSONObject().put("id", "segment-1").put("speaker", "speaker-1").put("start_ms", 2_000).put("end_ms", 8_000).put("text", "先确认这次发布的范围，再讨论上线前的检查项。"))
                        .put(new JSONObject().put("id", "segment-2").put("speaker", "speaker-2").put("start_ms", 11_000).put("end_ms", 17_000).put("text", "移动端的回归已经跑完，接下来核对桌面端的窗口表现。"))
                        .put(new JSONObject().put("id", "segment-3").put("speaker", "speaker-1").put("start_ms", 22_000).put("end_ms", 29_000).put("text", "我们把剩下的检查项整理到看板，方便跟进。")));
        var auth = new NativeMeetingNetwork.Login(project.server(), project.origin(), project.account(), null, "mock-token", take.language);
        AtomicInteger reads = new AtomicInteger();
        ReflectionHelpers.setField(capture, "active", take);
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            var ui = new NativeUi(controller.get(), false, take.language);
            var window = new NativeMeetingWindow(ui, project, capture, take.projectName, () -> auth, Runnable::run,
                    (title, failed) -> fail("Refreshing should not start a new recording"), id -> {}, "",
                    (login, scope) -> new NativeMeetingApi() {
                        @Override public void close() {}
                        @Override public void verify() {}
                        @Override public JSONObject request(String id, String action, JSONObject body) {
                            assertEquals(take.job.id, id);
                            assertEquals("read", action);
                            reads.incrementAndGet();
                            return detail;
                        }
                    });
            window.show();
            try {
                idle(0);
                View root = window.getWindow().getDecorView();
                var before = capture.snapshot();
                assertNull(find(root, v -> ui.t("Refresh").equals(v.getContentDescription())));
                assertFalse(assertText(root, ui.t("Retry")).isShown());
                assertEquals(1, reads.get());
                View inspector = find(root, v -> ui.t("meetings.details").equals(v.getContentDescription()));
                assertNotNull(inspector);
                assertFalse(inspector.isSelected());
                assertText(root, "正在录音");
                assertText(root, "00:43");
                assertText(root, "已上传 00:30  ·  待上传 00:13");
                View waveform = find(root, v -> v instanceof NativeMeetingWaveform);
                assertNotNull(waveform);
                layoutMeeting(root, 360);
                assertTrue(assertText(root, ui.t("meetings.pause")).isShown());
                assertTrue(assertText(root, ui.t("meetings.stop")).isShown());
                ProjectPluginScreenshots.capture(root, "meetings-recording", "android-recording-360");

                assertTrue(inspector.performClick());
                idle(250);
                layoutMeeting(root, 360);
                assertTrue(inspector.isSelected());
                assertTrue(assertText(root, "录音与转录").isShown());
                NativeDrawer drawer = (NativeDrawer) find(root, v -> v instanceof NativeDrawer);
                assertTrue(assertText(drawer, "设备").isShown());
                assertTrue(assertText(drawer, "Android").isShown());
                assertTrue(assertText(drawer, "项目").isShown());
                assertTrue(assertText(drawer, "示例项目").isShown());
                assertTrue(assertText(drawer, "00:43").isShown());
                assertTrue(assertText(drawer, "00:30").isShown());
                assertFalse(assertText(drawer, "说话人 1").isClickable());
                assertNull(find(drawer, v -> ui.t("meetings.renameSpeaker", "speaker", "说话人 1").equals(v.getContentDescription())));
                ProjectPluginScreenshots.capture(root, "meetings-recording", "android-inspector-360");
                idle(3_750);
                assertEquals(2, reads.get());
                assertEquals(before, capture.snapshot());
                assertTrue(find(drawer, v -> ui.t("Close sidebar").equals(v.getContentDescription())).performClick());
                idle(250);
                assertTrue(window.isShowing());
                assertFalse(inspector.isSelected());
                assertSame(waveform, find(root, v -> v instanceof NativeMeetingWaveform));
                assertEquals(before, capture.snapshot());

                layoutMeeting(root, 1024);
                assertTrue(inspector.performClick());
                layoutMeeting(root, 1024);
                assertTrue(inspector.isSelected());
                assertNull(find(root, v -> v instanceof NativeDrawer));
                assertTrue(assertText(root, "录音与转录").isShown());
                View stop = assertText(root, ui.t("meetings.stop"));
                int[] stopAt = new int[2], meterAt = new int[2];
                stop.getLocationInWindow(stopAt);
                waveform.getLocationInWindow(meterAt);
                assertTrue("Wide recording controls belong in the capture card above the waveform",
                        stopAt[1] + stop.getHeight() <= meterAt[1]);
                ProjectPluginScreenshots.capture(root, "meetings-recording", "android-recording-1024");
            } finally { window.dismiss(); }
        } finally { ReflectionHelpers.setField(capture, "active", null); }
    }

    @Test @Config(qualifiers = "w360dp-h800dp-mdpi") @GraphicsMode(GraphicsMode.Mode.NATIVE)
    public void archiveKeepsOneLiveRowAndUsesTheMeetingTabs() throws Exception {
        NativeMeetingCapture capture = NativeMeetingCapture.get(RuntimeEnvironment.getApplication());
        var take = new NativeMeetingCapture.Take(project, "Release review", "Project", "en");
        take.mode = NativeMeetingCapture.Mode.RECORDING;
        short[] second = new short[NativeMeetingSpool.RATE];
        take.captured(second, 0, second.length);
        var auth = new NativeMeetingNetwork.Login(project.server(), project.origin(), project.account(), null, "mock-token", "en");
        ReflectionHelpers.setField(capture, "active", take);
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            var ui = new NativeUi(controller.get(), false, "en");
            java.util.Map<String, String> values = new java.util.HashMap<>();
            NativeAppearancePreferences preferences = new NativeAppearancePreferences(new NativeAppearancePreferences.Storage() {
                public String read(String group) { return values.get(group); }
                public boolean save(String group, String value) { values.put(group, value); return true; }
            });
            NativeAppearanceRuntime runtime = new NativeAppearanceRuntime(new NativeTypographyRuntime());
            java.util.function.Supplier<NativeAppearanceSnapshot> refresh = () -> runtime.refresh("light", new NativeTypographyPreferences.Snapshot("normal", 0),
                    preferences.snapshot(), NativeAppearanceSystem.Signals.defaults(), controller.get().getResources().getConfiguration(),
                    controller.get().getResources().getDisplayMetrics(), 360, "en");
            ui.appearanceRuntime = runtime; ui.refreshPresentation(refresh.get(), "en");
            var remote = new JSONObject().put("id", "local-meeting").put("title", take.title)
                    .put("status", "recording").put("duration_ms", 1000).put("created_at", 1760000000000L);
            var window = new NativeMeetingWindow(ui, project, capture, "Project", () -> auth, Runnable::run,
                    (title, failed) -> fail("Unexpected capture start"), id -> {}, "", (login, scope) -> new NativeMeetingApi() {
                        @Override public void close() {}
                        @Override public void verify() {}
                        @Override public JSONObject request(String id, String action, JSONObject body) throws Exception {
                            assertEquals("read", action);
                            if (!id.isEmpty()) return remote;
                            return new JSONObject().put("meetings", take.job == null ? new JSONArray() : new JSONArray().put(remote));
                        }
                    });
            window.show();
            try {
                idle(0);
                View root = window.getWindow().getDecorView();
                View archive = find(root, v -> ui.t("meetings.archive").equals(v.getContentDescription()));
                assertNotNull(archive); archive.performClick(); idle(250);
                View drawer = find(root, v -> v instanceof NativeDrawer);
                ViewGroup row = archiveRow(drawer, take.title);
                assertTrue(row.isSelected()); assertText(row, "00:01");
                for (boolean more : new boolean[] {false, true, false}) {
                    assertNotEquals(NativeAppearancePreferences.Update.INVALID, preferences.update("accessibility", new JSONObject().put("contrast", more ? "more" : "system")));
                    refresh.get(); idle(0);
                    var background = row.getBackground(); background.setState(new int[] {android.R.attr.state_enabled}); background.setBounds(0, 0, 80, 60);
                    Bitmap image = Bitmap.createBitmap(80, 60, Bitmap.Config.ARGB_8888);
                    try {
                        background.draw(new Canvas(image));
                        assertEquals("普通选中会议仅保留背景，无障碍显示才增加描边", !more, image.getPixel(40, 0) == image.getPixel(40, 30));
                    } finally { image.recycle(); }
                    assertSame(row, archiveRow(drawer, take.title)); assertTrue(row.isSelected());
                }
                take.captured(second, 0, second.length); idle(250);
                assertSame(row, archiveRow(drawer, take.title)); assertText(row, "00:02");
                layoutMeeting(root, 360);
                ProjectPluginScreenshots.capture(root, "meetings-ui", "android-archive-recording-360");
                row.performClick(); idle(250);
                assertNotNull(find(root, v -> v instanceof NativeMeetingWaveform));

                take.job = new NativeMeetingSpool(tmp.newFolder()).create(project, take.title, "Android");
                take.job.identify("local-meeting");
                take.mode = NativeMeetingCapture.Mode.PAUSED; capture.changed(take); idle(0);
                archive.performClick(); idle(250); layoutMeeting(root, 360);
                drawer = find(root, v -> v instanceof NativeDrawer);
                row = archiveRow(drawer, take.title);
                assertTrue(row.isSelected());
                View status = assertText(row, ui.t("meetings.statusPaused"));
                assertEquals(1, ((ViewGroup) row.getParent()).getChildCount());
                View metadata = find(row, view -> view instanceof TextView text && text.getText().toString().endsWith(" · 00:02"));
                assertNotNull(metadata);
                ImageView icon = (ImageView) find(row, view -> view instanceof ImageView);
                assertNotNull(icon);
                assertFalse(icon.isImportantForAccessibility());
                assertEquals(((TextView) assertText(row, take.title)).getCurrentTextColor(), icon.getImageTintList().getDefaultColor());
                int[] headingAt = new int[2], iconAt = new int[2], titleAt = new int[2], metadataAt = new int[2], statusAt = new int[2];
                assertText(drawer, ui.t("meetings.archive")).getLocationInWindow(headingAt);
                icon.getLocationInWindow(iconAt);
                assertText(row, take.title).getLocationInWindow(titleAt);
                metadata.getLocationInWindow(metadataAt);
                status.getLocationInWindow(statusAt);
                assertEquals(headingAt[0], iconAt[0]);
                assertTrue(iconAt[0] + icon.getWidth() < titleAt[0]);
                assertEquals(titleAt[0], metadataAt[0]);
                assertEquals(titleAt[0], statusAt[0]);
                ProjectPluginScreenshots.capture(root, "meetings-ui", "android-archive-360");
                row.performClick(); idle(250);
                NativeTabs tabs = (NativeTabs) find(root, v -> v instanceof NativeTabs);
                assertNotNull(tabs);
                assertTrue(tabs.button("transcript").createAccessibilityNodeInfo().isSelected());
                tabs.button("notes").performClick(); idle(0);
                assertTrue(tabs.button("notes").createAccessibilityNodeInfo().isSelected());
                assertFalse(tabs.button("transcript").isSelected());
                layoutMeeting(root, 220);
                assertTrue(tabs.tabs.getWidth() > tabs.scroll.getWidth());
                tabs.button("notes").dispatchKeyEvent(new KeyEvent(KeyEvent.ACTION_DOWN, KeyEvent.KEYCODE_DPAD_RIGHT));
                idle(0); layoutMeeting(root, 220);
                assertTrue(tabs.button("tasks").isSelected());
                assertFalse(tabs.button("notes").isSelected());
                assertTrue(tabs.scroll.getScrollX() > 0);
                assertTrue(tabs.button("tasks").getRight() <= tabs.scroll.getScrollX() + tabs.scroll.getWidth());
                idle(250);
                ProjectPluginScreenshots.capture(tabs, "meetings-ui", "android-tabs-narrow-220");
                layoutMeeting(root, 360); idle(250);
                ProjectPluginScreenshots.capture(root, "meetings-ui", "android-tabs-360");
            } finally { window.dismiss(); }
        } finally { ReflectionHelpers.setField(capture, "active", null); }
    }

    @Test @Config(qualifiers = "w360dp-h800dp-mdpi") @GraphicsMode(GraphicsMode.Mode.NATIVE)
    public void titleEditorValidatesUtf8AndPreservesInputAfterFailure() throws Exception {
        NativeMeetingCapture capture = NativeMeetingCapture.get(RuntimeEnvironment.getApplication());
        var auth = new NativeMeetingNetwork.Login(project.server(), project.origin(), project.account(), null, "mock-token", "en");
        AtomicInteger edits = new AtomicInteger();
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            var ui = new NativeUi(controller.get(), false, "en");
            var detail = new JSONObject().put("id", "meeting").put("status", "complete").put("title", "Release review").put("can_manage", true);
            var window = new NativeMeetingWindow(ui, project, capture, "Project", () -> auth, Runnable::run,
                    (title, failed) -> fail("Unexpected recording"), id -> {}, "meeting", (login, scope) -> new NativeMeetingApi() {
                        @Override public void close() {}
                        @Override public void verify() {}
                        @Override public JSONObject request(String id, String action, JSONObject body) throws Exception {
                            assertEquals("meeting", id);
                            if (action.equals("edit")) {
                                assertEquals("Updated 标题", body.getString("title"));
                                if (edits.incrementAndGet() == 1) throw new NativeMeetingNetwork.Failure(409, "Retry this edit");
                                detail.put("title", body.getString("title"));
                            } else assertEquals("read", action);
                            return detail;
                        }
                    });
            window.show();
            try {
                idle(0);
                View root = window.getWindow().getDecorView();
                View edit = find(root, v -> ui.t("meetings.editTitle").equals(v.getContentDescription()));
                assertNotNull(edit); edit.performClick();
                NativeDialog dialog = (NativeDialog) org.robolectric.shadows.ShadowDialog.getLatestDialog();
                View editor = dialog.getWindow().getDecorView();
                var input = (android.widget.EditText) find(editor, v -> v instanceof android.widget.EditText);
                assertEquals("Release review", input.getText().toString());
                View save = assertText(dialog.actions, ui.t("Save"));
                input.setText("  "); assertFalse(save.isEnabled());
                input.setText("界".repeat(171)); assertFalse(save.isEnabled());
                assertTrue(dialog.error.isShown());
                assertText(editor, ui.t("meetings.labelTooLong", "count", 512));
                input.setText("  Updated 标题  "); assertTrue(save.isEnabled());
                layoutMeeting(editor, 360);
                ProjectPluginScreenshots.capture(editor, "meetings-ui", "android-edit-title-360");
                save.performClick(); idle(0);
                assertTrue(dialog.isShowing()); assertTrue(save.isEnabled());
                assertEquals("  Updated 标题  ", input.getText().toString());
                assertText(editor, "Retry this edit");
                save.performClick(); idle(0);
                assertFalse(dialog.isShowing()); assertText(root, "Updated 标题"); assertEquals(2, edits.get());

                find(root, v -> ui.t("meetings.editTitle").equals(v.getContentDescription())).performClick();
                NativeDialog revoked = (NativeDialog) org.robolectric.shadows.ShadowDialog.getLatestDialog();
                detail.put("can_manage", false); idle(4_100);
                assertFalse(revoked.isShowing()); assertEquals(2, edits.get());
            } finally { window.dismiss(); }
        }
    }

    @Test public void anotherMeetingStillPlaysAvailableChunksWhileThisDeviceRecords() throws Exception {
        NativeMeetingCapture capture = NativeMeetingCapture.get(RuntimeEnvironment.getApplication());
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), true, "en");
            NativeMeetingWindow window = meetingWindow(ui, capture, "viewer-meeting", "viewer-meeting");
            try {
                var take = new NativeMeetingCapture.Take(project, "Review", "Project", "en");
                take.mode = NativeMeetingCapture.Mode.RECORDING;
                ReflectionHelpers.setField(capture, "active", take);
                capture.changed(take);
                View root = window.getWindow().getDecorView();
                assertNull(find(root, view -> view instanceof NativeMeetingWaveform));
                assertPlayback(root, true);
            } finally {
                window.dismiss();
                ReflectionHelpers.setField(capture, "active", null);
            }
        }
    }

    @Test public void jumpingWithinTheLoadingAudioChunkWaitsForPrepare() throws Exception {
        NativeMeetingCapture capture = NativeMeetingCapture.get(RuntimeEnvironment.getApplication());
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), true, "en");
            NativeMeetingWindow window = meetingWindow(ui, capture, "viewer-meeting", "viewer-meeting");
            try {
                var preparing = new android.media.MediaPlayer() {
                    @Override public void seekTo(int at) { fail("The preparing player cannot seek"); }
                    @Override public void start() { fail("The preparing player cannot start"); }
                };
                ReflectionHelpers.setField(window, "player", preparing);
                ReflectionHelpers.setField(window, "audioLoading", true);
                ReflectionHelpers.setField(window, "playSeq", 1L);
                var stamp = assertText(window.getWindow().getDecorView(), "00:05");
                assertTrue(stamp.performClick());
                assertEquals(5000L, (long) ReflectionHelpers.getField(window, "pendingPlayPosition"));
            } finally { window.dismiss(); }
        }
    }

    @Test @Config(qualifiers = "w360dp-h800dp-mdpi") @GraphicsMode(GraphicsMode.Mode.NATIVE)
    public void notesAndTasksShareOneExplicitModelSelectionAndOneResult() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            var ui = new NativeUi(controller.get(), false, "en");
            var api = new NotesApi("codex", "claude");
            var window = notesWindow(ui, api);
            try {
                View root = window.getWindow().getDecorView();
                assertText(root, ui.t("meetings.tasks")).performClick();
                assertText(root, ui.t("meetings.noTasks"));
                String generate = ui.t("meetings.generateNotes");
                assertText(root, generate).performClick();
                NativeDialog dialog = latestNotesDialog();
                var confirm = assertText(dialog.actions, generate);
                assertFalse(confirm.isEnabled());
                idle(0);
                assertText(dialog.body, ui.t("meetings.notesConfirm"));
                var codex = modelOption(dialog, "Codex model");
                assertFalse(codex.isSelected()); assertFalse(confirm.isEnabled());
                assertNull(find(dialog.body, v -> v instanceof NativeReasoningSlider));
                assertNull(find(dialog.body, v -> ui.t("CLI default").equals(v.getContentDescription())));
                modelOption(dialog, "Claude").performClick();
                var claude = modelOption(dialog, "Claude model");
                assertFalse(claude.isSelected()); assertFalse(confirm.isEnabled());
                assertTrue(claude.performClick());
                assertText(dialog.body, ui.t("meetings.notesSendTo", "agent", "Claude Code"));
                assertNotNull(find(dialog.body, v -> v instanceof TextView text
                        && text.getText().toString().contains("original transcript is used if it fits")
                        && text.getText().toString().contains("manually assigned speaker names")));
                NativeReasoningSlider slider = (NativeReasoningSlider) find(dialog.body, v -> v instanceof NativeReasoningSlider);
                assertNotNull(slider);
                assertTrue(slider.onKeyDown(KeyEvent.KEYCODE_DPAD_RIGHT, new KeyEvent(KeyEvent.ACTION_DOWN, KeyEvent.KEYCODE_DPAD_RIGHT)));
                assertTrue(confirm.isEnabled()); assertEquals(0, api.posts);
                View picker = dialog.getWindow().getDecorView();
                layoutMeeting(picker, 360);
                ProjectPluginScreenshots.capture(picker, "meetings-ui", "android-model-picker-360");
                confirm.performClick(); idle(0);
                assertEquals(1, api.posts);
                assertEquals("claude", api.backend);
                assertEquals("claude-model", api.model);
                assertEquals("low", api.effort);
                String credit = ui.t("meetings.notesGeneratedBy", "agent", "Claude Code · claude-model · " + ui.t("Low"));
                String inputLabel = "Input: Original transcript (the dialogue draft exceeded the processing limit)";
                assertText(root, inputLabel);
                assertText(root, "Review milestones");
                assertText(root, "Confirm the release dates.");
                assertTrue(assertText(root, ui.t("meetings.reviewDraft")).isEnabled());
                assertText(root, credit);
                assertText(root, ui.t("meetings.openNotesChat"));
                assertNull(find(root, v -> v instanceof TextView text && "The team agreed on milestones.".contentEquals(text.getText())));
                layoutMeeting(root, 360);
                ProjectPluginScreenshots.capture(root, "meetings-ui", "android-suggested-tasks-360");
                assertText(root, ui.t("meetings.notes")).performClick(); idle(0);
                assertText(root, "The team agreed on milestones.");
                assertNull(find(root, v -> v instanceof TextView text && "Review milestones".contentEquals(text.getText())));
                assertText(root, inputLabel);
                assertText(root, credit);
                assertText(root, ui.t("meetings.openNotesChat"));
                layoutMeeting(root, 360); idle(250);
                ProjectPluginScreenshots.capture(root, "meetings-ui", "android-notes-360");
                assertEquals(1, api.posts);
            } finally { window.dismiss(); }
        }
    }

    @Test @Config(sdk = {26, 35})
    public void verifiedDSHMeetingNotesUseAnExplicitNativeDefault() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            var ui = new NativeUi(controller.get(), false, "en");
            var api = new NotesApi("codex", "deepseek-harness");
            var window = notesWindow(ui, api);
            try {
                View root = window.getWindow().getDecorView();
                assertText(root, ui.t("meetings.notes")).performClick();
                String generate = ui.t("meetings.generateNotes");
                assertText(root, generate).performClick(); idle(0);
                NativeDialog dialog = latestNotesDialog();
                View confirm = assertText(dialog.actions, generate);
                assertFalse(confirm.isEnabled());
                modelOption(dialog, "Codex").performClick();
                modelOption(dialog, "Codex model");
                modelOption(dialog, "DeepSeek Harness").performClick();
                View defaultOption = modelOption(dialog, ui.t("Default"));
                assertFalse(defaultOption.isSelected());
                assertNull(find(dialog.body, view -> view instanceof NativeReasoningSlider));
                assertTrue(defaultOption.performClick());
                assertText(dialog.body, ui.t("meetings.notesSendTo", "agent", "DeepSeek Harness"));
                assertTrue(confirm.isEnabled());
                assertEquals(0, api.posts);
                confirm.performClick(); idle(0);
                assertEquals(1, api.posts);
                assertEquals("deepseek-harness", api.backend);
                assertEquals("", api.model);
                assertEquals("", api.effort);
                assertText(root, ui.t("meetings.notesGeneratedBy", "agent", "DeepSeek Harness"));
            } finally { window.dismiss(); }
        }
    }

    @Test @Config(sdk = {26, 35})
    public void dynamicMeetingNotesChooseAuthorizedRouteWithoutDefaultAndKeepRetryConfiguration() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            var ui = new NativeUi(controller.get(), false, "en");
            var api = new NotesApi("deepseek-harness");
            api.dynamicConfig = true; api.dshNotes = api.dshSections = false; api.reject = true;
            var window = notesWindow(ui, api);
            try {
                View root = window.getWindow().getDecorView();
                assertText(root, ui.t("meetings.notes")).performClick();
                String generate = ui.t("meetings.generateNotes");
                assertText(root, generate).performClick(); idle(0);
                NativeDialog dialog = latestNotesDialog();
                View confirm = assertText(dialog.actions, generate);
                assertFalse(confirm.isEnabled());
                modelOption(dialog, "Alternate route").performClick(); idle(0);
                assertTrue(confirm.isEnabled());
                assertNull(find(dialog.body, view -> "Permissions".equals(view.getContentDescription())));
                confirm.performClick(); idle(0);
                assertEquals(1, api.posts);
                assertEquals("[\"authorized-provider\",\"alternate-model\"]", api.configuration.getString("model"));
                assertEquals("", api.model); assertEquals("", api.effort);
                assertText(root, generate).performClick(); idle(0);
                dialog = latestNotesDialog(); confirm = assertText(dialog.actions, generate);
                assertTrue("custom route restored after rejected request", confirm.isEnabled());
                api.dependenciesMismatch = true;
                dialog.onWindowFocusChanged(true); idle(0);
                assertFalse("mismatching dependency echo blocks submission", confirm.isEnabled());
                api.dependenciesMismatch = false; api.dshScope = "changed-meeting-cwd";
                assertText(dialog.body, ui.t("Retry")).performClick(); idle(0);
                assertFalse("source change does not silently adopt draft", confirm.isEnabled());
                modelOption(dialog, "Alternate route").performClick(); idle(0);
                assertTrue("explicit reselection adopts the new source", confirm.isEnabled());
                assertEquals(1, api.posts);
            } finally { window.dismiss(); }
        }
    }

    @Test @Config(sdk = {26, 35})
    public void dynamicMeetingDialogueUsesTheSameCandidateSelection() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            var ui = new NativeUi(controller.get(), false, "en");
            var api = new DialogueApi();
            api.notesAgents = new NotesApi("deepseek-harness"); api.notesAgents.dynamicConfig = true;
            api.notesAgents.dshDialogue = false;
            var auth = new NativeMeetingNetwork.Login(project.server(), project.origin(), project.account(), null, "mock-token", "en");
            var window = new NativeMeetingWindow(ui, project, NativeMeetingCapture.get(controller.get()), "Project", () -> auth,
                    Runnable::run, (title, failed) -> fail("Unexpected capture start"), id -> fail("Unexpected chat"), "meeting", (login, scope) -> api);
            window.show();
            try {
                idle(0); View root = window.getWindow().getDecorView();
                assertText(root, ui.t("meetings.dialogue")).performClick(); idle(0);
                String generate = ui.t("meetings.dialogueGenerate");
                assertText(root, generate).performClick(); idle(0);
                NativeDialog dialog = latestNotesDialog();
                View confirm = assertText(dialog.actions, generate);
                assertFalse(confirm.isEnabled());
                modelOption(dialog, "Alternate route").performClick(); idle(0);
                assertTrue(confirm.isEnabled()); confirm.performClick(); idle(0);
                assertEquals(1, api.generations);
                assertEquals("[\"authorized-provider\",\"alternate-model\"]", api.generation.getJSONObject("config_options").getString("model"));
                assertEquals("", api.generation.getString("model"));
            } finally { window.dismiss(); }
        }
    }

    @Test @Config(sdk = {26, 35})
    public void unverifiedDSHMeetingRowsStayHiddenWithoutChangingLegacySelection() throws Exception {
        for (int scenario = 0; scenario < 6; scenario++) {
            try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
                var ui = new NativeUi(controller.get(), false, "en");
                var api = new NotesApi("codex", "deepseek-harness");
                switch (scenario) {
                    case 0 -> api.dshPreflight = false;
                    case 1 -> api.dshNotes = false;
                    case 2 -> api.dshSections = false;
                    case 3 -> api.dshConfiguration = "dynamic";
                    case 4 -> api.dshStaticModel = true;
                    case 5 -> { api.dshNotes = false; api.dshSections = false; api.dshDialogue = true; }
                    default -> throw new AssertionError(scenario);
                }
                var window = notesWindow(ui, api);
                try {
                    View root = window.getWindow().getDecorView();
                    assertText(root, ui.t("meetings.notes")).performClick();
                    String generate = ui.t("meetings.generateNotes");
                    assertText(root, generate).performClick(); idle(0);
                    NativeDialog dialog = latestNotesDialog();
                    View confirm = assertText(dialog.actions, generate);
                    assertFalse(confirm.isEnabled());
                    assertNull("Unexpected DSH row in scenario " + scenario,
                            find(dialog.body, view -> "agent-tab:deepseek-harness".equals(view.getTag())));
                    assertTrue(modelOption(dialog, "Codex model").performClick());
                    assertTrue(confirm.isEnabled());
                    assertEquals(0, api.posts);
                } finally { window.dismiss(); }
            }
        }
    }

    @Test @Config(sdk = {26, 35})
    public void dialogueOnlyDSHPreflightUsesTheExistingDialogueDefaultRequest() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            var ui = new NativeUi(controller.get(), false, "en");
            var api = new DialogueApi();
            api.notesAgents = new NotesApi("deepseek-harness");
            api.notesAgents.dshNotes = api.notesAgents.dshSections = false;
            var auth = new NativeMeetingNetwork.Login(project.server(), project.origin(), project.account(), null, "mock-token", "en");
            var window = new NativeMeetingWindow(ui, project, NativeMeetingCapture.get(controller.get()), "Project", () -> auth,
                    Runnable::run, (title, failed) -> fail("Unexpected capture start"), id -> fail("Unexpected chat"), "meeting",
                    (login, scope) -> api);
            window.show();
            try {
                idle(0);
                View root = window.getWindow().getDecorView();
                assertText(root, ui.t("meetings.dialogue")).performClick(); idle(0);
                String generate = ui.t("meetings.dialogueGenerate");
                assertText(root, generate).performClick(); idle(0);
                NativeDialog dialog = latestNotesDialog();
                View confirm = assertText(dialog.actions, generate);
                assertFalse(confirm.isEnabled());
                modelOption(dialog, "DeepSeek Harness");
                assertTrue(modelOption(dialog, ui.t("Default")).performClick());
                assertNull(find(dialog.body, view -> view instanceof NativeReasoningSlider));
                assertText(dialog.body, ui.t("meetings.dialogueSendTo", "agent", "DeepSeek Harness"));
                assertTrue(confirm.isEnabled());
                confirm.performClick(); idle(0);
                assertEquals(1, api.generations);
                assertEquals(5, api.generation.length());
                assertEquals("deepseek-harness", api.generation.getString("backend"));
                assertEquals("", api.generation.getString("model"));
                assertEquals("", api.generation.getString("reasoning_effort"));
                assertEquals(2, api.generation.getInt("speaker_count"));
                assertFalse(api.generation.has("config_options"));
            } finally { window.dismiss(); }
        }
    }

    @Test public void unavailableAndRejectedMeetingAgentsNeverFallBack() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            var ui = new NativeUi(controller.get(), false, "en");
            var api = new NotesApi();
            var window = notesWindow(ui, api);
            try {
                View root = window.getWindow().getDecorView();
                assertText(root, ui.t("meetings.notes")).performClick();
                String generate = ui.t("meetings.generateNotes");
                api.discoveryFails = true;
                assertText(root, generate).performClick(); idle(0);
                NativeDialog dialog = latestNotesDialog();
                View confirm = assertText(dialog.actions, generate);
                View retry = assertText(dialog.body, ui.t("Retry"));
                assertText(dialog.body, ui.t("meetings.loadNotesAgentsFailed"));
                assertFalse(confirm.isEnabled());

                api.discoveryFails = false;
                retry.performClick(); idle(0);
                assertText(dialog.body, ui.t("meetings.noNotesAgents"));
                assertFalse(confirm.isEnabled());

                api.agents = List.of("claude"); api.legacy = true;
                retry.performClick(); idle(0);
                assertText(dialog.body, ui.t("meetings.noNotesAgents"));
                assertFalse(confirm.isEnabled());
                assertEquals(0, api.posts);

                api.legacy = false; api.reject = true;
                retry.performClick(); idle(0);
                assertFalse(confirm.isEnabled());
                modelOption(dialog, "Claude model").performClick();
                confirm.performClick(); idle(0);
                idle(4_100); // 成功轮询不能清除提交错误。
                assertText(root, "The selected Agent is no longer available");
                assertText(root, ui.t("meetings.tasks")).performClick(); idle(0);
                assertText(root, "The selected Agent is no longer available");
                assertEquals(1, api.posts); assertEquals("claude", api.backend);
            } finally { window.dismiss(); }
        }
    }

    @Test @Config(qualifiers = "w360dp-h800dp-mdpi") @GraphicsMode(GraphicsMode.Mode.NATIVE)
    public void retryNotesUsesTheFailedRunIdAndPrefersTheNewResultOverStaleDetail() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            var ui = new NativeUi(controller.get(), false, "en");
            var api = new NotesApi("codex");
            api.retry = api.emptyCatalog = true;
            var window = notesWindow(ui, api);
            try {
                View root = window.getWindow().getDecorView();
                assertText(root, ui.t("meetings.notes")).performClick(); idle(0);
                assertText(root, ui.t("meetings.notesFailed"));
                String retry = ui.t("meetings.retryNotes");
                assertText(root, retry).performClick(); idle(0);
                NativeDialog dialog = latestNotesDialog();
                View confirm = assertText(dialog.actions, retry);
                assertFalse(confirm.isEnabled());
                modelOption(dialog, ui.t("CLI default")).performClick();
                assertTrue(confirm.isEnabled());
                View picker = dialog.getWindow().getDecorView();
                layoutMeeting(picker, 360);
                ProjectPluginScreenshots.capture(picker, "meetings-ui", "android-retry-picker-360");
                confirm.performClick(); idle(0);
                assertEquals(1, api.posts); assertEquals("codex", api.backend);
                assertEquals("", api.model); assertEquals("", api.effort);
                idle(4_100); // 旧详情不能覆盖 POST 已确认的新尝试。
                assertText(root, "The team agreed on milestones.");
                assertText(root, ui.t("meetings.notesGeneratedBy", "agent", "Codex"));
                assertNull(find(root, view -> view instanceof TextView text && retry.contentEquals(text.getText())));
            } finally { window.dismiss(); }
        }
    }

    @Test public void notesSelectionCannotSubmitAfterPermissionChangeOrBackground() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            var ui = new NativeUi(controller.get(), false, "en");
            var api = new NotesApi("codex");
            var window = notesWindow(ui, api);
            try {
                View root = window.getWindow().getDecorView();
                String generate = ui.t("meetings.generateNotes");
                assertText(root, ui.t("meetings.notes")).performClick();
                assertText(root, generate).performClick(); idle(0);
                NativeDialog dialog = latestNotesDialog();
                modelOption(dialog, "Codex model").performClick();
                View confirm = assertText(dialog.actions, generate);
                assertTrue(confirm.isEnabled());
                api.canManage = false;
                idle(4_100);
                assertFalse(dialog.isShowing());
                confirm.performClick(); idle(0);
                assertEquals(0, api.posts);
                assertNull(find(root, v -> v instanceof Button button && generate.contentEquals(button.getText())));

                api.canManage = true;
                idle(4_100);
                assertText(root, generate).performClick(); idle(0);
                dialog = latestNotesDialog();
                modelOption(dialog, "Codex model").performClick();
                confirm = assertText(dialog.actions, generate);
                assertTrue(confirm.isEnabled());
                window.background();
                confirm.performClick(); idle(0);
                assertFalse(dialog.isShowing());
                assertEquals(0, api.posts);
            } finally { window.dismiss(); }
        }
    }

    @Test @Config(qualifiers = "w360dp-h800dp-mdpi")
    public void dialogueRequiresExplicitGenerationAndKeepsTranscriptAndSpeakerNamesSeparate() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            var ui = new NativeUi(controller.get(), false, "en");
            var api = new DialogueApi();
            var auth = new NativeMeetingNetwork.Login(project.server(), project.origin(), project.account(), null, "mock-token", "en");
            var window = new NativeMeetingWindow(ui, project, NativeMeetingCapture.get(controller.get()), "Project", () -> auth,
                    Runnable::run, (title, failed) -> fail("Unexpected capture start"), id -> fail("Unexpected chat"), "meeting",
                    (login, scope) -> api);
            window.show();
            try {
                idle(0);
                View root = window.getWindow().getDecorView();
                NativeTabs tabs = (NativeTabs) find(root, v -> v instanceof NativeTabs);
                assertEquals(List.of("transcript", "dialogue", "notes", "tasks"), java.util.stream.IntStream.range(0, tabs.tabs.getChildCount())
                        .mapToObj(i -> tabs.tabs.getChildAt(i).getTag()).toList());
                assertText(root, "Original transcript");
                assertEquals(0, api.reads.size());
                api.duration = 90 * 60_000L;
                idle(4_001);
                assertText(root, ui.t("meetings.dialogue")).performClick(); idle(0);
                String generate = ui.t("meetings.dialogueGenerate");
                String limit = ui.t("meetings.dialogueDurationLimit", "minutes", 60);
                assertText(root, limit);
                assertNull(find(root, v -> v instanceof TextView t && generate.contentEquals(t.getText())));
                api.maxDuration = 180 * 60_000L;
                idle(4_001);
                assertNull(find(root, v -> v instanceof TextView t && limit.contentEquals(t.getText())));
                assertTrue(assertText(root, generate).isEnabled());
                api.duration = 6_000;
                idle(4_001);
                assertText(root, generate).performClick(); idle(0);
                NativeDialog picker = latestNotesDialog();
                View confirm = assertText(picker.actions, generate);
                assertFalse(confirm.isEnabled());
                NativeSelect count = (NativeSelect) find(picker.body, v -> v instanceof NativeSelect);
                assertEquals("2", count.value());
                selectDialogueCount(picker, count, "4");
                View toggle = assertText(picker.body, ui.t("meetings.dialogueSpeakerNames"));
                toggle.performClick();
                assertText(picker.body, ui.t("meetings.dialogueSpeakerNameHint"));
                var name = dialogueNameField(picker, "Speaker 1");
                var second = dialogueNameField(picker, "Speaker 2");
                var third = dialogueNameField(picker, "Speaker 3");
                var fourth = dialogueNameField(picker, "Speaker 4");
                String longName = ui.t("meetings.dialogueSpeakerNameTooLong", "count", 80);
                String controlError = ui.t("meetings.dialogueSpeakerNameControl");
                fourth.setText("𠮷".repeat(81));
                modelOption(picker, "Codex model").performClick();
                assertFalse(confirm.isEnabled());
                assertText((View) fourth.getParent(), longName);
                assertNull(find((View) name.getParent(), v -> v instanceof TextView t && longName.contentEquals(t.getText())));
                toggle.performClick();
                assertText(picker.error, "Speaker 4 — " + longName);
                toggle.performClick();
                selectDialogueCount(picker, count, "3");
                assertTrue(confirm.isEnabled());
                selectDialogueCount(picker, count, "4");
                assertEquals("𠮷".repeat(81), dialogueNameField(picker, "Speaker 4").getText().toString());
                assertFalse(confirm.isEnabled());
                fourth.setText("\u0085" + "𠮷".repeat(80) + " ");
                assertTrue(confirm.isEnabled());
                selectDialogueCount(picker, count, "3");
                var clipboard = controller.get().getSystemService(android.content.ClipboardManager.class);
                clipboard.setPrimaryClip(android.content.ClipData.newPlainText("Speaker name", "Al\tice"));
                assertTrue(second.onTextContextMenuItem(android.R.id.pasteAsPlainText));
                assertEquals("Al\tice", second.getText().toString());
                assertFalse(confirm.isEnabled());
                assertText((View) second.getParent(), controlError);
                confirm.performClick();
                second.setText("\u0085 ");
                third.setText("\t Carol 　");
                int[] whitespace = {0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x20, 0x85, 0xa0, 0x1680,
                        0x2000, 0x2001, 0x2002, 0x2003, 0x2004, 0x2005, 0x2006, 0x2007, 0x2008, 0x2009, 0x200a,
                        0x2028, 0x2029, 0x202f, 0x205f, 0x3000};
                String spaces = new String(whitespace, 0, whitespace.length);
                name.setText(spaces + "Alice" + spaces);
                assertText(picker.body, ui.t("meetings.dialogueSendTo", "agent", "Codex"));
                assertNull(api.generation);
                confirm.performClick(); confirm.performClick(); idle(0);
                assertText(root, ui.t("meetings.dialoguePending"));
                assertEquals(1, api.generations);
                assertEquals(3, api.generation.getInt("speaker_count"));
                assertEquals("codex", api.generation.getString("backend"));
                assertEquals("codex-model", api.generation.getString("model"));
                assertTrue(api.generation.has("reasoning_effort"));
                assertEquals(List.of("Alice", "", "Carol"), NativeMeetingNetwork.dialogueNames(api.generation));

                api.status = "running";
                idle(4_001);
                assertText(root, ui.t("meetings.dialogueRunning"));
                api.status = "complete"; api.review = "running";
                idle(4_001);
                assertText(root, "Alice");
                assertText(root, ui.t("meetings.unknownSpeaker"));
                assertText(root, ui.t("meetings.dialogueReviewRunning"));
                assertNull(find(root, v -> v instanceof TextView t && "Original transcript".contentEquals(t.getText())));
                assertText(root, ui.t("meetings.dialogueLoadMore")).performClick(); idle(0);
                assertText(root, ui.t("meetings.dialogueOverlap"));
                assertTrue(api.reads.contains(2L));
                assertText(root, "00:04").performClick();
                assertEquals(4_000, ((SeekBar) find(root, v -> v instanceof SeekBar)).getProgress());
                assertEquals(List.of(2L), api.audio);
                idle(0);

                api.review = "failed";
                idle(4_001);
                assertText(root, ui.t("meetings.dialogueReviewFailed"));
                assertText(root, "Second page");
                assertNull(find(root, v -> v instanceof TextView t && ui.t("meetings.dialogueRetry").contentEquals(t.getText())));
                api.reviewUnavailable = true;
                idle(4_001);
                assertText(root, ui.t("meetings.connectionLost"));
                assertText(root, "Second page");
                api.reviewUnavailable = false;
                api.review = "complete"; api.revision++;
                idle(4_001);
                assertText(root, ui.t("meetings.dialogueReviewUpdated", "count", 2));
                assertText(root, "Speaker 2");
                assertText(root, "Alice"); // Revised speaker from page two, not the stale overlap label.
                assertNull(find(root, v -> v instanceof TextView t && ui.t("meetings.dialogueOverlap").contentEquals(t.getText())));
                assertText(root, ui.t("meetings.dialogueEditSpeakerNames")).performClick();
                var editor = latestNotesDialog();
                var edit = dialogueNameField(editor, "Speaker 1");
                assertEquals("Alice", edit.getText().toString());
                View saveNames = assertText(editor.actions, ui.t("Save"));
                edit.setText("Ali\tcia");
                assertFalse(saveNames.isEnabled());
                assertText((View) edit.getParent(), controlError);
                saveNames.performClick(); idle(0);
                assertEquals(0, api.nameEdits);
                edit.setText("　Alicia\u0085");
                assertTrue(saveNames.isEnabled());
                saveNames.performClick(); idle(0);
                assertEquals(1, api.nameEdits);
                assertEquals("Alicia", api.names.getString(0));
                assertText(root, "Alicia");
                assertText(root, "Second page");
                api.names = new JSONArray().put("New name from another client").put("").put("");
                idle(4_001);
                assertText(root, "New name from another client"); // Names refresh without a revision bump.
                assertText(root, ui.t("meetings.transcript")).performClick();
                assertText(root, "Original transcript");
                assertText(root, "Historic name");
                assertNull(find(root, v -> v instanceof TextView t && "Second page".contentEquals(t.getText())));
                assertEquals(1, api.generations);
            } finally { window.dismiss(); }
        }
    }

    @Test
    public void completedDialogueShowsSpeakerShortfallAndEditsOnlyDetectedSpeakers() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            var ui = new NativeUi(controller.get(), false, "en");
            var api = new DialogueApi();
            api.status = "complete";
            api.review = "complete";
            api.names = new JSONArray().put("Alice").put("Casey").put("");
            var auth = new NativeMeetingNetwork.Login(project.server(), project.origin(), project.account(), null, "mock-token", "en");
            var window = new NativeMeetingWindow(ui, project, NativeMeetingCapture.get(controller.get()), "Project", () -> auth,
                    Runnable::run, (title, failed) -> fail("Unexpected capture start"), id -> fail("Unexpected chat"), "meeting",
                    (login, scope) -> api);
            window.show();
            try {
                idle(0);
                View root = window.getWindow().getDecorView();
                assertText(root, ui.t("meetings.dialogue")).performClick(); idle(0);
                assertText(root, "Alice");
                assertNull(find(root, v -> v instanceof TextView text && text.getText().toString().contains("detected speaker count")));

                api.detectedSpeakerCount = 2;
                api.names = new JSONArray().put("Alice").put("Casey");
                api.revision++;
                idle(4_001);
                String notice = "The dialogue draft uses the detected speaker count (2), which is lower than requested (3).";
                assertText(root, notice);
                assertText(root, ui.t("meetings.dialogueReviewUpdated", "count", 2));
                assertText(root, ui.t("meetings.dialogueLoadMore")).performClick(); idle(0);
                assertText(root, "Second page");
                assertText(root, notice);

                assertText(root, ui.t("meetings.dialogueEditSpeakerNames")).performClick();
                var editor = latestNotesDialog();
                assertText(editor.body, ui.t("meetings.dialogueSpeaker", "speaker", 2));
                assertNull(find(editor.body, v -> v instanceof TextView text && "Speaker 3".contentEquals(text.getText())));
                var name = (android.widget.EditText) find(editor.body, v -> v instanceof android.widget.EditText);
                name.setText("Alicia");
                assertText(editor.actions, ui.t("Save")).performClick(); idle(0);
                assertEquals(1, api.nameEdits);
                assertEquals(2, api.names.length());
                assertEquals("Alicia", api.names.getString(0));
                assertEquals("Casey", api.names.getString(1));
                assertText(root, "Alicia");
                assertText(root, notice);
            } finally { window.dismiss(); }
        }
    }

    private static final class DialogueApi implements NativeMeetingApi {
        String status = "idle", review = "idle";
        int revision = 1, generations, nameEdits, detectedSpeakerCount;
        long duration = 6_000, maxDuration = 60 * 60_000L;
        boolean reviewUnavailable;
        NotesApi notesAgents = new NotesApi("codex");
        JSONObject generation;
        JSONArray names = new JSONArray();
        final List<Long> reads = new ArrayList<>(), audio = new ArrayList<>();
        @Override public void verify() {}
        @Override public void close() {}
        @Override public void audio(String id, long seq, java.io.File path) throws Exception {
            audio.add(seq);
            throw new java.io.IOException("No fixture audio needed to assert seeking");
        }
        @Override public JSONObject request(String id, String action, JSONObject body) throws Exception {
            assertEquals("meeting", id);
            return switch (action) {
                case "read" -> new JSONObject().put("status", "complete").put("can_manage", true).put("duration_ms", duration)
                        .put("chunks", new JSONArray().put(new JSONObject().put("seq", 1).put("offset_ms", 0).put("duration_ms", 3_000))
                                .put(new JSONObject().put("seq", 2).put("offset_ms", 3_000).put("duration_ms", 3_000)))
                        .put("speakers", new JSONObject().put("historic", "Historic name"))
                        .put("segments", new JSONArray().put(new JSONObject().put("id", "original").put("speaker", "historic")
                                .put("text", "Original transcript").put("start_ms", 0).put("end_ms", 1_000)));
                case "notes-agents" -> notesAgents.request(id, action, body);
                case "generate-dialogue" -> {
                    generation = body; generations++; names = body.getJSONArray("speaker_names"); status = "pending";
                    yield new JSONObject().put("status", status);
                }
                case "dialogue" -> {
                    long after = body == null ? 0 : body.getLong("after");
                    reads.add(after);
                    var page = new JSONObject().put("status", status).put("can_generate", duration <= maxDuration && (status.equals("idle") || status.equals("failed")))
                            .put("max_duration_ms", maxDuration).put("max_speakers", 4).put("speaker_count", names.length()).put("speaker_names", names)
                            .put("can_edit_speaker_names", status.equals("complete")).put("revision", revision);
                    if (detectedSpeakerCount > 0) {
                        page.put("requested_speaker_count", 3).put("detected_speaker_count", detectedSpeakerCount)
                                .put("speaker_count", status.equals("complete") ? detectedSpeakerCount : 3);
                    }
                    var segments = new JSONArray();
                    if (status.equals("complete")) {
                        if (after == 0) {
                            segments.put(line(1, 1_000, "First page", revision > 1 ? 2 : 1, 1));
                            segments.put(line(2, 2_000, "Unknown voice", 0, 0));
                            page.put("next", 2);
                        } else {
                            assertEquals(2L, after);
                            segments.put(line(3, 4_000, "Second page", revision > 1 ? 1 : -1, -1));
                        }
                    }
                    yield page.put("segments", segments);
                }
                case "dialogue-review" -> {
                    if (reviewUnavailable) throw new java.io.IOException("Synthetic review connection failure");
                    yield new JSONObject().put("status", review).put("updated_count", 2);
                }
                case "edit-dialogue-speakers" -> {
                    assertEquals(1, body.length());
                    nameEdits++; names = body.getJSONArray("speaker_names");
                    yield new JSONObject().put("speaker_names", names);
                }
                default -> throw new AssertionError("Unexpected request: " + action);
            };
        }
        private static JSONObject line(int id, int start, String text, int speaker, int original) throws Exception {
            return new JSONObject().put("id", id).put("start_ms", start).put("end_ms", start + 1_000)
                    .put("text", text).put("speaker", speaker).put("original_speaker", original);
        }
    }

    private static void selectDialogueCount(NativeDialog dialog, NativeSelect count, String value) {
        count.performClick(); idle(0);
        // 人数选择菜单属于生成弹窗，不应读取外层会议页面或最初父级的菜单槽位。
        NativePopover menu = dialog.ui.activePopover;
        assertNotNull(menu);
        assertTrue(menu.isShowing());
        View option = find(menu.content, v -> value.equals(v.getContentDescription()));
        assertNotNull(option);
        assertTrue(option.performClick()); idle(0);
        assertNull(dialog.ui.activePopover);
        assertEquals(value, count.value());
    }

    private static android.widget.EditText dialogueNameField(NativeDialog dialog, String label) {
        int inputId = assertText(dialog.body, label).getLabelFor();
        return dialog.body.findViewById(inputId);
    }

    private static NativeDialog latestNotesDialog() {
        return (NativeDialog) org.robolectric.shadows.ShadowDialog.getLatestDialog();
    }
    private static View modelOption(NativeDialog dialog, String label) {
        View option = find(dialog.body, view -> view.isClickable() && label.contentEquals(
                view.getContentDescription() == null ? "" : view.getContentDescription()));
        assertNotNull(label, option);
        return option;
    }

    @Test public void refreshDoesNotClearAnActionError() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            var ui = new NativeUi(controller.get(), false, "en");
            var window = notesWindow(ui, new NotesApi());
            try {
                String permission = ui.t("meetings.notificationsRequired");
                ReflectionHelpers.callInstanceMethod(window, "showError", ReflectionHelpers.ClassParameter.from(Exception.class, new java.io.IOException(permission)));
                idle(4_100);
                assertText(window.getWindow().getDecorView(), permission);
                assertEquals("会議を録音する前に通知を許可してください。", NativeText.translate("meetings.notificationsRequired", "ja"));
            } finally { window.dismiss(); }
        }
    }

    private NativeMeetingWindow notesWindow(NativeUi ui, NotesApi api) {
        NativeMeetingCapture capture = NativeMeetingCapture.get(RuntimeEnvironment.getApplication());
        var auth = new NativeMeetingNetwork.Login(project.server(), project.origin(), project.account(), null, "mock-token", "en");
        NativeMeetingWindow window = new NativeMeetingWindow(ui, project, capture, "Project", () -> auth, Runnable::run,
                (title, failed) -> fail("Unexpected capture start"), key -> fail("Unexpected chat navigation"), "meeting", (login, scope) -> api.open());
        window.show(); idle(0);
        return window;
    }

    private static final class NotesApi {
        List<String> agents;
        int posts;
        String backend = "", model = "", effort = "";
        boolean reject, retry, discoveryFails, legacy, emptyCatalog;
        boolean dshPreflight = true, dshNotes = true, dshSections = true, dshDialogue = true, dshStaticModel;
        String dshConfiguration = "default", dshScope = "stable-meeting-cwd";
        boolean dynamicConfig, dependenciesMismatch;
        JSONObject configuration = new JSONObject();
        boolean canManage = true;
        NotesApi(String... agents) { this.agents = List.of(agents); }
        NativeMeetingApi open() {
            return new NativeMeetingApi() {
                @Override public void close() {}
                @Override public void verify() {}
                @Override public JSONObject request(String id, String action, JSONObject body) throws Exception {
                    return NotesApi.this.request(id, action, body);
                }
            };
        }
        JSONObject request(String id, String action, JSONObject body) throws Exception {
            assertEquals("meeting", id);
            return switch (action) {
                case "read" -> {
                    var detail = new JSONObject().put("status", "complete").put("can_manage", canManage)
                            .put("segments", new JSONArray().put(new JSONObject().put("text", "Mock transcript")));
                    if (retry || posts > 0 && !reject) detail.put("notes_chat_id", retry ? "old-notes-chat" : "notes-chat");
                    yield detail;
                }
                case "notes-agents" -> {
                    assertTrue(body == null || dynamicConfig || body.length() == 1 && "dialogue".equals(body.optString("workflow")));
                    if (discoveryFails) throw new java.io.IOException("Discovery failed");
                    JSONArray options = new JSONArray();
                    for (String agent : agents) {
                        JSONObject option = new JSONObject().put("backend", agent);
                        if (!legacy) {
                            JSONArray models = new JSONArray();
                            if (!emptyCatalog && (!agent.equals("deepseek-harness") || dshStaticModel)) models.put(new JSONObject().put("model", agent + "-model")
                                    .put("displayName", agent.equals("codex") ? "Codex model" : "Claude model")
                                    .put("supportedReasoningEfforts", new JSONArray().put(new JSONObject().put("reasoningEffort", "low"))
                                            .put(new JSONObject().put("reasoningEffort", "high"))));
                            option.put("enabled", true).put("installed", true).put("catalog", new JSONObject().put("models", models));
                            if (agent.equals("deepseek-harness") && dshPreflight)
                                option.put("workflows", new JSONObject().put("notes", dshNotes).put("sections", dshSections)
                                        .put("dialogue", dshDialogue).put("configuration", dshConfiguration));
                            if (agent.equals("deepseek-harness") && dynamicConfig) {
                                JSONObject values = body == null ? new JSONObject() : body.optJSONObject("config_options");
                                if (values == null) values = new JSONObject();
                                JSONObject modelOption = new JSONObject().put("id", "model").put("name", "Model").put("category", "model")
                                        .put("type", "select").put("current_value", JSONObject.NULL).put("options", new JSONArray()
                                                .put(new JSONObject().put("value", "[\"authorized-provider\",\"alternate-model\"]").put("name", "Alternate route")));
                                option.put("dynamic_workflows", new JSONObject().put("notes", true).put("sections", true).put("dialogue", true).put("configuration", "dynamic"));
                                option.put("config_catalog", new JSONObject().put("source", "candidate").put("scope", dshScope)
                                        .put("workflow", body != null && "dialogue".equals(body.optString("workflow")) ? "dialogue" : "notes")
                                        .put("dependencies", dependenciesMismatch ? new JSONObject() : values)
                                        .put("ready", values.has("model")).put("config_options", new JSONArray().put(modelOption)));
                            }
                        }
                        options.put(option);
                    }
                    yield new JSONObject().put("agents", options);
                }
                case "notes" -> {
                    posts++;
                    assertEquals((retry ? 4 : 3) + (body.has("config_options") ? 1 : 0), body.length());
                    if (body.has("config_options")) { assertTrue(dynamicConfig); configuration = body.getJSONObject("config_options"); }
                    if (retry) assertEquals("old-notes-chat", body.getString("retry_chat_id"));
                    backend = body.getString("backend"); model = body.getString("model"); effort = body.getString("reasoning_effort");
                    if (reject) throw new NativeMeetingNetwork.Failure(409, "The selected Agent is no longer available");
                    yield new JSONObject().put("notes_chat_id", "notes-chat").put("backend", backend).put("model", model).put("reasoning_effort", effort);
                }
                case "review" -> retry && posts == 0 ? new JSONObject().put("notes_chat_id", "old-notes-chat").put("status", "failed")
                        : new JSONObject().put("notes_chat_id", "notes-chat").put("status", "completed").put("backend", backend)
                                .put("input_source", "transcript_fallback")
                                .put("model", model).put("reasoning_effort", effort).put("notes", "The team agreed on milestones.").put("can_edit", true)
                                .put("task_suggestions", new JSONArray().put(new JSONObject().put("title", "Review milestones")
                                        .put("description", "Confirm the release dates.")));
                default -> throw new AssertionError("Unexpected request: " + action);
            };
        }
    }

    private NativeMeetingWindow meetingWindow(NativeUi ui, NativeMeetingCapture capture, String id, String detailId) throws Exception {
        var auth = new NativeMeetingNetwork.Login(project.server(), project.origin(), project.account(), null, "mock-token", "en");
        NativeMeetingWindow window = new NativeMeetingWindow(ui, project, capture, "Project", () -> auth, Runnable::run,
                (title, failed) -> fail("Unexpected capture start"), key -> {}, id, (login, scope) -> {
                    throw new java.io.IOException("No network in render-only test");
                });
        JSONObject detail = new JSONObject().put("id", detailId).put("title", "Review").put("status", "recording")
                .put("duration_ms", 7000)
                .put("chunks", new JSONArray().put(new JSONObject().put("seq", 1).put("offset_ms", 0).put("duration_ms", 7000)))
                .put("segments", new JSONArray().put(new JSONObject().put("start_ms", 5000).put("end_ms", 6500).put("text", "A transcript")));
        ReflectionHelpers.setField(window, "detail", detail);
        window.show();
        return window;
    }

    private static void layoutMeeting(View root, int width) {
        root.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY),
                View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
        root.layout(0, 0, width, 800);
    }

    private static void assertPlayback(View root, boolean allowed) {
        assertEquals(allowed, find(root, view -> view instanceof SeekBar) != null);
        assertEquals(allowed, find(root, view -> view instanceof Button button && "Play recording".contentEquals(button.getText())) != null);
        View timestamp = assertText(root, "00:05");
        assertEquals(allowed, timestamp instanceof Button);
        assertEquals(allowed, timestamp.isClickable());
        if (allowed) assertTrue(timestamp.isEnabled());
    }

    private static ViewGroup archiveRow(View archive, String title) {
        View row = assertText(archive, title);
        while (row != archive && !row.isClickable()) row = (View) row.getParent();
        assertNotSame(archive, row);
        return (ViewGroup) row;
    }

    private static View assertText(View root, String value) {
        View view = find(root, candidate -> candidate instanceof TextView text && value.contentEquals(text.getText()));
        assertNotNull(value, view);
        return view;
    }

    private static View find(View view, Predicate<View> predicate) {
        if (predicate.test(view)) return view;
        if (view instanceof ViewGroup group) for (int i = 0; i < group.getChildCount(); i++) {
            View match = find(group.getChildAt(i), predicate);
            if (match != null) return match;
        }
        return null;
    }

    private static void idle(long millis) {
        Shadows.shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(millis));
    }

    private static Bitmap drawMeter(NativeMeetingWaveform meter) {
        meter.layout(0, 0, 320, 30);
        Bitmap bitmap = Bitmap.createBitmap(320, 30, Bitmap.Config.ARGB_8888);
        meter.draw(new Canvas(bitmap));
        return bitmap;
    }

    @Test public void projectNamePulseIsAdjacentAndIndependentlyActivatable() throws Exception {
        NativeUi ui = new NativeUi(RuntimeEnvironment.getApplication(), false, "en");
        AtomicInteger opened = new AtomicInteger(), toggled = new AtomicInteger();
        NativeProjectRow row = new NativeProjectRow(ui, toggled::incrementAndGet, () -> {});
        row.bind(new JSONObject().put("id", "project-a").put("name", "Short project"), false, false);
        assertEquals(View.GONE, row.meetingPulse.getVisibility());
        NativeMeetingCapture.Snapshot active = new NativeMeetingCapture.Snapshot(project, "token", "meeting", "Review",
                NativeMeetingCapture.Mode.RECORDING, 42, 0, false);
        row.meetingPulse.bind(active, opened::incrementAndGet);
        row.measure(View.MeasureSpec.makeMeasureSpec(ui.dp(270), View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(ui.dp(31), View.MeasureSpec.EXACTLY));
        row.layout(0, 0, row.getMeasuredWidth(), row.getMeasuredHeight());
        assertSame(row.title.getParent(), row.meetingPulse.getParent());
        assertEquals(row.title.getRight(), row.meetingPulse.getLeft());
        assertEquals("Recording · Return to meeting", row.meetingPulse.getContentDescription());
        row.meetingPulse.performClick();
        assertEquals(1, opened.get()); assertEquals(0, toggled.get());
        row.meetingPulse.bind(new NativeMeetingCapture.Snapshot(project, "token", "meeting", "Review", NativeMeetingCapture.Mode.PAUSED, 42, 0, false), opened::incrementAndGet);
        assertEquals("Paused · Return to meeting", row.meetingPulse.getContentDescription());
        row.meetingPulse.bind(null, opened::incrementAndGet);
        assertEquals(View.GONE, row.meetingPulse.getVisibility());

        NativeUi.Header header = ui.new Header("Chat", "Short project", () -> {}, () -> {}, () -> {});
        header.meetingPulse.bind(active, opened::incrementAndGet);
        LinearLayout subtitle = (LinearLayout) header.subtitle.getParent();
        assertSame(header.newChatButton, subtitle.getChildAt(subtitle.indexOfChild(header.subtitle) + 1));
        assertSame(header.meetingPulse, subtitle.getChildAt(subtitle.indexOfChild(header.newChatButton) + 1));
    }
}
