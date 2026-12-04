package com.cloudgeek.spool.android;

import android.util.AtomicFile;
import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Comparator;
import java.util.List;
import java.util.UUID;
import java.util.function.ToLongFunction;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.json.JSONObject;

/** App-private queue; an acknowledged chunk is deleted only after its ACK is committed. */
final class NativeMeetingSpool {
    static final int RATE = 16000, CHUNK_SAMPLES = 30 * RATE, MAX_SEQUENCE = 4096;
    private static final int WAV_HEADER_BYTES = 44, MAX_JOBS = 16;
    static final long MAX_BYTES = 256L << 20;
    // Leave room for manifest/ACK commits and other app writes when capture stops.
    static final long FREE_SPACE_RESERVE = 32L << 20;
    private static final Pattern NAME = Pattern.compile("([1-9][0-9]*)-([0-9]+)\\.wav");
    static final class Limit extends IOException {}
    static final class MissingChunk extends IOException {
        MissingChunk() { super("A saved meeting chunk is missing"); }
    }
    record Scope(String server, String origin, String account, String project) {
        JSONObject json() { return jsonObject("server", server, "origin", origin, "account", account, "project", project); }
        static Scope read(JSONObject json) throws Exception {
            return new Scope(json.getString("server"), json.getString("origin"), json.getString("account"), json.getString("project"));
        }
    }
    interface UploadStep {}
    record Chunk(File file, long seq, long start, long samples) implements UploadStep {}
    record Finish(long lastSequence, boolean interrupted) implements UploadStep {
        JSONObject body() {
            return interrupted ? jsonObject("last_seq", lastSequence, "interrupted", true) : jsonObject("last_seq", lastSequence);
        }
    }
    static final class Job {
        final Scope scope;
        final File dir;
        final String key, title, device;
        private final NativeMeetingSpool spool;
        private final AtomicFile manifest;
        volatile String id = "";
        private volatile boolean sealed, rejected, missingChunk, discarded;
        private boolean interrupted;
        private long samples, lastSeq, ack, ackSamples;
        Job(NativeMeetingSpool spool, File dir, Scope scope, String title, String device) {
            this.spool = spool;
            this.dir = dir; this.key = dir.getName(); this.scope = scope; this.title = title; this.device = device;
            manifest = new AtomicFile(new File(dir, "state.json"));
        }
        private synchronized void save() throws IOException {
            JSONObject state = jsonObject("scope", scope.json(), "title", title, "device", device, "id", id, "sealed", sealed,
                    "interrupted", interrupted, "samples", samples, "last_seq", lastSeq, "ack", ack, "ack_samples", ackSamples,
                    "rejected", rejected, "missing_chunk", missingChunk, "discarded", discarded);
            byte[] bytes = state.toString().getBytes(StandardCharsets.UTF_8);
            FileOutputStream out = manifest.startWrite();
            try {
                out.write(bytes);
                out.getFD().sync();
            } catch (IOException | RuntimeException e) { manifest.failWrite(out); throw e; }
            manifest.finishWrite(out);
            // AtomicFile logs commit failures instead of throwing; don't delete audio on an uncommitted ACK.
            if (!Arrays.equals(bytes, manifest.readFully())) throw new IOException("Could not commit meeting state");
        }
        synchronized void identify(String next) throws IOException {
            if (!next.matches("[A-Za-z0-9_-]{1,128}")) throw new IOException("Invalid meeting ID");
            String previous = id;
            id = next;
            try { save(); } catch (IOException | RuntimeException error) { id = previous; throw error; }
        }
        synchronized void seal(boolean unexpected) throws IOException {
            if (sealed) return;
            interrupted = unexpected;
            sealed = true;
            try { save(); } catch (IOException | RuntimeException error) { interrupted = true; throw error; }
        }
        boolean isSealed() { return sealed; }
        boolean isRejected() { return rejected || missingChunk; }
        boolean isMissingChunk() { return missingChunk; }
        boolean isDiscarded() { return discarded; }
        synchronized void reject() throws IOException {
            // Stop automatic uploads even if writing the rejection fails.
            rejected = true;
            save();
        }
        synchronized void markMissingChunk() throws IOException {
            missingChunk = true;
            save();
        }
        synchronized void retryRejected() throws IOException {
            if (missingChunk || discarded) throw new IOException("Recording cannot be retried");
            rejected = false;
            try { save(); } catch (IOException | RuntimeException error) { rejected = true; throw error; }
        }
        synchronized void discard() throws IOException {
            if (!sealed) throw new IOException("Recording is still in progress");
            if (Files.notExists(dir.toPath())) return; // An in-flight finish may have won.
            // Commit the discard before deleting audio. A failed write still stops uploads in this process.
            discarded = true;
            save();
            deleteDiscarded();
        }
        private void deleteDiscarded() throws IOException {
            synchronized (spool) {
                File[] files = dir.listFiles();
                if (files == null) throw new IOException("Could not read local meeting storage");
                File state = manifest.getBaseFile();
                for (File file : files) if (!state.equals(file) && !file.delete() && file.exists())
                    throw new IOException("Could not remove local meeting audio");
                manifest.delete();
                if (!dir.delete() && dir.exists()) throw new IOException("Could not remove local meeting storage");
            }
        }
        synchronized void add(short[] pcm, int count) throws IOException {
            if (count <= 0) return;
            if (sealed || count > CHUNK_SAMPLES || lastSeq >= MAX_SEQUENCE) throw new IOException("Invalid meeting audio chunk");
            synchronized (spool) {
                spool.checkCapacity(count, false);
                File file = new File(dir, (lastSeq + 1) + "-" + samples + ".wav");
                File partial = new File(dir, "chunk.partial");
                try {
                    try (FileOutputStream out = new FileOutputStream(partial)) {
                        out.write(wav(pcm, count));
                        out.getFD().sync();
                    }
                    if (!partial.renameTo(file)) throw new IOException("Could not save meeting audio");
                } finally {
                    partial.delete();
                }
                // 恢复时也会扫描完整的 WAV，包括进程退出前刚落盘的分片。
                ++lastSeq; samples += count;
            }
        }
        void checkChunkCapacity() throws IOException { spool.checkCapacity(CHUNK_SAMPLES, false); }
        synchronized UploadStep nextUpload() throws IOException {
            if (missingChunk) throw new MissingChunk();
            if (ack < lastSeq) {
                for (Chunk chunk : chunks()) {
                    if (chunk.seq == ack + 1 && chunk.start == ackSamples
                            && (chunk.seq < lastSeq || chunk.start + chunk.samples == samples)) return chunk;
                }
                throw new MissingChunk();
            }
            if (ack != lastSeq) throw new IOException("Invalid meeting audio acknowledgement");
            if (!sealed) return null;
            // The final tail and seal use this same lock; no audio can be added after this decision.
            save(); // Persist the exact finish tuple before the first attempt.
            return new Finish(lastSeq, interrupted);
        }
        synchronized void acknowledge(Chunk chunk) throws IOException {
            if (chunk.seq != ack + 1 || chunk.seq > lastSeq) throw new IOException("Unexpected meeting audio acknowledgement");
            final long prior = ack, priorSamples = ackSamples;
            ack = chunk.seq; ackSamples = chunk.start + chunk.samples;
            try { save(); } catch (IOException | RuntimeException error) { ack = prior; ackSamples = priorSamples; throw error; }
            synchronized (spool) { chunk.file.delete(); }
        }
        synchronized long acknowledgedMs() { return ackSamples / (RATE / 1000); }
        synchronized boolean hasUnsentAudio() { return lastSeq > ack; }
        synchronized boolean atSequenceLimit() { return lastSeq >= MAX_SEQUENCE; }
        private synchronized List<Chunk> chunks() throws IOException {
            List<Chunk> chunks = new ArrayList<>();
            File[] entries = dir.listFiles();
            if (entries == null && !Files.notExists(dir.toPath())) throw new IOException("Could not read local meeting storage");
            if (entries != null) for (File file : entries) {
                Matcher match = NAME.matcher(file.getName());
                long bytes = file.length() - WAV_HEADER_BYTES;
                if (!match.matches() || !file.isFile() || bytes <= 0 || bytes % 2 != 0 || bytes > CHUNK_SAMPLES * 2L) continue;
                try { chunks.add(new Chunk(file, Long.parseLong(match.group(1)), Long.parseLong(match.group(2)), bytes / 2)); }
                catch (NumberFormatException ignored) {}
            }
            chunks.sort(Comparator.comparingLong(Chunk::seq));
            return chunks;
        }
        synchronized void remove() {
            synchronized (spool) {
                // 先删除清单，避免清理未完成时重放已经结束的录音。
                manifest.delete();
                File[] files = dir.listFiles();
                if (files != null) for (File file : files) file.delete();
                dir.delete();
            }
        }
    }

    private final File dir;
    private final long maxBytes;
    private final ToLongFunction<File> usableSpace;
    NativeMeetingSpool(File dir) { this(dir, MAX_BYTES, File::getUsableSpace); }
    NativeMeetingSpool(File dir, long maxBytes, ToLongFunction<File> usableSpace) {
        this.dir = dir; this.maxBytes = maxBytes; this.usableSpace = usableSpace;
    }
    synchronized void checkCapacity(int samples, boolean newJob) throws IOException {
        long chunkBytes = WAV_HEADER_BYTES + 2L * samples;
        File volume = dir;
        while (volume != null && !volume.exists()) volume = volume.getParentFile();
        if (volume == null || usableSpace.applyAsLong(volume) < FREE_SPACE_RESERVE + chunkBytes) throw new Limit();
        long remaining = maxBytes - chunkBytes;
        if (remaining < 0) throw new Limit();
        int jobs = 0;
        File[] folders = dir.listFiles();
        if (folders == null) {
            if (dir.exists()) throw new IOException("Could not read local meeting storage");
            return;
        }
        // 按磁盘上的文件计费，涵盖所有账号及恢复的待上传录音。删除成功才释放空间。
        for (File folder : folders) {
            if (!isJobFolder(folder)) continue;
            if (newJob && (new File(folder, "state.json").exists() || new File(folder, "state.json.bak").exists())
                    && ++jobs >= MAX_JOBS) throw new Limit();
            File[] files = folder.listFiles();
            if (files == null && folder.exists()) throw new IOException("Could not read local meeting storage");
            if (files == null) continue;
            for (File file : files) {
                if (NAME.matcher(file.getName()).matches() || file.getName().equals("chunk.partial")) {
                    remaining -= file.length();
                    if (remaining < 0) throw new Limit();
                }
            }
        }
    }
    private static boolean isJobFolder(File folder) {
        if (!folder.isDirectory()) return false;
        try { return UUID.fromString(folder.getName()).toString().equals(folder.getName()); }
        catch (IllegalArgumentException ignored) { return false; }
    }
    synchronized Job create(Scope scope, String title, String device) throws IOException {
        checkCapacity(CHUNK_SAMPLES, true);
        File folder = new File(dir, UUID.randomUUID().toString());
        if (!folder.mkdirs()) throw new IOException("Could not open local meeting storage");
        Job job = new Job(this, folder, scope, title, device);
        try { job.save(); } catch (IOException error) { job.remove(); throw error; }
        return job;
    }
    List<Job> recover() {
        List<Job> jobs = new ArrayList<>();
        File[] folders = dir.listFiles();
        if (folders != null) for (File folder : folders) {
            try {
                if (!isJobFolder(folder)) continue;
                JSONObject state = new JSONObject(new String(new AtomicFile(new File(folder, "state.json")).readFully(), StandardCharsets.UTF_8));
                Job job = new Job(this, folder, Scope.read(state.getJSONObject("scope")), state.getString("title"), state.getString("device"));
                job.id = state.getString("id"); job.lastSeq = state.getLong("last_seq"); job.samples = state.getLong("samples");
                job.ack = state.getLong("ack"); job.ackSamples = state.getLong("ack_samples");
                job.rejected = state.optBoolean("rejected");
                job.missingChunk = state.optBoolean("missing_chunk");
                job.discarded = state.optBoolean("discarded");
                if (job.discarded) {
                    try { job.deleteDiscarded(); }
                    catch (IOException ignored) { job.sealed = true; jobs.add(job); }
                    continue;
                }
                try {
                    long nextSeq = job.ack + 1, nextStart = job.ackSamples;
                    for (Chunk chunk : job.chunks()) {
                        if (chunk.seq <= job.ack) { chunk.file.delete(); continue; }
                        if (chunk.seq != nextSeq || chunk.start != nextStart) job.missingChunk = true;
                        nextSeq = chunk.seq + 1;
                        nextStart = chunk.start + chunk.samples;
                        job.lastSeq = Math.max(job.lastSeq, chunk.seq);
                        job.samples = Math.max(job.samples, nextStart);
                    }
                    if (nextSeq <= job.lastSeq || nextStart < job.samples) job.missingChunk = true;
                    new File(folder, "chunk.partial").delete();
                } catch (IOException ignored) { /* A directory read failure is not proof that audio is gone. */ }
                try { job.seal(!state.getBoolean("sealed") || state.getBoolean("interrupted")); }
                catch (IOException ignored) { /* Keep recoverable audio if metadata cannot yet be rewritten. */ }
                jobs.add(job);
            } catch (Exception ignored) { /* Never deliver an unidentifiable queue. */ }
        }
        return jobs;
    }

    static byte[] wav(short[] pcm, int count) {
        ByteBuffer data = ByteBuffer.allocate(44 + count * 2).order(ByteOrder.LITTLE_ENDIAN);
        data.put("RIFF".getBytes(StandardCharsets.US_ASCII)).putInt(36 + count * 2).put("WAVEfmt ".getBytes(StandardCharsets.US_ASCII));
        data.putInt(16).putShort((short) 1).putShort((short) 1).putInt(RATE).putInt(RATE * 2).putShort((short) 2).putShort((short) 16);
        data.put("data".getBytes(StandardCharsets.US_ASCII)).putInt(count * 2);
        data.asShortBuffer().put(pcm, 0, count);
        return data.array();
    }
    static JSONObject jsonObject(Object... pairs) {
        JSONObject json = new JSONObject();
        try { for (int i = 0; i < pairs.length; i += 2) json.put((String) pairs[i], pairs[i+1]); }
        catch (Exception e) { throw new IllegalArgumentException(e); }
        return json;
    }
}
