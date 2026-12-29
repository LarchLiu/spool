package com.cloudgeek.spool.android;

import android.text.Layout;
import android.text.Spanned;
import android.view.LayoutInflater;
import android.view.View;
import android.view.ViewGroup;
import android.widget.LinearLayout;
import android.widget.TextView;
import androidx.recyclerview.widget.ConcatAdapter;
import androidx.recyclerview.widget.LinearLayoutManager;
import androidx.recyclerview.widget.LinearSmoothScroller;
import androidx.recyclerview.widget.RecyclerView;
import androidx.recyclerview.widget.DiffUtil;
import androidx.core.text.PrecomputedTextCompat;
import androidx.core.widget.TextViewCompat;
import io.noties.markwon.AbstractMarkwonPlugin;
import io.noties.markwon.Markwon;
import io.noties.markwon.MarkwonConfiguration;
import io.noties.markwon.core.MarkwonTheme;
import io.noties.markwon.ext.strikethrough.StrikethroughPlugin;
import io.noties.markwon.ext.tables.TablePlugin;
import io.noties.markwon.ext.tasklist.TaskListPlugin;
import io.noties.markwon.recycler.MarkwonAdapter;
import io.noties.markwon.recycler.SimpleEntry;
import java.util.ArrayList;
import java.util.Collections;
import java.util.IdentityHashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.ArrayDeque;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.RejectedExecutionException;
import java.util.concurrent.atomic.AtomicLong;
import java.util.concurrent.Future;
import java.util.function.Consumer;
import org.commonmark.node.Node;
import org.commonmark.node.FencedCodeBlock;
import org.commonmark.node.IndentedCodeBlock;
import org.json.JSONObject;

/** Chat history with the official Markwon block adapter inside one native RecyclerView. */
// 仅由聊天流程程序化创建，必须传入 NativeUi、历史状态与打开链接回调，不供 XML 膨胀。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeMarkwonHistory extends RecyclerView {
    private final NativeUi ui;
    private final NativeChatPresentation presentation;
    private final Map<TextView, TypographyRow> typographyRows = new IdentityHashMap<>();
    private long typographyPrecomputes, rejectedPrecomputes;

    private static final class TypographyRow {
        final Segment segment;
        final Node node;
        final Spanned raw;
        long generation;
        long applied = -1;
        volatile NativeTypographyRuntime.Measurement requested;
        NativeTypographyRuntime.Measurement cached;
        Future<?> precomputing;
        TypographyRow(Segment segment, Node node, Spanned raw) {
            this.segment = segment; this.node = node; this.raw = raw; generation = segment.generation;
        }
    }
    private static final class ChatTextHolder extends SimpleEntry.Holder {
        final TextView text;
        ChatTextHolder(View root, TextView text) { super(android.R.id.text1, root); this.text = text; }
    }
    private static TextView holderText(SimpleEntry.Holder holder) {
        return holder instanceof ChatTextHolder ? ((ChatTextHolder) holder).text : (TextView) holder.itemView;
    }
    private final NativeHistoryScroll.State state;
    private final LinearLayoutManager layout;
    private final ConcatAdapter adapters;
    private final Markwon markwon;
    private final Consumer<String> open;
    private final android.os.Handler main = new android.os.Handler(android.os.Looper.getMainLooper());
    private final PrecomputedTextCompat.Params textMetrics;
    private final ExecutorService parser;
    private final boolean ownsParser;
    private Map<String, Segment> current = new LinkedHashMap<>(), next;
    private Consumer<Boolean> following = value -> {};
    private boolean disposed, updating, restoring, movingToLatest, explicitScroll;
    private java.lang.ref.WeakReference<View> disclosureHeading;
    private int disclosureTop;
    private final List<RecyclerView.Adapter<?>> adapterOrder = new ArrayList<>();
    private final Map<RecyclerView.Adapter<?>, Segment> owners = new IdentityHashMap<>();
    private final Map<View, RowAnchor> rowAnchors = new java.util.WeakHashMap<>();
    private int rowCount;
    private final AtomicLong nextBlockId = new AtomicLong();
    private long reusedBlocks, reconciledSegments, scrollingLayouts;
    private long creates, binds, markdownBinds, chromeBinds, recycles, bindNanos, maxBindNanos, parseNanos, parseErrors;
    private long chromeNanos, markdownNanos, chromeReuses, chromeTransfers;
    boolean reuseActivityRows = true;
    long activityInflations;
    private long prepareNanos, preparedBlocks, precomputedBlocks, precomputeSkips, precomputeFailures, precomputeFallbacks;
    private static final int CHROME_HEADING = 0x10000000, CHROME_FOOTER = 0x10000001,
            CHROME_OTHER = 0x10000002, CHROME_ACTIVITY = 0x10000003;

    private final class Segment {
        final String key;
        final RecyclerView.Adapter<?> adapter;
        // 最新正文与生命周期分开；纯追加只合并目标值，不取消正在解析的合法前缀。
        String source;
        NativeIUIContext intelligentUI;
        Future<?> parsing;
        TextEntry textEntry;
        boolean pending;
        long generation;
        int position;
        List<NativeMarkdownBlocks.Block> blocks = Collections.emptyList();
        Segment(String key, RecyclerView.Adapter<?> adapter) { this.key = key; this.adapter = adapter; }
        void cancel() {
            generation++; if (parsing != null) parsing.cancel(true); parsing = null; pending = false;
            for (TypographyRow row : typographyRows.values()) if (row.segment == this) {
                cancelTypographyRow(row); row.generation = generation; row.cached = null;
            }
        }
    }

    /** Bound row identity avoids walking ConcatAdapter's segments on every scroll frame. */
    private final class RowAnchor {
        final Segment segment;
        final Node node;
        RowAnchor(Segment segment, Node node) { this.segment = segment; this.node = node; }
        int item() { return node == null ? 0 : segment.textEntry.positions.getOrDefault(node, -1); }
        long id() { return node == null ? 0 : segment.textEntry.ids.getOrDefault(node, -1L); }
        boolean current() { return segment != null && current.get(segment.key) == segment; }
    }

    private final class TextEntry extends SimpleEntry {
        Map<Node, Spanned> prepared = new IdentityHashMap<>();
        Map<Node, Long> ids = new IdentityHashMap<>();
        Map<Node, Integer> positions = new IdentityHashMap<>();
        Segment segment;
        TextEntry() { super(R.layout.markwon_block, 0); }
        @Override public long id(Node node) { return ids.get(node); }
        @Override public SimpleEntry.Holder createHolder(LayoutInflater inflater, ViewGroup parent) {
            SimpleEntry.Holder holder = super.createHolder(inflater, parent);
            TextView text = (TextView) holder.itemView;
            configureText(text);
            creates++;
            if (presentation == null) return holder;
            text.setId(android.R.id.text1);
            NativeChatPresentation.ReadingBox row = new NativeChatPresentation.ReadingBox(presentation, text, false);
            row.setLayoutParams(new RecyclerView.LayoutParams(-1, -2));
            return new ChatTextHolder(row, text);
        }
        @Override public void bindHolder(Markwon renderer, SimpleEntry.Holder holder, Node node) {
            long started = System.nanoTime();
            rowAnchors.put(holder.itemView, new RowAnchor(segment, node));
            Spanned text = prepared.get(node);
            if (presentation == null) {
                if (text == null) super.bindHolder(renderer, holder, node);
                else renderer.setParsedMarkdown(holderText(holder), text);
            } else {
                TextView view = holderText(holder);
                // 偏好更新保留每个块的原始语义 spans，不重新渲染或解析业务内容。
                if (text == null) throw new IllegalStateException("缺少已准备的聊天块");
                TypographyRow row = new TypographyRow(segment, node, text);
                cancelTypographyRow(typographyRows.put(view, row));
                if (view instanceof NativeMarkwonTextView)
                    ((NativeMarkwonTextView) view).bindInteraction(() -> cancelTypographyRow(row));
                NativeChatPresentation.ReadingBox box = (NativeChatPresentation.ReadingBox) holder.itemView;
                box.reading = !(node instanceof org.commonmark.node.Heading) && !containsWide(node);
                presentation.text(view, "text.body", true, target -> applyTypographyRow(target, row),
                        target -> precomputeTypographyRow(target, row));
            }
            long elapsed = System.nanoTime() - started;
            markdownBinds++; markdownNanos += elapsed; bound(elapsed);
        }
        @Override public void onViewRecycled(SimpleEntry.Holder holder) {
            // Release TextView watchers from the cached document before this holder changes blocks.
            TextView text = holderText(holder);
            rowAnchors.remove(holder.itemView); cancelTypographyRow(typographyRows.remove(text));
            if (text instanceof NativeMarkwonTextView) ((NativeMarkwonTextView) text).bindInteraction(null);
            if (presentation != null) presentation.unbindText(text);
            text.setText(""); recycles++;
            super.onViewRecycled(holder);
        }
        @Override public void clear() {
            super.clear(); prepared = new IdentityHashMap<>(); ids = new IdentityHashMap<>();
            positions = new IdentityHashMap<>();
        }
    }

    private static final class CodeHolder extends MarkwonAdapter.Holder {
        final NativeCodeBlock code;
        CodeHolder(View view, NativeCodeBlock code) { super(view); this.code = code; }
    }
    private final class CodeEntry extends MarkwonAdapter.Entry<Node, CodeHolder> {
        final TextEntry textEntry;
        CodeEntry(TextEntry textEntry) { this.textEntry = textEntry; }
        @Override public long id(Node node) { return textEntry.ids.get(node); }
        @Override public CodeHolder createHolder(LayoutInflater inflater, ViewGroup parent) {
            // Use the same code widget as file Markdown previews, with a row-local origin.
            ChromeRow row = new ChromeRow(ui);
            row.setLayoutParams(new RecyclerView.LayoutParams(-1, -2));
            row.setPadding(0, ui.dp(4), 0, ui.dp(8));
            NativeCodeBlock code = new NativeCodeBlock(ui, ui.text, 14);
            row.addView(code, new LinearLayout.LayoutParams(-1, -2)); creates++;
            return new CodeHolder(row, code);
        }
        @Override public void bindHolder(Markwon renderer, CodeHolder holder, Node node) {
            long started = System.nanoTime();
            rowAnchors.put(holder.itemView, new RowAnchor(textEntry.segment, node));
            Segment segment = textEntry.segment;
            int position = textEntry.positions.getOrDefault(node, -1);
            NativeMarkdownBlocks.Block block = position < 0 ? null : segment.blocks.get(position);
            NativeIUIContext context = segment.intelligentUI;
            String fence = block == null ? "invalid" : block.iuiFence;
            boolean complete = context != null && (fence.equals("newline") || fence.equals("eof") && context.allowEOFClose);
            holder.code.bindIntelligentUI(block != null && block.iuiIndex >= 0 && !fence.equals("invalid") && context != null && (complete || context.streaming) ? context : null,
                    block == null ? "" : NativeIUIContext.blockId(node, block.iuiIndex), !complete, block == null ? null : block.iuiMeasurement);
            holder.code.bind(node instanceof FencedCodeBlock ? ((FencedCodeBlock) node).getInfo() : "", codeLiteral(node));
            long elapsed = System.nanoTime() - started;
            markdownBinds++; markdownNanos += elapsed; bound(elapsed);
        }
        @Override public void onViewRecycled(CodeHolder holder) {
            // This widget owns its text buffer; unlike Markwon's shared prepared text it
            // cannot retain a holder through a document cache. Keep the bounded pool's
            // layout/tokens until the next bind, which replaces changed source/language.
            rowAnchors.remove(holder.itemView); holder.code.releaseInteractive();
            // Legacy intrinsic paragraph rounding depends on a fresh layout (also below).
            if (android.os.Build.VERSION.SDK_INT < 28) holder.code.bind("", "");
            clearSelection(holder.itemView); holder.code.resetFeedback(); holder.code.scroll.scrollTo(0, 0); recycles++;
        }
    }
    private static boolean codeBlock(Node node) { return node instanceof FencedCodeBlock || node instanceof IndentedCodeBlock; }
    private static String codeLiteral(Node node) {
        return node instanceof FencedCodeBlock ? ((FencedCodeBlock) node).getLiteral() : ((IndentedCodeBlock) node).getLiteral();
    }

    // Keep a few detached table documents, rather than changing every cell's text when
    // scrolling back to a table. Both source and cell budgets bound the retained widgets.
    private final java.util.LinkedHashMap<NativeMarkdownBlocks.NativeBlock, View> nativeBlockCache = new java.util.LinkedHashMap<>();
    private int nativeCacheCells, nativeCacheChars;
    private long nativeBlockBinds, nativeBlockNanos, maxNativeBlockNanos, nativeBlockCacheHits;
    private static final int NATIVE_CACHE_BLOCKS = 16, NATIVE_CACHE_CELLS = 384, NATIVE_CACHE_CHARS = 65536;
    private NativeMarkdown.Preparation nativePreparation;
    private boolean nativePreparationPosted;
    private long nativePreparedBlocks;
    private final Runnable prepareNative = this::prepareNativeStep;
    private static final class NativeBlockHolder extends MarkwonAdapter.Holder {
        View content;
        NativeMarkdownBlocks.NativeBlock block;
        NativeBlockHolder(View row) { super(row); }
    }

    private void releaseNativeBlock(NativeBlockHolder holder) {
        if (holder.content == null) return;
        View content = holder.content;
        NativeMarkdownBlocks.NativeBlock block = holder.block;
        clearSelection(content); resetHorizontalScroll(content);
        ((ViewGroup) holder.itemView).removeView(content);
        holder.content = null; holder.block = null;
        cacheNativeBlock(block, content);
    }

    private void cacheNativeBlock(NativeMarkdownBlocks.NativeBlock block, View content) {
        if (disposed || block.cells > NATIVE_CACHE_CELLS || block.source.length() > NATIVE_CACHE_CHARS) return;
        View replaced = nativeBlockCache.put(block, content);
        if (replaced == null) { nativeCacheCells += block.cells; nativeCacheChars += block.source.length(); }
        while (nativeBlockCache.size() > NATIVE_CACHE_BLOCKS || nativeCacheCells > NATIVE_CACHE_CELLS || nativeCacheChars > NATIVE_CACHE_CHARS) {
            NativeMarkdownBlocks.NativeBlock oldest = nativeBlockCache.keySet().iterator().next();
            nativeBlockCache.remove(oldest); nativeCacheCells -= oldest.cells; nativeCacheChars -= oldest.source.length();
        }
    }

    private boolean mountedNativeBlock(NativeMarkdownBlocks.NativeBlock block) {
        for (RowAnchor anchor : rowAnchors.values()) if (anchor.node == block) return true;
        return false;
    }

    private void pruneNativeBlockCache() {
        Set<Node> live = Collections.newSetFromMap(new IdentityHashMap<>());
        for (Segment segment : current.values()) for (NativeMarkdownBlocks.Block block : segment.blocks)
            if (block.node instanceof NativeMarkdownBlocks.NativeBlock) live.add(block.node);
        java.util.Iterator<NativeMarkdownBlocks.NativeBlock> iterator = nativeBlockCache.keySet().iterator();
        while (iterator.hasNext()) {
            NativeMarkdownBlocks.NativeBlock block = iterator.next();
            if (!live.contains(block)) { nativeCacheCells -= block.cells; nativeCacheChars -= block.source.length(); iterator.remove(); }
        }
        if (nativePreparation != null && !live.contains(nativePreparation.block)) nativePreparation = null;
    }

    private void scheduleNativePreparation() {
        if (!disposed && !nativePreparationPosted) {
            nativePreparationPosted = true; main.postDelayed(prepareNative, 32);
        }
    }

    private void prepareNativeStep() {
        nativePreparationPosted = false;
        if (disposed || !isAttachedToWindow() || !isShown()) return;
        if (getScrollState() != SCROLL_STATE_IDLE || hasPendingAdapterUpdates() || pending() != 0) { scheduleNativePreparation(); return; }
        NativeMarkdownBlocks.NativeBlock candidate = null;
        int nearest = Integer.MAX_VALUE, first = layout.findFirstVisibleItemPosition();
        for (Segment segment : current.values()) for (int i = 0; i < segment.blocks.size(); i++) {
            Node node = segment.blocks.get(i).node;
            if (!(node instanceof NativeMarkdownBlocks.NativeBlock)) continue;
            NativeMarkdownBlocks.NativeBlock block = (NativeMarkdownBlocks.NativeBlock) node;
            if (!(block.content instanceof org.commonmark.ext.gfm.tables.TableBlock)
                    || nativeBlockCache.containsKey(block) || mountedNativeBlock(block)
                    || block.cells > NATIVE_CACHE_CELLS || block.source.length() > NATIVE_CACHE_CHARS) continue;
            if (nativePreparation != null && nativePreparation.block == block) { candidate = block; nearest = -1; continue; }
            if (nativeBlockCache.size() >= NATIVE_CACHE_BLOCKS || nativeCacheCells + block.cells > NATIVE_CACHE_CELLS
                    || nativeCacheChars + block.source.length() > NATIVE_CACHE_CHARS) continue;
            int distance = Math.abs(segment.position + i - first);
            if (distance < nearest) { nearest = distance; candidate = block; }
        }
        if (candidate == null) { nativePreparation = null; return; }
        if (nativePreparation == null || nativePreparation.block != candidate)
            nativePreparation = new NativeMarkdown.Preparation(ui, candidate, open);
        // A single cell is the largest non-interruptible unit. Yield before the next
        // frame, and pause the sequence as soon as scrolling or an update starts.
        long deadline = System.nanoTime() + 2_000_000;
        do {
            if (nativePreparation.step()) {
                cacheNativeBlock(candidate, nativePreparation.root); nativePreparation = null; nativePreparedBlocks++; break;
            }
        } while (System.nanoTime() < deadline);
        scheduleNativePreparation();
    }

    private final class NativeBlockEntry extends MarkwonAdapter.Entry<NativeMarkdownBlocks.NativeBlock, NativeBlockHolder> {
        final TextEntry textEntry;
        final Consumer<String> open;
        NativeBlockEntry(TextEntry textEntry, Consumer<String> open) { this.textEntry = textEntry; this.open = open; }
        @Override public long id(NativeMarkdownBlocks.NativeBlock node) { return textEntry.ids.get(node); }
        @Override public NativeBlockHolder createHolder(LayoutInflater inflater, ViewGroup parent) {
            ChromeRow row = new ChromeRow(ui);
            row.setLayoutParams(new RecyclerView.LayoutParams(-1, -2));
            row.setPadding(0, ui.dp(4), 0, ui.dp(8));
            creates++;
            return new NativeBlockHolder(row);
        }
        @Override public void bindHolder(Markwon renderer, NativeBlockHolder holder, NativeMarkdownBlocks.NativeBlock node) {
            long started = System.nanoTime();
            rowAnchors.put(holder.itemView, new RowAnchor(textEntry.segment, node));
            if (holder.block != node) {
                releaseNativeBlock(holder);
                holder.content = nativeBlockCache.remove(node);
                if (holder.content != null) {
                    nativeCacheCells -= node.cells; nativeCacheChars -= node.source.length(); nativeBlockCacheHits++;
                } else if (nativeBlockCache.size() >= NATIVE_CACHE_BLOCKS || nativeCacheCells + node.cells > NATIVE_CACHE_CELLS || nativeCacheChars + node.source.length() > NATIVE_CACHE_CHARS) {
                    if (!nativeBlockCache.isEmpty()) {
                        NativeMarkdownBlocks.NativeBlock oldest = nativeBlockCache.keySet().iterator().next();
                        holder.content = nativeBlockCache.remove(oldest);
                        nativeCacheCells -= oldest.cells; nativeCacheChars -= oldest.source.length();
                    }
                }
                if (holder.content == null && nativePreparation != null && nativePreparation.block == node) {
                    holder.content = nativePreparation.root; nativePreparation = null;
                }
                if (holder.content == null) holder.content = NativeMarkdown.chatAssistantBlock(ui, open);
                holder.block = node;
                ((ViewGroup) holder.itemView).addView(holder.content, new LinearLayout.LayoutParams(-1, -2));
            }
            NativeMarkdown.bindBlock(holder.content, node);
            long elapsed = System.nanoTime() - started;
            nativeBlockBinds++; nativeBlockNanos += elapsed; maxNativeBlockNanos = Math.max(maxNativeBlockNanos, elapsed);
            markdownBinds++; markdownNanos += elapsed; bound(elapsed);
        }
        @Override public void onViewRecycled(NativeBlockHolder holder) {
            rowAnchors.remove(holder.itemView); releaseNativeBlock(holder); recycles++;
        }
    }

    private static void resetHorizontalScroll(View view) {
        if (view instanceof android.widget.HorizontalScrollView) view.scrollTo(0, 0);
        if (view instanceof NativeCodeBlock) ((NativeCodeBlock) view).resetFeedback();
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++)
            resetHorizontalScroll(((ViewGroup) view).getChildAt(i));
    }

    private static boolean containsWide(Node node) {
        if (codeBlock(node) || node instanceof org.commonmark.ext.gfm.tables.TableBlock) return true;
        for (Node child = node.getFirstChild(); child != null; child = child.getNext()) if (containsWide(child)) return true;
        return false;
    }

    private void applyTypographyRow(TextView view, TypographyRow row) {
        cancelTypographyRow(row);
        view.setLineSpacing(0, 1); // 按文字范围设置行框，标题/代码不消费阅读行距。
        if (row.applied == presentation.runtime().revision()) return;
        int start = view.getSelectionStart(), end = view.getSelectionEnd();
        // 最终字体确定后保留 Markwon 设置回调，首帧就测量编号边距并安装行局部 TextViewSpan。
        markwon.setParsedMarkdown(view, presentation.richText(view, row.raw));
        if (start >= 0 && end >= 0 && start <= view.length() && end <= view.length())
            android.text.Selection.setSelection((android.text.Spannable) view.getText(), start, end);
        row.applied = presentation.runtime().revision();
    }

    private static int textWidth(TextView view) { return view.getWidth() - view.getCompoundPaddingLeft() - view.getCompoundPaddingRight(); }

    private void cancelTypographyRow(TypographyRow row) {
        if (row == null) return;
        if (row.requested != null) rejectedPrecomputes++;
        row.requested = null;
        if (row.precomputing != null) row.precomputing.cancel(true);
        row.precomputing = null;
    }

    private static boolean allowsPrecompute(TextView view) {
        return view instanceof NativeMarkwonTextView ? ((NativeMarkwonTextView) view).allowsPrecompute()
                : view.getSelectionStart() < 0 && view.getSelectionEnd() < 0;
    }

    private void precomputeTypographyRow(TextView view, TypographyRow row) {
        int width = textWidth(view);
        NativeTypographyRuntime runtime = presentation.runtime();
        if (disposed || typographyRows.get(view) != row || current.get(row.segment.key) != row.segment
                || row.generation != row.segment.generation || !view.isAttachedToWindow() || !allowsPrecompute(view)) {
            cancelTypographyRow(row); return;
        }
        if (width <= 0 || view.isLayoutRequested()) return;
        if (runtime.accepts(row.cached, view, width) || runtime.accepts(row.requested, view, width)) return;
        cancelTypographyRow(row);
        NativeTypographyRuntime.Measurement ticket = runtime.measurement(view, width);
        row.requested = ticket;
        // 最终字体、spans 与真实宽度确定后，再捕获参数和内容。
        PrecomputedTextCompat.Params actual = TextViewCompat.getTextMetricsParams(view);
        PrecomputedTextCompat.Params params = new PrecomputedTextCompat.Params.Builder(new android.text.TextPaint(actual.getTextPaint()))
                .setTextDirection(actual.getTextDirection()).setBreakStrategy(actual.getBreakStrategy())
                .setHyphenationFrequency(actual.getHyphenationFrequency()).build();
        try {
            row.precomputing = parser.submit(() -> {
                // 取消的排队任务不再度量旧文档，也不读取 worker 上的 View 状态。
                if (Thread.currentThread().isInterrupted() || row.requested != ticket) return;
                PrecomputedTextCompat computed;
                try {
                    // 预计算文本不复制 TextView 的 ChangeWatcher/选区 NoCopySpans。
                    computed = PrecomputedTextCompat.create(new android.text.SpannableStringBuilder(ticket.content), params);
                }
                catch (RuntimeException error) {
                    main.post(() -> { if (!disposed && typographyRows.get(view) == row && row.requested == ticket) {
                        row.cached = ticket; row.requested = null; row.precomputing = null; precomputeFailures++;
                    }}); return;
                }
                if (Thread.currentThread().isInterrupted() || row.requested != ticket) return;
                main.post(() -> {
                    if (disposed || typographyRows.get(view) != row || current.get(row.segment.key) != row.segment
                            || row.generation != row.segment.generation || !view.isAttachedToWindow() || !allowsPrecompute(view)
                            || row.requested != ticket || !runtime.accepts(ticket, view, textWidth(view))) {
                        if (row.requested == ticket) cancelTypographyRow(row);
                        return;
                    }
                    // 纯配色不失效度量 ticket，但排队期间捕获的背景色可能已过期。
                    NativeInlineCodeBackground.recolor(computed, presentation.snapshot().palette.soft);
                    try { TextViewCompat.setPrecomputedText(view, computed); }
                    catch (IllegalArgumentException changed) { cancelTypographyRow(row); return; }
                    row.cached = ticket; row.requested = null; row.precomputing = null; typographyPrecomputes++;
                });
            });
        } catch (RejectedExecutionException stopped) { row.requested = null; if (!disposed) throw stopped; }
    }

    private void configureText(TextView text) {
        // Selectable TextViews already have ArrowKeyMovementMethod, so Markwon
        // leaves it in place. Install link handling explicitly, as NativeMarkdown does.
        text.setMovementMethod(android.text.method.LinkMovementMethod.getInstance());
        text.addOnAttachStateChangeListener(new View.OnAttachStateChangeListener() {
            @Override public void onViewAttachedToWindow(View view) {}
            @Override public void onViewDetachedFromWindow(View view) { cancelTypographyRow(typographyRows.get(text)); }
        });
        text.setTextColor(ui.text); text.setLinkTextColor(ui.primary);
        text.setTextLocale(java.util.Locale.forLanguageTag(ui.locale));
        text.setTypeface(NativeTypefaces.weight(400));
        text.setLineSpacing(text.getTextSize() * .6f, 1);
        NativeUi.simpleBreakStrategy(text);
        text.setHyphenationFrequency(Layout.HYPHENATION_FREQUENCY_NONE);
    }

    /** Its document origin stays local when RecyclerView offsets the item during scrolling. */
    // 仅由历史适配器程序化创建，需 NativeUi 的窗口上下文，不供 XML 膨胀。
    @android.annotation.SuppressLint("ViewConstructor")
    static final class ChromeRow extends LinearLayout {
        ChromeRow(NativeUi ui) { super(ui.context); setOrientation(VERTICAL); }
    }

    private final class ChromeHolder extends RecyclerView.ViewHolder {
        final NativeKeyedViews children;
        ChromeAdapter owner;
        long revision;
        ChromeHolder(LinearLayout view) { super(view); children = new NativeKeyedViews(view); }
    }
    private final class ChromeAdapter extends RecyclerView.Adapter<ChromeHolder> {
        Consumer<NativeKeyedViews> render;
        Object signature;
        final int type;
        long revision;
        final Map<Integer, Boolean> expanded = new LinkedHashMap<>();
        ChromeAdapter(int type) { this.type = type; setHasStableIds(true); }
        @Override public int getItemCount() { return 1; }
        @Override public long getItemId(int position) { return 0; }
        @Override public int getItemViewType(int position) { return type; }
        @Override public ChromeHolder onCreateViewHolder(ViewGroup parent, int type) {
            LinearLayout column = new ChromeRow(ui);
            column.setLayoutParams(new RecyclerView.LayoutParams(-1, -2)); creates++;
            return new ChromeHolder(column);
        }
        @Override public void onBindViewHolder(ChromeHolder holder, int position) {
            rowAnchors.put(holder.itemView, new RowAnchor(owners.get(this), null));
            if (holder.owner == this && holder.revision == revision) { chromeReuses++; return; }
            long started = System.nanoTime();
            boolean transferred = holder.owner != this;
            if (transferred && holder.owner != null) holder.owner.rememberExpanded(holder);
            if (transferred) clearSelection(holder.itemView);
            holder.children.begin(); render.accept(holder.children); holder.children.end();
            if (transferred) {
                List<NativeUserRow> rows = new ArrayList<>(); userRows(holder.itemView, rows);
                for (int i = 0; i < rows.size(); i++) rows.get(i).message.restoreExpanded(expanded.getOrDefault(i, false));
                chromeTransfers++;
            }
            holder.owner = this; holder.revision = revision;
            long elapsed = System.nanoTime() - started;
            chromeBinds++; chromeNanos += elapsed; bound(elapsed);
        }
        @Override public void onViewRecycled(ChromeHolder holder) {
            rowAnchors.remove(holder.itemView);
            rememberExpanded(holder); clearSelection(holder.itemView); recycles++;
            // Detached children stop their own requests/timers. Keep this bounded holder's
            // widgets so the next footer/user binding can update them rather than inflate again.
        }
        private void rememberExpanded(ChromeHolder holder) {
            List<NativeUserRow> rows = new ArrayList<>(); userRows(holder.itemView, rows);
            expanded.clear();
            for (int i = 0; i < rows.size(); i++) expanded.put(i, rows.get(i).message.content.expanded);
        }
    }

    private static void userRows(View view, List<NativeUserRow> rows) {
        if (view instanceof NativeUserRow) { rows.add((NativeUserRow) view); return; }
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) userRows(((ViewGroup) view).getChildAt(i), rows);
    }
    @Override public void onVisibilityAggregated(boolean visible) {
        super.onVisibilityAggregated(visible);
        // 已 detach 的行收不到窗口或祖先的隐藏通知，随列表一起释放其控件外壳。
        if (!visible && rowAnchors != null) for (View row : rowAnchors.keySet()) {
            if (row instanceof ChromeRow && ((ChromeRow) row).getChildAt(0) instanceof NativeCodeBlock code)
                code.releaseParkedRenderer();
        }
    }

    private static void invalidateInteractive(View view, boolean onlyPending) {
        if (view instanceof NativeCodeBlock) ((NativeCodeBlock) view).invalidateInteractive(onlyPending);
        else if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) invalidateInteractive(((ViewGroup) view).getChildAt(i), onlyPending);
    }
    private static void clearSelection(View view) {
        if (view instanceof NativeMessageFooter) ((NativeMessageFooter) view).resetFeedback();
        if (view instanceof TextView && ((TextView) view).getText() instanceof android.text.Spannable)
            android.text.Selection.removeSelection((android.text.Spannable) ((TextView) view).getText());
        if (view.isFocused()) view.clearFocus();
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) clearSelection(((ViewGroup) view).getChildAt(i));
    }

    NativeMarkwonHistory(NativeUi ui, NativeHistoryScroll.State state, Consumer<String> open) {
        this(ui, state, open, Executors.newSingleThreadExecutor(), true);
    }

    // 注入的执行器由调用方管理，默认构造仍拥有并关闭自己的单线程解析器。
    NativeMarkwonHistory(NativeUi ui, NativeHistoryScroll.State state, Consumer<String> open, ExecutorService parser) {
        this(ui, state, open, parser, false);
    }

    private NativeMarkwonHistory(NativeUi ui, NativeHistoryScroll.State state, Consumer<String> open,
            ExecutorService parser, boolean ownsParser) {
        super(ui.context); this.ui = ui; this.presentation = ui.chatPresentation;
        this.state = state; this.parser = parser; this.ownsParser = ownsParser;
        layout = new LinearLayoutManager(ui.context);
        // Welcome and short conversations start at the top; restorePosition follows long histories.
        layout.setStackFromEnd(false); layout.setInitialPrefetchItemCount(4);
        setLayoutManager(layout); setItemAnimator(null); setHasFixedSize(true);
        setItemViewCacheSize(8); getRecycledViewPool().setMaxRecycledViews(0, 24);
        getRecycledViewPool().setMaxRecycledViews(CHROME_HEADING, 8);
        getRecycledViewPool().setMaxRecycledViews(CHROME_FOOTER, 8);
        getRecycledViewPool().setMaxRecycledViews(CHROME_OTHER, 2);
        for (int type = CHROME_ACTIVITY; type < CHROME_ACTIVITY + 6; type++)
            getRecycledViewPool().setMaxRecycledViews(type, type == CHROME_ACTIVITY + 4 ? 32 : 8);
        setVerticalScrollBarEnabled(false); setClipToPadding(false);
        setPadding(ui.dp(12), ui.dp(25), ui.dp(12), ui.dp(25));
        adapters = new ConcatAdapter(new ConcatAdapter.Config.Builder()
                .setIsolateViewTypes(false)
                .setStableIdMode(ConcatAdapter.Config.StableIdMode.ISOLATED_STABLE_IDS).build());
        setAdapter(adapters);
        markwon = Markwon.builder(ui.context)
                .textSetter((view, text, bufferType, complete) -> {
                    if (text instanceof PrecomputedTextCompat) {
                        try { TextViewCompat.setPrecomputedText(view, (PrecomputedTextCompat) text); }
                        catch (IllegalArgumentException metricsChanged) {
                            // A font-scale/configuration change can invalidate a prepared paint.
                            // Keep the current widget's metrics and synchronously lay out a copy.
                            precomputeFallbacks++; view.setText(new android.text.SpannableStringBuilder(text), bufferType);
                        }
                    } else if (presentation == null || !NativeCodePresentation.bindSpans(view, text)) view.setText(text, bufferType);
                    complete.run();
                })
                .usePlugin(TablePlugin.create(ui.context))
                .usePlugin(StrikethroughPlugin.create())
                .usePlugin(TaskListPlugin.create(ui.context))
                .usePlugin(new NativeMarkwonLinks(open))
                .usePlugin(new AbstractMarkwonPlugin() {
                    @Override public void configureParser(org.commonmark.parser.Parser.Builder builder) {
                        builder.includeSourceSpans(org.commonmark.parser.IncludeSourceSpans.BLOCKS_AND_INLINES);
                    }
                    @Override public void configureSpansFactory(io.noties.markwon.MarkwonSpansFactory.Builder builder) {
                        builder.setFactory(org.commonmark.node.Code.class, (configuration, props) -> new Object[] {
                                new io.noties.markwon.core.spans.CodeSpan(configuration.theme()) {
                                    @Override public void updateDrawState(android.text.TextPaint paint) {
                                        super.updateDrawState(paint);
                                        // TextPaint.bgColor always fills the complete line box.
                                        // The TextView paints the rounded font-height background.
                                        paint.bgColor = 0;
                                    }
                                }, new NativeInlineCodeBackground(ui)
                        });
                    }
                    @Override public void configureConfiguration(MarkwonConfiguration.Builder builder) {
                        builder.linkResolver((view, link) -> open.accept(link));
                        // Nested fences inside lists/quotes still use Markwon spans. Their
                        // tokens are prepared with the containing block on the parser worker.
                        builder.syntaxHighlight((language, source) -> {
                            if (ui.syntax == null || android.os.Looper.myLooper() == android.os.Looper.getMainLooper()) return source;
                            try {
                                android.text.SpannableString text = new android.text.SpannableString(source);
                                NativeSyntax.apply(text, ui.syntax.computeCode(language, source, ui.dark, ui.syntax.epoch()), ui.text);
                                return text;
                            } catch (java.util.concurrent.CancellationException cancelled) { throw cancelled; }
                            catch (Exception | LinkageError error) {
                                android.util.Log.w("SpoolSyntax", "Markdown highlighting failed", error); return source;
                            }
                        });
                    }
                    @Override public void configureTheme(MarkwonTheme.Builder builder) {
                        builder.linkColor(ui.primary).codeBackgroundColor(ui.soft).codeTextColor(ui.text)
                                .blockQuoteColor(ui.line);
                    }
                }).build();
        this.open = open;
        TextView prototype = (TextView) LayoutInflater.from(ui.context).inflate(R.layout.markwon_block, this, false);
        configureText(prototype);
        // 只有旧的非聊天入口使用构造度量；正式聊天捕获各行 View 的最终度量。
        textMetrics = presentation == null ? TextViewCompat.getTextMetricsParams(prototype) : null;
        // Prepare data before publishing nodes. Never asynchronously setText on a holder:
        // upstream PrecomputedTextSetterCompat cannot safely track RecyclerView ownership.
        addOnScrollListener(new OnScrollListener() {
            @Override public void onScrolled(RecyclerView view, int dx, int dy) {
                if (disposed || updating || restoring || dy == 0) return;
                if (movingToLatest) return;
                disclosureHeading = null;
                boolean wasFollowing = state.following;
                state.following = nearBottom();
                remember();
                if (wasFollowing != state.following) following.accept(state.following);
            }
            @Override public void onScrollStateChanged(RecyclerView view, int value) {
                if (disposed) return;
                if (value == SCROLL_STATE_DRAGGING) { disclosureHeading = null; interruptLatest(); }
                if (value == SCROLL_STATE_IDLE) {
                    state.top = computeVerticalScrollOffset();
                    finishLatest();
                }
                if (!restoring) remember();
            }
        });
    }

    private void bound(long elapsed) { binds++; bindNanos += elapsed; maxBindNanos = Math.max(maxBindNanos, elapsed); }
    void onFollowing(Consumer<Boolean> listener) { following = listener; following.accept(state.following); }

    void begin() { next = new LinkedHashMap<>(); }

    void chrome(String key, boolean refresh, Consumer<NativeKeyedViews> render) {
        chrome(key, key.endsWith("/heading") ? CHROME_HEADING : key.endsWith("/footer") ? CHROME_FOOTER : CHROME_OTHER, refresh, render);
    }

    void activity(String key, String kind, boolean refresh, Consumer<NativeKeyedViews> render) {
        activity(key, kind, refresh, null, render);
    }

    void activity(String key, String kind, boolean refresh, Object signature, Consumer<NativeKeyedViews> render) {
        int type;
        switch (kind) {
            case "user": type = 0; break;
            case "message": type = 1; break;
            case "image": type = 2; break;
            case "group": type = 3; break;
            case "item": type = 4; break;
            default: type = 5;
        }
        chrome(key, CHROME_ACTIVITY + type, refresh, signature, render);
    }

    private void chrome(String key, int type, boolean refresh, Consumer<NativeKeyedViews> render) {
        chrome(key, type, refresh, null, render);
    }

    private void chrome(String key, int type, boolean refresh, Object signature, Consumer<NativeKeyedViews> render) {
        Segment segment = current.get(key);
        if (segment == null || !(segment.adapter instanceof NativeMarkwonHistory.ChromeAdapter) || ((ChromeAdapter) segment.adapter).type != type)
            segment = new Segment(key, new ChromeAdapter(type));
        ChromeAdapter adapter = (ChromeAdapter) segment.adapter;
        boolean changed = adapter.render == null || refresh && (signature == null || !NativeChatState.equivalent(adapter.signature, signature));
        if (changed) {
            adapter.render = render; adapter.signature = NativeChatState.snapshot(signature);
            adapter.revision++; adapter.notifyItemChanged(0);
        }
        next.put(key, segment);
    }

    void markdown(String key, String source) { markdown(key, source, null); }

    void markdown(String key, String source, NativeIUIContext context) {
        Segment segment = current.get(key);
        if (segment == null || !(segment.adapter instanceof MarkwonAdapter)) {
            TextEntry entry = new TextEntry();
            CodeEntry code = new CodeEntry(entry);
            segment = new Segment(key, MarkwonAdapter.builder(entry)
                    .include(FencedCodeBlock.class, code).include(IndentedCodeBlock.class, code)
                    .include(NativeMarkdownBlocks.NativeBlock.class, new NativeBlockEntry(entry, open)).build()); segment.textEntry = entry; entry.segment = segment;
        }
        next.put(key, segment);
        NativeIUIContext previous = segment.intelligentUI;
        boolean contextChanged = !(context == null ? previous == null : context.sameScope(previous) && context.streaming == previous.streaming && context.allowEOFClose == previous.allowEOFClose);
        segment.intelligentUI = context;
        if (previous != null && (context == null || !context.sameScope(previous))) previous.owner.disposeScope(previous.scopeId);
        boolean replacement = segment.source != null && !source.startsWith(segment.source);
        boolean sameScope = context != null && context.sameScope(previous);
        if (contextChanged || replacement) for (View row : new ArrayList<>(rowAnchors.keySet())) {
            RowAnchor anchor = rowAnchors.get(row);
            if (anchor != null && anchor.segment == segment) invalidateInteractive(row, sameScope && !replacement);
        }
        if (contextChanged && segment.adapter.getItemCount() > 0) segment.adapter.notifyItemRangeChanged(0, segment.adapter.getItemCount());
        if (source.equals(segment.source)) return;
        if (segment.source != null && !source.startsWith(segment.source)) segment.cancel();
        segment.source = source;
        if (segment.parsing == null) parse(segment);
    }

    private void parse(Segment target) {
        if (disposed || target.parsing != null) return;
        target.pending = true;
        String source = target.source; long generation = target.generation;
        List<NativeMarkdownBlocks.Block> previous = target.blocks;
        try {
            target.parsing = parser.submit(() -> {
                long started = System.nanoTime();
                try {
                    Node document = markwon.parse(source);
                    long elapsed = System.nanoTime() - started;
                    List<Node> nodes = io.noties.markwon.MarkwonReducer.directChildren().reduce(document);
                    Map<String, ArrayDeque<NativeMarkdownBlocks.Block>> available = new LinkedHashMap<>();
                    for (NativeMarkdownBlocks.Block block : previous)
                        available.computeIfAbsent(block.key, ignored -> new ArrayDeque<>()).add(block);
                    List<NativeMarkdownBlocks.Block> blocks = new ArrayList<>();
                    long preparing = System.nanoTime(); int precomputed = 0, skipped = 0, failures = 0, reused = 0, iuiIndex = 0;
                    for (Node node : nodes) {
                        if (Thread.currentThread().isInterrupted()) return;
                        boolean iui = node instanceof FencedCodeBlock && NativeCodeBlock.isInteractiveUi(NativeCodeBlock.languageToken(((FencedCodeBlock) node).getInfo()));
                        int blockIndex = iui ? iuiIndex++ : -1;
                        String fence = iui ? NativeIUIContext.fenceState(node, source, 0) : "invalid";
                        String signature = NativeMarkdownBlocks.key(node, source) + (iui ? "/iui/" + blockIndex + "/" + fence : "");
                        ArrayDeque<NativeMarkdownBlocks.Block> matches = available.get(signature);
                        if (matches != null && !matches.isEmpty()) { blocks.add(matches.removeFirst()); reused++; continue; }
                        // The table span renderer hides cell text behind placeholders and can
                        // calculate negative widths. Use selectable, horizontally scrollable cells,
                        // including tables nested in a quote/list, while keeping the parsed AST.
                        // Nested Mermaid also needs a view rather than a code span.
                        boolean nativeLayout = NativeMarkdownBlocks.containsTable(node)
                                || !codeBlock(node) && (NativeMarkdownBlocks.containsMermaid(node)
                                    || presentation != null && containsWide(node));
                        Spanned text = nativeLayout ? new android.text.SpannableString("")
                                : codeBlock(node) ? new android.text.SpannableString(codeLiteral(node)) : markwon.render(node);
                        if (nativeLayout || codeBlock(node)) skipped++;
                        else if (presentation == null && text.getSpans(0, text.length(), android.text.style.ReplacementSpan.class).length == 0) {
                            try { text = PrecomputedTextCompat.create(text, textMetrics); precomputed++; }
                            catch (RuntimeException error) { failures++; }
                        } else skipped++;
                        long stableId = nextBlockId.getAndIncrement();
                        if (iui) for (NativeMarkdownBlocks.Block old : previous) if (old.iuiIndex == blockIndex) { stableId = old.id; break; }
                        blocks.add(new NativeMarkdownBlocks.Block(stableId, signature,
                                nativeLayout ? new NativeMarkdownBlocks.NativeBlock(node, source) : node, text, blockIndex, fence));
                    }
                    // A retained top-level node must not retain every old document via parent/sibling links.
                    for (Node node : nodes) node.unlink();
                    long prepareElapsed = System.nanoTime() - preparing;
                    int measured = precomputed, replacements = skipped, failed = failures, retained = reused;
                    DiffUtil.DiffResult diff = diff(previous, blocks);
                    main.post(() -> {
                        if (!current(target, generation, source)) return;
                        prepareNanos += prepareElapsed; preparedBlocks += blocks.size() - retained; reusedBlocks += retained;
                        precomputedBlocks += measured; precomputeSkips += replacements; precomputeFailures += failed;
                        parsed(target, generation, source, blocks, diff, elapsed, false);
                    });
                } catch (RuntimeException | LinkageError error) {
                    org.commonmark.node.Paragraph paragraph = new org.commonmark.node.Paragraph();
                    paragraph.appendChild(new org.commonmark.node.Text(source));
                    List<NativeMarkdownBlocks.Block> blocks = Collections.singletonList(new NativeMarkdownBlocks.Block(
                            nextBlockId.getAndIncrement(), source, paragraph, new android.text.SpannableString(source)));
                    DiffUtil.DiffResult diff = diff(previous, blocks);
                    main.post(() -> parsed(target, generation, source, blocks, diff, System.nanoTime() - started, true));
                }
            });
        } catch (RejectedExecutionException error) {
            target.pending = false;
            throw error;
        }
    }

    private static DiffUtil.DiffResult diff(List<NativeMarkdownBlocks.Block> previous, List<NativeMarkdownBlocks.Block> next) {
        return DiffUtil.calculateDiff(new DiffUtil.Callback() {
            @Override public int getOldListSize() { return previous.size(); }
            @Override public int getNewListSize() { return next.size(); }
            @Override public boolean areItemsTheSame(int old, int value) { return previous.get(old).id == next.get(value).id; }
            @Override public boolean areContentsTheSame(int old, int value) { return previous.get(old) == next.get(value); }
        });
    }

    private boolean current(Segment target, long generation, String source) {
        return !disposed && current.get(target.key) == target && generation == target.generation
                && target.source.startsWith(source);
    }

    private void parsed(Segment target, long generation, String source, List<NativeMarkdownBlocks.Block> blocks,
            DiffUtil.DiffResult diff, long elapsed, boolean failed) {
        if (!current(target, generation, source)) return;
        // 直到 UI 提交才释放在途状态；已完成但尚未提交的任务也不能被追加输入重复排队。
        target.parsing = null; target.pending = false; parseNanos += elapsed; if (failed) parseErrors++;
        MarkwonAdapter adapter = (MarkwonAdapter) target.adapter;
        List<Node> nodes = new ArrayList<>();
        for (NativeMarkdownBlocks.Block block : blocks) nodes.add(block.node);
        adapter.setParsedMarkdown(markwon, nodes);
        for (int i = 0; i < blocks.size(); i++) {
            NativeMarkdownBlocks.Block block = blocks.get(i);
            target.textEntry.prepared.put(block.node, block.text); target.textEntry.ids.put(block.node, block.id);
            target.textEntry.positions.put(block.node, i);
        }
        target.blocks = blocks;
        diff.dispatchUpdatesTo(adapter); reindex(); pruneNativeBlockCache(); settlePosition(); scheduleNativePreparation();
        // 先显示合法前缀，再直接追上合并后的最新正文；正常渲染和异常降级走同一提交路径。
        if (!source.equals(target.source)) parse(target);
    }

    void end() {
        updating = true;
        try {
            Set<RecyclerView.Adapter<?>> wanted = Collections.newSetFromMap(new IdentityHashMap<>());
            for (Segment segment : next.values()) wanted.add(segment.adapter);
            Set<RecyclerView.Adapter<?>> present = Collections.newSetFromMap(new IdentityHashMap<>());
            present.addAll(adapterOrder);
            for (Segment segment : current.values()) if (!wanted.contains(segment.adapter)) {
                segment.cancel(); if (segment.intelligentUI != null) segment.intelligentUI.owner.disposeScope(segment.intelligentUI.scopeId);
            }
            for (int i = adapterOrder.size() - 1; i >= 0; i--) if (!wanted.contains(adapterOrder.get(i))) {
                RecyclerView.Adapter<?> removed = adapterOrder.remove(i); present.remove(removed); adapters.removeAdapter(removed);
            }
            int position = 0;
            for (Segment segment : next.values()) {
                reconciledSegments++;
                if (position >= adapterOrder.size() || adapterOrder.get(position) != segment.adapter) {
                    int old = present.contains(segment.adapter) ? adapterOrder.indexOf(segment.adapter) : -1;
                    if (old >= 0) { adapterOrder.remove(old); adapters.removeAdapter(segment.adapter); }
                    adapterOrder.add(position, segment.adapter); adapters.addAdapter(position, segment.adapter); present.add(segment.adapter);
                }
                position++;
            }
            current = next; next = null; reindex(); pruneNativeBlockCache();
        } finally { updating = false; }
        settlePosition();
    }

    private void reindex() {
        int position = 0; owners.clear();
        for (Segment segment : current.values()) {
            segment.position = position; position += segment.adapter.getItemCount(); owners.put(segment.adapter, segment);
        }
        rowCount = position;
    }

    // Coalesce updates into RecyclerView's next layout. Restore before that layout chooses its
    // reading anchor, including layouts caused only by a disclosure or delayed tool body.
    private void settlePosition() { requestLayout(); }

    private void restorePosition() {
        if (state.following) { if (!movingToLatest && adapters.getItemCount() > 0) layout.scrollToPosition(adapters.getItemCount() - 1); return; }
        Segment segment = current.get(state.recyclerKey);
        if (segment == null || segment.adapter.getItemCount() == 0) return;
        int item = Math.min(state.recyclerItem, segment.adapter.getItemCount() - 1);
        if (state.recyclerId >= 0) for (int i = 0; i < segment.adapter.getItemCount(); i++)
            if (segment.adapter.getItemId(i) == state.recyclerId) { item = i; break; }
        layout.scrollToPositionWithOffset(segment.position + item, state.recyclerOffset);
    }

    @Override protected void onLayout(boolean changed, int left, int top, int right, int bottom) {
        restoring = true;
        try {
            boolean requested = explicitScroll; explicitScroll = false;
            // 手指拖动和惯性滚动由 RecyclerView 自己锚定；流式布局不能抢回近底阅读位置。
            boolean scrolling = getScrollState() != SCROLL_STATE_IDLE;
            if (scrolling) scrollingLayouts++;
            if (!requested && !scrolling) restorePosition();
            super.onLayout(changed, left, top, right, bottom);
            if (!requested && !scrolling && state.following && !movingToLatest) {
                // 定位末项只保证它可见；超高审批卡和操作记录必须按本次测量的底边校正。
                View tail = layout.findViewByPosition(adapters.getItemCount() - 1);
                if (tail != null) {
                    int overflow = layout.getDecoratedBottom(tail) - (getHeight() - getPaddingBottom());
                    if (overflow > 0) scrollBy(0, overflow);
                }
            }
            if (requested || !scrolling && !state.following && !movingToLatest && disclosureHeading == null
                    && !canScrollVertically(1) && nearBottom()) {
                // 普通阅读锚点被布局截断到底部时恢复跟随；手动展开的锚点仍保持暂停。
                state.following = nearBottom(); following.accept(state.following);
            }
            View heading = disclosureHeading == null ? null : disclosureHeading.get();
            View item = heading == null ? null : findContainingItemView(heading);
            if (!state.following && item != null) {
                int delta = relativeTop(heading, this) - disclosureTop;
                if (delta != 0) scrollBy(0, delta);
            }
            if (!movingToLatest) remember();
        } finally { restoring = false; }
    }

    @Override public void scrollToPosition(int position) {
        disclosureHeading = null; movingToLatest = false; explicitScroll = true;
        super.scrollToPosition(position);
    }

    boolean probePosition(int position) {
        if (position < 0 || position >= blocks()) return false;
        stopScroll(); disclosureHeading = null; movingToLatest = false; explicitScroll = true;
        state.following = false; following.accept(false);
        layout.scrollToPositionWithOffset(position, 0); return true;
    }

    private boolean nearBottom() {
        if (rowCount == 0) return true;
        View tail = layout.getChildAt(layout.getChildCount() - 1);
        RowAnchor anchor = rowAnchors.get(tail);
        return anchor != null && anchor.current() && anchor.item() >= 0
                && anchor.segment.position + anchor.item() == rowCount - 1
                && layout.getDecoratedBottom(tail) - (getHeight() - getPaddingBottom()) < ui.dp(90);
    }

    private void remember() {
        for (int i = 0; i < layout.getChildCount(); i++) {
            View item = layout.getChildAt(i);
            if (layout.getDecoratedBottom(item) > getPaddingTop() && layout.getDecoratedTop(item) < getHeight() - getPaddingBottom()) {
                remember(item); return;
            }
        }
    }
    private void remember(View item) {
        RowAnchor anchor = rowAnchors.get(item);
        if (anchor == null || !anchor.current()) return;
        int position = anchor.item();
        if (position < 0) return;
        state.recyclerKey = anchor.segment.key; state.recyclerItem = position; state.recyclerId = anchor.id();
        // The recycler restores the logical row/id/offset, not the scrollbar's estimate.
        // Keep that estimate for renderer handoff at idle/disposal instead of every frame.
        state.recyclerOffset = layout.getDecoratedTop(item) - getPaddingTop();
    }
    private static int relativeTop(View child, View parent) {
        int top = 0;
        for (View view = child; view != parent && view != null; view = view.getParent() instanceof View ? (View) view.getParent() : null)
            top += view.getTop();
        return top;
    }

    /** 排版不等同于手动展开，保留原有贴底状态和逻辑行锚点。 */
    void preserveTypographyPosition() {
        if (disposed) return;
        if (!state.following) remember();
        requestLayout();
    }

    void preservePosition(View heading) {
        state.following = false; movingToLatest = false;
        View item = findContainingItemView(heading);
        if (item != null) {
            remember(item); disclosureHeading = new java.lang.ref.WeakReference<>(heading); disclosureTop = relativeTop(heading, this);
        } else remember();
        following.accept(false); requestLayout();
    }
    private boolean reduceMotion;

    /** 只停止自有 latest 平滑滚动，不干预用户手势或重建文档。 */
    void reduceMotion(boolean value) {
        reduceMotion = value;
        if (disposed || !movingToLatest || !value && android.animation.ValueAnimator.areAnimatorsEnabled()) return;
        stopScroll(); finishLatest();
    }

    private void interruptLatest() {
        if (!movingToLatest) return;
        movingToLatest = false;
        state.following = nearBottom(); following.accept(state.following); remember();
    }
    private void finishLatest() {
        if (!movingToLatest || disposed) return;
        movingToLatest = false;
        if (state.following) settlePosition();
    }
    @Override public boolean fling(int velocityX, int velocityY) {
        disclosureHeading = null; interruptLatest(); return super.fling(velocityX, velocityY);
    }
    @Override public boolean onInterceptTouchEvent(android.view.MotionEvent event) {
        if (event.getActionMasked() == android.view.MotionEvent.ACTION_DOWN) { disclosureHeading = null; interruptLatest(); }
        return super.onInterceptTouchEvent(event);
    }
    void latest() {
        if (disposed || adapters.getItemCount() == 0) return;
        stopScroll(); disclosureHeading = null; state.following = true; following.accept(true); movingToLatest = true;
        if (reduceMotion || !android.animation.ValueAnimator.areAnimatorsEnabled()) { finishLatest(); return; }
        View tail = layout.findViewByPosition(adapters.getItemCount() - 1);
        if (tail != null && layout.getDecoratedBottom(tail) <= getHeight() - getPaddingBottom()) {
            // 零距离不会产生 IDLE 状态转换，也必须结束定位并允许后续内容跟随。
            finishLatest(); return;
        }
        LinearSmoothScroller scroller = new LinearSmoothScroller(ui.context) {
            @Override protected int getVerticalSnapPreference() { return SNAP_TO_END; }
            @Override protected void onTargetFound(View target, RecyclerView.State state, Action action) {
                int dx = calculateDxToMakeVisible(target, getHorizontalSnapPreference());
                int dy = calculateDyToMakeVisible(target, getVerticalSnapPreference());
                // RecyclerView 1.4.0 的 int 距离平方会在超长末项中溢出。
                int duration = calculateTimeForDeceleration((int) Math.ceil(Math.hypot(dx, dy)));
                if (duration > 0) action.update(-dx, -dy, duration, mDecelerateInterpolator);
                else finishLatest();
            }
        };
        scroller.setTargetPosition(adapters.getItemCount() - 1);
        layout.startSmoothScroll(scroller);
    }
    int contentHeight() { return computeVerticalScrollRange(); }
    int contentOffset() { return computeVerticalScrollOffset(); }
    int blocks() { return rowCount; }
    int positionOf(String key) { Segment segment = current.get(key); return segment == null ? -1 : segment.position; }
    int pending() { int count = 0; for (Segment segment : current.values()) if (segment.pending) count++; return count; }

    /** Explicit idle-only verification; native content never leaves the process. */
    JSONObject probeVisibleContent(String salt) {
        try {
            java.security.MessageDigest digest = java.security.MessageDigest.getInstance("SHA-256");
            digestValue(digest, salt); int rows = 0;
            for (int i = 0; i < getChildCount(); i++) {
                View row = getChildAt(i);
                if (row.getBottom() <= getPaddingTop() || row.getTop() >= getHeight() - getPaddingBottom()) continue;
                digestValue(digest, Integer.toString(getChildAdapterPosition(row)));
                digestView(digest, row); rows++;
            }
            StringBuilder hex = new StringBuilder();
            for (byte value : digest.digest()) hex.append(Character.forDigit((value >>> 4) & 15, 16)).append(Character.forDigit(value & 15, 16));
            return new JSONObject().put("rows", rows).put("sha256", hex.toString());
        } catch (java.security.NoSuchAlgorithmException | org.json.JSONException impossible) { throw new IllegalStateException(impossible); }
    }
    private static void digestValue(java.security.MessageDigest digest, CharSequence value) {
        byte[] bytes = (value == null ? "" : value.toString()).getBytes(java.nio.charset.StandardCharsets.UTF_8);
        digest.update(java.nio.ByteBuffer.allocate(4).putInt(bytes.length).array()); digest.update(bytes);
    }
    private static void digestView(java.security.MessageDigest digest, View view) {
        if (view.getVisibility() != VISIBLE) return;
        digestValue(digest, view.getClass().getName());
        digestValue(digest, view.getLeft() + "/" + view.getTop() + "/" + view.getRight() + "/" + view.getBottom());
        digestValue(digest, view.getContentDescription());
        if (view instanceof TextView) digestValue(digest, ((TextView) view).getText());
        if (view instanceof NativeImageView) {
            // NativeImages tags each request with its current source key.
            digestValue(digest, view.getTag() instanceof String ? (String) view.getTag() : "");
            digestValue(digest, ((NativeImageView) view).getDrawable() == null ? "empty" : "loaded");
        }
        if (view instanceof ViewGroup) {
            ViewGroup group = (ViewGroup) view;
            for (int i = 0; i < group.getChildCount(); i++) digestView(digest, group.getChildAt(i));
        }
    }
    JSONObject metrics() {
        JSONObject result = new JSONObject();
        int first = layout.findFirstVisibleItemPosition();
        View firstView = layout.findViewByPosition(first);
        try {
            org.json.JSONArray nativeBlocks = new org.json.JSONArray();
            for (Segment segment : current.values()) for (int i = 0; i < segment.blocks.size(); i++) {
                Node node = segment.blocks.get(i).node;
                if (node instanceof NativeMarkdownBlocks.NativeBlock) {
                    NativeMarkdownBlocks.NativeBlock block = (NativeMarkdownBlocks.NativeBlock) node;
                    nativeBlocks.put(new JSONObject().put("position", segment.position + i).put("cells", block.cells).put("sourceChars", block.source.length()));
                }
            }
            result.put("nativeBlocks", nativeBlocks).put("renderer", "markwon-recycler").put("blocks", blocks()).put("pendingParses", pending())
                .put("following", state.following).put("scrollState", getScrollState()).put("scrollingLayouts", scrollingLayouts)
                .put("textSize", presentation == null ? "normal" : presentation.runtime().textSize())
                .put("readingSpacing", presentation == null ? "normal" : presentation.readingChoice("reading_spacing"))
                .put("fontScale", getResources().getConfiguration().fontScale).put("density", getResources().getDisplayMetrics().density)
                .put("firstVisible", first).put("lastVisible", layout.findLastVisibleItemPosition())
                .put("canScrollUp", canScrollVertically(-1)).put("canScrollDown", canScrollVertically(1))
                .put("firstTop", firstView == null ? 0 : layout.getDecoratedTop(firstView) - getPaddingTop())
                .put("activityRowReuse", reuseActivityRows).put("activityInflations", activityInflations)
                .put("creates", creates).put("binds", binds).put("markdownBinds", markdownBinds).put("chromeBinds", chromeBinds)
                .put("recycles", recycles).put("bindMs", bindNanos / 1_000_000d).put("maxBindMs", maxBindNanos / 1_000_000d)
                .put("chromeBindMs", chromeNanos / 1_000_000d).put("markdownBindMs", markdownNanos / 1_000_000d)
                .put("chromeReuses", chromeReuses).put("chromeTransfers", chromeTransfers)
                .put("nativeBlockBinds", nativeBlockBinds).put("nativeBlockMs", nativeBlockNanos / 1_000_000d)
                .put("maxNativeBlockMs", maxNativeBlockNanos / 1_000_000d).put("nativeBlockCacheHits", nativeBlockCacheHits)
                .put("nativePreparedBlocks", nativePreparedBlocks)
                .put("nativeCachedBlocks", nativeBlockCache.size()).put("nativeCachedCells", nativeCacheCells).put("nativeCachedChars", nativeCacheChars)
                .put("timeCacheHits", NativeMessageTime.cacheHits()).put("timeFormats", NativeMessageTime.formats())
                .put("timeFormatterCreates", NativeMessageTime.formatterCreates())
                .put("reusedBlocks", reusedBlocks).put("reconciledSegments", reconciledSegments)
                .put("prepareMs", prepareNanos / 1_000_000d).put("preparedBlocks", preparedBlocks).put("precomputedBlocks", precomputedBlocks)
                .put("precomputeSkips", precomputeSkips).put("precomputeFailures", precomputeFailures).put("precomputeFallbacks", precomputeFallbacks)
                .put("typographyPrecomputes", typographyPrecomputes).put("rejectedPrecomputes", rejectedPrecomputes)
                .put("parseMs", parseNanos / 1_000_000d).put("parseErrors", parseErrors); }
        catch (org.json.JSONException impossible) { throw new IllegalStateException(impossible); }
        return result;
    }
    void dispose() {
        if (disposed) return;
        remember(); state.top = computeVerticalScrollOffset(); disposed = true; stopScroll();
        if (ownsParser) parser.shutdownNow();
        main.removeCallbacksAndMessages(null);
        for (Segment segment : current.values()) {
            segment.cancel(); if (segment.intelligentUI != null) segment.intelligentUI.owner.disposeScope(segment.intelligentUI.scopeId);
        }
        if (next != null) {
            for (Segment segment : next.values()) segment.cancel();
            next = null;
        }
        for (TextView text : new ArrayList<>(typographyRows.keySet())) {
            cancelTypographyRow(typographyRows.get(text));
            if (text instanceof NativeMarkwonTextView) ((NativeMarkwonTextView) text).bindInteraction(null);
            if (presentation != null) presentation.unbindText(text);
        }
        typographyRows.clear();
        setAdapter(null); getRecycledViewPool().clear(); nativeBlockCache.clear(); nativeCacheCells = nativeCacheChars = 0; nativePreparation = null;
        current.clear(); adapterOrder.clear(); owners.clear(); rowAnchors.clear(); rowCount = 0; disclosureHeading = null; following = value -> {};
    }
}
