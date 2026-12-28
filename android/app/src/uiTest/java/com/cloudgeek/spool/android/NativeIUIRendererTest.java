package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.text.Editable;
import android.view.InputDevice;
import android.view.KeyEvent;
import android.view.MotionEvent;
import android.view.View;
import android.view.ViewGroup;
import android.view.accessibility.AccessibilityNodeInfo;
import android.view.inputmethod.BaseInputConnection;
import android.view.inputmethod.EditorInfo;
import android.view.inputmethod.InputConnection;
import android.widget.Button;
import android.widget.EditText;
import android.widget.HorizontalScrollView;
import android.widget.LinearLayout;
import android.widget.SeekBar;
import android.widget.TextView;
import androidx.core.view.accessibility.AccessibilityNodeInfoCompat;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.After;
import org.junit.Before;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.Shadows;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;

/** 生产渲染器的原生行为测试；合成树不连接服务或访问真实应用数据。 */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = 35)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeIUIRendererTest {
    private ActivityController<Activity> activity;
    private NativeUi ui;
    private NativeIUIRenderer renderer;
    private final ArrayList<JSONArray> calls = new ArrayList<>();
    private final ArrayList<String> handlers = new ArrayList<>();
    private long version;
    private boolean accept;

    @Before public void start() {
        RuntimeEnvironment.setQualifiers("w320dp-h800dp-mdpi");
        activity = Robolectric.buildActivity(Activity.class).setup();
        ui = new NativeUi(activity.get(), false);
        accept = true; version = 0;
        renderer = create(ui);
        activity.get().setContentView(renderer);
    }
    private NativeIUIRenderer create(NativeUi palette) {
        return new NativeIUIRenderer(palette, (handler, args) -> {
            handlers.add(handler); calls.add(args); return accept ? calls.size() : 0;
        });
    }
    @After public void stop() { renderer.close(); activity.close(); }
    private static JSONObject handler(String id) throws Exception { return new JSONObject().put("__iui_handler__", id); }
    private static JSONObject node(String type, JSONObject props, Object... children) throws Exception {
        JSONArray list = new JSONArray(); for (Object child : children) list.put(child);
        return new JSONObject().put("type", type).put("props", props).put("children", list);
    }
    private static JSONObject props(Object value) throws Exception {
        return new JSONObject().put("value", value).put("onChange", handler("change"));
    }
    private void render(JSONObject tree, long ack) throws Exception {
        renderer.handle(new JSONObject().put("type", "render").put("tree", tree).put("stateVersion", ++version).put("ackSeq", ack));
        measure(renderer, 320);
    }
    private static void measure(View view, int width) {
        view.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
        view.layout(0, 0, width, view.getMeasuredHeight());
    }
    private void frame() { Shadows.shadowOf(android.os.Looper.getMainLooper()).idleFor(Duration.ofMillis(32)); }
    private static <T extends View> T descendant(View root, Class<T> type) {
        if (type.isInstance(root)) return type.cast(root);
        if (root instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
            T child = descendant(((ViewGroup) root).getChildAt(i), type); if (child != null) return child;
        }
        return null;
    }
    private static List<TextView> texts(View root) {
        ArrayList<TextView> result = new ArrayList<>();
        if (root instanceof TextView) result.add((TextView) root);
        if (root instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) result.addAll(texts(((ViewGroup) root).getChildAt(i)));
        return result;
    }
    private static TextView textView(View root, String text) {
        for (TextView view : texts(root)) if (view.getVisibility() == View.VISIBLE && view.getText().toString().equals(text)) return view;
        throw new AssertionError("Text not found: " + text);
    }
    private static boolean visibleText(View root, String text) {
        for (TextView view : texts(root)) if (view.getVisibility() == View.VISIBLE && view.getText().toString().equals(text)) return true;
        return false;
    }
    private static TextView choiceView(View root, String text) {
        for (TextView view : texts(root)) if (view.getText().toString().equals(text) && view.createAccessibilityNodeInfo().isCheckable()) return view;
        throw new AssertionError("Choice not found: " + text);
    }
    private static void key(View target, int key) {
        target.dispatchKeyEvent(new KeyEvent(KeyEvent.ACTION_DOWN, key));
        target.dispatchKeyEvent(new KeyEvent(KeyEvent.ACTION_UP, key));
    }
    private void inputMode(boolean touch) {
        // 直接分发不会经过 ViewRoot 的输入阶段，显式模拟真实触屏／键盘的模式切换。
        Object root = org.robolectric.util.ReflectionHelpers.callInstanceMethod(renderer, "getViewRootImpl");
        org.robolectric.util.ReflectionHelpers.callInstanceMethod(root, "ensureTouchMode",
                org.robolectric.util.ReflectionHelpers.ClassParameter.from(boolean.class, touch));
    }
    private void touch(View target, int endAction) {
        inputMode(true);
        android.graphics.Rect bounds = new android.graphics.Rect(0, 0, target.getWidth(), target.getHeight());
        renderer.offsetDescendantRectToMyCoords(target, bounds);
        long down = android.os.SystemClock.uptimeMillis();
        for (int action : new int[] {MotionEvent.ACTION_DOWN, endAction}) {
            MotionEvent event = MotionEvent.obtain(down, down + (action == MotionEvent.ACTION_DOWN ? 0 : 16), action, bounds.exactCenterX(), bounds.exactCenterY(), 0);
            event.setSource(InputDevice.SOURCE_TOUCHSCREEN);
            try { assertTrue("真实触摸应到达控件", renderer.dispatchTouchEvent(event)); }
            finally { event.recycle(); }
        }
        frame();
    }
    private void tap(View target) { touch(target, MotionEvent.ACTION_UP); }
    private static String feedback() { return "This input was not applied. The last saved value is shown."; }

    @Test @Config(sdk = {26, 35}) public void coreControlsUseIuiTypographySpacingAndThemeInks() throws Exception {
        for (boolean dark : new boolean[] {false, true}) {
            renderer.close(); ui = new NativeUi(activity.get(), dark);
            NativeAppearanceSnapshot appearance = NativeCodePresentation.defaults(ui);
            ui.refreshPresentation(appearance, ui.locale);
            renderer = create(ui); activity.get().setContentView(renderer);
            render(node("Stack", new JSONObject(), node("Text", new JSONObject(), "Body"),
                    node("Text", new JSONObject().put("variant", "muted"), "Muted"),
                    node("Card", new JSONObject().put("title", "Card title").put("subtitle", "Caption"),
                            node("Button", new JSONObject().put("variant", "primary").put("onClick", handler("apply")), "Apply")),
                    node("Stat", new JSONObject().put("label", "Count").put("value", 128).put("delta", "+6%")),
                    node("Badge", new JSONObject().put("tone", "success"), "Ready"),
                    node("Badge", new JSONObject().put("tone", "warning"), "Review"),
                    node("Input", props("saved").put("label", "Name")),
                    node("Slider", props(50).put("label", "Capacity").put("unit", "%"))), 0);
            // 每种控件保留正式共享角色，不另设 IUI 私有数字字阶。
            assertEquals(NativeTypography.resolve("text.body", appearance.textSize).fontSizeSp, textView(renderer, "Body").getTextSize(), .01f);
            assertEquals(NativeTypography.resolve("text.secondary", appearance.textSize).fontSizeSp, textView(renderer, "Muted").getTextSize(), .01f);
            assertEquals(NativeTypography.resolve("text.heading.sm", appearance.textSize).fontSizeSp, textView(renderer, "Card title").getTextSize(), .01f);
            assertEquals(NativeTypography.resolve("text.secondary", appearance.textSize).fontSizeSp, textView(renderer, "Caption").getTextSize(), .01f);
            assertEquals(NativeTypography.resolve("text.meta", appearance.textSize).fontSizeSp, textView(renderer, "+6%").getTextSize(), .01f);
            // 状态墨色沿用 Web 的正式 IUI 派生色，不再固定旧私有 Badge 色值。
            NativeIUIPalette tones = new NativeIUIPalette(appearance);
            for (String[] badge : new String[][] {{"Ready", "success"}, {"Review", "warning"}}) {
                int ink = textView(renderer, badge[0]).getCurrentTextColor();
                assertEquals(tones.foreground(badge[1]), ink);
                for (int background : new int[] {appearance.palette.surface, appearance.palette.elevated,
                        appearance.palette.input, tones.soft(badge[1])})
                    assertTrue("状态文字在正式主题背景上保持可读", androidx.core.graphics.ColorUtils.calculateContrast(ink, background)
                            >= NativePaletteRules.minimumTextContrast);
            }
            Button apply = (Button) textView(renderer, "Apply");
            assertEquals(NativeTypography.resolve("text.ui", appearance.textSize).fontSizeSp, apply.getTextSize(), .01f);
            assertEquals(appearance.palette.onPrimary, apply.getCurrentTextColor()); assertTrue(apply.getHeight() >= 34);
            EditText input = descendant(renderer, EditText.class); assertEquals(16, input.getTextSize(), .01f); assertTrue(input.getHeight() >= 34);
            TextView label = textView(renderer, "Name"); assertEquals(5, input.getTop() - label.getBottom());
            TextView capacity = textView(renderer, "Capacity"), reading = textView(renderer, "50 %");
            assertSame(capacity.getParent(), reading.getParent()); assertTrue(reading.getLeft() >= capacity.getRight());
            fit(renderer); assertTrue(calls.isEmpty());
        }
    }

    @Test public void toneCardsKeepTheirPaintAndHeaderGeometryStableAcrossFrames() throws Exception {
        for (String tone : new String[] {"info", "warning", ""}) {
            render(node("Card", new JSONObject().put("title", "Title").put("subtitle", "Caption").put("tone", tone),
                    node("Text", new JSONObject(), "Body")), 0);
            View card = renderer.getChildAt(0); android.widget.ImageView icon = descendant(card, android.widget.ImageView.class);
            assertEquals(tone.isEmpty() ? View.GONE : View.VISIBLE, icon.getVisibility());
            if (!tone.isEmpty()) { assertEquals(26, icon.getWidth()); assertEquals(26, icon.getHeight()); }
            Bitmap first = Bitmap.createBitmap(card.getWidth(), card.getHeight(), Bitmap.Config.ARGB_8888);
            Bitmap next = Bitmap.createBitmap(card.getWidth(), card.getHeight(), Bitmap.Config.ARGB_8888);
            try {
                card.draw(new Canvas(first)); card.draw(new Canvas(next));
                assertTrue("重复绘制不能改变卡片渐变和色条：" + tone, first.sameAs(next));
            } finally { first.recycle(); next.recycle(); }
        }
    }

    @Test public void rowFlexItemsAndSegmentsFillAvailableSpaceAndWrapWithinTheirContainer() throws Exception {
        JSONObject stats = node("Row", new JSONObject(), node("Stat", new JSONObject().put("label", "First").put("value", 1)),
                node("Stat", new JSONObject().put("label", "Second").put("value", 2)), node("Stat", new JSONObject().put("label", "Third").put("value", 3)));
        render(stats, 0); measure(renderer, 430);
        View first = (View) textView(renderer, "First").getParent(), second = (View) textView(renderer, "Second").getParent(), third = (View) textView(renderer, "Third").getParent();
        assertTrue(Math.abs(first.getWidth() - third.getWidth()) <= 1); assertEquals(430, third.getRight());
        assertEquals(12, second.getLeft() - first.getRight());
        measure(renderer, 280); assertEquals(first.getTop(), second.getTop()); assertTrue(third.getTop() > first.getBottom()); assertEquals(280, third.getWidth());
        render(node("Segmented", props("one").put("options", new JSONArray().put("one").put("two").put("three"))), 0);
        TextView one = textView(renderer, "one"), two = textView(renderer, "two"), three = textView(renderer, "three");
        ViewGroup group = (ViewGroup) one.getParent();
        assertTrue(Math.abs(one.getWidth() - three.getWidth()) <= 1); assertEquals(4, two.getLeft() - one.getRight());
        assertEquals(group.getWidth() - group.getPaddingRight(), three.getRight()); fit(renderer);
        one.performClick(); assertTrue(calls.isEmpty()); two.performClick(); assertEquals("two", calls.get(0).getString(0));
    }

    @Test public void flowGeometryStaysBoundedAfterChildRemovalAdditionAndRepeatedResize() throws Exception {
        JSONObject row = node("Row", new JSONObject().put("gap", "sm"),
                node("Text", new JSONObject(), "First"), node("Text", new JSONObject(), "Second"), node("Text", new JSONObject(), "Third"));
        render(row, 0);
        row.getJSONArray("children").remove(1); render(row, 0);
        row.getJSONArray("children").put(node("Text", new JSONObject(), "Added")); render(row, 0);
        for (boolean wrap : new boolean[] {true, false}) {
            row.getJSONObject("props").put("wrap", wrap); render(row, 0);
            for (int width : new int[] {35, 320, 35, 320}) {
                measure(renderer, width);
                TextView first = textView(renderer, "First"), third = textView(renderer, "Third"), added = textView(renderer, "Added");
                ViewGroup flow = (ViewGroup) first.getParent();
                assertEquals(3, flow.getChildCount());
                assertTrue(first.getLeft() <= third.getLeft() || first.getTop() < third.getTop());
                assertTrue(third.getLeft() <= added.getLeft() || third.getTop() < added.getTop());
                for (View child : new View[] {first, third, added}) {
                    assertTrue(child.getLeft() >= flow.getPaddingLeft());
                    assertTrue(child.getRight() <= flow.getWidth() - flow.getPaddingRight());
                    assertTrue(child.getBottom() <= flow.getHeight() - flow.getPaddingBottom());
                }
            }
        }
    }

    @Test @Config(sdk = {26, 35}) public void touchChoicesDoNotMoveKeyboardFocusWhileSelectingOrOpeningMenus() throws Exception {
        activity.visible(); inputMode(true); assertTrue(renderer.isInTouchMode());
        for (String kind : new String[] {"Segmented", "Select", "RadioGroup", "CheckboxGroup", "Checkbox", "Switch"}) {
            calls.clear(); handlers.clear();
            JSONObject p = props(kind.equals("CheckboxGroup") ? new JSONArray().put("one") : "one")
                    .put("label", "Choice").put("options", new JSONArray().put("one").put("two").put("three"));
            render(node("Stack", new JSONObject(), node("Input", props("").put("label", "Anchor")), node(kind, p)), 0);
            View anchor = descendant(renderer, NativeIUIInput.class); assertTrue(anchor.requestFocus()); frame();
            if (kind.equals("Select")) {
                tap(textView(renderer, "one"));
                assertSame("触摸展开菜单不能将键盘焦点移到选项", anchor, renderer.findFocus());
                assertTrue("展开后选项应经过窗口布局并真正可见", choiceView(renderer, "three").getGlobalVisibleRect(new android.graphics.Rect()));
            }
            TextView choice = choiceView(renderer, kind.equals("Checkbox") || kind.equals("Switch") ? "Choice" : "three");
            android.graphics.Rect before = new android.graphics.Rect(); assertTrue(choice.getGlobalVisibleRect(before));
            tap(choice);
            assertEquals("首次触摸应完成选择：" + kind, 1, calls.size());
            assertSame("触摸选择不应触发父列表的焦点滚动：" + kind, anchor, renderer.findFocus());
            if (!kind.equals("Select")) {
                android.graphics.Rect after = new android.graphics.Rect(); assertTrue(choice.getGlobalVisibleRect(after));
                assertEquals("选中状态不能改变控件的屏幕位置：" + kind, before, after);
            }
        }
    }

    @Test @Config(sdk = {26, 35}) public void choicesSelectOnTheirFirstTouchWithoutDroppingKeyboardOrPendingGuards() throws Exception {
        activity.visible(); inputMode(true); assertTrue(renderer.isInTouchMode());
        for (String kind : new String[] {"Segmented", "Select", "RadioGroup", "CheckboxGroup", "Checkbox", "Switch"}) {
            calls.clear(); handlers.clear();
            JSONObject p = props(kind.equals("CheckboxGroup") ? new JSONArray().put("one") : "one")
                    .put("label", "Choice").put("options", new JSONArray().put("one").put("two").put("three"));
            JSONObject tree = node("Stack", new JSONObject(), node("Input", props("").put("label", "Anchor")), node(kind, p));
            render(tree, 0);
            assertTrue(descendant(renderer, NativeIUIInput.class).requestFocus());
            boolean toggle = kind.equals("Checkbox") || kind.equals("Switch");
            if (kind.equals("Select")) { tap(textView(renderer, "one")); measure(renderer, 320); }
            TextView choice = choiceView(renderer, toggle ? "Choice" : "three");
            assertFalse("首次点击前目标没有焦点：" + kind, choice.hasFocus());
            tap(choice);
            assertEquals("第一次触摸就应提交选中值：" + kind, 1, calls.size());
            if (toggle) assertTrue(calls.get(0).getBoolean(0));
            else if (kind.equals("CheckboxGroup")) assertEquals("[\"one\",\"three\"]", calls.get(0).getJSONArray(0).toString());
            else assertEquals("three", calls.get(0).getString(0));
            assertTrue(choice.createAccessibilityNodeInfo().isChecked());
            if (kind.equals("Select")) assertFalse(choice.isShown());
            else { tap(choice); assertEquals("等待确认时仍然只能有一笔事件", 1, calls.size()); }
            Object saved = toggle ? true : kind.equals("CheckboxGroup") ? new JSONArray().put("one").put("three") : "three";
            p.put(toggle ? "checked" : "value", saved); render(tree, 1);
            if (!kind.equals("Select")) {
                assertTrue(choice.requestFocusFromTouch()); key(choice, KeyEvent.KEYCODE_SPACE);
                assertEquals(toggle || kind.equals("CheckboxGroup") ? 2 : 1, calls.size());
            }
        }
    }

    @Test public void cancelledChoiceTouchDoesNotSubmitAndSelectMenusHaveNoExtraSourceRow() throws Exception {
        activity.visible(); inputMode(true); assertTrue(renderer.isInTouchMode());
        render(node("Segmented", props("one").put("options", new JSONArray().put("one").put("two").put("three"))), 0);
        TextView three = choiceView(renderer, "three"); touch(three, MotionEvent.ACTION_CANCEL);
        assertTrue(calls.isEmpty()); assertFalse(three.createAccessibilityNodeInfo().isChecked());
        render(node("Select", props("one").put("label", "Plan").put("options", new JSONArray().put("one").put("two").put("three"))), 0);
        tap(descendant(renderer, Button.class)); measure(renderer, 320);
        assertFalse("菜单不重复显示外层已有的交互组件标题", visibleText(renderer, ui.t("Interactive component")));
        android.widget.ScrollView menu = descendant(renderer, android.widget.ScrollView.class); assertNotNull(menu);
        assertEquals(3, texts(menu).size()); assertTrue(menu.getHeight() > 0 && menu.getHeight() <= ui.dp(256));
        for (String option : new String[] {"one", "two", "three"}) assertTrue(choiceView(menu, option).isShown());
    }

    @Test public void selectedMenuOptionKeepsItsBoxAndShowsSelectionInkUntilAcknowledged() throws Exception {
        JSONArray options = new JSONArray().put("one").put("two");
        render(node("Select", props("one").put("label", "Plan").put("options", options)), 0);
        Button trigger = descendant(renderer, Button.class); assertTrue(trigger.getHeight() >= 34); trigger.performClick(); measure(renderer, 320);
        TextView one = choiceView(renderer, "one"), two = choiceView(renderer, "two"); int width = one.getWidth(), height = one.getHeight();
        assertEquals(2, two.getTop() - one.getBottom());
        Bitmap bitmap = Bitmap.createBitmap(width, height, Bitmap.Config.ARGB_8888);
        try {
            one.draw(new Canvas(bitmap)); assertEquals(ui.controlHover, bitmap.getPixel(width / 2, height / 2));
            int mark = 0;
            for (int y = 0; y < height; y++) for (int x = width - 24; x < width - 10; x++)
                if (bitmap.getPixel(x, y) == ui.text) mark++;
            assertTrue("选中选项应有独立的勾选图标，而不只改变颜色", mark > 0);
        } finally { bitmap.recycle(); }
        two.performClick(); render(node("Select", props("two").put("label", "Plan").put("options", options)), 1);
        trigger.performClick(); measure(renderer, 320);
        assertSame(one, choiceView(renderer, "one")); assertSame(two, choiceView(renderer, "two"));
        assertEquals(width, two.getWidth()); assertEquals(height, two.getHeight()); assertTrue(two.createAccessibilityNodeInfo().isChecked());
    }

    @Test public void allTwentyOneTypesBindOnlyPublishedProps() throws Exception {
        JSONArray data = new JSONArray().put(new JSONObject().put("label", "one").put("value", 1));
        ArrayList<JSONObject> all = new ArrayList<>();
        for (String type : NativeIUIRenderer.TYPES) {
            JSONObject p = props(type.equals("CheckboxGroup") ? new JSONArray().put("one") : "one")
                    .put("checked", true).put("onClick", handler("click")).put("label", type).put("title", "Chart")
                    .put("options", new JSONArray().put("one").put("two")).put("data", data)
                    .put("columns", new JSONArray().put(new JSONObject().put("key", "name").put("label", "Name")))
                    .put("rows", new JSONArray().put(new JSONObject().put("name", "literal <script>")))
                    .put("href", "javascript:bad()").put("style", "position:fixed").put("className", "bad");
            all.add(node(type, p, "literal <b>text</b>"));
        }
        assertEquals(21, all.size());
        render(node("Stack", new JSONObject(), all.toArray()), 0);
        assertEquals(0, calls.size());
        assertNotNull(textView(renderer, "literal <script>"));
        assertNotNull(textView(renderer, "literal <b>text</b>"));
        assertNull(descendant(renderer, android.webkit.WebView.class));
        for (TextView view : texts(renderer)) assertNull(view.getMovementMethod() instanceof android.text.method.LinkMovementMethod ? view.getMovementMethod() : null);
    }

    @Test @Config(sdk = {26, 28}) public void headingsAndTableHeadersRemainAccessibleOnMinimumSdk() throws Exception {
        JSONObject heading = node("Text", new JSONObject().put("variant", "heading"), "Title");
        JSONObject tree = node("Stack", new JSONObject(), heading, node("Text", new JSONObject().put("variant", "subheading"), "Subtitle"),
                node("Table", new JSONObject().put("columns", new JSONArray().put(new JSONObject().put("key", "name").put("label", "Name")))
                        .put("rows", new JSONArray().put(new JSONObject().put("name", "Body")))));
        render(tree, 0);
        TextView title = textView(renderer, "Title");
        for (String label : new String[] {"Title", "Subtitle", "Name"})
            assertTrue(AccessibilityNodeInfoCompat.wrap(textView(renderer, label).createAccessibilityNodeInfo()).isHeading());
        assertFalse(AccessibilityNodeInfoCompat.wrap(textView(renderer, "Body").createAccessibilityNodeInfo()).isHeading());
        heading.getJSONObject("props").put("variant", "muted"); render(tree, 0);
        assertSame(title, textView(renderer, "Title"));
        assertFalse(AccessibilityNodeInfoCompat.wrap(title.createAccessibilityNodeInfo()).isHeading());
        assertTrue(calls.isEmpty());
    }

    @Test public void treeQuotaCountsSharedJsonBytesInsteadOfTransportEscaping() throws Exception {
        int limit = 256 * 1024;
        NativeIUIRenderer.validate("/".repeat(150000));
        String canonical = "{\"type\":\"Stack\",\"props\":{\"payload\":\"\",\"numbers\":[10000000,1e+23,0]},\"children\":[]}";
        JSONObject tree = new JSONObject(canonical);
        String payload = "/".repeat(limit - canonical.length());
        tree.getJSONObject("props").put("payload", payload);
        int wireBytes = tree.toString().getBytes(StandardCharsets.UTF_8).length;
        assertTrue("org.json 传输转义不应消耗共享树配额", wireBytes > limit);
        assertTrue(wireBytes < NativeIUIHost.MAX_RESPONSE);
        assertTrue(renderer.handle(new JSONObject().put("type", "render").put("tree", tree).put("stateVersion", ++version)));
        View accepted = renderer.getChildAt(0);
        tree.getJSONObject("props").put("payload", payload + "/");
        try { renderer.handle(new JSONObject().put("type", "render").put("tree", tree).put("stateVersion", ++version)); fail(); }
        catch (IllegalArgumentException expected) { assertEquals("IUI tree byte limit", expected.getMessage()); }
        assertSame(accepted, renderer.getChildAt(0)); assertTrue(calls.isEmpty());
    }

    @Test public void treeQuotaIncludesJsonQuotesControlsAndWellFormedUnicode() {
        String[] tokens = {"/", "\"", "\\", "\n", "\u0000", "中", "\u2028", "\u2029", "\ud83d\ude00", "\ud800", "\udc00"};
        int[] sizes = {1, 2, 2, 2, 6, 3, 3, 3, 4, 6, 6};
        int contentBytes = 256 * 1024 - 2;
        for (int i = 0; i < tokens.length; i++) {
            String exact = tokens[i].repeat(contentBytes / sizes[i]) + "x".repeat(contentBytes % sizes[i]);
            NativeIUIRenderer.validate(exact);
            try { NativeIUIRenderer.validate(exact + "x"); fail(); }
            catch (IllegalArgumentException expected) { assertEquals("IUI tree byte limit", expected.getMessage()); }
        }
    }

    @Test public void parkedControlsWaitForAValidatedTreeAndStartWithFreshHandlersAndAcks() throws Exception {
        JSONObject first = node("Checkbox", new JSONObject().put("label", "Old").put("onChange", handler("old")));
        renderer.handle(new JSONObject().put("type", "render").put("runtimeEpoch", 9).put("stateVersion", 12).put("tree", first));
        TextView choice = textView(renderer, "Old"); choice.performClick();
        assertTrue(choice.createAccessibilityNodeInfo().isChecked());
        assertTrue(renderer.park()); assertEquals(View.INVISIBLE, renderer.getVisibility());
        renderer.handle(new JSONObject().put("type", "ack").put("runtimeEpoch", 9).put("ackSeq", 20));
        try { render(node("WebView", new JSONObject()), 0); fail(); }
        catch (IllegalArgumentException expected) { /* 校验失败不能恢复旧 handler。 */ }
        choice.performClick(); assertEquals(List.of("old"), handlers);
        JSONObject next = node("Checkbox", new JSONObject().put("label", "New").put("onChange", handler("fresh")));
        renderer.handle(new JSONObject().put("type", "render").put("runtimeEpoch", 1).put("stateVersion", 1).put("tree", next));
        renderer.setVisibility(View.VISIBLE);
        assertSame(choice, textView(renderer, "New")); assertFalse(choice.createAccessibilityNodeInfo().isChecked());
        assertFalse(visibleText(renderer, feedback()));
        choice.performClick(); renderer.handle(new JSONObject().put("type", "pending")); choice.performClick();
        assertEquals(List.of("old", "fresh"), handlers);
        assertTrue(calls.get(1).getBoolean(0));
    }

    @Test public void removedOptionsCannotDispatchToTheNextInstance() throws Exception {
        render(node("RadioGroup", props("A").put("options", new JSONArray().put("A").put("B"))), 0);
        TextView removed = textView(renderer, "B"); assertTrue(renderer.park());
        render(node("RadioGroup", props("A").put("onChange", handler("next")).put("options", new JSONArray().put("A").put("C"))), 0);
        renderer.setVisibility(View.VISIBLE);
        removed.performClick(); key(removed, KeyEvent.KEYCODE_DPAD_DOWN); assertTrue(calls.isEmpty());
        textView(renderer, "C").performClick(); assertEquals(List.of("next"), handlers); assertEquals("C", calls.get(0).getString(0));
    }

    @Test public void parkingRetiresTheEditorAndItsQueuedDraftAndInputConnection() throws Exception {
        JSONObject tree = node("Stack", new JSONObject(), node("Text", new JSONObject(), "Title"), node("Input", props("saved")));
        render(tree, 0);
        NativeIUIInput old = descendant(renderer, NativeIUIInput.class);
        assertTrue(old.requestFocus()); assertFalse(renderer.park());
        InputConnection ime = old.onCreateInputConnection(new EditorInfo()); assertNotNull(ime);
        View outside = new View(activity.get()); outside.setFocusableInTouchMode(true);
        ((ViewGroup) renderer.getParent()).addView(outside); assertTrue(outside.requestFocus()); assertFalse(renderer.hasFocus());
        old.setText("unsent"); assertTrue(renderer.park()); assertNull(descendant(renderer, NativeIUIInput.class));
        render(tree, 0); renderer.setVisibility(View.VISIBLE);
        NativeIUIInput active = descendant(renderer, NativeIUIInput.class); assertNotSame(old, active);
        ime.commitText("late", 1); frame();
        assertEquals("saved", active.getText().toString()); assertTrue(calls.isEmpty());
        active.setText("new"); frame(); assertEquals(1, calls.size()); assertEquals("new", calls.get(0).getString(0));
    }

    @Test public void parkingCountsExpandedOptionViewsAndRefusesDisabledOrClosedTrees() throws Exception {
        JSONArray options = new JSONArray(); for (int i = 0; i < 50; i++) options.put("option-" + i);
        JSONObject group = node("RadioGroup", props("").put("options", options));
        render(node("Stack", new JSONObject(), group, group), 0); assertFalse(renderer.park());
        render(node("Text", new JSONObject(), "Short"), 0);
        renderer.setEnabled(false); assertFalse(renderer.park());
        renderer.setEnabled(true); assertTrue(renderer.park()); renderer.close(); assertFalse(renderer.park());
    }

    @Test public void remountKeepsUnchangedTextLayoutsButRefreshesChangedValuesAndStyles() throws Exception {
        JSONObject heading = node("Text", new JSONObject().put("variant", "heading"), "标题");
        JSONObject stat = node("Stat", new JSONObject().put("label", "Count").put("value", 42));
        JSONObject tree = node("Card", new JSONObject().put("title", "Card"), heading, stat,
                node("Slider", props(42).put("label", "数量")), node("Button", new JSONObject().put("onClick", handler("apply")), "应用"));
        long before = NativeTextView.contentSets;
        render(tree, 0); TextView title = textView(renderer, "标题"); float size = title.getTextSize();
        android.text.Layout layout = title.getLayout(); assertNotNull(layout);
        long warm = NativeTextView.contentSets; assertTrue(warm > before);
        for (int i = 0; i < 6; i++) {
            assertTrue(renderer.park());
            render(new JSONObject(tree.toString()), 0); renderer.setVisibility(View.VISIBLE); measure(renderer, 320);
            assertSame(title, textView(renderer, "标题")); assertSame(layout, title.getLayout());
        }
        assertEquals("相同内容六次重挂无需重写非空文本", warm, NativeTextView.contentSets);
        heading.getJSONObject("props").put("variant", "muted"); stat.getJSONObject("props").put("value", 43);
        render(tree, 0); assertTrue(title.getTextSize() < size); assertNotNull(textView(renderer, "43"));
    }

    @Test public void unchangedRowsSkipLayoutButSpacingWrapAndAlignmentStillUpdate() throws Exception {
        JSONObject row = node("Row", new JSONObject().put("gap", "sm").put("align", "start"),
                node("Text", new JSONObject(), "A\nB"), node("Text", new JSONObject(), "C"));
        JSONObject stack = node("Stack", new JSONObject().put("gap", "sm"), row, node("Text", new JSONObject(), "D"));
        render(stack, 0);
        TextView c = textView(renderer, "C"), d = textView(renderer, "D");
        int x = c.getLeft(), y = c.getTop(), bottom = d.getTop();
        renderer.handle(new JSONObject().put("type", "render").put("tree", new JSONObject(stack.toString())).put("stateVersion", ++version));
        assertFalse("相同树不重新请求整行布局", renderer.isLayoutRequested());
        row.getJSONObject("props").put("gap", "lg").put("align", "end"); stack.getJSONObject("props").put("gap", "lg");
        render(stack, 0); assertTrue(c.getLeft() > x); assertTrue(c.getTop() > y); assertTrue(d.getTop() > bottom);
        measure(renderer, 25); assertEquals(0, c.getLeft());
        row.getJSONObject("props").put("wrap", false);
        renderer.handle(new JSONObject().put("type", "render").put("tree", stack).put("stateVersion", ++version));
        measure(renderer, 25); assertTrue(c.getLeft() > 0);
    }

    @Test public void invalidTreeDoesNotReplaceLastSuccessfulTreeOrFocus() throws Exception {
        render(node("Input", props("saved")), 0);
        EditText input = descendant(renderer, EditText.class); input.requestFocus(); input.setSelection(2);
        try { render(node("WebView", new JSONObject().put("src", "https://example.com")), 0); fail(); }
        catch (IllegalArgumentException expected) {}
        assertSame(input, descendant(renderer, EditText.class)); assertTrue(input.hasFocus()); assertEquals(2, input.getSelectionStart());
        renderer.handle(new JSONObject().put("type", "error").put("phase", "render").put("hard", true));
        assertSame(input, descendant(renderer, EditText.class));
    }

    @Test public void appendAndPropUpdatesKeepEditorEditableFocusAndSelection() throws Exception {
        render(node("Stack", new JSONObject(), node("Input", props("hello"))), 0);
        EditText input = descendant(renderer, EditText.class); Editable editable = input.getText(); input.requestFocus(); input.setSelection(1, 4);
        render(node("Stack", new JSONObject(), node("Input", props("hello").put("placeholder", "new hint").put("onChange", handler("new-handler"))), node("Text", new JSONObject(), "tail")), 0);
        assertSame(input, descendant(renderer, EditText.class)); assertSame(editable, input.getText());
        assertTrue(input.hasFocus()); assertEquals(1, input.getSelectionStart()); assertEquals(4, input.getSelectionEnd());
        input.setText("changed"); frame(); assertEquals("new-handler", handlers.get(0));
    }

    @Test @Config(sdk = {26, 35}) public void choicesStayOptimisticAndPendingBetweenCommitAndRender() throws Exception {
        for (String kind : new String[] {"Segmented", "RadioGroup", "Select", "CheckboxGroup"}) {
            JSONObject p = props(kind.equals("CheckboxGroup") ? new JSONArray().put("one") : "one")
                    .put("options", new JSONArray().put("one").put("two").put("three"));
            JSONObject tree = node(kind, p);
            render(tree, calls.size());
            if (kind.equals("Select")) descendant(renderer, Button.class).performClick();
            TextView choice = choiceView(renderer, "three");
            choice.performClick(); long sequence = calls.size();
            assertTrue(choice.createAccessibilityNodeInfo().isChecked());
            for (String type : new String[] {"commit", "notice"}) {
                renderer.handle(new JSONObject().put("type", type).put("ackSeq", sequence).put("lastAckSeq", sequence));
                frame();
                assertTrue("共享写入提交不能让选中状态回跳：" + kind + "/" + type, choice.createAccessibilityNodeInfo().isChecked());
                choice.performClick();
                assertEquals("新树到达前仍只允许一笔在途操作", sequence, calls.size());
            }
            assertFalse(renderer.handle(new JSONObject().put("type", "render").put("tree", tree)
                    .put("stateVersion", version - 1).put("ackSeq", sequence)));
            assertTrue("过期树不能确认乐观选中值", choice.createAccessibilityNodeInfo().isChecked());
            p.put("value", kind.equals("CheckboxGroup") ? new JSONArray().put("one").put("three") : "three");
            render(tree, sequence); frame();
            assertTrue(choice.createAccessibilityNodeInfo().isChecked());
            assertTrue("新树绑定后恢复操作", choice.createAccessibilityNodeInfo().isEnabled());
            choiceView(renderer, "two").performClick(); assertEquals(sequence + 1, calls.size());
            renderer.handle(new JSONObject().put("type", "error").put("phase", "event").put("ackSeq", sequence + 1));
            assertTrue("明确拒绝仍回滚到最后绑定的值", choice.createAccessibilityNodeInfo().isChecked());
            assertFalse(choiceView(renderer, "two").createAccessibilityNodeInfo().isChecked());
        }
    }

    @Test @Config(sdk = {26, 35}) public void choicesRecoverFromCommittedRenderErrorUsingHostLastAckSeq() throws Exception {
        for (String kind : new String[] {"Segmented", "RadioGroup", "Select", "CheckboxGroup"}) {
            JSONObject p = props(kind.equals("CheckboxGroup") ? new JSONArray().put("one") : "one")
                    .put("options", new JSONArray().put("one").put("two").put("three"));
            JSONObject tree = node(kind, p);
            render(tree, calls.size());
            if (kind.equals("Select")) descendant(renderer, Button.class).performClick();
            TextView choice = choiceView(renderer, "three"); choice.performClick(); long sequence = calls.size();
            renderer.handle(new JSONObject().put("type", "commit").put("ackSeq", sequence).put("lastAckSeq", sequence));
            assertFalse(renderer.handle(new JSONObject().put("type", "error").put("phase", "render").put("hard", false)
                    .put("ackSeq", sequence).put("lastAckSeq", sequence).put("committed", true)));
            frame();
            assertTrue("已提交写入不能被软渲染错误回滚：" + kind, choice.createAccessibilityNodeInfo().isChecked());
            assertFalse("恢复树到达前仍保留在途保护", choice.createAccessibilityNodeInfo().isEnabled());
            assertFalse(visibleText(renderer, feedback()));
            assertFalse(renderer.handle(new JSONObject().put("type", "render").put("tree", tree)
                    .put("stateVersion", version - 1).put("lastAckSeq", sequence)));
            try {
                renderer.handle(new JSONObject().put("type", "render").put("tree", node("WebView", new JSONObject()))
                        .put("stateVersion", ++version).put("lastAckSeq", sequence)); fail();
            } catch (IllegalArgumentException expected) { /* 无效树不能合并宿主确认。 */ }
            choice.performClick(); assertEquals("过期或无效树不能解除在途保护", sequence, calls.size());
            assertTrue(choice.createAccessibilityNodeInfo().isChecked());
            p.put("value", kind.equals("CheckboxGroup") ? new JSONArray().put("one").put("three") : "three");
            assertTrue(renderer.handle(new JSONObject().put("type", "render").put("tree", tree)
                    .put("stateVersion", ++version).put("lastAckSeq", sequence)));
            assertTrue("无 ackSeq 的成功树也应恢复操作：" + kind, choice.createAccessibilityNodeInfo().isEnabled());
            assertTrue(choice.createAccessibilityNodeInfo().isChecked());
            choiceView(renderer, "two").performClick(); assertEquals(sequence + 1, calls.size());
        }
    }

    @Test public void inputRecoversFromCommittedRenderErrorWithoutLosingNewerDraft() throws Exception {
        render(node("Input", props("saved")), 0);
        EditText input = descendant(renderer, EditText.class);
        input.setText("first"); frame(); assertEquals(1, calls.size());
        input.setText("latest"); frame(); assertEquals(1, calls.size());
        renderer.handle(new JSONObject().put("type", "commit").put("ackSeq", 1).put("lastAckSeq", 1));
        renderer.handle(new JSONObject().put("type", "error").put("phase", "render").put("hard", false)
                .put("ackSeq", 1).put("lastAckSeq", 1).put("committed", true)); frame();
        assertEquals("latest", input.getText().toString()); assertEquals(1, calls.size());
        assertFalse(visibleText(renderer, feedback()));
        assertTrue(renderer.handle(new JSONObject().put("type", "render").put("tree", node("Input", props("first")))
                .put("stateVersion", ++version).put("lastAckSeq", 1)));
        assertEquals("latest", input.getText().toString()); assertEquals(2, calls.size()); assertEquals("latest", calls.get(1).getString(0));
        renderer.handle(new JSONObject().put("type", "commit").put("ackSeq", 2).put("lastAckSeq", 2)); frame();
        assertEquals("latest", input.getText().toString()); assertEquals(2, calls.size());
        assertTrue(renderer.handle(new JSONObject().put("type", "render").put("tree", node("Input", props("latest")))
                .put("stateVersion", ++version).put("lastAckSeq", 2))); frame();
        assertEquals("latest", input.getText().toString()); assertEquals(2, calls.size());
        input.setText("next"); frame(); assertEquals(3, calls.size()); assertEquals("next", calls.get(2).getString(0));
    }

    @Test public void inputDoesNotResendNewerDraftUntilCommittedTreeIsBound() throws Exception {
        render(node("Input", props("saved")), 0);
        EditText input = descendant(renderer, EditText.class);
        input.setText("first"); frame(); assertEquals(1, calls.size());
        input.setText("latest"); frame(); assertEquals(1, calls.size());
        renderer.handle(new JSONObject().put("type", "commit").put("ackSeq", 1).put("lastAckSeq", 1)); frame();
        assertEquals("latest", input.getText().toString());
        assertEquals("commit 不能在新树绑定前解除连续输入的在途保护", 1, calls.size());
        render(node("Input", props("first")), 1);
        assertEquals("latest", input.getText().toString()); assertEquals(2, calls.size());
        render(node("Input", props("latest")), 2); frame(); assertEquals(2, calls.size());
    }

    @Test public void continuousInputKeepsLatestDraftUntilItsOwnAck() throws Exception {
        render(node("Input", props("saved")), 0);
        EditText input = descendant(renderer, EditText.class);
        input.setText("first"); frame(); assertEquals(1, calls.size());
        input.setText("latest"); frame(); assertEquals(1, calls.size());
        render(node("Input", props("first")), 1);
        assertEquals("latest", input.getText().toString()); assertEquals(2, calls.size()); assertEquals("latest", calls.get(1).getString(0));
        render(node("Input", props("latest")), 2); assertEquals("latest", input.getText().toString());
        frame(); assertEquals(2, calls.size());
    }

    @Test public void droppedContinuousValueResendsButRejectedValueDoesNot() throws Exception {
        render(node("Input", props("saved")), 0); EditText input = descendant(renderer, EditText.class);
        input.setText("draft"); frame();
        renderer.handle(new JSONObject().put("type", "ack").put("ackSeq", 1).put("droppedEventSeqs", new JSONArray().put(1)));
        assertEquals(2, calls.size()); assertEquals("draft", input.getText().toString());
        renderer.handle(new JSONObject().put("type", "error").put("phase", "event").put("ackSeq", 2));
        assertEquals("saved", input.getText().toString()); assertTrue(visibleText(renderer, feedback()));
        frame(); assertEquals(2, calls.size());
    }

    @Test public void compositionDoesNotDispatchOrLosePreeditOnUnrelatedRender() throws Exception {
        render(node("Input", props("")), 0); NativeIUIInput input = descendant(renderer, NativeIUIInput.class);
        input.requestFocus(); InputConnection connection = input.onCreateInputConnection(new EditorInfo());
        assertNotNull(connection); assertTrue(connection.setComposingText("に", 1)); frame();
        assertEquals(0, calls.size()); assertTrue(input.composing());
        int composingStart = BaseInputConnection.getComposingSpanStart(input.getText());
        render(node("Input", props("remote")), 0);
        assertEquals("に", input.getText().toString()); assertEquals(composingStart, BaseInputConnection.getComposingSpanStart(input.getText()));
        connection.commitText("日本", 1); frame();
        assertEquals(1, calls.size()); assertEquals("日本", calls.get(0).getString(0));
        render(node("Input", props("日本")), 1); assertTrue(input.hasFocus());
    }

    @Test public void rejectionDuringCompositionRollsBackOnlyAfterCompositionEnds() throws Exception {
        render(node("Input", props("saved")), 0); NativeIUIInput input = descendant(renderer, NativeIUIInput.class);
        input.requestFocus(); input.setText("first"); frame();
        InputConnection connection = input.onCreateInputConnection(new EditorInfo()); input.setSelection(0, input.length()); connection.setComposingText("你好", 1);
        renderer.handle(new JSONObject().put("type", "error").put("phase", "event").put("ackSeq", 1));
        assertEquals("你好", input.getText().toString()); assertTrue(input.composing());
        connection.finishComposingText(); frame();
        assertEquals("saved", input.getText().toString()); assertEquals(1, calls.size()); assertTrue(visibleText(renderer, feedback()));
    }

    @Test public void ackDuringCompositionStillSendsNewerCommittedDraft() throws Exception {
        render(node("Input", props("")), 0); NativeIUIInput input = descendant(renderer, NativeIUIInput.class);
        input.requestFocus(); input.setText("first"); frame();
        InputConnection connection = input.onCreateInputConnection(new EditorInfo()); input.setSelection(0, input.length()); connection.setComposingText("新", 1);
        render(node("Input", props("first")), 1);
        connection.commitText("新值", 1); frame();
        assertEquals(2, calls.size()); assertEquals("新值", calls.get(1).getString(0)); assertEquals("新值", input.getText().toString());
    }

    @Test public void cancelledCompositionAndRepeatedFinishDoNotEmitDuplicates() throws Exception {
        render(node("Input", props("saved")), 0); NativeIUIInput input = descendant(renderer, NativeIUIInput.class);
        input.requestFocus(); input.setSelection(0, input.length()); InputConnection connection = input.onCreateInputConnection(new EditorInfo());
        connection.setComposingText("暂", 1); connection.commitText("saved", 1); connection.finishComposingText(); frame();
        assertEquals(0, calls.size());
    }

    @Test public void rejectedDispatchAndEpochRestoreAuthoritativeValueWithFeedback() throws Exception {
        render(node("Input", props("saved")), 0); EditText input = descendant(renderer, EditText.class);
        accept = false; input.setText("rejected"); frame(); assertEquals("saved", input.getText().toString()); assertTrue(visibleText(renderer, feedback()));
        accept = true; input.setText("lost"); frame();
        renderer.handle(new JSONObject().put("type", "ack").put("runtimeEpoch", 1).put("ackSeq", 0));
        assertEquals("saved", input.getText().toString()); assertTrue(visibleText(renderer, feedback()));
        int count = calls.size(); frame(); assertEquals(count, calls.size());
    }

    @Test public void booleanChoiceIsOptimisticAndSynchronousSinglePending() throws Exception {
        JSONObject p = new JSONObject().put("checked", false).put("onChange", handler("check"));
        render(node("Checkbox", p), 0); TextView checkbox = textView(renderer, "Interactive checkbox");
        checkbox.performClick(); checkbox.performClick(); assertEquals(1, calls.size()); assertTrue(calls.get(0).getBoolean(0));
        AccessibilityNodeInfo info = checkbox.createAccessibilityNodeInfo(); assertTrue(info.isChecked()); assertFalse(info.isEnabled());
        renderer.handle(new JSONObject().put("type", "ack").put("ackSeq", 1).put("droppedEventSeqs", new JSONArray().put(1)));
        assertFalse(checkbox.createAccessibilityNodeInfo().isChecked()); assertTrue(visibleText(renderer, feedback()));
        frame(); assertEquals(1, calls.size()); checkbox.performClick(); assertEquals(2, calls.size());
    }

    @Test public void noHandlerOrDisabledNeverDispatchesPointerOrKeyboard() throws Exception {
        render(node("Stack", new JSONObject(), node("Checkbox", new JSONObject().put("label", "Check")),
                node("Switch", new JSONObject().put("label", "Switch").put("onChange", handler("switch")).put("disabled", true)),
                node("RadioGroup", new JSONObject().put("options", new JSONArray().put("one").put("two")))), 0);
        for (String label : new String[] {"Check", "Switch", "one", "two"}) { TextView view = textView(renderer, label); assertFalse(view.isEnabled()); view.performClick(); key(view, KeyEvent.KEYCODE_SPACE); key(view, KeyEvent.KEYCODE_DPAD_DOWN); }
        assertEquals(0, calls.size());
        renderer.setEnabled(false); assertFalse(textView(renderer, "Check").isEnabled());
    }

    @Test public void radioAndSegmentedUseRovingRadioSemanticsNotTabs() throws Exception {
        activity.visible(); inputMode(false); assertFalse(renderer.isInTouchMode());
        for (String kind : new String[] {"RadioGroup", "Segmented"}) {
            render(node(kind, props("missing").put("options", new JSONArray().put("one").put("two").put("three"))), 0);
            TextView one = textView(renderer, "one"), two = textView(renderer, "two"), three = textView(renderer, "three");
            assertFalse(one.createAccessibilityNodeInfo().isChecked()); assertEquals("android.widget.RadioButton", one.createAccessibilityNodeInfo().getClassName());
            ArrayList<View> focusable = new ArrayList<>(); renderer.addFocusables(focusable, View.FOCUS_FORWARD, View.FOCUSABLES_ALL); assertEquals(1, focusable.size());
            one.requestFocus(); key(one, KeyEvent.KEYCODE_DPAD_RIGHT); assertEquals("two", calls.get(calls.size() - 1).getString(0)); assertTrue(two.hasFocus());
            int count = calls.size(); key(two, KeyEvent.KEYCODE_MOVE_END); assertEquals(count, calls.size());
            render(node(kind, props("two").put("options", new JSONArray().put("one").put("two").put("three"))), calls.size());
            key(two, KeyEvent.KEYCODE_MOVE_END); assertTrue(three.hasFocus()); assertEquals("three", calls.get(calls.size() - 1).getString(0));
        }
    }

    @Test public void optionNormalizationAndBoundsDoNotInitializeOrRewriteModel() throws Exception {
        JSONArray options = new JSONArray().put(5).put(new JSONObject().put("value", "bad").put("label", " "))
                .put(new JSONObject().put("value", "a")).put("a").put(new JSONObject().put("value", "b").put("label", JSONObject.NULL));
        for (int i = 0; i < 60; i++) options.put("n" + i);
        render(node("Segmented", props("unknown").put("options", options)), 0);
        assertEquals(0, calls.size()); assertNotNull(textView(renderer, "a")); assertNotNull(textView(renderer, "b"));
        int radios = 0; for (TextView view : texts(renderer)) if (view.createAccessibilityNodeInfo().isCheckable()) { radios++; assertFalse(view.createAccessibilityNodeInfo().isChecked()); }
        assertEquals(8, radios);
        render(node("RadioGroup", props("unknown").put("options", options)), 0);
        radios = 0; for (TextView view : texts(renderer)) if (view.createAccessibilityNodeInfo().isCheckable()) radios++;
        assertEquals(50, radios); assertEquals(0, calls.size());
    }

    @Test public void checkboxGroupReturnsUniqueOptionOrderAndLimitOnlyBlocksAdditions() throws Exception {
        JSONArray options = new JSONArray().put("a").put("b").put("c").put("a");
        JSONObject p = props(new JSONArray().put("b").put("a").put("a").put("unknown").put(42)).put("options", options).put("maxSelected", 1);
        render(node("CheckboxGroup", p), 0); TextView a = textView(renderer, "a"), b = textView(renderer, "b"), c = textView(renderer, "c");
        assertTrue(a.createAccessibilityNodeInfo().isChecked()); assertTrue(b.createAccessibilityNodeInfo().isChecked()); assertFalse(c.isEnabled());
        a.performClick(); assertEquals("[\"b\"]", calls.get(0).getJSONArray(0).toString());
        b.performClick(); assertEquals(1, calls.size());
        render(node("CheckboxGroup", props(new JSONArray().put("b")).put("options", options).put("maxSelected", 1)), 1);
        b.performClick(); assertEquals("[]", calls.get(1).getJSONArray(0).toString());
        render(node("CheckboxGroup", props(new JSONArray()).put("options", options).put("maxSelected", 0)), 2);
        assertFalse(textView(renderer, "a").isEnabled()); assertEquals(2, calls.size());
    }

    @Test public void numberDraftHasExplicitFiniteNullEnterBlurEscapeAndStepSemantics() throws Exception {
        JSONObject p = props(0.2).put("step", 0.1).put("min", -1).put("max", 1);
        render(node("NumberInput", p), 0); EditText input = descendant(renderer, EditText.class); input.requestFocus();
        input.setText("-"); assertEquals(0, calls.size()); key(input, KeyEvent.KEYCODE_ENTER);
        assertEquals("0.2", input.getText().toString()); assertTrue(visibleText(renderer, "Enter a finite number or leave this field empty.")); assertEquals(0, calls.size());
        input.setText("1e309"); key(input, KeyEvent.KEYCODE_ENTER); assertEquals(0, calls.size());
        input.setText(".25"); key(input, KeyEvent.KEYCODE_ENTER); assertEquals(.25, calls.get(0).getDouble(0), 0);
        key(input, KeyEvent.KEYCODE_DPAD_UP); assertEquals(1, calls.size());
        render(node("NumberInput", props(.25).put("step", .1).put("min", -1).put("max", 1)), 1);
        input.setText(".2"); key(input, KeyEvent.KEYCODE_DPAD_UP); assertEquals(.3, calls.get(1).getDouble(0), 0);
        render(node("NumberInput", props(.3).put("step", .1).put("min", -1).put("max", 1)), 2);
        input.setText("9"); key(input, KeyEvent.KEYCODE_ENTER); assertEquals(1, calls.get(2).getDouble(0), 0);
        render(node("NumberInput", props(1).put("min", -1).put("max", 1)), 3);
        input.setText(""); input.clearFocus(); assertTrue(calls.get(3).isNull(0));
        render(node("NumberInput", props(JSONObject.NULL)), 4); input.requestFocus(); input.setText("3.2"); key(input, KeyEvent.KEYCODE_ESCAPE);
        assertEquals("", input.getText().toString()); assertEquals(4, calls.size());
    }

    @Test public void numberImeDoesNotCommitOnCompositionEndAndInvalidBoundsAreIgnored() throws Exception {
        render(node("NumberInput", props(2).put("min", 10).put("max", -10)), 0);
        NativeIUIInput input = descendant(renderer, NativeIUIInput.class); input.requestFocus(); input.setSelection(0, input.length());
        InputConnection connection = input.onCreateInputConnection(new EditorInfo()); connection.setComposingText("3", 1); key(input, KeyEvent.KEYCODE_ENTER);
        assertEquals(0, calls.size()); connection.finishComposingText(); frame(); assertEquals(0, calls.size());
        key(input, KeyEvent.KEYCODE_ENTER); assertEquals(3, calls.get(0).getDouble(0), 0);
        render(node("NumberInput", props(3).put("step", Double.MAX_VALUE)), 1);
        input.setText("1e308"); key(input, KeyEvent.KEYCODE_DPAD_UP); assertEquals(1, calls.size());
        assertTrue(visibleText(renderer, "Enter a finite number or leave this field empty."));
    }

    @Test public void numberDraftLengthIsIndependentFromTextareaLimit() throws Exception {
        render(node("NumberInput", props(JSONObject.NULL)), 0); EditText input = descendant(renderer, EditText.class);
        input.setText("1".repeat(140)); assertEquals(128, input.length()); assertEquals(0, calls.size());
    }

    @Test public void textareaPreservesAuthoritativeOverlengthAndBoundsOnlyUserDraft() throws Exception {
        String longValue = "abc\ndef";
        render(node("Textarea", props(longValue).put("rows", 40).put("maxLength", 4)), 0);
        EditText input = descendant(renderer, EditText.class); assertEquals(longValue, input.getText().toString()); assertEquals(12, input.getMinLines());
        input.setText("a\nbcd"); frame(); assertEquals("a\nbc", calls.get(0).getString(0)); assertEquals("a\nbc", input.getText().toString());
        measure(renderer, 320); assertTrue(input.getMeasuredHeight() <= ui.dp(320)); assertTrue((input.getInputType() & android.text.InputType.TYPE_TEXT_FLAG_MULTI_LINE) != 0);
    }

    @Test public void selectUsesInlineBoundedListAndDiscreteValues() throws Exception {
        activity.visible(); inputMode(false); assertFalse(renderer.isInTouchMode());
        render(node("Select", props("a").put("options", new JSONArray().put("a").put("b"))), 0);
        Button trigger = descendant(renderer, Button.class); trigger.performClick();
        TextView option = textView(renderer, "b"); option.performClick(); assertEquals("b", calls.get(0).getString(0)); assertTrue(trigger.hasFocus());
        trigger.performClick(); assertEquals(1, calls.size());
        renderer.handle(new JSONObject().put("type", "error").put("phase", "event").put("ackSeq", 1));
        assertEquals("a", trigger.getText().toString()); assertTrue(visibleText(renderer, feedback()));
    }

    @Test @Config(sdk = {26, 35}) public void selectAccessibilityIncludesCurrentOptionAndExpansionState() throws Exception {
        for (String[] state : new String[][] {{"en", "Collapsed", "Expanded"}, {"zh-CN", "已折叠", "已展开"}, {"ja", "折りたたみ済み", "展開済み"}}) {
            renderer.close(); ui = new NativeUi(activity.get(), false, state[0]);
            ui.refreshPresentation(NativeCodePresentation.defaults(ui), ui.locale);
            renderer = create(ui); activity.get().setContentView(renderer);
            calls.clear(); handlers.clear();
            assertSelectAccessibility(state[1], state[2]);
        }
    }

    private void assertSelectBorder(View trigger) {
        Bitmap border = Bitmap.createBitmap(trigger.getWidth(), trigger.getHeight(), Bitmap.Config.ARGB_8888);
        try {
            trigger.draw(new Canvas(border));
            assertEquals("选择框与普通文本框使用相同装饰边框", ui.borderStrong, border.getPixel(trigger.getWidth() / 2, 0));
            assertEquals("基础边框保持 1dp", ui.input, border.getPixel(trigger.getWidth() / 2, 1));
        } finally { border.recycle(); }
    }

    private void assertSelectAccessibility(String collapsed, String expanded) throws Exception {
        JSONArray options = new JSONArray().put(new JSONObject().put("value", "basic").put("label", "Basic plan"))
                .put(new JSONObject().put("value", "pro").put("label", "Pro plan"));
        JSONObject p = props("basic").put("label", "Plan").put("options", options), tree = node("Select", p);
        render(tree, 0); Button trigger = descendant(renderer, Button.class); assertSelectBorder(trigger);
        AccessibilityNodeInfo info = trigger.createAccessibilityNodeInfo();
        assertEquals("Plan · Basic plan", info.getContentDescription().toString());
        assertEquals(collapsed, AccessibilityNodeInfoCompat.wrap(info).getStateDescription().toString());
        assertTrue(info.getActionList().contains(AccessibilityNodeInfo.AccessibilityAction.ACTION_EXPAND));
        assertFalse(info.getActionList().contains(AccessibilityNodeInfo.AccessibilityAction.ACTION_COLLAPSE));
        assertTrue(trigger.performAccessibilityAction(AccessibilityNodeInfo.ACTION_EXPAND, null));
        assertFalse(trigger.performAccessibilityAction(AccessibilityNodeInfo.ACTION_EXPAND, null));
        assertTrue(choiceView(renderer, "Pro plan").isShown()); assertTrue(calls.isEmpty());
        info = trigger.createAccessibilityNodeInfo();
        assertEquals("Plan · Basic plan", info.getContentDescription().toString());
        assertEquals(expanded, AccessibilityNodeInfoCompat.wrap(info).getStateDescription().toString());
        assertTrue(info.getActionList().contains(AccessibilityNodeInfo.AccessibilityAction.ACTION_COLLAPSE));
        assertFalse(info.getActionList().contains(AccessibilityNodeInfo.AccessibilityAction.ACTION_EXPAND));
        assertTrue(trigger.performAccessibilityAction(AccessibilityNodeInfo.ACTION_COLLAPSE, null));
        assertFalse(trigger.performAccessibilityAction(AccessibilityNodeInfo.ACTION_COLLAPSE, null));
        assertFalse(choiceView(renderer, "Pro plan").isShown());
        assertEquals(collapsed, AccessibilityNodeInfoCompat.wrap(trigger.createAccessibilityNodeInfo()).getStateDescription().toString());
        assertTrue(trigger.performAccessibilityAction(AccessibilityNodeInfo.ACTION_EXPAND, null));
        choiceView(renderer, "Pro plan").performClick(); assertEquals("pro", calls.get(0).getString(0));
        info = trigger.createAccessibilityNodeInfo();
        assertEquals("Plan · Pro plan", info.getContentDescription().toString());
        assertEquals(collapsed + " · " + ui.t("Pending"), AccessibilityNodeInfoCompat.wrap(info).getStateDescription().toString());
        assertFalse(info.isEnabled()); assertFalse(trigger.performAccessibilityAction(AccessibilityNodeInfo.ACTION_EXPAND, null));
        assertFalse(info.getActionList().contains(AccessibilityNodeInfo.AccessibilityAction.ACTION_EXPAND));
        p.put("value", "pro"); render(tree, 1); assertSelectBorder(trigger);
        assertEquals("Plan · Pro plan", trigger.getContentDescription().toString());
        assertEquals(collapsed, AccessibilityNodeInfoCompat.wrap(trigger.createAccessibilityNodeInfo()).getStateDescription().toString());
        assertTrue(trigger.performAccessibilityAction(AccessibilityNodeInfo.ACTION_EXPAND, null));
        choiceView(renderer, "Pro plan").performClick(); assertEquals(1, calls.size());
        assertEquals(collapsed, AccessibilityNodeInfoCompat.wrap(trigger.createAccessibilityNodeInfo()).getStateDescription().toString());
        options.getJSONObject(1).put("label", "Renamed plan"); render(tree, 1);
        assertEquals("Plan · Renamed plan", trigger.createAccessibilityNodeInfo().getContentDescription().toString());
        p.put("value", "unknown"); render(tree, 1);
        assertEquals("Plan · unknown", trigger.createAccessibilityNodeInfo().getContentDescription().toString());
        p.put("value", "").put("label", ""); render(tree, 1);
        assertEquals(ui.t("Interactive selection"), trigger.getContentDescription().toString()); assertEquals(1, calls.size());
        p.put("disabled", true); render(tree, 1);
        assertFalse(trigger.performAccessibilityAction(AccessibilityNodeInfo.ACTION_EXPAND, null));
        assertFalse(trigger.createAccessibilityNodeInfo().getActionList().contains(AccessibilityNodeInfo.AccessibilityAction.ACTION_EXPAND));
        p.put("disabled", false).put("options", new JSONArray()); render(tree, 1);
        assertFalse(trigger.performAccessibilityAction(AccessibilityNodeInfo.ACTION_EXPAND, null));
        assertFalse(trigger.createAccessibilityNodeInfo().getActionList().contains(AccessibilityNodeInfo.AccessibilityAction.ACTION_EXPAND));
    }

    @Test public void selectNumericOptionsAndModelsUseEcmaScriptNumberStrings() throws Exception {
        double[] numbers = {10000000d, 1e-6, 1e-7, 1e20, 1e21, 1e23, Double.MIN_VALUE, Double.MAX_VALUE,
                -0d, -1e21, 1000000000000000128d, .30000000000000004};
        String[] strings = {"10000000", "0.000001", "1e-7", "100000000000000000000", "1e+21", "1e+23", "5e-324",
                "1.7976931348623157e+308", "0", "-1e+21", "1000000000000000100", "0.30000000000000004"};
        for (int i = 0; i < numbers.length; i++) {
            int before = calls.size();
            JSONArray options = new JSONArray().put(new JSONObject().put("value", numbers[i]).put("label", "Numeric")).put("other");
            render(node("Select", props(strings[i]).put("options", options)), before);
            Button trigger = descendant(renderer, Button.class); assertEquals("Numeric", trigger.getText().toString()); trigger.performClick();
            TextView numeric = choiceView(renderer, "Numeric");
            assertTrue(numeric.createAccessibilityNodeInfo().isChecked()); numeric.performClick(); assertEquals(before, calls.size());
            render(node("Select", props("other").put("options", options)), before);
            trigger.performClick(); numeric.performClick(); assertEquals(strings[i], calls.get(before).getString(0));
            render(node("Select", props(numbers[i]).put("options", new JSONArray().put(new JSONObject().put("value", strings[i]).put("label", "String")).put("other"))), calls.size());
            assertEquals("String", trigger.getText().toString());
            render(node("Select", props("other").put("options", new JSONArray().put(numbers[i]).put("other"))), calls.size());
            trigger.performClick(); choiceView(renderer, strings[i]).performClick(); assertEquals(strings[i], calls.get(before + 1).getString(0));
        }
    }

    @Test public void sliderKeepsFineStepsAndOverflowingDivisionsInDoubleRange() throws Exception {
        double[][] cases = {{0, 1, 1e-20, .5}, {0, 1, Double.MIN_VALUE, .5}, {0, 1, 1e-16, .5},
                {0, 1, .2, .6}, {.1, 1.1, .2, .7}, {-Double.MAX_VALUE, Double.MAX_VALUE, Double.MAX_VALUE, Double.MAX_VALUE}};
        for (int i = 0; i < cases.length; i++) {
            double[] sample = cases[i]; int before = calls.size();
            render(node("Slider", props(sample[0]).put("min", sample[0]).put("max", sample[1]).put("step", sample[2])), before);
            SeekBar slider = descendant(renderer, SeekBar.class); slider.setKeyProgressIncrement(1);
            int progress = i == cases.length - 1 ? 7500 : 5000;
            slider.setProgress(progress - 1); key(slider, KeyEvent.KEYCODE_DPAD_RIGHT); frame();
            assertEquals(before + 1, calls.size());
            double sent = calls.get(before).getDouble(0); assertTrue(Double.isFinite(sent));
            assertEquals(sample[3], sent, Math.ulp(sample[3]) * 4);
            assertTrue(sent >= sample[0] && sent <= sample[1]);
            render(node("Slider", props(sent).put("min", sample[0]).put("max", sample[1]).put("step", sample[2])), calls.size());
            frame(); assertEquals(before + 1, calls.size());
        }
    }

    @Test public void inputAndActionKeepThinBordersAndKeyboardFocusWhileOnlyAccessibleOutlinesToggle() throws Exception {
        java.util.Map<String, String> values = new java.util.HashMap<>();
        NativeAppearancePreferences preferences = new NativeAppearancePreferences(new NativeAppearancePreferences.Storage() {
            public String read(String group) { return values.get(group); }
            public boolean save(String group, String value) { values.put(group, value); return true; }
        });
        NativeAppearanceRuntime runtime = new NativeAppearanceRuntime(new NativeTypographyRuntime());
        java.util.function.Supplier<NativeAppearanceSnapshot> refresh = () -> runtime.refresh("light", new NativeTypographyPreferences.Snapshot("normal", 0),
                preferences.snapshot(), NativeAppearanceSystem.Signals.defaults(), activity.get().getResources().getConfiguration(),
                activity.get().getResources().getDisplayMetrics(), 320, "en");
        renderer.close(); ui = new NativeUi(activity.get(), false); ui.appearanceRuntime = runtime; ui.refreshPresentation(refresh.get(), "en");
        renderer = create(ui); activity.get().setContentView(renderer);
        render(node("Stack", new JSONObject(), node("Input", props("draft").put("label", "Draft")),
                node("Textarea", props("multiline\ndraft").put("label", "Multiline draft")),
                node("Button", new JSONObject().put("label", "Action").put("onClick", handler("click")))), 0);
        EditText input = descendant(renderer, EditText.class), textarea = (EditText) textView(renderer, "multiline\ndraft");
        Button action = (Button) textView(renderer, "Action");
        Editable multiline = textarea.getText(); textarea.setSelection(1, 4);
        for (boolean more : new boolean[] {false, true, false}) {
            assertNotEquals(NativeAppearancePreferences.Update.INVALID, preferences.update("accessibility", new JSONObject().put("contrast", more ? "more" : "system")));
            NativeAppearanceSnapshot next = refresh.get(); ui.refreshPresentation(next, "en"); frame();
            for (View control : new View[] {input, textarea, action}) {
                android.graphics.drawable.Drawable background = control.getBackground(); background.setBounds(0, 0, 80, 40);
                Bitmap focused = Bitmap.createBitmap(80, 40, Bitmap.Config.ARGB_8888), ordinary = Bitmap.createBitmap(80, 40, Bitmap.Config.ARGB_8888);
                try {
                    background.setState(new int[] {android.R.attr.state_enabled, android.R.attr.state_focused}); background.draw(new Canvas(focused));
                    background.setState(new int[] {android.R.attr.state_enabled}); background.draw(new Canvas(ordinary));
                    assertEquals("普通焦点保留原组件边框，无障碍显示才叠加外圈", !more, focused.sameAs(ordinary));
                    if (!more) {
                        assertEquals(control instanceof EditText ? next.palette.borderStrong : next.themePalette.color("--control-border-strong"), focused.getPixel(40, 0));
                        assertEquals("基础边框仍只占 1dp", control instanceof EditText ? next.palette.input : next.palette.surface, ordinary.getPixel(40, 1));
                    }
                } finally { focused.recycle(); ordinary.recycle(); }
                inputMode(false); assertTrue(control.isFocusable()); assertTrue(control.requestFocus()); assertTrue(control.hasFocus());
            }
            assertSame(input, descendant(renderer, EditText.class)); assertEquals("draft", input.getText().toString());
            assertSame(multiline, textarea.getText()); assertEquals("multiline\ndraft", multiline.toString());
            assertEquals(1, textarea.getSelectionStart()); assertEquals(4, textarea.getSelectionEnd());
            assertTrue(calls.isEmpty());
        }
        key(action, KeyEvent.KEYCODE_SPACE); assertEquals(1, calls.size());
    }
    @Test public void chartsAndTableExposeEquivalentTextAndRejectInvalidWholeChart() throws Exception {
        JSONArray data = new JSONArray().put(new JSONObject().put("label", "negative").put("value", -Double.MAX_VALUE))
                .put(new JSONObject().put("label", "positive").put("value", Double.MAX_VALUE));
        render(node("Stack", new JSONObject(), node("LineChart", new JSONObject().put("title", "Extremes").put("data", data)),
                node("PieChart", new JSONObject().put("title", "Invalid pie").put("data", data)),
                node("Table", new JSONObject().put("columns", new JSONArray().put(new JSONObject().put("key", "name").put("label", "Name")))
                        .put("rows", new JSONArray().put(new JSONObject().put("name", "safe <b>literal</b>"))))), 0);
        assertTrue(visibleText(renderer, "Invalid chart data")); assertNotNull(textView(renderer, "safe <b>literal</b>"));
        int numeric = 0; for (TextView text : texts(renderer)) if (text instanceof Button && text.getText().toString().contains(" · ")) numeric++;
        assertEquals(2, numeric);
        Bitmap image = Bitmap.createBitmap(320, Math.max(1, renderer.getHeight()), Bitmap.Config.ARGB_8888);
        renderer.draw(new Canvas(image)); image.recycle();
        JSONArray pie = new JSONArray().put(new JSONObject().put("label", "zero").put("value", 0))
                .put(new JSONObject().put("label", "whole").put("value", Double.MAX_VALUE));
        render(node("PieChart", new JSONObject().put("title", "Share").put("data", pie).put("unit", "GB")), 0);
        boolean zero = false, whole = false; for (TextView text : texts(renderer)) { zero |= text.getText().toString().startsWith("zero · ") && text.getText().toString().endsWith(" · 0%"); whole |= text.getText().toString().startsWith("whole · ") && text.getText().toString().endsWith(" · 100%"); }
        assertTrue(zero); assertTrue(whole);
    }

    @Test public void lightDarkAndNarrowRowsRemainBoundedAndCloseReleasesHandlers() throws Exception {
        for (boolean dark : new boolean[] {false, true}) {
            renderer.close(); ui = new NativeUi(activity.get(), dark); renderer = create(ui); activity.get().setContentView(renderer);
            render(node("Row", new JSONObject().put("wrap", true).put("gap", "sm"), node("Card", new JSONObject().put("title", "Long title ".repeat(20)).put("tone", "warning"), node("Input", props("hello"))),
                    node("Stat", new JSONObject().put("label", "Count").put("value", 4)), node("Segmented", props("one").put("options", new JSONArray().put("one").put("two")))), 0);
            fit(renderer);
            Bitmap image = Bitmap.createBitmap(320, Math.max(1, renderer.getHeight()), Bitmap.Config.ARGB_8888); renderer.draw(new Canvas(image)); image.recycle();
            EditText input = descendant(renderer, EditText.class); input.setText("unsent"); int count = calls.size(); renderer.close(); frame(); assertEquals(count, calls.size()); assertEquals(0, renderer.getChildCount());
        }
    }
    @Test public void allPrimitivesHaveLightDarkNarrowAndPhoneVisualFixtures() throws Exception {
        for (boolean dark : new boolean[] {false, true}) for (int width : new int[] {320, 390}) {
            renderer.close(); ui = new NativeUi(activity.get(), dark, "zh-CN"); renderer = create(ui); activity.get().setContentView(renderer);
            JSONArray options = new JSONArray().put("标准").put("扩展").put("完整");
            JSONArray data = new JSONArray().put(new JSONObject().put("label", "本地").put("value", 24))
                    .put(new JSONObject().put("label", "远程").put("value", 16));
            JSONObject tree = node("Stack", new JSONObject(),
                    node("Text", new JSONObject().put("variant", "heading"), "原生交互组件 · 合成布局夹具"),
                    node("Row", new JSONObject().put("gap", "sm"), node("Badge", new JSONObject().put("tone", "success"), "本地状态"),
                            node("Stat", new JSONObject().put("label", "容量").put("value", 40).put("delta", "+8"))),
                    node("Card", new JSONObject().put("title", "容量规划").put("subtitle", "长标题、中文与 English 内容应在窄屏中自然换行。").put("tone", "warning"),
                            node("Text", new JSONObject(), "交互只修改当前页面的临时值，不执行宿主操作。"),
                            node("Button", new JSONObject().put("label", "计算").put("variant", "primary").put("onClick", handler("click")))),
                    node("Slider", props(40).put("label", "并发数量").put("min", 0).put("max", 100)),
                    node("Select", props("标准").put("label", "方案").put("options", options)),
                    node("RadioGroup", props("标准").put("label", "部署方式").put("options", options)),
                    node("Checkbox", new JSONObject().put("label", "包含诊断").put("checked", true).put("onChange", handler("check"))),
                    node("Switch", new JSONObject().put("label", "实时预览").put("checked", true).put("onChange", handler("switch"))),
                    node("CheckboxGroup", props(new JSONArray().put("标准")).put("label", "可选模块").put("options", options)),
                    node("Segmented", props("标准").put("label", "级别").put("options", options)),
                    node("NumberInput", props(12.5).put("label", "预算").put("step", .5)),
                    node("Input", props("中文 / 日本語 / English").put("label", "名称")),
                    node("Textarea", props("第一行说明\n第二行说明").put("label", "补充说明").put("rows", 2)),
                    node("Table", new JSONObject().put("columns", new JSONArray().put(new JSONObject().put("key", "name").put("label", "项目"))
                            .put(new JSONObject().put("key", "count").put("label", "数量").put("align", "right")))
                            .put("rows", new JSONArray().put(new JSONObject().put("name", "本地").put("count", 24)).put(new JSONObject().put("name", "远程").put("count", 16)))),
                    node("BarChart", new JSONObject().put("title", "负载对比").put("data", data)),
                    node("LineChart", new JSONObject().put("title", "容量趋势").put("data", data)),
                    node("PieChart", new JSONObject().put("title", "容量占比").put("data", data)));
            renderer.handle(new JSONObject().put("type", "render").put("tree", tree).put("stateVersion", ++version));
            renderer.setPadding(ui.dp(12), ui.dp(12), ui.dp(12), ui.dp(12)); renderer.setBackgroundColor(ui.surface);
            measure(renderer, width); fit(renderer);
            TextView numericCell = textView(renderer, "24");
            assertTrue("表格数值必须有实际布局：width=" + numericCell.getWidth() + ", left=" + numericCell.getLeft()
                    + ", parentWidth=" + ((View) numericCell.getParent()).getWidth(), numericCell.getWidth() > 0 && numericCell.getHeight() > 0 && numericCell.getLayout() != null);
            assertTrue("数值列文字布局不能超出单元格：layout=" + numericCell.getLayout().getWidth() + ", cell=" + numericCell.getWidth() + ", scroll=" + numericCell.getScrollX(), numericCell.getLayout().getWidth() > 0 && numericCell.getLayout().getWidth() <= numericCell.getWidth());
            assertTrue("数值列不能只分配 padding 宽度", numericCell.getWidth() - numericCell.getTotalPaddingLeft() - numericCell.getTotalPaddingRight() >= numericCell.getPaint().measureText("24"));
            TextView nameCell = textView(renderer, "本地");
            assertTrue("数值列不可与名称列重叠：left=" + numericCell.getLeft() + ", nameRight=" + nameCell.getRight(), numericCell.getLeft() >= nameCell.getRight());
            android.graphics.Rect cellBounds = new android.graphics.Rect(0, 0, numericCell.getWidth(), numericCell.getHeight());
            renderer.offsetDescendantRectToMyCoords(numericCell, cellBounds);
            assertTrue("短表格的数值列不能被挤出视口：" + cellBounds + ", root=" + renderer.getWidth(), cellBounds.left >= 0 && cellBounds.right <= renderer.getWidth());
            Bitmap image = Bitmap.createBitmap(width, Math.max(1, renderer.getHeight()), Bitmap.Config.ARGB_8888);
            // TextView 的右对齐单行滚动在真实 pre-draw 阶段定位，不能只 measure/layout 后截图。
            renderer.getViewTreeObserver().dispatchOnPreDraw();
            renderer.draw(new Canvas(image));
            java.nio.file.Path directory = java.nio.file.Path.of(System.getProperty("spool.ui.artifacts"), "intelligent-ui");
            java.nio.file.Files.createDirectories(directory);
            try (java.io.OutputStream output = java.nio.file.Files.newOutputStream(directory.resolve("components-" + (dark ? "dark" : "light") + "-" + width + ".png"))) {
                assertTrue(image.compress(Bitmap.CompressFormat.PNG, 100, output));
            } finally { image.recycle(); }
        }
    }

    @Test public void allControlDefaultsAreLocalizedWithoutFabricatingValues() throws Exception {
        for (String locale : new String[] {"en", "zh-CN", "ja"}) {
            renderer.close(); ui = new NativeUi(activity.get(), false, locale); renderer = create(ui); activity.get().setContentView(renderer);
            render(node("Stack", new JSONObject(), node("Checkbox", new JSONObject().put("onChange", handler("check"))),
                    node("Switch", new JSONObject().put("onChange", handler("switch"))), node("NumberInput", props(JSONObject.NULL)),
                    node("Textarea", props(""))), 0);
            assertNotNull(textView(renderer, ui.t("Interactive checkbox"))); assertNotNull(textView(renderer, ui.t("Interactive switch")));
            assertNotNull(textView(renderer, ui.t("Interactive number input"))); assertNotNull(textView(renderer, ui.t("Interactive text area")));
            assertEquals(0, calls.size());
        }
    }

    private static void fit(ViewGroup root) {
        if (root instanceof HorizontalScrollView) return;
        for (int i = 0; i < root.getChildCount(); i++) {
            View child = root.getChildAt(i); if (child.getVisibility() == View.GONE) continue;
            assertTrue(child.getClass().getSimpleName() + " exceeds right edge", child.getRight() <= root.getWidth()); assertTrue(child.getLeft() >= 0);
            if (child instanceof ViewGroup) fit((ViewGroup) child);
        }
    }
}
