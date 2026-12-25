import { fromMarkdown } from "mdast-util-from-markdown";

export type WikiDocument = { path: string; title: string; content: string };
export type RevisionRequest = {
  text: string;
  message_ref?: string | null;
  received_at?: string | null;
  context?: string | null;
  status: "pending" | "applied" | "partial" | "not_applied" | "superseded";
  resolution: string;
  files: string[];
};
export type RevisionContext = {
  id: string;
  previous_revision_id?: string | null;
  requests: RevisionRequest[];
};
export type Revision = {
  revision_id: string;
  parent_revision_id: string;
  kind: string;
  created_at: string;
  source_sha: string;
  source_dirty: boolean;
  validation: string;
  summary: string;
  revision_context?: RevisionContext | null;
};
export function revisionRequestStatus(status: RevisionRequest["status"]) {
  return (
    (
      {
        pending: "Pending",
        applied: "Applied",
        partial: "Partially applied",
        not_applied: "Not applied",
        superseded: "Superseded",
      } as const
    )[status] || "Pending"
  );
}
export type WikiBundle = {
  project_id: string;
  project_name: string;
  account_id: string;
  status: "missing" | "published" | "unverified" | "unversioned";
  updating: boolean;
  state: {
    revision_id: string;
    source_sha: string;
    source_dirty: boolean;
    updated_at: string;
  };
  revision: Revision | null;
  revisions: Revision[];
  history_incomplete?: boolean;
  documents: WikiDocument[];
  graph: unknown;
  changes: string;
};
export type SourceRef = { path: string; line?: number };
export function sourceRef(value: string): SourceRef | null {
  const match = value.trim().match(/^([^\s:]+?)(?::(\d+)(?:-\d+)?)?$/);
  if (
    !match ||
    match[1].startsWith("/") ||
    match[1].split("/").some((p) => !p || p === ".." || p === ".") ||
    /[\\?#\u0000-\u001f]/.test(match[1])
  )
    return null;
  return { path: match[1], line: match[2] ? Number(match[2]) : undefined };
}
export function resolveDocument(
  current: string,
  href: string,
): { path: string; hash: string } | null {
  try {
    const value = decodeURIComponent(href);
    if (
      /^[a-z][a-z0-9+.-]*:/i.test(value) ||
      value.startsWith("/") ||
      value.includes("\\")
    )
      return null;
    const [relative, hash = ""] = value.split("#", 2);
    const parts = current.split("/").slice(0, -1);
    if (!relative) return { path: current, hash };
    for (const p of relative.split("/")) {
      if (p === "..") {
        if (!parts.length) return null;
        parts.pop();
      } else if (p && p !== ".") parts.push(p);
    }
    const path = parts.join("/");
    return /\.md$/i.test(path) ? { path, hash } : null;
  } catch {
    return null;
  }
}
// Evidence becomes a local action, never a network URL. Keep fenced, indented,
// nested, and inline code spans verbatim using Markdown AST offsets so references
// inside code (including inside blockquotes or lists) cannot become interactive markup.
export function evidenceMarkdown(content: string) {
  const tree = fromMarkdown(content);
  const protectedRanges: Array<[number, number]> = [];
  const collect = (node: {
    type: string;
    position?: { start?: { offset?: number }; end?: { offset?: number } };
    children?: unknown[];
  }) => {
    if (
      node.type === "code" ||
      node.type === "inlineCode" ||
      node.type === "link" ||
      node.type === "linkReference" ||
      node.type === "image" ||
      node.type === "imageReference" ||
      node.type === "definition" ||
      node.type === "html"
    ) {
      const start = node.position?.start?.offset;
      const end = node.position?.end?.offset;
      if (typeof start === "number" && typeof end === "number" && end > start) {
        protectedRanges.push([start, end]);
      }
      return;
    }
    if (Array.isArray(node.children)) {
      for (const child of node.children) {
        if (child && typeof child === "object") {
          collect(child as typeof node);
        }
      }
    }
  };
  collect(tree);
  protectedRanges.sort((a, b) => a[0] - b[0]);

  const replaceRefs = (segment: string) =>
    segment.replace(/\[ref:\s*([^\]]+)\]/g, (all, value: string) =>
      sourceRef(value)
        ? `[${value.trim()}](#wiki-source=${encodeURIComponent(value.trim())})`
        : all,
    );

  let cursor = 0;
  let result = "";
  for (const [start, end] of protectedRanges) {
    if (start > cursor) {
      result += replaceRefs(content.slice(cursor, start));
    }
    if (end > cursor) {
      result += content.slice(Math.max(cursor, start), end);
      cursor = end;
    }
  }
  if (cursor < content.length) {
    result += replaceRefs(content.slice(cursor));
  }
  return result;
}
export function references(
  document: WikiDocument,
  graph: unknown,
): SourceRef[] {
  const values = [...document.content.matchAll(/\[ref:\s*([^\]]+)\]/g)].map(
    (m) => m[1],
  );
  const domain = document.path.match(/^domains\/(.+)\.md$/)?.[1];
  for (const entry of graphEntries(graph)) {
    if (
      entry.doc === document.path ||
      entry.flow_doc === document.path ||
      (domain !== undefined && entry.domain_id === domain)
    ) {
      if (Array.isArray(entry.code_refs))
        values.push(
          ...entry.code_refs.filter((v): v is string => typeof v === "string"),
        );
    }
  }
  const unique = new Map<string, SourceRef>();
  values.forEach((value) => {
    const ref = sourceRef(value);
    if (ref) unique.set(`${ref.path}:${ref.line || ""}`, ref);
  });
  return [...unique.values()];
}
function graphEntries(graph: unknown): Record<string, unknown>[] {
  if (!graph || typeof graph !== "object" || Array.isArray(graph)) return [];
  return Object.entries(graph).flatMap(([group, value]) =>
    Array.isArray(value)
      ? value
          .filter(
            (e): e is Record<string, unknown> =>
              !!e && typeof e === "object" && !Array.isArray(e),
          )
          .map((e) => ({ ...e, $group: group }))
      : [],
  );
}
export type RelatedDocument = {
  document: WikiDocument;
  reason: "Document link" | "Linked from" | "Shared business domain";
};
export function relatedDocuments(
  current: WikiDocument,
  bundle: WikiBundle,
): RelatedDocument[] {
  const paths = new Map<string, RelatedDocument["reason"]>();
  const links = (d: WikiDocument) =>
    [...d.content.matchAll(/\[[^\]]+\]\(([^\s)]+)(?:\s+[^)]*)?\)/g)].flatMap(
      (m) => resolveDocument(d.path, m[1])?.path || [],
    );
  for (const path of links(current)) paths.set(path, "Document link");
  for (const d of bundle.documents)
    if (links(d).includes(current.path) && !paths.has(d.path))
      paths.set(d.path, "Linked from");
  const entries = graphEntries(bundle.graph);
  const domain = current.path.match(/^domains\/(.+)\.md$/)?.[1];
  const domains = new Set(
    entries
      .filter((e) => e.flow_doc === current.path || e.doc === current.path)
      .map((e) => e.domain_id)
      .filter((v) => typeof v === "string"),
  );
  if (domain) domains.add(domain);
  for (const entry of entries) {
    if (typeof entry.domain_id !== "string" || !domains.has(entry.domain_id))
      continue;
    for (const p of [
      entry.doc,
      entry.flow_doc,
      `domains/${entry.domain_id}.md`,
    ])
      if (typeof p === "string" && !paths.has(p))
        paths.set(p, "Shared business domain");
  }
  return [...paths]
    .filter(([p]) => p !== current.path)
    .flatMap(([path, reason]) => {
      const document = bundle.documents.find((d) => d.path === path);
      return document ? [{ document, reason }] : [];
    });
}
export function changedDocuments(older: WikiBundle, newer: WikiBundle) {
  const old = new Map(older.documents.map((d) => [d.path, d]));
  const latest = new Map(newer.documents.map((d) => [d.path, d]));
  return [...new Set([...old.keys(), ...latest.keys()])]
    .sort()
    .flatMap((path) => {
      const before = old.get(path),
        after = latest.get(path);
      return before?.content === after?.content
        ? []
        : [
            {
              path,
              before,
              after,
              kind: !before
                ? ("Added" as const)
                : !after
                  ? ("Removed" as const)
                  : ("Modified" as const),
            },
          ];
    });
}
export function graphChanges(older: WikiBundle, newer: WikiBundle) {
  const entries = (b: WikiBundle) =>
    new Map(
      graphEntries(b.graph)
        .filter((e) => typeof e.id === "string")
        .map((e) => [`${e.$group}/${e.id}`, e]),
    );
  const old = entries(older),
    latest = entries(newer);
  // Canonicalize object keys; ordering in generated JSON is not a change.
  const canonical = (value: unknown): string =>
    JSON.stringify(value, (_, v) =>
      v && typeof v === "object" && !Array.isArray(v)
        ? Object.fromEntries(
            Object.entries(v).sort(([a], [b]) => a.localeCompare(b)),
          )
        : v,
    );
  return [...new Set([...old.keys(), ...latest.keys()])]
    .sort()
    .flatMap((id) => {
      const before = old.get(id),
        after = latest.get(id);
      return canonical(before) === canonical(after)
        ? []
        : [
            {
              id,
              name: String(after?.name || before?.name || id),
              kind: !before
                ? ("Added" as const)
                : !after
                  ? ("Removed" as const)
                  : ("Modified" as const),
            },
          ];
    });
}
export function headingID(text: string) {
  return (
    text
      .toLowerCase()
      .trim()
      .replace(/[^\p{L}\p{N}_\-\s]/gu, "")
      .replace(/\s/g, "-") || "section"
  );
}

// Entry documents lead the overview regardless of filename or translated title.
export function orderedDocuments(documents: WikiDocument[]) {
  const rank = (path: string) =>
    path === "index.md"
      ? 0
      : path === "overview.md"
        ? 1
        : path.includes("/")
          ? 3
          : 2;
  return [...documents].sort(
    (a, b) => rank(a.path) - rank(b.path) || a.path.localeCompare(b.path),
  );
}
