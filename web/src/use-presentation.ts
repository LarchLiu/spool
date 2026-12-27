import {
  useEffect,
  useLayoutEffect,
  useMemo,
  useState,
  useSyncExternalStore,
} from "react";
import { setAPILanguage } from "./api";
import { useAppearance, notifyAppearanceTheme } from "./appearance";
import {
  useTypographyPreferences,
  notifyTypographyEnvironment,
} from "./typography";
import { translator } from "./i18n";
import {
  resolveLanguage,
  resolveTheme,
  type UIPreferences,
} from "./preferences";
import {
  chatPreferences,
  desktopLocale,
  desktopTheme,
  subscribeDesktopLocale,
  subscribeDesktopTheme,
} from "./runtime";

export function usePresentation(preferences: UIPreferences) {
  const typography = useTypographyPreferences();
  const appearance = useAppearance();
  const nativeLocale = useSyncExternalStore(
    subscribeDesktopLocale,
    desktopLocale,
    () => undefined,
  );
  const nativeTheme = useSyncExternalStore(
    subscribeDesktopTheme,
    desktopTheme,
    () => undefined,
  );
  const effective = chatPreferences(preferences, nativeLocale);
  const [systemDark, setSystemDark] = useState(
    () => matchMedia("(prefers-color-scheme: dark)").matches,
  );
  const [systemLanguages, setSystemLanguages] = useState(
    () => navigator.languages,
  );
  useEffect(() => {
    const media = matchMedia("(prefers-color-scheme: dark)");
    const themeChanged = () => setSystemDark(media.matches);
    const languageChanged = () => setSystemLanguages([...navigator.languages]);
    media.addEventListener("change", themeChanged);
    themeChanged();
    window.addEventListener("languagechange", languageChanged);
    return () => {
      media.removeEventListener("change", themeChanged);
      window.removeEventListener("languagechange", languageChanged);
    };
  }, []);
  const locale = resolveLanguage(effective.language, systemLanguages);
  const theme = nativeTheme ?? resolveTheme(effective.theme, systemDark);
  const t = useMemo(() => translator(locale), [locale]);
  // Updating the request locale during render also covers requests from sibling
  // effects in the same frame, rather than waiting for a later effect.
  setAPILanguage(locale);
  useLayoutEffect(() => {
    document.documentElement.dataset.theme = theme;
    document.documentElement.lang = locale;
    notifyAppearanceTheme(theme);
    notifyTypographyEnvironment();
    // theme-color 由外观运行时按有效色板发布，不能在这里覆回经典亮暗值。
  }, [theme, locale]);
  return { locale, theme, t, typography, appearance };
}
