import { ArrowUp, LoaderCircle, Mic, Square } from "lucide-react";
import type { Translator } from "./i18n";
import { useVoiceHold, type VoiceCapture } from "./voice-composer.js";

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
  const { consumeClick, ...hold } = useVoiceHold(voiceCapture, disabled);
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
      {...hold}
      onKeyDown={voiceCapture || recordedVoice ? event => {
        if (event.repeat && (event.key === "Enter" || event.key === " ")) event.preventDefault();
      } : undefined}
      onClick={event => {
        if (consumeClick(event)) return;
        if (voiceCapture) {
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
