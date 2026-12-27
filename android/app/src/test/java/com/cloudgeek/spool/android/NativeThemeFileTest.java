package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import com.google.gson.JsonElement;
import com.google.gson.JsonObject;
import com.google.gson.JsonParser;
import com.google.gson.JsonPrimitive;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Locale;
import org.junit.Test;

/** 普通 JUnit 测试，与 Web 读取同一组独立声明的有效及拒绝向量。 */
public class NativeThemeFileTest {
    private static final String[] ROLES = {
            "accent", "background", "sidebar", "elevated", "input", "text", "muted", "border"
    };
    private static final String MINIMAL = "{\"version\":1,\"name\":\"主题\",\"base\":\"spool\"}";

    private static JsonObject fixtures() throws Exception {
        Path root = Path.of("").toAbsolutePath();
        while (root != null && !Files.isRegularFile(root.resolve("android/settings.gradle"))) root = root.getParent();
        if (root == null) throw new IllegalStateException("未找到仓库根目录");
        try (var reader = Files.newBufferedReader(root.resolve("ui/theme-file-fixtures.json"), StandardCharsets.UTF_8)) {
            return JsonParser.parseReader(reader).getAsJsonObject();
        }
    }

    private static String quote(String value) {
        return new JsonPrimitive(value).toString();
    }

    private static String theme(String name) {
        return "{\"version\":1,\"name\":" + quote(name) + ",\"base\":\"spool\"}";
    }

    private static String version(String value) {
        return "{\"version\":" + value + ",\"name\":\"主题\",\"base\":\"spool\"}";
    }

    private static String withColors(String variant, String contents) {
        return MINIMAL.substring(0, MINIMAL.length() - 1) + ",\"" + variant + "\":{" + contents + "}}";
    }

    // 不依赖 Gson 是否转义代理项，显式构造每个 UTF-16 单元的 JSON Unicode 转义。
    private static String escaped(String value) {
        StringBuilder result = new StringBuilder("\"");
        for (int index = 0; index < value.length(); index++) {
            result.append(String.format(Locale.ROOT, "\\u%04x", (int) value.charAt(index)));
        }
        return result.append('"').toString();
    }

    private static JsonObject actual(NativeThemeFile.Theme theme) {
        JsonObject result = new JsonObject();
        result.addProperty("version", theme.version);
        result.addProperty("name", theme.name);
        result.addProperty("base", theme.base);
        if (theme.light != null) {
            JsonObject colors = new JsonObject();
            theme.light.forEach(colors::addProperty);
            result.add("light", colors);
        }
        if (theme.dark != null) {
            JsonObject colors = new JsonObject();
            theme.dark.forEach(colors::addProperty);
            result.add("dark", colors);
        }
        return result;
    }

    @Test public void sharedValidDeclarativeVectors() throws Exception {
        for (JsonElement element : fixtures().getAsJsonArray("valid")) {
            JsonObject vector = element.getAsJsonObject();
            assertEquals(vector.get("id").getAsString(), vector.get("expected"),
                    actual(NativeThemeFile.parse(vector.get("text").getAsString())));
        }
    }

    @Test public void sharedInvalidDeclarativeVectors() throws Exception {
        for (JsonElement element : fixtures().getAsJsonArray("invalid")) {
            JsonObject vector = element.getAsJsonObject();
            assertThrows(vector.get("id").getAsString(), IllegalArgumentException.class,
                    () -> NativeThemeFile.parse(vector.get("text").getAsString()));
        }
    }

    @Test public void mapsAreImmutableAndOmittedVariantsStayNull() {
        NativeThemeFile.Theme absent = NativeThemeFile.parse(MINIMAL);
        assertNull(absent.light);
        assertNull(absent.dark);
        NativeThemeFile.Theme first = NativeThemeFile.parse(
                MINIMAL.substring(0, MINIMAL.length() - 1) + ",\"light\":{\"accent\":\"#abcdef\"},\"dark\":{}}");
        NativeThemeFile.Theme second = NativeThemeFile.parse(withColors("dark", ""));
        assertNotSame(first.dark, second.dark);
        assertEquals("#ABCDEF", first.light.get("accent"));
        assertTrue(first.dark.isEmpty());
        assertThrows(UnsupportedOperationException.class, () -> first.light.put("accent", "#000000"));
        assertThrows(UnsupportedOperationException.class, () -> first.dark.put("border", "#000000"));
        assertThrows(UnsupportedOperationException.class, () -> first.light.entrySet().iterator().next().setValue("#000000"));
        assertThrows(UnsupportedOperationException.class, () -> first.light.clear());
        assertEquals("#ABCDEF", first.light.get("accent"));
    }

    @Test public void utf8ByteLimitIncludesOriginalWhitespaceNotUtf16Length() {
        for (String name : new String[] {"A", "🌲".repeat(64), "　".repeat(21_800) + "🌲"}) {
            String body = theme(name);
            String padded = body + " ".repeat(65_536 - body.getBytes(StandardCharsets.UTF_8).length);
            assertEquals(65_536, padded.getBytes(StandardCharsets.UTF_8).length);
            assertEquals(name.startsWith("　") ? "🌲" : name, NativeThemeFile.parse(padded).name);
            assertThrows(IllegalArgumentException.class, () -> NativeThemeFile.parse(padded + " "));
            if (!name.equals("A")) assertTrue((padded + " ").length() < 65_536);
        }
        assertThrows(IllegalArgumentException.class, () -> NativeThemeFile.parse(" ".repeat(65_537)));
    }

    @Test public void nameLimitCountsCodePointsNotUtf16OrGraphemes() {
        for (String unit : new String[] {"A", "中", "🌲", "é"}) {
            int maximum = unit.equals("é") ? 32 : 64;
            String name = unit.repeat(maximum);
            assertEquals(name, NativeThemeFile.parse(theme(name)).name);
            assertThrows(IllegalArgumentException.class, () -> NativeThemeFile.parse(theme(name + "A")));
        }
    }

    @Test public void everyCcControlIsRejectedBeforeTrimmingName() {
        for (int point = 0; point <= 0x9f; point++) {
            if (point > 0x1f && point < 0x7f) continue;
            String control = Character.toString((char) point);
            for (String name : new String[] {control + "主题", "主" + control + "题", "主题" + control}) {
                assertThrows(IllegalArgumentException.class, () -> NativeThemeFile.parse(theme(name)));
            }
        }
    }

    @Test public void trimWhitespaceMatchesWebWithoutRemovingOtherFormatCharacters() {
        int[] spaces = {0x20, 0xa0, 0x1680, 0x2000, 0x2001, 0x2002, 0x2003, 0x2004, 0x2005,
                0x2006, 0x2007, 0x2008, 0x2009, 0x200a, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff};
        for (int point : spaces) {
            String space = Character.toString((char) point);
            assertEquals("主题", NativeThemeFile.parse(theme(space.repeat(80) + "主题" + space)).name);
            assertThrows(IllegalArgumentException.class, () -> NativeThemeFile.parse(theme(space.repeat(80))));
        }
        for (int point : new int[] {0x180e, 0x200b, 0x2060}) {
            String name = Character.toString((char) point) + "主题";
            assertEquals(name, NativeThemeFile.parse(theme(name)).name);
        }
    }

    @Test public void rawAndEscapedUnpairedSurrogatesAreRejectedInEveryStringPosition() {
        String high = Character.toString((char) 0xd800), low = Character.toString((char) 0xdfff);
        for (String value : new String[] {high, low, high + "X", "X" + low, low + high, "🌲" + high}) {
            for (String token : new String[] {'"' + value + '"', escaped(value)}) {
                String[] documents = {
                        "{\"version\":1,\"name\":" + token + ",\"base\":\"spool\"}",
                        "{\"version\":1,\"name\":\"主题\",\"base\":" + token + "}",
                        MINIMAL.substring(0, MINIMAL.length() - 1) + "," + token + ":{}}",
                        withColors("light", token + ":\"#123456\""),
                        withColors("dark", "\"accent\":" + token)
                };
                for (String document : documents) {
                    assertThrows(IllegalArgumentException.class, () -> NativeThemeFile.parse(document));
                }
            }
        }
    }

    @Test public void everyRoleInBothVariantsRequiresOpaqueSixDigitHex() {
        String[] invalid = {"#123", "#1234", "#123456ff", "#123456\n", "#123456\r", "#123456 ",
                " #123456", "#123456 ", "red", "url(a)", "var(--a)", "rgb(1,2,3)", "#12345g"};
        for (String variant : new String[] {"light", "dark"}) {
            for (String role : ROLES) {
                NativeThemeFile.Theme parsed = NativeThemeFile.parse(withColors(variant, quote(role) + ":\"#aBc123\""));
                assertEquals("#ABC123", (variant.equals("light") ? parsed.light : parsed.dark).get(role));
                for (String color : invalid) {
                    String document = withColors(variant, quote(role) + ":" + quote(color));
                    assertThrows(IllegalArgumentException.class, () -> NativeThemeFile.parse(document));
                }
                for (String token : new String[] {"null", "123", "[]", "{}"}) {
                    String document = withColors(variant, quote(role) + ":" + token);
                    assertThrows(IllegalArgumentException.class, () -> NativeThemeFile.parse(document));
                }
            }
        }
    }

    @Test public void duplicateKeysAreComparedAfterUnicodeEscapeDecodingAtBothLevels() {
        for (String key : new String[] {"version", "name", "base", "light", "dark"}) {
            String value = key.equals("version") ? "1" : key.equals("name") ? "\"主题\""
                    : key.equals("base") ? "\"spool\"" : "{}";
            String original = key.equals("light") || key.equals("dark") ? withColors(key, "") : MINIMAL;
            String document = original.substring(0, original.length() - 1) + "," + escaped(key) + ":" + value + "}";
            assertThrows(IllegalArgumentException.class, () -> NativeThemeFile.parse(document));
        }
        for (String variant : new String[] {"light", "dark"}) {
            for (String role : ROLES) {
                String document = withColors(variant, quote(role) + ":\"#123456\"," + escaped(role) + ":\"#654321\"");
                assertThrows(IllegalArgumentException.class, () -> NativeThemeFile.parse(document));
            }
        }
    }

    @Test public void deeplyNestedValuesWithinByteLimitNeverOverflowStack() {
        String[] values = {"{".repeat(30_000), "[".repeat(30_000) + "0" + "]".repeat(30_000),
                "{\"x\":".repeat(8_000) + "1" + "}".repeat(8_000)};
        for (String value : values) {
            for (String document : new String[] {value, withColors("light", "\"accent\":" + value)}) {
                assertTrue(document.getBytes(StandardCharsets.UTF_8).length <= 65_536);
                assertThrows(IllegalArgumentException.class, () -> NativeThemeFile.parse(document));
            }
        }
    }

    @Test public void longNumbersDoNotRoundUnknownVersionsToOne() {
        assertEquals(1, NativeThemeFile.parse(version("1." + "0".repeat(60_000))).version);
        assertEquals(1, NativeThemeFile.parse(version("1e+" + "0".repeat(60_000))).version);
        assertThrows(IllegalArgumentException.class, () -> NativeThemeFile.parse(version("1." + "0".repeat(60_000) + "1")));
        assertThrows(IllegalArgumentException.class, () -> NativeThemeFile.parse(version("0." + "9".repeat(60_000))));
    }

    @Test public void nullInputIsRejected() {
        assertThrows(IllegalArgumentException.class, () -> NativeThemeFile.parse(null));
    }
}
