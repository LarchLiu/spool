import { TaskSelect } from "./select";
import type { Translator } from "../i18n";
import type { TaskConfig, Bot } from "./types";
import { userName, type NamedPerson } from "../user-name";
import {
  FilePenLine,
  ListChecks,
  Plus,
  ScanSearch,
  ShieldCheck,
  Trash2,
} from "lucide-react";
import { Toggle } from "../settings-ui";
import { ConfigSection } from "./config-section";
import { BranchPicker } from "./repository-fields";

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
    <div
      className="tf-bot-bindings"
      role="group"
      aria-label={t("Project assistants")}
    >
      <div className="tf-binding-summary">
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
        {value == null && <p>{t("Use all authorized assistants")}</p>}
      </div>
      {value != null ? (
        <div className="tf-binding-list">
          {value.map((binding) => (
            <div className="tf-binding-row" key={binding.bot_id}>
              <strong>
                {library.find((b) => b.id === binding.bot_id)?.name ||
                  binding.bot_id}
              </strong>
              <div className="tf-permission-options">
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
              </div>
              <button
                type="button"
                className="tf-config-remove"
                aria-label={`${t("Remove")} · ${library.find((b) => b.id === binding.bot_id)?.name || t("Assistant")}`}
                onClick={() =>
                  onChange(value.filter((b) => b.bot_id !== binding.bot_id))
                }
              >
                <Trash2 size={14} aria-hidden="true" />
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
        </div>
      ) : null}
    </div>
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
    <ConfigSection
      title={t("Validation checks")}
      description={t("Run these commands to validate task output.")}
      icon={ListChecks}
      action={
        <button
          type="button"
          onClick={() =>
            onChange([...value, { id: "", args: [""], required: true }])
          }
        >
          <Plus size={14} aria-hidden="true" />
          {t("Add check")}
        </button>
      }
    >
      {!value.length && (
        <p className="tf-config-empty">
          {t("No validation checks configured.")}
        </p>
      )}
      <div className="tf-config-list">
        {value.map((check, index) => (
          <div className="tf-check-card" key={index}>
            <div className="tf-config-card-header">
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
              <button
                type="button"
                className="tf-config-remove"
                onClick={() => onChange(value.filter((_, i) => i !== index))}
              >
                <Trash2 size={14} aria-hidden="true" />
                {t("Remove")}
              </button>
            </div>
            <label>
              {t("Command arguments, one per line")}
              <textarea
                rows={3}
                required
                placeholder={"bun\nrun\ncheck"}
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
          </div>
        ))}
      </div>
    </ConfigSection>
  );
}
export function GrantSettings({
  value,
  members,
  branches,
  onChange,
  t,
}: {
  value: TaskConfig["grants"];
  members: NamedPerson[];
  branches: string[];
  onChange: (value: TaskConfig["grants"]) => void;
  t: Translator;
}) {
  return (
    <ConfigSection
      title={t("Task permissions")}
      description={t(
        "Choose who can edit planning, review code and merge branches.",
      )}
      icon={ShieldCheck}
      action={
        <button
          type="button"
          disabled={
            !members.some(
              (member) => !value.some((grant) => grant.user_id === member.id),
            )
          }
          onClick={() =>
            onChange([
              ...value,
              { user_id: "", edit: false, review: false, branches: [] },
            ])
          }
        >
          <Plus size={14} aria-hidden="true" />
          {t("Add member permission")}
        </button>
      }
    >
      {!value.length && (
        <p className="tf-config-empty">
          {t("No additional member permissions.")}
        </p>
      )}
      <div className="tf-config-list">
        {value.map((grant, index) => {
          const update = (patch: Partial<typeof grant>) =>
            onChange(
              value.map((g, i) => (i === index ? { ...g, ...patch } : g)),
            );
          return (
            <div key={index} className="tf-grant-card">
              <div className="tf-grant-header">
                <div className="tf-grant-member">
                  <span>{t("Member")}</span>
                  <TaskSelect
                    required
                    aria-label={t("Member")}
                    value={grant.user_id}
                    onChange={(user_id) => update({ user_id })}
                  >
                    <option value="">{t("Select a person")}</option>
                    {!!grant.user_id &&
                      !members.some(
                        (member) => member.id === grant.user_id,
                      ) && (
                        <option value={grant.user_id} disabled>
                          {t("Unavailable")}
                        </option>
                      )}
                    {members.map((member) => (
                      <option
                        key={member.id}
                        value={member.id}
                        disabled={value.some(
                          (other, i) =>
                            i !== index && other.user_id === member.id,
                        )}
                      >
                        {userName(member)}
                        {members.some(
                          (other) =>
                            other.id !== member.id &&
                            userName(other) === userName(member),
                        ) &&
                        member.username &&
                        member.nickname.trim() &&
                        member.username !== member.nickname.trim()
                          ? ` (${member.username})`
                          : ""}
                      </option>
                    ))}
                  </TaskSelect>
                </div>
                <button
                  type="button"
                  className="tf-config-remove"
                  aria-label={t("Remove")}
                  title={t("Remove")}
                  onClick={() => onChange(value.filter((_, i) => i !== index))}
                >
                  <Trash2 size={16} aria-hidden="true" />
                </button>
              </div>
              <div className="tf-permission-toggles">
                <label className="tf-permission-toggle">
                  <span>
                    <FilePenLine size={16} aria-hidden="true" />
                    {t("Planning edit")}
                  </span>
                  <Toggle
                    label={t("Planning edit")}
                    value={grant.edit}
                    onChange={(edit) => update({ edit })}
                  />
                </label>
                <label className="tf-permission-toggle">
                  <span>
                    <ScanSearch size={16} aria-hidden="true" />
                    {t("Review")}
                  </span>
                  <Toggle
                    label={t("Review")}
                    value={grant.review}
                    onChange={(review) => update({ review })}
                  />
                </label>
              </div>
              <BranchPicker
                label={t("Allowed merge branches")}
                value={grant.branches ?? []}
                branches={branches}
                onChange={(branches) => update({ branches })}
                t={t}
              />
            </div>
          );
        })}
      </div>
    </ConfigSection>
  );
}
