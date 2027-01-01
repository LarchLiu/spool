package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.os.Looper;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;
import spoolnet.EventStream;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class,
        MainActivityWorkspaceEventsTest.ShadowStream.class, MainActivityWorkspaceEventsTest.ShadowSpoolnet.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivitySessionNotificationsTest {
    private void event(String chat, String kind, String user) throws Exception {
        event(chat, kind, user, "event-" + chat + "-" + kind);
    }
    private void event(String chat, String kind, String user, String id) throws Exception {
        MainActivityWorkspaceEventsTest.event("session_notification", new JSONObject().put("id", id).put("chat", chat).put("kind", kind).put("user", user).toString());
    }
    private void drain(MainActivityGoalTest.Harness h) {
        while (!h.io.jobs.isEmpty()) { h.io.jobs.remove(0).run(); Shadows.shadowOf(Looper.getMainLooper()).idle(); }
    }
    private void start(MainActivityGoalTest.Harness h) throws Exception {
        h.set("chats", new JSONArray().put(new JSONObject().put("id", "chat-one").put("title", "Current").put("project_id", "project-one").put("backend", "codex"))
                .put(new JSONObject().put("id", "chat-two").put("title", "Other").put("project_id", "project-one").put("backend", "codex")));
        MainActivityWorkspaceEventsTest.install(h); h.call("startWorkspace"); h.io.run(); MainActivityWorkspaceEventsTest.event("ready", "true");
        h.controller.windowFocusChanged(true); drain(h);
        assertTrue(h.activity.hasWindowFocus()); h.call("openSidebar");
    }

    @Test public void realWorkspaceEventsUpdateOtherSessionsAndOpeningTheChatClearsEveryCopy() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            start(h);
            NativeSessionNotifications states = h.get("sessionNotifications");
            NativeSidebar initialSidebar = h.get("sidebar");
            initialSidebar.projectRows.get(0).toggle.performClick();
            NativeProjectRow collapsedProject = initialSidebar.projectRows.get(0);
            for (String kind : new String[] {"completed", "failed", "approval", "work_recovery"}) {
                event("chat-one", kind, "alice"); event("chat-two", kind, "alice");
                assertEquals(kind, states.kind("chat-one")); assertEquals(kind, states.kind("chat-two"));
                NativeSidebar sidebar = h.get("sidebar");
                assertTrue(sidebar.chatRows.stream().filter(row -> row.chatID.equals("chat-two")).allMatch(row -> row.notification != null));
                assertSame(collapsedProject, sidebar.projectRows.get(0));
                assertNotNull(collapsedProject.status.findViewWithTag("session-notification:" + kind));
                assertFalse(sidebar.state.expanded.contains("project-one"));
            }
            event("chat-two", "failed", "bob"); assertEquals("work_recovery", states.kind("chat-two"));
            NativeSidebar sidebar = h.get("sidebar");
            sidebar.chatRows.stream().filter(row -> row.chatID.equals("chat-two")).findFirst().get().open.performClick();
            assertEquals("chat-two", h.<String>get("chatID")); assertEquals("", states.kind("chat-two"));
            drain(h);
            MainActivityWorkspaceEventsTest.ShadowStream stream = MainActivityWorkspaceEventsTest.ShadowStream.streams.get(h.<EventStream>get("workspaceStream"));
            assertTrue(stream.sent.stream().anyMatch(message -> message.optString("read_chat").equals("chat-two")
                    && message.optString("read_event").equals("event-chat-two-work_recovery")));
            assertEquals("work_recovery", states.kind("chat-one"));
            h.call("openSidebar");
            h.<NativeSidebar>get("sidebar").chatRows.stream().filter(row -> row.chatID.equals("chat-one")).findFirst().get().open.performClick();
            h.call("openSidebar");
            for (NativeChatLink row : h.<NativeSidebar>get("sidebar").chatRows) assertNull(row.notification);
            assertEquals(android.view.View.GONE, h.<NativeSidebar>get("sidebar").projectRows.get(0).status.getVisibility());
            h.call("clearWorkspace"); assertEquals("", states.kind("chat-one")); assertEquals("", states.kind("chat-two"));
        }
    }

    @Test public void readDuringHandshakeIsRetriedWithoutHidingANewerEvent() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            start(h);
            event("chat-two", "completed", "alice", "event-initial-completion");
            NativeSessionNotifications states = h.get("sessionNotifications");
            assertEquals("completed", states.kind("chat-two"));
            MainActivityWorkspaceEventsTest.event("transport_error", "{}");
            assertFalse(h.<Boolean>get("workspaceReady"));
            org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "openChat",
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(String.class, "chat-two"));
            assertEquals("", states.kind("chat-two"));
            drain(h);
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(600));
            drain(h);
            MainActivityWorkspaceEventsTest.event("ready", "true");
            drain(h);
            MainActivityWorkspaceEventsTest.ShadowStream stream = MainActivityWorkspaceEventsTest.ShadowStream.streams.get(h.<EventStream>get("workspaceStream"));
            assertTrue(stream.sent.stream().anyMatch(message -> message.optString("read_event").equals("event-initial-completion")));
            h.controller.windowFocusChanged(false); drain(h);
            event("chat-two", "completed", "alice", "event-initial-completion");
            assertEquals("", states.kind("chat-two"));
            event("chat-two", "approval", "alice", "event-next-approval");
            assertEquals("approval", states.kind("chat-two"));
        }
    }

    @Test public void backgroundCurrentSessionRetainsItsStatusUntilReturningToViewIt() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            start(h); h.call("closeDrawer");
            h.controller.pause().stop(); drain(h);
            event("chat-one", "completed", "alice"); event("chat-two", "failed", "alice");
            NativeSessionNotifications states = h.get("sessionNotifications");
            assertEquals("completed", states.kind("chat-one")); assertEquals("failed", states.kind("chat-two"));
            h.controller.start().resume().windowFocusChanged(true);
            assertEquals("", states.kind("chat-one")); assertEquals("failed", states.kind("chat-two"));
            h.call("clearWorkspace"); assertEquals("", states.kind("chat-two"));
            event("chat-two", "approval", "alice"); assertEquals("", states.kind("chat-two"));
        }
    }
}
