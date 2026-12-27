import { userName } from "./user-name";
import { useEffect, useId, useRef, useState, type ReactNode } from "react";
import {
  ArrowUpRight,
  FolderOpen,
  Github,
  Globe,
  Mic,
  MonitorUp,
  Plus,
  Radio,
  RefreshCw,
  ShieldCheck,
  Smartphone,
  Trash2,
} from "lucide-react";
import { AgentIcon } from "./agent-icon";
import { agentName, isACP } from "./agent-presentation";
import { TailscaleIcon } from "./tailscale-icon";
import { UserAvatar } from "./user-avatar";
import { languages, type UIPreferences } from "./preferences";
import {
  newPerson,
  personForSave,
  settingsCall,
  type PersonDraft,
  type Person,
  type ManagedAgent,
  type Backend,
  type UpdatePreferences,
} from "./settings-client";
import { SettingsBack, SettingsList } from "./settings-list";
import { DescriptionEditor } from "./settings-descriptions";
import { usePendingSettings, usePendingSettingsSave } from "./settings-pending";
import { ThemePicker } from "./theme-picker";
import { personalizationSettingsEnabled } from "./personalization-settings";
import { PersonalizationSettings } from "./personalization-settings-entry";
import { VoxlSettings } from "./voxl-settings";
import { ASRSettings } from "./asr-settings";
import { DesktopDelegationPreferences } from "./desktop-delegation-preferences";
import { ADBHostSettings } from "./adb-host-settings";
import { RelayPairing, RelayRegistration } from "./relay-settings";
import { CustomSelect } from "./custom-select";
import { AddressLink, AddressQRButton } from "./address-actions";
import {
  NetworkSettingsAutosave,
  ServiceSettingsAutosave,
} from "./settings-autosave";
import { UpdateCheckInterval } from "./update-controls";
import { ReleaseNotesPanel } from "./release-notes";
import {
  Card,
  CopyAddressButton,
  Row,
  Toggle,
  TextField,
  PathField,
  Hint,
  SettingsError,
  submit,
  knownMessage,
  type PageProps,
} from "./settings-ui";

function useSettingsAutosave<
  T extends ServiceSettingsAutosave | NetworkSettingsAutosave,
>(
  { data, run }: Pick<PageProps, "data" | "run">,
  Autosave: new (
    ...args: ConstructorParameters<typeof ServiceSettingsAutosave>
  ) => T,
) {
  const { registerServiceDraft } = usePendingSettings();
  const runRef = useRef(run);
  runRef.current = run;
  const [, redraw] = useState(0);
  const [autosave] = useState(
    () =>
      new Autosave(
        data.settings,
        async (settings_patch) =>
          (await runRef.current({ kind: "save-settings", settings_patch }))
            ?.settings,
        () => redraw((value) => value + 1),
      ),
  );
  useEffect(() => autosave.sync(data.settings), [autosave, data.settings]);
  useEffect(
    () => registerServiceDraft(autosave),
    [registerServiceDraft, autosave],
  );
  return autosave;
}

export function NetworkPage({ data, run, t }: PageProps) {
  const autosave = useSettingsAutosave({ data, run }, NetworkSettingsAutosave);
  const draft = autosave.draft;
  const customDisabled = !draft.proxy_enabled || draft.use_system_proxy;
  return (
    <>
      <Card title={t("Proxy")}>
        <Row
          title={t("Enable proxy")}
          help={t(
            "Allow proxies for Spool's built-in requests. Turn off to connect directly, ignoring system, custom and environment proxies.",
          )}
        >
          <Toggle
            label={t("Enable proxy")}
            value={draft.proxy_enabled}
            onChange={(value) => {
              autosave.edit("proxy_enabled", value);
              void autosave.commit("proxy_enabled");
            }}
          />
        </Row>
        <Row
          title={t("Use system proxy")}
          help={t(
            "Use macOS system HTTP/HTTPS proxies, including updates and Tailscale. Environment proxies take priority; custom settings below are ignored while this is on.",
          )}
        >
          <Toggle
            label={t("Use system proxy")}
            value={draft.use_system_proxy}
            disabled={!draft.proxy_enabled}
            onChange={(value) => {
              autosave.edit("use_system_proxy", value);
              void autosave.commit("use_system_proxy");
            }}
          />
        </Row>
        <TextField
          icon={<Globe size={15} />}
          title={t("Proxy URL")}
          value={draft.proxy_url}
          placeholder="http://127.0.0.1:8889"
          disabled={customDisabled}
          help={t(
            "Custom HTTP(S) or SOCKS5 proxy for Spool's built-in requests. Used when proxy is enabled and system proxy is off. Leave blank to inherit environment proxies.",
          )}
          onChange={(value) => autosave.edit("proxy_url", value)}
          onCommit={() => void autosave.commit("proxy_url")}
        />
        <TextField
          icon={<Globe size={15} />}
          title={t("No proxy")}
          value={draft.no_proxy}
          placeholder="localhost,127.0.0.1"
          disabled={customDisabled}
          help={t(
            "Comma-separated hosts or IP ranges that should bypass the proxy. Leave blank to inherit NO_PROXY. Loopback always connects directly.",
          )}
          onChange={(value) => autosave.edit("no_proxy", value)}
          onCommit={() => void autosave.commit("no_proxy")}
        />
      </Card>
    </>
  );
}

const serviceTabs = [
  { key: "web", label: "Web", icon: Globe },
  { key: "relay", label: "Relay", icon: Radio },
  { key: "tsnet", label: "Tailscale", icon: TailscaleIcon },
  { key: "desktop", label: "Remote desktop", icon: MonitorUp },
  { key: "asr", label: "Voice input", icon: Mic },
  { key: "adb", label: "ADB bridge", icon: Smartphone },
] as const;
type ServiceTab = (typeof serviceTabs)[number]["key"];

function ServiceTabPanel({
  id,
  tab,
  active,
  children,
}: {
  id: string;
  tab: ServiceTab;
  active: ServiceTab;
  children: ReactNode;
}) {
  return (
    <div
      className="settings-service-panel"
      role="tabpanel"
      id={`${id}-panel-${tab}`}
      aria-labelledby={`${id}-tab-${tab}`}
      hidden={active !== tab}
      tabIndex={0}
    >
      {children}
    </div>
  );
}

export function ServicePage({ data, run, t }: PageProps) {
  const autosave = useSettingsAutosave({ data, run }, ServiceSettingsAutosave);
  const draft = autosave.draft;
  const tabsID = useId();
  const [activeTab, setActiveTab] = useState<ServiceTab>("web");
  const webCheck = data.status.WebProxyCheck;
  const webCheckMatches =
    webCheck?.PublicURL === draft.public_url.trim().replace(/\/$/, "") &&
    webCheck?.Host === draft.host &&
    webCheck?.Port === Number(draft.port);
  const webDetecting = data.status.WebDetecting;
  const webDetected = !webDetecting && webCheckMatches && webCheck?.Succeeded;
  const webError = webCheck
    ? webCheckMatches
      ? webCheck.Error
      : undefined
    : data.status.WebError;
  const webPending = data.status.PendingChanges?.includes("web");
  const cancelWebCheck = () => {
    if (!webCheck?.ID) return;
    void settingsCall<boolean>("CancelWebProxyDetection", webCheck.ID).catch(
      () => {},
    );
  };
  // A preceding save can acknowledge after the user has already typed a newer
  // draft. Cancel that newly visible old job as well as the one seen on input.
  useEffect(() => {
    if (!webCheck?.ID) return;
    // The autosave synchronization effect above may already have normalized an
    // acknowledged draft; inspect that value rather than the preceding render.
    const current = autosave.draft;
    if (
      webCheck.PublicURL === current.public_url.trim().replace(/\/$/, "") &&
      webCheck.Host === current.host &&
      webCheck.Port === Number(current.port)
    )
      return;
    void settingsCall<boolean>("CancelWebProxyDetection", webCheck.ID).catch(
      () => {},
    );
  }, [autosave, webCheck, webCheckMatches]);
  const [registeredRelayURL, setRegisteredRelayURL] = useState<string>();
  const [registeringRelay, setRegisteringRelay] = useState(false);
  const [unregisterError, setUnregisterError] = useState("");
  useEffect(() => setUnregisterError(""), [data.settings.relay_url]);
  useEffect(() => {
    if (
      data.status.Relay?.Registered ||
      registeredRelayURL !== data.settings.relay_url
    )
      setRegisteredRelayURL(undefined);
  }, [
    data.status.Relay?.Registered,
    data.settings.relay_url,
    registeredRelayURL,
  ]);
  const relayRegistered =
    draft.relay_url === data.settings.relay_url &&
    (data.status.Relay?.Registered || registeredRelayURL === draft.relay_url);
  const relayRegistering = registeringRelay || data.status.Relay?.Registering;
  const [savingRelayEgress, setSavingRelayEgress] = useState(false);
  const relayEgressPending = useRef(false);
  const relayEgressAllowed = Boolean(data.settings.relay_egress_origin);
  const relayEgressAddress = data.settings.relay_url;
  const relayEgressDisabled =
    savingRelayEgress ||
    !relayEgressAddress ||
    draft.relay_url !== relayEgressAddress ||
    (!relayEgressAllowed &&
      (!data.settings.relay_enabled ||
        !draft.relay_enabled ||
        !relayRegistered ||
        relayRegistering));
  const relayActive =
    draft.relay_enabled ||
    data.status.Relay?.State === "connecting" ||
    data.status.Relay?.State === "reconnecting" ||
    data.status.Relay?.State === "connected";
  const relayAddress = (
    <div
      className="settings-relay-section"
      role="group"
      aria-label={t("Relay HTTPS address")}
    >
      <TextField
        title={t("Relay HTTPS address")}
        value={draft.relay_url}
        disabled={relayRegistering || draft.relay_enabled}
        onChange={(v) => autosave.edit("relay_url", v)}
        onCommit={() => void autosave.commit("relay_url")}
      />
      {!relayRegistered && (
        <RelayRegistration
          data={data}
          t={t}
          disabled={draft.relay_url !== data.settings.relay_url}
          onRegistered={() => setRegisteredRelayURL(data.settings.relay_url)}
          onBusyChange={setRegisteringRelay}
        />
      )}
      {!relayActive && relayRegistered && (
        <div className="settings-card-actions">
          <button
            type="button"
            disabled={
              relayRegistering || draft.relay_url !== data.settings.relay_url
            }
            onClick={async () => {
              setRegisteringRelay(true);
              setUnregisterError("");
              try {
                const result = await run({
                  kind: "unregister-relay",
                  target: data.settings.relay_url ?? "",
                });
                if (result) setRegisteredRelayURL(undefined);
              } catch (error) {
                setUnregisterError(
                  error instanceof Error ? error.message : String(error),
                );
              } finally {
                setRegisteringRelay(false);
              }
            }}
          >
            {t(relayRegistering ? "Unregistering…" : "Unregister")}
          </button>
        </div>
      )}
      <SettingsError
        message={unregisterError}
        t={t}
        onDismiss={() => setUnregisterError("")}
      />
    </div>
  );
  const [authKey, setAuthKey] = useState("");
  const [requestingLogin, setRequestingLogin] = useState(false);
  const [loginError, setLoginError] = useState("");
  const loginAttempt = useRef(0);
  const [registeringKey, setRegisteringKey] = useState(false);
  const [registrationError, setRegistrationError] = useState("");
  const [authRegistered, setAuthRegistered] = useState(false);
  const tailnet = data.status.TSNet;
  useEffect(() => {
    if (tailnet?.State === "Running" || !data.settings.tsnet_enabled)
      setAuthRegistered(false);
  }, [tailnet?.State, data.settings.tsnet_enabled]);
  const canLogin =
    !registeringKey &&
    (!draft.tsnet_enabled ||
      (!authRegistered &&
        (tailnet?.State === "NeedsLogin" ||
          tailnet?.State === "NoState" ||
          Boolean(tailnet?.AuthURL))));
  const tailnetState =
    tailnet?.State === "Running"
      ? t("Connected")
      : authRegistered || tailnet?.State === "Registered"
        ? t("Registered")
        : registeringKey || tailnet?.State === "Registering"
          ? t("Registering…")
          : tailnet?.State === "NeedsLogin"
            ? t("Waiting for Tailscale login")
            : tailnet?.State === "NeedsMachineAuth"
              ? t("Waiting for device approval")
              : tailnet?.State === "Error"
                ? t("Tailscale unavailable")
                : tailnet?.State === "Starting" || tailnet?.State === "NoState"
                  ? t("Starting Tailscale")
                  : t("Stopped");
  return (
    <>
      <Card title={t("Spool service")}>
        <TextField
          title={t("Server name")}
          value={draft.server_name}
          placeholder="Home"
          onChange={(value) => autosave.edit("server_name", value)}
          onCommit={() => void autosave.commit("server_name")}
        />
        <Row title={t("Service status")}>
          <span
            className={`settings-state${data.status.Running ? " online" : ""}`}
          >
            <span className="settings-status-dot" />
            {t(data.status.Running ? "Running" : "Stopped")}
          </span>
        </Row>
        <Row title={t("Start Spool service on application launch")}>
          <Toggle
            label={t("Start Spool service on application launch")}
            value={draft.auto_start}
            onChange={(v) => {
              autosave.edit("auto_start", v);
              void autosave.commit("auto_start");
            }}
          />
        </Row>
        <div className="settings-card-actions">
          <button
            type="button"
            className="settings-primary"
            disabled={data.status.Running}
            onClick={() => void run({ kind: "start-service" })}
          >
            {t("Start service")}
          </button>
          <button
            type="button"
            disabled={!data.status.Running}
            onClick={() => void run({ kind: "stop-service" })}
          >
            {t("Stop service")}
          </button>
        </div>
      </Card>
      <SettingsError message={data.status.Error} t={t} />
      <div
        className="settings-service-tabs"
        role="tablist"
        aria-label={t("Service")}
      >
        {serviceTabs.map(({ key, label, icon: Icon }, index) => (
          <button
            key={key}
            type="button"
            role="tab"
            id={`${tabsID}-tab-${key}`}
            aria-controls={`${tabsID}-panel-${key}`}
            aria-selected={activeTab === key}
            tabIndex={activeTab === key ? 0 : -1}
            data-service-tab={key}
            onClick={() => setActiveTab(key)}
            onKeyDown={(event) => {
              if (event.nativeEvent.isComposing) return;
              const next =
                event.key === "ArrowRight"
                  ? (index + 1) % serviceTabs.length
                  : event.key === "ArrowLeft"
                    ? (index - 1 + serviceTabs.length) % serviceTabs.length
                    : event.key === "Home"
                      ? 0
                      : event.key === "End"
                        ? serviceTabs.length - 1
                        : -1;
              if (next < 0) return;
              event.preventDefault();
              setActiveTab(serviceTabs[next].key);
              event.currentTarget.parentElement
                ?.querySelector<HTMLButtonElement>(
                  `[data-service-tab="${serviceTabs[next].key}"]`,
                )
                ?.focus();
            }}
          >
            <Icon size={15} aria-hidden="true" />
            {t(label)}
          </button>
        ))}
      </div>
      <ServiceTabPanel id={tabsID} tab="web" active={activeTab}>
        <Card title={t("Web access")}>
          <Row
            title={t("Enable Web access")}
            help={t("Access Spool in your browser.")}
          >
            <Toggle
              label={t("Enable Web access")}
              value={draft.web_enabled}
              onChange={(value) => {
                cancelWebCheck();
                autosave.edit("web_enabled", value);
                void autosave.commit("web_enabled");
              }}
            />
          </Row>
          {data.status.Running && data.status.Address && (
            <Row title={t("Active listen address")}>
              <AddressLink
                address={`http://${data.status.Address.replace(/^0\.0\.0\.0:/, "127.0.0.1:").replace(/^\[::\]:/, "[::1]:")}`}
                t={t}
              />
              <code>{data.status.Address}</code>
            </Row>
          )}
          <Row
            title={t("Allow LAN access")}
            help={t(
              "Listen on all network interfaces. Remote access requires HTTPS through a trusted reverse proxy; direct HTTP is blocked.",
            )}
          >
            <Toggle
              label={t("Allow LAN access")}
              value={
                !["localhost", "::1", "0:0:0:0:0:0:0:1"].includes(draft.host) &&
                !draft.host.startsWith("127.")
              }
              disabled={!draft.web_enabled}
              onChange={(value) => {
                cancelWebCheck();
                autosave.edit("host", value ? "0.0.0.0" : "127.0.0.1");
                void autosave.commit("host");
              }}
            />
          </Row>
          <TextField
            title={t("HTTP port")}
            type="number"
            value={draft.port}
            min={1}
            max={65535}
            disabled={!draft.web_enabled}
            onChange={(v) => {
              cancelWebCheck();
              autosave.edit("port", v);
            }}
            onCommit={() => void autosave.commit("port")}
            required
          />
          <TextField
            title={t("Public URL")}
            beforeInput={
              <>
                <AddressLink
                  address={draft.public_url}
                  t={t}
                  disabled={!draft.web_enabled}
                />
                <AddressQRButton
                  address={draft.public_url}
                  title={t("Public URL")}
                  t={t}
                  disabled={!draft.web_enabled}
                />
              </>
            }
            value={draft.public_url}
            disabled={!draft.web_enabled}
            placeholder="https://spool.example.com"
            help={t(
              "Changes to the public HTTPS address or HTTP port are checked automatically. Apply changes to activate them; Web access is checked again after starting.",
            )}
            onChange={(v) => {
              cancelWebCheck();
              autosave.edit("public_url", v);
            }}
            onCommit={() => void autosave.commit("public_url")}
          />
          <div className="settings-card-actions">
            <button
              type="button"
              data-detect-web
              disabled={
                webDetecting ||
                !draft.web_enabled ||
                !data.status.Running ||
                draft.public_url !== data.settings.public_url ||
                draft.host !== data.settings.host ||
                Number(draft.port) !== data.settings.port ||
                !draft.public_url.trim()
              }
              onClick={() => {
                void run({
                  kind: "detect-web-proxy",
                  address: draft.public_url,
                });
              }}
            >
              {t(webDetecting ? "Detecting…" : "Detect")}
            </button>
          </div>
          {webDetected && (
            <p className="settings-hint" role="status">
              {t(
                webCheck?.Preflight
                  ? webPending
                    ? "Preflight succeeded. Apply changes to activate this configuration."
                    : "Preflight succeeded."
                  : "Detection succeeded. Your public address is ready to use.",
              )}
              {webCheck?.Preflight && webCheck.Reused && webPending && (
                <>
                  {" "}
                  {t(
                    "The current Web listener was used. The new configuration will be checked again after applying.",
                  )}
                </>
              )}
            </p>
          )}
          <details className="settings-advanced">
            <summary>{t("Advanced settings")}</summary>
            {webDetected && webCheck?.Preflight && webCheck.Proxy && (
              <p className="settings-hint" data-preflight-web-proxy>
                {t("Proxy address found by preflight")}:{" "}
                <code>{webCheck.Proxy}</code>
              </p>
            )}
            {!webPending &&
              data.settings.web_detected_origin === draft.public_url &&
              data.settings.web_detected_proxy && (
                <p className="settings-hint" data-detected-web-proxy>
                  {t("Detected proxy address")}:{" "}
                  <code>{data.settings.web_detected_proxy}</code>
                </p>
              )}
            <TextField
              title={t("Web trusted proxies")}
              value={draft.web_trusted_proxies}
              disabled={!draft.web_enabled}
              placeholder="127.0.0.0/8,::1/128"
              help={t(
                "Detected addresses are managed automatically. Add entries here only for a custom proxy setup.",
              )}
              onChange={(v) => {
                cancelWebCheck();
                autosave.edit("web_trusted_proxies", v);
              }}
              onCommit={() => void autosave.commit("web_trusted_proxies")}
            />
          </details>
          <SettingsError message={webError} t={t} />
        </Card>
      </ServiceTabPanel>
      <ServiceTabPanel id={tabsID} tab="relay" active={activeTab}>
        <Card title={t("Spool Relay")}>
          <Row
            title={t("Enable Spool Relay")}
            help={t(
              relayRegistered
                ? "Phones prefer a verified LAN connection and use the relay when away."
                : "Register this server with the relay before enabling it.",
            )}
          >
            {draft.relay_enabled && (
              <span
                className={`settings-state${data.status.Relay?.State === "connected" ? " online" : ""}`}
                role="status"
                aria-label={t("Relay status")}
                title={
                  data.status.Relay?.DiscoveryError
                    ? knownMessage(data.status.Relay.DiscoveryError, t)
                    : undefined
                }
              >
                <span className="settings-status-dot" />
                {knownMessage(
                  data.status.Relay?.State === "disabled"
                    ? "stopped"
                    : (data.status.Relay?.State ?? "stopped"),
                  t,
                )}
              </span>
            )}
            <Toggle
              label={t("Enable Spool Relay")}
              value={draft.relay_enabled}
              disabled={
                relayRegistering || (!draft.relay_enabled && !relayRegistered)
              }
              onChange={(v) => {
                autosave.edit("relay_enabled", v);
                void autosave.commit("relay_enabled");
              }}
            />
          </Row>
          {relayAddress}
          <TextField
            title={t("Secure LAN port")}
            value={draft.relay_lan_port}
            type="number"
            min={1}
            max={65535}
            onChange={(v) => autosave.edit("relay_lan_port", v)}
            onCommit={() => void autosave.commit("relay_lan_port")}
          />
          <div
            className="settings-relay-section"
            role="group"
            aria-label={t("Public internet access")}
          >
            <Row
              title={t("Public internet access")}
              help={t(
                "Access this workspace at the relay HTTPS address. The relay can read Web data. Use caution when enabling this for an untrusted third-party service. The mobile app uses end-to-end encryption and is not affected.",
              )}
            >
              <Toggle
                label={t("Public internet access")}
                value={draft.relay_web_enabled}
                disabled={!draft.relay_enabled}
                onChange={(value) => {
                  autosave.edit("relay_web_enabled", value);
                  void autosave.commit("relay_web_enabled");
                }}
              />
            </Row>
            {draft.relay_web_enabled && data.status.Relay?.WebURL && (
              <Row
                title={t("Public Web address")}
                help={data.status.Relay.WebURL}
              >
                <AddressQRButton
                  address={data.status.Relay.WebURL}
                  title={t("Public Web address")}
                  t={t}
                />
                <CopyAddressButton
                  key={data.status.Relay.WebURL}
                  t={t}
                  kind="copy-relay-web-url"
                  iconOnly
                />
              </Row>
            )}
          </div>
          <SettingsError message={data.status.Relay?.Error} t={t} />
          <Row
            title={t("Allow Relay outbound access")}
            help={t(
              "Allow only the saved Relay address to use this server for Google OAuth and FCM over HTTPS. Credentials stay on the Relay. Changing to a different origin clears permission.",
            )}
          >
            <Toggle
              label={t("Allow Relay outbound access")}
              value={relayEgressAllowed}
              disabled={relayEgressDisabled}
              onChange={async (enabled) => {
                if (
                  relayEgressDisabled ||
                  relayEgressPending.current ||
                  !relayEgressAddress
                )
                  return;
                relayEgressPending.current = true;
                setSavingRelayEgress(true);
                try {
                  await run({
                    kind: "set-relay-egress",
                    address: relayEgressAddress,
                    enabled,
                  });
                } finally {
                  relayEgressPending.current = false;
                  setSavingRelayEgress(false);
                }
              }}
            />
          </Row>
          <RelayPairing data={data} t={t} active={activeTab === "relay"} />
        </Card>
      </ServiceTabPanel>
      <ServiceTabPanel id={tabsID} tab="tsnet" active={activeTab}>
        <Card title="Tailscale">
          <div
            className="settings-relay-section"
            role="group"
            aria-label={t("Enable embedded Tailscale")}
          >
            <Row
              title={t("Enable embedded Tailscale")}
              help={t(
                "Enable MagicDNS and HTTPS certificates in the Tailscale admin DNS settings. Spool login is still required. The existing Android APK only needs this HTTPS address.",
              )}
            >
              <span
                className={`settings-state${tailnet?.State === "Running" ? " online" : ""}`}
                role="status"
                aria-label={t("Tailnet status")}
              >
                <span className="settings-status-dot" />
                {tailnetState}
              </span>
              <Toggle
                label={t("Enable embedded Tailscale")}
                value={draft.tsnet_enabled}
                onChange={(v) => {
                  autosave.edit("tsnet_enabled", v);
                  void autosave.commit("tsnet_enabled");
                }}
              />
            </Row>
            {tailnet?.State === "Running" && tailnet.URL && (
              <Row
                title={t("Tailnet HTTPS address")}
                help={<code>{tailnet.URL}</code>}
              >
                <AddressQRButton
                  address={tailnet.URL}
                  title={t("Tailnet HTTPS address")}
                  t={t}
                />
                <CopyAddressButton key={tailnet.URL} t={t} iconOnly />
              </Row>
            )}
          </div>
          <TextField
            title={t("Tailscale node name")}
            value={draft.tsnet_hostname}
            onChange={(v) => autosave.edit("tsnet_hostname", v)}
            onCommit={() => void autosave.commit("tsnet_hostname")}
            required
          />
          <TextField
            title={t("Tailnet HTTPS port")}
            value={draft.tsnet_port}
            type="number"
            min={1}
            max={65535}
            onChange={(v) => autosave.edit("tsnet_port", v)}
            onCommit={() => void autosave.commit("tsnet_port")}
            help={t(
              "This port belongs to the embedded node, not the host computer.",
            )}
            required
          />
          <div
            className="settings-relay-section"
            role="group"
            aria-label={t("Tailscale Auth Key (optional)")}
          >
            <TextField
              title={t("Tailscale Auth Key (optional)")}
              type="password"
              value={authKey}
              disabled={registeringKey}
              onChange={setAuthKey}
              help={t(
                "Click Use Auth Key to register now without stopping Spool. The key is never saved in settings.",
              )}
            />
            <div className="settings-card-actions">
              <button
                type="button"
                disabled={
                  registeringKey || !authKey.trim() || !draft.tsnet_enabled
                }
                onClick={async () => {
                  loginAttempt.current++;
                  setRequestingLogin(false);
                  setLoginError("");
                  setRegistrationError("");
                  setAuthRegistered(false);
                  setRegisteringKey(true);
                  try {
                    await settingsCall<boolean>("TSNetRegister", authKey);
                    setAuthKey("");
                    setAuthRegistered(true);
                  } catch (error) {
                    setRegistrationError(
                      error instanceof Error ? error.message : String(error),
                    );
                  } finally {
                    setRegisteringKey(false);
                  }
                }}
              >
                {t(
                  registeringKey
                    ? "Registering with Auth Key..."
                    : "Use Auth Key",
                )}
              </button>
            </div>
            <SettingsError
              message={registrationError}
              t={t}
              onDismiss={() => setRegistrationError("")}
            />
          </div>
          {canLogin && (
            <div className="settings-card-actions">
              <button
                type="button"
                disabled={requestingLogin}
                onClick={async () => {
                  const attempt = ++loginAttempt.current;
                  setRequestingLogin(true);
                  setLoginError("");
                  try {
                    await settingsCall<boolean>("TSNetLogin");
                  } catch (error) {
                    if (attempt === loginAttempt.current)
                      setLoginError(
                        error instanceof Error ? error.message : String(error),
                      );
                  } finally {
                    if (attempt === loginAttempt.current)
                      setRequestingLogin(false);
                  }
                }}
              >
                {t(
                  requestingLogin
                    ? "Getting login link..."
                    : "Sign in to Tailscale",
                )}
                <ArrowUpRight size={14} />
              </button>
            </div>
          )}
          <SettingsError
            message={loginError}
            t={t}
            onDismiss={() => setLoginError("")}
          />
          {canLogin && draft.tsnet_enabled && !tailnet?.AuthURL && (
            <Hint>
              {t(
                "This node is not signed in yet. Click Sign in to request its login link. If no link is available, check network access to Tailscale.",
              )}
            </Hint>
          )}
          <SettingsError message={tailnet?.Error} t={t}>
            <p>{tailnet?.Error}</p>
            <button
              type="button"
              onClick={() =>
                void run({ kind: "apply-service-changes", target: "tsnet" })
              }
            >
              {t("Reconnect Tailscale")}
            </button>
          </SettingsError>
        </Card>
      </ServiceTabPanel>
      <ServiceTabPanel id={tabsID} tab="desktop" active={activeTab}>
        <VoxlSettings data={data} run={run} t={t} />
      </ServiceTabPanel>
      <ServiceTabPanel id={tabsID} tab="asr" active={activeTab}>
        <ASRSettings data={data} run={run} t={t} />
      </ServiceTabPanel>
      <ServiceTabPanel id={tabsID} tab="adb" active={activeTab}>
        <ADBHostSettings data={data} run={run} t={t} />
      </ServiceTabPanel>
    </>
  );
}

export function PeoplePage({ data, run, t }: PageProps) {
  const [draft, setDraft] = useState<PersonDraft>(newPerson);
  const [editing, setEditing] = useState(false);
  const [original, setOriginal] = useState<PersonDraft>(newPerson);
  const [deleting, setDeleting] = useState<string>();
  const [deletePending, setDeletePending] = useState(false);
  const form = useRef<HTMLFormElement>(null);
  const deleteConfirmation = useRef<HTMLDivElement>(null);
  const source = draft.source_server_id;
  const active = data.users.filter((person) => !person.disabled);
  const disabled = data.users.filter((person) => person.disabled);
  useEffect(() => {
    deleteConfirmation.current?.scrollIntoView({ block: "nearest" });
  }, [deleting]);
  const select = (id: string) => {
    const person = data.users.find((person) => person.id === id);
    if (person) edit({ ...person, password: "" });
  };
  const administratorIcon = (person: Person) =>
    person.admin && (
      <span
        className="settings-person-remote-icon"
        role="img"
        aria-label={t("Administrator")}
        title={t("Administrator")}
      >
        <ShieldCheck size={17} aria-hidden="true" />
      </span>
    );
  const disabledItem = (person: Person) => ({
    id: person.id,
    title: userName(person),
    description: person.source_server_id
      ? t("Federation source: {server}", {
          server: person.source_server_name || person.source_server_id,
        })
      : person.username,
    status: [person.source_server_id && t("Federated sign-in"), t("Disabled")]
      .filter(Boolean)
      .join(" · "),
    icon: <UserAvatar person={person} size={34} />,
    action: (
      <div className="settings-person-remote">
        {administratorIcon(person)}
        <button
          type="button"
          className="settings-destructive"
          disabled={deletePending}
          aria-label={t("Delete person {name}", {
            name: userName(person),
          })}
          onClick={() => setDeleting(person.id)}
        >
          <Trash2 size={15} aria-hidden="true" />
          {t("Delete")}
        </button>
      </div>
    ),
    details: deleting === person.id && (
      <div
        ref={deleteConfirmation}
        className="settings-person-delete-confirm"
        role="group"
        aria-label={t("Delete person {name}?", {
          name: userName(person),
        })}
      >
        <p>
          {t("Delete person {name}?", {
            name: userName(person),
          })}
        </p>
        <p>
          {t(
            "This removes the person from management and keeps their chat history. The account cannot be restored.",
          )}
        </p>
        <button
          type="button"
          className="settings-destructive"
          disabled={deletePending}
          onClick={async () => {
            setDeletePending(true);
            try {
              const next = await run({
                kind: "delete-person",
                target: person.id,
              });
              if (next) setDeleting(undefined);
            } finally {
              setDeletePending(false);
            }
          }}
        >
          {t("Delete")}
        </button>
        <button
          type="button"
          disabled={deletePending}
          onClick={() => setDeleting(undefined)}
        >
          {t("Cancel")}
        </button>
      </div>
    ),
  });
  const edit = (person: PersonDraft) => {
    setDraft(person);
    setOriginal(person);
    setEditing(true);
  };
  const save = async () => {
    const next = await run({
      kind: "save-person",
      person: personForSave(draft, original),
    });
    const person = next?.users.find((person) => person.id === next.saved_id);
    if (person) edit({ ...person, password: "" });
  };
  usePendingSettingsSave({
    id: "person",
    section: "People",
    title: `${t("People")} · ${userName(draft) || t("New person")}`,
    label: t("Save person"),
    dirty:
      editing &&
      (!draft.id || JSON.stringify(draft) !== JSON.stringify(original)),
    save: () => form.current?.requestSubmit(),
    cancel: () => {
      const person = data.users.find((person) => person.id === draft.id);
      if (person) edit({ ...person, password: "" });
      else {
        setDraft(newPerson());
        setEditing(false);
      }
    },
  });
  if (!editing)
    return (
      <>
        <Hint>
          {t(
            "External people appear after their first trusted sign-in. Manage account access here and project permissions in Projects.",
          )}
        </Hint>
        <SettingsList
          label={t("People")}
          summary={t("{count} people", { count: active.length })}
          empty={t(
            "No enabled people. Create an account or enable a disabled person.",
          )}
          items={active.map((person) => ({
            id: person.id,
            title: userName(person),
            description: person.source_server_id
              ? t("Federation source: {server}", {
                  server: person.source_server_name || person.source_server_id,
                })
              : person.username,
            status: person.source_server_id ? t("Federated sign-in") : "",
            action: (person.admin ||
              person.remote_desktop ||
              person.adb_bridge) && (
              <div className="settings-person-remote">
                {administratorIcon(person)}
                {person.adb_bridge && (
                  <span
                    className="settings-person-remote-icon"
                    role="img"
                    aria-label={t("ADB bridge allowed")}
                    title={t("ADB bridge allowed")}
                  >
                    <Smartphone size={17} aria-hidden="true" />
                  </span>
                )}
                {person.remote_desktop && (
                  <>
                    <span
                      className="settings-person-remote-icon"
                      role="img"
                      aria-label={t("Remote desktop allowed")}
                      title={t("Remote desktop allowed")}
                    >
                      <MonitorUp size={17} aria-hidden="true" />
                    </span>
                    <span
                      className={`settings-remote-count${(data.status.RemoteDesktopConnections?.[person.id] ?? 0) > 0 ? " is-connected" : ""}`}
                      role="status"
                      aria-label={t("Remote connections · {count}", {
                        count:
                          data.status.RemoteDesktopConnections?.[person.id] ??
                          0,
                      })}
                      title={t("Remote connections · {count}", {
                        count:
                          data.status.RemoteDesktopConnections?.[person.id] ??
                          0,
                      })}
                    >
                      {data.status.RemoteDesktopConnections?.[person.id] ?? 0}
                    </span>
                    {(data.status.RemoteDesktopConnections?.[person.id] ?? 0) >
                      0 && (
                      <button
                        type="button"
                        aria-label={`${t("Disconnect desktop")} · ${userName(person)}`}
                        onClick={() =>
                          void run({
                            kind: "disconnect-remote-desktop",
                            target: person.id,
                          })
                        }
                      >
                        {t("Disconnect desktop")}
                      </button>
                    )}
                  </>
                )}
              </div>
            ),
            icon: <UserAvatar person={person} size={34} />,
          }))}
          onSelect={select}
          action={
            <button
              type="button"
              className="settings-primary"
              data-new-entity
              onClick={() => edit(newPerson(data.new_person_admin ?? false))}
            >
              <Plus size={15} />
              {t("New person")}
            </button>
          }
        />
        {disabled.length > 0 && (
          <details className="settings-group settings-people-disabled">
            <summary>{t("Disabled people")}</summary>
            <SettingsList
              label={t("Disabled people")}
              summary={t("{count} people", { count: disabled.length })}
              empty={t("No people yet. Create an account to get started.")}
              items={disabled.map(disabledItem)}
              onSelect={select}
            />
          </details>
        )}
      </>
    );
  return (
    <>
      <SettingsBack
        label={t("Back to list")}
        onClick={() => {
          setDraft((value) => ({ ...value, password: "" }));
          setEditing(false);
        }}
      />
      <form ref={form} onSubmit={(e) => submit(e, () => void save())}>
        {source && (
          <Hint>
            {t("Federation source: {server}", {
              server: draft.source_server_name || source,
            })}
            <br />
            {source}
            <br />
            {t(
              "This account’s identity is managed by its source server. Only local access can be changed here.",
            )}
          </Hint>
        )}
        <Card title={draft.id ? t("Edit person") : t("New person")}>
          {source ? (
            <>
              <Row title={t("Source user ID")} help={draft.source_user_id} />
              <Row title={t("Display name")} help={userName(draft)} />
            </>
          ) : (
            <>
              <TextField
                title={t("Username")}
                value={draft.username}
                onChange={(v) => setDraft({ ...draft, username: v })}
                required
              />
              <TextField
                title={t("Display name")}
                value={draft.nickname}
                onChange={(v) => setDraft({ ...draft, nickname: v })}
                required
              />
              <Row
                title={t("Password")}
                help={t(
                  "Password (12–72 bytes; blank keeps existing password)",
                )}
              >
                <input
                  aria-label={t("Password")}
                  type="password"
                  value={draft.password}
                  autoComplete="new-password"
                  onChange={(e) =>
                    setDraft({ ...draft, password: e.target.value })
                  }
                  required={!draft.id}
                />
              </Row>
            </>
          )}
          {!source && (
            <Row
              title={t("Administrator")}
              help={t("The first local person is an administrator by default.")}
            >
              <Toggle
                label={t("Administrator")}
                value={!!draft.admin}
                onChange={(admin) => setDraft({ ...draft, admin })}
              />
            </Row>
          )}
          <Row
            title={t("Allow remote desktop connection")}
            help={t(
              "Allows control of this computer's entire desktop, beyond project permissions.",
            )}
          >
            <Toggle
              label={t("Allow remote desktop connection")}
              value={!!draft.remote_desktop}
              onChange={(remote_desktop) =>
                setDraft({ ...draft, remote_desktop })
              }
            />
          </Row>
          <Row
            title={t("Allow ADB bridge")}
            help={t(
              "Lets this person add Android devices to this computer's adb, where every agent can use them, beyond project permissions.",
            )}
          >
            <Toggle
              label={t("Allow ADB bridge")}
              value={!!draft.adb_bridge}
              onChange={(adb_bridge) => setDraft({ ...draft, adb_bridge })}
            />
          </Row>
          <Row title={t("Disable account")}>
            <Toggle
              label={t("Disable account")}
              value={draft.disabled}
              onChange={(disabled) => setDraft({ ...draft, disabled })}
            />
          </Row>
        </Card>
        <button type="submit" hidden />
      </form>
    </>
  );
}

export function AgentsPage(props: PageProps) {
  const [selected, setSelected] = useState<Backend>();
  const agent = props.data.agents.find((agent) => agent.backend === selected);
  return (
    <>
      {agent ? (
        <>
          <SettingsBack
            label={props.t("Back to list")}
            onClick={() => setSelected(undefined)}
          />
          <AgentCard key={agent.backend} agent={agent} {...props} />
        </>
      ) : (
        <SettingsList
          label={props.t("Agents")}
          summary={props.t("{count} agents", {
            count: props.data.agents.length,
          })}
          empty={props.t("No agents available.")}
          items={props.data.agents.map((agent) => ({
            id: agent.backend,
            title: agentName(agent.backend, agent.display_name),
            description:
              [agent.version, agent.resolved_path || agent.executable]
                .filter(Boolean)
                .join(" · ") || props.t("CLI executable (blank = auto-detect)"),
            status: `${props.t(agent.installed ? "Installed" : "Not installed")} · ${props.t(agent.enabled ? "Enabled" : "Disabled")}`,
            icon: (
              <AgentIcon backend={agent.backend} size={20} decorative colored />
            ),
          }))}
          onSelect={(id) =>
            setSelected(
              props.data.agents.find((agent) => agent.backend === id)?.backend,
            )
          }
          action={
            <button
              type="button"
              onClick={() => void props.run({ kind: "refresh-agents" })}
            >
              <RefreshCw size={15} />
              {props.t("Refresh installation & models")}
            </button>
          }
        />
      )}
      {!agent && <DesktopDelegationPreferences t={props.t} />}
    </>
  );
}
export function AgentCard({
  agent,
  data,
  run,
  t,
}: PageProps & { agent: ManagedAgent }) {
  const [path, setPath] = useState(agent.executable);
  const [enabled, setEnabled] = useState(agent.enabled);
  const [original, setOriginal] = useState({
    path: agent.executable,
    enabled: agent.enabled,
  });
  const form = useRef<HTMLFormElement>(null);
  const name = agentName(agent.backend, agent.display_name);
  const reset = (value: ManagedAgent) => {
    setPath(value.executable);
    setEnabled(value.enabled);
    setOriginal({ path: value.executable, enabled: value.enabled });
  };
  const save = async () => {
    if (enabled && !original.enabled && agent.cleanup === "process-group-limited" &&
        !window.confirm(t("Enable this trusted agent with limited process cleanup?") + "\n" + t("Detached agent processes cannot be fully cleaned up."))) return;
    const next = await run({
      kind: "save-agent",
      backend: agent.backend,
      enabled,
      path,
    });
    const saved = next?.agents.find((value) => value.backend === agent.backend);
    if (saved) reset(saved);
  };
  usePendingSettingsSave({
    id: `agent-${agent.backend}`,
    section: "Agents",
    title: `${t("Agents")} · ${name}`,
    label: t("Save {agent}", { agent: name }),
    dirty: path !== original.path || enabled !== original.enabled,
    save: () => form.current?.requestSubmit(),
    cancel: () => reset(agent),
  });
  return (
    <form ref={form} onSubmit={(e) => submit(e, () => void save())}>
      <Card title={name}>
        <Row
          title={t("Enabled")}
          help={`${t(agent.installed ? "Installed" : "Not installed")}${agent.version ? ` · ${agent.version}` : ""}`}
        >
          <Toggle
            label={`${agent.backend} · ${t("Enabled")}`}
            value={enabled}
            onChange={setEnabled}
          />
        </Row>
        <PathField
          title={t("CLI executable (blank = auto-detect)")}
          value={path}
          kind="executable"
          onChange={setPath}
          t={t}
        />
        {agent.resolved_path && (
          <Row title={t("Resolved executable")} help={agent.resolved_path} />
        )}
        {agent.error && (
          <Row title={t("Status")} help={knownMessage(agent.error, t)} />
        )}
        {isACP(agent.backend) ? <CachedAgentModels agent={agent} t={t} /> : <details className="settings-models">
          <summary>
            {t("{count} models · checked {time}", {
              count: agent.catalog.models?.length ?? 0,
              time: agent.checked_at
                ? new Date(agent.checked_at).toLocaleTimeString()
                : "—",
            })}
          </summary>
          {agent.catalog.models?.map((model) => (
            <div key={model.model}>
              <span>{model.displayName || model.model}</span>
              <small>
                {model.supportedReasoningEfforts
                  ?.map((effort) => effort.reasoningEffort)
                  .join(" / ")}
              </small>
            </div>
          ))}
        </details>}
      </Card>
      <DescriptionEditor
        key={agent.backend}
        data={data}
        run={run}
        t={t}
        target={{ kind: "agent", target: agent.backend }}
        fields={[
          { id: "agent", label: name, summary: agent.summary },
          ...(agent.catalog.models ?? []).map((model) => ({
            id: "model:" + model.model,
            label: model.displayName || model.model,
            summary: model.summary,
            providerDescription: model.description,
          })),
        ]}
      />
      <button type="submit" hidden />
    </form>
  );
}

// 展示 Agent 级模型目录，不按项目分组，也不改变会话选择或默认模型。
export function CachedAgentModels({ agent, t }: {
  agent: ManagedAgent; t: PageProps["t"];
}) {
  const seen = new Set<string>();
  const models = (agent.cached_models || []).filter(model => {
    if (!model.value || seen.has(model.value)) return false;
    seen.add(model.value);
    return true;
  });
  return <details className="settings-models">
    <summary>{t("{count} cached models", { count: models.length })}</summary>
    {!models.length && <p>{t("No cached models available.")}</p>}
    {models.map(model => <div className="settings-cached-model-row" key={model.value}>
      <span title={model.value}>{model.name || model.value}</span>
      {model.group && <small>{model.group}</small>}
    </div>)}
  </details>;
}

export function OnlinePage({ data, t }: PageProps) {
  const online = data.status.Online ?? [];
  return (
    <>
      <Card title={t("{count} people connected", { count: online.length })}>
        {online.length ? (
          online.map((person) => (
            <Row
              key={person.id}
              icon={<UserAvatar person={person} size={34} />}
              title={userName(person)}
              help={t("{count} connections", { count: person.devices })}
            >
              <span
                className={`settings-state${person.state === "online" ? " online" : ""}`}
              >
                <span className="settings-status-dot" />
                {t(person.state === "online" ? "Online" : "Away")}
              </span>
            </Row>
          ))
        ) : (
          <div className="settings-empty">
            <Radio size={25} />
            <p>{t("No one is connected right now.")}</p>
          </div>
        )}
      </Card>
    </>
  );
}
export function AppearancePage({ data, run, t }: PageProps) {
  const save = (preferences_patch: Partial<UIPreferences>) =>
    void run({ kind: "save-appearance", preferences_patch });
  return (
    <>
      <Card title={t("Appearance and language")}>
        <Row
          title={t("Theme")}
          help={t("One appearance for chat and settings.")}
        >
          <ThemePicker
            value={data.preferences.theme}
            onChange={(theme) => save({ theme })}
            t={t}
          />
        </Row>
        <Row title={t("Language")}>
          <CustomSelect
            menuClassName="settings-select-menu"
            label={t("Language")}
            value={data.preferences.language}
            onChange={(value) =>
              save({ language: value as UIPreferences["language"] })
            }
            options={[
              { value: "system", label: t("Follow system") },
              ...languages.map(([value, label]) => ({ value, label })),
            ]}
          />
        </Row>
      </Card>
      {(personalizationSettingsEnabled ||
        data.personalization_smoke === true) && (
        <PersonalizationSettings t={t} />
      )}
      {typeof data.open_at_login === "boolean" && (
        <Card title={t("Startup")}>
          <Row
            title={t("Open at login")}
            help={t(
              "Start Spool automatically when you log in to your computer.",
            )}
          >
            <Toggle
              label={t("Open at login")}
              value={data.open_at_login}
              disabled={data.open_at_login_loading === true}
              onChange={(enabled) =>
                void run({ kind: "save-open-at-login", enabled })
              }
            />
          </Row>
        </Card>
      )}
      <Card title={t("System notifications")}>
        <Row
          title={t("Enable notifications")}
          help={t(
            "Notify this desktop about messages and tasks for the account signed in to Chat, even when the window is hidden. Spool must keep running.",
          )}
        >
          <Toggle
            label={t("Enable notifications")}
            value={data.notifications_enabled === true}
            disabled={!data.notifications_supported}
            onChange={(enabled) =>
              void run({ kind: "save-notifications", enabled })
            }
          />
        </Row>
        <div className="settings-card-actions">
          <button
            type="button"
            disabled={
              !data.notifications_enabled || !data.notifications_supported
            }
            onClick={() => void run({ kind: "test-notification" })}
          >
            {t("Send test notification")}
          </button>
        </div>
      </Card>
      {!data.notifications_supported && (
        <Hint>
          {t(
            "System notifications are unavailable. On macOS, use the packaged desktop app.",
          )}
        </Hint>
      )}
    </>
  );
}
export function AboutPage({ data, run, t }: PageProps) {
  const autosave = useSettingsAutosave({ data, run }, ServiceSettingsAutosave);
  const draft = autosave.draft;
  const state = data.updates;
  const save = (change: Partial<UpdatePreferences>) =>
    void run((latest) => ({
      kind: "save-updates",
      update_preferences: {
        ...(latest ?? data).update_preferences,
        ...change,
      },
    }));
  const busy = state.Checking || state.Installing || !!state.RequestedVersion;
  const message = state.Checking
    ? t("Checking for updates...")
    : state.Installing
      ? t("Installing update. New chat responses are temporarily paused.")
      : state.RequestedVersion && !state.Installed
        ? t("Update queued. Waiting for all chats to finish.")
        : state.Installed
          ? t(
              data.update_preferences.automatic_installs ||
                state.RequestedRestart
                ? "Update installed. The app will restart automatically when no chats are running."
                : "Update installed. Restart when all chats have finished, or use it on the next launch.",
            )
          : state.Version
            ? t("Update {version} is available.", { version: state.Version })
            : state.LastCheck && !state.LastCheck.startsWith("0001")
              ? t("You are up to date.")
              : t("Check for updates");
  return (
    <>
      <Card title="Spool">
        <Row
          title={t("Current version: {version}", {
            version: data.version || "dev",
          })}
          help={
            state.Enabled
              ? message
              : t(
                  "Updates are unavailable in development builds or read-only installations. Install an official release in a writable location.",
                )
          }
        >
          <ShieldCheck size={22} />
        </Row>
        {state.Enabled && (
          <div className="settings-card-actions">
            <button
              type="button"
              disabled={busy || state.Installed}
              onClick={() => void run({ kind: "check-updates" })}
            >
              <RefreshCw size={15} />
              {t("Check for updates")}
            </button>
            {state.Version && !state.Installed && (
              <button
                type="button"
                className="settings-primary"
                disabled={busy}
                onClick={() => void run({ kind: "install-update" })}
              >
                {t("Install update")}
              </button>
            )}
            {state.Installed && (
              <button
                type="button"
                className="settings-primary"
                onClick={() => void run({ kind: "restart-update" })}
              >
                {t("Restart to update")}
              </button>
            )}
            {state.LastCheck && !state.LastCheck.startsWith("0001") && (
              <span className="settings-update-last-check">
                {t("Last checked: {time}", {
                  time: new Date(state.LastCheck).toLocaleString(),
                })}
              </span>
            )}
          </div>
        )}
        {state.Installing && state.Total > 0 && (
          <div className="settings-progress">
            <progress value={state.Downloaded} max={state.Total} />
            <span>{Math.round((state.Downloaded * 100) / state.Total)}%</span>
          </div>
        )}
      </Card>
      {state.Version && (
        <ReleaseNotesPanel
          key={`${data.version}/${state.Version}`}
          current={data.version}
          target={state.Version}
          t={t}
        />
      )}
      <SettingsError message={state.Error} t={t}>
        {knownMessage(state.Error, t)}
        <Hint>
          {t(
            "Check your network and installation permissions, then retry. Signature failures are never bypassed.",
          )}
        </Hint>
      </SettingsError>
      <Card title={t("Automatic updates")}>
        <Row title={t("Automatically check for updates")}>
          <Toggle
            label={t("Automatically check for updates")}
            value={data.update_preferences.automatic_checks}
            onChange={(automatic_checks) => save({ automatic_checks })}
          />
        </Row>
        <Row title={t("Check interval")}>
          <UpdateCheckInterval
            value={data.update_preferences.check_interval_minutes}
            disabled={!data.update_preferences.automatic_checks}
            onChange={(check_interval_minutes) =>
              save({ check_interval_minutes })
            }
            t={t}
          />
        </Row>
        <Row
          title={t(
            "Automatically install updates and restart when no chats are running",
          )}
        >
          <Toggle
            label={t(
              "Automatically install updates and restart when no chats are running",
            )}
            value={data.update_preferences.automatic_installs}
            onChange={(automatic_installs) => save({ automatic_installs })}
          />
        </Row>
      </Card>
      <Card title={t("Runtime")}>
        <TextField
          title={t("Release completed agents after idle minutes")}
          type="number"
          value={draft.idle_minutes}
          min={1}
          max={10080}
          onChange={(v) => autosave.edit("idle_minutes", v)}
          onCommit={() => void autosave.commit("idle_minutes")}
          help={t(
            "Changes apply immediately without restarting services or interrupting active tasks.",
          )}
          required
        />
        <TextField
          title={t("History cache size (MiB)")}
          type="number"
          value={draft.history_cache_mib}
          min={1}
          onChange={(v) => autosave.edit("history_cache_mib", v)}
          onCommit={() => void autosave.commit("history_cache_mib")}
          help={t(
            "Shared by all chats. Changes are saved automatically and apply immediately. A larger session is kept whole; history is never truncated.",
          )}
          required
        />
      </Card>
      <Card title={t("Data & diagnostics")}>
        <Row title="SQLite" help={data.database}>
          <button
            type="button"
            onClick={() => void run({ kind: "show-file", target: "database" })}
          >
            <FolderOpen size={15} />
            {t("Show data directory")}
          </button>
        </Row>
        {data.application_log && (
          <Row title={t("Application log")} help={data.application_log}>
            <button
              type="button"
              onClick={() =>
                void run({ kind: "show-file", target: "application" })
              }
            >
              {t("Show application log")}
              <ArrowUpRight size={14} />
            </button>
          </Row>
        )}
        {data.crash_log && (
          <Row title={t("A previous crash report is available.")}>
            <button
              type="button"
              onClick={() => void run({ kind: "show-file", target: "crash" })}
            >
              {t("Show crash report")}
            </button>
          </Row>
        )}
        {data.update_log && (
          <Row title={t("Update log")} help={data.update_log}>
            <button
              type="button"
              onClick={() => void run({ kind: "show-file", target: "update" })}
            >
              {t("Show update log")}
              <ArrowUpRight size={14} />
            </button>
          </Row>
        )}
      </Card>
      <Card>
        <Row title={t("GitHub repository")} help="LarchLiu/spool">
          <a
            className="icon settings-repository-link"
            href="https://github.com/LarchLiu/spool"
            target="_blank"
            rel="noopener noreferrer"
            aria-label={t("Open GitHub repository")}
            title={t("Open GitHub repository")}
          >
            <Github size={21} aria-hidden="true" />
          </a>
        </Row>
      </Card>
    </>
  );
}
