package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.os.Looper;
import android.view.*;
import android.widget.*;
import java.util.*;
import java.util.function.Consumer;
import org.json.*;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.*;
import org.robolectric.annotation.Config;

@RunWith(RobolectricTestRunner.class)
@Config(sdk = 35)
public class NativeTaskWorkspaceTest {
  private View description(View root, String value) {
    if (value.equals(String.valueOf(root.getContentDescription()))) return root;
    if (root instanceof ViewGroup)
      for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
        View found = description(((ViewGroup) root).getChildAt(i), value);
        if (found != null) return found;
      }
    return null;
  }

  @Test
  public void planningKeepsItemsVisibleAndOpensNavigationAndSecondaryActions() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      JSONObject item = new JSONObject()
          .put("id", "item-one").put("title", "Review the output")
          .put("status", "review").put("priority", "P1").put("assignee", "owner")
          .put("collections", new JSONArray()).put("labels", new JSONArray().put("delivery"));
      JSONObject saved = new JSONObject().put("id", "view-one").put("name", "Delivery table")
          .put("type", "table").put("collections", new JSONArray())
          .put("columns", new JSONArray().put("title"));
      JSONObject board = new JSONObject().put("can_edit", true)
          .put("items", new JSONArray().put(item)).put("collections", new JSONArray())
          .put("views", new JSONArray().put(saved));
      NativeTaskWorkspace window = new NativeTaskWorkspace(ui, "project-one", "owner", "Example",
          "kanban", (path, done) -> done.done(board, null), (path, input, done) -> {});
      window.restoreNavigation(new JSONObject().put("kanban_group", "review"));
      window.show();
      Shadows.shadowOf(Looper.getMainLooper()).idle();
      View root = window.getWindow().getDecorView();
      layout(root, 360, 800);
      View toolbar = (View) description(root, "Collections").getParent();
      assertTrue(text(toolbar, "Example").isShown());
      assertNull(description(toolbar, "Project tasks"));
      assertFalse(text(toolbar, "Kanban").isShown());
      toolbar.measure(View.MeasureSpec.makeMeasureSpec(ui.dp(900), View.MeasureSpec.EXACTLY),
          View.MeasureSpec.makeMeasureSpec(ui.dp(56), View.MeasureSpec.EXACTLY));
      toolbar.layout(0, 0, ui.dp(900), ui.dp(56));
      assertTrue(text(toolbar, "Kanban").isShown());
      assertTrue(text(toolbar, "Kanban").getRight() <= text(toolbar, "Example").getLeft());
      assertNull(description(toolbar, "Project tasks"));
      assertEquals("Table", ((Button) description(toolbar, "Table")).getText().toString());
      layout(root, 360, 800);
      assertNotNull(text(root, "Review the output"));
      assertNull(text(root, "Export Markdown"));
      description(root, "Table").performClick();
      assertNotNull(text(root, "Review the output"));
      assertNotNull(text(root, "Awaiting review"));
      assertNotNull(text(root, "Assigned to me"));
      assertNotNull(button(root, "Title"));
      View originalItem = description(root, "Review the output");
      description(root, "Collections").performClick();
      View closeSidebar = description(root, "Close sidebar");
      assertNotNull(closeSidebar);
      View drawer = (View) closeSidebar.getParent().getParent();
      assertNull(description(drawer, "Back"));
      assertNull(button(drawer, "Back"));
      assertTrue(closeSidebar.performClick());
      Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(250));
      assertNull(description(root, "Close sidebar"));
      assertTrue(window.isShowing());
      assertSame(originalItem, description(root, "Review the output"));
      description(root, "Collections").performClick();
      window.onBackPressed();
      Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(250));
      assertNull(description(root, "Close sidebar"));
      assertTrue(window.isShowing());
      description(root, "Collections").performClick();
      button(root, "Delivery table").performClick();
      assertNotNull(description(root, "Review the output"));
      description(root, "More").performClick();
      assertNotNull(ui.activePopover);
      assertNotNull(text(ui.activePopover.content, "Export Markdown"));
      View action = text(ui.activePopover.content, "Extract as items");
      ((View) action.getParent()).performClick();
      assertNull(ui.activePopover);
      assertNotNull(field(root, "Markdown checklist"));
      button(root, "Back").performClick();
      layout(root, 360, 800);
      tap(root, description(root, "Add item"));
      assertNotNull(field(root, "Title"));
      window.onBackPressed();
      assertTrue(description(root, "Close").performClick());
      assertFalse(window.isShowing());
    }
  }

  @Test @Config(qualifiers = "w360dp-h800dp-mdpi")
  public void compactPlanningUsesItsOwnToolbarWhileLoadingAndOnRetry() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      List<NativeFileBrowser.Completion> replies = new ArrayList<>();
      NativeTaskWorkspace window = new NativeTaskWorkspace(ui, "project-one", "owner", "Example",
          "kanban", (path, done) -> {
            if (path.equals("/api/profiles")) done.done(new JSONObject(), null);
            else replies.add(done);
          }, (path, input, done) -> fail("Loading should not write"));
      window.show();
      try {
        View root = window.getWindow().getDecorView();
        layout(root, 360, 800);
        assertTrue(text(root, "Loading…").isShown());
        View back = description(root, "Back");
        assertTrue("The generic back arrow should not be visible", back == null || !back.isShown());
        View collections = description(root, "Collections");
        assertTrue(collections.isShown());
        assertFalse(collections.isEnabled());
        View toolbar = (View) collections.getParent();
        assertTrue(text(toolbar, "Example").isShown());
        assertTrue(description(toolbar, "Close").isShown());

        replies.get(0).done(null, new java.io.IOException("Board unavailable"));
        assertTrue(text(root, "Board unavailable").isShown());
        assertTrue(description(toolbar, "Refresh").performClick());
        assertTrue(text(root, "Loading…").isShown());
        replies.get(1).done(new JSONObject().put("items", new JSONArray()), null);
        layout(root, 360, 800);
        assertFalse(notice(root).isShown());
        assertTrue(description(root, "Collections").isEnabled());
      } finally { window.dismiss(); }
    }
  }

  @Test
  public void taskToolbarsCloseFromTheRightWhileLoadingInTheListAndInDetails() throws Exception {
    for (int width : new int[] {360, 1024}) {
      RuntimeEnvironment.setQualifiers("w" + width + "dp-h800dp-mdpi");
      try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
        var ui = new NativeUi(controller.get(), false, "en");
        JSONObject detail = task();
        JSONObject tasks = new JSONObject().put("items", new JSONArray().put(detail));
        List<NativeFileBrowser.Completion> listRequests = new ArrayList<>();
        var window = new NativeTaskWorkspace(ui, "project-one", "owner", "Example", "tasks",
            (path, done) -> {
              if (path.endsWith("/task-one")) done.done(detail, null);
              else if (path.endsWith("/diff")) done.done(new JSONObject(), null);
              else listRequests.add(done);
            }, (path, input, done) -> fail("Closing a task should not write"));
        window.show();
        try {
          View root = window.getWindow().getDecorView();
          layout(root, width, 800);
          assertTrue(text(root, "Loading…").isShown());
          assertRightmostClose((LinearLayout) text(root, "Example").getParent());

          listRequests.get(0).done(tasks, null);
          layout(root, width, 800);
          assertRightmostClose((LinearLayout) button(root, "New task").getParent());
          assertTrue(description(root, "Fix cancellation · Awaiting review").performClick());
          layout(root, width, 800);
          View tabs = button(root, "Requirements");
          assertNotNull(tabs);
          while (!(tabs instanceof NativeTabs)) tabs = (View) tabs.getParent();
          LinearLayout heading = (LinearLayout) tabs.getParent();
          assertTrue(text(heading, "Fix cancellation").isShown());
          assertTrue(assertRightmostClose((LinearLayout) heading.getChildAt(0)).performClick());
          assertTrue(window.isShowing());
          assertEquals("", window.navigationState().getString("selected"));
          listRequests.get(listRequests.size() - 1).done(tasks, null);
          layout(root, width, 800);
          assertNull(button(root, "Requirements"));
          assertTrue(assertRightmostClose((LinearLayout) button(root, "New task").getParent()).performClick());
          assertFalse(window.isShowing());
        } finally { if (window.isShowing()) window.dismiss(); }
      }
    }
  }

  private View assertRightmostClose(LinearLayout toolbar) {
    assertTrue(toolbar.isShown());
    assertNull(description(toolbar, "Back"));
    View close = description(toolbar, "Close");
    assertNotNull(close);
    assertTrue(close.isShown());
    assertSame(toolbar.getChildAt(toolbar.getChildCount() - 1), close);
    assertEquals(toolbar.getWidth() - toolbar.getPaddingRight(), close.getRight());
    return close;
  }

  @Test @Config(qualifiers = "w360dp-h800dp-mdpi")
  @org.robolectric.annotation.GraphicsMode(org.robolectric.annotation.GraphicsMode.Mode.NATIVE)
  public void compactEmptyPlanningKeepsColumnsTableAndCreationEntry() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      JSONObject board = new JSONObject().put("can_edit", true).put("items", new JSONArray())
          .put("collections", new JSONArray()).put("views", new JSONArray());
      NativeTaskWorkspace window = new NativeTaskWorkspace(ui, "project-one", "owner", "Example",
          "kanban", (path, done) -> done.done(board, null), (path, input, done) -> {});
      window.show();
      try {
        View root = window.getWindow().getDecorView();
        layout(root, 360, 800);
        ProjectPluginScreenshots.capture(root, "kanban-360");
        Button kanban = (Button) description(root, "Kanban");
        Button table = (Button) description(root, "Table");
        assertEquals(kanban.getWidth(), table.getWidth());
        assertTrue(kanban.isSelected());
        assertPaintedIconCentered(kanban);
        assertPaintedIconCentered(table);
        NativeKanbanPager columns = pager(root);
        assertEquals(5, columns.getAdapter().getItemCount());
        View draft = columns.getLayoutManager().findViewByPosition(0);
        assertTrue(text(draft, "Draft").isShown());
        assertNotNull(text(draft, "0"));
        assertTrue(description(draft, "Add item").isEnabled());
        TextView allItems = text(root, "All items");
        assertTrue(allItems.isShown());
        TextView count = text((View) allItems.getParent(), "0");
        assertEquals(allItems.getRight(), count.getLeft());
        table.performClick();
        layout(root, 360, 800);
        table = (Button) description(root, "Table");
        assertTrue(table.isSelected());
        assertPaintedIconCentered(table);
        assertNull(pager(root));
        assertTrue(button(root, "Title").isShown());
        assertTrue(button(root, "Add item").isEnabled());
        assertTrue(button(root, "Add item").performClick());
        assertNotNull(field(root, "Title"));
      } finally { window.dismiss(); }
    }
  }

  private void assertPaintedIconCentered(Button tab) {
    var image = android.graphics.Bitmap.createBitmap(tab.getWidth(), tab.getHeight(), android.graphics.Bitmap.Config.ARGB_8888);
    try {
      tab.draw(new android.graphics.Canvas(image));
      int left = image.getWidth(), right = -1, top = image.getHeight(), bottom = -1;
      for (int y = 0; y < image.getHeight(); y++) for (int x = 0; x < image.getWidth(); x++) {
        if (android.graphics.Color.alpha(image.getPixel(x, y)) < 64) continue;
        left = Math.min(left, x);
        right = Math.max(right, x);
        top = Math.min(top, y);
        bottom = Math.max(bottom, y);
      }
      assertTrue(tab.getContentDescription() + " icon must paint", right >= left);
      assertEquals("Icon must be centered horizontally", tab.getWidth() / 2f, (left + right + 1) / 2f, 1f);
      assertEquals("Icon must be centered vertically", tab.getHeight() / 2f, (top + bottom + 1) / 2f, 1f);
    } finally { image.recycle(); }
  }

  private TextView notice(View root) {
    if (root instanceof TextView && root.getAccessibilityLiveRegion() == View.ACCESSIBILITY_LIVE_REGION_POLITE)
      return (TextView) root;
    if (root instanceof ViewGroup)
      for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
        TextView found = notice(((ViewGroup) root).getChildAt(i));
        if (found != null) return found;
      }
    return null;
  }

  @Test
  public void planningImportFailuresShowTheHiddenNotice() throws Exception {
    RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
    for (boolean unreadable : new boolean[] {true, false})
      try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
        NativeUi ui = new NativeUi(controller.get(), false, "en");
        JSONObject board = new JSONObject().put("can_edit", true).put("items", new JSONArray())
            .put("collections", new JSONArray()).put("views", new JSONArray());
        NativeTaskWorkspace window = new NativeTaskWorkspace(ui, "project-one", "owner", "Example", "kanban",
            (path, done) -> done.done(board, null),
            (path, input, done) -> fail("invalid files must not be imported"));
        List<Consumer<Exception>> failures = new ArrayList<>();
        List<Consumer<JSONArray>> files = new ArrayList<>();
        window.attachmentPicker = (done, failed) -> { files.add(done); failures.add(failed); };
        try {
          window.show();
          View root = window.getWindow().getDecorView();
          layout(root, 360, 800);
          TextView notice = notice(root);
          assertNotNull(notice);
          assertFalse("successful loads hide the empty notice", notice.isShown());
          description(root, "More").performClick();
          ((View) text(ui.activePopover.content, "Import planning").getParent()).performClick();
          if (unreadable) failures.get(0).accept(new java.io.IOException("Could not read selected file"));
          else files.get(0).accept(new JSONArray().put(new JSONObject().put("data",
              android.util.Base64.encodeToString("not JSON".getBytes(java.nio.charset.StandardCharsets.UTF_8), android.util.Base64.NO_WRAP))));
          layout(root, 360, 800);
          assertTrue("file read and JSON errors must be visible", notice.isShown());
          assertFalse(notice.getText().toString().isEmpty());
          if (unreadable) assertEquals("Could not read selected file", notice.getText().toString());
        } finally { window.dismiss(); }
      }
  }

  @Test
  public void planningExportFailureShowsTheHiddenNotice() throws Exception {
    RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      JSONObject board = new JSONObject().put("can_edit", true).put("items", new JSONArray())
          .put("collections", new JSONArray()).put("views", new JSONArray());
      NativeTaskWorkspace window = new NativeTaskWorkspace(ui, "project-one", "owner", "Example", "kanban",
          (path, done) -> done.done(board, null), (path, input, done) -> fail("export must not write"));
      window.exportFile = (data, name) -> { throw new IllegalStateException("Could not save exported file"); };
      try {
        window.show();
        View root = window.getWindow().getDecorView();
        layout(root, 360, 800);
        assertFalse(notice(root).isShown());
        description(root, "More").performClick();
        ((View) text(ui.activePopover.content, "Export").getParent()).performClick();
        layout(root, 360, 800);
        assertTrue(notice(root).isShown());
        assertEquals("Could not save exported file", notice(root).getText().toString());
      } finally { window.dismiss(); }
    }
  }

  private void layout(View root, int width, int height) {
    root.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY),
        View.MeasureSpec.makeMeasureSpec(height, View.MeasureSpec.EXACTLY));
    root.layout(0, 0, width, height);
    Shadows.shadowOf(Looper.getMainLooper()).idle();
  }

  private NativeKanbanPager pager(View root) {
    if (root instanceof NativeKanbanPager) return (NativeKanbanPager) root;
    if (root instanceof ViewGroup)
      for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
        NativeKanbanPager found = pager(((ViewGroup) root).getChildAt(i));
        if (found != null) return found;
      }
    return null;
  }

  private void swipe(View root, NativeKanbanPager pager, boolean forward) {
    drag(root, pager, forward ? 0.85f : 0.15f, forward ? 0.15f : 0.85f, 0.01f, 0.01f);
  }

  private void tap(View root, View target) {
    gesture(root, target, 0.5f, 0.5f, 0.5f, 0.5f, 1);
  }

  private void drag(View root, View target, float fromX, float toX, float fromY, float toY) {
    gesture(root, target, fromX, toX, fromY, toY, 10);
  }

  private void gesture(View root, View target, float fromX, float toX, float fromY, float toY, int steps) {
    NativeKanbanPager board = pager(root);
    int before = board == null ? 0 : board.computeHorizontalScrollOffset();
    int[] location = new int[2];
    target.getLocationInWindow(location);
    long start = android.os.SystemClock.uptimeMillis();
    for (int i = 0; i <= steps; i++) {
      int action = i == 0 ? MotionEvent.ACTION_DOWN : i == steps ? MotionEvent.ACTION_UP : MotionEvent.ACTION_MOVE;
      MotionEvent event = MotionEvent.obtain(start, start + i * 32, action,
          location[0] + target.getWidth() * (fromX + (toX - fromX) * i / steps),
          location[1] + target.getHeight() * (fromY + (toY - fromY) * i / steps), 0);
      root.dispatchTouchEvent(event);
      event.recycle();
      if (board != null && steps > 1 && i == steps / 2 && Math.abs(toX - fromX) > Math.abs(toY - fromY)) {
        int movement = Math.abs(board.computeHorizontalScrollOffset() - before);
        assertTrue("columns must move with the finger before touch-up", movement > 10);
        assertTrue("a drag must not jump immediately to the next page", movement < board.getWidth());
      }
    }
    Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(800));
  }

  private record Finger(int id, float x, float y) {}

  private void dispatchFingers(View view, long down, int elapsed, int action, Finger... fingers) {
    MotionEvent.PointerProperties[] properties = new MotionEvent.PointerProperties[fingers.length];
    MotionEvent.PointerCoords[] coords = new MotionEvent.PointerCoords[fingers.length];
    for (int i = 0; i < fingers.length; i++) {
      properties[i] = new MotionEvent.PointerProperties();
      properties[i].id = fingers[i].id();
      properties[i].toolType = MotionEvent.TOOL_TYPE_FINGER;
      coords[i] = new MotionEvent.PointerCoords();
      coords[i].x = fingers[i].x();
      coords[i].y = fingers[i].y();
      coords[i].pressure = coords[i].size = 1;
    }
    MotionEvent event = MotionEvent.obtain(down, down + elapsed, action, fingers.length, properties,
        coords, 0, 0, 1, 1, 0, 0, InputDevice.SOURCE_TOUCHSCREEN, 0);
    try { view.dispatchTouchEvent(event); } finally { event.recycle(); }
  }

  @Test
  public void planningClassifiesColumnDragsFromTheReplacementFingerOrigin() {
    RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      List<Integer> columnActions = new ArrayList<>();
      NativeKanbanPager pager = new NativeKanbanPager(ui, List.of("draft", "ready"), "draft", group -> {
        View column = new View(ui.context);
        column.setOnTouchListener((view, event) -> {
          columnActions.add(event.getActionMasked());
          return true;
        });
        return column;
      }, group -> {});
      controller.get().setContentView(pager);
      layout(pager, 360, 800);
      int secondPointer = 1 << MotionEvent.ACTION_POINTER_INDEX_SHIFT;
      Finger first = new Finger(7, 80, 250);
      Finger right = new Finger(11, 240, 250);
      long down = android.os.SystemClock.uptimeMillis();
      dispatchFingers(pager, down, 0, MotionEvent.ACTION_DOWN, first);
      dispatchFingers(pager, down, 20, MotionEvent.ACTION_POINTER_DOWN | secondPointer, first, right);
      dispatchFingers(pager, down, 40, MotionEvent.ACTION_POINTER_UP, first, right);
      dispatchFingers(pager, down, 60, MotionEvent.ACTION_MOVE, right);
      Finger up = new Finger(11, 240, 190);
      dispatchFingers(pager, down, 80, MotionEvent.ACTION_MOVE, up);
      dispatchFingers(pager, down, 100, MotionEvent.ACTION_UP, up);
      assertFalse("The distance between fingers must not cancel a vertical drag", columnActions.contains(MotionEvent.ACTION_CANCEL));
      assertTrue(columnActions.contains(MotionEvent.ACTION_MOVE));
      assertEquals(MotionEvent.ACTION_UP, (int) columnActions.get(columnActions.size() - 1));

      columnActions.clear();
      down += 120;
      Finger below = new Finger(11, 80, 430);
      dispatchFingers(pager, down, 0, MotionEvent.ACTION_DOWN, first);
      dispatchFingers(pager, down, 20, MotionEvent.ACTION_POINTER_DOWN | secondPointer, first, below);
      // The active finger stays the same even when its index changes.
      dispatchFingers(pager, down, 40, MotionEvent.ACTION_MOVE, below, first);
      dispatchFingers(pager, down, 60, MotionEvent.ACTION_POINTER_UP | secondPointer, below, first);
      Finger across = new Finger(11, 140, 430);
      dispatchFingers(pager, down, 80, MotionEvent.ACTION_MOVE, across);
      dispatchFingers(pager, down, 100, MotionEvent.ACTION_UP, across);
      assertEquals("Horizontal motion of the replacement finger cancels the column touch",
          MotionEvent.ACTION_CANCEL, (int) columnActions.get(columnActions.size() - 1));
      assertEquals(0, ((androidx.recyclerview.widget.LinearLayoutManager) pager.getLayoutManager())
          .findFirstCompletelyVisibleItemPosition());
    }
  }

  @Test
  @org.robolectric.annotation.GraphicsMode(org.robolectric.annotation.GraphicsMode.Mode.NATIVE)
  public void planningPagesSwipeOneColumnAndRestoreSelection() throws Exception {
    RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      JSONArray items = new JSONArray();
      for (int i = 1; i <= 20; i++) items.put(new JSONObject().put("id", "ready-" + i)
          .put("title", "Ready item " + i).put("status", "ready").put("priority", "P2")
          .put("assignee", "owner").put("labels", new JSONArray()).put("collections", new JSONArray()));
      JSONObject board = new JSONObject().put("can_edit", true)
          .put("items", items).put("collections", new JSONArray()).put("views", new JSONArray());
      NativeTaskWorkspace window = new NativeTaskWorkspace(ui, "project-one", "owner", "Example",
          "kanban", (path, done) -> done.done(board, null), (path, input, done) -> {});
      window.show();
      View root = window.getWindow().getDecorView();
      layout(root, 360, 800);
      NativeKanbanPager pager = pager(root);
      assertNotNull(pager);
      assertTrue("columns must fill the remaining viewport", pager.getHeight() >= 240);
      assertEquals(5, pager.getAdapter().getItemCount());
      androidx.recyclerview.widget.LinearLayoutManager manager =
          (androidx.recyclerview.widget.LinearLayoutManager) pager.getLayoutManager();
      assertEquals(0, manager.findFirstCompletelyVisibleItemPosition());
      assertEquals(0, manager.findLastCompletelyVisibleItemPosition());
      assertEquals(pager.getWidth(), manager.findViewByPosition(0).getWidth());
      swipe(root, pager, true);
      assertEquals("swipe advances exactly one full column", 1, manager.findFirstCompletelyVisibleItemPosition());
      assertEquals(1, manager.findLastCompletelyVisibleItemPosition());
      assertEquals("ready", window.navigationState().optString("kanban_group"));
      ViewGroup column = (ViewGroup) ((ViewGroup) manager.findViewByPosition(1)).getChildAt(0);
      ScrollView cards = (ScrollView) column.getChildAt(1);
      assertTrue("long columns scroll vertically", cards.canScrollVertically(1));
      int headingTop = column.getChildAt(0).getTop();
      drag(root, cards, 0.5f, 0.5f, 0.8f, 0.2f);
      assertTrue("vertical card swipes must not switch columns", cards.getScrollY() > 0);
      assertEquals(1, manager.findFirstCompletelyVisibleItemPosition());
      assertEquals(headingTop, column.getChildAt(0).getTop());
      drag(root, cards, 0.85f, 0.15f, 0.6f, 0.6f);
      assertEquals("horizontal drags inside the column page", 2, manager.findFirstCompletelyVisibleItemPosition());
      assertSame("paging from a card must not open its editor", pager, pager(root));
      drag(root, pager, 0.15f, 0.85f, 0.6f, 0.6f);
      assertEquals(1, manager.findFirstCompletelyVisibleItemPosition());
      assertTrue("the pager's side gutter belongs to the board, not the column", column.getLeft() > 0);
      assertSame("a horizontal drag must not open a card", pager, pager(root));
      float sideGutter = 0.75f * column.getLeft() / pager.getWidth();
      drag(root, pager, sideGutter, sideGutter + 0.7f, 0.6f, 0.6f);
      assertEquals("horizontal swipes starting beside a column also page", 0, manager.findFirstCompletelyVisibleItemPosition());
      swipe(root, pager, true);
      java.io.File image = new java.io.File(System.getProperty("spool.ui.artifacts"), "kanban-ready-360.png");
      image.getParentFile().mkdirs();
      android.graphics.Bitmap bitmap = android.graphics.Bitmap.createBitmap(360, 800, android.graphics.Bitmap.Config.ARGB_8888);
      root.draw(new android.graphics.Canvas(bitmap));
      try (java.io.FileOutputStream output = new java.io.FileOutputStream(image)) {
        assertTrue(bitmap.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, output));
      } finally {
        bitmap.recycle();
      }
      swipe(root, pager, false);
      assertEquals("swipe back returns to the previous column", 0, manager.findFirstCompletelyVisibleItemPosition());
      swipe(root, pager, true);
      JSONObject state = window.navigationState();
      window.dismiss();
      NativeTaskWorkspace restored = new NativeTaskWorkspace(ui, "project-one", "owner", "Example",
          "kanban", (path, done) -> done.done(board, null), (path, input, done) -> {});
      restored.restoreNavigation(state);
      restored.show();
      View restoredRoot = restored.getWindow().getDecorView();
      layout(restoredRoot, 360, 800);
      NativeKanbanPager restoredPager = pager(restoredRoot);
      androidx.recyclerview.widget.LinearLayoutManager restoredManager =
          (androidx.recyclerview.widget.LinearLayoutManager) restoredPager.getLayoutManager();
      assertEquals(1, restoredManager.findFirstCompletelyVisibleItemPosition());
      layout(restoredRoot, 500, 800);
      assertEquals("resizing preserves a single full-width column", restoredPager.getWidth(), restoredManager.findViewByPosition(1).getWidth());
      assertEquals(1, restoredManager.findFirstCompletelyVisibleItemPosition());
      restored.dismiss();
    }
  }

  private TextView text(View root, String value) {
    if (root instanceof TextView && ((TextView) root).getText().toString().equals(value))
      return (TextView) root;
    if (root instanceof ViewGroup)
      for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
        TextView found = text(((ViewGroup) root).getChildAt(i), value);
        if (found != null) return found;
      }
    return null;
  }

  @Test
  public void planningOnlyDraftAndReadyColumnsCreateItemsWithTheirDefaults() throws Exception {
    RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      List<String> states = List.of("draft", "ready", "running", "review", "done");
      for (int index = 0; index < states.size(); index++) {
        String state = states.get(index);
        JSONObject collection = new JSONObject().put("id", "delivery").put("name", "Delivery");
        JSONObject board = new JSONObject().put("can_edit", true)
            .put("items", new JSONArray()).put("collections", new JSONArray().put(collection)).put("views", new JSONArray());
        List<JSONObject> writes = new ArrayList<>();
        NativeTaskWorkspace window = new NativeTaskWorkspace(ui, "project-one", "owner", "Example",
            "kanban", (path, done) -> done.done(board, null), (path, input, done) -> writes.add(input));
        window.restoreNavigation(new JSONObject().put("kanban_group", state).put("collection", "delivery"));
        window.show();
        View root = window.getWindow().getDecorView();
        layout(root, 360, 800);
        NativeKanbanPager pager = pager(root);
        View page = pager.getLayoutManager().findViewByPosition(index);
        View add = description(page, "Add item");
        if (index < 2) {
          assertNotNull("Draft/Ready must offer column creation", add);
          assertTrue(add.isEnabled());
          tap(root, add);
          layout(root, 360, 800);
          NativeSelect status = (NativeSelect) description(root, "Status");
          assertNotNull(status);
          assertEquals(state, status.value());
          status.requestRectangleOnScreen(new android.graphics.Rect(0, 0, status.getWidth(), status.getHeight()), true);
          status.open(false);
          assertNotNull(text(ui.activePopover.content, "Draft"));
          assertNotNull(text(ui.activePopover.content, "Ready"));
          assertNull(text(ui.activePopover.content, "Completed"));
          assertNull(text(ui.activePopover.content, "Working"));
          assertNull(text(ui.activePopover.content, "Awaiting review"));
          ui.dismissMenus();
          field(root, "Title").setText("Created from " + state);
          button(root, "Save").performClick();
          assertEquals(1, writes.size());
          assertEquals(state, writes.get(0).optString("status"));
          assertEquals("owner", writes.get(0).optString("assignee"));
          assertEquals("delivery", writes.get(0).optJSONArray("collections").optString(0));
        } else assertNull("execution/review/completion columns must not offer creation", add);
        window.dismiss();
      }
    }
  }

  @Test
  public void planningAssigneesDisplayNamesAndSaveUserIDsAfterProfilesArrive() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      JSONObject assigned = new JSONObject().put("id", "assigned-item").put("title", "Assigned card")
          .put("status", "draft").put("priority", "P1").put("assignee", "100000002");
      JSONObject board = new JSONObject().put("can_edit", true)
          .put("items", new JSONArray().put(assigned)).put("collections", new JSONArray()).put("views", new JSONArray());
      java.util.concurrent.atomic.AtomicReference<NativeFileBrowser.Completion> profileReply = new java.util.concurrent.atomic.AtomicReference<>();
      List<JSONObject> writes = new ArrayList<>();
      NativeTaskWorkspace window = new NativeTaskWorkspace(ui, "project-one", "100000001", "Example",
          "kanban", (path, done) -> {
            if (path.equals("/api/profiles")) profileReply.set(done);
            else done.done(board, null);
          }, (path, input, done) -> {
            writes.add(input);
            try {
              JSONObject saved = new JSONObject(input.toString()).put("id", "new-item-" + writes.size());
              board.getJSONArray("items").put(saved);
              done.done(saved, null);
            } catch (JSONException error) {
              done.done(null, error);
            }
          });
      window.show();
      View root = window.getWindow().getDecorView();
      layout(root, 500, 800);
      description(root, "Add item").performClick();
      EditText title = field(root, "Title");
      title.setText("Keep this draft");
      NativeSelect assignee = (NativeSelect) description(root, "Assignee");
      assertEquals("100000001", assignee.value());
      assertNotNull(text(assignee, "Assigned to me"));
      JSONArray people = new JSONArray()
          .put(new JSONObject().put("id", "100000001").put("nickname", "Owner"))
          .put(new JSONObject().put("id", "100000002").put("nickname", "Reviewer")
              .put("source_server_id", "office").put("source_server_name", "Office"));
      profileReply.get().done(new JSONObject().put("people", people), null);
      assertSame("loading profiles must preserve the form", title, field(root, "Title"));
      assertEquals("Keep this draft", title.getText().toString());
      assertNotNull(text(assignee, "Owner"));
      assignee.open(false);
      assertNotNull(text(ui.activePopover.content, "Unassigned"));
      assertNotNull(text(ui.activePopover.content, "Reviewer · Office"));
      ((View) text(ui.activePopover.content, "Reviewer · Office").getParent()).performClick();
      assertEquals("100000002", assignee.value());
      assertNotNull(text(assignee, "Reviewer · Office"));
      button(root, "Save").performClick();
      assertEquals("100000002", writes.get(0).getString("assignee"));
      layout(root, 500, 800);
      assertNotNull(text(root, "Reviewer · Office"));
      description(root, "Table").performClick();
      assertNotNull(text(root, "Assigned card"));
      assertNotNull(text(root, "Reviewer · Office"));
      description(root, "Add item").performClick();
      assignee = (NativeSelect) description(root, "Assignee");
      assignee.open(false);
      ((View) text(ui.activePopover.content, "Unassigned").getParent()).performClick();
      field(root, "Title").setText("Unassigned card");
      button(root, "Save").performClick();
      assertEquals("", writes.get(1).getString("assignee"));
      window.dismiss();
    }
  }

  @Test
  public void planningReadOnlyExplainsWhyAddCannotBeTapped() throws Exception {
    RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      JSONObject board = new JSONObject().put("can_edit", false)
          .put("items", new JSONArray()).put("collections", new JSONArray()).put("views", new JSONArray());
      NativeTaskWorkspace window = new NativeTaskWorkspace(ui, "project-one", "viewer", "Example",
          "kanban", (path, done) -> done.done(board, null),
          (path, input, done) -> fail("viewers must not be able to add an item"));
      window.show();
      View root = window.getWindow().getDecorView();
      layout(root, 360, 800);
      assertNotNull(text(root, "Read-only"));
      View add = description(root, "Add item");
      assertNotNull(add);
      assertFalse(add.isEnabled());
      tap(root, add);
      assertNull(field(root, "Title"));
      window.dismiss();
    }
  }

  @Test
  @org.robolectric.annotation.GraphicsMode(org.robolectric.annotation.GraphicsMode.Mode.NATIVE)
  public void planningTableUsesVisibleColumnsAndGlobalSortAndRestoresFilters() throws Exception {
    RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      JSONArray items = new JSONArray();
      for (String title : List.of("Zulu item", "Alpha item", "Archived item"))
        items.put(new JSONObject().put("id", title).put("title", title)
            .put("status", title.startsWith("Zulu") ? "draft" : "ready")
            .put("priority", "P1").put("assignee", "owner").put("task_id", "task-123456789")
            .put("archived", title.startsWith("Archived"))
            .put("labels", new JSONArray()).put("collections", new JSONArray().put("delivery")));
      JSONObject view = new JSONObject().put("id", "view-one").put("name", "Delivery table")
          .put("type", "table").put("search", "item").put("priority", "P1").put("assignee", "owner")
          .put("sort_by", "title").put("group_by", "status")
          .put("collections", new JSONArray().put("delivery"))
          .put("columns", new JSONArray(List.of("title", "priority", "task")));
      JSONObject board = new JSONObject().put("can_edit", true).put("items", items)
          .put("views", new JSONArray().put(view)).put("collections", new JSONArray());
      List<String> reads = new ArrayList<>();
      NativeFileBrowser.Read read = (path, done) -> { reads.add(path); done.done(board, null); };
      NativeTaskWorkspace window = new NativeTaskWorkspace(ui, "project-one", "owner", "Example", "kanban", read, (path, value, done) -> {});
      window.show();
      View root = window.getWindow().getDecorView();
      layout(root, 360, 800);
      description(root, "Collections").performClick();
      button(root, "Delivery table").performClick();
      layout(root, 360, 800);
      android.net.Uri request = android.net.Uri.parse(reads.get(reads.size() - 1));
      assertEquals("delivery", request.getQueryParameter("collections"));
      assertEquals("item", request.getQueryParameter("search"));
      assertEquals("P1", request.getQueryParameter("priority"));
      assertEquals("owner", request.getQueryParameter("assignee"));
      assertNull(text(root, "Archived item"));
      assertNotNull(button(root, "Title"));
      assertNotNull(button(root, "Tasks"));
      assertNull(button(root, "Status"));
      assertNotNull(text(root, "task-123"));
      int[] alpha = new int[2], zulu = new int[2];
      text(root, "Alpha item").getLocationInWindow(alpha);
      text(root, "Zulu item").getLocationInWindow(zulu);
      assertTrue("table sorting must span all status groups", alpha[1] < zulu[1]);
      button(root, "Title").performClick();
      layout(root, 360, 800);
      text(root, "Alpha item").getLocationInWindow(alpha);
      text(root, "Zulu item").getLocationInWindow(zulu);
      assertTrue("the column header toggles descending order", zulu[1] < alpha[1]);
      description(root, "Visible columns").performClick();
      checkbox(root, "Priority").setChecked(false);
      checkbox(root, "Status").setChecked(true);
      button(root, "Apply").performClick();
      layout(root, 360, 800);
      assertNull(button(root, "Priority"));
      assertNotNull(button(root, "Status"));
      description(root, "Collections").performClick();
      button(root, "Awaiting my review").performClick();
      request = android.net.Uri.parse(reads.get(reads.size() - 1));
      assertEquals("true", request.getQueryParameter("awaiting_review"));
      JSONObject state = window.navigationState();
      window.dismiss();
      NativeTaskWorkspace restored = new NativeTaskWorkspace(ui, "project-one", "owner", "Example", "kanban", read, (path, value, done) -> {});
      restored.restoreNavigation(state);
      restored.show();
      layout(restored.getWindow().getDecorView(), 360, 800);
      assertNotNull(button(restored.getWindow().getDecorView(), "Status"));
      request = android.net.Uri.parse(reads.get(reads.size() - 1));
      assertEquals("true", request.getQueryParameter("awaiting_review"));
      assertEquals("delivery", request.getQueryParameter("collections"));
      assertEquals("P1", request.getQueryParameter("priority"));
      assertEquals("item", request.getQueryParameter("search"));
      restored.dismiss();
    }
  }

  @Test
  public void planningCardReordersTheFilteredViewAndUsesTheRefreshedVersion() throws Exception {
    RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      JSONArray items = new JSONArray();
      for (String id : List.of("zulu", "hidden", "alpha"))
        items.put(new JSONObject().put("id", id).put("title", id).put("status", "draft")
            .put("priority", id.equals("hidden") ? "P2" : "P1").put("labels", new JSONArray())
            .put("collections", new JSONArray()));
      JSONObject view = new JSONObject().put("id", "view-one").put("name", "Priority view")
          .put("version", 4).put("type", "kanban").put("priority", "P1").put("sort_by", "title");
      JSONObject board = new JSONObject().put("can_edit", true).put("items", items)
          .put("views", new JSONArray().put(view)).put("collections", new JSONArray());
      List<JSONObject> writes = new ArrayList<>();
      NativeTaskWorkspace window = new NativeTaskWorkspace(ui, "project-one", "owner", "Example", "kanban",
          (path, done) -> done.done(board, null), (path, value, done) -> {
            writes.add(value);
            try {
              JSONObject saved = new JSONObject(value.toString()).put("version", value.getInt("version") + 1);
              board.put("views", new JSONArray().put(saved));
              done.done(saved, null);
            } catch (JSONException error) { throw new AssertionError(error); }
          });
      window.show();
      View root = window.getWindow().getDecorView();
      layout(root, 360, 800);
      description(root, "Collections").performClick();
      button(root, "Priority view").performClick();
      layout(root, 360, 800);
      assertNull(text(root, "hidden"));
      description(root, "Move down").performClick();
      assertEquals(1, writes.size());
      assertEquals("manual", writes.get(0).getString("sort_by"));
      assertEquals("[\"zulu\",\"alpha\"]", writes.get(0).getJSONArray("order").toString());
      assertEquals(4, writes.get(0).getInt("version"));
      layout(root, 360, 800);
      description(root, "Move down").performClick();
      assertEquals(2, writes.size());
      assertEquals(5, writes.get(1).getInt("version"));
      assertEquals("[\"alpha\",\"zulu\"]", writes.get(1).getJSONArray("order").toString());
      window.dismiss();
    }
  }

  private EditText field(View root, String hint) {
    if (root instanceof EditText && hint.equals(String.valueOf(((EditText) root).getHint())))
      return (EditText) root;
    if (root instanceof ViewGroup)
      for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
        EditText found = field(((ViewGroup) root).getChildAt(i), hint);
        if (found != null) return found;
      }
    return null;
  }

  private CheckBox checkbox(View root, String label) {
    if (root instanceof CheckBox && ((CheckBox) root).getText().toString().equals(label)) return (CheckBox) root;
    if (root instanceof ViewGroup)
      for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
        CheckBox found = checkbox(((ViewGroup) root).getChildAt(i), label);
        if (found != null) return found;
      }
    return null;
  }

  private Button button(View root, String label) {
    if (root instanceof Button && !(root instanceof android.widget.CompoundButton)
        && ((Button) root).getText().toString().equals(label))
      return (Button) root;
    if (root instanceof ViewGroup)
      for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
        Button found = button(((ViewGroup) root).getChildAt(i), label);
        if (found != null) return found;
      }
    return null;
  }

  private JSONObject task() throws Exception {
    return new JSONObject()
        .put("id", "task-one")
        .put("project_id", "project-one")
        .put("version", 7)
        .put("status", "review")
        .put(
            "spec",
            new JSONObject()
                .put("title", "Fix cancellation")
                .put("description", "Frozen requirement")
                .put("acceptance", "No cross-task cancellation")
                .put("stage_bots", new JSONObject()))
        .put(
            "review",
            new JSONObject()
                .put("id", "review-one")
                .put("commit", "fixed-sha")
                .put("checks", new JSONArray()))
        .put("available_actions", new JSONArray().put("request_changes").put("approve_and_merge").put("revise").put("change_bot"));
  }

  @Test
  public void nativeReviewRejectsWithFeedbackAndExactVersion() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      JSONObject task = task();
      List<JSONObject> writes = new ArrayList<>();
      NativeFileBrowser.Read read =
          (path, done) -> {
            try {
              if (path.split("\\?")[0].endsWith("/tasks"))
                done.done(new JSONObject().put("items", new JSONArray().put(task)), null);
              else if (path.endsWith("/task-one")) done.done(task, null);
              else if (path.endsWith("/diff"))
                done.done(new JSONObject().put("diff", "+fixed"), null);
              else done.done(new JSONObject().put("items", new JSONArray()), null);
            } catch (Exception e) {
              done.done(null, e);
            }
          };
      NativeTaskWorkspace window =
          new NativeTaskWorkspace(
              ui,
              "project-one",
              "owner",
              "Example",
              "tasks",
              read,
              (path, body, done) -> {
                writes.add(body);
                done.done(task, null);
              });
      window.show();
      Shadows.shadowOf(Looper.getMainLooper()).idle();
      View root = window.getWindow().getDecorView();
      assertNotNull(description(root, "Fix cancellation · Awaiting review"));
      description(root, "Fix cancellation · Awaiting review").performClick();
      layout(root, 360, 800);
      assertNotNull(text(root, "Approve and merge"));
      assertNull(button(root, "Revise requirements"));
      description(root, "More").performClick();
      assertNotNull(text(ui.activePopover.content, "Change Bot"));
      ((View) text(ui.activePopover.content, "Revise requirements").getParent()).performClick();
      assertNotNull(field(root, "Title"));
      button(root, "Back").performClick();
      assertFalse(button(root, "Request changes and continue").isEnabled());
      field(root, "Describe the changes needed").setText("Cover cancellation across tasks");
      assertTrue(button(root, "Request changes and continue").isEnabled());
      button(root, "Request changes and continue").performClick();
      Shadows.shadowOf(Looper.getMainLooper()).idle();
      assertEquals(1, writes.size());
      assertEquals("request_changes", writes.get(0).getString("action"));
      assertEquals(7, writes.get(0).getInt("version"));
      assertEquals("review-one", writes.get(0).getString("review_id"));
      assertEquals("fixed-sha", writes.get(0).getString("commit"));
      assertFalse(writes.get(0).getBoolean("pause"));
      window.dismiss();
      assertFalse(window.isShowing());
    }
  }

  private ScrollView enclosingScroll(View view) {
    for (android.view.ViewParent parent = view.getParent(); parent != null; parent = parent.getParent())
      if (parent instanceof ScrollView) return (ScrollView) parent;
    return null;
  }

  private void screenshot(View root, String name) throws Exception {
    java.io.File image = new java.io.File(System.getProperty("spool.ui.artifacts"), name + ".png");
    image.getParentFile().mkdirs();
    android.graphics.Bitmap bitmap = android.graphics.Bitmap.createBitmap(root.getWidth(), root.getHeight(), android.graphics.Bitmap.Config.ARGB_8888);
    root.draw(new android.graphics.Canvas(bitmap));
    try (java.io.FileOutputStream output = new java.io.FileOutputStream(image)) {
      assertTrue(bitmap.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, output));
    } finally { bitmap.recycle(); }
  }

  @Test
  @org.robolectric.annotation.GraphicsMode(org.robolectric.annotation.GraphicsMode.Mode.NATIVE)
  public void taskLayoutKeepsTabsAndReviewFooterOutsideReadingScroll() throws Exception {
    for (int width : new int[] {360, 500, 1024}) for (boolean dark : new boolean[] {false, true}) {
      RuntimeEnvironment.setQualifiers("w" + width + "dp-h800dp-mdpi");
      try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
        NativeUi ui = new NativeUi(controller.get(), dark, "zh-CN");
        JSONObject task = task().put("result", "## 修复结果\n\n取消操作仅影响当前任务，其他任务继续运行。\n\n" + "执行记录与验证结果。\n\n".repeat(30));
        task.getJSONObject("spec").put("title", "修复任务取消时的状态同步").put("target", "main");
        JSONObject page = new JSONObject().put("items", new JSONArray().put(task));
        JSONObject diff = new JSONObject().put("diff", "+ 取消操作仅影响当前任务");
        NativeTaskWorkspace window = new NativeTaskWorkspace(ui, "project-one", "owner", "Spool", "tasks", (path, done) -> {
          if (path.split("\\?")[0].endsWith("/tasks")) done.done(page, null);
          else if (path.endsWith("/task-one")) done.done(task, null);
          else if (path.endsWith("/diff")) done.done(diff, null);
          else done.done(new JSONObject(), null);
        }, (path, input, done) -> {});
        window.show();
        View root = window.getWindow().getDecorView();
        layout(root, width, 800);
        String tag = width + (dark ? "-dark" : "-light");
        screenshot(root, "tasks-list-" + tag);
        description(root, "修复任务取消时的状态同步 · " + ui.t("Awaiting review")).performClick();
        layout(root, width, 800);
        EditText feedback = field(root, ui.t("Describe the changes needed"));
        Button approve = button(root, ui.t("Approve and merge"));
        ScrollView footer = enclosingScroll(feedback);
        TextView result = text(root, ui.t("Review history"));
        ScrollView reading = enclosingScroll(result);
        assertNotNull(reading);
        assertNotSame("review actions must stay outside the reading scroll", reading, footer);
        assertNull("tabs must stay outside both scroll areas", enclosingScroll(button(root, ui.t("Requirements"))));
        assertTrue(reading.canScrollVertically(1));
        int[] before = new int[2], after = new int[2];
        approve.getLocationInWindow(before);
        reading.scrollTo(0, 300);
        approve.getLocationInWindow(after);
        assertArrayEquals("reading content must not move the footer", before, after);
        reading.scrollTo(0, 0);
        screenshot(root, "tasks-review-" + tag);
        if (width == 360) {
          feedback.setText("请补充并发任务取消的回归验证。");
          layout(root, width, 460); // Available window after the keyboard opens.
          assertTrue("short windows retain a reading area", reading.getHeight() >= 80);
          assertTrue("the footer is bounded in short windows", footer.getHeight() < 230);
          footer.fullScroll(View.FOCUS_DOWN);
          layout(root, width, 460);
          android.graphics.Rect visible = new android.graphics.Rect();
          assertTrue("primary actions remain reachable with the IME open", approve.getGlobalVisibleRect(visible));
          screenshot(root, "tasks-keyboard-" + tag);
        }
        if (width == 1024) assertTrue("wide Android keeps task navigation beside detail",
            description(root, "修复任务取消时的状态同步 · " + ui.t("Awaiting review")).isShown());
        window.dismiss();
      }
    }
  }

  @Test
  public void reviewDraftSurvivesTabsRefreshFailureAndPendingSubmission() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      JSONObject task = task();
      JSONObject page = new JSONObject().put("items", new JSONArray().put(task));
      List<JSONObject> writes = new ArrayList<>();
      List<NativeFileBrowser.Completion> replies = new ArrayList<>();
      NativeTaskWorkspace window = new NativeTaskWorkspace(ui, "project-one", "owner", "Example", "tasks", (path, done) -> {
        if (path.endsWith("/task-one")) done.done(task, null);
        else done.done(page, null);
      }, (path, input, done) -> { writes.add(input); replies.add(done); });
      window.selectTask("task-one");
      window.show();
      View root = window.getWindow().getDecorView();
      EditText feedback = field(root, "Describe the changes needed");
      feedback.setText("Cover cancellation across tasks");
      checkbox(root, "Pause after requesting changes").setChecked(true);
      button(root, "Requirements").performClick();
      assertSame("tab changes preserve the native input and cursor", feedback, field(root, "Describe the changes needed"));
      task.put("version", 8).put("phase", "updated");
      refreshTasks();
      assertSame("polling preserves the active feedback field", feedback, field(root, "Describe the changes needed"));
      assertTrue(checkbox(root, "Pause after requesting changes").isChecked());
      button(root, "Request changes and continue").performClick();
      button(root, "Request changes and continue").performClick();
      assertEquals("pending decisions can only be submitted once", 1, writes.size());
      assertEquals(8, writes.get(0).getInt("version"));
      assertTrue(writes.get(0).getBoolean("pause"));
      assertFalse(feedback.isEnabled());
      button(root, "Result").performClick();
      replies.get(0).done(null, new Exception("Review could not be saved"));
      assertNotNull(text(root, "Review could not be saved"));
      assertEquals("Cover cancellation across tasks", feedback.getText().toString());
      assertTrue(feedback.isEnabled());
      button(root, "Request changes and continue").performClick();
      assertEquals(2, writes.size());
      replies.get(1).done(task, null);
      assertEquals("", field(root, "Describe the changes needed").getText().toString());
      assertFalse(button(root, "Request changes and continue").isEnabled());
      window.dismiss();
    }
  }

  @Test
  public void runningTaskPollsForApprovalsAndAnswersWithoutLeavingExecution() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      JSONObject task = task().put("status", "running").put("run_id", "run-one");
      JSONObject turn = new JSONObject().put("id", "turn-one").put("status", "running");
      JSONObject chat = new JSONObject().put("id", "session-one").put("can_control", true)
          .put("turns", new JSONArray().put(turn));
      JSONObject execution = new JSONObject().put("session", chat);
      List<String> paths = new ArrayList<>(), opened = new ArrayList<>();
      List<JSONObject> inputs = new ArrayList<>();
      List<NativeFileBrowser.Completion> writes = new ArrayList<>();
      NativeTaskWorkspace window = new NativeTaskWorkspace(ui, "project-one", "owner", "Example",
          "tasks", (path, done) -> {
            if (path.endsWith("/task-one")) done.done(task, null);
            else if (path.contains("/execution")) done.done(execution, null);
            else done.done(new JSONObject(), null);
          }, (path, input, done) -> { paths.add(path); inputs.add(input); writes.add(done); });
      window.openSession = opened::add;
      window.restoreNavigation(new JSONObject().put("selected", "task-one"));
      window.show();
      View root = window.getWindow().getDecorView();
      assertNotNull(button(root, "Open session"));
      assertNull(button(root, "Allow once"));

      JSONObject approval = new JSONObject().put("id", "approval-one").put("title", "Review this command");
      turn.put("pending_approval", approval);
      refreshTasks();
      assertNotNull(text(root, "Approval required"));
      button(root, "Allow once").performClick();
      assertFalse(button(root, "Allow once").isEnabled());
      assertEquals(List.of("/api/chats/session-one/approvals"), paths);
      assertEquals("approval-one", inputs.get(0).getString("id"));
      assertEquals("turn-one", inputs.get(0).getString("turn_id"));
      assertEquals("allow", inputs.get(0).getString("decision"));
      assertTrue(inputs.get(0).getBoolean("allow"));
      writes.get(0).done(new JSONObject(), null);
      assertNotNull(text(root, "Decision sent"));
      assertFalse("an acknowledged decision cannot be sent twice while the snapshot lags",
          button(root, "Allow once").isEnabled());

      JSONObject question = new JSONObject().put("id", "question-one").put("kind", "input")
          .put("title", "Pick an output file")
          .put("fields", new JSONArray().put(new JSONObject().put("name", "filename")
              .put("label", "File name").put("type", "string").put("required", true)))
          .put("decisions", new JSONArray().put(NativeApprovalActions.choice("submit", "Submit", "submit")));
      turn.put("pending_approval", question);
      refreshTasks();
      assertNotNull(text(root, "Your input is needed"));
      field(root, "File name").setText("notes.txt");
      refreshTasks();
      assertEquals("notes.txt", field(root, "File name").getText().toString());
      button(root, "Submit").performClick();
      assertEquals("question-one", inputs.get(1).getString("id"));
      assertEquals("submit", inputs.get(1).getString("decision"));
      assertEquals("notes.txt", inputs.get(1).getJSONObject("content").getString("filename"));
      writes.get(1).done(null, new IllegalArgumentException("Try again"));
      assertNotNull(text(root, "Try again"));
      assertTrue(button(root, "Submit").isEnabled());
      assertEquals("notes.txt", field(root, "File name").getText().toString());
      button(root, "Submit").performClick();
      turn.remove("pending_approval");
      writes.get(2).done(new JSONObject(), null);
      assertNull(button(root, "Submit"));
      assertTrue(window.isShowing());

      turn.put("pending_approval", approval);
      chat.put("can_control", false);
      refreshTasks();
      assertNotNull(text(root, "Read-only"));
      assertNull(button(root, "Allow once"));
      assertNull(button(root, "Deny"));
      turn.put("status", "completed");
      refreshTasks();
      assertNull(text(root, "Read-only"));
      button(root, "Open session").performClick();
      assertEquals(List.of("session-one"), opened);
      assertFalse(window.isShowing());
    }
  }

  @Test
  public void taskPollingRebuildsLoadedPagesAndDropsObsoleteFilterResponses() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      List<String> reads = new ArrayList<>();
      List<NativeFileBrowser.Completion> replies = new ArrayList<>();
      NativeTaskWorkspace window = new NativeTaskWorkspace(ui, "project-one", "owner", "Example",
          "tasks", (path, done) -> {
            if (path.startsWith("/api/projects/project-one/tasks?")) {
              reads.add(path);
              replies.add(done);
            } else done.done(new JSONObject(), null);
          }, (path, input, done) -> {});
      window.show();
      View root = window.getWindow().getDecorView();
      String initial = reads.get(0);
      replies.get(0).done(taskPage("Initial page 1", "gone cursor"), null);
      button(root, "Show more").performClick();
      assertEquals(initial, reads.get(1));
      replies.get(1).done(taskPage("Initial page 1", "gone cursor"), null);
      assertEquals(initial + "&after=gone%20cursor", reads.get(2));
      replies.get(2).done(taskPage("Initial page 2", ""), null);
      assertNotNull(text(root, "Initial page 2"));

      refreshTasks();
      assertEquals(initial, reads.get(3));
      replies.get(3).done(taskPage("New page 1", "fresh cursor"), null);
      assertEquals(initial + "&after=fresh%20cursor", reads.get(4));
      JSONObject overlap = taskPage("New page 2", "tail cursor");
      overlap.getJSONArray("items").put(taskPage("New page 1", "").getJSONArray("items")
          .getJSONObject(0).put("spec", new JSONObject().put("title", "Repeated task")));
      replies.get(4).done(overlap, null);
      assertNull(text(root, "Initial page 2"));
      assertNotNull(text(root, "New page 1"));
      assertNotNull(text(root, "New page 2"));
      assertNull(text(root, "Repeated task"));

      refreshTasks();
      replies.get(5).done(taskPage("Racing page 1", "racing cursor"), null);
      assertEquals(initial + "&after=racing%20cursor", reads.get(6));
      Button staleMore = button(root, "Show more");
      EditText search = field(root, "Search tasks");
      search.setText("filtered");
      search.onEditorAction(android.view.inputmethod.EditorInfo.IME_ACTION_SEARCH);
      assertTrue(reads.get(7).contains("search=filtered"));
      staleMore.performClick();
      replies.get(7).done(taskPage("Filtered page", "filtered cursor"), null);
      replies.get(6).done(taskPage("Racing page 2", "unexpected cursor"), null);
      assertEquals(8, reads.size());
      assertNull(text(root, "Racing page 2"));
      assertNotNull(text(root, "Filtered page"));
      assertNotNull(button(root, "Show more"));
      refreshTasks();
      assertEquals(reads.get(7), reads.get(8));
      replies.get(8).done(taskPage("Filtered page", "filtered cursor"), null);
      assertEquals("new filters start at one page", 9, reads.size());
      window.dismiss();
    }
  }

  private static JSONObject taskPage(String title, String next) throws JSONException {
    JSONObject row = new JSONObject().put("id", title).put("project_id", "project-one")
        .put("spec", new JSONObject().put("title", title));
    return new JSONObject().put("items", new JSONArray().put(row)).put("next_cursor", next);
  }

  private static void refreshTasks() {
    Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(3));
  }

  @Test
  public void projectSettingsShowAndSaveZeroRunTimeout() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      String endpoint = "/api/projects/project-one/task-config";
      JSONObject config = new JSONObject().put("owner_id", "owner");
      List<JSONObject> writes = new ArrayList<>();
      NativeTaskWorkspace window = new NativeTaskWorkspace(ui, "project-one", "owner", "Example",
          "tasks", (path, done) -> done.done(path.equals(endpoint) ? config : new JSONObject(), null),
          (path, input, done) -> {
            assertEquals(endpoint, path);
            writes.add(input);
            done.done(input, null);
          });
      window.show();
      View root = window.getWindow().getDecorView();
      description(root, "Task settings").performClick();
      EditText timeout = field(root, "Run time limit (seconds; 0 = unlimited)");
      assertNotNull(timeout);
      assertEquals("0", timeout.getText().toString());
      config.put("run_timeout_seconds", 120);
      button(root, "Back").performClick();
      description(root, "Task settings").performClick();
      timeout = field(root, "Run time limit (seconds; 0 = unlimited)");
      assertEquals("120", timeout.getText().toString());
      Button save = button(root, "Save task settings");
      assertNotNull(text(root, "Repository branches"));
      assertNotNull(text(root, "Review and execution"));
      assertNotNull(text(root, "Validation checks"));
      assertNotNull(text(root, "Task permissions"));
      for (android.view.ViewParent parent = save.getParent(); parent != null; parent = parent.getParent())
        assertFalse("save must remain outside the scrolling form", parent instanceof ScrollView);
      timeout.setText("2147483648");
      save.performClick();
      assertTrue("overflow must not remove an existing timeout", writes.isEmpty());
      timeout.setText("0");
      save.performClick();
      assertEquals(1, writes.size());
      assertEquals(0, writes.get(0).getInt("run_timeout_seconds"));
      window.dismiss();
    }
  }

  @Test
  public void projectAssistantRestrictionsRestoreStagesAndUseTheSameDefaultsWhenEnabled() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      String endpoint = "/api/projects/project-one/task-config";
      JSONObject bot = new JSONObject().put("id", "assistant").put("name", "Developer")
          .put("backend", "codex").put("roles", new JSONArray(List.of("work", "review")));
      for (Object bindings : List.of(JSONObject.NULL, new JSONArray(), new JSONArray().put(
          new JSONObject().put("bot_id", "assistant").put("roles", new JSONArray(List.of("work")))))) {
        JSONObject config = new JSONObject().put("owner_id", "owner").put("bot_bindings", bindings);
        List<JSONObject> writes = new ArrayList<>();
        NativeTaskWorkspace window = new NativeTaskWorkspace(ui, "project-one", "owner", "Example",
            "tasks", (path, done) -> {
              try {
                done.done(path.equals(endpoint) ? config : path.equals("/api/bots")
                    ? new JSONObject().put("items", new JSONArray().put(bot)) : new JSONObject(), null);
              } catch (Exception error) { done.done(null, error); }
            }, (path, input, done) -> { writes.add(input); done.done(input, null); });
        window.show();
        try {
          View root = window.getWindow().getDecorView();
          description(root, "Task settings").performClick();
          CheckBox restrict = (CheckBox) text(root, "Limit to selected assistants");
          CheckBox work = (CheckBox) text(root, "Development Bot");
          CheckBox review = (CheckBox) text(root, "Review Bot");
          CheckBox merge = (CheckBox) text(root, "Merge Bot");
          assertEquals(bindings != JSONObject.NULL, restrict.isChecked());
          if (bindings instanceof JSONArray) {
            assertEquals(((JSONArray) bindings).length() > 0, work.isChecked());
            assertFalse(review.isChecked());
          }
          if (restrict.isChecked()) restrict.performClick();
          restrict.performClick();
          assertTrue(work.isChecked());
          assertTrue(review.isChecked());
          assertFalse(merge.isChecked());
          assertFalse(merge.isEnabled());
          review.performClick();
          button(root, "Save task settings").performClick();
          JSONArray saved = writes.get(0).getJSONArray("bot_bindings");
          assertEquals(1, saved.length());
          assertEquals("assistant", saved.getJSONObject(0).getString("bot_id"));
          assertEquals("[\"work\"]", saved.getJSONObject(0).getJSONArray("roles").toString());
        } finally { window.dismiss(); }
      }
    }
  }

  @Test
  public void projectSettingsAllowEachListedAdminToSaveWithoutWritingAssignments() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      JSONObject config = new JSONObject().put("owner_id", "legacy-owner")
          .put("admin_ids", new JSONArray(List.of("first-admin", "second-admin")))
          .put("version", 7).put("remote", "origin");
      for (String account : List.of("first-admin", "second-admin")) {
        List<JSONObject> writes = new ArrayList<>();
        NativeTaskWorkspace window = openTaskSettings(ui, account, config, writes);
        try {
          View root = window.getWindow().getDecorView();
          assertNull(account, text(root, "Read-only"));
          NativeSelect remote = (NativeSelect) description(root, "Remote");
          assertEquals(account, "origin", remote.value());
          layout(root, 500, 1000);
          remote.open(false);
          ((View) text(ui.activePopover.content, "mirror").getParent()).performClick();
          button(root, "Save task settings").performClick();
          assertEquals(account, 1, writes.size());
          JSONObject saved = writes.get(0);
          assertEquals("mirror", saved.getString("remote"));
          assertEquals(7, saved.getInt("version"));
          assertFalse(saved.has("admin_ids"));
          assertFalse(saved.has("owner_id"));
        } finally {
          window.dismiss();
        }
      }
    }
  }

  @Test
  public void projectSettingsDoNotUseLegacyOwnerWhenAdminListIsPresent() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      for (JSONArray admins : List.of(new JSONArray().put("another-admin"), new JSONArray())) {
        JSONObject config = new JSONObject().put("owner_id", "legacy-owner")
            .put("admin_ids", admins);
        assertReadOnlyTaskSettings(ui, "legacy-owner", config);
      }
    }
  }

  @Test
  public void projectSettingsFallBackToLegacyOwnerForMissingOrNullAdminList() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      JSONObject config = new JSONObject().put("owner_id", "legacy-owner");
      for (JSONObject value : List.of(config, new JSONObject(config.toString())
          .put("admin_ids", JSONObject.NULL))) {
        NativeTaskWorkspace window = openTaskSettings(ui, "legacy-owner", value, new ArrayList<>());
        try {
          View root = window.getWindow().getDecorView();
          assertNull(text(root, "Read-only"));
          assertNotNull(button(root, "Save task settings"));
        } finally {
          window.dismiss();
        }
        assertReadOnlyTaskSettings(ui, "another-user", value);
      }
    }
  }

  private NativeTaskWorkspace openTaskSettings(
      NativeUi ui, String account, JSONObject config, List<JSONObject> writes) {
    String endpoint = "/api/projects/project-one/task-config";
    NativeTaskWorkspace window = new NativeTaskWorkspace(ui, "project-one", account, "Example",
        "tasks", (path, done) -> {
          try {
            done.done(path.equals(endpoint) ? config : path.contains("/task-repository")
                ? new JSONObject().put("repository", true).put("remotes", new JSONArray(List.of("origin", "mirror")))
                    .put("branches", new JSONArray(List.of("refs/heads/main")))
                    .put("remote_branches", new JSONArray(List.of("refs/heads/main")))
                    .put("defaults", new JSONObject())
                : new JSONObject(), null);
          } catch (Exception error) { done.done(null, error); }
        },
        (path, input, done) -> {
          assertEquals(endpoint, path);
          writes.add(input);
          done.done(input, null);
        });
    window.show();
    description(window.getWindow().getDecorView(), "Task settings").performClick();
    return window;
  }

  private void assertReadOnlyTaskSettings(NativeUi ui, String account, JSONObject config) {
    List<JSONObject> writes = new ArrayList<>();
    NativeTaskWorkspace window = openTaskSettings(ui, account, config, writes);
    try {
      View root = window.getWindow().getDecorView();
      assertNotNull(text(root, "Read-only"));
      assertNull(field(root, "Remote"));
      assertNull(button(root, "Save task settings"));
      assertTrue(writes.isEmpty());
    } finally {
      window.dismiss();
    }
  }

  @Test
  public void newTaskChecksProjectSetupBeforeLoadingAssistants() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      List<String> preflight = new ArrayList<>();
      List<NativeFileBrowser.Completion> configReplies = new ArrayList<>();
      String setup = "Ask a server administrator to configure task settings for this project first.";
      NativeTaskWorkspace window = new NativeTaskWorkspace(ui, "project-one", "owner", "Example",
          "tasks", (path, done) -> {
            if (path.endsWith("/task-config")) {
              preflight.add(path);
              configReplies.add(done);
            } else if (path.endsWith("/bots")) {
              preflight.add(path);
              done.done(new JSONObject(), null);
            } else if (path.contains("/bots/resolve?")) {
              preflight.add(path);
              done.done(null, new IllegalStateException("Task execution is unavailable"));
            } else done.done(new JSONObject(), null);
          }, (path, input, done) -> fail("preflight must not create a task"));
      window.show();
      View root = window.getWindow().getDecorView();
      button(root, "New task").performClick();
      configReplies.get(0).done(null, new IllegalStateException(setup));
      assertNotNull(text(root, setup));
      assertNull(button(root, "Create and execute"));
      assertEquals(List.of("/api/projects/project-one/task-config"), preflight);

      assertTrue(description(root, "Close").performClick());
      assertTrue(window.isShowing());
      button(root, "New task").performClick();
      window.onBackPressed();
      configReplies.get(1).done(new JSONObject().put("version", 1), null);
      assertNull(field(root, "Title"));
      assertEquals(2, preflight.size());

      button(root, "New task").performClick();
      configReplies.get(2).done(new JSONObject().put("version", 1), null);
      assertNull(text(root, setup));
      assertNotNull(field(root, "Title"));
      assertEquals("/api/projects/project-one/bots", preflight.get(3));
      button(root, "Create and execute").performClick();
      android.net.Uri resolution = android.net.Uri.parse(preflight.get(4));
      assertEquals("merge_branch", resolution.getQueryParameter("delivery"));
      assertEquals("manual", resolution.getQueryParameter("completion"));
      assertEquals("human", resolution.getQueryParameter("review_policy"));
      assertEquals("false", resolution.getQueryParameter("auto_merge"));
      assertNotNull(text(root, "Task execution is unavailable"));
      window.dismiss();
    }
  }

  @Test
  public void creatingTaskFromDetailOpensTheCreatedTaskAfterSuccess() throws Exception {
    for (int width : new int[] {360, 1024}) {
      RuntimeEnvironment.setQualifiers("w" + width + "dp-h800dp-mdpi");
      try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
        NativeUi ui = new NativeUi(controller.get(), false, "en");
        JSONObject existing = task(), created = new JSONObject(task().toString()).put("id", "task-two");
        created.getJSONObject("spec").put("title", "Newly created task");
        JSONObject page = new JSONObject().put("items", new JSONArray().put(existing));
        JSONObject resolution = new JSONObject().put("stage_bots", new JSONObject()).put("config_version", 1);
        List<NativeFileBrowser.Completion> replies = new ArrayList<>();
        List<String> writes = new ArrayList<>();
        NativeTaskWorkspace window = new NativeTaskWorkspace(ui, "project-one", "owner", "Example", "tasks",
            (path, done) -> {
              if (path.endsWith("/task-one")) done.done(existing, null);
              else if (path.endsWith("/task-two")) done.done(created, null);
              else if (path.contains("/bots/resolve?")) done.done(resolution, null);
              else done.done(page, null);
            }, (path, input, done) -> { writes.add(path); replies.add(done); });
        try {
          window.selectTask("task-one");
          window.show();
          View root = window.getWindow().getDecorView();
          layout(root, width, 800);
          button(root, "New task").performClick();
          EditText title = field(root, "Title");
          title.setText("Newly created task");
          for (int attempt = 0; attempt < 2; attempt++) {
            button(root, "Create and execute").performClick();
            android.app.AlertDialog preview = org.robolectric.shadows.ShadowAlertDialog.getLatestAlertDialog();
            assertNotNull(preview);
            preview.getButton(android.app.AlertDialog.BUTTON_POSITIVE).performClick();
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            if (attempt == 0) {
              replies.get(0).done(null, new java.io.IOException("Could not create task"));
              assertSame("a failed save preserves the form", title, field(root, "Title"));
              assertEquals("Newly created task", title.getText().toString());
              assertTrue(text(root, "Could not create task").isShown());
            } else replies.get(1).done(created, null);
          }
          layout(root, width, 800);
          assertEquals(List.of("/api/projects/project-one/tasks", "/api/projects/project-one/tasks"), writes);
          assertNull("successful creation closes the form", field(root, "Title"));
          assertEquals("task-two", window.navigationState().getString("selected"));
          assertEquals("project-one", window.navigationState().getString("selected_project"));
          assertTrue(text(root, "Newly created task").isShown());
          assertNotNull(button(root, "Requirements"));
        } finally { window.dismiss(); }
      }
    }
  }

  @Test
  public void choosingAnotherProjectForANewTaskPreservesDetailUntilCreationSucceeds() throws Exception {
    RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      JSONObject existing = task(), created = new JSONObject(task().toString())
          .put("id", "task-two").put("project_id", "project-two");
      created.getJSONObject("spec").put("title", "Task in another project");
      JSONObject projects = new JSONObject().put("items", new JSONArray().put(new JSONObject()
          .put("id", "project-two").put("name", "Other project")));
      JSONObject resolution = new JSONObject().put("stage_bots", new JSONObject()).put("config_version", 1);
      List<String> reads = new ArrayList<>(), writes = new ArrayList<>();
      NativeTaskWorkspace window = new NativeTaskWorkspace(ui, "", "owner", "Tasks", "tasks", (path, done) -> {
        reads.add(path);
        if (path.equals("/api/projects")) done.done(projects, null);
        else if (path.equals("/api/projects/project-one/tasks/task-one")) done.done(existing, null);
        else if (path.equals("/api/projects/project-two/tasks/task-two")) done.done(created, null);
        else if (path.startsWith("/api/projects/project-two/tasks/task-one")) fail("the old task must retain its project");
        else if (path.contains("/bots/resolve?")) done.done(resolution, null);
        else done.done(new JSONObject(), null);
      }, (path, input, done) -> { writes.add(path); done.done(created, null); });
      try {
        window.restoreNavigation(new JSONObject().put("selected", "task-one").put("selected_project", "project-one"));
        window.show();
        View root = window.getWindow().getDecorView();
        layout(root, 360, 800);
        button(root, "New task").performClick();
        button(root, "Other project").performClick();
        assertEquals("project-one", window.navigationState().getString("selected_project"));
        assertTrue(reads.contains("/api/projects/project-two/task-config"));
        assertTrue(reads.contains("/api/projects/project-two/bots"));
        window.onBackPressed();
        layout(root, 360, 800);
        assertNull(field(root, "Title"));
        assertEquals("task-one", window.navigationState().getString("selected"));
        assertEquals("project-one", window.navigationState().getString("selected_project"));
        assertTrue(text(root, "Fix cancellation").isShown());
        button(root, "New task").performClick();
        button(root, "Other project").performClick();
        field(root, "Title").setText("Task in another project");
        button(root, "Create and execute").performClick();
        android.app.AlertDialog preview = org.robolectric.shadows.ShadowAlertDialog.getLatestAlertDialog();
        assertNotNull(preview);
        preview.getButton(android.app.AlertDialog.BUTTON_POSITIVE).performClick();
        layout(root, 360, 800);
        assertEquals(List.of("/api/projects/project-two/tasks"), writes);
        assertNull(field(root, "Title"));
        assertEquals("task-two", window.navigationState().getString("selected"));
        assertEquals("project-two", window.navigationState().getString("selected_project"));
        assertTrue(text(root, "Task in another project").isShown());
      } finally { window.dismiss(); }
    }
  }

  @Test
  public void staleReadCannotRestoreDismissedNativeWindow() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      List<NativeFileBrowser.Completion> pending = new ArrayList<>();
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      NativeTaskWorkspace window =
          new NativeTaskWorkspace(
              ui,
              "project-one",
              "owner",
              "Example",
              "tasks",
              (path, done) -> pending.add(done),
              (path, body, done) -> {});
      window.show();
      window.dismiss();
      pending.get(0).done(new JSONObject().put("items", new JSONArray().put(task())), null);
      assertFalse(window.isShowing());
      assertNull(description(window.getWindow().getDecorView(), "Fix cancellation · Awaiting review"));
    }
  }

  @Test
  public void sidebarKeepsTaskSessionsOutOfHumanLists() throws Exception {
    JSONObject taskSession =
        new JSONObject()
            .put("id", "session-one")
            .put("project_id", "project-one")
            .put("origin_kind", "project_task")
            .put("task_id", "task-one");
    JSONArray values = new JSONArray().put(taskSession);
    assertTrue(NativeSidebarState.sorted(values, "project-one").isEmpty());
    assertEquals(1, NativeNavigation.merge(new JSONArray(), values).length());
  }

  @Test
  public void historicalReviewRetainsChecksAndLocatedFindings() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      JSONObject task = task();
      JSONObject historical =
          new JSONObject()
              .put("id", "old-review")
              .put("commit", "old-sha")
              .put("spec_version", 1)
              .put("summary", "Old output")
              .put(
                  "checks",
                  new JSONArray()
                      .put(
                          new JSONObject()
                              .put("id", "required-test")
                              .put("passed", false)
                              .put("output", "Failure evidence")))
              .put(
                  "acceptance_results",
                  new JSONArray()
                      .put(
                          new JSONObject()
                              .put("criterion", "No cross-task cancellation")
                              .put("status", "unmet")
                              .put("detail", "Another task was stopped")));
      JSONObject decision =
          new JSONObject()
              .put("review_id", "old-review")
              .put("kind", "request_changes")
              .put(
                  "findings",
                  new JSONArray()
                      .put(
                          new JSONObject()
                              .put("severity", "major")
                              .put("file", "task.go")
                              .put("line", 42)
                              .put("reason", "Cancellation affected another task")));
      NativeFileBrowser.Read read =
          (path, done) -> {
            try {
              if (path.split("\\?")[0].endsWith("/tasks"))
                done.done(new JSONObject().put("items", new JSONArray().put(task)), null);
              else if (path.endsWith("/task-one")) done.done(task, null);
              else if (path.endsWith("/history"))
                done.done(
                    new JSONObject()
                        .put("reviews", new JSONArray().put(historical))
                        .put("decisions", new JSONArray().put(decision)),
                    null);
              else done.done(new JSONObject().put("items", new JSONArray()), null);
            } catch (Exception error) {
              done.done(null, error);
            }
          };
      NativeTaskWorkspace window =
          new NativeTaskWorkspace(
              new NativeUi(controller.get(), false, "en"),
              "project-one",
              "owner",
              "Example",
              "tasks",
              read,
              (path, input, done) -> {});
      window.show();
      Shadows.shadowOf(Looper.getMainLooper()).idle();
      View root = window.getWindow().getDecorView();
      description(root, "Fix cancellation · Awaiting review").performClick();
      button(root, "Review history").performClick();
      assertNotNull(text(root, "× required-test\nFailure evidence"));
      assertNotNull(text(root, "unmet · No cross-task cancellation"));
      assertNotNull(text(root, "major · task.go:42"));
      JSONObject navigation = window.navigationState();
      window.dismiss();
      NativeTaskWorkspace restored =
          new NativeTaskWorkspace(
              new NativeUi(controller.get(), false, "en"),
              "project-one",
              "owner",
              "Example",
              "tasks",
              read,
              (path, input, done) -> {});
      restored.restoreNavigation(navigation);
      restored.show();
      Shadows.shadowOf(Looper.getMainLooper()).idle();
      assertNotNull(button(restored.getWindow().getDecorView(), "Review history"));
      restored.dismiss();
    }
  }

  @Test
  public void taskTreePreferencesBelongToServerAndAccount() {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeSidebarState state = new NativeSidebarState();
      state.bindPreferences(controller.get(), "server-one", "alice");
      state.taskModes.add("project");
      state.expandedTasks.add("task-one");
      state.saveTaskNavigation();
      NativeSidebarState restored = new NativeSidebarState();
      restored.bindPreferences(controller.get(), "server-one", "bob");
      assertTrue(restored.taskModes.isEmpty());
      restored.bindPreferences(controller.get(), "server-two", "alice");
      assertTrue(restored.expandedTasks.isEmpty());
      restored.bindPreferences(controller.get(), "server-one", "alice");
      assertTrue(restored.taskModes.contains("project"));
      assertTrue(restored.expandedTasks.contains("task-one"));
    }
  }
}
