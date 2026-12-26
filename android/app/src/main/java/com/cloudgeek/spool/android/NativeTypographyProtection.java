package com.cloudgeek.spool.android;

import android.text.Editable;
import android.view.View;
import android.view.ViewTreeObserver;
import android.widget.EditText;
import android.widget.ScrollView;
import java.util.Map;

/** 局部度量更新保留现有输入对象并恢复逻辑阅读锚点，不重建整页。 */
final class NativeTypographyProtection {
    static final class Input {
        private final View root;
        private final EditText view;
        private final Editable editable;
        private final String content;
        private final int start, end;
        Input(View root) {
            this.root = root;
            View focus = root.findFocus();
            view = focus instanceof EditText ? (EditText) focus : null;
            editable = view == null ? null : view.getText();
            content = editable == null ? null : editable.toString();
            start = view == null ? -1 : view.getSelectionStart();
            end = view == null ? -1 : view.getSelectionEnd();
        }
        /** 在同一轮同步更新中、用户移动光标前调用，不抢夺焦点。 */
        void restore() {
            if (view == null || root.findFocus() != view || view.getText() != editable
                    || !editable.toString().equals(content) || start < 0 || end < 0) return;
            if (view.getSelectionStart() != start || view.getSelectionEnd() != end) view.setSelection(start, end);
        }
    }

    static final class Reading implements AutoCloseable {
        static final class Anchor {
            final long revision, layoutRevision, movement;
            final String id;
            final int offset;
            final boolean following;
            Anchor(long revision, long layoutRevision, long movement, String id, int offset, boolean following) {
                this.revision = revision; this.layoutRevision = layoutRevision; this.movement = movement;
                this.id = id; this.offset = offset; this.following = following;
            }
        }
        private final ScrollView viewport;
        private final Map<String, ? extends View> rows;
        private final int bottomThreshold;
        private long movement;
        private boolean restoring, closed;
        private final ViewTreeObserver observer;
        private int observedX, observedY, observedContentHeight, observedWidth, observedHeight;
        private final ViewTreeObserver.OnScrollChangedListener scrolled = this::observeScroll;

        Reading(ScrollView viewport, Map<String, ? extends View> rows, int bottomThreshold) {
            this.viewport = viewport; this.rows = rows; this.bottomThreshold = bottomThreshold;
            rememberScroll();
            observer = viewport.getViewTreeObserver(); observer.addOnScrollChangedListener(scrolled);
        }

        private int contentHeight() { return viewport.getChildCount() == 0 ? 0 : viewport.getChildAt(0).getHeight(); }

        private void rememberScroll() {
            observedX = viewport.getScrollX(); observedY = viewport.getScrollY();
            observedContentHeight = contentHeight(); observedWidth = viewport.getWidth(); observedHeight = viewport.getHeight();
        }

        private void observeScroll() {
            boolean moved = observedX != viewport.getScrollX() || observedY != viewport.getScrollY();
            boolean reflowed = observedContentHeight != contentHeight()
                    || observedWidth != viewport.getWidth() || observedHeight != viewport.getHeight();
            // ScrollView.onLayout clamps its old scrollY to the new range. That is not a user gesture.
            if (!closed && !restoring && moved && !reflowed) userMoved();
            rememberScroll();
        }

        /** 所属组件也应在用户手势发生时调用，抢在延迟布局校正之前取消旧校正。 */
        void userMoved() { movement++; }

        Anchor capture(long revision) { return capture(revision, 0); }

        Anchor capture(long revision, long layoutRevision) {
            observeScroll();
            View content = viewport.getChildCount() == 0 ? null : viewport.getChildAt(0);
            int height = viewport.getHeight() - viewport.getPaddingTop() - viewport.getPaddingBottom();
            // 首次布局前不存在可保护的阅读位置，不能把零高度误判成跟随底部。
            if (closed || height <= 0 || viewport.getWidth() <= 0 || content == null || content.getHeight() <= 0) return null;
            boolean following = content == null || content.getHeight() - viewport.getScrollY() - height <= bottomThreshold;
            if (following) return new Anchor(revision, layoutRevision, movement, null, 0, true);
            for (Map.Entry<String, ? extends View> row : rows.entrySet()) {
                View view = row.getValue();
                int offset = offset(view);
                if (view.isShown() && offset + view.getHeight() > 0 && offset < height)
                    return new Anchor(revision, layoutRevision, movement, row.getKey(), offset, false);
            }
            return null;
        }

        boolean restore(Anchor anchor, long currentRevision) { return restore(anchor, currentRevision, 0); }

        boolean restore(Anchor anchor, long currentRevision, long currentLayoutRevision) {
            observeScroll();
            if (closed || anchor == null || currentRevision != anchor.revision || currentLayoutRevision != anchor.layoutRevision
                    || movement != anchor.movement) return false;
            int target;
            if (anchor.following) {
                if (viewport.getChildCount() == 0) return false;
                target = viewport.getChildAt(0).getHeight() - viewport.getHeight() + viewport.getPaddingBottom() + viewport.getPaddingTop();
            } else {
                View row = rows.get(anchor.id);
                if (row == null || !row.isAttachedToWindow()) return false;
                target = viewport.getScrollY() + offset(row) - anchor.offset;
            }
            restoring = true;
            try { viewport.scrollTo(viewport.getScrollX(), Math.max(0, target)); }
            finally { rememberScroll(); restoring = false; }
            return true;
        }

        private int offset(View view) {
            int[] position = new int[2], origin = new int[2];
            view.getLocationOnScreen(position); viewport.getLocationOnScreen(origin);
            return position[1] - origin[1] - viewport.getPaddingTop();
        }

        @Override public void close() {
            closed = true;
            if (observer.isAlive()) observer.removeOnScrollChangedListener(scrolled);
            ViewTreeObserver attached = viewport.getViewTreeObserver();
            if (attached != observer && attached.isAlive()) attached.removeOnScrollChangedListener(scrolled);
        }
    }
}
