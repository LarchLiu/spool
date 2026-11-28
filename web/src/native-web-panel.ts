import { useEffect, useRef, useState } from "react";
import { isDesktopChat } from "./runtime";

export type NativeWebPanelStatus = {
  request: string;
  url: string;
  failed: boolean;
};

export function nativeWebPanelSupported(
  surface: unknown = globalThis,
): boolean {
  return (
    isDesktopChat(surface) &&
    "spoolNativeWebPanel" in surface &&
    surface.spoolNativeWebPanel === true
  );
}

// Fractions remain correct when the chat WebView is zoomed or resized. Native
// also validates them and only places the website over the foreground chat.
export function webPanelBounds(rect: DOMRect, width: number, height: number) {
  if (width <= 0 || height <= 0) return [0, 0, 0, 0];
  const left = Math.max(0, Math.min(width, rect.left));
  const top = Math.max(0, Math.min(height, rect.top));
  const right = Math.max(left, Math.min(width, rect.right));
  const bottom = Math.max(top, Math.min(height, rect.bottom));
  return [
    left / width,
    top / height,
    (right - left) / width,
    (bottom - top) / height,
  ];
}

type NativeWebPanelHint = {
  id: string;
  command: string;
  action: "navigate" | "reload" | "close";
  url: string;
  visible: boolean;
  bounds: number[];
};

function sendNativeWebPanelHint(state: NativeWebPanelHint) {
  window.location.assign(
    "/__desktop/web-panel?" +
      new URLSearchParams({ state: JSON.stringify(state) }),
  );
}

export function useNativeWebPanel(
  active: boolean,
  url: string,
  revision: number,
  action: "navigate" | "reload",
  sendHint = sendNativeWebPanelHint,
) {
  const slot = useRef<HTMLDivElement>(null);
  const [reply, setReply] = useState<{
    command: string;
    status: NativeWebPanelStatus;
  }>();
  const supported = nativeWebPanelSupported();
  const instance = useRef<string>(null);
  if (supported && instance.current === null) {
    // Native views may load over HTTP, where randomUUID is unavailable.
    instance.current = Array.from(
      crypto.getRandomValues(new Uint32Array(4)),
      (word) => word.toString(16).padStart(8, "0"),
    ).join("");
  }
  const sequence = useRef(0);
  const command = instance.current + ":" + revision;
  useEffect(() => {
    if (!supported) return;
    let stopped = false;
    let frame = 0;
    let retry: ReturnType<typeof setTimeout> | undefined;
    let pending = "";
    let previous = "";
    const moving = new Set<Element>();
    const receive = (event: Event) => {
      const value: unknown = (event as CustomEvent).detail;
      if (
        !value ||
        typeof value !== "object" ||
        !("request" in value) ||
        value.request !== pending ||
        !("url" in value) ||
        typeof value.url !== "string" ||
        !("failed" in value) ||
        typeof value.failed !== "boolean"
      )
        return;
      clearTimeout(retry);
      setReply({ command, status: value as NativeWebPanelStatus });
    };
    const nextID = () => `${command}:${++sequence.current}`;
    const send = (state: Omit<NativeWebPanelHint, "id">) => {
      clearTimeout(retry);
      const id = (pending = nextID());
      const hint = { ...state, id };
      // Presentation hints can interrupt one another. Retry only briefly;
      // a permanently rejected request must not loop or fail silently.
      let remaining = 4;
      const resend = () => {
        if (stopped) return;
        if (--remaining < 0) {
          if (state.visible)
            setReply({ command, status: { request: id, url, failed: true } });
          return;
        }
        retry = setTimeout(resend, 150);
        sendHint(hint);
      };
      retry = setTimeout(resend, 150);
      sendHint(hint);
    };
    const stopRequest = () => {
      stopped = true;
      clearTimeout(retry);
      window.removeEventListener("spool:web-panel", receive);
    };
    window.addEventListener("spool:web-panel", receive);
    if (!url) {
      send({
        command,
        action: "close",
        url: "",
        visible: false,
        bounds: [0, 0, 0, 0],
      });
      return stopRequest;
    }
    const node = slot.current;
    if (!node) {
      stopRequest();
      return;
    }
    const measure = () => {
      frame = 0;
      const rect = node.getBoundingClientRect();
      const bounds = webPanelBounds(rect, innerWidth, innerHeight);
      let visible =
        active &&
        !node.closest("[hidden], [inert]") &&
        bounds[2] > 0 &&
        bounds[3] > 0;
      // Native pages cannot be covered by a DOM modal in another WebView.
      // Hide the website while a modal or an overlapping menu is shown.
      for (const overlay of document.querySelectorAll(
        'dialog[open], [aria-modal="true"], [role="dialog"], [role="menu"], [role="listbox"], .chat-menu-backdrop',
      )) {
        const r = overlay.getBoundingClientRect();
        if (
          r.width &&
          r.height &&
          (overlay.matches('dialog[open], [aria-modal="true"]') ||
            (r.left < rect.right &&
              r.right > rect.left &&
              r.top < rect.bottom &&
              r.bottom > rect.top))
        ) {
          visible = false;
          break;
        }
      }
      const state = { command, action, url, visible, bounds };
      const key = JSON.stringify(state);
      if (key !== previous) {
        previous = key;
        send(state);
      }
      for (const target of moving)
        if (!target.contains(node) || !target.isConnected)
          moving.delete(target);
      if (moving.size) schedule();
    };
    const schedule = () => {
      if (!frame) frame = requestAnimationFrame(measure);
    };
    // A transformed ancestor moves the slot without resizing it or changing
    // DOM attributes. Follow the motion and always measure its final frame.
    const transition = (event: TransitionEvent) => {
      const target = event.target;
      if (
        event.propertyName !== "transform" ||
        event.pseudoElement ||
        !(target instanceof Element) ||
        !target.contains(node)
      )
        return;
      if (event.type === "transitionstart") moving.add(target);
      else moving.delete(target);
      schedule();
    };
    const transitions = [
      "transitionstart",
      "transitionend",
      "transitioncancel",
    ] as const;
    const resize = new ResizeObserver(schedule);
    // An embedded chat can have animation frames suspended while the sibling
    // native surface is above it. Still send a hide hint for DOM overlays.
    const mutation = new MutationObserver(() => {
      cancelAnimationFrame(frame);
      measure();
    });
    window.addEventListener("resize", schedule);
    window.addEventListener("scroll", schedule, true);
    // Re-send unchanged geometry on selecting a previously backgrounded tab.
    const selected = () => {
      previous = "";
      schedule();
    };
    window.addEventListener("spool:server-selected", selected);
    for (const type of transitions)
      document.addEventListener(type, transition, true);
    resize.observe(node);
    mutation.observe(document.body, {
      attributes: true,
      childList: true,
      subtree: true,
    });
    measure();
    return () => {
      stopRequest();
      cancelAnimationFrame(frame);
      resize.disconnect();
      mutation.disconnect();
      window.removeEventListener("resize", schedule);
      window.removeEventListener("scroll", schedule, true);
      window.removeEventListener("spool:server-selected", selected);
      for (const type of transitions)
        document.removeEventListener(type, transition, true);
      sendHint({
        id: nextID(),
        command,
        action,
        url,
        visible: false,
        bounds: [0, 0, 0, 0],
      });
    };
  }, [active, url, command, action, supported, sendHint]);
  return {
    slot,
    status: reply?.command === command ? reply.status : undefined,
    supported,
  };
}
