import {
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import {
  Accessibility,
  BookOpen,
  Code,
  Palette,
  PanelsTopLeft,
} from "lucide-react";
import { CustomSelect } from "./custom-select";
import {
  appearanceFieldEnabled,
  type AppearanceGroup,
} from "./appearance-preferences";
import type { TextSize } from "./generated/typography";
import type { MessageKey, Translator } from "./i18n";
import type { ThemeLibraryStore } from "./theme-library";
import { ThemeLibraryPanel } from "./theme-library-panel";
import {
  personalizationSchema,
  personalizationTargets,
  resetPersonalization,
  setPersonalizationField,
  type PersonalizationResetResult,
  type PersonalizationStores,
  type PersonalizationTarget,
} from "./personalization-settings";
import "./personalization-settings.css";

const icons = {
  palette: Palette,
  "book-open": BookOpen,
  code: Code,
  "panels-top-left": PanelsTopLeft,
  accessibility: Accessibility,
};

function ResetConfirmation({
  t,
  onConfirm,
  onClose,
}: {
  t: Translator;
  onConfirm: () => void;
  onClose: () => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const id = useId();
  useEffect(() => {
    const element = dialog.current!;
    element.showModal();
    return () => element.close();
  }, []);
  return (
    <dialog
      className="personalization-confirm"
      ref={dialog}
      aria-labelledby={id}
      onCancel={(event) => {
        event.preventDefault();
        event.stopPropagation();
        onClose();
      }}
    >
      <h3 id={id}>{t("Restore all personalization")}</h3>
      <p>
        {t(
          "Restore text size and all personalization groups? Display mode, language, notifications, sidebar settings, and saved themes will not change.",
        )}
      </p>
      <div className="personalization-actions">
        <button type="button" autoFocus onClick={onClose}>
          {t("Cancel")}
        </button>
        <button type="button" onClick={onConfirm}>
          {t("Restore defaults")}
        </button>
      </div>
    </dialog>
  );
}

// 注入已有权威入口，让生产设置与隔离开发预览使用同一控件，不引入第二套存储。
export function PersonalizationSettingsPanel({
  stores,
  t,
  library,
}: {
  stores: PersonalizationStores;
  t: Translator;
  library?: ThemeLibraryStore;
}) {
  const appearance = useSyncExternalStore(
    stores.appearance.subscribe,
    stores.appearance.getSnapshot,
    stores.appearance.getSnapshot,
  );
  const typography = useSyncExternalStore(
    stores.typography.subscribe,
    stores.typography.getSnapshot,
    stores.typography.getSnapshot,
  );
  const [confirmReset, setConfirmReset] = useState(false);
  const [busy, setBusy] = useState(false);
  const [operationFailed, setOperationFailed] = useState(false);
  const [changed, setChanged] = useState(false);
  const [resetResult, setResetResult] =
    useState<PersonalizationResetResult | null>(null);
  const working = useRef(false);
  const pendingFocus = useRef<HTMLElement | null>(null);
  const section = useRef<HTMLElement>(null);
  const alive = useRef(true);
  const id = useId();
  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);
  const translate = (key: string) => t(key as MessageKey);
  const saving =
    busy || appearance.status === "pending" || typography.status === "pending";
  useLayoutEffect(() => {
    if (saving) return;
    const target = pendingFocus.current;
    pendingFocus.current = null;
    // 控件临时禁用会丢失焦点；若用户已移到其他位置，不抢回焦点。
    if (target?.isConnected && document.activeElement === document.body)
      target.focus({ preventScroll: true });
  }, [saving]);
  const locked = (group: AppearanceGroup) =>
    appearance.status === "read-only" ||
    appearance.readOnlyGroups.includes(group);
  const targetLabel = (target: PersonalizationTarget) =>
    translate(
      target === "textSize"
        ? personalizationSchema.textSize.label
        : personalizationSchema.groups.find((group) => group.id === target)!
            .label,
    );
  async function perform(operation: () => Promise<unknown>) {
    if (working.current) return;
    working.current = true;
    const focused = document.activeElement;
    pendingFocus.current =
      focused instanceof HTMLElement &&
      section.current?.contains(focused) &&
      !focused.closest(".personalization-confirm")
        ? focused
        : null;
    setBusy(true);
    setOperationFailed(false);
    setResetResult(null);
    try {
      await operation();
      if (alive.current) setChanged(true);
    } catch {
      if (alive.current) setOperationFailed(true);
    } finally {
      working.current = false;
      if (alive.current) setBusy(false);
    }
  }
  const restore = (targets?: readonly PersonalizationTarget[]) =>
    perform(async () => {
      const result = await resetPersonalization(stores, targets);
      if (alive.current) setResetResult(result);
    });
  const failed =
    operationFailed ||
    appearance.status === "failed" ||
    typography.status === "failed";
  const pageOnly =
    appearance.status === "page-only" || typography.status === "page-only";
  return (
    <section
      ref={section}
      className="personalization-settings"
      aria-labelledby={`${id}-title`}
    >
      <h2 id={`${id}-title`}>{t("Personalization")}</h2>
      <p className="personalization-help">
        {t(
          "Personalization is saved only on this device, not to your account.",
        )}
      </p>
      <div
        className="personalization-row"
        data-personalization-field="text_size"
      >
        <span>{translate(personalizationSchema.textSize.label)}</span>
        <CustomSelect
          label={translate(personalizationSchema.textSize.label)}
          value={typography.textSize}
          menuClassName="personalization-select-menu"
          disabled={saving || typography.status === "read-only"}
          options={personalizationSchema.textSize.options.map((option) => ({
            value: option.value,
            label: translate(option.label),
          }))}
          onChange={(value) =>
            void perform(() => stores.typography.update(value as TextSize))
          }
        />
        <button
          type="button"
          disabled={saving || typography.status === "read-only"}
          onClick={() => void perform(() => stores.typography.reset())}
        >
          {t("Restore text size")}
        </button>
      </div>
      {typography.status === "read-only" && (
        <p className="personalization-help">
          {t("These preferences are read-only in this window.")}
        </p>
      )}
      {personalizationSchema.groups.map((group) => {
        const groupID = group.id as AppearanceGroup;
        const values = appearance.preferences[groupID] as Record<
          string,
          string
        >;
        const Icon = icons[group.icon as keyof typeof icons];
        const helpID = `${id}-${group.id}-help`;
        const readOnly = locked(groupID);
        return (
          <details key={group.id} open={groupID === "palette"}>
            <summary>
              <Icon size={18} aria-hidden="true" />
              <span>{translate(group.label)}</span>
              <span className="personalization-summary">
                {group.fields
                  .filter((field) => appearanceFieldEnabled(groupID, field.id))
                  .map((field) =>
                    translate(
                      field.options.find(
                        (option) => option.value === values[field.id],
                      )?.label ?? "Custom colors",
                    ),
                  )
                  .join(" · ")}
              </span>
            </summary>
            <p id={helpID} className="personalization-help">
              {translate(group.help)}
            </p>
            {readOnly && (
              <p className="personalization-help">
                {appearance.readOnlyGroups.includes(groupID)
                  ? t(
                      "These preferences were saved by a newer version and are read-only here.",
                    )
                  : t("These preferences are read-only in this window.")}
              </p>
            )}
            <fieldset
              disabled={saving || readOnly}
              aria-describedby={helpID}
              aria-label={translate(group.label)}
            >
              {group.fields
                .filter((field) => appearanceFieldEnabled(groupID, field.id))
                .map((field) => {
                  const options = field.options.map((option) => ({
                    value: option.value,
                    label: translate(option.label),
                    disabled: false,
                  }));
                  if (groupID === "palette" && values[field.id] === "custom")
                    options.push({
                      value: "custom",
                      label: t("Custom colors"),
                      disabled: true,
                    });
                  return (
                    <div
                      key={field.id}
                      className="personalization-row"
                      data-personalization-field={field.id}
                    >
                      <span>{translate(field.label)}</span>
                      <CustomSelect
                        label={translate(field.label)}
                        value={values[field.id]}
                        menuClassName="personalization-select-menu"
                        options={options}
                        disabled={saving || readOnly}
                        onChange={(value) =>
                          void perform(() =>
                            setPersonalizationField(
                              stores,
                              groupID,
                              field.id,
                              value,
                            ),
                          )
                        }
                      />
                    </div>
                  );
                })}
              <button type="button" onClick={() => void restore([groupID])}>
                {translate(group.resetLabel)}
              </button>
            </fieldset>
            {groupID === "palette" && library && (
              <ThemeLibraryPanel
                stores={stores}
                library={library}
                t={t}
                disabled={saving || readOnly}
              />
            )}
          </details>
        );
      })}
      <div className="personalization-actions">
        <button
          type="button"
          disabled={
            saving ||
            (appearance.status === "read-only" &&
              typography.status === "read-only")
          }
          onClick={() => setConfirmReset(true)}
        >
          {t("Restore all personalization")}
        </button>
        {!!resetResult?.failed.length && (
          <button
            type="button"
            disabled={saving}
            onClick={() => void restore(resetResult.failed)}
          >
            {t("Retry")}
          </button>
        )}
      </div>
      <div
        aria-live="polite"
        aria-atomic="true"
        className="personalization-status"
      >
        {!saving && pageOnly && (
          <p role="status">
            {t(
              "These preferences are only available on this page and will not survive a reload.",
            )}
          </p>
        )}
        {saving ? (
          <p role="status">{t("Saving personalization...")}</p>
        ) : resetResult?.failed.length ? (
          <p role="alert">
            {t(
              "Some preferences could not be reset: {groups}. Retry those groups.",
              {
                groups: resetResult.failed.map(targetLabel).join(" · "),
              },
            )}
          </p>
        ) : resetResult ? (
          <p role="status">
            {resetResult.restored.length === personalizationTargets.length
              ? t("All personalization was restored.")
              : t("Personalization saved.")}
          </p>
        ) : failed ? (
          <p role="alert">
            {t(
              "Personalization could not be saved. Your last saved settings have been restored. Try again.",
            )}
          </p>
        ) : changed && !pageOnly ? (
          <p role="status">{t("Personalization saved.")}</p>
        ) : null}
      </div>
      {confirmReset && (
        <ResetConfirmation
          t={t}
          onClose={() => setConfirmReset(false)}
          onConfirm={() => {
            setConfirmReset(false);
            void restore();
          }}
        />
      )}
    </section>
  );
}
