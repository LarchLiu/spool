import { useEffect, useId, useRef, useState } from "react";
import { ChevronDown, ChevronUp, FileText, Pause, Play } from "lucide-react";
import { appURL } from "./app-path.js";
import type { Translator } from "./i18n";
import type { VoiceMessage } from "./types";
import { formatVoiceDuration } from "./voice-recorder.js";

// Keep only one voice message playing across the entire transcript.
let activeStopper: (() => void) | null = null;

function claimPlayback(stop: () => void) {
  if (activeStopper && activeStopper !== stop) {
    activeStopper();
  }
  activeStopper = stop;
}

function releasePlayback(stop: () => void) {
  if (activeStopper === stop) {
    activeStopper = null;
  }
}

export function resolveVoiceURL(url: string): string {
  if (!url) return "";
  if (url.startsWith("blob:") || url.startsWith("data:")) return url;
  return appURL(url);
}

export function VoiceMessageBubble({
  voice,
  text,
  t,
  transcribing = false,
}: {
  voice: VoiceMessage;
  text: string;
  t: Translator;
  transcribing?: boolean;
}) {
  const transcriptId = useId();
  const playback = useRef<{
    audio: HTMLAudioElement;
    stop: () => void;
    setPendingSeek: (seconds: number | null) => void;
  } | null>(null);
  const position = useRef(0);
  const [playing, setPlaying] = useState(false);
  const [progress, setProgress] = useState(0);
  const [currentMs, setCurrentMs] = useState(0);
  const [showTranscript, setShowTranscript] = useState(false);
  const [playError, setPlayError] = useState(false);

  const bars = voice.waveform?.length ? voice.waveform : Array(28).fill(24);
  const resolvedURL = resolveVoiceURL(voice.url);
  const hasTranscript = !!text.trim();

  function disposePlayback() {
    const current = playback.current;
    if (!current) return;
    playback.current = null;
    releasePlayback(current.stop);
    current.audio.pause();
    current.audio.removeAttribute("src");
    current.audio.load();
  }

  useEffect(() => {
    position.current = 0;
    setPlaying(false);
    setProgress(0);
    setCurrentMs(0);
    setPlayError(false);
    return disposePlayback;
  }, [resolvedURL]);

  const durationSeconds = (audio?: HTMLAudioElement) =>
    audio && Number.isFinite(audio.duration) && audio.duration > 0
      ? audio.duration
      : Math.max(0.001, voice.duration_ms / 1000);
  const updatePosition = (seconds: number, total: number) => {
    position.current = seconds;
    setCurrentMs(Math.round(seconds * 1000));
    setProgress(Math.max(0, Math.min(1, seconds / total)));
  };

  const togglePlay = () => {
    if (!resolvedURL) return;
    const current = playback.current;
    if (current) {
      current.stop();
      return;
    }
    setPlayError(false);
    const audio = new Audio();
    let pendingSeek: number | null = position.current > 0 ? position.current : null;
    const applyPendingSeek = () => {
      if (pendingSeek == null || playback.current?.audio !== audio) return;
      const total = durationSeconds(audio);
      const target = Math.max(0, Math.min(total, pendingSeek));
      pendingSeek = null;
      audio.currentTime = target;
      updatePosition(target, total);
    };
    // 丢弃旧的媒体缓冲区，重新播放时才能重新检查服务端权限。
    const stop = () => {
      if (playback.current?.audio !== audio) return;
      if (audio.readyState > 0 && pendingSeek == null) updatePosition(audio.currentTime, durationSeconds(audio));
      disposePlayback();
      setPlaying(false);
    };
    const fail = () => {
      if (playback.current?.audio !== audio) return;
      stop();
      setPlayError(true);
    };
    playback.current = {
      audio,
      stop,
      setPendingSeek: (seconds) => {
        pendingSeek = seconds;
      },
    };
    claimPlayback(stop);
    audio.addEventListener("loadedmetadata", applyPendingSeek);
    audio.addEventListener("timeupdate", () => {
      if (playback.current?.audio === audio && pendingSeek == null) updatePosition(audio.currentTime, durationSeconds(audio));
    });
    audio.addEventListener("ended", () => {
      if (playback.current?.audio !== audio) return;
      stop();
      updatePosition(0, durationSeconds());
    });
    audio.addEventListener("pause", () => {
      if (!audio.ended) stop();
    });
    audio.addEventListener("error", fail);
    audio.src = resolvedURL;
    if (audio.readyState > 0 && pendingSeek != null) applyPendingSeek();
    setPlaying(true);
    void audio.play().catch(fail);
  };

  const seekTo = (ratio: number) => {
    if (!resolvedURL) return;
    const current = playback.current;
    const audio = current?.audio;
    const total = durationSeconds(audio);
    const seconds = Math.max(0, Math.min(1, ratio)) * total;
    if (current && audio) {
      if (audio.readyState > 0) {
        current.setPendingSeek(null);
        audio.currentTime = seconds;
      } else {
        current.setPendingSeek(seconds);
      }
    }
    updatePosition(seconds, total);
  };

  const hasPosition = playing || progress > 0;
  const totalDuration = formatVoiceDuration(voice.duration_ms);
  const durationLabel = playing
    ? formatVoiceDuration(Math.min(currentMs, voice.duration_ms), totalDuration.length)
    : totalDuration;

  return (
    <div className="voice-bubble" data-playing={playing || undefined}>
      <div className="voice-bubble-main">
        <button
          type="button"
          className="voice-play-btn"
          aria-label={t(playing ? "Pause voice message" : "Play voice message")}
          disabled={!resolvedURL}
          onClick={togglePlay}
        >
          {playing ? (
            <Pause size={15} fill="currentColor" strokeWidth={0} />
          ) : (
            <Play
              size={15}
              fill="currentColor"
              strokeWidth={0}
              style={{ transform: "translateX(1px)" }}
            />
          )}
        </button>
        <div
          className="voice-waveform"
          role="slider"
          tabIndex={0}
          aria-label={t("Voice message playback position")}
          aria-valuemin={0}
          aria-valuemax={Math.max(1, Math.round(voice.duration_ms / 1000))}
          aria-valuenow={Math.round(currentMs / 1000)}
          onClick={(event) => {
            const rect = event.currentTarget.getBoundingClientRect();
            if (rect.width > 0) {
              seekTo((event.clientX - rect.left) / rect.width);
            }
          }}
          onKeyDown={(event) => {
            if (event.key === "ArrowRight") {
              event.preventDefault();
              seekTo(progress + 0.1);
            } else if (event.key === "ArrowLeft") {
              event.preventDefault();
              seekTo(progress - 0.1);
            }
          }}
        >
          {bars.map((peak, index) => {
            const ratio = (index + 0.5) / bars.length;
            const active = hasPosition ? ratio <= progress : false;
            const heightPct = Math.max(18, Math.min(100, peak));
            return (
              <span
                key={index}
                className="voice-bar"
                data-active={active || undefined}
                style={{ height: `${heightPct}%` }}
              />
            );
          })}
        </div>
        <span className="voice-duration">{durationLabel}</span>
        {hasTranscript && (
          <button
            type="button"
            className="voice-transcript-toggle"
            aria-controls={transcriptId}
            aria-expanded={showTranscript}
            aria-label={t(
              showTranscript ? "Hide transcript" : "Show transcript",
            )}
            title={t(showTranscript ? "Hide transcript" : "Show transcript")}
            onClick={() => setShowTranscript((open) => !open)}
          >
            <FileText size={14} />
            {showTranscript ? (
              <ChevronUp size={13} />
            ) : (
              <ChevronDown size={13} />
            )}
          </button>
        )}
      </div>
      {transcribing && (
        <div className="voice-status-note" role="status">
          {t("Transcribing…")}
        </div>
      )}
      {playError && (
        <div className="voice-status-note error" role="status">
          {t("Could not play voice message")}
        </div>
      )}
      {showTranscript && hasTranscript && (
        <div className="voice-transcript" id={transcriptId}>
          {text}
        </div>
      )}
    </div>
  );
}
