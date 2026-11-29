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
final class NativeWikiInspector extends LinearLayout {
    static final class State { boolean relatedExpanded, referencesExpanded; }
    private final NativeUi ui;
    private final SparseArray<TextView> sections = new SparseArray<>();
    private int activeHeading = -1;

    static boolean isSection(View view) {
        Object tag = view.getTag();
        return view instanceof TextView && tag instanceof String && ((String) tag).startsWith("markdown:h")
                && !tag.equals("markdown:h1");
    }

    NativeWikiInspector(NativeUi ui, JSONObject document, JSONObject bundle, List<View> headings, State state,
            IntConsumer jump, Consumer<String> open, Consumer<NativeWikiModel.Ref> source) {
        super(ui.context);
        this.ui = ui;
        setOrientation(VERTICAL);
        setPadding(ui.dp(18), ui.dp(27), ui.dp(18), ui.dp(20));
        setBackgroundColor(ui.surface);
        setContentDescription(ui.t("Contents"));
        addView(heading("On this page", "list"));
        LinearLayout toc = ui.column();
        for (int i = 0; i < headings.size(); i++) {
            View view = headings.get(i);
            if (!isSection(view)) continue;
            String tag = (String) view.getTag();
            int index = i, level = tag.charAt(tag.length() - 1) - '0';
            TextView entry = ui.text(((TextView) view).getText().toString(), 11, ui.muted);
            int[][] colorStates = {{android.R.attr.state_selected}, {}};
            entry.setTextColor(new ColorStateList(colorStates, new int[]{ui.primary, ui.muted}));
            StateListDrawable indicator = new StateListDrawable();
            indicator.addState(colorStates[0], new ColorDrawable(ui.primary));
            indicator.addState(colorStates[1], new ColorDrawable(ui.line));
            LayerDrawable background = new LayerDrawable(new Drawable[]{ui.states(0, 0, 0, ui.hover, 0), indicator});
            background.setLayerWidth(1, ui.dp(1));
            background.setLayerGravity(1, Gravity.LEFT | Gravity.FILL_VERTICAL);
            entry.setBackground(background);
            ui.lineHeight(entry, 1.55f);
            entry.setPadding(ui.dp(10 + (level - 2) * 10), ui.dp(5), ui.dp(4), ui.dp(5));
            ui.focusOnPress(entry); ui.buttonKeys(entry);
            entry.setOnClickListener(button -> jump.accept(index));
            sections.put(index, entry);
            toc.addView(entry, new LayoutParams(-1, -2));
        }
        if (sections.size() == 0) {
            TextView empty = ui.text(ui.t("No sections in this view"), 11, ui.muted);
            empty.setPadding(ui.dp(10), ui.dp(5), 0, ui.dp(5));
            toc.addView(empty);
        }
        LinearLayout.LayoutParams tocAt = new LayoutParams(-1, -2);
        tocAt.leftMargin = ui.dp(5); tocAt.bottomMargin = ui.dp(27);
        LayerDrawable track = new LayerDrawable(new Drawable[]{new ColorDrawable(ui.line)});
        track.setLayerWidth(0, ui.dp(1));
        track.setLayerGravity(0, Gravity.LEFT | Gravity.FILL_VERTICAL);
        toc.setBackground(track);
        addView(toc, tocAt);
        Map<String, JSONObject> documents = NativeWikiModel.documents(bundle);
        Map<String, String> related = NativeWikiModel.related(document, bundle);
        section("Related content", "git-branch", related.size(), state.relatedExpanded, expanded -> state.relatedExpanded = expanded, contents -> {
            int at = 0;
            for (Map.Entry<String, String> relation : related.entrySet()) {
                LinearLayout item = ui.column();
                item.setPadding(0, ui.dp(at++ == 0 ? 0 : 10), 0, ui.dp(10));
                item.addView(link(documents.get(relation.getKey()).optString("title"), 11, ui.text));
                TextView reason = ui.text(ui.t(relation.getValue()), 10, ui.subtle);
                reason.setPadding(0, ui.dp(3), 0, 0); item.addView(reason);
                ui.focusOnPress(item); ui.buttonKeys(item); item.setOnClickListener(view -> open.accept(relation.getKey()));
                contents.addView(item, new LayoutParams(-1, -2));
                if (at < related.size()) contents.addView(ui.divider());
            }
            if (related.isEmpty()) contents.addView(ui.text(ui.t("No linked documents"), 12, ui.muted));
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
                LinearLayout entry = link(filename, 10, ui.muted); entry.setPadding(0, ui.dp(4), 0, ui.dp(4));
                entry.setContentDescription(ref.value()); ui.focusOnPress(entry); ui.buttonKeys(entry);
                entry.setOnClickListener(view -> source.accept(ref));
                LayoutParams at = new LayoutParams(-1, -2); at.bottomMargin = ui.dp(4); entries.addView(entry, at);
            }
            list.addView(entries); contents.addView(list, new LayoutParams(-1, -2));
        });
        addView(ui.divider());
        JSONObject version = bundle.optJSONObject("revision"), baseline = bundle.optJSONObject("state");
        LinearLayout versionNote = ui.row(); versionNote.setPadding(0, ui.dp(16), 0, 0);
        versionNote.addView(ui.decorativeIcon("check", 12));
        TextView id = ui.text(version == null ? ui.t("Local documents") : version.optString("revision_id"), 9, ui.subtle);
        LayoutParams idAt = new LayoutParams(0, -2, 1); idAt.leftMargin = ui.dp(5); versionNote.addView(id, idAt); addView(versionNote);
        if (baseline != null && !baseline.optString("source_sha").isEmpty()) {
            String sha = baseline.optString("source_sha");
            TextView sourceNote = ui.text(ui.t("Source baseline") + " · " + sha.substring(0, Math.min(8, sha.length()))
                    + (baseline.optBoolean("source_dirty") ? " · " + ui.t("Working changes included") : ""), 10, ui.muted);
            ui.lineHeight(sourceNote, 1.8f); sourceNote.setPadding(0, ui.dp(5), 0, 0); addView(sourceNote);
        }
    }

    void setActiveHeading(int index) {
        if (index == activeHeading) return;
        TextView previous = sections.get(activeHeading);
        if (previous != null) previous.setSelected(false);
        activeHeading = index;
        TextView current = sections.get(index);
        if (current != null) {
            current.setSelected(true);
            revealActiveHeading();
        }
    }

    void revealActiveHeading() {
        TextView current = sections.get(activeHeading);
        if (current != null && current.isLaidOut()) {
            current.requestRectangleOnScreen(new Rect(0, 0, current.getWidth(), current.getHeight()), true);
        }
    }

    private LinearLayout heading(String label, String symbol) {
        LinearLayout row = ui.row(); row.addView(ui.decorativeIcon(symbol, 13));
        TextView title = ui.text(ui.t(label), 11, ui.text); ui.typography(title, 11, ui.text, 600);
        LayoutParams at = new LayoutParams(0, -2, 1); at.leftMargin = ui.dp(7); row.addView(title, at);
        row.setPadding(0, 0, 0, ui.dp(12)); return row;
    }

    private LinearLayout link(String label, int size, int color) {
        LinearLayout row = ui.row(); row.setGravity(Gravity.TOP);
        TextView text = ui.text(label, size, color); ui.lineHeight(text, 1.6f);
        if (size == 10) { text.setSingleLine(true); text.setEllipsize(TextUtils.TruncateAt.END); }
        row.addView(text, new LayoutParams(0, -2, 1));
        ImageView arrow = ui.decorativeIcon("arrow-up-right", size == 10 ? 11 : 12);
        LayoutParams at = new LayoutParams(ui.dp(size == 10 ? 11 : 12), ui.dp(size == 10 ? 11 : 12)); at.leftMargin = ui.dp(7); at.topMargin = ui.dp(3); row.addView(arrow, at);
        return row;
    }

    private void section(String label, String symbol, int count, boolean expanded, Consumer<Boolean> remember, Consumer<LinearLayout> populate) {
        LinearLayout section = ui.column(), contents = ui.column();
        LinearLayout toggle = heading(label, symbol); toggle.setTag("wiki:" + label); toggle.setSelected(expanded);
        toggle.setPadding(0, ui.dp(4), 0, ui.dp(4)); toggle.setMinimumHeight(ui.dp(30));
        TextView amount = ui.text(String.valueOf(count), 10, ui.subtle); toggle.addView(amount);
        ImageView caret = ui.decorativeIcon("chevron-right", 12); caret.setRotation(expanded ? 90 : 0);
        LayoutParams caretAt = new LayoutParams(ui.dp(12), ui.dp(12)); caretAt.leftMargin = ui.dp(7); toggle.addView(caret, caretAt);
        contents.setVisibility(expanded ? VISIBLE : GONE);
        LayoutParams contentAt = new LayoutParams(-1, -2); contentAt.topMargin = ui.dp(10);
        section.addView(toggle, new LayoutParams(-1, -2)); section.addView(contents, contentAt);
        LayoutParams sectionAt = new LayoutParams(-1, -2); sectionAt.bottomMargin = ui.dp(expanded ? 27 : 12); addView(section, sectionAt);
        Runnable change = () -> {
            boolean next = !toggle.isSelected(); toggle.setSelected(next); caret.setRotation(next ? 90 : 0); remember.accept(next);
            if (next && contents.getChildCount() == 0) populate.accept(contents);
            contents.setVisibility(next ? VISIBLE : GONE); sectionAt.bottomMargin = ui.dp(next ? 27 : 12); section.setLayoutParams(sectionAt);
        };
        ui.focusOnPress(toggle); ui.buttonKeys(toggle); toggle.setContentDescription(ui.t(label) + " · " + count); toggle.setOnClickListener(view -> change.run());
        toggle.setAccessibilityDelegate(new AccessibilityDelegate() {
            @Override public void onInitializeAccessibilityNodeInfo(View view, AccessibilityNodeInfo info) {
                super.onInitializeAccessibilityNodeInfo(view, info); info.setClassName(Button.class.getName());
                info.addAction(toggle.isSelected() ? AccessibilityNodeInfo.AccessibilityAction.ACTION_COLLAPSE : AccessibilityNodeInfo.AccessibilityAction.ACTION_EXPAND);
            }
            @Override public boolean performAccessibilityAction(View view, int action, android.os.Bundle args) {
                if (action == AccessibilityNodeInfo.ACTION_EXPAND || action == AccessibilityNodeInfo.ACTION_COLLAPSE) {
                    if (toggle.isSelected() != (action == AccessibilityNodeInfo.ACTION_EXPAND)) change.run();
                    return true;
                }
                return super.performAccessibilityAction(view, action, args);
            }
        });
        if (expanded) populate.accept(contents);
    }
}
