import type { TranscriptPart, Turn } from "../types";
import { turnExchanges } from "../turn-exchanges";

export function intelligentUIAnswerBoundary(parts: readonly TranscriptPart[]): string {
  const exchanges = turnExchanges(parts);
  const latest = exchanges[exchanges.length - 1];
  let continuations = 0;
  for (let index = latest.start; index < latest.end; index++) {
    const part = parts[index];
    if (part.role === "system" && part.kind === "continuation") continuations++;
  }
  // 逻辑输入序号不随 token、附件多块或服务端补齐消息 ID 改变。
  // 与 turn-presentation 一致，system/continuation 也开启独立答复。
  return JSON.stringify([exchanges.length - 1, continuations]);
}

export function intelligentUIResponseParts(parts: readonly TranscriptPart[]): Set<TranscriptPart> {
  const exchanges = turnExchanges(parts);
  const latest = exchanges[exchanges.length - 1];
  let start = latest.inputEnd;
  for (let index = start; index < latest.end; index++) {
    const part = parts[index];
    if (part.role === "system" && part.kind === "continuation") start = index + 1;
  }
  // 保留原始引用，让调用方区分当前答复和仅供回看的历史过程。
  return new Set(parts.slice(start, latest.end));
}

export function intelligentUIChatScope(
  server: string,
  account: string,
  chatID: string,
  turn: Pick<Turn, "id" | "render_key">,
  parts: readonly TranscriptPart[],
): string {
  return JSON.stringify([
    "chat",
    server,
    account,
    chatID,
    turn.render_key || turn.id,
    intelligentUIAnswerBoundary(parts),
  ]);
}
