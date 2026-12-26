import { documentAppearance } from "./appearance";

// 只接管当前控件主动发起的贴底滚动，不接管阅读位置或排版锚点恢复。
export function createLatestScroll(
  scroller: HTMLElement,
  appearance = documentAppearance(),
  completed: () => void = () => {},
) {
  let pending = false;
  let disposed = false;
  const atBottom = () =>
    scroller.scrollHeight - scroller.clientHeight - scroller.scrollTop < 1;
  const finish = () => {
    pending = false;
    scroller.scrollTo({ top: scroller.scrollHeight, behavior: "instant" });
    completed();
  };
  const stopAppearance = appearance.subscribe(() => {
    if (pending && appearance.getSnapshot().reduceMotion) finish();
  });
  const interrupted = () => {
    if (!pending) return;
    pending = false;
    // 用户开始操作后停止自有动画；后续减少动效不能将他们拉回底部。
    scroller.scrollTo({ top: scroller.scrollTop, behavior: "instant" });
  };
  const ended = (event: Event) => {
    if (event.target === scroller) pending = false;
  };
  const scrolled = () => {
    if (atBottom()) pending = false;
  };
  const events = ["wheel", "touchmove", "pointerdown", "keydown"] as const;
  for (const event of events)
    scroller.addEventListener(event, interrupted, { passive: true });
  scroller.addEventListener("scrollend", ended);
  scroller.addEventListener("scroll", scrolled);
  return {
    latest() {
      if (disposed) return;
      if (appearance.getSnapshot().reduceMotion) {
        finish();
      } else {
        pending = !atBottom();
        scroller.scrollTo({ top: scroller.scrollHeight, behavior: "smooth" });
      }
    },
    dispose() {
      if (disposed) return;
      interrupted();
      disposed = true;
      stopAppearance();
      for (const event of events)
        scroller.removeEventListener(event, interrupted);
      scroller.removeEventListener("scrollend", ended);
      scroller.removeEventListener("scroll", scrolled);
    },
  };
}
