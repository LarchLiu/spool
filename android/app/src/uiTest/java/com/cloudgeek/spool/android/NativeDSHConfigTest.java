package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.net.Uri;
import android.view.View;
import android.view.ViewGroup;
import java.util.ArrayList;
import java.util.List;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeDSHConfigTest {
    private JSONObject catalog(String model) throws Exception {
        JSONArray options = new JSONArray().put(new JSONObject("{id:'model',name:'Model',category:'model',type:'select',current_value:null,options:[{value:'alpha',name:'Alpha'},{value:'beta',name:'Beta'},{value:'plain',name:'Plain'}]}"));
        if (!model.equals("plain")) options.put(new JSONObject().put("id", "reasoning_effort").put("name", "Reasoning")
                .put("category", "thought_level").put("type", "select").put("current_value", JSONObject.NULL)
                .put("options", new JSONArray().put(new JSONObject("{value:'',name:'Default'}"))
                        .put(new JSONObject().put("value", model + "-effort").put("name", model + " effort"))));
        return new JSONObject().put("source", "candidate").put("scope", "same-native-source").put("config_options", options);
    }

    private JSONArray historyOptions(String model) throws Exception {
        JSONArray options = NativeChatState.copy(catalog(model)).getJSONArray("config_options");
        options.getJSONObject(0).put("current_value", model);
        if (options.length() > 1) options.getJSONObject(1).put("current_value", model + "-effort");
        return options;
    }

    private void useDSH(MainActivityGoalTest.Harness h) throws Exception {
        h.set("backend", "deepseek-harness"); h.set("permissionCatalog", null);
        h.set("agents", new JSONArray("[{backend:'deepseek-harness',version:'one',enabled:true,installed:true,capabilities:{config_catalog:true}}]"));
        h.<JSONObject>get("chat").put("backend", "deepseek-harness");
    }

    private String response(JSONObject value) throws Exception {
        return new JSONObject().put("status", 200).put("body", value.toString()).toString();
    }

    private List<View> views(View root) {
        List<View> result = new ArrayList<>(); result.add(root);
        if (root instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) result.addAll(views(((ViewGroup) root).getChildAt(i)));
        return result;
    }

    private void choose(MainActivityGoalTest.Harness h, String name) {
        View menu = h.get("modelMenu");
        views(menu).stream().filter(view -> view.isFocusable() && (name.equals(String.valueOf(view.getContentDescription()))
                || String.valueOf(view.getContentDescription()).startsWith(name + ", "))).findFirst().orElseThrow().performClick();
    }

    @Test public void literalDefaultModelAndAgentDefaultStayIndependentAcrossTargetCatalogRefreshes() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            h.set("backend", "deepseek-harness"); h.set("permissionCatalog", null);
            h.set("agents", new JSONArray("[{backend:'deepseek-harness',version:'one',enabled:true,installed:true,capabilities:{config_catalog:true}}]"));
            JSONObject directory = catalog("alpha");
            directory.getJSONArray("config_options").getJSONObject(0).getJSONArray("options")
                    .put(new JSONObject("{value:'default',name:'Literal default model'}"));
            h.call("updateComposer"); MainActivityGoalTest.ShadowClient.response = response(directory); h.io.run(); h.call("showModelMenu");
            NativeAgentModelMenu menu = h.get("modelMenu"); NativeAgentConfigController config = h.get("agentConfig");
            View baseline = menu.findViewWithTag("config:model:default"), literal = menu.findViewWithTag("config:model:string:default");
            assertNotNull(baseline); assertNotNull(literal); assertNotSame(baseline, literal);
            assertTrue(baseline.isSelected()); assertFalse(literal.isSelected()); assertTrue(literal.requestFocus());
            literal.performClick(); assertTrue(config.pending()); assertEquals("default", config.choices().getString("model"));
            MainActivityGoalTest.ShadowClient.response = response(directory); h.io.run();
            assertSame(baseline, menu.findViewWithTag("config:model:default")); assertSame(literal, menu.findViewWithTag("config:model:string:default"));
            assertTrue(literal.isSelected()); assertFalse(baseline.isSelected()); assertTrue(literal.hasFocus());
            List<String> read = MainActivityGoalTest.ShadowClient.calls.get(MainActivityGoalTest.ShadowClient.calls.size() - 1);
            assertEquals("default", new JSONObject(Uri.parse(read.get(1)).getQueryParameter("config_options")).getString("model"));
            baseline.performClick(); assertFalse(config.choices().has("model"));
            MainActivityGoalTest.ShadowClient.response = response(directory); h.io.run();
            assertSame(baseline, menu.findViewWithTag("config:model:default")); assertSame(literal, menu.findViewWithTag("config:model:string:default"));
            assertTrue(baseline.isSelected()); assertFalse(literal.isSelected());
            literal.performClick(); MainActivityGoalTest.ShadowClient.response = response(directory); h.io.run();
            assertEquals("default", config.choices().getString("model")); assertTrue(literal.isSelected()); assertFalse(baseline.isSelected());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call -> call.get(0).equals("GET")));
        }
    }

    @Test public void unsentModelRefreshesReasoningAndDropsOnlyObsoleteEffort() throws Exception {
        for (boolean existingEmptyChat : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(existingEmptyChat)) {
            h.set("backend", "deepseek-harness");
            h.set("agents", new JSONArray("[{backend:'deepseek-harness',version:'one',enabled:true,installed:true,catalog:{models:[]},capabilities:{config_catalog:true}}]"));
            if (existingEmptyChat) h.<JSONObject>get("chat").put("backend", "deepseek-harness");
            h.set("permissionCatalog", null);
            h.call("updateComposer");
            MainActivityGoalTest.ShadowClient.response = response(catalog("alpha")); h.io.run();
            NativeAgentConfigController config = h.get("agentConfig");
            config.saveDraft(new JSONObject("{reasoning_effort:'alpha-effort'}"));
            h.call("showModelMenu"); choose(h, "Beta");
            assertEquals("beta", config.choices().getString("model"));
            MainActivityGoalTest.ShadowClient.response = response(catalog("beta")); h.io.run();
            assertEquals("beta", config.choices().getString("model"));
            assertFalse(config.choices().has("reasoning_effort"));
            assertFalse(config.stale());
            List<String> read = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).startsWith("/api/agents/config?")).reduce((a,b) -> b).orElseThrow();
            JSONObject query = new JSONObject(Uri.parse(read.get(1)).getQueryParameter("config_options"));
            assertEquals("beta", query.getString("model")); assertEquals(1, query.length());
            assertEquals("beta-effort", config.directory.getJSONArray("config_options").getJSONObject(1).getJSONArray("options").getJSONObject(1).getString("value"));
            config.saveDraft(new JSONObject("{model:'beta',reasoning_effort:'beta-effort'}"));
            h.call("updateComposer"); choose(h, "Plain");
            MainActivityGoalTest.ShadowClient.response = response(catalog("plain")); h.io.run();
            assertEquals("plain", config.choices().getString("model")); assertFalse(config.choices().has("reasoning_effort"));
            assertEquals(1, config.directory.getJSONArray("config_options").length());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call -> call.get(0).equals("GET")));
        }
    }

    @Test public void connectedModelSelectionStaysLocalAndUsesTargetReasoningUntilSend() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject directory = catalog("alpha").put("source", "confirmed");
            JSONArray options = directory.getJSONArray("config_options"), models = new JSONArray();
            for (int i = 0; i < 30; i++) models.put(new JSONObject().put("value", "model-" + i).put("name", "DSH model " + i));
            options.getJSONObject(0).put("options", models).put("current_value", "model-0");
            options.getJSONObject(1).put("current_value", "alpha-effort");
            JSONObject state = new JSONObject("{status:'ready',connected:true,capabilities:{config:true}}")
                    .put("config_options", NativeChatState.copy(directory).getJSONArray("config_options"));
            h.set("backend", "deepseek-harness"); h.set("permissionCatalog", null);
            h.set("agents", new JSONArray("[{backend:'deepseek-harness',version:'one',enabled:true,installed:true,capabilities:{config_catalog:true}}]"));
            h.<JSONObject>get("chat").put("backend", "deepseek-harness").put("agent_state", state);
            h.call("updateComposer"); MainActivityGoalTest.ShadowClient.response = response(directory); h.io.run(); h.call("showModelMenu");
            org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            NativeAgentConfigController config = h.get("agentConfig");
            NativeAgentModelMenu menu = h.get("modelMenu");
            View selected = menu.findViewWithTag("config:model:model-20"), baseline = menu.findViewWithTag("config:model:model-0");
            NativeReasoningSlider slider = (NativeReasoningSlider) views(menu).stream().filter(view -> view instanceof NativeReasoningSlider).findFirst().orElseThrow();
            int width = Math.round(320 * h.activity.getResources().getDisplayMetrics().density);
            menu.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
            menu.layout(0, 0, menu.getMeasuredWidth(), menu.getMeasuredHeight());
            View status = views(menu).stream().filter(view -> view.getAccessibilityLiveRegion() == View.ACCESSIBILITY_LIVE_REGION_POLITE).findFirst().orElseThrow();
            assertEquals(View.GONE, status.getVisibility()); assertFalse(views(menu.catalog).contains(status));
            android.graphics.Rect sliderBounds = new android.graphics.Rect();
            assertTrue(slider.getLocalVisibleRect(sliderBounds)); assertEquals(slider.getHeight(), sliderBounds.height());
            NativeUi.ChoiceButton summary = h.get("modelButton");
            assertEquals("DSH model 0 · alpha effort", summary.label.getText().toString());
            JSONObject commands = new JSONObject("{commands:[{name:'help'}]}"); h.set("permissionCatalog", commands);
            assertTrue(selected.requestFocus()); org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            menu.catalog.scrollTo(0, 500); int scroll = menu.catalog.getScrollY(), height = menu.getMeasuredHeight();
            android.view.ViewParent parent = selected.getParent(), sliderParent = slider.getParent();
            MainActivityGoalTest.ShadowClient.calls.clear();
            selected.performClick();
            assertFalse(config.saving()); assertTrue(config.pending()); assertTrue(selected.isSelected()); assertFalse(baseline.isSelected());
            assertEquals("model-20", summary.label.getText().toString());
            assertEquals(1f, selected.getAlpha(), 0f); assertEquals(1f, baseline.getAlpha(), 0f);
            assertEquals("model-20", config.choices().getString("model"));
            assertEquals("model-0", h.<JSONObject>get("chat").getJSONObject("agent_state").getJSONArray("config_options").getJSONObject(0).getString("current_value"));
            assertNull(config.trustedDirectory());
            h.send("Wait for target schema"); assertNull(h.get("pendingSend"));
            assertTrue(views(menu).stream().noneMatch(view -> view instanceof android.widget.TextView
                    && List.of("Saving…", "Applying settings…").contains(((android.widget.TextView) view).getText().toString())));
            assertFalse(views(menu.catalog).contains(slider));
            for (android.view.ViewParent ancestor = slider.getParent(); ancestor != menu; ancestor = ancestor.getParent())
                assertFalse(ancestor instanceof android.widget.ScrollView);
            android.view.accessibility.AccessibilityNodeInfo node = selected.createAccessibilityNodeInfo();
            try {
                assertTrue(node.isChecked()); assertFalse(node.isEnabled());
                assertFalse(node.getActionList().contains(android.view.accessibility.AccessibilityNodeInfo.AccessibilityAction.ACTION_CLICK));
            } finally { node.recycle(); }
            baseline.performClick(); selected.performAccessibilityAction(android.view.accessibility.AccessibilityNodeInfo.ACTION_CLICK, null);
            assertEquals(1, h.io.jobs.size());
            menu.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
            menu.layout(0, 0, menu.getMeasuredWidth(), menu.getMeasuredHeight());
            assertEquals(scroll, menu.catalog.getScrollY()); assertTrue(menu.getMeasuredHeight() >= height); assertTrue(selected.hasFocus());
            assertSame(parent, selected.getParent()); assertSame(sliderParent, slider.getParent());
            assertTrue(slider.getHeight() >= Math.round(26 * h.activity.getResources().getDisplayMetrics().density));
            JSONObject target = NativeChatState.copy(directory).put("source", "candidate");
            for (int i = 0; i < target.getJSONArray("config_options").length(); i++)
                target.getJSONArray("config_options").getJSONObject(i).put("current_value", JSONObject.NULL);
            target.getJSONArray("config_options").getJSONObject(1)
                    .put("options", new JSONArray("[{value:'',name:'Default'},{value:'beta-effort',name:'beta effort'}]"));
            MainActivityGoalTest.ShadowClient.response = response(target); h.io.run();
            assertFalse(config.pending()); assertFalse(config.saving()); assertTrue(selected.isSelected()); assertFalse(baseline.isSelected());
            assertEquals("DSH model 20", summary.label.getText().toString());
            assertSame(selected, menu.findViewWithTag("config:model:model-20"));
            assertSame(commands, h.get("permissionCatalog")); assertNotNull(h.get("agentConfigModelMenu"));
            assertSame(parent, selected.getParent()); assertTrue(selected.hasFocus()); assertEquals(scroll, menu.catalog.getScrollY());
            assertEquals(View.GONE, status.getVisibility());
            NativeReasoningSlider targetSlider = (NativeReasoningSlider) views(menu).stream().filter(view -> view instanceof NativeReasoningSlider).findFirst().orElseThrow();
            targetSlider.onKeyDown(android.view.KeyEvent.KEYCODE_DPAD_RIGHT, new android.view.KeyEvent(android.view.KeyEvent.ACTION_DOWN, android.view.KeyEvent.KEYCODE_DPAD_RIGHT));
            targetSlider.onKeyDown(android.view.KeyEvent.KEYCODE_DPAD_RIGHT, new android.view.KeyEvent(android.view.KeyEvent.ACTION_DOWN, android.view.KeyEvent.KEYCODE_DPAD_RIGHT));
            assertEquals("beta-effort", config.choices().getString("reasoning_effort"));
            assertEquals("DSH model 20 · beta effort", summary.label.getText().toString());
            assertEquals(state.toString(), h.<JSONObject>get("chat").getJSONObject("agent_state").toString());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call -> call.get(0).equals("GET")));
            List<String> read = MainActivityGoalTest.ShadowClient.calls.get(0);
            assertEquals("model-20", new JSONObject(Uri.parse(read.get(1)).getQueryParameter("config_options")).getString("model"));
            MainActivityGoalTest.ShadowClient.response = response(NativeChatState.copy(h.get("chat")));
            h.send("Apply chosen settings"); h.io.run();
            List<String> request = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/messages")).findFirst().orElseThrow();
            JSONObject sent = new JSONObject(request.get(2)).getJSONObject("config_options");
            assertEquals(2, sent.length()); assertEquals("model-20", sent.getString("model")); assertEquals("beta-effort", sent.getString("reasoning_effort"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/agent/config")));
        }
    }

    @Test public void connectedReasoningSelectionStaysLocalUntilExplicitPrepare() throws Exception {
        for (boolean succeeds : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject directory = catalog("alpha").put("source", "confirmed").put("history_config_options", historyOptions("retired"));
            directory.getJSONArray("config_options").getJSONObject(0).put("current_value", "alpha");
            directory.getJSONArray("config_options").getJSONObject(1).put("current_value", "alpha-effort");
            JSONObject state = new JSONObject("{status:'ready',connected:true,capabilities:{config:true}}")
                    .put("config_options", NativeChatState.copy(directory).getJSONArray("config_options"));
            h.set("backend", "deepseek-harness"); h.set("permissionCatalog", null);
            h.set("agents", new JSONArray("[{backend:'deepseek-harness',version:'one',enabled:true,installed:true,capabilities:{config_catalog:true}}]"));
            h.<JSONObject>get("chat").put("backend", "deepseek-harness").put("agent_state", state);
            h.call("updateComposer"); MainActivityGoalTest.ShadowClient.response = response(directory); h.io.run(); h.call("showModelMenu");
            NativeAgentConfigController config = h.get("agentConfig"); NativeUi.ChoiceButton summary = h.get("modelButton");
            assertEquals("Alpha · alpha effort", summary.label.getText().toString());
            NativeReasoningSlider slider = (NativeReasoningSlider) views(h.get("modelMenu")).stream()
                    .filter(view -> view instanceof NativeReasoningSlider).findFirst().orElseThrow();
            slider.onKeyDown(android.view.KeyEvent.KEYCODE_DPAD_LEFT,
                    new android.view.KeyEvent(android.view.KeyEvent.ACTION_DOWN, android.view.KeyEvent.KEYCODE_DPAD_LEFT));
            assertFalse(config.saving()); assertEquals("Alpha · Default", summary.label.getText().toString());
            assertEquals("", config.choices().getString("reasoning_effort"));
            assertTrue(h.io.jobs.isEmpty());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call -> call.get(0).equals("GET")));
            assertEquals("alpha-effort", h.<JSONObject>get("chat").getJSONObject("agent_state").getJSONArray("config_options").getJSONObject(1).getString("current_value"));
            h.<NativePopover>get("modelPopover").dismiss(); assertFalse(h.<NativePopover>get("modelPopover").isShowing());
            List<Exception> results = new ArrayList<>(); config.prepare(results::add);
            JSONObject accepted = NativeChatState.copy(state); accepted.getJSONArray("config_options").getJSONObject(1).put("current_value", "");
            MainActivityGoalTest.ShadowClient.response = succeeds ? response(accepted) : "{status:409,body:'{error:rejected}'}"; h.io.run();
            assertFalse(config.saving()); assertEquals("Alpha · Default", summary.label.getText().toString());
            assertEquals(succeeds ? 0 : 1, config.choices().length()); assertEquals(succeeds, results.get(0) == null);
            assertEquals(!succeeds, config.directory.has("history_config_options"));
            List<String> write = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(0).equals("POST")).findFirst().orElseThrow();
            assertEquals("/api/chats/chat-one/agent", write.get(1));
            assertEquals("", new JSONObject(write.get(2)).getJSONObject("config_options").getString("reasoning_effort"));
        }
    }

    @Test public void connectedTargetCatalogPrunesOldEffortAndPermissionSaveKeepsModelDraft() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject confirmed = catalog("alpha").put("source", "confirmed");
            confirmed.getJSONArray("config_options").getJSONObject(0).put("current_value", "alpha");
            confirmed.getJSONArray("config_options").getJSONObject(1).put("current_value", "alpha-effort");
            confirmed.getJSONArray("config_options").put(new JSONObject("{id:'permission',name:'Permissions',category:'permission',type:'select',current_value:'ask',options:[{value:'ask',name:'Ask'},{value:'allow',name:'Allow'}]}"));
            JSONObject state = new JSONObject("{status:'ready',connected:true,capabilities:{config:true}}")
                    .put("config_options", NativeChatState.copy(confirmed).getJSONArray("config_options"));
            h.set("backend", "deepseek-harness"); h.set("permissionCatalog", null);
            h.set("agents", new JSONArray("[{backend:'deepseek-harness',version:'one',enabled:true,installed:true,capabilities:{config_catalog:true}}]"));
            h.<JSONObject>get("chat").put("backend", "deepseek-harness").put("agent_state", state);
            h.call("updateComposer"); MainActivityGoalTest.ShadowClient.response = response(confirmed); h.io.run();
            NativeAgentConfigController config = h.get("agentConfig"); config.saveDraft(new JSONObject("{reasoning_effort:'alpha-effort'}"));
            h.call("showModelMenu"); choose(h, "Beta"); assertTrue(config.pending());
            assertEquals("alpha-effort", config.choices().getString("reasoning_effort"));
            List<Exception> prepare = new ArrayList<>(); config.prepare(prepare::add); assertNotNull(prepare.get(0));
            MainActivityGoalTest.ShadowClient.response = response(catalog("beta").put("config_options", catalog("beta").getJSONArray("config_options")
                    .put(new JSONObject("{id:'permission',name:'Permissions',category:'permission',type:'select',current_value:null,options:[{value:'ask',name:'Ask'},{value:'allow',name:'Allow'}]}")))); h.io.run();
            assertFalse(config.choices().has("reasoning_effort")); assertEquals("beta", config.choices().getString("model"));
            assertFalse(config.invalidDraft()); assertFalse(config.pending());
            h.<View>get("permissionButton").performClick();
            NativeAgentConfigMenu permissions = h.get("agentConfigPermissionMenu");
            views(permissions).stream().filter(view -> view.isFocusable() && "Allow".equals(String.valueOf(view.getContentDescription()))).findFirst().orElseThrow().performClick();
            JSONObject accepted = NativeChatState.copy(state); accepted.getJSONArray("config_options").getJSONObject(2).put("current_value", "allow");
            MainActivityGoalTest.ShadowClient.response = response(accepted); h.io.run();
            assertEquals("candidate", config.directory.getString("source")); assertEquals("beta", config.choices().getString("model"));
            assertFalse(config.choices().has("permission"));
            List<String> request = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(0).equals("POST")).findFirst().orElseThrow();
            assertEquals("/api/chats/chat-one/agent/config", request.get(1));
            JSONObject sent = new JSONObject(request.get(2)).getJSONObject("config_options"); assertEquals(1, sent.length()); assertEquals("allow", sent.getString("permission"));
        }
    }

    @Test public void historicalConfigShowsModelReasoningAndPermissionWithoutConnecting() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject historical = catalog("beta").put("source", "confirmed");
            historical.getJSONArray("config_options").getJSONObject(0).put("current_value", "beta");
            historical.getJSONArray("config_options").getJSONObject(1).put("current_value", "beta-effort");
            historical.getJSONArray("config_options").put(new JSONObject("{id:'permission',name:'Permissions',category:'permission',type:'select',current_value:'allow',options:[{value:'ask',name:'Ask'},{value:'allow',name:'Allow'}]}"));
            JSONObject state = new JSONObject("{status:'disconnected',connected:false,capabilities:{config:true}}")
                    .put("config_options", NativeChatState.copy(historical).getJSONArray("config_options"));
            h.set("backend", "deepseek-harness"); h.set("permissionCatalog", null);
            h.set("agents", new JSONArray("[{backend:'deepseek-harness',version:'one',enabled:true,installed:true,capabilities:{config_catalog:true}}]"));
            h.<JSONObject>get("chat").put("backend", "deepseek-harness").put("agent_state", state);
            h.call("updateComposer");
            NativeUi.ChoiceButton model = h.get("modelButton"), permission = h.get("permissionButton");
            assertEquals("Beta · beta effort", model.label.getText().toString());
            assertEquals("Allow", permission.label.getText().toString());
            MainActivityGoalTest.ShadowClient.response = response(historical); h.io.run();
            assertEquals("Beta · beta effort", model.label.getText().toString());
            assertEquals("Allow", permission.label.getText().toString());
            assertFalse(h.<JSONObject>get("chat").getJSONObject("agent_state").getBoolean("connected"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(0).equals("POST")));
            assertEquals(0, h.<NativeAgentConfigController>get("agentConfig").choices().length());
        }
    }

    @Test public void candidateCatalogShowsIndependentHistoryAndLegacyOfflineBaselineWithoutSubmittingIt() throws Exception {
        for (boolean explicitHistory : new boolean[] {true, false}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            useDSH(h);
            JSONArray retained = historyOptions(explicitHistory ? "alpha" : "beta");
            JSONObject state = new JSONObject("{status:'disconnected',connected:false,capabilities:{config:true}}")
                    .put("config_options", retained);
            h.<JSONObject>get("chat").put("agent_state", state);
            JSONObject directory = catalog("beta");
            if (explicitHistory) directory.put("history_config_options", historyOptions("beta"));
            String original = directory.toString();
            h.call("updateComposer"); MainActivityGoalTest.ShadowClient.response = response(directory); h.io.run(); h.call("showModelMenu");
            NativeAgentConfigController config = h.get("agentConfig"); NativeUi.ChoiceButton summary = h.get("modelButton");
            NativeAgentModelMenu menu = h.get("modelMenu");
            assertEquals("candidate", config.directory.getString("source"));
            assertEquals("Beta · beta effort", summary.label.getText().toString());
            assertTrue(menu.findViewWithTag("config:model:beta").isSelected());
            assertFalse(menu.findViewWithTag("config:model:default").isSelected());
            assertNotNull(menu.findViewWithTag("config:model:alpha"));
            assertEquals(original, directory.toString());
            for (int i = 0; i < NativeAgentConfig.schemaOptions(state, config.directory).length(); i++)
                assertTrue(NativeAgentConfig.schemaOptions(state, config.directory).getJSONObject(i).isNull("current_value"));
            assertEquals(0, config.choices().length());
            if (explicitHistory) {
                JSONObject emptyHistory = NativeChatState.copy(directory).put("history_config_options", new JSONArray());
                assertEquals("Default", NativeAgentConfig.modelSummary(new NativeUi(h.activity, false, "en"), "deepseek-harness", state, emptyHistory, new JSONObject()));
            }
            assertEquals("alpha", NativeAgentConfig.modelSummary(new NativeUi(h.activity, false, "en"), "deepseek-harness", state, null, new JSONObject("{model:'alpha'}")));
            choose(h, "Alpha"); assertTrue(config.pending());
            JSONObject target = catalog("alpha");
            if (explicitHistory) target.put("history_config_options", historyOptions("beta"));
            MainActivityGoalTest.ShadowClient.response = response(target); h.io.run();
            assertEquals("Alpha", summary.label.getText().toString());
            assertFalse(config.choices().has("reasoning_effort"));
            assertTrue(menu.findViewWithTag("config:model:alpha").isSelected());
            assertFalse(menu.findViewWithTag("config:model:beta").isSelected());
            assertTrue(views(menu).stream().filter(view -> view instanceof android.widget.TextView)
                    .noneMatch(view -> ((android.widget.TextView) view).getText().toString().contains("beta effort")));
            assertFalse(h.<JSONObject>get("chat").getJSONObject("agent_state").getBoolean("connected"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call -> call.get(0).equals("GET")));
        }
    }

    @Test public void permissionOnlyHistoryKeepsCompleteCandidateModelMenu() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            useDSH(h);
            JSONObject permission = new JSONObject("{id:'permission',name:'Permissions',category:'permission',type:'select',current_value:'allow',options:[{value:'ask',name:'Ask'},{value:'allow',name:'Allow'}]}");
            JSONObject directory = catalog("alpha").put("history_config_options", new JSONArray().put(permission));
            directory.getJSONArray("config_options").put(NativeChatState.copy(permission).put("current_value", JSONObject.NULL));
            h.call("updateComposer"); MainActivityGoalTest.ShadowClient.response = response(directory); h.io.run(); h.call("showModelMenu");
            NativeAgentConfigController config = h.get("agentConfig"); NativeAgentModelMenu menu = h.get("modelMenu");
            assertTrue(h.<NativeAgentConfigMenu>get("agentConfigModelMenu").hasModelChoices());
            assertNotNull(menu.findViewWithTag("config:model:alpha")); assertNotNull(menu.findViewWithTag("config:model:beta"));
            assertEquals("Default", h.<NativeUi.ChoiceButton>get("modelButton").label.getText().toString());
            assertEquals("Allow", h.<NativeUi.ChoiceButton>get("permissionButton").label.getText().toString());
            h.<View>get("permissionButton").performClick();
            View allowed = h.<NativeAgentConfigMenu>get("agentConfigPermissionMenu").findViewWithTag("config:permission:allow");
            assertNotNull(allowed); assertTrue(allowed.isSelected());
            allowed.performClick(); assertEquals(0, config.choices().length());
            choose(h, "Beta"); MainActivityGoalTest.ShadowClient.response = response(catalog("beta")); h.io.run();
            assertEquals("beta", config.choices().getString("model")); assertFalse(config.choices().has("permission"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call -> call.get(0).equals("GET")));
        }
    }

    @Test public void retiredHistoryRemainsVisibleButCannotAuthorizeModelOrEffortSubmission() throws Exception {
        for (String candidateModel : new String[] {"alpha", "plain"}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            useDSH(h);
            JSONObject directory = catalog(candidateModel).put("history_config_options", historyOptions("retired"));
            h.call("updateComposer"); MainActivityGoalTest.ShadowClient.response = response(directory); h.io.run(); h.call("showModelMenu");
            NativeAgentConfigController config = h.get("agentConfig"); NativeAgentModelMenu menu = h.get("modelMenu");
            String summary = h.<NativeUi.ChoiceButton>get("modelButton").label.getText().toString();
            assertTrue(summary, summary.contains("retired")); assertTrue(summary, summary.contains("retired effort"));
            View oldModel = menu.findViewWithTag("config:model:retired"), oldEffort = menu.findViewWithTag("config:reasoning_effort:retired-effort");
            assertNotNull(oldModel); assertTrue(oldModel.isSelected()); assertNotNull(oldEffort); assertTrue(oldEffort.isSelected());
            assertFalse(menu.findViewWithTag("config:model:default").isSelected());
            assertTrue(views(menu).stream().noneMatch(view -> view instanceof NativeReasoningSlider));
            JSONObject invalid = new JSONObject("{model:'retired',reasoning_effort:'retired-effort'}");
            assertEquals(java.util.Set.of("model", "reasoning_effort"), NativeAgentConfig.invalidChoices(null, config.directory, invalid));
            assertEquals(0, NativeAgentConfig.normalizedChoices(null, config.directory, invalid).length());
            List<Exception> rejected = new ArrayList<>();
            config.configure(invalid, NativeAgentConfig.Partition.MODEL, rejected::add);
            config.prepare(invalid, rejected::add);
            assertEquals(2, rejected.size()); assertTrue(rejected.stream().allMatch(error -> error != null));
            oldModel.performClick(); oldEffort.performClick();
            assertEquals(0, config.choices().length()); assertTrue(h.io.jobs.isEmpty());
            choose(h, "Beta");
            MainActivityGoalTest.ShadowClient.response = response(catalog("beta").put("history_config_options", historyOptions("retired"))); h.io.run();
            assertEquals("Beta", h.<NativeUi.ChoiceButton>get("modelButton").label.getText().toString());
            assertNull(menu.findViewWithTag("config:model:retired")); assertNull(menu.findViewWithTag("config:reasoning_effort:retired-effort"));
            MainActivityGoalTest.ShadowClient.response = response(NativeChatState.copy(h.get("chat")));
            h.send("Use only the valid model"); h.io.run();
            List<String> write = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/messages")).findFirst().orElseThrow();
            JSONObject submitted = new JSONObject(write.get(2)).getJSONObject("config_options");
            assertEquals(1, submitted.length()); assertEquals("beta", submitted.getString("model"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/agent/config")));
        }
    }

    @Test public void retiredNativeModelKeepsRecordedNamesWithoutExpandingSubmissionSchema() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            useDSH(h);
            String nativeModel = new JSONArray().put("old-provider").put("old-model").toString();
            JSONArray history = historyOptions("retired");
            history.getJSONObject(0).put("current_value", nativeModel).getJSONArray("options")
                    .put(new JSONObject().put("value", nativeModel).put("name", "Recorded model"));
            history.getJSONObject(1).put("current_value", "ultra").getJSONArray("options")
                    .put(new JSONObject().put("value", "ultra").put("name", "Recorded reasoning"));
            JSONObject directory = catalog("alpha").put("history_config_options", history);
            h.call("updateComposer"); MainActivityGoalTest.ShadowClient.response = response(directory); h.io.run();
            assertEquals("Recorded model · Recorded reasoning", h.<NativeUi.ChoiceButton>get("modelButton").label.getText().toString());
            JSONObject draft = new JSONObject().put("model", nativeModel).put("reasoning_effort", "ultra");
            assertEquals(java.util.Set.of("model", "reasoning_effort"), NativeAgentConfig.invalidChoices(null, directory, draft));
            assertEquals(0, NativeAgentConfig.normalizedChoices(null, directory, draft).length());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call -> call.get(0).equals("GET")));
        }
    }

    @Test public void optionalHistoryMetadataIsValidatedSeparatelyFromExecutableCandidates() throws Exception {
        JSONObject legacy = catalog("alpha"); assertSame(legacy, NativeAgentConfig.validateDirectoryResponse(legacy));
        JSONObject confirmed = catalog("beta").put("source", "confirmed").put("config_options", historyOptions("beta"));
        assertSame(confirmed, NativeAgentConfig.validateDirectoryResponse(confirmed));
        for (JSONArray history : new JSONArray[] {new JSONArray(), historyOptions("retired"),
                new JSONArray("[{id:'permission',name:'Permissions',type:'select',current_value:'',options:[]},{id:'enabled',name:'Enabled',type:'boolean',current_value:false}]")}) {
            JSONObject value = NativeChatState.copy(legacy).put("history_config_options", history);
            assertSame(value, NativeAgentConfig.validateDirectoryResponse(value));
        }
        for (Object history : new Object[] {JSONObject.NULL, new JSONObject(), "not an array", new JSONArray("[null]"),
                new JSONArray("[{id:'model',name:'Model',type:'select',current_value:null,options:[]}]"),
                new JSONArray("[{id:'model',name:'Model',type:'select',current_value:1,options:[]}]"),
                new JSONArray("[{id:'flag',name:'Flag',type:'boolean',current_value:'true'}]"),
                new JSONArray("[{id:'model',name:'Model',type:'select',current_value:'retired',options:[{value:1}]}]"),
                new JSONArray("[{id:'model',name:'Model',type:'select',current_value:'retired'}]"),
                new JSONArray("[{id:'flag',name:'Flag',type:'boolean',current_value:true},{id:'flag',name:'Flag',type:'boolean',current_value:false}]")}) {
            try { NativeAgentConfig.validateDirectoryResponse(NativeChatState.copy(legacy).put("history_config_options", history)); fail("Invalid history accepted: " + history); }
            catch (java.io.IOException expected) {}
        }
        JSONObject invalidCandidate = NativeChatState.copy(legacy).put("history_config_options", historyOptions("beta"));
        invalidCandidate.getJSONArray("config_options").getJSONObject(0).put("current_value", "alpha");
        try { NativeAgentConfig.validateDirectoryResponse(invalidCandidate); fail("History cannot relax candidate validation"); }
        catch (java.io.IOException expected) {}
    }

    @Test public void modelSummaryUsesSelectedReasoningAndNaturalComposerWidth() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            h.set("backend", "deepseek-harness"); h.set("permissionCatalog", null);
            h.set("agents", new JSONArray("[{backend:'deepseek-harness',version:'one',enabled:true,installed:true,capabilities:{config_catalog:true}}]"));
            h.call("updateComposer"); MainActivityGoalTest.ShadowClient.response = response(catalog("alpha")); h.io.run();
            NativeAgentConfigController config = h.get("agentConfig"); NativeUi.ChoiceButton summary = h.get("modelButton");
            assertEquals("Default", summary.label.getText().toString());
            config.saveDraft(new JSONObject("{model:'alpha',reasoning_effort:'alpha-effort'}")); h.call("updateComposer");
            MainActivityGoalTest.ShadowClient.response = response(catalog("alpha")); h.io.run();
            assertEquals("Alpha · alpha effort", summary.label.getText().toString());
            NativeUi ui = new NativeUi(h.activity, false, "en");
            h.composer().bottom.setViewportWidth(ui.dp(800));
            int widthSpec = View.MeasureSpec.makeMeasureSpec(ui.dp(700), View.MeasureSpec.EXACTLY);
            h.composer().bottom.measure(widthSpec, View.MeasureSpec.makeMeasureSpec(ui.dp(49), View.MeasureSpec.EXACTLY));
            int selectedWidth = summary.getMeasuredWidth();
            config.saveDraft(new JSONObject("{model:'alpha'}")); h.call("updateComposer");
            assertEquals("Alpha", summary.label.getText().toString());
            h.composer().bottom.measure(widthSpec, View.MeasureSpec.makeMeasureSpec(ui.dp(49), View.MeasureSpec.EXACTLY));
            assertTrue("Short summaries should shrink naturally", summary.getMeasuredWidth() < selectedWidth);
            config.saveDraft(new JSONObject("{model:'alpha',reasoning_effort:''}")); h.call("updateComposer");
            assertEquals("Alpha · Default", summary.label.getText().toString());
        }
    }

    @Test public void directoryQueryOmitsDefaultDraftAndIgnoresUnrelatedBackends() throws Exception {
        assertEquals("", NativeAgentConfigController.catalogDraftQuery("deepseek-harness", new JSONObject()));
        assertEquals("", NativeAgentConfigController.catalogDraftQuery("deepseek-harness", new JSONObject("{model:''}")));
        assertEquals("", NativeAgentConfigController.catalogDraftQuery("acp:antigravity", new JSONObject("{model:'beta'}")));
        String query = NativeAgentConfigController.catalogDraftQuery("deepseek-harness", new JSONObject("{model:'beta',reasoning_effort:'old'}"));
        JSONObject selected = new JSONObject(Uri.parse("/api/agents/config?project_id=project" + query).getQueryParameter("config_options"));
        assertEquals("beta", selected.getString("model")); assertEquals(1, selected.length());
    }

    @Test public void previewImportAfterSwitchingBackReloadsModelReasoningCatalog() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            h.set("backend", "deepseek-harness");
            h.set("agents", new JSONArray("[{backend:'deepseek-harness',version:'one',enabled:true,installed:true,catalog:{models:[]},capabilities:{config_catalog:true}},{backend:'codex',version:'one',enabled:true,installed:true,catalog:{models:[{id:'gpt-5',name:'GPT-5',efforts:[]}]}}]"));
            h.set("permissionCatalog", null);
            h.call("updateComposer");
            MainActivityGoalTest.ShadowClient.response = response(catalog("alpha")); h.io.run();
            NativeAgentConfigController config = h.get("agentConfig");
            config.saveDraft(new JSONObject("{model:'beta'}"));
            h.call("updateComposer");
            MainActivityGoalTest.ShadowClient.response = response(catalog("beta")); h.io.run();
            assertEquals("beta", config.directoryModel());

            // Switch away to another backend: directoryModel must reset rather than staying "beta".
            h.set("backend", "codex");
            h.call("updateComposer");
            assertEquals("", config.directoryModel());

            // Import a preview catalog fetched for the default model while selecting model "beta".
            MainActivityGoalTest.ShadowClient.calls.clear();
            boolean applied = org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "applyModelSelection",
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(NativeModelSelection.class, new NativeModelSelection("deepseek-harness", "", "")),
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(JSONObject.class, catalog("alpha")),
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(JSONObject.class, new JSONObject("{model:'beta'}")));
            assertTrue(applied);
            MainActivityGoalTest.ShadowClient.response = response(catalog("beta")); h.io.run();
            List<String> read = MainActivityGoalTest.ShadowClient.calls.stream()
                    .filter(call -> call.get(1).startsWith("/api/agents/config?")).reduce((a, b) -> b).orElseThrow();
            JSONObject query = new JSONObject(Uri.parse(read.get(1)).getQueryParameter("config_options"));
            assertEquals("beta", query.getString("model"));
            assertEquals("beta-effort", config.directory.getJSONArray("config_options").getJSONObject(1).getJSONArray("options").getJSONObject(1).getString("value"));
        }
    }

    @Test public void voiceRetryQueriesCatalogForEditedDSHModel() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.set("backend", "deepseek-harness");
            h.set("asrReady", true);
            h.set("agents", new JSONArray("[{backend:'deepseek-harness',version:'one',enabled:true,installed:true,catalog:{models:[]},capabilities:{config_catalog:true}}]"));
            h.<JSONObject>get("chat").put("backend", "deepseek-harness");
            h.set("permissionCatalog", null);
            h.call("updateComposer");
            MainActivityGoalTest.ShadowClient.response = response(catalog("alpha")); h.io.run();
            NativeAgentConfigController config = h.get("agentConfig");
            config.saveDraft(new JSONObject("{model:'alpha',reasoning_effort:'alpha-effort'}"));
            h.call("updateComposer");
            MainActivityGoalTest.ShadowClient.response = response(catalog("alpha")); h.io.run();

            Object draft = org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "draft");
            Class<?> voiceDraftClass = Class.forName("com.cloudgeek.spool.android.MainActivity$VoiceDraft");
            Class<?> voiceOptionsClass = Class.forName("com.cloudgeek.spool.android.MainActivity$VoiceOptions");
            NativeVoiceRecorder.RecordedVoice recorded = new NativeVoiceRecorder.RecordedVoice(new byte[] {1, 2, 3, 4}, 1000, new int[] {10}, null);
            Object voice = org.robolectric.util.ReflectionHelpers.callConstructor(voiceDraftClass,
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(String.class, "voice retry"),
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(List.class, List.of()),
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(NativeVoiceRecorder.RecordedVoice.class, recorded));
            Object options = org.robolectric.util.ReflectionHelpers.callConstructor(voiceOptionsClass,
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(String.class, "deepseek-harness"),
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(String.class, ""),
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(String.class, ""),
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(String.class, ""),
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(JSONObject.class, new JSONObject("{model:'alpha',reasoning_effort:'alpha-effort'}")));
            org.robolectric.util.ReflectionHelpers.setField(voice, "options", options);
            org.robolectric.util.ReflectionHelpers.setField(voice, "configScope", config.draftScope());
            org.robolectric.util.ReflectionHelpers.setField(voice, "configEdits", 0L);
            org.robolectric.util.ReflectionHelpers.setField(voice, "targetChatID", h.<String>get("chatID"));
            @SuppressWarnings("unchecked")
            List<Object> failedVoices = org.robolectric.util.ReflectionHelpers.getField(draft, "failedVoices");
            failedVoices.add(voice);

            // Edit composer config to model beta + beta-effort before retrying the failed voice draft.
            config.saveDraft(new JSONObject("{model:'beta',reasoning_effort:'beta-effort'}"));
            h.call("updateComposer");
            MainActivityGoalTest.ShadowClient.response = response(catalog("beta")); h.io.run();
            MainActivityGoalTest.ShadowClient.calls.clear();
            boolean started = org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "submitVoice",
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(draft.getClass(), draft),
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(voiceDraftClass, voice));
            assertTrue(started);
            MainActivityGoalTest.ShadowClient.response = response(catalog("beta")); h.io.run();
            List<String> read = MainActivityGoalTest.ShadowClient.calls.stream()
                    .filter(call -> call.get(1).startsWith("/api/agents/config?")).findFirst().orElseThrow();
            JSONObject query = new JSONObject(Uri.parse(read.get(1)).getQueryParameter("config_options"));
            assertEquals("beta", query.getString("model"));
            Object voiceSend = h.get("voiceSend");
            assertNotNull(voiceSend);
            JSONObject submitted = org.robolectric.util.ReflectionHelpers.getField(voiceSend, "configChoices");
            assertEquals("beta", submitted.getString("model"));
            assertEquals("beta-effort", submitted.getString("reasoning_effort"));
        }
    }
}
