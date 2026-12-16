package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.graphics.Color;
import android.graphics.Rect;
import android.os.Looper;
import android.view.KeyEvent;
import android.view.View;
import android.view.ViewGroup;
import android.widget.FrameLayout;
import android.widget.TextView;
import java.io.File;
import java.io.FileOutputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicReference;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.Shadows;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = 35)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
public class NativePermissionTest {
    private JSONArray cases() throws Exception {
        try (java.io.InputStream input = getClass().getResourceAsStream("/web-behavior.json")) {
            return new JSONObject(new String(input.readAllBytes(), StandardCharsets.UTF_8)).getJSONArray("permissionCases");
        }
    }
    private JSONObject catalog(JSONObject item) throws Exception {
        return item.has("modes") ? new JSONObject().put("modes", item.getJSONArray("modes")) : null;
    }
    private View tagged(View root, String tag) { return root.findViewWithTag(tag); }
    private void layout(View view, int width) {
        view.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
        view.layout(0, 0, view.getMeasuredWidth(), view.getMeasuredHeight());
    }
    private JSONObject box(ViewGroup root, View view) throws Exception {
        Rect rect = new Rect(0, 0, view.getWidth(), view.getHeight()); root.offsetDescendantRectToMyCoords(view, rect);
        return new JSONObject().put("x", rect.left).put("y", rect.top).put("width", rect.width()).put("height", rect.height());
    }
    private JSONObject text(ViewGroup root, TextView view) throws Exception {
        int color = view.getCurrentTextColor();
        return box(root, view).put("text", view.getText().toString())
                .put("color", "rgb(" + Color.red(color) + ", " + Color.green(color) + ", " + Color.blue(color) + ")");
    }
    private NativePermissionMenu menu(NativeUi ui, JSONObject item, java.util.function.Consumer<String> choose, Runnable retry) throws Exception {
        return new NativePermissionMenu(ui, item.getString("backend"), item.getString("selected"), catalog(item),
                item.optBoolean("loading"), item.optBoolean("failed"), choose, retry);
    }

    private View acpRow(View root, String label) {
        String description = String.valueOf(root.getContentDescription());
        if (root.isFocusable() && (label.equals(description) || description.startsWith(label + ", "))) return root;
        if (root instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
            View result = acpRow(((ViewGroup) root).getChildAt(i), label); if (result != null) return result;
        }
        return null;
    }
    private boolean containsText(View root, String text) {
        java.util.ArrayList<View> views = new java.util.ArrayList<>(); root.findViewsWithText(views, text, View.FIND_VIEWS_WITH_TEXT); return !views.isEmpty();
    }
    private void acp(MainActivityGoalTest.Harness h, boolean catalog) throws Exception {
        h.set("backend", "acp:antigravity");
        h.set("agents", new JSONArray().put(new JSONObject("{backend:'acp:antigravity',enabled:true,installed:true}")
                .put("capabilities", new JSONObject().put("config_catalog", catalog))));
        h.set("permissionCatalog", null);
        if (h.<JSONObject>get("chat") != null) h.<JSONObject>get("chat").put("backend", "acp:antigravity");
        h.call("updateComposer"); Shadows.shadowOf(Looper.getMainLooper()).idle();
    }

    @Test @Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @org.robolectric.annotation.LooperMode(org.robolectric.annotation.LooperMode.Mode.PAUSED)
    public void acpUsesRealPermissionButtonShieldAnchorMutualDismissalAndKeyboardFocus() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            acp(h, true);
            MainActivityGoalTest.ShadowClient.response = new JSONObject().put("status", 200).put("body", "{source:'candidate',config_options:[{id:'model',name:'Agent model',type:'select',current_value:null,options:[{value:'one',name:'One'}]},{id:'mode',name:'Execution choice',type:'select',current_value:null,options:[{value:'plan',name:'Plan execution'}]}]}").toString();
            h.io.run(); NativeUi ui = h.get("ui");
            NativeUi.ChoiceButton anchor = h.get("permissionButton"), model = h.get("modelButton");
            assertEquals(View.VISIBLE, anchor.getVisibility()); assertTrue(anchor.permission); assertEquals("shield-question", anchor.kind);
            assertEquals("Default", anchor.label.getText().toString());
            int modelIndex = ((ViewGroup) model.getParent()).indexOfChild(model);
            assertEquals(modelIndex - 1, ((ViewGroup) anchor.getParent()).indexOfChild(anchor));
            assertTrue(anchor.getRight() <= model.getLeft());
            model.performClick(); NativePopover modelPopup = h.get("modelPopover"); assertTrue(modelPopup.isShowing());
            NativeAgentConfigMenu modelContent = h.get("agentConfigModelMenu");
            anchor.setFocusableInTouchMode(true); assertTrue(anchor.performClick()); Shadows.shadowOf(Looper.getMainLooper()).idle();
            NativePopover popup = h.get("agentConfigPermissionPopover"); assertTrue(popup.isShowing()); assertFalse(modelPopup.isShowing());
            assertTrue(anchor.isActivated()); assertFalse(model.isActivated()); assertSame(modelContent, h.get("agentConfigModelMenu"));
            NativeAgentConfigMenu content = h.get("agentConfigPermissionMenu");
            assertNull(acpRow(content, "Agent model")); assertNull(acpRow(content, "Execution choice"));
            assertNotNull(acpRow(content, "Plan execution"));
            assertFalse(containsText(content, "Execution choice"));
            assertFalse(containsText(content, "Agent execution mode · Does not change Spool permissions"));
            assertFalse(containsText(content, "Candidate settings")); assertFalse(containsText(content, "Confirmed agent setting"));
            NativePopupFrame frame = (NativePopupFrame) popup.panel().getParent();
            int[] position = new int[2]; anchor.getLocationOnScreen(position);
            assertEquals(position[0] - ui.dp(35), frame.window.left + frame.panel.left);
            assertEquals(position[1] - frame.panel.height() - ui.dp(12), frame.window.top + frame.panel.top);
            Rect viewport = new Rect(); anchor.getWindowVisibleDisplayFrame(viewport);
            assertEquals(Math.min(ui.dp(320), viewport.width() - ui.dp(48)), frame.panel.width());
            View execution = acpRow(content, "Plan execution"); assertTrue(execution.requestFocus());
            assertTrue(frame.dispatchKeyEvent(new KeyEvent(KeyEvent.ACTION_DOWN, KeyEvent.KEYCODE_ESCAPE)));
            assertFalse(popup.isShowing()); assertTrue(anchor.hasFocus()); assertFalse(anchor.isActivated());
            anchor.performClick(); popup = h.get("agentConfigPermissionPopover"); content = h.get("agentConfigPermissionMenu");
            acpRow(content, "Plan execution").performClick();
            assertFalse(popup.isShowing()); assertTrue(anchor.hasFocus());
            anchor.performClick(); content = h.get("agentConfigPermissionMenu");
            View selected = acpRow(content, "Plan execution");
            assertTrue(selected.isSelected()); assertTrue(selected.createAccessibilityNodeInfo().isCheckable()); assertTrue(selected.createAccessibilityNodeInfo().isChecked());
            assertFalse(containsText(content, "Settings draft")); assertNull(acpRow(content, "Agent default"));
            anchor.performClick(); popup = h.get("agentConfigPermissionPopover"); model.performClick();
            assertFalse(popup.isShowing()); assertTrue(h.<NativePopover>get("modelPopover").isShowing());
            anchor.performClick(); popup = h.get("agentConfigPermissionPopover"); anchor.performClick(); assertFalse(popup.isShowing());
            assertNull(h.get("permissionMenu")); assertEquals("", h.<String>get("permission"));
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size()); assertTrue(h.io.jobs.isEmpty()); assertNull(h.get("chat"));
        }
    }

    @Test @Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @org.robolectric.annotation.LooperMode(org.robolectric.annotation.LooperMode.Mode.PAUSED)
    public void coldAndPartialAcpPermissionsUseDefaultAndDiscoveryRetryWithoutNativeModes() throws Exception {
        for (boolean modern : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.<JSONObject>get("chat").put("agent_state", new JSONObject("{status:'not_prepared',capabilities:{},config_options:[]}"));
            acp(h, modern);
            if (modern) {
                MainActivityGoalTest.ShadowClient.response = new JSONObject().put("status", 500).put("body", "{error:'Directory unavailable'}").toString(); h.io.run();
            }
            NativeUi.ChoiceButton anchor = h.get("permissionButton"); assertEquals("Default", anchor.label.getText().toString());
            anchor.performClick(); NativeAgentConfigMenu content = h.get("agentConfigPermissionMenu");
            assertTrue(containsText(content, "Configuration not discovered yet"));
            assertFalse(containsText(content, "Permissions are managed by the agent"));
            assertNull(acpRow(content, "Prepare agent")); assertNull(acpRow(content, "Full access")); assertNull(acpRow(content, "Accept edits"));
            assertTrue(h.io.jobs.isEmpty()); assertEquals(modern ? 1 : 0, MainActivityGoalTest.ShadowClient.calls.size());
            if (modern) {
                assertNotNull(acpRow(content, "Retry")); acpRow(content, "Retry").performClick(); assertEquals(1, h.io.jobs.size());
                MainActivityGoalTest.ShadowClient.response = new JSONObject().put("status", 200).put("body", "{source:'unavailable',config_options:[]}").toString(); h.io.run();
                assertNull(acpRow(content, "Retry")); assertTrue(containsText(content, "Configuration not discovered yet"));
            }
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call -> call.get(0).equals("GET")));
            assertEquals("chat-one", h.<String>get("chatID"));
        }
    }

    @Test @Config(sdk = {26, 35}) public void acpPermissionChoiceMatchesNativeViewGeometryAndKeepsOnlyChoiceDescription() throws Exception {
        for (boolean dark : new boolean[] {false, true}) {
            NativeUi ui = new NativeUi(RuntimeEnvironment.getApplication(), dark, "en");
            String description = NativePermissionMenu.description(ui, "plan");
            JSONObject option = new JSONObject("{id:'mode',name:'Execution mode',description:'Repeated option description',category:'mode',type:'select',current_value:'plan'}")
                    .put("options", new JSONArray().put(new JSONObject().put("value", "plan").put("name", "Plan").put("description", description)));
            JSONObject state = new JSONObject("{status:'ready',capabilities:{config:true},cleanup:'process-group-limited'}").put("config_options", new JSONArray().put(option));
            NativeAgentConfigMenu acp = new NativeAgentConfigMenu(ui, NativePopover.permission(ui), "acp:antigravity", NativeAgentConfig.Partition.PERMISSION, state, true,
                    (settings, done) -> done.accept(null), error -> fail(error.toString()));
            NativePermissionMenu nativeMenu = new NativePermissionMenu(ui, "claude", "plan", new JSONObject("{modes:[{id:'plan',available:true}]}"), false, false, value -> {}, () -> {});
            layout(acp, ui.dp(302)); layout(nativeMenu, ui.dp(302));
            ViewGroup actual = (ViewGroup) acpRow(acp, "Plan"), expected = (ViewGroup) nativeMenu.findViewWithTag("option:plan");
            assertEquals(expected.getWidth(), actual.getWidth()); assertEquals(expected.getHeight(), actual.getHeight());
            assertEquals(3, actual.getChildCount());
            for (int i = 0; i < actual.getChildCount(); i++) {
                View item = actual.getChildAt(i), original = expected.getChildAt(i);
                assertEquals(original.getLeft(), item.getLeft()); assertEquals(original.getTop(), item.getTop());
                assertEquals(original.getWidth(), item.getWidth()); assertEquals(original.getHeight(), item.getHeight());
                if (item instanceof TextView) { assertEquals(((TextView) original).getTextSize(), ((TextView) item).getTextSize(), .01); assertEquals(((TextView) original).getText().toString(), ((TextView) item).getText().toString()); }
            }
            assertTrue(actual.createAccessibilityNodeInfo().isCheckable()); assertTrue(actual.createAccessibilityNodeInfo().isChecked());
            assertTrue(containsText(acp, description)); assertFalse(containsText(acp, "Execution mode")); assertFalse(containsText(acp, "Repeated option description"));
            assertFalse(containsText(acp, "Limited process cleanup")); assertFalse(containsText(acp, "Detached agent processes"));
            assertTrue(containsText(acp, "Permissions")); assertTrue(containsText(acp, "Antigravity"));
        }
    }

    @Test @Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @org.robolectric.annotation.LooperMode(org.robolectric.annotation.LooperMode.Mode.PAUSED)
    public void connectedAcpPermissionSuccessClosesAndFailureKeepsMenuAndError() throws Exception {
        for (boolean fail : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject state = new JSONObject("{status:'ready',connected:true,capabilities:{config:true},config_options:[{id:'mode',name:'Execution mode',category:'mode',type:'select',current_value:'default',options:[{value:'default',name:'Default execution'},{value:'plan',name:'Plan execution'}]}]}");
            h.<JSONObject>get("chat").put("agent_state", state); acp(h, false);
            View anchor = h.get("permissionButton"); anchor.setFocusableInTouchMode(true); anchor.performClick();
            NativePopover popup = h.get("agentConfigPermissionPopover"); NativeAgentConfigMenu content = h.get("agentConfigPermissionMenu");
            acpRow(content, "Plan execution").performClick(); assertTrue(popup.isShowing());
            assertTrue(containsText(content, "Saving…"));
            MainActivityGoalTest.ShadowClient.response = fail ? new JSONObject().put("status", 409).put("body", "{error:'Permission save failed'}").toString()
                    : new JSONObject().put("status", 200).put("body", state.toString()).toString();
            h.io.run();
            assertEquals(fail, popup.isShowing());
            if (fail) { assertTrue(containsText(content, "Permission save failed")); assertTrue(acpRow(content, "Default execution").isSelected()); }
            else assertTrue(anchor.hasFocus());
            JSONObject payload = new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(0).get(2));
            assertEquals(1, payload.length()); assertEquals("plan", payload.getJSONObject("config_options").getString("mode"));
            assertFalse(payload.has("permission_mode")); assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
        }
    }

    @Test @Config(sdk = {26, 35}) public void fullAccessRequiresOneExplicitConfirmationAndCanBeCancelledOrDismissed() throws Exception {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false);
            AtomicReference<String> chosen = new AtomicReference<>();
            JSONObject data = cases().getJSONObject(0);
            NativePermissionMenu menu = menu(ui, data, chosen::set, () -> {});
            FrameLayout page = new FrameLayout(ui.context); View anchor = ui.button("Permissions", false, () -> {}); anchor.setFocusableInTouchMode(true);
            FrameLayout.LayoutParams params = new FrameLayout.LayoutParams(80, 32); params.leftMargin = 68; params.topMargin = 700;
            page.addView(anchor, params); controller.get().setContentView(page);
            page.measure(View.MeasureSpec.makeMeasureSpec(360, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY)); page.layout(0, 0, 360, 800);
            menu.show(anchor); Shadows.shadowOf(Looper.getMainLooper()).idle();
            tagged(menu, "option:dontAsk").performClick(); assertNull(chosen.get());
            tagged(menu, "option:fullAccess").performClick(); assertNull(chosen.get());
            int count = menu.flow.getChildCount();
            tagged(menu, "option:fullAccess").performClick(); assertEquals(count, menu.flow.getChildCount());
            tagged(menu, "cancel").performClick(); assertNull(tagged(menu, "confirmation")); assertNull(chosen.get());
            tagged(menu, "option:fullAccess").performClick();
            menu.bind("ask", null, true, false);
            tagged(menu, "enable").performClick(); assertNull("An outstanding discovery cannot enable full access", chosen.get());
            menu.bind("ask", catalog(data), false, false);
            View frame = menu.popover.panel().getParent() instanceof View ? (View) menu.popover.panel().getParent() : null;
            assertNotNull(frame); assertTrue(frame.dispatchKeyEvent(new KeyEvent(KeyEvent.ACTION_DOWN, KeyEvent.KEYCODE_ESCAPE)));
            assertFalse(menu.popover.isShowing()); assertTrue(anchor.hasFocus());
            menu.show(anchor); assertNull(tagged(menu, "confirmation"));
            tagged(menu, "option:fullAccess").performClick(); tagged(menu, "enable").performClick();
            assertEquals("fullAccess", chosen.get()); assertFalse(menu.popover.isShowing());
        }
    }

    @Test @Config(sdk = {26, 35}) public void discoveryStatesRetrySelectionReasonsAndBackendLabelsRemainNative() throws Exception {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            for (String locale : new String[] {"en", "zh-CN", "ja"}) {
                NativeUi ui = new NativeUi(controller.get(), false, locale);
                AtomicInteger retries = new AtomicInteger(); AtomicReference<String> chosen = new AtomicReference<>();
                NativePermissionMenu menu = new NativePermissionMenu(ui, "claude", "plan", null, true, false, chosen::set, retries::incrementAndGet);
                assertNotNull(tagged(menu, "loading")); assertNull(tagged(menu, "retry")); assertNull(tagged(menu, "scope"));
                menu.bind("plan", null, false, true); assertNull(tagged(menu, "loading"));
                tagged(menu, "retry").performClick(); assertEquals(1, retries.get());
                JSONObject data = cases().getJSONObject(1); menu.bind("plan", catalog(data), false, false);
                assertNull(tagged(menu, "failed")); assertNull(tagged(menu, "retry"));
                tagged(menu, "option:plan").performClick(); assertEquals("plan", chosen.get());
                assertEquals(ui.t("Auto"), NativePermissionMenu.label(ui, "claude", "auto"));
                assertEquals(ui.t("Approve for me"), NativePermissionMenu.label(ui, "codex", "auto"));
                NativePopover.PermissionOption selected = (NativePopover.PermissionOption) tagged(menu, "option:plan");
                android.view.accessibility.AccessibilityNodeInfo info = selected.createAccessibilityNodeInfo();
                assertTrue(info.isCheckable()); assertTrue(info.isChecked()); assertEquals("android.widget.Button", info.getClassName().toString());
            }
        }
    }

    @Test @Config(sdk = {26, 35}) public void permissionAnchorPlacementHeightLimitDangerInkAndKeyboardActionsMatchCss() throws Exception {
        for (String density : new String[] {"mdpi", "xxhdpi"}) {
            RuntimeEnvironment.setQualifiers("w360dp-h800dp-" + density);
            try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
                NativeUi ui = new NativeUi(controller.get(), false);
                NativeUi.ChoiceButton anchor = ui.new ChoiceButton(true, () -> {});
                anchor.bind(ui.t("Bypass permissions"), "shield-check", ui.t("Permissions"));
                anchor.setDanger(true); anchor.setFocusableInTouchMode(true);
                assertEquals(ui.primary, anchor.label.getCurrentTextColor());
                FrameLayout page = new FrameLayout(ui.context);
                FrameLayout.LayoutParams params = new FrameLayout.LayoutParams(ui.dp(58), ui.dp(32));
                params.leftMargin = ui.dp(68); params.topMargin = ui.dp(700); page.addView(anchor, params);
                controller.get().setContentView(page);
                page.measure(View.MeasureSpec.makeMeasureSpec(ui.dp(360), View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(ui.dp(800), View.MeasureSpec.EXACTLY));
                page.layout(0, 0, ui.dp(360), ui.dp(800));
                JSONObject catalog = new JSONObject().put("modes", new JSONArray().put(new JSONObject()
                        .put("id", "ask").put("available", true).put("reason", "A long permission reason. ".repeat(80))));
                AtomicReference<String> chosen = new AtomicReference<>();
                NativePermissionMenu menu = new NativePermissionMenu(ui, "codex", "ask", catalog, false, false, chosen::set, () -> {});
                menu.show(anchor); Shadows.shadowOf(Looper.getMainLooper()).idle();
                assertTrue(anchor.isActivated());
                NativePopupFrame frame = (NativePopupFrame) menu.popover.panel().getParent();
                Rect viewport = new Rect(); anchor.getWindowVisibleDisplayFrame(viewport);
                int[] position = new int[2]; anchor.getLocationOnScreen(position);
                assertEquals(position[0] - ui.dp(35), frame.window.left + frame.panel.left);
                assertEquals(position[1] - frame.panel.height() - ui.dp(12), frame.window.top + frame.panel.top);
                assertEquals(Math.min(ui.dp(580), Math.round(viewport.height() * .65f)), frame.panel.height());
                View option = tagged(menu, "option:ask"); assertTrue(option.requestFocus());
                assertTrue(option.dispatchKeyEvent(new KeyEvent(KeyEvent.ACTION_DOWN, KeyEvent.KEYCODE_SPACE)));
                assertNull(chosen.get());
                assertTrue(option.dispatchKeyEvent(new KeyEvent(KeyEvent.ACTION_UP, KeyEvent.KEYCODE_SPACE)));
                assertEquals("ask", chosen.get()); assertFalse(menu.popover.isShowing()); assertFalse(anchor.isActivated());
                anchor.setDanger(false); assertEquals(ui.muted, anchor.label.getCurrentTextColor());
            }
        }
    }
}
