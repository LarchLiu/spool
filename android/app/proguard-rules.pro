# JNI exports in libspool-textmate resolve these names directly.
-keep class com.cloudgeek.spool.textmate.NativeOniguruma {
    private static native <methods>;
}

# 正式 IUI 的 JNI 符号和私有 Sink 回调使用这些固定名称。
-keep class com.cloudgeek.spool.android.NativeIUIEngine { *; }
-keep interface com.cloudgeek.spool.android.NativeIUIEngine$Sink { *; }
-keepclassmembers class * implements com.cloudgeek.spool.android.NativeIUIEngine$Sink {
    public void emit(java.lang.String);
}

# The gomobile AAR supplies its own keep rules for go.** and spoolnet.**.

# The offline Mermaid document exports bounded, self-contained SVG for native display.
-keepclassmembers class com.cloudgeek.spool.android.NativeMermaid$Bridge {
    @android.webkit.JavascriptInterface <methods>;
}
