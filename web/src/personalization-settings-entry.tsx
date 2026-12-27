import type { Translator } from "./i18n";
import { appearancePreferences } from "./appearance";
import { typographyPreferences } from "./typography";
import { themeLibrary } from "./theme-library-runtime";
import { PersonalizationSettingsPanel } from "./personalization-settings-panel";

// 此适配器只由正式设置入口调用；写权限仍由原通道及 Desktop 宿主校验。
export function PersonalizationSettings({ t }: { t: Translator }) {
  return (
    <PersonalizationSettingsPanel
      t={t}
      library={themeLibrary()}
      stores={{
        appearance: appearancePreferences(),
        typography: typographyPreferences(),
      }}
    />
  );
}
