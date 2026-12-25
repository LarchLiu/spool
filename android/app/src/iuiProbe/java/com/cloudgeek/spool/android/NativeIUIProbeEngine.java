package com.cloudgeek.spool.android;

/** 隔离式 Intelligent UI 验证所需的最小 QuickJS 入口。 */
public final class NativeIUIProbeEngine {
    static {
        System.loadLibrary("spool-iui-probe");
    }

    private NativeIUIProbeEngine() {}

    public static native long create(int memoryBytes, int stackBytes);

    public static native String evaluate(long handle, String source, int timeoutMillis);

    /** 私有持有可信表达式返回的函数，不暴露全局入口。 */
    public static native long retain(long handle, String trustedExpression, int timeoutMillis);

    /** 使用 JSON 位置参数数组调用私有持有的函数。 */
    public static native String call(long handle, long functionValue, String argsJson, int timeoutMillis);

    public static native void release(long handle, long functionValue);

    public static native void close(long handle);
}
