import {
  type AppearancePreferences,
  defaultAppearance,
  readingWidthEnabled,
} from "./appearance-preferences";
import type { TextSize } from "./generated/typography";
import { resolveThemePalette, type ThemePalette } from "./theme-palette";

export type AppearanceSystem = Readonly<{
  moreContrast: boolean;
  reduceMotion: boolean;
  reduceTransparency: boolean;
  forcedColors: boolean;
}>;
export const defaultAppearanceSystem: AppearanceSystem = Object.freeze({
  moreContrast: false,
  reduceMotion: false,
  reduceTransparency: false,
  forcedColors: false,
});
export type AppearanceInput = Readonly<{
  theme: "light" | "dark";
  textSize: TextSize;
  preferences: AppearancePreferences;
  system: AppearanceSystem;
  typographyEnvironment?: string;
  layoutEnvironment?: string;
}>;
export type AppearanceSnapshot = AppearanceInput &
  Readonly<{
    moreContrast: boolean;
    reduceMotion: boolean;
    reduceTransparency: boolean;
    palette: ThemePalette;
    paletteRevision: number;
    typographyRevision: number;
    layoutRevision: number;
    changes: Readonly<{
      palette: boolean;
      typography: boolean;
      layout: boolean;
      shape: boolean;
      motion: boolean;
    }>;
  }>;
export function appearanceSignatures(input: AppearanceInput) {
  const { preferences: p, system, theme, textSize } = input;
  const moreContrast =
    system.moreContrast || p.accessibility.contrast === "more";
  const reduceMotion =
    system.reduceMotion || p.accessibility.motion === "reduce";
  const reduceTransparency =
    system.reduceTransparency || p.accessibility.transparency === "reduce";
  return {
    moreContrast,
    reduceMotion,
    reduceTransparency,
    palette: JSON.stringify([
      theme,
      p.palette,
      p.layout.bubble_style,
      p.code.code_theme,
      moreContrast,
      reduceTransparency,
      system.forcedColors,
    ]),
    typography: JSON.stringify([
      textSize,
      p.reading.reading_font,
      p.reading.reading_spacing,
      p.code.code_size,
      input.typographyEnvironment,
    ]),
    layout: JSON.stringify([
      readingWidthEnabled ? p.reading.reading_width : "",
      p.layout.density,
      input.layoutEnvironment,
    ]),
    shape: p.layout.corner_style,
    motion: String(reduceMotion),
  };
}
// 同一提交先合成最终只读视图，再发布分类变化，不让纯配色使文字度量失效。
export class AppearanceRuntime {
  private signatures?: ReturnType<typeof appearanceSignatures>;
  private snapshot?: AppearanceSnapshot;
  update(input: AppearanceInput): AppearanceSnapshot {
    const next = appearanceSignatures(input);
    const changes = Object.freeze({
      palette: this.signatures?.palette !== next.palette,
      typography: this.signatures?.typography !== next.typography,
      layout: this.signatures?.layout !== next.layout,
      shape: this.signatures?.shape !== next.shape,
      motion: this.signatures?.motion !== next.motion,
    });
    if (
      this.snapshot &&
      JSON.stringify(this.snapshot.preferences) ===
        JSON.stringify(input.preferences) &&
      this.snapshot.theme === input.theme &&
      this.snapshot.textSize === input.textSize &&
      this.snapshot.typographyEnvironment === input.typographyEnvironment &&
      this.snapshot.layoutEnvironment === input.layoutEnvironment &&
      JSON.stringify(this.snapshot.system) === JSON.stringify(input.system)
    )
      return this.snapshot;
    this.snapshot = Object.freeze({
      ...input,
      system: Object.freeze({ ...input.system }),
      moreContrast: next.moreContrast,
      reduceMotion: next.reduceMotion,
      reduceTransparency: next.reduceTransparency,
      palette:
        changes.palette || !this.snapshot
          ? resolveThemePalette(input.preferences.palette, input.theme, next)
          : this.snapshot.palette,
      paletteRevision:
        (this.snapshot?.paletteRevision ?? 0) + Number(changes.palette),
      typographyRevision:
        (this.snapshot?.typographyRevision ?? 0) + Number(changes.typography),
      layoutRevision:
        (this.snapshot?.layoutRevision ?? 0) + Number(changes.layout),
      changes,
    });
    this.signatures = next;
    return this.snapshot;
  }
}
export function defaultAppearanceInput(): AppearanceInput {
  return {
    theme: "light",
    textSize: "normal",
    preferences: defaultAppearance,
    system: defaultAppearanceSystem,
  };
}
export const appearanceMediaQueries = {
  moreContrast: "(prefers-contrast: more)",
  reduceMotion: "(prefers-reduced-motion: reduce)",
  reduceTransparency: "(prefers-reduced-transparency: reduce)",
  forcedColors: "(forced-colors: active)",
} as const;
export function subscribeAppearanceSystem(
  surface: Pick<
    Window,
    "matchMedia" | "addEventListener" | "removeEventListener" | "document"
  >,
  listener: (system: AppearanceSystem) => void,
) {
  const media = Object.entries(appearanceMediaQueries).map(
    ([key, query]) => [key, surface.matchMedia(query)] as const,
  );
  const refresh = () =>
    listener(
      Object.freeze(
        Object.fromEntries(
          media.map(([key, value]) => [key, value.matches]),
        ) as AppearanceSystem,
      ),
    );
  const visible = () => {
    if (surface.document.visibilityState !== "hidden") refresh();
  };
  media.forEach(([, value]) => value.addEventListener("change", refresh));
  surface.addEventListener("focus", refresh);
  surface.addEventListener("pageshow", refresh);
  surface.document.addEventListener("visibilitychange", visible);
  refresh();
  return () => {
    media.forEach(([, value]) => value.removeEventListener("change", refresh));
    surface.removeEventListener("focus", refresh);
    surface.removeEventListener("pageshow", refresh);
    surface.document.removeEventListener("visibilitychange", visible);
  };
}
