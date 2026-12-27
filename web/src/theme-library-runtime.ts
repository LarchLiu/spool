import {
  browserThemeLibraryChannel,
  createThemeLibrary,
  type StoredThemeLibrary,
  type ThemeLibraryStore,
} from "./theme-library";
import {
  desktopThemeLibrary,
  isDesktopChat,
  subscribeDesktopThemeLibrary,
} from "./runtime";
import { settingsCall } from "./settings-client";

let instance: ThemeLibraryStore | undefined;
let server: ThemeLibraryStore | undefined;
export function themeLibrary(): ThemeLibraryStore {
  if (typeof window === "undefined")
    return (server ??= createThemeLibrary({
      read: () => undefined,
      subscribe: () => () => {},
    }));
  if (instance) return instance;
  return (instance = createThemeLibraryForSurface(window));
}

// 独立文档拥有自己的通道和订阅，不能偷读全局窗口或其 Relay 路径。
export function createThemeLibraryForSurface(
  surface: Window,
): ThemeLibraryStore {
  if (!isDesktopChat(surface))
    return createThemeLibrary(browserThemeLibraryChannel(surface));
  const writable =
    typeof window !== "undefined" &&
    Object.is(surface, window) &&
    surface.location?.pathname === "/desktop.html";
  return createThemeLibrary({
    read: () => desktopThemeLibrary(surface),
    reload: writable
      ? () => settingsCall<StoredThemeLibrary>("ThemeLibrary")
      : undefined,
    write: writable
      ? (command) => {
          switch (command.kind) {
            case "create":
              return settingsCall<StoredThemeLibrary>(
                "CreateTheme",
                command.theme,
              );
            case "rename":
              return settingsCall<StoredThemeLibrary>(
                "RenameTheme",
                command.id,
                command.name,
                command.expectedRevision,
              );
            case "duplicate":
              return settingsCall<StoredThemeLibrary>(
                "DuplicateTheme",
                command.id,
                command.expectedRevision,
              );
            case "remove":
              return settingsCall<StoredThemeLibrary>(
                "RemoveTheme",
                command.id,
                command.expectedRevision,
              );
          }
        }
      : undefined,
    subscribe(refresh) {
      const stop = subscribeDesktopThemeLibrary(refresh, surface);
      const visible = () => {
        if (surface.document.visibilityState !== "hidden") refresh();
      };
      surface.addEventListener("focus", refresh);
      surface.addEventListener("pageshow", refresh);
      surface.document.addEventListener("visibilitychange", visible);
      return () => {
        stop();
        surface.removeEventListener("focus", refresh);
        surface.removeEventListener("pageshow", refresh);
        surface.document.removeEventListener("visibilitychange", visible);
      };
    },
  });
}
