import type { Chat } from "./types";
import type { Translator } from "./i18n";
import { nativeHistoryStatusKey } from "./native-history";

// 原生来源是内部元信息，不占据正常会话正文；仅显示影响阅读的异常。
export function NativeHistoryNotice({ chat, t }: { chat: Chat; t: Translator }) {
  const source = chat.native_history;
  if (!source || (source.status !== "partial" && source.status !== "unavailable")) return null;
  const status = nativeHistoryStatusKey(source);
  return <div className="native-history-notice" role="status">
    {status && <span>{t(status)}{source.status === "partial" && !!source.skipped_steps && ` · ${source.skipped_steps}`}</span>}
  </div>;
}
