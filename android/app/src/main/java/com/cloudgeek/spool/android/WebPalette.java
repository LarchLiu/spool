package com.cloudgeek.spool.android;

/** 由 tools/generate-design-tokens.mjs 生成，请修改 ui/design-tokens.json，不要手工编辑。 */
class WebPalette {
    final int text;
    final int muted;
    final int subtle;
    final int line;
    final int green;
    final int primary;
    final int primaryHover;
    final int onPrimary;
    final int surface;
    final int sidebar;
    final int elevated;
    final int soft;
    final int hover;
    final int controlHover;
    final int controlActive;
    final int selected;
    final int input;
    final int header;
    final int atmosphere;
    final int borderStrong;
    final int error;
    final int errorBg;
    final int errorBorder;
    final int noticeBg;
    final int noticeText;
    final int notificationCompleted;
    final int notificationFailed;
    final int notificationApproval;
    final int shadow;
    final int track;
    final int thumb;
    WebPalette(boolean dark) {
        text = dark ? 0xffd0d0ce : 0xff30332e;
        muted = dark ? 0xff979795 : 0xff858981;
        subtle = dark ? 0xff777874 : 0xffa0a599;
        line = dark ? 0xff30302e : 0xffe5e6e0;
        green = dark ? 0xff46725a : 0xff304e3b;
        primary = dark ? 0xffca7657 : 0xffb74e2d;
        primaryHover = dark ? 0xffd78869 : 0xff963e25;
        onPrimary = dark ? 0xffffffff : 0xffffffff;
        surface = dark ? 0xff242423 : 0xffffffff;
        sidebar = dark ? 0xff1e1e1e : 0xfff5f5f2;
        elevated = dark ? 0xff2b2b29 : 0xffffffff;
        soft = dark ? 0xff30312e : 0xfff0f1eb;
        hover = dark ? 0xff2a2a29 : 0xffe9eae5;
        controlHover = dark ? 0xff3c3e37 : 0xffdce0d5;
        controlActive = dark ? 0xff494d41 : 0xffd0d7c8;
        selected = dark ? 0xff343433 : 0xffe2e3dd;
        input = dark ? 0xff272725 : 0xfffafbf7;
        header = dark ? 0xe6242423 : 0xd9ffffff;
        atmosphere = dark ? 0xff282925 : 0xfff8f9f5;
        borderStrong = dark ? 0xff41423d : 0xffdaddd3;
        error = dark ? 0xffedac90 : 0xffa14f32;
        errorBg = dark ? 0xff382b25 : 0xfffff6ef;
        errorBorder = dark ? 0xff614334 : 0xffecd6cb;
        noticeBg = dark ? 0xff393427 : 0xfff6f1df;
        noticeText = dark ? 0xffd2bd8a : 0xff8b7747;
        notificationCompleted = dark ? 0xff6ccc8b : 0xff21844a;
        notificationFailed = dark ? 0xffff8787 : 0xffd13e3e;
        notificationApproval = dark ? 0xffffb45c : 0xffbd650d;
        shadow = dark ? 0x45000000 : 0x16182416;
        track = dark ? 0xff464a43 : 0xffe5e9e1;
        thumb = dark ? 0xffe6e9e2 : 0xffffffff;
    }
    WebPalette(boolean dark, java.util.Map<String, String> colors) {
        WebPalette classic = new WebPalette(dark);
        text = color(colors, "--text", classic.text);
        muted = color(colors, "--muted", classic.muted);
        subtle = color(colors, "--subtle", classic.subtle);
        line = color(colors, "--line", classic.line);
        green = color(colors, "--green", classic.green);
        primary = color(colors, "--color-primary", classic.primary);
        primaryHover = color(colors, "--color-primary-hover", classic.primaryHover);
        onPrimary = color(colors, "--color-on-primary", classic.onPrimary);
        surface = color(colors, "--surface", classic.surface);
        sidebar = color(colors, "--sidebar", classic.sidebar);
        elevated = color(colors, "--elevated", classic.elevated);
        soft = color(colors, "--soft", classic.soft);
        hover = color(colors, "--hover", classic.hover);
        controlHover = color(colors, "--control-hover", classic.controlHover);
        controlActive = color(colors, "--control-active", classic.controlActive);
        selected = color(colors, "--selected", classic.selected);
        input = color(colors, "--input", classic.input);
        header = color(colors, "--header", classic.header);
        atmosphere = color(colors, "--atmosphere", classic.atmosphere);
        borderStrong = color(colors, "--border-strong", classic.borderStrong);
        error = color(colors, "--error-text", classic.error);
        errorBg = color(colors, "--error-bg", classic.errorBg);
        errorBorder = color(colors, "--error-border", classic.errorBorder);
        noticeBg = color(colors, "--notice-bg", classic.noticeBg);
        noticeText = color(colors, "--notice-text", classic.noticeText);
        notificationCompleted = color(colors, "--notification-completed", classic.notificationCompleted);
        notificationFailed = color(colors, "--notification-failed", classic.notificationFailed);
        notificationApproval = color(colors, "--notification-approval", classic.notificationApproval);
        shadow = color(colors, "--shadow", classic.shadow);
        track = color(colors, "--track", classic.track);
        thumb = color(colors, "--thumb", classic.thumb);
    }
    // 输入是已解析的 CSS 十六进制色；缺项保留对应明暗模式的经典精确值。
    private static int color(java.util.Map<String, String> colors, String name, int fallback) {
        String value = colors == null ? null : colors.get(name);
        if (value == null) return fallback;
        if (!value.matches("#(?:[a-fA-F0-9]{3}|[a-fA-F0-9]{4}|[a-fA-F0-9]{6}|[a-fA-F0-9]{8})"))
            throw new IllegalArgumentException("非法已解析颜色: " + name);
        String hex = value.substring(1);
        if (hex.length() <= 4) {
            StringBuilder expanded = new StringBuilder();
            for (int index = 0; index < hex.length(); index++)
                expanded.append(hex.charAt(index)).append(hex.charAt(index));
            hex = expanded.toString();
        }
        long bits = Long.parseLong(hex, 16);
        // CSS 的透明通道在末尾，Android 的透明通道在开头。
        return hex.length() == 8 ? (int) ((bits >>> 8) | ((bits & 0xffL) << 24))
                : (int) (0xff000000L | bits);
    }
}
