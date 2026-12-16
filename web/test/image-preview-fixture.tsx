import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import { ImagePreview } from "../src/attachments";
import { MermaidImage } from "../src/mermaid-image";
import { useImagePreviewBackdrop } from "../src/image-preview-backdrop";
import { translator } from "../src/i18n";
import type { Attachment } from "../src/types";

const t = translator("en");
function raster(width: number, height: number) {
  const canvas = document.createElement("canvas");
  canvas.width = width;
  canvas.height = height;
  const context = canvas.getContext("2d")!;
  context.fillStyle = "#ea580c";
  context.fillRect(0, 0, width / 2, height);
  context.fillStyle = "#2563eb";
  context.fillRect(width / 2, 0, width / 2, height);
  return canvas.toDataURL("image/png");
}
// 直接使用已渲染的矢量数据，专注验证生产图片组件，而非重复测试 Mermaid 编译器。
const vector = {
  width: 400,
  height: 200,
  url: `data:image/svg+xml;charset=utf-8,${encodeURIComponent('<svg xmlns="http://www.w3.org/2000/svg" width="400" height="200"><rect x="20" y="20" width="360" height="160" fill="#2563eb"/></svg>')}`,
};
function DiagramFixture({ onClose }: { onClose: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const backdrop = useImagePreviewBackdrop(onClose);
  useLayoutEffect(() => {
    const current = dialog.current;
    current?.showModal();
    return () => current?.close();
  }, []);
  return (
    <dialog
      className="mermaid-preview"
      ref={dialog}
      onCancel={(event) => {
        event.preventDefault();
        onClose();
      }}
      {...backdrop}
    >
      <div className="image-preview-toolbar">
        <span>Mermaid</span>
        <button onClick={onClose}>Close diagram</button>
      </div>
      <div className="markdown-mermaid" data-ready="true">
        <MermaidImage
          vector={vector}
          expanded
          t={t}
          onError={() => {
            throw new Error("SVG could not load");
          }}
        />
      </div>
    </dialog>
  );
}
function Fixture() {
  const images = useMemo(
    () => ({ large: raster(1600, 1200), small: raster(8, 6) }),
    [],
  );
  const [preview, setPreview] = useState<{
    file: Attachment;
    url: string;
  } | null>(null);
  const [diagram, setDiagram] = useState(false);
  const open = (name: string, url: string) =>
    setPreview({
      file: { id: name, name, media_type: "image/png", size: 1 },
      url,
    });
  useEffect(() => {
    const replace = (event: Event) => {
      const detail = (event as CustomEvent<{ name: string; url: string }>)
        .detail;
      if (detail) open(detail.name, detail.url);
      else open("small.png", images.small);
    };
    window.addEventListener("preview:replace", replace);
    return () => window.removeEventListener("preview:replace", replace);
  }, [images]);
  return (
    <>
      <button onClick={() => open("large.png", images.large)}>
        Open image
      </button>
      <button onClick={() => open("small.png", images.small)}>
        Open small image
      </button>
      <button
        onClick={() =>
          open("retry.png", "/api/chats/test/attachments?id=retry")
        }
      >
        Open retry image
      </button>
      <button
        onClick={() =>
          open("animation.gif", "/api/chats/test/attachments?id=animation")
        }
      >
        Open animation
      </button>
      <button onClick={() => setDiagram(true)}>Open diagram</button>
      {preview && (
        <ImagePreview {...preview} t={t} onClose={() => setPreview(null)} />
      )}
      {diagram && <DiagramFixture onClose={() => setDiagram(false)} />}
    </>
  );
}
createRoot(document.getElementById("root")!).render(<Fixture />);
