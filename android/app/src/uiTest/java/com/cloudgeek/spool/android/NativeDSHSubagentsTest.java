package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.app.Activity;
import android.view.View;
import android.view.ViewGroup;
import android.widget.Spinner;
import android.widget.TextView;
import java.util.ArrayList;
import java.util.List;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;
import org.robolectric.Shadows;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeDSHSubagentsTest {
    private static final String NATIVE_ID = "c782f978-54b7-4c30-a6ea-bd4f08ffaf76";
    private static final String REPLACEMENT_ID = "0f0a52a8-2ba5-4caa-b47d-6328ff9b128a";
    private static final String SOURCE_ID = "6b8fe9d22fce7908a014d5ca73fa216e";
    private static final String REPLACEMENT_SOURCE = "29e19b6f01a1dce93c2f897e7baf13d0";
    private static final class Call {
        final String path; final JSONObject body; final Consumer<JSONObject> done; final Consumer<Exception> failed;
        Call(String path, JSONObject body, Consumer<JSONObject> done, Consumer<Exception> failed) { this.path = path; this.body = body; this.done = done; this.failed = failed; }
    }
    private static final class Harness implements AutoCloseable {
        final ActivityController<Activity> activity = Robolectric.buildActivity(Activity.class).setup();
        final List<Call> calls = new ArrayList<>();
        boolean current = true;
        final NativeDSHSubagents panel = new NativeDSHSubagents(new NativeUi(activity.get(), false, "en"), "chat", NATIVE_ID, new NativeDSHSubagents.Actions() {
            public boolean current() { return current; }
            public void request(String path, JSONObject body, Consumer<JSONObject> done, Consumer<Exception> failed) { calls.add(new Call(path, body, done, failed)); }
        });
        Harness() { activity.get().setContentView(panel); panel.writable(true); panel.start(); }
        Call last() { return calls.get(calls.size() - 1); }
        void open() { labeled(panel, "Subagents").performClick(); }
        @Override public void close() { panel.dispose(); activity.close(); }
    }
    private static View labeled(View view, String name) {
        if (name.contentEquals(view.getContentDescription() == null ? "" : view.getContentDescription())) return view;
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) {
            View found = labeled(((ViewGroup) view).getChildAt(i), name); if (found != null) return found;
        }
        return null;
    }
    private static String text(View view) {
        String result = view instanceof TextView ? ((TextView) view).getText().toString() : "";
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) result += "\n" + text(((ViewGroup) view).getChildAt(i));
        return result;
    }
    private static JSONObject child() throws Exception {
        return new JSONObject().put("id", "child").put("parent_id", NATIVE_ID).put("root_id", NATIVE_ID).put("depth", 1)
                .put("name", "Worker").put("label", "Review").put("mode", "continuable").put("running", true).put("active", true)
                .put("can_interrupt", true).put("can_select_model", true).put("model", new JSONObject().put("provider", "provider").put("model", "reasoner").put("reasoning_effort", "high"));
    }
    private static JSONObject choice() throws Exception {
        return new JSONObject().put("provider", "provider").put("model", "reasoner").put("name", "Reasoner")
                .put("efforts", new JSONArray().put("low").put("high")).put("default_effort", "high");
    }
    private static JSONObject tree(JSONObject child) throws Exception {
        return new JSONObject().put("root_session_id", NATIVE_ID).put("subagents", new JSONArray().put(child)).put("models", new JSONArray().put(choice()));
    }
    private static JSONObject result(boolean accepted, boolean stopped) throws Exception {
        return new JSONObject().put("child_session_id", "child").put("accepted", accepted).put("stopped", stopped);
    }
    private static JSONObject chat() throws Exception {
        return new JSONObject().put("id", "chat-one").put("project_id", "project-one").put("backend", "deepseek-harness")
                .put("origin_kind", "user").put("native_session_id", NATIVE_ID).put("can_control", true).put("can_edit", true)
                .put("native_history", new JSONObject().put("source_id", SOURCE_ID).put("status", "available").put("version", "v1"))
                .put("status", "running").put("turns", new JSONArray());
    }
    @Test public void eligibilityMatchesWebAndDefaultEffortIsOmitted() throws Exception {
        JSONObject chat = chat();
        assertTrue(NativeDSHSubagents.eligible(chat));
        chat.remove("native_session_id"); assertFalse(NativeDSHSubagents.eligible(chat));
        chat.put("native_session_id", ""); assertFalse(NativeDSHSubagents.eligible(chat));
        chat.put("native_session_id", NATIVE_ID);
        chat.getJSONObject("native_history").put("source_id", ""); assertFalse(NativeDSHSubagents.eligible(chat));
        chat.getJSONObject("native_history").put("source_id", SOURCE_ID);
        chat.put("can_control", false).put("can_edit", false); assertTrue(NativeDSHSubagents.eligible(chat));
        for (String field : new String[] {"archived", "local_session", "automation_chat"}) {
            chat.put(field, true); assertFalse(NativeDSHSubagents.eligible(chat)); chat.remove(field);
        }
        for (String origin : new String[] {"local", "agent_delegation", "project_plugin"}) {
            chat.put("origin_kind", origin); assertFalse(NativeDSHSubagents.eligible(chat));
        }
        for (String effort : new String[] {"", " ", "default", "high", " high "}) {
            JSONObject body = NativeDSHSubagents.modelBody(choice(), effort);
            assertEquals(2, body.length()); assertFalse(body.has("reasoning_effort"));
        }
        assertEquals("low", NativeDSHSubagents.modelBody(choice(), " low ").getString("reasoning_effort"));
        assertEquals("Worker · Review", NativeDSHSubagents.title(child()));
    }
    @Test public void renderedControlsUseNativeChildIDsAndLockDuringMutation() throws Exception {
        try (Harness h = new Harness()) {
            assertEquals(View.GONE, h.panel.getVisibility()); assertEquals("/chats/chat/subagents", h.last().path);
            h.last().done.accept(tree(child())); h.open(); h.last().done.accept(tree(child()));
            View stop = labeled(h.panel, "Stop subagent: Worker · Review"); assertNotNull(stop); assertTrue(stop.isEnabled());
            assertTrue(text(h.panel).contains("Running · Active")); assertTrue(text(h.panel).contains("Parent: " + NATIVE_ID));
            stop.performClick(); assertEquals("/chats/chat/subagents/child/interrupt", h.last().path); assertEquals(0, h.last().body.length());
            assertFalse(labeled(h.panel, "Stop subagent: Worker · Review").isEnabled());
            assertFalse(labeled(h.panel, "Select model: Worker · Review").isEnabled());
            h.last().done.accept(result(true, true)); assertTrue(text(h.panel).contains("Subagent stopped"));
            assertEquals("/chats/chat/subagents", h.last().path);
        }
    }
    @Test public void timeoutAcceptedIsNeverReportedAsStoppedAndReadOnlyCannotMutate() throws Exception {
        try (Harness h = new Harness()) {
            h.last().done.accept(tree(child())); h.open(); h.last().done.accept(tree(child()));
            labeled(h.panel, "Stop subagent: Worker · Review").performClick();
            h.last().failed.accept(new MainActivity.ApiFailure(504, "Not confirmed", "subagent_stop_unconfirmed", result(true, false)));
            assertTrue(text(h.panel).contains("Stop requested; not yet confirmed")); assertFalse(text(h.panel).contains("Subagent stopped"));
            h.last().done.accept(tree(child())); assertTrue(text(h.panel).contains("Running · Active"));
            h.panel.writable(false); assertFalse(labeled(h.panel, "Stop subagent: Worker · Review").isEnabled());
            assertFalse(labeled(h.panel, "Select model: Worker · Review").isEnabled());
            int count = h.calls.size(); labeled(h.panel, "Stop subagent: Worker · Review").performClick(); assertEquals(count, h.calls.size());
        }
        assertEquals("Subagent stop was not accepted", NativeDSHSubagents.interruptNotice(result(false, false), "child"));
        try { NativeDSHSubagents.interruptNotice(result(true, true), "other"); fail("wrong child identity accepted"); }
        catch (IllegalArgumentException expected) { assertTrue(expected.getMessage().contains("Invalid")); }
    }
    @Test public void modelControlsSendOnlyExplicitNonDefaultEffort() throws Exception {
        try (Harness h = new Harness()) {
            h.last().done.accept(tree(child())); h.open(); h.last().done.accept(tree(child()));
            h.panel.measure(View.MeasureSpec.makeMeasureSpec(390, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(850, View.MeasureSpec.AT_MOST));
            h.panel.layout(0, 0, 390, h.panel.getMeasuredHeight()); Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            View save = labeled(h.panel, "Select model: Worker · Review"); assertTrue(save.isEnabled()); save.performClick();
            assertEquals("/chats/chat/subagents/child/model", h.last().path); assertFalse(h.last().body.has("reasoning_effort"));
            h.last().done.accept(new JSONObject().put("child_session_id", "child").put("selected", NativeDSHSubagents.modelBody(choice(), "")));
            h.last().done.accept(tree(child()));
            h.panel.measure(View.MeasureSpec.makeMeasureSpec(390, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(850, View.MeasureSpec.AT_MOST));
            h.panel.layout(0, 0, 390, h.panel.getMeasuredHeight()); Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            ((Spinner) labeled(h.panel, "Reasoning effort: Worker · Review")).setSelection(1);
            Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            for (int i = 0; i < ((ViewGroup) h.panel.getChildAt(1)).getChildCount(); i++) {
                View view = ((ViewGroup) h.panel.getChildAt(1)).getChildAt(i);
                if (view instanceof TextView && "Refresh".contentEquals(((TextView) view).getText())) view.performClick();
            }
            h.last().done.accept(tree(child()));
            h.panel.measure(View.MeasureSpec.makeMeasureSpec(390, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(850, View.MeasureSpec.AT_MOST));
            h.panel.layout(0, 0, 390, h.panel.getMeasuredHeight()); Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            labeled(h.panel, "Select model: Worker · Review").performClick();
            assertEquals("low", h.last().body.getString("reasoning_effort"));
        }
    }
    private static void refresh(NativeDSHSubagents panel) {
        ViewGroup content = (ViewGroup) panel.getChildAt(1);
        for (int i = 0; i < content.getChildCount(); i++) {
            View view = content.getChildAt(i);
            if (view instanceof TextView && "Refresh".contentEquals(((TextView) view).getText())) {
                assertTrue(view.performClick()); return;
            }
        }
        fail("Refresh control missing");
    }
    @Test public void wrongRootsIncludingSourceHashNeverExposeChildControls() throws Exception {
        for (String wrongRoot : new String[] {REPLACEMENT_ID, SOURCE_ID, ""}) try (Harness h = new Harness()) {
            h.last().done.accept(tree(child()).put("root_session_id", wrongRoot)); h.open();
            h.last().done.accept(tree(child()).put("root_session_id", wrongRoot));
            assertTrue(text(h.panel).contains("Could not load subagents"));
            assertNull(labeled(h.panel, "Stop subagent: Worker · Review"));
            assertNull(labeled(h.panel, "Select model: Worker · Review"));
            assertTrue(h.calls.stream().allMatch(call -> call.body == null));
            refresh(h.panel); h.last().done.accept(tree(child()));
            assertNotNull(labeled(h.panel, "Stop subagent: Worker · Review"));
            refresh(h.panel); h.last().done.accept(tree(child()).put("root_session_id", wrongRoot));
            assertNull(labeled(h.panel, "Stop subagent: Worker · Review"));
            assertNull(labeled(h.panel, "Select model: Worker · Review"));
        }
    }
    @Test
    @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @GraphicsMode(GraphicsMode.Mode.NATIVE)
    public void activityUsesNativeRootAndFencesSourceAndSessionChanges() throws Exception {
        for (boolean changeSource : new boolean[] {true, false}) for (boolean pendingRead : new boolean[] {true, false}) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                JSONObject chat = chat(); h.set("chat", chat); h.call("updateSubagentsPanel");
                NativeDSHSubagents oldPanel = h.get("subagentsPanel"); assertNotNull(oldPanel);
                JSONObject oldTree = tree(child());
                if (!pendingRead) {
                    MainActivityGoalTest.ShadowClient.response = new JSONObject().put("status", 200).put("body", oldTree.toString()).toString();
                    h.io.run(); assertEquals(View.VISIBLE, oldPanel.getVisibility());
                    labeled(oldPanel, "Subagents").performClick(); h.io.run();
                    assertNotNull(labeled(oldPanel, "Stop subagent: Worker · Review"));
                    labeled(oldPanel, "Stop subagent: Worker · Review").performClick();
                }
                assertEquals(1, h.io.jobs.size()); Runnable stale = h.io.jobs.remove(0);
                if (changeSource) chat.getJSONObject("native_history").put("source_id", REPLACEMENT_SOURCE);
                else chat.put("native_session_id", REPLACEMENT_ID);
                h.call("updateSubagentsPanel");
                NativeDSHSubagents replacement = h.get("subagentsPanel"); assertNotSame(oldPanel, replacement);
                String root = chat.getString("native_session_id");
                JSONObject nextTree = tree(child().put("id", "replacement-child").put("name", "Replacement").put("label", "")
                        .put("parent_id", root).put("root_id", root)).put("root_session_id", root);
                MainActivityGoalTest.ShadowClient.response = new JSONObject().put("status", 200).put("body", nextTree.toString()).toString();
                h.io.run(); assertEquals(View.VISIBLE, replacement.getVisibility());
                labeled(replacement, "Subagents").performClick(); h.io.run();
                assertNotNull(labeled(replacement, "Stop subagent: Replacement"));
                MainActivityGoalTest.ShadowClient.response = new JSONObject().put("status", 200)
                        .put("body", (pendingRead ? oldTree : result(true, true)).toString()).toString();
                stale.run(); Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
                assertFalse(text(oldPanel).contains("Subagent stopped"));
                assertFalse(text(replacement).contains("Subagent stopped"));
                assertNull(labeled(replacement, "Stop subagent: Worker · Review"));
                assertTrue(h.io.jobs.isEmpty());
                assertEquals(pendingRead ? 0L : 1L, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> "POST".equals(call.get(0))).count());
                if (pendingRead) assertEquals(View.GONE, oldPanel.getVisibility());
                h.call("closeSubagentsPanel");
            }
        }
    }
    @Test public void oldServersAndDisposedSourcesNeverKeepControlsAlive() throws Exception {
        for (int status : new int[] {404, 405}) try (Harness h = new Harness()) {
            h.last().failed.accept(new MainActivity.ApiFailure(status, "Old server")); assertEquals(View.GONE, h.panel.getVisibility());
            h.open(); assertEquals(1, h.calls.size());
        }
        try (Harness h = new Harness()) {
            Call old = h.last(); h.panel.dispose(); old.done.accept(tree(child())); old.failed.accept(new MainActivity.ApiFailure(503, "Old failure"));
            assertEquals(View.GONE, h.panel.getVisibility()); assertNull(labeled(h.panel, "Stop subagent: Worker · Review"));
        }
        try (Harness h = new Harness()) {
            h.last().done.accept(tree(child())); h.open(); h.last().done.accept(tree(child()));
            labeled(h.panel, "Stop subagent: Worker · Review").performClick(); Call old = h.last(); h.current = false;
            old.done.accept(result(true, true)); assertFalse(text(h.panel).contains("Subagent stopped"));
        }
    }
    @Test public void singleNode404And405KeepDirectoryRefreshAndHealthyControlsAvailable() throws Exception {
        for (int status : new int[] {404, 405}) for (boolean selectModel : new boolean[] {false, true}) try (Harness h = new Harness()) {
            String healthyID = "healthy/worker%";
            JSONObject healthy = child().put("id", healthyID).put("name", "Healthy").put("label", "");
            JSONObject directory = tree(child()); directory.getJSONArray("subagents").put(healthy);
            h.last().done.accept(directory); h.open(); h.last().done.accept(directory);
            h.panel.measure(View.MeasureSpec.makeMeasureSpec(390, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(850, View.MeasureSpec.AT_MOST));
            h.panel.layout(0, 0, 390, h.panel.getMeasuredHeight()); Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            labeled(h.panel, (selectModel ? "Select model" : "Stop subagent") + ": Worker · Review").performClick();
            assertEquals("/chats/chat/subagents/child/" + (selectModel ? "model" : "interrupt"), h.last().path);
            h.last().failed.accept(new MainActivity.ApiFailure(status, "Child operation failed"));
            assertEquals(View.VISIBLE, h.panel.getVisibility()); assertEquals("/chats/chat/subagents", h.last().path);
            assertTrue(text(h.panel).contains("Child operation failed"));
            assertFalse(text(h.panel).contains("Subagent stopped")); assertFalse(text(h.panel).contains("Subagent model updated"));
            h.last().done.accept(directory);
            assertEquals(View.VISIBLE, h.panel.getVisibility()); assertTrue(text(h.panel).contains("Child operation failed"));
            assertTrue(labeled(h.panel, "Stop subagent: Healthy").isEnabled());
            assertTrue(labeled(h.panel, "Select model: Healthy").isEnabled());
            refresh(h.panel); assertEquals("/chats/chat/subagents", h.last().path); h.last().done.accept(directory);
            labeled(h.panel, "Stop subagent: Healthy").performClick();
            assertEquals("/chats/chat/subagents/healthy%2Fworker%25/interrupt", h.last().path);
            h.last().done.accept(result(true, true).put("child_session_id", healthyID));
            assertTrue(text(h.panel).contains("Subagent stopped"));
            healthy.put("running", false); h.last().done.accept(directory);
            labeled(h.panel, "Select model: Healthy").performClick();
            assertEquals("/chats/chat/subagents/healthy%2Fworker%25/model", h.last().path);
            h.last().done.accept(new JSONObject().put("child_session_id", healthyID).put("selected", NativeDSHSubagents.modelBody(choice(), "")));
            h.last().done.accept(directory); assertTrue(text(h.panel).contains("Subagent model updated"));
            assertEquals(View.VISIBLE, h.panel.getVisibility());
            assertEquals(3L, h.calls.stream().filter(call -> call.body != null).count());
        }
    }
    @Test public void mutationFailureSurvivesDirectoryRefreshWithoutClaimingSuccess() throws Exception {
        try (Harness h = new Harness()) {
            h.last().done.accept(tree(child())); h.open(); h.last().done.accept(tree(child()));
            labeled(h.panel, "Stop subagent: Worker · Review").performClick();
            h.last().failed.accept(new MainActivity.ApiFailure(403, "Child access denied")); h.last().done.accept(tree(child()));
            assertTrue(text(h.panel).contains("Child access denied")); assertFalse(text(h.panel).contains("Subagent stopped"));
        }
    }
    @Test public void diagnosticsAndUnknownModesShowUnavailableWithoutChangingControls() throws Exception {
        for (String mode : new String[] {"continuable", "unknown", "external"}) for (boolean running : new boolean[] {false, true}) {
            try (Harness h = new Harness()) {
                JSONObject unavailable = child().put("mode", mode).put("running", running).put("active", running);
                if ("continuable".equals(mode)) unavailable.put("diagnostic", "DELEGATED_CALLER: status could not be read");
                h.last().done.accept(tree(unavailable)); h.open(); h.last().done.accept(tree(unavailable));
                String rendered = text(h.panel);
                assertTrue(rendered.contains("Status unavailable"));
                assertFalse(rendered.contains("Idle")); assertFalse(rendered.contains("Inactive"));
                assertFalse(rendered.contains("Running")); assertFalse(rendered.contains("Active"));
                if ("continuable".equals(mode)) assertTrue(rendered.contains("DELEGATED_CALLER: status could not be read"));
                assertTrue(labeled(h.panel, "Stop subagent: Worker · Review").isEnabled());
                assertNotNull(labeled(h.panel, "Select model: Worker · Review"));
            }
        }
        try (Harness h = new Harness()) {
            JSONObject idle = child().put("running", false).put("active", false).put("diagnostic", "");
            h.last().done.accept(tree(idle)); h.open(); h.last().done.accept(tree(idle));
            assertTrue(text(h.panel).contains("Idle · Inactive")); assertFalse(text(h.panel).contains("Status unavailable"));
        }
    }
    @Test public void externalChildrenKeepDiagnosticButExposeNoControls() throws Exception {
        try (Harness h = new Harness()) {
            JSONObject external = child().put("mode", "external").put("can_interrupt", false).put("can_select_model", false).put("diagnostic", "External child");
            h.last().done.accept(tree(external)); h.open(); h.last().done.accept(tree(external));
            assertTrue(text(h.panel).contains("External child")); assertNull(labeled(h.panel, "Stop subagent: Worker · Review"));
            assertNull(labeled(h.panel, "Select model: Worker · Review"));
        }
    }
}
