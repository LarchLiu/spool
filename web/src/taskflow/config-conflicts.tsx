import type { Translator } from "../i18n";
import type { useTaskConfigDraft } from "./config-draft";

export function TaskConfigConflicts({
  draft,
  viewingLatest,
  onViewLatest,
  disabled,
  canResolve = true,
  t,
}: {
  draft: ReturnType<typeof useTaskConfigDraft>;
  viewingLatest: boolean;
  onViewLatest: (viewing: boolean) => void;
  disabled: boolean;
  canResolve?: boolean;
  t: Translator;
}) {
  if (!draft.conflicts.length) return null;
  return (
    <section
      className="tf-config-conflicts"
      aria-label={t("Conflicting task settings")}
    >
      <div role="alert">
        <p>
          {t(
            "These task settings changed elsewhere. Compare the latest values before saving:",
          )}
        </p>
        <ul>
          {draft.conflicts.map((field) => (
            <li key={field}>{t(field)}</li>
          ))}
        </ul>
      </div>
      <div className="tf-config-conflict-actions">
        <button
          type="button"
          disabled={disabled}
          onClick={() => onViewLatest(!viewingLatest)}
        >
          {t(viewingLatest ? "View draft values" : "View latest values")}
        </button>
        {viewingLatest && canResolve && (
          <>
            <button
              type="button"
              disabled={disabled}
              onClick={() => {
                draft.resolve(false);
                onViewLatest(false);
              }}
            >
              {t("Use latest values for conflicts")}
            </button>
            <button
              type="button"
              disabled={disabled}
              onClick={() => {
                draft.resolve(true);
                onViewLatest(false);
              }}
            >
              {t("Keep draft values for conflicts")}
            </button>
          </>
        )}
      </div>
    </section>
  );
}
