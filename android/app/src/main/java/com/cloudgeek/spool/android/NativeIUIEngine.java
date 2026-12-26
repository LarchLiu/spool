package com.cloudgeek.spool.android;

/** 仅供隔离服务持有的可信控制器；guest 无法访问 Java、JNI 或此对象。 */
final class NativeIUIEngine implements AutoCloseable {
    interface Sink { void emit(String json); }
    private static final Object NATIVE_LOCK = new Object();
    private static final int TRUSTED_MEMORY = 128 * 1024 * 1024, TRUSTED_STACK = 2 * 1024 * 1024;
    private static final int MAX_REQUEST_BYTES = 640 * 1024;
    private final Thread owner = Thread.currentThread();
    private long runtime, dispatcher;

    static {
        String hostLibrary = System.getProperty("spool.iui.library");
        if (hostLibrary == null || hostLibrary.isEmpty()) System.loadLibrary("spool-iui");
        else System.load(hostLibrary);
    }

    NativeIUIEngine(String trustedSource, Sink sink) {
        if (trustedSource == null || sink == null) throw new IllegalArgumentException("Missing trusted IUI runtime");
        synchronized (NATIVE_LOCK) {
            runtime = create(TRUSTED_MEMORY, TRUSTED_STACK);
            try {
                dispatcher = initialize(runtime, trustedSource, sink);
                if (dispatcher == 0) throw new IllegalStateException("IUI initializer returned no dispatcher");
            } catch (RuntimeException | Error failure) {
                close(runtime); runtime = 0;
                throw failure;
            }
        }
    }

    void request(String json) {
        checkThread();
        if (json == null || json.getBytes(java.nio.charset.StandardCharsets.UTF_8).length > MAX_REQUEST_BYTES)
            throw new IllegalArgumentException("IUI request byte limit");
        synchronized (NATIVE_LOCK) {
            if (runtime == 0) throw new IllegalStateException("IUI engine closed");
            // JSON 字符串参数不插入 JS 源码；协议与字段校验仍由可信 dispatcher 执行。
            String args = "[" + quote(json) + "]";
            String result = call(runtime, dispatcher, args, 30_000);
            if (!"ok".equals(result)) throw new IllegalStateException("IUI dispatcher did not complete");
        }
    }

    @Override public void close() {
        checkThread();
        synchronized (NATIVE_LOCK) {
            if (runtime == 0) return;
            long previous = runtime; runtime = 0; dispatcher = 0;
            // native close 同时释放可信控制器、所有 guest、私有句柄与 Sink 引用。
            close(previous);
        }
    }
    private void checkThread() {
        if (Thread.currentThread() != owner) throw new IllegalStateException("IUI engine must stay on its owner thread");
    }
    private static String quote(String value) {
        StringBuilder result = new StringBuilder(value.length() + 2).append('"');
        final char[] hex = "0123456789abcdef".toCharArray();
        for (int i = 0; i < value.length(); i++) {
            char unit = value.charAt(i);
            if (unit == '"' || unit == '\\') result.append('\\').append(unit);
            else if (unit < 32 || Character.isSurrogate(unit)) {
                result.append("\\u").append(hex[unit >>> 12]).append(hex[unit >>> 8 & 15]).append(hex[unit >>> 4 & 15]).append(hex[unit & 15]);
            } else result.append(unit);
        }
        return result.append('"').toString();
    }

    static native long create(int memoryBytes, int stackBytes);
    static native String evaluate(long handle, String source, int timeoutMillis);
    static native long retain(long handle, String trustedExpression, int timeoutMillis);
    static native String call(long handle, long functionValue, String argsJson, int timeoutMillis);
    static native void release(long handle, long functionValue);
    static native void close(long handle);
    private static native long initialize(long handle, String trustedSource, Sink sink);
}
