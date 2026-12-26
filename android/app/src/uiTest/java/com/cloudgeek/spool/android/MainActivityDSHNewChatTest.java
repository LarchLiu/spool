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
import org.robolectric.util.ReflectionHelpers;

/** New chat from a DeepSeek Harness conversation keeps the dynamic Agent and its first send renders. */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivityDSHNewChatTest {
    private static String response(int status, JSONObject body) throws Exception {
        return new JSONObject().put("status", status).put("body", body.toString()).toString();
    }
    private static JSONObject caps() throws Exception {
        return new JSONObject().put("config", true).put("config_catalog", true).put("media", true)
                .put("commands", true).put("native_skills", true).put("command_catalog_while_busy", true)
                .put("library_mcp", true).put("library_stdio", true).put("library_skills", true);
    }
    private static JSONObject agent(String backend) throws Exception {
        return new JSONObject().put("backend", backend).put("enabled", true).put("installed", true)
                .put("capabilities", caps())
                .put("catalog", new JSONObject().put("defaultModel", backend + "-default")
                        .put("models", new JSONArray().put(new JSONObject().put("model", backend + "-default"))));
    }
    private static JSONObject permissionCatalog() throws Exception {
        return new JSONObject().put("backend", "deepseek-harness").put("modes", new JSONArray())
                .put("commandSource", "native").put("commands", new JSONArray());
    }
    private static JSONArray dynamicConfig() throws Exception {
        return new JSONArray("[{id:'model',category:'model',type:'select',current_value:'deepseek-harness-default',options:[{value:'deepseek-harness-default',name:'Selected DSH model'}]}]");
    }
    private static JSONObject directory() throws Exception {
        return new JSONObject().put("source", "candidate").put("config_options", new JSONArray()
                .put(new JSONObject().put("id", "model").put("category", "model").put("type", "select")
                        .put("name", "Model").put("current_value", JSONObject.NULL)
                        .put("options", new JSONArray().put(new JSONObject().put("value", "m1").put("name", "Model 1")))));
    }
    private static JSONObject newChat() throws Exception {
        return new JSONObject().put("id", "created-chat").put("project_id", "project-one")
                .put("backend", "deepseek-harness").put("title", "New chat").put("origin_kind", "user")
                .put("status", "ready").put("can_control", true).put("can_edit", true).put("can_stop", true)
                .put("created_at", 10).put("updated_at", 10)
                .put("turns", new JSONArray()).put("transcript", new JSONObject().put("parts", new JSONArray()));
    }
    private static JSONObject accepted() throws Exception {
        JSONArray parts = new JSONArray();
        parts.put(new JSONObject().put("role", "user").put("kind", "text").put("text", "Hello"));
        parts.put(new JSONObject().put("role", "assistant").put("kind", "text").put("text", "Working"));
        JSONObject turn = new JSONObject().put("id", "server-turn").put("user_id", "alice").put("status", "running")
                .put("backend", "deepseek-harness").put("started_at", 20)
                .put("part_start", 0).put("input_end", 1).put("part_end", 2);
        return new JSONObject().put("id", "created-chat").put("project_id", "project-one")
                .put("backend", "deepseek-harness").put("title", "Hello").put("origin_kind", "user")
                .put("status", "running").put("can_control", true).put("can_edit", true).put("can_stop", true)
                .put("updated_at", 20).put("turns", new JSONArray().put(turn))
                .put("transcript", new JSONObject().put("parts", parts));
    }

    /** The server lists Codex and Claude before DeepSeek Harness; switching to a new chat must keep the chosen Agent. */
    private void seedDshChat(MainActivityGoalTest.Harness h) throws Exception {
        JSONObject chat = h.<JSONObject>get("chat").put("project_id", "project-one").put("backend", "deepseek-harness")
                .put("can_edit", true).put("origin_kind", "user").put("model", "deepseek-harness-default")
                .put("reasoning_effort", "dynamic-effort").put("permission_mode", "dynamic-permission")
                .put("agent_state", new JSONObject().put("status", "ready").put("connected", true)
                        .put("capabilities", caps()).put("config_options", dynamicConfig()));
        chat.put("native_history", new JSONObject().put("source_id", "native").put("status", "available").put("version", "one"));
        h.set("agents", new JSONArray().put(agent("codex")).put(agent("claude")).put(agent("deepseek-harness")));
        h.set("backend", "deepseek-harness");
        h.set("chats", new JSONArray().put(NativeChatState.copy(chat)));
        h.set("permissionCatalog", permissionCatalog());
        h.set("model", "deepseek-harness-default");
        h.set("effort", "dynamic-effort"); h.set("permission", "dynamic-permission");
        h.call("render"); Shadows.shadowOf(Looper.getMainLooper()).idle();
    }

    private void newChat(MainActivityGoalTest.Harness h) {
        ReflectionHelpers.callInstanceMethod(h.activity, "newChat", ReflectionHelpers.ClassParameter.from(String.class, "project-one"));
        Shadows.shadowOf(Looper.getMainLooper()).idle();
    }

    private void drain(MainActivityGoalTest.Harness h) {
        Shadows.shadowOf(Looper.getMainLooper()).idle();
        while (!h.io.jobs.isEmpty()) {
            h.io.jobs.remove(0).run();
            Shadows.shadowOf(Looper.getMainLooper()).idle();
        }
    }

    @Test public void newChatFromDshKeepsTheChosenDynamicAgent() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seedDshChat(h);
            assertEquals("deepseek-harness", h.<String>get("backend"));
            newChat(h);
            assertEquals("", h.<String>get("chatID"));
            assertEquals("deepseek-harness", h.<String>get("backend"));
        }
    }

    @Test public void firstSendAfterNewChatFromDshShowsTheOptimisticBubble() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seedDshChat(h);
            newChat(h);
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try {
                    String path = call.get(1);
                    if (path.startsWith("/api/permissions?")) return response(200, permissionCatalog());
                    if (path.startsWith("/api/agents/config?")) return response(200, directory());
                    if (path.equals("/api/chats")) return response(201, newChat());
                    if (path.endsWith("/messages")) return response(202, accepted());
                    if (path.equals("/api/chats/created-chat")) return response(200, accepted());
                    return response(200, accepted());
                } catch (Exception error) { throw new AssertionError(error); }
            };
            h.composer().input.setText("Hello");
            h.call("sendOrStop");
            assertNotNull("the first send must start optimistically", h.get("pendingSend"));
            JSONObject optimistic = h.get("chat");
            assertNotNull(optimistic);
            assertEquals("Hello", optimistic.getJSONObject("transcript").getJSONArray("parts").getJSONObject(0).getString("text"));
            drain(h);
            assertEquals("created-chat", h.<String>get("chatID"));
            assertNull(h.get("pendingSend"));
            assertFalse(h.<Boolean>get("busy"));
            List<List<String>> creates = MainActivityGoalTest.ShadowClient.calls.stream()
                    .filter(call -> call.get(1).equals("/api/chats")).toList();
            assertEquals(1, creates.size());
            assertEquals("deepseek-harness", new JSONObject(creates.get(0).get(2)).getString("backend"));
        }
    }

    @Test public void newChatKeepsAcpDynamicAgentToo() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seedDshChat(h);
            h.set("backend", "acp:antigravity");
            h.<JSONArray>get("agents").put(agent("acp:antigravity"));
            h.call("updateComposer");
            newChat(h);
            assertEquals("acp:antigravity", h.<String>get("backend"));
        }
    }
}
