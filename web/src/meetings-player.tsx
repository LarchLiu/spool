import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { Pause, Play, Volume2 } from "lucide-react";
import type { Translator } from "./i18n";
import {
  meetingChunkAt,
  meetingTime,
  meetingTimeline,
  nextMeetingChunk,
  type MeetingChunk,
  type MeetingDetail,
} from "./meetings-model";

export type MeetingSeek = { at: number };

export function MeetingPlayer({
  detail,
  moreChunks,
  seek,
  audioURL,
  onPosition,
  t,
}: {
  detail: MeetingDetail;
  moreChunks?: boolean;
  seek?: MeetingSeek;
  audioURL(seq: number): string;
  onPosition(at: number): void;
  t: Translator;
}) {
  const timeline = useMemo(() => meetingTimeline(detail), [detail]);
  const audio = useRef<HTMLAudioElement>(null);
  const chunk = useRef<MeetingChunk>(null);
  const pendingSeek = useRef<number>(null);
  const requestedPlay = useRef(false);
  const [at, setAt] = useState(0);
  const [playing, setPlaying] = useState(false);
  const [error, setError] = useState(false);

  useLayoutEffect(() => {
    const node = audio.current;
    return () => {
      requestedPlay.current = false;
      if (!node) return;
      node.pause();
      node.removeAttribute("src");
      node.load();
    };
  }, []);

  function position(value: number) {
    setAt(value);
    onPosition(value);
  }
  function play(node: HTMLAudioElement) {
    void node.play().catch((error: DOMException) => {
      if (error.name === "AbortError" || node !== audio.current) return;
      requestedPlay.current = false;
      setError(true);
    });
  }
  function go(value: number, shouldPlay: boolean) {
    const next = shouldPlay
      ? nextMeetingChunk(timeline.chunks, value)
      : meetingChunkAt(timeline.chunks, value);
    loadChunk(next, value, shouldPlay);
  }
  function loadChunk(
    next: MeetingChunk | undefined,
    value: number,
    shouldPlay: boolean,
  ) {
    const node = audio.current;
    if (!node) return;
    setError(false);
    requestedPlay.current = shouldPlay && !!next;
    if (!next) {
      node.pause();
      chunk.current = null;
      pendingSeek.current = null;
      position(value);
      return;
    }
    const target = Math.max(value, next.offset_ms);
    const relative = (target - next.offset_ms) / 1000;
    position(target);
    if (chunk.current?.seq !== next.seq || node.error) {
      chunk.current = next;
      pendingSeek.current = relative;
      node.src = audioURL(next.seq);
    } else if (node.readyState >= HTMLMediaElement.HAVE_METADATA) {
      node.currentTime = relative;
    } else {
      pendingSeek.current = relative;
    }
    if (shouldPlay) play(node);
  }
  // Handle parent requests in an effect (timestamp buttons, not ordinary seeks).
  // The instance is keyed by meeting, so a snapshot refresh cannot reset playback.
  useMeetingSeek(seek, (value) => go(value, requestedPlay.current));
  const available = timeline.chunks.length > 0;
  const finished =
    detail.status === "complete" || detail.status === "interrupted";
  return (
    <section className="meeting-player" aria-label={t("meetings.audio")}>
      <audio
        ref={audio}
        preload="metadata"
        onLoadedMetadata={(event) => {
          if (pendingSeek.current !== null) {
            event.currentTarget.currentTime = Math.min(
              event.currentTarget.duration,
              pendingSeek.current,
            );
            pendingSeek.current = null;
          }
        }}
        onPlaying={(event) => {
          if (!event.currentTarget.paused) {
            requestedPlay.current = true;
            setPlaying(true);
          }
        }}
        onPause={(event) => {
          const node = event.currentTarget;
          // 源切换可能派发旧分片的异步暂停事件；自然结束则由 onEnded 接续。
          if (node.paused && !node.ended) {
            requestedPlay.current = false;
            setPlaying(false);
          }
        }}
        onTimeUpdate={(event) => {
          if (chunk.current && pendingSeek.current === null) {
            position(
              chunk.current.offset_ms +
                Math.min(
                  chunk.current.duration_ms,
                  event.currentTarget.currentTime * 1000,
                ),
            );
          }
        }}
        onEnded={() => {
          const current = chunk.current;
          if (!current) return;
          const index = timeline.chunks.findIndex(
            (item) => item.seq === current.seq,
          );
          const next = index >= 0 ? timeline.chunks[index + 1] : undefined;
          const end = current.offset_ms + current.duration_ms;
          if (requestedPlay.current && next) loadChunk(next, end, true);
          else {
            requestedPlay.current = false;
            setPlaying(false);
            position(end);
          }
        }}
        onError={() => {
          if (!chunk.current) return;
          requestedPlay.current = false;
          setPlaying(false);
          setError(true);
        }}
      />
      <div className="meeting-player-controls">
        <button
          className="meeting-play"
          type="button"
          disabled={!available}
          aria-label={t(playing ? "meetings.pausePlayback" : "meetings.play")}
          onClick={() => {
            if (requestedPlay.current) {
              requestedPlay.current = false;
              audio.current?.pause();
            } else {
              const initial = nextMeetingChunk(timeline.chunks, at) ? at : 0;
              go(initial, true);
            }
          }}
        >
          {playing ? (
            <Pause
              size={19}
              fill="currentColor"
              strokeWidth={0}
              aria-hidden="true"
            />
          ) : (
            <Play
              size={19}
              fill="currentColor"
              strokeWidth={0}
              aria-hidden="true"
            />
          )}
        </button>
        <div className="meeting-scrubber">
          <input
            aria-label={t("meetings.seek")}
            aria-valuetext={meetingTime(at)}
            disabled={!available}
            type="range"
            min={0}
            max={Math.max(1, timeline.duration)}
            step={1}
            value={Math.min(at, timeline.duration)}
            onChange={(event) =>
              go(event.currentTarget.valueAsNumber, requestedPlay.current)
            }
          />
          <div>
            <time>{meetingTime(at)}</time>
            <time>{meetingTime(timeline.duration)}</time>
          </div>
        </div>
        <Volume2 size={17} aria-hidden="true" />
      </div>
      {moreChunks && <small role="status">{t("Loading…")}</small>}
      {!moreChunks && !available && <small>{t("meetings.noAudio")}</small>}
      {!moreChunks && (timeline.hasGap || (finished && timeline.trailingGap)) && (
        <small>{t("meetings.missingAudio")}</small>
      )}
      {error && <small role="alert">{t("meetings.audioError")}</small>}
    </section>
  );
}

function useMeetingSeek(
  seek: MeetingSeek | undefined,
  apply: (at: number) => void,
) {
  const applied = useRef<MeetingSeek>(undefined);
  useEffect(() => {
    if (seek && seek !== applied.current) {
      applied.current = seek;
      apply(seek.at);
    }
  }, [seek, apply]);
}
