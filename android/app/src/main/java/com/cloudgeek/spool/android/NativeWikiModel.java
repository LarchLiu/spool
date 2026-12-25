package com.cloudgeek.spool.android;

import java.util.*;
import java.util.regex.*;
import org.json.*;

/** Wiki plugin's disposable index, derived exclusively from one reader bundle. */
final class NativeWikiModel {
    static final class Ref {
        final String path; final int line;
        Ref(String path, int line) { this.path = path; this.line = line; }
        String value() { return path + (line > 0 ? ":" + line : ""); }
    }
    static Ref reference(String text) {
        Matcher match = Pattern.compile("^([^\\s:]+?)(?::(\\d+)(?:-\\d+)?)?$").matcher(text.trim());
        if (!match.matches()) return null;
        String path = match.group(1);
        if (path.startsWith("/") || path.matches(".*[\\\\?#\\x00-\\x1f].*") || Arrays.asList(path.split("/", -1)).stream().anyMatch(p -> p.isEmpty() || p.equals("..") || p.equals("."))) return null;
        try { return new Ref(path, match.group(2) == null ? 0 : Integer.parseInt(match.group(2))); } catch (NumberFormatException error) { return null; }
    }
    static String resolve(String current, String href) {
        try {
            String value = java.net.URLDecoder.decode(href.replace("+", "%2B"), "UTF-8").split("#", 2)[0];
            if (value.matches("^[a-zA-Z][a-zA-Z0-9+.-]*:.*") || value.startsWith("/") || value.contains("\\")) return "";
            if (value.isEmpty()) return current;
            List<String> parts = new ArrayList<>(Arrays.asList(current.split("/"))); parts.remove(parts.size() - 1);
            for (String part : value.split("/")) {
                if (part.equals("..")) { if (parts.isEmpty()) return ""; parts.remove(parts.size() - 1); }
                else if (!part.isEmpty() && !part.equals(".")) parts.add(part);
            }
            String path = String.join("/", parts); return path.endsWith(".md") ? path : "";
        } catch (Exception error) { return ""; }
    }
    static LinkedHashMap<String, JSONObject> documents(JSONObject bundle) {
        LinkedHashMap<String, JSONObject> result = new LinkedHashMap<>();
        JSONArray docs = bundle.optJSONArray("documents");
        if (docs != null) for (int i = 0; i < docs.length(); i++) { JSONObject d = docs.optJSONObject(i); if (d != null) result.put(d.optString("path"), d); }
        List<String> paths = new ArrayList<>(result.keySet());
        paths.sort(Comparator.comparingInt((String p) -> p.equals("index.md") ? 0 : p.equals("overview.md") ? 1 : p.contains("/") ? 3 : 2).thenComparing(p -> p));
        LinkedHashMap<String, JSONObject> ordered = new LinkedHashMap<>(); for (String p : paths) ordered.put(p, result.get(p)); return ordered;
    }
    static LinkedHashSet<String> links(JSONObject document) {
        LinkedHashSet<String> result = new LinkedHashSet<>();
        Matcher links = Pattern.compile("\\[[^\\]]+\\]\\(([^\\s)]+)(?:\\s+[^)]*)?\\)").matcher(document.optString("content"));
        while (links.find()) { String path = resolve(document.optString("path"), links.group(1)); if (!path.isEmpty()) result.add(path); }
        return result;
    }
    static LinkedHashMap<String, String> related(JSONObject document, JSONObject bundle) {
        LinkedHashMap<String, String> result = new LinkedHashMap<>();
        String current = document.optString("path");
        for (String path : links(document)) result.put(path, "Document link");
        for (JSONObject d : documents(bundle).values()) if (links(d).contains(current)) result.putIfAbsent(d.optString("path"), "Linked from");
        Set<String> domains = new HashSet<>();
        if (current.startsWith("domains/")) domains.add(current.substring(8).replaceFirst("\\.md$", ""));
        JSONObject graph = bundle.optJSONObject("graph");
        List<JSONObject> entries = new ArrayList<>();
        if (graph != null) for (Iterator<String> keys = graph.keys(); keys.hasNext();) {
            JSONArray array = graph.optJSONArray(keys.next()); if (array == null) continue;
            for (int i = 0; i < array.length(); i++) { JSONObject e = array.optJSONObject(i); if (e == null) continue; entries.add(e); if (current.equals(e.optString("doc")) || current.equals(e.optString("flow_doc"))) domains.add(e.optString("domain_id")); }
        }
        for (JSONObject e : entries) if (domains.contains(e.optString("domain_id"))) for (String p : new String[]{e.optString("doc"), e.optString("flow_doc"), "domains/" + e.optString("domain_id") + ".md"}) result.putIfAbsent(p, "Shared business domain");
        result.keySet().retainAll(documents(bundle).keySet()); result.remove(current); return result;
    }
    static List<Ref> references(JSONObject document, JSONObject bundle) {
        LinkedHashMap<String, Ref> result = new LinkedHashMap<>();
        Matcher refs = Pattern.compile("\\[ref:\\s*([^\\]]+)\\]").matcher(document.optString("content"));
        while (refs.find()) { Ref ref = reference(refs.group(1)); if (ref != null) result.put(ref.value(), ref); }
        JSONObject graph = bundle.optJSONObject("graph");
        String current = document.optString("path");
        String domain = current.startsWith("domains/") ? current.substring(8).replaceFirst("\\.md$", "") : "";
        if (graph != null) for (Iterator<String> keys = graph.keys(); keys.hasNext();) {
            JSONArray entries = graph.optJSONArray(keys.next()); if (entries == null) continue;
            for (int i=0;i<entries.length();i++) {
                JSONObject entry=entries.optJSONObject(i); if(entry==null) continue;
                if (!current.equals(entry.optString("doc")) && !current.equals(entry.optString("flow_doc")) && (domain.isEmpty() || !domain.equals(entry.optString("domain_id")))) continue;
                JSONArray sources=entry.optJSONArray("code_refs");if(sources!=null)for(int j=0;j<sources.length();j++){Ref ref=reference(sources.optString(j));if(ref!=null)result.put(ref.value(),ref);}
            }
        }
        return new ArrayList<>(result.values());
    }
    static String evidence(String text) {
        Matcher refs = Pattern.compile("\\[ref:[ \\t]*([^\\]\\r\\n]+)\\]").matcher(text);
        if (!refs.find()) return text;
        List<org.commonmark.node.SourceSpan> protectedSpans = NativeMarkdown.evidenceProtectedSourceSpans(text);
        StringBuilder result = new StringBuilder();
        int cursor = 0, spanIndex = 0;
        do {
            while (spanIndex < protectedSpans.size() && protectedSpans.get(spanIndex).getInputIndex() + protectedSpans.get(spanIndex).getLength() <= refs.start()) spanIndex++;
            // 按源范围保留代码定界符、容器缩进及已有链接/图片/定义，避免重建 Markdown。
            if (spanIndex < protectedSpans.size() && protectedSpans.get(spanIndex).getInputIndex() < refs.end()) continue;
            Ref value = reference(refs.group(1));
            if (value == null) continue;
            result.append(text, cursor, refs.start()).append('[').append(value.value())
                    .append("](#wiki-source=").append(android.net.Uri.encode(value.value())).append(')');
            cursor = refs.end();
        } while (refs.find());
        return result.append(text, cursor, text.length()).toString();
    }
    // A valid unified replacement hunk with shared edges trimmed. Bounded linear
    // work avoids quadratic diffs blocking a mobile UI on large generated files.
    static String patch(String before, String after) {
        String[] a = before.split("\n", -1), b = after.split("\n", -1);
        int start = 0, end = 0;
        while (start < a.length && start < b.length && a[start].equals(b[start])) start++;
        if (start == a.length && start == b.length) return "";
        while (end < a.length - start && end < b.length - start && a[a.length - 1 - end].equals(b[b.length - 1 - end])) end++;
        int from = Math.max(0, start - 3), tail = Math.min(3, end);
        StringBuilder out = new StringBuilder("@@ -" + (from + 1) + "," + (a.length - end + tail - from) + " +" + (from + 1) + "," + (b.length - end + tail - from) + " @@\n");
        for (int i = from; i < start; i++) out.append(' ').append(a[i]).append('\n');
        for (int i = start; i < a.length - end; i++) out.append('-').append(a[i]).append('\n');
        for (int i = start; i < b.length - end; i++) out.append('+').append(b[i]).append('\n');
        for (int i = 0; i < tail; i++) out.append(' ').append(a[a.length - end + i]).append('\n');
        return out.toString();
    }
}
