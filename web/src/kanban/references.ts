import type { Root, RootContent } from "mdast";
import { fromMarkdown } from "mdast-util-from-markdown";

export function itemCodeRanges(text: string) {
  const ranges: { start: number; end: number }[] = [];
  if (!text.includes("#")) return ranges;
  function visit(node: Root | RootContent) {
    if (node.type === "code" || node.type === "inlineCode") {
      const start = node.position?.start.offset;
      const end = node.position?.end.offset;
      if (start !== undefined && end !== undefined) ranges.push({ start, end });
    } else if ("children" in node) {
      node.children.forEach(visit);
    }
  }
  visit(fromMarkdown(text));
  return ranges;
}

export function itemReferenceAt(
  text: string,
  caret: number,
  code?: ReturnType<typeof itemCodeRanges>,
) {
  if (caret < 0 || caret > text.length) return null;
  const match = /(?:^|[\s(（\p{Script=Han}])#([^\s#`]*)$/u.exec(
    text.slice(0, caret),
  );
  if (!match) return null;
  const start = caret - match[1].length - 1;
  // Parse the whole draft; an inline span's closing backticks can follow the caret.
  if (
    (code ?? itemCodeRanges(text)).some(
      (range) => range.start <= start && start < range.end,
    )
  )
    return null;
  return { start, end: caret, query: match[1] };
}

export function insertItemReference(
  text: string,
  range: { start: number; end: number },
  number: number,
) {
  const insertion = `#${number} `;
  return {
    text: text.slice(0, range.start) + insertion + text.slice(range.end),
    caret: range.start + insertion.length,
  };
}

export function itemReferences(text: string, code = itemCodeRanges(text)) {
  const references: { number: number; start: number; end: number }[] = [];
  const boundary = (value: string) =>
    /[\s()（）\[\]【】{}，。！？、;；:：,.!?"'\p{Script=Han}]/u.test(value);
  let range = 0;
  for (const match of text.matchAll(/#([1-9][0-9]*)/g)) {
    const start = match.index;
    const end = start + match[0].length;
    while (range < code.length && code[range].end <= start) range++;
    if (range < code.length && code[range].start <= start) continue;
    if (
      (!start || boundary(text[start - 1])) &&
      (end === text.length || boundary(text[end]))
    ) {
      references.push({ number: Number(match[1]), start, end });
    }
  }
  return references;
}

// A matching token can retain an explicit selection, never create one.
export function selectedItemReferences<T extends { id: string; number: number }>(
  text: string,
  chosen: readonly T[] = [],
) {
  const numbers = new Set(itemReferences(text).map((item) => item.number));
  return mergeItemReferences(chosen).filter((item) => numbers.has(item.number));
}

export function mergeItemReferences<T extends { id: string }>(...groups: readonly (readonly T[])[]) {
  return [...new Map(groups.flat().map((item) => [item.id, item])).values()];
}
