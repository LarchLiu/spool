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

export function AgentModelMenu({
  agents,
  selection,
  currentBackend,
  memory,
  t,
  onChange,
  inline = false,
}: {
  agents: Pick<Agent, "backend" | "catalog" | "enabled" | "installed" | "display_name">[];
  selection?: ModelSelection;
  inline?: boolean;
  currentBackend?: ModelSelection["backend"];
  memory?: ModelSelectionMemory;
  t: Translator;
  onChange: (selection: ModelSelection) => void;
}) {
  const localMemory = useRef(new ModelSelectionMemory());
  const selections = memory || localMemory.current;
  const change = (next: ModelSelection) => {
    selections.remember(next);
    onChange(next);
  };
  const agent = agents.find((item) => item.backend === selection?.backend);
  const model = agent?.catalog.models?.find(
    (item) => item.model === selection?.model,
  );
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
          const models = [...(item.catalog.models || [])];
          if (
            item.backend === selection?.backend &&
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
              {(models.length
                ? models
                : [
                    {
                      model: "",
                      displayName: t("CLI default"),
                      description: "",
                      summary: undefined,
                    },
                  ]
              ).map((model) => {
                const active =
                  item.backend === selection?.backend &&
                  model.model === selection.model;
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
                      change(selections.choose(item, model.model));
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
            </section>
          );
        })}
      </div>
      {selection && !isACP(selection.backend) && (levels.length ? (
        <div className="model-effort">
          <strong className="effort-heading">
            {effortLabel(selection.effort, t)}
          </strong>
          <div className="effort-track">
            <input
              aria-label={t("Reasoning level")}
              aria-valuetext={effortLabel(selection.effort, t)}
              type="range"
              min={0}
              max={Math.max(0, levels.length - 1)}
              value={levelIndex}
              disabled={levels.length < 2}
              onChange={(event) =>
                change({
                  ...selection,
                  effort: levels[Number(event.target.value)].reasoningEffort,
                })
              }
              style={{
                background: `linear-gradient(to right,#369bea ${levels.length < 2 ? 100 : (levelIndex / (levels.length - 1)) * 100}%,var(--track) 0)`,
              }}
            />
            <div className="effort-ticks" aria-hidden="true">
              {(levels.length ? levels : [{}]).map((_, index) => (
                <i
                  key={index}
                  className={index === levelIndex ? "selected" : undefined}
                />
              ))}
            </div>
          </div>
          <div className="effort-caption">
            <span>
              {t(selection.backend === "claude" ? "Default" : "Less")}
            </span>
            <span>{t("More")}</span>
          </div>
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
