package com.cloudgeek.spool.android;

import android.view.MotionEvent;
import android.view.View;
import android.view.ViewConfiguration;
import android.view.ViewGroup;
import android.widget.FrameLayout;
import androidx.recyclerview.widget.LinearLayoutManager;
import androidx.recyclerview.widget.PagerSnapHelper;
import androidx.recyclerview.widget.RecyclerView;
import java.util.List;
import java.util.function.Consumer;
import java.util.function.Function;

/** One full-width planning column per page, with native touch and accessibility scrolling. */
final class NativeKanbanPager extends RecyclerView {
  private enum ColumnTouch { NONE, PENDING, VERTICAL, CANCELLED }

  private final int touchSlop;
  private ColumnTouch columnTouch = ColumnTouch.NONE;
  private int touchPointerId = MotionEvent.INVALID_POINTER_ID;
  private float touchStartX, touchStartY;

  NativeKanbanPager(
      NativeUi ui,
      List<String> groups,
      String selected,
      Function<String, View> column,
      Consumer<String> onSelect) {
    super(ui.context);
    touchSlop = ViewConfiguration.get(ui.context).getScaledTouchSlop();
    setContentDescription(ui.t("Kanban"));
    setDefaultFocusHighlightEnabled(false);
    setItemAnimator(null);
    setOverScrollMode(OVER_SCROLL_NEVER);
    setNestedScrollingEnabled(false);
    setMinimumHeight(ui.dp(240));
    LinearLayoutManager layout = new LinearLayoutManager(ui.context, HORIZONTAL, false);
    setLayoutManager(layout);
    PagerSnapHelper snap = new PagerSnapHelper();
    snap.attachToRecyclerView(this);
    setAdapter(new Adapter<ViewHolder>() {
      @Override
      public ViewHolder onCreateViewHolder(ViewGroup parent, int type) {
        FrameLayout page = new FrameLayout(ui.context);
        page.setLayoutParams(new RecyclerView.LayoutParams(-1, -1));
        return new ViewHolder(page) {};
      }

      @Override
      public void onBindViewHolder(ViewHolder holder, int position) {
        FrameLayout page = (FrameLayout) holder.itemView;
        page.removeAllViews();
        FrameLayout.LayoutParams bounds = new FrameLayout.LayoutParams(-1, -1);
        // Leave room to start beside a column without using the system back edge.
        int sideGutter = ui.dp(32), topBottomGutter = ui.dp(16);
        bounds.setMargins(sideGutter, topBottomGutter, sideGutter, topBottomGutter);
        page.addView(column.apply(groups.get(position)), bounds);
      }

      @Override
      public int getItemCount() {
        return groups.size();
      }
    });
    int index = Math.max(0, groups.indexOf(selected));
    layout.scrollToPositionWithOffset(index, 0);
    if (!groups.isEmpty()) onSelect.accept(groups.get(index));
    addOnScrollListener(new OnScrollListener() {
      @Override
      public void onScrollStateChanged(RecyclerView view, int state) {
        if (state != SCROLL_STATE_IDLE) return;
        View page = snap.findSnapView(layout);
        int position = page == null ? NO_POSITION : layout.getPosition(page);
        if (position >= 0 && position < groups.size()) onSelect.accept(groups.get(position));
      }
    });
  }

  @Override
  public boolean dispatchTouchEvent(MotionEvent event) {
    int action = event.getActionMasked();
    if (action == MotionEvent.ACTION_DOWN) {
      startTracking(event, 0);
      columnTouch = getScrollState() == SCROLL_STATE_IDLE && isInsideColumn(touchStartX, touchStartY)
          ? ColumnTouch.PENDING : ColumnTouch.NONE;
      if (columnTouch != ColumnTouch.NONE && getParent() != null)
        getParent().requestDisallowInterceptTouchEvent(true);
    } else if (columnTouch == ColumnTouch.PENDING) {
      if (action == MotionEvent.ACTION_POINTER_UP
          && event.getPointerId(event.getActionIndex()) == touchPointerId) {
        // A new finger starts at its own position, not at the lifted finger's origin.
        startTracking(event, event.getActionIndex() == 0 ? 1 : 0);
      } else if (action == MotionEvent.ACTION_MOVE) {
        classifyColumnDrag(event);
      }
    }
    boolean handled = columnTouch == ColumnTouch.CANCELLED || super.dispatchTouchEvent(event);
    if (action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_CANCEL) {
      columnTouch = ColumnTouch.NONE;
      touchPointerId = MotionEvent.INVALID_POINTER_ID;
    }
    return handled;
  }

  private void startTracking(MotionEvent event, int index) {
    touchPointerId = event.getPointerId(index);
    touchStartX = event.getX(index);
    touchStartY = event.getY(index);
  }

  private void classifyColumnDrag(MotionEvent event) {
    int pointer = event.findPointerIndex(touchPointerId);
    if (pointer == -1) return;
    float dx = Math.abs(event.getX(pointer) - touchStartX);
    float dy = Math.abs(event.getY(pointer) - touchStartY);
    if (Math.max(dx, dy) <= touchSlop) return;
    if (dy >= dx) columnTouch = ColumnTouch.VERTICAL;
    else {
      // A rejected horizontal drag must not be treated as a tap on a wide card.
      columnTouch = ColumnTouch.CANCELLED;
      MotionEvent cancel = MotionEvent.obtain(event);
      cancel.setAction(MotionEvent.ACTION_CANCEL);
      super.dispatchTouchEvent(cancel);
      cancel.recycle();
    }
  }

  private boolean isInsideColumn(float x, float y) {
    View page = findChildViewUnder(x, y);
    if (!(page instanceof FrameLayout) || ((FrameLayout) page).getChildCount() == 0) return false;
    View column = ((FrameLayout) page).getChildAt(0);
    x -= page.getX();
    y -= page.getY();
    return x >= column.getLeft() && x < column.getRight()
        && y >= column.getTop() && y < column.getBottom();
  }

  @Override
  public boolean onInterceptTouchEvent(MotionEvent event) {
    return columnTouch == ColumnTouch.NONE && super.onInterceptTouchEvent(event);
  }

  @Override
  public boolean onTouchEvent(MotionEvent event) {
    return columnTouch != ColumnTouch.NONE || super.onTouchEvent(event);
  }
}
