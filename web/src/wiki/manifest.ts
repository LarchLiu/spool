import type { ProjectPluginDescriptor } from "../project-plugin";

// Only this descriptor is loaded by the workspace. Reader code is a separate
// build entry and can later be distributed without changing the chat root.
export const wikiPlugin = {
  id: "wiki",
  label: "Wiki",
  openLabel: "Open Wiki for {project}",
  fallbackLabel: "Open Wiki",
  page: "wiki.html",
  icon: "book-open",
} as const satisfies ProjectPluginDescriptor;
