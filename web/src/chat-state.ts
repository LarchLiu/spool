import type {
  Chat,
  ChatMetadata,
  CommandOperation,
  Transcript,
  TranscriptPart,
  Turn,
} from "./types";
import type { AvatarIdentity } from "./avatar";
import { libraryMCPMetadata } from "./chat-library";
import { nativeHistoryMetadata } from "./native-history";
import { supportsAgentConfig, unboundDSHChat } from "./agent-presentation";

export function turnOperator(
  chat: Chat,
  turn: Turn,
  currentUser?: AvatarIdentity | null,
  resolve?: (id: string) => AvatarIdentity,
  input?: readonly TranscriptPart[],
): AvatarIdentity | undefined {
  const id = input?.find((part) => part.role === "user" && part.user_id)?.user_id || turn.user_id || chat.user_id;
  if (!id) return undefined;
  return (
    resolve?.(id) ||
    (currentUser?.id === id ? currentUser : undefined) ||
    (id === "spool-bot"
      ? { id, nickname: "Spool Bot", bot: true }
      : { id, nickname: id })
  );
}

export function canControlChat(chat: Chat | null, userID: string): boolean {
  if (!chat) return true;
  if (chat.project_plugin === "meetings") return false;
  if (chat.can_control !== undefined) return chat.can_control;
  if (chat.local_session) return false;
  if (chat.automation_chat) return !!chat.collaborator_ids?.includes(userID);
  return chat.user_id == null || chat.user_id === userID;
}

export function canEditChat(chat: Chat, userID: string): boolean {
  if (chat.archived || unboundDSHChat(chat)) return false;
  return chat.can_edit ?? canControlChat(chat, userID);
}

export function canStopChat(chat: Chat, userID: string): boolean {
  return chat.can_stop ?? canControlChat(chat, userID);
}

export function canDeleteChat(chat: Chat, userID: string): boolean {
  if (chat.backend === "deepseek-harness") return false;
  // 动态配置 Agent 的删除是 Spool 本地操作，不依赖 Agent 原生 delete 能力。
  if (supportsAgentConfig(chat.backend)) return chat.can_delete === true;
  return chat.can_delete ?? canEditChat(chat, userID);
}

export function chatCapabilities(chat: Chat) {
  return { can_control: chat.can_control, can_edit: chat.can_edit, can_stop: chat.can_stop, can_delete: chat.can_delete };
}

// Command operations are independent of Turns. A terminal public ID is a
// tombstone for late acknowledgements and out-of-order active snapshots.
function commandLifecycle(previous: Chat, next: Pick<Chat, "command_operation" | "command_results">) {
  let results = next.command_results ?? previous.command_results;
  if (next.command_results && previous.command_results) results = next.command_results.map(result => {
    const old = previous.command_results?.find(value => value.id === result.id && value.status !== undefined);
    if (!old) return result;
    if (old.status !== result.status) return old;
    return old.history_status === "confirmed" && result.history_status !== "confirmed"
      ? { ...result, history_status: old.history_status } : result;
  });
  if (next.command_results && results?.every((result, index) => result === next.command_results![index])) results = next.command_results;
  let operation = Object.hasOwn(next, "command_operation") ? next.command_operation : previous.command_operation;
  const terminal = operation && (results?.find(result => result.id === operation!.id && result.status !== undefined) ||
    previous.command_results?.find(result => result.id === operation!.id && result.status !== undefined));
  if (terminal) {
    operation = null;
    if (!results?.some(result => result.id === terminal.id)) results = [...(results || []), terminal];
  } else if (operation && previous.command_operation) {
    const old = previous.command_operation;
    const rank = { preparing: 0, running: 1, cancelling: 2 };
    if (operation.started_at < old.started_at || operation.id === old.id && rank[operation.status] < rank[old.status]) operation = old;
  }
  return {
    ...(results !== undefined && { command_results: results }),
    ...(operation !== undefined && { command_operation: operation }),
  };
}

export function acceptCommandOperation(previous: Chat | null, operation: CommandOperation): Chat | null {
  return previous ? { ...previous, ...commandLifecycle(previous, { command_operation: operation }) } : previous;
}

export function reconcileMetadata(
  previous: Chat | null,
  next: ChatMetadata,
): Chat | null {
  if (previous?.id !== next.id || previous.updated_at > next.updated_at)
    return previous;
  return {
    ...previous,
    title: next.title ?? previous.title,
    updated_at: next.updated_at,
    automation_chat: next.automation_chat ?? false,
    project_plugin: next.project_plugin ?? previous.project_plugin,
    origin_kind: next.origin_kind ?? previous.origin_kind,
    kanban_item_ids: next.kanban_item_ids ?? previous.kanban_item_ids,
    collaborator_ids: next.collaborator_ids ?? [],
    artifacts: next.artifacts ?? [],
    participants: next.participants ?? previous.participants,
    can_control: next.can_control ?? previous.can_control,
    can_edit: next.can_edit ?? previous.can_edit,
    can_stop: next.can_stop ?? previous.can_stop,
    can_delete: next.can_delete ?? previous.can_delete,
    ...(next.archived !== undefined && { archived: next.archived }),
    // 旧服务端缺少这些字段时保留本地快照；显式空值则清除旧设置。
    ...(next.backend !== undefined && { backend: next.backend }),
    ...(next.model !== undefined && { model: next.model }),
    ...(next.reasoning_effort !== undefined && { reasoning_effort: next.reasoning_effort }),
    ...(next.permission_mode !== undefined && { permission_mode: next.permission_mode }),
    ...commandLifecycle(previous, next),
    ...(next.agent_state !== undefined && { agent_state: next.agent_state }),
    ...libraryMCPMetadata(next),
    // Metadata has no replacement body. Keep DSH's rendered history version
    // until a full snapshot can invalidate its loaded pages and transcript.
    ...(previous.backend === "deepseek-harness" && Object.hasOwn(next, "native_history") &&
      nativeHistoryRevisionChanged(previous.native_history, next.native_history)
      ? {} : nativeHistoryMetadata(next)),
  };
}

export function optimisticChat(
  chat: Chat | null,
  projectID: string,
  turn: Turn,
  inputParts: TranscriptPart[] = [],
): Chat {
  const partStart = chat?.transcript.parts.length || 0;
  const nextTurn = {
    ...turn,
    part_start: partStart,
    input_end: partStart + inputParts.length,
    part_end: partStart + inputParts.length,
  };
  return {
    ...(chat || {
      id: turn.id,
      project_id: projectID,
      title: "New chat",
      updated_at: 0,
      transcript: { parts: [] },
    }),
    backend: nextTurn.backend || chat?.backend || "codex",
    model: nextTurn.requested_model,
    reasoning_effort: nextTurn.reasoning_effort,
    permission_mode: nextTurn.permission_mode,
    status: "running",
    transcript: {
      ...(chat?.transcript.source_id && { source_id: chat.transcript.source_id }),
      parts: [...(chat?.transcript.parts || []), ...inputParts],
    },
    turns: [...(chat?.turns || []), nextTurn],
  };
}

export function adoptCreatedChat(pending: Chat, created: Chat): Chat {
  return reconcile(
    { ...pending, id: created.id, updated_at: created.updated_at },
    {
      ...created,
      model: pending.model,
      reasoning_effort: pending.reasoning_effort,
      permission_mode: pending.permission_mode,
    },
  );
}

// A steering message its model has yet to take in is the server's to place:
// it may join the turn elsewhere, or return to the queue. Only the snapshot
// at hand says which are waiting, so they are never transcript to keep.
function settledParts(parts: TranscriptPart[]): TranscriptPart[] {
  return parts.some((part) => part.pending)
    ? parts.filter((part) => !part.pending)
    : parts;
}

function compatiblePartPrefix(previous: TranscriptPart, next: TranscriptPart): boolean {
  return previous.role === next.role && previous.kind === next.kind &&
    previous.name === next.name && previous.model === next.model && previous.id === next.id &&
    (!previous.text_origin || !next.text_origin || previous.text_origin === next.text_origin) &&
    previous.text.startsWith(next.text);
}

function mergeTranscript(previous: Transcript, next: Transcript): Transcript {
  // Metadata-only snapshots are expected while a turn is running. They must
  // not erase the live transcript when a status refresh arrives before the
  // provider's native session has been hydrated.
  const kept = settledParts(previous.parts);
  const incoming = settledParts(next.parts);
  if (kept.length > incoming.length && incoming.every((part, i) => compatiblePartPrefix(kept[i], part))) return previous;
  const parts = next.parts.slice();
  for (let i = 0; i < Math.min(kept.length, parts.length); i++) {
    const oldPart = kept[i];
    const newPart = parts[i];
    if (
      oldPart.role === newPart.role &&
      oldPart.kind === newPart.kind &&
      oldPart.name === newPart.name &&
      oldPart.model === newPart.model &&
      oldPart.id === newPart.id &&
      (!oldPart.text_origin ||
        !newPart.text_origin ||
        oldPart.text_origin === newPart.text_origin) &&
      (oldPart.text.startsWith(newPart.text) || newPart.text.startsWith(oldPart.text))
    ) {
      if (oldPart.phase && !newPart.phase) {
        parts[i] = { ...parts[i], phase: oldPart.phase };
      }
      // Attribution covers only bytes already present in the attributed part.
      // A same-ID snapshot may add text whose origin was not reported.
      if (oldPart.text_origin && !newPart.text_origin && oldPart.text.startsWith(newPart.text)) {
        parts[i] = { ...parts[i], text_origin: oldPart.text_origin };
      }
      if (oldPart.text.length > newPart.text.length) {
        parts[i] = { ...parts[i], text: oldPart.text, cut: oldPart.cut, text_origin: oldPart.text_origin };
      }
    }
  }
  return { ...next, parts };
}

function mergeTurn(previous: Turn | undefined, next: Turn): Turn {
  if (
    previous?.id === next.id &&
    previous.status !== "running" &&
    next.status === "running"
  ) {
    return previous;
  }
  if (
    previous?.id === next.id &&
    previous.part_end > previous.part_start &&
    next.part_end === next.part_start
  ) {
    // A native session can lag the live stream. Keep the live ranges
    // while applying the newer lifecycle status and completion timestamp.
    return {
      ...next,
      part_start: previous.part_start,
      input_end: previous.input_end,
      part_end: previous.part_end,
    };
  }
  return next;
}

// 快照由 JSON 解码而来，键的顺序不重要；可选字段缺失和 undefined 等价。
function sameSnapshotValue(a: unknown, b: unknown): boolean {
  if (a === b) return true;
  if (!a || !b || typeof a !== "object" || typeof b !== "object") return false;
  if (Array.isArray(a)) {
    return Array.isArray(b) && a.length === b.length && a.every((item, i) => sameSnapshotValue(item, b[i]));
  }
  if (Array.isArray(b)) return false;
  const left = a as Record<string, unknown>, right = b as Record<string, unknown>;
  return Object.keys(left).every(key => sameSnapshotValue(left[key], Object.hasOwn(right, key) ? right[key] : undefined)) &&
    Object.keys(right).every(key => Object.hasOwn(left, key) || right[key] === undefined);
}

// REST replies and SSE snapshots can arrive out of order. Never let an older
// response erase a submitted message or put a completed turn back into Working.
export function reconcile(previous: Chat | null, next: Chat): Chat {
  if (previous?.id !== next.id) return next;
  if (previous.updated_at > next.updated_at) return previous;
  const lifecycle = commandLifecycle(previous, next);
  if (lifecycle.command_results !== next.command_results || lifecycle.command_operation !== next.command_operation)
    next = { ...next, ...lifecycle };
  if (!Object.hasOwn(next, "native_history") && Object.hasOwn(previous, "native_history")) next = { ...next, native_history: previous.native_history };
  const sameRevision = previous.updated_at === next.updated_at;
  if (sameRevision && sameSnapshotValue(previous, next)) return previous;
  if (transcriptSourceChanged(previous, next)) return reconcileSourceRenderKeys(previous, next);
  const merged = reconcileTurns(previous, next);
  // 保留补载的历史和较长的流式内容；若归并后没变化，不触发视图更新。
  return sameRevision && sameSnapshotValue(previous, merged) ? previous : merged;
}

function nativeHistoryRevisionChanged(previous: Chat["native_history"], next: Chat["native_history"]): boolean {
  return previous?.source_id !== next?.source_id || previous?.version !== next?.version;
}

function transcriptSourceChanged(previous: Chat, next: Chat): boolean {
  // DSH keeps source identity across native surface replacements. Every history
  // revision is authoritative, so loaded pages belong to that exact version.
  if (previous.backend === "deepseek-harness" && next.backend === "deepseek-harness" &&
    nativeHistoryRevisionChanged(previous.native_history, next.native_history)) return true;
  const from = previous.transcript.source_id;
  const to = next.transcript.source_id;
  return !!from && !!to && from !== to;
}

// 来源变化仍整体采用新正文和分页窗口，只延续已有回合的展示身份。
// 原生历史续聊确认会切到实时来源；不能因此让已经显示的乐观输入再次入场。
function reconcileSourceRenderKeys(previous: Chat, next: Chat): Chat {
  const byID = new Map(previous.turns.map(turn => [turn.id, turn]));
  const pending = previous.turns.at(-1);
  const resuming = previous.backend === next.backend &&
    // 乐观回合保留 source_id，但不声称追加的输入已属于原生正文。
    (previous.transcript.source?.endsWith("-native") || !previous.transcript.source) &&
    next.transcript.source === "acp-spool" &&
    !!previous.native_history?.source_id &&
    previous.native_history.source_id === next.native_history?.source_id;
  const acknowledged = resuming && pending?.id.startsWith("pending-")
    ? next.turns.filter(turn => !turn.id.startsWith("pending-") && !byID.has(turn.id)).at(-1)
    : undefined;
  let changed = false;
  const turns = next.turns.map(turn => {
    const renderKey = byID.get(turn.id)?.render_key ||
      (turn === acknowledged ? pending?.render_key || pending?.id : undefined);
    if (!renderKey || renderKey === turn.id || renderKey === turn.render_key) return turn;
    changed = true;
    return { ...turn, render_key: renderKey };
  });
  return changed ? { ...next, turns } : next;
}

// Live and native normalization can yield different part layouts for the same
// turn. Merge by identity, then rebase every range onto the resulting transcript.
function reconcileTurns(previous: Chat, next: Chat, older = false): Chat {
  const canonicalACP = !older && next.transcript.source === "acp-spool";
  const byID = new Map<string, { turn: Turn; parts: TranscriptPart[] }>();
  const aliases = new Map<string, string>();
  for (const turn of previous.turns) {
    byID.set(turn.id, {
      turn,
      parts: previous.transcript.parts.slice(turn.part_start, turn.part_end),
    });
    if (turn.native_turn_id) aliases.set(turn.native_turn_id, turn.id);
  }
  // A new server turn replaces the optimistic tail below. Keep its React key
  // so acknowledgement does not remount the visible prompt or replay arrival.
  const pending = previous.turns.at(-1);
  const acknowledged =
    !older && pending?.id.startsWith("pending-")
      ? next.turns
          .filter(
            (turn) =>
              !turn.id.startsWith("pending-") &&
              !byID.has(turn.id) &&
              !(turn.native_turn_id && aliases.has(turn.native_turn_id)),
          )
          .at(-1)
      : undefined;
  const renamed = new Map<string, string>();
  let newServerTurn = false;
  for (const turn of next.turns) {
    const oldID = byID.has(turn.id)
      ? turn.id
      : turn.native_turn_id
        ? aliases.get(turn.native_turn_id)
        : undefined;
    const old = oldID ? byID.get(oldID) : undefined;
    if (!old && !turn.id.startsWith("pending-")) newServerTurn = true;
    if (oldID && oldID !== turn.id) {
      byID.delete(oldID);
      renamed.set(oldID, turn.id);
    }
    const incoming = next.transcript.parts.slice(
      turn.part_start,
      turn.part_end,
    );
    const nativeComplete =
      turn.status !== "running" &&
      next.transcript.source?.endsWith("-native") &&
      incoming.length > 0;
    // No message waits on a turn that has ended.
    const before =
      old && turn.status !== "running" ? settledParts(old.parts) : old?.parts;
    const parts =
      before && !nativeComplete && !canonicalACP
        ? mergeTranscript({ parts: before }, { parts: incoming }).parts
        : incoming;
    const inputs =
      old && parts === before
        ? old.turn.input_end - old.turn.part_start
        : turn.input_end - turn.part_start;
    // ACP 是 Spool 的权威快照；Replace 可以缩短正文或清空整段回合。
    const merged = canonicalACP ? turn : mergeTurn(
      old ? { ...old.turn, id: turn.id } : undefined,
      turn,
    );
    const renderKey = old
      ? old.turn.render_key || old.turn.id
      : turn === acknowledged
        ? pending?.render_key || pending?.id
        : undefined;
    byID.set(turn.id, {
      turn: {
        ...merged,
        ...(renderKey && renderKey !== turn.id && { render_key: renderKey }),
        part_start: 0,
        input_end: inputs,
      },
      parts,
    });
  }
  const oldIDs = previous.turns.map((turn) => renamed.get(turn.id) || turn.id);
  const incomingIDs = next.turns.map((turn) => turn.id);
  const incoming = new Set(incomingIDs);
  const missing = oldIDs.filter((id) => !incoming.has(id));
  // File order is authoritative. Converted sessions may have zero or
  // repeated timestamps, and clocks can move backwards between real turns.
  const nativeSnapshot =
    !older &&
    next.transcript.source?.endsWith("-native") &&
    !next.history?.error &&
    !next.history?.has_more;
  const keepMissing = missing.filter((id) => {
    if (older) return true;
    const turn = byID.get(id)!.turn;
    if (id.startsWith("pending-") || turn.status === "running")
      return !newServerTurn;
    return !nativeSnapshot;
  });
  const order = older
    ? [...incomingIDs, ...missing]
    : [
        ...keepMissing.filter(
          (id) =>
            !id.startsWith("pending-") &&
            byID.get(id)!.turn.status !== "running",
        ),
        ...incomingIDs,
        ...keepMissing.filter(
          (id) =>
            id.startsWith("pending-") ||
            byID.get(id)!.turn.status === "running",
        ),
      ];
  const parts: TranscriptPart[] = [];
  const turns = [...new Set(order)].map((id) => {
    const entry = byID.get(id)!;
    const start = parts.length;
    const inputs = Math.min(
      entry.parts.length,
      entry.turn.input_end - entry.turn.part_start,
    );
    for (const part of entry.parts) parts.push(part);
    return {
      ...entry.turn,
      part_start: start,
      input_end: start + inputs,
      part_end: parts.length,
    };
  });
  const sourceID = next.transcript.source_id || previous.transcript.source_id;
  return {
    ...(older ? previous : next),
    history:
      older || turns[0]?.id === next.turns[0]?.id
        ? next.history
        : { ...previous.history, error: next.history?.error },
    turns,
    transcript: {
      ...(older ? previous : next).transcript,
      ...(sourceID && { source_id: sourceID }),
      parts,
    },
    status: supportsAgentConfig(next.backend)
      ? (turns.some(turn => turn.status === "running") ? "running" : (older ? previous : next).status)
      : turns.at(-1)?.status || (older ? previous : next).status,
  };
}

export function prependHistory(previous: Chat, page: Chat): Chat {
  if (previous.id !== page.id || transcriptSourceChanged(previous, page))
    return previous;
  return reconcileTurns(previous, page, true);
}
