package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.os.Looper;
import android.view.View;
import android.view.ViewGroup;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.lang.reflect.Field;
import java.util.ArrayList;
import java.util.List;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.LooperMode;

/** 正式 Markdown、CodeBlock、Host 与原生控件接线；只替换隔离引擎的数据边界。 */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = 35)
@org.robolectric.annotation.GraphicsMode(org.robolectric.annotation.GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeIUIBlockTest {
    private static final String HANDLER = "g1:r1:h1";
    private static final String SOURCE = "export default () => <Button onClick={() => {}}>Click fixture</Button>;";
    private static final class Transport implements NativeIUIHost.Transport {
        Callback callback;
        final List<JSONObject> sent = new ArrayList<>();
        public void start(Callback value) { callback = value; }
        public void send(JSONObject request) { sent.add(request); }
        public void terminate() { }
        public void close() { }
        JSONObject latest() { return sent.get(sent.size() - 1); }
        void emit(JSONObject response) { callback.message(response); }
    }
    private static final class Clock implements NativeIUIHost.Clock {
        public long now() { return 0; }
        public NativeIUIHost.Cancellation after(long delay, Runnable task) { return () -> {}; }
        public void close() { }
    }
    private static JSONObject json(Object... pairs) throws Exception {
        JSONObject value = new JSONObject();
        for (int i = 0; i < pairs.length; i += 2) value.put((String) pairs[i], pairs[i + 1]);
        return value;
    }
    private static JSONObject response(JSONObject request, String type) throws Exception {
        return json("type", type, "requestId", request.getLong("requestId"), "scopeId", request.getString("scopeId"),
                "blockId", request.getString("blockId"), "instanceId", request.getString("instanceId"));
    }
    private static void render(Transport transport, JSONObject request) throws Exception { render(transport, request, null); }
    private static void render(Transport transport, JSONObject request, JSONArray conflicts) throws Exception {
        JSONObject tree = json("type", "Button", "props", json("onClick", json("__iui_handler__", HANDLER)), "children", new JSONArray().put("Click fixture"));
        transport.emit(response(request, "render").put("defaultConflicts", conflicts).put("revision", request.getInt("revision")).put("stateVersion", 1)
                .put("tree", tree).put("scopeValues", new JSONObject()).put("scopeDefaults", new JSONObject()));
        transport.emit(json("type", "done", "requestId", request.getLong("requestId"), "ok", true));
        drain();
    }
    private static void drain() { Shadows.shadowOf(Looper.getMainLooper()).idle(); }
    private static void layout(View root) {
        Shadows.shadowOf(Looper.getMainLooper()).idle();
        root.measure(View.MeasureSpec.makeMeasureSpec(360, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
        root.layout(0, 0, 360, 800); root.getViewTreeObserver().dispatchOnPreDraw(); drain();
    }
    private static <T extends View> T find(View root, Class<T> type) {
        if (type.isInstance(root)) return type.cast(root);
        if (root instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
            T result = find(((ViewGroup) root).getChildAt(i), type); if (result != null) return result;
        }
        return null;
    }
    private static boolean shownText(View root, String text) {
        ArrayList<View> views = new ArrayList<>(); root.findViewsWithText(views, text, View.FIND_VIEWS_WITH_TEXT);
        for (View view : views) if (view.isShown() && view.getGlobalVisibleRect(new android.graphics.Rect())) return true;
        return false;
    }
    private static void started(Transport transport, View root) {
        NativeCodeBlock block = find(root, NativeCodeBlock.class); assertNotNull(block);
        android.graphics.Rect rect = new android.graphics.Rect();
        assertNotNull("服务应仅在块可见时启动；attached=" + block.isAttachedToWindow() + ", shown=" + block.isShown()
                + ", window=" + block.getWindowVisibility() + ", height=" + block.getHeight() + ", visible=" + block.getGlobalVisibleRect(rect), transport.callback);
    }
    private static void host(NativeIUIContext.Owner owner, NativeIUIHost host) throws Exception {
        Field field = NativeIUIContext.Owner.class.getDeclaredField("host"); field.setAccessible(true); field.set(owner, host);
    }

    private static void assertToggleGlyph(NativeUi ui, NativeUi.IconButton toggle, String kind) {
        int size = ui.dp(13);
        android.graphics.Bitmap actual = android.graphics.Bitmap.createBitmap(size, size, android.graphics.Bitmap.Config.ARGB_8888);
        android.graphics.Bitmap expected = android.graphics.Bitmap.createBitmap(size, size, android.graphics.Bitmap.Config.ARGB_8888);
        android.graphics.drawable.Drawable icon = toggle.getDrawable();
        android.graphics.Rect bounds = new android.graphics.Rect(icon.getBounds());
        try {
            icon.setBounds(0, 0, size, size); icon.draw(new android.graphics.Canvas(actual));
            // 正式代码块按当前快照校准墨色，不能拿构造期的 Ui 缓存色比较。
            WebPalette palette = NativeCodePresentation.snapshot(ui).palette;
            NativeIcons.drawable(ui.context, kind, toggle.isSelected() ? palette.text : palette.muted, size).draw(new android.graphics.Canvas(expected));
            assertTrue("切换应显示对应的共享图标：" + kind, actual.sameAs(expected));
        } finally { icon.setBounds(bounds); actual.recycle(); expected.recycle(); }
    }

    @Test @Config(sdk = {26, 35}) public void sourceToggleKeepsItsGlyphSizeAcrossRepeatedModeChanges() {
        for (String density : new String[] {"mdpi", "420dpi", "xxhdpi"}) {
            org.robolectric.RuntimeEnvironment.setQualifiers("w360dp-h800dp-" + density);
            try (var activity = Robolectric.buildActivity(Activity.class).setup()) {
                NativeUi ui = new NativeUi(activity.get(), true, "zh-CN");
                try {
                    NativeCodeBlock block = new NativeCodeBlock(ui, ui.text, 14);
                    block.bindIntelligentUI(ui.intelligentUI.scope("ai", false, true, "fixture"), "iui:0", false);
                    block.bind("intelligent-ui", SOURCE);
                    for (int i = 0; i < 6; i++) {
                        block.measure(View.MeasureSpec.makeMeasureSpec(ui.dp(360), View.MeasureSpec.EXACTLY),
                                View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
                        block.layout(0, 0, block.getMeasuredWidth(), block.getMeasuredHeight());
                        NativeUi.IconButton toggle = block.sourceToggle;
                        assertEquals(ui.dp(28), toggle.getWidth()); assertEquals(ui.dp(28), toggle.getHeight());
                        android.graphics.drawable.Drawable icon = toggle.getDrawable();
                        android.graphics.RectF painted = new android.graphics.RectF(0, 0, icon.getIntrinsicWidth(), icon.getIntrinsicHeight());
                        toggle.getImageMatrix().mapRect(painted);
                        assertEquals("切换不能改变实际图标宽度：" + density + ", mode=" + i, ui.dp(13), painted.width(), .01f);
                        assertEquals(ui.dp(13), painted.height(), .01f);
                        assertEquals(ui.t(i % 2 == 0 ? "Source" : "Preview"), toggle.getContentDescription());
                        assertEquals(i % 2 != 0, toggle.isSelected());
                        assertToggleGlyph(ui, toggle, i % 2 == 0 ? "code-xml" : "eye");
                        toggle.performClick();
                    }
                } finally { ui.intelligentUI.reset(); }
            }
        }
    }

    @Test public void sourceToggleRemountsGuestButPreservesScopeAndRejectsOldHandlers() throws Exception {
        try (var activity = Robolectric.buildActivity(Activity.class).setup().visible()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en"); Transport transport = new Transport();
            NativeIUIHost host = new NativeIUIHost(activity.get(), new NativeIUIHost.Broker(() -> transport, new Clock())); host(ui.intelligentUI, host);
            try {
                NativeIUIContext context = ui.intelligentUI.scope("ai", false, true, "fixture-turn");
                LinearLayout markdown = NativeMarkdown.interactive(ui, "```intelligent-ui\n" + SOURCE + "\n```", context, false, ignored -> {});
                activity.get().setContentView(markdown); layout(markdown); started(transport, markdown);
                transport.emit(json("type", "ready")); JSONObject mount = transport.latest(); render(transport, mount); layout(markdown);
                NativeCodeBlock block = find(markdown, NativeCodeBlock.class); Button button = find(block, Button.class);
                assertNotNull(button); assertTrue(button.isEnabled());
                block.sourceToggle.performClick(); assertTrue(context.valid()); assertEquals(View.VISIBLE, block.scroll.getVisibility());
                JSONObject unmount = transport.latest(); assertEquals("unmount", unmount.getString("type"));
                transport.emit(json("type", "done", "requestId", unmount.getLong("requestId"), "ok", true));
                block.sourceToggle.performClick(); layout(markdown); JSONObject remount = transport.latest();
                assertEquals("mount", remount.getString("type")); assertNotEquals(mount.getString("instanceId"), remount.getString("instanceId"));
                render(transport, remount); layout(markdown); Button next = find(block, Button.class); assertNotNull(next); assertTrue(next.isEnabled());
                next.performClick(); assertEquals("event", transport.latest().getString("type"));
                assertEquals(remount.getString("instanceId"), transport.latest().getString("instanceId"));
            } finally { ui.intelligentUI.reset(); }
        }
    }

    @Test public void closingOnlyTheFenceReenablesTheConfirmedInteractiveView() throws Exception {
        try (var activity = Robolectric.buildActivity(Activity.class).setup().visible()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en"); Transport transport = new Transport();
            host(ui.intelligentUI, new NativeIUIHost(activity.get(), new NativeIUIHost.Broker(() -> transport, new Clock())));
            try {
                NativeIUIContext context = ui.intelligentUI.scope("ai", false, true, "fixture");
                NativeCodeBlock block = new NativeCodeBlock(ui, ui.text, 14);
                block.bindIntelligentUI(context, "iui:0", true); block.bind("intelligent-ui", SOURCE);
                LinearLayout root = ui.column(); root.addView(block); activity.get().setContentView(root); layout(root);
                transport.emit(json("type", "ready")); JSONObject first = transport.latest(); render(transport, first); layout(root);
                Button button = find(block, Button.class); assertNotNull(button); assertTrue(button.isEnabled());
                block.bindIntelligentUI(context, "iui:0", false); block.bind("intelligent-ui", SOURCE); layout(root);
                assertFalse(button.isEnabled()); JSONObject closed = transport.latest();
                assertEquals(first.getString("source"), closed.getString("source"));
                assertTrue(closed.getInt("revision") > first.getInt("revision"));
                render(transport, closed); layout(root);
                Button confirmed = find(block, Button.class); assertTrue(confirmed.isEnabled());
                confirmed.performClick(); assertEquals("event", transport.latest().getString("type"));
                JSONObject event = transport.latest(); transport.emit(json("type", "done", "requestId", event.getLong("requestId"), "ok", true));
                block.sourceToggle.performClick(); JSONObject unmount = transport.latest();
                transport.emit(json("type", "done", "requestId", unmount.getLong("requestId"), "ok", true));
                block.sourceToggle.performClick(); layout(root); JSONObject remount = transport.latest();
                assertEquals("完全回收后，新 Entry 从首修订开始", 1, remount.getInt("revision"));
                render(transport, remount); layout(root); assertTrue(find(block, Button.class).isEnabled());
                find(block, Button.class).performClick(); assertEquals("event", transport.latest().getString("type"));
            } finally { ui.intelligentUI.reset(); }
        }
    }

    @Test public void newBlockViewSubmitsChangedSourceUsingTheRetainedLogicalRevision() throws Exception {
        try (var activity = Robolectric.buildActivity(Activity.class).setup().visible()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en"); Transport transport = new Transport();
            NativeIUIHost host = new NativeIUIHost(activity.get(), new NativeIUIHost.Broker(() -> transport, new Clock())); host(ui.intelligentUI, host);
            try {
                NativeIUIContext context = ui.intelligentUI.scope("ai", false, true, "fixture");
                NativeIUIHost.Subscription old = host.subscribe(context.scopeId, "iui:0", ignored -> {});
                old.update(SOURCE, false, 5); transport.emit(json("type", "ready")); render(transport, transport.latest());
                old.close(); JSONObject unmount = transport.latest();
                String changed = SOURCE + "\n// 新 View 的源码";
                NativeCodeBlock block = new NativeCodeBlock(ui, ui.text, 14);
                block.bindIntelligentUI(context, "iui:0", false); block.bind("intelligent-ui", changed);
                LinearLayout root = ui.column(); root.addView(block); activity.get().setContentView(root); layout(root);
                transport.emit(json("type", "done", "requestId", unmount.getLong("requestId"), "ok", true));
                while (transport.latest().getString("type").equals("unmount")) {
                    JSONObject retired = transport.latest(); transport.emit(json("type", "done", "requestId", retired.getLong("requestId"), "ok", true));
                }
                JSONObject remount = transport.latest(); assertEquals("mount", remount.getString("type"));
                assertEquals(changed, remount.getString("source")); assertEquals(6, remount.getInt("revision"));
                render(transport, remount); layout(root); Button button = find(block, Button.class);
                assertNotNull(button); assertTrue(button.isEnabled()); button.performClick();
                assertEquals("event", transport.latest().getString("type"));
            } finally { ui.intelligentUI.reset(); }
        }
    }

    @Test public void cachedDetachKeepsPreviewHeightUntilTheRemountedGuestIsReady() throws Exception {
        try (var activity = Robolectric.buildActivity(Activity.class).setup().visible()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en"); Transport transport = new Transport();
            host(ui.intelligentUI, new NativeIUIHost(activity.get(), new NativeIUIHost.Broker(() -> transport, new Clock())));
            try {
                String source = SOURCE + "\n// 长源码不应参与预览模式的滚动测量".repeat(300);
                LinearLayout root = NativeMarkdown.interactive(ui, "```intelligent-ui\n" + source + "\n```",
                        ui.intelligentUI.scope("ai", false, true, "fixture-turn"), false, ignored -> {});
                activity.get().setContentView(root); layout(root); started(transport, root);
                transport.emit(json("type", "ready")); render(transport, transport.latest()); layout(root);
                NativeCodeBlock block = find(root, NativeCodeBlock.class); int height = block.getHeight();
                assertTrue("已渲染组件应比完整源码矮", height < 400);
                activity.get().setContentView(new View(activity.get()));
                JSONObject unmount = transport.latest(); assertEquals("unmount", unmount.getString("type"));
                transport.emit(json("type", "done", "requestId", unmount.getLong("requestId"), "ok", true));
                layout(root);
                assertEquals("缓存行离屏后不能退回巨大的源码高度", height, block.getHeight());
                assertEquals(View.GONE, block.scroll.getVisibility());
                activity.get().setContentView(root); layout(root);
                assertEquals("重新挂载的首帧应保留预览高度", height, block.getHeight());
                JSONObject remount = transport.latest(); assertEquals("mount", remount.getString("type"));
                render(transport, remount); layout(root);
                assertEquals(height, block.getHeight());
                int sent = transport.sent.size();
                for (int i = 0; i < 5; i++) {
                    root.getViewTreeObserver().dispatchOnPreDraw();
                    assertFalse("稳定预览不能在每帧重复请求布局", block.isLayoutRequested());
                }
                assertEquals(sent, transport.sent.size());
            } finally { ui.intelligentUI.reset(); }
        }
    }

    @SuppressWarnings({"rawtypes", "unchecked"})
    @Test public void recyclerCachedAndNewHoldersKeepTheLogicalBlocksPreviewHeight() throws Exception {
        for (boolean cached : new boolean[] {true, false}) try (var activity = Robolectric.buildActivity(Activity.class).setup().visible()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en"); Transport transport = new Transport();
            host(ui.intelligentUI, new NativeIUIHost(activity.get(), new NativeIUIHost.Broker(() -> transport, new Clock())));
            NativeHistoryScroll.State state = new NativeHistoryScroll.State(); state.following = false;
            NativeMarkwonHistory history = new NativeMarkwonHistory(ui, state, ignored -> {});
            try {
                String source = SOURCE + "\n// 长源码".repeat(300);
                String markdown = "```intelligent-ui\n" + source + "\n```\n\n"
                        + ("尾部段落，足够高以保留列表缓存。".repeat(40) + "\n\n").repeat(12);
                history.begin(); history.markdown("answer", markdown, ui.intelligentUI.scope("ai", false, true, "fixture-turn")); history.end();
                activity.get().setContentView(history); NativeMarkwonHistoryTest.await(history);
                assertTrue(history.probePosition(0)); layout(history); started(transport, history);
                transport.emit(json("type", "ready")); render(transport, transport.latest()); layout(history);
                NativeCodeBlock first = find(history, NativeCodeBlock.class); int height = first.getHeight();
                Button previous = find(first, Button.class); assertNotNull(previous);
                androidx.recyclerview.widget.RecyclerView.ViewHolder holder = history.getChildViewHolder((View) first.getParent());
                androidx.recyclerview.widget.RecyclerView.Adapter adapter = ((androidx.recyclerview.widget.ConcatAdapter) history.getAdapter()).getAdapters().get(0);
                int type = adapter.getItemViewType(0), width = holder.itemView.getWidth();
                history.setItemViewCacheSize(cached ? 8 : 0); history.getRecycledViewPool().setMaxRecycledViews(type, 0);
                // 滚过顶部 padding 与 Recycler 的保留边缘，但不跨过 8 项缓存容量。
                history.scrollBy(0, height + history.getPaddingTop() + ui.dp(80)); layout(history);
                assertFalse(first.isAttachedToWindow());
                JSONObject unmount = transport.latest(); assertEquals("unmount", unmount.getString("type"));
                transport.emit(json("type", "done", "requestId", unmount.getLong("requestId"), "ok", true));
                // 新 holder 在异步 guest 回包之前就必须读到相同逻辑块的测量值。
                androidx.recyclerview.widget.RecyclerView.ViewHolder next = adapter.createViewHolder(history, type);
                assertNotSame(holder, next); adapter.bindViewHolder(next, 0);
                next.itemView.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
                NativeCodeBlock rebound = find(next.itemView, NativeCodeBlock.class);
                assertEquals(height, rebound.getMeasuredHeight()); assertEquals(View.GONE, rebound.scroll.getVisibility());
                assertTrue(history.probePosition(0)); layout(history);
                NativeCodeBlock returned = find(history, NativeCodeBlock.class);
                assertNotNull(returned);
                if (cached) assertSame(first, returned); else assertNotSame(first, returned);
                assertEquals(height, returned.getHeight()); assertFalse(state.following);
                int offset = state.recyclerOffset;
                JSONObject remount = transport.latest(); assertEquals("mount", remount.getString("type"));
                int sent = transport.sent.size(); previous.performClick();
                assertEquals("重挂期间旧控件不能投递事件", sent, transport.sent.size());
                assertFalse("新树确认前不能显示旧控件", previous.isShown());
                render(transport, remount); layout(history);
                assertEquals(height, returned.getHeight()); assertEquals(offset, state.recyclerOffset); assertFalse(state.following);
                Button active = find(returned, Button.class); assertTrue(active.isShown());
                if (cached) assertSame("短距离往返不重建原生按钮", previous, active); else assertNotSame(previous, active);
                active.performClick(); assertEquals("event", transport.latest().getString("type"));
                assertEquals(remount.getString("instanceId"), transport.latest().getString("instanceId"));
                if (cached) {
                    history.scrollBy(0, height + history.getPaddingTop() + ui.dp(80)); layout(history);
                    assertFalse(returned.isAttachedToWindow()); assertSame(active, find(returned, Button.class));
                    history.setVisibility(View.GONE); layout(history);
                    assertNull("后台不可见时，已 detach 的缓存行也要清理", find(returned, NativeIUIRenderer.class));
                }
            } finally { history.dispose(); ui.intelligentUI.reset(); }
        }
    }

    @Test public void shortViewportRoundTripDoesNotRelayoutThePageOrFlashLoading() throws Exception {
        try (var activity = Robolectric.buildActivity(Activity.class).setup().visible()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en"); Transport transport = new Transport();
            host(ui.intelligentUI, new NativeIUIHost(activity.get(), new NativeIUIHost.Broker(() -> transport, new Clock())));
            try {
                NativeCodeBlock block = new NativeCodeBlock(ui, ui.text, 14);
                block.bindIntelligentUI(ui.intelligentUI.scope("ai", false, true, "fixture"), "iui:0", false, new NativeCodeBlock.Measurement());
                block.bind("intelligent-ui", SOURCE);
                LinearLayout root = new LinearLayout(activity.get()); root.setOrientation(LinearLayout.VERTICAL);
                root.addView(block, new LinearLayout.LayoutParams(-1, -2)); activity.get().setContentView(root); layout(root);
                String loading = ui.t("Generating interactive component…");
                assertTrue("首次挂载立即提示", shownText(block, loading));
                transport.emit(json("type", "ready")); render(transport, transport.latest()); layout(root);
                Button button = find(block, Button.class); assertTrue(button.isShown());
                int height = block.getHeight(); assertFalse(root.isLayoutRequested());
                for (boolean slow : new boolean[] {false, true}) {
                    // 模拟 Recycler 保留的边缘行：仍挂在父视图中，仅几何位置离开视口。
                    block.offsetTopAndBottom(-height - 50); root.getViewTreeObserver().dispatchOnPreDraw();
                    JSONObject unmount = transport.latest(); assertEquals("unmount", unmount.getString("type"));
                    assertFalse(button.isShown()); assertFalse("离屏不能触发整页布局", root.isLayoutRequested());
                    transport.emit(json("type", "done", "requestId", unmount.getLong("requestId"), "ok", true));
                    block.offsetTopAndBottom(height + 50); root.getViewTreeObserver().dispatchOnPreDraw(); drain();
                    JSONObject mount = transport.latest(); assertEquals("mount", mount.getString("type"));
                    assertFalse(button.isShown()); assertFalse("快速重挂不能为生成提示重排整页", root.isLayoutRequested());
                    if (slow) {
                        Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(300)); layout(root);
                        assertTrue(shownText(block, loading)); assertEquals(height, block.getHeight());
                    }
                    render(transport, mount);
                    if (!slow) assertFalse("相同已确认树不应触发整页重排", root.isLayoutRequested());
                    Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(300)); layout(root);
                    assertTrue(button.isShown()); assertEquals(height, block.getHeight()); assertFalse(shownText(block, loading));
                }
            } finally { ui.intelligentUI.reset(); }
        }
    }

    @Test public void remountDropsTheHeightOfAnObsoleteNotice() throws Exception {
        try (var activity = Robolectric.buildActivity(Activity.class).setup().visible()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en"); Transport transport = new Transport();
            host(ui.intelligentUI, new NativeIUIHost(activity.get(), new NativeIUIHost.Broker(() -> transport, new Clock())));
            try {
                NativeCodeBlock block = new NativeCodeBlock(ui, ui.text, 14);
                block.bindIntelligentUI(ui.intelligentUI.scope("ai", false, true, "fixture"), "iui:0", false, new NativeCodeBlock.Measurement());
                block.bind("intelligent-ui", SOURCE);
                LinearLayout root = new LinearLayout(activity.get()); root.setOrientation(LinearLayout.VERTICAL);
                root.addView(block, new LinearLayout.LayoutParams(-1, -2)); activity.get().setContentView(root); layout(root);
                transport.emit(json("type", "ready")); render(transport, transport.latest(), new JSONArray().put("shared")); layout(root);
                assertTrue(shownText(block, "Conflicting useValue")); int height = block.getHeight();
                root.removeView(block); JSONObject unmount = transport.latest();
                transport.emit(json("type", "done", "requestId", unmount.getLong("requestId"), "ok", true));
                root.addView(block); layout(root); assertEquals(height, block.getHeight());
                render(transport, transport.latest()); layout(root);
                assertTrue(find(block, Button.class).isShown()); assertFalse(shownText(block, "Conflicting useValue"));
                assertTrue("确认后不再保留旧提示的空白", block.getHeight() < height);
            } finally { ui.intelligentUI.reset(); }
        }
    }

    @Test public void cachedRendererIsDiscardedOnIdentityOrSourceChangeAndFailedRemount() throws Exception {
        for (String reason : new String[] {"scope", "source", "pending", "failure"}) try (var activity = Robolectric.buildActivity(Activity.class).setup().visible()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en"); Transport transport = new Transport();
            host(ui.intelligentUI, new NativeIUIHost(activity.get(), new NativeIUIHost.Broker(() -> transport, new Clock())));
            try {
                NativeCodeBlock.Measurement saved = new NativeCodeBlock.Measurement();
                NativeIUIContext context = ui.intelligentUI.scope("ai", false, true, "first");
                NativeCodeBlock block = new NativeCodeBlock(ui, ui.text, 14);
                block.bindIntelligentUI(context, "iui:0", false, saved); block.bind("intelligent-ui", SOURCE);
                LinearLayout root = new LinearLayout(activity.get()); root.addView(block);
                activity.get().setContentView(root); layout(root); started(transport, root);
                transport.emit(json("type", "ready")); render(transport, transport.latest()); layout(root);
                root.removeView(block); assertNotNull(find(block, NativeIUIRenderer.class));
                JSONObject unmount = transport.latest(); assertEquals("unmount", unmount.getString("type"));
                transport.emit(json("type", "done", "requestId", unmount.getLong("requestId"), "ok", true));
                if (reason.equals("failure")) {
                    root.addView(block); layout(root); JSONObject remount = transport.latest();
                    assertEquals("mount", remount.getString("type"));
                    transport.emit(response(remount, "error").put("phase", "render").put("message", "fixture failure").put("hard", true));
                    transport.emit(json("type", "done", "requestId", remount.getLong("requestId"), "ok", false)); layout(root);
                    assertEquals(View.VISIBLE, block.scroll.getVisibility()); assertEquals(SOURCE, block.code.getText().toString());
                } else {
                    block.bindIntelligentUI(reason.equals("scope") ? ui.intelligentUI.scope("ai", false, true, "second") : context,
                            "iui:0", reason.equals("pending"), saved);
                    block.bind("intelligent-ui", reason.equals("source") ? SOURCE + " // changed" : SOURCE);
                }
                assertNull(reason, find(block, NativeIUIRenderer.class));
            } finally { ui.intelligentUI.reset(); }
        }
    }

    @Test public void placeholderMeasurementDoesNotCrossSourceScopeBlockOrWidthAndDoesNotHighlightHiddenSource() throws Exception {
        try (var activity = Robolectric.buildActivity(Activity.class).setup().visible()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en"); Transport transport = new Transport();
            host(ui.intelligentUI, new NativeIUIHost(activity.get(), new NativeIUIHost.Broker(() -> transport, new Clock())));
            try {
                List<Runnable> syntax = new ArrayList<>();
                ui.syntax = new NativeSyntax(syntax::add, (language, source, dark) -> List.of(), () -> {});
                NativeCodeBlock.Measurement saved = new NativeCodeBlock.Measurement();
                NativeIUIContext context = ui.intelligentUI.scope("ai", false, true, "fixture-turn");
                LinearLayout root = new LinearLayout(activity.get()); root.setOrientation(LinearLayout.VERTICAL);
                NativeCodeBlock first = new NativeCodeBlock(ui, ui.text, 14);
                first.bindIntelligentUI(context, "iui:0", false, saved); first.bind("intelligent-ui", SOURCE);
                root.addView(first); activity.get().setContentView(root); layout(root); started(transport, root);
                transport.emit(json("type", "ready"));
                JSONObject request = transport.latest();
                JSONObject tree = json("type", "Text", "props", new JSONObject(), "children", new JSONArray().put("多行预览\n".repeat(10)));
                transport.emit(response(request, "render").put("revision", request.getInt("revision")).put("stateVersion", 1)
                        .put("tree", tree).put("scopeValues", new JSONObject()).put("scopeDefaults", new JSONObject()));
                transport.emit(json("type", "done", "requestId", request.getLong("requestId"), "ok", true));
                layout(root); int height = first.getHeight(); assertTrue(height > 150); assertTrue(syntax.isEmpty());
                root.removeView(first);
                NativeCodeBlock second = new NativeCodeBlock(ui, ui.text, 14); root.addView(second);
                second.bindIntelligentUI(context, "iui:0", false, saved); second.bind("intelligent-ui", SOURCE); layout(root);
                assertEquals(height, second.getHeight()); assertTrue(syntax.isEmpty());
                root.measure(View.MeasureSpec.makeMeasureSpec(300, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
                assertTrue("宽度改变时不能沿用旧测量", second.getMeasuredHeight() < height);
                layout(root); assertEquals(height, second.getHeight());
                second.sourceToggle.performClick(); layout(root); assertEquals(View.VISIBLE, second.scroll.getVisibility());
                assertEquals(SOURCE, second.code.getText().toString()); assertFalse(syntax.isEmpty());
                second.sourceToggle.performClick(); layout(root); assertEquals(height, second.getHeight());
                root.removeView(second);
                NativeCodeBlock unmounted = new NativeCodeBlock(ui, ui.text, 14);
                unmounted.bindIntelligentUI(context, "iui:0", false, saved);
                unmounted.bind("intelligent-ui", SOURCE + "\n// changed");
                unmounted.measure(View.MeasureSpec.makeMeasureSpec(360, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
                assertTrue("正文改变时不复用旧测量", unmounted.getMeasuredHeight() < height);
                // 失配的身份即使误用了同一个测量容器，也不能取出旧高度。
                for (boolean newScope : new boolean[] {false, true}) {
                    saved.record(360, height);
                    unmounted.bindIntelligentUI(newScope ? ui.intelligentUI.scope("ai", false, true, "another-turn") : context,
                            newScope ? "iui:0" : "iui:1", false, saved);
                    unmounted.bind("intelligent-ui", SOURCE + "\n// changed");
                    unmounted.measure(View.MeasureSpec.makeMeasureSpec(360, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
                    assertTrue(unmounted.getMeasuredHeight() < height);
                }
            } finally { ui.intelligentUI.reset(); }
        }
    }

    @Test @Config(sdk = {26, 35}) public void chatAssistantTypographyKeepsTheRealFormScopeEditableAndTransport() throws Exception {
        org.robolectric.RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        try (var activity = Robolectric.buildActivity(Activity.class).setup().visible()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en"); Transport transport = new Transport();
            host(ui.intelligentUI, new NativeIUIHost(activity.get(), new NativeIUIHost.Broker(() -> transport, new Clock())));
            LinearLayout root = ui.column(); NativeTypographyRuntime typography = new NativeTypographyRuntime();
            NativeAppearanceRuntime appearance = new NativeAppearanceRuntime(typography);
            java.util.Map<String, String> storage = new java.util.HashMap<>();
            NativeAppearancePreferences preferences = new NativeAppearancePreferences(new NativeAppearancePreferences.Storage() {
                public String read(String group) { return storage.get(group); }
                public boolean save(String group, String value) { storage.put(group, value); return true; }
            });
            appearance.refresh("light", new NativeTypographyPreferences.Snapshot("normal", 0), preferences.snapshot(),
                    NativeAppearanceSystem.Signals.defaults(), root.getResources().getConfiguration(), root.getResources().getDisplayMetrics(), 360, "en");
            try (NativeChatPresentation presentation = new NativeChatPresentation(root, ui, typography, appearance)) {
                String source = "Assistant paragraph.\n\n```intelligent-ui\n" + SOURCE + "\n```";
                NativeIUIContext context = ui.intelligentUI.scope("ai", false, true, "chat", "turn");
                NativeMessage message = new NativeMessage(ui, source, false, null, 0, false, ignored -> {});
                message.bindIntelligentUI(source, context); root.addView(message); activity.get().setContentView(root);
                for (int i = 0; i < 6; i++) layout(root);
                started(transport, root); transport.emit(json("type", "ready")); JSONObject mount = transport.latest();
                JSONObject tree = json("type", "Input", "props", json("label", "Local field", "value", "Initial value",
                        "onChange", json("__iui_handler__", HANDLER)), "children", new JSONArray());
                transport.emit(response(mount, "render").put("revision", mount.getInt("revision")).put("stateVersion", 1)
                        .put("tree", tree).put("scopeValues", new JSONObject()).put("scopeDefaults", new JSONObject()));
                transport.emit(json("type", "done", "requestId", mount.getLong("requestId"), "ok", true));
                for (int i = 0; i < 6; i++) layout(root);
                NativeIUIInput input = find(root, NativeIUIInput.class); assertNotNull(input);
                NativeIUIRenderer renderer = find(root, NativeIUIRenderer.class); NativeCodeBlock block = find(root, NativeCodeBlock.class);
                View markdown = message.content.getChildAt(0);
                input.setText("Local draft"); input.requestFocus(); input.setSelection(2, 6);
                android.text.Editable editable = input.getText(); Object composition = new Object();
                editable.setSpan(composition, 3, 5, android.text.Spanned.SPAN_COMPOSING); drain();
                int sent = transport.sent.size(); float inputSize = input.getTextSize();
                preferences.update("reading", json("reading_font", "serif", "reading_spacing", "relaxed", "reading_width", "narrow"));
                appearance.refresh("light", new NativeTypographyPreferences.Snapshot("large", 0), preferences.snapshot(),
                        NativeAppearanceSystem.Signals.defaults(), root.getResources().getConfiguration(), root.getResources().getDisplayMetrics(), 360, "en");
                for (int i = 0; i < 8; i++) layout(root);
                assertSame(markdown, message.content.getChildAt(0)); assertSame(block, find(root, NativeCodeBlock.class));
                assertSame(renderer, find(root, NativeIUIRenderer.class)); assertSame(input, find(root, NativeIUIInput.class));
                assertTrue(context.valid()); assertSame(editable, input.getText()); assertEquals("Local draft", editable.toString());
                assertEquals(2, input.getSelectionStart()); assertEquals(6, input.getSelectionEnd()); assertTrue(input.hasFocus());
                assertEquals(3, editable.getSpanStart(composition)); assertEquals(5, editable.getSpanEnd(composition));
                assertTrue("P3 IUI 输入消费共享大字而非缩放宿主", input.getTextSize() > inputSize);
                assertEquals(android.util.TypedValue.applyDimension(android.util.TypedValue.COMPLEX_UNIT_SP, 18,
                        input.getResources().getDisplayMetrics()), input.getTextSize(), .01f);
                assertEquals("排版不能重挂载、重放表单或调用引擎", sent, transport.sent.size());
                TextView paragraph = find(message.content, TextView.class); assertNotNull(paragraph);
                assertEquals("Assistant paragraph.", paragraph.getText().toString()); assertEquals(18, paragraph.getTextSize(), .01f);
            } finally { ui.intelligentUI.reset(); }
        }
    }

    @Test public void haltedErrorRemainsStableAcrossDrawsWithoutRequestingAnotherLayout() throws Exception {
        try (var activity = Robolectric.buildActivity(Activity.class).setup().visible()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en"); Transport transport = new Transport();
            NativeIUIHost host = new NativeIUIHost(activity.get(), new NativeIUIHost.Broker(() -> transport, new Clock())); host(ui.intelligentUI, host);
            try {
                LinearLayout root = NativeMarkdown.interactive(ui, "```intelligent-ui\n" + SOURCE + "\n```",
                        ui.intelligentUI.scope("ai", false, true, "fixture-turn"), false, ignored -> {});
                activity.get().setContentView(root); layout(root); started(transport, root);
                transport.emit(json("type", "ready")); JSONObject mount = transport.latest();
                transport.emit(response(mount, "error").put("phase", "render").put("message", "fixture failure").put("hard", true));
                transport.emit(json("type", "done", "requestId", mount.getLong("requestId"), "ok", false));
                layout(root); NativeCodeBlock block = find(root, NativeCodeBlock.class);
                assertEquals(View.VISIBLE, block.scroll.getVisibility()); assertNotNull(find(block, Button.class));
                int sent = transport.sent.size();
                for (int i = 0; i < 5; i++) {
                    root.getViewTreeObserver().dispatchOnPreDraw();
                    assertFalse("错误降级不能在每次绘制前重新请求布局", block.isLayoutRequested());
                }
                assertEquals(sent, transport.sent.size());
            } finally { ui.intelligentUI.reset(); }
        }
    }

    @Test @Config(sdk = {26, 35}) public void edgeParkingRetiresEditorWithoutRelayoutAndRemountDrawsItsReplacement() throws Exception {
        org.robolectric.RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        try (var activity = Robolectric.buildActivity(Activity.class).setup().visible()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en"); Transport transport = new Transport();
            host(ui.intelligentUI, new NativeIUIHost(activity.get(), new NativeIUIHost.Broker(() -> transport, new Clock())));
            android.graphics.Bitmap baseline = null;
            try {
                NativeCodeBlock block = new NativeCodeBlock(ui, ui.text, 14);
                block.bindIntelligentUI(ui.intelligentUI.scope("ai", false, true, "fixture"), "iui:0", false, new NativeCodeBlock.Measurement());
                block.bind("intelligent-ui", SOURCE);
                LinearLayout root = ui.column(); root.setFocusableInTouchMode(true); root.addView(block);
                activity.get().setContentView(root); assertTrue(root.requestFocus()); layout(root);
                transport.emit(json("type", "ready")); JSONObject mount = transport.latest();
                JSONObject tree = json("type", "Card", "props", json("title", "Project"), "children", new JSONArray()
                        .put(json("type", "Input", "props", json("label", "Project name", "value", "Component lab",
                                "onChange", json("__iui_handler__", HANDLER)), "children", new JSONArray()))
                        .put(json("type", "Text", "props", new JSONObject(), "children", new JSONArray().put("Tail"))));
                transport.emit(response(mount, "render").put("revision", mount.getInt("revision")).put("stateVersion", 1)
                        .put("tree", tree).put("scopeValues", new JSONObject()).put("scopeDefaults", new JSONObject()));
                transport.emit(json("type", "done", "requestId", mount.getLong("requestId"), "ok", true));
                layout(root); assertTrue(root.requestFocus()); layout(root);
                NativeIUIRenderer renderer = find(block, NativeIUIRenderer.class);
                NativeIUIInput previous = find(block, NativeIUIInput.class); assertNotNull(previous);
                baseline = drawn((View) previous.getParent()); int height = block.getHeight();
                block.offsetTopAndBottom(-height - 50); root.getViewTreeObserver().dispatchOnPreDraw();
                assertTrue(renderer.isParked()); assertNull(find(block, NativeIUIInput.class));
                assertFalse("退休编辑器不能在 preDraw 中触发整页重排", root.isLayoutRequested());
                JSONObject unmount = transport.latest(); assertEquals("unmount", unmount.getString("type"));
                transport.emit(json("type", "done", "requestId", unmount.getLong("requestId"), "ok", true));
                block.offsetTopAndBottom(height + 50); root.getViewTreeObserver().dispatchOnPreDraw(); drain();
                mount = transport.latest(); assertEquals("mount", mount.getString("type"));
                transport.emit(response(mount, "render").put("revision", mount.getInt("revision")).put("stateVersion", 1)
                        .put("tree", tree).put("scopeValues", new JSONObject()).put("scopeDefaults", new JSONObject()));
                transport.emit(json("type", "done", "requestId", mount.getLong("requestId"), "ok", true));
                Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(64));
                NativeIUIInput input = find(block, NativeIUIInput.class); assertNotNull(input); assertNotSame(previous, input);
                assertTrue(input.getGlobalVisibleRect(new android.graphics.Rect()));
                assertTrue(visibleLabel(block, "Project name").getGlobalVisibleRect(new android.graphics.Rect()));
                android.graphics.Bitmap restored = drawn((View) input.getParent());
                try {
                    assertEquals("字段宽度不能变化", baseline.getWidth(), restored.getWidth());
                    assertEquals("字段高度不能变化", baseline.getHeight(), restored.getHeight());
                    assertTrue("重挂的新编辑器及标签必须完成布局和绘制", baseline.sameAs(restored));
                } finally { restored.recycle(); }
                assertEquals(height, block.getHeight()); assertFalse(root.isLayoutRequested());
            } finally { if (baseline != null) baseline.recycle(); ui.intelligentUI.reset(); }
        }
    }

    @Test @Config(sdk = {26, 35}) public void cachedRecyclerRemountMeasuresAndDrawsRecreatedEditorsWithoutManualLayout() throws Exception {
        org.robolectric.RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        for (String kind : new String[] {"Input", "Textarea", "NumberInput"}) {
            try (var activity = Robolectric.buildActivity(Activity.class).setup().visible()) {
                NativeUi ui = new NativeUi(activity.get(), false, "en"); Transport transport = new Transport();
                host(ui.intelligentUI, new NativeIUIHost(activity.get(), new NativeIUIHost.Broker(() -> transport, new Clock())));
                NativeHistoryScroll.State state = new NativeHistoryScroll.State(); state.following = false;
                NativeMarkwonHistory history = new NativeMarkwonHistory(ui, state, ignored -> {});
                android.graphics.Bitmap baseline = null;
                try {
                    history.begin(); history.markdown("answer", "```intelligent-ui\n" + SOURCE + "\n```\n\n"
                            + ("尾部段落，用于将组件滚出视口。".repeat(40) + "\n\n").repeat(12),
                            ui.intelligentUI.scope("ai", false, true, "fixture-turn")); history.end();
                    activity.get().setContentView(history); NativeMarkwonHistoryTest.await(history);
                    assertTrue(history.probePosition(0)); layout(history); started(transport, history);
                    transport.emit(json("type", "ready"));
                    JSONObject tree = json("type", "Card", "props", json("title", "Project"), "children", new JSONArray().put(
                            json("type", "Row", "props", new JSONObject(), "children", new JSONArray()
                                    .put(json("type", kind, "props", json("label", "Project name", "value", kind.equals("NumberInput") ? 12 : "Component lab",
                                            "onChange", json("__iui_handler__", HANDLER)), "children", new JSONArray()))
                                    .put(json("type", "Slider", "props", json("label", "Capacity", "value", 50,
                                            "onChange", json("__iui_handler__", "g1:r1:h2")), "children", new JSONArray())))));
                    JSONObject mount = transport.latest();
                    transport.emit(response(mount, "render").put("revision", mount.getInt("revision")).put("stateVersion", 1)
                            .put("tree", tree).put("scopeValues", new JSONObject()).put("scopeDefaults", new JSONObject()));
                    transport.emit(json("type", "done", "requestId", mount.getLong("requestId"), "ok", true));
                    Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(64));
                    NativeCodeBlock block = find(history, NativeCodeBlock.class); assertNotNull(block);
                    NativeIUIRenderer renderer = find(block, NativeIUIRenderer.class);
                    NativeIUIInput previous = find(block, NativeIUIInput.class); assertNotNull(previous);
                    history.setFocusableInTouchMode(true); assertTrue(history.requestFocus());
                    Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(32));
                    View field = (View) previous.getParent(); baseline = drawn(field);
                    int height = block.getHeight();
                    for (int cycle = 0; cycle < 2; cycle++) {
                        history.scrollBy(0, height + history.getPaddingTop() + ui.dp(80)); layout(history);
                        assertFalse(block.isAttachedToWindow()); assertTrue("缓存行应保留无编辑器的外壳", renderer.isParked());
                        assertNull(find(block, NativeIUIInput.class));
                        JSONObject unmount = transport.latest(); assertEquals("unmount", unmount.getString("type"));
                        transport.emit(json("type", "done", "requestId", unmount.getLong("requestId"), "ok", true));
                        assertTrue(history.probePosition(0)); layout(history);
                        assertSame(block, find(history, NativeCodeBlock.class)); assertEquals(height, block.getHeight());
                        mount = transport.latest(); assertEquals("mount", mount.getString("type"));
                        transport.emit(response(mount, "render").put("revision", mount.getInt("revision")).put("stateVersion", 1)
                                .put("tree", tree).put("scopeValues", new JSONObject()).put("scopeDefaults", new JSONObject()));
                        transport.emit(json("type", "done", "requestId", mount.getLong("requestId"), "ok", true));
                        // 新树回包后只走窗口调度，不手动 measure/layout 掩盖缓存测量问题。
                        Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(64));
                        NativeIUIInput input = find(block, NativeIUIInput.class); assertNotNull(input); assertNotSame(previous, input);
                        assertTrue("重建输入框必须有可见区域：" + kind, input.getGlobalVisibleRect(new android.graphics.Rect()));
                        assertTrue(visibleLabel(block, "Project name").getGlobalVisibleRect(new android.graphics.Rect()));
                        android.graphics.Bitmap restored = drawn((View) input.getParent());
                        try { assertTrue("标签、输入值和边框必须恢复绘制：" + kind, baseline.sameAs(restored)); }
                        finally { restored.recycle(); }
                        assertEquals(height, block.getHeight()); assertFalse(state.following); previous = input;
                    }
                } finally { if (baseline != null) baseline.recycle(); history.dispose(); ui.intelligentUI.reset(); }
            }
        }
    }

    private static android.graphics.Bitmap drawn(View view) {
        assertTrue("控件必须经过真实窗口测量", view.getWidth() > 0 && view.getHeight() > 0);
        android.graphics.Bitmap bitmap = android.graphics.Bitmap.createBitmap(view.getWidth(), view.getHeight(), android.graphics.Bitmap.Config.ARGB_8888);
        view.draw(new android.graphics.Canvas(bitmap)); return bitmap;
    }

    private static android.widget.TextView visibleLabel(View root, String label) {
        ArrayList<View> views = new ArrayList<>(); root.findViewsWithText(views, label, View.FIND_VIEWS_WITH_TEXT);
        for (View view : views) if (view instanceof android.widget.TextView text && text.getText().toString().equals(label) && text.isShown()) return text;
        throw new AssertionError("未找到可见控件：" + label);
    }
    private static void tapInHistory(NativeMarkwonHistory history, View target) {
        android.graphics.Rect bounds = new android.graphics.Rect(); assertTrue(target.getGlobalVisibleRect(bounds));
        int[] origin = new int[2]; history.getLocationOnScreen(origin); bounds.offset(-origin[0], -origin[1]);
        long down = android.os.SystemClock.uptimeMillis();
        for (int action : new int[] {android.view.MotionEvent.ACTION_DOWN, android.view.MotionEvent.ACTION_UP}) {
            android.view.MotionEvent event = android.view.MotionEvent.obtain(down, down + (action == android.view.MotionEvent.ACTION_DOWN ? 0 : 16),
                    action, bounds.exactCenterX(), bounds.exactCenterY(), 0);
            event.setSource(android.view.InputDevice.SOURCE_TOUCHSCREEN);
            try { assertTrue(history.dispatchTouchEvent(event)); } finally { event.recycle(); }
            // DOWN 后也走真实窗口布局，不能以固定的控件坐标掩盖焦点滚动。
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(32));
        }
    }

    @Test @Config(sdk = {26, 35}) public void recyclerTouchesKeepSegmentsStationaryAndActuallyShowSelectOptions() throws Exception {
        try (var activity = Robolectric.buildActivity(Activity.class).setup().visible()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en"); Transport transport = new Transport();
            host(ui.intelligentUI, new NativeIUIHost(activity.get(), new NativeIUIHost.Broker(() -> transport, new Clock())));
            NativeHistoryScroll.State state = new NativeHistoryScroll.State(); state.following = true;
            NativeMarkwonHistory history = new NativeMarkwonHistory(ui, state, ignored -> {});
            try {
                history.begin(); history.markdown("answer", "```intelligent-ui\n" + SOURCE + "\n```\n",
                        ui.intelligentUI.scope("ai", false, true, "fixture-turn")); history.end();
                activity.get().setContentView(history); NativeMarkwonHistoryTest.await(history); started(transport, history);
                assertTrue(history.isInTouchMode());
                transport.emit(json("type", "ready")); JSONObject mount = transport.latest();
                JSONArray options = new JSONArray().put("one").put("two").put("three");
                JSONObject segmented = json("type", "Segmented", "props", json("label", "Tabs", "value", "one", "options", options,
                        "onChange", json("__iui_handler__", HANDLER)), "children", new JSONArray());
                JSONObject select = json("type", "Select", "props", json("label", "Plan", "value", "one", "options", options,
                        "onChange", json("__iui_handler__", HANDLER)), "children", new JSONArray());
                JSONObject tree = json("type", "Stack", "props", new JSONObject(), "children", new JSONArray()
                        .put(json("type", "Text", "props", new JSONObject(), "children", new JSONArray().put("Earlier content\n".repeat(50))))
                        .put(segmented).put(select));
                transport.emit(response(mount, "render").put("revision", mount.getInt("revision")).put("stateVersion", 1)
                        .put("tree", tree).put("scopeValues", new JSONObject()).put("scopeDefaults", new JSONObject()));
                transport.emit(json("type", "done", "requestId", mount.getLong("requestId"), "ok", true));
                Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(64));
                NativeCodeBlock block = find(history, NativeCodeBlock.class); assertNotNull(block);
                android.widget.TextView tab = visibleLabel(block, "three");
                android.graphics.Rect before = new android.graphics.Rect(); assertTrue(tab.getGlobalVisibleRect(before));
                int offset = history.computeVerticalScrollOffset(); tapInHistory(history, tab);
                android.graphics.Rect after = new android.graphics.Rect(); assertTrue(tab.getGlobalVisibleRect(after));
                assertEquals("选中 tabs 不能让聊天列表发生焦点滚动", before, after);
                assertEquals(offset, history.computeVerticalScrollOffset()); assertTrue(state.following);
                assertTrue(tab.createAccessibilityNodeInfo().isChecked()); assertEquals("event", transport.latest().getString("type"));
                JSONObject event = transport.latest();
                transport.emit(response(event, "commit").put("stateVersion", 2)
                        .put("scopeValues", new JSONObject()).put("scopeDefaults", new JSONObject()));
                Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(32));
                assertTrue("commit 到达而新树未绑定时，tabs 不能退回旧选项", tab.createAccessibilityNodeInfo().isChecked());
                assertTrue(tab.getGlobalVisibleRect(after)); assertEquals(before, after);
                assertEquals(offset, history.computeVerticalScrollOffset());
                segmented.getJSONObject("props").put("value", "three");
                transport.emit(response(event, "render").put("revision", mount.getInt("revision")).put("stateVersion", 2)
                        .put("ackSeq", event.getLong("eventSeq")).put("tree", tree)
                        .put("scopeValues", new JSONObject()).put("scopeDefaults", new JSONObject()));
                transport.emit(json("type", "done", "requestId", event.getLong("requestId"), "ok", true));
                Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(32));
                assertTrue(tab.createAccessibilityNodeInfo().isChecked()); assertTrue(tab.createAccessibilityNodeInfo().isEnabled());
                assertTrue(tab.getGlobalVisibleRect(after)); assertEquals(before, after);
                assertEquals(offset, history.computeVerticalScrollOffset()); assertTrue(state.following);
                tapInHistory(history, find(block, Button.class));
                android.widget.ScrollView menu = find(block, android.widget.ScrollView.class); assertNotNull(menu);
                assertTrue("菜单必须在真实聊天窗口内可见", menu.getGlobalVisibleRect(new android.graphics.Rect()));
                assertTrue(visibleLabel(menu, "three").getGlobalVisibleRect(new android.graphics.Rect()));
            } finally { history.dispose(); ui.intelligentUI.reset(); }
        }
    }

    @Test public void markwonCompletionDoesNotDisableAnAlreadyCommittedClosedFence() throws Exception {
        try (var activity = Robolectric.buildActivity(Activity.class).setup().visible()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en"); Transport transport = new Transport();
            NativeIUIHost host = new NativeIUIHost(activity.get(), new NativeIUIHost.Broker(() -> transport, new Clock())); host(ui.intelligentUI, host);
            NativeMarkwonHistory history = new NativeMarkwonHistory(ui, new NativeHistoryScroll.State(), ignored -> {});
            try {
                String markdown = "```intelligent-ui\n" + SOURCE + "\n```\n";
                history.begin(); history.markdown("answer", markdown, ui.intelligentUI.scope("ai", true, false, "fixture-turn")); history.end();
                activity.get().setContentView(history); NativeMarkwonHistoryTest.await(history); started(transport, history);
                transport.emit(json("type", "ready")); render(transport, transport.latest()); layout(history);
                NativeCodeBlock block = find(history, NativeCodeBlock.class); Button button = find(block, Button.class); assertNotNull(button); assertTrue(button.isEnabled());
                int before = transport.sent.size();
                history.begin(); history.markdown("answer", markdown, ui.intelligentUI.scope("ai", false, true, "fixture-turn")); history.end();
                NativeMarkwonHistoryTest.await(history);
                assertSame(block, find(history, NativeCodeBlock.class)); assertSame(button, find(block, Button.class)); assertTrue(button.isEnabled());
                assertEquals(before, transport.sent.size()); button.performClick(); assertEquals("event", transport.latest().getString("type"));
            } finally { history.dispose(); ui.intelligentUI.reset(); }
        }
    }

    @Test public void completedClosedFenceKeepsTheExistingTreeAndControlsEnabled() throws Exception {
        try (var activity = Robolectric.buildActivity(Activity.class).setup().visible()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en"); Transport transport = new Transport();
            NativeIUIHost host = new NativeIUIHost(activity.get(), new NativeIUIHost.Broker(() -> transport, new Clock())); host(ui.intelligentUI, host);
            try {
                String markdown = "```intelligent-ui\n" + SOURCE + "\n```\n";
                LinearLayout root = NativeMarkdown.interactive(ui, markdown, ui.intelligentUI.scope("ai", true, false, "fixture-turn"), false, ignored -> {});
                activity.get().setContentView(root); layout(root); started(transport, root); transport.emit(json("type", "ready")); render(transport, transport.latest()); layout(root);
                NativeCodeBlock block = find(root, NativeCodeBlock.class); Button button = find(block, Button.class); assertTrue(button.isEnabled());
                int before = transport.sent.size();
                NativeMarkdown.bind(root, markdown, ui.intelligentUI.scope("ai", false, true, "fixture-turn")); layout(root);
                assertSame(block, find(root, NativeCodeBlock.class)); assertSame(button, find(block, Button.class));
                assertTrue(button.isEnabled()); assertEquals(before, transport.sent.size());
                button.performClick(); assertEquals("event", transport.latest().getString("type"));
            } finally { ui.intelligentUI.reset(); }
        }
    }
}
