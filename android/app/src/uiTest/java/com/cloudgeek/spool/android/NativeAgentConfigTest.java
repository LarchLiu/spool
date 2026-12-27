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
    private List<View> rows(View root) {
        List<View> result = views(root, View.class);
        if (root instanceof NativeAgentConfigMenu && ((NativeAgentConfigMenu) root).modelChoicesHost != null)
            result.addAll(views(((NativeAgentConfigMenu) root).modelChoicesHost, View.class));
        return result;
    }
    private NativeAgentConfigController agentConfig(MainActivityGoalTest.Harness h) { return h.get("agentConfig"); }
    private boolean named(View view, String label) {
        String name = String.valueOf(view.getContentDescription());
        return view.isFocusable() && (label.equals(name) || name.startsWith(label + ", "));
    }
    private View row(View root, String label) { return rows(root).stream().filter(view -> named(view, label)).findFirst().orElseThrow(); }
    private boolean accessibilityEnabled(View view) {
        android.view.accessibility.AccessibilityNodeInfo node = view.createAccessibilityNodeInfo();
        try { return node.isEnabled(); } finally { node.recycle(); }
    }
    private boolean hasRow(View root, String label) { return rows(root).stream().anyMatch(view -> named(view, label)); }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void automaticRecoveryPrunesOnlyInvalidIDsAndReclassifiesFalseAndPrototypeNames() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            JSONObject directory = mixedCandidate().put("scope", "stable");
            directory.getJSONArray("config_options").put(new JSONObject("{id:'__proto__',name:'Flag',category:'other',type:'boolean',current_value:null}"))
                    .put(new JSONObject("{id:'constructor',name:'Constructor',category:'other',type:'boolean',current_value:null}"));
            catalogAgent(h, true); MainActivityGoalTest.ShadowClient.response = response(directory); h.io.run();
            agentConfig(h).saveDraft(new JSONObject("{'actual/model':'removed','actual/thought':false,'actual/permission':false,missing:'gone',__proto__:false,constructor:false}"));
            directory.getJSONArray("config_options").getJSONObject(1).put("category", "permission");
            agentConfig(h).loadDirectory(); MainActivityGoalTest.ShadowClient.response = response(directory); h.io.run();
            JSONObject repaired = choices(h);
            assertEquals(4, repaired.length()); assertFalse(repaired.has("actual/model")); assertFalse(repaired.has("missing"));
            for (String id : List.of("actual/thought", "actual/permission", "__proto__", "constructor")) assertFalse(repaired.getBoolean(id));
            Object draft = org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "draft");
            NativeAgentConfigController.DraftChoices store = org.robolectric.util.ReflectionHelpers.getField(draft, "agentConfig");
            assertTrue(store.ids(agentConfig(h).draftScope(), NativeAgentConfig.Partition.PERMISSION).contains("actual/thought"));
            assertFalse(store.ids(agentConfig(h).draftScope(), NativeAgentConfig.Partition.MODEL).contains("actual/thought"));
            assertFalse(agentConfig(h).invalidDraft()); assertFalse(agentConfig(h).stale());
            h.call("showModelMenu"); assertFalse(hasRow(h.get("modelMenu"), "Clear selection"));
            assertEquals(repaired.toString(), choices(h).toString());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call -> call.get(0).equals("GET")));
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void automaticRecoveryPreservesUnknownCatalogsAndMigratesFirstFingerprintWithoutOverwrite() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject state = connectedModelState("confirmed").put("connected", false);
            state.getJSONArray("config_options").put(new JSONObject("{id:'flag',name:'Flag',type:'boolean',current_value:true}"));
            h.<JSONObject>get("chat").put("agent_state", state); catalogAgent(h, false);
            agentConfig(h).saveDraft(new JSONObject("{'actual/model':'other',flag:false,missing:'gone'}"));
            NativeAgentConfigController.DraftScope old = agentConfig(h).draftScope();
            Object draft = org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "draft");
            NativeAgentConfigController.DraftChoices store = org.robolectric.util.ReflectionHelpers.getField(draft, "agentConfig");
            NativeAgentConfigController.DraftScope known = new NativeAgentConfigController.DraftScope(old.context(), "first");
            store.save(known, new JSONObject("{'actual/model':'confirmed'}"), "acp:antigravity", state, null);
            h.<JSONArray>get("agents").getJSONObject(0).getJSONObject("capabilities").put("config_catalog", true);
            h.call("updateComposer"); MainActivityGoalTest.ShadowClient.response = response(new JSONObject().put("source", "confirmed").put("scope", "first").put("config_options", state.getJSONArray("config_options"))); h.io.run();
            assertEquals("confirmed", choices(h).getString("actual/model")); assertFalse(choices(h).getBoolean("flag"));
            assertFalse(choices(h).has("missing")); assertEquals(0, store.get(old).length()); assertFalse(agentConfig(h).stale());
            h.<JSONObject>get("chat").remove("agent_state");
            for (String phase : List.of("loading", "failure", "unavailable", "absent")) {
                agentConfig(h).loadDirectory(); assertEquals(2, choices(h).length());
                MainActivityGoalTest.ShadowClient.response = phase.equals("failure") ? "{status:503,body:'{error:offline}'}"
                        : response(new JSONObject("{source:'unavailable',config_options:[]}")); h.io.run();
                if (phase.equals("absent")) { agentConfig(h).directory = null; agentConfig(h).directoryScope = null; }
                assertEquals(phase, 2, choices(h).length()); assertFalse(phase, agentConfig(h).invalidDraft());
            }
            agentConfig(h).loadDirectory(); MainActivityGoalTest.ShadowClient.response = response(new JSONObject("{source:'candidate',scope:'first',config_options:[]}")); h.io.run();
            assertEquals(0, choices(h).length()); assertFalse(agentConfig(h).stale());
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void automaticRecoveryExpiresKnownContextsWithoutCapabilityButNeverAnotherGroup() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            catalogAgent(h, true); MainActivityGoalTest.ShadowClient.response = response(mixedCandidate().put("scope", "old")); h.io.run();
            selectCandidate(h); selectPermissions(h);
            Object draft = org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "draft");
            NativeAgentConfigController.DraftChoices store = org.robolectric.util.ReflectionHelpers.getField(draft, "agentConfig");
            NativeAgentConfigController.DraftScope old = agentConfig(h).draftScope();
            NativeAgentConfigController.Group g = old.group();
            NativeAgentConfigController.Context other = new NativeAgentConfigController.Context(new NativeAgentConfigController.Group(g.authEpoch(), g.server(), "other", g.projectID(), g.chatID(), g.backend()), "one", "", "", "", "", "", "", "", "");
            NativeAgentConfigController.DraftScope isolated = new NativeAgentConfigController.DraftScope(other, "old");
            store.save(isolated, new JSONObject("{'actual/permission':false}"), g.backend(), null, mixedCandidate());
            h.<JSONArray>get("agents").getJSONObject(0).put("version", "two").put("capabilities", new JSONObject()); h.call("updateComposer");
            assertEquals(0, choices(h).length()); assertEquals(0, store.get(old).length()); assertFalse(agentConfig(h).stale());
            assertFalse(store.get(isolated).getBoolean("actual/permission"));
            h.call("showModelMenu"); assertTrue(hasRow(h.get("modelMenu"), "Agent default")); assertFalse(hasRow(permissions(h), "Clear selection"));
            h.<JSONArray>get("agents").getJSONObject(0).put("version", "one"); assertEquals(0, choices(h).length());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call -> call.get(0).equals("GET")));
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void reconnectedOppositeBooleanSaveClearsOnlyTheUnchangedPreSaveDraft() throws Exception {
        for (String result : List.of("success", "failure", "edited")) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject state = new JSONObject("{status:'ready',connected:false,capabilities:{config:true},config_options:[{id:'flag',name:'Flag',type:'boolean',current_value:true},{id:'approval',name:'Approval',category:'permission',type:'boolean',current_value:true}]}");
            h.<JSONObject>get("chat").put("agent_state", state); catalogAgent(h, false);
            agentConfig(h).saveDraft(new JSONObject("{flag:true,approval:false}")); state.put("connected", true); h.call("showModelMenu");
            row(h.get("agentConfigModelMenu"), "Off").performClick(); assertTrue(agentConfig(h).saving());
            if (result.equals("edited")) agentConfig(h).saveDraft(new JSONObject("{flag:false,approval:false}"));
            JSONObject confirmed = NativeChatState.copy(state); confirmed.getJSONArray("config_options").getJSONObject(0).put("current_value", false);
            MainActivityGoalTest.ShadowClient.response = result.equals("failure") ? "{status:409,body:'{error:rejected}'}" : response(confirmed); h.io.run();
            assertEquals(!result.equals("success"), choices(h).has("flag"));
            if (choices(h).has("flag")) assertEquals(result.equals("failure"), choices(h).getBoolean("flag"));
            assertFalse(choices(h).getBoolean("approval"));
            JSONObject sent = new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(0).get(2)).getJSONObject("config_options");
            assertEquals(1, sent.length()); assertFalse(sent.getBoolean("flag"));
            assertFalse(hasRow(h.get("agentConfigModelMenu"), "Clear selection")); assertFalse(agentConfig(h).saving());
        }
    }

    @Test public void negotiatedEmptySchemaIsDistinctFromMissingFailedAndRetainedMetadata() throws Exception {
        JSONObject draft = new JSONObject("{model:'old',flag:false}");
        JSONObject candidate = new JSONObject("{source:'candidate',config_options:[{id:'flag',name:'Flag',type:'boolean',current_value:null}]}");
        JSONObject ready = new JSONObject("{status:'ready',connected:true,capabilities:{config:false},config_options:[]}");
        assertTrue(NativeAgentConfig.schemaKnown(ready, candidate)); assertFalse(NativeAgentConfig.editable(ready, null));
        assertEquals(0, NativeAgentConfig.allOptions(ready, candidate).length());
        assertEquals(0, NativeAgentConfig.normalizedChoices(ready, candidate, draft).length());
        for (String json : List.of("{status:'ready',connected:true,capabilities:{},config_options:[]}",
                "{status:'ready',connected:true,capabilities:{config:false}}",
                "{status:'failed',connected:false,capabilities:{config:true},config_options:[]}",
                "{status:'disconnected',connected:false,capabilities:{config:true},config_options:[]}",
                "{status:'ready',connected:false,capabilities:{config:false},config_options:[]}",
                "{status:'ready',connected:false,capabilities:{config:true},config_options:[]}")) {
            JSONObject unknown = new JSONObject(json);
            assertFalse(json, NativeAgentConfig.schemaKnown(unknown, null));
            assertEquals(json, draft.toString(), NativeAgentConfig.normalizedChoices(unknown, null, draft).toString());
        }
        JSONObject failed = new JSONObject("{status:'failed',connected:false,capabilities:{config:true},config_options:[{id:'model',name:'Model',type:'select',current_value:'old',options:[{value:'old'}]}]}");
        assertEquals("model", NativeAgentConfig.allOptions(failed, null).getJSONObject(0).getString("id"));
        assertEquals("flag", NativeAgentConfig.allOptions(failed, candidate).getJSONObject(0).getString("id"));
        JSONObject disconnected = NativeChatState.copy(failed).put("status", "ready");
        assertEquals("flag", NativeAgentConfig.allOptions(disconnected, candidate).getJSONObject(0).getString("id"));
        assertEquals("model", NativeAgentConfig.allOptions(disconnected, null).getJSONObject(0).getString("id"));
        JSONObject normalized = NativeAgentConfig.normalizedChoices(failed, candidate, draft);
        assertEquals(1, normalized.length()); assertFalse(normalized.getBoolean("flag"));
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void successfulSaveRefreshesTheCatalogBeforeDisconnectAndNewCatalogOverridesOldMetadata() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject before = new JSONObject("{status:'ready',connected:true,capabilities:{config:true},config_options:[{id:'model',name:'Model',category:'model',type:'select',current_value:'old',options:[{value:'old',name:'Old'},{value:'new',name:'New'}]},{id:'depth',name:'Depth',category:'thought_level',type:'select',current_value:'old-depth',options:[{value:'old-depth',name:'Old depth'}]},{id:'flag',name:'Flag',type:'boolean',current_value:true}]}");
            h.<JSONObject>get("chat").put("agent_state", before); catalogAgent(h, true);
            JSONObject catalog = new JSONObject().put("source", "confirmed").put("scope", "same").put("config_options", before.getJSONArray("config_options"));
            MainActivityGoalTest.ShadowClient.response = response(catalog); h.io.run();
            agentConfig(h).saveDraft(new JSONObject("{flag:false}")); h.call("showModelMenu"); row(h.get("agentConfigModelMenu"), "New").performClick();
            JSONObject accepted = NativeChatState.copy(before);
            accepted.getJSONArray("config_options").getJSONObject(0).put("current_value", "new");
            accepted.getJSONArray("config_options").getJSONObject(1).put("current_value", "new-depth").put("options", new JSONArray("[{value:'new-depth',name:'New depth'}]"));
            MainActivityGoalTest.ShadowClient.response = response(accepted); h.io.run();
            assertEquals("same", agentConfig(h).catalogScope()); assertEquals("confirmed", agentConfig(h).directory.getString("source"));
            agentConfig(h).saveDraft(new JSONObject("{depth:'new-depth',flag:false}"));
            h.<JSONObject>get("chat").put("agent_state", NativeChatState.copy(before).put("connected", false)); h.call("updateComposer");
            assertEquals("new-depth", choices(h).getString("depth")); assertFalse(choices(h).getBoolean("flag"));
            assertEquals("new", NativeAgentConfig.allOptions(h.<JSONObject>get("chat").getJSONObject("agent_state"), agentConfig(h).directory).getJSONObject(0).getString("current_value"));
            JSONObject latest = NativeChatState.copy(accepted);
            latest.getJSONArray("config_options").getJSONObject(1).put("current_value", "latest-depth").put("options", new JSONArray("[{value:'latest-depth',name:'Latest depth'}]"));
            agentConfig(h).loadDirectory(); MainActivityGoalTest.ShadowClient.response = response(NativeChatState.copy(catalog).put("config_options", latest.getJSONArray("config_options"))); h.io.run();
            assertFalse(choices(h).has("depth")); assertFalse(choices(h).getBoolean("flag"));
            h.call("showModelMenu"); assertTrue(hasRow(h.get("agentConfigModelMenu"), "Latest depth")); assertFalse(hasRow(h.get("agentConfigModelMenu"), "Old depth"));
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(0).equals("POST")).count());
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void legacyAdoptionWaitsOnFailureButNormalizesTrustedSchemaWithoutFingerprint() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            catalogAgent(h, true);
            NativeAgentConfigController.DraftScope old = agentConfig(h).draftScope();
            Object draft = org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "draft");
            NativeAgentConfigController.DraftChoices store = org.robolectric.util.ReflectionHelpers.getField(draft, "agentConfig");
            store.adopt(old, old, new JSONObject("{'actual/model':'removed','actual/permission':false}"));
            assertTrue(agentConfig(h).pending()); assertFalse(agentConfig(h).canConfigure());
            h.send("Keep pending text"); assertNull(h.get("pendingSend"));
            h.set("asrReady", true); h.call("toggleVoiceMode");
            NativeVoiceRecorder.RecordedVoice clip = new NativeVoiceRecorder.RecordedVoice(new byte[44], 3000, new int[] {20, 80}, null);
            h.set("voiceClip", clip); h.call("sendOrStop"); assertSame(clip, h.get("voiceClip")); assertNull(h.get("voiceSend"));
            h.set("voiceClip", null);
            MainActivityGoalTest.ShadowClient.response = "{status:503,body:'{error:offline}'}"; h.io.run();
            assertTrue(agentConfig(h).pending()); assertFalse(choices(h).getBoolean("actual/permission"));
            h.call("sendOrStop"); assertNull(h.get("pendingSend"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call -> call.get(0).equals("GET")));
            agentConfig(h).loadDirectory(); MainActivityGoalTest.ShadowClient.response = response(mixedCandidate()); h.io.run();
            assertFalse(agentConfig(h).pending()); assertFalse(agentConfig(h).invalidDraft()); assertTrue(agentConfig(h).canConfigure());
            assertEquals(1, choices(h).length()); assertFalse(choices(h).getBoolean("actual/permission"));
            assertEquals("Keep pending text", h.composer().input.getText().toString());
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void confirmedCustomBaselinesResetOnlyTheirOwnDraftWithoutPosting() throws Exception {
        for (boolean empty : new boolean[] {false, true}) for (boolean connected : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject state = new JSONObject("{status:'ready',capabilities:{config:true},config_options:[{id:'model',name:'Model',category:'model',type:'select',current_value:'custom-model',options:[{value:'other',name:'Other'}]},{id:'thought_level',name:'Thinking',category:'thought_level',type:'select',current_value:'custom-depth',options:[]},{id:'mode',name:'Mode',category:'permission',type:'select',current_value:'custom-permission',options:[{value:'plan',name:'Plan'}]},{id:'flag',name:'Flag',type:'boolean',current_value:true}]}").put("connected", connected);
            if (!empty) state.getJSONArray("config_options").getJSONObject(1).put("options", new JSONArray("[{value:'low',name:'Low'},{value:'high',name:'High'}]"));
            h.<JSONObject>get("chat").put("agent_state", state); catalogAgent(h, false);
            agentConfig(h).saveDraft(new JSONObject("{model:'other',thought_level:'high',mode:'plan',flag:false}")); h.call("showModelMenu");
            NativeAgentConfigMenu menu = h.get("agentConfigModelMenu");
            assertFalse(hasRow(menu, "Agent default")); assertFalse(hasRow(menu, "Clear selection"));
            row(menu, "Confirmed: custom-model").performClick();
            assertFalse(choices(h).has("model")); assertFalse(choices(h).getBoolean("flag")); assertEquals("plan", choices(h).getString("mode"));
            assertTrue(views(menu, NativeReasoningSlider.class).isEmpty());
            row(menu, "Confirmed: custom-depth").performClick(); assertFalse(choices(h).has("thought_level")); assertFalse(choices(h).getBoolean("flag"));
            menu = permissions(h); assertFalse(hasRow(menu, "Default"));
            row(menu, "Confirmed: custom-permission").performClick();
            assertFalse(choices(h).has("mode")); assertFalse(choices(h).getBoolean("flag"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty()); assertTrue(h.io.jobs.isEmpty());
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void adoptedDraftWaitsForTrustedCatalogAcrossWorkspaceHydration() throws Exception {
        for (boolean confirmed : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            if (confirmed) {
                JSONArray options = mixedCandidate().getJSONArray("config_options");
                for (int i = 0; i < options.length(); i++) {
                    JSONObject option = options.getJSONObject(i);
                    option.put("current_value", option.getString("type").equals("boolean") ? true : option.getJSONArray("options").getJSONObject(0).getString("value"));
                }
                h.<JSONObject>get("chat").put("agent_state", new JSONObject("{status:'ready',connected:true,capabilities:{config:true}}").put("config_options", options));
            }
            catalogAgent(h, true); MainActivityGoalTest.ShadowClient.response = response(mixedCandidate().put("scope", "before")); h.io.run();
            NativeAgentConfigController.DraftScope old = agentConfig(h).draftScope();
            Object draft = org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "draft");
            NativeAgentConfigController.DraftChoices store = org.robolectric.util.ReflectionHelpers.getField(draft, "agentConfig");
            store.adopt(old, old, new JSONObject("{'actual/model':'real-model','actual/permission':false}"));
            NativeFileModel files = new NativeFileModel("project-one", "chat-one"); files.receiveWorkspace(new JSONObject("{path:'/hydrated/workspace',available:true}")); h.set("fileState", files);
            h.call("updateComposer"); assertEquals(2, choices(h).length());
            assertEquals("before", agentConfig(h).draftScope().catalogScope()); assertEquals(!confirmed, agentConfig(h).pending());
            assertEquals(confirmed ? "/hydrated/workspace" : "", agentConfig(h).draftScope().context().workspacePath());
            MainActivityGoalTest.ShadowClient.response = response(new JSONObject("{source:'unavailable',scope:'after',config_options:[]}")); h.io.run();
            assertEquals(0, choices(h).length()); assertFalse(agentConfig(h).stale()); assertFalse(agentConfig(h).pending());
            assertEquals("after", agentConfig(h).draftScope().catalogScope());
            String scope = "after";
            agentConfig(h).loadDirectory(); MainActivityGoalTest.ShadowClient.response = response(mixedCandidate().put("scope", scope)); h.io.run();
            assertEquals(scope, agentConfig(h).draftScope().catalogScope()); assertEquals(0, choices(h).length()); assertEquals(0, store.get(old).length());
            assertEquals("/hydrated/workspace", agentConfig(h).draftScope().context().workspacePath());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call -> call.get(0).equals("GET")));
        }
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
    @Test public void libraryTransportCapabilitiesAreIndependentAndUnsupportedSelectionsStayRemovable() throws Exception {
        JSONObject source = new JSONObject("{version:1,mcps:[{id:'http',name:'HTTP',kind:'mcp',enabled:true,transport:'http'},{id:'stdio',name:'stdio',kind:'mcp',enabled:true,transport:'stdio'},{id:'sse',name:'SSE',kind:'mcp',enabled:true,transport:'sse'},{id:'missing',kind:'mcp',enabled:true}],default_mcp_ids:[]}");
        for (String field : new String[] {"", "mcp", "library_mcp", "library_stdio", "library_sse", "library_skills"}) {
            JSONObject capabilities = new JSONObject(); if (!field.isEmpty()) capabilities.put(field, true);
            String expected = field.equals("library_mcp") ? "http" : field.equals("library_stdio") ? "stdio" : field.equals("library_sse") ? "sse" : "";
            JSONObject gated = NativeLibraryMcps.forBackend(source, "acp:test", capabilities);
            for (String id : new String[] {"http", "stdio", "sse", "missing"}) assertEquals(field + "/" + id, expected.equals(id), NativeLibraryMcps.find(gated, id).getBoolean("enabled"));
            assertEquals(!expected.isEmpty(), NativeLibraryMcps.supported("acp:test", capabilities));
            List<NativeSlashCommand> options = NativeLibraryMcps.options(new NativeUi(RuntimeEnvironment.getApplication(), false, "en"), gated, new JSONArray("['missing']"), false);
            assertTrue(options.stream().filter(option -> option.name.equals("library-mcp:missing")).findFirst().orElseThrow().enabled);
            assertTrue(NativeLibraryMcps.find(source, "missing").getBoolean("enabled"));
        }
        for (String backend : new String[] {"codex", "claude"}) {
            assertTrue(NativeLibraryMcps.transportSupported(backend, "http", null));
            assertTrue(NativeLibraryMcps.transportSupported(backend, "stdio", null));
            assertFalse(NativeLibraryMcps.transportSupported(backend, "", new JSONObject("{library_mcp:true}")));
            assertFalse(NativeLibraryMcps.transportSupported(backend, "sse", null));
        }
        assertFalse(NativeLibraryMcps.transportSupported("codex", "sse", new JSONObject("{library_sse:true}")));
        assertTrue(NativeLibraryMcps.transportSupported("claude", "sse", new JSONObject("{library_sse:true}")));
        JSONObject agent = new JSONObject("{capabilities:{library_stdio:true}}");
        assertEquals(0, NativeLibraryMcps.capabilities(new JSONObject("{status:'ready',capabilities:{}}"), agent).length());
        assertTrue(NativeLibraryMcps.capabilities(new JSONObject("{status:'not_prepared',capabilities:{}}"), agent).getBoolean("library_stdio"));
    }

    @Test public void historyOnlyCapabilitiesUseCatalogUntilRealAgentNegotiation() throws Exception {
        JSONObject agent = new JSONObject("{capabilities:{library_stdio:true,library_sse:true,library_skills:true}}");
        JSONObject placeholder = new JSONObject("{status:'native_history',connected:false,capabilities:{history_bind:true,library_stdio:false}}");
        assertSame(agent.getJSONObject("capabilities"), NativeLibraryMcps.capabilities(placeholder, agent));
        placeholder.put("status", "ready");
        for (Object capabilities : new Object[] {null, JSONObject.NULL, new JSONObject(), new JSONObject("{library_stdio:false,library_skills:false}")}) {
            placeholder.put("capabilities", capabilities);
            assertSame(placeholder.optJSONObject("capabilities"), NativeLibraryMcps.capabilities(placeholder, agent));
            assertFalse(NativeLibraryMcps.capability(NativeLibraryMcps.capabilities(placeholder, agent), "library_skills"));
            assertFalse(NativeLibraryMcps.supported("acp:antigravity", NativeLibraryMcps.capabilities(placeholder, agent)));
        }
        for (String status : new String[] {"unavailable", "auth_required"}) {
            placeholder.put("status", status);
            for (Object capabilities : new Object[] {null, JSONObject.NULL, new JSONObject(), new JSONObject("{history_bind:true,library_stdio:false,library_skills:false}")}) {
                placeholder.put("capabilities", capabilities);
                assertSame(agent.getJSONObject("capabilities"), NativeLibraryMcps.capabilities(placeholder, agent));
            }
            JSONObject preserved = new JSONObject("{mcp:true,library_stdio:false,library_skills:false}");
            placeholder.put("capabilities", preserved);
            assertSame(preserved, NativeLibraryMcps.capabilities(placeholder, agent));
            assertFalse(NativeLibraryMcps.capability(NativeLibraryMcps.capabilities(placeholder, agent), "library_skills"));
            assertFalse(NativeLibraryMcps.supported("acp:antigravity", NativeLibraryMcps.capabilities(placeholder, agent)));
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void localNativeHistoryExposesDeclaredMcpsAndSkillsWithoutPreparing() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            catalogAgent(h, false);
            h.<JSONArray>get("agents").getJSONObject(0).put("capabilities", new JSONObject("{library_stdio:true,library_skills:true}"));
            h.<JSONObject>get("chat").put("local_session", true).put("agent_state", new JSONObject("{status:'native_history',connected:false,capabilities:{history_bind:true}}"));
            h.set("permissionCatalog", new JSONObject("{commands:[{name:'library:checks',displayName:'Checks',kind:'skill',scope:'library'}],library:{version:1,mcps:[{id:'tools',kind:'mcp',enabled:true,transport:'stdio'}],default_mcp_ids:[]}}"));
            h.call("updateComposer");
            assertTrue(org.robolectric.util.ReflectionHelpers.<Boolean>callInstanceMethod(h.activity, "canReadPermissions"));
            assertTrue(org.robolectric.util.ReflectionHelpers.<Boolean>callInstanceMethod(h.activity, "canUseLibraryMcps"));
            JSONObject library = org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "libraryMcpCatalog");
            assertTrue(NativeLibraryMcps.find(library, "tools").getBoolean("enabled"));
            JSONArray commands = org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "nativeAgentCommands");
            assertEquals("library:checks", commands.getJSONObject(0).getString("name"));
            for (Object capabilities : new Object[] {null, JSONObject.NULL, new JSONObject()}) {
                h.<JSONObject>get("chat").put("agent_state", new JSONObject().put("status", "ready").put("capabilities", capabilities));
                h.call("updateComposer");
                assertFalse(org.robolectric.util.ReflectionHelpers.<Boolean>callInstanceMethod(h.activity, "canReadPermissions"));
                assertFalse(org.robolectric.util.ReflectionHelpers.<Boolean>callInstanceMethod(h.activity, "canUseLibraryMcps"));
                assertNull(org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "libraryMcpCatalog"));
                assertEquals(0, org.robolectric.util.ReflectionHelpers.<JSONArray>callInstanceMethod(h.activity, "nativeAgentCommands").length());
            }
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty()); assertTrue(h.io.jobs.isEmpty());
        }
    }

    @Test public void librarySkillsRequireExplicitCapabilityAndKeepHostTokensAndDescriptions() throws Exception {
        JSONObject permissions = new JSONObject("{commands:[{name:'library:checks',displayName:'Checks',description:'Check project',kind:'skill',scope:'library',pluginId:'checks'},{name:'native',kind:'skill',scope:'user'},{name:'library:',kind:'skill',scope:'library'},{name:'library:prompt',kind:'prompt',scope:'library'}]}");
        assertEquals(0, NativeLibraryMcps.skills(permissions, false).length());
        JSONArray allowed = NativeLibraryMcps.skills(permissions, true);
        assertEquals(1, allowed.length()); assertEquals("library:checks", allowed.getJSONObject(0).getString("name"));
        NativeSlashCommand command = new NativeSlashCommand(allowed.getJSONObject(0));
        assertEquals("package", command.icon()); assertEquals("Library", command.source(new NativeUi(RuntimeEnvironment.getApplication(), false, "en")));
        assertEquals("Check project", allowed.getJSONObject(0).getString("description"));
        assertEquals("Check project", permissions.getJSONArray("commands").getJSONObject(0).getString("description"));
        permissions.getJSONArray("commands").getJSONObject(0).remove("description");
        assertFalse(NativeLibraryMcps.skills(permissions, true).getJSONObject(0).has("description"));
    }

    @Test public void dynamicBooleanFalseAndSelectUseAgentValuesAndExplicitActions() throws Exception {
        NativeUi ui = new NativeUi(RuntimeEnvironment.getApplication(), false);
        JSONObject state = new JSONObject("{status:'ready',capabilities:{config:true},config_options:[{id:'thinking',name:'Thinking',type:'boolean',current_value:true},{id:'model',name:'Agent model',type:'select',current_value:'one',options:[{value:'one',name:'One'},{value:'two',name:'Two'}]}]}");
        List<JSONObject> writes = new ArrayList<>();
        NativeAgentConfigMenu menu = new NativeAgentConfigMenu(ui, NativePopover.model(ui), "acp:test", NativeAgentConfig.Partition.MODEL, state, true,
                (settings, done) -> { writes.add(settings); done.accept(null); }, error -> { throw new AssertionError(error); });
        assertTrue(writes.isEmpty());
        assertTrue(views(menu, Button.class).isEmpty());
        assertTrue(row(menu, "On").isSelected()); row(menu, "Off").performClick();
        assertEquals(false, writes.get(0).getBoolean("thinking"));
        row(menu, "Two").performClick();
        assertEquals("two", writes.get(1).getString("model"));
        assertFalse(hasRow(menu, "Prepare agent")); assertFalse(hasRow(menu, "Connection management"));
        menu.bind(new JSONObject("{capabilities:{config:false},config_options:[]}"), false);
        assertTrue(views(menu, CheckBox.class).isEmpty());
    }
    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void chatMenuNeverOffersRemoteResetWhenConfigSupportDisappears() throws Exception {
        for (JSONObject state : new JSONObject[] {new JSONObject("{status:'unavailable',error:'Unknown saved config ID'}"), new JSONObject("{status:'ready',capabilities:{config:false},config_options:[]}")}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            acp(h); h.<JSONObject>get("chat").put("agent_state", state); h.call("showModelMenu"); h.call("openChatOptions");
            assertFalse(hasRow(h.<NativeChatMenu>get("chatMenu").popup.content, "Clear saved agent settings"));
            assertTrue(hasRow(h.<NativeChatMenu>get("chatMenu").popup.content, "Prepare agent"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty()); assertTrue(h.io.jobs.isEmpty());
        }
    }

    @Test public void acpMediaCapabilityFallsBackToCatalogUntilPrepared() throws Exception {
        JSONObject catalogWithMedia = new JSONObject("{backend:'acp:antigravity',capabilities:{media:true}}");
        JSONObject catalogWithoutMedia = new JSONObject("{backend:'acp:antigravity',capabilities:{media:false}}");
        assertTrue(NativeAgentPresentation.control("acp:antigravity", null, catalogWithMedia, "media"));
        assertTrue(NativeAgentPresentation.control("acp:antigravity", new JSONObject("{}"), catalogWithMedia, "media"));
        assertTrue(NativeAgentPresentation.control("acp:antigravity", new JSONObject("{status:'',capabilities:{}}"), catalogWithMedia, "media"));
        assertTrue(NativeAgentPresentation.control("acp:antigravity", new JSONObject("{status:'not_prepared',capabilities:{media:false}}"), catalogWithMedia, "media"));
        assertTrue(NativeAgentPresentation.control("acp:antigravity", new JSONObject("{status:'native_history',capabilities:{}}"), catalogWithMedia, "media"));
        assertTrue(NativeAgentPresentation.control("acp:antigravity", new JSONObject("{status:'auth_required',capabilities:{history_bind:true}}"), catalogWithMedia, "media"));
        assertTrue(NativeAgentPresentation.control("acp:antigravity", new JSONObject("{status:'unavailable',capabilities:{history_bind:true,media:false}}"), catalogWithMedia, "media"));
        for (String status : new String[] {"auth_required", "unavailable", "disconnected", "ready"}) {
            JSONObject stale = new JSONObject("{connected:false,capabilities:{config:true,mcp:true,media:false}}").put("status", status);
            assertTrue(NativeAgentPresentation.control("acp:antigravity", stale, catalogWithMedia, "media"));
            assertTrue(NativeAgentPresentation.control("acp:antigravity", new JSONObject("{connected:false,capabilities:{media:true}}").put("status", status), "media"));
            stale.getJSONObject("capabilities").put("media", true);
            assertFalse(NativeAgentPresentation.control("acp:antigravity", stale, catalogWithoutMedia, "media"));
        }
        assertFalse(NativeAgentPresentation.control("acp:antigravity", new JSONObject("{status:'ready',connected:true,capabilities:{media:false}}"), catalogWithMedia, "media"));
        assertTrue(NativeAgentPresentation.control("acp:antigravity", new JSONObject("{status:'ready',connected:true,capabilities:{media:true}}"), catalogWithoutMedia, "media"));
        assertFalse(NativeAgentPresentation.control("acp:antigravity", null, catalogWithoutMedia, "media"));
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void staleDisconnectedMediaDoesNotDisableAttachmentButton() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            catalogAgent(h, false);
            JSONObject agent = h.<JSONArray>get("agents").getJSONObject(0);
            agent.getJSONObject("capabilities").put("media", true);
            JSONObject state = new JSONObject("{status:'unavailable',connected:false,error:'ACP preparation failed',capabilities:{config:true,mcp:true,media:false},config_options:[]}");
            h.<JSONObject>get("chat").put("agent_state", state);
            h.call("updateComposer"); assertTrue(h.composer().add.isEnabled());
            state.put("status", "ready").put("connected", true);
            h.call("updateComposer"); assertFalse(h.composer().add.isEnabled());
            state.put("connected", false); agent.getJSONObject("capabilities").put("media", false);
            state.getJSONObject("capabilities").put("media", true);
            h.call("updateComposer"); assertFalse(h.composer().add.isEnabled());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty()); assertTrue(h.io.jobs.isEmpty());
        }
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
    public void acpComposerDoesNotExposeNativeCommandsOrReadUnnegotiatedLibrary() throws Exception {
        for (String field : new String[] {"", "mcp", "library_stdio", "library_sse", "library_skills"}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            acp(h);
            JSONObject capabilities = new JSONObject(); if (!field.isEmpty()) capabilities.put(field, true);
            h.set("agents", new JSONArray().put(new JSONObject().put("backend", "acp:test").put("enabled", true).put("installed", true).put("capabilities", capabilities)
                    .put("catalog", new JSONObject("{commands:[{name:'native',kind:'skill',scope:'user'}]}"))));
            h.set("permissionCatalog", new JSONObject("{backend:'acp:test',modes:[],commands:[{name:'library:checks',displayName:'Checks',kind:'skill',scope:'library'},{name:'native',kind:'skill',scope:'user'}],library:{version:1,mcps:[{id:'stdio',kind:'mcp',enabled:true,transport:'stdio'},{id:'sse',kind:'mcp',enabled:true,transport:'sse'}],default_mcp_ids:[],selected_mcp_ids:[]}}"));
            JSONArray commands = org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "nativeAgentCommands");
            assertEquals(field.equals("library_skills") ? 1 : 0, commands.length());
            if (commands.length() > 0) assertEquals("library:checks", commands.getJSONObject(0).getString("name"));
            h.call("updateComposer");
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            if (field.isEmpty() || field.equals("mcp")) assertFalse(org.robolectric.util.ReflectionHelpers.<Boolean>callInstanceMethod(h.activity, "canReadPermissions"));
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void composerOmitsLegacyFieldsWithoutRemoteReset() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            acp(h); assertEquals("", h.<String>get("model")); assertEquals("", h.<String>get("effort"));
            MainActivityGoalTest.ShadowClient.response = response(NativeChatState.copy(h.get("chat"))); h.send("Hello from ACP"); complete(h);
            JSONObject body = new JSONObject(MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/messages")).findFirst().orElseThrow().get(2));
            for (String field : List.of("model", "reasoning_effort", "permission_mode", "config_options")) assertFalse(body.has(field));
            assertEquals("stale-model", h.<JSONObject>get("chat").getString("model")); assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/agent/config")));
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void draftSettingsNeverOfferPrepareRegardlessOfMcpSelection() throws Exception {
        for (JSONArray ids : new JSONArray[] {null, new JSONArray(), new JSONArray("['http-tools']")}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            acp(h);
            h.<JSONObject>get("permissionCatalog").put("library", new JSONObject("{version:1,mcps:[{id:'http-tools',enabled:true,transport:'http'}],default_mcp_ids:['http-tools'],selected_mcp_ids:['http-tools']}"));
            Object draft = org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "draft");
            if (ids != null) org.robolectric.util.ReflectionHelpers.setField(draft, "libraryMcpSelection", NativeLibraryMcps.selection(ids));
            h.composer().input.setText("Keep the draft"); h.call("showModelMenu");
            NativeAgentModelMenu menu = h.get("modelMenu");
            for (String key : new String[] {"Prepare agent", "Clear saved agent settings", "Connection management", "Connect to Spool"}) assertFalse(hasRow(menu, key));
            assertEquals(View.VISIBLE, h.<View>get("permissionButton").getVisibility());
            assertEquals(View.VISIBLE, h.<View>get("modelButton").getVisibility());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty()); assertTrue(h.io.jobs.isEmpty());
            assertEquals("", h.<String>get("chatID")); assertEquals("Keep the draft", h.composer().input.getText().toString());
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void dshUsesExistingModelAndPermissionMenusAndOnlySendsConfigOverrides() throws Exception {
        String backend = "deepseek-harness";
        assertEquals("DeepSeek Harness", NativeAgentPresentation.name(backend));
        assertEquals("deepseek", NativeAgentPresentation.icon(backend));
        assertFalse(NativeAgentPresentation.isACP(backend)); assertFalse(NativeAgentPresentation.nativeAgent(backend));
        assertTrue(NativeAgentPresentation.supportsAgentConfig(backend));
        for (String capability : List.of("config", "config_catalog", "media", "fork", "steering", "delete", "library_mcp", "library_stdio", "library_skills"))
            assertFalse(capability, NativeAgentPresentation.control(backend, null, capability));
        assertFalse(NativeLibraryMcps.supported(backend, null));
        for (String target : List.of("codex", "claude", "acp:antigravity")) {
            assertFalse(NativeAgentPresentation.compatibleBackend(backend, target));
            assertFalse(NativeAgentPresentation.compatibleBackend(target, backend));
        }
        for (boolean overrides : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject directory = new JSONObject("{source:'candidate',scope:'dsh-catalog',config_options:[{id:'native/model',name:'Model',category:'model',type:'select',current_value:null,options:[{value:'provider/model',name:'DSH model',group:'Provider'}]},{id:'native/effort',name:'Thinking',category:'thought_level',type:'select',current_value:null,options:[{value:'deliberate',name:'Deliberate'},{value:'brief',name:'Brief'}]},{id:'native/preset',name:'Permission preset',category:'permission',type:'select',current_value:null,options:[{value:'read-only',name:'Read only'},{value:'workspace-write',name:'Workspace only'}]}]}");
            h.set("backend", backend);
            JSONObject agent = new JSONObject("{enabled:true,installed:true,capabilities:{config_catalog:true},catalog:{models:[{model:'stale',displayName:'Stale CLI model'}],defaultModel:'stale',defaultEffort:'high'}}").put("backend", backend);
            h.set("agents", new JSONArray().put(agent)); h.set("permissionCatalog", null);
            h.<JSONObject>get("chat").put("backend", backend).remove("agent_state");
            h.call("updateComposer"); MainActivityGoalTest.ShadowClient.response = response(directory); h.io.run();
            assertTrue(NativeAgentPresentation.available(agent));
            assertEquals("", h.<String>get("model")); assertEquals("", h.<String>get("permission"));
            assertEquals("", NativeModelSelection.choose(agent, "stale").model);
            assertEquals("Default", h.<NativeUi.ChoiceButton>get("modelButton").label.getText().toString());
            h.call("showModelMenu");
            assertTrue(hasRow(h.get("modelMenu"), "DSH model")); assertFalse(hasRow(h.get("modelMenu"), "Stale CLI model"));
            assertTrue(hasRow(h.get("modelMenu"), "Default")); assertFalse(texts(h.get("modelMenu")).contains("Agent default"));
            if (overrides) {
                row(h.get("modelMenu"), "DSH model").performClick();
                agentConfig(h).saveDraft(new JSONObject("{'native/model':'provider/model','native/effort':'deliberate'}"));
                NativeAgentConfigMenu permissions = permissions(h);
                assertTrue(hasRow(permissions, "Workspace only")); assertFalse(hasRow(permissions, "Enable bypass"));
                row(permissions, "Read only").performClick();
                assertEquals("read-only", choices(h).getString("native/preset"));
            }
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call -> call.get(0).equals("GET")));
            MainActivityGoalTest.ShadowClient.calls.clear();
            MainActivityGoalTest.ShadowClient.response = response(NativeChatState.copy(h.get("chat")));
            h.send("Hello from DSH"); complete(h);
            JSONObject body = new JSONObject(MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/messages")).findFirst().orElseThrow().get(2));
            assertEquals(backend, body.getString("backend"));
            for (String field : List.of("model", "reasoning_effort", "permission_mode")) assertFalse(field, body.has(field));
            assertEquals(overrides, body.has("config_options"));
            if (overrides) {
                JSONObject sent = body.getJSONObject("config_options"); assertEquals(3, sent.length());
                assertEquals("provider/model", sent.getString("native/model")); assertEquals("deliberate", sent.getString("native/effort"));
                assertEquals("read-only", sent.getString("native/preset"));
            }
        }
    }

    private JSONObject candidate() throws Exception {
        return new JSONObject("{source:'candidate',config_options:[{id:'actual/model',name:'Agent model',category:'model',type:'select',current_value:null,options:[{value:'real-model',name:'Real model',group:'Provider',description:'Actual choice'}]},{id:'actual/thought',name:'Thinking',category:'thought_level',type:'boolean',current_value:null}]}");
    }
    private void catalogAgent(MainActivityGoalTest.Harness h, boolean advertised) throws Exception {
        h.set("backend", "acp:antigravity");
        h.set("agents", new JSONArray().put(new JSONObject("{backend:'acp:antigravity',version:'one',enabled:true,installed:true,catalog:{models:[{model:'legacy'}]},capabilities:{}}")
                .put("capabilities", advertised ? new JSONObject("{config_catalog:true}") : new JSONObject())));
        h.set("permissionCatalog", null);
        if (h.<JSONObject>get("chat") != null) h.<JSONObject>get("chat").put("backend", "acp:antigravity");
        h.call("updateComposer");
    }
    private void selectCandidate(MainActivityGoalTest.Harness h) {
        h.<View>get("modelButton").performClick(); NativeAgentConfigMenu menu = h.get("agentConfigModelMenu");
        row(h.get("modelMenu"), "Real model").performClick();
        row(menu, "Off").performClick();
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void draftAgentSelectionAndOpenCloseMenusNeverCreateOrPrepare() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            h.set("agents", new JSONArray("[{backend:'acp:antigravity',version:'one',enabled:true,installed:true,capabilities:{config_catalog:true},catalog:{models:[{model:'legacy'}]}}]"));
            h.call("showModelMenu"); row(h.get("modelMenu"), "Agent default").performClick();
            assertEquals("acp:antigravity", h.<String>get("backend"));
            // 点击明确默认并切换到当前 Agent 读取器时，取消仍在队列中的预览。
            assertTrue(MainActivityGoalTest.ShadowClient.canceledReads.contains(MainActivityGoalTest.ShadowClient.reads.get(0)));
            MainActivityGoalTest.ShadowClient.response = response(candidate()); complete(h);
            h.<NativePopover>get("modelPopover").dismiss(); h.call("showModelMenu"); h.<NativePopover>get("modelPopover").dismiss();
            assertTrue(h.io.jobs.isEmpty()); assertNull(h.get("chat")); assertEquals("", h.<String>get("chatID"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call -> call.get(0).equals("GET")));
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void currentACPConfigReplacesBackendDefaultRowAfterPrefetch() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            catalogAgent(h, true);
            h.<JSONArray>get("agents").put(new JSONObject("{backend:'codex',enabled:true,installed:true,catalog:{models:[]}}"));
            h.call("showModelMenu"); NativeAgentModelMenu menu = h.get("modelMenu");
            assertTrue(row(menu.catalog, "Agent default").isSelected()); assertFalse(hasRow(menu.catalog, "CLI default"));
            MainActivityGoalTest.ShadowClient.response = response(candidate()); h.io.run();
            assertEquals("config:actual/model:default", row(menu.catalog, "Agent default").getTag());
            assertTrue(hasRow(menu.catalog, "Real model")); assertFalse(hasRow(menu, "Agent model"));
            menu.agentRail.findViewWithTag("agent-tab:codex").performClick();
            assertTrue(hasRow(menu.catalog, "CLI default"));
            menu.agentRail.findViewWithTag("agent-tab:acp:antigravity").performClick();
            assertTrue(hasRow(menu.catalog, "Real model"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call -> call.get(0).equals("GET")));
            agentConfig(h).directory = new JSONObject("{source:'unavailable',config_options:[]}"); h.call("updateComposer");
            assertTrue(row(menu.catalog, "Agent default").isSelected());
        }
    }

    private NativeAgentModelMenu previewAgent(MainActivityGoalTest.Harness h) throws Exception {
        h.<JSONArray>get("agents").put(new JSONObject("{backend:'acp:antigravity',version:'one',profile_id:'agy',config_revision:'r1',enabled:true,installed:true,capabilities:{config_catalog:true}}"));
        h.call("showModelMenu");
        NativeAgentModelMenu menu = h.get("modelMenu");
        menu.agentRail.findViewWithTag("agent-tab:acp:antigravity").performClick();
        return menu;
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void browsingCachedAcpThenChoosingRealModelSwitchesOnceAndImportsAllPartitions() throws Exception {
        for (String backend : new String[] {"codex", "claude"}) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
                h.set("backend", backend); h.set("model", "native-model"); h.set("effort", "high");
                h.<JSONArray>get("agents").getJSONObject(0).put("backend", backend);
                h.set("permission", "ask"); h.composer().input.setText("Keep this message");
                NativeAgentModelMenu menu = previewAgent(h);
                assertEquals(backend, h.<String>get("backend")); assertEquals("native-model", h.<String>get("model"));
                assertEquals("high", h.<String>get("effort")); assertEquals("ask", h.<String>get("permission"));
                assertTrue(h.io.jobs.size() == 1); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
                MainActivityGoalTest.ShadowClient.response = response(mixedCandidate().put("scope", "target-project-scope")); h.io.run();
                assertEquals("/api/agents/config?project_id=project-one&backend=acp%3Aantigravity", MainActivityGoalTest.ShadowClient.calls.get(0).get(1));
                assertTrue(hasRow(menu.catalog, "Real model")); assertFalse(hasRow(menu.catalog, "Plan execution"));
                assertFalse(hasRow(menu.catalog, "Off")); assertFalse(hasRow(menu, "Off"));
                assertTrue(views(menu.catalog, View.class).contains(h.get("agentConfigPreviewMenu")));
                assertEquals(backend, h.<String>get("backend")); assertEquals("ask", h.<String>get("permission"));
                assertTrue(org.robolectric.util.ReflectionHelpers.<NativeAgentConfigController.DraftChoices>getField(
                        org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "draft"), "agentConfig").isEmpty());
                row(menu.catalog, "Real model").performClick();
                assertEquals("acp:antigravity", h.<String>get("backend")); assertEquals("", h.<String>get("model"));
                assertEquals("real-model", choices(h).getString("actual/model")); assertFalse(agentConfig(h).stale());
                assertEquals("target-project-scope", agentConfig(h).catalogScope());
                assertTrue(h.io.jobs.isEmpty()); assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
                NativeAgentConfigMenu current = h.get("agentConfigModelMenu");
                assertSame(row(menu.catalog, "Real model").getParent(), current.modelChoicesHost);
                assertFalse(views(current, View.class).contains(row(menu.catalog, "Real model")));
                row(current, "Off").performClick(); selectPermissions(h);
                assertEquals("real-model", choices(h).getString("actual/model")); assertFalse(choices(h).getBoolean("actual/thought"));
                assertEquals("plan", choices(h).getString("mode")); assertFalse(choices(h).getBoolean("actual/permission"));
                assertFalse(agentConfig(h).stale()); assertEquals("Keep this message", h.composer().input.getText().toString());
                assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call -> call.get(0).equals("GET")));
                assertTrue(h.io.jobs.isEmpty()); assertNull(h.get("chat"));
            }
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void realChatBackendBoundaryDoesNotDependOnTurnsAndCannotBeBypassedByApply() throws Exception {
        for (String actual : new String[] {"codex", "claude", "acp:antigravity", "acp:other"})
            for (boolean turns : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                JSONArray agents = new JSONArray();
                for (String target : new String[] {"codex", "claude", "acp:antigravity", "acp:other"})
                    agents.put(new JSONObject().put("backend", target).put("enabled", true).put("installed", true));
                h.set("agents", agents); h.set("backend", actual);
                h.<JSONObject>get("chat").put("backend", actual);
                if (turns) h.<JSONObject>get("chat").getJSONArray("turns").put(new JSONObject("{id:'old',status:'completed'}"));
                h.call("showModelMenu"); NativeAgentModelMenu menu = h.get("modelMenu");
                for (String target : new String[] {"codex", "claude", "acp:antigravity", "acp:other"}) {
                    boolean compatible = actual.equals(target) || NativeAgentPresentation.nativeAgent(actual) && NativeAgentPresentation.nativeAgent(target);
                    View tab = menu.agentRail.findViewWithTag("agent-tab:" + target);
                    assertEquals(actual + "/" + target + "/" + turns, compatible, tab.isEnabled());
                    if (!compatible) {
                        tab.performClick(); assertEquals(actual, h.<String>get("backend"));
                        assertFalse(apply(h, target, null, null)); assertEquals(actual, h.<String>get("backend"));
                    }
                }
                assertNull(h.get("agentConfigPreviewMenu")); assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            }
    }

    private boolean apply(MainActivityGoalTest.Harness h, String backend, JSONObject catalog, JSONObject settings) {
        return org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "applyModelSelection",
                org.robolectric.util.ReflectionHelpers.ClassParameter.from(NativeModelSelection.class, new NativeModelSelection(backend, "", "")),
                org.robolectric.util.ReflectionHelpers.ClassParameter.from(JSONObject.class, catalog),
                org.robolectric.util.ReflectionHelpers.ClassParameter.from(JSONObject.class, settings));
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void nativeAgentSwitchAndBackKeepsTheExplicitModelRatherThanRestoringChatDefaults() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.<JSONArray>get("agents").put(new JSONObject("{backend:'claude',enabled:true,installed:true}"));
            h.<JSONObject>get("chat").put("model", "chat-model");
            assertTrue(apply(h, "claude", null, null)); assertTrue(apply(h, "codex", null, null));
            assertEquals("codex", h.<String>get("backend")); assertEquals("", h.<String>get("model"));
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void restoringDriftedSelectionUsesChatValuesWithoutCreateOrPreviewImport() throws Exception {
        for (String actual : new String[] {"codex", "acp:antigravity"}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.set("agents", new JSONArray("[{backend:'codex',enabled:true,installed:true},{backend:'acp:antigravity',enabled:true,installed:true}]"));
            h.<JSONObject>get("chat").put("backend", actual).put("model", "saved").put("reasoning_effort", "high");
            h.<JSONArray>get("projects").getJSONObject(0).put("can_create", false);
            String drifted = actual.equals("codex") ? "acp:antigravity" : "codex";
            h.set("backend", drifted); h.set("model", "wrong"); h.call("showModelMenu");
            assertFalse(apply(h, actual, candidate(), new JSONObject("{'actual/model':'real-model'}")));
            assertEquals(drifted, h.<String>get("backend"));
            NativeAgentModelMenu menu = h.get("modelMenu");
            menu.agentRail.findViewWithTag("agent-tab:" + actual).performClick();
            row(menu.catalog, actual.equals("codex") ? "CLI default" : "Agent default").performClick();
            assertEquals(actual, h.<String>get("backend"));
            assertEquals(actual.equals("codex") ? "saved" : "", h.<String>get("model"));
            assertNull(agentConfig(h).directory); assertNull(h.get("agentConfigPreviewMenu")); assertEquals(0, choices(h).length());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            h.set("backend", drifted); h.<JSONObject>get("chat").put("can_edit", false);
            assertFalse(apply(h, actual, null, null));
            h.<JSONObject>get("chat").put("can_edit", true);
            h.<JSONArray>get("agents").getJSONObject(actual.equals("codex") ? 0 : 1).put("enabled", false);
            assertFalse(apply(h, actual, null, null));
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void failedPreviewImportLeavesActualSelectionPermissionAndDraftUntouched() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            previewAgent(h); h.set("model", "native-model"); h.set("effort", "high");
            boolean imported = org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "applyModelSelection",
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(NativeModelSelection.class, new NativeModelSelection("acp:antigravity", "", "")),
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(JSONObject.class, new JSONObject("{source:'unavailable',config_options:[]}")),
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(JSONObject.class, new JSONObject("{'actual/model':'rejected'}")));
            assertFalse(imported); assertEquals("codex", h.<String>get("backend")); assertEquals("native-model", h.<String>get("model"));
            assertEquals("high", h.<String>get("effort")); assertEquals("ask", h.<String>get("permission"));
            assertTrue(choices(h).length() == 0); assertNull(agentConfig(h).directory);
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty()); assertEquals(1, h.io.jobs.size());
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void previewChangeAndResetRequireTheSameCurrentReadyDirectory() throws Exception {
        for (String invalid : new String[] {"loading", "scope", "closed"}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            previewAgent(h);
            NativeAgentConfigMenu.Actions actions = org.robolectric.util.ReflectionHelpers.getField(h.get("agentConfigPreviewMenu"), "actions");
            if (!invalid.equals("loading")) {
                MainActivityGoalTest.ShadowClient.response = response(candidate()); h.io.run();
                if (invalid.equals("scope")) h.<NativeAgentConfigController>get("agentConfigPreview").directoryScope = null;
                else h.<NativePopover>get("modelPopover").dismiss();
            }
            List<Exception> failures = new ArrayList<>();
            actions.resetDraft("actual/model", failures::add);
            actions.change(new JSONObject("{'actual/model':'real-model'}"), failures::add);
            assertEquals(2, failures.size()); assertTrue(failures.stream().allMatch(java.util.Objects::nonNull));
            assertEquals("codex", h.<String>get("backend")); assertEquals("ask", h.<String>get("permission"));
            assertEquals(0, choices(h).length()); assertNull(agentConfig(h).directory);
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void previewLayoutKeepsStatusesModelsSpeedAndCustomInCatalogAndCurrentReasoningBelow() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            h.<JSONArray>get("agents").getJSONObject(0).put("catalog", new JSONObject("{models:[{model:'native',supportedReasoningEfforts:[{reasoningEffort:'low'},{reasoningEffort:'high'}]}]}"));
            h.set("model", "native"); h.set("effort", "high");
            NativeAgentModelMenu menu = previewAgent(h);
            assertTrue(texts(menu.catalog).contains("Loading agent settings…"));
            assertFalse(texts(menu.catalog).contains("Configuration not discovered yet"));
            assertEquals(1, views(menu, android.widget.TextView.class).stream().filter(view -> "Agent default".contentEquals(view.getText())).count());
            assertFalse(inside(views(menu, NativeReasoningSlider.class).get(0), menu.catalog));
            JSONObject directory = mixedCandidate();
            directory.getJSONArray("config_options").put(new JSONObject("{id:'speed',name:'Speed',category:'speed',type:'select',current_value:null,options:[{value:'fast',name:'Fast mode'}]}"));
            MainActivityGoalTest.ShadowClient.response = response(directory); h.io.run();
            assertTrue(hasRow(menu.catalog, "Real model")); assertTrue(hasRow(menu.catalog, "Fast mode")); assertTrue(hasRow(menu.catalog, "Plan"));
            assertFalse(hasRow(menu.catalog, "Off")); assertFalse(hasRow(menu.catalog, "Plan execution"));
            assertFalse(inside(views(menu, NativeReasoningSlider.class).get(0), menu.catalog));
            menu.bindAgents(h.get("agents")); menu.bindAgents(h.get("agents")); // 重挂载右列不得保留旧 parent。
            row(menu.catalog, "Fast mode").performClick();
            assertEquals("acp:antigravity", h.<String>get("backend")); assertEquals("fast", choices(h).getString("speed"));
            assertEquals(1, choices(h).length());
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void rebuildAndDeferredWorkspaceExplicitlyDisposePreviewAndFenceLateReplies() throws Exception {
        for (String exit : new String[] {"render", "deferWorkspacePage"}) for (boolean posted : new boolean[] {false, true})
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
                previewAgent(h); NativePopover popup = h.get("modelPopover");
                spoolnet.ReadRequest read = MainActivityGoalTest.ShadowClient.reads.get(0);
                MainActivityGoalTest.ShadowClient.response = response(candidate());
                Runnable reply = h.io.jobs.remove(0); if (posted) reply.run();
                h.call(exit); h.call("disposeModelMenu"); // 可重复清理。
                assertFalse(popup.isShowing()); assertTrue(MainActivityGoalTest.ShadowClient.canceledReads.contains(read));
                assertEquals("", h.<String>get("agentConfigPreviewBackend")); assertNull(h.get("agentConfigPreviewMenu")); assertNull(h.get("modelPopover"));
                if (!posted) reply.run(); Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
                assertNull(h.<NativeAgentConfigController>get("agentConfigPreview").directory);
                h.call("closeDrawer"); h.call("render");
                h.call("showModelMenu"); NativeAgentModelMenu menu = h.get("modelMenu");
                menu.agentRail.findViewWithTag("agent-tab:acp:antigravity").performClick();
                assertTrue(texts(menu.catalog).contains("Loading agent settings…")); assertFalse(hasRow(menu.catalog, "Real model"));
            }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void revokedCatalogCapabilityClearsErrorAndRemovesPreviewMenu() throws Exception {
        for (boolean preview : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            if (preview) previewAgent(h); else { catalogAgent(h, true); h.call("showModelMenu"); }
            MainActivityGoalTest.ShadowClient.response = "{status:503,body:'{error:unavailable}'}"; h.io.run();
            NativeAgentConfigController controller = preview ? h.get("agentConfigPreview") : agentConfig(h);
            assertFalse(controller.directoryError.isEmpty());
            h.<JSONArray>get("agents").getJSONObject(preview ? 1 : 0).put("capabilities", new JSONObject());
            h.call("updateComposer"); assertEquals("", controller.directoryError); assertNull(controller.directory);
            if (preview) assertNull(h.get("agentConfigPreviewMenu"));
            NativeAgentModelMenu menu = h.get("modelMenu"); assertFalse(hasRow(menu, "Retry"));
            assertEquals(1, views(menu, android.widget.TextView.class).stream().filter(view -> "Agent default".contentEquals(view.getText())).count());
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void previewRefreshKeepsDraftScopeAndRealStateOverridesCachedChoices() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            NativeAgentModelMenu menu = previewAgent(h);
            MainActivityGoalTest.ShadowClient.response = response(mixedCandidate().put("scope", "stable-scope")); h.io.run();
            row(menu.catalog, "Real model").performClick(); row(h.get("agentConfigModelMenu"), "Off").performClick(); selectPermissions(h);
            agentConfig(h).suspendDirectory(); agentConfig(h).ensureDirectory();
            assertEquals(4, choices(h).length()); assertFalse(agentConfig(h).stale());
            h.io.run(); assertEquals(4, choices(h).length()); assertFalse(agentConfig(h).stale());
            h.set("chatID", "created"); h.set("chat", h.chat("created").put("backend", "acp:antigravity").put("agent_state", connectedModelState("confirmed")));
            h.call("updateComposer"); h.io.run();
            h.<NativePopover>get("modelPopover").dismiss(); h.call("showModelMenu");
            assertTrue(hasRow(h.<NativeAgentModelMenu>get("modelMenu").catalog, "Confirmed model"));
            assertFalse(hasRow(h.<NativeAgentModelMenu>get("modelMenu").catalog, "Real model"));
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void previewRepliesAreFencedByAccountClientSelectionAndAgentRevision() throws Exception {
        for (String change : new String[] {"authEpoch", "selectionEpoch", "generation", "projectID", "chatID", "account", "server", "client", "version", "profile_id", "config_revision", "directory_revision", "workspace", "capability", "can_create", "login"}) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
                previewAgent(h); MainActivityGoalTest.ShadowClient.response = response(mixedCandidate().put("scope", "old-scope"));
                h.io.jobs.remove(0).run();
                if (List.of("authEpoch", "selectionEpoch", "generation").contains(change)) h.set(change, h.<Integer>get(change) + 1);
                else if (change.equals("account")) h.<JSONObject>get("user").put("id", "other");
                else if (change.equals("server")) h.<ServerProfiles>get("serverProfiles").selected = "other";
                else if (change.equals("client")) h.set("client", new spoolnet.Client("unused", "https://replacement.invalid"));
                else if (List.of("version", "profile_id", "config_revision").contains(change)) h.<JSONArray>get("agents").getJSONObject(1).put(change, "changed");
                else if (change.equals("directory_revision")) h.<JSONArray>get("projects").getJSONObject(0).put(change, "changed");
                else if (change.equals("capability")) h.<JSONArray>get("agents").getJSONObject(1).put("capabilities", new JSONObject());
                else if (change.equals("can_create")) h.<JSONArray>get("projects").getJSONObject(0).put("can_create", false);
                else if (change.equals("login")) h.set("routeLoginRequired", true);
                else if (change.equals("workspace")) {
                    NativeFileModel files = new NativeFileModel("project-one", "");
                    files.receiveWorkspace(new JSONObject("{path:'/changed/workspace',available:true}")); h.set("fileState", files);
                } else h.set(change, "changed");
                Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
                assertNull(change, h.<NativeAgentConfigController>get("agentConfigPreview").directory);
                assertEquals(change, "codex", h.<String>get("backend")); assertTrue(choices(h).length() == 0);
            }
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void previewCloseAndAgentSwitchCancelReadsAndLateErrorsCannotReplaceNewCatalog() throws Exception {
        for (boolean posted : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            NativeAgentModelMenu menu = previewAgent(h); spoolnet.ReadRequest first = MainActivityGoalTest.ShadowClient.reads.get(0);
            MainActivityGoalTest.ShadowClient.response = response(candidate());
            if (posted) h.io.jobs.remove(0).run();
            h.<NativePopover>get("modelPopover").dismiss();
            assertTrue(MainActivityGoalTest.ShadowClient.canceledReads.contains(first));
            if (!posted) h.io.jobs.remove(0).run();
            Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            assertNull(h.<NativeAgentConfigController>get("agentConfigPreview").directory); assertEquals("codex", h.<String>get("backend"));
            h.call("showModelMenu"); menu = h.get("modelMenu"); menu.agentRail.findViewWithTag("agent-tab:acp:antigravity").performClick();
            assertEquals(1, h.io.jobs.size());
            MainActivityGoalTest.ShadowClient.response = "{status:503,body:'{error:unavailable}'}"; h.io.jobs.remove(0).run();
            menu.agentRail.findViewWithTag("agent-tab:codex").performClick();
            menu.agentRail.findViewWithTag("agent-tab:acp:antigravity").performClick();
            MainActivityGoalTest.ShadowClient.response = response(candidate().put("scope", "new-scope")); h.io.run();
            assertTrue(hasRow(menu.catalog, "Real model")); assertEquals("", h.<NativeAgentConfigController>get("agentConfigPreview").directoryError);
            assertEquals("new-scope", h.<NativeAgentConfigController>get("agentConfigPreview").directory.getString("scope"));
            assertEquals("codex", h.<String>get("backend"));
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void previewErrorsRetryReadOnlyAndUnknownCapabilitiesAndExistingTurnsFailClosed() throws Exception {
        for (String failure : new String[] {"http", "malformed", "current", "confirmed", "timeout"}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            NativeAgentModelMenu menu = previewAgent(h);
            if (failure.equals("timeout")) Shadows.shadowOf(android.os.Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(26));
            else {
                JSONObject invalid = candidate(); if (failure.equals("current")) invalid.getJSONArray("config_options").getJSONObject(0).put("current_value", "real-model");
                if (failure.equals("confirmed")) invalid = new JSONObject("{source:'confirmed',config_options:[]}");
                MainActivityGoalTest.ShadowClient.response = failure.equals("http") ? "{status:503,body:'{error:unavailable}'}"
                        : response(failure.equals("malformed") ? new JSONObject("{source:'candidate',config_options:[{}]}") : invalid);
                h.io.run();
            }
            assertEquals("codex", h.<String>get("backend")); assertFalse(hasRow(menu.catalog, "Real model"));
            row(menu.catalog, "Retry").performClick();
            MainActivityGoalTest.ShadowClient.response = response(candidate()); complete(h);
            assertTrue(hasRow(menu.catalog, "Real model")); assertEquals("codex", h.<String>get("backend"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call -> call.get(0).equals("GET")));
        }
        for (String denied : new String[] {"unknown", "string", "false", "disabled", "can_create"}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            if (denied.equals("can_create")) h.<JSONArray>get("projects").getJSONObject(0).put("can_create", false);
            h.<JSONArray>get("agents").put(new JSONObject("{backend:'acp:antigravity',enabled:true,installed:true,capabilities:{config_catalog:true}}"));
            JSONObject agent = h.<JSONArray>get("agents").getJSONObject(1);
            if (denied.equals("unknown")) agent.remove("capabilities");
            if (denied.equals("string")) agent.getJSONObject("capabilities").put("config_catalog", "true");
            if (denied.equals("false")) agent.getJSONObject("capabilities").put("config_catalog", false);
            if (denied.equals("disabled")) agent.put("enabled", false);
            h.call("showModelMenu"); NativeAgentModelMenu menu = h.get("modelMenu");
            menu.agentRail.findViewWithTag("agent-tab:acp:antigravity").performClick();
            assertTrue(denied, h.io.jobs.isEmpty()); assertEquals("codex", h.<String>get("backend"));
            assertNull(denied, h.get("agentConfigPreviewMenu"));
            assertFalse(hasRow(menu.catalog, "Retry"));
            if (denied.equals("can_create")) {
                row(menu.catalog, "Agent default").performClick();
                assertEquals("codex", h.<String>get("backend"));
                assertTrue(menu.agentRail.findViewWithTag("agent-tab:codex").isSelected());
            }
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void candidatePrefetchAndMenuSelectionsStayLocalUntilFirstSendWithFalse() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            catalogAgent(h, true);
            assertEquals(1, h.io.jobs.size()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            MainActivityGoalTest.ShadowClient.response = response(candidate()); h.io.run();
            assertEquals(List.of("GET", "/api/agents/config?project_id=project-one&backend=acp%3Aantigravity"), MainActivityGoalTest.ShadowClient.calls.get(0).subList(0, 2));
            selectCandidate(h);
            assertTrue(h.io.jobs.isEmpty()); assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
            assertNull(h.<JSONObject>get("chat"));
            JSONObject directory = agentConfig(h).directory; assertTrue(directory.getJSONArray("config_options").getJSONObject(0).isNull("current_value"));
            h.<View>get("modelButton").performClick(); h.<View>get("modelButton").performClick(); h.<View>get("modelButton").performClick();
            assertTrue(h.io.jobs.isEmpty());
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try {
                    if (call.get(1).equals("/api/agents/config?project_id=project-one&backend=acp%3Aantigravity&chat_id=created")) return response(new JSONObject("{source:'unavailable',config_options:[]}"));
                    return response(h.chat("created").put("project_id", "project-one").put("backend", "acp:antigravity"));
                } catch (Exception error) { throw new AssertionError(error); }
            };
            h.send("First actual send"); complete(h);
            JSONObject creation = new JSONObject(MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(0).equals("POST") && call.get(1).equals("/api/chats")).findFirst().orElseThrow().get(2));
            assertFalse(creation.has("config_options"));
            JSONObject message = new JSONObject(MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/messages")).findFirst().orElseThrow().get(2));
            assertEquals("real-model", message.getJSONObject("config_options").getString("actual/model"));
            assertFalse(message.getJSONObject("config_options").getBoolean("actual/thought"));
            assertFalse(message.has("model")); assertFalse(message.has("permission_mode"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/agent")));
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void oldServerAndUnavailableCatalogAllowDefaultSendWithoutPrepare() throws Exception {
        for (boolean modern : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            catalogAgent(h, modern);
            if (modern) { MainActivityGoalTest.ShadowClient.response = response(new JSONObject("{source:'unavailable',config_options:[]}")); h.io.run(); }
            h.<View>get("modelButton").performClick(); NativeAgentConfigMenu menu = h.get("agentConfigModelMenu");
            assertTrue(views(menu, android.widget.TextView.class).stream().anyMatch(view -> view.getText().toString().equals("Configuration not discovered yet")));
            assertFalse(views(menu, android.widget.TextView.class).stream().anyMatch(view -> view.getText().toString().equals("Permissions are managed by the agent")));
            assertTrue(h.io.jobs.isEmpty());
            MainActivityGoalTest.ShadowClient.response = response(NativeChatState.copy(h.get("chat"))); h.send("Default is allowed"); complete(h);
            JSONObject message = new JSONObject(MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/messages")).findFirst().orElseThrow().get(2));
            assertFalse(message.has("config_options")); assertFalse(message.has("permission_mode"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).equals("/api/chats") || call.get(1).endsWith("/agent")));
            assertEquals(modern ? 1 : 0, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(0).equals("GET") && call.get(1).startsWith("/api/agents/config")).count());
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void directoryRepliesAndChoicesAreFencedBySelectionAndProviderVersion() throws Exception {
        for (String change : new String[] {"selectionEpoch", "projectID", "backend", "account", "version", "server"}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            catalogAgent(h, true); MainActivityGoalTest.ShadowClient.response = response(candidate());
            h.io.jobs.remove(0).run();
            if (change.equals("selectionEpoch")) h.set(change, h.<Integer>get(change) + 1);
            else if (change.equals("projectID")) h.set(change, "other-project");
            else if (change.equals("backend")) h.set(change, "acp:other");
            else if (change.equals("account")) h.<JSONObject>get("user").put("id", "other-owner");
            else if (change.equals("version")) h.<JSONArray>get("agents").getJSONObject(0).put("version", "two");
            else h.<ServerProfiles>get("serverProfiles").selected = "other-server";
            Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            assertNull(agentConfig(h).directory);
        }
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            catalogAgent(h, true); MainActivityGoalTest.ShadowClient.response = response(candidate()); h.io.run(); selectCandidate(h);
            JSONObject before = choices(h); assertEquals(2, before.length());
            h.<JSONArray>get("agents").getJSONObject(0).put("version", "two");
            JSONObject next = choices(h); assertEquals(0, next.length());
            h.composer().input.setText("Keep after settings changed"); h.call("updateComposer");
            MainActivityGoalTest.ShadowClient.response = response(candidate()); h.io.run();
            assertEquals("Keep after settings changed", h.composer().input.getText().toString());
            assertFalse(agentConfig(h).stale());
            h.call("showModelMenu"); assertTrue(row(h.<NativeAgentModelMenu>get("modelMenu").catalog, "Agent default").isSelected());
            assertFalse(hasRow(h.get("modelMenu"), "Clear selection"));
            h.<JSONArray>get("agents").getJSONObject(0).put("version", "one"); h.call("updateComposer"); h.io.run();
            assertEquals(0, choices(h).length());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call -> call.get(0).equals("GET")));
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void directoryAndProviderRevisionsExpireChoicesWithoutResurrectingThem() throws Exception {
        for (String change : List.of("directory_revision", "config_revision", "native_history", "workspace")) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.<JSONObject>get("chat").put("native_history", new JSONObject("{source_id:'source'}"));
            NativeFileModel files = new NativeFileModel("project-one", "chat-one");
            files.receiveWorkspace(new JSONObject("{path:'/execution/one',available:true}"));
            h.set("fileState", files);
            catalogAgent(h,true);
            MainActivityGoalTest.ShadowClient.response=response(candidate().put("scope","one"));
            h.io.run();
            selectCandidate(h);
            JSONObject metadata=change.equals("directory_revision")?h.<JSONArray>get("projects").getJSONObject(0):change.equals("config_revision")?h.<JSONArray>get("agents").getJSONObject(0):change.equals("native_history")?h.<JSONObject>get("chat").getJSONObject("native_history"):files.latestWorkspace;
            String field=change.equals("native_history")?"source_id":change.equals("workspace")?"path":change;
            Object previous=metadata.opt(field);
            metadata.put(field,"changed");
            h.call("updateComposer");
            assertFalse(agentConfig(h).stale());
            assertEquals(0,choices(h).length());
            MainActivityGoalTest.ShadowClient.response=response(candidate().put("scope","two"));
            h.io.run();
            if(previous==null)metadata.remove(field);
            else metadata.put(field,previous);
            h.call("updateComposer");
            MainActivityGoalTest.ShadowClient.response=response(candidate().put("scope","one"));
            h.io.run();
            assertEquals(change,0,choices(h).length());
            assertTrue(h.io.jobs.isEmpty());
            }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void manualFileBrowsingDoesNotChangeAgentExecutionScopeAndUnloadedCatalogDoesNotDeleteChoices() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            NativeFileModel files = new NativeFileModel("project-one", "chat-one");
            files.receiveWorkspace(new JSONObject("{path:'/execution/current',available:true,workspaces:[{path:'/execution/current',available:true},{path:'/browse/other',available:true}]}"));
            h.set("fileState", files);
            h.<JSONObject>get("chat").put("native_history", new JSONObject("{source_id:'stable-source',version:'body-one'}"));
            catalogAgent(h, true);
            MainActivityGoalTest.ShadowClient.response = response(candidate().put("scope", "stable-safe-scope")); h.io.run(); selectCandidate(h);
            h.<JSONObject>get("chat").getJSONObject("native_history").put("version", "body-two");
            assertTrue(files.selectWorkspace("/browse/other")); h.call("updateComposer");
            assertEquals(2, choices(h).length()); assertTrue(h.io.jobs.isEmpty());
            agentConfig(h).directory = null; agentConfig(h).directoryScope = null; h.call("updateComposer");
            assertEquals(2, choices(h).length()); assertFalse(agentConfig(h).stale());
            MainActivityGoalTest.ShadowClient.response = response(candidate().put("scope", "stable-safe-scope")); h.io.run();
            assertEquals(2, choices(h).length()); assertEquals(2, MainActivityGoalTest.ShadowClient.calls.size()); assertTrue(h.io.jobs.isEmpty());
        }
    }

    private JSONObject connectedModelState(String value) throws Exception {
        JSONObject state = new JSONObject("{status:'ready',connected:true,capabilities:{config:true},config_options:[{id:'actual/model',name:'Agent model',category:'model',type:'select',current_value:'confirmed',options:[{value:'confirmed',name:'Confirmed model'},{value:'other',name:'Other model'}]}]}");
        state.getJSONArray("config_options").getJSONObject(0).put("current_value", value); return state;
    }
    private void saveOtherModel(MainActivityGoalTest.Harness h) {
        NativePopover old = h.get("modelPopover"); if (old != null) old.dismiss();
        h.call("showModelMenu"); row(h.get("modelMenu"), "Other model").performClick();
        assertTrue(agentConfig(h).saving(NativeAgentConfig.Partition.MODEL));
        assertFalse(agentConfig(h).saving(NativeAgentConfig.Partition.PERMISSION));
        assertTrue(h.<View>get("modelButton").isEnabled());
        assertTrue(h.<View>get("permissionButton").isEnabled());
        assertEquals("Other model", h.<NativeUi.ChoiceButton>get("modelButton").label.getText().toString());
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void connectionLoginAndSelectionHandoffsReleaseSavingAndOldRepliesCannotReleaseNewSave() throws Exception {
        for (String change : new String[] {"network", "server", "account", "selection", "streams"}) for (boolean posted : new boolean[] {false, true}) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                h.<JSONObject>get("chat").put("agent_state", connectedModelState("confirmed")); catalogAgent(h, false);
                saveOtherModel(h); Runnable old = h.io.jobs.remove(0);
                MainActivityGoalTest.ShadowClient.response = response(connectedModelState("other"));
                if (posted) old.run();
                if (change.equals("network")) {
                    h.call("beginNetworkHandoff");
                    assertNull(agentConfig(h).save);
                    h.set("client", new spoolnet.Client("unused", "https://fixture.invalid")); h.set("busy", false); h.set("connected", true);
                } else if (change.equals("server")) {
                    h.set("generation", h.<Integer>get("generation") + 1);
                    h.<ServerProfiles>get("serverProfiles").selected = "another-server";
                } else if (change.equals("account")) {
                    h.set("authEpoch", h.<Integer>get("authEpoch") + 1); h.<JSONObject>get("user").put("id", "bob");
                } else if (change.equals("streams")) {
                    h.call("stopStreams"); assertNull(agentConfig(h).save);
                } else {
                    h.set("selectionEpoch", h.<Integer>get("selectionEpoch") + 1);
                    h.set("chatID", "chat-two"); h.<JSONObject>get("chat").put("id", "chat-two");
                }
                h.call("updateComposer");
                assertFalse(change, agentConfig(h).saving());
                assertTrue(change, h.<View>get("modelButton").isEnabled()); assertTrue(change, h.<View>get("permissionButton").isEnabled());
                h.composer().input.setText("Keep new session message"); saveOtherModel(h);
                if (!posted) old.run();
                Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
                assertTrue(change, agentConfig(h).saving(NativeAgentConfig.Partition.MODEL));
                assertTrue(change, h.<View>get("modelButton").isEnabled()); assertTrue(change, h.<View>get("permissionButton").isEnabled());
                assertEquals("confirmed", h.<JSONObject>get("chat").getJSONObject("agent_state").getJSONArray("config_options").getJSONObject(0).getString("current_value"));
                assertEquals("Keep new session message", h.composer().input.getText().toString());
                MainActivityGoalTest.ShadowClient.response = response(connectedModelState("other")); h.io.run();
                assertFalse(agentConfig(h).saving());
                assertTrue(h.<View>get("modelButton").isEnabled()); assertTrue(h.<View>get("permissionButton").isEnabled());
                assertEquals("other", h.<JSONObject>get("chat").getJSONObject("agent_state").getJSONArray("config_options").getJSONObject(0).getString("current_value"));
                assertEquals(posted || change.equals("selection") || change.equals("streams") ? 2 : 1, MainActivityGoalTest.ShadowClient.calls.size());
            }
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void firstCatalogFingerprintKeepsSavingButKnownFingerprintChangesFenceItsReply() throws Exception {
        for (boolean known : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.<JSONObject>get("chat").put("agent_state", connectedModelState("confirmed")); catalogAgent(h, true);
            if (known) { MainActivityGoalTest.ShadowClient.response = response(candidate().put("scope", "safe-one")); h.io.run(); }
            saveOtherModel(h);
            if (known) agentConfig(h).loadDirectory();
            Runnable catalog = h.io.jobs.remove(known ? 1 : 0);
            MainActivityGoalTest.ShadowClient.response = response(candidate().put("scope", known ? "safe-two" : "safe-one"));
            catalog.run(); Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            assertEquals(!known, agentConfig(h).saving());
            MainActivityGoalTest.ShadowClient.response = response(connectedModelState("other")); h.io.run();
            assertEquals(known ? "confirmed" : "other", h.<JSONObject>get("chat").getJSONObject("agent_state").getJSONArray("config_options").getJSONObject(0).getString("current_value"));
            assertFalse(agentConfig(h).saving());
            assertTrue(h.<View>get("modelButton").isEnabled()); assertTrue(h.<View>get("permissionButton").isEnabled());
            assertEquals(known ? 3 : 2, MainActivityGoalTest.ShadowClient.calls.size());
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void nativeHistoryBodyRevisionDoesNotCancelAnInFlightConfigSave() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.<JSONObject>get("chat").put("agent_state", connectedModelState("confirmed"))
                    .put("native_history", new JSONObject("{source_id:'stable-source',version:'body-one'}"));
            catalogAgent(h, false); saveOtherModel(h);
            h.<JSONObject>get("chat").getJSONObject("native_history").put("version", "body-two"); h.call("updateComposer");
            assertTrue(agentConfig(h).saving(NativeAgentConfig.Partition.MODEL));
            assertTrue(h.<View>get("permissionButton").isEnabled());
            MainActivityGoalTest.ShadowClient.response = response(connectedModelState("other")); h.io.run();
            assertEquals("other", h.<JSONObject>get("chat").getJSONObject("agent_state").getJSONArray("config_options").getJSONObject(0).getString("current_value"));
            assertFalse(agentConfig(h).saving());
            assertTrue(h.<View>get("modelButton").isEnabled()); assertTrue(h.<View>get("permissionButton").isEnabled());
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void confirmedChatValuesOverrideCandidatesAndFailureRetainsConfirmedValuesAndMessage() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject state = new JSONObject("{status:'ready',connected:true,capabilities:{config:true},config_options:[{id:'actual/model',name:'Agent model',category:'model',type:'select',current_value:'confirmed',options:[{value:'confirmed',name:'Confirmed model'},{value:'other',name:'Other model'}]}]}");
            h.<JSONObject>get("chat").put("agent_state", state);
            catalogAgent(h, true); MainActivityGoalTest.ShadowClient.response = response(candidate()); h.io.run();
            h.composer().input.setText("Keep this message"); h.<View>get("modelButton").performClick();
            NativeAgentConfigMenu menu = h.get("agentConfigModelMenu"); assertFalse(hasRow(menu, "Agent model"));
            assertTrue(row(menu, "Confirmed model").isSelected()); row(menu, "Other model").performClick();
            MainActivityGoalTest.ShadowClient.response = new JSONObject().put("status", 409).put("body", "{error:'Cannot apply choice'}").toString(); h.io.run();
            assertEquals("confirmed", h.<JSONObject>get("chat").getJSONObject("agent_state").getJSONArray("config_options").getJSONObject(0).getString("current_value"));
            assertEquals("Keep this message", h.composer().input.getText().toString());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/agent")));
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void disconnectedConfirmedSettingsShowPendingDraftWithoutPreparing() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject state = new JSONObject("{status:'ready',connected:false,capabilities:{config:true},config_options:[{id:'actual/model',name:'Agent model',category:'model',type:'select',current_value:'confirmed',options:[{value:'confirmed',name:'Confirmed model'},{value:'real-model',name:'Real model'}]},{id:'actual/thought',name:'Thinking',category:'thought_level',type:'boolean',current_value:true}]}");
            h.<JSONObject>get("chat").put("agent_state", state); catalogAgent(h, true);
            MainActivityGoalTest.ShadowClient.response = response(new JSONObject().put("source", "confirmed").put("config_options", state.getJSONArray("config_options"))); h.io.run(); selectCandidate(h);
            h.call("showModelMenu"); assertFalse(hasRow(h.<NativeAgentModelMenu>get("modelMenu").catalog, "Clear selection"));
            assertFalse(hasRow(h.<NativeAgentModelMenu>get("modelMenu").catalog, "Agent default"));
            assertNull(h.<NativeAgentConfigMenu>get("agentConfigModelMenu").findViewWithTag("config:actual/thought:default"));
            assertEquals("confirmed", state.getJSONArray("config_options").getJSONObject(0).getString("current_value"));
            assertTrue(state.getJSONArray("config_options").getJSONObject(1).getBoolean("current_value"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(0).equals("POST"))); assertTrue(h.io.jobs.isEmpty());
            NativeAgentConfigMenu menu = h.get("agentConfigModelMenu");
            List<android.widget.TextView> labels = views(menu, android.widget.TextView.class);
            assertFalse(labels.stream().anyMatch(view -> view.getText().toString().equals("Settings draft")));
            assertEquals("Confirmed: Confirmed model", row(menu, "Real model").getTooltipText());
            assertEquals("Confirmed: On", row(menu, "Off").getTooltipText());
            assertFalse(labels.stream().anyMatch(view -> view.getText().toString().contains("Confirmed:")));
            assertTrue(row(menu, "Off").isSelected());
            assertEquals("Real model", NativeAgentConfig.label(new NativeUi(RuntimeEnvironment.getApplication(), false, "en"), "acp:antigravity", NativeAgentConfig.Partition.MODEL, state, candidate(), choices(h)));
            MainActivityGoalTest.ShadowClient.response = response(NativeChatState.copy(h.get("chat"))); h.send("Apply pending settings"); complete(h);
            JSONObject message = new JSONObject(MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/messages")).findFirst().orElseThrow().get(2));
            assertEquals("real-model", message.getJSONObject("config_options").getString("actual/model")); assertFalse(message.getJSONObject("config_options").getBoolean("actual/thought"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/agent")));
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void realDefaultKeepsThinkingDraftAndSubmitsOriginalAgentValueWithoutDuplicateRows() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject state = new JSONObject("{status:'ready',connected:false,capabilities:{config:true},config_options:[{id:'actual/model',name:'Agent model',category:'model',type:'select',current_value:'confirmed',options:[{value:'confirmed',name:'Confirmed model'},{value:'real-model',name:'Real model'}]},{id:'actual/thought',name:'Thinking',category:'thought_level',type:'boolean',current_value:true},{id:'mode',name:'Execution choice',type:'select',current_value:'base-wire',options:[{value:'base-wire',name:'Default'},{value:'plan',name:'Plan'}]}]}");
            h.<JSONObject>get("chat").put("agent_state", state); catalogAgent(h, false); selectCandidate(h);
            NativeAgentConfigMenu menu = permissions(h); row(menu, "Plan").performClick();
            menu = permissions(h);
            assertFalse(hasRow(menu, "Agent default")); assertFalse(texts(menu).contains("Settings draft"));
            assertEquals(1, views(menu, android.widget.TextView.class).stream().filter(view -> view.getText().toString().equals("Default")).count());
            row(menu, "Default").performClick();
            assertFalse(choices(h).has("mode"));
            assertEquals("real-model", choices(h).getString("actual/model")); assertFalse(choices(h).getBoolean("actual/thought"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty()); assertTrue(h.io.jobs.isEmpty());
            state.put("connected", true); h.call("updateComposer");
            menu = permissions(h); row(menu, "Default").performClick();
            MainActivityGoalTest.ShadowClient.response = response(state); h.io.run();
            JSONObject payload = new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(0).get(2)).getJSONObject("config_options");
            assertEquals(1, payload.length()); assertEquals("base-wire", payload.getString("mode"));
            assertEquals(2, choices(h).length()); assertFalse(choices(h).getBoolean("actual/thought"));
            assertFalse(h.<NativePopover>get("agentConfigPermissionPopover").isShowing());
        }
    }

    private JSONObject mixedCandidate() throws Exception {
        JSONObject directory = candidate();
        directory.getJSONArray("config_options")
                .put(new JSONObject("{id:'mode',name:'Execution choice',category:'other',type:'select',current_value:null,options:[{value:'default',name:'Default execution'},{value:'plan',name:'Plan execution'}]}"))
                .put(new JSONObject("{id:'actual/permission',name:'Agent approval',category:'permissions',type:'boolean',current_value:null}"))
                .put(new JSONObject("{id:'custom',name:'Plan permissions',category:'custom',type:'select',current_value:null,options:[{value:'plan',name:'Plan'}]}"));
        return directory;
    }
    private JSONObject choices(MainActivityGoalTest.Harness h) {
        return agentConfig(h).choices();
    }
    private NativeAgentConfigMenu permissions(MainActivityGoalTest.Harness h) {
        NativePopover popup = h.get("agentConfigPermissionPopover"); if (popup != null && popup.isShowing()) popup.dismiss();
        h.<View>get("permissionButton").performClick(); return h.get("agentConfigPermissionMenu");
    }
    private void selectPermissions(MainActivityGoalTest.Harness h) {
        NativeAgentConfigMenu menu = permissions(h);
        row(menu, "Plan execution").performClick();
        assertFalse(h.<NativePopover>get("agentConfigPermissionPopover").isShowing());
        menu = permissions(h); row(menu, "Off").performClick();
        assertFalse(h.<NativePopover>get("agentConfigPermissionPopover").isShowing());
    }

    @Test public void modelSummaryIncludesAgentThinkingChoiceAndConfirmedFallback() throws Exception {
        NativeUi ui = new NativeUi(RuntimeEnvironment.getApplication(), false, "en");
        for (String backend : List.of("acp:antigravity", "acp:other")) {
            JSONObject model = new JSONObject("{id:'model',name:'Model',type:'select',current_value:'alpha',options:[{value:'alpha',name:'Alpha'}]}");
            JSONObject thinking = new JSONObject("{id:'thought_level',name:'Thinking',type:'select',current_value:'low',options:[{value:'low',name:'Quick'},{value:'high',name:'Deep'}]}");
            if (!backend.equals("acp:antigravity")) {
                model.put("category", "model"); thinking.put("category", "thought_level");
            }
            JSONArray options = new JSONArray().put(model).put(thinking);
            JSONObject directory = new JSONObject().put("source", "confirmed").put("config_options", options);
            assertEquals("Alpha · Quick", NativeAgentConfig.modelSummary(ui, backend, null, directory, new JSONObject()));
            assertEquals("Alpha · Deep", NativeAgentConfig.modelSummary(ui, backend, null, directory, new JSONObject("{thought_level:'high'}")));
            assertEquals("Alpha · Quick", NativeAgentConfig.modelSummary(ui, backend, null, directory, new JSONObject("{thought_level:'removed'}")));
            directory.put("source", "candidate"); model.put("current_value", JSONObject.NULL); thinking.put("current_value", JSONObject.NULL);
            assertEquals("Alpha · Deep", NativeAgentConfig.modelSummary(ui, backend, null, directory, new JSONObject("{model:'alpha',thought_level:'high'}")));
            options.remove(1);
            assertEquals("Alpha", NativeAgentConfig.modelSummary(ui, backend, null, directory, new JSONObject("{model:'alpha',thought_level:'high'}")));
        }
    }

    @Test public void realCategoryHasPriorityAndOnlyExactAgyIDsFallbackWithoutGuessing() throws Exception {
        for (String backend : new String[] {"acp:antigravity", "acp:other"}) {
            for (String id : new String[] {"model", "thought_level", "mode", "mode/other", "speed"}) {
                JSONObject option = new JSONObject().put("id", id).put("name", "Permissions plan").put("description", "approval mode")
                        .put("type", "select").put("options", new JSONArray("[{value:'plan'}]"));
                boolean fallback = backend.equals("acp:antigravity") && List.of("model", "thought_level", "mode").contains(id);
                assertEquals(fallback ? id : "", NativeAgentConfig.category(backend, option));
                option.put("category", "other"); assertEquals(fallback ? id : "other", NativeAgentConfig.category(backend, option));
                option.put("category", "speed"); assertEquals(NativeAgentConfig.Partition.MODEL, NativeAgentConfig.partition(backend, option));
                option.put("category", "permissions"); assertEquals(NativeAgentConfig.Partition.PERMISSION, NativeAgentConfig.partition(backend, option));
                option.put("category", "custom"); assertEquals("custom", NativeAgentConfig.category(backend, option));
                assertEquals(NativeAgentConfig.Partition.MODEL, NativeAgentConfig.partition(backend, option));
            }
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void independentMenusShareCandidateChoicesAndDefaultsPreserveOtherPartitionWithFalse() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            catalogAgent(h, true); MainActivityGoalTest.ShadowClient.response = response(mixedCandidate()); h.io.run();
            selectCandidate(h); NativeAgentConfigMenu modelMenu = h.get("agentConfigModelMenu");
            assertFalse(hasRow(modelMenu, "Execution choice")); assertFalse(hasRow(modelMenu, "Agent approval"));
            assertTrue(texts(modelMenu).contains("Plan permissions")); assertTrue(hasRow(modelMenu, "Plan"));
            selectPermissions(h); NativeAgentConfigMenu permissionMenu = h.get("agentConfigPermissionMenu");
            assertNotSame(modelMenu, permissionMenu); assertSame(modelMenu, h.get("agentConfigModelMenu"));
            assertFalse(hasRow(permissionMenu, "Agent model")); assertFalse(hasRow(permissionMenu, "Plan permissions"));
            assertEquals(4, choices(h).length()); assertFalse(choices(h).getBoolean("actual/permission"));
            assertEquals("Real model · Off", h.<NativeUi.ChoiceButton>get("modelButton").label.getText().toString());
            assertEquals("Off", h.<NativeUi.ChoiceButton>get("permissionButton").label.getText().toString());
            permissionMenu = permissions(h); permissionMenu.findViewWithTag("config:mode:default").performClick();
            assertEquals("default", choices(h).getString("mode")); assertFalse(choices(h).getBoolean("actual/permission"));
            assertFalse(hasRow(permissionMenu, "Agent default")); assertFalse(texts(permissionMenu).contains("Settings draft"));
            assertEquals("real-model", choices(h).getString("actual/model"));
            h.<View>get("modelButton").performClick(); modelMenu = h.get("agentConfigModelMenu");
            modelMenu.modelChoicesHost.findViewWithTag("config:actual/model:default").performClick();
            assertFalse(choices(h).has("actual/model")); assertFalse(choices(h).getBoolean("actual/permission"));
            selectCandidate(h); selectPermissions(h);
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size()); assertTrue(h.io.jobs.isEmpty()); assertNull(h.get("chat"));
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try {
                    if (call.get(0).equals("GET")) return response(new JSONObject("{source:'unavailable',config_options:[]}"));
                    return response(h.chat("created").put("backend", "acp:antigravity").put("project_id", "project-one"));
                } catch (Exception error) { throw new AssertionError(error); }
            };
            h.send("Both partitions on first message"); complete(h);
            JSONObject creation = new JSONObject(MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).equals("/api/chats")).findFirst().orElseThrow().get(2));
            assertFalse(creation.has("config_options"));
            JSONObject payload = new JSONObject(MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/messages")).findFirst().orElseThrow().get(2));
            assertEquals(4, payload.getJSONObject("config_options").length());
            assertEquals("plan", payload.getJSONObject("config_options").getString("mode"));
            assertFalse(payload.getJSONObject("config_options").getBoolean("actual/permission"));
            assertFalse(payload.has("permission_mode"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/agent")));
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void disconnectedRealChoicesAndConnectedSaveKeepOtherPendingIDs() throws Exception {
        for (boolean saveModel : new boolean[] {true, false}) for (boolean fail : new boolean[] {false, true}) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                JSONObject state = new JSONObject("{status:'ready',connected:false,capabilities:{config:true},config_options:[{id:'actual/model',name:'Agent model',category:'model',type:'select',current_value:'confirmed',options:[{value:'confirmed',name:'Confirmed model'},{value:'real-model',name:'Real model'}]},{id:'actual/thought',name:'Thinking',category:'thought_level',type:'boolean',current_value:true},{id:'mode',name:'Execution choice',type:'select',current_value:'default',options:[{value:'default',name:'Default execution'},{value:'plan',name:'Plan execution'}]},{id:'actual/permission',name:'Agent approval',category:'permissions',type:'boolean',current_value:true}]}");
                h.<JSONObject>get("chat").put("agent_state", state); catalogAgent(h, false);
                selectCandidate(h); selectPermissions(h); assertEquals(4, choices(h).length()); assertTrue(h.io.jobs.isEmpty());
                NativeAgentConfigMenu permissionMenu = h.get("agentConfigPermissionMenu");
                assertEquals("Confirmed: Default execution", row(permissionMenu, "Plan execution").getTooltipText());
                assertFalse(views(permissionMenu, android.widget.TextView.class).stream().anyMatch(view -> view.getText().toString().contains("Confirmed:")));
                assertFalse(hasRow(permissionMenu, "Agent default")); assertFalse(texts(permissionMenu).contains("Settings draft"));
                row(permissionMenu, "Default execution").performClick();
                assertEquals(3, choices(h).length()); assertFalse(choices(h).has("mode"));
                assertEquals("real-model", choices(h).getString("actual/model")); assertFalse(choices(h).getBoolean("actual/thought"));
                selectPermissions(h); h.<View>get("modelButton").performClick();
                NativeAgentConfigMenu modelMenu = h.get("agentConfigModelMenu");
                assertNull(modelMenu.modelChoicesHost.findViewWithTag("config:actual/model:default")); assertFalse(texts(modelMenu).contains("Settings draft"));
                row(modelMenu, "Confirmed model").performClick(); row(modelMenu, "On").performClick();
                assertEquals(2, choices(h).length()); assertEquals("plan", choices(h).getString("mode"));
                assertFalse(choices(h).has("actual/model")); assertFalse(choices(h).has("actual/thought"));
                selectCandidate(h); state.put("connected", true); h.call("updateComposer");
                h.composer().input.setText("Keep pending and message");
                if (saveModel) {
                    h.<View>get("modelButton").performClick(); row(h.get("modelMenu"), "Real model").performClick();
                } else {
                    NativeAgentConfigMenu menu = permissions(h); row(menu, "Off").performClick();
                    assertTrue(texts(menu).contains("Saving…"));
                }
                assertTrue(agentConfig(h).saving(saveModel ? NativeAgentConfig.Partition.MODEL : NativeAgentConfig.Partition.PERMISSION));
                assertTrue(h.<View>get("modelButton").isEnabled());
                assertEquals(saveModel, h.<View>get("permissionButton").isEnabled());
                MainActivityGoalTest.ShadowClient.response = fail ? new JSONObject().put("status", 409).put("body", "{error:'Cannot apply'}").toString() : response(state);
                h.io.run();
                JSONObject submitted = new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(0).get(2)).getJSONObject("config_options");
                assertEquals(1, submitted.length()); assertTrue(submitted.has(saveModel ? "actual/model" : "actual/permission"));
                assertEquals(fail ? 4 : 3, choices(h).length());
                assertEquals(fail, choices(h).has(saveModel ? "actual/model" : "actual/permission"));
                assertEquals("plan", choices(h).getString("mode")); assertFalse(choices(h).getBoolean("actual/thought"));
                if (saveModel) assertFalse(choices(h).getBoolean("actual/permission")); else assertEquals("real-model", choices(h).getString("actual/model"));
                assertEquals("Keep pending and message", h.composer().input.getText().toString());
                assertEquals("confirmed", state.getJSONArray("config_options").getJSONObject(0).getString("current_value"));
                assertTrue(h.<View>get("permissionButton").isEnabled()); assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
            }
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void expiredMenusNeedNoRecoveryActionToSendDefaults() throws Exception {
        for(boolean permission:new boolean[]{false,true}) try(MainActivityGoalTest.Harness h=new MainActivityGoalTest.Harness(true)){
            catalogAgent(h,true);
            MainActivityGoalTest.ShadowClient.response=response(mixedCandidate());
            h.io.run();
            if(permission)selectPermissions(h);
            else selectCandidate(h);
            h.<JSONArray>get("agents").getJSONObject(0).put("version","two");
            h.call("updateComposer");
            MainActivityGoalTest.ShadowClient.response=response(new JSONObject("{source:'unavailable',config_options:[]}"));
            h.io.run();
            assertFalse(agentConfig(h).stale());
            assertEquals(0,choices(h).length());
            assertFalse(hasRow(permissions(h),"Clear selection"));
            h.call("showModelMenu");
            assertTrue(hasRow(h.get("modelMenu"),"Agent default"));
            MainActivityGoalTest.ShadowClient.response=response(NativeChatState.copy(h.get("chat")));
            h.send("Default without recovery");
            complete(h);
            JSONObject body=new JSONObject(MainActivityGoalTest.ShadowClient.calls.stream().filter(call->call.get(1).endsWith("/messages")).findFirst().orElseThrow().get(2));
            assertFalse(body.has("config_options"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call->call.get(1).endsWith("/agent/config")));
            }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void realPermissionDefaultPreservesOtherChoicesAndRestoresFocus() throws Exception {
        try(MainActivityGoalTest.Harness h=new MainActivityGoalTest.Harness(false)){
            catalogAgent(h,true);
            MainActivityGoalTest.ShadowClient.response=response(mixedCandidate());
            h.io.run();
            selectCandidate(h);
            selectPermissions(h);
            NativeAgentConfigMenu menu=permissions(h);
            assertFalse(hasRow(menu,"Clear selection"));
            View anchor=h.get("permissionButton");
            anchor.setFocusableInTouchMode(true);
            row(menu,"Default execution").performClick();
            assertFalse(h.<NativePopover>get("agentConfigPermissionPopover").isShowing());
            assertTrue(anchor.hasFocus());
            assertEquals("default",choices(h).getString("mode"));
            assertFalse(choices(h).getBoolean("actual/permission"));
            assertEquals("real-model",choices(h).getString("actual/model"));
            assertFalse(choices(h).getBoolean("actual/thought"));
            assertTrue(h.io.jobs.isEmpty());
            }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void confirmedMenusExposeOnlyRealProviderValues() throws Exception {
        try(MainActivityGoalTest.Harness h=new MainActivityGoalTest.Harness(true)){
            JSONObject state=connectedModelState("confirmed").put("connected",false);
            state.getJSONArray("config_options").getJSONObject(0).getJSONArray("options").put(new JSONObject("{value:'real-model',name:'Real model'}"));
            state.getJSONArray("config_options").put(new JSONObject("{id:'actual/thought',name:'Thinking',category:'thought_level',type:'boolean',current_value:true}"));
            h.<JSONObject>get("chat").put("agent_state",state);
            catalogAgent(h,false);
            selectCandidate(h);
            NativeAgentConfigMenu menu=h.get("agentConfigModelMenu");
            assertNull(menu.modelChoicesHost.findViewWithTag("config:actual/model:default"));
            assertNull(menu.findViewWithTag("config:actual/thought:default"));
            assertFalse(hasRow(menu,"Clear selection"));
            row(menu,"Confirmed model").performClick();
            row(menu,"On").performClick();
            assertFalse(choices(h).has("actual/model"));
            assertFalse(choices(h).has("actual/thought"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void knownFingerprintChangesExpireBothPartitions() throws Exception {
        try(MainActivityGoalTest.Harness h=new MainActivityGoalTest.Harness(false)){
            catalogAgent(h,true);
            MainActivityGoalTest.ShadowClient.response=response(mixedCandidate().put("scope","one"));
            h.io.run();
            selectCandidate(h);
            selectPermissions(h);
            agentConfig(h).loadDirectory();
            MainActivityGoalTest.ShadowClient.response=response(mixedCandidate().put("scope","two"));
            h.io.run();
            assertEquals(0,choices(h).length());
            assertFalse(agentConfig(h).stale());
            assertFalse(hasRow(permissions(h),"Clear selection"));
            h.call("showModelMenu");
            assertTrue(hasRow(h.get("modelMenu"),"Agent default"));
            agentConfig(h).loadDirectory();
            MainActivityGoalTest.ShadowClient.response=response(mixedCandidate().put("scope","one"));
            h.io.run();
            assertEquals(0,choices(h).length());
            }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void modeOnlyDirectoryKeepsModelDefaultAndPermissionSummaryPrefersPendingMode() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject state = new JSONObject("{status:'ready',connected:false,capabilities:{config:true},config_options:[{id:'approval',name:'Approval',category:'permission',type:'select',current_value:'ask',options:[{value:'ask',name:'Confirmed approval'}]},{id:'mode',name:'Execution choice',type:'select',current_value:'default',options:[{value:'plan',name:'Plan execution'},{value:'default',name:'Default execution'}]}]}");
            h.<JSONObject>get("chat").put("agent_state", state); catalogAgent(h, false);
            h.<View>get("modelButton").performClick(); NativeAgentModelMenu modelMenu = h.get("modelMenu");
            assertTrue(row(modelMenu.catalog, "Agent default").isSelected()); assertFalse(hasRow(modelMenu, "Execution choice"));
            assertFalse(h.<NativeAgentConfigMenu>get("agentConfigModelMenu").hasConfigOptions());
            NativeAgentConfigMenu menu = permissions(h); row(menu, "Plan execution").performClick();
            assertEquals("Plan execution", h.<NativeUi.ChoiceButton>get("permissionButton").label.getText().toString());
            assertEquals("Agent default", h.<NativeUi.ChoiceButton>get("modelButton").label.getText().toString());
            assertEquals("default", state.getJSONArray("config_options").getJSONObject(1).getString("current_value"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty()); assertTrue(h.io.jobs.isEmpty());
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void partialConnectedCapabilitiesCannotConfigureEvenWithConfirmedDirectoryButCandidatesStayLocal() throws Exception {
        for (Object capabilities : new Object[] {null, JSONObject.NULL, new JSONObject(), new JSONObject("{config:false}")}) {
            for (String source : new String[] {"unavailable", "confirmed", "candidate"}) {
                try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                    JSONObject state = new JSONObject("{status:'ready',connected:true,config_options:[{id:'model',name:'Agent model',category:'model',type:'select',current_value:'one',options:[{value:'one',name:'One'},{value:'two',name:'Two'}]},{id:'mode',name:'Execution choice',category:'mode',type:'select',current_value:'default',options:[{value:'default',name:'Default execution'},{value:'plan',name:'Plan execution'}]}]}")
                            .put("capabilities", capabilities);
                    assertFalse(NativeAgentConfig.confirmed(state)); h.<JSONObject>get("chat").put("agent_state", state);
                    catalogAgent(h, true);
                    JSONArray options = source.equals("unavailable") ? new JSONArray() : new JSONArray(state.getJSONArray("config_options").toString());
                    if (source.equals("candidate")) for (int i = 0; i < options.length(); i++) options.getJSONObject(i).put("current_value", JSONObject.NULL);
                    JSONObject directory = new JSONObject().put("source", source).put("config_options", options);
                    MainActivityGoalTest.ShadowClient.response = response(directory); h.io.run();
                    h.composer().input.setText("Keep partial-state draft"); NativeAgentConfigMenu menu = permissions(h);
                    boolean candidate = source.equals("candidate") && !NativeAgentConfig.schemaKnown(state, null);
                    if (source.equals("unavailable") && !NativeAgentConfig.schemaKnown(state, null)) {
                        assertFalse(hasRow(menu, "Execution choice"));
                        assertTrue(views(menu, android.widget.TextView.class).stream().anyMatch(view -> view.getText().toString().equals("Configuration not discovered yet")));
                    } else {
                        assertFalse(hasRow(menu, "Execution choice")); View plan = row(menu, "Plan execution");
                        assertEquals(candidate, plan.isEnabled()); plan.performClick();
                        h.<View>get("modelButton").performClick(); NativeAgentConfigMenu model = h.get("agentConfigModelMenu");
                        assertFalse(hasRow(model, "Agent model")); View two = row(h.get("modelMenu"), "Two");
                        assertEquals(candidate, two.isEnabled()); two.performClick();
                    }
                    assertTrue(h.io.jobs.isEmpty()); assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
                    assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(0).equals("POST")));
                    assertEquals(candidate ? 2 : 0, choices(h).length());
                    if (candidate) { assertEquals("plan", choices(h).getString("mode")); assertEquals("two", choices(h).getString("model")); }
                    assertEquals("default", state.getJSONArray("config_options").getJSONObject(1).getString("current_value"));
                    assertEquals("Keep partial-state draft", h.composer().input.getText().toString()); assertEquals("chat-one", h.<String>get("chatID"));
                }
            }
        }
    }

    private JSONObject thinkingOption() throws Exception {
        return new JSONObject("{id:'actual/thought',name:'Depth',category:'thought_level',type:'select',current_value:'amber',options:[{name:'Gentle',value:'violet'},{name:'Balanced',value:'amber'},{name:'Deep',value:'teal'}]}");
    }
    private void layout(View view, int width) {
        view.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
        view.layout(0, 0, view.getMeasuredWidth(), view.getMeasuredHeight());
    }
    private boolean inside(View view, View ancestor) {
        for (android.view.ViewParent parent = view.getParent(); parent != null; parent = parent.getParent()) if (parent == ancestor) return true;
        return false;
    }
    private String texts(View view) {
        return views(view, android.widget.TextView.class).stream().map(text -> text.getText().toString()).collect(java.util.stream.Collectors.joining("\n"));
    }
    private void stepThinking(View root, int key) {
        NativeReasoningSlider slider = views(root, NativeReasoningSlider.class).get(0);
        assertTrue(slider.onKeyDown(key, new android.view.KeyEvent(android.view.KeyEvent.ACTION_DOWN, key)));
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void candidateThinkingDefaultPreservesOtherPartitions() throws Exception {
        try(MainActivityGoalTest.Harness h=new MainActivityGoalTest.Harness(false)){
            JSONObject directory=mixedCandidate();
            directory.getJSONArray("config_options").put(1,thinkingOption().put("current_value",JSONObject.NULL));
            catalogAgent(h,true);
            MainActivityGoalTest.ShadowClient.response=response(directory);
            h.io.run();
            h.call("showModelMenu");
            NativeAgentConfigMenu menu=h.get("agentConfigModelMenu");
            row(menu,"Real model").performClick();
            for(int i=0;i<3;i++)stepThinking(menu,android.view.KeyEvent.KEYCODE_DPAD_RIGHT);
            assertEquals("teal",choices(h).getString("actual/thought"));
            selectPermissions(h);
            h.call("showModelMenu"); menu = h.get("agentConfigModelMenu");
            for(int i=0;i<3;i++)stepThinking(menu,android.view.KeyEvent.KEYCODE_DPAD_LEFT);
            assertFalse(choices(h).has("actual/thought"));
            assertEquals(3,choices(h).length());
            assertEquals("real-model",choices(h).getString("actual/model"));
            assertFalse(choices(h).getBoolean("actual/permission"));
            assertEquals("plan",choices(h).getString("mode"));
            assertFalse(hasRow(menu,"Clear selection"));
            assertEquals(0,views(menu,NativeReasoningSlider.class).get(0).getProgress());
            assertTrue(h.io.jobs.isEmpty());
            }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void newAgyChatKeepsUnspecifiedThinkingOnSliderWithoutCreatingOrPreparing() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            catalogAgent(h, true);
            JSONObject directory = new JSONObject("{source:'candidate',config_options:["
                    + "{id:'model',name:'Model',type:'select',current_value:null,options:[{value:'gemini',name:'Gemini 4 Hydrogen'}]},"
                    + "{id:'thought_level',name:'Thinking Level',type:'select',current_value:null,options:[{value:'low',name:'Low'},{value:'medium',name:'Medium'},{value:'high',name:'High'},{value:'extra',name:'Extra'}]}]}");
            MainActivityGoalTest.ShadowClient.response = response(directory); h.io.run(); h.call("showModelMenu");
            NativeAgentModelMenu modelMenu = h.get("modelMenu"); row(modelMenu.catalog, "Gemini 4 Hydrogen").performClick();
            NativeAgentConfigMenu thinking = h.get("agentConfigModelMenu");
            NativeReasoningSlider slider = views(thinking, NativeReasoningSlider.class).get(0);
            assertEquals(4, slider.getMax()); assertEquals(0, slider.getProgress()); assertFalse(inside(slider, modelMenu.catalog));
            assertFalse(hasRow(thinking, "Low"));
            assertFalse(views(thinking, View.class).stream().anyMatch(view -> named(view, "Agent default")));
            assertEquals(1, choices(h).length()); assertEquals("gemini", choices(h).getString("model"));
            layout(modelMenu, 320);
            assertTrue(slider.requestFocus());
            for (int i = 0; i < 4; i++) {
                assertTrue(modelMenu.dispatchKeyEvent(new android.view.KeyEvent(android.view.KeyEvent.ACTION_DOWN, android.view.KeyEvent.KEYCODE_DPAD_RIGHT)));
                modelMenu.dispatchKeyEvent(new android.view.KeyEvent(android.view.KeyEvent.ACTION_UP, android.view.KeyEvent.KEYCODE_DPAD_RIGHT));
                assertSame(slider, views(thinking, NativeReasoningSlider.class).get(0)); assertTrue(slider.hasFocus());
                assertFalse(texts(thinking).contains("Saving…"));
                if (i == 0) assertEquals("low", choices(h).getString("thought_level"));
            }
            assertEquals("extra", choices(h).getString("thought_level"));
            for (int i = 0; i < 4; i++) {
                assertTrue(modelMenu.dispatchKeyEvent(new android.view.KeyEvent(android.view.KeyEvent.ACTION_DOWN, android.view.KeyEvent.KEYCODE_DPAD_LEFT)));
                modelMenu.dispatchKeyEvent(new android.view.KeyEvent(android.view.KeyEvent.ACTION_UP, android.view.KeyEvent.KEYCODE_DPAD_LEFT));
                assertSame(slider, views(thinking, NativeReasoningSlider.class).get(0)); assertTrue(slider.hasFocus());
            }
            assertEquals(1, choices(h).length()); assertEquals("gemini", choices(h).getString("model"));
            assertEquals(0, views(thinking, NativeReasoningSlider.class).get(0).getProgress());
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size()); assertTrue(h.io.jobs.isEmpty()); assertNull(h.get("chat"));
            assertTrue(directory.getJSONArray("config_options").getJSONObject(1).isNull("current_value"));
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void candidateThinkingDragKeepsOneMountedSliderForTheWholeGesture() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            JSONObject directory = mixedCandidate();
            directory.getJSONArray("config_options").put(1, thinkingOption().put("current_value", JSONObject.NULL));
            catalogAgent(h, true); MainActivityGoalTest.ShadowClient.response = response(directory); h.io.run();
            h.call("showModelMenu"); NativeAgentModelMenu modelMenu = h.get("modelMenu");
            row(modelMenu.catalog, "Real model").performClick();
            NativeReasoningSlider slider = views(modelMenu, NativeReasoningSlider.class).get(0);
            android.view.ViewParent parent = slider.getParent();
            int[] detachments = {0};
            slider.addOnAttachStateChangeListener(new View.OnAttachStateChangeListener() {
                public void onViewAttachedToWindow(View view) {}
                public void onViewDetachedFromWindow(View view) { detachments[0]++; }
            });
            NativeAgentConfigController.Context current = agentConfig(h).draftScope().context();
            NativeAgentConfigController.Context expired = new NativeAgentConfigController.Context(current.group(), "expired", current.profileID(),
                    current.configRevision(), current.projectPath(), current.directoryRevision(), current.chatCwd(), current.worktreePath(), current.workspacePath(), current.historySourceID());
            Object draft = org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "draft");
            NativeAgentConfigController.DraftChoices store = org.robolectric.util.ReflectionHelpers.getField(draft, "agentConfig");
            store.save(new NativeAgentConfigController.DraftScope(expired, ""), new JSONObject("{'actual/thought':'amber'}"), "acp:antigravity", null, directory);
            h.call("updateComposer");
            assertSame(slider, views(modelMenu, NativeReasoningSlider.class).get(0));
            layout(modelMenu, 320);
            long down = android.os.SystemClock.uptimeMillis();
            float start = slider.getPaddingLeft(), travel = slider.getWidth() - start - slider.getPaddingRight();
            for (int progress = 0; progress <= 3; progress++) {
                android.view.MotionEvent event = android.view.MotionEvent.obtain(down, down + progress * 20,
                        progress == 0 ? android.view.MotionEvent.ACTION_DOWN : android.view.MotionEvent.ACTION_MOVE,
                        start + travel * progress / 3, slider.getHeight() / 2f, 0);
                try { assertTrue(slider.dispatchTouchEvent(event)); } finally { event.recycle(); }
                assertSame(slider, views(modelMenu, NativeReasoningSlider.class).get(0)); assertSame(parent, slider.getParent());
                assertEquals(progress, slider.getProgress()); assertFalse(texts(modelMenu).contains("Saving…"));
                if (progress > 0) assertEquals(directory.getJSONArray("config_options").getJSONObject(1)
                        .getJSONArray("options").getJSONObject(progress - 1).getString("value"), choices(h).getString("actual/thought"));
            }
            android.view.MotionEvent up = android.view.MotionEvent.obtain(down, down + 100, android.view.MotionEvent.ACTION_UP,
                    start + travel, slider.getHeight() / 2f, 0);
            try { assertTrue(slider.dispatchTouchEvent(up)); } finally { up.recycle(); }
            assertEquals(0, detachments[0]); assertEquals("teal", choices(h).getString("actual/thought"));
            assertTrue(texts(modelMenu).contains("Deep")); assertTrue(h.<NativePopover>get("modelPopover").isShowing());
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size()); assertTrue(h.io.jobs.isEmpty());
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void narrowedCandidateDraftAutomaticallyFallsBack() throws Exception {
        try(MainActivityGoalTest.Harness h=new MainActivityGoalTest.Harness(false)){
            JSONObject directory=mixedCandidate().put("scope","same");
            directory.getJSONArray("config_options").put(1,thinkingOption().put("current_value",JSONObject.NULL));
            catalogAgent(h,true);
            MainActivityGoalTest.ShadowClient.response=response(directory);
            h.io.run();
            agentConfig(h).saveDraft(new JSONObject("{'actual/model':'real-model','actual/thought':'teal','actual/permission':false,mode:'plan'}"));
            directory.getJSONArray("config_options").getJSONObject(1).put("options",new JSONArray("[{value:'violet',name:'Gentle'},{value:'amber',name:'Balanced'}]"));
            agentConfig(h).loadDirectory();
            MainActivityGoalTest.ShadowClient.response=response(directory);
            h.io.run();
            assertFalse(choices(h).has("actual/thought"));
            assertFalse(agentConfig(h).invalidDraft());
            h.call("showModelMenu");
            NativeAgentModelMenu menu=h.get("modelMenu");
            NativeReasoningSlider slider=views(menu,NativeReasoningSlider.class).get(0);
            assertEquals(0,slider.getProgress());
            assertFalse(texts(menu).contains("Unknown: teal"));
            assertNull(menu.findViewWithTag("config:actual/thought:clear"));
            stepThinking(menu,android.view.KeyEvent.KEYCODE_DPAD_RIGHT);
            assertSame(slider,views(menu,NativeReasoningSlider.class).get(0));
            assertFalse(choices(h).getBoolean("actual/permission"));
            }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void unavailableCatalogRetainsChoicesUntilRealEmptySchema() throws Exception {
        try(MainActivityGoalTest.Harness h=new MainActivityGoalTest.Harness(false)){
            catalogAgent(h,true);
            MainActivityGoalTest.ShadowClient.response=response(mixedCandidate().put("scope","same"));
            h.io.run();
            agentConfig(h).saveDraft(new JSONObject("{'actual/model':'real-model','actual/permission':false}"));
            agentConfig(h).loadDirectory();
            MainActivityGoalTest.ShadowClient.response=response(new JSONObject("{source:'unavailable',scope:'same',config_options:[]}"));
            h.io.run();
            assertEquals(2,choices(h).length());
            assertFalse(agentConfig(h).invalidDraft());
            h.call("showModelMenu");
            assertNull(h.<View>get("modelMenu").findViewWithTag("config:actual/model:clear"));
            assertFalse(hasRow(permissions(h),"Clear selection"));
            agentConfig(h).loadDirectory();
            MainActivityGoalTest.ShadowClient.response=response(new JSONObject("{source:'candidate',scope:'same',config_options:[]}"));
            h.io.run();
            assertEquals(0,choices(h).length());
            assertTrue(h.io.jobs.isEmpty());
            }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void invalidThinkingDraftFallsBackBeforeVoiceSend() throws Exception {
        try(MainActivityGoalTest.Harness h=new MainActivityGoalTest.Harness(true)){
            JSONObject state=new JSONObject("{status:'ready',connected:true,capabilities:{config:true}}").put("config_options",new JSONArray().put(thinkingOption()));
            h.<JSONObject>get("chat").put("agent_state",state);
            catalogAgent(h,false);
            agentConfig(h).saveDraft(new JSONObject("{'actual/thought':'removed'}"));
            h.set("asrReady",true);
            h.call("toggleVoiceMode");
            h.set("voiceClip",new NativeVoiceRecorder.RecordedVoice(new byte[44],3000,new int[]{20,80},null));
            h.composer().input.setText("Companion text");
            h.call("updateComposer");
            h.call("sendOrStop");
            assertNull(h.get("voiceClip"));
            assertNotNull(h.get("voiceSend"));
            assertFalse(choices(h).has("actual/thought"));
            MainActivityGoalTest.ShadowClient.response=response(NativeChatState.copy(h.get("chat")).put("id","chat-one"));
            complete(h);
            JSONObject fields=new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(0).get(2)).getJSONObject("fields");
            assertEquals("Companion text",fields.getString("message"));
            assertFalse(fields.has("config_options"));
            }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void booleanModelOptionsRenderInCatalogForCandidateAndConfirmedStates() throws Exception {
        for (boolean candidate : new boolean[] {true, false}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(!candidate)) {
            JSONObject option = new JSONObject("{id:'boolean-model',name:'Automatic model',category:'model',type:'boolean',current_value:null}");
            JSONObject directory = new JSONObject().put("source", "candidate").put("config_options", new JSONArray().put(option));
            if (!candidate) {
                JSONObject state = new JSONObject("{status:'ready',connected:false,capabilities:{config:true}}")
                        .put("config_options", new JSONArray().put(NativeChatState.copy(option).put("current_value", true)));
                h.<JSONObject>get("chat").put("agent_state", state);
            }
            catalogAgent(h, candidate);
            if (candidate) { MainActivityGoalTest.ShadowClient.response = response(directory); h.io.run(); }
            h.call("showModelMenu"); NativeAgentModelMenu modelMenu = h.get("modelMenu");
            NativeAgentConfigMenu settings = h.get("agentConfigModelMenu");
            assertTrue(settings.hasModelChoices()); assertTrue(hasRow(modelMenu.catalog, "On")); assertTrue(hasRow(modelMenu.catalog, "Off"));
            assertFalse(views(settings, View.class).stream().anyMatch(view -> named(view, "On") || named(view, "Off")));
            if (!candidate) { assertTrue(row(modelMenu.catalog, "On").isSelected()); assertFalse(hasRow(modelMenu.catalog, "Agent default")); }
            row(modelMenu.catalog, "Off").performClick(); assertFalse(choices(h).getBoolean("boolean-model"));
            assertTrue(row(modelMenu.catalog, "Off").isSelected());
            assertEquals(candidate ? 1 : 0, MainActivityGoalTest.ShadowClient.calls.size()); assertTrue(h.io.jobs.isEmpty());
            assertTrue(h.<NativePopover>get("modelPopover").isShowing());
        }
    }

    @Test public void candidateDefaultAndLiteralDefaultModelKeepIndependentRowsActionsAndRefreshIdentity() throws Exception {
        NativeUi ui = new NativeUi(RuntimeEnvironment.getApplication(), false, "en");
        List<JSONObject> changes = new ArrayList<>(); List<String> resets = new ArrayList<>();
        NativeAgentConfigMenu menu = new NativeAgentConfigMenu(ui, NativePopover.model(ui), "acp:test", NativeAgentConfig.Partition.MODEL, null, true,
                new NativeAgentConfigMenu.Actions() {
                    public void change(JSONObject settings, Consumer<Exception> done) { changes.add(NativeChatState.copy(settings)); done.accept(null); }
                    public void resetDraft(String id, Consumer<Exception> done) { resets.add(id); done.accept(null); }
                }, error -> fail(error.toString()));
        JSONObject directory = new JSONObject("{source:'candidate',config_options:[{id:'actual/model',category:'model',type:'select',current_value:null,options:[{value:'default',name:'Literal default model'},{value:'other',name:'Other model'}]}]}");
        menu.bind(null, directory, new JSONObject(), false, "", true);
        View baseline = row(menu, "Agent default"), literal = row(menu, "Literal default model"), other = row(menu, "Other model");
        assertNotSame(baseline, literal); assertTrue(baseline.isSelected()); assertFalse(literal.isSelected());
        assertSame(baseline, menu.findViewWithTag("config:actual/model:default"));
        assertSame(literal, menu.findViewWithTag("config:actual/model:string:default"));
        assertSame(other, menu.findViewWithTag("config:actual/model:other"));
        literal.performClick(); assertEquals("default", changes.get(0).getString("actual/model")); assertTrue(resets.isEmpty());
        JSONObject selected = new JSONObject("{'actual/model':'default'}");
        menu.bind(null, directory, selected, false, "", true);
        assertTrue(literal.isSelected()); assertFalse(baseline.isSelected());
        directory.getJSONArray("config_options").getJSONObject(0).getJSONArray("options").getJSONObject(0).put("name", "Refreshed literal model");
        menu.bind(null, directory, selected, false, "", true);
        assertSame(literal, row(menu, "Refreshed literal model")); assertSame(baseline, row(menu, "Agent default")); assertSame(other, row(menu, "Other model"));
        baseline.performClick(); assertEquals(List.of("actual/model"), resets); assertEquals(1, changes.size());
        menu.bind(null, directory, new JSONObject(), false, "", true);
        assertTrue(baseline.isSelected()); assertFalse(literal.isSelected());
        literal.performClick(); assertEquals(2, changes.size()); assertEquals("default", changes.get(1).getString("actual/model"));
        assertEquals(List.of("actual/model"), resets);
    }

    @Test public void candidateDefaultKeepsReentrancyDisabledAndFailureGuards() throws Exception {
        NativeUi ui=new NativeUi(RuntimeEnvironment.getApplication(),false,"en");
        List<String> resets=new ArrayList<>();
        List<Consumer<Exception>> callbacks=new ArrayList<>();
        List<Exception> failures=new ArrayList<>();
        NativeAgentConfigMenu menu=new NativeAgentConfigMenu(ui,NativePopover.model(ui),"acp:test",NativeAgentConfig.Partition.MODEL,null,true,new NativeAgentConfigMenu.Actions(){public void change(JSONObject settings,Consumer<Exception> done){fail("Default stays local");}public void resetDraft(String id,Consumer<Exception> done){resets.add(id);callbacks.add(done);}},failures::add);
        JSONObject draft=new JSONObject("{'actual/model':'real-model'}");
        menu.bind(null,candidate(),draft,false,"",true);
        View choice=menu.findViewWithTag("config:actual/model:default");
        choice.performClick();
        choice.performClick();
        assertEquals(List.of("actual/model"),resets);
        assertFalse(texts(menu).contains("Saving…"));
        callbacks.get(0).accept(new Exception("Local default failed"));
        assertEquals(1,failures.size());
        assertTrue(texts(menu).contains("Local default failed"));
        menu.bind(null,candidate(),draft,false,"",false);
        assertFalse(menu.findViewWithTag("config:actual/model:default").isEnabled());
        menu.findViewWithTag("config:actual/model:default").performClick();
        assertEquals(1,resets.size());
        assertFalse(hasRow(menu,"Clear selection"));
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void candidateDefaultRejectsOldMenuScope() throws Exception {
        try(MainActivityGoalTest.Harness h=new MainActivityGoalTest.Harness(true)){
            catalogAgent(h,true);
            MainActivityGoalTest.ShadowClient.response=response(candidate());
            h.io.run();
            h.call("showModelMenu");
            NativeAgentConfigMenu menu=h.get("agentConfigModelMenu");
            row(menu,"Real model").performClick();
            View choice=menu.modelChoicesHost.findViewWithTag("config:actual/model:default");
            h.set("selectionEpoch",h.<Integer>get("selectionEpoch")+1);
            choice.performClick();
            assertEquals("real-model",choices(h).getString("actual/model"));
            assertTrue(texts(menu).contains("Chat session changed. Try again."));
            assertTrue(h.io.jobs.isEmpty());
            }
    }

    private void assertModelRowNaturalGeometry(NativeUi ui, View row, String title) {
        NativeTypography.TextStyle role = NativeTypography.resolve("text.ui", NativeTypography.DEFAULT_TEXT_SIZE);
        android.widget.TextView reference = ui.text(title, Math.round(role.fontSizeSp), ui.text);
        ui.typography(reference, role.fontSizeSp, ui.text, role.fontWeight); ui.lineHeight(reference, role.lineHeight);
        int textWidth = row.getWidth() - ui.dp(10 + 10 + 10 + 14);
        reference.measure(View.MeasureSpec.makeMeasureSpec(textWidth, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
        android.widget.TextView name = views(row, android.widget.TextView.class).get(0);
        assertEquals(reference.getTextSize(), name.getTextSize(), .01f);
        assertEquals(textWidth, name.getWidth()); assertEquals(reference.getMeasuredHeight(), name.getHeight());
        assertEquals(ui.dp(8), row.getPaddingTop()); assertEquals(ui.dp(8), row.getPaddingBottom());
        assertEquals(ui.dp(16) + Math.max(ui.dp(14), reference.getMeasuredHeight()), row.getHeight());
    }

    @Test @GraphicsMode(GraphicsMode.Mode.NATIVE)
    public void acpModelRowsUseNativeGeometryNameOnlySelectionAndOnlyRealModelsReplaceDefault() throws Exception {
        for (boolean dark : new boolean[] {false, true}) {
            NativeUi ui = new NativeUi(RuntimeEnvironment.getApplication(), dark, "en");
            JSONObject option = new JSONObject("{id:'actual/model',name:'Repeated model title',category:'model',type:'select',current_value:'real',options:[{value:'real',name:'Same model',description:'Tooltip only'}]}");
            JSONObject state = new JSONObject("{status:'ready',capabilities:{config:true},cleanup:'process-group-limited'}").put("config_options", new JSONArray().put(option));
            NativeAgentConfigMenu config = new NativeAgentConfigMenu(ui, NativePopover.model(ui), "acp:antigravity", NativeAgentConfig.Partition.MODEL, state, true,
                    (settings, done) -> done.accept(null), error -> fail(error.toString()));
            NativeAgentModelMenu acp = new NativeAgentModelMenu(ui, new JSONArray("[{backend:'acp:antigravity',installed:true,enabled:true}]"), new NativeModelSelection("acp:antigravity", "", ""), "", value -> {});
            acp.bindAgentConfig(config); layout(acp, ui.dp(320));
            NativeAgentModelMenu nativeMenu = new NativeAgentModelMenu(ui, new JSONArray("[{backend:'codex',installed:true,enabled:true,catalog:{models:[{model:'real',displayName:'Same model',supportedReasoningEfforts:[]}]}}]"), new NativeModelSelection("codex", "real", ""), "", value -> {});
            layout(nativeMenu, ui.dp(320));
            View actual = row(acp.catalog, "Same model"), expected = row(nativeMenu.catalog, "Same model");
            assertTrue(actual.isSelected()); assertFalse(hasRow(acp.catalog, "Agent default")); assertFalse(hasRow(acp, "Repeated model title"));
            assertEquals(ui.dp(10), actual.getPaddingLeft()); assertEquals(expected.getHeight(), actual.getHeight()); assertEquals(expected.getWidth(), actual.getWidth());
            assertEquals(1, views(actual, android.widget.TextView.class).size());
            android.widget.TextView name = views(actual, android.widget.TextView.class).get(0), nativeName = views(expected, android.widget.TextView.class).get(0);
            assertModelRowNaturalGeometry(ui, actual, "Same model");
            assertEquals(nativeName.getLeft(), name.getLeft()); assertEquals(nativeName.getTop(), name.getTop()); assertEquals(nativeName.getHeight(), name.getHeight());
            android.widget.ImageView check = views(actual, android.widget.ImageView.class).get(0), nativeCheck = views(expected, android.widget.ImageView.class).get(0);
            assertEquals(ui.dp(14), check.getWidth()); assertEquals(nativeCheck.getLeft(), check.getLeft()); assertEquals(nativeCheck.getTop(), check.getTop());
            android.graphics.Bitmap bitmap = android.graphics.Bitmap.createBitmap(actual.getWidth(), actual.getHeight(), android.graphics.Bitmap.Config.ARGB_8888);
            actual.draw(new android.graphics.Canvas(bitmap)); assertEquals(ui.selected, bitmap.getPixel(ui.dp(4), actual.getHeight() / 2)); bitmap.recycle();
            assertEquals("Tooltip only", actual.getTooltipText());
            assertFalse(texts(acp).contains("Tooltip only")); assertFalse(texts(acp).contains("Limited process cleanup")); assertFalse(texts(acp).contains("Context is preserved"));
            assertTrue(actual.createAccessibilityNodeInfo().isCheckable()); assertTrue(actual.createAccessibilityNodeInfo().isChecked());
            int shortHeight = actual.getHeight();
            String longName = "A model name with enough words to wrap without clipping the provider supplied name";
            option.getJSONArray("options").getJSONObject(0).put("name", longName); config.bind(state, true);
            JSONObject nativeAgent = new JSONObject("{backend:'codex',installed:true,enabled:true,catalog:{models:[{model:'real',supportedReasoningEfforts:[]}]}}");
            nativeAgent.getJSONObject("catalog").getJSONArray("models").getJSONObject(0).put("displayName", longName);
            nativeMenu.bindAgents(new JSONArray().put(nativeAgent));
            layout(acp, ui.dp(320)); layout(nativeMenu, ui.dp(320));
            actual = row(acp.catalog, longName); expected = row(nativeMenu.catalog, longName);
            assertTrue(actual.getHeight() > shortHeight); assertEquals(expected.getHeight(), actual.getHeight());
            assertModelRowNaturalGeometry(ui, actual, longName);
            assertTrue(views(actual, android.widget.TextView.class).get(0).getLineCount() > 1);
            assertEquals(longName, views(actual, android.widget.TextView.class).get(0).getText().toString());
            state.put("config_options", new JSONArray().put(thinkingOption())); config.bind(state, true); acp.refreshAgentConfig();
            assertTrue(row(acp.catalog, "Agent default").isSelected()); assertFalse(views(acp, NativeReasoningSlider.class).isEmpty());
        }
    }

    @Test public void thinkingSelectKeepsRealNamesValuesOrderPendingAndUnknownWithoutDefaultingFirst() throws Exception {
        NativeUi ui = new NativeUi(RuntimeEnvironment.getApplication(), false, "en");
        for (String mode : new String[] {"confirmed", "pending", "candidate", "unknown", "groups", "single"}) {
            JSONObject option = thinkingOption();
            if (mode.equals("candidate")) option.put("current_value", JSONObject.NULL);
            if (mode.equals("unknown")) option.put("current_value", "not-advertised");
            if (mode.equals("groups")) { option.getJSONArray("options").getJSONObject(0).put("group", "A"); option.getJSONArray("options").getJSONObject(1).put("group", "B"); }
            if (mode.equals("single")) option.put("options", new JSONArray().put(option.getJSONArray("options").getJSONObject(1)));
            JSONObject directory = new JSONObject().put("source", mode.equals("candidate") ? "candidate" : "confirmed").put("config_options", new JSONArray().put(option));
            NativeAgentConfig.validateDirectoryResponse(directory);
            JSONObject state = mode.equals("candidate") ? null : new JSONObject("{status:'ready',connected:true,capabilities:{config:true}}").put("config_options", directory.getJSONArray("config_options"));
            JSONObject draft = mode.equals("pending") ? new JSONObject("{'actual/thought':'teal'}") : new JSONObject();
            List<JSONObject> writes = new ArrayList<>();
            NativeAgentConfigMenu config = new NativeAgentConfigMenu(ui, NativePopover.model(ui), "acp:antigravity", NativeAgentConfig.Partition.MODEL, state, true,
                    (settings, done) -> { writes.add(settings); done.accept(null); }, error -> fail(error.toString()));
            config.bind(state, directory, draft, false, "", true);
            List<NativeReasoningSlider> sliders = views(config, NativeReasoningSlider.class);
            assertTrue(writes.isEmpty());
            if (mode.equals("confirmed") || mode.equals("pending") || mode.equals("candidate")) {
                boolean candidate = mode.equals("candidate");
                NativeReasoningSlider slider = sliders.get(0); assertEquals(candidate ? 3 : 2, slider.getMax());
                assertEquals(candidate ? 0 : mode.equals("pending") ? 2 : 1, slider.getProgress());
                assertTrue(texts(config).contains(candidate ? "Agent default" : mode.equals("pending") ? "Deep" : "Balanced"));
                assertTrue(texts(config).contains(candidate ? "Agent default" : "Gentle")); assertTrue(texts(config).contains("Deep")); assertEquals("Depth", slider.getContentDescription());
                assertFalse(hasRow(config, "Agent default"));
                if (mode.equals("pending")) { assertEquals("Confirmed: Balanced", slider.getTooltipText()); assertFalse(texts(config).contains("Settings draft")); }
                stepThinking(config, candidate ? android.view.KeyEvent.KEYCODE_DPAD_RIGHT : android.view.KeyEvent.KEYCODE_DPAD_LEFT);
                assertEquals(mode.equals("pending") ? "amber" : "violet", writes.get(0).getString("actual/thought"));
            } else {
                assertTrue(mode, sliders.isEmpty());
                if (mode.equals("unknown")) { assertTrue(hasRow(config, "Confirmed: not-advertised")); assertFalse(row(config, "Gentle").isSelected()); assertFalse(row(config, "Balanced").isSelected()); }
                row(config, mode.equals("single") ? "Balanced" : "Gentle").performClick();
                assertEquals(mode.equals("single") ? "amber" : "violet", writes.get(0).getString("actual/thought"));
            }
            assertEquals(mode.equals("unknown") ? "not-advertised" : mode.equals("candidate") ? JSONObject.NULL : "amber", option.get("current_value"));
        }
    }

    @Test public void invalidPendingThinkingQuietlyKeepsConfirmedSlider() throws Exception {
        NativeUi ui=new NativeUi(RuntimeEnvironment.getApplication(),false,"en");
        JSONObject option=new JSONObject("{id:'thought_level',name:'Thinking Level',category:'thought_level',type:'select',current_value:'high',options:[{value:'low',name:'Low'},{value:'high',name:'High'}]}");
        JSONObject state=new JSONObject("{status:'ready',connected:true,capabilities:{config:true}}").put("config_options",new JSONArray().put(option));
        List<JSONObject>writes=new ArrayList<>();
        NativeAgentConfigMenu menu=new NativeAgentConfigMenu(ui,NativePopover.model(ui),"acp:antigravity",NativeAgentConfig.Partition.MODEL,state,true,(settings,done)->{writes.add(settings);done.accept(null);},error->fail(error.toString()));
        menu.bind(state,null,new JSONObject("{thought_level:'xhigh'}"),false,"",true);
        NativeReasoningSlider slider=views(menu,NativeReasoningSlider.class).get(0);
        assertEquals(1,slider.getProgress());
        assertFalse(texts(menu).contains("Unknown: xhigh"));
        assertFalse(hasRow(menu,"Clear selection"));
        assertNull(slider.getTooltipText());
        stepThinking(menu,android.view.KeyEvent.KEYCODE_DPAD_LEFT);
        assertEquals("low",writes.get(0).getString("thought_level"));
        menu.bind(state,null,new JSONObject("{thought_level:'low'}"),false,"",true);
        slider = views(menu,NativeReasoningSlider.class).get(0);
        assertEquals(0,slider.getProgress());
        assertEquals("Confirmed: High",slider.getTooltipText());
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void agyModelSwitchPrunesOutOfRangeThinkingWithoutRecovery() throws Exception {
        try(MainActivityGoalTest.Harness h=new MainActivityGoalTest.Harness(true)){
            JSONObject state=new JSONObject("{status:'ready',connected:true,capabilities:{config:true},config_options:[{id:'model',name:'Model',category:'model',type:'select',current_value:'neon',options:[{value:'pro',name:'Pro'},{value:'neon',name:'Neon'}]},{id:'thought_level',name:'Thinking Level',category:'thought_level',type:'select',current_value:'xhigh',options:[{value:'low',name:'Low'},{value:'high',name:'High'},{value:'xhigh',name:'Extra'}]}]}");
            h.<JSONObject>get("chat").put("agent_state",state);
            catalogAgent(h,false);
            agentConfig(h).saveDraft(new JSONObject("{thought_level:'xhigh'}"));
            h.call("showModelMenu");
            NativeAgentModelMenu menu=h.get("modelMenu");
            row(menu.catalog,"Pro").performClick();
            JSONObject narrowed=NativeChatState.copy(state);
            narrowed.getJSONArray("config_options").getJSONObject(0).put("current_value","pro");
            narrowed.getJSONArray("config_options").getJSONObject(1).put("current_value","high").put("options",new JSONArray("[{value:'low',name:'Low'},{value:'high',name:'High'}]"));
            MainActivityGoalTest.ShadowClient.response=response(narrowed);
            h.io.run();
            assertEquals(1,views(menu,NativeReasoningSlider.class).get(0).getProgress());
            assertFalse(choices(h).has("thought_level"));
            assertFalse(agentConfig(h).invalidDraft());
            assertFalse(texts(menu).contains("Unknown: xhigh"));
            assertFalse(hasRow(menu,"Clear selection"));
            MainActivityGoalTest.ShadowClient.response=response(NativeChatState.copy(h.get("chat")));
            h.send("Automatic fallback");
            complete(h);
            assertFalse(new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(1).get(2)).has("config_options"));
            }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void realAgyConfirmedModelAndThinkingRenderSliderOutsideCatalog() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject state = new JSONObject("{status:'ready',connected:true,capabilities:{config:true},config_options:["
                    + "{id:'model',name:'Model',category:'model',type:'select',current_value:'gemini-3.1-pro',options:[{value:'gemini-4-neon',name:'Gemini 4 Neon'},{value:'gemini-3.1-pro',name:'Gemini 3.1 Pro'}]},"
                    + "{id:'thought_level',name:'Thinking Level',category:'thought_level',type:'select',current_value:'low',options:[{value:'low',name:'Low'},{value:'high',name:'High'}]},"
                    + "{id:'mode',name:'Mode',category:'mode',type:'select',current_value:'default',options:[{value:'default',name:'Default'},{value:'plan',name:'Plan'}]}]}");
            h.<JSONObject>get("chat").put("agent_state", state); catalogAgent(h, false);
            h.<View>get("modelButton").performClick(); NativeAgentModelMenu menu = h.get("modelMenu");
            assertFalse(views(menu, NativeReasoningSlider.class).isEmpty());
            assertFalse(inside(views(menu, NativeReasoningSlider.class).get(0), menu.catalog));
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void thinkingRangeIsOutsideCatalogSubmitsRealValueAndKeepsTheModelMenuOpen() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject option = thinkingOption(), state = new JSONObject("{status:'ready',connected:true,capabilities:{config:true}}").put("config_options", new JSONArray().put(option));
            h.<JSONObject>get("chat").put("agent_state", state); catalogAgent(h, false);
            h.<View>get("modelButton").performClick(); NativeAgentModelMenu menu = h.get("modelMenu");
            NativeReasoningSlider slider = views(menu, NativeReasoningSlider.class).get(0);
            assertFalse(inside(slider, menu.catalog)); assertTrue(row(menu.catalog, "Agent default").isSelected());
            assertTrue(slider.onKeyDown(android.view.KeyEvent.KEYCODE_DPAD_RIGHT, new android.view.KeyEvent(android.view.KeyEvent.ACTION_DOWN, android.view.KeyEvent.KEYCODE_DPAD_RIGHT)));
            MainActivityGoalTest.ShadowClient.response = response(state); h.io.run();
            JSONObject payload = new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(0).get(2));
            assertEquals(1, payload.length()); assertEquals("teal", payload.getJSONObject("config_options").getString("actual/thought"));
            assertEquals(1, payload.getJSONObject("config_options").length()); assertEquals("amber", option.getString("current_value"));
            assertTrue(h.<NativePopover>get("modelPopover").isShowing());
        }
    }

    @Test public void preparationFailureIsNotRepeatedAsModelOrPermissionDirectoryError() throws Exception {
        NativeUi ui = new NativeUi(RuntimeEnvironment.getApplication(), false, "en");
        for (boolean confirmed : new boolean[] {false, true}) {
            JSONObject directory = mixedCandidate(), state = new JSONObject("{status:'unavailable',connected:false,error:'ACP preparation failed',capabilities:{config:false},config_options:[]}");
            if (confirmed) {
                JSONArray options = NativeChatState.copy(directory).getJSONArray("config_options");
                for (int i = 0; i < options.length(); i++) {
                    JSONObject option = options.getJSONObject(i);
                    option.put("current_value", "boolean".equals(option.getString("type")) ? false : option.getJSONArray("options").getJSONObject(0).getString("value"));
                }
                state.put("capabilities", new JSONObject("{config:true}")).put("config_options", options);
            }
            for (NativeAgentConfig.Partition partition : NativeAgentConfig.Partition.values()) {
                List<JSONObject> writes = new ArrayList<>();
                int[] retries = {0};
                NativeAgentConfigMenu menu = new NativeAgentConfigMenu(ui, NativePopover.model(ui), "acp:antigravity", partition, state, true,
                        new NativeAgentConfigMenu.Actions() {
                            public void change(JSONObject settings, Consumer<Exception> done) { writes.add(settings); done.accept(null); }
                            public void retry() { retries[0]++; }
                        }, error -> fail(error.toString()));
                menu.bind(state, directory, new JSONObject(), false, "", true);
                assertFalse(texts(menu).contains("ACP preparation failed")); assertFalse(hasRow(menu, "Retry"));
                assertTrue(hasRow(menu, partition == NativeAgentConfig.Partition.MODEL ? "Real model" : "Plan execution"));
                assertTrue(writes.isEmpty()); assertEquals("ACP preparation failed", state.getString("error"));
                menu.bind(state, directory, new JSONObject(), false, "Directory failed", true);
                assertTrue(texts(menu).contains("Directory failed")); assertFalse(texts(menu).contains("ACP preparation failed"));
                row(menu, "Retry").performClick(); assertEquals(1, retries[0]); assertTrue(writes.isEmpty());
                menu.bind(state, directory, new JSONObject(), false, "", true);
                assertFalse(hasRow(menu, "Retry")); assertFalse(texts(menu).contains("Directory failed"));
            }
        }
    }

    @Test public void genericChoicesKeepLoadingErrorsRetryAndDraftStateVisible() throws Exception {
        NativeUi ui = new NativeUi(RuntimeEnvironment.getApplication(), false, "en");
        JSONObject state = new JSONObject("{status:'auth_required',error:'Agent error',capabilities:{config:true},config_options:[{id:'custom',name:'Custom',type:'select',current_value:'a',options:[{name:'A',value:'a'},{name:'B',value:'b'}]}]}");
        NativeAgentConfigMenu menu = new NativeAgentConfigMenu(ui, NativePopover.model(ui), "acp:test", NativeAgentConfig.Partition.MODEL, state, true,
                (settings, done) -> done.accept(new Exception("Save failed")), error -> {});
        menu.bind(state, null, new JSONObject("{custom:'b'}"), true, "Directory failed", true);
        assertTrue(texts(menu).contains("Custom"));
        assertTrue(texts(menu).contains("Loading agent settings…")); assertTrue(texts(menu).contains("Directory failed")); assertFalse(texts(menu).contains("Agent error"));
        assertTrue(texts(menu).contains("Agent authentication required"));
        assertFalse(texts(menu).contains("Settings draft")); assertTrue(hasRow(menu, "Retry"));
        row(menu, "B").performClick(); assertTrue(texts(menu).contains("Save failed"));
    }

    @Test public void unknownConfigTypesKeepMetadataButNeverExposeEditableChoices() throws Exception {
        NativeUi ui = new NativeUi(RuntimeEnvironment.getApplication(), false, "en");
        for (String source : new String[] {"candidate", "confirmed"}) {
            JSONObject option = new JSONObject("{id:'future-setting',name:'Future setting',description:'Future setting metadata',category:'custom',type:'future',options:[{name:'One',value:'one'},{name:'Two',value:'two'}]}")
                    .put("current_value", source.equals("candidate") ? JSONObject.NULL : "one");
            JSONObject directory = new JSONObject().put("source", source).put("config_options", new JSONArray().put(option));
            JSONObject state = new JSONObject("{status:'ready',connected:true,capabilities:{config:true}}");
            List<JSONObject> writes = new ArrayList<>();
            NativeAgentConfigMenu menu = new NativeAgentConfigMenu(ui, NativePopover.model(ui), "acp:antigravity", NativeAgentConfig.Partition.MODEL, state, true,
                    (settings, done) -> { writes.add(settings); done.accept(null); }, error -> fail(error.toString()));
            menu.bind(state, directory, new JSONObject(), false, "", true);
            assertEquals(1, NativeAgentConfig.allOptions(state, directory).length());
            assertTrue(texts(menu).contains("Future setting")); assertTrue(texts(menu).contains("Future setting metadata"));
            assertFalse(hasRow(menu, "One")); assertFalse(hasRow(menu, "Two")); assertFalse(hasRow(menu, "Agent default"));
            assertTrue(writes.isEmpty());
        }
    }

    @Test public void configurationCatalogValidatesCandidateNullAndEmptySnapshots() throws Exception {
        JSONObject candidate = candidate();
        assertSame(candidate, NativeAgentConfig.validateDirectoryResponse(candidate));
        candidate.getJSONArray("config_options").getJSONObject(1).put("current_value", false);
        try { NativeAgentConfig.validateDirectoryResponse(candidate); fail(); } catch (java.io.IOException expected) {}
        assertTrue(NativeChatState.isChatSnapshot(new JSONObject("{id:'empty',turns:[],transcript:{parts:[]},agent_state:{status:'ready'}}")));
        assertFalse(NativeChatState.isChatSnapshot(new JSONObject("{id:'empty',turns:null,transcript:{parts:[]}}")));
        assertFalse(NativeChatState.isChatSnapshot(new JSONObject("{id:'empty',turns:[],transcript:{parts:null}}")));
    }

    @Test public void metadataRetainsLegacyAgentStateAndReplacesExplicitApproval() throws Exception {
        JSONObject chat = new JSONObject("{id:'chat',updated_at:1,turns:[],agent_state:{pending_approval:{id:'approval'}}}");
        JSONObject legacy = NativeChatState.metadata(chat, new JSONObject("{id:'chat',updated_at:2}"));
        assertEquals("approval", legacy.getJSONObject("agent_state").getJSONObject("pending_approval").getString("id"));
        JSONObject updated = NativeChatState.metadata(legacy, new JSONObject("{id:'chat',updated_at:3,agent_state:{status:'ready'}}"));
        assertFalse(updated.getJSONObject("agent_state").has("pending_approval"));
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void prepareAndConfigureSerializeWithActiveSaveAndReleaseOnScopeChange() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject state = connectedModelState("confirmed");
            h.<JSONObject>get("chat").put("agent_state", state); catalogAgent(h, false);
            NativeAgentConfigController agentConfig = h.get("agentConfig");
            List<Exception> prepareResults = new ArrayList<>(), clearResults = new ArrayList<>();
            agentConfig.prepare(prepareResults::add);
            assertTrue(agentConfig.saving());
            assertEquals(1, h.io.jobs.size());
            // prepare 在途时真实配置保存应被序列化互斥阻止。
            agentConfig.configure(new JSONObject("{'actual/model':'other'}"), NativeAgentConfig.Partition.MODEL, clearResults::add);
            assertEquals(1, h.io.jobs.size());
            assertEquals(1, clearResults.size());
            assertNotNull(clearResults.get(0));
            // 在途期间切换 chat 作用域，回复到达后必须释放 active 保存状态且不覆盖新聊天。
            int epoch = h.get("selectionEpoch");
            h.set("selectionEpoch", epoch + 1);
            MainActivityGoalTest.ShadowClient.response = response(state);
            h.io.run();
            assertFalse(agentConfig.saving());
            assertEquals(1, prepareResults.size());
            assertNotNull(prepareResults.get(0));
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void acpPrepareForwardsDraftConfigOptionsAndClearsOnReadyConnection() throws Exception {
        for (boolean succeeds : new boolean[] {true, false}) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                JSONObject option = new JSONObject("{id:'mode',name:'Permissions',category:'mode',type:'select',current_value:null,"
                        + "options:[{value:'default',name:'Default'},{value:'allow_all',name:'Allow all'}]}");
                JSONObject candidate = new JSONObject("{source:'candidate',scope:'acp-scope'}")
                        .put("config_options", new JSONArray().put(option));
                JSONObject unplugged = new JSONObject("{status:'not_prepared',connected:false,capabilities:{config:true}}")
                        .put("config_options", new JSONArray());
                h.<JSONObject>get("chat").put("agent_state", unplugged);
                catalogAgent(h, true);
                MainActivityGoalTest.ShadowClient.response = response(candidate);
                h.io.run();
                NativeAgentConfigController agentConfig = h.get("agentConfig");
                List<Exception> configureResults = new ArrayList<>();
                agentConfig.configure(new JSONObject("{mode:'allow_all'}"), NativeAgentConfig.Partition.PERMISSION, configureResults::add);
                assertNull(configureResults.get(0));
                assertEquals("allow_all", agentConfig.choices().getString("mode"));
                assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().allMatch(call -> call.get(0).equals("GET")));

                List<Exception> prepareResults = new ArrayList<>();
                agentConfig.prepare(prepareResults::add);
                assertTrue(agentConfig.saving());
                JSONObject ready = new JSONObject("{status:'ready',connected:true,capabilities:{config:true}}")
                        .put("config_options", new JSONArray().put(NativeChatState.copy(option).put("current_value", "allow_all")));
                MainActivityGoalTest.ShadowClient.response = succeeds ? response(ready) : "{status:409,body:'{error:rejected}'}";
                h.io.run();

                assertFalse(agentConfig.saving());
                assertEquals(succeeds, prepareResults.get(0) == null);
                assertEquals(succeeds ? 0 : 1, agentConfig.choices().length());
                List<String> write = MainActivityGoalTest.ShadowClient.calls.stream()
                        .filter(call -> call.get(0).equals("POST")).findFirst().orElseThrow();
                assertEquals("/api/chats/chat-one/agent", write.get(1));
                assertEquals("allow_all", new JSONObject(write.get(2)).getJSONObject("config_options").getString("mode"));
            }
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void connectedThinkingDragKeepsSliderMountedDuringRemoteSave() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject option = thinkingOption();
            JSONObject state = new JSONObject("{status:'ready',connected:true,capabilities:{config:true}}")
                    .put("config_options", new JSONArray().put(option));
            h.<JSONObject>get("chat").put("agent_state", state); catalogAgent(h, false);
            h.<View>get("modelButton").performClick();
            NativeAgentModelMenu menu = h.get("modelMenu");
            NativeReasoningSlider slider = views(menu, NativeReasoningSlider.class).get(0);
            android.view.ViewParent parent = slider.getParent();
            int[] detachments = {0};
            slider.addOnAttachStateChangeListener(new View.OnAttachStateChangeListener() {
                public void onViewAttachedToWindow(View view) {}
                public void onViewDetachedFromWindow(View view) { detachments[0]++; }
            });
            layout(menu, 320);
            long down = android.os.SystemClock.uptimeMillis();
            float start = slider.getPaddingLeft(), travel = slider.getWidth() - start - slider.getPaddingRight();
            android.view.MotionEvent press = android.view.MotionEvent.obtain(down, down, android.view.MotionEvent.ACTION_DOWN,
                    start + travel / 2f, slider.getHeight() / 2f, 0);
            android.view.MotionEvent move = android.view.MotionEvent.obtain(down, down + 20, android.view.MotionEvent.ACTION_MOVE,
                    start + travel, slider.getHeight() / 2f, 0);
            android.view.MotionEvent up = android.view.MotionEvent.obtain(down, down + 40, android.view.MotionEvent.ACTION_UP,
                    start + travel, slider.getHeight() / 2f, 0);
            try {
                assertTrue(slider.dispatchTouchEvent(press));
                assertTrue(slider.dispatchTouchEvent(move));
                assertSame(slider, views(menu, NativeReasoningSlider.class).get(0));
                assertSame(parent, slider.getParent());
                assertTrue(agentConfig(h).saving(NativeAgentConfig.Partition.MODEL));
                assertTrue(h.<View>get("permissionButton").isEnabled());
                assertFalse(texts(menu).contains("Saving…"));
                slider.dispatchTouchEvent(up);
            } finally {
                press.recycle(); move.recycle(); up.recycle();
            }
            JSONObject updated = NativeChatState.copy(state);
            updated.getJSONArray("config_options").getJSONObject(0).put("current_value", "teal");
            MainActivityGoalTest.ShadowClient.response = response(updated);
            h.io.run();
            assertEquals(0, detachments[0]);
            assertSame(slider, views(menu, NativeReasoningSlider.class).get(0));
            assertSame(parent, slider.getParent());
            assertEquals(2, slider.getProgress());
            assertTrue(slider.isEnabled());
            assertFalse(texts(menu).contains("Saving…"));
            assertTrue(texts(menu).contains("Deep"));
            assertTrue(h.<NativePopover>get("modelPopover").isShowing());
            JSONObject payload = new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(0).get(2));
            assertEquals("teal", payload.getJSONObject("config_options").getString("actual/thought"));
        }
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void dshModelRowsStayMountedAndScrollStableDuringModelCatalogRefresh() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONArray models = new JSONArray();
            for (int i = 0; i < 30; i++) models.put(new JSONObject().put("value", "model-" + i).put("name", "DSH " + i).put("group", "Provider"));
            JSONObject directory = new JSONObject("{source:'candidate',scope:'dsh-stable',config_options:[{id:'model',name:'Model',category:'model',type:'select',current_value:null},{id:'thought',name:'Thinking',category:'thought_level',type:'select',current_value:null,options:[{value:'brief',name:'Brief'},{value:'deep',name:'Deep'}]}]}");
            directory.getJSONArray("config_options").getJSONObject(0).put("options", models);
            h.set("backend", "deepseek-harness"); h.set("permissionCatalog", null);
            h.set("agents", new JSONArray("[{backend:'deepseek-harness',version:'one',enabled:true,installed:true,capabilities:{config_catalog:true}}]"));
            h.<JSONObject>get("chat").put("backend", "deepseek-harness").remove("agent_state");
            h.call("updateComposer"); MainActivityGoalTest.ShadowClient.response = response(directory); h.io.run(); h.call("showModelMenu");
            NativeAgentModelMenu menu = h.get("modelMenu"); layout(menu, 320); menu.catalog.scrollTo(0, 500);
            View selected = row(menu, "DSH 20"), other = row(menu, "DSH 21"); android.view.ViewParent parent = selected.getParent();
            NativeReasoningSlider slider = views(menu, NativeReasoningSlider.class).get(0);
            assertTrue(selected.requestFocus()); int scroll = menu.catalog.getScrollY(); int[] detached = {0};
            selected.addOnAttachStateChangeListener(new View.OnAttachStateChangeListener() {
                public void onViewAttachedToWindow(View view) {}
                public void onViewDetachedFromWindow(View view) { detached[0]++; }
            });
            selected.performClick();
            assertSame(selected, row(menu, "DSH 20")); assertSame(other, row(menu, "DSH 21")); assertSame(parent, selected.getParent());
            assertSame(slider, views(menu, NativeReasoningSlider.class).get(0)); assertEquals(scroll, menu.catalog.getScrollY());
            assertTrue(selected.isSelected()); assertFalse(accessibilityEnabled(selected)); assertTrue(selected.hasFocus());
            selected.performClick(); other.performClick();
            assertEquals(1, h.io.jobs.size()); assertNull(agentConfig(h).trustedDirectory());
            List<Exception> changes = new ArrayList<>();
            agentConfig(h).configure(new JSONObject("{model:'model-21'}"), NativeAgentConfig.Partition.MODEL, changes::add);
            assertEquals(1, changes.size()); assertNotNull(changes.get(0)); assertEquals(1, h.io.jobs.size());
            MainActivityGoalTest.ShadowClient.response = response(directory); h.io.run(); layout(menu, 320);
            assertSame(selected, row(menu, "DSH 20")); assertSame(other, row(menu, "DSH 21")); assertSame(parent, selected.getParent());
            assertSame(slider, views(menu, NativeReasoningSlider.class).get(0)); assertEquals(0, detached[0]); assertEquals(scroll, menu.catalog.getScrollY());
            assertTrue(selected.isEnabled()); assertEquals("model-20", choices(h).getString("model"));
        }
    }

    @Test public void dshPreviewDoesNotShowThePreviousCodexThinkingFooter() throws Exception {
        NativeUi ui = new NativeUi(RuntimeEnvironment.getApplication(), false, "en");
        JSONArray agents = new JSONArray("[{backend:'codex',enabled:true,installed:true,catalog:{models:[{model:'cli',supportedReasoningEfforts:[{reasoningEffort:'low'},{reasoningEffort:'high'}]}]}},{backend:'deepseek-harness',enabled:true,installed:true}]");
        NativeAgentModelMenu menu = new NativeAgentModelMenu(ui, agents, new NativeModelSelection("codex", "cli", "high"), "", selected -> fail("Preview must not switch the Agent"));
        assertEquals(1, views(menu, NativeReasoningSlider.class).size());
        JSONObject directory = new JSONObject("{source:'candidate',config_options:[{id:'model',name:'Model',category:'model',type:'select',current_value:null,options:[{value:'dsh',name:'DSH model'}]}]}");
        NativeAgentConfigMenu preview = new NativeAgentConfigMenu(ui, NativePopover.model(ui), "deepseek-harness", NativeAgentConfig.Partition.MODEL, null, true,
                (settings, done) -> done.accept(null), error -> fail(error.toString()));
        preview.modelChoicesOnly(); preview.bind(null, directory, new JSONObject(), false, "", true);
        menu.bindAgentConfigPreview("deepseek-harness", preview);
        menu.agentRail.findViewWithTag("agent-tab:deepseek-harness").performClick();
        assertEquals(0, views(menu, NativeReasoningSlider.class).size());
        assertFalse(texts(menu).contains("This model has no adjustable reasoning level.")); assertTrue(hasRow(menu, "DSH model"));
        menu.bindAgents(agents); assertEquals(0, views(menu, NativeReasoningSlider.class).size());
    }

    @Test public void dshModelRowsKeepIdentityThroughLocalSelectionFailureAndRealChoiceChanges() throws Exception {
        NativeUi ui = new NativeUi(RuntimeEnvironment.getApplication(), false, "en");
        JSONObject state = new JSONObject("{status:'ready',connected:true,capabilities:{config:true},config_options:[{id:'model',name:'Model',category:'model',type:'select',current_value:'a',options:[{value:'a',name:'A'},{value:'b',name:'B'}]}]}");
        List<java.util.function.Consumer<Exception>> pending = new ArrayList<>();
        NativeAgentConfigMenu menu = new NativeAgentConfigMenu(ui, NativePopover.model(ui), "deepseek-harness", NativeAgentConfig.Partition.MODEL, state, true,
                (settings, done) -> pending.add(done), error -> {});
        View a = row(menu, "A"), b = row(menu, "B"); assertTrue(b.requestFocus()); b.performClick();
        assertSame(a, row(menu, "A")); assertSame(b, row(menu, "B")); assertTrue(b.hasFocus());
        assertTrue(a.isSelected()); assertFalse(b.isSelected());
        b.performClick(); a.performClick(); assertEquals(1, pending.size());
        assertEquals(1f, a.getAlpha(), 0f); assertEquals(1f, b.getAlpha(), 0f);
        assertEquals("a", state.getJSONArray("config_options").getJSONObject(0).getString("current_value"));
        assertFalse(texts(menu).contains("Saving…")); pending.remove(0).accept(new Exception("Save failed"));
        assertSame(b, row(menu, "B")); assertTrue(b.isEnabled()); assertTrue(texts(menu).contains("Save failed"));
        assertTrue(a.isSelected()); assertFalse(b.isSelected());
        JSONObject updated = NativeChatState.copy(state); updated.getJSONArray("config_options").getJSONObject(0).put("current_value", "b");
        menu.bind(updated, null, new JSONObject(), false, "", true);
        assertSame(a, row(menu, "A")); assertSame(b, row(menu, "B")); assertTrue(b.isSelected()); assertFalse(a.isSelected());
        updated.getJSONArray("config_options").getJSONObject(0).put("options", new JSONArray("[{value:'b',name:'B renamed'},{value:'c',name:'C'}]"));
        menu.bind(updated, null, new JSONObject(), false, "", true);
        assertFalse(hasRow(menu, "A")); assertSame(b, row(menu, "B renamed")); assertTrue(hasRow(menu, "C"));
    }

    @Test @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE) @LooperMode(LooperMode.Mode.PAUSED)
    public void dshPrepareActionSendsOnlyVerifiedNonemptyConfigOptions() throws Exception {
        for (boolean verified : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject directory = new JSONObject("{source:'candidate',scope:'prepare-config',config_options:[{id:'model',name:'Model',category:'model',type:'select',current_value:null,options:[{value:'dsh-model',name:'DSH model'}]}]}");
            h.set("backend", "deepseek-harness"); h.set("permissionCatalog", null);
            h.set("agents", new JSONArray("[{backend:'deepseek-harness',enabled:true,installed:true,capabilities:{config_catalog:true,commands:true}}]"));
            h.<JSONObject>get("chat").put("project_id", "project-one").put("backend", "deepseek-harness").put("can_edit", true).put("origin_kind", "user").remove("agent_state");
            h.call("updateComposer"); MainActivityGoalTest.ShadowClient.response = response(directory); h.io.run();
            agentConfig(h).saveDraft(new JSONObject("{model:'dsh-model'}"));
            if (verified) { h.call("updateComposer"); MainActivityGoalTest.ShadowClient.response = response(directory); h.io.run(); }
            MainActivityGoalTest.ShadowClient.calls.clear(); h.composer().input.requestFocus(); h.composer().input.setText("/"); h.call("updateComposer");
            org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            if (!verified) {
                assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty()); assertNull(h.composer().commands.prepareRow);
            } else {
                MainActivityGoalTest.ShadowClient.response = response(new JSONObject("{status:'ready',connected:true,capabilities:{commands:true}}"));
                h.io.jobs.remove(0).run(); Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
                JSONObject body = new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(0).get(2));
                assertEquals("/api/chats/chat-one/agent", MainActivityGoalTest.ShadowClient.calls.get(0).get(1));
                assertEquals(1, body.length()); assertEquals("dsh-model", body.getJSONObject("config_options").getString("model"));
                assertEquals("/", h.composer().input.getText().toString());
            }
        }
    }

    @Test public void reasoningSliderReleaseAfterParentRemovalDoesNotCrashAndUnlocksPreviousParent() {
        NativeUi ui = new NativeUi(RuntimeEnvironment.getApplication(), false, "en");
        List<Boolean> disallowHistory = new ArrayList<>();
        android.widget.LinearLayout parent = new android.widget.LinearLayout(ui.context) {
            @Override public void requestDisallowInterceptTouchEvent(boolean disallowIntercept) {
                disallowHistory.add(disallowIntercept);
                super.requestDisallowInterceptTouchEvent(disallowIntercept);
            }
        };
        parent.setOrientation(android.widget.LinearLayout.VERTICAL);
        NativeReasoningSlider slider = NativeReasoningSlider.addSection(ui, parent, "Low", "Reasoning level", "", "Less", "More", 3, 0, true, progress -> {
            parent.removeAllViews();
            return null;
        });
        layout(parent, 320);
        long down = android.os.SystemClock.uptimeMillis();
        float start = slider.getPaddingLeft(), travel = slider.getWidth() - start - slider.getPaddingRight();
        android.view.MotionEvent press = android.view.MotionEvent.obtain(down, down, android.view.MotionEvent.ACTION_DOWN,
                start, slider.getHeight() / 2f, 0);
        android.view.MotionEvent move = android.view.MotionEvent.obtain(down, down + 20, android.view.MotionEvent.ACTION_MOVE,
                start + travel, slider.getHeight() / 2f, 0);
        android.view.MotionEvent up = android.view.MotionEvent.obtain(down, down + 40, android.view.MotionEvent.ACTION_UP,
                start + travel, slider.getHeight() / 2f, 0);
        try {
            assertTrue(slider.dispatchTouchEvent(press));
            assertTrue(disallowHistory.contains(Boolean.TRUE));
            assertTrue(slider.dispatchTouchEvent(move));
            assertNull(slider.getParent());
            assertTrue(slider.dispatchTouchEvent(up));
        } finally {
            press.recycle(); move.recycle(); up.recycle();
        }
        assertEquals(Boolean.FALSE, disallowHistory.get(disallowHistory.size() - 1));
    }

    @Test public void nativeModelMenuSliderDragWhenChangeTriggersRebindDoesNotCrash() throws Exception {
        NativeUi ui = new NativeUi(RuntimeEnvironment.getApplication(), false, "en");
        JSONArray agents = new JSONArray("[{backend:'codex',installed:true,enabled:true,catalog:{models:[{model:'gpt-5',displayName:'GPT-5',supportedReasoningEfforts:[{reasoningEffort:'low'},{reasoningEffort:'medium'},{reasoningEffort:'high'}]}]}}]");
        NativeModelSelection initial = new NativeModelSelection("codex", "gpt-5", "low");
        NativeAgentModelMenu[] holder = new NativeAgentModelMenu[1];
        holder[0] = new NativeAgentModelMenu(ui, agents, initial, "codex", next -> holder[0].bind(initial));
        NativeAgentModelMenu menu = holder[0];
        NativeReasoningSlider slider = views(menu, NativeReasoningSlider.class).get(0);
        layout(menu, 320);
        long down = android.os.SystemClock.uptimeMillis();
        float start = slider.getPaddingLeft(), travel = slider.getWidth() - start - slider.getPaddingRight();
        android.view.MotionEvent press = android.view.MotionEvent.obtain(down, down, android.view.MotionEvent.ACTION_DOWN,
                start, slider.getHeight() / 2f, 0);
        android.view.MotionEvent move = android.view.MotionEvent.obtain(down, down + 20, android.view.MotionEvent.ACTION_MOVE,
                start + travel, slider.getHeight() / 2f, 0);
        android.view.MotionEvent up = android.view.MotionEvent.obtain(down, down + 40, android.view.MotionEvent.ACTION_UP,
                start + travel, slider.getHeight() / 2f, 0);
        try {
            assertTrue(slider.dispatchTouchEvent(press));
            assertTrue(slider.dispatchTouchEvent(move));
            assertNull(slider.getParent());
            assertTrue(slider.dispatchTouchEvent(up));
        } finally {
            press.recycle(); move.recycle(); up.recycle();
        }
        assertEquals(0, views(menu, NativeReasoningSlider.class).get(0).getProgress());
    }
}
