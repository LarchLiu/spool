package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.os.Looper;
import android.view.View;
import java.util.List;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;
import org.robolectric.shadows.ShadowToast;

/** Actual title/menu/dialog/API flows; only the gomobile network boundary is replaced. */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivityChatManagementTest {
    private String envelope(int status, JSONObject value) throws Exception {
        return new JSONObject().put("status", status).put("body", value.toString()).toString();
    }

    private void seed(MainActivityGoalTest.Harness h, String backend) throws Exception {
        JSONObject chat = h.get("chat");
        chat.put("title", "Original title").put("project_id", "project-one").put("backend", backend).put("updated_at", 10);
        h.set("chats", new JSONArray().put(NativeChatState.copy(chat)));
        ((NativeNavigation) h.get("navigation")).select("project-one", "chat-one", h.get("projects"), h.get("chats"));
        h.call("render");
    }

    private NativeChatMenu open(MainActivityGoalTest.Harness h, int option) {
        Shadows.shadowOf(Looper.getMainLooper()).idle();
        NativeUi.Header header = h.get("workspaceHeader");
        assertEquals(View.VISIBLE, header.titleChevron.getVisibility());
        assertTrue(header.titleAction.isEnabled());
        assertTrue(header.titleAction.performClick());
        NativeChatMenu menu = h.get("chatMenu");
        Shadows.shadowOf(Looper.getMainLooper()).idle();
        assertTrue(menu.popup.isShowing());
        NativeUi ui = h.get("ui");
        String pin = h.<NativeSidebarState>get("sidebarState").hasPin(h.<String>get("chatID")) ? "Unpin chat" : "Pin chat";
        for (String action : new String[] {"Rename", pin, "Archive", "Delete"}) assertNotNull(menuAction(menu, ui.t(action)));
        if (option >= 0) assertTrue(menuAction(menu, ui.t(new String[] {"Rename", pin, "Archive", "Delete"}[option])).performClick());
        return menu;
    }

    private View menuAction(NativeChatMenu menu, String label) {
        for (int i = 0; i < menu.popup.content.getChildCount(); i++) {
            View action = menu.popup.content.getChildAt(i);
            if (label.contentEquals(action.getContentDescription() == null ? "" : action.getContentDescription())) return action;
        }
        throw new AssertionError("Missing menu action: " + label);
    }

    private int[] backgroundPixels(View view) {
        android.graphics.Bitmap bitmap = android.graphics.Bitmap.createBitmap(view.getWidth(), view.getHeight(), android.graphics.Bitmap.Config.ARGB_8888);
        try {
            view.getBackground().setBounds(0, 0, view.getWidth(), view.getHeight());
            view.getBackground().draw(new android.graphics.Canvas(bitmap));
            int[] pixels = new int[bitmap.getWidth() * bitmap.getHeight()];
            bitmap.getPixels(pixels, 0, bitmap.getWidth(), 0, 0, bitmap.getWidth(), bitmap.getHeight());
            return pixels;
        } finally { bitmap.recycle(); }
    }

    private int[] titlePixels(View title) {
        android.graphics.Bitmap bitmap = android.graphics.Bitmap.createBitmap(title.getWidth(), title.getHeight(), android.graphics.Bitmap.Config.ARGB_8888);
        try {
            title.draw(new android.graphics.Canvas(bitmap));
            int[] pixels = new int[bitmap.getWidth() * bitmap.getHeight()];
            bitmap.getPixels(pixels, 0, bitmap.getWidth(), 0, 0, bitmap.getWidth(), bitmap.getHeight());
            return pixels;
        } finally { bitmap.recycle(); }
    }

    private void transparentTitleBackground(View title) {
        for (int pixel : backgroundPixels(title)) assertEquals("标题背景不能绘制外框或底色", 0, pixel >>> 24);
    }

    private void titleStates(NativeUi.Header header) {
        View title = header.titleAction;
        title.clearFocus(); title.setPressed(false); title.setHovered(false);
        transparentTitleBackground(title);
        int[] restingTitle = titlePixels(header.title);
        assertTrue(title.requestFocusFromTouch()); assertTrue(title.hasFocus());
        assertFalse(title.getDefaultFocusHighlightEnabled());
        transparentTitleBackground(title);
        assertFalse("无外框标题仍有可见的文字焦点提示", java.util.Arrays.equals(restingTitle, titlePixels(header.title)));
        title.clearFocus();
        assertArrayEquals("失去焦点后恢复标题显示", restingTitle, titlePixels(header.title));
        title.setPressed(true);
        int[] pressed = backgroundPixels(title);
        assertTrue("按下标题仍有背景反馈", java.util.Arrays.stream(pressed).anyMatch(pixel -> pixel >>> 24 != 0));
        assertTrue(title.requestFocusFromTouch());
        assertArrayEquals("按下时聚焦不能新增外框", pressed, backgroundPixels(title));
        title.setPressed(false); title.clearFocus(); title.setHovered(true);
        int[] hovered = backgroundPixels(title);
        assertTrue("悬停标题仍有背景反馈", java.util.Arrays.stream(hovered).anyMatch(pixel -> pixel >>> 24 != 0));
        assertTrue(title.requestFocusFromTouch());
        assertArrayEquals("悬停时聚焦不能新增外框", hovered, backgroundPixels(title));
        title.setHovered(false); title.setEnabled(false);
        transparentTitleBackground(title);
        title.setEnabled(true); title.clearFocus();
    }

    @Test public void chatTitleStaysBorderlessThroughFocusAndAppearanceUpdates() throws Exception {
        for (boolean dark : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            NativeAppearancePreferences preferences = h.get("appearancePreferences");
            preferences.update("palette", new JSONObject().put("theme_style", "spool"));
            preferences.update("layout", new JSONObject().put("corner_style", "normal"));
            h.set("theme", dark ? "dark" : "light"); seed(h, "codex");
            NativeUi.Header header = h.get("workspaceHeader");
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals("Original title", header.title.getText().toString());
            assertEquals(View.VISIBLE, header.titleChevron.getVisibility());
            int titleWidth = header.title.getWidth(), titleHeight = header.title.getHeight();
            titleStates(header);
            assertEquals(NativeAppearancePreferences.Update.SAVED, preferences.update("palette", new JSONObject().put("theme_style", "graphite")));
            titleStates(header);
            assertEquals(NativeAppearancePreferences.Update.SAVED, preferences.update("layout", new JSONObject().put("corner_style", "rounded")));
            titleStates(header);
            assertSame(header, h.get("workspaceHeader"));
            assertEquals("Original title", header.title.getText().toString());
            assertEquals(titleWidth, header.title.getWidth()); assertEquals(titleHeight, header.title.getHeight());
            for (View button : new View[] {header.getChildAt(0), header.filesButton, header.newChatButton, header.online}) {
                assertTrue(header.titleAction.requestFocusFromTouch()); assertFalse(button.hasFocus());
                int[] normal = backgroundPixels(button);
                assertTrue(button.requestFocusFromTouch()); assertTrue(button.hasFocus());
                assertFalse("其他顶栏按钮仍绘制键盘焦点提示", java.util.Arrays.equals(normal, backgroundPixels(button)));
                button.clearFocus();
            }
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            assertTrue(h.io.jobs.isEmpty());
        }
    }

    @Test public void standaloneChatTitleKeepsFirstTapAndKeyboardMenuSemanticsWithoutFrame() throws Exception {
        try (var controller = org.robolectric.Robolectric.buildActivity(android.app.Activity.class).setup()) {
            android.app.Activity activity = controller.get(); NativeUi ui = new NativeUi(activity, false, "zh-CN");
            NativeUi.Header header = ui.new Header("测试会话", "测试项目", () -> {}, () -> {}, () -> {});
            int[] clicks = {0}; header.chatOptions(true, true, () -> clicks[0]++);
            activity.setContentView(header);
            header.measure(View.MeasureSpec.makeMeasureSpec(360, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(50, View.MeasureSpec.EXACTLY));
            header.layout(0, 0, 360, 50);
            titleStates(header);
            android.view.accessibility.AccessibilityNodeInfo info = header.titleAction.createAccessibilityNodeInfo();
            assertEquals("android.widget.Button", info.getClassName()); assertTrue(info.isClickable());
            assertEquals(ui.t("Chat options") + ": 测试会话", info.getContentDescription());
            for (int action : new int[] {android.view.MotionEvent.ACTION_DOWN, android.view.MotionEvent.ACTION_UP}) {
                android.view.MotionEvent event = android.view.MotionEvent.obtain(0, 10, action, 10, 10, 0);
                try { assertTrue(header.titleAction.dispatchTouchEvent(event)); } finally { event.recycle(); }
            }
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals("第一次点击即打开菜单", 1, clicks[0]); assertTrue(header.titleAction.hasFocus());
            transparentTitleBackground(header.titleAction);
            for (int action : new int[] {android.view.KeyEvent.ACTION_DOWN, android.view.KeyEvent.ACTION_UP})
                assertTrue(header.titleAction.dispatchKeyEvent(new android.view.KeyEvent(action, android.view.KeyEvent.KEYCODE_SPACE)));
            assertEquals(2, clicks[0]); transparentTitleBackground(header.titleAction);
            header.chatOptions(false, true, () -> clicks[0]++);
            assertFalse(header.titleAction.isFocusable()); assertFalse(header.titleAction.isClickable());
            assertEquals(View.GONE, header.titleChevron.getVisibility()); assertEquals("测试会话", header.title.getText().toString());
        }
    }

    @Test public void acpPrepareRemainsExplicitWithoutTechnicalClearActions() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, "acp:antigravity"); h.set("backend", "acp:antigravity");
            h.set("agents", new JSONArray("[{backend:'acp:antigravity',enabled:true,installed:true,capabilities:{}}]"));
            JSONObject chat = h.get("chat"); chat.put("can_edit", true).put("agent_state", new JSONObject("{status:'ready',connected:false,capabilities:{config:true},config_options:[]}"));
            h.call("updateComposer"); h.composer().input.setText("Keep this message");
            assertEquals(View.VISIBLE, h.<View>get("permissionButton").getVisibility());
            assertTrue(h.<NativeUi.Header>get("workspaceHeader").titleAction.performClick());
            NativeChatMenu menu = h.get("chatMenu"); View prepare = null, clear = null;
            for (int i = 0; i < menu.popup.content.getChildCount(); i++) {
                View item = menu.popup.content.getChildAt(i);
                if ("Prepare agent".contentEquals(item.getContentDescription() == null ? "" : item.getContentDescription())) prepare = item;
                if ("Clear saved agent settings".contentEquals(item.getContentDescription() == null ? "" : item.getContentDescription())) clear = item;
                assertNotEquals("Connect to Spool", item.getContentDescription()); assertNotEquals("Connection management", item.getContentDescription());
            }
            assertNotNull(prepare); assertNull(clear); assertTrue(prepare.isEnabled());
            java.util.ArrayList<View> explanation = new java.util.ArrayList<>();
            prepare.findViewsWithText(explanation, "Prepare creates or resumes an agent session.", View.FIND_VIEWS_WITH_TEXT); assertFalse(explanation.isEmpty());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty()); assertTrue(h.io.jobs.isEmpty());
            prepare.performClick(); MainActivityGoalTest.ShadowClient.response = envelope(200, new JSONObject("{status:'ready',connected:true,capabilities:{config:true},config_options:[]}")); h.io.run();
            List<String> request = MainActivityGoalTest.ShadowClient.calls.get(0);
            assertEquals("/api/chats/chat-one/agent", request.get(1)); assertEquals(0, new JSONObject(request.get(2)).length());
            assertEquals("Keep this message", h.composer().input.getText().toString()); assertEquals("chat-one", h.<String>get("chatID"));
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/agent/config")));
            chat.put("can_edit", false); h.call("updateComposer"); h.<NativeUi.Header>get("workspaceHeader").titleAction.performClick();
            menu = h.get("chatMenu");
            for (int i = 0; i < menu.popup.content.getChildCount(); i++) {
                assertNotEquals("Prepare agent", menu.popup.content.getChildAt(i).getContentDescription());
                assertNotEquals("Clear saved agent settings", menu.popup.content.getChildAt(i).getContentDescription());
            }
        }
    }

    @Test public void explicitPreparePreservesPendingAdoptionUntilSchemaIsNegotiated() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, "acp:antigravity"); h.set("backend", "acp:antigravity");
            h.set("agents", new JSONArray("[{backend:'acp:antigravity',enabled:true,installed:true,capabilities:{}}]"));
            h.<JSONObject>get("chat").put("can_edit", true).put("agent_state", new JSONObject("{status:'failed',connected:false,capabilities:{config:true},config_options:[]}"));
            NativeAgentConfigController controller = h.get("agentConfig");
            Object draft = org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "draft");
            NativeAgentConfigController.DraftChoices store = org.robolectric.util.ReflectionHelpers.getField(draft, "agentConfig");
            store.adopt(controller.draftScope(), controller.draftScope(), new JSONObject("{flag:false}"));
            h.composer().input.setText("Keep pending caption"); h.call("updateComposer"); assertTrue(controller.pending());
            h.<NativeUi.Header>get("workspaceHeader").titleAction.performClick(); NativeChatMenu menu = h.get("chatMenu");
            View prepare = null;
            for (int i = 0; i < menu.popup.content.getChildCount(); i++) {
                View row = menu.popup.content.getChildAt(i);
                assertNotEquals("Clear saved agent settings", row.getContentDescription());
                if ("Prepare agent".contentEquals(row.getContentDescription() == null ? "" : row.getContentDescription())) prepare = row;
            }
            assertNotNull(prepare); assertTrue(prepare.isEnabled()); prepare.performClick();
            // 未解析的采用草稿不能通过显式准备绕过，与 Web 的 selectionPending 保护一致。
            assertTrue(controller.pending()); assertTrue(h.io.jobs.isEmpty());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            assertEquals("Keep pending caption", h.composer().input.getText().toString());
            JSONObject negotiated = new JSONObject("{status:'ready',connected:true,capabilities:{config:false},config_options:[]}");
            h.<JSONObject>get("chat").put("agent_state", negotiated); h.call("updateComposer");
            assertFalse(controller.pending()); assertEquals(0, controller.choices().length());
            h.<NativeUi.Header>get("workspaceHeader").titleAction.performClick(); menu = h.get("chatMenu");
            prepare = null;
            for (int i = 0; i < menu.popup.content.getChildCount(); i++) {
                View row = menu.popup.content.getChildAt(i);
                if ("Prepare agent".contentEquals(row.getContentDescription() == null ? "" : row.getContentDescription())) prepare = row;
            }
            assertNotNull(prepare); assertTrue(prepare.isEnabled()); prepare.performClick();
            MainActivityGoalTest.ShadowClient.response = envelope(200, negotiated); h.io.run();
            assertFalse(controller.pending()); assertEquals(0, controller.choices().length());
            assertEquals("Keep pending caption", h.composer().input.getText().toString());
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size()); assertEquals("/api/chats/chat-one/agent", MainActivityGoalTest.ShadowClient.calls.get(0).get(1));
            assertEquals(0, new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(0).get(2)).length());
        }
    }

    @Test public void acpLocalDeleteUsesChatGrantRatherThanNativeAgentDelete() throws Exception {
        for (boolean granted : new boolean[] {false, true}) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                seed(h, "acp:antigravity");
                JSONObject chat = h.get("chat");
                chat.put("can_delete", granted).put("can_edit", true).put("can_control", true)
                        .put("agent_state", new JSONObject().put("capabilities", new JSONObject().put("delete", false)));
                h.call("updateComposer");
                NativeUi.Header header = h.get("workspaceHeader");
                assertTrue(header.titleAction.performClick());
                NativeChatMenu menu = h.get("chatMenu");
                NativeUi ui = h.get("ui");
                boolean delete = false;
                for (int i = 0; i < menu.popup.content.getChildCount(); i++) {
                    CharSequence label = menu.popup.content.getChildAt(i).getContentDescription();
                    assertNotEquals(ui.t("Rename"), label); assertNotEquals(ui.t("Archive"), label);
                    if (ui.t("Delete").contentEquals(label == null ? "" : label)) delete = true;
                }
                assertEquals(granted, delete);
            }
        }
    }

    @Test public void deletingACPAcceptsNavigationWithoutReintroducingTheDeletedChat() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, "acp:antigravity");
            h.<JSONObject>get("chat").put("can_delete", true).put("can_edit", true);
            h.call("updateComposer");
            assertTrue(h.<NativeUi.Header>get("workspaceHeader").titleAction.performClick());
            NativeChatMenu menu = h.get("chatMenu");
            NativeUi ui = h.get("ui");
            View delete = null;
            for (int i = 0; i < menu.popup.content.getChildCount(); i++) {
                View option = menu.popup.content.getChildAt(i);
                if (ui.t("Delete").contentEquals(option.getContentDescription() == null ? "" : option.getContentDescription())) delete = option;
            }
            assertNotNull(delete); delete.performClick(); assertTrue(h.io.jobs.isEmpty());
            menu.dialog.submit.performClick();
            JSONObject result = navigation(h, new JSONArray());
            MainActivityGoalTest.ShadowClient.response = envelope(200, result); h.io.run();
            assertEquals("/api/chats/chat-one/delete", MainActivityGoalTest.ShadowClient.calls.get(0).get(1));
            assertEquals("", h.<String>get("chatID")); assertNull(h.get("chat"));
            assertEquals("project-one", h.<String>get("projectID")); assertEquals(0, h.<JSONArray>get("chats").length());
            assertFalse(menu.dialog.isShowing());
            org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "acceptNavigation",
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(JSONObject.class, result));
            assertEquals("", h.<String>get("chatID")); assertEquals(0, h.<JSONArray>get("chats").length());
        }
    }

    @Test public void projectHeadingCreatesASameProjectDraftAndRespectsCreatePermission() throws Exception {
        for (boolean markwon : new boolean[] {false, true}) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, markwon)) {
                seed(h, "codex");
                ServerProfiles.Server server = h.<ServerProfiles>get("serverProfiles").active();
                org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "rememberServerName",
                        org.robolectric.util.ReflectionHelpers.ClassParameter.from(ServerProfiles.Server.class, server),
                        org.robolectric.util.ReflectionHelpers.ClassParameter.from(JSONObject.class, new JSONObject().put("server_name", "Office")));
                NativeUi.Header header = h.get("workspaceHeader");
                assertEquals("Project · Office", header.subtitle.getText().toString());
                assertEquals(View.VISIBLE, header.newChatButton.getVisibility());
                assertEquals("New chat in Project", header.newChatButton.getContentDescription());
                assertTrue(header.newChatButton.isEnabled());
                h.set("busy", true); h.call("updateComposer");
                assertFalse(header.newChatButton.isEnabled());
                h.set("busy", false);
                h.<JSONArray>get("projects").getJSONObject(0).put("can_create", false);
                h.call("updateComposer");
                assertFalse(header.newChatButton.isEnabled());
                h.<JSONArray>get("projects").getJSONObject(0).put("can_create", true);
                h.call("updateComposer");
                int requests = MainActivityGoalTest.ShadowClient.calls.size();
                assertTrue(header.newChatButton.performClick());
                assertEquals("project-one", h.<String>get("projectID"));
                assertEquals("", h.<String>get("chatID"));
                assertNull(h.get("chat"));
                NativeUi.Header draft = h.get("workspaceHeader");
                assertEquals("New chat", draft.title.getText().toString());
                assertEquals("Project · Office", draft.subtitle.getText().toString());
                assertEquals("Draft creation does not persist a chat before sending", requests, MainActivityGoalTest.ShadowClient.calls.size());
                assertEquals("Project", org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "projectName"));
            }
        }
    }

    private void snapshot(View view, String name) throws Exception {
        java.io.File directory = new java.io.File(System.getProperty("spool.ui.artifacts"), "chat-management");
        assertTrue(directory.isDirectory() || directory.mkdirs());
        android.graphics.Bitmap image = android.graphics.Bitmap.createBitmap(view.getWidth(), view.getHeight(), android.graphics.Bitmap.Config.ARGB_8888);
        view.draw(new android.graphics.Canvas(image));
        try (java.io.FileOutputStream output = new java.io.FileOutputStream(new java.io.File(directory, name + ".png"))) {
            assertTrue(image.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, output));
        } finally { image.recycle(); }
    }

    private void snapshotOpenMenu(MainActivityGoalTest.Harness h, NativeChatMenu menu, String name) throws Exception {
        View page = h.activity.getWindow().getDecorView();
        NativePopupFrame popup = org.robolectric.util.ReflectionHelpers.getField(menu.popup, "frame");
        int[] origin = new int[2]; page.getLocationOnScreen(origin);
        android.graphics.Bitmap image = android.graphics.Bitmap.createBitmap(page.getWidth(), page.getHeight(), android.graphics.Bitmap.Config.ARGB_8888);
        android.graphics.Canvas canvas = new android.graphics.Canvas(image);
        page.draw(canvas);
        canvas.save();
        canvas.translate(popup.window.left - origin[0], popup.window.top - origin[1]);
        popup.draw(canvas);
        canvas.restore();
        java.io.File directory = new java.io.File(System.getProperty("spool.ui.artifacts"), "chat-management");
        assertTrue(directory.isDirectory() || directory.mkdirs());
        try (java.io.FileOutputStream output = new java.io.FileOutputStream(new java.io.File(directory, name + ".png"))) {
            assertTrue(image.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, output));
        } finally { image.recycle(); }
    }

    private JSONObject navigation(MainActivityGoalTest.Harness h, JSONArray chats) throws Exception {
        return new JSONObject().put("projects", h.<JSONArray>get("projects")).put("chats", chats);
    }

    private JSONObject sidebar(long revision, boolean pinned) throws Exception {
        return new JSONObject().put("revision", revision).put("pinned", pinned ? new JSONArray().put("chat-one") : new JSONArray());
    }

    private void sidebarReply(MainActivityGoalTest.Harness h, JSONObject snapshot) throws Exception {
        assertEquals(1, h.io.jobs.size());
        MainActivityGoalTest.ShadowClient.response = envelope(200, snapshot); h.io.run();
        List<String> request = MainActivityGoalTest.ShadowClient.calls.get(MainActivityGoalTest.ShadowClient.calls.size() - 1);
        assertEquals(List.of("POST", "/api/sidebar-preferences"), request.subList(0, 2));
        assertEquals("test-csrf", request.get(3));
    }

    private void acceptSidebar(MainActivityGoalTest.Harness h, JSONObject snapshot) throws Exception {
        org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "acceptNavigation",
                org.robolectric.util.ReflectionHelpers.ClassParameter.from(JSONObject.class, navigation(h, h.get("chats")).put("sidebar", snapshot)));
    }

    private NativeChatMenu longPress(MainActivityGoalTest.Harness h, String prefix) throws Exception {
        int requests = MainActivityGoalTest.ShadowClient.calls.size();
        h.call("openSidebar");
        // Task badges load independently; keep this queue scoped to chat management.
        // Android 11+ checks wireless ADB availability independently of chat actions.
        boolean wirelessAdb = android.os.Build.VERSION.SDK_INT >= 30;
        assertEquals("Only the supported sidebar availability check should be queued", wirelessAdb ? 1 : 0, h.io.jobs.size());
        if (wirelessAdb) {
            MainActivityGoalTest.ShadowClient.response = envelope(200,
                    new JSONObject().put("available", false).put("reason", "disabled"));
            h.io.run();
            assertEquals(List.of("GET", "/api/adb", "", "test-csrf", "en"),
                    MainActivityGoalTest.ShadowClient.calls.get(requests));
        }
        assertEquals(requests + (wirelessAdb ? 1 : 0), MainActivityGoalTest.ShadowClient.calls.size());
        assertTrue(h.io.jobs.isEmpty());
        Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(250));
        View row = h.<NativeSidebar>get("sidebar").findViewWithTag(prefix + ":chat-two");
        assertNotNull(row);
        assertTrue(row.performLongClick());
        Shadows.shadowOf(Looper.getMainLooper()).idle();
        NativeChatMenu menu = h.get("chatMenu");
        assertTrue(menu.popup.isShowing());
        assertEquals("Long press never selects its target", "chat-one", h.<String>get("chatID"));
        return menu;
    }

    @Test public void runningDelegatedChatCanBeDeletedWithoutRenameOrArchiveRights() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, "codex");
            JSONObject child = h.get("chat");
            child.put("origin_kind", "agent_delegation").put("status", "running").put("can_edit", false).put("can_delete", true);
            h.set("chats", new JSONArray());
            h.call("render");
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertTrue(h.<NativeUi.Header>get("workspaceHeader").titleAction.performClick());
            NativeChatMenu menu = h.get("chatMenu");
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertTrue(menu.popup.isShowing());
            assertEquals(3, menu.popup.content.getChildCount());
            assertEquals("Pin chat", menu.popup.content.getChildAt(0).getContentDescription());
            assertEquals("Delete", menu.popup.content.getChildAt(2).getContentDescription());
            menu.popup.content.getChildAt(2).performClick();
            assertTrue(h.io.jobs.isEmpty());
            menu.dialog.submit.performClick();
            MainActivityGoalTest.ShadowClient.response = envelope(200, navigation(h, new JSONArray()));
            h.io.run();
            List<String> request = MainActivityGoalTest.ShadowClient.calls.get(MainActivityGoalTest.ShadowClient.calls.size() - 1);
            assertEquals(List.of("POST", "/api/chats/chat-one/delete"), request.subList(0, 2));
            assertEquals("", h.<String>get("chatID"));
        }
    }

    @Test public void longPressPinsAndRenamesAnUnopenedLocalChatWithoutChangingTheCurrentDraft() throws Exception {
        for (String backend : new String[] {"codex", "claude"}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, backend); acceptSidebar(h, sidebar(1, false));
            JSONObject other = h.chat("chat-two").put("title", "Local conversation").put("project_id", "project-one").put("backend", backend).put("local_session", true);
            h.<JSONArray>get("chats").put(other);
            h.composer().input.setText("Keep this draft");
            NativeChatMenu menu = longPress(h, "recent");
            assertEquals(6, menu.popup.content.getChildCount());
            assertEquals("Rename", menu.popup.content.getChildAt(0).getContentDescription());
            assertEquals("Pin chat", menu.popup.content.getChildAt(1).getContentDescription());
            assertEquals("Fork conversation", menu.popup.content.getChildAt(2).getContentDescription());
            assertFalse(menu.popup.content.getChildAt(3).isFocusable());
            assertEquals("Archive", menu.popup.content.getChildAt(4).getContentDescription());
            assertEquals("Delete", menu.popup.content.getChildAt(5).getContentDescription());
            int requests = MainActivityGoalTest.ShadowClient.calls.size();
            menu.popup.content.getChildAt(1).performClick();
            assertTrue(h.<NativeSidebarState>get("sidebarState").pinned.contains("chat-two"));
            sidebarReply(h, new JSONObject().put("revision", 2).put("pinned", new JSONArray().put("chat-two")));
            assertEquals(requests + 1, MainActivityGoalTest.ShadowClient.calls.size());
            assertEquals("chat-two", new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(requests).get(2)).getString("chat_id"));
            menu = longPress(h, "pinned");
            requests = MainActivityGoalTest.ShadowClient.calls.size();
            assertEquals("Unpin chat", menu.popup.content.getChildAt(1).getContentDescription());
            menu.popup.content.getChildAt(0).performClick();
            assertEquals("Local conversation", menu.dialog.name.getText().toString());
            menu.dialog.name.setText("Renamed local conversation"); menu.dialog.submit.performClick();
            MainActivityGoalTest.ShadowClient.response = envelope(200, NativeChatState.copy(other).put("title", "Renamed local conversation"));
            h.io.run();
            assertEquals(requests + 1, MainActivityGoalTest.ShadowClient.calls.size());
            assertEquals("/api/chats/chat-two/rename", MainActivityGoalTest.ShadowClient.calls.get(requests).get(1));
            assertEquals("Renamed local conversation", h.<JSONArray>get("chats").getJSONObject(1).getString("title"));
            assertEquals("Original title", h.<NativeUi.Header>get("workspaceHeader").title.getText().toString());
            assertEquals("chat-one", h.<String>get("chatID"));
            assertEquals("Keep this draft", h.composer().input.getText().toString());
        }
    }

    @Test public void inactiveNativePinCanBeRemovedFromTheNormalChatMenus() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, "codex");
            h.<JSONArray>get("chats").put(h.chat("chat-two").put("title", "Native conversation").put("project_id", "project-one").put("backend", "codex"));
            acceptSidebar(h, sidebar(1, false));
            NativeChatMenu menu = open(h, -1);
            assertEquals("Pin chat", menu.popup.content.getChildAt(1).getContentDescription());
            acceptSidebar(h, sidebar(2, false).put("inactive_native_pins", new JSONArray(List.of("chat-one", "chat-two"))));
            assertFalse("The open menu may not keep its old Pin action", menu.popup.isShowing());
            menu = open(h, -1);
            assertEquals("Unpin chat", menu.popup.content.getChildAt(1).getContentDescription());
            menu.dismiss();
            NativeChatMenu row = longPress(h, "recent");
            assertNull(h.<NativeSidebar>get("sidebar").findViewWithTag("pinned:chat-two"));
            assertEquals("Unpin chat", row.popup.content.getChildAt(1).getContentDescription());
            row.popup.content.getChildAt(1).performClick();
            assertFalse(h.<NativeSidebarState>get("sidebarState").hasPin("chat-two"));
            sidebarReply(h, sidebar(3, false).put("inactive_native_pins", new JSONArray(List.of("chat-one"))));
            List<String> request = MainActivityGoalTest.ShadowClient.calls.get(MainActivityGoalTest.ShadowClient.calls.size() - 1);
            JSONObject change = new JSONObject(request.get(2));
            assertEquals("chat-two", change.getString("chat_id"));
            assertFalse(change.getBoolean("pinned"));
            assertEquals("chat-one", h.<String>get("chatID"));
            row = longPress(h, "recent");
            assertEquals("Pin chat", row.popup.content.getChildAt(1).getContentDescription());
        }
    }

    @Test public void longPressArchiveAndDeleteTargetTheRowAndKeepTheSelectedChat() throws Exception {
        for (String action : new String[] {"archive", "delete"}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, "codex");
            JSONObject current = NativeChatState.copy(h.get("chat"));
            h.<JSONArray>get("chats").put(h.chat("chat-two").put("title", "Other conversation").put("project_id", "project-one"));
            h.composer().input.setText("Keep this draft");
            NativeChatMenu menu = longPress(h, "project");
            int requests = MainActivityGoalTest.ShadowClient.calls.size();
            menuAction(menu, action.equals("archive") ? "Archive" : "Delete").performClick();
            if (action.equals("delete")) {
                assertTrue("Deletion still needs confirmation", h.io.jobs.isEmpty());
                menu.dialog.submit.performClick();
            }
            MainActivityGoalTest.ShadowClient.response = envelope(200, navigation(h, new JSONArray().put(current)));
            h.io.run();
            assertEquals(requests + 1, MainActivityGoalTest.ShadowClient.calls.size());
            assertEquals("/api/chats/chat-two/" + action, MainActivityGoalTest.ShadowClient.calls.get(requests).get(1));
            assertEquals("chat-one", h.<String>get("chatID"));
            assertEquals(1, h.<JSONArray>get("chats").length());
            assertEquals("Keep this draft", h.composer().input.getText().toString());
        }
    }

    @Test public void longPressHonorsReadOnlyRowsAndRevokedManagementPermissions() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, "codex");
            JSONObject other = h.chat("chat-two").put("title", "Other conversation").put("project_id", "project-one").put("can_control", false);
            h.<JSONArray>get("chats").put(other);
            NativeChatMenu menu = longPress(h, "recent");
            assertEquals(1, menu.popup.content.getChildCount());
            assertEquals("Pin chat", menu.popup.content.getChildAt(0).getContentDescription());
            menu.dismiss();
            other.put("can_control", true);
            menu = longPress(h, "recent"); menu.popup.content.getChildAt(0).performClick();
            other.put("can_control", false);
            menu.dialog.name.setText("No longer authorized"); menu.dialog.submit.performClick();
            assertTrue(h.io.jobs.isEmpty());
            assertTrue(menu.dialog.isShowing());
            assertEquals(View.VISIBLE, menu.dialog.error.getVisibility());
        }
    }

    @Test public void renameHasAnEditableTitleValidatesAndUpdatesHeaderAndNavigationForBothAgents() throws Exception {
        for (String backend : new String[] {"codex", "claude"}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, backend);
            NativeChatMenu menu = open(h, 0);
            assertTrue(menu.dialog.isShowing());
            assertTrue(menu.dialog.name.hasFocus());
            assertEquals("Original title", menu.dialog.name.getText().toString());
            menu.dialog.name.setText("  "); menu.dialog.submit.performClick();
            assertNotNull(menu.dialog.name.getError()); assertTrue(h.io.jobs.isEmpty());
            menu.dialog.name.setText("x".repeat(201)); menu.dialog.submit.performClick();
            assertTrue(h.io.jobs.isEmpty());
            menu.dialog.name.setText("  New   title 😀  "); menu.dialog.submit.performClick(); menu.dialog.submit.performClick();
            assertEquals(1, h.io.jobs.size());
            assertFalse(menu.dialog.name.isEnabled()); assertFalse(menu.dialog.cancel.isEnabled());
            MainActivityGoalTest.ShadowClient.response = envelope(200, NativeChatState.copy(h.get("chat")).put("title", "New title 😀"));
            h.io.run();
            List<String> request = MainActivityGoalTest.ShadowClient.calls.get(0);
            assertEquals(List.of("POST", "/api/chats/chat-one/rename"), request.subList(0, 2));
            assertEquals("New title 😀", new JSONObject(request.get(2)).getString("title"));
            assertEquals("test-csrf", request.get(3)); assertEquals("en", request.get(4));
            assertEquals("New title 😀", h.<JSONObject>get("chat").getString("title"));
            assertEquals("New title 😀", h.<JSONArray>get("chats").getJSONObject(0).getString("title"));
            assertEquals("New title 😀", h.<NativeUi.Header>get("workspaceHeader").title.getText().toString());
            assertFalse(menu.dialog.isShowing());
            h.call("renderChat");
            assertEquals("Empty history must retain the renamed title", "New title 😀", h.<NativeUi.Header>get("workspaceHeader").title.getText().toString());
        }
    }

    @Test public void renameErrorsKeepInputForRetryAndCancelNeverSends() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, "claude");
            NativeChatMenu menu = open(h, 0);
            menu.dialog.cancel.performClick(); assertTrue(h.io.jobs.isEmpty());
            menu = open(h, 0); menu.dialog.name.setText("😀".repeat(200)); menu.dialog.submit.performClick();
            MainActivityGoalTest.ShadowClient.response = envelope(409, new JSONObject().put("error", "Send a message before renaming this chat"));
            h.io.run();
            assertEquals(200, new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(0).get(2)).getString("title").codePointCount(0, 400));
            assertTrue(menu.dialog.isShowing()); assertTrue(menu.dialog.submit.isEnabled());
            assertEquals(View.VISIBLE, menu.dialog.error.getVisibility());
            assertEquals("Send a message before renaming this chat", menu.dialog.error.getText().toString());
            assertEquals("Original title", h.<JSONObject>get("chat").getString("title"));
        }
    }

    @Test public void archiveFailureKeepsChatAndSuccessUsesReturnedMembershipForBothAgents() throws Exception {
        for (String backend : new String[] {"codex", "claude"}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, backend);
            MainActivityGoalTest.ShadowClient.response = envelope(409, new JSONObject().put("error", "Wait for the running response before archiving this chat"));
            open(h, 2); assertEquals("chat-one", h.<String>get("chatID"));
            assertFalse(h.<NativeUi.Header>get("workspaceHeader").titleAction.isEnabled());
            h.io.run();
            assertEquals("chat-one", h.<String>get("chatID")); assertEquals(1, h.<JSONArray>get("chats").length());
            assertEquals("Wait for the running response before archiving this chat", ShadowToast.getTextOfLatestToast());
            // A returned item must remain visible; the client never filters it optimistically.
            MainActivityGoalTest.ShadowClient.response = envelope(200, navigation(h, h.get("chats")));
            open(h, 2); h.io.run();
            assertEquals("chat-one", h.<String>get("chatID"));
            MainActivityGoalTest.ShadowClient.response = envelope(200, navigation(h, new JSONArray()));
            open(h, 2); h.io.run();
            assertEquals("", h.<String>get("chatID")); assertNull(h.get("chat"));
            assertEquals(0, h.<JSONArray>get("chats").length());
            assertEquals("/api/chats/chat-one/archive", MainActivityGoalTest.ShadowClient.calls.get(0).get(1));
        }
    }

    @Test public void deletionRequiresConfirmationAndOnlySuccessfulRefreshClearsSelection() throws Exception {
        for (String backend : new String[] {"codex", "claude"}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, backend);
            NativeChatMenu menu = open(h, 3);
            assertTrue(h.io.jobs.isEmpty()); assertTrue(menu.dialog.cancel.hasFocus());
            java.util.ArrayList<View> warnings = new java.util.ArrayList<>();
            menu.dialog.body.findViewsWithText(warnings, "local delegated conversations. It does not delete working files.", View.FIND_VIEWS_WITH_TEXT);
            assertFalse(warnings.isEmpty());
            assertTrue(((android.widget.TextView) warnings.get(0)).getText().toString().contains("Agent call records"));
            menu.dialog.cancel.performClick(); assertTrue(h.io.jobs.isEmpty());
            menu = open(h, 3); menu.dialog.submit.performClick(); menu.dialog.submit.performClick();
            assertFalse(menu.dialog.cancel.isEnabled()); assertEquals(1, h.io.jobs.size());
            MainActivityGoalTest.ShadowClient.response = envelope(502, new JSONObject().put("error", "Could not delete chat"));
            h.io.run();
            assertTrue(menu.dialog.isShowing()); assertEquals("Could not delete chat", menu.dialog.error.getText().toString());
            assertEquals("chat-one", h.<String>get("chatID")); assertEquals(1, h.<JSONArray>get("chats").length());
            MainActivityGoalTest.ShadowClient.response = envelope(200, navigation(h, new JSONArray()));
            menu.dialog.submit.performClick(); h.io.run();
            assertFalse(menu.dialog.isShowing()); assertEquals("", h.<String>get("chatID"));
            assertEquals(0, h.<JSONArray>get("chats").length());
            assertEquals("/api/chats/chat-one/delete", MainActivityGoalTest.ShadowClient.calls.get(0).get(1));
        }
    }

    @Test public void titleMenuPinsReadOnlyChatsAndStaysUnavailableForUnsavedOrLoadingChats() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            assertEquals(View.GONE, h.<NativeUi.Header>get("workspaceHeader").titleChevron.getVisibility());
            assertFalse(h.<NativeUi.Header>get("workspaceHeader").titleAction.isClickable());
        }
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, "codex");
            acceptSidebar(h, sidebar(0, false));
            h.<JSONObject>get("chat").put("can_control", false); h.call("updateComposer");
            assertEquals(View.VISIBLE, h.<NativeUi.Header>get("workspaceHeader").titleChevron.getVisibility());
            h.<NativeUi.Header>get("workspaceHeader").titleAction.performClick();
            NativeChatMenu menu = h.get("chatMenu");
            assertEquals(1, menu.popup.content.getChildCount());
            assertTrue(menu.popup.content.getChildAt(0).performClick());
            assertTrue(h.<NativeSidebarState>get("sidebarState").pinned.contains("chat-one"));
            sidebarReply(h, sidebar(1, true));
            assertTrue(new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(0).get(2)).getBoolean("pinned"));
            h.set("chat", null); h.call("updateComposer");
            assertEquals(View.GONE, h.<NativeUi.Header>get("workspaceHeader").titleChevron.getVisibility());
            assertEquals(1, MainActivityGoalTest.ShadowClient.calls.size());
        }
    }

    @Test public void titleMenuPinAndUnpinUpdateTheSidebarAndRestoreAfterRecreation() throws Exception {
        for (String backend : new String[] {"codex", "claude"}) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                seed(h, backend);
                acceptSidebar(h, sidebar(0, false));
                NativeSidebarState state = h.get("sidebarState");
                state.toggleSection("pinned");
                assertTrue("Section state stays local", h.io.jobs.isEmpty());
                NativeChatMenu menu = open(h, -1);
                View pin = menuAction(menu, "Pin chat"), fork = menuAction(menu, "Fork conversation"), archive = menuAction(menu, "Archive");
                pin.requestFocus();
                pin.dispatchKeyEvent(new android.view.KeyEvent(android.view.KeyEvent.ACTION_DOWN, android.view.KeyEvent.KEYCODE_DPAD_DOWN));
                assertTrue(fork.hasFocus());
                fork.dispatchKeyEvent(new android.view.KeyEvent(android.view.KeyEvent.ACTION_DOWN, android.view.KeyEvent.KEYCODE_DPAD_DOWN));
                assertTrue("Keyboard navigation skips the separator", archive.hasFocus());
                archive.dispatchKeyEvent(new android.view.KeyEvent(android.view.KeyEvent.ACTION_DOWN, android.view.KeyEvent.KEYCODE_DPAD_UP));
                assertTrue(fork.hasFocus());
                fork.dispatchKeyEvent(new android.view.KeyEvent(android.view.KeyEvent.ACTION_DOWN, android.view.KeyEvent.KEYCODE_DPAD_UP));
                assertTrue(pin.hasFocus());
                pin.performClick();
                assertFalse(menu.popup.isShowing()); assertTrue(state.pinned.contains("chat-one"));
                assertFalse(state.collapsed.contains("pinned"));
                sidebarReply(h, sidebar(2, true));
                h.call("openSidebar");
                NativeSidebar sidebar = h.get("sidebar");
                assertNotNull(sidebar.findViewWithTag("pinned:chat-one")); assertNotNull(sidebar.findViewWithTag("recent:chat-one"));
                h.call("closeDrawer");
            }
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                seed(h, backend);
                acceptSidebar(h, sidebar(2, true));
                assertTrue(h.<NativeSidebarState>get("sidebarState").pinned.contains("chat-one"));
                NativeChatMenu menu = open(h, 1);
                assertFalse(menu.popup.isShowing()); assertFalse(h.<NativeSidebarState>get("sidebarState").pinned.contains("chat-one"));
                sidebarReply(h, sidebar(3, false));
                h.call("openSidebar");
                assertNull(h.<NativeSidebar>get("sidebar").findViewWithTag("pinned:chat-one"));
                assertNotNull(h.<NativeSidebar>get("sidebar").findViewWithTag("recent:chat-one"));
                assertFalse(new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(0).get(2)).getBoolean("pinned"));
            }
        }
    }

    @Test public void sidebarPushesKeepLocalSectionsAndPinRepliesStayWithTheirOriginalAccount() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, "codex"); acceptSidebar(h, sidebar(1, false));
            NativeSidebarState state = h.get("sidebarState");
            state.toggleSection("pinned"); state.toggleSection("projects");
            assertTrue(h.io.jobs.isEmpty());
            NativeChatMenu staleMenu = open(h, -1);
            acceptSidebar(h, sidebar(2, true));
            assertFalse("A live pin change dismisses an outdated menu action", staleMenu.popup.isShowing());
            assertTrue(state.pinned.contains("chat-one"));
            assertTrue("A remote pin does not expand this device's section", state.collapsed.contains("pinned"));
            assertTrue(state.collapsed.contains("projects"));
            acceptSidebar(h, sidebar(1, false));
            assertTrue("Delayed fallback cannot erase a remote pin", state.pinned.contains("chat-one"));
            open(h, 1); assertFalse(state.pinned.contains("chat-one"));
            h.set("authEpoch", h.<Integer>get("authEpoch") + 1);
            h.set("user", new JSONObject().put("id", "bob").put("nickname", "Bob"));
            h.call("renderNavigation"); assertTrue(state.pinned.isEmpty()); assertTrue(state.collapsed.isEmpty());
            sidebarReply(h, sidebar(3, false));
            assertTrue("Alice's response cannot change Bob's local sections", state.collapsed.isEmpty());
            NativeSidebarState alice = new NativeSidebarState();
            alice.bindPreferences(h.activity, h.<ServerProfiles>get("serverProfiles").selected, "alice");
            assertFalse(alice.pinned.contains("chat-one")); assertTrue(alice.collapsed.contains("projects"));
        }
    }

    @Test public void signingOutOrSwitchingServersRevokesQueuedRequestsAndPostedReplies() throws Exception {
        for (boolean alreadySent : new boolean[] {false, true}) for (boolean server : new boolean[] {false, true})
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                seed(h, "claude");
                NativeChatMenu menu = open(h, 3); menu.dialog.submit.performClick();
                MainActivityGoalTest.ShadowClient.response = envelope(200, navigation(h, new JSONArray()));
                Runnable request = h.io.jobs.remove(0);
                if (alreadySent) request.run();
                if (server) { h.set("generation", h.<Integer>get("generation") + 1); h.call("clearWorkspace"); }
                else h.call("clearWorkspace");
                h.set("chatID", "new-account-chat"); h.set("chats", new JSONArray().put(h.chat("new-account-chat")));
                if (!alreadySent) request.run();
                Shadows.shadowOf(Looper.getMainLooper()).idle();
                assertEquals(alreadySent ? 1 : 0, MainActivityGoalTest.ShadowClient.calls.size());
                assertEquals("new-account-chat", h.<String>get("chatID"));
                assertEquals(1, h.<JSONArray>get("chats").length());
                assertFalse(menu.dialog.isShowing());
            }
    }

    @Test @Config(sdk = 35) public void narrowConfirmationButtonsRemainVisibleInEveryLanguageAndTheme() throws Exception {
        for (String language : new String[] {"zh-CN", "en", "ja"}) for (boolean dark : new boolean[] {false, true})
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                org.robolectric.RuntimeEnvironment.setQualifiers("w320dp-h640dp-mdpi");
                h.set("language", language); h.set("theme", dark ? "dark" : "light");
                seed(h, "claude");
                h.<JSONObject>get("chat").put("title", "这是一段很长的会话标题，用来验证删除确认弹窗在窄屏下的换行和按钮布局 😀");
                h.call("renderChat");
                NativeChatMenu menu = open(h, -1);
                NativeUi.Header header = h.get("workspaceHeader");
                assertTrue("Title remains visible beside its arrow", header.title.getWidth() > 40);
                assertEquals(13, header.titleChevron.getWidth());
                assertTrue(header.titleChevron.getLeft() >= header.title.getRight());
                assertTrue(header.titleChevron.getRight() <= header.titleAction.getWidth());
                View last = menuAction(menu, h.<NativeUi>get("ui").t("Delete"));
                assertTrue(last.getHeight() >= 48);
                assertTrue("All four menu actions fit without clipping", last.getBottom() <= ((View) menu.popup.content.getParent()).getHeight());
                if (language.equals("zh-CN")) {
                    snapshot(header, "header-320" + (dark ? "-dark" : "-light"));
                    snapshot(menu.popup.content, "menu-320" + (dark ? "-dark" : "-light"));
                    snapshotOpenMenu(h, menu, "dropdown-320" + (dark ? "-dark" : "-light"));
                }
                menuAction(menu, h.<NativeUi>get("ui").t("Delete")).performClick();
                View modal = menu.dialog.modal;
                modal.measure(View.MeasureSpec.makeMeasureSpec(320, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(600, View.MeasureSpec.AT_MOST));
                modal.layout(0, 0, modal.getMeasuredWidth(), modal.getMeasuredHeight());
                for (android.widget.Button button : new android.widget.Button[] {menu.dialog.cancel, menu.dialog.submit}) {
                    assertTrue(button.isShown()); assertTrue(button.getTextSize() >= 12);
                    assertTrue(button.getWidth() >= 80); assertTrue(button.getHeight() >= 48);
                    assertNotNull(button.getLayout());
                    for (int line = 0; line < button.getLayout().getLineCount(); line++) assertEquals(0, button.getLayout().getEllipsisCount(line));
                    android.graphics.Rect bounds = new android.graphics.Rect(); button.getDrawingRect(bounds);
                    menu.dialog.modal.offsetDescendantRectToMyCoords(button, bounds);
                    assertTrue(bounds.left >= 0 && bounds.right <= modal.getWidth());
                    assertTrue(bounds.top >= 0 && bounds.bottom <= modal.getHeight());
                }
                snapshot(menu.dialog.modal.surface, "delete-320-" + language + (dark ? "-dark" : "-light"));
            }
    }

    @Test public void lateResponsesUpdateOnlyTheTargetAndPreserveAnotherChatsDraft() throws Exception {
        for (int option : new int[] {0, 2, 3}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            seed(h, "codex");
            JSONObject other = h.chat("chat-two").put("title", "Other title").put("project_id", "project-one");
            h.<JSONArray>get("chats").put(other);
            NativeChatMenu menu = open(h, option);
            if (option != 2) {
                if (option == 0) menu.dialog.name.setText("Renamed target");
                menu.dialog.submit.performClick();
            }
            JSONObject response = option == 0 ? NativeChatState.copy(h.get("chat")).put("title", "Renamed target")
                    : navigation(h, new JSONArray().put(other));
            h.set("chatID", "chat-two"); h.set("chat", other); h.call("render");
            h.composer().input.setText("Keep this draft");
            MainActivityGoalTest.ShadowClient.response = envelope(200, response); h.io.run();
            assertEquals("chat-two", h.<String>get("chatID"));
            assertEquals("Other title", h.<NativeUi.Header>get("workspaceHeader").title.getText().toString());
            assertEquals("Keep this draft", h.composer().input.getText().toString());
            if (option == 0) assertEquals("Renamed target", h.<JSONArray>get("chats").getJSONObject(0).getString("title"));
        }
    }

    @Test public void deletionOfANewChatAbsentFromPreviousNavigationStillClearsItsSelection() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            MainActivityGoalTest.ShadowClient.response = envelope(200, navigation(h, new JSONArray()));
            NativeChatMenu menu = open(h, 3); menu.dialog.submit.performClick(); h.io.run();
            assertEquals("", h.<String>get("chatID")); assertNull(h.get("chat"));
        }
    }
}
