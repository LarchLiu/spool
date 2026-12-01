package com.cloudgeek.spool.android;

import android.widget.*;
import java.util.*;
import java.util.function.Consumer;
import org.json.*;

/** Project Git selectors share the server's discovered refs and suggested defaults. */
final class NativeTaskRepository extends LinearLayout {
  final NativeSelect remote, upstream, target;
  private final NativeUi ui;
  private final NativeFileBrowser.Read read;
  private final String endpoint;
  private final TextView status;
  private final Button refresh;
  private JSONObject info = new JSONObject();
  private int generation;
  private boolean initial = true;
  Consumer<JSONArray> branchesChanged = branches -> {};

  NativeTaskRepository(NativeUi ui, JSONObject config, String endpoint, NativeFileBrowser.Read read) {
    super(ui.context);
    this.ui = ui;
    this.read = read;
    this.endpoint = endpoint;
    setOrientation(VERTICAL);
    remote = selector("Remote", config.optString("remote"), true);
    upstream = selector("Upstream branch", config.optString("upstream"), false);
    target = selector("Target branch", config.optString("target"), false);
    remote.onChange(value -> {
      remote.bind(value);
      upstream.bind("");
      initial = false;
      load();
    });
    status = ui.text("", 11, ui.muted);
    status.setAccessibilityLiveRegion(android.view.View.ACCESSIBILITY_LIVE_REGION_POLITE);
    addView(status);
    refresh = ui.button(ui.t("Refresh"), false, this::load);
    refresh.setContentDescription(ui.t("Refresh Git branches"));
    ui.setButtonIcon(refresh, "refresh", 14, false);
    LayoutParams bounds = new LayoutParams(-2, -2);
    bounds.topMargin = ui.dp(8);
    addView(refresh, bounds);
  }

  private NativeSelect selector(String label, String value, boolean isRemote) {
    addView(ui.text(ui.t(label), 12, ui.muted));
    NativeSelect select = new NativeSelect(ui, ui.t(label), value, new String[] {""},
        new String[] {ui.t(isRemote ? "Select a remote" : "Select a branch")}, false, ignored -> {});
    options(ui, select, new JSONArray(), isRemote);
    select.onChange(select::bind);
    addView(select, new LayoutParams(-1, -2));
    addView(ui.space(12));
    return select;
  }

  static void options(NativeUi ui, NativeSelect select, JSONArray refs, boolean isRemote) {
    List<String> ids = new ArrayList<>(List.of(""));
    List<String> labels = new ArrayList<>(List.of(ui.t(isRemote ? "Select a remote" : "Select a branch")));
    if (refs != null)
      for (int i = 0; i < refs.length(); i++) {
        String ref = refs.optString(i);
        ids.add(ref);
        labels.add(isRemote ? ref : NativeTaskBranches.name(ref));
      }
    if (!select.value().isEmpty() && !ids.contains(select.value())) {
      ids.add(select.value());
      labels.add((isRemote ? select.value() : NativeTaskBranches.name(select.value())) + " (" + ui.t("Unavailable") + ")");
    }
    select.options(ids.toArray(new String[0]), labels.toArray(new String[0]));
  }

  void load() {
    int token = ++generation;
    status.setText(ui.t("Reading Git repository…"));
    remote.setEnabled(false);
    upstream.setEnabled(false);
    target.setEnabled(false);
    refresh.setEnabled(false);
    String selectedRemote = remote.value();
    read.read(endpoint + "/task-repository" + (selectedRemote.isEmpty() ? "" : "?remote=" + android.net.Uri.encode(selectedRemote)), (value, error) -> {
      if (token != generation) return;
      refresh.setEnabled(true);
      if (error != null) {
        status.setText(error.getMessage());
        remote.setEnabled(true);
        target.setEnabled(true);
        upstream.setEnabled(!remote.value().isEmpty());
        return;
      }
      info = value;
      JSONObject defaults = value.optJSONObject("defaults");
      if (initial && defaults != null) {
        if (remote.value().isEmpty()) remote.bind(defaults.optString("remote"));
        if (upstream.value().isEmpty() && remote.value().equals(defaults.optString("remote"))) upstream.bind(defaults.optString("upstream"));
        if (target.value().isEmpty()) target.bind(defaults.optString("target"));
      }
      initial = false;
      options(ui, remote, value.optJSONArray("remotes"), true);
      options(ui, upstream, value.optJSONArray("remote_branches"), false);
      options(ui, target, value.optJSONArray("branches"), false);
      boolean repository = value.optBoolean("repository");
      remote.setEnabled(repository);
      upstream.setEnabled(repository && !remote.value().isEmpty());
      target.setEnabled(repository);
      status.setText(ui.t(!repository ? "This project is not a Git repository." : value.optString("warning").isEmpty() ? "Branches are read from the project repository." : value.optString("warning")));
      branchesChanged.accept(branches());
    });
  }

  JSONArray branches() {
    JSONArray branches = info.optJSONArray("branches");
    return branches == null ? new JSONArray() : branches;
  }
}
