package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.view.View;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;
import org.robolectric.util.ReflectionHelpers;

/** 聊天控制通知使用生产 JSON 合并逻辑，独立于两种历史渲染器。 */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivityCommandResultsTest {
    private void event(MainActivityGoalTest.Harness h, String kind, JSONObject data) {
        ReflectionHelpers.callInstanceMethod(h.activity, "receiveChatEvent",
                ReflectionHelpers.ClassParameter.from(String.class, kind),
                ReflectionHelpers.ClassParameter.from(JSONObject.class, data));
    }
    private JSONObject result(String id, String command, String message, int created) throws Exception {
        return new JSONObject().put("id", id).put("command", command).put("message", message).put("created_at", created);
    }
    private JSONObject snapshot(MainActivityGoalTest.Harness h, JSONArray results, int revision) throws Exception {
        return h.chat("chat-one").put("project_id", "project-one").put("title", "Chat").put("updated_at", revision)
                .put("transcript", new JSONObject().put("parts", new JSONArray())).put("queued_messages", new JSONArray())
                .put("command_results", results);
    }

    @Test public void queuedResultsSurviveReconnectAndStayIndependentOfDirectNoticesAndTranscript() throws Exception {
        for (boolean markwon : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, markwon)) {
            NativeCommandNotice notice = h.get("commandResultsView");
            assertEquals(View.GONE, notice.getVisibility());
            h.send("/goal"); h.io.run();
            assertEquals("Goal details", h.composer().commands.notice.text.getText().toString());
            JSONArray results = new JSONArray().put(result("queued-goal", "/goal clear", "No goal set.", 11));
            event(h, "metadata", new JSONObject().put("id", "chat-one").put("updated_at", 11).put("command_results", results));
            assertSame(h.composer(), notice.getParent());
            assertEquals(View.VISIBLE, notice.getVisibility());
            assertEquals("/goal clear\nNo goal set.", notice.text.getText().toString());
            assertTrue(notice.text.isTextSelectable()); assertEquals(View.GONE, notice.close.getVisibility());
            assertEquals("Goal details", h.composer().commands.notice.text.getText().toString());
            event(h, "snapshot", snapshot(h, results, 11));
            event(h, "snapshot", snapshot(h, new JSONArray(results.toString()), 11));
            assertSame(notice, h.get("commandResultsView"));
            assertEquals("/goal clear\nNo goal set.", notice.text.getText().toString());
            JSONObject chat = h.get("chat");
            assertEquals(0, chat.getJSONArray("turns").length());
            assertEquals(0, chat.getJSONObject("transcript").getJSONArray("parts").length());
            h.composer().commands.notice.close.performClick();
            assertNull(h.composer().commands.notice); assertEquals(View.VISIBLE, notice.getVisibility());
            event(h, "metadata", new JSONObject().put("id", "chat-one").put("updated_at", 12).put("command_results", new JSONArray()));
            assertEquals(View.GONE, notice.getVisibility()); assertEquals("", notice.text.getText().toString());
            event(h, "snapshot", snapshot(h, results, 11));
            assertEquals(View.GONE, notice.getVisibility());
            assertFalse(new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(0).get(2)).has("command_results"));
        }
    }

    @Test public void fullNoticeArraysReplaceWhileLegacySnapshotsPreserveAndEmptyArraysOrChatChangesClear() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONArray results = new JSONArray().put(result("goal", "/goal", "No goal set.", 11))
                    .put(result("plan", "/plan", "Plan mode enabled.\n<literal output>", 12));
            event(h, "snapshot", snapshot(h, results, 12));
            NativeCommandNotice notice = h.get("commandResultsView");
            assertEquals("/plan\nPlan mode enabled.\n<literal output>\n\n/goal\nNo goal set.", notice.text.getText().toString());
            assertEquals("goal", results.getJSONObject(0).getString("id"));
            event(h, "snapshot", snapshot(h, new JSONArray().put(results.getJSONObject(1)), 13));
            assertEquals("/plan\nPlan mode enabled.\n<literal output>", notice.text.getText().toString());
            event(h, "metadata", new JSONObject().put("id", "chat-one").put("updated_at", 14));
            assertEquals(View.VISIBLE, notice.getVisibility());
            JSONObject legacy = snapshot(h, results, 15); legacy.remove("command_results");
            event(h, "snapshot", legacy);
            assertEquals(View.VISIBLE, notice.getVisibility());
            assertEquals("/plan\nPlan mode enabled.\n<literal output>", notice.text.getText().toString());
            event(h, "snapshot", snapshot(h, new JSONArray(), 16));
            assertEquals(View.GONE, notice.getVisibility()); assertEquals("", notice.text.getText().toString());
            event(h, "snapshot", snapshot(h, results, 17)); assertEquals(View.VISIBLE, notice.getVisibility());
            h.set("chatID", "chat-two"); h.set("chat", h.chat("chat-two")); h.call("updateComposer");
            assertEquals(View.GONE, notice.getVisibility());
        }
    }

    @Test public void completedControlClientReceiptSettlesLocalDeliveryEvenWhenTheRequestReplyIsLost() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject original = snapshot(h, new JSONArray(), 10).put("status", "running")
                    .put("turns", new JSONArray("[{id:'live',status:'running',part_start:0,input_end:0,part_end:0}]"));
            h.set("chat", original); h.call("renderChat");
            h.send("/goal clear");
            java.util.List<?> local = h.get("localDeliveries"); assertEquals(1, local.size());
            String clientID = ReflectionHelpers.getField(local.get(0), "id");
            assertEquals(1, h.io.jobs.size());
            JSONObject other = result(clientID, "/goal clear", "No goal set.", 11).put("client_message_id", "other-client");
            event(h, "metadata", new JSONObject().put("id", "chat-one").put("updated_at", 11).put("command_results", new JSONArray().put(other)));
            assertEquals("only the client receipt can confirm a delivery", 1, local.size());
            JSONObject completed = result("queued-goal", "/goal clear", "No goal set.", 12).put("client_message_id", clientID);
            event(h, "metadata", new JSONObject().put("id", "chat-one").put("updated_at", 12).put("command_results", new JSONArray().put(completed)));
            assertTrue(local.isEmpty());
            NativeCommandNotice notice = h.get("commandResultsView"); assertEquals("/goal clear\nNo goal set.", notice.text.getText().toString());
            JSONObject current = h.get("chat"); assertEquals(1, current.getJSONArray("turns").length());
            assertEquals("live", current.getJSONArray("turns").getJSONObject(0).getString("id"));
            assertEquals(0, current.getJSONObject("transcript").getJSONArray("parts").length());
            MainActivityGoalTest.ShadowClient.response = new JSONObject().put("status", 500)
                    .put("body", new JSONObject().put("error", "Lost reply").toString()).toString();
            h.io.run(); assertTrue(local.isEmpty()); assertEquals("", h.<String>get("goalError"));
            assertFalse(new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(0).get(2)).has("command_results"));
        }
    }

    @Test public void twentyMultilineResultsAreSelectableWithinOneScrollCappedRegion() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONArray results = new JSONArray();
            for (int i = 0; i < 20; i++) results.put(result("queued-" + i, "/goal", "Result " + i + "\n" + "detail\n".repeat(15), i));
            event(h, "snapshot", snapshot(h, results, 20));
            NativeCommandNotice notice = h.get("commandResultsView");
            notice.measure(View.MeasureSpec.makeMeasureSpec(360, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
            assertTrue(notice.getMeasuredHeight() <= Math.round(180 * h.activity.getResources().getDisplayMetrics().density));
            assertTrue(notice.getMeasuredHeight() > 0); assertTrue(notice.text.isTextSelectable());
            String output = notice.text.getText().toString();
            assertTrue(output.indexOf("Result 19\n") < output.indexOf("Result 0\n"));
            assertEquals(20, output.split("/goal", -1).length - 1);
        }
    }
}
