package com.cloudgeek.spool.android;

import java.io.File;
import java.io.FileInputStream;
import java.io.FileNotFoundException;
import java.io.FileOutputStream;
import java.io.IOException;
import java.nio.file.Files;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Set;
import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;
import spoolnet.Client;
import spoolnet.MeetingSession;

interface NativeMeetingApi extends AutoCloseable {
    interface Open { NativeMeetingApi open(NativeMeetingNetwork.Login login, NativeMeetingSpool.Scope scope) throws Exception; }
    void verify() throws Exception;
    default Boolean meetingsSupported() throws Exception { verify(); return null; }
    default boolean projectVisible() throws Exception { throw new UnsupportedOperationException(); }
    JSONObject request(String id, String action, JSONObject body) throws Exception;
    default void audio(String id, long seq, File path) throws Exception { throw new UnsupportedOperationException(); }
    @Override void close();
}

final class NativeMeetingNetwork implements NativeMeetingApi {
    record Login(String server, String origin, String account, Client client, String csrf, String locale) {
        boolean matches(NativeMeetingSpool.Scope scope) {
            return server.equals(scope.server()) && origin.equals(scope.origin()) && account.equals(scope.account());
        }
        NativeMeetingSpool.Scope scope(String project) { return new NativeMeetingSpool.Scope(server, origin, account, project); }
    }
    static final class Failure extends IOException {
        final int status;
        Failure(int status, String error) { super(error); this.status = status; }
        boolean accessLost() { return status == 401 || status == 403 || status == 404; }
        boolean uploadRejected() {
            return status >= 400 && status < 500 && !accessLost() && status != 408 && status != 425 && status != 429;
        }
    }
    private final MeetingSession session;
    private final String project, account, csrf;

    NativeMeetingNetwork(Login login, NativeMeetingSpool.Scope scope) throws Exception {
        if (!login.matches(scope)) throw new IOException("Meeting connection changed");
        project = scope.project(); account = login.account; csrf = login.csrf;
        session = login.client.openMeetingSession(account, csrf, login.locale);
    }
    @Override public void close() { session.close(); }
    @Override public void verify() throws Exception { meetingsSupported(); }
    @Override public Boolean meetingsSupported() throws Exception {
        JSONObject profile;
        try { profile = decode(session.profile()); }
        catch (Failure ex) {
            if (ex.status != 403) throw ex;
            throw new Failure(401, "Meeting sign-in expired");
        }
        if (!account.equals(profile.getJSONObject("user").getString("id")) || !csrf.equals(profile.getString("csrf")))
            throw new Failure(401, "Meeting sign-in expired");
        return profile.opt("meetings_api") instanceof Boolean supported ? supported : null;
    }
    @Override public boolean projectVisible() throws Exception {
        JSONArray projects = new JSONArray(responseBody(session.projects()));
        boolean visible = false;
        for (int i = 0; i < projects.length(); i++) {
            Object id = projects.getJSONObject(i).get("id");
            if (!(id instanceof String value) || value.isEmpty()) throw new JSONException("Invalid project ID");
            if (project.equals(id)) visible = true;
        }
        return visible;
    }
    @Override public JSONObject request(String id, String action, JSONObject body) throws Exception {
        return decode(session.request(project, id, action, body == null ? "" : body.toString()));
    }

    private static final Set<String> DIALOGUE_STATES = Set.of("idle", "pending", "running", "complete", "failed");

    record DialogueLine(long id, long start, long end, String text, int speaker, int originalSpeaker) {}

    record Dialogue(String status, boolean canGenerate, int maxSpeakers, int speakerCount,
                    int requestedSpeakerCount, int detectedSpeakerCount, long maxDuration,
                    boolean canEditNames, List<String> names, long revision, List<DialogueLine> lines, long next, JSONObject configuration) {
        Dialogue(String status, boolean canGenerate, int maxSpeakers, int speakerCount,
                 int requestedSpeakerCount, int detectedSpeakerCount, long maxDuration,
                 boolean canEditNames, List<String> names, long revision, List<DialogueLine> lines, long next) {
            this(status, canGenerate, maxSpeakers, speakerCount, requestedSpeakerCount, detectedSpeakerCount,
                    maxDuration, canEditNames, names, revision, lines, next, new JSONObject());
        }
        Dialogue queued(int count, List<String> names) {
            return new Dialogue("pending", false, maxSpeakers, count, count, 0, maxDuration,
                    false, names, revision, List.of(), 0, configuration);
        }
        Dialogue withLines(List<DialogueLine> lines, long next) {
            return new Dialogue(status, canGenerate, maxSpeakers, speakerCount, requestedSpeakerCount, detectedSpeakerCount,
                    maxDuration, canEditNames, names, revision, lines, next, configuration);
        }
        Dialogue withNames(List<String> names) {
            return new Dialogue(status, canGenerate, maxSpeakers, speakerCount, requestedSpeakerCount, detectedSpeakerCount,
                    maxDuration, canEditNames, names, revision, lines, next, configuration);
        }
    }

    record DialogueReview(String status, String backend, String model, int updatedCount) {}

    static Dialogue readDialogue(NativeMeetingApi wire, String id, Dialogue previous, boolean more) throws Exception {
        if (more && previous != null && previous.next() > 0) {
            Dialogue page = dialoguePage(wire, id, previous.next());
            if (sameDialogueRevision(previous, page)) return appendDialogue(previous, page);
            // A review landed between pages. Start at the head rather than mixing revisions.
        }
        Dialogue head = dialoguePage(wire, id, 0);
        if (previous == null || !head.status().equals("complete")) return head;
        if (!more && sameDialogueRevision(previous, head)) {
            // Review assignments never change without a revision bump.
            return head.withLines(previous.lines(), previous.next());
        }
        long through = previous.lines().isEmpty() ? 0 : previous.lines().get(previous.lines().size() - 1).id();
        if (more) through = Math.max(through, previous.next() + 1);
        Dialogue current = head;
        while (current.next() > 0 && current.next() < through) {
            Dialogue page = dialoguePage(wire, id, current.next());
            if (!sameDialogueRevision(head, page)) throw new IOException("Meeting dialogue changed while paging");
            current = appendDialogue(current, page);
        }
        return current;
    }

    static DialogueReview readDialogueReview(NativeMeetingApi wire, String id) throws Exception {
        JSONObject response = wire.request(id, "dialogue-review", null);
        return new DialogueReview(dialogueStatus(response), response.optString("backend", ""),
                response.optString("model", ""), response.optInt("updated_count", -1));
    }

    private static String dialogueStatus(JSONObject value) throws Exception {
        String status = value.getString("status");
        if (!DIALOGUE_STATES.contains(status)) throw new IOException("Invalid meeting dialogue status");
        return status;
    }

    private static boolean sameDialogueRevision(Dialogue a, Dialogue b) {
        return a.status().equals("complete") && b.status().equals("complete") && a.revision() == b.revision();
    }

    private static Dialogue dialoguePage(NativeMeetingApi wire, String id, long after) throws Exception {
        JSONObject query = after == 0 ? null : new JSONObject().put("after", after);
        JSONObject response = wire.request(id, "dialogue", query);
        JSONArray rows = response.getJSONArray("segments");
        List<DialogueLine> lines = new ArrayList<>(rows.length());
        long last = after;
        for (int i = 0; i < rows.length(); i++) {
            JSONObject line = rows.getJSONObject(i);
            long lineID = line.getLong("id");
            if (lineID <= last) throw new IOException("Invalid meeting dialogue order");
            lines.add(new DialogueLine(lineID, line.getLong("start_ms"), line.getLong("end_ms"), line.getString("text"),
                    line.getInt("speaker"), line.getInt("original_speaker")));
            last = lineID;
        }
        long next = response.optLong("next", 0);
        if (next != 0 && (next <= after || next != last)) throw new IOException("Invalid meeting dialogue cursor");
        return new Dialogue(dialogueStatus(response), response.getBoolean("can_generate"), response.getInt("max_speakers"),
                response.optInt("speaker_count", 0), response.optInt("requested_speaker_count", 0),
                response.optInt("detected_speaker_count", 0), response.optLong("max_duration_ms", 60 * 60_000L),
                response.optBoolean("can_edit_speaker_names"), dialogueNames(response),
                response.getLong("revision"), List.copyOf(lines), next,
                new JSONObject(response, new String[]{"backend", "model", "reasoning_effort", "config_options"}));
    }

    static List<String> dialogueNames(JSONObject response) throws JSONException {
        JSONArray values = response.optJSONArray("speaker_names");
        if (values == null) return List.of();
        List<String> names = new ArrayList<>(values.length());
        for (int i = 0; i < values.length(); i++) names.add(values.getString(i));
        return List.copyOf(names);
    }

    private static Dialogue appendDialogue(Dialogue current, Dialogue page) {
        var lines = new ArrayList<>(current.lines());
        lines.addAll(page.lines());
        return page.withLines(List.copyOf(lines), page.next());
    }
    void upload(String id, NativeMeetingSpool.Chunk chunk) throws Exception {
        try (FileInputStream input = new FileInputStream(chunk.file())) {
            decode(session.upload(project, id, chunk.seq(), chunk.start() / (NativeMeetingSpool.RATE / 1000), max -> {
                byte[] bytes = new byte[(int) Math.min(max, 64 * 1024)];
                int count = input.read(bytes);
                return count < 0 ? null : count == bytes.length ? bytes : Arrays.copyOf(bytes, count);
            }));
        } catch (FileNotFoundException error) {
            if (Files.notExists(chunk.file().toPath())) throw new NativeMeetingSpool.MissingChunk();
            throw error;
        }
    }
    @Override public void audio(String id, long seq, File path) throws Exception {
        try (FileOutputStream out = new FileOutputStream(path)) { decode(session.download(project, id, seq, out::write)); }
    }
    private static JSONObject decode(String result) throws Exception {
        String body = responseBody(result);
        return body.isEmpty() ? new JSONObject() : new JSONObject(body);
    }
    private static String responseBody(String result) throws Exception {
        JSONObject envelope = new JSONObject(result);
        int status = envelope.getInt("status");
        String body = envelope.optString("body");
        if (status >= 200 && status < 300) return body;
        String message = "HTTP " + status;
        if (body.startsWith("{")) {
            try { message = new JSONObject(body).optString("error", message); }
            catch (JSONException ignored) { /* 错误响应的正文无法解析时仍保留 HTTP 状态。 */ }
        }
        throw new Failure(status, message);
    }
}
