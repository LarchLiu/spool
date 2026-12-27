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
public class NativeKanbanWorkspaceTest {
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
          .put("id", "item-one").put("number",12).put("title", "Review the output")
          .put("status", "review").put("priority", "P1").put("assignee", "owner")
          .put("collections", new JSONArray()).put("labels", new JSONArray().put("delivery"));
      JSONObject saved = new JSONObject().put("id", "view-one").put("name", "Delivery table")
          .put("type", "table").put("collections", new JSONArray())
          .put("columns", new JSONArray().put("title"));
      JSONObject board = new JSONObject().put("can_edit", true)
          .put("items", new JSONArray().put(item)).put("collections", new JSONArray())
          .put("views", new JSONArray().put(saved));
      NativeKanbanWorkspace window = new NativeKanbanWorkspace(ui, "project-one", "owner", "Example",
          (path, done) -> done.done(board, null), (path, input, done) -> {});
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
      assertNotNull(text(root, "#12 Review the output"));
      assertNull(text(root, "Export Markdown"));
      description(root, "Table").performClick();
      assertNotNull(text(root, "#12 Review the output"));
      assertNotNull(text(root, "Awaiting review"));
      assertNotNull(text(root, "Assigned to me"));
      assertNotNull(button(root, "Title"));
      View originalItem = description(root, "#12 Review the output");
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
      assertSame(originalItem, description(root, "#12 Review the output"));
      description(root, "Collections").performClick();
      window.onBackPressed();
      Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(250));
      assertNull(description(root, "Close sidebar"));
      assertTrue(window.isShowing());
      description(root, "Collections").performClick();
      button(root, "Delivery table").performClick();
      assertNotNull(description(root, "#12 Review the output"));
      description(root, "More").performClick();
      assertNotNull(window.presentationUi().activePopover);
      assertNotNull(text(window.presentationUi().activePopover.content, "Export Markdown"));
      View action = text(window.presentationUi().activePopover.content, "Extract as threads");
      ((View) action.getParent()).performClick();
      assertNull(window.presentationUi().activePopover);
      assertNotNull(field(root, "Markdown checklist"));
      button(root, "Back").performClick();
      layout(root, 360, 800);
      tap(root, description(root, "Add thread"));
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
      NativeKanbanWorkspace window = new NativeKanbanWorkspace(ui, "project-one", "owner", "Example",
          (path, done) -> {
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

  @Test @Config(qualifiers = "w360dp-h800dp-mdpi")
  @org.robolectric.annotation.GraphicsMode(org.robolectric.annotation.GraphicsMode.Mode.NATIVE)
  public void compactEmptyPlanningKeepsColumnsTableAndCreationEntry() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      JSONObject board = new JSONObject().put("can_edit", true).put("items", new JSONArray())
          .put("collections", new JSONArray()).put("views", new JSONArray());
      NativeKanbanWorkspace window = new NativeKanbanWorkspace(ui, "project-one", "owner", "Example",
          (path, done) -> done.done(board, null), (path, input, done) -> {});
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
        assertTrue(description(draft, "Add thread").isEnabled());
        TextView allItems = text(root, "All threads");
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
        assertTrue(button(root, "Add thread").isEnabled());
        assertTrue(button(root, "Add thread").performClick());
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
        NativeKanbanWorkspace window = new NativeKanbanWorkspace(ui, "project-one", "owner", "Example", (path, done) -> done.done(board, null),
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
          ((View) text(window.presentationUi().activePopover.content, "Import planning").getParent()).performClick();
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
      NativeKanbanWorkspace window = new NativeKanbanWorkspace(ui, "project-one", "owner", "Example", (path, done) -> done.done(board, null), (path, input, done) -> fail("export must not write"));
      window.exportFile = (data, name) -> { throw new IllegalStateException("Could not save exported file"); };
      try {
        window.show();
        View root = window.getWindow().getDecorView();
        layout(root, 360, 800);
        assertFalse(notice(root).isShown());
        description(root, "More").performClick();
        ((View) text(window.presentationUi().activePopover.content, "Export").getParent()).performClick();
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
      NativeKanbanWorkspace window = new NativeKanbanWorkspace(ui, "project-one", "owner", "Example",
          (path, done) -> done.done(board, null), (path, input, done) -> {});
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
      assertTrue("long columns scroll vertically: viewport=" + cards.getHeight() + ", content=" + cards.getChildAt(0).getHeight(), cards.canScrollVertically(1));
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
      NativeKanbanWorkspace restored = new NativeKanbanWorkspace(ui, "project-one", "owner", "Example",
          (path, done) -> done.done(board, null), (path, input, done) -> {});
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
        NativeKanbanWorkspace window = new NativeKanbanWorkspace(ui, "project-one", "owner", "Example",
            (path, done) -> done.done(board, null), (path, input, done) -> writes.add(input));
        window.restoreNavigation(new JSONObject().put("kanban_group", state).put("collection", "delivery"));
        window.show();
        View root = window.getWindow().getDecorView();
        layout(root, 360, 800);
        NativeKanbanPager pager = pager(root);
        View page = pager.getLayoutManager().findViewByPosition(index);
        View add = description(page, "Add thread");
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
          assertNotNull(text(window.presentationUi().activePopover.content, "Draft"));
          assertNotNull(text(window.presentationUi().activePopover.content, "Ready"));
          assertNull(text(window.presentationUi().activePopover.content, "Completed"));
          assertNull(text(window.presentationUi().activePopover.content, "Working"));
          assertNull(text(window.presentationUi().activePopover.content, "Awaiting review"));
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
      NativeKanbanWorkspace window = new NativeKanbanWorkspace(ui, "project-one", "100000001", "Example",
          (path, done) -> {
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
      description(root, "Add thread").performClick();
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
      assertNotNull(text(window.presentationUi().activePopover.content, "Unassigned"));
      assertNotNull(text(window.presentationUi().activePopover.content, "Reviewer · Office"));
      ((View) text(window.presentationUi().activePopover.content, "Reviewer · Office").getParent()).performClick();
      assertEquals("100000002", assignee.value());
      assertNotNull(text(assignee, "Reviewer · Office"));
      button(root, "Save").performClick();
      assertEquals("100000002", writes.get(0).getString("assignee"));
      layout(root, 500, 800);
      assertNotNull(text(root, "Reviewer · Office"));
      description(root, "Table").performClick();
      assertNotNull(text(root, "Assigned card"));
      assertNotNull(text(root, "Reviewer · Office"));
      description(root, "Add thread").performClick();
      assignee = (NativeSelect) description(root, "Assignee");
      assignee.open(false);
      ((View) text(window.presentationUi().activePopover.content, "Unassigned").getParent()).performClick();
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
      NativeKanbanWorkspace window = new NativeKanbanWorkspace(ui, "project-one", "viewer", "Example",
          (path, done) -> done.done(board, null),
          (path, input, done) -> fail("viewers must not be able to add an item"));
      window.show();
      View root = window.getWindow().getDecorView();
      layout(root, 360, 800);
      assertNotNull(text(root, "Read-only"));
      View add = description(root, "Add thread");
      assertNotNull(add);
      assertFalse(add.isEnabled());
      tap(root, add);
      assertNull(field(root, "Title"));
      window.dismiss();
    }
  }

  @Test
  public void editingCollectionMetadataPreservesItsEntireManualOrder() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      JSONArray order = new JSONArray(List.of("second", "first", "outside-page"));
      JSONObject collection = new JSONObject().put("id", "delivery").put("version", 3)
          .put("name", "Delivery").put("description", "Old notes").put("order", order);
      JSONObject board = new JSONObject().put("can_edit", true)
          .put("items", new JSONArray()).put("collections", new JSONArray().put(collection));
      List<JSONObject> writes = new ArrayList<>();
      NativeKanbanWorkspace window = new NativeKanbanWorkspace(ui, "project-one", "owner", "Example",
          (path, done) -> done.done(board, null), (path, value, done) -> {
            assertEquals("/api/project-plugins/project-one/kanban/collections", path);
            writes.add(value);
          });
      window.restoreNavigation(new JSONObject().put("collection", "delivery"));
      window.show();
      try {
        View root = window.getWindow().getDecorView();
        assertTrue(description(root, "Collections").performClick());
        assertTrue(button(root, "Edit collection").performClick());
        field(root, "Name").setText("Release delivery");
        field(root, "Description").setText("New notes");
        assertTrue(button(root, "Save").performClick());
        assertEquals(1, writes.size());
        JSONObject saved = writes.get(0);
        assertEquals("delivery", saved.getString("id"));
        assertEquals(3, saved.getInt("version"));
        assertEquals("Release delivery", saved.getString("name"));
        assertEquals("New notes", saved.getString("description"));
        assertEquals(order.toString(), saved.getJSONArray("order").toString());
      } finally { window.dismiss(); }
    }
  }

  private record BoardRead(String path, NativeFileBrowser.Completion completion) {
    String filter(String key) { return android.net.Uri.parse(path).getQueryParameter(key); }
    void reply(JSONObject page) { completion.done(page, null); }
  }

  @Test
  public void planningSearchShowsServerMatchesAndNeverShowsResultsFromAnotherQuery() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      List<BoardRead> reads = new ArrayList<>();
      NativeKanbanWorkspace window = new NativeKanbanWorkspace(ui, "project-one", "owner", "Example",
          (path, done) -> {
            if (path.equals("/api/profiles")) done.done(new JSONObject(), null);
            else reads.add(new BoardRead(path, done));
          }, (path, value, done) -> fail("Searching should not write"));
      window.restoreNavigation(new JSONObject().put("view", "table"));
      window.show();
      try {
        View root = window.getWindow().getDecorView();
        JSONObject initial = new JSONObject().put("id", "initial").put("title", "Unfiltered card");
        reads.get(0).reply(new JSONObject().put("items", new JSONArray().put(initial))
            .put("next_cursor", "initial"));
        assertNotNull(text(root, "Unfiltered card"));
        assertNotNull(button(root, "Show more"));

        assertTrue(description(root, "Collections").performClick());
        field(root, "Search threads").setText("THE RELEASE");
        assertTrue(button(root, "Apply").performClick());
        assertEquals("THE RELEASE", reads.get(1).filter("search"));
        assertNull(text(root, "Unfiltered card"));
        assertNull(button(root, "Show more"));
        assertTrue(notice(root).isShown());

        JSONObject match = new JSONObject().put("id", "match").put("title", "Ship the")
            .put("description", "release checklist");
        JSONObject matchedPage = new JSONObject().put("items", new JSONArray().put(match));
        reads.get(1).reply(matchedPage);
        assertNotNull("the match crosses the title/description boundary", text(root, "Ship the"));
        assertFalse(notice(root).isShown());

        assertTrue(description(root, "Refresh").performClick());
        assertEquals("THE RELEASE", reads.get(2).filter("search"));
        assertNotNull("refreshing the same search keeps its results", text(root, "Ship the"));
        assertTrue(description(root, "Collections").performClick());
        EditText search = field(root, "Search threads");
        search.setText("");
        search.onEditorAction(android.view.inputmethod.EditorInfo.IME_ACTION_SEARCH);
        assertEquals("", reads.get(3).filter("search"));
        assertNull("clearing the search must not show the old subset", text(root, "Ship the"));
        reads.get(2).reply(matchedPage);
        assertNull("a late response must not replace the loading view", text(root, "Ship the"));
        assertTrue(notice(root).isShown());
        reads.get(3).reply(new JSONObject().put("items", new JSONArray().put(initial).put(match)));
        assertNotNull(text(root, "Unfiltered card"));
        assertNotNull(text(root, "Ship the"));
        assertFalse(notice(root).isShown());
      } finally { window.dismiss(); }
    }
  }

  @Test
  public void planningCanSaveTheOpenPersonalViewAfterRemoteCollectionCleanup() throws Exception {
    verifyPersonalViewSaveAfterCleanup(false);
  }

  @Test
  public void planningKeepsTheVersionConflictIfCleanupAlsoChangedViewSettings() throws Exception {
    verifyPersonalViewSaveAfterCleanup(true);
  }

  private void verifyPersonalViewSaveAfterCleanup(boolean remoteSortChanged) throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      JSONObject delivery = new JSONObject().put("id", "delivery").put("name", "Delivery");
      JSONObject operations = new JSONObject().put("id", "ops").put("name", "Operations");
      JSONObject originalView = new JSONObject().put("id", "view-one").put("name", "Personal view")
          .put("version", 3).put("type", "table").put("sort_by", "manual")
          .put("collections", new JSONArray(List.of("delivery", "ops")));
      JSONObject originalBoard = new JSONObject().put("can_edit", true)
          .put("collections", new JSONArray().put(delivery).put(operations))
          .put("views", new JSONArray().put(originalView))
          .put("items", new JSONArray().put(new JSONObject().put("title", "Delivery card")));
      JSONObject updatedView = new JSONObject(originalView.toString()).put("version", 4)
          .put("collections", new JSONArray().put("ops"));
      if (remoteSortChanged) updatedView.put("sort_by", "title");
      JSONObject updatedBoard = new JSONObject().put("can_edit", true)
          .put("collections", new JSONArray().put(operations))
          .put("views", new JSONArray().put(updatedView))
          .put("items", new JSONArray().put(new JSONObject().put("title", "Current card")));
      List<BoardRead> reads = new ArrayList<>();
      List<JSONObject> writes = new ArrayList<>();
      List<NativeFileBrowser.Completion> writeReplies = new ArrayList<>();
      NativeKanbanWorkspace window = new NativeKanbanWorkspace(ui, "project-one", "owner", "Example",
          (path, done) -> {
            if (path.equals("/api/profiles")) done.done(new JSONObject(), null);
            else reads.add(new BoardRead(path, done));
          }, (path, value, done) -> {
            assertEquals("/api/project-plugins/project-one/kanban/views", path);
            writes.add(value);
            writeReplies.add(done);
          });
      window.restoreNavigation(new JSONObject().put("view", "table").put("collection", "delivery,ops")
          .put("saved_view", originalView));
      window.show();
      try {
        View root = window.getWindow().getDecorView();
        reads.get(0).reply(originalBoard);
        assertNotNull(text(root, "Delivery card"));
        assertTrue(description(root, "Refresh").performClick());
        assertEquals("delivery,ops", reads.get(1).filter("collections"));
        reads.get(1).reply(updatedBoard);
        assertEquals("ops", reads.get(2).filter("collections"));
        assertNull(text(root, "Delivery card"));
        assertNull(text(root, "Current card"));
        reads.get(2).reply(updatedBoard);
        assertEquals(3, reads.size());
        assertNotNull(text(root, "Current card"));

        assertTrue(description(root, "Collections").performClick());
        assertTrue(button(root, "Edit").performClick());
        assertTrue(button(root, "Save").performClick());
        assertEquals(1, writes.size());
        assertEquals("view-one", writes.get(0).getString("id"));
        assertEquals(remoteSortChanged ? 3 : 4, writes.get(0).getInt("version"));
        assertEquals("[\"ops\"]", writes.get(0).getJSONArray("collections").toString());
        if (remoteSortChanged) {
          writeReplies.get(0).done(null, new java.io.IOException("The view has changed"));
          assertTrue(text(root, "The view has changed").isShown());
          assertTrue(button(root, "Back").performClick());
          assertTrue(description(root, "Collections").performClick());
          assertTrue(button(root, "Personal view").performClick());
          assertEquals("ops", reads.get(3).filter("collections"));
          reads.get(3).reply(updatedBoard);
        } else {
          JSONObject saved = new JSONObject(writes.get(0).toString()).put("version", 5);
          writeReplies.get(0).done(saved, null);
          assertEquals("ops", reads.get(3).filter("collections"));
          // A second edit uses the POST version even before the next GET completes.
        }
        assertTrue(description(root, "Collections").performClick());
        assertTrue(button(root, "Edit").performClick());
        assertTrue(button(root, "Save").performClick());
        assertEquals(2, writes.size());
        assertEquals(remoteSortChanged ? 4 : 5, writes.get(1).getInt("version"));
        assertEquals(remoteSortChanged ? "title" : "manual", writes.get(1).getString("sort_by"));
        assertEquals("[\"ops\"]", writes.get(1).getJSONArray("collections").toString());
      } finally { window.dismiss(); }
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
            .put("priority", "P1").put("assignee", "owner")
            .put("archived", title.startsWith("Archived"))
            .put("labels", new JSONArray()).put("collections", new JSONArray().put("delivery")));
      JSONObject view = new JSONObject().put("id", "view-one").put("name", "Delivery table")
          .put("type", "table").put("search", "item").put("priority", "P1").put("assignee", "owner")
          .put("sort_by", "title").put("group_by", "status")
          .put("collections", new JSONArray().put("delivery"))
          .put("columns", new JSONArray(List.of("title", "priority", "labels")));
      JSONObject board = new JSONObject().put("can_edit", true).put("items", items)
          .put("views", new JSONArray().put(view))
          .put("collections", new JSONArray().put(new JSONObject().put("id", "delivery").put("name", "Delivery")));
      List<String> reads = new ArrayList<>();
      NativeFileBrowser.Read read = (path, done) -> { reads.add(path); done.done(board, null); };
      NativeKanbanWorkspace window = new NativeKanbanWorkspace(ui, "project-one", "owner", "Example", read, (path, value, done) -> {});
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
      assertNotNull(button(root, "Labels"));
      assertNull(button(root, "Status"));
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
      button(root, "Assigned to me").performClick();
      request = android.net.Uri.parse(reads.get(reads.size() - 1));
      assertEquals("", request.getQueryParameter("assignee"));
      JSONObject state = window.navigationState();
      window.dismiss();
      NativeKanbanWorkspace restored = new NativeKanbanWorkspace(ui, "project-one", "owner", "Example", read, (path, value, done) -> {});
      restored.restoreNavigation(state);
      restored.show();
      layout(restored.getWindow().getDecorView(), 360, 800);
      assertNotNull(button(restored.getWindow().getDecorView(), "Status"));
      request = android.net.Uri.parse(reads.get(reads.size() - 1));
      assertEquals("", request.getQueryParameter("assignee"));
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
      NativeKanbanWorkspace window = new NativeKanbanWorkspace(ui, "project-one", "owner", "Example", (path, done) -> {
            try {
              JSONObject reply = new JSONObject(board.toString());
              if ("P1".equals(android.net.Uri.parse(path).getQueryParameter("priority"))) {
                reply.put("items", new JSONArray().put(items.getJSONObject(0)).put(items.getJSONObject(2)));
              }
              done.done(reply, null);
            } catch (JSONException error) { throw new AssertionError(error); }
          }, (path, value, done) -> {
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

  @Test
  public void planningPollResumesIfReorderingConflictsWhileAReadIsPending() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      JSONObject view = new JSONObject().put("id", "view-one").put("name", "Personal view")
          .put("version", 3).put("type", "kanban");
      JSONArray items = new JSONArray()
          .put(new JSONObject().put("id", "first").put("title", "First").put("status", "draft"))
          .put(new JSONObject().put("id", "second").put("title", "Second").put("status", "draft"));
      JSONObject board = new JSONObject().put("can_edit", true).put("items", items)
          .put("views", new JSONArray().put(view)).put("collections", new JSONArray());
      List<BoardRead> reads = new ArrayList<>();
      List<NativeFileBrowser.Completion> writeReplies = new ArrayList<>();
      NativeKanbanWorkspace window = new NativeKanbanWorkspace(ui, "project-one", "owner", "Example",
          (path, done) -> {
            if (path.equals("/api/profiles")) done.done(new JSONObject(), null);
            else reads.add(new BoardRead(path, done));
          }, (path, value, done) -> writeReplies.add(done));
      window.restoreNavigation(new JSONObject().put("saved_view", view));
      window.show();
      try {
        View root = window.getWindow().getDecorView();
        reads.get(0).reply(board);
        layout(root, 360, 800);
        assertTrue(description(root, "Refresh").performClick());
        assertEquals(2, reads.size());
        assertTrue(description(root, "Move down").performClick());
        writeReplies.get(0).done(null, new java.io.IOException("The view has changed"));
        reads.get(1).reply(board);
        assertTrue(text(root, "The view has changed").isShown());
        Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(3));
        assertEquals("the invalidated read must not stop future polling", 3, reads.size());
      } finally { window.dismiss(); }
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

}
