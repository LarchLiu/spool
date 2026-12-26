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
final class NativeUi extends WebPalette {
    final Context context;
    final boolean dark;
    final boolean chinese;
    final String locale;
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
        super(dark);
        this.context = context;
        this.intelligentUI = new NativeIUIContext.Owner(context);
        this.dark = dark;
        this.locale = locale;
        this.chinese = locale.startsWith("zh");
    }

    String label(String english, String simplifiedChinese) { return chinese ? simplifiedChinese : NativeText.translate(english, locale); }

    String t(String key, Object... values) { return NativeText.translate(key, locale, values); }

    void dismissMenus() {
        if (activePopover != null) activePopover.dismiss();
    }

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
        return view;
    }

    NativeAttachmentDrop.Page workspace() {
        NativeAttachmentDrop.Page view = new NativeAttachmentDrop.Page(context);
        view.setBackground(workspaceBackground());
        // CSS box shadows overflow their border box without reserving layout space.
        view.setClipChildren(false);
        return view;
    }

    LinearLayout row() {
        LinearLayout view = new LinearLayout(context);
        view.setGravity(Gravity.CENTER_VERTICAL);
        return view;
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
        return drawable;
    }

    GradientDrawable background(int color, int radius, boolean border) {
        return shape(color, radius, border ? line : 0);
    }

    Drawable states(int color, float radius, int border, int pressed, int disabled) {
        return states(color, radius, border, pressed, disabled, controlHover);
    }

    Drawable states(int color, float radius, int border, int pressed, int disabled, int hovered) {
        StateListDrawable drawable = new StateListDrawable();
        drawable.addState(new int[] {-android.R.attr.state_enabled}, shape(disabled, radius, border));
        drawable.addState(new int[] {android.R.attr.state_pressed}, shape(pressed, radius, border));
        drawable.addState(new int[] {android.R.attr.state_hovered}, shape(hovered, radius, border));
        drawable.addState(new int[0], shape(color, radius, border));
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
        view.setTextLocale(java.util.Locale.forLanguageTag(locale));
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

    /** 显式角色绑定；正式聊天仅接入首批已审定的控件。 */
    void applyTypography(TextView view, String role, NativeTypographyRuntime runtime, int availableWidthPx) {
        int editorWidth = chatPresentation == null ? availableWidthPx : chatPresentation.viewportWidth();
        NativeTypography.TextStyle style = NativeTypography.resolve(role, runtime.textSize(),
                editorWidth <= dp(NativeTypography.NARROW_EDITOR_MAX_WIDTH), null);
        String features = view.getFontFeatureSettings();
        typography(view, style.fontSizeSp, chatPresentation == null ? NativeTypography.color(this, style.colorRole)
                : chatPresentation.color(style.colorName), style.fontWeight);
        if (features != null && features.contains("tnum")) view.setFontFeatureSettings(features);
        if (style.fontFamily.equals("monospace")) view.setTypeface(android.graphics.Typeface.create("monospace", android.graphics.Typeface.NORMAL));
        view.setLetterSpacing(style.letterSpacingEm);
        if (view instanceof NativeAutosizeInput) ((NativeAutosizeInput) view).bindTypographyLineHeight(style.lineHeight);
        else lineHeight(view, style.lineHeight);
        view.requestLayout(); view.invalidate();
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
                view.setImageTintList(ColorStateList.valueOf(chatColor(view.send ? "onPrimary" : "muted", muted)));
            if (snapshot.paletteChanged || snapshot.shapeChanged) {
                view.setBackground(states(view.send ? chatColor("primary", primary) : 0,
                        radius >= 50 ? radius : chatPresentation.corner(radius), 0,
                        chatColor(view.send ? "primaryHover" : softPressed ? "soft" : "controlActive", controlActive),
                        view.send ? chatColor("border", borderStrong) : 0,
                        chatColor(view.send ? "primaryHover" : "controlHover", controlHover)));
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
        ActionButton(Context context) { super(context); }
        @Override public void setText(CharSequence value, BufferType type) {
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
        typography(view, 12, accent ? 0xffffffff : text, 400);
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
        view.setHint(hint);
        view.setGravity(Gravity.CENTER_VERTICAL);
        view.setPadding(dp(13), dp(12), dp(13), dp(12));
        view.setBackground(states(input, 9, borderStrong, input, input));
        return view;
    }

    View divider() {
        View view = new View(context);
        view.setBackgroundColor(line);
        view.setLayoutParams(new LinearLayout.LayoutParams(-1, dp(1)));
        return view;
    }

    View space(int height) {
        View view = new View(context);
        view.setLayoutParams(new LinearLayout.LayoutParams(1, dp(height)));
        return view;
    }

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
        }
        void setKind(String kind) {
            setKind(kind, size);
        }
        void setKind(String kind, int size) {
            if (kind.equals(this.kind) && size == this.size) return;
            this.kind = kind;
            this.size = size;
            int glyphSize = send ? kind.equals("stop") ? 14 : kind.equals("spinner") ? 18 : 20 : size;
            setImageDrawable(NativeIcons.drawable(ui.context, kind, send ? 0xffffffff : ui.muted, ui.dp(glyphSize)));
            // CENTER uses intrinsic size; FIT_CENTER respects the requested CSS glyph size.
            setScaleType(ScaleType.FIT_CENTER);
            int pad = ui.dp((32 - glyphSize) / 2f);
            setPadding(pad, pad, pad, pad);
            if (send) setBackground(ui.states(chatBound ? ui.chatColor("primary", ui.primary) : ui.primary, 50, 0,
                    chatBound ? ui.chatColor("primaryHover", ui.primaryHover) : ui.primaryHover,
                    chatBound ? ui.chatColor("border", ui.borderStrong) : ui.borderStrong));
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
        view.setContentDescription(label);
        view.setFocusable(true);
        view.setDefaultFocusHighlightEnabled(false);
        view.setBackground(states(0x00000000, 50, 0, controlActive, 0x00000000));
        view.setOnClickListener(v -> click.run());
        view.setLayoutParams(new LinearLayout.LayoutParams(dp(32), dp(32)));
        return view;
    }

    IconButton sendButton(String label, Runnable click) {
        IconButton view = new IconButton(this, "send", 20, true);
        view.setContentDescription(label);
        view.setFocusable(true);
        view.setOnClickListener(v -> click.run());
        view.setLayoutParams(new LinearLayout.LayoutParams(dp(32), dp(32)));
        return view;
    }

    ImageView decorativeIcon(String kind, int size) {
        ImageView view = new ImageView(context);
        view.setImageDrawable(NativeIcons.drawable(context, kind, muted, dp(size)));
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
            titleAction.setBackground(states(0x00000000, 6, 0, controlActive, 0x00000000));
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
            addView(online, new LinearLayout.LayoutParams(-2, dp(32)));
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
                    if (snapshot.paletteChanged) {
                        setBackgroundColor(chatColor("header", header));
                        titleChevron.setImageTintList(ColorStateList.valueOf(chatColor("muted", muted)));
                    }
                    if (snapshot.paletteChanged || snapshot.shapeChanged) {
                        titleAction.setBackground(states(0, chatPresentation.corner(6), 0, chatColor("controlActive", controlActive), 0));
                        online.setBackground(states(0, chatPresentation.corner(9), 0, chatColor("controlActive", controlActive), 0));
                    }
                    if (snapshot.layoutChanged) setPadding(chatSpacing(16), 0, chatSpacing(16), 0);
                });
            }
        }

        void chatOptions(boolean visible, boolean enabled, Runnable open) {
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
                LinearLayout.LayoutParams position = new LinearLayout.LayoutParams(-2, dp(18)); position.setMarginStart(dp(8)); online.addView(badge, position);
            }
            online.setContentDescription(t("{count} online", "count", people.size()) + (unread > 0 ? ", " + t("{count} unread messages", "count", unread) : ""));
        }

    }

    /** 选项状态拥有前景色，通用 text.ui 排版和配色更新不能覆盖业务颜色。 */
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
            StateListDrawable background = new StateListDrawable();
            background.addState(new int[] {-android.R.attr.state_enabled}, shape(permission ? 0 : soft, 99, 0));
            background.addState(new int[] {android.R.attr.state_activated}, shape(controlActive, 99, 0));
            background.addState(new int[] {android.R.attr.state_pressed}, shape(controlActive, 99, 0));
            background.addState(new int[] {android.R.attr.state_hovered}, shape(controlHover, 99, 0));
            background.addState(new int[0], shape(permission ? 0 : soft, 99, 0));
            setBackground(background);
            setOnClickListener(v -> click.run());
        }
        void bindChatRole() {
            if (typographyBound) { updateInk(); return; }
            typographyBound = chatText(label, "text.ui", false);
            if (!typographyBound) return;
            updateInk();
            chatPresentation.paint(this, snapshot -> {
                if (!snapshot.paletteChanged) return;
                StateListDrawable background = new StateListDrawable();
                background.addState(new int[] {-android.R.attr.state_enabled}, shape(permission ? 0 : chatColor("soft", soft), 99, 0));
                background.addState(new int[] {android.R.attr.state_activated}, shape(chatColor("controlActive", controlActive), 99, 0));
                background.addState(new int[] {android.R.attr.state_pressed}, shape(chatColor("controlActive", controlActive), 99, 0));
                background.addState(new int[] {android.R.attr.state_hovered}, shape(chatColor("controlHover", controlHover), 99, 0));
                background.addState(new int[0], shape(permission ? 0 : chatColor("soft", soft), 99, 0));
                setBackground(background); inkReady = false; updateInk();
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
        private void updateInk() {
            if (label == null || symbol == null || chevron == null) return;
            int color = danger ? typographyBound ? chatColor("primary", primary) : primary
                    : isEnabled() && (isPressed() || isHovered() || !permission && isActivated())
                    ? typographyBound ? chatColor("text", NativeUi.this.text) : NativeUi.this.text
                    : typographyBound ? chatColor("muted", muted) : muted;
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
                    if (snapshot.paletteChanged) input.setHintTextColor(chatColor("muted", muted));
                });
                permission.bindChatRole(); model.bindChatRole();
                chatIcon(send, 50, false); chatIcon(add, 50, false);
                if (voice != null) chatIcon(voice, 50, false);
                bottom.getLayoutParams().height = -2;
                chatPresentation.paint(this, snapshot -> {
                    if (snapshot.paletteChanged || snapshot.shapeChanged)
                        box.updateAppearance(chatColor("elevated", elevated), chatColor("border", borderStrong),
                                chatPresentation.corner(19), chatColor("shadow", shadow));
                    if (snapshot.layoutChanged) requestLayout();
                });
            }
        }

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
            setPadding(horizontal, floating ? dp(10) : 0, horizontal, dp(floating || phone ? 10 : 12));
            if (chatPresentation != null || phoneLayout == null || phoneLayout != phone) {
                phoneLayout = phone;
                if (!input.typographyBound) {
                    input.setTextSize(TypedValue.COMPLEX_UNIT_SP, phone ? 16 : 14);
                    lineHeight(input, 1.6f);
                }
                input.setPadding(chatSpacing(phone ? 15 : 19), chatSpacing(phone ? 14 : 17),
                        chatSpacing(phone ? 15 : 19), chatSpacing(8));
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
