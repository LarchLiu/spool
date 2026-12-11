import { useLayoutEffect, useRef, useState, type MouseEvent, type PointerEvent, type ReactNode } from "react";
import { Keyboard, X } from "lucide-react";
import type { Translator } from "./i18n";
import { VoiceMessageIcon } from "./voice-message-icon";
import {
  VOICE_MAX_DURATION_MS,
  VOICE_MIN_DURATION_MS,
  VoiceRecorder,
  canRecordVoice,
  formatVoiceDuration,
  voiceSampleLimit,
  type RecordedVoice,
} from "./voice-recorder.js";

export type VoiceRecordingHandle = {
  recording: boolean;
  starting: boolean;
  start: () => Promise<void>;
  cancel: () => void;
  finish: () => void;
  elapsedMs: number;
  levels: number[];
  maxDurationMs: number;
};

export function useVoiceRecording({
  scope,
  maxDurationMs = VOICE_MAX_DURATION_MS,
  maxBytes,
  onRecorded,
  onError,
  t,
}: {
  scope: string | null;
  maxDurationMs?: number;
  maxBytes?: number;
  onRecorded: (voice: RecordedVoice) => void;
  onError: (message: string) => void;
  t: Translator;
}): VoiceRecordingHandle {
  const recorderRef = useRef<VoiceRecorder | null>(null);
  // Browsers cannot abort a pending permission prompt. Keep its lock even
  // after cancellation until getUserMedia settles and the late stream is stopped.
  const pendingRef = useRef<VoiceRecorder | null>(null);
  const timerRef = useRef<ReturnType<typeof setInterval> | null>(null);
  const [recording, setRecording] = useState(false);
  const [starting, setStarting] = useState(false);
  const [elapsedMs, setElapsedMs] = useState(0);
  const [levels, setLevels] = useState<number[]>(() => Array(24).fill(14));
  const callbacks = useRef({ onRecorded, onError, t });
  useLayoutEffect(() => { callbacks.current = { onRecorded, onError, t }; });

  const stopTimer = () => {
    if (timerRef.current !== null) clearInterval(timerRef.current);
    timerRef.current = null;
  };
  const dispose = () => {
    stopTimer();
    recorderRef.current?.cancel();
    recorderRef.current = null;
  };
  const cancel = () => {
    dispose();
    setRecording(false);
    setStarting(false);
    setElapsedMs(0);
  };

  const finish = () => {
    const recorder = recorderRef.current;
    if (!recorder) return;
    if (pendingRef.current === recorder) {
      // 松手时权限或音频初始化尚未完成，迟到的音轨不能开始录音。
      cancel();
      return;
    }
    stopTimer();
    recorderRef.current = null;
    setRecording(false);
    const recorded = recorder.stop();
    setElapsedMs(0);
    const { onRecorded, onError, t } = callbacks.current;
    if (recorded.durationMs < VOICE_MIN_DURATION_MS) {
      URL.revokeObjectURL(recorded.objectURL);
      onError(t("Voice recording is too short"));
      return;
    }
    onRecorded(recorded);
  };

  const maxSamples = voiceSampleLimit(maxDurationMs, maxBytes);
  const start = async () => {
    if (!scope || recorderRef.current || pendingRef.current) return;
    if (!canRecordVoice()) {
      onError(t("Microphone recording is not supported in this browser"));
      return;
    }
    const recorder = new VoiceRecorder(maxSamples);
    recorderRef.current = pendingRef.current = recorder;
    setStarting(true);
    setElapsedMs(0);
    setLevels(Array(24).fill(14));
    try {
      const active = await recorder.start(
        (level) => setLevels((prev) => [...prev.slice(1), level]),
        () => { if (recorderRef.current === recorder) finish(); },
      );
      if (!active || recorderRef.current !== recorder) return;
      const startedAt = performance.now();
      setRecording(true);
      timerRef.current = setInterval(() => {
        const elapsed = performance.now() - startedAt;
        setElapsedMs(Math.min(elapsed, maxDurationMs));
        if (elapsed >= maxDurationMs && recorderRef.current === recorder) finish();
      }, 100);
    } catch (error) {
      if (recorderRef.current !== recorder) return;
      recorderRef.current = null;
      const { onError, t } = callbacks.current;
      const name = error instanceof Error ? error.name : "";
      if (name === "NotAllowedError" || name === "PermissionDeniedError") {
        onError(t("Microphone access was denied"));
      } else if (name === "NotFoundError" || name === "DevicesNotFoundError") {
        onError(t("No microphone was found"));
      } else {
        onError(t("Could not start microphone recording"));
      }
    } finally {
      pendingRef.current = null;
      setStarting(false);
    }
  };

  useLayoutEffect(() => {
    setRecording(false);
    setElapsedMs(0);
    return dispose;
  }, [scope, maxDurationMs, maxBytes]);

  return { recording, starting, start, cancel, finish, elapsedMs, levels, maxDurationMs };
}

export type VoiceCapture = {
  active: boolean;
  start: () => void;
  finish: () => void;
  cancel: () => void;
};

/** 在同一个控件上保留按住手势，避免状态更换时丢失松手事件。 */
export function useVoiceHold(capture: VoiceCapture | undefined, disabled: boolean) {
  const pointer = useRef<number | null>(null);
  const suppressClick = useRef(false);
  const cancelPointer = (event: PointerEvent<HTMLElement>) => {
    if (pointer.current !== event.pointerId) return;
    pointer.current = null;
    capture?.cancel();
  };
  return {
    onPointerDown(event: PointerEvent<HTMLElement>) {
      if (event.button !== 0 || !event.isPrimary) return;
      suppressClick.current = false;
      if (!capture || disabled || capture.active) return;
      event.currentTarget.setPointerCapture(event.pointerId);
      pointer.current = event.pointerId;
      suppressClick.current = true;
      capture.start();
    },
    onPointerUp(event: PointerEvent<HTMLElement>) {
      if (pointer.current !== event.pointerId) return;
      pointer.current = null;
      capture?.finish();
    },
    onPointerCancel: cancelPointer,
    onLostPointerCapture: cancelPointer,
    onContextMenu: capture ? (event: MouseEvent<HTMLElement>) => event.preventDefault() : undefined,
    consumeClick(event: MouseEvent<HTMLElement>) {
      // 松手生成的 click 不得触发刚变成发送键的同一个控件。
      const fromPointer = event.detail > 0 || ("pointerType" in event.nativeEvent && !!event.nativeEvent.pointerType);
      if (!suppressClick.current || !fromPointer) return false;
      suppressClick.current = false;
      event.preventDefault();
      return true;
    },
  };
}

export function ComposerVoiceInput({ capture, disabled, children, t }: {
  capture?: VoiceCapture;
  disabled: boolean;
  children?: ReactNode;
  t: Translator;
}) {
  const { consumeClick, ...hold } = useVoiceHold(capture, disabled);
  return (
    <div className="composer-voice-input" {...hold}>
      {capture && (
        <button type="button" className="composer-voice-hint" data-recording={capture.active}
          disabled={disabled && !capture.active}
          aria-label={t(capture.active ? "Finish voice recording" : "Hold to record")}
          onKeyDown={event => {
            if (event.repeat && (event.key === "Enter" || event.key === " ")) event.preventDefault();
          }}
          onClick={event => {
            if (consumeClick(event)) return;
            if (capture.active) capture.finish();
            else capture.start();
          }}>
          {!capture.active && t("Hold to record")}
        </button>
      )}
      {children}
    </div>
  );
}

export function ComposerInputModeButton({ voice, onClick, t }: {
  voice: boolean;
  onClick: () => void;
  t: Translator;
}) {
  const label = t(voice ? "Switch to text input" : "Switch to voice input");
  return (
    <button type="button" className="icon composer-mode-toggle" aria-label={label} title={label} onClick={onClick}>
      {voice ? <Keyboard size={18} /> : <VoiceMessageIcon size={20} />}
    </button>
  );
}

export function ComposerVoiceBar({
  elapsedMs,
  maxDurationMs,
  levels,
  onCancel,
  t,
}: {
  elapsedMs: number;
  maxDurationMs: number;
  levels: number[];
  onCancel: () => void;
  t: Translator;
}) {
  return (
    <div className="composer-voice-bar" role="region" aria-label={t("Voice recording")}>
      <button
        type="button"
        className="icon voice-bar-cancel"
        aria-label={t("Cancel voice recording")}
        title={t("Cancel voice recording")}
        onClick={onCancel}
      >
        <X size={18} />
      </button>
      <span className="voice-rec-dot" aria-hidden="true" />
      <span className="voice-rec-timer" role="timer" aria-live="off">
        {formatVoiceDuration(elapsedMs)} / {formatVoiceDuration(maxDurationMs)}
      </span>
      <div className="voice-rec-levels" aria-hidden="true">
        {levels.map((level, index) => (
          <span
            key={index}
            className="voice-rec-level"
            style={{ height: `${Math.max(16, Math.min(100, level))}%` }}
          />
        ))}
      </div>
    </div>
  );
}
