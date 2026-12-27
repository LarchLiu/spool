import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { X } from "lucide-react";
import {
  createAppearanceDraft,
  type AppearancePreferences,
  type CustomColors,
} from "./appearance-preferences";
import { useAppearance } from "./appearance";
import { validateThemePalette } from "./theme-palette";
import type { ThemeFile } from "./theme-file";
import type { MessageKey, Translator } from "./i18n";
import type { PersonalizationStores } from "./personalization-settings";
import { personalizationSchema } from "./personalization-settings";
import {
  changeThemeRole,
  editableThemeColors,
  paletteFromThemeFile,
  proposeReadableTheme,
  themeEditorSchema,
  themeFileFromPalette,
  type ThemeRole,
} from "./theme-editor";
import { ThemeDraftPreview } from "./theme-draft-preview";
import "./theme-editor.css";

type ColorEdit = {
  variant: "light" | "dark";
  role: ThemeRole;
  color: string | null;
};
function ColorField({
  label,
  color,
  override,
  input,
  disabled,
  onEdit,
  onInput,
  t,
}: {
  label: string;
  color: string;
  override?: string;
  input?: string;
  disabled: boolean;
  onEdit: (value: string | null) => void;
  onInput: (value: string | undefined) => void;
  t: Translator;
}) {
  const hex = input ?? override ?? color;
  const invalid = !/^#[\da-f]{6}$/i.test(hex);
  return (
    <div className="theme-color-field">
      <label>
        <span>{label}</span>
        <input
          type="text"
          value={hex}
          maxLength={7}
          spellCheck={false}
          disabled={disabled}
          aria-invalid={invalid}
          title={t("Enter an opaque color in #RRGGBB format.")}
          onChange={(event) => {
            const next = event.target.value;
            onInput(next);
            const valid = /^#[\da-f]{6}$/i.test(next);
            if (valid) onEdit(next);
          }}
        />
      </label>
      <input
        type="color"
        value={invalid ? color : hex}
        disabled={disabled}
        aria-label={`${label} · ${t("Choose color")}`}
        onInput={(event) => {
          onInput(event.currentTarget.value);
          onEdit(event.currentTarget.value);
        }}
      />
      <button
        type="button"
        disabled={disabled || !override}
        onClick={() => {
          onInput(undefined);
          onEdit(null);
        }}
      >
        {t("Inherit color")}
      </button>
    </div>
  );
}

export function ThemeEditorDialog({
  stores,
  t,
  initialTheme,
  onSave,
  onClose,
}: {
  stores: PersonalizationStores;
  t: Translator;
  initialTheme?: ThemeFile;
  onSave?: (theme: ThemeFile) => Promise<unknown>;
  onClose: () => void;
}) {
  const appearance = useAppearance();
  const options = {
    moreContrast: appearance.moreContrast,
    reduceTransparency: appearance.reduceTransparency,
  };
  const [draft] = useState(() => {
    const value = createAppearanceDraft(stores.appearance, "palette");
    const initial = initialTheme
      ? paletteFromThemeFile(initialTheme)
      : stores.appearance.getSnapshot().preferences.palette;
    value.edit({
      theme_style: "custom",
      custom_colors: editableThemeColors(initial),
    });
    return value;
  });
  const snapshot = useSyncExternalStore(
    draft.subscribe,
    draft.getSnapshot,
    draft.getSnapshot,
  );
  const palette = snapshot.value as AppearancePreferences["palette"];
  const colors = useMemo(() => editableThemeColors(palette), [palette]);
  const variants = useMemo(
    () => validateThemePalette(palette, options),
    [palette, options.moreContrast, options.reduceTransparency],
  );
  const [variant, setVariant] = useState<"light" | "dark">(appearance.theme);
  const [name, setName] = useState(initialTheme?.name ?? t("Custom colors"));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<
    "" | "apply" | "save" | "validation" | "name"
  >("");
  const [colorInputs, setColorInputs] = useState<
    Record<string, string | undefined>
  >({});
  const [undo, setUndo] = useState<CustomColors>();
  const frame = useRef<number | undefined>(undefined);
  const pending = useRef<ColorEdit[]>([]);
  const saving = useRef(false);
  const dialog = useRef<HTMLDialogElement>(null);
  const alive = useRef(true);
  const id = useId();
  const translate = (key: string) => t(key as MessageKey);
  const setColors = (value: CustomColors) =>
    draft.edit({ theme_style: "custom", custom_colors: value });
  const flush = () => {
    if (frame.current !== undefined) cancelAnimationFrame(frame.current);
    frame.current = undefined;
    if (!pending.current.length) return;
    let next = editableThemeColors(
      draft.getSnapshot().value as AppearancePreferences["palette"],
    );
    for (const edit of pending.current)
      next = changeThemeRole(next, edit.variant, edit.role, edit.color);
    pending.current = [];
    setColors(next);
  };
  const queue = (role: ThemeRole, color: string | null) => {
    pending.current.push({ variant, role, color });
    setError("");
    if (frame.current === undefined)
      frame.current = requestAnimationFrame(flush);
  };
  useEffect(() => {
    const trigger = document.activeElement as HTMLElement | null;
    dialog.current!.showModal();
    return () => {
      alive.current = false;
      if (frame.current !== undefined) cancelAnimationFrame(frame.current);
      draft.cancel();
      trigger?.focus({ preventScroll: true });
    };
  }, [draft]);
  const conflict = variants.some((entry) => entry.fallback);
  const invalid = Object.values(colorInputs).some(
    (value) => value !== undefined && !/^#[\da-f]{6}$/i.test(value),
  );
  const repair = useMemo(
    () => proposeReadableTheme(colors, options),
    [colors, options.moreContrast, options.reduceTransparency],
  );
  const submit = async (action: "apply" | "save", confirm = false) => {
    if (saving.current) return;
    flush();
    const current = draft.getSnapshot()
      .value as AppearancePreferences["palette"];
    if (
      invalid ||
      validateThemePalette(current, options).some((entry) => entry.fallback)
    ) {
      setError("validation");
      return;
    }
    let file: ThemeFile | undefined;
    if (action === "save") {
      try {
        file = themeFileFromPalette(name, current);
      } catch {
        setError("name");
        return;
      }
    }
    saving.current = true;
    setBusy(true);
    setError("");
    try {
      if (file) await onSave!(file);
      else await draft.apply(confirm);
      onClose();
    } catch {
      if (alive.current) setError(action);
    } finally {
      saving.current = false;
      if (alive.current) setBusy(false);
    }
  };
  const roleFields = (advanced: boolean) =>
    themeEditorSchema.roles
      .filter((role) => role.advanced === advanced)
      .map((role) => (
        <ColorField
          key={`${variant}-${role.id}`}
          label={translate(role.label)}
          color={
            variants.find((entry) => entry.mode === variant)!.colors[
              role.variable
            ]
          }
          override={colors[variant]?.[role.id as ThemeRole]}
          disabled={busy}
          t={t}
          onEdit={(color) => queue(role.id as ThemeRole, color)}
          input={colorInputs[`${variant}-${role.id}`]}
          onInput={(value) =>
            setColorInputs((current) => ({
              ...current,
              [`${variant}-${role.id}`]: value,
            }))
          }
        />
      ));
  return (
    <dialog
      ref={dialog}
      className="theme-editor-dialog"
      aria-labelledby={`${id}-title`}
      onCancel={(event) => {
        event.preventDefault();
        event.stopPropagation();
        if (!busy) onClose();
      }}
      onKeyDown={(event) => {
        if (event.key === "Escape") event.stopPropagation();
      }}
    >
      <header className="dialog-heading">
        <h2 id={`${id}-title`}>{t("Edit custom colors")}</h2>
        <button
          type="button"
          className="icon"
          disabled={busy}
          aria-label={t("Cancel")}
          onClick={onClose}
        >
          <X size={20} />
        </button>
      </header>
      <p>
        {t("Preview only: your display mode and saved colors do not change.")}
      </p>
      {initialTheme && (
        <p>
          {t(
            "Imported themes are previewed first. Saving creates a new theme, even when the name already exists.",
          )}
        </p>
      )}
      <div className="theme-editor-layout">
        <div className="theme-editor-controls">
          <div className="theme-editor-fields">
            <label>
              {t("Theme name")}
              <input
                value={name}
                disabled={busy}
                onChange={(event) => setName(event.target.value)}
              />
            </label>
            <label>
              {t("Base style")}
              <select
                value={colors.base}
                disabled={busy}
                onChange={(event) => {
                  flush();
                  setColors({
                    ...editableThemeColors(
                      draft.getSnapshot()
                        .value as AppearancePreferences["palette"],
                    ),
                    base: event.target.value as CustomColors["base"],
                  });
                }}
              >
                {personalizationSchema.groups[0].fields[0].options.map(
                  (entry) => (
                    <option key={entry.value} value={entry.value}>
                      {translate(entry.label)}
                    </option>
                  ),
                )}
              </select>
            </label>
            <fieldset disabled={busy} className="theme-variant-toggle">
              <legend>{t("Theme draft preview")}</legend>
              {(["light", "dark"] as const).map((entry) => (
                <button
                  key={entry}
                  type="button"
                  aria-pressed={entry === variant}
                  onClick={() => {
                    flush();
                    setVariant(entry);
                  }}
                >
                  {t(entry === "light" ? "Light variant" : "Dark variant")}
                </button>
              ))}
            </fieldset>
            {roleFields(false)}
            <details>
              <summary>{t("Advanced colors")}</summary>
              {roleFields(true)}
            </details>
          </div>
          {invalid && (
            <p role="alert">{t("Enter an opaque color in #RRGGBB format.")}</p>
          )}
          {conflict && (
            <section
              className="theme-editor-conflicts"
              aria-label={t("Readability conflicts")}
            >
              <h3>{t("Readability conflicts")}</h3>
              <p>
                {t(
                  "Both light and dark variants must pass the readability check.",
                )}
              </p>
              <ul>
                {variants.flatMap((entry) =>
                  entry.conflicts.map((row) => (
                    <li key={`${entry.mode}:${row.id}`}>
                      {t(
                        "{variant}: {role} on {background}, {ratio}:1; required {target}:1.",
                        {
                          variant: t(
                            entry.mode === "light"
                              ? "Light variant"
                              : "Dark variant",
                          ),
                          role: row.foreground,
                          background: row.background,
                          ratio: row.ratio.toFixed(2),
                          target: row.target,
                        },
                      )}{" "}
                      {row.suggestion
                        ? t("Suggested foreground: {color}", {
                            color: row.suggestion,
                          })
                        : t("Adjust the background or remove the override.")}
                    </li>
                  )),
                )}
              </ul>
              <p>
                {t("Correction removes these overrides: {roles}.", {
                  roles: repair.removed
                    .map(
                      (entry) =>
                        `${entry.variant}/${entry.role} (${entry.color})`,
                    )
                    .join(", "),
                })}
              </p>
              <button
                type="button"
                disabled={busy}
                onClick={() => {
                  flush();
                  setUndo(
                    editableThemeColors(
                      draft.getSnapshot()
                        .value as AppearancePreferences["palette"],
                    ),
                  );
                  setColors(
                    proposeReadableTheme(
                      editableThemeColors(
                        draft.getSnapshot()
                          .value as AppearancePreferences["palette"],
                      ),
                      options,
                    ).colors,
                  );
                  setColorInputs({});
                }}
              >
                {t("Restore readable overrides")}
              </button>
            </section>
          )}
          {undo && (
            <button
              type="button"
              disabled={busy}
              onClick={() => {
                setColors(undo);
                setColorInputs({});
                setUndo(undefined);
              }}
            >
              {t("Undo correction")}
            </button>
          )}
        </div>
        <div className="theme-editor-previews">
          {variants.map((entry) => (
            <ThemeDraftPreview
              key={entry.mode}
              palette={entry}
              preferences={palette}
              options={options}
              textSize={appearance.textSize}
              codeTheme={appearance.preferences.code.code_theme}
              t={t}
            />
          ))}
        </div>
      </div>
      {snapshot.conflict && (
        <div role="alert">
          <p>
            {t(
              "Other windows changed these colors. Your draft is kept. Reload or confirm overwrite.",
            )}
          </p>
          <button
            type="button"
            disabled={busy}
            onClick={() => {
              pending.current = [];
              draft.reload();
              setColors(
                editableThemeColors(
                  draft.getSnapshot().value as AppearancePreferences["palette"],
                ),
              );
              setColorInputs({});
              setUndo(undefined);
            }}
          >
            {t("Reload colors")}
          </button>
          <button
            type="button"
            disabled={busy || conflict || invalid}
            onClick={() => void submit("apply", true)}
          >
            {t("Confirm overwrite")}
          </button>
        </div>
      )}
      {error && (
        <p role="alert">
          {t(
            error === "apply"
              ? "Could not apply colors. Your draft is kept. Try again."
              : error === "save"
                ? "The theme library could not be saved. Your draft is kept. Try again."
                : error === "name"
                  ? "Theme name must contain 1–64 characters and no control characters."
                  : "Both light and dark variants must pass the readability check.",
          )}
        </p>
      )}
      <footer className="personalization-actions">
        <button type="button" disabled={busy} onClick={onClose}>
          {t("Cancel")}
        </button>
        {onSave && (
          <button
            type="button"
            disabled={busy || invalid || conflict}
            onClick={() => void submit("save")}
          >
            {t("Save to library")}
          </button>
        )}
        <button
          type="button"
          disabled={busy || invalid || conflict}
          onClick={() => void submit("apply")}
        >
          {t("Apply colors")}
        </button>
      </footer>
    </dialog>
  );
}
