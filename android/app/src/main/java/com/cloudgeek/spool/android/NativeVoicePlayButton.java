package com.cloudgeek.spool.android;

import android.view.Gravity;
import android.view.View;
import android.widget.FrameLayout;
import android.widget.ImageView;

/** Web's 32dp voice control with a filled 15dp glyph and optical play centering. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeVoicePlayButton extends FrameLayout {
    private final NativeUi ui;
    private final ImageView glyph;
    private boolean playing;

    NativeVoicePlayButton(NativeUi ui, Runnable click) {
        super(ui.context);
        this.ui = ui;
        setBackground(ui.shape(ui.text, 16, 0));
        setFocusable(true);
        setOnClickListener(view -> click.run());
        glyph = new ImageView(ui.context);
        glyph.setScaleType(ImageView.ScaleType.FIT_CENTER);
        glyph.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
        addView(glyph, new LayoutParams(ui.dp(15), ui.dp(15), Gravity.CENTER));
        NativeDomainPresentation owner = NativeDomainPresentation.find(ui);
        if (owner != null) owner.paint(this, next -> {
            WebPalette palette = next.palette;
            setBackground(ui.shape(palette.text, owner.corner(next, 16), 0));
            glyph.setImageDrawable(NativeIcons.drawable(ui.context, playing ? "voice-pause" : "voice-play", palette.surface, ui.dp(15)));
            setContentDescription(ui.t(playing ? "Pause voice message" : "Play voice message"));
        });
        playing(false);
    }

    void playing(boolean playing) {
        this.playing = playing;
        glyph.setImageDrawable(NativeIcons.drawable(ui.context, playing ? "voice-pause" : "voice-play", NativeDomainPresentation.find(ui) == null ? ui.surface : NativeDomainPresentation.find(ui).snapshot().palette.surface, ui.dp(15)));
        glyph.setTranslationX(playing ? 0 : ui.dp(1));
        setContentDescription(ui.t(playing ? "Pause voice message" : "Play voice message"));
    }

    @Override public void setEnabled(boolean enabled) {
        super.setEnabled(enabled);
        setAlpha(enabled ? 1 : .45f);
    }
}
