package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.os.Looper;
import android.view.View;
import java.util.List;
import java.util.Set;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;
import org.robolectric.util.ReflectionHelpers;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivityACPCommandsTest {
    private static final String BACKEND = "acp:antigravity";

    private JSONObject state() throws Exception {
        return new JSONObject("{status:'ready',connected:true,capabilities:{commands:true,config:true,media:true,library_mcp:true},config_options:[{id:'model',category:'model',type:'select',current_value:'alpha',options:[{value:'alpha',name:'Alpha'},{value:'beta',name:'Beta'}]}]}");
    }

    private JSONObject catalog(boolean ready) throws Exception {
        return new JSONObject().put("backend", BACKEND).put("modes", new JSONArray()).put("commands_ready", ready)
                .put("commandSource", "native").put("commands", ready ? new JSONArray("[{name:'plan',kind:'prompt',scope:'native'}]") : new JSONArray())
                .put("library", new JSONObject("{version:1,default_mcp_ids:['http-1'],selected_mcp_ids:['http-1'],mcps:[{id:'http-1',kind:'mcp',name:'Docs HTTP',enabled:true,transport:'http'}]}"));
    }

    private JSONObject seed(MainActivityGoalTest.Harness h, boolean existing) throws Exception {
        JSONObject created = h.chat("created-chat").put("project_id", "project-one").put("backend", BACKEND)
                .put("can_edit", true).put("origin_kind", "user");
        h.set("backend", BACKEND);
        h.set("agents", new JSONArray().put(new JSONObject().put("backend", BACKEND).put("enabled", true).put("installed", true)
                .put("capabilities", state().getJSONObject("capabilities")).put("catalog", new JSONObject().put("commands", new JSONArray()))));
        h.set("chatID", existing ? "created-chat" : ""); h.set("chat", existing ? created : null);
        h.call("invalidatePermissions"); h.set("permissionCatalog", catalog(false)); h.call("render");
        Shadows.shadowOf(Looper.getMainLooper()).idle();
        return created;
    }

    private String response(int status, JSONObject value) {
        try { return new JSONObject().put("status", status).put("body", value.toString()).toString(); }
        catch (Exception error) { throw new AssertionError(error); }
    }

    private void complete(MainActivityGoalTest.Harness h) {
        Shadows.shadowOf(Looper.getMainLooper()).idle();
        while (!h.io.jobs.isEmpty()) { h.io.jobs.remove(0).run(); Shadows.shadowOf(Looper.getMainLooper()).idle(); }
    }

    private void open(MainActivityGoalTest.Harness h, String draft) {
        h.composer().input.requestFocus(); h.composer().input.setText(draft); h.call("updateComposer");
    }

    private Set<String> keys(JSONObject body) {
        java.util.HashSet<String> result = new java.util.HashSet<>(); body.keys().forEachRemaining(result::add); return result;
    }

    @Test public void automaticDraftPreparationAdoptsChatAndPreservesTextAttachmentsCursorAndLibrarySelection() throws Exception {
        for (boolean explicitLibrary : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            JSONObject created = seed(h, false);
            Object origin = ReflectionHelpers.callInstanceMethod(h.activity, "draft");
            JSONObject library = explicitLibrary ? NativeLibraryMcps.selection(new JSONArray().put("http-1")) : null;
            ReflectionHelpers.setField(origin, "libraryMcpSelection", library);
            Class<?> type = Class.forName(MainActivity.class.getName() + "$Attachment");
            Object attachment = ReflectionHelpers.callConstructor(type, ReflectionHelpers.ClassParameter.from(String.class, "note.txt"),
                    ReflectionHelpers.ClassParameter.from(String.class, "text/plain"), ReflectionHelpers.ClassParameter.from(byte[].class, new byte[] {65}));
            List<Object> files = ReflectionHelpers.getField(origin, "files"); files.add(attachment);
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return response(200, call.get(1).equals("/api/chats") ? created : call.get(1).endsWith("/agent") ? state() : catalog(true)); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            open(h, "/ Keep the original draft"); h.composer().input.setSelection(7, 12);
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertTrue(h.<Boolean>get("acpPreparePending")); assertFalse(h.<View>get("send").isEnabled());
            h.call("sendOrStop"); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            complete(h);
            assertEquals("created-chat", h.<String>get("chatID"));
            assertSame(origin, ReflectionHelpers.callInstanceMethod(h.activity, "draft")); assertSame(attachment, files.get(0));
            assertSame(library, ReflectionHelpers.getField(origin, "libraryMcpSelection"));
            assertEquals("/ Keep the original draft", h.composer().input.getText().toString());
            assertEquals(7, h.composer().input.getSelectionStart()); assertEquals(12, h.composer().input.getSelectionEnd()); assertTrue(h.composer().input.hasFocus());
            List<List<String>> calls = MainActivityGoalTest.ShadowClient.calls;
            assertEquals(List.of("/api/chats", "/api/chats/created-chat/agent"), calls.subList(0, 2).stream().map(call -> call.get(1)).toList());
            JSONObject body = new JSONObject(calls.get(0).get(2));
            assertEquals(explicitLibrary ? Set.of("project_id", "backend", "library_mcp_ids") : Set.of("project_id", "backend"), keys(body));
            if (explicitLibrary) assertEquals("[\"http-1\"]", body.getJSONArray("library_mcp_ids").toString());
            assertEquals("{}", calls.get(1).get(2));
            assertTrue(calls.stream().anyMatch(call -> call.get(0).equals("GET") && call.get(1).startsWith("/api/permissions?") && call.get(1).contains("chat_id=created-chat")));
            assertTrue(calls.stream().noneMatch(call -> call.get(1).endsWith("/messages") || call.get(1).endsWith("/commands")));
            assertFalse(h.<Boolean>get("acpPreparePending"));
        }
    }

    private NativeAgentConfigController chooseModel(MainActivityGoalTest.Harness h) throws Exception {
        NativeAgentConfigController config = h.get("agentConfig");
        NativeAgentConfigController.ReadScope scope = ReflectionHelpers.callInstanceMethod(h.activity, "agentConfigReadScope");
        JSONObject directory = new JSONObject().put("source", "candidate").put("scope", "models")
                .put("config_options", state().getJSONArray("config_options"));
        assertTrue(config.importPreview(scope, directory, new JSONObject().put("model", "beta")));
        return config;
    }

    @Test public void preparationUsesSelectedModelClearsOnlySubmittedChoicesAndKeepsNewEdits() throws Exception {
        for (boolean edited : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            JSONObject created = seed(h, false); NativeAgentConfigController config = chooseModel(h);
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try {
                    JSONObject prepared = state(); prepared.getJSONArray("config_options").getJSONObject(0).put("current_value", "beta");
                    return response(200, call.get(1).equals("/api/chats") ? created : call.get(1).endsWith("/agent") ? prepared : catalog(true));
                } catch (Exception error) { throw new AssertionError(error); }
            };
            open(h, "/plan"); Shadows.shadowOf(Looper.getMainLooper()).idle();
            h.io.jobs.remove(0).run(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals("created-chat", h.<String>get("chatID"));
            assertFalse(h.<View>get("modelButton").isEnabled());
            if (edited) config.saveDraft(new JSONObject().put("model", "alpha"));
            complete(h);
            List<String> prepare = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/agent")).findFirst().orElseThrow();
            assertEquals("{\"config_options\":{\"model\":\"beta\"}}", prepare.get(2));
            assertEquals(edited ? "{\"model\":\"alpha\"}" : "{}", config.choices().toString());
            assertEquals("beta", h.<JSONObject>get("chat").getJSONObject("agent_state").getJSONArray("config_options").getJSONObject(0).getString("current_value"));
            assertEquals("/plan", h.composer().input.getText().toString());
        }
    }

    @Test public void failedPreparationWithSelectedModelRetainsValidatedChoicesForExplicitRetry() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            JSONObject created = seed(h, false); chooseModel(h);
            MainActivityGoalTest.ShadowClient.responder = call -> call.get(1).equals("/api/chats") ? response(200, created) : response(503, new JSONObject());
            open(h, "/plan"); complete(h); assertNotNull(h.composer().commands.prepareRow);
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try {
                    JSONObject prepared = state(); prepared.getJSONArray("config_options").getJSONObject(0).put("current_value", "beta");
                    return response(200, call.get(1).endsWith("/agent") ? prepared : catalog(true));
                } catch (Exception error) { throw new AssertionError(error); }
            };
            h.composer().commands.prepareRow.performClick(); complete(h);
            List<List<String>> prepares = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/agent")).toList();
            assertEquals(2, prepares.size()); assertEquals(prepares.get(0).get(2), prepares.get(1).get(2));
            assertEquals("{\"config_options\":{\"model\":\"beta\"}}", prepares.get(1).get(2));
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).equals("/api/chats")).count());
            assertFalse(h.<Boolean>get("acpPreparePending"));
        }
    }

    @Test public void failedPreparationRetriesExistingCreatedChatWithoutReplayingCreation() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            JSONObject created = seed(h, false);
            MainActivityGoalTest.ShadowClient.responder = call -> call.get(1).equals("/api/chats") ? response(200, created)
                    : response(503, new JSONObject());
            open(h, "/plan"); complete(h);
            assertEquals("created-chat", h.<String>get("chatID")); assertFalse(h.<Boolean>get("acpPreparePending"));
            assertNotNull(h.composer().commands.prepareRow); assertTrue(h.<Boolean>get("acpPrepareFailed"));
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return response(200, call.get(1).endsWith("/agent") ? state() : catalog(true)); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            h.composer().commands.prepareRow.performClick(); complete(h);
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).equals("/api/chats")).count());
            assertEquals(2, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/agent")).count());
            assertEquals("/plan", h.composer().input.getText().toString()); assertFalse(h.<Boolean>get("acpPreparePending"));
        }
    }

    @Test public void staleCreationAndPreparationReleasePendingWithoutAdoptingAnotherSelection() throws Exception {
        for (boolean responseAlreadyArrived : new boolean[] {false, true}) for (boolean existing : new boolean[] {false, true})
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
                JSONObject created = seed(h, existing);
                MainActivityGoalTest.ShadowClient.responder = call -> {
                    try { return response(200, call.get(1).equals("/api/chats") ? created : state()); }
                    catch (Exception error) { throw new AssertionError(error); }
                };
                open(h, "/plan"); Shadows.shadowOf(Looper.getMainLooper()).idle();
                assertTrue(h.<Boolean>get("acpPreparePending"));
                if (responseAlreadyArrived) h.io.jobs.remove(0).run();
                h.set("selectionEpoch", h.<Integer>get("selectionEpoch") + 1);
                h.set("chatID", "other-chat"); h.set("chat", h.chat("other-chat")); h.composer().input.setText("Other draft");
                complete(h);
                assertFalse(h.<Boolean>get("acpPreparePending")); assertEquals("other-chat", h.<String>get("chatID"));
                assertEquals("Other draft", h.composer().input.getText().toString());
                assertEquals(responseAlreadyArrived ? 1 : 0, MainActivityGoalTest.ShadowClient.calls.size());
            }
    }

    @Test public void knownEmptyCommandDirectoryDoesNotAutomaticallyRepeatPreparation() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            seed(h, true);
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return response(200, call.get(1).endsWith("/agent") ? state() : catalog(true).put("commands", new JSONArray())); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            open(h, "/"); complete(h); h.call("updateComposer"); complete(h);
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/agent")).count());
            assertEquals(0, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).equals("/api/chats")).count());
            assertNull(h.composer().commands.prepareRow); assertFalse(h.<Boolean>get("acpPreparePending"));
        }
    }

    @Test public void clientWikiLibraryMenusAndReadOnlyDraftsNeverCreateOrPrepare() throws Exception {
        for (String text : List.of("/wiki", "/wiki create", "/mcps", "/library:audit"))
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
                seed(h, false); open(h, text); complete(h);
                assertEquals(text, "", h.<String>get("chatID")); assertTrue(text, MainActivityGoalTest.ShadowClient.calls.isEmpty());
            }
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            seed(h, false); h.<JSONArray>get("projects").getJSONObject(0).put("can_create", false);
            open(h, "/plan"); complete(h); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }
}
