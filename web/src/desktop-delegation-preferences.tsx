import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import type { Translator } from "./i18n";
import type { User } from "./types";
import { userName } from "./user-name";
import {
  DelegationPreferencesClient,
  parseDelegationPreferences,
  type DelegationPreferences,
} from "./delegation-preferences-client";
import { DelegationPreferencesSection } from "./delegation-preferences-section";
import {
  settingsCall,
  settingsCallWith,
  subscribeSettingsVisibility,
} from "./settings-client";
import { Card, knownMessage } from "./settings-ui";

type Snapshot = { user: User; preferences: DelegationPreferences };

export function DesktopDelegationPreferences({ t }: { t: Translator }) {
  const accountID = useRef("");
  const [account, setAccount] = useState<User>();
  const clientRef = useRef<DelegationPreferencesClient | null>(null);
  const [client] = useState(() => {
    const clearAccount = () => {
      accountID.current = "";
      setAccount(undefined);
      clientRef.current?.clearPreferences();
    };
    const instance = new DelegationPreferencesClient(
      async (_path, body, signal) => {
        let snapshot: Snapshot;
        try {
          // 仅对只读查询传递取消信号；提交变更时保留写入，避免页面切换中止保存。
          snapshot = body
            ? await settingsCall<Snapshot>(
                "SaveDelegationPreferences",
                accountID.current,
                body,
              )
            : await settingsCallWith<Snapshot>(
                { signal },
                "DelegationPreferences",
              );
        } catch (error) {
          signal?.throwIfAborted();
          const message =
            error instanceof Error ? error.message : String(error);
          if (!body || message === "Sign in to your workspace") clearAccount();
          throw new Error(message);
        }
        signal?.throwIfAborted();
        if (!snapshot?.user?.id) {
          if (!body) clearAccount();
          throw new Error("The server returned an invalid response");
        }
        let preferences: DelegationPreferences;
        try {
          preferences = parseDelegationPreferences(snapshot.preferences);
        } catch {
          if (!body) clearAccount();
          throw new Error("The server returned an invalid response");
        }
        accountID.current = snapshot.user.id;
        setAccount(snapshot.user);
        return preferences;
      },
      "The server returned an invalid response",
    );
    clientRef.current = instance;
    return instance;
  });
  const state = useSyncExternalStore(
    client.subscribe,
    client.snapshot,
    client.snapshot,
  );
  useEffect(() => {
    client.reset(true);
    void client.load();
    const refresh = () => void client.load();
    window.addEventListener("focus", refresh);
    const off = subscribeSettingsVisibility((visible) => {
      if (visible) refresh();
    });
    return () => {
      window.removeEventListener("focus", refresh);
      off();
      client.reset();
    };
  }, [client]);
  const localizedState = state.error
    ? { ...state, error: knownMessage(state.error, t) }
    : state;
  return (
    <Card>
      <div className="desktop-delegation-preferences">
        {account && (
          <p className="desktop-delegation-preferences-account">
            {t("Delegation settings apply to {name} on the local server.", {
              name: userName(account),
            })}
          </p>
        )}
        <DelegationPreferencesSection
          state={localizedState}
          t={t}
          onChange={(change) => void client.save(change)}
          onRetry={() => void client.load()}
        />
      </div>
      <div className="settings-card-actions">
        <button
          type="button"
          disabled={state.loading || state.saving}
          onClick={() => void client.load()}
        >
          {t("Refresh")}
        </button>
      </div>
    </Card>
  );
}
