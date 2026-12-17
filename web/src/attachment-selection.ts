import { appBasePath, appURL } from "./app-path";
import { imageSource } from "./image-source";
import type { Attachment } from "./types";

export type DraftAttachment = Attachment & { file: File };

export type QueuedDraft = {
  kanban_items?: import("./kanban/types").Thread[];
  message: string;
  files: { name: string; media_type: string; data: string }[];
};

export function queuedDraftFiles(draft: QueuedDraft): File[] {
  return draft.files.map(
    (file) =>
      new File(
        [
          Uint8Array.from(atob(file.data), (character) =>
            character.charCodeAt(0),
          ),
        ],
        file.name,
        { type: file.media_type },
      ),
  );
}

export function pasteAttachments(
  event: {
    clipboardData: DataTransfer | null;
    preventDefault: () => void;
  },
  addFiles: (files: File[]) => void,
  enabled = true,
) {
  if (!enabled) return;
  const clipboard = event.clipboardData;
  if (!clipboard) return;
  const files = attachmentFiles(clipboard);
  if (!files.length) return;
  event.preventDefault();
  addFiles(files);
}

export function attachmentFiles(transfer: DataTransfer): File[] {
  const files = Array.from(transfer.files);
  // Some webviews expose files only through transfer items.
  return files.length
    ? files
    : Array.from(transfer.items).flatMap((item) => {
        const file = item.kind === "file" ? item.getAsFile() : null;
        return file ? [file] : [];
      });
}

export function hasAttachmentFiles(transfer: DataTransfer | null): boolean {
  // During dragover the file bytes are protected; only metadata is available.
  return (
    !!transfer &&
    (Array.from(transfer.types).includes("Files") ||
      transfer.files.length > 0 ||
      Array.from(transfer.items).some((item) => item.kind === "file"))
  );
}

export function validateAttachments(files: { size: number }[]): string | null {
  if (
    files.length > 6 ||
    files.reduce((total, file) => total + file.size, 0) > 16 * 1024 * 1024
  )
    return "Attach at most 6 files, up to 16 MB total";
  if (files.some((file) => !file.size || file.size > 4 * 1024 * 1024))
    return "Each attachment must be nonempty and at most 4 MB";
  return null;
}

function attachmentSource(chatID: string, file: Attachment, address?: string): string | undefined {
  if (!address) return;
  const source = imageSource(address, chatID || undefined);
  if (!source) return;
  if (source.startsWith("data:") || source.startsWith("blob:")) return source;
  if (!chatID) return;
  const base = appBasePath();
  const canonical = base !== "/" && source.startsWith(base) ? "/" + source.slice(base.length) : source;
  const path = new URL(canonical, "http://spool.invalid").pathname;
  const chat = `/api/chats/${encodeURIComponent(chatID)}`;
  if (path === `${chat}/attachments` || file.file_path && path === `${chat}/file`) return source;
}

export function attachmentURL(chatID: string, file: Attachment): string {
  return attachmentSource(chatID, file, file.preview_url) ||
    (chatID && file.id?.trim()
      ? appURL(`/api/chats/${encodeURIComponent(chatID)}/attachments?id=${encodeURIComponent(file.id)}`)
      : "");
}

export function attachmentDownloadURL(chatID: string, file: Attachment): string {
  return attachmentSource(chatID, file, file.download_url) || attachmentURL(chatID, file);
}

export function releaseAttachments(files: DraftAttachment[]) {
  for (const file of files)
    if (file.preview_url) URL.revokeObjectURL(file.preview_url);
}

export async function prepareAttachments(
  files: File[],
): Promise<DraftAttachment[]> {
  const excerpts = await Promise.all(
    files.map(async (file) =>
      /^(text\/|application\/(json|javascript|xml))/.test(file.type) ||
      /\.(json|md|txt|csv|go|rs|ts|tsx|js|py|yaml|yml|toml|log)$/i.test(
        file.name,
      )
        ? file.slice(0, 4096).text()
        : undefined,
    ),
  );
  return files.map((file, index) => ({
    id: crypto.randomUUID(),
    name: file.name,
    media_type: file.type || "application/octet-stream",
    size: file.size,
    file,
    preview_url: file.type.startsWith("image/")
      ? URL.createObjectURL(file)
      : undefined,
    excerpt: excerpts[index],
  }));
}
