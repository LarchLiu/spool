package com.cloudgeek.spool.android;

import android.app.Dialog;
import android.os.Handler;
import android.os.Looper;
import android.view.*;
import android.widget.*;
import java.util.*;
import java.util.function.Consumer;
import org.json.*;

/** Native Task, planning and Bot client. The host remains the only state writer. */
final class NativeTaskWorkspace extends Dialog {
  private final NativeUi ui;
  private final NativeFileBrowser.Read read;
  private final NativeFileBrowser.Write write;
  private final String project, account, endpoint, projectName;
  private final FrameLayout viewport;
  private final LinearLayout shell, body, toolbar, settingsActions, header, taskHeading, taskNavigation;
  private NativeDrawer planningDrawer;
  private NativeUi.IconButton planningToggle;
  private final ScrollView taskNavigationScroll;
  private final ImageView headerMark;
  private final ScrollView scroll, taskActionScroll;
  private TaskActionPanel taskActionPanel;
  private final Map<String, ReviewDraft> reviewDrafts = new HashMap<>();
  private JSONArray taskProjects = new JSONArray();
  private boolean taskProjectsLoading, taskProjectsLoaded;
  private String navigationLoadingPath = "", navigationValue = "";
  private int navigationGeneration;
  private int restoreScroll = -1, savedScroll;
  private final TextView notice;
  private final Handler handler = new Handler(Looper.getMainLooper());
  private android.window.OnBackInvokedCallback backCallback;
  private String selectedProject = "";

  private String planningProject() {
    return selectedProject.isEmpty() ? project : selectedProject;
  }

  private String taskEndpoint() {
    return "/api/projects/"
        + android.net.Uri.encode(selectedProject.isEmpty() ? project : selectedProject);
  }

  private String screen,
      selected = "",
      tab = "Result",
      query = "",
      collection = "",
      boardView = "kanban",
      priority = "",
      assignee = "";
  private boolean closed, editing, busy;
  private final Map<String, Integer> pageCounts = new HashMap<>();
  private String listPath = "", nextPage = "", loadingPath = "";
  private int loadGeneration, loadingDepth, displayedDepth;
  private ExecutionPanel executionPanel;
  private String sendingApproval = "", resolvedApproval = "";
  Consumer<String> openExternal = url -> {};
  private String pendingSource = "", loadedTask = "";
  private String taskSearch = "",
      taskStatus = "unfinished",
      taskProject = "",
      taskAssignee = "",
      lastValue = "";
  private int epoch;
  private JSONObject task, board;
  private JSONObject savedView;
  private String groupBy = "status", sortBy = "manual";
  private String kanbanGroup = "draft";
  private boolean sortDescending, awaitingReview;
  private JSONArray itemOrder = new JSONArray(),
      visibleColumns =
          new JSONArray(List.of("title", "status", "priority", "assignee", "labels", "task"));
  private JSONArray tasks = new JSONArray();
  private JSONArray profiles = new JSONArray();
  private NativeSelect assigneeInput;
  Consumer<String> openSession = id -> {};
  NativeWikiQuestions.Pick attachmentPicker;
  java.util.function.BiConsumer<NativeFileData, String> exportFile = (data, name) -> {};
  private final Runnable poll =
      () -> {
        if (!closed && isShowing() && !editing) {
          if (busy) schedulePoll(); else load();
        }
      };

  NativeTaskWorkspace(
      NativeUi ui,
      String project,
      String account,
      String name,
      String screen,
      NativeFileBrowser.Read read,
      NativeFileBrowser.Write write) {
    super(ui.context);
    this.ui = ui;
    this.project = project;
    this.account = account;
    projectName = name;
    this.screen = screen;
    this.read = read;
    this.write = write;
    endpoint = "/api/projects/" + android.net.Uri.encode(project);
    requestWindowFeature(Window.FEATURE_NO_TITLE);
    shell = ui.column();
    shell.setBackgroundColor(ui.surface);
    viewport = new FrameLayout(ui.context);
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
    headerMark = ui.decorativeIcon(screen.equals("kanban") ? "columns" : "list_todo", 19);
    headerMark.setImageTintList(android.content.res.ColorStateList.valueOf(ui.primary));
    LinearLayout.LayoutParams markParams = new LinearLayout.LayoutParams(ui.dp(19), ui.dp(19));
    markParams.setMargins(ui.dp(8), 0, ui.dp(12), 0);
    header.addView(headerMark, markParams);
    TextView title = ui.bold(name, 14);
    title.setSingleLine(true);
    title.setEllipsize(android.text.TextUtils.TruncateAt.END);
    header.addView(title, new LinearLayout.LayoutParams(0, -2, 1));
    header.addView(ui.icon("refresh", 18, ui.t("Refresh"), this::load));
    header.addView(ui.icon("close", 18, ui.t("Close"), this::back));
    shell.addView(header);
    toolbar = ui.row();
    shell.addView(toolbar);
    shell.addView(ui.divider());
    notice = ui.text("", 12, ui.muted);
    notice.setPadding(ui.dp(16), ui.dp(8), ui.dp(16), ui.dp(8));
    notice.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
    shell.addView(notice);
    LinearLayout content = ui.row();
    content.setGravity(Gravity.TOP);
    shell.addView(content, new LinearLayout.LayoutParams(-1, 0, 1));
    taskNavigationScroll = new ScrollView(ui.context);
    taskNavigationScroll.setBackgroundColor(ui.sidebar);
    taskNavigationScroll.setVisibility(View.GONE);
    taskNavigation = ui.padded(12, 16);
    taskNavigationScroll.addView(taskNavigation);
    content.addView(taskNavigationScroll, new LinearLayout.LayoutParams(ui.dp(270), -1));
    LinearLayout reading = ui.column();
    content.addView(reading, new LinearLayout.LayoutParams(0, -1, 1));
    taskHeading = ui.column();
    taskHeading.setVisibility(View.GONE);
    reading.addView(taskHeading, new LinearLayout.LayoutParams(-1, -2));
    scroll = new ScrollView(ui.context);
    scroll.setFillViewport(true);
    body = ui.padded(16, 16);
    body.setClipToPadding(false);
    scroll.addView(body);
    reading.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
    taskActionScroll = new ScrollView(ui.context) {
      @Override protected void onMeasure(int width, int height) {
        // Leave room for the reading page, including when the IME shrinks the window.
        int available = MeasureSpec.getSize(height);
        int maximum = Math.min(ui.dp(340), Math.round(available * .55f));
        super.onMeasure(width, MeasureSpec.makeMeasureSpec(maximum, MeasureSpec.AT_MOST));
      }
    };
    taskActionScroll.setVisibility(View.GONE);
    taskActionScroll.setBackgroundColor(ui.surface);
    reading.addView(taskActionScroll, new LinearLayout.LayoutParams(-1, -2));
    settingsActions = ui.padded(16, 12);
    settingsActions.setBackgroundColor(ui.surface);
    settingsActions.setVisibility(View.GONE);
    shell.addView(settingsActions, new LinearLayout.LayoutParams(-1, -2));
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
    if (screen.equals("kanban")) read.read("/api/profiles", (value, error) -> {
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

  void selectTask(String id) {
    selected = id;
    lastValue = "";
    load();
  }

  JSONObject navigationState() {
    return object(
        "selected",
        selected,
        "selected_project",
        selectedProject,
        "tab",
        tab,
        "search",
        taskSearch,
        "status",
        taskStatus,
        "project",
        taskProject,
        "assignee",
        taskAssignee,
        "collection",
        collection,
        "view",
        boardView,
        "kanban_group",
        kanbanGroup,
        "planning_search", query,
        "planning_priority", priority,
        "planning_assignee", assignee,
        "awaiting_review", awaitingReview,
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
    selected = value.optString("selected");
    selectedProject = value.optString("selected_project");
    tab = value.optString("tab", "Result");
    taskSearch = value.optString("search");
    taskStatus = value.optString("status", "unfinished");
    taskProject = value.optString("project");
    taskAssignee = value.optString("assignee");
    collection = value.optString("collection");
    boardView = value.optString("view", "kanban");
    kanbanGroup = value.optString("kanban_group", "draft");
    query = value.optString("planning_search");
    priority = value.optString("planning_priority");
    assignee = value.optString("planning_assignee");
    awaitingReview = value.optBoolean("awaiting_review");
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
    executionPanel = null;
    handler.removeCallbacksAndMessages(null);
    tasks = new JSONArray();
    task = null;
    board = null;
    body.removeAllViews();
    super.dismiss();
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
    } else if (!selected.isEmpty()) {
      selected = "";
      load();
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
    String path =
        screen.equals("kanban") && selected.isEmpty()
                ? "/api/project-plugins/"
                    + android.net.Uri.encode(planningProject())
                    + "/kanban"
                    + (pendingSource.isEmpty()
                        ? ""
                        : "?item=" + android.net.Uri.encode(pendingSource))
                : selected.isEmpty()
                    ? (project.isEmpty() ? "/api/tasks" : endpoint + "/tasks")
                    : taskEndpoint() + "/tasks/" + selected;
    if (screen.equals("tasks") && selected.isEmpty()) return taskListPath();
    if (screen.equals("kanban") && selected.isEmpty() && pendingSource.isEmpty())
      path += (path.contains("?") ? "&" : "?")
          + "collections=" + android.net.Uri.encode(collection)
          + "&search=" + android.net.Uri.encode(query)
          + "&priority=" + android.net.Uri.encode(priority)
          + "&assignee=" + android.net.Uri.encode(assignee)
          + "&awaiting_review=" + (awaitingReview ? "true" : "");
    return path;
  }

  private String taskListPath() {
    return (project.isEmpty() ? "/api/tasks" : endpoint + "/tasks")
        + "?search=" + android.net.Uri.encode(taskSearch)
        + "&status=" + android.net.Uri.encode(taskStatus)
        + "&project=" + android.net.Uri.encode(taskProject)
        + "&assignee=" + android.net.Uri.encode(taskAssignee);
  }

  private boolean wideTasks() {
    return screen.equals("tasks") && ui.context.getResources().getConfiguration().screenWidthDp > 780;
  }

  private void load() {
    if (closed || editing) return;
    if (wideTasks() && !selected.isEmpty()) loadTaskNavigation();
    String path = loadPath();
    int depth = pageCounts.getOrDefault(path, 1);
    if (path.equals(loadingPath) && depth == loadingDepth) return;
    if (!loadingPath.isEmpty() && !path.equals(loadingPath)) lastValue = "";
    if (executionPanel != null && !path.equals(executionPanel.path)) executionPanel = null;
    handler.removeCallbacks(poll);
    loadingPath = path;
    loadingDepth = depth;
    boolean enteringPlanning = screen.equals("kanban") && selected.isEmpty()
        && (toolbar.getVisibility() != View.VISIBLE
            || !(toolbar.getChildAt(0) instanceof NativeProjectPluginToolbar));
    if (enteringPlanning) {
      tabs(true);
      taskNavigationScroll.setVisibility(View.GONE);
      taskHeading.setVisibility(View.GONE);
      taskActionScroll.setVisibility(View.GONE);
      body.removeAllViews();
    }
    if (enteringPlanning || lastValue.isEmpty()) {
      notice.setText(ui.t("Loading…"));
      notice.setVisibility(View.VISIBLE);
    }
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
              if (page.has("tasks") || previous.has("tasks"))
                merged.put("tasks", append(previous.optJSONArray("tasks"), page.optJSONArray("tasks")));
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
        JSONObject item = group.optJSONObject(i);
        String id = item == null || item.isNull("id") ? "" : item.optString("id");
        if (id.isEmpty() || seen.add(id)) items.put(group.opt(i));
      }
    }
    return items;
  }

  private void finishLoad(String path, int depth, String next, JSONObject value) {
    loadingPath = "";
    notice.setText("");
    notice.setVisibility(View.GONE);
    if (selected.isEmpty()) {
      listPath = path;
      nextPage = next;
      displayedDepth = depth;
      if (screen.equals("kanban")) {
        board = value;
        JSONArray views = board.optJSONArray("views");
        if (savedView != null && views != null) for (int i = 0; i < views.length(); i++) {
          JSONObject view = views.optJSONObject(i);
          if (view != null && view.optString("id").equals(savedView.optString("id"))) {
            savedView = view;
            break;
          }
        }
      }
      else tasks = array(value);
    } else {
      task = value;
      if (!loadedTask.equals(path)) {
        loadedTask = path;
        tab = value.optString("status").equals("running") || value.optString("status").equals("queued")
            ? "Execution" : "Result";
      }
    }
    String signature = path + value;
    if (!signature.equals(lastValue)) {
      lastValue = signature;
      render();
    } else if (executionPanel != null) executionPanel.refresh();
    if (board != null && !pendingSource.isEmpty()) {
      String item = pendingSource;
      pendingSource = "";
      JSONArray items = board.optJSONArray("items");
      if (items != null)
        for (int i = 0; i < items.length(); i++) {
          JSONObject source = items.optJSONObject(i);
          if (source.optString("id").equals(item)) {
            itemForm(source);
            break;
          }
        }
    }
    schedulePoll();
  }

  private void schedulePoll() {
    handler.removeCallbacks(poll);
    handler.postDelayed(poll, 3000);
  }

  private void requestAll(String path, Consumer<JSONObject> done) {
    requestAll(path, "", new JSONArray(), done);
  }

  private void requestAll(String path, String after, JSONArray items, Consumer<JSONObject> done) {
    request(
        path
            + (after.isEmpty()
                ? ""
                : (path.contains("?") ? "&" : "?") + "after=" + android.net.Uri.encode(after)),
        page -> {
          JSONArray values = array(page);
          for (int i = 0; i < values.length(); i++) items.put(values.opt(i));
          String next = page.optString("next_cursor");
          if (!next.isEmpty() && items.length() < 5001) requestAll(path, next, items, done);
          else done.accept(object("items", items));
        });
  }

  private void morePages() {
    morePages(body);
  }

  private void morePages(LinearLayout parent) {
    String path = listPath;
    if (!nextPage.isEmpty()) {
      parent.addView(ui.button(ui.t("Show more"), false, () -> {
            boolean navigation = wideTasks() && !selected.isEmpty();
            if (!path.equals(navigation ? taskListPath() : loadPath()) || !path.equals(listPath) || nextPage.isEmpty()) return;
            int depth = pageCounts.getOrDefault(path, 1);
            if (path.equals(loadingPath) && depth > displayedDepth) return;
            pageCounts.put(path, displayedDepth + 1);
            if (navigation) loadTaskNavigation(); else load();
          }), new LinearLayout.LayoutParams(-1, -2));
    }
  }

  private void loadTaskNavigation() {
    String path = taskListPath();
    if (!navigationLoadingPath.isEmpty() && navigationLoadingPath.equals(path)) return;
    navigationLoadingPath = path;
    navigationPages(path, ++navigationGeneration, pageCounts.getOrDefault(path, 1), 1, "", null);
  }

  private void navigationPages(String path, int generation, int remaining, int depth, String cursor, JSONObject previous) {
    read.read(path + (cursor.isEmpty() ? "" : "&after=" + android.net.Uri.encode(cursor)), (value, error) -> {
      if (closed || generation != navigationGeneration) return;
      if (error != null || editing || !wideTasks() || selected.isEmpty() || !path.equals(taskListPath())) {
        navigationLoadingPath = ""; return;
      }
      JSONObject merged = copy(value);
      try { if (previous != null) merged.put("items", append(array(previous), array(value))); }
      catch (JSONException invalid) { throw new IllegalArgumentException(invalid); }
      String next = value.isNull("next_cursor") ? "" : value.optString("next_cursor");
      if (remaining > 1 && !next.isEmpty()) {
        navigationPages(path, generation, remaining - 1, depth + 1, next, merged); return;
      }
      navigationLoadingPath = "";
      listPath = path; nextPage = next; displayedDepth = depth;
      tasks = array(merged);
      String signature = path + merged;
      if (!signature.equals(navigationValue)) {
        navigationValue = signature;
        // A synchronous transport must not rebuild an in-progress render.
        handler.post(() -> { if (!closed && !editing && wideTasks()) render(); });
      }
    });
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

  private void action(JSONObject value, String action, JSONObject extra) {
    JSONObject input = copy(extra);
    try {
      input.put("action", action);
      input.put("version", value.getInt("version"));
      JSONObject review = value.optJSONObject("review");
      if (review != null) {
        input.put("review_id", review.optString("id"));
        input.put("commit", review.optString("commit"));
      }
    } catch (JSONException e) {
      showError(e);
      return;
    }
    if (busy || closed) return;
    String identity = taskIdentity(value);
    int token = epoch;
    boolean fromForm = editing;
    ReviewDraft submittedDraft = reviewDrafts.get(identity);
    String submittedFeedback = submittedDraft == null ? "" : submittedDraft.feedback;
    busy = true;
    if (taskActionPanel != null) taskActionPanel.updateEnabled();
    notice.setVisibility(View.VISIBLE);
    notice.setText(ui.t("Saving…"));
    write.write("/api/projects/" + value.optString("project_id") + "/tasks/"
        + value.optString("id") + "/actions", input, (result, error) -> {
      busy = false;
      if (closed) return;
      if (taskActionPanel != null) taskActionPanel.updateEnabled();
      if (error == null && submittedDraft != null && submittedDraft.feedback.equals(submittedFeedback)) {
        submittedDraft.feedback = "";
        submittedDraft.pause = false;
      }
      boolean sameTask = identity.equals(taskEndpoint() + "/tasks/" + selected);
      if (!sameTask || (fromForm ? token != epoch : editing)) return;
      if (error != null) {
        showError(error);
        schedulePoll();
        return;
      }
      editing = false;
      taskActionPanel = null;
      lastValue = "";
      load();
    });
  }

  private void text(String value) {
    TextView view = ui.text(value, 14, ui.text);
    view.setTextIsSelectable(true);
    view.setPadding(0, ui.dp(6), 0, ui.dp(6));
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

  private JSONObject botPerson(JSONObject bot) {
    return object("id", bot.optString("id", "assistant"), "nickname", bot.optString("name"), "assistant", true, "avatar", bot.optJSONObject("avatar_config"));
  }

  private View botAvatar(JSONObject bot) {
    View avatar = ui.avatar(botPerson(bot), 32);
    avatar.setContentDescription(bot.optString("name"));
    return avatar;
  }

  private void evidence(JSONObject review) {
    JSONArray acceptance = review.optJSONArray("acceptance_results"),
        findings = review.optJSONArray("findings");
    if (acceptance != null)
      for (int i = 0; i < acceptance.length(); i++) {
        JSONObject item = acceptance.optJSONObject(i);
        text(item.optString("status") + " · " + item.optString("criterion"));
        markdown(item.optString("detail"));
      }
    if (findings != null)
      for (int i = 0; i < findings.length(); i++) {
        JSONObject finding = findings.optJSONObject(i);
        text(
            finding.optString("severity")
                + " · "
                + finding.optString("file")
                + (finding.optInt("line") > 0 ? ":" + finding.optInt("line") : ""));
        markdown(finding.optString("reason"));
        markdown(finding.optString("suggestion"));
      }
  }

  private void heading(String value) {
    if (editing) {
      taskNavigationScroll.setVisibility(View.GONE);
      taskHeading.setVisibility(View.GONE);
      taskActionScroll.setVisibility(View.GONE);
      header.setVisibility(View.VISIBLE);
      toolbar.setVisibility(View.GONE);
      body.setPadding(ui.dp(16), ui.dp(16), ui.dp(16), ui.dp(16));
    }
    body.addView(ui.bold(ui.t(value), 17));
    body.addView(ui.space(8));
  }

  private void button(String key, Runnable action) {
    button(body, key, action);
  }

  private void button(LinearLayout parent, String key, Runnable action) {
    Button button = ui.button(ui.t(key), false, action);
    LinearLayout.LayoutParams at = new LinearLayout.LayoutParams(-1, -2);
    at.bottomMargin = ui.dp(8);
    parent.addView(button, at);
  }

  private EditText field(String key, String value, boolean multiline) {
    return field(body, key, value, multiline);
  }

  private EditText field(LinearLayout parent, String key, String value, boolean multiline) {
    parent.addView(ui.text(ui.t(key), 12, ui.muted));
    EditText input = ui.field(ui.t(key), false);
    input.setText(value);
    if (multiline) {
      input.setSingleLine(false);
      input.setMinLines(3);
      input.setGravity(Gravity.TOP);
    }
    parent.addView(input, new LinearLayout.LayoutParams(-1, -2));
    parent.addView(ui.space(10));
    return input;
  }

  private NativeSelect choices(String key, List<String> labels, List<String> values, String selected) {
    return choices(body, key, labels, values, selected);
  }

  private NativeSelect choices(LinearLayout parent, String key, List<String> labels, List<String> values, String selected) {
    parent.addView(ui.text(ui.t(key), 12, ui.muted));
    String value = values.contains(selected) ? selected : values.isEmpty() ? "" : values.get(0);
    NativeSelect[] ref = new NativeSelect[1];
    NativeSelect input = new NativeSelect(ui, ui.t(key), value, values.toArray(new String[0]), labels.toArray(new String[0]), false, next -> ref[0].bind(next));
    ref[0] = input;
    parent.addView(input, new LinearLayout.LayoutParams(-1, -2));
    parent.addView(ui.space(10));
    return input;
  }

  private String choice(NativeSelect input) { return input.value(); }

  private void tabs(boolean planning) {
    header.setVisibility(View.GONE);
    headerMark.setImageDrawable(NativeIcons.drawable(ui.context,
        screen.equals("kanban") ? "columns" : "list_todo", ui.primary, ui.dp(19)));
    toolbar.removeAllViews();
    toolbar.setVisibility(View.VISIBLE);
    toolbar.setPadding(0, 0, 0, 0);
    if (planning) {
      planningToggle = ui.icon("menu", 17, ui.t("Collections"), this::planningNavigation);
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
          } else {
            ui.setButtonIcon(option, icon, 14, false);
            option.setPadding(ui.dp(8), ui.dp(6), ui.dp(8), ui.dp(6));
          }
        }
      };
      bar.addView(ui.icon("refresh", 15, ui.t("Refresh"), this::load));
      bar.addView(ui.icon("close", 16, ui.t("Close"), this::dismiss));
      toolbar.addView(bar, new LinearLayout.LayoutParams(-1, ui.dp(56)));
      return;
    }
    LinearLayout bar = ui.row();
    bar.setPadding(ui.dp(8), 0, ui.dp(8), 0);
    ImageView mark = ui.decorativeIcon("list_todo", 19);
    mark.setImageTintList(android.content.res.ColorStateList.valueOf(ui.primary));
    LinearLayout.LayoutParams markBounds = new LinearLayout.LayoutParams(ui.dp(19), ui.dp(19));
    markBounds.setMargins(ui.dp(4), 0, ui.dp(8), 0);
    bar.addView(mark, markBounds);
    TextView title = ui.bold(ui.t("Tasks"), 14);
    title.setSingleLine(true);
    bar.addView(title, new LinearLayout.LayoutParams(0, -2, 1));
    Button create = ui.button(ui.t("New task"), true,
        () -> { if (project.isEmpty()) chooseTaskProject(); else newTask(null); });
    ui.setButtonIcon(create, "plus", 15, false);
    bar.addView(create);
    if (!project.isEmpty()) {
      bar.addView(ui.icon("settings", 16, ui.t("Task settings"), this::projectSettings));
      bar.addView(ui.icon("columns", 16, ui.t("Kanban"), () -> {
        screen = "kanban"; selected = ""; selectedProject = ""; load();
      }));
    }
    bar.addView(ui.icon("refresh", 16, ui.t("Refresh"), this::load));
    bar.addView(ui.icon("close", 16, ui.t("Close"), this::dismiss));
    toolbar.addView(bar, new LinearLayout.LayoutParams(-1, ui.dp(56)));
  }

  private void render() {
    if (editing || closed) return;
    settingsActions.setVisibility(View.GONE);
    settingsActions.removeAllViews();
    taskHeading.setVisibility(View.GONE);
    taskHeading.removeAllViews();
    taskActionScroll.setVisibility(View.GONE);
    schedulePoll();
    epoch++;
    body.removeAllViews();
    boolean planning = screen.equals("kanban") && selected.isEmpty();
    int verticalPadding = planning ? 0 : ui.dp(16);
    body.setPadding(ui.dp(16), verticalPadding, ui.dp(16), verticalPadding);
    notice.setVisibility(notice.getText().length() == 0 ? View.GONE : View.VISIBLE);
    if (selected.isEmpty() || !tab.equals("Execution")) executionPanel = null;
    if (restoreScroll >= 0) {
      int position = restoreScroll;
      restoreScroll = -1;
      scroll.post(
          () -> {
            if (!closed) scroll.scrollTo(0, position);
          });
    }
    tabs(planning);
    taskNavigationScroll.setVisibility(wideTasks() ? View.VISIBLE : View.GONE);
    if (wideTasks()) {
      taskNavigation.removeAllViews();
      taskList(taskNavigation);
    }
    if (!selected.isEmpty()) {
      detail();
      return;
    }
    if (screen.equals("kanban")) {
      planning();
      return;
    }
    if (wideTasks()) {
      heading("Select a task");
      return;
    }
    taskList(body);
  }

  private void taskList(LinearLayout body) {
    if (!project.isEmpty()) {
      NativeSelect projectFilter = new NativeSelect(ui, ui.t("Projects"), project,
          new String[] {project}, new String[] {projectName}, false, next -> {});
      projectFilter.setEnabled(false);
      body.addView(projectFilter, new LinearLayout.LayoutParams(-1, -2));
    } else {
      List<String> ids = new ArrayList<>(List.of("")), names = new ArrayList<>(List.of(ui.t("All projects")));
      for (int i = 0; i < taskProjects.length(); i++) {
        JSONObject value = taskProjects.optJSONObject(i);
        ids.add(value.optString("id")); names.add(value.optString("name"));
      }
      NativeSelect projectFilter = new NativeSelect(ui, ui.t("Projects"), taskProject,
          ids.toArray(new String[0]), names.toArray(new String[0]), false, next -> {
            taskProject = next; lastValue = ""; load();
          });
      body.addView(projectFilter, new LinearLayout.LayoutParams(-1, -2));
    }
    loadTaskProjects();
    body.addView(ui.space(10));
    EditText search = ui.field(ui.t("Search tasks"), false);
    search.setText(taskSearch);
    search.setSingleLine(true);
    search.setImeOptions(android.view.inputmethod.EditorInfo.IME_ACTION_SEARCH);
    search.setOnEditorActionListener((view, action, event) -> {
      taskSearch = search.getText().toString(); lastValue = ""; load(); return true;
    });
    ui.typography(search, 12, ui.text, 400);
    ui.setButtonIcon(search, "search", 14, false);
    body.addView(search, new LinearLayout.LayoutParams(-1, -2));
    body.addView(ui.space(10));
    NativeSelect statusFilter = new NativeSelect(ui, ui.t("Status"), taskStatus,
        new String[] {"", "unfinished", "awaiting_me", "todo", "queued", "running", "review", "blocked", "failed", "done", "canceled"},
        new String[] {ui.t("All statuses"), ui.t("Unfinished"), ui.t("Awaiting my action"), ui.t("Ready"), ui.t("Queued"), ui.t("Working"), ui.t("Awaiting review"), ui.t("Blocked"), ui.t("Failed"), ui.t("Completed"), ui.t("Canceled")},
        false, next -> { taskSearch = search.getText().toString(); taskStatus = next; lastValue = ""; load(); });
    body.addView(statusFilter, new LinearLayout.LayoutParams(-1, -2));
    CheckBox mine = new NativeCheckbox(ui);
    mine.setText(ui.t("Assigned to me"));
    ui.typography(mine, 11, ui.muted, 400);
    mine.setChecked(!taskAssignee.isEmpty());
    mine.setOnCheckedChangeListener((view, checked) -> {
      taskSearch = search.getText().toString(); taskAssignee = checked ? account : ""; lastValue = ""; load();
    });
    body.addView(mine);
    body.addView(ui.space(12));
    LinearLayout listHeading = ui.row();
    listHeading.addView(ui.bold(ui.t("Tasks"), 11), new LinearLayout.LayoutParams(0, -2, 1));
    listHeading.addView(ui.text(String.valueOf(tasks.length()), 10, ui.muted));
    body.addView(listHeading);
    body.addView(ui.space(10));
    for (int i = 0; i < tasks.length(); i++) {
      JSONObject value = tasks.optJSONObject(i);
      if (value == null) continue;
      JSONObject spec = value.optJSONObject("spec");
      if (spec == null) continue;
      taskRow(body, value, spec);
    }
    if (tasks.length() == 0) body.addView(ui.text(ui.t("No tasks yet"), 12, ui.muted));
    morePages(body);
  }

  private void loadTaskProjects() {
    if (!project.isEmpty() || taskProjectsLoaded || taskProjectsLoading) return;
    taskProjectsLoading = true;
    readTaskProjects("", new JSONArray());
  }

  private void readTaskProjects(String after, JSONArray collected) {
    read.read("/api/projects" + (after.isEmpty() ? "" : "?after=" + android.net.Uri.encode(after)), (value, error) -> {
      if (closed) return;
      if (error != null || value == null) { taskProjectsLoading = false; return; }
      JSONArray values = array(value);
      for (int i = 0; i < values.length(); i++) collected.put(values.opt(i));
      String next = value.optString("next_cursor");
      if (!next.isEmpty() && collected.length() < 5001) { readTaskProjects(next, collected); return; }
      taskProjectsLoading = false;
      taskProjectsLoaded = true;
      taskProjects = collected;
      // Reads may finish synchronously, so render only after the current list is built.
      handler.post(() -> { if (!closed && !editing && screen.equals("tasks")) render(); });
    });
  }

  private TextView taskBadge(JSONObject value) {
    String state = value.optString("status");
    int fill = ui.dark ? 0xff2c3542 : 0xffedf1f7;
    int ink = ui.dark ? 0xff9eb9de : 0xff4f6e9b;
    if (state.equals("review") || state.equals("blocked")) {
      fill = ui.dark ? 0xff3d3527 : 0xfffaf2e4;
      ink = ui.dark ? 0xffdfba7a : 0xff986727;
    } else if (state.equals("done")) {
      fill = ui.dark ? 0xff28392d : 0xffedf5ee;
      ink = ui.dark ? 0xff91c99e : 0xff34704b;
    }
    TextView label = ui.text(ui.t(status(value)), 10, ink);
    label.setPadding(ui.dp(6), ui.dp(3), ui.dp(6), ui.dp(3));
    label.setBackground(ui.shape(fill, 5, 0));
    return label;
  }

  private void taskRow(LinearLayout parent, JSONObject value, JSONObject spec) {
    LinearLayout row = ui.padded(10, 12);
    row.setBackground(ui.states(selected.equals(value.optString("id")) ? ui.soft : 0, 6, 0, ui.hover, 0));
    row.setSelected(selected.equals(value.optString("id")));
    TextView title = ui.bold(spec.optString("title"), 12);
    row.addView(title);
    LinearLayout metadata = ui.row();
    metadata.setPadding(0, ui.dp(8), 0, 0);
    metadata.addView(taskBadge(value));
    String id = value.optString("id");
    TextView identifier = ui.text(id.substring(0, Math.min(8, id.length())), 10, ui.muted);
    identifier.setPadding(ui.dp(8), 0, 0, 0);
    metadata.addView(identifier);
    row.addView(metadata);
    JSONObject bots = spec.optJSONObject("stage_bots");
    JSONObject bot = bots == null ? null : bots.optJSONObject(value.optString("execution_kind"));
    String projectLabel = value.optString("project_name", project.isEmpty() ? "" : projectName);
    for (int i = 0; i < taskProjects.length(); i++) {
      JSONObject p = taskProjects.optJSONObject(i);
      if (p.optString("id").equals(value.optString("project_id"))) projectLabel = p.optString("name");
    }
    String metadataLabel = projectLabel + (bot == null ? "" : (projectLabel.isEmpty() ? "" : " · ") + bot.optString("name"));
    if (!metadataLabel.isEmpty()) {
      TextView name = ui.text(metadataLabel, 10, ui.muted);
      name.setPadding(0, ui.dp(8), 0, 0);
      row.addView(name);
    }
    row.setContentDescription(spec.optString("title") + " · " + ui.t(status(value)));
    row.setOnClickListener(view -> {
      selected = value.optString("id");
      selectedProject = value.optString("project_id");
      load();
    });
    ui.focusOnPress(row);
    ui.buttonKeys(row);
    LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2);
    params.bottomMargin = ui.dp(4);
    parent.addView(row, params);
  }

  private void chooseTaskProject() {
    editing = true;
    body.removeAllViews();
    heading("Projects");
    button(
        "Back",
        () -> {
          editing = false;
          render();
        });
    requestAll(
        "/api/projects",
        result -> {
          JSONArray projects = array(result);
          for (int i = 0; i < projects.length(); i++) {
            JSONObject value = projects.optJSONObject(i);
            if (!value.optBoolean("can_create", true)) continue;
            button(
                value.optString("name"),
                () -> newTask("/api/projects/" + android.net.Uri.encode(value.optString("id")), null));
          }
        });
  }

  private String status(JSONObject value) {
    String state = value.optString("status");
    if (state.equals("review")) return "Awaiting review";
    if (state.equals("done")) return "Completed";
    if (state.equals("blocked") || state.equals("failed")) return "Blocked";
    if (state.equals("canceled")) return "Canceled";
    if (value.optString("execution_kind").equals("review")) return "Reviewing";
    if (value.optString("execution_kind").equals("merge")) return "Merging";
    if (state.equals("running")) return "Working";
    if (state.equals("queued")) return "Queued";
    return "Ready";
  }

  private void detail() {
    if (task == null || !task.optString("id").equals(selected)) return;
    JSONObject value = task, spec = value.optJSONObject("spec");
    if (spec == null) return;
    taskHeading.setVisibility(View.VISIBLE);
    LinearLayout titleBar = ui.row();
    titleBar.setPadding(ui.dp(20), ui.dp(14), ui.dp(8), ui.dp(10));
    LinearLayout titles = ui.column();
    String id = value.optString("id");
    TextView identifier = ui.text(id.substring(0, Math.min(8, id.length())), 10, ui.muted);
    identifier.setTextIsSelectable(true);
    titles.addView(identifier);
    TextView title = ui.bold(spec.optString("title"), 15);
    title.setMaxLines(2);
    title.setEllipsize(android.text.TextUtils.TruncateAt.END);
    title.setPadding(0, ui.dp(4), ui.dp(8), 0);
    titles.addView(title);
    titleBar.addView(titles, new LinearLayout.LayoutParams(0, -2, 1));
    titleBar.addView(taskBadge(value));
    titleBar.addView(ui.icon("close", 17, ui.t("Close"), this::back));
    taskHeading.addView(titleBar);
    NativeTabs detailTabs = new NativeTabs(ui, ui.t("Tasks"), NativeTabs.Size.COMPACT);
    String[] names = {"Requirements", "Execution", "Result", "Action history"};
    String[] icons = {"clipboard_list", "play", "file_text", "history"};
    for (int i = 0; i < names.length; i++) {
      String name = names[i];
      Button option = detailTabs.addTab(name, ui.t(name), () -> {
        tab = name; scroll.scrollTo(0, 0); render();
      });
      option.setMinimumWidth(0);
      if (ui.context.getResources().getConfiguration().screenWidthDp > 440)
        ui.setButtonIcon(option, icons[i], 14, false);
    }
    detailTabs.select(tab);
    LinearLayout.LayoutParams tabBounds = new LinearLayout.LayoutParams(-1, -2);
    tabBounds.setMargins(ui.dp(16), 0, ui.dp(16), ui.dp(12));
    taskHeading.addView(detailTabs, tabBounds);
    body.setPadding(ui.dp(22), ui.dp(24), ui.dp(22), ui.dp(32));
    heading(tab);
    if (!value.optString("item_id").isEmpty())
      button(
          "Back to source item",
          () -> {
            pendingSource = value.optString("item_id");
            selected = "";
            screen = "kanban";
            load();
          });
    if (!value.optString("error").isEmpty()) text(value.optString("error"));
    if (tab.equals("Requirements")) {
      markdown(spec.optString("description"));
      heading("Acceptance criteria");
      markdown(spec.optString("acceptance"));
      taskMetadata("Version", String.valueOf(spec.optInt("version")));
      taskMetadata("Target branch", spec.optString("target"));
      taskMetadata("Remote", spec.optString("remote") + " · " + spec.optString("upstream"));
      taskMetadata("Review policy", ui.t(value.optBoolean("human_review") || spec.optString("review_policy").equals("human")
          ? "Human review" : "Agent review") + " · " + value.optInt("review_cycles") + "/" + spec.optInt("max_review_cycles"));
      JSONObject stages = spec.optJSONObject("stage_bots");
      if (stages != null)
        for (Iterator<String> it = stages.keys(); it.hasNext(); ) {
          String stage = it.next();
          JSONObject b = stages.optJSONObject(stage);
          if (b == null) continue;
          LinearLayout summary = ui.row();
          summary.setPadding(0, ui.dp(12), 0, ui.dp(8));
          summary.addView(botAvatar(b), new LinearLayout.LayoutParams(ui.dp(36), ui.dp(36)));
          LinearLayout labels = ui.column();
          String role = stage.equals("review") ? "Review assistant" : stage.equals("merge") ? "Merge assistant" : "Development assistant";
          labels.addView(ui.bold(ui.t(role) + " · " + b.optString("name") + " v" + b.optInt("version"), 12));
          labels.addView(ui.text(b.optString("backend") + " · " + b.optString("model", ui.t("Default")) + " · " + b.optString("permission_mode"), 11, ui.muted));
          LinearLayout.LayoutParams labelBounds = new LinearLayout.LayoutParams(0, -2, 1);
          labelBounds.setMarginStart(ui.dp(10));
          summary.addView(labels, labelBounds);
          body.addView(summary);
        }
    } else if (tab.equals("Execution")) {
      String path = loadPath();
      String run = value.optString("run_id");
      if (executionPanel == null || !path.equals(executionPanel.path) || !run.equals(executionPanel.run))
        executionPanel = new ExecutionPanel(path, run);
      if (!value.optString("phase").isEmpty()) text(value.optString("phase"));
      body.addView(executionPanel.view);
      executionPanel.refresh();
      text(value.optString("workspace"));
      text(ui.t("Baseline") + " " + value.optString("baseline"));
      LinearLayout slot = ui.column();
      body.addView(slot);
      requestAll(
          path + "/runs",
          runs -> {
            for (int i = 0; i < array(runs).length(); i++) {
              JSONObject r = array(runs).optJSONObject(i), b = r.optJSONObject("bot");
              if (b != null) slot.addView(botAvatar(b), new LinearLayout.LayoutParams(ui.dp(36), ui.dp(36)));
              TextView label =
                  ui.text(
                      r.optString("kind")
                          + " · "
                          + (b == null ? "" : b.optString("name"))
                          + " · "
                          + r.optString("status"),
                      13,
                      ui.text);
              slot.addView(label);
              JSONObject effective = r.optJSONObject("execution");
              if (effective != null)
                slot.addView(
                    ui.text(
                        effective.optString("user_id")
                            + " · "
                            + effective.optString("model")
                            + " · "
                            + effective.optString("reasoning_effort")
                            + " · "
                            + (effective.optBoolean("read_only")
                                ? ui.t("Read-only")
                                : effective.optString("permission_mode"))
                            + "\n"
                            + effective.optString("policy_reason"),
                        12,
                        ui.muted));
              if (!r.optString("session_id").isEmpty())
                slot.addView(
                    ui.button(
                        ui.t("Open session"),
                        false,
                        () -> {
                          dismiss();
                          openSession.accept(r.optString("session_id"));
                        }));
            }
          });
    } else if (tab.equals("Action history")) {
      historyActions(0);
    } else {
      JSONObject review = value.optJSONObject("review");
      String result = review == null ? "" : review.optString("summary");
      if (result.isEmpty()) result = value.optString("result");
      markdown(result.isEmpty() ? ui.t("No result yet") : result);
      if (review != null) {
        text(spec.optString("target") + " · " + review.optString("commit") + " · v" + review.optInt("spec_version"));
        evidence(review);
        heading("Checks");
        checks(review.optJSONArray("checks"));
        heading("Fixed diff");
        LinearLayout slot = ui.column();
        body.addView(slot);
        request(
            taskEndpoint() + "/tasks/" + selected + "/diff",
            diff -> {
              String patch = diff.optString("diff");
              TextView code = ui.text(patch.isEmpty() ? ui.t("No changes") : patch, 12, ui.text);
              code.setTypeface(android.graphics.Typeface.MONOSPACE);
              code.setTextIsSelectable(true);
              code.setPadding(ui.dp(12), ui.dp(12), ui.dp(12), ui.dp(12));
              code.setBackground(ui.shape(ui.sidebar, 6, ui.line));
              slot.addView(code);
            });
      }
      JSONObject merge = value.optJSONObject("merge");
      if (merge != null) {
        checks(merge.optJSONArray("checks"));
        button("Integration diff", () -> showDiff("?kind=integration"));
        text(
            ui.t("Integration candidate")
                + " "
                + merge.optString("candidate_sha")
                + " · "
                + merge.optBoolean("landed"));
      }
      button("Review history", this::reviewHistory);
    }
    JSONArray available = value.optJSONArray("available_actions");
    if (available == null || available.length() == 0) return;
    String panelKey = taskIdentity(value) + available;
    if (taskActionPanel == null || !taskActionPanel.key.equals(panelKey)) {
      taskActionPanel = new TaskActionPanel(value, panelKey);
      taskActionScroll.removeAllViews();
      taskActionScroll.addView(taskActionPanel.view);
      taskActionScroll.scrollTo(0, 0);
    }
    taskActionPanel.value = value;
    taskActionPanel.updateEnabled();
    taskActionScroll.setVisibility(View.VISIBLE);
  }

  private void taskMetadata(String label, String value) {
    LinearLayout row = ui.row();
    row.setPadding(0, ui.dp(6), 0, ui.dp(6));
    row.addView(ui.text(ui.t(label), 11, ui.muted), new LinearLayout.LayoutParams(ui.dp(100), -2));
    TextView text = ui.text(value, 12, ui.text);
    text.setTextIsSelectable(true);
    row.addView(text, new LinearLayout.LayoutParams(0, -2, 1));
    body.addView(row);
  }

  private String taskIdentity(JSONObject value) {
    return "/api/projects/" + android.net.Uri.encode(value.optString("project_id")) + "/tasks/" + value.optString("id");
  }

  private static final class ReviewDraft {
    String feedback = "";
    boolean pause;
  }

  private final class TaskActionPanel {
    final String key;
    JSONObject value;
    final LinearLayout view = ui.column();
    final Map<String, Button> buttons = new LinkedHashMap<>();
    final ReviewDraft draft;
    EditText feedback;
    CheckBox pause;
    NativeUi.IconButton more;

    TaskActionPanel(JSONObject task, String key) {
      this.value = task;
      this.key = key;
      draft = reviewDrafts.computeIfAbsent(taskIdentity(task), ignored -> new ReviewDraft());
      view.addView(ui.divider());
      LinearLayout content = ui.padded(22, 14);
      view.addView(content);
      JSONArray available = task.optJSONArray("available_actions");
      if (available.toString().contains("\"request_changes\"")) {
        content.addView(ui.text(ui.t("Review feedback"), 11, ui.muted));
        content.addView(ui.space(6));
        feedback = ui.field(ui.t("Describe the changes needed"), false);
        feedback.setContentDescription(ui.t("Review feedback"));
        feedback.setSingleLine(false);
        feedback.setInputType(android.text.InputType.TYPE_CLASS_TEXT | android.text.InputType.TYPE_TEXT_FLAG_CAP_SENTENCES | android.text.InputType.TYPE_TEXT_FLAG_MULTI_LINE);
        feedback.setMinLines(2);
        feedback.setMaxLines(4);
        feedback.setGravity(Gravity.TOP);
        ui.typography(feedback, 12, ui.text, 400);
        feedback.setText(draft.feedback);
        feedback.addTextChangedListener(new android.text.TextWatcher() {
          @Override public void beforeTextChanged(CharSequence s, int start, int count, int after) {}
          @Override public void onTextChanged(CharSequence s, int start, int before, int count) {
            draft.feedback = s.toString(); updateEnabled();
          }
          @Override public void afterTextChanged(android.text.Editable s) {}
        });
        content.addView(feedback, new LinearLayout.LayoutParams(-1, -2));
        pause = new NativeCheckbox(ui);
        pause.setText(ui.t("Pause after requesting changes"));
        ui.typography(pause, 11, ui.muted, 400);
        pause.setChecked(draft.pause);
        pause.setOnCheckedChangeListener((button, checked) -> draft.pause = checked);
        content.addView(pause);
        content.addView(ui.space(6));
      }
      TaskButtons actions = new TaskButtons();
      content.addView(actions, new LinearLayout.LayoutParams(-1, -2));
      List<String> secondary = new ArrayList<>();
      for (int i = 0; i < available.length(); i++) {
        String action = available.optString(i);
        if (secondaryTaskAction(action)) { secondary.add(action); continue; }
        Button button = ui.button(ui.t(actionLabel(action)), action.equals("approve_and_merge") || action.equals("confirm"), () -> {
          if (action.equals("request_changes")) {
            if (!draft.feedback.trim().isEmpty()) action(value, action, object("feedback", draft.feedback, "pause", draft.pause));
          } else commandForm(value, action);
        });
        buttons.put(action, button);
        actions.addView(button, new ViewGroup.LayoutParams(-2, -2));
      }
      if (!secondary.isEmpty()) {
        more = ui.icon("more", 17, ui.t("More"), () -> {});
        more.setOnClickListener(anchor -> {
          NativePopover menu = NativePopover.actions(ui);
          for (String action : secondary)
            menu.actionOption(ui.t(actionLabel(action)), action.equals("cancel") ? "stop" : "settings", action.equals("cancel"), !busy, () -> commandForm(value, action));
          menu.showActions(more);
        });
        actions.addView(more, new ViewGroup.LayoutParams(ui.dp(32), ui.dp(32)));
      }
      updateEnabled();
    }

    void updateEnabled() {
      for (Map.Entry<String, Button> entry : buttons.entrySet())
        entry.getValue().setEnabled(!busy && (!entry.getKey().equals("request_changes") || !draft.feedback.trim().isEmpty()));
      if (feedback != null) feedback.setEnabled(!busy);
      if (pause != null) pause.setEnabled(!busy);
      if (more != null) { more.setEnabled(!busy); more.setAlpha(busy ? .45f : 1); }
    }
  }

  /** Primary actions wrap at the available width, just like the Web footer. */
  private final class TaskButtons extends ViewGroup {
    TaskButtons() { super(ui.context); }
    @Override protected void onMeasure(int widthSpec, int heightSpec) {
      int width = MeasureSpec.getSize(widthSpec), x = 0, y = 0, line = 0, gap = ui.dp(6);
      for (int i = 0; i < getChildCount(); i++) {
        View child = getChildAt(i);
        measureChild(child, MeasureSpec.makeMeasureSpec(width, MeasureSpec.AT_MOST), heightSpec);
        int w = child.getMeasuredWidth(), h = child.getMeasuredHeight();
        if (x > 0 && x + w > width) { x = 0; y += line + gap; line = 0; }
        x += w + gap; line = Math.max(line, h);
      }
      setMeasuredDimension(width, resolveSize(y + line, heightSpec));
    }
    @Override protected void onLayout(boolean changed, int left, int top, int right, int bottom) {
      int width = right - left, x = 0, y = 0, line = 0, gap = ui.dp(6);
      boolean rtl = getLayoutDirection() == View.LAYOUT_DIRECTION_RTL;
      for (int i = 0; i < getChildCount(); i++) {
        View child = getChildAt(i);
        int w = child.getMeasuredWidth(), h = child.getMeasuredHeight();
        if (x > 0 && x + w > width) { x = 0; y += line + gap; line = 0; }
        child.layout(rtl ? width - x - w : x, y, rtl ? width - x : x + w, y + h);
        x += w + gap; line = Math.max(line, h);
      }
    }
  }

  private boolean secondaryTaskAction(String action) {
    return List.of("revise", "sync_source", "accept_source", "change_bot", "cancel").contains(action);
  }

  private final class ExecutionPanel {
    final String path, run;
    final LinearLayout view = ui.column(), prompt = ui.column();
    final TextView status = ui.text("", 12, ui.muted);
    final Button sessionButton = ui.button(ui.t("Open session"), false, this::open);
    String session = "", turn = "", approvalKey = "", readError = "", decisionError = "";
    JSONObject approval;
    NativeApprovalForm form;
    NativeApprovalActions actions;
    boolean canControl, reading;
    int generation;

    ExecutionPanel(String path, String run) {
      this.path = path;
      this.run = run;
      status.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
      status.setVisibility(View.GONE);
      sessionButton.setVisibility(View.GONE);
      view.addView(prompt);
      view.addView(status);
      view.addView(sessionButton);
    }

    boolean current() {
      return !closed && !editing && executionPanel == this && tab.equals("Execution")
          && path.equals(loadPath()) && view.getParent() == body;
    }

    void refresh() { refresh(false); }

    void refresh(boolean force) {
      if (!current() || (reading && !force)) return;
      reading = true;
      int token = ++generation;
      read.read(path + "/execution?tool_details=lazy", (value, error) -> {
        if (token != generation) return;
        reading = false;
        if (!current()) return;
        readError = error == null ? "" : errorMessage(error);
        if (error == null) bind(value.optJSONObject("session"));
        updateControls();
      });
    }

    void bind(JSONObject chat) {
      String chatID = chat == null ? "" : chat.optString("id");
      JSONObject active = null;
      JSONArray turns = chat == null ? null : chat.optJSONArray("turns");
      if (turns != null)
        for (int i = turns.length() - 1; i >= 0; i--) {
          JSONObject candidate = turns.optJSONObject(i);
          if (candidate != null && candidate.optString("status").equals("running")) {
            active = candidate;
            break;
          }
        }
      String turnID = active == null ? "" : active.optString("id");
      JSONObject pending = active == null ? null : active.optJSONObject("pending_approval");
      String id = pending == null ? "" : pending.optString("id");
      String key = id.isEmpty() || turnID.isEmpty() || chatID.isEmpty() ? "" :
          new JSONArray().put(chatID).put(turnID).put(id).toString();
      boolean writable = chat != null && Boolean.TRUE.equals(chat.opt("can_control"));
      boolean changed = !approvalKey.equals(key) || canControl != writable;
      if (!approvalKey.equals(key)) decisionError = "";
      session = chatID;
      turn = turnID;
      approval = pending;
      approvalKey = key;
      canControl = writable;
      sessionButton.setVisibility(session.isEmpty() ? View.GONE : View.VISIBLE);
      if (!changed) return;
      prompt.removeAllViews();
      form = null;
      actions = null;
      if (key.isEmpty()) return;
      if (canControl) showApproval(pending, key);
      else prompt.addView(ui.text(ui.t("Read-only"), 12, ui.muted));
    }

    void showApproval(JSONObject request, String key) {
      LinearLayout card = ui.padded(18, 18);
      card.setBackground(ui.shape(ui.soft, 13, ui.borderStrong));
      LinearLayout heading = ui.row();
      ImageView icon = ui.decorativeIcon("shield-question", 18);
      icon.setImageTintList(android.content.res.ColorStateList.valueOf(ui.primary));
      heading.addView(icon, new LinearLayout.LayoutParams(ui.dp(18), ui.dp(18)));
      TextView title = ui.bold(ui.t(request.optString("kind").equals("input")
          ? "Your input is needed" : "Approval required"), 12);
      title.setTextColor(ui.primary);
      LinearLayout.LayoutParams margin = new LinearLayout.LayoutParams(-2, -2);
      margin.setMarginStart(ui.dp(8));
      heading.addView(title, margin);
      card.addView(heading);
      card.addView(ui.space(12));
      card.addView(ui.text(ui.t(request.optString("title")), 12, ui.text));
      for (String field : List.of("reason", "detail")) {
        String text = request.optString(field);
        if (text.isEmpty()) continue;
        TextView label = ui.text(text, 12, ui.text);
        if (field.equals("detail")) {
          label.setTypeface(android.graphics.Typeface.MONOSPACE);
          label.setTextIsSelectable(true);
          label.setPadding(ui.dp(12), ui.dp(12), ui.dp(12), ui.dp(12));
          label.setBackground(ui.shape(ui.elevated, 7, 0));
        }
        card.addView(ui.space(8));
        card.addView(label);
      }
      String url = request.optString("url");
      if (OriginPolicy.isExternalWebURL(url)) {
        card.addView(ui.button(ui.t("Open authorization page"), false, () -> {
          if (current() && canControl && key.equals(approvalKey)) openExternal.accept(url);
        }));
        card.addView(ui.text(ui.t("Complete authorization on the linked page, then confirm here."), 11, ui.muted));
      }
      if (!request.optString("unavailable").isEmpty())
        card.addView(ui.text(ui.t(request.optString("unavailable")), 12, ui.muted));
      form = new NativeApprovalForm(ui, request);
      card.addView(form);
      JSONArray decisions = request.optJSONArray("decisions");
      if (decisions == null || decisions.length() == 0)
        card.addView(ui.text(ui.t("Approval applies only to this request. No permanent rules are saved."), 10, ui.muted));
      TextView detail = ui.text("", 11, ui.muted);
      detail.setTextIsSelectable(true);
      card.addView(detail);
      actions = new NativeApprovalActions(ui, request, detail, choice -> submit(key, choice));
      card.addView(ui.space(12));
      card.addView(actions);
      prompt.addView(card, new LinearLayout.LayoutParams(-1, -2));
    }

    boolean canSubmit() {
      return canControl && readError.isEmpty() && sendingApproval.isEmpty()
          && !approvalKey.isEmpty() && !approvalKey.equals(resolvedApproval);
    }

    void updateControls() {
      boolean enabled = canSubmit();
      if (form != null && form.isEnabled() != enabled) form.setEnabled(enabled);
      if (actions != null && actions.isEnabled() != enabled) actions.setEnabled(enabled);
      String message = !decisionError.isEmpty() ? decisionError : readError;
      if (message.isEmpty() && !approvalKey.isEmpty()) {
        if (approvalKey.equals(sendingApproval)) message = ui.t("Saving…");
        else if (approvalKey.equals(resolvedApproval)) message = ui.t("Decision sent");
      }
      status.setText(message);
      status.setVisibility(message.isEmpty() ? View.GONE : View.VISIBLE);
    }

    void submit(String key, JSONObject choice) {
      if (!current() || !key.equals(approvalKey) || !canSubmit() || form == null || approval == null) return;
      boolean allow = NativeApprovalActions.contentRequired(choice);
      if (allow && !approval.optString("unavailable").isEmpty()) return;
      JSONObject input;
      try {
        input = object("id", approval.optString("id"), "turn_id", turn, "allow", allow,
            "decision", choice.optString("id"), "content", allow ? form.content() : null,
            "feedback", form.feedback());
      } catch (IllegalArgumentException invalid) {
        decisionError = errorMessage(invalid);
        updateControls();
        return;
      }
      sendingApproval = key;
      decisionError = "";
      updateControls();
      write.write("/api/chats/" + android.net.Uri.encode(session) + "/approvals", input, (value, error) -> {
        sendingApproval = "";
        if (error == null) resolvedApproval = key;
        ExecutionPanel panel = executionPanel;
        if (panel == null || !panel.current()) return;
        if (key.equals(panel.approvalKey) && error != null) panel.decisionError = errorMessage(error);
        panel.updateControls();
        if (path.equals(panel.path)) panel.refresh(true);
      });
    }

    void open() {
      if (!current() || session.isEmpty()) return;
      String id = session;
      dismiss();
      openSession.accept(id);
    }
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

  private void showDiff(String query) {
    request(
        taskEndpoint() + "/tasks/" + selected + "/diff" + query,
        diff ->
            new android.app.AlertDialog.Builder(ui.context)
                .setTitle(ui.t("Fixed diff"))
                .setMessage(diff.optString("diff"))
                .setPositiveButton(ui.t("Close"), null)
                .show());
  }

  private String actionLabel(String action) {
    switch (action) {
      case "authorize_automation":
        return "Authorize review, revision loop and merge on approval";
      case "approve_and_merge":
        return "Approve and merge";
      case "request_changes":
        return "Request changes and continue";
      case "continue":
        return "Continue";
      case "reopen":
        return "Reopen";
      case "cancel":
        return "Stop";
      case "confirm":
        return "Confirm complete";
      case "take_over_review":
        return "Take over review";
      case "sync_source":
        return "Synchronize source";
      case "accept_source":
        return "Accept source version";
      case "change_bot":
        return "Change Bot";
      case "revise":
        return "Revise requirements";
      default:
        return action;
    }
  }

  private void checks(JSONArray checks) {
    if (checks == null) return;
    for (int i = 0; i < checks.length(); i++) {
      JSONObject c = checks.optJSONObject(i);
      text(
          (c.optBoolean("passed") ? "✓ " : "× ")
              + c.optString("id")
              + "\n"
              + c.optString("output"));
    }
  }

  private void historyActions(long after) {
    request(
        taskEndpoint() + "/tasks/" + selected + "/actions?after=" + after,
        result -> {
          JSONArray values = array(result);
          for (int i = 0; i < values.length(); i++) {
            JSONObject a = values.optJSONObject(i);
            button(
                a.optString("kind") + " · " + new java.util.Date(a.optLong("created_at")),
                () -> showAction(a));
          }
          if (!result.optString("next_cursor").isEmpty() && values.length() > 0)
            button(
                "Show more",
                () ->
                    historyActions(values.optJSONObject(values.length() - 1).optLong("sequence")));
        });
  }

  private void locateAction(String id) {
    request(
        taskEndpoint() + "/tasks/" + selected + "/actions/" + android.net.Uri.encode(id),
        this::showAction);
  }

  private void showAction(JSONObject action) {
    editing = true;
    body.removeAllViews();
    heading(action.optString("kind"));
    text(action.optString("id"));
    text(ui.t("Actor") + " · " + action.optString("actor_id"));
    text(ui.t("Version") + " · " + action.optInt("spec_version"));
    button(
        "Back",
        () -> {
          editing = false;
          tab = "Action history";
          render();
        });
    String trigger = action.optString("caused_by_action_id");
    if (!trigger.isEmpty())
      button(ui.t("Triggered by") + " · " + trigger, () -> locateAction(trigger));
    JSONArray links = action.optJSONArray("links");
    if (links != null)
      for (int i = 0; i < links.length(); i++) {
        JSONObject link = links.optJSONObject(i);
        if (link == null) continue;
        String id = link.optString("action_id");
        button(link.optString("kind") + " · " + id, () -> locateAction(id));
      }
    if (!action.optString("review_id").isEmpty())
      button(
          "Fixed diff",
          () -> showDiff("?review=" + android.net.Uri.encode(action.optString("review_id"))));
    String runID = action.optString("run_id");
    if (!runID.isEmpty())
      requestAll(
          taskEndpoint() + "/tasks/" + selected + "/runs",
          result -> {
            JSONArray runs = array(result);
            for (int i = 0; i < runs.length(); i++) {
              JSONObject run = runs.optJSONObject(i);
              if (!runID.equals(run.optString("id"))) continue;
              text(run.optString("kind") + " · " + runID + " · " + run.optString("turn_id"));
              if (!run.optString("session_id").isEmpty())
                button(
                    "Open session",
                    () -> {
                      dismiss();
                      openSession.accept(run.optString("session_id"));
                    });
            }
          });
    text(action.optString("commit"));
    if (action.has("data") && !action.isNull("data")) text(action.optString("data"));
  }

  private void reviewHistory() {
    editing = true;
    body.removeAllViews();
    heading("Review history");
    button(
        "Back",
        () -> {
          editing = false;
          render();
        });
    request(
        taskEndpoint() + "/tasks/" + selected + "/history",
        history -> {
          JSONArray reviews = history.optJSONArray("reviews"),
              decisions = history.optJSONArray("decisions");
          if (reviews != null)
            for (int i = 0; i < reviews.length(); i++) {
              JSONObject review = reviews.optJSONObject(i);
              text(
                  "v"
                      + review.optInt("spec_version")
                      + " · "
                      + review.optString("commit")
                      + "\n"
                      + review.optString("summary"));
              checks(review.optJSONArray("checks"));
              evidence(review);
              if (decisions != null)
                for (int j = 0; j < decisions.length(); j++) {
                  JSONObject d = decisions.optJSONObject(j);
                  if (d.optString("review_id").equals(review.optString("id"))) {
                    text(
                        d.optString("kind")
                            + " · "
                            + d.optString("actor_id")
                            + "\n"
                            + d.optString("feedback"));
                    evidence(d);
                  }
                }
              button(
                  "Fixed diff",
                  () ->
                      request(
                          taskEndpoint()
                              + "/tasks/"
                              + selected
                              + "/diff?review="
                              + review.optString("id"),
                          diff ->
                              new android.app.AlertDialog.Builder(ui.context)
                                  .setTitle(ui.t("Fixed diff"))
                                  .setMessage(diff.optString("diff"))
                                  .setPositiveButton(ui.t("Close"), null)
                                  .show()));
            }
        });
  }

  private void commandForm(JSONObject value, String action) {
    if (Arrays.asList(
            "continue",
            "reopen",
            "cancel",
            "confirm",
            "take_over_review",
            "approve_and_merge",
            "authorize_automation")
        .contains(action)) {
      action(value, action, object());
      return;
    }
    editing = true;
    body.removeAllViews();
    heading(actionLabel(action));
    button(
        "Back",
        () -> {
          editing = false;
          render();
        });
    if (action.equals("revise")) {
      JSONObject spec = value.optJSONObject("spec");
      EditText title = field("Title", spec.optString("title"), false),
          description = field("Description", spec.optString("description"), true),
          acceptance = field("Acceptance criteria", spec.optString("acceptance"), true);
      NativeSelect target = choices("Target branch", List.of(NativeTaskBranches.name(spec.optString("target"))), List.of(spec.optString("target")), spec.optString("target"));
      request(taskEndpoint() + "/task-repository?remote=" + android.net.Uri.encode(spec.optString("remote")),
          info -> NativeTaskRepository.options(ui, target, info.optJSONArray("branches"), false));
      EditText cycles =
              field(
                  "Review cycle limit", String.valueOf(spec.optInt("max_review_cycles", 3)), false);
      cycles.setInputType(android.text.InputType.TYPE_CLASS_NUMBER);
      NativeSelect
          policy =
              choices(
                  "Review policy",
                  List.of(ui.t("Human review"), ui.t("Agent review")),
                  List.of("human", "agent"),
                  spec.optString("review_policy", "human")),
          completion =
              choices(
                  "Completion",
                  List.of(ui.t("Human confirmation"), ui.t("After required checks pass")),
                  List.of("manual", "auto"),
                  spec.optString("completion", "manual"));
      button(
          "Save",
          () ->
              action(
                  value,
                  action,
                  object(
                      "title",
                      title.getText().toString(),
                      "description",
                      description.getText().toString(),
                      "acceptance",
                      acceptance.getText().toString(),
                      "target",
                      choice(target),
                      "max_review_cycles",
                      parseBudget(cycles),
                      "review_policy",
                      choice(policy),
                      "completion",
                      choice(completion))));
      return;
    }
    if (action.equals("change_bot")) {
      requestAll(
          taskEndpoint() + "/bots",
          result -> {
            List<String> ids = new ArrayList<>(), names = new ArrayList<>();
            JSONArray all = array(result);
            for (int i = 0; i < all.length(); i++) {
              JSONObject b = all.optJSONObject(i);
              if (!b.optBoolean("disabled") && !b.optBoolean("archived")) {
                ids.add(b.optString("id"));
                names.add(b.optString("name") + " v" + b.optInt("version"));
              }
            }
            if (ids.isEmpty()) {
              text(ui.t("No assistants yet"));
              return;
            }
            JSONObject stages = value.optJSONObject("spec").optJSONObject("stage_bots");
            List<String> roles = new ArrayList<>();
            for (Iterator<String> it = stages.keys(); it.hasNext(); ) roles.add(it.next());
            NativeSelect stage = choices("Stage", roles, roles, roles.get(0)),
                bot = choices("Assistants", names, ids, ids.get(0));
            EditText reason = field("Reason", "", true);
            button(
                "Save",
                () ->
                    action(
                        value,
                        action,
                        object(
                            "stage",
                            choice(stage),
                            "bot",
                            object("id", choice(bot)),
                            "feedback",
                            reason.getText().toString())));
          });
      return;
    }
    EditText reason = field("Reason", "", true);
      request(
          "/api/project-plugins/"
              + value.optString("project_id")
              + "/kanban?item="
              + android.net.Uri.encode(value.optString("item_id")),
          result -> {
            JSONArray items = result.optJSONArray("items");
            JSONObject source = null;
            if (items != null)
              for (int i = 0; i < items.length(); i++)
                if (items.optJSONObject(i).optString("id").equals(value.optString("item_id")))
                  source = items.optJSONObject(i);
            if (source == null) {
              text(ui.t("Unavailable"));
              return;
            }
            final int version = source.optInt("content_version");
            text(source.optString("title") + " · v" + version);
            button(
                "Save",
                () ->
                    action(
                        value,
                        action,
                        object(
                            "feedback", reason.getText().toString(), "source_version", version)));
          });
  }

  private void newTask(JSONObject source) {
    newTask(taskEndpoint(), source);
  }

  private void newTask(String path, JSONObject source) {
    editing = true;
    epoch++;
    toolbar.setVisibility(View.GONE);
    body.removeAllViews();
    scroll.scrollTo(0, 0);
    notice.setVisibility(View.VISIBLE);
    notice.setText(ui.t("Loading…"));
    heading("New task");
    request(path + "/task-config", config -> {
      notice.setText("");
      notice.setVisibility(View.GONE);
      taskDraft(path, source);
    });
  }

  private void taskDraft(String path, JSONObject source) {
    EditText title = field("Title", source == null ? "" : source.optString("title"), false),
        description =
            field("Description", source == null ? "" : source.optString("description"), true),
        acceptance =
            field(
                "Acceptance criteria", source == null ? "" : source.optString("acceptance"), true);
    requestAll(
        path + "/bots",
        result -> {
          JSONArray all = array(result);
          NativeSelect
              delivery =
                  choices(
                      "Delivery",
                      Arrays.asList(ui.t("Merge into branch"), ui.t("Worktree output")),
                      Arrays.asList("merge_branch", "worktree_output"),
                      "merge_branch"),
              review =
                  choices(
                      "Review policy",
                      Arrays.asList(ui.t("Human review"), ui.t("Agent review")),
                      Arrays.asList("human", "agent"),
                      "human");
          NativeSelect work = botChoices("Development Bot", all, "work"),
              reviewer = botChoices("Review Bot", all, "review"),
              merge = botChoices("Merge Bot", all, "merge");
          NativeSelect completion =
              choices(
                  "Completion",
                  List.of(ui.t("Human confirmation"), ui.t("After required checks pass")),
                  List.of("manual", "auto"),
                  "manual");
          CheckBox execute = new NativeCheckbox(ui);
          execute.setText(ui.t("Create and execute"));
          execute.setChecked(true);
          body.addView(execute);
          CheckBox auto = new NativeCheckbox(ui);
          auto.setText(ui.t("Authorize automatic merge after agent approval"));
          body.addView(auto);
          String requestID = java.util.UUID.randomUUID().toString();
          button(
              "Create and execute",
              () -> {
                JSONObject stages = object();
                for (Map.Entry<String, NativeSelect> entry :
                    Map.of("work", work, "review", reviewer, "merge", merge).entrySet())
                  if (!choice(entry.getValue()).isEmpty())
                    try {
                      int version = 0;
                      for (int i = 0; i < all.length(); i++) {
                        JSONObject selected = all.optJSONObject(i);
                        if (selected.optString("id").equals(choice(entry.getValue())))
                          version = selected.optInt("version");
                      }
                      stages.put(
                          entry.getKey(),
                          object("id", choice(entry.getValue()), "version", version));
                    } catch (JSONException ignored) {
                    }
                JSONObject input =
                    object(
                        "request_id",
                        requestID,
                        "title",
                        title.getText().toString(),
                        "description",
                        description.getText().toString(),
                        "acceptance",
                        acceptance.getText().toString(),
                        "delivery",
                        choice(delivery),
                        "completion",
                        choice(completion),
                        "review_policy",
                        choice(review),
                        "stage_bots",
                        stages,
                        "execute",
                        execute.isChecked(),
                        "auto_merge",
                        auto.isChecked());
                if (source != null)
                  try {
                    input.put("item_id", source.optString("id"));
                    input.put("source_version", source.optInt("content_version"));
                  } catch (JSONException ignored) {
                  }
                String resolve =
                    path
                        + "/bots/resolve?delivery="
                        + choice(delivery)
                        + "&review_policy="
                        + choice(review)
                        + "&completion="
                        + choice(completion)
                        + "&auto_merge="
                        + auto.isChecked()
                        + "&work="
                        + android.net.Uri.encode(choice(work))
                        + "&review="
                        + android.net.Uri.encode(choice(reviewer))
                        + "&merge="
                        + android.net.Uri.encode(choice(merge));
                request(
                    resolve,
                    resolution -> {
                      JSONObject resolved = resolution.optJSONObject("stage_bots"),
                          effective = resolution.optJSONObject("effective_permissions");
                      if (resolved == null) {
                        notice.setVisibility(View.VISIBLE);
                        notice.setText(ui.t("Unavailable"));
                        return;
                      }
                      StringBuilder preview = new StringBuilder(resolution.optString("target"));
                      JSONObject frozen = object();
                      for (Iterator<String> it = resolved.keys(); it.hasNext(); ) {
                        String role = it.next();
                        JSONObject bot = resolved.optJSONObject(role);
                        preview
                            .append("\n\n")
                            .append(role)
                            .append(" · ")
                            .append(bot.optString("name"))
                            .append(" v")
                            .append(bot.optInt("version"))
                            .append("\n")
                            .append(bot.optString("backend"))
                            .append(" · ")
                            .append(bot.optString("model"))
                            .append(" · ")
                            .append(
                                effective == null
                                    ? bot.optString("permission_mode")
                                    : effective.optString(role));
                        try {
                          frozen.put(
                              role,
                              object("id", bot.optString("id"), "version", bot.optInt("version")));
                        } catch (JSONException ignored) {
                        }
                      }
                      new android.app.AlertDialog.Builder(ui.context)
                          .setTitle(ui.t("Preview"))
                          .setMessage(preview.toString())
                          .setNegativeButton(ui.t("Cancel"), null)
                          .setPositiveButton(
                              ui.t(execute.isChecked() ? "Create and execute" : "Create"),
                              (dialog, which) -> {
                                try {
                                  input.put("stage_bots", frozen);
                                  input.put("config_version", resolution.optInt("config_version"));
                                } catch (JSONException ignored) {
                                }
                                save(path + "/tasks", input, created -> {
                                  selected = created.optString("id");
                                  selectedProject = created.optString("project_id");
                                  lastValue = "";
                                  load();
                                });
                              })
                          .show();
                    });
              });
        });
  }

  private int parseBudget(EditText field) {
    try {
      return Integer.parseInt(field.getText().toString());
    } catch (NumberFormatException error) {
      return 0;
    }
  }

  private NativeSelect botChoices(String label, JSONArray library, String role) {
    List<String> ids = new ArrayList<>(List.of("")),
        names = new ArrayList<>(List.of(ui.t("Default")));
    for (int i = 0; i < library.length(); i++) {
      JSONObject bot = library.optJSONObject(i);
      if (bot.optBoolean("disabled")
          || bot.optBoolean("archived")
          || !contains(bot.optJSONArray("roles"), role)
          || role.equals("review") && !bot.optString("backend").equals("codex")) continue;
      ids.add(bot.optString("id"));
      names.add(
          bot.optString("name")
              + " · "
              + bot.optString("backend")
              + " · "
              + bot.optString("model")
              + " · v"
              + bot.optInt("version"));
    }
    return choices(label, names, ids, "");
  }

  private void planning() {
    if (board == null) return;
    boolean edit = board.optBoolean("can_edit");
    List<JSONObject> ordered = planningItems();
    LinearLayout actions = ui.row();
    actions.setPadding(0, ui.dp(16), 0, ui.dp(12));
    String name = savedView == null ? ui.t("All items") : savedView.optString("name");
    JSONArray collections = board.optJSONArray("collections");
    if (savedView == null && collections != null)
      for (int i = 0; i < collections.length(); i++) {
        JSONObject value = collections.optJSONObject(i);
        if (value.optString("id").equals(collection)) name = value.optString("name");
      }
    FrameLayout contextSlot = new FrameLayout(ui.context);
    LinearLayout context = ui.row();
    TextView contextName = ui.bold(name, 15);
    contextName.setSingleLine(true);
    contextName.setEllipsize(android.text.TextUtils.TruncateAt.END);
    context.addView(contextName, new LinearLayout.LayoutParams(-2, -2, 1));
    TextView count = ui.text(String.valueOf(ordered.size()), 11, ui.muted);
    count.setPadding(ui.dp(10), 0, ui.dp(8), 0);
    context.addView(count);
    if (!edit) {
      TextView readOnly = ui.text(ui.t("Read-only"), 12, ui.muted);
      readOnly.setPadding(0, 0, ui.dp(8), 0);
      context.addView(readOnly);
    }
    contextSlot.addView(context, new FrameLayout.LayoutParams(-2, -2, Gravity.START | Gravity.CENTER_VERTICAL));
    actions.addView(contextSlot, new LinearLayout.LayoutParams(0, -2, 1));
    Button add = ui.button(ui.t("Add item"), true, () -> itemForm(newPlanningItem("status", "draft")));
    ui.setButtonIcon(add, "plus", 15, false);
    add.setContentDescription(ui.t("Add item"));
    add.setEnabled(edit);
    actions.addView(add);
    NativeUi.IconButton more = ui.icon("more", 17, ui.t("More"), () -> {});
    more.setOnClickListener(view -> planningActions(more));
    actions.addView(more);
    body.addView(actions);
    planningFilterBar();
    if (collections != null)
      for (int i = 0; i < collections.length(); i++) {
        JSONObject value = collections.optJSONObject(i);
        if (value.optString("id").equals(collection) && !value.optString("description").isEmpty()) {
          ScrollView description = new ScrollView(ui.context);
          description.addView(NativeMarkdown.view(ui, value.optString("description"), false, openExternal));
          body.addView(description, new LinearLayout.LayoutParams(-1, ui.dp(100)));
        }
      }
    morePages();
    List<String> groups = new ArrayList<>();
    if (groupBy.equals("status")) {
      groups.addAll(List.of("draft", "ready", "running", "review", "done"));
      if (ordered.stream().anyMatch(item -> item.optString("status").equals("canceled")))
        groups.add("canceled");
    }
    else
      for (JSONObject item : ordered)
        if (!groups.contains(item.optString(groupBy))) groups.add(item.optString(groupBy));
    if (!groupBy.equals("status")) Collections.sort(groups);
    Map<String, List<JSONObject>> grouped = new LinkedHashMap<>();
    for (String state : groups) grouped.put(state, new ArrayList<>());
    for (JSONObject item : ordered) {
      List<JSONObject> group = grouped.get(item.optString(groupBy));
      if (group != null) group.add(item);
    }
    if (boardView.equals("kanban")) {
      NativeKanbanPager pager = new NativeKanbanPager(ui, groups, kanbanGroup, state -> {
        LinearLayout column = ui.padded(10, 10);
        column.setBackground(ui.shape(ui.sidebar, 8, ui.line));
        LinearLayout header = ui.row();
        String label = groupBy.equals("status") ? ui.t(planningStatus(state))
            : groupBy.equals("assignee") ? assigneeName(state) : state;
        TextView heading = groupBy.equals("status") ? planningBadge(state) : ui.text(label, 12, ui.text);
        FrameLayout headingCell = new FrameLayout(ui.context);
        headingCell.addView(heading, new FrameLayout.LayoutParams(-2, -2, Gravity.CENTER_VERTICAL));
        header.addView(headingCell, new LinearLayout.LayoutParams(0, -2, 1));
        LinearLayout.LayoutParams countBounds = new LinearLayout.LayoutParams(-2, -2);
        countBounds.setMarginStart(ui.dp(8));
        header.addView(ui.text(String.valueOf(grouped.get(state).size()), 11, ui.muted), countBounds);
        header.setMinimumHeight(ui.dp(24));
        if (!groupBy.equals("status") || state.equals("draft") || state.equals("ready")) {
          NativeUi.IconButton addItem = ui.icon("plus", 16, ui.t("Add item"), () -> itemForm(newPlanningItem(groupBy, state)));
          addItem.setEnabled(edit);
          header.addView(addItem);
        }
        LinearLayout.LayoutParams headerBounds = new LinearLayout.LayoutParams(-1, -2);
        headerBounds.setMargins(ui.dp(4), ui.dp(2), ui.dp(4), ui.dp(14));
        column.addView(header, headerBounds);
        ScrollView cards = new ScrollView(ui.context);
        LinearLayout content = ui.column();
        for (JSONObject item : grouped.get(state)) planningCard(content, item);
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
    JSONArray values = board.optJSONArray("items");
    if (values != null) for (int i = 0; i < values.length(); i++) {
      JSONObject item = values.optJSONObject(i);
      if (item == null || item.optBoolean("archived")
          || !(item.optString("title") + item.optString("description")).toLowerCase(Locale.ROOT).contains(query.toLowerCase(Locale.ROOT))
          || !assignee.isEmpty() && !item.optString("assignee").equals(assignee)
          || !priority.isEmpty() && !item.optString("priority").equals(priority)
          || !collection.isEmpty() && !matchesCollection(item.optJSONArray("collections"), collection)) continue;
      items.add(item);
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
    filters.addView(ui.icon("settings", 16, ui.t("Filters"), this::planningFilters));
    body.addView(filters);
    body.addView(ui.space(8));
    LinearLayout options = ui.row();
    CheckBox descending = new NativeCheckbox(ui);
    descending.setText(ui.t("Descending"));
    descending.setChecked(sortDescending);
    descending.setOnCheckedChangeListener((view, checked) -> { sortDescending = checked; render(); });
    options.addView(descending, new LinearLayout.LayoutParams(0, -2, 1));
    options.addView(planningSelect("Priority", priority, List.of("", "P1", "P2", "P3"),
        List.of(ui.t("All priorities"), "P1", "P2", "P3"), next -> { priority = next; planningChanged(); }));
    if (boardView.equals("table")) options.addView(ui.icon("columns", 16, ui.t("Visible columns"), this::planningFilters));
    body.addView(options);
    body.addView(ui.space(12));
    LinearLayout.LayoutParams rule = new LinearLayout.LayoutParams(-1, ui.dp(1));
    rule.leftMargin = -body.getPaddingLeft();
    rule.rightMargin = -body.getPaddingRight();
    body.addView(ui.divider(), rule);
  }

  private void planningChanged() {
    closePlanningNavigation();
    editing = false;
    lastValue = "";
    render();
    load();
  }

  private TextView planningBadge(String state) {
    TextView badge = taskBadge(object("status", state));
    badge.setText(ui.t(planningStatus(state)));
    return badge;
  }

  private String planningColumn(String key) {
    switch (key) {
      case "title": return "Title";
      case "status": return "Status";
      case "priority": return "Priority";
      case "assignee": return "Assignee";
      case "labels": return "Labels";
      default: return "Tasks";
    }
  }

  private int planningColumnWidth(String key) { return ui.dp(key.equals("title") ? 220 : key.equals("assignee") || key.equals("labels") ? 160 : 120); }

  private String planningValue(JSONObject item, String key) {
    String value = item.optString(key);
    switch (key) {
      case "status": return ui.t(planningStatus(value));
      case "assignee": return value.equals(account) ? ui.t("Assigned to me") : assigneeName(value);
      case "labels": return join(item.optJSONArray("labels"), " · ");
      case "task": return item.optString("task_id").substring(0, Math.min(8, item.optString("task_id").length()));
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
      Button heading = ui.button(ui.t(planningColumn(key)), false, () -> {
        sortBy = List.of("task", "labels", "assignee").contains(key) ? "title" : key;
        sortDescending = !sortDescending; render();
      });
      heading.setGravity(Gravity.CENTER_VERTICAL | Gravity.START);
      heading.setBackgroundColor(ui.surface);
      if (sortBy.equals(key)) {
        ui.setButtonIcon(heading, sortDescending ? "arrow_down" : "arrow_up", 12, true);
        androidx.core.view.ViewCompat.setStateDescription(heading,
            ui.t(sortDescending ? "Descending" : "Sort by") + ": " + ui.t(planningColumn(key)));
      }
      headings.addView(heading, new LinearLayout.LayoutParams(planningColumnWidth(key), ui.dp(44)));
    }
    table.addView(headings);
    table.addView(ui.divider());
    ScrollView rows = new ScrollView(ui.context);
    LinearLayout content = ui.column();
    for (JSONObject item : items) {
      LinearLayout row = ui.row();
      row.setContentDescription(itemSummary(item));
      row.setBackground(ui.states(ui.surface, 0, 0, ui.hover, ui.surface));
      row.setOnClickListener(view -> itemForm(item));
      ui.focusOnPress(row); ui.buttonKeys(row);
      for (int i = 0; i < visibleColumns.length(); i++) {
        String key = visibleColumns.optString(i);
        FrameLayout cell = new FrameLayout(ui.context);
        cell.setPadding(ui.dp(10), ui.dp(12), ui.dp(10), ui.dp(12));
        TextView value = key.equals("status") ? planningBadge(item.optString("status")) : ui.text(planningValue(item, key), 12, ui.text);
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

  private JSONObject newPlanningItem(String group, String value) {
    return object(
        "status", "draft", "priority", priority.isEmpty() ? "P2" : priority,
        "assignee", assignee.isEmpty() ? account : assignee,
        "collections", collection.isEmpty() ? new JSONArray() : new JSONArray(Arrays.asList(collection.split(","))),
        group, value);
  }

  private void planningCard(LinearLayout column, JSONObject item) {
    LinearLayout card = ui.padded(13, 13);
    card.setBackground(ui.shape(ui.surface, 7, ui.line));
    TextView title = ui.text(item.optString("title"), 13, ui.text);
    ui.typography(title, 13, ui.text, 500);
    ui.lineHeight(title, 1.6f);
    card.addView(title);
    String owner = item.optString("assignee");
    LinearLayout metadata = ui.row();
    metadata.setPadding(0, ui.dp(10), 0, 0);
    TextView priorityLabel = ui.text(item.optString("priority"), 10, ui.muted);
    priorityLabel.setPadding(ui.dp(5), 0, ui.dp(5), 0);
    priorityLabel.setBackground(ui.shape(ui.surface, 4, ui.line));
    metadata.addView(priorityLabel);
    TextView ownerLabel = ui.text(owner.equals(account) ? ui.t("Assigned to me") : assigneeName(owner), 11, ui.muted);
    ownerLabel.setPadding(ui.dp(8), 0, 0, 0);
    ownerLabel.setSingleLine(true);
    ownerLabel.setEllipsize(android.text.TextUtils.TruncateAt.END);
    metadata.addView(ownerLabel, new LinearLayout.LayoutParams(0, -2, 1));
    card.addView(metadata);
    String labels = join(item.optJSONArray("labels"));
    if (!labels.isEmpty()) {
      TextView tags = ui.text(labels, 10, ui.muted);
      tags.setPadding(0, ui.dp(8), 0, 0);
      card.addView(tags);
    }
    if (!item.optString("task_id").isEmpty()) {
      TextView taskLink = ui.text(planningValue(item, "task"), 10, ui.muted);
      ui.setButtonIcon(taskLink, "list_todo", 12, false);
      taskLink.setPadding(0, ui.dp(10), 0, 0);
      card.addView(taskLink);
    }
    if (board.optBoolean("can_edit")) {
      LinearLayout order = ui.row();
      order.setGravity(Gravity.END | Gravity.CENTER_VERTICAL);
      order.addView(ui.icon("arrow_up", 13, ui.t("Move up"), () -> moveItem(item, -1)));
      order.addView(ui.icon("arrow_down", 13, ui.t("Move down"), () -> moveItem(item, 1)));
      card.addView(order);
    }
    card.setContentDescription(itemSummary(item));
    card.setOnClickListener(view -> itemForm(item));
    ui.focusOnPress(card);
    ui.buttonKeys(card);
    LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2);
    params.bottomMargin = ui.dp(10);
    column.addView(card, params);
  }

  private void planningActions(View anchor) {
    NativePopover menu = NativePopover.actions(ui);
    if (board.optBoolean("can_edit"))
      menu.actionOption(ui.t("Extract as items"), "list_todo", false, true, this::extractItems);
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
    ScrollView list = new ScrollView(ui.context);
    list.setFillViewport(true);
    LinearLayout content = ui.padded(16, 12);
    list.addView(content);
    planningDrawer.sheet.addView(list, new LinearLayout.LayoutParams(-1, 0, 1));
    viewport.addView(planningDrawer, new FrameLayout.LayoutParams(-1, -1));
    planningToggle.setSelected(true);
    shell.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO_HIDE_DESCENDANTS);
    planningDrawer.show();

    boolean edit = board.optBoolean("can_edit");
    EditText search = field(content, "Search items", query, false);
    search.setImeOptions(android.view.inputmethod.EditorInfo.IME_ACTION_SEARCH);
    Runnable applySearch = () -> { query = search.getText().toString(); planningChanged(); };
    search.setOnEditorActionListener((view, action, event) -> { applySearch.run(); return true; });
    button(content, "Apply", applySearch);
    button(content, "All items", () -> {
      collection = "";
      savedView = null;
      itemOrder = new JSONArray();
      planningChanged();
    });
    JSONArray saved = board.optJSONArray("views");
    content.addView(ui.bold(ui.t("Saved views"), 15));
    content.addView(ui.space(8));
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
              else visibleColumns = new JSONArray(List.of("title", "status", "priority", "assignee", "labels", "task"));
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
    List<String> names = new ArrayList<>(List.of(ui.t("All items"))),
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
    button(content, "Awaiting my review", () -> { awaitingReview = !awaitingReview; planningChanged(); });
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

  private boolean matchesCollection(JSONArray refs, String filter) {
    for (String id : filter.split(",")) if (contains(refs, id)) return true;
    return false;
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
        JSONObject item = items.optJSONObject(i);
        if (item != null) ids.add(item.optString("assignee"));
      }
    ids.add(selected);
    return new ArrayList<>(ids);
  }

  private List<String> assigneeNames(List<String> ids) {
    List<String> names = new ArrayList<>();
    for (String id : ids) names.add(assigneeName(id));
    return names;
  }

  private String itemSummary(JSONObject item) {
    if (!boardView.equals("table"))
      return item.optString("title") + " · " + item.optString("priority");
    List<String> values = new ArrayList<>();
    for (int i = 0; i < visibleColumns.length(); i++) {
      String key = visibleColumns.optString(i);
      values.add(
          key.equals("task")
              ? item.optString("task_id")
              : key.equals("status") ? ui.t(planningStatus(item.optString("status")))
              : key.equals("assignee") ? (item.optString(key).equals(account) ? ui.t("Assigned to me") : assigneeName(item.optString(key)))
              : key.equals("labels") ? join(item.optJSONArray("labels")) : item.optString(key));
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

  private void extractItems() {
    editing = true;
    body.removeAllViews();
    heading("Extract as items");
    EditText markdown = field("Markdown checklist", "", true);
    text(ui.t("Checklist extraction creates planning items. It does not start tasks."));
    String request = java.util.UUID.randomUUID().toString();
    button(
        "Create items",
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
    body.removeAllViews();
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
    CheckBox descending = new NativeCheckbox(ui);
    descending.setText(ui.t("Descending"));
    descending.setChecked(sortDescending);
    body.addView(descending);
    List<CheckBox> fields = new ArrayList<>();
    if (boardView.equals("table")) heading("Visible columns");
    for (String name : boardView.equals("table") ? List.of("title", "status", "priority", "assignee", "labels", "task") : List.<String>of()) {
      CheckBox field = new NativeCheckbox(ui);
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
    body.removeAllViews();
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
                    description.getText().toString()),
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

  private void itemForm(JSONObject item) {
    editing = true;
    body.removeAllViews();
    heading("Item details");
    if (board.optBoolean("can_edit") && !item.optString("id").isEmpty()) {
      button(
          "Copy item",
          () -> {
            JSONObject next = copy(item);
            next.remove("id");
            next.remove("task_id");
            next.remove("version");
            try {
              next.put("status", "draft");
            } catch (JSONException ignored) {
            }
            itemForm(next);
          });
      button(
          "Delete",
          () -> {
            JSONObject next = copy(item);
            try {
              next.put("deleted", true);
            } catch (JSONException ignored) {
            }
            save("/api/project-plugins/" + planningProject() + "/kanban/items", next, this::load);
          });
      button("Move up", () -> moveItem(item, -1));
      button("Move down", () -> moveItem(item, 1));
    }
    button(
        "Back",
        () -> {
          editing = false;
          render();
        });
    EditText title = field("Title", item.optString("title"), false),
        description = field("Description", item.optString("description"), true),
        acceptance = field("Acceptance criteria", item.optString("acceptance"), true),
        labels = field("Labels", join(item.optJSONArray("labels")), false);
    List<String> assigneeIDs = assigneeIDs(item.optString("assignee"));
    NativeSelect assignee = choices("Assignee", assigneeNames(assigneeIDs), assigneeIDs, item.optString("assignee"));
    assigneeInput = assignee;
    List<String> states = new ArrayList<>(List.of("draft", "ready"));
    if (!item.optString("id").isEmpty()) states.add("done");
    if (!item.optString("task_id").isEmpty() && !states.contains(item.optString("status"))) states.add(item.optString("status"));
    List<String> stateNames = new ArrayList<>();
    for (String state : states) stateNames.add(ui.t(planningStatus(state)));
    NativeSelect
        priority =
            choices(
                "Priority",
                List.of("P1", "P2", "P3"),
                List.of("P1", "P2", "P3"),
                item.optString("priority", "P2")),
        status =
            choices(
                "Status",
                stateNames,
                states,
                item.optString("status", "draft"));
    status.setEnabled(item.optString("task_id").isEmpty() && board.optBoolean("can_edit"));
    List<CheckBox> membership = new ArrayList<>();
    JSONArray collections = board.optJSONArray("collections");
    if (collections != null)
      for (int i = 0; i < collections.length(); i++) {
        JSONObject c = collections.optJSONObject(i);
        CheckBox box = new NativeCheckbox(ui);
        box.setText(c.optString("name"));
        box.setTag(c.optString("id"));
        box.setChecked(contains(item.optJSONArray("collections"), c.optString("id")));
        membership.add(box);
        body.addView(box);
      }
    if (board.optBoolean("can_edit")) {
      button(
          "Save",
          () -> {
            JSONObject next = copy(item);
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
      if (!item.optString("id").isEmpty())
        button(
            "Archive",
            () -> {
              JSONObject next = copy(item);
              try {
                next.put("archived", true);
              } catch (JSONException ignored) {
              }
              save("/api/project-plugins/" + planningProject() + "/kanban/items", next, this::load);
            });
    }
    if (!item.optString("task_id").isEmpty())
      button(
          "View task",
          () -> {
            editing = false;
            selected = item.optString("task_id");
            load();
          });
    else if (!item.optString("id").isEmpty()) button("Create task", () -> newTask(item));
  }

  private void moveItem(JSONObject item, int delta) {
    if (busy || board == null || !board.optBoolean("can_edit")) return;
    List<String> order = new ArrayList<>();
    for (JSONObject value : planningItems()) order.add(value.optString("id"));
    int index = order.indexOf(item.optString("id")), next = index + delta;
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
              ui.t("All items"),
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
      if (kind.equals("views")) value.put("sort_by", "manual");
    } catch (JSONException ignored) {
    }
    save("/api/project-plugins/" + planningProject() + "/kanban/" + kind, value, this::load);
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
    body.removeAllViews();
    heading("Save current view");
    EditText name = field("View name", savedView == null ? "" : savedView.optString("name"), false);
    button(
        "Save",
        () ->
            save(
                "/api/project-plugins/" + planningProject() + "/kanban/views",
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
                    itemOrder),
                this::load));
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

  private boolean canEditTaskSettings(JSONObject config) {
    if (account.isEmpty()) return false;
    if (config.isNull("admin_ids")) return account.equals(config.opt("owner_id"));
    JSONArray admins = config.optJSONArray("admin_ids");
    if (admins != null)
      for (int i = 0; i < admins.length(); i++) if (account.equals(admins.opt(i))) return true;
    return false;
  }

  private LinearLayout taskSettingsSection(String title, String description, String icon) {
    LinearLayout section = ui.padded(16, 16);
    section.setBackground(ui.shape(ui.surface, 10, ui.line));
    LinearLayout heading = ui.row();
    ImageView mark = ui.decorativeIcon(icon, 17);
    mark.setImageTintList(android.content.res.ColorStateList.valueOf(ui.muted));
    LinearLayout.LayoutParams iconBounds = new LinearLayout.LayoutParams(ui.dp(32), ui.dp(32));
    iconBounds.gravity = Gravity.CENTER_VERTICAL;
    iconBounds.rightMargin = ui.dp(14);
    mark.setPadding(ui.dp(6), ui.dp(6), ui.dp(6), ui.dp(6));
    mark.setBackground(ui.shape(ui.soft, 7, 0));
    heading.addView(mark, iconBounds);
    LinearLayout titles = ui.column();
    titles.addView(ui.bold(ui.t(title), 13));
    titles.addView(ui.space(4));
    titles.addView(ui.text(ui.t(description), 12, ui.muted));
    heading.addView(titles, new LinearLayout.LayoutParams(0, -2, 1));
    section.addView(heading);
    section.addView(ui.space(20));
    LinearLayout.LayoutParams bounds = new LinearLayout.LayoutParams(-1, -2);
    bounds.bottomMargin = ui.dp(16);
    body.addView(section, bounds);
    return section;
  }

  private void projectSettings() {
    editing = true;
    epoch++;
    taskNavigationScroll.setVisibility(View.GONE);
    taskHeading.setVisibility(View.GONE);
    taskActionScroll.setVisibility(View.GONE);
    header.setVisibility(View.VISIBLE);
    toolbar.setVisibility(View.VISIBLE);
    body.removeAllViews();
    scroll.scrollTo(0, 0);
    notice.setText("");
    notice.setVisibility(View.GONE);
    settingsActions.removeAllViews();
    settingsActions.setVisibility(View.GONE);
    toolbar.removeAllViews();
    LinearLayout settingsHeader = ui.padded(16, 12);
    LinearLayout title = ui.row();
    title.addView(ui.bold(ui.t("Task settings"), 17), new LinearLayout.LayoutParams(0, -2, 1));
    title.addView(ui.button(ui.t("Back"), false, this::back));
    settingsHeader.addView(title);
    settingsHeader.addView(ui.space(6));
    settingsHeader.addView(ui.text(ui.t("Configure how tasks run in this project."), 12, ui.muted));
    toolbar.addView(settingsHeader, new LinearLayout.LayoutParams(-1, -2));
    request(
        taskEndpoint() + "/task-config",
        config -> {
          if (!canEditTaskSettings(config)) {
            text(ui.t("Read-only"));
            return;
          }
          request(taskEndpoint() + "/task-members", directory -> requestAll(
              "/api/bots",
              result -> {
                LinearLayout repository = taskSettingsSection("Repository branches",
                    "Set the source and destination for task changes.", "git_branch");
                int settingsEpoch = epoch;
                NativeTaskRepository git = new NativeTaskRepository(ui, config, taskEndpoint(), (path, done) ->
                    read.read(path, (value, error) -> {
                      if (!closed && settingsEpoch == epoch) done.done(value, error);
                    }));
                repository.addView(git, new LinearLayout.LayoutParams(-1, -2));
                LinearLayout assistants = taskSettingsSection("Assistants",
                    "Choose a default assistant for each stage.", "bot");
                List<String> ids = new ArrayList<>(List.of("")),
                    names = new ArrayList<>(List.of(ui.t("Default")));
                JSONArray library = array(result);
                for (int i = 0; i < library.length(); i++) {
                  JSONObject bot = library.optJSONObject(i);
                  if (!bot.optBoolean("disabled") && !bot.optBoolean("archived")) {
                    ids.add(bot.optString("id"));
                    names.add(bot.optString("name") + " · " + bot.optString("backend"));
                  }
                }
                NativeSelect
                    work =
                        choices(assistants, "Development assistant", names, ids, config.optString("work_bot")),
                    review =
                        choices(assistants, "Review assistant", names, ids, config.optString("review_bot")),
                    merge = choices(assistants, "Merge assistant", names, ids, config.optString("merge_bot"));
                LinearLayout bindingPanel = ui.padded(12, 12);
                bindingPanel.setBackground(ui.shape(ui.input, 8, 0));
                assistants.addView(bindingPanel, new LinearLayout.LayoutParams(-1, -2));
                CheckBox restrictBots = new NativeCheckbox(ui);
                restrictBots.setText(ui.t("Limit to selected assistants"));
                restrictBots.setChecked(config.optJSONArray("bot_bindings") != null);
                bindingPanel.addView(restrictBots);
                TextView bindingHint = ui.text(ui.t("Use all authorized assistants"), 12, ui.muted);
                bindingPanel.addView(bindingHint);
                java.util.Map<String, CheckBox[]> bindingRoles = new LinkedHashMap<>();
                JSONArray originalBindings = config.optJSONArray("bot_bindings");
                LinearLayout bindingFields = ui.column();
                bindingPanel.addView(bindingFields);
                for (int i = 0; i < library.length(); i++) {
                  JSONObject bot = library.optJSONObject(i);
                  LinearLayout row = ui.column();
                  row.setPadding(0, ui.dp(12), 0, ui.dp(8));
                  row.addView(
                      ui.text(
                          bot.optString("name") + " · " + bot.optString("backend"), 13, ui.text));
                  CheckBox[] stages = new CheckBox[3];
                  JSONArray allowed = originalBindings == null && !bot.optBoolean("disabled") && !bot.optBoolean("archived")
                      ? bot.optJSONArray("roles") : new JSONArray();
                  if (originalBindings != null)
                    for (int j = 0; j < originalBindings.length(); j++)
                      if (originalBindings
                          .optJSONObject(j)
                          .optString("bot_id")
                          .equals(bot.optString("id")))
                        allowed = originalBindings.optJSONObject(j).optJSONArray("roles");
                  for (int j = 0; j < 3; j++) {
                    String role = List.of("work", "review", "merge").get(j);
                    stages[j] = new NativeCheckbox(ui);
                    stages[j].setText(
                        ui.t(List.of("Development Bot", "Review Bot", "Merge Bot").get(j)));
                    stages[j].setEnabled(join(bot.optJSONArray("roles")).contains(role));
                    stages[j].setChecked(join(allowed).contains(role));
                    row.addView(stages[j]);
                  }
                  bindingFields.addView(row);
                  bindingRoles.put(bot.optString("id"), stages);
                }
                bindingFields.setVisibility(restrictBots.isChecked() ? View.VISIBLE : View.GONE);
                bindingHint.setVisibility(restrictBots.isChecked() ? View.GONE : View.VISIBLE);
                restrictBots.setOnCheckedChangeListener(
                    (button, checked) -> {
                      if (checked) {
                        for (int i = 0; i < library.length(); i++) {
                          JSONObject bot = library.optJSONObject(i);
                          boolean active = !bot.optBoolean("disabled") && !bot.optBoolean("archived");
                          for (CheckBox stage : bindingRoles.get(bot.optString("id")))
                            stage.setChecked(active && stage.isEnabled());
                        }
                      }
                      bindingFields.setVisibility(checked ? View.VISIBLE : View.GONE);
                      bindingHint.setVisibility(checked ? View.GONE : View.VISIBLE);
                    });
                LinearLayout execution = taskSettingsSection("Review and execution",
                    "Control review cycles and task run time.", "settings");
                NativeSelect policy = choices(execution, "Review policy",
                    List.of(ui.t("Human"), ui.t("Assistant")), List.of("human", "agent"),
                    config.optString("review_policy", "human"));
                EditText budget = field(execution, "Review cycle limit",
                    String.valueOf(config.optInt("max_review_cycles", 3)), false);
                budget.setInputType(android.text.InputType.TYPE_CLASS_NUMBER);
                EditText timeout = field(execution, "Run time limit (seconds; 0 = unlimited)",
                    String.valueOf(config.optInt("run_timeout_seconds", 0)), false);
                timeout.setInputType(android.text.InputType.TYPE_CLASS_NUMBER);
                LinearLayout validation = taskSettingsSection("Validation checks",
                    "Run these commands to validate task output.", "circle_check");
                NativeTaskChecks checks = new NativeTaskChecks(ui, config.optJSONArray("checks"));
                validation.addView(checks, new LinearLayout.LayoutParams(-1, -2));
                LinearLayout permissions = taskSettingsSection("Task permissions",
                    "Choose who can edit planning, review code and merge branches.", "shield_check");
                NativeTaskGrants grants = new NativeTaskGrants(
                    ui, array(directory), config.optJSONArray("grants"), git.branches());
                git.branchesChanged = grants::branches;
                git.load();
                permissions.addView(grants, new LinearLayout.LayoutParams(-1, -2));
                Button saveSettings = ui.button(
                    ui.t("Save task settings"), true,
                    () -> {
                      try {
                        JSONObject next = copy(config);
                        // Task administrator assignments are managed outside chat settings.
                        next.remove("admin_ids");
                        next.remove("owner_id");
                        JSONArray commandList = checks.values(), grantList = grants.values();
                        next.put("remote", git.remote.value());
                        String limit = timeout.getText().toString().trim();
                        next.put("run_timeout_seconds", limit.isEmpty() ? 0 : Integer.parseInt(limit));
                        next.put("upstream", git.upstream.value());
                        next.put("target", git.target.value());
                        next.put(
                            "max_review_cycles", Integer.parseInt(budget.getText().toString()));
                        next.put("review_policy", choice(policy));
                        next.put("work_bot", choice(work));
                        next.put("review_bot", choice(review));
                        next.put("merge_bot", choice(merge));
                        next.put("checks", commandList);
                        next.put("grants", grantList);
                        JSONArray bindings = new JSONArray();
                        for (var entry : bindingRoles.entrySet()) {
                          JSONArray roles = new JSONArray();
                          for (int i = 0; i < 3; i++)
                            if (entry.getValue()[i].isEnabled() && entry.getValue()[i].isChecked())
                              roles.put(List.of("work", "review", "merge").get(i));
                          if (roles.length() > 0)
                            bindings.put(object("bot_id", entry.getKey(), "roles", roles));
                        }
                        next.put(
                            "bot_bindings", restrictBots.isChecked() ? bindings : JSONObject.NULL);
                        save(taskEndpoint() + "/task-config", next, this::load);
                      } catch (Exception error) {
                        showError(error);
                      }
                    });
                settingsActions.addView(ui.divider());
                settingsActions.addView(ui.space(12));
                settingsActions.addView(saveSettings, new LinearLayout.LayoutParams(-1, -2));
                settingsActions.setVisibility(View.VISIBLE);
              }));
        });
  }

}
