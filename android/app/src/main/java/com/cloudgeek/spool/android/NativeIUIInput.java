package com.cloudgeek.spool.android;

import android.text.Editable;
import android.text.TextWatcher;
import android.view.inputmethod.BaseInputConnection;
import android.view.inputmethod.InputConnection;
import android.view.inputmethod.InputConnectionWrapper;
import android.view.inputmethod.EditorInfo;
import android.widget.EditText;

/** 在平台修改 composing span 前保护草稿，不能由 TextWatcher 提前提交组字。 */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeIUIInput extends EditText {
    interface Changes {
        void edited(String text);
        void compositionEnded();
    }
    private final Changes changes;
    private boolean binding, composing, closing;
    private int imeEditDepth;
    private int maximumHeight = Integer.MAX_VALUE;

    NativeIUIInput(NativeUi ui, Changes changes) {
        super(ui.context);
        this.changes = changes;
        setDefaultFocusHighlightEnabled(false);
        // 字体、行框和提示色由 renderer 的同一个 NativeIUIPresentation 绑定。
        // 不在编辑器创建另一份 runtime，也不替换 Editable 或 input connection。
        setMinimumHeight(ui.dp(34));
        // CSS padding 6px / 10px 加上 1px 边框，保留原生 Editable 和 IME。
        setPadding(ui.dp(11), ui.dp(7), ui.dp(11), ui.dp(7));
        addTextChangedListener(new TextWatcher() {
            @Override public void beforeTextChanged(CharSequence s, int start, int count, int after) {}
            @Override public void onTextChanged(CharSequence s, int start, int before, int count) {}
            @Override public void afterTextChanged(Editable text) {
                if (!binding && !closing && imeEditDepth == 0) changes.edited(text.toString());
            }
        });
    }

    void boundHeight(int pixels) {
        maximumHeight = pixels; setMaxHeight(pixels);
    }
    @Override protected void onMeasure(int width, int height) {
        // TextView 的 setMaxLines 会切换掉像素上限；保留原 320dp 编辑区并由原生纵滚访问其余行。
        if (maximumHeight != Integer.MAX_VALUE && MeasureSpec.getMode(height) != MeasureSpec.EXACTLY) {
            int cap = MeasureSpec.getMode(height) == MeasureSpec.UNSPECIFIED ? maximumHeight : Math.min(maximumHeight, MeasureSpec.getSize(height));
            height = MeasureSpec.makeMeasureSpec(cap, MeasureSpec.AT_MOST);
        }
        super.onMeasure(width, height);
    }
    boolean composing() {
        return composing || BaseInputConnection.getComposingSpanStart(getText()) >= 0;
    }

    void bindText(String value) {
        if (value.contentEquals(getText()) || composing()) return;
        int start = getSelectionStart(), end = getSelectionEnd();
        binding = true;
        try {
            // 保留 Editable 身份；相等时完全不触碰选区或 composing span。
            getText().replace(0, length(), value);
            if (start >= 0 && end >= 0) setSelection(Math.min(start, length()), Math.min(end, length()));
        } finally { binding = false; }
    }

    void resetComposition() {
        composing = false;
        binding = true;
        try { BaseInputConnection.removeComposingSpans(getText()); }
        finally { binding = false; }
    }

    void close() {
        closing = true;
        setOnKeyListener(null);
        setOnEditorActionListener(null);
        setOnFocusChangeListener(null);
        clearFocus();
    }

    @Override public InputConnection onCreateInputConnection(EditorInfo info) {
        InputConnection input = super.onCreateInputConnection(info);
        if (input == null) return null;
        return new InputConnectionWrapper(input, false) {
            @Override public boolean setComposingText(CharSequence text, int cursor) {
                composing = true;
                imeEditDepth++;
                boolean result;
                try { result = super.setComposingText(text, cursor); }
                finally { imeEditDepth--; }
                if (!closing) changes.edited(getText().toString());
                return result;
            }
            @Override public boolean setComposingRegion(int start, int end) {
                composing = true;
                return super.setComposingRegion(start, end);
            }
            @Override public boolean commitText(CharSequence text, int cursor) {
                boolean wasComposing = composing();
                imeEditDepth++;
                boolean result;
                try { result = super.commitText(text, cursor); }
                finally { imeEditDepth--; }
                composing = false;
                if (!closing) {
                    changes.edited(getText().toString());
                    if (wasComposing) changes.compositionEnded();
                }
                return result;
            }
            @Override public boolean finishComposingText() {
                boolean wasComposing = composing();
                boolean result = super.finishComposingText();
                composing = false;
                if (wasComposing && !closing) changes.compositionEnded();
                return result;
            }
            @Override public boolean deleteSurroundingText(int before, int after) {
                imeEditDepth++;
                boolean result;
                try { result = super.deleteSurroundingText(before, after); }
                finally { imeEditDepth--; }
                if (!closing) changes.edited(getText().toString());
                return result;
            }
        };
    }
}
