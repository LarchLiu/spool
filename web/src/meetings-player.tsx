import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { Pause, Play, Volume2 } from "lucide-react";
import type { Translator } from "./i18n";
import { meetingRead } from "./meetings-api";
import {
  meetingChunkAt,
  meetingTime,
  meetingTimeline,
  nextMeetingChunk,
  type MeetingChunk,
  type MeetingDetail,
} from "./meetings-model";

export type MeetingSeek = { at: number };

type AudioSource = {
  chunk: MeetingChunk;
  url: string;
  pendingSeek: number | null;
  probe?: AbortController;
  play?: Promise<void>;
};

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
  const source = useRef<AudioSource>(null);
  const latestTimeline = useRef(timeline);
  const requestedPlay = useRef(false);
  const [at, setAt] = useState(0);
  const [playing, setPlaying] = useState(false);
  const [error, setError] = useState(false);
  const [unavailableAudio, setUnavailableAudio] = useState(false);

  useLayoutEffect(() => {
    latestTimeline.current = timeline;
  }, [timeline]);

  useLayoutEffect(() => {
    const node = audio.current;
    return () => {
      requestedPlay.current = false;
      source.current?.probe?.abort();
      source.current = null;
      if (node) unloadAudio(node);
    };
  }, []);

  function position(value: number) {
    setAt(value);
    onPosition(value);
  }
  function playbackIntent(value: boolean) {
    requestedPlay.current = value;
    setPlaying(value);
  }
  function failPlayback() {
    playbackIntent(false);
    setError(true);
  }
  function followingChunk(current: MeetingChunk) {
    const chunks = latestTimeline.current.chunks;
    return chunks.find(
      (item) =>
        item.offset_ms > current.offset_ms ||
        (item.offset_ms === current.offset_ms && item.seq > current.seq),
    );
  }
  function mediaFailed(current: AudioSource) {
    if (current.probe) return;
    const probe = new AbortController();
    current.probe = probe;
    // MediaError exposes no HTTP status. Probe only a failed source and leave
    // actual WAV transfers (including Range requests) to the media element.
    void meetingRead(probe.signal, (signal) =>
      fetch(current.url, {
        method: "HEAD",
        credentials: "same-origin",
        cache: "no-store",
        redirect: "error",
        signal,
      }),
    )
      .then(
        (response) => response.status === 410,
        () => false,
      )
      .then((gone) => {
        if (source.current !== current || probe.signal.aborted) return;
        current.probe = undefined;
        if (!gone) {
          failPlayback();
          return;
        }
        setUnavailableAudio(true);
        if (requestedPlay.current) {
          const end = current.chunk.offset_ms + current.chunk.duration_ms;
          const next = followingChunk(current.chunk);
          loadChunk(next, end, !!next);
        } else playbackIntent(false);
      });
  }
  function play(node: HTMLAudioElement, current: AudioSource) {
    const play = node.play();
    current.play = play;
    void play.catch((error: DOMException) => {
      if (
        source.current !== current ||
        current.play !== play ||
        !requestedPlay.current ||
        error.name === "AbortError"
      )
        return;
      if (node.error || error.name === "NotSupportedError")
        mediaFailed(current);
      else failPlayback();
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
    playbackIntent(shouldPlay && !!next);
    let current = source.current;
    if (!next) {
      current?.probe?.abort();
      source.current = null;
      unloadAudio(node);
      position(value);
      return;
    }
    const target = Math.max(value, next.offset_ms);
    const relative = (target - next.offset_ms) / 1000;
    position(target);
    const url = audioURL(next.seq);
    if (!current || current.url !== url || (node.error && !current.probe)) {
      current?.probe?.abort();
      current = { chunk: next, url, pendingSeek: relative };
      source.current = current;
      node.src = url;
    } else if (node.readyState >= HTMLMediaElement.HAVE_METADATA) {
      node.currentTime = relative;
    } else {
      current.pendingSeek = relative;
    }
    if (shouldPlay && !current.probe) play(node, current);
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
          const current = source.current;
          const node = event.currentTarget;
          if (
            current &&
            current.pendingSeek !== null &&
            node.readyState >= HTMLMediaElement.HAVE_METADATA
          ) {
            node.currentTime = Math.min(node.duration, current.pendingSeek);
            current.pendingSeek = null;
          }
        }}
        onPause={(event) => {
          const node = event.currentTarget;
          // Ignore source resets and media failures; the error handler checks
          // whether the current chunk may be skipped. ended handles completion.
          if (
            node.paused &&
            !node.ended &&
            !node.error &&
            !source.current?.probe &&
            node.readyState >= HTMLMediaElement.HAVE_METADATA
          )
            playbackIntent(false);
        }}
        onTimeUpdate={(event) => {
          const current = source.current;
          if (
            current &&
            current.pendingSeek === null &&
            !event.currentTarget.error
          ) {
            position(
              current.chunk.offset_ms +
                Math.min(
                  current.chunk.duration_ms,
                  event.currentTarget.currentTime * 1000,
                ),
            );
          }
        }}
        onEnded={(event) => {
          const current = source.current?.chunk;
          if (!current || !event.currentTarget.ended) return;
          const next = followingChunk(current);
          const end = current.offset_ms + current.duration_ms;
          if (requestedPlay.current && next) loadChunk(next, end, true);
          else {
            playbackIntent(false);
            position(end);
          }
        }}
        onError={(event) => {
          if (source.current && event.currentTarget.error)
            mediaFailed(source.current);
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
              playbackIntent(false);
              audio.current?.pause();
            } else if (source.current?.probe) {
              playbackIntent(true);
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
      {!moreChunks &&
        (timeline.hasGap || (finished && timeline.trailingGap)) && (
          <small>{t("meetings.missingAudio")}</small>
        )}
      {unavailableAudio && (
        <small role="status">{t("meetings.unavailableAudio")}</small>
      )}
      {error && <small role="alert">{t("meetings.audioError")}</small>}
    </section>
  );
}

function unloadAudio(node: HTMLAudioElement) {
  node.pause();
  node.removeAttribute("src");
  node.load();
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
