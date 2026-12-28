package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.content.ComponentCallbacks;
import android.content.Context;
import android.content.ContextWrapper;
import android.content.res.Configuration;
import android.os.LocaleList;
import android.os.Looper;
import android.provider.Settings;
import android.util.DisplayMetrics;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.LooperMode;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = 35)
@org.robolectric.annotation.GraphicsMode(org.robolectric.annotation.GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeAppearanceRuntimeTest {
    private final NativeAppearancePreferences preferences = new NativeAppearancePreferences(new NativeAppearancePreferences.Storage() {
        private final java.util.Map<String, String> values = new java.util.LinkedHashMap<>();
        public String read(String group) { return values.get(group); }
        public boolean save(String group, String value) { values.put(group, value); return true; }
    });
    private final NativeTypographyRuntime typography = new NativeTypographyRuntime();
    private final NativeAppearanceRuntime runtime = new NativeAppearanceRuntime(typography);
    private final Configuration config = new Configuration(RuntimeEnvironment.getApplication().getResources().getConfiguration());
    private final DisplayMetrics metrics = RuntimeEnvironment.getApplication().getResources().getDisplayMetrics();
    private String theme = "system", textSize = "normal", locale = "en";
    private int width = 360;
    private NativeAppearanceSystem.Signals signals = NativeAppearanceSystem.Signals.defaults();
    private NativeAppearanceSnapshot refresh() { return runtime.refresh(theme, new NativeTypographyPreferences.Snapshot(textSize, 0),
            preferences.snapshot(), signals, config, metrics, width, locale); }
    private void update(String group, String patch) throws Exception { assertEquals(NativeAppearancePreferences.Update.SAVED, preferences.update(group, new JSONObject(patch))); }

    @Test public void palettesIncludingCodeThemeAndBubbleNeverInvalidateTextOrLayout() throws Exception {
        NativeAppearanceSnapshot before = refresh(); NativeTypographyRuntime.Measurement ticket = typography.measurement("same", 320);
        for (String[] choice : new String[][] {{"palette", "{\"theme_style\":\"paper\"}"}, {"code", "{\"code_theme\":\"dark\"}"},
                {"layout", "{\"bubble_style\":\"tinted\"}"}, {"accessibility", "{\"contrast\":\"more\",\"transparency\":\"reduce\"}"}}) {
            update(choice[0], choice[1]); NativeAppearanceSnapshot after = refresh();
            assertTrue(after.paletteChanged); assertFalse(after.typographyChanged); assertFalse(after.layoutChanged);
            assertEquals(before.typographyRevision, after.typographyRevision); assertEquals(before.layoutRevision, after.layoutRevision);
            assertTrue(typography.accepts(ticket, "same", 320)); before = after;
        }
        config.uiMode ^= Configuration.UI_MODE_NIGHT_MASK;
        NativeAppearanceSnapshot dark = refresh(); assertTrue(dark.paletteChanged); assertFalse(dark.typographyChanged); assertFalse(dark.layoutChanged);
    }
    @Test public void fontsAndGeometryAreSeparateAndWidthABARejectsLateTickets() throws Exception {
        NativeAppearanceSnapshot before = refresh();
        update("reading", "{\"reading_font\":\"serif\",\"reading_spacing\":\"relaxed\"}"); NativeAppearanceSnapshot font = refresh();
        assertTrue(font.typographyChanged); assertFalse(font.layoutChanged); assertEquals(before.typographyRevision + 1, font.typographyRevision);
        update("code", "{\"code_size\":\"larger\"}"); assertTrue(refresh().typographyChanged);
        textSize = "large"; assertTrue(refresh().typographyChanged);
        before = refresh(); NativeTypographyRuntime.Measurement ticket = typography.measurement("same", 320);
        width = 768; config.screenWidthDp = 768; config.orientation = Configuration.ORIENTATION_LANDSCAPE;
        NativeAppearanceSnapshot geometry = refresh(); assertTrue(geometry.layoutChanged); assertFalse(geometry.typographyChanged);
        assertEquals(before.typographyRevision, geometry.typographyRevision); assertFalse(typography.accepts(ticket, "same", 320));
        width = 360; config.screenWidthDp = 360; refresh(); assertFalse(typography.accepts(ticket, "same", 320));
        ticket = typography.measurement("same", 320); assertFalse(typography.accepts(ticket, "edited", 320)); assertFalse(typography.accepts(ticket, "same", 319));
        before = refresh();
        for (String choice : List.of("narrow", "normal", "wide", "narrow")) {
            update("reading", "{\"reading_width\":\"" + choice + "\"}"); NativeAppearanceSnapshot after = refresh();
            assertEquals(choice, after.preferences.value("reading", "reading_width"));
            assertFalse(after.layoutChanged); assertFalse(after.typographyChanged); assertFalse(after.paletteChanged);
            assertEquals(before.layoutRevision, after.layoutRevision); assertEquals(before.typographyRevision, after.typographyRevision);
            assertTrue("屏蔽字段不使正文度量票据失效", typography.accepts(ticket, "same", 320));
            before = after;
        }
        update("layout", "{\"density\":\"compact\"}"); assertTrue(refresh().layoutChanged);
        config.fontScale += .2f; assertTrue(refresh().typographyChanged);
        config.setLocales(new LocaleList(Locale.JAPANESE)); locale = "ja"; assertTrue(refresh().typographyChanged);
    }
    @Test public void shapeMotionAreIndependentAndOneCommitPublishesOneFinalSnapshot() throws Exception {
        refresh(); List<NativeAppearanceSnapshot> seen = new ArrayList<>(); runtime.subscribe(seen::add);
        update("layout", "{\"corner_style\":\"rounded\",\"bubble_style\":\"neutral\"}"); NativeAppearanceSnapshot shape = refresh();
        assertTrue(shape.shapeChanged); assertTrue(shape.paletteChanged); assertFalse(shape.layoutChanged); assertFalse(shape.typographyChanged); assertEquals(1, seen.size());
        update("accessibility", "{\"motion\":\"reduce\"}"); NativeAppearanceSnapshot motion = refresh();
        assertTrue(motion.motionChanged); assertTrue(motion.reduceMotion); assertFalse(motion.typographyChanged); assertFalse(motion.layoutChanged); assertFalse(motion.paletteChanged);
        refresh(); assertEquals(2, seen.size());
        signals = new NativeAppearanceSystem.Signals(true, true, false, true, true, false); assertTrue(refresh().moreContrast);
        update("accessibility", "{\"motion\":\"system\"}"); assertTrue(refresh().reduceMotion);
    }
    @Test public void explicitAccessibilityChoicesStillPublishRawSystemChangesWithoutEffectiveRevisions() throws Exception {
        update("accessibility", "{\"motion\":\"reduce\",\"contrast\":\"more\",\"transparency\":\"reduce\"}");
        signals = new NativeAppearanceSystem.Signals(false, false, false, true, true, true);
        NativeAppearanceSnapshot before = refresh(); List<NativeAppearanceSnapshot> seen = new ArrayList<>(); runtime.subscribe(seen::add);
        for (boolean[] raw : new boolean[][] {{true, false, false}, {true, true, false}, {true, true, true},
                {false, true, true}, {false, false, true}, {false, false, false}}) {
            signals = new NativeAppearanceSystem.Signals(raw[0], raw[1], raw[2], true, true, true);
            NativeAppearanceSnapshot after = refresh();
            assertNotSame(before, after); assertEquals(before.sequence + 1, after.sequence); assertSame(signals, after.system);
            assertEquals(raw[0], after.system.reduceMotion); assertEquals(raw[1], after.system.moreContrast); assertEquals(raw[2], after.system.reduceTransparency);
            assertTrue(after.reduceMotion); assertTrue(after.moreContrast); assertTrue(after.reduceTransparency);
            assertFalse(after.paletteChanged); assertFalse(after.typographyChanged); assertFalse(after.layoutChanged);
            assertFalse(after.shapeChanged); assertFalse(after.motionChanged);
            assertEquals(before.paletteRevision, after.paletteRevision); assertEquals(before.typographyRevision, after.typographyRevision);
            assertEquals(before.layoutRevision, after.layoutRevision);
            signals = new NativeAppearanceSystem.Signals(raw[0], raw[1], raw[2], true, true, true);
            assertSame("Equal raw signal values are still deduplicated", after, refresh());
            before = after;
        }
        assertEquals(6, seen.size());
    }

    @Test public void realSystemSubscriptionUsesMainThreadAndStopsOnClose() {
        Context context = RuntimeEnvironment.getApplication();
        class LifecycleContext extends ContextWrapper {
            int registered, unregistered;
            LifecycleContext() { super(context); }
            @Override public void registerComponentCallbacks(ComponentCallbacks callback) { registered++; super.registerComponentCallbacks(callback); }
            @Override public void unregisterComponentCallbacks(ComponentCallbacks callback) { unregistered++; super.unregisterComponentCallbacks(callback); }
        }
        LifecycleContext owner = new LifecycleContext(); List<NativeAppearanceSystem.Signals> seen = new ArrayList<>();
        Settings.Global.putFloat(context.getContentResolver(), Settings.Global.ANIMATOR_DURATION_SCALE, 1f);
        NativeAppearanceSystem system = new NativeAppearanceSystem(owner, value -> { assertSame(Looper.getMainLooper(), Looper.myLooper()); seen.add(value); });
        assertEquals(1, owner.registered); assertTrue(system.refresh().motionSupported); assertFalse(system.refresh().transparencySupported);
        Settings.Global.putFloat(context.getContentResolver(), Settings.Global.ANIMATOR_DURATION_SCALE, 0f);
        Shadows.shadowOf(Looper.getMainLooper()).idle(); assertTrue(seen.get(seen.size() - 1).reduceMotion);
        int count = seen.size(); system.close(); system.close(); assertEquals(1, owner.unregistered); assertTrue(system.isClosed());
        Settings.Global.putFloat(context.getContentResolver(), Settings.Global.ANIMATOR_DURATION_SCALE, 1f);
        Shadows.shadowOf(Looper.getMainLooper()).idle(); system.refresh(); assertEquals(count, seen.size());
    }
    @Test @Config(sdk = {34, 35}) public void publicContrastSignalNotifiesAndUnsubscribes() {
        Context context = RuntimeEnvironment.getApplication(); android.app.UiModeManager mode = context.getSystemService(android.app.UiModeManager.class);
        List<NativeAppearanceSystem.Signals> seen = new ArrayList<>(); NativeAppearanceSystem system = new NativeAppearanceSystem(context, seen::add);
        assertTrue(system.refresh().contrastSupported);
        Shadows.shadowOf(mode).setContrast(.5f); Shadows.shadowOf(Looper.getMainLooper()).idle();
        assertTrue(seen.get(seen.size() - 1).moreContrast);
        int count = seen.size(); system.close(); Shadows.shadowOf(mode).setContrast(0f); Shadows.shadowOf(Looper.getMainLooper()).idle();
        assertEquals(count, seen.size());
    }

    @Test @Config(sdk = 28) public void olderPlatformDoesNotInventContrastOrTransparencySupport() {
        try (NativeAppearanceSystem system = new NativeAppearanceSystem(RuntimeEnvironment.getApplication(), value -> {})) {
            NativeAppearanceSystem.Signals value = system.refresh();
            assertFalse(value.contrastSupported); assertFalse(value.moreContrast); assertFalse(value.transparencySupported); assertFalse(value.reduceTransparency);
        }
    }
}
