import type { Chat, NativeHistory } from "./types";

export function nativeHistoryMetadata(value: Pick<Chat, "native_history">) {
  return Object.hasOwn(value, "native_history")
    ? { native_history: value.native_history }
    : {};
}

export function nativeHistoryStatusKey(source: NativeHistory) {
  switch (source.status) {
    case "available":
    case "complete": return "";
    case "partial": return "Some history steps could not be read";
    case "pending": return "Native history is waiting to sync";
    default: return "Native history is unavailable";
  }
}
