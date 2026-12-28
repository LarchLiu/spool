package com.cloudgeek.spool.android;

import android.view.View;
import android.view.ViewGroup;
import android.widget.FrameLayout;
import androidx.recyclerview.widget.LinearLayoutManager;
import androidx.recyclerview.widget.PagerSnapHelper;
import androidx.recyclerview.widget.RecyclerView;
import java.util.List;
import java.util.function.Consumer;
import java.util.function.Function;

/** One full-width planning column per page, with native touch and accessibility scrolling. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeKanbanPager extends RecyclerView {
  NativeKanbanPager(
      NativeUi ui,
      List<String> groups,
      String selected,
      Function<String, View> column,
      Consumer<String> onSelect) {
    super(ui.context);
    setContentDescription(ui.t("Kanban"));
    setDefaultFocusHighlightEnabled(false);
    setItemAnimator(null);
    setOverScrollMode(OVER_SCROLL_NEVER);
    setNestedScrollingEnabled(false);
    setMinimumHeight(ui.dp(240));
    // 页高由外层视口和既有最小高度决定，离屏列重排不能把整块看板撑高。
    LinearLayoutManager layout = new LinearLayoutManager(ui.context, HORIZONTAL, false) {
      @Override public boolean isAutoMeasureEnabled() { return false; }
    };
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
        int sideGutter = ui.dp(16), topBottomGutter = ui.dp(24);
        bounds.setMargins(sideGutter, topBottomGutter, sideGutter, topBottomGutter);
        View content = column.apply(groups.get(position));
        page.addView(content, bounds);
        NativeDomainPresentation owner = NativeDomainPresentation.find(ui);
        if (owner != null) owner.margins(content, 24, 24);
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

  // RecyclerView intercepts horizontal drags and cancels the touched card; the
  // column's ScrollView owns vertical drags. Keep native pointer/velocity handling.
}
