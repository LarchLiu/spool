import { TaskSelect } from "./select";
import { TaskModal } from "./modal";
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
} from "react";
import {
  Check,
  ChevronLeft,
  ClipboardList,
  FileText,
  GitBranch,
  History,
  ListTodo,
  MoreHorizontal,
  Play,
  Plus,
  RefreshCw,
  Search,
  Settings2,
  X,
} from "lucide-react";
import { ActionMenu } from "../action-menu";
import { api } from "../api";
import type { Project, Chat } from "../types";
import { ApprovalCard } from "../permission-picker";
import { MarkdownMessage } from "../markdown-message";
import type { Translator } from "../i18n";
import { taskAction, taskLabel, taskPath } from "./client";
import { loadTaskPages } from "./data-pages";
import type {
  Action,
  Bot,
  Item,
  Run,
  Task,
  TaskConfig,
  TaskHistory,
  AcceptanceResult,
  Finding,
} from "./types";
import "./workspace.css";
import "./tasks.css";
import { TaskProjectSettings } from "./project-settings";
import { appURL } from "../app-path";
import { UserAvatar } from "../user-avatar";
import { RepositorySelect, useTaskRepository } from "./repository-fields";
import { SegmentedTabs } from "../segmented-tabs";
import { isDesktopChat } from "../runtime";
import type { TaskNavigation } from "./sidebar";

type Props = {
  active?: boolean;
  account: string;
  projects: Project[];
  project?: string;
  initialTask?: string;
  initialAction?: string;
  initialRun?: string;
  initialSession?: string;
  initialTurn?: string;
  screen?: "tasks";
  t: Translator;
  onChat?: (session: string, turn?: string) => void;
  onClose?: () => void;
  onNavigate?: (target: TaskNavigation) => void;
};
const TaskWorkspaceActive = createContext(true);
const stageLabels = {
  work: "Development assistant",
  review: "Review assistant",
  merge: "Merge assistant",
} as const;
function initialTaskData<T>(scope: string, generation = 0) {
  return {
    scope,
    data: null as T | null,
    error: "",
    next: "",
    pageCount: 1,
    loadingMore: false,
    generation,
  };
}
export function useTaskData<T>(path: string, identity: string, enabled = true) {
  const workspaceActive = useContext(TaskWorkspaceActive);
  const scope = identity + "\n" + path;
  const [state, setState] = useState(() => initialTaskData<T>(scope));
  if (state.scope !== scope)
    setState(initialTaskData<T>(scope, state.generation + 1));
  const { generation, pageCount } = state;
  useEffect(() => {
    if (!enabled || !identity || !workspaceActive) return;
    const controller = new AbortController();
    let pending = false;
    const commit = (update: { data?: T; next: string; error: string }) => {
      if (controller.signal.aborted) return;
      setState((old) =>
        old.scope === scope &&
        old.generation === generation &&
        old.pageCount === pageCount
          ? { ...old, ...update, loadingMore: false }
          : old,
      );
    };
    const load = async () => {
      if (pending) return;
      pending = true;
      try {
        const { data, next } = await loadTaskPages<T>(
          path,
          pageCount,
          (url, signal) => api(url, undefined, signal),
          controller.signal,
        );
        commit({ data, next, error: "" });
      } catch (e) {
        commit({ next: "", error: e instanceof Error ? e.message : String(e) });
      } finally {
        pending = false;
      }
    };
    void load();
    const timer = window.setInterval(load, 3000);
    return () => {
      controller.abort();
      clearInterval(timer);
    };
  }, [path, identity, scope, enabled, workspaceActive, pageCount, generation]);
  const current = state.scope === scope && enabled ? state : null;
  return {
    data: current?.data ?? null,
    error: current?.error ?? "",
    nextCursor: current?.next ?? "",
    loadMore: () => {
      if (!current?.next || !workspaceActive) return;
      setState((old) =>
        old.scope === scope && old.next === current.next && !old.loadingMore
          ? { ...old, pageCount: old.pageCount + 1, loadingMore: true }
          : old,
      );
    },
    refresh: useCallback(
      () => setState((old) => ({ ...old, generation: old.generation + 1 })),
      [],
    ),
  };
}
export function BotAvatar({
  bot,
}: {
  bot: Pick<Bot, "avatar_config" | "name">;
}) {
  return (
    <span className="tf-avatar">
      <UserAvatar
        person={{
          id: bot.name || "assistant",
          nickname: bot.name,
          assistant: true,
          avatar: bot.avatar_config,
        }}
      />
    </span>
  );
}
function ResultEvidence({
  acceptance,
  findings,
  t,
}: {
  acceptance?: AcceptanceResult[];
  findings?: Finding[];
  t: Translator;
}) {
  return (
    <>
      {!!acceptance?.length && (
        <>
          <h3>{t("Acceptance criteria")}</h3>
          {acceptance.map((item, index) => (
            <article key={index}>
              <strong>
                {item.status} · {item.criterion}
              </strong>
              <MarkdownMessage t={t}>{item.detail}</MarkdownMessage>
            </article>
          ))}
        </>
      )}
      {!!findings?.length && (
        <>
          <h3>{t("Review findings")}</h3>
          {findings.map((finding, index) => (
            <article key={index}>
              <strong>
                {finding.severity} · {finding.file}
                {finding.line ? ":" + finding.line : ""}
              </strong>
              <MarkdownMessage t={t}>{finding.reason}</MarkdownMessage>
              {finding.suggestion && (
                <MarkdownMessage t={t}>{finding.suggestion}</MarkdownMessage>
              )}
            </article>
          ))}
        </>
      )}
    </>
  );
}
export function TaskWorkspace(props: Props) {
  return (
    <TaskWorkspaceActive.Provider value={props.active !== false}>
      <TaskWorkspaceContent {...props} />
    </TaskWorkspaceActive.Provider>
  );
}
function TaskWorkspaceContent(props: Props) {
  const { t } = props;
  const [project, setProject] = useState(props.project || ""),
    [selected, setSelected] = useState(props.initialTask || ""),
    [screen, setScreen] = useState(props.screen || "tasks");
  const [creating, setCreating] = useState(false),
    [query, setQuery] = useState(""),
    [assignee, setAssignee] = useState(""),
    [status, setStatus] = useState("unfinished");
  const [settings, setSettings] = useState(false);
  const navigate = (next: {
    screen?: "tasks";
    project?: string;
    task?: string;
    action?: string;
    run?: string;
    session?: string;
    turn?: string;
  }) => {
    const screen = next.screen || "tasks";
    setScreen(screen);
    setProject(next.project || "");
    setSelected(next.task || "");
    props.onNavigate?.({ ...next, screen });
  };
  useEffect(() => {
    setProject(props.project || "");
    setSelected(props.initialTask || "");
    setScreen(props.screen || "tasks");
  }, [props.project, props.initialTask, props.screen]);
  const tasks = useTaskData<Task[]>(
    "/tasks?" +
      new URLSearchParams({ project, search: query, status, assignee }),
    props.account,
    screen === "tasks",
  );
  const visibleTasks = tasks.data?.filter(
    (task) =>
      (!status ||
        status === "unfinished" ||
        status === "awaiting_me" ||
        task.status === status) &&
      (task.spec.title + " " + task.id)
        .toLowerCase()
        .includes(query.toLowerCase()),
  );
  const projectName =
    props.projects.find((p) => p.id === project)?.name || t("All projects");
  return (
    <main
      className={
        "tf-workspace workspace" + (screen === "tasks" ? " tf-tasks" : "")
      }
      data-task-workspace
      style={props.active === false ? { display: "none" } : undefined}
    >
      <header className="tf-header">
        <div className="tf-title">
          {props.onClose && (
            <button
              className="icon"
              onClick={props.onClose}
              aria-label={t("Back to chats")}
            >
              <ChevronLeft size={18} />
            </button>
          )}
          <ListTodo size={19} className="tf-task-mark" />
          <h1>{t(screen === "tasks" ? "Tasks" : "Assistants")}</h1>
          {screen === "tasks" && (
            <>
              <span className="tf-task-title-divider" />
              <span className="tf-task-project-name">{projectName}</span>
            </>
          )}
        </div>
        <div className="tf-toolbar tf-task-header-actions">
          {screen === "tasks" && (
            <>
              <button
                className="tf-primary tf-new-task"
                onClick={() => setCreating(true)}
              >
                <Plus size={15} />
                <span>{t("New task")}</span>
              </button>
              {project && (
                <button
                  className="icon"
                  onClick={() => setSettings(true)}
                  title={t("Task settings")}
                  aria-label={t("Task settings")}
                >
                  <Settings2 size={16} />
                </button>
              )}
            </>
          )}
          <button
            className="icon"
            onClick={tasks.refresh}
            aria-label={t("Refresh")}
          >
            <RefreshCw size={16} />
          </button>
        </div>
      </header>
      {
        <>
          <div className={"tf-split " + (selected ? "tf-has-detail" : "")}>
            <aside className="tf-task-navigation" aria-label={t("Tasks")}>
              <div className="tf-task-filters">
                <TaskSelect
                  aria-label={t("Projects")}
                  value={project}
                  onChange={(e) => {
                    navigate({ project: e });
                  }}
                >
                  <option value="">{t("All projects")}</option>
                  {props.projects.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name}
                    </option>
                  ))}
                </TaskSelect>
                <label className="tf-task-search">
                  <Search size={14} />
                  <input
                    aria-label={t("Search tasks")}
                    placeholder={t("Search tasks")}
                    value={query}
                    onChange={(e) => setQuery(e.target.value)}
                  />
                </label>
                <TaskSelect
                  aria-label={t("Status")}
                  value={status}
                  onChange={(e) => setStatus(e)}
                >
                  <option value="">{t("All statuses")}</option>
                  <option value="unfinished">{t("Unfinished")}</option>
                  <option value="awaiting_me">{t("Awaiting my action")}</option>
                  {(
                    [
                      ["todo", "Ready"],
                      ["queued", "Queued"],
                      ["running", "Working"],
                      ["review", "Awaiting review"],
                      ["blocked", "Blocked"],
                      ["done", "Completed"],
                      ["canceled", "Canceled"],
                    ] as const
                  ).map(([s, label]) => (
                    <option key={s} value={s}>
                      {t(label)}
                    </option>
                  ))}
                </TaskSelect>
                <label>
                  <input
                    type="checkbox"
                    checked={!!assignee}
                    onChange={(e) =>
                      setAssignee(e.target.checked ? props.account : "")
                    }
                  />
                  {t("Assigned to me")}
                </label>
              </div>
              {tasks.error && (
                <p role="alert" className="tf-error">
                  {tasks.error}
                </p>
              )}
              <div className="tf-task-list-heading">
                <h2>{t("Tasks")}</h2>
                <span>{visibleTasks?.length || 0}</span>
              </div>
              <nav className="tf-list" aria-label={t("Tasks")}>
                {visibleTasks?.map((task) => (
                  <button
                    key={task.id}
                    className={
                      "tf-task-row " + (selected === task.id ? "selected" : "")
                    }
                    aria-current={selected === task.id ? "page" : undefined}
                    onClick={() =>
                      navigate({ project: task.project_id, task: task.id })
                    }
                  >
                    <strong>{task.spec.title}</strong>
                    <span className="tf-task-row-meta">
                      <span className="tf-status" data-status={task.status}>
                        {t(taskLabel(task))}
                      </span>
                      <small>{task.id.slice(0, 8)}</small>
                    </span>
                    <small>
                      {
                        props.projects.find((p) => p.id === task.project_id)
                          ?.name
                      }
                      {task.spec.stage_bots[task.execution_kind]?.name && (
                        <>
                          {" "}
                          · {task.spec.stage_bots[task.execution_kind]?.name}
                        </>
                      )}
                    </small>
                  </button>
                ))}
                {visibleTasks?.length === 0 && (
                  <p className="tf-empty">{t("No tasks yet")}</p>
                )}
                {tasks.nextCursor && (
                  <button onClick={tasks.loadMore}>{t("Show more")}</button>
                )}
              </nav>
            </aside>
            {selected && (
              <TaskDetail
                key={props.account + selected}
                account={props.account}
                project={
                  tasks.data?.find((x) => x.id === selected)?.project_id ||
                  project
                }
                id={selected}
                initialAction={props.initialAction}
                initialRun={props.initialRun}
                initialSession={props.initialSession}
                initialTurn={props.initialTurn}
                t={t}
                onClose={() => navigate({ project })}
                onChat={props.onChat}
                onLocate={(position) =>
                  navigate({ project, task: selected, ...position })
                }
                onChanged={tasks.refresh}
              />
            )}
            {!selected && (
              <section className="tf-task-placeholder">
                <span>
                  <ListTodo size={25} />
                </span>
                <h2>{t("Select a task")}</h2>
                <p>
                  {t(
                    "View requirements, execution, results and action history.",
                  )}
                </p>
              </section>
            )}
          </div>
          {settings && project && (
            <TaskModal onClose={() => setSettings(false)}>
              <div
                className="tf-modal tf-task-settings-modal"
                role="dialog"
                aria-modal="true"
                aria-label={t("Task settings")}
              >
                <TaskProjectSettings
                  key={project}
                  project={project}
                  account={props.account}
                  t={t}
                  onClose={() => setSettings(false)}
                />
              </div>
            </TaskModal>
          )}
          {creating && (
            <TaskForm
              account={props.account}
              project={project || props.projects[0]?.id || ""}
              projects={props.projects}
              t={t}
              onClose={() => setCreating(false)}
              onCreated={(task) => {
                setCreating(false);
                navigate({ project: task.project_id, task: task.id });
                tasks.refresh();
              }}
            />
          )}
        </>
      }
    </main>
  );
}

export function TaskDetail({
  account,
  project,
  id,
  initialAction,
  initialRun,
  initialSession,
  initialTurn,
  t,
  onClose,
  onChat,
  onChanged,
  onLocate,
}: {
  account: string;
  project: string;
  id: string;
  initialAction?: string;
  initialRun?: string;
  initialSession?: string;
  initialTurn?: string;
  t: Translator;
  onClose: () => void;
  onChat?: (session: string, turn?: string) => void;
  onChanged?: () => void;
  onLocate?: (position: {
    action?: string;
    run?: string;
    session?: string;
    turn?: string;
  }) => void;
}) {
  const path = project
    ? taskPath({ project_id: project, id })
    : `/tasks/${encodeURIComponent(id)}`;
  const task = useTaskData<Task>(path, account, !!id),
    runs = useTaskData<Run[]>(path + "/runs", account, !!id),
    actions = useTaskData<Action[]>(path + "/actions", account, !!id);
  const [tab, setTab] = useState(
      initialAction
        ? "actions"
        : initialRun || initialSession
          ? "execution"
          : "result",
    ),
    [error, setError] = useState(""),
    [busy, setBusy] = useState(false),
    [feedback, setFeedback] = useState(""),
    [pause, setPause] = useState(false);
  const [editing, setEditing] = useState("");
  const [moreOpen, setMoreOpen] = useState(false);
  const moreButton = useRef<HTMLButtonElement>(null);
  const [focusedAction, setFocusedAction] = useState(initialAction || "");
  const locatedAction = useTaskData<Action>(
    path + "/actions/" + encodeURIComponent(focusedAction),
    account,
    !!focusedAction,
  );
  useEffect(() => {
    if (initialAction) {
      setFocusedAction(initialAction);
      setTab("actions");
    } else if (initialRun || initialSession) setTab("execution");
  }, [initialAction, initialRun, initialSession]);
  const firstResult = useRef(false);
  useEffect(() => {
    if (!task.data || firstResult.current) return;
    firstResult.current = true;
    if (!initialAction && !initialRun && !initialSession)
      setTab(
        task.data.status === "running" || task.data.status === "queued"
          ? "execution"
          : "result",
      );
  }, [task.data, initialAction, initialRun, initialSession]);
  useEffect(() => {
    if (tab !== "actions" || !focusedAction || !locatedAction.data) return;
    const element = document.getElementById(focusedAction);
    if (element instanceof HTMLDetailsElement) {
      element.open = true;
      element.scrollIntoView({ block: "center" });
    }
  }, [tab, focusedAction, locatedAction.data?.id]);
  const locateAction = (action: string) => {
    setFocusedAction(action);
    setTab("actions");
    onLocate?.({ action });
  };
  const actionValues = actions.data ? [...actions.data] : [];
  if (
    locatedAction.data &&
    !actionValues.some((a) => a.id === locatedAction.data?.id)
  )
    actionValues.push(locatedAction.data);
  actionValues.sort((a, b) => a.sequence - b.sequence);
  const locatedRun = runs.data?.find(
    (run) =>
      (!initialRun || run.id === initialRun) &&
      (!initialSession || run.session_id === initialSession) &&
      (!initialTurn || run.turn_id === initialTurn),
  );
  useEffect(() => {
    if ((initialRun || initialSession) && !locatedRun && runs.nextCursor)
      runs.loadMore();
  }, [initialRun, initialSession, locatedRun, runs.nextCursor]);
  const execution = useTaskData<{ session?: Chat }>(
    path + "/execution",
    account,
    !!id && (task.data?.status === "running" || tab === "execution"),
  );
  const session = execution.data?.session;
  const activeTurn = session?.turns?.find((turn) => turn.status === "running");
  const history = useTaskData<TaskHistory>(path + "/history", account, !!id);
  const [reviewID, setReviewID] = useState("");
  const [integration, setIntegration] = useState(false);
  const displayedReview = reviewID
    ? history.data?.reviews.find((review) => review.id === reviewID)
    : task.data?.review;
  const diff = useTaskData<{ diff: string }>(
    path +
      "/diff" +
      (integration
        ? "?kind=integration"
        : reviewID
          ? "?review=" + encodeURIComponent(reviewID)
          : ""),
    account,
    tab === "result" && !!task.data?.review,
  );
  const command = async (action: string) => {
    if (!task.data) return;
    if (
      ["revise", "sync_source", "accept_source", "change_bot"].includes(action)
    ) {
      setEditing(action);
      return;
    }
    setBusy(true);
    setError("");
    try {
      await taskAction(task.data, action, feedback, pause);
      setFeedback("");
      task.refresh();
      runs.refresh();
      actions.refresh();
      onChanged?.();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };
  const value = task.data;
  const labels: Record<string, Parameters<Translator>[0]> = {
    continue: "Continue",
    reopen: "Reopen",
    cancel: "Stop",
    request_changes: "Request changes and continue",
    approve_and_merge: "Approve and merge",
    confirm: "Confirm complete",
    take_over_review: "Take over review",
    revise: "Revise requirements",
    sync_source: "Synchronize source",
    accept_source: "Accept source version",
    change_bot: "Change Bot",
    authorize_automation:
      "Authorize review, revision loop and merge on approval",
  };
  const secondaryActions = new Set([
    "revise",
    "sync_source",
    "accept_source",
    "change_bot",
    "cancel",
  ]);
  const disabledAction = (action: string) =>
    busy ||
    !navigator.onLine ||
    (!!reviewID &&
      reviewID !== value?.review?.id &&
      ["approve_and_merge", "request_changes", "confirm"].includes(action)) ||
    (action === "request_changes" && !feedback.trim());
  return (
    <section className="tf-detail" aria-label={t("Task details")}>
      <div className="tf-task-detail-header">
        <button className="icon" onClick={onClose} aria-label={t("Close")}>
          <ChevronLeft size={17} />
        </button>
        <div className="tf-task-detail-title">
          <span>{value?.id.slice(0, 8) || t("Task details")}</span>
          <h2>{value?.spec.title || t("Loading…")}</h2>
        </div>
        {value && (
          <span className="tf-status" data-status={value.status}>
            {t(taskLabel(value))}
          </span>
        )}
      </div>
      {task.error && <p role="alert">{task.error}</p>}
      {value && (
        <>
          <SegmentedTabs
            className="tf-tabs"
            label={t("Tasks")}
            value={tab}
            onChange={setTab}
            options={(
              ["requirements", "execution", "result", "actions"] as const
            ).map((value) => ({
              value,
              icon:
                value === "requirements" ? (
                  <ClipboardList size={14} />
                ) : value === "execution" ? (
                  <Play size={14} />
                ) : value === "result" ? (
                  <FileText size={14} />
                ) : (
                  <History size={14} />
                ),
              label: t(
                (
                  {
                    requirements: "Requirements",
                    execution: "Execution",
                    result: "Result",
                    actions: "Action history",
                  } as const
                )[value],
              ),
            }))}
          />
          <div className="tf-detail-body">
            <div className="tf-task-reading-page">
              {value.error && (
                <p className="tf-error" role="status">
                  {value.error}
                </p>
              )}
              {tab === "requirements" && (
                <>
                  <h2>{t("Requirements")}</h2>
                  {value.item_id && (
                    <a
                      href={
                        (isDesktopChat()
                          ? "/__desktop/project-plugin?plugin=kanban&"
                          : "" + appURL("/kanban.html") + "?") +
                        new URLSearchParams({
                          project: value.project_id,
                          account,
                          item: value.item_id,
                        })
                      }
                      target={
                        isDesktopChat() ? undefined : "spool-kanban-source"
                      }
                      onClick={(event) => {
                        if (isDesktopChat()) {
                          event.preventDefault();
                          location.assign(event.currentTarget.href);
                        }
                      }}
                    >
                      {t("Back to source item")}
                    </a>
                  )}
                  <MarkdownMessage t={t}>
                    {value.spec.description}
                  </MarkdownMessage>
                  <h3>{t("Acceptance criteria")}</h3>
                  <MarkdownMessage t={t}>
                    {value.spec.acceptance}
                  </MarkdownMessage>
                  <dl>
                    <dt>{t("Version")}</dt>
                    <dd>{value.spec.version}</dd>
                    <dt>{t("Target branch")}</dt>
                    <dd>{value.spec.target}</dd>
                    <dt>{t("Remote")}</dt>
                    <dd>
                      {value.spec.remote} · {value.spec.upstream}
                    </dd>
                    <dt>{t("Review policy")}</dt>
                    <dd>
                      {value.human_review ? "human" : value.spec.review_policy}{" "}
                      · {value.review_cycles}/{value.spec.max_review_cycles}
                    </dd>
                  </dl>
                  {Object.entries(value.spec.stage_bots).map(([role, bot]) => (
                    <div className="tf-bot-summary" key={role}>
                      <BotAvatar bot={bot} />
                      <div>
                        <strong>
                          {t(stageLabels[role as keyof typeof stageLabels])} ·{" "}
                          {bot.name} v{bot.version}
                        </strong>
                        <small>
                          {bot.backend} · {bot.model || t("Default")} ·{" "}
                          {bot.permission_mode}
                        </small>
                      </div>
                    </div>
                  ))}
                </>
              )}
              {tab === "execution" && (
                <>
                  <h2>{t("Execution")}</h2>
                  {(initialRun || initialSession) &&
                    runs.data &&
                    !locatedRun &&
                    !runs.nextCursor && <p role="alert">{t("Unavailable")}</p>}
                  <p>{value.phase}</p>
                  {session && activeTurn?.pending_approval &&
                    (session.can_control === true ? (
                      <ApprovalCard
                        key={JSON.stringify([
                          session.id,
                          activeTurn.id,
                          activeTurn.pending_approval.id,
                        ])}
                        request={activeTurn.pending_approval}
                        chatID={session.id}
                        turnID={activeTurn.id}
                        t={t}
                        onError={(error) => setError(String(error))}
                      />
                    ) : (
                      <p role="status">{t("Read-only")}</p>
                    ))}
                  {session && (
                    <button onClick={() => onChat?.(session.id)}>
                      {t("Open session")}
                    </button>
                  )}
                  <code>{value.workspace}</code>
                  <p>
                    {t("Baseline")} <code>{value.baseline}</code>
                  </p>
                  {(locatedRun
                    ? [
                        locatedRun,
                        ...(runs.data || []).filter(
                          (r) => r.id !== locatedRun.id,
                        ),
                      ]
                    : runs.data
                  )?.map((run) => (
                    <article
                      className={
                        "tf-run " + (run.id === initialRun ? "selected" : "")
                      }
                      key={run.id}
                      id={"run-" + run.id}
                    >
                      <BotAvatar bot={run.bot} />
                      <div>
                        <strong>
                          {t(stageLabels[run.kind as keyof typeof stageLabels])}{" "}
                          · {run.bot.name} v{run.bot.version}
                        </strong>
                        <small>
                          {run.status} · {run.id}
                        </small>
                        {run.execution && (
                          <p>
                            {run.execution.user_id} ·{" "}
                            {run.execution.model || t("Default")} ·{" "}
                            {run.execution.reasoning_effort} ·{" "}
                            {run.execution.read_only
                              ? t("Read-only")
                              : run.execution.permission_mode}
                            <small>{run.execution.policy_reason}</small>
                          </p>
                        )}
                        <p>{run.error || run.report?.summary}</p>
                        {run.session_id && (
                          <button
                            onClick={() =>
                              onChat?.(run.session_id, run.turn_id)
                            }
                          >
                            {t("Open session")}
                          </button>
                        )}
                      </div>
                    </article>
                  ))}
                  {runs.nextCursor && (
                    <button onClick={runs.loadMore}>{t("Show more")}</button>
                  )}
                </>
              )}
              {tab === "result" && (
                <>
                  <h2>{t("Result")}</h2>
                  <MarkdownMessage t={t}>
                    {displayedReview?.summary ||
                      value.result ||
                      t("No result yet")}
                  </MarkdownMessage>
                  {!!history.data?.reviews.length && (
                    <>
                      <h3>{t("Review history")}</h3>
                      <TaskSelect
                        aria-label={t("Review history")}
                        value={reviewID}
                        onChange={(e) => {
                          setReviewID(e);
                          setIntegration(false);
                        }}
                      >
                        <option value="">{t("Current version")}</option>
                        {history.data.reviews.map((r) => (
                          <option key={r.id} value={r.id}>
                            v{r.spec_version} · {r.commit.slice(0, 12)}
                          </option>
                        ))}
                      </TaskSelect>
                      {history.data.decisions
                        .filter(
                          (d) => d.review_id === (reviewID || value.review?.id),
                        )
                        .map((d) => (
                          <article key={d.id}>
                            <strong>{d.kind}</strong> · {d.actor_id}
                            <p className="tf-prose">{d.feedback}</p>
                            <ResultEvidence findings={d.findings} t={t} />
                          </article>
                        ))}
                    </>
                  )}
                  {displayedReview && (
                    <>
                      <p className="tf-review-reference">
                        <GitBranch size={14} /> {value.spec.target} ·{" "}
                        <code title={displayedReview.commit}>
                          {displayedReview.commit}
                        </code>{" "}
                        · v{displayedReview.spec_version}
                      </p>
                      <ResultEvidence
                        acceptance={displayedReview.acceptance_results}
                        findings={displayedReview.findings}
                        t={t}
                      />
                      <h3>{t("Checks")}</h3>
                      {displayedReview.checks?.map((check) => (
                        <details key={check.id}>
                          <summary>
                            {check.passed ? "✓" : "×"} {check.id}{" "}
                            {check.required && "*"}
                          </summary>
                          <pre>{check.output}</pre>
                        </details>
                      ))}
                      <h3>
                        {t(integration ? "Integration diff" : "Fixed diff")}
                      </h3>
                      {diff.error && <p role="alert">{diff.error}</p>}
                      <pre className="tf-diff">
                        {diff.data?.diff || t("No changes")}
                      </pre>
                    </>
                  )}
                  {value.merge && (
                    <div>
                      {t("Integration candidate")}:{" "}
                      <code>{value.merge.candidate_sha}</code>{" "}
                      {value.merge.landed && <Check size={16} />}
                      <button
                        onClick={() => {
                          setIntegration((v) => !v);
                          setReviewID("");
                        }}
                      >
                        {t(integration ? "Fixed diff" : "Integration diff")}
                      </button>
                      {value.merge.checks?.map((check) => (
                        <details key={check.id}>
                          <summary>
                            {check.passed ? "✓" : "×"} {check.id}
                          </summary>
                          <pre>{check.output}</pre>
                        </details>
                      ))}
                    </div>
                  )}
                </>
              )}
              {tab === "actions" && (
                <>
                  <h2>{t("Action history")}</h2>
                  {locatedAction.error && (
                    <p role="alert">{locatedAction.error}</p>
                  )}
                  {actionValues.map((action) => (
                    <details
                      className="tf-action"
                      key={action.id}
                      id={action.id}
                    >
                      <summary>
                        <time>
                          {new Date(action.created_at).toLocaleString()}
                        </time>
                        <strong>{action.kind}</strong>
                      </summary>
                      <dl>
                        <dt>ID</dt>
                        <dd>{action.id}</dd>
                        <dt>{t("Actor")}</dt>
                        <dd>{action.actor_id}</dd>
                        <dt>{t("Triggered by")}</dt>
                        <dd>
                          <button
                            onClick={() =>
                              action.caused_by_action_id &&
                              locateAction(action.caused_by_action_id)
                            }
                          >
                            {action.caused_by_action_id}
                          </button>
                        </dd>
                        <dt>Run</dt>
                        <dd>
                          {action.run_id && (
                            <button
                              onClick={() => {
                                setTab("execution");
                                onLocate?.({ run: action.run_id });
                              }}
                            >
                              {action.run_id}
                            </button>
                          )}
                        </dd>
                        <dt>{t("Version")}</dt>
                        <dd>{action.spec_version}</dd>
                        <dt>{t("Fixed diff")}</dt>
                        <dd>
                          {action.review_id && (
                            <button
                              onClick={() => {
                                setReviewID(action.review_id!);
                                setIntegration(false);
                                setTab("result");
                              }}
                            >
                              {action.commit || action.review_id}
                            </button>
                          )}
                        </dd>
                      </dl>
                      {action.links?.map((link) => (
                        <p key={link.kind + link.action_id}>
                          {link.kind} ·{" "}
                          <button
                            onClick={() => {
                              locateAction(link.action_id);
                            }}
                          >
                            {link.action_id}
                          </button>
                        </p>
                      ))}
                      {action.data != null && (
                        <pre>{JSON.stringify(action.data, null, 2)}</pre>
                      )}
                    </details>
                  ))}
                  {actions.nextCursor && (
                    <button onClick={actions.loadMore}>{t("Show more")}</button>
                  )}
                </>
              )}
            </div>
          </div>
          {!!value.available_actions?.length && (
            <footer className="tf-detail-footer">
              <div className="tf-task-footer-content">
                {value.available_actions?.includes("request_changes") && (
                  <div className="tf-task-review-feedback">
                    <label htmlFor={"task-feedback-" + id}>
                      {t("Review feedback")}
                    </label>
                    <textarea
                      id={"task-feedback-" + id}
                      aria-label={t("Review feedback")}
                      placeholder={t("Describe the changes needed")}
                      value={feedback}
                      onChange={(e) => setFeedback(e.target.value)}
                    />
                    <label>
                      <input
                        type="checkbox"
                        checked={pause}
                        onChange={(e) => setPause(e.target.checked)}
                      />
                      {t("Pause after requesting changes")}
                    </label>
                  </div>
                )}
                {error && (
                  <p role="alert" className="tf-error">
                    {error}
                  </p>
                )}
                <div className="tf-toolbar">
                  {value.available_actions
                    ?.filter((action) => !secondaryActions.has(action))
                    .map((action) => (
                      <button
                        key={action}
                        className={
                          ["approve_and_merge", "confirm"].includes(action)
                            ? "tf-primary"
                            : ""
                        }
                        disabled={disabledAction(action)}
                        onClick={() => void command(action)}
                      >
                        {t(labels[action] || "Continue")}
                      </button>
                    ))}
                  {value.available_actions?.some((action) =>
                    secondaryActions.has(action),
                  ) && (
                    <button
                      ref={moreButton}
                      className="icon tf-task-more"
                      aria-label={t("More")}
                      title={t("More")}
                      aria-haspopup="menu"
                      aria-expanded={moreOpen}
                      onClick={() => setMoreOpen((open) => !open)}
                    >
                      <MoreHorizontal size={17} />
                    </button>
                  )}
                </div>
              </div>
            </footer>
          )}
          {moreOpen && (
            <ActionMenu
              label={t("More")}
              anchor={moreButton}
              onClose={(restore) => {
                setMoreOpen(false);
                if (restore) moreButton.current?.focus();
              }}
            >
              {value.available_actions
                ?.filter((action) => secondaryActions.has(action))
                .map((action) => (
                  <button
                    key={action}
                    role="menuitem"
                    disabled={disabledAction(action)}
                    onClick={() => {
                      setMoreOpen(false);
                      void command(action);
                    }}
                  >
                    {t(labels[action] || "Continue")}
                  </button>
                ))}
            </ActionMenu>
          )}
          {editing && (
            <TaskRevision
              account={account}
              task={value}
              action={editing}
              t={t}
              onClose={() => setEditing("")}
              onSaved={() => {
                setEditing("");
                task.refresh();
                actions.refresh();
                history.refresh();
                onChanged?.();
              }}
            />
          )}
        </>
      )}
    </section>
  );
}

function TaskRevision({
  account,
  task,
  action,
  t,
  onClose,
  onSaved,
}: {
  account: string;
  task: Task;
  action: string;
  t: Translator;
  onClose: () => void;
  onSaved: () => void;
}) {
  const [title, setTitle] = useState(task.spec.title),
    [description, setDescription] = useState(task.spec.description),
    [acceptance, setAcceptance] = useState(task.spec.acceptance),
    [reason, setReason] = useState(""),
    [stage, setStage] = useState("work"),
    [bot, setBot] = useState(""),
    [error, setError] = useState(""),
    [busy, setBusy] = useState(false);
  const [target, setTarget] = useState(task.spec.target),
    [policy, setPolicy] = useState(task.spec.review_policy),
    [cycles, setCycles] = useState(task.spec.max_review_cycles),
    [completion, setCompletion] = useState(task.spec.completion);
  const repository = useTaskRepository(task.project_id, task.spec.remote, false, action === "revise");
  const library = useTaskData<Bot[]>(
      `/projects/${task.project_id}/bots`,
      account,
      action === "change_bot",
    ),
    source = useTaskData<import("./types").Board>(
      `/project-plugins/${task.project_id}/kanban?item=${encodeURIComponent(task.item_id || "")}`,
      account,
      action === "sync_source" || action === "accept_source",
    );
  const item = source.data?.items.find((i) => i.id === task.item_id);
  return (
    <TaskModal onClose={onClose}>
      <form
        className="tf-modal"
        role="dialog"
        aria-modal="true"
        aria-label={t("Revise requirements")}
        onSubmit={async (e) => {
          e.preventDefault();
          setBusy(true);
          setError("");
          try {
            await api(taskPath(task) + "/actions", {
              action,
              version: task.version,
              title,
              description,
              acceptance,
              ...(action === "revise"
                ? {
                    target,
                    review_policy: policy,
                    max_review_cycles: cycles,
                    completion,
                  }
                : {}),
              feedback: reason,
              source_version: item?.content_version,
              stage,
              bot: {
                id: bot,
                version: library.data?.find((b) => b.id === bot)?.version,
              },
            });
            onSaved();
          } catch (e) {
            setError(e instanceof Error ? e.message : String(e));
          } finally {
            setBusy(false);
          }
        }}
      >
        <div className="tf-toolbar">
          <h2>
            {t(
              (
                {
                  revise: "Revise requirements",
                  change_bot: "Change Bot",
                  sync_source: "Synchronize source",
                  accept_source: "Accept source version",
                } as const
              )[action as "revise"],
            )}
          </h2>
          <button type="button" onClick={onClose} aria-label={t("Close")}>
            <X size={18} />
          </button>
        </div>
        {action === "revise" && (
          <>
            <label>
              {t("Title")}
              <input
                autoFocus
                required
                value={title}
                onChange={(e) => setTitle(e.target.value)}
              />
            </label>
            <label>
              {t("Description")}
              <textarea
                value={description}
                onChange={(e) => setDescription(e.target.value)}
              />
            </label>
            <label>
              {t("Acceptance criteria")}
              <textarea
                value={acceptance}
                onChange={(e) => setAcceptance(e.target.value)}
              />
            </label>
            {task.spec.delivery === "merge_branch" ? (
              <>
                <label>
                  {t("Target branch")}
                  <RepositorySelect
                    label={t("Target branch")}
                    value={target}
                    options={repository.data?.branches || []}
                    onChange={setTarget}
                    disabled={repository.loading}
                    t={t}
                  />
                </label>
                <label>
                  {t("Review policy")}
                  <TaskSelect value={policy} onChange={(e) => setPolicy(e)}>
                    <option value="human">{t("Human review")}</option>
                    <option value="agent">{t("Agent review")}</option>
                  </TaskSelect>
                </label>
                <label>
                  {t("Review cycle limit")}
                  <input
                    type="number"
                    min={1}
                    max={100}
                    value={cycles}
                    onChange={(e) => setCycles(Number(e.target.value))}
                  />
                </label>
              </>
            ) : (
              <label>
                {t("Completion")}
                <TaskSelect
                  value={completion}
                  onChange={(e) => setCompletion(e)}
                >
                  <option value="manual">{t("Human confirmation")}</option>
                  <option value="auto">
                    {t("After required checks pass")}
                  </option>
                </TaskSelect>
              </label>
            )}
          </>
        )}
        {action === "change_bot" && (
          <>
            <label>
              {t("Stage")}
              <TaskSelect
                value={stage}
                onChange={(e) => {
                  setStage(e);
                  setBot("");
                }}
              >
                {Object.keys(task.spec.stage_bots).map((s) => (
                  <option value={s} key={s}>
                    {s}
                  </option>
                ))}
              </TaskSelect>
            </label>
            {library.nextCursor && (
              <button type="button" onClick={library.loadMore}>
                {t("Show more")}
              </button>
            )}
            <label>
              {t("Assistants")}
              <TaskSelect required value={bot} onChange={(e) => setBot(e)}>
                <option value="">{t("Choose an assistant")}</option>
                {library.data
                  ?.filter((b) => b.roles.includes(stage))
                  .map((b) => (
                    <option value={b.id} key={b.id}>
                      {b.name} · {b.backend} · {b.model} · v{b.version}
                    </option>
                  ))}
              </TaskSelect>
            </label>
          </>
        )}
        {(action === "sync_source" || action === "accept_source") && (
          <>
            <p>
              {item?.title} · v{item?.content_version}
            </p>
            <p className="tf-prose">{item?.description}</p>
            {source.error && <p role="alert">{source.error}</p>}
          </>
        )}
        <label>
          {t("Reason")}
          <textarea
            required={action === "change_bot" || action === "accept_source"}
            value={reason}
            onChange={(e) => setReason(e.target.value)}
          />
        </label>
        {error && <p role="alert">{error}</p>}
        <button
          type="submit"
          className="tf-primary"
          disabled={
            busy ||
            !navigator.onLine ||
            ((action === "sync_source" || action === "accept_source") && !item)
          }
        >
          {t("Save")}
        </button>
      </form>
    </TaskModal>
  );
}

export function TaskForm({
  account,
  project,
  projects,
  item,
  t,
  onClose,
  onCreated,
}: {
  account: string;
  project: string;
  projects: Project[];
  item?: Item;
  t: Translator;
  onClose: () => void;
  onCreated: (task: Task) => void;
}) {
  const [selectedProject, setProject] = useState(project),
    [title, setTitle] = useState(item?.title || ""),
    [description, setDescription] = useState(item?.description || ""),
    [acceptance, setAcceptance] = useState(item?.acceptance || ""),
    [delivery, setDelivery] = useState("merge_branch"),
    [completion, setCompletion] = useState("manual"),
    [policy, setPolicy] = useState("human"),
    [bots, setBots] = useState<Record<string, string>>({}),
    [authorized, setAuthorized] = useState(false),
    [error, setError] = useState(""),
    [busy, setBusy] = useState(false);
  const projectPath = `/projects/${encodeURIComponent(selectedProject)}`;
  const config = useTaskData<TaskConfig>(
    `${projectPath}/task-config`,
    account,
    !!selectedProject,
  );
  const configured = !!config.data && !config.error;
  // The project endpoint authorizes each Bot and returns only its eligible roles.
  const library = useTaskData<Bot[]>(`${projectPath}/bots`, account, configured);
  const [requestID] = useState(() => crypto.randomUUID());
  const resolution = useTaskData<{
    config_version: number;
    stage_bots: Record<string, Bot>;
    target: string;
    effective_permissions: Record<string, string>;
  }>(
    `${projectPath}/bots/resolve?` +
      new URLSearchParams({
        delivery,
        completion,
        review_policy: policy,
        auto_merge: String(authorized),
        ...bots,
      }),
    account,
    configured,
  );
  const preflightError = config.error || resolution.error || library.error;
  const resolved = resolution.data;
  const canSubmit =
    configured &&
    !!resolved &&
    !preflightError &&
    config.data?.version === resolved.config_version &&
    !!title.trim() &&
    !(policy === "agent" && delivery === "merge_branch" && !authorized);
  const submit = async (execute: boolean) => {
    if (!canSubmit || busy || (execute && !navigator.onLine)) return;
    setBusy(true);
    setError("");
    try {
      const stage_bots = Object.fromEntries(
        Object.entries(resolved.stage_bots).map(([role, bot]) => [
          role,
          { id: bot.id, version: bot.version },
        ]),
      );
      const task = await api<Task>(`${projectPath}/tasks`, {
        request_id: requestID,
        config_version: resolved.config_version,
        title,
        description,
        acceptance,
        delivery,
        completion,
        review_policy: policy,
        stage_bots,
        auto_merge: authorized,
        execute,
        item_id: item?.id || "",
        source_version: item?.content_version || 0,
      });
      onCreated(task);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <TaskModal onClose={onClose}>
      <form
        className="tf-modal"
        role="dialog"
        aria-modal="true"
        aria-label={t("New task")}
        onSubmit={(e) => {
          e.preventDefault();
          void submit(true);
        }}
      >
        <div className="tf-toolbar">
          <h2>{t("New task")}</h2>
          <button
            className="icon"
            type="button"
            onClick={onClose}
            aria-label={t("Close")}
          >
            <X size={18} />
          </button>
        </div>
        <label>
          {t("Project")}
          <TaskSelect
            value={selectedProject}
            disabled={!!item}
            onChange={(e) => {
              setProject(e);
              setBots({});
              setAuthorized(false);
              setError("");
            }}
          >
            {projects.map((p) => (
              <option value={p.id} key={p.id}>
                {p.name}
              </option>
            ))}
          </TaskSelect>
        </label>
        <label>
          {t("Title")}
          <input
            required
            maxLength={640}
            value={title}
            onChange={(e) => setTitle(e.target.value)}
          />
        </label>
        <label>
          {t("Description")}
          <textarea
            value={description}
            onChange={(e) => setDescription(e.target.value)}
          />
        </label>
        <label>
          {t("Acceptance criteria")}
          <textarea
            value={acceptance}
            onChange={(e) => setAcceptance(e.target.value)}
          />
        </label>
        <label>
          {t("Delivery")}
          <TaskSelect value={delivery} onChange={(e) => setDelivery(e)}>
            <option value="merge_branch">{t("Merge into local branch")}</option>
            <option value="worktree_output">{t("Report or artifact")}</option>
          </TaskSelect>
        </label>
        {delivery === "merge_branch" && (
          <>
            <p>
              {t("Target branch")}: {config.data?.target}
            </p>
            <label>
              {t("Review policy")}
              <TaskSelect value={policy} onChange={(e) => setPolicy(e)}>
                <option value="human">{t("Human")}</option>
                <option value="agent">{t("Assistant")}</option>
              </TaskSelect>
            </label>
          </>
        )}
        {[
          "work",
          ...(delivery === "merge_branch" && policy === "agent"
            ? ["review"]
            : []),
          ...(delivery === "merge_branch" ? ["merge"] : []),
        ].map((role) => (
          <label key={role}>
            {t(
              (
                {
                  work: "Development assistant",
                  review: "Review assistant",
                  merge: "Merge assistant",
                } as const
              )[role as "work"],
            )}
            <TaskSelect
              value={bots[role] || ""}
              onChange={(e) => setBots((old) => ({ ...old, [role]: e }))}
            >
              <option value="">{t("Project default")}</option>
              {library.data
                ?.filter((b) => b.roles.includes(role))
                .map((b) => (
                  <option value={b.id} key={b.id}>
                    {b.name} v{b.version} · {b.backend} · {b.model}
                  </option>
                ))}
            </TaskSelect>
          </label>
        ))}
        {policy === "agent" && delivery === "merge_branch" && (
          <label>
            <input
              type="checkbox"
              checked={authorized}
              onChange={(e) => setAuthorized(e.target.checked)}
              required
            />
            {t("Authorize review, revision loop and merge on approval")}
          </label>
        )}
        {delivery === "worktree_output" && (
          <label>
            {t("Completion")}
            <TaskSelect value={completion} onChange={(e) => setCompletion(e)}>
              <option value="manual">{t("Human confirmation")}</option>
              <option
                value="auto"
                disabled={!config.data?.checks?.some((c) => c.required)}
              >
                {t("After required checks pass")}
              </option>
            </TaskSelect>
          </label>
        )}
        {library.nextCursor && (
          <button type="button" onClick={library.loadMore}>
            {t("Show more")}
          </button>
        )}
        {resolution.data &&
          Object.entries(resolution.data.stage_bots).map(([role, bot]) => (
            <div className="tf-bot-summary" key={role}>
              <BotAvatar bot={bot} />
              <span>
                {role} · {bot.name} v{bot.version}
                <small>
                  {bot.backend} · {bot.model || t("Default")} ·{" "}
                  {resolution.data?.effective_permissions[role]}
                </small>
              </span>
            </div>
          ))}
        {(preflightError || error) && (
          <p role="alert" className="tf-error">
            {preflightError || error}
          </p>
        )}
        <div className="tf-toolbar">
          <button type="button" onClick={onClose}>
            {t("Cancel")}
          </button>
          <button
            type="button"
            disabled={busy || !canSubmit}
            onClick={() => void submit(false)}
          >
            {t("Create")}
          </button>
          <button
            className="tf-primary"
            disabled={busy || !navigator.onLine || !canSubmit}
          >
            {t("Create and execute")}
          </button>
        </div>
      </form>
    </TaskModal>
  );
}
