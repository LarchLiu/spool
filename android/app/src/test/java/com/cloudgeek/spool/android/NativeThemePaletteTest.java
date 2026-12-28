package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import com.google.gson.GsonBuilder;
import com.google.gson.JsonArray;
import com.google.gson.JsonElement;
import com.google.gson.JsonObject;
import com.google.gson.JsonParser;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.junit.Test;

/** 纯 JVM 验证完整语义对比度矩阵，不依赖 Android 控件或 CSS 执行环境。 */
public class NativeThemePaletteTest {
    private NativeThemePalette.Result resolve(String style, boolean dark, boolean more) {
        return NativeThemePalette.resolve(style, dark, "spool", Map.of(), Map.of(), more, false);
    }
    @Test public void fiveBuiltinsPassBothModesAndContrastLevels() {
        for (String style : List.of("spool", "paper", "mist", "forest", "graphite"))
            for (boolean dark : new boolean[] {false, true}) for (boolean more : new boolean[] {false, true}) {
                NativeThemePalette.Result palette = resolve(style, dark, more);
                assertFalse(style + "/" + dark + "/" + more, palette.fallback);
                assertTrue(palette.conflicts.isEmpty());
                assertTrue(NativeThemePalette.audit(palette.colors, more).isEmpty());
                assertEquals(style, palette.effectiveBase); assertEquals(dark, palette.dark);
                for (String css : NativeThemeData.bindings().values()) assertTrue(css, palette.colors.containsKey(css));
                assertEquals(palette.colors.get("--focus-ring"), palette.colors.get("--color-primary-focus"));
            }
    }
    @Test public void ordinaryFramesRetainRawBordersWhileControlsAndMoreContrastStayCalibrated() {
        for (String style : List.of("spool", "paper", "mist", "forest", "graphite"))
            for (boolean dark : new boolean[] {false, true}) {
                Map<String, String> raw = new LinkedHashMap<>(NativeThemeData.classic(dark));
                raw.putAll(NativeThemeData.overrides(style, dark));
                String frame = NativeThemePalette.expressions(raw).get("--border-strong");
                NativeThemePalette.Result ordinary = resolve(style, dark, false), enhanced = resolve(style, dark, true);
                assertEquals(style + "/" + dark, frame, ordinary.colors.get("--border-strong"));
                assertEquals(ordinary.color("--border-strong"), ordinary.palette.borderStrong);
                assertNotEquals(frame, ordinary.colors.get("--control-border-strong"));
                assertEquals(enhanced.colors.get("--control-border-strong"), enhanced.colors.get("--border-strong"));
                assertEquals(ordinary.colors.get("--control-border-strong"), enhanced.colors.get("--border-strong"));
                for (String background : List.of("--surface", "--input", "--elevated")) {
                    assertTrue(NativePaletteColor.contrastRatio(ordinary.colors.get("--control-border-strong"), ordinary.colors.get(background)) >= 3);
                    assertTrue(NativePaletteColor.contrastRatio(enhanced.colors.get("--border-strong"), enhanced.colors.get(background)) >= 3);
                }
            }
    }
    @Test public void customSeedsAreDerivedAndAuditedIncludingBlackWhiteGrayAndSaturatedColors() {
        for (String seed : List.of("#000000", "#FFFFFF", "#808080", "#00FF00", "#FF00FF", "#0000FF"))
            for (boolean dark : new boolean[] {false, true}) {
                Map<String, String> roles = Map.of("background", seed, "accent", seed.equals("#000000") ? "#FFFFFF" : "#000000");
                NativeThemePalette.Result palette = NativeThemePalette.resolve("custom", dark, "spool", roles, roles, false, false);
                assertTrue(NativeThemePalette.audit(palette.colors, false).isEmpty());
                assertEquals(!palette.conflicts.isEmpty(), palette.fallback);
                if (!palette.fallback) {
                    assertEquals(seed, palette.colors.get("--surface"));
                    assertEquals(seed, palette.colors.get("--elevated"));
                    assertEquals(palette.colors.get("--control-active"), palette.colors.get("--line"));
                    assertEquals(palette.colors.get("--control-active"), palette.colors.get("--border-strong"));
                    assertEquals(palette.colors.get("--control-hover"), palette.colors.get("--track"));
                }
            }
    }
    @Test public void onlyBadVariantFallsBackWithoutMutatingOrAccumulatingTheOriginal() {
        Map<String, String> light = new LinkedHashMap<>(Map.of("background", "#FFFFFF", "text", "#FFFFFF", "border", "#FFFFFF"));
        Map<String, String> dark = new LinkedHashMap<>(Map.of("background", "#000000", "accent", "#FFFFFF", "text", "#FFFFFF"));
        Map<String, String> beforeLight = new LinkedHashMap<>(light), beforeDark = new LinkedHashMap<>(dark);
        NativeThemePalette.Result bad = NativeThemePalette.resolve("custom", false, "paper", light, dark, false, false);
        assertTrue(bad.fallback); assertFalse(bad.conflicts.isEmpty());
        assertEquals(resolve("paper", false, false).colors, bad.colors);
        assertTrue(bad.conflicts.stream().anyMatch(row -> row.id.equals("text.surface")));
        assertTrue(bad.conflicts.stream().anyMatch(row -> row.id.equals("border.surface")));
        for (NativeThemePalette.Conflict conflict : bad.conflicts) {
            assertTrue(conflict.ratio < conflict.target); assertNotNull(conflict.suggestion);
            assertTrue(conflict.suggestion.startsWith("#"));
        }
        NativeThemePalette.Result good = NativeThemePalette.resolve("custom", true, "paper", light, dark, false, false);
        assertFalse(good.fallback); assertEquals("#000000", good.colors.get("--surface")); assertEquals("#FFFFFF", good.colors.get("--text"));
        assertEquals(beforeLight, light); assertEquals(beforeDark, dark);
        assertEquals(good.colors, NativeThemePalette.resolve("custom", true, "paper", light, dark, false, false).colors);
        try { good.colors.put("--surface", "#FFFFFF"); fail("颜色结果必须不可变"); } catch (UnsupportedOperationException expected) { }
        try { bad.conflicts.clear(); fail("冲突结果必须不可变"); } catch (UnsupportedOperationException expected) { }
    }
    @Test public void explicitRolesAreNeverSilentlyAdjustedAndPrimaryTextMayBecomeDark() {
        Map<String, String> roles = Map.of("background", "#000000", "accent", "#FFFFFF", "sidebar", "#010101", "elevated", "#020202",
                "input", "#030303", "text", "#FFFFFF", "muted", "#EEEEEE", "border", "#999999");
        NativeThemePalette.Result palette = NativeThemePalette.resolve("custom", true, "spool", Map.of(), roles, false, true);
        assertFalse(palette.fallback);
        for (String role : List.of("sidebar", "elevated", "input", "text", "muted", "border"))
            assertEquals(roles.get(role), palette.colors.get(role.equals("border") ? "--border-strong" : "--" + role));
        assertEquals(roles.get("border"), palette.colors.get("--control-border-strong"));
        assertEquals("#000000", palette.colors.get("--header"));
        assertTrue(NativePaletteColor.contrastRatio(palette.colors.get("--color-on-primary"), "#FFFFFF") >= 4.5);
        assertNotEquals("#FFFFFF", palette.colors.get("--color-on-primary"));
    }
    @Test public void invalidExplicitBordersKeepPublicConflictRolesAndBuiltinFallback() {
        Map<String, String> roles = Map.of("background", "#FFFFFF", "accent", "#000000", "border", "#FFFFFF");
        NativeThemePalette.Result palette = NativeThemePalette.resolve("custom", false, "paper", roles, Map.of(), false, false);
        assertTrue(palette.fallback);
        assertEquals(resolve("paper", false, false).colors, palette.colors);
        assertEquals(3, palette.conflicts.size());
        for (NativeThemePalette.Conflict conflict : palette.conflicts) {
            assertTrue(List.of("border.surface", "border.input", "border.elevated").contains(conflict.id));
            assertEquals("--border-strong", conflict.foreground);
            assertEquals(3, conflict.target, 0);
            assertNotNull(conflict.suggestion);
            assertTrue(NativePaletteColor.contrastRatio(conflict.suggestion, "#FFFFFF") >= 3);
        }
    }
    @Test public void expressionsRejectUnknownReferencesCyclesAndExecutableCss() {
        assertEquals("#808080", NativeThemePalette.expressions(Map.of("--a", "#000", "--b", "#FFF", "--c", "color-mix(in srgb, var(--a) 50%, var(--b))")).get("--c"));
        for (Map<String, String> raw : List.of(Map.of("--a", "var(--missing)"), Map.of("--a", "var(--b)", "--b", "var(--a)"),
                Map.of("--a", "url(https://invalid.example/color)"), Map.of("--a", "red"))) {
            try { NativeThemePalette.expressions(raw); fail("只允许受限的声明式表达式"); } catch (IllegalArgumentException expected) { }
        }
    }
    private static Map<String, String> fixtureRoles(JsonObject fixture, String name) {
        Map<String, String> roles = new LinkedHashMap<>();
        if (fixture.has(name)) for (Map.Entry<String, JsonElement> entry : fixture.getAsJsonObject(name).entrySet()) roles.put(entry.getKey(), entry.getValue().getAsString());
        return roles;
    }
    @Test public void sharedInputsExportActualResolvedNativePalettesForCrossClientParity() throws Exception {
        Path root = Path.of("").toAbsolutePath();
        while (root != null && !Files.isRegularFile(root.resolve("ui/theme-palette-cases.json"))) root = root.getParent();
        assertNotNull("必须存在共享主题输入夹具", root);
        JsonObject fixture;
        try (var reader = Files.newBufferedReader(root.resolve("ui/theme-palette-cases.json"), StandardCharsets.UTF_8)) { fixture = JsonParser.parseReader(reader).getAsJsonObject(); }
        assertEquals(1, fixture.get("version").getAsInt());
        JsonArray outputs = new JsonArray(); int builtinCases = 0;
        for (JsonElement element : fixture.getAsJsonArray("cases")) {
            JsonObject input = element.getAsJsonObject(); String style = input.get("style").getAsString();
            boolean dark = input.get("dark").getAsBoolean(), more = input.has("more") && input.get("more").getAsBoolean();
            NativeThemePalette.Result result = NativeThemePalette.resolve(style, dark, input.has("base") ? input.get("base").getAsString() : "spool",
                    fixtureRoles(input, "light"), fixtureRoles(input, "night"), more, input.has("reduce") && input.get("reduce").getAsBoolean());
            assertTrue(input.get("id").getAsString(), NativeThemePalette.audit(result.colors, more).isEmpty());
            assertEquals(!result.conflicts.isEmpty(), result.fallback);
            if (!style.equals("custom")) { builtinCases++; assertFalse(result.fallback); }
            JsonObject row = new JsonObject(); row.addProperty("id", input.get("id").getAsString()); row.add("input", input.deepCopy());
            JsonObject colors = new JsonObject(); result.colors.forEach(colors::addProperty); row.add("colors", colors); row.addProperty("fallback", result.fallback);
            row.addProperty("base", result.effectiveBase); row.addProperty("mode", result.dark ? "dark" : "light");
            JsonArray conflicts = new JsonArray();
            for (NativeThemePalette.Conflict conflict : result.conflicts) {
                JsonObject value = new JsonObject(); value.addProperty("id", conflict.id); value.addProperty("foreground", conflict.foreground); value.addProperty("background", conflict.background);
                value.addProperty("ratio", conflict.ratio); value.addProperty("target", conflict.target); value.addProperty("suggestion", conflict.suggestion); conflicts.add(value);
            }
            row.add("conflicts", conflicts); outputs.add(row);
        }
        assertEquals(20, builtinCases); assertTrue(outputs.size() >= 28);
        JsonObject output = new JsonObject(); output.addProperty("version", 1); output.add("cases", outputs);
        String encoded = new GsonBuilder().serializeNulls().setPrettyPrinting().create().toJson(output) + "\n";
        int impossible = 0;
        for (JsonElement row : JsonParser.parseString(encoded).getAsJsonObject().getAsJsonArray("cases"))
            for (JsonElement item : row.getAsJsonObject().getAsJsonArray("conflicts")) {
                JsonObject conflict = item.getAsJsonObject(); assertTrue("不可达建议也必须保留显式 null 字段", conflict.has("suggestion"));
                if (conflict.get("suggestion").isJsonNull()) impossible++;
            }
        assertTrue("灰色增强夹具包含没有单背景可行解的情况", impossible > 0);
        String artifacts = System.getProperty("spool.ui.artifacts");
        if (artifacts != null && !artifacts.isEmpty()) {
            Path directory = Path.of(artifacts); Files.createDirectories(directory);
            Files.writeString(directory.resolve("theme-palette-parity.json"), encoded, StandardCharsets.UTF_8);
        }
    }
    @Test public void impossibleAcrossTargetsRetainTheOriginalButSuggestionsAreDeterministic() {
        assertEquals("#808080", NativeThemePalette.readableAcross("#808080", List.of("#000000", "#FFFFFF"), 7));
        assertEquals("#FFFFFF", NativeThemePalette.readableAcross("#ffffff", List.of("#000000"), 4.5));
        String suggestion = NativeThemePalette.readableAcross("#AAAAAA", List.of("#FFFFFF"), 4.5);
        assertTrue(NativePaletteColor.contrastRatio(suggestion, "#FFFFFF") >= 4.5);
        assertEquals(suggestion, NativeThemePalette.readableAcross("#AAAAAA", List.of("#FFFFFF"), 4.5));
    }
}
