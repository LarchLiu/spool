import { useEffect, useLayoutEffect, useRef, type ReactNode } from "react";

export type SegmentedTab<T extends string> = {
  value: T;
  label: string;
  icon?: ReactNode;
  title?: string;
  accessibleLabel?: string;
  id?: string;
  controls?: string;
  disabled?: boolean;
  // 标签栏中的动作按钮不改变当前选项，也不参与方向键自动切换。
  action?: () => void;
  activateCurrent?: boolean;
  className?: string;
  state?: string;
};

export type TabTransition<T extends string> = {
  from: T;
  startedAt: number;
  scrollLeft?: number;
  ready?: boolean;
};

// A scrollable segmented control, also usable for navigation between pages.
// The trailing action belongs to the scroll content, after the last option.
export function SegmentedTabs<T extends string>({
  label,
  value,
  options,
  onChange,
  navigation = false,
  className = "",
  trackClassName = "",
  trailing,
  transition,
}: {
  label: string;
  value: T;
  options: SegmentedTab<T>[];
  onChange: (value: T, scrollLeft: number) => void;
  navigation?: boolean;
  className?: string;
  trackClassName?: string;
  trailing?: ReactNode;
  // Native pages can continue the same animation after switching WebViews.
  transition?: TabTransition<T>;
}) {
  const root = useRef<HTMLElement>(null);
  const viewport = useRef<HTMLDivElement>(null);
  const content = useRef<HTMLDivElement>(null);
  const trailingAction = useRef<HTMLDivElement>(null);
  const indicator = useRef<HTMLSpanElement>(null);
  const buttons = useRef(new Map<T, HTMLButtonElement>());
  const animation = useRef<Animation | null>(null);
  const position = useRef<IndicatorPosition | null>(null);
  const lastValue = useRef<T | undefined>(undefined);
  const lastTransition = useRef<number | undefined>(undefined);
  const mousePress = useRef<{
    pointerId: number;
    x: number;
    y: number;
    moved: boolean;
  } | null>(null);
  const Container = navigation ? "nav" : "div";
  const lastOption = options
    .filter((option) => !option.disabled && !option.action)
    .at(-1)?.value;
  const reveal = (target: T, shared?: TabTransition<T>) => {
    const scroller = viewport.current;
    const button = buttons.current.get(target);
    if (!scroller || !button) return;
    const start = shared?.scrollLeft ?? scroller.scrollLeft;
    const left = button.offsetLeft;
    let right = left + button.offsetWidth;
    const end = target === lastOption ? trailingAction.current : null;
    // Reveal the trailing action in the same scroll update when both fit.
    // A long selected tab keeps the entire viewport for itself.
    if (end && end.offsetLeft + end.offsetWidth - left <= scroller.clientWidth)
      right = end.offsetLeft + end.offsetWidth;
    scroller.scrollLeft = Math.max(
      0,
      Math.min(
        scroller.scrollWidth - scroller.clientWidth,
        left < start
          ? left
          : right > start + scroller.clientWidth
            ? right - scroller.clientWidth
            : start,
      ),
    );
  };

  useLayoutEffect(() => {
    const scroller = viewport.current;
    const track = content.current;
    const marker = indicator.current;
    if (!scroller || !track || !marker) return;
    const measure = (resizedViewport = false) => {
      const selected = buttons.current.get(value);
      if (!selected) return;
      const previous = position.current;
      const changed = lastValue.current !== value;
      const shared =
        transition?.startedAt !== lastTransition.current
          ? transition
          : undefined;
      const elapsed = transition ? Date.now() - transition.startedAt : Infinity;
      const waiting = transition?.ready === false;
      const replay = !!shared && (waiting || (elapsed >= 0 && elapsed < 220));
      // Cached/native pages need the outgoing tab as their starting point.
      // A live control must continue from what is currently painted instead.
      const previousButton =
        replay && (waiting || !previous || !changed)
          ? buttons.current.get(shared.from)
          : undefined;
      const current = marker.getBoundingClientRect();
      const startScroll = shared?.scrollLeft ?? scroller.scrollLeft;
      // Native clears presentation metadata on the outgoing page. That is
      // not a selection: leave a manually scrolled-away tab where it is.
      if (!previous || changed || shared || resizedViewport)
        reveal(value, shared);
      const next = indicatorPosition(selected);
      lastValue.current = value;
      lastTransition.current = transition?.startedAt;
      if (previous && samePosition(previous, next) && !replay) return;
      const trackBox = track.getBoundingClientRect();
      const source = previousButton && indicatorPosition(previousButton);
      const from = source
        ? indicatorStyle({
            ...source,
            x: source.x + scroller.scrollLeft - startScroll,
          })
        : indicatorStyle({
            x: current.left - trackBox.left,
            y: current.top - trackBox.top,
            width: current.width,
            height: current.height,
          });
      const shouldAnimate =
        (previous && changed) ||
        previousButton ||
        (waiting && animation.current?.playState === "paused");
      animation.current?.cancel();
      const target = indicatorStyle(next);
      Object.assign(marker.style, target);
      root.current?.setAttribute("data-positioned", "");
      position.current = next;
      if (
        shouldAnimate &&
        !matchMedia("(prefers-reduced-motion: reduce)").matches
      ) {
        animation.current = marker.animate([from, target], {
          duration: 220,
          easing: "cubic-bezier(0.2, 0.8, 0.2, 1)",
        });
        // Native prepares cached pages behind the outgoing page. Hold the
        // first frame until presentation instead of skipping elapsed time.
        if (waiting) animation.current.pause();
      }
    };
    measure();
    let measuredWidth = scroller.clientWidth;
    const resize = new ResizeObserver(() => {
      const resizedViewport = measuredWidth !== scroller.clientWidth;
      measuredWidth = scroller.clientWidth;
      measure(resizedViewport);
    });
    resize.observe(scroller);
    resize.observe(track);
    for (const button of buttons.current.values()) resize.observe(button);
    return () => resize.disconnect();
  }, [value, transition?.startedAt, transition?.ready, lastOption]);

  useLayoutEffect(() => {
    if (
      transition?.ready !== false &&
      animation.current?.playState === "paused"
    )
      animation.current.play();
  }, [transition?.ready, transition?.startedAt]);

  useEffect(
    () => () => {
      animation.current?.cancel();
    },
    [],
  );
  useEffect(() => {
    const scroller = viewport.current;
    if (!scroller) return;
    const wheel = (event: WheelEvent) => {
      if (
        event.ctrlKey ||
        event.metaKey ||
        scroller.scrollWidth <= scroller.clientWidth
      )
        return;
      const delta =
        Math.abs(event.deltaX) > Math.abs(event.deltaY)
          ? event.deltaX
          : event.deltaY;
      if (!delta) return;
      const unit =
        event.deltaMode === WheelEvent.DOM_DELTA_LINE
          ? 16
          : event.deltaMode === WheelEvent.DOM_DELTA_PAGE
            ? scroller.clientWidth
            : 1;
      event.preventDefault();
      scroller.scrollLeft += delta * unit;
    };
    scroller.addEventListener("wheel", wheel, { passive: false });
    return () => scroller.removeEventListener("wheel", wheel);
  }, []);

  return (
    <Container
      ref={(node: HTMLElement | null) => {
        root.current = node;
      }}
      className={`segmented-tabs ${className}`}
      role={navigation ? undefined : "tablist"}
      aria-label={label}
    >
      <div
        ref={viewport}
        className={`segmented-tabs-viewport ${trackClassName}`}
        onDragStart={(event) => event.preventDefault()}
      >
        <div ref={content} className="segmented-tabs-content">
          <span
            ref={indicator}
            className="segmented-tabs-indicator"
            aria-hidden="true"
          />
          {options.map((option) => (
            <button
              key={option.value}
              ref={(button) => {
                if (button) buttons.current.set(option.value, button);
                else buttons.current.delete(option.value);
              }}
              type="button"
              className={`segmented-tab ${option.value === value ? "selected" : ""} ${option.className ?? ""}`.trimEnd()}
              data-state={option.state}
              id={option.id}
              role={navigation || option.action ? undefined : "tab"}
              aria-controls={option.controls}
              aria-selected={
                navigation || option.action ? undefined : option.value === value
              }
              aria-current={
                navigation && option.value === value ? "page" : undefined
              }
              title={option.title}
              aria-label={option.accessibleLabel}
              tabIndex={option.action || option.value === value ? 0 : -1}
              disabled={option.disabled}
              onPointerDown={(event) => {
                mousePress.current = null;
                if (event.pointerType !== "mouse" || event.button !== 0) return;
                mousePress.current = {
                  pointerId: event.pointerId,
                  x: event.clientX,
                  y: event.clientY,
                  moved: false,
                };
                // Names/status can refresh between press and release. Keep
                // the click on the pressed tab even if its layout moves.
                event.currentTarget.setPointerCapture(event.pointerId);
              }}
              onPointerMove={(event) => {
                const press = mousePress.current;
                if (
                  press?.pointerId === event.pointerId &&
                  (event.buttons & 1) !== 0 &&
                  Math.hypot(event.clientX - press.x, event.clientY - press.y) >
                    5
                )
                  press.moved = true;
              }}
              onPointerCancel={() => {
                mousePress.current = null;
              }}
              onMouseDown={(event) => {
                if (event.button !== 0) return;
                // Native focus scrolling must not move a clipped tab between
                // mousedown and click, changing which tab is under the pointer.
                event.preventDefault();
                event.currentTarget.focus({ preventScroll: true });
              }}
              onClick={(event) => {
                const press = mousePress.current;
                mousePress.current = null;
                if (event.detail > 0 && press?.moved) return;
                const scrollLeft = viewport.current?.scrollLeft || 0;
                if (option.action) option.action();
                else {
                  if (option.value === value) reveal(option.value);
                  if (option.value !== value || option.activateCurrent)
                    onChange(option.value, scrollLeft);
                }
              }}
              onKeyDown={(event) => {
                if (
                  option.action ||
                  event.altKey ||
                  event.ctrlKey ||
                  event.metaKey
                )
                  return;
                const available = options.filter(
                  (item) => !item.disabled && !item.action,
                );
                const at = available.indexOf(option);
                const direction =
                  getComputedStyle(event.currentTarget).direction === "rtl"
                    ? -1
                    : 1;
                const next =
                  event.key === "Home"
                    ? 0
                    : event.key === "End"
                      ? available.length - 1
                      : event.key === "ArrowLeft"
                        ? (at - direction + available.length) % available.length
                        : event.key === "ArrowRight"
                          ? (at + direction + available.length) %
                            available.length
                          : -1;
                if (next < 0 || !available[next]) return;
                event.preventDefault();
                const button = buttons.current.get(available[next].value);
                button?.focus({ preventScroll: true });
                const scrollLeft = viewport.current?.scrollLeft || 0;
                if (available[next].value !== value)
                  onChange(available[next].value, scrollLeft);
                else reveal(available[next].value);
              }}
            >
              {option.icon}
              <span className="segmented-tab-label">{option.label}</span>
            </button>
          ))}
          {trailing && (
            <div ref={trailingAction} className="segmented-tabs-trailing">
              {trailing}
            </div>
          )}
        </div>
      </div>
    </Container>
  );
}

type IndicatorPosition = {
  x: number;
  y: number;
  width: number;
  height: number;
};

function indicatorPosition(button: HTMLElement): IndicatorPosition {
  const box = button.getBoundingClientRect();
  const parent = button.offsetParent?.getBoundingClientRect();
  return {
    x: box.left - (parent?.left ?? 0),
    y: box.top - (parent?.top ?? 0),
    width: box.width,
    height: box.height,
  };
}

function indicatorStyle(position: IndicatorPosition) {
  return {
    transform: `translate3d(${position.x}px, ${position.y}px, 0)`,
    width: `${position.width}px`,
    height: `${position.height}px`,
  };
}

function samePosition(a: IndicatorPosition, b: IndicatorPosition) {
  return (
    Math.abs(a.x - b.x) < 0.1 &&
    Math.abs(a.y - b.y) < 0.1 &&
    Math.abs(a.width - b.width) < 0.1 &&
    Math.abs(a.height - b.height) < 0.1
  );
}
