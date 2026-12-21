import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import { api } from "./api";
import type { Translator } from "./i18n";
import { DelegationPreferencesClient } from "./delegation-preferences-client";
import { DelegationPreferencesSection } from "./delegation-preferences-section";

export { DelegationPreferencesSection } from "./delegation-preferences-section";

export function DelegationPreferencesSettings({
  capability,
  userID,
  t,
}: {
  capability?: boolean;
  userID: string;
  t: Translator;
}) {
  const translator = useRef(t);
  translator.current = t;
  const [client] = useState(
    () =>
      new DelegationPreferencesClient(api, () =>
        translator.current("The server returned an invalid response"),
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
    // 登录响应可能未声明能力，只通过已有握手确认，不能用新端点探测旧服务器。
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
          /* 未验证能力时隐藏该功能。 */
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
