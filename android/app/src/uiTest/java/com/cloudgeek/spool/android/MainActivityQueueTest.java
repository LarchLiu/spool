package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.view.View;
import android.view.ViewGroup;
import android.view.KeyEvent;
import java.util.ArrayList;
import java.util.List;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.Implementation;
import org.robolectric.annotation.Implements;
import org.robolectric.annotation.LooperMode;
import spoolnet.Client;
import org.robolectric.util.ReflectionHelpers;

/** Queued messages in the real Activity, with a deterministic gomobile boundary. */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class, MainActivityQueueTest.ShadowRemoteAgents.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivityQueueTest {
    // Remote-agent polling has its own tests. Keep it out of the IO queue
    // whose requests and ordering these message-delivery tests assert.
    @Implements(value = NativeRemoteAgents.class, isInAndroidSdk = false)
    public static class ShadowRemoteAgents {
        @Implementation protected void schedule() {}
    }

    @Test public void steeringFromAnotherAccountShowsThatInputsAuthor() throws Exception {
        for (boolean external : new boolean[] {false, true}) for (boolean recycler : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, recycler)) {
            JSONObject alice = new JSONObject().put("id", "alice").put("nickname", "Alice");
            if (external) alice.put("source_server_id", "server-a").put("source_server_name", "Server A");
            JSONObject bob = new JSONObject().put("id", "bob").put("nickname", "Bob");
            h.set("user", bob);
            h.set("profiles", new JSONArray().put(alice).put(bob));
            JSONObject value = running(0);
            value.put("user_id", "alice");
            value.getJSONObject("transcript").getJSONArray("parts").put(new JSONObject().put("role", "user").put("kind", "text")
                    .put("text", "Bob steers").put("input_id", "bob-steer").put("user_id", "bob").put("pending", true));
            value.getJSONArray("turns").getJSONObject(0).put("part_end", 3);
            show(h, value);
            List<NativeUserRow> rows = new ArrayList<>();
            collectUserRows(h.get("root"), rows);
            assertEquals(2, rows.size());
            assertEquals(external ? "Alice · Server A" : "Alice", rows.get(0).message.footer.author.getText().toString());
            assertEquals("Bob", rows.get(1).message.footer.author.getText().toString());
            value.getJSONObject("transcript").getJSONArray("parts").getJSONObject(2).remove("pending");
            show(h, new JSONObject(value.toString()));
            rows.clear(); collectUserRows(h.get("root"), rows);
            assertEquals("Bob", rows.get(1).getContentDescription());
        }
    }

    private void collectUserRows(View view, List<NativeUserRow> rows) {
        if (view.getVisibility() == View.GONE) return;
        if (view instanceof NativeUserRow) rows.add((NativeUserRow) view);
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) collectUserRows(((ViewGroup) view).getChildAt(i), rows);
    }

    private JSONObject running(int queued) throws Exception {
        JSONArray parts = new JSONArray().put(new JSONObject().put("role", "user").put("kind", "text").put("text", "Hello"))
                .put(new JSONObject().put("role", "assistant").put("kind", "text").put("text", "Partial reply"));
        JSONArray turns = new JSONArray().put(new JSONObject().put("id", "server-turn").put("user_id", "alice").put("status", "running")
                .put("backend", "codex").put("started_at", 10).put("part_start", 0).put("input_end", 1).put("part_end", 2));
        JSONArray messages = new JSONArray();
        for (int i = 0; i < queued; i++) messages.put(new JSONObject().put("id", "queued-" + i).put("message", "Queued message " + i).put("created_at", 20 + i));
        return new JSONObject().put("id", "chat-one").put("project_id", "project-one").put("backend", "codex").put("can_control", true)
                .put("status", "running").put("updated_at", 20).put("turns", turns).put("transcript", new JSONObject().put("parts", parts))
                .put("queued_messages", messages);
    }

    private String envelope(JSONObject value) {
        return NativeChatState.put(NativeChatState.put(new JSONObject(), "status", 200), "body", value.toString()).toString();
    }

    private void show(MainActivityGoalTest.Harness h, JSONObject chat) {
        h.set("chat", chat); h.call("renderChat");
        Shadows.shadowOf(android.os.Looper.getMainLooper()).idle(); NativeMarkwonHistoryTest.layout(h.get("root"));
    }

    private View action(MainActivityGoalTest.Harness h, int index, String name) {
        NativeQueuedMessages queue = h.get("queuedView");
        ViewGroup row = (ViewGroup) ((ViewGroup) queue.getChildAt(0)).getChildAt(index);
        for (int i = 0; i < row.getChildCount(); i++) {
            View child = row.getChildAt(i);
            if (name.contentEquals(child.getContentDescription() == null ? "" : child.getContentDescription())) return child;
        }
        throw new AssertionError("Missing queue action " + name);
    }

    private android.widget.TextView text(View view, String value) {
        if (view.getVisibility() == View.GONE) return null;
        if (view instanceof android.widget.TextView && value.contentEquals(((android.widget.TextView) view).getText())) return (android.widget.TextView) view;
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) {
            android.widget.TextView found = text(((ViewGroup) view).getChildAt(i), value); if (found != null) return found;
        }
        return null;
    }

    private void screenshot(MainActivityGoalTest.Harness h, String name) throws Exception {
        if (android.os.Build.VERSION.SDK_INT != 35) return;
        java.io.File directory = new java.io.File(System.getProperty("spool.ui.artifacts"), "../message-delivery");
        assertTrue(directory.isDirectory() || directory.mkdirs());
        View root = h.get("root"); NativeMarkwonHistoryTest.layout(root);
        android.graphics.Bitmap image = android.graphics.Bitmap.createBitmap(root.getWidth(), root.getHeight(), android.graphics.Bitmap.Config.ARGB_8888);
        root.draw(new android.graphics.Canvas(image));
        try (java.io.FileOutputStream output = new java.io.FileOutputStream(new java.io.File(directory, "android-" + name + ".png"))) {
            assertTrue(image.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, output));
        } finally { image.recycle(); }
    }

    @Test public void acpBackgroundReadyUpdatesKeepForegroundStopAndQueueButtonSemantics() throws Exception {
        for (boolean writable : new boolean[] {true, false}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.set("backend", "acp:test"); h.set("agents", new JSONArray("[{backend:'acp:test',enabled:true,installed:true}]"));
            JSONObject previous = running(0).put("backend", "acp:test").put("can_edit", writable).put("can_stop", true);
            previous.getJSONObject("transcript").put("source", "acp-spool");
            previous.getJSONArray("turns").getJSONObject(0).put("backend", "acp:test");
            show(h, previous); h.set("chats", new JSONArray().put(NativeChatState.copy(previous)));
            JSONObject next = NativeChatState.copy(previous).put("updated_at", 21).put("status", "ready");
            JSONObject background = new JSONObject("{id:'background-generation',backend:'acp:test',status:'ready',part_start:2,input_end:2,part_end:3}");
            next.getJSONArray("turns").put(background);
            next.getJSONObject("transcript").getJSONArray("parts").put(new JSONObject("{role:'assistant',kind:'text',text:'Background notice'}"));
            next.put("turn", background);
            ReflectionHelpers.callInstanceMethod(h.activity, "reconcileChatUpdate",
                    ReflectionHelpers.ClassParameter.from(String.class, "turn"), ReflectionHelpers.ClassParameter.from(JSONObject.class, next), ReflectionHelpers.ClassParameter.from(boolean.class, true));
            assertEquals("running", h.<JSONObject>get("chat").getString("status"));
            assertEquals("running", h.<JSONArray>get("chats").getJSONObject(0).getString("status"));
            assertEquals("Stop response", h.composer().send.getContentDescription()); assertTrue(h.composer().send.isEnabled());
            h.composer().input.setText("Next draft");
            assertEquals(writable ? "Send message" : "Stop response", h.composer().send.getContentDescription());
            assertTrue(h.composer().send.isEnabled());
            assertEquals(writable, h.composer().input.isEnabled());
            if (writable) h.composer().input.setText("");
            h.<JSONObject>get("chat").put("can_stop", false); h.call("updateComposer"); assertFalse(h.composer().send.isEnabled());
            h.<JSONObject>get("chat").put("can_stop", true); h.call("updateComposer");
            assertTrue(h.composer().send.performClick());
            assertEquals("Stopping…", h.composer().send.getContentDescription()); assertFalse(h.composer().send.isEnabled());
            assertEquals(1, h.io.jobs.size());
            JSONObject stopped = NativeChatState.copy(next).put("updated_at", 22).put("status", "ready");
            stopped.getJSONArray("turns").getJSONObject(0).put("status", "stopped");
            MainActivityGoalTest.ShadowClient.response = envelope(stopped); h.io.run();
            List<String> request = MainActivityGoalTest.ShadowClient.calls.get(0);
            assertEquals("/api/chats/chat-one/stop", request.get(1));
            assertEquals("server-turn", new JSONObject(request.get(2)).getString("turn_id"));
            assertNull(NativeChatState.runningTurn(h.get("chat")));
            assertEquals("Send message", h.composer().send.getContentDescription());
        }
    }

    @Test public void queueAppearsBeforeTheRequestRunsAndAStreamReceiptReplacesIt() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.set("theme", "dark"); h.call("render");
            show(h, running(0));
            h.composer().input.setText("Immediate queue"); h.composer().send.performClick();
            NativeQueuedMessages queue = h.get("queuedView");
            assertEquals(1, queue.rows()); assertNotNull(text(queue, "Immediate queue")); assertNotNull(text(queue, "Sending…"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            screenshot(h, "queue-sending");
            Object local = h.<List<?>>get("localDeliveries").get(0);
            String id = ReflectionHelpers.getField(local, "id");
            JSONObject accepted = running(0).put("updated_at", 21);
            accepted.put("queued_messages", new JSONArray().put(new JSONObject().put("id", "server-queue")
                    .put("client_message_id", id).put("message", "Immediate queue").put("created_at", 21)));
            show(h, accepted);
            assertEquals(1, queue.rows()); assertNull(text(queue, "Sending…"));
            assertNotNull(action(h, 0, "Delete queued message"));
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { assertEquals(id, new JSONObject(call.get(2)).getString("client_message_id")); return envelope(accepted); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            h.io.run(); assertEquals(1, queue.rows()); assertTrue(h.<List<?>>get("localDeliveries").isEmpty());
        }
    }

    @Test public void steeringIsImmediateAndAProvisionalServerInputStillShowsSending() throws Exception {
        for (boolean recycler : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, recycler)) {
            h.set("theme", "dark"); h.call("render");
            show(h, running(0));
            h.composer().input.setText("Immediate steer");
            ReflectionHelpers.callInstanceMethod(h.activity, "deliver", ReflectionHelpers.ClassParameter.from(boolean.class, true));
            Shadows.shadowOf(android.os.Looper.getMainLooper()).idle(); NativeMarkwonHistoryTest.layout(h.get("root"));
            assertNotNull(text(h.get("root"), "Immediate steer")); assertNotNull(text(h.get("root"), "Sending…"));
            NativeMessageFooter footer = (NativeMessageFooter) text(h.get("root"), "Sending…").getParent().getParent();
            assertTrue(footer.getChildAt(0) instanceof NativeDeliveryStatus);
            assertTrue(footer.indexOfChild(footer.author) > 0);
            assertTrue(footer.indexOfChild(footer.time) > footer.indexOfChild(footer.author));
            assertEquals(0, h.<NativeQueuedMessages>get("queuedView").rows()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            if (recycler) screenshot(h, "steer-sending");
            String id = ReflectionHelpers.getField(h.<List<?>>get("localDeliveries").get(0), "id");
            JSONObject received = running(0).put("updated_at", 21);
            received.getJSONObject("transcript").getJSONArray("parts").put(new JSONObject().put("role", "user").put("kind", "text")
                    .put("text", "Immediate steer").put("timestamp", 21).put("client_message_id", id).put("pending", true));
            received.getJSONArray("turns").getJSONObject(0).put("part_end", 3);
            show(h, received);
            assertNotNull(text(h.get("root"), "Sending…"));
            assertEquals(1, h.<List<?>>get("localDeliveries").size());
            MainActivityGoalTest.ShadowClient.responder = call -> envelope(received);
            h.io.run(); NativeMarkwonHistoryTest.layout(h.get("root"));
            assertNull(text(h.get("root"), "Sending…")); assertTrue(h.<List<?>>get("localDeliveries").isEmpty());
            assertNotNull(text(h.get("root"), "Immediate steer"));
        }
    }

    @Test public void dshSteeringUsesAdvertisedCapabilityAndStopKeepsOneSafeQueueItem() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject caps = new JSONObject().put("steering", true).put("config", true);
            h.set("backend", "deepseek-harness");
            h.set("agents", new JSONArray().put(new JSONObject().put("backend", "deepseek-harness")
                    .put("enabled", true).put("installed", true).put("capabilities", caps)));
            JSONObject initial = running(0).put("backend", "deepseek-harness").put("can_edit", true).put("can_stop", true)
                    .put("origin_kind", "user").put("agent_state", new JSONObject().put("status", "ready").put("connected", true)
                            .put("capabilities", caps).put("config_options", new JSONArray()))
                    .put("native_history", new JSONObject().put("source_id", "native").put("version", "v1").put("status", "available"));
            initial.getJSONArray("turns").getJSONObject(0).put("backend", "deepseek-harness");
            show(h, initial);
            final JSONObject[] latest = { initial };
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try {
                    if (call.get(1).endsWith("/messages")) {
                        JSONObject body = new JSONObject(call.get(2));
                        assertEquals("steer", body.getString("delivery"));
                        assertEquals("same steering", body.getString("message"));
                        assertFalse(body.optString("client_message_id").isEmpty());
                        latest[0] = NativeChatState.copy(initial).put("updated_at", 21);
                        latest[0].getJSONObject("transcript").getJSONArray("parts").put(new JSONObject().put("role", "user").put("kind", "text")
                                .put("text", body.getString("message")).put("input_id", "steer-input")
                                .put("client_message_id", body.getString("client_message_id")).put("pending", true));
                        latest[0].getJSONArray("turns").getJSONObject(0).put("part_end", 3);
                    } else if (call.get(1).endsWith("/stop")) {
                        JSONObject body = new JSONObject(call.get(2));
                        assertEquals(1, body.length()); assertEquals("server-turn", body.getString("turn_id"));
                        String clientID = latest[0].getJSONObject("transcript").getJSONArray("parts").getJSONObject(2).getString("client_message_id");
                        latest[0] = NativeChatState.copy(initial).put("status", "stopped").put("updated_at", 22)
                                .put("queued_messages", new JSONArray().put(new JSONObject().put("id", "steer-input").put("message", "same steering")
                                        .put("client_message_id", clientID).put("backend", "deepseek-harness").put("created_at", 22)));
                        latest[0].getJSONArray("turns").getJSONObject(0).put("status", "stopped");
                        latest[0].getJSONObject("native_history").put("version", "v2");
                    }
                    return envelope(latest[0]);
                } catch (Exception error) { throw new AssertionError(error); }
            };
            h.composer().input.setText("same steering"); h.composer().commands.steer.run(); h.io.run();
            assertEquals("", h.composer().input.getText().toString());
            assertEquals(0, h.<NativeQueuedMessages>get("queuedView").rows());
            assertNotNull(text(h.get("root"), "same steering"));
            h.call("sendOrStop");
            while (!h.io.jobs.isEmpty()) { h.io.jobs.remove(0).run(); Shadows.shadowOf(android.os.Looper.getMainLooper()).idle(); }
            assertNull(NativeChatState.runningTurn(h.get("chat")));
            assertEquals(1, h.<NativeQueuedMessages>get("queuedView").rows());
            show(h, NativeChatState.copy(latest[0]));
            assertEquals(1, h.<NativeQueuedMessages>get("queuedView").rows());
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/messages")).count());
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/stop")).count());
        }
    }

    @Test public void failedDeliveriesRetainTheirTextAndAttachmentForEditing() throws Exception {
        for (boolean steer : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            show(h, running(0));
            Class<?> type = Class.forName("com.cloudgeek.spool.android.MainActivity$Attachment");
            Object file = ReflectionHelpers.callConstructor(type, ReflectionHelpers.ClassParameter.from(String.class, "note.txt"),
                    ReflectionHelpers.ClassParameter.from(String.class, "text/plain"), ReflectionHelpers.ClassParameter.from(byte[].class, new byte[] {65}));
            Object draft = ReflectionHelpers.callInstanceMethod(h.activity, "draft");
            ReflectionHelpers.<List<Object>>getField(draft, "files").add(file);
            h.composer().input.setText("Retained delivery");
            ReflectionHelpers.callInstanceMethod(h.activity, "deliver", ReflectionHelpers.ClassParameter.from(boolean.class, steer));
            MainActivityGoalTest.ShadowClient.responder = call -> NativeChatState.put(NativeChatState.put(new JSONObject(), "status", 500), "body", "{\"error\":\"Delivery failed\"}").toString();
            h.io.run(); NativeMarkwonHistoryTest.layout(h.get("root"));
            assertNotNull(text(h.get("root"), "Send failed"));
            assertNotNull(text(h.get("root"), "Retained delivery")); assertEquals("", h.composer().input.getText().toString());
            screenshot(h, (steer ? "steer" : "queue") + "-failed");
            if (steer) text(h.get("root"), "Edit message").performClick();
            else {
                assertNotNull(action(h, 0, "Delete queued message"));
                action(h, 0, "Queued message actions").performClick();
                h.<NativeUi>get("ui").activePopover.content.getChildAt(0).performClick();
            }
            assertEquals("Retained delivery", h.composer().input.getText().toString());
            assertSame(file, ReflectionHelpers.<List<Object>>getField(draft, "files").get(0));
            assertTrue(h.<List<?>>get("localDeliveries").isEmpty());
        }
    }

    @Test public void delayedDeliveryFailureDoesNotAlterAnotherChatsDraft() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            show(h, running(0)); h.composer().input.setText("Chat one delivery"); h.composer().send.performClick();
            ReflectionHelpers.callInstanceMethod(h.activity, "selectChat", ReflectionHelpers.ClassParameter.from(String.class, "chat-two"));
            show(h, running(0).put("id", "chat-two")); h.composer().input.setText("Other draft");
            MainActivityGoalTest.ShadowClient.responder = call -> NativeChatState.put(NativeChatState.put(new JSONObject(), "status", 500), "body", "{\"error\":\"Delivery failed\"}").toString();
            h.io.run();
            assertEquals("Other draft", h.composer().input.getText().toString()); assertEquals(0, h.<NativeQueuedMessages>get("queuedView").rows());
            ReflectionHelpers.callInstanceMethod(h.activity, "selectChat", ReflectionHelpers.ClassParameter.from(String.class, "chat-one"));
            show(h, running(0)); assertNotNull(text(h.get("queuedView"), "Send failed"));
        }
    }

    @Test public void theSameComposerButtonSendsDraftsAndStopsOnlyWhenTheDraftIsEmpty() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            show(h, running(1));
            NativeUi.IconButton button = h.composer().send;
            assertEquals(5, h.composer().bottom.getChildCount());
            assertEquals(View.GONE, h.composer().voice.getVisibility());
            assertEquals("Stop response", button.getContentDescription());
            h.composer().input.setText("Follow-up");
            assertSame(button, h.composer().send);
            assertEquals("Send message", button.getContentDescription());
            assertTrue(button.isEnabled());
            h.composer().input.setText(" \n\t ");
            assertEquals("Stop response", button.getContentDescription());

            Class<?> type = Class.forName("com.cloudgeek.spool.android.MainActivity$Attachment");
            Object file = ReflectionHelpers.callConstructor(type,
                    ReflectionHelpers.ClassParameter.from(String.class, "note.txt"),
                    ReflectionHelpers.ClassParameter.from(String.class, "text/plain"),
                    ReflectionHelpers.ClassParameter.from(byte[].class, new byte[] {65}));
            Object draft = ReflectionHelpers.callInstanceMethod(h.activity, "draft");
            List<Object> files = ReflectionHelpers.getField(draft, "files");
            files.add(file); h.call("updateComposer");
            assertEquals("Send message", button.getContentDescription());
            files.clear(); h.call("updateComposer");
            assertEquals("Stop response", button.getContentDescription());

            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return envelope(running(2).put("updated_at", 21)); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            h.composer().input.setText("Click to queue"); button.performClick();
            assertEquals("", h.composer().input.getText().toString());
            assertEquals("Stop response", button.getContentDescription());
            h.io.run();
            List<String> request = MainActivityGoalTest.ShadowClient.calls.get(0);
            assertEquals("/api/chats/chat-one/messages", request.get(1));
            assertEquals("queue", new JSONObject(request.get(2)).getString("delivery"));
            assertEquals("Click to queue", new JSONObject(request.get(2)).getString("message"));
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
        }
    }

    @Test public void queueBordersMatchTheComposerAndPressedGripsStayCircularInBothThemes() throws Exception {
        for (String theme : new String[] {"light", "dark"}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.set("theme", theme); h.call("render"); show(h, running(3));
            NativeUi ui = h.get("ui"); NativeQueuedMessages queue = h.get("queuedView");
            View grip = action(h, 1, "Drag to reorder");
            assertEquals(ui.dp(26), grip.getWidth()); assertEquals(grip.getWidth(), grip.getHeight());
            grip.setPressed(true);
            android.graphics.Bitmap icon = android.graphics.Bitmap.createBitmap(grip.getWidth(), grip.getHeight(), android.graphics.Bitmap.Config.ARGB_8888);
            grip.draw(new android.graphics.Canvas(icon));
            assertEquals(0, android.graphics.Color.alpha(icon.getPixel(0, 0)));
            assertEquals(ui.controlActive, icon.getPixel(grip.getWidth() / 2, ui.dp(2)));
            icon.recycle();
            android.graphics.Bitmap frame = android.graphics.Bitmap.createBitmap(queue.getWidth(), queue.getHeight(), android.graphics.Bitmap.Config.ARGB_8888);
            queue.draw(new android.graphics.Canvas(frame));
            assertEquals(ui.borderStrong, frame.getPixel(0, queue.getHeight() / 2));
            int separator = ui.dark ? androidx.core.graphics.ColorUtils.blendARGB(ui.line, ui.borderStrong, .65f) : ui.line;
            assertEquals(separator, frame.getPixel(queue.getWidth() / 2, ui.dp(1) + ui.dp(NativeQueuedMessages.ROW_HEIGHT_DP)));
            assertEquals(ui.elevated, frame.getPixel(queue.getWidth() / 2, queue.getHeight() - 1));
            frame.recycle();
            java.io.File directory = new java.io.File(System.getProperty("spool.ui.artifacts"), "../queued-messages");
            assertTrue(directory.isDirectory() || directory.mkdirs());
            View root = h.get("root");
            android.graphics.Bitmap image = android.graphics.Bitmap.createBitmap(root.getWidth(), root.getHeight(), android.graphics.Bitmap.Config.ARGB_8888);
            root.draw(new android.graphics.Canvas(image));
            try (java.io.FileOutputStream output = new java.io.FileOutputStream(new java.io.File(directory,
                    "android-api" + android.os.Build.VERSION.SDK_INT + "-" + theme + ".png"))) {
                assertTrue(image.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, output));
            }
            image.recycle(); grip.setPressed(false);
        }
    }

    @Test public void editingRestoresTextAndAttachmentWithoutReplacingTheExistingDraft() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            show(h, running(1));
            h.composer().input.setText("Existing draft");
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try {
                    JSONObject payload = new JSONObject(call.get(2));
                    assertEquals("queued-0", payload.getString("id"));
                    if (payload.getString("action").equals("draft")) return envelope(new JSONObject().put("message", "  Original\nmessage  ")
                            .put("files", new JSONArray().put(new JSONObject().put("name", "notes.txt").put("media_type", "text/plain").put("data", "AP8qDQo="))));
                    assertEquals("edit", payload.getString("action"));
                    return envelope(running(0).put("updated_at", 21));
                } catch (Exception error) { throw new AssertionError(error); }
            };
            action(h, 0, "Queued message actions").performClick();
            NativeUi ui = h.get("ui");
            assertNotNull(ui.activePopover);
            assertEquals("Edit message", ui.activePopover.content.getChildAt(0).getContentDescription());
            ui.activePopover.content.getChildAt(0).performClick();
            assertFalse(h.composer().input.isEnabled());
            h.io.run();
            assertEquals("Existing draft", h.composer().input.getText().toString());
            h.io.run();
            assertEquals("  Original\nmessage  \n\nExisting draft", h.composer().input.getText().toString());
            assertTrue(h.composer().input.isEnabled());
            assertEquals(0, h.<NativeQueuedMessages>get("queuedView").rows());
            assertEquals(1, h.composer().attachments.getChildCount());
            Object draft = ReflectionHelpers.callInstanceMethod(h.activity, "draft");
            List<?> files = ReflectionHelpers.getField(draft, "files");
            assertArrayEquals(new byte[] {0, (byte) 255, 42, 13, 10}, ReflectionHelpers.getField(files.get(0), "data"));
            assertEquals(2, MainActivityGoalTest.ShadowClient.calls.size());
        }
    }

    @Test public void queuedVoiceEditPreloadsAndUpdatesOnlyTheMessageInPlace() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject queued = running(1);
            JSONObject voice = new JSONObject().put("id", "9fbaf7f249980d39a59074ec1bfbdee0").put("duration_ms", 800);
            queued.getJSONArray("queued_messages").getJSONObject(0).put("voice", voice)
                    .put("attachments", new JSONArray().put("notes.txt"));
            show(h, queued);
            h.composer().input.setText("Separate draft");
            addDraftFile(h);
            h.call("renderFiles");
            openQueueEdit(h);
            NativeDialog cancelled = h.get("voiceQueueEditor");
            android.widget.EditText input = (android.widget.EditText) cancelled.body.getChildAt(1);
            assertEquals("Queued message 0", input.getText().toString());
            input.setText("Cancelled edit");
            text(cancelled.actions, "Cancel").performClick();
            // Reference metadata is read before editing; a late read after Cancel
            // must not save a message or reopen the editor.
            MainActivityGoalTest.ShadowClient.response = envelope(new JSONObject().put("message", "Queued message 0")
                    .put("items", new JSONArray()).put("can_select", true));
            h.io.run();
            assertTrue(h.io.jobs.isEmpty());
            assertFalse(cancelled.isShowing());
            assertEquals("voice_draft", new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(0).get(2)).getString("action"));
            assertEquals(1, h.<NativeQueuedMessages>get("queuedView").rows());
            assertNotNull(text(h.get("queuedView"), "Queued message 0"));

            openQueueEdit(h);
            NativeDialog editor = h.get("voiceQueueEditor");
            h.io.run();
            input = (android.widget.EditText) editor.body.getChildAt(1);
            assertEquals("Queued message 0", input.getText().toString());
            input.setText("Corrected\ntranscript");
            JSONObject response = new JSONObject(queued.toString()).put("updated_at", 21);
            response.getJSONArray("queued_messages").getJSONObject(0).put("message", "Corrected\ntranscript");
            MainActivityGoalTest.ShadowClient.responder = call -> envelope(response);
            text(editor.actions, "Save").performClick();
            assertFalse(text(editor.actions, "Save").isEnabled());
            h.io.run();
            assertFalse(editor.isShowing());
            assertEquals(3, MainActivityGoalTest.ShadowClient.calls.size());
            List<String> request = MainActivityGoalTest.ShadowClient.calls.get(2);
            assertEquals("/api/chats/chat-one/queue", request.get(1));
            JSONObject payload = new JSONObject(request.get(2));
            assertEquals(3, payload.length());
            assertEquals("queued-0", payload.getString("id"));
            assertEquals("edit_voice", payload.getString("action"));
            assertEquals("Corrected\ntranscript", payload.getString("message"));
            JSONObject updated = h.<JSONObject>get("chat").getJSONArray("queued_messages").getJSONObject(0);
            assertEquals(voice.toString(), updated.getJSONObject("voice").toString());
            assertEquals("notes.txt", updated.getJSONArray("attachments").getString(0));
            assertEquals("Separate draft", h.composer().input.getText().toString());
            assertEquals(1, h.composer().attachments.getChildCount());
        }
    }

    private void openQueueEdit(MainActivityGoalTest.Harness h) {
        action(h, 0, "Queued message actions").performClick();
        h.<NativeUi>get("ui").activePopover.content.getChildAt(0).performClick();
    }

    @Test public void sharedComposerSendQueuesVoiceInsteadOfStoppingTheResponse() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject original = running(0);
            show(h, original);
            h.set("asrReady", true);
            h.call("updateComposer");
            NativeUi.IconButton send = h.composer().send;
            assertEquals("Stop response", send.getContentDescription());

            h.composer().input.setText("Caption before recording");
            addDraftFile(h);
            h.call("renderFiles");
            h.composer().voice.performClick();
            assertEquals("Start voice recording", send.getContentDescription());
            assertEquals(View.GONE, h.composer().input.getVisibility());
            assertEquals(1, h.composer().attachments.getChildCount());

            short[] samples = new short[NativeVoiceRecorder.SAMPLE_RATE / 2];
            samples[40] = 2000;
            java.util.concurrent.atomic.AtomicInteger offset = new java.util.concurrent.atomic.AtomicInteger();
            org.robolectric.shadows.ShadowAudioRecord.setSource(new org.robolectric.shadows.ShadowAudioRecord.AudioRecordSource() {
                @Override public int readInShortArray(short[] chunk, int start, int size, boolean blocking) {
                    assertFalse(blocking);
                    int i = offset.get();
                    int count = Math.min(size, samples.length - i);
                    System.arraycopy(samples, i, chunk, start, count);
                    offset.addAndGet(count);
                    return count;
                }
            });
            try {
                Shadows.shadowOf(h.activity).grantPermissions(android.Manifest.permission.RECORD_AUDIO);
                NativeVoiceTest.touch(send, android.view.MotionEvent.ACTION_DOWN);
                assertSame(send, h.composer().send);
                assertEquals("Finish voice recording", send.getContentDescription());
                NativeVoiceTest.await(() -> offset.get() == samples.length);
                NativeVoiceTest.touch(send, android.view.MotionEvent.ACTION_UP);
                assertFalse(send.isEnabled());
                NativeVoiceTest.await(() -> h.get("voiceRecorder") == null);
            } finally {
                org.robolectric.shadows.ShadowAudioRecord.clearSource();
            }
            assertEquals("Send voice message", send.getContentDescription());
            assertTrue(send.isEnabled());
            assertTrue(h.io.jobs.isEmpty());
            assertEquals("0:01", h.composer().voiceBar.timerView.getText().toString());

            h.composer().voice.performClick();
            assertEquals(View.VISIBLE, h.composer().input.getVisibility());
            assertEquals(View.VISIBLE, h.composer().voiceBar.getVisibility());
            assertEquals("Caption before recording", h.composer().input.getText().toString());
            h.composer().input.setText("Edited together with voice");
            send.performClick();

            MainActivityGoalTest.ShadowClient.responder = call -> envelope(original);
            h.io.run();
            assertFalse(h.<Boolean>get("voiceRecording"));
            List<List<String>> calls = MainActivityGoalTest.ShadowClient.calls;
            assertEquals(1, calls.size());
            assertEquals("UPLOAD", calls.get(0).get(0));
            assertEquals("/api/chats/chat-one/messages", calls.get(0).get(1));
            JSONObject payload = new JSONObject(calls.get(0).get(2));
            assertEquals("queue", payload.getJSONObject("fields").getString("delivery"));
            assertFalse(payload.getJSONObject("fields").has("kanban_item_ids"));
            assertEquals("Edited together with voice", payload.getJSONObject("fields").getString("message"));
            assertEquals("notes.txt", payload.getJSONArray("files").getJSONObject(0).getString("name"));
            assertArrayEquals(NativeVoiceRecorder.encodePCM16WAV(samples, NativeVoiceRecorder.SAMPLE_RATE),
                    android.util.Base64.decode(payload.getJSONObject("voice").getString("data"), android.util.Base64.DEFAULT));
            assertEquals("Stop response", send.getContentDescription());
        }
    }

    @Test public void idleVoiceRejectsDriftAcrossAcpBoundariesWithoutUploadingOrMutatingChat() throws Exception {
        for (String[] pair : new String[][] {{"codex", "acp:test"}, {"acp:test", "codex"}, {"acp:test", "acp:other"}})
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true); VoiceFixture voice = new VoiceFixture()) {
                JSONObject original = h.get("chat"); original.put("backend", pair[0]);
                h.set("backend", pair[1]); h.set("agents", new JSONArray().put(new JSONObject().put("backend", pair[1]).put("enabled", true).put("installed", true)));
                h.set("asrReady", true); h.composer().input.setText("Voice caption");
                ReflectionHelpers.callInstanceMethod(h.activity, "sendVoice", ReflectionHelpers.ClassParameter.from(NativeVoiceRecorder.RecordedVoice.class, voice.recorded));
                assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
                assertSame(original, h.get("chat")); assertNull(h.get("voiceSend")); assertNull(h.get("pendingSend"));
                assertEquals(pair[0], original.getString("backend")); assertNull(NativeChatState.runningTurn(original));
                assertFalse(h.<String>get("goalError").isEmpty());
            }
    }

    @Test public void runningTextAndVoiceDeliveryKeepChatBackendEvenWhenLocalSelectionDrifted() throws Exception {
        for (boolean voiceMessage : new boolean[] {false, true})
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true); VoiceFixture voice = new VoiceFixture()) {
                h.set("asrReady", true); show(h, running(0));
                h.set("backend", "acp:test"); h.set("agents", new JSONArray("[{backend:'acp:test',enabled:true,installed:true}]"));
                h.composer().input.setText("Queue for this chat");
                if (voiceMessage) voice.send(h); else h.call("sendOrStop");
                MainActivityGoalTest.ShadowClient.response = envelope(running(1)); h.io.run();
                List<String> request = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/messages")).findFirst().orElseThrow();
                JSONObject payload = new JSONObject(request.get(2)); if (voiceMessage) payload = payload.getJSONObject("fields");
                assertEquals("codex", payload.getString("backend")); assertEquals("queue", payload.getString("delivery"));
                assertEquals("/api/chats/chat-one/messages", request.get(1));
                assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).equals("/api/chats")));
            }
    }

    @Test public void failedVoiceRetriesTheOriginalSnapshotOnlyInItsOwnDraft() throws Exception {
        for (boolean queued : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject original = queued ? running(0) : h.chat("chat-one");
            JSONObject other = h.chat("chat-two");
            show(h, original);
            h.set("asrReady", true);
            h.composer().input.setText("Caption at recording time"); addDraftFile(h);
            try (VoiceFixture voice = new VoiceFixture()) {
                voice.send(h);
                h.composer().input.setText("Keep typing after send");
                selectChat(h, "chat-two"); show(h, other);
                h.composer().input.setText("Different chat draft");
                MainActivityGoalTest.ShadowClient.responder = call -> "{status:500,body:'{error:\"Transcription failed\"}'}";
                h.io.run();
                assertTrue(voice.file.isFile());
                assertNull(text(h.get("failedSendRows"), "Retry"));
                assertEquals("Different chat draft", h.composer().input.getText().toString());

                if (queued) {
                    original.put("status", "completed"); original.getJSONArray("turns").getJSONObject(0).put("status", "completed");
                }
                selectChat(h, "chat-one"); show(h, original);
                // A fresh selection normally reloads permissions asynchronously.
                h.set("permissionCatalog", new JSONObject().put("modes", new JSONArray().put(new JSONObject().put("id", "ask").put("available", true))));
                h.set("permission", "ask"); h.call("updateComposer");
                assertEquals("Keep typing after send", h.composer().input.getText().toString());
                View retry = text(h.get("failedSendRows"), "Retry");
                assertNotNull(retry); assertTrue(retry.isEnabled());
                MainActivityGoalTest.ShadowClient.responder = call -> envelope(original);
                retry.performClick();
                if (queued) {
                    assertNull(h.get("pendingSend")); assertFalse(h.<Boolean>get("busy"));
                    assertEquals(1, h.<List<?>>get("localDeliveries").size());
                }
                assertEquals("Keep typing after send", h.composer().input.getText().toString());
                h.io.run();
                assertFalse(voice.file.exists());
                List<List<String>> calls = MainActivityGoalTest.ShadowClient.calls;
                assertEquals(2, calls.size());
                for (List<String> call : calls) {
                    assertEquals("/api/chats/chat-one/messages", call.get(1));
                    JSONObject payload = new JSONObject(call.get(2));
                    JSONObject fields = payload.getJSONObject("fields");
                    assertEquals("Caption at recording time", fields.getString("message"));
                    assertEquals(queued ? "queue" : "", fields.optString("delivery"));
                    assertEquals("notes.txt", payload.getJSONArray("files").getJSONObject(0).getString("name"));
                    assertEquals("QQ==", payload.getJSONArray("files").getJSONObject(0).getString("data"));
                    assertArrayEquals(voice.recorded.wavBytes, android.util.Base64.decode(payload.getJSONObject("voice").getString("data"), android.util.Base64.DEFAULT));
                }
                assertEquals(new JSONObject(calls.get(0).get(2)).getJSONObject("fields").getString("client_message_id"),
                        new JSONObject(calls.get(1).get(2)).getJSONObject("fields").getString("client_message_id"));
            }
        }
    }

    @Test public void newChatVoiceFailureRetriesWithoutCreatingAnotherChat() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false); VoiceFixture voice = new VoiceFixture()) {
            String id = "6a4c91ad86dc42b894b63fe95823bbdc";
            JSONObject created = h.chat(id).put("project_id", "project-one");
            h.set("asrReady", true);
            h.composer().input.setText("New chat voice caption");
            voice.send(h);
            MainActivityGoalTest.ShadowClient.responder = call -> call.get(1).equals("/api/chats")
                    ? envelope(created) : "{status:500,body:'{error:\"Transcription failed\"}'}";
            h.io.run(); // Adopt the created chat on main before sending the voice upload.
            assertEquals(id, h.get("chatID"));
            h.io.run();
            assertTrue(voice.file.isFile());
            View retry = text(h.get("failedSendRows"), "Retry");
            assertNotNull(retry); assertTrue(retry.isEnabled());
            MainActivityGoalTest.ShadowClient.responder = call -> envelope(created);
            retry.performClick();
            h.io.run();
            assertFalse(voice.file.exists());
            List<List<String>> calls = MainActivityGoalTest.ShadowClient.calls;
            assertEquals(3, calls.size());
            assertEquals("/api/chats", calls.get(0).get(1));
            assertEquals("/api/chats/" + id + "/messages", calls.get(1).get(1));
            assertEquals(calls.get(1).get(1), calls.get(2).get(1));
        }
    }

    @Test public void unadoptedNewChatVoiceRetriesWithItsOriginalSendOptions() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false); VoiceFixture voice = new VoiceFixture()) {
            JSONObject created = h.chat("6a4c91ad86dc42b894b63fe95823bbdc").put("project_id", "project-one");
            h.set("asrReady", true); h.set("model", "initial-model"); h.set("effort", "high");
            h.composer().input.setText("New chat voice caption");
            voice.send(h);
            selectChat(h, "chat-two"); show(h, running(0).put("id", "chat-two"));
            MainActivityGoalTest.ShadowClient.responder = call -> call.get(1).equals("/api/chats")
                    ? envelope(created) : "{status:500,body:'{error:\"Transcription failed\"}'}";
            h.io.run();
            assertEquals("chat-two", h.get("chatID"));
            h.io.run();
            assertTrue(voice.file.isFile());

            h.set("chatID", ""); h.set("chat", null); h.call("render");
            h.<JSONArray>get("agents").put(new JSONObject().put("backend", "claude").put("enabled", true).put("installed", true));
            h.set("backend", "claude"); h.set("model", "different-model"); h.set("effort", "low");
            h.set("permissionCatalog", new JSONObject().put("modes", new JSONArray().put(new JSONObject().put("id", "acceptEdits").put("available", true))));
            h.set("permission", "acceptEdits"); h.call("updateComposer");
            MainActivityGoalTest.ShadowClient.responder = call -> envelope(created);
            View retry = text(h.get("failedSendRows"), "Retry");
            assertNotNull(retry); assertTrue(retry.isEnabled());
            retry.performClick();
            Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            h.io.run();
            assertFalse(voice.file.exists());

            List<List<String>> calls = MainActivityGoalTest.ShadowClient.calls;
            assertEquals(3, calls.size());
            assertEquals("/api/chats", calls.get(0).get(1));
            assertEquals("/api/chats/" + created.getString("id") + "/messages", calls.get(2).get(1));
            assertEquals(calls.get(1).get(2), calls.get(2).get(2));
            JSONObject fields = new JSONObject(calls.get(2).get(2)).getJSONObject("fields");
            assertEquals("codex", fields.getString("backend"));
            assertEquals("initial-model", fields.getString("model"));
            assertEquals("high", fields.getString("reasoning_effort"));
            assertEquals("ask", fields.getString("permission_mode"));
        }
    }

    @Test public void unadoptedAcpVoiceRetryReadsOriginalTargetNormalizesSnapshotAndKeepsRecordingOnFailure() throws Exception {
        for (String mode : List.of("other-acp", "native", "edited", "edited-new-scope", "fingerprint-changed", "empty-fingerprint", "cache-evicted", "failure", "unavailable"))
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false); VoiceFixture voice = new VoiceFixture()) {
                String originalBackend = "acp:original";
                JSONObject created = h.chat("original-created").put("project_id", "project-one").put("backend", originalBackend);
                JSONObject catalog = new JSONObject("{source:'candidate',scope:'original',config_options:[{id:'model',name:'Model',category:'model',type:'select',current_value:null,options:[{value:'old',name:'Old'},{value:'new',name:'New'}]},{id:'flag',name:'Flag',type:'boolean',current_value:null}]}");
                if (mode.equals("empty-fingerprint")) catalog.put("scope", "");
                h.set("backend", originalBackend); h.set("agents", new JSONArray().put(new JSONObject().put("backend", originalBackend).put("enabled", true).put("installed", true).put("capabilities", new JSONObject("{config_catalog:true}"))));
                h.set("asrReady", true); h.call("updateComposer");
                MainActivityGoalTest.ShadowClient.response = envelope(catalog); h.io.run();
                h.<NativeAgentConfigController>get("agentConfig").saveDraft(new JSONObject("{model:'old',flag:false}"));
                h.composer().input.setText("Original voice caption"); addDraftFile(h); voice.send(h);
                selectChat(h, "chat-two"); show(h, running(0).put("id", "chat-two"));
                MainActivityGoalTest.ShadowClient.responder = call -> call.get(1).equals("/api/chats") ? envelope(created)
                        : call.get(0).equals("GET") ? envelope(catalog) : "{status:500,body:'{error:transcription}'}";
                completeIO(h); assertTrue(voice.file.isFile());
                assertEquals("chat-two", h.get("chatID"));
                h.set("chatID", ""); h.set("chat", null); h.call("render");
                boolean edited = mode.equals("edited") || mode.equals("edited-new-scope");
                String currentBackend = edited || mode.equals("cache-evicted") ? originalBackend : mode.equals("native") ? "codex" : "acp:other";
                h.<JSONArray>get("agents").put(new JSONObject().put("backend", currentBackend).put("enabled", true).put("installed", true));
                h.set("backend", currentBackend); h.set("permissionCatalog", new JSONObject("{modes:[{id:'ask',available:true}]}")); h.set("permission", "ask");
                h.call("updateComposer"); completeIO(h);
                if (mode.equals("edited-new-scope")) {
                    h.<NativeAgentConfigController>get("agentConfig").loadDirectory();
                    MainActivityGoalTest.ShadowClient.response = envelope(NativeChatState.copy(catalog).put("scope", "changed"));
                    MainActivityGoalTest.ShadowClient.responder = null; h.io.run();
                }
                if (edited) h.<NativeAgentConfigController>get("agentConfig").saveDraft(new JSONObject("{model:'new',flag:false}"));
                if (mode.equals("cache-evicted")) {
                    NativeAgentConfigController.Context context = h.<NativeAgentConfigController>get("agentConfig").draftScope().context();
                    NativeAgentConfigController.Group group = context.group();
                    Object draft = ReflectionHelpers.callInstanceMethod(h.activity, "draft");
                    NativeAgentConfigController.DraftChoices store = ReflectionHelpers.getField(draft, "agentConfig");
                    for (int i = 0; i < 8; i++) {
                        NativeAgentConfigController.Group other = new NativeAgentConfigController.Group(group.authEpoch(), group.server(), group.userID(), group.projectID(), group.chatID(), "acp:other-" + i);
                        NativeAgentConfigController.Context isolated = new NativeAgentConfigController.Context(other, context.agentVersion(), context.profileID(), context.configRevision(), context.projectPath(), context.directoryRevision(), context.chatCwd(), context.worktreePath(), context.workspacePath(), context.historySourceID());
                        store.save(new NativeAgentConfigController.DraftScope(isolated, "other"), new JSONObject("{flag:true}"), other.backend(), null, catalog);
                    }
                }
                h.composer().input.setText("Keep current composer text");
                JSONObject narrowed = NativeChatState.copy(catalog);
                if (!mode.equals("fingerprint-changed")) narrowed.getJSONArray("config_options").getJSONObject(0).put("options", new JSONArray("[{value:'new',name:'New'}]"));
                if (List.of("fingerprint-changed", "empty-fingerprint").contains(mode)) narrowed.put("scope", "changed");
                JSONObject unavailable = new JSONObject("{source:'unavailable',config_options:[]}");
                MainActivityGoalTest.ShadowClient.responder = call -> call.get(0).equals("GET")
                        ? mode.equals("failure") ? "{status:503,body:'{error:offline}'}" : envelope(mode.equals("unavailable") ? unavailable : narrowed)
                        : envelope(created);
                int before = MainActivityGoalTest.ShadowClient.calls.size();
                View retry = text(h.get("failedSendRows"), "Retry"); assertNotNull(mode, retry); assertTrue(retry.isEnabled()); retry.performClick(); retry.performClick();
                assertEquals(mode, 1, h.io.jobs.size());
                completeIO(h);
                List<List<String>> retries = MainActivityGoalTest.ShadowClient.calls.subList(before, MainActivityGoalTest.ShadowClient.calls.size());
                assertEquals("/api/agents/config?project_id=project-one&backend=acp%3Aoriginal&chat_id=original-created", retries.get(0).get(1));
                assertTrue(retries.stream().noneMatch(call -> call.get(1).equals("/api/chats")));
                if (mode.equals("failure") || mode.equals("unavailable")) {
                    assertEquals(1, retries.size()); assertTrue(voice.file.isFile()); assertEquals("", h.get("chatID"));
                    assertNotNull(text(h.get("failedSendRows"), "Retry"));
                } else {
                    assertFalse(voice.file.exists()); assertEquals("original-created", h.get("chatID"));
                    List<String> upload = retries.stream().filter(call -> call.get(0).equals("UPLOAD")).findFirst().orElseThrow();
                    assertEquals("/api/chats/original-created/messages", upload.get(1));
                    JSONObject body = new JSONObject(upload.get(2)), fields = body.getJSONObject("fields");
                    assertEquals(originalBackend, fields.getString("backend"));
                    if (mode.equals("fingerprint-changed")) assertFalse(fields.has("config_options"));
                    else {
                        JSONObject config = new JSONObject(fields.getString("config_options"));
                        assertFalse(config.getBoolean("flag")); assertEquals(mode.equals("edited"), config.has("model"));
                        if (config.has("model")) assertEquals("new", config.getString("model"));
                    }
                    List<String> first = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(0).equals("UPLOAD")).findFirst().orElseThrow();
                    JSONObject firstBody = new JSONObject(first.get(2));
                    assertEquals(firstBody.getJSONObject("fields").getString("client_message_id"), fields.getString("client_message_id"));
                    assertEquals(firstBody.getJSONArray("files").toString(), body.getJSONArray("files").toString());
                    assertEquals(firstBody.getJSONObject("voice").toString(), body.getJSONObject("voice").toString());
                    assertEquals("Original voice caption", fields.getString("message"));
                }
                assertEquals("Keep current composer text", h.composer().input.getText().toString());
            }
    }

    @Test public void firstSuccessfulAcpVoiceQueuePreservesItsCapturedFalseAndNewerDraft() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true); VoiceFixture voice = new VoiceFixture()) {
            String backend = "acp:original"; JSONObject target = running(0).put("backend", backend); show(h, target);
            JSONObject catalog = new JSONObject("{source:'candidate',scope:'same',config_options:[{id:'model',name:'Model',category:'model',type:'select',current_value:null,options:[{value:'old',name:'Old'},{value:'new',name:'New'}]},{id:'flag',name:'Flag',type:'boolean',current_value:null}]}");
            h.set("backend", backend); h.set("agents", new JSONArray().put(new JSONObject().put("backend", backend).put("enabled", true).put("installed", true).put("capabilities", new JSONObject("{config_catalog:true}"))));
            h.set("asrReady", true); h.call("updateComposer"); MainActivityGoalTest.ShadowClient.response = envelope(catalog); completeIO(h);
            NativeAgentConfigController controller = h.get("agentConfig"); controller.saveDraft(new JSONObject("{model:'old',flag:false}"));
            h.composer().input.setText("Queued caption"); voice.send(h);
            controller.saveDraft(new JSONObject("{model:'new',flag:false}")); h.composer().input.setText("Newer composer text");
            MainActivityGoalTest.ShadowClient.responder = call -> envelope(target); completeIO(h);
            JSONObject fields = new JSONObject(MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(0).equals("UPLOAD")).findFirst().orElseThrow().get(2)).getJSONObject("fields");
            assertEquals("queue", fields.getString("delivery")); assertEquals("Queued caption", fields.getString("message"));
            JSONObject captured = new JSONObject(fields.getString("config_options")); assertEquals("old", captured.getString("model")); assertFalse(captured.getBoolean("flag"));
            assertEquals("new", controller.choices().getString("model")); assertFalse(controller.choices().getBoolean("flag"));
            assertEquals("Newer composer text", h.composer().input.getText().toString()); assertFalse(voice.file.exists());
            assertNull(h.get("pendingSend")); assertFalse(h.<Boolean>get("busy"));
        }
    }

    @Test public void ordinaryAndAdoptedAcpVoiceRetriesNormalizeTheirOwnSnapshot() throws Exception {
        for (String origin : List.of("ordinary", "adopted", "queue")) for (String mode : List.of("snapshot", "edited", "hydrated-edit", "foreign-edit", "failure", "unavailable", "changed")) {
            boolean adopted = origin.equals("adopted"), queued = origin.equals("queue");
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(!adopted); VoiceFixture voice = new VoiceFixture()) {
                String targetID = adopted ? "voice-created" : "chat-one", backend = "acp:original";
                JSONObject target = (queued ? running(0) : h.chat(targetID)).put("backend", backend).put("project_id", "project-one");
                if (!adopted) show(h, target);
                JSONObject catalog = new JSONObject("{source:'candidate',scope:'original',config_options:[{id:'model',name:'Model',category:'model',type:'select',current_value:null,options:[{value:'old',name:'Old'},{value:'new',name:'New'}]},{id:'flag',name:'Flag',type:'boolean',current_value:null}]}");
                h.set("backend", backend); h.set("agents", new JSONArray().put(new JSONObject().put("backend", backend).put("enabled", true).put("installed", true).put("capabilities", new JSONObject("{config_catalog:true}"))));
                h.set("asrReady", true); h.call("updateComposer");
                MainActivityGoalTest.ShadowClient.response = envelope(catalog); completeIO(h);
                NativeAgentConfigController controller = h.get("agentConfig"); controller.saveDraft(new JSONObject("{model:'old',flag:false}"));
                h.composer().input.setText("Captured caption"); addDraftFile(h); voice.send(h);
                MainActivityGoalTest.ShadowClient.responder = call -> call.get(1).equals("/api/chats") ? envelope(target)
                        : call.get(0).equals("GET") ? envelope(catalog) : "{status:500,body:'{error:transcription}'}";
                completeIO(h); assertEquals(targetID, h.get("chatID")); assertTrue(voice.file.isFile());
                if (queued) {
                    target.put("status", "completed"); target.getJSONArray("turns").getJSONObject(0).put("status", "completed"); show(h, target);
                }
                if (mode.equals("foreign-edit")) {
                    controller.loadDirectory(); String foreign = envelope(NativeChatState.copy(catalog).put("scope", "foreign"));
                    MainActivityGoalTest.ShadowClient.responder = call -> foreign; completeIO(h);
                }
                if (mode.equals("hydrated-edit")) {
                    NativeFileModel files = new NativeFileModel("project-one", targetID); files.receiveWorkspace(new JSONObject("{path:'/hydrated/workspace',available:true}")); h.set("fileState", files);
                    MainActivityGoalTest.ShadowClient.responder = call -> envelope(catalog); h.call("updateComposer"); completeIO(h);
                }
                boolean edited = mode.equals("edited") || mode.equals("hydrated-edit");
                if (edited || mode.equals("foreign-edit")) controller.saveDraft(new JSONObject("{model:'new',flag:false}"));
                h.composer().input.setText("New composer text");
                JSONObject narrowed = NativeChatState.copy(catalog);
                narrowed.getJSONArray("config_options").getJSONObject(0).put("options", new JSONArray("[{value:'new',name:'New'}]"));
                if (mode.equals("changed")) narrowed = new JSONObject("{source:'unavailable',scope:'different',config_options:[]}");
                String retryCatalog = envelope(mode.equals("unavailable") ? new JSONObject("{source:'unavailable',config_options:[]}") : narrowed);
                MainActivityGoalTest.ShadowClient.responder = call -> call.get(0).equals("GET")
                        ? mode.equals("failure") ? "{status:503,body:'{error:offline}'}" : retryCatalog : envelope(target);
                int before = MainActivityGoalTest.ShadowClient.calls.size();
                View retry = text(h.get("failedSendRows"), "Retry"); assertNotNull(origin + "/" + mode, retry); assertTrue(retry.isEnabled());
                retry.performClick(); completeIO(h);
                List<List<String>> calls = MainActivityGoalTest.ShadowClient.calls.subList(before, MainActivityGoalTest.ShadowClient.calls.size());
                assertEquals("/api/agents/config?project_id=project-one&backend=acp%3Aoriginal&chat_id=" + targetID, calls.get(0).get(1));
                assertTrue(calls.stream().noneMatch(call -> call.get(1).equals("/api/chats")));
                if (mode.equals("failure") || mode.equals("unavailable")) {
                    assertEquals(1, calls.size()); assertTrue(voice.file.isFile()); assertNotNull(text(h.get("failedSendRows"), "Retry"));
                } else {
                    JSONObject body = new JSONObject(calls.stream().filter(call -> call.get(0).equals("UPLOAD")).findFirst().orElseThrow().get(2));
                    JSONObject fields = body.getJSONObject("fields");
                    assertEquals(queued ? "queue" : "", fields.optString("delivery"));
                    if (queued) { assertNull(h.get("pendingSend")); assertFalse(h.<Boolean>get("busy")); }
                    if (mode.equals("changed")) assertFalse(fields.has("config_options"));
                    else {
                        JSONObject config = new JSONObject(fields.getString("config_options")); assertFalse(config.getBoolean("flag"));
                        assertEquals(edited, config.has("model")); if (config.has("model")) assertEquals("new", config.getString("model"));
                    }
                    JSONObject first = new JSONObject(MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(0).equals("UPLOAD")).findFirst().orElseThrow().get(2));
                    assertEquals(first.getJSONObject("fields").getString("client_message_id"), fields.getString("client_message_id"));
                    assertEquals("Captured caption", fields.getString("message")); assertEquals(first.getJSONArray("files").toString(), body.getJSONArray("files").toString());
                    assertEquals(first.getJSONObject("voice").toString(), body.getJSONObject("voice").toString()); assertFalse(voice.file.exists());
                }
                assertEquals("New composer text", h.composer().input.getText().toString());
                if (mode.equals("foreign-edit") || edited) assertEquals("new", controller.choices().getString("model"));
            }
        }
    }

    @Test public void failedVoiceSurvivesRepeatedServerSwitchesAndRetriesWithTheSameID() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true); VoiceFixture voice = new VoiceFixture()) {
            JSONObject original = running(0);
            h.set("asrReady", true); show(h, original);
            h.composer().input.setText("Caption for first server"); addDraftFile(h); voice.send(h);
            MainActivityGoalTest.ShadowClient.responder = call -> "{status:500,body:'{error:\"Transcription failed\"}'}";
            h.io.run();
            String id = uploadID(MainActivityGoalTest.ShadowClient.calls.get(0));
            h.composer().input.setText("Newer draft");
            ServerProfiles servers = h.get("serverProfiles");
            ServerProfiles.Server first = servers.active(), other = disabledServer(servers);
            for (int i = 0; i < 2; i++) {
                selectServer(h, other);
                assertTrue(voice.file.isFile());
                assertTrue(h.<java.util.Map<?, ?>>get("drafts").isEmpty());
                selectServer(h, first);
                reconnect(h, original);
                assertTrue(voice.file.isFile());
                assertEquals("Newer draft", h.composer().input.getText().toString());
                assertNotNull(text(h.get("failedSendRows"), "Caption for first server"));
            }
            MainActivityGoalTest.ShadowClient.responder = call -> envelope(original);
            text(h.get("failedSendRows"), "Retry").performClick();
            h.io.run();
            List<List<String>> calls = MainActivityGoalTest.ShadowClient.calls;
            assertEquals(2, calls.size());
            assertEquals(id, uploadID(calls.get(1)));
            assertEquals(calls.get(0).get(2), calls.get(1).get(2));
            assertFalse(voice.file.exists());
        }
    }

    @Test public void disconnectKeepsTheRestoredDraftThroughAnInPlaceNetworkHandoff() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true); VoiceFixture voice = new VoiceFixture()) {
            MainActivityConnectionTest.connectionQueue(h);
            JSONObject original = running(0);
            h.set("asrReady", true); show(h, original);
            h.composer().input.setText("Retained after disconnect"); voice.send(h);
            Runnable upload = h.io.jobs.remove(0);
            h.call("disconnect");
            upload.run();
            assertTrue(voice.file.isFile());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            reconnect(h, original);
            assertNotNull(text(h.get("failedSendRows"), "Retained after disconnect"));
            h.call("beginNetworkHandoff");
            assertTrue(voice.file.isFile());
            reconnect(h, original);
            assertNotNull(text(h.get("failedSendRows"), "Retained after disconnect"));
        }
    }

    @Test public void switchingAfterAnUploadStartsParksItOnlyOnTheOriginAndIgnoresTheLateResult() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false); VoiceFixture voice = new VoiceFixture()) {
            ServerProfiles servers = h.get("serverProfiles");
            ServerProfiles.Server first = servers.active(), other = disabledServer(servers);
            String id = "6a4c91ad86dc42b894b63fe95823bbdc";
            JSONObject created = h.chat(id).put("project_id", "project-one");
            h.set("asrReady", true);
            h.composer().input.setText("Interrupted recording"); voice.send(h);
            MainActivityGoalTest.ShadowClient.responder = call -> envelope(created);
            h.io.run(); // Create and adopt on the original server before upload starts.
            Runnable upload = h.io.jobs.remove(0);
            upload.run(); // Queue the reply, but switch before the main thread receives it.
            selectServer(h, other);
            Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            assertTrue(voice.file.isFile());
            assertTrue(h.<java.util.Map<?, ?>>get("drafts").isEmpty());
            assertTrue(h.<java.util.Map<?, ?>>get("localVoiceFiles").isEmpty());
            assertNull(h.get("voiceSend"));
            selectServer(h, first);
            reconnect(h, created);
            assertEquals(id, h.get("chatID"));
            text(h.get("failedSendRows"), "Retry").performClick();
            NativeDialog confirm = h.get("voiceQueueEditor");
            assertNotNull(confirm);
            assertTrue(h.io.jobs.isEmpty());
            text(confirm.actions, "Retry").performClick();
            h.io.run();
            List<List<String>> calls = MainActivityGoalTest.ShadowClient.calls;
            assertEquals(3, calls.size());
            assertEquals("/api/chats/" + id + "/messages", calls.get(2).get(1));
            assertEquals(uploadID(calls.get(1)), uploadID(calls.get(2)));
            assertFalse(voice.file.exists());
        }
    }

    @Test public void parkedVoiceFilesAreReleasedWhenTheirAccountIsReplacedOrTheActivityIsDestroyed() throws Exception {
        for (boolean replaceAccount : new boolean[] {false, true}) try (VoiceFixture voice = new VoiceFixture()) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                h.set("asrReady", true); show(h, running(0)); voice.send(h);
                ServerProfiles servers = h.get("serverProfiles");
                ServerProfiles.Server first = servers.active();
                Runnable upload = h.io.jobs.remove(0);
                selectServer(h, disabledServer(servers));
                upload.run();
                assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
                assertTrue(voice.file.isFile());
                if (replaceAccount) {
                    ReflectionHelpers.callInstanceMethod(h.activity, "rememberAccount",
                            ReflectionHelpers.ClassParameter.from(ServerProfiles.Server.class, first),
                            ReflectionHelpers.ClassParameter.from(JSONObject.class, new JSONObject().put("id", "bob")));
                    assertFalse(voice.file.exists());
                    selectServer(h, first);
                    assertTrue(h.<java.util.Map<?, ?>>get("drafts").isEmpty());
                }
            }
            assertFalse(voice.file.exists());
        }
    }

    private static String uploadID(List<String> call) throws Exception {
        return new JSONObject(call.get(2)).getJSONObject("fields").getString("client_message_id");
    }

    private static ServerProfiles.Server disabledServer(ServerProfiles servers) {
        ServerProfiles.Server other = servers.add("Other");
        servers.active().enabled = false;
        other.enabled = false;
        return other;
    }

    private static void selectServer(MainActivityGoalTest.Harness h, ServerProfiles.Server server) {
        ReflectionHelpers.callInstanceMethod(h.activity, "selectServer", ReflectionHelpers.ClassParameter.from(String.class, server.id));
    }

    private void reconnect(MainActivityGoalTest.Harness h, JSONObject chat) throws Exception {
        h.set("user", new JSONObject().put("id", "alice"));
        h.set("client", new Client("unused", "https://fixture.invalid"));
        h.set("connected", true); h.set("asrReady", true);
        h.set("permissionCatalog", new JSONObject().put("modes", new JSONArray().put(new JSONObject().put("id", "ask").put("available", true))));
        h.set("permission", "ask");
        h.call("closeDrawer"); h.call("render"); show(h, chat);
    }

    @Test public void voiceWavIsReleasedWhenUploadCallbacksAreDropped() throws Exception {
        for (String exit : List.of("logout", "destroy")) {
            MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true);
            try (VoiceFixture voice = new VoiceFixture()) {
                h.set("asrReady", true); show(h, running(0));
                h.composer().input.setText("Do not leak this recording");
                voice.send(h);
                Runnable upload = h.io.jobs.remove(0);
                if (exit.equals("destroy")) {
                    h.close(); h = null;
                    upload.run();
                } else {
                    h.call("logout");
                    MainActivityGoalTest.ShadowClient.responder = call -> envelope(new JSONObject());
                    h.io.run();
                    upload.run();
                }
                assertFalse(exit, voice.file.exists());
                assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(0).equals("UPLOAD")));
            } finally { if (h != null) h.close(); }
        }
    }

    @Test public void terminalMicrophoneReadErrorIsShownAndLetsTheUserRecordAgain() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Shadows.shadowOf(h.activity).grantPermissions(android.Manifest.permission.RECORD_AUDIO);
            h.set("asrReady", true); show(h, running(0));
            h.composer().input.setText("Keep the unsent draft");
            h.composer().voice.performClick();
            java.util.concurrent.atomic.AtomicInteger reads = new java.util.concurrent.atomic.AtomicInteger();
            org.robolectric.shadows.ShadowAudioRecord.setSource(new org.robolectric.shadows.ShadowAudioRecord.AudioRecordSource() {
                @Override public int readInShortArray(short[] chunk, int start, int size, boolean blocking) {
                    return reads.incrementAndGet() == 1 ? 0 : android.media.AudioRecord.ERROR_DEAD_OBJECT;
                }
            });
            try {
                NativeVoiceTest.touch(h.composer().send, android.view.MotionEvent.ACTION_DOWN);
                NativeVoiceTest.await(() -> h.get("voiceRecorder") == null);
                assertEquals(2, reads.get());
                assertNull(h.get("voiceClip"));
                assertNotNull(text(h.get("root"), "Microphone recording failed"));
                assertEquals("Keep the unsent draft", h.composer().input.getText().toString());
                assertEquals("Start voice recording", h.composer().send.getContentDescription());
                assertTrue(h.composer().send.isEnabled());
                assertTrue(h.io.jobs.isEmpty());
            } finally {
                org.robolectric.shadows.ShadowAudioRecord.clearSource();
            }
        }
    }

    @Test public void microphonePermissionCannotBeReplacedByAnotherSelection() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            String microphone = android.Manifest.permission.RECORD_AUDIO;
            org.robolectric.shadows.ShadowActivity activity = Shadows.shadowOf(h.activity);
            activity.denyPermissions(microphone);
            h.set("asrReady", true); show(h, running(0));
            h.composer().voice.performClick();
            h.composer().send.performClick();
            org.robolectric.shadows.ShadowActivity.PermissionsRequest original = activity.getLastRequestedPermission();
            assertNotNull(original);
            assertArrayEquals(new String[] {microphone}, original.requestedPermissions);
            selectChat(h, "chat-two"); show(h, running(0).put("id", "chat-two"));
            assertEquals("Switch to voice input", h.composer().voice.getContentDescription());
            assertEquals(View.VISIBLE, h.composer().input.getVisibility());
            h.composer().voice.performClick();
            assertFalse(h.composer().send.isEnabled());
            h.call("startVoiceRecording");
            assertSame(original, activity.getLastRequestedPermission());
            activity.grantPermissions(microphone);
            h.activity.onRequestPermissionsResult(original.requestCode, original.requestedPermissions,
                    new int[]{android.content.pm.PackageManager.PERMISSION_GRANTED});
            assertFalse(h.<Boolean>get("voiceRecording"));
            assertTrue(h.composer().send.isEnabled());
            assertEquals("Start voice recording", h.composer().send.getContentDescription());
            assertEquals("", h.<String>get("goalError"));
        }
    }

    @Test public void microphoneGrantInTheSameChatRequiresAnotherPress() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            String microphone = android.Manifest.permission.RECORD_AUDIO;
            org.robolectric.shadows.ShadowActivity activity = Shadows.shadowOf(h.activity);
            activity.denyPermissions(microphone);
            h.set("asrReady", true); show(h, running(0));
            h.composer().voice.performClick();
            NativeVoiceTest.touch(h.composer().send, android.view.MotionEvent.ACTION_DOWN);
            assertFalse(h.composer().send.isEnabled());
            org.robolectric.shadows.ShadowActivity.PermissionsRequest request = activity.getLastRequestedPermission();
            assertNotNull(request);
            activity.grantPermissions(microphone);
            h.activity.onRequestPermissionsResult(request.requestCode, request.requestedPermissions,
                    new int[]{android.content.pm.PackageManager.PERMISSION_GRANTED});
            NativeVoiceTest.touch(h.composer().send, android.view.MotionEvent.ACTION_UP);
            assertFalse(h.<Boolean>get("voiceRecording"));
            assertNull(h.get("voiceClip"));
            assertEquals("Start voice recording", h.composer().send.getContentDescription());
            assertTrue(h.io.jobs.isEmpty());
        }
    }

    @Test public void cancelAndChatChangeReleasePreviewWithoutDiscardingDraftText() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.set("asrReady", true); show(h, running(0));
            h.composer().input.setText("Keep this draft");
            addDraftFile(h);
            h.call("renderFiles");
            for (String exit : List.of("voice cancel", "text cancel", "chat switch")) try (VoiceFixture voice = new VoiceFixture()) {
                h.composer().voice.performClick();
                h.set("voiceClip", voice.recorded); h.call("updateComposer");
                assertEquals("Send voice message", h.composer().send.getContentDescription());
                if (exit.equals("chat switch")) {
                    selectChat(h, "chat-two"); show(h, running(0).put("id", "chat-two"));
                    assertTrue(h.composer().input.getText().toString().isEmpty());
                    assertEquals("Switch to voice input", h.composer().voice.getContentDescription());
                    assertEquals(View.GONE, h.composer().voiceBar.getVisibility());
                } else {
                    if (exit.equals("text cancel")) h.composer().voice.performClick();
                    h.composer().voiceBar.cancelButton.performClick();
                    assertEquals(exit.equals("voice cancel") ? "Start voice recording" : "Send message",
                            h.composer().send.getContentDescription());
                    if (exit.equals("voice cancel")) h.composer().voice.performClick();
                    assertEquals("Keep this draft", h.composer().input.getText().toString());
                    assertEquals(1, h.composer().attachments.getChildCount());
                }
                assertFalse(exit, voice.file.exists());
                assertNull(h.get("voiceClip"));
            }
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(0).equals("UPLOAD")));
        }
    }

    private static void completeIO(MainActivityGoalTest.Harness h) {
        while (!h.io.jobs.isEmpty()) {
            h.io.jobs.remove(0).run();
            Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
        }
    }

    private static void selectChat(MainActivityGoalTest.Harness h, String id) {
        ReflectionHelpers.callInstanceMethod(h.activity, "selectChat", ReflectionHelpers.ClassParameter.from(String.class, id));
    }

    private static final class VoiceFixture implements AutoCloseable {
        final java.io.File file;
        final NativeVoiceRecorder.RecordedVoice recorded;
        VoiceFixture() throws Exception {
            short[] samples = new short[NativeVoiceRecorder.SAMPLE_RATE / 2]; samples[40] = 2000;
            byte[] wav = NativeVoiceRecorder.encodePCM16WAV(samples, NativeVoiceRecorder.SAMPLE_RATE);
            file = java.io.File.createTempFile("android-recording-", ".wav");
            java.nio.file.Files.write(file.toPath(), wav);
            recorded = new NativeVoiceRecorder.RecordedVoice(wav, 500, new int[] {25, 75}, file);
        }
        void send(MainActivityGoalTest.Harness h) {
            ReflectionHelpers.callInstanceMethod(h.activity, "sendVoice", ReflectionHelpers.ClassParameter.from(NativeVoiceRecorder.RecordedVoice.class, recorded));
            assertEquals(1, h.io.jobs.size());
        }
        @Override public void close() throws Exception { java.nio.file.Files.deleteIfExists(file.toPath()); }
    }

    private void addDraftFile(MainActivityGoalTest.Harness h) throws Exception {
        Class<?> type = Class.forName("com.cloudgeek.spool.android.MainActivity$Attachment");
        Object file = ReflectionHelpers.callConstructor(type, ReflectionHelpers.ClassParameter.from(String.class, "notes.txt"),
                ReflectionHelpers.ClassParameter.from(String.class, "text/plain"), ReflectionHelpers.ClassParameter.from(byte[].class, new byte[] {65}));
        ReflectionHelpers.<List<Object>>getField(ReflectionHelpers.callInstanceMethod(h.activity, "draft"), "files").add(file);
    }

    @Test public void anEditConflictKeepsTheCurrentDraftAndDoesNotRestoreADuplicate() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            show(h, running(1)); h.composer().input.setText("Keep this");
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try {
                    if (new JSONObject(call.get(2)).getString("action").equals("draft"))
                        return envelope(new JSONObject().put("message", "Already sent").put("files", new JSONArray()));
                    return new JSONObject().put("status", 409).put("body", new JSONObject().put("error", "This message is no longer queued").toString()).toString();
                } catch (Exception error) { throw new AssertionError(error); }
            };
            action(h, 0, "Queued message actions").performClick();
            h.<NativeUi>get("ui").activePopover.content.getChildAt(0).performClick();
            h.io.run(); h.io.run();
            assertEquals("Keep this", h.composer().input.getText().toString());
            assertEquals("This message is no longer queued", h.<String>get("goalError"));
            assertTrue(h.composer().input.isEnabled());
            assertEquals(0, h.composer().attachments.getChildCount());
        }
    }

    @Test public void anEditCompletedAfterNavigationReturnsToItsOwnChat() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject original = running(1), other = h.chat("chat-two").put("project_id", "project-one");
            h.set("chats", new JSONArray().put(original).put(other));
            show(h, original);
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try {
                    if (new JSONObject(call.get(2)).getString("action").equals("draft"))
                        return envelope(new JSONObject().put("message", "Recovered for chat one").put("files", new JSONArray()));
                    return envelope(running(0).put("updated_at", 21));
                } catch (Exception error) { throw new AssertionError(error); }
            };
            action(h, 0, "Queued message actions").performClick();
            h.<NativeUi>get("ui").activePopover.content.getChildAt(0).performClick();
            h.io.run(); // The cancellation has been sent when the user navigates.
            ReflectionHelpers.callInstanceMethod(h.activity, "selectChat", ReflectionHelpers.ClassParameter.from(String.class, "chat-two"));
            show(h, other);
            h.composer().input.setText("Chat two draft");
            h.io.run();
            assertEquals("Chat two draft", h.composer().input.getText().toString());
            ReflectionHelpers.callInstanceMethod(h.activity, "selectChat", ReflectionHelpers.ClassParameter.from(String.class, "chat-one"));
            show(h, running(0).put("updated_at", 21));
            assertEquals("Recovered for chat one", h.composer().input.getText().toString());
            assertTrue(h.<java.util.Map<?, ?>>get("editedQueueDrafts").isEmpty());
        }
    }

    @Test public void queueHandlesMoveTheSelectedMessageRelativeToItsNeighbor() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            show(h, running(3));
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try {
                    JSONObject payload = new JSONObject(call.get(2));
                    assertEquals("move", payload.getString("action"));
                    assertEquals("queued-1", payload.getString("id"));
                    assertEquals("queued-0", payload.getString("before_id"));
                    JSONObject result = running(3).put("updated_at", 21);
                    JSONArray messages = result.getJSONArray("queued_messages");
                    result.put("queued_messages", new JSONArray().put(messages.get(1)).put(messages.get(0)).put(messages.get(2)));
                    return envelope(result);
                } catch (Exception error) { throw new AssertionError(error); }
            };
            View grip = action(h, 1, "Drag to reorder");
            assertTrue(grip.dispatchKeyEvent(new KeyEvent(KeyEvent.ACTION_DOWN, KeyEvent.KEYCODE_DPAD_UP)));
            h.io.run();
            assertEquals("queued-1", h.<JSONObject>get("chat").getJSONArray("queued_messages").getJSONObject(0).getString("id"));
        }
    }

    @Test public void aRejectedReorderReturnsToTheServerOrder() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            show(h, running(3));
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return new JSONObject().put("status", 500).put("body", new JSONObject().put("error", "Move failed").toString()).toString(); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            View grip = action(h, 1, "Drag to reorder");
            assertTrue(grip.dispatchKeyEvent(new KeyEvent(KeyEvent.ACTION_DOWN, KeyEvent.KEYCODE_DPAD_UP)));
            ViewGroup rows = (ViewGroup) h.<NativeQueuedMessages>get("queuedView").getChildAt(0);
            assertEquals("queued-1", rows.getChildAt(0).getTag());
            h.io.run(); NativeMarkwonHistoryTest.layout(h.get("root"));
            rows = (ViewGroup) h.<NativeQueuedMessages>get("queuedView").getChildAt(0);
            assertEquals("queued-0", rows.getChildAt(0).getTag());
            assertEquals("Move failed", h.<String>get("goalError"));
            assertTrue(action(h, 1, "Drag to reorder").isEnabled());
        }
    }

    @Test public void draggingAHandleDropsTheMessageAtTheSelectedPosition() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            show(h, running(3));
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try {
                    JSONObject payload = new JSONObject(call.get(2));
                    assertEquals("move", payload.getString("action"));
                    assertEquals("queued-2", payload.getString("id"));
                    assertEquals("queued-0", payload.getString("before_id"));
                    return envelope(running(3).put("updated_at", 21));
                } catch (Exception error) { throw new AssertionError(error); }
            };
            View grip = action(h, 2, "Drag to reorder");
            NativeQueuedMessages queue = h.get("queuedView");
            View row = (View) grip.getParent();
            float x = queue.getChildAt(0).getLeft() + row.getLeft() + grip.getLeft() + grip.getWidth() / 2f;
            float startY = queue.getChildAt(0).getTop() + row.getTop() + grip.getTop() + grip.getHeight() / 2f;
            long down = android.os.SystemClock.uptimeMillis();
            for (int type : new int[] {android.view.MotionEvent.ACTION_DOWN, android.view.MotionEvent.ACTION_MOVE,
                    android.view.MotionEvent.ACTION_UP}) {
                android.view.MotionEvent event = android.view.MotionEvent.obtain(down, android.os.SystemClock.uptimeMillis(),
                        type, x, type == android.view.MotionEvent.ACTION_DOWN ? startY : 2f, 0);
                try { assertTrue(queue.dispatchTouchEvent(event)); } finally { event.recycle(); }
                if (type == android.view.MotionEvent.ACTION_MOVE) {
                    Shadows.shadowOf(android.os.Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(80));
                    assertTrue("Neighbors make room while the row follows the touch inside the queue", queue.getChildAt(0) instanceof ViewGroup
                            && ((ViewGroup) queue.getChildAt(0)).getChildAt(0).getTranslationY() > 0);
                } else if (type == android.view.MotionEvent.ACTION_UP) {
                    ViewGroup rows = (ViewGroup) queue.getChildAt(0);
                    assertEquals("Drop shows the new order before the network response", "queued-2", rows.getChildAt(0).getTag());
                }
            }
            h.io.run();
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
        }
    }

    @Test public void aQueueRequestLeftBehindByANetworkHandoffNoLongerBlocksTheQueue() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            MainActivityConnectionTest.connectionQueue(h);
            show(h, running(0));
            h.composer().input.setText("Queued while running"); h.composer().send.performClick();
            assertEquals(1, h.io.jobs.size()); assertEquals("", h.composer().input.getText().toString());
            h.composer().input.setText("Typed meanwhile"); h.composer().send.performClick();
            assertEquals("One queue request is in flight at a time", 1, h.io.jobs.size());
            assertEquals("Send message", h.composer().send.getContentDescription()); assertFalse(h.composer().send.isEnabled());

            h.call("beginNetworkHandoff");
            assertTrue("The cleared draft's fate is reported: " + h.<String>get("goalError"), h.<String>get("goalError").startsWith("Send status unknown"));
            h.io.run();
            assertTrue("A request of the earlier connection must not reach the transport", MainActivityGoalTest.ShadowClient.calls.isEmpty());

            // The connection is back with the same chat.
            h.set("client", new Client("unused", "https://fixture.invalid")); h.set("connected", true); h.set("connecting", false); h.set("busy", false);
            show(h, running(1));
            assertEquals("Typed meanwhile", h.composer().input.getText().toString());
            assertTrue("The send button must work again", h.composer().send.isEnabled());
            MainActivityGoalTest.ShadowClient.responder = call -> { try { return envelope(running(2)); } catch (Exception error) { throw new AssertionError(error); } };
            h.composer().send.performClick(); h.io.run();
            List<String> call = MainActivityGoalTest.ShadowClient.calls.get(0);
            assertEquals("/api/chats/chat-one/messages", call.get(1));
            assertEquals("Typed meanwhile", new JSONObject(call.get(2)).getString("message")); assertEquals("queue", new JSONObject(call.get(2)).getString("delivery"));

            // A queued row's action left behind the same way does not disable the rows either.
            NativeQueuedMessages queue = h.get("queuedView");
            ((android.view.ViewGroup) ((android.view.ViewGroup) queue.getChildAt(0)).getChildAt(0)).getChildAt(2).performClick();
            assertEquals(1, h.io.jobs.size());
            h.call("beginNetworkHandoff"); h.io.run();
            h.set("client", new Client("unused", "https://fixture.invalid")); h.set("connected", true); h.set("connecting", false); h.set("busy", false);
            show(h, running(2));
            queue = h.get("queuedView");
            View steer = ((android.view.ViewGroup) ((android.view.ViewGroup) queue.getChildAt(0)).getChildAt(0)).getChildAt(2);
            assertTrue(steer.isEnabled()); steer.performClick(); h.io.run();
            call = MainActivityGoalTest.ShadowClient.calls.get(MainActivityGoalTest.ShadowClient.calls.size() - 1);
            assertEquals("/api/chats/chat-one/queue", call.get(1)); assertEquals("steer", new JSONObject(call.get(2)).getString("action"));
        }
    }

    @Test public void aLongQueueScrollsWithinItsOwnHeightAndLeavesTheComposerOnScreen() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            NativeUi ui = h.get("ui");
            show(h, running(2));
            NativeQueuedMessages queue = h.get("queuedView");
            assertEquals(2, queue.rows()); assertEquals(ui.dp(1) + 2 * ui.dp(NativeQueuedMessages.ROW_HEIGHT_DP), queue.getHeight());
            assertEquals(ui.dp(16), queue.getLeft() - h.composer().box.getLeft());
            assertEquals(ui.dp(16), h.composer().box.getRight() - queue.getRight());
            assertFalse("A short queue has nothing to scroll", queue.canScrollVertically(1));
            int[] at = new int[2]; h.composer().box.getLocationInWindow(at); int composerTop = at[1], composerHeight = h.composer().box.getHeight();

            show(h, running(20));
            queue = h.get("queuedView");
            assertEquals(20, queue.rows()); assertEquals(ui.dp(NativeQueuedMessages.MAX_HEIGHT_DP), queue.getHeight());
            h.composer().box.getLocationInWindow(at);
            assertEquals("The composer keeps its size", composerHeight, h.composer().box.getHeight());
            assertEquals("Only the capped queue moves the composer's top", composerTop, at[1]);
            assertTrue("The composer stays on screen", at[1] + composerHeight <= 800);
            NativeMarkwonHistory history = h.get("markwonHistory");
            assertTrue("The conversation keeps room above the queue", history.getHeight() > ui.dp(200));

            // Every row is reachable, and still acts on its own message.
            assertTrue(queue.canScrollVertically(1));
            View list = queue.getChildAt(0);
            queue.scrollTo(0, list.getHeight() - queue.getHeight());
            assertFalse(queue.canScrollVertically(1));
            List<String> ids = new ArrayList<>();
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { ids.add(new JSONObject(call.get(2)).getString("id")); return envelope(running(19)); } catch (Exception error) { throw new AssertionError(error); }
            };
            View last = ((android.view.ViewGroup) list).getChildAt(19);
            assertTrue("The last row is in view", last.getBottom() - queue.getScrollY() <= queue.getHeight());
            action(h, 19, "Delete queued message").performClick(); h.io.run();
            assertEquals(List.of("queued-19"), ids);
        }
    }
}
