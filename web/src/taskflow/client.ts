import { api } from "../api";
import type { Task } from "./types";
export const taskPath = (task: Pick<Task, "project_id" | "id">) =>
  `/projects/${encodeURIComponent(task.project_id)}/tasks/${encodeURIComponent(task.id)}`;
export const boardPath = (project: string) =>
  `/project-plugins/${encodeURIComponent(project)}/kanban`;
export function taskLabel(task: Task) {
  if (task.status === "done") return "Completed";
  if (task.status === "canceled") return "Canceled";
  if (task.status === "review") return "Awaiting review";
  if (task.status === "blocked" || task.status === "failed") return "Blocked";
  if (task.execution_kind === "merge") return "Merging";
  if (task.execution_kind === "review") return "Reviewing";
  return task.status === "running"
    ? "Working"
    : task.status === "queued"
      ? "Queued"
      : "Ready";
}
export async function taskAction(
  task: Task,
  action: string,
  feedback = "",
  pause = false,
) {
  return api<Task>(taskPath(task) + "/actions", {
    request_id: `${task.id}:${task.version}:${action}`,
    action,
    version: task.version,
    review_id: task.review?.id || "",
    commit: task.review?.commit || "",
    feedback,
    pause,
  });
}
