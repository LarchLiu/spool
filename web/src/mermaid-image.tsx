import { useEffect, useId, useRef } from "react";
import type { MermaidAction } from "./mermaid-diagram.js";
import { setupImageViewport, type ImageViewportAction } from "./image-viewport";
import { ImageZoomControls } from "./image-zoom-controls";

type Vector = {
  url: string;
  width: number;
  height: number;
  title?: string;
  description?: string;
};

/** Static SVG image with local pan/zoom; no Mermaid runtime in the viewer. */
export function MermaidImage({
  vector,
  expanded,
  t,
  onError,
}: {
  vector: Vector;
  expanded: boolean;
  t: (key: MermaidAction) => string;
  onError: () => void;
}) {
  const viewport = useRef<HTMLDivElement>(null);
  const descriptionID = useId();
  const image = useRef<HTMLImageElement>(null);
  const action = useRef<(name: ImageViewportAction) => void>(() => {});
  useEffect(() => {
    const host = viewport.current,
      picture = image.current;
    if (!expanded || !host || !picture) return;
    const viewer = setupImageViewport(
      host,
      picture,
      vector.width,
      vector.height,
    );
    action.current = viewer.zoom;
    return () => {
      action.current = () => {};
      viewer.dispose();
      picture.style.removeProperty("width");
      picture.style.removeProperty("height");
      picture.style.removeProperty("transform");
    };
  }, [vector, expanded]);
  return (
    <>
      <div
        ref={viewport}
        className="markdown-mermaid-viewport"
        data-expanded={expanded}
        tabIndex={expanded ? 0 : undefined}
        role={expanded ? "region" : undefined}
        aria-label={expanded ? vector.title || "Mermaid" : undefined}
      >
        <img
          ref={image}
          className="markdown-mermaid-image"
          src={vector.url}
          width={vector.width}
          height={vector.height}
          alt={vector.title || "Mermaid"}
          aria-describedby={vector.description ? descriptionID : undefined}
          draggable={false}
          onError={onError}
        />
        {vector.description && (
          <span id={descriptionID} hidden>
            {vector.description}
          </span>
        )}
      </div>
      {expanded && (
        <div className="mermaid-zoom-toolbar">
          <ImageZoomControls
            t={t}
            fitLabel={t("Fit diagram")}
            onAction={(name) => action.current(name)}
          />
        </div>
      )}
    </>
  );
}
