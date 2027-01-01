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
    private void openDelegationTab(MainActivityGoalTest.Harness h) {
        NativeTabs tabs = h.get("serverSettingsTabs");
        assertNotNull(tabs);
        assertEquals(View.VISIBLE, h.<View>get("serverSettingsTabsHost").getVisibility());
        tabs.button("delegation").performClick();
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
        h.call("openSettings"); h.io.run();
        openDelegationTab(h);
    }

    @Test public void legacyAndUnauthenticatedSettingsDoNotDisplayOrRequestNewPreferences() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            capability(h, false); h.call("openSettings");
            assertEquals(View.GONE, h.<View>get("delegationSettingsHost").getVisibility());
            assertFalse(text(h.<NativeSettings>get("settingsDialog").content).contains("Delegation and approvals"));
            assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            h.call("closeSettings"); capability(h, true); h.set("user", null); h.call("openSettings");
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
            for (String[] title : new String[][] {{"en", "Delegation and approvals"}, {"zh-CN", "委派与审批"}, {"ja", "委任と承認"}}) {
                ReflectionHelpers.callInstanceMethod(h.activity, "updatePreferences",
                        ReflectionHelpers.ClassParameter.from(String.class, "light"), ReflectionHelpers.ClassParameter.from(String.class, title[0]));
                assertEquals(title[1], h.<NativeTabs>get("serverSettingsTabs").button("delegation").getText().toString());
                assertEquals(3, content(h).switches.size());
                for (NativeSwitch toggle : content(h).switches.values()) assertFalse(toggle.isChecked());
                assertTrue(content(h).local.isChecked()); assertFalse(content(h).remote.isChecked());
                assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
            }
            h.call("closeSettings"); h.call("openSettings"); h.io.run();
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

    @Test public void delegationRendersOnlyInServerSettingsAndThemeRebindingDoesNotReloadIt() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            capability(h, true);
            h.call("openAppearance");
            NativeSettings appearance = h.get("appearanceDialog");
            assertNotNull(appearance.content.appearance);
            assertFalse(text(appearance.content).contains("Delegation and approvals"));
            assertNull(h.get("delegationSettingsHost"));
            assertTrue(h.io.jobs.isEmpty()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            h.call("closeAppearance");

            install(h, values(true, false));
            NativeSettings server = h.get("settingsDialog");
            assertTrue(server.isShowing()); assertNull(server.content.appearance);
            assertTrue(text(server.content).contains("Delegation and approvals"));
            assertTrue(content(h).isShown());
            assertEquals(3, content(h).switches.size());
            ReflectionHelpers.callInstanceMethod(h.activity, "updatePreferences",
                    ReflectionHelpers.ClassParameter.from(String.class, "dark"), ReflectionHelpers.ClassParameter.from(String.class, "ja"));
            assertSame(server, h.get("settingsDialog")); assertTrue(content(h).switches.get("auto_delegate").isChecked());
            assertTrue(h.io.jobs.isEmpty()); assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
        }
    }

    @Test public void addingAServerNeverShowsOrLoadsTheCurrentAccountsDelegationPreferences() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            install(h, values(true, true)); h.call("closeSettings");
            h.call("addServer");
            assertEquals("Add server", h.<NativeSettings>get("settingsDialog").content.title.getText().toString());
            assertEquals(View.GONE, h.<View>get("delegationSettingsHost").getVisibility());
            assertFalse(text(h.<NativeSettings>get("settingsDialog").content).contains("Delegation and approvals"));
            assertTrue(h.io.jobs.isEmpty()); assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
            h.call("closeSettings");
        }
    }

    @Test public void failedCapabilityChecksCanRetryWhenServerSettingsReopen() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            capability(h, false); h.<NativeDelegationPreferences>get("delegationPreferences").checkCapability = true;
            MainActivityGoalTest.ShadowClient.responder = call -> response(503, "{error:'Temporarily unavailable'}");
            h.call("openSettings"); h.io.run();
            assertEquals(View.GONE, h.<View>get("delegationSettingsHost").getVisibility());
            h.call("closeSettings");
            MainActivityGoalTest.ShadowClient.responder = call -> call.get(1).equals("/api/me")
                    ? response(200, "{user:{id:'alice'},delegation_preferences_api:true}") : response(200, "{auto_delegate:false,auto_send:false,parent_review:false,include_remote:false}");
            h.call("openSettings"); h.io.run(); h.io.run();
            openDelegationTab(h);
            assertTrue(content(h).isShown()); assertEquals(3, content(h).switches.size());
            assertEquals("/api/me", MainActivityGoalTest.ShadowClient.calls.get(0).get(1));
            assertEquals("/api/me", MainActivityGoalTest.ShadowClient.calls.get(1).get(1));
            assertEquals("/api/delegation-preferences", MainActivityGoalTest.ShadowClient.calls.get(2).get(1));
        }
    }

    @Test public void restoredSessionsLoadDelegationInTheAlreadyOpenServerDialog() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            MainActivityWorkspaceEventsTest.install(h);
            h.call("clearWorkspace"); h.set("restoringSession", true);
            MainActivityGoalTest.ShadowClient.responder = call -> {
                String path = call.get(1);
                if (path.equals("/api/me")) return response(200, "{user:{id:'alice'},csrf:'restored-csrf',delegation_preferences_api:true}");
                if (path.equals("/api/delegation-preferences")) return response(200, "{auto_delegate:true,auto_send:false,parent_review:false,include_remote:false}");
                if (path.equals("/api/agents")) return response(200, "[]");
                return response(200, "{projects:[],chats:[],revision:1,people:[]}");
            };
            h.call("openSettings");
            NativeSettings dialog = h.get("settingsDialog");
            assertEquals(View.GONE, h.<View>get("delegationSettingsHost").getVisibility());
            ReflectionHelpers.callInstanceMethod(h.activity, "restoreSession",
                    ReflectionHelpers.ClassParameter.from(spoolnet.Client.class, h.get("client")),
                    ReflectionHelpers.ClassParameter.from(int.class, h.<Integer>get("generation")));
            int turns = 0;
            while (!h.io.jobs.isEmpty()) { assertTrue(++turns < 100); h.io.jobs.remove(0).run(); Shadows.shadowOf(Looper.getMainLooper()).idle(); }
            assertSame(dialog, h.get("settingsDialog")); assertTrue(dialog.isShowing());
            openDelegationTab(h);
            assertTrue(content(h).isShown()); assertTrue(content(h).switches.get("auto_delegate").isChecked());
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).equals("/api/delegation-preferences")).count());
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
            h.call("openSettings"); h.io.run();
            if (supported) { h.io.run(); assertNotNull(content(h)); }
            else { assertTrue(h.io.jobs.isEmpty()); assertEquals(View.GONE, h.<View>get("delegationSettingsHost").getVisibility()); }
            assertEquals(supported ? 2 : 1, MainActivityGoalTest.ShadowClient.calls.size());
        }
    }

    @Test public void backgroundSessionRevalidationDoesNotReloadOrFlickerLoadedSettings() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            install(h, values(true, false));
            NativeDelegationPreferences.Content initialView = content(h);
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
            capability(h, true);
            assertSame(initialView, content(h));
            assertTrue(h.io.jobs.isEmpty());
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
        }
    }

    @Test public void loginWithDeclaredCapabilityDoesNotLeaveStaleCapabilityCheck() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            h.call("openSettings");
            MainActivityGoalTest.ShadowClient.responder = call -> {
                assertEquals("/api/delegation-preferences", call.get(1));
                try { return response(200, values(true, false)); } catch (Exception error) { throw new AssertionError(error); }
            };
            JSONObject loginProfile = new JSONObject().put("delegation_preferences_api", true);
            ReflectionHelpers.callInstanceMethod(h.activity, "recordActiveSession",
                    ReflectionHelpers.ClassParameter.from(spoolnet.Client.class, h.get("client")),
                    ReflectionHelpers.ClassParameter.from(JSONObject.class, loginProfile),
                    ReflectionHelpers.ClassParameter.from(boolean.class, true));
            h.io.run();
            NativeDelegationPreferences state = h.get("delegationPreferences");
            assertFalse(state.checkCapability);
            assertTrue(state.supported);
            assertTrue(content(h).switches.get("auto_delegate").isChecked());
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
            assertEquals("/api/delegation-preferences", MainActivityGoalTest.ShadowClient.calls.get(0).get(1));
        }
    }

    @Test public void nonObjectMeResponseRecoversFromLoadingAndAllowsRetry() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            capability(h, false);
            h.<NativeDelegationPreferences>get("delegationPreferences").checkCapability = true;
            MainActivityGoalTest.ShadowClient.responder = call -> response(200, "[]");
            h.call("openSettings");
            h.io.run();
            NativeDelegationPreferences state = h.get("delegationPreferences");
            assertFalse(state.loading);
            assertFalse(state.supported);
            assertTrue(state.checkCapability);
            assertEquals(View.GONE, h.<View>get("delegationSettingsHost").getVisibility());
            h.call("closeSettings");
            MainActivityGoalTest.ShadowClient.responder = call -> call.get(1).equals("/api/me")
                    ? response(200, "{user:{id:'alice'},delegation_preferences_api:true}")
                    : response(200, "{auto_delegate:true,auto_send:false,parent_review:false,include_remote:false}");
            h.call("openSettings");
            h.io.run();
            h.io.run();
            openDelegationTab(h);
            assertTrue(content(h).isShown());
            assertTrue(content(h).switches.get("auto_delegate").isChecked());
        }
    }

    @Test public void serverSettingsTabsIsolateConnectionAndDelegationAndFallbackWhenUnsupported() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            capability(h, true);
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return response(200, values(true, false)); } catch (Exception error) { throw new AssertionError(error); }
            };
            h.call("openSettings");
            h.io.run();
            assertEquals(View.VISIBLE, h.<View>get("serverSettingsTabsHost").getVisibility());
            assertEquals(View.VISIBLE, h.<View>get("serverConnectionPanel").getVisibility());
            assertEquals(View.GONE, h.<View>get("delegationSettingsHost").getVisibility());

            openDelegationTab(h);
            assertEquals(View.GONE, h.<View>get("serverConnectionPanel").getVisibility());
            assertEquals(View.VISIBLE, h.<View>get("delegationSettingsHost").getVisibility());
            assertTrue(content(h).isShown());

            // 切换主题/语言后保留当前选中的委派标签页，且不重复请求服务器。
            ReflectionHelpers.callInstanceMethod(h.activity, "updatePreferences",
                    ReflectionHelpers.ClassParameter.from(String.class, "dark"),
                    ReflectionHelpers.ClassParameter.from(String.class, "ja"));
            assertEquals(View.GONE, h.<View>get("serverConnectionPanel").getVisibility());
            assertEquals(View.VISIBLE, h.<View>get("delegationSettingsHost").getVisibility());
            assertTrue(content(h).isShown());
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());

            h.<NativeTabs>get("serverSettingsTabs").button("connection").performClick();
            assertEquals(View.VISIBLE, h.<View>get("serverConnectionPanel").getVisibility());
            assertEquals(View.GONE, h.<View>get("delegationSettingsHost").getVisibility());

            // 停留于委派标签页时若能力失效，应隐藏标签栏并自动回退至连接面板。
            openDelegationTab(h);
            capability(h, false);
            assertEquals(View.GONE, h.<View>get("serverSettingsTabsHost").getVisibility());
            assertNull(h.get("serverSettingsTabs"));
            assertEquals(View.VISIBLE, h.<View>get("serverConnectionPanel").getVisibility());
            assertEquals(View.GONE, h.<View>get("delegationSettingsHost").getVisibility());
        }
    }
}
