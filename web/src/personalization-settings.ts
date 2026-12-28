import schema from "../../ui/appearance-settings.json";
import {
  appearanceGroups,
  appearanceFieldEnabled,
  type AppearanceGroup,
  type createAppearancePreferences,
} from "./appearance-preferences";
import type { createTypographyPreferences } from "./typography-preferences";

// Desktop 与 Web/PWA 正式开放统一设置、配色编辑器和本地主题库。
export const personalizationSettingsEnabled = true;
export const personalizationSchema = schema;
export type PersonalizationStores = {
  appearance: ReturnType<typeof createAppearancePreferences>;
  typography: ReturnType<typeof createTypographyPreferences>;
};
export type PersonalizationTarget = AppearanceGroup | "textSize";
export type PersonalizationResetResult = Readonly<{
  failed: readonly PersonalizationTarget[];
  restored: readonly PersonalizationTarget[];
}>;
export const personalizationTargets: readonly PersonalizationTarget[] = [
  "textSize",
  ...appearanceGroups,
];

export function setPersonalizationField(
  stores: PersonalizationStores,
  group: AppearanceGroup,
  field: string,
  value: string,
) {
  const setting = schema.groups
    .find((entry) => entry.id === group)
    ?.fields.find((entry) => entry.id === field);
  if (
    !appearanceFieldEnabled(group, field) ||
    !setting?.options.some((entry) => entry.value === value)
  )
    return Promise.reject(new Error("非法的个性化设置选项。"));
  return stores.appearance.update(
    group,
    group === "palette"
      ? { [field]: value, active_theme_id: null }
      : { [field]: value },
  );
}

// 每项独立保存、核实最终状态；一组失败不能阻止其他组，也不能假报全部成功。
// 重试只接收上次失败的组，避免覆盖已成功组之后的新选择。
export async function resetPersonalization(
  stores: PersonalizationStores,
  targets: readonly PersonalizationTarget[] = personalizationTargets,
): Promise<PersonalizationResetResult> {
  const failed: PersonalizationTarget[] = [];
  const restored: PersonalizationTarget[] = [];
  for (const target of new Set(targets)) {
    if (!personalizationTargets.includes(target))
      throw new Error("非法的个性化恢复范围。");
    const store = target === "textSize" ? stores.typography : stores.appearance;
    try {
      if (target === "textSize") await stores.typography.reset();
      else await stores.appearance.reset(target);
      if (store.getSnapshot().status !== "saved") {
        failed.push(target);
        continue;
      }
      restored.push(target);
    } catch {
      failed.push(target);
    }
  }
  return Object.freeze({
    failed: Object.freeze(failed),
    restored: Object.freeze(restored),
  });
}
