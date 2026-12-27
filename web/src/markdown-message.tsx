import {
  createContext,
  memo,
  useContext,
  useEffect,
  useId,
  useRef,
  useState,
  type ComponentPropsWithoutRef,
  type ReactNode,
} from "react";
import {
  Check,
  CircleAlert,
  CodeXml,
  Copy,
  Eye,
  Maximize2,
  MousePointerClick,
  Workflow,
} from "lucide-react";
import ReactMarkdown, {
  defaultUrlTransform,
  type Components,
  type ExtraProps,
} from "react-markdown";
import remarkGfm from "remark-gfm";
import { RenderBoundary } from "./render-boundary.js";
import { LocalFileContext } from "./local-file-context.js";
import { localFileTarget } from "./local-file-links.js";
import { WebPanelNavigationContext } from "./web-panel-navigation.js";
import { webLinkURL } from "./web-panel-url.js";
import { copyMessageText } from "./copy-text.js";
import { remarkCodexFileCitations } from "./codex-file-citations.js";
import { applyCodeHighlight, highlightCode } from "./code-highlight.js";
import { useCodeTheme } from "./appearance.js";
import {
  MermaidDiagram,
  MermaidPreview,
  type MermaidAction,
} from "./mermaid-diagram.js";
import {
  remarkIntelligentUI,
  type FenceCloseState,
} from "./intelligent-ui/remark-intelligent-ui.js";
import {
  DEFAULT_INTELLIGENT_UI_CONFIG,
  IntelligentUIContext,
  type IntelligentUIConfig,
} from "./intelligent-ui/context.js";
import { UIBlock } from "./intelligent-ui/UIBlock.js";

type CodeTranslator = (
  key:
    | "Plain text"
    | "Copy code"
    | "Code copied"
    | "Could not copy code"
    | "Interactive component · AI generated"
    | "Interactive component · Document"
    | MermaidAction,
) => string;
const defaultTranslator: CodeTranslator = (key) => key;
const MarkdownTranslator = createContext(defaultTranslator);
// 通过位置引用原始围栏，不把整段模型源码复制成 DOM data 属性。
const MarkdownRawSource = createContext("");

function MarkdownSource({
  children,
  text,
  language,
  sourceLabel,
}: {
  children: ReactNode;
  text: string;
  language: string;
  sourceLabel?: string;
}) {
  useCodeTheme();
  const pre = useRef<HTMLPreElement>(null);
  useEffect(() => {
    const element = pre.current?.querySelector("code");
    if (!element) return;
    const source = element.textContent ?? "";
    const controller = new AbortController();
    void highlightCode(source, language, controller.signal).then((tokens) => {
      if (!controller.signal.aborted)
        applyCodeHighlight(element, source, tokens);
    });
    return () => controller.abort();
  }, [text, language]);
  return (
    <pre
      ref={pre}
      className={sourceLabel ? "iui-source" : undefined}
      tabIndex={sourceLabel ? 0 : undefined}
      role={sourceLabel ? "region" : undefined}
      aria-label={sourceLabel}
    >
      {children}
    </pre>
  );
}

function MarkdownCodeBlock({
  children,
  node,
}: ComponentPropsWithoutRef<"pre"> & ExtraProps) {
  const t = useContext(MarkdownTranslator);
  const code = node?.children.find(
    (child) => child.type === "element" && child.tagName === "code",
  );
  const classes = code?.type === "element" ? code.properties.className : [];
  const languageClass = (Array.isArray(classes) ? classes : []).find((value) =>
    String(value).startsWith("language-"),
  );
  const language = languageClass ? String(languageClass).slice(9) : "";
  const mermaid = language.toLowerCase() === "mermaid";
  const uiConfig = useContext(IntelligentUIContext);
  const sourceLabelId = useId();
  const codeProps =
    code?.type === "element"
      ? (code.properties as Record<string, unknown>)
      : undefined;
  const rawUIIndex =
    codeProps?.["data-intelligent-ui-index"] ??
    codeProps?.["dataIntelligentUiIndex"];
  const rawUIClosed =
    codeProps?.["data-intelligent-ui-closed"] ??
    codeProps?.["dataIntelligentUiClosed"];
  const rawMarkdown = useContext(MarkdownRawSource);
  const rawStart =
    codeProps?.["data-intelligent-ui-start"] ??
    codeProps?.["dataIntelligentUiStart"];
  const rawEnd =
    codeProps?.["data-intelligent-ui-end"] ??
    codeProps?.["dataIntelligentUiEnd"];
  const start =
    typeof rawStart === "string" && /^\d+$/.test(rawStart)
      ? Number(rawStart)
      : -1;
  const end =
    typeof rawEnd === "string" && /^\d+$/.test(rawEnd) ? Number(rawEnd) : -1;
  const sourceIdentity =
    start >= 0 && end > start && end <= rawMarkdown.length
      ? rawMarkdown.slice(start, end)
      : undefined;
  const uiIndex =
    typeof rawUIIndex === "string" && /^\d+$/.test(rawUIIndex)
      ? Number(rawUIIndex)
      : null;
  const uiClosed: FenceCloseState =
    rawUIClosed === "newline" || rawUIClosed === "eof" ? rawUIClosed : "open";
  const uiFenceClosed =
    uiClosed === "newline" || (uiClosed === "eof" && uiConfig.allowEOFClose);
  const isIntelligentUI =
    language.toLowerCase() === "intelligent-ui" &&
    uiIndex !== null &&
    sourceIdentity !== undefined &&
    uiConfig.enabled &&
    Boolean(uiConfig.scopeId) &&
    (uiFenceClosed || Boolean(uiConfig.streaming));
  const [showSource, setShowSource] = useState(false);
  const [enlarged, setEnlarged] = useState(false);
  const enlargeButton = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (!mermaid && !isIntelligentUI) {
      setShowSource(false);
      setEnlarged(false);
    }
  }, [mermaid, isIntelligentUI]);
  const label = isIntelligentUI
    ? t(
        uiConfig.sourceKind === "doc"
          ? "Interactive component · Document"
          : "Interactive component · AI generated",
      )
    : !language || /^(?:text|txt|plaintext)$/i.test(language)
      ? t("Plain text")
      : language;
  // CommonMark appends one terminal newline, including to a partial streamed fence.
  const text = (
    code?.type === "element"
      ? code.children
          .map((child) => (child.type === "text" ? child.value : ""))
          .join("")
      : ""
  ).replace(/\n$/, "");
  const [feedback, setFeedback] = useState<{
    text: string;
    state: "copied" | "failed";
  } | null>(null);
  const request = useRef(0);
  useEffect(() => {
    setFeedback(null);
    return () => {
      request.current++;
    };
  }, [text]);
  useEffect(() => {
    if (!feedback) return;
    const timeout = setTimeout(() => setFeedback(null), 2000);
    return () => clearTimeout(timeout);
  }, [feedback]);
  const state = feedback?.text === text ? feedback.state : "idle";
  const copyLabel = t(
    state === "copied"
      ? "Code copied"
      : state === "failed"
        ? "Could not copy code"
        : "Copy code",
  );
  const Icon =
    state === "copied" ? Check : state === "failed" ? CircleAlert : Copy;
  return (
    <div
      className="markdown-code-block"
      data-content-kind={isIntelligentUI ? "intelligent-ui" : undefined}
    >
      <div
        className={`markdown-code-header${isIntelligentUI ? " iui-block-header" : ""}`}
      >
        {isIntelligentUI ? (
          <MousePointerClick size={14} aria-hidden="true" />
        ) : (
          <CodeXml size={14} aria-hidden="true" />
        )}
        <span
          id={isIntelligentUI ? sourceLabelId : undefined}
          className="markdown-code-language"
          title={label}
        >
          {label}
        </span>
        {isIntelligentUI && (
          <button
            type="button"
            className="markdown-code-copy"
            aria-label={t(showSource ? "Preview" : "Source")}
            title={t(showSource ? "Preview" : "Source")}
            aria-pressed={showSource}
            disabled={!text}
            onClick={() => setShowSource(!showSource)}
          >
            {showSource ? (
              <Eye size={13} aria-hidden="true" />
            ) : (
              <CodeXml size={13} aria-hidden="true" />
            )}
          </button>
        )}
        {mermaid && (
          <>
            <button
              type="button"
              className="markdown-code-copy"
              aria-label={t(showSource ? "Preview" : "Source")}
              title={t(showSource ? "Preview" : "Source")}
              aria-pressed={showSource}
              disabled={!text}
              onClick={() => setShowSource(!showSource)}
            >
              {showSource ? (
                <Workflow size={13} aria-hidden="true" />
              ) : (
                <CodeXml size={13} aria-hidden="true" />
              )}
            </button>
            <button
              type="button"
              className="markdown-code-copy"
              aria-label={t("Enlarge diagram")}
              ref={enlargeButton}
              title={t("Enlarge diagram")}
              disabled={!text}
              onClick={() => setEnlarged(true)}
            >
              <Maximize2 size={13} aria-hidden="true" />
            </button>
          </>
        )}
        <button
          type="button"
          className="markdown-code-copy"
          aria-label={copyLabel}
          title={copyLabel}
          disabled={!text}
          onClick={async () => {
            const current = ++request.current;
            try {
              await copyMessageText(text);
              if (request.current === current)
                setFeedback({ text, state: "copied" });
            } catch {
              if (request.current === current)
                setFeedback({ text, state: "failed" });
            }
          }}
        >
          <Icon size={13} aria-hidden="true" />
        </button>
        <span className="message-copy-status" role="status">
          {state !== "idle" ? copyLabel : ""}
        </span>
      </div>
      {mermaid && text ? (
        <MermaidDiagram source={text} showSource={showSource}>
          <MarkdownSource text={text} language={language}>
            {children}
          </MarkdownSource>
        </MermaidDiagram>
      ) : isIntelligentUI &&
        uiIndex !== null &&
        (text || uiConfig.streaming) ? (
        <UIBlock
          source={text}
          sourceIdentity={sourceIdentity}
          sourceLabelId={sourceLabelId}
          blockIndex={uiIndex}
          closedState={uiClosed}
          showSource={showSource}
        >
          <MarkdownSource
            text={text}
            language={language}
            sourceLabel={t("Source")}
          >
            {children}
          </MarkdownSource>
        </UIBlock>
      ) : (
        <MarkdownSource text={text} language={language}>
          {children}
        </MarkdownSource>
      )}
      {mermaid && enlarged && (
        <MermaidPreview
          source={text}
          t={t}
          onClose={() => {
            setEnlarged(false);
            enlargeButton.current?.focus();
          }}
        >
          <MarkdownSource text={text} language={language}>
            <code>{text}</code>
          </MarkdownSource>
        </MermaidPreview>
      )}
    </div>
  );
}

function MarkdownLink({
  href,
  title,
  children,
}: {
  href?: string;
  title?: string;
  children?: ReactNode;
}) {
  const { openFile, basePath } = useContext(LocalFileContext);
  const openWeb = useContext(WebPanelNavigationContext);
  const web = href ? webLinkURL(href) : null;
  const file = href ? localFileTarget(href, basePath) : null;
  if (file)
    return (
      <button
        type="button"
        className="local-file-link"
        title={href}
        disabled={!openFile}
        onClick={() => openFile?.(file)}
      >
        {children}
      </button>
    );
  return href ? (
    <a
      href={href}
      title={title}
      target={href.startsWith("#") || (openWeb && web) ? undefined : "_blank"}
      rel="noopener noreferrer"
      onClick={(event) => {
        if (
          !openWeb ||
          !web ||
          event.button !== 0 ||
          event.metaKey ||
          event.ctrlKey ||
          event.shiftKey ||
          event.altKey
        )
          return;
        event.preventDefault();
        openWeb(web);
      }}
    >
      {children}
    </a>
  ) : (
    <span>{children}</span>
  );
}

function messageURL(url: string) {
  if (localFileTarget(url)) return url;
  try {
    return defaultUrlTransform(decodeURIComponent(url))
      ? defaultUrlTransform(url)
      : "";
  } catch {
    return "";
  }
}

const plugins = [remarkGfm, remarkCodexFileCitations, remarkIntelligentUI];
// Pasted markup in user prompts is source text. Keep HTML blocks in paragraphs
// so their whitespace follows the same rules as other message text.
const literalHtml: ComponentPropsWithoutRef<
  typeof ReactMarkdown
>["remarkRehypeOptions"] = {
  handlers: {
    html(_state, node, parent) {
      const text = { type: "text" as const, value: node.value };
      return parent &&
        ["root", "blockquote", "listItem", "footnoteDefinition"].includes(
          parent.type,
        )
        ? { type: "element", tagName: "p", properties: {}, children: [text] }
        : text;
    },
  },
};
const components: Components = {
  a: MarkdownLink,
  pre: MarkdownCodeBlock,
  // Agent output must not silently load remote images or tracking pixels.
  img: ({ src, alt }) =>
    src ? (
      <MarkdownLink href={src}>{alt || src}</MarkdownLink>
    ) : (
      <span>{alt}</span>
    ),
  table: ({ children }) => (
    <div className="markdown-table">
      <table>{children}</table>
    </div>
  ),
};

function previewBlock({ children }: { children?: ReactNode }) {
  return <span>{children} </span>;
}

function previewHeading({ children }: { children?: ReactNode }) {
  return <strong>{children} </strong>;
}

// Summaries live inside buttons: keep Markdown emphasis without block layout
// or nested interactive elements. Parse the full source before CSS clips it.
const previewComponents: Components = {
  p: previewBlock,
  h1: previewHeading,
  h2: previewHeading,
  h3: previewHeading,
  h4: previewHeading,
  h5: previewHeading,
  h6: previewHeading,
  blockquote: previewBlock,
  ul: previewBlock,
  ol: previewBlock,
  li: previewBlock,
  pre: previewBlock,
  table: previewBlock,
  thead: previewBlock,
  tbody: previewBlock,
  tr: previewBlock,
  th: previewBlock,
  td: previewBlock,
  br: () => <span> </span>,
  hr: () => <span> </span>,
  input: () => null,
  a: ({ children }) => <span>{children}</span>,
  img: ({ alt }) => <span>{alt}</span>,
};

export const MarkdownPreview = memo(function MarkdownPreview({
  children,
}: {
  children: string;
}) {
  return (
    <span className="markdown markdown-preview">
      <RenderBoundary fallback={children}>
        <ReactMarkdown
          remarkPlugins={plugins}
          components={previewComponents}
          skipHtml
        >
          {children}
        </ReactMarkdown>
      </RenderBoundary>
    </span>
  );
});

export const MarkdownMessage = memo(function MarkdownMessage({
  children,
  t = defaultTranslator,
  components: overrides,
  preserveRawHtml = false,
  intelligentUI,
}: {
  children: string;
  t?: CodeTranslator;
  components?: Components;
  preserveRawHtml?: boolean;
  intelligentUI?: IntelligentUIConfig;
}) {
  const markdown = (
    <MarkdownTranslator.Provider value={t}>
      <MarkdownRawSource.Provider value={children}>
        <ReactMarkdown
          remarkPlugins={plugins}
          remarkRehypeOptions={preserveRawHtml ? literalHtml : undefined}
          components={overrides ? { ...components, ...overrides } : components}
          urlTransform={messageURL}
          skipHtml
        >
          {children}
        </ReactMarkdown>
      </MarkdownRawSource.Provider>
    </MarkdownTranslator.Provider>
  );
  return (
    <div className="markdown">
      <RenderBoundary
        fallback={<pre className="markdown-fallback">{children}</pre>}
      >
        <IntelligentUIContext.Provider
          value={intelligentUI ?? DEFAULT_INTELLIGENT_UI_CONFIG}
        >
          {markdown}
        </IntelligentUIContext.Provider>
      </RenderBoundary>
    </div>
  );
});
