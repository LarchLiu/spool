import { ChevronRight, ListTodo, ListTree, MessagesSquare } from "lucide-react";
import type { Chat } from "../types";
import type { Translator } from "../i18n";
import { taskLabel } from "./client";
import type { Task, Run } from "./types";
import { useTaskNavigationPreference } from "./navigation-preferences";
import { useTaskData } from "./workspace";
export type TaskNavigation = {
  screen: "tasks";
  project?: string;
  task?: string;
  session?: string;
  run?: string;
  turn?: string;
  action?: string;
};
export function TaskNavigationButtons({
  account,
  activeScreen,
  t,
  onNavigate,
}: {
  account: string;
  activeScreen?: "tasks";
  t: Translator;
  onNavigate: (target: TaskNavigation) => void;
}) {
  const summary = useTaskData<Record<string, number>>(
    "/tasks/summary",
    account,
  );
  return (
    <>
      <button
        className="tf-nav"
        aria-current={activeScreen === "tasks" ? "page" : undefined}
        onClick={() => onNavigate({ screen: "tasks" })}
      >
        <ListTodo size={15} />
        {t("Tasks")}
        {!!summary.data?.active && (
          <small>
            {summary.data.active} {t("Working")}
          </small>
        )}
        {!!summary.data?.awaiting_me && (
          <small>
            {summary.data.awaiting_me} {t("Awaiting my action")}
          </small>
        )}
      </button>
    </>
  );
}
export function TaskSessionToggle({
  active,
  onClick,
  t,
}: {
  active: boolean;
  onClick: () => void;
  t: Translator;
}) {
  const label = active
    ? "Task sessions; switch to human sessions"
    : "Human sessions; switch to task sessions";
  return (
    <button
      type="button"
      className="project-plugin icon"
      aria-pressed={active}
      aria-label={t(label)}
      title={t(label)}
      onClick={onClick}
    >
      {active ? <ListTree size={14} /> : <MessagesSquare size={14} />}
    </button>
  );
}
export function TaskSessionTree({
  account,
  project,
  preferenceScope,
  chats,
  onNavigate,
  t,
}: {
  account: string;
  project: string;
  preferenceScope: string;
  chats: Chat[];
  onNavigate: (target: TaskNavigation) => void;
  t: Translator;
}) {
  const tasks = useTaskData<Task[]>(
    `/projects/${project}/task-sessions`,
    account,
  );
  return (
    <div className="tf-task-tree">
      <button
        className="tf-nav"
        onClick={() => onNavigate({ screen: "tasks", project })}
      >
        <ListTodo size={12} />
        {t("Project tasks")}
      </button>
      {tasks.error && <small role="alert">{tasks.error}</small>}
      {tasks.data?.map((task) => (
        <TaskTreeNode
          key={task.id}
          task={task}
          account={account}
          project={project}
          preferenceScope={preferenceScope}
          t={t}
          onNavigate={onNavigate}
        />
      ))}
      {tasks.data?.length === 0 && (
        <p className="nav-empty">{t("No tasks yet")}</p>
      )}
      {tasks.nextCursor && (
        <button onClick={tasks.loadMore}>{t("Show more")}</button>
      )}
    </div>
  );
}
function TaskTreeNode({
  task,
  account,
  project,
  preferenceScope,
  t,
  onNavigate,
}: {
  task: Task;
  account: string;
  project: string;
  preferenceScope: string;
  t: Translator;
  onNavigate: (target: TaskNavigation) => void;
}) {
  const [expanded, setExpanded] = useTaskNavigationPreference(
    preferenceScope + ":" + project,
    "expanded:" + task.id,
    false,
  );
  const runs = useTaskData<Run[]>(
    `/projects/${project}/tasks/${task.id}/sessions`,
    account,
    expanded,
  );
  return (
    <details
      open={expanded}
      onToggle={(e) => {
        if (e.currentTarget.open !== expanded)
          setExpanded(e.currentTarget.open);
      }}
    >
      <summary>
        <button
          onClick={() =>
            onNavigate({ screen: "tasks", project, task: task.id })
          }
        >
          {task.spec.title}
        </button>
        <small>{t(taskLabel(task))}</small>
      </summary>
      {runs.data
        ?.filter(
          (run, index, all) =>
            run.session_id &&
            all.findIndex((r) => r.session_id === run.session_id) === index,
        )
        .map((run) => (
          <button
            className="tf-tree-run"
            key={run.session_id}
            onClick={() =>
              onNavigate({
                screen: "tasks",
                project,
                task: task.id,
                session: run.session_id,
                run: run.id,
                turn: run.turn_id,
              })
            }
          >
            <ChevronRight size={11} /> {run.kind} · {run.bot.name} v
            {run.bot.version}
            <small>
              {run.bot.backend} · {run.status} ·{" "}
              {runs.data?.filter((r) => r.session_id === run.session_id).length}{" "}
              ×
            </small>
          </button>
        ))}
      {runs.nextCursor && (
        <button onClick={runs.loadMore}>{t("Show more")}</button>
      )}
      {runs.error && <small role="alert">{runs.error}</small>}
    </details>
  );
}
