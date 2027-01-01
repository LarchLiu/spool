import type { TranscriptPart, Turn } from "./types";
import type { Translator } from "./i18n";
export { turnExchanges, exchangeFiles } from "./turn-exchanges.js";

// A host-created recovery turn is not a new message from its real authorizer.
export function workRecoverySource(turn: Turn & { actor_kind?: string }, t: Translator) {
  return turn.actor_kind === "work_recovery" ? t("work.autoRecovery.actor") : undefined;
}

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

export function turnPresentation(parts: TranscriptPart[], running: boolean, liveModelAnswer = false) {
  const isAnswerText = (part: TranscriptPart) =>
    part.role === "assistant" && part.kind === "text";
  const isText = (part: TranscriptPart) => isAnswerText(part) && !!part.text.trim();
  const isActivity = (part: TranscriptPart) =>
    part.role !== "user" &&
    ["tool_use", "tool_result", "thinking", "continuation", "work_acceptance", "work_progress"].includes(part.kind);
  let lastUser = -1;
  parts.forEach((part, index) => { if (part.role === "user" || part.role === "system" && part.kind === "continuation") lastUser = index; });
  let final = parts.filter((part, index) => index > lastUser && isAnswerText(part) && part.phase === "final_answer");
  if (final.length) {
    // 有些 provider 逐片段补 phase；同一消息尚未标注的文本仍属于同一解析输入。
    const messageIDs = new Set(final.map(part => part.id).filter(Boolean));
    final = parts.filter((part, index) => index > lastUser && isAnswerText(part) &&
      (part.phase === "final_answer" || !part.phase && !!part.id && messageIDs.has(part.id)));
  }
  // 流式正文不等于最终回复；只有显式最终回复才能提前收起工具过程。
  const hasFinalAnswer = final.some(isText);
  if (!final.length && (!running || liveModelAnswer)) {
    // 没有 phase 的模型正文也在固定答案位置流式展示，完成时不迁移组件。
    // 工具之前的进度和显式 commentary 不能成为可执行答案。
    let lastActivity = lastUser;
    parts.forEach((part, index) => {
      // 宿主在结束后追加的交回事项不截断提供方未标 phase 的最终答复。
      if (isActivity(part) && part.kind !== "work_acceptance" && part.kind !== "work_progress" && part.tool?.kind !== "task") lastActivity = Math.max(lastActivity, index);
    });
    final = parts.filter(
      (part, index) => index > lastActivity && isAnswerText(part) && !part.phase &&
        (!running || part.text_origin === "model"),
    );
  }
  // 空白片段仍须参加拼接（可能是跨片段围栏的换行），但纯空白不是答案。
  if (!final.some(isText)) final = [];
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
    final.length > 0 && final.every((part) => part.text_origin === "model" && !part.cut);
  return { process, answer, answerParts: final, expanded: running && !hasFinalAnswer, allModelAnswer };
}
