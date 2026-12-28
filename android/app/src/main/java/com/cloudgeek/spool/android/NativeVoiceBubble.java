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
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeVoiceBubble extends LinearLayout {
    private final NativeDomainPresentation chrome;
    private final NativeUi ui;
    final NativeVoicePlayButton playButton;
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
        playButton.playing(isPlaying);
        waveform.setPlayback(isPlaying, progress);
        durationView.setText(isPlaying
                ? NativeVoiceRecorder.formatDuration(Math.min(currentMs, durationMs), NativeVoiceRecorder.formatDuration(durationMs).length())
                : NativeVoiceRecorder.formatDuration(durationMs));
        if (error) {
            statusView.setText(ui.t("Could not play voice message"));
            chrome.textColor(statusView, "error");
            statusView.setVisibility(VISIBLE);
        } else if (statusView.getText().equals(ui.t("Could not play voice message"))) {
            statusView.setVisibility(GONE);
        }
    }

    NativeVoiceBubble(NativeUi parent) {
        super(parent.context);
        chrome = new NativeDomainPresentation(parent, this);
        NativeUi ui = chrome.ui;
        this.ui = ui;
        setOrientation(VERTICAL);
        GradientDrawable shape = ui.shape(ui.soft, 16, ui.line);
        shape.setCornerRadii(new float[] {
                ui.dp(16), ui.dp(16), ui.dp(16), ui.dp(16),
                ui.dp(5), ui.dp(5), ui.dp(16), ui.dp(16)
        });
        setBackground(shape);
        chrome.paint(this, next -> { GradientDrawable surface = ui.shape(next.palette.soft, chrome.corner(next, 16), NativeDomainPresentation.color(next, "border")); float radius = ui.dp(chrome.corner(next, 16)), tail = ui.dp(chrome.corner(next, 5)); surface.setCornerRadii(new float[] {radius,radius,radius,radius,tail,tail,radius,radius}); setBackground(surface); });
        setPadding(ui.dp(12), ui.dp(10), ui.dp(12), ui.dp(10)); NativeDomainPresentation.find(ui).padding(this, 10, 10);

        LinearLayout mainRow = ui.row();
        mainRow.setGravity(Gravity.CENTER_VERTICAL);

        playButton = new NativeVoicePlayButton(ui, () -> {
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

        durationView = NativeDomainPresentation.find(ui).meta("0:00");
        durationView.setSingleLine(true);
        durationView.setFontFeatureSettings("tnum");
        mainRow.addView(durationView, new LinearLayout.LayoutParams(-2, -2));

        transcriptToggle = ui.row();
        transcriptToggle.setGravity(Gravity.CENTER_VERTICAL);
        transcriptToggle.setPadding(ui.dp(6), ui.dp(4), ui.dp(6), ui.dp(4)); NativeDomainPresentation.find(ui).padding(transcriptToggle, 4, 4);
        transcriptToggle.setBackground(ui.states(0, 8, 0, ui.hover, 0, ui.hover)); NativeDomainPresentation.find(ui).paint(transcriptToggle, next -> transcriptToggle.setBackground(ui.states(0, NativeDomainPresentation.find(ui).corner(next, 8), 0, next.palette.hover, 0, next.palette.hover)));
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

        statusView = NativeDomainPresentation.find(ui).label("", "text.secondary");
        statusView.setVisibility(GONE);
        LinearLayout.LayoutParams statusParams = new LinearLayout.LayoutParams(-1, -2);
        statusParams.topMargin = ui.dp(6);
        addView(statusView, statusParams); chrome.margins(statusView, 6, 0);

        transcriptDivider = new View(ui.context);
        transcriptDivider.setBackgroundColor(ui.line);
        transcriptDivider.setVisibility(GONE);
        LinearLayout.LayoutParams divParams = new LinearLayout.LayoutParams(-1, ui.dp(1));
        divParams.topMargin = ui.dp(8);
        addView(transcriptDivider, divParams); chrome.margins(transcriptDivider, 8, 0); chrome.paint(transcriptDivider, next -> transcriptDivider.setBackgroundColor(NativeDomainPresentation.color(next, "border")));

        transcriptView = NativeDomainPresentation.find(ui).label("", "text.body");
        transcriptView.setTextIsSelectable(true);

        transcriptView.setVisibility(GONE);
        LinearLayout.LayoutParams textParams = new LinearLayout.LayoutParams(-1, -2);
        textParams.topMargin = ui.dp(8);
        addView(transcriptView, textParams); chrome.margins(transcriptView, 8, 0);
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
            playButton.playing(false);
            waveform.setPlayback(false, 0f);
            durationView.setText(NativeVoiceRecorder.formatDuration(durationMs));
        }

        boolean hasTranscript = !transcriptText.isEmpty();
        transcriptToggle.setVisibility(hasTranscript ? VISIBLE : GONE);
        if (!hasTranscript) showTranscript = false;
        syncTranscriptVisibility();

        if (transcribing && !hasTranscript) {
            statusView.setText(ui.t("Transcribing…"));
            chrome.textColor(statusView, "muted");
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
