import { useEffect, useRef, useState } from "react";
import { Check, ChevronDown, ShieldCheck, ShieldQuestion } from "lucide-react";
import { api, APIError } from "./api";
import type { Backend, PermissionCatalog } from "./types";
import type { MessageKey, Translator } from "./i18n";
import { agentName, isACP } from "./agent-presentation";
import { acpConfigOptions, acpConfigResetIDs } from "./acp-config";
import { ACPConfigOptions, ACPConfigStatus, acpPermissionLabel, type ACPConfigControls } from "./acp-agent-controls";

export { ApprovalCard } from "./approval-card";

function normalizeCatalog(
  catalog: PermissionCatalog | null | undefined,
  backend: Backend,
): PermissionCatalog {
  return {
    ...(catalog || {}),
    backend,
    default: catalog?.default || "",
    current: catalog?.current || "",
    modes: Array.isArray(catalog?.modes) ? catalog.modes : [],
  };
}
const labels: Record<string, MessageKey> = {
  ask: "Ask for approval",
  manual: "Manual",
  auto: "Auto",
  fullAccess: "Full access",
  acceptEdits: "Accept edits",
  plan: "Plan",
  dontAsk: "Don't ask",
  bypassPermissions: "Bypass permissions",
};
const descriptions: Record<string, MessageKey> = {
  ask: "You approve requests outside the sandbox.",
  manual: "Confirm operations that require permission.",
  auto: "The agent reviews approval requests automatically.",
  fullAccess:
    "Allow file and network access outside the project without approval.",
  acceptEdits: "Allow file edits; ask for other protected operations.",
  plan: "Plan before making changes.",
  dontAsk: "Deny operations that are not already permitted.",
  bypassPermissions: "Skip permission checks. Only use in trusted projects.",
};

export function permissionLabel(backend: Backend, mode: string, t: Translator) {
  return mode === "auto" && backend === "codex"
    ? t("Approve for me")
    : t(labels[mode] || "Permissions");
}

export type PermissionRequest = (params: URLSearchParams, body?: { mode: string }, signal?: AbortSignal) => Promise<PermissionCatalog | null>;
const permissionRequest: PermissionRequest = (params, body, signal) => api(`/permissions?${params}`, body, signal);

export function usePermissionModes(
  project: string,
  chatID: string,
  backend: Backend,
  enabled: boolean,
  savedMode?: string,
  request: PermissionRequest = permissionRequest,
) {
  const key = `${project}/${chatID}/${backend}`;
  const acp = backend.startsWith("acp:");
  const [result, setResult] = useState<{
    key: string;
    catalog?: PermissionCatalog;
    failed?: boolean;
  }>({ key: "" });
  const [choice, setChoice] = useState({ key: "", mode: "" });
  const [save, setSave] = useState({ key: "", pending: false, error: "" });
  const saving = useRef(false);
  const activeKey = useRef(key);
  activeKey.current = key;
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    if (!project || !enabled || acp) return;
    let cancelled = false;
    let attempt = 0;
    let retryTimer: ReturnType<typeof setTimeout> | undefined;
    let controller: AbortController;
    const params = new URLSearchParams({ project_id: project, backend });
    if (chatID) params.set("chat_id", chatID);
    const load = async () => {
      const cancellation = new AbortController();
      controller = cancellation;
      const timeout = setTimeout(() => cancellation.abort(), 25_000);
      setResult({ key });
      try {
        const catalog = await request(
          params,
          undefined,
          cancellation.signal,
        );
        if (!cancelled)
          setResult({ key, catalog: normalizeCatalog(catalog, backend) });
      } catch (error) {
        if (cancelled) return;
        setResult({ key, failed: true });
        // Retry only this read. Message submission is never replayed.
        if (!(error instanceof APIError) || error.status >= 500) {
          const delay = [1_000, 3_000][attempt++];
          if (delay !== undefined) retryTimer = setTimeout(load, delay);
        }
      } finally {
        clearTimeout(timeout);
      }
    };
    void load();
    return () => {
      cancelled = true;
      controller.abort();
      clearTimeout(retryTimer);
    };
  }, [key, enabled, revision, savedMode, request]);
  const catalog = result.key === key ? result.catalog : undefined;
  const mode = acp ? "" :
    catalog?.current ||
    (choice.key === key ? choice.mode : savedMode) ||
    catalog?.default ||
    (backend === "claude" ? "acceptEdits" : "ask");
  return {
    catalog,
    mode,
    loading: !acp && !catalog && !(result.key === key && result.failed),
    failed: result.key === key && !!result.failed,
    saving: save.pending,
    saveError: save.key === key ? save.error : "",
    ready:
      !save.pending &&
      (acp || !!catalog?.modes?.some((item) => item.id === mode && item.available)),
    choose: async (mode: string) => {
      if (acp || saving.current) return false;
      saving.current = true;
      setSave({ key, pending: true, error: "" });
      const params = new URLSearchParams({ project_id: project, backend });
      if (chatID) params.set("chat_id", chatID);
      try {
        const updated = await request(params, {
          mode,
        });
        if (activeKey.current === key)
          setResult({ key, catalog: normalizeCatalog(updated, backend) });
        else {
          // Navigation may have loaded the next chat before this save finished.
          // Discover again in its own directory, using the newly saved default.
          setResult({ key: "" });
          setRevision((v) => v + 1);
        }
        setSave({ key, pending: false, error: "" });
        return activeKey.current === key;
      } catch (error) {
        setSave({
          key,
          pending: false,
          error: error instanceof Error ? error.message : String(error),
        });
        return false;
      } finally {
        saving.current = false;
      }
    },
    adoptChat: (id: string) =>
      setChoice({ key: `${project}/${id}/${backend}`, mode }),
    retry: () => setRevision((v) => v + 1),
  };
}

export function PermissionStatus({
  value,
  t,
  onChoose,
}: {
  value: ReturnType<typeof usePermissionModes>;
  t: Translator;
  onChoose: () => void;
}) {
  if (value.saveError)
    return (
      <div className="connection permission-status" role="alert">
        {value.saveError}
      </div>
    );
  if (value.ready || value.loading || value.saving) return null;
  return (
    <div className="connection permission-status" role="alert">
      {t(
        value.failed
          ? "Permission discovery is unavailable"
          : "Permission mode is unavailable for this project",
      )}
      {value.failed && (
        <button type="button" onClick={value.retry}>
          {t("Retry")}
        </button>
      )}
      {!value.failed && (
        <button type="button" onClick={onChoose}>
          {t("Permissions")}
        </button>
      )}
    </div>
  );
}

export function PermissionPicker({
  backend,
  value,
  disabled,
  open,
  onOpen,
  t,
  acpConfig,
  onConfigError = () => {},
}: {
  backend: Backend;
  value: ReturnType<typeof usePermissionModes>;
  disabled: boolean;
  open: boolean;
  onOpen: (open: boolean) => void;
  t: Translator;
  acpConfig?: ACPConfigControls;
  onConfigError?: (error: unknown) => void;
}) {
  const root = useRef<HTMLDivElement>(null);
  const focusACP = useRef(false);
  const [confirmBypass, setConfirmBypass] = useState(false);
  const unrestrictedMode = backend === "codex" ? "fullAccess" : "bypassPermissions";
  useEffect(() => {
    if (!open) setConfirmBypass(false);
  }, [open]);
  useEffect(() => {
    if (!open && focusACP.current && !acpConfig?.saving) {
      focusACP.current = false;
      root.current?.querySelector<HTMLButtonElement>(".permission-summary")?.focus();
    }
  }, [open, acpConfig?.saving]);
  useEffect(() => {
    if (!open) return;
    const click = (event: PointerEvent) => {
      if (!root.current?.contains(event.target as Node)) onOpen(false);
    };
    const key = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        onOpen(false);
        root.current?.querySelector("button")?.focus();
      }
    };
    document.addEventListener("pointerdown", click);
    document.addEventListener("keydown", key);
    return () => {
      document.removeEventListener("pointerdown", click);
      document.removeEventListener("keydown", key);
    };
  }, [open]);
  const acp = isACP(backend);
  const options = acpConfig ? acpConfigOptions(backend, acpConfig.options, "permission") : [];
  const closeACP = () => {
    focusACP.current = true;
    onOpen(false);
  };
  const resetIDs = acpConfig ? acpConfigResetIDs(backend, acpConfig.options, acpConfig.draftIDs || Object.keys(acpConfig.choices), "permission", acpConfig.draftSections) : [];
  const label = acp ? acpPermissionLabel(backend, acpConfig, t) : permissionLabel(backend, value.mode, t);
  const Icon =
    acp || value.mode === "ask" || value.mode === "manual"
      ? ShieldQuestion
      : ShieldCheck;
  return (
    <div className="permission-picker" ref={root}>
      <button
        type="button"
        className={`permission-summary${!acp && value.mode === unrestrictedMode ? " danger" : ""}`}
        disabled={disabled || value.saving || acpConfig?.saving}
        aria-label={`${t("Permissions")}: ${label}`}
        title={`${t("Permissions")}: ${label}`}
        aria-expanded={open}
        onClick={() => onOpen(!open)}
      >
        <Icon size={15} />
        <span>{label}</span>
        <ChevronDown size={11} />
      </button>
      {open && (
        <div
          className="permission-popover"
          role="region"
          aria-label={t("Permissions")}
        >
          <h3>
            {t("Permissions")}
            <small>{agentName(backend)}</small>
          </h3>
          {acp ? acpConfig ? <>
            <ACPConfigStatus config={acpConfig} resetIDs={resetIDs} empty={!options.length} allowDefault={false} disabled={disabled} t={t} onReset={closeACP} />
            <ACPConfigOptions config={acpConfig} options={options} backend={backend} showHeading={options.length > 1} allowDefault={false} disabled={disabled} t={t} onError={onConfigError} onChoose={closeACP} />
            {!acpConfig.staleDraft && resetIDs.some(id => Object.hasOwn(acpConfig.choices, id)) && <button type="button" className="acp-config-clear"
              disabled={disabled || !acpConfig.editable || acpConfig.saving} onClick={() => { acpConfig.resetDraft(resetIDs); closeACP(); }}>{t("Clear selection")}</button>}
          </>
            : <p>{t("Configuration not discovered yet")}</p> : <>
          {value.loading && <p>{t("Checking project permissions…")}</p>}
          {value.saving && <p>{t("Saving…")}</p>}
          {value.failed && (
            <p>
              {t("Permission discovery is unavailable")}{" "}
              <button type="button" onClick={value.retry}>
                {t("Retry")}
              </button>
            </p>
          )}
          {value.catalog?.modes.map((item) => (
            <button
              key={item.id}
              type="button"
              className={
                item.id === unrestrictedMode
                  ? "permission-option danger"
                  : "permission-option"
              }
              disabled={!item.available || value.saving}
              aria-pressed={value.mode === item.id}
              onClick={async () => {
                if (item.id === unrestrictedMode && value.mode !== item.id) {
                  setConfirmBypass(true);
                  return;
                }
                if (await value.choose(item.id)) onOpen(false);
              }}
            >
              <span>
                <strong>
                  {permissionLabel(backend, item.id, t)}
                </strong>
                <small>
                  {item.reason
                    ? t(item.reason as MessageKey)
                    : t(descriptions[item.id] || "Permissions")}
                </small>
              </span>
              {value.mode === item.id && <Check size={15} />}
            </button>
          ))}
          {confirmBypass && (
            <div className="bypass-confirmation" role="alert">
              <p>{t(descriptions[unrestrictedMode])}</p>
              <div>
                <button
                  type="button"
                  className="quiet"
                  onClick={() => setConfirmBypass(false)}
                >
                  {t("Cancel")}
                </button>
                <button
                  type="button"
                  className="quiet danger"
                  disabled={value.saving}
                  onClick={async () => {
                    if (await value.choose(unrestrictedMode)) onOpen(false);
                  }}
                >
                  {t(backend === "codex" ? "Enable full access" : "Enable bypass")}
                </button>
              </div>
            </div>
          )}
          {backend === "codex" && (
            <p className="permission-scope">
              {t(
                value.mode === "fullAccess"
                  ? "Full access · no sandbox or approval prompts"
                  : "Project sandbox · network access requires approval",
              )}
            </p>
          )}
          </>}
        </div>
      )}
    </div>
  );
}
