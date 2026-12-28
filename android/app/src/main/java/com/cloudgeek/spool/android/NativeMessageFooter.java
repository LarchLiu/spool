package com.cloudgeek.spool.android;

import android.content.ClipData;
import android.content.ClipboardManager;
import android.text.TextUtils;
import android.view.Gravity;
import android.view.View;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.util.TimeZone;

/** Shared native MessageFooter, including failure feedback and scoped copy-state timers. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeMessageFooter extends LinearLayout {
    interface Copy { void write(String text); }

    /** 聊天级状态只更新已挂载的按钮，不触发历史行或 Markdown 重绑定。 */
    static final class ForkState {
        private final java.util.Set<NativeMessageFooter> mounted = new java.util.HashSet<>();
        private boolean disabled;

        boolean disabled() { return disabled; }

        void disabled(boolean value) {
            if (disabled == value) return;
            disabled = value;
            for (NativeMessageFooter footer : mounted) footer.updateForkDisabled();
        }
    }

    final TextView author, time;
    final NativeUi.IconButton copy;
    private NativeUi.IconButton fork;
    private Runnable forkAction;
    private ForkState forkState;
    private boolean forkDisabled;
    private String forkLabel = "Fork from here";
    private final NativeUi ui;
    private final boolean mine;
    private final Runnable reset;
    private final NativeCalendarClock.Label calendar = this::refreshTimestamp;
    private long timestamp;
    private boolean visible;
    private String text;
    private String copyState = "idle";
    private NativeDeliveryStatus delivery;
    private String deliveryState = "";
    private Runnable deliveryEdit;

    NativeMessageFooter(NativeUi ui, boolean mine, String name, String text, long timestamp) {
        this(ui, mine, name, text, timestamp, System.currentTimeMillis(), TimeZone.getDefault(), value -> {
            ClipboardManager clipboard = (ClipboardManager) ui.context.getSystemService(android.content.Context.CLIPBOARD_SERVICE);
            if (clipboard == null) throw new IllegalStateException("Clipboard unavailable");
            clipboard.setPrimaryClip(ClipData.newPlainText(ui.t("Message"), value));
        });
    }

    NativeMessageFooter(NativeUi ui, boolean mine, String name, String text, long timestamp,
            long now, TimeZone zone, Copy writer) {
        super(ui.context); this.ui = ui; this.mine = mine;
        this.timestamp = timestamp; this.text = text;
        setGravity((mine ? Gravity.END : Gravity.START) | Gravity.CENTER_VERTICAL);
        NativeMessageTime formatted = NativeMessageTime.format(timestamp, ui.locale, now, zone);
        author = ui.text(name == null ? "" : name, 11, ui.muted);
        author.setSingleLine(); author.setMaxWidth(ui.dp(140)); author.setEllipsize(TextUtils.TruncateAt.END);
        ui.preciseText(author, true); ui.fixedLineHeight(author, 1);
        time = ui.text(formatted == null ? "" : formatted.label, 11, ui.muted);
        time.setSingleLine(); time.setContentDescription(formatted == null ? "" : formatted.title);
        time.setFontFeatureSettings("tnum"); ui.preciseText(time, true); ui.fixedLineHeight(time, 1);
        copy = ui.icon("copy", 13, ui.t("Copy message"), () -> {});
        copyPadding();
        copy.setBackground(ui.states(0, 6, 0, ui.soft, 0));
        ui.chatText(author, "text.meta", false); ui.chatText(time, "text.meta", false);
        ui.chatIcon(copy, 6, true);
        reset = () -> { copyState = "idle"; feedback("copy", "Copy message", false); };
        copy.setOnClickListener(view -> {
            String next;
            try { writer.write(this.text); next = "copied"; }
            catch (RuntimeException error) { next = "failed"; }
            boolean changed = !next.equals(copyState);
            copyState = next;
            feedback(next.equals("copied") ? "check" : "circle-alert", next.equals("copied") ? "Message copied" : "Could not copy message", changed);
            if (changed) { copy.removeCallbacks(reset); copy.postDelayed(reset, 2000); }
        });
        copy.setEnabled(!text.isEmpty());
        if (mine && !author.getText().toString().isEmpty()) add(author, -2);
        if (mine && formatted != null) add(time, -2);
        add(copy, ui.dp(28));
        if (!mine && formatted != null) add(time, -2);
        setMinimumHeight(ui.dp(28));
        if (ui.chatPresentation != null) ui.chatPresentation.paint(this, snapshot -> {
            if (snapshot.layoutChanged) metadataMargins();
        });
    }

    void bindText(String value) {
        text = value;
        if (copy.isEnabled() != !value.isEmpty()) copy.setEnabled(!value.isEmpty());
    }

    void forkState(ForkState state) {
        if (forkState != state) {
            if (forkState != null) forkState.mounted.remove(this);
            forkState = state;
            if (state != null && isAttachedToWindow()) state.mounted.add(this);
        }
        updateForkDisabled();
    }

    private void updateForkDisabled() {
        if (fork != null) fork.setEnabled(!(forkState == null ? forkDisabled : forkState.disabled));
    }

    void forkLabel(String label) {
        forkLabel = label == null || label.isEmpty() ? "Fork from here" : label;
        applyForkLabel();
    }

    private void applyForkLabel() {
        if (fork != null) {
            String value = ui.t(forkLabel);
            fork.setContentDescription(value);
            fork.setTooltipText(value);
        }
    }

    void fork(Runnable action, boolean disabled) {
        forkAction = action; forkDisabled = disabled;
        if (mine || action == null) {
            if (fork != null && fork.getParent() == this) { removeView(fork); metadataMargins(); }
            return;
        }
        if (fork == null) {
            fork = ui.icon("split", 13, ui.t(forkLabel), () -> { if (forkAction != null) forkAction.run(); });
            int gap = ui.dp(28) - ui.dp(13);
            fork.setPadding(gap / 2, gap / 2, gap - gap / 2, gap - gap / 2);
            fork.setBackground(ui.states(0, 6, 0, ui.soft, 0));
            ui.chatIcon(fork, 6, true);
        }
        if (fork.getParent() != this) {
            addView(fork, indexOfChild(copy) + 1, new LayoutParams(ui.dp(28), ui.dp(28)));
            metadataMargins();
        }
        applyForkLabel();
        updateForkDisabled();
    }

    void resetFeedback() {
        if (copyState.equals("idle")) return;
        copy.removeCallbacks(reset); reset.run();
    }

    void bindAuthor(String name) {
        if (!mine || author.getText().toString().equals(name)) return;
        author.setText(name);
        if (name.isEmpty()) removeView(author);
        else if (author.getParent() == null) addView(author, delivery == null ? 0 : 1, new LayoutParams(-2, -2));
        metadataMargins();
    }

    void bindTimestamp(long value) {
        if (timestamp == value) return;
        timestamp = value;
        refreshTimestamp(System.currentTimeMillis(), TimeZone.getDefault());
        watchCalendar();
    }

    private void refreshTimestamp(long now, TimeZone zone) {
        NativeMessageTime formatted = NativeMessageTime.format(timestamp, ui.locale, now, zone);
        String label = formatted == null ? "" : formatted.label;
        String title = formatted == null ? "" : formatted.title;
        if (!label.contentEquals(time.getText())) time.setText(label);
        if (!title.equals(time.getContentDescription())) time.setContentDescription(title);
        boolean shown = time.getParent() == this;
        if (shown == (formatted != null)) return;
        if (shown) removeView(time);
        else addView(time, mine ? indexOfChild(copy) : getChildCount(), new LayoutParams(-2, -2));
        metadataMargins();
    }

    private void watchCalendar() {
        NativeCalendarClock.watch(getContext(), calendar, visible && time.getParent() == this);
    }

    @Override public void onVisibilityAggregated(boolean isVisible) {
        super.onVisibilityAggregated(isVisible);
        visible = isVisible && isAttachedToWindow();
        watchCalendar();
    }

    private void metadataMargins() {
        for (int i = 0; i < getChildCount(); i++) {
            LayoutParams params = (LayoutParams) getChildAt(i).getLayoutParams();
            params.setMarginStart(i == 0 ? 0 : ui.chatSpacing(7));
            getChildAt(i).setLayoutParams(params);
        }
    }

    void delivery(String status, Runnable edit) {
        deliveryEdit = edit;
        if (deliveryState.equals(status)) return;
        deliveryState = status;
        if (delivery != null) removeView(delivery);
        delivery = status.isEmpty() ? null : new NativeDeliveryStatus(ui, status, () -> { if (deliveryEdit != null) deliveryEdit.run(); });
        if (delivery != null) addView(delivery, 0, new LayoutParams(-2, -2));
        metadataMargins();
    }

    private void add(View child, int width) {
        LayoutParams params = new LayoutParams(width, child == copy ? ui.dp(28) : -2);
        if (getChildCount() > 0) params.setMarginStart(ui.dp(7));
        addView(child, params);
    }

    private void feedback(String icon, String key, boolean announce) {
        copy.setKind(icon); copyPadding(); copy.setContentDescription(ui.t(key));
        if (announce) copy.announceForAccessibility(ui.t(key));
    }

    private void copyPadding() {
        int gap = ui.dp(28) - ui.dp(13);
        copy.setPadding(gap / 2, gap / 2, gap - gap / 2, gap - gap / 2);
    }

    @Override protected void onMeasure(int widthSpec, int heightSpec) {
        int maximum = ui.dp(140);
        if (author.getParent() == this && MeasureSpec.getMode(widthSpec) != MeasureSpec.UNSPECIFIED) {
            // CSS lets the ellipsized author shrink before the no-wrap timestamp and copy control.
            int fixed = getPaddingLeft() + getPaddingRight() + ui.dp(28 + 7 * (getChildCount() - 1));
            if (delivery != null) {
                delivery.measure(MeasureSpec.makeMeasureSpec(0, MeasureSpec.UNSPECIFIED), heightSpec);
                fixed += delivery.getMeasuredWidth();
            }
            if (time.getParent() == this) {
                time.measure(MeasureSpec.makeMeasureSpec(0, MeasureSpec.UNSPECIFIED), heightSpec);
                fixed += time.getMeasuredWidth();
            }
            maximum = Math.min(maximum, Math.max(0, MeasureSpec.getSize(widthSpec) - fixed));
        }
        if (author.getMaxWidth() != maximum) author.setMaxWidth(maximum);
        super.onMeasure(widthSpec, heightSpec);
    }

    @Override protected void onAttachedToWindow() {
        super.onAttachedToWindow();
        if (forkState != null) forkState.mounted.add(this);
        // 虚拟化缓存可能跳过绑定，重新挂载时必须读取当前聊天状态。
        updateForkDisabled();
    }

    @Override protected void onDetachedFromWindow() {
        if (forkState != null) forkState.mounted.remove(this);
        visible = false;
        watchCalendar();
        resetFeedback();
        super.onDetachedFromWindow();
    }
}
