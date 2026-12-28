package com.cloudgeek.spool.android;

import android.content.res.ColorStateList;
import android.graphics.Rect;
import android.graphics.drawable.ColorDrawable;
import android.graphics.drawable.Drawable;
import android.graphics.drawable.LayerDrawable;
import android.graphics.drawable.StateListDrawable;
import android.text.TextUtils;
import android.util.SparseArray;
import android.view.Gravity;
import android.view.View;
import android.view.accessibility.AccessibilityNodeInfo;
import android.widget.Button;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import java.util.List;
import java.util.Map;
import java.util.function.Consumer;
import java.util.function.IntConsumer;
import org.json.JSONObject;

/** Wiki's compact contents, relations, evidence and version note, matching the Web inspector. */
// 目录侧栏需要文档、标题节点和导航回调，只程序化构造，不供 XML 反射创建。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeWikiInspector extends LinearLayout {
    static final class State { boolean relatedExpanded, referencesExpanded; }
    private final NativeUi ui;
    private final NativeNavigationPresentation presentation;
    private NativeAppearanceSnapshot snapshot;
    private final SparseArray<TextView> sections = new SparseArray<>();
    private int activeHeading = -1;

    static boolean isSection(View view) {
        Object tag = view.getTag();
        return view instanceof TextView && tag instanceof String && ((String) tag).startsWith("markdown:h")
                && !tag.equals("markdown:h1");
    }

    NativeWikiInspector(NativeUi ui, JSONObject document, JSONObject bundle, List<View> headings, State state,
            IntConsumer jump, Consumer<String> open, Consumer<NativeWikiModel.Ref> source) {
        this(ui, new NativeNavigationPresentation(ui), document, bundle, headings, state, jump, open, source);
    }
    // 目录轨迹和选中标记沿用 Web wiki-toc 的物理左边界，不按界面语言镜像。
    @android.annotation.SuppressLint("RtlHardcoded")
    NativeWikiInspector(NativeUi ui, NativeNavigationPresentation presentation, JSONObject document, JSONObject bundle,
            List<View> headings, State state, IntConsumer jump, Consumer<String> open, Consumer<NativeWikiModel.Ref> source) {
        super(ui.context); this.ui = ui; this.presentation = presentation;
        setOrientation(VERTICAL); setPadding(ui.dp(18), 0, ui.dp(18), 0);
        presentation.padding(this, 27, 20);
        presentation.paint(this, next -> { snapshot = next; setBackgroundColor(next.palette.surface); });
        setContentDescription(ui.t("Contents")); addView(heading("On this page", "list"));
        LinearLayout toc = ui.column();
        for (int i = 0; i < headings.size(); i++) {
            View view = headings.get(i); if (!isSection(view)) continue;
            String tag = (String) view.getTag();
            int index = i, level = tag.charAt(tag.length() - 1) - '0';
            TextView entry = label(((TextView) view).getText().toString(), "text.ui");
            presentation.selectedText(entry, "text.ui", true);
            entry.setPadding(ui.dp(10 + (level - 2) * 10), 0, ui.dp(4), 0);
            entry.setMinimumHeight(ui.dp(27)); presentation.padding(entry, 5, 5);
            presentation.paint(entry, next -> {
                WebPalette palette = next.palette;
                int[][] states = {{android.R.attr.state_selected}, {}};
                StateListDrawable indicator = new StateListDrawable();
                indicator.addState(states[0], new ColorDrawable(palette.primary));
                indicator.addState(states[1], new ColorDrawable(NativeDomainPresentation.color(next, "border")));
                LayerDrawable background = new LayerDrawable(new Drawable[]{ui.states(0, 0, 0, palette.hover, 0), indicator});
                background.setLayerWidth(1, ui.dp(1)); background.setLayerGravity(1, Gravity.LEFT | Gravity.FILL_VERTICAL);
                entry.setBackground(background);
            });
            ui.focusOnPress(entry); ui.buttonKeys(entry); entry.setOnClickListener(button -> jump.accept(index));
            sections.put(index, entry); toc.addView(entry, new LayoutParams(-1, -2));
        }
        if (sections.size() == 0) {
            TextView empty = label(ui.t("No sections in this view"), "text.secondary");
            empty.setPadding(ui.dp(10), 0, 0, 0); presentation.padding(empty, 5, 5); toc.addView(empty);
        }
        LayoutParams tocAt = new LayoutParams(-1, -2); tocAt.leftMargin = ui.dp(5); addView(toc, tocAt);
        presentation.margins(toc, 0, 27);
        presentation.paint(toc, next -> {
            LayerDrawable track = new LayerDrawable(new Drawable[]{new ColorDrawable(NativeDomainPresentation.color(next, "border"))});
            track.setLayerWidth(0, ui.dp(1)); track.setLayerGravity(0, Gravity.LEFT | Gravity.FILL_VERTICAL); toc.setBackground(track);
        });
        Map<String, JSONObject> documents = NativeWikiModel.documents(bundle);
        Map<String, String> related = NativeWikiModel.related(document, bundle);
        section("Related content", "git-branch", related.size(), state.relatedExpanded, expanded -> state.relatedExpanded = expanded, contents -> {
            int at = 0;
            for (Map.Entry<String, String> relation : related.entrySet()) {
                LinearLayout item = ui.column(); presentation.padding(item, at++ == 0 ? 0 : 10, 10);
                item.addView(link(documents.get(relation.getKey()).optString("title"), false));
                TextView reason = label(ui.t(relation.getValue()), "text.secondary"); presentation.padding(reason, 3, 0); item.addView(reason);
                ui.focusOnPress(item); ui.buttonKeys(item); item.setOnClickListener(view -> open.accept(relation.getKey()));
                contents.addView(item, new LayoutParams(-1, -2)); if (at < related.size()) contents.addView(divider());
            }
            if (related.isEmpty()) contents.addView(label(ui.t("No linked documents"), "text.secondary"));
        });
        List<NativeWikiModel.Ref> references = NativeWikiModel.references(document, bundle);
        if (!references.isEmpty()) section("Source evidence", "code-xml", references.size(), state.referencesExpanded,
                expanded -> state.referencesExpanded = expanded, contents -> {
            ScrollView list = new ScrollView(ui.context) {
                @Override protected void onMeasure(int widthSpec, int heightSpec) {
                    super.onMeasure(widthSpec, MeasureSpec.makeMeasureSpec(ui.dp(300), MeasureSpec.AT_MOST));
                }
            };
            LinearLayout entries = ui.column();
            for (NativeWikiModel.Ref ref : references) {
                String filename = ref.path.substring(ref.path.lastIndexOf('/') + 1) + (ref.line > 0 ? ":" + ref.line : "");
                LinearLayout entry = link(filename, true); presentation.padding(entry, 4, 4);
                entry.setContentDescription(ref.value()); ui.focusOnPress(entry); ui.buttonKeys(entry); entry.setOnClickListener(view -> source.accept(ref));
                entries.addView(entry, new LayoutParams(-1, -2)); presentation.margins(entry, 0, 4);
            }
            list.addView(entries); contents.addView(list, new LayoutParams(-1, -2));
        });
        addView(divider());
        JSONObject version = bundle.optJSONObject("revision"), baseline = bundle.optJSONObject("state");
        LinearLayout versionNote = ui.row(); presentation.padding(versionNote, 16, 0); versionNote.addView(icon("check", 12));
        TextView id = label(version == null ? ui.t("Local documents") : version.optString("revision_id"), "text.meta");
        LayoutParams idAt = new LayoutParams(0, -2, 1); idAt.leftMargin = ui.dp(5); versionNote.addView(id, idAt); addView(versionNote);
        if (baseline != null && !baseline.optString("source_sha").isEmpty()) {
            String sha = baseline.optString("source_sha");
            TextView sourceNote = label(NativeLocalPresentation.compose(ui, ui.t("Source baseline"), " · ", sha.substring(0, Math.min(8, sha.length())),
                    baseline.optBoolean("source_dirty") ? " · " : "", baseline.optBoolean("source_dirty") ? ui.t("Working changes included") : ""), "text.meta");
            presentation.padding(sourceNote, 5, 0); addView(sourceNote);
        }
    }

    void setActiveHeading(int index) {
        if (index == activeHeading) return;
        TextView previous = sections.get(activeHeading); if (previous != null) previous.setSelected(false);
        activeHeading = index;
        TextView current = sections.get(index); if (current != null) { current.setSelected(true); revealActiveHeading(); }
    }
    void revealActiveHeading() {
        TextView current = sections.get(activeHeading);
        if (current != null && current.isLaidOut()) current.requestRectangleOnScreen(new Rect(0, 0, current.getWidth(), current.getHeight()), true);
    }
    private TextView label(String value, String role) {
        TextView view = ui.text(value, Math.round(NativeTypography.resolve(role, "normal").fontSizeSp), ui.text);
        // Selected entries install their state colors separately, before the explicit role binding.
        if (!role.equals("text.ui")) presentation.text(view, role);
        return view;
    }
    private ImageView icon(String symbol, int size) {
        ImageView view = ui.decorativeIcon(symbol, size);
        presentation.paint(view, next -> view.setImageTintList(ColorStateList.valueOf(NativeDomainPresentation.color(next, "muted")))); return view;
    }
    private View divider() {
        View view = ui.divider(); presentation.paint(view, next -> view.setBackgroundColor(NativeDomainPresentation.color(next, "border"))); return view;
    }
    private LinearLayout heading(String label, String symbol) { return heading(label, symbol, 0, 12); }
    private LinearLayout heading(String label, String symbol, float top, float bottom) {
        LinearLayout row = ui.row(); row.addView(icon(symbol, 13));
        TextView title = label(ui.t(label), "text.label"); LayoutParams at = new LayoutParams(0, -2, 1); at.leftMargin = ui.dp(7); row.addView(title, at);
        presentation.padding(row, top, bottom); return row;
    }
    private LinearLayout link(String value, boolean evidence) {
        LinearLayout row = ui.row(); row.setGravity(Gravity.TOP);
        TextView text = label(value, evidence ? "text.meta" : "text.ui"); presentation.text(text, evidence ? "text.meta" : "text.ui");
        if (evidence) { text.setSingleLine(true); text.setEllipsize(TextUtils.TruncateAt.END); }
        row.addView(text, new LayoutParams(0, -2, 1));
        int size = evidence ? 11 : 12; ImageView arrow = icon("arrow-up-right", size);
        LayoutParams at = new LayoutParams(ui.dp(size), ui.dp(size)); at.leftMargin = ui.dp(7); row.addView(arrow, at); presentation.margins(arrow, 3, 0); return row;
    }
    private void section(String label, String symbol, int count, boolean expanded, Consumer<Boolean> remember, Consumer<LinearLayout> populate) {
        LinearLayout section = ui.column(), contents = ui.column();
        LinearLayout toggle = heading(label, symbol, 4, 4); toggle.setTag("wiki:" + label); toggle.setSelected(expanded);
        toggle.setMinimumHeight(ui.dp(30)); toggle.addView(label(String.valueOf(count), "text.meta"));
        ImageView caret = icon("chevron-right", 12); caret.setRotation(expanded ? 90 : 0);
        LayoutParams caretAt = new LayoutParams(ui.dp(12), ui.dp(12)); caretAt.leftMargin = ui.dp(7); toggle.addView(caret, caretAt);
        contents.setVisibility(expanded ? VISIBLE : GONE);
        section.addView(toggle, new LayoutParams(-1, -2)); section.addView(contents, new LayoutParams(-1, -2)); presentation.margins(contents, 10, 0);
        LayoutParams sectionAt = new LayoutParams(-1, -2); addView(section, sectionAt);
        Runnable gap = () -> { int bottom = presentation.spacing(snapshot, toggle.isSelected() ? 27 : 12);
            if (sectionAt.bottomMargin != bottom) { sectionAt.bottomMargin = bottom; section.setLayoutParams(sectionAt); } };
        presentation.paint(section, next -> gap.run());
        Runnable change = () -> {
            boolean next = !toggle.isSelected(); toggle.setSelected(next); caret.setRotation(next ? 90 : 0); remember.accept(next);
            if (next && contents.getChildCount() == 0) populate.accept(contents);
            contents.setVisibility(next ? VISIBLE : GONE); gap.run();
        };
        ui.focusOnPress(toggle); ui.buttonKeys(toggle); toggle.setContentDescription(NativeLocalPresentation.compose(ui, ui.t(label), " · ", String.valueOf(count))); toggle.setOnClickListener(view -> change.run());
        toggle.setAccessibilityDelegate(new AccessibilityDelegate() {
            @Override public void onInitializeAccessibilityNodeInfo(View view, AccessibilityNodeInfo info) {
                super.onInitializeAccessibilityNodeInfo(view, info); info.setClassName(Button.class.getName());
                info.addAction(toggle.isSelected() ? AccessibilityNodeInfo.AccessibilityAction.ACTION_COLLAPSE : AccessibilityNodeInfo.AccessibilityAction.ACTION_EXPAND);
            }
            @Override public boolean performAccessibilityAction(View view, int action, android.os.Bundle args) {
                if (action == AccessibilityNodeInfo.ACTION_EXPAND || action == AccessibilityNodeInfo.ACTION_COLLAPSE) {
                    if (toggle.isSelected() != (action == AccessibilityNodeInfo.ACTION_EXPAND)) change.run(); return true;
                }
                return super.performAccessibilityAction(view, action, args);
            }
        });
        if (expanded) populate.accept(contents);
    }
}
