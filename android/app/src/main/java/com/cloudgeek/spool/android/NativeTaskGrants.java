package com.cloudgeek.spool.android;

import android.widget.*;
import java.util.*;
import org.json.*;

/** Project member names are shown in the form; permission payloads retain their IDs. */
final class NativeTaskGrants extends LinearLayout {
  private final NativeUi ui;
  private final JSONArray members;
  private JSONArray branches;
  private final List<GrantRow> rows = new ArrayList<>();
  private final Button add;
  private final TextView empty;

  private static final class GrantRow {
    LinearLayout view;
    NativeSelect member;
    NativeTaskBranches branches;
    NativeSwitch edit, review;
  }

  NativeTaskGrants(NativeUi ui, JSONArray members, JSONArray grants, JSONArray branches) {
    super(ui.context);
    this.ui = ui;
    this.members = members;
    this.branches = branches;
    setOrientation(VERTICAL);
    empty = ui.text(ui.t("No additional member permissions."), 12, ui.muted);
    empty.setPadding(0, 0, 0, ui.dp(14));
    addView(empty);
    add = ui.button(ui.t("Add member permission"), false, () -> add(new JSONObject()));
    addView(add);
    if (grants != null)
      for (int i = 0; i < grants.length(); i++) add(grants.optJSONObject(i));
    refresh();
  }

  private void add(JSONObject grant) {
    GrantRow row = new GrantRow();
    row.view = ui.padded(14, 14);
    row.view.setBackground(ui.shape(ui.elevated, 9, ui.line));
    LinearLayout header = ui.row();
    LinearLayout identity = ui.column();
    TextView memberLabel = ui.text(ui.t("Member"), 10, ui.muted);
    memberLabel.setPadding(ui.dp(6), 0, 0, 0);
    identity.addView(memberLabel);
    row.member = new NativeSelect(ui, ui.t("Member"), grant.optString("user_id"),
        new String[] {""}, new String[] {ui.t("Select a person")}, false, value -> {
          row.member.bind(value);
          refresh();
        });
    row.member.setMinimumHeight(ui.dp(28));
    row.member.setPadding(ui.dp(6), ui.dp(3), ui.dp(6), ui.dp(3));
    row.member.setBackground(ui.states(0, 5, 0, ui.soft, 0));
    ui.typography((TextView) row.member.getChildAt(0), 13, ui.text, 600);
    identity.addView(row.member, new LayoutParams(-2, -2));
    LayoutParams identityBounds = new LayoutParams(0, -2, 1);
    identityBounds.setMarginEnd(ui.dp(10));
    header.addView(identity, identityBounds);
    header.addView(ui.icon("trash", 16, ui.t("Remove"), () -> {
      rows.remove(row);
      removeView(row.view);
      refresh();
    }));
    row.view.addView(header);
    row.edit = new NativeSwitch(ui, ui.t("Planning edit"));
    row.edit.setChecked(grant.optBoolean("edit"));
    row.review = new NativeSwitch(ui, ui.t("Review"));
    row.review.setChecked(grant.optBoolean("review"));
    row.view.addView(ui.space(16));
    LinearLayout permissions = ui.padded(14, 10);
    permissions.setBackground(ui.shape(ui.input, 8, 0));
    permissions.addView(permission("Planning edit", "file_pen", row.edit));
    permissions.addView(ui.space(10));
    permissions.addView(permission("Review", "scan_search", row.review));
    row.view.addView(permissions);
    row.view.addView(ui.space(16));
    row.branches = new NativeTaskBranches(ui, branches, grant.optJSONArray("branches"));
    row.view.addView(row.branches, new LayoutParams(-1, -2));
    rows.add(row);
    LayoutParams bounds = new LayoutParams(-1, -2);
    bounds.bottomMargin = ui.dp(14);
    addView(row.view, getChildCount() - 1, bounds);
    refresh();
  }

  private LinearLayout permission(String label, String icon, NativeSwitch control) {
    LinearLayout line = ui.row();
    line.setMinimumHeight(ui.dp(36));
    line.addView(ui.decorativeIcon(icon, 16));
    TextView title = ui.text(ui.t(label), 12, ui.text);
    LayoutParams bounds = new LayoutParams(0, -2, 1);
    bounds.leftMargin = ui.dp(10);
    bounds.rightMargin = ui.dp(20);
    line.addView(title, bounds);
    title.setOnClickListener(view -> control.performClick());
    line.addView(control);
    return line;
  }

  private void refresh() {
    empty.setVisibility(rows.isEmpty() ? VISIBLE : GONE);
    Set<String> selected = new HashSet<>();
    for (GrantRow row : rows) selected.add(row.member.value());
    boolean available = false;
    for (int i = 0; i < members.length(); i++)
      if (!selected.contains(members.optJSONObject(i).optString("id"))) available = true;
    add.setEnabled(available);
    for (GrantRow row : rows) {
      List<String> ids = new ArrayList<>(List.of(""));
      List<String> names = new ArrayList<>(List.of(ui.t("Select a person")));
      String current = row.member.value();
      for (int i = 0; i < members.length(); i++) {
        JSONObject member = members.optJSONObject(i);
        String id = member.optString("id");
        if (selected.contains(id) && !current.equals(id)) continue;
        ids.add(id);
        String name = NativeAvatars.name(member), username = member.optString("username").trim();
        boolean duplicateName = false;
        for (int j = 0; j < members.length(); j++) {
          JSONObject other = members.optJSONObject(j);
          if (!id.equals(other.optString("id")) && name.equals(NativeAvatars.name(other))) duplicateName = true;
        }
        if (duplicateName && !member.optString("nickname").trim().isEmpty()
            && !username.isEmpty() && !username.equals(member.optString("nickname").trim()))
          name += " (" + username + ")";
        names.add(name);
      }
      if (!current.isEmpty() && !ids.contains(current)) {
        ids.add(current);
        names.add(ui.t("Unavailable"));
      }
      row.member.options(ids.toArray(new String[0]), names.toArray(new String[0]));
    }
  }

  void branches(JSONArray branches) {
    this.branches = branches;
    for (GrantRow row : rows) row.branches.options(branches);
  }

  JSONArray values() throws JSONException {
    JSONArray grants = new JSONArray();
    Set<String> selected = new HashSet<>();
    for (GrantRow row : rows) {
      String id = row.member.value();
      if (id.isEmpty() || !selected.add(id)) {
        row.member.requestFocus();
        row.member.requestRectangleOnScreen(new android.graphics.Rect(
            0, 0, row.member.getWidth(), row.member.getHeight()), true);
        throw new IllegalArgumentException(ui.t("Select a person"));
      }
      grants.put(new JSONObject().put("user_id", id).put("branches", row.branches.values())
          .put("edit", row.edit.isChecked()).put("review", row.review.isChecked()));
    }
    return grants;
  }
}
