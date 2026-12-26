package com.cloudgeek.spool.android;

import android.app.UiModeManager;
import android.content.ComponentCallbacks;
import android.content.Context;
import android.content.res.Configuration;
import android.database.ContentObserver;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;
import android.provider.Settings;
import java.util.function.Consumer;

/** 可检测的系统信号订阅；平台未公开的透明度信号不冒充已支持。 */
final class NativeAppearanceSystem implements AutoCloseable {
    static final class Signals {
        final boolean reduceMotion, moreContrast, reduceTransparency;
        final boolean motionSupported, contrastSupported, transparencySupported;
        Signals(boolean reduceMotion, boolean moreContrast, boolean reduceTransparency,
                boolean motionSupported, boolean contrastSupported, boolean transparencySupported) {
            this.reduceMotion = reduceMotion; this.moreContrast = moreContrast; this.reduceTransparency = reduceTransparency;
            this.motionSupported = motionSupported; this.contrastSupported = contrastSupported; this.transparencySupported = transparencySupported;
        }
        static Signals defaults() { return new Signals(false, false, false, false, false, false); }
    }
    private final Context context;
    private final Consumer<Signals> listener;
    private final Handler main = new Handler(Looper.getMainLooper());
    private UiModeManager mode;
    private UiModeManager.ContrastChangeListener contrast;
    private boolean closed, observing, components;
    private final ContentObserver animations = new ContentObserver(main) {
        @Override public void onChange(boolean selfChange) { if (!closed) refresh(); }
    };
    private final ComponentCallbacks configuration = new ComponentCallbacks() {
        @Override public void onConfigurationChanged(Configuration config) { if (!closed) refresh(); }
        @Override public void onLowMemory() { }
    };
    NativeAppearanceSystem(Context context, Consumer<Signals> listener) {
        NativeAppearancePreferences.requireMain(); this.context = context; this.listener = listener;
        context.registerComponentCallbacks(configuration); components = true;
        try {
            for (String key : animationKeys()) context.getContentResolver().registerContentObserver(Settings.Global.getUriFor(key), false, animations);
            observing = true;
        } catch (RuntimeException unavailable) { context.getContentResolver().unregisterContentObserver(animations); }
        if (Build.VERSION.SDK_INT >= 34) {
            mode = context.getSystemService(UiModeManager.class);
            if (mode != null) {
                contrast = value -> { if (!closed) refresh(); };
                try { mode.addContrastChangeListener(main::post, contrast); }
                catch (RuntimeException unavailable) { contrast = null; }
            }
        }
    }
    Signals refresh() {
        NativeAppearancePreferences.requireMain();
        if (closed) return Signals.defaults();
        boolean motion = false, motionSupported = true;
        try {
            for (String key : animationKeys()) motion |= Settings.Global.getFloat(context.getContentResolver(), key, 1f) == 0f;
        } catch (RuntimeException unavailable) { motionSupported = false; motion = false; }
        boolean more = false, contrastSupported = false;
        if (Build.VERSION.SDK_INT >= 34 && mode != null) {
            try { more = mode.getContrast() > 0f; contrastSupported = true; }
            catch (RuntimeException unavailable) { /* 使用平台默认，不推断未公开能力。 */ }
        }
        Signals signals = new Signals(motion, more, false, motionSupported, contrastSupported, false);
        listener.accept(signals); return signals;
    }
    private static String[] animationKeys() { return new String[] {Settings.Global.ANIMATOR_DURATION_SCALE,
            Settings.Global.TRANSITION_ANIMATION_SCALE, Settings.Global.WINDOW_ANIMATION_SCALE}; }
    boolean isClosed() { return closed; }
    @Override public void close() {
        NativeAppearancePreferences.requireMain(); if (closed) return; closed = true;
        if (components) context.unregisterComponentCallbacks(configuration);
        if (observing) context.getContentResolver().unregisterContentObserver(animations);
        if (Build.VERSION.SDK_INT >= 34 && mode != null && contrast != null) mode.removeContrastChangeListener(contrast);
        main.removeCallbacksAndMessages(null);
    }
}
