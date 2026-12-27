package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.content.res.Configuration;
import android.graphics.drawable.ColorDrawable;
import android.os.Looper;
import android.text.Editable;
import android.text.Spanned;
import android.view.View;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.util.LinkedHashMap;
import java.util.Map;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, qualifiers = "w600dp-h800dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeThemeRuntimeTest {
    private static final class Storage implements NativeAppearancePreferences.Storage {
        final Map<String, String> values = new LinkedHashMap<>(); int writes;
        public String read(String group) { return values.get(group); }
        public boolean save(String group, String value) { writes++; values.put(group, value); return true; }
    }
    private void frame(View root) {
        for (int index = 0; index < 3; index++) {
            root.measure(View.MeasureSpec.makeMeasureSpec(600, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
            root.layout(0, 0, 600, 800); root.getViewTreeObserver().dispatchOnPreDraw(); Shadows.shadowOf(Looper.getMainLooper()).idle();
        }
    }
    @Test public void mountedDomainAndChatKeepTheirNodesBuffersSelectionAndLayoutsWhenOnlyPaletteChanges() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            Activity activity = controller.get(); Storage storage = new Storage();
            NativeAppearancePreferences preferences = new NativeAppearancePreferences(storage);
            NativeTypographyRuntime typography = new NativeTypographyRuntime(); NativeAppearanceRuntime runtime = new NativeAppearanceRuntime(typography);
            Configuration config = new Configuration(activity.getResources().getConfiguration());
            java.util.function.Supplier<NativeAppearanceSnapshot> refresh = () -> runtime.refresh("light", new NativeTypographyPreferences.Snapshot("normal", 0),
                    preferences.snapshot(), NativeAppearanceSystem.Signals.defaults(), config, activity.getResources().getDisplayMetrics(), 600, "en");
            NativeAppearanceSnapshot initial = refresh.get();
            NativeUi parent = new NativeUi(activity, false, "en"); parent.appearanceRuntime = runtime; parent.refreshPresentation(initial, "en");
            LinearLayout root = parent.column(), domainRoot = parent.column(), chatRoot = parent.column();
            root.addView(domainRoot, new LinearLayout.LayoutParams(-1, -2)); root.addView(chatRoot, new LinearLayout.LayoutParams(-1, -2));
            activity.setContentView(root);
            try (NativeDomainPresentation domain = new NativeDomainPresentation(parent, domainRoot);
                 NativeChatPresentation chat = new NativeChatPresentation(chatRoot, parent, typography, runtime)) {
                TextView domainText = domain.label("Domain 日本語", "text.ui"), chatText = parent.text("Chat 原文", 14, parent.text);
                EditText domainInput = domain.field("Domain draft", false);
                NativeAutosizeInput chatInput = new NativeAutosizeInput(parent, "Chat draft", 16, 1.6f, 6);
                domainRoot.addView(domainText); domainRoot.addView(domainInput); chatRoot.addView(chatText); chatRoot.addView(chatInput);
                chat.text(chatText, "text.ui", false); chat.text(chatInput, "text.input", false);
                domain.surface(domainRoot, "sidebar", 0, false); chat.paint(chatRoot, next -> chatRoot.setBackgroundColor(next.palette.elevated));
                domainInput.setText("unsubmitted 日本語"); domainInput.setSelection(2, 7);
                chatInput.setText("chat draft 中文"); chatInput.setSelection(1, 5);
                Object composing = new Object(); chatInput.getText().setSpan(composing, 2, 6, Spanned.SPAN_COMPOSING | Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
                frame(root);
                // 正式宿主在首帧尺寸落定后也发布一次快照；测试不能把挂载前 width=0 的版本当稳定基线。
                initial = refresh.get(); frame(root); initial = refresh.get();
                Editable domainBuffer = domainInput.getText(), chatBuffer = chatInput.getText(); CharSequence domainLabel = domainText.getText(), chatLabel = chatText.getText();
                android.text.Layout domainLayout = domainText.getLayout(), chatLayout = chatText.getLayout(), inputLayout = chatInput.getLayout();
                int domainApplications = domain.typography.applications, chatApplications = chat.typography.applications;
                for (String style : new String[] {"paper", "mist", "graphite", "spool"}) {
                    assertEquals(NativeAppearancePreferences.Update.SAVED, preferences.update("palette", new JSONObject().put("theme_style", style)));
                    NativeAppearanceSnapshot next = refresh.get();
                    assertTrue(next.paletteChanged); assertFalse(next.typographyChanged); assertFalse(next.layoutChanged);
                    assertEquals(initial.typographyRevision, next.typographyRevision); assertEquals(initial.layoutRevision, next.layoutRevision);
                    assertSame(domainText, domainRoot.getChildAt(0)); assertSame(chatText, chatRoot.getChildAt(0));
                    assertSame(domainLabel, domainText.getText()); assertSame(chatLabel, chatText.getText());
                    assertSame(domainBuffer, domainInput.getText()); assertSame(chatBuffer, chatInput.getText());
                    assertEquals(2, domainInput.getSelectionStart()); assertEquals(7, domainInput.getSelectionEnd());
                    assertEquals(1, chatInput.getSelectionStart()); assertEquals(5, chatInput.getSelectionEnd());
                    assertEquals(2, chatBuffer.getSpanStart(composing)); assertEquals(6, chatBuffer.getSpanEnd(composing));
                    assertSame(domainLayout, domainText.getLayout()); assertSame(chatLayout, chatText.getLayout()); assertSame(inputLayout, chatInput.getLayout());
                    assertEquals(domainApplications, domain.typography.applications); assertEquals(chatApplications, chat.typography.applications);
                    assertEquals(next.palette.text, domainText.getCurrentTextColor()); assertEquals(next.palette.text, chatText.getCurrentTextColor());
                    assertEquals(next.palette.input, domain.ui.input); assertEquals(next.palette.header, parent.header);
                    assertEquals(next.palette.elevated, ((ColorDrawable) chatRoot.getBackground()).getColor());
                }
                NativeUi child = new NativeUi(activity, true, "en"); child.inherit(parent);
                assertFalse(child.dark); assertEquals(parent.primary, child.primary); assertEquals(parent.borderStrong, child.borderStrong);
            }
        }
    }
    @Test public void selectedTabsUseTextRatherThanTheThumbAliasOnAWhiteCustomDarkSurface() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            Activity activity = controller.get(); NativeAppearancePreferences preferences = new NativeAppearancePreferences(new Storage());
            assertEquals(NativeAppearancePreferences.Update.SAVED, preferences.update("palette", new JSONObject(
                    "{\"theme_style\":\"custom\",\"custom_colors\":{\"base\":\"spool\",\"dark\":{\"background\":\"#FFFFFF\",\"accent\":\"#000000\"}}}")));
            NativeAppearanceRuntime runtime = new NativeAppearanceRuntime(new NativeTypographyRuntime());
            NativeAppearanceSnapshot snapshot = runtime.refresh("dark", new NativeTypographyPreferences.Snapshot("normal", 0), preferences.snapshot(),
                    NativeAppearanceSystem.Signals.defaults(), activity.getResources().getConfiguration(), activity.getResources().getDisplayMetrics(), 600, "en");
            NativeUi ui = new NativeUi(activity, true, "en"); ui.appearanceRuntime = runtime; ui.refreshPresentation(snapshot, "en");
            LinearLayout root = ui.column(); activity.setContentView(root);
            NativeTabs tabs = new NativeTabs(ui, "Views"); tabs.addTab("first", "First", () -> tabs.select("first"));
            tabs.addTab("second", "Second", () -> tabs.select("second")); tabs.select("first"); root.addView(tabs); frame(root);
            assertNotEquals("夹具必须能区分拇指与文字语义", snapshot.palette.thumb, snapshot.palette.text);
            assertEquals(snapshot.palette.text, tabs.button("first").getCurrentTextColor());
            assertTrue(NativePaletteColor.contrastRatio(String.format(java.util.Locale.ROOT, "#%06X", tabs.button("first").getCurrentTextColor() & 0xffffff),
                    snapshot.themePalette.colors.get("--sidebar")) >= 4.5);
            tabs.select("second"); frame(root); Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(250)); frame(root);
            assertEquals(snapshot.palette.text, tabs.button("second").getCurrentTextColor());
        }
    }
    @Test public void invalidSavedVariantFallsBackButNewUpdatesAndDraftCommitsDoNotWriteOrPublish() throws Exception {
        Storage storage = new Storage();
        JSONObject bad = new JSONObject("{\"base\":\"paper\",\"light\":{\"background\":\"#FFFFFF\",\"text\":\"#FFFFFF\"},\"dark\":{\"background\":\"#000000\",\"accent\":\"#FFFFFF\",\"text\":\"#FFFFFF\"}}");
        storage.values.put("palette", new JSONObject().put("version", 1).put("palette", new JSONObject().put("theme_style", "custom").put("custom_colors", bad)).toString());
        NativeAppearancePreferences preferences = new NativeAppearancePreferences(storage);
        String original = preferences.snapshot().json().toString(); long sequence = preferences.snapshot().sequence;
        assertTrue(NativeThemePalette.resolve(preferences.snapshot(), false, false, false).fallback);
        assertFalse(NativeThemePalette.resolve(preferences.snapshot(), true, false, false).fallback);
        assertEquals(original, preferences.snapshot().json().toString());
        assertEquals(NativeAppearancePreferences.Update.INVALID, preferences.update("palette", new JSONObject().put("custom_colors", bad)));
        assertEquals(0, storage.writes); assertEquals(sequence, preferences.snapshot().sequence);
        assertEquals(NativeAppearancePreferences.Update.SAVED, preferences.update("palette", new JSONObject().put("theme_style", "spool")));
        int writes = storage.writes; sequence = preferences.snapshot().sequence;
        // 即使当前使用内置，新增保存的 custom_colors 仍必须同时通过两变体。
        assertEquals(NativeAppearancePreferences.Update.INVALID, preferences.update("palette", new JSONObject().put("custom_colors", bad)));
        try (NativeAppearancePreferences.Draft draft = preferences.draft("palette")) {
            assertEquals(NativeAppearancePreferences.Update.SAVED, draft.update(new JSONObject().put("theme_style", "custom").put("custom_colors", bad)));
            assertTrue(NativeThemePalette.resolve(draft.preview(), false, false, false).fallback);
            assertEquals(NativeAppearancePreferences.Update.INVALID, draft.commit(false));
            assertEquals("custom", draft.preview().value("palette", "theme_style"));
        }
        assertEquals(writes, storage.writes); assertEquals(sequence, preferences.snapshot().sequence);
        assertEquals("spool", preferences.snapshot().value("palette", "theme_style"));
    }
}
