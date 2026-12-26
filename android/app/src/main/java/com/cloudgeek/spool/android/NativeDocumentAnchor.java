package com.cloudgeek.spool.android;

import android.text.Layout;
import android.view.View;
import android.view.ViewGroup;
import android.widget.ScrollView;
import android.widget.TextView;
import java.util.ArrayList;
import java.util.List;

/** 文档局部段落／字符或 Canvas 行锚点，不复用排版前的绝对 scrollY。 */
final class NativeDocumentAnchor {
    interface Lines {
        int lineAt(int y);
        int lineTop(int line);
    }
    final int[] path;
    final int character, line, offset, x;
    private final java.lang.ref.WeakReference<View> leaf;
    private final String content;
    private NativeDocumentAnchor(int[] path, View leaf, int character, int line, int offset, int x) {
        this.path = path; this.character = character; this.line = line; this.offset = offset; this.x = x;
        this.leaf = new java.lang.ref.WeakReference<>(leaf);
        content = leaf instanceof TextView ? ((TextView) leaf).getText().toString() : null;
    }
    static NativeDocumentAnchor capture(ScrollView scroll) {
        if (scroll.getChildCount() == 0 || scroll.getHeight() <= 0) return null;
        return capture(scroll, scroll.getChildAt(0), new ArrayList<>());
    }
    /** 重建恢复使用文档根内的稳定块路径和原文，不包含外层 meta／工具栏。 */
    static NativeDocumentAnchor captureReadingPosition(ScrollView scroll, View document) {
        if (scroll.getHeight() <= 0) return null;
        return capture(scroll, document, new ArrayList<>());
    }
    private static NativeDocumentAnchor capture(ScrollView scroll, View view, List<Integer> path) {
        if (view.getVisibility() != View.VISIBLE) return null;
        int top = top(view, scroll), y = scroll.getScrollY();
        if (top + view.getHeight() <= y || top >= y + scroll.getHeight()) return null;
        int character = -1, line = -1, within = 0;
        if (view instanceof TextView && ((TextView) view).getLayout() != null) {
            TextView text = (TextView) view; Layout layout = text.getLayout();
            line = layout.getLineForVertical(Math.max(0, y - top - text.getPaddingTop() + text.getScrollY()));
            character = layout.getLineStart(line); within = text.getPaddingTop() + layout.getLineTop(line) - text.getScrollY();
        } else if (view instanceof Lines) {
            line = ((Lines) view).lineAt(Math.max(0, y - top)); within = ((Lines) view).lineTop(line);
        } else if (view instanceof ViewGroup) {
            ViewGroup group = (ViewGroup) view;
            for (int i = 0; i < group.getChildCount(); i++) {
                path.add(i); NativeDocumentAnchor found = capture(scroll, group.getChildAt(i), path); path.remove(path.size() - 1);
                if (found != null) return found;
            }
            return null;
        } else return null;
        return new NativeDocumentAnchor(path.stream().mapToInt(Integer::intValue).toArray(), view, character, line,
                top + within - y, scroll.getScrollX());
    }
    boolean restore(ScrollView scroll) {
        return scroll.getChildCount() > 0 && restore(scroll, scroll.getChildAt(0), true);
    }
    boolean restoreReadingPosition(ScrollView scroll, View document) {
        return restore(scroll, document, false);
    }
    private boolean restore(ScrollView scroll, View view, boolean sameView) {
        for (int index : path) {
            if (!(view instanceof ViewGroup) || index >= ((ViewGroup) view).getChildCount()) return false;
            view = ((ViewGroup) view).getChildAt(index);
        }
        // 原地排版保护仍拒绝替换过的 View；跨重建的文本锚点必须匹配原文。
        if ((sameView || content == null) && view != leaf.get() || content != null && (!(view instanceof TextView)
                || !content.equals(((TextView) view).getText().toString()))) return false;
        int within;
        if (character >= 0 && view instanceof TextView && ((TextView) view).getLayout() != null) {
            TextView text = (TextView) view; Layout layout = text.getLayout();
            within = text.getPaddingTop() + layout.getLineTop(layout.getLineForOffset(Math.min(character, text.length()))) - text.getScrollY();
        } else if (view instanceof Lines) within = ((Lines) view).lineTop(line);
        else return false;
        scroll.scrollTo(x, Math.max(0, top(view, scroll) + within - offset)); return true;
    }
    private static int top(View view, ScrollView scroll) {
        int top = 0;
        for (View current = view; current != scroll;) {
            top += current.getTop();
            if (!(current.getParent() instanceof View)) return top;
            current = (View) current.getParent();
        }
        return top;
    }
}
