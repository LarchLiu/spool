export type ImageViewportAction = "in" | "out" | "fit";

/** 图片坐标保持在同一缩放锚点下，视口尺寸变化时恢复完整适配。 */
export class ImageViewport {
  scale = 1;
  fitScale = 1;
  x = 0;
  y = 0;
  viewportWidth = 0;
  viewportHeight = 0;

  constructor(
    readonly width: number,
    readonly height: number,
    readonly maximumFit = Infinity,
  ) {}

  fit(width = this.viewportWidth, height = this.viewportHeight) {
    this.viewportWidth = width;
    this.viewportHeight = height;
    this.fitScale = Math.min(
      Math.max(1, width - 32) / this.width,
      Math.max(1, height - 28) / this.height,
      this.maximumFit,
    );
    this.scale = this.fitScale;
    this.x = (width - this.width * this.scale) / 2;
    this.y = (height - this.height * this.scale) / 2;
  }

  zoomAt(
    value: number,
    fromX: number,
    fromY: number,
    toX = fromX,
    toY = fromY,
  ) {
    value = Math.max(this.fitScale * 0.2, Math.min(this.fitScale * 16, value));
    this.x = toX - ((fromX - this.x) * value) / this.scale;
    this.y = toY - ((fromY - this.y) * value) / this.scale;
    this.scale = value;
  }

  pan(dx: number, dy: number) {
    this.x += dx;
    this.y += dy;
  }

  zoom(action: ImageViewportAction) {
    if (action === "fit") this.fit();
    else
      this.zoomAt(
        this.scale * (action === "in" ? 1.25 : 0.8),
        this.viewportWidth / 2,
        this.viewportHeight / 2,
      );
  }
}

/** 仅为放大的图片视口安装手势；缩略图保留其普通点击与滚动行为。 */
export function setupImageViewport(
  host: HTMLElement,
  picture: HTMLImageElement,
  width: number,
  height: number,
  maximumFit = Infinity,
) {
  const state = new ImageViewport(width, height, maximumFit);
  const pointers = new Map<number, { x: number; y: number }>();
  let pinch: { distance: number; scale: number; x: number; y: number } | null =
    null;
  const original = {
    width: picture.style.width,
    height: picture.style.height,
    transform: picture.style.transform,
  };
  const paint = () => {
    picture.style.transform = `translate(${state.x}px, ${state.y}px) scale(${state.scale})`;
  };
  const pair = () => {
    if (pointers.size !== 2) return null;
    const [first, second] = [...pointers.values()];
    const bounds = host.getBoundingClientRect();
    return {
      distance: Math.hypot(first.x - second.x, first.y - second.y),
      x: (first.x + second.x) / 2 - bounds.left,
      y: (first.y + second.y) / 2 - bounds.top,
    };
  };
  const rebase = () => {
    const current = pair();
    pinch =
      current && current.distance > 0
        ? {
            distance: current.distance,
            scale: state.scale,
            x: (current.x - state.x) / state.scale,
            y: (current.y - state.y) / state.scale,
          }
        : null;
  };
  const fit = () => {
    state.fit(host.clientWidth, host.clientHeight);
    rebase();
    paint();
  };
  const point = (event: PointerEvent) => ({
    x: event.clientX,
    y: event.clientY,
  });
  const down = (event: PointerEvent) => {
    if (
      (event.pointerType === "mouse" && event.button !== 0) ||
      pointers.size >= 2
    )
      return;
    event.preventDefault();
    host.focus({ preventScroll: true });
    pointers.set(event.pointerId, point(event));
    host.setPointerCapture(event.pointerId);
    rebase();
  };
  const move = (event: PointerEvent) => {
    const previous = pointers.get(event.pointerId);
    if (!previous) return;
    event.preventDefault();
    pointers.set(event.pointerId, point(event));
    const current = pair();
    if (current) {
      // 两指事件依次到达；始终用同一基准，避免边界裁剪使等距平移改变倍率。
      if (pinch)
        state.zoomAt(
          (pinch.scale * current.distance) / pinch.distance,
          state.x + pinch.x * state.scale,
          state.y + pinch.y * state.scale,
          current.x,
          current.y,
        );
      else rebase();
    } else state.pan(event.clientX - previous.x, event.clientY - previous.y);
    paint();
  };
  const up = (event: PointerEvent) => {
    pointers.delete(event.pointerId);
    rebase();
  };
  const wheel = (event: WheelEvent) => {
    if (!(event.ctrlKey || event.metaKey)) return;
    event.preventDefault();
    const bounds = host.getBoundingClientRect();
    state.zoomAt(
      state.scale * Math.exp(-event.deltaY * 0.01),
      event.clientX - bounds.left,
      event.clientY - bounds.top,
    );
    rebase();
    paint();
  };
  const key = (event: KeyboardEvent) => {
    if (event.target !== host || event.ctrlKey || event.metaKey || event.altKey)
      return;
    const dx = Math.max(20, host.clientWidth * 0.1);
    const dy = Math.max(20, host.clientHeight * 0.1);
    switch (event.key) {
      case "ArrowLeft":
        state.pan(dx, 0);
        break;
      case "ArrowRight":
        state.pan(-dx, 0);
        break;
      case "ArrowUp":
        state.pan(0, dy);
        break;
      case "ArrowDown":
        state.pan(0, -dy);
        break;
      default:
        return;
    }
    event.preventDefault();
    rebase();
    paint();
  };
  host.addEventListener("pointerdown", down);
  host.addEventListener("pointermove", move);
  for (const name of [
    "pointerup",
    "pointercancel",
    "lostpointercapture",
  ] as const)
    host.addEventListener(name, up);
  host.addEventListener("wheel", wheel, { passive: false });
  host.addEventListener("keydown", key);
  host.addEventListener("dblclick", fit);
  const observer = new ResizeObserver(fit);
  observer.observe(host);
  picture.style.width = `${width}px`;
  picture.style.height = `${height}px`;
  picture.dataset.imageViewportReady = "true";
  fit();
  return {
    zoom(action: ImageViewportAction) {
      state.zoom(action);
      rebase();
      paint();
    },
    dispose() {
      observer.disconnect();
      for (const id of pointers.keys()) {
        if (host.hasPointerCapture(id)) host.releasePointerCapture(id);
      }
      pointers.clear();
      host.removeEventListener("pointerdown", down);
      host.removeEventListener("pointermove", move);
      for (const name of [
        "pointerup",
        "pointercancel",
        "lostpointercapture",
      ] as const)
        host.removeEventListener(name, up);
      host.removeEventListener("wheel", wheel);
      host.removeEventListener("keydown", key);
      host.removeEventListener("dblclick", fit);
      Object.assign(picture.style, original);
      delete picture.dataset.imageViewportReady;
    },
  };
}
