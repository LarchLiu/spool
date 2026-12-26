package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.graphics.Typeface;
import android.os.Looper;
import android.text.Selection;
import android.text.Spannable;
import android.util.TypedValue;
import android.view.MotionEvent;
import android.view.View;
import android.view.ViewGroup;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.Shadows;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;

/** 正式聊天旧链、文档裁剪和会话导航的可观察连续性，不使用真实偏好或网络。 */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeChatContinuityTest {
    private static final class Scene implements AutoCloseable {
        final ActivityController<Activity> controller;
        final LinearLayout root;
        final NativeUi ui;
        final NativeTypographyRuntime typography = new NativeTypographyRuntime();
        final NativeAppearanceRuntime appearance = new NativeAppearanceRuntime(typography);
        final NativeAppearancePreferences preferences;
        final NativeChatPresentation presentation;
        final int width;
        String size = "normal", theme = "light";
        NativeSidebar sidebar;
        Scene(int width, float fontScale) {
            this.width = width;
            RuntimeEnvironment.setQualifiers("w" + width + "dp-h800dp-mdpi");
            RuntimeEnvironment.setFontScale(fontScale);
            controller = Robolectric.buildActivity(Activity.class).setup();
            ui = new NativeUi(controller.get(), false, "en"); root = ui.column();
            Map<String, String> storage = new HashMap<>();
            preferences = new NativeAppearancePreferences(new NativeAppearancePreferences.Storage() {
                public String read(String group) { return storage.get(group); }
                public boolean save(String group, String value) { storage.put(group, value); return true; }
            });
            refresh(); presentation = new NativeChatPresentation(root, ui, typography, appearance);
        }
        void refresh() {
            appearance.refresh(theme, new NativeTypographyPreferences.Snapshot(size, 0), preferences.snapshot(),
                    NativeAppearanceSystem.Signals.defaults(), root.getResources().getConfiguration(),
                    root.getResources().getDisplayMetrics(), width, "en");
        }
        void reading(String font, String spacing, String width) throws Exception {
            NativeAppearancePreferences.Update result = preferences.update("reading", new JSONObject()
                    .put("reading_font", font).put("reading_spacing", spacing).put("reading_width", width));
            assertTrue(result == NativeAppearancePreferences.Update.SAVED || result == NativeAppearancePreferences.Update.UNCHANGED);
            refresh();
        }
        void attach() { controller.get().setContentView(root); frames(); }
        void frames() {
            for (int i = 0; i < 8; i++) {
                root.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY),
                        View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
                root.layout(0, 0, width, 800); root.getViewTreeObserver().dispatchOnPreDraw();
                Shadows.shadowOf(Looper.getMainLooper()).idle();
            }
        }
        NativeMessage message(String source, boolean mine) {
            NativeMessage message = new NativeMessage(ui, source, mine, "User", 0, false, ignored -> {});
            root.addView(message, new LinearLayout.LayoutParams(-1, -2)); frames(); return message;
        }
        @Override public void close() {
            if (sidebar != null) sidebar.deactivate();
            ui.intelligentUI.reset(); presentation.close(); controller.close(); RuntimeEnvironment.setFontScale(1);
        }
    }
    private static List<TextView> texts(View view) {
        List<TextView> result = new ArrayList<>();
        if (view instanceof TextView) result.add((TextView) view);
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++)
            result.addAll(texts(((ViewGroup) view).getChildAt(i)));
        return result;
    }
    private static TextView containing(View view, String value) {
        return texts(view).stream().filter(text -> text.getText().toString().contains(value)).findFirst().orElseThrow();
    }
    private static int budget(Scene scene, float bodySp, float spacing) {
        // 独立期望取正文角色的已审定数值和平台 SP 转换，不调用生产预算函数。
        return Math.round(TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_SP, bodySp,
                scene.root.getResources().getDisplayMetrics()) * spacing * 8);
    }

    @Test public void wholeRichDocumentUsesBodyBudgetAcrossModesReadingAndSystemFontScale() throws Exception {
        String source = "# First heading\n\n" + ("A body line with **strong** words.\n").repeat(16)
                + "\n- Nested item\n\n```text\nKeep code separate.\n```";
        for (int width : new int[] {360, 1000}) for (float fontScale : new float[] {1, 1.3f}) {
            try (Scene scene = new Scene(width, fontScale)) {
                scene.attach(); NativeMessage message = scene.message(source, true);
                View document = message.content.getChildAt(0); TextView body = containing(document, "A body line");
                Selection.setSelection((Spannable) body.getText(), 1, 6);
                String[] modes = {"small", "normal", "large"}; float[] sizes = {14, 15, 18};
                String[] options = {"compact", "normal", "relaxed"}; float[] spacing = {1.5f, 1.75f, 1.9f};
                for (int mode = 0; mode < modes.length; mode++) for (int option = 0; option < options.length; option++) {
                    scene.size = modes[mode]; scene.reading("serif", options[option], "narrow"); scene.frames();
                    int expected = Math.round(((NativeTextView) body).lineBox * 8);
                    assertEquals("CSS 行框的亚像素量化允许八行累计一像素差", budget(scene, sizes[mode], spacing[option]), expected, 1);
                    assertEquals("完整文档按实际正文行框裁剪，而不是按首个标题字号", expected, message.content.getHeight());
                    assertSame(document, message.content.getChildAt(0)); assertSame(body, containing(document, "A body line"));
                    assertEquals(1, body.getSelectionStart()); assertEquals(6, body.getSelectionEnd());
                    assertSame(message.bubble, message.toggle.getParent());
                    assertTrue(message.toggle.performClick()); scene.frames();
                    assertTrue(message.content.expanded); assertEquals(document.getHeight(), message.content.getHeight());
                    assertTrue(message.content.getHeight() > expected);
                    assertTrue(message.toggle.performClick()); scene.frames();
                    assertFalse(message.content.expanded); assertEquals(expected, message.content.getHeight());
                }
                message.restoreExpanded(true); scene.frames();
                scene.size = "normal"; scene.reading("system", "compact", "wide"); scene.frames();
                assertTrue(message.content.expanded); assertEquals(document.getHeight(), message.content.getHeight());
                assertEquals("Show less", message.toggle.getText().toString());
            }
        }
    }

    @Test public void codeOnlyDocumentRecomputesTheBudgetWithoutRebuildingItsCodeBlock() throws Exception {
        try (Scene scene = new Scene(360, 1)) {
            scene.attach(); NativeMessage message = scene.message("```text\n" + "A code line.\n".repeat(25) + "```", true);
            View document = message.content.getChildAt(0); NativeCodeBlock code = (NativeCodeBlock) ((ViewGroup) document).getChildAt(0);
            assertEquals(budget(scene, 15, 1.75f), message.content.getHeight());
            scene.size = "large"; scene.reading("serif", "relaxed", "wide"); scene.frames();
            assertSame(code, ((ViewGroup) document).getChildAt(0)); assertEquals(budget(scene, 18, 1.9f), message.content.getHeight());
            scene.size = "small"; scene.reading("system", "compact", "narrow"); scene.frames();
            assertSame(code, ((ViewGroup) document).getChildAt(0)); assertEquals(budget(scene, 14, 1.5f), message.content.getHeight());
        }
    }

    @Test public void legacyAssistantUsesChatRolesButSharedWikiEntrypointsKeepTheirOwnMetrics() throws Exception {
        try (Scene scene = new Scene(1000, 1)) {
            scene.attach(); String source = "# Heading\n\nBody **strong** with [link](https://example.invalid).\n\n> Quoted body";
            NativeMessage message = scene.message(source, false); View document = message.content.getChildAt(0);
            TextView body = containing(document, "Body strong"); Selection.setSelection((Spannable) body.getText(), 1, 5);
            View wiki = NativeMarkdown.interactive(scene.ui, "Wiki body", null, false, ignored -> {});
            scene.root.addView(wiki); scene.frames();
            for (String mode : new String[] {"large", "small", "normal"}) {
                scene.size = mode; scene.reading("serif", "relaxed", "narrow"); scene.frames();
                assertSame(document, message.content.getChildAt(0)); assertSame(body, containing(document, "Body strong"));
                assertEquals(NativeTypography.resolve("text.body", mode).fontSizeSp, body.getTextSize(), .01f);
                assertEquals(NativeTypography.resolve("text.heading.lg", mode).fontSizeSp, containing(document, "Heading").getTextSize(), .01f);
                assertEquals(Typeface.create("serif", Typeface.NORMAL), body.getTypeface());
                assertEquals(1, body.getSelectionStart()); assertEquals(5, body.getSelectionEnd());
                assertEquals(document.getHeight(), message.content.getHeight()); assertNull(message.toggle);
                assertEquals(14, containing(wiki, "Wiki body").getTextSize(), .01f);
                assertNotEquals(Typeface.create("serif", Typeface.NORMAL), containing(wiki, "Wiki body").getTypeface());
            }
            scene.theme = "dark"; scene.refresh(); scene.frames();
            assertEquals(new WebPalette(true).text, body.getCurrentTextColor());
            assertEquals(new WebPalette(true).muted, containing(document, "Quoted body").getCurrentTextColor());
        }
    }

    private static NativeSidebar sidebar(Scene scene, List<String> actions, int count) throws Exception {
        NativeSidebarState state = new NativeSidebarState(); state.recentLimit = count; state.chatLimits.put("p", count);
        NativeSidebar sidebar = new NativeSidebar(scene.ui, state, id -> new JSONObject(), () -> {},
                id -> actions.add("open:" + id), id -> {}, () -> {}, () -> {}, () -> {});
        sidebar.chatOptions((value, anchor) -> actions.add("menu:" + value.optString("id")));
        JSONArray chats = new JSONArray(); long now = System.currentTimeMillis();
        for (int i = 0; i < count; i++) chats.put(new JSONObject().put("id", "c" + i).put("project_id", "p")
                .put("title", "Conversation 中文 " + i).put("backend", "codex").put("updated_at", now - 600_000 - i * 1_000L));
        sidebar.bind(new JSONObject().put("id", "account"), new JSONArray().put(new JSONObject().put("id", "p").put("name", "Project")),
                chats, "p", "c0", "codex", false);
        NativeChatLink first = sidebar.chatRows.get(0);
        first.refreshTime(now, java.util.TimeZone.getTimeZone("UTC"));
        assertEquals("10m", first.age.getText().toString());
        java.text.SimpleDateFormat absolute = new java.text.SimpleDateFormat("M/d/yyyy, HH:mm:ss", java.util.Locale.ROOT);
        absolute.setTimeZone(java.util.TimeZone.getTimeZone("UTC"));
        assertEquals(absolute.format(new java.util.Date(now - 600_000)), first.open.getTooltipText().toString());
        scene.sidebar = sidebar; scene.root.addView(sidebar, new LinearLayout.LayoutParams(-1, -1)); return sidebar;
    }

    @Test public void preparedSidebarRowsUseUiAndMetaRolesAndGrowWithoutReplacingHitTargets() throws Exception {
        for (int width : new int[] {360, 1000}) for (float scale : new float[] {1, 1.3f}) try (Scene scene = new Scene(width, scale)) {
            List<String> actions = new ArrayList<>(); NativeSidebar sidebar = sidebar(scene, actions, 3);
            NativeChatLink row = sidebar.chatRows.get(0); View open = row.open; TextView title = row.title, age = row.age;
            assertNotNull(age); scene.size = "large"; scene.refresh(); scene.attach();
            for (String mode : new String[] {"small", "normal", "large"}) {
                scene.size = mode; scene.refresh(); scene.frames();
                float expected = TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_SP, NativeTypography.resolve("text.ui", mode).fontSizeSp,
                        scene.root.getResources().getDisplayMetrics());
                assertEquals(expected, title.getTextSize(), .01f);
                assertEquals(TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_SP, NativeTypography.resolve("text.meta", mode).fontSizeSp,
                        scene.root.getResources().getDisplayMetrics()), age.getTextSize(), .01f);
                assertTrue(row.getHeight() >= title.getHeight() + row.getPaddingTop() + row.getPaddingBottom());
                assertTrue(row.getHeight() >= scene.ui.dp(31)); assertSame(row, sidebar.chatRows.get(0));
                assertSame(open, row.open); assertSame(title, row.title); assertSame(age, row.age);
                assertEquals("tnum", age.getFontFeatureSettings()); assertTrue(open.isLongClickable());
            }
            assertTrue("大字不能被原固定 31dp 行高裁剪", row.getHeight() > scene.ui.dp(31));
            scene.reading("serif", "relaxed", "narrow"); scene.frames();
            assertNotEquals(Typeface.create("serif", Typeface.NORMAL), title.getTypeface());
            assertTrue(open.performLongClick()); assertTrue(open.performClick()); assertEquals(List.of("menu:c0", "open:c0"), actions);
        }
    }

    private static NativeChatLink firstVisible(NativeSidebar sidebar) {
        return sidebar.chatRows.stream().filter(row -> row.getTop() + row.getHeight() > sidebar.scroll.getScrollY()
                && row.getTop() < sidebar.scroll.getScrollY() + sidebar.scroll.getHeight()).findFirst().orElseThrow();
    }
    @Test public void sidebarReflowPreservesItsOwnAnchorAndBottomWhilePaletteKeepsMeasuredText() throws Exception {
        try (Scene scene = new Scene(360, 1)) {
            List<String> actions = new ArrayList<>(); NativeSidebar sidebar = sidebar(scene, actions, 24); scene.attach();
            sidebar.scroll.scrollTo(0, 450); scene.frames(); NativeChatLink anchor = firstVisible(sidebar);
            int offset = anchor.getTop() - sidebar.scroll.getScrollY(); List<NativeChatLink> rows = new ArrayList<>(sidebar.chatRows);
            scene.size = "small"; scene.refresh(); scene.size = "large"; scene.refresh(); scene.frames();
            assertEquals(offset, anchor.getTop() - sidebar.scroll.getScrollY()); assertEquals(rows, sidebar.chatRows);
            android.text.Layout layout = anchor.title.getLayout(); long revision = scene.typography.revision(), widthRevision = scene.typography.layoutRevision();
            scene.theme = "dark"; scene.refresh(); scene.frames();
            assertSame(layout, anchor.title.getLayout()); assertEquals(revision, scene.typography.revision());
            assertEquals(widthRevision, scene.typography.layoutRevision()); assertEquals(new WebPalette(true).text, anchor.title.getCurrentTextColor());
            // 一次滚到底部即可保留末尾行延迟排版后的跟随状态。
            sidebar.scroll.scrollTo(0, sidebar.navigation.getHeight()); scene.frames();
            assertFalse("偏好更新前已在确定的底部", sidebar.scroll.canScrollVertically(1));
            scene.size = "normal"; scene.refresh(); scene.frames(); assertFalse(sidebar.scroll.canScrollVertically(1));
            assertTrue(actions.isEmpty());
        }
    }

    @Test public void sidebarUserGestureCancelsAnOlderLayoutRestoration() throws Exception {
        try (Scene scene = new Scene(360, 1)) {
            NativeSidebar sidebar = sidebar(scene, new ArrayList<>(), 24); scene.attach(); sidebar.scroll.scrollTo(0, 400); scene.frames();
            scene.size = "large"; scene.refresh();
            MotionEvent down = MotionEvent.obtain(0, 0, MotionEvent.ACTION_DOWN, 100, 100, 0);
            MotionEvent cancel = MotionEvent.obtain(0, 1, MotionEvent.ACTION_CANCEL, 100, 100, 0);
            try { sidebar.scroll.dispatchTouchEvent(down); sidebar.scroll.dispatchTouchEvent(cancel); sidebar.scroll.scrollTo(0, 520); }
            finally { down.recycle(); cancel.recycle(); }
            assertEquals("用户意图在布局前已生效", 520, sidebar.scroll.getScrollY());
            scene.frames(); assertEquals("旧排版校正不能覆盖新手势", 520, sidebar.scroll.getScrollY());
        }
    }

    @Test public void sidebarDeferredRowsKeepTheBottomOnTheFirstScrollAfterChangingTextSize() throws Exception {
        try (Scene scene = new Scene(360, 1)) {
            NativeSidebar sidebar = sidebar(scene, new ArrayList<>(), 24); scene.attach();
            NativeChatLink last = sidebar.chatRows.get(sidebar.chatRows.size() - 1);
            scene.size = "large"; scene.refresh(); scene.frames();
            assertEquals("屏外行仍等待实际进入视口", 14, last.title.getTextSize(), .01f);
            int oldHeight = sidebar.navigation.getHeight(); long revision = scene.typography.revision();
            sidebar.scroll.scrollTo(0, oldHeight); scene.frames();
            assertEquals(revision, scene.typography.revision());
            assertEquals(16, last.title.getTextSize(), .01f);
            assertTrue("末尾行延迟排版确实增高了导航", sidebar.navigation.getHeight() > oldHeight);
            assertFalse("第一次滚到底部就应跟随延迟排版后的新底部", sidebar.scroll.canScrollVertically(1));
        }
    }

    @Test public void sidebarNonTouchScrollCancelsRestorationEvenWhenContentHeightAlsoChanges() throws Exception {
        for (String input : new String[] {"wheel", "keyboard", "accessibility"}) try (Scene scene = new Scene(360, 1)) {
            NativeSidebar sidebar = sidebar(scene, new ArrayList<>(), 24); scene.attach();
            sidebar.scroll.scrollTo(0, 400); scene.frames();
            scene.size = "large"; scene.refresh();
            if (input.equals("wheel")) {
                MotionEvent.PointerProperties pointer = new MotionEvent.PointerProperties(); pointer.id = 0;
                pointer.toolType = MotionEvent.TOOL_TYPE_MOUSE;
                MotionEvent.PointerCoords coords = new MotionEvent.PointerCoords(); coords.x = 100; coords.y = 100;
                coords.setAxisValue(MotionEvent.AXIS_VSCROLL, -1);
                MotionEvent event = MotionEvent.obtain(0, 1, MotionEvent.ACTION_SCROLL, 1,
                        new MotionEvent.PointerProperties[] {pointer}, new MotionEvent.PointerCoords[] {coords},
                        0, 0, 1, 1, 0, 0, android.view.InputDevice.SOURCE_MOUSE, 0);
                try { sidebar.scroll.dispatchGenericMotionEvent(event); } finally { event.recycle(); }
            } else if (input.equals("keyboard")) {
                sidebar.scroll.dispatchKeyEvent(new android.view.KeyEvent(android.view.KeyEvent.ACTION_DOWN,
                        android.view.KeyEvent.KEYCODE_PAGE_DOWN));
            } else {
                sidebar.scroll.performAccessibilityAction(android.view.accessibility.AccessibilityNodeInfo.ACTION_SCROLL_FORWARD, null);
            }
            // 键盘和无障碍动作可能启动平台平滑滚动；固定本次用户意图，隔离后续布局校正。
            sidebar.scroll.fling(0); sidebar.scroll.scrollTo(0, 520);
            int oldHeight = sidebar.navigation.getHeight();
            // 先完成布局但不通知滚动观察器，复现同一帧中滚动与内容高度同时改变。
            scene.root.measure(View.MeasureSpec.makeMeasureSpec(scene.width, View.MeasureSpec.EXACTLY),
                    View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
            scene.root.layout(0, 0, scene.width, 800);
            assertNotEquals("确实发生内容重排", oldHeight, sidebar.navigation.getHeight());
            scene.frames();
            assertEquals(input + " 不能被旧锚点覆盖", 520, sidebar.scroll.getScrollY());
        }
    }

    @Test public void sidebarRebuildAndTypographyInTheSameFramePreserveTheExistingScrollPosition() throws Exception {
        try (Scene scene = new Scene(360, 1)) {
            NativeSidebar sidebar = sidebar(scene, new ArrayList<>(), 24); scene.attach();
            assertTrue(sidebar.findViewWithTag("more:p").performClick());
            assertTrue(sidebar.findViewWithTag("more:recents").performClick()); scene.frames();
            assertEquals(5, sidebar.state.recentLimit); assertEquals(5, sidebar.state.limit("p"));
            assertFalse("短列表已在底部", sidebar.scroll.canScrollVertically(1));
            int oldTop = sidebar.scroll.getScrollY();
            assertTrue(sidebar.findViewWithTag("more:recents").performClick());
            scene.size = "large"; scene.refresh(); scene.frames();
            assertEquals(15, sidebar.state.recentLimit);
            assertTrue("展开后的导航需要滚动", sidebar.scroll.canScrollVertically(1));
            assertEquals("新列表未布局时不能从旧高度捕获 following", oldTop, sidebar.scroll.getScrollY());
        }
    }

    @Test public void sidebarDeferredTypographyDoesNotInterruptTheHistoryLatestAnimation() throws Exception {
        try (Scene scene = new Scene(360, 1)) {
            android.widget.ScrollView history = new android.widget.ScrollView(scene.ui.context);
            LinearLayout content = scene.ui.column();
            content.addView(new View(scene.ui.context), new LinearLayout.LayoutParams(-1, 2_000));
            history.addView(content); scene.root.addView(history, new LinearLayout.LayoutParams(1, 200));
            NativeSidebar sidebar = sidebar(scene, new ArrayList<>(), 24); scene.attach();
            NativeHistoryScroll.State state = new NativeHistoryScroll.State();
            NativeHistoryScroll behavior = new NativeHistoryScroll(history, content, state, 90);
            scene.presentation.beforeReflow = behavior::preserveTypographyPosition;
            try {
                behavior.latest(); assertTrue(behavior.animating());
                int applications = scene.presentation.typography.applications;
                sidebar.scroll.scrollTo(0, sidebar.navigation.getHeight());
                // 只派发一帧，不推进 latest 动画的时钟。
                scene.root.getViewTreeObserver().dispatchOnPreDraw();
                assertTrue("确实应用了侧栏屏外行的延迟度量", scene.presentation.typography.applications > applications);
                assertTrue("侧栏首次/延迟度量不能取消历史 latest", behavior.animating());
                assertEquals("侧栏排版不能安排历史锚点恢复", 0, behavior.restores());
            } finally { behavior.dispose(); }
        }
    }

    @Test public void sidebarWorkingIndicatorStopsOnlyItsAnimationAndKeepsTheStatus() throws Exception {
        try (Scene scene = new Scene(360, 1)) {
            long now = System.currentTimeMillis();
            JSONObject chat = new JSONObject().put("id", "running").put("title", "Working chat").put("status", "running")
                    .put("backend", "codex").put("updated_at", now - 600_000);
            NativeChatLink row = new NativeChatLink(scene.ui, chat, false, false, "", id -> new JSONObject(), () -> {});
            scene.root.addView(row, new LinearLayout.LayoutParams(-1, -2)); scene.attach();
            row.refreshTime(now); assertEquals("10m", row.age.getText().toString());
            assertNotNull(row.spinner); assertTrue(row.open.getContentDescription().toString().contains("Working"));
            assertEquals(View.GONE, row.age.getVisibility());
            assertNotNull(org.robolectric.util.ReflectionHelpers.getField(row.spinner, "spin"));
            long revision = scene.typography.revision(), widthRevision = scene.typography.layoutRevision();
            assertEquals(NativeAppearancePreferences.Update.SAVED, scene.preferences.update("accessibility", new JSONObject().put("motion", "reduce")));
            scene.refresh(); scene.frames();
            assertNull(org.robolectric.util.ReflectionHelpers.getField(row.spinner, "spin")); assertEquals(0, row.spinner.getRotation(), .01f);
            assertEquals(revision, scene.typography.revision()); assertEquals(widthRevision, scene.typography.layoutRevision());
            assertEquals(View.VISIBLE, row.spinner.getVisibility()); assertTrue(row.open.getContentDescription().toString().contains("Working"));
            android.graphics.Bitmap bitmap = android.graphics.Bitmap.createBitmap(32, 32, android.graphics.Bitmap.Config.ARGB_8888);
            try {
                row.spinner.draw(new android.graphics.Canvas(bitmap)); int painted = 0;
                for (int y = 0; y < 32; y++) for (int x = 0; x < 32; x++)
                    if (android.graphics.Color.alpha(bitmap.getPixel(x, y)) > 0) painted++;
                assertTrue("减少动效后仍绘制工作状态的静态圆环", painted > 0);
            } finally { bitmap.recycle(); }
        }
    }

    @Test public void sidebarDensityKeepsLinkedIndentAndNotificationSemantics() throws Exception {
        try (Scene scene = new Scene(360, 1)) {
            NativeSidebar sidebar = sidebar(scene, new ArrayList<>(), 3); scene.attach(); NativeChatLink row = sidebar.chatRows.get(0);
            row.indent(56); row.notification("failed"); View notification = row.notification;
            assertEquals(View.GONE, row.age.getVisibility()); assertTrue(row.open.getContentDescription().toString().contains("Failed"));
            scene.theme = "dark"; scene.refresh(); scene.frames(); assertSame(notification, row.notification);
            long revision = scene.typography.revision();
            assertEquals(NativeAppearancePreferences.Update.SAVED, scene.preferences.update("layout", new JSONObject().put("density", "comfortable")));
            scene.refresh(); scene.frames(); assertEquals(revision, scene.typography.revision());
            assertEquals("层级缩进不随密度漂移，与 Web 保持一致", 56, row.getPaddingLeft());
            assertTrue(row.getPaddingTop() > 5); assertSame(notification, row.notification);
            row.notification(""); scene.frames(); assertEquals(View.VISIBLE, row.age.getVisibility()); assertNull(row.notification);
            assertNotNull(row.open.getTooltipText());
        }
    }
}
