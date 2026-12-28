package com.cloudgeek.spool.android;

import android.content.res.ColorStateList;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.RectF;
import android.graphics.Typeface;
import android.graphics.drawable.StateListDrawable;
import android.os.Build;
import android.text.InputFilter;
import android.text.InputType;
import android.view.Gravity;
import android.view.KeyEvent;
import android.view.View;
import android.view.ViewGroup;
import android.view.accessibility.AccessibilityNodeInfo;
import android.view.inputmethod.EditorInfo;
import android.widget.Button;
import android.widget.HorizontalScrollView;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.SeekBar;
import android.widget.TextView;
import androidx.core.view.ViewCompat;
import androidx.core.view.accessibility.AccessibilityNodeInfoCompat;
import java.math.BigDecimal;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashMap;
import java.util.HashSet;
import java.util.Iterator;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Objects;
import java.util.Set;
import org.json.JSONArray;
import org.json.JSONObject;

/** 只绑定已发布的原语与 props；不反射、不解释 HTML，也不打开 guest URL。 */
// 依赖 NativeUi 与业务事件分发器，仅程序化构造，不支持 XML 布局加载。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeIUIRenderer extends LinearLayout implements AutoCloseable {
    interface Events { long dispatch(String handlerId, JSONArray args); }
    static final Set<String> TYPES = new HashSet<>(Arrays.asList("Stack", "Row", "Card", "Text", "Stat", "Badge",
            "Button", "Slider", "Select", "RadioGroup", "Checkbox", "Switch", "CheckboxGroup", "Segmented",
            "NumberInput", "Textarea", "Input", "Table", "BarChart", "LineChart", "PieChart"));
    private final NativeUi ui;
    private final Events events;
    private final NativeIUIPresentation presentation;
    private final LinkedHashMap<String, Node> nodes = new LinkedHashMap<>();
    private final java.util.IdentityHashMap<View, Integer> flexBases = new java.util.IdentityHashMap<>();
    private final Set<Long> rejected = new HashSet<>(), dropped = new HashSet<>();
    private long ackSeq, epoch, stateVersion = -1;
    private boolean closed, parked;
    // 只复用 Recycler 已缓存的小型行，不额外持有历史块；表格/选项展开后也按实际 View 数计费。
    private static final int MAX_PARKED_VIEWS = 96;

    NativeIUIRenderer(NativeUi ui, Events events) {
        super(ui.context); this.ui = ui; this.events = events;
        setOrientation(VERTICAL); setClipToPadding(true); setClipChildren(true);
        presentation = new NativeIUIPresentation(ui, this);
    }

    /** 只有新树通过校验并完成绑定才返回 true，通知与错误由 CodeBlock 单独处理。 */
    boolean handle(JSONObject response) {
        if (closed || response == null) return false;
        String type = response.optString("type");
        if (parked && !type.equals("render")) return false;
        long nextEpoch = response.has("runtimeEpoch") ? response.optLong("runtimeEpoch") : response.optLong("epoch", epoch);
        if (nextEpoch < epoch) return false;
        boolean restarted = nextEpoch != epoch;
        if (restarted) { epoch = nextEpoch; ackSeq = 0; stateVersion = -1; rejected.clear(); dropped.clear(); }
        collect(response.optJSONArray("rejectedEventSeqs"), rejected);
        collect(response.optJSONArray("droppedEventSeqs"), dropped);
        long lastDropped = response.optLong("lastDroppedSeq", 0);
        if (lastDropped > 0) dropped.add(lastDropped);
        if (type.equals("error") && response.optString("phase").equals("event") && response.optLong("ackSeq") > 0)
            rejected.add(response.optLong("ackSeq"));
        if (type.equals("render")) {
            long version = response.optLong("stateVersion", stateVersion);
            if (version < stateVersion) return false;
            Object tree = response.opt("tree");
            validate(tree);
            parked = false;
            presentation.resume();
            stateVersion = version;
            HashSet<String> live = new HashSet<>();
            View root = update(tree, "root", live);
            attach(this, root == null ? new ArrayList<>() : Arrays.asList(root), 0);
            Iterator<Node> iterator = nodes.values().iterator();
            while (iterator.hasNext()) { Node node = iterator.next(); if (!live.contains(node.key)) { node.close(); iterator.remove(); } }
            // commit 仅确认共享写入；新树绑定后才合并宿主确认，包含软渲染错误后的恢复。
            ackSeq = Math.max(ackSeq, Math.max(response.optLong("ackSeq", 0), response.optLong("lastAckSeq", 0)));
        }
        // error 不清最近成功树；hard 熔断与来源/源码降级属于 CodeBlock。
        for (Node node : nodes.values()) if (node instanceof Control) ((Control) node).reconcile(restarted);
        // 已完成操作不再引用这些序号，避免长期会话积累反馈集合。
        rejected.removeIf(seq -> !pending(seq)); dropped.removeIf(seq -> !pending(seq));
        return type.equals("render");
    }

    private boolean pending(long seq) {
        for (Node node : nodes.values()) if (node instanceof Control && ((Control) node).pendingSeq == seq) return true;
        return false;
    }
    private static void collect(JSONArray values, Set<Long> target) {
        if (values != null) for (int i = 0; i < Math.min(values.length(), 512); i++) {
            Object value = values.opt(i); if (value instanceof Number && ((Number) value).longValue() > 0) target.add(((Number) value).longValue());
        }
    }

    @Override public void setEnabled(boolean enabled) {
        if (enabled == isEnabled()) return;
        super.setEnabled(enabled);
        if (!parked && nodes != null) for (Node node : nodes.values()) if (node instanceof Control) ((Control) node).paintControl();
    }

    boolean isParked() { return parked; }

    /** 行仍归 Recycler 缓存所有时，可留下无事件的控件外壳，不能沿用上个实例的确认序号或输入连接。 */
    boolean park() {
        if (closed || parked || !isEnabled() || hasFocus() || remainingViews(this, MAX_PARKED_VIEWS) < 0) return false;
        parked = true;
        presentation.suspend();
        for (Node node : nodes.values()) node.presentationBinding.suspend();
        cancelPendingInputEvents(); setPressed(false);
        epoch = ackSeq = 0; stateVersion = -1; rejected.clear(); dropped.clear();
        for (Iterator<Node> it = nodes.values().iterator(); it.hasNext();) {
            Node node = it.next();
            node.props = null;
            if (node instanceof Control) {
                Control control = (Control) node;
                control.handler = null;
                if (control.input != null) {
                    // 迟到的 IME 消息只能到达旧编辑器，不能写入新实例。
                    control.close(); it.remove();
                    // 保留不可见字段外壳的已测量几何，避免 preDraw 退休编辑器时重排聊天。
                    // 新树用正常 attach 替换整个外壳，确保新编辑器重新测量并绘制。
                    if (control.input.getParent() instanceof ViewGroup parent) parent.removeViewInLayout(control.input);
                } else {
                    control.resetDraft(); control.failed = control.invalid = control.open = false;
                    if (control.menu != null) control.menu.setVisibility(GONE);
                }
            }
        }
        // 边缘行可能仍挂在列表上。保留几何位置，不因短暂离屏请求整页布局。
        setVisibility(INVISIBLE);
        return true;
    }

    private static int remainingViews(View view, int remaining) {
        remaining--;
        if (view instanceof ViewGroup) {
            ViewGroup group = (ViewGroup) view;
            for (int i = 0; remaining >= 0 && i < group.getChildCount(); i++)
                remaining = remainingViews(group.getChildAt(i), remaining);
        }
        return remaining;
    }

    @Override public void close() {
        if (closed) return; closed = true;
        for (Node node : nodes.values()) node.close();
        presentation.close();
        nodes.clear(); rejected.clear(); dropped.clear(); removeAllViews();
    }

    private View update(Object raw, String path, Set<String> live) {
        if (raw == null || raw == JSONObject.NULL || raw instanceof Boolean) return null;
        JSONObject element = raw instanceof JSONObject ? (JSONObject) raw : null;
        String type = element == null ? "#text" : element.optString("type");
        String key = path + ":" + type;
        live.add(key);
        Node node = nodes.get(key);
        if (node == null) {
            node = isControl(type) ? new Control(key, type) : new Node(key, type);
            nodes.put(key, node);
        }
        node.props = element == null ? new JSONObject() : element.optJSONObject("props");
        if (node.props == null) node.props = new JSONObject();
        JSONArray children = element == null ? null : element.optJSONArray("children");
        // 容器逐个绑定子节点，不需要在每一层拼接整个子树的文字。
        node.bind(element == null ? text(raw) : node.body == null ? plain(children) : "");
        if (node.body != null && !(node instanceof Control)) {
            ArrayList<View> views = new ArrayList<>();
            if (children != null) for (int i = 0; i < children.length(); i++) {
                View child = update(children.opt(i), path + "." + i, live); if (child != null) views.add(child);
            }
            attach(node.body, views, gap(node.props));
        }
        node.presentationBinding.resume();
        return node.view;
    }

    private static boolean isControl(String type) {
        return Arrays.asList("Button", "Slider", "Select", "RadioGroup", "Checkbox", "Switch", "CheckboxGroup",
                "Segmented", "NumberInput", "Textarea", "Input").contains(type);
    }
    private float gapDp(JSONObject props) { return props.optString("gap").equals("sm") ? 8 : props.optString("gap").equals("lg") ? 18 : 12; }
    private int gap(JSONObject props) { return ui.dp(gapDp(props)); }
    private static String textRole(String variant) {
        switch (variant) {
            case "heading": return "text.heading.md"; case "subheading": return "text.heading.sm";
            case "muted": return "text.secondary"; case "code": return "text.code"; default: return "text.body";
        }
    }
    private void attach(ViewGroup parent, List<View> children, int gap) {
        for (int i = parent.getChildCount() - 1; i >= 0; i--) if (!children.contains(parent.getChildAt(i))) parent.removeViewAt(i);
        for (int i = 0; i < children.size(); i++) {
            View child = children.get(i);
            int margin = i == 0 ? 0 : gap;
            if (parent.getChildAt(i) != child) {
                if (child.getParent() instanceof ViewGroup old) old.removeView(child);
                LayoutParams params = new LayoutParams(parent instanceof Flow ? -2 : -1, -2);
                if (!(parent instanceof Flow)) params.topMargin = margin;
                parent.addView(child, i, params);
            } else if (!(parent instanceof Flow)) {
                LayoutParams params = (LayoutParams) child.getLayoutParams();
                if (params.topMargin != margin) { params.topMargin = margin; child.requestLayout(); }
            }
        }
        if (parent instanceof Flow flow && flow.gap != gap) { flow.gap = gap; flow.requestLayout(); }
    }

    private static void updateText(TextView view, String text) {
        if (!android.text.TextUtils.equals(view.getText(), text)) view.setText(text);
    }

    private TextView styledText(String role) {
        TextView view = ui.text("", 0, ui.text);
        presentation.text(view, role, presentation.snapshot());
        return view;
    }
    private void keyboardFocus(View view) {
        // 非编辑控件沿用 Android 按钮语义：触摸不抢焦点，键盘导航仍可聚焦。
        // DOWN 时 requestFocus 会让聊天列表滚动，移动尚未完成的触摸目标。
        view.setFocusable(true); view.setFocusableInTouchMode(false);
        view.setDefaultFocusHighlightEnabled(false);
    }
    private static int translucent(int color, float opacity) {
        return Math.round(opacity * 255) << 24 | color & 0xffffff;
    }

    private class Node {
        final String key, type;
        String style;
        final View view;
        ViewGroup body;
        JSONObject props = new JSONObject();
        TextView heading, subtitle, value, delta;
        LinearLayout cardHeader;
        android.widget.ImageView toneIcon;
        final NativeIUIPresentation.Binding presentationBinding;
        final ArrayList<TextView> cells = new ArrayList<>();
        final Set<TextView> tableHeaders = new HashSet<>();
        final Set<TextView> tableEmpty = new HashSet<>();
        final ArrayList<View> tableDividers = new ArrayList<>();
        Node(String key, String type) {
            this.key = key; this.type = type;
            if (type.equals("Row")) { body = new Flow(); view = body; }
            else if (type.equals("Stack")) { body = ui.column(); view = body; }
            else if (type.equals("Card")) {
                LinearLayout card = ui.column(); view = card;
                card.setPadding(ui.dp(17), ui.dp(15), ui.dp(17), ui.dp(15));
                cardHeader = ui.row(); cardHeader.setGravity(Gravity.TOP);
                toneIcon = new android.widget.ImageView(ui.context); toneIcon.setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO);
                toneIcon.setScaleType(android.widget.ImageView.ScaleType.FIT_CENTER);
                int iconGap = ui.dp(26) - ui.dp(15);
                toneIcon.setPadding(iconGap / 2, iconGap / 2, iconGap - iconGap / 2, iconGap - iconGap / 2);
                LayoutParams iconParams = new LayoutParams(ui.dp(26), ui.dp(26)); iconParams.topMargin = ui.dp(1); iconParams.setMarginEnd(ui.dp(10));
                cardHeader.addView(toneIcon, iconParams);
                LinearLayout titles = ui.column();
                heading = styledText("text.heading.sm"); subtitle = styledText("text.secondary");
                titles.addView(heading); LayoutParams caption = new LayoutParams(-1, -2); caption.topMargin = ui.dp(2); titles.addView(subtitle, caption);
                cardHeader.addView(titles, new LayoutParams(0, -2, 1)); card.addView(cardHeader);
                body = ui.column(); card.addView(body, new LayoutParams(-1, -2));
            } else if (type.equals("Stat")) {
                LinearLayout stat = ui.column(); view = stat; stat.setPadding(ui.dp(15), ui.dp(11), ui.dp(15), ui.dp(11));
                stat.setMinimumWidth(ui.dp(112)); stat.setBackground(ui.shape(ui.surface, 10, ui.line));
                heading = styledText("text.secondary"); value = styledText("text.title"); delta = styledText("text.meta");
                stat.addView(heading); LayoutParams number = new LayoutParams(-1, -2); number.topMargin = ui.dp(2); stat.addView(value, number);
                LayoutParams change = new LayoutParams(-1, -2); change.topMargin = ui.dp(2); stat.addView(delta, change);
                for (TextView text : new TextView[] {heading, value, delta}) text.setFontFeatureSettings("tnum");
            } else if (type.equals("Table")) {
                HorizontalScrollView table = new HorizontalScrollView(ui.context); table.setFillViewport(true); view = table;
                table.setBackground(ui.shape(ui.surface, 10, ui.line)); table.setPadding(ui.dp(1), ui.dp(1), ui.dp(1), ui.dp(1));
                table.setClipToOutline(true); table.setFocusable(true); table.setContentDescription(ui.t("Table"));
            } else if (type.endsWith("Chart")) { view = new NativeIUICharts(ui, type, presentation); }
            else if (isControl(type)) { view = ui.column(); }
            else { view = styledText("text.body"); }
            view.setTag(key);
            if (type.equals("Card") || type.equals("Stat") || isControl(type) && !type.equals("Button"))
                flexBases.put(view, ui.dp(type.equals("Card") ? 200 : type.equals("Stat") ? 130 : 160));
            presentationBinding = presentation.bind(view, this::present);
        }
        void bind(String childText) {
            switch (type) {
                case "Stack": break;
                case "Row":
                    Flow flow = (Flow) body;
                    boolean wrap = bool(props.opt("wrap"), true); String align = props.optString("align", "center");
                    if (flow.wrap != wrap || !align.equals(flow.align)) {
                        flow.wrap = wrap; flow.align = align; flow.requestLayout();
                    }
                    break;
                case "Card":
                    updateText(heading, text(props.opt("title"))); heading.setVisibility(heading.length() == 0 ? GONE : VISIBLE);
                    updateText(subtitle, text(props.opt("subtitle"))); subtitle.setVisibility(subtitle.length() == 0 ? GONE : VISIBLE);
                    boolean headerVisible = heading.length() > 0 || subtitle.length() > 0;
                    cardHeader.setVisibility(headerVisible ? VISIBLE : GONE);
                    LayoutParams bodyParams = (LayoutParams) body.getLayoutParams();
                    int headerGap = headerVisible ? ui.dp(10) : 0;
                    if (bodyParams.topMargin != headerGap) { bodyParams.topMargin = headerGap; body.requestLayout(); }
                    if (props.optString("tone").equals(style)) break;
                    style = props.optString("tone");
                    int tone = tone(style);
                    view.setBackground(new CardBackground(style, presentation.snapshot()));
                    heading.setTextColor(ui.text);
                    String icon = style.equals("info") ? "info" : style.equals("success") ? "circle-check"
                            : style.equals("warning") ? "triangle-alert" : style.equals("danger") ? "circle-alert" : null;
                    toneIcon.setVisibility(icon == null ? GONE : VISIBLE);
                    if (icon != null) {
                        toneIcon.setImageDrawable(NativeIcons.drawable(ui.context, icon, tone, ui.dp(15)));
                        toneIcon.setBackground(ui.shape(presentation.palette(presentation.snapshot()).soft(style), 8, 0));
                    }
                    if (Build.VERSION.SDK_INT >= 28) { view.setOutlineAmbientShadowColor(ui.shadow); view.setOutlineSpotShadowColor(ui.shadow); }
                    view.setElevation(ui.dp(2)); break;
                case "Stat":
                    updateText(heading, text(props.opt("label"))); updateText(value, text(props.opt("value"))); value.setTextColor(tone(props.optString("tone")));
                    updateText(delta, text(props.opt("delta"))); delta.setVisibility(delta.length() == 0 ? GONE : VISIBLE); break;
                case "Text": case "#text":
                    TextView copy = (TextView) view; updateText(copy, childText);
                    String variant = props.optString("variant");
                    if (variant.equals(style)) break;
                    style = variant;
                    presentation.text(copy, textRole(variant), presentation.snapshot());
                    if (variant.equals("code")) { copy.setTypeface(Typeface.MONOSPACE); copy.setBackground(ui.shape(ui.input, 5, 0)); copy.setPadding(ui.dp(6), ui.dp(2), ui.dp(6), ui.dp(2)); }
                    else { copy.setBackground(null); copy.setPadding(0, 0, 0, 0); }
                    copy.setTextIsSelectable(true); ViewCompat.setAccessibilityHeading(copy, variant.equals("heading") || variant.equals("subheading")); break;
                case "Badge":
                    TextView badge = (TextView) view; updateText(badge, nonempty(text(props.opt("label")), childText));
                    if (props.optString("tone").equals(style)) break;
                    style = props.optString("tone");
                    int ink = tone(style);
                    presentation.text(badge, "text.meta", presentation.snapshot(), -1, ink);
                    boolean colored = style.equals("info") || style.equals("success") || style.equals("warning") || style.equals("danger");
                    int badgeTone = tone(style);
                    badge.setPadding(ui.dp(9), ui.dp(3), ui.dp(9), ui.dp(3));
                    badge.setBackground(ui.shape(presentation.palette(presentation.snapshot()).soft(style),
                            99, colored ? translucent(badgeTone, style.equals("warning") || style.equals("danger") ? .40f : .35f) : ui.line)); break;
                case "Table": cells.clear(); tableHeaders.clear(); tableEmpty.clear(); tableDividers.clear(); bindTable(this, (HorizontalScrollView) view, props); break;
                case "BarChart": case "LineChart": case "PieChart": ((NativeIUICharts) view).bind(props); break;
                default: break;
            }
        }
        void present(NativeAppearanceSnapshot next) {
            if (props == null) return;
            WebPalette palette = next.palette;
            if (body != null && !(this instanceof Control)) {
                int horizontal = gap(props), vertical = presentation.spacing(gapDp(props), next);
                if (body instanceof Flow) {
                    Flow flow = (Flow) body;
                    if (flow.gap != horizontal || flow.verticalGap != vertical) { flow.gap = horizontal; flow.verticalGap = vertical; flow.requestLayout(); }
                } else for (int i = 0; i < body.getChildCount(); i++)
                    presentation.margin(body.getChildAt(i), i == 0 ? 0 : gapDp(props), 0, next);
            }
            switch (type) {
                case "Card":
                    presentation.padding(view, 15, 15, next);
                    presentation.text(heading, "text.heading.sm", next);
                    presentation.text(subtitle, "text.secondary", next);
                    presentation.margin(subtitle, 2, 0, next);
                    presentation.margin(body, cardHeader.getVisibility() == GONE ? 0 : 10, 0, next);
                    int accent = tone(props.optString("tone"), next);
                    view.setBackground(new CardBackground(props.optString("tone"), next));
                    toneIcon.setImageTintList(ColorStateList.valueOf(accent));
                    toneIcon.setBackground(ui.shape(presentation.palette(next).soft(props.optString("tone")), presentation.corner(8, next), 0));
                    if (Build.VERSION.SDK_INT >= 28) { view.setOutlineAmbientShadowColor(palette.shadow); view.setOutlineSpotShadowColor(palette.shadow); }
                    break;
                case "Stat":
                    presentation.padding(view, 11, 11, next);
                    view.setBackground(ui.shape(palette.surface, presentation.corner(10, next), next.moreContrast ? palette.text : palette.line));
                    presentation.text(heading, "text.secondary", next);
                    presentation.text(value, "text.title", next, -1, tone(props.optString("tone"), next));
                    presentation.text(delta, "text.meta", next);
                    presentation.margin(value, 2, 0, next); presentation.margin(delta, 2, 0, next); break;
                case "Text": case "#text":
                    String variant = props.optString("variant");
                    presentation.text((TextView) view, textRole(variant), next);
                    if (variant.equals("code")) {
                        view.setBackground(ui.shape(palette.input, presentation.corner(5, next), 0));
                        presentation.padding(view, 2, 2, next);
                    }
                    break;
                case "Badge":
                    String badgeStyle = props.optString("tone");
                    int ink = tone(badgeStyle, next);
                    presentation.text((TextView) view, "text.meta", next, -1, ink);
                    presentation.padding(view, 3, 3, next);
                    boolean colored = Arrays.asList("info", "success", "warning", "danger").contains(badgeStyle);
                    int badgeTone = tone(badgeStyle, next);
                    view.setBackground(ui.shape(presentation.palette(next).soft(badgeStyle),
                            99, next.moreContrast ? ink : colored ? translucent(badgeTone, badgeStyle.equals("warning") || badgeStyle.equals("danger") ? .40f : .35f) : palette.line)); break;
                case "Table":
                    view.setBackground(ui.shape(palette.surface, presentation.corner(10, next), next.moreContrast ? palette.text : palette.line));
                    for (View divider : tableDividers) divider.setBackgroundColor(next.moreContrast ? palette.text : palette.line);
                    for (TextView cell : cells) {
                        boolean header = tableHeaders.contains(cell), empty = tableEmpty.contains(cell);
                        presentation.text(cell, header ? "text.label" : empty ? "text.secondary" : "text.ui", next);
                        presentation.padding(cell, empty ? 16 : 8, empty ? 16 : 8, next);
                        cell.setBackgroundColor(header ? blend(palette.line, palette.surface, .22f) : palette.surface);
                    }
                    break;
                default: break;
            }
        }
        void close() {
            presentationBinding.close(); flexBases.remove(view); cells.clear(); tableHeaders.clear(); tableEmpty.clear(); tableDividers.clear();
            if (view instanceof NativeIUICharts) ((NativeIUICharts) view).close();
        }
    }

    /** tone 卡片保留 Web 的顶部色条与 72dp 渐变，而不是整卡纯色染色。 */
    private final class CardBackground extends android.graphics.drawable.GradientDrawable {
        private final int accent;
        private final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
        private final android.graphics.Path clip = new android.graphics.Path();
        private android.graphics.LinearGradient gradient;
        private final WebPalette palette;
        private final float radius;
        private final int soft;
        CardBackground(String tone, NativeAppearanceSnapshot next) {
            boolean colored = Arrays.asList("info", "success", "warning", "danger").contains(tone);
            NativeIUIPalette derived = presentation.palette(next);
            accent = colored ? derived.foreground(tone) : 0; soft = derived.soft(tone);
            palette = next.palette; radius = ui.dp(presentation.corner(12, next));
            setColor(palette.elevated); setCornerRadius(radius);
            setStroke(ui.dp(1), next.moreContrast ? palette.text : accent == 0 ? palette.line : blend(accent, palette.line, next.dark ? .40f : .34f));
        }
        @Override protected void onBoundsChange(android.graphics.Rect bounds) {
            super.onBoundsChange(bounds); clip.reset();
            float inset = ui.dp(1);
            clip.addRoundRect(new RectF(bounds.left + inset, bounds.top + inset, bounds.right - inset, bounds.bottom - inset),
                    Math.max(0, radius - inset), Math.max(0, radius - inset), android.graphics.Path.Direction.CW);
            gradient = new android.graphics.LinearGradient(0, bounds.top, 0, bounds.top + ui.dp(72),
                    soft, palette.elevated, android.graphics.Shader.TileMode.CLAMP);
        }
        @Override public void draw(Canvas canvas) {
            super.draw(canvas); if (accent == 0) return;
            android.graphics.Rect bounds = getBounds(); int save = canvas.save(); canvas.clipPath(clip);
            paint.setColor(0xffffffff); paint.setShader(gradient); canvas.drawRect(bounds, paint); paint.setShader(null);
            paint.setColor(translucent(accent, .9f)); canvas.drawRect(bounds.left, bounds.top, bounds.right, bounds.top + ui.dp(4), paint);
            canvas.restoreToCount(save);
        }
    }

    private final class Control extends Node {
        final LinearLayout field;
        final TextView label, feedback;
        Button action;
        NativeIUIInput input;
        android.text.method.KeyListener editorKeys;
        int editorInputType;
        SeekBar slider;
        TextView reading;
        ViewGroup choices;
        LinearLayout menu;
        ScrollView optionScroll;
        final ArrayList<Choice> optionsViews = new ArrayList<>();
        List<Option> options = new ArrayList<>();
        String optionsSignature = "", handler, controlLabel = "";
        Object authoritative = JSONObject.NULL, draft, sent;
        long pendingSeq;
        boolean failed, invalid, localBinding, open, deferredReject;
        double min, max, step;
        Double lower, upper;
        int maxSelected = 50, textLimit = Integer.MAX_VALUE;
        final Runnable flush = () -> { if (!closed && nodes.get(key) == this) flushContinuous(); };

        Control(String key, String type) {
            super(key, type); field = (LinearLayout) view;
            label = styledText("text.label"); label.setId(View.generateViewId()); field.addView(label);
            feedback = styledText("text.secondary"); feedback.setAccessibilityLiveRegion(ACCESSIBILITY_LIVE_REGION_POLITE);
            feedback.setId(View.generateViewId()); feedback.setVisibility(GONE);
            if (type.equals("Button") || type.equals("Select")) {
                action = ui.button("", false, () -> {
                    if (!allowed() || pendingSeq != 0) return;
                    if (type.equals("Select")) toggleMenu(false); else choose(JSONObject.NULL, new JSONArray());
                });
                presentation.text(action, "text.ui", presentation.snapshot());
                action.setPadding(ui.dp(type.equals("Select") ? 11 : 13), ui.dp(7), ui.dp(type.equals("Select") ? 11 : 13), ui.dp(7));
                action.setMinimumHeight(ui.dp(34));
                if (type.equals("Select")) action.setGravity(Gravity.CENTER_VERTICAL | Gravity.START);
                keyboardFocus(action);
                LayoutParams actionParams = new LayoutParams(-1, -2); actionParams.topMargin = type.equals("Select") ? ui.dp(5) : 0;
                field.addView(action, actionParams);
                if (type.equals("Select")) {
                    // 等待确认时保留返回触发器的键盘焦点，激活由同步 pending gate 拦截。
                    action.setAccessibilityDelegate(new View.AccessibilityDelegate() {
                        @Override public void onInitializeAccessibilityNodeInfo(View view, AccessibilityNodeInfo info) {
                            super.onInitializeAccessibilityNodeInfo(view, info);
                            boolean enabled = allowed() && pendingSeq == 0 && !options.isEmpty();
                            info.setEnabled(enabled);
                            String state = ui.t(open ? "Expanded" : "Collapsed");
                            // compat 在 API 26 也提供状态；菜单开合时直接读取，避免选择同值后留下旧状态。
                            AccessibilityNodeInfoCompat.wrap(info).setStateDescription(state + (pendingSeq != 0 ? " · " + ui.t("Pending") : ""));
                            if (enabled) info.addAction(open ? AccessibilityNodeInfo.AccessibilityAction.ACTION_COLLAPSE : AccessibilityNodeInfo.AccessibilityAction.ACTION_EXPAND);
                        }
                        @Override public boolean performAccessibilityAction(View view, int id, android.os.Bundle args) {
                            if (id == AccessibilityNodeInfo.ACTION_EXPAND || id == AccessibilityNodeInfo.ACTION_COLLAPSE)
                                return allowed() && pendingSeq == 0 && !options.isEmpty()
                                        && open == (id == AccessibilityNodeInfo.ACTION_COLLAPSE) && action.performClick();
                            return super.performAccessibilityAction(view, id, args);
                        }
                    });
                    ui.setButtonIcon(action, "chevron-down", 14, true);
                    action.setBackground(fieldBackground(presentation.snapshot()));
                    menu = ui.column(); menu.setVisibility(GONE); menu.setPadding(ui.dp(1), ui.dp(1), ui.dp(1), ui.dp(1));
                    menu.setBackground(ui.shape(ui.elevated, 10, ui.borderStrong));
                    LayoutParams menuParams = new LayoutParams(-1, -2); menuParams.topMargin = ui.dp(7); field.addView(menu, menuParams);
                    action.setOnKeyListener((view, keyCode, event) -> {
                        if (event.getAction() == KeyEvent.ACTION_DOWN && event.hasNoModifiers()
                                && (keyCode == KeyEvent.KEYCODE_DPAD_DOWN || keyCode == KeyEvent.KEYCODE_DPAD_UP)) {
                            if (allowed() && pendingSeq == 0) toggleMenu(keyCode == KeyEvent.KEYCODE_DPAD_UP); return true;
                        }
                        return space(view, keyCode, event);
                    });
                } else ui.buttonKeys(action);
            } else if (type.equals("Input") || type.equals("Textarea") || type.equals("NumberInput")) {
                input = new NativeIUIInput(ui, new NativeIUIInput.Changes() {
                    @Override public void edited(String text) {
                        if (localBinding || closed || !allowed() || type.equals("NumberInput") && pendingSeq != 0) return;
                        failed = false; invalid = false;
                        draft = text;
                        if (!input.composing() && text.length() > textLimit) { draft = truncate(text, textLimit); input.bindText((String) draft); }
                        if (!type.equals("NumberInput") && !input.composing()) {
                            if (deferredReject) reject(); else schedule();
                        }
                        paintControl();
                    }
                    @Override public void compositionEnded() {
                        if (closed || input == null) return;
                        if (deferredReject) { reject(); return; }
                        if (type.equals("NumberInput")) { paintControl(); return; }
                        if (draft != null) {
                            draft = truncate(input.getText().toString(), textLimit); input.bindText((String) draft);
                            reconcile(false);
                            if (draft != null) schedule();
                        }
                        paintControl();
                    }
                });
                boolean multiline = type.equals("Textarea");
                input.setInputType(InputType.TYPE_CLASS_TEXT | (multiline ? InputType.TYPE_TEXT_FLAG_MULTI_LINE : InputType.TYPE_TEXT_FLAG_CAP_SENTENCES));
                input.setSingleLine(!multiline);
                input.setImeOptions(multiline ? EditorInfo.IME_FLAG_NO_ENTER_ACTION : EditorInfo.IME_ACTION_DONE);
                input.setBackground(fieldBackground(presentation.snapshot()));
                if (multiline) { input.setMinimumHeight(ui.dp(64)); input.setGravity(Gravity.TOP | Gravity.START); input.boundHeight(ui.dp(320)); input.setVerticalScrollBarEnabled(true); }
                LayoutParams inputParams = new LayoutParams(-1, -2); inputParams.topMargin = ui.dp(5); field.addView(input, inputParams);
                if (type.equals("NumberInput")) {
                    input.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS);
                    input.setFilters(new InputFilter[] {new InputFilter.LengthFilter(128)});
                    input.setOnEditorActionListener((view, id, event) -> {
                        if (id == EditorInfo.IME_ACTION_DONE || event != null && event.getKeyCode() == KeyEvent.KEYCODE_ENTER && event.getAction() == KeyEvent.ACTION_DOWN) {
                            submitNumber(); return true;
                        } return false;
                    });
                    input.setOnFocusChangeListener((view, focus) -> { if (!focus) submitNumber(); });
                    input.setOnKeyListener((view, keyCode, event) -> {
                        if (event.getAction() != KeyEvent.ACTION_DOWN || input.composing()) return false;
                        if (keyCode == KeyEvent.KEYCODE_ENTER || keyCode == KeyEvent.KEYCODE_NUMPAD_ENTER) { submitNumber(); return true; }
                        if (keyCode == KeyEvent.KEYCODE_ESCAPE) { draft = null; invalid = false; failed = false; paintControl(); return true; }
                        if (event.hasNoModifiers() && (keyCode == KeyEvent.KEYCODE_DPAD_UP || keyCode == KeyEvent.KEYCODE_DPAD_DOWN)) {
                            stepNumber(keyCode == KeyEvent.KEYCODE_DPAD_UP ? 1 : -1); return true;
                        } return false;
                    });
                }
            } else if (type.equals("Slider")) {
                reading = styledText("text.ui"); reading.setFontFeatureSettings("tnum");
                field.removeView(label); LinearLayout sliderHeader = ui.row(); sliderHeader.setBaselineAligned(true);
                sliderHeader.addView(label, new LayoutParams(0, -2, 1));
                LayoutParams readingParams = new LayoutParams(-2, -2); readingParams.setMarginStart(ui.dp(8)); sliderHeader.addView(reading, readingParams);
                field.addView(sliderHeader);
                slider = new SeekBar(ui.context); slider.setMax(10000); slider.setProgressTintList(ColorStateList.valueOf(ui.primary));
                LayoutParams sliderParams = new LayoutParams(-1, -2); sliderParams.topMargin = ui.dp(5);
                slider.setThumbTintList(ColorStateList.valueOf(ui.primary)); field.addView(slider, sliderParams);
                slider.setOnSeekBarChangeListener(new SeekBar.OnSeekBarChangeListener() {
                    @Override public void onProgressChanged(SeekBar view, int progress, boolean fromUser) {
                        if (!fromUser || localBinding || !allowed()) return;
                        double next = sliderValue(min, max, step, progress);
                        if (!Double.isFinite(next)) return;
                        draft = next; failed = false; schedule(); paintControl();
                    }
                    @Override public void onStartTrackingTouch(SeekBar view) {}
                    @Override public void onStopTrackingTouch(SeekBar view) { flushContinuous(); }
                });
                slider.setBackground(focusBackground(0, 6, 0));
            } else if (type.equals("Checkbox") || type.equals("Switch")) {
                label.setVisibility(GONE);
                Choice choice = new Choice(type); optionsViews.add(choice); field.addView(choice, new LayoutParams(-1, -2));
                choice.setOnClickListener(view -> { if (allowed()) choose(!bool(display(), false), null); });
            } else {
                choices = type.equals("Segmented") ? new Flow() : ui.column();
                choices.setPadding(ui.dp(5), ui.dp(5), ui.dp(5), ui.dp(5)); choices.setBackground(ui.shape(0, 8, ui.line));
                choices.setContentDescription("");
                choices.setAccessibilityDelegate(new View.AccessibilityDelegate() {
                    @Override public void onInitializeAccessibilityNodeInfo(View view, AccessibilityNodeInfo info) {
                        super.onInitializeAccessibilityNodeInfo(view, info);
                        info.setClassName(type.equals("CheckboxGroup") ? "android.view.ViewGroup" : "android.widget.RadioGroup");
                        info.setContentDescription(controlLabel); info.setEnabled(allowed() && pendingSeq == 0);
                        info.setCollectionInfo(AccessibilityNodeInfo.CollectionInfo.obtain(options.size(), 1, false,
                                type.equals("CheckboxGroup") ? AccessibilityNodeInfo.CollectionInfo.SELECTION_MODE_MULTIPLE : AccessibilityNodeInfo.CollectionInfo.SELECTION_MODE_SINGLE));
                    }
                });
                LayoutParams choiceParams = new LayoutParams(-1, -2); choiceParams.topMargin = ui.dp(5); field.addView(choices, choiceParams);
            }
            if (input != null) { editorKeys = input.getKeyListener(); editorInputType = input.getInputType(); }
            LayoutParams feedbackParams = new LayoutParams(-1, -2); feedbackParams.topMargin = ui.dp(5); field.addView(feedback, feedbackParams);
        }

        @Override void bind(String childText) {
            handler = handler(props, type.equals("Button") ? "onClick" : "onChange");
            controlLabel = trim(text(props.opt("label")));
            if (controlLabel.isEmpty() && (type.equals("Checkbox") || type.equals("Switch") || type.equals("Button"))) controlLabel = trim(childText);
            if (controlLabel.isEmpty()) controlLabel = ui.t(defaultLabel(type));
            updateText(label, controlLabel);
            label.setVisibility(type.equals("Button") || type.equals("Checkbox") || type.equals("Switch") ? GONE : VISIBLE);
            if (type.equals("Button") && !props.optString("variant").equals(style)) {
                style = props.optString("variant");
                boolean primary = style.equals("primary"), ghost = style.equals("ghost");
                action.setTextColor(primary ? ui.onPrimary : ui.text);
                action.setBackground(focusBackground(primary ? ui.primary : ghost ? 0 : ui.surface, 8, primary ? ui.primary : ghost ? 0 : ui.line));
            }
            if (type.equals("Checkbox") || type.equals("Switch")) authoritative = bool(props.opt("checked"), false);
            else if (type.equals("NumberInput")) authoritative = finite(props.opt("value")) ? ((Number) props.opt("value")).doubleValue() : JSONObject.NULL;
            else if (type.equals("Slider")) {
                min = number(props.opt("min"), 0); max = number(props.opt("max"), 100);
                if (max <= min) max = Double.isFinite(min + 1) && min + 1 > min ? min + 1 : Math.nextUp(min);
                if (!Double.isFinite(max)) { min = 0; max = 1; }
                step = number(props.opt("step"), 1); if (step <= 0) step = 1;
                authoritative = Math.max(min, Math.min(max, number(props.opt("value"), min)));
            } else if (type.equals("CheckboxGroup")) authoritative = props.optJSONArray("value") == null ? new JSONArray() : props.optJSONArray("value");
            else authoritative = text(props.opt("value"));
            if (type.equals("NumberInput")) {
                lower = finite(props.opt("min")) ? number(props.opt("min"), 0) : null;
                upper = finite(props.opt("max")) ? number(props.opt("max"), 0) : null;
                if (lower != null && upper != null && lower > upper) { lower = null; upper = null; }
                step = number(props.opt("step"), 1); if (step <= 0) step = 1;
            }
            if (input != null) {
                input.setHint(text(props.opt("placeholder"))); input.setContentDescription(controlLabel); label.setLabelFor(input.getId());
                if (input.getId() == NO_ID) { input.setId(View.generateViewId()); label.setLabelFor(input.getId()); }
                if (type.equals("Textarea")) {
                    textLimit = integer(props.opt("maxLength"), 8192, 1, 8192);
                    int rows = integer(props.opt("rows"), 4, 2, 12); input.setMinLines(rows); input.setMaxLines(12);
                    // 过滤仅约束用户编辑；权威超长值不在挂载/更新时被裁剪。
                }
                if (type.equals("NumberInput")) input.setAccessibilityDelegate(new View.AccessibilityDelegate() {
                    @Override public void onInitializeAccessibilityNodeInfo(View view, AccessibilityNodeInfo info) {
                        super.onInitializeAccessibilityNodeInfo(view, info); info.setClassName("android.widget.NumberPicker");
                        if (lower != null && upper != null && finite(display()) && Math.abs(lower) <= Float.MAX_VALUE && Math.abs(upper) <= Float.MAX_VALUE)
                            info.setRangeInfo(AccessibilityNodeInfo.RangeInfo.obtain(AccessibilityNodeInfo.RangeInfo.RANGE_TYPE_FLOAT,
                                    lower.floatValue(), upper.floatValue(), ((Number) display()).floatValue()));
                        info.setContentInvalid(invalid); info.setEnabled(allowed() && pendingSeq == 0);
                        if (invalid || failed) info.setError(feedback.getText());
                        if (Build.VERSION.SDK_INT >= 30) info.setStateDescription(numberState());
                    }
                });
            }
            if (type.equals("Select") || type.equals("RadioGroup") || type.equals("CheckboxGroup") || type.equals("Segmented")) bindOptions();
            maxSelected = integer(props.opt("maxSelected"), 50, 0, 50);
            if (!allowed()) {
                if (draft != null || pendingSeq != 0) failed = true;
                if (input != null && input.composing()) deferredReject = true; else resetDraft();
            }
            // 整棵树绑定完成后由 reconcile 统一绘制，避免在同一回包里重复创建背景和文本布局。
        }

        private String numberState() {
            return text(display()) + (lower == null ? "" : " · " + ui.t("Minimum") + " " + text(lower))
                    + (upper == null ? "" : " · " + ui.t("Maximum") + " " + text(upper));
        }
        private boolean allowed() { return !closed && !parked && NativeIUIRenderer.this.isEnabled() && handler != null && !bool(props.opt("disabled"), false); }
        private Object display() { return draft == null ? authoritative : draft; }
        private boolean continuous() { return type.equals("Input") || type.equals("Textarea") || type.equals("Slider"); }
        private void schedule() { field.removeCallbacks(flush); field.postOnAnimation(flush); }
        private void flushContinuous() {
            if (!continuous() || draft == null || pendingSeq != 0 || !allowed() || input != null && input.composing()) return;
            if (equal(draft, authoritative)) { resetDraft(); paintControl(); return; }
            sent = draft; dispatch(new JSONArray().put(sent));
        }
        private void choose(Object next, JSONArray args) {
            if (!allowed() || pendingSeq != 0 || !type.equals("Button") && equal(next, authoritative)) return;
            failed = false; invalid = false; draft = next; sent = next;
            dispatch(args == null ? new JSONArray().put(next) : args); paintControl();
        }
        private void dispatch(JSONArray args) {
            // 先同步占位，避免同一帧重复点击或重入 dispatch 产生第二笔操作。
            pendingSeq = -1;
            long sequence;
            try { sequence = events == null ? 0 : events.dispatch(handler, args); }
            catch (RuntimeException error) { sequence = 0; }
            if (sequence > 0) pendingSeq = sequence; else reject();
        }
        void reconcile(boolean restarted) {
            if (restarted) {
                boolean unsaved = draft != null || pendingSeq != 0;
                if (input != null) input.resetComposition();
                resetDraft(); if (unsaved) failed = true;
            } else if (pendingSeq > 0) {
                if (rejected.contains(pendingSeq) || !continuous() && dropped.contains(pendingSeq)) {
                    if (input != null && input.composing()) deferredReject = true; else reject();
                } else if (ackSeq >= pendingSeq || dropped.contains(pendingSeq)) {
                    if (input == null || !input.composing()) {
                        boolean next = continuous() && draft != null && (!equal(draft, sent) || dropped.contains(pendingSeq));
                        pendingSeq = 0;
                        if (next) flushContinuous(); else resetDraft();
                    }
                }
            }
            paintControl();
        }
        private void resetDraft() { field.removeCallbacks(flush); draft = null; sent = null; pendingSeq = 0; deferredReject = false; }
        private void reject() { failed = true; resetDraft(); paintControl(); }
        private void submitNumber() {
            if (!allowed() || pendingSeq != 0 || input.composing() || draft == null) return;
            Object parsed = parseNumber((String) draft);
            draft = null; failed = false; invalid = parsed == null;
            if (parsed != null) choose(parsed, null); paintControl();
        }
        private Object parseNumber(String raw) {
            String value = trim(raw); if (value.isEmpty()) return JSONObject.NULL;
            if (value.length() > 128 || !value.matches("[+-]?(?:[0-9]+(?:\\.[0-9]*)?|\\.[0-9]+)(?:[eE][+-]?[0-9]+)?")) return null;
            try {
                double number = Double.parseDouble(value); return Double.isFinite(number) ? clamp(number) : null;
            } catch (NumberFormatException error) { return null; }
        }
        private double clamp(double number) { double value = Math.min(upper == null ? Double.POSITIVE_INFINITY : upper,
                Math.max(lower == null ? Double.NEGATIVE_INFINITY : lower, number)); return value == 0 ? 0d : value; }
        private void stepNumber(int direction) {
            if (!allowed() || pendingSeq != 0 || input.composing()) return;
            Object parsed = parseNumber(draft == null ? authoritative == JSONObject.NULL ? "" : text(authoritative) : (String) draft);
            draft = null; failed = false;
            if (parsed == null) { invalid = true; paintControl(); return; }
            double base = parsed == JSONObject.NULL ? 0 : ((Number) parsed).doubleValue();
            double next = base + step * direction;
            if (!Double.isFinite(next)) { invalid = true; paintControl(); return; }
            try {
                BigDecimal exact = BigDecimal.valueOf(base).add(BigDecimal.valueOf(step).multiply(BigDecimal.valueOf(direction)));
                int places = Math.max(BigDecimal.valueOf(base).scale(), BigDecimal.valueOf(step).scale());
                if (places > 0 && places <= 12 && Math.abs(next) < 1e15) next = exact.doubleValue();
            } catch (NumberFormatException ignored) { /* 有限 double 已是提交边界。 */ }
            invalid = false; choose(clamp(next), null); paintControl();
        }

        private void bindOptions() {
            List<Option> next = normalizeOptions(props.optJSONArray("options"), type.equals("Segmented") ? 8 : 50, type.equals("Select"));
            StringBuilder signature = new StringBuilder(); for (Option option : next) signature.append(option.value.length()).append(':').append(option.value).append(option.label.length()).append(':').append(option.label);
            options = next;
            if (signature.toString().equals(optionsSignature)) return;
            optionsSignature = signature.toString();
            String focused = null;
            // 选择行只安装点击和键盘监听器，没有需要解除的触摸监听器。
            for (Choice choice : optionsViews) {
                if (choice.hasFocus()) focused = choice.option;
                choice.setOnClickListener(null); choice.setOnKeyListener(null);
            }
            optionsViews.clear();
            ViewGroup group = type.equals("Select") ? menu : choices; group.removeAllViews();
            if (type.equals("Select")) {
                // 来源由外层 CodeBlock 标题提供；菜单只包含选项，仍留在可信外框的文档流内。
                optionScroll = new ScrollView(ui.context) {
                    @Override protected void onMeasure(int width, int height) {
                        int cap = ui.dp(256);
                        if (MeasureSpec.getMode(height) != MeasureSpec.UNSPECIFIED) cap = Math.min(cap, MeasureSpec.getSize(height));
                        super.onMeasure(width, MeasureSpec.makeMeasureSpec(cap, MeasureSpec.AT_MOST));
                    }
                }; optionScroll.setFillViewport(false);
                LinearLayout list = ui.column(); list.setPadding(ui.dp(4), ui.dp(4), ui.dp(4), ui.dp(4));
                optionScroll.addView(list); menu.addView(optionScroll, new LayoutParams(-1, -2));
                group = list;
            }
            for (int i = 0; i < options.size(); i++) {
                Option option = options.get(i); Choice choice = new Choice(type); choice.option = option.value; choice.setText(option.label);
                final int index = i;
                choice.setOnClickListener(view -> {
                    if (!allowed() || pendingSeq != 0) return;
                    if (type.equals("CheckboxGroup")) {
                        JSONArray selected = checked(display(), options); boolean current = contains(selected, option.value);
                        if (!current && selected.length() >= maxSelected) return;
                        JSONArray raw = new JSONArray(); for (int j = 0; j < selected.length(); j++) if (!selected.optString(j).equals(option.value)) raw.put(selected.opt(j));
                        if (!current) raw.put(option.value); choose(checked(raw, options), null);
                    } else {
                        if (type.equals("Select")) { open = false; menu.setVisibility(GONE); if (!choice.isInTouchMode()) action.requestFocus(); }
                        choose(option.value, null);
                    }
                });
                choice.setOnKeyListener((view, code, event) -> {
                    if (event.getAction() == KeyEvent.ACTION_DOWN && event.hasNoModifiers()) {
                        if (type.equals("Select") && code == KeyEvent.KEYCODE_ESCAPE) { open = false; menu.setVisibility(GONE); action.requestFocus(); return true; }
                        if (type.equals("Select") && code == KeyEvent.KEYCODE_TAB) { open = false; menu.setVisibility(GONE); action.requestFocus(); return false; }
                        boolean navigate = !type.equals("CheckboxGroup");
                        int target = !navigate ? -1 : code == KeyEvent.KEYCODE_DPAD_DOWN || code == KeyEvent.KEYCODE_DPAD_RIGHT ? (index + 1) % options.size()
                                : code == KeyEvent.KEYCODE_DPAD_UP || code == KeyEvent.KEYCODE_DPAD_LEFT ? (index + options.size() - 1) % options.size()
                                : code == KeyEvent.KEYCODE_MOVE_HOME ? 0 : code == KeyEvent.KEYCODE_MOVE_END ? options.size() - 1 : -1;
                        if (target >= 0) {
                            if (!allowed() || pendingSeq != 0) return true;
                            optionsViews.get(target).requestFocus();
                            if (!type.equals("Select")) choose(options.get(target).value, null); return true;
                        }
                    }
                    return space(view, code, event);
                });
                ViewGroup.MarginLayoutParams optionParams = group instanceof Flow ? new ViewGroup.MarginLayoutParams(-2, -2) : new LayoutParams(-1, -2);
                if (!(group instanceof Flow) && i > 0) optionParams.topMargin = ui.dp(type.equals("Select") ? 2 : 5);
                group.addView(choice, optionParams);
                optionsViews.add(choice);
                if (Objects.equals(focused, option.value)) { choice.setFocusableInTouchMode(true); choice.requestFocus(); }
            }
        }
        private void toggleMenu(boolean last) {
            if (options.isEmpty()) return;
            open = !open; menu.setVisibility(open ? VISIBLE : GONE);
            if (open && !action.isInTouchMode()) {
                int index = last ? options.size() - 1 : 0;
                for (int i = 0; i < options.size(); i++) if (options.get(i).value.equals(text(display()))) index = i;
                optionsViews.get(index).requestFocus();
            }
        }
        void paintControl() {
            if (field == null || feedback == null) return;
            localBinding = true;
            try {
                boolean enabled = allowed();
                if (failed || invalid) updateText(feedback, ui.t(invalid ? "Enter a finite number or leave this field empty." : "This input was not applied. The last saved value is shown."));
                feedback.setVisibility(failed || invalid ? VISIBLE : GONE);
                if (input != null) {
                    input.setEnabled(enabled); input.setAlpha(enabled ? 1 : .5f);
                    input.setFocusable(enabled); input.setFocusableInTouchMode(enabled);
                    // NumberInput 等待确认不接收新草稿；连续输入保持可编辑。
                    input.setCursorVisible(enabled && (!type.equals("NumberInput") || pendingSeq == 0));
                    android.text.method.KeyListener nextKeys = type.equals("NumberInput") && pendingSeq != 0 ? null : editorKeys;
                    if (input.getKeyListener() != nextKeys) { input.setKeyListener(nextKeys); input.setRawInputType(editorInputType); }
                    Object shown = display(); input.bindText(shown == JSONObject.NULL ? "" : text(shown));
                    if (Build.VERSION.SDK_INT >= 30) input.setStateDescription(failed || invalid ? feedback.getText() : null);
                }
                if (action != null) {
                    action.setEnabled(enabled && (type.equals("Select") || pendingSeq == 0) && (!type.equals("Select") || !options.isEmpty()));
                    action.setAlpha(action.isEnabled() ? 1 : .5f);
                    if (type.equals("Button")) {
                        updateText(action, controlLabel); action.setContentDescription(controlLabel);
                    } else {
                        String shown = text(display()); for (Option option : options) if (option.value.equals(shown)) { shown = option.label; break; }
                        updateText(action, shown); action.setContentDescription(controlLabel + (shown.isEmpty() ? "" : " · " + shown));
                        if (!enabled || pendingSeq != 0) { open = false; menu.setVisibility(GONE); }
                        // 菜单用真实选项行框测量，只有既有 256dp 可达上限固定。
                    }
                }
                if (slider != null) {
                    slider.setEnabled(enabled); slider.setContentDescription(controlLabel);
                    double current = ((Number) display()).doubleValue();
                    double span = max - min;
                    double denominator = max / 2 - min / 2;
                    double ratio = Double.isFinite(span) && span > 0 ? (current - min) / span
                            : denominator == 0 ? 0 : (current / 2 - min / 2) / denominator;
                    slider.setProgress(Math.max(0, Math.min(10000, (int) Math.round(ratio * 10000))));
                    updateText(reading, text(current) + (text(props.opt("unit")).isEmpty() ? "" : " " + text(props.opt("unit"))));
                    if (Build.VERSION.SDK_INT >= 30) slider.setStateDescription(reading.getText());
                }
                JSONArray selected = type.equals("CheckboxGroup") ? checked(display(), options) : null;
                int radioSelected = -1; for (int i = 0; i < options.size(); i++) if (options.get(i).value.equals(text(display()))) radioSelected = i;
                for (int i = 0; i < optionsViews.size(); i++) {
                    Choice choice = optionsViews.get(i);
                    boolean checked = type.equals("Checkbox") || type.equals("Switch") ? bool(display(), false)
                            : type.equals("CheckboxGroup") ? contains(selected, choice.option) : choice.option.equals(text(display()));
                    if ((type.equals("Segmented") || type.equals("Select")) && checked != choice.checked) {
                        choice.setBackground(focusBackground(checked ? type.equals("Select") ? ui.controlHover : blend(ui.primary, ui.surface, .12f) : 0,
                                type.equals("Select") ? 6 : 4, 0));
                        if (type.equals("Select")) presentation.text(choice, "text.ui", presentation.snapshot(), checked ? 500 : 400, null);
                    }
                    choice.checked = checked; choice.busy = pendingSeq != 0; choice.failure = failed ? feedback.getText().toString() : "";
                    if (type.equals("Checkbox") || type.equals("Switch")) updateText(choice, controlLabel);
                    boolean limited = type.equals("CheckboxGroup") && !checked && selected.length() >= maxSelected;
                    choice.setEnabled(enabled && !limited); choice.setAlpha(enabled && !limited ? 1 : .5f);
                    boolean roving = type.equals("RadioGroup") || type.equals("Segmented");
                    choice.tabStop = !roving || i == (radioSelected < 0 ? 0 : radioSelected);
                    choice.invalidate();
                }
            } finally { localBinding = false; }
            present(presentation.snapshot());
        }
        @Override void present(NativeAppearanceSnapshot next) {
            if (field == null || label == null || feedback == null || props == null) return;
            WebPalette palette = next.palette;
            presentation.text(label, "text.label", next);
            presentation.text(feedback, "text.secondary", next, -1, tone("danger", next));
            presentation.margin(feedback, 5, 0, next);
            if (input != null) {
                presentation.text(input, "text.input", next);
                input.setHintTextColor(presentation.color("muted", next));
                presentation.padding(input, 7, 7, next); presentation.margin(input, 5, 0, next);
                input.setBackground(fieldBackground(next));
            }
            if (action != null) {
                boolean primary = type.equals("Button") && props.optString("variant").equals("primary");
                boolean ghost = type.equals("Button") && props.optString("variant").equals("ghost");
                presentation.text(action, "text.ui", next, -1, primary ? palette.onPrimary : palette.text);
                presentation.padding(action, 7, 7, next); presentation.margin(action, type.equals("Select") ? 5 : 0, 0, next);
                int fill = primary ? palette.primary : ghost ? 0 : type.equals("Select") ? palette.input : palette.surface;
                float radius = type.equals("Select") ? 9 : 8;
                action.setBackground(type.equals("Select") ? fieldBackground(next) : !next.moreContrast && !primary && !ghost
                        ? ui.controlStates(fill, presentation.corner(radius, next), palette.controlActive, fill, palette.controlHover)
                        : focusBackground(fill, radius, primary ? palette.primary : next.moreContrast ? palette.text : 0, primary));
                if (type.equals("Select")) action.setCompoundDrawableTintList(ColorStateList.valueOf(palette.text));
            }
            if (menu != null) {
                presentation.margin(menu, 7, 0, next);
                menu.setBackground(ui.shape(palette.elevated, presentation.corner(10, next), next.moreContrast ? palette.text : palette.borderStrong));
                if (optionScroll != null && optionScroll.getChildCount() > 0) presentation.padding(optionScroll.getChildAt(0), 4, 4, next);
            }
            if (slider != null) {
                presentation.text(reading, "text.ui", next);
                presentation.margin(slider, 5, 0, next);
                slider.setProgressTintList(ColorStateList.valueOf(palette.primary)); slider.setThumbTintList(ColorStateList.valueOf(palette.primary));
                slider.setBackground(focusBackground(0, 6, 0));
                // SeekBar 进度是静态状态；减少动效不清零、不重发 onChange。
            }
            if (choices != null) {
                presentation.padding(choices, 5, 5, next); presentation.margin(choices, 5, 0, next);
                choices.setBackground(ui.shape(0, presentation.corner(8, next), next.moreContrast ? palette.text : palette.borderStrong));
                if (choices instanceof Flow) ((Flow) choices).verticalGap = presentation.spacing(4, next);
            }
            for (int i = 0; i < optionsViews.size(); i++) {
                Choice choice = optionsViews.get(i);
                presentation.text(choice, "text.ui", next, type.equals("Select") && choice.checked ? 500 : 400, palette.text);
                presentation.padding(choice, 7, 7, next);
                presentation.margin(choice, i == 0 || type.equals("Segmented") || type.equals("Checkbox") || type.equals("Switch") ? 0 : type.equals("Select") ? 2 : 5, 0, next);
                choice.setBackground(focusBackground(choice.checked && type.equals("Select") ? palette.controlHover
                        : choice.checked && type.equals("Segmented") ? palette.selected : 0,
                        type.equals("Select") ? 6 : 4, 0));
                if (choice.selectionIcon != null) choice.selectionIcon.setTint(palette.text);
                choice.invalidate();
            }
        }
        @Override void close() {
            field.removeCallbacks(flush); resetDraft();
            if (input != null) input.close();
            if (slider != null) slider.setOnSeekBarChangeListener(null);
            if (action != null) { action.setOnClickListener(null); action.setOnKeyListener(null); }
            for (Choice choice : optionsViews) { choice.setOnClickListener(null); choice.setOnKeyListener(null); }
            super.close();
        }
    }

    /** 小型语义选择行：状态图形独立，只有组容器拥有外框。 */
    private final class Choice extends TextView {
        final String kind;
        final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
        final RectF box = new RectF();
        final android.graphics.drawable.Drawable selectionIcon;
        boolean checked, busy, tabStop = true;
        String option = "", failure = "";
        Choice(String kind) {
            super(ui.context); this.kind = kind;
            selectionIcon = kind.equals("Select") ? NativeIcons.drawable(ui.context, "check", ui.text, ui.dp(14)) : null;
            presentation.text(this, "text.ui", presentation.snapshot());
            setGravity(Gravity.CENTER_VERTICAL | (kind.equals("Segmented") ? Gravity.CENTER_HORIZONTAL : Gravity.START));
            boolean mark = !kind.equals("Segmented") && !kind.equals("Select");
            setPadding(ui.dp(mark ? kind.equals("Switch") ? 46 : 32 : kind.equals("Select") ? 10 : 9), ui.dp(7),
                    ui.dp(kind.equals("Select") ? 32 : kind.equals("Segmented") ? 9 : 5), ui.dp(7));
            setMinimumHeight(ui.dp(kind.equals("Select") ? 34 : 36)); setClickable(true);
            keyboardFocus(this); ui.buttonKeys(this);
            setBackground(focusBackground(0, kind.equals("Select") ? 6 : 4, 0));
            setAccessibilityDelegate(new View.AccessibilityDelegate() {
                @Override public void onInitializeAccessibilityNodeInfo(View view, AccessibilityNodeInfo info) {
                    super.onInitializeAccessibilityNodeInfo(view, info);
                    info.setClassName(kind.equals("Switch") ? "android.widget.Switch" : kind.equals("Checkbox") || kind.equals("CheckboxGroup")
                            ? "android.widget.CheckBox" : kind.equals("Select") ? "android.widget.CheckedTextView" : "android.widget.RadioButton");
                    info.setCheckable(true); info.setChecked(checked); info.setEnabled(isEnabled() && !busy);
                    if (!failure.isEmpty()) { info.setContentInvalid(true); info.setError(failure); }
                    if (Build.VERSION.SDK_INT >= 30 && busy) info.setStateDescription(ui.t("Pending"));
                }
            });
        }
        @Override public void addFocusables(ArrayList<View> views, int direction, int mode) {
            if (tabStop) super.addFocusables(views, direction, mode);
        }
        @Override protected void onDraw(Canvas canvas) {
            super.onDraw(canvas);
            NativeAppearanceSnapshot next = presentation.snapshot(); WebPalette palette = next.palette;
            if (kind.equals("Segmented")) return;
            if (kind.equals("Select")) {
                if (checked) {
                    int right = getWidth() - ui.dp(10), top = (getHeight() - ui.dp(14)) / 2;
                    selectionIcon.setBounds(right - ui.dp(14), top, right, top + ui.dp(14)); selectionIcon.draw(canvas);
                }
                return;
            }
            float left = ui.dp(5), centerY = getHeight() / 2f;
            boolean toggle = kind.equals("Switch"), radio = kind.equals("RadioGroup");
            float size = ui.dp(toggle ? 19 : 18), stroke = ui.dp(1.5f);
            float width = toggle ? ui.dp(32) : size, radius = radio ? size / 2 : toggle ? ui.dp(10) : ui.dp(4);
            box.set(left + stroke / 2, centerY - size / 2 + stroke / 2, left + width - stroke / 2, centerY + size / 2 - stroke / 2);
            paint.setColor(checked ? palette.primary : toggle ? blend(presentation.color("muted", next), palette.surface, .15f) : palette.surface); paint.setStyle(Paint.Style.FILL);
            canvas.drawRoundRect(box, radius, radius, paint);
            paint.setStyle(Paint.Style.STROKE); paint.setStrokeWidth(ui.dp(1.5f)); paint.setColor(checked ? palette.primary : presentation.color("muted", next)); canvas.drawRoundRect(box, radius, radius, paint);
            paint.setStyle(Paint.Style.FILL); paint.setColor(checked ? palette.onPrimary : presentation.color("muted", next));
            if (toggle) canvas.drawCircle(checked ? box.right - stroke / 2 - ui.dp(8) : box.left + stroke / 2 + ui.dp(8), centerY, ui.dp(6), paint);
            else if (checked && radio) canvas.drawCircle(box.centerX(), centerY, ui.dp(3), paint);
            else if (checked) {
                paint.setStyle(Paint.Style.STROKE); paint.setStrokeWidth(ui.dp(2)); paint.setStrokeCap(Paint.Cap.ROUND);
                canvas.drawLine(left + ui.dp(4), centerY, left + ui.dp(7), centerY + ui.dp(3), paint);
                canvas.drawLine(left + ui.dp(7), centerY + ui.dp(3), left + ui.dp(14), centerY - ui.dp(4), paint); paint.setStyle(Paint.Style.FILL);
            }
        }
    }

    /** Row 和 Segmented 的有界折行，长标签不会把根视图撑出窄屏。 */
    private final class Flow extends ViewGroup {
        int gap = ui.dp(4), verticalGap = ui.dp(4); boolean wrap = true; String align = "center";
        final ArrayList<RectF> boxes = new ArrayList<>();
        Flow() { super(ui.context); }
        // 子项变化时准备几何槽；每次测量重写坐标，避免布局阶段重新分配。
        @Override public void onViewAdded(View child) { super.onViewAdded(child); boxes.add(new RectF()); }
        @Override public void onViewRemoved(View child) { super.onViewRemoved(child); boxes.remove(boxes.size() - 1); }
        private int basis(View child) {
            return child instanceof Choice && ((Choice) child).kind.equals("Segmented") ? ui.dp(72) : flexBases.getOrDefault(child, 0);
        }
        @Override protected void onMeasure(int widthSpec, int heightSpec) {
            int available = Math.max(0, MeasureSpec.getSize(widthSpec) - getPaddingLeft() - getPaddingRight());
            int x = 0, y = 0, lineHeight = 0;
            for (int i = 0; i < getChildCount(); i++) {
                View child = getChildAt(i); int basis = basis(child);
                child.measure(MeasureSpec.makeMeasureSpec(basis == 0 ? available : Math.min(available, basis), basis == 0 ? MeasureSpec.AT_MOST : MeasureSpec.EXACTLY),
                        MeasureSpec.makeMeasureSpec(0, MeasureSpec.UNSPECIFIED));
                int width = Math.min(available, child.getMeasuredWidth()), height = child.getMeasuredHeight();
                if (wrap && x > 0 && x + width > available) { y += lineHeight + verticalGap; x = 0; lineHeight = 0; }
                boxes.get(i).set(x, y, x + width, y + height); x += width + gap; lineHeight = Math.max(lineHeight, height);
            }
            if (!wrap && x - gap > available && !boxes.isEmpty()) {
                int actualGap = Math.min(gap, available / Math.max(1, getChildCount() - 1));
                int content = Math.max(0, available - actualGap * (getChildCount() - 1));
                int total = 0; for (RectF box : boxes) total += (int) box.width();
                x = 0; y = 0; lineHeight = 0;
                for (int i = 0; i < getChildCount(); i++) {
                    int width = i == getChildCount() - 1 ? Math.max(0, available - x)
                            : total == 0 ? 0 : (int) (content * boxes.get(i).width() / total);
                    View child = getChildAt(i); child.measure(MeasureSpec.makeMeasureSpec(width, MeasureSpec.EXACTLY), MeasureSpec.makeMeasureSpec(0, MeasureSpec.UNSPECIFIED));
                    boxes.get(i).set(x, 0, x + width, child.getMeasuredHeight()); x += width + actualGap;
                    lineHeight = Math.max(lineHeight, child.getMeasuredHeight());
                }
            }
            int bottom = 0;
            for (int start = 0; start < boxes.size();) {
                int end = start + 1; float originalTop = boxes.get(start).top;
                while (end < boxes.size() && boxes.get(end).top == originalTop) end++;
                int flexible = 0, used = 0;
                for (int i = start; i < end; i++) { used += (int) boxes.get(i).width(); if (basis(getChildAt(i)) > 0) flexible++; }
                int lineGap = end - start < 2 ? 0 : Math.min(gap, Math.max(0, (available - used) / (end - start - 1)));
                int extra = Math.max(0, available - used - lineGap * (end - start - 1));
                int left = 0, top = bottom, height = 0, grown = 0;
                for (int i = start; i < end; i++) {
                    View child = getChildAt(i); RectF box = boxes.get(i); int width = (int) box.width();
                    if (basis(child) > 0 && flexible > 0) {
                        int before = extra * grown / flexible; grown++; width += extra * grown / flexible - before;
                        child.measure(MeasureSpec.makeMeasureSpec(width, MeasureSpec.EXACTLY), MeasureSpec.makeMeasureSpec(0, MeasureSpec.UNSPECIFIED));
                    }
                    box.set(left, top, left + width, top + child.getMeasuredHeight());
                    left += width + lineGap; height = Math.max(height, child.getMeasuredHeight());
                }
                bottom = top + height;
                for (int i = start; i < end; i++) {
                    View child = getChildAt(i); RectF box = boxes.get(i);
                    boolean stretch = align.equals("stretch") || flexBases.getOrDefault(child, 0) == ui.dp(200);
                    float offset = align.equals("start") || stretch ? 0 : align.equals("end") ? bottom - box.bottom : (bottom - box.bottom) / 2;
                    box.offset(0, offset);
                    if (stretch) {
                        child.measure(MeasureSpec.makeMeasureSpec((int) box.width(), MeasureSpec.EXACTLY), MeasureSpec.makeMeasureSpec(height, MeasureSpec.EXACTLY));
                        box.bottom = bottom;
                    }
                }
                start = end; if (start < boxes.size()) bottom += verticalGap;
            }
            setMeasuredDimension(resolveSize(MeasureSpec.getSize(widthSpec), widthSpec), resolveSize(bottom + getPaddingTop() + getPaddingBottom(), heightSpec));
        }
        @Override protected void onLayout(boolean changed, int l, int t, int r, int b) {
            for (int i = 0; i < boxes.size(); i++) {
                RectF box = boxes.get(i); View child = getChildAt(i);
                child.layout(getPaddingLeft() + (int) box.left, getPaddingTop() + (int) box.top,
                        getPaddingLeft() + (int) box.right, getPaddingTop() + (int) box.bottom);
            }
        }
        @Override protected LayoutParams generateDefaultLayoutParams() { return new LayoutParams(-2, -2); }
    }

    private void bindTable(Node owner, HorizontalScrollView scroll, JSONObject props) {
        JSONArray rawColumns = props.optJSONArray("columns"), rawRows = props.optJSONArray("rows");
        ArrayList<Option> columns = new ArrayList<>(); ArrayList<Boolean> right = new ArrayList<>();
        if (rawColumns != null) for (int i = 0; i < rawColumns.length() && columns.size() < 12; i++) {
            JSONObject column = rawColumns.optJSONObject(i); if (column == null) continue;
            String key = text(column.opt("key")); if (key.isEmpty()) continue;
            columns.add(new Option(key, column.has("label") ? text(column.opt("label")) : key)); right.add(column.optString("align").equals("right"));
        }
        android.widget.TableLayout table = new android.widget.TableLayout(ui.context);
        android.widget.TableRow header = new android.widget.TableRow(ui.context);
        for (int i = 0; i < columns.size(); i++) { TextView text = tableCell(owner, columns.get(i).label, true, right.get(i)); ViewCompat.setAccessibilityHeading(text, true); header.addView(text); }
        table.addView(header); View headerRule = ui.divider(); owner.tableDividers.add(headerRule); table.addView(headerRule);
        int rows = rawRows == null ? 0 : Math.min(200, rawRows.length());
        if (rows == 0) {
            TextView empty = tableCell(owner, props.has("emptyText") ? text(props.opt("emptyText")) : "—", false, false);
            owner.tableEmpty.add(empty); empty.setGravity(Gravity.CENTER); empty.setTextColor(muted()); empty.setPadding(ui.dp(16), ui.dp(16), ui.dp(16), ui.dp(16)); table.addView(empty);
        }
        for (int row = 0; row < rows; row++) {
            JSONObject record = rawRows.optJSONObject(row); android.widget.TableRow line = new android.widget.TableRow(ui.context);
            for (int i = 0; i < columns.size(); i++) {
                TextView cell = tableCell(owner, record == null ? "" : text(record.opt(columns.get(i).value)), false, right.get(i));
                cell.setContentDescription(columns.get(i).label + " · " + cell.getText()); line.addView(cell);
            }
            table.addView(line); if (row + 1 < rows) { View rule = ui.divider(); owner.tableDividers.add(rule); table.addView(rule); }
        }
        scroll.removeAllViews(); scroll.addView(table, new HorizontalScrollView.LayoutParams(-2, -2));
    }
    private TextView tableCell(Node owner, String value, boolean header, boolean right) {
        TextView cell = styledText(header ? "text.label" : "text.ui"); owner.cells.add(cell); if (header) owner.tableHeaders.add(cell);
        updateText(cell, value);
        cell.setPadding(ui.dp(12), ui.dp(8), ui.dp(12), ui.dp(8)); cell.setMaxLines(1); cell.setHorizontallyScrolling(false);
        cell.setGravity((right ? Gravity.END : Gravity.START) | Gravity.CENTER_VERTICAL);
        cell.setFontFeatureSettings("tnum"); cell.setBackgroundColor(header ? blend(ui.line, ui.surface, .22f) : ui.surface);
        return cell;
    }

    private static final class Option {
        final String value, label; Option(String value, String label) { this.value = value; this.label = label; }
    }
    private static List<Option> normalizeOptions(JSONArray raw, int limit, boolean select) {
        ArrayList<Option> options = new ArrayList<>(); HashSet<String> seen = new HashSet<>();
        if (raw == null) return options;
        for (int i = 0; i < raw.length() && options.size() < limit; i++) {
            Object item = raw.opt(i); Object value, label;
            if (item instanceof JSONObject) { JSONObject record = (JSONObject) item; value = record.opt("value"); label = record.opt("label"); if (label == null || label == JSONObject.NULL) label = value; }
            else { value = item; label = item; }
            if (select) {
                if (item instanceof JSONObject || item instanceof String || item instanceof Number) options.add(new Option(text(value), text(label)));
            } else if (value instanceof String && label instanceof String && !trim((String) label).isEmpty() && seen.add((String) value)) options.add(new Option((String) value, (String) label));
        }
        return options;
    }
    private static JSONArray checked(Object raw, List<Option> options) {
        JSONArray selected = raw instanceof JSONArray ? (JSONArray) raw : null, normalized = new JSONArray();
        for (Option option : options) if (contains(selected, option.value)) normalized.put(option.value);
        return normalized;
    }
    private static boolean contains(JSONArray array, String value) {
        if (array == null) return false;
        for (int i = 0; i < array.length(); i++) if (array.opt(i) instanceof String && array.optString(i).equals(value)) return true;
        return false;
    }
    private static String text(Object value) {
        if (value instanceof String || value instanceof Boolean) return value.toString();
        if (finite(value)) return numberText(((Number) value).doubleValue());
        return "";
    }
    /** 使用可往返到同一 double 的最短、最近十进制表示，与 ECMAScript String(number) 一致。 */
    private static String numberText(double number) { return NativeIUIJson.numberText(number); }
    /** 半步舍入始终留在 double 中；巨大步数已失去半步精度，不能转 long 饱和或反算漂移。 */
    private static double sliderValue(double min, double max, double step, int progress) {
        double ratio = progress / 10000d;
        double next = min * (1 - ratio) + max * ratio;
        double offset = next - min;
        double steps = Double.isFinite(offset) ? offset / step : next / step - min / step;
        if (Double.isFinite(steps) && steps < 0x1.0p52) {
            double rounded = Math.floor(steps);
            if (steps - rounded >= .5) rounded++;
            double snapped = min + rounded * step;
            // 极端负下界的中间乘积可能溢出；以当前插值和至多半步的差值重建。
            if (!Double.isFinite(snapped)) snapped = next + (rounded - steps) * step;
            if (Double.isFinite(snapped)) next = snapped;
        }
        return Math.max(min, Math.min(max, next));
    }
    private static String plain(JSONArray children) {
        StringBuilder out = new StringBuilder();
        if (children != null) for (int i = 0; i < children.length(); i++) { Object child = children.opt(i);
            out.append(child instanceof JSONObject ? plain(((JSONObject) child).optJSONArray("children")) : text(child)); }
        return out.toString();
    }
    private static boolean bool(Object value, boolean fallback) { return value instanceof Boolean ? (Boolean) value : fallback; }
    private static boolean finite(Object value) { return value instanceof Number && Double.isFinite(((Number) value).doubleValue()); }
    private static double number(Object value, double fallback) { return finite(value) ? ((Number) value).doubleValue() : fallback; }
    private static int integer(Object value, int fallback, int min, int max) { return finite(value) ? (int) Math.min(max, Math.max(min, Math.floor(((Number) value).doubleValue()))) : fallback; }
    private static boolean equal(Object left, Object right) {
        if (left instanceof Number && right instanceof Number) return ((Number) left).doubleValue() == ((Number) right).doubleValue();
        if (left instanceof JSONArray && right instanceof JSONArray) return left.toString().equals(right.toString());
        return Objects.equals(left, right);
    }
    private static String handler(JSONObject props, String key) {
        JSONObject ref = props.optJSONObject(key);
        return ref != null && ref.length() == 1 && ref.opt("__iui_handler__") instanceof String && !ref.optString("__iui_handler__").isEmpty() ? ref.optString("__iui_handler__") : null;
    }
    // ECMAScript trim 的空白集合，避免中日文全角空白/不换行空格产生跨端差异。
    static String trim(String value) {
        int start = 0, end = value.length();
        while (start < end && whitespace(value.charAt(start))) start++;
        while (end > start && whitespace(value.charAt(end - 1))) end--;
        return value.substring(start, end);
    }
    private static boolean whitespace(char value) {
        return value >= 9 && value <= 13 || value == 32 || value == 0xa0 || value == 0x1680
                || value >= 0x2000 && value <= 0x200a || value == 0x2028 || value == 0x2029
                || value == 0x202f || value == 0x205f || value == 0x3000 || value == 0xfeff;
    }
    private static String nonempty(String value, String fallback) { return value.isEmpty() ? fallback : value; }
    private static String truncate(String value, int limit) { return value.length() > limit ? value.substring(0, limit) : value; }
    private static String defaultLabel(String type) {
        switch (type) {
            case "Button": return "Interactive action"; case "Slider": return "Interactive slider"; case "Select": return "Interactive selection";
            case "RadioGroup": return "Interactive radio group"; case "Checkbox": return "Interactive checkbox"; case "Switch": return "Interactive switch";
            case "CheckboxGroup": return "Interactive checkbox group"; case "Segmented": return "Interactive segmented control";
            case "NumberInput": return "Interactive number input"; case "Textarea": return "Interactive text area"; default: return "Interactive input";
        }
    }
    private int muted() { return presentation.color("muted", presentation.snapshot()); }
    private int tone(String tone) { return tone(tone, presentation.snapshot()); }
    private int tone(String tone, NativeAppearanceSnapshot next) { return presentation.palette(next).foreground(tone); }
    private android.graphics.drawable.Drawable fieldBackground(NativeAppearanceSnapshot next) {
        WebPalette palette = next.palette;
        return next.moreContrast ? focusBackground(palette.input, 9, palette.text)
                : ui.fieldStates(palette.input, presentation.corner(9, next), palette.controlActive, palette.input, palette.controlHover);
    }
    private StateListDrawable focusBackground(int fill, float normalRadius, int border) {
        return focusBackground(fill, normalRadius, border, false);
    }
    private StateListDrawable focusBackground(int fill, float normalRadius, int border, boolean primary) {
        NativeAppearanceSnapshot next = presentation.snapshot(); WebPalette palette = next.palette;
        float radius = presentation.corner(normalRadius, next);
        StateListDrawable drawable = new StateListDrawable();
        drawable.addState(new int[] {-android.R.attr.state_enabled}, ui.shape(fill, radius, border));
        drawable.addState(new int[] {android.R.attr.state_focused, android.R.attr.state_pressed}, ui.focusShape(primary ? palette.primaryHover : palette.controlActive, radius, border));
        drawable.addState(new int[] {android.R.attr.state_focused, android.R.attr.state_hovered}, ui.focusShape(primary ? palette.primaryHover : palette.controlHover, radius, border));
        drawable.addState(new int[] {android.R.attr.state_focused}, ui.focusShape(fill, radius, border));
        drawable.addState(new int[] {android.R.attr.state_pressed}, ui.shape(primary ? palette.primaryHover : palette.controlActive, radius, border));
        drawable.addState(new int[] {android.R.attr.state_hovered}, ui.shape(primary ? palette.primaryHover : palette.controlHover, radius, border));
        drawable.addState(new int[0], ui.shape(fill, radius, border)); return drawable;
    }
    private static int blend(int foreground, int background, float proportion) {
        return 0xff000000 | Math.round(((foreground >> 16 & 255) * proportion) + (background >> 16 & 255) * (1 - proportion)) << 16
                | Math.round(((foreground >> 8 & 255) * proportion) + (background >> 8 & 255) * (1 - proportion)) << 8
                | Math.round(((foreground & 255) * proportion) + (background & 255) * (1 - proportion));
    }
    private static boolean space(View view, int code, KeyEvent event) {
        if (code != KeyEvent.KEYCODE_SPACE || !view.isEnabled() || !event.hasNoModifiers()) return false;
        if (event.getAction() == KeyEvent.ACTION_DOWN) { if (event.getRepeatCount() == 0) view.setPressed(true); return true; }
        if (event.getAction() == KeyEvent.ACTION_UP) { boolean pressed = view.isPressed(); view.setPressed(false); if (pressed && !event.isCanceled()) view.performClick(); return pressed; }
        return false;
    }

    /** 宿主二次防线在协调前整树检查，失败不会替换当前视图或焦点。 */
    static void validate(Object tree) {
        int[] budget = new int[3]; visit(tree, 0, budget);
        if (tree != null && tree != JSONObject.NULL && !(tree instanceof Boolean)) jsonBytes(tree, 0, new int[1]);
    }
    /** 树配额按共享 JSON.stringify 的 UTF-8 计费；org.json 的斜杠转义与传输帧配额不能混用。 */
    private static void jsonBytes(Object value, int depth, int[] bytes) {
        // 共享树深度 24 的节点/children 包装及 props 深度 16 均在此范围内，先防止递归栈耗尽。
        if (depth > 72) throw new IllegalArgumentException("IUI JSON depth limit");
        if (value == null || value == JSONObject.NULL) chargeTreeBytes(bytes, 4);
        else if (value instanceof String) jsonStringBytes((String) value, bytes);
        else if (value instanceof Boolean) chargeTreeBytes(bytes, (Boolean) value ? 4 : 5);
        else if (value instanceof Number) chargeTreeBytes(bytes, finite(value) ? text(value).length() : 4);
        else if (value instanceof JSONArray) {
            JSONArray array = (JSONArray) value; chargeTreeBytes(bytes, 2);
            for (int i = 0; i < array.length(); i++) {
                if (i != 0) chargeTreeBytes(bytes, 1);
                jsonBytes(array.opt(i), depth + 1, bytes);
            }
        } else if (value instanceof JSONObject) {
            JSONObject object = (JSONObject) value; chargeTreeBytes(bytes, 2);
            Iterator<String> keys = object.keys(); boolean first = true;
            while (keys.hasNext()) {
                String key = keys.next(); chargeTreeBytes(bytes, first ? 1 : 2); first = false;
                jsonStringBytes(key, bytes); jsonBytes(object.opt(key), depth + 1, bytes);
            }
        } else throw new IllegalArgumentException("IUI invalid JSON value");
    }
    private static void jsonStringBytes(String value, int[] bytes) {
        chargeTreeBytes(bytes, 2);
        for (int i = 0; i < value.length(); i++) {
            char c = value.charAt(i);
            if (c == '"' || c == '\\' || c == '\b' || c == '\t' || c == '\n' || c == '\f' || c == '\r') chargeTreeBytes(bytes, 2);
            else if (c < 0x20) chargeTreeBytes(bytes, 6);
            else if (Character.isHighSurrogate(c) && i + 1 < value.length() && Character.isLowSurrogate(value.charAt(i + 1))) { chargeTreeBytes(bytes, 4); i++; }
            else if (Character.isSurrogate(c)) chargeTreeBytes(bytes, 6);
            else chargeTreeBytes(bytes, c < 0x80 ? 1 : c < 0x800 ? 2 : 3);
        }
    }
    private static void chargeTreeBytes(int[] bytes, int count) {
        if ((bytes[0] += count) > 256 * 1024) throw new IllegalArgumentException("IUI tree byte limit");
    }
    private static void visit(Object node, int depth, int[] budget) {
        if (node == null || node == JSONObject.NULL || node instanceof Boolean) return;
        if (depth > 24 || ++budget[0] > 500) throw new IllegalArgumentException("IUI tree node/depth limit");
        if (node instanceof String || finite(node)) return;
        if (!(node instanceof JSONObject) || !TYPES.contains(((JSONObject) node).optString("type"))) throw new IllegalArgumentException("IUI component not allowed");
        JSONObject element = (JSONObject) node, props = element.optJSONObject("props"); String type = element.optString("type");
        budget[1] += 16;
        if (props != null) {
            Iterator<String> keys = props.keys(); while (keys.hasNext()) { String key = keys.next();
                if ((key.equals("onClick") || key.equals("onChange")) && handler(props, key) != null && ++budget[2] > 64) throw new IllegalArgumentException("IUI handler limit"); }
            if (type.equals("Table")) {
                int cols = Math.min(12, length(props.optJSONArray("columns"))), rows = Math.min(200, length(props.optJSONArray("rows")));
                budget[1] += 8 + cols * 2 + Math.max(1, rows) * (1 + cols * 2);
            } else if (type.equals("Select")) budget[1] += 8 * Math.min(50, length(props.optJSONArray("options")));
            else if (type.equals("RadioGroup") || type.equals("CheckboxGroup") || type.equals("Segmented")) budget[1] += 8 * normalizeOptions(props.optJSONArray("options"), type.equals("Segmented") ? 8 : 50, false).size();
            else if (type.endsWith("Chart")) budget[1] += 64 + 16 * Math.min(48, length(props.optJSONArray("data")));
        }
        if (budget[1] > 12000) throw new IllegalArgumentException("IUI render cost limit");
        JSONArray children = element.optJSONArray("children"); if (children != null) for (int i = 0; i < children.length(); i++) visit(children.opt(i), depth + 1, budget);
    }
    private static int length(JSONArray array) { return array == null ? 0 : array.length(); }
}
