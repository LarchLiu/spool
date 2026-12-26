package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import org.junit.Test;

/** 使用独立预期验证生成的生产解析器，不从生成器或 JSON 反推答案。 */
public class NativeTypographyTest {
    private static final String[] MODES = {"small", "normal", "large"};
    private static final String[] TIERS = {"xs", "sm", "md", "lg", "xl", "2xl", "3xl"};
    private static final float[][] SIZES = {
        {11, 12, 13}, {12, 13, 15}, {13, 14, 16}, {14, 15, 18}, {16, 18, 21}, {20, 22, 25}, {24, 26, 29}
    };
    private static final String[] ROLES = {
        "text.meta", "text.secondary", "text.label", "text.ui", "text.body", "text.input",
        "text.heading.sm", "text.heading.md", "text.heading.lg", "text.title", "text.code"
    };
    private static final int[] ROLE_TIERS = {0, 1, 1, 2, 3, 3, 3, 4, 5, 6, 1};
    private static final int[] WEIGHTS = {400, 400, 500, 400, 400, 400, 600, 600, 600, 600, 400};
    private static final float[] HEIGHTS = {1.5f, 1.5f, 1.5f, 1.5f, 1.75f, 1.65f, 1.4f, 1.4f, 1.25f, 1.25f, 1.65f};

    @Test public void modesTiersAndRolesMatchIndependentExpectations() {
        assertArrayEquals(MODES, NativeTypography.modes());
        assertArrayEquals(TIERS, NativeTypography.tiers());
        assertArrayEquals(ROLES, NativeTypography.roles());
        for (int tier = 0; tier < TIERS.length; tier++) for (int mode = 0; mode < MODES.length; mode++)
            assertEquals(SIZES[tier][mode], NativeTypography.fontSize(TIERS[tier], MODES[mode]), 0.0001f);
        for (int role = 0; role < ROLES.length; role++) for (int mode = 0; mode < MODES.length; mode++) {
            NativeTypography.TextStyle value = NativeTypography.resolve(ROLES[role], MODES[mode]);
            assertEquals(TIERS[ROLE_TIERS[role]], value.sizeTier);
            assertEquals(SIZES[ROLE_TIERS[role]][mode], value.fontSizeSp, 0.0001f);
            assertEquals(WEIGHTS[role], value.fontWeight);
            assertEquals(HEIGHTS[role], value.lineHeight, 0.0001f);
            assertEquals(0f, value.letterSpacingEm, 0.0001f);
            assertEquals(role == 10 ? "monospace" : "sans-serif", value.fontFamily);
            assertEquals(role == 0 ? "tertiary" : role == 1 ? "secondary" : "primary", value.colorRole);
            assertEquals(role < 2 ? "muted" : "text", value.colorName);
        }
    }

    @Test public void unknownReadsFallbackAndDirectInvalidResolutionsAreRejected() {
        assertEquals("normal", NativeTypography.DEFAULT_TEXT_SIZE);
        for (String mode : new String[] {null, "", "future"}) assertEquals("normal", NativeTypography.parseTextSize(mode));
        for (String mode : MODES) assertEquals(mode, NativeTypography.parseTextSize(mode));
        assertThrows(IllegalArgumentException.class, () -> NativeTypography.resolve("text.body", "future"));
        assertThrows(IllegalArgumentException.class, () -> NativeTypography.resolve("text.body", null));
        assertThrows(IllegalArgumentException.class, () -> NativeTypography.resolve("unknown", "normal"));
        assertThrows(IllegalArgumentException.class, () -> NativeTypography.resolve(null, "normal"));
        assertThrows(IllegalArgumentException.class, () -> NativeTypography.resolve("text.body", "normal", false, "missing"));
        String[] modes = NativeTypography.modes(); modes[0] = "changed";
        String[] roles = NativeTypography.roles(); roles[0] = "changed";
        assertArrayEquals(MODES, NativeTypography.modes());
        assertArrayEquals(ROLES, NativeTypography.roles());
    }

    @Test public void editorMinimumDoesNotCapLargeTextOrScaleBodyTwice() {
        assertEquals(720, NativeTypography.NARROW_EDITOR_MAX_WIDTH);
        assertEquals(16f, NativeTypography.EDITOR_MIN_FONT_SIZE_SP, 0.0001f);
        assertEquals(16f, NativeTypography.resolve("text.input", "small", true, null).fontSizeSp, 0.0001f);
        assertEquals(16f, NativeTypography.resolve("text.input", "normal", true, null).fontSizeSp, 0.0001f);
        assertEquals(18f, NativeTypography.resolve("text.input", "large", true, null).fontSizeSp, 0.0001f);
        assertEquals(14f, NativeTypography.resolve("text.body", "small", true, null).fontSizeSp, 0.0001f);
        for (int repeat = 0; repeat < 4; repeat++) assertEquals(18f, NativeTypography.resolve("text.body", "large").fontSizeSp, 0.0001f);
        assertEquals(14f, NativeTypography.resolve("text.body", "small").fontSizeSp, 0.0001f);
    }

    @Test public void colorsReferenceTheExistingPaletteAndWidthsKeepTheirUnits() {
        assertEquals("primary", NativeTypography.resolve("text.body", "normal", false, "link").colorName);
        assertEquals("error", NativeTypography.resolve("text.body", "normal", false, "error").colorName);
        assertEquals("onPrimary", NativeTypography.resolve("text.ui", "large", false, "onPrimary").colorName);
        assertEquals(0xff30332e, NativeTypography.color(new WebPalette(false), "primary"));
        assertEquals(0xffd0d0ce, NativeTypography.color(new WebPalette(true), "primary"));
        assertEquals(0xffffffff, NativeTypography.color(new WebPalette(false), "onPrimary"));
        assertEquals(0xffffffff, NativeTypography.color(new WebPalette(true), "onPrimary"));
        assertEquals(48f, NativeTypography.width("readingMaxWidth"), 0.0001f);
        assertEquals("em", NativeTypography.widthUnit("readingMaxWidth"));
        assertEquals(900f, NativeTypography.width("contentMaxWidth"), 0.0001f);
        assertEquals("px", NativeTypography.widthUnit("contentMaxWidth"));
        assertEquals(0.9f, NativeTypography.spacing("paragraph"), 0.0001f);
        assertEquals(1.2f, NativeTypography.spacing("headingBefore"), 0.0001f);
        assertEquals(0.55f, NativeTypography.spacing("headingAfter"), 0.0001f);
    }
}
