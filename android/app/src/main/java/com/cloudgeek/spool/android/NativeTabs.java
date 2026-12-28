package com.cloudgeek.spool.android;

import android.animation.Animator;
import android.animation.AnimatorListenerAdapter;
import android.animation.ArgbEvaluator;
import android.animation.ValueAnimator;
import android.graphics.Canvas;
import android.graphics.RectF;
import android.graphics.drawable.Drawable;
import android.graphics.drawable.GradientDrawable;
import android.graphics.drawable.StateListDrawable;
import android.text.TextUtils;
import android.view.Gravity;
import android.view.KeyEvent;
import android.view.MotionEvent;
import android.view.animation.PathInterpolator;
import android.widget.Button;
import android.widget.FrameLayout;
import android.widget.HorizontalScrollView;
import android.widget.LinearLayout;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.Map;

/** Reusable inset tabs on one rounded track. Callers own selection and content. */
// 依赖 NativeUi、标签和尺寸语义，仅程序化构造，不支持 XML 布局加载。
@android.annotation.SuppressLint("ViewConstructor")
class NativeTabs extends FrameLayout {
    enum Size { REGULAR, COMPACT }
    final LinearLayout tabs;
    final NativeSurface track;
    final HorizontalScrollView scroll;
    final NativeUi ui;
    private final Size size;
    private final Map<String, Button> buttons = new LinkedHashMap<>();
    private final GradientDrawable indicator;
    private final RectF indicatorBounds = new RectF(), indicatorTarget = new RectF();
    private ValueAnimator animation;
    private String selection;
    private boolean revealSelection = true, animateSelection;
    private NativeDomainPresentation presentation;
    private boolean reduceMotion;
    private int initialScroll = -1;

    void startAtScroll(int offset) { initialScroll = offset; }

    NativeTabs(NativeUi ui, String label) {
        this(ui, label, Size.REGULAR);
    }

    NativeTabs(NativeUi parent, String label, Size size) {
        super(parent.context); this.size = size;
        presentation = NativeDomainPresentation.find(parent);
        if (presentation == null) presentation = new NativeDomainPresentation(parent, this);
        NativeUi ui = presentation.ui; this.ui = ui;
        setDefaultFocusHighlightEnabled(false);
        indicator = ui.shape(ui.dark ? ui.sidebar : ui.elevated, 4, ui.dark && ui.moreContrast() ? ui.borderStrong : 0);
        track = new NativeSurface(ui, ui.soft, ui.line, 8, 0, 0, 0);
        track.setDefaultFocusHighlightEnabled(false);
        addView(track, new FrameLayout.LayoutParams(-1, -2));
        scroll = new HorizontalScrollView(ui.context);
        scroll.setDefaultFocusHighlightEnabled(false);
        scroll.setHorizontalScrollBarEnabled(false); scroll.setFillViewport(true);
        scroll.setOverScrollMode(OVER_SCROLL_NEVER); scroll.setContentDescription(label);
        scroll.setOnGenericMotionListener((view, event) -> {
            if (event.getAction() != MotionEvent.ACTION_SCROLL || (event.getMetaState() & (KeyEvent.META_CTRL_ON | KeyEvent.META_META_ON)) != 0
                    || scroll.getChildCount() == 0 || scroll.getChildAt(0).getWidth() <= scroll.getWidth()) return false;
            float horizontal = event.getAxisValue(MotionEvent.AXIS_HSCROLL), vertical = event.getAxisValue(MotionEvent.AXIS_VSCROLL);
            float delta = Math.abs(horizontal) > Math.abs(vertical) ? horizontal : -vertical;
            if (delta == 0) return false;
            scroll.scrollBy(Math.round(delta * ui.dp(48)), 0); return true;
        });
        track.addView(scroll, new LinearLayout.LayoutParams(-1, -2));
        tabs = new LinearLayout(ui.context) {
            @Override protected void dispatchDraw(Canvas canvas) {
                if (!indicatorBounds.isEmpty()) {
                    indicator.setBounds(Math.round(indicatorBounds.left), Math.round(indicatorBounds.top),
                            Math.round(indicatorBounds.right), Math.round(indicatorBounds.bottom));
                    indicator.draw(canvas);
                }
                super.dispatchDraw(canvas);
            }
        };
        tabs.setDefaultFocusHighlightEnabled(false);
        tabs.setOrientation(LinearLayout.HORIZONTAL); tabs.setGravity(Gravity.CENTER_VERTICAL);
        tabs.setPadding(ui.dp(4), ui.dp(4), ui.dp(4), ui.dp(4));
        scroll.addView(tabs, new HorizontalScrollView.LayoutParams(-2, -2));
        if (presentation != null) presentation(presentation);
    }

    Button addTab(String key, String label, Runnable choose) {
        Button tab = ui.button(label, false, choose);
        ((NativeUi.ActionButton) tab).opticalLabelCenter();
        tab.setTag(key); tab.setContentDescription(label); tab.setMinimumWidth(ui.dp(size == Size.COMPACT ? 64 : 80));
        if (size == Size.COMPACT) tab.setPadding(ui.dp(8), ui.dp(6), ui.dp(8), ui.dp(6));
        tab.setMaxLines(1); tab.setHorizontallyScrolling(false);
        tab.setMaxWidth(ui.dp(200)); tab.setEllipsize(TextUtils.TruncateAt.END);
        style(tab, key.equals(selection));
        tab.setOnKeyListener((view, code, event) -> {
            int direction = code == KeyEvent.KEYCODE_DPAD_LEFT ? -1 : code == KeyEvent.KEYCODE_DPAD_RIGHT ? 1 : 0;
            if (direction == 0 || !event.hasNoModifiers()) return false;
            if (event.getAction() == KeyEvent.ACTION_DOWN && event.getRepeatCount() == 0) {
                ArrayList<Button> order = new ArrayList<>(buttons.values());
                int index = order.indexOf(tab), next = Math.floorMod(index + direction, order.size());
                Button target = order.get(next);
                target.requestFocus(); target.performClick();
            }
            return true;
        });
        buttons.put(key, tab);
        CenteredIcon centered = new CenteredIcon(tab);
        ((NativeUi.ActionButton) tab).transformTopIcon(icon -> {
            if (tab.length() != 0 || icon instanceof CenteredIcon) return icon;
            centered.bind(icon); return centered;
        });
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-2, ui.dp(tabHeight()), 1);
        params.setMarginEnd(ui.dp(4));
        if (presentation != null) {
            params.height = -2; tab.setMinimumHeight(ui.dp(tabHeight()));
            presentation.tab(tab);
            java.lang.ref.WeakReference<Button> target = new java.lang.ref.WeakReference<>(tab);
            presentation.textColor(tab, next -> {
                Button button = target.get();
                boolean selected = button != null && button.isSelected();
                return next.moreContrast || selected || !next.dark ? next.palette.text : next.palette.muted;
            });
            presentation.padding(tab, size == Size.COMPACT ? 6 : 8, size == Size.COMPACT ? 6 : 8);
            presentation.paint(tab, next -> tab.setBackground(buttonBackground(key, tab.isSelected())));
        }
        tabs.addView(tab, params);
        return tab;
    }

    /** 由所属窗口显式启用；普通选项卡继续保留原有契约。 */
    void presentation(NativeDomainPresentation owner) {
        presentation = owner;
        owner.paint(this, next -> {
            WebPalette palette = next.palette;
            // 普通模式保留轨道原有分隔线；增强对比度再提高边框，不让机制接入提前改变经典颜色。
            track.updateAppearance(palette.soft, next.moreContrast ? palette.text : palette.line, owner.corner(next, 8), palette.shadow);
            indicator.setColor(next.dark ? palette.sidebar : palette.elevated);
            indicator.setStroke(next.dark && next.moreContrast ? ui.dp(1) : 0, palette.borderStrong);
            reduceMotion = next.reduceMotion;
            if (reduceMotion) { stopAnimation(); animateSelection = false; indicatorBounds.set(indicatorTarget); finishTextColors(); tabs.invalidate(); }
        });
        owner.padding(tabs, 4, 4);
        for (Button tab : buttons.values()) {
            tab.getLayoutParams().height = -2; tab.setMinimumHeight(ui.dp(tabHeight())); owner.tab(tab);
        }
    }

    NativeUi.IconButton addAction(String icon, String label, Runnable click) {
        NativeUi.IconButton button = ui.icon(icon, 18, label, click);
        button.setBackground(buttonBackground(null, false));
        if (presentation != null) presentation.paint(button, next -> button.setBackground(buttonBackground(null, false)));
        int height = ui.dp(tabHeight());
        tabs.addView(button, new LinearLayout.LayoutParams(height, height));
        return button;
    }

    Button button(String key) { return buttons.get(key); }

    void select(String key) {
        if (key.equals(selection)) return;
        stopAnimation();
        animateSelection = !reduceMotion && !indicatorBounds.isEmpty() && isAttachedToWindow() && isShown() && ValueAnimator.areAnimatorsEnabled();
        selection = key;
        for (Map.Entry<String, Button> entry : buttons.entrySet()) {
            Button tab = entry.getValue(); int color = tab.getCurrentTextColor();
            style(tab, key.equals(entry.getKey()));
            if (animateSelection) tab.setTextColor(color);
        }
        revealSelection = true; requestLayout();
    }

    private void style(Button tab, boolean selected) {
        tab.setSelected(selected); tab.setBackground(buttonBackground((String) tab.getTag(), selected));
        if (presentation == null) ui.typography(tab, size == Size.COMPACT ? 11 : 12, textColor(selected), selected ? 600 : 400);
        else presentation.tab(tab);
    }

    Drawable buttonBackground(String key, boolean selected) {
        float radius = NativeDomainPresentation.corner(ui, tabRadius(key));
        StateListDrawable background = new StateListDrawable();
        background.addState(new int[] {-android.R.attr.state_enabled}, ui.shape(ui.controlActive, radius, 0));
        background.addState(new int[] {android.R.attr.state_focused, android.R.attr.state_pressed}, ui.focusShape(selected ? 0 : ui.hover, radius));
        background.addState(new int[] {android.R.attr.state_focused, android.R.attr.state_hovered}, ui.focusShape(selected ? 0 : ui.controlHover, radius));
        background.addState(new int[] {android.R.attr.state_focused}, ui.focusShape(0, radius));
        background.addState(new int[] {android.R.attr.state_pressed}, ui.shape(selected ? 0 : ui.hover, radius, 0));
        background.addState(new int[] {android.R.attr.state_hovered}, ui.shape(selected ? 0 : ui.controlHover, radius, 0));
        background.addState(new int[0], ui.shape(0, radius, 0));
        return background;
    }

    private int textColor(boolean selected) { return selected || !ui.dark ? ui.text : ui.muted; }

    private void updateIndicator() {
        Button selected = buttons.get(selection);
        if (selected == null || selected.getWidth() == 0) {
            stopAnimation(); animateSelection = false; indicatorBounds.setEmpty(); indicatorTarget.setEmpty();
            finishTextColors(); tabs.invalidate(); return;
        }
        indicator.setCornerRadius(ui.dp(presentation == null || tabRadius(selection) >= 50 ? tabRadius(selection) : presentation.corner(presentation.snapshot(), tabRadius(selection))));
        RectF target = new RectF(selected.getLeft(), selected.getTop(), selected.getRight(), selected.getBottom());
        if (animateSelection) {
            animateSelection = false; animateIndicator(target);
        } else if (!indicatorTarget.equals(target) || animation == null) {
            stopAnimation(); indicatorBounds.set(target); indicatorTarget.set(target); finishTextColors(); tabs.invalidate();
        }
    }

    private void animateIndicator(RectF target) {
        stopAnimation();
        if (reduceMotion || !ValueAnimator.areAnimatorsEnabled()) {
            indicatorBounds.set(target); indicatorTarget.set(target); finishTextColors(); tabs.invalidate(); return;
        }
        RectF from = new RectF(indicatorBounds); indicatorTarget.set(target);
        Map<Button, Integer> colors = new LinkedHashMap<>();
        for (Button tab : buttons.values()) colors.put(tab, tab.getCurrentTextColor());
        ArgbEvaluator evaluator = new ArgbEvaluator();
        ValueAnimator next = ValueAnimator.ofFloat(0, 1); animation = next;
        next.setDuration(220); next.setInterpolator(new PathInterpolator(.2f, .8f, .2f, 1));
        next.addUpdateListener(value -> {
            float progress = (float) value.getAnimatedValue();
            indicatorBounds.set(from.left + (target.left - from.left) * progress, from.top + (target.top - from.top) * progress,
                    from.right + (target.right - from.right) * progress, from.bottom + (target.bottom - from.bottom) * progress);
            for (Map.Entry<Button, Integer> entry : colors.entrySet())
                entry.getKey().setTextColor((int) evaluator.evaluate(progress, entry.getValue(), textColor(entry.getKey().isSelected())));
            tabs.invalidate();
        });
        next.addListener(new AnimatorListenerAdapter() {
            @Override public void onAnimationEnd(Animator animator) {
                if (animation != animator) return;
                animation = null; indicatorBounds.set(target); finishTextColors(); tabs.invalidate();
            }
        });
        next.start();
    }

    private void finishTextColors() {
        for (Button tab : buttons.values()) {
            if (presentation == null) tab.setTextColor(textColor(tab.isSelected())); else presentation.tab(tab);
        }
    }

    private void stopAnimation() {
        if (animation == null) return;
        ValueAnimator previous = animation; animation = null;
        previous.removeAllUpdateListeners(); previous.removeAllListeners(); previous.cancel();
    }

    int tabHeight() { return size == Size.COMPACT ? 32 : 40; }

    int tabRadius(String key) { return 4; }

    int revealRight(Button selected) { return selected.getRight(); }

    void revealTab(String key) {
        Button selected = buttons.get(key);
        int viewport = scroll.getWidth();
        if (selected == null || viewport <= 0) return;
        int target = initialScroll >= 0 ? initialScroll : scroll.getScrollX();
        initialScroll = -1;
        if (selected.getLeft() < target) target = selected.getLeft();
        else if (revealRight(selected) > target + viewport) target = revealRight(selected) - viewport;
        scroll.scrollTo(Math.max(0, Math.min(target, tabs.getWidth() - viewport)), 0);
    }

    @Override protected void onSizeChanged(int width, int height, int previousWidth, int previousHeight) {
        super.onSizeChanged(width, height, previousWidth, previousHeight);
        if (width != previousWidth) revealSelection = true;
    }

    /** A top icon in an empty tab must follow the real, naturally measured target. */
    private static final class CenteredIcon extends Drawable implements Drawable.Callback {
        private final Button tab;
        private Drawable icon;
        CenteredIcon(Button tab) { this.tab = tab; }
        void bind(Drawable next) {
            if (icon != null) icon.setCallback(null);
            icon = next; setBounds(next.getBounds()); next.setCallback(this);
            // 新图标保留调用方选择的 level；复用包装器时宿主状态仍须立即继承。
            setLevel(next.getLevel());
            next.setState(getState()); next.setVisible(isVisible(), false);
        }
        @Override public void draw(Canvas canvas) {
            int save = canvas.save();
            canvas.translate(0, (tab.getHeight() - getBounds().height()) / 2f - tab.getPaddingTop());
            icon.draw(canvas); canvas.restoreToCount(save);
        }
        @Override protected void onBoundsChange(android.graphics.Rect bounds) { icon.setBounds(bounds); }
        @Override public void setAlpha(int alpha) { icon.setAlpha(alpha); }
        @Override public void setColorFilter(android.graphics.ColorFilter filter) { icon.setColorFilter(filter); }
        @Override public void setTintList(android.content.res.ColorStateList colors) { icon.setTintList(colors); }
        @Override public boolean isStateful() { return icon.isStateful(); }
        @Override protected boolean onStateChange(int[] states) { return icon.setState(states); }
        @Override protected boolean onLevelChange(int level) { return icon.setLevel(level); }
        @Override public int getOpacity() { return icon.getOpacity(); }
        @Override public int getIntrinsicWidth() { return icon.getIntrinsicWidth(); }
        @Override public int getIntrinsicHeight() { return icon.getIntrinsicHeight(); }
        @Override public void invalidateDrawable(Drawable drawable) { invalidateSelf(); }
        @Override public void scheduleDrawable(Drawable drawable, Runnable task, long when) { scheduleSelf(task, when); }
        @Override public void unscheduleDrawable(Drawable drawable, Runnable task) { unscheduleSelf(task); }
    }

    @Override protected void onLayout(boolean changed, int left, int top, int right, int bottom) {
        super.onLayout(changed, left, top, right, bottom);
        if (revealSelection) {
            int previousScroll = scroll.getScrollX();
            revealTab(selection);
            // Keep the painted indicator in the same screen position while
            // the selected tab is brought into the scroll viewport.
            if (animateSelection) indicatorBounds.offset(scroll.getScrollX() - previousScroll, 0);
            revealSelection = false;
        }
        updateIndicator();
    }

    @Override protected void onDetachedFromWindow() {
        stopAnimation(); animateSelection = false; indicatorBounds.set(indicatorTarget); finishTextColors();
        super.onDetachedFromWindow();
    }
}
