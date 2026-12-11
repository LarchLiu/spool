package com.cloudgeek.spool.android;

import java.util.ArrayList;
import java.util.List;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.commonmark.node.*;
import org.commonmark.parser.Parser;

/** Preserve complete raw SVG documents without changing existing code samples. */
final class NativeUserMarkdown {
    private static final Pattern OPEN = Pattern.compile("<svg(?=[\\s/>])", Pattern.CASE_INSENSITIVE);
    private static final Pattern CLOSE = Pattern.compile("</svg\\s*>", Pattern.CASE_INSENSITIVE);
    private static final Pattern TICKS = Pattern.compile("`+");

    static String source(String source, Parser parser) {
        Matcher opening = OPEN.matcher(source);
        if (!opening.find()) return source;
        List<int[]> code = new ArrayList<>();
        collect(parser.parse(source), code);
        StringBuilder result = new StringBuilder();
        int cursor = 0, scan = 0, codeIndex = 0;
        while (opening.find(scan)) {
            int start = opening.start();
            scan = opening.end();
            while (codeIndex < code.size() && code.get(codeIndex)[1] <= start) codeIndex++;
            if (codeIndex < code.size() && code.get(codeIndex)[0] <= start) continue;
            int escapes = 0;
            for (int i = start - 1; i >= 0 && source.charAt(i) == '\\'; i--) escapes++;
            if (escapes % 2 != 0) continue;
            Matcher closing = CLOSE.matcher(source);
            // 后面没有闭合标签时，后续 opening 也不可能找到。
            if (!closing.find(scan)) break;
            int stop = closing.end();
            String svg = source.substring(start, stop);
            int length = 3;
            Matcher ticks = TICKS.matcher(svg);
            while (ticks.find()) length = Math.max(length, ticks.end() - ticks.start() + 1);
            String fence = "`".repeat(length);
            result.append(source, cursor, start).append("\n\n").append(fence).append("svg\n")
                    .append(svg).append('\n').append(fence).append("\n\n");
            cursor = scan = stop;
        }
        return cursor == 0 ? source : result.append(source.substring(cursor)).toString();
    }

    private static void collect(Node node, List<int[]> code) {
        if (node instanceof Code || node instanceof FencedCodeBlock || node instanceof IndentedCodeBlock) {
            List<SourceSpan> spans = node.getSourceSpans();
            if (!spans.isEmpty()) {
                SourceSpan first = spans.get(0), last = spans.get(spans.size() - 1);
                code.add(new int[] {first.getInputIndex(), last.getInputIndex() + last.getLength()});
            }
        } else for (Node child = node.getFirstChild(); child != null; child = child.getNext()) collect(child, code);
    }
}
