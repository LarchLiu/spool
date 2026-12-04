import { useEffect, useId, useRef, useState } from "react";
import { AudioLines } from "lucide-react";
import { controlDesktopMeeting } from "./desktop-meetings";
import type { Translator } from "./i18n";
import { meetingTime, type LocalMeetingState } from "./meetings-model";

export function DesktopRecordingQueue({
  account,
  state,
  t,
  onDiscard,
}: {
  account: string;
  state: LocalMeetingState;
  t: Translator;
  onDiscard(): void;
}) {
  const [confirm, setConfirm] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const dialog = useRef<HTMLDialogElement>(null);
  const cancel = useRef<HTMLButtonElement>(null);
  const request = useRef<AbortController>(null);
  const id = useId();
  const label = t("meetings.localRecordings");
  const discard = t("meetings.discardLocalRecording");
  useEffect(() => () => request.current?.abort(), []);
  useEffect(() => {
    if (confirm) {
      dialog.current?.showModal();
      cancel.current?.focus();
    }
  }, [confirm]);
  async function remove() {
    if (request.current || !state.local_id) return;
    const work = new AbortController();
    request.current = work;
    setBusy(true);
    setError("");
    try {
      await controlDesktopMeeting(
        "discard",
        "",
        account,
        undefined,
        work.signal,
        state.local_id,
      );
      if (!work.signal.aborted) {
        setConfirm(false);
        onDiscard();
      }
    } catch (err) {
      if (!work.signal.aborted)
        setError(
          t(
            String(
              err instanceof Error ? err.message : err,
            ) as Parameters<Translator>[0],
          ),
        );
    } finally {
      request.current = null;
      if (!work.signal.aborted) setBusy(false);
    }
  }
  return (
    <>
      <button type="button" className="tf-nav" onClick={() => setConfirm(true)}>
        <AudioLines size={16} aria-hidden="true" />
        {label}
      </button>
      {confirm && (
        <dialog
          ref={dialog}
          className="delete-chat-dialog"
          aria-labelledby={id}
          aria-describedby={`${id}-description`}
          onCancel={(event) => {
            event.preventDefault();
            if (!busy) setConfirm(false);
          }}
        >
          <form
            onSubmit={(event) => {
              event.preventDefault();
              void remove();
            }}
          >
            <div className="dialog-heading">
              <h2 id={id}>{label}</h2>
            </div>
            <p>
              {t("meetings.pending")} {meetingTime(state.pending_ms)}
            </p>
            {state.error && (
              <p role="status">{t(state.error as Parameters<Translator>[0])}</p>
            )}
            <p id={`${id}-description`}>
              {t("meetings.discardLocalRecordingConfirm")}
            </p>
            {error && (
              <p className="error" role="alert">
                {error}
              </p>
            )}
            <div className="rename-chat-actions">
              <button
                ref={cancel}
                type="button"
                disabled={busy}
                onClick={() => setConfirm(false)}
              >
                {t("Cancel")}
              </button>
              <button
                type="submit"
                className="quiet destructive"
                disabled={busy}
              >
                {discard}
              </button>
            </div>
          </form>
        </dialog>
      )}
    </>
  );
}
