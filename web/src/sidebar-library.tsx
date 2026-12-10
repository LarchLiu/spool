import { Package, Plug } from "lucide-react";
import type { Translator } from "./i18n";
import type { LibrarySummary } from "./types";

export function ProjectLibraryBadge({
  items,
  t,
}: {
  items?: LibrarySummary[];
  t: Translator;
}) {
  const mcps = items?.filter((item) => item.kind === "mcp").length ?? 0;
  const skills = items?.filter((item) => item.kind === "skill").length ?? 0;
  if (!mcps && !skills) return null;
  const label = t("{mcps} MCPs · {skills} Skills", { mcps, skills });
  return (
    <small
      title={label}
      aria-label={label}
      style={{
        display: "inline-flex",
        alignItems: "center",
        gap: 3,
        flexShrink: 0,
      }}
    >
      {!!mcps && (
        <>
          <Plug size={12} aria-hidden="true" />
          {mcps}
        </>
      )}
      {!!skills && (
        <>
          <Package size={12} aria-hidden="true" />
          {skills}
        </>
      )}
    </small>
  );
}
