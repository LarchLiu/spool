import { useEffect, useRef, type ReactNode } from "react";
import { useDomainPresentationScroll } from "../domain-presentation";
export function BoardModal({
  children,
  onClose,
}: {
  children: ReactNode;
  onClose: () => void;
}) {
  const root = useRef<HTMLDivElement>(null),
    close = useRef(onClose);
  close.current = onClose;
  useDomainPresentationScroll(root, ".tf-modal", "board-modal");
  useEffect(() => {
    const previous = document.activeElement as HTMLElement | null;
    const focusable = () =>
      Array.from(
        root.current?.querySelectorAll<HTMLElement>(
          'button:not(:disabled),input:not(:disabled),textarea:not(:disabled),select:not(:disabled),[tabindex="0"]',
        ) || [],
      ).filter((e) => e.offsetParent !== null);
    const first =
      root.current?.querySelector<HTMLElement>("[autofocus]") || focusable()[0];
    first?.focus();
    const key = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        if (
          root.current?.querySelector(
            '[aria-haspopup="listbox"][aria-expanded="true"]',
          )
        )
          return;
        e.preventDefault();
        e.stopPropagation();
        close.current();
        return;
      }
      if (e.key !== "Tab") return;
      const fields = focusable();
      if (!fields.length) {
        e.preventDefault();
        return;
      }
      const at = fields.indexOf(document.activeElement as HTMLElement);
      if (e.shiftKey && at <= 0) {
        e.preventDefault();
        fields.at(-1)?.focus();
      } else if (!e.shiftKey && (at < 0 || at === fields.length - 1)) {
        e.preventDefault();
        fields[0].focus();
      }
    };
    const focus = (e: FocusEvent) => {
      if (e.target instanceof Node && !root.current?.contains(e.target))
        focusable()[0]?.focus();
    };
    document.addEventListener("keydown", key, true);
    document.addEventListener("focusin", focus);
    return () => {
      document.removeEventListener("keydown", key, true);
      document.removeEventListener("focusin", focus);
      if (previous?.isConnected) previous.focus();
    };
  }, []);
  return (
    <div className="tf-modal-backdrop" ref={root}>
      {children}
    </div>
  );
}
