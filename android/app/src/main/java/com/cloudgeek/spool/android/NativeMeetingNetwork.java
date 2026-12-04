package com.cloudgeek.spool.android;

import java.io.File;
import java.io.FileInputStream;
import java.io.FileNotFoundException;
import java.io.FileOutputStream;
import java.io.IOException;
import java.nio.file.Files;
import java.util.Arrays;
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
