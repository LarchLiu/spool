import { X } from "lucide-react";
import type { CommandResult } from "./types";

export function CommandNotice({
  text,
  dismiss,
}: {
  text: string;
  dismiss?: { label: string; onClick: () => void };
}) {
  return (
    <div className="goal-command-notice" role="status">
      <pre>{text}</pre>
      {dismiss && (
        <button type="button" className="icon" onClick={dismiss.onClick} aria-label={dismiss.label}>
          <X size={15} />
        </button>
      )}
    </div>
  );
}

// 快照是完整结果列表，服务重启后的空数组也应清空通知。
// 控制结果是聊天通知，不能伪造历史片段或模型回合。
export function CommandResults({ results }: { results?: readonly CommandResult[] }) {
  if (!results?.length) return null;
  return (
    <div className="chat-command-results">
      {[...results].reverse().map((result) => (
        <CommandNotice key={result.id} text={`${result.command}\n${result.message}`} />
      ))}
    </div>
  );
}
