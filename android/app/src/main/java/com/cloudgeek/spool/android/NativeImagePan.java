package com.cloudgeek.spool.android;

import android.view.KeyEvent;
import android.view.View;
import android.view.accessibility.AccessibilityNodeInfo;

/** 普通图片与 Mermaid 共用方向键、系统无障碍动作及视口比例步长。 */
final class NativeImagePan {
    interface Move { boolean pan(float dx, float dy); }

    private static float step(View view, int size) {
        return Math.max(20 * view.getResources().getDisplayMetrics().density, size * .1f);
    }

    static boolean key(View view, int code, KeyEvent event, Move move) {
        if (!event.hasNoModifiers()) return false;
        float dx = step(view, view.getWidth()), dy = step(view, view.getHeight());
        switch (code) {
            case KeyEvent.KEYCODE_DPAD_LEFT: return move.pan(dx, 0);
            case KeyEvent.KEYCODE_DPAD_RIGHT: return move.pan(-dx, 0);
            case KeyEvent.KEYCODE_DPAD_UP: return move.pan(0, dy);
            case KeyEvent.KEYCODE_DPAD_DOWN: return move.pan(0, -dy);
            default: return false;
        }
    }

    static void describe(AccessibilityNodeInfo info, boolean ready) {
        info.setScrollable(ready);
        if (!ready) return;
        info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_LEFT);
        info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_RIGHT);
        info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_UP);
        info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_DOWN);
        info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD);
        info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_BACKWARD);
    }

    static boolean action(View view, int action, Move move) {
        float dx = step(view, view.getWidth()), dy = step(view, view.getHeight());
        if (action == AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_LEFT.getId()) return move.pan(dx, 0);
        if (action == AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_RIGHT.getId()) return move.pan(-dx, 0);
        if (action == AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_UP.getId()
                || action == AccessibilityNodeInfo.ACTION_SCROLL_BACKWARD) return move.pan(0, dy);
        if (action == AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_DOWN.getId()
                || action == AccessibilityNodeInfo.ACTION_SCROLL_FORWARD) return move.pan(0, -dy);
        return false;
    }
}
