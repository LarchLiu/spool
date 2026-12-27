import { useEffect, useRef, type ReactNode } from "react";
import { Check, Github, Monitor, Moon, Sun, X } from "lucide-react";
import type { Translator } from "./i18n";
import { personalizationSettingsEnabled } from "./personalization-settings";
import { PersonalizationSettings } from "./personalization-settings-entry";
import { CustomSelect } from "./custom-select.js";
import {
  languages,
  type Language,
  type Theme,
  type UIPreferences,
} from "./preferences.js";

function SettingsDialog({
  title,
  titleSuffix,
  titleID,
  t,
  onClose,
  children,
  className = "",
}: {
  title: string;
  titleSuffix?: string;
  titleID: string;
  t: Translator;
  onClose: () => void;
  children: ReactNode;
  className?: string;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    dialog.current?.showModal();
  }, []);
  return (
    <dialog
      className={`appearance-dialog ${className}`.trim()}
      ref={dialog}
      onCancel={(event) => {
        event.preventDefault();
        onClose();
      }}
      onClick={(event) => {
        if (event.target === event.currentTarget) {
          const r = event.currentTarget.getBoundingClientRect();
          if (
            event.clientX < r.left ||
            event.clientX > r.right ||
            event.clientY < r.top ||
            event.clientY > r.bottom
          )
            onClose();
        }
      }}
      aria-labelledby={titleID}
    >
      <div className="dialog-heading">
        <h2 id={titleID}>
          {title}
          {titleSuffix && (
            <>
              {" "}
              <span className="server-version-title">{titleSuffix}</span>
            </>
          )}
        </h2>
        <button
          autoFocus
          className="icon"
          aria-label={t("Close settings")}
          onClick={onClose}
        >
          <X size={19} />
        </button>
      </div>
      {children}
    </dialog>
  );
}

export function ServerSettingsDialog({
  serverName,
  accountName,
  serverVersion,
  t,
  onClose,
  children,
}: {
  serverName: string;
  accountName: string;
  serverVersion?: string;
  t: Translator;
  onClose: () => void;
  children: ReactNode;
}) {
  return (
    <SettingsDialog
      title={t("Server settings")}
      titleSuffix={
        serverVersion?.trim() ? `v${serverVersion.trim()}` : undefined
      }
      titleID="server-settings-title"
      className="server-settings-dialog"
      t={t}
      onClose={onClose}
    >
      <p>
        {serverName} · {accountName}
      </p>
      {children}
    </SettingsDialog>
  );
}

export function AppearanceDialog({
  preferences,
  saving,
  version,
  t,
  onChange,
  onClose,
  children,
}: {
  preferences: UIPreferences;
  saving: boolean;
  version: string;
  t: Translator;
  onChange: (preferences: UIPreferences) => void;
  onClose: () => void;
  children?: ReactNode;
}) {
  const themes = [
    ["light", "Light", Sun],
    ["dark", "Dark", Moon],
    ["system", "Follow system", Monitor],
  ] as const;
  return (
    <SettingsDialog
      title={t("Appearance and language")}
      titleID="appearance-title"
      t={t}
      onClose={onClose}
    >
      <fieldset disabled={saving}>
        <legend>{t("Theme")}</legend>
        <div className="theme-options">
          {themes.map(([value, label, Icon]) => (
            <button
              key={value}
              type="button"
              aria-pressed={preferences.theme === value}
              onClick={() =>
                onChange({ ...preferences, theme: value as Theme })
              }
            >
              <Icon size={21} />
              <span>{t(label)}</span>
              {preferences.theme === value && (
                <Check className="selected-check" size={12} />
              )}
            </button>
          ))}
        </div>
      </fieldset>
      {personalizationSettingsEnabled && <PersonalizationSettings t={t} />}
      <div className="language-choice">
        <span>{t("Language")}</span>
        <CustomSelect
          label={t("Language")}
          value={preferences.language}
          disabled={saving}
          onChange={(value) =>
            onChange({
              ...preferences,
              language: value as Language,
            })
          }
          options={[
            { value: "system", label: t("Follow system") },
            ...languages.map(([value, label]) => ({ value, label })),
          ]}
        />
      </div>
      {children}
      <p className="appearance-version">
        <span>
          {t("Current version: {version}", { version: version || "..." })}
        </span>
        <a
          className="icon"
          href="https://github.com/LarchLiu/spool"
          target="_blank"
          rel="noopener noreferrer"
          aria-label={t("Open GitHub repository")}
          title={t("Open GitHub repository")}
        >
          <Github size={18} aria-hidden="true" />
        </a>
      </p>
    </SettingsDialog>
  );
}
