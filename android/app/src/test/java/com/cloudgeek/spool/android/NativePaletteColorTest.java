package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import com.google.gson.JsonArray;
import com.google.gson.JsonElement;
import com.google.gson.JsonObject;
import com.google.gson.JsonParser;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.Test;

/** 普通 JVM 测试，与 Web 实现读取同一组独立推导的夹具。 */
public class NativePaletteColorTest {
    private static JsonObject fixtures() throws Exception {
        Path root = Path.of("").toAbsolutePath();
        while (root != null && !Files.isRegularFile(root.resolve("android/settings.gradle"))) root = root.getParent();
        if (root == null) throw new IllegalStateException("未找到仓库根目录");
        try (var reader = Files.newBufferedReader(root.resolve("ui/palette-color-fixtures.json"), StandardCharsets.UTF_8)) {
            return JsonParser.parseReader(reader).getAsJsonObject();
        }
    }

    private static double[] numbers(JsonArray values) {
        double[] result = new double[values.size()];
        for (int index = 0; index < result.length; index++) result[index] = values.get(index).getAsDouble();
        return result;
    }

    private static String byteHex(int value) {
        return "0123456789ABCDEF".substring(value >> 4, (value >> 4) + 1)
                + "0123456789ABCDEF".substring(value & 15, (value & 15) + 1);
    }

    @Test public void sharedIndependentlyDerivedColorStandardAndHandCalculatedVectors() throws Exception {
        JsonObject data = fixtures();
        assertEquals(data.get("algorithmVersion").getAsInt(), NativePaletteColor.ALGORITHM_VERSION);
        assertEquals(NativePaletteRules.algorithmVersion, NativePaletteColor.ALGORITHM_VERSION);
        for (JsonElement element : data.getAsJsonArray("vectors")) {
            JsonObject vector = element.getAsJsonObject();
            String id = vector.get("id").getAsString();
            JsonArray args = vector.getAsJsonArray("args");
            JsonElement expected = vector.get("expected");
            switch (vector.get("operation").getAsString()) {
                case "parseColor":
                    assertArrayEquals(id, numbers(expected.getAsJsonArray()), NativePaletteColor.parseColor(args.get(0).getAsString()), vector.get("tolerance").getAsDouble());
                    break;
                case "formatColor":
                    assertEquals(id, expected.getAsString(), NativePaletteColor.formatColor(numbers(args.get(0).getAsJsonArray())));
                    break;
                case "compositeColor":
                    assertEquals(id, expected.getAsString(), NativePaletteColor.compositeColor(args.get(0).getAsString(), args.get(1).getAsString()));
                    break;
                case "contrastRatio":
                    assertEquals(id, expected.getAsDouble(), NativePaletteColor.contrastRatio(args.get(0).getAsString(), args.get(1).getAsString()), vector.get("tolerance").getAsDouble());
                    break;
                case "srgbToOklch":
                    assertArrayEquals(id, numbers(expected.getAsJsonArray()), NativePaletteColor.srgbToOklch(args.get(0).getAsString()), vector.get("tolerance").getAsDouble());
                    break;
                case "oklchToSrgb":
                    assertEquals(id, expected.getAsString(), NativePaletteColor.oklchToSrgb(args.get(0).getAsDouble(), args.get(1).getAsDouble(), args.get(2).getAsDouble()));
                    break;
                case "mixColor":
                    assertEquals(id, expected.getAsString(), NativePaletteColor.mixColor(args.get(0).getAsString(), args.get(1).getAsString(), args.get(2).getAsDouble()));
                    break;
                default:
                    fail("未知夹具操作：" + id);
            }
        }
    }

    @Test public void everyHexApiRejectsCssWhitespaceMalformedLengthsAndNull() throws Exception {
        JsonArray invalid = fixtures().getAsJsonArray("invalidColors");
        for (JsonElement value : invalid) assertInvalidColor(value.getAsString());
        assertInvalidColor(null);
        assertArrayEquals(new double[] {0x11 / 255.0, 0x22 / 255.0, 0x33 / 255.0, 0x44 / 255.0}, NativePaletteColor.parseColor("#1234"), 0);
        assertArrayEquals(new double[] {0x12 / 255.0, 0x34 / 255.0, 0x56 / 255.0, 0x78 / 255.0}, NativePaletteColor.parseColor("#12345678"), 0);
        assertEquals("#AABBCCDD", NativePaletteColor.formatColor(NativePaletteColor.parseColor("#aBcD")));
    }

    private static void assertInvalidColor(String value) {
        assertThrows(IllegalArgumentException.class, () -> NativePaletteColor.parseColor(value));
        assertThrows(IllegalArgumentException.class, () -> NativePaletteColor.srgbToOklch(value));
        assertThrows(IllegalArgumentException.class, () -> NativePaletteColor.compositeColor(value, "#fff"));
        assertThrows(IllegalArgumentException.class, () -> NativePaletteColor.compositeColor("#fff", value));
        assertThrows(IllegalArgumentException.class, () -> NativePaletteColor.contrastRatio(value, "#fff"));
        assertThrows(IllegalArgumentException.class, () -> NativePaletteColor.contrastRatio("#fff", value));
        assertThrows(IllegalArgumentException.class, () -> NativePaletteColor.mixColor(value, "#fff", 0));
        assertThrows(IllegalArgumentException.class, () -> NativePaletteColor.mixColor("#fff", value, 0));
    }

    @Test public void formatRejectsInvalidArraysAndNonfiniteComponentsAndClampsFiniteOnes() {
        for (double[] value : new double[][] {null, {}, {0}, {0, 0}, {0, 0, 0, 1, 1}}) {
            assertThrows(IllegalArgumentException.class, () -> NativePaletteColor.formatColor(value));
        }
        for (double invalid : new double[] {Double.NaN, Double.POSITIVE_INFINITY, Double.NEGATIVE_INFINITY}) {
            for (int index = 0; index < 4; index++) {
                double[] value = {0, 0, 0, 1}; value[index] = invalid;
                assertThrows(IllegalArgumentException.class, () -> NativePaletteColor.formatColor(value));
            }
        }
        assertEquals("#00FF00", NativePaletteColor.formatColor(new double[] {-Double.MAX_VALUE, Double.MAX_VALUE, -0.0, Double.MAX_VALUE}));
        assertEquals("#FF000000", NativePaletteColor.formatColor(new double[] {1, 0, 0, -1}));
    }

    @Test public void halfUpRoundingAlphaOmissionBoundaryAndEveryByteRoundtrip() {
        for (int lower : new int[] {0, 1, 127, 128, 254}) {
            for (double offset : new double[] {-1e-8, 0, 1e-8}) {
                int expected = offset < 0 ? lower : lower + 1;
                double value = (lower + 0.5 + offset) / 255;
                String hex = byteHex(expected);
                assertEquals("#" + hex + hex + hex, NativePaletteColor.formatColor(new double[] {value, value, value}));
            }
        }
        assertEquals("#000000FE", NativePaletteColor.formatColor(new double[] {0, 0, 0, (254.5 - 1e-8) / 255}));
        assertEquals("#000000", NativePaletteColor.formatColor(new double[] {0, 0, 0, 254.5 / 255}));
        for (int value = 0; value < 256; value++) {
            String hex = byteHex(value), rgb = hex + hex + hex, alpha = byteHex(255 - value);
            assertEquals("#" + rgb + (value == 0 ? "" : alpha), NativePaletteColor.formatColor(NativePaletteColor.parseColor("#" + rgb + alpha)));
        }
    }

    @Test public void sourceOverPreservesUnassociatedChannelsOrderAndTransparentIdentities() {
        assertEquals("#12345678", NativePaletteColor.compositeColor("#FF000000", "#12345678"));
        assertEquals("#123456", NativePaletteColor.compositeColor("#123456", "#FF000080"));
        assertEquals("#FF7F7F", NativePaletteColor.compositeColor("#FF000080", "#FFFFFF"));
        assertEquals("#5500AAC0", NativePaletteColor.compositeColor("#0000FF80", "#FF000080"));
        assertEquals(NativePaletteColor.compositeColor("#FF000088", "#0000FF88"), NativePaletteColor.compositeColor("#F008", "#00F8"));
    }

    @Test public void contrastRequiresOpaqueBackdropAndNeverPremixesTransparencyWithBlack() {
        for (String bg : new String[] {"#FFFFFFFE", "#FFF0", "#00000000", "#80808080"}) {
            assertThrows(IllegalArgumentException.class, () -> NativePaletteColor.contrastRatio("#fff", bg));
        }
        assertEquals(1, NativePaletteColor.contrastRatio("#FF000000", "#123456"), 0);
        assertEquals(21, NativePaletteColor.contrastRatio("#fff", "#000F"), 0);
        assertEquals(3.9984767707539985, NativePaletteColor.contrastRatio("#f00", "#fff"), 1e-12);
        assertEquals(NativePaletteColor.contrastRatio("#123456", "#ABCDEF"), NativePaletteColor.contrastRatio("#ABCDEF", "#123456"), 1e-14);
        assertTrue(NativePaletteColor.contrastRatio("#0B0B0B20", "#0A0A0A") > 1);
    }

    @Test public void redLabReferenceIgnoredAlphaAndNeutralHueThreshold() {
        double[] red = NativePaletteColor.srgbToOklch("#f00");
        assertEquals(0.6279553606145516, red[0], 1e-8);
        assertEquals(0.22486306106597398, red[1] * Math.cos(red[2] * Math.PI / 180), 1e-8);
        assertEquals(0.1258462985307351, red[1] * Math.sin(red[2] * Math.PI / 180), 1e-8);
        assertArrayEquals(red, NativePaletteColor.srgbToOklch("#FF000000"), 0);
        for (String gray : new String[] {"#000", "#010101", "#808080", "#FEFEFE", "#fff"}) {
            double[] value = NativePaletteColor.srgbToOklch(gray);
            assertTrue(gray, value[1] < NativePaletteRules.neutralChromaEpsilon);
            assertEquals(gray, 0, value[2], 0);
        }
        double[] nearGray = NativePaletteColor.srgbToOklch("#808081");
        assertTrue(nearGray[1] > NativePaletteRules.neutralChromaEpsilon);
        assertTrue(nearGray[2] > 0 && nearGray[2] < 360);
    }

    @Test public void oklchRejectsNonfiniteOrNegativeChromaClampsLightnessAndNormalizesHue() {
        for (double invalid : new double[] {Double.NaN, Double.POSITIVE_INFINITY, Double.NEGATIVE_INFINITY}) {
            assertThrows(IllegalArgumentException.class, () -> NativePaletteColor.oklchToSrgb(invalid, 0.1, 30));
            assertThrows(IllegalArgumentException.class, () -> NativePaletteColor.oklchToSrgb(0.5, invalid, 30));
            assertThrows(IllegalArgumentException.class, () -> NativePaletteColor.oklchToSrgb(0.5, 0.1, invalid));
        }
        assertThrows(IllegalArgumentException.class, () -> NativePaletteColor.oklchToSrgb(0.5, -0.001, 0));
        assertEquals("#000000", NativePaletteColor.oklchToSrgb(-1, 0.4, 30));
        assertEquals("#FFFFFF", NativePaletteColor.oklchToSrgb(2, 0.4, 30));
        assertEquals("#000000", NativePaletteColor.oklchToSrgb(0, Double.MAX_VALUE, Double.MAX_VALUE));
        assertEquals("#FFFFFF", NativePaletteColor.oklchToSrgb(1, Double.MAX_VALUE, Double.MAX_VALUE));
        for (double hue : new double[] {-720, -360, 0, 360, 720}) assertEquals("#B5005E", NativePaletteColor.oklchToSrgb(0.5, 0.4, hue));
    }

    @Test public void gamutMappingReducesChromaWithoutClippingLightnessOrHue() {
        String mapped = NativePaletteColor.oklchToSrgb(0.5, 0.4, 0);
        assertEquals("#B5005E", mapped);
        for (double chroma : new double[] {1, 1000000, Double.MAX_VALUE})
            assertEquals("#B5005E", NativePaletteColor.oklchToSrgb(0.5, chroma, 0));
        double[] lch = NativePaletteColor.srgbToOklch(mapped);
        assertEquals(0.5, lch[0], 0.002);
        assertTrue(lch[1] < 0.4 && lch[1] > 0.2);
        assertTrue(Math.min(lch[2], 360 - lch[2]) < 1);
        for (String source : new String[] {"#000", "#fff", "#f00", "#0f0", "#00f", "#123456", "#FF00FF", "#01FE80"}) {
            double[] value = NativePaletteColor.srgbToOklch(source);
            assertEquals(source, NativePaletteColor.formatColor(NativePaletteColor.parseColor(source)), NativePaletteColor.oklchToSrgb(value[0], value[1], value[2]));
        }
    }

    @Test public void rgbLatticeRoundtripsStayWithinOneQuantizationBytePerChannel() {
        for (int r : new int[] {0, 64, 128, 192, 255}) for (int g : new int[] {0, 64, 128, 192, 255}) for (int b : new int[] {0, 64, 128, 192, 255}) {
            String source = "#" + byteHex(r) + byteHex(g) + byteHex(b);
            double[] lch = NativePaletteColor.srgbToOklch(source);
            double[] result = NativePaletteColor.parseColor(NativePaletteColor.oklchToSrgb(lch[0], lch[1], lch[2]));
            int[] expected = {r, g, b};
            for (int index = 0; index < 3; index++) assertEquals(source, expected[index], result[index] * 255, 1);
        }
    }

    @Test public void srgbMixingUsesSecondShareClampedEndpointsAndPremultipliedAlpha() {
        for (double weight : new double[] {Double.NaN, Double.POSITIVE_INFINITY, Double.NEGATIVE_INFINITY}) {
            assertThrows(IllegalArgumentException.class, () -> NativePaletteColor.mixColor("#f00", "#00f", weight));
        }
        for (double weight : new double[] {-Double.MAX_VALUE, -1, 0}) assertEquals("#FF0000", NativePaletteColor.mixColor("#f00", "#00f", weight));
        for (double weight : new double[] {1, 2, Double.MAX_VALUE}) assertEquals("#0000FF", NativePaletteColor.mixColor("#f00", "#00f", weight));
        assertEquals("#BF0040", NativePaletteColor.mixColor("#f00", "#00f", 0.25));
        assertEquals("#80008080", NativePaletteColor.mixColor("#FF000080", "#0000FF80", 0.5));
        assertEquals("#00000000", NativePaletteColor.mixColor("#FF000000", "#0000FF00", 0.5));
        assertEquals("#FF0000BF", NativePaletteColor.mixColor("#f00", "#0000FF00", 0.25));
    }
}
