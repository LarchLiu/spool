import { useEffect, type RefObject } from "react";
import {
  cancelTypographyScroll,
  protectTypographyScroll,
} from "./typography-layout";

/** 将域内滚动面板登记到已有窗口布局批次，不建立第二套协调器。
 * 业务导航与输入会取消待执行的阅读位置校正。 */
export function useDomainPresentationScroll(
  root: RefObject<HTMLElement | null>,
  selector: string,
  identity: string,
) {
  useEffect(() => {
    const surface = root.current;
    if (!surface) return;
    const panes = [
      ...(surface.matches(selector) ? [surface] : []),
      ...surface.querySelectorAll<HTMLElement>(selector),
    ];
    const stops = panes.map((pane) =>
      protectTypographyScroll(
        pane,
        () => false,
        () =>
          root.current === surface &&
          surface.contains(pane) &&
          !pane.closest("[hidden]"),
      ),
    );
    const cancel = () => panes.forEach(cancelTypographyScroll);
    const events = [
      "pointerdown",
      "keydown",
      "input",
      "change",
      "dragstart",
    ] as const;
    for (const event of events) surface.addEventListener(event, cancel, true);
    return () => {
      cancel();
      stops.forEach((stop) => stop());
      for (const event of events)
        surface.removeEventListener(event, cancel, true);
    };
  }, [root, selector, identity]);
}
