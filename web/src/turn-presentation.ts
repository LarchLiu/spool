import type { TranscriptPart, Turn } from "./types";
import type { Translator } from "./i18n";
export { turnExchanges, exchangeFiles } from "./turn-exchanges.js";

export function turnWorkLabel(turn: Turn, t: Translator, now: number, _answered = false) {
  const running = turn.status === "running";
  if (running && turn.compacting) return t("Compacting context…");
  if (!running && turn.status === "stopped") return t("Stopped");
  if (!running && (!turn.started_at || !turn.finished_at)) return t("Completed");
  const seconds = Math.max(0, Math.round(((running ? now : turn.finished_at!) - turn.started_at) / 1000));
  // 阶段性答复不代表回合结束，工作文案与九格指示都跟随服务端状态。
  const working = running;
  return seconds < 60
    ? t(working ? "Working for {seconds}s" : "Worked for {seconds}s", { seconds })
    : t(working ? "Working for {minutes}m {seconds}s" : "Worked for {minutes}m {seconds}s", {
        minutes: Math.floor(seconds / 60), seconds: seconds % 60,
      });
}

export function turnPresentation(parts: TranscriptPart[], running: boolean) {
  const isText = (part: TranscriptPart) =>
    part.role === "assistant" && part.kind === "text" && !!part.text.trim();
  const isActivity = (part: TranscriptPart) =>
    part.role !== "user" &&
    ["tool_use", "tool_result", "thinking", "continuation"].includes(part.kind);
  let lastUser = -1;
  parts.forEach((part, index) => { if (part.role === "user" || part.role === "system" && part.kind === "continuation") lastUser = index; });
  let final = parts.filter((part, index) => index > lastUser && isText(part) && part.phase === "final_answer");
  if (!final.length && !running) {
    // Older Claude/Codex sessions may lack phases: only text after the last
    // tool/thought can be the completed answer, never earlier progress messages.
    let lastActivity = lastUser;
    parts.forEach((part, index) => {
      if (isActivity(part) && part.tool?.kind !== "task") lastActivity = Math.max(lastActivity, index);
    });
    final = parts.filter(
      (part, index) => index > lastActivity && isText(part) && !part.phase,
    );
  }
  const answers = new Set(final);
  const process = parts.filter(
    (part) => part.role === "user" || isActivity(part) || (isText(part) && !answers.has(part)),
  );
  let answer = "";
  let previous: TranscriptPart | undefined;
  for (const part of final) {
    const sameMessage = part.id && part.id === previous?.id;
    answer += (answer && !sameMessage ? "\n\n" : "") + part.text;
    previous = part;
  }
  const allModelAnswer =
    final.length > 0 && final.every((part) => part.text_origin === "model");
  return { process, answer, expanded: running && !final.length, allModelAnswer };
}
