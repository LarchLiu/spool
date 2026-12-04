package com.cloudgeek.spool.android;

import android.Manifest;
import android.annotation.SuppressLint;
import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.content.pm.ServiceInfo;
import android.media.AudioFormat;
import android.media.AudioManager;
import android.media.AudioRecord;
import android.media.AudioRecordingConfiguration;
import android.media.MediaRecorder;
import android.os.Build;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;
import android.os.PowerManager;
import java.io.IOException;
import java.util.List;

/** Only an explicit, visible user action enters the microphone foreground service. */
public final class MeetingRecorderService extends Service {
    static final String START = "meeting.START", PAUSE = "meeting.PAUSE", RESUME = "meeting.RESUME", STOP = "meeting.STOP";
    static final String TOKEN = "meeting.token", RETURN = "meeting.return";
    static final String CHANNEL = "meeting-recording";
    private static final long MAX_SAMPLES = 24L * 60 * 60 * NativeMeetingSpool.RATE;
    private static final int NOTIFICATION = 42512;
    static final int FAILURE_NOTIFICATION = 42513;
    private final Handler main = new Handler(Looper.getMainLooper());
    private final Runnable update = this::refresh;
    private NativeMeetingCapture capture;
    private NativeMeetingCapture.Take take;
    private PowerManager.WakeLock wakeLock;
    private volatile boolean destroyed;
    private NativeMeetingCapture.Mode shown;

    @Override public IBinder onBind(Intent intent) { return null; }

    @Override public int onStartCommand(Intent intent, int flags, int startId) {
        if (intent == null) { if (take == null) stopSelf(); return START_NOT_STICKY; }
        String token = intent.getStringExtra(TOKEN);
        if (!START.equals(intent.getAction())) {
            if (take != null) capture.control(token, intent.getAction());
            else stopSelf();
            return START_NOT_STICKY;
        }
        if (take != null) return START_NOT_STICKY;
        capture = NativeMeetingCapture.get(this);
        take = capture.take(token);
        if (take == null) { stopSelf(); return START_NOT_STICKY; }
        try {
            NotificationManager manager = getSystemService(NotificationManager.class);
            manager.createNotificationChannel(new NotificationChannel(CHANNEL, text("meetings.title"), NotificationManager.IMPORTANCE_LOW));
            if (Build.VERSION.SDK_INT >= 30) startForeground(NOTIFICATION, notification(), ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE);
            else startForeground(NOTIFICATION, notification());
            shown = take.mode;
            capture.observe(update);
            wakeLock = getSystemService(PowerManager.class).newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "Spool:meeting-recording");
            wakeLock.setReferenceCounted(false);
            wakeLock.acquire(24 * 60 * 60_000L); // Released on pause or service destruction.
            NativeMeetingCapture.Take current = take;
            Thread worker = new Thread(() -> record(current), "spool-meeting-mic");
            worker.start();
        } catch (RuntimeException error) { finished(take, NativeMeetingCapture.STOPPED_UNEXPECTEDLY); }
        return START_NOT_STICKY;
    }

    @SuppressLint("MissingPermission")
    static void notifyFailure(Context context, NativeMeetingCapture.Take take, String failure) {
        if (Build.VERSION.SDK_INT >= 33 && context.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) return;
        try {
            NotificationManager manager = context.getSystemService(NotificationManager.class);
            if (manager == null || !manager.areNotificationsEnabled()) return;
            manager.createNotificationChannel(new NotificationChannel(CHANNEL, NativeText.translate("meetings.title", take.language), NotificationManager.IMPORTANCE_LOW));
            // Report a device failure without exposing the meeting, project, or server on the lock screen.
            Intent open = new Intent(context, MainActivity.class).setAction(RETURN).putExtra(TOKEN, take.token)
                    .setData(android.net.Uri.fromParts("spool-meeting", take.token, null))
                    .addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP | Intent.FLAG_ACTIVITY_SINGLE_TOP);
            PendingIntent content = PendingIntent.getActivity(context, FAILURE_NOTIFICATION, open, PendingIntent.FLAG_IMMUTABLE);
            Notification notification = new Notification.Builder(context, CHANNEL).setSmallIcon(R.drawable.web_icon_mic)
                    .setVisibility(Notification.VISIBILITY_PRIVATE).setCategory(Notification.CATEGORY_ERROR)
                    .setContentTitle(NativeText.translate("meetings.title", take.language))
                    .setContentText(NativeText.translate(failure, take.language)).setAutoCancel(true).setContentIntent(content).build();
            manager.notify(take.token, FAILURE_NOTIFICATION, notification);
        } catch (RuntimeException ignored) { /* Pull-based capture state remains available if notifications are disabled. */ }
    }
    static void dismissFailure(Context context, String token) {
        try {
            NotificationManager manager = context.getSystemService(NotificationManager.class);
            if (manager != null) manager.cancel(token, FAILURE_NOTIFICATION);
        } catch (RuntimeException ignored) { /* A stale intent cannot reopen a cleared failure. */ }
    }

    private void refresh() {
        if (take == null || shown == take.mode) return;
        shown = take.mode;
        if (wakeLock != null) {
            if (shown == NativeMeetingCapture.Mode.RECORDING && !wakeLock.isHeld()) wakeLock.acquire(24 * 60 * 60_000L);
            else if (shown == NativeMeetingCapture.Mode.PAUSED && wakeLock.isHeld()) wakeLock.release();
        }
        getSystemService(NotificationManager.class).notify(NOTIFICATION, notification());
    }
    private String text(String key) { return NativeText.translate(key, take.language); }
    private Notification notification() {
        Intent open = new Intent(this, MainActivity.class).setAction(RETURN).putExtra(TOKEN, take.token)
                .addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP | Intent.FLAG_ACTIVITY_SINGLE_TOP);
        PendingIntent content = PendingIntent.getActivity(this, NOTIFICATION, open, PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);
        NativeMeetingCapture.Mode mode = take.mode;
        String status = mode.statusLabel();
        Notification.Builder builder = new Notification.Builder(this, CHANNEL)
                .setSmallIcon(R.drawable.web_icon_mic).setOngoing(true).setOnlyAlertOnce(true)
                .setVisibility(Notification.VISIBILITY_PRIVATE).setCategory(Notification.CATEGORY_SERVICE)
                .setContentTitle(text(status) + " · " + take.projectName)
                .setContentText(take.title.isEmpty() ? text("meetings.meeting") : take.title).setContentIntent(content);
        if (Build.VERSION.SDK_INT >= 31) builder.setForegroundServiceBehavior(Notification.FOREGROUND_SERVICE_IMMEDIATE);
        if (mode.canResume()) builder.addAction(action(RESUME, "meetings.resume", 2));
        else if (mode.monitorsMic()) builder.addAction(action(PAUSE, "meetings.pause", 1));
        if (mode != NativeMeetingCapture.Mode.STOPPING) builder.addAction(action(STOP, "meetings.stop", 3));
        return builder.build();
    }
    private Notification.Action action(String action, String label, int code) {
        Intent intent = new Intent(this, MeetingRecorderService.class).setAction(action).putExtra(TOKEN, take.token);
        return new Notification.Action.Builder(null, text(label), PendingIntent.getService(this, code, intent,
                PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE)).build();
    }

    @SuppressLint("MissingPermission")
    private AudioRecord openMic() throws IOException {
        if (checkSelfPermission(Manifest.permission.RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED)
            throw new IOException("Microphone permission is not available");
        int min = AudioRecord.getMinBufferSize(NativeMeetingSpool.RATE, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT);
        if (min <= 0) throw new IOException("Could not configure the microphone");
        AudioRecord recorder = new AudioRecord(MediaRecorder.AudioSource.MIC, NativeMeetingSpool.RATE,
                AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT, Math.max(min * 2, 4096));
        try {
            recorder.startRecording();
            if (recorder.getRecordingState() != AudioRecord.RECORDSTATE_RECORDING) throw new IOException("Could not start the microphone");
            return recorder;
        } catch (RuntimeException | IOException error) {
            try { releaseMic(recorder); }
            catch (RuntimeException cleanup) { error.addSuppressed(cleanup); }
            throw error;
        }
    }

    private volatile AudioRecord mic;
    private AudioManager.AudioRecordingCallback recordingCallback;

    private void watchMic(NativeMeetingCapture.Take current, AudioRecord recorder) {
        if (Build.VERSION.SDK_INT < 29) return;
        recordingCallback = new AudioManager.AudioRecordingCallback() {
            @Override public void onRecordingConfigChanged(List<AudioRecordingConfiguration> configs) {
                for (AudioRecordingConfiguration config : configs) {
                    if (config.isClientSilenced()) {
                        stopIfSilenced(current, recorder);
                        break;
                    }
                }
            }
        };
        recorder.registerAudioRecordingCallback(getMainExecutor(), recordingCallback);
        // Registration reports changes, not necessarily an already-silenced configuration.
        // Check after adoption, both at startup and on the new recorder after Resume.
        AudioRecordingConfiguration config = recorder.getActiveRecordingConfiguration();
        if (config != null && config.isClientSilenced()) stopIfSilenced(current, recorder);
    }

    private void stopIfSilenced(NativeMeetingCapture.Take current, AudioRecord recorder) {
        synchronized (current) {
            if (destroyed || mic != recorder || current.mode != NativeMeetingCapture.Mode.RECORDING) return;
            current.interruption = NativeMeetingCapture.MICROPHONE_FAILED;
            current.interrupted = true;
            current.mode = NativeMeetingCapture.Mode.STOPPING;
            current.notifyAll();
        }
        main.post(() -> capture.changed(current));
    }

    private void record(NativeMeetingCapture.Take current) {
        String failure = "", failureKind = NativeMeetingCapture.MICROPHONE_FAILED;
        NativeMeetingSpool.Job job = null;
        short[] chunk = new short[NativeMeetingSpool.CHUNK_SAMPLES];
        int used = 0;
        try {
            if (current.mode != NativeMeetingCapture.Mode.STOPPING && !destroyed) {
                failureKind = NativeMeetingCapture.STORAGE_FAILED;
                capture.checkStartCapacity();
                if (current.mode == NativeMeetingCapture.Mode.STOPPING || destroyed) return;
                failureKind = NativeMeetingCapture.MICROPHONE_FAILED;
                AudioRecord recorder = mic = openMic();
                failureKind = NativeMeetingCapture.STORAGE_FAILED;
                job = capture.prepare(current);
                failureKind = NativeMeetingCapture.MICROPHONE_FAILED;
                synchronized (current) {
                    current.job = job;
                    if (current.mode == NativeMeetingCapture.Mode.STARTING) current.mode = NativeMeetingCapture.Mode.RECORDING;
                }
                NativeMeetingSpool.Job started = job;
                main.post(() -> capture.started(current, started));
                if (!destroyed && current.mode == NativeMeetingCapture.Mode.RECORDING) watchMic(current, recorder);
            }
            boolean sequenceLimit = false;
            while (!destroyed && current.mode != NativeMeetingCapture.Mode.STOPPING && current.samples < MAX_SAMPLES && !sequenceLimit) {
                synchronized (current) {
                    while (!destroyed && current.mode == NativeMeetingCapture.Mode.PAUSED) current.wait();
                    if (destroyed || current.mode == NativeMeetingCapture.Mode.STOPPING) break;
                }
                if (current.mode.drainingPause()) {
                    // The last read has been counted and graphed. Drop unread PCM from
                    // the old recorder rather than letting a quick Resume pick it up.
                    closeMic();
                    if (used != 0) {
                        failureKind = NativeMeetingCapture.STORAGE_FAILED;
                        job.add(chunk, used);
                        used = 0;
                        sequenceLimit = job.atSequenceLimit();
                        failureKind = NativeMeetingCapture.MICROPHONE_FAILED;
                        main.post(capture::saved);
                    }
                    if (!destroyed && !sequenceLimit && current.finishPause()) main.post(() -> capture.changed(current));
                    continue;
                }
                // 与桌面端一样，开始下一分片前先确认完整分片可落盘。
                if (used == 0) {
                    failureKind = NativeMeetingCapture.STORAGE_FAILED;
                    try { job.checkChunkCapacity(); }
                    catch (NativeMeetingSpool.Limit error) {
                        if (mic != null) throw error;
                        // 恢复时空间不足就保持暂停，用户可在上传释放空间后再试。
                        current.deferResume();
                        main.post(() -> capture.changed(current));
                        continue;
                    }
                    current.resumeBlocked = false;
                    failureKind = NativeMeetingCapture.MICROPHONE_FAILED;
                }
                AudioRecord recorder = mic;
                if (recorder == null) {
                    recorder = mic = openMic();
                    if (!destroyed && current.mode == NativeMeetingCapture.Mode.RECORDING) watchMic(current, recorder);
                }
                int request;
                synchronized (current) {
                    // Claim just one read before Pause, without holding the lock across native I/O.
                    if (destroyed || current.mode != NativeMeetingCapture.Mode.RECORDING) continue;
                    request = (int) Math.min(MAX_SAMPLES - current.samples, Math.min(1600, chunk.length - used));
                }
                int count = recorder.read(chunk, used, request, AudioRecord.READ_BLOCKING);
                synchronized (current) {
                    // A read claimed before Pause is valid; a read that raced with silencing is not.
                    if (!current.interruption.isEmpty()) break;
                    if (count <= 0) throw new IOException("The microphone stopped returning audio");
                    current.captured(chunk, used, count);
                }
                used += count;
                if (used == chunk.length) {
                    failureKind = NativeMeetingCapture.STORAGE_FAILED;
                    job.add(chunk, used);
                    used = 0;
                    sequenceLimit = job.atSequenceLimit();
                    failureKind = NativeMeetingCapture.MICROPHONE_FAILED;
                    main.post(capture::saved);
                }
            }
        } catch (NativeMeetingSpool.Limit error) { failure = NativeMeetingCapture.STORAGE_LIMIT; }
        catch (InterruptedException error) { failure = NativeMeetingCapture.STOPPED_UNEXPECTEDLY; }
        catch (Exception error) { failure = failureKind; }
        finally {
            try { closeMic(); }
            catch (RuntimeException error) {
                if (failure.isEmpty()) failure = NativeMeetingCapture.MICROPHONE_FAILED;
            }
            if (failure.isEmpty()) failure = current.interruption;
            if (failure.isEmpty() && destroyed && current.mode != NativeMeetingCapture.Mode.STOPPING)
                failure = NativeMeetingCapture.STOPPED_UNEXPECTEDLY;
            if (job != null) {
                try { if (used > 0) job.add(chunk, used); }
                catch (NativeMeetingSpool.Limit error) { failure = NativeMeetingCapture.STORAGE_LIMIT; }
                catch (Exception error) { failure = NativeMeetingCapture.STORAGE_FAILED; }
                try { job.seal(current.interrupted || !failure.isEmpty()); }
                catch (Exception error) { failure = NativeMeetingCapture.STORAGE_FAILED; }
            }
            String result = failure;
            main.post(() -> finished(current, result));
        }
    }
    private void closeMic() {
        AudioRecord previous = mic;
        mic = null;
        if (previous != null) releaseMic(previous);
    }
    private void releaseMic(AudioRecord recorder) {
        AudioManager.AudioRecordingCallback callback = recordingCallback;
        recordingCallback = null;
        try {
            if (Build.VERSION.SDK_INT >= 29 && callback != null) recorder.unregisterAudioRecordingCallback(callback);
        } finally {
            try { recorder.stop(); } catch (IllegalStateException ignored) {}
            finally { recorder.release(); }
        }
    }
    private void releaseWakeLock() {
        if (wakeLock != null && wakeLock.isHeld()) wakeLock.release();
        wakeLock = null;
    }
    private void finished(NativeMeetingCapture.Take current, String error) {
        take = null;
        capture.remove(update);
        releaseWakeLock();
        stopForeground(STOP_FOREGROUND_REMOVE);
        stopSelf();
        capture.ended(current, error);
    }
    @Override public void onDestroy() {
        destroyed = true;
        if (take != null) synchronized (take) { take.notifyAll(); }
        if (capture != null) capture.remove(update);
        releaseWakeLock();
        super.onDestroy();
    }
}
