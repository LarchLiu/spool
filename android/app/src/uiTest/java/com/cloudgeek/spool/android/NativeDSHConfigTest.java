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
            NativeAcpConfigController config = h.get("acpConfig");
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
        assertEquals("", NativeAcpConfigController.catalogDraftQuery("deepseek-harness", new JSONObject()));
        assertEquals("", NativeAcpConfigController.catalogDraftQuery("deepseek-harness", new JSONObject("{model:''}")));
        assertEquals("", NativeAcpConfigController.catalogDraftQuery("acp:antigravity", new JSONObject("{model:'beta'}")));
        String query = NativeAcpConfigController.catalogDraftQuery("deepseek-harness", new JSONObject("{model:'beta',reasoning_effort:'old'}"));
        JSONObject selected = new JSONObject(Uri.parse("/api/agents/config?project_id=project" + query).getQueryParameter("config_options"));
        assertEquals("beta", selected.getString("model")); assertEquals(1, selected.length());
    }
}
