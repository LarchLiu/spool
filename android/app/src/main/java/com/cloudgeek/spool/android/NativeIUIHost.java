package com.cloudgeek.spool.android;

import android.content.Context;
import android.os.Handler;
import android.os.Looper;
import java.nio.charset.StandardCharsets;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashMap;
import java.util.HashSet;
import java.util.Iterator;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.Map;
import java.util.Set;
import java.util.WeakHashMap;
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.TimeUnit;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

/** 原生可信宿主；所有 Owner 共享应用级连接、串行队列和运行时总预算。 */
final class NativeIUIHost implements AutoCloseable {
    static final int MAX_ACTIVE = 12, MAX_SOURCE = 64 * 1024, MAX_ARGS = 16 * 1024;
    static final int MAX_SCOPE = 256 * 1024, MAX_SNAPSHOTS = 4 * 1024 * 1024;
    static final int MAX_RESPONSE = 640 * 1024;
    static final long HARD_MS = 800, BOOT_MS = 5000, PROGRESS_MS = 5000;
    private static final long MAX_SAFE_INTEGER = 9007199254740991L;
    private static final WeakHashMap<Context, Broker> APPLICATIONS = new WeakHashMap<>();
    private static long ownerSequence;
    private final Broker broker;
    private final long ownerId;
    private final Map<String, Scope> scopes = new LinkedHashMap<>();
    private boolean closed;

    interface Cancellation { void cancel(); }
    interface Clock {
        long now();
        Cancellation after(long millis, Runnable task);
        void close();
    }
    interface Transport extends AutoCloseable {
        interface Callback {
            void message(JSONObject response);
            void failed(String message);
        }
        void start(Callback callback);
        void send(JSONObject request);
        /** 必须经不依赖执行线程的 Binder 控制通道终止隔离进程。 */
        void terminate();
        void close();
    }
    interface TransportFactory { Transport create(); }

    NativeIUIHost(Context context) {
        Context app = context.getApplicationContext();
        if (app == null) app = context;
        synchronized (APPLICATIONS) {
            Broker found = APPLICATIONS.get(app);
            if (found == null) {
                Context application = app;
                found = new Broker(() -> new ServiceTransport(application), new RealClock());
                APPLICATIONS.put(app, found);
            }
            broker = found;
            synchronized (broker) { ownerId = ++ownerSequence; broker.owners++; }
        }
    }

    /** 测试可让多个 Owner 共用同一个可控连接与时钟，不启动真实服务。 */
    NativeIUIHost(Context context, Broker broker) {
        this.broker = broker;
        synchronized (broker) { ownerId = ++ownerSequence; broker.owners++; }
    }

    Subscription subscribe(String scopeId, String blockId, Consumer<JSONObject> listener) {
        requireId(scopeId); requireId(blockId);
        if (listener == null) throw new IllegalArgumentException("Missing IUI listener");
        synchronized (broker) {
            if (closed) throw new IllegalStateException("IUI host closed");
            Scope scope = scopes.get(scopeId);
            if (scope == null) {
                scope = new Scope(this, scopeId, "owner-" + ownerId + ":scope-" + (++broker.scopeSequence));
                scopes.put(scopeId, scope); broker.scopes.put(scope.wireId, scope);
            }
            Entry entry = scope.blocks.get(blockId);
            if (entry == null) { entry = new Entry(scope, blockId); scope.blocks.put(blockId, entry); }
            Subscription sub = new Subscription(entry, listener);
            entry.subscriptions.add(sub);
            broker.touch(scope);
            if (entry.fault != null) broker.emit(entry, broker.error(entry, entry.fault, true));
            else if (broker.unsupported != null) broker.emit(entry, json("type", "boot_error", "message", broker.unsupported, "retryable", false));
            else if (entry.lastRender != null && entry.session != null && !entry.session.retiring) broker.emitTo(sub, entry.lastRender);
            else broker.emitTo(sub, json("type", "pending", "status", "loading"));
            if (entry.hasSource && entry.fault == null && (entry.session == null || entry.session.retiring)) broker.scheduleSource(entry);
            return sub;
        }
    }

    final class Subscription implements AutoCloseable {
        private final Entry entry;
        private final Consumer<JSONObject> listener;
        private boolean released;
        private Subscription(Entry entry, Consumer<JSONObject> listener) { this.entry = entry; this.listener = listener; }

        /** 修订属于逻辑块，重建 View 或重订阅不能重置它。 */
        int update(String source, boolean pending) {
            synchronized (broker) {
                if (!valid()) return -1;
                if (entry.revision == Integer.MAX_VALUE) {
                    broker.breakEntry(entry, "IUI source revision limit exceeded"); return -1;
                }
                update(source, pending, Math.max(0, entry.revision) + 1);
                return entry.revision;
            }
        }

        void update(String source, boolean pending, int revision) {
            synchronized (broker) {
                if (!valid()) return;
                if (source == null || bytes(source) > MAX_SOURCE || revision < 0) {
                    broker.breakEntry(entry, "IUI source limit or revision is invalid"); return;
                }
                if (revision < entry.revision || revision == entry.revision && entry.hasSource && (!source.equals(entry.source) || pending != entry.pending)) return;
                if (entry.hasSource && source.equals(entry.source) && pending == entry.pending) return;
                boolean append = !entry.hasSource || source.startsWith(entry.source)
                        || entry.source.startsWith(source) && entry.source.substring(source.length()).trim().isEmpty();
                boolean first = !entry.hasSource;
                boolean closing = entry.hasSource && entry.pending && !pending;
                entry.source = source; entry.pending = pending; entry.revision = revision; entry.hasSource = true;
                // 最终原文不再允许旧候选回调；普通追加仍可保留最近确认的画面。
                if (closing || !append) { entry.handlers.clear(); entry.minimumAcceptedRevision = revision; }
                if (entry.fault != null || broker.unsupported != null) return;
                if (!append) {
                    broker.cancelSourceTimer(entry);
                    broker.revoke(entry);
                    advanceEpoch(entry); entry.lastRender = null; entry.handlers.clear();
                    broker.emit(entry, json("type", "pending", "status", "loading"));
                }
                if (pending && append && !first) {
                    // 首次追加启动窗口，后续 token 只替换最新值，不能无限推迟执行。
                    if (entry.sourceTimer == null) {
                        long expected = ++entry.sourceTimerGeneration;
                        entry.sourceTimer = broker.clock.after(100, () -> {
                            synchronized (broker) {
                                if (entry.sourceTimerGeneration != expected || entry.sourceTimer == null) return;
                                entry.sourceTimer = null;
                                if (!closed && !entry.subscriptions.isEmpty()) broker.scheduleSource(entry);
                            }
                        });
                    }
                } else {
                    broker.cancelSourceTimer(entry);
                    broker.scheduleSource(entry);
                }
            }
        }

        long dispatch(String handlerId, JSONArray args) {
            synchronized (broker) {
                if (!valid() || entry.fault != null || broker.unsupported != null || entry.session == null
                        || entry.session.retiring || !entry.handlers.contains(handlerId)) return -1;
                try {
                    requireId(handlerId);
                    if (args == null) return -1;
                    validateJson(args, 0);
                    if (NativeIUIJson.bytes(args) > MAX_ARGS) return -1;
                } catch (IllegalArgumentException invalid) { return -1; }
                broker.flushAllSources();
                Session session = entry.session;
                long seq = ++session.eventSequence;
                Work work = new Work("event", session, json("handlerId", handlerId, "args", copy(args), "eventSeq", seq));
                broker.enqueue(work);
                return seq;
            }
        }

        private boolean valid() { return !released && !closed && !entry.scope.disposed && entry.subscriptions.contains(this); }
        @Override public void close() {
            synchronized (broker) {
                if (released) return; released = true;
                entry.subscriptions.remove(this);
                if (entry.subscriptions.isEmpty()) {
                    broker.cancelSourceTimer(entry);
                    broker.retire(entry);
                    broker.prune(entry);
                    broker.evict(null, 0, 0);
                }
            }
        }
    }

    void retry(String scopeId, String blockId) {
        synchronized (broker) {
            Scope scope = scopes.get(scopeId);
            Entry entry = scope == null ? null : scope.blocks.get(blockId);
            if (closed || entry == null || scope.disposed) return;
            entry.fault = null;
            broker.revoke(entry);
            advanceEpoch(entry); entry.handlers.clear(); entry.lastRender = null;
            broker.emit(entry, json("type", "pending", "status", "loading"));
            if (entry.hasSource && !entry.subscriptions.isEmpty()) broker.scheduleSource(entry);
        }
    }

    void disposeScope(String scopeId) {
        synchronized (broker) {
            Scope scope = scopes.remove(scopeId);
            if (scope == null) return;
            scope.disposed = true;
            broker.cancelScope(scope);
            broker.scopes.remove(scope.wireId);
            broker.snapshots.remove(scope.wireId);
            if (broker.transport != null) broker.enqueue(new Work("disposeScope", scope));
            broker.admitWaiting();
        }
    }

    @Override public void close() {
        synchronized (APPLICATIONS) {
            synchronized (broker) {
                if (closed) return;
                for (String scopeId : new ArrayList<>(scopes.keySet())) disposeScope(scopeId);
                closed = true;
                if (--broker.owners == 0) {
                    APPLICATIONS.values().removeIf(value -> value == broker);
                    broker.shutdown();
                }
            }
        }
    }

    private static final class Scope {
        final NativeIUIHost owner;
        final String id, wireId;
        final LinkedHashMap<String, Entry> blocks = new LinkedHashMap<>();
        boolean disposed, resetNotice;
        Scope(NativeIUIHost owner, String id, String wireId) { this.owner = owner; this.id = id; this.wireId = wireId; }
    }
    private static final class Entry {
        final Scope scope;
        final String blockId;
        final LinkedHashSet<Subscription> subscriptions = new LinkedHashSet<>();
        final HashSet<String> handlers = new HashSet<>();
        String source = "", fault;
        boolean hasSource, pending, everSession, epochPrepared;
        int revision = -1, minimumAcceptedRevision = -1;
        long epoch, lastAck, sourceTimerGeneration;
        Session session;
        JSONObject lastRender;
        Cancellation sourceTimer;
        final ArrayDeque<Long> dropped = new ArrayDeque<>(), rejected = new ArrayDeque<>();
        Entry(Scope scope, String blockId) { this.scope = scope; this.blockId = blockId; }
    }
    private static final class Session {
        final Entry entry;
        final String id;
        boolean retiring, revoked, mounted;
        long eventSequence;
        int acceptedRevision = -1, scheduledRevision = -1;
        Session(Entry entry, String id) { this.entry = entry; this.id = id; }
    }
    private static final class Snapshot {
        final JSONObject values, defaults;
        final int size;
        Snapshot(JSONObject values, JSONObject defaults) {
            this.values = copy(values); this.defaults = copy(defaults); size = NativeIUIJson.bytes(this.values) + NativeIUIJson.bytes(this.defaults);
        }
    }
    private static final class Work {
        final String type;
        final Scope scope;
        final Session session;
        final JSONObject data;
        long id;
        boolean revoked, committed, settled;
        Work(String type, Scope scope) { this.type = type; this.scope = scope; session = null; data = new JSONObject(); }
        Work(String type, Session session, JSONObject data) { this.type = type; this.session = session; scope = session.entry.scope; this.data = data; }
    }
    private static final class Stage {
        final Session session;
        final String phase;
        Stage(Session session, String phase) { this.session = session; this.phase = phase; }
    }

    /** 看门狗拥有独立线程，不能依赖主线程或隔离服务的执行队列。 */
    private static final class RealClock implements Clock {
        final ScheduledExecutorService executor = Executors.newSingleThreadScheduledExecutor(r -> { Thread thread = new Thread(r, "spool-iui-watchdog"); thread.setDaemon(true); return thread; });
        public long now() { return android.os.SystemClock.elapsedRealtime(); }
        public Cancellation after(long millis, Runnable task) {
            java.util.concurrent.ScheduledFuture<?> future = executor.schedule(task, millis, TimeUnit.MILLISECONDS);
            return () -> future.cancel(false);
        }
        public void close() { executor.shutdownNow(); }
    }

    static final class Broker {
        final TransportFactory factory;
        final Clock clock;
        final Handler main = new Handler(Looper.getMainLooper());
        final LinkedHashMap<String, Scope> scopes = new LinkedHashMap<>();
        final LinkedHashMap<String, Snapshot> snapshots = new LinkedHashMap<>(16, .75f, true);
        final LinkedHashMap<String, Session> sessions = new LinkedHashMap<>();
        final ArrayDeque<Work> queue = new ArrayDeque<>();
        final ArrayDeque<Long> restarts = new ArrayDeque<>();
        int owners;
        long scopeSequence, instanceSequence, requestSequence, generation;
        int snapshotLimit = MAX_SNAPSHOTS, scopeLimit = 32;
        Transport transport;
        boolean ready, stopped;
        String unsupported;
        Work inFlight;
        Stage active;
        Cancellation bootTimer, phaseTimer, progressTimer;

        Broker(TransportFactory factory, Clock clock) { this.factory = factory; this.clock = clock; }

        void cancelSourceTimer(Entry entry) {
            entry.sourceTimerGeneration++;
            if (entry.sourceTimer != null) { entry.sourceTimer.cancel(); entry.sourceTimer = null; }
        }
        void flushSource(Entry entry) { if (entry.sourceTimer != null) { cancelSourceTimer(entry); scheduleSource(entry); } }
        void flushAllSources() {
            for (Scope scope : scopes.values()) for (Entry entry : scope.blocks.values()) flushSource(entry);
        }
        void scheduleSource(Entry entry) {
            if (stopped || unsupported != null || entry.fault != null || entry.scope.disposed || entry.subscriptions.isEmpty() || !entry.hasSource) return;
            if (entry.session == null || entry.session.retiring) {
                if (sessions.size() >= MAX_ACTIVE) {
                    emit(entry, json("type", "waiting", "status", "waiting", "notice", "Loading interactive component…")); return;
                }
                if (entry.everSession && !entry.epochPrepared) advanceEpoch(entry);
                entry.epochPrepared = false; entry.everSession = true;
                entry.handlers.clear(); entry.lastRender = null;
                Session session = new Session(entry, "native-inst-" + (++instanceSequence));
                entry.session = session; sessions.put(session.id, session);
                emit(entry, json("type", "pending", "status", "loading"));
                enqueue(sourceWork("mount", session));
            } else if (entry.revision > entry.session.scheduledRevision) {
                enqueue(sourceWork(entry.session.mounted ? "update" : "mount", entry.session));
            }
        }
        Work sourceWork(String type, Session session) {
            Entry entry = session.entry;
            session.scheduledRevision = entry.revision;
            return new Work(type, session, json("source", entry.source, "pending", entry.pending, "revision", entry.revision));
        }
        void enqueue(Work work) {
            Work previous = queue.peekLast();
            if (previous != null && isSource(previous) && isSource(work) && previous.session == work.session) {
                if (previous.type.equals("mount")) work = new Work("mount", work.session, work.data);
                queue.removeLast();
            }
            queue.addLast(work); ensureTransport(); pump();
        }
        void ensureTransport() {
            if (transport != null || unsupported != null || stopped) return;
            final long expected = ++generation;
            ready = false;
            try {
                transport = factory.create();
                bootTimer = clock.after(BOOT_MS, () -> {
                    synchronized (Broker.this) { if (generation == expected && !ready) disable("IUI runtime initialization timed out"); }
                });
                transport.start(new Transport.Callback() {
                    public void message(JSONObject message) {
                        synchronized (Broker.this) {
                            if (generation == expected && !stopped) receive(message);
                        }
                    }
                    public void failed(String message) {
                        synchronized (Broker.this) {
                            if (generation != expected || stopped) return;
                            if (!ready) disable(message); else crash(message, active == null ? null : active.session);
                        }
                    }
                });
            } catch (RuntimeException failure) { disable("IUI service could not start"); }
        }
        void pump() {
            if (transport == null || !ready || inFlight != null || stopped || unsupported != null) return;
            while (!queue.isEmpty()) {
                Work work = queue.removeFirst();
                if (work.scope.disposed && !work.type.equals("disposeScope") || work.revoked) continue;
                Session session = work.session;
                if (isSource(work) && (session.revoked || session.retiring || session.entry.subscriptions.isEmpty() || session.entry.session != session)) continue;
                if (work.type.equals("event") && session.revoked) { drop(work, false); continue; }
                JSONObject request = copy(work.data);
                work.id = ++requestSequence;
                put(request, "type", work.type); put(request, "requestId", work.id); put(request, "scopeId", work.scope.wireId);
                if (session != null) { put(request, "blockId", session.entry.blockId); put(request, "instanceId", session.id); }
                Snapshot snapshot = snapshots.get(work.scope.wireId);
                if (isSource(work) && snapshot != null) {
                    put(request, "initialValues", copy(snapshot.values)); put(request, "initialDefaults", copy(snapshot.defaults));
                } else if (work.type.equals("restoreScope")) {
                    put(request, "values", snapshot == null ? new JSONObject() : copy(snapshot.values));
                    put(request, "defaults", snapshot == null ? new JSONObject() : copy(snapshot.defaults));
                }
                if (isSource(work)) session.mounted = true;
                inFlight = work;
                progress();
                try { transport.send(request); }
                catch (RuntimeException failure) { crash("IUI service IPC failed", null); }
                return;
            }
        }
        void progress() {
            cancel(progressTimer); progressTimer = null;
            if (inFlight == null || active != null) return;
            long expected = generation; Work expectedWork = inFlight;
            progressTimer = clock.after(PROGRESS_MS, () -> {
                synchronized (Broker.this) {
                    if (expected == generation && inFlight == expectedWork && active == null) crash("IUI service stopped responding", null);
                }
            });
        }
        void receive(JSONObject message) {
            try { validateResponse(message); }
            catch (IllegalArgumentException invalid) { crash("Invalid IUI service response", active == null ? null : active.session); return; }
            String type = message.optString("type");
            if (type.equals("ready")) {
                if (ready) return;
                ready = true; cancel(bootTimer); bootTimer = null; pump(); return;
            }
            if (type.equals("boot_error")) { disable(message.optString("message")); return; }
            Work work = inFlight;
            if (work == null || number(message, "requestId", -1) != work.id) return;
            if (type.equals("done")) {
                if (!work.settled && work.type.equals("event") && !work.committed) drop(work, false);
                cancel(phaseTimer); phaseTimer = null; cancel(progressTimer); progressTimer = null; active = null; inFlight = null;
                if (work.type.equals("unmount") || work.type.equals("restoreScope")) release(work.session);
                if (work.type.equals("disposeScope")) {
                    for (Session session : new ArrayList<>(sessions.values())) if (session.entry.scope == work.scope) release(session);
                }
                admitWaiting(); pump(); return;
            }
            Session session = matching(message, work);
            if (session == null) return;
            Entry entry = session.entry;
            if (type.equals("started")) {
                if (active != null) { crash("Overlapping IUI execution phases", active.session); return; }
                String phase = message.optString("phase"); active = new Stage(session, phase);
                cancel(progressTimer); progressTimer = null;
                long expected = generation; Stage stage = active;
                phaseTimer = clock.after(HARD_MS, () -> {
                    synchronized (Broker.this) {
                        if (generation == expected && active == stage) crash("Execution exceeded hard watchdog timeout (800ms)", session);
                    }
                });
                return;
            }
            if (type.equals("finished")) {
                if (active != null && active.session == session && active.phase.equals(message.optString("phase"))) {
                    cancel(phaseTimer); phaseTimer = null; active = null; progress();
                }
                return;
            }
            if (work.revoked || session.revoked || entry.scope.disposed || entry.fault != null) return;
            if (type.equals("commit")) {
                if (!work.type.equals("event") || work.session != session) return;
                if (!record(entry.scope, message)) { rejectSnapshot(work, entry); return; }
                work.committed = true;
                JSONObject committed = copy(message); put(committed, "ackSeq", work.data.optLong("eventSeq"));
                entry.lastAck = work.data.optLong("eventSeq");
                emit(entry, committed); return;
            }
            if (type.equals("ack")) {
                if (!eventMatches(work, session, message)) return;
                work.settled = true; drop(work, false); return;
            }
            if (type.equals("pending")) {
                if (!isSource(work) || session != work.session || !revisionMatches(message, work.data.optInt("revision"))) return;
                if (entry.session == session) emit(entry, message); return;
            }
            if (type.equals("render")) {
                int expected = isSource(work) && work.session == session ? work.data.optInt("revision") : session.acceptedRevision;
                if (!revisionMatches(message, expected)) return;
                HashSet<String> handlers = new HashSet<>();
                try { NativeIUIRenderer.validate(message.opt("tree")); collectHandlers(message.opt("tree"), handlers); }
                catch (IllegalArgumentException invalid) { breakEntry(entry, "IUI tree validation failed"); return; }
                if (message.has("scopeValues") && !record(entry.scope, message)) { rejectSnapshot(work, entry); return; }
                if (isSource(work) && work.session == session) session.acceptedRevision = expected;
                if (message.has("ackSeq")) {
                    if (!eventMatches(work, session, message)) return;
                    work.settled = true; entry.lastAck = work.data.optLong("eventSeq"); entry.scope.resetNotice = false;
                }
                if (entry.session != session || session.retiring || expected < entry.minimumAcceptedRevision) return;
                entry.handlers.clear(); entry.handlers.addAll(handlers);
                entry.lastRender = copy(message);
                emit(entry, message); return;
            }
            if (type.equals("error")) {
                JSONObject error = copy(message);
                if (message.has("ackSeq")) {
                    if (!eventMatches(work, session, message)) return;
                    work.settled = true;
                    if (!work.committed) { remember(entry.rejected, work.data.optLong("eventSeq")); put(error, "rejectedEventSeqs", array(entry.rejected)); }
                    else put(error, "committed", true);
                }
                if (message.optBoolean("hard")) { breakEntry(entry, message.optString("message")); }
                else emit(entry, error);
            }
        }
        Session matching(JSONObject message, Work work) {
            if (!work.scope.wireId.equals(message.optString("scopeId"))) return null;
            Session session = sessions.get(message.optString("instanceId"));
            if (session == null || session.entry.scope != work.scope || !session.entry.blockId.equals(message.optString("blockId"))) return null;
            if (work.session == session) return session;
            return (work.type.equals("event") || work.type.equals("restoreScope")) && session.mounted ? session : null;
        }
        boolean eventMatches(Work work, Session session, JSONObject message) {
            return work.type.equals("event") && work.session == session && number(message, "ackSeq", -1) == work.data.optLong("eventSeq");
        }
        boolean revisionMatches(JSONObject message, int expected) { return expected >= 0 && number(message, "revision", -1) == expected; }
        void rejectSnapshot(Work work, Entry entry) {
            Session rejectedSession = entry.session;
            if (work.type.equals("event") && !work.committed) {
                work.revoked = true; remember(entry.rejected, work.data.optLong("eventSeq"));
                emit(entry, json("type", "error", "phase", "event", "message", "IUI snapshot budget exceeded", "ackSeq", work.data.optLong("eventSeq")));
            }
            breakEntry(entry, "IUI snapshot budget exceeded");
            // 服务已接纳的写入若未通过宿主预算，必须先恢复最近确认值，不能只隐藏回包。
            if (transport != null && rejectedSession != null && !(work.type.equals("event") && work.session == rejectedSession)) {
                Work restore = new Work("restoreScope", rejectedSession, new JSONObject()); queue.addFirst(restore);
            }
        }
        boolean record(Scope scope, JSONObject message) {
            try {
                JSONObject values = message.getJSONObject("scopeValues");
                Snapshot previous = snapshots.get(scope.wireId);
                JSONObject defaults = message.has("scopeDefaults") ? message.getJSONObject("scopeDefaults") : previous == null ? new JSONObject() : previous.defaults;
                validateState(values); validateState(defaults);
                Set<String> keys = new HashSet<>(); values.keys().forEachRemaining(keys::add); defaults.keys().forEachRemaining(keys::add);
                Snapshot next = new Snapshot(values, defaults);
                if (keys.size() > 64 || next.size > MAX_SCOPE) return false;
                int delta = next.size - (previous == null ? 0 : previous.size);
                if (!evict(scope, delta, previous == null ? 1 : 0)) return false;
                snapshots.put(scope.wireId, next); return true;
            } catch (JSONException | IllegalArgumentException invalid) { return false; }
        }
        int totalBytes() { int size = 0; for (Snapshot snapshot : snapshots.values()) size += snapshot.size; return size; }
        boolean evict(Scope protectedScope, int extraBytes, int extraScopes) {
            Iterator<Map.Entry<String, Snapshot>> iterator = snapshots.entrySet().iterator();
            int size = totalBytes(), count = snapshots.size();
            while ((size + extraBytes > snapshotLimit || count + extraScopes > scopeLimit) && iterator.hasNext()) {
                Map.Entry<String, Snapshot> candidate = iterator.next();
                Scope scope = scopes.get(candidate.getKey());
                if (scope == protectedScope || scope != null && scopeActive(scope)) continue;
                size -= candidate.getValue().size; count--; iterator.remove();
                if (scope != null) {
                    scope.resetNotice = true;
                    if (transport != null) enqueue(new Work("disposeScope", scope));
                }
            }
            return size + extraBytes <= snapshotLimit && count + extraScopes <= scopeLimit;
        }
        boolean scopeActive(Scope scope) {
            for (Entry entry : scope.blocks.values()) if (!entry.subscriptions.isEmpty()) return true;
            for (Session session : sessions.values()) if (session.entry.scope == scope) return true;
            return false;
        }
        void touch(Scope scope) { snapshots.get(scope.wireId); }
        void retire(Entry entry) {
            Session session = entry.session;
            if (session == null || session.retiring) return;
            session.retiring = true;
            enqueue(new Work("unmount", session, new JSONObject()));
        }
        void revoke(Entry entry) {
            Session session = entry.session;
            if (session == null) return;
            session.revoked = true; session.retiring = true; entry.session = null;
            for (Iterator<Work> iterator = queue.iterator(); iterator.hasNext();) {
                Work work = iterator.next();
                if (work.session == session && !work.type.equals("unmount") && !work.type.equals("restoreScope")) { iterator.remove(); drop(work, false); }
            }
            if (inFlight != null && inFlight.session == session && inFlight.type.equals("event")) {
                inFlight.revoked = true; drop(inFlight, inFlight.committed);
                queue.addFirst(new Work("restoreScope", session, new JSONObject()));
            } else enqueue(new Work("unmount", session, new JSONObject()));
        }
        void release(Session session) {
            if (session == null) return;
            sessions.remove(session.id);
            Entry entry = session.entry;
            if (entry.session == session) { entry.session = null; entry.lastRender = null; entry.handlers.clear(); }
            prune(entry);
        }
        void prune(Entry entry) {
            if (entry.subscriptions.isEmpty() && entry.session == null && entry.fault == null) entry.scope.blocks.remove(entry.blockId, entry);
        }
        void admitWaiting() {
            if (stopped || unsupported != null) return;
            for (Scope scope : new ArrayList<>(scopes.values())) for (Entry entry : new ArrayList<>(scope.blocks.values())) {
                if (sessions.size() >= MAX_ACTIVE) return;
                if (entry.fault == null && entry.hasSource && !entry.subscriptions.isEmpty() && (entry.session == null || entry.session.retiring)) scheduleSource(entry);
            }
        }
        void breakEntry(Entry entry, String reason) {
            if (entry.fault != null) return;
            entry.fault = reason; cancelSourceTimer(entry); entry.handlers.clear(); entry.lastRender = null;
            emit(entry, error(entry, reason, true));
            revoke(entry);
        }
        JSONObject error(Entry entry, String message, boolean hard) { return json("type", "error", "phase", "render", "message", message, "hard", hard, "status", "circuit_broken"); }
        void drop(Work work, boolean committed) {
            if (!work.type.equals("event") || work.session == null) return;
            Entry entry = work.session.entry;
            long seq = work.data.optLong("eventSeq");
            work.settled = true;
            if (!committed) remember(entry.dropped, seq);
            emit(entry, json("type", "notice", "notice", "The runtime restarted. Unconfirmed inputs were discarded.", "lastDroppedSeq", committed ? 0 : seq));
        }
        void cancelScope(Scope scope) {
            for (Entry entry : scope.blocks.values()) {
                cancelSourceTimer(entry);
                for (Subscription sub : entry.subscriptions) sub.released = true;
                entry.subscriptions.clear();
            }
            queue.removeIf(work -> work.scope == scope);
            if (inFlight != null && inFlight.scope == scope) inFlight.revoked = true;
            // 正在执行的槽位保留至 disposeScope 的 done，防止释放早于实际回收。
        }
        void crash(String reason, Session culprit) {
            if (stopped || unsupported != null) return;
            stopTransport();
            if (inFlight != null) drop(inFlight, inFlight.committed);
            for (Work work : queue) drop(work, false);
            queue.clear(); inFlight = null; active = null;
            if (culprit != null && !culprit.entry.scope.disposed) {
                culprit.entry.fault = reason; culprit.entry.lastRender = null; culprit.entry.handlers.clear();
            }
            sessions.clear();
            for (Scope scope : scopes.values()) for (Entry entry : scope.blocks.values()) {
                cancelSourceTimer(entry); entry.session = null; advanceEpoch(entry); entry.handlers.clear(); entry.lastRender = null; entry.lastAck = 0;
                if (entry.fault != null) emit(entry, error(entry, entry.fault, true));
                else emit(entry, json("type", "notice", "status", "loading", "restartNotice", true, "notice", "The runtime restarted. Unconfirmed inputs were discarded."));
            }
            long now = clock.now(); while (!restarts.isEmpty() && now - restarts.peekFirst() >= 60000) restarts.removeFirst();
            if (restarts.size() >= 2) { disable("IUI runtime disabled after repeated failures"); return; }
            restarts.addLast(now);
            admitWaiting();
        }
        void disable(String reason) {
            unsupported = reason; stopTransport();
            if (inFlight != null) drop(inFlight, inFlight.committed);
            for (Work work : queue) drop(work, false);
            inFlight = null; active = null; queue.clear(); sessions.clear();
            for (Scope scope : scopes.values()) for (Entry entry : scope.blocks.values()) {
                cancelSourceTimer(entry); entry.session = null; advanceEpoch(entry); entry.handlers.clear();
                emit(entry, json("type", "boot_error", "message", reason, "status", "unsupported", "retryable", false));
            }
        }
        void stopTransport() {
            generation++; ready = false;
            cancel(bootTimer); cancel(phaseTimer); cancel(progressTimer); bootTimer = phaseTimer = progressTimer = null;
            Transport old = transport; transport = null;
            if (old != null) {
                try { old.terminate(); } catch (RuntimeException ignored) { }
                try { old.close(); } catch (RuntimeException ignored) { }
            }
        }
        void shutdown() {
            stopped = true; stopTransport();
            for (Scope scope : scopes.values()) for (Entry entry : scope.blocks.values()) cancelSourceTimer(entry);
            queue.clear(); sessions.clear(); snapshots.clear(); scopes.clear(); inFlight = null; active = null; clock.close();
        }
        void emit(Entry entry, JSONObject message) { for (Subscription sub : new ArrayList<>(entry.subscriptions)) emitTo(sub, message); }
        void emitTo(Subscription sub, JSONObject message) {
            Entry entry = sub.entry;
            JSONObject output = copy(message);
            put(output, "scopeId", entry.scope.id); put(output, "blockId", entry.blockId);
            if (output.optBoolean("hard")) { output.remove("instanceId"); output.remove("requestId"); }
            else if (!output.has("instanceId") && entry.session != null) put(output, "instanceId", entry.session.id);
            put(output, "runtimeEpoch", entry.epoch); put(output, "epoch", entry.epoch);
            put(output, "lastAckSeq", entry.lastAck);
            put(output, "rejectedEventSeqs", array(entry.rejected)); put(output, "droppedEventSeqs", array(entry.dropped));
            if (!entry.dropped.isEmpty()) put(output, "lastDroppedSeq", entry.dropped.peekLast());
            if (entry.scope.resetNotice) {
                put(output, "stateResetNotice", true);
                put(output, "notice", "Interactive state was reset due to memory budget");
            }
            String deliveryInstance = entry.session == null ? null : entry.session.id;
            main.post(() -> {
                synchronized (Broker.this) {
                    if (sub.released || entry.scope.disposed || entry.scope.owner.closed || output.optLong("runtimeEpoch") != entry.epoch) return;
                    if (output.has("instanceId") && !output.optString("instanceId").equals(deliveryInstance)) return;
                    if (deliveryInstance != null && entry.session != null && !deliveryInstance.equals(entry.session.id)) return;
                    if (output.optString("type").equals("render") && (entry.session == null || entry.fault != null)) return;
                    if (output.optString("type").equals("render") && output.optInt("revision", -1) < entry.minimumAcceptedRevision) return;
                }
                try { sub.listener.accept(output); } catch (RuntimeException ignored) { /* 单个视图不能破坏共享调度器。 */ }
            });
        }
    }

    /** 旧隔离进程死亡前禁止重绑；超时只降级，不把仍存活的服务当新进程。 */
    static final class RetirementGate {
        static final long DEATH_WAIT_MS = 1500;
        private final java.util.function.Supplier<Clock> clocks;
        private Retirement retiring;
        private java.lang.ref.WeakReference<android.os.IBinder> confirmedDead = new java.lang.ref.WeakReference<>(null);
        void confirmDead(android.os.IBinder binder) {
            Retirement current;
            synchronized (this) { confirmedDead = new java.lang.ref.WeakReference<>(binder); current = retiring; }
            if (current != null && current.binder == binder) finished(current, true);
        }
        private static final class Waiter implements Cancellation {
            final Runnable ready, failed;
            boolean cancelled;
            Waiter(Runnable ready, Runnable failed) { this.ready = ready; this.failed = failed; }
            public synchronized void cancel() { cancelled = true; }
            void finish(boolean success) {
                synchronized (this) { if (cancelled) return; cancelled = true; }
                (success ? ready : failed).run();
            }
        }
        private final class Retirement {
            final android.os.IBinder binder;
            final Clock clock;
            final ArrayList<Waiter> waiters = new ArrayList<>();
            final android.os.IBinder.DeathRecipient death = () -> finished(this, true);
            Cancellation timer;
            boolean timedOut;
            Retirement(android.os.IBinder binder) { this.binder = binder; clock = clocks.get(); }
        }
        RetirementGate(java.util.function.Supplier<Clock> clocks) { this.clocks = clocks; }
        void retire(android.os.IBinder binder) {
            Retirement current;
            synchronized (this) {
                if (retiring != null || confirmedDead.get() == binder) return;
                current = new Retirement(binder); retiring = current;
                current.timer = current.clock.after(DEATH_WAIT_MS, () -> finished(current, false));
            }
            try { binder.linkToDeath(current.death, 0); }
            catch (android.os.RemoteException alreadyDead) { finished(current, true); return; }
            if (!binder.isBinderAlive()) finished(current, true);
        }
        Cancellation await(Runnable ready, Runnable failed) {
            Waiter waiter = new Waiter(ready, failed);
            Boolean immediate;
            synchronized (this) {
                if (retiring == null) immediate = true;
                else if (retiring.timedOut) immediate = false;
                else { retiring.waiters.add(waiter); immediate = null; }
            }
            if (immediate != null) waiter.finish(immediate);
            return waiter;
        }
        private void finished(Retirement expected, boolean dead) {
            ArrayList<Waiter> waiters;
            synchronized (this) {
                if (retiring != expected || !dead && expected.timedOut) return;
                cancel(expected.timer); expected.timer = null; expected.clock.close();
                if (dead) { retiring = null; confirmedDead = new java.lang.ref.WeakReference<>(expected.binder); }
                else expected.timedOut = true;
                waiters = new ArrayList<>(expected.waiters); expected.waiters.clear();
            }
            // 超时仍保留独立死亡观察；迟到的 Binder death 才能解除重绑禁令。
            if (dead) try { expected.binder.unlinkToDeath(expected.death, 0); } catch (java.util.NoSuchElementException ignored) { }
            for (Waiter waiter : waiters) waiter.finish(dead);
        }
    }

    /** Binder 只复制有界帧；TERMINATE 不经过发送队列或服务执行线程。 */
    static final class ServiceTransport implements Transport {
        static final String DESCRIPTOR = "com.cloudgeek.spool.android.NativeIUIService";
        static final int CONNECT = android.os.IBinder.FIRST_CALL_TRANSACTION;
        static final int FRAME = CONNECT + 1, TERMINATE = CONNECT + 2;
        static final int FRAME_BYTES = 48 * 1024;
        private static final java.util.concurrent.atomic.AtomicLong CONNECTIONS = new java.util.concurrent.atomic.AtomicLong();
        private static final WeakHashMap<Context, RetirementGate> RETIREMENTS = new WeakHashMap<>();
        private final Context app;
        private final RetirementGate retirements;
        private final Object bindingLock = new Object();
        private Cancellation waitingForDeath;
        private boolean terminationRequested;
        private final long epoch = CONNECTIONS.incrementAndGet();
        private final java.util.concurrent.ExecutorService sender;
        private volatile android.os.IBinder remote;
        private volatile boolean closed;
        private boolean bound;
        private Callback callback;
        private long outgoing, incoming;
        private java.io.ByteArrayOutputStream partial;
        private int nextFrame, frameCount, totalBytes;
        private long partialId;
        private final android.os.IBinder.DeathRecipient died = this::binderDied;
        private void binderDied() {
            android.os.IBinder dead = remote;
            // 普通 recipient 可能先回调；先解除旧进程闸门，避免故障恢复先行重绑。
            if (dead != null) retirements.confirmDead(dead);
            fail("IUI isolated service disconnected");
        }
        private final android.os.Binder responses = new android.os.Binder() {
            @Override protected boolean onTransact(int code, android.os.Parcel data, android.os.Parcel reply, int flags) {
                if (code == android.os.IBinder.INTERFACE_TRANSACTION) { if (reply != null) reply.writeString(DESCRIPTOR); return true; }
                if (code != CONNECT) return false;
                try {
                    if (data.dataSize() > FRAME_BYTES + 2048) throw new IllegalArgumentException("IUI frame parcel limit");
                    data.enforceInterface(DESCRIPTOR);
                    long connection = data.readLong(), id = data.readLong();
                    int index = data.readInt(), count = data.readInt(), size = data.readInt();
                    byte[] chunk = data.createByteArray();
                    if (data.dataAvail() != 0) throw new IllegalArgumentException("IUI trailing frame data");
                    receiveFrame(connection, id, index, count, size, chunk);
                } catch (RuntimeException invalid) { fail("Invalid IUI response frame"); }
                return true;
            }
        };
        final android.content.ServiceConnection connection = new android.content.ServiceConnection() {
            public void onServiceConnected(android.content.ComponentName name, android.os.IBinder service) {
                if (closed) return;
                if (service == null) { fail("IUI service binding unavailable"); return; }
                boolean dead = false;
                synchronized (bindingLock) {
                    if (closed) return;
                    remote = service;
                    try { service.linkToDeath(died, 0); }
                    catch (android.os.RemoteException disconnected) { remote = null; dead = true; }
                }
                if (dead) { fail("IUI isolated service disconnected"); return; }
                submit(() -> {
                    android.os.Parcel parcel = android.os.Parcel.obtain();
                    try {
                        parcel.writeInterfaceToken(DESCRIPTOR); parcel.writeLong(epoch); parcel.writeStrongBinder(responses);
                        if (!service.transact(CONNECT, parcel, null, android.os.IBinder.FLAG_ONEWAY)) fail("IUI service protocol unavailable");
                    } catch (android.os.RemoteException | RuntimeException failure) { fail("IUI service connection failed"); }
                    finally { parcel.recycle(); }
                });
            }
            public void onServiceDisconnected(android.content.ComponentName name) { fail("IUI isolated service disconnected"); }
            public void onBindingDied(android.content.ComponentName name) { fail("IUI service binding died"); }
            public void onNullBinding(android.content.ComponentName name) { fail("IUI service binding unavailable"); }
        };
        ServiceTransport(Context app) { this(app, retirementGate(app)); }
        ServiceTransport(Context app, RetirementGate retirements) {
            this(app, retirements, Executors.newSingleThreadExecutor(r -> {
                Thread thread = new Thread(r, "spool-iui-ipc"); thread.setDaemon(true); return thread;
            }));
        }
        ServiceTransport(Context app, RetirementGate retirements, java.util.concurrent.ExecutorService sender) {
            this.app = app; this.retirements = retirements; this.sender = sender;
        }
        private static RetirementGate retirementGate(Context context) {
            Context app = context.getApplicationContext(); if (app == null) app = context;
            synchronized (RETIREMENTS) { return RETIREMENTS.computeIfAbsent(app, ignored -> new RetirementGate(RealClock::new)); }
        }
        public void start(Callback callback) {
            this.callback = callback;
            waitingForDeath = retirements.await(this::bindAfterDeath, () -> fail("IUI isolated service termination timed out"));
        }
        private void bindAfterDeath() {
            boolean failed = false;
            synchronized (bindingLock) {
                if (closed) return;
                android.content.Intent intent = new android.content.Intent().setClassName(app.getPackageName(), NativeIUIService.class.getName());
                bound = app.bindService(intent, connection, Context.BIND_AUTO_CREATE);
                failed = !bound;
            }
            if (failed) fail("IUI service binding unavailable");
            else if (closed) {
                boolean unbind;
                synchronized (bindingLock) { unbind = bound; bound = false; }
                if (unbind) try { app.unbindService(connection); } catch (IllegalArgumentException ignored) { }
            }
        }
        public void send(JSONObject request) {
            byte[] bytes = NativeIUIJson.encode(request);
            if (bytes.length > MAX_RESPONSE) throw new IllegalArgumentException("IUI request frame limit");
            long id = ++outgoing;
            submit(() -> {
                android.os.IBinder service = remote;
                if (closed || service == null) return;
                int count = (bytes.length + FRAME_BYTES - 1) / FRAME_BYTES;
                for (int index = 0; index < count; index++) {
                    if (closed) return;
                    android.os.Parcel parcel = android.os.Parcel.obtain();
                    try {
                        parcel.writeInterfaceToken(DESCRIPTOR); parcel.writeLong(epoch); parcel.writeLong(id);
                        parcel.writeInt(index); parcel.writeInt(count); parcel.writeInt(bytes.length);
                        parcel.writeByteArray(Arrays.copyOfRange(bytes, index * FRAME_BYTES, Math.min(bytes.length, (index + 1) * FRAME_BYTES)));
                        if (!service.transact(FRAME, parcel, null, android.os.IBinder.FLAG_ONEWAY)) { fail("IUI request rejected by service"); return; }
                    } catch (android.os.RemoteException | RuntimeException failure) { fail("IUI service IPC failed"); return; }
                    finally { parcel.recycle(); }
                }
            });
        }
        private void receiveFrame(long connection, long id, int index, int count, int size, byte[] chunk) {
            JSONObject message;
            synchronized (this) {
                if (closed || connection != epoch) return;
                if (chunk == null || size <= 0 || size > MAX_RESPONSE || count != (size + FRAME_BYTES - 1) / FRAME_BYTES
                        || index < 0 || index >= count || chunk.length != Math.min(FRAME_BYTES, size - index * FRAME_BYTES)) throw new IllegalArgumentException("IUI frame limit");
                if (index == 0) {
                    if (partial != null || id <= incoming) throw new IllegalArgumentException("IUI frame sequence");
                    partial = new java.io.ByteArrayOutputStream(size); partialId = id; nextFrame = 0; frameCount = count; totalBytes = size;
                }
                if (partial == null || id != partialId || index != nextFrame || count != frameCount || size != totalBytes) throw new IllegalArgumentException("IUI frame identity");
                partial.write(chunk, 0, chunk.length); nextFrame++;
                if (nextFrame != frameCount) return;
                byte[] bytes = partial.toByteArray(); partial = null; incoming = id;
                if (bytes.length != size) throw new IllegalArgumentException("IUI frame length");
                try {
                    String json = StandardCharsets.UTF_8.newDecoder().onMalformedInput(java.nio.charset.CodingErrorAction.REPORT)
                            .onUnmappableCharacter(java.nio.charset.CodingErrorAction.REPORT).decode(java.nio.ByteBuffer.wrap(bytes)).toString();
                    validateEncodedJsonDepth(json);
                    message = new JSONObject(json);
                } catch (java.nio.charset.CharacterCodingException | JSONException invalid) { throw new IllegalArgumentException(invalid); }
            }
            callback.message(message);
        }
        private void submit(Runnable action) {
            if (closed) return;
            try { sender.execute(action); }
            catch (java.util.concurrent.RejectedExecutionException stopped) { if (!closed) fail("IUI service IPC sender unavailable"); }
        }
        private void fail(String message) { Callback target = callback; if (!closed && target != null) target.failed(message); }
        public void terminate() {
            android.os.IBinder service = remote;
            if (service == null) return;
            synchronized (bindingLock) { if (terminationRequested) return; terminationRequested = true; }
            // 独立 recipient 不随 close 解绑，避免新连接落到待终止的旧进程。
            retirements.retire(service);
            android.os.Parcel parcel = android.os.Parcel.obtain();
            try {
                parcel.writeInterfaceToken(DESCRIPTOR); parcel.writeLong(epoch);
                service.transact(TERMINATE, parcel, null, android.os.IBinder.FLAG_ONEWAY);
            } catch (android.os.RemoteException ignored) { /* 进程已死亡。 */ }
            finally { parcel.recycle(); }
        }
        public void close() {
            android.os.IBinder service;
            boolean unbind;
            synchronized (bindingLock) {
                if (closed) return; closed = true;
                service = remote; remote = null; unbind = bound; bound = false;
            }
            cancel(waitingForDeath); waitingForDeath = null;
            if (service != null) try { service.unlinkToDeath(died, 0); } catch (java.util.NoSuchElementException ignored) { }
            sender.shutdownNow();
            if (unbind) try { app.unbindService(connection); } catch (IllegalArgumentException ignored) { }
            synchronized (this) { partial = null; }
        }
    }

    private static void validateEncodedJsonDepth(String json) {
        int depth = 0; boolean quoted = false, escaped = false;
        for (int index = 0; index < json.length(); index++) {
            char ch = json.charAt(index);
            if (quoted) {
                if (escaped) escaped = false;
                else if (ch == '\\') escaped = true;
                else if (ch == '"') quoted = false;
            } else if (ch == '"') quoted = true;
            else if (ch == '{' || ch == '[') { if (++depth > 96) throw new IllegalArgumentException("IUI encoded JSON depth limit"); }
            else if (ch == '}' || ch == ']') { if (--depth < 0) throw new IllegalArgumentException("IUI encoded JSON nesting"); }
        }
        if (quoted || depth != 0) throw new IllegalArgumentException("IUI incomplete JSON");
    }
    private static void advanceEpoch(Entry entry) {
        entry.epoch++; entry.epochPrepared = true; entry.lastAck = 0; entry.rejected.clear(); entry.dropped.clear();
    }
    private static boolean isSource(Work work) { return work.type.equals("mount") || work.type.equals("update"); }
    private static void cancel(Cancellation timer) { if (timer != null) timer.cancel(); }
    private static void remember(ArrayDeque<Long> values, long seq) {
        if (seq <= 0 || values.contains(seq)) return;
        values.addLast(seq); while (values.size() > 128) values.removeFirst();
    }
    private static JSONArray array(ArrayDeque<Long> values) { JSONArray result = new JSONArray(); for (long value : values) result.put(value); return result; }
    private static void requireId(String value) {
        if (value == null || value.isEmpty() || value.length() > 512 || value.indexOf('\0') >= 0) throw new IllegalArgumentException("Invalid IUI identity");
    }
    private static boolean forbidden(String key) { return key.equals("__proto__") || key.equals("prototype") || key.equals("constructor"); }
    private static void validateState(JSONObject state) {
        if (state.length() > 64) throw new IllegalArgumentException("IUI scope key limit");
        for (Iterator<String> keys = state.keys(); keys.hasNext();) {
            String key = keys.next();
            if (key.isEmpty() || key.length() > 128 || forbidden(key)) throw new IllegalArgumentException("IUI state limit");
            validateJson(state.opt(key), 0);
            if (NativeIUIJson.bytes(state.opt(key)) > 64 * 1024) throw new IllegalArgumentException("IUI state limit");
        }
    }
    private static void validateJson(Object value, int depth) {
        if (depth > 16) throw new IllegalArgumentException("IUI JSON depth limit");
        if (value == null || value == JSONObject.NULL || value instanceof String || value instanceof Boolean) return;
        if (value instanceof Number) { if (!Double.isFinite(((Number) value).doubleValue())) throw new IllegalArgumentException("IUI nonfinite JSON"); return; }
        if (value instanceof JSONArray) { JSONArray array = (JSONArray) value; for (int i = 0; i < array.length(); i++) validateJson(array.opt(i), depth + 1); return; }
        if (value instanceof JSONObject) {
            JSONObject object = (JSONObject) value;
            for (Iterator<String> keys = object.keys(); keys.hasNext();) { String key = keys.next(); if (forbidden(key)) throw new IllegalArgumentException("IUI forbidden JSON key"); validateJson(object.opt(key), depth + 1); }
            return;
        }
        throw new IllegalArgumentException("IUI unsupported JSON");
    }
    private static void collectHandlers(Object node, Set<String> handlers) {
        if (!(node instanceof JSONObject)) return;
        JSONObject element = (JSONObject) node, props = element.optJSONObject("props");
        if (props != null) for (String name : Arrays.asList("onClick", "onChange")) {
            JSONObject marker = props.optJSONObject(name);
            if (marker != null && marker.has("__iui_handler__")) {
                Object value = marker.opt("__iui_handler__");
                if (!(value instanceof String) || marker.length() != 1) throw new IllegalArgumentException("IUI invalid handler");
                String handler = (String) value; requireId(handler);
                if (!handler.matches("g[0-9]+:r[0-9]+:h[0-9]+")) throw new IllegalArgumentException("IUI invalid handler identity");
                handlers.add(handler); if (handlers.size() > 64) throw new IllegalArgumentException("IUI handler limit");
            }
        }
        JSONArray children = element.optJSONArray("children"); if (children != null) for (int i = 0; i < children.length(); i++) collectHandlers(children.opt(i), handlers);
    }
    private static void validateResponse(JSONObject message) {
        if (message == null || NativeIUIJson.bytes(message) > MAX_RESPONSE || !(message.opt("type") instanceof String)) throw new IllegalArgumentException("IUI invalid response");
        String type = message.optString("type");
        Set<String> fields = new HashSet<>(Arrays.asList("type"));
        if (type.equals("ready")) { }
        else if (type.equals("boot_error")) fields.add("message");
        else {
            fields.add("requestId"); positiveInteger(message.opt("requestId"));
            if (type.equals("done")) { fields.addAll(Arrays.asList("ok", "message")); if (!(message.opt("ok") instanceof Boolean)) throw new IllegalArgumentException("IUI invalid completion"); }
            else {
                fields.addAll(Arrays.asList("scopeId", "blockId", "instanceId"));
                for (String field : Arrays.asList("scopeId", "blockId", "instanceId")) { if (!(message.opt(field) instanceof String)) throw new IllegalArgumentException("IUI invalid identity"); requireId(message.optString(field)); }
                switch (type) {
                    case "started": case "finished": fields.add("phase"); phase(message); break;
                    case "pending": fields.add("revision"); break;
                    case "render": fields.addAll(Arrays.asList("revision", "stateVersion", "ackSeq", "tree", "scopeValues", "scopeDefaults", "defaultConflicts")); if (!message.has("tree")) throw new IllegalArgumentException("IUI tree missing"); nonnegativeInteger(message.opt("stateVersion")); break;
                    case "commit": fields.addAll(Arrays.asList("stateVersion", "scopeValues", "scopeDefaults")); nonnegativeInteger(message.opt("stateVersion")); if (!(message.opt("scopeValues") instanceof JSONObject)) throw new IllegalArgumentException("IUI values missing"); break;
                    case "ack": fields.add("ackSeq"); positiveInteger(message.opt("ackSeq")); break;
                    case "error": fields.addAll(Arrays.asList("phase", "message", "hard", "ackSeq")); phase(message); if (message.has("hard") && !(message.opt("hard") instanceof Boolean)) throw new IllegalArgumentException("IUI invalid hard flag"); break;
                    default: throw new IllegalArgumentException("IUI unknown response");
                }
                if (message.has("revision")) nonnegativeInteger(message.opt("revision"));
                if (message.has("ackSeq")) positiveInteger(message.opt("ackSeq"));
                for (String field : Arrays.asList("scopeValues", "scopeDefaults")) if (message.has(field) && !(message.opt(field) instanceof JSONObject)) throw new IllegalArgumentException("IUI invalid snapshot");
            }
        }
        if (message.has("message") && (!(message.opt("message") instanceof String) || bytes(message.optString("message")) > 8192)) throw new IllegalArgumentException("IUI invalid message");
        for (Iterator<String> keys = message.keys(); keys.hasNext();) if (!fields.contains(keys.next())) throw new IllegalArgumentException("IUI unknown response field");
    }
    private static void phase(JSONObject message) {
        if (!Arrays.asList("compile", "render", "event").contains(message.opt("phase"))) throw new IllegalArgumentException("IUI invalid phase");
    }
    private static void positiveInteger(Object value) { nonnegativeInteger(value); if (((Number) value).longValue() == 0) throw new IllegalArgumentException("IUI zero sequence"); }
    private static void nonnegativeInteger(Object value) {
        if (!(value instanceof Number)) throw new IllegalArgumentException("IUI invalid sequence");
        double number = ((Number) value).doubleValue();
        if (!Double.isFinite(number) || number < 0 || number > MAX_SAFE_INTEGER || number != Math.floor(number)) throw new IllegalArgumentException("IUI invalid sequence");
    }
    private static long number(JSONObject object, String key, long fallback) { Object value = object.opt(key); return value instanceof Number ? ((Number) value).longValue() : fallback; }
    private static int bytes(Object value) { return String.valueOf(value).getBytes(StandardCharsets.UTF_8).length; }
    private static JSONObject json(Object... pairs) { JSONObject object = new JSONObject(); for (int i = 0; i < pairs.length; i += 2) put(object, (String) pairs[i], pairs[i + 1]); return object; }
    private static void put(JSONObject object, String key, Object value) { try { object.put(key, value); } catch (JSONException invalid) { throw new IllegalArgumentException(invalid); } }
    private static JSONObject copy(JSONObject object) { try { return new JSONObject(object.toString()); } catch (JSONException invalid) { throw new IllegalArgumentException(invalid); } }
    private static JSONArray copy(JSONArray array) { try { return new JSONArray(array.toString()); } catch (JSONException invalid) { throw new IllegalArgumentException(invalid); } }
}
