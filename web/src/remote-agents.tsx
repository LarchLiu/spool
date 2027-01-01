import {
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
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
import { api, newRequestID } from "./api";
import { ApprovalCard } from "./approval-card";
import { AgentIcon } from "./agent-icon";
import {
  canTakeOverRemoteReview,
  groupRemoteCalls,
  hasRemoteRoundMetadata,
  remoteGroupStatuses,
  remoteCallDisplayStatus,
  remoteGroupPendingAttentionCount,
  remoteAttentionSupported,
  type RemoteApprovalRequest,
  type RemoteAttention,
  type RemoteCallGroup,
} from "./remote-agent-groups";
import { chooseModel, type ModelSelection } from "./model-selection";
import { MarkdownMessage } from "./markdown-message";
import type { MessageKey, Translator } from "./i18n";
import type { Agent, AgentConfigCatalog, AgentConfigSelection, Chat, Project, RemoteCallGroupMetadata } from "./types";
import { useAgentConfig, type AgentConfigRequest } from "./use-agent-config";
import { isAgentConfigCatalog, optionalAgentConfigOptions } from "./agent-config";

const dshBackend = "deepseek-harness";
const acpDelegationBackend = "acp:antigravity";
type DynamicDelegationBackend = typeof dshBackend | typeof acpDelegationBackend;
function isDynamicDelegationBackend(value: string): value is DynamicDelegationBackend {
  return value === dshBackend || value === acpDelegationBackend;
}
type DynamicDelegationProbe = {
  backend: DynamicDelegationBackend;
  schema_version: number;
  peer_generation: string;
  capabilities: { dynamic_config: boolean; delegation: boolean; config_dependencies: boolean };
};
type RemoteConfigCatalog = AgentConfigCatalog & Pick<DynamicDelegationProbe, "capabilities" | "peer_generation"> & {
  dependencies: Record<string, string | boolean>;
};
function validProbe(value: DynamicDelegationProbe | undefined, backend: DynamicDelegationBackend): value is DynamicDelegationProbe {
  return value?.backend === backend && value.schema_version === 1 && !!value.peer_generation &&
    value.capabilities?.dynamic_config === true && value.capabilities.delegation === true && value.capabilities.config_dependencies === true;
}
const delegationProbeOperations: Record<DynamicDelegationBackend, string> = {
  [dshBackend]: "dsh-delegation",
  [acpDelegationBackend]: "acp-delegation",
};
const delegationAgentOperations: Record<DynamicDelegationBackend, string> = {
  [dshBackend]: "agents-dynamic",
  [acpDelegationBackend]: "agents-acp",
};
const configKey = (values: Record<string, string | boolean>) =>
  JSON.stringify(Object.fromEntries(Object.entries(values).sort(([a], [b]) => a.localeCompare(b))));
export function remoteConfigOptions(values: Record<string, string | boolean>) {
  return Object.fromEntries(Object.entries(values).filter(([, value]) => typeof value === "boolean" || typeof value === "string" && value !== ""));
}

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
  agent: Chat["backend"];
  model?: string;
  reasoning_effort?: string;
  config_options?: Record<string, string | boolean>;
  status: string;
  text?: string;
  progress?: string;
  truncated?: boolean;
  error?: string;
  pending_approval?: RemoteApprovalRequest;
  attention_bridge?: boolean;
  updated_at?: number;
};
type WorkReport = {
  task_id: string;
  turn_id: string;
  source: "worker_report" | "parent_summary";
  server?: string;
  waiting_state?: "declaration_only";
  status: string;
  completed?: string;
  remaining?: string;
  reason?: string;
  candidate?: string;
  checks?: string;
  evidence?: string;
};
export type RemoteCall = RemoteCallGroupMetadata & {
  title?: string;
  server: string;
  server_name?: string;
  history_only?: boolean;
  continuation_blocked?: boolean;
  execution_issue?: "unreachable" | "cleanup_unconfirmed";
  context_incomplete?: boolean;
  latest_work_report?: WorkReport;
  attentions?: RemoteAttention[];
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
const canResume = (call: RemoteCall, blocked: boolean) =>
  !blocked && call.server !== localDestination && !!call.task.conversation_id &&
  !call.history_only && !call.execution_issue && !running(call.task);
// 账本快照与当前回执可以属于同一任务，但不是同一次执行。
const callKey = (call: RemoteCall) =>
  `${call.server}\n${call.task.task_id}\n${call.task.turn_id ?? ""}`;
// A receipt stays current across refreshes only while the authorized list
// continues to include it. Losing access invalidates outstanding operations.
type LiveCall = {
  call: RemoteCall;
  optimistic?: boolean;
  detailed?: boolean;
  changing?: boolean;
  taskRequest: number;
};
// 仅按任务查询的状态响应不得改变执行在映射中的身份。
const sameTurn = (a: RemoteTask, b: RemoteTask) =>
  a.conversation_id === b.conversation_id &&
  (a.turn_id ?? "") === (b.turn_id ?? "");
type SendReceipt = {
  key: string;
  id: string;
  server: string;
  observed: boolean;
};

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
    scope: string;
    servers: Server[];
  }>();
  const serversLoaded = !!account && directory?.account === account && directory.scope === scope;
  const servers = serversLoaded && directory ? directory.servers : noServers;
  const [menuServer, setMenuServer] = useState<Server>();
  const [projects, setProjects] = useState<Project[]>([]);
  const [target, setTarget] = useState<RemoteTarget>();
  const [agents, setAgents] = useState<Agent[]>([]);
  const [probe, setProbe] = useState<DynamicDelegationProbe>();
  const [acpProbe, setAcpProbe] = useState<DynamicDelegationProbe>();
  const [configSelection, setConfigSelection] = useState<AgentConfigSelection>();
  const [resumeConfig, setResumeConfig] = useState<{ backend: DynamicDelegationBackend; values: Record<string, string | boolean> }>();
  const [selection, setSelection] = useState<ModelSelection>({
    backend: "codex",
    model: "",
    effort: "",
  });
  const selectionRef = useRef(selection);
  selectionRef.current = selection;
  const [calls, setCalls] = useState<RemoteCall[]>([]);
  const liveCalls = useRef(new Map<string, LiveCall>());
  const publishCalls = () =>
    setCalls([...liveCalls.current.values()].map((entry) => entry.call));
  const hasCall = (entry: LiveCall) =>
    liveCalls.current.get(callKey(entry.call)) === entry;
  const actionable = (entry: LiveCall) =>
    hasCall(entry) && !entry.call.history_only;
  const updateTask = (entry: LiveCall, task: RemoteTask, request: number) => {
    const previous = entry.call.task;
    if (
      !actionable(entry) ||
      request !== entry.taskRequest ||
      previous.task_id !== task.task_id ||
      !sameTurn(previous, task) ||
      (!running(previous) &&
        (running(task) || previous.status !== task.status)) ||
      (running(previous) === running(task) &&
        previous.updated_at &&
        task.updated_at &&
        task.updated_at < previous.updated_at)
    )
      return;
    entry.call = { ...entry.call, task };
    entry.detailed = true;
    publishCalls();
  };
  const [busy, setBusy] = useState(false);
  const [loading, setLoading] = useState(false);
  const [dismissed, setDismissed] = useState(false);
  const [active, setActive] = useState({ key: "", index: 0 });
  const lifetime = useRef(new AbortController());
  const refreshCalls = useRef<(() => Promise<void>) | undefined>(undefined);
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
      setProbe(undefined);
      setAcpProbe(undefined);
      setConfigSelection(undefined);
      setResumeConfig(undefined);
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
    setProbe(undefined);
    setAcpProbe(undefined);
    setConfigSelection(undefined);
    setResumeConfig(undefined);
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
            scope,
            servers: value.filter((server) => server.id !== localDestination),
          });
      })
      .catch(fail);
    return () => controller.abort();
  }, [enabled, account, scope, focused && query !== null]);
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
  }, [open, account, originChat, scope, menuServer?.id]);
  useEffect(() => {
    setAgents([]);
    setProbe(undefined);
    setAcpProbe(undefined);
    if (!enabled || !target) return;
    const controller = new AbortController();
    const fields = { server: target.server.id, project: target.project.id };
    const publish = (value: Agent[], keepExisting = false) => {
      if (controller.signal.aborted) return;
      setAgents(value);
      const first = value.find((item) => item.installed && item.enabled);
      if (first && !target.conversation)
        setSelection(previous => keepExisting && value.some(item => item.backend === previous.backend && item.enabled && item.installed)
          ? previous : isDynamicDelegationBackend(first.backend) ? { backend: first.backend, model: "", effort: "" }
          : chooseModel(first, first.catalog.defaultModel || first.catalog.models[0]?.model || ""));
    };
    // Legacy discovery never receives extension fields. Each dynamic Agent is
    // advertised only after its dedicated capability negotiation. DSH probe
    // failure keeps the historical error path; Antigravity is an optional
    // extension, so an old peer that rejects its probe simply hides ACP.
    const probeDynamic = async (backend: DynamicDelegationBackend) => {
      const value = await operation<DynamicDelegationProbe>(
        delegationProbeOperations[backend], { server: fields.server }, controller.signal,
      );
      if (!validProbe(value, backend)) throw new Error(`Invalid ${backend} delegation capabilities`);
      return value;
    };
    void (async () => {
      try {
        const legacy = await operation<Agent[]>("agents", fields, controller.signal);
        if (controller.signal.aborted) return;
        publish(legacy.filter(item => !isDynamicDelegationBackend(item.backend)));
        const [dsh, acp] = await Promise.allSettled([
          probeDynamic(dshBackend), probeDynamic(acpDelegationBackend),
        ]);
        if (controller.signal.aborted) return;
        if (dsh.status === "rejected") fail(dsh.reason);
        const [dshAgents, acpAgents] = await Promise.allSettled([
          dsh.status === "fulfilled"
            ? operation<Agent[]>(delegationAgentOperations[dshBackend], fields, controller.signal)
            : Promise.resolve<Agent[]>([]),
          acp.status === "fulfilled"
            ? operation<Agent[]>(delegationAgentOperations[acpDelegationBackend], fields, controller.signal)
            : Promise.resolve<Agent[]>([]),
        ]);
        if (controller.signal.aborted) return;
        let combined = legacy.filter(item => !isDynamicDelegationBackend(item.backend));
        if (dsh.status === "fulfilled") {
          if (dshAgents.status === "fulfilled") {
            combined = [
              ...combined.filter(item => item.backend !== dshBackend),
              ...dshAgents.value.filter(item => item.backend === dshBackend),
            ];
          } else {
            fail(dshAgents.reason);
          }
        }
        if (acp.status === "fulfilled") {
          if (acpAgents.status === "fulfilled") {
            combined = [
              ...combined.filter(item => item.backend !== acpDelegationBackend),
              ...acpAgents.value.filter(item => item.backend === acpDelegationBackend),
            ];
          } else {
            fail(acpAgents.reason);
          }
        }
        // Commit both negotiated probes and the merged directory together so a
        // later ACP probe never changes the composite scope mid-DSH config load.
        if (dsh.status === "fulfilled") setProbe(dsh.value);
        if (acp.status === "fulfilled") setAcpProbe(acp.value);
        publish(combined, true);
      } catch (error) {
        if (!controller.signal.aborted) fail(error);
      }
    })();
    return () => controller.abort();
  }, [enabled, account, originChat, scope, target?.server.id, target?.project.id]);
  const chosen = agents.find((item) => item.backend === selection.backend);
  const dynamicBackend = isDynamicDelegationBackend(selection.backend) ? selection.backend : undefined;
  const activeProbe = dynamicBackend === acpDelegationBackend ? acpProbe : dynamicBackend === dshBackend ? probe : undefined;
  const dynamicProbeValid = !!dynamicBackend && validProbe(activeProbe, dynamicBackend);
  const anyDynamicProbe = validProbe(probe, dshBackend) || validProbe(acpProbe, acpDelegationBackend);
  const configRequest = useCallback<AgentConfigRequest>(async <T,>(path: string, _body?: unknown, signal?: AbortSignal) => {
    if (!enabled || !target || !path.startsWith("/agents/config?"))
      throw new Error("Agent configuration is not negotiated");
    const params = new URLSearchParams(path.slice(path.indexOf("?") + 1));
    const requested = params.get("backend");
    if (!requested || !isDynamicDelegationBackend(requested) || params.get("project_id") !== target.project.id)
      throw new Error("Remote configuration target changed");
    const requestedProbe = requested === acpDelegationBackend ? acpProbe : probe;
    if (!validProbe(requestedProbe, requested)) throw new Error("Agent configuration is not negotiated");
    const values = JSON.parse(params.get("config_options") || "{}") as Record<string, string | boolean>;
    const catalog = await api<RemoteConfigCatalog>("/federation/agents", {
      operation: "config", server: target.server.id, project: target.project.id, agent: requested,
      ...(originChat ? { origin_chat: originChat } : {}),
      ...(target.conversation ? { conversation_id: target.conversation } : {}),
      ...(Object.keys(values).length ? { config_options: values } : {}),
    }, signal);
    if (!isAgentConfigCatalog(catalog) || !catalog.scope || catalog.peer_generation !== requestedProbe.peer_generation ||
      catalog.capabilities?.dynamic_config !== true || catalog.capabilities.delegation !== true ||
      catalog.capabilities.config_dependencies !== true || !catalog.dependencies || configKey(catalog.dependencies) !== configKey(values))
      throw new Error("Remote configuration capabilities or dependencies changed");
    return catalog as T;
  }, [enabled, account, originChat, scope, target?.server.id, target?.project.id, target?.conversation, probe, acpProbe]);
  const config = useAgentConfig({
    scope: JSON.stringify([account, originChat, scope, target?.server.id, probe?.peer_generation, acpProbe?.peer_generation]),
    executionScope: target?.conversation || "", projectID: target?.project.id || "", chatID: "",
    backend: selection.backend, enabled: enabled && !!target && dynamicProbeValid && !!chosen?.enabled && !!chosen?.installed && !disabled && !busy,
    previewEnabled: enabled && !!target && anyDynamicProbe && !disabled && !busy,
    agent: chosen, selection: configSelection, catalogDependencies: true, request: configRequest,
    onDraft: value => {
      if (!value) { setConfigSelection(undefined); return; }
      const values = remoteConfigOptions(value.values);
      setConfigSelection(Object.keys(values).length ? configKey(values) === configKey(value.values) ? value : { ...value, values } : undefined);
    }, onState: () => {},
  });
  // Continuation receipts are restored only after this exact target's catalog
  // validates them. They never enter a different server/account/parent draft.
  useEffect(() => {
    if (!resumeConfig) return;
    if (resumeConfig.backend !== dynamicBackend) {
      setResumeConfig(undefined);
      return;
    }
    if (!config.catalog || config.error || config.loading) return;
    if (config.catalog.source === "unavailable" && Object.keys(resumeConfig.values).length) {
      setResumeConfig(undefined);
      fail(new Error("Previous remote Agent configuration could not be restored because the configuration catalog is unavailable; using Agent defaults"));
      return;
    }
    setConfigSelection({ backend: resumeConfig.backend, scope: config.draftScope, values: resumeConfig.values });
    setResumeConfig(undefined);
  }, [resumeConfig, dynamicBackend, config.catalog, config.draftScope, config.error, config.loading]);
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
    let refreshRequest = 0;
    const report = (error: unknown) => {
      if (controller.signal.aborted) return;
      const text = error instanceof Error ? error.message : String(error);
      if (reported.has(text)) return;
      reported.add(text);
      fail(error);
    };
    const pollTask = async (entry: LiveCall) => {
      const call = entry.call;
      if (
        call.history_only ||
        call.execution_issue ||
        !running(call.task) ||
        entry.changing ||
        polling.has(entry)
      )
        return;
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
        if (
          !controller.signal.aborted &&
          actionable(entry) &&
          request === entry.taskRequest
        ) {
          paused.delete(call.server);
          if (!paused.size) reported.clear();
          updateTask(entry, task, request);
        }
      } catch (error) {
        if (
          !controller.signal.aborted &&
          actionable(entry) &&
          request === entry.taskRequest
        ) {
          const wait = Math.min((pause?.wait ?? 1500) * 2, 15000);
          paused.set(call.server, { until: Date.now() + wait, wait });
          report(error);
        }
      } finally {
        polling.delete(entry);
      }
    };
    const refresh = async () => {
      const request = ++refreshRequest;
      // Only receipts created after this request began may outlive an omission.
      const optimisticAtStart = new Set(
        [...liveCalls.current.values()].filter((entry) => entry.optimistic),
      );
      try {
        const values = await operation<RemoteCall[]>(
          "calls",
          {},
          controller.signal,
        );
        if (controller.signal.aborted || request !== refreshRequest) return;
        delay = 1500;
        const next = new Map<string, LiveCall>();
        for (const call of values) {
          const send = retry.current;
          if (
            send &&
            send.id === (call.request_id || call.task.request_id) &&
            send.server === call.server
          )
            send.observed = true;
          const key = callKey(call);
          const prior = liveCalls.current.get(key);
          const entry =
            prior &&
            !!prior.call.history_only === !!call.history_only &&
            sameTurn(prior.call.task, call.task)
              ? prior
              : { call, taskRequest: 0 };
          const previousTask = entry.call.task;
          // 列表是持久化回执，不是实时状态。运行中的回执不能覆盖详情；
          // 终态或下一次 task 查询仍可清除或替换审批。
          const keepDetail =
            !call.history_only &&
            ((running(call.task) &&
              (entry.detailed || previousTask.pending_approval)) ||
              (entry.detailed &&
                !running(previousTask) &&
                previousTask.status === call.task.status &&
                (previousTask.updated_at ?? 0) >= (call.task.updated_at ?? 0)));
          entry.call = keepDetail ? { ...call, task: previousTask } : call;
          if (!keepDetail) {
            entry.detailed = false;
            if (running(previousTask) && !running(call.task))
              ++entry.taskRequest;
          }
          entry.optimistic = false;
          next.set(key, entry);
        }
        for (const [key, entry] of liveCalls.current) {
          if (
            entry.optimistic &&
            !optimisticAtStart.has(entry) &&
            !next.has(key)
          )
            next.set(key, entry);
        }
        liveCalls.current = next;
        publishCalls();
        for (const entry of next.values()) {
          if (!entry.optimistic) void pollTask(entry);
        }
        for (const server of paused.keys()) {
          if (
            !values.some(
              (call) =>
                call.server === server &&
                !call.history_only &&
                running(call.task),
            )
          )
            paused.delete(server);
        }
        if (!paused.size) reported.clear();
      } catch (error) {
        if (controller.signal.aborted || request !== refreshRequest) return;
        delay = Math.min(delay * 2, 15000);
        report(error);
      }
      if (!controller.signal.aborted && request === refreshRequest)
        timer = setTimeout(refresh, delay);
    };
    const refreshNow = () => {
      clearTimeout(timer);
      return refresh();
    };
    refreshCalls.current = refreshNow;
    void refresh();
    return () => {
      controller.abort();
      clearTimeout(timer);
      if (refreshCalls.current === refreshNow) refreshCalls.current = undefined;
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
      setConfigSelection(undefined);
      setResumeConfig(undefined);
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
  // 从旧轮次续接也会进入同一服务器的同一子会话。
  const continuationBlocked = (server: string, conversation?: string) => {
    if (!conversation) return false;
    for (const { call } of liveCalls.current.values()) {
      if (call.continuation_blocked && call.server === server && call.task.conversation_id === conversation) return true;
    }
    return false;
  };
  const send = async (message: string, origin = originChat) => {
    if (!target) throw new Error("No remote target selected");
    if (!enabled || disabled || !target.project.can_create) throw new Error("Read-only");
    if (continuationBlocked(target.server.id, target.conversation)) throw new Error("This work conversation cannot be continued.");
    if (dynamicBackend && !dynamicDelegationReady)
      throw new Error(`${dynamicBackend} configuration is not ready`);
    const fields = {
      server: target.server.id,
      project: target.project.id,
      agent: selection.backend,
      ...(dynamicBackend ? optionalAgentConfigOptions(dynamicBackend, config.resolveSelection(configSelection).selection)
        : { model: selection.model, reasoning_effort: selection.effort }),
      conversation_id: target.conversation ?? "",
      message,
      origin_chat: origin,
    };
    const key = JSON.stringify(fields);
    if (retry.current?.key !== key)
      retry.current = {
        key,
        id: newRequestID(),
        server: target.server.id,
        observed: false,
      };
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
      if (!task?.task_id || !task.conversation_id || !task.status)
        throw new Error("Invalid remote delegation receipt");
      if (!signal.aborted && current.current === source) {
        const call = {
          server: receipt.server,
          request_id: task.request_id,
          message,
          task,
        };
        const id = callKey(call);
        if (!receipt.observed && !liveCalls.current.has(id)) {
          liveCalls.current = new Map([
            [id, { call, optimistic: true, taskRequest: 0 }],
            ...liveCalls.current,
          ]);
          publishCalls();
        }
        const entry = liveCalls.current.get(id);
        if (!receipt.observed || (entry && actionable(entry)))
          setTarget({ ...target, conversation: task.conversation_id });
        setConfigSelection(undefined);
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
    const entry = liveCalls.current.get(callKey(call));
    if (!entry || !sameTurn(entry.call.task, call.task)) return false;
    const resumable = () => hasCall(entry) && canResume(entry.call, continuationBlocked(call.server, call.task.conversation_id));
    if (!resumable()) return false;
    const projects = await operation<Project[]>("projects", {
      server: call.server,
    });
    const project = projects.find((item) => item.id === call.task.project_id);
    if (!project || !resumable()) return false;
    if (!project.can_create) throw new Error("Read-only");
    setConfigSelection(undefined);
    setResumeConfig(isDynamicDelegationBackend(call.task.agent) && call.task.config_options && Object.keys(call.task.config_options).length
      ? { backend: call.task.agent, values: call.task.config_options } : undefined);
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
  const acpDefaultOnly = dynamicBackend === acpDelegationBackend && config.source === "unavailable" &&
    !configSelection && Object.keys(config.resolveSelection(configSelection).selection?.values ?? {}).length === 0 &&
    (!resumeConfig || resumeConfig.backend !== acpDelegationBackend || !Object.keys(resumeConfig.values).length);
  const dynamicDelegationReady = !dynamicBackend || (
    dynamicProbeValid && !!config.catalog && (config.source !== "unavailable" || acpDefaultOnly) &&
    !config.loading && !config.error && !config.selectionPending && !config.invalidDraftIDs.length && !resumeConfig
  );
  const updateSelection = (next: ModelSelection) => {
    if (next.backend !== selectionRef.current.backend) {
      setConfigSelection(undefined);
      setResumeConfig(undefined);
    }
    selectionRef.current = next;
    setSelection(next);
  };
  return {
    contextKey: JSON.stringify([account, originChat, scope]),
    work: <T,>(fields: Record<string, unknown>) => api<T>("/work/acceptance", { ...fields, origin_chat: originChat }, lifetime.current.signal),
    servers,
    target,
    clearTarget: () => { setTarget(undefined); setConfigSelection(undefined); setResumeConfig(undefined); },
    newConversation: () => { setConfigSelection(undefined); setResumeConfig(undefined); target && setTarget({ ...target, conversation: undefined }); },
    agents,
    selection,
    setSelection: updateSelection,
    config,
    configPreview: { ...config.preview, choose: (...args: Parameters<typeof config.preview.choose>) => {
      if (!config.preview.choose(...args)) return false;
      const next: ModelSelection = { backend: args[0].backend, model: "", effort: "" };
      selectionRef.current = next;
      setResumeConfig(undefined);
      setSelection(next);
      return true;
    } },
    busy,
    ready:
      enabled && !!chosen?.enabled && !!chosen?.installed && !!target?.project.can_create &&
      !continuationBlocked(target.server.id, target.conversation) && dynamicDelegationReady,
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
    checkTask: async (call: RemoteCall) => {
      const entry = liveCalls.current.get(callKey(call));
      if (!entry || !actionable(entry) || entry.changing) return;
      const request = ++entry.taskRequest;
      const task = await operation<RemoteTask>("task", {
        server: call.server,
        task_id: call.task.task_id,
      });
      updateTask(entry, task, request);
    },
    answerAttention: async (
      call: RemoteCall,
      attention: RemoteAttention,
      response: { text?: string; option?: number; return?: true },
    ): Promise<boolean> => {
      const key = callKey(call);
      const entry = liveCalls.current.get(key);
      if (!entry || !remoteAttentionSupported(entry.call) || !actionable(entry) || entry.changing) return false;
      const currentAttention = entry.call.attentions?.find(
        (item) =>
          item.attention_id === attention.attention_id &&
          item.task_id === attention.task_id &&
          item.turn_id === attention.turn_id,
      );
      if (
        !currentAttention ||
        currentAttention.state !== attention.state ||
        (currentAttention.server !== undefined && currentAttention.server !== entry.call.server) ||
        currentAttention.task_id !== entry.call.task.task_id ||
        currentAttention.turn_id !== entry.call.task.turn_id
      )
        return false;
      const body: Record<string, unknown> = {
        server: entry.call.server,
        attention_id: currentAttention.attention_id,
        task_id: currentAttention.task_id,
        turn_id: currentAttention.turn_id,
      };
      if (currentAttention.state === "awaiting_answer") {
        if (response.return === true) {
          body.return = true;
        } else if (
          response.text !== undefined &&
          response.text.trim() &&
          response.option === undefined
        ) {
          body.text = response.text;
        } else if (
          Number.isSafeInteger(response.option) &&
          response.option! >= 1 &&
          response.option! <= (currentAttention.options?.length ?? 0) &&
          response.text === undefined
        ) {
          body.option = response.option;
        } else {
          return false;
        }
      } else if (
        currentAttention.state === "awaiting_worker" &&
        response.return === true &&
        response.text === undefined &&
        response.option === undefined &&
        Number.isSafeInteger(currentAttention.answer?.revision)
      ) {
        body.return = true;
        body.answer_revision = currentAttention.answer!.revision;
      } else {
        return false;
      }
      const source = current.current;
      const signal = lifetime.current.signal;
      const stillCurrent = () =>
        !signal.aborted &&
        current.current === source &&
        liveCalls.current.get(key) === entry &&
        actionable(entry) &&
        entry.call.task.task_id === currentAttention.task_id &&
        entry.call.task.turn_id === currentAttention.turn_id;
      await api("/federation/attention", body, signal);
      if (!stillCurrent()) return false;
      await refreshCalls.current?.();
      return stillCurrent();
    },
    approve: async (call: RemoteCall, approval: Record<string, unknown>) => {
      const entry = liveCalls.current.get(callKey(call));
      if (
        !entry ||
        !actionable(entry) ||
        entry.changing ||
        !entry.call.task.pending_approval ||
        approval.id !== entry.call.task.pending_approval.id ||
        approval.turn_id !== entry.call.task.turn_id
      )
        return false;
      entry.changing = true;
      const request = ++entry.taskRequest;
      try {
        await operation("approve", {
          server: call.server,
          task_id: call.task.task_id,
          approval,
        });
        if (actionable(entry) && request === entry.taskRequest) {
          const task = await operation<RemoteTask>("task", {
            server: call.server,
            task_id: call.task.task_id,
          });
          updateTask(entry, task, request);
        }
        return actionable(entry);
      } finally {
        entry.changing = false;
      }
    },
    cancel: async (call: RemoteCall) => {
      const entry = liveCalls.current.get(callKey(call));
      if (
        !entry ||
        !actionable(entry) ||
        entry.changing ||
        !running(entry.call.task)
      )
        return;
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

function RemoteCallApproval({
  call,
  remote,
  t,
  onError,
}: {
  call: RemoteCall;
  remote: RemoteAgents;
  t: Translator;
  onError: (error: unknown) => void;
}) {
  const request = call.task.pending_approval!;
  const [takingOver, setTakingOver] = useState(false);
  if (request.review_state === "parent")
    return (
      <section className="remote-agent-review">
        <p role="status">{callMessage(t, "Main Agent is reviewing")}</p>
        {request.review_reason && <p>{request.review_reason}</p>}
        {canTakeOverRemoteReview(request) && (
          <button
            type="button"
            disabled={takingOver}
            onClick={async () => {
              setTakingOver(true);
              try {
                await remote.approve(call, {
                  id: request.id,
                  turn_id: call.task.turn_id ?? "",
                  decision: "human",
                  allow: false,
                });
              } catch (error) {
                onError(error);
              } finally {
                setTakingOver(false);
              }
            }}
          >
            {callMessage(t, "Take over review")}
          </button>
        )}
      </section>
    );
  return (
    <ApprovalCard
      request={request}
      chatID={call.task.conversation_id}
      turnID={call.task.turn_id ?? ""}
      t={t}
      onError={onError}
      onDecision={(approval) => remote.approve(call, approval)}
    />
  );
}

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
  readOnly?: boolean;
  onError: (error: unknown) => void;
  onContext: (value: string) => void;
  onOpenChat: (chat: Chat) => void;
};

function remoteStatus(task: Pick<RemoteTask, "status">, t: Translator) {
  if (task.status === "cleanup_unconfirmed") return t("Stop unconfirmed");
  if (task.status === "unreachable") return t("Execution status unverified");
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

function RemoteWorkReport({ call, t }: { call: RemoteCall; t: Translator }) {
  const report = call.latest_work_report;
  if (
    call.history_only || !report ||
    !["worker_report", "parent_summary"].includes(report.source) || !call.task.turn_id ||
    (report.server && report.server !== call.server) ||
    report.task_id !== call.task.task_id || report.turn_id !== call.task.turn_id
  ) return null;
  const statuses: Record<string, MessageKey> = {
    progress: "Work in progress",
    waiting: "Waiting for input",
    blocked: "Blocked",
    failed: "Failed",
    ready: "Ready for review",
    no_work: "No work needed",
  };
  const status = Object.hasOwn(statuses, report.status)
    ? t(statuses[report.status])
    : t("Unknown: {value}", { value: report.status });
  const fields: [MessageKey, string | undefined][] = [
    ["Completed work", report.completed],
    ["Remaining work", report.remaining],
    ["Report reason", report.reason],
    ["Candidate reference", report.candidate],
    ["Reported checks", report.checks],
    ["Reported evidence", report.evidence],
  ];
  const title = t(report.source === "parent_summary"
    ? "Main Agent summary (not verified)" : "Worker report (not verified)");
  return (
    <section aria-label={title}>
      <p className="remote-agent-heading">{title} · {status}</p>
      {report.status === "waiting" && <p>{t("A waiting report does not pause execution.")}</p>}
      {fields.map(([label, value]) => value && (
        <p key={label} className="remote-call-input"><strong>{t(label)}:</strong> {value}</p>
      ))}
    </section>
  );
}

type AttentionResponse = { text?: string; option?: number; return?: true };

function RemoteAttentionCard({
  call,
  attention,
  t,
  busy,
  onAction,
  readOnly = false,
}: {
  call: RemoteCall;
  attention: RemoteAttention;
  t: Translator;
  busy: boolean;
  readOnly?: boolean;
  onAction: (response: AttentionResponse) => Promise<boolean>;
}) {
  const [text, setText] = useState("");
  const [option, setOption] = useState<number>();
  const optionGroup = useId();
  const labels: Record<RemoteAttention["state"], MessageKey> = {
    awaiting_answer: attention.recipient === "parent_agent" ? "Waiting for parent agent" : "Needs your answer",
    awaiting_worker: "Awaiting worker",
    processed: "Processed",
    returned: "Returned",
    expired: "Expired",
  };
  const identityMatches =
    remoteAttentionSupported(call) &&
    (attention.server === undefined || attention.server === call.server) &&
    attention.task_id === call.task.task_id &&
    attention.turn_id === call.task.turn_id;
  const canAnswer =
    !readOnly && !call.history_only && identityMatches && attention.state === "awaiting_answer";
  const canReturn =
    !readOnly && !call.history_only &&
    identityMatches &&
    (attention.state === "awaiting_answer" ||
      (attention.state === "awaiting_worker" &&
        Number.isSafeInteger(attention.answer?.revision)));
  const submit = async (response: AttentionResponse) => {
    if (readOnly) return;
    if (await onAction(response)) {
      setText("");
      setOption(undefined);
    }
  };
  return (
    <section className="remote-agent-review" aria-label={t("Attention")}>
      <p className="remote-agent-heading">
        {t("Attention")} · {t(labels[attention.state])}
      </p>
      <p className="remote-call-input">
        <strong>{t("Question")}:</strong> {attention.question}
      </p>
      {attention.recipient && (
        <p className="remote-call-input">
          <strong>{t("Recipient")}:</strong> {t(attention.recipient === "parent_agent" ? "Parent Agent" : "You")}
        </p>
      )}
      {attention.answer?.text && (
        <p className="remote-call-input">
          <strong>{t("Answer")}:</strong> {attention.answer.text}
        </p>
      )}
      {canAnswer && (
        <>
          {!!attention.options?.length && (
            <fieldset disabled={busy}>
              <legend>{t("Choose an option")}</legend>
              {attention.options.map((value, index) => (
                <label key={`${index}-${value}`}>
                  <input
                    type="radio"
                    name={optionGroup}
                    checked={option === index + 1}
                    onChange={() => {
                      setText("");
                      setOption(index + 1);
                    }}
                  />
                  {value}
                </label>
              ))}
            </fieldset>
          )}
          <label>
            {t("Your answer")}
            <textarea
              rows={3}
              value={text}
              disabled={busy}
              onChange={(event) => {
                setOption(undefined);
                setText(event.target.value);
              }}
            />
          </label>
        </>
      )}
      {(readOnly || !identityMatches) && <p>{t("Attention is read-only")}</p>}
      {(canAnswer || canReturn) && (
        <div className="remote-agent-actions">
          {canAnswer && (
            <button
              type="button"
              disabled={busy || (!text.trim() && option === undefined)}
              onClick={() =>
                void submit(
                  option === undefined ? { text } : { option },
                )
              }
            >
              {t("Submit answer")}
            </button>
          )}
          {canReturn && (
            <button
              type="button"
              disabled={busy}
              onClick={() => void submit({ return: true })}
            >
              {t("Return to worker")}
            </button>
          )}
        </div>
      )}
    </section>
  );
}

// Locale additions are merged centrally; these literal keys retain Translator's
// typed argument contract until the shared catalog lands.
const callMessage = (
  t: Translator,
  key: string,
  values?: Record<string, string | number>,
) => t(key as MessageKey, values);
function callsSummary(
  groups: RemoteCallGroup[],
  executions: number,
  t: Translator,
) {
  const pending = groups.reduce((count, group) => count + remoteGroupPendingAttentionCount(group), 0);
  return [
    t("Agent calls"),
    callMessage(t, "{count} conversations", { count: groups.length }),
    callMessage(t, "{count} executions", { count: executions }),
    ...remoteGroupStatuses(groups).map(
      ({ status, count }) => `${remoteStatus({ status }, t)} ${count}`,
    ),
    ...(pending ? [callMessage(t, "Attention required · {count}", { count: pending })] : []),
  ].join(" · ");
}
function groupTitle(group: RemoteCallGroup, t: Translator) {
  return group.title || t("Agent calls");
}
function groupSubtitle(
  group: RemoteCallGroup,
  remote: RemoteAgents,
  t: Translator,
) {
  const latest = group.calls[0];
  const pendingAttentions = remoteGroupPendingAttentionCount(group);
  return [
    callLabel(latest, remote, t),
    remoteStatus({ status: remoteCallDisplayStatus(latest) }, t),
    ...(pendingAttentions
      ? [callMessage(t, "Attention required · {count}", { count: pendingAttentions })]
      : []),
    callMessage(
      t,
      group.metadataComplete ? "{count} rounds" : "{count} visible rounds",
      {
        count: group.totalRounds ?? group.calls.length,
      },
    ),
  ].join(" · ");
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
  const groups = useMemo(() => groupRemoteCalls(remote.calls), [remote.calls]);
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
        <span>{callsSummary(groups, remote.calls.length, t)}</span>
        <ChevronRight size={14} aria-hidden="true" />
      </button>
      {open && <RemoteCallsDialog {...props} groups={groups} onClose={close} />}
    </div>
  );
}

export function RemoteCallsDialog({
  remote,
  groups,
  initialCall,
  readOnly = false,
  t,
  onError,
  onContext,
  onOpenChat,
  onClose,
}: RemoteCallsProps & {
  groups: RemoteCallGroup[];
  initialCall?: RemoteCall;
  readOnly?: boolean;
  onClose: (composer?: boolean) => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const titleID = useId();
  const [selectedGroup, setSelectedGroup] = useState<string | undefined>(() => initialCall ? groups.find(group => group.calls.some(call => callKey(call) === callKey(initialCall)))?.key : undefined);
  const [selected, setSelected] = useState<string | undefined>(() => initialCall ? callKey(initialCall) : undefined);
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
  const group = groups.find((item) => item.key === selectedGroup);
  const call = selected
    ? group?.calls.find((item) => callKey(item) === selected)
    : group?.calls[0];
  useLayoutEffect(() => {
    if (
      selectedGroup &&
      (!group ||
        (selected && !group.calls.some((item) => callKey(item) === selected)) ||
        (showHistory && call?.history_only))
    ) {
      historyRequest.current++;
      // 已选执行消失时退回列表，不自动选中新轮次。
      if (!group || (selected && !call)) {
        setSelectedGroup(undefined);
        setSelected(undefined);
      }
      setShowHistory(false);
      setHistory(undefined);
      setLoading(false);
      setBusy(false);
      setError("");
    }
  }, [selectedGroup, selected, group, call, showHistory]);
  const local = call?.server === localDestination;
  const blocked = !local && !!group?.calls.some(round => round.continuation_blocked);
  const historyLabel = t(local ? "Conversation history" : "Remote history");
  const truncatedLabel = t(
    local
      ? "Output truncated. Read conversation history for details."
      : "Output truncated. Read remote history for details.",
  );
  const title = showHistory
    ? historyLabel
    : group
      ? groupTitle(group, t)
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
    } else {
      setSelectedGroup(undefined);
      setSelected(undefined);
    }
  };
  const selectRound = (call: RemoteCall) => {
    historyRequest.current++;
    setSelected(callKey(call));
    setShowHistory(false);
    setHistory(undefined);
    setLoading(false);
    setError("");
  };
  const action = async (run: () => Promise<unknown>, write = true) => {
    if (write && readOnly) return undefined;
    setBusy(true);
    setError("");
    try {
      return await run();
    } catch (error) {
      report(error);
      return undefined;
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
        event.stopPropagation();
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
        <h2 id={titleID}>
          {call && !showHistory && (
            <AgentIcon
              backend={group!.calls[0].task.agent}
              size={18}
              decorative
            />
          )}
          {title}
        </h2>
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
            <p>{t("Showing recent calls; older calls may be omitted.")}</p>
            {groups.map((group) => (
              <button
                key={group.key}
                type="button"
                onClick={() => {
                  setSelectedGroup(group.key);
                  selectRound(group.calls[0]);
                }}
              >
                <AgentIcon
                  backend={group.calls[0].task.agent}
                  size={18}
                  decorative
                />
                <span className="remote-call-label">
                  <strong>{groupTitle(group, t)}</strong>
                  <small>{groupSubtitle(group, remote, t)}</small>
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
          <section className="remote-agent-conversation">
            <p>{groupSubtitle(group!, remote, t)}</p>
            {group!.historyTruncated && (
              <p>
                {t("Some rounds are not shown in this recent-call window.")}
              </p>
            )}
            {!group!.metadataComplete && (
              <p>
                {t(
                  "Round numbers and title are based on visible calls only (older server or imported history).",
                )}
              </p>
            )}
            {(group!.calls.length > 1 || group!.historyTruncated) && (
              <nav
                className="remote-agent-rounds"
                aria-label={callMessage(t, "Delegation rounds")}
              >
                {[...group!.calls].reverse().map((round, index) => (
                  <button
                    type="button"
                    key={callKey(round)}
                    aria-current={
                      callKey(round) === callKey(call) ? "true" : undefined
                    }
                    disabled={busy}
                    onClick={() => selectRound(round)}
                  >
                    {callMessage(
                      t,
                      hasRemoteRoundMetadata(round)
                        ? "Round {number}"
                        : "Visible round {number}",
                      {
                        number: hasRemoteRoundMetadata(round)
                          ? round.round_number!
                          : index + 1,
                      },
                    )}{" "}
                    · {remoteStatus({ status: remoteCallDisplayStatus(round) }, t)}
                  </button>
                ))}
              </nav>
            )}
            <article className="remote-agent-task" key={callKey(call)}>
              <p className="remote-agent-heading" role="status">
                {[
                  call.task.agent,
                  call.task.model,
                  call.task.reasoning_effort,
                  remoteStatus({ status: remoteCallDisplayStatus(call) }, t),
                ]
                  .filter(Boolean)
                  .join(" · ")}
              </p>
              {call.message && (
                <p className="remote-call-input">{call.message}</p>
              )}
              {blocked ? (
                <p>{t("This work conversation cannot be continued.")}</p>
              ) : call.history_only && (
                <p>{t("Historical remote call. Open the original server to refresh or continue.")}</p>
              )}
              {result && <MarkdownMessage t={t}>{result}</MarkdownMessage>}
              {call.task.truncated && <p>{truncatedLabel}</p>}
              {call.task.error && <p className="error">{call.task.error}</p>}
              {call.context_incomplete && <p>{t("Work context incomplete. Independent verification is unavailable.")}</p>}
              {call.attentions?.map((attention) => (
                <RemoteAttentionCard
                  key={JSON.stringify([
                    call.server,
                    attention.task_id,
                    attention.turn_id,
                    attention.attention_id,
                  ])}
                  call={call}
                  attention={attention}
                  t={t}
                  busy={busy}
                  readOnly={readOnly}
                  onAction={(response) =>
                    action(() => remote.answerAttention(call, attention, response)).then(
                      (result) => result === true,
                    )
                  }
                />
              ))}
              <RemoteWorkReport call={call} t={t} />
              {!readOnly && !call.history_only && !call.execution_issue && call.task.pending_approval && (
                <RemoteCallApproval
                  key={
                    callKey(call) +
                    ":" +
                    call.task.pending_approval.id +
                    ":" +
                    call.task.pending_approval.review_state
                  }
                  call={call}
                  remote={remote}
                  t={t}
                  onError={report}
                />
              )}
              <div className="remote-agent-actions">
                {!readOnly && !call.history_only && call.execution_issue && (
                  <button type="button" disabled={busy} onClick={() => void action(() => remote.checkTask(call))}>
                    {t("Check execution status")}
                  </button>
                )}
                {!readOnly && !call.history_only &&
                  (running(call.task) ? (
                    <button
                      type="button"
                      disabled={busy}
                      onClick={() => void action(() => remote.cancel(call))}
                    >
                      {t("Stop response")}
                    </button>
                  ) : canResume(call, blocked) ? (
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
                        if (
                          !chat ||
                          !mounted.current ||
                          historyRequest.current !== view
                        )
                          return;
                        onClose();
                        onOpenChat(chat);
                      }, false)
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
                {!readOnly && call.task.status === "completed" && call.task.text && (
                  <button
                    type="button"
                    onClick={() => {
                      if (readOnly) return;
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
          </section>
        )}
      </div>
    </dialog>,
    document.body,
  );
}
