import {
  useEffect,
  useId,
  useRef,
  useState,
  type FormEvent,
  type ReactNode,
} from "react";
import { Check, CircleAlert, Copy, FolderOpen, Info, X } from "lucide-react";
import en from "../../locales/en.json";
import type { MessageKey, Translator } from "./i18n";
import { settingsCall, type SettingsSnapshot } from "./settings-client";
import type { SettingsOperation } from "./settings-autosave";
import "./settings-toggle.css";

export type Run = (
  command: SettingsOperation,
) => Promise<SettingsSnapshot | undefined>;
export type PageProps = { data: SettingsSnapshot; run: Run; t: Translator };

export function knownMessage(value: string, t: Translator) {
  return Object.hasOwn(en, value) ? t(value as MessageKey) : value;
}
export function SettingsError({
  message,
  t,
  children,
  onDismiss,
}: {
  message?: string;
  t: Translator;
  children?: ReactNode;
  onDismiss?: () => void;
}) {
  const [dismissedMessage, setDismissedMessage] = useState<string>();
  // Polling the same error must not reopen it. Clearing or changing the error
  // allows a later failure to be shown, even when its text is the same.
  useEffect(() => setDismissedMessage(undefined), [message]);
  if (!message || dismissedMessage === message) return null;
  return (
    <div className="settings-error" role="alert">
      <div className="settings-error-content">
        {children ?? knownMessage(message, t)}
      </div>
      <button
        type="button"
        className="icon"
        onClick={() => {
          setDismissedMessage(message);
          onDismiss?.();
        }}
        aria-label={t("Dismiss")}
        title={t("Dismiss")}
      >
        <X size={15} aria-hidden="true" />
      </button>
    </div>
  );
}
export function Card({
  title,
  help,
  children,
}: {
  title?: string;
  help?: string;
  children: ReactNode;
}) {
  return (
    <section className="settings-group">
      {title && (
        <h2 className={help ? "settings-group-title" : undefined}>
          {title}
          {help && (
            <span
              className="settings-group-help"
              title={help}
              role="img"
              aria-label={help}
            >
              <Info size={14} aria-hidden="true" />
            </span>
          )}
        </h2>
      )}
      <div className="settings-card">{children}</div>
    </section>
  );
}
export function Row({
  icon,
  title,
  help,
  children,
  wide = false,
}: {
  icon?: ReactNode;
  title: string;
  help?: ReactNode;
  children?: ReactNode;
  wide?: boolean;
}) {
  const anchor = useId();
  return (
    <div
      className={`settings-row${wide ? " settings-row-wide" : ""}`}
      data-anchor-id={`setting:${anchor}`}
    >
      <div className="settings-row-heading">
        {icon && (
          <span className="settings-row-icon" aria-hidden="true">
            {icon}
          </span>
        )}
        <div className="settings-row-label">
          <span>{title}</span>
          {help && <p>{help}</p>}
        </div>
      </div>
      {children && <div className="settings-row-control">{children}</div>}
    </div>
  );
}
export function Hint({ children }: { children: ReactNode }) {
  return <p className="settings-hint">{children}</p>;
}

// Copy/reveal actions are not settings mutations. Feedback belongs to this
// button, not to the page-wide queue, disabled state, or snapshot refresh.
export function CopyAddressButton({
  t,
  kind = "copy-tsnet-url",
  label: copyLabel,
  iconOnly = false,
  disabled = false,
  text,
}: {
  t: Translator;
  kind?:
    | "copy-tsnet-url"
    | "copy-relay-web-url"
    | "copy-relay-pairing-code"
    | "copy-server-trust-id"
    | "copy-server-trust-relay-route";
  label?: string;
  iconOnly?: boolean;
  disabled?: boolean;
  text?: string;
}) {
  const isCode =
    kind === "copy-relay-pairing-code" ||
    kind === "copy-server-trust-relay-route";
  const [state, setState] = useState<"idle" | "pending" | "copied" | "failed">(
    "idle",
  );
  const pending = useRef(false);
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  useEffect(() => {
    if (state !== "copied" && state !== "failed") return;
    const timer = setTimeout(() => setState("idle"), 2000);
    return () => clearTimeout(timer);
  }, [state]);
  const copy = async () => {
    if (disabled || pending.current) return;
    pending.current = true;
    setState("pending");
    try {
      await settingsCall<boolean>("Action", {
        kind,
        ...(text ? { text } : {}),
      });
      if (mounted.current) setState("copied");
    } catch {
      if (mounted.current) setState("failed");
    } finally {
      pending.current = false;
    }
  };
  const message =
    state === "copied"
      ? t(isCode ? "Code copied" : "Copied")
      : state === "failed"
        ? t(
            isCode
              ? "Could not copy code"
              : "Could not copy address. Try again.",
          )
        : "";
  const label = copyLabel ?? t(isCode ? "Copy code" : "Copy address");
  const Icon =
    state === "copied" ? Check : state === "failed" ? CircleAlert : Copy;
  return (
    <button
      type="button"
      className={`settings-copy-address${iconOnly ? " icon" : ""}`}
      disabled={disabled}
      onClick={(event) => {
        event.preventDefault();
        void copy();
      }}
      aria-label={label}
      aria-busy={state === "pending"}
      title={message || label}
    >
      {iconOnly ? (
        <Icon size={16} aria-hidden="true" />
      ) : (
        <span className="settings-copy-labels" aria-hidden="true">
          <span className={state === "copied" ? "" : "active"}>{label}</span>
          <span className={state === "copied" ? "active" : ""}>
            {t(isCode ? "Code copied" : "Copied")}
          </span>
        </span>
      )}
      <span className="settings-sr-only" role="status">
        {message}
      </span>
    </button>
  );
}
export function Toggle({
  label,
  value,
  onChange,
  disabled,
}: {
  label: string;
  value: boolean;
  onChange: (value: boolean) => void;
  disabled?: boolean;
}) {
  return (
    <button
      type="button"
      role="switch"
      aria-label={label}
      aria-checked={value}
      disabled={disabled}
      className="settings-toggle"
      onClick={() => onChange(!value)}
    >
      <span />
    </button>
  );
}
export function TextField({
  icon,
  beforeInput,
  title,
  value,
  onChange,
  help,
  type = "text",
  min,
  max,
  required,
  onCommit,
  disabled,
  placeholder,
}: {
  icon?: ReactNode;
  beforeInput?: ReactNode;
  title: string;
  value: string | number;
  onChange: (value: string) => void;
  help?: ReactNode;
  type?: string;
  min?: number;
  max?: number;
  required?: boolean;
  onCommit?: () => void;
  disabled?: boolean;
  placeholder?: string;
}) {
  return (
    <Row icon={icon} title={title} help={help}>
      {beforeInput}
      <input
        aria-label={title}
        type={type}
        value={value}
        disabled={disabled}
        placeholder={placeholder}
        onChange={(e) => onChange(e.target.value)}
        onBlur={
          onCommit
            ? (e) => {
                if (e.currentTarget.reportValidity()) onCommit();
              }
            : undefined
        }
        onKeyDown={
          onCommit
            ? (e) => {
                if (e.key === "Enter" && !e.nativeEvent.isComposing) {
                  e.preventDefault();
                  if (e.currentTarget.reportValidity()) onCommit();
                }
              }
            : undefined
        }
        min={min}
        max={max}
        step={type === "number" ? 1 : undefined}
        required={required}
        autoComplete="off"
        spellCheck={false}
      />
    </Row>
  );
}
export function submit(event: FormEvent, action: () => void) {
  event.preventDefault();
  action();
}

export function PathField({
  title,
  value,
  kind,
  onChange,
  t,
}: {
  title: string;
  value: string;
  kind: "directory" | "executable";
  onChange: (value: string) => void;
  t: Translator;
}) {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const choose = async () => {
    setPending(true);
    setError("");
    try {
      const selected = await settingsCall<string>("ChoosePath", kind, value);
      if (selected) onChange(selected);
    } catch (e) {
      setError(String(e instanceof Error ? e.message : e));
    } finally {
      setPending(false);
    }
  };
  return (
    <Row
      title={title}
      help={error && <span role="alert">{knownMessage(error, t)}</span>}
      wide
    >
      <div className="settings-path">
        <input
          aria-label={title}
          value={value}
          disabled={pending}
          onChange={(e) => onChange(e.target.value)}
          autoComplete="off"
          spellCheck={false}
        />
        <button
          type="button"
          aria-label={t(
            kind === "directory" ? "Choose directory…" : "Choose executable…",
          )}
          disabled={pending}
          onClick={() => void choose()}
        >
          <FolderOpen size={16} />
          {t("Browse…")}
        </button>
      </div>
    </Row>
  );
}
