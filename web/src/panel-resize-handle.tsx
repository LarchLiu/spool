import { useRef } from "react";
import type { Translator } from "./i18n";
import {
  defaultPanelLayout,
  panelLimits,
  minimumChatWidth,
  type PanelSide,
} from "./panel-layout";

export function PanelResizeHandle({
  side,
  width,
  minWidth = panelLimits[side].min,
  maxWidth,
  defaultWidth = defaultPanelLayout[`${side}Width`],
  onResize,
  t,
}: {
  side: PanelSide;
  width: number;
  minWidth?: number;
  maxWidth?: number;
  defaultWidth?: number;
  onResize: (width: number) => void;
  t: Translator;
}) {
  const start = useRef({ x: 0, width, moved: false });
  const maximum = Math.max(
    minWidth,
    maxWidth ??
      (side === "left"
        ? panelLimits.left.max
        : Math.max(
            panelLimits.right.min,
            (globalThis.innerWidth || 1280) - minimumChatWidth(),
          )),
  );
  const resize = (value: number) =>
    onResize(
      Math.max(
        minWidth,
        Math.min(maximum, Number.isFinite(value) ? value : defaultWidth),
      ),
    );
  const label = t(
    side === "left" ? "Resize left sidebar" : "Resize right sidebar",
  );
  return (
    <div
      className={`panel-resize-handle ${side}`}
      role="separator"
      aria-orientation="vertical"
      aria-label={label}
      aria-valuemin={minWidth}
      aria-valuemax={maximum}
      aria-valuenow={Math.round(width)}
      tabIndex={0}
      title={label}
      onPointerDown={(event) => {
        if (event.button !== 0) return;
        event.preventDefault();
        start.current = {
          x: event.clientX,
          width:
            event.currentTarget.parentElement?.getBoundingClientRect().width ||
            width,
          moved: false,
        };
        event.currentTarget.setPointerCapture(event.pointerId);
        event.currentTarget.classList.add("resizing");
      }}
      onPointerMove={(event) => {
        if (
          event.currentTarget.hasPointerCapture(event.pointerId) &&
          (event.clientX !== start.current.x || start.current.moved)
        ) {
          start.current.moved = true;
          resize(
            start.current.width +
              (event.clientX - start.current.x) * (side === "left" ? 1 : -1),
          );
        }
      }}
      onPointerUp={(event) => {
        if (event.currentTarget.hasPointerCapture(event.pointerId))
          event.currentTarget.releasePointerCapture(event.pointerId);
        event.currentTarget.classList.remove("resizing");
      }}
      onPointerCancel={(event) =>
        event.currentTarget.classList.remove("resizing")
      }
      onLostPointerCapture={(event) =>
        event.currentTarget.classList.remove("resizing")
      }
      onDoubleClick={() => resize(defaultWidth)}
      onKeyDown={(event) => {
        if (event.key === "ArrowLeft" || event.key === "ArrowRight") {
          event.preventDefault();
          resize(
            width +
              (event.key === "ArrowRight" ? 10 : -10) *
                (side === "left" ? 1 : -1),
          );
        } else if (event.key === "Home" || event.key === "End") {
          event.preventDefault();
          resize(event.key === "Home" ? minWidth : maximum);
        }
      }}
    />
  );
}
