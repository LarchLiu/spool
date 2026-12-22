import { agentConfigCategory } from "./agent-config";
import { effortLabel } from "./i18n";
import { agentName, supportsAgentConfig } from "./agent-presentation";
import type { Translator } from "./i18n";
import { turnWorkLabel } from "./turn-presentation.js";
import type { AgentConfigOption, Turn } from "./types";
import { secondClock, useClockLabel } from "./ui-clock.js";

function turnConfigChoiceName(
  backend: string | undefined,
  options: readonly AgentConfigOption[] | undefined,
  category: "model" | "thought_level",
  value: string,
): string {
  if (!backend || !value || !options?.length || !supportsAgentConfig(backend)) return "";
  for (const option of options) {
    if (agentConfigCategory(backend, option) !== category || option.type !== "select") continue;
    const choice = option.options?.find(item => item.value === value);
    if (choice?.name) return choice.name;
  }
  return "";
}

function TurnWorkDuration({ turn, t, answered }: { turn: Turn; t: Translator; answered: boolean }) {
  const label = useClockLabel(secondClock, now => turnWorkLabel(turn, t, now, answered),
    turn.status === "running" && !turn.compacting);
  return <span>{label}</span>;
}

export function TurnWorkSummary({ turn, configOptions, t, answered }: {
  turn: Turn; configOptions?: readonly AgentConfigOption[]; t: Translator; answered: boolean;
}) {
  const modelLabel = turn.model
    ? turnConfigChoiceName(turn.backend, configOptions, "model", turn.model) || turn.model
    : "";
  const effort = turn.reasoning_effort ? (() => {
    const translated = effortLabel(turn.reasoning_effort, t);
    if (translated !== turn.reasoning_effort) return translated;
    return turnConfigChoiceName(turn.backend, configOptions, "thought_level", turn.reasoning_effort) || translated;
  })() : "";
  const metadata = [
    turn.backend ? agentName(turn.backend) : "",
    modelLabel,
    effort,
  ].filter(Boolean);
  return (
    <>
      <TurnWorkDuration turn={turn} t={t} answered={answered} />
      {!!metadata.length && <span className="work-metadata"> · {metadata.join(" · ")}</span>}
    </>
  );
}
