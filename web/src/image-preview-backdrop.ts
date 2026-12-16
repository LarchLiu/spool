import { useRef, type DOMAttributes } from "react";

/** 仅同一主指针在背景按下并释放才关闭，图片与 Mermaid 使用一致语义。 */
export function useImagePreviewBackdrop(
  onClose: () => void,
): Pick<
  DOMAttributes<HTMLDialogElement>,
  | "onPointerDownCapture"
  | "onPointerUpCapture"
  | "onPointerCancelCapture"
  | "onClick"
> {
  const backdrop = useRef<{
    pointerId: number;
    down: boolean;
    up: boolean;
  } | null>(null);
  return {
    onPointerDownCapture(event) {
      backdrop.current =
        event.isPrimary && event.button === 0
          ? {
              pointerId: event.pointerId,
              down: event.target === event.currentTarget,
              up: false,
            }
          : null;
    },
    onPointerUpCapture(event) {
      if (backdrop.current?.pointerId === event.pointerId)
        backdrop.current.up = event.target === event.currentTarget;
    },
    onPointerCancelCapture() {
      backdrop.current = null;
    },
    onClick(event) {
      const gesture = backdrop.current;
      backdrop.current = null;
      if (event.target === event.currentTarget && gesture?.down && gesture.up)
        onClose();
    },
  };
}
