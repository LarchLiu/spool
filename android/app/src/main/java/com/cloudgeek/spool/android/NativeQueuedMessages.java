package com.cloudgeek.spool.android;

import android.text.TextUtils;
import android.view.Gravity;
import android.view.MotionEvent;
import android.view.View;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.function.Consumer;
import java.util.function.BiConsumer;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;

/**
 * Messages waiting for the running turn, attached to the top of the composer box. A long queue
 * scrolls within the height the Web composer gives it, so it never pushes the composer away.
 */
// 依赖 NativeUi 与队列业务操作回调，仅程序化构造，不支持 XML 布局加载。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeQueuedMessages extends ScrollView {
    private final NativeDomainPresentation chrome;
    static final int MAX_HEIGHT_DP = 132, ROW_HEIGHT_DP = 34;
    private final NativeUi ui;
    private final LinearLayout list;
    private final Consumer<String> steer, delete, edit;
    private final BiConsumer<String, String> move;
    private boolean busy;
    private boolean dragging;
    private String dragBefore, originalBefore, pendingID, pendingBefore;
    private View dragRow, dragGrip;
    private android.graphics.drawable.Drawable dragBackground;
    private Runnable stopDragPainting;
    private int dragPointer = MotionEvent.INVALID_POINTER_ID, dragStartScroll;
    private float dragStartY, dragY;
    private Map<String, Float> positions;
    private final Runnable dragScroll = this::scrollDrag;
    private final android.view.animation.DecelerateInterpolator reorderInterpolator = new android.view.animation.DecelerateInterpolator();
    private NativePopover menu;
    private String shown = "";

    NativeQueuedMessages(NativeUi parent, Consumer<String> steer, Consumer<String> delete,
                         Consumer<String> edit, BiConsumer<String, String> move) {
        super(parent.context);
        chrome = new NativeDomainPresentation(parent, this);
        NativeUi ui = chrome.ui;
        this.ui = ui; this.steer = steer; this.delete = delete; this.edit = edit; this.move = move;
        NativeLocalPresentation.observe(ui, this);
        list = new LinearLayout(ui.context);
        list.setOrientation(LinearLayout.VERTICAL);
        addView(list, new LayoutParams(-1, -2));
        android.graphics.drawable.GradientDrawable surface = ui.shape(ui.elevated, 12, ui.borderStrong);
        surface.setCornerRadii(new float[] {ui.dp(12), ui.dp(12), ui.dp(12), ui.dp(12), 0, 0, 0, 0});
        // The composer supplies the bottom edge; the queue only has a top and two sides.
        // Its stroke is pushed below the view and clipped here, because the composer does not clip children
        // and a rounded-path outline cannot clip before API 33.
        setBackground(new android.graphics.drawable.InsetDrawable(surface, 0, 0, 0, -ui.dp(1)) {
            @Override public void draw(android.graphics.Canvas canvas) {
                int save = canvas.save();
                canvas.clipRect(getBounds());
                super.draw(canvas);
                canvas.restoreToCount(save);
            }
        });
        setPadding(ui.dp(1), ui.dp(1), ui.dp(1), 0); NativeDomainPresentation.find(ui).padding(this, 1, 0);
        chrome.paint(this, next -> queueSurface(next));
        setClipToOutline(true);
        // Like the Web overflow, a queue with more rows than fit keeps a visible scroll position.
        setScrollbarFadingEnabled(false);
        setOverScrollMode(OVER_SCROLL_IF_CONTENT_SCROLLS);
        setContentDescription(ui.t("Queued messages"));
        setVisibility(GONE);
    }

    private void queueSurface(NativeAppearanceSnapshot next) {
        WebPalette palette = next.palette;
        android.graphics.drawable.GradientDrawable surface = ui.shape(palette.elevated, chrome.corner(next, 12), NativeDomainPresentation.color(next, "border"));
        float radius = ui.dp(chrome.corner(next, 12)); surface.setCornerRadii(new float[] {radius,radius,radius,radius,0,0,0,0});
        setBackground(new android.graphics.drawable.InsetDrawable(surface, 0, 0, 0, -ui.dp(1)) {
            @Override public void draw(android.graphics.Canvas canvas) { int checkpoint = canvas.save(); canvas.clipRect(getBounds()); super.draw(canvas); canvas.restoreToCount(checkpoint); }
        });
    }

    @Override public boolean onInterceptTouchEvent(MotionEvent event) {
        if (dragRow != null) return true;
        if (!busy && list.getChildCount() > 1 && event.getActionMasked() == MotionEvent.ACTION_DOWN) {
            for (int i = 0; i < list.getChildCount(); i++) {
                LinearLayout row = (LinearLayout) list.getChildAt(i);
                View grip = row.getChildAt(0);
                float x = event.getX() + getScrollX() - list.getLeft() - row.getX() - grip.getX();
                float y = event.getY() + getScrollY() - list.getTop() - row.getY() - grip.getY();
                if (!grip.isEnabled() || x < 0 || x >= grip.getWidth() || y < 0 || y >= grip.getHeight()) continue;
                // Own the touch from the handle down, so ScrollView never steals a reorder gesture.
                // Unlike a system drag shadow, the actual row stays clipped inside the queue.
                for (int at = 0; at < list.getChildCount(); at++) {
                    View child = list.getChildAt(at);
                    child.animate().cancel(); child.setTranslationY(0);
                }
                positions = null;
                dragRow = row; dragGrip = grip; dragBackground = row.getBackground();
                dragPointer = event.getPointerId(0);
                dragStartY = dragY = event.getY(); dragStartScroll = getScrollY();
                dragBefore = originalBefore = i + 1 < list.getChildCount() ? (String) list.getChildAt(i + 1).getTag() : "";
                grip.requestFocus(); grip.setPressed(true);
                requestDisallowInterceptTouchEvent(true);
                if (menu != null) { menu.dismiss(); menu = null; }
                return true;
            }
        }
        return super.onInterceptTouchEvent(event);
    }

    // The intercepted handle owns click/accessibility actions; a tap calls its performClick.
    @android.annotation.SuppressLint("ClickableViewAccessibility")
    @Override public boolean onTouchEvent(MotionEvent event) {
        if (dragRow == null) return super.onTouchEvent(event);
        int action = event.getActionMasked(), pointer = event.findPointerIndex(dragPointer);
        if (action == MotionEvent.ACTION_CANCEL || pointer < 0
                || (action == MotionEvent.ACTION_POINTER_UP && event.getPointerId(event.getActionIndex()) == dragPointer)) {
            finishDrag(false);
            return true;
        }
        dragY = event.getY(pointer);
        if (action == MotionEvent.ACTION_MOVE) {
            if (!dragging && Math.abs(dragY - dragStartY) >= ui.dp(5)) {
                dragging = true;
                View moving = dragRow;
                // 绘制绑定属于这次拖动的行，不捕获随后会清空或换行的 dragRow 字段。
                stopDragPainting = chrome.paint(moving, next -> moving.setBackground(ui.shape(
                        next.palette.elevated, chrome.corner(next, 9),
                        NativeDomainPresentation.color(next, "border"))));
                moving.setElevation(ui.dp(4));
            }
            if (dragging) {
                updateDrag();
                removeCallbacks(dragScroll); scrollDrag();
            }
        } else if (action == MotionEvent.ACTION_UP) {
            if (dragging) updateDrag();
            else dragGrip.performClick();
            finishDrag(true);
        }
        return true;
    }

    private void updateDrag() {
        float offset = dragY - dragStartY + getScrollY() - dragStartScroll;
        float top = getScrollY() + getPaddingTop() - list.getTop() - dragRow.getTop();
        float bottom = getScrollY() + getHeight() - getPaddingBottom() - list.getTop() - dragRow.getBottom();
        dragRow.setTranslationY(Math.max(top, Math.min(offset, bottom)));
        // Compare stable layout midpoints, not the animated neighbors. Keep the original grab
        // offset so touching near a handle's edge cannot make the target jump on pickup.
        String before = before(dragRow.getTop() + dragRow.getHeight() / 2f + offset);
        if (!before.equals(dragBefore)) { dragBefore = before; markDrop(before); }
    }

    private void finishDrag(boolean commit) {
        if (dragRow == null) return;
        String id = (String) dragRow.getTag(), before = dragBefore;
        boolean changed = commit && dragging && !before.equals(originalBefore);
        rememberPositions();
        dragging = false; removeCallbacks(dragScroll);
        dragGrip.setPressed(false);
        if (stopDragPainting != null) { stopDragPainting.run(); stopDragPainting = null; }
        dragRow.setBackground(dragBackground); dragRow.setElevation(0);
        dragRow = dragGrip = null; dragBackground = null;
        dragPointer = MotionEvent.INVALID_POINTER_ID;
        requestDisallowInterceptTouchEvent(false);
        if (changed) moveMessage(id, before);
        else requestLayout();
    }

    private void scrollDrag() {
        if (!dragging || busy) return;
        int direction = dragY < ui.dp(24) ? -1 : dragY > getHeight() - ui.dp(24) ? 1 : 0;
        if (direction == 0 || !canScrollVertically(direction)) return;
        scrollBy(0, direction * ui.dp(8)); updateDrag();
        postDelayed(dragScroll, 16);
    }

    @Override protected void onDetachedFromWindow() {
        finishDrag(false);
        for (int i = 0; i < list.getChildCount(); i++) list.getChildAt(i).animate().cancel();
        if (menu != null) menu.dismiss();
        super.onDetachedFromWindow();
    }

    private String before(float y) {
        for (int i = 0; i < list.getChildCount(); i++) {
            View row = list.getChildAt(i);
            if (row == dragRow) continue;
            if (y < row.getTop() + row.getHeight() / 2f) return (String) row.getTag();
        }
        return "";
    }

    private void markDrop(String id) {
        int from = -1, to = list.getChildCount();
        for (int i = 0; i < list.getChildCount(); i++) {
            if (list.getChildAt(i) == dragRow) from = i;
            if (list.getChildAt(i).getTag().equals(id)) to = i;
        }
        if (to > from) to--;
        for (int i = 0; i < list.getChildCount(); i++) {
            View row = list.getChildAt(i);
            if (row == dragRow) continue;
            float offset = i > from && i <= to ? -dragRow.getHeight()
                    : i < from && i >= to ? dragRow.getHeight() : 0;
            if (android.animation.ValueAnimator.areAnimatorsEnabled())
                row.animate().translationY(offset).setDuration(180).setInterpolator(reorderInterpolator).start();
            else { row.animate().cancel(); row.setTranslationY(offset); }
        }
    }

    private void rememberPositions() {
        positions = new HashMap<>();
        for (int i = 0; i < list.getChildCount(); i++) {
            View row = list.getChildAt(i);
            positions.put((String) row.getTag(), row.getY());
        }
    }

    private void moveMessage(String id, String before) {
        rememberPositions();
        pendingID = id; pendingBefore = before;
        View moving = null;
        for (int i = 0; i < list.getChildCount(); i++)
            if (id.equals(list.getChildAt(i).getTag())) moving = list.getChildAt(i);
        if (moving != null) {
            list.removeView(moving);
            int at = list.getChildCount();
            for (int i = 0; i < list.getChildCount(); i++)
                if (before.equals(list.getChildAt(i).getTag())) { at = i; break; }
            list.addView(moving, at);
        }
        move.accept(id, before);
    }

    @Override protected void onLayout(boolean changed, int left, int top, int right, int bottom) {
        super.onLayout(changed, left, top, right, bottom);
        if (positions == null) return;
        for (int i = 0; i < list.getChildCount(); i++) {
            View row = list.getChildAt(i);
            row.animate().cancel(); row.setAlpha(1);
            Float previous = positions.get(row.getTag());
            row.setTranslationY(previous == null ? 0 : previous - row.getTop());
            if (android.animation.ValueAnimator.areAnimatorsEnabled())
                row.animate().translationY(0).setDuration(180).setInterpolator(reorderInterpolator).start();
            else row.setTranslationY(0);
        }
        positions = null;
    }

    @Override protected void onMeasure(int widthSpec, int heightSpec) {
        int limit = ui.dp(MAX_HEIGHT_DP);
        if (MeasureSpec.getMode(heightSpec) != MeasureSpec.UNSPECIFIED) limit = Math.min(limit, MeasureSpec.getSize(heightSpec));
        super.onMeasure(widthSpec, MeasureSpec.makeMeasureSpec(limit, MeasureSpec.AT_MOST));
    }

    void bind(JSONArray messages, boolean running, boolean busy) { bind(messages, running, busy, true); }

    void bind(JSONArray messages, boolean running, boolean busy, boolean canSteer) {
        int count = messages == null ? 0 : messages.length();
        String state = count == 0 ? "" : messages + "|" + running + "|" + busy + "|" + canSteer;
        if (state.equals(shown)) return;
        shown = state;
        this.busy = busy;
        finishDrag(false);
        if (positions == null) rememberPositions();
        if (!busy) { pendingID = null; pendingBefore = null; }
        if (menu != null) { menu.dismiss(); menu = null; }
        List<JSONObject> ordered = new ArrayList<>();
        JSONObject moving = null;
        for (int i = 0; i < count; i++) {
            JSONObject message = messages.optJSONObject(i);
            if (message == null) continue;
            if (message.optString("id").equals(pendingID)) moving = message;
            else ordered.add(message);
        }
        if (moving != null) {
            int at = ordered.size();
            for (int i = 0; i < ordered.size(); i++)
                if (ordered.get(i).optString("id").equals(pendingBefore)) { at = i; break; }
            ordered.add(at, moving);
        }
        for (int i = 0; i < list.getChildCount(); i++) list.getChildAt(i).animate().cancel();
        list.removeAllViews();
        setVisibility(count == 0 ? GONE : VISIBLE);
        for (int i = 0; i < ordered.size(); i++) {
            JSONObject message = ordered.get(i);
            final String id = message.optString("id");
            String deliveryStatus = message.optString("delivery_status");
            String sendError = message.optString("send_error");
            JSONObject voice = message.optJSONObject("voice");
            String body = message.optString("message").trim();
            JSONArray files = message.optJSONArray("attachments");
            List<String> names = new ArrayList<>();
            boolean images = false, documents = false;
            if (files != null) {
                for (int file = 0; file < files.length(); file++) {
                    String name = files.optString(file);
                    names.add(name);
                    if (!NativeFileData.imageType(name).isEmpty()) images = true;
                    else documents = true;
                }
            }
            if (body.isEmpty()) body = voice != null ? ui.t("Voice message") : String.join(", ", names);
            LinearLayout row = ui.row();
            row.setTag(id);
            row.setPadding(ui.dp(12), ui.dp(2), ui.dp(8), ui.dp(2)); NativeDomainPresentation.find(ui).padding(row, 2, 2);
            // A minimum like the Web row, so larger font scales grow the row instead of clipping it.
            row.setMinimumHeight(ui.dp(ROW_HEIGHT_DP));
            if (i > 0) {
                int color = ui.dark ? androidx.core.graphics.ColorUtils.blendARGB(ui.line, ui.borderStrong, .65f) : ui.line;
                android.graphics.drawable.LayerDrawable divider = new android.graphics.drawable.LayerDrawable(
                        new android.graphics.drawable.Drawable[] {ui.shape(color, 0, 0)});
                divider.setLayerHeight(0, ui.dp(1)); divider.setLayerGravity(0, Gravity.TOP);
                row.setBackground(divider);
            }
            if (count > 1) {
                NativeUi.IconButton grip = ui.icon("grip_vertical", 15, ui.t("Drag to reorder"), () -> {});
                grip.setPadding(ui.dp(5.5f), ui.dp(5.5f), ui.dp(5.5f), ui.dp(5.5f)); NativeDomainPresentation.find(ui).padding(grip, 5.5f, 5.5f);
                boolean provisional = false;
                for (JSONObject entry : ordered) provisional |= !entry.optString("delivery_status").isEmpty();
                grip.setEnabled(!busy && !provisional);
                final int index = i;
                grip.setOnKeyListener((view, code, event) -> {
                    if (event.getAction() != android.view.KeyEvent.ACTION_DOWN || !view.isEnabled()) return false;
                    if (code == android.view.KeyEvent.KEYCODE_DPAD_UP && index > 0) {
                        moveMessage(id, ordered.get(index - 1).optString("id")); return true;
                    }
                    if (code == android.view.KeyEvent.KEYCODE_DPAD_DOWN && index < count - 1) {
                        moveMessage(id, index + 2 < count ? ordered.get(index + 2).optString("id") : ""); return true;
                    }
                    return false;
                });
                LinearLayout.LayoutParams gripParams = new LinearLayout.LayoutParams(ui.dp(26), ui.dp(26));
                gripParams.rightMargin = ui.dp(8);
                row.addView(grip, gripParams);
            } else {
                LinearLayout.LayoutParams iconParams = new LinearLayout.LayoutParams(ui.dp(15), ui.dp(15));
                iconParams.rightMargin = ui.dp(8);
                row.addView(ui.decorativeIcon("list_end", 15), iconParams);
            }
            if (voice != null) {
                LinearLayout voiceBadge = ui.row();
                voiceBadge.setGravity(Gravity.CENTER_VERTICAL);
                voiceBadge.setContentDescription(ui.t("Voice message"));
                voiceBadge.addView(ui.decorativeIcon("mic", 14), new LinearLayout.LayoutParams(ui.dp(14), ui.dp(14)));
                TextView dur = NativeDomainPresentation.find(ui).label(NativeVoiceRecorder.formatDuration(voice.optInt("duration_ms", 0)), "text.meta");
                dur.setSingleLine(true);
                LinearLayout.LayoutParams durParams = new LinearLayout.LayoutParams(-2, -2);
                durParams.leftMargin = ui.dp(4);
                voiceBadge.addView(dur, durParams);
                LinearLayout.LayoutParams voiceParams = new LinearLayout.LayoutParams(-2, -2);
                voiceParams.rightMargin = ui.dp(8);
                row.addView(voiceBadge, voiceParams);
            }
            if (!names.isEmpty()) {
                LinearLayout attachments = ui.row();
                attachments.setContentDescription(NativeLocalPresentation.compose(ui, ui.t("Attachments"), ": ", String.join(", ", names)));
                attachments.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_YES);
                if (images) attachments.addView(ui.decorativeIcon("image", 15), new LinearLayout.LayoutParams(ui.dp(15), ui.dp(15)));
                if (documents) {
                    LinearLayout.LayoutParams fileParams = new LinearLayout.LayoutParams(ui.dp(15), ui.dp(15));
                    if (images) fileParams.leftMargin = ui.dp(4);
                    attachments.addView(ui.decorativeIcon("file_text", 15), fileParams);
                }
                LinearLayout.LayoutParams attachmentParams = new LinearLayout.LayoutParams(-2, -2);
                attachmentParams.rightMargin = ui.dp(8);
                row.addView(attachments, attachmentParams);
            }
            TextView text = NativeDomainPresentation.find(ui).label(body, "text.ui");
            text.setSingleLine(true); text.setEllipsize(TextUtils.TruncateAt.END);
            row.addView(text, new LinearLayout.LayoutParams(0, -2, 1));
            if (!deliveryStatus.isEmpty() || !sendError.isEmpty()) {
                LinearLayout.LayoutParams statusParams = new LinearLayout.LayoutParams(-2, -2);
                statusParams.leftMargin = ui.dp(8);
                NativeDeliveryStatus status = new NativeDeliveryStatus(ui, sendError.isEmpty() ? deliveryStatus : "failed", null);
                if (!sendError.isEmpty()) {
                    status.setTooltipText(sendError);
                    status.setContentDescription(NativeLocalPresentation.compose(ui, ui.t("Send failed"), ": ", sendError));
                }
                row.addView(status, statusParams);
            }
            if (deliveryStatus.equals("sending")) {
                list.addView(row, new LinearLayout.LayoutParams(-1, -2));
                continue;
            }
            // 运行中不能提升 slash 正文；普通消息和非 slash 语音保留原操作，空闲时仍可立即发送。
            if (deliveryStatus.isEmpty() && sendError.isEmpty()
                    && (!running || canSteer && NativeSlashCommand.supportsSteer(message.optString("message")))) {
                TextView action = NativeDomainPresentation.find(ui).label(ui.t(running ? "Steer" : "Send now"), "text.ui");
                NativeDomainPresentation.find(ui).text(action, "text.ui"); action.setMinimumHeight(ui.dp(26)); action.setSingleLine(true);
                ui.setButtonIcon(action, "corner_down_right", 14, false);
                action.setCompoundDrawablePadding(ui.dp(5));
                android.content.res.ColorStateList colors = new android.content.res.ColorStateList(
                        new int[][] {{android.R.attr.state_pressed}, {android.R.attr.state_hovered}, {}},
                        new int[] {ui.text, ui.text, ui.muted});
                action.setTextColor(colors); action.setCompoundDrawableTintList(colors); chrome.textColor(action, next -> NativeDomainPresentation.color(next, "muted"));
                // The fixed CSS line box ignores minimum heights, so padding keeps the 26dp tap height of the icons.
                float line = action instanceof NativeTextView ? ((NativeTextView) action).lineBox : action.getLineHeight();
                int vertical = Math.max(ui.dp(4), (int) Math.ceil((ui.dp(26) - line) / 2));
                action.setGravity(Gravity.CENTER); action.setPadding(ui.dp(8), vertical, ui.dp(8), vertical);
                action.setBackground(ui.states(0, 7, 0, ui.hover, 0, ui.hover)); NativeDomainPresentation.find(ui).paint(action, next -> action.setBackground(ui.states(0, NativeDomainPresentation.find(ui).corner(next, 7), 0, next.palette.hover, 0, next.palette.hover)));
                action.setFocusable(true); action.setEnabled(!busy); action.setAlpha(busy ? .5f : 1);
                ui.buttonKeys(action);
                action.setOnClickListener(view -> steer.accept(id));
                LinearLayout.LayoutParams actionParams = new LinearLayout.LayoutParams(-2, -2);
                actionParams.leftMargin = ui.dp(8); actionParams.rightMargin = ui.dp(8);
                row.addView(action, actionParams);
            }
            NativeUi.IconButton remove = ui.icon("trash", 15, ui.t("Delete queued message"), () -> delete.accept(id));
            remove.setPadding(ui.dp(5.5f), ui.dp(5.5f), ui.dp(5.5f), ui.dp(5.5f)); NativeDomainPresentation.find(ui).padding(remove, 5.5f, 5.5f);
            remove.setEnabled(!busy);
            row.addView(remove, new LinearLayout.LayoutParams(ui.dp(26), ui.dp(26)));
            NativeUi.IconButton more = ui.icon("more", 16, ui.t("Queued message actions"), () -> {});
            more.setPadding(ui.dp(5), ui.dp(5), ui.dp(5), ui.dp(5)); NativeDomainPresentation.find(ui).padding(more, 5, 5);
            more.setEnabled(!busy);
            more.setOnClickListener(view -> {
                menu = NativePopover.queuedMessage(ui, () -> { menu.dismiss(); edit.accept(id); });
                menu.show(more, true);
            });
            LinearLayout.LayoutParams moreParams = new LinearLayout.LayoutParams(ui.dp(26), ui.dp(26));
            moreParams.leftMargin = ui.dp(8);
            row.addView(more, moreParams);
            list.addView(row, new LinearLayout.LayoutParams(-1, -2));
        }
    }

    int rows() { return getVisibility() == View.VISIBLE ? list.getChildCount() : 0; }
}
