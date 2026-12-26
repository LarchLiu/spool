import { useLayoutEffect, useMemo, useRef, useState } from "react";
import { protectTypographyScroll } from "./typography-layout";
import type { Translator } from "./i18n";
import type { Locale } from "./preferences";
import type { ProjectFile } from "./types";
import { LocalFileContext } from "./local-file-context";
import { projectFileURL, type LocalFileTarget } from "./local-file-links";
import { MarkdownMessage } from "./markdown-message";
import { FileSource, sourceScrollAnchors } from "./file-source";
import { filePreviewKind, HtmlFilePreview } from "./file-preview";
import { api } from "./api";
import { apiPath } from "./app-path";
import { OfficePreview, type OfficeDocument } from "./office-preview";
import { imageSource } from "./image-resource";
import { ResourceImage } from "./resource-image";
import { createInstanceId, getIntelligentUIRuntimeHost } from "./intelligent-ui/runtime-host";

type Props = {
  file: ProjectFile;
  serverIdentity: string;
  accountID: string;
  project: string;
  chatID?: string;
  workspacePath?: string;
  target: LocalFileTarget;
  active: boolean;
  locale: Locale;
  t: Translator;
  theme: "light" | "dark";
  onOpen: (target: LocalFileTarget) => void;
};
const readOffice = (path: string, signal: AbortSignal) => api<OfficeDocument>(apiPath(path), undefined, signal);

/** 只读文件内容组件，供生产侧栏与浏览器契约测试共用。 */
export function FileContent(props: Props) {
  const { file, serverIdentity, accountID, project, chatID, workspacePath } = props;
  // 比较完整正文，不用短哈希或刷新请求编号；源码不进入运行时 scope 或 DOM 属性。
  const identity = useMemo(() => JSON.stringify([
    serverIdentity, accountID, project, chatID, workspacePath,
    file.path, file.kind, file.name, file.media_type, file.content, file.truncated,
  ]), [serverIdentity, accountID, project, chatID, workspacePath, file.path,
    file.kind, file.name, file.media_type, file.content, file.truncated]);
  return <FileContentView key={identity} {...props} />;
}

function FileContentView({
  file, project, chatID, workspacePath, target, active, locale, t, theme, onOpen,
}: Props) {
  const [renderPreview, setRenderPreview] = useState(false);
  const scroll = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const element = scroll.current;
    if (!active || file.kind !== "text" || !element) return;
    const markdown = element.querySelector<HTMLElement>(":scope > .markdown");
    if (markdown) markdown.dataset.anchorId = file.path;
    // HTML/PDF/Office 原文保持自己的规则，不登记为宿主排版参与者。
    if (renderPreview && !markdown) return;
    return protectTypographyScroll(element, () => false, () => active,
      renderPreview ? undefined : sourceScrollAnchors(element));
  }, [active, file.kind, file.path, renderPreview]);
  const [scopeId] = useState(() => JSON.stringify(["file-preview", createInstanceId()]));
  const previewKind = filePreviewKind(file);
  const markdown = previewKind === "markdown";
  const interactive = markdown && active && !file.truncated;
  const office = previewKind === "word" || previewKind === "spreadsheet";
  const context = useMemo(
    () => ({ openFile: onOpen, basePath: file.path }),
    [onOpen, file.path],
  );
  const uiConfig = useMemo(
    () =>
      interactive
        ? {
            enabled: true,
            scopeId,
            allowEOFClose: true,
            locale,
            sourceKind: "doc" as const,
          }
        : undefined,
    [interactive, scopeId, locale],
  );
  useLayoutEffect(() => {
    if (!interactive) return;
    const host = getIntelligentUIRuntimeHost();
    // Source/Preview 切换保留本地值；离开文档或隐藏界面时仅撤销所属队列与快照。
    return () => host.disposeScope(scopeId);
  }, [interactive, scopeId]);
  return (
    <LocalFileContext.Provider value={context}>
      {(markdown || previewKind === "html") && (
        <div className="file-preview-mode">
          <button aria-pressed={!renderPreview} onClick={() => setRenderPreview(false)}>
            {t("Source")}
          </button>
          <button aria-pressed={renderPreview} onClick={() => setRenderPreview(true)}>
            {t("Preview")}
          </button>
        </div>
      )}
      <div ref={scroll} className={`file-preview-scroll${office ? " office-preview-container" : ""}`}>
        {office && <OfficePreview key={file.path} path={projectFileURL(project, file.path, undefined, chatID, workspacePath)} read={readOffice} t={t} />}
        {previewKind === "pdf" && (
          <iframe
            className="file-pdf-preview"
            allow="microphone 'none'"
            src={projectFileURL(project, file.path, "preview", chatID, workspacePath)}
            title={t("Preview {name}", { name: file.name })}
            referrerPolicy="no-referrer"
          />
        )}
        {file.kind === "text" && previewKind !== "pdf" &&
          (renderPreview && previewKind === "html" ? (
            <HtmlFilePreview contents={file.content || ""} title={t("Preview {name}", { name: file.name })} />
          ) : renderPreview && markdown ? (
            <MarkdownMessage t={t} intelligentUI={uiConfig}>{file.content || ""}</MarkdownMessage>
          ) : (
            <FileSource path={file.path} contents={file.content || ""} line={target.line} theme={theme} />
          ))}
        {file.kind === "image" && (
          <ResourceImage
            key={file.path}
            className="project-file-image"
            url={(file.preview_url && imageSource(file.preview_url, chatID)) || projectFileURL(project, file.path, "image", chatID, workspacePath)}
            name={file.name}
            t={t}
          />
        )}
        {file.kind === "binary" && previewKind !== "pdf" && !office && (
          <p className="file-panel-empty">
            {t("This file has no text preview. Download it to open locally.")}
          </p>
        )}
      </div>
      {file.truncated && file.kind === "text" && (
        <p className="file-panel-notice">
          {t("Preview truncated. Download the full file to see all content.")}
        </p>
      )}
    </LocalFileContext.Provider>
  );
}
