import { Check } from "lucide-react";
import { useEffect, useRef, useState, type CSSProperties } from "react";
import { effortLabel, type Translator } from "./i18n";
import type { Agent } from "./types";
import {
  ModelSelectionMemory,
  compatibleChatBackend,
  effortChoices,
  type ModelSelection,
} from "./model-selection";
import { AgentIcon } from "./agent-icon";
import { agentName, availableAgent, supportsAgentConfig } from "./agent-presentation";
import { AgentConfigStatus, AgentModelControls, AgentThinkingControls, agentConfigModelOptions, agentConfigDefaultLabel, type AgentConfigControls } from "./agent-config-controls";
import { ModelEffort } from "./model-effort";
import { useAgentConfigPreview, type AgentConfigPreview } from "./use-agent-config";
import { agentConfigSection } from "./agent-config";

type AgentMenuItem = Pick<Agent, "backend" | "catalog" | "enabled" | "installed" | "display_name"> & Partial<Pick<Agent, "capabilities" | "version" | "config_revision">>;

function agentStatus(item: AgentMenuItem, t: Translator): string {
  return !item.enabled ? t("Disabled") : !item.installed ? t("Not installed") : "";
}

export function AgentModelMenu({
  agents,
  selection,
  currentBackend,
  memory,
  t,
  onChange,
  inline = false,
  style,
  agentConfig,
  agentConfigPreview,
  onConfigError = () => {},
}: {
  agents: AgentMenuItem[];
  selection?: ModelSelection;
  inline?: boolean;
  style?: CSSProperties;
  currentBackend?: ModelSelection["backend"];
  memory?: ModelSelectionMemory;
  t: Translator;
  onChange: (selection: ModelSelection) => void;
  agentConfig?: AgentConfigControls;
  agentConfigPreview?: AgentConfigPreview;
  onConfigError?: (error: unknown) => void;
}) {
  const localMemory = useRef(new ModelSelectionMemory());
  const listRef = useRef<HTMLDivElement>(null);
  const selections = memory || localMemory.current;
  const compatibleBackend = (backend: ModelSelection["backend"]) => compatibleChatBackend(currentBackend, backend);
  const change = (next: ModelSelection) => {
    if (!compatibleBackend(next.backend)) return;
    if (selection) selections.remember(selection);
    selections.remember(next);
    onChange(next);
  };
  const isAvailable = (item: AgentMenuItem) => availableAgent(item) && compatibleBackend(item.backend);
  const defaultBackend =
    (selection?.backend && agents.some((item) => item.backend === selection.backend)
      ? selection.backend
      : undefined) ||
    agents.find(isAvailable)?.backend ||
    agents[0]?.backend ||
    "";
  const [viewedBackend, setViewedBackend] = useState<string>(defaultBackend);
  const prevSelectionBackend = useRef(selection?.backend);
  useEffect(() => {
    if (selection?.backend !== prevSelectionBackend.current) {
      prevSelectionBackend.current = selection?.backend;
      if (selection?.backend && agents.some((item) => item.backend === selection.backend)) {
        setViewedBackend(selection.backend);
      }
    }
  }, [selection?.backend, agents]);
  const activeAgent =
    agents.find(
      (item) =>
        item.backend === viewedBackend &&
        (isAvailable(item) || item.backend === selection?.backend),
    ) ||
    agents.find((item) => item.backend === defaultBackend) ||
    agents[0];
  const agent = agents.find((item) => item.backend === selection?.backend);
  const model = agent && !supportsAgentConfig(agent.backend) ? agent.catalog.models?.find(
    (item) => item.model === selection?.model,
  ) : undefined;
  const levels = selection ? effortChoices(selection.backend, model) : [];
  const levelIndex = Math.max(
    0,
    levels.findIndex((level) => level.reasoningEffort === selection?.effort),
  );
  const selectTab = (backend: string) => {
    setViewedBackend(backend);
    if (listRef.current) listRef.current.scrollTop = 0;
  };
  const activeAvailable = activeAgent ? isAvailable(activeAgent) : false;
  const activeConfigurableAgent = activeAgent ? supportsAgentConfig(activeAgent.backend) : false;
  const previewConfig = useAgentConfigPreview(
    activeAvailable && activeConfigurableAgent && activeAgent.backend !== selection?.backend ? agentConfigPreview : undefined,
    activeAgent,
    () => change({ backend: activeAgent!.backend, model: "", effort: "" }),
  );
  const visibleConfig = activeAgent?.backend === selection?.backend ? agentConfig : previewConfig;
  const activeModels = !activeAgent || activeConfigurableAgent ? [] : [...(activeAgent.catalog.models || [])];
  if (
    activeAgent &&
    !activeConfigurableAgent &&
    activeAgent.backend === selection?.backend &&
    selection.model &&
    !activeModels.some((entry) => entry.model === selection.model)
  ) {
    activeModels.unshift({
      model: selection.model,
      displayName: selection.model,
      defaultReasoningEffort: "",
      supportedReasoningEfforts: [],
    });
  }
  const activeStatus = activeAgent ? agentStatus(activeAgent, t) : "";
  return (
    <div
      className={inline ? "model-popover model-menu-inline" : "model-popover"}
      role="region"
      style={style}
      data-config-backend={activeConfigurableAgent ? activeAgent?.backend : undefined}
      aria-label={t("Choose agent and model")}
    >
      <div className="agent-model-groups">
        <div
          className="agent-model-rail"
          role="tablist"
          aria-orientation="vertical"
          aria-label={t("Agents")}
          onKeyDown={(event) => {
            if (!["ArrowDown", "ArrowUp", "Home", "End"].includes(event.key)) return;
            const tabs = [...event.currentTarget.querySelectorAll<HTMLButtonElement>('button[role="tab"]:not(:disabled)')];
            if (!tabs.length) return;
            const index = tabs.indexOf(document.activeElement as HTMLButtonElement);
            const next =
              event.key === "Home"
                ? 0
                : event.key === "End"
                  ? tabs.length - 1
                  : (index + (event.key === "ArrowDown" ? 1 : tabs.length - 1)) % tabs.length;
            const target = tabs[next];
            if (!target) return;
            event.preventDefault();
            target.focus();
            if (target.dataset.backend) selectTab(target.dataset.backend);
          }}
        >
          {agents.map((item) => {
            const available = isAvailable(item);
            const viewing = activeAgent?.backend === item.backend;
            const chosen = selection?.backend === item.backend;
            const name = agentName(item.backend, item.display_name);
            const status = agentStatus(item, t);
            const label = status ? `${name} · ${status}` : name;
            return (
              <button
                key={item.backend}
                type="button"
                role="tab"
                data-backend={item.backend}
                aria-selected={viewing}
                aria-label={label}
                title={label}
                disabled={!available}
                className={
                  "agent-rail-item" +
                  (viewing ? " active" : "") +
                  (chosen ? " chosen" : "")
                }
                onClick={() => selectTab(item.backend)}
              >
                <AgentIcon backend={item.backend} size={18} decorative />
              </button>
            );
          })}
        </div>
        <div className="agent-model-list" ref={listRef}>
          {activeAgent && (
            <section
              key={activeAgent.backend}
              role="group"
              aria-label={agentName(activeAgent.backend, activeAgent.display_name)}
            >
              <h3>
                <span className="agent-group-name">
                  {agentName(activeAgent.backend, activeAgent.display_name)}
                </span>
                <small>{activeStatus}</small>
              </h3>
              {(activeConfigurableAgent &&
                visibleConfig &&
                agentConfigModelOptions(activeAgent.backend, visibleConfig.displayCatalog?.config_options ?? visibleConfig.options).length > 0
                ? []
                : activeModels.length
                ? activeModels
                : [
                    {
                      model: "",
                      displayName: activeConfigurableAgent ? agentConfigDefaultLabel(activeAgent.backend, t) : t("CLI default"),
                      description: "",
                      summary: undefined,
                    },
                  ]
              ).map((entry) => {
                const active =
                  activeAgent.backend === selection?.backend &&
                  (activeConfigurableAgent || entry.model === selection.model);
                return (
                  <button
                    type="button"
                    key={entry.model}
                    className={
                      "agent-model-option " + (active ? "selected" : "")
                    }
                    aria-pressed={active}
                    disabled={!activeAvailable}
                    onClick={() => {
                      if (!isAvailable(activeAgent)) return;
                      if (activeConfigurableAgent && currentBackend === activeAgent.backend && activeAgent.backend !== selection?.backend) {
                        change({ backend: activeAgent.backend, model: "", effort: "" });
                        return;
                      }
                      if (activeConfigurableAgent && visibleConfig) {
                        // 正常 Agent default 仅撤销模型分区，不清权限或远端设置。
                        const values = visibleConfig.draftValues || visibleConfig.choices;
                        visibleConfig.resetDraft([...new Set([...(visibleConfig.draftIDs || []), ...Object.keys(values)])].filter(id => {
                          const option = visibleConfig.options.find(option => option.id === id);
                          return (visibleConfig.draftSections?.[id] || (option && agentConfigSection(activeAgent.backend, option))) !== "permission";
                        }));
                        if (activeAgent.backend !== selection?.backend && !visibleConfig.isPreview)
                          change({ backend: activeAgent.backend, model: "", effort: "" });
                        return;
                      }
                      change(
                        activeConfigurableAgent
                          ? { backend: activeAgent.backend, model: "", effort: "" }
                          : selections.choose(activeAgent, entry.model),
                      );
                    }}
                  >
                    <span
                      title={
                        entry.summary?.text || entry.description || undefined
                      }
                    >
                      {entry.displayName}
                    </span>
                    {active && <Check size={14} />}
                  </button>
                );
              })}
              {activeConfigurableAgent && visibleConfig && (
                <AgentModelControls
                  config={visibleConfig}
                  showStatus={activeAgent.backend !== "deepseek-harness"}
                  backend={activeAgent.backend}
                  disabled={!activeAvailable}
                  t={t}
                  onError={onConfigError}
                />
              )}
            </section>
          )}
        </div>
      </div>
      {activeAgent?.backend === "deepseek-harness" ? <div className="agent-thinking-region">
        {visibleConfig && (visibleConfig.error || visibleConfig.loading && !visibleConfig.displayCatalog?.config_options.some(option => option.category === "model")) && (
          <AgentConfigStatus config={visibleConfig} empty={false} backgroundSave t={t} />
        )}
        {visibleConfig && <AgentThinkingControls config={visibleConfig} backend={activeAgent.backend}
          disabled={activeAgent.backend !== selection?.backend || !activeAvailable} t={t} onError={onConfigError} />}
        {visibleConfig && !visibleConfig.loading && !(visibleConfig.displayCatalog?.config_options ?? visibleConfig.options)
          .some(option => agentConfigSection(activeAgent.backend, option) === "model" && option.category === "thought_level") &&
          <p>{t("This model has no adjustable reasoning level.")}</p>}
      </div> : selection && supportsAgentConfig(selection.backend) && agentConfig && <AgentThinkingControls config={agentConfig} backend={selection.backend}
        disabled={!agent || !availableAgent(agent) || !!currentBackend && currentBackend !== selection.backend} t={t} onError={onConfigError} />}
      {selection && !supportsAgentConfig(selection.backend) && activeAgent?.backend !== "deepseek-harness" && (levels.length ? (
        <div className="model-effort">
          <ModelEffort label={effortLabel(selection.effort, t)} ariaLabel={t("Reasoning level")}
            names={levels.map(level => effortLabel(level.reasoningEffort, t))} index={levelIndex}
            onChange={index => change({ ...selection, effort: levels[index].reasoningEffort })}
            captions={[t(selection.backend === "claude" ? "Default" : "Less"), t("More")]} />
        </div>
      ) : (
        <p>{t("This model has no adjustable reasoning level.")}</p>
      ))}
    </div>
  );
}
