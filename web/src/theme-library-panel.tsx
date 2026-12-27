import {
  useEffect,
  useId,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { useAppearance } from "./appearance";
import type { Translator } from "./i18n";
import type { PersonalizationStores } from "./personalization-settings";
import type { ThemeLibraryRecord, ThemeLibraryStore } from "./theme-library";
import { parseThemeFile, type ThemeFile } from "./theme-file";
import { exportThemeFile, paletteFromThemeFile } from "./theme-editor";
import { validateThemePalette } from "./theme-palette";
import { ThemeEditorDialog } from "./theme-editor-dialog";

type Prompt = { record: ThemeLibraryRecord; kind: "rename" | "delete" };
function LibraryPrompt({
  value,
  active,
  t,
  onClose,
  onConfirm,
}: {
  value: Prompt;
  active: boolean;
  t: Translator;
  onClose: () => void;
  onConfirm: (name: string) => Promise<void>;
}) {
  const [name, setName] = useState(value.record.theme.name);
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  const dialog = useRef<HTMLDialogElement>(null);
  const id = useId();
  const saving = useRef(false);
  useEffect(() => {
    dialog.current!.showModal();
  }, []);
  const submit = async () => {
    if (saving.current) return;
    saving.current = true;
    setBusy(true);
    setFailed(false);
    try {
      await onConfirm(name);
      onClose();
    } catch {
      setFailed(true);
    } finally {
      saving.current = false;
      setBusy(false);
    }
  };
  return (
    <dialog
      ref={dialog}
      className="personalization-confirm"
      aria-labelledby={id}
      onCancel={(event) => {
        event.preventDefault();
        event.stopPropagation();
        if (!busy) onClose();
      }}
    >
      <h3 id={id}>
        {t(value.kind === "rename" ? "Rename theme" : "Delete theme")}
      </h3>
      <p>{value.record.theme.name}</p>
      {value.kind === "rename" ? (
        <label>
          {t("Theme name")}
          <input
            autoFocus
            value={name}
            disabled={busy}
            onChange={(event) => setName(event.target.value)}
          />
        </label>
      ) : (
        <p>
          {t(
            active
              ? "Delete the active theme? The interface will return to classic colors."
              : "Delete this saved theme?",
          )}
        </p>
      )}
      {failed && (
        <p role="alert">
          {t(
            "The theme library could not be saved. Your draft is kept. Try again.",
          )}
        </p>
      )}
      <div className="personalization-actions">
        <button type="button" disabled={busy} onClick={onClose}>
          {t("Cancel")}
        </button>
        <button type="button" disabled={busy} onClick={() => void submit()}>
          {t(value.kind === "rename" ? "Save" : "Delete theme")}
        </button>
      </div>
    </dialog>
  );
}
function download(theme: ThemeFile) {
  const url = URL.createObjectURL(
    new Blob([exportThemeFile(theme)], { type: "application/json" }),
  );
  try {
    const link = document.createElement("a");
    link.href = url;
    link.download = "theme.json";
    link.click();
  } finally {
    setTimeout(() => URL.revokeObjectURL(url), 0);
  }
}

export function ThemeLibraryPanel({
  stores,
  library,
  t,
  disabled = false,
}: {
  stores: PersonalizationStores;
  library: ThemeLibraryStore;
  t: Translator;
  disabled?: boolean;
}) {
  const snapshot = useSyncExternalStore(
    library.subscribe,
    library.getSnapshot,
    library.getSnapshot,
  );
  const preferences = useSyncExternalStore(
    stores.appearance.subscribe,
    stores.appearance.getSnapshot,
    stores.appearance.getSnapshot,
  );
  const appearance = useAppearance();
  const [editing, setEditing] = useState<{
    theme?: ThemeFile;
    canSave: boolean;
  }>();
  const [prompt, setPrompt] = useState<Prompt>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<"" | "file" | "save" | "apply">("");
  const [saved, setSaved] = useState<"" | "save" | "apply">("");
  const fileInput = useRef<HTMLInputElement>(null);
  const saving = useRef(false);
  const writable = snapshot.status === "saved" && !disabled;
  const active =
    preferences.preferences.palette.theme_style === "custom"
      ? preferences.preferences.palette.active_theme_id
      : undefined;
  const missing =
    snapshot.status === "saved" &&
    !!active &&
    !snapshot.themes.some((theme) => theme.id === active);
  const run = async (
    operation: () => Promise<unknown>,
    action: "save" | "apply" = "save",
  ) => {
    if (saving.current) return;
    saving.current = true;
    setBusy(true);
    setError("");
    setSaved("");
    try {
      if ((await operation()) !== false) setSaved(action);
    } catch {
      setError(action);
    } finally {
      saving.current = false;
      setBusy(false);
    }
  };
  const importFile = async (file: File | undefined) => {
    if (!file) return;
    setError("");
    try {
      if (file.size > 65536) throw new Error("主题文件过大。");
      const text = new TextDecoder("utf-8", { fatal: true }).decode(
        await file.arrayBuffer(),
      );
      const theme = parseThemeFile(text);
      setEditing({ theme, canSave: writable });
    } catch {
      setError("file");
    }
  };
  return (
    <section className="theme-library-panel" aria-label={t("Local themes")}>
      <div className="theme-library-actions">
        <button
          type="button"
          disabled={disabled || busy}
          onClick={() => {
            setError("");
            setEditing({ canSave: writable });
          }}
        >
          {t("Edit custom colors")}
        </button>
        <button
          type="button"
          disabled={!writable || busy}
          onClick={() => fileInput.current?.click()}
        >
          {t("Import theme")}
        </button>
        <input
          ref={fileInput}
          type="file"
          accept=".json,application/json"
          hidden
          onChange={(event) => {
            void importFile(event.currentTarget.files?.[0]);
            event.currentTarget.value = "";
          }}
          aria-label={t("Import theme")}
        />
      </div>
      <h3>{t("Local themes")}</h3>
      <p className="personalization-help">
        {t(
          "Theme files contain colors only. They do not include your account, chats, device settings, or paths.",
        )}
      </p>
      {snapshot.status !== "saved" && snapshot.status !== "pending" && (
        <p role="status">{t("Theme library is read-only or unavailable.")}</p>
      )}
      {snapshot.status === "failed" && (
        <button type="button" onClick={() => library.refresh()}>
          {t("Reload")}
        </button>
      )}
      {missing && (
        <p role="status">
          {t(
            "The selected theme is missing. Classic colors are shown; your saved colors are kept.",
          )}
        </p>
      )}
      {snapshot.themes.length === 0 ? (
        <p>{t("No saved themes yet.")}</p>
      ) : (
        <ul className="theme-library-list">
          {snapshot.themes.map((record) => (
            <li key={record.id} data-saved-theme={record.id}>
              <strong>{record.theme.name}</strong>
              {active === record.id && (
                <span aria-label={t("Selected")}>✓</span>
              )}
              <div className="theme-library-actions">
                <button
                  type="button"
                  disabled={!writable || busy}
                  aria-label={`${t("Apply theme")}: ${record.theme.name}`}
                  onClick={() =>
                    void run(async () => {
                      if (
                        validateThemePalette(
                          paletteFromThemeFile(record.theme),
                          appearance,
                        ).some((entry) => entry.fallback)
                      ) {
                        setEditing({ theme: record.theme, canSave: writable });
                        return false;
                      }
                      await stores.appearance.selectSavedTheme(record);
                    }, "apply")
                  }
                >
                  {t("Apply theme")}
                </button>
                <button
                  type="button"
                  disabled={disabled || busy}
                  onClick={() =>
                    setEditing({ theme: record.theme, canSave: writable })
                  }
                >
                  {t("Edit theme")}
                </button>
                <button
                  type="button"
                  disabled={!writable || busy}
                  onClick={() => setPrompt({ record, kind: "rename" })}
                >
                  {t("Rename theme")}
                </button>
                <button
                  type="button"
                  disabled={!writable || busy}
                  onClick={() =>
                    void run(() =>
                      library.duplicate(record.id, record.revision),
                    )
                  }
                >
                  {t("Duplicate theme")}
                </button>
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => download(record.theme)}
                >
                  {t("Export theme")}
                </button>
                <button
                  type="button"
                  disabled={!writable || busy}
                  onClick={() => setPrompt({ record, kind: "delete" })}
                >
                  {t("Delete theme")}
                </button>
              </div>
            </li>
          ))}
        </ul>
      )}
      {error && (
        <p role="alert">
          {t(
            error === "file"
              ? "The theme file is invalid or larger than 64 KiB."
              : error === "apply"
                ? "Could not apply colors. Your draft is kept. Try again."
                : "The theme library could not be saved. Your draft is kept. Try again.",
          )}
        </p>
      )}
      {saved && !error && (
        <p role="status">
          {t(saved === "apply" ? "Applied" : "Theme library saved.")}
        </p>
      )}
      {editing && (
        <ThemeEditorDialog
          stores={stores}
          t={t}
          initialTheme={editing.theme}
          onClose={() => setEditing(undefined)}
          onSave={
            editing.canSave && snapshot.status !== "read-only"
              ? (theme) => library.create(theme)
              : undefined
          }
        />
      )}
      {prompt && (
        <LibraryPrompt
          value={prompt}
          active={active === prompt.record.id}
          t={t}
          onClose={() => setPrompt(undefined)}
          onConfirm={async (name) => {
            if (prompt.kind === "rename")
              await library.rename(
                prompt.record.id,
                name,
                prompt.record.revision,
              );
            else await library.remove(prompt.record.id, prompt.record.revision);
          }}
        />
      )}
    </section>
  );
}
