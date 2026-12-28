package com.cloudgeek.spool.android;

import android.view.View;
import android.view.ViewGroup;

/** The composer's two CSS flex groups, including proportional shrink on narrow windows. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeComposerControls extends ViewGroup {
    private final NativeUi ui;
    private final View add, voice, send;
    private final NativeUi.ChoiceButton permission, model;
    private boolean phone = true;
    NativeComposerControls(NativeUi ui, View voice, View add, NativeUi.ChoiceButton permission,
            NativeUi.ChoiceButton model, View send) {
        super(ui.context);
        this.ui = ui; this.add = add; this.voice = voice; this.permission = permission; this.model = model; this.send = send;
        if (voice != null) addView(voice);
        addView(add); addView(permission); addView(model); addView(send);
        setPadding(ui.dp(10), 0, ui.dp(11), ui.dp(9));
    }

    void setViewportWidth(int width) {
        phone = width <= ui.dp(600);
        permission.setViewportWidth(width); model.setViewportWidth(width);
        setPadding(ui.dp(phone ? 10 : 17), 0, ui.dp(11), ui.chatPresentation != null ? ui.chatSpacing(9) : NativeDomainPresentation.spacing(ui, 9));
    }

    private boolean voiceVisible() {
        return voice != null && voice.getVisibility() != GONE;
    }

    @Override protected void onMeasure(int widthSpec, int heightSpec) {
        int width = MeasureSpec.getSize(widthSpec);
        int available = Math.max(0, width - getPaddingLeft() - getPaddingRight());
        int buttonSpec = MeasureSpec.makeMeasureSpec(ui.dp(32), MeasureSpec.EXACTLY);
        boolean presentation = ui.chatPresentation != null || NativeDomainPresentation.find(ui) != null;
        int permissionHeight = MeasureSpec.makeMeasureSpec(Math.max(ui.dp(32), presentation
                ? permission.label.getLineHeight() : 0), MeasureSpec.EXACTLY);
        int modelHeight = MeasureSpec.makeMeasureSpec(Math.max(ui.dp(30), presentation
                ? model.label.getLineHeight() : 0), MeasureSpec.EXACTLY);
        int natural = MeasureSpec.makeMeasureSpec(0, MeasureSpec.UNSPECIFIED);
        // Match Web: phone gutters do not count toward the 400dp label breakpoint.
        boolean compact = (phone ? permission.viewportWidth : width) < ui.dp(400);
        permission.setCompact(compact); model.setCompact(compact);
        add.measure(buttonSpec, buttonSpec); send.measure(buttonSpec, buttonSpec);
        int voiceExtra = 0;
        if (voiceVisible()) {
            voice.measure(buttonSpec, buttonSpec);
            voiceExtra = voice.getMeasuredWidth() + ui.dp(4);
        }
        permission.measure(natural, permissionHeight);
        model.maximumLabel = phone ? 100 : 155;
        model.measure(natural, modelHeight);
        float tools = add.getMeasuredWidth() + voiceExtra + ui.dp(6) + permission.getMeasuredWidth();
        int actionGap = ui.dp(phone ? 8 : 10);
        float actions = model.getMeasuredWidth() + actionGap + send.getMeasuredWidth();
        float deficit = tools + ui.dp(phone ? 5 : 10) + actions - available;
        // Both groups have min-width:0 and flex-shrink:1; their bases determine the shrink ratio.
        float toolWidth = tools - Math.max(0, deficit) * tools / (tools + actions);
        float actionWidth = actions - Math.max(0, deficit) * actions / (tools + actions);
        if (phone) actionWidth = Math.min(actionWidth, available * (permission.viewportWidth <= ui.dp(400) ? .72f : .57f));
        int permissionWidth = Math.max(0, Math.round(toolWidth) - add.getMeasuredWidth() - voiceExtra - ui.dp(6));
        permission.measure(MeasureSpec.makeMeasureSpec(permissionWidth, MeasureSpec.EXACTLY), permissionHeight);
        int modelWidth = Math.max(0, Math.round(actionWidth) - actionGap - send.getMeasuredWidth());
        model.measure(MeasureSpec.makeMeasureSpec(modelWidth, MeasureSpec.EXACTLY), modelHeight);
        int contentHeight = Math.max(ui.dp(32), Math.max(permission.getMeasuredHeight(), model.getMeasuredHeight()));
        int height = !presentation ? ui.dp(49)
                : Math.max(ui.dp(49), contentHeight + getPaddingTop() + getPaddingBottom() + ui.dp(8));
        setMeasuredDimension(resolveSize(width, widthSpec), resolveSize(height, heightSpec));
    }

    @Override protected void onLayout(boolean changed, int left, int top, int right, int bottom) {
        int contentHeight = getHeight() - getPaddingTop() - getPaddingBottom();
        int nextLeft = getPaddingLeft();
        if (voiceVisible()) {
            place(voice, nextLeft, contentHeight);
            nextLeft = voice.getRight() + ui.dp(4);
        }
        place(add, nextLeft, contentHeight);
        place(permission, add.getRight() + ui.dp(6), contentHeight);
        place(send, getWidth() - getPaddingRight() - send.getMeasuredWidth(), contentHeight);
        int actionsLeft = send.getLeft();
        place(model, actionsLeft - ui.dp(phone ? 8 : 10) - model.getMeasuredWidth(), contentHeight);
    }

    private void place(View child, int left, int contentHeight) {
        int top = getPaddingTop() + Math.round((contentHeight - child.getMeasuredHeight()) / 2f);
        child.layout(left, top, left + child.getMeasuredWidth(), top + child.getMeasuredHeight());
    }

    @Override protected LayoutParams generateDefaultLayoutParams() { return new LayoutParams(LayoutParams.WRAP_CONTENT, LayoutParams.WRAP_CONTENT); }
}
