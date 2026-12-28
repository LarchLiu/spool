package com.cloudgeek.spool.android;

import android.content.Context;
import android.os.Build;
import android.os.Bundle;
import android.text.PrecomputedText;
import android.text.Selection;
import android.text.Spannable;
import android.text.SpannableStringBuilder;
import android.util.AttributeSet;
import android.view.KeyEvent;
import android.view.MotionEvent;
import android.view.accessibility.AccessibilityNodeInfo;
import android.widget.TextView;

/** Full-width Markdown whose text is laid out once RecyclerView measures its new document. */
public final class NativeMarkwonTextView extends TextView {
    public NativeMarkwonTextView(Context context, AttributeSet attributes) { super(context, attributes); }

    private boolean interacted;
    private Runnable onInteraction;
    void bindInteraction(Runnable listener) { interacted = false; onInteraction = listener; }
    boolean allowsPrecompute() { return !interacted && getSelectionStart() < 0 && getSelectionEnd() < 0; }

    private void prepareSelection() {
        interacted = true;
        if (onInteraction != null) onInteraction.run();
        if (!(getText() instanceof androidx.core.text.PrecomputedTextCompat)
                && (Build.VERSION.SDK_INT < 28 || !(getText() instanceof PrecomputedText))) return;
        // Some platform TextLine paths measure a partial PrecomputedText run as the
        // whole run. Selection handles/highlights then disagree with copied offsets.
        // Keep precomputation for scrolling; only the interacted document needs a
        // normal, private buffer. The builder also drops the cached view's NoCopySpans.
        int start = getSelectionStart(), end = getSelectionEnd();
        boolean measured = getLayout() != null && getWidth() > 0;
        setText(new SpannableStringBuilder(getText()), BufferType.SPANNABLE);
        if (start >= 0 && end >= 0) Selection.setSelection((Spannable) getText(), start, end);
        // WRAP_CONTENT defers layout after setText. Touch handling needs the new
        // layout now, before Editor records the down position or creates handles.
        if (measured) measure(MeasureSpec.makeMeasureSpec(getWidth(), MeasureSpec.EXACTLY),
                MeasureSpec.makeMeasureSpec(getHeight(), MeasureSpec.EXACTLY));
    }

    // 仅准备可选择文本，点击仍由 TextView 处理；键盘、长按及读屏设置选区均走相同准备路径。
    @android.annotation.SuppressLint("ClickableViewAccessibility")
    @Override public boolean onTouchEvent(MotionEvent event) {
        if (event.getActionMasked() == MotionEvent.ACTION_DOWN) prepareSelection();
        return super.onTouchEvent(event);
    }

    @Override public boolean onKeyDown(int code, KeyEvent event) {
        prepareSelection();
        return super.onKeyDown(code, event);
    }

    @Override public boolean performLongClick() {
        prepareSelection();
        return super.performLongClick();
    }

    @Override public boolean onTextContextMenuItem(int id) {
        prepareSelection();
        return super.onTextContextMenuItem(id);
    }

    @Override public boolean performAccessibilityAction(int action, Bundle arguments) {
        if (action == AccessibilityNodeInfo.ACTION_SET_SELECTION) prepareSelection();
        return super.performAccessibilityAction(action, arguments);
    }

    @Override protected void onDraw(android.graphics.Canvas canvas) {
        NativeInlineCodeBackground.draw(this, canvas);
        super.onDraw(canvas);
    }

    @Override protected void onMeasure(int widthSpec, int heightSpec) {
        // WRAP_CONTENT in the layout keeps TextView.setText from synchronously shaping
        // the empty recycled text or a new document at the previous holder's width.
        // Markdown still occupies the entire available row, as MATCH_PARENT did.
        if (MeasureSpec.getMode(widthSpec) == MeasureSpec.AT_MOST)
            widthSpec = MeasureSpec.makeMeasureSpec(MeasureSpec.getSize(widthSpec), MeasureSpec.EXACTLY);
        super.onMeasure(widthSpec, heightSpec);
    }
}
