import type { Root, Code } from "mdast";
import type { Plugin } from "unified";

export type FenceCloseState = "newline" | "eof" | "open";

export type InspectedUIBlock = {
  index: number;
  closed: FenceCloseState;
  startOffset: number;
  endOffset: number;
};

/**
 * Inspect whether a top-level fenced code node in the raw Markdown source has
 * a matching CommonMark closing fence, and whether that closing fence is
 * followed by a line break or only reaches EOF.
 */
export function inspectFenceCloseState(
  markdown: string,
  startOffset: number,
  endOffset: number,
): FenceCloseState {
  if (
    typeof startOffset !== "number" ||
    typeof endOffset !== "number" ||
    startOffset < 0 ||
    endOffset <= startOffset ||
    endOffset > markdown.length
  ) {
    return "open";
  }

  const slice = markdown.slice(startOffset, endOffset);
  const openLineEnd = slice.indexOf("\n");
  if (openLineEnd < 0) return "open";

  const firstLine = slice.slice(0, openLineEnd).replace(/\r$/, "");
  const openMatch = firstLine.match(/^ {0,3}(`{3,}|~{3,})/);
  if (!openMatch) return "open";

  const fenceChar = openMatch[1][0];
  const fenceLen = openMatch[1].length;

  // Find the last non-empty line in the code block slice (CommonMark may include
  // or exclude the trailing newline in node.position.end.offset).
  const withoutTrailingNL = slice.replace(/\r?\n$/, "");
  const lastNL = withoutTrailingNL.lastIndexOf("\n");
  if (lastNL < openLineEnd) return "open";

  const lastLine = withoutTrailingNL.slice(lastNL + 1).replace(/\r$/, "");
  const closeRegex =
    fenceChar === "`"
      ? new RegExp(`^ {0,3}\`{${fenceLen},}[ \\t]*$`)
      : new RegExp(`^ {0,3}~{${fenceLen},}[ \\t]*$`);

  if (!closeRegex.test(lastLine)) {
    return "open";
  }

  // Check whether there is a newline immediately after the closing fence line.
  const endsWithNewline =
    slice.endsWith("\n") ||
    markdown[endOffset] === "\n" ||
    (markdown[endOffset] === "\r" && markdown[endOffset + 1] === "\n");

  return endsWithNewline ? "newline" : "eof";
}

/**
 * Remark plugin that marks ONLY top-level `root`-child fenced code blocks with
 * `lang.toLowerCase() === "intelligent-ui"` using stable index and fence-close
 * metadata on the resulting hast `code` element.
 *
 * Nested blocks (inside blockquotes, lists, outer fences) are deliberately NOT
 * marked so they always render as ordinary source code.
 */
export const remarkIntelligentUI: Plugin<[], Root> = function () {
  return (tree, file) => {
    const raw = typeof file.value === "string" ? file.value : String(file.value ?? "");
    let index = 0;

    for (const child of tree.children) {
      if (child.type !== "code") continue;
      const codeNode = child as Code;
      if ((codeNode.lang ?? "").toLowerCase() !== "intelligent-ui") continue;

      const startOffset = codeNode.position?.start?.offset;
      const endOffset = codeNode.position?.end?.offset;
      const closed: FenceCloseState =
        typeof startOffset === "number" && typeof endOffset === "number"
          ? inspectFenceCloseState(raw, startOffset, endOffset)
          : "open";

      const data = (codeNode.data ??= {});
      const hProps = ((data as { hProperties?: Record<string, unknown> }).hProperties ??= {});
      hProps["data-intelligent-ui-index"] = String(index);
      hProps["data-intelligent-ui-closed"] = closed;
      index++;
    }
  };
};
