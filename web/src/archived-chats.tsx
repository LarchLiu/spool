import { useEffect, useId, useRef, useState } from "react";
import { Archive, RefreshCw, X } from "lucide-react";
import type { ChatMetadata, Project } from "./types";
import type { Translator } from "./i18n";
import { api } from "./api";

/** 归档历史在恢复前不进入普通聊天路由。 */
export function ArchivedChatsDialog({ project, t, onRestore, onClose }: {
  project: Project; t: Translator; onRestore: (chat: ChatMetadata) => Promise<void>; onClose: () => void;
}) {
  const id = useId(), dialog = useRef<HTMLDialogElement>(null);
  const [chats, setChats] = useState<ChatMetadata[]>(), [error, setError] = useState("");
  const [pending, setPending] = useState(""), [revision, setRevision] = useState(0);
  const active = useRef(true), restoring = useRef(false);
  useEffect(() => {
    active.current = true;
    dialog.current?.showModal();
    return () => { active.current = false; };
  }, []);
  useEffect(() => {
    const controller = new AbortController();
    setError("");
    api<ChatMetadata[]>(`/projects/${encodeURIComponent(project.id)}/archived-chats`, undefined, controller.signal)
      .then(chats => { if (!controller.signal.aborted) setChats(chats); }).catch(error => { if (!controller.signal.aborted) setError(error instanceof Error ? error.message : t("Could not load archived chats")); });
    return () => controller.abort();
  }, [project.id, revision, t]);
  async function restore(chat: ChatMetadata) {
    if (restoring.current || chat.can_control !== true) return;
    restoring.current = true; setPending(chat.id); setError("");
    try {
      await onRestore(chat);
      if (active.current) setChats(old => old?.filter(item => item.id !== chat.id));
    } catch (error) {
      if (active.current) setError(error instanceof Error ? error.message : t("Could not restore chat"));
    } finally {
      restoring.current = false;
      if (active.current) setPending("");
    }
  }
  return <dialog ref={dialog} className="delete-chat-dialog" aria-labelledby={id} onCancel={event => {
    event.preventDefault(); if (!restoring.current) onClose();
  }}>
    <div className="dialog-heading"><h2 id={id}>{t("Archived chats")} · {project.name}</h2>
      <button className="icon" type="button" aria-label={t("Cancel")} disabled={!!pending} onClick={onClose}><X size={18} /></button></div>
    {error && <p className="error" role="alert">{error} <button type="button" className="quiet" disabled={!!pending} onClick={() => setRevision(old => old + 1)}>{t("Retry")}</button></p>}
    {!chats && !error && <p role="status">{t("Loading…")}</p>}
    {chats?.length === 0 && <p>{t("No archived chats")}</p>}
    <ul aria-label={t("Archived chats")}>
      {chats?.map(chat => <li key={chat.id}><Archive size={15} aria-hidden="true" /> <span>{chat.title || t("New chat")}</span>{" "}
        <button type="button" className="quiet" disabled={!!pending || chat.can_control !== true} aria-busy={pending === chat.id} aria-label={`${t("Restore chat")}: ${chat.title || t("New chat")}`} onClick={() => void restore(chat)}>
          <RefreshCw size={15} aria-hidden="true" />{t(pending === chat.id ? "Restoring…" : "Restore chat")}</button>
      </li>)}
    </ul>
  </dialog>;
}
