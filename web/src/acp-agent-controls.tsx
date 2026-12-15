import { Check } from "lucide-react";
import type { ACPConfigCatalog, ACPConfigOption } from "./types";
import type { Translator } from "./i18n";
import { acpConfigCategory, acpConfigOptions, acpConfigResetIDs, acpConfigSection, acpConfigValue } from "./acp-config";
import { ModelEffort } from "./model-effort";

export type ACPConfigControls = {
  source: ACPConfigCatalog["source"];
  options: ACPConfigOption[];
  choices: Record<string, string | boolean>;
  editable: boolean;
  loading?: boolean;
  saving?: boolean;
  error?: string;
  staleDraft?: boolean;
  isPreview?: boolean;
  draftSections?: Record<string, "model" | "permission">;
  draftValues?: Record<string, string | boolean>;
  invalidDraftIDs?: string[];
  change: (settings: Record<string, string | boolean>) => Promise<boolean>;
  clear?: () => Promise<boolean>;
  draftIDs?: string[];
  resetDraft: (ids?: string | readonly string[]) => void;
  retry: () => void;
};
function optionValue(config: ACPConfigControls, option: ACPConfigOption) {
  const pending = config.choices[option.id];
  const validPending = option.type === "boolean" ? typeof pending === "boolean" : option.options?.some(choice => choice.value === pending);
  return validPending ? pending : acpConfigValue(option, config.source);
}
function valueLabel(option: ACPConfigOption, value: string | boolean | null, t: Translator, emptyLabel = t("Agent default")): string {
  if (value === null) return emptyLabel;
  if (option.type === "boolean" && typeof value === "boolean") return t(value ? "On" : "Off");
  return option.options?.find(choice => choice.value === value)?.name || t("Unknown: {value}", { value: String(value) });
}
function optionLabel(config: ACPConfigControls, option: ACPConfigOption | undefined, t: Translator, emptyLabel = t("Agent default")) {
  return option ? valueLabel(option, optionValue(config, option), t, emptyLabel) : emptyLabel;
}
function confirmedTitle(config: ACPConfigControls, option: ACPConfigOption, t: Translator) {
  return config.source === "confirmed" && Object.hasOwn(config.choices, option.id)
    ? t("Confirmed: {value}", { value: valueLabel(option, option.current_value, t) }) : undefined;
}
export function acpModelOptions(backend: string, options: ACPConfigOption[]) {
  return options.filter(option => acpConfigCategory(backend, option) === "model" &&
    (option.type === "boolean" || option.type === "select" && !!option.options?.length));
}
export function acpModelLabel(config: ACPConfigControls | undefined, t: Translator, backend = "") {
  return config ? optionLabel(config, config.options.find(item => acpConfigCategory(backend, item) === "model"), t) : t("Agent default");
}
export function acpPermissionLabel(backend: string, config: ACPConfigControls | undefined, t: Translator) {
  if (!config) return t("Default");
  const options = acpConfigOptions(backend, config.options, "permission");
  const pending = options.find(option => Object.hasOwn(config.choices, option.id) && (option.type === "boolean"
    ? typeof config.choices[option.id] === "boolean" : option.options?.some(choice => choice.value === config.choices[option.id])));
  return optionLabel(config, pending || options[0], t, t("Default"));
}

export function ACPConfigStatus({ config, resetIDs, empty, allowDefault = true, showStale = true, disabled = false, t, onReset }: {
  config: ACPConfigControls; resetIDs: string[]; empty: boolean; allowDefault?: boolean; showStale?: boolean; disabled?: boolean;
  t: Translator; onReset?: () => void;
}) {
  const hasStale = config.staleDraft && resetIDs.some(id => config.draftIDs?.includes(id));
  return <>
    {config.loading && <p role="status">{t("Loading agent settings…")}</p>}
    {empty && !config.loading && <p>{t("Configuration not discovered yet")}</p>}
    {showStale && hasStale && <p role="alert">
      {t(allowDefault ? "Agent settings changed. Choose settings again or use Agent default." : "Agent settings changed. Choose settings again.")}{" "}
      <button type="button" disabled={disabled || config.saving} onClick={() => { config.resetDraft(resetIDs); onReset?.(); }}>
        {t(allowDefault ? "Agent default" : "Clear selection")}
      </button>
    </p>}
    {(!showStale || !hasStale) && config.invalidDraftIDs?.filter(id => resetIDs.includes(id) && !config.options.some(option => option.id === id)).map(id =>
      <p key={id} role="alert">{id}: {t("Unknown: {value}", { value: String(config.draftValues?.[id]) })}{" "}
        <button type="button" disabled={disabled || config.saving} onClick={() => { config.resetDraft(id); onReset?.(); }}>{t("Clear selection")}</button>
      </p>)}
    {config.error && <p role="alert">{config.error} <button type="button" onClick={config.retry}>{t("Retry")}</button></p>}
    {config.saving && <p role="status">{t("Saving…")}</p>}
  </>;
}

// 复用原生行的几何样式，保留 Agent 的真实配置 ID、分类与 radio 语义。
export function ACPConfigOptions({ config, options = config.options, backend = "", showHeading = true, showUnknown = true, allowDefault = true, rowStyle = "permission", disabled = false, t, onError, onChoose }: {
  config: ACPConfigControls; options?: ACPConfigOption[]; backend?: string;
  showHeading?: boolean; showUnknown?: boolean; allowDefault?: boolean;
  rowStyle?: "permission" | "model"; disabled?: boolean; t: Translator;
  onError: (error: unknown) => void; onChoose?: () => void;
}) {
  const choose = (values: Record<string, string | boolean>) => { void config.change(values).then(success => { if (success) onChoose?.(); }).catch(onError); };
  const reset = (id: string) => { config.resetDraft(id); onChoose?.(); };
  const rowClass = (selected: boolean) => rowStyle === "model" ? "agent-model-option" + (selected ? " selected" : "") : "permission-option";
  const rowLabel = (name: string, description?: string) => rowStyle === "model" ? <span>{name}</span> : <span><strong>{name}</strong>{description && <small>{description}</small>}</span>;
  return <>
    {options.map(option => {
      if (option.type !== "select" && option.type !== "boolean") return null;
      const value = optionValue(config, option);
      const choices = option.type === "boolean"
        ? [{ value: true, name: t("On"), group: undefined, description: undefined }, { value: false, name: t("Off"), group: undefined, description: undefined }]
        : option.options || [];
      const groups = [...new Set(choices.map(choice => choice.group || ""))];
      return <div key={option.id} className="acp-config-section" role="group" aria-label={option.name} title={confirmedTitle(config, option, t)} data-config-id={option.id} data-category={acpConfigCategory(backend, option)}>
        {showHeading && <h3 title={option.description}>{option.name}</h3>}
        {config.invalidDraftIDs?.includes(option.id) && <p role="alert">{option.name}: {valueLabel(option, config.draftValues?.[option.id] ?? config.choices[option.id], t)}</p>}
        <div role="radiogroup" aria-label={option.name} onKeyDown={event => {
          if (!["ArrowDown", "ArrowUp", "Home", "End"].includes(event.key)) return;
          const rows = [...event.currentTarget.querySelectorAll<HTMLButtonElement>('button[role="radio"]:not(:disabled)')];
          if (!rows.length) return;
          const index = rows.indexOf(document.activeElement as HTMLButtonElement);
          const next = event.key === "Home" ? 0 : event.key === "End" ? rows.length - 1 : (index + (event.key === "ArrowDown" ? 1 : rows.length - 1)) % rows.length;
          event.preventDefault(); rows[next]?.focus();
        }}>
          {allowDefault && (config.source === "candidate" || Object.hasOwn(config.choices, option.id)) && (() => {
            const hasConfirmed = config.source === "confirmed" && option.current_value !== null;
            return <button type="button" role="radio" aria-checked={value === null}
              className={rowClass(value === null)} disabled={disabled || !config.editable || config.saving}
              onClick={() => reset(option.id)}>{rowLabel(t(hasConfirmed ? "Clear selection" : "Agent default"))}{value === null && <Check size={rowStyle === "model" ? 14 : 15} />}</button>;
          })()}
          {groups.map(group => <div key={group} role={group ? "group" : undefined} aria-label={group || undefined}>
            {group && <h4>{group}</h4>}
            {choices.filter(choice => (choice.group || "") === group).map(choice => <button key={String(choice.value)} type="button" role="radio"
              aria-checked={value === choice.value} className={rowClass(value === choice.value)} disabled={disabled || !config.editable || config.saving}
              title={choice.description || option.description} aria-description={rowStyle === "model" ? choice.description || option.description : undefined}
              onClick={() => choose({ [option.id]: choice.value })}>
              {rowLabel(choice.name, choice.description)}{value === choice.value && <Check size={rowStyle === "model" ? 14 : 15} />}
            </button>)}
          </div>)}
          {showUnknown && value !== null && !choices.some(choice => choice.value === value) && <p role="status">{valueLabel(option, value, t)}</p>}
        </div>
      </div>;
    })}
  </>;
}

export function acpModelHasRecovery(config: ACPConfigControls, backend: string) {
  return !!config.staleDraft && (!config.isPreview || config.editable)
    && acpConfigResetIDs(backend, config.options, config.draftIDs || Object.keys(config.choices), "model", config.draftSections)
      .some(id => config.draftIDs?.includes(id));
}

export function ACPAgentControls({ config, backend = "", disabled = false, t, onError }: {
  config: ACPConfigControls; backend?: string; disabled?: boolean; t: Translator; onError: (error: unknown) => void;
}) {
  const options = acpConfigOptions(backend, config.options, "model");
  const models = acpModelOptions(backend, options);
  const primary = options.filter(option => acpConfigSection(backend, option) === "model" && !["model", "thought_level"].includes(acpConfigCategory(backend, option)));
  const other = options.filter(option => acpConfigSection(backend, option) === "other" && (option.type === "select" || option.type === "boolean"));
  const resetIDs = acpConfigResetIDs(backend, config.options, config.draftIDs || Object.keys(config.choices), "model", config.draftSections);
  const recovery = acpModelHasRecovery(config, backend);
  return <>
    <ACPConfigStatus config={config} resetIDs={resetIDs} empty={!options.length} showStale={false} disabled={disabled} t={t} />
    {recovery && <button type="button" className="agent-model-option" disabled={disabled || config.saving}
      onClick={() => config.resetDraft(resetIDs)}><span>{t("Agent default")}</span></button>}
    <ACPConfigOptions config={config} options={models} backend={backend} rowStyle="model" showHeading={models.length > 1} allowDefault={!recovery} disabled={disabled} t={t} onError={onError} />
    <ACPConfigOptions config={config} options={primary} backend={backend} disabled={disabled} t={t} onError={onError} />
    {!!other.length && <div role="group" aria-label={t("Other settings")}>
      <h3>{t("Other settings")}</h3>
      <ACPConfigOptions config={config} options={other} backend={backend} disabled={disabled} t={t} onError={onError} />
    </div>}
  </>;
}

// 思考等级位于 Agent 滚动列表外，不套用原生枚举，也不重排目录。
export function ACPThinkingControls({ config, backend, disabled = false, t, onError }: {
  config: ACPConfigControls; backend: string; disabled?: boolean; t: Translator; onError: (error: unknown) => void;
}) {
  return <>{config.options.filter(option => acpConfigCategory(backend, option) === "thought_level").map(option => {
    if (option.type !== "select" && option.type !== "boolean") return null;
    const choices = option.options || [];
    const value = optionValue(config, option);
    const index = choices.findIndex(choice => choice.value === value);
    const candidate = config.source === "candidate";
    const grouped = new Set(choices.map(choice => choice.group || "")).size > 1;
    const label = optionLabel(config, option, t);
    const invalid = config.invalidDraftIDs?.includes(option.id);
    return <div key={option.id} className="model-effort" data-config-id={option.id} data-category="thought_level">
      {option.type === "select" && choices.length > 1 && !grouped && (index >= 0 || candidate && value === null) ? <>
        {invalid && <p role="alert">{option.name}: {valueLabel(option, config.draftValues?.[option.id] ?? config.choices[option.id], t)}</p>}
        <ModelEffort label={label} title={confirmedTitle(config, option, t)} ariaLabel={option.name}
          names={[...(candidate ? [t("Agent default")] : []), ...choices.map(choice => choice.name)]}
          index={candidate ? index + 1 : index} disabled={disabled || !config.editable || config.saving}
          onChange={position => {
            if (candidate && position === 0) config.resetDraft(option.id);
            else void config.change({ [option.id]: choices[position - (candidate ? 1 : 0)].value }).catch(onError);
          }} />
        {(!candidate || invalid) && !config.staleDraft && Object.hasOwn(config.choices, option.id) && <button type="button" className="acp-config-clear"
          disabled={disabled || !config.editable || config.saving} onClick={() => config.resetDraft(option.id)}>{t("Clear selection")}</button>}
      </> : <>
        <strong className="effort-heading" title={confirmedTitle(config, option, t)}>{label}</strong>
        <ACPConfigOptions config={config} options={[option]} backend={backend} rowStyle="model" showHeading={false} showUnknown={false} disabled={disabled} t={t} onError={onError} />
      </>}
    </div>;
  })}</>;
}
