import type { MessageKey } from "./i18n";

// Versioned at package level while plugins ship with Spool. An installed UI
// loader and arbitrary third-party code are outside this internal contract.
export interface ProjectPluginDescriptor {
  id: string;
  label: MessageKey;
  openLabel: MessageKey;
  fallbackLabel: MessageKey;
  page: string;
  icon: "book-open" | "columns" | "audio-lines";
}
