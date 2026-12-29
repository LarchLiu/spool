package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.os.Looper;
import android.os.SystemClock;
import android.view.MotionEvent;
import android.view.View;
import android.widget.FrameLayout;
import java.time.Duration;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;

/** Touch dispatch through the production workspace and both full-screen sidebars. */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivitySwipeTest {
    static void layout(View view) {
        view.measure(View.MeasureSpec.makeMeasureSpec(360, View.MeasureSpec.EXACTLY),
                View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
        view.layout(0, 0, 360, 800);
    }

    static void touch(View view, long down, int elapsed, int action, float x, float y) {
        MotionEvent event = MotionEvent.obtain(down, down + elapsed, action, x, y, 0);
        try { view.dispatchTouchEvent(event); } finally { event.recycle(); }
    }

    static void swipe(View view, float x, float y, float dx, float dy) {
        long down = SystemClock.uptimeMillis();
        touch(view, down, 0, MotionEvent.ACTION_DOWN, x, y);
        for (int step = 1; step <= 4; step++)
            touch(view, down, step * 30, MotionEvent.ACTION_MOVE, x + dx * step / 4, y + dy * step / 4);
        touch(view, down, 150, MotionEvent.ACTION_UP, x + dx, y + dy);
    }

    private void settle(View root) {
        Shadows.shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(250));
        layout(root);
    }

    @Test public void chatSwipesOpenBothSidesAndOutwardSwipesCloseWithoutRebuildingTheChat() throws Exception {
        for (boolean recycler : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, recycler)) {
            FrameLayout root = h.get("root"); layout(root);
            NativeUi.Composer editor = h.composer(); editor.input.setText("Keep my draft");
            Object transcript = recycler ? h.get("markwonHistory") : h.get("history");

            swipe(root, 180, 300, 140, 4); settle(root);
            assertEquals("sidebar", h.<String>get("panel"));
            assertNotNull(h.get("sidebar"));
            NativeDrawer left = h.get("drawer"); assertSame(root, left.getParent());
            swipe(root, 180, 300, 140, 0);
            assertSame("Only an outward swipe closes the left sidebar", left, h.get("drawer"));
            swipe(root, 180, 300, -140, 4); settle(root);
            assertEquals("", h.<String>get("panel")); assertNull(h.get("drawer")); assertNull(h.get("sidebar"));
            assertNull(left.getParent());

            swipe(root, 180, 300, -140, 4); settle(root);
            assertEquals("files", h.<String>get("panel")); assertNotNull(h.get("fileBrowser"));
            NativeDrawer right = h.get("drawer");
            swipe(root, 180, 300, -140, 0);
            assertSame("Only an outward swipe closes the right sidebar", right, h.get("drawer"));
            swipe(root, 180, 300, 140, 4); settle(root);
            assertEquals("", h.<String>get("panel")); assertNull(h.get("drawer")); assertNull(h.get("fileBrowser"));
            assertNull(right.getParent());
            assertSame(editor, h.composer()); assertEquals("Keep my draft", editor.input.getText().toString());
            assertSame(transcript, recycler ? h.get("markwonHistory") : h.get("history"));
            assertEquals("chat-one", h.<String>get("chatID"));
        }
    }

    @Test public void readOnlyMeetingNotesDoNotOpenTheWorkspaceSidebar() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            FrameLayout root = h.get("root"); layout(root);
            NativeUi.Header header = h.get("workspaceHeader");
            assertEquals(View.VISIBLE, header.filesButton.getVisibility());
            JSONObject notes = h.chat("chat-one").put("project_plugin", "meetings")
                    .put("project_id", "project-one").put("title", "Meeting notes: Release review")
                    .put("can_control", false).put("can_edit", false)
                    .put("turns", new JSONArray().put(new JSONObject().put("id", "notes-turn").put("backend", "codex")
                            .put("status", "completed").put("part_start", 0).put("input_end", 0).put("part_end", 1)))
                    .put("transcript", new JSONObject().put("parts", new JSONArray().put(new JSONObject()
                            .put("role", "assistant").put("kind", "text").put("phase", "final_answer")
                            .put("text", "## Summary\n\nThe team agreed on the release milestones.\n\n- Confirm the release dates.\n- Review the final checklist."))));
            h.set("chat", notes);
            h.call("renderChat"); layout(root);
            assertEquals(View.GONE, header.filesButton.getVisibility());
            assertFalse(h.composer().input.isEnabled());
            header.filesButton.performClick();
            swipe(root, 180, 300, -140, 0); settle(root);
            assertNull(h.get("drawer")); assertNull(h.get("fileBrowser"));
            assertTrue(h.io.jobs.isEmpty());
            if (android.os.Build.VERSION.SDK_INT == 35)
                ProjectPluginScreenshots.capture(root, "meetings-ui", "android-read-only-chat-360");
            swipe(root, 180, 300, 140, 0); settle(root);
            assertEquals("sidebar", h.<String>get("panel"));
        }
    }

    @Test public void loginDoesNotOfferChatSwipeNavigation() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(false)) {
            h.set("user", null); h.call("render");
            FrameLayout root = h.get("root"); layout(root);
            swipe(root, 180, 300, 140, 0); swipe(root, 180, 300, -140, 0);
            assertNull(h.get("drawer")); assertEquals("", h.<String>get("panel"));
        }
    }

    @Test public void bothSidebarsFollowTheFingerBeforeReleaseAndSettleFromTheirDraggedPosition() throws Exception {
        for (boolean recycler : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, recycler)) {
            FrameLayout root = h.get("root"); layout(root);
            NativeUi.Composer editor = h.composer(); editor.input.setText("Keep my draft");
            Object transcript = recycler ? h.get("markwonHistory") : h.get("history");
            for (int direction : new int[] {1, -1}) {
                long down = SystemClock.uptimeMillis();
                touch(root, down, 0, MotionEvent.ACTION_DOWN, 180, 300);
                touch(root, down, 100, MotionEvent.ACTION_MOVE, 180 + direction * 80, 300);
                NativeDrawer drawer = h.get("drawer");
                assertNotNull("The sidebar must appear while the finger is still down", drawer);
                layout(root);
                assertEquals(-direction * (drawer.sheet.getWidth() - 80), drawer.sheet.getTranslationX(), .01f);
                touch(root, down, 200, MotionEvent.ACTION_MOVE, 180 + direction * 120, 300);
                assertSame(drawer, h.get("drawer"));
                assertEquals(-direction * (drawer.sheet.getWidth() - 120), drawer.sheet.getTranslationX(), .01f);
                touch(root, down, 300, MotionEvent.ACTION_UP, 180 + direction * 120, 300);
                assertEquals("Release must not restart the entrance animation", -direction * (drawer.sheet.getWidth() - 120), drawer.sheet.getTranslationX(), .01f);
                settle(root); assertEquals(0, drawer.sheet.getTranslationX(), .01f);

                down = SystemClock.uptimeMillis();
                touch(root, down, 0, MotionEvent.ACTION_DOWN, 180, 300);
                touch(root, down, 100, MotionEvent.ACTION_MOVE, 180 - direction * 80, 300);
                assertSame("Closing keeps the drawer mounted until release", drawer, h.get("drawer"));
                assertEquals(-direction * 80, drawer.sheet.getTranslationX(), .01f);
                touch(root, down, 200, MotionEvent.ACTION_UP, 180 - direction * 80, 300);
                settle(root);
                assertNull(h.get("drawer")); assertNull(drawer.getParent());
            }
            assertSame(editor, h.composer()); assertEquals("Keep my draft", editor.input.getText().toString());
            assertSame(transcript, recycler ? h.get("markwonHistory") : h.get("history"));
        }
    }

    @Test public void shortReversedAndCancelledDragsRestoreBothSidebarsAndAllowTheNextGesture() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            FrameLayout root = h.get("root"); layout(root);
            for (int direction : new int[] {1, -1}) {
                for (int action : new int[] {MotionEvent.ACTION_UP, MotionEvent.ACTION_CANCEL}) {
                    long down = SystemClock.uptimeMillis();
                    touch(root, down, 0, MotionEvent.ACTION_DOWN, 180, 300);
                    touch(root, down, 100, MotionEvent.ACTION_MOVE, 180 + direction * 100, 300);
                    NativeDrawer preview = h.get("drawer"); assertNotNull(preview); layout(root);
                    touch(root, down, 300, MotionEvent.ACTION_MOVE, 180 + direction * 30, 300);
                    assertEquals(-direction * (preview.sheet.getWidth() - 30), preview.sheet.getTranslationX(), .01f);
                    touch(root, down, 500, action, 180 + direction * 30, 300);
                    settle(root); assertEquals("", h.<String>get("panel")); assertNull(h.get("drawer"));
                    assertNull(preview.getParent());
                }
                swipe(root, 180, 300, direction * 140, 0); settle(root);
                NativeDrawer drawer = h.get("drawer"); assertNotNull(drawer);
                for (int action : new int[] {MotionEvent.ACTION_UP, MotionEvent.ACTION_CANCEL}) {
                    long down = SystemClock.uptimeMillis();
                    touch(root, down, 0, MotionEvent.ACTION_DOWN, 180, 300);
                    touch(root, down, 100, MotionEvent.ACTION_MOVE, 180 - direction * 30, 300);
                    assertEquals(-direction * 30, drawer.sheet.getTranslationX(), .01f);
                    touch(root, down, 300, action, 180 - direction * 30, 300);
                    settle(root); assertSame(drawer, h.get("drawer"));
                    assertEquals(0, drawer.sheet.getTranslationX(), .01f);
                }
                swipe(root, 180, 300, -direction * 140, 0); settle(root); assertNull(h.get("drawer"));
            }
        }
    }

    @Test public void aReleaseBeforeTheFirstLayoutKeepsThePartialEntrancePosition() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            FrameLayout root = h.get("root"); layout(root);
            for (int direction : new int[] {1, -1}) {
                swipe(root, 180, 300, direction * 120, 0);
                NativeDrawer drawer = h.get("drawer"); assertNotNull(drawer);
                layout(root);
                assertEquals(-direction * (drawer.sheet.getWidth() - 120), drawer.sheet.getTranslationX(), .01f);
                settle(root); assertEquals(0, drawer.sheet.getTranslationX(), .01f);
                swipe(root, 180, 300, -direction * 140, 0); settle(root);
            }
        }
    }

    @Test public void leftEntranceUsesNavigationAlreadyBuiltAndLaidOutBeforeTheGesture() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.set("chats", new JSONArray().put(h.chat("chat-one").put("project_id", "project-one").put("title", "Existing chat")));
            FrameLayout root = h.get("root"); layout(root); settle(root);
            for (int entrance = 0; entrance < 2; entrance++) {
                NativeSidebar prepared = h.get("preparedSidebar");
                assertNotNull(prepared); assertNull(prepared.getParent());
                assertTrue(prepared.getWidth() > 0); assertFalse(prepared.chatRows.isEmpty());
                NativeChatLink row = prepared.chatRows.get(0);
                android.text.Layout titleLayout = row.title.getLayout();
                CharSequence title = row.title.getText();
                android.graphics.drawable.Drawable background = row.getBackground();
                NativeLineHeight lineMetrics = ((NativeTextView) row.title).lineMetrics;
                assertNotNull(lineMetrics);
                long down = SystemClock.uptimeMillis();
                touch(root, down, 0, MotionEvent.ACTION_DOWN, 100, 300);
                touch(root, down, 100, MotionEvent.ACTION_MOVE, 140, 300);
                assertSame(prepared, h.get("sidebar")); assertNull(h.get("preparedSidebar"));
                assertSame("The first drag must not recreate navigation rows", row, prepared.chatRows.get(0));
                assertSame("The first drag keeps the prepared title document", title, row.title.getText());
                assertSame("The first drag keeps the measured title layout", titleLayout, row.title.getLayout());
                layout(root);
                NativeDrawer drawer = h.get("drawer");
                assertEquals(-drawer.sheet.getWidth() + 40, drawer.sheet.getTranslationX(), .01f);
                if (entrance == 0) {
                    touch(root, down, 300, MotionEvent.ACTION_UP, 140, 300);
                } else {
                    touch(root, down, 200, MotionEvent.ACTION_MOVE, 330, 300);
                    assertTrue(row.title.getGlobalVisibleRect(new android.graphics.Rect()));
                    root.getViewTreeObserver().dispatchOnPreDraw();
                    assertSame("Unchanged appearance keeps the prepared row background", background, row.getBackground());
                    assertSame("The first draw keeps the prepared title line box", lineMetrics, ((NativeTextView) row.title).lineMetrics);
                    assertSame("The first draw keeps the native text layout", titleLayout, row.title.getLayout());
                    touch(root, down, 400, MotionEvent.ACTION_CANCEL, 330, 300);
                }
                settle(root); assertNull(h.get("drawer")); assertNull(drawer.getParent());
            }
        }
    }

    @Test public void preparedSidebarAppliesAppearanceChangesBeforeItsFirstLayout() throws Exception {
        for (boolean resize : new boolean[] {true, false}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.set("chats", new JSONArray().put(h.chat("chat-one").put("project_id", "project-one").put("title", "Existing chat")));
            FrameLayout root = h.get("root"); layout(root); settle(root);
            NativeSidebar prepared = h.get("preparedSidebar");
            NativeChatLink row = prepared.chatRows.get(0);
            float oldTextSize = row.title.getTextSize(), oldCorner = rowCorner(row);
            int oldInk = row.title.getCurrentTextColor(), oldPadding = row.getPaddingTop();
            NativeAppearancePreferences preferences = h.get("appearancePreferences");
            if (resize) {
                h.<NativeTypographyPreferences>get("typographyPreferences").update("large");
                preferences.update("layout", new JSONObject().put("density", "comfortable"));
            } else {
                h.set("theme", "dark"); h.call("refreshLocalPresentation");
                preferences.update("layout", new JSONObject().put("corner_style", "rounded"));
            }
            assertSame(prepared, h.get("preparedSidebar"));
            assertEquals(oldTextSize, row.title.getTextSize(), .01f);
            assertEquals(oldPadding, row.getPaddingTop());
            assertEquals(oldCorner, rowCorner(row), .01f);
            long down = SystemClock.uptimeMillis();
            touch(root, down, 0, MotionEvent.ACTION_DOWN, 100, 300);
            touch(root, down, 100, MotionEvent.ACTION_MOVE, 330, 300);
            assertSame(prepared, h.get("sidebar"));
            assertSame(row, prepared.chatRows.get(0));
            if (resize) {
                assertTrue(row.title.getTextSize() > oldTextSize);
                assertTrue(row.getPaddingTop() > oldPadding);
            } else {
                NativeUi ui = h.get("ui");
                assertNotEquals(oldInk, row.title.getCurrentTextColor());
                assertEquals(ui.text, row.title.getCurrentTextColor());
                assertTrue(rowCorner(row) > oldCorner);
            }
            touch(root, down, 200, MotionEvent.ACTION_CANCEL, 330, 300);
        }
    }

    private static float rowCorner(NativeChatLink row) {
        return ((android.graphics.drawable.GradientDrawable) row.getBackground().getCurrent()).getCornerRadius();
    }

    @Test public void hiddenSidebarWaitsUntilTranscriptDragEndsAndBindsTheLatestTitle() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, true)) {
            FrameLayout root = h.get("root"); layout(root);
            NativeMarkwonHistory history = h.get("markwonHistory");
            history.begin(); history.markdown("answer", "长段落。\n\n".repeat(100)); history.end();
            NativeMarkwonHistoryTest.await(history); settle(root);
            h.call("clearSidebarPreparation");
            long down = SystemClock.uptimeMillis();
            touch(history, down, 0, MotionEvent.ACTION_DOWN, 100, 200);
            touch(history, down, 80, MotionEvent.ACTION_MOVE, 100, 320);
            assertEquals(NativeMarkwonHistory.SCROLL_STATE_DRAGGING, history.getScrollState());
            JSONObject row = h.chat("chat-one").put("project_id", "project-one").put("title", "Before");
            h.set("chats", new JSONArray().put(row)); h.call("renderNavigation"); settle(root);
            assertNull("拖动时不能预构造隐藏的侧栏", h.get("preparedSidebar"));
            row.put("title", "After"); h.call("renderNavigation");
            touch(history, down, 340, MotionEvent.ACTION_CANCEL, 100, 320); settle(root);
            NativeSidebar prepared = h.get("preparedSidebar"); assertNotNull(prepared);
            assertEquals("After", prepared.chatRows.get(0).title.getText().toString());
        }
    }

    @Test public void preparedNavigationRefreshesWhileClosedAndIsReplacedWhenTheWorkspaceRenders() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            h.set("chats", new JSONArray().put(h.chat("chat-one").put("project_id", "project-one").put("title", "Existing chat")));
            FrameLayout root = h.get("root"); layout(root); settle(root);
            NativeSidebar prepared = h.get("preparedSidebar"); assertNotNull(prepared);
            JSONArray chats = h.get("chats");
            chats.getJSONObject(0).put("title", "Updated before opening");
            h.call("renderNavigation"); settle(root);
            assertSame(prepared, h.get("preparedSidebar"));
            assertEquals("Updated before opening", prepared.chatRows.get(0).title.getText().toString());
            h.set("theme", "dark"); h.call("render");
            assertNull(h.get("preparedSidebar"));
            FrameLayout replacement = h.get("root"); layout(replacement); settle(replacement);
            assertNotNull(h.get("preparedSidebar")); assertNotSame(prepared, h.get("preparedSidebar"));
            swipe(replacement, 100, 300, 140, 0); settle(replacement);
            NativeSidebar opened = h.get("sidebar");
            assertEquals("Updated before opening", opened.chatRows.get(0).title.getText().toString());
        }
    }
}
