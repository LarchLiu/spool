import { useLayoutEffect, useMemo, useRef, useSyncExternalStore } from "react";
import type { PostRenderPhase } from "@pierre/diffs";
import { codeFontSize, resolveCodeTheme } from "./code-presentation";
import { codeThemePalette, codeTokenColor } from "./code-highlight";
import {
  composerBorderColor,
  derivedComposerColors,
  derivedIUIColors,
  derivedPeopleColors,
} from "./derived-iui-palette";
import {
  browserAppearanceChannel,
  createAppearancePreferences,
  readingWidthEnabled,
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
import { createThemeLibraryForSurface } from "./theme-library-runtime";
import {
  appearanceWithThemeLibrary,
  type ThemeLibraryStore,
} from "./theme-library";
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
          selectSavedTheme:
            window.location.pathname === "/desktop.html"
              ? (record) =>
                  settingsCall<StoredAppearance>("ApplySavedTheme", record.id)
              : undefined,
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
  library?: ThemeLibraryStore,
) {
  const ownsLibrary = !library;
  const localLibrary = library ?? createThemeLibraryForSurface(surface);
  const resolver = new AppearanceRuntime();
  let system: AppearanceSystem = defaultAppearanceSystem;
  let theme: "light" | "dark" =
    surface.document.documentElement.dataset.theme === "dark"
      ? "dark"
      : "light";
  let snapshot: AppearanceSnapshot;
  let disposed = false;
  let appliedPaletteRevision = -1;
  let fontGeneration = 0;
  const listeners = new Set<() => void>();
  function refresh() {
    if (disposed) return;
    const root = surface.document.documentElement;
    const style = surface.getComputedStyle(root);
    const next = resolver.update({
      theme,
      textSize: typography.getSnapshot().textSize,
      preferences: appearanceWithThemeLibrary(
        store.getSnapshot().preferences,
        localLibrary.getSnapshot(),
      ),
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
        // Desktop 门控之前的 resolver 更新不代表色板已写入 DOM。
        if (appliedPaletteRevision !== next.paletteRevision) {
          appliedPaletteRevision = next.paletteRevision;
          const drawingColors = {
            ...next.palette.colors,
            ...derivedComposerColors(next.palette.colors, next.moreContrast),
            "--composer-border-color": composerBorderColor(
              next.palette,
              next.preferences.palette,
              next.moreContrast,
            ),
            ...derivedPeopleColors(next.palette.colors, next.moreContrast),
            ...derivedIUIColors(
              next.palette.colors,
              next.theme,
              next.moreContrast,
            ),
          };
          for (const [name, value] of Object.entries(drawingColors))
            root.style.setProperty(name, value);
          root.style.colorScheme = next.theme;
          root.dataset.appearanceThemeStyle = next.palette.base;
          root.dataset.appearancePaletteFallback = String(
            next.palette.fallback,
          );
          const themeColor = surface.document.querySelector?.(
            'meta[name="theme-color"]',
          );
          themeColor?.setAttribute("content", next.palette.colors["--surface"]);
        }
        root.dataset.appearanceDensity = next.preferences.layout.density;
        root.dataset.appearanceCorner = next.preferences.layout.corner_style;
        root.dataset.appearanceReadingFont =
          next.preferences.reading.reading_font;
        root.dataset.appearanceReadingSpacing =
          next.preferences.reading.reading_spacing;
        root.dataset.appearanceReadingWidth =
          next.preferences.reading.reading_width;
        // 保留限宽规则和旧偏好；统一中和会话、文档及其他正文的消费点。
        if (readingWidthEnabled)
          root.style.removeProperty("--chat-reading-width");
        else root.style.setProperty("--chat-reading-width", "100%");
        root.style.setProperty(
          "--presentation-code-font-size",
          `${codeFontSize(next.textSize, next.preferences.code.code_size) / 16}rem`,
        );
        const codeTone = resolveCodeTheme(
          next.preferences.code.code_theme,
          next.theme,
        );
        root.dataset.appearanceCodeTheme = next.preferences.code.code_theme === "theme" ? "theme" : codeTone;
        root.dataset.appearanceCodeTone = codeTone;
        root.style.setProperty("--presentation-code-color-scheme", codeTone);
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
  const stopLibrary = localLibrary.subscribe(refresh);
  const stopTypography = typography.subscribe(refresh);
  // normal 初值可能与默认值相同而不触发偏好发布，但仍须在门控解除后应用系统策略。
  const stopTypographyReady = isDesktopChat(surface)
    ? subscribeDesktopTypography(refresh, surface)
    : () => {};
  const stopSystem = subscribeAppearanceSystem(surface, (value) => {
    system = value;
    refresh();
  });
  // 原生 DOM 源码（例如纯正文 Wiki 的 Source 页）也需要完整亮暗色板。
  void codeThemePalette()
    .then((palette) => {
      if (disposed) return;
      for (const [name, value] of Object.entries(palette))
        surface.document.documentElement.style.setProperty(name, value);
    })
    .catch(() => {
      /* 高亮不可用时保留可读源码与当前界面配色。 */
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
      stopLibrary();
      if (ownsLibrary) localLibrary.destroy();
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
export function useCodeTheme(base?: "light" | "dark") {
  const snapshot = useAppearance();
  const choice = snapshot.preferences.code.code_theme;
  return resolveCodeTheme(choice, base ?? snapshot.theme);
}

type CodeThemeRenderer = {
  setThemeType(theme: "light" | "dark"): void;
};
type CodeThemeOptions = {
  unsafeCSS?: string;
  onPostRender?(
    node: HTMLElement,
    instance: CodeThemeRenderer,
    phase: PostRenderPhase,
  ): unknown;
};
/** 纯配色走绘制接口；同步保留 options，避免 React adapter 下次重建文本节点。 */
export function useCodeThemeOptions<T extends object>(
  options: T & CodeThemeOptions,
  base?: "light" | "dark",
) {
  const snapshot = useAppearance();
  const choice = snapshot.preferences.code.code_theme;
  const theme = resolveCodeTheme(choice, base ?? snapshot.theme);
  const followsTheme = choice === "theme";
  const follow = useRef(followsTheme);
  const instances = useRef(new Map<CodeThemeRenderer, HTMLElement>());
  const themed = useMemo(() => {
    const value = {
      ...options,
      themeType: theme,
      // Shadow DOM 不继承 scrollbar-width；复用宿主尺寸与配色，不改 renderer 的滚动容器。
      unsafeCSS: `${options.unsafeCSS ?? ""}
        :host, :where(*) { scrollbar-width: thin; scrollbar-color: var(--scrollbar-thumb) var(--scrollbar-track); }
        :where(*)::-webkit-scrollbar { width: var(--scrollbar-size); height: var(--scrollbar-size); }
        :where(*)::-webkit-scrollbar-track, :where(*)::-webkit-scrollbar-corner { background: var(--scrollbar-track); }
        :where(*)::-webkit-scrollbar-thumb { background: var(--scrollbar-thumb); border-radius: var(--scrollbar-radius); }
        :where(:focus-visible) { outline: var(--focus-outline-width, 0px) var(--focus-outline-style, none) var(--focus-ring) !important; outline-offset: -2px; }
        :host([data-code-theme="theme"]), :host([data-code-theme="theme"]) pre {
          --diffs-bg: var(--input) !important; --diffs-fg: var(--text) !important;
          --diffs-light-bg: var(--input) !important; --diffs-dark-bg: var(--input) !important;
          --diffs-light: var(--text) !important; --diffs-dark: var(--text) !important;
          --spool-code-default-light: var(--text); --spool-code-default-dark: var(--text);
          --diffs-fg-number-override: var(--muted); --diffs-bg-buffer-override: var(--soft);
          --diffs-bg-context-override: var(--input); --diffs-bg-context-gutter-override: var(--input);
          --diffs-bg-separator-override: var(--soft); --diffs-bg-selection-override: var(--selected);
          --diffs-bg-selection-number-override: var(--selected); --diffs-selection-number-fg: var(--color-primary);
        }
        :host([data-code-theme="theme"]) ::selection { background: var(--selected); }
        @media (forced-colors: active) {
          :host, :where(*) { scrollbar-color: auto; }
          :where(:focus-visible) { outline-color: Highlight !important; }
        }
      `,
      onPostRender(
        node: HTMLElement,
        instance: CodeThemeRenderer,
        phase: PostRenderPhase,
      ) {
        if (phase === "unmount") instances.current.delete(instance);
        else {
          instances.current.set(instance, node);
          if (follow.current) node.setAttribute("data-code-theme", "theme");
          else node.removeAttribute("data-code-theme");
          // 异步高亮完成时也使用最新主题，而非首次挂载的快照。
          instance.setThemeType(value.themeType);
          void codeThemePalette().then((palette) => {
            if (instances.current.get(instance) !== node) return;
            for (const token of node.shadowRoot?.querySelectorAll<HTMLElement>("span[style]") ?? []) {
              for (const mode of ["light", "dark"] as const) {
                const name = `--diffs-token-${mode}`, color = token.style.getPropertyValue(name).trim();
                if (/^#[\da-f]{6}$/i.test(color))
                  token.style.setProperty(name, codeTokenColor(color, palette[`--code-block-${mode}-fg`], mode));
              }
            }
          }).catch(() => { /* 高亮不可用时沿用已有源码色板。 */ });
        }
        return options.onPostRender?.(node, instance, phase);
      },
    };
    return value;
  }, [options]);
  useLayoutEffect(() => {
    // adapter 的子布局 effect 先运行；此处同时更新两边的主题才不会触发 forceRender。
    themed.themeType = theme;
    follow.current = followsTheme;
    for (const [instance, node] of instances.current) {
      if (followsTheme) node.setAttribute("data-code-theme", "theme");
      else node.removeAttribute("data-code-theme");
      instance.setThemeType(theme);
    }
  });
  return themed;
}
export function useAppearancePreferences() {
  const store = appearancePreferences();
  return useSyncExternalStore(
    store.subscribe,
    store.getSnapshot,
    store.getSnapshot,
  );
}
