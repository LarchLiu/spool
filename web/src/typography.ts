import { useSyncExternalStore, type ReactNode } from "react";
import {
  browserTypographyChannel,
  createTypographyPreferences,
  type StoredTypography,
} from "./typography-preferences";
import {
  desktopTypography,
  isDesktopChat,
  subscribeDesktopTypography,
} from "./runtime";
import { settingsCall } from "./settings-client";
import { updatePresentationLayout } from "./typography-layout";

let preferences: ReturnType<typeof createTypographyPreferences> | undefined;
let serverPreferences:
  ReturnType<typeof createTypographyPreferences> | undefined;
let fontGeneration = 0;
let extraEnvironment = "";
let layoutEnvironment = "";
let appearanceTypography = "";
let appearanceLayout = "";
export function notifyAppearanceEnvironment(
  typography: string,
  layout: string,
  apply: () => void = () => {},
  target?: {
    surface: Window;
    preferences: ReturnType<typeof createTypographyPreferences>;
  },
) {
  // 独立文档或偏好实例不能转回全局 Window 和 typography singleton。
  if (
    target &&
    (typeof window === "undefined" ||
      target.surface !== window ||
      target.preferences !== preferences)
  ) {
    const { surface } = target;
    if (isDesktopChat(surface) && !desktopTypography(surface)) return;
    const root = surface.document.documentElement;
    const mode = target.preferences.getSnapshot().textSize;
    updatePresentationLayout(
      typography,
      layout,
      () => {
        root.dataset.textSize = mode;
        apply();
      },
      surface,
    );
    return;
  }
  appearanceTypography = typography;
  appearanceLayout = layout;
  notifyTypographyEnvironment(undefined, undefined, apply);
}
export function notifyTypographyEnvironment(
  extra?: string,
  layoutExtra?: string,
  apply: () => void = () => {},
) {
  if (extra !== undefined) extraEnvironment = extra;
  if (layoutExtra !== undefined) layoutEnvironment = layoutExtra;
  if (
    !preferences ||
    typeof document === "undefined" ||
    (isDesktopChat() && !desktopTypography())
  )
    return;
  const root = document.documentElement;
  const style = getComputedStyle(root);
  const mode = preferences.getSnapshot().textSize;
  const signature = JSON.stringify([
    mode,
    root.lang,
    style.fontFamily,
    style.fontSize,
    style.fontWeight,
    style.lineHeight,
    style.letterSpacing,
    window.devicePixelRatio,
    fontGeneration,
    extraEnvironment,
    appearanceTypography,
  ]);
  const layoutSignature = JSON.stringify([
    window.innerWidth,
    layoutEnvironment,
    appearanceLayout,
  ]);
  updatePresentationLayout(signature, layoutSignature, () => {
    root.dataset.textSize = mode;
    apply();
  });
}
export function typographyPreferences() {
  if (preferences) return preferences;
  if (typeof window === "undefined") {
    return (serverPreferences ??= createTypographyPreferences({
      read: () => undefined,
      subscribe: () => () => {},
    }));
  }
  if (isDesktopChat()) {
    // Desktop 不读取浏览器字号。仅私有设置页能调用写桥，宿主再次校验权限。
    const settingsPage = window.location.pathname === "/desktop.html";
    preferences = createTypographyPreferences({
      read: () => desktopTypography(),
      write: settingsPage
        ? (mode) => settingsCall<StoredTypography>("SetTypography", mode)
        : undefined,
      subscribe: (refresh) => {
        const stop = subscribeDesktopTypography(refresh);
        window.addEventListener("pageshow", refresh);
        window.addEventListener("focus", refresh);
        const visible = () => {
          if (document.visibilityState !== "hidden") refresh();
        };
        document.addEventListener("visibilitychange", visible);
        return () => {
          stop();
          window.removeEventListener("pageshow", refresh);
          window.removeEventListener("focus", refresh);
          document.removeEventListener("visibilitychange", visible);
        };
      },
    });
  } else
    preferences = createTypographyPreferences(browserTypographyChannel(window));
  preferences.subscribe(() => notifyTypographyEnvironment());
  notifyTypographyEnvironment();
  window.addEventListener("resize", () => notifyTypographyEnvironment());
  window.addEventListener("focus", () => notifyTypographyEnvironment());
  window.addEventListener("pageshow", () => notifyTypographyEnvironment());
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState !== "hidden") notifyTypographyEnvironment();
  });
  document.fonts?.addEventListener("loadingdone", () => {
    fontGeneration++;
    notifyTypographyEnvironment();
  });
  return preferences;
}
function typographyReady() {
  return !isDesktopChat() || desktopTypography() !== undefined;
}
// 宿主事件可能晚于页面脚本加载；取得权威初值后才挂载可测量的内容。
// 不读取浏览器存储、不调用写桥，也不增加原生页面权限。
export function TypographyReady({ children }: { children: ReactNode }) {
  const ready = useSyncExternalStore(
    subscribeDesktopTypography,
    typographyReady,
    typographyReady,
  );
  if (!ready) return null;
  typographyPreferences();
  // normal 初值可能与入口的默认快照相同，仍需在首次挂载前应用权威模式。
  notifyTypographyEnvironment();
  return children;
}
export function useTypographyPreferences() {
  const store = typographyPreferences();
  return useSyncExternalStore(
    store.subscribe,
    store.getSnapshot,
    store.getSnapshot,
  );
}
