export type TypographyMeasurement = Readonly<{
  revision: number;
  content: string;
  width: number;
  layoutRevision?: number;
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
type PresentationLayout = {
  revision: TypographyRevision;
  layout: TypographyRevision;
  participants: Set<() => (() => void) | void>;
  measurements: Set<() => void>;
  changes: Set<() => void>;
  restores?: (() => void)[];
  frame?: number;
  correctionFrame?: number;
};
const fallbackSurface = {};
const presentationLayouts = new WeakMap<object, PresentationLayout>();
function presentationLayout(surface?: Window) {
  const owner =
    surface ?? (typeof window === "undefined" ? fallbackSurface : window);
  let state = presentationLayouts.get(owner);
  if (!state) {
    state = {
      revision: new TypographyRevision(),
      layout: new TypographyRevision(),
      participants: new Set(),
      measurements: new Set(),
      changes: new Set(),
    };
    presentationLayouts.set(owner, state);
  }
  return state;
}
export function typographyRevision(surface?: Window) {
  return presentationLayout(surface).revision.revision;
}
export function subscribeTypographyMeasurements(
  listener: () => void,
  surface?: Window,
) {
  const { measurements } = presentationLayout(surface);
  measurements.add(listener);
  return () => {
    measurements.delete(listener);
  };
}
/** 在变量应用前通知每次度量/布局变化；业务观察器可持续暂停到下一次主动操作。 */
export function subscribePresentationLayoutChanges(
  listener: () => void,
  surface?: Window,
) {
  const { changes } = presentationLayout(surface);
  changes.add(listener);
  return () => {
    changes.delete(listener);
  };
}
export function layoutRevision(surface?: Window) {
  return presentationLayout(surface).layout.revision;
}
/** 滚动事件在恢复后的下一帧送达；菜单只在这个短批次内保护程序性校正。 */
export function presentationLayoutPending(surface?: Window) {
  const state = presentationLayout(surface);
  return state.restores !== undefined || state.correctionFrame !== undefined;
}
export function typographyMeasurement(
  content: string,
  width: number,
  surface?: Window,
) {
  const { revision, layout } = presentationLayout(surface);
  return Object.freeze({
    ...revision.capture(content, width),
    layoutRevision: layout.revision,
  });
}
export function acceptsTypographyMeasurement(
  value: TypographyMeasurement,
  content: string,
  width: number,
  surface?: Window,
) {
  const { revision, layout } = presentationLayout(surface);
  return (
    revision.accepts(value, content, width) &&
    value.layoutRevision === layout.revision
  );
}
export function updateTypographyLayout(
  signature: string,
  apply: () => void = () => {},
  surface?: Window,
) {
  updatePresentationLayout(signature, undefined, apply, surface);
}
export function updatePresentationLayout(
  typographySignature: string,
  layoutSignature: string | undefined,
  apply: () => void = () => {},
  surface?: Window,
) {
  const state = presentationLayout(surface);
  const typographyChanged = state.revision.update(typographySignature);
  const layoutChanged =
    layoutSignature !== undefined && state.layout.update(layoutSignature);
  if (!typographyChanged && !layoutChanged) {
    apply();
    return;
  }
  for (const changed of state.changes) changed();
  if (!state.restores)
    state.restores = [...state.participants]
      .map((prepare) => prepare())
      .filter((restore): restore is () => void => !!restore);
  apply();
  const owner = surface ?? (typeof window === "undefined" ? undefined : window);
  const requestFrame = owner
    ? owner.requestAnimationFrame?.bind(owner)
    : typeof requestAnimationFrame === "function"
      ? requestAnimationFrame
      : undefined;
  const cancelFrame = owner
    ? owner.cancelAnimationFrame?.bind(owner)
    : typeof cancelAnimationFrame === "function"
      ? cancelAnimationFrame
      : undefined;
  if (!requestFrame) {
    for (const measure of state.measurements) measure();
    const current = state.restores;
    state.restores = undefined;
    for (const restore of current) restore();
    return;
  }
  if (state.frame !== undefined) cancelFrame?.(state.frame);
  state.frame = requestFrame(() => {
    state.frame = undefined;
    for (const measure of state.measurements) measure();
    state.frame = requestFrame(() => {
      state.frame = undefined;
      const current = state.restores ?? [];
      state.restores = undefined;
      for (const restore of current) restore();
      if (state.correctionFrame !== undefined)
        cancelFrame?.(state.correctionFrame);
      state.correctionFrame = requestFrame(() => {
        state.correctionFrame = undefined;
      });
    });
  });
}
type ScrollProtection = { cancel(): void; pending(): boolean };
const scrollInteractions = new WeakMap<HTMLElement, Set<ScrollProtection>>();
// 布局钳制产生的 scroll 不能将原阅读状态改成贴底；用户操作会立即解除保护。
export function preservingTypographyScroll(scroller: HTMLElement) {
  return [...(scrollInteractions.get(scroller) ?? [])].some((value) =>
    value.pending(),
  );
}
// 主动导航可能来自滚动容器外，必须先取消旧阅读位置校正。
export function cancelTypographyScroll(scroller: HTMLElement) {
  for (const protection of scrollInteractions.get(scroller) ?? [])
    protection.cancel();
}
export function protectTypographyScroll(
  scroller: HTMLElement,
  following: () => boolean,
  active: () => boolean = () => true,
  anchors?: {
    capture(): TypographyAnchor | null;
    restore(anchor: TypographyAnchor | null, following: boolean): void;
  },
) {
  let interaction = 0;
  let subscribed = true;
  let prepared: { generation: number } | undefined;
  const interacted = () => {
    interaction++;
  };
  const protection = {
    cancel: interacted,
    pending: () => subscribed && prepared?.generation === interaction,
  };
  const interactions =
    scrollInteractions.get(scroller) ?? new Set<ScrollProtection>();
  scrollInteractions.set(scroller, interactions);
  interactions.add(protection);
  const events = ["wheel", "touchmove", "pointerdown", "keydown"] as const;
  // 先于 Shadow DOM/表单控件处理事件，子控件停止冒泡也必须取消旧恢复。
  for (const event of events)
    scroller.addEventListener(event, interacted, {
      passive: true,
      capture: true,
    });
  const prepare = () => {
    const generation = interaction;
    const current = { generation };
    prepared = current;
    const latest = following();
    const anchor = latest
      ? null
      : anchors
        ? anchors.capture()
        : captureTypographyAnchor(scroller);
    return () => {
      if (
        subscribed &&
        active() &&
        scroller.isConnected &&
        generation === interaction &&
        latest === following()
      ) {
        if (anchors) anchors.restore(anchor, latest);
        else restoreTypographyAnchor(scroller, anchor, latest);
      }
      if (prepared === current) prepared = undefined;
    };
  };
  const { participants } = presentationLayout(
    scroller.ownerDocument?.defaultView ?? undefined,
  );
  participants.add(prepare);
  return () => {
    subscribed = false;
    interactions.delete(protection);
    if (!interactions.size) scrollInteractions.delete(scroller);
    participants.delete(prepare);
    for (const event of events)
      scroller.removeEventListener(event, interacted, true);
  };
}
