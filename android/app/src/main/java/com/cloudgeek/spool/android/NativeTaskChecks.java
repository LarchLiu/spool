package com.cloudgeek.spool.android;

import android.view.Gravity;
import android.widget.*;
import java.util.*;
import org.json.*;

/** Editable validation commands, kept together when rows are added or removed. */
final class NativeTaskChecks extends LinearLayout {
  private final NativeUi ui;
  private final List<CheckRow> rows = new ArrayList<>();
  private final TextView empty;
  private final Button add;

  private static final class CheckRow {
    LinearLayout view;
    EditText name, args;
    CheckBox required;
  }

  NativeTaskChecks(NativeUi ui, JSONArray checks) {
    super(ui.context);
    this.ui = ui;
    setOrientation(VERTICAL);
    empty = ui.text(ui.t("No validation checks configured."), 12, ui.muted);
    empty.setPadding(0, 0, 0, ui.dp(14));
    addView(empty);
    add = ui.button(ui.t("Add check"), false, () -> add(new JSONObject()));
    ui.setButtonIcon(add, "plus", 14, false);
    addView(add);
    if (checks != null)
      for (int i = 0; i < checks.length(); i++) add(checks.optJSONObject(i));
    refresh();
  }

  private void add(JSONObject check) {
    CheckRow row = new CheckRow();
    row.view = ui.padded(14, 14);
    row.view.setBackground(ui.shape(ui.elevated, 9, ui.line));
    row.view.addView(ui.text(ui.t("Name"), 12, ui.muted));
    row.name = ui.field(ui.t("Name"), false);
    row.name.setText(check.optString("id"));
    row.view.addView(row.name, new LayoutParams(-1, -2));
    row.view.addView(ui.space(12));
    row.view.addView(ui.text(ui.t("Command arguments, one per line"), 12, ui.muted));
    row.args = ui.field(ui.t("Command arguments, one per line"), false);
    row.args.setSingleLine(false);
    row.args.setMinLines(3);
    row.args.setGravity(Gravity.TOP);
    List<String> args = new ArrayList<>();
    JSONArray original = check.optJSONArray("args");
    if (original != null)
      for (int i = 0; i < original.length(); i++) args.add(original.optString(i));
    row.args.setText(String.join("\n", args));
    row.args.setHint("bun\nrun\ncheck");
    row.view.addView(row.args, new LayoutParams(-1, -2));
    LinearLayout actions = ui.row();
    row.required = new NativeCheckbox(ui);
    row.required.setText(ui.t("Required"));
    row.required.setChecked(check.optBoolean("required", true));
    actions.addView(row.required, new LayoutParams(0, -2, 1));
    Button remove = ui.button(ui.t("Remove"), false, () -> {
      rows.remove(row);
      removeView(row.view);
      refresh();
    });
    ui.setButtonIcon(remove, "trash", 14, false);
    actions.addView(remove);
    row.view.addView(ui.space(10));
    row.view.addView(actions);
    rows.add(row);
    LayoutParams bounds = new LayoutParams(-1, -2);
    bounds.bottomMargin = ui.dp(14);
    addView(row.view, getChildCount() - 1, bounds);
    refresh();
  }

  private void refresh() {
    empty.setVisibility(rows.isEmpty() ? VISIBLE : GONE);
  }

  JSONArray values() throws JSONException {
    JSONArray result = new JSONArray();
    for (CheckRow row : rows)
      result.put(new JSONObject().put("id", row.name.getText().toString())
          .put("args", new JSONArray(Arrays.asList(row.args.getText().toString().split("\n"))))
          .put("required", row.required.isChecked()));
    return result;
  }
}
