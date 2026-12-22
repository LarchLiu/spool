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
import { serverDialogCall, serverDialogCallWith } from "./server-dialog-client";
import {
  saveServerDelegationPreferences,
  waitForServerDelegationWrites,
} from "./server-dialog-delegation-writes";
import { knownMessage } from "./settings-ui";

type Snapshot = {
  supported: boolean;
  user?: User;
  preferences?: DelegationPreferences;
};

export function ServerDialogDelegationPreferences({
  serverID,
  visible,
  enabled,
  onAvailabilityChange,
  t,
}: {
  serverID: string;
  visible: boolean;
  enabled: boolean;
  onAvailabilityChange: (available: boolean) => void;
  t: Translator;
}) {
  const availabilityChanged = useRef(onAvailabilityChange);
  availabilityChanged.current = onAvailabilityChange;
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
          // Cookie、能力和账号均由宿主核验，私有页不直接访问远端 API。
          // 新控件先等旧写入结束；已发出的 native 写入不因隐藏而取消或重试。
          if (body) {
            const expectedAccount = accountID.current;
            snapshot = await saveServerDelegationPreferences(serverID, () => {
              // 排队期间旧控件被撤销时，不再发起尚未提交的写入。
              signal?.throwIfAborted();
              return serverDialogCall<Snapshot>(
                "SaveDelegationPreferences",
                serverID,
                expectedAccount,
                body,
              );
            });
          } else {
            await waitForServerDelegationWrites(serverID, signal);
            snapshot = await serverDialogCallWith<Snapshot>(
              { signal },
              "DelegationPreferences",
              serverID,
            );
          }
        } catch (error) {
          signal?.throwIfAborted();
          // 读取失败仍保留标签页和重试入口；明确不支持时才隐藏标签。
          availabilityChanged.current(true);
          const message =
            error instanceof Error ? error.message : String(error);
          if (!body || message === "Sign in to your workspace") clearAccount();
          throw new Error(message);
        }
        signal?.throwIfAborted();
        if (snapshot?.supported === false) {
          availabilityChanged.current(false);
          clearAccount();
          clientRef.current?.reset(false);
          return;
        }
        availabilityChanged.current(true);
        if (snapshot?.supported !== true || !snapshot.user?.id) {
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
    accountID.current = "";
    setAccount(undefined);
    client.reset(!!serverID && visible && enabled);
    if (serverID && visible && enabled) void client.load();
    return () => client.reset();
  }, [client, serverID, visible, enabled]);
  if (!visible || !enabled || !serverID) return null;
  const localizedState = state.error
    ? { ...state, error: knownMessage(state.error, t) }
    : state;
  return (
    <div className="server-dialog-delegation-preferences">
      {account && state.supported && <p>{userName(account)}</p>}
      <DelegationPreferencesSection
        state={localizedState}
        t={t}
        onChange={(change) => void client.save(change)}
        onRetry={() => void client.load()}
      />
      {state.error && state.preferences && !state.loading && !state.saving && (
        <button type="button" onClick={() => void client.load()}>
          {t("Retry")}
        </button>
      )}
    </div>
  );
}
