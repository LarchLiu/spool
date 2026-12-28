package com.cloudgeek.spool.android;

import android.text.TextUtils;
import android.view.Gravity;
import android.view.View;
import android.widget.LinearLayout;
import android.widget.TextView;

/** Web's compact slash-command row, including skill provenance and selection. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeSlashCommandMenu extends LinearLayout {
    final TextView title, detail, source;
    final android.widget.ImageView symbol;
    final LinearLayout copy;
    private final NativeUi ui;
    private final NativeDomainPresentation chrome;
    private String locale;
    final boolean checkable, checked;

    NativeSlashCommandMenu(NativeUi ui, NativeSlashCommand command, boolean selected, Runnable select) {
        this(ui, command, selected, false, false, select);
    }

    NativeSlashCommandMenu(NativeUi parent, NativeSlashCommand command, boolean active, boolean checkable, boolean checked, Runnable select) {
        super(parent.context);
        NativeDomainPresentation owner = NativeDomainPresentation.find(parent);
        chrome = owner == null ? new NativeDomainPresentation(parent, this) : owner;
        NativeUi ui = chrome.ui; this.ui = ui; this.checkable = checkable; this.checked = checked;
        setGravity(Gravity.CENTER_VERTICAL); setMinimumHeight(ui.dp(28));
        setPadding(ui.dp(8), 0, ui.dp(8), 0); chrome.padding(this, 5, 5);
        locale = ui.locale;
        symbol = ui.decorativeIcon(command.icon(), 14);
        chrome.paint(symbol, next -> symbol.setImageTintList(android.content.res.ColorStateList.valueOf(
                NativeDomainPresentation.color(next, "muted"))));
        addView(symbol, new LayoutParams(ui.dp(14), ui.dp(14)));
        copy = ui.row(); copy.setGravity(Gravity.CENTER_VERTICAL); copy.setBaselineAligned(true);
        title = label(command.title(ui), "text.ui"); detail = label(command.detail(ui), "text.secondary");
        if (command.name.equals("wiki revise")) {
            detail.setSingleLine(false);
            detail.setEllipsize(null);
        }
        copy.addView(title, new LayoutParams(-2, -2));
        LayoutParams description = new LayoutParams(0, -2, 1); description.leftMargin = ui.dp(8); copy.addView(detail, description);
        LayoutParams content = new LayoutParams(0, -2, 1); content.leftMargin = ui.dp(9); addView(copy, content);
        source = label(command.source(ui), "text.meta");
        if (!source.getText().toString().isEmpty()) {
            LayoutParams provenance = new LayoutParams(-2, -2); provenance.leftMargin = ui.dp(9); addView(source, provenance);
        }
        if (command.next) {
            LayoutParams arrow = new LayoutParams(ui.dp(14), ui.dp(14)); arrow.leftMargin = ui.dp(6);
            android.widget.ImageView next = ui.decorativeIcon("chevron-right", 14);
            chrome.paint(next, snapshot -> next.setImageTintList(android.content.res.ColorStateList.valueOf(
                    NativeDomainPresentation.color(snapshot, "muted"))));
            addView(next, arrow);
        }
        if (checkable) {
            android.widget.ImageView check = ui.decorativeIcon("check", 14);
            check.setVisibility(checked ? View.VISIBLE : View.INVISIBLE);
            chrome.paint(check, next -> check.setImageTintList(android.content.res.ColorStateList.valueOf(
                    NativeDomainPresentation.color(next, "text"))));
            LayoutParams mark = new LayoutParams(ui.dp(14), ui.dp(14)); mark.leftMargin = ui.dp(6); addView(check, mark);
        }
        setFocusable(true); setActive(active);
        setEnabled(command.enabled); setAlpha(command.enabled ? 1 : .45f);
        describe(command);
        setAccessibilityDelegate(new View.AccessibilityDelegate() {
            @Override public void onInitializeAccessibilityNodeInfo(View view, android.view.accessibility.AccessibilityNodeInfo info) {
                super.onInitializeAccessibilityNodeInfo(view, info);
                info.setClassName(checkable ? "android.widget.CheckBox" : "android.widget.Button");
                info.setSelected(isSelected()); info.setCheckable(checkable); info.setChecked(checked);
            }
        });
        setOnClickListener(view -> { if (isEnabled()) select.run(); }); ui.buttonKeys(this);
        chrome.paint(this, next -> {
            paintActive();
            if (!locale.equals(ui.locale)) {
                locale = ui.locale;
                copy(title, command.title(ui)); copy(detail, command.detail(ui)); copy(source, command.source(ui));
                describe(command);
            }
        });
    }

    private void copy(TextView view, String value) {
        CharSequence next = NativeLocalPresentation.normalize(value);
        if (!TextUtils.equals(view.getText(), next)) view.setText(next);
    }

    private void describe(NativeSlashCommand command) {
        setContentDescription((command.local ? command.displayName + (command.argumentHint.isEmpty() ? "" : " " + command.argumentHint) : command.usage(ui))
                + ": " + title.getText() + ", " + detail.getText() + (source.getText().length() == 0 ? "" : ", " + source.getText()));
    }

    private TextView label(String value, String role) {
        TextView label = chrome.label(value, role);
        label.setSingleLine(true); label.setEllipsize(TextUtils.TruncateAt.END); return label;
    }

    void setActive(boolean active) { setSelected(active); paintActive(); }

    private void paintActive() {
        setBackground(ui.states(isSelected() ? ui.selected : 0, chrome.corner(chrome.snapshot(), 16), 0,
                ui.selected, isSelected() ? ui.selected : 0));
    }

    @Override protected void onMeasure(int widthSpec, int heightSpec) {
        if (MeasureSpec.getMode(widthSpec) != MeasureSpec.UNSPECIFIED) {
            int available = Math.max(0, MeasureSpec.getSize(widthSpec) - getPaddingLeft() - getPaddingRight());
            source.setMaxWidth(Math.round(available * .3f));
            source.measure(MeasureSpec.makeMeasureSpec(0, MeasureSpec.UNSPECIFIED), MeasureSpec.makeMeasureSpec(0, MeasureSpec.UNSPECIFIED));
            int copyWidth = available - ui.dp(23) - (source.getParent() == null ? 0 : source.getMeasuredWidth() + ui.dp(9));
            title.setMaxWidth(Math.max(0, copyWidth / 2));
        }
        super.onMeasure(widthSpec, heightSpec);
    }
}
