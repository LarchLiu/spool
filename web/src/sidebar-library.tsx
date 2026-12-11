import type { Translator } from "./i18n";
import type { LibrarySummary } from "./types";

export function projectLibraryTitle(
  name: string,
  items: LibrarySummary[] | undefined,
  t: Translator,
): string {
  const mcps = items?.filter((item) => item.kind === "mcp").length ?? 0;
  const skills = items?.filter((item) => item.kind === "skill").length ?? 0;
  if (!mcps && !skills) return name;
  return `${name}\n${t("{mcps} MCPs · {skills} Skills", { mcps, skills })}`;
}
