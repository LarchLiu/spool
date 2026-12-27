import type {
  SettingsCommand,
  SettingsSection,
  SettingsSnapshot,
} from "./settings-client";

// Bridge replies are JSON DTOs. Keep unchanged subtrees referentially stable so
// polling one live status does not invalidate every settings page and draft.
export function shareSettingsSnapshot<T>(previous: T, next: T): T {
  if (Object.is(previous, next)) return previous;
  if (
    previous === null ||
    next === null ||
    typeof previous !== "object" ||
    typeof next !== "object" ||
    Array.isArray(previous) !== Array.isArray(next)
  )
    return next;
  const before = previous as Record<string, unknown>;
  const after = next as Record<string, unknown>;
  const keys = Object.keys(after);
  let equal = keys.length === Object.keys(before).length;
  const result: Record<string, unknown> = Array.isArray(next)
    ? ([] as unknown as Record<string, unknown>)
    : {};
  for (const key of keys) {
    const value = shareSettingsSnapshot(before[key], after[key]);
    result[key] = value;
    if (!Object.hasOwn(before, key) || value !== before[key]) equal = false;
  }
  return equal ? previous : (result as T);
}

export function settingsPageDataEqual(
  section: SettingsSection,
  a: SettingsSnapshot,
  b: SettingsSnapshot,
) {
  switch (section) {
    case "Server trust":
      return true;
    case "Service":
      return (
        a.settings === b.settings &&
        a.status.Running === b.status.Running &&
        a.status.RestartRequired === b.status.RestartRequired &&
        a.status.Address === b.status.Address &&
        a.status.Error === b.status.Error &&
        a.status.WebError === b.status.WebError &&
        a.status.WebDetecting === b.status.WebDetecting &&
        a.status.WebProxyCheck === b.status.WebProxyCheck &&
        a.status.Voxl === b.status.Voxl &&
        a.status.ASR === b.status.ASR &&
        a.status.ADB === b.status.ADB &&
        // Shared devices are listed with their owner's name.
        a.users === b.users &&
        a.status.TSNet === b.status.TSNet &&
        a.status.Relay === b.status.Relay &&
        a.status.TSNetAuthKeySet === b.status.TSNetAuthKeySet
      );
    case "Network":
      return (
        a.settings.proxy_enabled === b.settings.proxy_enabled &&
        a.settings.use_system_proxy === b.settings.use_system_proxy &&
        a.settings.proxy_url === b.settings.proxy_url &&
        a.settings.no_proxy === b.settings.no_proxy &&
        a.status.RestartRequired === b.status.RestartRequired
      );
    case "People":
      return (
        a.users === b.users &&
        a.new_person_admin === b.new_person_admin &&
        a.status.RemoteDesktopConnections === b.status.RemoteDesktopConnections
      );
    case "Projects":
      return (
        a.projects === b.projects &&
        a.library === b.library &&
        a.users === b.users &&
        a.agents === b.agents &&
        a.description_prompts === b.description_prompts &&
        a.github_path === b.github_path &&
        a.github_message === b.github_message
      );
    case "Library":
      return a.library === b.library && a.projects === b.projects;
    case "Agents":
      return (
        a.agents === b.agents && a.description_prompts === b.description_prompts
      );
    case "Online":
      return a.status.Online === b.status.Online;
    case "Appearance":
      return (
        a.preferences === b.preferences &&
        a.personalization_smoke === b.personalization_smoke &&
        a.open_at_login === b.open_at_login &&
        a.open_at_login_loading === b.open_at_login_loading &&
        a.notifications_enabled === b.notifications_enabled &&
        a.notifications_supported === b.notifications_supported
      );
    case "About":
      return (
        a.settings.idle_minutes === b.settings.idle_minutes &&
        a.settings.history_cache_mib === b.settings.history_cache_mib &&
        a.updates === b.updates &&
        a.update_preferences === b.update_preferences &&
        a.version === b.version &&
        a.database === b.database &&
        a.application_log === b.application_log &&
        a.crash_log === b.crash_log &&
        a.update_log === b.update_log
      );
  }
}

export function isSettingsAction(command: SettingsCommand): boolean {
  return [
    "navigate",
    "open-chat",
    "open-browser",
    "show-file",
    "copy-tsnet-url",
    "copy-relay-web-url",
    "copy-relay-pairing-code",
  ].includes(command.kind);
}

// Autosaves never disable a page. Longer mutations disable only their own
// controls, leaving navigation and other pages usable without a global flash.
export function settingsCommandScope(
  command: SettingsCommand,
): SettingsSection | undefined {
  switch (command.kind) {
    case "save-descriptions":
      return command.descriptions.kind === "project" ? "Projects" : "Agents";
    case "save-description-prompt":
      return command.target === "project" ? "Projects" : "Agents";
    case "start-service":
    case "stop-service":
    case "restart-service":
    case "apply-service-changes":
    case "cancel-service-changes":
    case "detect-web-proxy":
    case "install-voxl":
    case "set-remote-desktop":
    case "install-asr":
    case "install-asr-dialogue":
    case "uninstall-asr":
    case "set-asr":
    case "set-adb-bridge":
    case "set-relay-egress":
      return "Service";
    case "save-person":
    case "delete-person":
    case "disconnect-remote-desktop":
      return "People";
    case "save-project":
    case "save-github":
    case "check-github":
    case "check-repository":
      return "Projects";
    case "read-library":
    case "save-library":
    case "import-library-skill":
    case "delete-library":
      return "Library";
    case "save-agent":
    case "refresh-agents":
      return "Agents";
    case "save-open-at-login":
    case "test-notification":
      return "Appearance";
    case "restart-update":
      return "About";
  }
}
