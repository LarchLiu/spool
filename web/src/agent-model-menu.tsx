import { Check } from "lucide-react";
import { useRef } from "react";
import { effortLabel, type Translator } from "./i18n";
import type { Agent } from "./types";
import {
  ModelSelectionMemory,
  effortChoices,
  type ModelSelection,
} from "./model-selection";
import { AgentIcon } from "./agent-icon";
import { agentName, availableAgent, isACP } from "./agent-presentation";
import { ACPAgentControls, ACPThinkingControls, acpModelOptions, type ACPConfigControls } from "./acp-agent-controls";
import { ModelEffort } from "./model-effort";

export function AgentModelMenu({
  agents,
  selection,
  currentBackend,
  memory,
  t,
  onChange,
  inline = false,
  acpConfig,
  onConfigError = () => {},
}: {
  agents: Pick<Agent, "backend" | "catalog" | "enabled" | "installed" | "display_name">[];
  selection?: ModelSelection;
  inline?: boolean;
  currentBackend?: ModelSelection["backend"];
  memory?: ModelSelectionMemory;
  t: Translator;
  onChange: (selection: ModelSelection) => void;
  acpConfig?: ACPConfigControls;
  onConfigError?: (error: unknown) => void;
}) {
  const localMemory = useRef(new ModelSelectionMemory());
  const selections = memory || localMemory.current;
  const change = (next: ModelSelection) => {
    selections.remember(next);
    onChange(next);
  };
  const agent = agents.find((item) => item.backend === selection?.backend);
  const model = agent && !isACP(agent.backend) ? agent.catalog.models?.find(
    (item) => item.model === selection?.model,
  ) : undefined;
  const levels = selection ? effortChoices(selection.backend, model) : [];
  const levelIndex = Math.max(
    0,
    levels.findIndex((level) => level.reasoningEffort === selection?.effort),
  );
  return (
    <div
      className={inline ? "model-popover model-menu-inline" : "model-popover"}
      role="region"
      aria-label={t("Choose agent and model")}
    >
      <div className="agent-model-groups">
        {agents.map((item) => {
          const available = availableAgent(item) && (!currentBackend || currentBackend === item.backend || (!isACP(currentBackend) && !isACP(item.backend)));
          const acp = isACP(item.backend);
          const models = acp ? [] : [...(item.catalog.models || [])];
          if (
            !acp && item.backend === selection?.backend &&
            selection.model &&
            !models.some((model) => model.model === selection.model)
          ) {
            models.unshift({
              model: selection.model,
              displayName: selection.model,
              defaultReasoningEffort: "",
              supportedReasoningEfforts: [],
            });
          }
          return (
            <section
              key={item.backend}
              role="group"
              aria-label={agentName(item.backend, item.display_name)}
            >
              <h3>
                <span className="agent-group-name">
                  <AgentIcon backend={item.backend} decorative />
                  {agentName(item.backend, item.display_name)}
                </span>
                <small>
                  {!item.enabled
                    ? t("Disabled")
                    : !item.installed
                      ? t("Not installed")
                      : ""}
                </small>
              </h3>
              {(acp && item.backend === selection?.backend && acpConfig && acpModelOptions(item.backend, acpConfig.options).length > 0
                ? []
                : models.length
                ? models
                : [
                    {
                      model: "",
                      displayName: t(acp ? "Agent default" : "CLI default"),
                      description: "",
                      summary: undefined,
                    },
                  ]
              ).map((model) => {
                const active =
                  item.backend === selection?.backend &&
                  (acp || model.model === selection.model);
                return (
                  <button
                    type="button"
                    key={model.model}
                    className={
                      "agent-model-option " + (active ? "selected" : "")
                    }
                    aria-pressed={active}
                    disabled={!available}
                    onClick={() => {
                      if (selection) selections.remember(selection);
                      change(acp ? { backend: item.backend, model: "", effort: "" } : selections.choose(item, model.model));
                    }}
                  >
                    <span
                      title={
                        model.summary?.text || model.description || undefined
                      }
                    >
                      {model.displayName}
                    </span>
                    {active && <Check size={14} />}
                  </button>
                );
              })}
              {acp && item.backend === selection?.backend && acpConfig && <ACPAgentControls config={acpConfig} backend={item.backend}
                disabled={!available} t={t} onError={onConfigError} />}
            </section>
          );
        })}
      </div>
      {selection && isACP(selection.backend) && acpConfig && <ACPThinkingControls config={acpConfig} backend={selection.backend}
        disabled={!agent || !availableAgent(agent) || !!currentBackend && currentBackend !== selection.backend} t={t} onError={onConfigError} />}
      {selection && !isACP(selection.backend) && (levels.length ? (
        <div className="model-effort">
          <ModelEffort label={effortLabel(selection.effort, t)} ariaLabel={t("Reasoning level")}
            names={levels.map(level => effortLabel(level.reasoningEffort, t))} index={levelIndex}
            onChange={index => change({ ...selection, effort: levels[index].reasoningEffort })}
            captions={[t(selection.backend === "claude" ? "Default" : "Less"), t("More")]} />
        </div>
      ) : (
        <p>{t("This model has no adjustable reasoning level.")}</p>
      ))}
      {!inline && selection && !isACP(selection.backend) && (
        <>
          <p>{t("Applies to the next message. Context is preserved.")}</p>
          <p>
            {t(
              currentBackend && currentBackend !== selection.backend
                ? "The next message creates a new chat with the selected agent and converted context."
                : "Only sending with another agent creates a new chat. The original chat stays unchanged.",
            )}
          </p>
        </>
      )}
    </div>
  );
}
