package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.app.Activity;
import android.content.Intent;
import android.net.Uri;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;

/** Real Activity lifecycle and SAF result routing, without a live account or server. */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, shadows = {MainActivityDesktopFilesTest.ShadowClient.class,
        MainActivityDesktopFilesTest.ShadowDesktopStream.class, MainActivityGoalTest.ShadowSeq.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivityDesktopFilesTest {
    @org.robolectric.annotation.Implements(value = spoolnet.Client.class, isInAndroidSdk = false)
    public static class ShadowClient extends MainActivityGoalTest.ShadowClient {
        final java.util.concurrent.CountDownLatch opened = new java.util.concurrent.CountDownLatch(1);
        int desktopOpens;
        spoolnet.DesktopStream wire;
        @Override @org.robolectric.annotation.Implementation
        protected String request(String method, String path, String body, String auth, String locale) {
            if (path.equals("/api/desktop/connect")) return "{status:200,body:'{token:\"" + "x".repeat(43) + "\"}'}";
            if (path.startsWith("/api/desktop")) return "{status:200,body:'{available:true}'}";
            return super.request(method, path, body, auth, locale);
        }
        @org.robolectric.annotation.Implementation protected spoolnet.DesktopStream openDesktop(String token, spoolnet.DesktopListener listener) {
            desktopOpens++; wire = new spoolnet.DesktopStream(); opened.countDown(); return wire;
        }
    }
    @org.robolectric.annotation.Implements(value = spoolnet.DesktopStream.class, isInAndroidSdk = false)
    public static class ShadowDesktopStream {
        final java.util.List<String> commands = new java.util.concurrent.CopyOnWriteArrayList<>();
        int closes;
        @org.robolectric.annotation.Implementation protected static void __staticInitializer__() {}
        @org.robolectric.annotation.Implementation protected void __constructor__() {}
        @org.robolectric.annotation.Implementation protected void send(String command) { commands.add(command); }
        @org.robolectric.annotation.Implementation protected void close() { closes++; }
    }
    private static void idle() { org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idle(); }
    private static ShadowClient connected(MainActivityGoalTest.Harness h) throws Exception {
        ShadowClient client = org.robolectric.shadow.api.Shadow.extract(h.<spoolnet.Client>get("client"));
        h.call("openDesktop"); assertNotNull(h.get("desktopDialog"));
        assertTrue("独立会话执行器应建立模拟连接", client.opened.await(5, java.util.concurrent.TimeUnit.SECONDS));
        // 等待会话自己的队列完成 wire 赋值，不借用 Activity 的测试执行器。
        NativeDesktopDialog dialog = h.get("desktopDialog");
        NativeDesktopSession session = org.robolectric.util.ReflectionHelpers.getField(dialog, "session");
        java.util.concurrent.CountDownLatch settled = new java.util.concurrent.CountDownLatch(1);
        session.io.execute(settled::countDown);
        assertTrue(settled.await(5, java.util.concurrent.TimeUnit.SECONDS)); idle();
        return client;
    }
    @Test public void documentPickerRetainsTheViewButNormalBackgroundingClosesIt() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            connected(h); NativeDesktopDialog desktop = h.get("desktopDialog");
            int[] selected = {0};
            desktop.documents.pick(new Intent(Intent.ACTION_OPEN_DOCUMENT).setType("*/*"), uri -> selected[0]++);
            h.controller.pause().stop(); assertTrue(desktop.isShowing()); assertSame(desktop, h.get("desktopDialog"));
            h.controller.restart().start().resume();
            h.activity.onActivityResult(desktop.documents.requestCode, Activity.RESULT_CANCELED, null);
            assertEquals(1, selected[0]); assertFalse(desktop.documents.waiting());
            h.controller.pause().stop(); idle();
            assertNull("Normal backgrounding must detach the desktop", h.get("desktopDialog"));
            assertFalse("Normal backgrounding must close the desktop window", desktop.isShowing());
            h.controller.restart().start().resume();
        }
    }
    @Test public void systemFontRecreationHandsOffTheSameSessionButReplacesTheWindowAndLocalResources() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            ServerProfiles profiles = h.get("serverProfiles");
            profiles.active().account = new org.json.JSONObject().put("id", "alice"); h.call("saveServers");
            ShadowClient transport = connected(h); NativeDesktopDialog before = h.get("desktopDialog");
            NativeDesktopSession session = org.robolectric.util.ReflectionHelpers.getField(before, "session");
            int[] selected = {0};
            before.documents.pick(new Intent(Intent.ACTION_OPEN_DOCUMENT).setType("*/*"), uri -> selected[0]++);
            before.setFullscreen(true); before.restoreToolbarCollapsed();
            android.content.res.Configuration config = new android.content.res.Configuration(h.activity.getResources().getConfiguration());
            config.fontScale = 1.4f;
            h.controller.configurationChange(config);
            MainActivity nextActivity = h.controller.get();
            assertNotSame(h.activity, nextActivity);
            NativeDesktopDialog after = org.robolectric.util.ReflectionHelpers.getField(nextActivity, "desktopDialog");
            assertNotNull("字体配置重建应恢复远程窗口", after); assertNotSame(before, after);
            assertSame(session, org.robolectric.util.ReflectionHelpers.getField(after, "session"));
            assertSame(before.connection, after.connection); assertFalse(session.closed()); assertFalse(before.isShowing());
            assertTrue(after.fullscreen()); assertTrue(after.toolbarCollapsed());
            assertFalse(before.documents.waiting()); assertNotSame(before.desktop, after.desktop);
            ShadowDesktopStream wire = org.robolectric.shadow.api.Shadow.extract(transport.wire);
            assertTrue(wire.commands.contains("v,0")); assertEquals(0, wire.closes); assertEquals(1, transport.desktopOpens);
            nextActivity.onActivityResult(before.documents.requestCode, Activity.RESULT_OK,
                    new Intent().setData(Uri.parse("content://documents/old-window")));
            assertEquals(0, selected[0]);
            h.controller.pause().stop(); idle(); assertTrue(session.closed()); assertFalse(after.isShowing());
            h.controller.restart().start().resume();
        }
    }

    @Test public void configurationDetachReleasesRemoteKeysBeforePausingCapture() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            ShadowClient transport = connected(h); NativeDesktopDialog before = h.get("desktopDialog");
            org.robolectric.util.ReflectionHelpers.setField(before.desktop, "layout",
                    new NativeDesktopProtocol.Layout(new org.json.JSONObject().put("w", 100).put("h", 100)));
            org.robolectric.util.ReflectionHelpers.setField(before.desktop, "active", true);
            before.desktop.modifier(0xffe3); assertTrue(before.desktop.held(0xffe3));
            NativeDesktopSession session = org.robolectric.util.ReflectionHelpers.getField(before, "session");
            h.call("retainDesktopForConfiguration");
            ShadowDesktopStream wire = org.robolectric.shadow.api.Shadow.extract(transport.wire);
            assertTrue(wire.commands.toString(), wire.commands.contains("k,65507,1"));
            assertTrue("协议 r 释放全部按键：" + wire.commands, wire.commands.contains("r"));
            assertTrue(wire.commands.toString(), wire.commands.indexOf("r") < wire.commands.indexOf("v,0"));
            assertFalse(before.desktop.held(0xffe3)); assertFalse(session.closed()); assertEquals(0, wire.closes);
            h.call("closeDesktop"); assertTrue(session.closed()); assertEquals(1, wire.closes);
        }
    }

    @Test public void changedServerOrAccountCannotClaimAConfigurationHandoff() throws Exception {
        for (boolean account : new boolean[]{true, false}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            ServerProfiles profiles = h.get("serverProfiles");
            profiles.active().account = new org.json.JSONObject().put("id", "alice");
            connected(h); NativeDesktopDialog before = h.get("desktopDialog");
            NativeDesktopSession session = org.robolectric.util.ReflectionHelpers.getField(before, "session");
            h.call("retainDesktopForConfiguration"); assertFalse(session.closed());
            if (account) profiles.active().account = new org.json.JSONObject().put("id", "different-account");
            else profiles.active().enabled = false;
            h.call("restoreDesktopAfterConfiguration");
            assertTrue(session.closed()); assertNull(h.get("desktopDialog"));
        }
    }

    @Test public void aFreshSessionCheckRevokesAHandoffWhoseCsrfChanged() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            connected(h); NativeDesktopDialog before = h.get("desktopDialog");
            NativeDesktopSession session = org.robolectric.util.ReflectionHelpers.getField(before, "session");
            org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "validateDesktopLogin",
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(org.json.JSONObject.class,
                            new org.json.JSONObject().put("user", new org.json.JSONObject().put("id", "alice")).put("csrf", "changed")));
            assertTrue(session.closed()); assertNull(h.get("desktopDialog"));
        }
    }

    @Test public void retainedTargetWaitsForSourceValidationAndSurvivesAutomaticTargetSelection() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            MainActivityConnectionTest.connectionQueue(h);
            h.afterClose = () -> MainActivityConnectionTest.drain(h.get("connectionWorker"));
            ServerProfiles profiles = h.get("serverProfiles");
            ServerProfiles.Server target = profiles.active();
            target.account = new org.json.JSONObject().put("id", "alice");
            ShadowClient transport = connected(h);
            NativeDesktopDialog before = h.get("desktopDialog");
            NativeDesktopSession session = org.robolectric.util.ReflectionHelpers.getField(before, "session");
            spoolnet.Client original = h.get("client");
            h.call("retainDesktopForConfiguration");
            NativeClientLease.releaseOwner(h.get("serverConnections"), original);
            ServerProfiles.Server source = new ServerProfiles.Server("source", "Source", target.plan);
            profiles.entries.add(source); profiles.selected = source.id;
            h.set("restoringTrustedServer", target.id);
            h.call("restoreDesktopAfterConfiguration");
            assertFalse(session.closed()); assertNull(h.get("desktopDialog"));
            h.set("restoringTrustedServer", "");
            org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "restoreTrustedDesktop",
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(ServerProfiles.Server.class, target),
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(ServerProfiles.Server.class, source));
            NativeDesktopDialog after = h.get("desktopDialog");
            assertNotNull(after); assertFalse(session.closed());
            assertSame(session, org.robolectric.util.ReflectionHelpers.getField(after, "session"));
            assertEquals(target.id, profiles.selected); assertEquals(1, transport.desktopOpens);
            assertEquals(0, ((ShadowDesktopStream) org.robolectric.shadow.api.Shadow.extract(transport.wire)).closes);
        }
    }

    @Test public void closingTheViewDiscardsLateDocumentPickerResults() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            connected(h); NativeDesktopDialog desktop = h.get("desktopDialog");
            int[] selected = {0};
            desktop.documents.pick(new Intent(Intent.ACTION_OPEN_DOCUMENT).setType("*/*"), uri -> selected[0]++);
            h.call("closeDesktop");
            idle();
            h.activity.onActivityResult(desktop.documents.requestCode, Activity.RESULT_OK,
                    new Intent().setData(Uri.parse("content://documents/late")));
            assertEquals(0, selected[0]); assertFalse(desktop.isShowing()); assertFalse(desktop.documents.waiting());
            connected(h); NativeDesktopDialog next = h.get("desktopDialog");
            next.documents.pick(new Intent(Intent.ACTION_OPEN_DOCUMENT).setType("*/*"), uri -> selected[0]++);
            h.activity.onActivityResult(desktop.documents.requestCode, Activity.RESULT_OK,
                    new Intent().setData(Uri.parse("content://documents/previous-server")));
            assertEquals(0, selected[0]); assertTrue(next.documents.waiting());
            h.activity.onActivityResult(next.documents.requestCode, Activity.RESULT_CANCELED, null);
            assertEquals(1, selected[0]); assertFalse(next.documents.waiting());
        }
    }
}
