import type { Translator } from "../i18n";
import type { Locale } from "../preferences";
import type { ProjectFile } from "../types";
import type { WikiBundle, SourceRef } from "./model";

// Small, read-only host bridge. The module has no access to chat state,
// provider configuration, window.opener or unrestricted filesystem APIs.
export interface WikiHost {
  project: string;
  account: string;
  server: string;
  t: Translator;
  locale: Locale;
  read(revision: string, signal: AbortSignal): Promise<WikiBundle>;
  source(ref: SourceRef, signal: AbortSignal): Promise<ProjectFile>;
}
