package com.cloudgeek.spool.android;

import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.Typeface;
import android.text.SpannableStringBuilder;
import android.text.Spanned;
import android.text.method.LinkMovementMethod;
import android.text.style.ReplacementSpan;
import android.text.style.StrikethroughSpan;
import android.text.style.StyleSpan;
import android.view.Gravity;
import android.view.View;
import android.widget.HorizontalScrollView;
import android.widget.LinearLayout;
import android.widget.TextView;

import org.commonmark.Extension;
import org.commonmark.ext.gfm.strikethrough.Strikethrough;
import org.commonmark.ext.gfm.strikethrough.StrikethroughExtension;
import org.commonmark.ext.gfm.tables.TableBlock;
import org.commonmark.ext.gfm.tables.TableCell;
import org.commonmark.ext.gfm.tables.TablesExtension;
import org.commonmark.ext.task.list.items.TaskListItemMarker;
import org.commonmark.ext.task.list.items.TaskListItemsExtension;
import org.commonmark.node.*;
import org.commonmark.parser.Parser;
import org.commonmark.parser.IncludeSourceSpans;
import org.commonmark.internal.util.Escaping;

import java.util.Arrays;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.function.Consumer;

/** CommonMark/GFM AST to native views. User HTML stays literal; images are explicit links. */
final class NativeMarkdown {
    private static final List<Extension> EXTENSIONS = Arrays.asList(TablesExtension.create(),
            StrikethroughExtension.create(), TaskListItemsExtension.create());
    private static final Parser PARSER = Parser.builder().extensions(EXTENSIONS)
            .customInlineContentParserFactory(new NativeCodexFileCitation.Factory())
            .includeSourceSpans(IncludeSourceSpans.BLOCKS_AND_INLINES).build();
    private final NativeUi ui;
    private final Consumer<String> open;
    private final float lineHeight;
    private final int fontSize;
    private final int codeContainerSize;
    private boolean preview;
    private boolean preserveRawHtml;
    private boolean normalWhitespace;
    private boolean wikiQuestion;
    private boolean chatMessage, chatPlaintext, documentReading;
    private String source;
    private String inputSource;
    private int sourceOffset;
    private NativeMarkdownBlocks.NativeBlock boundBlock;
    private NativeIUIContext intelligentUI;
    private final Map<Node, Integer> interactiveBlocks = new java.util.IdentityHashMap<>();
    private final Map<Node, TextView> preparedCells = new java.util.IdentityHashMap<>();
    private TextView inlineView;
    private Flow document;

    private static final class Root extends NativeMarkdownFlow {
        final NativeMarkdown renderer;
        Root(NativeMarkdown renderer) { super(renderer.ui); this.renderer = renderer; }
    }
    private static final class Flow {
        final NativeMarkdownFlow view;
        Map<String, Bound> children = new HashMap<>();
        Map<String, Integer> positions = new HashMap<>();
        Runnable geometryCleanup;
        Flow(NativeMarkdownFlow view) { this.view = view; }
    }
    private static final class Bound {
        View view, readingBox;
        String signature = "", marker = "";
        boolean checked;
        Flow flow;
        Runnable geometryCleanup;
        Map<String, Bound> children = new HashMap<>();
    }

    private Node parse(String source) {
        this.source = preserveRawHtml ? NativeUserMarkdown.source(source, PARSER) : source;
        sourceOffset = 0;
        return PARSER.parse(this.source);
    }

    private NativeMarkdown(NativeUi ui, boolean mine, Consumer<String> open) {
        this(ui, mine, open, 14);
    }

    private NativeMarkdown(NativeUi ui, boolean mine, Consumer<String> open, int fontSize) {
        this(ui, open, fontSize, mine ? 1.75f : 1.85f);
        preserveRawHtml = mine;
    }

    private NativeMarkdown(NativeUi ui, Consumer<String> open, int fontSize, float lineHeight) {
        this(ui, open, fontSize, lineHeight, fontSize);
    }

    private NativeMarkdown(NativeUi ui, Consumer<String> open, int fontSize, float lineHeight, int codeContainerSize) {
        this.ui = ui;
        this.open = open;
        this.lineHeight = lineHeight;
        this.fontSize = fontSize;
        this.codeContainerSize = codeContainerSize;
    }

    /** Wiki 证据改写不能改变代码原文或已有 Markdown 链接的语义。 */
    static List<SourceSpan> evidenceProtectedSourceSpans(String source) {
        List<SourceSpan> spans = new ArrayList<>();
        PARSER.parse(source).accept(new AbstractVisitor() {
            @Override public void visit(FencedCodeBlock code) { spans.addAll(code.getSourceSpans()); }
            @Override public void visit(IndentedCodeBlock code) { spans.addAll(code.getSourceSpans()); }
            @Override public void visit(Code code) { spans.addAll(code.getSourceSpans()); }
            @Override public void visit(Link link) { spans.addAll(link.getSourceSpans()); }
            @Override public void visit(Image image) { spans.addAll(image.getSourceSpans()); }
            @Override public void visit(LinkReferenceDefinition definition) { spans.addAll(definition.getSourceSpans()); }
            @Override public void visit(HtmlBlock html) { spans.addAll(html.getSourceSpans()); }
            @Override public void visit(HtmlInline html) { spans.addAll(html.getSourceSpans()); }
        });
        spans.sort(java.util.Comparator.comparingInt(SourceSpan::getInputIndex));
        return spans;
    }

    static LinearLayout view(NativeUi ui, String source, boolean mine, Consumer<String> open) {
        return render(new NativeMarkdown(ui, mine, open), source);
    }

    /** 正式聊天启用角色与阅读链；Wiki、detail 和 file 保留各自的度量。 */
    static LinearLayout chatUserMessage(NativeUi ui, String source, Consumer<String> open) {
        NativeMarkdown renderer = new NativeMarkdown(ui, true, open);
        renderer.chatMessage = ui.chatPresentation != null;
        return render(renderer, source);
    }

    /** 旧助手链和 Markwon fallback 共用正式聊天入口，普通 Wiki/view 入口保持独立。 */
    static LinearLayout chatAssistantMessage(NativeUi ui, String source, Consumer<String> open) {
        NativeMarkdown renderer = new NativeMarkdown(ui, false, open);
        renderer.chatMessage = ui.chatPresentation != null;
        return render(renderer, source);
    }

    static LinearLayout chatAssistantBlock(NativeUi ui, Consumer<String> open) {
        return chatAssistantMessage(ui, "", open);
    }

    static boolean chatPlaintext(View root) {
        return root instanceof Root && ((Root) root).renderer.chatPlaintext;
    }

    private static boolean plaintext(Node node) {
        if (!(node instanceof Document || node instanceof Paragraph || node instanceof Text || node instanceof SoftLineBreak)) return false;
        for (Node child = node.getFirstChild(); child != null; child = child.getNext()) if (!plaintext(child)) return false;
        return true;
    }

    static LinearLayout wikiQuestion(NativeUi ui, String source, Consumer<String> open) {
        NativeMarkdown renderer = new NativeMarkdown(ui, open, 13, 1.85f);
        renderer.wikiQuestion = true;
        return render(renderer, source);
    }

    static LinearLayout detail(NativeUi ui, String source, Consumer<String> open) {
        return render(new NativeMarkdown(ui, open, 13, 1.2f, 12), source);
    }

    static LinearLayout filePreview(NativeUi ui, String source, Consumer<String> open) {
        Root root = render(new NativeMarkdown(ui, open, 13, 1.2f), source);
        root.inset(ui.dp(18), ui.dp(8), ui.dp(18), ui.dp(28));
        return root;
    }

    static LinearLayout progress(NativeUi ui, String source, Consumer<String> open) {
        return render(new NativeMarkdown(ui, open, 14, 1.2f), source);
    }

    private static Root render(NativeMarkdown renderer, String source) {
        Root root = new Root(renderer);
        renderer.document = new Flow(root);
        renderer.update(source);
        return root;
    }

    static LinearLayout interactive(NativeUi ui, String source, NativeIUIContext context, boolean wikiQuestion, Consumer<String> open) {
        NativeMarkdown renderer = wikiQuestion ? new NativeMarkdown(ui, open, 13, 1.85f) : new NativeMarkdown(ui, false, open);
        renderer.wikiQuestion = wikiQuestion; renderer.intelligentUI = context;
        return render(renderer, source);
    }
    static LinearLayout filePreview(NativeUi ui, String source, NativeIUIContext context, Consumer<String> open) {
        NativeMarkdown renderer = new NativeMarkdown(ui, open, 13, 1.2f); renderer.intelligentUI = context;
        Root root = render(renderer, source); root.inset(ui.dp(18), ui.dp(8), ui.dp(18), ui.dp(28)); return root;
    }
    /** 仅正式 Wiki／文件文档启用阅读角色；普通 view／interactive 入口保持隔离。 */
    static LinearLayout document(NativeUi ui, String source, NativeIUIContext context, Consumer<String> open) {
        NativeMarkdown renderer = new NativeMarkdown(ui, false, open);
        renderer.documentReading = ui.documentPresentation != null; renderer.intelligentUI = context;
        return render(renderer, source);
    }
    /** 正式 Wiki 问答复用独立文档阅读链；库级 wikiQuestion／interactive 不隐式迁移。 */
    static LinearLayout questionReading(NativeUi ui, String source, NativeIUIContext context, Consumer<String> open) {
        return document(ui, source, context, open);
    }
    static LinearLayout readingFilePreview(NativeUi ui, String source, NativeIUIContext context, Consumer<String> open) {
        Root root = (Root) document(ui, source, context, open);
        root.inset(ui.dp(18), ui.dp(8), ui.dp(18), ui.dp(28)); return root;
    }
    static void bind(View root, String source, NativeIUIContext context) {
        if (!(root instanceof Root)) throw new IllegalArgumentException("Not a native Markdown root");
        NativeMarkdown renderer = ((Root) root).renderer;
        NativeIUIContext previous = renderer.intelligentUI;
        if (previous != null && (context == null || !context.sameScope(previous))) previous.owner.disposeScope(previous.scopeId);
        if (!(context == null ? previous == null : context.sameScope(previous) && context.streaming == previous.streaming && context.allowEOFClose == previous.allowEOFClose)) renderer.inputSource = null;
        renderer.intelligentUI = context; renderer.update(source);
    }
    static void bind(View root, String source) {
        if (!(root instanceof Root)) throw new IllegalArgumentException("Not a native Markdown root");
        ((Root) root).renderer.update(source);
    }

    /** Bind an already parsed block without reparsing or losing out-of-block references. */
    static void bindBlock(View root, NativeMarkdownBlocks.NativeBlock block) {
        NativeMarkdown renderer = ((Root) root).renderer;
        if (renderer.boundBlock == block) return;
        renderer.source = block.source; renderer.sourceOffset = block.sourceOffset;
        renderer.blocks(block.content, renderer.ui.text, false, renderer.document, true);
        renderer.boundBlock = block;
    }

    /** Create one selectable cell at a time while the history is idle, never from a worker. */
    static final class Preparation {
        final Root root;
        final NativeMarkdownBlocks.NativeBlock block;
        final List<Node> cells = new ArrayList<>();
        int index;
        Preparation(NativeUi ui, NativeMarkdownBlocks.NativeBlock block, Consumer<String> open) {
            root = (Root) chatAssistantBlock(ui, open); this.block = block;
            root.renderer.source = block.source; root.renderer.sourceOffset = block.sourceOffset;
            collect(block.content);
        }
        private void collect(Node node) {
            if (node instanceof TableCell) cells.add(node);
            else for (Node child = node.getFirstChild(); child != null; child = child.getNext()) collect(child);
        }
        boolean step() {
            if (index < cells.size()) {
                Node cell = cells.get(index++);
                root.renderer.preparedCells.put(cell, root.renderer.inline(cell, root.renderer.ui.text, null));
                return false;
            }
            bindBlock(root, block); return true;
        }
    }

    private void update(String value) {
        if (boundBlock == null && value.equals(inputSource)) return;
        inputSource = value;
        boundBlock = null;
        Node parsed = parse(value);
        chatPlaintext = chatMessage && parsed.getFirstChild() != null && plaintext(parsed);
        interactiveBlocks.clear(); int index = 0;
        for (Node node = parsed.getFirstChild(); node != null; node = node.getNext())
            if (node instanceof FencedCodeBlock && NativeCodeBlock.isInteractiveUi(NativeCodeBlock.languageToken(((FencedCodeBlock) node).getInfo()))) interactiveBlocks.put(node, index++);
        blocks(parsed, ui.text, false, document);
    }

    static CharSequence preview(NativeUi ui, String source) {
        NativeMarkdown renderer = new NativeMarkdown(ui, false, ignored -> {});
        renderer.preview = true;
        SpannableStringBuilder text = new SpannableStringBuilder();
        renderer.appendChildren(renderer.parse(source), text, false);
        return text;
    }

    private float px(float value) { return value * ui.context.getResources().getDisplayMetrics().density; }

    private Flow blocks(Node parent, int color, boolean tight, Flow state) {
        return blocks(parent, color, tight, state, false);
    }

    private Flow blocks(Node parent, int color, boolean tight, Flow state, boolean single) {
        if (state == null) state = new Flow(new NativeMarkdownFlow(ui));
        NativeMarkdownFlow column = state.view;
        column.zeroFirst = single || parent instanceof Document;
        column.zeroLast = single || parent instanceof Document || parent instanceof BlockQuote;
        Map<String, Integer> counts = new HashMap<>();
        Map<String, Bound> next = new HashMap<>();
        List<NativeMarkdownFlow.Item> items = new ArrayList<>();
        List<Node> geometryNodes = new ArrayList<>();
        List<String> keys = new ArrayList<>();
        for (Node node = single ? parent : parent.getFirstChild(); node != null; node = single ? null : node.getNext()) {
            String kind = kind(node, tight);
            if (kind.isEmpty()) continue;
            int index = counts.getOrDefault(kind, 0); counts.put(kind, index + 1);
            String key = kind + ":" + index;
            Bound bound = state.children.getOrDefault(key, new Bound());
            String signature = sourceKey(node, color, tight);
            if (interactiveBlocks.containsKey(node)) signature += "/iui/" + NativeIUIContext.fenceState(node, source, sourceOffset) + "/" + (intelligentUI == null ? "readonly" : intelligentUI.scopeId + "/" + intelligentUI.streaming + "/" + intelligentUI.allowEOFClose);
            if (!signature.equals(bound.signature)) {
                bound.view = block(node, color, bound);
                bound.signature = signature;
            }
            View block = bound.view;
            if (chatMessage && ui.chatPresentation != null && (node instanceof Paragraph || node instanceof HtmlBlock && preserveRawHtml)) {
                if (bound.readingBox == null) bound.readingBox = new NativeChatPresentation.ReadingBox(ui.chatPresentation, (TextView) block, true);
                block = bound.readingBox;
            }
            if (documentReading && ui.documentPresentation != null && node instanceof Paragraph) {
                if (bound.readingBox == null) bound.readingBox = new NativeChatPresentation.ReadingBox(ui.documentPresentation, (TextView) block, true);
                block = bound.readingBox;
            }
            if (node instanceof Paragraph && !tight || node instanceof HtmlBlock) element(block, "p");
            if (node instanceof Heading) element(block, "h" + ((Heading) node).getLevel());
            float before = before(node), after = after(node);
            if (node instanceof Paragraph && listItem(parent)) after = tight ? 0 : fontSize * .35f;
            items.add(new NativeMarkdownFlow.Item(block, px(before), px(after)));
            geometryNodes.add(node);
            next.put(key, bound);
            keys.add(key);
        }
        reconcileSelection(state, next, keys, !single && (parent instanceof BlockQuote || listItem(parent) && !tight));
        column.replace(items); state.children = next;
        if (state.geometryCleanup != null) state.geometryCleanup.run();
        state.geometryCleanup = geometry(column, snapshot -> {
            for (int i = 0; i < items.size(); i++) {
                Node node = geometryNodes.get(i);
                float after = formalAfter(node, snapshot);
                if (node instanceof Paragraph && listItem(parent)) after = tight ? 0 : rolePixels("text.body", snapshot) * .35f;
                column.margins(items.get(i), formalBefore(node, snapshot), after);
            }
        });
        return state;
    }

    private static void reconcileSelection(Flow state, Map<String, Bound> next, List<String> keys, boolean edges) {
        List<String> order = new ArrayList<>();
        if (edges && !keys.isEmpty()) order.add("@text:0");
        for (int i = 0; i < keys.size(); i++) {
            order.add(keys.get(i));
            if (edges || i + 1 < keys.size()) order.add("@text:" + order.size());
        }
        Map<String, Integer> positions = new HashMap<>();
        int placed = 0;
        for (int i = 0; i < order.size(); i++) {
            String key = order.get(i);Integer previous = state.positions.get(key);
            // React can move a keyed element past a reused, unkeyed newline text node.
            // Chrome collapses selections in moved DOM subtrees, even if the element survives.
            if (previous != null) {
                if (previous < placed && next.containsKey(key)) clearSelection(next.get(key).view);
                else placed = Math.max(placed, previous);
            }
            positions.put(key, i);
        }
        state.positions = positions;
    }

    private static void clearSelection(View view) {
        if (view instanceof TextView && ((TextView) view).getText() instanceof android.text.Spannable)
            android.text.Selection.removeSelection((android.text.Spannable) ((TextView) view).getText());
        if (view instanceof android.view.ViewGroup) {
            android.view.ViewGroup group = (android.view.ViewGroup) view;
            for (int i = 0; i < group.getChildCount(); i++) clearSelection(group.getChildAt(i));
        }
    }

    private String sourceKey(Node node, int color, boolean tight) {
        // 文档正文分类变化时，内容未变的段落也必须重新绑定角色。
        StringBuilder key = new StringBuilder().append(color).append('/').append(tight).append('/').append(chatPlaintext)
                .append('/').append(node.getClass().getName());
        for (SourceSpan span : node.getSourceSpans()) key.append('\n').append(source, span.getInputIndex() - sourceOffset, span.getInputIndex() - sourceOffset + span.getLength());
        resolvedKey(node, key);
        return key.toString();
    }

    private void resolvedKey(Node node, StringBuilder key) {
        key.append('/').append(node.getClass().getName());
        String value = node instanceof Link ? ((Link) node).getDestination() : node instanceof Image ? ((Image) node).getDestination()
                : node instanceof Text ? ((Text) node).getLiteral() : node instanceof Code ? ((Code) node).getLiteral()
                : node instanceof HtmlInline ? ((HtmlInline) node).getLiteral() : node instanceof HtmlBlock ? ((HtmlBlock) node).getLiteral()
                : node instanceof FencedCodeBlock ? ((FencedCodeBlock) node).getLiteral()
                : node instanceof IndentedCodeBlock ? ((IndentedCodeBlock) node).getLiteral() : "";
        // Reference definitions can change a destination outside the block's own source spans.
        key.append(':').append(value.length()).append(':').append(value);
        if (node instanceof ListBlock) key.append(':').append(((ListBlock) node).isTight());
        if (node instanceof TaskListItemMarker) key.append(':').append(((TaskListItemMarker) node).isChecked());
        if (node instanceof io.noties.markwon.ext.tasklist.TaskListItem)
            key.append(':').append(((io.noties.markwon.ext.tasklist.TaskListItem) node).isDone());
        if (node instanceof TableCell) key.append(':').append(((TableCell) node).getAlignment());
        for (Node child = node.getFirstChild(); child != null; child = child.getNext()) resolvedKey(child, key);
    }

    // ReactMarkdown's generated sibling keys count occurrences of each HTML tag.
    private String kind(Node node, boolean tight) {
        if (node instanceof Paragraph) return tight ? "inline" : "p";
        if (node instanceof HtmlBlock && preserveRawHtml) return "p";
        if (node instanceof Heading) return "h" + ((Heading) node).getLevel();
        if (node instanceof FencedCodeBlock || node instanceof IndentedCodeBlock) return "pre";
        if (node instanceof BlockQuote) return "blockquote";
        if (node instanceof OrderedList) return "ol";
        if (node instanceof BulletList) return "ul";
        if (node instanceof TableBlock) return "table";
        return node instanceof ThematicBreak ? "hr" : "";
    }

    private static <T extends View> T element(T view, String name) {
        view.setTag("markdown:" + name);
        return view;
    }

    /** 样式刷新只改原有 Flow；普通独立 renderer 保持旧入口的度量。 */
    private Runnable geometry(View view, Consumer<NativeAppearanceSnapshot> painter) {
        if (chatMessage && ui.chatPresentation != null) return ui.chatPresentation.paint(view, painter);
        if (documentReading && ui.documentPresentation != null) return ui.documentPresentation.paint(view, painter);
        NativeDomainPresentation domain = NativeDomainPresentation.find(ui);
        return domain == null ? null : domain.paint(view, painter);
    }

    private float rolePixels(String role, NativeAppearanceSnapshot snapshot) {
        return android.util.TypedValue.applyDimension(android.util.TypedValue.COMPLEX_UNIT_SP,
                NativeTypography.resolve(role, snapshot.textSize).fontSizeSp, ui.context.getResources().getDisplayMetrics());
    }

    private float formalBefore(Node node, NativeAppearanceSnapshot snapshot) {
        float body = rolePixels("text.body", snapshot);
        if (node instanceof Heading) return rolePixels(NativeTypography.headingRole(((Heading) node).getLevel()), snapshot) * NativeTypography.spacing("headingBefore");
        if (node instanceof ListBlock) return body * (listItem(node.getParent()) ? .3f : .6f);
        if (node instanceof BlockQuote || node instanceof FencedCodeBlock || node instanceof IndentedCodeBlock) return body * NativeTypography.spacing("paragraph");
        if (node instanceof TableBlock) return body;
        if (node instanceof ThematicBreak) return body * 1.4f;
        return 0;
    }

    private float formalAfter(Node node, NativeAppearanceSnapshot snapshot) {
        float body = rolePixels("text.body", snapshot);
        if (node instanceof Heading) return rolePixels(NativeTypography.headingRole(((Heading) node).getLevel()), snapshot) * NativeTypography.spacing("headingAfter");
        if (node instanceof ListBlock) return body * (listItem(node.getParent()) ? .3f : 1);
        if (node instanceof TableBlock) return body;
        if (node instanceof FencedCodeBlock || node instanceof IndentedCodeBlock) return body * 1.1f;
        if (node instanceof ThematicBreak) return body * 1.4f;
        return body * NativeTypography.spacing("paragraph");
    }

    private float before(Node node) {
        if (node instanceof Heading) return fontSize * headingScale((Heading) node) * 1.2f;
        if (node instanceof ListBlock) return fontSize * (listItem(node.getParent()) ? .3f : .6f);
        if (node instanceof BlockQuote || node instanceof FencedCodeBlock || node instanceof IndentedCodeBlock) return fontSize * .9f;
        if (node instanceof TableBlock) return fontSize;
        if (node instanceof ThematicBreak) return fontSize * 1.4f;
        return 0;
    }

    private float after(Node node) {
        if (node instanceof Heading) return fontSize * headingScale((Heading) node) * .55f;
        if (node instanceof ListBlock) return fontSize * (listItem(node.getParent()) ? .3f : 1);
        if (node instanceof TableBlock) return fontSize;
        if (node instanceof FencedCodeBlock || node instanceof IndentedCodeBlock) return fontSize * 1.1f;
        if (node instanceof ThematicBreak) return fontSize * 1.4f;
        return fontSize * .9f;
    }

    private float headingScale(Heading node) {
        if (wikiQuestion && node.getLevel() <= 3) return (node.getLevel() == 1 ? 20f : node.getLevel() == 2 ? 17f : 15f) / fontSize;
        return node.getLevel() == 1 ? 1.65f : node.getLevel() == 2 ? 1.4f : node.getLevel() == 3 ? 1.18f : 1;
    }

    private View block(Node node, int color, Bound bound) {
        if (node instanceof Paragraph || node instanceof Heading || node instanceof HtmlBlock && preserveRawHtml) {
            return inline(node, color, (TextView) bound.view);
        }
        if (node instanceof FencedCodeBlock || node instanceof IndentedCodeBlock) {
            String literal = node instanceof FencedCodeBlock ? ((FencedCodeBlock) node).getLiteral()
                    : ((IndentedCodeBlock) node).getLiteral();
            String info = node instanceof FencedCodeBlock ? ((FencedCodeBlock) node).getInfo() : "";
            NativeCodeBlock code = bound.view == null ? new NativeCodeBlock(ui, color, codeContainerSize) : (NativeCodeBlock) bound.view;
            Integer index = interactiveBlocks.get(node);
            String closed = index == null ? "invalid" : NativeIUIContext.fenceState(node, source, sourceOffset);
            boolean complete = intelligentUI != null && (closed.equals("newline") || closed.equals("eof") && intelligentUI.allowEOFClose);
            NativeIUIContext context = index != null && !closed.equals("invalid") && intelligentUI != null && (complete || intelligentUI.streaming) ? intelligentUI : null;
            code.bindIntelligentUI(context, index == null ? "" : NativeIUIContext.blockId(node, index), !complete);
            code.bind(info, literal);
            return code;
        }
        if (node instanceof BlockQuote) {
            bound.flow = blocks(node, ui.muted, false, bound.flow);
            NativeMarkdownFlow contents = bound.flow.view;
            contents.collapseTop = contents.collapseBottom = false;
            contents.inset(px(3 + fontSize), px(fontSize * .25f), 0, px(fontSize * .25f));
            contents.leftBorder(px(3), ui.borderStrong);
            if (bound.geometryCleanup != null) bound.geometryCleanup.run();
            bound.geometryCleanup = geometry(contents, snapshot -> {
                float body = rolePixels("text.body", snapshot);
                contents.inset(px(3) + body, body * .25f, 0, body * .25f);
                WebPalette palette = new WebPalette(snapshot.dark);
                contents.leftBorder(px(3), snapshot.moreContrast ? palette.text : palette.borderStrong);
            });
            return element(contents, "blockquote");
        }
        if (node instanceof ListBlock) return list((ListBlock) node, color, bound);
        if (node instanceof TableBlock) return table(node, color, bound);
        if (node instanceof ThematicBreak) {
            if (bound.view != null) return bound.view;
            View rule = new View(ui.context) {
                @Override protected void onMeasure(int width, int height) { setMeasuredDimension(MeasureSpec.getSize(width), ui.dp(1)); }
            };
            rule.setBackgroundColor(ui.line);
            return element(rule, "hr");
        }
        return null;
    }

    private static boolean listItem(Node node) {
        return node instanceof ListItem || node instanceof io.noties.markwon.ext.tasklist.TaskListItem;
    }

    /** 原生 CommonMark marker 与 Markwon 替代 ListItem 的节点保留同一任务语义。 */
    private static Boolean taskChecked(Node item) {
        if (item instanceof io.noties.markwon.ext.tasklist.TaskListItem)
            return ((io.noties.markwon.ext.tasklist.TaskListItem) item).isDone();
        for (Node child = item.getFirstChild(); child != null; child = child.getNext())
            if (child instanceof TaskListItemMarker) return ((TaskListItemMarker) child).isChecked();
        return null;
    }

    private View list(ListBlock list, int color, Bound bound) {
        NativeMarkdownFlow column = bound.view == null ? new NativeMarkdownFlow(ui) : (NativeMarkdownFlow) bound.view;
        Map<String, Bound> next = new HashMap<>();
        List<NativeMarkdownFlow.Item> rows = new ArrayList<>();
        boolean ordered = list instanceof OrderedList;
        int depth = 1;
        for (Node parent = list.getParent(); parent != null; parent = parent.getParent()) if (parent instanceof ListBlock) depth++;
        String style = ordered ? "decimal" : depth == 1 ? "disc" : depth == 2 ? "circle" : "square";
        boolean tasks = false;
        for (Node item = list.getFirstChild(); item != null; item = item.getNext())
            if (taskChecked(item) != null) tasks = true;
        column.inset(tasks ? 0 : px(fontSize * 1.7f), 0, 0, 0);
        int number = list instanceof OrderedList ? ((OrderedList) list).getMarkerStartNumber() : 0;
        int index = 0;
        for (Node item = list.getFirstChild(); item != null; item = item.getNext()) {
            String key = "li:" + index++;
            Bound rowState = bound.children.getOrDefault(key, new Bound());
            Boolean task = taskChecked(item);
            rowState.flow = blocks(item, color, list.isTight(), rowState.flow);
            NativeMarkdownListItem row = rowState.view == null ? new NativeMarkdownListItem(ui, rowState.flow.view, px(fontSize * 1.7f)) : (NativeMarkdownListItem) rowState.view;
            row.markerType = tasks ? "none" : style;
            rowState.checked = Boolean.TRUE.equals(task);
            String marker = task != null ? "task" : tasks ? "none" : ordered ? "number:" + number : style;
            if (!marker.equals(rowState.marker) && task != null) {
                final Bound checkedState = rowState;
                android.widget.FrameLayout mark = new android.widget.FrameLayout(ui.context) {
                    @Override public void onInitializeAccessibilityNodeInfo(android.view.accessibility.AccessibilityNodeInfo info) {
                        super.onInitializeAccessibilityNodeInfo(info);
                        info.setClassName(android.widget.CheckBox.class.getName());
                        info.setCheckable(true); info.setChecked(checkedState.checked); info.setEnabled(false);
                    }
                };
                mark.setBackground(NativeCheckbox.inlineGlyph(ui, () -> checkedState.checked));
                mark.setEnabled(false);
                mark.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_YES);
                row.task(element(mark, "input"), ui.dp(NativeCheckbox.INLINE_SIZE), ui.dp(20));
            } else if (!marker.equals(rowState.marker) && !tasks) {
                if (ordered) {
                    TextView bullet = ui.text(number + ".", fontSize, color);
                    ui.cssLineHeight(bullet, lineHeight); ui.preciseText(bullet, true);
                    bullet.setSingleLine(true); bullet.setHorizontallyScrolling(true);
                    bullet.setGravity(Gravity.END); bullet.setPadding(0, 0, ui.dp(4), 0);
                    if (chatMessage && ui.chatPresentation != null) {
                        ui.chatPresentation.text(bullet, "text.body", true);
                        ui.chatPresentation.textColor(bullet, color == ui.muted ? "muted" : "text");
                    }
                    if (documentReading && ui.documentPresentation != null) {
                        ui.documentPresentation.text(bullet, "text.body", true);
                        ui.documentPresentation.textColor(bullet, color == ui.muted ? "muted" : "text");
                    }
                    NativeDomainPresentation domain = NativeDomainPresentation.find(ui);
                    if (domain != null) { domain.text(bullet, "text.body"); domain.textColor(bullet, color == ui.muted ? "muted" : "text"); }
                    row.marker(bullet);
                } else {
                    NativeMarkdownBullet bullet = new NativeMarkdownBullet(ui, px(fontSize), px(fontSize * lineHeight), style, color);
                    if (chatMessage && ui.chatPresentation != null) ui.chatPresentation.paint(bullet, snapshot -> {
                        float size = android.util.TypedValue.applyDimension(android.util.TypedValue.COMPLEX_UNIT_SP,
                                NativeTypography.resolve("text.body", snapshot.textSize).fontSizeSp, ui.context.getResources().getDisplayMetrics());
                        bullet.update(size, size * NativeTypography.readingSpacing(snapshot.preferences.value("reading", "reading_spacing")),
                                ui.chatPresentation.color(color == ui.muted ? "muted" : "text"));
                    });
                    if (documentReading && ui.documentPresentation != null) ui.documentPresentation.paint(bullet, snapshot -> {
                        float size = android.util.TypedValue.applyDimension(android.util.TypedValue.COMPLEX_UNIT_SP,
                                NativeTypography.resolve("text.body", snapshot.textSize).fontSizeSp, ui.context.getResources().getDisplayMetrics());
                        WebPalette palette = new WebPalette(snapshot.dark);
                        bullet.update(size, size * NativeTypography.readingSpacing(snapshot.preferences.value("reading", "reading_spacing")),
                                color == ui.muted && !snapshot.moreContrast ? palette.muted : palette.text);
                    });
                    NativeDomainPresentation domain = NativeDomainPresentation.find(ui);
                    if (domain != null) domain.paint(bullet, snapshot -> {
                        float size = rolePixels("text.body", snapshot);
                        bullet.update(size, size * NativeTypography.readingSpacing(snapshot.preferences.value("reading", "reading_spacing")),
                                NativeDomainPresentation.color(snapshot, color == ui.muted ? "muted" : "text"));
                    });
                    row.marker(bullet);
                }
            } else if (!marker.equals(rowState.marker)) row.marker(null);
            if (task != null) row.refreshMarker();
            rowState.marker = marker; rowState.view = row; next.put(key, rowState);
            rows.add(new NativeMarkdownFlow.Item(element(row, "li"), px(fontSize * .25f), px(fontSize * .25f)));
            if (ordered) number++;
        }
        column.replace(rows); bound.children = next;
        if (bound.geometryCleanup != null) bound.geometryCleanup.run();
        boolean taskList = tasks;
        bound.geometryCleanup = geometry(column, snapshot -> {
            float body = rolePixels("text.body", snapshot);
            column.inset(taskList ? 0 : body * 1.7f, 0, 0, 0);
            for (NativeMarkdownFlow.Item item : rows) {
                column.margins(item, body * NativeTypography.spacing("listItem"), body * NativeTypography.spacing("listItem"));
                ((NativeMarkdownListItem) item.view).markerWidth(body * 1.7f);
            }
        });
        return element(column, list instanceof OrderedList ? "ol" : "ul");
    }

    private View table(Node node, int color, Bound bound) {
        NativeMarkdownTable table = bound.view == null ? new NativeMarkdownTable(ui) : (NativeMarkdownTable) ((HorizontalScrollView) bound.view).getChildAt(0);
        Map<String, Bound> next = new HashMap<>();
        List<NativeMarkdownTable.Row> rows = new ArrayList<>();
        for (Node section = node.getFirstChild(); section != null; section = section.getNext()) {
            int rowIndex = 0;
            for (Node row = section.getFirstChild(); row != null; row = row.getNext()) {
                String rowKey = section.getClass().getName() + ":" + rowIndex++;
                Bound rowState = bound.children.getOrDefault(rowKey, new Bound());
                NativeMarkdownTable.Row cells = rowState.view == null ? new NativeMarkdownTable.Row(ui) : (NativeMarkdownTable.Row) rowState.view;
                Map<String, Bound> nextCells = new HashMap<>();
                List<TextView> texts = new ArrayList<>();
                int cellIndex = 0;
                for (Node cell = row.getFirstChild(); cell != null; cell = cell.getNext()) {
                    if (!(cell instanceof TableCell)) continue;
                    TableCell value = (TableCell) cell;
                    String cellKey = (value.isHeader() ? "th:" : "td:") + cellIndex++;
                    Bound cellState = rowState.children.getOrDefault(cellKey, new Bound());
                    String signature = sourceKey(cell, color, false) + "/" + value.getAlignment();
                    TextView text = (TextView) cellState.view;
                    if (!signature.equals(cellState.signature)) {
                        TextView prepared = preparedCells.remove(cell);
                        text = prepared == null ? inline(cell, color, text) : prepared;
                        text.setGravity(Gravity.CENTER_VERTICAL | (value.getAlignment() == TableCell.Alignment.RIGHT ? Gravity.END
                                : value.getAlignment() == TableCell.Alignment.CENTER || value.isHeader() && value.getAlignment() == null
                                ? Gravity.CENTER_HORIZONTAL : Gravity.START));
                        cellState.signature = signature; cellState.view = text;
                    }
                    texts.add(element(text, value.isHeader() ? "th" : "td")); nextCells.put(cellKey, cellState);
                }
                cells.cells(texts); rowState.view = cells; rowState.children = nextCells; next.put(rowKey, rowState);
                rows.add(element(cells, "tr"));
            }
        }
        table.rows(rows); bound.children = next;
        return bound.view == null ? element(horizontal(element(table, "table")), "table-scroll") : bound.view;
    }

    private HorizontalScrollView horizontal(View child) {
        HorizontalScrollView scroll = new MarkdownScroll(ui, child);
        scroll.setHorizontalScrollBarEnabled(false);
        scroll.addView(child, new android.widget.FrameLayout.LayoutParams(-2, -2));
        return scroll;
    }

    private static final class MarkdownScroll extends HorizontalScrollView implements NativeMarkdownFlowBox {
        private final View content;
        MarkdownScroll(NativeUi ui, View content) { super(ui.context); this.content = content; }
        @Override protected void onMeasure(int width, int height) {
            if (content instanceof NativeMarkdownTable) ((NativeMarkdownTable) content).availableWidth(MeasureSpec.getSize(width));
            super.onMeasure(width, height);
        }
        @Override public float cssHeight() { return NativeMarkdownFlow.contentHeight(content); }
        @Override public void roundingOffset(float x, float y) {
            if (content instanceof NativeMarkdownFlowBox) ((NativeMarkdownFlowBox) content).roundingOffset(x, y);
        }
        @Override public void layoutRounding() {
            if (content instanceof NativeMarkdownFlowBox) ((NativeMarkdownFlowBox) content).layoutRounding();
        }
    }

    private TextView inline(Node parent, int color, TextView text) {
        boolean fresh = text == null;
        if (fresh) text = ui.text("", fontSize, color);
        inlineView = text;
        if (fresh) {
            ui.preciseText(text, true);
            if (parent instanceof Heading) {
                float size = fontSize * headingScale((Heading) parent);
                ui.typography(text, Math.round(size), color, 650);
                text.setTextSize(size);
                text.setLetterSpacing(-.02f);
            } else if (parent instanceof TableCell) {
                TableCell cell = (TableCell) parent;
                if (cell.isHeader()) ui.typography(text, 13, color, 650);
                text.setTextSize(fontSize * .92f);
                text.setPadding(ui.dp(12), ui.dp(7), ui.dp(12), ui.dp(8));
                text.setBackgroundColor(cell.isHeader() ? ui.soft : 0x00000000);
            }
            text.setBreakStrategy(android.graphics.text.LineBreaker.BREAK_STRATEGY_SIMPLE);
            text.setHyphenationFrequency(android.text.Layout.HYPHENATION_FREQUENCY_NONE);
            // These platform setters call setText themselves. Configure the empty view first,
            // so CJK fallback spans and selectable documents are built only once per block.
            text.setTextIsSelectable(true);
            text.setMovementMethod(LinkMovementMethod.getInstance());
            if (parent instanceof TableCell) NativeCssWrap.install(text);
        }
        SpannableStringBuilder out = new SpannableStringBuilder();
        boolean oldWhitespace = normalWhitespace;
        normalWhitespace = !(parent instanceof Paragraph) || listItem(parent.getParent())
                && parent.getParent().getParent() instanceof ListBlock && ((ListBlock) parent.getParent().getParent()).isTight();
        if (parent instanceof HtmlBlock) out.append(((HtmlBlock) parent).getLiteral());
        else appendChildren(parent, out, true);
        normalWhitespace = oldWhitespace;
        float multiplier = inlineLineHeight(text, out, parent instanceof Heading ? 1.4f : lineHeight);
        float density = ui.context.getResources().getDisplayMetrics().density;
        float box = NativeUi.cssLineBox(text.getTextSize(), multiplier, density);
        if (fresh || ((NativeTextView) text).lineBox != box) ui.cssLineHeight(text, multiplier);
        if (fresh) text.setText(out); else ((NativeTextView) text).bindMarkdownText(out);
        if (chatMessage && ui.chatPresentation != null && !(parent instanceof TableCell)) {
            String role = parent instanceof Heading ? NativeTypography.headingRole(((Heading) parent).getLevel()) : "text.body";
            boolean reading = parent instanceof Paragraph || parent instanceof HtmlBlock && preserveRawHtml;
            // 度量更新保留现有文字和选区，不重新解析或重建交互业务上下文。
            ui.chatPresentation.text(text, role, reading, null, null);
            if (reading) ui.chatPresentation.textColor(text, color == ui.muted ? "muted" : "text");
        }
        if (documentReading && ui.documentPresentation != null && !(parent instanceof TableCell)) {
            String role = parent instanceof Heading ? NativeTypography.headingRole(((Heading) parent).getLevel()) : "text.body";
            ui.documentPresentation.text(text, role, parent instanceof Paragraph);
            ui.documentPresentation.textColor(text, color == ui.muted ? "muted" : "text");
            if (parent instanceof Heading) androidx.core.view.ViewCompat.setAccessibilityHeading(text, true);
        }
        NativeDomainPresentation domain = NativeDomainPresentation.find(ui);
        if (domain != null && !(parent instanceof TableCell)) {
            domain.text(text, parent instanceof Heading ? NativeTypography.headingRole(((Heading) parent).getLevel()) : "text.body");
            domain.textColor(text, color == ui.muted ? "muted" : "text");
        }
        return text;
    }

    static float inlineLineHeight(TextView view, Spanned text, float requested) {
        float density = view.getResources().getDisplayMetrics().density;
        android.text.TextPaint base = new android.text.TextPaint(view.getPaint());
        // Span 的绝对字号是 px；先按实际 Paint 应用 span，再统一换算为 CSS dp。
        Paint.FontMetrics strut = base.getFontMetrics();
        float ascent = Math.round(-strut.ascent / density), descent = Math.round(strut.descent / density), leading = 0;
        for (Object span : text.getSpans(0, text.length(), Object.class)) {
            if (!(span instanceof InlineCode) && !(span instanceof NativeInlineCodeBackground)) continue;
            int start = text.getSpanStart(span), end = text.getSpanEnd(span);
            android.text.TextPaint run = new android.text.TextPaint(base);
            for (android.text.style.MetricAffectingSpan style : text.getSpans(start, start + 1, android.text.style.MetricAffectingSpan.class))
                style.updateMeasureState(run);
            float padding;
            if (span instanceof InlineCode) {
                float sourceSize = run.getTextSize();
                run.set(((InlineCode) span).paint(run));
                padding = sourceSize / density * .15f + .5f; // 使用最终文字范围的 padding，并包含 1dp 边框。
            } else padding = run.getTextSize() / density * .15f;
            Paint.FontMetrics font = run.getFontMetrics();
            android.graphics.Rect ink = new android.graphics.Rect();
            String literal = text.subSequence(start, end).toString();
            run.getTextBounds(literal, 0, literal.length(), ink);
            // Compact progress/detail paragraphs use a 1.2em strut. Reserve enough
            // leading on both sides of its baseline for code, including fallback ink,
            // padding and border; TextView clips drawing to the first/last line box.
            leading = Math.max(leading, Math.max(-Math.min(font.ascent, ink.top) / density + padding - ascent,
                    Math.max(font.descent, ink.bottom) / density + padding - descent));
        }
        if (leading <= 0) return requested;
        float usedSize = (float) Math.floor(base.getTextSize() / density * 64) / 64;
        // Keep the minimum after CSS line-height quantization to 1/64px.
        return Math.max(requested, (ascent + descent + 2 * (float) Math.ceil(leading) + 1f / 64) / usedSize);
    }

    private void appendChildren(Node parent, SpannableStringBuilder out, boolean autolinks) {
        for (Node node = parent.getFirstChild(); node != null; node = node.getNext()) append(node, out, autolinks);
    }

    private void append(Node node, SpannableStringBuilder out, boolean autolinks) {
        int start = out.length();
        if (node instanceof NativeCodexFileCitation) {
            NativeCodexFileCitation file = (NativeCodexFileCitation) node;
            boolean nested = false;
            for (Node parent = node.getParent(); parent != null; parent = parent.getParent())
                if (parent instanceof Link || parent instanceof Image) { nested = true; break; }
            out.append(nested ? file.source : file.name);
            if (!preview && !nested) link(out, file.path.replace('\\', '/'), start, out.length());
        } else if (node instanceof Text) {
            String literal = ((Text) node).getLiteral();
            if (autolinks && !preview && appendLiteralLinks(node, out)) return;
            if (normalWhitespace) literal = literal.replaceAll("[ \\t\\r\\n\\f]+", " ");
            out.append(preview ? literal.replaceAll("\\s+", " ") : literal);
        } else if (node instanceof Code) {
            String literal = ((Code) node).getLiteral();
            out.append(literal);
            // A ReplacementSpan is atomic; long code must remain line-breakable like CSS break-spaces.
            if (out.length() - start <= 18) span(out, new InlineCode(ui, literal,
                    chatMessage || documentReading ? NativeCodePresentation.sizePx(inlineView, NativeCodePresentation.snapshot(ui)) : null), start, out.length());
            else {
                span(out, new android.text.style.TypefaceSpan("monospace"), start, out.length());
                span(out, chatMessage || documentReading ? new NativeCodePresentation.InlineMetrics(
                        NativeCodePresentation.sizePx(inlineView, NativeCodePresentation.snapshot(ui)))
                        : new android.text.style.RelativeSizeSpan(.88f), start, out.length());
                span(out, new NativeInlineCodeBackground(ui), start, out.length());
            }
        } else if (preview && (node instanceof FencedCodeBlock || node instanceof IndentedCodeBlock)) {
            out.append(node instanceof FencedCodeBlock ? ((FencedCodeBlock) node).getLiteral() : ((IndentedCodeBlock) node).getLiteral());
            span(out, new android.text.style.TypefaceSpan("monospace"), start, out.length());
            out.append(' ');
        } else if (node instanceof SoftLineBreak) out.append(preview || normalWhitespace ? ' ' : '\n');
        else if (node instanceof HardLineBreak) {
            // React emits <br> plus a newline, which pre-wrap paragraphs preserve as a second break.
            out.append(preview ? " " : normalWhitespace ? "\n" : "\n\n");
        } else if (preview && node instanceof ThematicBreak) out.append(' ');
        else if (node instanceof HtmlInline || node instanceof HtmlBlock) {
            if (preserveRawHtml) out.append(node instanceof HtmlInline ? ((HtmlInline) node).getLiteral() : ((HtmlBlock) node).getLiteral());
        }
        else if (node instanceof TaskListItemMarker) return;
        else {
            appendChildren(node, out, autolinks && !(node instanceof Link || node instanceof Image));
            if (node instanceof StrongEmphasis || preview && node instanceof Heading) span(out, new StyleSpan(Typeface.BOLD), start, out.length());
            if (node instanceof Emphasis) span(out, new StyleSpan(Typeface.ITALIC), start, out.length());
            if (node instanceof Strikethrough) span(out, new StrikethroughSpan(), start, out.length());
            if (node instanceof Link && !preview) link(out, ((Link) node).getDestination(), start, out.length());
            if (node instanceof Image) {
                String url = ((Image) node).getDestination();
                if (out.length() == start && !preview) out.append(url);
                if (!preview) link(out, url, start, out.length());
            }
            if (preview && (node instanceof Paragraph || node instanceof Heading || node instanceof ListItem
                    || node instanceof BlockQuote || node instanceof TableCell)) out.append(' ');
        }
    }

    private boolean appendLiteralLinks(Node node, SpannableStringBuilder out) {
        StringBuilder raw = new StringBuilder();
        for (SourceSpan span : node.getSourceSpans()) raw.append(source, span.getInputIndex() - sourceOffset, span.getInputIndex() - sourceOffset + span.getLength());
        String value = raw.toString();
        List<NativeGfmLinks.Link> links = NativeGfmLinks.find(value);
        if (links.isEmpty()) return false;
        int cursor = 0;
        for (NativeGfmLinks.Link literal : links) {
            String before = Escaping.unescapeString(value.substring(cursor, literal.start));
            out.append(normalWhitespace ? before.replaceAll("[ \\t\\r\\n\\f]+", " ") : before);
            int start = out.length();
            out.append(value, literal.start, literal.end);
            link(out, literal.target, start, out.length());
            cursor = literal.end;
        }
        String after = Escaping.unescapeString(value.substring(cursor));
        out.append(normalWhitespace ? after.replaceAll("[ \\t\\r\\n\\f]+", " ") : after);
        return true;
    }

    private void link(SpannableStringBuilder out, String target, int start, int end) {
        if (!NativeExternalLink.inline(target)) return;
        String address = NativeGfmLinks.normalize(target);
        span(out, new NativeMarkdownLink(inlineView, ui.primary, address, open), start, end);
    }

    private static void span(SpannableStringBuilder text, Object span, int start, int end) {
        if (end > start) text.setSpan(span, start, end, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
    }

    static final class InlineCode extends ReplacementSpan {
        private final NativeUi ui;
        private final String literal;
        final Float size;
        InlineCode(NativeUi ui, String literal, Float size) { this.ui = ui; this.literal = literal; this.size = size; }
        InlineCode withSize(float size) { return new InlineCode(ui, literal, size); }
        Paint paint(Paint original) {
            Paint paint = new Paint(original);
            paint.setTypeface(size == null ? Typeface.MONOSPACE : Typeface.create(Typeface.MONOSPACE,
                    original.getTypeface() == null ? Typeface.NORMAL : original.getTypeface().getStyle()));
            paint.setTextSize(size == null ? original.getTextSize() * .88f : size);
            return paint;
        }
        @Override public int getSize(Paint original, CharSequence text, int start, int end, Paint.FontMetricsInt metrics) {
            Paint code = paint(original);
            return Math.round(code.measureText(literal) + original.getTextSize() * .7f);
        }
        @Override public void draw(Canvas canvas, CharSequence text, int start, int end, float x, int top, int y, int bottom, Paint original) {
            Paint code = paint(original);
            float width = getSize(original, text, start, end, null);
            float padding = original.getTextSize() * .15f;
            float above = y + code.ascent() - padding, below = y + code.descent() + padding;
            code.setColor(ui.soft);
            canvas.drawRoundRect(x, above, x + width, below, ui.dp(5), ui.dp(5), code);
            code.setStyle(Paint.Style.STROKE);
            code.setStrokeWidth(ui.dp(1));
            code.setColor(ui.line);
            canvas.drawRoundRect(x, above, x + width, below, ui.dp(5), ui.dp(5), code);
            code.setStyle(Paint.Style.FILL);
            code.setColor(original.getColor());
            if (text instanceof Spanned) for (NativeMarkdownLink link : ((Spanned) text).getSpans(start, end, NativeMarkdownLink.class)) {
                link.code(canvas, x + original.getTextSize() * .35f, x + width - original.getTextSize() * .35f, y);
                code.setColor(link.color());
            }
            // BoringLayout ellipsizes a measured buffer whose replacement runs contain U+FFFC.
            // Keep the parsed code literal so single-line previews never paint those placeholders.
            canvas.drawText(literal, x + original.getTextSize() * .35f, y, code);
        }
    }
}
