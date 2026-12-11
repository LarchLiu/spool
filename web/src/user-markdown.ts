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
  let codeIndex = 0;
  for (let match; (match = opening.exec(source));) {
    const start = match.index;
    while (codeIndex < code.length && code[codeIndex].end <= start) codeIndex++;
    if (codeIndex < code.length && code[codeIndex].start <= start) continue;
    let escapes = 0;
    for (let i = start - 1; i >= 0 && source[i] === "\\"; i--) escapes++;
    if (escapes % 2) continue;
    const closing = /<\/svg\s*>/gi;
    closing.lastIndex = opening.lastIndex;
    const end = closing.exec(source);
    // 后面没有闭合标签时，后续 opening 也不可能找到，不重复扫描后缀。
    if (!end) break;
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
