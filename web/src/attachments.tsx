import {
  useContext,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { Download, FileCode2, FileText, X } from "lucide-react";
import type { Attachment } from "./types";
import type { Translator } from "./i18n";
import { attachmentDownloadURL, attachmentURL } from "./attachment-selection.js";
import { LocalFileContext } from "./local-file-context.js";
import { imageResource } from "./image-resource";
import { ResourceImage } from "./resource-image";
import { setupImageViewport, type ImageViewportAction } from "./image-viewport";
import { ImageZoomControls } from "./image-zoom-controls";
import { useImagePreviewBackdrop } from "./image-preview-backdrop";

export function AttachmentCards({
  files,
  chatID = "",
  t,
  onRemove,
  onPreview,
}: {
  files: Attachment[];
  chatID?: string;
  t: Translator;
  onRemove?: (id: string) => void;
  onPreview: (file: Attachment, url: string) => void;
}) {
  const { openFile } = useContext(LocalFileContext);
  return (
    <div className="attachment-cards" aria-label={t("Attachments")}>
      {files.map((file) => {
        const image = file.media_type.startsWith("image/");
        const url = attachmentURL(chatID, file);
        const resource = image ? imageResource(file.name, url, undefined, chatID || undefined) : undefined;
        const downloadURL = attachmentDownloadURL(chatID, file);
        const code = /\.(json|go|rs|ts|tsx|js|py|yaml|yml|toml)$/i.test(
          file.name,
        );
        const contents = (
          <>
            {image ? (
              resource ? (
                <ResourceImage
                  key={resource.url}
                  url={resource.url}
                  name={file.name}
                  t={t}
                  compact
                />
              ) : (
                <span className="image-load-error">
                  {t("Image unavailable: {name}", { name: file.name })}
                </span>
              )
            ) : (
              <>
                <div
                  className={file.excerpt ? "file-excerpt" : "file-placeholder"}
                >
                  {file.excerpt ? (
                    <pre>{file.excerpt}</pre>
                  ) : (
                    <FileText size={28} />
                  )}
                </div>
                <span className="attachment-name">
                  {code ? <FileCode2 size={14} /> : <FileText size={14} />}
                  <span>{file.name}</span>
                </span>
              </>
            )}
          </>
        );
        return (
          <div
            className={image ? "attachment-card image-card" : "attachment-card"}
            key={file.id}
          >
            {image ? (
              <button
                type="button"
                className="attachment-open"
                disabled={!resource}
                onClick={() => onPreview(file, url)}
                aria-label={t("Preview {name}", { name: file.name })}
              >
                {contents}
              </button>
            ) : onRemove ? (
              <div className="attachment-open" title={file.name}>
                {contents}
              </div>
            ) : file.file_path && openFile ? (
              <button
                type="button"
                className="attachment-open"
                onClick={() => openFile({ path: file.file_path! })}
                aria-label={t("Preview {name}", { name: file.name })}
              >
                {contents}
              </button>
            ) : (
              <a
                className="attachment-open"
                href={downloadURL || undefined}
                download={file.name}
                title={t("Download {name}", { name: file.name })}
              >
                {contents}
              </a>
            )}
            {onRemove && (
              <button
                type="button"
                className="attachment-remove"
                aria-label={t("Remove {name}", { name: file.name })}
                onClick={() => onRemove(file.id)}
              >
                <X size={12} />
              </button>
            )}
          </div>
        );
      })}
    </div>
  );
}

export function ImagePreview({
  file,
  url,
  chatID,
  t,
  onClose,
}: {
  file: Attachment;
  url: string;
  chatID?: string;
  t: Translator;
  onClose: () => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const viewport = useRef<HTMLDivElement>(null);
  const action = useRef<(name: ImageViewportAction) => void>(() => {});
  const backdrop = useImagePreviewBackdrop(onClose);
  const [mounted, setMounted] = useState<HTMLImageElement | null>(null);
  const [loaded, setLoaded] = useState<{
    url: string;
    picture: HTMLImageElement;
  } | null>(null);
  const downloadURL = file.download_url && chatID
    ? attachmentDownloadURL(chatID, { ...file, preview_url: url })
    : file.download_url;
  const resource = imageResource(file.name, url, downloadURL, chatID);
  const picture =
    loaded?.url === resource?.url && loaded?.picture === mounted
      ? mounted
      : null;
  useEffect(() => {
    const current = dialog.current;
    current?.showModal();
    return () => current?.close();
  }, []);
  useLayoutEffect(() => {
    const host = viewport.current;
    if (!host || !picture || !picture.naturalWidth || !picture.naturalHeight)
      return;
    const viewer = setupImageViewport(
      host,
      picture,
      picture.naturalWidth,
      picture.naturalHeight,
      1,
    );
    action.current = viewer.zoom;
    return () => {
      action.current = () => {};
      viewer.dispose();
    };
  }, [picture]);
  return (
    <dialog
      className="image-preview"
      ref={dialog}
      aria-label={t("Preview {name}", { name: file.name })}
      onCancel={(event) => {
        event.preventDefault();
        onClose();
      }}
      {...backdrop}
    >
      <div className="image-preview-toolbar">
        <span>{file.name}</span>
        <ImageZoomControls
          t={t}
          fitLabel={t("Fit image")}
          disabled={!picture}
          onAction={(name) => action.current(name)}
        />
        <a
          className="icon"
          href={resource?.downloadURL}
          download={file.name}
          aria-label={t("Download {name}", { name: file.name })}
        >
          <Download size={18} />
        </a>
        <button
          autoFocus
          type="button"
          className="icon"
          onClick={onClose}
          aria-label={t("Close preview")}
        >
          <X size={20} />
        </button>
      </div>
      <div
        ref={viewport}
        className="image-preview-viewport"
        tabIndex={0}
        role="region"
        aria-label={t("Preview {name}", { name: file.name })}
      >
        {resource ? (
          <ResourceImage
            key={resource.url}
            url={resource.url}
            name={resource.name}
            t={t}
            draggable={false}
            imageRef={setMounted}
            onLoad={(picture) => setLoaded({ url: resource.url, picture })}
            onFailure={() => setLoaded(null)}
          />
        ) : (
          <span className="image-load-error" role="status">
            {t("This file cannot be previewed as an image")}
          </span>
        )}
      </div>
    </dialog>
  );
}
