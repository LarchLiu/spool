package com.cloudgeek.spool.android;

import android.content.Context;
import android.content.res.ColorStateList;
import android.graphics.Canvas;
import android.graphics.drawable.Drawable;
import android.graphics.drawable.GradientDrawable;
import android.graphics.drawable.StateListDrawable;
import android.os.Build;
import android.text.InputType;
import android.text.TextUtils;
import android.util.TypedValue;
import android.view.Gravity;
import android.view.MotionEvent;
import android.view.ViewConfiguration;
import android.view.View;
import android.widget.Button;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.TextView;

/** CSS-sized native primitives. Screens compose these instead of styling platform widgets. */
final class NativeUi {
    final Context context;
    boolean dark;
    boolean chinese;
    String locale;
    // 数值仍只来自生成的 WebPalette；存活 UI 的槽位可更新，不重新创建业务对象。
    int text, muted, subtle, line, green, primary, primaryHover, onPrimary, surface, sidebar, elevated, soft,
            hover, controlHover, controlActive, selected, input, header, atmosphere, borderStrong, error,
            errorBg, errorBorder, noticeBg, noticeText, notificationCompleted, notificationFailed,
            notificationApproval, shadow, track, thumb;
    NativeAppearanceRuntime appearanceRuntime;
    private WebPalette currentPalette;
    private NativeAppearanceSnapshot appearanceSnapshot;
    private java.lang.ref.WeakReference<NativeUi> presentationParent;
    NativePopover activePopover;
    NativeChatPresentation chatPresentation;
    NativeDocumentPresentation documentPresentation;
    NativeAvatars avatars;
    java.util.concurrent.Executor codeWorker;
    NativeSyntax syntax;
    NativeCjkFallback cjkFonts;
    NativeToolDetails toolDetails;
    final NativeIUIContext.Owner intelligentUI;
    final NativeMermaidCache mermaidCache = new NativeMermaidCache();
    java.util.function.Consumer<View> beforeDisclosure = view -> {};
    java.util.function.Function<String, org.json.JSONObject> people;

    NativeUi(Context context, boolean dark) {
        this(context, dark, false);
    }

    NativeUi(Context context, boolean dark, boolean chinese) {
        this(context, dark, chinese ? "zh-CN" : "en");
    }

    NativeUi(Context context, boolean dark, String locale) {
        this.context = context;
        this.intelligentUI = new NativeIUIContext.Owner(context);
        this.dark = dark;
        this.locale = locale;
        this.chinese = locale.startsWith("zh");
        palette(new WebPalette(dark)); NativeLocalPresentation.locale(context, locale, false);
    }

    /** 克隆界面来源而不是聊天/文档的度量与阅读区域，业务引用仍由原窗口拥有。 */
    void inherit(NativeUi parent) {
        NativeUi source = parent;
        while (source.presentationParent != null) {
            NativeUi next = source.presentationParent.get();
            if (next == null) break;
            source = next;
        }
        presentationParent = new java.lang.ref.WeakReference<>(source);
        appearanceRuntime = parent.appearanceRuntime != null ? parent.appearanceRuntime
                : parent.documentPresentation != null ? parent.documentPresentation.appearance
                : parent.chatPresentation == null ? null : parent.chatPresentation.appearanceRuntime();
        avatars = parent.avatars; syntax = parent.syntax; codeWorker = parent.codeWorker; cjkFonts = parent.cjkFonts;
        toolDetails = parent.toolDetails; people = parent.people; beforeDisclosure = parent.beforeDisclosure;
        NativeAppearanceSnapshot snapshot = appearanceRuntime == null ? parent.appearanceSnapshot : appearanceRuntime.snapshot();
        if (snapshot != null) refreshPresentation(snapshot, presentationLocale());
        else { dark = parent.dark; palette(parent.currentPalette()); }
    }

    String presentationLocale() {
        NativeUi parent = presentationParent == null ? null : presentationParent.get();
        return parent == null ? locale : parent.presentationLocale();
    }

    void refreshPresentation(boolean dark, String locale) {
        NativeAppearanceSnapshot snapshot = appearanceRuntime == null ? appearanceSnapshot : appearanceRuntime.snapshot();
        if (snapshot != null && snapshot.dark == dark) { refreshPresentation(snapshot, locale); return; }
        if (this.dark == dark && this.locale.equals(locale)) return;
        appearanceSnapshot = null;
        refreshPresentation(dark, locale, new WebPalette(dark));
    }

    /** 颜色事件只更新槽位与已登记 painter，不重新设置 locale 或文字度量。 */
    void refreshPresentation(NativeAppearanceSnapshot snapshot, String locale) {
        appearanceSnapshot = snapshot;
        refreshPresentation(snapshot.dark, locale, snapshot.palette);
    }

    private void refreshPresentation(boolean dark, String locale, WebPalette palette) {
        boolean localeChanged = !this.locale.equals(locale), paletteChanged = currentPalette != palette;
        if (this.dark == dark && !localeChanged && !paletteChanged) return;
        this.dark = dark; this.locale = locale; chinese = locale.startsWith("zh");
        palette(palette);
        if (localeChanged) NativeLocalPresentation.locale(context, locale, true);
        NativeLocalPresentation.refresh(this);
    }

    WebPalette currentPalette() { return currentPalette; }

    private void palette(WebPalette next) {
        currentPalette = next;
        text = next.text; muted = next.muted; subtle = next.subtle; line = next.line; green = next.green;
        primary = next.primary; primaryHover = next.primaryHover; onPrimary = next.onPrimary;
        surface = next.surface; sidebar = next.sidebar; elevated = next.elevated; soft = next.soft;
        hover = next.hover; controlHover = next.controlHover; controlActive = next.controlActive;
        selected = next.selected; input = next.input; header = next.header; atmosphere = next.atmosphere;
        borderStrong = next.borderStrong; error = next.error; errorBg = next.errorBg; errorBorder = next.errorBorder;
        noticeBg = next.noticeBg; noticeText = next.noticeText; notificationCompleted = next.notificationCompleted;
        notificationFailed = next.notificationFailed; notificationApproval = next.notificationApproval;
        shadow = next.shadow; track = next.track; thumb = next.thumb;
    }

    String label(String english, String simplifiedChinese) { return NativeLocalPresentation.text(this, english, simplifiedChinese); }

    String t(String key, Object... values) { return NativeLocalPresentation.text(this, key, values); }

    void dismissMenus() {
        if (activePopover != null) activePopover.dismiss();
    }

    // 仅在按下时获取焦点，始终透传点击；调用方的 performClick 和键盘／读屏按钮操作保持原样。
    @android.annotation.SuppressLint("ClickableViewAccessibility")
    void focusOnPress(View view) {
        view.setFocusable(true);
        view.setFocusableInTouchMode(true);
        view.setDefaultFocusHighlightEnabled(false);
        // A custom action must click on its first tap, even when it can take focus.
        view.setOnTouchListener((target, event) -> {
            if (event.getActionMasked() == android.view.MotionEvent.ACTION_DOWN) target.requestFocus();
            return false;
        });
    }

    void buttonKeys(View view) {
        view.setOnKeyListener((target, code, event) -> {
            if (code != android.view.KeyEvent.KEYCODE_SPACE || !target.isEnabled()) return false;
            if (event.getAction() == android.view.KeyEvent.ACTION_DOWN && event.hasNoModifiers()) {
                if (event.getRepeatCount() == 0) target.setPressed(true);
                return true;
            }
            if (event.getAction() == android.view.KeyEvent.ACTION_UP) {
                boolean pressed = target.isPressed(); target.setPressed(false);
                if (pressed && !event.isCanceled() && event.hasNoModifiers()) target.performClick();
                return pressed;
            }
            return false;
        });
    }

    ImageView avatar(org.json.JSONObject person, int size) {
        return avatars == null ? NativeAvatars.placeholder(this, size) : avatars.image(this, person, size);
    }

    int dp(float value) {
        return Math.round(value * context.getResources().getDisplayMetrics().density);
    }

    LinearLayout column() {
        LinearLayout view = new LinearLayout(context);
        view.setOrientation(LinearLayout.VERTICAL);
        return NativeLocalPresentation.observe(this, view);
    }

    NativeAttachmentDrop.Page workspace() {
        NativeAttachmentDrop.Page view = new NativeAttachmentDrop.Page(context);
        view.setBackground(workspaceBackground());
        // CSS box shadows overflow their border box without reserving layout space.
        view.setClipChildren(false);
        return NativeLocalPresentation.observe(this, view);
    }

    LinearLayout row() {
        LinearLayout view = new LinearLayout(context);
        view.setGravity(Gravity.CENTER_VERTICAL);
        return NativeLocalPresentation.observe(this, view);
    }

    LinearLayout padded(int horizontal, int vertical) {
        LinearLayout view = column();
        view.setPadding(dp(horizontal), dp(vertical), dp(horizontal), dp(vertical));
        return view;
    }

    GradientDrawable shape(int color, float radius, int border) {
        GradientDrawable drawable = new GradientDrawable();
        drawable.setColor(color);
        drawable.setCornerRadius(dp(radius));
        if (border != 0) drawable.setStroke(dp(1), border);
        NativeLocalPresentation.fill(this, drawable, color, border);
        return drawable;
    }

    GradientDrawable background(int color, int radius, boolean border) {
        return shape(color, radius, border ? line : 0);
    }

    Drawable states(int color, float radius, int border, int pressed, int disabled) {
        return states(color, radius, border, pressed, disabled, controlHover);
    }

    int focusRing() {
        NativeAppearanceSnapshot snapshot = appearanceRuntime == null ? appearanceSnapshot : appearanceRuntime.snapshot();
        return snapshot == null ? text : snapshot.themePalette.color("--focus-ring");
    }

    int controlBorder() {
        NativeAppearanceSnapshot snapshot = appearanceRuntime == null ? appearanceSnapshot : appearanceRuntime.snapshot();
        return snapshot == null ? borderStrong : snapshot.themePalette.color("--control-border-strong");
    }

    // 默认不增加外圈；快照已合并用户偏好与系统强制无障碍，不能在此覆盖系统信号。
    boolean moreContrast() {
        NativeAppearanceSnapshot snapshot = appearanceRuntime == null ? appearanceSnapshot : appearanceRuntime.snapshot();
        return snapshot != null && snapshot.moreContrast;
    }

    GradientDrawable focusShape(int color, float radius) {
        return focusShape(color, radius, 0);
    }

    /** 焦点强调与组件自身细边框分开绘制，普通模式及本地颜色刷新不改变边框几何。 */
    GradientDrawable focusShape(int color, float radius, int border) {
        GradientDrawable drawable = new GradientDrawable() {
            private final GradientDrawable outer = new GradientDrawable(), inner = new GradientDrawable();
            private int focus, fill;
            private boolean needsInner;
            // 普通 GradientState 无法重建这个语义化焦点绘制器。
            @Override public ConstantState getConstantState() { return null; }
            @Override public void draw(Canvas canvas) {
                super.draw(canvas);
                if (!moreContrast()) return;
                int next = focusRing(), background = getColor().getDefaultColor();
                if (next != focus || background != fill) {
                    focus = next; fill = background;
                    outer.setColor(0); outer.setStroke(dp(2), next); outer.setCornerRadius(dp(radius));
                    String base = String.format(java.util.Locale.ROOT, "#%06X", (background >>> 24 == 0 ? surface : background) & 0xffffff);
                    needsInner = NativePaletteColor.contrastRatio(String.format(java.util.Locale.ROOT, "#%06X", next & 0xffffff), base) < NativePaletteRules.minimumControlContrast;
                    if (needsInner) {
                        int ink = NativePaletteColor.contrastRatio("#000000", base) >= NativePaletteColor.contrastRatio("#FFFFFF", base) ? 0xff000000 : 0xffffffff;
                        inner.setColor(0); inner.setStroke(dp(2), ink); inner.setCornerRadius(Math.max(0, dp(radius) - dp(2)));
                    }
                }
                outer.setBounds(getBounds()); outer.draw(canvas);
                // 主动作同色背景需要内侧对比描边；它也只属于无障碍焦点强调。
                if (needsInner) {
                    android.graphics.Rect bounds = getBounds(); int inset = dp(2);
                    inner.setBounds(bounds.left + inset, bounds.top + inset, bounds.right - inset, bounds.bottom - inset); inner.draw(canvas);
                }
            }
        };
        drawable.setColor(color); drawable.setCornerRadius(dp(radius));
        if (border != 0) drawable.setStroke(dp(1), border);
        NativeLocalPresentation.fill(this, drawable, color, border);
        return drawable;
    }

    Drawable sendStates(int color, float radius, int pressed, int hovered) {
        GradientDrawable disabled = shape(controlBorder(), radius, 0);
        NativeLocalPresentation.controlBorder(this, disabled);
        return states(color, radius, 0, pressed, disabled, hovered);
    }

    Drawable states(int color, float radius, int border, int pressed, int disabled, int hovered) {
        return states(color, radius, border, pressed, shape(disabled, radius, border), hovered);
    }

    Drawable fieldStates(int color, float radius) {
        return fieldStates(color, radius, color, color, controlHover);
    }

    // 普通文本框与弹窗共用装饰边框；必要控件仍保留 controlBorder 的校准色。
    Drawable fieldStates(int color, float radius, int pressed, int disabled, int hovered) {
        return states(color, radius, borderStrong, pressed, shape(disabled, radius, borderStrong), hovered, "borderStrong");
    }

    Drawable controlStates(int color, float radius, int pressed, int disabled, int hovered) {
        int border = controlBorder();
        return states(color, radius, border, pressed, shape(disabled, radius, border), hovered, "controlBorder");
    }

    private Drawable states(int color, float radius, int border, int pressed, GradientDrawable disabled, int hovered) {
        return states(color, radius, border, pressed, disabled, hovered, null);
    }

    private Drawable states(int color, float radius, int border, int pressed, GradientDrawable disabled, int hovered, String strokeSlot) {
        java.util.function.UnaryOperator<GradientDrawable> bind = shape -> {
            if (strokeSlot != null) NativeLocalPresentation.controlStroke(this, shape, strokeSlot);
            return shape;
        };
        StateListDrawable drawable = new StateListDrawable();
        drawable.addState(new int[] {-android.R.attr.state_enabled}, bind.apply(disabled));
        drawable.addState(new int[] {android.R.attr.state_focused, android.R.attr.state_pressed}, bind.apply(focusShape(pressed, radius, border)));
        drawable.addState(new int[] {android.R.attr.state_focused, android.R.attr.state_hovered}, bind.apply(focusShape(hovered, radius, border)));
        drawable.addState(new int[] {android.R.attr.state_focused}, bind.apply(focusShape(color, radius, border)));
        drawable.addState(new int[] {android.R.attr.state_pressed}, bind.apply(shape(pressed, radius, border)));
        drawable.addState(new int[] {android.R.attr.state_hovered}, bind.apply(shape(hovered, radius, border)));
        drawable.addState(new int[0], bind.apply(shape(color, radius, border)));
        return drawable;
    }

    Drawable workspaceBackground() {
        return new NativeAtmosphere(this, false);
    }

    Drawable storyBackground() {
        return new NativeAtmosphere(this, true);
    }

    void typography(TextView view, int size, int color, int weight) {
        typography(view, (float) size, color, weight);
    }

    void typography(TextView view, float size, int color, int weight) {
        view.setTextSize(TypedValue.COMPLEX_UNIT_SP, size);
        view.setTextColor(color);
        NativeLocalPresentation.observe(this, view); NativeLocalPresentation.ink(this, view, color);
        java.util.Locale textLocale = java.util.Locale.forLanguageTag(locale);
        // API 26 的同值 locale setter 仍请求布局；保留单语言契约，只提交真实变化。
        if (view.getTextLocales().size() != 1 || !textLocale.equals(view.getTextLocale()))
            view.setTextLocale(textLocale);
        view.setIncludeFontPadding(false);
        view.setLetterSpacing(0);
        view.setFontFeatureSettings("kern");
        view.setTypeface(NativeTypefaces.weight(weight));
        if (Build.VERSION.SDK_INT >= 28) view.setFallbackLineSpacing(view instanceof ActionButton || view instanceof NativeTextView && ((NativeTextView) view).normalFallback);
        if (view instanceof ActionButton) {
            ActionButton button = (ActionButton) view;
            button.fallback = cjkFonts == null ? NativeCjkFallback.system() : cjkFonts;
            button.locale = locale;
            button.fontWeight = weight;
            if (Build.VERSION.SDK_INT < 28 && NativeCjkFallback.containsCjk(button.getText())) button.setText(button.getText());
        }
        if (view instanceof NativeTextView) {
            NativeTextView text = (NativeTextView) view; text.fontWeight = weight;
            text.fallback = cjkFonts == null ? NativeCjkFallback.system() : cjkFonts;
            if (NativeCjkFallback.containsCjk(text.getText())) text.refreshFallback();
        }
    }

    /** 显式角色绑定；聊天、文档和窗口各自提供可用宽度与局部运行时。 */
    void applyTypography(TextView view, String role, NativeTypographyRuntime runtime, int availableWidthPx) {
        int editorWidth = chatPresentation == null ? availableWidthPx : chatPresentation.viewportWidth();
        NativeTypography.TextStyle style = NativeTypography.resolve(role, runtime.textSize(),
                editorWidth <= dp(NativeTypography.NARROW_EDITOR_MAX_WIDTH), null);
        String features = view.getFontFeatureSettings();
        typography(view, style.fontSizeSp, chatPresentation == null ? NativeTypography.color(currentPalette(), style.colorRole)
                : chatPresentation.color(style.colorName), style.fontWeight);
        if (features != null && features.contains("tnum")) view.setFontFeatureSettings(features);
        if (style.fontFamily.equals("monospace")) view.setTypeface(android.graphics.Typeface.create("monospace", android.graphics.Typeface.NORMAL));
        view.setLetterSpacing(style.letterSpacingEm);
        if (view instanceof NativeAutosizeInput) ((NativeAutosizeInput) view).bindTypographyLineHeight(style.lineHeight);
        else lineHeight(view, style.lineHeight);
        // 字度量 setter 自行触发布局；Spinner 回收行重复附着时不能无条件再排一次。
        view.invalidate();
    }

    boolean chatText(TextView view, String role, boolean readingRow) {
        if (chatPresentation == null) return false;
        chatPresentation.text(view, role, readingRow);
        return true;
    }

    int chatColor(String role, int legacy) {
        return chatPresentation == null ? legacy : chatPresentation.color(role);
    }

    int chatSpacing(float normal) { return chatPresentation == null ? dp(normal) : chatPresentation.spacing(normal); }

    void chatIcon(IconButton view, float radius, boolean softPressed) {
        if (chatPresentation == null) return;
        view.chatBound = true;
        chatPresentation.paint(view, snapshot -> {
            if (snapshot.paletteChanged)
                view.setImageTintList(view.tintColors(chatColor(view.send ? "onPrimary" : "muted", muted)));
            if (snapshot.paletteChanged || snapshot.shapeChanged) {
                float corner = radius >= 50 ? radius : chatPresentation.corner(radius);
                view.setBackground(view.send ? sendStates(chatColor("primary", primary), corner,
                        chatColor("primaryHover", primaryHover), chatColor("primaryHover", primaryHover))
                        : states(0, corner, 0, chatColor(softPressed ? "soft" : "controlActive", controlActive),
                                0, chatColor("controlHover", controlHover)));
            }
            view.reduceMotion = snapshot.reduceMotion;
            view.updateSpin();
        });
    }

    void normalFallbackLineSpacing(TextView view) {
        if (view instanceof NativeTextView) ((NativeTextView) view).normalFallback = true;
        if (Build.VERSION.SDK_INT >= 28) view.setFallbackLineSpacing(true);
        else if (view instanceof NativeTextView) {
            NativeTextView text = (NativeTextView) view;
            text.fallback = cjkFonts == null ? NativeCjkFallback.system() : cjkFonts;
            text.refreshFallback();
        }
    }

    static int staticFontWeight(int weight) {
        if (weight < 400) return weight >= 300 ? 300 : 100;
        if (weight <= 500) return weight == 400 ? 400 : 500;
        return weight <= 700 ? 700 : 900;
    }

    void lineHeight(TextView view, float multiplier) {
        float natural = view.getPaint().getFontMetrics().descent - view.getPaint().getFontMetrics().ascent;
        view.setLineSpacing(view.getTextSize() * multiplier - natural, 1);
        if (view instanceof NativeTextView) {
            NativeTextView text = (NativeTextView) view;
            float density = context.getResources().getDisplayMetrics().density;
            text.lineBox = text.cssFontMetrics ? cssLineBox(view.getTextSize(), multiplier, density) : view.getTextSize() * multiplier;
            if (text.fixedLineBox) text.applyLineBox();
        }
    }

    /** Blink 的字号和行框以 1/64 CSS 像素量化，裁剪预算与实际原生文字使用同一规则。 */
    static float cssLineBox(float sizePx, float multiplier, float density) {
        float usedSize = (float) Math.floor(sizePx / density * 64) / 64;
        return (float) Math.floor(usedSize * multiplier * 64) / 64 * density;
    }

    /** SIMPLE 与 API 23 的 Layout 常量同值；编译期内联，不加载 API 29 的 LineBreaker。 */
    @android.annotation.SuppressLint("InlinedApi")
    static void simpleBreakStrategy(TextView view) {
        view.setBreakStrategy(android.graphics.text.LineBreaker.BREAK_STRATEGY_SIMPLE);
    }

    void fixedLineHeight(TextView view, float multiplier) {
        lineHeight(view, multiplier);
        if (view instanceof NativeTextView) {
            ((NativeTextView) view).fixedLineBox = true;
            ((NativeTextView) view).applyLineBox();
        }
        // CSS distributes extra leading above and below the glyphs, including the last line.
        view.setGravity((view.getGravity() & ~Gravity.VERTICAL_GRAVITY_MASK) | Gravity.CENTER_VERTICAL);
    }

    /** Explicit Markdown struts; editable inputs retain their existing native metric path. */
    void cssLineHeight(TextView view, float multiplier) {
        if (view instanceof NativeTextView) ((NativeTextView) view).cssFontMetrics = true;
        fixedLineHeight(view, multiplier);
    }

    /** CSS normal-height labels use rounded CSS font metrics, including their real fallback runs. */
    void cssNormalLabel(TextView view) {
        if (!(view instanceof NativeTextView)) return;
        NativeTextView text = (NativeTextView) view;
        float density = view.getResources().getDisplayMetrics().density;
        android.text.TextPaint base = new android.text.TextPaint(view.getPaint());
        base.setTextSize((float) Math.floor(base.getTextSize() / density * 64) / 64);
        android.graphics.Paint.FontMetrics primary = base.getFontMetrics();
        float ascent = Math.round(-primary.ascent), descent = Math.round(primary.descent);
        if (view.getText() instanceof android.text.Spanned) {
            android.text.Spanned value = (android.text.Spanned) view.getText();
            for (int start = 0; start < value.length();) {
                int end = value.nextSpanTransition(start, value.length(), android.text.style.MetricAffectingSpan.class);
                android.text.TextPaint run = new android.text.TextPaint(base);
                for (android.text.style.MetricAffectingSpan span : value.getSpans(start, end, android.text.style.MetricAffectingSpan.class)) span.updateMeasureState(run);
                android.graphics.Paint.FontMetrics metrics = run.getFontMetrics();
                ascent = Math.max(ascent, Math.round(-metrics.ascent)); descent = Math.max(descent, Math.round(metrics.descent)); start = end;
            }
        }
        text.cssNormalAscent = ascent; text.cssFontMetrics = true; text.fixedLineBox = true;
        text.lineBox = (ascent + descent) * density; text.applyLineBox();
    }

    void preciseText(TextView view) {
        preciseText(view, false);
    }

    void preciseText(TextView view, boolean ceilAdvance) {
        view.getPaint().setLinearText(true); view.getPaint().setSubpixelText(true);
        if (view instanceof NativeTextView) {
            ((NativeTextView) view).roundWidth = true;
            ((NativeTextView) view).ceilWidth = ceilAdvance;
        }
    }

    static float cssTextHeight(TextView view) {
        if (view instanceof NativeTextView && ((NativeTextView) view).fixedLineBox)
            return ((NativeTextView) view).lineBox * view.getLineCount() + view.getCompoundPaddingTop() + view.getCompoundPaddingBottom();
        return view.getMeasuredHeight();
    }

    static float cssTextOrigin(TextView owner) {
        return cssBlockOrigin(owner) + owner.getTotalPaddingTop();
    }

    static float cssBlockOrigin(View owner) {
        float y = 0;
        // Scrolling translates the already-painted document; it must not re-snap its text or underline.
        for (View view = owner; view.getParent() instanceof View; view = (View) view.getParent()) {
            // A virtual transcript row is a CSS origin boundary. Its own position depends on
            // placeholder heights above it; without this, one corrected row re-snaps every
            // mounted text view below and rebuilds their layouts during a fling.
            if (view instanceof NativeTranscriptViewport.Row || view instanceof NativeMarkwonHistory.ChromeRow) break;
            y += view.getTop();
        }
        return y;
    }

    static void cssTextRounding(View view, float y) {
        if (!(view instanceof NativeTextView) || !((NativeTextView) view).cssFontMetrics) return;
        NativeTextView text = (NativeTextView) view;
        text.cssPositioned = true; text.cssRoundingY = y; text.observeOrigin();
    }

    static void alignCssText(View view) {
        if (view instanceof NativeTextView) ((NativeTextView) view).alignOrigin();
    }

    TextView text(String value, int size, int color) {
        TextView view = new NativeTextView(context);
        typography(view, size, color, 400);
        lineHeight(view, 1.2f);
        view.setText(value);
        return view;
    }

    TextView bold(String value, int size) {
        TextView view = text(value, size, text);
        typography(view, size, text, 600);
        return view;
    }

    TextView eyebrow(String value, int size, float spacing) {
        TextView view = text(value, size, muted);
        typography(view, size, muted, 650);
        view.setLetterSpacing(spacing);
        return view;
    }

    static final class ActionButton extends Button {
        NativeCjkFallback fallback;
        String locale = "";
        int fontWeight = 400;
        private boolean centerLabelInk;
        private final android.graphics.Rect labelInk = new android.graphics.Rect();
        ActionButton(Context context) { super(context); }
        /** 仅纯文字单行选项卡选择光学居中，保留行框、测量、背景与图标几何。 */
        void opticalLabelCenter() { centerLabelInk = true; invalidate(); }
        private java.util.function.UnaryOperator<Drawable> topIcon;
        void transformTopIcon(java.util.function.UnaryOperator<Drawable> transform) { topIcon = transform; }
        @Override public void setCompoundDrawables(Drawable left, Drawable top, Drawable right, Drawable bottom) {
            super.setCompoundDrawables(left, top != null && topIcon != null ? topIcon.apply(top) : top, right, bottom);
        }
        @Override public void setCompoundDrawablesRelative(Drawable start, Drawable top, Drawable end, Drawable bottom) {
            // 图标替换不一定改变父布局尺寸，必须在设置时绑定，而不是等下一次 onLayout。
            super.setCompoundDrawablesRelative(start, top != null && topIcon != null ? topIcon.apply(top) : top, end, bottom);
        }
        @Override protected void onDraw(Canvas canvas) {
            if (!centerLabelInk || length() == 0 || getLayout() == null || getLayout().getLineCount() != 1) {
                super.onDraw(canvas); return;
            }
            for (Drawable icon : getCompoundDrawablesRelative()) if (icon != null) { super.onDraw(canvas); return; }
            CharSequence source = getText();
            if (source instanceof android.text.Spanned && ((android.text.Spanned) source).getSpans(0, source.length(),
                    android.text.style.ReplacementSpan.class).length > 0) { super.onDraw(canvas); return; }
            String displayed = getLayout().getText().toString();
            getPaint().getTextBounds(displayed, 0, displayed.length(), labelInk);
            if (labelInk.isEmpty()) { super.onDraw(canvas); return; }
            float offset = getHeight() / 2f - getBaseline() - labelInk.exactCenterY();
            int save = canvas.save();
            try { canvas.translate(0, offset); super.onDraw(canvas); }
            finally { canvas.restoreToCount(save); }
        }
        @Override public void setText(CharSequence value, BufferType type) {
            value = NativeLocalPresentation.normalize(value);
            NativeLocalPresentation.text(this, value);
            // Before API 28, explicit fallback runs supply the metrics needed to
            // center CJK labels; newer TextView versions measure fallback fonts.
            if (Build.VERSION.SDK_INT < 28 && fallback != null)
                value = fallback.apply(value, locale, fontWeight);
            super.setText(value, type);
        }
        @Override public void setEnabled(boolean enabled) {
            super.setEnabled(enabled);
            setAlpha(enabled ? 1 : .45f);
        }
    }

    Button button(String title, boolean accent, Runnable click) {
        ActionButton view = new ActionButton(context);
        typography(view, 12, accent ? onPrimary : text, 400);
        view.setText(title);
        view.setAllCaps(false);
        view.setGravity(Gravity.CENTER);
        view.setMinHeight(0);
        view.setMinimumHeight(0);
        view.setMinWidth(0);
        view.setMinimumWidth(0);
        view.setPadding(dp(13), dp(9), dp(13), dp(9));
        view.setStateListAnimator(null);
        view.setDefaultFocusHighlightEnabled(false);
        view.setBackground(states(accent ? primary : soft, 9, 0,
                accent ? primaryHover : controlActive, accent ? primary : soft,
                accent ? primaryHover : controlHover));
        view.setOnClickListener(v -> click.run());
        return view;
    }

    Button quietButton(String title, Runnable click) {
        Button view = button(title, false, click);
        view.setTextColor(muted);
        NativeLocalPresentation.ink(this, view, muted);
        view.setBackground(states(0x00000000, 9, 0, controlActive, 0x00000000));
        return view;
    }

    void setButtonIcon(Button button, String icon) {
        setButtonIcon(button, icon, 14, false);
    }

    void setButtonIcon(TextView view, String icon, int size, boolean end) {
        Drawable drawable = NativeIcons.drawable(context, icon, view.getCurrentTextColor(), dp(size));
        view.setCompoundDrawablesRelative(end ? null : drawable, null, end ? drawable : null, null);
        view.setCompoundDrawablePadding(dp(6));
    }

    EditText field(String hint, boolean password) {
        EditText view = new EditText(context);
        view.setDefaultFocusHighlightEnabled(false);
        view.setSingleLine(true);
        view.setInputType(InputType.TYPE_CLASS_TEXT | (password
                ? InputType.TYPE_TEXT_VARIATION_PASSWORD : InputType.TYPE_TEXT_FLAG_CAP_SENTENCES));
        typography(view, 16, text, 400);
        view.setHintTextColor(muted);
        view.setHint(NativeLocalPresentation.normalize(hint));
        NativeLocalPresentation.hint(view, view.getHint());
        view.setGravity(Gravity.CENTER_VERTICAL);
        view.setPadding(dp(13), dp(12), dp(13), dp(12));
        view.setBackground(fieldStates(input, 9));
        return view;
    }

    View divider() {
        View view = new View(context);
        GradientDrawable background = shape(line, 0, 0);
        NativeLocalPresentation.fill(this, background, "line");
        view.setBackground(background);
        view.setLayoutParams(new LinearLayout.LayoutParams(-1, dp(1)));
        return view;
    }

    View space(int height) {
        View view = new View(context);
        view.setLayoutParams(new LinearLayout.LayoutParams(1, dp(height)));
        return view;
    }

    // 依赖 NativeUi、图标与发送按钮语义，仅程序化构造，不支持 XML 布局加载。
    @android.annotation.SuppressLint("ViewConstructor")
    static final class IconButton extends ImageView {
        private final NativeUi ui;
        private String kind;
        private int size;
        private final boolean send;
        private android.animation.ValueAnimator spin;
        private float glyphRotation;
        private boolean reduceMotion, chatBound;
        IconButton(NativeUi ui, String kind, int size, boolean send) {
            super(ui.context);
            this.ui = ui;
            this.size = size;
            this.send = send;
            setScaleType(ScaleType.CENTER);
            setKind(kind);
            NativeDomainPresentation domain = NativeDomainPresentation.find(ui);
            if (domain != null) domain.paint(this, this::presentationMotion);
            else if (ui.documentPresentation != null) ui.documentPresentation.paint(this, this::presentationMotion);
            else if (ui.chatPresentation != null) ui.chatPresentation.paint(this, this::presentationMotion);
        }
        private void presentationMotion(NativeAppearanceSnapshot snapshot) {
            reduceMotion = snapshot.reduceMotion; updateSpin();
        }
        // 深色启用图标保持白色，浅色沿用 onPrimary；禁用图标统一沿用默认深色灰色。
        ColorStateList tintColors(int color) {
            return send ? new ColorStateList(new int[][] {new int[] {-android.R.attr.state_enabled}, new int[0]},
                    new int[] {0xffbbbbb8, ui.dark ? 0xffffffff : color}) : ColorStateList.valueOf(color);
        }
        void setKind(String kind) {
            setKind(kind, size);
        }
        void setKind(String kind, int size) {
            if (kind.equals(this.kind) && size == this.size) return;
            this.kind = kind;
            this.size = size;
            int glyphSize = send ? kind.equals("stop") ? 14 : kind.equals("spinner") ? 18 : 20 : size;
            ColorStateList ink = tintColors(send ? ui.onPrimary : ui.muted);
            setImageDrawable(NativeIcons.drawable(ui.context, kind, ink.getColorForState(getDrawableState(), ink.getDefaultColor()), ui.dp(glyphSize)));
            if (send) setImageTintList(ink);
            NativeLocalPresentation.imageInk(ui, this, send ? "onPrimary" : "muted");
            // CENTER uses intrinsic size; FIT_CENTER respects the requested CSS glyph size.
            setScaleType(ScaleType.FIT_CENTER);
            int pad = ui.dp((32 - glyphSize) / 2f);
            setPadding(pad, pad, pad, pad);
            if (send) setBackground(ui.sendStates(chatBound ? ui.chatColor("primary", ui.primary) : ui.primary, 50,
                    chatBound ? ui.chatColor("primaryHover", ui.primaryHover) : ui.primaryHover,
                    chatBound ? ui.chatColor("primaryHover", ui.primaryHover) : ui.primaryHover));
            updateSpin();
        }
        private void updateSpin() {
            if ("spinner".equals(kind) && isAttachedToWindow() && isShown() && getWindowVisibility() == VISIBLE
                    && !reduceMotion && android.animation.ValueAnimator.areAnimatorsEnabled()) {
                if (spin != null) return;
                spin = android.animation.ValueAnimator.ofFloat(0, 360);
                spin.setDuration(800); spin.setRepeatCount(android.animation.ValueAnimator.INFINITE);
                spin.setInterpolator(new android.view.animation.LinearInterpolator());
                spin.addUpdateListener(value -> { glyphRotation = (float) value.getAnimatedValue(); invalidate(); });
                spin.start();
            } else {
                if (spin != null) { spin.cancel(); spin = null; }
                glyphRotation = 0; invalidate();
            }
        }
        @Override protected void onDraw(Canvas canvas) {
            int save = canvas.save(); canvas.rotate(glyphRotation, getWidth() / 2f, getHeight() / 2f);
            super.onDraw(canvas); canvas.restoreToCount(save);
        }
        @Override protected void onAttachedToWindow() { super.onAttachedToWindow(); updateSpin(); }
        @Override protected void onDetachedFromWindow() { if (spin != null) { spin.cancel(); spin = null; } glyphRotation = 0; super.onDetachedFromWindow(); }
        @Override protected void onVisibilityChanged(View changed, int visibility) { super.onVisibilityChanged(changed, visibility); updateSpin(); }
        @Override protected void onWindowVisibilityChanged(int visibility) { super.onWindowVisibilityChanged(visibility); updateSpin(); }
        @Override public void setEnabled(boolean enabled) {
            super.setEnabled(enabled);
            setAlpha(enabled || send ? 1 : .45f);
        }
    }

    IconButton icon(String kind, String label, Runnable click) {
        return icon(kind, 18, label, click);
    }

    IconButton icon(String kind, int size, String label, Runnable click) {
        IconButton view = new IconButton(this, kind, size, false);
        view.setContentDescription(NativeLocalPresentation.normalize(label));
        view.setFocusable(true);
        view.setDefaultFocusHighlightEnabled(false);
        view.setBackground(states(0x00000000, 50, 0, controlActive, 0x00000000));
        view.setOnClickListener(v -> click.run());
        view.setLayoutParams(new LinearLayout.LayoutParams(dp(32), dp(32)));
        return NativeLocalPresentation.observe(this, view);
    }

    IconButton sendButton(String label, Runnable click) {
        IconButton view = new IconButton(this, "send", 20, true);
        view.setContentDescription(NativeLocalPresentation.normalize(label));
        view.setFocusable(true);
        view.setOnClickListener(v -> click.run());
        view.setLayoutParams(new LinearLayout.LayoutParams(dp(32), dp(32)));
        return NativeLocalPresentation.observe(this, view);
    }

    ImageView decorativeIcon(String kind, int size) {
        ImageView view = new ImageView(context);
        view.setImageDrawable(NativeIcons.drawable(context, kind, muted, dp(size)));
        NativeLocalPresentation.imageInk(this, view, "muted");
        view.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
        view.setLayoutParams(new LinearLayout.LayoutParams(dp(size), dp(size)));
        return view;
    }

    ImageView logo(int size) {
        ImageView view = new ImageView(context);
        view.setImageResource(R.drawable.spool_logo);
        view.setContentDescription("Spool");
        view.setLayoutParams(new LinearLayout.LayoutParams(dp(size), dp(size)));
        return view;
    }

    LinearLayout toolbar(String title, Runnable back) {
        LinearLayout view = row();
        view.setPadding(dp(16), 0, dp(16), 0);
        view.setMinimumHeight(dp(50));
        view.addView(icon("back", 18, label("Back", "返回"), back));
        TextView label = bold(title, 12);
        if (!chatText(label, "text.heading.sm", false)) NativeDomainPresentation.bindText(this, label, "text.heading.sm");
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(0, -2, 1);
        params.setMarginStart(dp(10));
        view.addView(label, params);
        return view;
    }

    IconButton sidebarButton(Runnable open) {
        return icon("menu", 18, label("Open sidebar", "打开侧边栏"), open);
    }

    final class Header extends LinearLayout {
        final TextView title, subtitle;
        final LinearLayout titleAction;
        final ImageView titleChevron;
        final LinearLayout online;
        final NativeMeetingPulse meetingPulse;
        final IconButton filesButton, newChatButton;
        private Object peopleSignature;
        private int peopleCount, unreadCount;
        private boolean optionsVisible;
        Header(String titleText, String subtitleText, Runnable menu, Runnable people, Runnable files) {
            super(context);
            setGravity(Gravity.CENTER_VERTICAL);
            setPadding(dp(16), 0, dp(16), 0);
            setBackgroundColor(header);
            addView(sidebarButton(menu));
            LinearLayout titles = column();
            title = bold(titleText, 12);
            subtitle = text(subtitleText, 12, muted);
            title.setSingleLine();
            title.setEllipsize(TextUtils.TruncateAt.END);
            subtitle.setSingleLine();
            subtitle.setEllipsize(TextUtils.TruncateAt.END);
            subtitle.setLetterSpacing(.02f);
            preciseText(title); preciseText(subtitle);
            titleAction = new LinearLayout(context) {
                @Override protected void onMeasure(int widthSpec, int heightSpec) {
                    int available = Math.max(0, MeasureSpec.getSize(widthSpec) - (titleChevron.getVisibility() == GONE ? 0 : dp(18)));
                    if (title.getMaxWidth() != available) title.setMaxWidth(available);
                    super.onMeasure(widthSpec, heightSpec);
                }
            };
            titleAction.setGravity(Gravity.CENTER_VERTICAL);
            titleAction.setMinimumHeight(dp(24));
            titleAction.setBackground(titleBackground(6, controlActive));
            // 用文字下划线标识焦点，保留无外框设计且不改变标题尺寸。
            titleAction.setOnFocusChangeListener((view, focused) -> title.setPaintFlags(focused
                    ? title.getPaintFlags() | android.graphics.Paint.UNDERLINE_TEXT_FLAG
                    : title.getPaintFlags() & ~android.graphics.Paint.UNDERLINE_TEXT_FLAG));
            titleAction.addView(title, new LinearLayout.LayoutParams(-2, -2));
            titleChevron = decorativeIcon("chevron_down", 13);
            LinearLayout.LayoutParams arrow = new LinearLayout.LayoutParams(dp(13), dp(13));
            arrow.setMarginStart(dp(5));
            titleAction.addView(titleChevron, arrow);
            titleChevron.setVisibility(View.GONE);
            titles.addView(titleAction, new LinearLayout.LayoutParams(-1, -2));
            meetingPulse = new NativeMeetingPulse(NativeUi.this);
            newChatButton = icon("square-pen", 14, t("New chat"), () -> {});
            newChatButton.setPadding(dp(4), dp(3), dp(4), dp(3));
            newChatButton.setVisibility(View.GONE);
            LinearLayout project = new LinearLayout(context) {
                @Override protected void onMeasure(int widthSpec, int heightSpec) {
                    subtitle.setMaxWidth(Math.max(0, MeasureSpec.getSize(widthSpec)
                            - (newChatButton.getVisibility() == GONE ? 0 : dp(26))
                            - (meetingPulse.getVisibility() == GONE ? 0 : dp(22))));
                    super.onMeasure(widthSpec, heightSpec);
                }
            };
            project.setGravity(Gravity.CENTER_VERTICAL);
            project.addView(subtitle, new LinearLayout.LayoutParams(-2, -2));
            LinearLayout.LayoutParams create = new LinearLayout.LayoutParams(dp(22), dp(20));
            create.setMarginStart(dp(4));
            project.addView(newChatButton, create);
            project.addView(meetingPulse, new LinearLayout.LayoutParams(dp(22), dp(16)));
            LinearLayout.LayoutParams sub = new LinearLayout.LayoutParams(-1, -2);
            sub.topMargin = dp(1);
            titles.addView(project, sub);
            LinearLayout.LayoutParams copy = new LinearLayout.LayoutParams(0, -2, 1);
            copy.setMarginStart(dp(10));
            copy.setMarginEnd(dp(8));
            addView(titles, copy);
            online = row();
            online.setContentDescription(label("People chat", "成员聊天"));
            online.setFocusable(true);
            online.setBackground(states(0x00000000, 9, 0, controlActive, 0x00000000));
            online.setOnClickListener(v -> people.run());
            bindPeople(java.util.Collections.emptyList());
            online.setMinimumHeight(dp(32));
            addView(online, new LinearLayout.LayoutParams(-2, -2));
            LinearLayout.LayoutParams file = new LinearLayout.LayoutParams(dp(32), dp(32));
            file.setMarginStart(dp(8));
            filesButton = icon("files", 18, label("Open file sidebar", "打开文件侧边栏"), files);
            addView(filesButton, file);
            // The separate divider completes the CSS 50px border box, also at fractional DPR.
            setLayoutParams(new LinearLayout.LayoutParams(-1, chatPresentation == null ? dp(50) - dp(1) : -2));
            if (chatPresentation != null) {
                setMinimumHeight(dp(50) - dp(1));
                chatText(title, "text.ui", false); chatText(subtitle, "text.meta", false);
                chatIcon(filesButton, 50, false); chatIcon(newChatButton, 50, false);
                chatIcon((IconButton) getChildAt(0), 50, false);
                chatPresentation.paint(this, snapshot -> {
                    titleAction.setContentDescription(optionsVisible ? t("Chat options") + ": " + title.getText() : null);
                    online.setContentDescription(t("{count} online", "count", peopleCount)
                            + (unreadCount > 0 ? ", " + t("{count} unread messages", "count", unreadCount) : ""));
                    if (snapshot.paletteChanged) {
                        setBackgroundColor(chatColor("header", header));
                        titleChevron.setImageTintList(ColorStateList.valueOf(chatColor("muted", muted)));
                    }
                    if (snapshot.paletteChanged || snapshot.shapeChanged) {
                        titleAction.setBackground(titleBackground(chatPresentation.corner(6), chatColor("controlActive", controlActive)));
                        online.setBackground(states(0, chatPresentation.corner(9), 0, chatColor("controlActive", controlActive), 0));
                    }
                    if (snapshot.layoutChanged) setPadding(dp(16), 0, dp(16), 0);
                });
            }
        }

        // 标题保留按下与悬停反馈，但聚焦不绘制外框；其他按钮仍使用通用焦点背景。
        private Drawable titleBackground(float radius, int active) {
            StateListDrawable background = new StateListDrawable();
            background.addState(new int[] {-android.R.attr.state_enabled}, shape(0, radius, 0));
            background.addState(new int[] {android.R.attr.state_pressed}, shape(active, radius, 0));
            background.addState(new int[] {android.R.attr.state_hovered}, shape(controlHover, radius, 0));
            background.addState(new int[0], shape(0, radius, 0));
            return background;
        }

        void chatOptions(boolean visible, boolean enabled, Runnable open) {
            optionsVisible = visible;
            titleChevron.setVisibility(visible ? View.VISIBLE : View.GONE);
            titleAction.setEnabled(enabled);
            titleAction.setFocusable(visible);
            titleAction.setContentDescription(visible ? t("Chat options") + ": " + title.getText() : null);
            titleAction.setOnClickListener(visible ? view -> open.run() : null);
            titleAction.setClickable(visible);
            titleAction.setAccessibilityDelegate(new View.AccessibilityDelegate() {
                @Override public void onInitializeAccessibilityNodeInfo(View view, android.view.accessibility.AccessibilityNodeInfo info) {
                    super.onInitializeAccessibilityNodeInfo(view, info);
                    if (visible) info.setClassName("android.widget.Button");
                }
            });
            if (visible) {
                focusOnPress(titleAction);
                buttonKeys(titleAction);
            }
        }

        void bindPeople(java.util.List<org.json.JSONObject> people) {
            bindPeople(people, 0);
        }

        void bindPeople(java.util.List<org.json.JSONObject> people, int unread) {
            peopleCount = people.size(); unreadCount = unread;
            org.json.JSONArray identity = new org.json.JSONArray().put(unread);
            // Presence state/device counts can change on visibility updates;
            // keep the avatar Views when their rendered identities are unchanged.
            for (org.json.JSONObject person : people) identity.put(new org.json.JSONArray()
                    .put(person.optString("id")).put(person.optBoolean("bot"))
                    .put(NativeAvatars.config(person)).put(NativeAvatars.seed(person)));
            if (NativeChatState.equivalent(peopleSignature, identity)) return;
            peopleSignature = NativeChatState.snapshot(identity);
            online.removeAllViews();
            if (people.isEmpty()) online.addView(decorativeIcon("people", 14));
            else online.addView(new NativeAvatarStack(NativeUi.this, people, false));
            if (unread > 0) {
                TextView badge = text(NativePeopleModel.badge(unread), 10, 0xffffffff);
                typography(badge, 10, 0xffffffff, 600); badge.setGravity(Gravity.CENTER); badge.setMinWidth(dp(18)); badge.setPadding(dp(5), 0, dp(5), 0); badge.setBackground(shape(primary, 10, 0));
                badge.setMinimumHeight(dp(18));
                if (chatText(badge, "text.meta", false)) chatPresentation.textColor(badge, "onPrimary");
                else NativeDomainPresentation.bindText(NativeUi.this, badge, "text.meta");
                LinearLayout.LayoutParams position = new LinearLayout.LayoutParams(-2, -2); position.setMarginStart(dp(8)); online.addView(badge, position);
            }
            online.setContentDescription(t("{count} online", "count", people.size()) + (unread > 0 ? ", " + t("{count} unread messages", "count", unread) : ""));
        }

    }

    /** 选项状态拥有前景色，通用 text.meta 排版和配色更新不能覆盖业务颜色。 */
    static final class ChoiceLabel extends NativeTextView {
        private boolean inkOwned;
        private int ink;
        ChoiceLabel(Context context) { super(context); }
        void setInkColor(int color) { inkOwned = true; ink = color; super.setTextColor(color); }
        @Override public void setTextColor(int color) { super.setTextColor(inkOwned ? ink : color); }
        @Override public void setTextColor(ColorStateList colors) {
            super.setTextColor(inkOwned ? ColorStateList.valueOf(ink) : colors);
        }
    }

    final class ChoiceButton extends LinearLayout {
        final ImageView symbol, chevron;
        final ChoiceLabel label;
        final boolean permission;
        boolean danger;
        String kind;
        int maximumLabel = 100;
        int viewportWidth;
        private boolean compact;
        private int fontSize;
        private boolean typographyBound;
        private int inkColor;
        private String inkKind;
        private boolean inkReady;
        ChoiceButton(boolean permission, Runnable click) {
            super(context);
            NativeLocalPresentation.observe(NativeUi.this, this);
            this.permission = permission;
            setGravity(Gravity.CENTER_VERTICAL);
            setPadding(dp(10), 0, dp(10), 0);
            symbol = decorativeIcon(permission ? "shield-question" : "codex", permission ? 15 : 14);
            addView(symbol);
            label = new ChoiceLabel(context);
            typography(label, permission ? 10 : 9, muted, 400);
            lineHeight(label, 1.2f);
            label.setSingleLine();
            label.setEllipsize(TextUtils.TruncateAt.END);
            LinearLayout.LayoutParams name = new LinearLayout.LayoutParams(-2, -2);
            name.setMarginStart(dp(permission ? 6 : 5));
            name.setMarginEnd(dp(permission ? 6 : 5));
            addView(label, name);
            chevron = decorativeIcon("chevron-down", permission ? 11 : 12);
            LinearLayout.LayoutParams chevronParams = new LinearLayout.LayoutParams(dp(permission ? 11 : 12), dp(permission ? 11 : 12));
            chevronParams.setMarginStart(dp(permission ? 6 : 0));
            // Keep the icon gap when the permission label is hidden.
            name.setMarginEnd(dp(permission ? 0 : 5));
            addView(chevron, chevronParams);
            preciseText(label, true);
            setFocusable(true);
            setDefaultFocusHighlightEnabled(false);
            setBackground(choiceBackground(permission ? 0 : soft, controlActive, controlHover));
            setOnClickListener(v -> click.run());
        }
        private Drawable choiceBackground(int fill, int active, int hovered) {
            StateListDrawable background = new StateListDrawable();
            background.addState(new int[] {-android.R.attr.state_enabled}, shape(fill, 99, 0));
            background.addState(new int[] {android.R.attr.state_focused, android.R.attr.state_activated}, focusShape(active, 99));
            background.addState(new int[] {android.R.attr.state_activated}, shape(active, 99, 0));
            background.addState(new int[0], states(fill, 99, 0, active, fill, hovered));
            return background;
        }
        void bindChatRole() {
            if (typographyBound) { updateInk(); return; }
            typographyBound = chatText(label, "text.meta", false);
            if (!typographyBound) return;
            updateInk();
            chatPresentation.paint(this, snapshot -> {
                if (!snapshot.paletteChanged) return;
                setBackground(choiceBackground(permission ? 0 : chatColor("soft", soft),
                        chatColor("controlActive", controlActive), chatColor("controlHover", controlHover)));
                inkReady = false; updateInk();
            });
        }
        void bindDomainRole(NativeDomainPresentation presentation) {
            if (typographyBound) return;
            typographyBound = true;
            presentation.text(label, "text.meta");
            presentation.paint(this, snapshot -> {
                WebPalette palette = snapshot.palette;
                setBackground(choiceBackground(permission ? 0 : palette.soft, palette.controlActive, palette.controlHover));
                inkReady = false; updateInk();
            });
        }
        void bind(String text, String kind, String description) {
            if (!TextUtils.equals(label.getText(), text)) label.setText(text);
            this.kind = kind;
            updateInk();
            setContentDescription(description);
        }
        void setDanger(boolean danger) { if (this.danger != danger) { this.danger = danger; updateInk(); } }
        void setViewportWidth(int width) {
            if (viewportWidth == width) return;
            viewportWidth = width;
            forceLayout();
        }
        void setCompact(boolean compact) {
            if (this.compact == compact) return;
            this.compact = compact;
            LinearLayout.LayoutParams arrow = (LinearLayout.LayoutParams) chevron.getLayoutParams();
            arrow.setMarginStart(dp(permission ? 6 : compact ? 5 : 0));
            chevron.setLayoutParams(arrow);
            forceLayout();
        }
        private int choiceColor(String role, int fallback) {
            NativeDomainPresentation presentation = NativeDomainPresentation.find(NativeUi.this);
            return presentation == null ? chatColor(role, fallback) : NativeDomainPresentation.color(presentation.snapshot(), role);
        }
        private void updateInk() {
            if (label == null || symbol == null || chevron == null) return;
            int color = danger ? typographyBound ? choiceColor("primary", primary) : primary
                    : isEnabled() && (isPressed() || isHovered() || !permission && isActivated())
                    ? typographyBound ? choiceColor("text", NativeUi.this.text) : NativeUi.this.text
                    : typographyBound ? choiceColor("muted", muted) : muted;
            if (inkReady && inkColor == color && java.util.Objects.equals(inkKind, kind)) return;
            inkReady = true; inkColor = color; inkKind = kind;
            label.setInkColor(color);
            if (kind != null) symbol.setImageDrawable(NativeIcons.drawable(context, kind, color, dp(permission ? 15 : 14)));
            chevron.setImageTintList(ColorStateList.valueOf(color));
        }
        @Override protected void drawableStateChanged() { super.drawableStateChanged(); updateInk(); }
        @Override public void setEnabled(boolean enabled) {
            super.setEnabled(enabled);
            setAlpha(enabled ? 1 : .45f);
        }
        @Override protected void onMeasure(int widthSpec, int heightSpec) {
            boolean phone = viewportWidth > 0 ? viewportWidth <= dp(600) : getResources().getConfiguration().screenWidthDp <= 600;
            int size = permission ? phone ? 10 : 11 : phone ? 9 : 10;
            if (!typographyBound && fontSize != size) { fontSize = size; label.setTextSize(TypedValue.COMPLEX_UNIT_SP, size); lineHeight(label, 1.2f); }
            label.setVisibility(compact ? GONE : VISIBLE);
            int labelWidth = dp(permission ? phone ? 77 : 132 : maximumLabel);
            if (MeasureSpec.getMode(widthSpec) != MeasureSpec.UNSPECIFIED) {
                LinearLayout.LayoutParams name = (LinearLayout.LayoutParams) label.getLayoutParams();
                LinearLayout.LayoutParams arrow = (LinearLayout.LayoutParams) chevron.getLayoutParams();
                int fixed = getPaddingLeft() + getPaddingRight() + dp(permission ? 15 : 14) + arrow.width
                        + name.getMarginStart() + name.getMarginEnd() + arrow.getMarginStart() + arrow.getMarginEnd();
                labelWidth = Math.min(labelWidth, Math.max(0, MeasureSpec.getSize(widthSpec) - fixed));
            }
            if (label.getMaxWidth() != labelWidth) label.setMaxWidth(labelWidth);
            super.onMeasure(widthSpec, heightSpec);
        }
    }

    final class Composer extends LinearLayout {
        final NativeAutosizeInput input;
        final NativeAttachmentCards attachments;
        final android.widget.HorizontalScrollView attachmentScroll;
        final ChoiceButton model, permission;
        final IconButton send, add, voice;
        final NativeVoiceBar voiceBar;
        final NativeComposerBox box;
        final NativeComposerControls bottom;
        final NativeComposerCommands commands;
        private Boolean phoneLayout;
        private int floatingViewportWidth;
        private boolean voiceMic, voiceFinishing;
        private View voiceHold;
        boolean hasVoiceClip;

        Composer(String hint, Runnable addFiles, Runnable chooseModel, Runnable choosePermission, Runnable submit) {
            this(hint, addFiles, chooseModel, choosePermission, submit, null, null, null, null, null);
        }
        Composer(String hint, Runnable addFiles, Runnable chooseModel, Runnable choosePermission, Runnable submit,
                 Runnable toggleVoice, Runnable startVoice, Runnable finishVoice, Runnable cancelVoice, Runnable playVoice) {
            super(context);
            setOrientation(VERTICAL);
            setPadding(dp(12), 0, dp(12), dp(10));
            setClipChildren(false);
            setClipToPadding(false);
            box = new NativeComposerBox(NativeUi.this);
            attachmentScroll = new android.widget.HorizontalScrollView(context);
            attachmentScroll.setHorizontalScrollBarEnabled(false);
            attachmentScroll.setPadding(dp(12), dp(12), dp(12), 0);
            attachments = new NativeAttachmentCards(NativeUi.this, false);
            attachmentScroll.addView(attachments);
            attachmentScroll.setVisibility(GONE);
            box.addView(attachmentScroll, new LinearLayout.LayoutParams(-1, -2));
            if (toggleVoice != null) {
                voiceBar = new NativeVoiceBar(NativeUi.this, cancelVoice, playVoice);
                voiceBar.setVisibility(GONE);
                box.addView(voiceBar, new LinearLayout.LayoutParams(-1, -2));
                voice = icon("voice-message", 20, t("Switch to voice input"), toggleVoice);
                voice.setVisibility(GONE);
            } else {
                voiceBar = null;
                voice = null;
            }
            input = new NativeAutosizeInput(NativeUi.this, hint, 16, 1.6f, 6);
            input.setPadding(dp(15), dp(14), dp(15), dp(8));
            box.addView(input, new LinearLayout.LayoutParams(-1, -2));
            add = icon("plus", 20, label("Add files or images", "添加文件或图片"), addFiles);
            permission = new ChoiceButton(true, choosePermission);
            model = new ChoiceButton(false, chooseModel);
            send = sendButton(label("Send message", "发送消息"), submit);
            if (voice != null) bindVoiceGesture(startVoice, finishVoice, cancelVoice);
            bottom = new NativeComposerControls(NativeUi.this, voice, add, permission, model, send);
            box.addView(bottom, new LinearLayout.LayoutParams(-1, dp(49)));
            addView(box, new LinearLayout.LayoutParams(-1, -2));
            commands = new NativeComposerCommands(NativeUi.this, this, submit);
            if (chatPresentation != null) {
                chatText(input, "text.input", false);
                chatPresentation.paint(input, snapshot -> {
                    if (snapshot.paletteChanged) input.setHintTextColor(hintColor(snapshot));
                });
                permission.bindChatRole(); model.bindChatRole();
                chatIcon(send, 50, false); chatIcon(add, 50, false);
                if (voice != null) chatIcon(voice, 50, false);
                bottom.getLayoutParams().height = -2;
                chatPresentation.paint(this, snapshot -> {
                    if (snapshot.paletteChanged || snapshot.shapeChanged)
                        box.updateAppearance(chatColor("elevated", elevated), snapshot.palette.borderStrong,
                                chatPresentation.corner(19), chatColor("shadow", shadow));
                    if (snapshot.layoutChanged) requestLayout();
                });
            } else {
                NativeDomainPresentation presentation = NativeDomainPresentation.find(NativeUi.this);
                if (presentation != null) {
                    presentation.text(input, "text.input");
                    presentation.paint(input, snapshot -> input.setHintTextColor(hintColor(snapshot)));
                    permission.bindDomainRole(presentation); model.bindDomainRole(presentation);
                    NativeDomainPresentation.bindIcon(NativeUi.this, add);
                    if (voice != null) NativeDomainPresentation.bindIcon(NativeUi.this, voice);
                    presentation.paint(send, snapshot -> {
                        WebPalette palette = snapshot.palette;
                        send.setImageTintList(send.tintColors(palette.onPrimary));
                        send.setBackground(sendStates(palette.primary, 50, palette.primaryHover, palette.primaryHover));
                    });
                    bottom.getLayoutParams().height = -2;
                    presentation.paint(this, snapshot -> {
                        WebPalette palette = snapshot.palette;
                        box.updateAppearance(palette.elevated, snapshot.palette.borderStrong,
                                presentation.corner(snapshot, 19), palette.shadow);
                        if (snapshot.layoutChanged) requestLayout();
                    });
                }
            }
        }

        private int hintColor(NativeAppearanceSnapshot snapshot) {
            // 提示文字只针对输入框实际背景校准，避免全局 muted 跨背景校准后过于醒目。
            String background = snapshot.themePalette.colors.get("--elevated");
            double target = snapshot.moreContrast ? NativePaletteRules.enhancedTextContrast : NativePaletteRules.minimumTextContrast;
            String hint = NativeThemePalette.readableAcross(background, java.util.List.of(background), target);
            return NativePaletteColor.contrastRatio(hint, background) >= target ? NativeSyntaxEngine.color(hint) : snapshot.palette.text;
        }

        // 按住录音的松手只结束录音，不能补发点击而发送消息；voiceBar 的读屏／键盘点击可开始或结束录音。
        @android.annotation.SuppressLint("ClickableViewAccessibility")
        private void bindVoiceGesture(Runnable start, Runnable finish, Runnable cancel) {
            int slop = ViewConfiguration.get(context).getScaledTouchSlop();
            View.OnTouchListener hold = (view, event) -> {
                switch (event.getActionMasked()) {
                    case MotionEvent.ACTION_DOWN:
                        if (voiceHold != null || !voiceMic && !voiceFinishing
                                || view == voiceBar && !view.isClickable()) return false;
                        if (view.getParent() != null) view.getParent().requestDisallowInterceptTouchEvent(true);
                        voiceHold = view;
                        view.setPressed(true);
                        if (voiceMic) start.run();
                        return true;
                    case MotionEvent.ACTION_UP:
                        if (voiceHold != view) return false;
                        resetVoiceGesture();
                        // 即使达到录音上限并进入预览，本次松手也不会发送。
                        if ((event.getFlags() & MotionEvent.FLAG_CANCELED) != 0) cancel.run();
                        else finish.run();
                        return true;
                    case MotionEvent.ACTION_MOVE:
                        if (voiceHold != view) return false;
                        if (event.getX() < -slop || event.getY() < -slop
                                || event.getX() >= view.getWidth() + slop || event.getY() >= view.getHeight() + slop) {
                            resetVoiceGesture();
                            cancel.run();
                        }
                        return true;
                    case MotionEvent.ACTION_CANCEL:
                    case MotionEvent.ACTION_POINTER_DOWN:
                        if (voiceHold != view) return false;
                        resetVoiceGesture();
                        cancel.run();
                        return true;
                    default: return voiceHold == view;
                }
            };
            send.setOnTouchListener(hold);
            voiceBar.setOnTouchListener(hold);
            voiceBar.setOnClickListener(view -> {
                if (!view.isClickable() || voiceHold != null) return;
                if (voiceMic) start.run();
                else if (voiceFinishing) finish.run();
            });
            voiceBar.bindHoldAction(false, false);
        }

        void resetVoiceGesture() {
            if (voiceHold == null) return;
            voiceHold.setPressed(false);
            voiceHold = null;
        }

        void bindVoice(boolean available, boolean mode, boolean recording, NativeVoiceRecorder.RecordedVoice clip) {
            if (voiceBar == null) return;
            hasVoiceClip = clip != null;
            voiceMic = mode && !recording && !hasVoiceClip;
            voiceFinishing = recording;
            voice.setVisibility(available ? VISIBLE : GONE);
            voice.setKind(mode ? "keyboard" : "voice-message", mode ? 18 : 20);
            voice.setContentDescription(t(mode ? "Switch to text input" : "Switch to voice input"));
            voiceBar.bind(mode, recording, clip);
            input.setVisibility(mode ? GONE : VISIBLE);
        }

        void bindVoiceHoldAction() {
            if (voiceBar != null) voiceBar.bindHoldAction(send.isEnabled() && (voiceMic || voiceFinishing), voiceFinishing);
        }

        void setFloatingViewportWidth(int width) { floatingViewportWidth = width; }

        @Override protected void onMeasure(int widthSpec, int heightSpec) {
            int width = MeasureSpec.getSize(widthSpec);
            int viewport = floatingViewportWidth > 0 ? floatingViewportWidth : width;
            boolean floating = floatingViewportWidth > 0, phone = viewport <= dp(600);
            int horizontal = floating ? dp(14) : phone ? dp(12) : Math.max(Math.round(width * .04f), dp(26));
            NativeDomainPresentation presentation = NativeDomainPresentation.find(NativeUi.this);
            setPadding(horizontal, floating ? presentation == null ? chatSpacing(10) : NativeDomainPresentation.spacing(NativeUi.this, 10) : 0,
                    horizontal, presentation == null ? chatSpacing(floating || phone ? 10 : 12) : NativeDomainPresentation.spacing(NativeUi.this, floating || phone ? 10 : 12));
            if (chatPresentation != null || presentation != null || phoneLayout == null || phoneLayout != phone) {
                phoneLayout = phone;
                if (!input.typographyBound) {
                    input.setTextSize(TypedValue.COMPLEX_UNIT_SP, phone ? 16 : 14);
                    lineHeight(input, 1.6f);
                }
                input.setPadding(dp(phone ? 15 : 19), presentation == null ? chatSpacing(phone ? 14 : 17)
                                : NativeDomainPresentation.spacing(NativeUi.this, phone ? 14 : 17),
                        dp(phone ? 15 : 19), presentation == null ? chatSpacing(8) : NativeDomainPresentation.spacing(NativeUi.this, 8));
            }
            LinearLayout.LayoutParams boxParams = (LinearLayout.LayoutParams) box.getLayoutParams();
            boxParams.width = Math.min(dp(900), Math.max(0, width - horizontal * 2));
            boxParams.gravity = Gravity.CENTER_HORIZONTAL;
            for (int i = 0; i < getChildCount(); i++) {
                LinearLayout.LayoutParams params = (LinearLayout.LayoutParams) getChildAt(i).getLayoutParams();
                boolean queued = getChildAt(i) instanceof NativeQueuedMessages;
                int inset = queued ? dp(32) : 0;
                // Extend the open queue sides into the composer's rounded top border.
                if (queued) params.bottomMargin = -dp(1);
                params.width = Math.max(0, boxParams.width - inset); params.gravity = Gravity.CENTER_HORIZONTAL;
            }
            if (voiceBar != null) voiceBar.inputCssHeight = input.oneLineCssHeight();
            bottom.setViewportWidth(viewport);
            super.onMeasure(widthSpec, heightSpec);
        }

        @Override protected void onLayout(boolean changed, int left, int top, int right, int bottom) {
            super.onLayout(changed, left, top, right, bottom);
            // Snap paint in workspace CSS coordinates, not each View's integer pixel bounds.
            box.setCssBorderBox(box.getWidth(), box.getHeight(), getLeft() + box.getLeft(), getTop() + box.getTop());
        }
    }

    NativeWelcome welcome(String titleText, String description, String project, String note) {
        return new NativeWelcome(this, titleText, description, project, note);
    }

    TextView iconLabel(String title, String kind, int size, int iconSize) {
        TextView view = text(title, size, subtle);
        setButtonIcon(view, kind, iconSize, false);
        return view;
    }

    LinearLayout message(CharSequence content, boolean mine) {
        LinearLayout view = column();
        TextView copy = text("", 14, text);
        copy.setText(content);
        lineHeight(copy, mine ? 1.75f : 1.85f);
        copy.setTextIsSelectable(true);
        copy.setMovementMethod(android.text.method.LinkMovementMethod.getInstance());
        if (mine) {
            copy.setPadding(dp(17), dp(13), dp(17), dp(13));
            GradientDrawable bubble = shape(soft, 19, 0);
            bubble.setCornerRadii(new float[] {dp(19),dp(19),dp(19),dp(19),dp(5),dp(5),dp(19),dp(19)});
            copy.setBackground(bubble);
        }
        view.addView(copy, new LinearLayout.LayoutParams(-1, -2));
        return view;
    }

    NativeThemeOption themeOption(String label, String icon, boolean selected, Runnable click) {
        return new NativeThemeOption(this, label, icon, selected, click);
    }
}
