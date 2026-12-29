import { appBasePath } from "./app-path";
import settingsSchema from "../../ui/appearance-settings.json";
import { validateThemePalette } from "./theme-palette";
import {
  readBrowserTheme,
  withBrowserThemeLibraryLock,
  type ThemeLibraryRecord,
} from "./theme-library";
import { parseThemeFile } from "./theme-file";

// 屏蔽只影响设置入口和呈现，不删除旧字段、枚举或已保存的数据。
export function appearanceFieldEnabled(group: string, field: string) {
  const setting = settingsSchema.groups
    .find((entry) => entry.id === group)
    ?.fields.find((entry) => entry.id === field) as
    { enabled?: boolean } | undefined;
  return !!setting && setting.enabled !== false;
}
export const readingWidthEnabled = appearanceFieldEnabled(
  "reading",
  "reading_width",
);

export const appearanceGroups = [
  "palette",
  "reading",
  "code",
  "layout",
  "accessibility",
] as const;
export type AppearanceGroup = (typeof appearanceGroups)[number];
export const themeStyles = [
  "spool",
  "paper",
  "mist",
  "forest",
  "graphite",
  "custom",
] as const;
export type ThemeStyle = (typeof themeStyles)[number];
export type ColorOverrides = Partial<
  Record<
    | "accent"
    | "background"
    | "sidebar"
    | "elevated"
    | "input"
    | "text"
    | "muted"
    | "border",
    string
  >
>;
export type CustomColors = {
  base: Exclude<ThemeStyle, "custom">;
  light?: ColorOverrides;
  dark?: ColorOverrides;
};
export type AppearancePreferences = Readonly<{
  version: 1;
  palette: Readonly<{
    theme_style: ThemeStyle;
    custom_colors?: CustomColors;
    active_theme_id?: string;
  }>;
  reading: Readonly<{
    reading_font: "system" | "serif";
    reading_spacing: "compact" | "normal" | "relaxed";
    reading_width: "narrow" | "normal" | "wide";
  }>;
  code: Readonly<{
    code_size: "smaller" | "inherit" | "larger";
    code_theme: "auto" | "theme" | "light" | "dark";
  }>;
  layout: Readonly<{
    density: "compact" | "normal" | "comfortable";
    bubble_style: "auto" | "neutral" | "tinted";
    corner_style: "subtle" | "normal" | "rounded";
  }>;
  accessibility: Readonly<{
    contrast: "system" | "more";
    motion: "system" | "reduce";
    transparency: "system" | "reduce";
  }>;
}>;
export type AppearancePatch = Record<string, unknown>;
const enums: Record<AppearanceGroup, Record<string, readonly string[]>> = {
  palette: { theme_style: themeStyles },
  reading: {
    reading_font: ["system", "serif"],
    reading_spacing: ["compact", "normal", "relaxed"],
    reading_width: ["narrow", "normal", "wide"],
  },
  code: {
    code_size: ["smaller", "inherit", "larger"],
    code_theme: ["auto", "theme", "light", "dark"],
  },
  layout: {
    density: ["compact", "normal", "comfortable"],
    bubble_style: ["auto", "neutral", "tinted"],
    corner_style: ["subtle", "normal", "rounded"],
  },
  accessibility: {
    contrast: ["system", "more"],
    motion: ["system", "reduce"],
    transparency: ["system", "reduce"],
  },
};
function freeze<T>(value: T): T {
  if (value && typeof value === "object") {
    Object.values(value).forEach(freeze);
    Object.freeze(value);
  }
  return value;
}
export const defaultAppearance = freeze<AppearancePreferences>({
  version: 1,
  palette: { theme_style: "spool" },
  reading: {
    reading_font: "system",
    reading_spacing: "normal",
    reading_width: "normal",
  },
  code: { code_size: "inherit", code_theme: "auto" },
  layout: { density: "normal", bubble_style: "auto", corner_style: "normal" },
  accessibility: {
    contrast: "system",
    motion: "system",
    transparency: "system",
  },
});
function object(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === "object" && !Array.isArray(value);
}
function colors(value: unknown): CustomColors {
  if (
    !object(value) ||
    !themeStyles
      .slice(0, 5)
      .includes(value.base as Exclude<ThemeStyle, "custom">) ||
    Object.keys(value).some((key) => !["base", "light", "dark"].includes(key))
  )
    throw new Error("非法自定义配色。");
  const result: CustomColors = { base: value.base as CustomColors["base"] };
  for (const variant of ["light", "dark"] as const) {
    if (!(variant in value)) continue;
    const overrides = value[variant];
    if (!object(overrides)) throw new Error("非法配色变体。");
    const clean: ColorOverrides = {};
    for (const [key, color] of Object.entries(overrides)) {
      if (
        ![
          "accent",
          "background",
          "sidebar",
          "elevated",
          "input",
          "text",
          "muted",
          "border",
        ].includes(key) ||
        typeof color !== "string" ||
        color.length !== 7 ||
        !/^#[0-9a-f]{6}$/i.test(color)
      )
        throw new Error("只接受不透明的 #RRGGBB 配色。");
      clean[key as keyof ColorOverrides] = color.toUpperCase();
    }
    result[variant] = clean;
  }
  return result;
}
function readColors(value: Record<string, unknown>): CustomColors {
  const result: CustomColors = {
    base: themeStyles.slice(0, 5).includes(value.base as CustomColors["base"])
      ? (value.base as CustomColors["base"])
      : "spool",
  };
  for (const variant of ["light", "dark"] as const) {
    if (!object(value[variant])) continue;
    const overrides: ColorOverrides = {};
    for (const [key, color] of Object.entries(value[variant])) {
      try {
        const parsed = colors({
          base: result.base,
          [variant]: { [key]: color },
        });
        Object.assign(overrides, parsed[variant]);
      } catch {
        /* 坏颜色只丢弃该角色，合法变体和其他角色保留。 */
      }
    }
    result[variant] = overrides;
  }
  return result;
}
export function validateAppearancePatch(
  group: AppearanceGroup,
  patch: unknown,
): AppearancePatch {
  if (!appearanceGroups.includes(group) || !object(patch))
    throw new Error("非法外观配置组。");
  const clean: AppearancePatch = {};
  for (const [key, value] of Object.entries(patch)) {
    if (group === "palette" && key === "custom_colors")
      clean[key] = value === null ? null : colors(value);
    else if (group === "palette" && key === "active_theme_id") {
      if (
        value !== null &&
        (typeof value !== "string" ||
          value.trim().length === 0 ||
          [...value].length > 128 ||
          /\p{Cc}/u.test(value))
      )
        throw new Error("非法本地主题标识。");
      clean[key] = value;
    } else if (typeof value === "string" && enums[group][key]?.includes(value))
      clean[key] = value;
    else throw new Error("非法外观字段：" + key);
  }
  if ("custom_colors" in clean && clean.active_theme_id != null)
    throw new Error("改色不能同时关联已保存主题。");
  return clean;
}
export function patchAppearance(
  preferences: AppearancePreferences,
  group: AppearanceGroup,
  patch: unknown,
): AppearancePreferences {
  const clean = validateAppearancePatch(group, patch);
  const next = { ...preferences[group], ...clean } as Record<string, unknown>;
  for (const key of ["custom_colors", "active_theme_id"])
    if (next[key] === null) delete next[key];
  if ("custom_colors" in clean) delete next.active_theme_id;
  return freeze({ ...preferences, [group]: next } as AppearancePreferences);
}
export function parseAppearance(value: unknown): {
  preferences: AppearancePreferences;
  readOnly: boolean;
} {
  if (object(value) && value.version !== undefined && value.version !== 1)
    return { preferences: defaultAppearance, readOnly: true };
  let preferences = defaultAppearance;
  if (object(value))
    for (const group of appearanceGroups) {
      if (!object(value[group])) continue;
      const parsed: Record<string, unknown> = { ...defaultAppearance[group] };
      // 读取不执行“改色取消主题引用”等写入动作，且不依赖 JSON 字段顺序。
      for (const [key, field] of Object.entries(value[group])) {
        try {
          if (group === "palette" && key === "custom_colors" && object(field)) {
            parsed[key] = readColors(field);
            continue;
          }
          const clean = validateAppearancePatch(group, { [key]: field });
          if (clean[key] !== null) parsed[key] = clean[key];
        } catch {
          /* 未知或损坏的字段只采用默认值。 */
        }
      }
      preferences = freeze({
        ...preferences,
        [group]: parsed,
      } as AppearancePreferences);
    }
  return { preferences, readOnly: false };
}
export const appearanceStorageKey = "spool.appearance.v1";
export function scopedAppearanceKey(group: AppearanceGroup, pathname?: string) {
  const base = appBasePath(pathname);
  return (base === "/" ? "" : base) + appearanceStorageKey + "." + group;
}
export type StoredAppearance = {
  preferences: unknown;
  sequence?: number;
  read_only?: boolean;
  read_only_groups?: readonly AppearanceGroup[];
};
export type AppearanceStatus =
  "saved" | "pending" | "page-only" | "failed" | "read-only";
export type AppearancePreferenceSnapshot = Readonly<{
  preferences: AppearancePreferences;
  status: AppearanceStatus;
  error: string;
  readOnlyGroups: readonly AppearanceGroup[];
}>;
// 已保存主题走专用原子通道；普通 patch 仍不能把任意配色关联到库 ID。
export function applySavedThemePalette(
  preferences: AppearancePreferences,
  record: ThemeLibraryRecord,
): AppearancePreferences {
  const theme = parseThemeFile(JSON.stringify(record.theme));
  validateAppearancePatch("palette", { active_theme_id: record.id });
  return freeze({
    ...preferences,
    palette: {
      theme_style: "custom",
      custom_colors: {
        base: theme.base,
        ...(theme.light === undefined ? {} : { light: theme.light }),
        ...(theme.dark === undefined ? {} : { dark: theme.dark }),
      },
      active_theme_id: record.id,
    },
  });
}
export type AppearanceChannel = {
  read: () => StoredAppearance | undefined;
  selectSavedTheme?: (
    record: ThemeLibraryRecord,
  ) => StoredAppearance | Promise<StoredAppearance>;
  write?: (
    group: AppearanceGroup,
    patch: AppearancePatch | null,
  ) => StoredAppearance | void | Promise<StoredAppearance | void>;
  subscribe: (refresh: () => void) => () => void;
  allowPageOnly?: boolean;
};
function validatePaletteUpdate(
  preferences: AppearancePreferences,
  patch: AppearancePatch | null,
) {
  if (
    patch === null ||
    (preferences.palette.theme_style !== "custom" &&
      patch.custom_colors == null)
  )
    return;
  // 保存自定义颜色时，即使尚未选用 custom 也必须检查其完整配色意图。
  const palette =
    patch.custom_colors != null
      ? { ...preferences.palette, theme_style: "custom" as const }
      : preferences.palette;
  if (
    validateThemePalette(palette, {
      moreContrast: preferences.accessibility.contrast === "more",
      reduceTransparency: preferences.accessibility.transparency === "reduce",
    }).some((variant) => variant.fallback)
  )
    throw new Error("配色未通过亮暗变体可读性检查，请调整冲突颜色后再应用。");
}
export function createAppearancePreferences(channel: AppearanceChannel) {
  let snapshot: AppearancePreferenceSnapshot = freeze({
    preferences: defaultAppearance,
    status: channel.write ? "saved" : "read-only",
    error: "",
    readOnlyGroups: [],
  });
  let saved = defaultAppearance;
  let sequence = -1;
  let requests = 0;
  let pending = false;
  let pageOnly = false;
  let disposed = false;
  let queue = Promise.resolve();
  let currentUpdate:
    | {
        group: AppearanceGroup;
        patch: AppearancePatch | null;
        operation: Promise<void>;
      }
    | undefined;
  let lockedGroups: readonly AppearanceGroup[] = [];
  const listeners = new Set<() => void>();
  const publish = (
    preferences: AppearancePreferences,
    status: AppearanceStatus,
    error = "",
    readOnlyGroups = lockedGroups,
  ) => {
    if (
      disposed ||
      JSON.stringify([preferences, status, error, readOnlyGroups]) ===
        JSON.stringify([
          snapshot.preferences,
          snapshot.status,
          snapshot.error,
          snapshot.readOnlyGroups,
        ])
    )
      return;
    snapshot = freeze({
      preferences,
      status,
      error,
      readOnlyGroups: [...readOnlyGroups],
    });
    for (const listener of listeners) listener();
  };
  function accept(value: StoredAppearance | undefined) {
    if (value?.sequence !== undefined) {
      if (
        !Number.isSafeInteger(value.sequence) ||
        value.sequence < 0 ||
        value.sequence <= sequence
      )
        return false;
      sequence = value.sequence;
    }
    const parsed = parseAppearance(value?.preferences);
    lockedGroups =
      value?.read_only || parsed.readOnly
        ? appearanceGroups
        : (value?.read_only_groups ?? []);
    const previous = saved;
    saved = parsed.preferences;
    for (const group of lockedGroups)
      saved = freeze({ ...saved, [group]: previous[group] });
    if (!pending)
      publish(
        saved,
        !channel.write || lockedGroups.length === appearanceGroups.length
          ? "read-only"
          : "saved",
        lockedGroups.length ? "较新版本的外观配置只读，未覆盖原数据。" : "",
      );
    return true;
  }
  function refresh() {
    try {
      const value = channel.read();
      pageOnly = false;
      accept(value);
    } catch {
      if (!pending) {
        pageOnly = !!channel.allowPageOnly;
        publish(
          pageOnly ? snapshot.preferences : saved,
          pageOnly ? "page-only" : "failed",
          "无法读取本地外观配置。",
        );
      }
    }
  }
  const stop = channel.subscribe(refresh);
  refresh();
  function update(
    group: AppearanceGroup,
    patch: AppearancePatch | null,
    selected?: ThemeLibraryRecord,
  ): Promise<void> {
    let clean: AppearancePatch | null;
    try {
      if (!appearanceGroups.includes(group))
        throw new Error("非法外观配置组。");
      clean = patch === null ? null : validateAppearancePatch(group, patch);
    } catch (error) {
      return Promise.reject(error);
    }
    if (disposed || !channel.write || (selected && !channel.selectSavedTheme))
      return Promise.reject(new Error("此外观配置只读。"));
    // 同一待保存请求共享真实结果，而非吞掉异常的串行调度队列。
    if (
      pending &&
      !selected &&
      currentUpdate?.group === group &&
      JSON.stringify(currentUpdate.patch) === JSON.stringify(clean)
    )
      return currentUpdate.operation;
    // 显式更新和恢复必须先复核权威值，不能把迟到的跨页事件当作无变化。
    if (!pending) refresh();
    if (snapshot.readOnlyGroups.includes(group))
      return Promise.reject(new Error("此外观配置只读。"));
    const next = selected
      ? applySavedThemePalette(snapshot.preferences, selected)
      : clean === null
        ? freeze({ ...snapshot.preferences, [group]: defaultAppearance[group] })
        : patchAppearance(snapshot.preferences, group, clean);
    if (
      !pending &&
      !selected &&
      JSON.stringify(next) === JSON.stringify(snapshot.preferences) &&
      snapshot.status !== "failed"
    )
      return queue;
    try {
      if (group === "palette") validatePaletteUpdate(next, clean);
    } catch (error) {
      return Promise.reject(error);
    }
    const id = ++requests;
    pending = true;
    const operation = queue.then(async () => {
      try {
        const result = selected
          ? await channel.selectSavedTheme!(selected)
          : await channel.write!(group, clean);
        if (result) accept(result);
        else
          saved =
            clean === null
              ? freeze({ ...saved, [group]: defaultAppearance[group] })
              : patchAppearance(saved, group, clean);
        pageOnly = false;
        if (id === requests) {
          pending = false;
          publish(
            saved,
            lockedGroups.length === appearanceGroups.length
              ? "read-only"
              : "saved",
            lockedGroups.length ? "较新版本的外观配置只读，未覆盖原数据。" : "",
          );
        }
      } catch (error) {
        if (selected) pageOnly = false;
        if (id === requests) {
          pending = false;
          publish(
            pageOnly ? next : saved,
            pageOnly ? "page-only" : "failed",
            pageOnly
              ? "存储不可用，外观仅本页生效。"
              : "外观保存失败，已恢复最后成功值。",
          );
        }
        if (!pageOnly) throw error;
      }
    });
    queue = operation.catch(() => {});
    currentUpdate = selected ? undefined : { group, patch: clean, operation };
    publish(next, "pending");
    return operation;
  }
  return {
    getSnapshot: () => snapshot,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    update,
    selectSavedTheme: (record: ThemeLibraryRecord) =>
      update("palette", { theme_style: "custom" }, record),
    reset: (group: AppearanceGroup) => update(group, null),
    refresh,
    destroy() {
      disposed = true;
      stop();
      listeners.clear();
    },
  };
}
export function browserAppearanceChannel(surface: Window): AppearanceChannel {
  let storage: Storage | undefined;
  try {
    storage = surface.localStorage;
  } catch {
    /* 禁用存储时只允许明确的本页预览。 */
  }
  const keys = appearanceGroups.map((group) =>
    scopedAppearanceKey(group, surface.location.pathname),
  );
  function read(): StoredAppearance {
    if (!storage) throw new Error("存储不可用");
    let preferences = defaultAppearance;
    const read_only_groups: AppearanceGroup[] = [];
    for (const group of appearanceGroups) {
      let raw: unknown;
      const body = storage.getItem(
        scopedAppearanceKey(group, surface.location.pathname),
      );
      try {
        raw = JSON.parse(body ?? "null");
      } catch {
        raw = undefined;
      }
      const parsed = parseAppearance(raw);
      if (parsed.readOnly) read_only_groups.push(group);
      preferences = freeze({
        ...preferences,
        [group]: parsed.preferences[group],
      });
    }
    return { preferences, read_only_groups };
  }
  return {
    read,
    allowPageOnly: true,
    async selectSavedTheme(record) {
      return withBrowserThemeLibraryLock(surface, () => {
        const before = read();
        if (before.read_only_groups?.includes("palette"))
          throw new Error("较新版本配置只读。");
        const next = applySavedThemePalette(
          before.preferences as AppearancePreferences,
          readBrowserTheme(surface, record.id),
        );
        if (
          validateThemePalette(next.palette, {
            moreContrast: next.accessibility.contrast === "more",
            reduceTransparency: next.accessibility.transparency === "reduce",
          }).some((variant) => variant.fallback)
        )
          throw new Error("配色未通过亮暗变体可读性检查。");
        storage!.setItem(
          scopedAppearanceKey("palette", surface.location.pathname),
          JSON.stringify({ version: 1, palette: next.palette }),
        );
        return read();
      });
    },
    write(group, patch) {
      return withBrowserThemeLibraryLock(surface, () => {
        const before = read();
        if (before.read_only_groups?.includes(group))
          throw new Error("较新版本配置只读。");
        const preferences = before.preferences as AppearancePreferences;
        const next =
          patch === null
            ? freeze({ ...preferences, [group]: defaultAppearance[group] })
            : patchAppearance(preferences, group, patch);
        // 与主题选择共用锁，检查的是锁内合并后的权威值而非排队前的预览。
        if (group === "palette") validatePaletteUpdate(next, patch);
        storage!.setItem(
          scopedAppearanceKey(group, surface.location.pathname),
          JSON.stringify({ version: 1, [group]: next[group] }),
        );
        return read();
      });
    },
    subscribe(refresh) {
      const changed = (event: StorageEvent) => {
        if (
          event.storageArea === storage &&
          (event.key === null || keys.includes(event.key))
        )
          refresh();
      };
      const visible = () => {
        if (surface.document.visibilityState !== "hidden") refresh();
      };
      surface.addEventListener("storage", changed);
      surface.addEventListener("focus", refresh);
      surface.addEventListener("pageshow", refresh);
      surface.document.addEventListener("visibilitychange", visible);
      return () => {
        surface.removeEventListener("storage", changed);
        surface.removeEventListener("focus", refresh);
        surface.removeEventListener("pageshow", refresh);
        surface.document.removeEventListener("visibilitychange", visible);
      };
    },
  };
}

export function selectSavedTheme(
  store: ReturnType<typeof createAppearancePreferences>,
  record: ThemeLibraryRecord,
): Promise<void> {
  return store.selectSavedTheme(record);
}

// 草稿只维护编辑组，取消不写盘；提交时只发送相对基线的字段变化。
export function createAppearanceDraft(
  store: ReturnType<typeof createAppearancePreferences>,
  group: AppearanceGroup,
) {
  let baseline = store.getSnapshot().preferences[group];
  let value = baseline;
  let error = "";
  let conflict = false;
  let disposed = false;
  let applying = false;
  const listeners = new Set<() => void>();
  let snapshot = freeze({ value, conflict, error });
  const publish = () => {
    snapshot = freeze({ value, conflict, error });
    for (const listener of listeners) listener();
  };
  const stop = store.subscribe(() => {
    if (disposed || applying || store.getSnapshot().status === "pending")
      return;
    const current = store.getSnapshot().preferences[group];
    if (JSON.stringify(current) !== JSON.stringify(baseline)) {
      conflict = true;
      publish();
    }
  });
  return {
    getSnapshot: () => snapshot,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    edit(patch: AppearancePatch) {
      if (disposed) throw new Error("草稿已关闭。");
      value = patchAppearance(
        { ...defaultAppearance, [group]: value },
        group,
        patch,
      )[group];
      error = "";
      publish();
    },
    reload() {
      if (disposed) return;
      baseline = value = store.getSnapshot().preferences[group];
      conflict = false;
      error = "";
      publish();
    },
    async apply(confirmConflict = false) {
      if (disposed) throw new Error("草稿已关闭。");
      store.refresh();
      if (conflict && !confirmConflict) {
        error = "其他窗口已修改本组，请重新加载或确认覆盖。";
        publish();
        throw new Error(error);
      }
      const patch: AppearancePatch = {};
      for (const key of new Set([
        ...Object.keys(baseline),
        ...Object.keys(value),
      ])) {
        const before = (baseline as Record<string, unknown>)[key],
          after = (value as Record<string, unknown>)[key];
        if (JSON.stringify(before) !== JSON.stringify(after))
          patch[key] = after ?? null;
      }
      if (group === "palette") {
        const palette = value as AppearancePreferences["palette"];
        if (palette.theme_style === "custom") {
          // 编辑器应用表达完整配色意图：确认冲突后不能仅写颜色而沿用外部新选的内置风格。
          patch.theme_style = "custom";
          patch.custom_colors = palette.custom_colors ?? null;
          patch.active_theme_id = null;
        }
      }
      applying = true;
      try {
        await store.update(group, patch);
        if (store.getSnapshot().status !== "saved")
          throw new Error("草稿尚未持久保存。");
        baseline = value = store.getSnapshot().preferences[group];
        conflict = false;
        error = "";
      } catch (failure) {
        error = "应用失败，草稿已保留，可重试。";
        throw failure;
      } finally {
        applying = false;
        publish();
      }
    },
    cancel() {
      if (disposed) return;
      disposed = true;
      stop();
      listeners.clear();
    },
  };
}
