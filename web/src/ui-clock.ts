import { useSyncExternalStore } from "react";
import {
  desktopSessionForeground,
  isRemoteDesktopChat,
  subscribeDesktopSessionForeground,
} from "./runtime.js";

function createClock(period: number, onRefresh?: () => void) {
  let time = Date.now();
  let timer: ReturnType<typeof setInterval> | undefined;
  const listeners = new Set<() => void>();
  function tick() {
    time = Date.now();
    for (const listener of listeners) listener();
  }
  function stop() {
    clearInterval(timer);
    timer = undefined;
  }
  let unsubscribeDesktop: (() => void) | undefined;
  function refresh() {
    // The native foreground signal is only sent to remote server views.
    if (document.visibilityState === "hidden" ||
        (isRemoteDesktopChat() && desktopSessionForeground() === false)) {
      stop();
      return;
    }
    onRefresh?.();
    tick();
    if (listeners.size) timer ??= setInterval(tick, period);
  }
  return {
    refresh,
    subscribe(listener: () => void) {
      listeners.add(listener);
      if (listeners.size === 1) {
        time = Date.now();
        document.addEventListener("visibilitychange", refresh);
        window.addEventListener("focus", refresh);
        if (isRemoteDesktopChat())
          unsubscribeDesktop = subscribeDesktopSessionForeground(refresh);
        refresh();
      }
      return () => {
        listeners.delete(listener);
        if (!listeners.size) {
          stop();
          document.removeEventListener("visibilitychange", refresh);
          window.removeEventListener("focus", refresh);
          unsubscribeDesktop?.();
          unsubscribeDesktop = undefined;
        }
      };
    },
    now: () => listeners.size ? time : Date.now(),
  };
}

export const secondClock = createClock(1000);

let zoneMinute: number | undefined;
let timeZone: string;

export const minuteClock = createClock(60_000, () => {
  // An OS time zone change can occur without changing the UTC minute.
  zoneMinute = undefined;
});

export function localTimeZone(now: number) {
  const minute = Math.floor(now / 60_000);
  if (minute !== zoneMinute) {
    timeZone = new Intl.DateTimeFormat().resolvedOptions().timeZone;
    zoneMinute = minute;
  }
  return timeZone;
}

const noopSubscribe = () => () => {};

// Subscribe to a stable display value, not the tick itself. Reuse object values
// when their displayed contents have not changed.
export function useClockLabel<T>(
  clock: ReturnType<typeof createClock>,
  label: (now: number) => T,
  active = true,
): T {
  return useSyncExternalStore(
    active ? clock.subscribe : noopSubscribe,
    () => label(clock.now()),
    () => label(Date.now()),
  );
}
