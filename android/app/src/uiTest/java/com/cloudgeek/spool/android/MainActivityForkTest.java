package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.os.Looper;
import android.view.View;
import android.view.ViewGroup;
import java.util.ArrayList;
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

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivityForkTest {
    private JSONObject chat(String id, String backend) throws Exception {
        return new JSONObject().put("id", id).put("title", "Fork test").put("project_id", "project-one")
                .put("backend", backend).put("model", "source-model").put("reasoning_effort", "high")
                .put("can_control", true).put("status", "completed").put("turns", new JSONArray().put(new JSONObject()
                        .put("id", "source-reply").put("native_turn_id", "native-reply").put("backend", backend)
                        .put("status", "completed").put("started_at", 1000).put("finished_at", 2000)
                        .put("part_start", 0).put("input_end", 1).put("part_end", 2)))
                .put("transcript", new JSONObject().put("parts", new JSONArray()
                        .put(new JSONObject().put("role", "user").put("kind", "text").put("text", "Prompt"))
                        .put(new JSONObject().put("role", "assistant").put("kind", "text").put("phase", "final_answer").put("text", "Answer"))));
    }
    private View labelled(View view, String label) {
        if (view.getContentDescription() != null && label.contentEquals(view.getContentDescription())) return view;
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) {
            View found = labelled(((ViewGroup) view).getChildAt(i), label); if (found != null) return found;
        }
        return null;
    }
    private void show(MainActivityGoalTest.Harness h, JSONObject chat) {
        h.set("chat", chat); h.call("renderChat"); NativeMarkwonHistoryTest.layout(h.get("root"));
    }
    private void respond(String backend) {
        MainActivityGoalTest.ShadowClient.responder = call -> {
            try {
                String id = call.get(1).endsWith("/fork") ? "forked-chat" : call.get(1).endsWith("/other-chat") ? "other-chat" : "chat-one";
                return new JSONObject().put("status", 201).put("body", chat(id, backend).toString()).toString();
            } catch (Exception error) { throw new AssertionError(error); }
        };
    }
    @Test public void forkBesideCopyUsesTheSourceAgentAndPreservesItsDraftInBothRenderers() throws Exception {
        for (boolean markwon : new boolean[] {false, true}) for (String backend : new String[] {"codex", "claude"})
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, markwon)) {
                h.<JSONObject>get("user").put("source_server_id", "fork-fixture");
                show(h, chat("chat-one", backend)); respond(backend);
                h.composer().input.setText("Keep source draft");
                View button = labelled(h.get("root"), "Fork from here"); assertNotNull(button); assertTrue(button.isEnabled());
                ViewGroup footer = (ViewGroup) button.getParent();
                assertEquals("Copy message", footer.getChildAt(footer.indexOfChild(button) - 1).getContentDescription());
                button.performClick(); button.performClick();
                h.composer().input.setText("Newer source draft"); h.io.run();
                assertEquals("forked-chat", h.<String>get("chatID"));
                List<String> request = MainActivityGoalTest.ShadowClient.calls.get(0);
                assertEquals("/api/chats/chat-one/fork", request.get(1));
                JSONObject body = new JSONObject(request.get(2)); assertEquals(backend, body.getString("backend"));
                assertEquals("source-reply", body.getString("turn_id")); assertEquals("source-model", body.getString("model"));
                assertEquals("high", body.getString("reasoning_effort"));
                long forks = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/fork")).count(); assertEquals(1, forks);
                ReflectionHelpers.callInstanceMethod(h.activity, "openChat", ReflectionHelpers.ClassParameter.from(String.class, "chat-one"));
                assertEquals("Newer source draft", h.composer().input.getText().toString());
            }
    }
    @Test public void forkResponseDoesNotReplaceANewerSelection() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            h.<JSONObject>get("user").put("source_server_id", "fork-fixture");
            show(h, chat("chat-one", "codex")); respond("codex");
            labelled(h.get("root"), "Fork from here").performClick();
            ReflectionHelpers.callInstanceMethod(h.activity, "openChat", ReflectionHelpers.ClassParameter.from(String.class, "other-chat"));
            h.io.run(); assertEquals("other-chat", h.<String>get("chatID")); assertFalse(h.<Boolean>get("busy"));
        }
    }
    private JSONObject history(int completed, boolean running) throws Exception {
        JSONObject value = chat("chat-one", "codex").put("updated_at", 1);
        JSONArray turns = new JSONArray(), parts = new JSONArray();
        for (int i = 0; i < completed; i++) {
            JSONObject turn = new JSONObject(value.getJSONArray("turns").getJSONObject(0).toString());
            turns.put(turn.put("id", "reply-" + i).put("native_turn_id", "native-" + i)
                    .put("part_start", parts.length()).put("input_end", parts.length() + 1).put("part_end", parts.length() + 2));
            parts.put(new JSONObject().put("role", "user").put("kind", "text").put("text", "Prompt " + i));
            parts.put(new JSONObject().put("role", "assistant").put("kind", "text").put("phase", "final_answer").put("text", "Answer " + i));
        }
        if (running) {
            turns.put(new JSONObject().put("id", "active-turn").put("native_turn_id", "native-active").put("backend", "codex")
                    .put("status", "running").put("started_at", 3000)
                    .put("part_start", parts.length()).put("input_end", parts.length() + 1).put("part_end", parts.length() + 1));
            parts.put(new JSONObject().put("role", "user").put("kind", "text").put("text", "Continue"));
            value.put("status", "running");
        }
        return value.put("turns", turns).put("transcript", new JSONObject().put("parts", parts));
    }
    private List<View> forkButtons(View view) {
        List<View> buttons = new ArrayList<>();
        if ("Fork from here".contentEquals(view.getContentDescription() == null ? "" : view.getContentDescription())) buttons.add(view);
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++)
            buttons.addAll(forkButtons(((ViewGroup) view).getChildAt(i)));
        return buttons;
    }
    private void frame(MainActivityGoalTest.Harness h) {
        for (int i = 0; i < 4; i++) {
            Shadows.shadowOf(Looper.getMainLooper()).idle(); NativeMarkwonHistoryTest.layout(h.get("root"));
        }
    }
    private void assertRetainedButtons(MainActivityGoalTest.Harness h, List<View> buttons, boolean enabled) {
        List<View> mounted = forkButtons(h.get("root"));
        // 命令提示会改变视口高度，允许离屏回收，但仍可见的旧按钮不能依赖重建。
        assertTrue("状态更新必须保留仍挂载的历史回复按钮", mounted.stream().anyMatch(buttons::contains));
        for (View button : mounted)
            assertEquals("所有已挂载的历史回复按钮必须采用当前聊天状态", enabled, button.isEnabled());
    }
    @Test public void historicalForkButtonsMountedWhileRunningEnableAfterOnlyTheActiveTurnFinishes() throws Exception {
        // 同时覆盖普通历史、原生虚拟化历史和 Markwon，旧轮次没有 changedTurns 重绑定。
        for (int mode = 0; mode < 3; mode++) for (boolean reportedRunning : new boolean[] {false, true})
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, mode == 2)) {
                h.<JSONObject>get("user").put("source_server_id", "fork-fixture");
                JSONObject value = history(mode == 1 ? 32 : 2, true);
                if (!reportedRunning) value.put("status", "completed");
                show(h, value); frame(h);
                if (mode == 1) assertNotNull(h.get("transcriptViewport"));
                List<View> buttons = forkButtons(h.get("root")); assertFalse("历史回复必须在运行期间挂载", buttons.isEmpty());
                assertRetainedButtons(h, buttons, false);
                h.call("startChat");
                JSONObject event = new JSONObject(value.toString()).put("status", "completed").put("updated_at", 2);
                JSONObject terminal = new JSONObject(value.getJSONArray("turns").getJSONObject(value.getJSONArray("turns").length() - 1).toString())
                        .put("status", "completed").put("finished_at", 4000);
                event.remove("turns"); event.put("turn", terminal);
                MainActivityGoalTest.ShadowClient.chatListener.onEvent("turn", event.toString());
                Shadows.shadowOf(Looper.getMainLooper()).idle();
                assertFalse(NativeChatState.hasRunningTurn(h.get("chat")));
                assertRetainedButtons(h, buttons, true);
            }
    }
    @Test public void mountedHistoricalForkButtonsFollowBusyGoalRequestsWithoutRebindingTheTranscript() throws Exception {
        for (int mode = 0; mode < 3; mode++) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, mode == 2)) {
            h.<JSONObject>get("user").put("source_server_id", "fork-fixture");
            show(h, history(mode == 1 ? 33 : 2, false)); frame(h);
            List<View> buttons = forkButtons(h.get("root")); assertFalse(buttons.isEmpty());
            assertRetainedButtons(h, buttons, true);
            for (int status : new int[] {200, 500}) {
                MainActivityGoalTest.ShadowClient.response = new JSONObject().put("status", status)
                        .put("body", new JSONObject().put(status == 200 ? "message" : "error", "Goal result").toString()).toString();
                h.send("/goal"); assertTrue(h.<Boolean>get("busy"));
                assertRetainedButtons(h, buttons, false);
                for (View button : buttons) button.performClick();
                assertEquals("禁用的分叉按钮不能排入请求", 1, h.io.jobs.size());
                h.io.run(); assertFalse(h.<Boolean>get("busy")); frame(h);
                assertRetainedButtons(h, buttons, true);
            }
            assertEquals(2, MainActivityGoalTest.ShadowClient.calls.size());
            for (List<String> call : MainActivityGoalTest.ShadowClient.calls) assertEquals("/api/chats/chat-one/goal", call.get(1));
        }
    }
    @Test public void cachedHistoricalFooterReadsTheLatestBusyStateWhenItReattachesWithoutBinding() throws Exception {
        for (boolean markwon : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, markwon)) {
            h.<JSONObject>get("user").put("source_server_id", "fork-fixture");
            show(h, chat("chat-one", "codex")); frame(h);
            View button = labelled(h.get("root"), "Fork from here"); assertNotNull(button); assertTrue(button.isEnabled());
            View footer = (View) button.getParent(); ViewGroup parent = (ViewGroup) footer.getParent();
            int index = parent.indexOfChild(footer); ViewGroup.LayoutParams params = footer.getLayoutParams();
            parent.removeView(footer);
            h.send("/goal"); assertTrue(h.<Boolean>get("busy"));
            assertTrue("已离屏的 footer 必须解除聊天状态订阅", button.isEnabled());
            // 直接挂回同一个缓存 footer，不能靠 renderer 再次调用 fork() 修正状态。
            parent.addView(footer, index, params); assertFalse(button.isEnabled());
            parent.removeView(footer);
            h.io.run(); assertFalse(h.<Boolean>get("busy"));
            assertFalse("结束请求不能通知已离屏的 footer", button.isEnabled());
            parent.addView(footer, index, params); assertTrue(button.isEnabled());
            assertSame(button, labelled(footer, "Fork from here"));
        }
    }
    @Test public void runningReadOnlyAutomationAndLegacyRepliesCannotFork() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            JSONObject value = chat("chat-one", "codex"); value.put("status", "running"); show(h, value);
            View button = labelled(h.get("root"), "Fork from here"); assertNotNull(button); assertFalse(button.isEnabled());
            for (String field : new String[] {"read-only", "automation", "legacy", "running"}) {
                value = chat("chat-one", "codex");
                if (field.equals("read-only")) value.put("can_edit", false);
                if (field.equals("automation")) value.put("automation_chat", true);
                if (field.equals("legacy")) value.getJSONArray("turns").getJSONObject(0).put("native_turn_id", "record-legacy");
                if (field.equals("running")) value.getJSONArray("turns").getJSONObject(0).put("status", "running");
                show(h, value); assertNull(field, labelled(h.get("root"), "Fork from here"));
            }
        }
    }
}
