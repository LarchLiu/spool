package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.os.Looper;
import android.os.SystemClock;
import android.view.View;
import android.view.ViewGroup;
import android.widget.TextView;
import java.time.Duration;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;
import org.robolectric.util.ReflectionHelpers;
import spoolnet.Client;
import spoolnet.EventListener;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class,
        MainActivityWorkspaceEventsTest.ShadowStream.class, MainActivityWorkspaceEventsTest.ShadowSpoolnet.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivityAppearanceTest {
    private void idle() { Shadows.shadowOf(Looper.getMainLooper()).idle(); }
    private void change(MainActivityGoalTest.Harness h, String theme, String language) {
        ReflectionHelpers.callInstanceMethod(h.activity, "updatePreferences",
                ReflectionHelpers.ClassParameter.from(String.class, theme), ReflectionHelpers.ClassParameter.from(String.class, language));
    }
    private void composing(android.widget.EditText input, int start, int end) {
        android.view.inputmethod.InputConnection connection = input.onCreateInputConnection(new android.view.inputmethod.EditorInfo());
        assertNotNull(connection); assertTrue(connection.setComposingRegion(start, end));
        assertEquals(start, android.view.inputmethod.BaseInputConnection.getComposingSpanStart(input.getText()));
        assertEquals(end, android.view.inputmethod.BaseInputConnection.getComposingSpanEnd(input.getText()));
    }
    private String text(View view) {
        String value = view instanceof TextView ? ((TextView) view).getText().toString() : "";
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) value += "\n" + text(((ViewGroup) view).getChildAt(i));
        return value;
    }

    @Test public void workspaceDividerKeepsCurrentThemeAcrossBackgroundRestores() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            View root = h.get("root"), header = h.get("workspaceHeader");
            ViewGroup page = (ViewGroup) header.getParent();
            View divider = page.getChildAt(page.indexOfChild(header) + 1);
            for (String theme : new String[] {"dark", "light", "dark", "light"}) {
                change(h, theme, "en"); h.controller.pause().stop(); h.controller.start().resume();
                layout(root); idle();
                assertSame(root, h.get("root")); assertSame(header, h.get("workspaceHeader"));
                assertSame(divider, page.getChildAt(page.indexOfChild(header) + 1));
                android.graphics.Bitmap image = android.graphics.Bitmap.createBitmap(divider.getWidth(), divider.getHeight(), android.graphics.Bitmap.Config.ARGB_8888);
                try {
                    divider.draw(new android.graphics.Canvas(image));
                    assertEquals("恢复前台后的顶栏线必须使用当前主题", h.<NativeUi>get("ui").line,
                            image.getPixel(image.getWidth() / 2, image.getHeight() / 2));
                } finally { image.recycle(); }
            }
        }
    }

    @Test public void apkUpdateStateSurvivesDialogReopenAndAppearanceChangesWithoutDownloading() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            NativeAppUpdate update = h.get("appUpdates");
            update.release = NativeUpdateTest.release(NativeUpdateTest.bytes("APK"));
            update.phase = NativeAppUpdate.Phase.AVAILABLE;
            h.call("openAppearance"); idle();
            assertTrue(text(h.<NativeSettings>get("appearanceDialog").content).contains("0.1.18"));
            change(h, "dark", "zh-CN");
            NativeUpdateView view = h.get("updateView");
            assertEquals("下载 v0.1.18", view.action.getText().toString());
            assertEquals(View.GONE, view.status.getVisibility());
            h.call("closeAppearance"); h.call("openAppearance"); idle();
            assertSame(update, h.get("appUpdates"));
            assertEquals(NativeAppUpdate.Phase.AVAILABLE, update.phase);
            assertEquals("下载 v0.1.18", h.<NativeUpdateView>get("updateView").action.getText().toString());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }

    @Test public void rapidChoicesUpdateTheDialogAndWorkspaceImmediatelyWithoutReconnecting() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            MainActivityWorkspaceEventsTest.install(h); h.call("startWorkspace"); h.io.run();
            MainActivityWorkspaceEventsTest.event("ready", "{}"); h.call("startChat");
            Client client = h.get("client"); Object stream = h.get("workspaceStream");
            EventListener workspaceListener = MainActivityGoalTest.ShadowClient.workspaceListener, chatListener = MainActivityGoalTest.ShadowClient.chatListener;
            View root = h.get("root"), history = h.get("markwonHistory"), editor = h.composer();
            h.composer().input.setText("Keep this draft while changing appearance");
            android.text.Editable editable = h.composer().input.getText();
            h.composer().input.setSelection(5, 12);
            composing(h.composer().input, 3, 15);
            NativeIUIContext.Owner guest = h.<NativeUi>get("ui").intelligentUI;
            MainActivityGoalTest.ShadowClient.responder = call -> {
                assertEquals("Appearance must not request or save server state", "/api/desktop", call.get(1));
                return "{status:200,body:'{}'}";
            };
            h.call("openAppearance"); idle();
            h.call("voicePlayer");
            NativeVoiceRecorder recorder = new NativeVoiceRecorder(16000); h.set("voiceRecorder", recorder); h.set("voiceRecording", true);
            Object media = h.get("voicePlayer");
            MainActivityGoalTest.ShadowClient.calls.clear();
            NativeSettings dialog = h.get("appearanceDialog");
            assertEquals("Current version: " + h.activity.getPackageManager().getPackageInfo(h.activity.getPackageName(), 0).versionName,
                    dialog.content.version.getText().toString());
            assertFalse(text(dialog.content).contains("Choose your avatar"));
            dialog.content.appearance.themes.getChildAt(1).performClick();
            assertEquals("dark", h.<String>get("theme")); assertTrue(dialog.content.appearance.themes.getChildAt(1).isSelected());
            assertSame(root, h.get("root")); assertSame(history, h.get("markwonHistory")); assertSame(editor, h.composer());
            assertTrue(h.<NativeUi>get("ui").dark);
            assertEquals("Keep this draft while changing appearance", h.composer().input.getText().toString());
            assertSame(editable, h.composer().input.getText());
            assertEquals(5, h.composer().input.getSelectionStart()); assertEquals(12, h.composer().input.getSelectionEnd());
            assertEquals(3, android.view.inputmethod.BaseInputConnection.getComposingSpanStart(editable));
            assertEquals(15, android.view.inputmethod.BaseInputConnection.getComposingSpanEnd(editable));
            assertSame(media, h.get("voicePlayer")); assertSame(recorder, h.get("voiceRecorder")); assertTrue(h.<Boolean>get("voiceRecording"));
            assertSame(guest, h.<NativeUi>get("ui").intelligentUI);
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty()); assertTrue(h.io.jobs.isEmpty());
            change(h, "dark", "ja");
            assertSame(dialog, h.get("appearanceDialog")); assertTrue(dialog.isShowing());
            assertTrue(text(dialog.content.heading).contains("設定"));
            assertTrue(dialog.content.appearance.language.isEnabled()); assertTrue(h.io.jobs.isEmpty());
            assertEquals("dark", h.activity.getPreferences(android.app.Activity.MODE_PRIVATE).getString("theme", ""));
            assertEquals("ja", h.activity.getPreferences(android.app.Activity.MODE_PRIVATE).getString("language", ""));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            assertEquals("ja", h.<NativeUi>get("ui").locale);
            NativeUi.ChoiceButton model = h.get("modelButton"), permission = h.get("permissionButton");
            assertTrue(model.getContentDescription().toString().startsWith(NativeText.translate("Choose agent and model", "ja") + ": "));
            assertTrue(permission.getContentDescription().toString().startsWith(NativeText.translate("Permissions", "ja") + ": "));
            assertTrue(model.getContentDescription().toString().endsWith(model.label.getText().toString()));
            View applied = h.get("root");
            dialog.content.close.performClick();
            assertSame("Closing the dialog must not defer another appearance update", applied, h.get("root"));
            assertEquals("ja", h.<NativeUi>get("ui").locale); assertTrue(h.<NativeUi>get("ui").dark);
            assertSame(client, h.get("client")); assertSame(stream, h.get("workspaceStream"));
            assertSame(workspaceListener, MainActivityGoalTest.ShadowClient.workspaceListener);
            assertSame(chatListener, MainActivityGoalTest.ShadowClient.chatListener);
            assertEquals(1, MainActivityGoalTest.ShadowClient.workspaceSubscriptions.size());
            assertEquals(1, MainActivityGoalTest.ShadowClient.chatSubscriptions.size());
            assertTrue(h.io.jobs.isEmpty());
        }
    }

    @Test public void customPaletteUpdatesSystemBarInkFromTheResolvedSurfaceWithoutReplacingInputOrLayout() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            MainActivityWorkspaceEventsTest.install(h); h.call("startWorkspace"); h.io.run();
            MainActivityWorkspaceEventsTest.event("ready", "{}"); h.call("startChat");
            View root = h.get("root"); NativeUi.Composer composer = h.composer();
            composer.input.setText("Keep this system-bar composition"); composer.input.setSelection(5, 12);
            composing(composer.input, 3, 15);
            android.text.Editable editable = composer.input.getText();
            NativeAppearancePreferences preferences = h.get("appearancePreferences");
            NativeAppearanceRuntime runtime = h.get("appearanceRuntime");
            android.view.Window window = h.activity.getWindow(); View decor = window.getDecorView();
            int light = View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR | View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR;
            int retained = View.SYSTEM_UI_FLAG_LAYOUT_STABLE;
            decor.setSystemUiVisibility(decor.getSystemUiVisibility() | retained);
            for (String mode : new String[] {"dark", "light"}) {
                change(h, mode, "en");
                for (int frame = 0; frame < 3; frame++) { layout(root); idle(); h.call("refreshTypographySnapshot"); }
                NativeAppearanceSnapshot before = runtime.snapshot();
                float textSize = composer.input.getTextSize(); int inputHeight = composer.input.getHeight();
                android.text.Layout inputLayout = composer.input.getLayout();
                assertNotNull(inputLayout);
                // 同一 mode 内反复翻转最终底色，不能借切换明暗模式才刷新系统栏。
                String first = mode.equals("dark") ? "#FFFFFF" : "#000000";
                String second = mode.equals("dark") ? "#000000" : "#FFFFFF";
                for (String background : new String[] {first, second, first}) {
                    String accent = background.equals("#FFFFFF") ? "#000000" : "#FFFFFF";
                    org.json.JSONObject variant = new org.json.JSONObject().put("background", background).put("accent", accent);
                    org.json.JSONObject custom = new org.json.JSONObject().put("base", "spool").put("light", variant).put("dark", variant);
                    MainActivityGoalTest.ShadowClient.calls.clear();
                    assertEquals(NativeAppearancePreferences.Update.SAVED, preferences.update("palette", new org.json.JSONObject()
                            .put("theme_style", "custom").put("custom_colors", custom)));
                    NativeAppearanceSnapshot next = runtime.snapshot();
                    int surface = android.graphics.Color.parseColor(background);
                    assertFalse(next.themePalette.fallback); assertEquals(surface, next.palette.surface);
                    assertEquals(mode.equals("dark"), next.dark); assertTrue(next.paletteChanged);
                    assertFalse(next.typographyChanged); assertFalse(next.layoutChanged);
                    assertEquals(before.typographyRevision, next.typographyRevision); assertEquals(before.layoutRevision, next.layoutRevision);
                    // target 35+ 的系统栏由平台强制透明，最终底色来自窗口底层。
                    int barColor = android.os.Build.VERSION.SDK_INT >= 35 ? android.graphics.Color.TRANSPARENT : surface;
                    assertEquals(barColor, window.getStatusBarColor()); assertEquals(barColor, window.getNavigationBarColor());
                    assertEquals(surface, ((android.graphics.drawable.ColorDrawable) decor.getBackground()).getColor());
                    assertEquals(background.equals("#FFFFFF") ? light : 0, decor.getSystemUiVisibility() & light);
                    assertEquals(retained, decor.getSystemUiVisibility() & retained);
                    assertEquals(surface, ((android.graphics.drawable.ColorDrawable) root.getBackground()).getColor());
                    assertSame(root, h.get("root")); assertSame(composer, h.composer()); assertSame(editable, composer.input.getText());
                    assertSame(inputLayout, composer.input.getLayout()); assertEquals(textSize, composer.input.getTextSize(), .01f);
                    assertEquals(5, composer.input.getSelectionStart()); assertEquals(12, composer.input.getSelectionEnd());
                    assertEquals(3, android.view.inputmethod.BaseInputConnection.getComposingSpanStart(editable));
                    assertEquals(15, android.view.inputmethod.BaseInputConnection.getComposingSpanEnd(editable));
                    layout(root); idle(); assertEquals(inputHeight, composer.input.getHeight());
                    assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty()); assertTrue(h.io.jobs.isEmpty());
                }
            }
        }
    }

    private void assertThemeSelection(NativeAppearanceSection appearance, String theme, NativeUi ui) {
        String[] values = {"light", "dark", "system"};
        for (int i = 0; i < values.length; i++) {
            ViewGroup option = (ViewGroup) appearance.themes.getChildAt(i);
            boolean selected = theme.equals(values[i]);
            assertEquals(selected, option.isSelected());
            assertEquals(selected ? View.VISIBLE : View.GONE, option.getChildAt(2).getVisibility());
            android.view.accessibility.AccessibilityNodeInfo info = option.createAccessibilityNodeInfo();
            assertEquals(selected, info.isSelected());
            android.graphics.drawable.GradientDrawable fill = (android.graphics.drawable.GradientDrawable) option.getBackground().getCurrent();
            assertEquals(selected ? ui.soft : ui.input, fill.getColor().getDefaultColor());
        }
    }

    @Test public void retainedThemeTilesUpdateCheckmarksBackgroundsAndAccessibilityImmediately() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            change(h, "system", "en");
            h.call("openAppearance"); idle();
            NativeSettings dialog = h.get("appearanceDialog");
            NativeAppearanceSection appearance = dialog.content.appearance;
            View dark = appearance.themes.getChildAt(1), system = appearance.themes.getChildAt(2);
            assertThemeSelection(appearance, "system", h.get("ui"));
            MainActivityGoalTest.ShadowClient.calls.clear();
            for (String theme : new String[] {"dark", "light", "system", "dark"}) {
                int index = theme.equals("light") ? 0 : theme.equals("dark") ? 1 : 2;
                appearance.themes.getChildAt(index).performClick();
                assertEquals(theme, h.<String>get("theme"));
                assertThemeSelection(appearance, theme, h.get("ui"));
                assertSame(dialog, h.get("appearanceDialog"));
                assertSame(dark, appearance.themes.getChildAt(1)); assertSame(system, appearance.themes.getChildAt(2));
            }
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty()); assertTrue(h.io.jobs.isEmpty());
        }
    }

    @Test public void completedSummaryAndFormattedToolHeadingsFollowLocaleWithoutRebindingBodies() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            change(h, "light", "en");
            NativeUi ui = h.get("ui"); ViewGroup root = h.get("root");
            org.json.JSONObject turn = new org.json.JSONObject("{status:'completed',started_at:1000,finished_at:6000,model:'Back'}");
            NativeTurn response = new NativeTurn(ui, new org.json.JSONArray(), 0, 0, turn, false, link -> fail(link));
            org.json.JSONObject command = new org.json.JSONObject("{role:'assistant',kind:'tool_use',name:'Back',text:'Back user command'}");
            NativeToolDetail detail = new NativeToolDetail(ui, NativeActivityModel.display(ui, command, "codex"), link -> fail(link));
            root.addView(response); root.addView(detail); layout(root); idle();
            TextView summary = response.activity.summaryLabel;
            TextView heading = textView(detail, "COMMAND · BACK"); assertNotNull(heading);
            View body = detail.getChildAt(2);
            TextView source = textView(body, "Back user command"); assertNotNull(source);
            source.setText(source.getText(), TextView.BufferType.SPANNABLE);
            android.text.Spannable buffer = (android.text.Spannable) source.getText(); android.text.Selection.setSelection(buffer, 1, 6);
            MainActivityGoalTest.ShadowClient.calls.clear();
            for (String locale : new String[] {"zh-CN", "ja", "en"}) {
                change(h, "dark", locale); layout(root); idle();
                assertSame(summary, response.activity.summaryLabel);
                assertEquals(ui.t("Worked for {seconds}s", "seconds", 5) + " · Back", summary.getText().toString());
                assertSame(heading, detail.getChildAt(0));
                assertEquals((ui.t("Command") + " · Back").toUpperCase(java.util.Locale.ROOT), heading.getText().toString());
                assertSame(body, detail.getChildAt(2)); assertSame(buffer, source.getText());
                assertEquals("Back user command", source.getText().toString());
                assertEquals(1, android.text.Selection.getSelectionStart(buffer)); assertEquals(6, android.text.Selection.getSelectionEnd(buffer));
                assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty()); assertTrue(h.io.jobs.isEmpty());
            }
            root.removeView(response); root.removeView(detail);
        }
    }

    @Test public void retainedTaskHeadingsAndStepOutcomesKeepTheirLocaleAndStatusColors() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            change(h, "light", "en");
            NativeUi ui = h.get("ui"); ViewGroup root = h.get("root");
            NativeActivityModel.Activity task = new NativeActivityModel.Activity(); task.kind = "task";
            task.use = new org.json.JSONObject("{tool:{status:'running',task:{prompt:'Back prompt',summary:'Back summary',agent_type:'Back',background:true,tool_uses:2,tokens:120,steps:["
                    + "{kind:'shell',name:'Back',text:'Back command',status:'failed'},"
                    + "{kind:'shell',name:'Back',status:'declined'},{kind:'shell',name:'Back',status:'running'}]}}}");
            NativeToolDetail detail = new NativeToolDetail(ui, task, link -> fail(link));
            root.addView(detail); layout(root); idle();
            TextView prompt = textView(detail, "PROMPT"), recent = textView(detail, "RECENT STEPS"), latest = textView(detail, "LATEST UPDATE");
            TextView failed = textView(detail, "Failed"), declined = textView(detail, "Declined"), running = textView(detail, "Running");
            assertNotNull(prompt); assertNotNull(recent); assertNotNull(latest); assertNotNull(failed); assertNotNull(declined); assertNotNull(running);
            View promptBody = detail.getChildAt(2);
            TextView promptSource = textView(promptBody, "Back prompt"); assertNotNull(promptSource);
            android.text.Spannable promptBuffer = (android.text.Spannable) promptSource.getText();
            android.text.Selection.setSelection(promptBuffer, 1, 5);
            NativeAppearancePreferences preferences = h.get("appearancePreferences");
            TextView facts = textView(detail, NativeActivityModel.taskFacts(ui, task, true).label(ui, 0)); assertNotNull(facts);
            MainActivityGoalTest.ShadowClient.calls.clear();
            for (String locale : new String[] {"en", "zh-CN", "ja", "en"}) {
                change(h, locale.equals("en") ? "light" : "dark", locale);
                preferences.update("code", new org.json.JSONObject().put("code_theme", ui.dark ? "light" : "dark"));
                preferences.update("palette", new org.json.JSONObject().put("theme_style", locale.equals("en") ? "mist" : "forest"));
                layout(root); idle();
                assertSame(prompt, textView(detail, ui.t("Prompt").toUpperCase(java.util.Locale.ROOT)));
                assertSame(recent, textView(detail, ui.t("Recent steps").toUpperCase(java.util.Locale.ROOT)));
                assertSame(latest, textView(detail, ui.t("Latest update").toUpperCase(java.util.Locale.ROOT)));
                assertSame(failed, textView(detail, ui.t("Failed"))); assertEquals(ui.error, failed.getCurrentTextColor());
                assertSame(declined, textView(detail, ui.t("Declined"))); assertEquals(ui.error, declined.getCurrentTextColor());
                assertSame(running, textView(detail, ui.t("Running"))); assertEquals(ui.muted, running.getCurrentTextColor());
                assertSame(promptBody, detail.getChildAt(2));
                assertSame(facts, textView(detail, NativeActivityModel.taskFacts(ui, task, true).label(ui, 0)));
                assertSame(promptSource, textView(detail, "Back prompt")); assertSame(promptBuffer, promptSource.getText());
                assertEquals(ui.text, promptSource.getCurrentTextColor()); assertEquals(ui.selected, promptSource.getHighlightColor());
                assertEquals(ui.input, ((android.graphics.drawable.ColorDrawable) promptSource.getBackground()).getColor());
                assertEquals(1, android.text.Selection.getSelectionStart(promptBuffer)); assertEquals(5, android.text.Selection.getSelectionEnd(promptBuffer));
                assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty()); assertTrue(h.io.jobs.isEmpty());
            }
            root.removeView(detail);
        }
    }

    private TextView textView(View root, String expected) {
        if (root instanceof TextView && expected.contentEquals(((TextView) root).getText())) return (TextView) root;
        if (root instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
            TextView result = textView(((ViewGroup) root).getChildAt(i), expected); if (result != null) return result;
        }
        return null;
    }

    @Test public void approvalRawDetailKeepsSelectionAndCodeSizeWhileFollowingAppTheme() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            String source = "{\"path\":\"a.txt\"}";
            org.json.JSONObject approval = new org.json.JSONObject().put("id", "appearance-approval")
                    .put("kind", "approval").put("title", "Approval required").put("detail", source);
            View card = ReflectionHelpers.callInstanceMethod(h.activity, "approvalCard",
                    ReflectionHelpers.ClassParameter.from(String.class, h.<String>get("chatID")),
                    ReflectionHelpers.ClassParameter.from(String.class, ""), ReflectionHelpers.ClassParameter.from(org.json.JSONObject.class, approval));
            h.<ViewGroup>get("root").addView(card); layout(h.get("root")); idle();
            TextView detail = textView(card, source); assertNotNull(detail);
            android.text.Spannable buffer = (android.text.Spannable) detail.getText(); android.text.Selection.setSelection(buffer, 1, 8);
            MainActivityGoalTest.ShadowClient.calls.clear();
            change(h, "dark", "ja");
            NativeAppearancePreferences preferences = h.get("appearancePreferences");
            preferences.update("code", new org.json.JSONObject("{\"code_size\":\"larger\",\"code_theme\":\"light\"}"));
            assertSame(detail, textView(card, source)); assertSame(buffer, detail.getText());
            assertEquals(1, android.text.Selection.getSelectionStart(buffer)); assertEquals(8, android.text.Selection.getSelectionEnd(buffer));
            assertEquals(android.util.TypedValue.applyDimension(android.util.TypedValue.COMPLEX_UNIT_SP, 14,
                    detail.getResources().getDisplayMetrics()), detail.getTextSize(), .01f);
            NativeUi ui = h.get("ui");
            assertEquals(ui.text, detail.getCurrentTextColor()); assertEquals(ui.selected, detail.getHighlightColor());
            assertEquals(ui.elevated, ((android.graphics.drawable.GradientDrawable) detail.getBackground()).getColor().getDefaultColor());
            long revision = h.<NativeTypographyRuntime>get("typographyRuntime").revision();
            preferences.update("code", new org.json.JSONObject("{\"code_theme\":\"dark\"}"));
            assertEquals(revision, h.<NativeTypographyRuntime>get("typographyRuntime").revision());
            assertEquals(ui.text, detail.getCurrentTextColor());
            for (String mode : new String[] {"light", "dark"}) for (String style : new String[] {"mist", "forest"}) {
                change(h, mode, "ja");
                preferences.update("palette", new org.json.JSONObject().put("theme_style", style));
                preferences.update("code", new org.json.JSONObject().put("code_theme", ui.dark ? "light" : "dark"));
                assertEquals(ui.text, detail.getCurrentTextColor()); assertEquals(ui.selected, detail.getHighlightColor());
                assertEquals(ui.elevated, ((android.graphics.drawable.GradientDrawable) detail.getBackground()).getColor().getDefaultColor());
                assertSame(buffer, detail.getText()); assertEquals(1, detail.getSelectionStart()); assertEquals(8, detail.getSelectionEnd());
            }
            assertSame(buffer, detail.getText()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            int horizontal = card.getPaddingLeft(), vertical = card.getPaddingTop();
            preferences.update("layout", new org.json.JSONObject("{\"density\":\"comfortable\",\"corner_style\":\"rounded\"}"));
            assertEquals(horizontal, card.getPaddingLeft());
            assertEquals(Math.round(vertical * 1.25f), card.getPaddingTop());
            assertEquals(h.<NativeUi>get("ui").soft, ((android.graphics.drawable.GradientDrawable) card.getBackground()).getColor().getDefaultColor());
            android.widget.ImageView icon = (android.widget.ImageView) ((ViewGroup) ((ViewGroup) card).getChildAt(0)).getChildAt(0);
            assertEquals(h.<NativeUi>get("ui").primary, icon.getImageTintList().getDefaultColor());
            assertEquals(h.<NativeUi>get("ui").error, h.<NativeUi>get("ui").chatPresentation.color("error"));
            assertSame(buffer, detail.getText()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            h.<ViewGroup>get("root").removeView(card);
        }
    }

    @Test public void workingIndicatorKeepsItsAnimatorForPaletteAndStopsForReducedMotion() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            NativeUi ui = h.get("ui"); ViewGroup root = h.get("root");
            NativeChatStatus status = new NativeChatStatus(ui);
            root.addView(status); layout(root); idle();
            Object animator = ReflectionHelpers.getField(status, "beat"); assertNotNull(animator);
            change(h, "dark", "ja");
            assertSame(animator, ReflectionHelpers.getField(status, "beat"));
            assertEquals(NativeText.translate("Working", "ja"), status.getContentDescription().toString());
            h.<NativeAppearancePreferences>get("appearancePreferences").update("accessibility", new org.json.JSONObject("{\"motion\":\"reduce\"}"));
            assertNull(ReflectionHelpers.getField(status, "beat")); assertSame(ui, h.get("ui"));
            root.removeView(status);
        }
    }

    @Test public void systemConfigurationKeepsTheMountedTreeAndEditableComposition() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            change(h, "system", "system");
            View root = h.get("root"), history = h.get("markwonHistory");
            NativeUi.Composer composer = h.composer();
            composer.input.setText("Configuration must keep this composition"); composer.input.setSelection(7, 13);
            android.text.Editable editable = composer.input.getText();
            composing(composer.input, 2, 17);
            h.call("openAppearance"); idle(); NativeSettings settings = h.get("appearanceDialog");
            View content = settings.content;
            android.content.res.Configuration config = new android.content.res.Configuration(h.activity.getResources().getConfiguration());
            config.fontScale = 2; config.uiMode = (config.uiMode & ~android.content.res.Configuration.UI_MODE_NIGHT_MASK)
                    | android.content.res.Configuration.UI_MODE_NIGHT_YES;
            config.setLocale(java.util.Locale.JAPANESE);
            h.activity.getResources().updateConfiguration(config, h.activity.getResources().getDisplayMetrics());
            MainActivityGoalTest.ShadowClient.calls.clear();
            h.activity.onConfigurationChanged(config); layout(root); idle();
            assertSame(root, h.get("root")); assertSame(history, h.get("markwonHistory")); assertSame(composer, h.composer());
            assertSame(settings, h.get("appearanceDialog")); assertSame(content, settings.content); assertTrue(settings.isShowing());
            assertSame(editable, composer.input.getText()); assertEquals(7, composer.input.getSelectionStart()); assertEquals(13, composer.input.getSelectionEnd());
            assertEquals(2, android.view.inputmethod.BaseInputConnection.getComposingSpanStart(editable));
            assertEquals(17, android.view.inputmethod.BaseInputConnection.getComposingSpanEnd(editable));
            assertTrue(h.<NativeUi>get("ui").dark); assertEquals("ja", h.<NativeUi>get("ui").locale);
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty()); assertTrue(h.io.jobs.isEmpty());
        }
    }

    @Test public void localChoicesStayAvailableWithoutAnAuthenticatedConnection() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            h.set("user", null); h.set("client", null); h.call("openAppearance"); idle();
            NativeSettings dialog = h.get("appearanceDialog"); View root = h.get("root");
            assertNull(Shadows.shadowOf(h.activity).getNextStartedActivity());
            dialog.content.repository.performClick();
            android.content.Intent repository = Shadows.shadowOf(h.activity).getNextStartedActivity();
            assertNotNull(repository);
            assertEquals(android.content.Intent.ACTION_VIEW, repository.getAction());
            assertEquals("https://github.com/LarchLiu/spool", repository.getDataString());
            assertTrue(repository.hasCategory(android.content.Intent.CATEGORY_BROWSABLE));
            assertNull(Shadows.shadowOf(h.activity).getNextStartedActivity());
            change(h, "dark", "zh-CN");
            assertEquals("dark", h.<String>get("theme")); assertEquals("zh-CN", h.<String>get("language"));
            assertTrue(dialog.content.appearance.language.isEnabled()); assertTrue(dialog.content.appearance.themes.getChildAt(1).isEnabled());
            assertSame(root, h.get("root")); assertNull(h.get("client"));
            assertTrue(h.<NativeUi>get("ui").dark); assertEquals("zh-CN", h.<NativeUi>get("ui").locale);
            assertEquals("zh-CN", h.activity.getPreferences(android.app.Activity.MODE_PRIVATE).getString("language", ""));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty()); assertTrue(h.io.jobs.isEmpty());
        }
    }

    private void layout(View view) {
        view.measure(View.MeasureSpec.makeMeasureSpec(360, View.MeasureSpec.EXACTLY),
                View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
        view.layout(0, 0, 360, 800);
    }

    private void snapshot(View view, String name) throws Exception {
        layout(view);
        android.graphics.Bitmap bitmap = android.graphics.Bitmap.createBitmap(360, 800, android.graphics.Bitmap.Config.ARGB_8888);
        view.draw(new android.graphics.Canvas(bitmap));
        java.io.File directory = new java.io.File(System.getProperty("spool.ui.artifacts"));
        assertTrue(directory.isDirectory() || directory.mkdirs());
        try (java.io.FileOutputStream output = new java.io.FileOutputStream(new java.io.File(directory, name))) {
            bitmap.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, output);
        } finally { bitmap.recycle(); }
    }

    @Test public void openingAndClosingSettingsKeepsTheSidebarAndBackDismissesOnlyTheDialog() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.call("openSidebar"); idle(); layout(h.get("root"));
            NativeSidebar sidebar = h.get("sidebar"); Object drawer = h.get("drawer");
            h.call("openSettings"); idle();
            assertSame(sidebar, h.get("sidebar")); assertSame(drawer, h.get("drawer"));
            assertEquals("sidebar", h.<String>get("panel"));
            assertTrue(h.<NativeSettings>get("settingsDialog").isShowing());
            h.call("back"); idle();
            assertNull(h.get("settingsDialog")); assertSame(sidebar, h.get("sidebar")); assertSame(drawer, h.get("drawer"));
        }
    }

    @Test public void themeAndLanguageImmediatelyUpdateTheOpenSidebarBehindTheSameAppearanceWindow() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            org.json.JSONArray chats = new org.json.JSONArray();
            for (int i = 0; i < 30; i++) chats.put(new org.json.JSONObject().put("id", "chat-" + i).put("title", "Conversation " + i)
                    .put("project_id", "project-one").put("backend", "codex").put("status", "completed").put("updated_at", i));
            h.set("chats", chats); h.<NativeSidebarState>get("sidebarState").recentLimit = 30;
            h.composer().input.setText("Draft behind appearance dialog");
            h.call("openSidebar"); layout(h.get("root")); idle();
            NativeSidebar original = h.get("sidebar"); original.scroll.scrollTo(0, 120);
            assertEquals(120, original.scroll.getScrollY());
            h.call("openAppearance"); idle();
            NativeSettings dialog = h.get("appearanceDialog"); View decor = dialog.getWindow().getDecorView();
            assertEquals("Settings", dialog.content.title.getText().toString());
            assertSame(original, h.get("sidebar"));
            change(h, "dark", "ja"); layout(h.get("root")); idle();
            assertSame(dialog, h.get("appearanceDialog")); assertSame(decor, dialog.getWindow().getDecorView()); assertTrue(dialog.isShowing());
            assertEquals("sidebar", h.<String>get("panel")); assertNotNull(h.get("drawer"));
            assertTrue(h.<NativeUi>get("ui").dark); assertEquals("ja", h.<NativeUi>get("ui").locale);
            NativeSidebar updated = h.get("sidebar");
            assertEquals(120, updated.scroll.getScrollY());
            assertEquals(NativeText.translate("Close sidebar", "ja"), updated.brand.getChildAt(updated.brand.getChildCount() - 1).getContentDescription());
            assertEquals(NativeText.translate("App settings", "ja"), updated.brand.getChildAt(updated.brand.getChildCount() - 2).getContentDescription());
            assertEquals("Draft behind appearance dialog", h.composer().input.getText().toString());
            h.call("closeAppearance"); assertSame(updated, h.get("sidebar"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }

    private void desktopEvent(String raw) {
        MainActivityWorkspaceEventsTest.event("desktop", raw);
    }

    @Test public void websocketAvailabilityUpdatesTheFooterAndSurvivesAppearanceChangesWithoutPolling() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            MainActivityGoalTest.ShadowClient.responder = call -> call.get(1).equals("/api/adb")
                    ? "{status:200,body:'{available:false,reason:\"not_authorized\"}'}" : MainActivityGoalTest.ShadowClient.response;
            MainActivityWorkspaceEventsTest.install(h); h.call("startWorkspace"); h.io.run();
            MainActivityWorkspaceEventsTest.event("ready", "{}");
            h.call("openSidebar"); idle();
            assertNull(h.<NativeSidebar>get("sidebar").remote);
            desktopEvent("{available:true}");
            NativeSidebar first = h.get("sidebar");
            assertNotNull(first.remote);
            assertSame(first.remote, first.footer.getChildAt(first.footer.getChildCount() - 3));
            snapshot(h.get("root"), "sidebar-remote-light.png");
            change(h, "dark", "ja");
            assertSame(first, h.get("sidebar"));
            assertNotNull(h.<NativeSidebar>get("sidebar").remote);
            snapshot(h.get("root"), "sidebar-remote-dark.png");
            change(h, "light", "zh-CN");
            assertNotNull(h.<NativeSidebar>get("sidebar").remote);
            h.call("openSettings"); idle(); h.call("closeSettings");
            assertNotNull(h.<NativeSidebar>get("sidebar").remote);
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(10000));
            while (!h.io.jobs.isEmpty()) { h.io.jobs.remove(0).run(); idle(); }
            for (java.util.List<String> call : MainActivityGoalTest.ShadowClient.calls) {
                if (call.get(1).equals("/api/federation/agents")) {
                    // The composer's independent call reports also refresh during this interval.
                    assertEquals("calls", new org.json.JSONObject(call.get(2)).optString("operation"));
                } else assertEquals("Remote desktop availability uses WebSocket events", "/api/adb", call.get(1));
            }
            assertTrue(h.io.jobs.isEmpty());
            desktopEvent("{available:false}");
            assertNull(h.<NativeSidebar>get("sidebar").remote);
            desktopEvent("{available:true}");
            h.<NativeSidebar>get("sidebar").remote.performClick();
            assertNotNull(h.get("desktopDialog"));
            assertNull(h.get("sidebar"));
        }
    }

    @Test public void disconnectedOrReplacedWorkspaceCannotRestoreAnOldServersRemoteEntry() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            MainActivityWorkspaceEventsTest.install(h); h.call("startWorkspace"); h.io.run();
            EventListener old = MainActivityGoalTest.ShadowClient.workspaceListener;
            MainActivityWorkspaceEventsTest.event("ready", "{}");
            h.call("openSidebar"); desktopEvent("{available:true}");
            assertNotNull(h.<NativeSidebar>get("sidebar").remote);
            h.call("stopStreams");
            assertNull(h.<NativeSidebar>get("sidebar").remote);
            old.onEvent("desktop", "{available:true}"); idle();
            assertNull(h.<NativeSidebar>get("sidebar").remote);
            h.call("clearWorkspace"); h.call("render");
            old.onEvent("desktop", "{available:true}"); idle();
            assertFalse(h.<Boolean>get("desktopAvailable"));
            assertNull(h.<NativeSidebar>get("sidebar").remote);
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }
}
