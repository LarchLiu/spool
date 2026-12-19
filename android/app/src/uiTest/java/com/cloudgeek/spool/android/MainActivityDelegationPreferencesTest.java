package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.os.Looper;
import android.view.View;
import android.view.ViewGroup;
import android.widget.TextView;
import java.util.List;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;
import org.robolectric.util.ReflectionHelpers;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class,
        MainActivityWorkspaceEventsTest.ShadowStream.class, MainActivityWorkspaceEventsTest.ShadowSpoolnet.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivityDelegationPreferencesTest {
    private static JSONObject values(boolean enabled, boolean remote) throws Exception {
        return new JSONObject().put("auto_delegate", enabled).put("auto_send", enabled).put("parent_review", enabled).put("include_remote", remote);
    }
    private static String response(int status, Object body) {
        return "{status:" + status + ",body:" + JSONObject.quote(body.toString()) + "}";
    }
    private static String patchedResponse(JSONObject stored, List<String> call) {
        assertEquals("POST", call.get(0)); assertEquals("/api/delegation-preferences", call.get(1));
        try {
            JSONObject change = new JSONObject(call.get(2));
            for (java.util.Iterator<String> keys = change.keys(); keys.hasNext();) {
                String key = keys.next(); stored.put(key, change.get(key));
            }
            return response(200, stored);
        } catch (Exception error) { throw new AssertionError(error); }
    }
    private void capability(MainActivityGoalTest.Harness h, boolean supported) throws Exception {
        ReflectionHelpers.callInstanceMethod(h.activity, "updateDelegationSession",
                ReflectionHelpers.ClassParameter.from(JSONObject.class, new JSONObject().put("delegation_preferences_api", supported)));
    }
    private NativeDelegationPreferences.Content content(MainActivityGoalTest.Harness h) {
        return (NativeDelegationPreferences.Content) h.<android.widget.LinearLayout>get("delegationSettingsHost").getChildAt(0);
    }
    private String text(View view) {
        String result = view instanceof TextView ? ((TextView) view).getText().toString() : "";
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) result += "\n" + text(((ViewGroup) view).getChildAt(i));
        return result;
    }
    private void install(MainActivityGoalTest.Harness h, JSONObject initial) throws Exception {
        capability(h, true);
        MainActivityGoalTest.ShadowClient.responder = call -> {
            assertEquals("/api/delegation-preferences", call.get(1));
            return response(200, initial);
        };
        h.call("openAppearance"); h.io.run();
    }

    @Test public void legacyAndUnauthenticatedSettingsDoNotDisplayOrRequestNewPreferences() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            capability(h, false); h.call("openAppearance");
            assertEquals(View.GONE, h.<View>get("delegationSettingsHost").getVisibility());
            assertFalse(text(h.<NativeSettings>get("appearanceDialog").content).contains("Delegation automation"));
            assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            h.call("closeAppearance"); capability(h, true); h.set("user", null); h.call("openAppearance");
            assertEquals(View.GONE, h.<View>get("delegationSettingsHost").getVisibility());
            assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }

    @Test public void newSettingsReadServerDefaultsAndExplainLimitedAutomationScope() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            install(h, values(false, false));
            NativeDelegationPreferences.Content view = content(h);
            assertEquals(3, view.switches.size());
            for (NativeSwitch toggle : view.switches.values()) { assertFalse(toggle.isChecked()); assertTrue(toggle.isEnabled()); }
            assertTrue(view.local.isChecked()); assertFalse(view.remote.isChecked());
            assertTrue(text(view).contains("This does not grant additional permissions."));
            assertTrue(text(view).contains("Uncertain actions require human review; this is not blanket automatic approval."));
            assertTrue(text(view).contains("All three settings use this scope."));
            List<String> call = MainActivityGoalTest.ShadowClient.calls.get(0);
            assertEquals("GET", call.get(0)); assertEquals("", call.get(2));
            assertEquals("test-csrf", call.get(3));
            h.call("closeAppearance"); h.call("openAppearance"); h.io.run();
            assertEquals("Reopening settings reads the server again for cross-device changes", 2, MainActivityGoalTest.ShadowClient.calls.size());
        }
    }

    @Test public void allDisableActionsSendExplicitFalseAndPreserveOldValuesUntilSaved() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            JSONObject stored = values(true, true);
            install(h, stored);
            MainActivityGoalTest.ShadowClient.responder = call -> patchedResponse(stored, call);
            for (String field : new String[] {"auto_delegate", "auto_send", "parent_review"}) {
                content(h).switches.get(field).performClick();
                assertTrue(content(h).switches.get(field).isChecked());
                assertFalse(content(h).switches.get(field).isEnabled());
                h.io.run();
                assertFalse(content(h).switches.get(field).isChecked());
                JSONObject body = new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(MainActivityGoalTest.ShadowClient.calls.size() - 1).get(2));
                assertEquals(1, body.length()); assertEquals(Boolean.FALSE, body.get(field));
            }
            content(h).local.performClick(); h.io.run();
            JSONObject body = new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(4).get(2));
            assertEquals(1, body.length()); assertEquals(Boolean.FALSE, body.get("include_remote")); assertTrue(content(h).local.isChecked());
            assertFalse(h.activity.getPreferences(android.app.Activity.MODE_PRIVATE).contains("auto_delegate"));
            assertFalse(h.activity.getPreferences(android.app.Activity.MODE_PRIVATE).contains("include_remote"));
        }
    }

    @Test public void enablingAutomationNeverImplicitlyIncludesRemoteServers() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            JSONObject stored = values(false, false);
            install(h, stored);
            MainActivityGoalTest.ShadowClient.responder = call -> patchedResponse(stored, call);
            content(h).switches.get("auto_delegate").performClick(); h.io.run();
            assertTrue(content(h).local.isChecked()); assertTrue(content(h).switches.get("auto_delegate").isChecked());
            JSONObject body = new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(1).get(2));
            assertEquals(1, body.length()); assertTrue(body.getBoolean("auto_delegate")); assertFalse(body.has("include_remote"));
            content(h).remote.performClick(); h.io.run();
            body = new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(2).get(2));
            assertEquals(1, body.length()); assertTrue(body.getBoolean("include_remote")); assertTrue(content(h).remote.isChecked());
        }
    }

    @Test public void editingAStaleSnapshotDoesNotReenableSettingsDisabledByAnotherDevice() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            JSONObject stored = values(true, true);
            install(h, stored);
            // 页面加载后，另一台设备撤销了这些设置。
            stored.put("auto_delegate", false).put("parent_review", false).put("include_remote", false);
            MainActivityGoalTest.ShadowClient.responder = call -> patchedResponse(stored, call);
            assertTrue(content(h).switches.get("auto_delegate").isChecked()); assertTrue(content(h).remote.isChecked());
            content(h).switches.get("auto_send").performClick(); h.io.run();
            JSONObject body = new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(1).get(2));
            assertEquals(1, body.length()); assertEquals(Boolean.FALSE, body.get("auto_send"));
            for (NativeSwitch toggle : content(h).switches.values()) assertFalse(toggle.isChecked());
            assertTrue(content(h).local.isChecked()); assertFalse(content(h).remote.isChecked());
            for (String field : new String[] {"auto_delegate", "auto_send", "parent_review", "include_remote"})
                assertEquals(Boolean.FALSE, stored.get(field));
        }
    }

    @Test public void failedAndMalformedSavesRetainOldValuesAndShowAnError() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            install(h, values(true, false));
            MainActivityGoalTest.ShadowClient.responder = call -> response(400, "{error:'Save rejected'}");
            content(h).switches.get("auto_send").performClick(); h.io.run();
            assertTrue(content(h).switches.get("auto_send").isChecked());
            assertEquals("Save rejected", content(h).error.getText().toString());
            MainActivityGoalTest.ShadowClient.responder = call -> response(200, "{auto_send:false}");
            content(h).switches.get("auto_send").performClick(); h.io.run();
            assertTrue(content(h).switches.get("auto_send").isChecked());
            assertEquals("The server returned an invalid response", content(h).error.getText().toString());
        }
    }

    @Test public void accountOrServerChangesClearStateAndIgnoreAnOldSaveResponse() throws Exception {
        for (boolean account : new boolean[] {true, false}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            install(h, values(true, true));
            MainActivityGoalTest.ShadowClient.responder = call -> response(200, call.get(2));
            content(h).switches.get("auto_delegate").performClick();
            h.io.jobs.remove(0).run(); // Leave the old response queued on the UI thread.
            if (account) h.set("user", new JSONObject().put("id", "another-account"));
            else h.<ServerProfiles>get("serverProfiles").selected = "another-server";
            capability(h, false);
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            NativeDelegationPreferences state = h.get("delegationPreferences");
            assertNull(state.values); assertFalse(state.supported); assertFalse(state.saving); assertEquals("", state.error);
            assertEquals(View.GONE, h.<View>get("delegationSettingsHost").getVisibility());
        }
    }

    @Test public void loginCapabilityProbeUsesMeAndNeverProbesTheNewEndpointOnOldServers() throws Exception {
        for (boolean supported : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            capability(h, false); h.<NativeDelegationPreferences>get("delegationPreferences").checkCapability = true;
            MainActivityGoalTest.ShadowClient.responder = call -> {
                if (call.get(1).equals("/api/me")) return response(200, "{user:{id:'alice'},delegation_preferences_api:" + supported + "}");
                assertTrue(supported); assertEquals("/api/delegation-preferences", call.get(1));
                try { return response(200, values(false, false)); } catch (Exception error) { throw new AssertionError(error); }
            };
            h.call("openAppearance"); h.io.run();
            if (supported) { h.io.run(); assertNotNull(content(h)); }
            else { assertTrue(h.io.jobs.isEmpty()); assertEquals(View.GONE, h.<View>get("delegationSettingsHost").getVisibility()); }
            assertEquals(supported ? 2 : 1, MainActivityGoalTest.ShadowClient.calls.size());
        }
    }
}
