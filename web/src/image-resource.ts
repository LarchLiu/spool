import type { MessageKey } from "./i18n";
import { imageSource } from "./image-source";

export { imageSource } from "./image-source";
export type ImageResource = { name: string; url: string; downloadURL: string };

export function imageResource(name: string, source: string, download?: string, chatID?: string): ImageResource | undefined {
  const url = imageSource(source, chatID);
  if (!url) return;
  return { name, url, downloadURL: download ? imageSource(download, chatID) || url : url };
}

export function imageFailureMessage(status: number): MessageKey {
  if (status === 404 || status === 410) return "File not found";
  if (status === 401 || status === 403) return "Image access denied";
  if (status >= 400 && status < 500) return "This file cannot be previewed as an image";
  return "Image could not be loaded. Try again.";
}
