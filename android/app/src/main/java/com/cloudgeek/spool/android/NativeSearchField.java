package com.cloudgeek.spool.android;

import android.graphics.Canvas;
import android.graphics.ColorFilter;
import android.graphics.PixelFormat;
import android.graphics.drawable.Drawable;
import android.text.Editable;
import android.text.InputType;
import android.text.TextWatcher;
import android.view.View;
import android.widget.EditText;
import android.widget.FrameLayout;

/** Native search input with a stable border and reserved clear slot. */
// 搜索框依赖当前 NativeUi 和本地化标签，只程序化构造，不供 XML 反射创建。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeSearchField extends NativeSurface {
    final EditText input;
    final View clear;
    private final Drawable slot;

    NativeSearchField(NativeUi ui, String hint, String clearLabel) {
        super(ui, ui.elevated, ui.borderStrong, 8, 0, 0, 0);
        float density = getResources().getDisplayMetrics().density;
        int border = Math.round(density), borders = Math.round(2 * density);
        setPadding(border, border, borders - border, borders - border);
        setClipChildren(false); setClipToPadding(false);
        FrameLayout body = new FrameLayout(ui.context); addView(body, new LayoutParams(-1, -1));
        input = ui.field(hint, false);
        // 文件侧栏搜索与 Web navigation-presentation 的 text.ui 角色一致。
        NativeDomainPresentation.bindText(ui, input, "text.ui");
        NativeDomainPresentation owner = NativeDomainPresentation.find(ui);
        if (owner != null) owner.paint(this, next -> updateAppearance(next.palette.elevated, NativeDomainPresentation.color(next, "border"), owner.corner(next, 8), next.palette.shadow));
        input.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS);
        input.setImportantForAutofill(IMPORTANT_FOR_AUTOFILL_NO);
        input.setContentDescription(hint); input.setBackground(null); input.setPadding(ui.dp(8), 0, ui.dp(8), 0);
        slot = new Drawable() {
            @Override public void draw(Canvas canvas) {}
            @Override public void setAlpha(int alpha) {}
            @Override public void setColorFilter(ColorFilter filter) {}
            @Override public int getOpacity() { return PixelFormat.TRANSPARENT; }
        };
        // 初始占位会在测量时随真实字号更新，透明状态仍保留 1px/3px 尾侧间距。
        slot.setBounds(0, 0, ui.dp(12), ui.dp(8)); input.setCompoundDrawablesRelative(null, null, slot, null); input.setCompoundDrawablePadding(0);
        body.addView(input, new FrameLayout.LayoutParams(-1, -1));
        clear = new NativeSearchCancel(ui);
        clear.setTag("search-clear"); clear.setContentDescription(clearLabel); clear.setClickable(true); clear.setFocusable(false);
        clear.setOnClickListener(view -> { input.setText(""); input.requestFocus(); });
        FrameLayout.LayoutParams at = new FrameLayout.LayoutParams(ui.dp(8), ui.dp(8), android.view.Gravity.END | android.view.Gravity.CENTER_VERTICAL);
        at.setMarginEnd(ui.dp(11)); body.addView(clear, at);
        input.setOnFocusChangeListener((view, focused) -> { updateClear(); invalidate(); });
        input.addTextChangedListener(new TextWatcher() {
            public void beforeTextChanged(CharSequence value, int start, int count, int after) {}
            public void onTextChanged(CharSequence value, int start, int before, int count) { updateClear(); }
            public void afterTextChanged(Editable value) {}
        });
        updateClear();
    }

    @Override protected void onMeasure(int widthSpec, int heightSpec) {
        float density = getResources().getDisplayMetrics().density;
        // Chromium LayoutThemeDefault 按 round(clamp(9 * font / 13, 5, 21)) 定义清除框。
        int logical = Math.round(Math.max(5, Math.min(21, 9 * input.getTextSize() / density / 13)));
        int size = Math.round(logical * density), reserved = Math.round((logical + 4) * density);
        FrameLayout.LayoutParams at = (FrameLayout.LayoutParams) clear.getLayoutParams();
        if (at.width != size || at.height != size || slot.getBounds().width() != reserved) {
            slot.setBounds(0, 0, reserved, size);
            input.setCompoundDrawablesRelative(null, null, slot, null);
            at.width = size; at.height = size; clear.setLayoutParams(at);
        }
        super.onMeasure(widthSpec, heightSpec);
    }

    private void updateClear() { clear.setVisibility(input.hasFocus() && input.length() > 0 && input.isEnabled() ? VISIBLE : INVISIBLE); }

    @Override public void setEnabled(boolean enabled) {
        super.setEnabled(enabled);
        if (input == null || clear == null) return;
        input.setEnabled(enabled); clear.setEnabled(enabled);
        if (!enabled) input.clearFocus();
        updateClear(); invalidate();
    }

}
