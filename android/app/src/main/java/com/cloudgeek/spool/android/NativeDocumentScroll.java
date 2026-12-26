package com.cloudgeek.spool.android;

import android.content.Context;
import android.view.MotionEvent;
import android.widget.ScrollView;

/** 在分发给可选择段落前取消旧阅读恢复，不消费或改写业务触摸事件。 */
final class NativeDocumentScroll extends ScrollView {
    Runnable userMoved = () -> {};
    NativeDocumentScroll(Context context) { super(context); }
    @Override public boolean dispatchTouchEvent(MotionEvent event) {
        if (event.getActionMasked() == MotionEvent.ACTION_DOWN || event.getActionMasked() == MotionEvent.ACTION_MOVE) userMoved.run();
        return super.dispatchTouchEvent(event);
    }
}
