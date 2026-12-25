import { createContext } from "react";
import type { Locale } from "../preferences.js";

export type IntelligentUIConfig = {
  /** 仅由显式启用的入口开启：模型答案、Wiki 阅读态或 Markdown 文件预览。 */
  enabled: boolean;
  /** Shared state isolation scope (e.g. JSON.stringify(["chat", chatId, turnId]) or Wiki doc+rev). */
  scopeId: string;
  /** Allow closing fence at EOF (true for completed turns & Wiki; false while streaming). */
  allowEOFClose: boolean;
  /** Active UI locale passed down to charts and status labels. */
  locale: Locale;
  /** 所属助手回合仍在流式生成时为 true。 */
  streaming?: boolean;
  /** 宿主 chrome 展示的来源，guest 代码不可覆盖。 */
  sourceKind?: "ai" | "doc";
  /** 同一 scopeId 含多条消息时，用前缀保持块标识唯一。 */
  blockIdPrefix?: string;
};

export const DEFAULT_INTELLIGENT_UI_CONFIG: IntelligentUIConfig = {
  enabled: false,
  scopeId: "",
  allowEOFClose: false,
  locale: "en",
  streaming: false,
  sourceKind: "ai",
  blockIdPrefix: "",
};

export const IntelligentUIContext = createContext<IntelligentUIConfig>(
  DEFAULT_INTELLIGENT_UI_CONFIG,
);
