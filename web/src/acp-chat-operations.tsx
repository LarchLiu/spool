import { useEffect, useRef, useState } from "react";
import { Split } from "lucide-react";
import { api } from "./api";
import { chatAgentControl } from "./agent-presentation";
import type { Chat } from "./types";
import type { Translator } from "./i18n";

export function ACPChatOperations({ chat, disabled, canFork, t, onFork }: {
  chat: Chat; disabled: boolean; canFork: boolean; t: Translator;
  onFork: (chat: Chat) => void;
}) {
  const [forking, setForking] = useState(false);
  const [error, setError] = useState("");
  const alive = useRef(true);
  useEffect(() => { alive.current = true; return () => { alive.current = false; }; }, []);
  if (!canFork || !chatAgentControl(chat, "fork")) return null;
  return <>
    <button type="button" className="icon" title={t("Fork conversation")} aria-label={t("Fork conversation")} disabled={disabled || forking} onClick={async () => {
      if (!window.confirm(t("Create an independent conversation with the complete history?"))) return;
      setForking(true); setError("");
      try { const fork = await api<Chat>(`/chats/${chat.id}/fork`, { backend: chat.backend }); if (alive.current) onFork(fork); }
      catch (failure) { if (alive.current) setError(failure instanceof Error ? failure.message : String(failure)); }
      finally { if (alive.current) setForking(false); }
    }}><Split size={14} aria-hidden="true" /></button>
    {error && <span role="alert">{error}</span>}
  </>;
}
