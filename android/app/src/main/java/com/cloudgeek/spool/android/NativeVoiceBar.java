package com.cloudgeek.spool.android;

import android.view.Gravity;
import android.view.View;
import android.widget.LinearLayout;
import android.widget.TextView;

/** Voice-mode hint, live recording, or an unsent clip above the composer controls. */
// 语音条需要录制/播放回调和当前 NativeUi，只程序化构造，不供 XML 反射创建。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeVoiceBar extends LinearLayout {
    private final NativeDomainPresentation chrome;
    final NativeUi.IconButton cancelButton;
    final NativeVoicePlayButton playButton;
    final TextView timerView;
    final NativeVoiceWaveformView levelsView;
    private final NativeUi ui;
    private final TextView hint;
    private boolean holdingEnabled;
    private final View dot;
    float inputCssHeight;
    private int maxDurationMs = NativeVoiceRecorder.MAX_DURATION_MS;
    private NativeVoiceRecorder.RecordedVoice preview;

    NativeVoiceBar(NativeUi parent, Runnable onCancel, Runnable onPlay) {
        super(parent.context);
        chrome = new NativeDomainPresentation(parent, this);
        NativeUi ui = chrome.ui;
        this.ui = ui;
        setOrientation(HORIZONTAL);
        setGravity(Gravity.CENTER_VERTICAL);
        setPadding(ui.dp(10), ui.dp(4), ui.dp(10), ui.dp(4)); NativeDomainPresentation.find(ui).padding(this, 4, 4);
        setMinimumHeight(ui.dp(48));

        hint = NativeDomainPresentation.find(ui).label(ui.t("Hold to record"), "text.input");
        hint.setGravity(Gravity.CENTER);
        addView(hint, new LinearLayout.LayoutParams(-1, -2));

        cancelButton = ui.icon("close", 18, ui.t("Cancel voice recording"), onCancel);
        LinearLayout.LayoutParams cancelParams = new LinearLayout.LayoutParams(ui.dp(34), ui.dp(34));
        cancelParams.rightMargin = ui.dp(8);
        addView(cancelButton, cancelParams);

        playButton = new NativeVoicePlayButton(ui, onPlay);
        LinearLayout.LayoutParams playParams = new LinearLayout.LayoutParams(ui.dp(32), ui.dp(32));
        playParams.rightMargin = ui.dp(8);
        addView(playButton, playParams);

        dot = new View(ui.context);
        dot.setBackground(ui.shape(0xFFEF4444, 4, 0)); NativeDomainPresentation.find(ui).paint(dot, next -> dot.setBackground(ui.shape(0xFFEF4444, NativeDomainPresentation.find(ui).corner(next, 4), 0)));
        LinearLayout.LayoutParams dotParams = new LinearLayout.LayoutParams(ui.dp(8), ui.dp(8));
        dotParams.rightMargin = ui.dp(8);
        addView(dot, dotParams);

        timerView = NativeDomainPresentation.find(ui).label("", "text.meta");
        timerView.setSingleLine(true);
        timerView.setFontFeatureSettings("tnum");
        LinearLayout.LayoutParams timerParams = new LinearLayout.LayoutParams(-2, -2);
        timerParams.rightMargin = ui.dp(10);
        addView(timerView, timerParams);

        levelsView = new NativeVoiceWaveformView(ui, true);
        addView(levelsView, new LinearLayout.LayoutParams(0, ui.dp(28), 1f));
    }

    void bind(boolean voiceMode, boolean recording, NativeVoiceRecorder.RecordedVoice recorded) {
        boolean hasClip = recorded != null;
        setVisibility(voiceMode || hasClip ? VISIBLE : GONE);
        hint.setVisibility(recording || hasClip ? GONE : VISIBLE);
        cancelButton.setVisibility(recording || hasClip ? VISIBLE : GONE);
        playButton.setVisibility(hasClip ? VISIBLE : GONE);
        dot.setVisibility(recording ? VISIBLE : GONE);
        timerView.setVisibility(recording || hasClip ? VISIBLE : GONE);
        levelsView.setVisibility(recording || hasClip ? VISIBLE : GONE);
        levelsView.setLiveMode(recording);
        if (preview == recorded) return;
        preview = recorded;
        if (hasClip) {
            String duration = NativeVoiceRecorder.formatDuration(recorded.durationMs);
            timerView.setText(duration);
            timerView.setContentDescription(ui.t("Recorded voice message") + ", " + duration);
            playButton.setEnabled(recorded.localFile != null);
            levelsView.setBars(recorded.waveform);
            playback(false, 0f);
        }
    }

    void bindHoldAction(boolean enabled, boolean recording) {
        holdingEnabled = enabled;
        setClickable(enabled);
        setFocusable(enabled);
        setImportantForAccessibility(enabled ? IMPORTANT_FOR_ACCESSIBILITY_YES : IMPORTANT_FOR_ACCESSIBILITY_NO);
        setContentDescription(enabled ? ui.t(recording ? "Finish voice recording" : "Hold to record") : null);
        hint.setImportantForAccessibility(enabled ? IMPORTANT_FOR_ACCESSIBILITY_NO : IMPORTANT_FOR_ACCESSIBILITY_AUTO);
    }

    @Override public CharSequence getAccessibilityClassName() {
        return holdingEnabled ? android.widget.Button.class.getName() : super.getAccessibilityClassName();
    }

    void playback(boolean playing, float progress) {
        playButton.playing(playing);
        if (preview != null) {
            String total = NativeVoiceRecorder.formatDuration(preview.durationMs);
            int currentMs = Math.round(Math.max(0f, Math.min(1f, progress)) * preview.durationMs);
            timerView.setText(playing ? NativeVoiceRecorder.formatDuration(currentMs, total.length()) : total);
        }
        levelsView.setPlayback(playing, progress);
    }

    void reset(int maxDurationMs) {
        this.maxDurationMs = maxDurationMs > 0 ? maxDurationMs : NativeVoiceRecorder.MAX_DURATION_MS;
        timerView.setContentDescription(null);
        levelsView.setLiveMode(true);
        updateElapsed(0);
    }

    void updateElapsed(int elapsedMs) {
        timerView.setText(NativeLocalPresentation.compose(ui, NativeVoiceRecorder.formatDuration(elapsedMs),
                " / ", NativeVoiceRecorder.formatDuration(maxDurationMs)));
    }

    void pushLevel(int level) {
        levelsView.pushLiveLevel(level);
    }
}
