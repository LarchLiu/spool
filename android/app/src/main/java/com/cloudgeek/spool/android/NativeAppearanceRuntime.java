package com.cloudgeek.spool.android;

import android.content.res.Configuration;
import android.util.DisplayMetrics;
import java.util.ArrayList;
import java.util.List;
import java.util.function.Consumer;

/** 同一提交先计算最终状态，再通知一次；形状与动效不冒充文字或布局变化。 */
final class NativeAppearanceRuntime {
    private final NativeTypographyRuntime typography;
    private final List<Consumer<NativeAppearanceSnapshot>> listeners = new ArrayList<>();
    private NativeAppearanceSnapshot snapshot;
    private String paletteKey, shapeKey, motionKey, statusKey;
    private long paletteRevision;
    private NativeThemeLibrary.Snapshot library;
    void library(NativeThemeLibrary.Snapshot library) { this.library = library; }
    NativeAppearanceRuntime(NativeTypographyRuntime typography) { this.typography = typography; }
    NativeAppearanceSnapshot snapshot() { NativeAppearancePreferences.requireMain(); return snapshot; }
    NativeAppearancePreferences.Subscription subscribe(Consumer<NativeAppearanceSnapshot> listener) {
        NativeAppearancePreferences.requireMain(); listeners.add(listener); return () -> { NativeAppearancePreferences.requireMain(); listeners.remove(listener); };
    }
    NativeAppearanceSnapshot refresh(String theme, NativeTypographyPreferences.Snapshot text,
            NativeAppearancePreferences.Snapshot preferences, NativeAppearanceSystem.Signals system,
            Configuration config, DisplayMetrics metrics, int width, String locale) {
        NativeAppearancePreferences.requireMain();
        boolean dark = theme.equals("dark") || theme.equals("system") && (config.uiMode & Configuration.UI_MODE_NIGHT_MASK) == Configuration.UI_MODE_NIGHT_YES;
        boolean more = system.moreContrast || preferences.value("accessibility", "contrast").equals("more");
        boolean transparent = system.reduceTransparency || preferences.value("accessibility", "transparency").equals("reduce");
        boolean motion = system.reduceMotion || preferences.value("accessibility", "motion").equals("reduce");
        boolean missing = preferences.value("palette", "theme_style").equals("custom")
                && library != null && library.missing(preferences.value("palette", "active_theme_id"));
        String palette = dark + "|" + missing + '|' + preferences.group("palette") + '|' + preferences.value("layout", "bubble_style")
                + '|' + preferences.value("code", "code_theme") + '|' + more + '|' + transparent;
        String shape = preferences.value("layout", "corner_style"), animation = Boolean.toString(motion);
        String status = theme + "|" + preferences.sequence + '|' + system.motionSupported + '|' + system.contrastSupported + '|' + system.transparencySupported
                + '|' + system.reduceMotion + '|' + system.moreContrast + '|' + system.reduceTransparency;
        typography.configure(preferences); typography.refresh(text, config, metrics, width, locale);
        boolean p = !palette.equals(paletteKey), t = snapshot == null || snapshot.typographyRevision != typography.revision();
        boolean l = snapshot == null || snapshot.layoutRevision != typography.layoutRevision();
        boolean s = !shape.equals(shapeKey), m = !animation.equals(motionKey);
        if (!p && !t && !l && !s && !m && status.equals(statusKey)) return snapshot;
        if (p) paletteRevision++;
        paletteKey = palette; shapeKey = shape; motionKey = animation; statusKey = status;
        NativeAppearanceSnapshot next = new NativeAppearanceSnapshot(theme, text.textSize, dark, preferences, system,
                snapshot == null ? 1 : snapshot.sequence + 1, paletteRevision, typography.revision(), typography.layoutRevision(), p, t, l, s, m,
                missing ? NativeThemePalette.resolve("spool", dark, "spool", java.util.Map.of(), java.util.Map.of(), more, transparent)
                        : p || snapshot == null ? null : snapshot.themePalette);
        snapshot = next;
        for (Consumer<NativeAppearanceSnapshot> listener : new ArrayList<>(listeners)) { if (snapshot != next) break; listener.accept(next); }
        return snapshot;
    }
}
