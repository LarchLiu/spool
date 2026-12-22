import { Check } from "lucide-react";
import type { AgentConfigCatalog, AgentConfigOption } from "./types";
import type { Translator } from "./i18n";
import { agentConfigCategory, agentConfigOptions, agentConfigSection, agentConfigValue } from "./agent-config";
import { ModelEffort } from "./model-effort";

export type AgentConfigControls = {
  source: AgentConfigCatalog["source"];
  options: AgentConfigOption[];
  displayCatalog?: AgentConfigCatalog;
  permissionCatalog?: AgentConfigCatalog;
  // 独立已核验值只用于展示，不参与 choices 或执行 schema。
  baselineOptions?: AgentConfigOption[];
  choices: Record<string, string | boolean>;
  applyingChoices?: Record<string, string | boolean>;
  editable: boolean;
  localBaseline?: boolean;
  loading?: boolean;
  saving?: boolean;
  savingSection?: "model" | "permission" | "all";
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
function baselineOption(config: AgentConfigControls, option: AgentConfigOption) {
  return config.baselineOptions?.find(baseline => baseline.id === option.id) || (config.source === "confirmed" ? option : undefined);
}
function optionValue(config: AgentConfigControls, option: AgentConfigOption) {
  const pending = config.applyingChoices?.[option.id] ?? config.choices[option.id];
  const validPending = option.type === "boolean" ? typeof pending === "boolean" : option.options?.some(choice => choice.value === pending);
  return validPending ? pending : baselineOption(config, option)?.current_value ?? agentConfigValue(option, config.source);
}
function valueLabel(option: AgentConfigOption, value: string | boolean | null, t: Translator, emptyLabel = t("Agent default")): string {
  if (value === null) return emptyLabel;
  if (option.type === "boolean" && typeof value === "boolean") return t(value ? "On" : "Off");
  return option.options?.find(choice => choice.value === value)?.name || t("Unknown: {value}", { value: String(value) });
}
function optionLabel(config: AgentConfigControls, option: AgentConfigOption | undefined, t: Translator, emptyLabel = t("Agent default")) {
  if (!option) return emptyLabel;
  const value = optionValue(config, option), baseline = baselineOption(config, option);
  return valueLabel(baseline && value === baseline.current_value && !option.options?.some(choice => choice.value === value) ? baseline : option, value, t, emptyLabel);
}
function confirmedTitle(config: AgentConfigControls, option: AgentConfigOption, t: Translator) {
  const baseline = baselineOption(config, option);
  return baseline && Object.hasOwn(config.choices, option.id)
    ? t("Confirmed: {value}", { value: valueLabel(baseline, baseline.current_value, t) }) : undefined;
}
export function agentConfigModelOptions(backend: string, options: AgentConfigOption[]) {
  return options.filter(option => agentConfigCategory(backend, option) === "model" &&
    (option.type === "boolean" || option.type === "select" && (!!option.options?.length || typeof option.current_value === "string")));
}
export function agentConfigDefaultLabel(backend: string, t: Translator) {
  return t(backend === "deepseek-harness" ? "Default" : "Agent default");
}
export function agentConfigModelLabel(config: AgentConfigControls | undefined, t: Translator, backend = "") {
  const fallback = agentConfigDefaultLabel(backend, t);
  return config ? optionLabel({ ...config, source: config.displayCatalog?.source ?? config.source },
    (config.displayCatalog?.config_options ?? config.options).find(item => agentConfigCategory(backend, item) === "model"), t, fallback) : fallback;
}
export function agentConfigThinkingLabel(config: AgentConfigControls | undefined, t: Translator, backend: string) {
  if (!config) return "";
  // 目录刷新时仅沿用思考展示快照；执行始终使用 config.options 的当前 schema。
  const option = (config.displayCatalog?.config_options ?? config.options).find(item => agentConfigCategory(backend, item) === "thought_level");
  return option ? optionLabel({ ...config, source: config.displayCatalog?.source ?? config.source }, option, t, agentConfigDefaultLabel(backend, t)) : "";
}
export function agentConfigPermissionControls(config: AgentConfigControls) {
  const permissionSaving = !!config.saving && config.savingSection !== "model";
  const base = config.permissionCatalog
    ? { ...config, source: config.permissionCatalog.source, options: config.permissionCatalog.config_options }
    : config;
  return { ...base, saving: permissionSaving, editable: base.editable && !config.saving };
}
export function agentConfigPermissionLabel(backend: string, config: AgentConfigControls | undefined, t: Translator) {
  if (!config) return t("Default");
  config = agentConfigPermissionControls(config);
  const options = agentConfigOptions(backend, config.options, "permission");
  const pending = options.find(option => Object.hasOwn(config.choices, option.id) && (option.type === "boolean"
    ? typeof config.choices[option.id] === "boolean" : option.options?.some(choice => choice.value === config.choices[option.id])));
  return optionLabel(config, pending || options[0], t, t("Default"));
}

export function AgentConfigStatus({ config, empty, stable = false, backgroundSave = false, t }: {
  config: AgentConfigControls; empty: boolean; stable?: boolean; backgroundSave?: boolean; t: Translator;
}) {
  const status = <>
    {config.loading && <p role="status">{t("Loading agent settings…")}</p>}
    {empty && !config.loading && <p>{t("Configuration not discovered yet")}</p>}
    {config.error && <p role="alert">{config.error} <button type="button" onClick={config.retry}>{t("Retry")}</button></p>}
    {config.saving && !backgroundSave && <p role="status">{t("Saving…")}</p>}
  </>;
  return stable ? <div className="agent-config-status">{status}</div> : status;
}

// 复用原生行的几何样式，保留 Agent 的真实配置 ID、分类与 radio 语义。
export function AgentConfigOptions({ config, options = config.options, backend = "", showHeading = true, showUnknown = true, allowDefault = true, rowStyle = "permission", disabled = false, t, onError, onChoose }: {
  config: AgentConfigControls; options?: AgentConfigOption[]; backend?: string;
  showHeading?: boolean; showUnknown?: boolean; allowDefault?: boolean;
  rowStyle?: "permission" | "model"; disabled?: boolean; t: Translator;
  onError: (error: unknown) => void; onChoose?: () => void;
}) {
  const choose = (values: Record<string, string | boolean>) => {
    if (disabled || !config.editable || config.saving) return;
    void config.change(values).then(success => { if (success) onChoose?.(); }).catch(onError);
  };
  const reset = (id: string) => { if (disabled || config.saving) return; config.resetDraft(id); onChoose?.(); };
  // 暂时不可操作时保留模型按钮焦点，执行仍由事件及当前 schema 双重校验。
  const keepDefaultRow = rowStyle === "model" && backend === "deepseek-harness";
  const preserveFocus = rowStyle === "model" && (backend === "deepseek-harness" || !!config.saving && !disabled && config.editable);
  const unavailable = (blocked: boolean) => ({ disabled: preserveFocus ? undefined : blocked, "aria-disabled": preserveFocus ? blocked : undefined });
  const rowClass = (selected: boolean) => rowStyle === "model" ? "agent-model-option" + (selected ? " selected" : "") : "permission-option";
  const rowLabel = (name: string, description?: string) => rowStyle === "model" ? <span>{name}</span> : <span><strong>{name}</strong>{description && <small>{description}</small>}</span>;
  return <>
    {options.map(option => {
      if (option.type !== "select" && option.type !== "boolean") return null;
      const value = optionValue(config, option);
      const choices = option.type === "boolean"
        ? [{ value: true, name: t("On"), group: undefined, description: undefined }, { value: false, name: t("Off"), group: undefined, description: undefined }]
        : option.options || [];
      const baseline = baselineOption(config, option);
      const localBaseline = !!baseline && (config.localBaseline || !config.editable);
      const missingBaseline = !!baseline && !choices.some(choice => choice.value === baseline.current_value);
      const canReset = !disabled && !config.saving && (config.editable || Object.hasOwn(config.choices, option.id));
      const groups = [...new Set(choices.map(choice => choice.group || ""))];
      return <div key={option.id} className="agent-config-section" role="group" aria-label={option.name} title={confirmedTitle(config, option, t)} data-config-id={option.id} data-category={agentConfigCategory(backend, option)}>
        {showHeading && <h3 title={option.description}>{option.name}</h3>}
        {config.invalidDraftIDs?.includes(option.id) && <p role="alert">{option.name}: {valueLabel(option, config.draftValues?.[option.id] ?? config.choices[option.id], t)}</p>}
        <div role="radiogroup" aria-label={option.name} onKeyDown={event => {
          if (!["ArrowDown", "ArrowUp", "Home", "End"].includes(event.key)) return;
          const rows = [...event.currentTarget.querySelectorAll<HTMLButtonElement>('button[role="radio"]:not(:disabled):not([aria-disabled="true"])')];
          if (!rows.length) return;
          const index = rows.indexOf(document.activeElement as HTMLButtonElement);
          const next = event.key === "Home" ? 0 : event.key === "End" ? rows.length - 1 : (index + (event.key === "ArrowDown" ? 1 : rows.length - 1)) % rows.length;
          event.preventDefault(); rows[next]?.focus();
        }}>
          {allowDefault && (config.source === "candidate" || keepDefaultRow) && <button type="button" role="radio" aria-checked={value === null}
            className={rowClass(value === null)} {...unavailable(disabled || !config.editable || !!config.saving)}
            onClick={() => { if (config.editable) reset(option.id); }}>{rowLabel(agentConfigDefaultLabel(backend, t))}{value === null && <Check size={rowStyle === "model" ? 14 : 15} />}</button>}
          {missingBaseline && <button type="button" role="radio" aria-checked={value === baseline.current_value}
            className={rowClass(value === baseline.current_value)} {...unavailable(!canReset)}
            onClick={() => { if (canReset) reset(option.id); }}>{rowLabel(t("Confirmed: {value}", { value: String(baseline.current_value) }))}
            {value === baseline.current_value && <Check size={rowStyle === "model" ? 14 : 15} />}</button>}
          {groups.map(group => <div key={group} role={group ? "group" : undefined} aria-label={group || undefined}>
            {group && <h4>{group}</h4>}
            {choices.filter(choice => (choice.group || "") === group).map(choice => {
              const blocked = localBaseline && choice.value === baseline?.current_value
                ? !canReset : disabled || !config.editable || !!config.saving;
              return <button key={String(choice.value)} type="button" role="radio"
                aria-checked={value === choice.value} className={rowClass(value === choice.value)} {...unavailable(blocked)}
                title={choice.description || option.description} aria-description={rowStyle === "model" ? choice.description || option.description : undefined}
                onClick={() => { if (!blocked) { if (localBaseline && choice.value === baseline?.current_value) reset(option.id); else choose({ [option.id]: choice.value }); } }}>
                {rowLabel(choice.name, choice.description)}{value === choice.value && <Check size={rowStyle === "model" ? 14 : 15} />}
              </button>;
            })}
          </div>)}
          {showUnknown && !missingBaseline && value !== null && !choices.some(choice => choice.value === value) && <p role="status">{valueLabel(option, value, t)}</p>}
        </div>
      </div>;
    })}
  </>;
}

export function AgentModelControls({ config, backend = "", disabled = false, showStatus = true, t, onError }: {
  config: AgentConfigControls; backend?: string; disabled?: boolean; showStatus?: boolean; t: Translator; onError: (error: unknown) => void;
}) {
  const options = agentConfigOptions(backend, config.options, "model");
  const models = agentConfigModelOptions(backend, config.displayCatalog?.config_options ?? options);
  const modelConfig = config.displayCatalog ? { ...config, source: config.displayCatalog.source } : config;
  const primary = options.filter(option => agentConfigSection(backend, option) === "model" && !["model", "thought_level"].includes(agentConfigCategory(backend, option)));
  const other = options.filter(option => agentConfigSection(backend, option) === "other" && (option.type === "select" || option.type === "boolean"));
  return <>
    {showStatus && <AgentConfigStatus config={config} empty={!options.length && !models.length} stable={backend === "deepseek-harness"} backgroundSave t={t} />}
    <AgentConfigOptions config={modelConfig} options={models} backend={backend} rowStyle="model" showHeading={models.length > 1} disabled={disabled} t={t} onError={onError} />
    <AgentConfigOptions config={config} options={primary} backend={backend} disabled={disabled} t={t} onError={onError} />
    {!!other.length && <div role="group" aria-label={t("Other settings")}>
      <h3>{t("Other settings")}</h3>
      <AgentConfigOptions config={config} options={other} backend={backend} disabled={disabled} t={t} onError={onError} />
    </div>}
  </>;
}

// 思考等级位于 Agent 滚动列表外，不套用原生枚举，也不重排目录。
export function AgentThinkingControls({ config, backend, disabled = false, t, onError }: {
  config: AgentConfigControls; backend: string; disabled?: boolean; t: Translator; onError: (error: unknown) => void;
}) {
  const options = config.displayCatalog?.config_options ?? config.options;
  const displayOnly = !!config.displayCatalog && !config.options.some(option => agentConfigCategory(backend, option) === "thought_level");
  config = { ...config, source: config.displayCatalog?.source ?? config.source, ...(displayOnly ? { localBaseline: false, editable: false } : {}) };
  const modelSaving = !!config.saving && config.savingSection !== "permission";
  return <>{options.filter(option => agentConfigCategory(backend, option) === "thought_level").map(option => {
    if (option.type !== "select" && option.type !== "boolean") return null;
    const choices = option.options || [];
    const value = optionValue(config, option);
    const index = choices.findIndex(choice => choice.value === value);
    const candidate = config.source === "candidate";
    const grouped = new Set(choices.map(choice => choice.group || "")).size > 1;
    const defaultLabel = agentConfigDefaultLabel(backend, t);
    const label = optionLabel(config, option, t, defaultLabel);
    const invalid = config.invalidDraftIDs?.includes(option.id);
    return <div key={option.id} className="model-effort" data-config-id={option.id} data-category="thought_level" aria-busy={modelSaving || displayOnly || undefined}>
      {option.type === "select" && choices.length > 1 && !grouped && (config.editable || !config.localBaseline || !Object.hasOwn(config.choices, option.id)) &&
        (candidate || choices.some(choice => choice.value === option.current_value)) && (index >= 0 || candidate && value === null) ? <>
        {invalid && <p role="alert">{option.name}: {valueLabel(option, config.draftValues?.[option.id] ?? config.choices[option.id], t)}</p>}
        <ModelEffort label={label} title={confirmedTitle(config, option, t)} ariaLabel={option.name}
          names={[...(candidate ? [defaultLabel] : []), ...choices.map(choice => choice.name)]}
          index={candidate ? index + 1 : index} disabled={disabled || !config.editable || config.saving}
          onChange={position => {
            if (candidate && position === 0) config.resetDraft(option.id);
            else {
              const next = choices[position - (candidate ? 1 : 0)].value;
              if (config.localBaseline && next === baselineOption(config, option)?.current_value) config.resetDraft(option.id);
              else void config.change({ [option.id]: next }).catch(onError);
            }
          }} />
      </> : <>
        <strong className="effort-heading" title={confirmedTitle(config, option, t)}>{label}</strong>
        <AgentConfigOptions config={config} options={[option]} backend={backend} rowStyle="model" showHeading={false} showUnknown={false} disabled={disabled} t={t} onError={onError} />
      </>}
    </div>;
  })}</>;
}
