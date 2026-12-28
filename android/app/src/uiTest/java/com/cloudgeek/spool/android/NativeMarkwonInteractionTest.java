package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.app.Activity;
import android.os.Looper;
import android.text.Selection;
import android.text.Spannable;
import android.text.Spanned;
import android.text.style.URLSpan;
import android.view.MotionEvent;
import android.view.View;
import android.widget.TextView;
import androidx.recyclerview.widget.ConcatAdapter;
import androidx.recyclerview.widget.RecyclerView;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeMarkwonInteractionTest {
    static final class Fixture implements AutoCloseable {
        final ActivityController<Activity> controller;
        final NativeHistoryScroll.State state = new NativeHistoryScroll.State();
        final NativeUi ui;
        final NativeMarkwonHistory history;
        final java.util.List<String> opened = new java.util.ArrayList<>();
        Fixture() {
            RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
            controller = Robolectric.buildActivity(Activity.class).setup();
            ui = new NativeUi(controller.get(), false, "en");
            history = new NativeMarkwonHistory(ui, state, opened::add);
            ui.beforeDisclosure = history::preservePosition;
            controller.get().setContentView(history);
        }
        void source(String source) { history.begin(); history.markdown("answer", source); history.end(); }
        void ready() throws Exception { NativeMarkwonHistoryTest.await(history); }
        @Override public void close() { history.dispose(); controller.close(); }
    }
    private TextView text(Fixture f, String contains) {
        return NativeMarkwonHistoryTest.texts(f.history).stream().filter(t -> t.getText().toString().contains(contains)).findFirst().orElseThrow();
    }

    static float[] linkPoint(View root, TextView text, String target) {
        Spanned document = (Spanned) text.getText();
        URLSpan link = java.util.Arrays.stream(document.getSpans(0, text.length(), URLSpan.class))
                .filter(span -> span.getURL().equals(target)).findFirst().orElseThrow();
        int start = document.getSpanStart(link), line = text.getLayout().getLineForOffset(start);
        float x = (text.getLayout().getPrimaryHorizontal(start) + text.getLayout().getPrimaryHorizontal(start + 1)) / 2;
        float y = (text.getLayout().getLineTop(line) + text.getLayout().getLineBottom(line)) / 2f;
        int[] origin = new int[2], child = new int[2]; root.getLocationOnScreen(origin); text.getLocationOnScreen(child);
        return new float[] {child[0] - origin[0] + text.getTotalPaddingLeft() - text.getScrollX() + x,
                child[1] - origin[1] + text.getTotalPaddingTop() - text.getScrollY() + y};
    }

    static void touch(View root, long start, long at, int action, float x, float y) {
        MotionEvent event = MotionEvent.obtain(start, at, action, x, y, 0);
        event.setSource(android.view.InputDevice.SOURCE_TOUCHSCREEN);
        try { root.dispatchTouchEvent(event); } finally { event.recycle(); }
    }

    static void tapLink(View root, TextView text, String target) {
        float[] point = linkPoint(root, text, target); long now = android.os.SystemClock.uptimeMillis();
        touch(root, now, now, MotionEvent.ACTION_DOWN, point[0], point[1]);
        touch(root, now, now + 40, MotionEvent.ACTION_UP, point[0], point[1]);
    }

    @Test @Config(sdk = {26, 34, 35}) public void aSingleTapOpensFileUrlImageAndCitationLinksInSelectableMarkdown() throws Exception {
        try (Fixture f = new Fixture()) {
            String[][] cases = {
                    {"Before [File](docs/guide.md#L3) after.", "docs/guide.md#L3"},
                    {"Before [Website](https://example.com/docs) after.", "https://example.com/docs"},
                    {"Visit https://example.com/bare", "https://example.com/bare"},
                    {"![Diagram](docs/diagram.png)", "docs/diagram.png"},
                    {"See :codex-file-citation{path=\"src/Main.java\"}", "src/Main.java"}
            };
            for (String[] value : cases) {
                f.source(value[0]); f.ready(); TextView text = NativeMarkwonHistoryTest.texts(f.history).get(0);
                assertTrue(text.isTextSelectable()); text.clearFocus(); f.opened.clear();
                tapLink(f.history, text, value[1]);
                assertEquals("One real tap must dispatch " + value[1], java.util.List.of(value[1]), f.opened);
            }
        }
    }

    @Test @Config(sdk = {26, 34, 35}) public void accessibilitySelectionPreparesCopyableMarkdownWithoutClickingLinks() throws Exception {
        try (Fixture f = new Fixture()) {
            f.source("Before [File](docs/guide.md) after."); f.ready();
            NativeMarkwonTextView text = (NativeMarkwonTextView) text(f, "Before");
            // API 26 的 TextView 只对已获得输入焦点的文本复制选区，模拟读屏编辑的实际目标。
            assertTrue(text.requestFocusFromTouch());
            android.os.Bundle selection = new android.os.Bundle();
            selection.putInt(android.view.accessibility.AccessibilityNodeInfo.ACTION_ARGUMENT_SELECTION_START_INT, 7);
            selection.putInt(android.view.accessibility.AccessibilityNodeInfo.ACTION_ARGUMENT_SELECTION_END_INT, 11);
            assertTrue(text.performAccessibilityAction(android.view.accessibility.AccessibilityNodeInfo.ACTION_SET_SELECTION, selection));
            assertEquals(7, text.getSelectionStart()); assertEquals(11, text.getSelectionEnd());
            assertTrue("设置选区不能打开链接", f.opened.isEmpty());
            assertTrue(text.onTextContextMenuItem(android.R.id.copy));
            android.content.ClipboardManager clipboard = (android.content.ClipboardManager) f.controller.get().getSystemService(android.content.Context.CLIPBOARD_SERVICE);
            assertEquals("File", clipboard.getPrimaryClip().getItemAt(0).getText().toString());
        }
    }

    @Test @Config(sdk = {26, 34, 35}) public void fileLinksStillRespondToTouchAfterRecyclingAndReferenceUpdates() throws Exception {
        try (Fixture f = new Fixture()) {
            String paragraphs = "\n\nText with no link. ".repeat(100);
            f.source("[Open file][file]" + paragraphs + "\n\n[file]: docs/old.md#L2"); f.ready();
            f.history.scrollToPosition(0); f.ready();
            tapLink(f.history, text(f, "Open file"), "docs/old.md#L2");
            assertEquals(java.util.List.of("docs/old.md#L2"), f.opened);
            f.history.scrollToPosition(75); f.ready();
            assertTrue(f.history.metrics().getLong("recycles") > 0);
            f.source("[Open file][file]" + paragraphs + "\n\n[file]: docs/new.md#L5"); f.ready();
            f.history.scrollToPosition(0); f.ready();
            TextView rebound = text(f, "Open file");
            tapLink(f.history, rebound, "docs/new.md#L5");
            assertEquals(java.util.List.of("docs/old.md#L2", "docs/new.md#L5"), f.opened);
            assertTrue(rebound.isTextSelectable());
            Selection.setSelection((Spannable) rebound.getText(), 0, 4);
            assertTrue(rebound.onTextContextMenuItem(android.R.id.copy));
            android.content.ClipboardManager clipboard = (android.content.ClipboardManager) f.controller.get().getSystemService(android.content.Context.CLIPBOARD_SERVICE);
            assertEquals("Open", clipboard.getPrimaryClip().getItemAt(0).getText().toString());
        }
    }

    @Test @Config(sdk = {26, 34, 35}) public void draggingFromALinkScrollsHistoryWithoutOpeningIt() throws Exception {
        try (Fixture f = new Fixture()) {
            f.source(("[File](docs/file.md) and plain words.\n\n").repeat(100)); f.ready();
            f.history.scrollToPosition(40); f.ready();
            TextView text = NativeMarkwonHistoryTest.texts(f.history).stream().filter(t -> t.getTop() > 250 && t.getBottom() < 600).findFirst().orElseThrow();
            float[] point = linkPoint(f.history, text, "docs/file.md");
            int first = f.history.metrics().getInt("firstVisible"), top = f.history.metrics().getInt("firstTop");
            long now = android.os.SystemClock.uptimeMillis();
            touch(f.history, now, now, MotionEvent.ACTION_DOWN, point[0], point[1]);
            touch(f.history, now, now + 30, MotionEvent.ACTION_MOVE, point[0], point[1] - 60);
            touch(f.history, now, now + 60, MotionEvent.ACTION_MOVE, point[0], point[1] - 160);
            touch(f.history, now, now + 100, MotionEvent.ACTION_UP, point[0], point[1] - 160);
            assertTrue("Scrolling across links must not navigate", f.opened.isEmpty());
            assertTrue("The parent must still scroll", first != f.history.metrics().getInt("firstVisible") || top != f.history.metrics().getInt("firstTop"));
        }
    }
    @Test public void extendingLastParagraphPreservesSelectionInUnchangedParagraph() throws Exception {
        try (Fixture f = new Fixture()) {
            String first = "Unchanged paragraph for reading.";
            f.source(first + "\n\nStreaming tail."); f.ready();
            TextView reading = text(f, first);
            f.history.preservePosition(reading);
            Selection.setSelection((Spannable) reading.getText(), 2, 10);
            Object document = reading.getText();
            RecyclerView.Adapter<?> adapter = ((ConcatAdapter) f.history.getAdapter()).getAdapters().get(0);
            long identity = adapter.getItemId(0);
            f.source(first + "\n\nStreaming tail with more tokens."); f.ready();
            TextView after = text(f, first);
            assertEquals("Unchanged paragraph: sameDocument=" + (document == after.getText()) + ", sameStableId=" + (identity == adapter.getItemId(0)), 10, after.getSelectionEnd());
        }
    }
    @Test public void openingLastDisclosureKeepsItsHeadingInPlace() throws Exception {
        try (Fixture f = new Fixture()) {
            NativeDisclosureRow[] heading = new NativeDisclosureRow[1];
            View[] body = new View[1];
            f.history.begin(); f.history.markdown("earlier", "Earlier paragraph.\n\n".repeat(80));
            f.history.chrome("last/heading", true, children -> {
                heading[0] = (NativeDisclosureRow) children.use("toggle", "toggle", () -> new NativeDisclosureRow(f.ui, "Expand", "", "", true, false, false, () -> {
                    body[0].getLayoutParams().height = 1800; body[0].requestLayout();
                }));
                body[0] = children.use("body", "body", () -> f.ui.space(1));
            });
            f.history.chrome("last/footer", true, children -> children.use("gap", "gap", () -> f.ui.space(38)));
            f.history.end(); f.ready();
            int[] before = new int[2]; heading[0].getLocationOnScreen(before);
            assertTrue(f.state.following); assertTrue(before[1] >= 0 && before[1] < 800);
            heading[0].performClick(); f.ready();
            int[] after = new int[2]; heading[0].getLocationOnScreen(after);
            assertEquals("Expanding below a heading must preserve its screen position", before[1], after[1]);
            assertFalse(f.state.following);
        }
    }
    @Test public void nearBottomRetainsExistingNinetyPixelFollowBehavior() throws Exception {
        try (Fixture f = new Fixture()) {
            f.source("Paragraph.\n\n".repeat(100)); f.ready();
            assertTrue(f.state.following);
            f.history.scrollBy(0, -40);
            assertTrue("Moving 40 pixels up remains inside the existing 90dp follow threshold", f.state.following);
        }
    }

    @Test @Config(sdk = {26, 34, 35}) public void streamingLayoutDoesNotPullAnActiveNearBottomDragBackToLatest() throws Exception {
        try (Fixture f = new Fixture()) {
            String source = "Paragraph.\n\n".repeat(100);
            f.source(source); f.ready();
            int bottom = f.history.contentOffset();
            long now = android.os.SystemClock.uptimeMillis();
            touch(f.history, now, now, MotionEvent.ACTION_DOWN, 200, 300);
            touch(f.history, now, now + 30, MotionEvent.ACTION_MOVE, 200, 340);
            touch(f.history, now, now + 60, MotionEvent.ACTION_MOVE, 200, 370);
            assertEquals(RecyclerView.SCROLL_STATE_DRAGGING, f.history.getScrollState());
            assertTrue("真实向上拖动必须离开底部", f.history.contentOffset() < bottom);
            assertTrue("起步仍保留既有近底跟随阈值", f.state.following);
            int first = f.history.metrics().getInt("firstVisible"), top = f.history.metrics().getInt("firstTop");
            f.source(source + "Streaming tail."); f.ready();
            assertEquals("流式布局不能重置手指所在的阅读行", first, f.history.metrics().getInt("firstVisible"));
            assertEquals("流式布局不能将正在拖动的视口拉回末尾", top, f.history.metrics().getInt("firstTop"));
            touch(f.history, now, now + 90, MotionEvent.ACTION_MOVE, 200, 400);
            assertTrue("更新后仍能继续向上拖动", f.history.contentOffset() < bottom);
            touch(f.history, now, now + 2000, MotionEvent.ACTION_UP, 200, 400);
        }
    }

    @Test @Config(sdk = {26, 34, 35}) public void streamingLayoutDoesNotResetAnActiveNearBottomFling() throws Exception {
        try (Fixture f = new Fixture()) {
            String source = "Paragraph.\n\n".repeat(100);
            f.source(source); f.ready();
            int bottom = f.history.contentOffset();
            assertTrue(f.history.fling(0, -400));
            assertEquals(RecyclerView.SCROLL_STATE_SETTLING, f.history.getScrollState());
            // 在真实 fling 活动期间推进一个滚动样本，不让测试时钟提前跑完整段动画。
            f.history.scrollBy(0, -20);
            assertTrue("原生滚动必须已向上移动", f.history.contentOffset() < bottom);
            assertTrue("低速 fling 尚未越过既有近底阈值", f.state.following);
            int first = f.history.metrics().getInt("firstVisible"), top = f.history.metrics().getInt("firstTop");
            f.source(source + "Streaming tail."); NativeMarkwonHistoryTest.layout(f.history);
            assertTrue("流式布局不能把 fling 拉回更晚的阅读行", f.history.metrics().getInt("firstVisible") <= first);
            if (f.history.metrics().getInt("firstVisible") == first)
                assertTrue("同一阅读行只能继续向上移动，不能回跳", f.history.metrics().getInt("firstTop") >= top);
            f.history.stopScroll();
        }
    }

    @Test public void scrollingAnUnchangedFollowRegionDoesNotPublishRepeatedComposerUpdates() throws Exception {
        try (Fixture f = new Fixture()) {
            f.source("Paragraph.\n\n".repeat(100)); f.ready();
            f.history.scrollToPosition(30); f.ready();
            java.util.List<Boolean> updates = new java.util.ArrayList<>(); f.history.onFollowing(updates::add);
            assertEquals(java.util.List.of(false), updates);
            for (int i = 0; i < 30; i++) f.history.scrollBy(0, -2);
            assertEquals("Scroll anchors keep updating without publishing the same follow state every frame", java.util.List.of(false), updates);
            assertFalse(f.state.recyclerKey.isEmpty()); f.history.latest();
            assertEquals(java.util.List.of(false, true), updates);
        }
    }
    @Test public void markdownImageAndBareUrlKeepTheirExistingOpenActions() throws Exception {
        try (Fixture f = new Fixture()) {
            String source = "![diagram](docs/diagram.png)\n\nVisit https://example.com/docs";
            View reference = NativeMarkdown.view(f.ui, source, false, s -> {});
            int before = links(reference);
            assertEquals("The production renderer exposes both actions", 2, before);
            f.source(source); f.ready();
            assertEquals("The trial must retain Markdown image and bare URL actions", before, links(f.history));
        }
    }

    @Test public void changingReferenceDefinitionsInvalidatesOnlyTheirRenderedBlock() throws Exception {
        try (Fixture f = new Fixture()) {
            f.source("First paragraph.\n\n[Reference][target]\n\nUnchanged last paragraph.\n\n[target]: https://example.com/old"); f.ready();
            TextView untouched = text(f, "Unchanged last"); Object document = untouched.getText();
            long prepared = f.history.metrics().getLong("preparedBlocks");
            f.source("First paragraph.\n\n[Reference][target]\n\nUnchanged last paragraph.\n\n[target]: https://example.com/new"); f.ready();
            TextView reference = text(f, "Reference");
            for (android.text.style.ClickableSpan link : ((android.text.Spanned) reference.getText()).getSpans(0, reference.length(), android.text.style.ClickableSpan.class)) link.onClick(reference);
            assertEquals(java.util.List.of("https://example.com/new"), f.opened);
            assertSame(document, text(f, "Unchanged last").getText());
            assertEquals("A changed reference must not prepare unrelated blocks", prepared + 1, f.history.metrics().getLong("preparedBlocks"));
        }
    }

    @Test public void insertionDeletionAndReorderingRetainTheReadersDocumentAndLogicalAnchor() throws Exception {
        try (Fixture f = new Fixture()) {
            String tail = "\n\nLater paragraph.".repeat(80);
            f.source("First.\n\nReading paragraph.\n\nAnother.\n\nLast." + tail); f.ready();
            f.history.scrollToPosition(1); f.ready();
            TextView reading = text(f, "Reading"); f.history.preservePosition(reading);
            Object document = reading.getText(); Selection.setSelection((Spannable) reading.getText(), 1, 7);
            int before = reading.getTop();
            f.source("New first.\n\nAnother.\n\nReading paragraph.\n\nLast." + tail); f.ready();
            assertSame(document, text(f, "Reading").getText()); assertEquals(7, text(f, "Reading").getSelectionEnd());
            assertEquals(before, text(f, "Reading").getTop());
            assertFalse(NativeMarkwonHistoryTest.texts(f.history).stream().anyMatch(t -> t.getText().toString().equals("First.")));
        }
    }

    @Test public void escapedLinksCodeAndNestedLabelsKeepNativeClickBoundaries() throws Exception {
        try (Fixture f = new Fixture()) {
            f.source("![diagram](docs/diagram.png) and https://example.com/a.\n\n"
                    + "`https://literal.example` and https\\://escaped.example\n\n"
                    + "[https://label.example](https://target.example) and :codex-file-citation{path=\"src/Main.java\"}");
            f.ready();
            for (TextView text : NativeMarkwonHistoryTest.texts(f.history))
                for (android.text.style.ClickableSpan link : ((android.text.Spanned) text.getText()).getSpans(0, text.length(), android.text.style.ClickableSpan.class)) link.onClick(text);
            assertEquals(4, f.opened.size());
            assertEquals(java.util.Set.of("docs/diagram.png", "https://example.com/a", "https://target.example", "src/Main.java"), new java.util.HashSet<>(f.opened));
        }
    }

    @Test public void unchangedLongHistoryReconcilesEachSegmentOnceWithoutRebinding() throws Exception {
        try (Fixture f = new Fixture()) {
            for (int pass = 0; pass < 2; pass++) {
                long reconciled = f.history.metrics().getLong("reconciledSegments"), binds = f.history.metrics().getLong("binds");
                f.history.begin();
                for (int i = 0; i < 600; i++) f.history.chrome("turn-" + i + "/heading", false,
                        children -> children.use("label", "label", () -> f.ui.text("Turn summary", 13, f.ui.text)));
                f.history.end(); f.ready();
                assertEquals(reconciled + 600, f.history.metrics().getLong("reconciledSegments"));
                if (pass > 0) assertEquals(binds, f.history.metrics().getLong("binds"));
            }
        }
    }
    private int links(View root) {
        int count = 0;
        for (TextView text : NativeMarkwonHistoryTest.texts(root)) if (text.getText() instanceof android.text.Spanned)
            count += ((android.text.Spanned) text.getText()).getSpans(0, text.length(), android.text.style.ClickableSpan.class).length;
        return count;
    }
}
