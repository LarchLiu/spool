package com.cloudgeek.spool.android;

import java.util.List;

/** 由 ui/theme-editor.json 生成；角色、文案键和预览变量不在 Android 手工复制。 */
final class NativeThemeEditorSettings {
    static final class Role {
        final String id, label, variable;
        final boolean advanced;
        Role(String id, String label, String variable, boolean advanced) {
            this.id = id; this.label = label; this.variable = variable; this.advanced = advanced;
        }
    }
    static final List<Role> ROLES = List.of(
        new Role("accent", "Accent color", "--color-primary", false),
        new Role("background", "Page background", "--surface", false),
        new Role("sidebar", "Sidebar background", "--sidebar", true),
        new Role("elevated", "Card background", "--elevated", true),
        new Role("input", "Input background", "--input", true),
        new Role("text", "Primary text", "--text", true),
        new Role("muted", "Secondary text", "--muted", true),
        new Role("border", "Control border", "--border-strong", true)
    );
}
