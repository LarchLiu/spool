import { effortLabel } from "./i18n";
import { agentName } from "./agent-presentation";
import type { Translator } from "./i18n";
import { turnWorkLabel } from "./turn-presentation.js";
import type { Turn } from "./types";
import { secondClock, useClockLabel } from "./ui-clock.js";

function TurnWorkDuration({ turn, t, answered }: { turn: Turn; t: Translator; answered: boolean }) {
  const label = useClockLabel(secondClock, now => turnWorkLabel(turn, t, now, answered),
    turn.status === "running" && !turn.compacting);
  return <span>{label}</span>;
}

export function TurnWorkSummary({ turn, t, answered }: { turn: Turn; t: Translator; answered: boolean }) {
  const metadata = [
    turn.backend ? agentName(turn.backend) : "",
    turn.model,
    turn.reasoning_effort ? effortLabel(turn.reasoning_effort, t) : "",
  ].filter(Boolean);
  return (
    <>
      <TurnWorkDuration turn={turn} t={t} answered={answered} />
      {!!metadata.length && <span className="work-metadata"> · {metadata.join(" · ")}</span>}
    </>
  );
}
