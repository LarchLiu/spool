import { fromMarkdown } from "mdast-util-from-markdown";
import type { Nodes } from "mdast";

// A raw SVG can span lines that Markdown would otherwise parse as quotes or
// indentation. Fence the whole document, leaving existing code samples alone.
export function userMessageMarkdown(source: string): string {
  const opening = /<svg(?=[\s/>])/gi;
  if (!opening.test(source)) return source;
  opening.lastIndex = 0;
  const code: { start: number; end: number }[] = [];
  function collect(node: Nodes) {
    if (node.type === "code" || node.type === "inlineCode") {
      const start = node.position?.start.offset;
      const end = node.position?.end.offset;
      if (start !== undefined && end !== undefined) code.push({ start, end });
    } else if ("children" in node) node.children.forEach(collect);
  }
  collect(fromMarkdown(source));
  let result = "";
  let cursor = 0;
  for (let match; (match = opening.exec(source));) {
    const start = match.index;
    if (code.some((range) => start >= range.start && start < range.end))
      continue;
    const escapes = source.slice(0, start).match(/\\+$/)?.[0].length ?? 0;
    if (escapes % 2) continue;
    const closing = /<\/svg\s*>/gi;
    closing.lastIndex = opening.lastIndex;
    const end = closing.exec(source);
    if (!end) continue;
    const stop = closing.lastIndex;
    const svg = source.slice(start, stop);
    let fenceLength = 3;
    for (const ticks of svg.matchAll(/`+/g))
      fenceLength = Math.max(fenceLength, ticks[0].length + 1);
    const fence = "`".repeat(fenceLength);
    result +=
      source.slice(cursor, start) + `\n\n${fence}svg\n${svg}\n${fence}\n\n`;
    cursor = stop;
    opening.lastIndex = stop;
  }
  return result ? result + source.slice(cursor) : source;
}
