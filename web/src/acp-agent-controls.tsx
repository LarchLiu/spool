import { useRef, useState } from "react";
import type { AgentState } from "./types";
import type { Translator } from "./i18n";

export function ACPAgentControls({ state, disabled, t, onPrepare, onChange, onError }: {
  state?: AgentState; disabled: boolean; t: Translator;
  onPrepare: () => Promise<void>;
  onChange: (settings: Record<string, string | boolean>) => Promise<void>;
  onError: (error: unknown) => void;
}) {
  const [busy, setBusy] = useState(false);
  const pending = useRef(false);
  const invoke = async (call: () => Promise<void>) => {
    if (pending.current || disabled) return;
    pending.current = true;
    setBusy(true);
    try { await call(); } catch (error) { onError(error); } finally { pending.current = false; setBusy(false); }
  };
  return <details className="acp-agent-controls">
    <summary>{t("Agent settings")}</summary>
    <div className="acp-agent-panel" role="group" aria-label={t("Agent settings")}>
    <button type="button" disabled={disabled || busy} onClick={() => void invoke(onPrepare)}>{t("Prepare agent")}</button>
    <button type="button" disabled={disabled || busy || !state} onClick={() => void invoke(() => onChange({}))}>{t("Clear saved agent settings")}</button>
    {state?.status === "auth_required" && <span role="status">{t("Agent authentication required")}</span>}
    {state?.error && <span role="status">{state.error}</span>}
    {state?.cleanup === "process-group-limited" && <span title={t("Detached agent processes cannot be fully cleaned up.")}>{t("Limited process cleanup")}</span>}
    {state?.capabilities.config && state.config_options?.map(option => {
      if (option.type === "boolean" && typeof option.current_value === "boolean") return <label key={option.id} title={option.description}>
        <input type="checkbox" checked={option.current_value} disabled={disabled || busy} onChange={event => void invoke(() => onChange({ [option.id]: event.target.checked }))} />{option.name}
      </label>;
      if (option.type !== "select" || typeof option.current_value !== "string") return null;
      return <label key={option.id} title={option.description}>{option.name}<select value={option.current_value} disabled={disabled || busy} onChange={event => void invoke(() => onChange({ [option.id]: event.target.value }))}>
        {!option.options?.some(choice => choice.value === option.current_value) && <option value={option.current_value} disabled>{option.current_value}</option>}
        {option.options?.map(choice => <option key={choice.value} value={choice.value}>{choice.group ? choice.group + " · " : ""}{choice.name}</option>)}
      </select></label>;
    })}
    </div>
  </details>;
}
