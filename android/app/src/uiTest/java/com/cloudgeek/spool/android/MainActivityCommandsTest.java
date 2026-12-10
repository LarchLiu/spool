package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.os.Looper;
import java.util.List;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;

/** Production composer/catalog/dispatch contract, replacing only the Go transport. */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivityCommandsTest {
    private String response(int status, JSONObject body) {
        try { return new JSONObject().put("status", status).put("body", body.toString()).toString(); }
        catch (Exception error) { throw new AssertionError(error); }
    }
    private void commands(MainActivityGoalTest.Harness h, String json) throws Exception {
        h.<JSONObject>get("permissionCatalog").put("commands", new JSONArray(json)); h.call("updateComposer");
    }
    private JSONObject modes() throws Exception {
        return new JSONObject("{current:'ask',modes:[{id:'ask',available:true}],commands:[{name:'plan',kind:'control'}]}");
    }
    private void complete(MainActivityGoalTest.Harness h) {
        while (!h.io.jobs.isEmpty()) { h.io.jobs.remove(0).run(); Shadows.shadowOf(Looper.getMainLooper()).idle(); }
    }

    private String emptyMessage(MainActivityGoalTest.Harness h) {
        assertTrue(h.composer().commands.menu.isShowing());
        assertTrue(agentOptions(h).isEmpty());
        return ((android.widget.TextView) h.composer().commands.menu.content.getChildAt(0)).getText().toString();
    }

    private List<NativeSlashCommandMenu> agentOptions(MainActivityGoalTest.Harness h) {
        return h.composer().commands.options.stream().filter(row -> !row.title.getText().toString().equals("Wiki")).toList();
    }

    private JSONObject library(MainActivityGoalTest.Harness h) throws Exception {
        JSONObject library = new JSONObject("{version:1,mcps:[{id:'project',kind:'mcp',name:'Project tools',enabled:true},{id:'extra',kind:'mcp',name:'Extra tools',enabled:true},{id:'off',kind:'mcp',name:'Disabled',enabled:false}],default_mcp_ids:['project'],selected_mcp_ids:['project']}");
        h.<JSONObject>get("permissionCatalog").put("library", library);
        JSONObject chat = h.get("chat"); if (chat != null) chat.put("library_mcp_selection", JSONObject.NULL);
        h.call("updateComposer"); return library;
    }
    private void toggle(MainActivityGoalTest.Harness h, String id, boolean selected) {
        org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "toggleLibraryMcp",
                org.robolectric.util.ReflectionHelpers.ClassParameter.from(String.class, id),
                org.robolectric.util.ReflectionHelpers.ClassParameter.from(boolean.class, selected));
    }
    private JSONObject selection(MainActivityGoalTest.Harness h) {
        return org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "libraryMcpSelection");
    }
    private NativeSlashCommandMenu mcpRow(MainActivityGoalTest.Harness h, String name) {
        return h.composer().commands.options.stream().filter(row -> row.title.getText().toString().equals(name)).findFirst().orElseThrow();
    }

    @Test public void newChatMcpDraftDoesNotCreateUntilSendAndExplicitEmptyOnlyAffectsCreation() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            library(h); h.composer().input.setText("ordinary draft");
            toggle(h, "extra", true); assertEquals("[\"project\",\"extra\"]", selection(h).getJSONArray("ids").toString());
            toggle(h, "project", false); toggle(h, "extra", false);
            assertEquals("[]", selection(h).getJSONArray("ids").toString());
            toggle(h, "off", true); assertEquals("[]", selection(h).getJSONArray("ids").toString());
            assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            assertEquals("ordinary draft", h.composer().input.getText().toString()); assertEquals("", h.<String>get("chatID"));
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return response(call.get(1).equals("/api/chats") ? 200 : 409,
                        call.get(1).equals("/api/chats") ? h.chat("created").put("library_mcp_selection", NativeLibraryMcps.selection(new JSONArray()))
                                : new JSONObject().put("error", "Fixture rejection")); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            h.send("hello"); complete(h);
            List<String> create = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).equals("/api/chats")).findFirst().orElseThrow();
            assertEquals("[]", new JSONObject(create.get(2)).getJSONArray("library_mcp_ids").toString());
            JSONObject message = new JSONObject(MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/messages")).findFirst().orElseThrow().get(2));
            assertFalse(message.has("library_mcp_ids")); assertFalse(message.has("library_mcp_selection")); assertEquals("hello", message.getString("message"));
        }
    }

    @Test public void restoredAndLegacyDraftsOmitOptionalCreationFieldAndKeepExistingSkills() throws Exception {
        for (boolean legacy : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            JSONObject catalog = library(h);
            if (legacy) { catalog.put("version", 2); h.call("updateComposer"); assertNull(h.composer().commands.libraryStatus); }
            else { toggle(h, "extra", true); h.call("restoreLibraryMcpDefaults"); assertNull(selection(h)); }
            MainActivityGoalTest.ShadowClient.response = response(409, new JSONObject().put("error", "Fixture rejection"));
            h.send("hello"); complete(h);
            JSONObject create = new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(0).get(2)); assertFalse(create.has("library_mcp_ids"));
        }
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            commands(h, "[{name:'library:docs-id',displayName:'Docs',kind:'skill',scope:'library',pluginId:'docs-id'}]");
            h.composer().input.requestFocus(); h.composer().input.setText("/Docs"); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals("Library", h.composer().commands.options.get(0).source.getText().toString());
            h.composer().commands.options.get(0).performClick(); assertEquals("/library:docs-id ", h.composer().input.getText().toString());
            assertTrue(h.io.jobs.isEmpty()); h.call("sendOrStop"); complete(h);
            JSONObject message = new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(0).get(2)); assertEquals("/library:docs-id ", message.getString("message"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/commands")));
        }
    }

    @Test public void mcpMenuRowsMatchActualWebCheckedActiveDefaultAndUnavailableSemantics() throws Exception {
        JSONObject fixture;
        try (java.io.InputStream input = getClass().getResourceAsStream("/web-behavior.json")) {
            fixture = new JSONObject(new String(input.readAllBytes(), java.nio.charset.StandardCharsets.UTF_8));
        }
        JSONArray cases = fixture.getJSONArray("libraryMcpCases"); assertTrue(cases.length() >= 3);
        for (int c = 0; c < cases.length(); c++) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject sample = cases.getJSONObject(c), catalog = sample.getJSONObject("catalog"), expected = sample.getJSONObject("expected");
            h.<JSONObject>get("permissionCatalog").put("library", catalog);
            if (sample.has("selection")) h.<JSONObject>get("chat").put("library_mcp_selection", sample.get("selection"));
            else h.<JSONObject>get("chat").remove("library_mcp_selection");
            if (sample.getBoolean("pending")) {
                String key = org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "libraryMcpWriteKey");
                h.<java.util.Set<String>>get("libraryMcpWrites").add(key);
            }
            h.call("updateComposer"); h.composer().commands.openLibrary(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertTrue(sample.getString("id"), h.composer().commands.menu.isShowing());
            assertEquals(expected.getJSONArray("selected").toString(), NativeLibraryMcps.selected(catalog, selection(h)).toString());
            for (int step = 0; step < sample.getInt("activeIndex"); step++) {
                android.view.KeyEvent down = new android.view.KeyEvent(0, 0, android.view.KeyEvent.ACTION_DOWN, android.view.KeyEvent.KEYCODE_DPAD_DOWN, 0);
                assertTrue(h.composer().input.dispatchKeyEvent(down));
                assertTrue(h.composer().input.dispatchKeyEvent(android.view.KeyEvent.changeAction(down, android.view.KeyEvent.ACTION_UP)));
            }
            JSONArray rows = expected.getJSONArray("rows"); assertEquals(rows.length() + 1, h.composer().commands.options.size());
            for (int i = 0; i < rows.length(); i++) {
                JSONObject row = rows.getJSONObject(i); NativeSlashCommandMenu nativeRow = h.composer().commands.options.get(i);
                String label = sample.getString("id") + "/" + row.getString("name");
                assertEquals(label, row.getString("title"), nativeRow.title.getText().toString());
                assertEquals(label, row.getString("detail"), nativeRow.detail.getText().toString());
                assertEquals(label, row.getString("source"), nativeRow.source.getText().toString());
                assertEquals(label, row.getBoolean("checked"), nativeRow.createAccessibilityNodeInfo().isChecked());
                assertEquals(label, row.getBoolean("active"), nativeRow.isSelected());
                assertEquals(label, row.getBoolean("enabled"), nativeRow.isEnabled());
            }
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }

    @Test public void missingChatSelectionFallsBackToDiscoveryButExplicitNullInheritsDefaults() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject catalog = library(h); catalog.put("selected_mcp_ids", new JSONArray("['extra']"));
            h.<JSONObject>get("chat").remove("library_mcp_selection"); h.call("updateComposer");
            assertEquals("[\"extra\"]", selection(h).getJSONArray("ids").toString());
            h.composer().commands.openLibrary(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertFalse(mcpRow(h, "Project tools").checked); assertTrue(mcpRow(h, "Extra tools").checked);
            h.<JSONObject>get("chat").put("library_mcp_selection", JSONObject.NULL); h.call("updateComposer");
            assertNull(selection(h)); assertTrue(mcpRow(h, "Project tools").checked); assertFalse(mcpRow(h, "Extra tools").checked);
        }
    }

    @Test public void restoringMcpsAdoptsChangedProjectDefaultsInPickerAndNextDraft() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject catalog = library(h), chat = h.get("chat");
            chat.put("library_mcp_selection", new JSONObject("{ids:['project','extra']}"));
            h.composer().input.setText("working draft"); h.call("updateComposer");
            MainActivityGoalTest.ShadowClient.response = response(200, new JSONObject("{library_mcp_selection:null,selected_mcp_ids:['extra']}"));
            h.composer().commands.openLibrary(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            mcpRow(h, "Restore project defaults").performClick(); complete(h);
            assertTrue(chat.isNull("library_mcp_selection")); assertNull(selection(h));
            assertEquals("[\"extra\"]", catalog.getJSONArray("selected_mcp_ids").toString());
            assertEquals("[\"extra\"]", catalog.getJSONArray("default_mcp_ids").toString());
            assertFalse(mcpRow(h, "Project tools").createAccessibilityNodeInfo().isChecked());
            assertTrue(mcpRow(h, "Extra tools").createAccessibilityNodeInfo().isChecked());
            assertEquals("Library", mcpRow(h, "Project tools").source.getText().toString());
            assertEquals("Project default", mcpRow(h, "Extra tools").source.getText().toString());
            assertEquals("working draft", h.composer().input.getText().toString());
            assertEquals("DELETE", MainActivityGoalTest.ShadowClient.calls.get(0).get(0));
            MainActivityGoalTest.ShadowClient.response = response(200, new JSONObject("{library_mcp_selection:{ids:[]},selected_mcp_ids:[]}"));
            mcpRow(h, "Extra tools").performClick(); complete(h);
            JSONObject write = new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(1).get(2));
            assertEquals("extra", write.getString("id")); assertFalse(write.getBoolean("selected"));
            assertEquals("[\"extra\"]", catalog.getJSONArray("default_mcp_ids").toString());
            h.set("chatID", ""); h.set("chat", null); h.call("updateComposer");
            h.composer().commands.openLibrary(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertFalse(mcpRow(h, "Project tools").checked); assertTrue(mcpRow(h, "Extra tools").checked);
            assertEquals(2, MainActivityGoalTest.ShadowClient.calls.size()); assertTrue(h.io.jobs.isEmpty());
        }
    }

    @Test public void typedMcpsOpensLocalPickerBeforeSendQueueAndSteer() throws Exception {
        for (String state : new String[] {"new", "idle", "running"})
            for (String entry : new String[] {"button", "submit", "ctrl-enter", "alt-enter", "queue", "steer"}) {
                if (!state.equals("running") && (entry.equals("queue") || entry.equals("steer"))) continue;
                try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(!state.equals("new"))) {
                    library(h); JSONObject original = h.get("chat");
                    if (state.equals("running")) original.put("status", "running").put("turns", new JSONArray("[{id:'live',status:'running'}]"));
                    String text = entry.equals("ctrl-enter") ? "/mcps" : " \t/MCPS \n";
                    h.composer().input.requestFocus(); h.composer().input.setText(text); h.call("updateComposer");
                    if (entry.equals("button")) { assertTrue(h.composer().send.isEnabled()); h.composer().send.performClick(); }
                    else if (entry.equals("submit")) h.call("sendOrStop");
                    else if (entry.equals("queue")) h.composer().commands.queue.run();
                    else if (entry.equals("steer")) h.composer().commands.steer.run();
                    else {
                        int modifiers = entry.equals("ctrl-enter") ? android.view.KeyEvent.META_CTRL_ON : android.view.KeyEvent.META_ALT_ON;
                        android.view.KeyEvent down = new android.view.KeyEvent(0, 0, android.view.KeyEvent.ACTION_DOWN, android.view.KeyEvent.KEYCODE_ENTER, 0, modifiers);
                        assertTrue(h.composer().input.dispatchKeyEvent(down));
                        assertTrue(h.composer().input.dispatchKeyEvent(android.view.KeyEvent.changeAction(down, android.view.KeyEvent.ACTION_UP)));
                    }
                    Shadows.shadowOf(Looper.getMainLooper()).idle();
                    assertTrue(state + "/" + entry, h.composer().commands.menu.isShowing());
                    assertTrue(mcpRow(h, "Project tools").createAccessibilityNodeInfo().isChecked());
                    assertFalse(mcpRow(h, "Extra tools").createAccessibilityNodeInfo().isChecked());
                    assertEquals("/", h.composer().input.getText().toString()); assertEquals("", h.<String>get("goalError"));
                    h.call("sendOrStop");
                    assertTrue(h.composer().commands.menu.isShowing()); assertEquals("", h.<String>get("goalError"));
                    android.view.KeyEvent escape = new android.view.KeyEvent(0, 0, android.view.KeyEvent.ACTION_DOWN, android.view.KeyEvent.KEYCODE_ESCAPE, 0);
                    assertTrue(h.composer().input.dispatchKeyEvent(escape));
                    assertTrue(h.composer().input.dispatchKeyEvent(android.view.KeyEvent.changeAction(escape, android.view.KeyEvent.ACTION_UP)));
                    Shadows.shadowOf(Looper.getMainLooper()).idle();
                    assertEquals("", h.composer().input.getText().toString()); assertFalse(h.composer().commands.menu.isShowing());
                    assertSame(original, h.get("chat")); assertNull(h.get("pendingSend")); assertFalse(h.<Boolean>get("busy"));
                    assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
                }
            }
    }

    @Test public void mcpsKeepsAttachmentsAndPostingDoesNotDispatchTheCommand() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            library(h);
            Class<?> type = Class.forName("com.cloudgeek.spool.android.MainActivity$Attachment");
            Object file = org.robolectric.util.ReflectionHelpers.callConstructor(type,
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(String.class, "note.txt"),
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(String.class, "text/plain"),
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(byte[].class, new byte[] {65}));
            Object draft = org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "draft");
            List<Object> files = org.robolectric.util.ReflectionHelpers.getField(draft, "files"); files.add(file);
            h.send("/mcps "); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertTrue(h.composer().commands.menu.isShowing()); assertNotNull(mcpRow(h, "Project tools"));
            assertEquals(List.of(file), files); assertEquals("/", h.composer().input.getText().toString());
            h.composer().commands.menu.dismiss(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals("", h.composer().input.getText().toString()); assertEquals(List.of(file), files);
            h.composer().input.setText("/mcps "); h.set("busy", true); h.call("updateComposer");
            assertFalse(h.composer().send.isEnabled()); assertFalse(h.composer().commands.menu.isShowing());
            android.view.KeyEvent down = new android.view.KeyEvent(0, 0, android.view.KeyEvent.ACTION_DOWN, android.view.KeyEvent.KEYCODE_ENTER, 0, android.view.KeyEvent.META_CTRL_ON);
            assertTrue(h.composer().input.dispatchKeyEvent(down));
            assertTrue(h.composer().input.dispatchKeyEvent(android.view.KeyEvent.changeAction(down, android.view.KeyEvent.ACTION_UP)));
            h.call("sendOrStop"); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertFalse(h.composer().commands.menu.isShowing()); assertEquals(List.of(file), files);
            h.set("busy", false); h.set("delivering", true);
            h.set("deliveryGeneration", h.<Integer>get("generation")); h.set("deliveryAuth", h.<Integer>get("authEpoch"));
            h.call("sendOrStop"); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertFalse(h.composer().commands.menu.isShowing()); assertEquals("", h.<String>get("goalError"));
            assertEquals("/mcps ", h.composer().input.getText().toString()); assertEquals(List.of(file), files);
            assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }

    @Test public void readOnlyAndDelegatedChildrenLoseMcpControlsAndRejectStaleActions() throws Exception {
        for (String state : new String[] {"read-only", "delegated", "legacy-child", "editable-child"})
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                library(h); JSONObject chat = h.get("chat");
                h.composer().input.setText("retained draft"); h.composer().commands.openLibrary(); Shadows.shadowOf(Looper.getMainLooper()).idle();
                NativeSlashCommandMenu stale = mcpRow(h, "Extra tools"); assertTrue(stale.isEnabled());
                chat.put("can_control", true).put("can_edit", state.equals("editable-child"));
                if (!state.equals("read-only")) chat.put("origin_kind", "agent_delegation");
                if (state.equals("legacy-child")) chat.remove("can_edit");
                chat.put("status", "running").put("turns", new JSONArray("[{id:'live',status:'running'}]"));
                h.call("updateComposer");
                assertNull(state, h.composer().commands.libraryStatus); assertFalse(h.composer().commands.menu.isShowing());
                h.composer().commands.openLibrary(); assertFalse(h.composer().commands.menu.isShowing());
                stale.performClick(); toggle(h, "extra", true); h.call("restoreLibraryMcpDefaults");
                assertTrue(state, h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
                assertNull(selection(h)); assertEquals("retained draft", h.composer().input.getText().toString());
                assertTrue(chat.getBoolean("can_control")); assertEquals("running", chat.getString("status"));
            }
    }

    @Test public void nativeSkillNamedMcpsUsesItsServerTokenInsteadOfTheLocalPicker() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            library(h); commands(h, "[{name:'skill:mcps:0123456789ab',displayName:'mcps',kind:'skill',scope:'user'}]");
            h.composer().input.requestFocus(); h.composer().input.setText("/mcps"); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals(2, h.composer().commands.options.size());
            mcpRow(h, "mcps").performClick(); assertEquals("/skill:mcps:0123456789ab ", h.composer().input.getText().toString());
            MainActivityGoalTest.ShadowClient.response = response(409, new JSONObject().put("error", "Fixture rejection"));
            h.call("sendOrStop"); complete(h);
            List<String> message = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/messages")).findFirst().orElseThrow();
            assertEquals("/skill:mcps:0123456789ab ", new JSONObject(message.get(2)).getString("message"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/commands") || call.get(1).endsWith("/library-mcps")));
            assertNull(selection(h));
        }
    }

    @Test public void runningMcpWritesAreSerializedAuthoritativeAndRestoreNullWithoutTouchingTurns() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            library(h); JSONObject chat = h.get("chat");
            chat.put("can_edit", true).put("status", "running").put("turns", new JSONArray("[{id:'live',status:'running'}]"));
            h.composer().input.setText("working draft"); h.call("updateComposer");
            JSONArray turns = chat.getJSONArray("turns");
            MainActivityGoalTest.ShadowClient.response = response(200, new JSONObject("{library_mcp_selection:{ids:['extra']},selected_mcp_ids:['extra']}"));
            toggle(h, "project", false); toggle(h, "extra", true); assertEquals(1, h.io.jobs.size()); assertNull(selection(h));
            complete(h); assertEquals("[\"extra\"]", selection(h).getJSONArray("ids").toString());
            List<String> write = MainActivityGoalTest.ShadowClient.calls.get(0); assertEquals("PUT", write.get(0)); assertEquals("/api/chats/chat-one/library-mcps", write.get(1));
            JSONObject body = new JSONObject(write.get(2)); assertEquals(2, body.length()); assertEquals("project", body.getString("id")); assertFalse(body.getBoolean("selected"));
            assertSame(turns, chat.getJSONArray("turns")); assertEquals("working draft", h.composer().input.getText().toString());
            MainActivityGoalTest.ShadowClient.calls.clear(); MainActivityGoalTest.ShadowClient.response = response(503, new JSONObject().put("error", "Selection unavailable"));
            toggle(h, "extra", false); complete(h); assertEquals("[\"extra\"]", selection(h).getJSONArray("ids").toString());
            assertEquals("Selection unavailable", h.<String>get("goalError"));
            MainActivityGoalTest.ShadowClient.calls.clear(); MainActivityGoalTest.ShadowClient.response = response(200, new JSONObject("{library_mcp_selection:null,selected_mcp_ids:['project']}"));
            h.call("restoreLibraryMcpDefaults"); complete(h); assertNull(selection(h)); assertTrue(chat.has("library_mcp_selection")); assertTrue(chat.isNull("library_mcp_selection"));
            assertEquals("DELETE", MainActivityGoalTest.ShadowClient.calls.get(0).get(0)); assertEquals("", MainActivityGoalTest.ShadowClient.calls.get(0).get(2));
            assertSame(turns, chat.getJSONArray("turns")); assertEquals("running", chat.getString("status"));
        }
    }

    @Test public void mcpResponseAdoptsOptionalRevisionAndLegacyResponsesKeepTheirPreviousBehavior() throws Exception {
        for (boolean legacy : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            library(h); h.<JSONObject>get("chat").put("updated_at", legacy ? 100 : 3);
            h.set("chats", new JSONArray().put(NativeChatState.copy(h.get("chat"))));
            JSONObject response = new JSONObject("{library_mcp_selection:{ids:['extra']},selected_mcp_ids:['extra']}");
            if (!legacy) response.put("updated_at", 20);
            MainActivityGoalTest.ShadowClient.response = response(200, response);
            toggle(h, "extra", true); complete(h);
            assertEquals("[\"extra\"]", selection(h).getJSONArray("ids").toString());
            assertEquals(legacy ? 100 : 20, h.<JSONObject>get("chat").getLong("updated_at"));
            assertEquals(legacy ? 100 : 20, h.<JSONArray>get("chats").getJSONObject(0).getLong("updated_at"));
            assertEquals("[\"extra\"]", h.<JSONObject>get("permissionCatalog").getJSONObject("library").getJSONArray("selected_mcp_ids").toString());
            JSONObject stale = new JSONObject("{id:'chat-one',updated_at:2,library_mcp_selection:null}");
            assertSame(h.get("chat"), NativeChatState.event(h.get("chat"), "metadata", stale));
        }
    }

    @Test public void delayedMcpWriteCannotOverwriteNewerMetadataAndRefreshesAuthoritativeState() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject originalCatalog = library(h); h.<JSONObject>get("chat").put("updated_at", 1);
            JSONObject freshCatalog = NativeChatState.copy(originalCatalog).put("selected_mcp_ids", new JSONArray("['extra']"));
            JSONObject fresh = h.chat("chat-one").put("updated_at", 20).put("library_mcp_selection", new JSONObject("{ids:['extra']}"));
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return response(200, call.get(1).endsWith("/library-mcps")
                        ? new JSONObject("{library_mcp_selection:{ids:[]},selected_mcp_ids:[],updated_at:10}")
                        : call.get(1).startsWith("/api/permissions?") ? modes().put("library", freshCatalog) : fresh); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            toggle(h, "project", false); h.io.jobs.remove(0).run();
            h.set("chat", NativeChatState.event(h.get("chat"), "metadata", fresh)); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals("[\"extra\"]", selection(h).getJSONArray("ids").toString());
            assertEquals(20, h.<JSONObject>get("chat").getLong("updated_at"));
            assertEquals("[\"project\"]", originalCatalog.getJSONArray("selected_mcp_ids").toString());
            assertNull(h.get("permissionCatalog")); assertEquals(2, h.io.jobs.size());
            complete(h);
            assertEquals("[\"extra\"]", selection(h).getJSONArray("ids").toString()); assertEquals(20, h.<JSONObject>get("chat").getLong("updated_at"));
            assertEquals("[\"extra\"]", h.<JSONObject>get("permissionCatalog").getJSONObject("library").getJSONArray("selected_mcp_ids").toString());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().anyMatch(call -> call.get(0).equals("GET") && call.get(1).equals("/api/chats/chat-one")));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().anyMatch(call -> call.get(1).startsWith("/api/permissions?")));
        }
    }

    @Test public void mcpRecoveryReadAlsoRejectsMetadataThatArrivesAfterItStarts() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject catalog = library(h); h.<JSONObject>get("chat").put("updated_at", 1);
            JSONObject middle = h.chat("chat-one").put("updated_at", 20).put("library_mcp_selection", new JSONObject("{ids:['extra']}"));
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return response(200, call.get(1).endsWith("/library-mcps")
                        ? new JSONObject("{library_mcp_selection:{ids:[]},selected_mcp_ids:[],updated_at:10}")
                        : call.get(1).startsWith("/api/permissions?") ? modes().put("library", catalog) : middle); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            toggle(h, "project", false); h.io.jobs.remove(0).run();
            h.set("chat", NativeChatState.event(h.get("chat"), "metadata", middle)); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals(2, h.io.jobs.size()); h.io.jobs.remove(0).run(); h.io.jobs.remove(0).run();
            JSONObject newer = new JSONObject("{id:'chat-one',updated_at:30,library_mcp_selection:{ids:['project','extra']}}");
            h.set("chat", NativeChatState.event(h.get("chat"), "metadata", newer)); Shadows.shadowOf(Looper.getMainLooper()).idle(); complete(h);
            assertEquals(30, h.<JSONObject>get("chat").getLong("updated_at"));
            assertEquals("[\"project\",\"extra\"]", selection(h).getJSONArray("ids").toString());
            assertEquals("", h.<String>get("goalError"));
        }
    }

    @Test public void mcpResponsesCannotCrossChatServerUserClientOrSessionBoundaries() throws Exception {
        for (String boundary : new String[] {"chat", "server", "user", "client", "session", "selection"}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            library(h); MainActivityGoalTest.ShadowClient.response = response(200, new JSONObject("{library_mcp_selection:{ids:[]},selected_mcp_ids:[]}"));
            toggle(h, "project", false); h.io.jobs.remove(0).run();
            switch (boundary) {
                case "chat": h.set("chatID", "chat-two"); h.set("selectionEpoch", h.<Integer>get("selectionEpoch") + 1); h.set("chat", h.chat("chat-two").put("library_mcp_selection", JSONObject.NULL)); break;
                case "server": h.<ServerProfiles>get("serverProfiles").selected = "other"; break;
                case "user": h.set("user", new JSONObject().put("id", "other")); break;
                case "client": h.set("client", new spoolnet.Client("unused", "https://other.invalid")); break;
                case "session": h.set("authEpoch", h.<Integer>get("authEpoch") + 1); break;
                case "selection": h.set("selectionEpoch", h.<Integer>get("selectionEpoch") + 1); break;
            }
            h.composer().input.setText("other draft"); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertNull(boundary, selection(h)); assertEquals("other draft", h.composer().input.getText().toString()); assertEquals("", h.<String>get("goalError"));
            if (boundary.equals("selection")) {
                h.composer().commands.openLibrary(); Shadows.shadowOf(Looper.getMainLooper()).idle(); assertTrue(mcpRow(h, "Project tools").isEnabled());
            }
        }
    }

    @Test public void wikiExpandsLocallyAndUsesTheMessageRouteOnlyAfterExplicitSend() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.send("/wiki");
            assertEquals("/wiki ", h.composer().input.getText().toString());
            assertTrue(h.io.jobs.isEmpty());
            h.send("/wiki ask");
            assertEquals("Enter a question for Wiki", h.<String>get("goalError"));
            assertTrue(h.io.jobs.isEmpty());
            h.send("/wiki assess");
            assertEquals("Describe the change to assess", h.<String>get("goalError"));
            assertTrue(h.io.jobs.isEmpty());
            h.send("/wiki revise");
            assertEquals("Describe how to revise the Wiki", h.<String>get("goalError"));
            assertTrue(h.io.jobs.isEmpty());
            String text = "/wiki revise Clarify roles\nInclude Android entry differences";
            h.send(text); complete(h);
            List<List<String>> messages = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/messages")).toList();
            assertEquals(1, messages.size());
            assertEquals(text, new JSONObject(messages.get(0).get(2)).getString("message"));
        }
    }

    @Test public void missingServerCatalogShowsUpgradeMessageAndRecoversWhenDevServerProvidesCommands() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.<JSONArray>get("agents").getJSONObject(0).getJSONObject("catalog").remove("commands");
            h.composer().input.requestFocus(); h.composer().input.setText("/");
            JSONObject legacy = modes(); legacy.remove("commands");
            MainActivityGoalTest.ShadowClient.response = response(200, legacy);
            h.call("loadPermissions"); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals("Loading agent commands…", emptyMessage(h));
            complete(h);
            String upgrade = "This server does not provide an agent command catalog. Update Spool on the server.";
            assertEquals(upgrade, emptyMessage(h));
            MainActivityGoalTest.ShadowClient.calls.clear(); h.send("/plan");
            assertEquals(upgrade, h.<String>get("goalError"));
            assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());

            MainActivityGoalTest.ShadowClient.response = response(200, modes());
            h.call("loadPermissions"); complete(h); h.composer().input.setText("/");
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals(1, agentOptions(h).size());
            assertEquals("Plan mode", agentOptions(h).get(0).title.getText().toString());
            commands(h, "[]"); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertTrue(agentOptions(h).isEmpty());
            assertTrue(h.composer().commands.options.stream().anyMatch(row -> row.title.getText().toString().equals("Wiki")));
        }
    }

    @Test public void discoveryFailureHasItsOwnMessageAndRetainsSavedCommandFallback() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject catalog = h.<JSONArray>get("agents").getJSONObject(0).getJSONObject("catalog");
            JSONArray saved = catalog.getJSONArray("commands"); catalog.remove("commands");
            h.composer().input.requestFocus(); h.composer().input.setText("/");
            MainActivityGoalTest.ShadowClient.response = response(503, new JSONObject().put("error", "Discovery unavailable"));
            h.call("loadPermissions"); complete(h);
            assertEquals("Could not load agent commands. Check project permissions and retry.", emptyMessage(h));
            catalog.put("commands", saved); h.call("updateComposer");
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals(3, agentOptions(h).size());
        }
    }

    @Test public void projectCatalogOverridesSavedCommandsAndSwitchesWithTheAgent() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.composer().input.requestFocus(); h.composer().input.setText("/");
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals(3, agentOptions(h).size());
            MainActivityGoalTest.ShadowClient.response = response(200, modes().put("commands", new JSONArray("[{name:'repo:check',displayName:'Project check',kind:'skill',description:'Verify tests',scope:'repo'}]")));
            h.call("loadPermissions"); complete(h);
            assertTrue(MainActivityGoalTest.ShadowClient.calls.get(0).get(1).contains("project_id=project-one&backend=codex&chat_id=chat-one"));
            MainActivityGoalTest.ShadowClient.calls.clear();
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals(1, agentOptions(h).size());
            assertEquals("Project check", agentOptions(h).get(0).title.getText().toString());
            assertEquals("Project", agentOptions(h).get(0).source.getText().toString());
            agentOptions(h).get(0).performClick();
            assertEquals("/repo:check ", h.composer().input.getText().toString());
            commands(h, "[]"); h.send("/repo:check");
            assertEquals("No matching agent commands", h.<String>get("goalError")); assertTrue(h.io.jobs.isEmpty());
            h.set("backend", "claude"); h.set("permissionCatalog", modes().put("commands", new JSONArray("[{name:'code-review',kind:'prompt',aliases:['review']}]")));
            h.set("agents", new JSONArray("[{backend:'claude',enabled:true,installed:true}]") );
            h.composer().input.setText("/rev"); h.call("updateComposer"); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals(1, h.composer().commands.options.size());
            assertEquals("Code review", h.composer().commands.options.get(0).title.getText().toString());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }

    @Test public void controlsUseCommandsEndpointAndPreserveNewerDraftsWithoutTurns() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            commands(h, "[{name:'plan',kind:'control',aliases:['p']}]");
            JSONObject original = h.get("chat");
            JSONObject result = new JSONObject().put("message", "Plan enabled").put("model", "new-model").put("reasoning_effort", "high").put("permission_mode", "ask");
            MainActivityGoalTest.ShadowClient.responder = call -> response(200, call.get(1).endsWith("/commands") ? result : uncheckedModes());
            h.send("/p"); assertTrue(h.<Boolean>get("busy")); assertNull(h.get("pendingSend"));
            h.composer().input.setText("A newer draft"); complete(h);
            List<String> call = MainActivityGoalTest.ShadowClient.calls.get(0);
            assertEquals("/api/chats/chat-one/commands", call.get(1)); assertEquals("/plan", new JSONObject(call.get(2)).getString("command"));
            assertEquals("test-csrf", call.get(3)); assertEquals("en", call.get(4));
            assertEquals("Plan enabled", h.<String>get("goalNotice")); assertEquals("new-model", h.<String>get("model"));
            assertEquals("high", h.<String>get("effort")); assertEquals("A newer draft", h.composer().input.getText().toString());
            assertSame(original, h.get("chat")); assertEquals(0, original.getJSONArray("turns").length()); assertFalse(h.<Boolean>get("busy"));
        }
    }

    private JSONObject uncheckedModes() {
        try { return modes(); } catch (Exception error) { throw new AssertionError(error); }
    }

    @Test public void aLocalControlCanCreateANewChatWithoutAnOptimisticTurn() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try {
                    return response(200, call.get(1).equals("/api/chats") ? h.chat("created").put("project_id", "project-one")
                            : call.get(1).endsWith("/commands") ? new JSONObject("{message:'Plan enabled',model:'',reasoning_effort:'',permission_mode:'ask'}")
                            : call.get(1).contains("/permissions") ? modes() : h.chat("created").put("project_id", "project-one"));
                } catch (Exception error) { throw new AssertionError(error); }
            };
            h.send("/plan"); assertNull(h.get("pendingSend")); complete(h);
            assertEquals("created", h.<String>get("chatID")); assertEquals("Plan enabled", h.<String>get("goalNotice"));
            assertEquals("", h.composer().input.getText().toString()); assertEquals(0, h.<JSONObject>get("chat").getJSONArray("turns").length());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/messages")));
        }
    }

    @Test public void changingSelectionDuringCreationNeverDispatchesTheCommandInTheNextChat() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            MainActivityGoalTest.ShadowClient.response = response(200, h.chat("created").put("project_id", "project-one"));
            h.send("/plan"); h.io.jobs.remove(0).run();
            h.set("selectionEpoch", h.<Integer>get("selectionEpoch") + 1); h.set("chatID", "chat-two"); h.set("chat", h.chat("chat-two"));
            h.composer().input.setText("Other draft"); Shadows.shadowOf(Looper.getMainLooper()).idle(); complete(h);
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size()); assertEquals("/api/chats", MainActivityGoalTest.ShadowClient.calls.get(0).get(1));
            assertEquals("chat-two", h.<String>get("chatID")); assertEquals("Other draft", h.composer().input.getText().toString());
            assertEquals("", h.<String>get("goalNotice")); assertFalse(h.<Boolean>get("busy"));
        }
    }

    @Test public void promptsSkillsAndPlanTasksRetainTheStreamingMessageRoute() throws Exception {
        for (String text : new String[] {"/review main", "/plan fix tests", "/repo:check verify"}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            commands(h, "[{name:'review',kind:'prompt'},{name:'plan',kind:'control'},{name:'repo:check',kind:'skill'}]");
            MainActivityGoalTest.ShadowClient.response = response(409, new JSONObject().put("error", "Fixture rejection"));
            h.send(text); assertNotNull(h.get("pendingSend")); complete(h);
            List<List<String>> messages = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/messages")).toList();
            assertEquals(1, messages.size());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/commands")));
            List<String> call = messages.get(0);
            assertEquals("/api/chats/chat-one/messages", call.get(1)); assertEquals(text, new JSONObject(call.get(2)).getString("message"));
            assertEquals(text, h.composer().input.getText().toString());
        }
    }

    @Test public void staleResponsesRevokedSessionsAndErrorsCannotMutateTheNextSelection() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.send("/plan"); h.set("selectionEpoch", h.<Integer>get("selectionEpoch") + 1);
            h.set("chatID", "chat-two"); h.set("chat", h.chat("chat-two")); h.composer().input.setText("Other draft"); complete(h);
            assertEquals("", h.<String>get("goalNotice")); assertEquals("Other draft", h.composer().input.getText().toString());
            MainActivityGoalTest.ShadowClient.response = response(409, new JSONObject().put("error", "Plan unavailable"));
            h.send("/plan"); complete(h); assertEquals("Plan unavailable", h.<String>get("goalError"));
            assertEquals("/plan", h.composer().input.getText().toString()); assertNotNull(h.composer().commands.error);
        }
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.send("/plan"); h.call("clearWorkspace"); complete(h);
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty()); assertNull(h.get("user")); assertFalse(h.<Boolean>get("busy"));
        }
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            MainActivityGoalTest.ShadowClient.response = response(401, new JSONObject().put("error", "Expired"));
            h.send("/plan"); complete(h); assertNull(h.get("user")); assertFalse(h.<Boolean>get("busy"));
            assertEquals("", h.<String>get("goalNotice"));
        }
    }

    @Test public void slashCommandsCannotBeQueuedSteeredOrSentWithFilesAndPathsStayOrdinary() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.<JSONObject>get("chat").put("status", "running").put("turns", new JSONArray("[{id:'live',status:'running',part_start:0,part_end:0}]"));
            h.send("/review");
            assertEquals("Wait for the running response before using agent commands", h.<String>get("goalError")); assertTrue(h.io.jobs.isEmpty());
            h.call("updateComposer"); assertFalse(h.composer().commands.menu.isShowing());
        }
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.send("/unknown"); assertEquals("No matching agent commands", h.<String>get("goalError")); assertTrue(h.io.jobs.isEmpty());
            MainActivityGoalTest.ShadowClient.response = response(409, new JSONObject().put("error", "Fixture rejection"));
            h.send("/tmp/file"); complete(h);
            assertEquals("/tmp/file", new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(0).get(2)).getString("message"));
        }
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Class<?> type = Class.forName("com.cloudgeek.spool.android.MainActivity$Attachment");
            Object file = org.robolectric.util.ReflectionHelpers.callConstructor(type,
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(String.class, "note.txt"),
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(String.class, "text/plain"),
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(byte[].class, new byte[] {65}));
            Object draft = org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "draft");
            List<Object> files = org.robolectric.util.ReflectionHelpers.getField(draft, "files"); files.add(file);
            h.send("/review"); assertEquals("Agent commands do not accept attachments", h.<String>get("goalError"));
            assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }

    @Test public void clientCommandsUseConversationActionsAndValidateArguments() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            commands(h, "[{name:'rename',kind:'client'},{name:'clear',kind:'client'},{name:'resume',kind:'client'}]");
            h.send("/rename"); assertEquals("Enter a conversation name", h.<String>get("goalError")); assertTrue(h.io.jobs.isEmpty());
            h.send("/resume missing"); assertEquals("Conversation not found", h.<String>get("goalError"));
            MainActivityGoalTest.ShadowClient.response = response(200, new JSONObject("{id:'chat-one',title:'Updated title'}"));
            h.send("/rename Updated title"); complete(h);
            assertEquals("/api/chats/chat-one/rename", MainActivityGoalTest.ShadowClient.calls.get(0).get(1));
            assertEquals("Updated title", h.<JSONObject>get("chat").getString("title")); assertEquals("", h.composer().input.getText().toString());
            h.send("/clear unexpected"); assertEquals("Usage: /clear", h.<String>get("goalError"));
        }
    }
}
