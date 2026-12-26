export type TypographyMeasurement = Readonly<{
  revision: number;
  content: string;
  width: number;
}>;
export class TypographyRevision {
  revision = 0;
  private signature = "";
  update(signature: string) {
    if (signature === this.signature) return false;
    this.signature = signature;
    this.revision++;
    return true;
  }
  capture(content: string, width: number): TypographyMeasurement {
    return Object.freeze({ revision: this.revision, content, width });
  }
  accepts(measurement: TypographyMeasurement, content: string, width: number) {
    return (
      measurement.revision === this.revision &&
      measurement.content === content &&
      measurement.width === width
    );
  }
}

export type TypographyAnchor = { id: string; offset: number; block?: number };
const typographyBlockSelector = "p,pre,li,blockquote,h1,h2,h3,h4,h5,h6";
function typographyBlocks(item: HTMLElement) {
  return [
    ...(item.querySelectorAll?.<HTMLElement>(typographyBlockSelector) ?? []),
  ].filter(
    (block) =>
      block.closest("[data-anchor-id]") === item &&
      !block.closest(".iui-root, .iui-block-panel"),
  );
}
function captureTypographyItem(
  item: HTMLElement,
  bounds: DOMRect,
  hit?: Element,
) {
  const blocks = typographyBlocks(item);
  const closest = hit?.closest<HTMLElement>(typographyBlockSelector);
  let block = closest ? blocks.indexOf(closest) : -1;
  if (block < 0)
    block = blocks.findIndex((candidate) => {
      const rect = candidate.getBoundingClientRect();
      return rect.bottom > bounds.top && rect.top < bounds.bottom;
    });
  const target = block < 0 ? item : blocks[block];
  return {
    id: item.dataset.anchorId!,
    offset: target.getBoundingClientRect().top - bounds.top,
    ...(block < 0 ? {} : { block }),
  };
}
export function captureTypographyAnchor(
  scroller: HTMLElement,
  selector = "[data-anchor-id]",
): TypographyAnchor | null {
  const bounds = scroller.getBoundingClientRect();
  // 优先命中视口中的条目，长历史不逐项测量；空隙/测试环境才回退。
  if (scroller.ownerDocument?.elementFromPoint) {
    for (const inset of [2, 24, 64]) {
      const hit = scroller.ownerDocument.elementFromPoint(
        bounds.left + bounds.width / 2,
        Math.min(bounds.bottom - 1, bounds.top + inset),
      );
      const item = hit?.closest<HTMLElement>(selector);
      if (item?.dataset.anchorId && scroller.contains(item))
        return captureTypographyItem(item, bounds, hit ?? undefined);
    }
  }
  for (const item of scroller.querySelectorAll<HTMLElement>(selector)) {
    const rect = item.getBoundingClientRect();
    if (rect.bottom > bounds.top && rect.top < bounds.bottom) {
      const id = item.dataset.anchorId;
      if (id) return captureTypographyItem(item, bounds);
    }
  }
  return null;
}
export function restoreTypographyAnchor(
  scroller: HTMLElement,
  anchor: TypographyAnchor | null,
  following: boolean,
) {
  if (following) {
    scroller.scrollTop = scroller.scrollHeight;
    return;
  }
  if (!anchor) return;
  const item =
    typeof CSS !== "undefined" && scroller.querySelector
      ? scroller.querySelector<HTMLElement>(
          `[data-anchor-id="${CSS.escape(anchor.id)}"]`,
        )
      : [...scroller.querySelectorAll<HTMLElement>("[data-anchor-id]")].find(
          (item) => item.dataset.anchorId === anchor.id,
        );
  const target =
    item &&
    (anchor.block === undefined ? item : typographyBlocks(item)[anchor.block]);
  if (target)
    scroller.scrollTop +=
      target.getBoundingClientRect().top -
      scroller.getBoundingClientRect().top -
      anchor.offset;
}

// 一轮变化先记录状态、应用变量，下一布局帧重测，再校正锚点。
// 快速变化合并为同一恢复批次，不让旧帧覆盖新布局。
const revision = new TypographyRevision();
const participants = new Set<() => (() => void) | void>();
const measurements = new Set<() => void>();
let restores: (() => void)[] | undefined;
let frame: number | undefined;
export function typographyRevision() {
  return revision.revision;
}
export function subscribeTypographyMeasurements(listener: () => void) {
  measurements.add(listener);
  return () => {
    measurements.delete(listener);
  };
}
export function typographyMeasurement(content: string, width: number) {
  return revision.capture(content, width);
}
export function acceptsTypographyMeasurement(
  value: TypographyMeasurement,
  content: string,
  width: number,
) {
  return revision.accepts(value, content, width);
}
export function updateTypographyLayout(
  signature: string,
  apply: () => void = () => {},
) {
  if (!revision.update(signature)) {
    apply();
    return;
  }
  if (!restores)
    restores = [...participants]
      .map((prepare) => prepare())
      .filter((restore): restore is () => void => !!restore);
  apply();
  if (typeof requestAnimationFrame !== "function") {
    for (const measure of measurements) measure();
    const current = restores;
    restores = undefined;
    for (const restore of current) restore();
    return;
  }
  if (frame !== undefined) cancelAnimationFrame(frame);
  frame = requestAnimationFrame(() => {
    frame = undefined;
    for (const measure of measurements) measure();
    frame = requestAnimationFrame(() => {
      frame = undefined;
      const current = restores ?? [];
      restores = undefined;
      for (const restore of current) restore();
    });
  });
}
const scrollInteractions = new WeakMap<HTMLElement, Set<() => void>>();
// 主动导航可能来自滚动容器外，必须先取消旧阅读位置校正。
export function cancelTypographyScroll(scroller: HTMLElement) {
  for (const interacted of scrollInteractions.get(scroller) ?? []) interacted();
}
export function protectTypographyScroll(
  scroller: HTMLElement,
  following: () => boolean,
  active: () => boolean = () => true,
) {
  let interaction = 0;
  let subscribed = true;
  const interacted = () => {
    interaction++;
  };
  const interactions =
    scrollInteractions.get(scroller) ?? new Set<() => void>();
  scrollInteractions.set(scroller, interactions);
  interactions.add(interacted);
  const events = ["wheel", "touchmove", "pointerdown", "keydown"] as const;
  for (const event of events)
    scroller.addEventListener(event, interacted, { passive: true });
  const prepare = () => {
    const generation = interaction;
    const latest = following();
    const anchor = latest ? null : captureTypographyAnchor(scroller);
    return () => {
      if (
        subscribed &&
        active() &&
        scroller.isConnected &&
        generation === interaction &&
        latest === following()
      )
        restoreTypographyAnchor(scroller, anchor, latest);
    };
  };
  participants.add(prepare);
  return () => {
    subscribed = false;
    interactions.delete(interacted);
    if (!interactions.size) scrollInteractions.delete(scroller);
    participants.delete(prepare);
    for (const event of events) scroller.removeEventListener(event, interacted);
  };
}
