package com.cloudgeek.spool.android;

import android.content.res.ColorStateList;
import android.view.View;
import android.view.ViewGroup;
import android.widget.TextView;
import java.util.WeakHashMap;
import java.util.function.Consumer;

/** 导航外壳显式登记角色；不改变 NativeUi.text 或遍历正文、适配器和未展开内容。 */
final class NativeNavigationPresentation {
    private final NativeUi ui;
    private final NativeChatPresentation chat;
    private final NativeDocumentPresentation document;
    private final NativeDomainPresentation domain;
    private final boolean prepared;
    private final WeakHashMap<TextView, Boolean> texts = new WeakHashMap<>();
    private final WeakHashMap<View, Boolean> paddings = new WeakHashMap<>();

    NativeNavigationPresentation(NativeUi ui) { this(ui, false); }

    NativeNavigationPresentation(NativeUi ui, boolean prepared) {
        this.ui = ui; this.prepared = prepared;
        chat = ui.chatPresentation; document = ui.documentPresentation; domain = NativeDomainPresentation.find(ui);
    }
    NativeNavigationPresentation(NativeDocumentPresentation document) {
        this.ui = document.ui; this.document = document; chat = null; domain = null; prepared = false;
    }
    /** 从原控件的真实单行度量保留目标，不给密度另设字号表或缩小原点击区域。 */
    void target(TextView view) {
        int free = View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED);
        view.measure(free, free);
        view.setMinimumHeight(Math.max(view.getMinimumHeight(), view.getMeasuredHeight()));
    }
    void text(TextView view, String role) {
        if (texts.put(view, Boolean.TRUE) != null) return;
        if (domain != null) domain.text(view, role);
        else if (document != null) {
            document.text(view, role, false);
            document.textColor(view, NativeTypography.resolve(role, "normal").colorName);
        } else if (chat != null) {
            if (prepared) chat.preparedLabel(view, role);
            else chat.text(view, role, false);
        } else ui.applyTypography(view, role, new NativeTypographyRuntime(), ui.dp(ui.context.getResources().getConfiguration().screenWidthDp));
    }
    void selectedText(TextView view, String role, boolean muted) {
        if (texts.containsKey(view)) return;
        text(view, role);
        keepColors(view, next -> {
            WebPalette palette = next.palette;
            return new ColorStateList(new int[][]{{android.R.attr.state_selected}, {}},
                    new int[]{palette.primary, muted ? palette.muted : palette.text});
        });
    }
    /** Disclosure 的旧 hover/focus 回调不能覆盖已登记的界面角色颜色。 */
    void disclosureLabel(TextView view) {
        if (texts.containsKey(view)) return;
        text(view, "text.label");
        keepColors(view, next -> ColorStateList.valueOf(next.palette.text));
    }
    void panelTab(NativePanelAction view) {
        text(view, "text.ui");
        keepColors(view, next -> {
            WebPalette palette = next.palette;
            return new ColorStateList(new int[][]{{android.R.attr.state_selected}, {}},
                    new int[]{palette.text, palette.muted});
        });
        beforeDraw(view, () -> panelSelection(view));
    }
    void panelSelection(NativePanelAction view) {
        int weight = NativeTypography.resolve(view.isSelected() ? "text.heading.sm" : "text.ui", "normal").fontWeight;
        if (view.fontWeight != weight) {
            view.fontWeight = weight; view.setTypeface(NativeTypefaces.weight(weight));
            if (NativeCjkFallback.containsCjk(view.getText())) view.refreshFallback();
        }
        if (view.getCompoundDrawableTintList() != view.getTextColors()) view.setCompoundDrawableTintList(view.getTextColors());
    }
    void textColor(TextView view, java.util.function.ToIntFunction<NativeAppearanceSnapshot> color) {
        keepColors(view, next -> ColorStateList.valueOf(color.applyAsInt(next)));
    }
    private void keepColors(TextView view, java.util.function.Function<NativeAppearanceSnapshot, ColorStateList> colors) {
        ColorStateList[] states = new ColorStateList[1];
        Runnable restore = () -> { if (view.getTextColors() != states[0]) view.setTextColor(states[0]); };
        paint(view, next -> { states[0] = colors.apply(next); restore.run(); });
        beforeDraw(view, restore);
    }
    private void beforeDraw(View view, Runnable restore) {
        // 度量更新可能不改变外框；在提交帧恢复原语义，不依赖 onLayout 的 bounds 改变。
        android.view.ViewTreeObserver.OnPreDrawListener draw = () -> { restore.run(); return true; };
        View.OnAttachStateChangeListener listener = new View.OnAttachStateChangeListener() {
            private android.view.ViewTreeObserver observer;
            public void onViewAttachedToWindow(View attached) {
                observer = view.getViewTreeObserver(); observer.addOnPreDrawListener(draw);
            }
            public void onViewDetachedFromWindow(View detached) {
                if (observer != null && observer.isAlive()) observer.removeOnPreDrawListener(draw);
                observer = null;
            }
        };
        view.addOnAttachStateChangeListener(listener);
        if (view.isAttachedToWindow()) listener.onViewAttachedToWindow(view);
    }
    void paint(View view, Consumer<NativeAppearanceSnapshot> painter) {
        if (domain != null) domain.paint(view, painter);
        else if (document != null) document.paint(view, painter);
        else if (chat != null) {
            if (prepared) chat.paintPrepared(view, painter);
            else chat.paint(view, painter);
        } else painter.accept(NativeCodePresentation.defaults(ui));
    }
    int spacing(NativeAppearanceSnapshot next, float normal) {
        return ui.dp(normal * NativeTypography.densitySpacing(next.preferences.value("layout", "density")));
    }
    float corner(NativeAppearanceSnapshot next, float normal) {
        return normal >= 50 ? normal : normal * NativeTypography.cornerScale(next.preferences.value("layout", "corner_style"));
    }
    void padding(View view, float top, float bottom) {
        if (paddings.put(view, Boolean.TRUE) != null) return;
        int left = view.getPaddingLeft(), right = view.getPaddingRight();
        paint(view, next -> view.setPadding(left, spacing(next, top), right, spacing(next, bottom)));
    }
    void margins(View view, float top, float bottom) {
        paint(view, next -> {
            ViewGroup.MarginLayoutParams at = (ViewGroup.MarginLayoutParams) view.getLayoutParams();
            int above = spacing(next, top), below = spacing(next, bottom);
            if (at.topMargin != above || at.bottomMargin != below) {
                at.topMargin = above; at.bottomMargin = below; view.setLayoutParams(at);
            }
        });
    }
    void gap(View view, float normal) {
        paint(view, next -> {
            ViewGroup.LayoutParams at = view.getLayoutParams(); int height = spacing(next, normal);
            if (at.height != height) { at.height = height; view.setLayoutParams(at); }
        });
    }
}
