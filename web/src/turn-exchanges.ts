import type { Attachment, TranscriptPart } from "./types";

export type TurnExchange = { start: number; inputEnd: number; end: number };

// A provider turn may contain steering messages between assistant/tool parts.
// Preserve transcript order; only adjacent blocks of the same input may merge.
export function turnExchanges(parts: readonly TranscriptPart[]): TurnExchange[] {
  const exchanges: TurnExchange[] = [];
  let current: TurnExchange = { start: 0, inputEnd: 0, end: 0 };
  let response = false, inputID = "", inputTime = 0, inputUser = "";
  exchanges.push(current);
  parts.forEach((part, index) => {
    if (part.role === "user") {
      const id = part.input_id || part.id;
      if (response || (inputID && id && inputID !== id) || (inputUser && part.user_id && inputUser !== part.user_id) || (inputTime && part.timestamp && inputTime !== part.timestamp)) {
        current = { start: index, inputEnd: index, end: index };
        exchanges.push(current);
        response = false;
        inputID = "";
        inputTime = 0;
        inputUser = "";
      }
      current.inputEnd = index + 1;
      if (id) inputID = id;
      if (part.user_id) inputUser = part.user_id;
      if (part.timestamp) inputTime = part.timestamp;
    } else response = true;
    current.end = index + 1;
  });
  return exchanges;
}

export function exchangeFiles(parts: readonly TranscriptPart[], turnID: string, chatID: string, start: number): Attachment[] {
  return parts.flatMap((part, index) => {
    if (part.role !== "user") return [];
    if (part.attachment?.id?.trim()) return [{ ...part.attachment }];
    if (part.kind === "image" && part.image_url) return [{
      id: `${turnID}-image-${start + index}`, name: part.name || "image",
      media_type: part.image_url.slice(5, part.image_url.indexOf(";")),
      size: 0, preview_url: part.image_url,
    }];
    if ((part.kind === "context" || part.kind === "image") && part.name && part.file_path) {
      const extension = part.name.split(".").pop()?.toLowerCase();
      const imageType = extension === "jpg" || extension === "jpeg" ? "jpeg"
        : extension === "png" || extension === "gif" || extension === "webp" ? extension : "";
      return [{
        id: `${turnID}-file-${start + index}`, name: part.name,
        media_type: imageType ? `image/${imageType}` : "application/octet-stream", size: 0,
        file_path: part.file_path,
        preview_url: `/api/chats/${encodeURIComponent(chatID)}/file?path=${encodeURIComponent(part.file_path)}&${imageType ? "image" : "download"}=1`,
      }];
    }
    return [];
  });
}
