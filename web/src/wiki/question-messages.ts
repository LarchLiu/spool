import type { Attachment, Chat, Turn } from "../types";
import { exchangeFiles, turnExchanges } from "../turn-exchanges";

export type WikiQuestionMessage =
  | {
      id: string;
      role: "user" | "assistant";
      text: string;
      files: Attachment[];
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

// Use the host's turn/input boundaries so attachments stay with their question,
// including attachment-only inputs and provider-restored transcript files.
export function wikiQuestionMessages(chat: Chat | null): WikiQuestionMessage[] {
  if (!chat) return [];
  const all = chat.transcript?.parts || [];
  const turns = chat.turns?.length
    ? chat.turns
    : [{ id: chat.id, part_start: 0, part_end: all.length, attachments: [] }];
  return turns.flatMap((turn) => {
    const parts = all.slice(turn.part_start, turn.part_end);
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
            id: `${turn.id}-input-${exchange.start}`,
            role: "user",
            text,
            files,
          });
        parts.slice(exchange.inputEnd, exchange.end).forEach((part, offset) => {
          if (
            part.role === "assistant" &&
            part.kind === "text" &&
            part.text.trim()
          )
            messages.push({
              id: `${turn.id}-response-${exchange.inputEnd + offset}`,
              role: "assistant",
              text: part.text,
              files: [],
            });
        });
        return messages;
      },
    );
    if ("error" in turn && turn.error)
      messages.push({ id: `${turn.id}-error`, role: "error", turn });
    return messages;
  });
}
