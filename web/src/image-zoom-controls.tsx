import { Minus, Plus, Scan } from "lucide-react";
import type { ImageViewportAction } from "./image-viewport";

export function ImageZoomControls({
  t,
  fitLabel,
  disabled = false,
  onAction,
}: {
  t: (key: "Zoom out" | "Zoom in") => string;
  fitLabel: string;
  disabled?: boolean;
  onAction: (action: ImageViewportAction) => void;
}) {
  return (
    <>
      <button
        type="button"
        className="icon"
        disabled={disabled}
        aria-label={t("Zoom out")}
        title={t("Zoom out")}
        onClick={() => onAction("out")}
      >
        <Minus size={18} />
      </button>
      <button
        type="button"
        className="icon"
        disabled={disabled}
        aria-label={fitLabel}
        title={fitLabel}
        onClick={() => onAction("fit")}
      >
        <Scan size={18} />
      </button>
      <button
        type="button"
        className="icon"
        disabled={disabled}
        aria-label={t("Zoom in")}
        title={t("Zoom in")}
        onClick={() => onAction("in")}
      >
        <Plus size={18} />
      </button>
    </>
  );
}
