import { useEffect, useState, useSyncExternalStore } from "react";
import { api } from "./api";
import type { MessageKey, Translator } from "./i18n";
import {
  DelegationPreferencesClient,
  type DelegationPreferences,
  type DelegationPreferencesState,
} from "./delegation-preferences-client";
import "./settings-toggle.css";
import "./delegation-preferences.css";

// These English fallback keys are added to the shared catalogs by the coordinating change.
const text = (t: Translator, key: string) => t(key as MessageKey);

export function DelegationPreferencesSettings({
  capability,
  userID,
  t,
}: {
  capability?: boolean;
  userID: string;
  t: Translator;
}) {
  const [client] = useState(
    () =>
      new DelegationPreferencesClient(
        api,
        t("The server returned an invalid response"),
      ),
  );
  const state = useSyncExternalStore(
    client.subscribe,
    client.snapshot,
    client.snapshot,
  );
  useEffect(() => {
    const controller = new AbortController();
    client.reset(!!userID && capability === true);
    if (userID && capability === true) void client.load();
    // Login responses need not advertise /me capabilities. Probe only the existing
    // handshake in that case; never try the new endpoint to discover support.
    else if (capability === undefined && userID) {
      void api<{ user: { id: string }; delegation_preferences_api?: boolean }>(
        "/me",
        undefined,
        controller.signal,
      )
        .then((profile) => {
          if (controller.signal.aborted || profile.user?.id !== userID) return;
          client.reset(profile.delegation_preferences_api === true);
          void client.load();
        })
        .catch(() => {
          /* No verified capability: keep the feature hidden. */
        });
    }
    return () => {
      controller.abort();
      client.reset();
    };
  }, [client, capability, userID]);
  if (!userID) return null;
  return (
    <DelegationPreferencesSection
      state={state}
      t={t}
      onChange={(change) => void client.save(change)}
      onRetry={() => void client.load()}
    />
  );
}

export function DelegationPreferencesSection({
  state,
  t,
  onChange,
  onRetry,
}: {
  state: DelegationPreferencesState;
  t: Translator;
  onChange: (change: Partial<DelegationPreferences>) => void;
  onRetry: () => void;
}) {
  if (!state.supported) return null;
  const busy = state.loading || state.saving;
  const switches = [
    [
      "auto_delegate",
      "Automatically confirm delegated tasks",
      "Skip confirmation when delegating tasks within the selected scope. This does not grant additional permissions.",
    ],
    [
      "auto_send",
      "Automatically confirm messages to subagents",
      "Skip confirmation when sending messages to subagents within the selected scope. This does not grant additional permissions.",
    ],
    [
      "parent_review",
      "Have the parent agent review native subagent actions",
      "Only reviewable categories of native subagent actions go to the parent agent. Uncertain actions require human review; this is not blanket automatic approval.",
    ],
  ] as const;
  return (
    <section
      className="delegation-preferences"
      aria-labelledby="delegation-preferences-title"
      aria-busy={busy}
    >
      <h3 id="delegation-preferences-title">
        {text(t, "Delegation automation")}
      </h3>
      <p>
        {text(
          t,
          "Saved for your current account on this server and shared across your devices. Automation does not expand the account's or agents' permissions.",
        )}
      </p>
      {state.preferences && (
        <>
          {switches.map(([key, label, help]) => (
            <div className="delegation-preference-row" key={key}>
              <div>
                <span id={`delegation-${key}-label`}>{text(t, label)}</span>
                <p id={`delegation-${key}-help`}>{text(t, help)}</p>
              </div>
              <button
                type="button"
                role="switch"
                className="settings-toggle"
                aria-labelledby={`delegation-${key}-label`}
                aria-describedby={`delegation-${key}-help`}
                aria-checked={state.preferences![key]}
                disabled={busy}
                onClick={() => onChange({ [key]: !state.preferences![key] })}
              >
                <span />
              </button>
            </div>
          ))}
          <fieldset disabled={busy}>
            <legend>{text(t, "Automation scope")}</legend>
            <label>
              <input
                type="radio"
                name="delegation-scope"
                checked={!state.preferences.include_remote}
                onChange={() => onChange({ include_remote: false })}
              />
              {text(t, "Local only")}
            </label>
            <label>
              <input
                type="radio"
                name="delegation-scope"
                checked={state.preferences.include_remote}
                onChange={() => onChange({ include_remote: true })}
              />
              {text(t, "Local and mutually trusted remote servers")}
            </label>
            <p>
              {text(
                t,
                "All three settings use this scope. Remote servers are included only when you explicitly select them; existing trust and permissions still apply.",
              )}
            </p>
          </fieldset>
        </>
      )}
      {busy && <p role="status">{t(state.saving ? "Saving…" : "Loading…")}</p>}
      {state.error && (
        <p className="delegation-preferences-error" role="alert">
          {state.error}
        </p>
      )}
      {!state.preferences && !busy && (
        <button type="button" onClick={onRetry}>
          {t("Retry")}
        </button>
      )}
    </section>
  );
}
