import { Download } from "lucide-react";
import type { Chat } from "./types";
import type { Translator } from "./i18n";
import { nativeHistoryStatusKey } from "./native-history";
import { unboundDSHChat } from "./agent-presentation";

// 原生来源是内部元信息，不占据正常会话正文；仅显示影响阅读的异常。
export function NativeHistoryNotice({ chat, t, onImport, importing = false }: { chat: Chat; t: Translator; onImport?: () => void; importing?: boolean }) {
  const source = chat.native_history;
  const readOnly = unboundDSHChat(chat);
  if (!source || (!readOnly && !onImport && source.status !== "partial" && source.status !== "unavailable")) return null;
  const status = nativeHistoryStatusKey(source);
  return <div className="native-history-notice" role="status">
    {(readOnly || onImport) && <span>{t("Native history · Read only")}</span>}
    {onImport && <button type="button" className="quiet" disabled={importing} aria-busy={importing} onClick={onImport}><Download size={15} aria-hidden="true" />{t(importing ? "Importing…" : "Import chat")}</button>}
    {status && <span>{t(status)}{source.status === "partial" && !!source.skipped_steps && ` · ${source.skipped_steps}`}</span>}
  </div>;
}
