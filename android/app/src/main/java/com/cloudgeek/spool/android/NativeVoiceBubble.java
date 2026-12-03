package com.cloudgeek.spool.android;

import android.graphics.drawable.GradientDrawable;
import android.view.Gravity;
import android.view.View;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.TextView;

import org.json.JSONObject;

import java.io.File;

/** Native voice message bubble: play/pause, seekable waveform, duration, and collapsible transcript. */
final class NativeVoiceBubble extends LinearLayout {
    private final NativeUi ui;
    final ImageView playButton;
    final NativeVoiceWaveformView waveform;
    final TextView durationView;
    final LinearLayout transcriptToggle;
    private final ImageView transcriptChevron;
    final TextView statusView;
    private final View transcriptDivider;
    final TextView transcriptView;

    private String voiceKey = "";
    private String voiceUrl = "";
    private File localFile;
    private int durationMs;
    private String transcriptText = "";
    private boolean showTranscript;
    private boolean playing;
    private NativeVoicePlayer player;

    private final NativeVoicePlayer.Listener playbackListener = this::onPlaybackUpdate;

    private void onPlaybackUpdate(boolean isPlaying, float progress, int currentMs, boolean error) {
        playing = isPlaying;
        playButton.setImageDrawable(NativeIcons.drawable(ui.context, isPlaying ? "pause" : "play", ui.elevated, ui.dp(15)));
        playButton.setContentDescription(ui.t(isPlaying ? "Pause voice message" : "Play voice message"));
        waveform.setPlayback(isPlaying, progress);
        durationView.setText(isPlaying || progress > 0f
                ? NativeVoiceRecorder.formatDuration(currentMs) + " / " + NativeVoiceRecorder.formatDuration(durationMs)
                : NativeVoiceRecorder.formatDuration(durationMs));
        if (error) {
            statusView.setText(ui.t("Could not play voice message"));
            statusView.setTextColor(ui.error);
            statusView.setVisibility(VISIBLE);
        } else if (statusView.getText().equals(ui.t("Could not play voice message"))) {
            statusView.setVisibility(GONE);
        }
    }

    NativeVoiceBubble(NativeUi ui) {
        super(ui.context);
        this.ui = ui;
        setOrientation(VERTICAL);
        GradientDrawable shape = ui.shape(ui.soft, 16, ui.line);
        shape.setCornerRadii(new float[] {
                ui.dp(16), ui.dp(16), ui.dp(16), ui.dp(16),
                ui.dp(5), ui.dp(5), ui.dp(16), ui.dp(16)
        });
        setBackground(shape);
        setPadding(ui.dp(12), ui.dp(10), ui.dp(12), ui.dp(10));

        LinearLayout mainRow = ui.row();
        mainRow.setGravity(Gravity.CENTER_VERTICAL);

        playButton = new ImageView(ui.context);
        playButton.setScaleType(ImageView.ScaleType.CENTER);
        playButton.setBackground(ui.shape(ui.primary, 16, 0));
        playButton.setImageDrawable(NativeIcons.drawable(ui.context, "play", ui.elevated, ui.dp(15)));
        playButton.setContentDescription(ui.t("Play voice message"));
        playButton.setFocusable(true);
        playButton.setClickable(true);
        playButton.setOnClickListener(v -> {
            if (player != null && (!voiceUrl.isEmpty() || (localFile != null && localFile.isFile()))) {
                player.toggle(voiceKey, voiceUrl, localFile, durationMs, playbackListener);
            }
        });
        LinearLayout.LayoutParams playParams = new LinearLayout.LayoutParams(ui.dp(32), ui.dp(32));
        playParams.rightMargin = ui.dp(10);
        mainRow.addView(playButton, playParams);

        waveform = new NativeVoiceWaveformView(ui, false);
        waveform.setContentDescription(ui.t("Voice message playback position"));
        waveform.setOnSeek(ratio -> {
            if (player != null && !voiceKey.isEmpty()) player.seek(voiceKey, durationMs, ratio, playbackListener);
        });
        LinearLayout.LayoutParams waveParams = new LinearLayout.LayoutParams(0, ui.dp(28), 1f);
        waveParams.rightMargin = ui.dp(10);
        mainRow.addView(waveform, waveParams);

        durationView = ui.text("0:00", 12, ui.muted);
        durationView.setSingleLine(true);
        mainRow.addView(durationView, new LinearLayout.LayoutParams(-2, -2));

        transcriptToggle = ui.row();
        transcriptToggle.setGravity(Gravity.CENTER_VERTICAL);
        transcriptToggle.setPadding(ui.dp(6), ui.dp(4), ui.dp(6), ui.dp(4));
        transcriptToggle.setBackground(ui.states(0, 8, 0, ui.hover, 0, ui.hover));
        transcriptToggle.setFocusable(true);
        transcriptToggle.setClickable(true);
        ImageView docIcon = new ImageView(ui.context);
        docIcon.setImageDrawable(NativeIcons.drawable(ui.context, "file_text", ui.muted, ui.dp(14)));
        transcriptToggle.addView(docIcon, new LinearLayout.LayoutParams(ui.dp(14), ui.dp(14)));
        transcriptChevron = new ImageView(ui.context);
        transcriptChevron.setImageDrawable(NativeIcons.drawable(ui.context, "chevron_down", ui.muted, ui.dp(13)));
        LinearLayout.LayoutParams chevParams = new LinearLayout.LayoutParams(ui.dp(13), ui.dp(13));
        chevParams.leftMargin = ui.dp(2);
        transcriptToggle.addView(transcriptChevron, chevParams);
        transcriptToggle.setOnClickListener(v -> toggleTranscript());
        LinearLayout.LayoutParams toggleParams = new LinearLayout.LayoutParams(-2, -2);
        toggleParams.leftMargin = ui.dp(6);
        mainRow.addView(transcriptToggle, toggleParams);

        addView(mainRow, new LinearLayout.LayoutParams(-1, -2));

        statusView = ui.text("", 12, ui.muted);
        statusView.setVisibility(GONE);
        LinearLayout.LayoutParams statusParams = new LinearLayout.LayoutParams(-1, -2);
        statusParams.topMargin = ui.dp(6);
        addView(statusView, statusParams);

        transcriptDivider = new View(ui.context);
        transcriptDivider.setBackgroundColor(ui.line);
        transcriptDivider.setVisibility(GONE);
        LinearLayout.LayoutParams divParams = new LinearLayout.LayoutParams(-1, ui.dp(1));
        divParams.topMargin = ui.dp(8);
        addView(transcriptDivider, divParams);

        transcriptView = ui.text("", 13, ui.text);
        transcriptView.setTextIsSelectable(true);
        ui.lineHeight(transcriptView, 1.5f);
        transcriptView.setVisibility(GONE);
        LinearLayout.LayoutParams textParams = new LinearLayout.LayoutParams(-1, -2);
        textParams.topMargin = ui.dp(8);
        addView(transcriptView, textParams);
    }

    void bind(JSONObject voice, String text, boolean transcribing, NativeVoicePlayer player, File localFile) {
        String nextKey = voice.optString("id");
        if (this.player != null && !voiceKey.isEmpty() && (!voiceKey.equals(nextKey) || this.player != player)) {
            this.player.unbindListener(voiceKey, playbackListener);
        }
        this.player = player;
        this.voiceKey = nextKey;
        this.voiceUrl = voice.optString("url");
        this.localFile = localFile;
        this.durationMs = voice.optInt("duration_ms", 0);
        this.transcriptText = text == null ? "" : text.trim();

        waveform.setBars(NativeVoiceRecorder.parseWaveform(voice.optJSONArray("waveform")));
        playing = player != null && player.isPlaying(voiceKey);
        if (player != null && player.isActive(voiceKey)) {
            player.bindListener(voiceKey, playbackListener);
        } else {
            playButton.setImageDrawable(NativeIcons.drawable(ui.context, "play", ui.elevated, ui.dp(15)));
            playButton.setContentDescription(ui.t("Play voice message"));
            waveform.setPlayback(false, 0f);
            durationView.setText(NativeVoiceRecorder.formatDuration(durationMs));
        }

        boolean hasTranscript = !transcriptText.isEmpty();
        transcriptToggle.setVisibility(hasTranscript ? VISIBLE : GONE);
        if (!hasTranscript) showTranscript = false;
        syncTranscriptVisibility();

        if (transcribing && !hasTranscript) {
            statusView.setText(ui.t("Transcribing…"));
            statusView.setTextColor(ui.muted);
            statusView.setVisibility(VISIBLE);
        } else if (!statusView.getText().equals(ui.t("Could not play voice message"))) {
            statusView.setVisibility(GONE);
        }
    }

    void toggleTranscript() {
        if (transcriptText.isEmpty()) return;
        showTranscript = !showTranscript;
        syncTranscriptVisibility();
    }

    boolean isTranscriptVisible() {
        return showTranscript && !transcriptText.isEmpty();
    }

    private void syncTranscriptVisibility() {
        boolean visible = showTranscript && !transcriptText.isEmpty();
        transcriptToggle.setContentDescription(ui.t(visible ? "Hide transcript" : "Show transcript"));
        transcriptChevron.setImageDrawable(NativeIcons.drawable(ui.context, visible ? "chevron_up" : "chevron_down", ui.muted, ui.dp(13)));
        transcriptDivider.setVisibility(visible ? VISIBLE : GONE);
        transcriptView.setText(transcriptText);
        transcriptView.setVisibility(visible ? VISIBLE : GONE);
    }

    @Override protected void onMeasure(int widthSpec, int heightSpec) {
        int maxW = MeasureSpec.getMode(widthSpec) == MeasureSpec.UNSPECIFIED
                ? ui.dp(340)
                : Math.min(ui.dp(340), MeasureSpec.getSize(widthSpec));
        int minW = Math.min(maxW, ui.dp(240));
        int w = Math.max(minW, maxW);
        super.onMeasure(MeasureSpec.makeMeasureSpec(w, MeasureSpec.EXACTLY), heightSpec);
    }

    @Override protected void onDetachedFromWindow() {
        if (player != null && !voiceKey.isEmpty()) {
            player.unbindListener(voiceKey, playbackListener);
        }
        super.onDetachedFromWindow();
    }
}
