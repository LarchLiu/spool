import type { Agent, Backend, Chat, Model } from "./types";
import { nativeAgent, supportsAgentConfig } from "./agent-presentation";

// Existing chats only convert between the two CLI native connectors.
export function compatibleChatBackend(current: Backend | undefined, next: Backend) {
  return !current || current === next || nativeAgent(current) && nativeAgent(next);
}

export type ModelSelection = {
  backend: Backend;
  model: string;
  effort: string;
};

export class ModelSelectionMemory {
  private efforts = new Map<Backend, Map<string, string>>();

  remember(selection: ModelSelection) {
    let models = this.efforts.get(selection.backend);
    if (!models) {
      models = new Map();
      this.efforts.set(selection.backend, models);
    }
    models.set(selection.model, selection.effort);
  }

  choose(agent: Pick<Agent, "backend" | "catalog">, model: string): ModelSelection {
    if (supportsAgentConfig(agent.backend)) return { backend: agent.backend, model: "", effort: "" };
    const selected = chooseModel(agent, model);
    const effort = this.efforts.get(agent.backend)?.get(model);
    const entry = agent.catalog.models?.find((item) => item.model === model);
    if (
      effort !== undefined &&
      effortChoices(agent.backend, entry).some(
        (level) => level.reasoningEffort === effort,
      )
    ) {
      selected.effort = effort;
    }
    return selected;
  }
}

export function chooseModel(agent: Pick<Agent, "backend" | "catalog">, model: string): ModelSelection {
  if (supportsAgentConfig(agent.backend)) return { backend: agent.backend, model: "", effort: "" };
  const entry = agent.catalog.models?.find((item) => item.model === model);
  const effort =
    (model && model === agent.catalog.defaultModel ? agent.catalog.defaultEffort : "") ||
    entry?.defaultReasoningEffort ||
    "";
  return {
    backend: agent.backend,
    model,
    effort:
      agent.backend === "claude" &&
      !entry?.supportedReasoningEfforts?.some(
        (level) => level.reasoningEffort === effort,
      )
        ? ""
        : effort,
  };
}

export function effortChoices(backend: Backend, model?: Model) {
  if (supportsAgentConfig(backend)) return [];
  const levels = model?.supportedReasoningEfforts || [];
  // Claude does not advertise a default level; leave that choice to the CLI.
  return backend === "claude" && levels.length
    ? [{ reasoningEffort: "", description: "" }, ...levels]
    : levels;
}

export function chatSelection(agents: Agent[], chat: Chat): ModelSelection {
  if (supportsAgentConfig(chat.backend)) return { backend: chat.backend, model: "", effort: "" };
  const agent = agents.find((item) => item.backend === chat.backend);
  if (!agent)
    return {
      backend: chat.backend,
      model: chat.model || "",
      effort: chat.reasoning_effort || "",
    };
  const selected = chooseModel(
    agent,
    chat.model ?? (
      agent.catalog.defaultModel ||
      agent.catalog.models?.[0]?.model ||
      ""
    ),
  );
  selected.effort = chat.reasoning_effort ?? selected.effort;
  return selected;
}

// 仅同步已接受快照中真正变化的设置，不覆盖尚未提交的模型或代理选择。
export function reconcileChatSelection(
  agents: Agent[],
  previous: Chat | null,
  next: Chat | null,
  composer: ModelSelection,
): ModelSelection {
  if (!next || next.turns.at(-1)?.id.startsWith("pending-")) return composer;
  if (previous?.id !== next.id) return chatSelection(agents, next);
  if (previous.updated_at > next.updated_at) return composer;
  // 仍跟随旧权威代理时采用远端切换；本地已主动切换代理时保留未提交选择。
  if (previous.backend !== next.backend)
    return composer.backend === previous.backend ? chatSelection(agents, next) : composer;
  if (next.backend !== composer.backend) return composer;
  const modelChanged = previous.model !== next.model;
  const effortChanged = previous.reasoning_effort !== next.reasoning_effort;
  if (!modelChanged && !effortChanged) return composer;
  const selected = chatSelection(agents, next);
  return {
    backend: composer.backend,
    model: modelChanged ? selected.model : composer.model,
    effort: effortChanged ? selected.effort : composer.effort,
  };
}
