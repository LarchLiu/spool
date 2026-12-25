// 仅验证包使用：直接复用生产 TSX 前缀、转译及树校验，不引入第二套语法规则。
import { extractStreamingPrefix } from "../../web/src/intelligent-ui/stream-prefix";
import { transpileIntelligentUI } from "../../web/src/intelligent-ui/transpiler";
import {
  validateTree,
  sanitizeJsonValue,
} from "../../web/src/intelligent-ui/protocol";

Object.assign(globalThis, {
  iuiCompile(source: string, pending: boolean) {
    const prefix = pending ? extractStreamingPrefix(source) : { source };
    if (!prefix) return JSON.stringify({ pending: true });
    const result = transpileIntelligentUI(prefix.source);
    if (!result.ok) throw new Error(result.error);
    return JSON.stringify({ code: result.code, completed: !pending });
  },
  iuiValidate(tree: unknown, values: unknown) {
    const result = validateTree(tree);
    if (!result.ok) throw new Error(result.error);
    const clean = sanitizeJsonValue(values, 256 * 1024);
    if (!clean.ok) throw new Error(clean.error);
    return JSON.stringify({ tree: result.tree, values: clean.value });
  },
});
