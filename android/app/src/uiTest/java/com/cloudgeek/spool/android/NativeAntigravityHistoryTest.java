package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.app.Activity;
import android.os.Looper;
import android.os.SystemClock;
import android.view.MotionEvent;
import android.view.View;
import android.view.ViewGroup;
import android.widget.Button;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.atomic.AtomicInteger;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.Shadows;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.LooperMode;
import org.robolectric.util.ReflectionHelpers;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeAntigravityHistoryTest {
    private JSONObject source() throws Exception { return new JSONObject("{source_id:'opaque',version:'v1',status:'partial',skipped_steps:2}"); }
    private JSONObject chat() throws Exception {
        return new JSONObject("{id:'native',project_id:'project',backend:'acp:antigravity',local_session:true,updated_at:1,status:'ready',turns:[],transcript:{parts:[]}}")
                .put("native_history", source());
    }
    private List<Button> buttons(View view) {
        List<Button> result = new ArrayList<>(); if (view instanceof Button) result.add((Button) view);
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) result.addAll(buttons(((ViewGroup) view).getChildAt(i)));
        return result;
    }
    @Test public void metadataSnapshotsAndNavigationKeepMissingSourceAndClearNull() throws Exception {
        JSONObject old = chat(), metadata = new JSONObject("{id:'native',updated_at:2}");
        assertTrue(NativeChatState.equivalent(source(), NativeChatState.metadata(old, metadata).getJSONObject("native_history")));
        metadata.put("native_history", JSONObject.NULL); assertTrue(NativeChatState.metadata(old, metadata).isNull("native_history"));
        JSONObject snapshot = chat().put("updated_at", 2); snapshot.remove("native_history");
        assertTrue(NativeChatState.reconcile(old, snapshot).has("native_history"));
        assertTrue(NativeNavigation.merge(new JSONArray().put(old), new JSONArray().put(snapshot)).getJSONObject(0).has("native_history"));
        snapshot.put("native_history", JSONObject.NULL); assertTrue(NativeChatState.reconcile(old, snapshot).isNull("native_history"));
        JSONObject listed = NativeChatState.eventList(new JSONArray().put(old), "native", "metadata", metadata).getJSONObject(0);
        assertTrue(listed.isNull("native_history"));
    }
    @Test public void historyOnlyShowsPartialAndUnavailableErrors() throws Exception {
        NativeUi ui = new NativeUi(RuntimeEnvironment.getApplication(), false);
        for (String status : List.of("complete", "pending", "partial", "unavailable")) {
            JSONObject value = chat().put("native_history", source().put("status", status));
            boolean abnormal = status.equals("partial") || status.equals("unavailable");
            assertEquals(abnormal, NativeChatState.nativeHistoryNoticeVisible(value));
            String text = NativeChatState.nativeHistoryNoticeText(ui, value);
            assertEquals(abnormal, !text.isEmpty());
            if (status.equals("partial")) assertFalse(text.contains("Native history"));
        }
        assertEquals("", NativeChatState.nativeHistoryStatusKey(source().put("status", "complete")));
    }
    private JSONObject seed(MainActivityGoalTest.Harness h) throws Exception {
        JSONObject value = h.get("chat");
        value.put("project_id", "project-one").put("backend", "acp:antigravity").put("local_session", true).put("native_history", source())
                .put("agent_state", new JSONObject().put("capabilities", new JSONObject().put("fork", true)));
        h.set("backend", "acp:antigravity"); h.set("chats", new JSONArray().put(NativeChatState.copy(value))); h.call("render");
        return value;
    }
    @Test public void localCanEditSendsToOriginalChatWithoutCreatingACopy() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject value = seed(h); value.put("can_edit", true);
            h.set("agents", new JSONArray("[{backend:'acp:antigravity',enabled:true,installed:true,capabilities:{}}]"));
            assertTrue(NativeChatState.canEdit(value)); h.call("updateComposer"); assertTrue(h.composer().input.isEnabled());
            assertFalse(NativeChatState.nativeHistoryNoticeText(h.get("ui"), value).contains("Read only"));
            MainActivityGoalTest.ShadowClient.response = new JSONObject().put("status", 200).put("body", NativeChatState.copy(value).toString()).toString();
            h.send("Continue original history");
            while (!h.io.jobs.isEmpty()) { h.io.jobs.remove(0).run(); Shadows.shadowOf(Looper.getMainLooper()).idle(); }
            List<String> request = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/messages")).findFirst().orElseThrow();
            assertEquals("/api/chats/chat-one/messages", request.get(1));
            assertEquals("Continue original history", new JSONObject(request.get(2)).getString("message"));
            assertEquals("chat-one", h.<String>get("chatID"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).equals("/api/chats") || call.get(1).equals("/api/chats/native-bind") || call.get(1).endsWith("/agent") || call.get(1).endsWith("/fork")));
            value.put("can_edit", false); assertFalse(NativeChatState.canEdit(value));
            ArrayList<View> search = new ArrayList<>(); h.<NativeUi.Header>get("workspaceHeader").findViewsWithText(search, "Search history", View.FIND_VIEWS_WITH_CONTENT_DESCRIPTION);
            assertTrue(search.isEmpty());
            value.put("local_session", false).put("can_edit", true);
            assertTrue(NativeChatOperations.canFork(value, true));
        }
    }

    @Test public void httpTransportGateRetainsUnsupportedSelectionForRemoval() throws Exception {
        NativeUi ui = new NativeUi(RuntimeEnvironment.getApplication(), false);
        JSONObject catalog = new JSONObject("{version:1,mcps:[{id:'http',kind:'mcp',name:'HTTP',enabled:true,transport:'http'},{id:'stdio',kind:'mcp',name:'Stdio',enabled:true,transport:'stdio'},{id:'legacy',kind:'mcp',name:'Legacy',enabled:true}],default_mcp_ids:['stdio']}");
        JSONObject filtered = NativeLibraryMcps.forBackend(catalog, "acp:antigravity", new JSONObject("{library_mcp:true}"));
        assertTrue(NativeLibraryMcps.find(filtered, "http").getBoolean("enabled"));
        assertFalse(NativeLibraryMcps.find(filtered, "stdio").getBoolean("enabled"));
        assertFalse(NativeLibraryMcps.find(filtered, "legacy").getBoolean("enabled"));
        assertTrue(NativeLibraryMcps.find(catalog, "stdio").getBoolean("enabled"));
        List<NativeSlashCommand> options = NativeLibraryMcps.options(ui, filtered, new JSONArray().put("stdio"), false);
        for (NativeSlashCommand item : options) {
            if (item.name.equals("library-mcp:stdio")) { assertTrue(item.enabled); assertEquals("This MCP transport is not supported by this agent", item.description); }
            if (item.name.equals("library-mcp:legacy")) assertFalse(item.enabled);
        }
    }

    private static void tapChild(ViewGroup root, View target) {
        float x = target.getWidth() / 2f, y = target.getHeight() / 2f;
        for (View current = target; current != null && current != root; current = current.getParent() instanceof View ? (View) current.getParent() : null) {
            x += current.getLeft(); y += current.getTop();
        }
        long now = SystemClock.uptimeMillis();
        MotionEvent down = MotionEvent.obtain(now, now, MotionEvent.ACTION_DOWN, x, y, 0);
        MotionEvent up = MotionEvent.obtain(now, now + 20, MotionEvent.ACTION_UP, x, y, 0);
        try {
            assertTrue(root.dispatchTouchEvent(down));
            assertTrue(root.dispatchTouchEvent(up));
            Shadows.shadowOf(Looper.getMainLooper()).idle();
        } finally {
            down.recycle(); up.recycle();
        }
    }

    @Test public void nativeChatLinkTapOnTitleAndAgeOpensAntigravityHistory() throws Exception {
        ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup();
        try {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            JSONObject item = chat().put("title", "Antigravity history session").put("can_edit", true).put("updated_at", System.currentTimeMillis() - 60_000L);
            AtomicInteger opened = new AtomicInteger();
            NativeChatLink row = new NativeChatLink(ui, item, false, false, "", id -> new JSONObject(), opened::incrementAndGet);
            controller.get().setContentView(row);
            row.measure(View.MeasureSpec.makeMeasureSpec(900, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(120, View.MeasureSpec.EXACTLY));
            row.layout(0, 0, 900, 120);
            assertEquals(NativeMessageTime.format(item.getLong("updated_at"), "en", System.currentTimeMillis(), java.util.TimeZone.getDefault()).title, row.open.getTooltipText());
            assertFalse(row.open.getContentDescription().toString().contains("Read only"));
            assertNull(row.title.getTooltipText());
            assertNotNull(row.age);
            assertNull(row.age.getTooltipText());
            tapChild(row, row.title);
            assertEquals("tapping native history title must open chat", 1, opened.get());
            tapChild(row, row.age);
            assertEquals("tapping native history timestamp must open chat", 2, opened.get());
            NativeChatLink readOnly = new NativeChatLink(ui, chat().put("title", "Read only history").put("can_edit", false), false, false, "", id -> new JSONObject(), () -> {});
            assertFalse(readOnly.open.getTooltipText().toString().contains("Read only"));
            assertTrue(readOnly.open.getContentDescription().toString().contains("Read only"));
        } finally {
            controller.destroy();
        }
    }
}
