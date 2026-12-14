import type { ASRCapability, Agent, Chat, Online, Project } from "./types";
import { chatCapabilities } from "./chat-state";
import type { ProfileSnapshot } from "./user-profiles";
import {
  DirectMessageError,
  directMessageLimit,
  isPeopleGroup,
  type DirectMessage,
  type DirectMessageErrorCode,
  type PeopleChatGroup,
} from "./direct-messages.js";

import type { SidebarSnapshot } from "./sidebar-sync";
import { readADBPairingSnapshot, type ADBPairingInvitation } from "./adb-pairing";
import { isSessionNotification, type SessionNotification } from "./runtime";
import { parseFederationTargets, type FederationTarget } from "./desktop-federation";
export type Navigation = {
  projects: Project[];
  chats: Chat[];
  sidebar?: SidebarSnapshot;
};

export function mergeNavigationChats(
  previous: Chat[],
  incoming: Chat[],
): Chat[] {
  const byID = new Map(previous.map((item) => [item.id, item]));
  // Snapshot membership is authoritative, even if a removed chat has a newer
  // SSE revision. Keep newer metadata only for IDs still authorized/listed.
  return incoming
    .filter((next) => !next.project_plugin && !byID.get(next.id)?.project_plugin)
    .map((next) => {
      const old = byID.get(next.id);
      return old && old.updated_at > next.updated_at
        ? { ...old, ...chatCapabilities(next) }
        : old && !Object.hasOwn(next, "native_history") && Object.hasOwn(old, "native_history") ? { ...next, native_history: old.native_history } : next;
    });
}

export function subscribeWorkspaceEvents(
  handlers: {
    navigation: (value: Navigation) => void;
    agents: (value: Agent[]) => void;
    presence: (value: Online[]) => void;
    profiles: (value: ProfileSnapshot) => void;
    server?: (value: { server_name: string }) => void;
    asr?: (value: ASRCapability) => void;
    adbPairings?: (value: ADBPairingInvitation[]) => void;
    federationTargets?: (value: FederationTarget[]) => void;
    connected: (value: boolean) => void;
    expired: () => void;
    directMessage?: (value: DirectMessage) => void;
    groups?: (value: PeopleChatGroup[]) => void;
    sessionNotification?: (value: SessionNotification) => void;
  },
  transport: {
    open: () => WebSocket;
    csrf: () => string;
    visible: () => boolean;
    checkAuth: (signal: AbortSignal) => Promise<unknown>;
    view?: () => { focused: boolean; chat: string };
    explicitRead?: boolean;
    activity?: () => void;
  },
) {
  const controller = new AbortController();
  let socket: WebSocket | undefined;
  let retry: ReturnType<typeof setTimeout> | undefined;
  let watchdog: ReturnType<typeof setTimeout> | undefined;
  let attempts = 0;
  let ready = false;
  let lastMessage = 0;
  let startedAt = 0;
  let lastReceipt: number | undefined;
  let checkingAuth = false;
  let sequence = 0;
  // Recent reads are idempotent. Keep them across connection attempts both to
  // retry a lost receipt and to suppress replay before the server processes it.
  const reads = new Map<string, string>();
  const pending = new Map<
    string,
    {
      resolve: (message: DirectMessage | PeopleChatGroup) => void;
      reject: (error: DirectMessageError) => void;
      timer: ReturnType<typeof setTimeout>;
    }
  >();
  const rejectPending = () => {
    for (const request of pending.values()) {
      clearTimeout(request.timer);
      request.reject(new DirectMessageError("unknown"));
    }
    pending.clear();
  };

  const clearTimers = () => {
    clearTimeout(retry);
    clearTimeout(watchdog);
    retry = watchdog = undefined;
  };
  const send = (
    type: string,
    fields?: { read_chat: string; read_event: string },
  ) => {
    const current = socket;
    if (current?.readyState !== 1) return;
    try {
      current.send(
        JSON.stringify({
          type,
          visible: transport.visible(),
          ...transport.view?.(),
          ...fields,
        }),
      );
    } catch {
      // A connection can disappear between the readyState check and send.
      // This also runs from React effects, where an escaped exception unmounts
      // the workspace. Enter the ordinary reconnect path instead.
      lost(current);
    }
  };
  const lost = (current?: WebSocket) => {
    if (controller.signal.aborted || (current && socket !== current)) return;
    clearTimers();
    socket = undefined;
    current?.close();
    ready = false;
    rejectPending();
    handlers.connected(false);
    if (!checkingAuth) {
      checkingAuth = true;
      void transport
        .checkAuth(controller.signal)
        .catch(() => {})
        .finally(() => {
          checkingAuth = false;
        });
    }
    const delay = Math.min(30000, 500 * 2 ** Math.min(attempts++, 6));
    retry = setTimeout(connect, delay + Math.random() * delay * 0.2);
  };
  const armWatchdog = (current: WebSocket) => {
    clearTimeout(watchdog);
    watchdog = setTimeout(() => lost(current), 45000);
  };
  function connect() {
    if (controller.signal.aborted) return;
    clearTimers();
    let current: WebSocket;
    try {
      current = transport.open();
    } catch {
      lost();
      return;
    }
    socket = current;
    startedAt = Date.now();
    lastReceipt = undefined;
    armWatchdog(current);
    current.onopen = () => {
      if (socket !== current || controller.signal.aborted) return;
      try {
        current.send(
          JSON.stringify({
            type: "hello",
            csrf: transport.csrf(),
            explicit_read: transport.explicitRead || undefined,
            visible: transport.visible(),
            ...transport.view?.(),
          }),
        );
      } catch {
        lost(current);
      }
    };
    current.onmessage = (event) => {
      if (socket !== current || controller.signal.aborted) return;
      let message: { type: string; data: unknown };
      try {
        message = JSON.parse(event.data);
        if (!message || typeof message.type !== "string")
          throw new Error("invalid workspace event");
      } catch {
        lost(current);
        return;
      }
      lastMessage = Date.now();
      armWatchdog(current);
      switch (message.type) {
        case "server":
          handlers.server?.(message.data as { server_name: string });
          break;
        case "asr":
          handlers.asr?.(message.data as ASRCapability);
          break;
        case "adb_pairings":
          if (Array.isArray(message.data))
            handlers.adbPairings?.(readADBPairingSnapshot(message.data));
          break;
        case "federation_targets": {
          if (!handlers.federationTargets) break;
          const targets = parseFederationTargets(message.data);
          if (targets) handlers.federationTargets(targets);
          break;
        }
        case "navigation":
          handlers.navigation(message.data as Navigation);
          break;
        case "session_notification":
          if (
            isSessionNotification(message.data) &&
            (!message.data.id || !reads.has(message.data.id))
          )
            handlers.sessionNotification?.(message.data);
          break;
        case "agents":
          handlers.agents(message.data as Agent[]);
          break;
        case "presence":
          handlers.presence(message.data as Online[]);
          break;
        case "profiles":
          handlers.profiles(message.data as ProfileSnapshot);
          break;
        case "direct_message":
        case "group_message": {
          const value = message.data as DirectMessage;
          const request = pending.get(value.request_id);
          if (request) {
            clearTimeout(request.timer);
            pending.delete(value.request_id);
            request.resolve(value);
          }
          handlers.directMessage?.(value);
          break;
        }
        case "direct_message_error": {
          const value = message.data as {
            request_id: string;
            code: DirectMessageErrorCode;
          };
          const request = pending.get(value.request_id);
          if (request) {
            clearTimeout(request.timer);
            pending.delete(value.request_id);
            request.reject(new DirectMessageError(value.code));
          }
          break;
        }
        case "chat_groups":
          handlers.groups?.(message.data as PeopleChatGroup[]);
          break;
        case "group_result": {
          const value = message.data as {
            request_id: string;
            group: PeopleChatGroup;
          };
          const request = pending.get(value.request_id);
          if (request) {
            clearTimeout(request.timer);
            pending.delete(value.request_id);
            request.resolve(value.group);
          }
          break;
        }
        case "ping":
          send("pong");
          break;
        case "ready":
          ready = true;
          attempts = 0;
          for (const [id, chat] of reads)
            send("view", { read_chat: chat, read_event: id });
          if (socket === current) handlers.connected(true);
          break;
      }
      if (socket === current && ready &&
          (lastReceipt === undefined || Date.now() - lastReceipt >= 15000)) {
        lastReceipt = Date.now();
        transport.activity?.();
      }
    };
    current.onerror = () => lost(current);
    current.onclose = (event) => {
      if (socket !== current || controller.signal.aborted) return;
      if (event.code === 1008) {
        close();
        handlers.expired();
      } else lost(current);
    };
  }
  function close() {
    controller.abort();
    clearTimers();
    ready = false;
    reads.clear();
    rejectPending();
    const current = socket;
    socket = undefined;
    current?.close();
  }
  connect();
  const request = <T extends DirectMessage | PeopleChatGroup>(
    type: string,
    fields: object,
  ): Promise<T> => {
    if (!ready || socket?.readyState !== 1 || controller.signal.aborted)
      return Promise.reject(new DirectMessageError("unavailable"));
    const bytes = new Uint8Array(16);
    crypto.getRandomValues(bytes);
    const requestID =
      Array.from(bytes, (value) => value.toString(16).padStart(2, "0")).join(
        "",
      ) +
      "-" +
      sequence++;
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        pending.delete(requestID);
        reject(new DirectMessageError("unknown"));
      }, 10000);
      pending.set(requestID, {
        resolve: (value) => resolve(value as T),
        reject,
        timer,
      });
      try {
        socket!.send(
          JSON.stringify({
            type,
            request_id: requestID,
            ...fields,
            visible: transport.visible(),
            ...transport.view?.(),
          }),
        );
      } catch {
        lost(socket);
      }
    });
  };
  return {
    close,
    sendMessage: (to: string, text: string): Promise<DirectMessage> => {
      if (!ready || socket?.readyState !== 1 || controller.signal.aborted)
        return Promise.reject(new DirectMessageError("unavailable"));
      if (!text.trim() || [...text].length > directMessageLimit)
        return Promise.reject(new DirectMessageError("invalid_message"));
      // Messages are never automatically replayed after reconnecting.
      return request<DirectMessage>(
        isPeopleGroup(to) ? "group_message" : "direct_message",
        { to, text },
      );
    },
    createGroup: (name: string, members: string[]) =>
      request<PeopleChatGroup>("group_create", { name, members }),
    inviteGroup: (to: string, members: string[]) =>
      request<PeopleChatGroup>("group_invite", { to, members }),
    visibility: () => send("visibility"),
    view: () => send("view"),
    readChat: (chat: string, id: string) => {
      if (controller.signal.aborted) return;
      reads.set(id, chat);
      if (reads.size > 128) reads.delete(reads.keys().next().value!);
      if (ready) send("view", { read_chat: chat, read_event: id });
    },
    resume: () => {
      if (controller.signal.aborted) return;
      if (ready && Date.now() - lastMessage < 45000) send("refresh");
      else {
        // Native supervision, focus and visibility callbacks can overlap. Keep
        // the existing handshake until its own watchdog expires.
        if (!ready && socket && Date.now() - startedAt < 45000) return;
        const current = socket;
        socket = undefined;
        current?.close();
        ready = false;
        rejectPending();
        handlers.connected(false);
        connect();
      }
    },
  };
}
