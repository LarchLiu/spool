import { useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import type { ReactNode, RefObject } from "react";
import { createPortal } from "react-dom";
import {
  layoutRevision,
  typographyRevision,
  presentationLayoutPending,
  subscribeTypographyMeasurements,
} from "./typography-layout";

/** Shared sidebar and project-file menu surface, focus and dismissal behavior. */
export function ActionMenu({
  id,
  label,
  anchor,
  point,
  onClose,
  children,
}: {
  id?: string;
  label: string;
  anchor: RefObject<HTMLElement | null>;
  point?: { left?: number; top?: number };
  onClose: (restoreFocus?: boolean) => void;
  children: ReactNode;
}) {
  const generatedID = useId();
  const close = useRef(onClose);
  close.current = onClose;
  const menu = useRef<HTMLDivElement>(null);
  const [position, setPosition] = useState<{ left: number; top: number }>();
  useLayoutEffect(() => {
    const panel = menu.current;
    if (!panel) return;
    const update = () => {
      const origin = anchor.current?.getBoundingClientRect();
      const bounds = panel.getBoundingClientRect();
      const next = {
        left: Math.max(
          8,
          Math.min(
            point?.left ?? origin?.left ?? 8,
            innerWidth - bounds.width - 8,
          ),
        ),
        top: Math.max(
          8,
          Math.min(
            point?.top ?? (origin ? origin.bottom + 6 : 8),
            innerHeight - bounds.height - 8,
          ),
        ),
      };
      setPosition((current) =>
        current?.left === next.left && current.top === next.top
          ? current
          : next,
      );
    };
    update();
    const observer = new ResizeObserver(update);
    observer.observe(panel);
    if (anchor.current) observer.observe(anchor.current);
    const stop = subscribeTypographyMeasurements(update);
    return () => {
      observer.disconnect();
      stop();
    };
  }, [anchor, point]);
  const initiallyFocused = useRef(false);
  useLayoutEffect(() => {
    if (!position || initiallyFocused.current) return;
    initiallyFocused.current = true;
    const first = menu.current?.querySelector<HTMLButtonElement>(
      "button:not(:disabled)",
    );
    (first ?? menu.current)?.focus({ preventScroll: true });
  }, [position]);
  useEffect(() => {
    const escape = (event: KeyboardEvent) => {
      if (event.isComposing || event.key !== "Escape") return;
      event.preventDefault();
      event.stopPropagation();
      close.current(true);
    };
    const dismiss = () => close.current();
    const revision = () => `${typographyRevision()}:${layoutRevision()}`;
    let interacted = "";
    const input = () => {
      interacted = revision();
    };
    const scroll = (event: Event) => {
      if (event.target instanceof Node && menu.current?.contains(event.target))
        return;
      if (!presentationLayoutPending() || interacted === revision()) dismiss();
    };
    document.addEventListener("wheel", input, { passive: true, capture: true });
    document.addEventListener("touchmove", input, {
      passive: true,
      capture: true,
    });
    document.addEventListener("pointerdown", input, true);
    document.addEventListener("keydown", input, true);
    document.addEventListener("keydown", escape, true);
    window.addEventListener("resize", dismiss);
    document.addEventListener("scroll", scroll, true);
    return () => {
      document.removeEventListener("wheel", input, true);
      document.removeEventListener("touchmove", input, true);
      document.removeEventListener("pointerdown", input, true);
      document.removeEventListener("keydown", input, true);
      document.removeEventListener("keydown", escape, true);
      window.removeEventListener("resize", dismiss);
      document.removeEventListener("scroll", scroll, true);
    };
  }, []);
  return createPortal(
    <>
      <div
        className="chat-menu-backdrop"
        aria-hidden="true"
        onPointerDown={(event) => {
          event.preventDefault();
          event.stopPropagation();
        }}
        onClick={(event) => {
          event.preventDefault();
          event.stopPropagation();
          onClose();
        }}
        onTouchEnd={(event) => {
          // WebKit can suppress click after a canceled pointerdown.
          // Cancel the compatibility click before removing its target.
          event.preventDefault();
          event.stopPropagation();
          onClose();
        }}
        onContextMenu={(event) => {
          event.preventDefault();
          event.stopPropagation();
          onClose();
        }}
      />
      <div
        id={id ?? generatedID}
        ref={menu}
        className="chat-title-menu"
        role="menu"
        tabIndex={-1}
        aria-label={label}
        style={{ ...position, visibility: position ? "visible" : "hidden" }}
        onBlur={(event) => {
          // WebKit can blur a button before its click opens a dialog.
          if (
            event.relatedTarget &&
            !event.currentTarget.contains(event.relatedTarget as Node)
          )
            onClose();
        }}
        onKeyDown={(event) => {
          if (event.key === "Tab") {
            onClose(true);
            return;
          }
          if (!["ArrowDown", "ArrowUp", "Home", "End"].includes(event.key))
            return;
          event.preventDefault();
          const items = Array.from(
            menu.current?.querySelectorAll<HTMLButtonElement>(
              "button:not(:disabled)",
            ) || [],
          );
          if (!items.length) return;
          const current = items.findIndex(
            (item) => item === document.activeElement,
          );
          const index =
            event.key === "Home"
              ? 0
              : event.key === "End"
                ? items.length - 1
                : (current +
                    (event.key === "ArrowDown" ? 1 : -1) +
                    items.length) %
                  items.length;
          items[index]?.focus();
        }}
      >
        {children}
      </div>
    </>,
    document.body,
  );
}
