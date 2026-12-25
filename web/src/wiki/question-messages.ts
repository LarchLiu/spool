import type { Attachment, Chat, Turn } from "../types";
import {
  exchangeFiles,
  turnExchanges,
  turnPresentation,
} from "../turn-presentation";
import { intelligentUIAnswerBoundary } from "../intelligent-ui/chat-scope";

export type WikiQuestionMessage =
  | {
      id: string;
      role: "user" | "assistant";
      text: string;
      files: Attachment[];
      interactive?: {
        turn: string;
        boundary: string;
        streaming: boolean;
        allowEOFClose: boolean;
      };
    }
  | { id: string; role: "error"; turn: Turn };

export function wikiQuestionText(text: string) {
  const marker = "\n\n<app-context>\nWiki reader context: ";
  const end = text.lastIndexOf(marker);
  return text.startsWith("Wiki question:\n")
    ? text.slice("Wiki question:\n".length)
    : text.startsWith("/wiki ask ")
      ? text.slice(10, end < 0 ? undefined : end)
      : text;
}

// 保留宿主输入/附件边界；仅当前逻辑答案合并 Markdown，历史过程不执行。
export function wikiQuestionMessages(chat: Chat | null): WikiQuestionMessage[] {
  if (!chat) return [];
  const all = chat.transcript?.parts || [];
  const turns: Turn[] = chat.turns?.length
    ? chat.turns
    : [
        {
          id: chat.id,
          status: "",
          started_at: 0,
          part_start: 0,
          input_end: 0,
          part_end: all.length,
          attachments: [],
        },
      ];
  const eligible =
    !chat.automation_chat &&
    (!chat.project_plugin || chat.project_plugin === "wiki") &&
    (!chat.origin_kind ||
      ["user", "local", "project_plugin"].includes(chat.origin_kind));
  return turns.flatMap((turn) => {
    const parts = all.slice(turn.part_start, turn.part_end);
    const identity = turn.render_key || turn.id;
    const running = turn.status === "running";
    const presentation = turnPresentation(parts, running, true);
    const answerParts = new Set(presentation.answerParts);
    const boundary = presentation.answerParts.length
      ? intelligentUIAnswerBoundary(parts)
      : "";
    const interactive =
      eligible &&
      presentation.allModelAnswer &&
      (running || turn.status === "completed")
        ? {
            turn: identity,
            boundary,
            streaming: running,
            allowEOFClose: turn.status === "completed",
          }
        : undefined;
    const messages: WikiQuestionMessage[] = turnExchanges(parts).flatMap(
      (exchange, index) => {
        const input = parts.slice(exchange.start, exchange.inputEnd);
        const text = wikiQuestionText(
          input
            .filter((part) => part.role === "user" && part.kind === "text")
            .map((part) => part.text)
            .join("\n"),
        );
        const files =
          index === 0 && turn.attachments?.length
            ? turn.attachments
            : exchangeFiles(input, turn.id, chat.id, exchange.start);
        const messages: WikiQuestionMessage[] = [];
        if (text.trim() || files.length)
          messages.push({
            id: `${identity}-input-${exchange.start}`,
            role: "user",
            text,
            files,
          });
        parts.slice(exchange.inputEnd, exchange.end).forEach((part, offset) => {
          if (answerParts.has(part)) {
            if (part === presentation.answerParts[0])
              messages.push({
                id: `${identity}-answer-${boundary}`,
                role: "assistant",
                text: presentation.answer,
                files: [],
                ...(interactive && { interactive }),
              });
          } else if (
            part.role === "assistant" &&
            part.kind === "text" &&
            part.text.trim()
          )
            messages.push({
              id: `${identity}-response-${exchange.inputEnd + offset}`,
              role: "assistant",
              text: part.text,
              files: [],
            });
        });
        return messages;
      },
    );
    if (turn.error)
      messages.push({
        id: `${identity}-error`,
        role: "error",
        turn,
      });
    return messages;
  });
}
