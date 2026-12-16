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
