package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.os.Looper;
import android.text.Editable;
import android.text.Spanned;
import android.view.View;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class,
        MainActivityWorkspaceEventsTest.ShadowStream.class, MainActivityWorkspaceEventsTest.ShadowSpoolnet.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivityChatPresentationTest {
    private void frames(MainActivityGoalTest.Harness h) {
        View root = h.get("root");
        for (int i = 0; i < 8; i++) {
            root.measure(View.MeasureSpec.makeMeasureSpec(600, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
            root.layout(0, 0, 600, 800); root.getViewTreeObserver().dispatchOnPreDraw();
            Shadows.shadowOf(Looper.getMainLooper()).idle();
        }
    }

    private void withoutBusinessReplay(MainActivityGoalTest.Harness h, Runnable update) {
        java.util.List<Runnable> queued = new java.util.ArrayList<>(h.io.jobs);
        java.util.List<java.util.List<String>> requests = new java.util.ArrayList<>(MainActivityGoalTest.ShadowClient.calls);
        update.run();
        // 本地偏好在主线程同步发布；既有启动/滚动后台任务不能被本次更新复制或替换。
        assertEquals("motion 更新不能重放请求", requests, MainActivityGoalTest.ShadowClient.calls);
        assertEquals("motion 更新不能新增或替换业务 IO", queued, h.io.jobs);
    }

    @Test public void dynamicMotionStopsOwnedLatestAndReachesTheSameFollowingEndOnBothHistories() throws Exception {
        RuntimeEnvironment.setQualifiers("w600dp-h800dp-mdpi");
        for (boolean markwon : new boolean[] {true, false}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            NativeAppearancePreferences preferences = h.get("appearancePreferences");
            preferences.update("accessibility", new JSONObject("{\"motion\":\"system\"}"));
            if (!markwon) { h.set("useMarkwonHistory", false); h.call("render"); }
            NativeUi ui = h.get("ui"); NativeMarkwonHistory recycler = h.get("markwonHistory");
            NativeHistoryScroll scroll = h.get("historyScroll"); View viewport = markwon ? recycler : h.get("history");
            if (markwon) {
                recycler.begin();
                for (int i = 0; i < 24; i++) recycler.chrome("motion-" + i + "/heading", true,
                        children -> children.use("row", "fixed", () -> ui.space(80)));
                recycler.end();
            } else {
                android.widget.LinearLayout content = h.get("historyContent"); content.removeAllViews(); content.addView(ui.space(2400));
            }
            frames(h);
            if (markwon) assertTrue(recycler.probePosition(0)); else viewport.scrollTo(0, 0);
            frames(h); NativeHistoryScroll.State state = h.get("historyScrollState"); assertFalse(state.following);
            if (markwon) recycler.latest(); else scroll.latest();
            assertTrue(markwon ? org.robolectric.util.ReflectionHelpers.<Boolean>getField(recycler, "movingToLatest") : scroll.animating());
            withoutBusinessReplay(h, () -> preferences.update("accessibility", new JSONObject(java.util.Map.of("motion", "reduce"))));
            assertFalse(markwon ? org.robolectric.util.ReflectionHelpers.<Boolean>getField(recycler, "movingToLatest") : scroll.animating());
            frames(h); assertTrue(state.following); assertFalse(viewport.canScrollVertically(1));
            if (markwon) assertTrue(recycler.probePosition(0)); else viewport.scrollTo(0, 0);
            frames(h);
            if (markwon) recycler.latest(); else scroll.latest();
            assertFalse(markwon ? org.robolectric.util.ReflectionHelpers.<Boolean>getField(recycler, "movingToLatest") : scroll.animating());
            frames(h); assertTrue(state.following); assertFalse(viewport.canScrollVertically(1));
            // 系统减少动效优先；恢复应用的 system 选项也不能覆盖系统信号。
            try {
                withoutBusinessReplay(h, () -> {
                    android.provider.Settings.Global.putFloat(h.activity.getContentResolver(), android.provider.Settings.Global.ANIMATOR_DURATION_SCALE, 0f);
                    preferences.update("accessibility", new JSONObject(java.util.Map.of("motion", "system")));
                    h.<NativeAppearanceSystem>get("appearanceSystem").refresh();
                });
                frames(h);
                if (markwon) assertTrue(recycler.probePosition(0)); else viewport.scrollTo(0, 0);
                frames(h);
                if (markwon) recycler.latest(); else scroll.latest();
                assertFalse(markwon ? org.robolectric.util.ReflectionHelpers.<Boolean>getField(recycler, "movingToLatest") : scroll.animating());
                frames(h); assertTrue(state.following); assertFalse(viewport.canScrollVertically(1));
                assertTrue("motion 不应发起请求: " + MainActivityGoalTest.ShadowClient.calls, MainActivityGoalTest.ShadowClient.calls.isEmpty());
            } finally {
                android.provider.Settings.Global.putFloat(h.activity.getContentResolver(), android.provider.Settings.Global.ANIMATOR_DURATION_SCALE, 1f);
            }
        }
    }

    @Test public void localPreferencesNeverRenderOrReplaceBusinessObjectsAndDoNotSendRequests() throws Exception {
        RuntimeEnvironment.setQualifiers("w600dp-h800dp-mdpi");
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            frames(h);
            View root = h.get("root"), history = h.get("markwonHistory");
            Object client = h.get("client"), owner = h.<NativeUi>get("ui").intelligentUI;
            NativeUi.Composer composer = h.composer();
            composer.input.setText("Unsubmitted composition 中文"); composer.input.requestFocus(); composer.input.setSelection(2, 8);
            Editable editable = composer.input.getText(); Object composition = new Object();
            editable.setSpan(composition, 3, 6, Spanned.SPAN_COMPOSING | Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
            h.<NativeTypographyPreferences>get("typographyPreferences").update("large");
            h.<NativeAppearancePreferences>get("appearancePreferences").update("layout", new JSONObject("{\"density\":\"compact\",\"corner_style\":\"rounded\"}"));
            h.<NativeAppearancePreferences>get("appearancePreferences").update("accessibility", new JSONObject("{\"motion\":\"reduce\"}"));
            frames(h);
            assertSame(root, h.get("root")); assertSame(history, h.get("markwonHistory")); assertSame(composer, h.composer());
            assertSame(owner, h.<NativeUi>get("ui").intelligentUI); assertSame(client, h.get("client")); assertSame(editable, composer.input.getText());
            assertEquals(2, composer.input.getSelectionStart()); assertEquals(8, composer.input.getSelectionEnd());
            assertEquals(3, editable.getSpanStart(composition)); assertEquals(6, editable.getSpanEnd(composition)); assertTrue(composer.input.hasFocus());
            assertEquals(18f, composer.input.getTextSize(), .01f); assertEquals(16f, composer.model.label.getTextSize(), .01f);
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty()); assertTrue(h.io.jobs.isEmpty());
        }
    }
}
