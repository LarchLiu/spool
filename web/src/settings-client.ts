import type { UIPreferences } from "./preferences";
import type {
  Online,
  User,
  Agent,
  EntitySummary,
  LibrarySummary,
} from "./types";

export type LibraryBindings = { mcps: string[]; skills: string[] };
export type LibraryMCP = {
  transport: "stdio" | "http" | "sse";
  command?: string;
  args?: string[];
  env?: Record<string, string>;
  url?: string;
  headers?: Record<string, string>;
};
export type LibraryCredentialPatch = {
  env?: Record<string, string | null>;
  headers?: Record<string, string | null>;
};
export type LibraryFile = {
  path: string;
  content: string;
  executable?: boolean;
};
export type LibraryEntry = LibrarySummary & {
  mcp?: LibraryMCP;
  skill?: { name: string; description?: string; files: LibraryFile[] };
};
export type LibraryDetail = LibraryEntry & {
  env_keys?: string[];
  header_keys?: string[];
  references: { id: string; name: string }[];
};

export const settingsSectionGroups = [
  {
    label: "Workspace",
    sections: [
      "Service",
      "Server trust",
      "People",
      "Projects",
      "Library",
      "Agents",
      "Online",
    ],
  },
  { label: "Application", sections: ["Appearance", "Network", "About"] },
] as const;
export const settingsSections = settingsSectionGroups.flatMap(
  ({ sections }) => [...sections],
);
export type SettingsSection = (typeof settingsSections)[number];
export function settingsSectionLabel(section: SettingsSection) {
  return section === "Appearance" ? "General" : section;
}
export type Backend = import("./types").Backend;
export type ServerSettings = {
  server_name?: string;
  web_enabled?: boolean;
  host: string;
  port: number;
  public_url: string;
  web_trusted_proxies?: string;
  web_detected_proxy?: string;
  web_detected_origin?: string;
  idle_minutes: number;
  history_cache_mib: number;
  auto_start: boolean;
  tsnet_enabled: boolean;
  tsnet_hostname: string;
  tsnet_port: number;
  proxy_enabled: boolean;
  use_system_proxy: boolean;
  proxy_url: string;
  no_proxy: string;
  remote_desktop_enabled?: boolean;
  adb_bridge_enabled?: boolean;
  asr_enabled?: boolean;
  relay_enabled?: boolean;
  relay_web_enabled?: boolean;
  // Confirmed by the native service; never included in a generic settings patch.
  relay_egress_origin?: string;
  relay_url?: string;
  relay_lan_port?: number;
};
export type Person = User & {
  disabled: boolean;
  source_user_id?: string;
  remote_desktop?: boolean;
  adb_bridge?: boolean;
};
export type PersonDraft = Person & { password: string };
export type Automation = {
  enabled: boolean;
  interval_minutes: number;
  labels: string[];
  repository: string;
  user_id: string;
  assignee_ids?: string[];
  backend: Backend;
  model?: string;
  effort?: string;
  permission?: string;
};
export type ManagedProject = {
  library_bindings?: LibraryBindings;
  library?: LibrarySummary[];
  id: string;
  name: string;
  summary?: EntitySummary;
  path: string;
  members: string[];
  member_access: Record<string, "read-only" | "control">;
  member_own_access: Record<string, "read-only" | "create">;
  member_upload: Record<string, boolean>;
  archived: boolean;
  shared_chats: boolean;
  shared_local_chats?: boolean;
  allow_external_files?: boolean;
  issues: Automation;
  next_run?: number;
  last_error?: string;
  last_chat?: string;
};
export type CachedAgentModel = { value: string; name: string; group?: string };
export type ManagedAgent = Agent & {
  cached_models?: CachedAgentModel[];
  executable: string;
  resolved_path: string;
  version: string;
  error?: string;
  checked_at: number;
};
export type DescriptionTarget = { kind: "project" | "agent"; target: string };
export type DescriptionEdit = {
  id: string;
  text: string;
  expected_version: string;
  backend?: Backend;
  model?: string;
};
export type DescriptionRequest = DescriptionTarget & {
  id: string;
  backend: Backend;
  model: string;
  reasoning_effort: string;
  prompt: string;
  language: string;
};
export type DescriptionResult = {
  items: DescriptionEdit[];
  backend: Backend;
  model: string;
};
export type UpdatePreferences = {
  automatic_checks: boolean;
  automatic_installs: boolean;
  check_interval_minutes: 30 | 60 | 360 | 720 | 1440;
};
export type ReleaseNotes = {
  version: string;
  name: string;
  body: string;
  url: string;
  published_at: string;
  prerelease: boolean;
};
export type ReleaseHistory = {
  current_version: string;
  target_version: string;
  releases: ReleaseNotes[];
};
export type ServiceChangeTarget = "web" | "relay" | "tsnet";
export type SettingsSnapshot = {
  description_prompts?: Record<string, { default: string; value: string }>;
  section: string;
  // 仅正式 Desktop 的隔离、显式 smoke 私有快照提供；普通客户端默认省略。
  personalization_smoke?: boolean;
  message: string;
  settings: ServerSettings;
  preferences: UIPreferences;
  open_at_login?: boolean;
  open_at_login_loading?: boolean;
  notifications_enabled?: boolean;
  notifications_supported?: boolean;
  update_preferences: UpdatePreferences;
  status: {
    Running: boolean;
    RestartRequired: boolean;
    PendingChanges?: ServiceChangeTarget[];
    WebError?: string;
    WebDetecting?: boolean;
    WebProxyCheck?: {
      ID: string;
      PublicURL: string;
      Host: string;
      Port: number;
      Preflight: boolean;
      Reused: boolean;
      Succeeded: boolean;
      Proxy: string;
      Error: string;
    };
    Address: string;
    Error: string;
    Online: (Online &
      Pick<
        User,
        "nickname" | "avatar" | "source_server_id" | "source_server_name"
      >)[];
    TSNet?: { State: string; AuthURL: string; URL: string; Error: string };
    TSNetOutboundReady?: boolean;
    TSNetAuthKeySet?: boolean;
    Relay?: {
      State: string;
      ServerID: string;
      WebURL?: string;
      LANAddress: string;
      DiscoveryError: string;
      Error?: string;
      RegistrationTokenSet: boolean;
      Registered: boolean;
      Registering: boolean;
    };
    RemoteDesktopConnections?: Record<string, number>;
    Voxl?: {
      installed: boolean;
      upgrade_available?: boolean;
      installing: boolean;
      running: boolean;
      directory: string;
      error?: string;
      install_step?: string;
      application?: string;
    };
    ASR?: {
      installed: boolean;
      meeting_transcription_installed?: boolean;
      dialogue_installed?: boolean;
      dialogue_long_installed?: boolean;
      dialogue_online_install_available?: boolean;
      dialogue_installing?: boolean;
      dialogue_install_step?: string;
      dialogue_error?: string;
      installing: boolean;
      running?: boolean;
      storage_unavailable?: boolean;
      install_step?: string;
      directory: string;
      runtime?: string;
      runtime_version?: string;
      model?: string;
      error?: string;
    };
    ADB?: {
      // Empty when adb is not installed on the host.
      Path: string;
      Devices: { Owner: string; Transport: string; Serial: string }[];
    };
  };
  users: Person[];
  new_person_admin?: boolean;
  projects: ManagedProject[];
  library: LibrarySummary[];
  library_detail?: LibraryDetail;
  agents: ManagedAgent[];
  updates: {
    Enabled: boolean;
    Checking: boolean;
    Installing: boolean;
    Installed: boolean;
    Version: string;
    Notes: string;
    Error: string;
    ErrorPhase: string;
    LastCheck: string;
    Downloaded: number;
    Total: number;
    RequestedVersion?: string;
    RequestedRestart?: boolean;
    WaitingForIdle?: boolean;
  };
  version: string;
  database: string;
  application_log: string;
  crash_log: string;
  update_log: string;
  github_path: string;
  github_state: string;
  github_message: string;
  github_login: string;
  saved_id?: string;
  repository?: string;
};
export type SettingsCommand =
  | {
      kind: "apply-service-changes" | "cancel-service-changes";
      target: ServiceChangeTarget;
    }
  | { kind: "navigate"; section: SettingsSection }
  | {
      kind: "save-settings";
      settings_patch: Partial<Omit<ServerSettings, "relay_egress_origin">>;
    }
  | { kind: "set-relay-egress"; address: string; enabled: boolean }
  | { kind: "detect-web-proxy"; address: string }
  | { kind: "save-tsnet-auth-key"; auth_key: string }
  | { kind: "save-appearance"; preferences_patch: Partial<UIPreferences> }
  | { kind: "save-open-at-login"; enabled: boolean }
  | { kind: "save-notifications"; enabled: boolean }
  | { kind: "set-remote-desktop"; enabled: boolean }
  | { kind: "set-asr"; enabled: boolean }
  | { kind: "set-adb-bridge"; enabled: boolean }
  | { kind: "disconnect-remote-desktop"; target: string }
  | { kind: "unregister-relay"; target: string }
  | { kind: "copy-relay-pairing-code"; text: string }
  | { kind: "test-notification" }
  | { kind: "save-updates"; update_preferences: UpdatePreferences }
  | {
      kind: "save-person";
      person:
        | PersonDraft
        | Pick<Person, "id" | "disabled" | "remote_desktop" | "adb_bridge">;
    }
  | { kind: "save-project"; project: ManagedProject }
  | { kind: "read-library" | "delete-library"; target: string }
  | {
      kind: "save-library";
      item: LibraryEntry;
      credentials?: LibraryCredentialPatch;
    }
  | { kind: "import-library-skill"; item: LibraryEntry; path: string }
  | {
      kind: "save-descriptions";
      descriptions: DescriptionTarget & { items: DescriptionEdit[] };
    }
  | {
      kind: "save-description-prompt";
      target: "project" | "agent";
      text: string;
    }
  | { kind: "delete-person"; target: string }
  | { kind: "save-agent"; backend: Backend; enabled: boolean; path: string }
  | { kind: "save-github" | "check-repository"; path: string }
  | {
      kind: "show-file";
      target: "database" | "application" | "crash" | "update";
    }
  | {
      kind:
        | "open-chat"
        | "open-browser"
        | "tsnet-login"
        | "copy-tsnet-url"
        | "copy-relay-web-url"
        | "start-service"
        | "stop-service"
        | "restart-service"
        | "install-voxl"
        | "install-asr"
        | "install-asr-dialogue"
        | "uninstall-asr"
        | "refresh-agents"
        | "check-github"
        | "check-updates"
        | "install-update"
        | "restart-update";
    };

type NativeRuntime = {
  call: <T>(method: string, ...args: unknown[]) => Promise<T>;
  callWith?: <T>(
    method: string,
    args: unknown[],
    options: { signal?: AbortSignal },
  ) => Promise<T>;
  on: (event: string, listener: (value: unknown) => void) => () => void;
};
function runtime(surface: unknown = globalThis): NativeRuntime | undefined {
  if (typeof surface !== "object" || !surface || !("mygo" in surface)) return;
  const value = surface.mygo;
  if (
    typeof value === "object" &&
    value &&
    "call" in value &&
    typeof value.call === "function" &&
    "on" in value &&
    typeof value.on === "function"
  )
    return value as NativeRuntime;
}
export function hasSettingsBridge(surface: unknown = globalThis) {
  return !!runtime(surface);
}
type SettingsMethod =
  | "Appearance"
  | "UpdateAppearance"
  | "ResetAppearance"
  | "ApplySavedTheme"
  | "ThemeLibrary"
  | "CreateTheme"
  | "RenameTheme"
  | "DuplicateTheme"
  | "RemoveTheme"
  | "Typography"
  | "SetTypography"
  | "Action"
  | "Snapshot"
  | "DelegationPreferences"
  | "SaveDelegationPreferences"
  | "Execute"
  | "ChoosePath"
  | "ReleaseNotes"
  | "TSNetLogin"
  | "TSNetRegister"
  | "RelayPairing"
  | "FederationTrust"
  | "PreviewFederationTrust"
  | "SubmitFederationTrust"
  | "ApproveFederationTrust"
  | "UpdateFederationTrustReturnRoute"
  | "SetFederationTrustProjects"
  | "SetFederationTrustUsers"
  | "RelayDevices"
  | "DecideRelayDevice"
  | "RevokeRelayDevice"
  | "CancelRelayPairing"
  | "AddressQRCode"
  | "CancelWebProxyDetection"
  | "SummarizeDescriptions"
  | "CancelDescriptionSummary"
  | "RegisterRelay";

export function settingsCall<T>(
  method: SettingsMethod,
  ...args: unknown[]
): Promise<T> {
  return settingsCallWith<T>({}, method, ...args);
}

// Use cancellation for read-only work; commands that commit a change retain
// their result even when the page stops waiting for it.
export function settingsCallWith<T>(
  options: { signal?: AbortSignal },
  method: SettingsMethod,
  ...args: unknown[]
): Promise<T> {
  if (options.signal?.aborted) return Promise.reject(options.signal.reason);
  const bridge = runtime();
  if (!bridge)
    return Promise.reject(
      new Error(
        "Desktop settings are only available in the Spool desktop app.",
      ),
    );
  if (options.signal) {
    if (!bridge.callWith)
      return Promise.reject(
        new Error("This desktop runtime does not support canceling calls."),
      );
    return bridge.callWith<T>(`DesktopSettings.${method}`, args, options);
  }
  return bridge.call<T>(`DesktopSettings.${method}`, ...args);
}
export function subscribeSettingsSection(
  listener: (section: SettingsSection) => void,
) {
  return (
    runtime()?.on("spool:settings-section", (value) => {
      if (settingsSections.includes(value as SettingsSection))
        listener(value as SettingsSection);
    }) ?? (() => {})
  );
}
export function subscribeSettingsVisibility(
  listener: (visible: boolean) => void,
) {
  return (
    runtime()?.on("spool:settings-visible", (value) =>
      listener(value === true),
    ) ?? (() => {})
  );
}
export function subscribeSettingsStartup(listener: (enabled: boolean) => void) {
  return (
    runtime()?.on("spool:settings-startup", (value) => {
      if (typeof value === "boolean") listener(value);
    }) ?? (() => {})
  );
}
export function createSettingsPoller(options: {
  intervalMs: number;
  isActive: () => boolean;
  poll: (initial: boolean) => Promise<void>;
  setTimer?: (fn: () => void, ms: number) => unknown;
  clearTimer?: (id: unknown) => void;
}) {
  const setTimer = options.setTimer ?? ((fn, ms) => setTimeout(fn, ms));
  const clearTimer =
    options.clearTimer ??
    ((id) => clearTimeout(id as ReturnType<typeof setTimeout>));
  let disposed = false;
  let inFlight = false;
  let requested = false;
  let timer: unknown;
  const cancelTimer = () => {
    if (timer !== undefined) {
      clearTimer(timer);
      timer = undefined;
    }
  };
  const schedule = () => {
    cancelTimer();
    if (disposed || inFlight || !options.isActive()) return;
    timer = setTimer(() => {
      timer = undefined;
      void run(false);
    }, options.intervalMs);
  };
  const run = async (initial: boolean) => {
    if (disposed) return;
    cancelTimer();
    if (!initial && !options.isActive()) return;
    if (inFlight) {
      requested = true;
      return;
    }
    inFlight = true;
    try {
      await options.poll(initial);
    } finally {
      inFlight = false;
      // 导航、显隐等事件只合并为一次后续刷新，不能中断或叠加慢快照。
      const again = requested;
      requested = false;
      if (!disposed && again && options.isActive()) void run(false);
      else schedule();
    }
  };
  return {
    start() {
      void run(true);
    },
    trigger() {
      void run(false);
    },
    pause() {
      requested = false;
      cancelTimer();
    },
    stop() {
      disposed = true;
      requested = false;
      cancelTimer();
    },
  };
}
export function newPerson(firstLocalPerson = false): PersonDraft {
  return {
    id: "",
    username: "",
    nickname: "",
    password: "",
    disabled: false,
    admin: firstLocalPerson,
    remote_desktop: false,
    adb_bridge: false,
  };
}
export function personForSave(draft: PersonDraft, original: PersonDraft) {
  const { admin, ...person } = draft;
  // Preserve compatibility with older hosts for ordinary member edits. An
  // explicit false is needed only to clear an existing administrator role.
  const role = admin || original.admin ? { admin: !!admin } : {};
  if (draft.source_server_id) {
    const { id, disabled, remote_desktop, adb_bridge } = person;
    return { id, disabled, remote_desktop, adb_bridge };
  }
  return { ...person, ...role };
}
export function newProject(): ManagedProject {
  return {
    id: "",
    name: "",
    path: "",
    members: [],
    member_access: {},
    member_own_access: {},
    member_upload: {},
    archived: false,
    shared_chats: false,
    shared_local_chats: false,
    allow_external_files: true,
    issues: {
      enabled: false,
      interval_minutes: 60,
      labels: [],
      repository: "",
      user_id: "",
      assignee_ids: [],
      backend: "codex",
    },
  };
}
export function projectLibraryBindings(
  project: ManagedProject,
): LibraryBindings {
  return {
    mcps: [
      ...(project.library_bindings?.mcps ??
        project.library
          ?.filter((item) => item.kind === "mcp")
          .map((item) => item.id) ??
        []),
    ],
    skills: [
      ...(project.library_bindings?.skills ??
        project.library
          ?.filter((item) => item.kind === "skill")
          .map((item) => item.id) ??
        []),
    ],
  };
}

// 未使用功能时不发送新字段；清除已有引用必须发送显式空数组。
export function projectForSave(
  draft: ManagedProject,
  original: ManagedProject,
): ManagedProject {
  const next = structuredClone(draft);
  delete next.library;
  const bindings = projectLibraryBindings(draft);
  const before = projectLibraryBindings(original);
  if (
    bindings.mcps.length ||
    bindings.skills.length ||
    before.mcps.length ||
    before.skills.length
  )
    next.library_bindings = bindings;
  else delete next.library_bindings;
  return next;
}

export function projectDraft(project: ManagedProject): ManagedProject {
  const copy = structuredClone(project);
  copy.members ??= [];
  copy.member_access ??= {};
  copy.member_own_access ??= {};
  copy.member_upload ??= {};
  copy.allow_external_files ??= true;
  copy.issues.labels ??= [];
  copy.issues.assignee_ids ??= copy.issues.user_id ? [copy.issues.user_id] : [];
  return copy;
}
export function projectMembers(
  project: ManagedProject,
  members: string[],
): ManagedProject {
  const ids = (project.issues.assignee_ids ?? []).filter((id) =>
    members.includes(id),
  );
  return {
    ...project,
    members,
    member_access: Object.fromEntries(
      members.map((id) => [id, project.member_access?.[id] ?? "control"]),
    ),
    member_own_access: Object.fromEntries(
      members.map((id) => [id, project.member_own_access?.[id] ?? "create"]),
    ),
    member_upload: Object.fromEntries(
      members.map((id) => [id, project.member_upload?.[id] ?? false]),
    ),
    issues: {
      ...project.issues,
      assignee_ids: ids,
      user_id: ids.includes(project.issues.user_id)
        ? project.issues.user_id
        : (ids[0] ?? ""),
    },
  };
}
