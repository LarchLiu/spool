package com.cloudgeek.spool.android;

/** 组合只读视图不是存储契约；运行时版本与系统结果永不持久化。 */
final class NativeAppearanceSnapshot {
    final String theme, textSize;
    final boolean dark, moreContrast, reduceMotion, reduceTransparency;
    final NativeAppearancePreferences.Snapshot preferences;
    final NativeAppearanceSystem.Signals system;
    final NativeThemePalette.Result themePalette;
    final WebPalette palette;
    final long sequence, paletteRevision, typographyRevision, layoutRevision;
    final boolean paletteChanged, typographyChanged, layoutChanged, shapeChanged, motionChanged;
    NativeAppearanceSnapshot(String theme, String textSize, boolean dark, NativeAppearancePreferences.Snapshot preferences,
            NativeAppearanceSystem.Signals system, long sequence, long paletteRevision, long typographyRevision, long layoutRevision,
            boolean paletteChanged, boolean typographyChanged, boolean layoutChanged, boolean shapeChanged, boolean motionChanged) {
        this(theme, textSize, dark, preferences, system, sequence, paletteRevision, typographyRevision, layoutRevision,
                paletteChanged, typographyChanged, layoutChanged, shapeChanged, motionChanged, null);
    }
    NativeAppearanceSnapshot(String theme, String textSize, boolean dark, NativeAppearancePreferences.Snapshot preferences,
            NativeAppearanceSystem.Signals system, long sequence, long paletteRevision, long typographyRevision, long layoutRevision,
            boolean paletteChanged, boolean typographyChanged, boolean layoutChanged, boolean shapeChanged, boolean motionChanged,
            NativeThemePalette.Result resolved) {
        this.theme = theme; this.textSize = textSize; this.dark = dark; this.preferences = preferences; this.system = system;
        moreContrast = system.moreContrast || preferences.value("accessibility", "contrast").equals("more");
        reduceMotion = system.reduceMotion || preferences.value("accessibility", "motion").equals("reduce");
        reduceTransparency = system.reduceTransparency || preferences.value("accessibility", "transparency").equals("reduce");
        themePalette = resolved == null ? NativeThemePalette.resolve(preferences, dark, moreContrast, reduceTransparency) : resolved;
        palette = themePalette.palette;
        this.sequence = sequence; this.paletteRevision = paletteRevision; this.typographyRevision = typographyRevision; this.layoutRevision = layoutRevision;
        this.paletteChanged = paletteChanged; this.typographyChanged = typographyChanged; this.layoutChanged = layoutChanged;
        this.shapeChanged = shapeChanged; this.motionChanged = motionChanged;
    }
}
