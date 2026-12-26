import { useSyncExternalStore } from "react";
import {
  browserAppearanceChannel,
  createAppearancePreferences,
  type StoredAppearance,
} from "./appearance-preferences";
import {
  AppearanceRuntime,
  appearanceSignatures,
  defaultAppearanceInput,
  defaultAppearanceSystem,
  subscribeAppearanceSystem,
  type AppearanceSnapshot,
  type AppearanceSystem,
} from "./appearance-state";
import {
  desktopAppearancePreferences,
  isDesktopChat,
  subscribeDesktopAppearancePreferences,
  subscribeDesktopTypography,
} from "./runtime";
import { settingsCall } from "./settings-client";
import {
  typographyPreferences,
  notifyAppearanceEnvironment,
} from "./typography";

let preferences: ReturnType<typeof createAppearancePreferences> | undefined;
let serverPreferences:
  ReturnType<typeof createAppearancePreferences> | undefined;
export function appearancePreferences() {
  if (preferences) return preferences;
  if (typeof window === "undefined")
    return (serverPreferences ??= createAppearancePreferences({
      read: () => undefined,
      subscribe: () => () => {},
    }));
  preferences = createAppearancePreferences(
    isDesktopChat()
      ? {
          read: () => desktopAppearancePreferences(),
          write:
            window.location.pathname === "/desktop.html"
              ? (group, patch) =>
                  patch === null
                    ? settingsCall<StoredAppearance>("ResetAppearance", group)
                    : settingsCall<StoredAppearance>(
                        "UpdateAppearance",
                        group,
                        patch,
                      )
              : undefined,
          subscribe(refresh) {
            const stop = subscribeDesktopAppearancePreferences(refresh);
            const visible = () => {
              if (document.visibilityState !== "hidden") refresh();
            };
            window.addEventListener("focus", refresh);
            window.addEventListener("pageshow", refresh);
            document.addEventListener("visibilitychange", visible);
            return () => {
              stop();
              window.removeEventListener("focus", refresh);
              window.removeEventListener("pageshow", refresh);
              document.removeEventListener("visibilitychange", visible);
            };
          },
        }
      : browserAppearanceChannel(window),
  );
  return preferences;
}
const serverSnapshot = new AppearanceRuntime().update(defaultAppearanceInput());
let runtime: ReturnType<typeof createDocumentAppearance> | undefined;
export function createDocumentAppearance(
  surface: Window,
  store = appearancePreferences(),
  typography = typographyPreferences(),
) {
  const resolver = new AppearanceRuntime();
  let system: AppearanceSystem = defaultAppearanceSystem;
  let theme: "light" | "dark" =
    surface.document.documentElement.dataset.theme === "dark"
      ? "dark"
      : "light";
  let snapshot: AppearanceSnapshot;
  let disposed = false;
  let fontGeneration = 0;
  const listeners = new Set<() => void>();
  function refresh() {
    if (disposed) return;
    const root = surface.document.documentElement;
    const style = surface.getComputedStyle(root);
    const next = resolver.update({
      theme,
      textSize: typography.getSnapshot().textSize,
      preferences: store.getSnapshot().preferences,
      system,
      typographyEnvironment: JSON.stringify([
        root.lang,
        style.fontFamily,
        style.fontSize,
        style.fontWeight,
        style.lineHeight,
        style.letterSpacing,
        surface.devicePixelRatio,
        fontGeneration,
      ]),
      layoutEnvironment: JSON.stringify([
        surface.innerWidth,
        surface.innerHeight,
      ]),
    });
    const changed = next !== snapshot;
    snapshot = next;
    const signatures = appearanceSignatures(next);
    notifyAppearanceEnvironment(
      signatures.typography,
      signatures.layout,
      () => {
        const root = surface.document.documentElement;
        // 与字号在同一布局批次应用；纯配色、形状和动效不会增加度量版本。
        root.dataset.appearanceDensity = next.preferences.layout.density;
        root.dataset.appearanceCorner = next.preferences.layout.corner_style;
        root.dataset.appearanceReadingFont =
          next.preferences.reading.reading_font;
        root.dataset.appearanceReadingSpacing =
          next.preferences.reading.reading_spacing;
        root.dataset.appearanceReadingWidth =
          next.preferences.reading.reading_width;
        root.dataset.appearanceContrast = next.moreContrast ? "more" : "system";
        root.dataset.appearanceMotion = next.reduceMotion ? "reduce" : "system";
        root.dataset.appearanceTransparency = next.reduceTransparency
          ? "reduce"
          : "system";
        root.dataset.appearanceForcedColors = String(system.forcedColors);
      },
      { surface, preferences: typography },
    );
    if (changed) for (const listener of listeners) listener();
  }
  const fontsChanged = () => {
    fontGeneration++;
    refresh();
  };
  surface.addEventListener("resize", refresh);
  surface.document.fonts?.addEventListener("loadingdone", fontsChanged);
  const stopPreferences = store.subscribe(refresh);
  const stopTypography = typography.subscribe(refresh);
  // normal 初值可能与默认值相同而不触发偏好发布，但仍须在门控解除后应用系统策略。
  const stopTypographyReady = isDesktopChat(surface)
    ? subscribeDesktopTypography(refresh, surface)
    : () => {};
  const stopSystem = subscribeAppearanceSystem(surface, (value) => {
    system = value;
    refresh();
  });
  refresh();
  return {
    getSnapshot: () => snapshot,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    setTheme(value: "light" | "dark") {
      theme = value;
      refresh();
    },
    destroy() {
      disposed = true;
      stopPreferences();
      stopTypography();
      stopTypographyReady();
      stopSystem();
      surface.removeEventListener("resize", refresh);
      surface.document.fonts?.removeEventListener("loadingdone", fontsChanged);
      listeners.clear();
    },
  };
}
export function documentAppearance() {
  if (!runtime) runtime = createDocumentAppearance(window);
  return runtime;
}
export function notifyAppearanceTheme(theme: "light" | "dark") {
  if (typeof window !== "undefined") documentAppearance().setTheme(theme);
}
// JS 滚动同 CSS 策略一致；系统减少动效不能被应用默认值关闭。
export function presentationScrollBehavior(
  surface: Window = window,
): ScrollBehavior {
  return surface.document.documentElement.dataset.appearanceMotion ===
    "reduce" || surface.matchMedia("(prefers-reduced-motion: reduce)").matches
    ? "auto"
    : "smooth";
}
export function useAppearance() {
  const instance =
    typeof window === "undefined" ? undefined : documentAppearance();
  return useSyncExternalStore(
    instance?.subscribe ?? (() => () => {}),
    instance?.getSnapshot ?? (() => serverSnapshot),
    () => serverSnapshot,
  );
}
export function useAppearancePreferences() {
  const store = appearancePreferences();
  return useSyncExternalStore(
    store.subscribe,
    store.getSnapshot,
    store.getSnapshot,
  );
}
