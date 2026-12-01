package com.cloudgeek.spool.android;

import android.widget.*;
import java.util.*;
import org.json.*;

/** Select exact local branch refs without requiring users to type Git syntax. */
final class NativeTaskBranches extends LinearLayout {
  private final NativeUi ui;
  private final List<String> selected = new ArrayList<>();
  private final LinearLayout tags;
  private final NativeSelect add;
  private JSONArray branches;

  NativeTaskBranches(NativeUi ui, JSONArray branches, JSONArray value) {
    super(ui.context);
    this.ui = ui;
    this.branches = branches == null ? new JSONArray() : branches;
    setOrientation(VERTICAL);
    if (value != null)
      for (int i = 0; i < value.length(); i++)
        if (!selected.contains(value.optString(i))) selected.add(value.optString(i));
    add = new NativeSelect(ui, ui.t("Allowed merge branches"), "", new String[] {""},
        new String[] {ui.t("Select a branch")}, false, branch -> {
          if (!branch.isEmpty() && !selected.contains(branch)) selected.add(branch);
          refresh();
        });
    LinearLayout header = ui.row();
    header.addView(ui.decorativeIcon("git_branch", 15));
    TextView title = ui.text(ui.t("Allowed merge branches"), 12, ui.text);
    LayoutParams titleBounds = new LayoutParams(0, -2, 1);
    titleBounds.setMarginStart(ui.dp(10));
    titleBounds.setMarginEnd(ui.dp(10));
    header.addView(title, titleBounds);
    header.addView(add, new LayoutParams(ui.dp(114), -2));
    addView(header);
    tags = ui.column();
    addView(tags, new LayoutParams(-1, -2));
    TextView hint = ui.text(ui.t("No branches selected means no merge permission."), 11, ui.muted);
    hint.setPadding(0, ui.dp(6), 0, 0);
    addView(hint);
    refresh();
  }

  static String name(String ref) {
    return ref.startsWith("refs/heads/") ? ref.substring("refs/heads/".length()) : ref;
  }

  void options(JSONArray branches) {
    this.branches = branches == null ? new JSONArray() : branches;
    refresh();
  }

  private void refresh() {
    List<String> ids = new ArrayList<>(List.of(""));
    List<String> names = new ArrayList<>(List.of(ui.t("Select a branch")));
    Set<String> available = new HashSet<>();
    for (int i = 0; i < branches.length(); i++) {
      String branch = branches.optString(i);
      available.add(branch);
      if (!selected.contains(branch)) { ids.add(branch); names.add(name(branch)); }
    }
    add.bind("");
    add.options(ids.toArray(new String[0]), names.toArray(new String[0]));
    add.setEnabled(ids.size() > 1);
    tags.removeAllViews();
    for (String branch : selected) {
      LinearLayout tag = ui.row();
      tag.setPadding(ui.dp(8), ui.dp(3), ui.dp(4), ui.dp(3));
      tag.setBackground(ui.shape(ui.soft, 6, ui.line));
      TextView text = ui.text(name(branch) + (available.contains(branch) ? "" : " (" + ui.t("Unavailable") + ")"), 12, ui.text);
      tag.addView(text, new LayoutParams(0, -2, 1));
      tag.addView(ui.icon("close", 14, ui.t("Remove") + " · " + name(branch), () -> {
        selected.remove(branch);
        refresh();
      }));
      LayoutParams bounds = new LayoutParams(-2, -2);
      bounds.topMargin = ui.dp(6);
      tags.addView(tag, bounds);
    }
  }

  JSONArray values() { return new JSONArray(selected); }
}
