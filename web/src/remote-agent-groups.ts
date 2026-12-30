import type { ApprovalRequest } from "./types";
import type { RemoteCall } from "./remote-agents";

export type RemoteAttention = {
  server?: string;
  attention_id: string;
  task_id: string;
  turn_id: string;
  question: string;
  recipient: string;
  options?: string[];
  state: "awaiting_answer" | "awaiting_worker" | "processed" | "returned" | "expired";
  answer?: { revision: number; text: string; by?: string };
};

export type RemoteApprovalRequest = ApprovalRequest & {
  review_state?: "parent" | "human";
  review_reason?: string;
};
export type RemoteCallGroup = {
  key: string;
  title: string;
  // 有完整元数据时按账本轮次排序，否则按最近任务更新排序；保留所有回执。
  calls: RemoteCall[];
  totalRounds?: number;
  metadataComplete: boolean;
  historyTruncated: boolean;
};
export const remoteConversationKey = (call: RemoteCall) =>
  JSON.stringify([
    call.server,
    call.task.conversation_id || null,
    call.task.conversation_id ? null : call.task.task_id,
  ]);

export function remoteCallTitle(value: string) {
  const line = value.trim().split(/[\r\n]/)[0];
  const first = (line.match(/^.*?(?:[.!?](?=\s|$)|[。！？])/u)?.[0] ?? line)
    .replace(/\s+/g, " ")
    .trim();
  const characters = Array.from(first);
  return characters.length > 80
    ? characters.slice(0, 79).join("") + "…"
    : first;
}

export function hasRemoteRoundMetadata(call: RemoteCall) {
  return (
    Number.isSafeInteger(call.round_number) &&
    call.round_number! > 0 &&
    Number.isSafeInteger(call.total_rounds) &&
    call.total_rounds! >= call.round_number!
  );
}

// 优先使用宿主完整账本的标题与轮次；旧宿主和导入快照明确回退为可见窗口。
export function groupRemoteCalls(calls: RemoteCall[]): RemoteCallGroup[] {
  const groups = new Map<string, RemoteCallGroup>();
  for (const call of calls) {
    const key = remoteConversationKey(call);
    let group = groups.get(key);
    if (!group) {
      group = {
        key,
        title: "",
        calls: [],
        metadataComplete: false,
        historyTruncated: false,
      };
      groups.set(key, group);
    }
    group.calls.push(call);
  }
  for (const group of groups.values()) {
    group.metadataComplete = group.calls.every(hasRemoteRoundMetadata);
    group.calls.sort((a, b) =>
      group.metadataComplete
        ? b.round_number! - a.round_number!
        : (b.task.updated_at ?? 0) - (a.task.updated_at ?? 0),
    );
    if (group.metadataComplete) {
      group.totalRounds = Math.max(
        ...group.calls.map((call) => call.total_rounds!),
      );
    }
    group.historyTruncated =
      group.calls.some((call) => call.history_truncated) ||
      (group.totalRounds !== undefined &&
        group.totalRounds > group.calls.length);
    const metadata = group.calls.find(
      (call) => hasRemoteRoundMetadata(call) && call.group_title !== undefined,
    );
    const oldestFirst = [...group.calls].reverse();
    const title = oldestFirst.find((call) => call.title?.trim())?.title;
    const message = oldestFirst.find((call) => call.message?.trim())?.message;
    group.title = remoteCallTitle(
      metadata?.group_title ?? (title || message || ""),
    );
  }
  return [...groups.values()];
}

export const remoteAttentionSupported = (call: RemoteCall) =>
  call.server === "local" || call.task.attention_bridge === true;

export function remoteGroupPendingAttentionCount(group: RemoteCallGroup) {
  return group.calls.reduce(
    (count, call) =>
      count +
      (call.history_only || !remoteAttentionSupported(call)
        ? 0
        : (call.attentions ?? []).filter(
            (attention) =>
              (attention.server === undefined || attention.server === call.server) &&
              attention.task_id === call.task.task_id &&
              attention.turn_id === call.task.turn_id &&
              (attention.state === "awaiting_answer" ||
                attention.state === "awaiting_worker"),
          ).length),
    0,
  );
}

export const remoteCallDisplayStatus = (call: RemoteCall) =>
  call.execution_issue || call.task.status;

export const remoteStatusOrder = [
  "cleanup_unconfirmed",
  "unreachable",
  "awaiting_approval",
  "running",
  "failed",
  "stopped",
  "interrupted",
  "completed",
] as const;
export function remoteGroupStatuses(groups: RemoteCallGroup[]) {
  const counts = new Map<string, number>();
  for (const group of groups) {
    const status = remoteCallDisplayStatus(group.calls[0]);
    const known = remoteStatusOrder.includes(
      status as (typeof remoteStatusOrder)[number],
    )
      ? status
      : "interrupted";
    counts.set(known, (counts.get(known) ?? 0) + 1);
  }
  return remoteStatusOrder.flatMap((status) =>
    counts.has(status) ? [{ status, count: counts.get(status)! }] : [],
  );
}

export function canTakeOverRemoteReview(request: RemoteApprovalRequest) {
  // Match the existing human form: unavailable blocks affirmative decisions;
  // an explicit decision catalog must actually offer an affirmative option.
  return (
    request.review_state === "parent" &&
    !request.unavailable &&
    (!request.decisions ||
      request.decisions.some(
        (choice) => choice.kind === "approve" || choice.kind === "submit",
      ))
  );
}
