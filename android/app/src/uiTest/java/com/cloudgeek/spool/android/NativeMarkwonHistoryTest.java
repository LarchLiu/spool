package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.os.Looper;
import android.text.Selection;
import android.text.Spannable;
import android.text.Spanned;
import android.text.style.ClickableSpan;
import android.view.View;
import android.view.ViewGroup;
import android.widget.TextView;
import androidx.recyclerview.widget.ConcatAdapter;
import androidx.recyclerview.widget.RecyclerView;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.AbstractExecutorService;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Future;
import java.util.concurrent.FutureTask;
import java.util.concurrent.RejectedExecutionException;
import java.util.concurrent.RunnableFuture;
import java.util.concurrent.TimeUnit;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.Shadows;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeMarkwonHistoryTest {
    private static final class ControlledParser extends AbstractExecutorService implements AutoCloseable {
        private final ArrayDeque<Runnable> queued = new ArrayDeque<>();
        private final List<Runnable> submitted = new ArrayList<>();
        private final boolean ignoreCancellation;
        private boolean shutdown;
        private int cancellationRequests;
        ControlledParser() { this(false); }
        ControlledParser(boolean ignoreCancellation) { this.ignoreCancellation = ignoreCancellation; }
        int queued() { return queued.size(); }
        int submitted() { return submitted.size(); }
        long cancelled() { return submitted.stream().filter(task -> ((Future<?>) task).isCancelled()).count(); }
        @Override protected <T> RunnableFuture<T> newTaskFor(Runnable task, T result) {
            return new FutureTask<T>(task, result) {
                @Override public boolean cancel(boolean mayInterrupt) {
                    cancellationRequests++;
                    // 可选地模拟未能及时终止的旧任务，必须依靠提交校验拒绝迟到结果。
                    return !ignoreCancellation && super.cancel(mayInterrupt);
                }
            };
        }
        @Override public void execute(Runnable task) {
            if (shutdown) throw new RejectedExecutionException();
            queued.add(task); submitted.add(task);
        }
        void runNext() throws Exception {
            assertFalse("必须有待执行的解析任务", queued.isEmpty());
            Runnable task = queued.removeFirst();
            // 在真实工作线程运行 Markwon，由测试决定解析与 UI 提交的先后，不依赖 sleep 或输入空档。
            Thread worker = new Thread(task, "spool-markdown-test");
            worker.start();
            try {
                worker.join(10_000);
                assertFalse("受控解析任务必须完成", worker.isAlive());
                Future<?> future = (Future<?>) task;
                if (!future.isCancelled()) future.get();
            } finally {
                if (worker.isAlive()) { worker.interrupt(); worker.join(); }
            }
        }
        @Override public void shutdown() { shutdown = true; }
        @Override public List<Runnable> shutdownNow() {
            shutdown = true;
            List<Runnable> remaining = new ArrayList<>(queued); queued.clear();
            for (Runnable task : remaining) ((Future<?>) task).cancel(true);
            return remaining;
        }
        @Override public boolean isShutdown() { return shutdown; }
        @Override public boolean isTerminated() { return shutdown && queued.isEmpty(); }
        @Override public boolean awaitTermination(long timeout, TimeUnit unit) { return isTerminated(); }
        @Override public void close() { shutdownNow(); }
    }

    private static final class Fixture implements AutoCloseable {
        final ActivityController<Activity> controller;
        final NativeMarkwonHistory history;
        final NativeUi ui;
        final NativeHistoryScroll.State state = new NativeHistoryScroll.State();
        final List<String> opened = new ArrayList<>();
        Fixture() { this("mdpi"); }
        Fixture(String density) { this(density, null); }
        Fixture(ExecutorService parser) { this("mdpi", parser); }
        Fixture(String density, ExecutorService parser) {
            RuntimeEnvironment.setQualifiers("w360dp-h800dp-" + density);
            controller = Robolectric.buildActivity(Activity.class).setup();
            ui = new NativeUi(controller.get(), false, "zh-CN");
            history = parser == null ? new NativeMarkwonHistory(ui, state, opened::add)
                    : new NativeMarkwonHistory(ui, state, opened::add, parser);
            controller.get().setContentView(history);
        }
        void source(String source) { history.begin(); history.markdown("answer", source); history.end(); }
        void frame() { layout(history); }
        void commit() { for (int i = 0; i < 4; i++) { Shadows.shadowOf(Looper.getMainLooper()).idle(); frame(); } }
        void ready() throws Exception { await(history); }
        @Override public void close() { history.dispose(); controller.close(); }
    }

    static void layout(View root) {
        root.measure(View.MeasureSpec.makeMeasureSpec(360, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
        root.layout(0, 0, 360, 800); root.getViewTreeObserver().dispatchOnPreDraw();
    }
    static void await(NativeMarkwonHistory history) throws Exception {
        for (int i = 0; i < 200; i++) {
            Shadows.shadowOf(Looper.getMainLooper()).idle(); layout(history);
            if (history.pending() == 0) break;
            Thread.sleep(10);
        }
        if (history.pending() != 0) {
            java.lang.reflect.Field field = NativeMarkwonHistory.class.getDeclaredField("current"); field.setAccessible(true);
            for (Object segment : ((java.util.Map<?, ?>) field.get(history)).values()) {
                java.lang.reflect.Field parsing = segment.getClass().getDeclaredField("parsing"); parsing.setAccessible(true);
                java.util.concurrent.Future<?> task = (java.util.concurrent.Future<?>) parsing.get(segment);
                if (task != null && task.isDone()) task.get();
            }
        }
        assertEquals("The owned background parser must finish: " + history.metrics(), 0, history.pending());
        assertEquals("CommonMark/Markwon binary compatibility must hold", 0, history.metrics().getLong("parseErrors"));
        for (int i = 0; i < 4; i++) { Shadows.shadowOf(Looper.getMainLooper()).idle(); layout(history); }
    }
    static List<TextView> texts(View root) {
        List<TextView> result = new ArrayList<>();
        if (root instanceof TextView) result.add((TextView) root);
        if (root instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) result.addAll(texts(((ViewGroup) root).getChildAt(i)));
        return result;
    }

    private static NativeCodeBlock code(View root) {
        if (root instanceof NativeCodeBlock) return (NativeCodeBlock) root;
        if (root instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
            NativeCodeBlock found = code(((ViewGroup) root).getChildAt(i)); if (found != null) return found;
        }
        return null;
    }

    @Test public void streamingIuiKeepsRecyclerHolderWhileSourceAndFenceCompletionChange() throws Exception {
        try (ControlledParser parser = new ControlledParser(); Fixture f = new Fixture(parser)) {
            String head = "```intelligent-ui\nexport default () => <Text>";
            f.source(head + "First"); parser.runNext(); f.commit();
            NativeCodeBlock first = code(f.history); assertNotNull(first);
            long id = f.history.getChildViewHolder((View) first.getParent()).getItemId();
            f.source(head + "First second</Text>;\n```\n"); parser.runNext(); f.commit();
            NativeCodeBlock after = code(f.history); assertSame(first, after);
            assertEquals(id, f.history.getChildViewHolder((View) after.getParent()).getItemId());
            assertTrue(after.code.getText().toString().contains("First second"));
            assertEquals(View.GONE, after.sourceToggle.getVisibility());
            assertEquals(0, f.history.metrics().getLong("parseErrors"));
        }
    }

    @Test public void codeRowsUseNativeHeadersHorizontalScrollAndLazySyntaxWithoutChangingCopiedBytes() throws Exception {
        try (Fixture f = new Fixture()) {
            List<Runnable> jobs = new ArrayList<>();
            f.ui.syntax = new NativeSyntax(jobs::add, (language, source, dark) -> List.of(new NativeSyntaxEngine.Line(0, source.length(),
                    List.of(new NativeSyntaxEngine.Run(1, 6, 0xff123456, 0)))), () -> {});
            String literal = "\tconst value = '" + "long text ".repeat(30) + "';  \n\n";
            String source = "```typescript fixture.ts\n" + literal + "\n```\n\n" + "Tail paragraph.\n\n".repeat(80);
            f.source(source); f.ready();
            assertTrue("Offscreen code does not start view-bound tokenization", jobs.isEmpty());
            f.history.scrollToPosition(0); f.ready();
            NativeCodeBlock block = code(f.history); assertNotNull(block);
            assertEquals("typescript", block.language.getText().toString()); assertEquals(literal, block.code.getText().toString());
            assertTrue(block.code.getWidth() > block.scroll.getWidth());
            Object document = block.code.getText(); Selection.setSelection((Spannable) document, 1, 6);
            int height = block.getHeight(); for (Runnable job : List.copyOf(jobs)) job.run(); Shadows.shadowOf(Looper.getMainLooper()).idle(); f.frame();
            assertSame(document, block.code.getText()); assertEquals(1, block.code.getSelectionStart()); assertEquals(height, block.getHeight());
            assertEquals(1, ((Spanned) document).getSpans(0, literal.length(), android.text.style.ForegroundColorSpan.class).length);
            block.scroll.scrollTo(200, 0); assertTrue(block.copy.getRight() <= block.getWidth()); block.copy.performClick();
            android.content.ClipboardManager clipboard = (android.content.ClipboardManager) f.controller.get().getSystemService(android.content.Context.CLIPBOARD_SERVICE);
            assertEquals(literal, clipboard.getPrimaryClip().getItemAt(0).getText().toString());
            long parses = f.history.metrics().getLong("preparedBlocks"); f.source(source); f.ready();
            assertEquals(parses, f.history.metrics().getLong("preparedBlocks")); assertSame(document, code(f.history).code.getText());
            f.history.scrollToPosition(f.history.blocks() - 1); f.ready(); f.history.scrollToPosition(0); f.ready();
            assertEquals(literal, code(f.history).code.getText().toString());
        }
    }

    @Test public void codeNestedInQuotesStillGetsSyntaxDuringBackgroundBlockPreparation() throws Exception {
        try (Fixture f = new Fixture()) {
            f.ui.syntax = new NativeSyntax(Runnable::run, (language, source, dark) -> {
                assertNotEquals(Looper.getMainLooper().getThread(), Thread.currentThread());
                assertEquals("ts", language);
                return List.of(new NativeSyntaxEngine.Line(0, source.length(), List.of(new NativeSyntaxEngine.Run(0, 5, 0xff123456, 0))));
            }, () -> {});
            f.source("> ```ts\n> const value = 1;\n> ```"); f.ready();
            assertTrue(texts(f.history).stream().anyMatch(text -> text.getText() instanceof Spanned &&
                    java.util.Arrays.stream(((Spanned) text.getText()).getSpans(0, text.length(), android.text.style.ForegroundColorSpan.class))
                            .anyMatch(span -> span.getForegroundColor() == 0xff123456)));
        }
    }

    @Test public void mermaidInHistoryQuotesAndListsMountsTheOfflineDiagramAndCopiesItsLiteral() throws Exception {
        for (String source : new String[] {
                "```mermaid\nflowchart LR\n A --> B\n```",
                "> ```mermaid\n> flowchart LR\n>  A --> B\n> ```",
                "- Diagram\n\n  ```MERMAID\n  flowchart LR\n   A --> B\n  ```"}) {
            try (Fixture f = new Fixture()) {
                f.source(source); f.ready();
                NativeCodeBlock block = code(f.history); assertNotNull(block);
                assertEquals("flowchart LR\n A --> B", block.code.getText().toString());
                assertEquals(3, block.getChildCount());
                assertTrue(block.getChildAt(2) instanceof NativeMermaid);
                assertEquals(1, ((NativeMermaid) block.getChildAt(2)).getChildCount());
                block.copy.performClick();
                android.content.ClipboardManager clipboard = (android.content.ClipboardManager) f.controller.get().getSystemService(android.content.Context.CLIPBOARD_SERVICE);
                assertEquals("flowchart LR\n A --> B", clipboard.getPrimaryClip().getItemAt(0).getText().toString());
            }
        }
    }

    @SuppressWarnings({"rawtypes", "unchecked"})
    @Test @Config(sdk = {28, 34, 35}) public void recyclingCodeRetainsItsOwnDocumentButResetsSelectionFeedbackAndChangedOwner() throws Exception {
        try (Fixture f = new Fixture()) {
            List<Runnable> jobs = new ArrayList<>();
            f.ui.syntax = new NativeSyntax(jobs::add, (language, source, dark) -> List.of(new NativeSyntaxEngine.Line(0, source.length(),
                    List.of(new NativeSyntaxEngine.Run(0, 5, 0xff123456, 0)))), () -> {});
            f.source("```ts\nconst first = 1;\n```\n\n```text\nsecond literal\n```"); f.ready();
            RecyclerView.Adapter adapter = ((ConcatAdapter) f.history.getAdapter()).getAdapters().get(0);
            RecyclerView.ViewHolder holder = adapter.createViewHolder(f.history, adapter.getItemViewType(0));
            adapter.bindViewHolder(holder, 0); f.controller.get().setContentView(holder.itemView); layout(holder.itemView);
            for (Runnable job : List.copyOf(jobs)) job.run(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            NativeCodeBlock block = code(holder.itemView); Object document = block.code.getText(); int scheduled = jobs.size();
            assertEquals(1, ((Spanned) document).getSpans(0, block.code.length(), android.text.style.ForegroundColorSpan.class).length);
            Selection.setSelection((Spannable) document, 1, 5); block.copy.performClick();
            adapter.onViewRecycled(holder); adapter.bindViewHolder(holder, 0);
            assertSame("Returning to the same code retains its measured buffer and syntax", document, block.code.getText());
            assertEquals(-1, block.code.getSelectionStart()); assertEquals(f.ui.t("Copy code"), block.copy.getContentDescription());
            assertEquals(scheduled, jobs.size());
            adapter.onViewRecycled(holder); adapter.bindViewHolder(holder, 1);
            assertEquals("second literal", block.code.getText().toString()); assertEquals(f.ui.t("Plain text"), block.language.getText().toString());
            assertEquals(0, ((Spanned) block.code.getText()).getSpans(0, block.code.length(), android.text.style.ForegroundColorSpan.class).length);
            assertEquals(scheduled, jobs.size()); block.copy.performClick();
            android.content.ClipboardManager clipboard = (android.content.ClipboardManager) f.controller.get().getSystemService(android.content.Context.CLIPBOARD_SERVICE);
            assertEquals("second literal", clipboard.getPrimaryClip().getItemAt(0).getText().toString());
        }
    }

    @Test public void officialBlockAdapterReusesNativeHoldersAcrossHundredsOfParagraphs() throws Exception {
        try (Fixture f = new Fixture()) {
            StringBuilder source = new StringBuilder();
            for (int i = 0; i < 400; i++) source.append("段落 ").append(i).append(" **加粗** and English text.\n\n");
            f.source(source.toString()); f.ready();
            assertTrue(f.history.getAdapter() instanceof ConcatAdapter);
            assertEquals(400, f.history.blocks());
            assertEquals(400, f.history.metrics().getLong("preparedBlocks"));
            assertEquals(400, f.history.metrics().getLong("precomputedBlocks"));
            assertEquals(0, f.history.metrics().getLong("precomputeFailures"));
            assertTrue("Only the native viewport is attached: " + f.history.metrics(), f.history.getChildCount() < 40);
            for (int i : new int[] {0, 80, 160, 240, 320, 0, 399}) { f.history.scrollToPosition(i); f.frame(); }
            assertTrue("Distant jumps must not construct the whole document: " + f.history.metrics(), f.history.metrics().getLong("creates") < 100);
            assertTrue("Holders must be reused repeatedly", f.history.metrics().getLong("binds") > 2 * f.history.metrics().getLong("creates"));
            assertTrue(f.history.metrics().getLong("recycles") > 0);
            assertTrue("No browser rendering surface", texts(f.history).size() < 40);
        }
    }

    @Test public void nativeSelectionLinksAndGfmSurviveRecyclingAndContentUpdates() throws Exception {
        try (Fixture f = new Fixture()) {
            String source = "[原生链接](https://example.com/old) **粗体** ~~删除~~\n\n"
                    + "- [x] 完成任务\n- [ ] 待办任务\n\n1. First\n2. Second\n\n| 列一 | 列二 |\n| --- | --- |\n| 中文 | English |\n\n"
                    + "```java\nint value = 1;\n```\n\n" + "更多段落。\n\n".repeat(80);
            f.source(source); f.ready(); f.history.scrollToPosition(0); f.frame();
            TextView text = texts(f.history).stream().filter(t -> t.getText().toString().contains("原生链接")).findFirst().orElseThrow();
            assertTrue(text.isTextSelectable()); assertTrue(text.getText() instanceof Spannable);
            Selection.setSelection((Spannable) text.getText(), 0, 4);
            assertEquals(4, text.getSelectionEnd());
            for (ClickableSpan link : ((Spanned) text.getText()).getSpans(0, 4, ClickableSpan.class)) link.onClick(text);
            assertEquals(List.of("https://example.com/old"), f.opened);
            f.history.scrollToPosition(60); f.frame(); f.history.scrollToPosition(0); f.frame();
            f.source(source.replace("example.com/old", "example.com/new")); f.ready();
            f.history.scrollToPosition(0); f.frame();
            text = texts(f.history).stream().filter(t -> t.getText().toString().contains("原生链接")).findFirst().orElseThrow();
            for (ClickableSpan link : ((Spanned) text.getText()).getSpans(0, 4, ClickableSpan.class)) link.onClick(text);
            assertEquals(List.of("https://example.com/old", "https://example.com/new"), f.opened);
        }
    }

    @Test public void unchangedAnswersRetainTheirOfficialAdapterCacheAndDoNotRebind() throws Exception {
        try (Fixture f = new Fixture()) {
            f.source("First **answer**.\n\nSecond paragraph."); f.ready();
            long before = f.history.metrics().getLong("binds");
            RecyclerView.Adapter<?> adapter = ((ConcatAdapter) f.history.getAdapter()).getAdapters().get(0);
            f.source("First **answer**.\n\nSecond paragraph."); f.ready();
            assertSame(adapter, ((ConcatAdapter) f.history.getAdapter()).getAdapters().get(0));
            assertEquals(before, f.history.metrics().getLong("binds"));
            assertEquals(2, f.history.metrics().getLong("preparedBlocks"));
        }
    }

    @Test public void backgroundPrecomputedTextRetainsNativeLineBreaksBaselinesAndHeightAtEveryDensity() throws Exception {
        for (String density : new String[] {"mdpi", "420dpi", "xxhdpi"}) try (Fixture f = new Fixture(density)) {
            f.source("中文 **加粗** English words with mixed punctuation，测试原生换行。 More words to wrap over several native lines. ".repeat(3));
            f.ready(); TextView actual = texts(f.history).get(0);
            TextView reference = (TextView) android.view.LayoutInflater.from(f.controller.get()).inflate(R.layout.markwon_block, f.history, false);
            androidx.core.widget.TextViewCompat.setTextMetricsParams(reference, androidx.core.widget.TextViewCompat.getTextMetricsParams(actual));
            reference.setLineSpacing(actual.getLineSpacingExtra(), actual.getLineSpacingMultiplier());
            reference.setText(new android.text.SpannableStringBuilder(actual.getText()));
            int width = actual.getWidth(); assertTrue(width > 0);
            int widthSpec = View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY), heightSpec = View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED);
            actual.measure(widthSpec, heightSpec); reference.measure(widthSpec, heightSpec);
            assertEquals(0, f.history.metrics().getLong("precomputeFailures"));
            assertEquals(actual.getLineCount(), reference.getLineCount());
            assertEquals(actual.getMeasuredHeight(), reference.getMeasuredHeight());
            for (int line = 0; line < actual.getLineCount(); line++) {
                assertEquals(actual.getLayout().getLineStart(line), reference.getLayout().getLineStart(line));
                assertEquals(actual.getLayout().getLineEnd(line), reference.getLayout().getLineEnd(line));
                assertEquals(actual.getLayout().getLineBaseline(line), reference.getLayout().getLineBaseline(line));
            }
        }
    }

    @SuppressWarnings({"rawtypes", "unchecked"})
    @Test @Config(sdk = {26, 34, 35}) public void recycledMarkdownDefersLayoutUntilMeasuredAtTheCurrentWidthAndKeepsOnlyCurrentLinks() throws Exception {
        try (Fixture f = new Fixture()) {
            f.source("First **paragraph** with [old link](https://example.com/old).\n\nSecond _paragraph_ with [new link](https://example.com/new). "
                    + "中文换行内容 with more words to wrap. ".repeat(5));
            f.ready();
            RecyclerView.Adapter adapter = ((ConcatAdapter) f.history.getAdapter()).getAdapters().get(0);
            RecyclerView.ViewHolder holder = adapter.createViewHolder(f.history, adapter.getItemViewType(0));
            TextView text = (TextView) holder.itemView;
            adapter.bindViewHolder(holder, 0); layout(text);
            Selection.setSelection((Spannable) text.getText(), 0, 5); assertNotNull(text.getLayout());
            adapter.onViewRecycled(holder);
            assertEquals("", text.getText().toString());
            assertNull("Clearing an offscreen holder must not construct an empty text layout", text.getLayout());
            adapter.bindViewHolder(holder, 1);
            assertNull("The replacement document waits for its current row width", text.getLayout());
            assertEquals("The next document must not inherit the old selected range", text.getSelectionStart(), text.getSelectionEnd());
            text.measure(View.MeasureSpec.makeMeasureSpec(220, View.MeasureSpec.AT_MOST),
                    View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
            assertEquals("Short blocks and paragraph backgrounds still fill the row", 220, text.getMeasuredWidth());
            assertTrue(text.getLineCount() > 1);
            ClickableSpan[] links = ((Spanned) text.getText()).getSpans(0, text.length(), ClickableSpan.class);
            assertEquals(1, links.length);
            for (ClickableSpan link : links) link.onClick(text);
            assertEquals(List.of("https://example.com/new"), f.opened);
        }
    }

    @SuppressWarnings({"rawtypes", "unchecked"})
    @Test public void fontMetricChangesFallBackToTheCurrentNativeLayoutWithoutApplyingOldMetrics() throws Exception {
        try (Fixture f = new Fixture()) {
            f.source("Text with **style** and 中文."); f.ready();
            RecyclerView.Adapter adapter = ((ConcatAdapter) f.history.getAdapter()).getAdapters().get(0);
            RecyclerView.ViewHolder holder = adapter.createViewHolder(f.history, adapter.getItemViewType(0));
            TextView text = (TextView) holder.itemView; text.setTextSize(28);
            adapter.bindViewHolder(holder, 0); layout(text);
            assertTrue(text.getText().toString().contains("Text with style and 中文"));
            assertEquals(28, text.getTextSize(), .001); assertTrue(text.isTextSelectable());
            assertEquals(1, f.history.metrics().getLong("precomputeFallbacks"));
        }
    }

    @Test public void fileCitationsKeepTheirNativeActionWhileCodeStaysLiteral() throws Exception {
        try (Fixture f = new Fixture()) {
            f.source("See :codex-file-citation{path=\"src/Main.java\"} and `:codex-file-citation{path=\"literal.txt\"}`.");
            f.ready(); TextView text = texts(f.history).get(0);
            assertTrue(text.getText().toString().contains("Main.java"));
            assertTrue(text.getText().toString().contains(":codex-file-citation{path=\"literal.txt\"}"));
            ClickableSpan[] links = ((Spanned) text.getText()).getSpans(0, text.length(), ClickableSpan.class);
            assertEquals(1, links.length); links[0].onClick(text);
            assertEquals(List.of("src/Main.java"), f.opened);
        }
    }

    @Test public void continuousAppendsPublishCompletedPrefixesAndMergeQueuedSources() throws Exception {
        try (ControlledParser parser = new ControlledParser(); Fixture f = new Fixture(parser)) {
            String first = "First **progress**.\n\n";
            f.source(first);
            String latest = first + "Merged"; f.source(latest);
            for (int i = 0; i < 12; i++) { latest += " part" + i; f.source(latest); }
            assertEquals("持续追加只保留一个在途解析", 1, parser.queued());
            assertEquals(1, parser.submitted()); assertEquals(1, f.history.pending());
            parser.runNext();
            latest += " before-ui"; f.source(latest);
            assertEquals("工作完成但 UI 尚未提交时不能重复排队", 1, parser.submitted());
            assertEquals(0, parser.queued()); assertEquals(0, f.history.blocks());
            f.commit();
            assertTrue("输入仍在持续时必须显示已完成的前缀", texts(f.history).stream()
                    .anyMatch(text -> text.getText().toString().equals("First progress.")));
            assertEquals("提交前缀后立即解析合并的最新值", 1, parser.queued());
            assertEquals(2, parser.submitted()); assertEquals(1, f.history.pending());
            String middle = latest;
            for (int i = 12; i < 24; i++) { latest += " part" + i; f.source(latest); }
            parser.runNext();
            latest += " final"; f.source(latest);
            assertEquals(2, parser.submitted());
            f.commit();
            String middleText = middle.substring(first.length());
            assertTrue("第二次解析也能提交合法的中间正文", texts(f.history).stream()
                    .anyMatch(text -> text.getText().toString().equals(middleText)));
            assertFalse(texts(f.history).stream().anyMatch(text -> text.getText().toString().contains("final")));
            assertEquals(1, parser.queued()); assertEquals(1, f.history.pending());
            parser.runNext(); f.commit();
            String finalText = latest.substring(first.length());
            assertTrue("最终正文必须完整且不遗漏合并期间的输入", texts(f.history).stream()
                    .anyMatch(text -> text.getText().toString().equals(finalText)));
            assertEquals(2, f.history.blocks()); assertEquals(0, f.history.pending());
            assertEquals(0, parser.queued()); assertEquals(3, parser.submitted());
            assertEquals("纯追加不能请求取消解析", 0, parser.cancellationRequests);
            assertTrue("中间提交继续复用未变化的块", f.history.metrics().getLong("reusedBlocks") >= 2);
            assertEquals(0, f.history.metrics().getLong("parseErrors"));
        }
    }

    @Test public void replacementShorteningAndWithdrawalRejectCompletedOldPrefixes() throws Exception {
        String original = "Original **answer**.";
        for (String replacement : new String[] {"Replacement **answer**.", original, ""}) {
            try (ControlledParser parser = new ControlledParser(); Fixture f = new Fixture(parser)) {
                f.source(original); parser.runNext(); f.commit();
                long prepared = f.history.metrics().getLong("preparedBlocks");
                f.source(original + "\n\nWithdrawn tail."); parser.runNext();
                f.source(replacement); f.commit();
                assertFalse("已替换或撤回的迟到正文不能重新显示", texts(f.history).stream()
                        .anyMatch(text -> text.getText().toString().contains("Withdrawn tail")));
                assertEquals(prepared, f.history.metrics().getLong("preparedBlocks"));
                assertEquals("旧回调不能清除新解析的在途状态", 1, f.history.pending());
                assertEquals(1, parser.queued());
                parser.runNext(); f.commit();
                assertEquals(0, f.history.pending()); assertEquals(0, parser.queued());
                if (replacement.isEmpty()) {
                    // Markwon 会保留空文档块；撤回应检查可见正文清空，而不是内部块数。
                    assertTrue("撤回后不能保留原正文或迟到的追加内容", texts(f.history).stream()
                            .allMatch(text -> text.length() == 0));
                } else {
                    assertEquals(1, f.history.blocks());
                    String rendered = replacement.replace("**", "");
                    assertTrue(texts(f.history).stream().anyMatch(text -> text.getText().toString().equals(rendered)));
                }
                assertEquals(0, f.history.metrics().getLong("parseErrors"));
            }
        }
    }

    @Test public void replacingAndRevertingSourceStillRejectsThePreviousGeneration() throws Exception {
        try (ControlledParser parser = new ControlledParser(); Fixture f = new Fixture(parser)) {
            String reverted = "Reverted **answer**.";
            f.source(reverted); parser.runNext();
            f.source("Temporary replacement."); f.source(reverted);
            f.commit();
            assertEquals("即使最新正文与旧解析相同，也不能跨生命周期提交", 0, f.history.blocks());
            assertEquals(0, f.history.metrics().getLong("preparedBlocks"));
            assertEquals(1, f.history.pending()); assertEquals(2, parser.queued());
            assertEquals("非前缀替换必须取消排队的旧解析", 1, parser.cancelled());
            parser.runNext(); f.commit();
            assertEquals(0, f.history.blocks()); assertEquals(1, f.history.pending());
            parser.runNext(); f.commit();
            assertEquals(0, f.history.pending()); assertEquals(0, parser.queued());
            assertTrue(texts(f.history).stream().anyMatch(text -> text.getText().toString().equals("Reverted answer.")));
            assertEquals(0, f.history.metrics().getLong("parseErrors"));
        }
    }

    @Test public void removedSegmentsAndRebuiltKeysRejectLateParses() throws Exception {
        try (ControlledParser parser = new ControlledParser(true); Fixture f = new Fixture(parser)) {
            f.source("Removed **answer**.");
            f.history.begin(); f.history.end();
            parser.runNext(); f.commit();
            assertEquals("移除后完成的解析不能重新挂回", 0, f.history.blocks());
            assertEquals(0, f.history.pending()); assertEquals(0, f.history.metrics().getLong("preparedBlocks"));
            f.source("Rebuilt **answer**.");
            f.history.begin(); f.history.end();
            f.source("Rebuilt **answer**.");
            parser.runNext(); f.commit();
            assertEquals("相同 key 和正文也不能复活旧 Segment", 0, f.history.blocks());
            assertEquals(0, f.history.metrics().getLong("preparedBlocks"));
            assertEquals(1, f.history.pending()); assertEquals(1, parser.queued());
            parser.runNext(); f.commit();
            assertTrue(texts(f.history).stream().anyMatch(text -> text.getText().toString().equals("Rebuilt answer.")));
            assertEquals(1, f.history.blocks()); assertEquals(0, f.history.pending());
            assertEquals(2, parser.cancellationRequests); assertEquals(0, f.history.metrics().getLong("parseErrors"));
        }
    }

    @Test public void disposedHistoryRejectsResultsPostedAfterDisposalAndLeavesInjectedParserOwnedByCaller() throws Exception {
        try (ControlledParser parser = new ControlledParser(true); Fixture f = new Fixture(parser)) {
            String original = "Visible **answer**.";
            f.source(original); parser.runNext(); f.commit();
            long prepared = f.history.metrics().getLong("preparedBlocks");
            f.source(original + "\n\nDisposed tail."); f.history.dispose();
            assertFalse("注入的执行器仍由调用方拥有", parser.isShutdown());
            assertEquals(1, parser.cancellationRequests);
            parser.runNext(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertNull(f.history.getAdapter()); assertEquals(0, f.history.pending()); assertEquals(0, f.history.blocks());
            assertEquals("dispose 之后投递的结果也不能提交", prepared, f.history.metrics().getLong("preparedBlocks"));
            assertEquals(0, parser.queued()); assertEquals(0, f.history.metrics().getLong("parseErrors"));
        }
    }

    @Test public void newerSourcesWinAndDisposedOrRemovedParsesCannotAttach() throws Exception {
        try (Fixture f = new Fixture()) {
            f.source("Outdated paragraph.\n\n".repeat(1000));
            f.source("Latest **answer**."); f.ready();
            assertEquals(1, f.history.blocks());
            assertTrue(texts(f.history).stream().anyMatch(t -> t.getText().toString().contains("Latest answer")));
            f.source("Removed paragraph.\n\n".repeat(1000));
            f.history.begin(); f.history.end(); f.ready(); assertEquals(0, f.history.blocks());
            f.source("Disposed paragraph.\n\n".repeat(1000)); f.history.dispose();
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertNull(f.history.getAdapter()); assertEquals(0, f.history.pending());
        }
    }

    private static void oversizedFooter(Fixture f, int height) throws Exception {
        f.history.begin();
        f.history.markdown("answer", "Earlier paragraph.\n\n".repeat(80));
        f.history.chrome("turn/footer", true, children -> children.use("content", height, () -> {
            View content = new View(f.controller.get());
            content.setLayoutParams(new android.widget.LinearLayout.LayoutParams(-1, height));
            return content;
        }));
        f.history.end(); f.ready();
    }

    static void assertAtBottom(NativeMarkwonHistory history) {
        androidx.recyclerview.widget.LinearLayoutManager manager = (androidx.recyclerview.widget.LinearLayoutManager) history.getLayoutManager();
        View tail = manager.findViewByPosition(history.blocks() - 1);
        assertNotNull("最后一项必须已显示", tail);
        assertEquals("应对齐末项底边，而不是末项顶部", history.getHeight() - history.getPaddingBottom(), manager.getDecoratedBottom(tail));
        assertFalse("底部不能还有未显示的内容", history.canScrollVertically(1));
    }

    @Test public void followingOversizedFooterStaysAtBottomAcrossLayoutsAndContentChanges() throws Exception {
        try (Fixture f = new Fixture()) {
            oversizedFooter(f, 2400);
            f.history.scrollBy(0, 100000);
            assertTrue(f.state.following); assertAtBottom(f.history);
            for (int i = 0; i < 4; i++) { f.history.requestLayout(); f.frame(); assertAtBottom(f.history); }
            oversizedFooter(f, 3200); assertAtBottom(f.history);
            oversizedFooter(f, 1200); assertAtBottom(f.history);
        }
    }

    @Test public void latestAlignsTheBottomOfAnOversizedFooter() throws Exception {
        try (Fixture f = new Fixture()) {
            oversizedFooter(f, 2400);
            f.history.scrollToPosition(f.history.blocks() - 1); f.frame();
            f.history.scrollBy(0, 400);
            assertFalse(f.state.following);
            f.history.latest(); f.ready();
            assertTrue(f.state.following); assertAtBottom(f.history);
            f.frame(); assertAtBottom(f.history);
        }
    }

    @Test public void latestFromFiftyThousandPixelsAboveTheMountedFooterBottomKeepsFollowing() throws Exception {
        try (Fixture f = new Fixture()) {
            oversizedFooter(f, 60000);
            assertTrue(f.history.probePosition(f.history.blocks() - 1)); f.ready();
            androidx.recyclerview.widget.LinearLayoutManager manager = (androidx.recyclerview.widget.LinearLayoutManager) f.history.getLayoutManager();
            View tail = manager.findViewByPosition(f.history.blocks() - 1); assertNotNull(tail);
            int bottom = f.history.getHeight() - f.history.getPaddingBottom();
            f.history.scrollBy(0, manager.getDecoratedBottom(tail) - bottom - 50000);
            assertEquals(50000, manager.getDecoratedBottom(tail) - bottom);
            assertFalse(f.state.following); assertEquals(RecyclerView.SCROLL_STATE_IDLE, f.history.getScrollState());
            f.history.latest(); f.ready(); assertAtBottom(f.history);
            oversizedFooter(f, 62000); assertTrue(f.state.following); assertAtBottom(f.history);
        }
    }

    @Test public void latestAtTheCurrentBottomCompletesWithoutAScrollStateTransition() throws Exception {
        try (Fixture f = new Fixture()) {
            oversizedFooter(f, 2400); assertAtBottom(f.history);
            View tail = f.history.getLayoutManager().findViewByPosition(f.history.blocks() - 1);
            f.history.preservePosition(tail); f.ready();
            assertFalse(f.state.following); assertAtBottom(f.history);
            List<Integer> transitions = new ArrayList<>();
            f.history.addOnScrollListener(new RecyclerView.OnScrollListener() {
                @Override public void onScrollStateChanged(RecyclerView view, int value) { transitions.add(value); }
            });
            f.history.latest(); f.ready();
            assertTrue(f.state.following); assertAtBottom(f.history);
            assertTrue("零距离定位不应依赖滚动状态转换", transitions.isEmpty());
            oversizedFooter(f, 3600); assertTrue(f.state.following); assertAtBottom(f.history);
        }
    }

    @Test public void touchingHistoryInterruptsLatestAndKeepsTheReadingAnchorWithoutDragging() throws Exception {
        try (Fixture f = new Fixture()) {
            oversizedFooter(f, 2400);
            assertTrue(f.history.probePosition(0)); f.ready();
            List<Boolean> following = new ArrayList<>(); f.history.onFollowing(following::add);
            boolean[] interrupted = {false};
            f.history.addOnScrollListener(new RecyclerView.OnScrollListener() {
                @Override public void onScrollStateChanged(RecyclerView view, int value) {
                    if (value != RecyclerView.SCROLL_STATE_SETTLING || interrupted[0]) return;
                    interrupted[0] = true;
                    new android.os.Handler(Looper.getMainLooper()).post(() -> {
                        assertTrue(f.history.canScrollVertically(1));
                        android.view.MotionEvent down = android.view.MotionEvent.obtain(0, 0, android.view.MotionEvent.ACTION_DOWN, 100, 100, 0);
                        try { f.history.onInterceptTouchEvent(down); } finally { down.recycle(); }
                        f.history.stopScroll();
                    });
                }
            });
            f.history.latest(); f.ready();
            assertTrue("测试必须在实际平滑滚动开始后轻触中断", interrupted[0]);
            assertFalse("轻触中断后必须恢复暂停跟随", f.state.following);
            assertEquals(Boolean.FALSE, following.get(following.size() - 1));
            View first = f.history.getChildAt(0); int top = first.getTop();
            oversizedFooter(f, 3600);
            assertFalse(f.state.following); assertSame(first, f.history.getChildAt(0)); assertEquals(top, first.getTop());
            assertTrue(f.history.canScrollVertically(1));
        }
    }

    @Test public void shrinkingContentResumesFollowingWhenTheOrdinaryAnchorIsClampedToBottom() throws Exception {
        try (Fixture f = new Fixture()) {
            oversizedFooter(f, 2400); f.history.scrollBy(0, -200); assertFalse(f.state.following);
            List<Boolean> following = new ArrayList<>(); f.history.onFollowing(following::add);
            oversizedFooter(f, 1200); assertAtBottom(f.history);
            assertTrue("普通阅读位置被截断到底部后应恢复跟随", f.state.following);
            assertEquals(Boolean.TRUE, following.get(following.size() - 1));
            oversizedFooter(f, 3200); assertAtBottom(f.history); assertTrue(f.state.following);
        }
    }

    @Test public void shrinkingContentDoesNotResumeAnExplicitDisclosureAnchorAtBottom() throws Exception {
        try (Fixture f = new Fixture()) {
            oversizedFooter(f, 2400);
            View tail = f.history.getLayoutManager().findViewByPosition(f.history.blocks() - 1);
            f.history.preservePosition(tail); f.ready(); assertFalse(f.state.following);
            oversizedFooter(f, 1200); assertAtBottom(f.history);
            assertFalse("手动展开内容的锚点应继续暂停跟随", f.state.following);
            oversizedFooter(f, 3200); assertFalse(f.state.following); assertTrue(f.history.canScrollVertically(1));
        }
    }

    @Test public void prependedBlocksKeepTheSameReadingAnchorUntilLatestIsRequested() throws Exception {
        try (Fixture f = new Fixture()) {
            StringBuilder source = new StringBuilder();
            for (int i = 0; i < 80; i++) source.append("Paragraph ").append(i).append(".\n\n");
            f.source(source.toString()); f.ready(); f.history.scrollToPosition(30); f.frame();
            View first = f.history.getChildAt(0);
            f.history.preservePosition(first);
            String text = ((TextView) first).getText().toString(); int top = first.getTop();
            f.history.begin(); f.history.markdown("prefix", "An earlier page.\n\nMore earlier content.");
            f.history.markdown("answer", source.toString()); f.history.end(); f.ready();
            assertFalse(f.state.following);
            assertEquals(text, ((TextView) f.history.getChildAt(0)).getText().toString());
            assertEquals(top, f.history.getChildAt(0).getTop());
            f.history.latest(); assertTrue(f.state.following);
        }
    }

    @SuppressWarnings({"rawtypes", "unchecked"})
    @Test public void nativeHoldersReuseUserAndFooterWidgetsButKeepExpansionSelectionAndCopyScopedToTheirOwner() throws Exception {
        try (Fixture f = new Fixture()) {
            NativeUi ui = new NativeUi(f.controller.get(), false);
            java.util.concurrent.atomic.AtomicInteger userCreates = new java.util.concurrent.atomic.AtomicInteger(), footerCreates = new java.util.concurrent.atomic.AtomicInteger();
            f.history.begin();
            for (String owner : List.of("first", "second")) {
                String source = (owner + " prompt\n").repeat(18);
                f.history.chrome(owner + "/heading", true, children -> {
                    NativeUserRow user = (NativeUserRow) children.use("user", "user", () -> {
                        userCreates.incrementAndGet(); return new NativeUserRow(ui, null, source, 1000, null, s -> {});
                    });
                    user.bind(null, source, 1000, java.util.Collections.emptyList());
                });
                f.history.chrome(owner + "/footer", true, children -> {
                    NativeMessageFooter footer = (NativeMessageFooter) children.use("footer", "footer", () -> {
                        footerCreates.incrementAndGet(); return new NativeMessageFooter(ui, false, null, owner, 1000);
                    });
                    footer.bindText(owner); footer.bindTimestamp(owner.equals("first") ? 1000 : 2000);
                });
            }
            f.history.end(); f.ready();
            List<? extends RecyclerView.Adapter<?>> adapters = ((ConcatAdapter) f.history.getAdapter()).getAdapters();
            RecyclerView.Adapter first = adapters.get(0), firstFooter = adapters.get(1), second = adapters.get(2), secondFooter = adapters.get(3);
            assertEquals(first.getItemViewType(0), second.getItemViewType(0));
            assertNotEquals(first.getItemViewType(0), firstFooter.getItemViewType(0));
            int usersBefore = userCreates.get();
            RecyclerView.ViewHolder holder = first.createViewHolder(f.history, first.getItemViewType(0)); first.bindViewHolder(holder, 0); layout(holder.itemView);
            NativeUserRow original = (NativeUserRow) ((ViewGroup) holder.itemView).getChildAt(0);
            original.message.restoreExpanded(true);
            TextView selected = texts(original.message.content).get(0); Selection.setSelection((Spannable) selected.getText(), 1, 5);
            first.onViewRecycled(holder); second.bindViewHolder(holder, 0); layout(holder.itemView);
            assertSame(original, ((ViewGroup) holder.itemView).getChildAt(0)); assertEquals(usersBefore + 1, userCreates.get());
            assertFalse("A different message must not inherit expansion", original.message.content.expanded);
            assertEquals("second prompt\n".repeat(18).stripTrailing(), texts(original.message.content).get(0).getText().toString());
            assertEquals(-1, texts(original.message.content).get(0).getSelectionStart());
            second.onViewRecycled(holder); first.bindViewHolder(holder, 0); layout(holder.itemView);
            assertTrue("Returning restores this message's own expansion", original.message.content.expanded);
            assertEquals(usersBefore + 1, userCreates.get());

            int footersBefore = footerCreates.get();
            RecyclerView.ViewHolder footerHolder = firstFooter.createViewHolder(f.history, firstFooter.getItemViewType(0)); firstFooter.bindViewHolder(footerHolder, 0);
            NativeMessageFooter footer = (NativeMessageFooter) ((ViewGroup) footerHolder.itemView).getChildAt(0);
            footer.copy.performClick(); firstFooter.onViewRecycled(footerHolder); secondFooter.bindViewHolder(footerHolder, 0);
            assertSame(footer, ((ViewGroup) footerHolder.itemView).getChildAt(0)); assertEquals(footersBefore + 1, footerCreates.get());
            assertEquals("Copy message", footer.copy.getContentDescription().toString());
            footer.copy.performClick();
            android.content.ClipboardManager clipboard = (android.content.ClipboardManager) f.controller.get().getSystemService(android.content.Context.CLIPBOARD_SERVICE);
            assertEquals("second", clipboard.getPrimaryClip().getItemAt(0).getText().toString());
        }
    }

    @Test public void foldedTurnSummaryDoesNotDeepCopyToolPartsButOpeningAlwaysUsesTheLatestParts() throws Exception {
        try (Fixture f = new Fixture()) {
            class CountedPart extends org.json.JSONObject {
                int keyWalks;
                @Override public java.util.Iterator<String> keys() { keyWalks++; return super.keys(); }
            }
            CountedPart tool = new CountedPart();
            tool.put("id", "tool").put("role", "assistant").put("kind", "tool_use").put("name", "read_file")
                    .put("tool", new org.json.JSONObject("{kind:'read',path:'first.md'}"));
            org.json.JSONArray parts = new org.json.JSONArray().put(tool)
                    .put(new org.json.JSONObject("{role:'assistant',kind:'text',phase:'final_answer',text:'Answer'}"));
            org.json.JSONObject turn = new org.json.JSONObject("{status:'completed',backend:'codex',started_at:1000,finished_at:2000}");
            NativeActivityList.State state = new NativeActivityList.State();
            NativeTurn response = new NativeTurn(new NativeUi(f.controller.get(), false), parts, 0, 2, turn, false, state, s -> {}, null, false);
            assertEquals("A folded summary must not snapshot any tool JSON", 0, tool.keyWalks);
            tool.getJSONObject("tool").put("path", "updated.md"); response.bind(parts, 0, 2, turn);
            assertEquals(0, tool.keyWalks);
            ((View) response.activity.summaryLabel.getParent()).performClick();
            assertTrue(state.open);
            assertTrue(texts(response.activity).stream().anyMatch(t -> t.getText().toString().contains("updated.md")));
            tool.getJSONObject("tool").put("path", "newest.md"); response.bind(parts, 0, 2, turn);
            assertTrue("Expanded documents retain mutation detection", tool.keyWalks > 0);
            assertTrue(texts(response.activity).stream().anyMatch(t -> t.getText().toString().contains("newest.md")));
        }
    }

    @Test public void toolSummaryWidgetsAreReusedAcrossTurnsWithoutSharingDisclosureStateOrOldParts() throws Exception {
        try (Fixture f = new Fixture()) {
            org.json.JSONArray first = new org.json.JSONArray("[{role:'assistant',kind:'tool_use',name:'read_file',tool:{kind:'read',path:'first.md'}}]");
            org.json.JSONArray second = new org.json.JSONArray("[{role:'assistant',kind:'tool_use',name:'read_file',tool:{kind:'read',path:'second.md'}}]");
            org.json.JSONObject turn = new org.json.JSONObject("{status:'completed',backend:'codex',started_at:1000,finished_at:2000}");
            NativeActivityList.State a = new NativeActivityList.State(), b = new NativeActivityList.State();
            NativeTurn response = new NativeTurn(new NativeUi(f.controller.get(), false), first, 0, 1, turn, false, a, s -> {}, null, false);
            NativeActivityList original = response.activity;
            View heading = (View) original.summaryLabel.getParent(); heading.performClick(); assertTrue(a.open);
            assertTrue(texts(original).stream().anyMatch(t -> t.getText().toString().contains("first.md")));
            response.rebindForTurn(b, null); response.bind(second, 0, 1, turn);
            assertSame(original, response.activity); assertSame(heading, original.summaryLabel.getParent());
            assertFalse("The next turn starts with its own folded state", b.open);
            assertFalse(texts(original).stream().anyMatch(t -> t.getText().toString().contains("first.md")));
            heading.performClick(); assertTrue(b.open);
            assertTrue(texts(original).stream().anyMatch(t -> t.getText().toString().contains("second.md")));
            heading.performClick(); assertFalse(b.open);
            response.rebindForTurn(a, null); response.bind(first, 0, 1, turn);
            assertTrue("The first turn keeps its previously opened state", a.open);
            assertSame(original, response.activity); assertSame(heading, original.summaryLabel.getParent());
            assertTrue(texts(original).stream().anyMatch(t -> t.getText().toString().contains("first.md")));
            assertFalse(texts(original).stream().anyMatch(t -> t.getText().toString().contains("second.md")));
        }
    }

    @Test public void multiThreadParserAssignsUniqueBlockIdsAndHandlesRejectionAndMidBatchDispose() throws Exception {
        java.util.concurrent.ExecutorService pool = java.util.concurrent.Executors.newFixedThreadPool(4);
        try (Fixture f = new Fixture(pool)) {
            f.history.begin();
            for (int i = 0; i < 8; i++) {
                f.history.markdown("seg-" + i, "Paragraph " + i + " A\n\nParagraph " + i + " B\n\nParagraph " + i + " C");
            }
            f.history.end();
            f.ready();
            assertEquals(24, f.history.blocks());
            java.util.Set<Long> ids = new java.util.HashSet<>();
            ConcatAdapter concat = (ConcatAdapter) f.history.getAdapter();
            for (RecyclerView.Adapter<?> adapter : concat.getAdapters()) {
                for (int i = 0; i < adapter.getItemCount(); i++) {
                    long id = adapter.getItemId(i);
                    assertTrue("并发解析必须生成唯一块 ID: " + id, ids.add(id));
                }
            }
            assertEquals(24, ids.size());
        } finally {
            pool.shutdownNow();
        }

        // 已关闭的外部执行器拒绝提交时，不能残留 pending 状态。
        try (ControlledParser parser = new ControlledParser(); Fixture f = new Fixture(parser)) {
            parser.shutdown();
            f.history.begin();
            boolean rejected = false;
            try {
                f.history.markdown("rejected", "will fail");
            } catch (RejectedExecutionException expected) {
                rejected = true;
            }
            assertTrue(rejected);
            f.history.end();
            assertEquals(0, f.history.pending());
        }

        // begin() 与 end() 之间 dispose() 也必须取消尚未提交到 current 的 next 分段任务。
        try (ControlledParser parser = new ControlledParser(); Fixture f = new Fixture(parser)) {
            f.history.begin();
            f.history.markdown("in-flight-next", "pending before end");
            assertEquals(1, parser.submitted());
            f.history.dispose();
            assertEquals(1, parser.cancelled());
        }
    }
}
