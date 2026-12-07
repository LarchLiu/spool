import { useCallback, useEffect, useRef, useState } from "react";
import {
  desktopViewedChat,
  isLocalDesktopChat,
  isRemoteDesktopChat,
  subscribeDesktopSessionNotifications,
  subscribeDesktopSessionView,
  takeDesktopSessionNotifications,
  type SessionNotification,
  type SessionNotificationKind,
} from "./runtime";

export type SessionNotifications = Record<string, SessionNotificationKind>;

export function receiveSessionNotifications(
  previous: Record<string, SessionNotification>,
  pending: SessionNotification[],
  user: string,
  viewedChat = "",
): Record<string, SessionNotification> {
  const next = { ...previous };
  for (const notification of pending) {
    if (notification.user !== user) continue;
    if (notification.chat === viewedChat) delete next[notification.chat];
    else {
      const previousTime = next[notification.chat]?.sent_at ?? 0;
      if (notification.sent_at && previousTime > notification.sent_at) continue;
      next[notification.chat] = notification;
    }
  }
  return next;
}

export function useSessionNotifications(
  user: string | undefined,
  chat: string,
) {
  const native = isLocalDesktopChat();
  const activeChat = useRef(chat);
  activeChat.current = chat;
  const [state, setState] = useState<{
    user?: string;
    notifications: Record<string, SessionNotification>;
  }>({ notifications: {} });
  const latest = useRef(state);
  latest.current = state;
  const eventID = useCallback(
    (chat: string) => latest.current.user === user
      ? latest.current.notifications[chat]?.id
      : undefined,
    [user],
  );
  useEffect(() => {
    setState({ user, notifications: {} });
    if (!user || !native) return;
    const receive = () => {
      const pending = takeDesktopSessionNotifications();
      if (!pending.length) return;
      setState((previous) => ({
        user,
        notifications: receiveSessionNotifications(
          previous.user === user ? previous.notifications : {},
          pending,
          user,
          desktopViewedChat(),
        ),
      }));
    };
    const unsubscribe = subscribeDesktopSessionNotifications(receive);
    receive();
    return unsubscribe;
  }, [user, native]);
  const dismiss = useCallback((chat: string) => {
    setState((previous) => {
      if (!(chat in previous.notifications)) return previous;
      const notifications = { ...previous.notifications };
      delete notifications[chat];
      return { ...previous, notifications };
    });
  }, []);
  const receive = useCallback(
    (notification: SessionNotification) => {
      if (!user || isLocalDesktopChat()) return;
      const viewedChat =
        !isRemoteDesktopChat() &&
        document.visibilityState === "visible" && document.hasFocus()
          ? activeChat.current
          : "";
      setState((previous) => ({
        user,
        notifications: receiveSessionNotifications(
          previous.user === user ? previous.notifications : {},
          [notification],
          user,
          viewedChat,
        ),
      }));
    },
    [user],
  );
  useEffect(() => {
    // For a remote desktop, the server filters events from the foreground
    // conversation when they happen. A delivered event may have been queued
    // while its page was parked. Wait for the user to open the conversation.
    if (!user || isRemoteDesktopChat()) return;
    const read = () => {
      if (
        native
          ? desktopViewedChat() === chat
          : document.visibilityState === "visible" && document.hasFocus()
      )
        dismiss(chat);
    };
    read();
    if (native) return subscribeDesktopSessionView(read);
    window.addEventListener("focus", read);
    document.addEventListener("visibilitychange", read);
    return () => {
      window.removeEventListener("focus", read);
      document.removeEventListener("visibilitychange", read);
    };
  }, [user, chat, dismiss, native]);
  const notifications: SessionNotifications = {};
  if (state.user === user) {
    for (const [chat, note] of Object.entries(state.notifications))
      notifications[chat] = note.kind;
  }
  return {
    notifications,
    eventID,
    dismiss,
    receive,
  };
}
