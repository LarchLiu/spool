package com.cloudgeek.spool.android;

/** 由 tools/generate-design-tokens.mjs 生成，请修改 ui/design-tokens.json，不要手工编辑。 仅解析浮点 sp 与相对度量，不执行 View 绑定或系统缩放。 */
final class NativeTypography {
    static final String DEFAULT_TEXT_SIZE = "normal";
    static final int NARROW_EDITOR_MAX_WIDTH = 720;
    static final float EDITOR_MIN_FONT_SIZE_SP = 16.0f;
    private static final String[] MODES = { "small", "normal", "large" };
    private static final String[] TIERS = { "xs", "sm", "md", "lg", "xl", "2xl", "3xl" };
    private static final String[] ROLE_NAMES = { "text.meta", "text.secondary", "text.label", "text.ui", "text.body", "text.input", "text.heading.sm", "text.heading.md", "text.heading.lg", "text.title", "text.code" };
    private static final float[][] FONT_SIZES = {
        { 11.0f, 12.0f, 13.0f },
        { 12.0f, 13.0f, 15.0f },
        { 13.0f, 14.0f, 16.0f },
        { 14.0f, 15.0f, 18.0f },
        { 16.0f, 18.0f, 21.0f },
        { 20.0f, 22.0f, 25.0f },
        { 24.0f, 26.0f, 29.0f }
    };
    private static final Role[] ROLES = {
        new Role("xs", 400, "sans-serif", 1.5f, 0.0f, "tertiary"),
        new Role("sm", 400, "sans-serif", 1.5f, 0.0f, "secondary"),
        new Role("sm", 500, "sans-serif", 1.5f, 0.0f, "primary"),
        new Role("md", 400, "sans-serif", 1.5f, 0.0f, "primary"),
        new Role("lg", 400, "sans-serif", 1.75f, 0.0f, "primary"),
        new Role("lg", 400, "sans-serif", 1.65f, 0.0f, "primary"),
        new Role("lg", 600, "sans-serif", 1.4f, 0.0f, "primary"),
        new Role("xl", 600, "sans-serif", 1.4f, 0.0f, "primary"),
        new Role("2xl", 600, "sans-serif", 1.25f, 0.0f, "primary"),
        new Role("3xl", 600, "sans-serif", 1.25f, 0.0f, "primary"),
        new Role("sm", 400, "monospace", 1.65f, 0.0f, "primary")
    };
    static String[] modes() { return MODES.clone(); }
    static String[] tiers() { return TIERS.clone(); }
    static String[] roles() { return ROLE_NAMES.clone(); }
    static String parseTextSize(String value) {
        for (String mode : MODES) if (mode.equals(value)) return mode;
        return DEFAULT_TEXT_SIZE;
    }
    static String fontFamily(String name) {
        if (name == null) throw new IllegalArgumentException("未知字体族");
        switch (name) {
            case "mono": return "monospace";
            case "serif": return "serif";
            case "system": return "sans-serif";
            default: throw new IllegalArgumentException("未知字体族: " + name);
        }
    }
    static String headingRole(int level) {
        switch (level) {
            case 1: return "text.heading.lg";
            case 2: return "text.heading.md";
            case 3: return "text.heading.sm";
            case 4: return "text.heading.sm";
            case 5: return "text.heading.sm";
            case 6: return "text.heading.sm";
            default: throw new IllegalArgumentException("未知标题级别: " + level);
        }
    }
    static float fontSize(String tier, String mode) { return FONT_SIZES[tierIndex(tier)][modeIndex(mode)]; }
    static TextStyle resolve(String role, String mode) { return resolve(role, mode, false, null); }
    static TextStyle resolve(String role, String mode, boolean narrowEditor, String color) {
        Role definition = ROLES[roleIndex(role)];
        float size = fontSize(definition.sizeTier, mode);
        if (narrowEditor && role.equals("text.input")) size = Math.max(size, EDITOR_MIN_FONT_SIZE_SP);
        String colorRole = color == null ? definition.colorRole : color;
        String colorName = colorName(colorRole);
        return new TextStyle(size, definition, colorRole, colorName);
    }
    static String colorName(String role) {
        if (role == null) throw new IllegalArgumentException("未知文字颜色角色");
        switch (role) {
            case "error": return "error";
            case "link": return "primary";
            case "onPrimary": return "onPrimary";
            case "primary": return "text";
            case "secondary": return "muted";
            case "tertiary": return "muted";
            default: throw new IllegalArgumentException("未知文字颜色角色: " + role);
        }
    }
    static int color(WebPalette palette, String role) {
        switch (colorName(role)) {
            case "error": return palette.error;
            case "primary": return palette.primary;
            case "onPrimary": return palette.onPrimary;
            case "text": return palette.text;
            case "muted": return palette.muted;
            default: throw new IllegalArgumentException("未知 WebPalette 字段");
        }
    }
    static float spacing(String name) {
        switch (name) {
            case "headingAfter": return 0.55f;
            case "headingBefore": return 1.2f;
            case "listItem": return 0.25f;
            case "paragraph": return 0.9f;
            default: throw new IllegalArgumentException("未知排版间距");
        }
    }
    static float cornerScale(String option) {
        if (option == null) throw new IllegalArgumentException("未知呈现选项");
        switch (option) {
            case "normal": return 1.0f;
            case "rounded": return 1.5f;
            case "subtle": return 0.5f;
            default: throw new IllegalArgumentException("未知呈现选项: " + option);
        }
    }
    static float densitySpacing(String option) {
        if (option == null) throw new IllegalArgumentException("未知呈现选项");
        switch (option) {
            case "comfortable": return 1.25f;
            case "compact": return 0.75f;
            case "normal": return 1.0f;
            default: throw new IllegalArgumentException("未知呈现选项: " + option);
        }
    }
    static float readingSpacing(String option) {
        if (option == null) throw new IllegalArgumentException("未知呈现选项");
        switch (option) {
            case "compact": return 1.5f;
            case "normal": return 1.75f;
            case "relaxed": return 1.9f;
            default: throw new IllegalArgumentException("未知呈现选项: " + option);
        }
    }
    static float readingWidth(String option) {
        if (option == null) throw new IllegalArgumentException("未知呈现选项");
        switch (option) {
            case "narrow": return 40.0f;
            case "normal": return 48.0f;
            case "wide": return 56.0f;
            default: throw new IllegalArgumentException("未知呈现选项: " + option);
        }
    }
    static float width(String name) {
        switch (name) {
            case "contentMaxWidth": return 900.0f;
            case "documentMaxWidth": return 900.0f;
            case "readingMaxWidth": return 48.0f;
            case "wideContentMaxWidth": return 900.0f;
            default: throw new IllegalArgumentException("未知阅读宽度");
        }
    }
    static String widthUnit(String name) {
        switch (name) {
            case "contentMaxWidth": return "px";
            case "documentMaxWidth": return "px";
            case "readingMaxWidth": return "em";
            case "wideContentMaxWidth": return "px";
            default: throw new IllegalArgumentException("未知阅读宽度");
        }
    }
    private static int modeIndex(String value) {
        if (value == null) throw new IllegalArgumentException("未知mode");
        switch (value) {
            case "small": return 0;
            case "normal": return 1;
            case "large": return 2;
            default: throw new IllegalArgumentException("未知mode: " + value);
        }
    }
    private static int tierIndex(String value) {
        if (value == null) throw new IllegalArgumentException("未知tier");
        switch (value) {
            case "xs": return 0;
            case "sm": return 1;
            case "md": return 2;
            case "lg": return 3;
            case "xl": return 4;
            case "2xl": return 5;
            case "3xl": return 6;
            default: throw new IllegalArgumentException("未知tier: " + value);
        }
    }
    private static int roleIndex(String value) {
        if (value == null) throw new IllegalArgumentException("未知role");
        switch (value) {
            case "text.meta": return 0;
            case "text.secondary": return 1;
            case "text.label": return 2;
            case "text.ui": return 3;
            case "text.body": return 4;
            case "text.input": return 5;
            case "text.heading.sm": return 6;
            case "text.heading.md": return 7;
            case "text.heading.lg": return 8;
            case "text.title": return 9;
            case "text.code": return 10;
            default: throw new IllegalArgumentException("未知role: " + value);
        }
    }
    private static final class Role {
        final String sizeTier, fontFamily, colorRole;
        final int fontWeight;
        final float lineHeight, letterSpacingEm;
        Role(String tier, int weight, String family, float height, float spacing, String color) {
            sizeTier = tier; fontWeight = weight; fontFamily = family; lineHeight = height; letterSpacingEm = spacing; colorRole = color;
        }
    }
    static final class TextStyle {
        final float fontSizeSp, lineHeight, letterSpacingEm;
        final int fontWeight;
        final String sizeTier, fontFamily, colorRole, colorName;
        TextStyle(float size, Role role, String color, String name) {
            fontSizeSp = size; sizeTier = role.sizeTier; fontWeight = role.fontWeight; fontFamily = role.fontFamily;
            lineHeight = role.lineHeight; letterSpacingEm = role.letterSpacingEm; colorRole = color; colorName = name;
        }
    }
}
