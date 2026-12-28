package com.cloudgeek.spool.android;

import android.animation.ValueAnimator;
import android.animation.Animator;
import android.animation.AnimatorListenerAdapter;
import android.view.Gravity;
import android.text.TextUtils;
import android.view.ViewGroup;
import android.widget.TextView;
import android.view.animation.PathInterpolator;
import android.widget.FrameLayout;
import android.widget.LinearLayout;

/** Full-screen mobile sidebars slide over the workspace without a dimming layer. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeDrawer extends NativeSwipeLayout {
    final LinearLayout sheet;
    private final boolean right;
    private ValueAnimator animation;
    private boolean reduceMotion;
    private Runnable animationComplete;
    private float hidden = 1;
    private float dragOrigin, dragDistance;
    private boolean dismissing, dragging, opening;
    private int maximumSheetWidth = Integer.MAX_VALUE;

    NativeDrawer(NativeUi ui, boolean right) {
        this(ui, right, null);
    }

    NativeDrawer(NativeUi ui, boolean right, Runnable close) {
        super(ui);
        this.right = right;
        NativeDomainPresentation domain = NativeDomainPresentation.find(ui);
        if (domain != null) domain.paint(this, next -> {
            reduceMotion = next.reduceMotion;
            if (reduceMotion && animation != null) {
                Runnable complete = animationComplete; stopAnimation(); hidden = dismissing ? 1 : 0; positionSheet();
                if (complete != null) complete.run();
            }
        });
        swipes(direction -> !dismissing && direction == (right ? 1 : -1),
                new SwipeListener() {
                    @Override public void drag(int direction, float distance) { NativeDrawer.this.drag(distance, false); }
                    @Override public void release(int direction, boolean commit) {
                        if (!commit) show();
                        else if (close != null) close.run();
                        else dismiss();
                    }
                });
        sheet = new LinearLayout(ui.context) {
            // The blank sheet consumes taps, but its pressed state belongs only
            // to that background; navigation rows handle their own feedback.
            @Override protected void dispatchSetPressed(boolean pressed) {}
        };
        sheet.setOrientation(LinearLayout.VERTICAL);
        sheet.setBackgroundColor(right ? ui.elevated : ui.sidebar);
        sheet.setClickable(true);
        if (domain != null) domain.paint(sheet, next -> sheet.setBackgroundColor(right ? next.palette.elevated : next.palette.sidebar));
        sheet.setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO);
        addView(sheet, new FrameLayout.LayoutParams(ui.dp(right ? 360 : 298), -1, right ? Gravity.END : Gravity.START));
    }

    void addHeading(NativeUi ui, String name, String closeLabel, Runnable close) {
        LinearLayout header = ui.row();
        header.setPadding(ui.dp(16), 0, ui.dp(8), 0);
        TextView title = ui.bold(name, 15);
        title.setSingleLine(true);
        title.setEllipsize(TextUtils.TruncateAt.END);
        header.addView(title, new LinearLayout.LayoutParams(0, -2, 1));
        header.addView(ui.icon("close", 18, ui.t(closeLabel), close));
        NativeDomainPresentation domain = NativeDomainPresentation.find(ui);
        if (domain != null) { domain.text(title, "text.heading.sm"); header.setMinimumHeight(ui.dp(56)); }
        sheet.addView(header, new LinearLayout.LayoutParams(-1, domain == null ? ui.dp(56) : -2));
        sheet.addView(ui.divider());
    }

    void show() {
        show(true);
    }

    void limitSheetWidth(int width) { maximumSheetWidth = width; requestLayout(); }

    void show(boolean animate) {
        if (dismissing) return;
        dragging = false;
        if (animate) animateTo(0, null);
        else { stopAnimation(); hidden = 0; positionSheet(); }
    }

    /** Drag distances stay in pixels, including before the new drawer's first layout. */
    void drag(float distance, boolean opening) {
        if (dismissing) return;
        if (!dragging) {
            stopAnimation();
            dragging = true;
            this.opening = opening;
            dragOrigin = opening ? 1 : hidden;
            hidden = dragOrigin;
        }
        dragDistance = distance;
        positionSheet();
    }

    void dismiss() {
        if (dismissing) return;
        dragging = false;
        dismissing = true;
        setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO_HIDE_DESCENDANTS);
        Runnable remove = () -> {
            if (getParent() instanceof ViewGroup) ((ViewGroup) getParent()).removeView(this);
        };
        animateTo(1, remove);
    }

    private void animateTo(float target, Runnable complete) {
        stopAnimation();
        if (reduceMotion || !ValueAnimator.areAnimatorsEnabled() || hidden == target) {
            hidden = target; positionSheet();
            if (complete != null) complete.run();
            return;
        }
        ValueAnimator next = ValueAnimator.ofFloat(hidden, target);
        animation = next; animationComplete = complete;
        next.setDuration(200);
        next.setInterpolator(new PathInterpolator(.25f, .1f, .25f, 1));
        next.addUpdateListener(value -> { hidden = (float) value.getAnimatedValue(); positionSheet(); });
        next.addListener(new AnimatorListenerAdapter() {
            @Override public void onAnimationEnd(Animator animator) {
                if (animation != animator) return;
                animation = null; animationComplete = null;
                if (complete != null) complete.run();
            }
        });
        next.start();
    }

    private void positionSheet() {
        int width = sheet.getMeasuredWidth();
        if (width == 0 && getParent() instanceof ViewGroup) {
            ViewGroup parent = (ViewGroup) getParent();
            width = Math.min(maximumSheetWidth, Math.max(0, parent.getWidth() - parent.getPaddingLeft() - parent.getPaddingRight()
                    - getPaddingLeft() - getPaddingRight()));
        }
        if (dragging && width > 0) hidden = Math.max(0, Math.min(1, dragOrigin + (opening ? -1 : 1) * dragDistance / width));
        sheet.setTranslationX((right ? 1 : -1) * width * hidden);
    }

    @Override protected void onMeasure(int widthSpec, int heightSpec) {
        int width = MeasureSpec.getSize(widthSpec);
        int available = Math.max(0, width - getPaddingLeft() - getPaddingRight());
        sheet.getLayoutParams().width = Math.min(available, maximumSheetWidth);
        super.onMeasure(widthSpec, heightSpec);
        positionSheet();
    }

    private void stopAnimation() {
        if (animation == null) return;
        ValueAnimator previous = animation; animation = null; animationComplete = null;
        previous.removeAllUpdateListeners(); previous.removeAllListeners(); previous.cancel();
    }

    @Override protected void onDetachedFromWindow() {
        stopAnimation();
        super.onDetachedFromWindow();
    }
}
