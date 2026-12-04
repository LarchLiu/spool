import { useCallback, useEffect, useState } from "react";
import { isDesktopChat } from "./runtime";
import type { LocalMeetingSnapshot } from "./meetings-model";

type MeetingAction =
  "start" | "pause" | "resume" | "stop" | "retry" | "discard";
type MeetingReply = {
  id: string;
  snapshot: LocalMeetingSnapshot;
  error?: string;
};
const replyEvent = "spool:meeting-reply";
const unavailable: LocalMeetingSnapshot = { supported: false };
let statusRequest: Promise<LocalMeetingSnapshot> | undefined;
let controlling = false;

// HTTP workspace pages deliberately have no access to bound Go methods.
// Desktop intercepts this one navigation and replies to the source page.
function requestMeeting(
  action: MeetingAction | "status",
  project: string,
  account: string,
  title?: string,
  signal?: AbortSignal,
  localID?: string,
) {
  return new Promise<LocalMeetingSnapshot>((resolve, reject) => {
    signal?.throwIfAborted();
    const id = crypto.randomUUID();
    function cleanup() {
      clearTimeout(timeout);
      window.removeEventListener(replyEvent, receive);
      signal?.removeEventListener("abort", abort);
    }
    function abort() {
      cleanup();
      reject(signal?.reason);
    }
    function receive(event: Event) {
      const reply = (event as CustomEvent<MeetingReply>).detail;
      if (reply?.id !== id) return;
      cleanup();
      if (!reply.error) resolve(reply.snapshot);
      else if (action === "status") resolve(unavailable);
      else reject(new Error(reply.error));
    }
    // 宿主给启动和恢复预留 90 秒，页面再多等片刻，以便收到超时响应。
    const timeoutMS =
      action === "status"
        ? 2_000
        : action === "start" || action === "resume"
          ? 95_000
          : 22_000;
    const timeout = setTimeout(() => {
      cleanup();
      reject(new Error("Desktop meeting recorder did not respond"));
    }, timeoutMS);
    window.addEventListener(replyEvent, receive);
    signal?.addEventListener("abort", abort, { once: true });
    const query = new URLSearchParams({ id, action, project, account });
    if (title) query.set("title", title);
    if (localID) query.set("local_id", localID);
    try {
      location.assign("/__desktop/meeting?" + query);
    } catch (error) {
      cleanup();
      reject(error);
    }
  });
}

// The host owns the recorder even when there are no plugin windows. This is
// visibility only; the native bridge independently verifies the page and scope.
export function useDesktopMeeting(account: string, project = "") {
  const desktop = isDesktopChat();
  const [snapshot, setSnapshot] = useState<{
    account: string;
    project: string;
    value: LocalMeetingSnapshot;
  }>();
  const [refresh, setRefresh] = useState(0);
  const reload = useCallback(() => setRefresh((n) => n + 1), []);
  const accept = useCallback(
    (value: LocalMeetingSnapshot) => {
      setSnapshot({ account, project, value });
    },
    [account, project],
  );
  useEffect(() => {
    if (!desktop || !account) return;
    const scope = new AbortController();
    let running = false;
    let timer: ReturnType<typeof setTimeout>;
    async function poll() {
      if (running || scope.signal.aborted || document.hidden) return;
      clearTimeout(timer);
      if (controlling || statusRequest) {
        timer = setTimeout(poll, 160);
        return;
      }
      running = true;
      let interval = 1000;
      const request = requestMeeting(
        "status",
        project,
        account,
        undefined,
        scope.signal,
      );
      statusRequest = request;
      try {
        const value = await request;
        if (!scope.signal.aborted && !controlling) {
          accept(value);
          // 只有可见的项目窗口需要实时更新音量。
          if (project && value.state?.status === "recording") interval = 160;
        }
      } catch {
        // 未收到桌面回执时保留当前快照，等待下次轮询。
      } finally {
        statusRequest = undefined;
        running = false;
        if (!scope.signal.aborted) timer = setTimeout(poll, interval);
      }
    }
    void poll();
    window.addEventListener("focus", poll);
    document.addEventListener("visibilitychange", poll);
    return () => {
      scope.abort();
      clearTimeout(timer);
      window.removeEventListener("focus", poll);
      document.removeEventListener("visibilitychange", poll);
    };
  }, [account, project, desktop, refresh, accept]);
  return {
    accept,
    snapshot:
      account && snapshot?.account === account && snapshot.project === project
        ? snapshot.value
        : unavailable,
    reload,
  };
}

export async function controlDesktopMeeting(
  action: MeetingAction,
  project: string,
  account: string,
  title?: string,
  signal?: AbortSignal,
  localID?: string,
) {
  if (!isDesktopChat() || !account) return unavailable;
  if (action === "discard" ? !localID : !project)
    throw new Error("Desktop meeting recorder did not respond");
  if (controlling) throw new Error("Desktop meeting recorder is busy");
  controlling = true;
  try {
    // 在发出控制导航前等状态导航收到回执，且同步阻止后续轮询。
    await statusRequest?.catch(() => {});
    return await requestMeeting(
      action,
      project,
      account,
      title,
      signal,
      localID,
    );
  } finally {
    controlling = false;
  }
}
