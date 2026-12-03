import { useRef } from "react";
import { ArrowUp, LoaderCircle, Mic, Square } from "lucide-react";
import type { Translator } from "./i18n";

type VoiceCapture = {
  active: boolean;
  start: () => void;
  finish: () => void;
  cancel: () => void;
};

export function ComposerSendButton({
  active,
  stopping,
  disabled,
  voiceCapture,
  recordedVoice = false,
  t,
  onStop,
}: {
  active: boolean;
  stopping: boolean;
  disabled: boolean;
  voiceCapture?: VoiceCapture;
  recordedVoice?: boolean;
  t: Translator;
  onStop: () => void;
}) {
  const pointer = useRef<number | null>(null);
  const suppressClick = useRef(false);
  const showStop = active && !voiceCapture && !recordedVoice;
  const label = t(voiceCapture ? voiceCapture.active ? "Finish voice recording" : "Start voice recording"
    : recordedVoice ? "Send voice message" : showStop ? stopping ? "Stopping…" : "Stop response" : "Send message");
  return (
    <button
      className="send"
      type={showStop || voiceCapture ? "button" : "submit"}
      aria-label={label}
      title={voiceCapture ? t("Hold to record") : label}
      data-voice-capture={voiceCapture ? "" : undefined}
      aria-busy={showStop && stopping || undefined}
      onPointerDown={event => {
        if (event.button !== 0 || !event.isPrimary) return;
        suppressClick.current = false;
        if (!voiceCapture || voiceCapture.active) return;
        event.currentTarget.setPointerCapture(event.pointerId);
        pointer.current = event.pointerId;
        suppressClick.current = true;
        voiceCapture.start();
      }}
      onPointerUp={event => {
        if (pointer.current !== event.pointerId) return;
        pointer.current = null;
        voiceCapture?.finish();
      }}
      onPointerCancel={event => {
        if (pointer.current !== event.pointerId) return;
        pointer.current = null;
        voiceCapture?.cancel();
      }}
      onLostPointerCapture={event => {
        if (pointer.current !== event.pointerId) return;
        pointer.current = null;
        voiceCapture?.cancel();
      }}
      onContextMenu={voiceCapture ? event => event.preventDefault() : undefined}
      onKeyDown={voiceCapture || recordedVoice ? event => {
        if (event.repeat && (event.key === "Enter" || event.key === " ")) event.preventDefault();
      } : undefined}
      onClick={event => {
        // 松手产生的合成 click 不能点到刚变成发送键的同一个按钮。
        const fromPointer = event.detail > 0 || ("pointerType" in event.nativeEvent && !!event.nativeEvent.pointerType);
        if (suppressClick.current && fromPointer) {
          suppressClick.current = false;
          event.preventDefault();
        } else if (voiceCapture) {
          // 键盘或辅助技术结束录音时，同一个 click 也不能提交表单。
          event.preventDefault();
          if (voiceCapture.active) voiceCapture.finish();
          else voiceCapture.start();
        } else if (showStop) onStop();
      }}
      disabled={disabled}
    >
      {voiceCapture ? <Mic size={20} /> : showStop ? (
        stopping ? (
          <LoaderCircle className="stop-spinner" size={18} />
        ) : (
          <Square size={14} fill="currentColor" />
        )
      ) : (
        <ArrowUp size={20} />
      )}
    </button>
  );
}
