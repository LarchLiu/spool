package com.cloudgeek.spool.android;

import android.os.Handler;
import android.os.Looper;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.Set;

/** 已挂载且窗口可见的运行中计时标签共用一个主线程时钟。 */
final class NativeDurationClock {
    private static final Handler main = new Handler(Looper.getMainLooper());
    private static final Set<Runnable> labels = new LinkedHashSet<>();
    private static final Runnable tick = NativeDurationClock::refresh;

    private NativeDurationClock() {}

    static void watch(Runnable label, boolean active) {
        if (active) {
            if (labels.add(label) && labels.size() == 1) main.postDelayed(tick, 1000);
        } else if (labels.remove(label) && labels.isEmpty()) main.removeCallbacks(tick);
    }

    private static void refresh() {
        for (Runnable label : new ArrayList<>(labels)) if (labels.contains(label)) label.run();
        // 标签更新可能触发视图卸载，需要按剩余订阅决定是否继续计时。
        main.removeCallbacks(tick);
        if (!labels.isEmpty()) main.postDelayed(tick, 1000);
    }
}
