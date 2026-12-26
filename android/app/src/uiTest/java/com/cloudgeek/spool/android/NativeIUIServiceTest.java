package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.content.Intent;
import android.os.Binder;
import android.os.IBinder;
import android.os.Parcel;
import android.os.RemoteException;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.concurrent.AbstractExecutorService;
import java.util.concurrent.TimeUnit;
import org.json.JSONException;
import org.json.JSONObject;
import org.junit.After;
import org.junit.Before;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.android.controller.ServiceController;
import org.robolectric.annotation.Config;

/** 使用真实 Binder 帧与可控执行器，验证控制通道不依赖卡住的执行队列。 */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = 35)
public class NativeIUIServiceTest {
    static final class ManualExecutor extends AbstractExecutorService {
        final List<Runnable> pending = new ArrayList<>();
        boolean shutdown;
        public void execute(Runnable task) { pending.add(task); }
        void runOne() { pending.remove(0).run(); }
        public void shutdown() { shutdown = true; }
        public List<Runnable> shutdownNow() { shutdown = true; List<Runnable> tasks = new ArrayList<>(pending); pending.clear(); return tasks; }
        public boolean isShutdown() { return shutdown; }
        public boolean isTerminated() { return shutdown && pending.isEmpty(); }
        public boolean awaitTermination(long timeout, TimeUnit unit) { return isTerminated(); }
    }
    public static class FakeService extends NativeIUIService {
        final ManualExecutor tasks = new ManualExecutor();
        final List<String> requests = new ArrayList<>();
        NativeIUIEngine.Sink sink;
        int terminated, engineCreated, engineClosed;
        boolean failRequest, failBoot;
        JSONObject terminal;
        Runnable beforeReturn;
        @Override protected java.util.concurrent.ExecutorService createWorker() { return tasks; }
        @Override String readTrustedSource() throws IOException { if (failBoot) throw new IOException("private asset path"); return "trusted fixture"; }
        @Override Engine createEngine(String trustedSource, NativeIUIEngine.Sink sink) {
            assertEquals("trusted fixture", trustedSource); this.sink = sink; engineCreated++;
            return new Engine() {
                public void request(String json) {
                    if (failRequest) throw new IllegalStateException("private engine detail"); requests.add(json);
                    if (terminal != null) sink.emit(terminal.toString());
                    if (beforeReturn != null) beforeReturn.run();
                }
                public void close() { engineClosed++; }
            };
        }
        @Override protected void terminateProcess() { terminated++; }
    }
    private static class Client extends Binder {
        final List<JSONObject> messages = new ArrayList<>();
        final List<Integer> frameSizes = new ArrayList<>();
        ByteArrayOutputStream partial;
        long epoch, id;
        int next;
        @Override protected boolean onTransact(int code, Parcel data, Parcel reply, int flags) {
            assertEquals(NativeIUIService.CONNECT, code); data.enforceInterface(NativeIUIService.DESCRIPTOR);
            long connection = data.readLong(), messageId = data.readLong();
            int index = data.readInt(), count = data.readInt(), size = data.readInt(); byte[] bytes = data.createByteArray();
            if (index == 0) { partial = new ByteArrayOutputStream(); epoch = connection; id = messageId; next = 0; }
            assertEquals(epoch, connection); assertEquals(id, messageId); assertEquals(next++, index); assertTrue(bytes.length <= NativeIUIService.FRAME_BYTES);
            partial.write(bytes, 0, bytes.length); frameSizes.add(bytes.length);
            if (index + 1 == count) {
                assertEquals(size, partial.size());
                try { messages.add(new JSONObject(new String(partial.toByteArray(), StandardCharsets.UTF_8))); }
                catch (JSONException invalid) { throw new AssertionError(invalid); }
                partial = null;
            }
            return true;
        }
    }
    private ServiceController<FakeService> controller;
    private FakeService service;
    private IBinder binder;
    private Client client;
    private long frameId;
    private static final long EPOCH = 17;

    @Before public void start() {
        controller = Robolectric.buildService(FakeService.class).create(); service = controller.get(); binder = service.onBind(new Intent()); client = new Client();
    }
    @After public void stop() {
        controller.destroy(); while (!service.tasks.pending.isEmpty()) service.tasks.runOne();
    }
    private void connect() { connect(EPOCH, client); }
    private void connect(long epoch, IBinder callback) {
        transact(NativeIUIService.CONNECT, parcel -> { parcel.writeLong(epoch); parcel.writeStrongBinder(callback); });
    }
    private interface ParcelWriter { void write(Parcel parcel); }
    private void transact(int code, ParcelWriter writer) {
        Parcel parcel = Parcel.obtain();
        try { parcel.writeInterfaceToken(NativeIUIService.DESCRIPTOR); writer.write(parcel); assertTrue(binder.transact(code, parcel, null, IBinder.FLAG_ONEWAY)); }
        catch (RemoteException invalid) { throw new AssertionError(invalid); }
        finally { parcel.recycle(); }
    }
    private void send(JSONObject request) { send(request.toString().getBytes(StandardCharsets.UTF_8), EPOCH); }
    private void send(byte[] bytes, long epoch) {
        long id = ++frameId; int count = (bytes.length + NativeIUIService.FRAME_BYTES - 1) / NativeIUIService.FRAME_BYTES;
        for (int index = 0; index < count; index++) {
            int at = index;
            transact(NativeIUIService.FRAME, parcel -> {
                parcel.writeLong(epoch); parcel.writeLong(id); parcel.writeInt(at); parcel.writeInt(count); parcel.writeInt(bytes.length);
                parcel.writeByteArray(Arrays.copyOfRange(bytes, at * NativeIUIService.FRAME_BYTES, Math.min(bytes.length, (at + 1) * NativeIUIService.FRAME_BYTES)));
            });
        }
    }
    private static JSONObject mount(long id) { return json("type", "mount", "requestId", id, "scopeId", "scope", "blockId", "block", "instanceId", "instance", "source", "source", "pending", false, "revision", 1); }
    private JSONObject last() { return client.messages.get(client.messages.size() - 1); }

    @Test public void bindingIsLazyAndBootRunsOnSingleWorkerBeforeReady() {
        assertEquals(0, service.engineCreated); assertTrue(client.messages.isEmpty());
        connect(); assertEquals(1, service.tasks.pending.size()); assertEquals(0, service.engineCreated);
        service.tasks.runOne(); assertEquals(1, service.engineCreated); assertEquals("ready", last().optString("type")); assertEquals(EPOCH, client.epoch);
        Client other = new Client(); connect(EPOCH + 1, other); assertTrue(service.tasks.pending.isEmpty()); assertTrue(other.messages.isEmpty());
    }

    @Test public void terminateBypassesWorkerDuringBootAndRejectsWrongEpoch() {
        connect(); assertEquals(1, service.tasks.pending.size());
        transact(NativeIUIService.TERMINATE, parcel -> parcel.writeLong(EPOCH + 1)); assertEquals(0, service.terminated);
        transact(NativeIUIService.TERMINATE, parcel -> parcel.writeLong(EPOCH)); assertEquals(1, service.terminated);
        assertEquals(0, service.engineCreated); assertEquals(1, service.tasks.pending.size());
    }

    @Test public void terminateBypassesQueuedExecutionAndDoesNotCallEngineCloseFirst() {
        connect(); service.tasks.runOne(); send(mount(1)); assertEquals(1, service.tasks.pending.size());
        transact(NativeIUIService.TERMINATE, parcel -> parcel.writeLong(EPOCH));
        assertEquals(1, service.terminated); assertEquals(0, service.engineClosed); assertTrue(service.requests.isEmpty());
    }

    @Test public void framedSourceAndSnapshotExecuteOnceThenEmitDone() {
        connect(); service.tasks.runOne(); JSONObject request = mount(1);
        put(request, "source", "x".repeat(60 * 1024)); put(request, "initialValues", json("v", "y".repeat(60 * 1024))); put(request, "initialDefaults", json("v", "initial"));
        send(request); assertEquals(1, service.tasks.pending.size()); assertTrue(service.requests.isEmpty());
        service.tasks.runOne(); assertEquals(1, service.requests.size()); assertEquals(request.toString(), service.requests.get(0));
        assertEquals("done", last().optString("type")); assertTrue(last().optBoolean("ok")); assertEquals(1, last().optLong("requestId"));
        send(json("type", "disposeScope", "scopeId", "scope", "requestId", 2)); service.tasks.runOne(); assertEquals(2, service.requests.size());
    }

    @Test public void restoredSlashHeavySnapshotsAndEventArgumentsUseSharedQuotas() {
        connect(); service.tasks.runOne();
        String stateBoundary = "/".repeat(64 * 1024 - 2);
        JSONObject request = mount(1); put(request, "initialValues", json("path", stateBoundary)); put(request, "initialDefaults", json("path", stateBoundary));
        send(request); service.tasks.runOne(); assertEquals(0, service.terminated); assertEquals(1, service.requests.size());
        String argumentBoundary = "/".repeat(16 * 1024 - 4);
        request = json("type", "event", "requestId", 2, "scopeId", "scope", "blockId", "block", "instanceId", "instance",
                "handlerId", "g1:r1:h1", "eventSeq", 1, "args", new org.json.JSONArray().put(argumentBoundary));
        send(request); service.tasks.runOne(); assertEquals(0, service.terminated); assertEquals(2, service.requests.size());
        put(request, "requestId", 3); put(request, "args", new org.json.JSONArray().put(argumentBoundary + "/"));
        send(request); service.tasks.runOne(); assertEquals(1, service.terminated); assertEquals(2, service.requests.size());
        request = mount(4); put(request, "initialValues", json("path", stateBoundary + "/"));
        send(request); service.tasks.runOne(); assertEquals(2, service.terminated); assertEquals(2, service.requests.size());
    }

    @Test public void decodedSourceAndRestoredSnapshotsPreserveLoneSurrogates() throws JSONException {
        connect(); service.tasks.runOne();
        String text = "\ud800/\\ud800\udc00\ud83d\ude00";
        JSONObject request = mount(1); put(request, "source", text); put(request, "initialValues", json(text, text)); put(request, "initialDefaults", json(text, text));
        send(NativeIUIJson.encode(request), EPOCH); service.tasks.runOne();
        assertEquals(0, service.terminated); assertEquals(1, service.requests.size());
        JSONObject decoded = new JSONObject(service.requests.get(0)); assertEquals(text, decoded.getString("source"));
        assertEquals(text, decoded.getJSONObject("initialValues").getString(text));
        assertEquals(text, decoded.getJSONObject("initialDefaults").getString(text));
    }

    @Test public void restoredLoneSurrogatesAreChargedAsJsonUnicodeEscapes() {
        connect(); service.tasks.runOne(); String boundary = "\ud800".repeat((64 * 1024 - 2) / 6);
        JSONObject request = mount(1); put(request, "initialValues", json("v", boundary));
        send(NativeIUIJson.encode(request), EPOCH); service.tasks.runOne(); assertEquals(0, service.terminated); assertEquals(1, service.requests.size());
        request = mount(2); put(request, "initialDefaults", json("v", boundary + "\ud800"));
        send(NativeIUIJson.encode(request), EPOCH); service.tasks.runOne(); assertEquals(1, service.terminated); assertEquals(1, service.requests.size());
    }

    @Test public void engineResponsesUseBoundedFramesWithoutChangingPayload() {
        connect(); service.tasks.runOne(); JSONObject render = json("type", "render", "tree", "unicode测试".repeat(15000));
        service.sink.emit(render.toString()); assertEquals(render.toString(), last().toString());
        assertTrue(client.frameSizes.size() > 2); assertTrue(client.frameSizes.stream().allMatch(size -> size <= NativeIUIService.FRAME_BYTES));
    }

    @Test public void staleEpochDoesNotAllocateOrReachEngine() {
        connect(); service.tasks.runOne(); send(mount(1).toString().getBytes(StandardCharsets.UTF_8), EPOCH - 1);
        assertTrue(service.tasks.pending.isEmpty()); assertTrue(service.requests.isEmpty()); assertEquals(0, service.terminated);
    }

    @Test public void incompleteOrOversizedFramesNeverReachWorker() {
        connect(); service.tasks.runOne();
        transact(NativeIUIService.FRAME, parcel -> {
            parcel.writeLong(EPOCH); parcel.writeLong(1); parcel.writeInt(1); parcel.writeInt(2); parcel.writeInt(60 * 1024); parcel.writeByteArray(new byte[12 * 1024]);
        });
        assertEquals(1, service.terminated); assertTrue(service.tasks.pending.isEmpty());
        transact(NativeIUIService.FRAME, parcel -> {
            parcel.writeLong(EPOCH); parcel.writeLong(2); parcel.writeInt(0); parcel.writeInt(15); parcel.writeInt(NativeIUIService.MAX_MESSAGE + 1); parcel.writeByteArray(new byte[1]);
        });
        assertEquals(2, service.terminated); assertTrue(service.tasks.pending.isEmpty());
    }

    @Test public void invalidUtf8AndDeepJsonTerminateBeforeEngineInvocation() {
        connect(); service.tasks.runOne(); send(new byte[] {(byte) 0xc3, 0x28}, EPOCH); service.tasks.runOne();
        assertEquals(1, service.terminated); assertTrue(service.requests.isEmpty());
        String deep = "[".repeat(1000) + "0" + "]".repeat(1000); send(deep.getBytes(StandardCharsets.UTF_8), EPOCH); service.tasks.runOne();
        assertEquals(2, service.terminated); assertTrue(service.requests.isEmpty());
    }

    @Test public void unknownFieldsAndScopeLimitsAreRejectedBeforeEngine() {
        connect(); service.tasks.runOne(); JSONObject request = mount(1); put(request, "hostCapability", "not allowed"); send(request); service.tasks.runOne();
        assertEquals(1, service.terminated); assertTrue(service.requests.isEmpty());
        request = mount(2); JSONObject values = new JSONObject(); for (int index = 0; index < 65; index++) put(values, "k" + index, index);
        put(request, "initialValues", values); send(request); service.tasks.runOne(); assertEquals(2, service.terminated); assertTrue(service.requests.isEmpty());
    }

    @Test public void noSecondRequestCanQueueBehindBlockedWorker() {
        connect(); service.tasks.runOne(); send(mount(1)); send(mount(2));
        assertEquals(1, service.tasks.pending.size()); assertEquals(1, service.terminated); assertTrue(service.requests.isEmpty());
    }

    @Test public void engineFailureIsHardErrorAndFailedDoneWithoutPrivateDetails() {
        connect(); service.tasks.runOne(); service.failRequest = true; send(mount(1)); service.tasks.runOne();
        assertEquals(3, client.messages.size()); assertEquals("error", client.messages.get(1).optString("type")); assertTrue(client.messages.get(1).optBoolean("hard"));
        assertEquals("done", last().optString("type")); assertFalse(last().optBoolean("ok")); assertFalse(client.messages.toString().contains("private engine detail"));
    }

    @Test public void unavailableRuntimeEmitsOnlyGenericBootError() {
        service.failBoot = true; connect(); service.tasks.runOne(); assertEquals("boot_error", last().optString("type")); assertFalse(last().toString().contains("private asset path")); assertEquals(0, service.engineCreated);
    }

    @Test public void coreDoneIsBufferedUntilEngineReturnsAndEmittedExactlyOnce() {
        connect(); service.tasks.runOne(); service.terminal = json("type", "done", "requestId", 1, "ok", true);
        service.beforeReturn = () -> assertEquals("ready", last().optString("type"));
        send(mount(1)); service.tasks.runOne();
        assertEquals(2, client.messages.size()); assertEquals("done", last().optString("type")); assertTrue(last().optBoolean("ok"));
        service.beforeReturn = null; service.terminal = json("type", "done", "requestId", 2, "ok", false, "message", "bounded core failure");
        send(mount(2)); service.tasks.runOne(); assertEquals(3, client.messages.size()); assertFalse(last().optBoolean("ok")); assertEquals("bounded core failure", last().optString("message"));
    }

    @Test public void coreDoneWithWrongRequestIdentityIsNotForwardedAsSuccess() {
        connect(); service.tasks.runOne(); service.terminal = json("type", "done", "requestId", 999, "ok", true);
        send(mount(1)); service.tasks.runOne();
        assertEquals("done", last().optString("type")); assertEquals(1, last().optLong("requestId")); assertFalse(last().optBoolean("ok"));
        assertTrue(client.messages.stream().noneMatch(message -> message.optLong("requestId") == 999));
    }

    private static JSONObject json(Object... pairs) { JSONObject result = new JSONObject(); for (int index = 0; index < pairs.length; index += 2) put(result, (String) pairs[index], pairs[index + 1]); return result; }
    private static void put(JSONObject object, String key, Object value) { try { object.put(key, value); } catch (JSONException invalid) { throw new AssertionError(invalid); } }
}
