package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.view.View;
import android.view.ViewGroup;
import android.widget.Button;
import android.widget.CheckBox;
import java.util.ArrayList;
import java.util.List;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONObject;
import org.robolectric.Shadows;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.annotation.Config;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
public class NativeAgentConfigTest {
    private <T> List<T> views(View view, Class<T> type) {
        List<T> result = new ArrayList<>();
        if (type.isInstance(view)) result.add(type.cast(view));
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) result.addAll(views(((ViewGroup) view).getChildAt(i), type));
        return result;
    }
    @Test public void identityAndCapabilitiesDoNotFallBackToNativeAgents() throws Exception {
        assertEquals("Antigravity", NativeAgentPresentation.name("acp:antigravity"));
        assertEquals("acp:other", NativeAgentPresentation.name("acp:other"));
        assertEquals("bot", NativeAgentPresentation.icon("acp:other"));
        assertFalse(NativeAgentPresentation.control("acp:antigravity", null, "media"));
        assertTrue(NativeAgentPresentation.control("claude", null, "media"));
        assertFalse(NativeAgentPresentation.available(new JSONObject("{backend:'unknown',enabled:true,installed:true}")));
        JSONObject chat = new JSONObject("{backend:'acp:antigravity',can_edit:true,agent_state:{capabilities:{delete:false}}}");
        assertFalse(NativeChatState.canDelete(chat));
        chat.put("can_delete", true); assertTrue(NativeChatState.canDelete(chat));
        chat.put("can_delete", false); assertFalse(NativeChatState.canDelete(chat));
        chat.put("can_control", true).put("can_edit", false); assertFalse(NativeChatState.canEdit(chat));
        chat.put("can_control", false).put("can_edit", true); assertTrue(NativeChatState.canEdit(chat));
    }
    @Test public void dynamicBooleanFalseAndSelectUseAgentValuesAndExplicitActions() throws Exception {
        NativeUi ui = new NativeUi(RuntimeEnvironment.getApplication(), false);
        JSONObject state = new JSONObject("{status:'ready',capabilities:{config:true},config_options:[{id:'thinking',name:'Thinking',type:'boolean',current_value:true},{id:'model',name:'Agent model',type:'select',current_value:'one',options:[{value:'one',name:'One'},{value:'two',name:'Two'}]}]}");
        List<JSONObject> writes = new ArrayList<>(); int[] prepares = {0};
        NativeAgentConfigMenu menu = new NativeAgentConfigMenu(ui, state, true, new NativeAgentConfigMenu.Actions() {
            public void prepare(Consumer<Exception> done) { prepares[0]++; done.accept(null); }
            public void change(JSONObject settings, Consumer<Exception> done) { writes.add(settings); done.accept(null); }
        }, error -> { throw new AssertionError(error); });
        assertEquals(0, prepares[0]); assertTrue(writes.isEmpty());
        views(menu, CheckBox.class).get(0).performClick();
        assertEquals(false, writes.get(0).getBoolean("thinking"));
        for (Button button : views(menu, Button.class)) if (button.getText().toString().equals("Two")) button.performClick();
        assertEquals("two", writes.get(1).getString("model"));
        views(menu, Button.class).get(0).performClick(); assertEquals(1, prepares[0]);
        menu.bind(new JSONObject("{capabilities:{config:false},config_options:[]}"), false);
        assertTrue(views(menu, CheckBox.class).isEmpty());
        assertFalse(views(menu, Button.class).get(0).isEnabled());
    }
    private Button clearButton(NativeAgentConfigMenu menu) {
        NativeUi ui = new NativeUi(RuntimeEnvironment.getApplication(), false);
        return views(menu, Button.class).stream().filter(button -> button.getText().toString().equals(ui.t("Clear saved agent settings"))).findFirst().orElseThrow();
    }

    @Test public void savedSettingsCanBeClearedWhenConfigSupportOrSavedIDsDisappear() throws Exception {
        NativeUi ui = new NativeUi(RuntimeEnvironment.getApplication(), false);
        List<JSONObject> writes = new ArrayList<>();
        NativeAgentConfigMenu.Actions actions = new NativeAgentConfigMenu.Actions() {
            public void prepare(Consumer<Exception> done) { throw new AssertionError("No implicit prepare"); }
            public void change(JSONObject settings, Consumer<Exception> done) { writes.add(settings); done.accept(null); }
        };
        for (JSONObject state : new JSONObject[] {new JSONObject("{status:'unavailable',error:'Unknown saved config ID'}"), new JSONObject("{status:'ready',capabilities:{config:false},config_options:[]}")}) {
            NativeAgentConfigMenu menu = new NativeAgentConfigMenu(ui, state, true, actions, error -> { throw new AssertionError(error); });
            assertTrue(clearButton(menu).isEnabled()); clearButton(menu).performClick();
            assertEquals(0, writes.get(writes.size() - 1).length());
            menu.bind(state, false); assertFalse(clearButton(menu).isEnabled());
        }
        NativeAgentConfigMenu draft = new NativeAgentConfigMenu(ui, null, true, actions, error -> { throw new AssertionError(error); });
        assertFalse(clearButton(draft).isEnabled()); assertEquals(2, writes.size());
    }

    @Test public void acpSelectionIgnoresLegacyCompatibilityFieldsAndCatalogDefaults() throws Exception {
        JSONObject agent = new JSONObject("{backend:'acp:test',catalog:{defaultModel:'catalog-model',defaultEffort:'high',models:[{model:'catalog-model',defaultReasoningEffort:'high'}]}}");
        JSONObject chat = new JSONObject("{backend:'acp:test',model:'stale-model',reasoning_effort:'low',agent_state:{config_options:[{id:'model-id',current_value:'saved-model'}]}}");
        NativeModelSelection selected = NativeModelSelection.chat(new JSONArray().put(agent), chat);
        assertEquals("", selected.model); assertEquals("", selected.effort);
        assertEquals("", NativeModelSelection.chat(new JSONArray(), chat).model);
        assertEquals("", NativeModelSelection.choose(agent, "catalog-model").model);
        NativeAgentModelMenu menu = new NativeAgentModelMenu(new NativeUi(RuntimeEnvironment.getApplication(), false), new JSONArray().put(agent), selected, "acp:test", value -> {});
        for (android.widget.TextView view : views(menu, android.widget.TextView.class)) assertNotEquals("catalog-model", view.getText().toString());
        assertEquals("stale-model", chat.getString("model"));
    }

    private void acp(MainActivityGoalTest.Harness h) throws Exception {
        h.set("backend", "acp:test");
        h.set("agents", new JSONArray("[{backend:'acp:test',enabled:true,installed:true,capabilities:{library_mcp:true}}]"));
        JSONObject chat = h.get("chat");
        if (chat != null) chat.put("backend", "acp:test").put("model", "stale-model").put("reasoning_effort", "low")
                .put("agent_state", new JSONObject("{status:'unavailable',error:'Unknown saved config ID',capabilities:{config:false},config_options:[]}"));
        h.set("model", "stale-model"); h.set("effort", "low");
        h.call("updateComposer");
    }

    private String response(JSONObject body) throws Exception { return new JSONObject().put("status", 200).put("body", body.toString()).toString(); }

    private void complete(MainActivityGoalTest.Harness h) {
        while (!h.io.jobs.isEmpty()) { h.io.jobs.remove(0).run(); Shadows.shadowOf(android.os.Looper.getMainLooper()).idle(); }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void composerOmitsLegacyFieldsAndExplicitClearUsesAnEmptyConfigObject() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            acp(h);
            assertEquals("", h.<String>get("model")); assertEquals("", h.<String>get("effort"));
            h.call("showACPSettings");
            NativeAgentConfigMenu menu = h.get("acpConfigMenu");
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            clearButton(menu).performClick();
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            JSONObject state = new JSONObject("{status:'ready',capabilities:{config:false},config_options:[]}");
            MainActivityGoalTest.ShadowClient.response = response(state); h.io.run();
            List<String> clear = MainActivityGoalTest.ShadowClient.calls.get(0);
            assertEquals("/api/chats/chat-one/agent/config", clear.get(1));
            JSONObject payload = new JSONObject(clear.get(2)); assertEquals(1, payload.length());
            assertEquals(0, payload.getJSONObject("config_options").length());
            assertEquals("ready", h.<JSONObject>get("chat").getJSONObject("agent_state").getString("status"));
            assertEquals("stale-model", h.<JSONObject>get("chat").getString("model"));
            MainActivityGoalTest.ShadowClient.calls.clear();
            MainActivityGoalTest.ShadowClient.response = response(NativeChatState.copy(h.get("chat")).put("updated_at", 1));
            h.send("Hello from ACP"); complete(h);
            JSONObject message = new JSONObject(MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/messages")).findFirst().orElseThrow().get(2));
            assertEquals("Hello from ACP", message.getString("message"));
            for (String field : new String[] {"model", "reasoning_effort", "permission_mode", "config_options"}) assertFalse(field, message.has(field));
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void preparePreservesExplicitEmptyAndNonemptyMcpSelectionsWithoutSendingDefaultFields() throws Exception {
        for (JSONArray ids : new JSONArray[] {null, new JSONArray(), new JSONArray("['http-tools']")}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            acp(h);
            h.<JSONObject>get("permissionCatalog").put("library", new JSONObject("{version:1,mcps:[{id:'http-tools',enabled:true,transport:'http'}],default_mcp_ids:['http-tools'],selected_mcp_ids:['http-tools']}"));
            Object draft = org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "draft");
            if (ids != null) org.robolectric.util.ReflectionHelpers.setField(draft, "libraryMcpSelection", NativeLibraryMcps.selection(ids));
            h.composer().input.setText("Keep the prepared draft");
            h.call("showACPSettings"); views(h.<NativeAgentConfigMenu>get("acpConfigMenu"), Button.class).get(0).performClick();
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return response(call.get(1).equals("/api/chats") ? h.chat("prepared").put("backend", "acp:test") : new JSONObject("{status:'ready',capabilities:{config:true},config_options:[]}")); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            complete(h);
            List<String> create = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).equals("/api/chats")).findFirst().orElseThrow();
            JSONObject creation = new JSONObject(create.get(2));
            if (ids == null) assertFalse(creation.has("library_mcp_ids"));
            else assertEquals(ids.toString(), creation.getJSONArray("library_mcp_ids").toString());
            JSONObject prepare = new JSONObject(MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).equals("/api/chats/prepared/agent")).findFirst().orElseThrow().get(2));
            assertEquals(0, prepare.length());
            assertFalse(creation.has("config_options"));
            assertEquals("prepared", h.<String>get("chatID"));
            assertEquals("Keep the prepared draft", h.composer().input.getText().toString());
        }
    }

    @Test public void metadataRetainsLegacyAgentStateAndReplacesExplicitApproval() throws Exception {
        JSONObject chat = new JSONObject("{id:'chat',updated_at:1,turns:[],agent_state:{pending_approval:{id:'approval'}}}");
        JSONObject legacy = NativeChatState.metadata(chat, new JSONObject("{id:'chat',updated_at:2}"));
        assertEquals("approval", legacy.getJSONObject("agent_state").getJSONObject("pending_approval").getString("id"));
        JSONObject updated = NativeChatState.metadata(legacy, new JSONObject("{id:'chat',updated_at:3,agent_state:{status:'ready'}}"));
        assertFalse(updated.getJSONObject("agent_state").has("pending_approval"));
    }
}
