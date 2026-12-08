import {
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type KeyboardEvent,
} from "react";
import { createPortal } from "react-dom";
import {
  ArrowLeft,
  ChevronRight,
  Folder,
  History,
  Server as ServerIcon,
  X,
} from "lucide-react";
import { api } from "./api";
import { ApprovalCard } from "./approval-card";
import { chooseModel, type ModelSelection } from "./model-selection";
import { MarkdownMessage } from "./markdown-message";
import type { Translator } from "./i18n";
import type { Agent, ApprovalRequest, Chat, Project } from "./types";

type Server = {
  id: string;
  name: string;
  summary?: Project["summary"];
  can_create?: boolean;
};
type RemoteTarget = { server: Server; project: Project; conversation?: string };
export type RemoteTask = {
  task_id: string;
  request_id: string;
  conversation_id: string;
  turn_id?: string;
  project_id: string;
  project_name?: string;
  agent: "codex" | "claude";
  model?: string;
  reasoning_effort?: string;
  status: string;
  text?: string;
  progress?: string;
  truncated?: boolean;
  error?: string;
  pending_approval?: ApprovalRequest;
  updated_at?: number;
};
type RemoteCall = {
  server: string;
  server_name?: string;
  history_only?: boolean;
  request_id: string;
  message?: string;
  task: RemoteTask;
};
type HistoryPage = {
  conversation_id: string;
  turns: {
    id: string;
    messages: { role: string; text: string }[];
    truncated: boolean;
  }[];
  next: string;
};

const localDestination = "local";
const noServers: Server[] = [];
// A mention is a composer control. Selecting a target removes only this token;
// the destination is sent in API fields and never becomes part of the prompt.
export function remoteMention(draft: string) {
  return /(?:^|\s)@([^\s]*)$/.exec(draft)?.[1] ?? null;
}
export function consumeRemoteMention(draft: string) {
  return draft.replace(/(^|\s)@[^\s]*$/, "$1").trimEnd();
}
const running = (task: RemoteTask) =>
  ["running", "awaiting_approval"].includes(task.status);
const callKey = (call: RemoteCall) => `${call.server}\n${call.task.task_id}`;
// A receipt stays current across refreshes only while the authorized list
// continues to include it. Losing access invalidates outstanding operations.
type LiveCall = {
  call: RemoteCall;
  optimistic?: boolean;
  detailed?: boolean;
  changing?: boolean;
  taskRequest: number;
};
const sameTurn = (a: RemoteTask, b: RemoteTask) =>
  a.conversation_id === b.conversation_id &&
  !(a.status === "failed" && !a.turn_id && !!b.turn_id) &&
  (!a.turn_id || !b.turn_id || a.turn_id === b.turn_id);
type SendReceipt = { key: string; id: string; server: string; observed: boolean };

export function useRemoteAgents({
  account,
  originChat,
  scope,
  enabled,
  draft,
  focused,
  disabled,
  onDraft,
  onError,
}: {
  account: string;
  originChat: string;
  scope: string;
  enabled: boolean;
  draft: string;
  focused: boolean;
  disabled: boolean;
  onDraft: (value: string) => void;
  onError: (error: unknown) => void;
}) {
  // The list belongs to the account that loaded it. Keep it during a brief
  // loss of composer access or a failed refresh so known server names remain available.
  const [directory, setDirectory] = useState<{
    account: string;
    servers: Server[];
  }>();
  const serversLoaded = !!account && directory?.account === account;
  const servers = serversLoaded && directory ? directory.servers : noServers;
  const [menuServer, setMenuServer] = useState<Server>();
  const [projects, setProjects] = useState<Project[]>([]);
  const [target, setTarget] = useState<RemoteTarget>();
  const [agents, setAgents] = useState<Agent[]>([]);
  const [selection, setSelection] = useState<ModelSelection>({
    backend: "codex",
    model: "",
    effort: "",
  });
  const [calls, setCalls] = useState<RemoteCall[]>([]);
  const liveCalls = useRef(new Map<string, LiveCall>());
  const publishCalls = () => setCalls([...liveCalls.current.values()].map((entry) => entry.call));
  const hasCall = (entry: LiveCall) => liveCalls.current.get(callKey(entry.call)) === entry;
  const actionable = (entry: LiveCall) => hasCall(entry) && !entry.call.history_only;
  const updateTask = (entry: LiveCall, task: RemoteTask, request: number) => {
    const previous = entry.call.task;
    if (!actionable(entry) || request !== entry.taskRequest ||
        previous.task_id !== task.task_id || !sameTurn(previous, task) ||
        (!running(previous) && (running(task) || previous.status !== task.status)) ||
        (running(previous) === running(task) &&
          previous.updated_at && task.updated_at && task.updated_at < previous.updated_at)) return;
    entry.call = { ...entry.call, task };
    entry.detailed = true;
    publishCalls();
  };
  const [busy, setBusy] = useState(false);
  const [loading, setLoading] = useState(false);
  const [dismissed, setDismissed] = useState(false);
  const [active, setActive] = useState({ key: "", index: 0 });
  const lifetime = useRef(new AbortController());
  const adopted = useRef<string | undefined>(undefined);
  const current = useRef({ account, originChat, scope });
  const retry = useRef<SendReceipt | undefined>(undefined);
  const operation = <T,>(
    operation: string,
    fields: Record<string, unknown> = {},
    signal = lifetime.current.signal,
  ) =>
    api<T>(
      "/federation/agents",
      { operation, origin_chat: originChat, ...fields },
      signal,
    );
  const fail = (error: unknown) => {
    if (
      !lifetime.current.signal.aborted &&
      !(error instanceof DOMException && error.name === "AbortError")
    )
      onError(error);
  };
  useLayoutEffect(() => {
    const keep =
      adopted.current === originChat &&
      current.current.account === account &&
      current.current.scope === scope;
    adopted.current = undefined;
    if (!keep) {
      lifetime.current.abort();
      lifetime.current = new AbortController();
      setTarget(undefined);
      setAgents([]);
      liveCalls.current.clear();
      publishCalls();
      setBusy(false);
      retry.current = undefined;
    }
    setMenuServer(undefined);
    setDismissed(false);
    current.current = { account, originChat, scope };
  }, [account, originChat, scope]);
  useLayoutEffect(() => {
    if (enabled) return;
    lifetime.current.abort();
    lifetime.current = new AbortController();
    liveCalls.current.clear();
    publishCalls();
    retry.current = undefined;
    setBusy(false);
  }, [enabled]);
  useEffect(() => () => lifetime.current.abort(), []);
  const query = remoteMention(draft);
  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    void operation<Server[]>("servers", {}, controller.signal)
      .then((value) => {
        if (!controller.signal.aborted)
          setDirectory({
            account,
            servers: value.filter((server) => server.id !== localDestination),
          });
      })
      .catch(fail);
    return () => controller.abort();
  }, [enabled, account, focused && query !== null]);
  const rows = (menuServer ? projects : servers).filter((item) =>
    `${item.name} ${"summary" in item ? item.summary?.text : ""}`
      .toLocaleLowerCase()
      .includes((query ?? "").toLocaleLowerCase()),
  );
  // Ordinary text may end in "@word". The server list opens only when it has
  // something to offer; otherwise Enter and the send button keep their meaning.
  // A chosen server keeps its project list open, also while loading or empty.
  const open =
    enabled &&
    focused &&
    !disabled &&
    !dismissed &&
    query !== null &&
    !!servers.length &&
    (!!menuServer || !!rows.length);
  useEffect(() => {
    setDismissed(false);
  }, [draft]);
  useEffect(() => {
    if (query === null) setMenuServer(undefined);
  }, [query]);
  useEffect(() => {
    if (!open || !menuServer) return;
    const controller = new AbortController();
    setProjects([]);
    setLoading(true);
    void operation<Project[]>(
      "projects",
      { server: menuServer.id },
      controller.signal,
    )
      .then((value) => {
        if (!controller.signal.aborted) setProjects(value);
      })
      .catch(fail)
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false);
      });
    return () => controller.abort();
  }, [open, menuServer?.id]);
  useEffect(() => {
    setAgents([]);
    if (!target) return;
    const controller = new AbortController();
    void operation<Agent[]>(
      "agents",
      { server: target.server.id, project: target.project.id },
      controller.signal,
    )
      .then((value) => {
        if (controller.signal.aborted) return;
        setAgents(value);
        const first = value.find((item) => item.installed && item.enabled);
        if (first && !target.conversation)
          setSelection(
            chooseModel(
              first,
              first.catalog.defaultModel ||
                first.catalog.models[0]?.model ||
                "",
            ),
          );
      })
      .catch(fail);
    return () => controller.abort();
  }, [target?.server.id, target?.project.id, !!target?.conversation]);
  useLayoutEffect(() => {
    if (!enabled || !originChat) return;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    // An unreachable server would otherwise fail every 1.5 seconds and keep
    // replacing the error banner. Each distinct failure is reported once until
    // polling works again, and a failing server is asked less and less often.
    const reported = new Set<string>();
    const paused = new Map<string, { until: number; wait: number }>();
    const polling = new Set<LiveCall>();
    let delay = 1500;
    const report = (error: unknown) => {
      if (controller.signal.aborted) return;
      const text = error instanceof Error ? error.message : String(error);
      if (reported.has(text)) return;
      reported.add(text);
      fail(error);
    };
    const pollTask = async (entry: LiveCall) => {
      const call = entry.call;
      if (call.history_only || !running(call.task) || entry.changing || polling.has(entry)) return;
      const pause = paused.get(call.server);
      if (pause && Date.now() < pause.until) return;
      polling.add(entry);
      const request = ++entry.taskRequest;
      try {
        const task = await operation<RemoteTask>(
          "task",
          { server: call.server, task_id: call.task.task_id },
          controller.signal,
        );
        if (!controller.signal.aborted && actionable(entry) && request === entry.taskRequest) {
          paused.delete(call.server);
          if (!paused.size) reported.clear();
          updateTask(entry, task, request);
        }
      } catch (error) {
        if (!controller.signal.aborted && actionable(entry) && request === entry.taskRequest) {
          const wait = Math.min((pause?.wait ?? 1500) * 2, 15000);
          paused.set(call.server, { until: Date.now() + wait, wait });
          report(error);
        }
      } finally {
        polling.delete(entry);
      }
    };
    const refresh = async () => {
      // Only receipts created after this request began may outlive an omission.
      const optimisticAtStart = new Set([...liveCalls.current.values()].filter((entry) => entry.optimistic));
      try {
        const values = await operation<RemoteCall[]>("calls", {}, controller.signal);
        if (controller.signal.aborted) return;
        delay = 1500;
        const next = new Map<string, LiveCall>();
        for (const call of values) {
          const send = retry.current;
          if (send && send.id === (call.request_id || call.task.request_id) && send.server === call.server) send.observed = true;
          const key = callKey(call);
          const prior = liveCalls.current.get(key);
          const entry = prior && !!prior.call.history_only === !!call.history_only &&
              sameTurn(prior.call.task, call.task) ? prior : { call, taskRequest: 0 };
          const previousTask = entry.call.task;
          // 列表是持久化回执，不是实时状态。运行中的回执不能覆盖详情；
          // 终态或下一次 task 查询仍可清除或替换审批。
          const keepDetail = !call.history_only && (
            (running(call.task) && (entry.detailed || previousTask.pending_approval)) ||
            (entry.detailed && !running(previousTask) && previousTask.status === call.task.status &&
              (previousTask.updated_at ?? 0) >= (call.task.updated_at ?? 0))
          );
          entry.call = keepDetail ? { ...call, task: previousTask } : call;
          if (!keepDetail) {
            entry.detailed = false;
            if (running(previousTask) && !running(call.task)) ++entry.taskRequest;
          }
          entry.optimistic = false;
          next.set(key, entry);
        }
        for (const [key, entry] of liveCalls.current) {
          if (entry.optimistic && !optimisticAtStart.has(entry) && !next.has(key)) next.set(key, entry);
        }
        liveCalls.current = next;
        publishCalls();
        for (const entry of next.values()) {
          if (!entry.optimistic) void pollTask(entry);
        }
        for (const server of paused.keys()) {
          if (!values.some((call) => call.server === server && !call.history_only && running(call.task))) paused.delete(server);
        }
        if (!paused.size) reported.clear();
      } catch (error) {
        delay = Math.min(delay * 2, 15000);
        report(error);
      }
      if (!controller.signal.aborted) timer = setTimeout(refresh, delay);
    };
    void refresh();
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [enabled, account, originChat, scope]);
  const key = `${menuServer?.id ?? ""}\n${query}\n${rows.map((item) => item.id).join(",")}`;
  const index =
    active.key === key
      ? Math.min(active.index, Math.max(0, rows.length - 1))
      : 0;
  const focus = () =>
    requestAnimationFrame(() =>
      document.getElementById("chat-message")?.focus(),
    );
  const select = (item = rows[index]) => {
    if (!item) return;
    if (!menuServer) {
      setMenuServer(item as Server);
      onDraft(draft.replace(/@[^\s]*$/, "@"));
    } else {
      if (!item.can_create) return;
      setTarget({ server: menuServer, project: item as Project });
      onDraft(consumeRemoteMention(draft));
      setMenuServer(undefined);
    }
    focus();
  };
  const back = () => {
    setMenuServer(undefined);
    onDraft(draft.replace(/@[^\s]*$/, "@"));
    focus();
  };
  const onKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (!open) return false;
    // Left and right move the caret unless they step between the two lists.
    if (
      event.key === (menuServer ? "ArrowRight" : "ArrowLeft") ||
      !(
        [
          "ArrowDown",
          "ArrowUp",
          "Escape",
          "Tab",
          "ArrowLeft",
          "ArrowRight",
        ].includes(event.key) ||
        (event.key === "Enter" &&
          !event.shiftKey &&
          !event.metaKey &&
          !event.altKey)
      )
    )
      return false;
    event.preventDefault();
    event.stopPropagation();
    if (event.key === "Escape") setDismissed(true);
    else if (event.key === "ArrowLeft") back();
    else if (event.key === "ArrowUp" || event.key === "ArrowDown") {
      if (rows.length)
        setActive({
          key,
          index:
            (index + (event.key === "ArrowDown" ? 1 : rows.length - 1)) %
            rows.length,
        });
    } else select();
    return true;
  };
  const send = async (message: string, origin = originChat) => {
    if (!target) throw new Error("No remote target selected");
    if (!target.project.can_create) throw new Error("Read-only");
    const fields = {
      server: target.server.id,
      project: target.project.id,
      agent: selection.backend,
      model: selection.model,
      reasoning_effort: selection.effort,
      conversation_id: target.conversation ?? "",
      message,
      origin_chat: origin,
    };
    const key = JSON.stringify(fields);
    if (retry.current?.key !== key)
      retry.current = { key, id: crypto.randomUUID(), server: target.server.id, observed: false };
    const receipt = retry.current;
    const source = current.current;
    const signal = lifetime.current.signal;
    setBusy(true);
    try {
      const task = await operation<RemoteTask>("delegate", {
        ...fields,
        request_id: receipt.id,
        wait_seconds: 1,
      });
      if (!signal.aborted && current.current === source) {
        const call = { server: receipt.server, request_id: task.request_id, message, task };
        const id = callKey(call);
        if (!receipt.observed && !liveCalls.current.has(id)) {
          liveCalls.current = new Map([[id, { call, optimistic: true, taskRequest: 0 }], ...liveCalls.current]);
          publishCalls();
        }
        const entry = liveCalls.current.get(id);
        if (!receipt.observed || (entry && actionable(entry)))
          setTarget({ ...target, conversation: task.conversation_id });
        retry.current = undefined;
      }
      return task;
    } finally {
      if (!signal.aborted && current.current === source) setBusy(false);
    }
  };
  const readLocalChat = async (call: RemoteCall) => {
    if (call.server !== localDestination || !call.task.conversation_id) return;
    const entry = liveCalls.current.get(callKey(call));
    if (!entry || !actionable(entry)) return;
    const chat = await api<Chat>(
      "/chats/" + encodeURIComponent(call.task.conversation_id),
      undefined,
      lifetime.current.signal,
    );
    if (actionable(entry)) return chat;
  };
  const resume = async (call: RemoteCall) => {
    if (call.server === localDestination) return false;
    const entry = liveCalls.current.get(callKey(call));
    if (!entry || !actionable(entry)) return false;
    const projects = await operation<Project[]>("projects", {
      server: call.server,
    });
    const project = projects.find((item) => item.id === call.task.project_id);
    if (!project || !actionable(entry)) return false;
    if (!project.can_create) throw new Error("Read-only");
    setTarget({
      server: servers.find((item) => item.id === call.server) ?? {
        id: call.server,
        name: call.server.slice(0, 12),
      },
      project,
      conversation: call.task.conversation_id,
    });
    setSelection({
      backend: call.task.agent,
      model: call.task.model ?? "",
      effort: call.task.reasoning_effort ?? "",
    });
    focus();
    return true;
  };
  const readHistory = async (call: RemoteCall, before?: string) => {
    const entry = liveCalls.current.get(callKey(call));
    if (!entry || !actionable(entry)) return;
    const value = await operation<HistoryPage>("history", {
      server: call.server,
      conversation_id: call.task.conversation_id,
      before,
    });
    if (actionable(entry)) return value;
  };
  const chosen = agents.find((item) => item.backend === selection.backend);
  return {
    contextKey: JSON.stringify([account, originChat, scope]),
    servers,
    target,
    clearTarget: () => setTarget(undefined),
    newConversation: () =>
      target && setTarget({ ...target, conversation: undefined }),
    agents,
    selection,
    setSelection,
    busy,
    ready:
      !!chosen?.enabled && !!chosen?.installed && !!target?.project.can_create,
    open,
    menuServer,
    rows,
    index,
    loading,
    select,
    back,
    onKeyDown,
    onActive: (index: number) => setActive({ key, index }),
    send,
    adoptOrigin: (origin: string) => {
      adopted.current = origin;
    },
    calls,
    readLocalChat,
    resume,
    readHistory,
    approve: async (call: RemoteCall, approval: Record<string, unknown>) => {
      const entry = liveCalls.current.get(callKey(call));
      if (!entry || !actionable(entry) || entry.changing ||
          !entry.call.task.pending_approval || approval.id !== entry.call.task.pending_approval.id ||
          approval.turn_id !== entry.call.task.turn_id) return;
      entry.changing = true;
      ++entry.taskRequest;
      try {
        return await operation("approve", { server: call.server, task_id: call.task.task_id, approval });
      } finally {
        entry.changing = false;
      }
    },
    cancel: async (call: RemoteCall) => {
      const entry = liveCalls.current.get(callKey(call));
      if (!entry || !actionable(entry) || entry.changing || !running(entry.call.task)) return;
      entry.changing = true;
      const request = ++entry.taskRequest;
      try {
        const task = await operation<RemoteTask>("cancel", {
          server: call.server,
          task_id: call.task.task_id,
        });
        updateTask(entry, task, request);
      } finally {
        entry.changing = false;
      }
    },
  };
}
export type RemoteAgents = ReturnType<typeof useRemoteAgents>;

export function RemoteTargetMenu({
  remote,
  t,
}: {
  remote: RemoteAgents;
  t: Translator;
}) {
  const active = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    active.current?.scrollIntoView({ block: "nearest" });
  }, [remote.index, remote.rows.length]);
  return (
    <div
      className="slash-command-menu remote-target-menu"
      id="remote-target-menu"
      role="listbox"
      aria-label={t(remote.menuServer ? "Project" : "Server")}
    >
      {remote.menuServer && (
        <button
          type="button"
          onMouseDown={(event) => event.preventDefault()}
          onClick={remote.back}
        >
          <ArrowLeft size={14} />
          <span>{remote.menuServer.name}</span>
        </button>
      )}
      {remote.loading && remote.menuServer ? (
        <p className="slash-command-empty" role="status">
          {t("Loading conversation…")}
        </p>
      ) : (
        !remote.rows.length && (
          <p className="slash-command-empty" role="status">
            {t("No authorized remote projects.")}
          </p>
        )
      )}
      {remote.rows.map((item, index) => (
        <button
          key={item.id}
          ref={index === remote.index ? active : undefined}
          id={`remote-target-${index}`}
          type="button"
          role="option"
          disabled={!!remote.menuServer && !item.can_create}
          aria-selected={index === remote.index}
          onMouseDown={(event) => event.preventDefault()}
          onMouseEnter={() => remote.onActive(index)}
          onClick={() => remote.select(item)}
        >
          {remote.menuServer ? <Folder size={16} /> : <ServerIcon size={16} />}
          <span className="slash-command-content">
            <strong>{item.name}</strong>
            {"summary" in item && item.summary?.text && (
              <small>{item.summary.text}</small>
            )}
            {remote.menuServer && !item.can_create && (
              <small>{t("Read-only")}</small>
            )}
          </span>
          {!remote.menuServer && (
            <ChevronRight
              size={16}
              className="remote-server-next"
              aria-hidden="true"
            />
          )}
        </button>
      ))}
    </div>
  );
}

export function RemoteTargetChip({
  remote,
  t,
}: {
  remote: RemoteAgents;
  t: Translator;
}) {
  if (!remote.target) return null;
  return (
    <div className="remote-target-chip">
      <span
        title={`@${remote.target.server.name}/${remote.target.project.name}`}
      >
        @{remote.target.server.name}/{remote.target.project.name}
      </span>
      {remote.target.conversation && (
        <button
          type="button"
          disabled={remote.busy}
          onClick={remote.newConversation}
        >
          {t("New remote conversation")}
        </button>
      )}
      <button
        type="button"
        className="icon"
        disabled={remote.busy}
        aria-label={t("Remove remote target")}
        onClick={remote.clearTarget}
      >
        <X size={14} />
      </button>
    </div>
  );
}

type RemoteCallsProps = {
  remote: RemoteAgents;
  t: Translator;
  onError: (error: unknown) => void;
  onContext: (value: string) => void;
  onOpenChat: (chat: Chat) => void;
};

function remoteStatus(task: RemoteTask, t: Translator) {
  return t(
    task.status === "running"
      ? "Running"
      : task.status === "completed"
        ? "Completed"
        : task.status === "stopped"
          ? "Stopped"
          : task.status === "failed"
            ? "Failed"
            : task.status === "awaiting_approval"
              ? "Approval required"
              : "Interrupted",
  );
}

function callLabel(call: RemoteCall, remote: RemoteAgents, t: Translator) {
  const project = call.task.project_name || call.task.project_id.slice(0, 12);
  if (call.server === localDestination)
    return project ? `${t("Local")} / ${project}` : t("Local");
  return `@${remote.servers.find((item) => item.id === call.server)?.name || call.server_name || call.server.slice(0, 12)}/${project}`;
}

export function RemoteCalls(props: RemoteCallsProps) {
  if (!props.remote.calls.length) return null;
  return <RemoteCallsControl key={props.remote.contextKey} {...props} />;
}

function RemoteCallsControl(props: RemoteCallsProps) {
  const { remote, t } = props;
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const close = (composer = false) => {
    setOpen(false);
    requestAnimationFrame(() => {
      if (composer) document.getElementById("chat-message")?.focus();
      else trigger.current?.focus();
    });
  };
  return (
    <div className="remote-calls-control">
      <button
        ref={trigger}
        type="button"
        aria-haspopup="dialog"
        onClick={() => setOpen(true)}
      >
        <History size={14} aria-hidden="true" />
        <span>
          {t("Agent calls")} · {remote.calls.length} ·{" "}
          {remoteStatus(remote.calls[0].task, t)}
        </span>
        <ChevronRight size={14} aria-hidden="true" />
      </button>
      {open && <RemoteCallsDialog {...props} onClose={close} />}
    </div>
  );
}

function RemoteCallsDialog({
  remote,
  t,
  onError,
  onContext,
  onOpenChat,
  onClose,
}: RemoteCallsProps & { onClose: (composer?: boolean) => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const titleID = useId();
  const [selected, setSelected] = useState<string>();
  const [showHistory, setShowHistory] = useState(false);
  const [history, setHistory] = useState<HistoryPage>();
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const historyRequest = useRef(0);
  const mounted = useRef(false);
  useEffect(() => {
    mounted.current = true;
    const element = dialog.current;
    element?.showModal();
    return () => {
      mounted.current = false;
      historyRequest.current++;
      element?.close();
    };
  }, []);
  const call = remote.calls.find((item) => callKey(item) === selected);
  useLayoutEffect(() => {
    if (selected && (!call || (showHistory && call.history_only))) {
      historyRequest.current++;
      setSelected(undefined);
      setShowHistory(false);
      setHistory(undefined);
      setLoading(false);
      setBusy(false);
      setError("");
    }
  }, [selected, call, showHistory]);
  const local = call?.server === localDestination;
  const historyLabel = t(local ? "Conversation history" : "Remote history");
  const truncatedLabel = t(
    local
      ? "Output truncated. Read conversation history for details."
      : "Output truncated. Read remote history for details.",
  );
  const title = showHistory
    ? historyLabel
    : call
      ? callLabel(call, remote, t)
      : t("Agent calls");
  const report = (error: unknown) => {
    if (!mounted.current) return;
    setError(error instanceof Error ? error.message : String(error));
    onError(error);
  };
  const readHistory = async (call: RemoteCall, before?: string) => {
    const request = ++historyRequest.current;
    setShowHistory(true);
    setLoading(true);
    setError("");
    try {
      const page = await remote.readHistory(call, before);
      if (mounted.current && historyRequest.current === request)
        setHistory(page);
    } catch (error) {
      if (historyRequest.current === request) report(error);
    } finally {
      if (mounted.current && historyRequest.current === request)
        setLoading(false);
    }
  };
  const back = () => {
    historyRequest.current++;
    setError("");
    setLoading(false);
    if (showHistory) {
      setShowHistory(false);
      setHistory(undefined);
    } else setSelected(undefined);
  };
  const action = async (run: () => Promise<unknown>) => {
    setBusy(true);
    setError("");
    try {
      await run();
    } catch (error) {
      report(error);
    } finally {
      if (mounted.current) setBusy(false);
    }
  };
  const result =
    call &&
    (call.task.status === "completed" ? call.task.text : call.task.progress);
  return createPortal(
    <dialog
      ref={dialog}
      className="remote-calls-dialog"
      aria-labelledby={titleID}
      onSubmit={(event) => {
        // Portal events still bubble through the composer in React.
        event.stopPropagation();
      }}
      onCancel={(event) => {
        event.preventDefault();
        onClose();
      }}
      onClick={(event) => {
        if (event.target !== event.currentTarget) return;
        const bounds = event.currentTarget.getBoundingClientRect();
        if (
          event.clientX < bounds.left ||
          event.clientX > bounds.right ||
          event.clientY < bounds.top ||
          event.clientY > bounds.bottom
        )
          onClose();
      }}
    >
      <div className="dialog-heading">
        {call && (
          <button
            type="button"
            className="icon"
            aria-label={t("Back")}
            onClick={back}
          >
            <ArrowLeft size={18} />
          </button>
        )}
        <h2 id={titleID}>{title}</h2>
        <button
          type="button"
          className="icon"
          autoFocus
          aria-label={t("Close")}
          onClick={() => onClose()}
        >
          <X size={18} />
        </button>
      </div>
      <div className="remote-calls-body">
        {error && (
          <p className="error" role="alert">
            {error}
          </p>
        )}
        {!call ? (
          <div className="remote-calls-list" aria-label={t("Agent calls")}>
            {remote.calls.map((call) => (
              <button
                key={callKey(call)}
                type="button"
                onClick={() => setSelected(callKey(call))}
              >
                <span>
                  {callLabel(call, remote, t)} · {remoteStatus(call.task, t)}
                </span>
                <ChevronRight size={16} aria-hidden="true" />
              </button>
            ))}
          </div>
        ) : showHistory ? (
          <section className="remote-agent-history" aria-busy={loading}>
            {loading && <p role="status">{t("Loading conversation…")}</p>}
            {history?.turns.map((turn) => (
              <article key={turn.id}>
                {turn.messages.map((message, index) => (
                  <div className="remote-history-message" key={index}>
                    <small>{message.role}</small>
                    {message.role === "user" ? (
                      <p className="remote-call-input">{message.text}</p>
                    ) : (
                      <MarkdownMessage t={t}>{message.text}</MarkdownMessage>
                    )}
                  </div>
                ))}
                {turn.truncated && <p>{truncatedLabel}</p>}
              </article>
            ))}
            {history?.next && (
              <button
                type="button"
                disabled={loading}
                onClick={() => void readHistory(call, history.next)}
              >
                {t("Load older messages")}
              </button>
            )}
          </section>
        ) : (
          <article className="remote-agent-task" key={call.task.task_id}>
            <p className="remote-agent-heading" role="status">
              {[
                call.task.agent,
                call.task.model,
                call.task.reasoning_effort,
                remoteStatus(call.task, t),
              ]
                .filter(Boolean)
                .join(" · ")}
            </p>
            {call.message && (
              <p className="remote-call-input">{call.message}</p>
            )}
            {call.history_only && (
              <p>
                {t(
                  "Historical remote call. Open the original server to refresh or continue.",
                )}
              </p>
            )}
            {result && <MarkdownMessage t={t}>{result}</MarkdownMessage>}
            {call.task.truncated && <p>{truncatedLabel}</p>}
            {call.task.error && <p className="error">{call.task.error}</p>}
            {!call.history_only && call.task.pending_approval && (
              <ApprovalCard
                key={call.task.pending_approval.id}
                request={call.task.pending_approval}
                chatID={call.task.conversation_id}
                turnID={call.task.turn_id ?? ""}
                t={t}
                onError={report}
                onDecision={(approval) => remote.approve(call, approval)}
              />
            )}
            <div className="remote-agent-actions">
              {!call.history_only &&
                (running(call.task) ? (
                  <button
                    type="button"
                    disabled={busy}
                    onClick={() => void action(() => remote.cancel(call))}
                  >
                    {t("Stop response")}
                  </button>
                ) : !local ? (
                  <button
                    type="button"
                    disabled={busy || remote.busy}
                    onClick={() =>
                      void action(async () => {
                        if ((await remote.resume(call)) && mounted.current)
                          onClose(true);
                      })
                    }
                  >
                    {t("Continue conversation")}
                  </button>
                ) : null)}
              {local && !call.history_only && call.task.conversation_id && (
                <button
                  type="button"
                  disabled={busy}
                  onClick={() =>
                    void action(async () => {
                      const view = historyRequest.current;
                      const chat = await remote.readLocalChat(call);
                      if (!chat || !mounted.current || historyRequest.current !== view)
                        return;
                      onClose();
                      onOpenChat(chat);
                    })
                  }
                >
                  {t("Open child chat")}
                </button>
              )}
              {!call.history_only && (
                <button type="button" onClick={() => void readHistory(call)}>
                  <History size={13} aria-hidden="true" />
                  {historyLabel}
                </button>
              )}
              {call.task.status === "completed" && call.task.text && (
                <button
                  type="button"
                  onClick={() => {
                    const text = call.task.text!.slice(0, 16000);
                    onContext(
                      JSON.stringify({
                        remote_server: call.server,
                        remote_conversation: call.task.conversation_id,
                        remote_task: call.task.task_id,
                        reference_output: text,
                        truncated:
                          !!call.task.truncated ||
                          text.length < call.task.text!.length,
                      }),
                    );
                    onClose(true);
                  }}
                >
                  {t("Use result as context")}
                </button>
              )}
            </div>
          </article>
        )}
      </div>
    </dialog>,
    document.body,
  );
}
