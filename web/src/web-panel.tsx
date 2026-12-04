import { useEffect, useRef, useState } from "react";
import {
  ArrowRight,
  ExternalLink,
  FolderTree,
  Globe,
  PanelRightClose,
  RefreshCw,
  X,
} from "lucide-react";
import type { Translator } from "./i18n";
import { webPanelURL } from "./web-panel-url";
import { useNativeWebPanel } from "./native-web-panel";
import type { WebPanelNavigation } from "./web-panel-navigation";
import "./web-panel.css";

export function WebPanel({
  active,
  navigation,
  t,
  onProject,
  onClose,
}: {
  active: boolean;
  navigation?: WebPanelNavigation | null;
  t: Translator;
  onProject: () => void;
  onClose: () => void;
}) {
  const [address, setAddress] = useState(navigation?.url || "");
  const [url, setURL] = useState(navigation?.url || "");
  const [error, setError] = useState(false);
  const [revision, setRevision] = useState(0);
  const [action, setAction] = useState<"navigate" | "reload">("navigate");
  const native = useNativeWebPanel(active, url, revision, action);
  const currentURL =
    native.supported && native.status?.url ? native.status.url : url;
  const input = useRef<HTMLInputElement>(null);
  const editing = useRef(false);
  const lastNavigation = useRef(navigation);
  useEffect(() => {
    if (!navigation || navigation === lastNavigation.current) return;
    lastNavigation.current = navigation;
    editing.current = false;
    setAddress(navigation.url);
    setURL(navigation.url);
    setError(false);
    setAction("navigate");
    setRevision((value) => value + 1);
  }, [navigation]);
  useEffect(() => {
    if (native.status?.url && !editing.current) setAddress(native.status.url);
  }, [native.status?.url]);
  useEffect(() => {
    if (active && !url) input.current?.focus();
  }, [active, url]);

  return (
    <section className="web-panel" hidden={!active} aria-label={t("Web panel")}>
      <header className="file-sidebar-header">
        <div className="file-sidebar-title">
          <Globe size={16} />
          <strong>{t("Web panel")}</strong>
        </div>
        <div className="file-sidebar-actions">
          <button
            className="icon"
            onClick={onProject}
            title={t("Project panel")}
            aria-label={t("Project panel")}
          >
            <FolderTree size={18} />
          </button>
          {/* Only the native WebView can reload its current page. The opaque
            iframe can only reopen a submitted address via Go or Enter. */}
          {native.supported && (
            <button
              className="icon"
              disabled={!url}
              onClick={() => {
                setAction("reload");
                setRevision((value) => value + 1);
              }}
              title={t("Refresh page")}
              aria-label={t("Refresh page")}
            >
              <RefreshCw size={18} />
            </button>
          )}
          <button
            className="icon"
            onClick={onClose}
            title={t("Collapse file sidebar")}
            aria-label={t("Collapse file sidebar")}
          >
            <PanelRightClose size={18} />
          </button>
        </div>
      </header>
      <form
        className="web-panel-address"
        onSubmit={(event) => {
          event.preventDefault();
          const next = webPanelURL(address);
          setError(!next);
          if (next) {
            editing.current = false;
            setAddress(next);
            setURL(next);
            setAction("navigate");
            setRevision((value) => value + 1);
          }
        }}
      >
        <input
          ref={input}
          type="text"
          inputMode="url"
          aria-label={t("Web address")}
          placeholder={t("Enter a web address")}
          value={address}
          autoComplete="off"
          autoCapitalize="none"
          spellCheck={false}
          aria-invalid={error}
          onChange={(event) => {
            editing.current = true;
            setAddress(event.target.value);
            setError(false);
          }}
        />
        <button
          type="submit"
          className="icon"
          title={t("Go to address")}
          aria-label={t("Go to address")}
        >
          <ArrowRight size={18} />
        </button>
        {url && (
          <button
            type="button"
            className="icon"
            title={t("Close web page")}
            aria-label={t("Close web page")}
            onClick={() => {
              editing.current = false;
              setAddress("");
              setURL("");
              setError(false);
              setAction("navigate");
              setRevision((value) => value + 1);
            }}
          >
            <X size={18} />
          </button>
        )}
        {url && (
          <a
            className="icon"
            href={currentURL}
            target="_blank"
            rel="noopener noreferrer"
            title={t("Open in Browser")}
            aria-label={t("Open in Browser")}
          >
            <ExternalLink size={16} />
          </a>
        )}
      </form>
      {error && (
        <p className="file-panel-notice" role="alert">
          {t("Enter a valid HTTP or HTTPS address.")}
        </p>
      )}
      {url ? (
        <>
          {native.status?.failed && (
            <p className="file-panel-notice" role="alert">
              {t("Could not load this web page.")}
            </p>
          )}
          {/* Keep remote pages opaque, including redirects to the app's origin.
            They cannot access the workspace, native bridge or top navigation. */}
          {native.supported ? (
            <div
              ref={native.slot}
              className="web-panel-frame web-panel-native-slot"
              aria-label={t("Web page")}
            />
          ) : (
            <iframe
              key={revision}
              className="web-panel-frame"
              src={url}
              title={t("Web page")}
              sandbox="allow-scripts allow-forms allow-popups allow-popups-to-escape-sandbox allow-downloads"
              allow="microphone 'none'"
              referrerPolicy="no-referrer"
            />
          )}
        </>
      ) : null}
    </section>
  );
}
