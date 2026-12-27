package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.graphics.Rect;
import android.os.Looper;
import android.os.SystemClock;
import android.text.InputType;
import android.view.MotionEvent;
import android.view.View;
import android.view.ViewGroup;
import android.widget.Button;
import android.widget.EditText;
import android.widget.TextView;
import java.io.File;
import java.io.FileOutputStream;
import java.util.List;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;

/** Render the production Activity's MCP approvals; shadow only the Go transport. */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = 35, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivityApprovalTest {
    private JSONObject request() throws Exception {
        return new JSONObject().put("id", "approval-one").put("title", "Computer Use")
                .put("reason", "允许 Computer Use 使用“计算器”吗？").put("detail", "应用：计算器");
    }

    private void show(MainActivityGoalTest.Harness h, JSONObject approval, boolean dark) throws Exception {
        long now = System.currentTimeMillis();
        JSONObject turn = new JSONObject().put("id", "turn-one").put("user_id", "alice").put("backend", "codex")
                .put("status", "running").put("started_at", now - 5000).put("part_start", 0).put("input_end", 1).put("part_end", 1)
                .put("pending_approval", approval).put("approval_waiting", approval == null);
        JSONObject chat = h.chat("chat-one").put("title", "Computer Use 授权").put("project_id", "project-one").put("status", "running")
                .put("turns", new JSONArray().put(turn)).put("transcript", new JSONObject().put("parts", new JSONArray()
                        .put(new JSONObject().put("role", "user").put("kind", "text").put("text", "请用计算器检查一下结果。"))));
        h.set("language", "zh-CN"); h.set("theme", dark ? "dark" : "light");
        h.set("connected", true); h.set("workspaceReady", true); h.set("chat", chat);
        h.call("render");
        Shadows.shadowOf(Looper.getMainLooper()).idle();
        View root = h.get("root");
        for (int i = 0; i < 2; i++) {
            root.measure(View.MeasureSpec.makeMeasureSpec(360, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
            root.layout(0, 0, 360, 800);
            root.getViewTreeObserver().dispatchOnPreDraw();
            Shadows.shadowOf(Looper.getMainLooper()).idle();
        }
    }

    private TextView text(View view, String value) {
        if (view instanceof TextView && value.contentEquals(((TextView) view).getText())) return (TextView) view;
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) {
            TextView found = text(((ViewGroup) view).getChildAt(i), value);
            if (found != null) return found;
        }
        return null;
    }

    private void screenshot(View root, String theme) throws Exception {
        screenshot(root, theme, null);
    }

    private void screenshot(View root, String theme, NativePopover popup) throws Exception {
        File directory = new File(System.getProperty("spool.ui.artifacts"), "mcp-approval");
        assertTrue(directory.isDirectory() || directory.mkdirs());
        Bitmap image = Bitmap.createBitmap(root.getWidth(), root.getHeight(), Bitmap.Config.ARGB_8888);
        Canvas canvas = new Canvas(image);
        root.draw(canvas);
        if (popup != null) {
            NativePopupFrame frame = (NativePopupFrame) popup.panel().getParent();
            int[] origin = new int[2]; root.getLocationOnScreen(origin);
            canvas.save();
            canvas.translate(frame.window.left - origin[0], frame.window.top - origin[1]);
            frame.draw(canvas);
            canvas.restore();
        }
        try (FileOutputStream output = new FileOutputStream(new File(directory, "android-" + theme + ".png"))) {
            assertTrue(image.compress(Bitmap.CompressFormat.PNG, 100, output));
        } finally { image.recycle(); }
    }

    @Test public void backgroundACPApprovalUsesEmptyTurnAndRejectsStaleRequest() throws Exception {
        for (boolean recycler : new boolean[] {false, true}) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, recycler)) {
                show(h, null, false);
                JSONObject chat = h.get("chat"), approval = request();
                chat.put("backend", "acp:antigravity").put("agent_state", new JSONObject().put("pending_approval", approval));
                h.call("renderChat");
                NativeMarkwonHistory history = h.get("markwonHistory");
                if (history != null) NativeMarkwonHistoryTest.await(history);
                View root = h.get("root"); NativeMarkwonHistoryTest.layout(root);
                Button deny = (Button) text(root, "拒绝");
                assertNotNull(deny); assertEquals(0, approvalCount());
                chat.getJSONObject("agent_state").put("pending_approval", new JSONObject().put("id", "new-approval"));
                deny.performClick(); assertEquals(0, approvalCount());
                chat.getJSONObject("agent_state").put("pending_approval", approval);
                deny.performClick();
                JSONObject body = submitApproval(h);
                assertEquals("approval-one", body.getString("id"));
                assertEquals("", body.getString("turn_id")); assertFalse(body.getBoolean("allow"));
                assertEquals(1, approvalCount());
            }
        }
    }

    @Test public void appApprovalRendersAndBothDecisionsUseTheCurrentRequest() throws Exception {
        for (boolean dark : new boolean[] {false, true}) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                show(h, request(), dark);
                View root = h.get("root");
                Button deny = (Button) text(root, "拒绝"), allow = (Button) text(root, "仅允许一次");
                assertNotNull(deny); assertNotNull(allow); assertTrue(deny.isEnabled()); assertTrue(allow.isEnabled());
                assertSame("Approval decisions share one action row", deny.getParent(), allow.getParent());
                assertEquals(deny.getTop() + deny.getHeight() / 2f, allow.getTop() + allow.getHeight() / 2f, .5f);
                assertEquals(12, allow.getLeft() - deny.getRight());
                assertTrue("Deny retains its filled background", deny.getBackground() != null);
                assertNotNull(text(root, "允许 Computer Use 使用“计算器”吗？"));
                screenshot(root, dark ? "dark" : "light");
                assertTrue(deny.performClick());
                assertFalse(deny.isEnabled()); assertFalse(allow.isEnabled());
                JSONObject body = submitApproval(h);
                assertEquals("approval-one", body.getString("id")); assertEquals("turn-one", body.getString("turn_id"));
                assertFalse(body.getBoolean("allow"));
            }
        }
    }

    private void assertFullyVisible(View view) {
        assertNotNull("审核按钮必须存在", view);
        Rect visible = new Rect();
        assertTrue("审核按钮必须位于可见区域", view.getGlobalVisibleRect(visible));
        assertEquals("审核按钮不能被滚动区域裁切", view.getHeight(), visible.height());
        assertEquals(view.getWidth(), visible.width());
    }

    @Test public void longApprovalKeepsVisibleActionsClickableAfterUpdates() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject approval = request().put("detail", "待审核的详细内容\n".repeat(100));
            show(h, approval, false);
            View root = h.get("root"); NativeMarkwonHistory history = h.get("markwonHistory");
            NativeComposerDock dock = h.get("composerDock");
            NativeMarkwonHistoryTest.await(history); NativeMarkwonHistoryTest.layout(root);
            history.scrollBy(0, -400);
            assertEquals(View.VISIBLE, dock.latest.getVisibility());
            history.scrollBy(0, 100000);
            assertEquals(View.GONE, dock.latest.getVisibility());
            for (int i = 0; i < 3; i++) {
                root.requestLayout(); NativeMarkwonHistoryTest.layout(root);
                NativeMarkwonHistoryTest.assertAtBottom(history); assertFullyVisible(text(root, "仅允许一次"));
                h.call("renderChat"); NativeMarkwonHistoryTest.await(history);
                NativeMarkwonHistoryTest.layout(root); assertFullyVisible(text(root, "仅允许一次"));
            }
            approval.put("detail", "更新后的待审核内容\n".repeat(130));
            h.call("renderChat"); NativeMarkwonHistoryTest.await(history); NativeMarkwonHistoryTest.layout(root);
            View allow = text(root, "仅允许一次"); assertNotNull(allow); assertFullyVisible(allow);
            int[] origin = new int[2], position = new int[2];
            root.getLocationOnScreen(origin); allow.getLocationOnScreen(position);
            float x = position[0] - origin[0] + allow.getWidth() / 2f, y = position[1] - origin[1] + allow.getHeight() / 2f;
            long now = SystemClock.uptimeMillis();
            for (int action : new int[] {MotionEvent.ACTION_DOWN, MotionEvent.ACTION_UP}) {
                MotionEvent event = MotionEvent.obtain(now, now + action * 16, action, x, y, 0);
                try { assertTrue(root.dispatchTouchEvent(event)); } finally { event.recycle(); }
                if (action == MotionEvent.ACTION_DOWN) {
                    root.requestLayout(); NativeMarkwonHistoryTest.layout(root);
                    NativeMarkwonHistoryTest.assertAtBottom(history); assertFullyVisible(allow);
                }
            }
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            JSONObject body = submitApproval(h);
            assertEquals("approval-one", body.getString("id")); assertEquals("turn-one", body.getString("turn_id"));
            assertTrue(body.getBoolean("allow"));
            assertEquals("第一次真实点击应只提交一次", 1, approvalCount());
        }
    }

    @Test public void scopedApprovalWaitingDoesNotRenderAnAction() throws Exception {
        for (boolean recycler : new boolean[] {false, true}) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, recycler)) {
                show(h, null, false);
                View root = h.get("root");
                assertNotNull(text(root, "等待本轮发起者回应"));
                assertNull(text(root, "仅允许一次"));
                assertNull(text(root, "拒绝"));
            }
        }
    }

    @Test public void meetingApprovalLocalizesDisclosureButPreservesMeetingTitle() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            String title = "Budget {date}";
            JSONObject approval = request().put("title", "meetings.generateNotes").put("detail", "English fallback")
                    .put("detail_i18n", new JSONArray()
                            .put(new JSONObject().put("key", "meetings.approvalMeeting").put("args", new JSONObject().put("title", title).put("date", "10:00 UTC")))
                            .put(new JSONObject().put("key", "meetings.approvalNotesDisclosure")));
            show(h, approval, false);
            View root = h.get("root");
            String localizedDetail = "会议：Budget {date}（10:00 UTC）\n" + NativeText.translate("meetings.approvalNotesDisclosure", "zh-CN");
            assertNotNull(text(root, "生成纪要和待办"));
            assertNotNull(text(root, localizedDetail));
            assertNull(text(root, "English fallback"));
        }
    }

    private EditText secretInput(View view) {
        if (view instanceof EditText && (((EditText) view).getInputType() & InputType.TYPE_TEXT_VARIATION_PASSWORD) != 0) return (EditText) view;
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) {
            EditText found = secretInput(((ViewGroup) view).getChildAt(i));
            if (found != null) return found;
        }
        return null;
    }

    @Test public void hostAdministrationLocalizesAndSubmitsPrivateCredential() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            String detail = "Home: tailscale_enroll";
            JSONObject approval = request().put("title", "Manage host settings")
                    .put("detail_i18n", new JSONArray().put(new JSONObject().put("key", "Host administration request: {details}")
                            .put("args", new JSONObject().put("details", detail))))
                    .put("fields", new JSONArray().put(new JSONObject().put("name", "auth_key").put("label", "Tailscale Auth Key")
                            .put("type", "string").put("required", true).put("secret", true)));
            show(h, approval, false);
            View root = h.get("root");
            assertNotNull(text(root, "管理主机设置"));
            assertNotNull(text(root, "主机管理请求：\n" + detail));
            EditText input = secretInput(root);
            assertNotNull("主机凭据必须使用密码输入", input);
            input.setText("tskey-private-test");
            assertTrue(text(root, "仅允许一次").performClick());
            JSONObject body = submitApproval(h);
            assertTrue(body.getBoolean("allow"));
            assertEquals("tskey-private-test", body.getJSONObject("content").getString("auth_key"));
        }
    }

    @Test public void privateMultilineInputsPreserveTextAndExplicitEmptyValues() throws Exception {
        for (boolean recycler : new boolean[] {false, true}) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, recycler)) {
                JSONObject approval = request().put("fields", new JSONArray()
                        .put(new JSONObject().put("name", "env").put("label", "Env").put("type", "string").put("required", true).put("secret", true).put("multiline", true))
                        .put(new JSONObject().put("name", "header").put("label", "Header").put("type", "string").put("required", true).put("secret", true))
                        .put(new JSONObject().put("name", "optional").put("label", "Optional").put("type", "string").put("secret", true))
                        .put(new JSONObject().put("name", "cleared").put("label", "Cleared").put("type", "string").put("secret", true).put("multiline", true))
                        .put(new JSONObject().put("name", "default_empty").put("label", "Default empty").put("type", "string").put("default", "")));
                show(h, approval, false);
                View root = h.get("root");
                EditText env = (EditText) description(root, "Env"), cleared = (EditText) description(root, "Cleared");
                assertNotNull(env); assertNotNull(cleared);
                assertTrue((env.getInputType() & InputType.TYPE_TEXT_FLAG_MULTI_LINE) != 0);
                assertFalse(env.isSingleLine());
                assertNotNull("Secrets start masked", env.getTransformationMethod());
                String value = "\nfirst\n\nlast\n";
                env.setText(value); env.setSelection(2, 5);
                assertEquals(value, env.getText().toString());
                assertNotEquals(value, env.getTransformationMethod().getTransformation(env.getText(), env).toString());
                Button toggle = (Button) description(root, "Env: 显示私密值");
                assertNotNull(toggle); assertTrue(toggle.performClick());
                assertNull(env.getTransformationMethod()); assertTrue(toggle.isSelected());
                assertEquals(value, env.getText().toString());
                assertEquals(2, env.getSelectionStart()); assertEquals(5, env.getSelectionEnd());
                assertTrue(toggle.performClick()); assertNotNull(env.getTransformationMethod());
                assertFalse(toggle.isSelected()); assertEquals(value, env.getText().toString());
                assertEquals(2, env.getSelectionStart()); assertEquals(5, env.getSelectionEnd());
                cleared.setText("temporary\nvalue"); cleared.setText("");
                assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
                assertTrue(text(root, "仅允许一次").performClick());
                JSONObject content = submitApproval(h).getJSONObject("content");
                assertEquals(value, content.getString("env"));
                assertEquals("", content.getString("header")); assertEquals("", content.getString("cleared"));
                assertEquals("", content.getString("default_empty")); assertFalse(content.has("optional"));
                assertFalse(toggle.isEnabled());
            }
        }
    }

    @Test public void requiredPrivateStringsMayBeEmptyAndOnlyMinLengthRequiresNonempty() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject approval = request().put("fields", new JSONArray()
                    .put(new JSONObject().put("name", "env").put("label", "Env").put("type", "string").put("required", true).put("secret", true).put("multiline", true))
                    .put(new JSONObject().put("name", "header").put("label", "Header").put("type", "string").put("required", true).put("secret", true)));
            show(h, approval, false);
            assertTrue(text(h.get("root"), "仅允许一次").performClick());
            JSONObject content = submitApproval(h).getJSONObject("content");
            assertEquals("", content.getString("env")); assertEquals("", content.getString("header"));
        }
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject approval = request().put("fields", new JSONArray().put(new JSONObject()
                    .put("name", "token").put("label", "Bearer Token").put("type", "string").put("required", true).put("secret", true).put("min_length", 1)));
            show(h, approval, false);
            View root = h.get("root"); EditText token = (EditText) description(root, "Bearer Token");
            assertNotNull(token);
            View allow = text(root, "仅允许一次"); assertTrue(allow.performClick());
            assertTrue("Rejected input keeps the form available for retry", allow.isEnabled());
            assertNotNull(token.getError());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            token.setText("private-token"); assertTrue(allow.performClick());
            assertEquals("private-token", submitApproval(h).getJSONObject("content").getString("token"));
        }
    }

    @Test public void legacyTaskApprovalPreservesUnknownTitleAndFallsBackToServerDetail() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            // 旧任务审批键已移除，旧服务器的未知标题与 detail 回退仍应正常显示。
            JSONObject approval = request().put("title", "Create and execute").put("detail", "English fallback")
                    .put("detail_i18n", new JSONArray()
                            .put(new JSONObject().put("key", "tasks.approvalProject")
                                    .put("args", new JSONObject().put("name", "\"Project {id}\"").put("id", "project-one")))
                            .put(new JSONObject().put("key", "tasks.approvalReadOnlyReport"))
                            .put(new JSONObject().put("key", "tasks.approvalHumanConfirmation")));
            show(h, approval, false);
            View root = h.get("root");
            assertNotNull(text(root, approval.getString("title")));
            assertNotNull(text(root, approval.getString("detail")));
            assertNull(text(root, "tasks.approvalProject"));
        }
    }

    @Test public void formValuesReachTheNativeApprovalAPI() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject approval = request().put("fields", new JSONArray()
                    .put(new JSONObject().put("name", "confirm").put("label", "Confirm").put("type", "boolean").put("required", true))
                    .put(new JSONObject().put("name", "count").put("label", "Count").put("type", "integer").put("required", true).put("default", 2)));
            show(h, approval, false);
            assertTrue(text(h.get("root"), "仅允许一次").performClick());
            JSONObject body = submitApproval(h);
            assertTrue(body.getBoolean("allow"));
            assertFalse(body.getJSONObject("content").getBoolean("confirm"));
            assertEquals(2, body.getJSONObject("content").getInt("count"));
        }
    }

    private long approvalCount() {
        return MainActivityGoalTest.ShadowClient.calls.stream()
                .filter(call -> call.get(1).equals("/api/chats/chat-one/approvals")).count();
    }

    private JSONObject submitApproval(MainActivityGoalTest.Harness h) throws Exception {
        // 执行调用时已排队的全部任务再计数；轮询续排留到下一轮，避免无限清空队列。
        for (int remaining = h.io.jobs.size(); remaining > 0 && !h.io.jobs.isEmpty(); remaining--) {
            h.io.jobs.remove(0).run();
            Shadows.shadowOf(Looper.getMainLooper()).idle();
        }
        for (List<String> call : MainActivityGoalTest.ShadowClient.calls) {
            if (call.get(1).equals("/api/chats/chat-one/approvals")) return new JSONObject(call.get(2));
        }
        throw new AssertionError("Approval request was not sent");
    }

    @Test public void submitApprovalCountsBothQueuedRequestsWithoutFollowingPolling() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            show(h, request(), false);
            int[] polls = {0};
            Runnable polling = new Runnable() {
                @Override public void run() {
                    assertEquals("本轮不能执行续排的轮询任务", 1, ++polls[0]);
                    h.io.execute(this);
                }
            };
            h.io.execute(polling);
            int queued = h.io.jobs.size();
            assertTrue(text(h.get("root"), "仅允许一次").performClick());
            assertEquals(queued + 1, h.io.jobs.size());
            // 负向控制：重复调度真实审批任务，证明第二次发送不会被关闭时的清理掩盖。
            h.io.execute(h.io.jobs.get(queued));
            assertEquals(0, approvalCount());
            JSONObject body = submitApproval(h);
            assertEquals("approval-one", body.getString("id")); assertEquals("turn-one", body.getString("turn_id"));
            assertTrue(body.getBoolean("allow"));
            assertEquals("两个排队的审批请求都必须计入", 2, approvalCount());
            assertThrows(AssertionError.class, () -> assertEquals("第一次真实点击应只提交一次", 1, approvalCount()));
            assertEquals(1, polls[0]); assertTrue(h.io.jobs.contains(polling));
        }
    }

    @Test public void approvalCheckboxesKeepNativeTouchKeyboardAndAccessibility() throws Exception {
        for (boolean dark : new boolean[] {false, true}) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                JSONObject approval = request().put("fields", new JSONArray()
                        .put(new JSONObject().put("name", "confirm").put("label", "Confirm selection").put("type", "boolean"))
                        .put(new JSONObject().put("name", "features").put("label", "Features").put("type", "array")
                                .put("options", new JSONArray().put(new JSONObject().put("value", "one").put("label", "Feature one")))
                                .put("default", new JSONArray().put("one"))));
                show(h, approval, dark);
                View root = h.get("root"); NativeUi ui = h.get("ui");
                NativeCheckbox confirm = (NativeCheckbox) description(root, "Confirm selection");
                NativeCheckbox option = (NativeCheckbox) text(root, "Feature one");
                assertNotNull(confirm); assertNotNull(option);
                assertTrue(confirm.getHeight() >= ui.dp(48)); assertTrue(option.getHeight() >= ui.dp(48));
                android.view.accessibility.AccessibilityNodeInfo info = confirm.createAccessibilityNodeInfo();
                assertEquals("android.widget.CheckBox", info.getClassName());
                assertTrue(info.isCheckable()); assertFalse(info.isChecked()); assertTrue(info.isEnabled());
                assertEquals("Confirm selection", info.getContentDescription()); info.recycle();

                long now = SystemClock.uptimeMillis();
                for (int action : new int[] {MotionEvent.ACTION_DOWN, MotionEvent.ACTION_UP}) {
                    MotionEvent event = MotionEvent.obtain(now, now + action * 16, action, confirm.getWidth() - 2, confirm.getHeight() - 2, 0);
                    try { assertTrue(confirm.dispatchTouchEvent(event)); } finally { event.recycle(); }
                }
                Shadows.shadowOf(Looper.getMainLooper()).idle(); assertTrue(confirm.isChecked());
                assertTrue(option.isChecked());
                for (int action : new int[] {android.view.KeyEvent.ACTION_DOWN, android.view.KeyEvent.ACTION_UP}) {
                    assertTrue(option.dispatchKeyEvent(new android.view.KeyEvent(action, android.view.KeyEvent.KEYCODE_SPACE)));
                }
                assertFalse(option.isChecked());
                assertTrue(text(root, "仅允许一次").performClick());
                info = confirm.createAccessibilityNodeInfo();
                assertTrue(info.isChecked()); assertFalse(info.isEnabled()); info.recycle();
                JSONObject content = submitApproval(h).getJSONObject("content");
                assertTrue(content.getBoolean("confirm")); assertEquals(0, content.getJSONArray("features").length());
            }
        }
    }

    @Test public void retainedMessagesUseTheCurrentServerTurnForApprovalAfterNativeRenaming() throws Exception {
        for (boolean recycler : new boolean[] {false, true}) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, recycler)) {
                show(h, request(), false);
                View root = h.get("root");
                TextView originalInput = text(root, "请用计算器检查一下结果。"); assertNotNull(originalInput);
                JSONObject previous = h.get("chat");
                previous.getJSONArray("turns").getJSONObject(0).put("native_turn_id", "native-one");
                JSONObject nativeChat = NativeChatState.copy(previous);
                nativeChat.getJSONArray("turns").getJSONObject(0).put("id", "history-one");
                h.set("chat", NativeChatState.reconcile(previous, nativeChat)); h.call("renderChat");
                for (int i = 0; i < 3; i++) {
                    Shadows.shadowOf(Looper.getMainLooper()).idle(); NativeMarkwonHistoryTest.layout(root);
                }
                assertSame("Native renaming keeps the prompt mounted", originalInput, text(root, "请用计算器检查一下结果。"));
                assertTrue(text(root, "仅允许一次").performClick());
                JSONObject body = submitApproval(h);
                assertEquals("approval-one", body.getString("id")); assertEquals("history-one", body.getString("turn_id"));
            }
        }
    }

    @Test public void dynamicSelectionOnlySubmitsWhenConfirmIsPressed() throws Exception {
        for (boolean dark : new boolean[] {false, true}) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                JSONObject approval = request().put("decisions", new JSONArray()
                        .put(NativeApprovalActions.choice("deny", "Deny", "deny"))
                        .put(NativeApprovalActions.choice("allow", "Allow once", "approve"))
                        .put(NativeApprovalActions.choice("session", "Allow for this session", "approve")));
                show(h, approval, dark);
                View root = h.get("root");
                View dropdown = description(root, "选择审批选项");
                assertNotNull(dropdown); assertNotNull(text(root, "拒绝"));
                assertTrue(dropdown.performClick());
                Shadows.shadowOf(Looper.getMainLooper()).idle();
                NativePopover popup = approvalMenu(dropdown);
                assertNotNull(popup);
                assertTrue(popup.isShowing());
                assertEquals("仅允许一次", popup.content.getChildAt(0).getContentDescription());
                assertEquals("本会话内允许", popup.content.getChildAt(1).getContentDescription());
                assertTrue(popup.content.getChildAt(1).performClick());
                Shadows.shadowOf(Looper.getMainLooper()).idle();
                assertTrue("Choosing a menu option sends no API request", MainActivityGoalTest.ShadowClient.calls.isEmpty());
                View confirm = text(root, "本会话内允许"); assertNotNull(confirm);
                assertNotNull(text(root, "拒绝"));
                root.measure(View.MeasureSpec.makeMeasureSpec(360, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
                root.layout(0, 0, 360, 800); root.getViewTreeObserver().dispatchOnPreDraw();
                screenshot(root, dark ? "split-dark" : "split-light");
                assertTrue(confirm.performClick());
                JSONObject body = submitApproval(h);
                assertEquals("session", body.getString("decision")); assertTrue(body.getBoolean("allow"));
            }
        }
    }

    @Test public void humanReviewRequiresChoosingAllowOnceBeforeSubmitting() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject approval = request().put("default_to_no", true).put("decisions", new JSONArray()
                    .put(NativeApprovalActions.choice("deny", "Deny", "deny"))
                    .put(NativeApprovalActions.choice("cancel", "Deny and stop", "cancel"))
                    .put(NativeApprovalActions.choice("allow", "Allow once", "approve")));
            show(h, approval, false);
            View root = h.get("root");
            assertNotNull(text(root, "拒绝"));
            assertNotNull(text(root, "拒绝并停止"));
            assertNull(text(root, "仅允许一次"));
            View dropdown = description(root, "选择审批选项"); assertNotNull(dropdown);
            assertTrue(dropdown.performClick());
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            NativePopover popup = approvalMenu(dropdown);
            assertNotNull(popup);
            View allow = description(popup.content, "仅允许一次");
            assertNotNull(allow);
            assertTrue(allow.performClick());
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            assertTrue(text(root, "仅允许一次").performClick());
            JSONObject body = submitApproval(h);
            assertEquals("allow", body.getString("decision"));
            assertTrue(body.getBoolean("allow"));
            assertEquals(0, body.getJSONObject("content").length());
        }
    }

    @Test public void computerUseDropdownShowsClickableChoicesInsideTheViewport() throws Exception {
        for (boolean dark : new boolean[] {false, true}) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                JSONObject approval = request().put("decisions", new JSONArray()
                        .put(NativeApprovalActions.choice("deny", "Deny", "deny"))
                        .put(NativeApprovalActions.choice("cancel", "Cancel request", "cancel"))
                        .put(NativeApprovalActions.choice("allow", "Allow once", "approve")));
                show(h, approval, dark);
                View root = h.get("root");
                View dropdown = description(root, "选择审批选项"); assertNotNull(dropdown);
                assertTrue(dropdown.performClick());
                Shadows.shadowOf(Looper.getMainLooper()).idle();
                NativeUi ui = h.get("ui");
                NativePopover popup = approvalMenu(dropdown);
                assertNotNull(popup); assertTrue(popup.isShowing());
                assertEquals(2, popup.content.getChildCount());
                assertEquals("取消请求", popup.content.getChildAt(0).getContentDescription());
                assertEquals("仅允许一次", popup.content.getChildAt(1).getContentDescription());
                NativePopupFrame frame = (NativePopupFrame) popup.panel().getParent();
                assertEquals("Approval menu uses the same readable width as Web", ui.dp(300), frame.panel.width());
                Rect bounds = new Rect(frame.panel); bounds.offset(frame.window.left, frame.window.top);
                assertTrue(new Rect(0, 0, 360, 800).contains(bounds));
                View row = popup.content.getChildAt(0);
                Rect visible = new Rect(); assertTrue(row.getGlobalVisibleRect(visible));
                assertEquals(row.getWidth(), visible.width()); assertEquals(row.getHeight(), visible.height());
                screenshot(root, dark ? "dropdown-dark" : "dropdown-light", popup);
                assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());

                // Dispatch a touch through the PopupWindow rather than invoking
                // an off-screen row's click callback directly.
                View decor = frame.getRootView();
                int[] origin = new int[2], position = new int[2];
                decor.getLocationOnScreen(origin); row.getLocationOnScreen(position);
                float x = position[0] - origin[0] + row.getWidth() / 2f;
                float y = position[1] - origin[1] + row.getHeight() / 2f;
                long now = SystemClock.uptimeMillis();
                for (int action : new int[] {MotionEvent.ACTION_DOWN, MotionEvent.ACTION_UP}) {
                    MotionEvent event = MotionEvent.obtain(now, now + action * 16, action, x, y, 0);
                    try { assertTrue("Popup touch action " + action, decor.dispatchTouchEvent(event)); } finally { event.recycle(); }
                }
                Shadows.shadowOf(Looper.getMainLooper()).idle();
                assertFalse(popup.isShowing());
                assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
                assertNotNull(text(root, "拒绝"));
                assertTrue(text(root, "取消请求").performClick());
                JSONObject body = submitApproval(h);
                assertEquals("cancel", body.getString("decision")); assertFalse(body.getBoolean("allow"));
            }
        }
    }

    @Test public void oneConfirmOptionDoesNotRenderDropdownAndQuestionsPreserveTypes() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            JSONObject approval = request().put("kind", "input").put("decisions", new JSONArray()
                    .put(NativeApprovalActions.choice("deny", "Cancel request", "cancel"))
                    .put(NativeApprovalActions.choice("allow", "Send answers", "submit")))
                    .put("fields", new JSONArray().put(new JSONObject().put("name", "token").put("label", "Token").put("type", "string").put("secret", true).put("default", "secret"))
                    .put(new JSONObject().put("name", "features").put("label", "Features").put("type", "array").put("options", new JSONArray().put(new JSONObject().put("value", "A").put("label", "A"))).put("default", new JSONArray().put("A"))));
            show(h, approval, false);
            View root = h.get("root");
            assertNull(description(root, "选择审批选项"));
            assertTrue(text(root, "提交回答").performClick());
            JSONObject body = submitApproval(h);
            assertEquals("secret", body.getJSONObject("content").getString("token"));
            assertEquals("A", body.getJSONObject("content").getJSONArray("features").getString(0));
        }
    }

    private NativePopover approvalMenu(View dropdown) {
        View owner = dropdown;
        while (owner != null && !(owner instanceof NativeApprovalActions))
            owner = owner.getParent() instanceof View ? (View) owner.getParent() : null;
        assertNotNull("Approval dropdown belongs to NativeApprovalActions", owner);
        return org.robolectric.util.ReflectionHelpers.getField(owner, "menu");
    }

    private View description(View view, String value) {
        if (value.equals(view.getContentDescription() == null ? null : view.getContentDescription().toString())) return view;
        if (view instanceof ViewGroup) for (int i=0; i<((ViewGroup)view).getChildCount(); i++) {
            View found=description(((ViewGroup)view).getChildAt(i), value); if (found!=null) return found;
        }
        return null;
    }

    @Test public void legacyApprovalAuditRecordsRenderBelowTheReplyAndUpdateWithTheSameTurn() throws Exception {
        for (boolean dark : new boolean[] {false, true}) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
                h.set("user", new JSONObject().put("id", "alice").put("nickname", "Alex"));
                show(h, request(), dark);
                JSONObject chat = h.get("chat"), turn = chat.getJSONArray("turns").getJSONObject(0);
                turn.remove("pending_approval");
                turn.put("actions", new JSONArray().put(new JSONObject().put("id", "approve-one").put("user_id", "alice").put("kind", "approve")
                        .put("summary", "Computer Use · 允许使用 Magpie").put("created_at", System.currentTimeMillis())));
                h.call("renderChat");
                Shadows.shadowOf(Looper.getMainLooper()).idle();
                View root = h.get("root");
                assertNotNull("Live actions bind even when only audit metadata changes", auditText(root, "Alex 批准了操作 · Computer Use · 允许使用 Magpie"));
                turn.put("status", "completed").put("finished_at", System.currentTimeMillis()).put("part_end", 2);
                chat.put("status", "completed");
                chat.getJSONObject("transcript").getJSONArray("parts").put(new JSONObject().put("role", "assistant").put("kind", "text")
                        .put("phase", "final_answer").put("text", "已打开 Magpie，并检查了供应商设置。"));
                turn.getJSONArray("actions").put(new JSONObject().put("id", "deny-one").put("user_id", "alice").put("kind", "deny")
                        .put("summary", "命令执行 · git push origin dev").put("created_at", System.currentTimeMillis()));
                h.call("renderChat");
                root.measure(View.MeasureSpec.makeMeasureSpec(360, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
                root.layout(0, 0, 360, 800); root.getViewTreeObserver().dispatchOnPreDraw();
                TextView approved = auditText(root, "Alex 批准了操作 · Computer Use · 允许使用 Magpie");
                assertNotNull(approved);
                assertTrue("Decision time follows the summary", approved.getText().toString().matches(".*Magpie  [0-9]{2}:[0-9]{2}"));
                assertNotNull(auditText(root, "Alex 拒绝了操作 · 命令执行 · git push origin dev"));
                screenshot(root, dark ? "audit-dark" : "audit-light");
                NativeMessage reply = reply(root);
                assertNotNull(reply);
                assertTrue(reply.indexOfChild(reply.bubble) < reply.indexOfChild(reply.footer));
                assertTrue(reply.getChildAt(reply.indexOfChild(reply.footer) - 1) instanceof NativeTurnActions);
            }
        }
    }

    private NativeMessage reply(View view) {
        if (view instanceof NativeMessage && text(view, "已打开 Magpie，并检查了供应商设置。") != null) return (NativeMessage) view;
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) {
            NativeMessage found = reply(((ViewGroup) view).getChildAt(i)); if (found != null) return found;
        }
        return null;
    }

    private TextView auditText(View view, String prefix) {
        if (view instanceof TextView && ((TextView) view).getText().toString().startsWith(prefix)) return (TextView) view;
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) {
            TextView found = auditText(((ViewGroup) view).getChildAt(i), prefix); if (found != null) return found;
        }
        return null;
    }
}
