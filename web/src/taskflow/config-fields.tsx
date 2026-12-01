import { TaskSelect } from "./select";
import type { Translator } from "../i18n";
import type { TaskConfig, Bot } from "./types";

export function BotBindingSettings({
  value,
  library,
  onChange,
  t,
}: {
  value: TaskConfig["bot_bindings"];
  library: Bot[];
  onChange: (value: TaskConfig["bot_bindings"]) => void;
  t: Translator;
}) {
  return (
    <fieldset>
      <legend>{t("Project assistants")}</legend>
      <label>
        <input
          type="checkbox"
          checked={value != null}
          onChange={(e) =>
            onChange(
              e.target.checked
                ? library
                    .filter((b) => !b.disabled && !b.archived)
                    .map((b) => ({ bot_id: b.id, roles: b.roles }))
                : null,
            )
          }
        />
        {t("Limit to selected assistants")}
      </label>
      {value != null ? (
        <>
          {value.map((binding) => (
            <div className="tf-config-row" key={binding.bot_id}>
              <strong>
                {library.find((b) => b.id === binding.bot_id)?.name ||
                  binding.bot_id}
              </strong>
              {(["work", "review", "merge"] as const).map((role) => (
                <label key={role}>
                  <input
                    type="checkbox"
                    checked={binding.roles.includes(role)}
                    disabled={
                      !library
                        .find((b) => b.id === binding.bot_id)
                        ?.roles.includes(role)
                    }
                    onChange={(e) =>
                      onChange(
                        value.map((b) =>
                          b.bot_id === binding.bot_id
                            ? {
                                ...b,
                                roles: e.target.checked
                                  ? [...b.roles, role]
                                  : b.roles.filter((r) => r !== role),
                              }
                            : b,
                        ),
                      )
                    }
                  />
                  {t(
                    (
                      {
                        work: "Development Bot",
                        review: "Review Bot",
                        merge: "Merge Bot",
                      } as const
                    )[role],
                  )}
                </label>
              ))}
              <button
                type="button"
                onClick={() =>
                  onChange(value.filter((b) => b.bot_id !== binding.bot_id))
                }
              >
                {t("Remove")}
              </button>
            </div>
          ))}
          <TaskSelect
            aria-label={t("Choose an assistant")}
            value=""
            onChange={(e) => {
              const b = library.find((b) => b.id === e);
              if (b) onChange([...value, { bot_id: b.id, roles: b.roles }]);
            }}
          >
            <option value="">{t("Choose an assistant")}</option>
            {library
              .filter(
                (b) =>
                  !b.disabled &&
                  !b.archived &&
                  !value.some((v) => v.bot_id === b.id),
              )
              .map((b) => (
                <option key={b.id} value={b.id}>
                  {b.name} · {b.backend} · {b.model}
                </option>
              ))}
          </TaskSelect>
        </>
      ) : (
        <p>{t("Use all authorized assistants")}</p>
      )}
    </fieldset>
  );
}
export function CheckSettings({
  value,
  onChange,
  t,
}: {
  value: TaskConfig["checks"];
  onChange: (value: TaskConfig["checks"]) => void;
  t: Translator;
}) {
  return (
    <fieldset>
      <legend>{t("Checks")}</legend>
      {value.map((check, index) => (
        <div className="tf-config-row" key={index}>
          <label>
            {t("Name")}
            <input
              required
              value={check.id}
              onChange={(e) =>
                onChange(
                  value.map((c, i) =>
                    i === index ? { ...c, id: e.target.value } : c,
                  ),
                )
              }
            />
          </label>
          <label>
            {t("Command arguments, one per line")}
            <textarea
              rows={4}
              required
              value={check.args.join("\n")}
              onChange={(e) =>
                onChange(
                  value.map((c, i) =>
                    i === index
                      ? { ...c, args: e.target.value.split("\n") }
                      : c,
                  ),
                )
              }
            />
          </label>
          <label>
            <input
              type="checkbox"
              checked={check.required}
              onChange={(e) =>
                onChange(
                  value.map((c, i) =>
                    i === index ? { ...c, required: e.target.checked } : c,
                  ),
                )
              }
            />
            {t("Required")}
          </label>
          <button
            type="button"
            onClick={() => onChange(value.filter((_, i) => i !== index))}
          >
            {t("Remove")}
          </button>
        </div>
      ))}
      <button
        type="button"
        onClick={() =>
          onChange([...value, { id: "", args: [""], required: true }])
        }
      >
        {t("Add check")}
      </button>
    </fieldset>
  );
}
export function GrantSettings({
  value,
  onChange,
  t,
}: {
  value: TaskConfig["grants"];
  onChange: (value: TaskConfig["grants"]) => void;
  t: Translator;
}) {
  return (
    <fieldset>
      <legend>{t("Task permissions")}</legend>
      {value.map((grant, index) => {
        const update = (patch: Partial<typeof grant>) =>
          onChange(value.map((g, i) => (i === index ? { ...g, ...patch } : g)));
        return (
          <div key={index} className="tf-config-row">
            <label>
              {t("Member ID")}
              <input
                required
                value={grant.user_id}
                onChange={(e) => update({ user_id: e.target.value })}
              />
            </label>
            <label>
              <input
                type="checkbox"
                checked={grant.edit}
                onChange={(e) => update({ edit: e.target.checked })}
              />
              {t("Planning edit")}
            </label>
            <label>
              <input
                type="checkbox"
                checked={grant.review}
                onChange={(e) => update({ review: e.target.checked })}
              />
              {t("Review")}
            </label>
            <label>
              {t("Allowed merge branches")}
              <textarea
                value={grant.branches.join("\n")}
                onChange={(e) =>
                  update({
                    branches: e.target.value
                      .split("\n")
                      .map((s) => s.trim())
                      .filter(Boolean),
                  })
                }
              />
            </label>
            <button
              type="button"
              onClick={() => onChange(value.filter((_, i) => i !== index))}
            >
              {t("Remove")}
            </button>
          </div>
        );
      })}
      <button
        type="button"
        onClick={() =>
          onChange([
            ...value,
            { user_id: "", edit: false, review: false, branches: [] },
          ])
        }
      >
        {t("Add member permission")}
      </button>
    </fieldset>
  );
}
