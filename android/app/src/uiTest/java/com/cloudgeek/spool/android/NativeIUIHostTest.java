package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.os.Looper;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.List;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;
import org.junit.After;
import org.junit.Before;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.LooperMode;

/** 通过可控传输验证真实宿主调度，不启动 JNI、服务或真实应用数据。 */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = 35)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeIUIHostTest {
    private FakeClock clock;
    private NativeIUIHost.Broker broker;
    private NativeIUIHost host;
    private final List<NativeIUIHost> hosts = new ArrayList<>();
    private final List<FakeTransport> transports = new ArrayList<>();
    private final List<JSONObject> output = new ArrayList<>();
    private static final String HANDLER = "g1:r1:h1";

    private static final class Timer implements NativeIUIHost.Cancellation {
        final long at;
        final Runnable run;
        boolean cancelled;
        Timer(long at, Runnable run) { this.at = at; this.run = run; }
        public void cancel() { cancelled = true; }
    }
    private static final class FakeClock implements NativeIUIHost.Clock {
        long now;
        final List<Timer> timers = new ArrayList<>();
        public long now() { return now; }
        public NativeIUIHost.Cancellation after(long millis, Runnable task) { Timer timer = new Timer(now + millis, task); timers.add(timer); return timer; }
        public void close() { for (Timer timer : timers) timer.cancel(); }
        void advance(long millis) {
            long end = now + millis;
            while (true) {
                Timer next = timers.stream().filter(timer -> !timer.cancelled && timer.at <= end).min(Comparator.comparingLong(timer -> timer.at)).orElse(null);
                if (next == null) break;
                next.cancelled = true; now = next.at; next.run.run();
            }
            now = end;
        }
    }
    private static final class FakeTransport implements NativeIUIHost.Transport {
        Callback callback;
        final List<JSONObject> sent = new ArrayList<>();
        int terminations, closes;
        public void start(Callback callback) { this.callback = callback; }
        public void send(JSONObject request) { sent.add(copy(request)); }
        public void terminate() { terminations++; }
        public void close() { closes++; }
        void emit(JSONObject response) { callback.message(response); }
        JSONObject latest() { assertFalse(sent.isEmpty()); return sent.get(sent.size() - 1); }
        void ready() { emit(json("type", "ready")); }
        void done(JSONObject request) { emit(json("type", "done", "requestId", request.optLong("requestId"), "ok", true)); }
    }

    @Before public void start() {
        clock = new FakeClock();
        broker = new NativeIUIHost.Broker(() -> { FakeTransport transport = new FakeTransport(); transports.add(transport); return transport; }, clock);
        host = owner();
    }
    private NativeIUIHost owner() {
        NativeIUIHost result = new NativeIUIHost(RuntimeEnvironment.getApplication(), broker); hosts.add(result); return result;
    }
    @After public void stop() { for (NativeIUIHost owner : hosts) owner.close(); drain(); }
    private static void drain() { Shadows.shadowOf(Looper.getMainLooper()).idle(); }
    private FakeTransport transport() { return transports.get(transports.size() - 1); }
    private NativeIUIHost.Subscription subscribe(String scope, String block) { return host.subscribe(scope, block, output::add); }
    private NativeIUIHost.Subscription mount(String scope, String block) {
        NativeIUIHost.Subscription sub = subscribe(scope, block); sub.update("source " + block, false, 1);
        FakeTransport transport = transport(); if (transport.sent.isEmpty()) transport.ready();
        JSONObject request = transport.latest(); render(transport, request, new JSONObject(), new JSONObject()); transport.done(request); drain(); return sub;
    }
    private static JSONObject ref(JSONObject request, String type) {
        return json("type", type, "requestId", request.optLong("requestId"), "scopeId", request.optString("scopeId"), "blockId", request.optString("blockId"), "instanceId", request.optString("instanceId"));
    }
    private static JSONObject tree() {
        return json("type", "Input", "props", json("value", "saved", "onChange", json("__iui_handler__", HANDLER)), "children", new JSONArray());
    }
    private static void render(FakeTransport transport, JSONObject request, JSONObject values, JSONObject defaults) {
        JSONObject result = ref(request, "render");
        put(result, "revision", request.optInt("revision", 1)); put(result, "stateVersion", 1); put(result, "tree", tree());
        put(result, "scopeValues", values); put(result, "scopeDefaults", defaults); transport.emit(result);
    }
    private static void stage(FakeTransport transport, JSONObject request, String type, String phase) {
        JSONObject response = ref(request, type); put(response, "phase", phase); transport.emit(response);
    }
    private JSONObject last(String type) {
        for (int i = output.size() - 1; i >= 0; i--) if (output.get(i).optString("type").equals(type)) return output.get(i);
        throw new AssertionError("Missing response " + type);
    }

    @Test public void subscribeIsLazyAndListenerIsAlwaysPostedToMain() {
        List<Looper> threads = new ArrayList<>();
        NativeIUIHost.Subscription sub = host.subscribe("scope", "block", response -> threads.add(Looper.myLooper()));
        assertTrue(threads.isEmpty()); assertTrue(transports.isEmpty());
        drain(); assertEquals(1, threads.size()); assertSame(Looper.getMainLooper(), threads.get(0));
        sub.close(); assertTrue(transports.isEmpty());
    }

    @Test public void sharedOwnersUseOneConnectionAndOneTwelveRuntimeBudget() {
        NativeIUIHost second = owner();
        List<JSONObject> waiting = new ArrayList<>();
        List<NativeIUIHost.Subscription> subscriptions = new ArrayList<>();
        for (int index = 0; index < 12; index++) subscriptions.add(mount("same", "b" + index));
        NativeIUIHost.Subscription extra = second.subscribe("same", "other", waiting::add); extra.update("extra", false, 1); drain();
        assertEquals(1, transports.size()); assertEquals(12, transport().sent.size());
        assertEquals("waiting", waiting.get(waiting.size() - 1).optString("type"));
        assertFalse(waiting.get(waiting.size() - 1).optBoolean("hard"));
        subscriptions.get(0).close();
        JSONObject unmount = transport().latest(); assertEquals("unmount", unmount.optString("type"));
        transport().done(unmount);
        JSONObject next = transport().latest(); assertEquals("mount", next.optString("type")); assertEquals("other", next.optString("blockId"));
        assertNotEquals(transport().sent.get(0).optString("scopeId"), next.optString("scopeId"));
        host.close(); assertEquals(0, transport().terminations);
        second.close(); assertEquals(1, transport().terminations);
    }

    @Test public void stageWatchdogAttributesDependentBlockAndRestoresOnlyCommittedState() {
        NativeIUIHost.Subscription a = mount("scope", "a");
        mount("scope", "b"); mount("scope", "c");
        FakeTransport first = transport();
        JSONObject cMount = copy(first.latest());
        long sequence = a.dispatch(HANDLER, new JSONArray().put("new")); assertEquals(1, sequence);
        JSONObject event = first.latest(); assertEquals("event", event.optString("type"));
        JSONObject commit = ref(event, "commit"); put(commit, "stateVersion", 2); put(commit, "scopeValues", json("v", "confirmed")); put(commit, "scopeDefaults", json("v", "initial")); first.emit(commit);
        JSONObject dependent = ref(cMount, "started"); put(dependent, "requestId", event.optLong("requestId")); put(dependent, "phase", "render"); first.emit(dependent);
        a.dispatch(HANDLER, new JSONArray().put("never replay"));
        clock.advance(799); assertEquals(0, first.terminations);
        clock.advance(1); assertEquals(1, first.terminations); assertEquals(2, transports.size());
        FakeTransport second = transport(); second.ready();
        JSONObject recovered = second.latest();
        assertEquals("mount", recovered.optString("type"));
        assertEquals("confirmed", recovered.optJSONObject("initialValues").optString("v"));
        assertEquals("initial", recovered.optJSONObject("initialDefaults").optString("v"));
        assertEquals(-1, a.dispatch(HANDLER, new JSONArray()));
        second.done(recovered); JSONObject b = second.latest(); assertEquals("b", b.optString("blockId")); second.done(b);
        assertEquals(2, second.sent.size());
        drain();
        JSONObject fault = last("error"); assertEquals("c", fault.optString("blockId")); assertTrue(fault.optBoolean("hard"));
        assertTrue(last("notice").optLong("runtimeEpoch") > 0);
        assertTrue(output.stream().anyMatch(item -> item.optBoolean("restartNotice")));
    }

    @Test public void queuedBlocksAndColdBootDoNotUseStageDeadline() {
        NativeIUIHost.Subscription a = subscribe("scope", "a"); a.update("a", false, 1);
        NativeIUIHost.Subscription b = subscribe("scope", "b"); b.update("b", false, 1);
        clock.advance(4000); assertEquals(0, transport().terminations);
        transport().ready(); JSONObject request = transport().latest();
        clock.advance(2000); assertEquals(0, transport().terminations);
        stage(transport(), request, "started", "compile"); clock.advance(799); assertEquals(0, transport().terminations);
        stage(transport(), request, "finished", "compile"); clock.advance(801); assertEquals(0, transport().terminations);
        transport().done(request); assertEquals("b", transport().latest().optString("blockId"));
    }

    @Test public void coldBootTimeoutIsBoundedAndNotAttributedToQueuedBlock() {
        NativeIUIHost.Subscription a = subscribe("scope", "a"); a.update("a", false, 1);
        clock.advance(5000); drain();
        assertEquals(1, transport().terminations); assertEquals(1, transports.size());
        assertFalse(last("boot_error").optBoolean("retryable", true));
        assertTrue(output.stream().noneMatch(item -> item.optBoolean("hard")));
    }

    @Test public void hardFaultSurvivesResubscribeAndLatestSourceUntilExplicitRetry() {
        NativeIUIHost.Subscription a = mount("scope", "a");
        JSONObject original = copy(transport().latest());
        a.dispatch(HANDLER, new JSONArray()); JSONObject event = transport().latest();
        JSONObject error = ref(event, "error"); put(error, "phase", "event"); put(error, "message", "trusted quota"); put(error, "hard", true); put(error, "ackSeq", 1); transport().emit(error); transport().done(event);
        JSONObject unmount = transport().latest(); transport().done(unmount);
        a.close();
        NativeIUIHost.Subscription again = subscribe("scope", "a"); again.update("latest replacement", false, 2);
        int before = transport().sent.size(); assertEquals(-1, again.dispatch(HANDLER, new JSONArray()));
        drain(); assertTrue(last("error").optBoolean("hard")); assertEquals(before, transport().sent.size());
        host.retry("scope", "a"); JSONObject retry = transport().latest();
        assertEquals("mount", retry.optString("type")); assertEquals("latest replacement", retry.optString("source"));
        assertNotEquals(original.optString("instanceId"), retry.optString("instanceId"));
    }

    @Test public void rejectedAndDroppedEventsNeverBecomeSuccessfulAcks() {
        NativeIUIHost.Subscription a = mount("scope", "a");
        assertEquals(1, a.dispatch(HANDLER, new JSONArray())); JSONObject event = transport().latest();
        JSONObject error = ref(event, "error"); put(error, "phase", "event"); put(error, "message", "no write"); put(error, "ackSeq", 1); transport().emit(error); transport().done(event); drain();
        assertEquals("[1]", last("error").optJSONArray("rejectedEventSeqs").toString()); assertEquals(0, last("error").optLong("lastAckSeq"));
        assertEquals(2, a.dispatch(HANDLER, new JSONArray())); event = transport().latest();
        JSONObject ack = ref(event, "ack"); put(ack, "ackSeq", 2); transport().emit(ack); transport().done(event); drain();
        JSONObject dropped = last("notice"); assertEquals(2, dropped.optLong("lastDroppedSeq")); assertEquals("[2]", dropped.optJSONArray("droppedEventSeqs").toString()); assertEquals(0, dropped.optLong("lastAckSeq"));
        assertEquals(-1, a.dispatch("g1:r999:h1", new JSONArray()));
        assertEquals(-1, a.dispatch(HANDLER, new JSONArray().put("x".repeat(17 * 1024))));
    }

    @Test public void commitThenRenderErrorDoesNotRejectOrRollBackConfirmedValues() {
        NativeIUIHost.Subscription a = mount("scope", "a"); a.dispatch(HANDLER, new JSONArray()); JSONObject event = transport().latest();
        JSONObject commit = ref(event, "commit"); put(commit, "stateVersion", 2); put(commit, "scopeValues", json("value", 9)); put(commit, "scopeDefaults", json("value", 1)); transport().emit(commit);
        JSONObject error = ref(event, "error"); put(error, "phase", "render"); put(error, "message", "draw failed"); put(error, "ackSeq", 1); transport().emit(error); transport().done(event); drain();
        assertTrue(last("error").optBoolean("committed")); assertEquals("[]", last("error").optJSONArray("rejectedEventSeqs").toString());
        assertEquals(1, last("commit").optLong("ackSeq"));
        a.close(); JSONObject unmount = transport().latest(); transport().done(unmount);
        NativeIUIHost.Subscription again = subscribe("scope", "a"); again.update("source a", false, 1); JSONObject recovery = transport().latest();
        assertEquals(9, recovery.optJSONObject("initialValues").optInt("value")); assertEquals(1, recovery.optJSONObject("initialDefaults").optInt("value"));
    }

    @Test public void appendCandidatesRemainVisibleButClosureAndRewriteRejectOldHandlersImmediately() {
        NativeIUIHost.Subscription a = subscribe("scope", "a"); a.update("prefix", true, 1); transport().ready(); JSONObject first = transport().latest();
        a.update("prefix plus", true, 2);
        render(transport(), first, new JSONObject(), new JSONObject()); transport().done(first); drain();
        assertEquals(1, last("render").optInt("revision"));
        assertEquals(1, a.dispatch(HANDLER, new JSONArray()));
        JSONObject append = transport().latest(); assertEquals("update", append.optString("type")); assertEquals(2, append.optInt("revision"));
        render(transport(), append, new JSONObject(), new JSONObject()); transport().done(append);
        JSONObject event = transport().latest(); assertEquals("event", event.optString("type")); transport().done(event);
        a.update("prefix plus final", false, 3); assertEquals(-1, a.dispatch(HANDLER, new JSONArray()));
        JSONObject closed = transport().latest(); render(transport(), closed, new JSONObject(), new JSONObject()); transport().done(closed);
        assertTrue(a.dispatch(HANDLER, new JSONArray()) > 0); transport().done(transport().latest());
        a.update("replacement", false, 4); assertEquals(-1, a.dispatch(HANDLER, new JSONArray()));
    }

    @Test public void sameSourceClosureAcceptsTheNewRevisionAndRestoresEventDispatch() {
        NativeIUIHost.Subscription a = subscribe("scope", "a");
        assertEquals(1, a.update("complete source", true));
        transport().ready(); JSONObject first = transport().latest();
        render(transport(), first, new JSONObject(), new JSONObject()); transport().done(first); drain();
        assertEquals(2, a.update("complete source", false));
        assertEquals(-1, a.dispatch(HANDLER, new JSONArray()));
        JSONObject closed = transport().latest();
        assertEquals(first.optString("source"), closed.optString("source"));
        render(transport(), closed, new JSONObject(), new JSONObject()); transport().done(closed); drain();
        assertEquals(2, last("render").optInt("revision"));
        assertEquals(1, a.dispatch(HANDLER, new JSONArray()));
        JSONObject event = transport().latest(), result = ref(event, "render");
        put(result, "revision", 2); put(result, "stateVersion", 2); put(result, "tree", tree()); put(result, "ackSeq", 1);
        transport().emit(result); transport().done(event); drain();
        assertEquals(1, last("render").optLong("lastAckSeq"));
    }

    @Test public void replacementViewUsesTheLogicalBlocksRevisionBeforeUnmountCompletes() {
        NativeIUIHost.Subscription a = subscribe("scope", "a"); a.update("old source", false, 5);
        transport().ready(); JSONObject first = transport().latest();
        render(transport(), first, new JSONObject(), new JSONObject()); transport().done(first); drain();
        a.close(); JSONObject unmount = transport().latest();
        NativeIUIHost.Subscription again = subscribe("scope", "a");
        assertEquals(6, again.update("new source", false));
        assertEquals(-1, again.dispatch(HANDLER, new JSONArray()));
        transport().done(unmount);
        while (transport().latest().optString("type").equals("unmount")) transport().done(transport().latest());
        JSONObject remount = transport().latest();
        assertEquals("mount", remount.optString("type")); assertEquals("new source", remount.optString("source"));
        assertEquals(6, remount.optInt("revision"));
        assertEquals(2, transport().sent.stream().filter(item -> item.optString("type").equals("mount")).count());
        render(transport(), remount, new JSONObject(), new JSONObject()); transport().done(remount); drain();
        assertEquals(6, last("render").optInt("revision")); assertEquals(1, again.dispatch(HANDLER, new JSONArray()));
    }

    @Test public void sameSourceResubscribeRetainsTheAcceptedRevision() {
        NativeIUIHost.Subscription a = subscribe("scope", "a"); a.update("source", false, 5);
        transport().ready(); JSONObject first = transport().latest();
        render(transport(), first, new JSONObject(), new JSONObject()); transport().done(first); drain();
        a.close(); JSONObject unmount = transport().latest();
        NativeIUIHost.Subscription again = subscribe("scope", "a"); assertEquals(5, again.update("source", false));
        transport().done(unmount); JSONObject remount = transport().latest(); assertEquals(5, remount.optInt("revision"));
        render(transport(), remount, new JSONObject(), new JSONObject()); transport().done(remount); drain();
        assertEquals(1, again.dispatch(HANDLER, new JSONArray()));
    }

    @Test public void streamingUpdatesCoalesceForOneHundredMillisecondsWithoutCrossingEvents() {
        NativeIUIHost.Subscription a = subscribe("scope", "a"); a.update("p", true, 1); transport().ready(); JSONObject first = transport().latest(); render(transport(), first, new JSONObject(), new JSONObject()); transport().done(first);
        a.update("pr", true, 2); a.update("pre", true, 3); a.update("prefix", true, 4);
        clock.advance(99); assertEquals(1, transport().sent.size());
        a.dispatch(HANDLER, new JSONArray()); JSONObject update = transport().latest();
        assertEquals("prefix", update.optString("source")); assertEquals(4, update.optInt("revision"));
        transport().done(update); assertEquals("event", transport().latest().optString("type"));
    }

    @Test public void cancelledSourceCallbackCannotResendTheRevisionAfterAnEvent() throws Exception {
        NativeIUIHost.Subscription a = subscribe("scope", "a"); a.update("p", true, 1);
        transport().ready(); JSONObject first = transport().latest();
        render(transport(), first, new JSONObject(), new JSONObject()); transport().done(first);
        a.update("pr", true, 2);
        Timer sourceTimer = clock.timers.stream().filter(timer -> !timer.cancelled && timer.at == clock.now + 100).findFirst().orElseThrow();
        java.util.concurrent.ExecutorService executor = java.util.concurrent.Executors.newSingleThreadExecutor();
        java.util.concurrent.CountDownLatch started = new java.util.concurrent.CountDownLatch(1);
        try {
            java.util.concurrent.Future<?> expired;
            synchronized (broker) {
                // 模拟定时器已开始，但等待 dispatch 持有的 Broker 锁；cancel(false) 不能阻止它。
                expired = executor.submit(() -> { started.countDown(); sourceTimer.run.run(); });
                assertTrue(started.await(5, java.util.concurrent.TimeUnit.SECONDS));
                assertEquals(1, a.dispatch(HANDLER, new JSONArray()));
                assertTrue(sourceTimer.cancelled);
            }
            expired.get(5, java.util.concurrent.TimeUnit.SECONDS);
            JSONObject update = transport().latest(); assertEquals("update", update.optString("type"));
            assertEquals(2, update.optInt("revision")); transport().done(update);
            JSONObject event = transport().latest(); assertEquals("event", event.optString("type")); transport().done(event);
            assertEquals(3, transport().sent.size());
            assertEquals(1, transport().sent.stream().filter(item -> item.optInt("revision") == 2).count());
        } finally {
            executor.shutdownNow(); assertTrue(executor.awaitTermination(5, java.util.concurrent.TimeUnit.SECONDS));
        }
    }

    @Test public void cancelledSourceCallbackCannotFlushOrClearTheNextThrottleWindow() {
        NativeIUIHost.Subscription a = subscribe("scope", "a"); a.update("p", true, 1);
        transport().ready(); JSONObject first = transport().latest(); render(transport(), first, new JSONObject(), new JSONObject()); transport().done(first);
        a.update("pr", true, 2);
        Timer old = clock.timers.stream().filter(timer -> !timer.cancelled && timer.at == clock.now + 100).findFirst().orElseThrow();
        a.dispatch(HANDLER, new JSONArray()); JSONObject update = transport().latest();
        a.update("pre", true, 3);
        old.run.run(); transport().done(update); transport().done(transport().latest());
        assertEquals(3, transport().sent.size());
        clock.advance(99); assertEquals(3, transport().sent.size());
        clock.advance(1); assertEquals(4, transport().sent.size()); assertEquals(3, transport().latest().optInt("revision"));
    }

    @Test public void staleConnectionInstanceAndRevisionResponsesCannotMutateSnapshotsOrTree() {
        NativeIUIHost.Subscription a = mount("scope", "a"); a.update("source a append", false, 2); JSONObject update = transport().latest();
        JSONObject stale = ref(update, "render"); put(stale, "instanceId", "unknown"); put(stale, "revision", 2); put(stale, "tree", tree()); put(stale, "stateVersion", 2); put(stale, "scopeValues", json("v", "poison")); transport().emit(stale);
        JSONObject wrongRevision = ref(update, "render"); put(wrongRevision, "revision", 99); put(wrongRevision, "tree", tree()); put(wrongRevision, "stateVersion", 2); put(wrongRevision, "scopeValues", json("v", "poison")); transport().emit(wrongRevision);
        render(transport(), update, json("v", "safe"), new JSONObject()); transport().done(update); drain(); assertEquals(2, last("render").optInt("revision"));
        FakeTransport old = transport(); a.dispatch(HANDLER, new JSONArray()); JSONObject event = old.latest(); stage(old, event, "started", "event"); clock.advance(800);
        JSONObject late = ref(event, "commit"); put(late, "stateVersion", 9); put(late, "scopeValues", json("v", "poison")); old.emit(late);
        // 故障块不会自动恢复；显式重试的新连接只得到旧连接已确认的数据。
        host.retry("scope", "a"); transport().ready(); JSONObject recovered = transport().latest(); assertEquals("safe", recovered.optJSONObject("initialValues").optString("v"));
    }

    @Test public void inactiveSnapshotsEvictLruAndRestoredBlockReceivesResetNotice() {
        broker.scopeLimit = 1;
        NativeIUIHost.Subscription a = mount("one", "a");
        // 声明初值也属于快照，不能因当前值为空被忘记。
        a.dispatch(HANDLER, new JSONArray()); JSONObject event = transport().latest();
        JSONObject commit = ref(event, "commit"); put(commit, "stateVersion", 2); put(commit, "scopeValues", json("v", 2)); put(commit, "scopeDefaults", json("v", 1)); transport().emit(commit); transport().done(event);
        a.close(); transport().done(transport().latest());
        NativeIUIHost.Subscription b = mount("two", "b");
        if (transport().latest().optString("type").equals("disposeScope")) transport().done(transport().latest());
        b.close(); transport().done(transport().latest());
        output.clear(); NativeIUIHost.Subscription again = subscribe("one", "a"); again.update("source a", false, 1); drain();
        assertTrue(output.stream().anyMatch(item -> item.optBoolean("stateResetNotice")));
        JSONObject reset = transport().latest(); assertFalse(reset.has("initialValues")); assertFalse(reset.has("initialDefaults"));
    }

    @Test public void restartLimitIsGlobalAcrossOwnersAndDoesNotAllowRetryBypass() {
        NativeIUIHost second = owner(); mount("scope", "a");
        NativeIUIHost.Subscription b = second.subscribe("scope", "b", output::add); b.update("b", false, 1); JSONObject mount = transport().latest(); render(transport(), mount, new JSONObject(), new JSONObject()); transport().done(mount);
        for (int index = 0; index < 3; index++) {
            FakeTransport current = transport(); current.callback.failed("isolated process died");
            if (index < 2) {
                transport().ready();
                JSONObject first = transport().latest(); render(transport(), first, new JSONObject(), new JSONObject()); transport().done(first);
                JSONObject next = transport().latest(); if (next != first) { render(transport(), next, new JSONObject(), new JSONObject()); transport().done(next); }
            }
        }
        drain(); assertEquals(3, transports.size()); assertFalse(last("boot_error").optBoolean("retryable", true));
        host.retry("scope", "a"); assertEquals(3, transports.size()); assertEquals(-1, b.dispatch(HANDLER, new JSONArray()));
    }

    @Test public void ownerCloseCannotDisposeAnotherOwnersSameLogicalScope() {
        NativeIUIHost second = owner(); NativeIUIHost.Subscription a = mount("scope", "a");
        NativeIUIHost.Subscription b = second.subscribe("scope", "a", output::add); b.update("other owner", false, 1); JSONObject request = transport().latest(); render(transport(), request, new JSONObject(), new JSONObject()); transport().done(request);
        host.disposeScope("scope"); JSONObject dispose = transport().latest(); assertEquals("disposeScope", dispose.optString("type")); transport().done(dispose);
        assertTrue(b.dispatch(HANDLER, new JSONArray()) > 0); assertEquals(-1, a.dispatch(HANDLER, new JSONArray())); assertEquals(0, transport().terminations);
    }

    @Test public void rapidResubscribeInvalidatesOldHandlerAndEpochFeedbackSequences() {
        NativeIUIHost.Subscription a = mount("scope", "a");
        a.dispatch(HANDLER, new JSONArray()); JSONObject event = transport().latest();
        JSONObject error = ref(event, "error"); put(error, "phase", "event"); put(error, "message", "rejected"); put(error, "ackSeq", 1); transport().emit(error); transport().done(event); drain();
        long previousEpoch = last("error").optLong("runtimeEpoch");
        a.close(); JSONObject unmount = transport().latest();
        NativeIUIHost.Subscription again = subscribe("scope", "a");
        assertEquals(-1, again.dispatch(HANDLER, new JSONArray()));
        transport().done(unmount); JSONObject mount = transport().latest(); render(transport(), mount, new JSONObject(), new JSONObject()); transport().done(mount); drain();
        assertTrue(last("render").optLong("runtimeEpoch") > previousEpoch);
        assertEquals("[]", last("render").optJSONArray("rejectedEventSeqs").toString());
        assertEquals("[]", last("render").optJSONArray("droppedEventSeqs").toString());
        assertEquals(1, again.dispatch(HANDLER, new JSONArray()));
    }

    @Test public void continuousTokensDoNotExtendTheFirstThrottleWindow() {
        NativeIUIHost.Subscription a = subscribe("scope", "a"); a.update("p", true, 1); transport().ready(); JSONObject request = transport().latest(); render(transport(), request, new JSONObject(), new JSONObject()); transport().done(request);
        a.update("pr", true, 2); clock.advance(40); a.update("pre", true, 3); clock.advance(40); a.update("pref", true, 4);
        clock.advance(19); assertEquals(1, transport().sent.size());
        clock.advance(1); assertEquals(2, transport().sent.size()); assertEquals("pref", transport().latest().optString("source"));
    }

    @Test public void postedOldTreeAndOldEpochCannotReachListenerAfterRewrite() {
        NativeIUIHost.Subscription a = subscribe("scope", "a"); a.update("original", true, 1); transport().ready(); JSONObject original = transport().latest();
        render(transport(), original, new JSONObject(), new JSONObject()); transport().done(original);
        // 不推进主 Looper，先切换逻辑实例；已排队旧树必须被宿主抛弃。
        a.update("replacement", false, 2); drain();
        assertTrue(output.stream().noneMatch(item -> item.optString("type").equals("render")));
        assertEquals(-1, a.dispatch(HANDLER, new JSONArray()));
    }

    @Test public void scopeKeyQuotaAcceptsSixtyFourAndRejectsSixtyFiveAtomically() {
        NativeIUIHost.Subscription a = mount("scope", "a");
        JSONObject accepted = new JSONObject(); for (int index = 0; index < 64; index++) put(accepted, "k" + index, index);
        a.dispatch(HANDLER, new JSONArray()); JSONObject event = transport().latest(); commit(transport(), event, accepted, new JSONObject()); transport().done(event);
        a.dispatch(HANDLER, new JSONArray()); event = transport().latest(); JSONObject rejected = copy(accepted); put(rejected, "extra", true);
        commit(transport(), event, rejected, new JSONObject()); transport().done(event);
        JSONObject restore = transport().latest(); assertEquals("restoreScope", restore.optString("type")); assertEquals(64, restore.optJSONObject("values").length()); assertFalse(restore.optJSONObject("values").has("extra"));
    }

    @Test public void valueAndCombinedSnapshotQuotasRetainLastConfirmedValues() {
        NativeIUIHost.Subscription a = mount("scope", "a");
        String boundary = "x".repeat(64 * 1024 - 2);
        a.dispatch(HANDLER, new JSONArray()); JSONObject event = transport().latest(); commit(transport(), event, json("v", boundary), json("v", "initial")); transport().done(event);
        a.dispatch(HANDLER, new JSONArray()); event = transport().latest(); commit(transport(), event, json("v", boundary + "x"), json("v", "poison")); transport().done(event);
        JSONObject restore = transport().latest(); assertEquals("restoreScope", restore.optString("type")); assertEquals(boundary, restore.optJSONObject("values").optString("v")); assertEquals("initial", restore.optJSONObject("defaults").optString("v"));
        transport().done(restore);
        host.retry("scope", "a"); JSONObject retry = transport().latest(); render(transport(), retry, json("v", "safe"), json("v", "initial")); transport().done(retry);
        a.dispatch(HANDLER, new JSONArray()); event = transport().latest();
        JSONObject large = new JSONObject(); for (int index = 0; index < 3; index++) put(large, "k" + index, "x".repeat(50 * 1024));
        commit(transport(), event, large, large); transport().done(event);
        restore = transport().latest(); assertEquals("restoreScope", restore.optString("type")); assertEquals("safe", restore.optJSONObject("values").optString("v"));
    }

    @Test public void slashHeavyStateUsesSharedJsonQuotasAndRestoresTheExactValue() {
        NativeIUIHost.Subscription a = mount("scope", "a");
        String boundary = "/".repeat(64 * 1024 - 2);
        assertEquals(1, a.dispatch(HANDLER, new JSONArray())); JSONObject event = transport().latest();
        commit(transport(), event, json("path", boundary), json("path", boundary)); transport().done(event); drain();
        assertEquals(1, last("commit").optLong("ackSeq"));
        assertTrue(output.stream().noneMatch(message -> message.optBoolean("hard")));
        a.close(); transport().done(transport().latest());
        NativeIUIHost.Subscription again = subscribe("scope", "a"); again.update("source a", false, 1);
        JSONObject restored = transport().latest(); assertEquals(boundary, restored.optJSONObject("initialValues").optString("path"));
        assertEquals(boundary, restored.optJSONObject("initialDefaults").optString("path"));
        render(transport(), restored, json("path", boundary), json("path", boundary)); transport().done(restored);
        assertEquals(1, again.dispatch(HANDLER, new JSONArray())); event = transport().latest();
        commit(transport(), event, json("path", boundary + "/"), json("path", "poison")); transport().done(event);
        assertEquals("restoreScope", transport().latest().optString("type"));
        assertEquals(boundary, transport().latest().optJSONObject("values").optString("path"));
    }

    @Test public void slashHeavyEventArgumentsUseTheSharedJsonBoundary() {
        NativeIUIHost.Subscription a = mount("scope", "a");
        String boundary = "/".repeat(16 * 1024 - 4);
        assertEquals(1, a.dispatch(HANDLER, new JSONArray().put(boundary)));
        JSONObject event = transport().latest(); assertEquals(boundary, event.optJSONArray("args").optString(0));
        transport().done(event);
        int sent = transport().sent.size();
        assertEquals(-1, a.dispatch(HANDLER, new JSONArray().put(boundary + "/"))); assertEquals(sent, transport().sent.size());
    }

    @Test public void loneSurrogatesUseWellFormedJsonQuotaRatherThanUtf8Replacement() {
        NativeIUIHost.Subscription a = mount("scope", "a");
        String boundary = "\ud800".repeat((64 * 1024 - 2) / 6);
        a.dispatch(HANDLER, new JSONArray()); JSONObject event = transport().latest();
        commit(transport(), event, json("v", boundary), new JSONObject()); transport().done(event);
        a.dispatch(HANDLER, new JSONArray()); event = transport().latest();
        commit(transport(), event, json("v", boundary + "\ud800"), new JSONObject()); transport().done(event);
        assertEquals("restoreScope", transport().latest().optString("type"));
        assertEquals(boundary, transport().latest().optJSONObject("values").optString("v"));
    }

    @Test public void activePageSnapshotBudgetCannotEvictAnotherActiveScope() {
        broker.snapshotLimit = 80;
        NativeIUIHost.Subscription a = mount("one", "a");
        a.dispatch(HANDLER, new JSONArray()); JSONObject event = transport().latest(); commit(transport(), event, json("v", "a".repeat(40)), new JSONObject()); transport().done(event);
        NativeIUIHost.Subscription b = mount("two", "b");
        b.dispatch(HANDLER, new JSONArray()); event = transport().latest(); commit(transport(), event, json("v", "b".repeat(40)), new JSONObject()); transport().done(event);
        JSONObject restore = transport().latest(); assertEquals("restoreScope", restore.optString("type")); assertEquals(0, restore.optJSONObject("values").length()); transport().done(restore);
        a.close(); JSONObject unmount = transport().latest(); transport().done(unmount); NativeIUIHost.Subscription again = subscribe("one", "a"); again.update("source a", false, 1);
        JSONObject recovered = transport().latest(); assertEquals("a".repeat(40), recovered.optJSONObject("initialValues").optString("v"));
    }

    @Test public void nullServiceBindingFailsSafelyAndClosedSenderIgnoresLateConnection() {
        android.content.Context context = new android.content.ContextWrapper(RuntimeEnvironment.getApplication()) {
            @Override public boolean bindService(android.content.Intent intent, android.content.ServiceConnection connection, int flags) { return true; }
            @Override public void unbindService(android.content.ServiceConnection connection) { }
        };
        NativeIUIHost.ServiceTransport transport = new NativeIUIHost.ServiceTransport(context);
        List<String> failures = new ArrayList<>();
        transport.start(new NativeIUIHost.Transport.Callback() {
            public void message(JSONObject response) { fail("Unexpected binding response"); }
            public void failed(String message) { failures.add(message); }
        });
        transport.connection.onServiceConnected(new android.content.ComponentName(context, NativeIUIService.class), null);
        assertEquals(1, failures.size());
        transport.close();
        transport.connection.onServiceConnected(new android.content.ComponentName(context, NativeIUIService.class), new android.os.Binder());
        transport.send(json("type", "disposeScope", "scopeId", "scope", "requestId", 1));
        assertEquals(1, failures.size());
    }

    private static final class FrameBinder extends android.os.Binder {
        final List<JSONObject> requests = new ArrayList<>();
        final List<Integer> frameSizes = new ArrayList<>();
        java.io.ByteArrayOutputStream partial;
        int next;
        @Override protected boolean onTransact(int code, android.os.Parcel data, android.os.Parcel reply, int flags) {
            data.enforceInterface(NativeIUIHost.ServiceTransport.DESCRIPTOR); data.readLong();
            if (code == NativeIUIHost.ServiceTransport.CONNECT) { data.readStrongBinder(); return true; }
            assertEquals(NativeIUIHost.ServiceTransport.FRAME, code); data.readLong();
            int index = data.readInt(), count = data.readInt(), size = data.readInt(); byte[] chunk = data.createByteArray();
            if (index == 0) { partial = new java.io.ByteArrayOutputStream(); next = 0; }
            assertEquals(next++, index); assertTrue(chunk.length <= NativeIUIHost.ServiceTransport.FRAME_BYTES);
            frameSizes.add(chunk.length); partial.write(chunk, 0, chunk.length);
            if (index + 1 == count) {
                assertEquals(size, partial.size());
                try { requests.add(new JSONObject(new String(partial.toByteArray(), java.nio.charset.StandardCharsets.UTF_8))); }
                catch (JSONException invalid) { throw new AssertionError(invalid); }
                partial = null;
            }
            return true;
        }
    }

    @Test public void serviceTransportPreservesSourceArgumentsAndRestoredUtf16Strings() {
        BindingContext context = new BindingContext(); List<String> failures = new ArrayList<>();
        NativeIUIHost.ServiceTransport transport = new NativeIUIHost.ServiceTransport(context,
                new NativeIUIHost.RetirementGate(() -> clock), new DirectExecutor());
        FrameBinder remote = new FrameBinder();
        String text = "\ud800/\\uD800\udc00\ud83d\ude00\n\"\\";
        try {
            transport.start(callbacks(failures));
            transport.connection.onServiceConnected(new android.content.ComponentName(context, NativeIUIService.class), remote);
            transport.send(json("type", "mount", "source", text, "initialValues", json(text, text), "initialDefaults", json(text, text)));
            transport.send(json("type", "event", "args", new JSONArray().put(text)));
            transport.send(json("type", "restoreScope", "values", json(text, text), "defaults", json(text, text)));
            assertEquals(3, remote.requests.size());
            JSONObject mount = remote.requests.get(0); assertEquals(text, mount.optString("source"));
            assertEquals(text, mount.optJSONObject("initialValues").optString(text));
            assertEquals(text, mount.optJSONObject("initialDefaults").optString(text));
            assertEquals(text, remote.requests.get(1).optJSONArray("args").optString(0));
            assertEquals(text, remote.requests.get(2).optJSONObject("values").optString(text));
            assertEquals(text, remote.requests.get(2).optJSONObject("defaults").optString(text));
            assertTrue(failures.isEmpty());
        } finally { transport.close(); }
    }

    @Test public void serviceTransportKeepsItsIndependentEncodedFrameLimit() {
        BindingContext context = new BindingContext(); List<String> failures = new ArrayList<>();
        NativeIUIHost.ServiceTransport transport = new NativeIUIHost.ServiceTransport(context,
                new NativeIUIHost.RetirementGate(() -> clock), new DirectExecutor());
        FrameBinder remote = new FrameBinder();
        try {
            transport.start(callbacks(failures));
            transport.connection.onServiceConnected(new android.content.ComponentName(context, NativeIUIService.class), remote);
            String slashes = "/".repeat(NativeIUIHost.MAX_RESPONSE - 12);
            transport.send(json("value", slashes));
            assertEquals(slashes, remote.requests.get(0).optString("value")); assertTrue(remote.frameSizes.size() > 1);
            assertThrows(IllegalArgumentException.class, () -> transport.send(json("value", slashes + "/")));
            assertEquals(1, remote.requests.size()); assertTrue(failures.isEmpty());
        } finally { transport.close(); }
    }

    private static final class DirectExecutor extends java.util.concurrent.AbstractExecutorService {
        boolean stopped;
        public void execute(Runnable task) { if (stopped) throw new java.util.concurrent.RejectedExecutionException(); task.run(); }
        public void shutdown() { stopped = true; }
        public List<Runnable> shutdownNow() { stopped = true; return new ArrayList<>(); }
        public boolean isShutdown() { return stopped; }
        public boolean isTerminated() { return stopped; }
        public boolean awaitTermination(long timeout, java.util.concurrent.TimeUnit unit) { return stopped; }
    }
    private static final class DelayedDeathBinder extends android.os.Binder {
        final List<android.os.IBinder.DeathRecipient> deaths = new ArrayList<>();
        int connects, terminations;
        boolean alive = true;
        @Override public void linkToDeath(android.os.IBinder.DeathRecipient recipient, int flags) { deaths.add(recipient); }
        @Override public boolean unlinkToDeath(android.os.IBinder.DeathRecipient recipient, int flags) { return deaths.remove(recipient); }
        @Override protected boolean onTransact(int code, android.os.Parcel data, android.os.Parcel reply, int flags) {
            data.enforceInterface(NativeIUIHost.ServiceTransport.DESCRIPTOR); data.readLong();
            if (code == NativeIUIHost.ServiceTransport.CONNECT) { connects++; data.readStrongBinder(); }
            else if (code == NativeIUIHost.ServiceTransport.TERMINATE) terminations++;
            else fail("Unexpected Binder transaction");
            return true;
        }
        void die() {
            alive = false;
            for (android.os.IBinder.DeathRecipient recipient : new ArrayList<>(deaths)) recipient.binderDied();
            deaths.clear();
        }
    }
    private static final class BindingContext extends android.content.ContextWrapper {
        final List<android.content.ServiceConnection> connections = new ArrayList<>();
        int unbinds;
        BindingContext() { super(RuntimeEnvironment.getApplication()); }
        @Override public boolean bindService(android.content.Intent intent, android.content.ServiceConnection connection, int flags) { connections.add(connection); return true; }
        @Override public void unbindService(android.content.ServiceConnection connection) { unbinds++; }
    }
    private static NativeIUIHost.Transport.Callback callbacks(List<String> failures) {
        return new NativeIUIHost.Transport.Callback() {
            public void message(JSONObject response) { }
            public void failed(String message) { failures.add(message); }
        };
    }

    @Test public void replacementBindingWaitsForConfirmedDeathWithoutBurningRestartBudget() {
        BindingContext context = new BindingContext();
        NativeIUIHost.RetirementGate gate = new NativeIUIHost.RetirementGate(() -> clock);
        NativeIUIHost.Broker shared = new NativeIUIHost.Broker(() -> new NativeIUIHost.ServiceTransport(context, gate, new DirectExecutor()), clock);
        NativeIUIHost owner = new NativeIUIHost(context, shared); hosts.add(owner);
        owner.subscribe("scope", "a", output::add).update("a", false, 1);
        assertEquals(1, context.connections.size());
        DelayedDeathBinder old = new DelayedDeathBinder();
        context.connections.get(0).onServiceConnected(new android.content.ComponentName(context, NativeIUIService.class), old);
        assertEquals(1, old.connects);
        // 模拟已就绪连接发生真实运行时故障；旧进程先收到终止，但暂不报告死亡。
        synchronized (shared) { shared.ready = true; shared.crash("test crash", null); }
        assertEquals(1, old.terminations); assertEquals(1, context.unbinds);
        assertEquals(1, context.connections.size()); assertEquals(1, shared.restarts.size());
        clock.advance(1499); assertEquals(1, context.connections.size());
        old.die(); assertEquals(2, context.connections.size()); assertEquals(1, shared.restarts.size());
        DelayedDeathBinder fresh = new DelayedDeathBinder();
        context.connections.get(1).onServiceConnected(new android.content.ComponentName(context, NativeIUIService.class), fresh);
        assertEquals(1, fresh.connects); assertEquals(1, old.connects);
        owner.close(); fresh.die();
    }

    @Test public void alreadyDeadBinderDoesNotStartAnotherRetirementWait() {
        BindingContext context = new BindingContext(); List<String> failures = new ArrayList<>();
        NativeIUIHost.RetirementGate gate = new NativeIUIHost.RetirementGate(() -> clock);
        NativeIUIHost.ServiceTransport first = new NativeIUIHost.ServiceTransport(context, gate, new DirectExecutor());
        NativeIUIHost.ServiceTransport second = new NativeIUIHost.ServiceTransport(context, gate, new DirectExecutor());
        DelayedDeathBinder old = new DelayedDeathBinder();
        try {
            first.start(callbacks(failures)); first.connection.onServiceConnected(new android.content.ComponentName(context, NativeIUIService.class), old);
            old.die(); assertEquals(1, failures.size());
            first.terminate(); first.close(); second.start(callbacks(failures));
            assertEquals(2, context.connections.size()); clock.advance(1500); assertEquals(1, failures.size());
        } finally { first.close(); second.close(); old.die(); }
    }

    @Test public void missingDeathHasBoundedFailureAndNeverRebindsLiveRetiringProcess() {
        BindingContext context = new BindingContext(); List<String> failures = new ArrayList<>();
        NativeIUIHost.RetirementGate gate = new NativeIUIHost.RetirementGate(() -> clock);
        NativeIUIHost.ServiceTransport first = new NativeIUIHost.ServiceTransport(context, gate, new DirectExecutor());
        NativeIUIHost.ServiceTransport second = new NativeIUIHost.ServiceTransport(context, gate, new DirectExecutor());
        NativeIUIHost.ServiceTransport third = new NativeIUIHost.ServiceTransport(context, gate, new DirectExecutor());
        DelayedDeathBinder old = new DelayedDeathBinder();
        try {
            first.start(callbacks(failures)); first.connection.onServiceConnected(new android.content.ComponentName(context, NativeIUIService.class), old);
            first.terminate(); first.close(); second.start(callbacks(failures));
            assertEquals(1, context.connections.size()); clock.advance(1500);
            assertEquals(1, failures.size()); assertTrue(failures.get(0).contains("termination timed out"));
            assertEquals(1, context.connections.size()); assertEquals(1, old.terminations);
            second.close(); third.start(callbacks(failures)); assertEquals(2, failures.size()); assertEquals(1, context.connections.size());
            old.die();
        } finally { first.close(); second.close(); third.close(); old.die(); }
    }

    @Test public void cancelledReplacementNeverBindsWhenOldProcessDiesLater() {
        BindingContext context = new BindingContext(); List<String> failures = new ArrayList<>();
        NativeIUIHost.RetirementGate gate = new NativeIUIHost.RetirementGate(() -> clock);
        NativeIUIHost.ServiceTransport first = new NativeIUIHost.ServiceTransport(context, gate, new DirectExecutor());
        NativeIUIHost.ServiceTransport second = new NativeIUIHost.ServiceTransport(context, gate, new DirectExecutor());
        DelayedDeathBinder old = new DelayedDeathBinder();
        try {
            first.start(callbacks(failures)); first.connection.onServiceConnected(new android.content.ComponentName(context, NativeIUIService.class), old);
            first.terminate(); first.close(); second.start(callbacks(failures)); second.close(); old.die();
            assertEquals(1, context.connections.size()); assertTrue(failures.isEmpty());
        } finally { first.close(); second.close(); old.die(); }
    }

    @Test public void excessivelyNestedEventArgumentsAreRejectedBeforeSerialization() {
        NativeIUIHost.Subscription a = mount("scope", "a");
        JSONArray root = new JSONArray(), nested = root;
        for (int index = 0; index < 1000; index++) { JSONArray next = new JSONArray(); nested.put(next); nested = next; }
        assertEquals(-1, a.dispatch(HANDLER, root));
    }

    private static void commit(FakeTransport transport, JSONObject event, JSONObject values, JSONObject defaults) {
        JSONObject commit = ref(event, "commit"); put(commit, "stateVersion", 2); put(commit, "scopeValues", values); put(commit, "scopeDefaults", defaults); transport.emit(commit);
    }

    private static JSONObject json(Object... pairs) { JSONObject result = new JSONObject(); for (int i = 0; i < pairs.length; i += 2) put(result, (String) pairs[i], pairs[i + 1]); return result; }
    private static void put(JSONObject object, String key, Object value) { try { object.put(key, value); } catch (JSONException invalid) { throw new AssertionError(invalid); } }
    private static JSONObject copy(JSONObject object) { try { return new JSONObject(object.toString()); } catch (JSONException invalid) { throw new AssertionError(invalid); } }
}
