package com.cloudgeek.spool.android;

import android.content.Context;
import java.util.UUID;
import org.commonmark.node.FencedCodeBlock;
import org.commonmark.node.Node;
import org.commonmark.node.SourceSpan;
import org.json.JSONArray;

/** 可执行入口的宿主身份；普通 Markdown 不创建或加载引擎。 */
final class NativeIUIContext {
    static final class Owner {
        private final Context context;
        private final String id = UUID.randomUUID().toString();
        private NativeIUIHost host;
        private int generation;
        private String identity = "";
        Owner(Context context) { this.context = context; }
        void identity(String value) { if (!identity.equals(value)) { reset(); identity = value; } }
        NativeIUIContext scope(String kind, boolean streaming, String... identities) {
            return scope(kind, streaming, !streaming, identities);
        }
        NativeIUIContext scope(String kind, boolean streaming, boolean allowEOFClose, String... identities) {
            JSONArray key = new JSONArray().put(id).put(generation).put(kind);
            for (String value : identities) key.put(digest(value));
            return new NativeIUIContext(this, generation, key.toString(), kind.equals("doc") ? "doc" : "ai", streaming, allowEOFClose);
        }
        NativeIUIHost host() { if (host == null) host = new NativeIUIHost(context); return host; }
        void reset() { generation++; if (host != null) { host.close(); host = null; } }
        void disposeScope(String scope) { if (host != null) host.disposeScope(scope); }
    }
    final Owner owner;
    final String scopeId, sourceKind;
    final boolean streaming, allowEOFClose;
    private final int generation;
    private NativeIUIContext(Owner owner, int generation, String scopeId, String sourceKind, boolean streaming, boolean allowEOFClose) {
        this.owner = owner; this.generation = generation; this.scopeId = scopeId; this.sourceKind = sourceKind; this.streaming = streaming; this.allowEOFClose = allowEOFClose;
    }
    boolean valid() { return owner.generation == generation; }
    boolean sameScope(NativeIUIContext other) { return other != null && scopeId.equals(other.scopeId); }

    /** 使用真实围栏和绝对起始位置；嵌套、缩进代码以及恢复节点不获执行权限。 */
    static String fenceState(Node node, String markdown, int offset) {
        if (!(node instanceof FencedCodeBlock) || node.getSourceSpans().isEmpty()) return "invalid";
        SourceSpan first = node.getSourceSpans().get(0), last = node.getSourceSpans().get(node.getSourceSpans().size() - 1);
        int start = first.getInputIndex() - offset, end = last.getInputIndex() - offset + last.getLength();
        if (start < 0 || end <= start || end > markdown.length()) return "invalid";
        String raw = markdown.substring(start, end);
        int openEnd = raw.indexOf('\n');
        if (openEnd < 0) return "invalid";
        java.util.regex.Matcher opening = java.util.regex.Pattern.compile("^ {0,3}(`{3,}|~{3,})([^\\r\\n]*)\\r?$").matcher(raw.substring(0, openEnd));
        if (!opening.matches()) return "invalid";
        String fence = opening.group(1), info = opening.group(2);
        if (fence.charAt(0) == '`' && info.indexOf('`') >= 0 || !NativeCodeBlock.isInteractiveUi(NativeCodeBlock.languageToken(info))) return "invalid";
        String trimmed = raw.endsWith("\n") ? raw.substring(0, raw.length() - 1) : raw;
        int lastBreak = trimmed.lastIndexOf('\n');
        if (lastBreak < openEnd) return "open";
        String tail = trimmed.substring(lastBreak + 1).replaceFirst("\\r$", "");
        String close = "^ {0,3}" + (fence.charAt(0) == '`' ? "`" : "~") + "{" + fence.length() + ",}[ \\t]*$";
        if (!tail.matches(close)) return "open";
        return raw.endsWith("\n") || end < markdown.length() && markdown.charAt(end) == '\n'
                || end + 1 < markdown.length() && markdown.charAt(end) == '\r' && markdown.charAt(end + 1) == '\n' ? "newline" : "eof";
    }
    private static String digest(String value) {
        try {
            // 对 UTF-16 单元散列，保留 lone surrogate 与替换字符的身份差异；只发送有界摘要。
            java.security.MessageDigest hash = java.security.MessageDigest.getInstance("SHA-256");
            byte[] chunk = new byte[4096]; int used = 0;
            for (int i = 0; i < value.length(); i++) {
                char unit = value.charAt(i); chunk[used++] = (byte) (unit >>> 8); chunk[used++] = (byte) unit;
                if (used == chunk.length) { hash.update(chunk); used = 0; }
            }
            if (used > 0) hash.update(chunk, 0, used);
            StringBuilder result = new StringBuilder();
            for (byte unit : hash.digest()) result.append(Character.forDigit((unit >>> 4) & 15, 16)).append(Character.forDigit(unit & 15, 16));
            return result.toString();
        } catch (java.security.NoSuchAlgorithmException impossible) { throw new IllegalStateException(impossible); }
    }
    static String blockId(Node node, int index) {
        // 序号只计算顶层 IUI；源码增长不能改变这一身份。
        return "iui:" + index;
    }
}
