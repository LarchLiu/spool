import { parser } from "@lezer/javascript";
import { QUOTAS, byteLength } from "./protocol.js";

type Tree = ReturnType<typeof parser.parse>;
type SyntaxNode = Tree["topNode"];

const tsxParser = parser.configure({ dialect: "ts jsx" });
const comments = new Set(["LineComment", "BlockComment"]);
const key = (node: SyntaxNode) => `${node.name}:${node.from}:${node.to}`;
const isComment = (node: SyntaxNode) => comments.has(node.name);

interface ParsedSource {
  tree: Tree;
  view: string;
  broken: Set<string>;
  firstError: number;
}

/**
 * Lezer 的 JSX 语法要求花括号内存在表达式，但 TSX 也允许空白或纯注释。
 * 只在解析器确认的词法上下文识别这一语法差异，用等长空白视图重新解析；
 * 原始偏移、注释和源码均不改变，最终 Sucrase 校验仍使用原文。
 */
function parseSource(source: string): ParsedSource {
  let tree = tsxParser.parse(source);
  const masks: Array<{ from: number; to: number }> = [];
  tree.iterate({
    enter(ref) {
      if (ref.name !== "JSXEscape") return;
      if (ref.from < (masks.at(-1)?.to ?? 0)) return;
      // 仅在已确认的 JSX 花括号上下文消费空白和注释，不处理字符串或表达式。
      // Lezer 恢复时可能合并相邻空表达式，因此继续检查后续 JSX 文本，
      // 遇到真实表达式或标签边界立即停止。
      let from = ref.from;
      while (source[from] === "{") {
        let end = from + 1;
        for (;;) {
          while (end < source.length && /\s/u.test(source[end])) end++;
          if (source.startsWith("/*", end)) {
            const close = source.indexOf("*/", end + 2);
            if (close === -1) return;
            end = close + 2;
          } else if (source.startsWith("//", end)) {
            end += 2;
            while (
              end < source.length &&
              !/[\r\n\u2028\u2029]/u.test(source[end])
            )
              end++;
          } else {
            break;
          }
        }
        if (source[end] !== "}") return;
        masks.push({ from, to: end + 1 });
        from = end + 1;
        while (
          from < source.length &&
          source[from] !== "<" &&
          source[from] !== "{"
        )
          from++;
      }
    },
  });
  let view = source;
  if (masks.length) {
    const parts: string[] = [];
    let end = 0;
    for (const mask of masks) {
      parts.push(
        source.slice(end, mask.from),
        source.slice(mask.from, mask.to).replace(/[^\r\n\u2028\u2029]/g, " "),
      );
      end = mask.to;
    }
    parts.push(source.slice(end));
    view = parts.join("");
    tree = tsxParser.parse(view);
  }

  // 一次遍历缓存子树有效性；父级缺失分隔符即使与完整子节点同偏移，
  // 也不能反向把该子节点标为不完整。
  const broken = new Set<string>();
  const stack: boolean[] = [];
  let firstError = Infinity;
  tree.iterate({
    enter(ref) {
      const node = ref.node;
      const open = node.name === "JSXElement" ? node.firstChild : null;
      const close = open ? node.lastChild : null;
      // Lezer 和 Sucrase 都不检查 JSX 标签配对名称；已完成但名称不匹配的
      // 结束标签属于语法错误，不能当作可自动补齐的父级。
      const mismatched =
        (open?.name === "JSXOpenTag" || open?.name === "JSXFragmentTag") &&
        close?.name === "JSXCloseTag" &&
        close.lastChild?.name === "JSXEndTag" &&
        tagName(open, source) !== tagName(close, source);
      // Lezer 会把未闭合普通字符串作为恢复 token 接受，须补上词法边界校验。
      let brokenString = false;
      if (node.name === "String") {
        const quote = source[node.from];
        let end = node.from + 1;
        for (; end < node.to; end++) {
          const char = source[end];
          if (char === "\\") {
            if (source[++end] === "\r" && source[end + 1] === "\n") end++;
          } else if (char === quote) {
            break;
          } else if (/[\r\n\u2028\u2029]/u.test(char)) {
            brokenString = true;
            break;
          }
        }
        brokenString ||= end !== node.to - 1 || source[end] !== quote;
      }
      stack.push(ref.type.isError || mismatched || brokenString);
      if (ref.type.isError || mismatched || brokenString) {
        firstError = Math.min(firstError, mismatched ? close!.from : ref.from);
      }
    },
    leave(ref) {
      if (!stack.pop()) return;
      broken.add(key(ref.node));
      if (stack.length) stack[stack.length - 1] = true;
    },
  });
  return { tree, view, broken, firstError };
}

/** 结构解析和正式转译共享模块边界，但提取预览时不运行 Sucrase。 */
function moduleSyntaxError(tree: Tree): string | null {
  let error: string | null = null;
  let exports = 0;
  tree.iterate({
    enter(ref) {
      if (error) return false;
      if (
        [
          "ImportDeclaration",
          "ImportType",
          "DynamicImport",
          "ImportMeta",
        ].includes(ref.name)
      ) {
        error =
          ref.name === "DynamicImport"
            ? "dynamic import() is not allowed in intelligent-ui blocks"
            : ref.name === "ImportMeta"
              ? "import.meta is not allowed in intelligent-ui blocks"
              : "import statements are not allowed in intelligent-ui blocks";
      } else if (ref.name === "ExportDeclaration") {
        if (
          ref.node.parent?.name !== "Script" ||
          !ref.node.getChild("default")
        ) {
          error = "only export default is allowed in intelligent-ui blocks";
        } else if (++exports > 1) {
          error =
            "Multiple export default declarations are not allowed in intelligent-ui blocks";
        }
      }
    },
  });
  return error;
}

/** 完整源码必须通过容错解析器的零错误检查，包含 JSX 闭合名称匹配。 */
export function validateIntelligentUISyntax(source: string): string | null {
  if (byteLength(source) > QUOTAS.MAX_SOURCE_BYTES)
    return "Source exceeds limit";
  const parsed = parseSource(source);
  return (
    moduleSyntaxError(parsed.tree) ??
    (parsed.firstError === Infinity
      ? null
      : "Invalid intelligent-ui syntax or mismatched JSX closing tag")
  );
}

function nextCode(node: SyntaxNode | null): SyntaxNode | null {
  while (node && isComment(node)) node = node.nextSibling;
  return node;
}

interface ReturnPath {
  root: SyntaxNode;
  // 由内向外排列，只包含直接包裹返回 JSX 的圆括号。
  parentheses: SyntaxNode[];
  statement: SyntaxNode | null;
  block: SyntaxNode | null;
  declaration: SyntaxNode;
}

function jsxExpression(node: SyntaxNode | null) {
  const parentheses: SyntaxNode[] = [];
  while (node?.name === "ParenthesizedExpression") {
    parentheses.push(node);
    const open = nextCode(node.firstChild);
    if (open?.name !== "(") return null;
    node = nextCode(open.nextSibling);
  }
  if (node?.name !== "JSXElement") return null;
  return { root: node, parentheses: parentheses.reverse() };
}

/** 不进入辅助函数、回调、分支或 JSX 表达式内部寻找返回路径。 */
function returnPath(tree: Tree, source: string): ReturnPath | null {
  let declaration: SyntaxNode | null = null;
  let bare: SyntaxNode | null = null;
  for (let node = tree.topNode.firstChild; node; node = node.nextSibling) {
    if (isComment(node)) continue;
    if (!bare) bare = node;
    if (node.name === "ImportDeclaration") return null;
    if (node.name !== "ExportDeclaration") continue;
    if (declaration || !node.getChild("default")) return null;
    declaration = node;
  }
  if (!declaration) {
    if (bare?.name !== "ExpressionStatement") return null;
    const expression = nextCode(bare.firstChild);
    if (expression?.name !== "JSXElement") return null;
    return {
      root: expression,
      parentheses: [],
      statement: null,
      block: null,
      declaration: bare,
    };
  }

  const exported = nextCode(declaration.getChild("default")!.nextSibling);
  let block: SyntaxNode | null;
  if (exported?.name === "FunctionDeclaration") {
    block = exported.getChild("Block");
  } else if (exported?.name === "ArrowFunction") {
    const body = nextCode(exported.getChild("Arrow")?.nextSibling ?? null);
    if (body?.name !== "Block") {
      const expression = jsxExpression(body);
      return expression
        ? { ...expression, statement: null, block: null, declaration }
        : null;
    }
    block = body;
  } else {
    return null;
  }
  if (!block) return null;
  for (let node = block.firstChild; node; node = node.nextSibling) {
    if (node.name !== "ReturnStatement") continue;
    const keyword = node.getChild("return");
    const returned = nextCode(keyword?.nextSibling ?? null);
    // 含换行的块注释也会触发 return 的自动分号插入；
    // Lezer 恢复时仍可能把后面的表达式接上，需要显式排除。
    if (
      !keyword ||
      !returned ||
      /[\r\n\u2028\u2029]/u.test(source.slice(keyword.to, returned.from))
    )
      return null;
    const expression = jsxExpression(returned);
    return expression
      ? { ...expression, statement: node, block, declaration }
      : null;
  }
  return null;
}

interface Closing {
  text: string;
  outer: Closing | null;
}
interface Checkpoint {
  end: number;
  closing: Closing | null;
}

/** 标签名来自已解析的名称节点，不从未知源码中猜测。 */
function tagName(tag: SyntaxNode, source: string): string | null {
  const name = tag.firstChild?.nextSibling;
  if (!name || name.name === "JSXEndTag") return null;
  return source.slice(name.from, name.to);
}

function jsxCheckpoint(
  parsed: ParsedSource,
  root: SyntaxNode,
  source: string,
): Checkpoint | null {
  const valid = (node: SyntaxNode) => !parsed.broken.has(key(node));
  let checkpoint: Checkpoint | null = null;
  let closing: Closing | null = null;
  const frames: Array<{
    next: SyntaxNode | null;
    name: string | null;
    outer: Closing | null;
  }> = [];
  let node: SyntaxNode | null = root;
  while (node) {
    if (node.name === "JSXElement") {
      // 完整子节点与完整 JSX 表达式同样视为原子，不进入内部寻找替代候选。
      if (valid(node)) {
        checkpoint = { end: node.to, closing };
      } else {
        const open: SyntaxNode | null = node.firstChild;
        if (
          !open ||
          !valid(open) ||
          (open.name !== "JSXOpenTag" && open.name !== "JSXFragmentTag")
        ) {
          break;
        }
        const name =
          open.name === "JSXFragmentTag" ? null : tagName(open, source);
        if (open.name === "JSXOpenTag" && !name) return null;
        frames.push({ next: node.nextSibling, name, outer: closing });
        closing = {
          text: name === null ? "</>" : `</${name}>`,
          outer: closing,
        };
        node = open.nextSibling;
        continue;
      }
    } else if (node.name === "JSXText") {
      // 空白及遮蔽后的 JSX 注释不是可见子节点，不为空的未闭合容器制造预览。
      if (parsed.view.slice(node.from, node.to).trim()) {
        checkpoint = { end: node.to, closing };
      }
    } else if (node.name === "JSXEscape") {
      if (!valid(node)) break;
      checkpoint = { end: node.to, closing };
    } else if (node.name === "JSXCloseTag") {
      if (!valid(node)) break;
      const frame = frames.pop();
      if (!frame || tagName(node, source) !== frame.name) return null;
      closing = frame.outer;
      checkpoint = { end: node.to, closing };
      node = frame.next;
      continue;
    } else {
      // 在首个损坏子节点停止，不能跳过错误继续使用后续恢复节点。
      break;
    }
    node = node.nextSibling;
  }
  return checkpoint;
}

/** 根节点完整时保留真实分隔符及其后已完成的声明。 */
function finishReturn(
  parsed: ParsedSource,
  path: ReturnPath,
  checkpoint: Checkpoint,
): { end: number; suffix: string } {
  let end = checkpoint.end;
  let suffix = "";
  for (let closing = checkpoint.closing; closing; closing = closing.outer) {
    suffix += closing.text;
  }
  let complete = !checkpoint.closing && end === path.root.to;
  for (const parenthesis of path.parentheses) {
    if (complete && !parsed.broken.has(key(parenthesis))) {
      end = parenthesis.to;
    } else {
      suffix += ")";
      complete = false;
    }
  }
  if (path.block) {
    if (complete && path.statement) {
      end = path.statement.to;
      for (
        let node = path.statement.nextSibling;
        node;
        node = node.nextSibling
      ) {
        if (parsed.broken.has(key(node))) break;
        end = node.to;
        if (node.name === "}") return { end, suffix };
      }
    }
    // 换行同时结束末尾行注释；不合成表达式、回调、参数列表或业务语句。
    suffix += "\n}";
  } else if (complete && !parsed.broken.has(key(path.declaration))) {
    end = path.declaration.to;
  }
  return { end, suffix };
}

/**
 * 提取默认组件直接返回的 JSX（或裸 JSX 根）的追加式预览。
 * head 始终是 source[0] 开始的连续原文，只有返回的 source 包含合成闭合结构。
 *
 * 工作量受 64 KiB 配额限制：一次容错解析和一次最终完整解析，
 * 各至多为 JSX 注释兼容多解析一次；不逐字符试探，也不猜补表达式。
 */
export function extractStreamingPrefix(
  source: string,
): { source: string; head: string } | null {
  if (
    !source.trim() ||
    source.length > QUOTAS.MAX_SOURCE_BYTES ||
    byteLength(source) > QUOTAS.MAX_SOURCE_BYTES
  ) {
    return null;
  }
  try {
    const parsed = parseSource(source);
    if (moduleSyntaxError(parsed.tree)) return null;
    const path = returnPath(parsed.tree, source);
    if (!path || parsed.firstError < path.root.from) return null;
    if (parsed.firstError === Infinity) return { source, head: source };
    const checkpoint = jsxCheckpoint(parsed, path.root, source);
    if (!checkpoint) return null;
    const { end, suffix } = finishReturn(parsed, path, checkpoint);
    const head = source.slice(0, end);
    const candidate = head + suffix;
    // 错误恢复可能产生伪完整节点；合成结果仍须完整语法、模块边界和字节校验。
    if (validateIntelligentUISyntax(candidate)) return null;
    return { source: candidate, head };
  } catch {
    // 异常或不支持的恢复结果只能等待后续源码，不能直接执行。
    return null;
  }
}
