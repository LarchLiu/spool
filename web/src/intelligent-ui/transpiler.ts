import { transform } from "sucrase";
// @ts-ignore Sucrase 的浏览器 ESM 内部入口未关联声明，下面复用同包对应类型。
import { parse as parseSucrase } from "sucrase/dist/esm/parser/index.js";
// @ts-ignore 同上，枚举声明位于 dist/types 而非 ESM 入口旁。
import { TokenType } from "sucrase/dist/esm/parser/tokenizer/types.js";
import { ALLOWED_COMPONENTS, QUOTAS, byteLength } from "./protocol.js";
import { validateIntelligentUISyntax } from "./stream-prefix.js";

const parse: typeof import("sucrase/dist/types/parser/index.js").parse =
  parseSucrase;
const tt: typeof import("sucrase/dist/types/parser/tokenizer/types.js").TokenType =
  TokenType;

export type TranspileResult =
  | { ok: true; code: string; error?: undefined }
  | { ok: false; code?: undefined; error: string };

export const RUNTIME_PARAM_NAMES = [
  "__h",
  "__Fragment",
  "useValue",
  ...ALLOWED_COMPONENTS,
] as const;

/** 在 Worker 中将单个 TSX 块转成仅供 QuickJS 执行的工厂函数。 */
export function transpileIntelligentUI(source: string): TranspileResult {
  const trimmed = source.trim();
  if (!trimmed) {
    return { ok: false, error: "Empty intelligent-ui block" };
  }
  if (byteLength(source) > QUOTAS.MAX_SOURCE_BYTES) {
    return {
      ok: false,
      error: `Source exceeds limit (${QUOTAS.MAX_SOURCE_BYTES} bytes)`,
    };
  }

  try {
    // 先检查原始 TSX，避免类型专用 import/export 被转译器擦除后漏检。
    const { tokens } = parse(trimmed, true, true, false);
    if (tokens[0].type === tt.eof) {
      return { ok: false, error: "Empty intelligent-ui block" };
    }
    let exportIndex = -1;
    for (let i = 0; i < tokens.length; i++) {
      const token = tokens[i];
      const next = tokens[i + 1];
      const previous = tokens[i - 1];
      if (token.type === tt._import) {
        return {
          ok: false,
          error:
            next?.type === tt.parenL
              ? "dynamic import() is not allowed in intelligent-ui blocks"
              : "import statements are not allowed in intelligent-ui blocks",
        };
      }
      // Sucrase 将 import.meta 的 import 改记为 name；普通成员和私有成员同名合法。
      if (
        token.type === tt.name &&
        trimmed.slice(token.start, token.end) === "import" &&
        next?.type === tt.dot &&
        previous?.type !== tt.dot &&
        previous?.type !== tt.questionDot &&
        previous?.type !== tt.hash
      ) {
        return {
          ok: false,
          error: "import.meta is not allowed in intelligent-ui blocks",
        };
      }
      if (token.type === tt._export) {
        if (
          token.scopeDepth !== 0 ||
          next?.type !== tt._default ||
          token.isType
        ) {
          return {
            ok: false,
            error: "only export default is allowed in intelligent-ui blocks",
          };
        }
        if (exportIndex !== -1) {
          return {
            ok: false,
            error:
              "Multiple export default declarations are not allowed in intelligent-ui blocks",
          };
        }
        exportIndex = i;
      }
    }

    const syntaxError = validateIntelligentUISyntax(source);
    if (syntaxError) return { ok: false, error: syntaxError };

    let input: string;
    if (tokens[0].type === tt.jsxTagStart) {
      input = `var __defaultExport = function () { return (\n${trimmed}\n); };`;
    } else {
      if (exportIndex === -1) {
        return {
          ok: false,
          error:
            "Block must contain `export default function ...` or a JSX root expression",
        };
      }
      const start = tokens[exportIndex].start;
      const end = tokens[exportIndex + 1].end;
      let declarationIndex = exportIndex + 2;
      const declaration = tokens[declarationIndex];
      if (trimmed.slice(declaration.start, declaration.end) === "async") {
        declarationIndex++;
      }
      const declarationType = tokens[declarationIndex].type;
      const name =
        tokens[
          declarationIndex +
            (tokens[declarationIndex + 1]?.type === tt.star ? 2 : 1)
        ];
      if (
        (declarationType === tt._function || declarationType === tt._class) &&
        name?.type === tt.name
      ) {
        // 保留具名声明的外层绑定，供同块辅助函数和声明前的引用使用。
        input =
          trimmed.slice(0, start) +
          trimmed.slice(end) +
          `\nvar __defaultExport = ${trimmed.slice(name.start, name.end)};`;
      } else {
        input =
          trimmed.slice(0, start) +
          "var __defaultExport = " +
          trimmed.slice(end);
      }
    }

    const transformed = transform(input, {
      transforms: ["jsx", "typescript"],
      jsxRuntime: "classic",
      jsxPragma: "__h",
      jsxFragmentPragma: "__Fragment",
      production: true,
      disableESTransforms: true,
      keepUnusedImports: true,
    }).code;
    const params = RUNTIME_PARAM_NAMES.join(", ");
    const wrapped = `(function (${params}) {\n"use strict";\n${transformed}\nreturn typeof __defaultExport === "function" ? __defaultExport : function () { return __defaultExport; };\n})`;
    return { ok: true, code: wrapped };
  } catch (err) {
    return {
      ok: false,
      error: err instanceof Error ? err.message : "JSX transpile error",
    };
  }
}
