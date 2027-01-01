package com.cloudgeek.spool.android;

import android.view.Gravity;
import android.view.MotionEvent;
import android.view.View;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.ImageView;
import android.widget.TextView;
import java.util.ArrayList;
import java.util.List;
import java.util.function.Function;
import org.json.JSONArray;
import org.json.JSONObject;

/** Shared recent/project chat row, with independent operator tooltip and open-chat hit targets. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeChatLink extends LinearLayout {
    final LinearLayout open;
    final TextView title;
    final NativeChatOperators operators;
    final NativeSpinner spinner;
    final FrameLayout agent;
    final TextView age;
    final String chatID;
    private final NativeUi ui;
    private final String titleValue, originKey, originStatusKey;
    private final long updatedAt;
    private String updatedTitle = "", timestampLocale = "";
    private java.util.TimeZone timestampZone;
    private boolean pointerHovered;
    private float leading;
    ImageView notification;
    private String notificationKind = "";

    NativeChatLink(NativeUi ui, JSONObject chat, boolean nested, boolean selected, String activeBackend, Function<String, JSONObject> person, Runnable select) {
        super(ui.context); setGravity(Gravity.CENTER_VERTICAL); setPadding(ui.dp(nested ? 32 : 9), ui.dp(5), ui.dp(9), ui.dp(5)); setSelected(selected); setAddStatesFromChildren(true);
        this.ui = ui; leading = nested ? 32 : 9; paintBackground(selected);
        if (ui.chatPresentation != null) setMinimumHeight(ui.dp(31));
        chatID = chat.optString("id"); updatedAt = chat.optLong("updated_at");
        List<JSONObject> members = new ArrayList<>(); JSONArray participants = chat.optJSONArray("participants"); if (participants != null) for (int i = 0; i < participants.length(); i++) members.add(person.apply(participants.optJSONObject(i).optString("id")));
        operators = members.isEmpty() ? null : new NativeChatOperators(ui, members);
        if (operators != null) { addView(operators); }
        // 被动子视图可能带悬停 tooltip，拦截触摸由 open 统一处理点击与长按。
        open = new LinearLayout(ui.context) {
            @Override public boolean onInterceptTouchEvent(MotionEvent event) { return true; }
        };
        open.setOrientation(HORIZONTAL); open.setGravity(Gravity.CENTER_VERTICAL);
        open.setFocusable(true); open.setOnClickListener(view -> select.run());
        LayoutParams button = new LayoutParams(0, -1, 1); if (operators != null) button.setMarginStart(ui.dp(9)); addView(open, button);
        if (operators == null) {
            agent = new FrameLayout(ui.context); String backend = selected && !activeBackend.isEmpty() ? activeBackend : chat.optString("backend"); android.widget.ImageView icon = ui.decorativeIcon(NativeAgentPresentation.icon(backend), 14); icon.setColorFilter(ui.text); agent.addView(icon, new FrameLayout.LayoutParams(ui.dp(14), ui.dp(14), Gravity.CENTER)); open.addView(agent, new LayoutParams(ui.dp(16), ui.dp(16)));
        } else agent = null;
        titleValue = chat.optString("title");
        String label = titleValue.equals("New chat") ? ui.t("New chat") : titleValue;
        title = ui.text(label, 13, ui.text); ui.fixedLineHeight(title, 21f / 13); ui.preciseText(title); title.setSingleLine(true); title.setEllipsize(android.text.TextUtils.TruncateAt.END);
        if (ui.chatPresentation != null) ui.chatPresentation.preparedLabel(title, "text.ui");
        LayoutParams copy = new LayoutParams(0, ui.chatPresentation == null ? -1 : -2, 1); if (operators == null) copy.setMarginStart(ui.dp(9)); open.addView(title, copy);
        spinner = chat.optString("status").equals("running") ? new NativeSpinner(ui, 11, ui.t("Working"), true) : null;
        if (spinner != null) { LayoutParams at = new LayoutParams(ui.dp(11), ui.dp(11)); at.setMarginStart(ui.dp(13)); at.setMarginEnd(ui.dp(4)); open.addView(spinner, at); }
        JSONObject source = chat.optJSONObject("native_history");
        originKey = source == null ? chat.optBoolean("local_session") ? "Local session" : ""
                : chat.optBoolean("local_session") && !NativeChatState.canEdit(chat) ? "Native history · Read only" : "Native history";
        originStatusKey = source == null ? "" : NativeChatState.nativeHistoryStatusKey(source);
        age = NativeMessageTime.sidebarAge(updatedAt, System.currentTimeMillis()) == null ? null : ui.text("", 11, ui.muted);
        if (age != null) {
            age.setTag("chat-updated-at"); age.setSingleLine(true); age.setGravity(Gravity.CENTER_VERTICAL); age.setFontFeatureSettings("tnum");
            ui.fixedLineHeight(age, 13f / 11); ui.preciseText(age); age.setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO);
            if (ui.chatPresentation != null) ui.chatPresentation.preparedLabel(age, "text.meta");
            LayoutParams at = new LayoutParams(-2, ui.chatPresentation == null ? -1 : -2); at.setMarginStart(ui.dp(9)); open.addView(age, at);
        }
        if (ui.chatPresentation != null) {
            if (spinner != null) spinner.bindChat(ui.chatPresentation);
            ui.chatPresentation.paintPrepared(this, snapshot -> {
                if (snapshot.layoutChanged) indent(leading);
                if (snapshot.paletteChanged || snapshot.shapeChanged) paintBackground(selected);
                if (snapshot.paletteChanged) {
                    if (agent != null) ((ImageView) agent.getChildAt(0)).setColorFilter(ui.chatColor("text", ui.text));
                    paintNotification();
                }
            });
        }
        refreshTime(System.currentTimeMillis());
        NativeLocalPresentation.onLocaleChange(ui, this, () -> refreshTime(System.currentTimeMillis()));
        open.setAccessibilityDelegate(new View.AccessibilityDelegate() { @Override public void onInitializeAccessibilityNodeInfo(View view, android.view.accessibility.AccessibilityNodeInfo info) { super.onInitializeAccessibilityNodeInfo(view, info); info.setClassName("android.widget.Button"); info.setSelected(selected); } });
    }

    private void paintBackground(boolean selected) {
        int background = selected ? ui.chatColor("selected", ui.selected) : 0;
        int interaction = selected ? background : ui.chatColor("hover", ui.hover);
        float corner = ui.chatPresentation == null ? 10 : ui.chatPresentation.corner(10);
        // 与 Web active 优先级一致：已选会话在悬停或按下时仍保留选中背景。
        setBackground(ui.states(background, corner, 0, interaction, background, interaction));
    }

    /** 看板关联会话保留独立缩进，密度更新不能把它恢复成普通项目行。 */
    void indent(float normal) {
        leading = normal;
        // 与 Web 会话行一致：密度改变纵向间距，层级缩进和横向目标保持不变。
        setPadding(ui.dp(leading), ui.chatSpacing(5), ui.dp(9), ui.chatSpacing(5));
    }

    void refreshTime(long now) { refreshTime(now, java.util.TimeZone.getDefault()); }

    void refreshTime(long now, java.util.TimeZone zone) {
        if (age != null) {
            String label = NativeMessageTime.sidebarAge(updatedAt, now);
            if (!age.getText().toString().equals(label)) age.setText(label);
            // 相对时间按已过时长计算，只有提示中的绝对时间取决于时区。
            if (!zone.equals(timestampZone) || !ui.locale.equals(timestampLocale)) {
                timestampZone = zone; timestampLocale = ui.locale;
                NativeMessageTime time = NativeMessageTime.format(updatedAt, ui.locale, now, zone);
                updatedTitle = time == null ? "" : time.title;
            }
        }
        updateAgeVisibility();
    }

    @Override public boolean dispatchHoverEvent(MotionEvent event) {
        pointerHovered = event.getActionMasked() != MotionEvent.ACTION_HOVER_EXIT;
        updateAgeVisibility();
        return super.dispatchHoverEvent(event);
    }

    private void updateAgeVisibility() {
        boolean idle = spinner == null && notificationKind.isEmpty();
        if (age != null) age.setVisibility(idle && !pointerHovered ? VISIBLE : GONE);
        String label = titleValue.equals("New chat") ? ui.t("New chat") : titleValue;
        String description = label + (originKey.isEmpty() ? "" : ", " + ui.t(originKey))
                + (originStatusKey.isEmpty() ? "" : ", " + ui.t(originStatusKey))
                + (spinner == null ? "" : ", " + ui.t("Working"));
        String notificationLabel = notificationKind.isEmpty() ? "" : ui.t(notificationKind.equals("work_recovery")
                ? "Work auto-recovery" : notificationKind.equals("completed") ? "Completed" : notificationKind.equals("failed") ? "Failed" : "Approval required");
        if (notification != null) notification.setContentDescription(notificationLabel);
        String detail = notificationLabel.isEmpty() ? idle ? updatedTitle : "" : notificationLabel;
        String full = description + (detail.isEmpty() ? "" : ", " + detail);
        open.setContentDescription(full);
        open.setTooltipText(idle && !updatedTitle.isEmpty() ? updatedTitle : null);
    }

    void notification(String kind) {
        if (!NativeSessionNotifications.validKind(kind)) kind = "";
        if (notificationKind.equals(kind)) return;
        notificationKind = kind;
        if (kind.isEmpty()) {
            if (notification != null) open.removeView(notification);
            notification = null; updateAgeVisibility(); return;
        }
        if (notification == null) {
            notification = new ImageView(ui.context);
            notification.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
            LayoutParams at = new LayoutParams(ui.dp(16), ui.dp(16)); at.setMarginStart(ui.dp(8));
            open.addView(notification, at);
        }
        paintNotification();
        notification.setTag("session-notification:" + kind);
        updateAgeVisibility();
    }

    private void paintNotification() {
        if (notification == null || notificationKind.isEmpty()) return;
        String icon = notificationKind.equals("work_recovery") ? "info" : notificationKind.equals("completed") ? "circle-check" : notificationKind.equals("failed") ? "circle-x" : "shield-question";
        int color = notificationKind.equals("work_recovery") ? ui.chatColor("muted", ui.muted)
                : notificationKind.equals("completed") ? ui.chatColor("notificationCompleted", ui.notificationCompleted)
                : notificationKind.equals("failed") ? ui.chatColor("notificationFailed", ui.notificationFailed)
                : ui.chatColor("notificationApproval", ui.notificationApproval);
        notification.setImageDrawable(NativeIcons.drawable(ui.context, icon, color, ui.dp(14)));
    }
}
