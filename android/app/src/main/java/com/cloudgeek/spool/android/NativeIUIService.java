package com.cloudgeek.spool.android;

import android.app.Service;
import android.content.Intent;
import android.os.Binder;
import android.os.IBinder;
import android.os.Parcel;
import android.os.RemoteException;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.nio.ByteBuffer;
import java.nio.charset.CharacterCodingException;
import java.nio.charset.CodingErrorAction;
import java.nio.charset.StandardCharsets;
import java.util.Arrays;
import java.util.HashSet;
import java.util.Iterator;
import java.util.Set;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import org.json.JSONException;
import org.json.JSONObject;

/** 单连接隔离服务；执行与终止使用不同线程，模型只跨越有界 JSON 边界。 */
public class NativeIUIService extends Service {
    static final String DESCRIPTOR = "com.cloudgeek.spool.android.NativeIUIService";
    static final int CONNECT = IBinder.FIRST_CALL_TRANSACTION, FRAME = CONNECT + 1, TERMINATE = CONNECT + 2;
    static final int FRAME_BYTES = 48 * 1024, MAX_MESSAGE = 640 * 1024, MAX_RUNTIME = 8 * 1024 * 1024;
    private static final int MAX_PARCEL = FRAME_BYTES + 2048;
    private static final long MAX_SAFE_INTEGER = 9007199254740991L;
    private final Object connectionLock = new Object();
    private ExecutorService worker;
    private Engine engine;
    private IBinder callback;
    private long epoch, incomingId, outgoingId, lastRequestId;
    private int ownerUid = -1;
    private boolean closed, requestQueued;
    private long executingRequestId;
    private JSONObject coreDone;
    private ByteArrayOutputStream partial;
    private long partialId;
    private int nextFrame, frameCount, totalBytes;
    private final IBinder.DeathRecipient callbackDied = this::terminateProcess;

    interface Engine extends AutoCloseable {
        void request(String json);
        void close();
    }
    protected ExecutorService createWorker() {
        return Executors.newSingleThreadExecutor(r -> { Thread thread = new Thread(r, "spool-iui-runtime"); thread.setDaemon(true); return thread; });
    }
    Engine createEngine(String trustedSource, NativeIUIEngine.Sink sink) {
        NativeIUIEngine nativeEngine = new NativeIUIEngine(trustedSource, sink);
        return new Engine() {
            public void request(String json) { nativeEngine.request(json); }
            public void close() { nativeEngine.close(); }
        };
    }
    String readTrustedSource() throws IOException {
        try (InputStream stream = getAssets().open("iui-native/runtime.js"); ByteArrayOutputStream bytes = new ByteArrayOutputStream()) {
            byte[] chunk = new byte[16384]; int count;
            while ((count = stream.read(chunk)) != -1) {
                if (bytes.size() + count > MAX_RUNTIME) throw new IOException("IUI runtime asset limit");
                bytes.write(chunk, 0, count);
            }
            return decode(bytes.toByteArray());
        }
    }
    /** 不能获取执行锁或向 worker 排队；硬看门狗必须能打断卡死的 native 调用。 */
    protected void terminateProcess() { android.os.Process.killProcess(android.os.Process.myPid()); }

    private final Binder control = new Binder() {
        @Override protected boolean onTransact(int code, Parcel data, Parcel reply, int flags) {
            if (code == INTERFACE_TRANSACTION) { if (reply != null) reply.writeString(DESCRIPTOR); return true; }
            if (code != CONNECT && code != FRAME && code != TERMINATE) return false;
            try {
                if (data.dataSize() > MAX_PARCEL) throw new IllegalArgumentException("IUI parcel limit");
                data.enforceInterface(DESCRIPTOR);
                long connection = data.readLong();
                if (code == TERMINATE) {
                    if (data.dataAvail() != 0) throw new IllegalArgumentException("IUI trailing termination data");
                    boolean allowed;
                    synchronized (connectionLock) { allowed = !closed && callback != null && connection == epoch && ownerUid == Binder.getCallingUid(); }
                    if (allowed) terminateProcess();
                    return true;
                }
                if (code == CONNECT) {
                    IBinder client = data.readStrongBinder();
                    if (data.dataAvail() != 0 || connection <= 0 || client == null) throw new IllegalArgumentException("IUI connection identity");
                    connect(connection, client, Binder.getCallingUid());
                    return true;
                }
                long id = data.readLong(); int index = data.readInt(), count = data.readInt(), size = data.readInt();
                byte[] chunk = data.createByteArray();
                if (data.dataAvail() != 0) throw new IllegalArgumentException("IUI trailing frame data");
                frame(connection, Binder.getCallingUid(), id, index, count, size, chunk);
            } catch (RuntimeException invalid) {
                // 无法安全归属的畸形 IPC 不进入引擎，也不泄露 guest 文本或本地路径。
                protocolFailure();
            }
            return true;
        }
    };

    @Override public void onCreate() { super.onCreate(); worker = createWorker(); }
    @Override public IBinder onBind(Intent intent) { return control; }
    @Override public boolean onUnbind(Intent intent) { terminateProcess(); return false; }

    private void connect(long connection, IBinder client, int uid) {
        synchronized (connectionLock) {
            if (closed || callback != null) return;
            try { client.linkToDeath(callbackDied, 0); }
            catch (RemoteException dead) { terminateProcess(); return; }
            epoch = connection; ownerUid = uid; callback = client;
        }
        worker.execute(() -> {
            try {
                if (!current(connection)) return;
                engine = createEngine(readTrustedSource(), response -> engineResponse(connection, response));
                if (!current(connection)) { engine.close(); engine = null; return; }
                emit(connection, json("type", "ready").toString());
            } catch (IOException | RuntimeException | LinkageError unavailable) {
                emit(connection, json("type", "boot_error", "message", "IUI isolated runtime could not initialize").toString());
            }
        });
    }

    private void frame(long connection, int uid, long id, int index, int count, int size, byte[] chunk) {
        byte[] request;
        synchronized (connectionLock) {
            if (closed || callback == null || epoch != connection || ownerUid != uid) return;
            if (chunk == null || size <= 0 || size > MAX_MESSAGE || count != (size + FRAME_BYTES - 1) / FRAME_BYTES
                    || index < 0 || index >= count || chunk.length != Math.min(FRAME_BYTES, size - index * FRAME_BYTES)) throw new IllegalArgumentException("IUI frame limit");
            if (index == 0) {
                if (partial != null || requestQueued || id <= incomingId) throw new IllegalArgumentException("IUI frame sequence");
                partial = new ByteArrayOutputStream(size); partialId = id; frameCount = count; totalBytes = size; nextFrame = 0;
            }
            if (partial == null || partialId != id || frameCount != count || totalBytes != size || nextFrame != index) throw new IllegalArgumentException("IUI frame identity");
            partial.write(chunk, 0, chunk.length); nextFrame++;
            if (nextFrame != frameCount) return;
            request = partial.toByteArray(); partial = null; incomingId = id; requestQueued = true;
        }
        worker.execute(() -> execute(connection, request));
    }

    private void execute(long connection, byte[] bytes) {
        long requestId = -1; boolean ok = false; JSONObject parsed = null;
        try {
            if (!current(connection)) return;
            String request = decode(bytes); validateDepth(request, 32);
            parsed = new JSONObject(request);
            long validatedId = validateRequest(parsed);
            if (validatedId <= lastRequestId) throw new IllegalArgumentException("IUI stale request");
            requestId = validatedId; lastRequestId = requestId;
            if (engine == null) throw new IllegalStateException("IUI engine unavailable");
            executingRequestId = requestId; coreDone = null;
            engine.request(request); ok = coreDone == null || coreDone.optBoolean("ok");
        } catch (CharacterCodingException | JSONException | RuntimeException failure) {
            if (requestId <= 0) { protocolFailure(); return; }
            if (parsed != null && !parsed.optString("type").equals("disposeScope")) {
                JSONObject error = json("type", "error", "requestId", requestId, "scopeId", parsed.optString("scopeId"),
                        "blockId", parsed.optString("blockId"), "instanceId", parsed.optString("instanceId"),
                        "phase", parsed.optString("type").equals("event") ? "event" : "compile",
                        "message", "IUI trusted runtime request failed", "hard", true);
                if (parsed.optString("type").equals("event")) put(error, "ackSeq", parsed.optLong("eventSeq"));
                emit(connection, error.toString());
            }
        } finally {
            // 先释放接收闸门，再回 done；宿主接到 done 即可发送下一条请求。
            JSONObject terminal = coreDone; executingRequestId = 0; coreDone = null;
            synchronized (connectionLock) { requestQueued = false; }
            if (requestId > 0 && current(connection)) {
                JSONObject done = json("type", "done", "requestId", requestId, "ok", ok);
                if (!ok) put(done, "message", terminal != null && terminal.opt("message") instanceof String ? terminal.optString("message") : "IUI request failed");
                emit(connection, done.toString());
            }
        }
    }

    private void engineResponse(long connection, String json) {
        if (json == null || json.getBytes(StandardCharsets.UTF_8).length > MAX_MESSAGE) throw new IllegalArgumentException("IUI engine response limit");
        validateDepth(json, 96);
        try {
            JSONObject response = new JSONObject(json);
            if (response.optString("type").equals("done")) {
                if (executingRequestId <= 0 || integer(response.opt("requestId"), true) != executingRequestId
                        || !(response.opt("ok") instanceof Boolean) || coreDone != null) throw new IllegalArgumentException("IUI terminal identity");
                if (response.has("message") && (!(response.opt("message") instanceof String) || response.optString("message").getBytes(StandardCharsets.UTF_8).length > 8192)) throw new IllegalArgumentException("IUI terminal message limit");
                coreDone = response; return;
            }
        } catch (JSONException invalid) { throw new IllegalArgumentException(invalid); }
        emit(connection, json);
    }

    private void emit(long connection, String json) {
        if (json == null) throw new IllegalArgumentException("IUI empty response");
        byte[] bytes = json.getBytes(StandardCharsets.UTF_8);
        if (bytes.length == 0 || bytes.length > MAX_MESSAGE) throw new IllegalArgumentException("IUI response limit");
        IBinder client; long id;
        synchronized (connectionLock) {
            if (closed || epoch != connection || callback == null) return;
            client = callback; id = ++outgoingId;
        }
        int count = (bytes.length + FRAME_BYTES - 1) / FRAME_BYTES;
        for (int index = 0; index < count; index++) {
            Parcel parcel = Parcel.obtain();
            try {
                parcel.writeInterfaceToken(DESCRIPTOR); parcel.writeLong(connection); parcel.writeLong(id);
                parcel.writeInt(index); parcel.writeInt(count); parcel.writeInt(bytes.length);
                parcel.writeByteArray(Arrays.copyOfRange(bytes, index * FRAME_BYTES, Math.min(bytes.length, (index + 1) * FRAME_BYTES)));
                if (!client.transact(CONNECT, parcel, null, IBinder.FLAG_ONEWAY)) { terminateProcess(); return; }
            } catch (RemoteException dead) { terminateProcess(); return; }
            finally { parcel.recycle(); }
        }
    }
    private boolean current(long connection) { synchronized (connectionLock) { return !closed && callback != null && epoch == connection; } }
    private void protocolFailure() { terminateProcess(); }

    @Override public void onDestroy() {
        synchronized (connectionLock) {
            closed = true; partial = null;
            if (callback != null) callback.unlinkToDeath(callbackDied, 0);
            callback = null;
        }
        ExecutorService executor = worker;
        if (executor != null) {
            executor.execute(() -> { if (engine != null) { engine.close(); engine = null; } });
            executor.shutdown();
        }
        super.onDestroy();
    }

    private static String decode(byte[] bytes) throws CharacterCodingException {
        return StandardCharsets.UTF_8.newDecoder().onMalformedInput(CodingErrorAction.REPORT)
                .onUnmappableCharacter(CodingErrorAction.REPORT).decode(ByteBuffer.wrap(bytes)).toString();
    }
    private static void validateDepth(String json, int limit) {
        int depth = 0; boolean quoted = false, escaped = false;
        for (int index = 0; index < json.length(); index++) {
            char ch = json.charAt(index);
            if (quoted) {
                if (escaped) escaped = false;
                else if (ch == '\\') escaped = true;
                else if (ch == '"') quoted = false;
            } else if (ch == '"') quoted = true;
            else if (ch == '{' || ch == '[') { if (++depth > limit) throw new IllegalArgumentException("IUI JSON depth limit"); }
            else if (ch == '}' || ch == ']') { if (--depth < 0) throw new IllegalArgumentException("IUI JSON nesting"); }
        }
        if (quoted || depth != 0) throw new IllegalArgumentException("IUI incomplete JSON");
    }
    private static long validateRequest(JSONObject request) {
        String type = request.optString("type");
        Set<String> allowed = new HashSet<>(Arrays.asList("type", "requestId", "scopeId"));
        long requestId = integer(request.opt("requestId"), true);
        requireId(request.opt("scopeId"));
        if (!type.equals("disposeScope")) {
            allowed.addAll(Arrays.asList("blockId", "instanceId"));
            requireId(request.opt("blockId")); requireId(request.opt("instanceId"));
        }
        switch (type) {
            case "mount": case "update":
                allowed.addAll(Arrays.asList("source", "pending", "revision", "initialValues", "initialDefaults"));
                if (!(request.opt("source") instanceof String) || request.optString("source").getBytes(StandardCharsets.UTF_8).length > 64 * 1024
                        || !(request.opt("pending") instanceof Boolean)) throw new IllegalArgumentException("IUI source limit");
                integer(request.opt("revision"), false);
                snapshots(request, "initialValues", "initialDefaults", false); break;
            case "event":
                allowed.addAll(Arrays.asList("handlerId", "eventSeq", "args")); requireId(request.opt("handlerId")); integer(request.opt("eventSeq"), true);
                if (!(request.opt("args") instanceof org.json.JSONArray) || NativeIUIJson.bytes(request.opt("args")) > 16 * 1024) throw new IllegalArgumentException("IUI argument limit");
                validateValue(request.opt("args"), 0); break;
            case "restoreScope": allowed.addAll(Arrays.asList("values", "defaults")); snapshots(request, "values", "defaults", true); break;
            case "unmount": case "disposeScope": break;
            default: throw new IllegalArgumentException("IUI unknown request");
        }
        for (Iterator<String> keys = request.keys(); keys.hasNext();) if (!allowed.contains(keys.next())) throw new IllegalArgumentException("IUI unknown request field");
        return requestId;
    }
    private static void snapshots(JSONObject request, String valuesName, String defaultsName, boolean required) {
        if (required && !request.has(valuesName)) throw new IllegalArgumentException("IUI values missing");
        JSONObject values = request.has(valuesName) ? request.optJSONObject(valuesName) : new JSONObject();
        JSONObject defaults = request.has(defaultsName) ? request.optJSONObject(defaultsName) : new JSONObject();
        if (values == null || defaults == null) throw new IllegalArgumentException("IUI invalid snapshot");
        Set<String> keys = new HashSet<>();
        for (JSONObject state : Arrays.asList(values, defaults)) {
            if (state.length() > 64) throw new IllegalArgumentException("IUI state key limit");
            for (Iterator<String> iterator = state.keys(); iterator.hasNext();) {
                String key = iterator.next(); keys.add(key);
                if (key.isEmpty() || key.length() > 128 || forbidden(key)) throw new IllegalArgumentException("IUI invalid state key");
                Object value = state.opt(key); validateValue(value, 0);
                if (NativeIUIJson.bytes(value) > 64 * 1024) throw new IllegalArgumentException("IUI state value limit");
            }
        }
        if (keys.size() > 64 || NativeIUIJson.bytes(values) + NativeIUIJson.bytes(defaults) > 256 * 1024) throw new IllegalArgumentException("IUI scope snapshot limit");
    }
    private static boolean forbidden(String key) { return key.equals("__proto__") || key.equals("constructor") || key.equals("prototype"); }
    private static void validateValue(Object value, int depth) {
        if (depth > 16) throw new IllegalArgumentException("IUI value depth limit");
        if (value == null || value == JSONObject.NULL || value instanceof String || value instanceof Boolean) return;
        if (value instanceof Number) { if (!Double.isFinite(((Number) value).doubleValue())) throw new IllegalArgumentException("IUI nonfinite value"); return; }
        if (value instanceof org.json.JSONArray) {
            org.json.JSONArray array = (org.json.JSONArray) value; for (int index = 0; index < array.length(); index++) validateValue(array.opt(index), depth + 1); return;
        }
        if (value instanceof JSONObject) {
            JSONObject object = (JSONObject) value;
            for (Iterator<String> keys = object.keys(); keys.hasNext();) { String key = keys.next(); if (forbidden(key)) throw new IllegalArgumentException("IUI forbidden value key"); validateValue(object.opt(key), depth + 1); }
            return;
        }
        throw new IllegalArgumentException("IUI unsupported value");
    }
    private static void requireId(Object value) {
        if (!(value instanceof String) || ((String) value).isEmpty() || ((String) value).length() > 512 || ((String) value).indexOf('\0') >= 0) throw new IllegalArgumentException("IUI invalid identity");
    }
    private static long integer(Object value, boolean positive) {
        if (!(value instanceof Number)) throw new IllegalArgumentException("IUI invalid sequence");
        double number = ((Number) value).doubleValue();
        if (!Double.isFinite(number) || number < (positive ? 1 : 0) || number > MAX_SAFE_INTEGER || Math.floor(number) != number) throw new IllegalArgumentException("IUI invalid sequence");
        return ((Number) value).longValue();
    }
    private static JSONObject json(Object... pairs) { JSONObject result = new JSONObject(); for (int index = 0; index < pairs.length; index += 2) put(result, (String) pairs[index], pairs[index + 1]); return result; }
    private static void put(JSONObject object, String key, Object value) { try { object.put(key, value); } catch (JSONException invalid) { throw new IllegalArgumentException(invalid); } }
}
