package com.cloudgeek.spool.android;

import android.content.Context;
import android.content.Intent;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;
import android.os.SystemClock;
import java.io.File;
import java.io.IOException;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONObject;
import spoolnet.Client;

/** Process-owned capture state and uploader, not tied to an Activity or meeting page. */
final class NativeMeetingCapture {
    enum Mode {
        STARTING, RECORDING, PAUSING, PAUSED, RESUMING, STOPPING;

        boolean drainingPause() { return this == PAUSING || this == RESUMING; }
        boolean monitorsMic() { return this == RECORDING || this == PAUSED || drainingPause(); }
        boolean canResume() { return this == PAUSING || this == PAUSED; }
        String returnLabel() {
            return switch (this) {
                case PAUSING -> "meetings.returnPausing";
                case PAUSED -> "meetings.returnPaused";
                case RESUMING -> "meetings.returnResuming";
                default -> "meetings.returnRecording";
            };
        }
        String statusLabel() {
            return switch (this) {
                case STARTING -> "meetings.record";
                case RECORDING -> "meetings.statusRecording";
                case PAUSING -> "meetings.statusPausing";
                case PAUSED -> "meetings.statusPaused";
                case RESUMING -> "meetings.statusResuming";
                case STOPPING -> "meetings.statusStopping";
            };
        }
    }
    static final String MICROPHONE_FAILED = "Microphone recording failed";
    static final String STORAGE_FAILED = "meetings.captureStorageFailed";
    static final String STORAGE_LIMIT = "meetings.captureStorageLimit";
    static final String STOPPED_UNEXPECTEDLY = "meetings.captureStoppedUnexpectedly";
    static final String UPLOAD_REJECTED = "The server rejected this meeting recording";
    static final String MISSING_CHUNK = "meetings.localChunkMissing";
    record RejectedRecording(String key, String id, String title, boolean discarded, boolean canRetry, String error, boolean canDiscard) {}
    record PendingRecording(NativeMeetingSpool.Scope scope, String key, String title, String status, boolean canRetry, boolean canDiscard) {}
    record Snapshot(NativeMeetingSpool.Scope scope, String token, String id, String title, Mode mode, long duration, long uploaded, boolean waiting) {}
    record CaptureFailure(NativeMeetingSpool.Scope scope, String token, String id, String error) {}
    private record FailedTake(String token, NativeMeetingSpool.Job job, String error) {}
    static final class AuthorizationCheck {
        private final NativeMeetingSpool.Scope scope;
        private final Binding binding;
        private final long requested;
        private AuthorizationCheck(NativeMeetingSpool.Scope scope, Binding binding, long requested) {
            this.scope = scope; this.binding = binding; this.requested = requested;
        }
    }
    static final int WAVEFORM_BUCKET_MS = 80, WAVEFORM_BARS = 40;
    private static final int WAVEFORM_BUCKET_SAMPLES = NativeMeetingSpool.RATE * WAVEFORM_BUCKET_MS / 1000;
    static final class Take {
        final NativeMeetingSpool.Scope scope;
        final String token = UUID.randomUUID().toString(), title, projectName, language;
        volatile Mode mode = Mode.STARTING;
        volatile boolean interrupted;
        volatile String interruption = "";
        volatile boolean resumeBlocked;
        volatile long samples;
        long projectRevokedAt; // Main thread only; prepare() can still be creating the job.
        volatile NativeMeetingSpool.Job job;
        // 电平只用于界面显示，与暂停、停止共用同一把锁。
        private final int[] levels = new int[WAVEFORM_BARS];
        private int nextLevel, levelCount, bucketSamples;
        private long bucketSumSquares;
        Take(NativeMeetingSpool.Scope scope, String title, String projectName, String language) {
            this.scope = scope; this.title = title; this.projectName = projectName; this.language = language;
        }
        // Only the recorder worker commits reads, including one already in flight at Pause.
        synchronized void captured(short[] pcm, int offset, int count) {
            samples += count;
            for (int i = offset; i < offset + count; i++) {
                int sample = pcm[i];
                bucketSumSquares += sample * sample;
                if (++bucketSamples == WAVEFORM_BUCKET_SAMPLES) {
                    double rms = Math.sqrt((double) bucketSumSquares / bucketSamples) / 32_768;
                    levels[nextLevel] = NativeVoiceRecorder.liveWaveformLevel(rms);
                    nextLevel = (nextLevel + 1) % levels.length;
                    levelCount = Math.min(levelCount + 1, levels.length);
                    bucketSamples = 0;
                    bucketSumSquares = 0;
                }
            }
        }
        synchronized boolean finishPause() {
            if (!mode.drainingPause()) return false;
            // A quick Resume can queue here, but cannot reuse the old microphone.
            mode = mode == Mode.RESUMING ? Mode.RECORDING : Mode.PAUSED;
            return true;
        }
        synchronized void deferResume() {
            if (mode == Mode.RECORDING) {
                resumeBlocked = true;
                mode = Mode.PAUSED;
            }
        }
        long durationMs() { return samples / (NativeMeetingSpool.RATE / 1000); }
        synchronized int[] waveform() {
            int[] result = new int[levelCount];
            int start = (nextLevel - levelCount + levels.length) % levels.length;
            int first = Math.min(levelCount, levels.length - start);
            System.arraycopy(levels, start, result, 0, first);
            System.arraycopy(levels, 0, result, first, levelCount - first);
            return result;
        }
    }
    private record Route(String server, String origin) {}
    private static final class UploadAttempt {
        final NativeMeetingSpool.Job job;
        final Binding connection;
        boolean cancelled; // Guarded by connection.
        UploadAttempt(NativeMeetingSpool.Job job, Binding connection) { this.job = job; this.connection = connection; }
    }
    private static final class Binding {
        final NativeMeetingNetwork.Login login;
        NativeMeetingNetwork transport;
        UploadAttempt opened;
        private final Map<NativeMeetingSpool.Scope, Long> projectGenerations = new HashMap<>();
        boolean retired, held;
        Binding(NativeMeetingNetwork.Login login) { this.login = login; }
        boolean hold() {
            if (!held) held = CONNECTIONS.retain(login.client());
            return held;
        }
        synchronized long projectGeneration(NativeMeetingSpool.Scope scope) { return projectGenerations.getOrDefault(scope, 0L); }
        synchronized NativeMeetingNetwork open(UploadAttempt attempt, long generation) throws Exception {
            NativeMeetingSpool.Scope scope = attempt.job.scope;
            if (retired || attempt.cancelled || projectGeneration(scope) != generation) throw new IOException("Meeting connection closed");
            NativeMeetingNetwork next = new NativeMeetingNetwork(login, scope);
            opened = attempt;
            return transport = next;
        }
        synchronized void closed(UploadAttempt attempt) {
            if (opened == attempt) { opened = null; transport = null; }
        }
        synchronized void cancelUpload(UploadAttempt attempt) {
            attempt.cancelled = true;
            if (opened == attempt && transport != null) transport.close();
        }
        synchronized void blockProject(NativeMeetingSpool.Scope scope, long generation) {
            projectGenerations.put(scope, generation);
            if (opened != null && scope.equals(opened.job.scope) && transport != null) transport.close();
        }
        synchronized void cancel() { retired = true; if (transport != null) transport.close(); }
    }

    static final ServerConnections<Client> CONNECTIONS = new ServerConnections<>();
    // 录音与待上传任务属于应用进程；单例只经 get() 传入 Application 上下文，不持有 Activity。
    @android.annotation.SuppressLint("StaticFieldLeak")
    private static NativeMeetingCapture instance;
    static NativeMeetingCapture get(Context context) {
        if (instance == null) instance = new NativeMeetingCapture(context.getApplicationContext());
        return instance;
    }

    private final Context context;
    private final NativeMeetingSpool spool;
    private final Handler main = new Handler(Looper.getMainLooper());
    private final ExecutorService upload = Executors.newSingleThreadExecutor();
    private final ExecutorService release = Executors.newSingleThreadExecutor();
    private final Set<Runnable> listeners = new LinkedHashSet<>();
    private final Map<Route, Binding> routes = new HashMap<>();
    private final Map<Route, String> loggedOut = new HashMap<>();
    private final Map<String, Long> retryAt = new HashMap<>();
    private final CountDownLatch recovered = new CountDownLatch(1);
    private final List<NativeMeetingSpool.Job> jobs = new ArrayList<>();
    private final List<NativeMeetingSpool.FinishCleanup> finishCleanups = new ArrayList<>();
    private final Set<String> localActions = new HashSet<>();
    private final Map<String, Long> denied = new HashMap<>();
    private final Map<NativeMeetingSpool.Scope, Long> blockedProjects = new HashMap<>();
    private final Map<NativeMeetingSpool.Scope, Long> projectAuthorizationApplied = new HashMap<>();
    // A late archive response cannot authorize an operation denied after the read began.
    private long authorizationClock;
    private final Map<NativeMeetingSpool.Scope, FailedTake> captureFailures = new HashMap<>();
    private final Runnable retry = this::pump;
    private Take active;
    private boolean ready, waiting, cleaningFinished;
    private UploadAttempt uploading;
    private Consumer<Exception> startError;
    private NativeMeetingSpool.Scope recentlyStoppedScope;
    private String recentlyStoppedID = "";
    private String recentlyStoppedToken = "", recentlyStoppedJob = "";

    private NativeMeetingCapture(Context context) {
        this(context, new NativeMeetingSpool(new File(context.getNoBackupFilesDir(), "meeting-audio")));
    }
    NativeMeetingCapture(Context context, NativeMeetingSpool spool) {
        this.context = context;
        this.spool = spool;
        upload.execute(() -> {
            NativeMeetingSpool.Recovery pending = spool.recover();
            main.post(() -> {
                jobs.addAll(pending.jobs());
                finishCleanups.addAll(pending.finishCleanups());
                ready = true;
                changed(); pump();
            });
            recovered.countDown();
        });
    }

    Snapshot snapshot() {
        Take take = active;
        if (take == null) return null;
        NativeMeetingSpool.Job job = take.job;
        long uploaded = job == null ? 0 : job.acknowledgedMs();
        synchronized (take) {
            return new Snapshot(take.scope, take.token, job == null ? "" : job.id, take.title, take.mode,
                    take.durationMs(), uploaded, waiting);
        }
    }
    int[] waveform(String token) {
        Take take = take(token);
        return take == null ? new int[0] : take.waveform();
    }
    String stoppedID(NativeMeetingSpool.Scope scope, String token) {
        if (scope.equals(recentlyStoppedScope) && token.equals(recentlyStoppedToken)) return recentlyStoppedID;
        CaptureFailure failure = captureFailure(scope, token);
        return failure == null ? "" : failure.id();
    }
    CaptureFailure captureFailure(NativeMeetingSpool.Scope scope, String token) {
        FailedTake failed = captureFailures.get(scope);
        if (failed == null || !token.isEmpty() && !token.equals(failed.token())) return null;
        return new CaptureFailure(scope, failed.token(), failed.job() == null ? "" : failed.job().id, failed.error());
    }
    NativeMeetingSpool.Scope notificationScope(String token) {
        if (token == null || token.isEmpty()) return null;
        Take live = take(token);
        if (live != null) return live.scope;
        for (Map.Entry<NativeMeetingSpool.Scope, FailedTake> entry : captureFailures.entrySet()) {
            if (token.equals(entry.getValue().token())) return entry.getKey();
        }
        return null;
    }
    boolean hasPending(NativeMeetingSpool.Scope scope) {
        for (NativeMeetingSpool.Job job : jobs) if (job.scope.equals(scope) && job.isSealed() && !job.isFinishConfirmed()) return true;
        return false;
    }
    boolean ownsQueue(NativeMeetingNetwork.Login login) {
        if (login == null || login.account().isEmpty() || login.csrf().isEmpty()) return false;
        Binding connection = binding(login.scope(""));
        return connection != null && sameSession(connection.login, login);
    }
    List<PendingRecording> pendingRecordings(NativeMeetingNetwork.Login login) {
        List<PendingRecording> pending = new ArrayList<>();
        if (!ownsQueue(login)) return pending;
        for (NativeMeetingSpool.Job job : jobs) {
            if (!login.matches(job.scope) || !isLocalPending(job)) continue;
            pending.add(new PendingRecording(job.scope, job.key, job.title, pendingStatus(job), canRetry(job), !localActions.contains(job.key)));
        }
        return pending;
    }
    List<RejectedRecording> rejectedRecordings(NativeMeetingNetwork.Login login, NativeMeetingSpool.Scope scope) {
        List<RejectedRecording> rejected = new ArrayList<>();
        if (!ownsQueue(login) || !login.matches(scope)) return rejected;
        for (NativeMeetingSpool.Job job : jobs) {
            if (!job.scope.equals(scope) || !job.isRejected() || !isLocalPending(job)) continue;
            rejected.add(new RejectedRecording(job.key, job.id, job.title, job.isDiscarded(), canRetry(job), pendingStatus(job), !localActions.contains(job.key)));
        }
        return rejected;
    }
    private boolean isLocalPending(NativeMeetingSpool.Job job) {
        return job.isSealed() && !job.isFinishConfirmed() && takeJob(active) != job;
    }
    private boolean accessBlocked(NativeMeetingSpool.Job job) {
        return denied.containsKey(job.key) || blockedProjects.containsKey(job.scope);
    }
    private boolean canRetry(NativeMeetingSpool.Job job) {
        return job.isRejected() && !job.isMissingChunk() && !job.isDiscarded()
                && !accessBlocked(job) && !localActions.contains(job.key);
    }
    private String pendingStatus(NativeMeetingSpool.Job job) {
        if (job.isDiscarded()) return "meetings.localDiscardPending";
        if (job.isMissingChunk()) return MISSING_CHUNK;
        if (accessBlocked(job)) return "meetings.localAccessLost";
        if (job.isRejected()) return UPLOAD_REJECTED;
        return "meetings.localUploadPending";
    }
    void resolveRejected(NativeMeetingNetwork.Login login, NativeMeetingSpool.Scope scope, String key, boolean discard,
                         Consumer<Exception> failed) {
        resolveLocal(login, scope, key, discard, failed);
    }
    void resolveLocal(NativeMeetingNetwork.Login login, NativeMeetingSpool.Scope scope, String key, boolean discard,
                      Consumer<Exception> failed) {
        if (!ownsQueue(login) || !login.matches(scope)) return;
        for (NativeMeetingSpool.Job job : jobs) {
            if (!job.scope.equals(scope) || !job.key.equals(key) || !isLocalPending(job)
                    || !discard && !canRetry(job) || !localActions.add(key)) continue;
            UploadAttempt attempt = uploading;
            if (discard && attempt != null && attempt.job == job) attempt.connection.cancelUpload(attempt);
            upload.execute(() -> {
                Exception result = null;
                try { if (discard) job.discard(); else job.retryRejected(); }
                catch (Exception error) { result = error; }
                Exception failure = result;
                main.post(() -> {
                    localActions.remove(key);
                    if (failure == null) {
                        retryAt.remove(key);
                        if (discard) { jobs.remove(job); denied.remove(key); }
                        FailedTake previous = captureFailures.get(scope);
                        if (previous != null && previous.job() == job && (discard || previous.error().equals(UPLOAD_REJECTED))) {
                            captureFailures.remove(scope);
                            MeetingRecorderService.dismissFailure(context, previous.token());
                        }
                    } else failed.accept(failure);
                    changed(); pump();
                });
            });
            changed();
            return;
        }
    }
    void observe(Runnable listener) { listeners.add(listener); }
    void remove(Runnable listener) { listeners.remove(listener); }
    private void changed() { for (Runnable listener : new ArrayList<>(listeners)) listener.run(); }

    void login(NativeMeetingNetwork.Login login) {
        Route route = new Route(login.server(), login.origin());
        if (login.csrf().equals(loggedOut.get(route))) return;
        loggedOut.remove(route);
        Binding previous = routes.get(route);
        if (previous != null && previous.login.equals(login)) return;
        if (previous != null && !previous.login.account().equals(login.account())) revoke(previous.login.server(), previous.login.origin());
        Binding next = new Binding(login);
        // Hold the live transport independently of an Activity only while a take or queue needs it.
        if (active != null && login.matches(active.scope)) next.hold();
        retire(routes.put(route, next));
        // A new session proves identity, not restored project or meeting permissions.
        for (NativeMeetingSpool.Job job : jobs) if (login.matches(job.scope)) retryAt.remove(job.key);
        changed(); pump();
    }
    private void retire(Binding binding) {
        if (binding == null) return;
        binding.cancel();
        unhold(binding);
    }
    private void unhold(Binding binding) {
        if (!binding.held) return;
        binding.held = false;
        release.execute(() -> CONNECTIONS.close(binding.login.client()));
    }
    private Binding binding(NativeMeetingSpool.Scope scope) {
        Binding binding = routes.get(new Route(scope.server(), scope.origin()));
        return binding != null && binding.login.matches(scope) ? binding : null;
    }
    void revoke(String server, String origin) { detach(server, origin, true); }
    void disconnect(String server) { detach(server, "", false); }
    private void detach(String server, String origin, boolean signedOut) {
        for (Route route : new ArrayList<>(routes.keySet())) {
            if (!route.server.equals(server) || !origin.isEmpty() && !route.origin.equals(origin)) continue;
            Binding binding = routes.remove(route);
            if (signedOut) loggedOut.put(route, binding.login.csrf());
            retire(binding);
        }
        Take take = active;
        if (take != null && take.scope.server().equals(server) && (origin.isEmpty() || take.scope.origin().equals(origin))) stop(take, true);
        else changed();
    }
    AuthorizationCheck beginProjectAuthorization(NativeMeetingNetwork.Login login, NativeMeetingSpool.Scope scope) {
        Binding connection = binding(scope);
        if (connection == null || !login.matches(scope) || !sameSession(connection.login, login)) return null;
        return new AuthorizationCheck(scope, connection, ++authorizationClock);
    }
    private static boolean sameSession(NativeMeetingNetwork.Login a, NativeMeetingNetwork.Login b) {
        return a.client() == b.client() && a.csrf().equals(b.csrf());
    }
    /** Apply only a verified archive read made under the bound login, not cached navigation or a relogin. */
    void projectAuthorization(AuthorizationCheck check, boolean canManage, JSONArray meetings) {
        if (check == null || binding(check.scope) != check.binding) return;
        NativeMeetingSpool.Scope scope = check.scope;
        Long blocked = blockedProjects.get(scope);
        if ((blocked != null && blocked >= check.requested)
                || projectAuthorizationApplied.getOrDefault(scope, 0L) >= check.requested) return;
        projectAuthorizationApplied.put(scope, check.requested);
        if (!canManage) { projectRevoked(scope); return; }
        if (blocked != null) blockedProjects.remove(scope);
        Set<String> manageable = new HashSet<>();
        if (meetings != null) for (int i = 0; i < meetings.length(); i++) {
            JSONObject meeting = meetings.optJSONObject(i);
            if (meeting != null && meeting.optBoolean("can_manage")) manageable.add(meeting.optString("id"));
        }
        boolean changed = blocked != null;
        for (NativeMeetingSpool.Job job : jobs) {
            Long denial = denied.get(job.key);
            if (!job.scope.equals(scope) || denial == null || denial >= check.requested) continue;
            // A meeting with an ID needs its own grant. An uncreated job uses the exact project's
            // grant and an idempotent create, which the server checks again before any audio is sent.
            String id = job.id;
            if (!id.isEmpty() && !manageable.contains(id)) continue;
            denied.remove(job.key);
            retryAt.remove(job.key);
            changed = true;
        }
        if (changed) { changed(); pump(); }
    }
    void projectRevoked(NativeMeetingSpool.Scope scope) {
        long revoked = ++authorizationClock;
        blockedProjects.put(scope, revoked);
        // Prevent both the in-flight and not-yet-opened operations from using the old permission.
        Binding connection = binding(scope);
        if (connection != null) connection.blockProject(scope, revoked);
        for (NativeMeetingSpool.Job job : jobs) if (job.scope.equals(scope)) denied.put(job.key, revoked);
        Take take = active;
        if (take != null && take.scope.equals(scope)) {
            take.projectRevokedAt = revoked;
            if (take.job != null) denied.put(take.job.key, revoked);
            stop(take, true);
        } else changed();
        pump();
    }

    void start(NativeMeetingNetwork.Login login, String project, String projectName, String title, Consumer<Exception> failed) {
        if (active != null) return;
        String cleanTitle = title.trim();
        if (cleanTitle.isEmpty() || cleanTitle.getBytes(java.nio.charset.StandardCharsets.UTF_8).length > 512 || cleanTitle.matches("(?s).*[\\x00\\r\\n].*")) {
            failed.accept(new java.io.IOException("Invalid meeting title")); return;
        }
        login(login);
        Binding connection = binding(login.scope(project));
        if (connection == null || blockedProjects.containsKey(login.scope(project)) || !connection.hold()) {
            failed.accept(new IOException("Connect to this server")); return;
        }
        Take take = new Take(login.scope(project), cleanTitle, projectName, login.locale());
        active = take; startError = failed; waiting = false;
        try {
            context.startForegroundService(new Intent(context, MeetingRecorderService.class)
                    .setAction(MeetingRecorderService.START).putExtra(MeetingRecorderService.TOKEN, take.token));
        } catch (RuntimeException error) {
            ended(take, STOPPED_UNEXPECTEDLY);
            return;
        }
        changed();
    }
    Take take(String token) { return active != null && active.token.equals(token) ? active : null; }
    void checkStartCapacity() throws IOException, InterruptedException {
        recovered.await();
        spool.checkCapacity(NativeMeetingSpool.CHUNK_SAMPLES, true);
    }
    NativeMeetingSpool.Job prepare(Take take) throws IOException {
        String device = Build.MODEL.trim();
        if (device.isEmpty() || device.getBytes(java.nio.charset.StandardCharsets.UTF_8).length > 128 || device.matches("(?s).*[\\x00\\r\\n].*")) device = "Android";
        return spool.create(take.scope, take.title, device);
    }
    void started(Take take, NativeMeetingSpool.Job job) {
        jobs.add(job);
        if (take.projectRevokedAt != 0) denied.putIfAbsent(job.key, take.projectRevokedAt);
        if (active == take) {
            FailedTake previous = captureFailures.remove(take.scope);
            if (previous != null) MeetingRecorderService.dismissFailure(context, previous.token());
            startError = null;
            changed();
        }
        pump();
    }
    void changed(Take take) { if (active == take) changed(); }
    void control(String token, String action) {
        Take take = take(token);
        if (take == null || action == null) return;
        if (action.equals(MeetingRecorderService.STOP)) { stop(take, false); return; }
        synchronized (take) {
            if (action.equals(MeetingRecorderService.PAUSE) && (take.mode == Mode.RECORDING || take.mode == Mode.RESUMING)) {
                take.mode = Mode.PAUSING;
            } else if (action.equals(MeetingRecorderService.RESUME) && take.mode.canResume()) {
                take.mode = take.mode == Mode.PAUSING ? Mode.RESUMING : Mode.RECORDING;
            } else return;
            take.notifyAll();
        }
        changed();
    }
    private void stop(Take take, boolean interrupted) {
        synchronized (take) {
            take.interrupted |= interrupted;
            take.mode = Mode.STOPPING;
            take.notifyAll();
        }
        changed();
    }
    void ended(Take take, String error) {
        if (active != take) return;
        recentlyStoppedScope = take.scope; recentlyStoppedToken = take.token;
        recentlyStoppedID = take.job == null ? "" : take.job.id;
        recentlyStoppedJob = take.job == null ? "" : take.job.key;
        Consumer<Exception> callback = startError;
        startError = null; active = null; waiting = false;
        if (!error.isEmpty()) {
            FailedTake previous = captureFailures.put(take.scope, new FailedTake(take.token, take.job, error));
            if (previous != null) MeetingRecorderService.dismissFailure(context, previous.token());
            MeetingRecorderService.notifyFailure(context, take, error);
            if (take.job == null && callback != null) callback.accept(new IOException(NativeText.translate(error, take.language)));
        }
        if (take.job != null) retryAt.remove(take.job.key);
        changed(); pump();
    }
    boolean busyOnDevice() { return active != null; }
    boolean resumeBlocked(String token) {
        Take take = take(token);
        return take != null && take.mode == Mode.PAUSED && take.resumeBlocked;
    }
    void saved() {
        if (active != null && active.job != null) retryAt.remove(active.job.key);
        pump();
    }
    void checkProjects(String server, String account, JSONArray projects) {
        Take take = active;
        if (take == null || !take.scope.server().equals(server) || !take.scope.account().equals(account)) return;
        for (int i = 0; i < projects.length(); i++) {
            JSONObject project = projects.optJSONObject(i);
            if (project != null && take.scope.project().equals(project.optString("id")) && project.optBoolean("can_create", true)) return;
        }
        projectRevoked(take.scope);
    }

    private static final long RETRY_DELAY_MS = 10_000;

    private void pump() {
        main.removeCallbacks(retry);
        if (!ready || uploading != null || cleaningFinished) return;
        long now = SystemClock.elapsedRealtime(), earliest = Long.MAX_VALUE;
        for (NativeMeetingSpool.FinishCleanup cleanup : finishCleanups) {
            long after = retryAt.getOrDefault(cleanup.key(), 0L);
            if (after > now) { earliest = Math.min(earliest, after); continue; }
            // The server already accepted this recording; never bind or authorize local deletion.
            cleaningFinished = true;
            upload.execute(() -> {
                boolean removed = tryFinishCleanup(cleanup);
                main.post(() -> {
                    cleaningFinished = false;
                    if (removed) { finishCleanups.remove(cleanup); retryAt.remove(cleanup.key()); }
                    else retryAt.put(cleanup.key(), SystemClock.elapsedRealtime() + RETRY_DELAY_MS);
                    pump();
                });
            });
            return;
        }
        final Take take = active;
        for (Binding route : routes.values()) {
            boolean needed = take != null && route.login.matches(take.scope);
            if (!needed) for (NativeMeetingSpool.Job job : jobs) if (route.login.matches(job.scope) && allowed(job)) { needed = true; break; }
            if (!needed) unhold(route);
        }
        NativeMeetingSpool.Job job = null;
        for (NativeMeetingSpool.Job pending : jobs) {
            Binding route = binding(pending.scope);
            if (!allowed(pending) || route == null || !route.hold()) continue;
            long after = retryAt.getOrDefault(pending.key, 0L);
            if (after > now) { earliest = Math.min(earliest, after); continue; }
            if (job == null || pending == takeJob(take) && pending.hasUnsentAudio()) job = pending;
        }
        if (job == null) {
            if (take != null && binding(take.scope) == null && !waiting) { waiting = true; changed(); }
            if (earliest != Long.MAX_VALUE) main.postDelayed(retry, earliest - now);
            return;
        }
        final NativeMeetingSpool.Job current = job;
        final Binding connection = binding(current.scope);
        final long generation = connection.projectGeneration(current.scope);
        final UploadAttempt attempt = new UploadAttempt(current, connection);
        uploading = attempt;
        upload.execute(() -> {
            boolean progress = false;
            NativeMeetingSpool.FinishCleanup finishCleanup = null;
            Exception failure = null;
            try {
                NativeMeetingSpool.UploadStep step = current.nextUpload();
                try (NativeMeetingNetwork wire = connection.open(attempt, generation)) {
                    wire.verify();
                    if (current.id.isEmpty()) {
                        JSONObject detail = wire.request("", "create", NativeMeetingSpool.jsonObject("title", current.title, "device", current.device, "client_id", current.key));
                        current.identify(detail.getString("id"));
                        progress = true;
                    }
                    if (step instanceof NativeMeetingSpool.Chunk chunk) {
                        wire.upload(current.id, chunk);
                        current.acknowledge(chunk); progress = true;
                    } else if (step instanceof NativeMeetingSpool.Finish finish) {
                        wire.request(current.id, "finish", finish.body());
                        finishCleanup = current.confirmFinish();
                        if (tryFinishCleanup(finishCleanup)) finishCleanup = null;
                    } else {
                        // Distinguish archived/membership revocation from loss of the capture role.
                        JSONObject currentDetail = wire.request(current.id, "read", null);
                        if (!currentDetail.optBoolean("can_manage")) throw new NativeMeetingNetwork.Failure(403, "Meeting recording access changed");
                    }
                }
            } catch (Exception error) {
                failure = error;
                try {
                    if (error instanceof NativeMeetingSpool.MissingChunk) current.markMissingChunk();
                    else if (error instanceof NativeMeetingNetwork.Failure api && api.uploadRejected()) current.reject();
                } catch (Exception saveError) { error.addSuppressed(saveError); }
            } finally {
                connection.closed(attempt);
            }
            final boolean advanced = progress;
            final NativeMeetingSpool.FinishCleanup cleanup = finishCleanup;
            final Exception result = failure;
            main.post(() -> {
                uploading = null;
                if (current.isFinishConfirmed()) {
                    jobs.remove(current); retryAt.remove(current.key); denied.remove(current.key);
                    if (cleanup != null) {
                        finishCleanups.add(cleanup);
                        retryAt.put(cleanup.key(), SystemClock.elapsedRealtime() + RETRY_DELAY_MS);
                    }
                } else retryAt.put(current.key, SystemClock.elapsedRealtime() + (result != null ? RETRY_DELAY_MS : advanced ? 0 : 5_000));
                if (current.key.equals(recentlyStoppedJob)) recentlyStoppedID = current.id;
                boolean stillAuthorized = binding(current.scope) == connection && connection.projectGeneration(current.scope) == generation;
                if (result instanceof NativeMeetingNetwork.Failure && stillAuthorized) {
                    NativeMeetingNetwork.Failure api = (NativeMeetingNetwork.Failure) result;
                    if (api.status == 401) revoke(current.scope.server(), current.scope.origin());
                    else if (api.accessLost()) {
                        denied.put(current.key, ++authorizationClock);
                        if (active != null && active.job == current) stop(active, true);
                    }
                }
                if (active != null && active.job == current) {
                    if (current.isRejected()) {
                        active.interruption = current.isMissingChunk() ? MISSING_CHUNK : UPLOAD_REJECTED;
                        stop(active, true);
                    }
                    waiting = result != null;
                }
                changed();
                if (!stillAuthorized && !current.isFinishConfirmed()) retryAt.remove(current.key);
                main.post(retry);
            });
        });
    }
    private boolean tryFinishCleanup(NativeMeetingSpool.FinishCleanup cleanup) {
        try { spool.cleanupFinished(cleanup); return true; }
        catch (IOException | RuntimeException error) { return false; }
    }
    private boolean allowed(NativeMeetingSpool.Job job) {
        return !job.isFinishConfirmed() && !job.isRejected() && !job.isDiscarded() && !localActions.contains(job.key) && !accessBlocked(job);
    }
    private static NativeMeetingSpool.Job takeJob(Take take) { return take == null ? null : take.job; }
}
