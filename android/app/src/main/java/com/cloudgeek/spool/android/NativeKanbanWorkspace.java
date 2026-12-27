package com.cloudgeek.spool.android;

import android.app.Dialog;
import android.os.Handler;
import android.os.Looper;
import android.view.*;
import android.widget.*;
import java.util.*;
import java.util.function.Consumer;
import org.json.*;

/** Native project planning board. The host remains the only state writer. */
final class NativeKanbanWorkspace extends Dialog {
  private final NativeUi ui;
  private final NativeDomainPresentation presentation;
  private final NativeFileBrowser.Read read;
  private final NativeFileBrowser.Write write;
  private final String project, account, projectName;
  private final FrameLayout viewport;
  private final LinearLayout shell, body, toolbar, header;
  private NativeDrawer planningDrawer;
  private NativeUi.IconButton planningToggle;
  private final ImageView headerMark;
  private final ScrollView scroll;
  private int restoreScroll = -1, savedScroll;
  private final TextView notice;
  private final Handler handler = new Handler(Looper.getMainLooper());
  private android.window.OnBackInvokedCallback backCallback;
  private String planningProject() { return project; }

  private String query = "", collection = "", boardView = "kanban", priority = "", assignee = "";
  private boolean closed, editing, busy;
  private final Map<String, Integer> pageCounts = new HashMap<>();
  private String listPath = "", nextPage = "", loadingPath = "";
  private int loadGeneration, loadingDepth, displayedDepth;
  private String lastValue = "";
  Consumer<String> openSession = id -> {};
  Consumer<JSONObject> newThreadChat = thread -> {};
  Consumer<String> openExternal = url -> {};
  private int epoch, detailsGeneration;
  private JSONObject board;
  private JSONObject savedView;
  private String groupBy = "status", sortBy = "manual";
  private String kanbanGroup = "draft";
  private boolean sortDescending;
  private JSONArray itemOrder = new JSONArray(),
      visibleColumns =
          new JSONArray(List.of("title", "status", "priority", "assignee", "labels"));
  private JSONArray profiles = new JSONArray();
  private NativeSelect assigneeInput;
  NativeWikiQuestions.Pick attachmentPicker;
  java.util.function.BiConsumer<NativeFileData, String> exportFile = (data, name) -> {};
  private final Runnable poll =
      () -> {
        if (!closed && isShowing() && !editing) {
          if (busy) schedulePoll(); else load();
        }
      };

  NativeKanbanWorkspace(
      NativeUi parent,
      String project,
      String account,
      String name,
      NativeFileBrowser.Read read,
      NativeFileBrowser.Write write) {
    super(parent.context);
    viewport = new FrameLayout(parent.context);
    presentation = new NativeDomainPresentation(parent, viewport);
    NativeUi ui = presentation.ui;
    this.ui = ui;
    this.project = project;
    this.account = account;
    projectName = name;
    this.read = read;
    this.write = write;
    requestWindowFeature(Window.FEATURE_NO_TITLE);
    shell = ui.column();
    presentation.surface(shell, "surface", 0, false);
    viewport.setOnApplyWindowInsetsListener(
        (view, insets) -> {
          if (android.os.Build.VERSION.SDK_INT >= 30) {
            android.graphics.Insets safe =
                insets.getInsets(
                    WindowInsets.Type.systemBars()
                        | WindowInsets.Type.displayCutout()
                        | WindowInsets.Type.ime());
            view.setPadding(safe.left, safe.top, safe.right, safe.bottom);
          } else
            view.setPadding(
                insets.getSystemWindowInsetLeft(),
                insets.getSystemWindowInsetTop(),
                insets.getSystemWindowInsetRight(),
                insets.getSystemWindowInsetBottom());
          return insets;
        });
    header = ui.row();
    header.setPadding(ui.dp(8), ui.dp(12), ui.dp(8), ui.dp(12));
        presentation.padding(header, 12, 12);
    headerMark = ui.decorativeIcon("columns", 19);
    headerMark.setImageTintList(android.content.res.ColorStateList.valueOf(ui.primary));
    LinearLayout.LayoutParams markParams = new LinearLayout.LayoutParams(ui.dp(19), ui.dp(19));
    markParams.setMargins(ui.dp(8), 0, ui.dp(12), 0);
    header.addView(headerMark, markParams);
    TextView title = presentation.label(name, "text.heading.sm");
    title.setSingleLine(true);
    title.setEllipsize(android.text.TextUtils.TruncateAt.END);
    header.addView(title, new LinearLayout.LayoutParams(0, -2, 1));
    header.addView(presentation.icon("refresh", 18, ui.t("Refresh"), this::load));
    header.addView(presentation.icon("close", 18, ui.t("Close"), this::back));
    shell.addView(header);
    toolbar = ui.row();
    shell.addView(toolbar);
    shell.addView(ui.divider());
    notice = presentation.secondary("");
    notice.setPadding(ui.dp(16), ui.dp(8), ui.dp(16), ui.dp(8));
        presentation.padding(notice, 8, 8);
    notice.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
    shell.addView(notice);
    LinearLayout content = ui.row();
    content.setGravity(Gravity.TOP);
    shell.addView(content, new LinearLayout.LayoutParams(-1, 0, 1));
    LinearLayout reading = ui.column();
    content.addView(reading, new LinearLayout.LayoutParams(0, -1, 1));
    scroll = NativeDomainPresentation.scroll(ui);
    scroll.setFillViewport(true);
    body = ui.padded(16, 16);
    body.setClipToPadding(false);
    scroll.addView(body);
    reading.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
    viewport.addView(shell, new FrameLayout.LayoutParams(-1, -1));
    setContentView(viewport);
    setCanceledOnTouchOutside(false);
    Window window = getWindow();
    if (window != null) {
      window.setBackgroundDrawableResource(android.R.color.transparent);
      window.setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE);
      if (android.os.Build.VERSION.SDK_INT >= 30) window.setDecorFitsSystemWindows(false);
    }
    setOnKeyListener(
        (dialog, code, event) -> {
          if (code != KeyEvent.KEYCODE_ESCAPE) return false;
          if (event.getAction() == KeyEvent.ACTION_UP) back();
          return true;
        });
  }

  @Override
  public void show() {
    super.show();
    if (android.os.Build.VERSION.SDK_INT >= 33 && backCallback == null) {
      backCallback = this::back;
      getOnBackInvokedDispatcher()
          .registerOnBackInvokedCallback(
              android.window.OnBackInvokedDispatcher.PRIORITY_DEFAULT, backCallback);
    }
    getWindow().setLayout(-1, -1);
    read.read("/api/profiles", (value, error) -> {
      if (closed || error != null || value == null) return;
      JSONArray people = value.optJSONArray("people");
      if (people == null) return;
      profiles = people;
      if (editing) {
        if (assigneeInput != null && assigneeInput.isAttachedToWindow()) {
          List<String> ids = assigneeIDs(assigneeInput.value());
          assigneeInput.options(ids.toArray(new String[0]), assigneeNames(ids).toArray(new String[0]));
        }
      } else if (board != null) render();
    });
    load();
  }

  NativeUi presentationUi() { return ui; }

  JSONObject navigationState() {
    return object(
        "collection",
        collection,
        "view",
        boardView,
        "kanban_group",
        kanbanGroup,
        "planning_search", query,
        "planning_priority", priority,
        "planning_assignee", assignee,
        "saved_view", savedView,
        "group_by", groupBy,
        "sort_by", sortBy,
        "descending", sortDescending,
        "order", itemOrder,
        "columns", visibleColumns,
        "scroll",
        isShowing() ? scroll.getScrollY() : savedScroll);
  }

  void restoreNavigation(JSONObject value) {
    if (value == null) return;
    collection = value.optString("collection");
    boardView = value.optString("view", "kanban");
    kanbanGroup = value.optString("kanban_group", "draft");
    query = value.optString("planning_search");
    priority = value.optString("planning_priority");
    assignee = value.optString("planning_assignee");
    savedView = value.optJSONObject("saved_view");
    groupBy = value.optString("group_by", "status");
    sortBy = value.optString("sort_by", "manual");
    sortDescending = value.optBoolean("descending");
    if (value.optJSONArray("order") != null) itemOrder = value.optJSONArray("order");
    if (value.optJSONArray("columns") != null) visibleColumns = value.optJSONArray("columns");
    restoreScroll = value.optInt("scroll");
  }

  @Override
  public void dismiss() {
    savedScroll = scroll.getScrollY();
    if (android.os.Build.VERSION.SDK_INT >= 33 && backCallback != null) {
      getOnBackInvokedDispatcher().unregisterOnBackInvokedCallback(backCallback);
      backCallback = null;
    }
    closed = true;
    closePlanningNavigation();
    epoch++;
    handler.removeCallbacksAndMessages(null);
    board = null;
    clearBody();
    super.dismiss();
    presentation.close();
  }

  @android.annotation.SuppressLint(
      "GestureBackNavigation") // API 33+ uses the registered dispatcher.
  @Override
  public void onBackPressed() {
    back();
  }

  private void back() {
    if (ui.activePopover != null && planningDrawer != null) ui.dismissMenus();
    else if (planningDrawer != null) closePlanningNavigation();
    else if (editing) {
      editing = false;
      notice.setText("");
      render();
    } else dismiss();
  }

  private void request(String path, Consumer<JSONObject> done) {
    int token = epoch;
    read.read(
        path,
        (value, error) -> {
          if (closed || token != epoch) return;
          if (error != null) {
            showError(error);
            return;
          }
          done.accept(value);
        });
  }

  private String loadPath() {
    return "/api/project-plugins/" + android.net.Uri.encode(project) + "/kanban"
        + "?collections=" + android.net.Uri.encode(collection)
        + "&search=" + android.net.Uri.encode(query)
        + "&priority=" + android.net.Uri.encode(priority)
        + "&assignee=" + android.net.Uri.encode(assignee);
  }

  private void load() { loadBoard(false); }

  private void loadBoard(boolean redraw) {
    if (closed || editing) return;
    String path = loadPath();
    int depth = pageCounts.getOrDefault(path, 1);
    boolean alreadyLoading = path.equals(loadingPath) && depth == loadingDepth;
    if (alreadyLoading && !redraw) return;
    boolean filtersChanged = !listPath.isEmpty() && !path.equals(listPath);
    if (filtersChanged) {
      // Keep the board metadata usable, but don't render cards or cursors from another query.
      listPath = "";
      lastValue = "";
    }
    boolean enteringPlanning = (toolbar.getVisibility() != View.VISIBLE
            || !(toolbar.getChildAt(0) instanceof NativeProjectPluginToolbar));
    if (enteringPlanning || listPath.isEmpty()) {
      notice.setText(ui.t("Loading…"));
      notice.setVisibility(View.VISIBLE);
    }
    if (enteringPlanning || filtersChanged || redraw) render();
    if (alreadyLoading) return;
    handler.removeCallbacks(poll);
    loadingPath = path;
    loadingDepth = depth;
    requestPages(path, ++loadGeneration, depth, "", null);
  }

  private void requestPages(String path, int generation, int remaining, String cursor, JSONObject previous) {
    read.read(
        path
            + (cursor.isEmpty()
                ? ""
                : (path.contains("?") ? "&" : "?") + "after=" + android.net.Uri.encode(cursor)),
        (page, error) -> {
          if (closed || generation != loadGeneration) return;
          if (editing || !path.equals(loadPath())) {
            loadingPath = "";
            return;
          }
          if (error != null) {
            loadingPath = "";
            showError(error);
            schedulePoll();
            return;
          }
          JSONObject merged = page;
          if (previous != null) {
            merged = copy(page);
            try {
              merged.put("items", append(array(previous), array(page)));
            } catch (JSONException invalid) {
              throw new IllegalArgumentException(invalid);
            }
          }
          // A cursor names an item in the current result set. Only keep the requested
          // page count across refreshes, and follow each fresh cursor within this load.
          String next = page.isNull("next_cursor") ? "" : page.optString("next_cursor");
          if (remaining > 1 && !next.isEmpty()) requestPages(path, generation, remaining - 1, next, merged);
          else finishLoad(path, loadingDepth - remaining + 1, next, merged);
        });
  }

  private static JSONArray append(JSONArray first, JSONArray second) {
    JSONArray items = new JSONArray();
    Set<String> seen = new HashSet<>();
    for (JSONArray group : new JSONArray[] {first, second}) {
      if (group == null) continue;
      for (int i = 0; i < group.length(); i++) {
        JSONObject thread = group.optJSONObject(i);
        String id = thread == null || thread.isNull("id") ? "" : thread.optString("id");
        if (id.isEmpty() || seen.add(id)) items.put(group.opt(i));
      }
    }
    return items;
  }

  private void finishLoad(String path, int depth, String next, JSONObject value) {
    loadingPath = "";
    board = value;
    if (reconcileCollections()) {
      // GET returns all collections, but only the items matching the requested scope.
      listPath = "";
      lastValue = "";
      closePlanningNavigation();
      loadBoard(true);
      return;
    }
    notice.setText("");
    notice.setVisibility(View.GONE);
    listPath = path;
    nextPage = next;
    displayedDepth = depth;
    String signature = path + value;
    if (!signature.equals(lastValue)) {
      lastValue = signature;
      render();
    }
    schedulePoll();
  }

  private void schedulePoll() {
    handler.removeCallbacks(poll);
    handler.postDelayed(poll, 3000);
  }

  private void morePages() {
    morePages(body);
  }

  private void morePages(LinearLayout parent) {
    String path = listPath;
    if (path.equals(loadPath()) && !nextPage.isEmpty()) {
      parent.addView(presentation.button(ui.t("Show more"), false, () -> {
            if (!path.equals(loadPath()) || !path.equals(listPath) || nextPage.isEmpty()) return;
            int depth = pageCounts.getOrDefault(path, 1);
            if (path.equals(loadingPath) && depth > displayedDepth) return;
            pageCounts.put(path, displayedDepth + 1);
            load();
          }), new LinearLayout.LayoutParams(-1, -2));
    }
  }

  private static JSONArray array(JSONObject value) {
    JSONArray a = value.optJSONArray("items");
    return a == null ? new JSONArray() : a;
  }

  private static JSONObject object(Object... pairs) {
    JSONObject out = new JSONObject();
    try {
      for (int i = 0; i < pairs.length; i += 2) out.put((String) pairs[i], pairs[i + 1]);
    } catch (JSONException error) {
      throw new IllegalArgumentException(error);
    }
    return out;
  }

  private static JSONObject copy(JSONObject value) {
    try {
      return new JSONObject(value.toString());
    } catch (JSONException error) {
      throw new IllegalArgumentException(error);
    }
  }

  private void save(String path, JSONObject value, Runnable done) {
    save(path, value, result -> done.run());
  }

  private void save(String path, JSONObject value, Consumer<JSONObject> done) {
    if (busy || closed) return;
    busy = true;
    notice.setVisibility(View.VISIBLE);
    notice.setText(ui.t("Saving…"));
    int token = epoch;
    write.write(
        path,
        value,
        (result, error) -> {
          busy = false;
          if (closed || token != epoch) return;
          if (error != null) {
            showError(error);
            return;
          }
          editing = false;
          done.accept(result);
        });
  }

  private void text(String value) {
    TextView view = presentation.label(value, "text.body");
    view.setTextIsSelectable(true);
    view.setPadding(0, ui.dp(6), 0, ui.dp(6));
        presentation.padding(view, 6, 6);
    body.addView(view);
  }

  private void markdown(String value) {
    body.addView(
        NativeMarkdown.view(
            ui,
            value,
            false,
            url -> {
              try {
                ui.context.startActivity(
                    new android.content.Intent(
                        android.content.Intent.ACTION_VIEW, android.net.Uri.parse(url)));
              } catch (Exception error) {
                showError(error);
              }
            }));
  }

  private void heading(String value) {
    if (editing) {
      header.setVisibility(View.VISIBLE);
      toolbar.setVisibility(View.GONE);
      body.setPadding(ui.dp(16), ui.dp(16), ui.dp(16), ui.dp(16));
        presentation.padding(body, 16, 16);
    }
    body.addView(presentation.label(ui.t(value), "text.heading.md"));
    body.addView(presentation.gap(8));
  }

  private void button(String key, Runnable action) {
    button(body, key, action);
  }

  private void button(LinearLayout parent, String key, Runnable action) {
    Button button = presentation.button(ui.t(key), false, action);
    LinearLayout.LayoutParams at = new LinearLayout.LayoutParams(-1, -2);
    at.bottomMargin = ui.dp(8);
    parent.addView(button, at);
  }

  private EditText field(String key, String value, boolean multiline) {
    return field(body, key, value, multiline);
  }

  private EditText field(LinearLayout parent, String key, String value, boolean multiline) {
    parent.addView(presentation.label(ui.t(key), "text.label"));
    EditText input = presentation.field(ui.t(key), false);
    input.setText(value);
    if (multiline) {
      input.setSingleLine(false);
      input.setMinLines(3);
      input.setGravity(Gravity.TOP);
    }
    parent.addView(input, new LinearLayout.LayoutParams(-1, -2));
    parent.addView(presentation.gap(10));
    return input;
  }

  private NativeSelect choices(String key, List<String> labels, List<String> values, String selected) {
    return choices(body, key, labels, values, selected);
  }

  private NativeSelect choices(LinearLayout parent, String key, List<String> labels, List<String> values, String selected) {
    parent.addView(presentation.label(ui.t(key), "text.label"));
    String value = values.contains(selected) ? selected : values.isEmpty() ? "" : values.get(0);
    NativeSelect[] ref = new NativeSelect[1];
    NativeSelect input = new NativeSelect(ui, ui.t(key), value, values.toArray(new String[0]), labels.toArray(new String[0]), false, next -> ref[0].bind(next));
    ref[0] = input;
    parent.addView(input, new LinearLayout.LayoutParams(-1, -2));
    parent.addView(presentation.gap(10));
    return input;
  }

  private String choice(NativeSelect input) { return input.value(); }

  private void tabs() {
    header.setVisibility(View.GONE);
    headerMark.setImageDrawable(NativeIcons.drawable(ui.context,
        "columns", ui.primary, ui.dp(19)));
    toolbar.removeAllViews();
    toolbar.setVisibility(View.VISIBLE);
    toolbar.setPadding(0, 0, 0, 0);
        presentation.padding(toolbar, 0, 0);
    planningToggle = presentation.icon("menu", 17, ui.t("Collections"), this::planningNavigation);
    planningToggle.setSelected(planningDrawer != null);
    planningToggle.setEnabled(board != null);
    NativeProjectPluginToolbar bar = new NativeProjectPluginToolbar(ui,
        planningToggle, "columns", ui.t("Kanban"), projectName);
    NativeTabs modes = new NativeTabs(ui, ui.t("View"), NativeTabs.Size.COMPACT);
    for (String mode : List.of("kanban", "table")) {
      String label = ui.t(mode.equals("kanban") ? "Kanban" : "Table");
      Button option = modes.addTab(mode, label, () -> { boardView = mode; render(); });
      ui.setButtonIcon(option, mode.equals("kanban") ? "columns" : "list", 14, false);
    }
    modes.select(boardView);
    LinearLayout.LayoutParams modeBounds = new LinearLayout.LayoutParams(ui.dp(148), -2);
    bar.addView(modes, modeBounds);
    bar.onCompactChanged = compact -> {
      modeBounds.width = ui.dp(compact ? 84 : 148);
      for (String mode : List.of("kanban", "table")) {
        Button option = modes.button(mode);
        String icon = mode.equals("kanban") ? "columns" : "list";
        LinearLayout.LayoutParams bounds = (LinearLayout.LayoutParams) option.getLayoutParams();
        bounds.width = compact ? 0 : -2;
        // 纯图标的紧凑选项无需扩展文字行，保留原有居中点击区域。
        bounds.height = compact ? ui.dp(modes.tabHeight()) : -2;
        bounds.setMarginEnd(compact && mode.equals("table") ? 0 : ui.dp(4));
        option.setText(compact ? "" : option.getContentDescription());
        option.setMinimumWidth(ui.dp(compact ? 0 : 64));
        if (compact) {
          int iconSize = ui.dp(14);
          // A top compound drawable centers itself horizontally; pad it to the segment's center.
          option.setCompoundDrawablesRelative(null,
              NativeIcons.drawable(ui.context, icon, option.getCurrentTextColor(), iconSize), null, null);
          option.setCompoundDrawablePadding(0);
          option.setPadding(0, (ui.dp(modes.tabHeight()) - iconSize) / 2, 0, 0);
          presentation.padding(option, (modes.tabHeight() - 14) / 2f, 0);
        } else {
          ui.setButtonIcon(option, icon, 14, false);
          option.setPadding(ui.dp(8), ui.dp(6), ui.dp(8), ui.dp(6));
        presentation.padding(option, 6, 6);
        }
      }
    };
    bar.addView(presentation.icon("refresh", 15, ui.t("Refresh"), this::load));
    bar.addView(presentation.icon("close", 16, ui.t("Close"), this::dismiss));
    bar.setMinimumHeight(ui.dp(56));
    toolbar.addView(bar, new LinearLayout.LayoutParams(-1, -2));
  }

  private void clearBody() {
    detailsGeneration++;
    body.removeAllViews();
  }

  private void render() {
    if (editing || closed) return;
    schedulePoll();
    epoch++;
    clearBody();
    body.setPadding(ui.dp(16), 0, ui.dp(16), 0);
        presentation.padding(body, 0, 0);
    notice.setVisibility(notice.getText().length() == 0 ? View.GONE : View.VISIBLE);
    if (restoreScroll >= 0 && listPath.equals(loadPath())) {
      int position = restoreScroll;
      restoreScroll = -1;
      scroll.post(() -> { if (!closed) scroll.scrollTo(0, position); });
    }
    tabs();
    planning();
  }

  private TextView planningBadge(String state) {
    TextView label = presentation.label(ui.t(planningStatus(state)), "text.label");
    presentation.textColor(label, next -> {
      WebPalette palette = new WebPalette(next.dark);
      return next.moreContrast ? palette.text : state.equals("done") ? palette.notificationCompleted
          : state.equals("review") || state.equals("blocked") ? palette.notificationApproval : palette.primary;
    });
    label.setPadding(ui.dp(6), ui.dp(3), ui.dp(6), ui.dp(3));
        presentation.padding(label, 3, 3);
    presentation.paint(label, next -> label.setBackground(ui.shape(new WebPalette(next.dark).soft, presentation.corner(next, 5), 0)));
    return label;
  }

  private String errorMessage(Exception error) {
    String message = error.getMessage();
    return message == null || message.isEmpty() ? ui.t("Request failed") : message;
  }

  private void showError(Exception error) {
    if (closed) return;
    notice.setText(errorMessage(error));
    notice.setVisibility(View.VISIBLE);
  }

  private void planning() {
    if (board == null) return;
    boolean edit = board.optBoolean("can_edit");
    List<JSONObject> ordered = planningItems();
    LinearLayout actions = ui.row();
    actions.setPadding(0, ui.dp(16), 0, ui.dp(12));
        presentation.padding(actions, 16, 12);
    String name = savedView == null ? ui.t("All threads") : savedView.optString("name");
    JSONArray collections = board.optJSONArray("collections");
    if (savedView == null && collections != null)
      for (int i = 0; i < collections.length(); i++) {
        JSONObject value = collections.optJSONObject(i);
        if (value.optString("id").equals(collection)) name = value.optString("name");
      }
    FrameLayout contextSlot = new FrameLayout(ui.context);
    LinearLayout context = ui.row();
    TextView contextName = presentation.label(name, "text.heading.sm");
    contextName.setSingleLine(true);
    contextName.setEllipsize(android.text.TextUtils.TruncateAt.END);
    context.addView(contextName, new LinearLayout.LayoutParams(-2, -2, 1));
    TextView count = presentation.label(String.valueOf(ordered.size()), "text.meta");
    count.setPadding(ui.dp(10), 0, ui.dp(8), 0);
        presentation.padding(count, 0, 0);
    context.addView(count);
    if (!edit) {
      TextView readOnly = presentation.label(ui.t("Read-only"), "text.meta");
      readOnly.setPadding(0, 0, ui.dp(8), 0);
        presentation.padding(readOnly, 0, 0);
      context.addView(readOnly);
    }
    contextSlot.addView(context, new FrameLayout.LayoutParams(-2, -2, Gravity.START | Gravity.CENTER_VERTICAL));
    actions.addView(contextSlot, new LinearLayout.LayoutParams(0, -2, 1));
    Button add = presentation.button(ui.t("Add thread"), true, () -> threadForm(newPlanningThread("status", "draft")));
    ui.setButtonIcon(add, "plus", 15, false);
    add.setContentDescription(ui.t("Add thread"));
    add.setEnabled(edit);
    actions.addView(add);
    NativeUi.IconButton more = presentation.icon("more", 17, ui.t("More"), () -> {});
    more.setOnClickListener(view -> planningActions(more));
    actions.addView(more);
    body.addView(actions);
    planningFilterBar();
    if (collections != null)
      for (int i = 0; i < collections.length(); i++) {
        JSONObject value = collections.optJSONObject(i);
        if (value.optString("id").equals(collection) && !value.optString("description").isEmpty()) {
          ScrollView description = NativeDomainPresentation.scroll(ui);
          description.addView(NativeMarkdown.view(ui, value.optString("description"), false, openExternal));
          body.addView(description, new LinearLayout.LayoutParams(-1, ui.dp(100)));
        }
      }
    morePages();
    List<String> groups = new ArrayList<>();
    if (groupBy.equals("status")) {
      groups.addAll(List.of("draft", "ready", "running", "review", "done"));
      if (ordered.stream().anyMatch(thread -> thread.optString("status").equals("canceled")))
        groups.add("canceled");
    }
    else
      for (JSONObject thread : ordered)
        if (!groups.contains(thread.optString(groupBy))) groups.add(thread.optString(groupBy));
    if (!groupBy.equals("status")) Collections.sort(groups);
    Map<String, List<JSONObject>> grouped = new LinkedHashMap<>();
    for (String state : groups) grouped.put(state, new ArrayList<>());
    for (JSONObject thread : ordered) {
      List<JSONObject> group = grouped.get(thread.optString(groupBy));
      if (group != null) group.add(thread);
    }
    if (boardView.equals("kanban")) {
      NativeKanbanPager pager = new NativeKanbanPager(ui, groups, kanbanGroup, state -> {
        LinearLayout column = ui.padded(10, 10);
        presentation.padding(column, 10, 10);
        presentation.surface(column, "sidebar", 8, true);

        LinearLayout header = ui.row();
        String label = groupBy.equals("status") ? ui.t(planningStatus(state))
            : groupBy.equals("assignee") ? assigneeName(state) : state;
        TextView heading = groupBy.equals("status") ? planningBadge(state) : presentation.label(label, "text.ui");
        FrameLayout headingCell = new FrameLayout(ui.context);
        headingCell.addView(heading, new FrameLayout.LayoutParams(-2, -2, Gravity.CENTER_VERTICAL));
        header.addView(headingCell, new LinearLayout.LayoutParams(0, -2, 1));
        LinearLayout.LayoutParams countBounds = new LinearLayout.LayoutParams(-2, -2);
        countBounds.setMarginStart(ui.dp(8));
        header.addView(presentation.label(String.valueOf(grouped.get(state).size()), "text.meta"), countBounds);
        header.setMinimumHeight(ui.dp(24));
        if (!groupBy.equals("status") || state.equals("draft") || state.equals("ready")) {
          NativeUi.IconButton addItem = presentation.icon("plus", 16, ui.t("Add thread"), () -> threadForm(newPlanningThread(groupBy, state)));
          addItem.setEnabled(edit);
          header.addView(addItem);
        }
        LinearLayout.LayoutParams headerBounds = new LinearLayout.LayoutParams(-1, -2);
        headerBounds.setMargins(ui.dp(4), ui.dp(2), ui.dp(4), ui.dp(14));
        column.addView(header, headerBounds);
        presentation.margins(header, 2, 14);
        ScrollView cards = NativeDomainPresentation.scroll(ui);
        LinearLayout content = ui.column();
        for (JSONObject thread : grouped.get(state)) planningCard(content, thread);
        cards.addView(content);
        column.addView(cards, new LinearLayout.LayoutParams(-1, 0, 1));
        return column;
      }, state -> kanbanGroup = state);
      LinearLayout.LayoutParams pagerBounds = new LinearLayout.LayoutParams(-1, 0, 1);
      // Include the body gutters in the pager's touch target, not in the column.
      pagerBounds.leftMargin = -body.getPaddingLeft();
      pagerBounds.rightMargin = -body.getPaddingRight();
      body.addView(pager, pagerBounds);
    } else planningTable(ordered);
  }

  private List<JSONObject> planningItems() {
    List<JSONObject> items = new ArrayList<>();
    // The server applies all request filters before pagination. Only hide archived cards here.
    if (!listPath.equals(loadPath())) return items;
    JSONArray values = board.optJSONArray("items");
    if (values != null) for (int i = 0; i < values.length(); i++) {
      JSONObject thread = values.optJSONObject(i);
      if (thread != null && !thread.optBoolean("archived")) items.add(thread);
    }
    items.sort((a, b) -> {
      if (sortBy.equals("manual")) return Integer.compare(orderIndex(a.optString("id")), orderIndex(b.optString("id")));
      int result = sortBy.equals("updated_at") ? Long.compare(a.optLong(sortBy), b.optLong(sortBy))
          : a.optString(sortBy).compareToIgnoreCase(b.optString(sortBy));
      return result == 0 ? a.optString("id").compareTo(b.optString("id")) : sortDescending ? -result : result;
    });
    return items;
  }

  private NativeSelect planningSelect(String label, String selected, List<String> values, List<String> names, Consumer<String> change) {
    NativeSelect select = new NativeSelect(ui, ui.t(label), selected, values.toArray(new String[0]),
        names.toArray(new String[0]), false, change);
    select.setPadding(ui.dp(8), ui.dp(5), ui.dp(8), ui.dp(5));
        presentation.padding(select, 5, 5);
    select.setMinimumHeight(ui.dp(30));
    return select;
  }

  private void planningFilterBar() {
    LinearLayout filters = ui.row();
    filters.addView(planningSelect("Group by", groupBy, List.of("status", "priority", "assignee"),
        List.of(ui.t("Status"), ui.t("Priority"), ui.t("Assignee")), next -> { groupBy = next; render(); }),
        new LinearLayout.LayoutParams(0, -2, 1));
    filters.addView(new View(ui.context), new LinearLayout.LayoutParams(ui.dp(8), 1));
    filters.addView(planningSelect("Sort by", sortBy, List.of("manual", "title", "priority", "updated_at", "status"),
        List.of(ui.t("Manual order"), ui.t("Title"), ui.t("Priority"), ui.t("Updated"), ui.t("Status")), next -> { sortBy = next; render(); }),
        new LinearLayout.LayoutParams(0, -2, 1));
    filters.addView(presentation.icon("settings", 16, ui.t("Filters"), this::planningFilters));
    body.addView(filters);
    body.addView(presentation.gap(8));
    LinearLayout options = ui.row();
    CheckBox descending = presentation.text(new NativeCheckbox(ui), "text.ui");
    descending.setText(ui.t("Descending"));
    descending.setChecked(sortDescending);
    descending.setOnCheckedChangeListener((view, checked) -> { sortDescending = checked; render(); });
    options.addView(descending, new LinearLayout.LayoutParams(0, -2, 1));
    options.addView(planningSelect("Priority", priority, List.of("", "P1", "P2", "P3"),
        List.of(ui.t("All priorities"), "P1", "P2", "P3"), next -> { priority = next; planningChanged(); }));
    if (boardView.equals("table")) options.addView(presentation.icon("columns", 16, ui.t("Visible columns"), this::planningFilters));
    body.addView(options);
    body.addView(presentation.gap(12));
    LinearLayout.LayoutParams rule = new LinearLayout.LayoutParams(-1, ui.dp(1));
    rule.leftMargin = -body.getPaddingLeft();
    rule.rightMargin = -body.getPaddingRight();
    body.addView(ui.divider(), rule);
  }

  private void planningChanged() {
    closePlanningNavigation();
    editing = false;
    loadBoard(true);
  }

  private String planningColumn(String key) {
    switch (key) {
      case "title": return "Title";
      case "status": return "Status";
      case "priority": return "Priority";
      case "assignee": return "Assignee";
      case "labels": return "Labels";
      default: return "Title";
    }
  }

  private int planningColumnWidth(String key) { return ui.dp(key.equals("title") ? 220 : key.equals("assignee") || key.equals("labels") ? 160 : 120); }

  private String planningValue(JSONObject thread, String key) {
    String value = thread.optString(key);
    switch (key) {
      case "status": return ui.t(planningStatus(value));
      case "assignee": return value.equals(account) ? ui.t("Assigned to me") : assigneeName(value);
      case "labels": return join(thread.optJSONArray("labels"), " · ");
      default: return value;
    }
  }

  private void planningTable(List<JSONObject> items) {
    HorizontalScrollView horizontal = new HorizontalScrollView(ui.context);
    horizontal.setContentDescription(ui.t("Table"));
    horizontal.setFillViewport(true);
    LinearLayout table = ui.column();
    LinearLayout headings = ui.row();
    headings.setBackgroundColor(ui.surface);
    for (int i = 0; i < visibleColumns.length(); i++) {
      String key = visibleColumns.optString(i);
      Button heading = presentation.button(ui.t(planningColumn(key)), false, () -> {
        sortBy = List.of("labels", "assignee").contains(key) ? "title" : key;
        sortDescending = !sortDescending; render();
      });
      heading.setMinimumHeight(ui.dp(44));
      heading.setGravity(Gravity.CENTER_VERTICAL | Gravity.START);
      heading.setBackgroundColor(ui.surface);
      if (sortBy.equals(key)) {
        ui.setButtonIcon(heading, sortDescending ? "arrow_down" : "arrow_up", 12, true);
        androidx.core.view.ViewCompat.setStateDescription(heading,
            ui.t(sortDescending ? "Descending" : "Sort by") + ": " + ui.t(planningColumn(key)));
      }
      headings.addView(heading, new LinearLayout.LayoutParams(planningColumnWidth(key), -2));
    }
    table.addView(headings);
    table.addView(ui.divider());
    ScrollView rows = NativeDomainPresentation.scroll(ui);
    LinearLayout content = ui.column();
    for (JSONObject thread : items) {
      LinearLayout row = ui.row();
      row.setContentDescription(itemSummary(thread));
      row.setBackground(ui.states(ui.surface, 0, 0, ui.hover, ui.surface));
      row.setOnClickListener(view -> threadForm(thread));
      ui.focusOnPress(row); ui.buttonKeys(row);
      for (int i = 0; i < visibleColumns.length(); i++) {
        String key = visibleColumns.optString(i);
        FrameLayout cell = new FrameLayout(ui.context);
        cell.setPadding(ui.dp(10), ui.dp(12), ui.dp(10), ui.dp(12));
        presentation.padding(cell, 12, 12);
        TextView value = key.equals("status") ? planningBadge(thread.optString("status")) : presentation.label(key.equals("title")?itemLabel(thread):planningValue(thread, key), "text.ui");
        cell.addView(value, new FrameLayout.LayoutParams(-2, -2, Gravity.CENTER_VERTICAL));
        row.addView(cell, new LinearLayout.LayoutParams(planningColumnWidth(key), -2));
      }
      content.addView(row); content.addView(ui.divider());
    }
    rows.addView(content);
    table.addView(rows, new LinearLayout.LayoutParams(-1, 0, 1));
    horizontal.addView(table, new HorizontalScrollView.LayoutParams(-2, -1));
    LinearLayout.LayoutParams bounds = new LinearLayout.LayoutParams(-1, 0, 1);
    bounds.topMargin = ui.dp(8);
    bounds.bottomMargin = ui.dp(16);
    body.addView(horizontal, bounds);
  }

  private JSONObject newPlanningThread(String group, String value) {
    return object(
        "status", "draft", "priority", priority.isEmpty() ? "P2" : priority,
        "assignee", assignee.isEmpty() ? account : assignee,
        "collections", collection.isEmpty() ? new JSONArray() : new JSONArray(Arrays.asList(collection.split(","))),
        group, value);
  }

  private void planningCard(LinearLayout column, JSONObject thread) {
    LinearLayout card = ui.padded(13, 13);
    presentation.padding(card, 13, 13); presentation.surface(card, "surface", 7, true);
    TextView title = presentation.label(itemLabel(thread), "text.label");

    card.addView(title);
    String owner = thread.optString("assignee");
    LinearLayout metadata = ui.row();
    metadata.setPadding(0, ui.dp(10), 0, 0);
        presentation.padding(metadata, 10, 0);
    TextView priorityLabel = presentation.label(thread.optString("priority"), "text.meta");
    priorityLabel.setPadding(ui.dp(5), 0, ui.dp(5), 0);
        presentation.padding(priorityLabel, 0, 0);
    priorityLabel.setBackground(ui.shape(ui.surface, 4, ui.line));
    metadata.addView(priorityLabel);
    TextView ownerLabel = presentation.label(owner.equals(account) ? ui.t("Assigned to me") : assigneeName(owner), "text.meta");
    ownerLabel.setPadding(ui.dp(8), 0, 0, 0);
        presentation.padding(ownerLabel, 0, 0);
    ownerLabel.setSingleLine(true);
    ownerLabel.setEllipsize(android.text.TextUtils.TruncateAt.END);
    metadata.addView(ownerLabel, new LinearLayout.LayoutParams(0, -2, 1));
    card.addView(metadata);
    String labels = join(thread.optJSONArray("labels"));
    if (!labels.isEmpty()) {
      TextView tags = presentation.label(labels, "text.meta");
      tags.setPadding(0, ui.dp(8), 0, 0);
        presentation.padding(tags, 8, 0);
      card.addView(tags);
    }

    if (board.optBoolean("can_edit")) {
      LinearLayout order = ui.row();
      order.setGravity(Gravity.END | Gravity.CENTER_VERTICAL);
      order.addView(presentation.icon("arrow_up", 13, ui.t("Move up"), () -> moveItem(thread, -1)));
      order.addView(presentation.icon("arrow_down", 13, ui.t("Move down"), () -> moveItem(thread, 1)));
      card.addView(order);
    }
    card.setContentDescription(itemSummary(thread));
    card.setOnClickListener(view -> threadForm(thread));
    ui.focusOnPress(card);
    ui.buttonKeys(card);
    LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2);
    params.bottomMargin = ui.dp(10);
    column.addView(card, params);
    presentation.margins(card, 0, 10);
  }

  private void planningActions(View anchor) {
    NativePopover menu = NativePopover.actions(ui);
    if (board.optBoolean("can_edit"))
      menu.actionOption(ui.t("Extract as threads"), "list_todo", false, true, this::extractThreads);
    menu.actionOption(ui.t("Export"), "download", false, true, () -> exportPlanning(false));
    menu.actionOption(ui.t("Export Markdown"), "download", false, true, () -> exportPlanning(true));
    if (board.optBoolean("can_edit"))
      menu.actionOption(ui.t("Import planning"), "upload", false, true, this::importPlanning);
    menu.showActions(anchor);
  }

  private void planningNavigation() {
    if (planningDrawer != null) { closePlanningNavigation(); return; }
    if (board == null) return;
    ui.dismissMenus();
    planningDrawer = new NativeDrawer(ui, false, this::closePlanningNavigation);
    planningDrawer.addHeading(ui, projectName, "Close sidebar", this::closePlanningNavigation);
    ScrollView list = NativeDomainPresentation.scroll(ui);
    list.setFillViewport(true);
    LinearLayout content = ui.padded(16, 12);
    list.addView(content);
    planningDrawer.sheet.addView(list, new LinearLayout.LayoutParams(-1, 0, 1));
    viewport.addView(planningDrawer, new FrameLayout.LayoutParams(-1, -1));
    planningToggle.setSelected(true);
    shell.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO_HIDE_DESCENDANTS);
    planningDrawer.show();

    boolean edit = board.optBoolean("can_edit");
    EditText search = field(content, "Search threads", query, false);
    search.setImeOptions(android.view.inputmethod.EditorInfo.IME_ACTION_SEARCH);
    Runnable applySearch = () -> { query = search.getText().toString(); planningChanged(); };
    search.setOnEditorActionListener((view, action, event) -> { applySearch.run(); return true; });
    button(content, "Apply", applySearch);
    button(content, "All threads", () -> {
      collection = "";
      savedView = null;
      itemOrder = new JSONArray();
      planningChanged();
    });
    JSONArray saved = board.optJSONArray("views");
    content.addView(presentation.label(ui.t("Saved views"), "text.heading.sm"));
    content.addView(presentation.gap(8));
    if (saved != null)
      for (int i = 0; i < saved.length(); i++) {
        JSONObject view = saved.optJSONObject(i);
        button(
            content,
            view.optString("name"),
            () -> {
              boardView = view.optString("type");
              query = view.optString("search");
              assignee = view.optString("assignee");
              priority = view.optString("priority");
              savedView = view;
              groupBy = view.optString("group_by", "status");
              sortBy = view.optString("sort_by", "manual");
              sortDescending = view.optBoolean("descending");
              itemOrder =
                  view.optJSONArray("order") == null ? new JSONArray() : view.optJSONArray("order");
              if (view.optJSONArray("columns") != null && view.optJSONArray("columns").length() > 0)
                visibleColumns = view.optJSONArray("columns");
              else visibleColumns = new JSONArray(List.of("title", "status", "priority", "assignee", "labels"));
              JSONArray refs = view.optJSONArray("collections");
              collection = refs == null ? "" : joinCSV(refs);
              planningChanged();
            });
      }
    if (savedView != null) {
      button(content, "Edit", this::saveView);
      button(content, "Delete", () -> {
        closePlanningNavigation();
        JSONObject value = copy(savedView);
        try {
          value.put("deleted", true);
        } catch (JSONException ignored) {
        }
        save(
            "/api/project-plugins/" + planningProject() + "/kanban/views",
            value,
            () -> {
              savedView = null;
              load();
            });
      });
      button(content, "Duplicate", () -> {
        savedView = null;
        saveView();
      });
    }
    button(content, "Save current view", this::saveView);
    if (edit) button(content, "New collection", this::collectionForm);
    JSONArray collections = board.optJSONArray("collections");
    List<String> names = new ArrayList<>(List.of(ui.t("All threads"))),
        ids = new ArrayList<>(List.of(""));
    if (collections != null)
      for (int i = 0; i < collections.length(); i++) {
        JSONObject c = collections.optJSONObject(i);
        names.add(c.optString("name"));
        ids.add(c.optString("id"));
      }
    NativeSelect scope = choices(content, "Collections", names, ids, collection);
    if (!collection.isEmpty() && edit && collections != null)
      for (int i = 0; i < collections.length(); i++) {
        JSONObject c = collections.optJSONObject(i);
        if (c.optString("id").equals(collection))
          button(content, "Edit collection", () -> collectionForm(c));
      }
    scope.onChange(next -> {
      if (!next.equals(collection)) {
        scope.bind(next); collection = next; savedView = null; itemOrder = new JSONArray();
        if (collections != null) for (int i = 0; i < collections.length(); i++) {
          JSONObject value = collections.optJSONObject(i);
          if (value.optString("id").equals(next) && value.optJSONArray("order") != null) itemOrder = value.optJSONArray("order");
        }
        planningChanged();
      }
    });
    button(content, "Assigned to me", () -> {
      assignee = assignee.isEmpty() ? account : "";
      planningChanged();
    });
  }

  private void closePlanningNavigation() {
    if (planningDrawer == null) return;
    ui.dismissMenus();
    NativeDrawer drawer = planningDrawer;
    planningDrawer = null;
    drawer.dismiss();
    shell.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_AUTO);
    if (planningToggle != null) {
      planningToggle.setSelected(false);
      if (!closed) planningToggle.requestFocus();
    }
  }

  private Set<String> availableCollections() {
    JSONArray collections = board.optJSONArray("collections");
    if (collections == null) return null;
    Set<String> available = new HashSet<>();
    for (int i = 0; i < collections.length(); i++) {
      JSONObject entry = collections.optJSONObject(i);
      if (entry != null) available.add(entry.optString("id"));
    }
    return available;
  }

  private static JSONArray availableReferences(JSONArray refs, Set<String> available) {
    if (available == null) return refs;
    JSONArray retained = new JSONArray();
    for (int i = 0; i < refs.length(); i++) {
      String id = refs.optString(i);
      if (available.contains(id)) retained.put(id);
    }
    return retained;
  }

  private boolean reconcileCollections() {
    if (collection.isEmpty() && savedView == null) return false;
    Set<String> available = availableCollections();
    if (available == null) return false;
    refreshViewAfterCollectionCleanup(available);
    if (collection.isEmpty()) return false;
    List<String> remaining = new ArrayList<>(Arrays.asList(collection.split(",")));
    if (!remaining.removeIf(id -> !available.contains(id))) return false;
    collection = String.join(",", remaining);
    if (savedView == null) itemOrder = new JSONArray();
    return true;
  }

  private void refreshViewAfterCollectionCleanup(Set<String> available) {
    if (savedView == null) return;
    JSONArray refs = savedView.optJSONArray("collections");
    JSONArray views = board.optJSONArray("views");
    if (refs == null || views == null) return;
    JSONArray retained = availableReferences(refs, available);
    if (retained.length() == refs.length()) return;
    for (int i = 0; i < views.length(); i++) {
      JSONObject view = views.optJSONObject(i);
      if (view == null || !view.optString("id").equals(savedView.optString("id"))) continue;
      if (view.optInt("version") <= savedView.optInt("version") || view.length() != savedView.length()
          || !retained.toString().equals(String.valueOf(view.optJSONArray("collections")))) return;
      // Ignore only the version and the removed collection IDs; other changes must conflict.
      for (Iterator<String> keys = savedView.keys(); keys.hasNext(); ) {
        String key = keys.next();
        if (key.equals("version") || key.equals("collections")) continue;
        if (!view.has(key)) return;
        Object before = savedView.opt(key), after = view.opt(key);
        if (before instanceof JSONArray && after instanceof JSONArray) {
          if (!before.toString().equals(after.toString())) return;
        } else if (!Objects.equals(before, after)) return;
      }
      savedView = view;
      return;
    }
  }

  private String assigneeName(String id) {
    if (id.isEmpty()) return ui.t("Unassigned");
    for (int i = 0; i < profiles.length(); i++) {
      JSONObject person = profiles.optJSONObject(i);
      if (person != null && person.optString("id").equals(id)) return NativeAvatars.name(person);
    }
    return id.equals(account) ? ui.t("Assigned to me") : id;
  }

  private List<String> assigneeIDs(String selected) {
    Set<String> ids = new LinkedHashSet<>(List.of("", account));
    for (int i = 0; i < profiles.length(); i++) {
      JSONObject person = profiles.optJSONObject(i);
      if (person != null) ids.add(person.optString("id"));
    }
    JSONArray items = board == null ? null : board.optJSONArray("items");
    if (items != null)
      for (int i = 0; i < items.length(); i++) {
        JSONObject thread = items.optJSONObject(i);
        if (thread != null) ids.add(thread.optString("assignee"));
      }
    ids.add(selected);
    return new ArrayList<>(ids);
  }

  private List<String> assigneeNames(List<String> ids) {
    List<String> names = new ArrayList<>();
    for (String id : ids) names.add(assigneeName(id));
    return names;
  }

  private String itemLabel(JSONObject thread) { return (thread.optInt("number")>0?"#"+thread.optInt("number")+" ":"")+thread.optString("title"); }

  private String itemSummary(JSONObject thread) {
    if (!boardView.equals("table"))
      return "#" + thread.optInt("number") + " " + thread.optString("title") + " · " + thread.optString("priority");
    List<String> values = new ArrayList<>();
    for (int i = 0; i < visibleColumns.length(); i++) {
      String key = visibleColumns.optString(i);
      values.add(
          key.equals("status") ? ui.t(planningStatus(thread.optString("status")))
              : key.equals("assignee") ? (thread.optString(key).equals(account) ? ui.t("Assigned to me") : assigneeName(thread.optString(key)))
              : key.equals("title") ? itemLabel(thread) : key.equals("labels") ? join(thread.optJSONArray("labels")) : thread.optString(key));
    }
    return String.join(" · ", values);
  }

  private String planningStatus(String state) {
    switch (state) {
      case "draft": return "Draft";
      case "running": return "Working";
      case "review": return "Awaiting review";
      case "done": return "Completed";
      case "canceled": return "Canceled";
      default: return "Ready";
    }
  }

  private void extractThreads() {
    editing = true;
    clearBody();
    heading("Extract as threads");
    EditText markdown = field("Markdown checklist", "", true);
    text(ui.t("Checklist extraction creates threads."));
    String request = java.util.UUID.randomUUID().toString();
    button(
        "Create threads",
        () ->
            save(
                "/api/project-plugins/" + planningProject() + "/kanban/extract-items",
                object(
                    "request_id",
                    request,
                    "markdown",
                    markdown.getText().toString(),
                    "collection_id",
                    collection.split(",")[0]),
                this::load));
    button(
        "Back",
        () -> {
          editing = false;
          render();
        });
  }

  private int orderIndex(String key) {
    for (int i = 0; i < itemOrder.length(); i++) if (itemOrder.optString(i).equals(key)) return i;
    return 10000;
  }

  private void planningFilters() {
    editing = true;
    clearBody();
    heading("Filters");
    NativeSelect
        group =
            choices(
                "Group by",
                List.of(ui.t("Status"), ui.t("Priority"), ui.t("Assignee")),
                List.of("status", "priority", "assignee"),
                groupBy),
        sort =
            choices(
                "Sort by",
                List.of(ui.t("Manual order"), ui.t("Title"), ui.t("Priority"), ui.t("Updated"), ui.t("Status")),
                List.of("manual", "title", "priority", "updated_at", "status"),
                sortBy),
        filter =
            choices(
                "Priority",
                List.of(ui.t("All priorities"), "P1", "P2", "P3"),
                List.of("", "P1", "P2", "P3"),
                priority);
    CheckBox descending = presentation.text(new NativeCheckbox(ui), "text.ui");
    descending.setText(ui.t("Descending"));
    descending.setChecked(sortDescending);
    body.addView(descending);
    List<CheckBox> fields = new ArrayList<>();
    if (boardView.equals("table")) heading("Visible columns");
    for (String name : boardView.equals("table") ? List.of("title", "status", "priority", "assignee", "labels") : List.<String>of()) {
      CheckBox field = presentation.text(new NativeCheckbox(ui), "text.ui");
      field.setText(ui.t(planningColumn(name)));
      field.setTag(name);
      field.setChecked(contains(visibleColumns, name));
      field.setEnabled(!name.equals("title"));
      fields.add(field);
      body.addView(field);
    }
    button(
        "Apply",
        () -> {
          groupBy = choice(group);
          sortBy = choice(sort);
          priority = choice(filter);
          sortDescending = descending.isChecked();
          if (boardView.equals("table")) {
            visibleColumns = new JSONArray();
            for (CheckBox field : fields) if (field.isChecked()) visibleColumns.put(field.getTag());
          }
          planningChanged();
        });
    button(
        "Back",
        () -> {
          editing = false;
          render();
        });
  }

  private static boolean contains(JSONArray values, String id) {
    if (values != null)
      for (int i = 0; i < values.length(); i++) if (values.optString(i).equals(id)) return true;
    return false;
  }

  private void collectionForm() {
    collectionForm(object());
  }

  private void collectionForm(JSONObject current) {
    closePlanningNavigation();
    editing = true;
    clearBody();
    heading("New collection");
    EditText name = field("Name", current.optString("name"), false),
        description = field("Description", current.optString("description"), true);
    button(
        "Save",
        () ->
            save(
                "/api/project-plugins/" + planningProject() + "/kanban/collections",
                object(
                    "id",
                    current.optString("id"),
                    "version",
                    current.optInt("version"),
                    "name",
                    name.getText().toString(),
                    "description",
                    description.getText().toString(),
                    "order",
                    current.optJSONArray("order")),
                this::load));
    if (!current.optString("id").isEmpty()) {
      button(
          "Copy collection",
          () ->
              save(
                  "/api/project-plugins/" + planningProject() + "/kanban/copy-collection",
                  object("id", current.optString("id"), "version", current.optInt("version")),
                  this::load));
      button(
          "Delete",
          () -> {
            JSONObject next = copy(current);
            try {
              next.put("deleted", true);
            } catch (JSONException ignored) {
            }
            save(
                "/api/project-plugins/" + planningProject() + "/kanban/collections",
                next,
                () -> {
                  collection = "";
                  load();
                });
          });
    }
    button(
        "Back",
        () -> {
          editing = false;
          render();
        });
  }

  private void threadForm(JSONObject thread) {
    editing = true;
    clearBody();
    heading("Thread details");
    if (!thread.optString("id").isEmpty()) {
      body.addView(presentation.label(itemLabel(thread), "text.heading.sm"));
      int details = detailsGeneration;
      Button newChat=presentation.button(ui.t("New chat for {thread}","thread","#"+thread.optInt("number")), true, ()->{});
      newChat.setOnClickListener(view -> {
        if (closed || !editing || busy || details != detailsGeneration || !newChat.isEnabled()) return;
        newThreadChat.accept(thread);
      });
      newChat.setEnabled(board.optBoolean("can_create",board.optBoolean("can_edit")));body.addView(newChat);
      LinearLayout related=ui.column();body.addView(related);related.addView(presentation.label(ui.t("Related chats"), "text.label"));
      loadRelatedChats(thread.optString("id"),related,"");
    }
    if (board.optBoolean("can_edit") && !thread.optString("id").isEmpty()) {
      button(
          "Copy thread",
          () -> {
            JSONObject next = copy(thread);
            next.remove("id");
            next.remove("version");
            try {
              next.put("status", "draft");
            } catch (JSONException ignored) {
            }
            threadForm(next);
          });
      button(
          "Delete",
          () -> {
            JSONObject next = copy(thread);
            try {
              next.put("deleted", true);
            } catch (JSONException ignored) {
            }
            save("/api/project-plugins/" + planningProject() + "/kanban/items", next, this::load);
          });
      button("Move up", () -> moveItem(thread, -1));
      button("Move down", () -> moveItem(thread, 1));
    }
    button(
        "Back",
        () -> {
          editing = false;
          render();
        });
    EditText title = field("Title", thread.optString("title"), false),
        description = field("Description", thread.optString("description"), true),
        acceptance = field("Acceptance criteria", thread.optString("acceptance"), true),
        labels = field("Labels", join(thread.optJSONArray("labels")), false);
    List<String> assigneeIDs = assigneeIDs(thread.optString("assignee"));
    NativeSelect assignee = choices("Assignee", assigneeNames(assigneeIDs), assigneeIDs, thread.optString("assignee"));
    assigneeInput = assignee;
    List<String> states = new ArrayList<>(List.of("draft", "ready"));
    if (!thread.optString("id").isEmpty()) states.addAll(List.of("running", "review", "done", "canceled"));
    List<String> stateNames = new ArrayList<>();
    for (String state : states) stateNames.add(ui.t(planningStatus(state)));
    NativeSelect
        priority =
            choices(
                "Priority",
                List.of("P1", "P2", "P3"),
                List.of("P1", "P2", "P3"),
                thread.optString("priority", "P2")),
        status =
            choices(
                "Status",
                stateNames,
                states,
                thread.optString("status", "draft"));
    status.setEnabled(board.optBoolean("can_edit"));
    List<CheckBox> membership = new ArrayList<>();
    JSONArray collections = board.optJSONArray("collections");
    if (collections != null)
      for (int i = 0; i < collections.length(); i++) {
        JSONObject c = collections.optJSONObject(i);
        CheckBox box = presentation.text(new NativeCheckbox(ui), "text.ui");
        box.setText(c.optString("name"));
        box.setTag(c.optString("id"));
        box.setChecked(contains(thread.optJSONArray("collections"), c.optString("id")));
        membership.add(box);
        body.addView(box);
      }
    if (board.optBoolean("can_edit")) {
      button(
          "Save",
          () -> {
            JSONObject next = copy(thread);
            JSONArray refs = new JSONArray();
            for (CheckBox box : membership) if (box.isChecked()) refs.put(box.getTag());
            try {
              next.put("title", title.getText().toString());
              next.put("description", description.getText().toString());
              next.put("acceptance", acceptance.getText().toString());
              next.put("assignee", choice(assignee));
              next.put(
                  "labels",
                  new JSONArray(Arrays.asList(labels.getText().toString().split(",\\s*"))));
              next.put("priority", choice(priority));
              next.put("status", choice(status));
              next.put("collections", refs);
            } catch (JSONException ignored) {
            }
            save("/api/project-plugins/" + planningProject() + "/kanban/items", next, this::load);
          });
      if (!thread.optString("id").isEmpty())
        button(
            "Archive",
            () -> {
              JSONObject next = copy(thread);
              try {
                next.put("archived", true);
              } catch (JSONException ignored) {
              }
              save("/api/project-plugins/" + planningProject() + "/kanban/items", next, this::load);
            });
    }
  }

  private void loadRelatedChats(String thread,LinearLayout target,String cursor) {
    read.read("/api/project-plugins/"+project+"/kanban/items/"+thread+"/chats"+(cursor.isEmpty()?"":"?after="+android.net.Uri.encode(cursor)),(page,error)->{
      if(closed||!target.isAttachedToWindow())return;
      if(error!=null){target.addView(presentation.error(error.getMessage()));return;}
      JSONArray chats=page==null?null:page.optJSONArray("items");
      if(chats==null||chats.length()==0)target.addView(presentation.label(ui.t("No related chats"), "text.meta"));
      if(chats!=null)for(int i=0;i<chats.length();i++){JSONObject chat=chats.optJSONObject(i);target.addView(presentation.quiet(chat.optString("title",ui.t("New chat")), ()->openSession.accept(chat.optString("id"))));}
      String next=page==null?"":page.optString("next_cursor");if(!next.isEmpty()){Button more=presentation.quiet(ui.t("Show more"), ()->{});more.setOnClickListener(view->{target.removeView(more);loadRelatedChats(thread,target,next);});target.addView(more);}
    });
  }
  private void moveItem(JSONObject thread, int delta) {
    if (busy || board == null || !board.optBoolean("can_edit")) return;
    List<String> order = new ArrayList<>();
    for (JSONObject value : planningItems()) order.add(value.optString("id"));
    int index = order.indexOf(thread.optString("id")), next = index + delta;
    if (index < 0 || next < 0 || next >= order.size()) return;
    Collections.swap(order, index, next);
    itemOrder = new JSONArray(order);
    sortBy = "manual";
    JSONObject value = savedView == null ? null : copy(savedView);
    String kind = "views";
    if (value == null) {
      JSONArray collections = board.optJSONArray("collections");
      if (collections != null)
        for (int i = 0; i < collections.length(); i++)
          if (collections.optJSONObject(i).optString("id").equals(collection)) {
            value = copy(collections.optJSONObject(i));
            kind = "collections";
          }
    }
    if (value == null)
      value =
          object(
              "name",
              ui.t("All threads"),
              "schema_version",
              1,
              "type",
              boardView,
              "collections",
              new JSONArray(),
              "group_by",
              groupBy,
              "search", query,
              "priority", priority,
              "assignee", assignee,
              "columns", visibleColumns,
              "sort_by",
              "manual");
    try {
      value.put("order", itemOrder);
      if (kind.equals("views")) {
        value.put("sort_by", "manual");
        // For a selected view, drop only deleted references even if its version still conflicts.
        if (savedView != null) {
          JSONArray refs = value.optJSONArray("collections");
          if (refs != null) value.put("collections", availableReferences(refs, availableCollections()));
        }
      }
    } catch (JSONException ignored) {
    }
    if (kind.equals("views")) writeView(value);
    else save("/api/project-plugins/" + planningProject() + "/kanban/collections", value, this::load);
  }

  private void writeView(JSONObject value) {
    if (closed || busy) return;
    // Don't let a pending poll redraw the board before the write callback adopts its version.
    loadGeneration++;
    loadingPath = "";
    schedulePoll();
    save("/api/project-plugins/" + planningProject() + "/kanban/views", value, result -> {
      if (savedView != null && result != null && result.optString("id").equals(savedView.optString("id"))
          && result.optInt("version") > savedView.optInt("version")) savedView = result;
      loadBoard(true);
    });
  }

  private static String join(JSONArray values) {
    return join(values, ", ");
  }

  private static String join(JSONArray values, String separator) {
    List<String> out = new ArrayList<>();
    if (values != null) for (int i = 0; i < values.length(); i++) out.add(values.optString(i));
    return String.join(separator, out);
  }

  private static String joinCSV(JSONArray values) {
    List<String> out = new ArrayList<>();
    for (int i = 0; i < values.length(); i++) out.add(values.optString(i));
    return String.join(",", out);
  }

  private void saveView() {
    closePlanningNavigation();
    editing = true;
    clearBody();
    heading("Save current view");
    EditText name = field("View name", savedView == null ? "" : savedView.optString("name"), false);
    button(
        "Save",
        () ->
            writeView(
                object(
                    "id",
                    savedView == null ? "" : savedView.optString("id"),
                    "version",
                    savedView == null ? 0 : savedView.optInt("version"),
                    "group_by",
                    groupBy,
                    "sort_by",
                    sortBy,
                    "descending",
                    sortDescending,
                    "columns",
                    visibleColumns,
                    "name",
                    name.getText().toString(),
                    "schema_version",
                    1,
                    "type",
                    boardView,
                    "collections",
                    collection.isEmpty()
                        ? new JSONArray()
                        : new JSONArray(Arrays.asList(collection.split(","))),
                    "search",
                    query,
                    "assignee",
                    assignee,
                    "priority",
                    priority,
                    "order",
                    itemOrder)));
    button(
        "Back",
        () -> {
          editing = false;
          render();
        });
  }

  private void exportPlanning(boolean markdown) {
    request(
        "/api/project-plugins/"
            + planningProject()
            + "/kanban/export"
            + (markdown ? "?format=markdown" : ""),
        value -> {
          try {
            String contents = markdown ? value.optString("markdown") : value.toString(2);
            exportFile.accept(
                new NativeFileData(
                    markdown ? "text/markdown" : "application/json",
                    contents.getBytes(java.nio.charset.StandardCharsets.UTF_8)),
                markdown ? "spool-planning.md" : "spool-planning.json");
          } catch (Exception error) {
            showError(error);
          }
        });
  }

  private void importPlanning() {
    if (attachmentPicker == null) return;
    attachmentPicker.pick(
        files -> {
          if (closed) return;
          try {
            if (files.length() != 1) throw new java.io.IOException(ui.t("Import planning"));
            byte[] bytes =
                android.util.Base64.decode(
                    files.optJSONObject(0).optString("data"), android.util.Base64.DEFAULT);
            JSONObject value =
                new JSONObject(new String(bytes, java.nio.charset.StandardCharsets.UTF_8));
            save("/api/project-plugins/" + planningProject() + "/kanban/import", value, this::load);
          } catch (Exception error) {
            showError(error);
          }
        },
        this::showError);
  }

}
