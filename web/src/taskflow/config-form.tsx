import type { ReactNode } from "react";
import { Bot as BotIcon, GitBranch, Settings2 } from "lucide-react";
import type { Translator } from "../i18n";
import type { NamedPerson } from "../user-name";
import type { Bot, TaskConfig } from "./types";
import { TaskSelect } from "./select";
import { ConfigSection } from "./config-section";
import {
  BotBindingSettings,
  CheckSettings,
  GrantSettings,
} from "./config-fields";
import { RepositoryFields, type useTaskRepository } from "./repository-fields";

// Both task settings entry points share the complete form and its semantics.
export function TaskConfigFields({
  value,
  library,
  members,
  repository,
  onChange,
  moreAssistants,
  t,
}: {
  value: TaskConfig;
  library: Bot[];
  members: NamedPerson[];
  repository: ReturnType<typeof useTaskRepository>;
  onChange: (patch: Partial<TaskConfig>) => void;
  moreAssistants?: ReactNode;
  t: Translator;
}) {
  return (
    <>
      <ConfigSection
        title={t("Repository branches")}
        description={t("Set the source and destination for task changes.")}
        icon={GitBranch}
      >
        <RepositoryFields
          value={value}
          repository={repository}
          onChange={onChange}
          t={t}
        />
      </ConfigSection>
      <ConfigSection
        title={t("Assistants")}
        description={t("Choose a default assistant for each stage.")}
        icon={BotIcon}
      >
        <div className="tf-config-grid tf-config-assistants">
          {(
            [
              ["Development assistant", "work_bot", "work"],
              ["Review assistant", "review_bot", "review"],
              ["Merge assistant", "merge_bot", "merge"],
            ] as const
          ).map(([label, key, role]) => (
            <label key={key}>
              {t(label)}
              <TaskSelect
                aria-label={t(label)}
                value={value[key] || ""}
                onChange={(e) => onChange({ [key]: e })}
              >
                <option value="">{t("Choose an assistant")}</option>
                {library
                  .filter(
                    (b) =>
                      !b.disabled &&
                      !b.archived &&
                      b.roles.includes(role) &&
                      (role !== "review" || b.backend === "codex"),
                  )
                  .map((b) => (
                    <option key={b.id} value={b.id}>
                      {b.name} · {b.backend} · {b.model} · v{b.version}
                    </option>
                  ))}
              </TaskSelect>
            </label>
          ))}
        </div>
        {moreAssistants}
        <BotBindingSettings
          value={value.bot_bindings}
          library={library}
          onChange={(bot_bindings) => onChange({ bot_bindings })}
          t={t}
        />
      </ConfigSection>
      <ConfigSection
        title={t("Review and execution")}
        description={t("Control review cycles and task run time.")}
        icon={Settings2}
      >
        <div className="tf-config-grid tf-config-execution">
          <label>
            {t("Review policy")}
            <TaskSelect
              aria-label={t("Review policy")}
              value={value.review_policy || "human"}
              onChange={(e) => onChange({ review_policy: e })}
            >
              <option value="human">{t("Human")}</option>
              <option value="agent">{t("Assistant")}</option>
            </TaskSelect>
          </label>
          <label>
            {t("Review cycle limit")}
            <input
              type="number"
              min={1}
              max={100}
              required
              value={value.max_review_cycles ?? 3}
              onChange={(e) =>
                onChange({ max_review_cycles: Number(e.target.value) })
              }
            />
          </label>
          <label>
            {t("Run time limit (seconds; 0 = unlimited)")}
            <input
              type="number"
              min={0}
              max={86400}
              value={value.run_timeout_seconds ?? 0}
              onChange={(e) =>
                onChange({ run_timeout_seconds: Number(e.target.value) })
              }
            />
          </label>
        </div>
      </ConfigSection>
      <CheckSettings
        value={value.checks || []}
        onChange={(checks) => onChange({ checks })}
        t={t}
      />
      <GrantSettings
        value={value.grants || []}
        members={members}
        branches={repository.data?.branches || []}
        onChange={(grants) => onChange({ grants })}
        t={t}
      />
    </>
  );
}
