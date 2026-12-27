import type { Translator } from "./i18n";
import { subscribeTypographyMeasurements } from "./typography-layout";

type Point = { x: number; y: number };
const MIN_ZOOM = 1;
const MAX_ZOOM = 5;
const ZOOM_STEP = 1.25;
const clamp = (value: number, limit: number) =>
  Math.max(-limit, Math.min(limit, value));

// The native client sizes #surface to fit the viewport and maps input through
// getBoundingClientRect(). Transform the whole surface, including all video
// stripes, so its existing input mapping also accounts for zoom and translation.
export class DesktopViewport {
  zoom = MIN_ZOOM;
  x = 0;
  y = 0;
  width = 0;
  height = 0;
  surfaceWidth = 0;
  surfaceHeight = 0;
  private pinch?: { zoom: number; distance: number; x: number; y: number };

  beginPinch(mid: Point, distance: number) {
    this.pinch =
      distance > 0
        ? {
            zoom: this.zoom,
            distance,
            x: (mid.x - this.width / 2 - this.x) / this.zoom,
            y: (mid.y - this.height / 2 - this.y) / this.zoom,
          }
        : undefined;
  }

  pinchAt(mid: Point, distance: number) {
    const start = this.pinch;
    if (!start) return this.beginPinch(mid, distance);
    // 每指事件共享起始倍率/间距与图片锚点，裁剪不参与下一次累乘。
    this.zoomAt(
      (start.zoom * distance) / start.distance,
      {
        x: this.width / 2 + this.x + start.x * this.zoom,
        y: this.height / 2 + this.y + start.y * this.zoom,
      },
      mid,
    );
  }

  endPinch() {
    this.pinch = undefined;
  }

  resize(
    width: number,
    height: number,
    surfaceWidth: number,
    surfaceHeight: number,
  ) {
    if (this.surfaceWidth) this.x *= surfaceWidth / this.surfaceWidth;
    if (this.surfaceHeight) this.y *= surfaceHeight / this.surfaceHeight;
    Object.assign(this, { width, height, surfaceWidth, surfaceHeight });
    this.constrain();
  }

  zoomAt(value: number, from: Point, to = from) {
    const next = Math.max(MIN_ZOOM, Math.min(MAX_ZOOM, value));
    const ratio = next / this.zoom;
    this.x = to.x - this.width / 2 - (from.x - this.width / 2 - this.x) * ratio;
    this.y =
      to.y - this.height / 2 - (from.y - this.height / 2 - this.y) * ratio;
    this.zoom = next;
    this.constrain();
  }

  pan(dx: number, dy: number) {
    this.x += dx;
    this.y += dy;
    this.constrain();
  }

  reset() {
    this.zoom = MIN_ZOOM;
    this.x = this.y = 0;
  }

  private constrain() {
    this.x = clamp(
      this.x,
      Math.max(0, (this.surfaceWidth * this.zoom - this.width) / 2),
    );
    this.y = clamp(
      this.y,
      Math.max(0, (this.surfaceHeight * this.zoom - this.height) / 2),
    );
  }
}

export function setupVoxlZoom(doc: Document, t: Translator) {
  const frameWindow = doc.defaultView;
  const desktop = doc.getElementById("surface");
  const viewerTools = doc.getElementById("tools");
  if (!frameWindow || !desktop || !viewerTools) return () => {};
  const view = frameWindow as Window & typeof globalThis;
  const surface = desktop;
  const tools = viewerTools;

  const state = new DesktopViewport();
  const group = doc.createElement("div");
  group.id = "spool-voxl-zoom";
  group.setAttribute("role", "group");
  group.setAttribute("aria-label", t("Desktop zoom"));
  group.title = t(
    "Use two fingers to zoom and pan, three fingers to scroll, and one finger to control the remote desktop. Enable pan mode for Ctrl/Command + wheel zoom and mouse dragging.",
  );
  const style = doc.createElement("style");
  style.textContent = `
    #surface { flex-shrink: 0; transform-origin: center center; }
    #surface.spool-pan { cursor: grab !important; }
    #surface.spool-panning { cursor: grabbing !important; }
    #tools { max-width: calc(100vw - 24px); flex-wrap: wrap; justify-content: flex-end; }
    #spool-voxl-zoom { display: flex; align-items: center; gap: 2px; }
    #spool-voxl-zoom .ib { color: var(--icon-title, #e0e0e0); }
    #spool-voxl-zoom .ib:disabled { opacity: .35; cursor: default; }
    #spool-voxl-zoom .ib[aria-pressed="true"] { background: var(--state-pressed, #ffffff29); }
    #spool-voxl-zoom .zoom-level { min-width: 48px; width: auto; min-height: 32px; height: auto; padding: 4px; font-family: var(--spool-zoom-font-family, inherit); font-size: var(--spool-zoom-font-size, inherit); line-height: var(--spool-zoom-line-height, normal); font-variant-numeric: tabular-nums; }
    #tools.touch #spool-voxl-zoom .zoom-level { min-width: 54px; }
    @media (any-pointer: coarse) {
      #spool-voxl-zoom .mouse-pan-mode { display: none; }
    }
    @media (any-pointer: fine) {
      #spool-voxl-zoom .mouse-pan-mode { display: inline-grid; }
    }
  `;
  doc.head.append(style);
  // Only Spool's injected controls consume host typography; do not rewrite
  // the viewer's document, remote pixels, or Voxl-owned controls.
  const host = frameWindow.frameElement?.ownerDocument.defaultView;
  const applyTypography = () => {
    if (!host) return;
    // Resolve rem in the host, not in the original viewer's independent root.
    const measure = host.document.createElement("span");
    measure.style.cssText =
      "display:none;font:var(--text-meta-font-weight) var(--text-meta-font-size)/var(--text-meta-line-height) var(--text-meta-font-family)";
    host.document.body.append(measure);
    try {
      const typography = host.getComputedStyle(measure);
      for (const property of ["font-family", "font-size", "line-height"])
        group.style.setProperty(
          `--spool-zoom-${property}`,
          typography.getPropertyValue(property),
        );
    } finally {
      measure.remove();
    }
  };
  applyTypography();
  const stopTypography = host
    ? subscribeTypographyMeasurements(applyTypography, host)
    : () => {};

  function button(label: string, paths?: string[]) {
    const element = doc.createElement("button");
    element.type = "button";
    element.className = "ib";
    element.title = label;
    element.setAttribute("aria-label", label);
    if (paths) {
      const svg = doc.createElementNS("http://www.w3.org/2000/svg", "svg");
      svg.setAttribute("class", "i");
      svg.setAttribute("viewBox", "0 0 24 24");
      svg.setAttribute("fill", "none");
      svg.setAttribute("stroke", "currentColor");
      svg.setAttribute("stroke-width", "1.5");
      svg.setAttribute("stroke-linecap", "round");
      svg.setAttribute("stroke-linejoin", "round");
      svg.setAttribute("aria-hidden", "true");
      for (const d of paths) {
        const path = doc.createElementNS(svg.namespaceURI, "path");
        path.setAttribute("d", d);
        svg.append(path);
      }
      element.append(svg);
    }
    group.append(element);
    return element;
  }
  const minus = button(t("Zoom out"), ["M5 12h14"]);
  const fit = button(t("Fit desktop to window"));
  fit.classList.add("zoom-level");
  const plus = button(t("Zoom in"), ["M5 12h14", "M12 5v14"]);
  const pan = button(t("Pan desktop"), [
    "M12 3v18M3 12h18M8 7l4-4 4 4M8 17l4 4 4-4M7 8l-4 4 4 4M17 8l4 4-4 4",
  ]);
  pan.classList.add("mouse-pan-mode");
  tools.prepend(group);

  let panMode = false;
  let mousePan: { id: number; x: number; y: number } | undefined;
  const touches = new Map<number, Point>();
  const forwardedTouches = new Set<number>();
  const cancellations = new WeakSet<Event>();
  // 接管后降指或取消时吞掉余指，全部抬起才能开始新手势。
  let touchMode: "local" | "scroll" | "suppressed" | undefined;
  let scrollMid: Point | undefined;
  let disposed = false;
  let animation: number | undefined;
  const previousTransform = surface.style.transform;

  function render() {
    surface.style.transform = `translate(${state.x}px, ${state.y}px) scale(${state.zoom})`;
    surface.classList.toggle("spool-panning", panMode && !!mousePan);
    fit.textContent = `${Math.round(state.zoom * 100)}%`;
    minus.disabled = state.zoom <= MIN_ZOOM;
    plus.disabled = state.zoom >= MAX_ZOOM || !surface.offsetWidth;
    fit.disabled = !surface.offsetWidth;
    pan.setAttribute("aria-pressed", String(panMode));
    surface.classList.toggle("spool-pan", panMode);
  }
  function resize() {
    state.resize(
      view.innerWidth,
      view.innerHeight,
      surface.offsetWidth,
      surface.offsetHeight,
    );
    rebasePinch();
    render();
  }
  function scheduleResize() {
    if (animation !== undefined) return;
    animation = view.requestAnimationFrame(() => {
      animation = undefined;
      if (!disposed) resize();
    });
  }
  const center = () => ({ x: state.width / 2, y: state.height / 2 });
  const changeZoom = (factor: number) => {
    state.zoomAt(state.zoom * factor, center());
    rebasePinch();
    render();
  };
  minus.addEventListener("click", () => changeZoom(1 / ZOOM_STEP));
  plus.addEventListener("click", () => changeZoom(ZOOM_STEP));
  fit.addEventListener("click", () => {
    state.reset();
    rebasePinch();
    render();
  });
  pan.addEventListener("click", () => {
    panMode = !panMode;
    render();
  });
  group.addEventListener("pointerdown", (event) => event.stopPropagation());

  const inside = (event: Event) => surface.contains(event.target as Node);
  function consume(event: Event) {
    event.preventDefault();
    event.stopImmediatePropagation();
  }
  function capture(id: number) {
    try {
      surface.setPointerCapture(id);
    } catch {
      /* Synthetic tests / canceled contacts. */
    }
  }
  function cancelRemoteTouch(id: number) {
    // 首指可能已经启动远端拖拽或长按计时器，接管前经原生处理器取消。
    const event = new view.PointerEvent("pointercancel", {
      bubbles: true,
      pointerId: id,
      pointerType: "touch",
    });
    cancellations.add(event);
    surface.dispatchEvent(event);
  }
  function pinchState() {
    const [a, b] = [...touches.values()];
    return a && b
      ? {
          mid: { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 },
          distance: Math.hypot(a.x - b.x, a.y - b.y),
        }
      : undefined;
  }
  function rebasePinch() {
    const pair = touchMode === "local" ? pinchState() : undefined;
    if (pair) state.beginPinch(pair.mid, pair.distance);
    else state.endPinch();
  }
  function threeFingerMid() {
    const points = [...touches.values()];
    if (points.length !== 3) return undefined;
    return {
      x: points.reduce((sum, point) => sum + point.x, 0) / 3,
      y: points.reduce((sum, point) => sum + point.y, 0) / 3,
    };
  }
  function down(event: PointerEvent) {
    if (!inside(event)) return;
    if (event.pointerType === "touch") {
      // 失焦时可能收不到旧触点的抬起事件；新主触点表示完整的新手势。
      if (event.isPrimary && touches.size) {
        for (const id of forwardedTouches) cancelRemoteTouch(id);
        touches.clear();
        forwardedTouches.clear();
        touchMode = scrollMid = undefined;
        state.endPinch();
      }
      touches.set(event.pointerId, { x: event.clientX, y: event.clientY });
      if (touchMode || touches.size >= 2) {
        for (const id of forwardedTouches) cancelRemoteTouch(id);
        forwardedTouches.clear();
        if (touchMode !== "suppressed") {
          touchMode =
            touches.size === 2
              ? "local"
              : touches.size === 3
                ? "scroll"
                : "suppressed";
          rebasePinch();
          // 第三指落下仅重建中点，不把双指位移或新指位置当成滚动。
          scrollMid = touchMode === "scroll" ? threeFingerMid() : undefined;
        }
        for (const id of touches.keys()) capture(id);
        consume(event);
        render();
      } else forwardedTouches.add(event.pointerId);
    } else if (panMode && (event.button === 1 || event.button === 0)) {
      mousePan = { id: event.pointerId, x: event.clientX, y: event.clientY };
      capture(event.pointerId);
      consume(event);
      render();
    }
  }
  function move(event: PointerEvent) {
    if (event.pointerType === "touch") {
      const previous = touches.get(event.pointerId);
      if (!previous) return;
      touches.set(event.pointerId, { x: event.clientX, y: event.clientY });
      if (!touchMode) return;
      consume(event);
      if (touchMode === "local") {
        const next = pinchState();
        if (next) state.pinchAt(next.mid, next.distance);
      } else if (touchMode === "scroll") {
        const next = threeFingerMid();
        if (next && scrollMid && !tools.classList.contains("read-only")) {
          const deltaX = scrollMid.x - next.x;
          const deltaY = scrollMid.y - next.y;
          if (deltaX || deltaY)
            surface.dispatchEvent(
              new view.WheelEvent("wheel", {
                bubbles: true,
                cancelable: true,
                clientX: next.x,
                clientY: next.y,
                deltaX,
                deltaY,
                deltaMode: view.WheelEvent.DOM_DELTA_PIXEL,
              }),
            );
        }
        scrollMid = next;
      }
      render();
    } else if (mousePan?.id === event.pointerId) {
      consume(event);
      if (panMode)
        state.pan(event.clientX - mousePan.x, event.clientY - mousePan.y);
      mousePan = { id: event.pointerId, x: event.clientX, y: event.clientY };
      render();
    }
  }
  function up(event: PointerEvent) {
    if (cancellations.has(event)) return;
    if (event.pointerType === "touch") {
      if (!touches.delete(event.pointerId)) return;
      forwardedTouches.delete(event.pointerId);
      if (touchMode) {
        consume(event);
        touchMode = touches.size ? "suppressed" : undefined;
        state.endPinch();
        scrollMid = undefined;
        render();
      }
    } else if (mousePan?.id === event.pointerId) {
      consume(event);
      mousePan = undefined;
      render();
    }
  }
  function wheel(event: WheelEvent) {
    if (!panMode || !inside(event) || (!event.ctrlKey && !event.metaKey))
      return;
    consume(event);
    const delta =
      event.deltaY *
      (event.deltaMode === 1 ? 16 : event.deltaMode === 2 ? state.height : 1);
    state.zoomAt(state.zoom * Math.exp(clamp(-delta * 0.01, 0.5)), {
      x: event.clientX,
      y: event.clientY,
    });
    rebasePinch();
    render();
  }
  function blur() {
    for (const id of forwardedTouches) cancelRemoteTouch(id);
    forwardedTouches.clear();
    // 失焦时清掉手势基准，但保留未抬起的指针以隔离其后续事件。
    touchMode = touches.size ? "suppressed" : undefined;
    mousePan = scrollMid = undefined;
    state.endPinch();
    render();
  }
  // Capture before the native surface handlers; unmodified input is left intact.
  doc.addEventListener("pointerdown", down, true);
  doc.addEventListener("pointermove", move, true);
  doc.addEventListener("pointerup", up, true);
  doc.addEventListener("pointercancel", up, true);
  doc.addEventListener("wheel", wheel, { capture: true, passive: false });
  view.addEventListener("blur", blur);
  view.addEventListener("resize", scheduleResize);
  doc.addEventListener("fullscreenchange", scheduleResize);
  const observer = new view.ResizeObserver(scheduleResize);
  observer.observe(surface);
  resize();

  return () => {
    if (disposed) return;
    disposed = true;
    blur();
    observer.disconnect();
    if (animation !== undefined) view.cancelAnimationFrame(animation);
    doc.removeEventListener("pointerdown", down, true);
    doc.removeEventListener("pointermove", move, true);
    doc.removeEventListener("pointerup", up, true);
    doc.removeEventListener("pointercancel", up, true);
    doc.removeEventListener("wheel", wheel, true);
    view.removeEventListener("blur", blur);
    view.removeEventListener("resize", scheduleResize);
    doc.removeEventListener("fullscreenchange", scheduleResize);
    surface.style.transform = previousTransform;
    surface.classList.remove("spool-pan", "spool-panning");
    stopTypography();
    group.remove();
    style.remove();
  };
}
