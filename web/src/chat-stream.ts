import type { Backend, Chat, ChatMetadata, Turn } from "./types";
import { reconcile } from "./chat-state";
import { nativeHistoryMetadata } from "./native-history";

export type ChatTurnEvent = {
  turn: Turn;
  turns?: Turn[];
  history?: Chat["history"];
  transcript: Chat["transcript"];
  status: string;
  title: string;
  updated_at: number;
  backend: Backend;
  agent_state?: Chat["agent_state"];
  native_history?: Chat["native_history"];
  model?: string;
  reasoning_effort?: string;
  permission_mode?: string;
  queued_messages?: Chat["queued_messages"];
  command_results?: Chat["command_results"];
};

// The body and native-history revision are one projection. Merge them together
// so a replaced surface also discards loaded pages from the preceding revision.
export function reconcileChatTurn(previous: Chat, event: ChatTurnEvent): Chat {
  const turns = (event.turns || previous.turns.filter(turn => !turn.id.startsWith("pending-"))).slice();
  const index = turns.findIndex(turn => turn.id === event.turn.id);
  if (index < 0) turns.push(event.turn);
  else turns[index] = event.turn;
  return reconcile(previous, {
    ...previous,
    title: event.title,
    backend: event.backend,
    ...(event.agent_state !== undefined && { agent_state: event.agent_state }),
    ...nativeHistoryMetadata(event),
    model: event.model,
    reasoning_effort: event.reasoning_effort,
    permission_mode: event.permission_mode,
    status: event.status,
    transcript: event.transcript,
    history: event.history,
    updated_at: event.updated_at,
    queued_messages: event.queued_messages ?? previous.queued_messages,
    command_results: event.command_results ?? previous.command_results,
    turns,
  });
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === "object" && !Array.isArray(value);
}

function isChatSnapshot(value: unknown, id: string): value is Chat {
  if (!isRecord(value) || value.id !== id || !Number.isFinite(value.updated_at) ||
      typeof value.title !== "string" || typeof value.project_id !== "string" ||
      typeof value.status !== "string" || !Array.isArray(value.turns) ||
      !isRecord(value.transcript) || !Array.isArray(value.transcript.parts)) return false;
  const { parts } = value.transcript;
  return parts.every(part => isRecord(part) && typeof part.text === "string" &&
    typeof part.role === "string" && typeof part.kind === "string") &&
    value.turns.every(turn => isRecord(turn) && typeof turn.id === "string" &&
      typeof turn.status === "string" && typeof turn.part_start === "number" &&
      typeof turn.input_end === "number" && typeof turn.part_end === "number" &&
      [turn.part_start, turn.input_end, turn.part_end].every(Number.isSafeInteger) &&
      turn.part_start >= 0 && turn.part_start <= turn.input_end &&
      turn.input_end <= turn.part_end && turn.part_end <= parts.length);
}

export function watchChatSnapshots(
  chatID: string,
  receive: (chat: Chat) => void,
  request: (signal: AbortSignal) => Promise<unknown>,
): () => void {
  const requests = new Map<AbortController, ReturnType<typeof setTimeout>>();
  let stopped = false;
  let sequence = 0, accepted = 0, revision = -Infinity;
  async function poll() {
    // 允许后一轮绕过单个卡住的请求，但不能占满连接池。
    if (stopped || requests.size >= 2) return;
    const controller = new AbortController(), started = ++sequence;
    const expiry = setTimeout(() => {
      requests.delete(controller);
      controller.abort();
    }, 4_000);
    requests.set(controller, expiry);
    try {
      const snapshot = await request(controller.signal);
      if (controller.signal.aborted || !isChatSnapshot(snapshot, chatID)) return;
      // 同版本也可能包含审批或进度；仅丢弃已经被更新请求超越的结果。
      if (snapshot.updated_at < revision || (snapshot.updated_at === revision && started < accepted)) return;
      revision = snapshot.updated_at;
      accepted = started;
      receive(snapshot);
    } catch {
      // SSE 仍是主通道，瞬时轮询失败由后续请求恢复。
    } finally {
      clearTimeout(expiry);
      requests.delete(controller);
    }
  }
  void poll();
  const timer = setInterval(poll, 1_000);
  return () => {
    stopped = true;
    clearInterval(timer);
    for (const [controller, expiry] of requests) {
      clearTimeout(expiry);
      controller.abort();
    }
    requests.clear();
  };
}

export function subscribeChatEvents(
  chatID: string,
  handlers: {
    snapshot: (chat: Chat) => void;
    metadata: (metadata: ChatMetadata) => void;
    turn: (turn: ChatTurnEvent) => void;
    connected: (connected: boolean) => void;
    error: (error: unknown) => void;
  },
  transport: {
    open: (path: string) => EventSource;
    snapshot: (signal: AbortSignal) => Promise<Chat>;
    checkAuth: (signal: AbortSignal) => Promise<unknown>;
  },
): () => void {
  const source = transport.open("/api/chats/" + chatID + "/events?tool_details=lazy&agent_profiles=1&dsh_native=1");
  const controller = new AbortController();
  let initialized = false;
  let fallback: AbortController | undefined;
  const listen = <T>(name: string, receive: (value: T) => void, valid?: (value: T) => boolean) => {
    source.addEventListener(name, (event) => {
      if (controller.signal.aborted) return;
      let value: T;
      try {
        value = JSON.parse((event as MessageEvent).data) as T;
      } catch (error) {
        // Do not mark an invalid frame healthy or let a parse exception escape
        // the event callback. EventSource can continue with the next snapshot.
        handlers.connected(false);
        handlers.error(error);
        return;
      }
      if (valid && !valid(value)) {
        handlers.connected(false);
        handlers.error(new Error("Invalid chat snapshot"));
        return;
      }
      handlers.connected(true);
      receive(value);
    });
  };
  listen<Chat>("snapshot", (chat) => {
    initialized = true;
    fallback?.abort();
    handlers.snapshot(chat);
  }, (chat) => isChatSnapshot(chat, chatID));
  listen<ChatMetadata>("metadata", handlers.metadata);
  listen<ChatTurnEvent>("turn", handlers.turn);
  source.onerror = () => {
    if (controller.signal.aborted) return;
    handlers.connected(false);
    if (initialized) {
      void transport.checkAuth(controller.signal).catch(() => {});
      return;
    }
    if (fallback) return;
    // EventSource hides HTTP errors. Fetch only on failed initialization, so
    // missing/inaccessible chats and expired logins still surface normally.
    const request = new AbortController();
    fallback = request;
    void transport
      .snapshot(request.signal)
      .then((chat) => {
        if (request.signal.aborted || controller.signal.aborted || initialized)
          return;
        if (!isChatSnapshot(chat, chatID)) {
          handlers.connected(false);
          throw new Error("Invalid chat snapshot");
        }
        initialized = true;
        handlers.snapshot(chat);
      })
      .catch((error) => {
        if (!request.signal.aborted && !controller.signal.aborted)
          handlers.error(error);
      })
      .finally(() => {
        if (fallback === request) fallback = undefined;
      });
  };
  return () => {
    controller.abort();
    fallback?.abort();
    source.close();
  };
}
