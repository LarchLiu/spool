package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.widget.TextView;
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
public class MainActivityMarkwonTest {
    private static <T> java.util.List<T> views(android.view.View root, Class<T> type) {
        java.util.List<T> result = new java.util.ArrayList<>(); if (type.isInstance(root)) result.add(type.cast(root));
        if (root instanceof android.view.ViewGroup) for (int i = 0; i < ((android.view.ViewGroup) root).getChildCount(); i++)
            result.addAll(views(((android.view.ViewGroup) root).getChildAt(i), type));
        return result;
    }

    @Test public void processTogglesUseCachedTurnDataAndKeepSteeringFilesAndStatusInOrder() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONArray parts = new JSONArray("[{role:'user',kind:'text',text:'Initial request',timestamp:1000},"
                    + "{role:'assistant',kind:'text',phase:'final_answer',text:'Earlier answer'},"
                    + "{role:'user',kind:'text',text:'Follow up',timestamp:2000},"
                    + "{role:'user',kind:'context',name:'notes.txt',file_path:'/fixture/notes.txt'},"
                    + "{role:'assistant',kind:'text',phase:'final_answer',text:'Final answer'}]");
            JSONObject turn = new JSONObject("{id:'turn',user_id:'alice',backend:'codex',status:'completed',part_start:0,part_end:5,"
                    + "attachments:[{id:'first',name:'initial.txt',media_type:'text/plain'}],actions:[{id:'action',kind:'approve',summary:'Approval marker'}],error:'Failure text',pending_approval:{id:'approval',title:'Review'}}");
            JSONObject chat = page("recent", "", false).put("turns", new JSONArray().put(turn))
                    .put("transcript", new JSONObject().put("parts", parts));
            h.set("chat", chat); h.call("render");
            NativeMarkwonHistory history = h.get("markwonHistory"); NativeMarkwonHistoryTest.await(history);
            NativeTurnPresentation.Cache cache = h.get("turnPresentations"); long builds = cache.builds;
            TextView composer = h.get("composer"); composer.setText("Draft"); composer.requestFocus();
            NativeTurn response = views(history, NativeTurn.class).get(0);
            ((android.view.View) response.activity.summaryLabel.getParent()).performClick(); NativeMarkwonHistoryTest.await(history);
            assertEquals("A local toggle must not rebuild any turn presentation", builds, cache.builds);
            history.scrollToPosition(0); NativeMarkwonHistoryTest.await(history);
            java.util.List<NativeUserRow> users = views(history, NativeUserRow.class); assertEquals(2, users.size());
            assertTrue(NativeMarkwonHistoryTest.texts(users.get(0)).stream().anyMatch(t -> t.getText().toString().equals("initial.txt")));
            assertTrue(NativeMarkwonHistoryTest.texts(users.get(1)).stream().anyMatch(t -> t.getText().toString().equals("notes.txt")));
            assertTrue(NativeMarkwonHistoryTest.texts(history).stream().anyMatch(t -> t.getText().toString().contains("Earlier answer")));
            history.scrollToPosition(history.blocks() - 1); NativeMarkwonHistoryTest.await(history);
            java.util.List<TextView> text = NativeMarkwonHistoryTest.texts(history);
            int answer = -1, action = -1, error = -1;
            for (int i = 0; i < text.size(); i++) {
                if (text.get(i).getText().toString().contains("Final answer")) answer = i;
                if (text.get(i).getText().toString().contains("Approval marker")) action = i;
                if (text.get(i).getText().toString().equals("Failure text")) error = i;
            }
            assertTrue(answer >= 0); assertTrue("Audit records follow the answer", action > answer);
            assertTrue("Turn errors follow the answer, audit records and footer", error > action);
            assertSame(composer, h.get("composer")); assertEquals("Draft", composer.getText().toString()); assertTrue(composer.hasFocus());
            history.scrollToPosition(0); NativeMarkwonHistoryTest.await(history);
            response = views(history, NativeTurn.class).get(0);
            ((android.view.View) response.activity.summaryLabel.getParent()).performClick(); NativeMarkwonHistoryTest.await(history);
            assertEquals(builds, cache.builds);
            assertFalse(NativeMarkwonHistoryTest.texts(history).stream().anyMatch(t -> t.getText().toString().equals("Follow up")));
        }
    }
    private static JSONObject page(String prefix, String before, boolean more) throws Exception {
        JSONArray parts = new JSONArray().put(new JSONObject().put("role", "user").put("kind", "text").put("text", prefix + " prompt"))
                .put(new JSONObject().put("role", "assistant").put("kind", "text").put("phase", "final_answer").put("text", (prefix + " **answer**.\n\n").repeat(20)));
        JSONObject turn = new JSONObject().put("id", prefix).put("backend", "codex").put("status", "completed")
                .put("part_start", 0).put("input_end", 1).put("part_end", 2);
        return new JSONObject().put("id", "chat-one").put("title", "Title").put("project_id", "project-one").put("backend", "codex")
                .put("can_control", true).put("status", "completed").put("turns", new JSONArray().put(turn))
                .put("transcript", new JSONObject().put("parts", parts))
                .put("history", new JSONObject().put("before", before).put("has_more", more));
    }

    private static void paint(MainActivityGoalTest.Harness h) {
        android.view.View root = h.get("root"); NativeMarkwonHistoryTest.layout(root);
        android.graphics.Bitmap bitmap = android.graphics.Bitmap.createBitmap(360, 800, android.graphics.Bitmap.Config.ARGB_8888);
        try { root.getViewTreeObserver().dispatchOnDraw(); root.draw(new android.graphics.Canvas(bitmap)); }
        finally { bitmap.recycle(); }
        org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
    }

    @Test public void longAuditFooterKeepsFollowingWhenLatestHidesAndSubagentsUpdate() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject chat = page("recent", "", false).put("status", "running");
            JSONObject turn = chat.getJSONArray("turns").getJSONObject(0).put("status", "running").put("part_end", 3);
            JSONArray actions = new JSONArray();
            for (int i = 0; i < 60; i++) actions.put(new JSONObject().put("id", "action-" + i).put("kind", "approve")
                    .put("summary", "操作审批记录 " + i + " · 检查项目文件并汇报检查结果"));
            turn.put("actions", actions);
            JSONObject task = new JSONObject("{id:'child-task',role:'assistant',kind:'tool_use',name:'检查项目',tool:{kind:'task',status:'running'}}");
            chat.getJSONObject("transcript").getJSONArray("parts").put(task);
            h.set("chat", chat); h.call("render");
            NativeMarkwonHistory history = h.get("markwonHistory"); NativeMarkwonHistoryTest.await(history);
            NativeTurnActions audit = views(history, NativeTurnActions.class).get(0);
            assertEquals(6, audit.getChildCount());
            assertTrue(audit.getChildAt(0).performClick()); NativeMarkwonHistoryTest.await(history);
            assertEquals("Keep this fixture taller than the viewport", 61, audit.getChildCount());
            android.view.View root = h.get("root"); NativeComposerDock dock = h.get("composerDock");
            TextView composer = h.get("composer"); composer.setText("保留草稿"); composer.requestFocus();
            history.scrollToPosition(0); NativeMarkwonHistoryTest.await(history);
            assertEquals(android.view.View.VISIBLE, dock.latest.getVisibility());
            history.scrollBy(0, 100000);
            assertEquals(android.view.View.GONE, dock.latest.getVisibility());
            for (int i = 0; i < 3; i++) { root.requestLayout(); NativeMarkwonHistoryTest.layout(root); NativeMarkwonHistoryTest.assertAtBottom(history); }

            history.scrollToPosition(history.blocks() - 1); NativeMarkwonHistoryTest.layout(root); history.scrollBy(0, 400);
            assertEquals(android.view.View.VISIBLE, dock.latest.getVisibility());
            assertTrue(dock.latest.performClick());
            NativeMarkwonHistoryTest.await(history); NativeMarkwonHistoryTest.layout(root);
            NativeMarkwonHistoryTest.assertAtBottom(history); assertEquals(android.view.View.GONE, dock.latest.getVisibility());
            for (int revision = 0; revision < 3; revision++) {
                task.put("name", "检查进度 " + revision);
                task.getJSONObject("tool").put("status", revision == 2 ? "completed" : "running");
                actions.put(new JSONObject().put("id", "update-" + revision).put("kind", "approve").put("summary", "新增操作审批记录 " + revision));
                h.call("renderChat"); NativeMarkwonHistoryTest.await(history);
                NativeMarkwonHistoryTest.layout(root); NativeMarkwonHistoryTest.assertAtBottom(history);
                assertEquals(android.view.View.GONE, dock.latest.getVisibility());
            }
            assertSame(composer, h.get("composer")); assertEquals("保留草稿", composer.getText().toString()); assertTrue(composer.hasFocus());
        }
    }

    @Test public void longHistoryAutomaticallyLoadsEveryPageAfterPaintAndRetainsTheComposer() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            MainActivityGoalTest.Queue reads = new MainActivityGoalTest.Queue();
            h.call("stopHistory"); h.set("historyLoader", null); h.set("workspaceWorker", reads);
            h.set("chat", page("recent", "middle", true)); h.call("render");
            NativeMarkwonHistory recycler = h.get("markwonHistory"); NativeMarkwonHistoryTest.await(recycler);
            assertTrue("History must wait for a committed frame", reads.jobs.isEmpty());
            TextView composer = h.get("composer"); composer.setText("Keep this draft"); composer.requestFocus(); Object document = composer.getText();
            paint(h); assertEquals("Markwon must schedule the first earlier page", 1, reads.jobs.size());
            MainActivityGoalTest.ShadowClient.response = new JSONObject().put("status", 200).put("body", page("middle", "oldest", true).toString()).toString();
            reads.run(); NativeMarkwonHistoryTest.await(recycler);
            assertEquals(2, h.<JSONObject>get("chat").getJSONArray("turns").length());
            assertTrue("The next page must wait for another committed frame", reads.jobs.isEmpty());
            paint(h); assertEquals("History loading must continue after a Markwon prepend", 1, reads.jobs.size());
            MainActivityGoalTest.ShadowClient.response = new JSONObject().put("status", 200).put("body", page("oldest", "", false).toString()).toString();
            reads.run(); NativeMarkwonHistoryTest.await(recycler); paint(h);
            JSONObject chat = h.get("chat");
            assertEquals(3, chat.getJSONArray("turns").length()); assertFalse(chat.getJSONObject("history").getBoolean("has_more"));
            assertEquals("oldest", chat.getJSONArray("turns").getJSONObject(0).getString("id")); assertTrue(reads.jobs.isEmpty());
            assertEquals(2, MainActivityGoalTest.ShadowClient.calls.size());
            assertEquals("/api/chats/chat-one/history?before=middle", MainActivityGoalTest.ShadowClient.calls.get(0).get(1));
            assertEquals("/api/chats/chat-one/history?before=oldest", MainActivityGoalTest.ShadowClient.calls.get(1).get(1));
            assertSame(recycler, h.get("markwonHistory")); assertSame(composer, h.get("composer")); assertSame(document, composer.getText());
            assertEquals("Keep this draft", composer.getText().toString()); assertTrue(composer.hasFocus());
        }
    }

    @Test public void defaultRendererUsesTheProductionTranscriptAndKeepsComposerAcrossStreamedAnswers() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONArray parts = new JSONArray().put(new JSONObject("{role:'user',kind:'text',text:'Question'}"))
                    .put(new JSONObject("{role:'assistant',kind:'text',phase:'final_answer',text:'First **answer**.\\n\\nNext paragraph.'}"));
            JSONObject turn = new JSONObject("{id:'turn',user_id:'alice',backend:'codex',status:'running',part_start:0,input_end:1,part_end:2}");
            JSONObject chat = new JSONObject("{id:'chat-one',title:'Chat',project_id:'project-one',backend:'codex',can_control:true,status:'running'}")
                    .put("turns", new JSONArray().put(turn)).put("transcript", new JSONObject().put("parts", parts));
            h.set("chat", chat); h.call("render");
            NativeMarkwonHistory recycler = h.get("markwonHistory");
            assertNotNull(recycler); assertNull(h.get("history"));
            NativeMarkwonHistoryTest.await(recycler);
            assertTrue(NativeMarkwonHistoryTest.texts(recycler).stream().anyMatch(t -> t.getText().toString().contains("First answer")));
            assertEquals("A conversation shorter than the viewport stays at the top", recycler.getPaddingTop(), recycler.getChildAt(0).getTop());
            TextView composer = h.get("composer"); composer.setText("Unsent draft"); composer.requestFocus();
            Object document = composer.getText();
            parts.getJSONObject(1).put("text", "Updated **answer**.\n\nNext paragraph.");
            h.call("renderChat"); NativeMarkwonHistoryTest.await(recycler);
            assertSame(recycler, h.get("markwonHistory")); assertSame(composer, h.get("composer"));
            assertSame(document, composer.getText()); assertEquals("Unsent draft", composer.getText().toString());
            assertTrue(composer.hasFocus());
            assertTrue(NativeMarkwonHistoryTest.texts(recycler).stream().anyMatch(t -> t.getText().toString().contains("Updated answer")));
            assertEquals("Streaming a short answer must not move the conversation down", recycler.getPaddingTop(), recycler.getChildAt(0).getTop());
        }
    }
}
