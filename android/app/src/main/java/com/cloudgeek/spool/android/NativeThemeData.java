package com.cloudgeek.spool.android;

import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.Map;

/** 由 tools/generate-design-tokens.mjs 生成；经典基线来自 ui/design-tokens.json，主题差异来自 ui/themes。 */
final class NativeThemeData {
    private static final Map<String, String> CLASSIC_LIGHT = map(
        "--text", "#30332e",
        "--muted", "#858981",
        "--subtle", "#a0a599",
        "--line", "#e5e6e0",
        "--green", "#304e3b",
        "--color-primary", "#b74e2d",
        "--color-primary-hover", "#963e25",
        "--color-on-primary", "#fff",
        "--color-primary-focus", "color-mix(in srgb, var(--color-primary) 74%, var(--surface))",
        "--surface", "#fff",
        "--sidebar", "#f5f5f2",
        "--elevated", "#fff",
        "--soft", "#f0f1eb",
        "--hover", "#e9eae5",
        "--control-hover", "#dce0d5",
        "--control-active", "#d0d7c8",
        "--focus-ring", "var(--color-primary-focus)",
        "--selected", "#e2e3dd",
        "--input", "#fafbf7",
        "--header", "#ffffffd9",
        "--atmosphere", "#f8f9f5",
        "--border-strong", "#daddd3",
        "--shadow", "#18241616",
        "--error-bg", "#fff6ef",
        "--error-border", "#ecd6cb",
        "--error-text", "#a14f32",
        "--notice-bg", "#f6f1df",
        "--notice-text", "#8b7747",
        "--notification-completed", "#21844a",
        "--notification-failed", "#d13e3e",
        "--notification-approval", "#bd650d",
        "--track", "#e5e9e1",
        "--thumb", "#fff"
    );
    private static final Map<String, String> CLASSIC_DARK = map(
        "--text", "#d0d0ce",
        "--muted", "#979795",
        "--subtle", "#777874",
        "--line", "#30302e",
        "--green", "#46725a",
        "--color-primary", "#ca7657",
        "--color-primary-hover", "#d78869",
        "--color-on-primary", "#fff",
        "--color-primary-focus", "color-mix(in srgb, var(--color-primary) 74%, var(--surface))",
        "--surface", "#242423",
        "--sidebar", "#1e1e1e",
        "--elevated", "#2b2b29",
        "--soft", "#30312e",
        "--hover", "#2a2a29",
        "--control-hover", "#3c3e37",
        "--control-active", "#494d41",
        "--focus-ring", "var(--color-primary-focus)",
        "--selected", "#343433",
        "--input", "#272725",
        "--header", "#242423e6",
        "--atmosphere", "#282925",
        "--border-strong", "#41423d",
        "--shadow", "#00000045",
        "--error-bg", "#382b25",
        "--error-border", "#614334",
        "--error-text", "#edac90",
        "--notice-bg", "#393427",
        "--notice-text", "#d2bd8a",
        "--notification-completed", "#6ccc8b",
        "--notification-failed", "#ff8787",
        "--notification-approval", "#ffb45c",
        "--track", "#464a43",
        "--thumb", "#e6e9e2"
    );
    private static final Map<String, String> BINDINGS = map(
        "text", "--text",
        "muted", "--muted",
        "subtle", "--subtle",
        "line", "--line",
        "green", "--green",
        "primary", "--color-primary",
        "primaryHover", "--color-primary-hover",
        "onPrimary", "--color-on-primary",
        "surface", "--surface",
        "sidebar", "--sidebar",
        "elevated", "--elevated",
        "soft", "--soft",
        "hover", "--hover",
        "controlHover", "--control-hover",
        "controlActive", "--control-active",
        "selected", "--selected",
        "input", "--input",
        "header", "--header",
        "atmosphere", "--atmosphere",
        "borderStrong", "--border-strong",
        "error", "--error-text",
        "errorBg", "--error-bg",
        "errorBorder", "--error-border",
        "noticeBg", "--notice-bg",
        "noticeText", "--notice-text",
        "notificationCompleted", "--notification-completed",
        "notificationFailed", "--notification-failed",
        "notificationApproval", "--notification-approval",
        "shadow", "--shadow",
        "track", "--track",
        "thumb", "--thumb"
    );
    private static final Map<String, String> PAPER_LIGHT = map(
        "--atmosphere", "#FBF7EF",
        "--border-strong", "#D6C8B2",
        "--color-primary", "#9B603E",
        "--color-primary-hover", "#804C30",
        "--control-active", "#D6C7AD",
        "--control-hover", "#E0D3BE",
        "--elevated", "#FFFDF8",
        "--header", "#FDFBF7",
        "--hover", "#E9DFCE",
        "--input", "#FBF8F2",
        "--line", "#E6DDCE",
        "--muted", "#81796C",
        "--selected", "#E8D8C3",
        "--sidebar", "#F7F3EB",
        "--soft", "#F5F0E7",
        "--subtle", "#A49B8D",
        "--surface", "#FDFBF7",
        "--text", "#39352E",
        "--thumb", "#FFFDF8",
        "--track", "#E7DCCB"
    );
    private static final Map<String, String> PAPER_DARK = map(
        "--atmosphere", "#2E281F",
        "--border-strong", "#514535",
        "--color-primary", "#C7956F",
        "--color-primary-hover", "#D5A581",
        "--control-active", "#574832",
        "--control-hover", "#493D2D",
        "--elevated", "#302B23",
        "--header", "#29251F",
        "--hover", "#332D24",
        "--input", "#2D281F",
        "--line", "#3D352A",
        "--muted", "#A79C8A",
        "--selected", "#473A2C",
        "--sidebar", "#221F19",
        "--soft", "#393126",
        "--subtle", "#807564",
        "--surface", "#29251F",
        "--text", "#DED5C7",
        "--thumb", "#DED3BE",
        "--track", "#4A4031"
    );
    private static final Map<String, String> MIST_LIGHT = map(
        "--atmosphere", "#EEF5FA",
        "--border-strong", "#C8D6E0",
        "--color-primary", "#4C718C",
        "--color-primary-hover", "#3B5D76",
        "--control-active", "#C4D6E4",
        "--control-hover", "#D2E1EC",
        "--elevated", "#FAFCFE",
        "--header", "#F5F9FC",
        "--hover", "#E1EBF2",
        "--input", "#F0F6FA",
        "--line", "#DCE5EA",
        "--muted", "#788892",
        "--selected", "#D5E4EF",
        "--sidebar", "#E9F0F5",
        "--soft", "#E7EFF5",
        "--subtle", "#9BA9B2",
        "--surface", "#F5F9FC",
        "--text", "#303A42",
        "--thumb", "#FAFCFE",
        "--track", "#DCE7EF"
    );
    private static final Map<String, String> MIST_DARK = map(
        "--atmosphere", "#23303B",
        "--border-strong", "#3A5061",
        "--color-primary", "#83A9C4",
        "--color-primary-hover", "#94B9D3",
        "--control-active", "#405C70",
        "--control-hover", "#354B5C",
        "--elevated", "#27323B",
        "--header", "#202A32",
        "--hover", "#293741",
        "--input", "#232F38",
        "--line", "#2C3A45",
        "--muted", "#95A7B4",
        "--selected", "#344A5B",
        "--sidebar", "#1A232B",
        "--soft", "#2C3B47",
        "--subtle", "#6E8392",
        "--surface", "#202A32",
        "--text", "#D0DBE2",
        "--thumb", "#DCE7EF",
        "--track", "#3B4D5B"
    );
    private static final Map<String, String> FOREST_LIGHT = map(
        "--atmosphere", "#EEF6E9",
        "--border-strong", "#C8D8BE",
        "--color-primary", "#4B7356",
        "--color-primary-hover", "#3B5E44",
        "--control-active", "#C3D5B7",
        "--control-hover", "#D2E1C8",
        "--elevated", "#FAFDF8",
        "--header", "#F5FAF3",
        "--hover", "#E1EBD9",
        "--input", "#F0F6EC",
        "--line", "#DBE5D9",
        "--muted", "#7A8A7B",
        "--selected", "#D6E5CF",
        "--sidebar", "#EAF1E6",
        "--soft", "#E7EFDF",
        "--subtle", "#9EAD9D",
        "--surface", "#F5FAF3",
        "--text", "#303C33",
        "--thumb", "#FAFDF8",
        "--track", "#DCE8D4"
    );
    private static final Map<String, String> FOREST_DARK = map(
        "--atmosphere", "#263225",
        "--border-strong", "#40563A",
        "--color-primary", "#8BB580",
        "--color-primary-hover", "#9FC794",
        "--control-active", "#455C3C",
        "--control-hover", "#3C5035",
        "--elevated", "#29342A",
        "--header", "#222C22",
        "--hover", "#2B392A",
        "--input", "#253025",
        "--line", "#303E2D",
        "--muted", "#98AB94",
        "--selected", "#3B5035",
        "--sidebar", "#1C251B",
        "--soft", "#2F3D2C",
        "--subtle", "#74866D",
        "--surface", "#222C22",
        "--text", "#D2DED0",
        "--thumb", "#DCE8D4",
        "--track", "#40513B"
    );
    private static final Map<String, String> GRAPHITE_LIGHT = map(
        "--atmosphere", "#F2F2F2",
        "--border-strong", "#D1D1D1",
        "--color-primary", "#626262",
        "--color-primary-hover", "#4F4F4F",
        "--control-active", "#CCCCCC",
        "--control-hover", "#D9D9D9",
        "--elevated", "#FDFDFD",
        "--header", "#F8F8F8",
        "--hover", "#E5E5E5",
        "--input", "#F4F4F4",
        "--line", "#E2E2E2",
        "--muted", "#828282",
        "--selected", "#DFDFDF",
        "--sidebar", "#EEEEEE",
        "--soft", "#EAEAEA",
        "--subtle", "#A2A2A2",
        "--surface", "#F8F8F8",
        "--text", "#343434",
        "--thumb", "#FDFDFD",
        "--track", "#DFDFDF"
    );
    private static final Map<String, String> GRAPHITE_DARK = map(
        "--atmosphere", "#2A2A2A",
        "--border-strong", "#454545",
        "--color-primary", "#AAAAAA",
        "--color-primary-hover", "#BDBDBD",
        "--control-active", "#4D4D4D",
        "--control-hover", "#404040",
        "--elevated", "#2C2C2C",
        "--header", "#242424",
        "--hover", "#2E2E2E",
        "--input", "#282828",
        "--line", "#343434",
        "--muted", "#9B9B9B",
        "--selected", "#3F3F3F",
        "--sidebar", "#1D1D1D",
        "--soft", "#333333",
        "--subtle", "#777777",
        "--surface", "#242424",
        "--text", "#D5D5D5",
        "--thumb", "#E5E5E5",
        "--track", "#474747"
    );
    static Map<String, String> classic(boolean dark) {
        return dark ? CLASSIC_DARK : CLASSIC_LIGHT;
    }
    static Map<String, String> overrides(String style, boolean dark) {
        if (style == null) throw new IllegalArgumentException("未知主题");
        switch (style) {
            case "spool": return Collections.emptyMap();
            case "paper": return dark ? PAPER_DARK : PAPER_LIGHT;
            case "mist": return dark ? MIST_DARK : MIST_LIGHT;
            case "forest": return dark ? FOREST_DARK : FOREST_LIGHT;
            case "graphite": return dark ? GRAPHITE_DARK : GRAPHITE_LIGHT;
            default: throw new IllegalArgumentException("未知主题: " + style);
        }
    }
    static Map<String, String> bindings() { return BINDINGS; }
    private static Map<String, String> map(String... entries) {
        Map<String, String> values = new LinkedHashMap<>();
        for (int index = 0; index < entries.length; index += 2)
            values.put(entries[index], entries[index + 1]);
        return Collections.unmodifiableMap(values);
    }
    private NativeThemeData() {}
}
